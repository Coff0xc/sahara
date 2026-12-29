package enterprise

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

type FairExercise struct {
	Clock        string      `json:"clock"`
	Steady       FairReport  `json:"steady"`
	Burst        FairReport  `json:"burst"`
	End          FairReport  `json:"end"`
	DrainSeconds *int        `json:"drain_seconds"`
	Invocations  int         `json:"local_invocations"`
	ElapsedMS    int64       `json:"wall_elapsed_ms"`
	MaxLagMS     *int64      `json:"max_admission_lag_ms"`
	Pacing       *FairPacing `json:"pacing,omitempty"`
	Met          bool        `json:"synthetic_profile_met"`
}

// FairPacing keeps only aggregates and relative exercise offsets. In
// particular it never retains tasks, event IDs, signals or wall timestamps.
type FairPacing struct {
	Admissions       int                 `json:"admissions"`
	LateAdmissions   int                 `json:"admissions_at_least_1s"`
	MaxStartLagUS    int64               `json:"max_start_lag_us"`
	MaxEnqueueUS     int64               `json:"max_enqueue_us"`
	SlowestAdmission FairAdmissionTiming `json:"slowest_admission"`
	Ticks            int                 `json:"ticks"`
	SlowestTick      int                 `json:"slowest_tick"`
	MaxTickUS        int64               `json:"max_tick_us"`
	TickOverruns     int                 `json:"ticks_at_least_round_budget"`
	SlowestPostTick  int                 `json:"slowest_post_tick"`
	MaxPostTickUS    int64               `json:"max_post_tick_us"`
	SelectorTimeouts int                 `json:"selector_timeouts"`
}

type FairAdmissionTiming struct {
	PlannedMS  int64 `json:"planned_offset_ms"`
	StartLagUS int64 `json:"start_lag_us"`
	EnqueueUS  int64 `json:"enqueue_us"`
	TotalUS    int64 `json:"total_us"`
}

func (x *FairExercise) observeAdmission(offset, startLag, enqueue time.Duration) {
	p := x.Pacing
	total := startLag + enqueue
	*x.MaxLagMS = max(*x.MaxLagMS, total.Milliseconds())
	p.Admissions++
	if total >= time.Second {
		p.LateAdmissions++
	}
	p.MaxStartLagUS = max(p.MaxStartLagUS, startLag.Microseconds())
	p.MaxEnqueueUS = max(p.MaxEnqueueUS, enqueue.Microseconds())
	if p.Admissions == 1 || total.Microseconds() > p.SlowestAdmission.TotalUS {
		p.SlowestAdmission = FairAdmissionTiming{offset.Milliseconds(), startLag.Microseconds(), enqueue.Microseconds(), total.Microseconds()}
	}
}

func (p *FairPacing) observeTick(tick int, run, post, budget time.Duration) {
	p.Ticks++
	if p.Ticks == 1 || run.Microseconds() > p.MaxTickUS {
		p.SlowestTick, p.MaxTickUS = tick, run.Microseconds()
	}
	// Tick includes claim and commit. A wall overrun is not in itself a
	// selector timeout: those come from the persisted failure history.
	if run >= budget {
		p.TickOverruns++
	}
	if p.Ticks == 1 || post.Microseconds() > p.MaxPostTickUS {
		p.SlowestPostTick, p.MaxPostTickUS = tick, post.Microseconds()
	}
}

// State is NOT NULL. Two ranges on fair_claim(state,deadline) detect
// any nonterminal-for-this-exercise value, including unknown states, without
// counting the growing population of completed work after every burst tick.
const fairUndrained = `SELECT EXISTS(SELECT 1 FROM fair_work WHERE state<'done')
 OR EXISTS(SELECT 1 FROM fair_work WHERE state>'done')`

func fairSynthetic() (ClassificationWindow, []ClassificationSample) {
	start := time.Unix(1700000040, 0).UTC().Truncate(time.Minute)
	scope := EventScope{Binding: Binding{"synthetic", "asia", "site-a", "local"}, Lineage: "synthetic-initial"}
	w := ClassificationWindow{Version: ClassificationVersion, Scope: scope, From: start, Until: start.Add(32 * time.Minute)}
	for _, category := range classificationCategories {
		w.Coverage = append(w.Coverage, ClassificationCoverage{category, "complete"})
	}
	var samples []ClassificationSample
	var zero int64
	for sec := 0; sec < 32*60; sec++ {
		burst := sec >= 20*60 && sec < 22*60
		if sec%2 != 0 && !burst {
			continue
		}
		at := start.Add(time.Duration(sec) * time.Second)
		n := len(samples) + 1
		e := EventInput{Version: 2, Origin: "exercise", Observed: at, Received: at, Clock: "synchronized", ErrorMS: &zero, ObjectRevision: 1, Result: "success",
			Observation: model.Observation{EventID: uuid.MustParse(fmt.Sprintf("50000000-0000-4000-8000-%012x", n)), SensorID: "node-01-http",
				SessionKey: fmt.Sprintf("%064x", n), PeerRef: strings.Repeat("b", 24), Target: "status", Method: "GET", Transport: "http", Signals: []model.Signal{model.SignalScanner}}}
		samples = append(samples, ClassificationSample{Code: "interaction", Risk: "low", Activity: e})
	}
	return w, samples
}

func waitFair(ctx context.Context, target time.Time) error {
	if left := time.Until(target); left > 0 {
		timer := time.NewTimer(left)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return ctx.Err()
}

// ExerciseFairness replays a closed, preclassified history in receipt order.
// The paced profile waits for each individual input and measures admission
// lag and queueing on the monotonic clock. Both profiles are synthetic.
func ExerciseFairness(ctx context.Context, dir string, selector FairSelector, paced bool) (FairExercise, error) {
	start := time.Now()
	x := FairExercise{Clock: "synthetic_accelerated_10s"}
	if paced {
		x.Clock = "synthetic_monotonic_10s"
		x.MaxLagMS = new(int64)
		x.Pacing = new(FairPacing)
	}
	if selector == nil {
		return x, ErrFairness
	}
	w, samples := fairSynthetic()
	events, err := classifyReview(w, samples, w.Until)
	if err != nil || len(events) != 1020 {
		return x, ErrFairness
	}
	q, err := OpenFairQueue(ctx, dir, w.Scope, &ReviewLimits{Jobs: 48, Calls: 48, RoundMS: 1000, TimeoutMS: 200})
	if err != nil {
		return x, err
	}
	defer q.Close()
	for i := 1; i <= 8; i++ {
		if err = q.Change(ctx, FairRule{i, 1, "access", 6, 1200}, "resume", ""); err != nil {
			return x, err
		}
	}
	var calls atomic.Int64
	count := func(c context.Context, t FairTask) (string, error) { calls.Add(1); return selector(c, t) }
	base := time.Now()
	var now time.Time
	for tick := 1; tick <= 192; tick++ {
		offset := time.Duration(10*tick) * time.Second
		now = w.From.Add(offset)
		n := 0
		for n < len(events) && events[n].received < now.UnixMilli() {
			n++
		}
		if paced {
			for _, e := range events[:n] {
				planned := time.Duration(e.received-w.From.UnixMilli()) * time.Millisecond
				target := base.Add(planned)
				if err = waitFair(ctx, target); err != nil {
					return x, err
				}
				began := time.Now()
				if err = q.enqueue(ctx, []fairEvent{e}); err != nil {
					return x, err
				}
				x.observeAdmission(planned, began.Sub(target), time.Since(began))
			}
			if err = waitFair(ctx, base.Add(offset)); err != nil {
				return x, err
			}
			now = w.From.Add(time.Since(base))
		} else if err = q.enqueue(ctx, events[:n]); err != nil {
			return x, err
		}
		events = events[n:]
		tickStart := time.Now()
		if err = q.Tick(ctx, now, count); err != nil {
			return x, err
		}
		tickEnd := time.Now()
		switch tick {
		case 120:
			x.Steady, err = q.Status(ctx, now)
		case 132:
			x.Burst, err = q.Status(ctx, now)
		}
		if err != nil {
			return x, err
		}
		if tick >= 132 && x.DrainSeconds == nil {
			var remaining bool
			if err = q.db.QueryRowContext(ctx, fairUndrained).Scan(&remaining); err != nil {
				return x, err
			}
			if !remaining {
				sec := (tick - 132) * 10
				if paced {
					sec = int((time.Since(base) - 22*time.Minute + time.Second - 1) / time.Second)
				}
				x.DrainSeconds = &sec
			}
		}
		if paced {
			x.Pacing.observeTick(tick, tickEnd.Sub(tickStart), time.Since(tickEnd), time.Duration(q.limits.RoundMS)*time.Millisecond)
		}
	}
	x.End, err = q.Status(ctx, now)
	if err != nil {
		return x, err
	}
	x.Invocations = int(calls.Load())
	x.ElapsedMS = time.Since(start).Milliseconds()
	x.Met = len(events) == 0 && x.DrainSeconds != nil && *x.DrainSeconds <= 600 && x.Invocations == 8160 &&
		len(x.End.Rules) == 8 && len(x.Steady.Rules) == 8 && len(x.Burst.Rules) == 8
	if paced {
		// Refuse to certify a catch-up replay as a sustained input profile.
		x.Met = x.Met && *x.MaxLagMS < 1000 && time.Since(base) >= 32*time.Minute
		x.Met = x.Met && x.Pacing.Admissions == 1020 && x.Pacing.Ticks == 192 && x.Pacing.LateAdmissions == 0
	}
	for _, r := range x.Steady.Rules {
		x.Met = x.Met && r.Completed == 600 && r.Input == 600 && r.WaitP95 != nil && *r.WaitP95 <= 30000
	}
	for _, r := range x.Burst.Rules {
		x.Met = x.Met && r.Input == 720
	}
	for _, r := range x.End.Rules {
		if paced {
			x.Pacing.SelectorTimeouts += r.Failures["timeout"]
		}
		x.Met = x.Met && r.Input == 1020 && r.Completed == 1020 && r.Reservations == 1020 && r.Through == 1020 && len(r.Failures) == 0
	}
	return x, nil
}
