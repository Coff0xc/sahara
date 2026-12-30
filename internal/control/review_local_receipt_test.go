package control

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
)

type localReviewReceipt struct {
	Slot     int    `json:"slot"`
	Version  int    `json:"version"`
	Sequence int64  `json:"sequence"`
	Record   string `json:"record_sha256"`
	Source   string `json:"source"`
	Reason   string `json:"reason"`
	Reserved bool   `json:"reserved"`
	CallID   string `json:"model_call_id"`
}

func readLocalReviewReceipt(t *testing.T, f *controlFixture) localReviewReceipt {
	t.Helper()
	var raw string
	if err := f.server.Store.DB.QueryRow(`SELECT detail FROM audit WHERE action='review_local_run_committed' ORDER BY id DESC LIMIT 1`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var receipt localReviewReceipt
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil || receipt.Slot != 1 || receipt.Version != 1 || receipt.Sequence < 1 || receipt.Source != "deterministic" {
		t.Fatal("invalid signed local result", receipt, err)
	}
	var material []byte
	if err := f.server.Store.DB.QueryRow(`SELECT record FROM review_runs WHERE slot=? AND seq=? AND version=?`, receipt.Slot, receipt.Sequence, receipt.Version).Scan(&material); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(material)
	if hex.EncodeToString(digest[:]) != receipt.Record {
		t.Fatal("signed material digest differs from independently retained result")
	}
	return receipt
}

func TestReviewLocalReceiptRollsBackAndRetriesOnce(t *testing.T) {
	f := newControlFixture(t)
	setReviewLaneRule(t, f, 1, false)
	initial := automationStatus(t, f)
	event := normalReviewEvidence(t, f, 0)
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER stop_local_receipt BEFORE INSERT ON audit WHEN NEW.action='review_local_run_committed' BEGIN SELECT RAISE(ABORT,'local receipt unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.server.reviewBatch(t.Context()); err == nil {
		t.Fatal("local review committed despite unsigned material")
	}
	if failed := automationStatus(t, f); failed.Rule.Cursor != initial.Rule.Cursor || len(failed.Runs) != 0 {
		t.Fatal("failed signature advanced local task cursor")
	}
	if _, err := f.server.Store.DB.Exec(`DROP TRIGGER stop_local_receipt`); err != nil {
		t.Fatal(err)
	}
	var expires int64
	if err := f.server.Store.DB.QueryRow(`SELECT expires_ms FROM review_readonly_claims WHERE slot=1 AND active=1`).Scan(&expires); err != nil {
		t.Fatal("failed material transaction did not retain its lease", err)
	}
	if wait := time.Until(time.UnixMilli(expires)); wait > 0 {
		time.Sleep(wait + 10*time.Millisecond)
	}
	automationTick(t, f)
	receipt := readLocalReviewReceipt(t, f)
	var retainedEvent string
	if err := f.server.Store.DB.QueryRow(`SELECT event FROM review_runs WHERE slot=1 AND seq=?`, receipt.Sequence).Scan(&retainedEvent); err != nil || retainedEvent != event {
		t.Fatal("signed sequence did not bind actual retained event", err)
	}
	if receipt.Reserved || receipt.CallID != "" || receipt.Reason != "disabled" {
		t.Fatal("ordinary local result invented provider usage", receipt)
	}
	organizationRestart(t, f, f.config)
	automationTick(t, f)
	var n int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_local_run_committed'`).Scan(&n); err != nil || n != 1 {
		t.Fatal("restart duplicated signed local completion", err, n)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("local material audit invalid", err)
	}
}

func TestReviewLocalFallbackReceiptRetainsActualReservation(t *testing.T) {
	var attempts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) > 1 {
			writeReviewAnalysis(w, "[0,1]", "0:other", nil)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer provider.Close()
	f := newControlFixtureWithConfig(t, func(c *config.Config) { c.ReviewURL, c.ReviewModel = provider.URL+"/rank", "local-review" })
	setReviewLaneRule(t, f, 1, true)
	normalReviewEvidence(t, f, 0)
	state := automationTick(t, f)
	receipt := state.Pending
	if attempts.Load() != 1 || len(state.Runs) != 0 || receipt == nil || !receipt.Reserved || !receipt.Retryable || receipt.CallID == "" || receipt.Reason != "unavailable" {
		t.Fatal("fallback lost actual provider reservation", receipt)
	}
	var n int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='model_call' AND json_extract(detail,'$.call_id')=? AND json_extract(detail,'$.result')='failure'`, receipt.CallID).Scan(&n); err != nil || n != 1 {
		t.Fatal("local fallback falsified provider outcome", err, n)
	}
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='review_run_committed'`).Scan(&n); err != nil || n != 0 {
		t.Fatal("local fallback falsely signed as successful model result", err, n)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("reservation and fallback audit invalid", err)
	}
	if again := automationTick(t, f); again.Pending == nil || attempts.Load() != 1 {
		t.Fatal("charged failure auto-retried")
	}
	retry := map[string]any{"expected": 1, "confirm": true, "retry_sequence": receipt.Sequence, "retry_call_id": receipt.CallID}
	automationRequest(t, f, "PUT", automationURL, f.admin, retry, 200)
	automationRequest(t, f, "PUT", automationURL, f.admin, retry, 409)
	got := automationTick(t, f)
	if attempts.Load() != 2 || got.Pending != nil || len(got.Runs) != 1 || got.Runs[0].Result.Analysis == nil || got.Runs[0].Result.CallID == receipt.CallID {
		t.Fatal("explicit retry did not complete exactly once", got)
	}
}
