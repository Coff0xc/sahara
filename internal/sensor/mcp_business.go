package sensor

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
)

type mcpBusinessRoute struct {
	industryRoute
	Resource string `json:"resource"`
}

// From and To identify the stored facts. Only Resource is an MCP argument.
// The HTTP route resolver prefers a published canonical endpoint and then
// the first published alias. Verify its exact path against the MCP grant.
func (p mcpPublication) routes(resource string, routes []industryRoute) []mcpBusinessRoute {
	var result []mcpBusinessRoute
	for _, route := range routes {
		other := route.To
		if other == bizsim.Canonical(resource) {
			other = route.From
		}
		id := mcpBusinessServices().paths[route.Path]
		if _, ok := slices.BinarySearch(p.resources, id); ok && bizsim.Canonical(id) == other {
			result = append(result, mcpBusinessRoute{industryRoute: route, Resource: id})
		}
	}
	return result
}

func (p mcpPublication) command(params callParams, query *mcpBusinessQuery) (businessHTTPCommand, bool) {
	args := params.Arguments
	var cmd businessHTTPCommand
	if len(p.resources) == 0 || params.Meta[mcpResumeCode] != nil {
		return cmd, false
	}
	if params.Name == "business_catalog" && len(args) == 0 {
		cmd.Action = "list"
		return cmd, true
	}
	if json.Unmarshal(args["resource"], &cmd.Resource) != nil {
		return cmd, false
	}
	if _, ok := slices.BinarySearch(p.resources, cmd.Resource); !ok {
		return cmd, false
	}
	switch params.Name {
	case "business_catalog":
		cmd.Action = "list"
		return cmd, len(args) == 1
	case "business_list", "business_history":
		cmd.Action = params.Name[len("business_"):]
		return cmd, query.parse(args, cmd.Action)
	case "business_change":
		change, ok := decodeBusinessCommand(args, cmd.Resource)
		return change, ok && validMCPChange(change.Command, args["quantity"] != nil)
	}
	return cmd, false
}

func (v *Runtime) callMCPBusiness(w http.ResponseWriter, r *http.Request, peer, peerRef, key string, id any, params callParams) {
	session, status := v.mcpFulfillment(key, true)
	if status != 0 {
		w.WriteHeader(status)
		return
	}
	p := v.mcpPublication()
	var query mcpBusinessQuery
	cmd, ok := p.command(params, &query)
	v.mcpSessions.usage.operation("tools/call", !ok)
	if !ok {
		writeRPCError(w, id, -32602, "Unknown tool or invalid business arguments", http.StatusOK)
		return
	}

	// Do not hold a session lock while writing a response. In particular,
	// a slow client must not block workspace changes in another request.
	catalog := params.Name == "business_catalog"
	reply, err := v.runMCPBusiness(r, peer, peerRef, key, session, p, cmd, catalog)
	if errors.Is(err, simflow.ErrLedgerConflict) {
		reply.Result = bizsim.Result{Status: 409, Code: "ledger_conflict", Simulated: true}
	} else if err != nil {
		writeRPCError(w, id, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	var result any = reply
	if catalog {
		result = p.catalog(cmd.Resource)
	} else if reply.Version == "" {
		result = reply.Result
	} else if reply.Status == http.StatusOK {
		result = p.businessView(cmd.Command, query, reply)
	}
	data, err := json.Marshal(result)
	if err != nil {
		writeRPCError(w, id, -32603, "Invalid business result", http.StatusInternalServerError)
		return
	}
	writeRPC(w, http.StatusOK, rpcResult{JSONRPC: "2.0", ID: id, Result: map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(data)}},
		"structuredContent": json.RawMessage(data), "isError": reply.Status >= 400,
	}})
}

func (v *Runtime) runMCPBusiness(r *http.Request, peer, peerRef, key string, session *fulfillmentSession, p mcpPublication, cmd businessHTTPCommand, catalog bool) (businessReply, error) {
	session.mu.Lock()
	var committed model.SimFlow
	defer func() {
		session.mu.Unlock()
		if committed.AdmittedEvent != "" {
			v.confirmBusiness(&committed, p.generation)
		}
	}()
	scene, at := v.businessClock()
	// Recheck after queuing behind a workspace switch and again after
	// evidence delivery. A replacement release cannot authorize this call.
	active := func() bool {
		if r.Context().Err() != nil || v.BlockedRef(peerRef) {
			return false
		}
		if current, status := v.mcpFulfillment(key, false); status != 0 || current != session {
			return false
		}
		published := v.mcpPublication()
		current, _ := v.businessClock()
		return current.Version == scene.Version && p.generation == published.generation &&
			p.revision == published.revision && slices.Equal(p.resources, published.resources)
	}
	if !active() {
		return businessReply{}, simflow.ErrLedgerUnavailable
	}
	if cmd.version != "" && cmd.version != session.version {
		return businessReply{Result: bizsim.Result{Status: 409, Code: "workspace_changed", Simulated: true}}, nil
	}
	var admitted *model.SimFlow
	accept := func(result bizsim.Result) error {
		if result.Status >= 500 || !active() {
			return simflow.ErrLedgerUnavailable
		}
		flow := model.NewBusinessResult(cmd.Action, result)
		flow.Entry = "mcp"
		if err := v.admitMCPFlow(r, peer, key, flow); err != nil {
			return err
		}
		if !active() {
			return simflow.ErrLedgerUnavailable
		}
		admitted = flow
		return nil
	}
	if catalog {
		list := bizsim.Result{Status: 200, Code: "ok", Simulated: true}
		return businessReply{Result: list}, accept(list)
	}
	if cmd.Action == "list" {
		cmd.Command.VisibleTargets = p.industryTargets(cmd.Resource)
	}
	result, err := session.book.applyBusinessAtConfirmed("mcp", scene, at, cmd.Command, accept, func() *simflow.BusinessConfirmation {
		return v.businessConfirmation(admitted, p.generation)
	})
	if err != nil {
		return businessReply{}, err
	}
	reply := businessReply{Result: result, Enabled: v.SimFlowEnabled(), Shared: session.book.Shared(), Version: session.version}
	// Shared writes already persisted their receipt in the ledger transaction.
	if !reply.Shared && result.Status == http.StatusOK && result.Record != nil && !result.Replayed && admitted != nil {
		committed = *admitted
	}
	if result.Status == http.StatusOK && cmd.Action == "list" {
		reply.Health = v.simFlow.Health()
		reply.Routes = v.industryRoutes(cmd.Resource)
		if !active() {
			return businessReply{}, simflow.ErrLedgerUnavailable
		}
	}
	return reply, nil
}
