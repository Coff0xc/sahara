package sensor

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
)

type fulfillmentTool struct {
	action, description string
	required            []string
}

// Only the client supplies or receives this private field. It is never a
// tool argument, a model-visible result field, or part of a simflow.Command.
const mcpResumeCode = "sahara.local/resume_code"

func (tool fulfillmentTool) workspace() bool {
	return strings.HasPrefix(tool.action, "workspace_")
}

var fulfillmentTools = map[string]fulfillmentTool{
	"fulfillment_list":             {"list", "List current inventory and orders. Follow next_actions on the list and each order. receipts_remaining includes receipts_reserved for orders in progress. Refresh after receipt_limit or a replay.", []string{}},
	"fulfillment_create":           {"create", "Reserve stock or maintenance slots in a draft when fulfillment_list offers create. Use the returned order id and revision for changes.", []string{"item", "quantity", "request_id"}},
	"fulfillment_update":           {"update", "Replace the total quantity reserved by a draft.", []string{"id", "quantity", "request_id"}},
	"fulfillment_confirm":          {"confirm", "Confirm a draft and consume its reservation.", []string{"id", "request_id"}},
	"fulfillment_cancel":           {"cancel", "Cancel a draft and release its reservation.", []string{"id", "request_id"}},
	"fulfillment_history":          {"history", "List recent order changes and quantities in the current workspace.", []string{}},
	"fulfillment_dispatch":         {"dispatch", "Dispatch the entire confirmed stock order.", []string{"id", "revision", "request_id"}},
	"fulfillment_receive":          {"receive", "Receive a batch between receive_min and in_transit inclusive. If equal, receive all remaining units or use fulfillment_return.", []string{"id", "quantity", "revision", "request_id"}},
	"fulfillment_return":           {"return", "Return all stock still in transit to inventory. Received units are retained.", []string{"id", "revision", "request_id"}},
	"fulfillment_settle":           {"settle", "Settle a received or returned stock order for received units only, in cents.", []string{"id", "revision", "request_id"}},
	"fulfillment_start":            {"start", "Start a confirmed maintenance reservation.", []string{"id", "revision", "request_id"}},
	"fulfillment_complete":         {"complete", "Finish maintenance in progress and release its slots.", []string{"id", "revision", "request_id"}},
	"fulfillment_workspace_create": {"workspace_create", "Attach an empty simulation workspace. The client receives its reusable code only in this response's result._meta[\"" + mcpResumeCode + "\"]. Keep it out of model context.", []string{}},
	"fulfillment_workspace_open":   {"workspace_open", "Attach an existing simulation workspace. The client supplies the code privately in params._meta[\"" + mcpResumeCode + "\"]. Never send it in tool arguments.", []string{}},
	"fulfillment_workspace_leave":  {"workspace_leave", "Detach the simulation workspace and return to this session's private orders. Shared orders are retained.", []string{}},
}

var (
	fulfillmentItems = func() []string {
		var ids []string
		for _, item := range simflow.New().Apply("catalog", simflow.Command{Action: "list"}).Items {
			ids = append(ids, item.ID)
		}
		return ids
	}()
	fulfillmentID         = regexp.MustCompile("^ORD-[0-9]{4}$")
	mcpFulfillmentRequest = regexp.MustCompile("^[A-Za-z0-9_.-]{1,64}$")
)

const maxFulfillmentRevision = 2147483647

func fulfillmentCatalog(enabled bool) []map[string]any {
	names := make([]string, 0, len(fulfillmentTools))
	for name, tool := range fulfillmentTools {
		if tool.workspace() && !enabled {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	properties := map[string]any{
		"item":       map[string]any{"type": "string", "enum": fulfillmentItems, "description": "Item id from fulfillment_list."},
		"id":         map[string]any{"type": "string", "pattern": fulfillmentID.String(), "description": "Order id in this session."},
		"quantity":   map[string]any{"type": "integer", "minimum": 1, "maximum": 99},
		"revision":   map[string]any{"type": "integer", "minimum": 1, "maximum": maxFulfillmentRevision, "description": "Expected current order revision."},
		"request_id": map[string]any{"type": "string", "pattern": mcpFulfillmentRequest.String(), "description": "Unique per operation. Retry with the same key and arguments. On receipt_limit, refresh fulfillment_list and follow next_actions."},
	}
	result := make([]map[string]any, 0, len(names))
	for _, name := range names {
		tool := fulfillmentTools[name]
		fields := map[string]any{}
		for _, key := range tool.required {
			fields[key] = properties[key]
		}
		if slices.Contains(tool.required, "id") {
			fields["revision"] = properties["revision"]
		}
		result = append(result, map[string]any{
			"name": name, "description": tool.description,
			"inputSchema": map[string]any{"type": "object", "properties": fields, "required": tool.required, "additionalProperties": false},
			"annotations": map[string]bool{"readOnlyHint": tool.action == "list" || tool.action == "history", "openWorldHint": false},
		})
	}
	return result
}

func (tool fulfillmentTool) command(args map[string]json.RawMessage) simflow.Command {
	invalid := simflow.Command{Action: "invalid"}
	cmd := simflow.Command{Action: tool.action}
	for _, key := range tool.required {
		if _, ok := args[key]; !ok {
			return invalid
		}
	}
	for key, raw := range args {
		if !slices.Contains(tool.required, key) && !(key == "revision" && slices.Contains(tool.required, "id")) {
			return invalid
		}
		switch key {
		case "item":
			if json.Unmarshal(raw, &cmd.Item) != nil || !slices.Contains(fulfillmentItems, cmd.Item) {
				return invalid
			}
		case "id":
			if json.Unmarshal(raw, &cmd.ID) != nil || !fulfillmentID.MatchString(cmd.ID) {
				return invalid
			}
		case "request_id":
			if json.Unmarshal(raw, &cmd.RequestID) != nil || !mcpFulfillmentRequest.MatchString(cmd.RequestID) {
				return invalid
			}
		case "quantity":
			if json.Unmarshal(raw, &cmd.Quantity) != nil || cmd.Quantity < 1 || cmd.Quantity > 99 {
				return invalid
			}
		case "revision":
			if json.Unmarshal(raw, &cmd.Revision) != nil || cmd.Revision < 1 || cmd.Revision > maxFulfillmentRevision {
				return invalid
			}
		default:
			return invalid
		}
	}
	return cmd
}

// DELETE and expiry drop the binding with its watch. Neither affects a
// persisted workspace. Never hold the session table lock during delivery.
func (v *Runtime) mcpFulfillment(key string, allocate bool) (*fulfillmentSession, int) {
	s := &v.mcpSessions
	s.mu.Lock()
	defer s.mu.Unlock()
	watch := s.watches[key]
	if watch == nil || s.expires[key] <= v.now().Unix() {
		return nil, http.StatusNotFound
	}
	if !watch.ready {
		return nil, http.StatusBadRequest
	}
	if allocate && watch.orders == nil {
		watch.orders = &fulfillmentSession{book: v.NewSimFlowSession(), version: rand.Text()}
	}
	return watch.orders, 0
}

func (v *Runtime) callFulfillment(w http.ResponseWriter, r *http.Request, peer, peerRef, key string, id any, tool fulfillmentTool, params callParams) {
	session, status := v.mcpFulfillment(key, true)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	cmd := tool.command(params.Arguments)
	var code string
	raw, supplied := params.Meta[mcpResumeCode]
	if supplied != (cmd.Action == "workspace_open") || supplied && (json.Unmarshal(raw, &code) != nil || code == "") {
		cmd = simflow.Command{Action: "invalid"}
	}
	usage := &v.mcpSessions.usage
	usage.operation("tools/call", cmd.Action == "invalid")
	// A queued event alone does not authorize a mutation. Check again after
	// waiting behind other calls and after the center acknowledges the event.
	check := func() error {
		if r.Context().Err() != nil || v.Paused() {
			status = http.StatusServiceUnavailable
		} else if v.BlockedRef(peerRef) {
			v.BlockedCount.Add(1)
			status = http.StatusForbidden
		} else {
			_, status = v.mcpFulfillment(key, false)
		}
		if status != 0 {
			return errors.New("fulfillment session unavailable")
		}
		return nil
	}
	accept := func(res simflow.Result) error {
		if err := check(); err != nil {
			return err
		}
		if err := v.admitMCPFlow(r, peer, key, model.NewSimFlowResult("mcp", cmd.Action, res)); err != nil {
			return err
		}
		return check()
	}
	var res simflow.Result
	var issued string
	var err error
	if tool.workspace() && cmd.Action != "invalid" {
		// Serialize workspace switches with business version checks, including
		// leave and reopen of the same workspace.
		session.mu.Lock()
		res, issued, err = session.book.WorkspaceChecked(cmd.Action, code, accept)
		if err == nil && res.Status == http.StatusOK {
			session.version = rand.Text()
		}
		session.mu.Unlock()
	} else {
		res, err = session.book.ApplyChecked("mcp", cmd, accept)
	}
	if err != nil {
		if status != 0 {
			w.WriteHeader(status)
		} else {
			writeRPCError(w, id, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	data, _ := json.Marshal(res)
	result := map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(data)}},
		"structuredContent": res, "isError": res.Status >= 400,
	}
	if cmd.Action == "workspace_create" && res.Status == http.StatusOK && issued != "" {
		result["_meta"] = map[string]string{mcpResumeCode: issued}
	}
	writeRPC(w, http.StatusOK, rpcResult{JSONRPC: "2.0", ID: id, Result: result})
}

// Never send arguments, client metadata, record IDs or workspace data to
// the center. Only an acknowledged fixed projection permits a commit.
func (v *Runtime) admitMCPFlow(r *http.Request, peer, key string, flow *model.SimFlow) error {
	usage := &v.mcpSessions.usage
	obs := v.Observation(peer, key, "http", "simflow", []model.Signal{model.SignalAgentTrace}, "POST", "")
	obs.Respond = false
	obs.SimFlow = flow
	summary := flow.Summary()
	sealed, err := evidence.Capture(v.Config.EvidenceKey, peer, "http", summary, summary, obs.EventID, obs.SensorID, nil)
	if err != nil || sealed == "" {
		usage.admission(NotRecorded)
		return errors.New("simulation evidence unavailable")
	}
	obs.Evidence = sealed
	reply, admission, err := v.deliver(r.Context(), obs)
	usage.admission(admission)
	if err != nil {
		v.recordFailure(err)
		return err
	}
	if admission != RecordedAtCenter || reply.Status != http.StatusOK {
		return errors.New("simulation not admitted")
	}
	// Only the subsequent successful ledger write can confirm this event.
	flow.AdmittedEvent = obs.EventID.String()
	return nil
}
