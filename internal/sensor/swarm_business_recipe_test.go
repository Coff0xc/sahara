package sensor

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestBusinessRecipeHTTP(t *testing.T) {
	fixture := newSensorFixture(t, false, 120)
	v := fixture.runtime
	var err error
	v.simFlow, err = openSimFlow(simulationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	item, _ := swarm.Lookup("hospitality-linen-inventory")
	p := &swarm.Program{Generation: 1, Revision: 2, Services: []string{item.ID, "hospitality-room-inventory", "finance"}}
	v.swarm.apply(p, v.now())
	w := fulfillmentHTTP(t, v, "", item.Path+"?action=list", "", 200)
	var list businessReply
	if json.Unmarshal(w.Body.Bytes(), &list) != nil || list.Recipe == nil || list.Recipe.Resource != item.ID ||
		list.Recipe.SceneGroup != "hospitality" || list.Health == nil || list.Health.Backend != "sqlite" || list.Health.State != "ready" ||
		len(w.Result().Cookies()) != 1 {
		t.Fatal("recipe, coarse ledger health or session missing")
	}
	cookie := w.Result().Cookies()[0].String()
	if len(list.Routes) != 1 || list.Routes[0].Path != "/hospitality/v1/room-inventory" {
		t.Fatal("missing published upstream route")
	}
	post := func(args string, status int) businessReply {
		t.Helper()
		return businessHTTP(t, v, cookie, item.Path, fmt.Sprintf(`{"workspace_version":%q,%s}`, list.Version, args), status)
	}
	post(`"action":"create","request_id":"wrong","quantity":25`, 400)
	post(`"action":"create","request_id":"wrong","quantity":2,"resource":"hospitality-room-inventory"`, 400)
	post(`"action":"depart","request_id":"wrong","revision":1,"id":"BIZ-0001"`, 400)
	if missing := post(`"action":"cancel","request_id":"absent","revision":1,"id":"BIZ-0001"`, 404); missing.Code != "record_not_found" {
		t.Fatal("missing record must not be treated as an invalid action")
	}
	if v.businessCommitBatch() != nil {
		t.Fatal("rejection confirmed")
	}
	const create = `"action":"create","request_id":"private-marker","quantity":3`
	first := post(create, 200)
	if first.Record == nil || first.Record.State != "returned" || !post(create, 200).Replayed {
		t.Fatal("creation and replay")
	}
	action := func(name, request string, revision int, extra string, status int) businessReply {
		t.Helper()
		return post(fmt.Sprintf(`"action":%q,"request_id":%q,"id":%q,"revision":%d%s`, name, request, first.Record.ID, revision, extra), status)
	}
	action("inspect", "bad", 1, `,"fields":{"wash":"private-marker"}`, 400)
	action("inspect", "grade", 1, `,"fields":{"wash":"常规"}`, 200)
	action("clean", "stale", 1, "", 409)
	action("clean", "clean", 2, "", 200)
	part := action("stock", "partial", 3, `,"quantity":2`, 200)
	if part.Record == nil || part.Record.Fields["remaining"] != "1" {
		t.Fatal("partial receipt lost")
	}
	action("stock", "too-many", 4, `,"quantity":2`, 400)
	final := action("stock", "last", 4, `,"quantity":1`, 200)
	if final.Record == nil || final.Record.State != "stored" || final.Record.Revision != 5 {
		t.Fatal("stock not settled")
	}
	history := businessHTTP(t, v, cookie, item.Path+"?action=history", "", 200)
	if len(history.History) != 5 || history.Recipe != nil {
		t.Fatal("bad journal")
	}
	batch := v.businessCommitBatch()
	if batch == nil || !batch.Valid() || len(batch.Events) != 5 {
		t.Fatal("uncommitted or replayed change counted")
	}
	for _, event := range batch.Events {
		var response string
		var saved struct {
			Flow *model.SimFlow `json:"simflow"`
		}
		if fixture.database.DB.QueryRow("SELECT response FROM events WHERE id=? AND target='simflow' AND method='POST'", event).Scan(&response) != nil ||
			json.Unmarshal([]byte(response), &saved) != nil || saved.Flow == nil || saved.Flow.Group != "hospitality" || saved.Flow.Replayed ||
			strings.Contains(response, "private-marker") || strings.Contains(response, "常规") || strings.Contains(response, first.Record.ID) {
			t.Fatal("commit missing eligible minimal evidence")
		}
	}

	// Even a non-mandatory live review binding owns the purchase route.
	v.scenarioBundle = &scenario.Bundle{Spec: scenario.Spec{Workflow: &job.Definition{Enterprise: &job.Enterprise{Input: job.EnterpriseInput{Purchase: &job.PurchaseFlow{}}}}}}
	purchase, _ := swarm.Lookup("finance")
	fulfillmentHTTP(t, v, cookie, purchase.Path, `{"action":"workspace_create"}`, 405)

	// A replacement release can publish just an alias. Keep the link
	// usable without granting access to the unpublished primary path.
	p.Revision++
	p.Services = []string{item.ID, "hospitality-housekeeping"}
	v.swarm.apply(p, v.now())
	updated := businessHTTP(t, v, "", item.Path+"?action=list", "", 200)
	if len(updated.Routes) != 1 || updated.Routes[0].Path != "/hospitality/v1/housekeeping" {
		t.Fatal("published alias did not replace the withdrawn primary path")
	}
	fulfillmentHTTP(t, v, cookie, "/hospitality/v1/room-inventory", create+"}", 404)
}

func TestBusinessRecipeEvidenceGroups(t *testing.T) {
	for _, id := range bizsim.Resources() {
		p, ok := bizsim.Profile(id)
		if !ok {
			continue
		}
		for _, step := range p.Steps {
			result := bizsim.Result{Resource: id, Status: 200, Code: "ok"}
			projection := model.NewBusinessResult(step.Action, result)
			if projection.Group != p.SceneGroup || projection.Action != step.Action || projection.Summary() == "simflow invalid" {
				t.Fatalf("missing action or wrong group for %s/%s", id, step.Action)
			}
		}
	}
}
