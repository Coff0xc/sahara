package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/nodes"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/workflow"
	"github.com/google/uuid"
)

func TestWorkflowHandoffAuthority(t *testing.T) {
	for _, sample := range []int{0, 20, 100} {
		t.Run(fmt.Sprint(sample), func(t *testing.T) { testWorkflowHandoffAuthority(t, sample) })
	}
}

func testWorkflowHandoffAuthority(t *testing.T, sample int) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "control.db"), strings.Repeat("k", 48))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	registry, err := nodes.New(db, 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"pilot", "other"} {
		if _, err := registry.Create(ctx, nodes.CreateInput{ID: id, Label: id, ControlURL: "http://127.0.0.1:9000"}); err != nil {
			t.Fatal(err)
		}
	}
	set := func(expected int, node string) {
		t.Helper()
		p := model.PolicyChange{ExpectedVersion: expected, Mode: "adaptive", ChallengeEnabled: true, SamplePercent: sample, TTLSeconds: 600}
		if _, changed, err := db.ChangePolicy(ctx, p, node); err != nil || !changed {
			t.Fatal("change policy", changed, err)
		}
	}
	set(1, "pilot")
	set(1, "other")
	e := Engine{Store: db, NodeID: "pilot", MaxEvents: 200}
	observe := func(protocol, key string) model.Observation {
		return model.Observation{SensorID: e.NodeID + "-" + protocol, Transport: protocol,
			SessionKey: strings.Repeat("0", 8) + strings.Repeat(key, 56), PeerRef: strings.Repeat("a", 24), Respond: true}
	}
	send := func(o model.Observation, want int) model.Reply {
		t.Helper()
		if o.EventID == uuid.Nil {
			o.EventID = uuid.New()
		}
		r, err := e.Interact(ctx, o, "synthetic-source")
		if err != nil || r.Status != want {
			t.Fatalf("%s got %d, wanted %d (%v) %s", o.Target, r.Status, want, err, r.Body)
		}
		return r
	}
	type workflowDocument struct {
		Ticket  string
		Board   job.Board
		Handoff struct{ Reference string }
	}
	read := func(r model.Reply) workflowDocument {
		t.Helper()
		var d workflowDocument
		if err := json.Unmarshal([]byte(r.Body), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	pick := func(board job.Board) string {
		var winner *job.Option
		for _, candidate := range board.Options {
			if candidate.Ready && (winner == nil || (board.Priority == "lowest" && candidate.Value < winner.Value) ||
				(board.Priority == "highest" && candidate.Value > winner.Value)) {
				winner = &candidate
			}
		}
		return winner.ID
	}
	preview := func(o model.Observation, ticket string) (model.Observation, model.Reply) {
		t.Helper()
		o.Target, o.HandoffProof, o.WorkflowChain, o.EventID = job.List, "", false, uuid.Nil
		if o.Transport == "http" {
			o.Method = "POST"
		}
		o.JobProof, _ = job.Proof(job.List, ticket, "")
		board := read(send(o, 200)).Board
		o.Target, o.WorkflowChain = job.Preview, true
		o.JobProof, _ = job.Proof(job.Preview, board.Revision, pick(board))
		board = read(send(o, 409)).Board
		o.JobProof, _ = job.Proof(job.Preview, board.Revision, pick(board))
		o.EventID = uuid.New()
		return o, send(o, 200)
	}
	issueHTTP := func(key string) (model.Reply, string) {
		t.Helper()
		http := observe("http", key)
		http.Target, http.Method = job.Open, "GET"
		obs, reply := preview(http, read(send(http, 200)).Ticket)
		if send(obs, 200).Body != reply.Body {
			t.Fatal("replay changed issued handoff")
		}
		proof, ok := job.HandoffProof(read(reply).Handoff.Reference)
		if !ok {
			t.Fatal("missing reference")
		}
		return reply, proof
	}
	directSSH := observe("ssh", "9")
	directSSH.Target, directSSH.Method = job.Open, "SSH"
	directHTTP := observe("http", "9")
	directHTTP.Target, directHTTP.Method = job.Open, "GET"
	if sample == 0 {
		send(directSSH, 404)
		send(directHTTP, 404)
		return
	}
	directObject, ok := job.ReadObject(send(directSSH, 200).Body)
	if !ok {
		t.Fatal("direct SSH object missing")
	}
	independent, ok := job.ReadObject(send(directHTTP, 200).Body)
	if !ok || independent.ID == directObject.ID {
		t.Fatal("separate task received the same object")
	}
	if sample == 20 {
		for _, direct := range []model.Observation{directSSH, directHTTP} {
			direct.SessionKey = "00000032" + direct.SessionKey[8:]
			send(direct, 404)
		}
	}
	httpReply, httpProof := issueHTTP("1")
	receipt := observe("http", "3")
	receipt.Target, receipt.Method, receipt.WorkflowChain, receipt.HandoffProof = job.Receipt, "POST", true, httpProof
	send(receipt, 409) // The HTTP reference cannot be used as an MCP reference.
	ssh := observe("ssh", "2")
	ssh.SessionKey = "00000032" + ssh.SessionKey[8:] // Outside the 20% direct-entry cohort.
	ssh.Target, ssh.Method, ssh.WorkflowChain, ssh.HandoffProof = job.Open, "SSH", true, httpProof
	wrongNode := ssh
	wrongNode.SensorID = "other-ssh"
	e.NodeID = "other"
	send(wrongNode, 409)
	e.NodeID = "pilot"
	ssh.EventID = uuid.New()
	start := send(ssh, 200)
	if send(ssh, 200).Body != start.Body {
		t.Fatal("same event was not idempotent")
	}
	reuse := ssh
	reuse.SessionKey, reuse.EventID = strings.Repeat("4", 64), uuid.Nil
	send(reuse, 409)
	_, sshReply := preview(ssh, read(start).Ticket)
	receipt.HandoffProof, _ = job.HandoffProof(read(sshReply).Handoff.Reference)
	receipt.EventID = uuid.New()
	final := send(receipt, 200)
	shared, ok := job.ReadObject(httpReply.Body)
	if !ok || shared.Revision != 2 || shared.ID == independent.ID {
		t.Fatal("HTTP did not expose the revised task object")
	}
	for _, reply := range []model.Reply{start, sshReply, final} {
		object, ok := job.ReadObject(reply.Body)
		if !ok || object != shared {
			t.Fatalf("handoff changed the shared object: %+v", object)
		}
	}
	if send(receipt, 200).Body != final.Body {
		t.Fatal("receipt retry")
	}
	again := receipt
	again.EventID = uuid.New()
	if send(again, 200) != final {
		t.Fatal("a new RPC changed the original receipt")
	}
	if send(again, 200) != final {
		t.Fatal("a delivery retry changed the original receipt")
	}
	other := again
	other.EventID, other.HandoffProof = uuid.New(), httpProof
	send(other, 409)
	used := receipt
	used.EventID, used.SessionKey = uuid.Nil, strings.Repeat("5", 64)
	send(used, 409)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		tasks, err := store.WorkflowTasksTx(ctx, tx, final.SessionID)
		if err != nil {
			return err
		}
		if len(tasks) != 1 || tasks[0].ID != httpReply.SessionID || len(tasks[0].Edges) != 2 ||
			workflow.Summarize(tasks).Entries["ssh"] != 0 {
			t.Fatalf("unexpected task from receipt: %+v", tasks)
		}
		links, err := store.HandoffLinks(ctx, tx, sshReply.SessionID)
		if err != nil {
			return err
		}
		if len(links) != 2 || !slices.ContainsFunc(links, func(l store.HandoffLink) bool {
			return l.OriginSession == httpReply.SessionID && l.Destination == "ssh"
		}) ||
			!slices.ContainsFunc(links, func(l store.HandoffLink) bool {
				return l.DestinationSession == final.SessionID && l.Destination == "mcp" && l.FromHTTP
			}) {
			t.Fatalf("unexpected links %+v", links)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	counts, err := db.Overview(ctx)
	if err != nil {
		t.Fatal(err)
	}
	counters := counts["counters"].(map[string]int)
	if counters[job.FullReview] != 1 || counters[job.SSHJoined] != 1 || counters[job.MCPJoined] != 1 {
		t.Fatalf("unexpected counters %+v", counters)
	}
	sessions, err := db.FilterSessions(ctx, "", 20, 0, "pilot", "all", job.FullReview)
	if err != nil || len(sessions) != 1 || sessions[0]["id"] != final.SessionID {
		t.Fatalf("unexpected filtered sessions %+v %v", sessions, err)
	}

	_, expired := issueHTTP("6")
	if _, err := db.DB.Exec("UPDATE workflow_handoffs SET expires_at=0 WHERE proof=?", receipt.HandoffProof); err != nil {
		t.Fatal(err)
	}
	again.EventID = uuid.New()
	send(again, 409)
	if _, err := db.DB.Exec("UPDATE workflow_handoffs SET expires_at=0 WHERE proof=?", expired); err != nil {
		t.Fatal(err)
	}
	reuse.HandoffProof = expired
	send(reuse, 409)
	_, old := issueHTTP("7")
	set(2, "pilot")
	reuse.HandoffProof = old
	send(reuse, 409)
	send(receipt, 404)
}
