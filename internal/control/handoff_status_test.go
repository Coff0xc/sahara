package control

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sqliteutil"
	"github.com/Coff0xc/sahara/internal/store"
)

type localStatusTransport struct{ receiver *httptest.Server }

func (t localStatusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	local, err := url.Parse(t.receiver.URL)
	if err != nil {
		return nil, err
	}
	clone := r.Clone(r.Context())
	clone.URL.Scheme, clone.URL.Host = local.Scheme, local.Host
	return t.receiver.Client().Transport.RoundTrip(clone)
}

func TestHandoffStatusAuthenticatesDownstreamHistoryWithoutActions(t *testing.T) {
	for _, scenario := range []struct {
		name, channel string
		states        []string
	}{
		{"ticket", "ticket", []string{"opened", "in_progress", "completed", "closed"}},
		{"soar-success", "soar", []string{"awaiting_approval", "approved", "completed", "closed"}},
		{"soar-failure", "soar", []string{"awaiting_approval", "approved", "failed", "closed"}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			channel, states := scenario.channel, scenario.states
			public, private, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			defer clear(private)
			key := make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				t.Fatal(err)
			}
			defer clear(key)
			dir, err := privatefile.MkdirTemp(t.TempDir(), "handoff-status")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "test.handoff.json")
			profile, err := json.Marshal(map[string]map[string]string{channel: {"url": "https://status.sample.invalid/private/" + channel, "request_key": base64.StdEncoding.EncodeToString(key), "receipt_public_key": base64.StdEncoding.EncodeToString(public)}})
			if err != nil || privatefile.WriteExclusive(path, profile) != nil {
				t.Fatal("fixture settings")
			}
			const vendor = "private-vendor-reference-123"
			ledgerDSN, err := sqliteutil.DSN(filepath.Join(dir, "receiver.db"), url.Values{"mode": {"rwc"}})
			if err != nil {
				t.Fatal(err)
			}
			ledger, err := sql.Open("sqlite", ledgerDSN)
			if err != nil {
				t.Fatal(err)
			}
			defer ledger.Close()
			ledger.SetMaxOpenConns(1)
			if _, err := ledger.Exec(`CREATE TABLE ticket(handoff_key TEXT PRIMARY KEY,request_sha TEXT NOT NULL,accepted_sha TEXT NOT NULL,reference TEXT NOT NULL,state TEXT NOT NULL,revision INTEGER NOT NULL,observed INTEGER NOT NULL,receipt_sha TEXT NOT NULL)`); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var calls int
			var requestDigest, acceptedDigest, handoffKey string
			receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				id, challenge := r.Header.Get("Idempotency-Key"), r.Header.Get("X-Sahara-Receipt-Challenge")
				mac := hmac.New(sha256.New, key)
				_, _ = fmt.Fprintf(mac, "%s.%s.%s.", r.Header.Get("X-Sahara-Timestamp"), id, challenge)
				_, _ = mac.Write(raw)
				if err != nil || id == "" || challenge == "" || !hmac.Equal([]byte(r.Header.Get("X-Sahara-Signature")), []byte("sha256="+hex.EncodeToString(mac.Sum(nil)))) {
					t.Error("invalid approved handoff request")
					w.WriteHeader(400)
					return
				}
				bodyDigest := fmt.Sprintf("%x", sha256.Sum256(raw))
				body, err := json.Marshal(map[string]string{"schema": "sahara.handoff.receipt.v1", "handoff_key": id, "request_sha256": bodyDigest, "status": "accepted"})
				if err != nil {
					t.Error(err)
					return
				}
				signature := ed25519.Sign(private, append([]byte("sahara.handoff.receipt.v1\n"+challenge+"\n"), body...))
				ackDigest := fmt.Sprintf("%x", sha256.Sum256(body))
				// The external fixture is an independent durable receiver. It
				// commits one ticket before acknowledging the actual TLS handoff.
				if _, err := ledger.Exec(`INSERT INTO ticket VALUES(?,?,?,?,?,0,0,'')`, id, bodyDigest, ackDigest, vendor, "received"); err != nil {
					t.Error("receiver could not commit the ticket", err)
					w.WriteHeader(500)
					return
				}
				mu.Lock()
				calls++
				requestDigest, acceptedDigest, handoffKey = bodyDigest, ackDigest, id
				mu.Unlock()
				w.Header().Set("X-Sahara-Receipt-Signature", base64.StdEncoding.EncodeToString(signature))
				_, _ = w.Write(body)
			}))
			defer receiver.Close()
			f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.NotificationHandoffFile = path })
			manager := f.server.Notifications
			manager.Client.Transport = localStatusTransport{receiver: receiver}
			approver := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
			analyst := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
			target := manager.HandoffProfiles()[channel]
			connectorPath := "/api/v1/connectors/" + target.ConnectorID
			policy := &store.NotificationPolicy{Template: channel, Kinds: []string{"alert.raised"}, MinimumSeverity: "medium", MinimumAgentRisk: 35}
			if res := f.request(t, "PUT", connectorPath, f.admin, notify.Input{Label: "Local status fixture", HandoffProfile: target.Fingerprint, Policy: policy}); res.Code != 200 {
				t.Fatal("connector submission", res.Code)
			}
			if res := f.request(t, "POST", "/api/v1/approvals/connectors/"+target.ConnectorID+"/approve", approver, map[string]int{"expected_version": 1}); res.Code != 200 {
				t.Fatal("independent approval", res.Code)
			}
			const event = "local-status-event"
			if err := f.server.Store.EnqueueNotification(t.Context(), event, "alert.raised", map[string]any{"severity": "high"}); err != nil {
				t.Fatal(err)
			}
			route := "/api/v1/deliveries/" + target.ConnectorID + ":" + event + "/handoff-status"
			view := func() notify.HandoffStatusView {
				t.Helper()
				response := f.request(t, "GET", route, f.admin, nil)
				var v notify.HandoffStatusView
				if response.Code != 200 || response.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body.Bytes(), &v) != nil {
					t.Fatal("status read", response.Code)
				}
				return v
			}
			if v := view(); v.State != "unknown" || v.Authenticated {
				t.Fatal("unsent handoff reported downstream state")
			}
			if err := manager.Dispatch(t.Context()); err != nil {
				t.Fatal(err)
			}
			confirmed := view()
			mu.Lock()
			confirmedTransport := calls == 1 && confirmed.RequestSHA256 == requestDigest && confirmed.AcceptedSHA256 == acceptedDigest && !confirmed.Authenticated && confirmed.State == "unknown"
			mu.Unlock()
			if !confirmedTransport {
				t.Fatal("transport receipt was treated as status")
			}
			bodyBytes := func(r notify.HandoffStatusReceipt) []byte {
				t.Helper()
				// Independent signer: sorted JSON map keys and the specified domain.
				fields := map[string]any{"schema": r.Schema, "channel": r.Channel, "handoff_key": r.HandoffKey, "request_sha256": r.RequestSHA256, "accepted_receipt_sha256": r.AcceptedSHA256, "external_reference": r.ExternalReference, "revision": r.Revision, "previous_sha256": r.PreviousSHA256, "reported_state": r.State, "observed_at": r.ObservedAt}
				body, err := json.Marshal(fields)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			sign := func(r notify.HandoffStatusReceipt) notify.HandoffStatusInput {
				t.Helper()
				sig := ed25519.Sign(private, append([]byte("sahara.handoff.status.v1\n"), bodyBytes(r)...))
				return notify.HandoffStatusInput{Receipt: r, Signature: base64.StdEncoding.EncodeToString(sig)}
			}
			current := notify.HandoffStatusReceipt{Schema: notify.HandoffStatusFormat, Channel: channel, HandoffKey: handoffKey, RequestSHA256: requestDigest, AcceptedSHA256: acceptedDigest, ExternalReference: vendor, Revision: 1, State: states[0], ObservedAt: time.Now().Unix()}
			first := sign(current)
			for _, token := range []string{f.node, analyst, approver} {
				if response := f.request(t, "POST", route, token, first); response.Code != 401 && response.Code != 403 {
					t.Fatal("other role imported status", response.Code)
				}
				if response := f.request(t, "GET", route, token, nil); response.Code != 401 && response.Code != 403 {
					t.Fatal("other role read private reference", response.Code)
				}
			}
			forged := first
			forged.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
			if res := f.request(t, "POST", route, f.admin, forged); res.Code != 422 {
				t.Fatal("forged downstream receipt accepted", res.Code)
			}
			wrong := current
			wrong.RequestSHA256 = strings.Repeat("0", 64)
			if res := f.request(t, "POST", route, f.admin, sign(wrong)); res.Code != 409 {
				t.Fatal("different accepted request bound to handoff", res.Code)
			}
			wrong = current
			wrong.State = "closed"
			if res := f.request(t, "POST", route, f.admin, sign(wrong)); res.Code != 409 {
				t.Fatal("skipped external history accepted", res.Code)
			}
			wrong = current
			wrong.ObservedAt = time.Now().Add(time.Hour).Unix()
			if res := f.request(t, "POST", route, f.admin, sign(wrong)); res.Code != 422 {
				t.Fatal("future external status accepted", res.Code)
			}
			for i, state := range states {
				tx, err := ledger.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				change, err := tx.Exec(`UPDATE ticket SET state=?,revision=revision+1,observed=? WHERE handoff_key=? AND revision=?`, state, time.Now().Unix(), handoffKey, i)
				if err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
				if n, err := change.RowsAffected(); err != nil || n != 1 {
					_ = tx.Rollback()
					t.Fatal("independent operator transition did not change exactly one ticket", n, err)
				}
				if err := tx.QueryRow(`SELECT handoff_key,request_sha,accepted_sha,reference,state,revision,observed,receipt_sha FROM ticket WHERE handoff_key=?`, handoffKey).Scan(&current.HandoffKey, &current.RequestSHA256, &current.AcceptedSHA256, &current.ExternalReference, &current.State, &current.Revision, &current.ObservedAt, &current.PreviousSHA256); err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
				input := sign(current)
				sig, err := base64.StdEncoding.DecodeString(input.Signature)
				if err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
				digest := fmt.Sprintf("%x", sha256.Sum256(append(bodyBytes(current), sig...)))
				if _, err := tx.Exec(`UPDATE ticket SET receipt_sha=? WHERE handoff_key=?`, digest, handoffKey); err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				replayed := 0
				if scenario.name == "ticket" && i == 1 {
					if python := os.Getenv("SAHARA_UI_PYTHON"); python != "" {
						raw, err := json.Marshal(input)
						file := filepath.Join(dir, "approved-status.json")
						if err != nil || privatefile.WriteExclusive(file, raw) != nil {
							t.Fatal("write signed status file")
						}
						hub := httptest.NewServer(f.server.Handler)
						defer hub.Close()
						runOpsConsole(t, python, `
import os
from playwright.sync_api import sync_playwright, expect
url, admin, receipt, reference = input(), input(), input(), input()
with sync_playwright() as p:
    browser = p.chromium.launch(executable_path=os.environ.get('SAHARA_UI_CHROMIUM'), args=['--disable-background-networking','--no-proxy-server'])
    page = browser.new_page(viewport=dict(width=390,height=844))
    page.set_default_timeout(7000)
    errors=[]
    page.on('pageerror',lambda e:errors.append(str(e)))
    page.route('**/*',lambda r: r.continue_() if r.request.url.startswith(url+'/') else r.abort())
    page.goto(url)
    page.fill('#token:enabled',admin)
    page.click('#login-form button')
    page.click('[data-tab=operations].nav-button')
    page.select_option('#delivery-filter','delivered')
    page.locator('#delivery-rows').get_by_role('button',name='下游签名状态').click()
    dialog=page.locator('#handoff-status-dialog')
    expect(dialog).to_be_visible()
    expect(dialog.locator('#handoff-status-view')).to_contain_text('已打开')
    expect(dialog.locator('#handoff-status-view')).to_contain_text(reference)
    dialog.locator('#handoff-status-file').set_input_files(receipt)
    dialog.locator('#handoff-status-submit').click()
    expect(dialog.locator('#handoff-status-feedback')).to_have_text('签名状态已登记。')
    expect(dialog.locator('#handoff-status-view')).to_contain_text('处理中')
    expect(dialog.locator('#handoff-status-view')).to_contain_text(reference)
    assert page.evaluate('document.documentElement.scrollWidth <= window.innerWidth')
    dialog.locator('#handoff-status-close').click()
    expect(dialog).not_to_be_visible()
    expect(dialog.locator('#handoff-status-view')).to_be_empty()
    expect(dialog.locator('#handoff-status-file')).to_have_value('')
    page.locator('#logout').click()
    assert not page.evaluate('(ref)=>JSON.stringify([localStorage,sessionStorage]).includes(ref)',reference)
    assert not errors, errors
    browser.close()
`, []string{hub.URL, f.admin, file, vendor})
						replayed = 1
					}
				}
				for j := replayed; j < 2; j++ {
					response := f.request(t, "POST", route, f.admin, input)
					if response.Code != 200 {
						t.Fatal("signed status or exact replay", state, response.Code, response.Body.String())
					}
				}
				if got := view(); got.State != state || !got.Authenticated || !got.CurrentProfile || got.ExternalReference != vendor || got.Revision != i+1 || got.ReceiptSHA256 != digest {
					t.Fatal("current external status mismatch", got)
				}
				if i == 0 {
					wrong = current
					wrong.Revision, wrong.PreviousSHA256, wrong.State, wrong.ExternalReference = 2, view().ReceiptSHA256, states[1], "different-reference"
					if res := f.request(t, "POST", route, f.admin, sign(wrong)); res.Code != 409 {
						t.Fatal("external reference changed within history", res.Code)
					}
				}
			}
			if res := f.request(t, "POST", route, f.admin, first); res.Code != 409 {
				t.Fatal("old state replay replaced latest", res.Code)
			}
			if res := f.request(t, "GET", "/api/v1/audit", f.admin, nil); res.Code != 200 || strings.Contains(res.Body.String(), vendor) || strings.Contains(res.Body.String(), first.Signature) {
				t.Fatal("private downstream material passed through general audit")
			}
			if err := f.server.Close(); err != nil {
				t.Fatal(err)
			}
			s, err := New(t.Context(), f.config)
			if err != nil {
				t.Fatal(err)
			}
			f.server = s
			t.Cleanup(func() { _ = s.Close() })
			if got := view(); !got.Authenticated || got.State != "closed" || got.ExternalReference != vendor || got.Revision != len(states) {
				t.Fatal("signed external history lost at restart", got)
			}
			lastConfirmed := sign(current)
			if res := f.request(t, "POST", connectorPath+"/revoke", f.admin, map[string]int{"expected_version": 2}); res.Code != 200 {
				t.Fatal("normal connector revocation", res.Code)
			}
			if got := view(); !got.Authenticated || got.CurrentProfile || got.State != "closed" {
				t.Fatal("historical status not distinguished after revocation", got)
			}
			current.Revision++
			current.PreviousSHA256 = view().ReceiptSHA256
			if res := f.request(t, "POST", route, f.admin, sign(current)); res.Code != 409 {
				t.Fatal("revoked profile accepted new status", res.Code)
			}
			// Reverting the synthetic projection alone cannot resurrect its
			// previous independently approved connector generation.
			if _, err := s.Store.DB.Exec(`UPDATE connectors SET status='active',version=2 WHERE id=?`, target.ConnectorID); err != nil {
				t.Fatal(err)
			}
			if got := view(); got.CurrentProfile {
				t.Fatal("stale connector projection overrode signed revocation")
			}
			if res := f.request(t, "POST", route, f.admin, lastConfirmed); res.Code != 409 {
				t.Fatal("revoked connector projection accepted a receipt retry", res.Code)
			}
			if _, err := s.Store.DB.Exec(`UPDATE connectors SET status='revoked',version=3 WHERE id=?`, target.ConnectorID); err != nil {
				t.Fatal(err)
			}
			var statusCount, deliveries int
			if err := s.Store.DB.QueryRow(`SELECT (SELECT COUNT(*) FROM audit WHERE action='notification_handoff_status'),(SELECT COUNT(*) FROM notification_deliveries)`).Scan(&statusCount, &deliveries); err != nil || statusCount != len(states) || deliveries != 1 {
				t.Fatal("status reporting created duplicate downstream effects or did not persist", statusCount, deliveries, err)
			}
			if ok, err := s.Store.VerifyAudit(t.Context()); err != nil || !ok {
				t.Fatal("audit authority invalid", err)
			}
			var mockTickets, mockRevision int
			var mockState string
			if err := ledger.QueryRow(`SELECT (SELECT COUNT(*) FROM ticket),revision,state FROM ticket WHERE handoff_key=?`, handoffKey).Scan(&mockTickets, &mockRevision, &mockState); err != nil || mockTickets != 1 || mockRevision != len(states) || mockState != "closed" {
				t.Fatal("independent downstream ticket state or count differs", mockTickets, mockRevision, mockState, err)
			}
			// A damaged signed summary must not be served as a valid state.
			if _, err := s.Store.DB.Exec(`UPDATE audit SET detail=json_set(detail,'$.reported_state','forged') WHERE action='notification_handoff_status' AND json_extract(detail,'$.revision')=1`); err != nil {
				t.Fatal(err)
			}
			if res := f.request(t, "GET", route, f.admin, nil); res.Code != 503 || strings.Contains(res.Body.String(), vendor) {
				t.Fatal("damaged status history remained readable", res.Code)
			}
			mu.Lock()
			defer mu.Unlock()
			if calls != 1 {
				t.Fatal("receiving status caused an external action", calls)
			}
			t.Logf("one actual local TLS handoff, %d authenticated downstream statements, exact retries deduplicated, revoked profile retains only historical read", statusCount)
		})
	}
}
