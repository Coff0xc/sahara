package notify

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/google/uuid"
)

func TestDispatchLeaseStartsAfterWriterAdmission(t *testing.T) {
	m, db := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	secondStore, err := store.Open(ctx, db.Path, string(db.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	defer secondStore.Close()
	other, err := New(secondStore, "")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	finish := func() { releaseOnce.Do(func() { close(release) }) }
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	defer finish()
	m.Client, other.Client = listener.Client(), listener.Client()
	connector := approved(t, m, listener.URL)
	if err := db.EnqueueNotification(ctx, "leased-fixture", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	// Use an independently controlled clock to deterministically cross both
	// the current lease and rate window while a real transaction is holding
	// the writer. All claims, deliveries, and replies use actual SQLite/HTTP.
	initial := time.Now().UTC().Add(time.Second)
	var millis atomic.Int64
	millis.Store(initial.UnixMilli())
	clock := func() time.Time { return time.UnixMilli(millis.Load()).UTC() }
	m.now, other.now = clock, clock
	entered, unlock := make(chan struct{}), make(chan struct{})
	owner := make(chan error, 1)
	go func() {
		owner <- db.Write(ctx, func(*sql.Tx) error {
			close(entered)
			<-unlock
			return nil
		})
	}()
	<-entered
	var unlockOnce sync.Once
	freeWriter := func() { unlockOnce.Do(func() { close(unlock) }) }
	defer freeWriter()
	done := make(chan error, 1)
	go func() { done <- m.Dispatch(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for db.WriteWait().WritePending != 1 {
		if time.Now().After(deadline) {
			t.Fatal("notification worker did not queue for its transaction")
		}
		time.Sleep(time.Millisecond)
	}
	actual := time.UnixMilli(initial.Add(65 * time.Second).UnixMilli()).UTC()
	millis.Store(actual.UnixMilli())
	freeWriter()
	if err := <-owner; err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var granted float64
	var rateMinute int64
	var token string
	if err := secondStore.DB.QueryRow(`SELECT d.lease_until,r.minute,d.lease_token FROM notification_deliveries d
 JOIN notification_rate r ON d.connector_id=r.connector_id WHERE d.id=?`, connector+":leased-fixture").Scan(&granted, &rateMinute, &token); err != nil {
		t.Fatal(err)
	}
	items, err := other.Deliveries(ctx, "sending")
	if err != nil || len(items) != 1 || items[0].Lease == nil || items[0].Lease.State != "active" || items[0].Lease.SHA256 != dispatchLeaseDigest(token) || items[0].Lease.Deadline != granted {
		t.Fatal("delivery page lacks the actual lease state", items, err)
	}
	if raw, err := json.Marshal(items); err != nil || strings.Contains(string(raw), token) {
		t.Fatal("delivery page exposed the live fencing token", err)
	}
	if err := other.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	finish()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var status string
	var attempts int
	if err := db.DB.QueryRow("SELECT status,attempts FROM notification_deliveries WHERE id=?", connector+":leased-fixture").Scan(&status, &attempts); err != nil {
		t.Fatal(err)
	}
	if granted < epoch(actual)+29 || rateMinute != actual.Unix()/60 || calls.Load() != 1 || attempts != 1 || status != "delivered" {
		t.Fatalf("queued claim used a stale clock: remaining=%0.3fs rate=%d want=%d HTTP calls=%d attempts=%d state=%s", granted-epoch(actual), rateMinute, actual.Unix()/60, calls.Load(), attempts, status)
	}
	var linked int
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM audit a JOIN audit b
 ON json_extract(a.detail,'$.lease_sha256')=json_extract(b.detail,'$.lease_sha256')
 WHERE a.action='notification_claimed' AND b.action='notification_attempt'
 AND json_extract(a.detail,'$.granted_at')=? AND json_extract(a.detail,'$.rate_minute')=?
 AND json_extract(b.detail,'$.send_attempted')=1 AND json_extract(b.detail,'$.status')='delivered'`, epoch(actual), rateMinute).Scan(&linked); err != nil || linked != 1 {
		t.Fatal("missing authenticated claim/outcome correlation", linked, err)
	}
	if valid, err := db.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal(err)
	}
}

func TestDispatchKnownUndispatchedExpiryReleasesAttempt(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	var requests atomic.Int32
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	m.Client = listener.Client()
	connector := approved(t, m, listener.URL)
	if err := db.EnqueueNotification(ctx, "undispatched", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(time.Second)
	var clockReads atomic.Int32
	m.now = func() time.Time {
		if clockReads.Add(1) == 1 {
			return base
		}
		// Deterministically move the clock after the actual SQLite claim but
		// before its first network operation.
		return base.Add(notificationLeaseDuration + time.Second)
	}
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	var status, class, token string
	var attempts, charged, linked int
	if err := db.DB.QueryRow(`SELECT status,attempts,error_class,lease_token,
 (SELECT used FROM notification_rate WHERE connector_id=?) FROM notification_deliveries WHERE id=?`, connector, connector+":undispatched").Scan(&status, &attempts, &class, &token, &charged); err != nil || status != "pending" || attempts != 0 || class != "lease_elapsed_before_send" || token != "" || charged != 1 || requests.Load() != 0 {
		t.Fatal("known unsent reservation was not safely released", status, attempts, class, charged, requests.Load(), err)
	}
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM audit a JOIN audit b
 ON json_extract(a.detail,'$.lease_sha256')=json_extract(b.detail,'$.lease_sha256')
 WHERE a.action='notification_claimed' AND b.action='notification_claim_released' AND json_extract(b.detail,'$.send_attempted')=0`).Scan(&linked); err != nil || linked != 1 {
		t.Fatal("unsent reservation audit missing", linked, err)
	}
	m.now = func() time.Time { return base.Add(notificationLeaseDuration + 3*time.Second) }
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.DB.QueryRow("SELECT status,attempts FROM notification_deliveries WHERE id=?", connector+":undispatched").Scan(&status, &attempts); err != nil || status != "delivered" || attempts != 1 || requests.Load() != 1 {
		t.Fatal("undispatched retry did not produce exactly one actual request", status, attempts, requests.Load(), err)
	}
	lines, err := m.MetricLines(ctx)
	if err != nil || !strings.Contains(strings.Join(lines, "\n"), `sahara_notification_claim_released_total{reason="lease_elapsed_before_send"} 1`) {
		t.Fatal("missing persistent unsent reservation metric", err)
	}
}

type cancelAfterResponse struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r cancelAfterResponse) Close() error {
	err := r.ReadCloser.Close()
	r.cancel()
	return err
}

type cancelingReceiptTransport struct {
	base   http.RoundTripper
	cancel context.CancelFunc
}

func (r cancelingReceiptTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := r.base.RoundTrip(request)
	if err == nil {
		response.Body = cancelAfterResponse{ReadCloser: response.Body, cancel: r.cancel}
	}
	return response, err
}

func TestDispatchKnownHTTPReceiptSurvivesCallerCancellation(t *testing.T) {
	m, db := fixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	m.Client = &http.Client{Transport: cancelingReceiptTransport{base: listener.Client().Transport, cancel: cancel}}
	connector := approved(t, m, listener.URL)
	if err := db.EnqueueNotification(ctx, "close-receipt", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil || ctx.Err() == nil {
		t.Fatalf("local cancellation after the actual reply lost settlement: %v", err)
	}
	var status string
	var samples, receipts int
	if err := db.DB.QueryRow(`SELECT status,(SELECT samples FROM notification_latency WHERE id=1),
 (SELECT COUNT(*) FROM audit WHERE action='notification_attempt' AND json_extract(detail,'$.status')='delivered')
 FROM notification_deliveries WHERE id=?`, connector+":close-receipt").Scan(&status, &samples, &receipts); err != nil || status != "delivered" || samples != 1 || receipts != 1 || calls.Load() != 1 {
		t.Fatal("known response was not durably recorded", status, samples, receipts, calls.Load(), err)
	}
	if valid, err := db.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal(err)
	}
}

func TestDispatchSupersededReceiptCannotCompleteNewLease(t *testing.T) {
	m, db := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	second, err := store.Open(ctx, db.Path, string(db.AuditKey))
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	other, err := New(second, "")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var requests atomic.Int32
	var effectMu sync.Mutex
	effects := map[string]bool{}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("Idempotency-Key")
		effectMu.Lock()
		effects[id] = true
		effectMu.Unlock()
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	defer finish()
	m.Client, other.Client = listener.Client(), listener.Client()
	connector := approved(t, m, listener.URL)
	if err := db.EnqueueNotification(ctx, "superseded", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	initial := time.Now().UTC().Add(time.Second)
	var clock atomic.Int64
	clock.Store(initial.UnixMilli())
	m.now = func() time.Time { return time.UnixMilli(clock.Load()).UTC() }
	other.now = m.now
	done := make(chan error, 1)
	go func() { done <- m.Dispatch(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var originalToken string
	if err := db.DB.QueryRow("SELECT lease_token FROM notification_deliveries WHERE id=?", connector+":superseded").Scan(&originalToken); err != nil {
		t.Fatal(err)
	}
	clock.Store(initial.Add(notificationLeaseDuration + time.Second).UnixMilli())
	items, err := other.Deliveries(ctx, "sending")
	if err != nil || len(items) != 1 || items[0].Lease == nil || items[0].Lease.State != "expired" {
		t.Fatal("expired lease was not shown by the actual queue read", items, err)
	}
	if err := other.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	finish()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var status string
	var attempts, samples, stale, linked, authoritative int
	if err := db.DB.QueryRow(`SELECT status,attempts,(SELECT samples FROM notification_latency WHERE id=1),
 (SELECT COUNT(*) FROM audit WHERE action='notification_attempt_superseded' AND json_extract(detail,'$.lease_sha256')=? AND json_extract(detail,'$.observed_outcome')='accepted' AND json_extract(detail,'$.current_state')='delivered'),
 (SELECT COUNT(*) FROM audit WHERE action='notification_claimed' AND json_extract(detail,'$.supersedes_lease_sha256')=?),
 (SELECT COUNT(*) FROM audit WHERE action='notification_attempt' AND json_extract(detail,'$.status')='delivered')
 FROM notification_deliveries WHERE id=?`, dispatchLeaseDigest(originalToken), dispatchLeaseDigest(originalToken), connector+":superseded").Scan(&status, &attempts, &samples, &stale, &linked, &authoritative); err != nil {
		t.Fatal(err)
	}
	effectMu.Lock()
	effectCount := len(effects)
	matchedKey := effects[connector+":superseded"]
	effectMu.Unlock()
	if status != "delivered" || attempts != 2 || samples != 1 || stale != 1 || linked != 1 || authoritative != 1 || requests.Load() != 2 || effectCount != 1 || !matchedKey {
		t.Fatalf("wrong old-worker/authoritative outcome: %s attempts=%d delivered=%d stale=%d linked=%d receipts=%d HTTP=%d effects=%d", status, attempts, samples, stale, linked, authoritative, requests.Load(), effectCount)
	}
	lines, err := other.MetricLines(ctx)
	if err != nil || !strings.Contains(strings.Join(lines, "\n"), "sahara_notification_superseded_outcomes_total 1") {
		t.Fatal("unreported superseded outcome", err)
	}
	if valid, err := second.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal(err)
	}
}

func TestDispatchRetryAfterUsesActualReceiptTime(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	base := time.Now().UTC().Add(time.Second)
	var clock atomic.Int64
	clock.Store(base.UnixMilli())
	var calls atomic.Int32
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			clock.Store(base.Add(25 * time.Second).UnixMilli())
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	m.Client = listener.Client()
	connector := approved(t, m, listener.URL)
	if err := db.EnqueueNotification(ctx, "retry-receipt", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	m.now = func() time.Time { return time.UnixMilli(clock.Load()).UTC() }
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	var next float64
	if err := db.DB.QueryRow("SELECT next_attempt FROM notification_deliveries WHERE id=?", connector+":retry-receipt").Scan(&next); err != nil || next < epoch(base.Add(85*time.Second))-0.01 {
		t.Fatalf("Retry-After was consumed by the elapsed send: next=%f want=%f err=%v", next, epoch(base.Add(85*time.Second)), err)
	}
	clock.Store(base.Add(84 * time.Second).UnixMilli())
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 1 {
		t.Fatal("retried before the actual response's delay elapsed", calls.Load(), err)
	}
	clock.Store(base.Add(86 * time.Second).UnixMilli())
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 2 {
		t.Fatal("eligible retry did not run", calls.Load(), err)
	}
}

func TestDispatchClockRollbackDoesNotResetRateCharge(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	var calls atomic.Int32
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	m.Client, m.PerMinute = listener.Client(), 1
	connector := approved(t, m, listener.URL)
	for _, id := range []string{"rate-first", "rate-second"} {
		if err := db.EnqueueNotification(ctx, id, "alert.raised", nil); err != nil {
			t.Fatal(err)
		}
	}
	base := time.Now().UTC().Add(4 * time.Minute)
	m.now = func() time.Time { return base }
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 1 {
		t.Fatal(calls.Load(), err)
	}
	m.now = func() time.Time { return base.Add(-2 * time.Minute) }
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 1 {
		t.Fatal("clock rollback bypassed the durable rate charge", calls.Load(), err)
	}
	var minute int64
	var used int
	if err := db.DB.QueryRow("SELECT minute,used FROM notification_rate WHERE connector_id=?", connector).Scan(&minute, &used); err != nil || minute != base.Unix()/60 || used != 1 {
		t.Fatal("rate window moved backward", minute, used, err)
	}
	m.now = func() time.Time { return base.Add(time.Minute) }
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 2 {
		t.Fatal("forward rate window did not resume dispatch", calls.Load(), err)
	}
}

func TestSameManagerCancellationDoesNotWaitForReceiver(t *testing.T) {
	m, db := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	var calls atomic.Int32
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	defer finish()
	m.Client = listener.Client()
	connector := approved(t, m, listener.URL)
	id := connector + ":cancel-same-manager"
	if err := db.EnqueueNotification(ctx, "cancel-same-manager", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- m.Dispatch(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	mutation := make(chan error, 1)
	go func() { mutation <- m.ChangeDelivery(ctx, id, "cancel", false) }()
	select {
	case err := <-mutation:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(750 * time.Millisecond):
		finish()
		<-done
		<-mutation
		t.Fatal("operator cancellation waited for the unrelated network reply")
	}
	var status string
	if err := db.DB.QueryRow("SELECT status FROM notification_deliveries WHERE id=?", id).Scan(&status); err != nil || status != "retraction_pending" {
		t.Fatal("operator action did not durably fence the sending lease", status, err)
	}
	finish()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var stale int
	if err := db.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='notification_attempt_superseded'
 AND json_extract(detail,'$.current_state')='retraction_pending' AND json_extract(detail,'$.observed_outcome')='accepted'`).Scan(&stale); err != nil || stale != 1 {
		t.Fatal("late old-worker acceptance was not independently recorded", stale, err)
	}
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 2 {
		t.Fatal("approved connector did not deliver the existing corrective work", calls.Load(), err)
	}
	if err := db.DB.QueryRow("SELECT status FROM notification_deliveries WHERE id=?", id).Scan(&status); err != nil || status != "retracted" {
		t.Fatal("late response overwrote the operator outcome", status, err)
	}
}

func TestConnectorSubmissionRechecksMuteTimeAfterWriterWait(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	listener := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unapproved connector sent a request")
	}))
	defer listener.Close()
	base := time.Now().UTC().Truncate(time.Second)
	var seconds atomic.Int64
	seconds.Store(base.Unix())
	m.now = func() time.Time { return time.Unix(seconds.Load(), 0) }
	policy := examplePolicy()
	policy.MuteFrom, policy.MuteUntil = base.Unix(), base.Add(10*time.Second).Unix()
	entered, release := make(chan struct{}), make(chan struct{})
	owner := make(chan error, 1)
	go func() {
		owner <- db.Write(ctx, func(*sql.Tx) error { close(entered); <-release; return nil })
	}()
	<-entered
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	defer free()
	id := uuid.NewString()
	done := make(chan error, 1)
	go func() {
		_, err := m.Save(ctx, id, Input{Label: "Fixture", URL: listener.URL, Secret: strings.Repeat("s", 48), Policy: &policy})
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for db.WriteWait().WritePending != 1 {
		if time.Now().After(deadline) {
			t.Fatal("submission did not queue")
		}
		time.Sleep(time.Millisecond)
	}
	seconds.Store(base.Add(11 * time.Second).Unix())
	free()
	if err := <-owner; err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, store.ErrNotificationPolicy) {
		t.Fatal("submission accepted a mute period already expired at ownership", err)
	}
	var count int
	if err := db.DB.QueryRow("SELECT COUNT(*) FROM connectors WHERE id=?", id).Scan(&count); err != nil || count != 0 {
		t.Fatal("rejected submission changed state", count, err)
	}
}

func TestDispatchPairedReceiptRecoveryAfterReplicaInterruption(t *testing.T) {
	ctx := t.Context()
	key := strings.Repeat("p", 48)
	primary, secondary := filepath.Join(t.TempDir(), "control.db"), filepath.Join(t.TempDir(), "replica.db")
	open := func() *store.Store {
		t.Helper()
		s, err := store.OpenWriter(ctx, primary, key, secondary)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	db := open()
	defer db.Close()
	m, err := New(db, "")
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	var requests atomic.Int32
	var effectsMu sync.Mutex
	effects := map[string]bool{}
	type fault struct {
		restore func() error
		err     error
	}
	interrupted := make(chan fault, 1)
	listener := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		effectsMu.Lock()
		effects[r.Header.Get("Idempotency-Key")] = true
		effectsMu.Unlock()
		if requests.Add(1) == 1 {
			// This fixture changes only the private replica created above and
			// has a reversible fault. The HTTP acceptance itself is actual.
			restore, err := testutil.InterruptReplica(secondary)
			interrupted <- fault{restore, err}
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer listener.Close()
	m.Client = listener.Client()
	connector := approved(t, m, listener.URL)
	id := connector + ":paired-receipt"
	if err := db.EnqueueNotification(ctx, "paired-receipt", "alert.raised", nil); err != nil {
		t.Fatal(err)
	}
	dispatchErr := m.Dispatch(ctx)
	var interruption fault
	select {
	case interruption = <-interrupted:
	case <-time.After(5 * time.Second):
		t.Fatal("local acceptance never reached the replica fault boundary")
	}
	if interruption.err != nil || interruption.restore == nil {
		t.Fatal("could not interrupt synthetic replica", interruption.err)
	}
	if err := interruption.restore(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(dispatchErr, store.ErrReplica) {
		t.Fatal("receipt without paired durability was acknowledged", dispatchErr)
	}
	var deadline float64
	var token string
	if err := db.DB.QueryRow("SELECT lease_until,lease_token FROM notification_deliveries WHERE id=?", id).Scan(&deadline, &token); err != nil || token == "" {
		t.Fatal("unfinished durable claim missing", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	verifyReplica := func(wantStatus string, wantAttempts, wantClaims, wantOutcomes int) {
		t.Helper()
		restored := filepath.Join(t.TempDir(), "restored.db")
		if err := store.MaterializeReplica(ctx, secondary, restored, key); err != nil {
			t.Fatal(err)
		}
		s, err := store.Open(ctx, restored, key)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		var status string
		var attempts, claims, outcomes int
		if err := s.DB.QueryRow(`SELECT status,attempts,(SELECT COUNT(*) FROM audit WHERE action='notification_claimed'),
 (SELECT COUNT(*) FROM audit WHERE action='notification_attempt') FROM notification_deliveries WHERE id=?`, id).Scan(&status, &attempts, &claims, &outcomes); err != nil || status != wantStatus || attempts != wantAttempts || claims != wantClaims || outcomes != wantOutcomes {
			t.Fatalf("independent recovered state: %s attempts=%d claims=%d outcomes=%d err=%v", status, attempts, claims, outcomes, err)
		}
		if valid, err := s.VerifyAudit(ctx); err != nil || !valid {
			t.Fatal("invalid restored audit", err)
		}
	}
	verifyReplica("sending", 1, 1, 0)
	reopened := open()
	defer reopened.Close()
	next, err := New(reopened, "")
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	next.Client = listener.Client()
	next.now = func() time.Time { return time.Unix(int64(deadline)+1, 0) }
	if err := next.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	var linked, delivered int
	if err := reopened.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM audit WHERE action='notification_claimed' AND json_extract(detail,'$.supersedes_lease_sha256')=?),
 (SELECT samples FROM notification_latency WHERE id=1)`, dispatchLeaseDigest(token)).Scan(&linked, &delivered); err != nil || linked != 1 || delivered != 1 {
		t.Fatal("missing recovered terminal reconciliation", linked, delivered, err)
	}
	effectsMu.Lock()
	unique, matching := len(effects), effects[id]
	effectsMu.Unlock()
	if requests.Load() != 2 || unique != 1 || !matching {
		t.Fatal("recovery changed the actual receiver idempotency key", requests.Load(), unique)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
	verifyReplica("delivered", 2, 2, 1)
}
