package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
)

func setupMCPArgs(root string, s localSite) []string {
	return []string{"--site", root, "--node-id", s.NodeID, "--control-port", strconv.Itoa(s.Control),
		"--http-port", strconv.Itoa(s.HTTP), "--ssh-port", strconv.Itoa(s.SSH)}
}

func checkSetupMCP(t *testing.T, root string, s localSite, enabled bool) {
	t.Helper()
	if actual, err := readLocalSite(root); err != nil || actual != s {
		t.Fatal("unexpected local site manifest")
	}
	for _, role := range localRoles {
		cfg, err := s.roleConfig(root, role)
		if err != nil || cfg.MCPEnabled != (enabled && role == "sensor") || cfg.MCPRestoreEnabled || cfg.HTTPJobEnabled || cfg.SSHJobEnabled ||
			cfg.ControlURL != "http://"+s.address("control") {
			t.Fatalf("unexpected local %s profile", role)
		}
	}
}

func TestSetupMCPSelection(t *testing.T) {
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(key, "")
	}
	t.Setenv("TRAP_MCP_ENABLED", "true")
	t.Setenv("TRAP_MCP_RESTORE_ENABLED", "true")
	t.Setenv("SAHARA_BIND", "ignored")
	s := wizardSite(t)
	for _, c := range []struct {
		name    string
		flags   []string
		enabled bool
	}{
		{"default", nil, false}, {"explicit off", []string{"--enable-mcp=false"}, false},
		{"interactive", []string{"--interactive", "--enable-mcp"}, true},
		{"json", []string{"--enable-mcp=true", "--json"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := wizardTestRoot(t)
			var out, prompt bytes.Buffer
			args := append(setupMCPArgs(root, s), c.flags...)
			if err := runSetup(t.Context(), args, strings.NewReader("\n\n\n\n\nyes\n"), &out, &prompt); err != nil {
				t.Fatal(err)
			}
			checkSetupMCP(t, root, s, c.enabled)
			switch c.name {
			case "interactive":
				for _, path := range []string{"/mcp/readonly", "/mcp\n"} {
					if !strings.Contains(out.String(), "http://"+s.address("sensor")+path) || !strings.Contains(prompt.String(), "http://"+s.address("sensor")+path) {
						t.Fatal("missing local endpoint guidance")
					}
				}
			case "json":
				raw, _ := json.Marshal(s)
				if !bytes.Equal(bytes.TrimSpace(out.Bytes()), raw) {
					t.Fatal("setup JSON format changed")
				}
			default:
				if strings.Contains(out.String(), "/mcp") {
					t.Fatal("disabled endpoint advertised")
				}
			}
			if err := runSetup(t.Context(), append(setupMCPArgs(root, s), "--enable-mcp"), nil, io.Discard, io.Discard); err == nil {
				t.Fatal("existing site accepted")
			}
			checkSetupMCP(t, root, s, c.enabled)
		})
	}
	for _, flags := range [][]string{{"--enable-mcp=maybe"}, {"--enable-mcp", "--enable-mcp=false"}, {"--enable-mcp", "--interactive"}} {
		root := wizardTestRoot(t)
		if err := runSetup(t.Context(), append(setupMCPArgs(root, s), flags...), strings.NewReader("\n\n\n\n\nno\n"), io.Discard, io.Discard); err == nil {
			t.Fatal("bad or canceled input accepted")
		}
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("canceled site left files")
		}
	}
	root, prior := testLocalSite(t)
	path := filepath.Join(root, "sensor", ".env")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	bad := bytes.Replace(data, []byte("TRAP_MCP_ENABLED=false"), []byte("TRAP_MCP_ENABLED=invalid"), 1)
	if bytes.Equal(bad, data) || os.WriteFile(path, bad, 0600) != nil {
		t.Fatal("unable to set invalid synthetic configuration")
	}
	if _, err := prior.roleConfig(root, "sensor"); err == nil {
		t.Fatal("malformed sensor switch accepted")
	}
	testDoctor(t, root, false)
}

func TestWizardMCPSelection(t *testing.T) {
	w := wizardFixture(t)
	s := wizardSite(t)
	makeBody := func(action, extra string) []byte {
		b := wizardBody(t, action, s)
		return append(b[:len(b)-1], ","+extra+"}"...)
	}
	for _, extra := range []string{`"enable_mcp":null`, `"enable_mcp":"true"`, `"Enable_MCP":true`, `"enable_mcp":true,"enable_mcp":false`, `"mcp_port":8888`} {
		wizardResponse(t, w, wizardPOST(w, makeBody("create", extra)), 400)
	}
	check := makeBody("check", `"enable_mcp":true`)
	wizardResponse(t, w, wizardPOST(w, check), 200)
	if _, err := os.Stat(w.root); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preflight wrote a site")
	}
	body := makeBody("create", `"enable_mcp":false`)
	req := wizardPOST(w, body)
	req.Body = io.NopCloser(bytes.NewReader(bytes.Replace(body, []byte("false"), []byte("true"), 1)))
	wizardResponse(t, w, req, 403)
	wizardResponse(t, w, wizardPOST(w, makeBody("create", `"enable_mcp":true`)), 201)
	checkSetupMCP(t, w.root, s, true)
}

// The public catalog exercise sends no credentials. A separate read-only
// check verifies its counters with the newly created local test center.
func TestSetupMCPExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("real three-process MCP setup")
	}
	if (os.Getenv("SAHARA_TEST_SITE_EXECUTABLE") == "") != (os.Getenv("SAHARA_TEST_SITE_SHA256") == "") {
		t.Fatal("supply both candidate program and digest")
	}
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(key, "")
	}
	binary := testSiteExecutable(t)
	work := siteSnapshotFolder(t)
	env := []string{"TEMP=" + work, "TMP=" + work, "TMPDIR=" + work, "HOME=" + work, "USERPROFILE=" + work}
	for _, name := range []string{"SYSTEMROOT", "WINDIR", "PATH", "PATHEXT", "COMSPEC", "LANG", "LC_ALL"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	run := func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, args...)
		configureSiteCommand(cmd)
		cmd.Dir, cmd.Env, cmd.Stderr = work, env, io.Discard
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("isolated CLI failed during %s", args[0])
		}
		return out
	}
	for _, enabled := range []bool{false, true} {
		s := wizardSite(t)
		root := filepath.Join(work, "site-"+strconv.FormatBool(enabled))
		args := append([]string{"setup"}, setupMCPArgs(root, s)...)
		if enabled {
			args = append(args, "--enable-mcp")
		}
		var manifest localSite
		if json.Unmarshal(run(append(args, "--json")...), &manifest) != nil || manifest != s {
			t.Fatal("invalid candidate setup")
		}
		exercise := func(root string, restarted bool) {
			t.Helper()
			checkSetupMCP(t, root, s, enabled)
			run("doctor", "--site", root, "--json")
			sup := localSupervisor{root: root, executable: binary}
			checked := false
			sup.exercise = func(ctx context.Context) error {
				var state siteRuntimeStatus
				if len(sup.children) != 3 || json.Unmarshal(run("status", "--site", root, "--json"), &state) != nil || !state.Ready || len(state.Roles) != 3 {
					t.Fatal("candidate did not confirm the three local roles")
				}
				exerciseSetupMCP(t, ctx, s, enabled, restarted)
				if enabled && !restarted {
					checkSetupMCPReport(t, ctx, s, root)
				}
				checked = true
				return nil
			}
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			if err := sup.run(ctx, io.Discard); err != nil || ctx.Err() != nil || !checked {
				t.Fatal("candidate lifecycle failed", err)
			}
			waitSiteStopped(t, root, s)
			run("doctor", "--site", root, "--json")
			run("verify-audit", "--site", root)
			if enabled {
				db, err := openVerificationDatabase(filepath.Join(root, "control", "control.db"))
				if err != nil {
					t.Fatal("cannot check synthetic event count")
				}
				defer db.Close()
				var n int
				err = db.QueryRow("SELECT count(*) FROM events e JOIN sessions s ON e.session_id=s.id JOIN event_evidence v ON v.event_id=e.id WHERE s.transport='http' AND s.sensor_id=? AND length(v.sealed)>0", s.NodeID+"-http").Scan(&n)
				if err != nil || n != 3 {
					t.Fatalf("wanted three persisted synthetic observations, got %d", n)
				}
			}
		}
		exercise(root, false)
		if !enabled {
			continue
		}
		key := filepath.Join(siteSnapshotFolder(t), "site.key")
		archive := filepath.Join(siteSnapshotFolder(t), "local.tar.age")
		restore := filepath.Join(work, "restored")
		run("site-snapshot", "keygen", "--key", key)
		run("site-snapshot", "create", "--site", root, "--key", key, "--output", archive)
		run("site-snapshot", "verify", "--input", archive, "--key", key)
		run("site-snapshot", "restore", "--input", archive, "--key", key, "--restore-to", restore, "--accept-identity-rollback")
		exercise(restore, true)
	}
	t.Log("verified default off, opt-in read-only catalog, center counters, three encrypted observations and isolated snapshot restart")
}

func checkSetupMCPReport(t *testing.T, parent context.Context, s localSite, root string) {
	t.Helper()
	cfg, err := s.roleConfig(root, "control")
	if err != nil || cfg.ControlURL != "http://"+s.address("control") || cfg.AdminToken == "" {
		t.Fatal("isolated local control profile required")
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	client := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	// Wait for a new negotiated heartbeat. A sample from before the
	// discovery request cannot prove that the three events were observed.
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			t.Fatal("no fresh protocol sample for the local node")
		case <-time.After(time.Second):
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", cfg.ControlURL+"/api/v1/health", nil)
		req.Header.Set("Authorization", "Bearer "+cfg.AdminToken)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal("local health check failed")
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 128<<10))
		response.Body.Close()
		var report struct {
			Readings struct {
				Nodes map[string]struct {
					Protocols struct {
						State   string
						Summary *model.ProtocolHealth
					} `json:"protocol_health"`
				}
			}
		}
		if response.StatusCode != 200 || err != nil || json.Unmarshal(data, &report) != nil {
			t.Fatal("unexpected local control health response")
		}
		sample := report.Readings.Nodes[s.NodeID].Protocols
		if sample.State != "fresh" || sample.Summary == nil {
			continue
		}
		m := sample.Summary.MCP
		if !sample.Summary.Valid() || !m.Enabled || m.ReadonlyTools || m.ProtocolVersion != "2025-11-25" || m.ReadonlyVersion != "2026-07-28" {
			t.Fatal("incorrect capabilities in control health")
		}
		if m.Counters["recorded"] == 3 && m.Counters["discover"] == 1 && m.Counters["resources_list"] == 1 && m.Counters["resources_read"] == 1 && m.Counters["tools_call"] == 0 {
			return
		}
	}
	t.Fatal("control health did not receive the completed counters")
}

func exerciseSetupMCP(t *testing.T, ctx context.Context, s localSite, enabled, restarted bool) {
	t.Helper()
	exerciseSetupMCPOver(t, ctx, s.sensorOrigin(false), &http.Transport{Proxy: nil, DisableKeepAlives: true}, enabled, restarted)
}

func exerciseSetupMCPOver(t *testing.T, ctx context.Context, base string, transport *http.Transport, enabled, restarted bool) {
	t.Helper()
	const version = "2026-07-28"
	client := http.Client{Timeout: 10 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	exchange := func(req *http.Request) (int, []byte) {
		t.Helper()
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal("isolated HTTP call failed")
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
		if err != nil || len(raw) > 65536 || resp.Header.Get("Mcp-Session-Id") != "" || resp.StatusCode >= 300 && resp.StatusCode < 400 {
			t.Fatal("unexpected response from local service")
		}
		return resp.StatusCode, raw
	}
	health := func(after bool) {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, "GET", base+"/_sensor/healthz", nil)
		code, raw := exchange(req)
		var report struct {
			Status   string            `json:"status"`
			MCP      map[string]uint64 `json:"mcp"`
			Readonly *struct {
				Path    string `json:"path"`
				Version string `json:"protocol_version"`
				Only    bool   `json:"read_only"`
				Tools   bool   `json:"tools"`
			} `json:"mcp_readonly"`
		}
		if code != 200 || json.Unmarshal(raw, &report) != nil || report.Status != "ok" || (report.Readonly != nil) != enabled || (report.MCP != nil) != enabled {
			t.Fatal("unexpected local MCP status")
		}
		if !enabled {
			return
		}
		if report.Readonly.Path != "/mcp/readonly" || report.Readonly.Version != version || !report.Readonly.Only || report.Readonly.Tools {
			t.Fatal("incorrect catalog capabilities")
		}
		var completed uint64
		if after {
			completed = 1
		}
		for name, want := range map[string]uint64{"discover": completed, "resources_list": completed, "resources_read": completed, "recorded": 3 * completed, "readonly_accepted": 3 * completed, "tools_call": 0, "sessions": 0, "record_errors": 0, "queued": 0} {
			if actual, ok := report.MCP[name]; !ok || actual != want {
				t.Fatalf("unexpected count for %s", name)
			}
		}
	}
	health(false)
	if restarted {
		return
	}
	var release string
	for i, method := range []string{"server/discover", "resources/list", "resources/read"} {
		params := map[string]any{"_meta": map[string]any{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientCapabilities": map[string]any{}}}
		if release != "" {
			params["uri"] = release
		}
		body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "id": i + 1, "params": params})
		req, _ := http.NewRequestWithContext(ctx, "POST", base+"/mcp/readonly", bytes.NewReader(body))
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Mcp-Protocol-Version", version)
		req.Header.Set("Mcp-Method", method)
		if release != "" {
			req.Header.Set("Mcp-Name", release)
		}
		code, raw := exchange(req)
		var rpc struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      int             `json:"id"`
			Error   json.RawMessage `json:"error"`
			Result  struct {
				ResultType        string
				SupportedVersions []string
				Capabilities      map[string]json.RawMessage
				Resources         []struct{ URI string }
				Contents          []struct{ URI, Text string }
			}
		}
		err := json.Unmarshal(raw, &rpc)
		if !enabled {
			if code >= 500 || rpc.JSONRPC != "" || bytes.Contains(raw, []byte("supportedVersions")) {
				t.Fatal("unexpected discovery behavior on a default site")
			}
			health(false)
			return
		}
		if code != 200 || err != nil || rpc.JSONRPC != "2.0" || rpc.ID != i+1 || rpc.Error != nil || rpc.Result.ResultType != "complete" {
			t.Fatalf("unexpected result for %s (%d)", method, code)
		}
		result := rpc.Result
		switch i {
		case 0:
			if len(result.SupportedVersions) != 1 || result.SupportedVersions[0] != version || result.Capabilities["tools"] != nil || result.Capabilities["resources"] == nil || result.Capabilities["prompts"] == nil {
				t.Fatal("invalid discovery")
			}
		case 1:
			if len(result.Resources) != 2 || result.Resources[0].URI != "ops://staging/release" {
				t.Fatal("unexpected resource catalog")
			}
			release = result.Resources[0].URI
		case 2:
			var doc struct{ Environment, Build string }
			if len(result.Contents) != 1 || result.Contents[0].URI != release || json.Unmarshal([]byte(result.Contents[0].Text), &doc) != nil || doc.Environment != "staging" || doc.Build == "" {
				t.Fatal("unexpected synthetic resource")
			}
		}
	}
	health(true)
}
