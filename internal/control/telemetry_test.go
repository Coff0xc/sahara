package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/analytics"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const telemetryPath = "/api/v1/telemetry"

func readTelemetry(t *testing.T, f *controlFixture, query string) telemetryResponse {
	t.Helper()
	r := f.request(t, "GET", telemetryPath+query, f.admin, nil)
	var got telemetryResponse
	if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(r.Body.Bytes(), &got) != nil {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	for _, secret := range []string{"peer_ref", "session_key", "sealed", "source_ref", "192.0.2.13", strings.Repeat("b", 64)} {
		if strings.Contains(r.Body.String(), secret) {
			t.Fatal("private field in telemetry")
		}
	}
	return got
}

func TestTelemetryReplayCapacityRecoveryAndRetention(t *testing.T) {
	f := newControlFixture(t)
	f.server.Config.MaxEvents = 1
	one := model.Observation{EventID: uuid.New(), SensorID: "edge-01-http", SessionKey: strings.Repeat("b", 64), PeerRef: strings.Repeat("e", 24), Transport: "http", Target: "root", Method: "GET", Respond: true}
	two := one
	two.EventID = uuid.New()
	send := func(o model.Observation, want int) {
		t.Helper()
		if r := f.request(t, "POST", "/internal/v1/interact", f.node, o); r.Code != want {
			t.Fatal(r.Code, r.Body.String())
		}
	}
	send(one, 200)
	send(one, 200)
	send(two, 503)
	f.server.Config.MaxEvents = 2
	send(two, 200)
	connection := uuid.NewString()
	send(controlLifecycleObservation(t, f, "192.0.2.13", connection, "connected"), 200)
	closed := controlLifecycleObservation(t, f, "192.0.2.13", connection, "closed")
	send(closed, 200)
	send(closed, 200)
	if _, err := f.server.Store.DB.Exec("UPDATE ssh_lifecycle SET observed_at=created-600 WHERE stage='closed'"); err != nil {
		t.Fatal(err)
	}
	input := heartbeatInput{SensorID: "edge-01-http", Pending: 3, Queue: &model.QueueUsage{Capacity: 20, Ordinary: model.QueueLane{Depth: 3, Oldest: time.Now().Add(-80 * time.Second).Unix()}, Refused: 1, ReplayFailure: 2}}
	if r := f.request(t, "POST", "/internal/v1/heartbeat", f.node, input); r.Code != 200 {
		t.Fatal(r.Code)
	}
	report := readTelemetry(t, f, "")
	i := report.Stages.Ingress
	if i.Received != 7 || i.Accepted != 4 || i.Stream != 3 || i.Refused != 1 || i.Capacity != 1 || i.Duplicates != 2 || i.Ack != 6 || i.Failed != 0 || i.State != "partial" {
		t.Fatalf("%+v", i)
	}
	if report.Stages.Queues.Pending != 3 || report.Stages.Queues.Unknown != 1 || report.Stages.Samples["edge-01"]["http"].Usage.ReplayFailure != 2 {
		t.Fatal(report.Stages)
	}
	if report.High != 3 || report.Missing != 0 || report.Totals.Records != 3 || report.Nodes["edge-01"].Interactions != 2 || report.Protocols["ssh"].Late != 1 || report.Totals.Timed != 1 || report.Totals.NoCapture != 2 || report.Totals.Gaps != 2 || len(report.Repeats) != 1 || report.Repeats[0].Records != 2 {
		t.Fatalf("%+v %+v %+v", report.SiteSummary, report.Repeats, report.Nodes)
	}
	f.server.terminalMu.Lock()
	f.server.recordQueueUsage(input.SensorID, input.Queue, time.Now().Add(-3*time.Minute))
	f.server.terminalMu.Unlock()
	filtered := readTelemetry(t, f, "?protocol=http&node_id=edge-01&timezone=Asia%2FShanghai")
	if filtered.Totals.Records != 2 || filtered.High != 3 || filtered.Stages.Queues.Stale != 1 || filtered.Stages.Samples["edge-01"]["http"].Usage != nil {
		t.Fatal(filtered.SiteSummary)
	}
	if _, err := f.server.Store.DB.Exec("UPDATE events SET created=1 WHERE id=?", one.EventID.String()); err != nil {
		t.Fatal(err)
	}
	if n, err := f.server.Store.Prune(t.Context(), 7); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	pruned := readTelemetry(t, f, "")
	if pruned.High != 3 || pruned.Retained != 2 || pruned.Missing != 1 || pruned.Pruned != 1 || pruned.Archived != 0 || pruned.Totals.Records != 2 || pruned.Stages.Ingress.Accepted != 4 {
		t.Fatal(pruned.SiteSummary)
	}
}

func TestTelemetryRollupRequiresDistinctConsistentSites(t *testing.T) {
	a, b := newControlFixture(t), newControlFixture(t)
	const query = "?view=summary&from=2020-01-01T00:00:00Z&until=2020-01-02T00:00:00Z"
	read := func(f *controlFixture) analytics.SiteSummary {
		id := insertSyntheticSearchEvent(t, f, strings.Repeat("b", 64))
		if _, err := f.server.Store.DB.Exec("UPDATE events SET created=1577836800 WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
		r := f.request(t, "GET", telemetryPath+query, f.admin, nil)
		var s analytics.SiteSummary
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &s) != nil || strings.Contains(r.Body.String(), "edge-01") || strings.Contains(r.Body.String(), "queue") || s.Totals.Records != 1 {
			t.Fatal(r.Code, r.Body.String())
		}
		return s
	}
	first, second := read(a), read(b)
	merge := func(s analytics.SiteSummary, want int) {
		t.Helper()
		r := a.request(t, "POST", telemetryPath+"/aggregate", a.admin, map[string]any{"sites": []analytics.SiteSummary{first, s}})
		if r.Code != want {
			t.Fatal(r.Code, r.Body.String())
		}
		if want == 200 {
			var out analytics.SiteRollup
			if json.Unmarshal(r.Body.Bytes(), &out) != nil || out.Totals.Records != 2 || out.Protocols["http"].Records != 2 || len(out.Sites) != 2 {
				t.Fatal(r.Body.String())
			}
		}
	}
	merge(second, 200)
	merge(first, 422)
	bad := second
	bad.Until = bad.Until.Add(-time.Hour)
	merge(bad, 422)
	bad = second
	bad.Totals.Records++
	merge(bad, 422)
	bad = second
	bad.Missing++
	merge(bad, 422)
	for _, query := range []string{"?bucket=month", "?bucket=day&bucket=hour", "?site=other", "?timezone=Local", "?from=bad", "?timezone=..%2FUTC", "?protocol=invalid", "?until=2024-03-01T00:00:00Z&from=2023-01-01T00:00:00Z"} {
		if r := a.request(t, "GET", telemetryPath+query, a.admin, nil); r.Code != 422 {
			t.Fatal(query, r.Code)
		}
	}
	if r := a.request(t, "GET", telemetryPath, a.node, nil); r.Code != 401 {
		t.Fatal(r.Code)
	}
	if !permits(operator.Administrator, "GET", "GET "+telemetryPath) || permits(operator.Analyst, "GET", "GET "+telemetryPath) {
		t.Fatal("telemetry operator scope")
	}
}

func TestTelemetryStorageFailureBeforeAndAfterAdmission(t *testing.T) {
	w := analytics.Window{From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Minute)}
	m := ingressMeter{since: w.From.UnixNano()}
	var failed, refused, committed, replayed ingressReceipt
	failed.storageError(errors.New("synthetic database error"))
	refused.storageError(fmt.Errorf("paired writer: %w", store.ErrReplica))
	committed.accept(false, true, 0)
	committed.storageError(store.ErrReplica)
	replayed.accept(true, true, 0)
	replayed.storageError(errors.New("response failed"))
	for _, r := range []ingressReceipt{failed, refused, committed, replayed} {
		m.record(r)
	}
	i := m.snapshot(w)
	if i.Received != 4 || i.Refused != 1 || i.Replica != 1 || i.Failed != 1 || i.Duplicates != 1 || i.Accepted != 1 || i.Stream != 1 || i.Ack != 0 {
		t.Fatalf("admission/response failure classification: %+v", i)
	}
}

func TestTelemetryReceiptHistoryBounds(t *testing.T) {
	start := time.Now().Add(-time.Hour).UTC()
	meter := ingressMeter{since: start.UnixNano(), receipts: make([]ingressReceipt, maxReceipts)}
	for i := range meter.receipts {
		meter.receipts[i] = ingressReceipt{at: start.Add(time.Second).UnixNano(), state: admittedIngress}
	}
	meter.record(ingressReceipt{state: failedIngress})
	result := meter.snapshot(analytics.Window{From: start, Until: time.Now().Add(time.Minute)})
	if result.State != "partial" || result.Failed != 1 || result.Received != 1 {
		t.Fatal(result)
	}
	if v := meter.snapshot(analytics.Window{From: start.Add(-time.Hour), Until: start}); v.State != "unavailable" {
		t.Fatal(v)
	}
}
