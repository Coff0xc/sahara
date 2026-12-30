package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

type manualRequestResponse struct {
	Session string                          `json:"session"`
	Request store.ManualReviewRequestStatus `json:"review_request"`
	Receipt *store.ManualReviewReceipt      `json:"review_receipt"`
}

func manualRequestFixture(t *testing.T, provider *httptest.Server) (*controlFixture, *fixtureIDP, string, string) {
	t.Helper()
	f, idp, _ := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, idp)
	f.config.ReviewURL, f.config.ReviewModel = provider.URL+"/rank", "local-review"
	f.server.Config.ReviewURL, f.server.Config.ReviewModel = f.config.ReviewURL, f.config.ReviewModel
	event := normalReviewEvidence(t, f, 0)
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
		t.Fatal(err)
	}
	return f, idp, manager, "/api/v1/sessions/" + session + "/review"
}

func parseManualRequestResponse(t *testing.T, response *httptest.ResponseRecorder, id, state string) manualRequestResponse {
	t.Helper()
	var result manualRequestResponse
	if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &result) != nil ||
		result.Request.ID != id || result.Request.State != state || result.Request.AuditID < 1 || len(result.Request.AuditHash) != 64 {
		t.Fatalf("manual confirmation status %d, expected %s", response.Code, state)
	}
	return result
}

func manualRequestCounts(t *testing.T, f *controlFixture, request string, starts, reservations, reports int) {
	t.Helper()
	queries := []struct {
		sql  string
		want int
	}{
		{`SELECT COUNT(*) FROM audit WHERE action='manual_review_started' AND json_extract(detail,'$.request_id')=?`, starts},
		{`SELECT COUNT(*) FROM audit WHERE action='model_call_reserved' AND json_extract(detail,'$.manual_review_request_id')=?`, reservations},
		{`SELECT COUNT(*) FROM audit WHERE action='session_reviewed' AND json_extract(detail,'$.request_id')=?`, reports},
	}
	for _, query := range queries {
		var actual int
		if err := f.server.Store.DB.QueryRow(query.sql, request).Scan(&actual); err != nil || actual != query.want {
			t.Fatal("manual request signed accounting disagrees", actual, query.want, err)
		}
	}
	if valid, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("manual request audit chain invalid", err)
	}
}

type capturedManualReviewRequest struct {
	managementRepository
	ctx       context.Context
	request   store.ManualReviewRequest
	admission func(context.Context) error
}

func (c *capturedManualReviewRequest) BeginManualReviewRequest(ctx context.Context, req store.ManualReviewRequest, version int, source, feed []byte, reader store.ManualReviewEvidenceReader, admission func(context.Context) error) (store.ManualReviewRequestStatus, bool, error) {
	status, acquired, err := c.managementRepository.BeginManualReviewRequest(ctx, req, version, source, feed, reader, admission)
	if acquired && err == nil {
		c.ctx, c.request, c.admission = ctx, req, admission
	}
	return status, acquired, err
}

func TestManualReviewRequestConcurrentReplayAndRestart(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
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
	f, idp, manager, path := manualRequestFixture(t, provider)
	captured := &capturedManualReviewRequest{managementRepository: f.server.managementStore()}
	f.server.management = captured
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: "staff-second", Action: "enroll", Role: operator.Administrator, Lifetime: time.Hour,
		Identity: operator.Identity{Issuer: idp.URL, ClientID: fixtureClient, Subject: "other-subject"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	idp.scenario = "unknown"
	second := organizationLogin(t, f, idp)
	idp.scenario = "success"
	requestID := uuid.NewString()
	input := map[string]any{"confirm": true, "request_id": requestID}
	statusOnly := map[string]any{"status": true, "request_id": requestID}
	if response := nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, statusOnly); response.Code != 404 || calls.Load() != 0 {
		t.Fatal("status-only lookup started an unregistered confirmation", response.Code)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input) }()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("actual original model reservation did not reach provider")
	}
	pending := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "pending")
	if pending.Receipt != nil || pending.Session != "" || calls.Load() != 1 {
		close(release)
		t.Fatal("concurrent duplicate returned a report or repeated model call")
	}
	duplicateCtx := store.WithManualReviewExecution(captured.ctx, captured.request, captured.admission)
	if reserved, err := f.server.Store.ReserveReviewModelCallBudget(duplicateCtx, 0, 0, reviewLimit, uuid.NewString(), "local-review", "review_rank"); err == nil || reserved {
		close(release)
		t.Fatal("independent budget writer reserved twice for one authorized confirmation", reserved, err)
	}
	if response := nodeLabelFixtureRequest(t, f, idp, second, "POST", path, input); response.Code != 409 {
		close(release)
		t.Fatal("different named administrator obtained another request state", response.Code)
	}
	close(release)
	first := parseManualRequestResponse(t, <-done, requestID, "completed")
	if first.Receipt == nil || first.Receipt.RequestID != requestID || first.Request.AuditHash != first.Receipt.AuditHash || first.Request.ResultSHA256 != first.Receipt.ResultSHA256 || first.Receipt.ModelOutcome != "failure" || !first.Receipt.ModelReserved {
		t.Fatal("original review not signed with its request and actual model evidence")
	}
	var startedHash, signedStartHash, reservationHash, outcomeHash string
	if err := f.server.Store.DB.QueryRow(`SELECT hash FROM audit WHERE action='manual_review_started' AND json_extract(detail,'$.request_id')=?`, requestID).Scan(&startedHash); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT json_extract(detail,'$.request_started_audit_sha256') FROM audit WHERE action='session_reviewed' AND json_extract(detail,'$.request_id')=?`, requestID).Scan(&signedStartHash); err != nil || signedStartHash != startedHash || pending.Request.AuditHash != startedHash {
		t.Fatal("independent raw audit start/complete commitments did not reconcile", err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT hash FROM audit WHERE action='model_call_reserved' AND json_extract(detail,'$.manual_review_request_id')=? AND json_extract(detail,'$.call_id')=?`, requestID, first.Receipt.ModelCallID).Scan(&reservationHash); err != nil || reservationHash != first.Receipt.ReservationAuditSHA256 {
		t.Fatal("independent original request budget commitment mismatch", err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT hash FROM audit WHERE action='model_call' AND json_extract(detail,'$.manual_review_request_id')=? AND json_extract(detail,'$.call_id')=?`, requestID, first.Receipt.ModelCallID).Scan(&outcomeHash); err != nil || outcomeHash != first.Receipt.OutcomeAuditSHA256 {
		t.Fatal("independent original request outcome commitment mismatch", err)
	}
	retry := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "completed")
	if retry.Receipt != nil || retry.Session != "" || retry.Request != first.Request || calls.Load() != 1 {
		t.Fatal("lost-response retry replaced or repeated completed evidence")
	}
	manualRequestCounts(t, f, requestID, 1, 1, 1)
	if err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE events SET created=? WHERE session_id=?`, time.Now().AddDate(0, 0, -30).Unix(), first.Request.Session)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if removed, err := f.server.Store.Prune(t.Context(), 7); err != nil || removed != 1 {
		t.Fatal("normal historical fixture was not really pruned", removed, err)
	}
	organizationRestart(t, f, f.config)
	manager = organizationLogin(t, f, idp)
	recovered := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, statusOnly), requestID, "completed")
	if recovered.Request != first.Request || recovered.Receipt != nil || calls.Load() != 1 {
		t.Fatal("restart replayed rather than retrieving signed status")
	}
	manualRequestCounts(t, f, requestID, 1, 1, 1)
}

type manualRequestBeginBarrier struct {
	managementRepository
	Started chan struct{}
	Release chan struct{}
}

func (b *manualRequestBeginBarrier) BeginManualReviewRequest(ctx context.Context, req store.ManualReviewRequest, version int, source, feed []byte, reader store.ManualReviewEvidenceReader, admission func(context.Context) error) (store.ManualReviewRequestStatus, bool, error) {
	status, won, err := b.managementRepository.BeginManualReviewRequest(ctx, req, version, source, feed, reader, admission)
	if err == nil && won {
		close(b.Started)
		select {
		case <-b.Release:
		case <-ctx.Done():
			return status, won, ctx.Err()
		}
	}
	return status, won, err
}

func TestManualReviewRequestCancellationAndRevocationBeforeBudget(t *testing.T) {
	for _, action := range []string{"cancel", "revoke"} {
		t.Run(action, func(t *testing.T) {
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer provider.Close()
			f, idp, manager, path := manualRequestFixture(t, provider)
			requestID := uuid.NewString()
			input := map[string]any{"confirm": true, "request_id": requestID}
			barrier := &manualRequestBeginBarrier{managementRepository: f.server.managementStore(), Started: make(chan struct{}), Release: make(chan struct{})}
			f.server.management = barrier
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input) }()
			select {
			case <-barrier.Started:
			case <-time.After(3 * time.Second):
				close(barrier.Release)
				t.Fatal("actual confirmed plan was not committed")
			}
			wantStatus, wantState := 409, "cancelled"
			if action == "cancel" {
				parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, map[string]any{"cancel": true, "request_id": requestID}), requestID, "cancelled")
			} else {
				if _, ok := f.server.operatorSessions.End(manager); !ok {
					close(barrier.Release)
					t.Fatal("fixture named user not revoked")
				}
				wantStatus, wantState = 401, "failed"
			}
			close(barrier.Release)
			if result := <-done; result.Code != wantStatus {
				t.Fatal("late worker disclosed report", result.Code, wantStatus)
			}
			if action == "revoke" {
				manager = organizationLogin(t, f, idp)
			}
			status := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, wantState)
			if status.Receipt != nil || status.Session != "" || calls.Load() != 0 {
				t.Fatal("cancelled or revoked request used local model or returned report")
			}
			manualRequestCounts(t, f, requestID, 1, 0, 0)
		})
	}
}

func TestManualReviewRequestRuleChangeFencesLateResult(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(started)
		select {
		case <-release:
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	f, idp, manager, path := manualRequestFixture(t, provider)
	requestID := uuid.NewString()
	input := map[string]any{"confirm": true, "request_id": requestID}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input) }()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("original call was not reserved")
	}
	if response := nodeLabelFixtureRequest(t, f, idp, manager, "PUT", automationURL, map[string]any{"confirm": true, "expected": 0, "config": reviewRule{Enabled: false, Triggers: []string{"visit"}, Task: "check_event_gap"}}); response.Code != 200 {
		close(release)
		t.Fatal("real rule version change failed", response.Code)
	}
	parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "superseded")
	close(release)
	if response := <-done; response.Code != 409 {
		t.Fatal("superseded rule disclosed a report", response.Code)
	}
	if calls.Load() != 1 {
		t.Fatal("superseded request repeated model call")
	}
	manualRequestCounts(t, f, requestID, 1, 1, 0)
}

func TestManualReviewRequestCancelledAfterReservation(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		close(started)
		select {
		case <-release:
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	f, idp, manager, path := manualRequestFixture(t, provider)
	requestID := uuid.NewString()
	input := map[string]any{"confirm": true, "request_id": requestID}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input) }()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		close(release)
		t.Fatal("actual original model reservation did not reach provider")
	}
	parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, map[string]any{"cancel": true, "request_id": requestID}), requestID, "cancelled")
	close(release)
	if response := <-done; response.Code != 409 {
		t.Fatal("explicitly cancelled request disclosed a late result", response.Code)
	}
	parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "cancelled")
	var outcomes int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call' AND json_extract(detail,'$.manual_review_request_id')=? AND json_extract(detail,'$.budget_reserved')=1`, requestID).Scan(&outcomes); err != nil || outcomes != 1 || calls.Load() != 1 {
		t.Fatal("cancelled request lost actual provider settlement or repeated the call", outcomes, err)
	}
	manualRequestCounts(t, f, requestID, 1, 1, 0)
}

func TestManualReviewRequestInterruptedControllerKeepsConfirmationTerminal(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	f, idp, manager, path := manualRequestFixture(t, provider)
	requestID := uuid.NewString()
	input := map[string]any{"confirm": true, "request_id": requestID}
	barrier := &manualRequestBeginBarrier{managementRepository: f.server.managementStore(), Started: make(chan struct{}), Release: make(chan struct{})}
	f.server.management = barrier
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input) }()
	select {
	case <-barrier.Started:
	case <-time.After(4 * time.Second):
		close(barrier.Release)
		t.Fatal("real interrupted confirmation had no durable plan")
	}
	pending := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "pending")
	organizationRestart(t, f, f.config)
	manager = organizationLogin(t, f, idp)
	if recovered := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "pending"); recovered.Request != pending.Request || calls.Load() != 0 {
		close(barrier.Release)
		t.Fatal("restarted controller did not retain original pending status")
	}
	close(barrier.Release)
	if response := <-done; response.Code == 200 {
		t.Fatal("old disconnected worker published a review")
	}
	if wait := time.Until(time.UnixMilli(pending.Request.ExpiresMS)); wait > 0 {
		time.Sleep(wait + 20*time.Millisecond)
	}
	interrupted := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, input), requestID, "interrupted")
	if interrupted.Request.AuditID == pending.Request.AuditID || interrupted.Receipt != nil || calls.Load() != 0 {
		t.Fatal("interruption was not signed or automatically retried")
	}
	manualRequestCounts(t, f, requestID, 1, 0, 0)
}

func TestManualReviewRequestPairedAuditRetainsCompletedConfirmation(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	secondary := filepath.Join(t.TempDir(), "secondary.db")
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.RecoveryReplica = secondary
		cfg.ReviewURL, cfg.ReviewModel = provider.URL+"/rank", "local-review"
	})
	captured := &capturedManualReviewRequest{managementRepository: f.server.managementStore()}
	f.server.management = captured
	event := normalReviewEvidence(t, f, 0)
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
		t.Fatal(err)
	}
	requestID := uuid.NewString()
	result := parseManualRequestResponse(t, f.request(t, "POST", "/api/v1/sessions/"+session+"/review", f.admin, map[string]any{"confirm": true, "request_id": requestID}), requestID, "completed")
	manualRequestCounts(t, f, requestID, 1, 1, 1)
	if !f.server.Store.ReplicaReady() || result.Receipt == nil || !result.Receipt.ModelReserved || calls.Load() != 1 {
		t.Fatal("paired ordinary manual confirmation and budget not actually recorded")
	}
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	restoredPath := filepath.Join(t.TempDir(), "restored.db")
	if err := store.MaterializeReplica(t.Context(), secondary, restoredPath, f.config.AuditKey); err != nil {
		t.Fatal("real paired mirror materialization", err)
	}
	restored, err := store.Open(t.Context(), restoredPath, f.config.AuditKey)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	status, found, err := restored.ReadManualReviewRequest(context.WithoutCancel(captured.ctx), captured.request, nil)
	if err != nil || !found || status != result.Request || calls.Load() != 1 {
		t.Fatal("restored signed confirmation changed or re-executed", err)
	}
	var reservations int
	if err := restored.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call_reserved' AND json_extract(detail,'$.manual_review_request_id')=?`, requestID).Scan(&reservations); err != nil || reservations != 1 {
		t.Fatal("paired restore lost actual linked budget", reservations, err)
	}
	if valid, err := restored.VerifyAudit(t.Context()); err != nil || !valid {
		t.Fatal("restored confirmation chain", err)
	}
}

func TestManualReviewRequestSuccessfulLocalProviderBoundOnce(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":5,"total_tokens":55}}`)
	}))
	defer provider.Close()
	f, idp, manager, path := manualRequestFixture(t, provider)
	requestID := uuid.NewString()
	result := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, map[string]any{"confirm": true, "request_id": requestID}), requestID, "completed")
	receipt := result.Receipt
	if receipt == nil || receipt.Source != "model" || receipt.ModelOutcome != "success" || !receipt.ModelReserved || receipt.RequestID != requestID || receipt.ModelCallID == "" || len(receipt.ProviderInputSHA256) != 64 || len(receipt.ProviderOutputSHA256) != 64 || receipt.ProviderPrice != "" {
		t.Fatal("ordinary actual local protocol success did not establish the signed request contribution")
	}
	var actualOutcomeHash string
	if err := f.server.Store.DB.QueryRow(`SELECT hash FROM audit WHERE action='model_call' AND json_extract(detail,'$.result')='success' AND json_extract(detail,'$.manual_review_request_id')=? AND json_extract(detail,'$.call_id')=? AND json_extract(detail,'$.usage.prompt_tokens')=50 AND json_extract(detail,'$.usage.completion_tokens')=5 AND json_extract(detail,'$.usage.total_tokens')=55`, requestID, receipt.ModelCallID).Scan(&actualOutcomeHash); err != nil || actualOutcomeHash != receipt.OutcomeAuditSHA256 {
		t.Fatal("independent provider-success usage and audit digest not bound", err)
	}
	status := parseManualRequestResponse(t, nodeLabelFixtureRequest(t, f, idp, manager, "POST", path, map[string]any{"status": true, "request_id": requestID}), requestID, "completed")
	if status.Request != result.Request || status.Receipt != nil || calls.Load() != 1 {
		t.Fatal("successful request status caused another contribution or budget charge")
	}
	manualRequestCounts(t, f, requestID, 1, 1, 1)
	t.Log("actual local protocol fixture success: one direct confirmation, one reservation, one signed successful outcome with 50+5=55 tokens, same historical request status; external model effect not measured")
}
