package sensor

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestEnvironmentSubmission(t *testing.T) {
	const resource = "factory-production-output"
	fields := func(extra string) map[string]json.RawMessage {
		t.Helper()
		var m map[string]json.RawMessage
		if err := json.Unmarshal([]byte(`{"workspace_version":"v","action":"create","request_id":"test","quantity":1`+extra+`}`), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	const pair = `,"self_language":"mismatch","self_time":"unknown"`
	cmd, ok := decodeBusinessPost(fields(pair), resource)
	if !ok {
		t.Fatal("HTTP declaration rejected")
	}
	if _, ok := decodeBusinessCommand(fields(pair), resource); ok {
		t.Fatal("MCP accepted HTTP-only declaration")
	}
	standard, ok := decodeBusinessPost(fields(""), resource)
	if !ok {
		t.Fatal("ordinary command rejected")
	}
	wire, _ := json.Marshal(cmd.Command)
	base, _ := json.Marshal(standard.Command)
	if string(wire) != string(base) || strings.Contains(string(wire), "self_") {
		t.Fatal("consent entered ledger command")
	}
	result := bizsim.Result{Resource: resource, Status: 200, Code: "ok", Record: &bizsim.Record{ID: "BIZ-0001"}}
	if flow := businessWithEnvironment(cmd, result); flow.SelfLanguage != "mismatch" || flow.SelfTime != "unknown" {
		t.Fatal("lost opt-in")
	}
	if flow := businessWithEnvironment(standard, result); flow.SelfLanguage != "" || flow.SelfTime != "" {
		t.Fatal("default opt-in")
	}
	result.Replayed = true
	if flow := businessWithEnvironment(cmd, result); flow.SelfLanguage != "" || flow.SelfTime != "" {
		t.Fatal("replayed opt-in")
	}
	result.Replayed = false
	result.Status, result.Code = 409, "state_conflict"
	if flow := businessWithEnvironment(cmd, result); flow.SelfLanguage != "" || flow.SelfTime != "" {
		t.Fatal("attached to rejection")
	}
	for _, extra := range []string{
		`,"self_language":"match"`,
		`,"self_time":"match"`,
		`,"self_language":"","self_time":""`,
		`,"self_language":"zh","self_time":"match"`,
		`,"self_language":"match","self_time":"Etc/UTC"`,
		`,"self_language":"match","self_time":null`,
	} {
		if _, ok := decodeBusinessPost(fields(extra), resource); ok {
			t.Fatal("malformed declaration accepted")
		}
	}
	workspace := fields(pair)
	workspace["action"] = json.RawMessage(`"workspace_create"`)
	delete(workspace, "request_id")
	delete(workspace, "quantity")
	if _, ok := decodeBusinessPost(workspace, resource); ok {
		t.Fatal("declaration on workspace action")
	}
}
