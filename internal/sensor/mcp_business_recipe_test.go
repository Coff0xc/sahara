package sensor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestMCPBusinessAliasRoute(t *testing.T) {
	rt := newSensorFixture(t, true, 60).runtime
	headers := openTestMCP(t, rt)
	const (
		room  = "hospitality-room-inventory"
		alias = "hospitality-housekeeping"
		linen = "hospitality-linen-inventory"
	)
	publish := func(revision int, services ...string) {
		rt.swarm.apply(&swarm.Program{Generation: 1, Revision: revision, Services: services}, rt.now())
	}
	check := func(resource, want string) {
		t.Helper()
		w := mcpBusinessRequest(rt, headers, "list", fmt.Sprintf(`{"resource":%q}`, resource))
		var envelope struct {
			Result struct {
				StructuredContent struct {
					Status int
					Routes []mcpBusinessRoute
				}
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil || envelope.Result.StructuredContent.Status != 200 {
			t.Fatal("missing business list")
		}
		routes := envelope.Result.StructuredContent.Routes
		if want == "" {
			if len(routes) != 0 {
				t.Fatal("withdrawn endpoint still advertised")
			}
			return
		}
		svc, _ := swarm.Lookup(want)
		if len(routes) != 1 || routes[0].From != room || routes[0].To != linen || routes[0].Resource != want || routes[0].Path != svc.Path {
			t.Fatalf("expected published resource %s and canonical edge, got %+v", want, routes)
		}
	}
	publish(1, linen, "hospitality-occupancy-trends", alias)
	check(linen, alias)
	check(alias, linen)
	if w := mcpBusinessRequest(rt, headers, "list", fmt.Sprintf(`{"resource":%q}`, room)); !strings.Contains(w.Body.String(), "-32602") {
		t.Fatal("alias publication granted access to the canonical ID")
	}
	publish(2, alias, linen, room)
	check(linen, room)
	publish(3, linen)
	check(linen, "")
}

func TestMCPBusinessRecipeWorkspace(t *testing.T) {
	rt := newSensorFixture(t, true, 120).runtime
	var err error
	rt.simFlow, err = openSimFlow(simulationConfig(t))
	if err != nil {
		t.Fatal(err)
	}
	const resource = "retail-stock-movement"
	const read = `{"resource":"retail-stock-movement"}`
	svc, _ := swarm.Lookup(resource)
	rt.swarm.apply(&swarm.Program{Generation: 3, Revision: 2, Services: []string{resource, "supply-replenishment", "factory-production-output", "finance", "wms"}, RequirePurchase: true}, rt.now())
	headers := openTestMCP(t, rt)
	summary := mcpBusinessRequest(rt, headers, "catalog", "{}").Body.String()
	if !strings.Contains(summary, resource) || !strings.Contains(summary, "factory-production-output") ||
		strings.Contains(summary, "steps") || strings.Contains(summary, "finance") || strings.Contains(summary, "wms") {
		t.Fatal("catalog expanded recipes or included a bound purchase service")
	}
	reject := func(tool, args string) {
		t.Helper()
		w := mcpBusinessRequest(rt, headers, tool, args)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "-32602") {
			t.Fatalf("accepted invalid %s", tool)
		}
	}
	reject("catalog", `{"resource":"finance"}`)
	reject("catalog", `{"resource":"retail-pickup-orders"}`)
	reject("catalog", `{"resource":"retail-stock-movement","action":"create"}`)
	var envelope struct {
		Result struct {
			StructuredContent struct{ Recipe bizsim.Recipe }
		}
	}
	details := mcpBusinessRequest(rt, headers, "catalog", read)
	if json.Unmarshal(details.Body.Bytes(), &envelope) != nil || strings.Contains(details.Body.String(), "factory-production-output") {
		t.Fatal("invalid scoped discovery")
	}
	recipe := envelope.Result.StructuredContent.Recipe
	if recipe.Resource != resource || recipe.States["held"] == "" || recipe.Unit == "" || !slices.ContainsFunc(recipe.Steps, func(step bizsim.Step) bool {
		return step.Action == "ship" && step.Partial && step.Min == 1 && step.Max == 60
	}) {
		t.Fatal("missing stock movement constraints")
	}

	web := fulfillmentHTTP(t, rt, "", svc.Path+"?action=list", "", 200)
	var start businessReply
	if json.Unmarshal(web.Body.Bytes(), &start) != nil || start.Recipe == nil || start.Recipe.Resource != resource || len(web.Result().Cookies()) != 1 {
		t.Fatal("missing HTTP recipe or workspace")
	}
	c := web.Result().Cookies()[0]
	cookie := c.Name + "=" + c.Value
	ws := businessHTTP(t, rt, cookie, svc.Path, fmt.Sprintf(`{"action":"workspace_create","workspace_version":%q}`, start.Version), 200)
	open := fmt.Sprintf(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"fulfillment_workspace_open","arguments":{},"_meta":{%q:%q}}}`, mcpResumeCode, ws.Resume)
	attached := performRequest(rt, "POST", "/mcp", []byte(open), mcpTestPeer, headers)
	if attached.Code != 200 || !strings.Contains(attached.Body.String(), "workspace_opened") {
		t.Fatal("MCP attachment failed")
	}
	view := mcpBusinessCall(t, rt, headers, "list", read, 200)
	if !view.Shared || view.Health == nil || view.Health.Backend != "sqlite" || view.Recipe == nil || view.Recipe.Resource != resource || len(view.Records) == 0 {
		t.Fatal("missing recipe or arrivals")
	}
	change := func(args string) string {
		return fmt.Sprintf(`{"resource":%q,"workspace_version":%q,%s}`, resource, view.Version, args)
	}
	create := change(`"action":"create","request_id":"order","quantity":5,"fields":{"sku":"B-14","zone":"周转区"}`)
	reject("change", strings.Replace(create, "B-14", "other", 1))
	reject("change", strings.Replace(create, `,"zone":"周转区"`, "", 1))
	reject("change", strings.Replace(create, `"sku"`, `"name"`, 1))
	reject("change", strings.Replace(create, `"quantity":5`, `"quantity":61`, 1))
	reject("change", strings.Replace(create, `"action":"create"`, `"action":"workspace_leave"`, 1))
	created := mcpBusinessCall(t, rt, headers, "change", create, 200)
	if created.Record == nil || created.Record.State != "requested" || !slices.Contains(created.Record.NextActions, "allocate") {
		t.Fatal("missing allocation")
	}
	id := created.Record.ID
	allocate := fmt.Sprintf(`{"action":"allocate","id":%q,"revision":1,"request_id":"hold","workspace_version":%q}`, id, ws.Version)
	held := businessHTTP(t, rt, cookie, svc.Path, allocate, 200)
	if held.Record == nil || held.Record.State != "held" || held.Record.Revision != 2 {
		t.Fatal("HTTP did not see MCP creation")
	}
	ship := func(q, revision int, request string) string {
		return change(fmt.Sprintf(`"action":"ship","quantity":%d,"id":%q,"revision":%d,"request_id":%q`, q, id, revision, request))
	}
	first := ship(2, 2, "first")
	partial := mcpBusinessCall(t, rt, headers, "change", first, 200)
	if partial.Record == nil || partial.Record.Fields["remaining"] != "3" || partial.Record.State != "held" {
		t.Fatal("incorrect partial delivery")
	}
	if mcpBusinessCall(t, rt, headers, "change", ship(4, 3, "excess"), 400).Code != "invalid_quantity" {
		t.Fatal("accepted excess units")
	}
	last := mcpBusinessCall(t, rt, headers, "change", ship(3, 3, "last"), 200)
	if last.Record == nil || last.Record.State != "shipped" || last.Record.Fields["remaining"] != "0" || !mcpBusinessCall(t, rt, headers, "change", first, 200).Replayed {
		t.Fatal("completion or earlier receipt replay failed")
	}
	history := businessHTTP(t, rt, cookie, svc.Path+"?action=history", "", 200).History
	if len(history) != 4 || history[3].Record.State != "shipped" {
		t.Fatal("incorrect HTTP history")
	}
	if len(view.Routes) != 1 || view.Routes[0].To != "supply-replenishment" || view.Routes[0].State != "received" {
		t.Fatal("missing published handoff")
	}
	sign := fmt.Sprintf(`{"action":"sign","id":%q,"revision":4,"request_id":"accept","workspace_version":%q}`, id, ws.Version)
	businessHTTP(t, rt, cookie, svc.Path, sign, 200)
	next := mcpBusinessCall(t, rt, headers, "list", `{"resource":"supply-replenishment"}`, 200)
	if len(next.Routes) != 1 || next.Routes[0].From != resource || !slices.ContainsFunc(next.Records, func(r bizsim.Record) bool {
		return r.Fields["source_id"] == id && r.Quantity == 5 && r.Fields["sku"] == "B-14" && r.Fields["zone"] == "周转区"
	}) {
		t.Fatal("missing linked stock facts or unpublished onward route")
	}
	batch := rt.businessCommitBatch()
	if batch == nil || !batch.Valid() || batch.Generation != 3 || len(batch.Events) != 5 {
		t.Fatal("confirmation count differed from committed writes")
	}
}

// Every declared step must be representable without expanding every recipe
// in tools/list. Dynamic transitions and capacities are checked at commit.
func TestMCPBusinessRecipeArguments(t *testing.T) {
	rt := newSensorFixture(t, true, 60).runtime
	ids := bizsim.Resources()
	revision := 0
	for batch := range slices.Chunk(ids, swarm.MaxServices) {
		revision++
		rt.swarm.apply(&swarm.Program{Generation: 1, Revision: revision, Services: batch}, rt.now())
		tools := rt.mcpBusinessTools()
		data, err := json.Marshal(tools)
		if err != nil || len(tools) != 4 || len(data) > 10<<10 || !slices.Equal(rt.mcpPublication().resources, batch) {
			t.Fatal("invalid or oversized tools/list schema", revision, len(data))
		}
	}
	for _, id := range ids {
		recipe, ok := bizsim.Profile(id)
		if !ok {
			if len(mcpBusinessRules[legacyMCPGroup(id)]) == 0 {
				t.Fatalf("missing legacy workflow for %s", id)
			}
			continue
		}
		for _, step := range recipe.Steps {
			cmd := bizsim.Command{Resource: id, Action: step.Action, Quantity: step.Max, Fields: map[string]string{}}
			for _, f := range step.Fields {
				v := strconv.Itoa(f.Min)
				if len(f.Options) > 0 {
					v = f.Options[0]
				}
				cmd.Fields[f.Key] = v
			}
			hasQuantity := step.Max > 0
			if !validMCPChange(cmd, hasQuantity) || validMCPChange(cmd, !hasQuantity) {
				t.Fatalf("valid %s/%s shape rejected", id, step.Action)
			}
			cmd.Fields["unexpected_argument"] = "x"
			if validMCPChange(cmd, step.Max > 0) {
				t.Fatalf("extra %s/%s field accepted", id, step.Action)
			}
		}
	}
}
