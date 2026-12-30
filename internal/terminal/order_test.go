package terminal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/simflow"
	"golang.org/x/crypto/ssh"
)

func orderExec(t *testing.T, c *ssh.Client, line string, exit int, expected ...string) string {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	body, err := s.CombinedOutput(line)
	var status *ssh.ExitError
	if (exit == 0 && err != nil) || (exit != 0 && (!errors.As(err, &status) || status.ExitStatus() != exit)) {
		t.Fatalf("expected exit %d, got %v", exit, err)
	}
	for _, want := range expected {
		if !bytes.Contains(body, []byte(want)) {
			t.Fatalf("missing exec response %q", want)
		}
	}
	return string(body)
}

func TestOrderSSHInteraction(t *testing.T) {
	control := &capturedControl{}
	dial, _, key := newPTYDialer(t, control)
	client, other := dial(), dial()
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err := session.RequestPty("xterm", 24, 100, ssh.TerminalModes{ssh.ECHO: 0, ssh.ICANON: 1}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	session.Stdout = &out
	session.Stdin = strings.NewReader("help\norderctl help\norderctl workspace_open\norderctl list\n" +
		"orderctl create SKU-1001 2 test-create\norderctl list\n" +
		"orderctl update ORD-0001 3 test-update 1\norderctl list\nexit\n")
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	// This script waits for multiple durable evidence writes in sequence.
	if err := waitSessionWithin(t, session, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Simulation resume code") {
		t.Fatal("disabled runtime prompted for input")
	}
	for _, want := range []string{"workspace_disabled", "orderctl list", "orderctl create SKU-1001 2 r1", "SKU-1001 available=24 reserved=0",
		"ORD-0001 SKU-1001 qty=2 state=draft rev=1", "SKU-1001 available=22 reserved=2",
		"ORD-0001 SKU-1001 qty=3 state=draft rev=2", "SKU-1001 available=21 reserved=3"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing PTY response %q", want)
		}
	}

	// Each exec is a fresh channel. Only the underlying connection owns the book.
	attempts := 6
	run := func(c *ssh.Client, line string, exit int, expected ...string) {
		t.Helper()
		attempts++
		orderExec(t, c, line, exit, expected...)
	}
	run(client, "orderctl create SKU-1001 2 test-create", 0, "Replayed receipt", "ORD-0001")
	run(client, "orderctl create SKU-1001 4 test-create", 3, "request_conflict")
	run(client, "orderctl confirm ORD-0001 stale 1", 3, "revision_conflict")
	run(client, "orderctl confirm ORD-0001 commit 2", 0, "state=confirmed rev=3")
	run(client, "orderctl confirm ORD-0001 commit 2", 0, "Replayed receipt", "state=confirmed rev=3")
	run(client, "orderctl cancel ORD-0001 late", 3, "state_conflict")
	run(client, "orderctl list", 0, "SKU-1001 available=21 reserved=0", "Orders: 1 (page 1)")
	run(client, "orderctl create MNT-1001 1 slot", 0, "ORD-0002", "state=draft")
	run(client, "orderctl cancel ORD-0002 release", 0, "state=cancelled")
	run(client, "orderctl list", 0, "MNT-1001 available=4 reserved=0")
	run(client, "orderctl create SKU-1001 2 a; echo marker", 2, "invalid_command")
	run(client, "orderctl history", 0, "History: 5 (page 1)", "#3 confirm ORD-0001", "#5 cancel ORD-0002")
	run(other, "orderctl list", 0, "SKU-1001 available=24 reserved=0", "Orders: 0 (page 1)")
	run(other, "orderctl history", 0, "History: 0 (page 1)")
	run(other, "orderctl confirm ORD-0001 commit 2", 5, "order_not_found")
	run(other, "orderctl workspace_create", 4, "workspace_disabled")

	control.mu.Lock()
	defer control.mu.Unlock()
	sessions := map[string]bool{}
	var seen, replays, maintenance int
	for _, obs := range control.observations {
		flow := obs.SimFlow
		if flow == nil {
			continue
		}
		seen++
		sessions[obs.SessionKey] = true
		if err := obs.Validate(); err != nil || flow.Entry != "ssh" {
			t.Fatalf("invalid SSH event: %v", err)
		}
		record, err := evidence.Open(key, obs.Evidence)
		if err != nil || !flow.MatchesEvidence(record) || record.Terminal == nil ||
			record.Terminal.ExitStatus != orderExit(flow.Status) {
			t.Fatalf("invalid metadata-only evidence: %v", err)
		}
		if flow.Replayed {
			replays++
		}
		if flow.Kind == "maintenance" {
			maintenance++
		}
	}
	if seen != attempts || len(sessions) != 2 || replays != 2 || maintenance != 2 {
		t.Fatalf("events=%d/%d sessions=%d replays=%d maintenance=%d", seen, attempts, len(sessions), replays, maintenance)
	}
}

func TestOrderSSHWorkspaceHandoff(t *testing.T) {
	control := &capturedControl{}
	dial, _, key := newConfiguredPTYDialer(t, control, func(cfg *config.Config) {
		cfg.SSHRecording = true
		cfg.SimFlowEnabled = true
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		cfg.SimFlowDir = filepath.Join(root, "ledger")
		if err := privatefile.Mkdir(cfg.SimFlowDir); err != nil {
			t.Fatal(err)
		}
		cfg.SimFlowSite, cfg.SimFlowGeneration = "test-site", "test-run"
	})
	a, b := dial(), dial()
	orderExec(t, a, "orderctl help", 0, "orderctl workspace_open", "orderctl workspace_leave")
	orderExec(t, a, "orderctl create MNT-1001 1 local", 0, "ORD-0001")
	created := orderExec(t, a, "orderctl workspace_create", 0, "workspace_created")
	_, tail, _ := strings.Cut(created, "resume_code=")
	code, _, _ := strings.Cut(tail, "\n")
	if !simflow.ValidLedgerCode(code) || strings.Count(created, code) != 1 {
		t.Fatal("expected one synthetic handoff code")
	}
	orderExec(t, a, "orderctl workspace_create", 3, "workspace_attached")
	orderExec(t, a, "orderctl list", 0, "Orders: 0")
	orderExec(t, a, "orderctl create SKU-1001 6 reserve", 0, "ORD-0001")
	orderExec(t, a, "orderctl dispatch ORD-0001 early 1", 3, "state_conflict")
	orderExec(t, a, "orderctl confirm ORD-0001 confirm 1", 0, "Next: dispatch")
	orderExec(t, a, "orderctl dispatch ORD-0001 ship 2", 0, "transit=6", "Next: receive, return")
	orderExec(t, b, "orderctl list", 0, "Orders: 0")
	orderExec(t, b, "orderctl workspace_open", 2, "invalid_command")
	orderExec(t, b, "orderctl workspace_open "+code, 2, "invalid_command")

	// Even with echo enabled, pasting a code on the wrong line must not
	// reveal it or bind a workspace. Only a dedicated second line can bind.
	s, err := b.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.RequestPty("xterm", 24, 100, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s.Stdout = &out
	s.Stdin = strings.NewReader("orderctl workspace_open " + code + "\r\necho " + code + "\r\n" +
		"orderctl workspace_open\r\nwrong-simulation-code\r\norderctl list\r\n" +
		"orderctl workspace_open\r\n" + code + "\r\norderctl list\r\nexit\r\n")
	if err = s.Shell(); err != nil {
		t.Fatal(err)
	}
	if err = waitSessionWithin(t, s, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"invalid_command", "workspace_unavailable", "Book: temporary", "Orders: 0", "workspace_opened", "Book: shared", "transit=6 receive_min=1 next=receive,return"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing PTY result %q", want)
		}
	}
	if strings.Contains(out.String(), code[4:]) || strings.Contains(out.String(), "wrong-simulation-code") {
		t.Fatal("PTY echoed handoff input")
	}
	orderExec(t, b, "orderctl receive ORD-0001 2 first 3", 0, "state=partially_received rev=4", "received=2", "transit=4")
	orderExec(t, a, "orderctl receive ORD-0001 2 first 3", 0, "Replayed receipt")
	orderExec(t, a, "orderctl receive ORD-0001 1 first 3", 3, "request_conflict")
	orderExec(t, b, "orderctl receive ORD-0001 1 stale 3", 3, "revision_conflict")
	orderExec(t, b, "orderctl receive ORD-0001 5 excess 4", 3, "insufficient_transit")
	orderExec(t, b, "orderctl receive ORD-0001 1 second 4", 0, "received=3", "transit=3")
	orderExec(t, a, "orderctl return ORD-0001 rest 5", 0, "returned=3 transit=0", "Next: settle")
	orderExec(t, b, "orderctl settle ORD-0001 close 6", 0, "settled_cents=3897")
	orderExec(t, b, "orderctl list", 0, "SKU-1001 available=21", "next=history")
	history := orderExec(t, a, "orderctl history", 0, "History: 7", "#5 receive ORD-0001", "action_qty=1", "#7 settle")
	if strings.Contains(history, code) {
		t.Fatal("code in history")
	}
	orderExec(t, a, "orderctl workspace_leave", 0, "workspace_left")
	orderExec(t, a, "orderctl workspace_leave", 3, "workspace_detached")
	orderExec(t, a, "orderctl list", 0, "ORD-0001 MNT-1001")
	orderExec(t, a, "orderctl confirm ORD-0001 book 1", 0, "Next: start")
	orderExec(t, a, "orderctl start ORD-0001 begin 2", 0, "Next: complete")
	orderExec(t, a, "orderctl list", 0, "in_progress=1")
	orderExec(t, a, "orderctl complete ORD-0001 finish 3", 0, "state=completed")
	orderExec(t, a, "orderctl list", 0, "MNT-1001 available=4")
	orderExec(t, b, "orderctl list", 0, "state=settled")

	control.mu.Lock()
	defer control.mu.Unlock()
	seen := map[string]int{}
	for _, obs := range control.observations {
		record, err := evidence.Open(key, obs.Evidence)
		if err != nil {
			t.Fatal("cannot check evidence")
		}
		raw, err := json.Marshal([]any{obs, record})
		if err != nil || bytes.Contains(raw, []byte(code)) || bytes.Contains(raw, []byte("wrong-simulation-code")) {
			t.Fatal("unexpected handoff input in observation or evidence")
		}
		if flow := obs.SimFlow; flow != nil {
			seen[flow.Code]++
			if obs.Validate() != nil || !flow.MatchesEvidence(record) || record.Terminal == nil ||
				record.Terminal.ExitStatus != orderExit(flow.Status) || record.Terminal.InputRejected != (flow.Status == 400) {
				t.Fatalf("invalid metadata for %s", flow.Action)
			}
		}
	}
	for _, name := range []string{"workspace_created", "workspace_opened", "workspace_left", "workspace_unavailable", "insufficient_transit"} {
		if seen[name] != 1 {
			t.Fatalf("expected one observation for %s", name)
		}
	}
}

func TestOrderSSHApprovalStillDenied(t *testing.T) {
	runReviewFixture(t, false, nil, deviceTestBundle(t), func(site reviewStation) {
		client := openDeviceConsole(t, site.ctx, site.ep)
		defer client.Close()
		run := func(line string, status int) []byte {
			t.Helper()
			ch, err := client.NewSession()
			if err != nil {
				t.Fatal(err)
			}
			defer ch.Close()
			body, err := ch.Output(line)
			var exit *ssh.ExitError
			if (status == 0 && err != nil) || (status != 0 && (!errors.As(err, &exit) || exit.ExitStatus() != status)) {
				t.Fatalf("expected exit %d, got %v", status, err)
			}
			return body
		}
		var preview struct{ Plan string }
		devicePreview(t, func(verb, ref, choice string, want int) deviceReply {
			line := "opsctl queue"
			switch verb {
			case "list":
				line = "opsctl list " + ref
			case "preview":
				line = "opsctl preview " + ref + " " + choice
			}
			status := 0
			if want == 409 {
				status = 3
			}
			data := run(line, status)
			if verb == "preview" && want == 200 && json.Unmarshal(data, &preview) != nil {
				t.Fatal("missing preview")
			}
			return deviceDecode(t, data)
		}, "")
		if !deviceReference.MatchString(preview.Plan) {
			t.Fatal("invalid synthetic plan")
		}
		run("orderctl create MNT-1001 1 new-slot", 0)
		run("orderctl confirm ORD-0001 book-slot 1", 0)
		denied := run("opsctl submit "+preview.Plan, 4)
		if !bytes.Contains(denied, []byte("approval_required")) || !bytes.Contains(denied, []byte("unchanged")) {
			t.Fatal("review did not retain approval requirement")
		}
		var count int
		err := site.center.Store.DB.QueryRowContext(site.ctx, `SELECT count(*) FROM events e
			JOIN event_evidence a ON a.event_id=e.id WHERE e.target='simflow'
			AND json_extract(e.response, '$.simflow.entry')='ssh'
			AND json_extract(e.response, '$.simflow.kind')='maintenance'`).Scan(&count)
		if err != nil || count != 2 {
			t.Fatalf("maintenance events with evidence: %d, %v", count, err)
		}
	})
}

func TestOrderMissingEvidenceRejectsChange(t *testing.T) {
	state := &connectionState{server: &Server{Runtime: &sensor.Runtime{}}}
	line := "orderctl create SKU-1001 2 first"
	result, handled := state.executeOrder(fixtureShell(t), line, strings.Fields(line), "", time.Now(), nil)
	if !handled || !result.Close || result.Status != 1 {
		t.Fatal("expected evidence failure")
	}
	if got := state.orders.Apply("ssh", simflow.Command{Action: "list"}); len(got.Orders) != 0 {
		t.Fatal("unrecorded change was committed")
	}
}

func TestOrderSyntaxAndPagination(t *testing.T) {
	book := simflow.New()
	for _, line := range []string{
		"orderctl", "orderctl create SKU-1001 2", "orderctl create SKU-1001 1 key 2",
		"orderctl update ORD-0001 -1 r", "orderctl confirm ORD-0001 key 0",
		"orderctl cancel ORD-0001 key -1", "orderctl list 0", "orderctl history 1 extra",
		"orderctl dispatch ORD-0001 key", "orderctl receive ORD-0001 1 key", "orderctl receive ORD-0001 0 key 1",
		"orderctl return ORD-0001 key 0", "orderctl settle ORD-0001 key 1 extra", "orderctl start ORD-0001 key",
		"orderctl complete ORD-0001 key -1", "orderctl workspace_create name", "orderctl workspace_open /file", "orderctl workspace_leave name",
		"orderctl create SKU-1001 1 r|cat", "orderctl list\nexit", "orderctl create SKU-1001 1 " + strings.Repeat("x", InputBytes),
	} {
		cmd, _ := parseOrder(line, strings.Fields(line))
		if got := book.Apply("ssh", cmd); got.Status != 400 {
			t.Errorf("invalid line accepted: %s", cmd.Action)
		}
	}
	for i := 1; i <= 12; i++ {
		line := fmt.Sprintf("orderctl create SKU-1001 1 r%d", i)
		cmd, _ := parseOrder(line, strings.Fields(line))
		if got := book.Apply("ssh", cmd); got.Status != 200 {
			t.Fatal(got.Code)
		}
	}
	for _, action := range []string{"history", "list"} {
		for page, want := range []string{"ORD-0012", "ORD-0001"} {
			line := fmt.Sprintf("orderctl %s %d", action, page+1)
			cmd, n := parseOrder(line, strings.Fields(line))
			res := renderOrder(book.Apply("ssh", cmd), cmd.Action, n).Bounded()
			if res.Truncated || !strings.Contains(res.Stdout, want) ||
				strings.Contains(res.Stdout, "Older: orderctl "+action+" 2") != (page == 0) {
				t.Fatalf("bad %s page %d", action, n)
			}
		}
	}
}

func TestOrderReceiptLimitsAndFullPages(t *testing.T) {
	book := simflow.New()
	run := func(line string, status int) CommandResult {
		t.Helper()
		line = "orderctl " + line
		cmd, page := parseOrder(line, strings.Fields(line))
		r := book.Apply("ssh", cmd)
		reply := renderOrder(r, cmd.Action, page)
		if reply.Status != status || len(reply.Stdout)+len(reply.Stderr)+len("Book: temporary\n") > OutputBytes {
			t.Fatalf("unexpected %s status %d or oversized reply", cmd.Action, reply.Status)
		}
		return reply
	}
	for i := 1; i <= 12; i++ {
		run(fmt.Sprintf("create SKU-1001 2 reserve%d", i), 0)
		run(fmt.Sprintf("confirm ORD-%04d confirm%d 1", i, i), 0)
		run(fmt.Sprintf("dispatch ORD-%04d ship%d 2", i, i), 0)
	}
	// Spend the unreserved capacity on replayable conflicts. One ordinary
	// receipt per shipment must remain, so no partial batch can be accepted.
	for i := 0; i < 80; i++ {
		run(fmt.Sprintf("receive ORD-0001 3 excess%d 3", i), 3)
	}
	list := run("list", 0).Stdout
	if !strings.Contains(list, "12 left (12 reserved)") || strings.Count(list, "receive_min=2") != 10 ||
		strings.Contains(list, "create") || !strings.Contains(list, "Older: orderctl list 2") {
		t.Fatal("stale list actions, missing quantity bounds or missing page link")
	}
	if !strings.Contains(run("list 2", 0).Stdout, "Newer: orderctl list 1") ||
		!strings.Contains(run("receive ORD-0001 1 partial 3", 6).Stderr, "orderctl list") {
		t.Fatal("missing navigation or receipt limit guidance")
	}
	for i := 1; i <= 12; i++ {
		run(fmt.Sprintf("receive ORD-%04d 2 full%d 3", i, i), 0)
		run(fmt.Sprintf("settle ORD-%04d paid%d 4", i, i), 0)
	}
	if !strings.Contains(run("history", 0).Stdout, "#60 settle") ||
		!strings.Contains(run("history 6", 0).Stdout, "#1 create") {
		t.Fatal("incomplete fulfillment history")
	}
	run("list", 0)
}
