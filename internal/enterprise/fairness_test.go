package enterprise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type fairFixture struct {
	*FairQueue
	dir     string
	w       ClassificationWindow
	samples []ClassificationSample
	now     time.Time
}

func newFair(t *testing.T, b ReviewLimits, slots, quota, daily, n int) *fairFixture {
	t.Helper()
	w, s := fairSynthetic()
	dir := calendarLab(t)
	q, err := OpenFairQueue(t.Context(), dir, w.Scope, &b)
	if err != nil {
		t.Fatal(err)
	}
	f := &fairFixture{q, dir, w, s, w.Until}
	t.Cleanup(func() { f.Close() })
	for i := 1; i <= slots; i++ {
		if err = q.Change(t.Context(), FairRule{i, 1, "access", quota, daily}, "resume", ""); err != nil {
			t.Fatal(err)
		}
	}
	if n > 0 {
		if err = q.Ingest(t.Context(), w, s[:n], w.Until); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fairFixture) reopen(t *testing.T) {
	t.Helper()
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	q, err := OpenFairQueue(t.Context(), f.dir, f.w.Scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.FairQueue = q
}

func (f *fairFixture) report(t *testing.T) FairReport {
	t.Helper()
	r, err := f.Status(t.Context(), f.now)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func reviewFairly(context.Context, FairTask) (string, error) { return "review_automation", nil }

func TestFairScopeClassificationAndRevision(t *testing.T) {
	ctx := t.Context()
	f := newFair(t, ReviewLimits{4, 4, 500, 100}, 1, 4, 5, 0)
	req := FairRequest{Source: "synthetic", Action: "ingest", Scope: &f.w.Scope, Window: &f.w, Samples: f.samples[:2]}
	body, _ := json.Marshal(req)
	if _, err := ReadFairRequest(bytes.NewReader(body)); err != nil {
		t.Fatal(err)
	}
	bad := f.w
	bad.Scope.Site = "other"
	if err := f.Ingest(ctx, bad, f.samples[:2], f.now); !errors.Is(err, ErrScope) {
		t.Fatal(err)
	}
	bad = f.w
	bad.Coverage = bad.Coverage[:6]
	if f.Ingest(ctx, bad, f.samples[:2], f.now) == nil {
		t.Fatal("accepted incomplete E32 window")
	}
	invalid := f.samples[0]
	invalid.Activity.Origin = "interaction"
	if f.Ingest(ctx, f.w, []ClassificationSample{invalid}, f.now) == nil {
		t.Fatal("accepted unauthorized origin")
	}
	if f.report(t).Events != 0 {
		t.Fatal("advanced invalid input")
	}
	for range 2 {
		if err := f.Ingest(ctx, f.w, f.samples[:2], f.now); err != nil {
			t.Fatal(err)
		}
	}
	changed := f.samples[0]
	changed.Risk = "medium"
	if f.Ingest(ctx, f.w, []ClassificationSample{f.samples[2], changed}, f.now) == nil || f.report(t).Events != 2 {
		t.Fatal("conflict did not roll back entire input")
	}
	changed.Activity.Observation.EventID = f.samples[3].Activity.Observation.EventID
	if f.Ingest(ctx, f.w, []ClassificationSample{changed}, f.now) == nil {
		t.Fatal("accepted changed task at same revision")
	}
	changed.Activity.ObjectRevision++
	if err := f.Ingest(ctx, f.w, []ClassificationSample{changed}, f.now); err != nil {
		t.Fatal(err)
	}
	if err := f.Tick(ctx, f.now, reviewFairly); err != nil {
		t.Fatal(err)
	}
	if r := f.report(t).Rules[0]; r.Input != 3 || r.Completed != 3 || r.Reservations != 3 || r.Through != 3 {
		t.Fatal(r)
	}
}

func TestFairVersionsAndTransfers(t *testing.T) {
	ctx := t.Context()
	f := newFair(t, ReviewLimits{1, 1, 500, 100}, 1, 2, 1, 4)
	if err := f.Tick(ctx, f.now, reviewFairly); err != nil {
		t.Fatal(err)
	}
	next := FairRule{1, 2, "access", 1, 1}
	if err := f.Change(ctx, next, "resume", ""); err != nil {
		t.Fatal(err)
	}
	if f.Change(ctx, next, "resume", "") == nil {
		t.Fatal("accepted stale version")
	}
	if err := f.Tick(ctx, f.now, reviewFairly); err != nil {
		t.Fatal(err)
	}
	r := f.report(t).Rules
	if r[0].Active || r[0].Completed != 1 || r[0].Transferred != 3 || r[1].Input != 3 || r[1].Waiting != 2 || r[1].Fallback["daily_budget"] != 1 || r[1].Reservations != 0 {
		t.Fatal(r)
	}
	next.Version++
	if f.Change(ctx, next, "skip", "") == nil || f.Change(ctx, next, "skip", "unbounded free text") == nil {
		t.Fatal("unjustified skip")
	}
	if err := f.Change(ctx, next, "skip", "synthetic-expired"); err != nil {
		t.Fatal(err)
	}
	next.Version++
	if err := f.Change(ctx, next, "recheck", ""); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	r = f.report(t).Rules
	if r[1].Skipped != 2 || r[1].SkipReasons["synthetic-expired"] != 2 || r[2].Input != 0 || r[3].Input != 4 || r[3].Through != 0 || r[3].Scanned != 4 {
		t.Fatal(r)
	}
	if f.Change(ctx, FairRule{2, 1, "access", 1, 1}, "resume", "") == nil {
		t.Fatal("silent history omission")
	}
	if err := f.Change(ctx, FairRule{2, 1, "access", 1, 1}, "skip", "synthetic-old"); err != nil {
		t.Fatal(err)
	}
	if r := f.report(t).Rules[4]; r.Skipped != 4 || r.Unreviewed != 0 {
		t.Fatal(r)
	}
	f.now = f.now.Add(24 * time.Hour)
	if err := f.Tick(ctx, f.now, reviewFairly); err != nil {
		t.Fatal(err)
	}
	if r := f.report(t).Rules[3]; r.Reservations != 1 {
		t.Fatal(r)
	}
}

func TestFairSeparateRoundRobinCursors(t *testing.T) {
	ctx := t.Context()
	for _, jobs := range []int{1, 3} {
		f := newFair(t, ReviewLimits{jobs, 1, 500, 100}, 3, 3, 50, 9)
		for round := 0; round < 6; round++ {
			f.reopen(t)
			if err := f.Tick(ctx, f.now, reviewFairly); err != nil {
				t.Fatal(err)
			}
		}
		for _, r := range f.report(t).Rules {
			if r.Reservations != 2 || r.Completed != jobs*2 || r.Fallback["round_budget"] != jobs*2-2 {
				t.Fatal(r)
			}
		}
	}
}

func TestFairInterruptedRoundRecovery(t *testing.T) {
	ctx := t.Context()
	f := newFair(t, ReviewLimits{1, 1, 500, 100}, 1, 1, 5, 2)
	first, err := f.claim(ctx, f.now, true)
	if err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	run := func(context.Context, FairTask) (string, error) { count.Add(1); return "review_automation", nil }
	f.process(ctx, first.lanes[0], run)
	if f.report(t).Rules[0].Running != 1 || f.Change(ctx, FairRule{1, 2, "access", 1, 5}, "resume", "") == nil {
		t.Fatal("lost active claim")
	}
	f.reopen(t) // interrupted after evaluation but before committing results
	if f.Tick(ctx, f.now, run) == nil || f.Tick(ctx, f.now.Add(-time.Hour), run) == nil {
		t.Fatal("live or regressing claim allowed")
	}
	f.now = f.now.Add(2 * time.Second)
	if err = f.Tick(ctx, f.now, run); err != nil {
		t.Fatal(err)
	}
	if f.finish(ctx, first) == nil {
		t.Fatal("stale result overwrote recovery")
	}
	report := f.report(t)
	r := report.Rules[0]
	if len(report.Manual) != 1 || report.Manual[0].Reason != "interrupted" || r.Through != 0 || r.Failed != 1 || r.Completed != 1 || r.Reservations != 2 || count.Load() != 2 {
		t.Fatal(report)
	}
	x := FairResolution{1, 1, 1, "review_alternative", "synthetic-checked"}
	for range 2 {
		if err = f.Resolve(ctx, x); err != nil {
			t.Fatal(err)
		}
	}
	x.Decision = "trace_origin"
	if f.Resolve(ctx, x) == nil {
		t.Fatal("changed manual resolution")
	}
	if err = f.Ingest(ctx, f.w, f.samples[:2], f.now); err != nil {
		t.Fatal(err)
	}
	if err = f.Tick(ctx, f.now, run); err != nil {
		t.Fatal(err)
	}
	r = f.report(t).Rules[0]
	if r.Through != 2 || r.Manual != 1 || r.Reservations != 2 || r.Failures["interrupted"] != 1 || r.Completed != 2 || count.Load() != 2 {
		t.Fatal(r)
	}
}

func TestFairSlowRuleAndInvalidSelector(t *testing.T) {
	ctx := t.Context()
	f := newFair(t, ReviewLimits{8, 8, 800, 100}, 4, 2, 10, 2)
	selector := func(c context.Context, task FairTask) (string, error) {
		switch task.Slot {
		case 1:
			<-c.Done()
			return "", c.Err()
		case 2:
			panic("synthetic failure")
		case 3:
			return "untrusted-suggestion", nil
		default:
			return "review_automation", nil
		}
	}
	if err := f.Tick(ctx, f.now, selector); err != nil {
		t.Fatal(err)
	}
	r := f.report(t).Rules
	if r[0].Failures["timeout"] != 2 || r[1].Failures["offline"] != 2 || r[2].Failures["invalid"] != 2 || r[3].Completed != 2 {
		t.Fatal(r)
	}
	if f.Change(ctx, FairRule{1, 2, "access", 1, 10}, "skip", "synthetic-skip") == nil {
		t.Fatal("skipped unresolved failures")
	}
	if err := f.Tick(ctx, f.now, selector); err != nil {
		t.Fatal(err)
	}
	r = f.report(t).Rules
	for _, s := range r {
		if s.Reservations != 2 || s.Unreviewed+s.Completed != 2 {
			t.Fatal(s)
		}
	}
}

func TestFairDeadlineReturnsUnstarted(t *testing.T) {
	ctx := t.Context()
	f := newFair(t, ReviewLimits{5, 5, 100, 100}, 1, 5, 50, 5)
	var called atomic.Int32
	if err := f.Tick(ctx, f.now, func(c context.Context, _ FairTask) (string, error) {
		called.Add(1)
		<-c.Done()
		return "", c.Err()
	}); err != nil {
		t.Fatal(err)
	}
	r := f.report(t).Rules[0]
	if called.Load() != 1 || r.Reservations != 1 || r.Failed != 1 || r.Waiting != 4 || r.Unreviewed != 5 {
		t.Fatal(r, called.Load())
	}
	if err := f.Tick(ctx, f.now, nil); err != nil {
		t.Fatal(err)
	}
	r = f.report(t).Rules[0]
	if r.Through != 0 || r.Reservations != 1 || r.Failed != 1 || r.Fallback["disabled"] != 4 || r.Completed != 4 {
		t.Fatal(r)
	}
}

func TestFairAtomicFailure(t *testing.T) {
	ctx := t.Context()
	f := newFair(t, ReviewLimits{4, 4, 500, 100}, 1, 4, 10, 0)
	if _, err := f.db.Exec(`CREATE TRIGGER synthetic_error BEFORE INSERT ON fair_work WHEN NEW.seq=2 BEGIN SELECT RAISE(ABORT,'exercise'); END;`); err != nil {
		t.Fatal(err)
	}
	if f.Ingest(ctx, f.w, f.samples[:3], f.now) == nil {
		t.Fatal("synthetic write failure not surfaced")
	}
	f.reopen(t)
	r := f.report(t)
	if r.Events != 0 || r.Rules[0].Scanned != 0 || r.Rules[0].Input != 0 {
		t.Fatal(r)
	}
	if _, err := f.db.Exec("DROP TRIGGER synthetic_error"); err != nil {
		t.Fatal(err)
	}
	if err := f.Ingest(ctx, f.w, f.samples[:3], f.now); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("DELETE FROM fair_work WHERE seq=2"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Status(ctx, f.now); err == nil {
		t.Fatal("undetected loss of admitted item")
	}
}

func TestFairPacedStartupAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := calendarLab(t)
	w, _ := fairSynthetic()
	done := make(chan error, 1)
	go func() {
		_, err := ExerciseFairness(ctx, dir, reviewFairly, true)
		done <- err
	}()
	until := time.Now().Add(12 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatal("unexpected early exit", err)
		case <-time.After(50 * time.Millisecond):
		}
		if time.Now().After(until) {
			t.Fatal("startup timeout")
		}
		q, err := OpenFairQueue(t.Context(), dir, w.Scope, nil)
		if err != nil {
			continue
		}
		r, err := q.Status(t.Context(), w.Until)
		q.Close()
		if err != nil || r.Events == 0 {
			continue
		}
		if r.Round != 0 || len(r.Rules) != 8 || r.Rules[0].Waiting == 0 {
			t.Fatal(r)
		}
		cancel()
		break
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("paced scheduler ignored cancellation")
	}
	q, err := OpenFairQueue(t.Context(), dir, w.Scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	r, err := q.Status(t.Context(), w.Until)
	if err != nil || r.Events < 1 || r.Rules[0].Input != r.Events {
		t.Fatal(r, err)
	}
}
