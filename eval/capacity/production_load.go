package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type productionPhase struct {
	StartedUTCNS  int64                      `json:"started_utc_ns"`
	BySecond      []scheduledSecond          `json:"by_second"`
	AcksBySecond  []int                      `json:"acks_by_second"`
	Name          string                     `json:"name"`
	Rate          int                        `json:"offered_per_second"`
	Offered       int                        `json:"offered"`
	Confirmed     int                        `json:"confirmed"`
	ClientDropped int                        `json:"client_queue_full"`
	Retryable     int                        `json:"retryable_rejections"`
	Failed        int                        `json:"other_failures"`
	Throughput    float64                    `json:"confirmed_per_second"`
	QueueCapacity int                        `json:"client_queue_capacity"`
	QueuePeaks    []int                      `json:"client_queue_peak_by_second"`
	QueueWait     tailLatency                `json:"scheduled_to_worker"`
	DrainMS       float64                    `json:"drain_ms"`
	EndToEnd      tailLatency                `json:"scheduled_to_ack"`
	OnWire        tailLatency                `json:"request_to_ack"`
	Rejected      tailLatency                `json:"scheduled_to_rejection"`
	Reads         map[string]productionReads `json:"reads"`
}

type metricsReading struct {
	Offset     float64           `json:"offset_ms"`
	Elapsed    float64           `json:"elapsed_ms"`
	Checkpoint checkpointSample  `json:"checkpoint"`
	Counters   map[string]uint64 `json:"counters"`
}

type productionReads struct {
	Samples    []metricsReading  `json:"samples,omitempty"`
	Latency    latency           `json:"latency"`
	Errors     int               `json:"errors"`
	Checkpoint *checkpointSample `json:"checkpoint_peak,omitempty"`
}

type scheduledObservation struct {
	id int
	at time.Time
}
type ingestionResult struct {
	id, status                      int
	eventID                         string
	ledger                          ledgerEntry
	wait, prepare, service, elapsed time.Duration
	err                             error
}

// Count jobs waiting for a worker, excluding in-flight requests. One
// producer samples immediately after dispatch. A concurrent dequeue can
// lower a sample, but a failed nonblocking send proves capacity was reached.
type dispatchStats struct {
	peaks  []int
	missed int
}

func (d *dispatchStats) offer(jobs chan<- scheduledObservation, job scheduledObservation, second int) bool {
	depth := cap(jobs)
	select {
	case jobs <- job:
		depth = len(jobs)
	default:
		d.missed++
		d.peaks[second] = depth
		return false
	}
	d.peaks[second] = max(d.peaks[second], depth)
	return true
}

func (r *productionRig) load(ctx context.Context, name string, rate int) (productionPhase, error) {
	p := productionPhase{Name: name, Rate: rate, Offered: int(r.options.Phase * time.Duration(rate) / time.Second), Reads: map[string]productionReads{}}
	jobs := make(chan scheduledObservation, r.options.Workers*4)
	results := make(chan ingestionResult, r.options.Workers)
	reads, stopReads := context.WithCancel(ctx)
	readerResults := make(chan map[string]productionReads, 1)
	arrivals := make([]arrivalTiming, p.Offered)
	waits, endToEnd, onWire := make([]time.Duration, 0, p.Offered), make([]time.Duration, 0, p.Offered), make([]time.Duration, 0, p.Offered)
	start := time.Now()
	p.StartedUTCNS = start.UnixNano()
	go func() { readerResults <- r.readWhileLoaded(reads, start) }()
	initialID := r.sequence
	r.sequence += p.Offered
	dispatch := make(chan dispatchStats, 1)
	go func() {
		defer close(jobs)
		stats := dispatchStats{peaks: make([]int, (p.Offered+rate-1)/rate)}
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		for i := 0; i < p.Offered; i++ {
			job := scheduledObservation{initialID + i, start.Add(plannedOffset(i, rate))}
			if !waitForArrival(ctx, timer, job.at) {
				break
			}
			arrivals[i].lag = time.Since(job.at)
			if !stats.offer(jobs, job, i/rate) {
				arrivals[i].outcome = queueFull
			}
		}
		dispatch <- stats
	}()
	var workers sync.WaitGroup
	for range r.options.Workers {
		workers.Go(func() {
			for job := range jobs {
				result := ingestionResult{id: job.id, wait: time.Since(job.at)}
				protocol := "http"
				switch job.id % 10 {
				case 7, 8:
					protocol = "ssh"
				case 9:
					protocol = "redis"
				}
				identity := r.identities[(job.id/10)%len(r.identities)]
				o, err := r.loadObservation(job.id, identity, protocol)
				if err == nil {
					sent := time.Now()
					result.prepare = sent.Sub(job.at) - result.wait
					result.status, _, err = r.send(ctx, o, identity)
					result.service = time.Since(sent)
					result.eventID = o.EventID.String()
					if result.status == 200 && err == nil {
						result.ledger, err = observationLedger(o, true)
					}
				}
				result.elapsed, result.err = time.Since(job.at), err
				results <- result
			}
		})
	}
	go func() { workers.Wait(); close(results) }()
	var rejected []time.Duration
	var firstErr error
	for result := range results {
		timing := &arrivals[result.id-initialID]
		timing.wait, timing.prepare, timing.service, timing.elapsed = result.wait, result.prepare, result.service, result.elapsed
		waits = append(waits, result.wait)
		switch {
		case result.err == nil && result.status == http.StatusOK:
			timing.outcome = confirmed
			p.Confirmed++
			endToEnd = append(endToEnd, result.elapsed)
			onWire = append(onWire, result.service)
			r.ledger[result.eventID] = result.ledger
		case result.err == nil && (result.status == http.StatusServiceUnavailable || result.status == http.StatusTooManyRequests):
			timing.outcome = retryable
			p.Retryable++
			rejected = append(rejected, result.elapsed)
		default:
			timing.outcome = failed
			p.Failed++
			if firstErr == nil {
				firstErr = fmt.Errorf("%s load event %d failed (status %d): %v", name, result.id, result.status, result.err)
			}
		}
	}
	stats := <-dispatch
	p.ClientDropped = stats.missed
	p.QueueCapacity, p.QueuePeaks = cap(jobs), stats.peaks
	elapsed := max(time.Since(start), r.options.Phase)
	stopReads()
	p.Reads = <-readerResults
	p.summarizeTimeline(arrivals)
	p.QueueWait = tailSummary(waits)
	p.DrainMS = float64(elapsed-r.options.Phase) / float64(time.Millisecond)
	p.Throughput = float64(p.Confirmed) / elapsed.Seconds()
	p.EndToEnd, p.OnWire, p.Rejected = tailSummary(endToEnd), tailSummary(onWire), tailSummary(rejected)
	return p, errors.Join(firstErr, ctx.Err())
}

type tailLatency struct {
	latency
	P999 float64 `json:"p999_ms"`
	Max  float64 `json:"max_ms"`
}

func tailSummary(samples []time.Duration) tailLatency {
	result := tailLatency{latency: summary(samples)}
	if len(samples) > 0 {
		// summary sorts in place. Preserve the worst sample even at low volume.
		result.P999 = float64(samples[(len(samples)*999+999)/1000-1]) / float64(time.Millisecond)
		result.Max = float64(samples[len(samples)-1]) / float64(time.Millisecond)
	}
	return result
}

func (r *productionRig) readWhileLoaded(ctx context.Context, start time.Time) map[string]productionReads {
	paths := []struct {
		path, name string
		interval   time.Duration
	}{
		{"/metrics", "metrics", 750 * time.Millisecond}, {"/api/v1/overview", "overview", time.Second},
		{"/api/v1/workflow-timeline?stage=display", "workflow", 2 * time.Second},
	}
	out := make(map[string]productionReads, len(paths))
	var readers sync.WaitGroup
	var mu sync.Mutex
	for _, endpoint := range paths {
		readers.Go(func() {
			var samples []time.Duration
			var report []metricsReading
			failures := 0
			var checkpoint *checkpointSample
			if endpoint.name == "metrics" {
				checkpoint = &checkpointSample{}
			}
			ticker := time.NewTicker(endpoint.interval)
			defer ticker.Stop()
			defer func() {
				mu.Lock()
				out[endpoint.name] = productionReads{Samples: report, Latency: summary(samples), Errors: failures, Checkpoint: checkpoint}
				mu.Unlock()
			}()
			for ctx.Err() == nil {
				begin := time.Now()
				status, _, data, err := r.request(ctx, http.MethodGet, endpoint.path, r.admin, nil)
				if ctx.Err() != nil {
					return
				}
				elapsed := time.Since(begin)
				var current checkpointSample
				if err != nil || status != http.StatusOK || !validManagementRead(endpoint.name, data, &current) {
					failures++
				} else {
					samples = append(samples, elapsed)
					if checkpoint != nil {
						checkpoint.peak(current)
						report = append(report, metricsReading{ms(begin.Sub(start)), ms(elapsed), current, controlCounters(data)})
					}
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
	}
	readers.Wait()
	return out
}

func waitForArrival(ctx context.Context, timer *time.Timer, until time.Time) bool {
	if d := time.Until(until); d > 0 {
		timer.Reset(d)
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
	return ctx.Err() == nil
}

func waitUntil(ctx context.Context, until time.Time) bool {
	if d := time.Until(until); d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
		}
	}
	return ctx.Err() == nil
}

// Checkpoint gauges are sampled by the same management scrape as the load.
type checkpointSample struct {
	PrimaryLog    uint64 `json:"primary_wal_frames"`
	ReplicaLog    uint64 `json:"replica_wal_frames"`
	PrimaryFrames uint64 `json:"primary_pending_frames"`
	ReplicaFrames uint64 `json:"replica_pending_frames"`
	Errors        uint64 `json:"checkpoint_errors_total"`
}

func validManagementRead(endpoint string, data []byte, checkpoint *checkpointSample) bool {
	switch endpoint {
	case "metrics":
		return checkpoint != nil && checkpoint.record(data)
	case "overview":
		var overview struct {
			Coverage struct {
				Events int `json:"events_retained"`
			} `json:"coverage"`
		}
		return json.Unmarshal(data, &overview) == nil && overview.Coverage.Events > 0
	case "workflow":
		var page struct {
			Items []struct {
				Session string `json:"session_id"`
			} `json:"items"`
			More *bool `json:"has_more"`
		}
		if json.Unmarshal(data, &page) != nil || page.Items == nil || page.More == nil {
			return false
		}
		for _, item := range page.Items {
			if item.Session == "" {
				return false
			}
		}
		return true
	}
	return false
}

func (s *checkpointSample) record(raw []byte) bool {
	// Require all protected-volume gauges in each scrape. Missing values
	// must not inherit a healthy reading from an earlier sample.
	var ready uint64
	required := map[string]*uint64{
		`sahara_control_wal_frames{volume="primary"}`:                &s.PrimaryLog,
		`sahara_control_wal_frames{volume="replica"}`:                &s.ReplicaLog,
		`sahara_control_checkpoint_pending_frames{volume="primary"}`: &s.PrimaryFrames,
		`sahara_control_checkpoint_pending_frames{volume="replica"}`: &s.ReplicaFrames,
		"sahara_control_checkpoint_errors_total":                     &s.Errors,
		"sahara_control_replica_ready":                               &ready,
	}
	seen := 0
	for row := range strings.SplitSeq(string(raw), "\n") {
		name, value, found := strings.Cut(row, " ")
		if !found {
			continue
		}
		target, tracked := required[name]
		if !tracked {
			continue
		}
		n, err := strconv.ParseUint(value, 10, 64)
		if err != nil || target == nil {
			return false
		}
		*target = max(*target, n)
		required[name] = nil
		seen++
	}
	return seen == len(required) && ready == 1
}

func (s *checkpointSample) peak(sample checkpointSample) {
	s.PrimaryLog = max(s.PrimaryLog, sample.PrimaryLog)
	s.ReplicaLog = max(s.ReplicaLog, sample.ReplicaLog)
	s.PrimaryFrames = max(s.PrimaryFrames, sample.PrimaryFrames)
	s.ReplicaFrames = max(s.ReplicaFrames, sample.ReplicaFrames)
	s.Errors = max(s.Errors, sample.Errors)
}

// Only plain, unlabelled controller counters belong in a shared report.
// Never retain identifiers or other labels from a Prometheus scrape.
func controlCounters(raw []byte) map[string]uint64 {
	out := make(map[string]uint64)
	for row := range strings.SplitSeq(string(raw), "\n") {
		name, value, ok := strings.Cut(row, " ")
		if !ok || !strings.HasPrefix(name, "sahara_control_") || !strings.HasSuffix(name, "_total") || strings.ContainsAny(name, "{}") {
			continue
		}
		if v, err := strconv.ParseUint(value, 10, 64); err == nil {
			out[name] = v
		}
	}
	return out
}
