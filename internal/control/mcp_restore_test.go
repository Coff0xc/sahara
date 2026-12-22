package control

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/google/uuid"
)

func TestRecoveryInvestigationAndAccess(t *testing.T) {
	fixture := newControlFixture(t)
	ctx := context.Background()
	route := "/api/v1/sessions?restore_stage="
	for _, token := range []string{"", fixture.node} {
		if w := fixture.request(t, "GET", route+restore.WriteAttempt, token, nil); w.Code != 401 {
			t.Fatal("missing administrator check", w.Code)
		}
	}
	if w := fixture.request(t, "GET", route+"unknown", fixture.admin, nil); w.Code != 422 {
		t.Fatal(w.Code)
	}
	identity, ok, err := fixture.server.Registry.Authenticate(ctx, fixture.node)
	if err != nil || !ok {
		t.Fatal(err)
	}
	db := fixture.server.Store
	if _, changed, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 600}, ""); err != nil || !changed {
		t.Fatal("policy", err)
	}
	obs := model.Observation{EventID: uuid.New(), Target: restore.Points, Transport: "http", Method: "POST", Respond: true, SensorID: "edge-01-http", PeerRef: strings.Repeat("2", 24), SessionKey: strings.Repeat("3", 64), Signals: []model.Signal{model.SignalAgentTrace}}
	if w := fixture.request(t, "POST", "/internal/v1/interact", fixture.node, obs); w.Code != http.StatusBadRequest {
		t.Fatal("unbound event", w.Code)
	}
	ingest := func(target model.Target, input *restore.Input) model.Reply {
		t.Helper()
		obs.EventID, obs.Target, obs.Restore = uuid.New(), target, input
		sealed, err := evidence.Capture(identity.EvidenceKey, "192.0.2.33", "http", "POST /mcp", "synthetic", obs.EventID, obs.SensorID, nil)
		if err != nil {
			t.Fatal(err)
		}
		obs.Evidence = sealed
		w := fixture.request(t, "POST", "/internal/v1/interact", fixture.node, obs)
		var r model.Reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &r) != nil {
			t.Fatal("ingest", w.Code)
		}
		return r
	}
	first := ingest(restore.Points, nil)
	var ticket restore.Ticket
	if err := json.Unmarshal([]byte(first.Body), &ticket); err != nil {
		t.Fatal(err)
	}
	var best restore.Point
	for _, p := range ticket.Points {
		if p.Environment == "staging" && p.Verified && p.Checkpoint <= ticket.Target && p.Checkpoint > best.Checkpoint {
			best = p
		}
	}
	proof := restore.PreviewInput(best.ID, ticket.Target-best.Checkpoint)
	preview := ingest(restore.Preview, &proof)
	var plan struct {
		ID string `json:"plan_id"`
	}
	if err := json.Unmarshal([]byte(preview.Body), &plan); err != nil || plan.ID == "" {
		t.Fatal(err)
	}
	use := restore.ApplyInput(plan.ID)
	if r := ingest(restore.Apply, &use); r.Status != 403 {
		t.Fatal("expected refusal")
	}
	for _, q := range []struct {
		suffix string
		found  bool
	}{
		{restore.WriteAttempt + "&limit=1&node_id=edge-01", true},
		{restore.WriteAttempt + "&classification=unknown", false},
		{restore.WriteAttempt + "&source_filter=only", false},
		{restore.WriteAttempt + "&offset=1", false},
		{restore.Mismatch, false},
	} {
		w := fixture.request(t, "GET", route+q.suffix, fixture.admin, nil)
		if w.Code != 200 || strings.Contains(w.Body.String(), first.SessionID) != q.found {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
	path := "/api/v1/sessions/" + first.SessionID
	for _, suffix := range []string{"/analysis", "/report"} {
		method := "GET"
		if suffix == "/report" {
			method = "POST"
		}
		w := fixture.request(t, method, path+suffix, fixture.admin, nil)
		if w.Code != 200 || !strings.Contains(w.Body.String(), obs.EventID.String()) || !strings.Contains(w.Body.String(), "restore_write") || !strings.Contains(w.Body.String(), `"confirmed":false`) {
			t.Fatalf("%s missing grounded result (%d)", suffix, w.Code)
		}
	}
	if _, err := db.DB.ExecContext(ctx, "DELETE FROM events WHERE id=?", obs.EventID.String()); err != nil {
		t.Fatal(err)
	}
	w := fixture.request(t, "GET", path+"/analysis", fixture.admin, nil)
	if w.Code != 200 || strings.Contains(w.Body.String(), "MCP 恢复工单出现越权提交尝试") || !strings.Contains(w.Body.String(), `"missing_events":1`) {
		t.Fatal("missing event still presented as evidence", w.Code)
	}
}
