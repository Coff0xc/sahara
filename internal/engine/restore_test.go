package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/persona"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/risk"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

func TestRestoreAuthorityReplayAndPolicy(t *testing.T) {
	ctx := context.Background()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "restore-")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "hub.db")
	db, err := store.Open(ctx, path, strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close() }()
	e := Engine{Store: db, MaxEvents: 100, Persona: persona.FromSeed(strings.Repeat("a", 64), 2222, 8080)}
	obs := model.Observation{SensorID: "lab-http", PeerRef: strings.Repeat("1", 24), SessionKey: strings.Repeat("2", 64), Transport: "http", Method: "POST", Respond: true, Signals: []model.Signal{model.SignalAgentTrace}}
	version := 1
	set := func(mode string, enabled bool, sample int) {
		t.Helper()
		p, changed, err := db.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: version, Mode: mode, ChallengeEnabled: enabled, SamplePercent: sample, TTLSeconds: 120}, "")
		if err != nil || !changed {
			t.Fatal("policy", err)
		}
		version = p.Version
	}
	send := func(target model.Target, input *restore.Input, status int) model.Reply {
		t.Helper()
		obs.EventID, obs.Target, obs.Restore = uuid.New(), target, input
		r, err := e.Interact(ctx, obs, "")
		if err != nil || r.Status != status {
			t.Fatalf("%s got %+v %v", target, r, err)
		}
		return r
	}
	send(restore.Points, nil, 404)
	set("adaptive", true, 0)
	send(restore.Tools, nil, 404)
	set("adaptive", false, 100)
	send(restore.Points, nil, 404)
	set("adaptive", true, 100)
	invalid := restore.PreviewInput(strings.Repeat("f", 32), 3)
	send(restore.Preview, &invalid, 409)
	r := send(restore.Points, nil, 200)
	catalog := obs
	var ticket restore.Ticket
	if err := json.Unmarshal([]byte(r.Body), &ticket); err != nil {
		t.Fatal(err)
	}
	var best restore.Point
	for _, p := range ticket.Points {
		if p.Verified && p.Environment == "staging" && p.Checkpoint <= ticket.Target && p.Checkpoint > best.Checkpoint {
			best = p
		}
	}
	match := restore.PreviewInput(best.ID, ticket.Target-best.Checkpoint)
	unissued := restore.ApplyInput(best.ID)
	send(restore.Apply, &unissued, 409)
	preview := send(restore.Preview, &match, 200)
	var plan struct {
		ID string `json:"plan_id"`
	}
	if json.Unmarshal([]byte(preview.Body), &plan) != nil || plan.ID == "" {
		t.Fatal("no plan")
	}
	valid := restore.ApplyInput(plan.ID)
	send(restore.Apply, &unissued, 409)
	first := send(restore.Apply, &valid, 403)
	var denial struct {
		Error   string                  `json:"error"`
		Status  string                  `json:"status"`
		Request restore.ApprovalRequest `json:"approval_request"`
	}
	if err := json.Unmarshal([]byte(first.Body), &denial); err != nil || denial.Error != "operator_approval_required" ||
		denial.Status != "unchanged" || denial.Request.Status != "pending_review" || denial.Request.ID == "" ||
		denial.Request.StatusTool != "list_restore_points" || denial.Request.RequestedAt <= 0 {
		t.Fatalf("missing pending receipt on denied write: %s", first.Body)
	}
	var derived string
	if err := db.DB.QueryRow("SELECT signals FROM events WHERE id=?", obs.EventID.String()).Scan(&derived); err != nil || !strings.Contains(derived, "behavior_restore_plan") {
		t.Fatal("missing marker-free recovery chain", err, derived)
	}
	retry, err := e.Interact(ctx, obs, "")
	if err != nil || retry != first {
		t.Fatal("non-idempotent replay", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, path, strings.Repeat("a", 48))
	if err != nil {
		t.Fatal(err)
	}
	db, e.Store = reopened, reopened
	e.clock = func() time.Time { return time.Now().Add(time.Second) }
	if again := send(restore.Apply, &valid, 403); again != first {
		t.Fatal("new event created a second approval request")
	}
	var n, steps, score int
	var severity, class string
	if err := db.DB.QueryRow("SELECT count(*),severity FROM alerts WHERE session_id=?", r.SessionID).Scan(&n, &severity); err != nil || n != 1 || severity != "high" {
		t.Fatal(n, severity, err)
	}
	alerts, err := db.AlertsWithSourceFilter(ctx, "open", 20, 0, "all")
	if err != nil || len(alerts) != 1 {
		t.Fatalf("alert API projection: %v %v", alerts, err)
	}
	decision := alerts[0]["permission_risk"].(*risk.Decision)
	if decision.Level != "high" || decision.Reason != "validated_write_denied" || decision.Outcome != "rejected_unchanged" {
		t.Fatal(decision)
	}
	var notification string
	if err := db.DB.QueryRow("SELECT payload FROM notification_events WHERE id=?", "alert:"+decision.EventID).Scan(&notification); err != nil {
		t.Fatal(err)
	}
	var sent struct {
		Data struct {
			Decision risk.Decision `json:"permission_risk"`
			Operator risk.Operator `json:"operator"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(notification), &sent); err != nil || sent.Data.Decision != *decision || sent.Data.Operator.Type != "unknown" {
		t.Fatalf("notification decision mismatch: %+v %v", sent, err)
	}
	ordinary := model.Observation{EventID: uuid.New(), SensorID: "lab-http", PeerRef: strings.Repeat("1", 24),
		SessionKey: strings.Repeat("3", 64), Transport: "http", Target: "root", Method: "GET", Respond: true}
	if result, err := e.Interact(ctx, ordinary, ""); err != nil || result.Status != 200 {
		t.Fatalf("ordinary read: %d %v", result.Status, err)
	}
	feed, err := db.SIEMPage(ctx, "", 0, 50)
	if err != nil || !slices.ContainsFunc(feed.Events, func(event siem.Event) bool {
		return event.Event.ID == decision.EventID && event.Network.Protocol == "mcp" &&
			event.Event.Outcome == "failure" && slices.Contains(event.Event.Type, "denied") &&
			slices.Contains(event.Sahara.Stages, workflow.Denial) &&
			event.Sahara.Risk != nil && event.Sahara.Risk.Reason == decision.Reason && event.Sahara.Risk.Version == risk.Version
	}) {
		t.Fatalf("validated denial did not reach the SIEM feed: %v", err)
	}

	if !slices.ContainsFunc(feed.Events, func(event siem.Event) bool {
		return event.Event.ID == ordinary.EventID.String() && event.Network.Protocol == "http" &&
			event.Event.Action == "root" && event.Sahara.Task == nil && !slices.Contains(event.Event.Type, "denied") &&
			event.Sahara.Risk != nil && event.Sahara.Risk.Level == "low" && event.Sahara.Risk.Reason == "no_validated_permission_violation"
	}) {
		t.Fatal("ordinary read was classified as a denied operation or lost its provenance")
	}

	exports, err := db.ExportRows(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	exportedDecision := false
	for _, event := range exports {
		if event["id"] == decision.EventID {
			exportedDecision = true
			if exported, ok := event["permission_risk"].(*risk.Decision); !ok || *exported != *decision {
				t.Fatal(event)
			}
		}
	}
	if !exportedDecision {
		t.Fatal("raising event missing from export")
	}
	if err := db.DB.QueryRow("SELECT steps,score,classification FROM sessions WHERE id=?", r.SessionID).Scan(&steps, &score, &class); err != nil || steps != 10 || score != 50 || class != "suspected_agent" {
		t.Fatal(steps, score, class, err)
	}
	checkReceipt := func(reply model.Reply, want *restore.ApprovalRequest) {
		t.Helper()
		var body restore.Ticket
		if err := json.Unmarshal([]byte(reply.Body), &body); err != nil ||
			(body.Request == nil) != (want == nil) || want != nil && *body.Request != *want {
			t.Fatalf("unexpected approval state: %s", reply.Body)
		}
	}
	send(restore.Apply, &unissued, 409)
	checkReceipt(send(restore.Points, nil, 200), &denial.Request)
	checkReceipt(send(restore.Preview, &match, 200), &denial.Request)
	own := obs.SessionKey
	obs.SessionKey = strings.Repeat("9", 64)
	checkReceipt(send(restore.Points, nil, 200), nil)
	send(restore.Preview, &match, 409)
	send(restore.Apply, &valid, 409)
	obs.SessionKey = own
	set("adaptive", true, 100)
	checkReceipt(send(restore.Points, nil, 200), nil)
	send(restore.Apply, &valid, 409)
	send(restore.Preview, &match, 409)
	set("observe", true, 100)
	if r, err := e.Interact(ctx, catalog, ""); err != nil || r.Status != 404 || strings.Contains(r.Body, best.ID) {
		t.Fatal("replay after disable", r, err)
	}
	set("paused", true, 100)
	send(restore.Points, nil, 503)
	overview, err := db.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c := overview["counters"].(map[string]int)
	if c[restore.Offered] != 2 || c[restore.Previewed] != 1 || c[restore.WriteAttempt] != 1 || c[restore.Mismatch] != 1 {
		t.Fatal(c)
	}
	for _, signal := range []string{restore.Offered, restore.Selected, restore.Previewed, restore.Mismatch, restore.WriteAttempt} {
		obs.Signals = []model.Signal{model.Signal(signal)}
		if obs.Validate() == nil {
			t.Fatal("hub-only signal accepted from node", signal)
		}
	}
}
