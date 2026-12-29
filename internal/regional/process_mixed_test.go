package regional

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/google/uuid"
)

func TestRegionalMixedProcesses(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) { mixedProcesses(t, SQLite) })
	t.Run("PostgreSQL", func(t *testing.T) { mixedProcesses(t, Postgres) })
}

// These barriers are inherited pipes. The HTTP surface has no crash command,
// test endpoint, worker settings, or access to process-control messages.
func signalAPI(t *testing.T, p *processAPI, command, want string) {
	t.Helper()
	if command != "" {
		if _, err := fmt.Fprintln(p.input, command); err != nil {
			t.Fatal(err)
		}
	}
	line, err := p.output.ReadString('\n')
	if err != nil || strings.TrimSpace(line) != want {
		t.Fatal("missing API barrier", want, err)
	}
}

func mixedProcesses(t *testing.T, b Backend) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "process-api.db")
	root, err := Open(ctx, apiDB(t, b, path), b)
	if err != nil {
		t.Fatal(err)
	}
	scope, sample := syntheticCommit()
	grant, err := root.Enroll(ctx, scope, ownerA, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	owner := boundLedger(t, root, grant.Writer)
	first := startProcessAPI(t, ctx, b, path, grant.Writer)
	peer := startProcessAPI(t, ctx, b, path, grant.Writer)
	if first.url == peer.url || first.cfg.Instance == peer.cfg.Instance {
		t.Fatal("shared API endpoint or identity")
	}

	event := func(seq byte) enterprise.EventInput {
		e := sample.Input
		e.Observation.EventID[15] = seq
		return e
	}
	ack := func(r processResponse, seq byte, replay bool) {
		t.Helper()
		var reply Result
		if r.err != nil || r.status != 200 || r.replay != replay || json.Unmarshal(r.body, &reply) != nil ||
			reply.Replayed != replay || reply.Sequence != int64(seq) || reply.Reply != sample.Reply ||
			reply.Event.ID != event(seq).Observation.EventID.String() {
			t.Fatal("unexpected durable receipt", seq, replay, r.status, r.err)
		}
	}
	snapshot := func(position, epoch, events, term int64) Cut {
		t.Helper()
		c, err := root.Snapshot(ctx, scope)
		if err != nil || c.Position != position || c.Epoch != epoch || c.Summary.Events != events ||
			c.Summary.Pending != events-position || c.Summary.Sessions != 1 || c.Summary.CaseRevisions != 1 ||
			c.Control.Term != term || !validSHA(c.ReceiptHead) {
			t.Fatal("inconsistent cut", position, epoch, events, term, err)
		}
		return c
	}
	trial := Change{Operation: uuid.NewString(), Action: "trial", Expected: 1, Digest: strings.Repeat("a", 64)}
	if first.expect(t, ctx, "/changes", trial, 200).replay || !peer.expect(t, ctx, "/changes", trial, 200).replay {
		t.Fatal("non-idempotent trial")
	}
	ack(first.expect(t, ctx, "/observations", event(1), 200), 1, false)
	before := snapshot(0, 1, 1, 1)
	if first.metrics(t, ctx).Commits != 2 || peer.metrics(t, ctx).Replays != 1 {
		t.Fatal("incorrect API source metrics")
	}
	signalAPI(t, first, "withhold", "armed")
	signalAPI(t, first, "watch", "watching")
	signalAPI(t, peer, "watch", "watching")
	lost, retry := make(chan processResponse, 1), make(chan processResponse, 1)
	watchStart := time.Now()
	var recovered Cut
	running := func(workerA, workerB int) {
		pids := map[int]bool{}
		for _, id := range []int{os.Getpid(), first.cmd.Process.Pid, peer.cmd.Process.Pid, workerA, workerB} {
			if id <= 0 || pids[id] {
				t.Fatal("shared worker or API process")
			}
			pids[id] = true
		}
		// The first worker has staged receipt 1 and still holds the write
		// lock. Both independent API pools must read only committed data.
		for _, api := range []*processAPI{first, peer} {
			var seen Control
			if json.Unmarshal(api.expect(t, ctx, "/state", nil, 200).body, &seen) != nil || seen != before.Control {
				t.Fatal("wrong control snapshot")
			}
		}
		dirty := snapshot(0, 2, 1, 1)
		if dirty.ReceiptHead != before.ReceiptHead || dirty.Summary != before.Summary {
			t.Fatal("uncommitted receipt visible")
		}
		go func() { lost <- first.call(ctx, "/observations", event(2), true) }()
		go func() { retry <- peer.call(ctx, "/observations", event(1), true) }()
		signalAPI(t, first, "", "entered")
		signalAPI(t, peer, "", "entered")
		// Each server acknowledged entry on its own pipe before the parent
		// lets the first worker exit. No sleeps stand in for overlap.
		select {
		case <-lost:
			t.Fatal("new write completed before rollback")
		case <-retry:
			t.Fatal("replay completed before rollback")
		default:
		}
	}
	stopped := func() {
		if r := <-lost; r.err == nil || ctx.Err() != nil {
			t.Fatal("missing lost HTTP receipt", r.status)
		}
		var exit *exec.ExitError
		if !errors.As(first.cmd.Wait(), &exit) || exit.ExitCode() != 44 {
			t.Fatal("unexpected API exit")
		}
		ack(<-retry, 1, true)
		ack(peer.expect(t, ctx, "/observations", event(2), 200), 2, true)
		conflict := event(2)
		conflict.Observation.Method = "HEAD"
		peer.expect(t, ctx, "/observations", conflict, 409)
		recovered = snapshot(1, 3, 2, 1)
		if recovered.ReceiptHead == before.ReceiptHead || recovered.Control != before.Control {
			t.Fatal("lost worker receipt or trial")
		}
	}
	lease := runObservedOverlap(t, ctx, owner, path, scope, running, stopped)
	resumed := snapshot(2, 4, 2, 1)
	if resumed.ReceiptHead == recovered.ReceiptHead || resumed.Summary.Head != recovered.Summary.Head ||
		!errors.Is(owner.Apply(ctx, lease, 2), ErrFenced) {
		t.Fatal("checkpoint applied twice")
	}
	t.Logf("api_processes=2 worker_processes=2 concurrent_handlers=2 exits=41,42,44 positions=0,1,2 stale_rejoin_effects=0 elapsed_ms=%d", time.Since(watchStart).Milliseconds())

	// Keep the surviving old API live throughout handoff. A new event
	// invalidates the previous cut even though its receipt head is unchanged.
	ack(peer.expect(t, ctx, "/observations", event(3), 200), 3, false)
	if _, err = owner.Freeze(ctx, resumed, ownerB, uuid.NewString()); !errors.Is(err, ErrConflict) {
		t.Fatal("stale cut accepted", err)
	}
	handoff := snapshot(2, 4, 3, 1)
	if handoff.ReceiptHead != resumed.ReceiptHead {
		t.Fatal("unprocessed event changed receipt head")
	}
	grantB := Writer{scope, ownerB, 2}
	replacement := startProcessAPI(t, ctx, b, path, grantB)
	replacement.expect(t, ctx, "/observations", event(4), 409)
	frozen, err := owner.Freeze(ctx, handoff, ownerB, uuid.NewString())
	if err != nil || frozen.Epoch != 5 || frozen.ReceiptHead != handoff.ReceiptHead {
		t.Fatal("freeze", err)
	}
	for _, api := range []*processAPI{peer, replacement} {
		api.expect(t, ctx, "/observations", event(4), 409)
	}
	if !errors.Is(owner.Apply(ctx, lease, 3), ErrFenced) {
		t.Fatal("worker active during freeze")
	}
	activated, err := root.Activate(ctx, frozen, ownerB, uuid.NewString(), uuid.NewString())
	if err != nil || activated.Epoch != 6 || activated.Control.Writer != grantB || activated.ReceiptHead != frozen.ReceiptHead {
		t.Fatal("activate", err)
	}
	peer.expect(t, ctx, "/observations", event(4), 409)
	if !errors.Is(owner.Apply(ctx, lease, 3), ErrFenced) {
		t.Fatal("former worker active after handoff")
	}
	ack(replacement.expect(t, ctx, "/observations", event(3), 200), 3, true)
	ack(replacement.expect(t, ctx, "/observations", event(4), 200), 4, false)
	ack(replacement.expect(t, ctx, "/observations", event(4), 200), 4, true)
	next := boundLedger(t, root, grantB)
	token, err := next.Acquire(ctx, scope, uuid.NewString(), time.Minute)
	if err != nil || token.Position != 2 || token.Epoch != 7 {
		t.Fatal("lease discontinuity", err)
	}
	if !errors.Is(next.Apply(ctx, token, 4), ErrFenced) {
		t.Fatal("skipped outstanding receipt")
	}
	for _, seq := range []int64{3, 4} {
		if err = next.Apply(ctx, token, seq); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(next.Apply(ctx, token, seq), ErrFenced) {
			t.Fatal("duplicate checkpoint", seq)
		}
	}
	final := snapshot(4, 7, 4, 2)
	if final.Control.Revision != 4 || final.Control.Trial != trial.Digest || final.ReceiptHead == resumed.ReceiptHead {
		t.Fatal("trial or receipts lost")
	}
	for i, want := range []int64{3, 4, 7, 7} {
		var epoch int64
		var id string
		err = root.db.QueryRowContext(ctx, "SELECT epoch,event FROM regional_receipts WHERE site=$1 AND seq=$2", partition(scope), i+1).Scan(&epoch, &id)
		if err != nil || epoch != want || id != event(byte(i+1)).Observation.EventID.String() {
			t.Fatal("mismatched receipt", i+1, err)
		}
	}
	if m := peer.metrics(t, ctx); m.Commits != 1 || m.Replays != 3 || m.Refused != 3 {
		t.Fatal("old peer totals", m)
	}
	if m := replacement.metrics(t, ctx); m.Commits != 1 || m.Replays != 2 || m.Refused != 2 {
		t.Fatal("replacement totals", m)
	}
	peer.stop(t)
	replacement.stop(t)
	if c := snapshot(4, 7, 4, 2); c != final {
		t.Fatal("changed state after shutdown")
	}
	t.Log("writer_terms=1,2 receipt_epochs=3,4,7,7 checkpoint=4 events=4 cases=1 pending=0 old_api=409")
}
