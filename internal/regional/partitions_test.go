package regional

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
)

const partitionSites = 6
const partitionRetries = 24

// Reuse the same operation IDs, worker, owners, event IDs, session, case and
// lineage across sites. Only the trusted binding, reply and trial differ.
func partitionID(n int64) string {
	return fmt.Sprintf("71000000-0000-4000-8000-%012d", n)
}

type partitionSite struct {
	scope           enterprise.EventScope
	input           Commit
	ledger          *Ledger
	trial           Change
	initial         Control
	control         Control
	lease           Lease
	count, position int64
}

func (p *partitionSite) event(n int64) Commit {
	in := p.input
	in.Input.Observation.EventID[15] = byte(n)
	in.Input.Observed = in.Input.Observed.Add(time.Duration(n) * time.Second)
	in.Input.Received = in.Input.Received.Add(time.Duration(n) * time.Second)
	in.Case = nil
	if n <= 3 {
		in.Case = &CaseRevision{ID: p.input.Case.ID, Revision: n, State: []string{"", "open", "closed", "revoked"}[n]}
	}
	return in
}

func (p *partitionSite) accept(ctx context.Context, l *Ledger, n int64, retry bool) (bool, error) {
	in := p.event(n)
	original := in.Reply
	first := in.Input.Received
	if retry {
		in.Reply.Body = "discarded"
		in.Input.Received = first.Add(time.Hour)
	}
	ack, err := l.Accept(ctx, p.scope, in)
	if err != nil || ack.Sequence != n || ack.Event.EventScope != p.scope ||
		ack.Reply != original || !ack.Event.Received.Equal(first) || ack.Event.ID != in.Input.Observation.EventID.String() {
		return false, fmt.Errorf("unexpected event acknowledgement seq=%d: %v", n, err)
	}
	return ack.Replayed, nil
}

// The caller assigns different receipt positions and rule cursors on purpose.
// Equal final totals alone could conceal a cursor advanced on the wrong site.
func (p *partitionSite) advance(ctx context.Context, index int, n int64, receipt bool) error {
	if n > 1 {
		replayed, err := p.accept(ctx, p.ledger, n, false)
		if err != nil || replayed {
			return fmt.Errorf("append seq=%d replay=%v: %v", n, replayed, err)
		}
	}
	p.count = n
	if n <= int64(index) {
		change := Change{Operation: partitionID(10 + n), Expected: p.control.Revision, Action: "rules", Cursor: n}
		next, replayed, err := p.ledger.Update(ctx, change)
		if err != nil || replayed || next.Writer != p.control.Writer || next.Rules != n ||
			next.Revision != p.control.Revision+1 || next.Trial != p.trial.Digest {
			return fmt.Errorf("rule cursor %d: %v", n, err)
		}
		p.control = next
	}
	if receipt {
		if err := p.ledger.Apply(ctx, p.lease, n); err != nil {
			return fmt.Errorf("receipt %d: %w", n, err)
		}
		p.position = n
	}
	return nil
}

func (p *partitionSite) verify(t *testing.T, parent context.Context, root *Ledger) Cut {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cut, err := root.Snapshot(ctx, p.scope)
	if err != nil || cut.Control != p.control || cut.Control.Scope != p.scope || cut.Epoch != p.lease.Epoch ||
		cut.Position != p.position || cut.Summary.Pending != p.count-p.position || cut.Summary.Events != p.count ||
		cut.Summary.Sessions != 1 || cut.Summary.CaseRevisions != min(int64(3), p.count) ||
		!validSHA(cut.ReceiptHead) || !validSHA(cut.Summary.Head) || !validSHA(cut.Control.Head) {
		t.Fatalf("site %s bounded cut mismatch: %+v %v", p.scope.Site, cut, err)
	}
	summary, err := root.Check(ctx, p.scope)
	if err != nil || cut.Summary != summary {
		t.Fatalf("site %s journal mismatch: %v", p.scope.Site, err)
	}
	return cut
}

func parallelPartitions(t *testing.T, n int, work func(int) error) {
	t.Helper()
	start := make(chan struct{})
	var wg sync.WaitGroup
	out := make([]error, n)
	for i := range n {
		wg.Go(func() {
			<-start
			out[i] = work(i)
		})
	}
	close(start)
	wg.Wait()
	for i, err := range out {
		if err != nil {
			t.Fatalf("submission %d: %v", i, err)
		}
	}
}

type partitionWitness struct {
	Frozen             [2]Cut
	BeforeDrain, Final [partitionSites]Cut
}

func TestRegionalPartitions(t *testing.T) {
	var reference partitionWitness
	t.Run("SQLite", func(t *testing.T) { reference = exercisePartitions(t, SQLite) })
	t.Run("PostgreSQL", func(t *testing.T) {
		got := exercisePartitions(t, Postgres)
		if reference != (partitionWitness{}) && got != reference {
			t.Fatal("control, receipt or event cuts differ across backends")
		}
	})
}

func exercisePartitions(t *testing.T, backend Backend) partitionWitness {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "partitions.db")
	open := func() *Ledger {
		t.Helper()
		db := apiDB(t, backend, path)
		db.SetMaxOpenConns(6)
		l, err := Open(ctx, db, backend)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	root, other := open(), open()
	const target = partitionSites - 1
	var sites [partitionSites]partitionSite
	var second [partitionSites]*Ledger
	for i := range sites {
		s, in := syntheticCommit()
		s.Region = []string{"apac", "emea", "americas"}[i/2]
		s.Site, s.Residency = fmt.Sprintf("site-%d", i+1), s.Region
		in.Authority.Directory.Binding = s.Binding
		in.Reply.Body = "synthetic-" + s.Site
		c, err := root.Enroll(ctx, s, ownerA, partitionID(1))
		if err != nil || c.Scope != s || c.Term != 1 || c.Revision != 1 {
			t.Fatal("enrollment", i, err)
		}
		sites[i] = partitionSite{scope: s, input: in, ledger: boundLedger(t, root, c.Writer),
			trial: Change{Operation: partitionID(2), Expected: 1, Action: "trial", Digest: editHash(s)}}
		second[i] = boundLedger(t, other, c.Writer)
	}
	type result struct {
		change                    Control
		replayChange, replayEvent bool
	}
	var initial [partitionSites * partitionRetries]result
	parallelPartitions(t, len(initial), func(k int) error {
		i := k % partitionSites
		p := &sites[i]
		l := p.ledger
		if (k/partitionSites)%2 == 1 {
			l = second[i]
		}
		c, replay, err := l.Update(ctx, p.trial)
		if err != nil || c.Scope != p.scope || c.Trial != p.trial.Digest || c.Revision != 2 || c.Term != 1 {
			return fmt.Errorf("trial: %v", err)
		}
		r, err := p.accept(ctx, l, 1, false)
		initial[k] = result{c, replay, r}
		return err
	})
	for i := range sites {
		p := &sites[i]
		p.initial, p.control = initial[i].change, initial[i].change
		var edits, events int
		for k := i; k < len(initial); k += partitionSites {
			if initial[k].change != p.initial {
				t.Fatal("decision changed on retry", i)
			}
			if !initial[k].replayChange {
				edits++
			}
			if !initial[k].replayEvent {
				events++
			}
		}
		if edits != 1 || events != 1 {
			t.Fatal("duplicate or missing effects", i, edits, events)
		}
		lease, err := p.ledger.Acquire(ctx, p.scope, partitionID(3), 4*time.Minute)
		if err != nil || lease.Scope != p.scope || lease.Epoch != 2 || lease.Position != 0 {
			t.Fatal("site lease", i, err)
		}
		p.lease, p.count = lease, 1
	}
	t.Logf("regions=3 sites=%d attempts_per_site=%d handles=2 trials=6 accepted=6 replays_per_kind=%d", len(sites), partitionRetries, len(initial)-len(sites))
	for i := range sites {
		p, q := &sites[i], &sites[(i+1)%len(sites)]
		before, peer := p.verify(t, ctx, root), q.verify(t, ctx, root)
		rejectPartitionMix(t, ctx, root, p, q, peer)
		if p.verify(t, ctx, root) != before || q.verify(t, ctx, root) != peer {
			t.Fatal("scope rejection changed a cut", i)
		}
	}
	round := func(n int64, active int) {
		t.Helper()
		parallelPartitions(t, active, func(i int) error {
			receipt := n <= int64(i) && (i != target || n%2 == 1)
			return sites[i].advance(ctx, i, n, receipt)
		})
		for i := range active {
			sites[i].verify(t, ctx, root)
		}
	}
	round(1, len(sites))
	round(2, len(sites))
	var witness partitionWitness
	p := &sites[target]
	original := p.ledger
	for j, nextOwner := range []string{ownerB, ownerA} {
		waiting := int64(2 + j*2)
		before := p.verify(t, ctx, root)
		frozen, err := p.ledger.Freeze(ctx, before, nextOwner, partitionID(20+waiting))
		if err != nil || frozen.Position != waiting-1 || frozen.Summary != before.Summary || frozen.Control.Target != nextOwner ||
			frozen.Epoch != before.Epoch+1 || frozen.ReceiptHead != before.ReceiptHead {
			t.Fatal("freeze", j, err)
		}
		witness.Frozen[j] = frozen
		rejectStoppedPartition(t, ctx, p.ledger, p, waiting)
		// These five commits, including one in the same region, finish before
		// activation. None is deferred until the frozen site becomes writable.
		round(waiting+1, target)
		if now, err := root.Snapshot(ctx, p.scope); err != nil || now != frozen {
			t.Fatal("frozen partition changed", j, err)
		}
		swapped := frozen
		swapped.ReceiptHead = sites[0].verify(t, ctx, root).ReceiptHead
		if _, err := root.Activate(ctx, swapped, nextOwner, partitionID(30+waiting), partitionID(40+waiting)); !errors.Is(err, ErrConflict) {
			t.Fatal("foreign receipt head accepted", err)
		}
		// The witness is a fixed synthetic coordinator decision. There is no
		// second physical database or claim of external fencing in this test.
		active, err := root.Activate(ctx, frozen, nextOwner, partitionID(30+waiting), partitionID(40+waiting))
		if err != nil || active.Control.Owner != nextOwner || active.Control.Target != "" || active.Control.Term != int64(j+2) ||
			active.Epoch != frozen.Epoch+1 || active.Position != frozen.Position || active.Summary != before.Summary || active.ReceiptHead != frozen.ReceiptHead {
			t.Fatal("activation", j, err)
		}
		rejectStoppedPartition(t, ctx, p.ledger, p, waiting)
		if j == 1 {
			rejectStoppedPartition(t, ctx, original, p, waiting)
		}
		p.control = active.Control
		p.ledger = boundLedger(t, root, active.Control.Writer)
		newLease, err := p.ledger.Acquire(ctx, p.scope, partitionID(3), 4*time.Minute)
		if err != nil || newLease.Position != waiting-1 || newLease.Epoch != active.Epoch+1 {
			t.Fatal("resume checkpoint", err)
		}
		if err := p.ledger.Apply(ctx, p.lease, waiting); !errors.Is(err, ErrFenced) {
			t.Fatal("old lease accepted under new owner", err)
		}
		p.lease = newLease
		if err := p.ledger.Apply(ctx, p.lease, waiting); err != nil {
			t.Fatal(err)
		}
		p.position = waiting
		if err := p.advance(ctx, target, waiting+1, true); err != nil {
			t.Fatal(err)
		}
		p.verify(t, ctx, root)
		t.Logf("handoff=%d term=%d resumed=%d other_sites_committed_while_frozen=%d", j+1, p.control.Term, newLease.Position, target)
		if j == 0 {
			round(4, len(sites))
		}
	}

	for i := range sites {
		p := &sites[i]
		cut := p.verify(t, ctx, root)
		if cut.Position != int64(i) || cut.Control.Rules != int64(i) || cut.Summary.Events != 5 || cut.Summary.Pending != int64(5-i) {
			t.Fatal("shared cursor", i)
		}
		term, epoch, revision := int64(1), int64(2), int64(2+i)
		if i == target {
			term, epoch, revision = 3, 8, revision+4
		}
		if cut.Control.Term != term || cut.Control.Owner != ownerA || cut.Epoch != epoch || cut.Control.Revision != revision {
			t.Fatal("unexpected owner, worker epoch or control revision", i)
		}
		witness.BeforeDrain[i] = cut
	}
	provePartitionRollback(t, ctx, root, witness.BeforeDrain, target)
	for _, h := range []*Ledger{root, other} {
		if err := h.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	root = open()
	for i := range sites {
		p := &sites[i]
		p.ledger = boundLedger(t, root, p.control.Writer)
		if p.verify(t, ctx, root) != witness.BeforeDrain[i] {
			t.Fatal("reopen mismatch", i)
		}
		if _, err := p.ledger.Acquire(ctx, p.scope, p.lease.Worker, time.Minute); !errors.Is(err, ErrFenced) {
			t.Fatal("reopen displaced a live worker", i, err)
		}
		c, repeat, err := p.ledger.Update(ctx, p.trial)
		if err != nil || !repeat || c != p.initial {
			t.Fatal("replay changed initial decision", i, err)
		}
		for n := int64(1); n <= 5; n++ {
			if retried, err := p.accept(ctx, p.ledger, n, true); err != nil || !retried {
				t.Fatal("replay", i, n, err)
			}
		}
		if p.verify(t, ctx, root) != witness.BeforeDrain[i] {
			t.Fatal("replay changed a cut", i)
		}
	}
	parallelPartitions(t, len(sites), func(i int) error {
		p := &sites[i]
		for p.position < 5 {
			if err := p.ledger.Apply(ctx, p.lease, p.position+1); err != nil {
				return err
			}
			p.position++
		}
		return nil
	})
	var total Summary
	for i := range sites {
		final := sites[i].verify(t, ctx, root)
		if final.Summary.Pending != 0 || final.Position != 5 || final.Control != witness.BeforeDrain[i].Control ||
			final.Summary.Head != witness.BeforeDrain[i].Summary.Head {
			t.Fatal("drain changed accepted effects", i)
		}
		for j := 0; j < i; j++ {
			prior := witness.Final[j]
			if prior.Summary.Head == final.Summary.Head || prior.Control.Head == final.Control.Head || prior.ReceiptHead == final.ReceiptHead {
				t.Fatal("sites shared a journal head", i, j)
			}
		}
		total.Events += final.Summary.Events
		total.CaseRevisions += final.Summary.CaseRevisions
		total.Sessions += final.Summary.Sessions
		witness.Final[i] = final
	}
	t.Logf("reopened positions=0,1,2,3,4,5 rules=0,1,2,3,4,5 replays=%d events=%d sessions=%d case_revisions=%d pending=0", total.Events, total.Events, total.Sessions, total.CaseRevisions)
	return witness
}

// Read the same transaction on all six scopes. A single missing receipt
// invalidates its site's cut while leaving every neighboring cut intact.
// Never commit the broken fixture.
func provePartitionRollback(t *testing.T, parent context.Context, root *Ledger, saved [partitionSites]Cut, target int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	tx, err := root.begin(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	scope := saved[target].Control.Scope
	res, err := tx.ExecContext(ctx, "DELETE FROM regional_receipts WHERE site=$1 AND seq=3", partition(scope))
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatal("missing synthetic receipt", n, err)
	}
	for i, expected := range saved {
		got, err := root.snapshot(ctx, tx, expected.Control.Scope)
		if i == target {
			if !errors.Is(err, ErrIntegrity) || got != (Cut{}) {
				t.Fatal("accepted an incomplete receipt chain", err)
			}
		} else if err != nil || got != expected {
			t.Fatal("receipt gap affected another site", i, err)
		}
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if recovered, err := root.Snapshot(ctx, scope); err != nil || recovered != saved[target] {
		t.Fatal("failed to recover the original receipt chain", err)
	}
	t.Logf("receipt_gap_rejected=1 unaffected_sites=%d restored_cut=true", len(saved)-1)
}

func rejectPartitionMix(t *testing.T, ctx context.Context, root *Ledger, p, q *partitionSite, peer Cut) {
	t.Helper()
	if _, err := p.ledger.Accept(ctx, q.scope, q.event(1)); !errors.Is(err, ErrFenced) {
		t.Fatal("writer reached another site", err)
	}
	if _, err := p.ledger.Accept(ctx, p.scope, q.event(1)); !errors.Is(err, enterprise.ErrScope) {
		t.Fatal("foreign authority", err)
	}
	wrong := p.scope
	wrong.Region = "other"
	if s, err := root.Check(ctx, wrong); !errors.Is(err, enterprise.ErrScope) || s != (Summary{}) {
		t.Fatal("foreign region exposed a summary", err)
	}
	if cut, err := root.Snapshot(ctx, wrong); !errors.Is(err, ErrFenced) || cut != (Cut{}) {
		t.Fatal("foreign region exposed a cut", err)
	}
	if err := p.ledger.Apply(ctx, q.lease, 1); !errors.Is(err, ErrFenced) {
		t.Fatal("foreign lease", err)
	}
	if _, err := p.ledger.Freeze(ctx, peer, ownerB, partitionID(90)); !errors.Is(err, ErrFenced) {
		t.Fatal("foreign freeze", err)
	}
	conflict := p.event(1)
	conflict.Input.Observation.Method = "HEAD"
	if _, err := p.ledger.Accept(ctx, p.scope, conflict); !errors.Is(err, ErrConflict) {
		t.Fatal("event conflict", err)
	}
	if _, _, err := p.ledger.Update(ctx, q.trial); !errors.Is(err, ErrConflict) {
		t.Fatal("operation conflict", err)
	}
}

func rejectStoppedPartition(t *testing.T, ctx context.Context, old *Ledger, p *partitionSite, waiting int64) {
	t.Helper()
	if _, err := old.Accept(ctx, p.scope, p.event(waiting+1)); !errors.Is(err, ErrFenced) {
		t.Fatal("old event writer", err)
	}
	if _, _, err := old.Update(ctx, p.trial); !errors.Is(err, ErrFenced) {
		t.Fatal("old edit writer", err)
	}
	if _, err := old.Acquire(ctx, p.scope, p.lease.Worker, time.Minute); !errors.Is(err, ErrFenced) {
		t.Fatal("old claim", err)
	}
	if err := old.Apply(ctx, p.lease, waiting); !errors.Is(err, ErrFenced) {
		t.Fatal("old receipt writer", err)
	}
}
