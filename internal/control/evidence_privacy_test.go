package control

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestHistoricalEvidenceExportRedactsRetainedFields(t *testing.T) {
	f := newControlFixture(t)
	key, err := f.server.Registry.EvidenceKey(t.Context(), "edge-01")
	if err != nil {
		t.Fatal(err)
	}
	cryptoKey, err := fernet.ParseKey(key)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "legacy-fixture-sensitive"
	const unsafeIndicator = "sk-sahara-fixturetoken.example.test"
	for _, version := range []int{1, 2} {
		eventID := uuid.New()
		record := model.Evidence{
			Version: version, EventID: eventID, SensorID: "edge-01-ssh",
			ObservedAt: model.Epoch(time.Now()), PeerIP: "192.0.2.42", Protocol: "ssh",
			Summary: "password = [redacted] " + secret, InputSHA256: strings.Repeat("a", 64),
			Indicators: []string{"example.test", unsafeIndicator},
		}
		if version == 2 {
			record.Terminal = &model.TerminalCapture{
				Stdin: "Authorization: [redacted] " + secret, Stdout: "token_id=" + secret,
				Stderr: "Cookie: session=" + secret, CWD: "secret_key=" + secret,
			}
		}
		// Seal the original record directly to simulate evidence written by
		// an older node, without applying the current capture-time policy.
		raw, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := cryptoKey.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		obs := model.Observation{
			EventID: eventID, SensorID: record.SensorID, SessionKey: strings.Repeat("a", 64),
			PeerRef: strings.Repeat("b", 24), Transport: "ssh", Target: "config", Method: "SSH",
			Signals: []model.Signal{}, Evidence: sealed,
		}
		w := f.request(t, "POST", "/internal/v1/interact", f.node, obs)
		var reply model.Reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.SessionID == "" {
			t.Fatalf("ingest fixture: %d", w.Code)
		}
		for _, endpoint := range []string{"/evidence", "/report"} {
			w = f.request(t, "POST", "/api/v1/sessions/"+reply.SessionID+endpoint, f.admin, nil)
			if w.Code != 200 || strings.Contains(w.Body.String(), secret) || strings.Contains(w.Body.String(), unsafeIndicator) || !strings.Contains(w.Body.String(), "example.test") || !strings.Contains(w.Body.String(), record.InputSHA256) {
				t.Fatalf("historical export %s failed: %d", endpoint, w.Code)
			}
			if endpoint == "/report" {
				var signed evidence.SignedReport
				decoder := json.NewDecoder(w.Body)
				decoder.UseNumber()
				if decoder.Decode(&signed) != nil || !evidence.VerifyReport(f.server.Store.AuditKey, signed) {
					t.Fatal("redacted report did not retain its signature contract")
				}
			}
		}
		var retained string
		if err := f.server.Store.DB.QueryRow("SELECT sealed FROM event_evidence WHERE event_id=?", eventID.String()).Scan(&retained); err != nil || retained != sealed {
			t.Fatal("historical ciphertext was changed")
		}
	}
}

func TestControlTrustedProxyRequiresSecureForwardedTransport(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) {
		cfg.TrustedProxyCIDRs = "127.0.0.1"
	})
	for _, item := range []struct {
		remote, protocol string
		want             int
	}{
		{"127.0.0.1:1000", "https", http.StatusUnauthorized},
		{"127.0.0.1:1000", "http", http.StatusForbidden},
		{"203.0.113.8:1000", "https", http.StatusForbidden},
	} {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/operator/session", nil)
		r.RemoteAddr = item.remote
		r.Header.Set("X-Forwarded-For", "198.51.100.7")
		r.Header.Set("X-Forwarded-Proto", item.protocol)
		w := httptest.NewRecorder()
		f.server.Handler.ServeHTTP(w, r)
		if w.Code != item.want {
			t.Fatalf("operator transport: %d, want %d", w.Code, item.want)
		}
	}
}

func TestHistoricalAgentAndLifecycleEvidenceRedaction(t *testing.T) {
	f := newControlFixture(t)
	key, err := f.server.Registry.EvidenceKey(t.Context(), "edge-01")
	if err != nil {
		t.Fatal(err)
	}
	cryptoKey, err := fernet.ParseKey(key)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "synthetic-legacy-evidence-value"
	reseal := func(sealed string) string {
		t.Helper()
		opened, err := evidence.Open(key, sealed)
		if err != nil {
			t.Fatal(err)
		}
		opened.Summary = "Authorization: [redacted] " + secret
		raw, err := json.Marshal(opened)
		if err != nil {
			t.Fatal(err)
		}
		result, err := cryptoKey.Encrypt(raw)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	action := insider.Action{EventID: uuid.NewString(), AgentID: "legacy-fixture", Principal: "svc", Action: "read", Resource: "/srv/app", ObservedAt: model.Epoch(time.Now())}
	if w := f.request(t, http.MethodPost, "/internal/v1/agent-actions", f.node, action); w.Code != http.StatusAccepted {
		t.Fatalf("agent fixture: %d", w.Code)
	}
	stored, found, err := f.server.Store.AgentEvent(t.Context(), action.EventID)
	if err != nil || !found {
		t.Fatal("agent fixture unavailable")
	}
	agentSealed := reseal(stored.Evidence)
	if _, err := f.server.Store.DB.Exec("UPDATE agent_events SET evidence=? WHERE id=?", agentSealed, action.EventID); err != nil {
		t.Fatal(err)
	}
	connection := uuid.NewString()
	lifecycle := controlLifecycleObservation(t, f, "192.0.2.9", connection, "connected")
	lifecycle.Evidence = reseal(lifecycle.Evidence)
	if w := f.request(t, http.MethodPost, "/internal/v1/interact", f.node, lifecycle); w.Code != http.StatusOK {
		t.Fatalf("lifecycle fixture: %d", w.Code)
	}
	for _, path := range []string{"/api/v1/agent-events/" + action.EventID + "/evidence", "/api/v1/ssh-connections/" + connection + "/evidence"} {
		w := f.request(t, http.MethodPost, path, f.admin, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), secret) || !strings.Contains(w.Body.String(), "[redacted]") {
			t.Fatalf("historical evidence read %s: %d", path, w.Code)
		}
	}
	var sealed string
	if err := f.server.Store.DB.QueryRow("SELECT evidence FROM agent_events WHERE id=?", action.EventID).Scan(&sealed); err != nil || sealed != agentSealed {
		t.Fatal("agent evidence was rewritten")
	}
	if err := f.server.Store.DB.QueryRow("SELECT sealed FROM ssh_lifecycle WHERE id=?", lifecycle.EventID.String()).Scan(&sealed); err != nil || sealed != lifecycle.Evidence {
		t.Fatal("lifecycle evidence was rewritten")
	}
}
