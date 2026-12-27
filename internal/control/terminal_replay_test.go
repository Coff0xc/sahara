package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/google/uuid"
)

func replayFixture(t *testing.T, f *controlFixture, seed string, records ...*model.TerminalCapture) string {
	t.Helper()
	key, err := f.server.Registry.EvidenceKey(t.Context(), "edge-01")
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, record := range records {
		obs := model.Observation{EventID: uuid.New(), SensorID: "edge-01-ssh", SessionKey: strings.Repeat(seed, 64),
			PeerRef: strings.Repeat(seed, 24), Transport: "ssh", Target: "config", Method: "SSH", Signals: []model.Signal{}}
		obs.Evidence, err = evidence.Capture(key, "192.0.2.70", "ssh", "SSH command", "synthetic", obs.EventID, obs.SensorID, record)
		if err != nil {
			t.Fatal(err)
		}
		response := f.request(t, "POST", "/internal/v1/interact", f.node, obs)
		var reply model.Reply
		if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &reply) != nil || reply.SessionID == "" || id != "" && id != reply.SessionID {
			t.Fatalf("observation %d", response.Code)
		}
		id = reply.SessionID
	}
	return id
}

func TestTerminalReplayPageAndRetention(t *testing.T) {
	f := newControlFixture(t)
	item := &model.TerminalCapture{ChannelID: strings.Repeat("a", 32), Stdin: "fixture", Stdout: "fixture output"}
	records := make([]*model.TerminalCapture, 201)
	for i := range records {
		records[i] = item
	}
	id := replayFixture(t, f, "b", records...)
	base := "/api/v1/sessions/" + id + "/evidence"
	read := func(query string, want int) map[string]any {
		t.Helper()
		w := f.request(t, "POST", base+query, f.admin, nil)
		if w.Code != want || w.Code != 200 && strings.Contains(w.Body.String(), "fixture output") {
			t.Fatal(query, w.Code)
		}
		var data map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
			t.Fatal(query, err)
		}
		return data
	}
	first := read("?after=0", 200)
	if first["session_id"] != id || first["has_more"] != true || first["through"] != float64(201) || first["next_seq"] != float64(200) || len(first["items"].([]any)) != 200 {
		t.Fatal("first page")
	}
	if replayFixture(t, f, "b", item) != id {
		t.Fatal("session changed")
	}
	last := read("?after=200&through=201", 200)
	if last["has_more"] != false || last["next_seq"] != float64(201) || len(last["items"].([]any)) != 1 || last["items"].([]any)[0].(map[string]any)["terminal_extent"] != "checked" {
		t.Fatal("page crossed high-water mark")
	}
	read("?after=200&through=199", 422)
	read("?through=999999", 409)
	read("?through=1&through=2", 422)
	read("?after=1&after=2", 422)
	db := f.server.Store.DB
	if _, err := db.Exec("DELETE FROM event_evidence WHERE event_id IN (SELECT id FROM events WHERE session_id=? AND seq IN (1,2))", id); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("DELETE FROM events WHERE session_id=? AND seq=1", id); err != nil {
		t.Fatal(err)
	}
	page := read("?after=0", 200)
	for field, want := range map[string]int{"through": 202, "retained_events": 201, "unavailable_events": 1, "events_with_evidence": 200, "events_without_evidence": 1} {
		if page[field] != float64(want) {
			t.Fatal(field, page[field])
		}
	}
	if page["has_more"] != false || page["next_seq"] != float64(202) {
		t.Fatal("exact last page incorrectly marked as incomplete")
	}
	var audits int
	if err := db.QueryRow("SELECT count(*) FROM audit WHERE action='evidence_accessed'").Scan(&audits); err != nil || audits != 3 {
		t.Fatal(audits, err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_replay_audit BEFORE INSERT ON audit WHEN NEW.action='evidence_accessed' BEGIN SELECT RAISE(ABORT,'fixture'); END`); err != nil {
		t.Fatal(err)
	}
	read("?after=0", 503)
}

func TestTerminalReplayConsole(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON to test terminal replay in Chromium")
	}
	f := newControlFixture(t)
	a, b := strings.Repeat("a", 32), strings.Repeat("b", 32)
	id := replayFixture(t, f, "c",
		&model.TerminalCapture{ChannelID: a, ChannelMode: "pty", Action: "command", OffsetMS: 150, CWD: "/srv", Stdin: "fixture one", Stdout: "synthetic first"},
		&model.TerminalCapture{ChannelID: b, ChannelMode: "exec", Action: "command", OffsetMS: 300, Stdin: "fixture two", Stdout: "<img src=x>\x1b[0m\u202e", Stderr: "diagnostic", ExitStatus: 1},
		&model.TerminalCapture{ChannelID: a, ChannelMode: "pty", Action: "command", OffsetMS: 25000, Stdin: "fixture three", Stdout: strings.Repeat("x", 2049)},
		&model.TerminalCapture{ChannelID: b, ChannelMode: "exec", Action: "help", OffsetMS: 28000, MetadataOnly: true},
		nil)
	other := replayFixture(t, f, "e", &model.TerminalCapture{ChannelID: a, Stdin: "different session"})
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	cmd := exec.CommandContext(t.Context(), python, "-B", "testdata/terminal_replay_console.py")
	cmd.Stdin = strings.NewReader(strings.Join([]string{hub.URL, id, other, f.admin, testOperatorPass, provisionTestOperator(t, f, operator.Evidence), provisionTestOperator(t, f, operator.Approver)}, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("replay console: %v\n%s", err, out)
	}
}
