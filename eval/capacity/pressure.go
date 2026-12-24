package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/sensor"
)

const pressureBacklog = 100

type pressureResult struct {
	QueueAccepted      int                  `json:"queue_admitted"`
	QueueRejected      int                  `json:"queue_rejected"`
	DurableRefusals    uint64               `json:"durable_refusals_after_restart"`
	QueueIDsChecked    int                  `json:"queue_ids_checked_after_restart"`
	CenterIDsChecked   int                  `json:"center_ids_checked"`
	CenterCapacity     pressureHTTPResponse `json:"center_capacity"`
	CenterRateLimit    pressureHTTPResponse `json:"center_rate_limit"`
	CapacityHTTPCount  int                  `json:"center_capacity_response_count"`
	RateLimitHTTPCount int                  `json:"center_rate_limit_response_count"`
	Retained           int                  `json:"center_retained"`
	ElapsedMS          int64                `json:"elapsed_ms"`
	Verified           bool                 `json:"verified"`
}

type pressureHTTPResponse struct {
	ID         string `json:"event_id"`
	Status     int    `json:"status"`
	Reason     string `json:"reason"`
	RetryAfter string `json:"retry_after"`
}

func pressure(ctx context.Context, dir string, rejected int) (pressureResult, error) {
	var result pressureResult
	started := time.Now()
	var connected atomic.Bool
	value, err := openLabWithRate(ctx, dir, pressureBacklog, 1, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if connected.Load() {
				next.ServeHTTP(w, r)
				return
			}
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		})
	})
	if err != nil {
		return result, err
	}
	defer value.close()

	cfg := value.config
	cfg.StateDir, cfg.ControlURL = filepath.Join(dir, "collector"), value.http.URL
	cfg.SensorID, cfg.NodeID, cfg.SpoolLimit = "edge-lab-http", "edge-lab", pressureBacklog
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

	for i := range pressureBacklog {
		reply, err := collector.Deliver(ctx, observation(i))
		if err == nil || reply.Status != http.StatusServiceUnavailable || reply.Source != "fallback" {
			return result, fmt.Errorf("disconnected delivery %d did not return fallback: %v", i, err)
		}
	}
	attempted := pressureBacklog + rejected
	for i := pressureBacklog; i < attempted; i++ {
		if _, err := collector.Deliver(ctx, observation(i)); err != delivery.ErrQueueFull {
			return result, fmt.Errorf("collector did not durably refuse input %d: %v", i, err)
		}
		result.QueueRejected++
	}
	if err := collector.Close(); err != nil {
		return result, err
	}
	collector, err = sensor.New(ctx, cfg, "outbox.db")
	if err != nil {
		return result, err
	}
	if err := collector.Outbox.DB.QueryRowContext(ctx, "SELECT capacity_refusals FROM outbox_recovery WHERE id=1").Scan(&result.DurableRefusals); err != nil {
		return result, err
	}
	if result.DurableRefusals != uint64(rejected) {
		return result, fmt.Errorf("durable refusal count %d, expected %d", result.DurableRefusals, rejected)
	}
	if err := reconcilePressureIDs(ctx, collector.Outbox.DB, "SELECT id FROM outbox", pressureBacklog, attempted); err != nil {
		return result, fmt.Errorf("reconcile restarted queue: %w", err)
	}
	result.QueueIDsChecked = attempted
	result.QueueAccepted = pressureBacklog

	connected.Store(true)
	for remaining := pressureBacklog; remaining != 0; {
		if err := collector.Synchronize(ctx); err != nil {
			return result, err
		}
		next, err := collector.Outbox.Pending(ctx)
		if err != nil || next >= remaining {
			return result, fmt.Errorf("collector did not drain: %d to %d: %v", remaining, next, err)
		}
		remaining = next
	}

	// Probe the real center with the collector's node credentials after its
	// database fills. A blocked collector lane intentionally honors Retry-After,
	// so these probes use the same endpoint directly to observe both limits.
	for i := attempted; i < attempted+rejected; i++ {
		reply, err := pressureHTTPProbe(ctx, value, i)
		if err != nil {
			return result, err
		}
		switch {
		case reply.Status == http.StatusServiceUnavailable && reply.Reason == "capacity_reached":
			if result.CenterCapacity.Status == 0 {
				result.CenterCapacity = reply
			}
			result.CapacityHTTPCount++
		case reply.Status == http.StatusTooManyRequests && reply.Reason == "rate_limited":
			if result.CenterRateLimit.Status == 0 {
				result.CenterRateLimit = reply
			}
			result.RateLimitHTTPCount++
		default:
			return result, fmt.Errorf("center probe %d: unexpected status %d or code %q", i, reply.Status, reply.Reason)
		}
	}
	if result.CapacityHTTPCount == 0 || result.RateLimitHTTPCount == 0 {
		return result, fmt.Errorf("center did not exercise both refusal classes: capacity=%d rate_limit=%d",
			result.CapacityHTTPCount, result.RateLimitHTTPCount)
	}
	result.CenterIDsChecked = attempted + rejected
	if err := reconcilePressureIDs(ctx, value.center.Store.DB, "SELECT id FROM events", pressureBacklog, result.CenterIDsChecked); err != nil {
		return result, fmt.Errorf("reconcile center: %w", err)
	}
	result.Retained = pressureBacklog
	result.ElapsedMS = time.Since(started).Milliseconds()
	result.Verified = true
	return result, nil
}

func pressureHTTPProbe(ctx context.Context, value *lab, index int) (pressureHTTPResponse, error) {
	item := observation(index)
	result := pressureHTTPResponse{ID: item.EventID.String()}
	body, err := json.Marshal(item)
	if err != nil {
		return result, err
	}
	status, headers, data, err := value.request(ctx, "/internal/v1/interact", body)
	if err != nil {
		return result, err
	}
	var payload struct {
		Detail struct {
			Code string `json:"code"`
		} `json:"detail"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return result, fmt.Errorf("center probe %d: invalid response status %d", index, status)
	}
	result.Status, result.Reason, result.RetryAfter = status, payload.Detail.Code, headers.Get("Retry-After")
	if result.RetryAfter != "60" {
		return result, fmt.Errorf("center probe %d: status %d missing the expected Retry-After", index, status)
	}
	return result, nil
}

func reconcilePressureIDs(ctx context.Context, db *sql.DB, query string, admitted, attempted int) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()

	actual := make(map[string]struct{}, admitted)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if _, duplicate := actual[id]; duplicate {
			return fmt.Errorf("duplicate stored ID %s", id)
		}
		actual[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	expected := make(map[string]struct{}, attempted)
	for i := range attempted {
		id := observation(i).EventID.String()
		if _, duplicate := expected[id]; duplicate {
			return fmt.Errorf("duplicate synthetic input ID %s", id)
		}
		expected[id] = struct{}{}
		_, found := actual[id]
		if found != (i < admitted) {
			return fmt.Errorf("wrong storage outcome for synthetic input %d, ID %s", i, id)
		}
	}
	if len(actual) != admitted {
		return fmt.Errorf("stored %d distinct IDs, expected %d", len(actual), admitted)
	}
	return nil
}
