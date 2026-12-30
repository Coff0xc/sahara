package control

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/api"
	"github.com/Coff0xc/sahara/internal/store"
)

const (
	refusedIngress = iota
	replicaRefusedIngress
	failedIngress
	admittedIngress
	replayIngress
)

// Keep only completion times and flags, never event IDs or payloads. A restart
// or overwrite advances the observed floor instead of claiming a zero count.
type ingressReceipt struct {
	at                                       int64
	state                                    uint8
	capacity, stream, timed, late, ackFailed bool
}

func (r *ingressReceipt) accept(replayed, stream bool, observed float64) {
	r.state = admittedIngress
	if replayed {
		r.state = replayIngress
	}
	r.stream = stream
	r.timed = observed > 0
	r.late = r.timed && float64(time.Now().UnixNano())/1e9-observed >= analytics.LateSeconds
}

func (r *ingressReceipt) storageError(err error) {
	if r.state == admittedIngress || r.state == replayIngress {
		r.ackFailed = true
		return
	}
	if errors.Is(err, store.ErrReplica) {
		r.state = replicaRefusedIngress
		return
	}
	r.state = failedIngress
}

const maxReceipts = 65536

// The capacity suite supplies a per-server clock through its test context.
// No request, environment variable or persistent setting can change it.
type ingressClockKey struct{}

func WithIngressClockForTest(t interface {
	Helper()
	Context() context.Context
}, now func() time.Time) context.Context {
	t.Helper()
	return context.WithValue(t.Context(), ingressClockKey{}, now)
}

func newIngressMeter(ctx context.Context) ingressMeter {
	now, _ := ctx.Value(ingressClockKey{}).(func() time.Time)
	if now == nil {
		now = time.Now
	}
	return ingressMeter{clock: now, since: now().UnixNano()}
}

func (m *ingressMeter) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

type ingressMeter struct {
	clock         func() time.Time
	mu            sync.Mutex
	flushMu       sync.Mutex
	lastAttempt   int64
	writeFailures int
	since         int64
	flushingUntil int64 // arrivals during a frozen batch belong to the next interval
	next          int
	receipts      []ingressReceipt
}

func (m *ingressMeter) record(r ingressReceipt) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.at = max(m.since, m.flushingUntil, m.now().UnixNano())
	if len(m.receipts) < maxReceipts {
		m.receipts = append(m.receipts, r)
		return (len(m.receipts) >= 128 || r.at-m.since >= int64(5*time.Second)) && r.at >= m.lastAttempt
	}
	m.since = max(m.since, m.receipts[m.next].at+1)
	r.at = max(r.at, m.since)
	m.receipts[m.next] = r
	m.next = (m.next + 1) % maxReceipts
	return r.at >= m.lastAttempt
}

type ingressTotals struct {
	Persisted     int       `json:"persisted_receipts"`
	CoverageGaps  int       `json:"coverage_gaps"`
	Invalid       int       `json:"invalid_receipts"`
	WriteFailures int       `json:"batch_write_failures"`
	Since         time.Time `json:"tracked_since"`
	Through       time.Time `json:"tracked_until"`
	State         string    `json:"coverage"`
	Received      int       `json:"received"`
	Accepted      int       `json:"accepted"`
	Stream        int       `json:"new_stream_records"`
	Duplicates    int       `json:"duplicates"`
	Refused       int       `json:"refused"`
	Capacity      int       `json:"capacity_refusals"`
	Replica       int       `json:"replica_refusals"`
	Failed        int       `json:"failed"`
	Ack           int       `json:"acknowledged"`
	Timed         int       `json:"observed_time_available"`
	Late          int       `json:"late"`
}

func (m *ingressMeter) snapshot(w analytics.Window) ingressTotals {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := ingressTotals{Since: time.Unix(0, m.since).UTC(), Through: m.now().UTC(), State: "complete"}
	if !v.Since.Before(w.Until) || !w.From.Before(v.Through) {
		v.State = "unavailable"
		return v
	}
	if v.Since.After(w.From) || v.Through.Before(w.Until) {
		v.State = "partial"
	}
	start, stop := max(w.From.UnixNano(), m.since), w.Until.UnixNano()
	for _, r := range m.receipts {
		if r.at < start || r.at >= stop {
			continue
		}
		v.count(r)
	}
	return v
}

func (v *ingressTotals) count(r ingressReceipt) bool {
	// A capacity refusal is distinct from a replica refusal. The producer
	// sets capacity only for refusedIngress. Preserve other historical flags
	// which do not affect the outcome classification.
	if r.state > replayIngress || r.capacity && r.state != refusedIngress {
		v.Invalid++
		if v.State == "complete" {
			v.State = "partial"
		}
		return false
	}
	v.Received++
	switch r.state {
	case refusedIngress, replicaRefusedIngress:
		v.Refused++
		if r.state == replicaRefusedIngress {
			v.Replica++
		}
		if r.capacity {
			v.Capacity++
		}
	case failedIngress:
		v.Failed++
	case admittedIngress, replayIngress:
		if !r.ackFailed {
			v.Ack++
		}
		if r.state == replayIngress {
			v.Duplicates++
			return true
		}
		v.Accepted++
		if r.stream {
			v.Stream++
		}
		if r.timed {
			v.Timed++
		}
		if r.late {
			v.Late++
		}
	}
	return true
}

type telemetryStages struct {
	Scope           string                               `json:"scope"`
	Ingress         ingressTotals                        `json:"ingress"`
	IngressSLIs     ingressServiceLevels                 `json:"ingress_service_levels"`
	Queues          queueSummary                         `json:"queues"`
	Samples         map[string]map[string]queueStatus    `json:"queue_samples"`
	Listeners       map[string]map[string]listenerStatus `json:"listener_samples"`
	Checked         time.Time                            `json:"checked_at"`
	RetentionDays   int                                  `json:"retention_days"`
	ArchiveRequired bool                                 `json:"archive_required"`
	LateSeconds     int                                  `json:"late_threshold_seconds"`
}

type telemetryResponse struct {
	analytics.TelemetryReport
	Stages telemetryStages `json:"stages"`
}

func telemetryWindow(raw string, now time.Time) (analytics.Window, bool, error) {
	q, err := url.ParseQuery(raw)
	w := analytics.Window{Until: now.UTC(), Timezone: "UTC", Bucket: "hour"}
	if err != nil {
		return w, false, analytics.ErrRange
	}
	for key, values := range q {
		if len(values) != 1 || values[0] == "" || len(values[0]) > 160 {
			return w, false, analytics.ErrRange
		}
		v := values[0]
		switch key {
		case "from":
			w.From, err = time.Parse(time.RFC3339Nano, v)
		case "until":
			w.Until, err = time.Parse(time.RFC3339Nano, v)
		case "timezone":
			w.Timezone = v
		case "bucket":
			w.Bucket = v
		case "protocol":
			w.Protocol = v
		case "node_id":
			w.Node = v
		case "task_family":
			w.Task = v
		case "evidence":
			w.Evidence = v
		case "view":
			if v != "summary" && v != "signed" {
				err = analytics.ErrRange
			}
		default:
			err = analytics.ErrRange
		}
		if err != nil {
			return w, false, analytics.ErrRange
		}
	}
	if !q.Has("from") {
		w.From = w.Until.Add(-24 * time.Hour)
	}
	return w, q.Has("view"), nil
}

func (s *Server) telemetry(writer http.ResponseWriter, r *http.Request) {
	w, summary, err := telemetryWindow(r.URL.RawQuery, time.Now())
	if err != nil {
		api.Error(writer, 422, "invalid_telemetry_window")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	report, err := analytics.Telemetry(ctx, s.Store, w)
	if errors.Is(err, analytics.ErrRange) {
		api.Error(writer, 422, "invalid_telemetry_window")
		return
	}
	if err != nil {
		s.storageError(writer, err)
		return
	}
	if summary && r.URL.Query().Get("view") == "signed" {
		s.writeSignedSummary(writer, r.WithContext(ctx), report)
		return
	}
	if summary {
		api.JSON(writer, 200, report.SiteSummary)
		return
	}
	nodes, err := s.Registry.ListHealth(ctx)
	if err != nil {
		s.storageError(writer, err)
		return
	}
	now := time.Now().UTC()
	ingress, err := s.ingressHistory(ctx, w)
	if err != nil {
		s.storageError(writer, err)
		return
	}
	stages := telemetryStages{Scope: "site_wide_completion_window_and_latest_heartbeats", Ingress: ingress,
		IngressSLIs: ingressSLIs(ingress, s.Config.IngressAdmissionSLOBPS, s.Config.IngressHandlerSLOBPS),
		Samples:     map[string]map[string]queueStatus{}, Listeners: map[string]map[string]listenerStatus{},
		Checked: now, RetentionDays: s.Config.RetentionDays, ArchiveRequired: s.Config.RetentionArchiveRequired, LateSeconds: analytics.LateSeconds}
	for _, node := range nodes {
		if node["revoked"].(bool) {
			continue
		}
		id := node["id"].(string)
		stages.Samples[id] = s.collectorQueues(id, now, &stages.Queues)
		stages.Listeners[id] = s.collectorTraffic(id, now)
	}
	api.JSON(writer, 200, telemetryResponse{report, stages})
}

func (s *Server) aggregateTelemetry(writer http.ResponseWriter, r *http.Request) {
	var body struct {
		Sites  []analytics.SiteSummary `json:"sites"`
		Signed []analytics.SignedSite  `json:"signed_sites"`
	}
	if !api.DecodeJSON(writer, r, &body, api.MaxEventBody) {
		return
	}
	if body.Signed != nil {
		if body.Sites != nil {
			api.Error(writer, 422, "mixed_telemetry_sources")
			return
		}
		s.verifiedRollup(writer, body.Signed)
		return
	}
	rollup, err := analytics.AggregateSites(body.Sites)
	if err != nil {
		api.Error(writer, 422, "inconsistent_telemetry_summaries")
		return
	}
	api.JSON(writer, 200, rollup)
}
