package main

import (
	"strings"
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

const healthyMetrics = `sahara_control_wal_frames{volume="primary"} 12
sahara_control_wal_frames{volume="replica"} 30
sahara_control_checkpoint_pending_frames{volume="primary"} 0
sahara_control_checkpoint_pending_frames{volume="replica"} 1
sahara_control_checkpoint_errors_total 0
sahara_control_replica_ready 1
`

func TestCheckpointSamplesReportPeaks(t *testing.T) {
	sample := checkpointSample{}
	const peak = `sahara_control_wal_frames{volume="primary"} 4000
sahara_control_wal_frames{volume="replica"} 4300
sahara_control_checkpoint_pending_frames{volume="primary"} 5
sahara_control_checkpoint_pending_frames{volume="replica"} 8
sahara_control_checkpoint_errors_total 1
sahara_control_replica_ready 1
`
	if !sample.record([]byte(peak)) || !sample.record([]byte(healthyMetrics)) {
		t.Fatal("valid metric series rejected")
	}
	if sample.PrimaryLog != 4000 || sample.ReplicaLog != 4300 {
		t.Fatal(sample)
	}
	if sample.PrimaryFrames != 5 || sample.ReplicaFrames != 8 || sample.Errors != 1 {
		t.Fatal(sample)
	}
}

func healthyPhase(name string) productionPhase {
	read := productionReads{Latency: latency{N: 1}}
	metrics := read
	metrics.Checkpoint = &checkpointSample{}
	return productionPhase{Name: name, Offered: 5250, Confirmed: 5250, QueueWait: tailLatency{N: 5250},
		Reads:    map[string]productionReads{"metrics": metrics, "overview": read, "workflow": read},
		EndToEnd: tailLatency{N: 5250, P99: 500}, OnWire: tailLatency{N: 5250, P99: 100}}
}

func TestBurstBudgetIncludesSchedulingLossAndConcurrentReads(t *testing.T) {
	phase := healthyPhase("burst")
	const budget = 500 * time.Millisecond
	if err := phase.checkBudget(0, budget, false); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*productionPhase){
		func(p *productionPhase) { p.EndToEnd.P99++ },
		func(p *productionPhase) { p.Confirmed--; p.ClientDropped++ },
		func(p *productionPhase) { p.Confirmed--; p.Retryable++ },
		func(p *productionPhase) { p.EndToEnd.N-- },
		func(p *productionPhase) { p.Reads = nil },
		func(p *productionPhase) { p.QueueWait.N-- },
		func(p *productionPhase) { p.OnWire.N-- },
		func(p *productionPhase) { p.Reads["metrics"].Checkpoint.Errors++ },
	} {
		bad := healthyPhase("burst")
		change(&bad)
		if bad.checkBudget(0, budget, false) == nil {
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

func TestBurstExplorationCannotMarkAcceptancePassed(t *testing.T) {
	o := productionOptions{LoadOnly: true}
	report := productionReport{Phases: []productionPhase{healthyPhase("steady"), healthyPhase("burst"), healthyPhase("after_burst")}}
	if err := report.evaluate(o); err != nil || !report.Passed {
		t.Fatalf("healthy phases failed: %v", err)
	}
	burst := &report.Phases[1]
	burst.Confirmed -= 2
	burst.ClientDropped++
	burst.Retryable++
	burst.EndToEnd.N -= 2
	burst.OnWire.N -= 2
	burst.QueueWait.N--
	burst.Rejected.N++
	if err := report.evaluate(o); err == nil || report.Passed {
		t.Fatal("missing burst acknowledgements passed without a P99 limit")
	}
	o.MeasureBurst = true
	if err := report.evaluate(o); err != nil || report.Passed {
		t.Fatalf("expected a completed measurement without acceptance: %v", err)
	}
	burst.Reads["metrics"].Checkpoint.Errors++
	if err := report.evaluate(o); err == nil || report.Passed {
		t.Fatal("exploration ignored a checkpoint failure")
	}
	*burst = healthyPhase("burst")
	if err := report.evaluate(o); err != nil || report.Passed {
		t.Fatalf("lossless exploration must also withhold acceptance: %v", err)
	}
	report.Phases[0].Reads = nil
	if err := report.evaluate(o); err == nil || report.Passed {
		t.Fatal("exploration ignored missing steady readings")
	}
}

func TestReplicaProofAndRecoveryBudgetRequired(t *testing.T) {
	o := productionOptions{MaxRTO: time.Second}
	report := productionReport{
		Phases:   []productionPhase{healthyPhase("steady"), healthyPhase("burst"), healthyPhase("after_burst")},
		Recovery: &productionRecovery{recoveryTime: time.Second, RTOMS: 1000},
	}
	if err := report.evaluate(o); err == nil || report.Passed {
		t.Fatal("accepted unverified reattachment")
	}
	report.Recovery.PostReplayReplicaVerified = true
	if err := report.evaluate(o); err != nil || !report.Passed {
		t.Fatalf("rejected exact RTO boundary: %v", err)
	}
	report.Recovery.recoveryTime++
	if err := report.evaluate(o); err == nil || report.Passed {
		t.Fatal("RTO was rounded down into budget")
	}
}

func TestProductionReadsRequireUsableData(t *testing.T) {
	checkpoint := &checkpointSample{}
	for _, test := range []struct {
		endpoint, body string
		valid          bool
	}{
		{"overview", `{"coverage":{"events_retained":100}}`, true},
		{"overview", `{}`, false},
		{"workflow", `{"items":[],"has_more":false}`, true},
		{"workflow", `{"items":[{"session_id":"one"}],"has_more":true}`, true},
		{"workflow", `{"items":[{}],"has_more":true}`, false},
		{"workflow", `null`, false},
		{"metrics", healthyMetrics, true},
		{"metrics", strings.Replace(healthyMetrics, "ready 1", "ready 0", 1), false},
		{"metrics", strings.Replace(healthyMetrics, "replica\"} 30", "replica\"} invalid", 1), false},
		{"metrics", strings.Replace(healthyMetrics, "sahara_control_checkpoint_errors_total 0\n", "", 1), false},
		{"metrics", healthyMetrics + "sahara_control_replica_ready 0\n", false},
	} {
		if got := validManagementRead(test.endpoint, []byte(test.body), checkpoint); got != test.valid {
			t.Errorf("unexpected %s read validity %t for %q", test.endpoint, got, test.body)
		}
	}
}

func TestBurstExplorationRejectsConflictingBudget(t *testing.T) {
	o := productionOptions{MeasureBurst: true, Sessions: 100, Backlog: 20, Workers: 2, SteadyEPS: 1, BurstEPS: 5, Phase: time.Second}
	if err := o.validate(); err != nil {
		t.Fatal(err)
	}
	o.MaxBurstP99 = time.Second
	if err := o.validate(); err == nil {
		t.Fatal("exploratory mode accepted a burst latency gate")
	}
}
