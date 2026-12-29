package sensor

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

type readCollector struct {
	t                                         *testing.T
	cfg                                       config.Config
	plan                                      swarm.Program
	mu                                        sync.Mutex
	failObservation, failBatch, failHeartbeat bool
	rejectID                                  string
	rejectStatus                              int
	ackOverride                               string
	events                                    map[string]bool
	attempts                                  []swarm.ReadBatch
	accepted                                  []swarm.ReadOutcome
}

func newReadCollector(t *testing.T) *readCollector {
	cfg := config.Defaults()
	cfg.NodeID, cfg.SensorID, cfg.StateDir = "edge", "edge-http", t.TempDir()
	cfg.SensorToken, cfg.PrivacyKey, cfg.PersonaSeed = strings.Repeat("s", 40), strings.Repeat("p", 40), strings.Repeat("b", 64)
	var err error
	cfg.EvidenceKey, err = fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	h := &readCollector{t: t, cfg: cfg, events: map[string]bool{}, plan: swarm.Program{Services: []string{"crm"}, Generation: 5, Revision: 3, ReadResultsVersion: 2}}
	server := httptest.NewServer(h)
	t.Cleanup(server.Close)
	h.cfg.ControlURL = server.URL
	return h
}

func (h *readCollector) open() *Runtime {
	h.t.Helper()
	v, err := NewHTTP(h.t.Context(), h.cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = v.Close() })
	return v
}

func (h *readCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer "+h.cfg.SensorToken {
		h.t.Error("missing node authentication")
	}
	switch r.URL.Path {
	case "/internal/v1/heartbeat":
		if h.failHeartbeat {
			w.WriteHeader(503)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "swarm": h.plan})
	case "/internal/v1/policy":
		_ = json.NewEncoder(w).Encode(model.Policy{Version: 1, Mode: "observe", SamplePercent: 100})
	case "/internal/v1/directives":
		_ = json.NewEncoder(w).Encode(directiveEnvelope{Items: []Directive{}, ServerTime: model.Epoch(time.Now())})
	case "/internal/v1/interact":
		var obs model.Observation
		if json.NewDecoder(r.Body).Decode(&obs) != nil {
			h.t.Error("bad original")
		}
		if h.failObservation {
			w.WriteHeader(500)
			return
		}
		opened, err := evidence.Open(h.cfg.EvidenceKey, obs.Evidence)
		summary := string(obs.Method) + " /crm/api/accounts · crm"
		sum := sha256.Sum256([]byte(swarm.ReadEvidenceInput(summary, 5, 3)))
		if err != nil || opened.Summary != summary || opened.InputSHA256 != hex.EncodeToString(sum[:]) {
			h.t.Error("missing admission digest")
		}
		h.events[obs.EventID.String()] = true
		acceptReplay(w, r)
	case "/internal/v1/swarm/read-results":
		var batch swarm.ReadBatch
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if r.Method != http.MethodPost || dec.Decode(&batch) != nil || !batch.Valid() || batch.SensorID != h.cfg.SensorID || batch.Generation != 5 || h.plan.ReadResultsVersion != 2 {
			h.t.Error("invalid or unnegotiated batch")
		}
		h.attempts = append(h.attempts, batch)
		for _, o := range batch.Outcomes {
			if !h.events[o.EventID] || o.Revision != 3 {
				h.t.Error("outcome before its original or revision changed")
			}
			if o.EventID == h.rejectID {
				w.WriteHeader(h.rejectStatus)
				return
			}
		}
		if h.failBatch {
			w.WriteHeader(503)
			return
		}
		h.accepted = append(h.accepted, batch.Outcomes...)
		if h.ackOverride != "" {
			_, _ = w.Write([]byte(h.ackOverride))
			return
		}
		_ = json.NewEncoder(w).Encode(batch.Acknowledgement(len(batch.Outcomes)))
	default:
		h.t.Errorf("unexpected request %s", r.URL.Path)
		w.WriteHeader(404)
	}
}

func readRequest(v *Runtime) int {
	return performRequest(v, "GET", "/crm/api/accounts?discard=private", nil, "192.0.2.4:1234", nil).Code
}

func TestSwarmReadRequiresExactAcknowledgement(t *testing.T) {
	h := newReadCollector(t)
	v := h.open()
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil || readRequest(v) != 200 {
		t.Fatal("no resource read", err)
	}
	b, err := v.Outbox.NextReadBatch(ctx, h.cfg.SensorID, 5, time.Now())
	if err != nil || len(b.Outcomes) != 1 {
		t.Fatal("missing queued read", err)
	}
	old := b
	old.Generation++
	digest := b.Acknowledgement(0).Batch
	replies := []string{"{}", "partial",
		`{"accepted":1,"batch_sha256":"` + digest + `"}`,
		`{"accepted":1,"added":null,"batch_sha256":"` + digest + `"}`,
	}
	for _, ack := range []swarm.ReadAcknowledgement{old.Acknowledgement(1), b.Acknowledgement(2), {Accepted: 0, Batch: b.Acknowledgement(0).Batch}} {
		raw, _ := json.Marshal(ack)
		replies = append(replies, string(raw))
	}
	for _, reply := range replies {
		h.ackOverride = reply
		if err := v.Synchronize(ctx); err == nil {
			t.Fatal("accepted unverified acknowledgement")
		}
		pending, err := v.Outbox.NextReadBatch(ctx, h.cfg.SensorID, 5, time.Now())
		if err != nil || len(pending.Outcomes) != 1 || pending.Outcomes[0] != b.Outcomes[0] {
			t.Fatal("pending result lost or altered", err)
		}
	}
	raw, _ := json.Marshal(b.Acknowledgement(0))
	h.ackOverride = string(raw)
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	if pending, err := v.Outbox.NextReadBatch(ctx, h.cfg.SensorID, 5, time.Now()); err != nil || len(pending.Outcomes) != 0 {
		t.Fatal("verified duplicate not cleared", err)
	}
}

func TestSwarmReadRestartAndReplay(t *testing.T) {
	h := newReadCollector(t)
	v := h.open()
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	for i := range swarm.ReadBatchLimit + 3 {
		if code := readRequest(v); code != 200 {
			t.Fatalf("read %d: %d", i, code)
		}
	}
	if s := v.swarm.snapshot(); len(s.ReadResults.Recent) != 8 || s.Counts["crm"] != 35 {
		t.Fatal("diagnostic counts lost")
	}
	h.failBatch = true
	if err := v.Synchronize(ctx); err == nil || len(h.attempts) != 1 || len(h.attempts[0].Outcomes) != 32 {
		t.Fatal("failed batch should be retained")
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	v = h.open()
	h.failBatch, h.failHeartbeat = false, true
	if err := v.Synchronize(ctx); err == nil || len(h.attempts) != 1 {
		t.Fatal("replayed without successful heartbeat")
	}
	h.failHeartbeat = false
	h.plan.ReadResultsVersion = 1
	if err := v.Synchronize(ctx); err != nil || len(h.attempts) != 1 {
		t.Fatal("legacy hub received a durable batch", err)
	}
	h.plan.ReadResultsVersion, h.plan.Generation = 2, 6
	if err := v.Synchronize(ctx); err != nil || len(h.attempts) != 1 {
		t.Fatal("old generation was rebound", err)
	}
	h.plan.Generation, h.plan.Revision = 5, 4
	if err := v.Synchronize(ctx); err != nil || len(h.accepted) != 35 || len(h.attempts) != 3 {
		t.Fatal(err, len(h.accepted), len(h.attempts))
	}
	seen := map[string]bool{}
	for i, o := range h.accepted {
		if seen[o.EventID] || o.State != "write_succeeded" || o.Reason != "receipt_unknown" || i < 32 && o != h.attempts[0].Outcomes[i] {
			t.Fatal("changed, duplicate or misclassified replay")
		}
		seen[o.EventID] = true
	}
	if err := v.Synchronize(ctx); err != nil || len(h.attempts) != 3 {
		t.Fatal("acknowledged entries were resent")
	}
}

func TestSwarmReadOfflineOriginalFirst(t *testing.T) {
	h := newReadCollector(t)
	v := h.open()
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	h.failObservation = true
	if readRequest(v) != 503 || v.swarm.snapshot().Counts["crm"] != 0 {
		t.Fatal("queued request credited")
	}
	if err := v.Synchronize(ctx); err == nil || len(h.attempts) != 0 {
		t.Fatal("sent result for undelivered event")
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	h.failObservation = false
	v = h.open()
	if err := v.Synchronize(ctx); err != nil || len(h.accepted) != 1 || h.accepted[0].Reason != "observation_queued" {
		t.Fatal("offline outcome did not follow original", err, h.accepted)
	}
}

func TestSwarmReadIsolateRejectedRecord(t *testing.T) {
	for _, code := range []int{409, 422} {
		t.Run(http.StatusText(code), func(t *testing.T) { checkReadIsolation(t, code) })
	}
}

func checkReadIsolation(t *testing.T, code int) {
	h := newReadCollector(t)
	h.rejectStatus = code
	v := h.open()
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if readRequest(v) != 200 {
			t.Fatal("read failed")
		}
	}
	h.rejectID = v.swarm.snapshot().ReadResults.Recent[1].EventID
	if err := v.Synchronize(ctx); err == nil || len(h.accepted) != 2 {
		t.Fatal("one conflict blocked other results")
	}
	b, err := v.Outbox.NextReadBatch(ctx, h.cfg.SensorID, 5, time.Now().Add(2*payloadRetryDelay))
	if err != nil || len(b.Outcomes) != 1 || b.Outcomes[0].EventID != h.rejectID {
		t.Fatal("conflict was not retained", err, b)
	}
}

func TestSwarmReadStorageFailureAndInterruption(t *testing.T) {
	h := newReadCollector(t)
	v := h.open()
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Outbox.DB.ExecContext(ctx, `CREATE TRIGGER fail_save BEFORE UPDATE ON swarm_read_outbox BEGIN SELECT RAISE(ABORT,'private failure'); END;`); err != nil {
		t.Fatal(err)
	}
	if readRequest(v) != 200 || v.LastError.Load() != "swarm_read_unavailable" || v.swarm.snapshot().Counts["crm"] != 0 {
		t.Fatal("failed finalization not observable or falsely credited")
	}
	if err := v.Synchronize(ctx); err != nil || len(h.attempts) != 0 {
		t.Fatal("active owner leaked incomplete result")
	}
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	v = h.open()
	if err := v.Synchronize(ctx); err != nil || len(h.accepted) != 1 || h.accepted[0].State != "result_unknown" || h.accepted[0].Reason != "interrupted" {
		t.Fatal("restart fabricated or lost an interrupted write", err, h.accepted)
	}
}

func TestSwarmReadBoundedAdmission(t *testing.T) {
	h := newReadCollector(t)
	h.cfg.SpoolLimit = 10
	v := h.open()
	ctx := t.Context()
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		if readRequest(v) != 200 {
			t.Fatal("unexpected refusal")
		}
	}
	if readRequest(v) != 503 || v.LastError.Load() != "swarm_read_queue_full" || len(h.events) != 10 {
		t.Fatal("capacity exceeded or original admitted without result")
	}
	if err := v.Synchronize(ctx); err != nil || len(h.accepted) != 10 || readRequest(v) != 200 {
		t.Fatal("capacity did not recover after ack", err)
	}
}

func TestSwarmReadBatchValidation(t *testing.T) {
	o := swarm.ReadOutcome{EventID: uuid.NewString(), Revision: 1, Service: "crm", Method: "HEAD", State: "write_succeeded", Reason: "receipt_unknown"}
	b := swarm.ReadBatch{SensorID: "edge-http", Generation: 1, Outcomes: []swarm.ReadOutcome{o}}
	if !b.Valid() {
		t.Fatal("valid batch rejected")
	}
	for _, bad := range []swarm.ReadBatch{
		{SensorID: "edge-ssh", Generation: 1, Outcomes: b.Outcomes},
		{SensorID: "edge-http", Generation: 0, Outcomes: b.Outcomes},
		{SensorID: "edge-http", Generation: 1, Outcomes: []swarm.ReadOutcome{o, o}},
		{SensorID: "edge-http", Generation: 1, Outcomes: make([]swarm.ReadOutcome, 33)},
		{SensorID: "edge-http", Generation: 1},
	} {
		if bad.Valid() {
			t.Fatal("invalid batch accepted")
		}
	}
	b.Outcomes[0].Reason = "confirmed"
	if b.Valid() {
		t.Fatal("an HTTP write cannot prove receipt")
	}
}
