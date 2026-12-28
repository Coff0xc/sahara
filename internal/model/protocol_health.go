package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	"github.com/Coff0xc/sahara/internal/canonical"
)

// ProtocolHealth v1 is an optional process snapshot on registered HTTP
// heartbeats. Only the closed names and versions below can reach a hub.
// The rest of the 16 KiB heartbeat budget is reserved for other extensions.
const MaxProtocolHealthBytes = 8 << 10

type ProtocolHealth struct {
	Version     int                `json:"version"`
	MCP         MCPHealth          `json:"mcp"`
	Services    []ProtocolService  `json:"services"`
	LocalModels []LocalModelHealth `json:"local_models,omitempty"`
}

type MCPHealth struct {
	Enabled         bool              `json:"enabled"`
	ProtocolVersion string            `json:"protocol_version"`
	ReadonlyVersion string            `json:"readonly_version"`
	Resources       bool              `json:"resources"`
	Prompts         bool              `json:"prompts"`
	Subscriptions   bool              `json:"subscriptions"`
	Tools           bool              `json:"tools"`
	ReadonlyTools   bool              `json:"readonly_tools"`
	Counters        map[string]uint64 `json:"counters"`
}

type ProtocolService struct {
	Protocol     string `json:"protocol"`
	Enabled      bool   `json:"enabled"`
	LoginRecords bool   `json:"login_records"`
	Catalog      bool   `json:"catalog"`
	Navigation   bool   `json:"navigation"`
	Accepted     uint64 `json:"accepted"`
	Active       uint64 `json:"active"`
	Rejected     uint64 `json:"rejected"`
	Commands     uint64 `json:"commands"`
	Refused      uint64 `json:"refused"`
	Limited      uint64 `json:"limited"`
	Malformed    uint64 `json:"malformed"`
	TimedOut     uint64 `json:"timed_out"`
	IOErrors     uint64 `json:"io_errors"`
	Recorded     uint64 `json:"recorded"`
	Queued       uint64 `json:"queued"`
	RecordErrors uint64 `json:"record_errors"`
	Negotiations uint64 `json:"negotiations"`
	Help         uint64 `json:"help"`
	Status       uint64 `json:"status"`
	List         uint64 `json:"list"`
	Show         uint64 `json:"show"`
	Version      uint64 `json:"version"`
	Quit         uint64 `json:"quit"`
	Phase        uint64 `json:"phase"`
	Next         uint64 `json:"next"`
	Prev         uint64 `json:"prev"`
	Boundary     uint64 `json:"boundary"`
}

var serviceNames = [...]string{"redis", "ftp", "mysql", "smtp", "telnet", "status"}
var mcpNames = []string{
	"subscriptions", "subscription_limit_per_session", "feeds_active", "feed_limit",
	"feeds_started", "feeds_refused", "feeds_conflicted", "feeds_resumed",
	"resource_updates_sent", "resource_updates_replayed", "feed_write_failures", "sessions",
	"session_limit", "reads_active", "read_limit", "read_limit_per_session",
	"reads_refused", "reads_conflicted", "reads_timed_out", "reads_disconnected",
	"reads_cancelled", "cancellations_ignored", "streams_started", "streams_completed",
	"streams_interrupted", "progress_sent", "readonly_reads_active", "readonly_feeds_active",
	"readonly_feeds_per_source", "readonly_accepted", "readonly_rejected", "readonly_refused",
	"readonly_acknowledged", "readonly_updates", "readonly_completed", "readonly_write_failures",
	"initialize", "tools_list", "tools_call", "resources_list",
	"templates_list", "resources_read", "prompts_list", "prompts_get",
	"subscribe", "unsubscribe", "discover", "listen",
	"recorded", "queued", "record_errors", "rpc_errors",
	"sessions_refused",
}
var serviceFields = []string{
	"protocol", "enabled", "login_records", "catalog", "navigation",
	"accepted", "active", "rejected", "commands", "refused", "limited",
	"malformed", "timed_out", "io_errors", "recorded", "queued", "record_errors",
	"negotiations", "help", "status", "list", "show", "version",
	"quit", "phase", "next", "prev", "boundary",
}

func EmptyProtocolServices() []ProtocolService {
	services := make([]ProtocolService, len(serviceNames))
	for i, name := range serviceNames {
		services[i].Protocol = name
	}
	return services
}

// VisitCounts exposes only named counters in the v1 vocabulary. Unsupported
// categories are not emitted as misleading zeroes in the metrics endpoint.
func (s ProtocolService) VisitCounts(emit func(name string, n uint64)) {
	if !s.Enabled {
		return
	}
	emit("accepted", s.Accepted)
	emit("active", s.Active)
	emit("rejected", s.Rejected)
	emit("commands", s.Commands)
	emit("refused", s.Refused)
	emit("limited", s.Limited)
	emit("malformed", s.Malformed)
	emit("timed_out", s.TimedOut)
	emit("io_errors", s.IOErrors)
	if s.LoginRecords {
		emit("recorded", s.Recorded)
		emit("queued", s.Queued)
		emit("record_errors", s.RecordErrors)
	}
	if s.Protocol == "telnet" {
		emit("negotiations", s.Negotiations)
	}
	if s.Catalog {
		emit("help", s.Help)
		emit("status", s.Status)
		emit("list", s.List)
		emit("show", s.Show)
		emit("version", s.Version)
		emit("quit", s.Quit)
	}
	if s.Navigation {
		emit("phase", s.Phase)
		emit("next", s.Next)
		emit("prev", s.Prev)
		emit("boundary", s.Boundary)
	}
}

// Identifiers come from the local schema even if an unvalidated report is
// accidentally passed to a metrics renderer.
func (m MCPHealth) VisitCounts(emit func(name string, n uint64)) {
	if m.Enabled {
		for _, name := range mcpNames {
			emit(name, m.Counters[name])
		}
	}
}

const maxProtocolCount = 1<<53 - 1

func (s ProtocolService) valid() bool {
	if !s.Enabled {
		return s == (ProtocolService{Protocol: s.Protocol})
	}
	catalog := s.Protocol == "telnet" || s.Protocol == "status"
	if s.LoginRecords == catalog || s.Catalog != catalog || s.Navigation && !catalog {
		return false
	}
	// Check ranges before adding the bounded counters below.
	if max(s.Accepted, s.Active, s.Rejected, s.Commands, s.Refused, s.Limited, s.Malformed, s.TimedOut, s.IOErrors, s.Recorded, s.Queued, s.RecordErrors, s.Negotiations, s.Help, s.Status, s.List, s.Show, s.Version, s.Quit, s.Phase, s.Next, s.Prev, s.Boundary) > maxProtocolCount {
		return false
	}
	if s.Active > s.Accepted || s.Active > 64 || s.Commands > 32*s.Accepted ||
		s.Rejected+s.Limited+s.Malformed+s.TimedOut+s.IOErrors > s.Accepted {
		return false
	}
	records := s.Recorded + s.Queued + s.RecordErrors
	browse := s.Phase + s.Next + s.Prev
	queries := s.Help + s.Status + s.List + s.Show + s.Version + s.Quit + browse
	if !s.Navigation && browse+s.Boundary != 0 || s.Boundary > s.Refused ||
		s.Protocol != "telnet" && s.Negotiations != 0 || s.Negotiations > 48*s.Accepted {
		return false
	}
	if catalog {
		return records == 0 && queries+s.Refused <= s.Commands
	}
	if queries != 0 {
		return false
	}
	// MySQL counts its greeting separately, before the first command.
	if s.Protocol == "mysql" {
		return records <= s.Accepted && s.Refused <= s.Commands+s.Accepted
	}
	return records <= s.Commands && s.Refused <= s.Commands
}

func (m MCPHealth) valid() bool {
	if m.Counters == nil || m.ReadonlyTools || m.Resources != m.Enabled || m.Prompts != m.Enabled || m.Subscriptions != m.Enabled || m.Tools != m.Enabled {
		return false
	}
	if !m.Enabled {
		return len(m.Counters) == 0 && m.ProtocolVersion == "" && m.ReadonlyVersion == ""
	}
	if m.ProtocolVersion != "2025-11-25" || m.ReadonlyVersion != "2026-07-28" || len(m.Counters) != len(mcpNames) {
		return false
	}
	c := m.Counters
	for _, name := range mcpNames {
		if n, ok := c[name]; !ok || n > maxProtocolCount {
			return false
		}
	}
	// Only compare concurrent gauges read under the same session lock.
	return c["session_limit"] == 8192 && c["sessions"] <= 8192 && c["subscription_limit_per_session"] == 3 && c["subscriptions"] <= 3*c["sessions"] &&
		c["feed_limit"] == 8 && c["feeds_active"] <= 8 && c["readonly_feeds_active"] <= c["feeds_active"] && c["readonly_feeds_per_source"] == 2 &&
		c["read_limit"] == 16 && c["reads_active"] <= 16 && c["readonly_reads_active"] <= c["reads_active"] && c["read_limit_per_session"] == 4
}

func (h *ProtocolHealth) Valid() bool {
	if h == nil || h.Version != 1 || len(h.Services) != len(serviceNames) || !h.MCP.valid() || !validLocalModels(h.LocalModels) {
		return false
	}
	var active uint64
	for i, s := range h.Services {
		if s.Protocol != serviceNames[i] || !s.valid() {
			return false
		}
		active += s.Active
	}
	return active <= 64
}

func (h ProtocolHealth) Clone() ProtocolHealth {
	h.Services = slices.Clone(h.Services)
	h.LocalModels = slices.Clone(h.LocalModels)
	counters := make(map[string]uint64, len(h.MCP.Counters))
	for k, n := range h.MCP.Counters {
		counters[k] = n
	}
	h.MCP.Counters = counters
	return h
}

func protocolObject(b []byte, keys ...string) (map[string]json.RawMessage, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(b, &obj) != nil || obj == nil || len(obj) != len(keys) {
		return nil, false
	}
	for _, k := range keys {
		v, ok := obj[k]
		if !ok || bytes.Equal(v, []byte("null")) {
			return nil, false
		}
	}
	return obj, true
}

// DecodeProtocolHealth validates the original object, including null, missing,
// duplicate and case-confused keys. A malformed payload must not look like an
// idle listener or erase the last accepted observation.
func DecodeProtocolHealth(b []byte) (*ProtocolHealth, error) {
	invalid := errors.New("invalid protocol health")
	if len(b) == 0 || len(b) > MaxProtocolHealthBytes || canonical.ValidateUniqueJSONKeys(b) != nil {
		return nil, invalid
	}
	root, ok := protocolObject(b, "version", "mcp", "services")
	if !ok {
		root, ok = protocolObject(b, "version", "mcp", "services", "local_models")
		var models []json.RawMessage
		if !ok || json.Unmarshal(root["local_models"], &models) != nil || len(models) != LocalModelCount {
			return nil, invalid
		}
		for _, item := range models {
			if _, ok := protocolObject(item, "protocol", "enabled", "served", "rejected"); !ok {
				return nil, invalid
			}
		}
	}
	mcp, ok := protocolObject(root["mcp"], "enabled", "protocol_version", "readonly_version", "resources", "prompts", "subscriptions", "tools", "readonly_tools", "counters")
	if !ok {
		return nil, invalid
	}
	var h ProtocolHealth
	if json.Unmarshal(b, &h) != nil || !h.Valid() {
		return nil, invalid
	}
	if h.MCP.Enabled {
		if _, ok := protocolObject(mcp["counters"], mcpNames...); !ok {
			return nil, invalid
		}
	}
	var services []json.RawMessage
	if json.Unmarshal(root["services"], &services) != nil || len(services) != len(serviceNames) {
		return nil, invalid
	}
	for _, item := range services {
		if _, ok := protocolObject(item, serviceFields...); !ok {
			return nil, invalid
		}
	}
	return &h, nil
}
