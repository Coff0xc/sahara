package sensor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestMCPBusinessColdChain(t *testing.T) {
	rt := newSensorFixture(t, true, 120).runtime
	const cold = "coldchain-handover"
	rt.swarm.apply(&swarm.Program{Generation: 1, Revision: 1, Services: []string{cold}}, rt.now())
	headers := openTestMCP(t, rt)
	list := func(id string) mcpBusinessView {
		t.Helper()
		args := fmt.Sprintf(`{"resource":%q,"id":%q}`, cold, id)
		w := mcpBusinessRequest(rt, headers, "list", args)
		var env struct {
			Result struct{ StructuredContent mcpBusinessView }
		}
		if json.Unmarshal(w.Body.Bytes(), &env) != nil || env.Result.StructuredContent.Status != 200 {
			t.Fatal("missing business list")
		}
		return env.Result.StructuredContent
	}
	version := list("absent").Version
	var row *bizsim.Record
	change := func(action, extra string, status int) businessReply {
		t.Helper()
		if row != nil {
			extra += fmt.Sprintf(`,"id":%q,"revision":%d`, row.ID, row.Revision)
		}
		args := fmt.Sprintf(`{"resource":%q,"workspace_version":%q,"request_id":"test-%s-%d","action":%q%s}`, cold, version, action, status, action, extra)
		r := mcpBusinessCall(t, rt, headers, "change", args, status)
		if status == 200 {
			if r.Record == nil {
				t.Fatal("missing receipt")
			}
			row = r.Record
		}
		return r
	}
	change("create", `,"quantity":5`, 200)
	change("allocate", `,"fields":{"vehicle":"V1"}`, 200)
	change("depart", "", 200)
	change("handover", "", 200)
	change("sign", `,"quantity":2`, 200)
	page := list(row.ID)
	hint := page.Actions[row.ID]["sign"]
	if page.Total != 1 || hint.Max != 3 || hint.Remaining == nil || *hint.Remaining != 3 || hint.Rule == nil || !hint.Rule.QuantityOptional {
		t.Fatal("wrong remaining quantity for partial signature")
	}
	if change("sign", `,"quantity":4`, 400).Code != "invalid_quantity" {
		t.Fatal("over-signing accepted")
	}
	change("exception", `,"fields":{"reason":"temperature"}`, 200)
	if rule := list(row.ID).Actions[row.ID]["resolve"].Rule; rule == nil || !slices.Equal(rule.Values, []string{"return"}) {
		t.Fatal("invalid temperature recovery options")
	}
	change("resolve", `,"fields":{"decision":"return"}`, 200)
	if row.Fields["signed"] != "2" || row.Fields["returned"] != "3" {
		t.Fatal("incorrect partial return")
	}
	if validMCPChange(bizsim.Command{Resource: "logistics-shipment-batches", Action: "exception", Fields: map[string]string{"reason": "temperature"}}, false) {
		t.Fatal("cold-chain action on standard freight")
	}
}

func TestMCPBusinessCurrentLimits(t *testing.T) {
	for _, tc := range []struct {
		resource, state, action string
		fields                  map[string]string
		min, max, left          int
	}{
		{"rail-unload", "allocated", "handover", map[string]string{"remaining": "9", "batch_limit": "5", "trips": "30"}, 4, 5, 9},
		{"filesystem-allocation", "occupied", "clean", map[string]string{"remaining": "10", "reclaimable": "3"}, 1, 3, 3},
	} {
		row := bizsim.Record{Resource: tc.resource, Quantity: 10, State: tc.state, Fields: tc.fields, NextActions: []string{tc.action}}
		h := mcpCurrentActions(row, mcpProfile(tc.resource))[tc.action]
		if h.Min != tc.min || h.Max != tc.max || h.Remaining == nil || *h.Remaining != tc.left {
			t.Errorf("%s limits %+v", tc.resource, h)
		}
	}
	for id, action := range map[string]string{"gov-service-requests": "handover", "hospitality-service-desk": "depart", "hospitality-room-inventory": "rework"} {
		for _, candidate := range []string{"handover", "depart", "rework"} {
			if validMCPChange(bizsim.Command{Resource: id, Action: candidate}, false) != (candidate == action) {
				t.Errorf("wrong action scope %s/%s", id, candidate)
			}
		}
	}
}

func TestMCPBusinessScopedPage(t *testing.T) {
	const source, target = "retail-stock-movement", "supply-replenishment"
	svc, _ := swarm.Lookup(target)
	p := mcpPublication{generation: 1, revision: 1, resources: []string{source, target}}
	cmd := bizsim.Command{Resource: source, Action: "list"}
	reply := businessReply{
		Result: bizsim.Result{
			Records: []bizsim.Record{
				{Resource: source, ID: "A", State: "intake_review", Quantity: 5, NextActions: []string{"inspect"}},
				{Resource: source, ID: "B", Fields: map[string]string{"source_resource": "hidden", "source_id": "hidden-id"}},
			},
			Progress: []bizsim.LinkedProgress{
				{SourceID: "A", TargetResource: target, Completed: 2},
				{SourceID: "B", TargetResource: target},
				{SourceID: "A", TargetResource: "hidden"},
			},
		},
		Routes: []industryRoute{{LinkedRoute: bizsim.LinkedRoute{From: source, To: target}, Path: svc.Path}},
	}
	q := mcpBusinessQuery{limit: 1}
	page := p.businessView(cmd, q, reply).(mcpBusinessView)
	if page.Total != 2 || page.NextAfter != 1 || len(page.Progress) != 1 || page.Progress[0].Completed != 2 || page.Recipe == nil || page.RecipeVersion == "" || page.Actions["A"]["inspect"].Exact["verified_qty"] != "5" {
		t.Fatal("missing scoped progress or intake check")
	}
	q.after, q.version = page.NextAfter, page.RecipeVersion
	next := p.businessView(cmd, q, reply).(mcpBusinessView)
	data, err := json.Marshal(next)
	if err != nil || next.Recipe != nil || next.NextAfter != 0 || len(next.Records) != 1 || strings.Contains(string(data), "hidden") || reply.Records[1].Fields["source_id"] != "hidden-id" {
		t.Fatal("cached recipe, source isolation or pagination failed")
	}
	if got := p.businessView(cmd, mcpBusinessQuery{limit: 1, source: "hidden-id"}, reply).(mcpBusinessView); got.Total != 0 {
		t.Fatal("hidden upstream could be queried")
	}
	for _, args := range []string{`{"limit":17}`, `{"after":-1}`, `{"id":"A","source_id":"B"}`, `{"visible_targets":[]}`, `{"recipe_version":"bad"}`} {
		var fields map[string]json.RawMessage
		var bad mcpBusinessQuery
		if json.Unmarshal([]byte(args), &fields) != nil || bad.parse(fields, "list") {
			t.Fatalf("accepted %s", args)
		}
	}
}
