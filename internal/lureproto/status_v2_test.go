package lureproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/model"
)

func TestStatusV2TemplateContract(t *testing.T) {
	for _, tc := range []struct {
		file, hash, state string
		phases            int
	}{
		{"print-queue", "0c6ea3e9e22ba7c2fff3fa19b57137066af686aaf61405fd0b11e65020968f4d", "degraded", 4},
		{"packing-line", "ecb63d8f671f37df3b9c6213c83be8a77673a134be9955660617b8306197bfe3", "offline", 5},
	} {
		data, err := os.ReadFile(filepath.Join("..", "..", "docs", "status-template-v2", tc.file+".example.json"))
		if err != nil {
			t.Fatal(err)
		}
		summary, err := CheckStatusTemplate(data)
		if err != nil || summary.Schema != statusSchemaV2 || summary.State != "ready" || summary.Phases != tc.phases || summary.WorstState != tc.state || summary.SHA256 != tc.hash {
			t.Fatal(tc.file, summary, err)
		}
		got, err := CheckStatusFile(statusFile(t, string(data)))
		if err != nil || got != summary {
			t.Fatal("file and stdin contract drift", err)
		}
		if tc.file == "print-queue" {
			builtIn, err := CheckStatusTemplate([]byte(SampleStatusTemplateV2()))
			if err != nil || builtIn != summary {
				t.Fatal("published template differs from CLI", err)
			}
		}
	}
	old, err := CheckStatusTemplate([]byte(sampleStatus))
	raw, _ := json.Marshal(old)
	if err != nil || old.Schema != "sahara.status.v1" || bytes.Contains(raw, []byte("phases")) || bytes.Contains(raw, []byte("worst_state")) {
		t.Fatal("legacy summary changed")
	}
	legacy, err := os.ReadFile(filepath.Join("..", "..", "docs", "status-template-v1", "packing.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if result, err := CheckStatusTemplate(legacy); err != nil || result.SHA256 != "d3b221b26ffb80b84c2e87c0e44290d91cfba86c95ebee0ccf41fc96b1607db2" {
		t.Fatal("legacy v1 digest changed", err)
	}
	const first = `{"name":"renderer","state":"degraded","jobs":11}`
	replace := func(needle, value string) string { return strings.Replace(sampleStatusV2, needle, value, 1) }
	for i, invalid := range []string{
		replace("sahara.status.v2", "sahara.status.v3"), replace("sahara.status.v2", "sahara.status.v1"), strings.Replace(sampleStatus, statusSchema, statusSchemaV2, 1),
		replace(`"timeline":`, `"timeline":null,"timeline":`), replace(`"timeline":`, `"Timeline":`),
		replace(`"changes":`, `"changes":null,"changes":`), replace(`"changes":`, `"match":".*","changes":`),
		replace(`"changes":`, `"output":"private-input","changes":`), replace(`"renderer","state":"degraded"`, `"missing","state":"degraded"`),
		replace(first, ""), replace(first, first+","+first), replace(first, "null"),
		replace(`"jobs":11`, `"jobs":null`), replace(`"jobs":11`, `"jobs":13`), replace(`"jobs":11`, `"jobs":-1`),
		replace(`"jobs":11`, `"jobs":1e0`), replace(`"jobs":11`, `"jobs":11,"capacity":13`),
		replace(first, `{"name":"renderer","state":"ready","jobs":2}`), replace("degraded", "arbitrary"),
		replace("print-queue", "operator-login"), replace("print-queue", "https://example.invalid"),
		replace(`"changes":`, `"script":"disabled","changes":`), replace("degraded", "{{input}}"),
	} {
		if _, err := CheckStatusTemplate([]byte(invalid)); !errors.Is(err, ErrStatusTemplate) {
			t.Fatalf("failed to reject malformed template %d", i)
		}
	}
	var t2 statusTemplate
	if err := json.Unmarshal([]byte(sampleStatusV2), &t2); err != nil {
		t.Fatal(err)
	}
	t2.Timeline = nil
	for i := 1; i <= maxStatusPhases; i++ {
		t2.Timeline = append(t2.Timeline, statusStep{Changes: []statusReading{{Name: "renderer", State: "ready", Jobs: i + 2}}})
		b, _ := json.Marshal(t2)
		_, err := CheckStatusTemplate(b)
		if (err == nil) != (i < maxStatusPhases) {
			t.Fatal("phase count bound", i, err)
		}
	}
}

func TestStatusV2NavigationAndTelemetry(t *testing.T) {
	rt, db := lureRuntime(t)
	rt.Config.StatusTemplateFile = statusFile(t, sampleStatusV2)
	s := statusServer(t, rt, Bind{Status: "127.0.0.1:0", Telnet: "127.0.0.1:0"}, 0)
	const p1 = "200 schema=sahara.status.v2 phase=1/4 state=ready\r\n"
	const p2 = "200 schema=sahara.status.v2 phase=2/4 state=degraded\r\n"
	const p3 = "200 schema=sahara.status.v2 phase=3/4 state=maintenance\r\n"
	const p4 = "200 schema=sahara.status.v2 phase=4/4 state=ready\r\n"
	const boundary = "409 Phase boundary.\r\n"
	a, b := dial(t, s.Addr("status")), dial(t, s.Addr("telnet"))
	defer a.Close()
	defer b.Close()
	expectBytes(t, a, statusWelcome)
	expectBytes(t, b, telnetWelcome)
	send(t, b, telnetAccept)
	send(t, a, "HELP\r\nPHASE\r\nprev\r\nNEXT\r\nSHOW renderer\r\nLIST\r\n")
	expectBytes(t, a, "200 HELP STATUS LIST SHOW <component> VERSION PHASE NEXT PREV QUIT\r\n"+p1+boundary+p2+"200 renderer state=degraded jobs=11 capacity=12\r\n200 renderer scheduler\r\n")
	send(t, b, "PHASE\r\nSHOW renderer\r\nNEXT\r\nNEXT\r\nSHOW scheduler\r\n")
	expectBytes(t, b, p1+"200 renderer state=ready jobs=2 capacity=12\r\n"+p2+p3+"200 scheduler state=maintenance jobs=1 capacity=6\r\n")
	send(t, a, "STATUS\r\nNEXT\r\nNEXT\r\nNEXT\r\nPHASE\r\nPREV\r\nSHOW renderer\r\n")
	expectBytes(t, a, "200 print-queue state=degraded components=2\r\n"+p3+p4+boundary+p4+p3+"200 renderer state=ready jobs=3 capacity=12\r\n")
	send(t, a, "NEXT secret-fixture-marker\r\n")
	expectBytes(t, a, "500 Unsupported query.\r\n")
	expectClosed(t, a)
	send(t, b, "PREV\r\nQUIT\r\n")
	expectBytes(t, b, p2+"221 Bye.\r\n")
	expectClosed(t, b)
	// A new connection starts at the first snapshot even after another reader
	// reached the end of the timeline.
	newReader := dial(t, s.Addr("status"))
	defer newReader.Close()
	expectBytes(t, newReader, statusWelcome)
	send(t, newReader, "PHASE\r\nQUIT\r\n")
	expectBytes(t, newReader, p1+"221 Bye.\r\n")
	expectClosed(t, newReader)
	req := httptest.NewRequest("GET", "/_sensor/healthz", nil)
	req.RemoteAddr = "127.0.0.1:5121"
	w := httptest.NewRecorder()
	rt.Handler().ServeHTTP(w, req)
	var live struct {
		Lures struct {
			Template  StatusSummary            `json:"status_template"`
			Listeners map[string]ProtocolStats `json:"listeners"`
		} `json:"lure_protocols"`
	}
	if json.Unmarshal(w.Body.Bytes(), &live) != nil || live.Lures.Template.Phases != 4 || live.Lures.Template.WorstState != "degraded" || live.Lures.Template.State != "ready" {
		t.Fatal("health missing status contract")
	}
	status, telnet := live.Lures.Listeners["status"], live.Lures.Listeners["telnet"]
	if status.Phase != 3 || status.Next != 3 || status.Prev != 1 || status.Boundary != 2 || status.Refused != 3 || telnet.Next != 2 || telnet.Prev != 1 || telnet.Phase != 1 {
		t.Fatal("invalid navigation counts", status, telnet)
	}
	for _, marker := range []string{"secret-fixture-marker", "print-queue", "renderer", "scheduler", "fixture.status.json"} {
		if strings.Contains(w.Body.String(), marker) {
			t.Fatal("health leaked input or labels")
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if snapshot := rt.Traffic.Snapshot(); !snapshot.Valid("http") || len(snapshot) != 2 {
		t.Fatal("invalid passive statistics")
	}
	if n, err := rt.Outbox.Pending(t.Context()); err != nil || n != 0 {
		t.Fatal("unexpected queue record", err)
	}
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != 0 {
		t.Fatal("unexpected evidence", n, err)
	}
}

func TestStatusV2LimitsPolicyAndLegacySeparation(t *testing.T) {
	rt, db := lureRuntime(t)
	rt.Config.StatusTemplateFile = statusFile(t, sampleStatus)
	v1 := statusServer(t, rt, Bind{Status: "127.0.0.1:0"}, 0)
	conn := dial(t, v1.Addr("status"))
	expectBytes(t, conn, statusWelcome)
	send(t, conn, "NEXT\r\n")
	expectBytes(t, conn, "500 Unsupported query.\r\n")
	expectClosed(t, conn)
	conn.Close()
	if err := v1.Close(); err != nil {
		t.Fatal(err)
	}
	rt.Config.StatusTemplateFile = statusFile(t, sampleStatusV2)
	s := statusServer(t, rt, Bind{Status: "127.0.0.1:0"}, 0)
	conn = dial(t, s.Addr("status"))
	expectBytes(t, conn, statusWelcome)
	send(t, conn, strings.Repeat("PREV\r\n", maxCommands+1))
	expectBytes(t, conn, strings.Repeat("409 Phase boundary.\r\n", maxCommands))
	expectClosed(t, conn)
	conn.Close()
	a := dial(t, s.Addr("status"))
	defer a.Close()
	expectBytes(t, a, statusWelcome)
	if _, _, err := db.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2, Mode: "paused", TTLSeconds: 900}, ""); err != nil {
		t.Fatal(err)
	}
	if err := rt.Synchronize(t.Context()); err != nil {
		t.Fatal(err)
	}
	send(t, a, "NEXT\r\n")
	expectClosed(t, a)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if stats := s.Stats()["status"]; stats.Limited != 1 || stats.Rejected != 1 || stats.Boundary != maxCommands || stats.Next != 0 || stats.Active != 0 {
		t.Fatal(stats)
	}
}
