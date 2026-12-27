package control

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/operator"
)

func TestOperatorSessionManagement(t *testing.T) {
	f := newControlFixture(t)
	const self = "/api/v1/operator/sessions"
	const target = "/api/v1/operators/test-analyst/sessions"
	key := provisionTestOperator(t, f, operator.Analyst)
	first := loginTestOperator(t, f, key)
	second := loginTestOperator(t, f, key)
	auditor := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Auditor))
	list := func(path, token string, expected int) string {
		t.Helper()
		res := f.request(t, "GET", path, token, nil)
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("list %s %d", path, res.Code)
		}
		var out struct {
			Items    []operator.Session
			Current  string
			Revision int
		}
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil || len(out.Items) != expected || out.Revision != 1 {
			t.Fatalf("invalid list of %d logins", expected)
		}
		for _, secret := range []string{first, second, auditor, key, testOperatorPass} {
			if strings.Contains(res.Body.String(), secret) {
				t.Fatal("login secret in response")
			}
		}
		return out.Current
	}
	ref1 := list(self, first, 2)
	ref2 := list(self, second, 2)
	other := list(self, auditor, 1)
	if ref1 == "" || ref2 == "" || ref1 == ref2 || list(target, auditor, 2) != "" || list(target, f.admin, 2) != "" {
		t.Fatal("session ownership")
	}
	check := func(method, path, token string, body any, code int) {
		t.Helper()
		if res := f.request(t, method, path, token, body); res.Code != code {
			t.Fatalf("%s %s %d expected %d", method, path, res.Code, code)
		}
	}
	scope := func(refs ...string) any { return map[string]any{"revision": 1, "references": refs} }
	check("GET", target, first, nil, 403)
	check("GET", self+"?id=test-auditor", first, nil, 400)
	check("GET", self, f.admin, nil, 401)
	check("GET", operatorSessionURL, ref1, nil, 401)
	check("POST", target+"/revoke", auditor, scope(ref1), 403)
	for _, bad := range []any{scope(ref1), scope(other), scope(ref2, ref2), scope(other, ref2), scope(), map[string]any{"revision": 2, "references": []string{ref2}}} {
		check("POST", self+"/revoke", first, bad, 409)
	}
	check("POST", self+"/revoke", first, scope(ref2), 200)
	check("GET", operatorSessionURL, second, nil, 401)
	check("POST", self+"/revoke", first, scope(ref2), 409)
	if list(self, first, 1) != ref1 {
		t.Fatal("current login lost")
	}
	replacement := loginTestOperator(t, f, key)
	check("POST", target+"/revoke", f.admin, scope(ref1), 200)
	check("GET", operatorSessionURL, first, nil, 401)
	if list(self, replacement, 1) == ref1 {
		t.Fatal("old session reference reused")
	}
	entries, err := f.server.Store.AuditEntries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, entry := range entries {
		detail := entry["detail"].(string)
		if strings.Contains(detail, "os1.") || strings.Contains(detail, "op1.") {
			t.Fatal("audit contains a secret")
		}
		if entry["action"] == "operator_termination_requested" && strings.Contains(detail, "test-analyst") &&
			((strings.Contains(detail, "legacy:admin") && strings.Contains(detail, ref1)) ||
				(strings.Contains(detail, "operator:test-analyst") && strings.Contains(detail, ref2))) {
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("audit attribution %d", seen)
	}
	_, err = f.server.operatorRegistry().Apply(t.Context(), operator.Mutation{ID: "test-analyst", Action: "suspend", Revision: 1}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	check("GET", target, f.admin, nil, 404)
	check("GET", self, replacement, nil, 401)
	_ = f.server.Store.Close()
	if res := f.request(t, "POST", "/api/v1/operators/test-auditor/sessions/revoke", f.admin, scope(other)); res.Code < 500 {
		t.Fatal("accepted external termination without audit")
	}
	check("GET", operatorSessionURL, auditor, nil, 200)
}
