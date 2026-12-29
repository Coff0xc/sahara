package control

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/aidecoy"
	"github.com/Coff0xc/sahara/internal/decoyjournal"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/google/uuid"
)

func aiJournalFixture(t *testing.T) (*controlFixture, aidecoy.Event) {
	t.Helper()
	f := newControlFixture(t)
	key, err := fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ai-evidence.db")
	journal, err := decoyjournal.Open(path, key, 100)
	if err != nil {
		t.Fatal(err)
	}
	event := aidecoy.Event{EventID: uuid.NewString(), ScenarioID: "scenario-one", ScenarioRevision: 1, PlacementID: "ssh-config", CredentialID: "cred-test", Operation: "inference_requested", Outcome: "accepted", RequestModel: "model-one", MessageCount: 1, PeerIP: "192.0.2.123", Excerpt: "private synthetic request excerpt", UserAgent: "PrivateSyntheticClient/1", RawRequestSHA256: strings.Repeat("a", 64), OccurredAt: time.Now().UTC()}
	if err := journal.Record(context.Background(), event); err != nil {
		journal.Close()
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRAP_AIDECOY_DATABASE", path)
	t.Setenv("TRAP_AIDECOY_EVIDENCE_KEY", key)
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	return f, event
}

func evidenceReadAuditCount(t *testing.T, f *controlFixture) int {
	t.Helper()
	var count int
	if err := f.server.Store.DB.QueryRow("SELECT COUNT(*) FROM audit WHERE action='ai_decoy_evidence_read'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

func TestAIDecoyOverviewIsAuthenticatedAndOmitsPrivateEvidence(t *testing.T) {
	f, event := aiJournalFixture(t)
	for _, token := range []string{"", f.node, "invalid"} {
		r := f.request(t, "GET", "/api/v1/ai-decoy", token, nil)
		if r.Code != http.StatusUnauthorized {
			t.Fatal("metadata requires admin", r.Code)
		}
	}
	r := f.request(t, "GET", "/api/v1/ai-decoy", f.admin, nil)
	if r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	for _, secret := range []string{event.PeerIP, event.Excerpt, event.UserAgent} {
		if strings.Contains(r.Body.String(), secret) {
			t.Fatal("metadata exposed private evidence")
		}
	}
	var overview struct {
		Configured     bool            `json:"configured"`
		Items          []aidecoy.Event `json:"items"`
		Classification string          `json:"classification"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &overview); err != nil {
		t.Fatal(err)
	}
	if !overview.Configured || len(overview.Items) != 1 || overview.Items[0].EventID != event.EventID || overview.Items[0].PeerIP != "" || overview.Items[0].Excerpt != "" || overview.Classification != "unassessed" {
		t.Fatal("incorrect sanitized overview")
	}
	if evidenceReadAuditCount(t, f) != 0 {
		t.Fatal("metadata should not count as private evidence access")
	}
}

func TestAIDecoyEvidenceReadRequiresAdminPostAndAuditsBeforeReturn(t *testing.T) {
	f, event := aiJournalFixture(t)
	path := "/api/v1/ai-decoy/events/" + event.EventID + "/evidence"
	for _, token := range []string{"", f.node, "invalid"} {
		r := f.request(t, "POST", path, token, map[string]any{})
		if r.Code != 401 || strings.Contains(r.Body.String(), event.PeerIP) {
			t.Fatal("unauthorized evidence access")
		}
	}
	if r := f.request(t, "GET", path, f.admin, nil); (r.Code != http.StatusMethodNotAllowed && r.Code != http.StatusNotFound) || strings.Contains(r.Body.String(), event.Excerpt) {
		t.Fatal("evidence must require POST", r.Code)
	}
	if evidenceReadAuditCount(t, f) != 0 {
		t.Fatal("unauthorized attempt recorded as successful read")
	}
	r := f.request(t, "POST", path, f.admin, map[string]any{})
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	var got aidecoy.Event
	if err := json.Unmarshal(r.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.EventID != event.EventID || got.PeerIP != event.PeerIP || got.Excerpt != event.Excerpt {
		t.Fatal("wrong private evidence")
	}
	if evidenceReadAuditCount(t, f) != 1 {
		t.Fatal("successful evidence read not audited")
	}
	var detail string
	if err := f.server.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='ai_decoy_evidence_read'").Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, event.EventID) || strings.Contains(detail, event.PeerIP) || strings.Contains(detail, event.Excerpt) {
		t.Fatal("audit should bind event without copying sensitive evidence")
	}
	if ok, err := f.server.Store.VerifyAudit(context.Background()); err != nil || !ok {
		t.Fatal("invalid audit chain", err)
	}
	// An audit write failure must prevent release of private evidence.
	if _, err := f.server.Store.DB.Exec("DROP TABLE audit"); err != nil {
		t.Fatal(err)
	}
	r = f.request(t, "POST", path, f.admin, map[string]any{})
	if r.Code != 503 || strings.Contains(r.Body.String(), event.Excerpt) || strings.Contains(r.Body.String(), event.PeerIP) {
		t.Fatal("evidence escaped failed audit")
	}
}

func TestAIDecoyNotFoundUnconfiguredAndUnavailable(t *testing.T) {
	f, _ := aiJournalFixture(t)
	r := f.request(t, "POST", "/api/v1/ai-decoy/events/"+uuid.NewString()+"/evidence", f.admin, map[string]any{})
	if r.Code != 404 {
		t.Fatal("missing event must be 404", r.Code)
	}
	r = f.request(t, "POST", "/api/v1/ai-decoy/events/not-a-uuid/evidence", f.admin, map[string]any{})
	if r.Code != 422 {
		t.Fatal("invalid id must be rejected", r.Code)
	}
	if evidenceReadAuditCount(t, f) != 0 {
		t.Fatal("missing evidence audited as read")
	}
	t.Setenv("TRAP_AIDECOY_DATABASE", "")
	r = f.request(t, "GET", "/api/v1/ai-decoy", f.admin, nil)
	if r.Code != 200 || !strings.Contains(r.Body.String(), `"configured":false`) {
		t.Fatal("unconfigured state", r.Code)
	}
	r = f.request(t, "POST", "/api/v1/ai-decoy/events/"+uuid.NewString()+"/evidence", f.admin, map[string]any{})
	if r.Code != 503 {
		t.Fatal("unconfigured evidence unavailable", r.Code)
	}
	t.Setenv("TRAP_AIDECOY_DATABASE", filepath.Join(t.TempDir(), "missing.db"))
	r = f.request(t, "GET", "/api/v1/ai-decoy", f.admin, nil)
	if r.Code != 503 {
		t.Fatal("missing journal must be unavailable", r.Code)
	}
}

func TestAIDecoyConfigurationWarningsDoNotClaimDeployment(t *testing.T) {
	f, _ := aiJournalFixture(t)
	now := time.Now().UTC()
	spec := scenario.Spec{SchemaVersion: 1, ID: "test-scene", Revision: 1, ProjectName: "Test Scene", BaseURL: "https://model.example.test/v1", ModelID: "test-model", Roles: []scenario.Role{{ID: "web", Kind: "web"}, {ID: "ai", Kind: "ai"}}, Placements: []scenario.Placement{{ID: "web-config", RoleID: "web", Path: "/srv/app/.env", ExpiresAt: now.Add(time.Hour)}}}
	bundle, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	gateway := bundle.Gateway()
	file := filepath.Join(t.TempDir(), "gateway.json")
	t.Setenv("TRAP_AIDECOY_GATEWAY", file)
	for _, expired := range []bool{false, true} {
		if expired {
			gateway.Credentials[0].ExpiresAt = now.Add(-time.Minute)
		}
		raw, err := json.Marshal(gateway)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, raw, 0600); err != nil {
			t.Fatal(err)
		}
		r := f.request(t, "GET", "/api/v1/ai-decoy", f.admin, nil)
		var data struct {
			Credentials  scenario.CredentialStatus `json:"credentials"`
			Warnings     []string                  `json:"warnings"`
			Confirmation string                    `json:"deployment_confirmation"`
		}
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &data) != nil {
			t.Fatal("configuration status failed", r.Code)
		}
		if data.Confirmation != "unknown" || data.Credentials.Source != "configuration" || strings.Contains(r.Body.String(), gateway.Credentials[0].TokenSHA256) {
			t.Fatal("configuration was mislabeled or exposed credential hash")
		}
		want := "credentials_expiring_soon"
		if expired {
			want = "placements_without_active_credentials"
			if data.Credentials.Uncovered != 1 || data.Credentials.Active != 0 {
				t.Fatal("expired placement reported active")
			}
		}
		if len(data.Warnings) != 1 || data.Warnings[0] != want {
			t.Fatal("missing operational warning", data.Warnings)
		}
	}
}

func TestAIDecoyHistoricalEvidenceUsesCurrentRedaction(t *testing.T) {
	f, event := aiJournalFixture(t)
	token := "sk-sahara-" + strings.Repeat("b", 64)
	event.EventID = uuid.NewString()
	event.Excerpt = "password = fixture legacy words " + token
	event.UserAgent = "fixture " + token
	event.RequestModel = token
	journal, err := decoyjournal.Open(os.Getenv("TRAP_AIDECOY_DATABASE"), os.Getenv("TRAP_AIDECOY_EVIDENCE_KEY"), 100)
	if err != nil {
		t.Fatal(err)
	}
	if err := journal.Record(t.Context(), event); err != nil {
		journal.Close()
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/ai-decoy"},
		{http.MethodPost, "/api/v1/ai-decoy/events/" + event.EventID + "/evidence"},
	} {
		r := f.request(t, item.method, item.path, f.admin, nil)
		if r.Code != 200 || strings.Contains(r.Body.String(), token) || strings.Contains(r.Body.String(), "legacy words") {
			t.Fatalf("historical AI evidence was not redacted: %d", r.Code)
		}
		if item.method == http.MethodPost {
			var got aidecoy.Event
			if json.Unmarshal(r.Body.Bytes(), &got) != nil || got.EventID != event.EventID ||
				got.PeerIP != event.PeerIP || got.RawRequestSHA256 != event.RawRequestSHA256 ||
				!strings.Contains(got.Excerpt, "[redacted]") || !strings.HasPrefix(got.RequestModel, "sha256:") {
				t.Fatal("historical read lost identity or metadata")
			}
		}
	}
	journal, err = openAIJournal()
	if err != nil {
		t.Fatal(err)
	}
	defer journal.Close()
	retained, err := journal.Get(t.Context(), event.EventID)
	if err != nil || retained.Excerpt != event.Excerpt || retained.UserAgent != event.UserAgent || retained.RequestModel != event.RequestModel {
		t.Fatal("historical journal was modified")
	}
}
