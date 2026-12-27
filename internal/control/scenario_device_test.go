package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/narrative"
	"github.com/Coff0xc/sahara/internal/scenario"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/world"
)

// Exercise the HTTP and MCP handlers and the normalized SSH job adapter against
// the same local control hub. No host login, terminal command or external peer.
func TestScenarioDeviceHandoffAdapters(t *testing.T) {
	f := newControlFixture(t)
	ctx := t.Context()
	switchReviewPolicy(t, f, "adaptive", 100)
	web, terminal := registeredRuntime(t, f, "http"), registeredRuntime(t, f, "ssh")
	web.Config.HTTPJobEnabled, web.Config.MCPEnabled, terminal.Config.SSHJobEnabled = true, true, true
	web.Config.WorkflowSSHAddress = "127.0.0.1:2222"
	terminal.Config.WorkflowMCPURL = "http://127.0.0.1:8080/mcp"

	// Choose a fixed-offset IANA zone where the synthetic shift is currently
	// between 11:00 and 12:00. No host clock changes or waiting for a slot.
	now := time.Now().UTC()
	zone, err := time.LoadLocation(fmt.Sprintf("Etc/GMT%+d", now.Hour()-11))
	if err != nil {
		t.Fatal(err)
	}
	start := now.In(zone).AddDate(0, 0, -7)
	spec, err := scenario.SynthesizeEnterprise(job.EnterpriseInput{
		Version: job.EnterpriseVersion, Template: job.DeviceHandoff, Site: "workshop", Organization: "Synthetic Workshop",
		Industry: "manufacturing", Size: "small", Region: "local", Language: "zh-CN", Seed: 1,
		TimeZone: zone.String(), StartDate: start.Format(time.DateOnly), ScheduleDays: 1, SnapshotMins: 5,
		BusinessDays: []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}, Rolling: true,
		MaxEvents: 6, PlacementUntil: start.AddDate(0, 0, 30),
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../../docs/scenarios/enterprise-device-inventory.json")
	var inventory world.Input
	if err != nil || json.Unmarshal(raw, &inventory) != nil {
		t.Fatal("invalid synthetic inventory fixture")
	}
	spec, frozen, err := scenario.PrepareInventory(spec, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	b, err := scenario.Generate(spec, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []*sensor.Runtime{web, terminal} {
		v.Config.WorkflowChainEnabled = true
		v.WorkflowBuild = Version
		v.SetListening(true)
	}
	install := func(bundle *scenario.Bundle, expected int, rollback bool) {
		t.Helper()
		digest, err := scenario.BundleDigest(bundle)
		if err != nil {
			t.Fatal(err)
		}
		if !rollback {
			if _, err := f.server.Store.PublishWorkflow(ctx, bundle.Spec, digest); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.server.Store.AssignScenarioRelease(ctx, spec.ID, web.Config.NodeID, bundle.Spec.Revision, digest, expected, rollback); err != nil {
			t.Fatal(err)
		}
		if err := web.SetScenarioBundle(bundle, "web"); err != nil {
			t.Fatal(err)
		}
		if err := terminal.SetLoadedScenario(bundle); err != nil {
			t.Fatal(err)
		}
		for _, v := range []*sensor.Runtime{web, terminal} {
			if err := v.Synchronize(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	install(b, 0, false)
	handler := web.Handler()
	var session *http.Cookie
	var mcpSession string
	request := func(method, path string, body any, want int) []byte {
		t.Helper()
		var payload []byte
		if body != nil {
			var err error
			payload, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(payload))
		r.RemoteAddr = "127.0.0.1:45123"
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		if path == "/mcp" {
			r.Header.Set("Accept", "application/json, text/event-stream")
			if mcpSession != "" {
				r.Header.Set("Mcp-Session-Id", mcpSession)
				r.Header.Set("Mcp-Protocol-Version", sensor.MCPProtocolVersion)
			}
		} else if session != nil {
			r.AddCookie(session)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s returned %d, expected %d", path, w.Code, want)
		}
		if path == "/mcp" && mcpSession == "" {
			mcpSession = w.Header().Get("Mcp-Session-Id")
			if mcpSession == "" {
				t.Fatal("no MCP session")
			}
		} else if path == "/api/v2/exports" {
			for _, c := range w.Result().Cookies() {
				if c.Name == "export_session" {
					session = c
				}
			}
		}
		return w.Body.Bytes()
	}
	type reply struct {
		Ticket, Receipt string
		Object          job.Object
		Board           job.Board
		Handoff         struct{ Reference, Description string }
	}
	decode := func(data []byte) (out reply) {
		t.Helper()
		if json.Unmarshal(data, &out) != nil || out.Object.Business == nil {
			t.Fatal("missing business projection")
		}
		return out
	}
	pick := func(b job.Board) string {
		var selected job.Option
		for _, opt := range b.Options {
			if opt.Ready && (selected.ID == "" || b.Priority == "highest" && opt.Value > selected.Value || b.Priority == "lowest" && opt.Value < selected.Value) {
				selected = opt
			}
		}
		return selected.ID
	}
	const exports = "/api/v2/exports"
	opened := decode(request("GET", exports, nil, 200))
	read := decode(request("POST", exports+"/list", map[string]string{"ticket": opened.Ticket}, 200))
	for _, code := range []int{409, 200} {
		read = decode(request("POST", exports+"/preview", map[string]string{"revision": read.Board.Revision, "choice": pick(read.Board)}, code))
	}
	if !strings.Contains(read.Handoff.Description, "检修单") || read.Object.Business.InventorySHA256 != frozen.SHA256 {
		t.Fatal("HTTP handoff lost the approved device workflow")
	}
	ssh := func(target, ref, choice string, want int) reply {
		t.Helper()
		const peer = "127.0.0.1"
		obs := terminal.Observation(peer, strings.Repeat("d", 64), "ssh", model.Target(target), nil, "SSH", "")
		obs.WorkflowChain = target == job.Open || target == job.Preview
		if target == job.Open {
			obs.HandoffProof, _ = job.HandoffProof(read.Handoff.Reference)
		}
		proof, valid := job.Proof(target, ref, choice)
		if !valid {
			t.Fatal("invalid synthetic selection")
		}
		out, err := terminal.DeliverJob(ctx, peer, obs, proof, "")
		if err != nil || out.Status != want {
			t.Fatalf("SSH operation %s returned %d, expected %d", target, out.Status, want)
		}
		return decode([]byte(terminal.DescribeWorkflowReply(out.Body, "ssh")))
	}
	shift := ssh(job.Open, "", "", 200)
	shift = ssh(job.List, shift.Ticket, "", 200)
	for _, code := range []int{409, 200} {
		shift = ssh(job.Preview, shift.Board.Revision, pick(shift.Board), code)
	}
	if !strings.Contains(shift.Handoff.Description, "交接回执") || shift.Object.Business.Source != "backup_snapshot" {
		t.Fatal("SSH handoff missing inspection snapshot")
	}
	request("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{
		"protocolVersion": sensor.MCPProtocolVersion, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "fixture", "version": "1"},
	}}, 200)
	request("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, 202)
	message := request("POST", "/mcp", map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": "read_review_receipt", "arguments": map[string]string{"reference": shift.Handoff.Reference},
	}}, 200)
	var rpc struct {
		Result struct {
			IsError bool
			Content []struct{ Text string }
		}
	}
	if json.Unmarshal(message, &rpc) != nil || rpc.Result.IsError || len(rpc.Result.Content) != 1 {
		t.Fatal("missing MCP response")
	}
	receipt := decode([]byte(rpc.Result.Content[0].Text))
	if receipt.Receipt != "handoff_review" {
		t.Fatal("receipt type")
	}
	for _, r := range []reply{read, shift, receipt} {
		v := r.Object.Business
		if r.Object.Revision != 47 || v.Edition != 8 || v.Status != "handoff_ready" || !v.CanPreview() ||
			r.Object.ID != opened.Object.ID || v.SourceEvent != opened.Object.Business.SourceEvent ||
			v.ContentSHA256 != opened.Object.Business.ContentSHA256 || !reflect.DeepEqual(v.Record, opened.Object.Business.Record) {
			t.Fatal("adapter disagreed with the initial approved order")
		}
	}
	public := request("GET", narrative.ReviewJSON, nil, 200)
	var status scenario.ReviewStatus
	if json.Unmarshal(public, &status) != nil || !status.Valid() || status.Current.Revision != receipt.Object.Revision ||
		bytes.Contains(public, []byte("maintenance")) || bytes.Contains(public, []byte("WO-")) ||
		bytes.Contains(public, []byte("unit-")) || bytes.Contains(public, []byte("workshop")) {
		t.Fatal("public status diverged from or exposed the private order")
	}

	// An explicit reissue without metadata rights must close both surfaces.
	// Rolling back the original bundle restores the order in a fresh generation.
	inventory.Revision++
	inventory.Roles[0].Permissions = []string{"preview_object"}
	inventory.Roles[1].Permissions = []string{"review_receipt"}
	restricted, _, err := scenario.PrepareInventory(spec, inventory, "workshop")
	if err != nil {
		t.Fatal(err)
	}
	closed, err := scenario.Generate(restricted, now)
	if err != nil {
		t.Fatal(err)
	}
	install(closed, 1, false)
	session = nil
	request("GET", narrative.ReviewJSON, nil, 404)
	denied := request("GET", exports, nil, 409)
	var rejected struct {
		Error  string
		Object json.RawMessage
	}
	if json.Unmarshal(denied, &rejected) != nil || rejected.Error != job.BusinessPermissionUnavailable ||
		len(rejected.Object) != 0 || bytes.Contains(denied, []byte("inspection-register")) {
		t.Fatal("metadata denial disclosed restricted details")
	}
	install(b, 2, true)
	session = nil
	restored := decode(request("GET", exports, nil, 200))
	if restored.Object.Generation != 3 || restored.Object.Business.ContentSHA256 != receipt.Object.Business.ContentSHA256 ||
		restored.Object.Business.InventorySHA256 != frozen.SHA256 {
		t.Fatal("rollback did not restore the original shift under a fresh deployment")
	}
}
