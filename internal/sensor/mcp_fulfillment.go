package sensor

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"sort"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
)

type fulfillmentTool struct {
	action, description string
	required            []string
}

var fulfillmentTools = map[string]fulfillmentTool{
	"fulfillment_list":    {"list", "List available items, reservations and orders in this session. Use an item id to create a draft.", []string{}},
	"fulfillment_create":  {"create", "Reserve quantity in a new draft. Use its order id and revision to update, confirm or cancel.", []string{"item", "quantity", "request_id"}},
	"fulfillment_update":  {"update", "Replace the total quantity reserved by a draft.", []string{"id", "quantity", "request_id"}},
	"fulfillment_confirm": {"confirm", "Confirm a draft and consume its reservation.", []string{"id", "request_id"}},
	"fulfillment_cancel":  {"cancel", "Cancel a draft and release its reservation.", []string{"id", "request_id"}},
	"fulfillment_history": {"history", "List recent order changes in this session.", []string{}},
}

var (
	fulfillmentItems = func() []string {
		var ids []string
		for _, item := range simflow.New().Apply("catalog", simflow.Command{Action: "list"}).Items {
			ids = append(ids, item.ID)
		}
		return ids
	}()
	fulfillmentID      = regexp.MustCompile("^ORD-[0-9]{4}$")
	fulfillmentRequest = regexp.MustCompile("^[A-Za-z0-9_.-]{1,64}$")
)

const maxFulfillmentRevision = 2147483647

func fulfillmentCatalog() []map[string]any {
	names := make([]string, 0, len(fulfillmentTools))
	for name := range fulfillmentTools {
		names = append(names, name)
	}
	sort.Strings(names)
	properties := map[string]any{
		"item":       map[string]any{"type": "string", "enum": fulfillmentItems, "description": "Item id from fulfillment_list."},
		"id":         map[string]any{"type": "string", "pattern": fulfillmentID.String(), "description": "Order id in this session."},
		"quantity":   map[string]any{"type": "integer", "minimum": 1, "maximum": 99},
		"revision":   map[string]any{"type": "integer", "minimum": 1, "maximum": maxFulfillmentRevision, "description": "Expected current order revision."},
		"request_id": map[string]any{"type": "string", "pattern": fulfillmentRequest.String(), "description": "Unique per operation. Reuse the same key and arguments to retry."},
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
			"annotations": map[string]bool{"readOnlyHint": len(tool.required) == 0, "openWorldHint": false},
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
			if json.Unmarshal(raw, &cmd.RequestID) != nil || !fulfillmentRequest.MatchString(cmd.RequestID) {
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

// The signed MCP session owns the book. DELETE and expiry drop the watch
// and its book together. Never hold the session table lock during delivery.
func (s *mcpSessions) fulfillment(key string, now int64, allocate bool) (*simflow.Book, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	watch := s.watches[key]
	if watch == nil || s.expires[key] <= now {
		return nil, http.StatusNotFound
	}
	if !watch.ready {
		return nil, http.StatusBadRequest
	}
	if allocate && watch.orders == nil {
		watch.orders = simflow.New()
	}
	return watch.orders, 0
}

func (v *Runtime) callFulfillment(w http.ResponseWriter, r *http.Request, peer, peerRef, key string, id any, tool fulfillmentTool, args map[string]json.RawMessage) {
	book, status := v.mcpSessions.fulfillment(key, v.now().Unix(), true)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	cmd := tool.command(args)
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
			_, status = v.mcpSessions.fulfillment(key, v.now().Unix(), false)
		}
		if status != 0 {
			return errors.New("fulfillment session unavailable")
		}
		return nil
	}
	res, err := book.ApplyChecked("mcp", cmd, func(res simflow.Result) error {
		if err := check(); err != nil {
			return err
		}
		obs := v.Observation(peer, key, "http", "simflow", []model.Signal{model.SignalAgentTrace}, "POST", "")
		obs.Respond = false
		obs.SimFlow = model.NewSimFlowResult("mcp", cmd.Action, res)
		summary := obs.SimFlow.Summary()
		sealed, err := evidence.Capture(v.Config.EvidenceKey, peer, "http", summary, summary, obs.EventID, obs.SensorID, nil)
		if err != nil || sealed == "" {
			usage.admission(NotRecorded)
			return errors.New("fulfillment evidence unavailable")
		}
		obs.Evidence = sealed
		reply, admission, err := v.deliver(r.Context(), obs)
		usage.admission(admission)
		if err != nil {
			v.recordFailure(err)
			return err
		}
		if admission != RecordedAtCenter || reply.Status != http.StatusOK {
			return errors.New("fulfillment not admitted")
		}
		return check()
	})
	if err != nil {
		if status != 0 {
			w.WriteHeader(status)
		} else {
			writeRPCError(w, id, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
		}
		return
	}
	data, _ := json.Marshal(res)
	writeRPC(w, http.StatusOK, rpcResult{JSONRPC: "2.0", ID: id, Result: map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(data)}},
		"structuredContent": res, "isError": res.Status >= 400,
	}})
}
