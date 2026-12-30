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

func (p mcpPublication) command(params callParams) (businessHTTPCommand, bool) {
	args := params.Arguments
	var cmd businessHTTPCommand
	if len(p.resources) == 0 || params.Meta[mcpResumeCode] != nil {
		return cmd, false
	}
	if params.Name == "business_catalog" {
		cmd.Action = "list"
		return cmd, len(args) == 0
	}
	if json.Unmarshal(args["resource"], &cmd.Resource) != nil || !slices.Contains(p.resources, cmd.Resource) {
		return cmd, false
	}
	switch params.Name {
	case "business_list", "business_history":
		cmd.Action = params.Name[len("business_"):]
		return cmd, len(args) == 1
	case "business_change":
		change, ok := decodeBusinessCommand(args, cmd.Resource)
		rule, allowed := mcpBusinessRules[mcpWorkflow(cmd.Resource)][change.Action]
		return change, ok && allowed && rule.valid(change.Command, args["quantity"] != nil)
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
	cmd, ok := p.command(params)
	v.mcpSessions.usage.operation("tools/call", !ok)
	if !ok {
		writeRPCError(w, id, -32602, "Unknown tool or invalid business arguments", http.StatusOK)
		return
	}

	// Do not hold a session lock while writing a response. In particular,
	// a slow client must not block workspace changes in another request.
	reply, err := v.runMCPBusiness(r, peer, peerRef, key, session, p, cmd)
	if errors.Is(err, simflow.ErrLedgerConflict) {
		reply.Result = bizsim.Result{Status: 409, Code: "ledger_conflict", Simulated: true}
	} else if err != nil {
		writeRPCError(w, id, -32000, "Service temporarily unavailable", http.StatusServiceUnavailable)
		return
	}
	var result any = reply
	if params.Name == "business_catalog" {
		result = p.catalog()
	} else if reply.Version == "" {
		result = reply.Result
	}
	data, _ := json.Marshal(result)
	writeRPC(w, http.StatusOK, rpcResult{JSONRPC: "2.0", ID: id, Result: map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(data)}},
		"structuredContent": result, "isError": reply.Status >= 400,
	}})
}

func (v *Runtime) runMCPBusiness(r *http.Request, peer, peerRef, key string, session *fulfillmentSession, p mcpPublication, cmd businessHTTPCommand) (businessReply, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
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
		return nil
	}
	if cmd.Resource == "" {
		list := bizsim.Result{Status: 200, Code: "ok", Simulated: true}
		return businessReply{Result: list}, accept(list)
	}
	result, err := session.book.ApplyBusinessAtChecked("mcp", scene, at, cmd.Command, accept)
	if err != nil {
		return businessReply{}, err
	}
	return businessReply{Result: result, Enabled: v.SimFlowEnabled(), Shared: session.book.Shared(), Version: session.version}, nil
}
