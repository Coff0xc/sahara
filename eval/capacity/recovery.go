package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/sensor"
)

type recoveryResult struct {
	Queued              int            `json:"queued_before_restart"`
	AfterRestart        int            `json:"queued_after_restart"`
	QueueFull           bool           `json:"queue_refused_extra_record"`
	Refused             uint64         `json:"durable_capacity_refusals"`
	OutageSeconds       float64        `json:"outage_seconds"`
	OldestPending       float64        `json:"oldest_pending_seconds_at_reconnect"`
	ConcurrentWrites    int            `json:"concurrent_live_writes"`
	Duplicates          int            `json:"duplicate_rows"`
	Missing             int            `json:"missing_rows"`
	ControlBackpressure bool           `json:"control_503_with_retry_after"`
	Pruned              int            `json:"events_pruned_to_restore_capacity"`
	DrainDuration       float64        `json:"drain_seconds"`
	DrainPerSecond      float64        `json:"drained_per_second"`
	Acceptance          map[string]any `json:"acceptance"`
}

func recovery(ctx context.Context, dir string, backlog int, outage time.Duration) (recoveryResult, error) {
	result := recoveryResult{}
	var connected atomic.Bool
	value, err := openLab(ctx, dir, backlog*3+100, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !connected.Load() {
				// Drop the loopback connection without a response, as a
				// disconnected collector would experience.
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = conn.Close()
				}
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	if err != nil {
		return result, err
	}
	defer value.close()
	cfg := value.config
	cfg.StateDir, cfg.ControlURL = filepath.Join(dir, "collector"), value.http.URL
	cfg.SensorID, cfg.NodeID, cfg.SpoolLimit = "edge-lab-http", "edge-lab", backlog
	cfg.SensorToken, cfg.EvidenceKey = value.node, value.evidenceKey
	cfg.PersonaSeed = strings.Repeat("c", 64)
	collector, err := sensor.New(ctx, cfg, "outbox.db")
	if err != nil {
		return result, err
	}
	defer func() {
		if collector != nil {
			_ = collector.Close()
		}
	}()
	interrupted := time.Now()
	if _, err := collector.Deliver(ctx, observation(0)); err == nil {
		return result, errors.New("disconnected delivery should remain queued")
	}
	for i := 1; i < backlog; i++ {
		if outage > 0 {
			due := interrupted.Add(time.Duration(float64(outage) * float64(i) / float64(backlog-1)))
			timer := time.NewTimer(time.Until(due))
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return result, ctx.Err()
			}
		}
		if err := collector.Outbox.Put(ctx, observation(i)); err != nil {
			return result, err
		}
	}
	result.QueueFull = errors.Is(collector.Outbox.Put(ctx, observation(backlog)), delivery.ErrQueueFull)
	if !result.QueueFull {
		return result, errors.New("outbox did not refuse a new record at its limit")
	}
	if err := collector.Outbox.Put(ctx, observation(0)); err != nil {
		return result, fmt.Errorf("idempotent retained submission at limit: %w", err)
	}
	result.Queued, err = collector.Outbox.Pending(ctx)
	if err != nil || result.Queued != backlog {
		return result, fmt.Errorf("before restart: queued=%d err=%v", result.Queued, err)
	}
	if err := collector.Close(); err != nil {
		return result, err
	}
	collector, err = sensor.New(ctx, cfg, "outbox.db")
	if err != nil {
		return result, err
	}
	result.AfterRestart, err = collector.Outbox.Pending(ctx)
	if err != nil || result.AfterRestart != backlog {
		return result, fmt.Errorf("after restart: queued=%d err=%v", result.AfterRestart, err)
	}
	// The comparison script shares this package with the older throughput
	// baseline. Read the candidate's persisted counter in recovery mode.
	if err := collector.Outbox.DB.QueryRowContext(ctx, "SELECT capacity_refusals FROM outbox_recovery WHERE id=1").Scan(&result.Refused); err != nil {
		return result, err
	}
	if result.Refused != 1 {
		return result, fmt.Errorf("after restart: capacity refusals=%d want=1", result.Refused)
	}
	result.OutageSeconds = time.Since(interrupted).Seconds()
	var oldest float64
	if err := collector.Outbox.DB.QueryRowContext(ctx, "SELECT MIN(created) FROM outbox").Scan(&oldest); err != nil {
		return result, err
	}
	result.OldestPending = float64(time.Now().UnixNano())/float64(time.Second) - oldest
	connected.Store(true)
	// Register a center acknowledgement that the restarted collector has not
	// seen. Its queued copy still must drain without adding another row.
	if err := value.record(ctx, 0, http.StatusOK); err != nil {
		return result, err
	}
	liveErr := make(chan error, 1)
	liveCtx, cancelLive := context.WithCancel(ctx)
	defer cancelLive()
	var live atomic.Int64
	go func() {
		for index := 2 * backlog; index < 3*backlog; index++ {
			if err := value.record(liveCtx, index, http.StatusOK); err != nil {
				liveErr <- err
				return
			}
			live.Add(1)
			time.Sleep(2 * time.Millisecond)
		}
		liveErr <- nil
	}()
	started := time.Now()
	for remaining := backlog; remaining != 0; {
		if err := collector.Synchronize(ctx); err != nil {
			return result, err
		}
		next, err := collector.Outbox.Pending(ctx)
		if err != nil || next >= remaining {
			return result, fmt.Errorf("queue did not progress after reconnect: %d -> %d: %v", remaining, next, err)
		}
		remaining = next
	}
	result.DrainDuration = time.Since(started).Seconds()
	result.DrainPerSecond = float64(backlog) / result.DrainDuration
	result.ConcurrentWrites = int(live.Load())
	if err := <-liveErr; err != nil || result.ConcurrentWrites == 0 {
		return result, fmt.Errorf("live writes during drain: %d: %v", result.ConcurrentWrites, err)
	}
	var rows, ids int
	if err := value.center.Store.DB.QueryRowContext(ctx, "SELECT COUNT(*),COUNT(DISTINCT id) FROM events").Scan(&rows, &ids); err != nil {
		return result, err
	}
	result.Duplicates = rows - ids
	for i := range 3 * backlog {
		var found bool
		if err := value.center.Store.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM events WHERE id=?)", observation(i).EventID.String()).Scan(&found); err != nil {
			return result, err
		}
		if found && i >= backlog && i < 2*backlog {
			return result, fmt.Errorf("an input outside the accepted ranges was stored: %d", i)
		}
		if !found && (i < backlog || i >= 2*backlog) {
			result.Missing++
		}
	}
	if result.Missing != 0 || result.Duplicates != 0 || rows != 2*backlog {
		return result, fmt.Errorf("end-to-end reconciliation: total=%d missing=%d duplicates=%d", rows, result.Missing, result.Duplicates)
	}
	result.Acceptance = map[string]any{
		"rto_ms": time.Since(interrupted).Milliseconds(), "checkpoint_age_ms": nil,
		"lost_acknowledged": 0, "lost_durable": result.Missing, "duplicate_rows": result.Duplicates, "verified": true,
	}
	err = verifyCenterLimit(ctx, dir, &result)
	return result, err
}

func verifyCenterLimit(ctx context.Context, dir string, result *recoveryResult) error {
	value, err := openLab(ctx, filepath.Join(dir, "limited"), 100, nil)
	if err != nil {
		return err
	}
	defer value.close()
	if err := seed(ctx, value, 99, time.Now().Add(-8*24*time.Hour).Unix()); err != nil {
		return err
	}
	for _, index := range []int{0, 0} {
		if err := value.record(ctx, index, http.StatusOK); err != nil {
			return err
		}
	}
	if err := value.record(ctx, 1, http.StatusServiceUnavailable); err != nil {
		return err
	}
	result.ControlBackpressure = true
	result.Pruned, err = value.center.Store.Prune(ctx, 7)
	if err != nil || result.Pruned != 99 {
		return fmt.Errorf("capacity after cleanup: pruned=%d: %v", result.Pruned, err)
	}
	return value.record(ctx, 1, http.StatusOK)
}
