package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
	siemwire "github.com/Coff0xc/sahara/internal/siem"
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
	issue := func(role, id string) string {
		t.Helper()
		output := filepath.Join(t.TempDir(), role+".token")
		run("issue", "--role", role, "--id", id, "--ttl", "24h", "--output", output)
		raw, err := os.ReadFile(output)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(raw))
	}
	monitor, siem := issue("monitor", "monitor-01"), issue("siem", "siem-01")
	if err := Run(t.Context(), []string{"checkpoint", "--site", root, "--directory", filepath.Join(t.TempDir(), "backups"), "--record-status"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	request := func(method, path, token string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		hub.Handler.ServeHTTP(res, req)
		if want == 200 && strings.HasPrefix(token, "sa1.") && path == "/metrics" && !strings.Contains(res.Body.String(), "sahara_control_backup_rehearsal_timestamp_seconds ") {
			t.Fatal("published backup status missing in metrics")
		}
		if want == 200 && strings.HasPrefix(token, "sa1.") && path == "/api/v1/health" && !strings.Contains(res.Body.String(), `"control_backup":{"state":"recorded"`) {
			t.Fatal("published backup status missing in health")
		}
		if res.Code != want || strings.Contains(res.Body.String(), token) {
			t.Fatalf("%s %s returned %d, expected %d", method, path, res.Code, want)
		}
		return res.Body.Bytes()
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
	deliver := func() string {
		t.Helper()
		o := model.Observation{EventID: uuid.New(), SensorID: node.SensorID, SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
		data, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/internal/v1/interact", bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+node.SensorToken)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		hub.Handler.ServeHTTP(res, req)
		if res.Code != 200 {
			t.Fatalf("fixture observation: %d", res.Code)
		}
		return o.EventID.String()
	}
	first := deliver()
	const feed = "/api/v1/events/siem"
	request("GET", feed, monitor, 401)
	var firstPage siemwire.Page
	if err := json.Unmarshal(request("GET", feed, siem, 200), &firstPage); err != nil || len(firstPage.Events) != 1 || firstPage.Events[0].Event.ID != first || firstPage.NextCursor == 0 {
		t.Fatal("initial export did not establish the original cursor", err)
	}
	var detail string
	if err := hub.Store.DB.QueryRow("SELECT detail FROM audit WHERE action='siem_events_exported' ORDER BY id DESC LIMIT 1").Scan(&detail); err != nil || !strings.Contains(detail, "siem-01") || strings.Contains(detail, siem) {
		t.Fatal("SIEM audit missing or sensitive", err)
	}
	newMonitor, newSIEM := issue("monitor", "monitor-02"), issue("siem", "siem-02")
	request("GET", "/metrics", newMonitor, 200)
	request("GET", "/api/v1/health", newMonitor, 200)
	request("GET", feed, newMonitor, 401)
	request("GET", "/metrics", newSIEM, 401)
	second := deliver()
	resume := fmt.Sprintf("%s?stream_id=%s&after=%d", feed, firstPage.StreamID, firstPage.NextCursor)
	var nextPage siemwire.Page
	newOutput := request("GET", resume, newSIEM, 200)
	if err := json.Unmarshal(newOutput, &nextPage); err != nil || nextPage.StreamID != firstPage.StreamID ||
		nextPage.Missing != 0 || len(nextPage.Events) != 1 || nextPage.Events[0].Event.ID != second || nextPage.NextCursor <= firstPage.NextCursor {
		t.Fatal("replacement account did not continue the original SIEM stream", err)
	}
	if !bytes.Equal(request("GET", resume, siem, 200), newOutput) {
		t.Fatal("credential rotation changed the data in the same cursor interval")
	}
	run("revoke", "--id", "siem-01")
	run("revoke", "--id", "siem-01")
	run("revoke", "--id", "monitor-01")
	if !strings.Contains(run("list"), "revoked") {
		t.Fatal("missing revoked account")
	}
	request("GET", feed, siem, 401)
	request("GET", "/metrics", monitor, 401)
	request("GET", feed, cfg.AdminToken, 200)
	request("GET", resume, newSIEM, 200)
	request("GET", "/metrics", newMonitor, 200)
	request("GET", "/api/v1/health", newMonitor, 200)
}
