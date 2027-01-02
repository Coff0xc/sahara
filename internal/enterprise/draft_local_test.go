package enterprise

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func modelGrant(g *DraftAuthority) {
	g.Local = &DraftModel{Name: "synthetic-ranker", Port: 39999, Enabled: true, Revision: strings.Repeat("b", 64)}
	g.MaxCalls = 4
	g.MaxMicros = 9
}

func TestLocalDraftBudgetDurableAndShared(t *testing.T) {
	l, now := newDraftSite(t, modelGrant)
	ctx := t.Context()
	calls := atomic.Int32{}
	choose := func(_ context.Context, m DraftModel, _ time.Duration, p *DraftPrompt, choices []string) (string, error) {
		if !m.Enabled || p == nil || len(choices) != 2 {
			return "", ErrDraft
		}
		calls.Add(1)
		return "cross_check", nil
	}
	other, err := OpenDraftLab(ctx, l.dir, l.calendar.Binding, now)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	var group sync.WaitGroup
	var accepted atomic.Int32
	for _, handle := range []*DraftLab{l, other} {
		group.Go(func() {
			item, err := handle.ProposeLocal(ctx, now, choose)
			if err != nil {
				t.Error(err)
				return
			}
			b := item.Batch
			if b.Generator != modelRanker || b.ModelRevision != l.guard.Local.Revision || b.Measured != nil || b.Estimated != 3*int64(b.Calls) || len(b.Documents) != 100 || item.State != "pending" {
				t.Error("unexpected model accounting")
			}
			accepted.Add(int32(b.Accepted))
		})
	}
	group.Wait()
	if calls.Load() != 3 || accepted.Load() != 3 {
		t.Fatalf("budget %d/%d", calls.Load(), accepted.Load())
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenDraftLab(ctx, l.dir, l.calendar.Binding, now)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	q, err := reopened.DraftQueue(ctx, now)
	if err != nil || q.Allowance == nil || q.Allowance.Reserved != 3 || q.Allowance.Remaining != 0 || q.Allowance.ReservedMicros != 9 {
		t.Fatal("accounting", err, q.Allowance)
	}
	b, err := reopened.ProposeLocal(ctx, now, choose)
	if err != nil || b.Batch.Calls != 0 || b.Batch.Documents[0].Source != "budget" || calls.Load() != 3 {
		t.Fatal("reopened budget", err)
	}
	sha := approvedDraft(t, reopened, now)
	preview, err := reopened.PreviewLocalRemediation(ctx, now, sha, choose)
	if err != nil || !preview.Plan.ManualOnly || calls.Load() != 3 {
		t.Fatal("cross-action budget", err)
	}
}

func TestLocalDraftFailureAndSwitch(t *testing.T) {
	l, now := newDraftSite(t, modelGrant)
	ctx := t.Context()
	count := 0
	choose := func(_ context.Context, m DraftModel, _ time.Duration, _ *DraftPrompt, _ []string) (string, error) {
		count++
		g := l.guard
		m.Enabled = false
		g.Local = &m
		labWrite(t, l.dir, "sahara-ai-authority.json", g)
		return "unapproved", nil
	}
	item, err := l.ProposeLocal(ctx, now, choose)
	if err != nil || count != 1 || item.Batch.Accepted != 0 || item.Batch.Documents[0].Source != "invalid" || item.Batch.Documents[1].Source != "offline" {
		t.Fatal(err, count)
	}
	q, err := l.DraftQueue(ctx, now)
	if err != nil || q.Allowance.Remaining != 0 || q.Allowance.Reserved != 3 {
		t.Fatal("ambiguous failure restored quota", err)
	}
	if _, err = l.ProposeLocal(ctx, now, choose); !errors.Is(err, ErrPolicy) || count != 1 {
		t.Fatal("stopped model called", err)
	}
	if _, err = l.Propose(ctx, now, nil); err != nil {
		t.Fatal("template fallback", err)
	}
}

func TestLocalDraftReservationBeforeWork(t *testing.T) {
	l, now := newDraftSite(t, modelGrant)
	ctx := t.Context()
	if _, err := l.db.ExecContext(ctx, "CREATE TRIGGER deny_model BEFORE INSERT ON lab_audit BEGIN SELECT RAISE(ABORT,'stop'); END"); err != nil {
		t.Fatal(err)
	}
	invoked := atomic.Bool{}
	if _, err := l.ProposeLocal(ctx, now, func(context.Context, DraftModel, time.Duration, *DraftPrompt, []string) (string, error) {
		invoked.Store(true)
		return "", ErrDraft
	}); err == nil || invoked.Load() {
		t.Fatal("sent before a durable reservation")
	}
	if _, err := l.db.ExecContext(ctx, "DROP TRIGGER deny_model"); err != nil {
		t.Fatal(err)
	}
	canceled, stop := context.WithCancel(ctx)
	_, err := l.ProposeLocal(canceled, now, func(context.Context, DraftModel, time.Duration, *DraftPrompt, []string) (string, error) {
		stop()
		return "", context.Canceled
	})
	stop()
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	q, err := l.DraftQueue(ctx, now)
	if err != nil || q.Allowance.Reserved != 3 || len(q.Pending) != 0 {
		t.Fatal("cancellation cannot refund the reservation", err)
	}
}

func TestLocalRemediationStaleApprovalAndNoWriteLock(t *testing.T) {
	l, now := newDraftSite(t, modelGrant)
	ctx := t.Context()
	sha := approvedDraft(t, l, now)
	choose := func(child context.Context, m DraftModel, _ time.Duration, p *DraftPrompt, choices []string) (string, error) {
		if p != nil || len(choices) < 2 {
			return "", ErrDraft
		}
		// A separate read through the same one-connection pool must complete.
		if _, err := l.DraftQueue(child, now); err != nil {
			return "", err
		}
		return "rebuild_index", nil
	}
	// Exercise a Unix-second boundary without sleeping.
	now = now.Add(time.Second - time.Nanosecond)
	previewStarted := time.Now()
	plan, err := l.PreviewLocalRemediation(ctx, now, sha, choose)
	if err != nil || plan.Plan.Action != "rebuild_index" || plan.Plan.ManualOnly || plan.Plan.Source != modelRanker {
		t.Fatal(plan, err)
	}
	// Preview timestamps its audit records using elapsed time. Keep the fixture clock in step.
	now = now.Add(time.Since(previewStarted))
	expectResult(t, l, now, plan.Operation, false, "approval_required")
	labReview(t, l, now, "apply", plan.Operation)
	grant := l.guard
	m := *grant.Local
	grant.Local = &m
	m.Enabled = false
	labWrite(t, l.dir, "sahara-ai-authority.json", grant)
	expectResult(t, l, now, plan.Operation, false, "automatic_stopped")
	m.Enabled = true
	labWrite(t, l.dir, "sahara-ai-authority.json", grant)
	expectResult(t, l, now, plan.Operation, false, "applied")
	expectResult(t, l, now, plan.Operation, false, "duplicate")
}

func TestLocalRemediationRechecksStateAfterRanking(t *testing.T) {
	l, now := newDraftSite(t, modelGrant)
	ctx := t.Context()
	sha := approvedDraft(t, l, now)
	p, err := l.PreviewRemediation(ctx, now, sha, nil)
	if err != nil {
		t.Fatal(err)
	}
	labReview(t, l, now, "manual", p.Operation)
	choose := func(child context.Context, _ DraftModel, _ time.Duration, _ *DraftPrompt, _ []string) (string, error) {
		r, err := l.ApplyRemediation(child, now, p.Operation, true)
		if err != nil || r.Result != "applied" {
			return "", ErrDraft
		}
		return "rebuild_index", nil
	}
	if _, err = l.PreviewLocalRemediation(ctx, now, sha, choose); !errors.Is(err, ErrDraft) {
		t.Fatal("accepted stale choice", err)
	}
}

func TestLocalDraftRevisionAndPriceBinding(t *testing.T) {
	lab, now := newDraftSite(t, modelGrant)
	item, err := lab.ProposeLocalLimit(t.Context(), now, 1, func(context.Context, DraftModel, time.Duration, *DraftPrompt, []string) (string, error) {
		return "summary", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*DraftBatch){
		func(b *DraftBatch) { b.ModelRevision = strings.Repeat("0", 64) },
		func(b *DraftBatch) { b.ModelRevision = strings.Repeat("c", 64) },
		func(b *DraftBatch) { b.Estimated++ },
	} {
		b := item.Batch
		change(&b)
		tx, err := lab.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		_, got := lab.storeDraft(t.Context(), tx, b, now, time.Now())
		_ = tx.Rollback()
		if !errors.Is(got, ErrDraft) {
			t.Fatal("mismatched proposal")
		}
	}
}
