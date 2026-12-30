package terminal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/evidence"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/simflow"
	"golang.org/x/crypto/ssh"
)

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
	session.Stdin = strings.NewReader("help\norderctl help\norderctl list\n" +
		"orderctl create SKU-1001 2 test-create\norderctl list\n" +
		"orderctl update ORD-0001 3 test-update 1\norderctl list\nexit\n")
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	if err := waitSession(t, session); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"orderctl list", "orderctl create SKU-1001 2 r1", "SKU-1001 available=24 reserved=0",
		"ORD-0001 SKU-1001 qty=2 state=draft rev=1", "SKU-1001 available=22 reserved=2",
		"ORD-0001 SKU-1001 qty=3 state=draft rev=2", "SKU-1001 available=21 reserved=3"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing PTY response %q", want)
		}
	}

	// Each exec is a fresh channel. Only the underlying connection owns the book.
	attempts := 5
	run := func(c *ssh.Client, line string, exit int, expected ...string) {
		t.Helper()
		attempts++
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
			if !strings.Contains(string(body), want) {
				t.Fatalf("missing exec response %q", want)
			}
		}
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
	result, handled := state.executeOrder(fixtureShell(t), line, strings.Fields(line), time.Now(), nil)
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
