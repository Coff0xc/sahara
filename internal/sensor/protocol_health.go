package sensor

import (
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

// No method label is derived from a client. These process counters observe
// the existing evidence path, never initiating a second capture or delivery.
type mcpOperationUsage struct {
	initialize, toolsList, toolsCall                atomic.Uint64
	resourcesList, templatesList, resourcesRead     atomic.Uint64
	promptsList, promptsGet, subscribe, unsubscribe atomic.Uint64
	discover, listen, sessionsRefused               atomic.Uint64
	recorded, queued, recordErrors, rpcErrors       atomic.Uint64
}

func (u *mcpOperationUsage) operation(method string, rejected bool) {
	if rejected {
		u.rpcErrors.Add(1)
		return
	}
	switch method {
	case "initialize":
		u.initialize.Add(1)
	case "tools/list":
		u.toolsList.Add(1)
	case "tools/call":
		u.toolsCall.Add(1)
	case "resources/list":
		u.resourcesList.Add(1)
	case "resources/templates/list":
		u.templatesList.Add(1)
	case "resources/read":
		u.resourcesRead.Add(1)
	case "prompts/list":
		u.promptsList.Add(1)
	case "prompts/get":
		u.promptsGet.Add(1)
	case "resources/subscribe":
		u.subscribe.Add(1)
	case "resources/unsubscribe":
		u.unsubscribe.Add(1)
	case "server/discover":
		u.discover.Add(1)
	case "subscriptions/listen":
		u.listen.Add(1)
	}
}

func (u *mcpOperationUsage) admission(result Recording) {
	switch result {
	case RecordedAtCenter:
		u.recorded.Add(1)
	case RecordedLocally:
		u.queued.Add(1)
	default:
		u.recordErrors.Add(1)
	}
}

func (u *mcpOperationUsage) report(c map[string]uint64) {
	c["initialize"] = u.initialize.Load()
	c["tools_list"] = u.toolsList.Load()
	c["tools_call"] = u.toolsCall.Load()
	c["resources_list"] = u.resourcesList.Load()
	c["templates_list"] = u.templatesList.Load()
	c["resources_read"] = u.resourcesRead.Load()
	c["prompts_list"] = u.promptsList.Load()
	c["prompts_get"] = u.promptsGet.Load()
	c["subscribe"] = u.subscribe.Load()
	c["unsubscribe"] = u.unsubscribe.Load()
	c["discover"] = u.discover.Load()
	c["listen"] = u.listen.Load()
	c["recorded"] = u.recorded.Load()
	c["queued"] = u.queued.Load()
	c["record_errors"] = u.recordErrors.Load()
	c["rpc_errors"] = u.rpcErrors.Load()
	c["sessions_refused"] = u.sessionsRefused.Load()
}

func (v *Runtime) protocolHealth() *model.ProtocolHealth {
	var services []model.ProtocolService
	if v.ProtocolServices != nil {
		services = v.ProtocolServices()
	} else {
		// A deployment that configured listeners but never connected their
		// telemetry provider cannot safely report them as disabled.
		c := v.Config
		if v.LureReport != nil || c.RedisPort != 0 || c.FTPPort != 0 || c.MySQLPort != 0 || c.SMTPPort != 0 || c.TelnetPort != 0 || c.StatusPort != 0 {
			return nil
		}
		services = model.EmptyProtocolServices()
	}
	m := model.MCPHealth{Counters: map[string]uint64{}}
	if v.Config.MCPEnabled {
		now := time.Now
		if v.now != nil {
			now = v.now
		}
		m = model.MCPHealth{
			Enabled: true, ProtocolVersion: MCPProtocolVersion, ReadonlyVersion: mcpReadOnlyVersion,
			Resources: true, Prompts: true, Subscriptions: true, Tools: true,
			Counters: v.mcpSessions.status(now().Unix()),
		}
	}
	h := &model.ProtocolHealth{Version: 1, MCP: m, Services: services}
	if !h.Valid() {
		return nil
	}
	return h
}
