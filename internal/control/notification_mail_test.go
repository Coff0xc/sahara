package control

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func newNotificationControlFixture(t *testing.T) *controlFixture {
	t.Helper()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "mail")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample.mail.json")
	if err := privatefile.WriteExclusive(path, []byte(`{"domain":"sample.invalid","relay":"smtp.sample.invalid","from":"alert@sample.invalid","to":"duty@sample.invalid","max_per_minute":4}`)); err != nil {
		t.Fatal(err)
	}
	// Handler only. No dispatcher starts in this fixture.
	return newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.NotificationMailFile = path
		cfg.NotificationPerMinute = 2
		cfg.NotificationHandoffFile = handoffTestSettings(t, dir)
	})
}

func TestNotificationMailControl(t *testing.T) {
	f := newNotificationControlFixture(t)
	approver := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	check := func(r *httptest.ResponseRecorder, want int) {
		t.Helper()
		if r.Code != want {
			t.Fatalf("status %d want %d", r.Code, want)
		}
		for _, hidden := range []string{"alert@", "duty@", "smtp.sample.invalid", ".mail.json"} {
			if strings.Contains(r.Body.String(), hidden) {
				t.Fatal("private mail data exposed")
			}
		}
	}
	r := f.request(t, "GET", "/api/v1/connectors", f.admin, nil)
	check(r, 200)
	var out struct {
		Mail notify.MailStatus `json:"mail"`
	}
	if json.Unmarshal(r.Body.Bytes(), &out) != nil || !out.Mail.Configured || out.Mail.PerMinute != 2 || out.Mail.Domain != "sample.invalid" || len(out.Mail.Fingerprint) != 64 {
		t.Fatal("mail availability")
	}
	p := store.NotificationPolicy{Template: "email", Kinds: []string{"alert.raised"}, MinimumSeverity: "medium", MinimumAgentRisk: 35}
	in := notify.Input{Label: "Synthetic", Policy: &p, MailProfile: out.Mail.Fingerprint}
	path := "/api/v1/connectors/" + out.Mail.ConnectorID
	check(f.request(t, "POST", "/api/v1/connectors/preview", f.admin, p), 200)
	check(f.request(t, "PUT", path, approver, in), 403)
	in.URL = "https://sample.invalid"
	check(f.request(t, "PUT", path, f.admin, in), 422)
	in.URL = ""
	check(f.request(t, "PUT", path, f.admin, in), 200)
	check(f.request(t, "GET", "/api/v1/approvals", approver, nil), 200)
	check(f.request(t, "POST", "/api/v1/approvals/connectors/"+out.Mail.ConnectorID+"/approve", approver, map[string]int{"expected_version": 1}), 200)
	if err := f.server.Store.EnqueueNotification(t.Context(), "mail-sample", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	check(f.request(t, "POST", path+"/revoke", f.admin, map[string]int{"expected_version": 2}), 200)
	rows, err := f.server.Notifications.Deliveries(t.Context())
	if err != nil || len(rows) != 1 || rows[0].Attempts != 0 || rows[0].Status != "canceled" {
		t.Fatal("unexpected dispatch", err)
	}
	disabled := newControlFixture(t)
	check(disabled.request(t, "PUT", path, disabled.admin, in), 409)
	cfg := disabled.config
	cfg.StateDir = filepath.Join(t.TempDir(), "state")
	cfg.NotificationMailFile = filepath.Join(t.TempDir(), "missing.mail.json")
	if _, err := New(t.Context(), cfg); err != notify.ErrMailSettings {
		t.Fatal("missing private file accepted")
	}
	cfg.NotificationMailFile = f.config.NotificationMailFile
	dir := t.TempDir()
	if err := privatefile.WriteExclusive(filepath.Join(dir, "site.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	cfg.StateDir = filepath.Join(dir, "control")
	if _, err := New(t.Context(), cfg); err == nil {
		t.Fatal("managed site accepted")
	}
}
