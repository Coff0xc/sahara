package enterprise

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestFairPacingMeasuresOneAdmissionAtATime(t *testing.T) {
	x := FairExercise{Pacing: new(FairPacing), MaxLagMS: new(int64)}
	x.observeAdmission(0, 900*time.Millisecond, 99*time.Millisecond+999*time.Microsecond)
	if *x.MaxLagMS != 999 || x.Pacing.LateAdmissions != 0 {
		t.Fatal("rounded up before threshold", x.Pacing)
	}
	x.observeAdmission(2*time.Second, 250*time.Millisecond, 750*time.Millisecond)
	if *x.MaxLagMS != 1000 || x.Pacing.LateAdmissions != 1 {
		t.Fatal("missed exact threshold", x.Pacing)
	}
	x.observeAdmission(4*time.Second, 800*time.Millisecond, 300*time.Millisecond)
	x.observeAdmission(6*time.Second, 0, 0)
	p := x.Pacing
	// The independent maxima belong to different events. The worst total
	// must retain its own component durations, never their sum across events.
	if p.Admissions != 4 || p.LateAdmissions != 2 || p.MaxStartLagUS != 900000 || p.MaxEnqueueUS != 750000 ||
		*x.MaxLagMS != 1100 || p.SlowestAdmission != (FairAdmissionTiming{4000, 800000, 300000, 1100000}) {
		t.Fatal(p)
	}
	p.observeTick(1, time.Second, 2*time.Millisecond, time.Second)
	p.observeTick(2, 1400*time.Millisecond, time.Millisecond, time.Second)
	p.observeTick(3, time.Second-time.Microsecond, 4*time.Millisecond, time.Second)
	if p.Ticks != 3 || p.TickOverruns != 2 || p.SlowestTick != 2 || p.MaxTickUS != 1400000 ||
		p.SlowestPostTick != 3 || p.MaxPostTickUS != 4000 || p.SelectorTimeouts != 0 {
		t.Fatal(p)
	}
	raw, err := json.Marshal(FairExercise{})
	if err != nil || strings.Contains(string(raw), `"pacing"`) {
		t.Fatal("accelerated path emitted wall measurements", err)
	}
	raw, err = json.Marshal(p)
	var numeric func(any) bool
	numeric = func(v any) bool {
		switch x := v.(type) {
		case float64:
			return true
		case map[string]any:
			for _, field := range x {
				if !numeric(field) {
					return false
				}
			}
			return true
		}
		return false
	}
	var decoded map[string]any
	if err != nil || json.Unmarshal(raw, &decoded) != nil || len(decoded) == 0 || !numeric(decoded) {
		t.Fatal("expected numeric diagnostics only")
	}
}

func TestFairPacingFirstTickAndCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	dir := calendarLab(t)
	w, _ := fairSynthetic()
	type outcome struct {
		x   FairExercise
		err error
	}
	done := make(chan outcome, 1)
	entered := make(chan struct{}, 1)
	go func() {
		x, err := ExerciseFairness(ctx, dir, func(c context.Context, t FairTask) (string, error) {
			select {
			case entered <- struct{}{}:
			default:
			}
			return reviewFairly(c, t)
		}, true)
		done <- outcome{x, err}
	}()
	select {
	case <-entered:
	case r := <-done:
		t.Fatal("paced stopped before first tick", r.err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// The first event planned at +10 s must be admitted only after tick 1.
	q, err := OpenFairQueue(ctx, dir, w.Scope, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	for {
		var events int
		if err = q.db.QueryRowContext(ctx, "SELECT count(*) FROM fair_events").Scan(&events); err != nil {
			t.Fatal(err)
		}
		if events >= 6 {
			break
		}
		if err = waitFair(ctx, time.Now().Add(30*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	cancel()
	select {
	case r := <-done:
		p := r.x.Pacing
		if !errors.Is(r.err, context.Canceled) || r.x.Met || p == nil || p.Admissions < 6 || p.Ticks != 1 ||
			p.SlowestTick != 1 || p.MaxTickUS <= 0 || p.MaxEnqueueUS <= 0 || p.SlowestAdmission.TotalUS/1000 != *r.x.MaxLagMS {
			t.Fatal(r.err, p)
		}
		t.Logf("partial paced ticks=%d admissions=%d tick_us=%d max_start_lag_us=%d max_enqueue_us=%d", p.Ticks, p.Admissions, p.MaxTickUS, p.MaxStartLagUS, p.MaxEnqueueUS)
	case <-time.After(3 * time.Second):
		t.Fatal("blocked after cancellation")
	}
	r, err := q.Status(t.Context(), w.Until)
	if err != nil || r.Round != 1 || r.Events < 6 || len(r.Rules) != 8 {
		t.Fatal(err, r.Round, r.Events)
	}
	for _, rule := range r.Rules {
		if rule.Completed != 5 || rule.Waiting != r.Events-5 {
			t.Fatal(rule)
		}
	}
}

func TestFairDrainProbe(t *testing.T) {
	f := newFair(t, ReviewLimits{48, 48, 1000, 200}, 8, 6, 1200, 1020)
	ctx := t.Context()
	const count = "SELECT count(*) FROM fair_work WHERE state<>'done'"
	measure := func(want int) (time.Duration, time.Duration) {
		t.Helper()
		var n int
		var pending bool
		start := time.Now()
		if err := f.db.QueryRowContext(ctx, count).Scan(&n); err != nil || n != want {
			t.Fatal(n, want, err)
		}
		elapsed := time.Since(start)
		start = time.Now()
		if err := f.db.QueryRowContext(ctx, fairUndrained).Scan(&pending); err != nil || pending != (n > 0) {
			t.Fatal(pending, n, err)
		}
		return elapsed, time.Since(start)
	}
	measure(8160)
	if _, err := f.db.ExecContext(ctx, "UPDATE fair_work SET state='done'"); err != nil {
		t.Fatal(err)
	}
	measure(0)
	for _, state := range []string{"done", "waiting", "running", "failed", "transferred", "skipped", "aa", "zzz"} {
		if _, err := f.db.ExecContext(ctx, "UPDATE fair_work SET state=? WHERE slot=1 AND seq=1", state); err != nil {
			t.Fatal(err)
		}
		want := 1
		if state == "done" {
			want = 0
		}
		measure(want)
	}
	var scans, probes time.Duration
	for range 50 {
		scan, probe := measure(1)
		scans += scan
		probes += probe
	}
	t.Logf("synthetic_rows=8160 probes=50 count_us=%d existence_us=%d", scans.Microseconds(), probes.Microseconds())
}
