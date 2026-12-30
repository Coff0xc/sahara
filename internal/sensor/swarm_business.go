package sensor

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/bizsim"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/simflow"
	"github.com/Coff0xc/sahara/internal/swarm"
)

const businessCookie = "business_session"

var businessPaths = sync.OnceValue(func() map[string]bool {
	paths := make(map[string]bool)
	for _, service := range swarm.Catalog {
		if bizsim.Registered(service.ID) {
			paths[service.Path] = true
		}
	}
	return paths
})

// Keep the same binding for all resources in this browser session. A missing
// shared workspace cannot silently become a private, empty simulation.
func (s *SimFlowSession) ApplyBusinessAtChecked(scope string, scene bizsim.Scene, at time.Time, cmd bizsim.Command, check func(bizsim.Result) error) (bizsim.Result, error) {
	return s.applyBusinessAtConfirmed(scope, scene, at, cmd, check, nil)
}

func (s *SimFlowSession) applyBusinessAtConfirmed(scope string, scene bizsim.Scene, at time.Time, cmd bizsim.Command, check func(bizsim.Result) error, confirmation func() *simflow.BusinessConfirmation) (bizsim.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "" {
		return s.local.ApplyBusinessAtChecked(scope, scene, at, cmd, check)
	}
	checked := false
	result, err := s.ledger.ApplyBusinessAtConfirmed(s.code, scene, at, cmd, func(result bizsim.Result) error {
		checked = true
		if check == nil {
			return nil
		}
		return check(result)
	}, confirmation)
	if !checked && errors.Is(err, simflow.ErrLedgerInvalid) {
		result = bizsim.Result{Status: 404, Code: "workspace_unavailable", Simulated: true, Resource: cmd.Resource}
		if check != nil {
			return result, check(result)
		}
		return result, nil
	}
	return result, err
}

type businessReply struct {
	bizsim.Result
	Recipe  *bizsim.Recipe        `json:"recipe,omitempty"`
	Routes  []industryRoute       `json:"routes,omitempty"`
	Health  *simflow.LedgerHealth `json:"workspace_health,omitempty"`
	Enabled bool                  `json:"workspace_enabled"`
	Shared  bool                  `json:"workspace_shared"`
	Version string                `json:"workspace_version"`
	Resume  string                `json:"resume_code,omitempty"`
}

type businessHTTPCommand struct {
	bizsim.Command
	version                string
	resume                 string
	selfLanguage, selfTime string
}

func (v *Runtime) applyBusiness(r *http.Request, peer string, signals []model.Signal, f *fulfillmentVisit, cmd businessHTTPCommand) (businessReply, error) {
	reply := businessReply{Result: bizsim.Result{Resource: f.resource, Simulated: true}}
	switch cmd.Action {
	case "workspace_create", "workspace_open", "workspace_leave":
		// Use the same admission, one-time issuance and version rotation
		// as fulfillment. The session itself has a separate cookie and scope.
		ws, err := v.applyFulfillment(r, peer, signals, f, fulfillmentHTTPCommand{
			Command: simflow.Command{Action: cmd.Action}, version: cmd.version, resume: cmd.resume,
		})
		reply.Status, reply.Code = ws.Status, ws.Code
		reply.Enabled, reply.Shared, reply.Version, reply.Resume = ws.Enabled, ws.Shared, ws.Version, ws.Resume
		return reply, err
	}

	f.mu.Lock()
	var committed model.SimFlow
	generation := f.generation
	defer func() {
		f.mu.Unlock()
		if committed.AdmittedEvent != "" {
			v.confirmBusiness(&committed, generation)
		}
	}()
	if r.Method == http.MethodPost && cmd.version != f.version {
		reply.Status, reply.Code = 409, "workspace_changed"
		return reply, nil
	}
	scene, at := v.businessClock()
	if cmd.Action == "list" {
		cmd.Command.VisibleTargets = v.industryTargets(f.resource)
	}
	var admitted *model.SimFlow
	accept := func(result bizsim.Result) error {
		if result.Status >= 500 {
			return simflow.ErrLedgerUnavailable
		}
		admitted = businessWithEnvironment(cmd, result)
		if err := v.admitHTTPFlow(r, peer, signals, f, admitted); err != nil {
			return err
		}
		current, _ := v.businessClock()
		if current.Version != scene.Version ||
			len(cmd.VisibleTargets) != 0 && !slices.Equal(cmd.VisibleTargets, v.industryTargets(f.resource)) {
			return simflow.ErrLedgerConflict
		}
		return nil
	}
	result, err := f.book.applyBusinessAtConfirmed(f.key, scene, at, cmd.Command, accept, func() *simflow.BusinessConfirmation {
		return v.businessConfirmation(admitted, generation)
	})
	if err != nil {
		return businessReply{}, err
	}
	// Only private sessions use the post-commit outbox. The shared ledger
	// already stored the admission reference atomically with the change.
	reply.Shared = f.book.Shared()
	if !reply.Shared && result.Record != nil && r.Method == http.MethodPost && admitted != nil {
		committed = *admitted
	}
	if cmd.Action == "list" && result.Status == http.StatusOK {
		reply.Health = v.simFlow.Health()
		if recipe, ok := bizsim.Profile(f.resource); ok {
			reply.Recipe = &recipe
		}
	}
	reply.Result = result
	v.restrictIndustrySources(f.resource, &reply.Result)
	reply.Enabled, reply.Version = v.SimFlowEnabled(), f.version
	return reply, nil
}

func sendBusinessReply(w http.ResponseWriter, reply businessReply, err error) {
	switch {
	case errors.Is(err, simflow.ErrLedgerConflict):
		api.JSON(w, 409, bizsim.Result{Status: 409, Code: "ledger_conflict", Simulated: true})
	case err != nil:
		api.Error(w, 503, "unavailable")
	default:
		api.JSON(w, reply.Status, reply)
	}
}

func (v *Runtime) writeBusiness(w http.ResponseWriter, r *http.Request, peer string, signals []model.Signal, f *fulfillmentVisit) {
	if r.URL.RawQuery != "" || len(r.Header.Values("Content-Type")) != 1 {
		api.Error(w, 400, "invalid_request")
		return
	}
	var fields map[string]json.RawMessage
	if !api.DecodeJSON(w, r, &fields, 4096) {
		return
	}
	cmd, ok := decodeBusinessPost(fields, f.resource)
	if !ok {
		api.JSON(w, 400, bizsim.Result{Status: 400, Code: "invalid_command", Resource: f.resource, Simulated: true})
		return
	}
	reply, err := v.applyBusiness(r, peer, signals, f, cmd)
	sendBusinessReply(w, reply, err)
}

// Only an explicit browser submission may carry the paired declaration.
// Keep both values out of the domain command, idempotency key and MCP.
func decodeBusinessPost(fields map[string]json.RawMessage, resource string) (businessHTTPCommand, bool) {
	language, hasLanguage := fields["self_language"]
	clock, hasTime := fields["self_time"]
	if !hasLanguage && !hasTime {
		return decodeBusinessCommand(fields, resource)
	}
	delete(fields, "self_language")
	delete(fields, "self_time")
	cmd, ok := decodeBusinessCommand(fields, resource)
	if !ok || cmd.RequestID == "" || !hasLanguage || !hasTime ||
		json.Unmarshal(language, &cmd.selfLanguage) != nil || json.Unmarshal(clock, &cmd.selfTime) != nil ||
		cmd.selfLanguage == "" || cmd.selfTime == "" || !validEnvironmentInput(cmd.selfLanguage, cmd.selfTime) {
		return businessHTTPCommand{}, false
	}
	return cmd, true
}

// Decode exact JSON names and reject nulls including nested field values.
// The publication determines the resource. A client may only echo its ID.
func decodeBusinessCommand(fields map[string]json.RawMessage, resource string) (businessHTTPCommand, bool) {
	var cmd businessHTTPCommand
	cmd.Resource = resource
	var values map[string]*string
	to := map[string]any{
		"resource": &cmd.Resource, "action": &cmd.Action, "id": &cmd.ID,
		"revision": &cmd.Revision, "quantity": &cmd.Quantity, "fields": &values,
		"workspace_version": &cmd.version, "resume_code": &cmd.resume, "request_id": &cmd.RequestID,
	}
	for name, raw := range fields {
		if to[name] == nil || string(raw) == "null" || json.Unmarshal(raw, to[name]) != nil {
			return businessHTTPCommand{}, false
		}
	}
	if cmd.Resource != resource || cmd.version == "" {
		return businessHTTPCommand{}, false
	}
	// Only action, workspace_version and an optional resource may
	// accompany workspace commands, plus the code when attaching.
	base := 2
	if fields["resource"] != nil {
		base++
	}
	switch cmd.Action {
	case "workspace_create", "workspace_leave":
		return cmd, len(fields) == base
	case "workspace_open":
		return cmd, len(fields) == base+1 && cmd.resume != ""
	case "", "list", "history":
		return businessHTTPCommand{}, false
	}
	if cmd.RequestID == "" || fields["resume_code"] != nil {
		return businessHTTPCommand{}, false
	}
	if values != nil {
		cmd.Fields = make(map[string]string, len(values))
		for k, v := range values {
			if v == nil {
				return businessHTTPCommand{}, false
			}
			cmd.Fields[k] = *v
		}
	}
	// Match only the declared input shape. The transactional reducer
	// determines which transition is allowed for the current record.
	if recipe, ok := bizsim.Profile(resource); ok {
		matched := false
		for _, step := range recipe.Steps {
			if step.Action == cmd.Action && (fields["quantity"] != nil) == (step.Max > 0) {
				matched = true
				break
			}
		}
		if !matched {
			return businessHTTPCommand{}, false
		}
	}
	if cmd.Action == "create" {
		return cmd, fields["id"] == nil && fields["revision"] == nil
	}
	return cmd, cmd.ID != "" && cmd.Revision > 0
}
