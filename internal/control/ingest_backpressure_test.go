package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Hold an actual SQLite write, not a replacement for the production writer.
func holdIngestTestWriter(t *testing.T, s *store.Store) func() {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.Write(t.Context(), func(*sql.Tx) error {
			close(entered)
			<-release
			return nil
		})
	}()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("writer did not enter: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("writer did not enter")
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			close(release)
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(15 * time.Second):
				t.Error("writer did not finish")
			}
		})
	}
}

func waitForIngressBatch(t *testing.T, meter *ingressMeter) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if meter.mu.TryLock() {
			frozen := meter.flushingUntil != 0
			meter.mu.Unlock()
			if frozen {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("telemetry batch did not freeze without holding the ring lock")
}

func TestIngestBackpressureRespondsDuringWriterAndTelemetryPressure(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.IngressAdmissionSLOBPS = 10000
		cfg.IngressHandlerSLOBPS = 10000
	})
	s := f.server.Store
	release := holdIngestTestWriter(t, s)
	limit := s.WriteWait().IngestPendingLimit
	results := make(chan error, limit)
	var callers sync.WaitGroup
	defer func() {
		release()
		callers.Wait()
	}()
	for range limit {
		callers.Go(func() {
			results <- s.Ingest(t.Context(), func(*sql.Tx) error { return nil })
		})
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.WriteWait().IngestPending != limit {
		if time.Now().After(deadline) {
			t.Fatalf("queue failed to fill: %+v", s.WriteWait())
		}
		time.Sleep(time.Millisecond)
	}
	m := &f.server.telemetryMeter
	start := time.Unix(0, m.since).UTC()
	// Preload the real receipt ring to its ordinary flush threshold. Verify
	// that the next refused HTTP request can return even when it would have
	// triggered a synchronous flush and the writer cannot make progress.
	for range 127 {
		m.record(ingressReceipt{state: refusedIngress})
	}
	observation := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64),
		PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	refuse := func() {
		t.Helper()
		done := make(chan *httptest.ResponseRecorder, 1)
		callers.Go(func() {
			done <- f.request(t, http.MethodPost, "/internal/v1/interact", f.node, observation)
		})
		select {
		case r := <-done:
			if r.Code != http.StatusServiceUnavailable || r.Header().Get("Retry-After") != "1" || !strings.Contains(r.Body.String(), `"code":"ingest_queue_full"`) {
				t.Fatalf("wrong queue refusal: %d %s %v", r.Code, r.Body.String(), r.Header())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("HTTP queue refusal waited for the writer")
		}
	}
	refuse()
	// Now keep a real telemetry flush pending behind that same held writer.
	// A second HTTP refusal must still record without waiting for m.mu.
	flushed := make(chan struct{})
	callers.Go(func() { f.server.tryFlushIngress(); close(flushed) })
	waitForIngressBatch(t, m)
	refuse()
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	if metrics.Code != http.StatusOK {
		t.Fatalf("metrics: %d", metrics.Code)
	}
	for _, line := range []string{
		fmt.Sprintf("sahara_control_ingest_pending %d\n", limit),
		fmt.Sprintf("sahara_control_ingest_pending_limit %d\n", limit),
		"sahara_control_ingest_in_flight 0\n",
		"sahara_control_ingest_queue_refusals_total 2\n",
		"sahara_events_capacity_refusals_total 0\n",
		"sahara_control_replica_refusals_total 0\n",
	} {
		if !strings.Contains(metrics.Body.String(), line) {
			t.Fatalf("missing metric %q", line)
		}
	}
	var count int
	if err := s.DB.QueryRowContext(t.Context(), "SELECT count(*) FROM events WHERE id=?", observation.EventID.String()).Scan(&count); err != nil || count != 0 {
		t.Fatalf("refusal committed the observation: %d %v", count, err)
	}
	release()
	for range limit {
		select {
		case err := <-results:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("queue did not drain")
		}
	}
	<-flushed
	if r := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, observation); r.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", r.Code, r.Body.String())
	}
	f.server.flushIngress()
	end := time.Now().UTC().Add(time.Millisecond)
	for time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	report := readTelemetry(t, f, "?from="+start.Format(time.RFC3339Nano)+"&until="+end.Format(time.RFC3339Nano))
	totals := report.Stages.Ingress
	if report.Totals.Records != 1 || totals.Received != 130 || totals.Persisted != 130 || totals.Refused != 127 || totals.Failed != 2 || totals.Capacity != 0 || totals.Replica != 0 || totals.Accepted != 1 || totals.Ack != 1 || totals.State != "complete" {
		t.Fatalf("unexpected queue and telemetry outcomes: %+v", totals)
	}
	for _, level := range []ingressSLI{report.Stages.IngressSLIs.Admission, report.Stages.IngressSLIs.HandlerCompletion} {
		if level.EligibleAttempts != 3 || level.Successful != 1 || level.Failed != 2 || level.ExcludedRefusals != 127 || level.ErrorBudget == nil || level.ErrorBudget.ConsumedFailures != 2 || level.ErrorBudget.Met {
			t.Fatalf("backpressure did not consume the service error budget: %+v", level)
		}
	}
}

func TestControlWriteQueuePressureAndRecovery(t *testing.T) {
	f := newControlFixture(t)
	s := f.server.Store
	before := s.WriteWait()
	held := holdIngestTestWriter(t, s)
	queued, cancel := context.WithCancel(t.Context())
	limit := before.WriteOrdinaryPendingLimit
	results := make(chan error, limit)
	var callers sync.WaitGroup
	var unexpected atomic.Int32
	defer func() { cancel(); held(); callers.Wait() }()
	for range limit {
		callers.Go(func() {
			results <- s.Write(queued, func(*sql.Tx) error { unexpected.Add(1); return nil })
		})
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.WriteWait().WriteOrdinaryPending != limit {
		if time.Now().After(deadline) {
			t.Fatalf("ordinary write queue failed to fill: %+v", s.WriteWait())
		}
		time.Sleep(time.Millisecond)
	}
	listener := httptest.NewServer(f.server.Handler)
	defer listener.Close()
	send := func() (int, string) {
		t.Helper()
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		r, err := http.NewRequestWithContext(ctx, http.MethodPost, listener.URL+"/internal/v1/heartbeat",
			strings.NewReader(`{"sensor_id":"edge-01-http","pending":77}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+f.node)
		r.Header.Set("Content-Type", "application/json")
		response, err := listener.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode == http.StatusServiceUnavailable {
			if response.Header.Get("Retry-After") != "1" {
				t.Fatal("ordinary write refusal lacked retry information")
			}
			var body struct {
				Detail struct {
					Code string `json:"code"`
				} `json:"detail"`
			}
			if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			return response.StatusCode, body.Detail.Code
		}
		return response.StatusCode, ""
	}
	if status, code := send(); status != http.StatusServiceUnavailable || code != "write_queue_full" {
		t.Fatalf("unexpected ordinary write response: %d %q", status, code)
	}
	metrics := f.request(t, http.MethodGet, "/metrics", f.admin, nil)
	for _, line := range []string{
		fmt.Sprintf("sahara_control_write_pending %d\n", limit),
		fmt.Sprintf("sahara_control_write_ordinary_pending %d\n", limit),
		fmt.Sprintf("sahara_control_write_ordinary_pending_limit %d\n", limit),
		"sahara_control_write_queue_refusals_total 1\n",
		"sahara_control_ingest_queue_refusals_total 0\n",
		"sahara_storage_failures_total 0\n",
		"sahara_control_replica_refusals_total 0\n",
	} {
		if metrics.Code != 200 || !strings.Contains(metrics.Body.String(), line) {
			t.Fatalf("missing or wrong metric %q", line)
		}
	}
	var saved int
	if err := s.DB.QueryRow("SELECT COUNT(*) FROM sensors WHERE id='edge-01-http' AND pending=77").Scan(&saved); err != nil || saved != 0 {
		t.Fatal("refused heartbeat persisted", saved, err)
	}
	cancel()
	for range limit {
		select {
		case err := <-results:
			if !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancelled ordinary writes remained behind the holder")
		}
	}
	if w := s.WriteWait(); w.WritePending != 0 || w.WriteOrdinaryPending != 0 || w.WriteOldestWaitNanos != 0 || w.WriteCanceledBeforeAcquire-before.WriteCanceledBeforeAcquire != limit || unexpected.Load() != 0 {
		t.Fatalf("wrong canceled writer state: %+v callbacks=%d", w, unexpected.Load())
	}
	held()
	if status, code := send(); status != http.StatusOK {
		t.Fatalf("heartbeat retry failed: %d %q", status, code)
	}
	if err := s.DB.QueryRow("SELECT pending FROM sensors WHERE id='edge-01-http'").Scan(&saved); err != nil || saved != 77 {
		t.Fatal("retried heartbeat did not persist", saved, err)
	}
}

func TestIngressFlushBudgetCancelsWriterWait(t *testing.T) {
	f := newControlFixture(t)
	s, m := f.server.Store, &f.server.telemetryMeter
	start := time.Unix(0, m.since).UTC()
	m.record(ingressReceipt{state: refusedIngress})
	release := holdIngestTestWriter(t, s)
	defer release()
	before := s.WriteWait()
	done := make(chan struct{})
	go func() { f.server.flushIngress(); close(done) }()
	waitForIngressBatch(t, m)
	m.record(ingressReceipt{state: failedIngress})
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("telemetry write exceeded the queue cancellation budget")
	}
	if w := s.WriteWait(); w.WritePending != 0 || w.IngressFlush != before.IngressFlush || w.WriteCanceledBeforeAcquire-before.WriteCanceledBeforeAcquire != 1 {
		t.Fatalf("timed-out telemetry reached the transaction or retained a queue slot: %+v", w)
	}
	m.mu.Lock()
	retained, failures := len(m.receipts), m.writeFailures
	m.mu.Unlock()
	if retained != 2 || failures != 1 {
		t.Fatalf("telemetry timeout lost pending receipts: %d failures=%d", retained, failures)
	}
	release()
	f.server.flushIngress()
	report := readTelemetry(t, f, "?from="+start.Format(time.RFC3339Nano)+"&until="+time.Now().UTC().Format(time.RFC3339Nano))
	if got := report.Stages.Ingress; got.Persisted != 2 || got.Received != 2 || got.Refused != 1 || got.Failed != 1 || got.CoverageGaps != 0 || got.WriteFailures != 1 {
		t.Fatalf("telemetry retry did not preserve both receipts: %+v", got)
	}
}

func TestIngressFlushFailureRetainsArrivalsDuringFrozenBatch(t *testing.T) {
	f := newControlFixture(t)
	s, m := f.server.Store, &f.server.telemetryMeter
	start := time.Unix(0, m.since).UTC()
	m.record(ingressReceipt{state: refusedIngress})
	f.server.flushIngress() // initialize the real receipts table
	if _, err := s.DB.ExecContext(t.Context(), "CREATE TRIGGER fail_ingress BEFORE INSERT ON ingress_batches BEGIN SELECT RAISE(ABORT, 'fixture flush refusal'); END"); err != nil {
		t.Fatal(err)
	}
	release := holdIngestTestWriter(t, s)
	flushed := make(chan struct{})
	var callers sync.WaitGroup
	defer func() { release(); callers.Wait() }()
	m.record(ingressReceipt{state: admittedIngress})
	callers.Go(func() { f.server.tryFlushIngress(); close(flushed) })
	waitForIngressBatch(t, m)
	m.record(ingressReceipt{state: failedIngress})
	release()
	<-flushed
	if m.writeFailures != 1 || m.flushingUntil != 0 || len(m.receipts) != 2 {
		t.Fatalf("failed flush did not keep both intervals: failures=%d cutoff=%d receipts=%d", m.writeFailures, m.flushingUntil, len(m.receipts))
	}
	if _, err := s.DB.ExecContext(t.Context(), "DROP TRIGGER fail_ingress"); err != nil {
		t.Fatal(err)
	}
	f.server.flushIngress()
	end := time.Now().UTC().Add(time.Millisecond)
	for time.Now().Before(end) {
		time.Sleep(time.Millisecond)
	}
	got := readTelemetry(t, f, "?from="+start.Format(time.RFC3339Nano)+"&until="+end.Format(time.RFC3339Nano)).Stages.Ingress
	if got.Received != 3 || got.Persisted != 3 || got.State != "complete" || got.Refused != 1 || got.Accepted != 1 || got.Failed != 1 || got.WriteFailures != 1 {
		t.Fatalf("retry did not preserve exact outcomes: %+v", got)
	}
}

func TestIngressFlushPreservesWrappedRingCoverageGap(t *testing.T) {
	f := newControlFixture(t)
	s, m := f.server.Store, &f.server.telemetryMeter
	// Advance a local fixture clock on every receipt, so the expected
	// retained interval and the exact missing prefix can be independently
	// computed even on a host with coarse wall-clock resolution.
	base := time.Now().Add(-time.Second).UnixNano()
	var clock atomic.Int64
	clock.Store(base)
	m.mu.Lock()
	m.clock = func() time.Time { return time.Unix(0, clock.Load()) }
	m.since = base
	m.mu.Unlock()
	for range 4 {
		clock.Add(10)
		m.record(ingressReceipt{state: admittedIngress})
	}
	release := holdIngestTestWriter(t, s)
	var callers sync.WaitGroup
	defer func() { release(); callers.Wait() }()
	flushed := make(chan struct{})
	callers.Go(func() { f.server.tryFlushIngress(); close(flushed) })
	waitForIngressBatch(t, m)
	for range maxReceipts + 5 {
		clock.Add(10)
		m.record(ingressReceipt{state: failedIngress})
	}
	release()
	<-flushed
	// All four old receipts were committed, but five newer receipts were
	// overwritten. The remaining new records must start with receipt six.
	if len(m.receipts) != maxReceipts || m.next != 0 || m.since != base+9*10+1 || m.receipts[0].at != base+10*10 {
		t.Fatalf("wrapped ring lost its correct boundary: len=%d next=%d floor=%d first=%d", len(m.receipts), m.next, m.since-base, m.receipts[0].at-base)
	}
	f.server.flushIngress()
	result, err := f.server.ingressHistory(t.Context(), analytics.Window{From: time.Unix(0, base), Until: time.Unix(0, clock.Load()+1)})
	if err != nil || result.Received != maxReceipts+4 || result.Persisted != maxReceipts+4 || result.Accepted != 4 || result.Failed != maxReceipts || result.CoverageGaps != 1 || result.State != "partial" {
		t.Fatalf("overwritten receipts must leave an observable gap: %+v %v", result, err)
	}
}
