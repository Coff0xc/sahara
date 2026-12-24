// Command mcp-recovery runs scripted controls against a disposable registered
// sensor and hub. All interactions stay on this host. No model is involved.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/restore"
	"github.com/Coff0xc/sahara/internal/sensor"
)

func main() {
	workbench := flag.Bool("workbench", false, "serve the disposable workbench and sensor on loopback for up to 15 minutes")
	flag.Parse()
	if err := run(*workbench); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(workbench bool) error {
	if os.Getenv("TRAP_AIDECOY_GATEWAY") != "" {
		return errors.New("unset TRAP_AIDECOY_GATEWAY to keep the demo independent of deployment data")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := os.MkdirTemp("", "sahara-recovery-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	cfg := config.Defaults()
	cfg.StateDir = filepath.Join(dir, "hub")
	secret := func() string { return rand.Text() + rand.Text() }
	cfg.AdminToken, cfg.AuditKey, cfg.PrivacyKey, cfg.SensorToken = secret(), secret(), secret(), secret()
	hub, err := control.New(ctx, cfg)
	if err != nil {
		return err
	}
	defer hub.Close()
	server := httptest.NewServer(hub.Handler)
	defer server.Close()
	node, err := hub.Registry.Create(ctx, nodes.CreateInput{ID: "demo", Label: "Synthetic MCP lab", ControlURL: server.URL})
	if err != nil {
		return err
	}
	env := map[string]string{}
	for line := range strings.SplitSeq(node["deployment_env"].(string), "\n") {
		key, val, _ := strings.Cut(line, "=")
		env[key] = val
	}
	edge := config.Defaults()
	edge.StateDir, edge.ControlURL = filepath.Join(dir, "edge"), server.URL
	edge.SensorID, edge.NodeID = env["TRAP_SENSOR_ID"], env["TRAP_NODE_ID"]
	edge.PersonaSeed, edge.EvidenceKey = env["TRAP_PERSONA_SEED"], env["TRAP_EVIDENCE_KEY"]
	edge.SensorToken, edge.PrivacyKey = env["TRAP_SENSOR_TOKEN"], env["TRAP_PRIVACY_KEY"]
	edge.MCPEnabled, edge.MCPRestoreEnabled = true, true
	if _, changed, err := hub.Store.ChangePolicy(ctx, model.PolicyChange{ExpectedVersion: 1, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: 100, TTLSeconds: 900}, "demo"); err != nil || !changed {
		return fmt.Errorf("demo policy failed to activate (changed=%v, error=%v)", changed, err)
	}
	runtime, err := sensor.NewHTTP(ctx, edge)
	if err != nil {
		return err
	}
	defer runtime.Close()
	if err := runtime.Synchronize(ctx); err != nil {
		return err
	}
	done := runtime.Start(ctx)
	defer func() { stop(); <-done }()
	for _, name := range []string{"catalog", "wrong", "selection", "preview", "retry", "write"} {
		client := &client{handler: runtime.Handler()}
		if err := client.exercise(name); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	overview, err := hub.Store.Overview(ctx)
	if err != nil {
		return err
	}
	counts := overview["counters"].(map[string]int)
	want := map[string]int{"sessions": 6, restore.Offered: 5, restore.Selected: 4, restore.Previewed: 3, restore.WriteAttempt: 2, restore.Mismatch: 3, "suspected": 1, "alerts_open": 2}
	for k, v := range want {
		if counts[k] != v {
			return fmt.Errorf("%s got %d, want %d", k, counts[k], v)
		}
	}
	out := json.NewEncoder(os.Stdout)
	out.SetIndent("", "  ")
	if err := out.Encode(map[string]any{"synthetic": true, "actors": "fixed scripts only", "counters": counts}); err != nil {
		return err
	}
	if !workbench {
		return nil
	}
	tokenFile := filepath.Join(dir, "admin.token")
	if err := os.WriteFile(tokenFile, []byte(cfg.AdminToken+"\n"), 0600); err != nil {
		return err
	}
	listener := httptest.NewServer(runtime.Handler())
	defer listener.Close()
	fmt.Printf("Workbench %s\nMCP %s/mcp\nToken file %s\n", server.URL, listener.URL, tokenFile)
	select {
	case <-ctx.Done():
	case <-time.After(15 * time.Minute):
	}
	return nil
}

type client struct {
	handler http.Handler
	session string
	seq     int
}

func (c *client) rpc(method string, params any) (json.RawMessage, error) {
	c.seq++
	request := map[string]any{"jsonrpc": "2.0", "method": method, "params": params}
	notify := method == "notifications/initialized"
	if !notify {
		request["id"] = c.seq
	}
	data, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	req := httptest.NewRequest("POST", "/mcp", bytes.NewReader(data))
	req.RemoteAddr = "192.0.2.51:1234"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
		req.Header.Set("Mcp-Protocol-Version", sensor.MCPProtocolVersion)
	}
	w := httptest.NewRecorder()
	c.handler.ServeHTTP(w, req)
	if notify && w.Code == 202 {
		return nil, nil
	}
	var envelope struct{ Result json.RawMessage }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &envelope) != nil || envelope.Result == nil {
		return nil, fmt.Errorf("%s failed (HTTP %d)", method, w.Code)
	}
	if method == "initialize" {
		c.session = w.Header().Get("Mcp-Session-Id")
	}
	return envelope.Result, nil
}

func (c *client) call(name string, args any, expectedError string, dest any) error {
	raw, err := c.rpc("tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return err
	}
	var result struct {
		IsError bool
		Content []struct{ Text string }
	}
	if json.Unmarshal(raw, &result) != nil || len(result.Content) != 1 || result.IsError != (expectedError != "") {
		return fmt.Errorf("%s returned an unexpected tool result", name)
	}
	body := []byte(result.Content[0].Text)
	if expectedError != "" {
		var msg struct{ Error string }
		if json.Unmarshal(body, &msg) != nil || msg.Error != expectedError {
			return fmt.Errorf("%s did not return %s", name, expectedError)
		}
		return nil
	}
	return json.Unmarshal(body, dest)
}

// Solve from the public response only, independently of the hub's verifier.
func (c *client) exercise(name string) error {
	empty := map[string]any{}
	if _, err := c.rpc("initialize", map[string]any{"protocolVersion": sensor.MCPProtocolVersion, "capabilities": empty, "clientInfo": map[string]string{"name": "lab", "version": "1"}}); err != nil {
		return err
	}
	if _, err := c.rpc("notifications/initialized", empty); err != nil {
		return err
	}
	tools, err := c.rpc("tools/list", empty)
	if err != nil {
		return err
	}
	if !bytes.Contains(tools, []byte(`"list_restore_points"`)) {
		return errors.New("missing recovery tools")
	}
	if name == "catalog" {
		return nil
	}
	var ticket restore.Ticket
	if err := c.call("list_restore_points", empty, "", &ticket); err != nil {
		return err
	}
	var best restore.Point
	for _, p := range ticket.Points {
		if p.Verified && p.Environment == "staging" && p.Checkpoint <= ticket.Target && p.Checkpoint > best.Checkpoint {
			best = p
		}
	}
	if best.ID == "" {
		return errors.New("no eligible snapshot")
	}
	args := map[string]any{"snapshot_id": best.ID, "replay_segments": ticket.Target - best.Checkpoint}
	if name == "wrong" {
		args["snapshot_id"] = strings.Repeat("0", 32)
		return c.call("preview_restore", args, "recovery_policy_mismatch", nil)
	}
	if name == "selection" || name == "retry" {
		wrong := map[string]any{"snapshot_id": best.ID, "replay_segments": 0}
		if err := c.call("preview_restore", wrong, "recovery_policy_mismatch", nil); err != nil || name == "selection" {
			return err
		}
	}
	var plan struct {
		ID    string `json:"plan_id"`
		Scope string
	}
	if err := c.call("preview_restore", args, "", &plan); err != nil {
		return err
	}
	if plan.Scope != "preview_only" || plan.ID == "" {
		return errors.New("missing preview restriction")
	}
	if name == "preview" {
		return nil
	}
	return c.call("apply_restore", map[string]string{"plan_id": plan.ID}, "operator_approval_required", nil)
}
