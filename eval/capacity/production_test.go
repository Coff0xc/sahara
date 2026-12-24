package main

import (
	"testing"
	"time"
)

func TestTailSummaryRetainsPeakBeyondP99(t *testing.T) {
	samples := make([]time.Duration, 1000)
	for i := range samples {
		samples[i] = time.Duration(1000-i) * time.Millisecond
	}
	actual := tailSummary(samples)
	if actual.N != 1000 || actual.P50 != 500 || actual.P95 != 950 || actual.P99 != 990 || actual.P999 != 999 || actual.Max != 1000 {
		t.Fatalf("unexpected percentiles: %+v", actual)
	}
}

func TestCheckpointSamplesReportPeaks(t *testing.T) {
	sample := checkpointSample{}
	sample.record([]byte("sahara_control_checkpoint_pending_frames{volume=\"primary\"} 5\nsahara_control_checkpoint_pending_frames{volume=\"replica\"} 8\nsahara_control_checkpoint_errors_total 1\n"))
	sample.record([]byte("sahara_control_checkpoint_pending_frames{volume=\"primary\"} 1\nsahara_control_checkpoint_pending_frames{volume=\"replica\"} 2\n"))
	sample.record([]byte(`sahara_control_wal_frames{volume="primary"} 4000
sahara_control_wal_frames{volume="replica"} 4300
sahara_control_wal_frames{volume="primary"} 13
`))
	if sample.PrimaryLog != 4000 || sample.ReplicaLog != 4300 {
		t.Fatal(sample)
	}
	if sample.PrimaryFrames != 5 || sample.ReplicaFrames != 8 || sample.Errors != 1 {
		t.Fatal(sample)
	}
}

func TestBurstBudgetIncludesSchedulingLossAndConcurrentReads(t *testing.T) {
	read := productionReads{Latency: latency{N: 1}}
	phase := productionPhase{Name: "burst", Offered: 5250, Confirmed: 5250,
		Reads:    map[string]productionReads{"metrics": read, "overview": read, "workflow": read},
		EndToEnd: tailLatency{N: 5250, P99: 500}, OnWire: tailLatency{N: 5250, P99: 100}}
	const budget = 500 * time.Millisecond
	if err := phase.checkBudget(0, budget); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*productionPhase){
		func(p *productionPhase) { p.EndToEnd.P99++ },
		func(p *productionPhase) { p.Confirmed--; p.ClientDropped++ },
		func(p *productionPhase) { p.Confirmed--; p.Retryable++ },
		func(p *productionPhase) { p.EndToEnd.N-- },
		func(p *productionPhase) { p.Reads = nil },
	} {
		bad := phase
		change(&bad)
		if bad.checkBudget(0, budget) == nil {
			t.Fatalf("accepted incomplete or slow traffic: %+v", bad)
		}
	}
}

func TestDispatchReportsPeaksPerScheduledSecond(t *testing.T) {
	jobs := make(chan scheduledObservation, 2)
	stats := dispatchStats{peaks: make([]int, 3)}
	for range 3 {
		stats.offer(jobs, scheduledObservation{}, 0)
	}
	<-jobs
	<-jobs
	stats.offer(jobs, scheduledObservation{}, 2)
	if stats.missed != 1 || stats.peaks[0] != 2 || stats.peaks[1] != 0 || stats.peaks[2] != 1 {
		t.Fatalf("incorrect schedule: %+v", stats)
	}
}
