package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func normalReviewObservation(index int) model.Observation {
	return model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: fmt.Sprintf("%064x", index+1),
		PeerRef: strings.Repeat("e", 24), Transport: "http", Method: "GET", Target: "status", Respond: false}
}

func normalReviewEvidence(t *testing.T, f *controlFixture, index int) string {
	t.Helper()
	obs := normalReviewObservation(index)
	automationRequest(t, f, "POST", "/internal/v1/interact", f.node, obs, 200)
	return obs.EventID.String()
}

func setReviewLaneRule(t *testing.T, f *controlFixture, slot int, assist bool) {
	t.Helper()
	rule := reviewRule{Enabled: true, Assist: assist, Triggers: []string{"visit"}, Task: "check_event_gap"}
	if assist {
		rule.Task = "auto"
	}
	automationRequest(t, f, "PUT", fmt.Sprintf("%s?slot=%d", automationURL, slot), f.admin, map[string]any{"confirm": true, "expected": 0, "config": rule}, 200)
}

func TestReadOnlyReviewLaneCompletesWhileExistingModelIsPending(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		providerCalls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) {
		c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review"
	})
	setReviewLaneRule(t, f, 1, true)
	setReviewLaneRule(t, f, 2, false)
	event := normalReviewEvidence(t, f, 0)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go f.server.reviewLoop(ctx, done)
	defer func() { cancel(); close(release); <-done }()
	select {
	case <-started:
	case <-time.After(8 * time.Second):
		t.Fatal("existing loopback provider did not begin")
	}
	deadline := time.Now().Add(1500 * time.Millisecond)
	ready := false
	for time.Now().Before(deadline) {
		var count int
		if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM review_runs WHERE slot=2 AND event=?`, event).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 1 {
			ready = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		t.Fatal("normal read-only review waited behind existing slow model lane")
	}
	var assisted, reserved int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM review_runs WHERE slot=1`).Scan(&assisted); err != nil || assisted != 0 {
		t.Fatal("assisted result committed before provider returned", err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call_reserved'`).Scan(&reserved); err != nil || reserved != 1 || providerCalls.Load() != 1 {
		t.Fatal("existing global model call bound changed", err)
	}
	var state struct {
		Lanes map[string]reviewLaneStatus `json:"lanes"`
	}
	if err := json.Unmarshal(automationRequest(t, f, "GET", automationURL, f.admin, nil, 200), &state); err != nil ||
		!state.Lanes["read_only"].Enabled || !state.Lanes["assisted"].Busy {
		t.Fatal("independent production lane status was not observable", err)
	}
	t.Log("read-only receipt committed while exactly one existing local model request remained in progress")
}

func TestReadOnlyReviewSharesAndRestartEightRules(t *testing.T) {
	f := newControlFixture(t)
	for slot := 1; slot <= 8; slot++ {
		setReviewLaneRule(t, f, slot, false)
	}
	var events []string
	for i := 0; i < 12; i++ {
		events = append(events, normalReviewEvidence(t, f, i))
	}
	verify := func(want int) {
		t.Helper()
		for slot := 1; slot <= 8; slot++ {
			rows, err := f.server.Store.DB.Query(`SELECT event,version FROM review_runs WHERE slot=? ORDER BY seq`, slot)
			if err != nil {
				t.Fatal(err)
			}
			var received []string
			for rows.Next() {
				var event string
				var version int
				if err = rows.Scan(&event, &version); err != nil || version != 1 {
					rows.Close()
					t.Fatal("rule ownership/version changed", err)
				}
				received = append(received, event)
			}
			if err = rows.Err(); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			rows.Close()
			if len(received) != want {
				t.Fatalf("slot=%d received=%d expected=%d", slot, len(received), want)
			}
			for i, event := range received {
				if event != events[i] {
					t.Fatalf("slot %d skipped or reordered evidence at %d", slot, i)
				}
			}
		}
	}
	for round := 1; round <= 3; round++ {
		start := time.Now()
		if err := f.server.reviewBatch(t.Context()); err != nil {
			t.Fatal(err)
		}
		verify(round * 4)
		t.Logf("round=%d slots=8 each_completed=%d real_elapsed_ms=%d", round, round*4, time.Since(start).Milliseconds())
		if round == 1 {
			organizationRestart(t, f, f.config)
			verify(4)
		}
	}
	if err := f.server.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	verify(12)
	var attempts int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action IN ('model_call_reserved','model_call')`).Scan(&attempts); err != nil || attempts != 0 {
		t.Fatal("normal fixed tasks used model budget", err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("review audit chain", err)
	}
}

type slowReadOnlyReviewRepo struct {
	managementRepository
	cursor  int64
	blocked atomic.Bool
}

func (r *slowReadOnlyReviewRepo) ReviewSamples(ctx context.Context, cursor int64) ([]store.ReviewSample, error) {
	if cursor == r.cursor && !r.blocked.Swap(true) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return r.managementRepository.ReviewSamples(ctx, cursor)
}

func TestReadOnlyReviewRuleDeadlinePreservesCursorAndNextShare(t *testing.T) {
	f := newControlFixture(t)
	setReviewLaneRule(t, f, 1, false)
	firstCursor := automationStatus(t, f).Rule.Cursor
	first := normalReviewEvidence(t, f, 0)
	setReviewLaneRule(t, f, 2, false)
	second := normalReviewEvidence(t, f, 1)
	base := f.server.managementStore()
	f.server.management = &slowReadOnlyReviewRepo{managementRepository: base, cursor: firstCursor}
	start := time.Now()
	if err := f.server.reviewBatch(t.Context()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("injected slow rule was not bounded", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("local deadline did not preserve next-slot progress")
	}
	if got := automationStatus(t, f); got.Rule.Cursor != firstCursor || len(got.Runs) != 0 {
		t.Fatal("timed out rule advanced uncommitted work")
	}
	var secondCount int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM review_runs WHERE slot=2 AND event=?`, second).Scan(&secondCount); err != nil || secondCount != 1 {
		t.Fatal("other lane did not receive its share", err)
	}
	f.server.management = base
	var expires int64
	if err := f.server.Store.DB.QueryRow(`SELECT expires_ms FROM review_readonly_claims WHERE slot=1 AND active=1`).Scan(&expires); err != nil {
		t.Fatal("timed out rule did not retain fenced claim", err)
	}
	if wait := time.Until(time.UnixMilli(expires)); wait > 0 {
		time.Sleep(wait + 10*time.Millisecond)
	}
	if err := f.server.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := automationStatus(t, f)
	if len(got.Runs) != 2 || got.Runs[0].Event != second || got.Runs[1].Event != first {
		t.Fatal("timed out read-only work did not recover", got.Runs)
	}
	t.Log("repository wait fault was bounded; next rule committed real work and first cursor recovered without duplicate receipts")
}

// Uses the normal five-second production ticker and actual loopback intake.
// The full profile includes the original steady, burst, and recovery phases.
// It measures the local read-only lane, without model or cluster scheduling.
func TestReadOnlyReviewLanePacedEightRuleEvidence(t *testing.T) {
	mode := os.Getenv("SAHARA_E36_PACED")
	if mode != "1" && mode != "full" {
		t.Skip("set SAHARA_E36_PACED=1 or full for actual timed local load")
	}
	steady, burst, recovery := 30, 12, 0
	deadline := 2 * time.Minute
	if mode == "full" {
		steady, burst, recovery = 600, 120, 300
		deadline = 34 * time.Minute
	}
	total := steady + burst + recovery
	arrivalOffset := func(i int) time.Duration {
		if i < steady {
			return time.Duration(2*i) * time.Second
		}
		if i < steady+burst {
			return time.Duration(2*steady+i-steady) * time.Second
		}
		return time.Duration(2*steady+burst+2*(i-steady-burst)) * time.Second
	}
	f := newControlFixture(t)
	for slot := 1; slot <= 8; slot++ {
		setReviewLaneRule(t, f, slot, false)
	}
	local := httptest.NewServer(f.server.Handler)
	defer local.Close()
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go f.server.reviewLoop(ctx, done)
	defer func() { cancel(); <-done }()
	type arrival struct {
		at, planned time.Time
		steady      bool
	}
	type work struct {
		slot  int
		event string
	}
	type completion struct {
		at       time.Time
		sequence int64
		digest   string
	}
	arrivals := map[string]arrival{}
	seen := map[work]completion{}
	var lastSequence [8]int64
	start := time.Now()
	burstEnd := start.Add(arrivalOffset(steady + burst))
	profileEnd := start.Add(arrivalOffset(total))
	load := time.NewTimer(0)
	defer load.Stop()
	var intake <-chan time.Time = load.C
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	timeout := time.NewTimer(deadline)
	defer timeout.Stop()
	var latest, completed, firstDrained time.Time
	var maxIntakeDelay, maxAdmissionDelay time.Duration
	var lateAdmissions int
	for len(seen) < 8*total || mode == "full" && completed.Before(profileEnd) {
		select {
		case <-timeout.C:
			t.Fatalf("timed normal work did not drain: submitted=%d completed=%d", len(arrivals), len(seen))
		case <-intake:
			i := len(arrivals)
			planned := start.Add(arrivalOffset(i))
			maxIntakeDelay = max(maxIntakeDelay, time.Since(planned))
			obs := normalReviewObservation(i)
			body, err := json.Marshal(obs)
			if err != nil {
				t.Fatal(err)
			}
			req, err := http.NewRequestWithContext(ctx, "POST", local.URL+"/internal/v1/interact", bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.node)
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil || res.StatusCode != 200 {
				t.Fatalf("normal local evidence: status=%d err=%v bytes=%d", res.StatusCode, err, len(raw))
			}
			latest = time.Now()
			admissionDelay := latest.Sub(planned)
			maxAdmissionDelay = max(maxAdmissionDelay, admissionDelay)
			if admissionDelay >= time.Second {
				lateAdmissions++
			}
			arrivals[obs.EventID.String()] = arrival{at: latest, planned: planned, steady: i < steady}
			if mode == "full" && (i+1)%60 == 0 {
				t.Logf("admissions=%d observed_completions=%d elapsed_ms=%d late_admissions=%d", i+1, len(seen), latest.Sub(start).Milliseconds(), lateAdmissions)
			}
			if i+1 == total {
				intake = nil
				continue
			}
			next := start.Add(arrivalOffset(i + 1))
			load.Reset(time.Until(next))
		case <-poll.C:
			rows, err := f.server.Store.DB.QueryContext(ctx, `SELECT slot,event,version,seq,record FROM review_runs WHERE
 (slot=1 AND seq>?) OR (slot=2 AND seq>?) OR (slot=3 AND seq>?) OR (slot=4 AND seq>?) OR
 (slot=5 AND seq>?) OR (slot=6 AND seq>?) OR (slot=7 AND seq>?) OR (slot=8 AND seq>?) ORDER BY slot,seq`,
				lastSequence[0], lastSequence[1], lastSequence[2], lastSequence[3],
				lastSequence[4], lastSequence[5], lastSequence[6], lastSequence[7])
			if err != nil {
				t.Fatal(err)
			}
			observed := time.Now()
			for rows.Next() {
				var key work
				var version int
				var sequence int64
				var record []byte
				if err = rows.Scan(&key.slot, &key.event, &version, &sequence, &record); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				if _, valid := arrivals[key.event]; !valid || key.slot < 1 || key.slot > 8 || version != 1 {
					rows.Close()
					t.Fatal("unexpected task or review scope in local workload")
				}
				if _, exists := seen[key]; exists || sequence <= lastSequence[key.slot-1] {
					rows.Close()
					t.Fatal("duplicate or out-of-order committed review")
				}
				lastSequence[key.slot-1] = sequence
				digest := sha256.Sum256(record)
				seen[key] = completion{at: observed, sequence: sequence, digest: hex.EncodeToString(digest[:])}
			}
			if err = rows.Err(); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			rows.Close()
			completed = time.Now()
			if firstDrained.IsZero() && !completed.Before(burstEnd) && len(arrivals) >= steady+burst && len(seen) == 8*len(arrivals) {
				firstDrained = completed
			}
		}
	}
	var maxP95 time.Duration
	for slot := 1; slot <= 8; slot++ {
		var waits []time.Duration
		for id, input := range arrivals {
			at, ok := seen[work{slot: slot, event: id}]
			if !ok {
				t.Fatalf("slot %d lost a normal review", slot)
			}
			if input.steady {
				waits = append(waits, max(0, at.at.Sub(input.at)))
			}
		}
		slices.Sort(waits)
		p95 := waits[(95*len(waits)+99)/100-1]
		maxP95 = max(maxP95, p95)
		t.Logf("slot=%d steady=%d burst=%d recovery=%d steady_p95_ms=%d", slot, len(waits), burst, recovery, p95.Milliseconds())
	}
	drain := completed.Sub(latest)
	var reservations int
	if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE action IN ('model_call_reserved','model_call')`).Scan(&reservations); err != nil || reservations != 0 {
		t.Fatal("normal review used model reservation", err)
	}
	if ok, err := f.server.Store.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("audit chain", err)
	}
	type arrivalEvidence struct {
		Sequence   int64 `json:"sequence"`
		PlannedMS  int64 `json:"planned_ms"`
		AcceptedUS int64 `json:"accepted_us"`
	}
	type completionEvidence struct {
		Slot         int    `json:"slot"`
		Sequence     int64  `json:"sequence"`
		ObservedUS   int64  `json:"observed_us"`
		AuditID      int64  `json:"audit_id"`
		RecordSHA256 string `json:"record_sha256"`
	}
	inputEvidence := make([]arrivalEvidence, 0, len(arrivals))
	outputEvidence := make([]completionEvidence, 0, len(seen))
	bySequence := make(map[int64]string, len(arrivals))
	rows, err := f.server.Store.DB.QueryContext(ctx, `SELECT sequence,source_id FROM siem_offsets WHERE kind='interaction' ORDER BY sequence`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var sequence int64
		var event string
		if err := rows.Scan(&sequence, &event); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		if input, ok := arrivals[event]; ok {
			bySequence[sequence] = event
			inputEvidence = append(inputEvidence, arrivalEvidence{Sequence: sequence, PlannedMS: input.planned.Sub(start).Milliseconds(), AcceptedUS: input.at.Sub(start).Microseconds()})
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(bySequence) != total {
		t.Fatal("actual admission stream differs from the planned work", len(bySequence), err)
	}
	rows, err = f.server.Store.DB.QueryContext(ctx, `SELECT id,detail FROM audit WHERE action='review_local_run_committed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	settled := make(map[work]bool, len(seen))
	for rows.Next() {
		var auditID int64
		var raw string
		var receipt struct {
			Slot         int    `json:"slot"`
			Sequence     int64  `json:"sequence"`
			Version      int    `json:"version"`
			RecordSHA256 string `json:"record_sha256"`
			Source       string `json:"source"`
			Reserved     bool   `json:"reserved"`
		}
		if err := rows.Scan(&auditID, &raw); err != nil || json.Unmarshal([]byte(raw), &receipt) != nil {
			rows.Close()
			t.Fatal("invalid committed audit receipt", err)
		}
		key := work{slot: receipt.Slot, event: bySequence[receipt.Sequence]}
		material, exists := seen[key]
		if !exists || settled[key] || receipt.Version != 1 || material.sequence != receipt.Sequence || material.digest != receipt.RecordSHA256 || receipt.Source != "deterministic" || receipt.Reserved {
			rows.Close()
			t.Fatal("signed local receipt does not match exactly one observed completion", receipt)
		}
		settled[key] = true
		outputEvidence = append(outputEvidence, completionEvidence{Slot: key.slot, Sequence: receipt.Sequence, ObservedUS: material.at.Sub(start).Microseconds(), AuditID: auditID, RecordSHA256: receipt.RecordSHA256})
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(settled) != 8*total {
		t.Fatal("signed completion coverage differs from observed review results", len(settled), err)
	}
	var omissions int
	if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT
 (SELECT count(*) FROM review_skips) + (SELECT count(*) FROM audit WHERE action IN ('review_task_unavailable','review_stream_gap'))`).Scan(&omissions); err != nil || omissions != 0 {
		t.Fatal("normal workload recorded an unexpected omission", omissions, err)
	}
	t.Logf("signed_completion_receipts=%d admitted_sequences=%d unexpected_omissions=%d", len(settled), len(bySequence), omissions)
	t.Logf("actual elapsed_ms=%d completed=%d expected=%d final_drain_ms=%d max_intake_delay_ms=%d max_admission_delay_ms=%d late_admissions=%d poll_interval_ms=250 model_reservations=%d", completed.Sub(start).Milliseconds(), len(seen), 8*total, drain.Milliseconds(), maxIntakeDelay.Milliseconds(), maxAdmissionDelay.Milliseconds(), lateAdmissions, reservations)
	if path := os.Getenv("SAHARA_E36_TRACE"); path != "" {
		var drainUS *int64
		if !firstDrained.IsZero() {
			value := firstDrained.Sub(burstEnd).Microseconds()
			drainUS = &value
		}
		trace, err := json.Marshal(map[string]any{
			"format": "sahara-local-review-pacing-v1", "mode": mode,
			"steady": steady, "burst": burst, "recovery": recovery,
			"elapsed_us": completed.Sub(start).Microseconds(), "burst_drain_us": drainUS,
			"model_reservations": reservations, "unexpected_omissions": omissions,
			"audit_verified": true, "arrivals": inputEvidence, "completions": outputEvidence,
		})
		if err != nil {
			t.Fatal(err)
		}
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, err = file.Write(trace)
		if err := errors.Join(err, file.Sync(), file.Close()); err != nil {
			t.Fatal(err)
		}
	}
	if mode == "full" {
		if firstDrained.IsZero() {
			t.Fatal("no observed drain after burst")
		}
		burstDrain := firstDrained.Sub(burstEnd)
		t.Logf("full measured burst_drain_ms=%d", burstDrain.Milliseconds())
		if completed.Before(profileEnd) || maxP95 > 30*time.Second || burstDrain > 10*time.Minute || lateAdmissions != 0 {
			t.Fatalf("full real workload exceeded limits: max_p95=%s burst_drain=%s max_admission_delay=%s", maxP95, burstDrain, maxAdmissionDelay)
		}
	} else if maxP95 > 30*time.Second || drain > 30*time.Second || maxIntakeDelay > 250*time.Millisecond {
		t.Fatalf("short real workload exceeded limits: max_p95=%s drain=%s max_intake_delay=%s", maxP95, drain, maxIntakeDelay)
	}
}
