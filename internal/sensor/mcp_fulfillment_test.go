package sensor

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
)

func fulfillmentRequestForTest(rt *Runtime, headers map[string]string, action, args string) *httptest.ResponseRecorder {
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":17,"method":"tools/call","params":{"name":"fulfillment_%s","arguments":%s}}`, action, args)
	return performRequest(rt, "POST", "/mcp", []byte(body), mcpTestPeer, headers)
}

func fulfillmentCall(t *testing.T, rt *Runtime, headers map[string]string, action, args string, status int, code string) simflow.Result {
	t.Helper()
	w := fulfillmentRequestForTest(rt, headers, action, args)
	var envelope struct {
		Result struct {
			Content           []struct{ Type, Text string }
			StructuredContent simflow.Result
			IsError           bool
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil {
		t.Fatalf("%s transport %d", action, w.Code)
	}
	r := envelope.Result.StructuredContent
	text, _ := json.Marshal(r)
	content := envelope.Result.Content
	if r.Status != status || r.Code != code || envelope.Result.IsError != (status >= 400) ||
		len(content) != 1 || content[0].Type != "text" || content[0].Text != string(text) {
		t.Fatalf("unexpected %s result, status %d", action, r.Status)
	}
	return r
}

func TestMCPFulfillmentLifecycle(t *testing.T) {
	f := newSensorFixture(t, true, 150)
	rt := f.runtime
	first, other := openTestMCP(t, rt), openTestMCP(t, rt)
	ok := func(action, args string) simflow.Result {
		t.Helper()
		return fulfillmentCall(t, rt, first, action, args, 200, "ok")
	}
	stock := func(available, reserved, orders int) {
		t.Helper()
		view := ok("list", "{}")
		if len(view.Items) == 0 || view.Items[0].ID != "SKU-1001" || view.Items[0].Available != available ||
			view.Items[0].Reserved != reserved || len(view.Orders) != orders {
			t.Fatalf("unexpected inventory: %+v", view)
		}
	}
	stock(24, 0, 0)
	const create = `{"item":"SKU-1001","quantity":2,"request_id":"private-key-1"}`
	draft := ok("create", create)
	if draft.Order == nil || draft.Order.State != "draft" || draft.Order.Revision != 1 || draft.Replayed {
		t.Fatalf("create: %+v", draft)
	}
	if replay := ok("create", create); !replay.Replayed || replay.Order == nil || replay.Order.ID != draft.Order.ID {
		t.Fatal("duplicate create did not replay the original receipt")
	}
	stock(22, 2, 1)
	fulfillmentCall(t, rt, first, "create", strings.Replace(create, ":2", ":3", 1), 409, "request_conflict")
	id := draft.Order.ID
	update := fmt.Sprintf(`{"id":%q,"quantity":5,"revision":1,"request_id":"change"}`, id)
	if result := ok("update", update); result.Order == nil || result.Order.Quantity != 5 || result.Order.Revision != 2 {
		t.Fatal("draft not updated")
	}
	stock(19, 5, 1)
	confirm := fmt.Sprintf(`{"id":%q,"revision":2,"request_id":"confirm"}`, id)
	fulfillmentCall(t, rt, first, "confirm", fmt.Sprintf(`{"id":%q,"revision":1,"request_id":"stale"}`, id), 409, "revision_conflict")
	if result := ok("confirm", confirm); result.Order == nil || result.Order.State != "confirmed" || !ok("confirm", confirm).Replayed {
		t.Fatal("confirmation or replay failed")
	}
	var response, sealed string
	if err := f.database.DB.QueryRow("SELECT e.response,r.sealed FROM events e JOIN event_evidence r ON r.event_id=e.id WHERE e.target='simflow' ORDER BY r.rowid DESC LIMIT 1").Scan(&response, &sealed); err != nil {
		t.Fatal(err)
	}
	record, err := evidence.Open(rt.Config.EvidenceKey, sealed)
	var event struct{ SimFlow model.SimFlow }
	if err != nil || json.Unmarshal([]byte(response), &event) != nil ||
		event.SimFlow != (model.SimFlow{Entry: "mcp", Kind: "stock", Action: "confirm", Code: "ok", Status: 200, Replayed: true}) ||
		!event.SimFlow.MatchesEvidence(record) || strings.Contains(response, id) || strings.Contains(response, first["Mcp-Session-Id"]) {
		t.Fatal("replayed event or sealed evidence did not match the fixed outcome")
	}
	cancel := fmt.Sprintf(`{"id":%q,"request_id":"cancel"}`, id)
	fulfillmentCall(t, rt, first, "cancel", cancel, 409, "state_conflict")
	stock(19, 0, 1)
	slot := ok("create", `{"item":"MNT-1001","quantity":2,"request_id":"slot"}`).Order
	if slot == nil || slot.Item != "MNT-1001" {
		t.Fatal("missing maintenance reservation")
	}
	cancel = fmt.Sprintf(`{"id":%q,"request_id":"release"}`, slot.ID)
	if r := ok("cancel", cancel); r.Order == nil || r.Order.State != "cancelled" {
		t.Fatal("slot cancellation failed")
	}
	view := ok("list", "{}")
	if len(view.Orders) != 2 || view.Orders[0].State != "confirmed" || view.Orders[1].State != "cancelled" ||
		!slices.ContainsFunc(view.Items, func(i simflow.Item) bool { return i.ID == slot.Item && i.Reserved == 0 && i.Available == 4 }) {
		t.Fatal("list did not reflect confirmation and release")
	}
	h := ok("history", "{}").History
	if len(h) != 5 || h[2].Action != "confirm" || h[4].Action != "cancel" {
		t.Fatalf("unexpected history: %+v", h)
	}
	fresh := fulfillmentCall(t, rt, other, "list", "{}", 200, "ok")
	if len(fresh.Orders) != 0 || len(fresh.Items) == 0 || fresh.Items[0].Available != 24 || len(fulfillmentCall(t, rt, other, "history", "{}", 200, "ok").History) != 0 {
		t.Fatal("same-peer sessions shared state")
	}
	fulfillmentCall(t, rt, other, "confirm", confirm, 404, "order_not_found")
}

func TestMCPFulfillmentAdmission(t *testing.T) {
	f := newSensorFixture(t, true, 100)
	rt := f.runtime
	advance := mcpTestClock(rt)
	headers := map[string]string{"Content-Type": "application/json", "Accept": mcpAccept}
	init := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"fixture","version":"1"}}}`), mcpTestPeer, headers)
	headers["Mcp-Session-Id"] = init.Header().Get("Mcp-Session-Id")
	if init.Code != 200 || headers["Mcp-Session-Id"] == "" {
		t.Fatal("initialize failed")
	}
	listed := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`), mcpTestPeer, headers)
	const create = `{"item":"SKU-1001","quantity":1,"request_id":"retry"}`
	if listed.Code != 200 || strings.Contains(listed.Body.String(), "fulfillment_") || fulfillmentRequestForTest(rt, headers, "create", create).Code != 400 {
		t.Fatal("tools enabled before initialized notification")
	}
	if fulfillmentRequestForTest(rt, headers, "workspace_create", "{}").Code != 400 {
		t.Fatal("workspace available before initialized notification")
	}
	headers = openTestMCP(t, rt)
	fulfillmentCall(t, rt, headers, "workspace_create", "{}", 403, "workspace_disabled")
	key := rt.Config.EvidenceKey
	rt.Config.EvidenceKey = ""
	if w := fulfillmentRequestForTest(rt, headers, "create", create); w.Code != 503 {
		t.Fatalf("missing evidence key: %d", w.Code)
	}
	rt.Config.EvidenceKey = key
	if r := fulfillmentCall(t, rt, headers, "list", "{}", 200, "ok"); len(r.Orders) != 0 {
		t.Fatal("failed admission applied an order")
	}
	if r := fulfillmentCall(t, rt, headers, "create", create, 200, "ok"); r.Replayed {
		t.Fatal("failed admission retained a receipt")
	}
	// Independent tenant runtimes in these fixtures deliberately share a
	// synthetic sensor name, peer and signing key. A valid signature alone
	// must never be sufficient to inherit the other runtime's live orders.
	other := newSensorFixture(t, true, 100).runtime
	if w := fulfillmentRequestForTest(other, headers, "history", "{}"); w.Code != 404 {
		t.Fatal("another runtime accepted the original session")
	}
	fresh := openTestMCP(t, other)
	if r := fulfillmentCall(t, other, fresh, "list", "{}", 200, "ok"); len(r.Orders) != 0 {
		t.Fatal("another runtime inherited the original order")
	}
	if w := performRequest(rt, "DELETE", "/mcp", nil, mcpTestPeer, headers); w.Code != 204 {
		t.Fatal("delete failed")
	}
	if w := fulfillmentRequestForTest(rt, headers, "history", "{}"); w.Code != 404 {
		t.Fatal("deleted session still active")
	}
	headers = openTestMCP(t, rt)
	advance(MCPSessionSeconds * time.Second)
	if w := fulfillmentRequestForTest(rt, headers, "create", create); w.Code != 404 {
		t.Fatal("expired session still active")
	}
}

func checkMCPFulfillmentSchema(t *testing.T, rt *Runtime, headers map[string]string, enabled bool) {
	t.Helper()
	listed := performRequest(rt, "POST", "/mcp", []byte(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`), mcpTestPeer, headers)
	var envelope struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct {
					Properties           map[string]json.RawMessage
					Required             []string
					AdditionalProperties *bool
				}
				Annotations struct{ ReadOnlyHint *bool }
			}
		}
	}
	if listed.Code != 200 || json.Unmarshal(listed.Body.Bytes(), &envelope) != nil {
		t.Fatal("invalid tools/list")
	}
	want := map[string][]string{
		"list": {}, "history": {}, "create": {"item", "quantity", "request_id"},
		"update": {"id", "quantity", "request_id"}, "confirm": {"id", "request_id"}, "cancel": {"id", "request_id"},
		"receive": {"id", "quantity", "revision", "request_id"},
	}
	for _, action := range []string{"dispatch", "return", "settle", "start", "complete"} {
		want[action] = []string{"id", "revision", "request_id"}
	}
	if enabled {
		for _, action := range []string{"workspace_create", "workspace_open", "workspace_leave"} {
			want[action] = []string{}
		}
	}
	for _, tool := range envelope.Result.Tools {
		action, found := strings.CutPrefix(tool.Name, "fulfillment_")
		if !found {
			continue
		}
		fields, ok := want[action]
		s := tool.InputSchema
		readOnly := action == "list" || action == "history"
		if !ok || !slices.Equal(s.Required, fields) || s.AdditionalProperties == nil || *s.AdditionalProperties || tool.Annotations.ReadOnlyHint == nil || *tool.Annotations.ReadOnlyHint != readOnly {
			t.Fatalf("incorrect schema or annotations: %s", action)
		}
		if slices.Contains(fields, "id") && !slices.Contains(fields, "revision") {
			fields = append(fields, "revision")
		}
		if len(s.Properties) != len(fields) {
			t.Fatal("unexpected property count", action)
		}
		for _, field := range fields {
			if s.Properties[field] == nil {
				t.Fatal("missing property", action, field)
			}
		}
		delete(want, action)
	}
	if len(want) != 0 {
		t.Fatal("missing fulfillment tools")
	}
}

func TestMCPFulfillmentSchema(t *testing.T) {
	rt := newSensorFixture(t, true, 100).runtime
	headers := openTestMCP(t, rt)
	checkMCPFulfillmentSchema(t, rt, headers, false)
	for _, tc := range []struct{ action, args string }{
		{"list", `{"tenant":"private"}`},
		{"history", `{"request_id":"x"}`},
		{"create", `{"item":"SKU-1001","quantity":1}`},
		{"create", `{"item":"SKU-1001","quantity":1,"request_id":"a b"}`},
		{"create", `{"item":"SKU-1001","quantity":100,"request_id":"bad"}`},
		{"create", `{"item":"SKU-1001","quantity":1.5,"request_id":"bad"}`},
		{"create", `{"item":"SKU-1001","quantity":1,"revision":1,"request_id":"bad"}`},
		{"update", `{"id":"ORD-0001","quantity":null,"request_id":"bad"}`},
		{"confirm", `{"id":"ORD-0001","revision":null,"request_id":"bad"}`},
		{"cancel", `{"id":"ORD-0001","revision":0,"request_id":"bad"}`},
		{"dispatch", `{"id":"ORD-0001","request_id":"bad"}`},
		{"receive", `{"id":"ORD-0001","revision":1,"request_id":"bad"}`},
		{"receive", `{"id":"ORD-0001","revision":1,"request_id":"bad","quantity":0}`},
		{"return", `{"id":"ORD-0001","revision":1,"request_id":"bad","quantity":1}`},
		{"settle", `{"id":"ORD-0001","revision":1,"request_id":"bad","settled_cents":12}`},
		{"start", `{"id":"ORD-0001","revision":1}`},
		{"complete", `{"id":"ORD-0001","revision":2147483648,"request_id":"bad"}`},
	} {
		fulfillmentCall(t, rt, headers, tc.action, tc.args, 400, "invalid_command")
	}
}

func TestMCPFulfillmentDeliveryAndMaintenance(t *testing.T) {
	rt := newSensorFixture(t, true, 100).runtime
	headers := openTestMCP(t, rt)
	ok := func(action, args string) simflow.Result {
		t.Helper()
		return fulfillmentCall(t, rt, headers, action, args, 200, "ok")
	}
	order := ok("create", `{"item":"SKU-1001","quantity":5,"request_id":"draft"}`).Order
	advance := func(action, state string, qty int) {
		t.Helper()
		if order == nil || !slices.Contains(order.NextActions, action) {
			t.Fatalf("missing next action %s", action)
		}
		args := fmt.Sprintf(`{"id":%q,"request_id":"%s-%s-%d","revision":%d`, order.ID, action, order.ID, order.Revision, order.Revision)
		if qty > 0 {
			args += fmt.Sprintf(`,"quantity":%d`, qty)
		}
		order = ok(action, args+"}").Order
		if order == nil || order.State != state {
			t.Fatalf("%s did not produce %s", action, state)
		}
	}
	advance("confirm", "confirmed", 0)
	advance("dispatch", "dispatched", 0)
	view := ok("list", "{}")
	if len(view.Orders) != 1 || view.Orders[0].ReceiveMin != 1 || view.ReceiptsRemaining != 125 || view.ReceiptsReserved != 1 {
		t.Fatal("missing receipt budget or minimum batch size")
	}
	advance("receive", "partially_received", 1)
	fulfillmentCall(t, rt, headers, "receive", `{"id":"ORD-0001","revision":4,"quantity":5,"request_id":"over"}`, 409, "insufficient_transit")
	advance("receive", "partially_received", 2)
	if order.Dispatched != 5 || order.Received != 3 || order.InTransit != 2 {
		t.Fatal("wrong shipment totals")
	}
	advance("return", "returned", 0)
	advance("settle", "settled", 0)
	if order.Returned != 2 || order.InTransit != 0 || order.UnitPriceCents != 1299 || order.SettledCents != 3897 {
		t.Fatal("settlement did not reflect received stock")
	}
	order = ok("create", `{"item":"MNT-1001","quantity":2,"request_id":"slot"}`).Order
	advance("confirm", "confirmed", 0)
	advance("start", "in_progress", 0)
	if !slices.ContainsFunc(ok("list", "{}").Items, func(i simflow.Item) bool { return i.ID == "MNT-1001" && i.InProgress == 2 }) {
		t.Fatal("missing active reservation")
	}
	advance("complete", "completed", 0)
	items := ok("list", "{}").Items
	if len(items) == 0 || items[0].Available != 21 || !slices.ContainsFunc(items, func(i simflow.Item) bool { return i.ID == "MNT-1001" && i.Available == 4 && i.InProgress == 0 }) {
		t.Fatal("incorrect returned stock or slot availability")
	}
	h := ok("history", "{}").History
	if len(h) != 11 || h[3].Quantity != 1 || h[4].Quantity != 2 || h[6].Order.SettledCents != 3897 {
		t.Fatal("incorrect batch history")
	}
}

func TestMCPFulfillmentWorkspace(t *testing.T) {
	cfg := simulationConfig(t)
	f := newSensorFixture(t, true, 100)
	rt := f.runtime
	var err error
	rt.simFlow, err = openSimFlow(cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, other := openTestMCP(t, rt), openTestMCP(t, rt)
	checkMCPFulfillmentSchema(t, rt, first, true)
	fulfillmentCall(t, rt, first, "create", `{"item":"MNT-1001","quantity":1,"request_id":"local"}`, 200, "ok")
	fulfillmentCall(t, rt, first, "workspace_create", `{"path":"other"}`, 400, "invalid_command")
	fulfillmentCall(t, rt, first, "workspace_open", "{}", 400, "invalid_command")
	w := fulfillmentRequestForTest(rt, first, "workspace_create", "{}")
	var envelope struct {
		Result struct {
			Meta              map[string]string `json:"_meta"`
			StructuredContent simflow.Result
			IsError           bool
		}
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil ||
		envelope.Result.IsError || envelope.Result.StructuredContent.Code != "workspace_created" {
		t.Fatal("workspace creation failed")
	}
	const field = "sahara.local/resume_code"
	code := envelope.Result.Meta[field]
	if !simflow.ValidLedgerCode(code) || strings.Count(w.Body.String(), code) != 1 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("expected one private resume code")
	}
	if len(fulfillmentCall(t, rt, first, "list", "{}", 200, "ok").Orders) != 0 {
		t.Fatal("workspace inherited private orders")
	}
	const create = `{"item":"SKU-1001","quantity":3,"request_id":"shared"}`
	fulfillmentCall(t, rt, first, "create", create, 200, "ok")
	fulfillmentCall(t, rt, first, "workspace_create", "{}", 409, "workspace_attached")
	fulfillmentCall(t, rt, other, "workspace_open", fmt.Sprintf(`{"resume_code":%q}`, code), 400, "invalid_command")
	open := func(input string) *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"fulfillment_workspace_open","arguments":{},"_meta":{%q:%q}}}`, field, input)
		return performRequest(rt, "POST", "/mcp", []byte(body), mcpTestPeer, other)
	}
	for _, input := range []string{"invalid", "sf1." + strings.Repeat("x", 32)} {
		if bad := open(input); bad.Code != 200 || !strings.Contains(bad.Body.String(), "workspace_unavailable") {
			t.Fatal("unknown workspace accepted")
		}
	}
	key := rt.Config.EvidenceKey
	rt.Config.EvidenceKey = ""
	denied := open(code)
	rt.Config.EvidenceKey = key
	if denied.Code != 503 || len(fulfillmentCall(t, rt, other, "list", "{}", 200, "ok").Orders) != 0 {
		t.Fatal("workspace attached without evidence")
	}
	if w := performRequest(rt, "DELETE", "/mcp", nil, mcpTestPeer, first); w.Code != 204 ||
		fulfillmentRequestForTest(rt, first, "list", "{}").Code != 404 {
		t.Fatal("workspace outlived the signed session binding")
	}
	opened := open(code)
	if opened.Code != 200 || !strings.Contains(opened.Body.String(), "workspace_opened") || strings.Contains(opened.Body.String(), code) {
		t.Fatal("resume failed or echoed the code")
	}
	if !fulfillmentCall(t, rt, other, "create", create, 200, "ok").Replayed {
		t.Fatal("lost shared receipt")
	}
	for _, action := range []string{"list", "history"} {
		view := fulfillmentRequestForTest(rt, other, action, "{}").Body.String()
		if !strings.Contains(view, "SKU-1001") || strings.Contains(view, code) || strings.Contains(view, "resume_code") {
			t.Fatal("incorrect or non-private shared view")
		}
	}
	fulfillmentCall(t, rt, other, "workspace_leave", "{}", 200, "workspace_left")
	if len(fulfillmentCall(t, rt, other, "list", "{}", 200, "ok").Orders) != 0 {
		t.Fatal("detached session retained shared orders")
	}
	rows, err := f.database.DB.Query("SELECT e.response,r.sealed FROM events e JOIN event_evidence r ON r.event_id=e.id WHERE e.target='simflow'")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var sawOpen bool
	for rows.Next() {
		var response, sealed string
		if err := rows.Scan(&response, &sealed); err != nil {
			t.Fatal(err)
		}
		record, err := evidence.Open(key, sealed)
		var event struct{ SimFlow model.SimFlow }
		if err != nil || json.Unmarshal([]byte(response), &event) != nil || strings.Contains(response, code) || !event.SimFlow.MatchesEvidence(record) {
			t.Fatal("workspace evidence was not limited to the approved summary")
		}
		sawOpen = sawOpen || event.SimFlow.Code == "workspace_opened"
	}
	if rows.Err() != nil || !sawOpen {
		t.Fatal("missing workspace event")
	}
}
