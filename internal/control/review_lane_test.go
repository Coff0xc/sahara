package control

import (
	"bytes"
	"context"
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
	if err := f.server.reviewBatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	got := automationStatus(t, f)
	if len(got.Runs) != 2 || got.Runs[0].Event != second || got.Runs[1].Event != first {
		t.Fatal("timed out read-only work did not recover", got.Runs)
	}
	t.Log("repository wait fault was bounded; next rule committed real work and first cursor recovered without duplicate receipts")
}

// This optional timed smoke uses the normal five-second production ticker and
// actual loopback intake. It is shorter than the original E36 twenty-minute
// workload and does not exercise cluster scheduling or model processing.
func TestReadOnlyReviewLanePacedEightRuleEvidence(t *testing.T) {
	if os.Getenv("SAHARA_E36_PACED") != "1" {
		t.Skip("set SAHARA_E36_PACED=1 for actual timed local load")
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
	const steady, burst = 30, 12
	type arrival struct {
		at     time.Time
		steady bool
	}
	type work struct {
		slot  int
		event string
	}
	arrivals := map[string]arrival{}
	seen := map[work]time.Time{}
	start := time.Now()
	load := time.NewTimer(0)
	defer load.Stop()
	var intake <-chan time.Time = load.C
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	timeout := time.NewTimer(2 * time.Minute)
	defer timeout.Stop()
	var latest, completed time.Time
	var maxIntakeDelay time.Duration
	for len(seen) < 8*(steady+burst) {
		select {
		case <-timeout.C:
			t.Fatalf("timed normal work did not drain: submitted=%d completed=%d", len(arrivals), len(seen))
		case <-intake:
			i := len(arrivals)
			planned := start.Add(time.Duration(i) * 2 * time.Second)
			if i >= steady {
				planned = start.Add(time.Minute + time.Duration(i-steady)*time.Second)
			}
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
			arrivals[obs.EventID.String()] = arrival{at: latest, steady: i < steady}
			if i+1 == steady+burst {
				intake = nil
				continue
			}
			next := start.Add(time.Duration(i+1) * 2 * time.Second)
			if i+1 >= steady {
				next = start.Add(time.Minute + time.Duration(i+1-steady)*time.Second)
			}
			load.Reset(time.Until(next))
		case <-poll.C:
			rows, err := f.server.Store.DB.QueryContext(ctx, `SELECT slot,event,version FROM review_runs ORDER BY slot,seq`)
			if err != nil {
				t.Fatal(err)
			}
			observed := time.Now()
			for rows.Next() {
				var key work
				var version int
				if err = rows.Scan(&key.slot, &key.event, &version); err != nil {
					rows.Close()
					t.Fatal(err)
				}
				if _, valid := arrivals[key.event]; !valid || key.slot < 1 || key.slot > 8 || version != 1 {
					rows.Close()
					t.Fatal("unexpected task or review scope in local workload")
				}
				if _, exists := seen[key]; !exists {
					seen[key] = observed
				}
			}
			if err = rows.Err(); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			rows.Close()
			completed = time.Now()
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
				waits = append(waits, max(0, at.Sub(input.at)))
			}
		}
		slices.Sort(waits)
		p95 := waits[(95*len(waits)+99)/100-1]
		maxP95 = max(maxP95, p95)
		t.Logf("slot=%d steady=%d burst=%d steady_p95_ms=%d", slot, len(waits), burst, p95.Milliseconds())
	}
	drain := completed.Sub(latest)
	var reservations int
	if err := f.server.Store.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM audit WHERE action IN ('model_call_reserved','model_call')`).Scan(&reservations); err != nil || reservations != 0 {
		t.Fatal("normal review used model reservation", err)
	}
	if maxP95 > 30*time.Second || drain > 30*time.Second || maxIntakeDelay > 250*time.Millisecond {
		t.Fatalf("short real workload exceeded limits: max_p95=%s drain=%s max_intake_delay=%s", maxP95, drain, maxIntakeDelay)
	}
	if ok, err := f.server.Store.VerifyAudit(ctx); err != nil || !ok {
		t.Fatal("audit chain", err)
	}
	t.Logf("actual elapsed_ms=%d completed=%d expected=%d drain_ms=%d max_intake_delay_ms=%d poll_interval_ms=250 model_reservations=%d", completed.Sub(start).Milliseconds(), len(seen), 8*(steady+burst), drain.Milliseconds(), maxIntakeDelay.Milliseconds(), reservations)
}
