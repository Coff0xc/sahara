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
	if sample.PrimaryFrames != 5 || sample.ReplicaFrames != 8 || sample.Errors != 1 {
		t.Fatal(sample)
	}
}
