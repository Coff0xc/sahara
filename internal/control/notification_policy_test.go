package control

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func TestNotificationPolicyApprovalAndPrivacy(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	key := provisionTestOperator(t, f, operator.Approver)
	token := loginTestOperator(t, f, key)
	other := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Analyst))
	const previewPath = "/api/v1/connectors/preview"
	policy := store.NotificationPolicy{Template: "webhook", Kinds: []string{"alert.raised"}, MinimumSeverity: "medium", MinimumAgentRisk: 35, WindowSeconds: 30, MuteFrom: time.Now().Unix() - 2, MuteUntil: time.Now().Unix() + 600}
	id := uuid.NewString()
	path := "/api/v1/connectors/" + id
	in := notify.Input{Label: "sample", URL: "https://receiver.invalid/hidden-path", Secret: strings.Repeat("private", 6), Policy: &policy}
	for _, role := range []string{token, other} {
		if f.request(t, "POST", previewPath, role, policy).Code != 403 || f.request(t, "PUT", path, role, in).Code != 403 {
			t.Fatal("role allowed to edit notifications")
		}
	}
	for _, invalid := range []any{in, map[string]any{"unknown": "secret"}, nil} {
		if r := f.request(t, "POST", previewPath, f.admin, invalid); r.Code < 400 || strings.Contains(r.Body.String(), "secret") {
			t.Fatal("bad preview", r.Code)
		}
	}
	r := f.request(t, "POST", previewPath, f.admin, policy)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"outcome":"muted"`) || strings.Contains(r.Body.String(), `"example"`) {
		t.Fatal("mute simulation", r.Code, r.Body.String())
	}
	if err := f.server.Store.EnqueueNotification(ctx, "pre", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*httptest.ResponseRecorder{
		f.request(t, "PUT", path, f.admin, in),
		f.request(t, "GET", "/api/v1/connectors", f.admin, nil),
		f.request(t, "GET", "/api/v1/approvals", token, nil),
	} {
		raw := r.Body.String()
		if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || strings.Contains(raw, "hidden-path") || strings.Contains(raw, in.Secret) || !strings.Contains(raw, "destination_sha256") || !strings.Contains(raw, "minimum_severity") {
			t.Fatal("invalid connector listing", r.Code)
		}
	}
	approve := "/api/v1/approvals/connectors/" + id + "/approve"
	if r := f.request(t, "POST", approve, token, map[string]int{"expected_version": 1}); r.Code != 200 {
		t.Fatal("approve", r.Code, r.Body.String())
	}
	if err := f.server.Store.EnqueueNotification(ctx, "suppressed", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	if r := f.request(t, "GET", "/api/v1/connectors", f.admin, nil); r.Code != 200 || !strings.Contains(r.Body.String(), `"muted":1`) {
		t.Fatal("mute count", r.Code, r.Body.String())
	}
	var deliveries, events int
	var audit string
	if err := f.server.Store.DB.QueryRow(`SELECT (SELECT count(*) FROM notification_deliveries),(SELECT count(*) FROM notification_events),group_concat(detail) FROM audit`).Scan(&deliveries, &events, &audit); err != nil || deliveries != 0 || events != 2 || strings.Contains(audit, "hidden-path") || strings.Contains(audit, in.Secret) || !strings.Contains(audit, "test-approver") {
		t.Fatal("privacy/facts", deliveries, events, err)
	}
	if r := f.request(t, "PUT", path, f.admin, in); r.Code != 409 {
		t.Fatal("stale edit", r.Code)
	}
	in.ExpectedVersion = 2
	policy.MuteFrom, policy.MuteUntil = 0, 0
	if r := f.request(t, "PUT", path, f.admin, in); r.Code != 200 {
		t.Fatal("new revision", r.Code)
	}
	if r := f.request(t, "POST", approve, token, map[string]int{"expected_version": 1}); r.Code != 409 {
		t.Fatal("stale approval", r.Code)
	}
	if r := f.request(t, "POST", "/api/v1/approvals/connectors/"+id+"/reject", token, map[string]int{"expected_version": 3}); r.Code != 200 {
		t.Fatal("reject", r.Code)
	}
	if _, err := f.server.Store.DB.Exec(`CREATE TRIGGER preview_audit_fail BEFORE INSERT ON audit WHEN NEW.action='notification_previewed' BEGIN SELECT RAISE(ABORT,'fixture'); END;`); err != nil {
		t.Fatal(err)
	}
	if r := f.request(t, "POST", previewPath, f.admin, policy); r.Code < 500 || strings.Contains(r.Body.String(), "example") {
		t.Fatal("unaudited preview")
	}
}

func TestNotificationPolicyBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for Playwright")
	}
	f := newNotificationControlFixture(t)
	key := provisionTestOperator(t, f, operator.Approver)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/notification_policy.py")
	cmd.Stdin = strings.NewReader(fmt.Sprintf("%s\n%s\n%s\n%s\n", hub.URL, f.admin, key, testOperatorPass))
	if out, err := cmd.CombinedOutput(); err != nil {
		msg := strings.NewReplacer(f.admin, "[private]", key, "[private]", testOperatorPass, "[private]").Replace(string(out))
		t.Fatalf("notification policy browser: %v\n%s", err, msg)
	}
}
