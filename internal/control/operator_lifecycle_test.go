package control

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func TestManagedOperatorHTTP(t *testing.T) {
	f, provider, _ := organizationFixture(t, "https://localhost:9650")
	manager := organizationLogin(t, f, provider)
	key := provisionTestOperator(t, f, operator.Analyst)
	user := loginTestOperator(t, f, key)
	request := func(token, id, body string) *httptest.ResponseRecorder {
		ref := httptest.NewRequest("POST", provider.origin+"/api/v1/operators/"+id+"/change", strings.NewReader(body))
		ref.Header.Set("Authorization", "Bearer "+token)
		ref.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		f.server.Handler.ServeHTTP(result, ref)
		if strings.Contains(result.Body.String(), manager) || strings.Contains(result.Body.String(), user) || strings.Contains(result.Body.String(), key) {
			t.Fatal("credential in response")
		}
		return result
	}
	const target = "test-analyst"
	mutation := func(action string, revision int, role string) string {
		body, _ := json.Marshal(operator.ManagedMutation{RequestID: uuid.NewString(), Action: action, ExpectedRevision: revision, Role: role})
		return string(body)
	}
	requireStatus := func(response *httptest.ResponseRecorder, want int) {
		t.Helper()
		if response.Code != want {
			t.Fatalf("management status %d want %d: %s", response.Code, want, response.Body.String())
		}
	}
	initial := mutation("suspend", 1, "")
	requireStatus(request(f.admin, target, initial), 401)
	requireStatus(request(user, target, initial), 403)
	requireStatus(request(manager, "staff-auditor", initial), 403)
	for _, body := range []string{mutation("role", 1, operator.Administrator), strings.Replace(initial, "\"action\":", "\"action\":\"suspend\",\"action\":", 1), strings.TrimSuffix(initial, "}") + `,"role":""}`, strings.TrimSuffix(initial, "}") + `,"unused":true}`} {
		requireStatus(request(manager, target, body), 422)
	}
	registry := f.server.operatorRegistry()
	checkHistory := func(want int, status string) {
		t.Helper()
		history, err := registry.History(t.Context(), target)
		if err != nil || len(history) != want || history[want-1].Status != status {
			t.Fatalf("registry history %d %s: %v", want, status, err)
		}
	}
	checkHistory(1, "active")
	// A local synthetic audit writer failure before intent recording must
	// leave the independently verified registry untouched.
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER fixture_intent BEFORE INSERT ON audit WHEN NEW.action='operator_management_requested' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	requireStatus(request(manager, target, initial), 503)
	checkHistory(1, "active")
	if _, err := f.server.Store.DB.Exec("DROP TRIGGER fixture_intent"); err != nil {
		t.Fatal(err)
	}
	// A failure in the separate result audit occurs after the signed registry
	// transaction. Verify both the 202 response and exact idempotent retry.
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER fixture_receipt BEFORE INSERT ON audit WHEN NEW.action='operator_management_committed' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	response := request(manager, target, initial)
	requireStatus(response, 202)
	var pending managedOperatorResponse
	if json.Unmarshal(response.Body.Bytes(), &pending) != nil || pending.AuditStatus != "registry_committed_control_pending" || pending.Replayed || pending.Current.Status != "suspended" {
		t.Fatal("invalid pending receipt")
	}
	checkHistory(2, "suspended")
	if _, err := f.server.Store.DB.Exec("DROP TRIGGER fixture_receipt"); err != nil {
		t.Fatal(err)
	}
	response = request(manager, target, initial)
	requireStatus(response, 200)
	var retry managedOperatorResponse
	if json.Unmarshal(response.Body.Bytes(), &retry) != nil || retry.AuditStatus != "recorded" || !retry.Replayed || retry.Change.Management == nil || pending.Change.Management == nil || *retry.Change.Management != *pending.Change.Management {
		t.Fatal("retry did not confirm original change")
	}
	checkHistory(2, "suspended")
	requireStatus(f.request(t, "GET", operatorSessionURL, user, nil), 401)
	requireStatus(request(manager, target, mutation("resume", 1, "")), 409)
	requireStatus(request(manager, target, mutation("resume", 2, "")), 200)
	checkHistory(3, "active")
	user = loginTestOperator(t, f, key)
	requireStatus(request(manager, target, mutation("role", 3, operator.Auditor)), 200)
	requireStatus(f.request(t, "GET", operatorSessionURL, user, nil), 401)
	user = loginTestOperator(t, f, key)
	requireStatus(f.request(t, "GET", "/api/v1/audit", user, nil), 200)
	requireStatus(request(manager, target, mutation("revoke", 4, "")), 200)
	requireStatus(f.request(t, "GET", operatorSessionURL, user, nil), 401)
	checkHistory(5, "revoked")
	history, err := registry.History(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range history[1:] {
		if change.Management == nil || change.Management.ManagerID != "staff-auditor" || change.Management.ManagerRevision != 2 || change.Management.ExpectedRevision != change.Revision-1 {
			t.Fatal("signed actor attribution")
		}
	}
	entries, err := f.server.Store.AuditEntries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"operator_management_requested", "operator_management_committed", "operator_management_confirmed", "operator_management_refused"} {
		if !bytes.Contains(encoded, []byte(action)) {
			t.Fatal("missing control audit", action)
		}
	}
	for _, credential := range []string{manager, key, user, testOperatorPass} {
		if bytes.Contains(encoded, []byte(credential)) {
			t.Fatal("credential in audit")
		}
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("control chain", err)
	}
}

func TestManagedOperatorGrantRechecked(t *testing.T) {
	f, provider, _ := organizationFixture(t, "https://localhost:9650")
	token := organizationLogin(t, f, provider)
	provisionTestOperator(t, f, operator.Analyst)
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: "staff-auditor", Action: "suspend", Revision: 2}, time.Now()); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(operator.ManagedMutation{RequestID: uuid.NewString(), Action: "revoke", ExpectedRevision: 1})
	req := httptest.NewRequest("POST", provider.origin+"/api/v1/operators/test-analyst/change", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	result := httptest.NewRecorder()
	f.server.Handler.ServeHTTP(result, req)
	if result.Code != 401 {
		t.Fatal("stale administrator session", result.Code)
	}
	history, err := f.server.operatorRegistry().History(t.Context(), "test-analyst")
	if err != nil || len(history) != 1 {
		t.Fatal("unexpected transition", err)
	}
}

func TestManagedOperatorRequiresVerifiedControlAudit(t *testing.T) {
	f, provider, _ := organizationFixture(t, "https://localhost:9650")
	token := organizationLogin(t, f, provider)
	provisionTestOperator(t, f, operator.Analyst)
	// An authorized local fixture simulates damaged control audit storage.
	// A newly signed account revision must never depend on that history.
	if _, err := f.server.Store.DB.Exec(`UPDATE audit SET detail='{}' WHERE id=(SELECT MIN(id) FROM audit)`); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(operator.ManagedMutation{RequestID: uuid.NewString(), Action: "suspend", ExpectedRevision: 1})
	req := httptest.NewRequest("POST", provider.origin+"/api/v1/operators/test-analyst/change", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	result := httptest.NewRecorder()
	f.server.Handler.ServeHTTP(result, req)
	if result.Code != 503 {
		t.Fatal("damaged audit accepted", result.Code)
	}
	history, err := f.server.operatorRegistry().History(t.Context(), "test-analyst")
	if err != nil || len(history) != 1 || history[0].Status != "active" {
		t.Fatal("unexpected account change", err)
	}
}

func TestManagedOperatorLifecycleBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for synthetic lifecycle console")
	}
	hub := httptest.NewUnstartedServer(nil)
	origin := "https://" + strings.Replace(hub.Listener.Addr().String(), "127.0.0.1", "localhost", 1)
	f, provider, pair := organizationFixture(t, origin)
	provisionTestOperator(t, f, operator.Analyst)
	organizationLogin(t, f, provider)
	f.config.RequireOperatorOIDC = true
	organizationRestart(t, f, f.config)
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER fixture_receipt BEFORE INSERT ON audit WHEN NEW.action='operator_management_committed' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	hub.Config.Handler = f.server.Handler
	hub.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	hub.StartTLS()
	defer hub.Close()
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/operator_lifecycle.py")
	cmd.Stdin = strings.NewReader(origin + "\n" + provider.URL + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		stage := strings.TrimSpace(string(out))
		if len(stage) > 40 || strings.Trim(stage, "abcdefghijklmnopqrstuvwxyz0123456789_ ") != "" {
			stage = "browser"
		}
		t.Fatalf("operator lifecycle failed at %s", stage)
	}
	history, err := f.server.operatorRegistry().History(t.Context(), "test-analyst")
	if err != nil || len(history) != 6 || history[5].Status != "revoked" {
		t.Fatal("browser transition history", err)
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("browser control audit chain", err)
	}
}
