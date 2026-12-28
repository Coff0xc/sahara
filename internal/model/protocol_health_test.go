package model

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func knownProtocolReport() ProtocolHealth {
	m := MCPHealth{Enabled: true, ProtocolVersion: "2025-11-25", ReadonlyVersion: "2026-07-28", Tools: true, Resources: true, Prompts: true, Subscriptions: true, Counters: map[string]uint64{}}
	for _, k := range mcpNames {
		m.Counters[k] = 0
	}
	for k, n := range map[string]uint64{"session_limit": 8192, "feed_limit": 8, "read_limit": 16, "read_limit_per_session": 4, "subscription_limit_per_session": 3, "readonly_feeds_per_source": 2} {
		m.Counters[k] = n
	}
	h := ProtocolHealth{Version: 1, MCP: m, Services: EmptyProtocolServices()}
	for i := range h.Services {
		row := &h.Services[i]
		row.Enabled = true
		row.LoginRecords = i < 4
		row.Catalog = i >= 4
		row.Navigation = row.Catalog
		row.Accepted = 2
		row.Active = 1
		row.Commands = 4
	}
	return h
}

func TestProtocolHealthClosedFields(t *testing.T) {
	h := knownProtocolReport()
	b, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := DecodeProtocolHealth(b)
	if err != nil || !reflect.DeepEqual(parsed, &h) {
		t.Fatal("round trip", err)
	}
	t.Logf("all-enabled bytes %d", len(b))
	// Even the syntactic maximum of every counter must fit the extension
	// budget. Simultaneously saturating every field is not a valid sample.
	for k := range h.MCP.Counters {
		h.MCP.Counters[k] = maxProtocolCount
	}
	for i := range h.Services {
		row := reflect.ValueOf(&h.Services[i]).Elem()
		for j := range row.NumField() {
			if v := row.Field(j); v.Kind() == reflect.Uint64 {
				v.SetUint(maxProtocolCount)
			}
		}
	}
	full, _ := json.Marshal(h)
	t.Logf("syntactic upper bound %d", len(full))
	if len(full) > MaxProtocolHealthBytes {
		t.Fatal("insufficient wire budget")
	}
	if _, err := DecodeProtocolHealth(append(bytes.Repeat([]byte{' '}, MaxProtocolHealthBytes), b...)); err == nil {
		t.Fatal("oversized report")
	}
	for _, pair := range [][2]string{
		{`"version":1`, `"version":1,"arbitrary":1`},
		{`"version":1`, `"version":1,"version":2`},
		{`"subscriptions":true`, `"subscriptions":null`},
		{`"readonly_tools":false`, `"readonly_tools":null`},
		{`"readonly_tools":false`, `"READONLY_TOOLS":false`},
		{`"resources_read":0`, `"resources_read":null`},
		{`"resources_read":0`, `"resources_read":0,"resources_read":1`},
		{`"resources_read":0`, `"uri":0`},
		{`"active":1`, `"active":-1`},
		{`"timed_out":0`, `"timed_out":null`},
		{`"record_errors":0`, `"record_errors":1.25`},
		{`"protocol":"redis"`, `"protocol":"redis","template":"private"`},
		{`"protocol":"redis"`, `"protocol":"custom"`},
		{`"negotiations":0,`, ""},
		{`"commands":4`, `"COMMANDS":4`},
	} {
		bad := strings.Replace(string(b), pair[0], pair[1], 1)
		if bad == string(b) {
			t.Fatalf("bad test case %s", pair[0])
		}
		if _, err := DecodeProtocolHealth([]byte(bad)); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatalf("bad field %s", pair[0])
		}
	}
}

func TestLocalModelsProtocolBounds(t *testing.T) {
	h := knownProtocolReport()
	for _, name := range LocalModelNames() {
		h.LocalModels = append(h.LocalModels, LocalModelHealth{Protocol: name, Enabled: true, Served: 1})
	}
	encoded, _ := json.Marshal(h)
	parsed, err := DecodeProtocolHealth(encoded)
	if err != nil || !reflect.DeepEqual(parsed, &h) {
		t.Fatal("model report failed", err)
	}
	clone := parsed.Clone()
	clone.LocalModels[0].Served++
	if parsed.LocalModels[0].Served != 1 {
		t.Fatal("mutable model counters")
	}
	for _, change := range [][2]string{
		{`"local_models":`, `"Local_models":`},
		{`"protocol":"dns"`, `"protocol":"postgresql"`},
		{`"enabled":true,"served":1`, `"enabled":false,"served":1`},
		{`"served":1`, `"served":null`},
		{`"served":1`, `"served":9007199254740992`},
		{`"served":1`, `"served":1,"raw":"hidden"`},
	} {
		if _, err := DecodeProtocolHealth(bytes.Replace(encoded, []byte(change[0]), []byte(change[1]), 1)); err == nil {
			t.Fatal("invalid model report accepted", change)
		}
	}
}

func TestProtocolHealthServiceBounds(t *testing.T) {
	h := knownProtocolReport()
	for name, alter := range map[string]func(*ProtocolHealth){
		"version":                    func(p *ProtocolHealth) { p.Version = 2 },
		"missing row":                func(p *ProtocolHealth) { p.Services = p.Services[:5] },
		"duplicate":                  func(p *ProtocolHealth) { p.Services[0] = p.Services[1] },
		"unsupported service":        func(p *ProtocolHealth) { p.Services[0].Protocol = "other" },
		"disabled but active":        func(p *ProtocolHealth) { p.Services[0].Enabled = false },
		"catalog with login":         func(p *ProtocolHealth) { p.Services[5].Recorded = 1 },
		"custom verb":                func(p *ProtocolHealth) { p.Services[1].Next = 1 },
		"catalog without navigation": func(p *ProtocolHealth) { p.Services[5].Navigation = false; p.Services[5].Next = 1 },
		"overlapping commands":       func(p *ProtocolHealth) { p.Services[4].Status = 3; p.Services[4].Help = 2 },
		"negotiation":                func(p *ProtocolHealth) { p.Services[5].Negotiations = 1 },
		"record count":               func(p *ProtocolHealth) { p.Services[0].RecordErrors = 5 },
		"mysql greeting":             func(p *ProtocolHealth) { p.Services[2].Queued = 3 },
		"session budget":             func(p *ProtocolHealth) { p.Services[2].Accepted = 64; p.Services[2].Active = 61 },
		"command budget":             func(p *ProtocolHealth) { p.Services[2].Commands = 65 },
		"counter range":              func(p *ProtocolHealth) { p.Services[2].Rejected = 1 << 63 },
		"mcp undeclared":             func(p *ProtocolHealth) { p.MCP.Counters["client"] = 1 },
		"mcp unbounded":              func(p *ProtocolHealth) { p.MCP.Counters["rpc_errors"] = 1 << 53 },
		"mcp version":                func(p *ProtocolHealth) { p.MCP.ReadonlyVersion = "custom" },
		"mcp tools":                  func(p *ProtocolHealth) { p.MCP.ReadonlyTools = true },
		"mcp limit":                  func(p *ProtocolHealth) { p.MCP.Counters["feed_limit"] = 9 },
		"mcp active":                 func(p *ProtocolHealth) { p.MCP.Counters["readonly_reads_active"] = 1 },
		"subscription budget":        func(p *ProtocolHealth) { p.MCP.Counters["subscriptions"] = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			x := h.Clone()
			alter(&x)
			if x.Valid() {
				t.Fatal("accepted invalid report")
			}
		})
	}
	h.Services[2].Commands = 0
	h.Services[2].Recorded = 1
	h.Services[2].Refused = 1
	if !h.Valid() {
		t.Fatal("one MySQL greeting without commands is valid")
	}
	disabled := ProtocolHealth{Version: 1, MCP: MCPHealth{Counters: map[string]uint64{}}, Services: EmptyProtocolServices()}
	b, _ := json.Marshal(disabled)
	if _, err := DecodeProtocolHealth(b); err != nil {
		t.Fatal(err)
	}
}
