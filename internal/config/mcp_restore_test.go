package config

import (
	"strings"
	"testing"
)

func TestMCPRestoreOptIn(t *testing.T) {
	c := Defaults()
	if c.MCPRestoreEnabled {
		t.Fatal("recovery must be opt-in")
	}
	if err := applyEnvironment(&c, map[string]string{"TRAP_MCP_RESTORE_ENABLED": "yes-please"}); err == nil {
		t.Fatal("invalid flag")
	}
	if err := applyEnvironment(&c, map[string]string{"TRAP_MCP_RESTORE_ENABLED": "true"}); err != nil || !c.MCPRestoreEnabled {
		t.Fatal(err)
	}
	if c.Validate() == nil {
		t.Fatal("missing registered node")
	}
	c.NodeID, c.SensorID, c.PersonaSeed = "demo", "demo-http", strings.Repeat("1", 64)
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
