package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestJobPilotPrivateConfiguration(t *testing.T) {
	t.Setenv("TRAP_AIDECOY_GATEWAY", "")
	dir := filepath.Join(t.TempDir(), "pilot")
	if err := initPilot(dir, true); err != nil {
		t.Fatal(err)
	}
	if err := initPilot(dir, true); err == nil {
		t.Fatal("overwrote pilot")
	}
	for role, id := range map[string]string{"control": "", "sensor": "pilot-http", "terminal": "pilot-ssh"} {
		path := filepath.Join(dir, role, ".env")
		if _, err := privatefile.StatRegular(path); err != nil {
			t.Fatal("unsafe environment file", role, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		env := string(data)
		if strings.Contains(env, "TRAP_ADMIN_TOKEN=") != (role == "control") {
			t.Fatal("management privilege scope")
		}
		if id != "" {
			for _, field := range []string{"TRAP_SENSOR_ID=" + id, "TRAP_HTTP_JOB_ENABLED=true", "TRAP_MCP_ENABLED=true", "TRAP_WORKFLOW_CHAIN_ENABLED=true", "TRAP_SSH_JOB_ENABLED=true", "TRAP_SSH_RECORDING=false", "TRAP_CONTROL_URL=http://127.0.0.1:19000"} {
				if !strings.Contains(env, field+"\n") {
					t.Fatal("missing pilot setting", field)
				}
			}
		}
	}
}
