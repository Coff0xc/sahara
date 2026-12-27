// Command workflow-init provisions a fresh single-host pilot, without opening
// any ports or passing the admin token to a sensor.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func main() {
	chain := flag.Bool("chain", false, "enable HTTP, SSH and MCP handoffs on loopback")
	flag.Parse()
	if flag.NArg() != 1 || flag.Arg(0) == "" {
		fmt.Fprintln(os.Stderr, "usage: workflow-init [-chain] NEW_STATE_DIRECTORY")
		os.Exit(2)
	}
	if err := initPilot(flag.Arg(0), *chain); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Local pilot created. Admin credentials are in control/.env. Policy expires in one hour.")
}

func initPilot(dir string, chain bool) error {
	if os.Getenv("TRAP_AIDECOY_GATEWAY") != "" {
		return errors.New("unset TRAP_AIDECOY_GATEWAY before initializing a new pilot")
	}
	if err := privatefile.Mkdir(dir); err != nil {
		return err
	}
	for _, role := range []string{"control", "sensor", "terminal"} {
		if err := privatefile.Mkdir(filepath.Join(dir, role)); err != nil {
			return err
		}
	}
	write := func(role, doc string) error {
		return privatefile.WriteExclusive(filepath.Join(dir, role, ".env"), []byte(doc))
	}
	secret := func() string { return rand.Text() + rand.Text() }
	cfg := config.Defaults()
	cfg.AdminToken, cfg.ApproverToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey = secret(), secret(), secret(), secret(), secret()
	cfg.StateDir = filepath.Join(dir, "control", "data")
	if err := write("control", fmt.Sprintf("TRAP_ADMIN_TOKEN=%s\nTRAP_APPROVER_TOKEN=%s\nTRAP_SENSOR_TOKEN=%s\nTRAP_PRIVACY_KEY=%s\nTRAP_AUDIT_KEY=%s\nTRAP_ALLOW_LEGACY_SENSORS=false\n", cfg.AdminToken, cfg.ApproverToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey)); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub, err := control.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer hub.Close()
	node, err := hub.Registry.Create(ctx, nodes.CreateInput{ID: "pilot", Label: "Loopback pilot", ControlURL: "http://127.0.0.1:19000"})
	if err != nil {
		return err
	}
	doc := strings.NewReplacer("TRAP_HTTP_JOB_ENABLED=false", "TRAP_HTTP_JOB_ENABLED=true", "TRAP_SSH_JOB_ENABLED=false", "TRAP_SSH_JOB_ENABLED=true", "TRAP_SSH_PORT=2222", "TRAP_SSH_PORT=12222", "TRAP_HTTP_PORT=8080", "TRAP_HTTP_PORT=18080", "TRAP_SSH_RECORDING=true", "TRAP_SSH_RECORDING=false").Replace(node["deployment_env"].(string))
	if chain {
		doc = strings.Replace(doc, "TRAP_MCP_ENABLED=false", "TRAP_MCP_ENABLED=true", 1) +
			"TRAP_WORKFLOW_CHAIN_ENABLED=true\nTRAP_WORKFLOW_SSH_ADDRESS=127.0.0.1:12222\nTRAP_WORKFLOW_MCP_URL=http://127.0.0.1:18080/mcp\n"
	}
	if err := write("sensor", doc); err != nil {
		return err
	}
	if err := write("terminal", strings.Replace(doc, "TRAP_SENSOR_ID=pilot-http", "TRAP_SENSOR_ID=pilot-ssh", 1)); err != nil {
		return err
	}
	_, changed, err := hub.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 3600}, "pilot")
	if err != nil || !changed {
		return fmt.Errorf("pilot policy unavailable (changed=%t, err=%v)", changed, err)
	}
	return nil
}
