package control

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

const testOperatorPass = "synthetic operator fixture"
const operatorSessionURL = "/api/v1/operator/session"

func provisionTestOperator(t *testing.T, f *controlFixture, role string) string {
	t.Helper()
	parent := filepath.Join(t.TempDir(), "keys")
	if err := privatefile.Mkdir(parent); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(parent, "fixture.token")
	if _, err := f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{
		ID: "test-" + role, Role: role, Action: "create", Lifetime: time.Hour, Output: output, Password: []byte(testOperatorPass),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}
func loginTestOperator(t *testing.T, f *controlFixture, key string) string {
	t.Helper()
	res := f.request(t, "POST", operatorSessionURL, key, map[string]any{"password": testOperatorPass})
	if res.Code != 201 {
		t.Fatalf("login %d", res.Code)
	}
	if res.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("login cache policy")
	}
	var result struct {
		Token   string
		Session operator.Session
	}
	if err := json.Unmarshal(res.Body.Bytes(), &result); err != nil || !operator.IsSession(result.Token) || result.Session.Reference == "" {
		t.Fatal("invalid login response")
	}
	return result.Token
}

func TestOperatorRolesAndAudit(t *testing.T) {
	f := newControlFixture(t)
	for _, role := range []string{operator.Analyst, operator.Evidence, operator.Auditor, operator.Approver, operator.Publisher} {
		t.Run(role, func(t *testing.T) {
			key := provisionTestOperator(t, f, role)
			token := loginTestOperator(t, f, key)
			for _, route := range []struct {
				method, path, allowed string
				status                int
			}{
				{"GET", operatorSessionURL, "*", 200},
				{"GET", "/api/v1/operators", operator.Auditor, 200},
				{"GET", "/api/v1/operators/test-" + role + "/history", operator.Auditor, 200},
				{"GET", "/api/v1/audit", operator.Auditor, 200},
				{"GET", "/api/v1/health", operator.Auditor, 200},
				{"GET", "/api/v1/alerts", operator.Analyst, 200},
				{"GET", "/api/v1/approvals", operator.Approver, 200},
				{"GET", "/api/v1/scenario-deployments", operator.Publisher, 200},
				{"GET", "/api/v1/sessions", "analyst evidence", 200},
				{"POST", "/api/v1/sessions/8fe90eec-20af-4bd3-bc6f-fc7fcc792066/evidence", "", 0},
				{"POST", "/api/v1/sessions/8fe90eec-20af-4bd3-bc6f-fc7fcc792066/source-identity", "", 0},
				{"GET", "/api/v1/events/export", "", 0},
				{"GET", "/api/v1/events/siem", "", 0},
				{"POST", "/api/v1/nodes", "", 0},
				{"PUT", "/api/v1/policy", "", 0},
				{"HEAD", "/api/v1/audit", "", 0},
				{"GET", "/metrics", "", 0},
			} {
				want := 403
				if route.allowed == "*" || strings.Contains(route.allowed, role) {
					want = route.status
				}
				res := f.request(t, route.method, route.path, token, nil)
				if res.Code != want {
					t.Errorf("%s %s status %d want %d", route.method, route.path, res.Code, want)
				}
				if strings.Contains(res.Body.String(), key) || strings.Contains(res.Body.String(), token) || strings.Contains(res.Body.String(), testOperatorPass) {
					t.Fatal("operator secret in protected response")
				}
			}
			if res := f.request(t, "GET", "/internal/v1/policy", token, nil); res.Code != 401 {
				t.Errorf("node route %d", res.Code)
			}
			if res := f.request(t, "DELETE", operatorSessionURL, token, nil); res.Code != 204 {
				t.Errorf("logout %d", res.Code)
			}
			if res := f.request(t, "GET", operatorSessionURL, token, nil); res.Code != 401 {
				t.Fatal("session survived logout")
			}
		})
	}
	if ok, err := f.server.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal(err)
	}
	var n int
	if err := f.server.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='operator_denied' AND detail LIKE '%operator:test-evidence%' AND detail LIKE '%actor_session%'").Scan(&n); err != nil || n < 1 {
		t.Fatal(n, err)
	}
	if permits(operator.Analyst, "GET", "GET /api/v1/not-registered") || permits("future", "GET", "GET /api/v1/audit") {
		t.Fatal("implicit privilege")
	}
}

func TestOperatorAuthenticationAndRevocation(t *testing.T) {
	f := newControlFixture(t)
	key := provisionTestOperator(t, f, operator.Analyst)
	if res := f.request(t, "GET", "/api/v1/alerts", key, nil); res.Code != 401 {
		t.Fatal("key alone accepted")
	}
	if res := f.request(t, "POST", operatorSessionURL, key, map[string]any{"password": "unrelated fixture"}); res.Code != 401 {
		t.Fatal(res.Code)
	}
	token := loginTestOperator(t, f, key)
	req := httptest.NewRequest("GET", operatorSessionURL, nil)
	req.RemoteAddr = "192.0.2.10:12345"
	req.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	f.server.Handler.ServeHTTP(response, req)
	if response.Code != 403 {
		t.Fatal("cleartext external transport", response.Code)
	}
	for i, action := range []string{"suspend", "resume", "role", "revoke"} {
		edit := operator.Mutation{ID: "test-analyst", Action: action, Revision: i + 1}
		if action == "role" {
			edit.Role = operator.Auditor
		}
		if _, err := f.server.operatorRegistry().Apply(t.Context(), edit, time.Now()); err != nil {
			t.Fatal(err)
		}
		if res := f.request(t, "GET", operatorSessionURL, token, nil); res.Code != 401 {
			t.Fatal(action, res.Code)
		}
		if action == "resume" || action == "role" {
			token = loginTestOperator(t, f, key)
		}
	}
	if res := f.request(t, "POST", operatorSessionURL, key, map[string]any{"password": testOperatorPass}); res.Code != 401 {
		t.Fatal("revoked credential accepted")
	}
	if res := f.request(t, "GET", "/api/v1/overview", f.admin, nil); res.Code != 200 {
		t.Fatal("legacy owner", res.Code)
	}
}

func TestOperatorLogoutAuditSurvivesClosedTab(t *testing.T) {
	f := newControlFixture(t)
	id := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	ctx, cancel := context.WithCancel(t.Context())
	req := httptest.NewRequestWithContext(ctx, "DELETE", operatorSessionURL, nil)
	req.RemoteAddr = "127.0.0.1:4000"
	req.Header.Set("Authorization", "Bearer "+id)
	cancel()
	res := httptest.NewRecorder()
	f.server.operatorLogout(res, req)
	var count int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action='operator_logout'`).Scan(&count); err != nil ||
		count != 1 || res.Code != 204 || f.server.storageFailures.Load() != 0 {
		t.Fatal("logout missing its audit after requester detached", count, res.Code, err)
	}
}

func TestOperatorConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to run the local console browser test")
	}
	f := newControlFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	lines := []string{hub.URL, testOperatorPass}
	for _, role := range []string{operator.Auditor, operator.Analyst, operator.Evidence, operator.Approver, operator.Publisher} {
		key := provisionTestOperator(t, f, role)
		lines = append(lines, key)
		if role == operator.Auditor {
			loginTestOperator(t, f, key)
			loginTestOperator(t, f, key)
		}
	}
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/operator_console.py")
	cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		message := string(out)
		for _, v := range lines[1:] {
			message = strings.ReplaceAll(message, v, "[private]")
		}
		t.Fatalf("operator console: %v\n%s", err, message)
	}
	t.Logf("browser storage interruptions: canceled=%d deadline=%d", f.server.storageCanceled.Load(), f.server.storageTimedOut.Load())
	var logins, logouts int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FILTER (WHERE action='operator_login'), COUNT(*) FILTER (WHERE action='operator_logout') FROM audit`).Scan(&logins, &logouts); err != nil ||
		logins != 7 || logouts != 5 || f.server.storageFailures.Load() != 0 || f.server.storageTimedOut.Load() != 0 {
		t.Fatal("operator lifecycle audit or storage checks", logins, logouts, f.server.storageFailures.Load(), err)
	}
}
