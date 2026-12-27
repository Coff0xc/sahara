package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/notify"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
)

func handoffTestSettings(t *testing.T, dir string) string {
	t.Helper()
	settings := map[string]map[string]string{}
	for _, name := range []string{"ticket", "soar"} {
		pub, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		secret := make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			t.Fatal(err)
		}
		settings[name] = map[string]string{"url": "https://handoff.sample.invalid/private/" + name, "request_key": base64.StdEncoding.EncodeToString(secret), "receipt_public_key": base64.StdEncoding.EncodeToString(pub)}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sample.handoff.json")
	if err := privatefile.WriteExclusive(path, raw); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNotificationHandoffControl(t *testing.T) {
	f := newNotificationControlFixture(t)
	reviewer := loginTestOperator(t, f, provisionTestOperator(t, f, operator.Approver))
	check := func(r *httptest.ResponseRecorder, want int) {
		t.Helper()
		if r.Code != want {
			t.Fatalf("status %d want %d", r.Code, want)
		}
		for _, hidden := range []string{"private/", "request_key", "receipt_public_key", ".handoff.json"} {
			if strings.Contains(r.Body.String(), hidden) {
				t.Fatal("private handoff data exposed")
			}
		}
	}
	r := f.request(t, "GET", "/api/v1/connectors", f.admin, nil)
	check(r, 200)
	var out struct {
		Targets map[string]notify.HandoffProfile `json:"handoffs"`
	}
	if json.Unmarshal(r.Body.Bytes(), &out) != nil || len(out.Targets) != 2 {
		t.Fatal("handoff availability")
	}
	for _, channel := range []string{"ticket", "soar"} {
		profile := out.Targets[channel]
		if profile.Origin != "https://handoff.sample.invalid" || len(profile.Fingerprint) != 64 {
			t.Fatal("profile")
		}
		p := store.NotificationPolicy{Template: channel, Kinds: []string{"alert.raised"}, MinimumSeverity: "medium", MinimumAgentRisk: 35}
		in := notify.Input{Label: "Synthetic", Policy: &p, HandoffProfile: profile.Fingerprint}
		path := "/api/v1/connectors/" + profile.ConnectorID
		check(f.request(t, "POST", "/api/v1/connectors/preview", f.admin, p), 200)
		check(f.request(t, "PUT", path, reviewer, in), 403)
		in.Secret = strings.Repeat("X", 40)
		check(f.request(t, "PUT", path, f.admin, in), 422)
		in.Secret = ""
		check(f.request(t, "PUT", path, f.admin, in), 200)
		check(f.request(t, "GET", "/api/v1/approvals", reviewer, nil), 200)
		check(f.request(t, "POST", "/api/v1/approvals/connectors/"+profile.ConnectorID+"/approve", reviewer, map[string]int{"expected_version": 1}), 200)
	}
	if err := f.server.Store.EnqueueNotification(t.Context(), "handoff-sample", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	rows, err := f.server.Notifications.Deliveries(t.Context())
	if err != nil || len(rows) != 2 || rows[0].Handoff == nil || rows[1].Handoff == nil || rows[0].Handoff.EventKey != rows[1].Handoff.EventKey || rows[0].Handoff.Key == rows[1].Handoff.Key || rows[0].Attempts != 0 || rows[1].Attempts != 0 {
		t.Fatal("unexpected dispatch or wrong link", err)
	}
	check(f.request(t, "GET", "/api/v1/deliveries", f.admin, nil), 200)
	for _, profile := range out.Targets {
		check(f.request(t, "POST", "/api/v1/connectors/"+profile.ConnectorID+"/revoke", f.admin, map[string]int{"expected_version": 2}), 200)
	}
	cfg := f.config
	cfg.StateDir = filepath.Join(t.TempDir(), "state")
	cfg.NotificationHandoffFile = filepath.Join(t.TempDir(), "missing.handoff.json")
	if _, err := New(t.Context(), cfg); err != notify.ErrHandoffSettings {
		t.Fatal("missing profile accepted", err)
	}
}
