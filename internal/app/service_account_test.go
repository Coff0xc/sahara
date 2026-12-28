package app

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestServiceAccountLifecycle(t *testing.T) {
	root, site := testLocalSite(t)
	cfg, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal(err)
	}
	hub, err := control.New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	run := func(verb string, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		if err := Run(t.Context(), append([]string{"service-account", verb, "--site", root}, args...), &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out.String(), "sa1.") || strings.Contains(out.String(), cfg.AuditKey) || strings.Contains(out.String(), "digest") {
			t.Fatal("management output exposed credential material")
		}
		return out.String()
	}
	issue := func(role string) string {
		t.Helper()
		output := filepath.Join(t.TempDir(), role+".token")
		run("issue", "--role", role, "--id", role+"-01", "--ttl", "24h", "--output", output)
		raw, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(raw))
	}
	monitor, siem := issue("monitor"), issue("siem")
	if err := Run(t.Context(), []string{"checkpoint", "--site", root, "--directory", filepath.Join(t.TempDir(), "backups"), "--record-status"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, token string, want int) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		hub.Handler.ServeHTTP(res, req)
		if token == monitor && path == "/metrics" && !strings.Contains(res.Body.String(), "sahara_control_backup_rehearsal_timestamp_seconds ") {
			t.Fatal("published backup status missing in metrics")
		}
		if token == monitor && path == "/api/v1/health" && !strings.Contains(res.Body.String(), `"control_backup":{"state":"recorded"`) {
			t.Fatal("published backup status missing in health")
		}
		if res.Code != want || strings.Contains(res.Body.String(), token) {
			t.Fatalf("%s %s returned %d, expected %d", method, path, res.Code, want)
		}
	}
	for _, path := range []string{"/metrics", "/api/v1/health"} {
		request("GET", path, monitor, 200)
		request("GET", path, siem, 401)
		request("GET", path, cfg.AdminToken, 200)
	}
	for _, token := range []string{monitor, siem} {
		request("GET", "/api/v1/overview", token, 401)
		request("GET", "/api/v1/nodes", token, 401)
		request("POST", "/api/v1/nodes", token, 401)
		request("GET", "/api/v1/approvals", token, 401)
		request("GET", "/internal/v1/policy", token, 401)
	}
	node, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal(err)
	}
	o := model.Observation{EventID: uuid.New(), SensorID: node.SensorID, SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	data, _ := json.Marshal(o)
	req := httptest.NewRequest("POST", "/internal/v1/interact", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+node.SensorToken)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	hub.Handler.ServeHTTP(res, req)
	if res.Code != 200 {
		t.Fatalf("fixture observation: %d", res.Code)
	}
	const feed = "/api/v1/events/siem"
	request("GET", feed, monitor, 401)
	request("GET", feed, siem, 200)
	var detail string
	if err := hub.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='siem_events_exported' ORDER BY id DESC LIMIT 1").Scan(&detail); err != nil || !strings.Contains(detail, "siem-01") || strings.Contains(detail, siem) {
		t.Fatal("SIEM audit missing or sensitive", err)
	}
	run("revoke", "--id", "siem-01")
	run("revoke", "--id", "siem-01")
	if !strings.Contains(run("list"), "revoked") {
		t.Fatal("missing revoked account")
	}
	request("GET", feed, siem, 401)
	request("GET", feed, cfg.AdminToken, 200)
	request("GET", "/metrics", monitor, 200)
}
