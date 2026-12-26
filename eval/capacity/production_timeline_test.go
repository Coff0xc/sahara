package main

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"
)

func TestTimelineSeparatesArrivalFromAcknowledgementAndDrain(t *testing.T) {
	const m = time.Millisecond
	phase := productionPhase{Rate: 5, QueuePeaks: []int{96, 4}}
	phase.summarizeTimeline([]arrivalTiming{
		{lag: m, wait: 5 * m, prepare: 7 * m, service: 20 * m, elapsed: 34 * m, outcome: confirmed},
		// Scheduled at 200ms, ACK at exactly 1s, ledger ready at 1010ms.
		{lag: 4 * m, wait: 14 * m, prepare: 6 * m, service: 780 * m, elapsed: 810 * m, outcome: confirmed},
		{lag: 40 * m, outcome: queueFull},
		{lag: 3 * m, wait: 30 * m, outcome: retryable},
		{lag: 2 * m, wait: 5 * m, outcome: failed},
		// Ledger bookkeeping crosses the 2s boundary after the actual ACK.
		{lag: 5 * m, wait: 25 * m, prepare: 2 * m, service: 950 * m, elapsed: 1027 * m, outcome: confirmed},
		{lag: m, wait: m, prepare: m, service: 900 * m, elapsed: 903 * m, outcome: confirmed},
		{outcome: notDispatched},
	})
	if !slices.Equal(phase.AcksBySecond, []int{1, 2, 1}) {
		t.Fatalf("wrong completion buckets: %v", phase.AcksBySecond)
	}
	first, last := phase.BySecond[0], phase.BySecond[1]
	if first.Offered != 5 || first.Confirmed != 2 || first.ClientDropped != 1 || first.Retryable != 1 || first.Failed != 1 || first.QueuePeak != 96 {
		t.Fatalf("incorrect first interval: %+v", first)
	}
	if first.Dispatch != (timedStage{5, 40, 40}) || first.Queue != (timedStage{4, 27, 27}) || first.Prepare != (timedStage{2, 7, 7}) ||
		first.Service != (timedStage{2, 780, 780}) || first.Ledger != (timedStage{2, 10, 10}) || first.EndToEnd != (timedStage{2, 810, 810}) {
		t.Fatalf("incorrect latency cohorts: %+v", first)
	}
	if first.Slowest == nil || *first.Slowest != (slowestAck{200, 4, 10, 6, 780, 10, 810}) {
		t.Fatalf("slowest ACK must refer to one arrival, not independent maxima: %+v", first.Slowest)
	}
	if last.Second != 1 || last.Offered != 3 || last.Dispatch.N != 2 || last.Confirmed != 2 || last.NotDispatched != 1 || last.ClientDropped != 0 {
		t.Fatalf("incorrect partial/cancelled window: %+v", last)
	}
}

func TestTimelinePreservesBurstPlanAndTailRank(t *testing.T) {
	const rate = 175
	if plannedOffset(rate, rate) != time.Second || plannedOffset(10500, rate) != time.Minute {
		t.Fatal("fractional dispatch period drift")
	}
	phase := productionPhase{Rate: rate, QueuePeaks: []int{1, 96}}
	timings := make([]arrivalTiming, 2*rate)
	for i := range rate {
		timings[i] = arrivalTiming{service: time.Duration(rate-i) * time.Millisecond, elapsed: time.Duration(rate-i) * time.Millisecond, outcome: confirmed}
		timings[i+rate] = arrivalTiming{outcome: queueFull}
	}
	phase.summarizeTimeline(timings)
	if phase.BySecond[0].Service != (timedStage{rate, 174, 175}) || phase.BySecond[1].ClientDropped != rate ||
		phase.BySecond[1].Slowest != nil || phase.BySecond[1].Queue.N != 0 {
		t.Fatalf("incorrect burst timeline: %+v", phase.BySecond)
	}
}

func TestDispatcherReportsInterruptedScheduleSeparately(t *testing.T) {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	ctx, cancel := context.WithCancel(t.Context())
	if !waitForArrival(ctx, timer, time.Now().Add(-time.Second)) {
		t.Fatal("late jobs must still be offered")
	}
	cancel()
	if waitForArrival(ctx, timer, time.Now().Add(time.Hour)) || waitForArrival(ctx, timer, time.Now().Add(-time.Hour)) {
		t.Fatal("cancelled dispatch was reported as a queue attempt")
	}
}

func TestMetricSamplesPreserveInstantaneousValuesWithoutLabels(t *testing.T) {
	raw := []byte(healthyMetrics + `sahara_control_write_wait_ns_total 456
sahara_control_write_calls_total 7
sahara_control_other_total{node="private"} 3
sahara_control_not_a_counter 4
sahara_auth_failures_total 9
`)
	want := map[string]uint64{"sahara_control_write_wait_ns_total": 456, "sahara_control_write_calls_total": 7, "sahara_control_checkpoint_errors_total": 0}
	if got := controlCounters(raw); !maps.Equal(got, want) {
		t.Fatalf("unexpected metrics inventory: %v", got)
	}
	peak := checkpointSample{ReplicaLog: 123, PrimaryFrames: 99}
	var current checkpointSample
	if !current.record(raw) {
		t.Fatal("valid metrics rejected")
	}
	peak.peak(current)
	if peak.ReplicaLog != 123 || peak.PrimaryLog != 12 || peak.PrimaryFrames != 99 || current.ReplicaLog != 30 || current.PrimaryFrames != 0 {
		t.Fatalf("peak and point-in-time data conflated: %+v %+v", peak, current)
	}
}
