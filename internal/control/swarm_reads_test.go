package control

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privacy"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
	"github.com/google/uuid"
)

func TestSwarmReadHistoryOwnershipAndAtomicity(t *testing.T) {
	f := newControlFixtureWithConfig(t, func(cfg *config.Config) { cfg.AllowLegacy = true })
	v := registeredRuntime(t, f, "http")
	ctx := t.Context()
	const path = "/internal/v1/swarm/read-results"
	const history = "/api/v1/swarm?view=read-history&node=edge-01"
	card := swarmCard{Node: "edge-01", Generation: 1, Services: []string{"crm", "erp"}}
	if err := f.server.commitSwarm(ctx, swarmChange{Cards: []swarmCard{card}}); err != nil {
		t.Fatal(err)
	}
	page := func(query string) store.SwarmReadPage {
		t.Helper()
		res := f.request(t, "GET", history+query, f.admin, nil)
		var got store.SwarmReadPage
		if res.Code != 200 || res.Header().Get("Cache-Control") != "no-store" ||
			json.Unmarshal(res.Body.Bytes(), &got) != nil || got.Items == nil || got.Node != card.Node ||
			strings.Contains(res.Body.String(), "192.0.2.5") || strings.Contains(res.Body.String(), "sealed") {
			t.Fatal(res.Code, res.Body)
		}
		return got
	}
	if got := page(""); got.Total != 0 || len(got.Items) != 0 {
		t.Fatal(got)
	}
	for _, q := range []string{"&limit=101", "&before=-1", "&node=edge-02", "&site=foreign"} {
		if got := f.request(t, "GET", history+q, f.admin, nil); got.Code != 422 {
			t.Fatal(q, got.Code)
		}
	}
	if got := f.request(t, "GET", history, f.node, nil); got.Code == 200 {
		t.Fatal("node token accessed management history")
	}
	observe := func(method, service string) swarm.ReadOutcome {
		t.Helper()
		const peer = "192.0.2.5"
		session := privacy.HTTPGroup(v.Config.PrivacyKey, peer, "", time.Now())
		obs := v.Observation(peer, session, "http", "status", nil, model.Method(method), "")
		obs.Respond = false
		item, _ := swarm.Lookup(service)
		summary := method + " " + item.Path + " · " + item.ID
		if err := v.Record(ctx, peer, obs, summary, swarm.ReadEvidenceInput(summary, 1, 1), nil); err != nil {
			t.Fatal(err)
		}
		return swarm.ReadOutcome{EventID: obs.EventID.String(), Service: service, Method: method, Revision: 1,
			State: "write_succeeded", Reason: "receipt_unknown"}
	}
	first := observe("GET", "crm")
	second := observe("HEAD", "erp")
	second.State, second.Reason = "result_unknown", "interrupted"
	batch := swarm.ReadBatch{SensorID: "edge-01-http", Generation: 1}
	post := func(token string, code int, match string, outcomes ...swarm.ReadOutcome) {
		t.Helper()
		batch.Outcomes = outcomes
		res := f.request(t, "POST", path, token, batch)
		if res.Code != code || !strings.Contains(res.Body.String(), match) {
			t.Fatalf("expected %d %q, got %d %s", code, match, res.Code, res.Body)
		}
	}
	post(f.config.SensorToken, 403, "registered_node_required", first)
	other, err := f.server.Registry.Create(ctx, nodes.CreateInput{ID: "edge-02", Label: "B", ControlURL: "https://hub.example"})
	if err != nil {
		t.Fatal(err)
	}
	otherToken := deploymentValueFrom(t, other["deployment_env"].(string), "TRAP_SENSOR_TOKEN")
	post(otherToken, 403, "node_identity_mismatch", first)
	batch.SensorID = "edge-02-http"
	post(otherToken, 403, "node_identity_mismatch", first)
	batch.SensorID = "edge-01-http"
	changed := first
	changed.EventID = uuid.NewString()
	post(f.node, 409, "swarm_observation_missing", first, changed)
	if got := page(""); got.Total != 0 {
		t.Fatal("partial batch committed", got)
	}
	changed = first
	changed.Service = "erp"
	post(f.node, 422, "invalid_swarm_reads", changed)
	changed = first
	changed.Method = "HEAD"
	post(f.node, 422, "invalid_swarm_reads", changed)
	changed = first
	changed.Reason = "confirmed"
	post(f.node, 422, "invalid_swarm_reads", changed)
	post(f.node, 422, "invalid_swarm_reads", first, first)
	post(f.node, 422, "invalid_swarm_reads", observe("GET", "wms"))
	if err := f.server.commitSwarm(ctx, swarmChange{Expected: 1, Cards: []swarmCard{card}}); err != nil {
		t.Fatal(err)
	}
	changed = first
	changed.Revision = 2
	post(f.node, 422, "invalid_swarm_reads", changed)
	post(f.node, 200, `"added":1`, first)
	changed = first
	changed.State, changed.Reason = "write_failed", "short_write"
	post(f.node, 409, "swarm_result_conflict", second, changed)
	if got := page(""); got.Total != 1 || got.Items[0].ReadOutcome != first {
		t.Fatal("conflict changed stored result", got)
	}
	post(f.node, 200, `"added":1`, first, second)
	post(f.node, 200, `"added":0`, first, second)
	if got := page("&limit=1"); got.Total != 2 || got.NextBefore != 2 || len(got.Items) != 1 || got.Items[0].ReadOutcome != second {
		t.Fatal(got)
	}
	if got := page("&limit=1&before=2"); got.NextBefore != 0 || len(got.Items) != 1 || got.Items[0].ReadOutcome != first {
		t.Fatal(got)
	}
	deferred := observe("GET", "crm")
	for revision := 2; revision <= 30; revision++ {
		if err := f.server.commitSwarm(ctx, swarmChange{Expected: revision, Cards: []swarmCard{card}}); err != nil {
			t.Fatal(err)
		}
	}
	post(f.node, 200, `"added":0`, first)
	post(f.node, 422, "invalid_swarm_reads", deferred)
	home, _ := enterprise.ParseBinding("tenant-a/asia/site-a/local")
	change := enterprise.DirectoryChange{Plan: 31, Operation: "bind", Approval: "synthetic", Assignments: []enterprise.Assignment{{Node: card.Node, Generation: 1, Zone: "office"}}}
	view, err := f.server.Store.Inventory(ctx, home, &change, false)
	if err != nil {
		t.Fatal(err)
	}
	change.Digest = view.Digest
	if _, err = f.server.Store.Inventory(ctx, home, &change, true); err != nil {
		t.Fatal(err)
	}
	f.server.Config.EnterpriseSite = "other/asia/site-a/local"
	post(f.node, 403, "swarm_read_scope_denied", first)
	if res := f.request(t, "GET", history, f.admin, nil); res.Code != 403 || strings.Contains(res.Body.String(), first.EventID) {
		t.Fatal("foreign site history", res.Code, res.Body)
	}
	f.server.Config.EnterpriseSite = home.Key()
	post(f.node, 200, `"added":0`, first)
	rotated, err := f.server.Registry.Credential(ctx, card.Node, 1, true)
	if err != nil {
		t.Fatal(err)
	}
	post(f.node, 401, "unauthorized", first)
	newToken := rotated["sensor_token"].(string)
	post(newToken, 409, "swarm_generation_mismatch", first)
	batch.Generation++
	post(newToken, 422, "invalid_swarm_reads", first)
	if got := page(""); len(got.Items) != 2 || got.Items[0].Generation != 1 || got.Items[0].SensorID != "edge-01-http" {
		t.Fatal("prior generation history changed", got)
	}
}
