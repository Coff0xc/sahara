package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/canonical"
	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/store"
)

type manualReceiptCapture struct {
	managementRepository
	Session             string
	Version             int
	Raw, Material, Feed []byte
	ReadEvidence        store.ManualReviewEvidenceReader
	BeforeCommit        func() error
}

func (m *manualReceiptCapture) CommitManualReview(ctx context.Context, id string, version int, raw, source, feed []byte, request *store.ManualReviewRequest, readEvidence store.ManualReviewEvidenceReader, admission func(context.Context) error) (store.ManualReviewReceipt, error) {
	m.Session, m.Version = id, version
	m.Raw, m.Material, m.Feed = bytes.Clone(raw), bytes.Clone(source), bytes.Clone(feed)
	m.ReadEvidence = readEvidence
	if m.BeforeCommit != nil {
		if err := m.BeforeCommit(); err != nil {
			return store.ManualReviewReceipt{}, err
		}
	}
	return m.managementRepository.CommitManualReview(ctx, id, version, raw, source, feed, request, readEvidence, admission)
}

func manualTestDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func verifyManualReceipt(t *testing.T, f *controlFixture, raw []byte, capture *manualReceiptCapture) (reviewResult, store.ManualReviewReceipt) {
	t.Helper()
	var result reviewResult
	var response struct {
		Receipt store.ManualReviewReceipt `json:"review_receipt"`
	}
	if json.Unmarshal(raw, &result) != nil || json.Unmarshal(raw, &response) != nil {
		t.Fatal("malformed manual review response")
	}
	receipt := response.Receipt
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var report map[string]any
	if err := decoder.Decode(&report); err != nil {
		t.Fatal(err)
	}
	delete(report, "review_receipt")
	canonicalReport, err := canonical.Marshal(report)
	if err != nil || receipt.ResultSHA256 != manualTestDigest(canonicalReport) || !bytes.Equal(canonicalReport, capture.Raw) || receipt.MaterialSHA256 != manualTestDigest(capture.Material) || receipt.AdvisoriesSHA256 != manualTestDigest(capture.Feed) {
		t.Fatal("manual material digest does not bind exact returned report and retained inputs", err)
	}
	if receipt.Version != 1 || receipt.AuditID < 1 || len(receipt.AuditHash) != 64 || receipt.Session != result.Session || receipt.Source != result.Source || receipt.ModelCallID != result.CallID || receipt.ModelReserved != result.Reserved {
		t.Fatal("manual receipt identity", receipt)
	}
	var detail, hash string
	if err := f.server.Store.DB.QueryRow(`SELECT detail,hash FROM audit WHERE id=? AND action='session_reviewed'`, receipt.AuditID).Scan(&detail, &hash); err != nil || hash != receipt.AuditHash {
		t.Fatal("manual signed audit not found", err)
	}
	var bound struct {
		Result   string `json:"result_sha256"`
		Material string `json:"source_material_sha256"`
		Feed     string `json:"advisories_sha256"`
		Outcome  string `json:"outcome_audit_sha256"`
		Model    string `json:"model_outcome_status"`
	}
	if err := json.Unmarshal([]byte(detail), &bound); err != nil || bound.Result != receipt.ResultSHA256 || bound.Material != receipt.MaterialSHA256 || bound.Feed != receipt.AdvisoriesSHA256 || bound.Outcome != receipt.OutcomeAuditSHA256 || bound.Model != receipt.ModelOutcome {
		t.Fatal("manual signed audit differs from independent receipt", err)
	}
	if receipt.ReservationAuditSHA256 != "" {
		var reservation string
		if err := f.server.Store.DB.QueryRow(`SELECT hash FROM audit WHERE action='model_call_reserved' AND json_extract(detail,'$.call_id')=?`, receipt.ModelCallID).Scan(&reservation); err != nil || reservation != receipt.ReservationAuditSHA256 {
			t.Fatal("manual reservation hash differs from actual signed model record", err)
		}
	}
	if receipt.OutcomeAuditSHA256 != "" {
		var outcome, detail string
		if err := f.server.Store.DB.QueryRow(`SELECT hash,detail FROM audit WHERE action='model_call' AND json_extract(detail,'$.call_id')=?`, receipt.ModelCallID).Scan(&outcome, &detail); err != nil || outcome != receipt.OutcomeAuditSHA256 {
			t.Fatal("manual outcome hash differs from actual signed model record", err)
		}
		var provider struct {
			Result string `json:"result"`
			Input  string `json:"input_sha256"`
			Output string `json:"output_sha256"`
		}
		if err := json.Unmarshal([]byte(detail), &provider); err != nil || provider.Result != receipt.ModelOutcome || receipt.ModelOutcome == "success" && (provider.Input != receipt.ProviderInputSHA256 || provider.Output != receipt.ProviderOutputSHA256) {
			t.Fatal("manual provider evidence differs from signed result", err)
		}
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("manual audit chain failed", err)
	}
	return result, receipt
}

func TestManualReviewReceiptBindsMaterialAndModelOutcome(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"[1,0]"},"finish_reason":"stop"}],"usage":{"prompt_tokens":50,"completion_tokens":5,"total_tokens":55}}`)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review" })
	base := f.server.managementStore()
	capture := &manualReceiptCapture{managementRepository: base}
	f.server.management = capture
	event := normalReviewEvidence(t, f, 0)
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/sessions/" + session + "/review"
	manual := map[string]bool{"confirm": true}
	automationRequest(t, f, "POST", path, f.node, manual, 401)
	automationRequest(t, f, "POST", path, f.admin, map[string]bool{"confirm": false}, 422)
	if calls.Load() != 0 {
		t.Fatal("unconfirmed review called the provider")
	}
	raw := automationRequest(t, f, "POST", path, f.admin, manual, 200)
	result, receipt := verifyManualReceipt(t, f, raw, capture)
	if result.Source != "model" || result.CallID == "" || calls.Load() != 1 || receipt.ModelOutcome != "success" || !receipt.ModelReserved || len(receipt.ReservationAuditSHA256) != 64 || len(receipt.OutcomeAuditSHA256) != 64 || len(receipt.ProviderInputSHA256) != 64 || len(receipt.ProviderOutputSHA256) != 64 || receipt.ProviderPrice != "" {
		t.Fatal("actual normal model review not observed")
	}
	var source struct {
		Events []struct {
			ID string `json:"id"`
		} `json:"events"`
	}
	if err := json.Unmarshal(capture.Material, &source); err != nil || len(source.Events) != 1 || source.Events[0].ID != event {
		t.Fatal("manual material missing actual retained source", err)
	}
	var detail string
	if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE id=?`, receipt.AuditID).Scan(&detail); err != nil || strings.Contains(detail, event) {
		t.Fatal("manual private source material persisted in audit", err)
	}
	if _, err := base.CommitManualReview(t.Context(), capture.Session, capture.Version, capture.Raw, capture.Material, capture.Feed, nil, capture.ReadEvidence, nil); !errors.Is(err, store.ErrManualReviewIntegrity) {
		t.Fatal("same model receipt was rebound", err)
	}
	result, receipt = verifyManualReceipt(t, f, automationRequest(t, f, "POST", path, f.admin, manual, 200), capture)
	if result.Source != "deterministic" || receipt.ModelOutcome != "failure" || !receipt.ModelReserved || receipt.ModelCallID == "" || len(receipt.OutcomeAuditSHA256) != 64 || receipt.ProviderPrice != "" || calls.Load() != 2 {
		t.Fatal("fallback audit did not bind actual unsuccessful call", receipt)
	}
	var reservations, reviews int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call_reserved'`).Scan(&reservations); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='session_reviewed'`).Scan(&reviews); err != nil || reviews != 2 || reservations != 2 {
		t.Fatal("manual receipt replay or extra model spend", err, reviews, reservations)
	}
	t.Log("actual normal manual success and provider failure fallback; two signed material receipts, two model reservations, duplicate call link rejected")
}

func TestManualReviewReceiptRejectsChangedMaterialOrRule(t *testing.T) {
	for _, change := range []string{"removed_source", "changed_source", "changed_rule", "tampered_model_outcome"} {
		t.Run(change, func(t *testing.T) {
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			defer provider.Close()
			f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review" })
			event := normalReviewEvidence(t, f, 0)
			var session string
			if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
				t.Fatal(err)
			}
			capture := &manualReceiptCapture{managementRepository: f.server.managementStore()}
			want := 503
			var restore func() error
			mutationApplied := false
			switch change {
			case "removed_source":
				capture.BeforeCommit = func() error {
					err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
						res, err := tx.Exec(`DELETE FROM events WHERE id=?`, event)
						if err != nil {
							return err
						}
						n, err := res.RowsAffected()
						if err == nil && n != 1 {
							return fmt.Errorf("fixture deletion affected %d", n)
						}
						return err
					})
					mutationApplied = err == nil
					return err
				}
			case "changed_source":
				capture.BeforeCommit = func() error {
					err := f.server.Store.Write(t.Context(), func(tx *sql.Tx) error {
						res, err := tx.Exec(`UPDATE events SET signals='["maintenance_fixture"]' WHERE id=?`, event)
						if err != nil {
							return err
						}
						n, err := res.RowsAffected()
						if err == nil && n != 1 {
							return fmt.Errorf("fixture content update affected %d", n)
						}
						return err
					})
					mutationApplied = err == nil
					return err
				}
			case "tampered_model_outcome":
				capture.BeforeCommit = func() error {
					var id int64
					var detail string
					if err := f.server.Store.DB.QueryRow(`SELECT id,detail FROM audit WHERE action='model_call' ORDER BY id DESC LIMIT 1`).Scan(&id, &detail); err != nil {
						return err
					}
					restore = func() error {
						_, err := f.server.Store.DB.Exec(`UPDATE audit SET detail=? WHERE id=?`, detail, id)
						return err
					}
					res, err := f.server.Store.DB.Exec(`UPDATE audit SET detail='{}' WHERE id=?`, id)
					if err != nil {
						return err
					}
					n, err := res.RowsAffected()
					mutationApplied = err == nil && n == 1
					return err
				}
			case "changed_rule":
				want = 409
				capture.BeforeCommit = func() error {
					rule := reviewRule{Enabled: false, Triggers: []string{"visit"}, Task: "check_event_gap"}
					res := f.request(t, "PUT", automationURL, f.admin, map[string]any{"config": rule, "confirm": true, "expected": 0})
					if res.Code != 200 {
						return fmt.Errorf("fixture rule update returned %d", res.Code)
					}
					mutationApplied = true
					return nil
				}
			}
			f.server.management = capture
			automationRequest(t, f, "POST", "/api/v1/sessions/"+session+"/review", f.admin, map[string]bool{"confirm": true}, want)
			if !mutationApplied {
				t.Fatal("test did not apply its intended real state change")
			}
			if restore != nil {
				if err := restore(); err != nil {
					t.Fatal(err)
				}
			}
			var reviews, settled int
			if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='session_reviewed'`).Scan(&reviews); err != nil {
				t.Fatal(err)
			}
			if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call'`).Scan(&settled); err != nil {
				t.Fatal(err)
			}
			if reviews != 0 || settled != 1 || calls.Load() != 1 {
				t.Fatal("unavailable or stale manual report was signed, or existing model outcome lost", reviews, settled, calls.Load())
			}
			if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
				t.Fatal("restored model evidence audit", err)
			}
		})
	}
}

func TestManualReviewReceiptRejectsRevokedNamedSession(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{}, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		select {
		case <-release:
			w.WriteHeader(http.StatusServiceUnavailable)
		case <-r.Context().Done():
		}
	}))
	defer provider.Close()
	f, idp, _ := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, idp)
	f.server.Config.ReviewURL, f.server.Config.ReviewModel = provider.URL+"/rank", "local-review"
	event := normalReviewEvidence(t, f, 0)
	var session string
	if err := f.server.Store.DB.QueryRow(`SELECT session_id FROM events WHERE id=?`, event).Scan(&session); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		res := nodeLabelFixtureRequest(t, f, idp, manager, "POST", "/api/v1/sessions/"+session+"/review", map[string]bool{"confirm": true})
		done <- res.Code
	}()
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("existing local ranking did not begin")
	}
	if _, ok := f.server.operatorSessions.End(manager); !ok {
		t.Fatal("named fixture session unavailable")
	}
	release <- struct{}{}
	select {
	case status := <-done:
		if status != 401 {
			t.Fatal("revoked named session received manual result", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("manual review did not finish")
	}
	var reviews, settled int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='session_reviewed'`).Scan(&reviews); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call'`).Scan(&settled); err != nil {
		t.Fatal(err)
	}
	if reviews != 0 || settled != 1 {
		t.Fatal("revocation lost model accounting or signed disclosure", reviews, settled)
	}
}
