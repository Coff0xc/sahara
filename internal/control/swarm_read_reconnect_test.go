package control

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/swarm"
)

// A real hub commits the first batch, but the probe never sees its acknowledgement.
// Both processes must be able to reopen their own stores and converge without
// manufacturing a receipt, even after the probe's recent-items window rolls over.
func TestSwarmReadReconnectAndLostAcknowledgement(t *testing.T) {
	ctx := t.Context()
	f := newControlFixture(t)
	var offline, loseAck atomic.Bool
	original := f.server.Handler
	f.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/interact" && offline.Load() {
			// Break the loopback connection before the original is accepted.
			panic(http.ErrAbortHandler)
		}
		if r.URL.Path == "/internal/v1/swarm/read-results" && loseAck.Swap(false) {
			recorded := httptest.NewRecorder()
			original.ServeHTTP(recorded, r)
			if recorded.Code != http.StatusOK {
				t.Errorf("first batch was not committed: %d", recorded.Code)
			}
			panic(http.ErrAbortHandler)
		}
		original.ServeHTTP(w, r)
	})
	v := registeredRuntime(t, f, "http")
	card := swarmCard{Node: "edge-01", Generation: 1, RequirePurchase: true, Services: []string{"erp", "crm"}}
	if err := f.server.commitSwarm(ctx, swarmChange{Action: "trial", Node: card.Node, Cards: []swarmCard{card}}); err != nil {
		t.Fatal(err)
	}
	if err := v.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	h := v.Handler()
	probe := httptest.NewServer(h)
	defer probe.Close()

	const total = 35
	want := make(map[string]swarm.ReadOutcome, total)
	for i := 0; i < total; i++ {
		o := swarm.ReadOutcome{Revision: 1, Service: "crm", Method: "GET", State: "write_succeeded", Reason: "receipt_unknown"}
		code := http.StatusOK
		switch i {
		case 0:
			o.Service, o.State, o.Reason, code = "erp", "render_failed", "binding_unavailable", 503
		case 1:
			o.State, o.Reason = "write_failed", "write_error"
		case 2:
			o.State, o.Reason = "write_failed", "short_write"
		case total - 1:
			offline.Store(true)
			o.State, o.Reason, code = "render_failed", "observation_queued", 503
		default:
			if i%2 == 0 {
				o.Method = "HEAD"
			}
		}
		svc, _ := swarm.Lookup(o.Service)
		req, err := http.NewRequestWithContext(ctx, o.Method, probe.URL+svc.Path+"?q=private-input", nil)
		if err != nil {
			t.Fatal(err)
		}
		// Simulate two post-header socket errors at the response writer. For all
		// other cases use an independent client against the loopback listener.
		if o.State == "write_failed" {
			rec := httptest.NewRecorder()
			req.RemoteAddr = "192.0.2.4:1234"
			h.ServeHTTP(faultResponseWriter{rec, o.Reason == "short_write"}, req)
			if rec.Code != code {
				t.Fatalf("writer case %d: %d", i, rec.Code)
			}
		} else {
			resp, err := probe.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			n, err := io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if err != nil || resp.StatusCode != code || (o.Method == "HEAD" && n != 0) || (code == 200 && o.Method == "GET" && n == 0) {
				t.Fatalf("case %d: status=%d bytes=%d error=%v", i, resp.StatusCode, n, err)
			}
		}
		// Only obtain the generated ID here. The expected classification is
		// fixed above, independently of both the outbox payload and hub rows.
		if err := v.Outbox.DB.QueryRowContext(ctx, "SELECT id FROM swarm_read_outbox ORDER BY rowid DESC LIMIT 1").Scan(&o.EventID); err != nil {
			t.Fatal(err)
		}
		if _, duplicate := want[o.EventID]; duplicate {
			t.Fatal("new request reused an event")
		}
		want[o.EventID] = o
	}
	probe.Close()
	count := func(db *sensor.Runtime, wantOriginal, wantResults int) {
		t.Helper()
		var originals, results int
		err := db.Outbox.DB.QueryRowContext(ctx, "SELECT (SELECT count(*) FROM outbox),(SELECT count(*) FROM swarm_read_outbox)").Scan(&originals, &results)
		if err != nil || originals != wantOriginal || results != wantResults {
			t.Fatalf("unconfirmed originals=%d results=%d: %v", originals, results, err)
		}
	}
	count(v, 1, total)
	offline.Store(false)
	loseAck.Store(true)
	if err := v.Synchronize(ctx); err == nil || loseAck.Load() {
		t.Fatal("expected lost acknowledgement")
	}
	count(v, 0, total)

	page := func(before int64) store.SwarmReadPage {
		t.Helper()
		path := "/api/v1/swarm?view=read-history&node=edge-01&limit=9"
		if before != 0 {
			path += "&before=" + strconv.FormatInt(before, 10)
		}
		res := f.request(t, "GET", path, f.admin, nil)
		var p store.SwarmReadPage
		if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &p) != nil || p.Node != card.Node || p.Missing != 0 ||
			strings.Contains(res.Body.String(), "private-input") || strings.Contains(res.Body.String(), "private failure details") {
			t.Fatalf("invalid history response: %d", res.Code)
		}
		return p
	}
	if got := page(0); got.Total != 32 || len(got.Items) != 9 {
		t.Fatal("hub did not retain exactly the first batch")
	}
	cfg := v.Config
	if err := v.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.server.Close(); err != nil {
		t.Fatal(err)
	}
	center, err := New(ctx, f.config)
	if err != nil {
		t.Fatal(err)
	}
	defer center.Close()
	f.server = center
	if got := page(0); got.Total != 32 {
		t.Fatal("hub lost committed results on restart")
	}
	hub := httptest.NewServer(center.Handler)
	defer hub.Close()
	cfg.ControlURL = hub.URL
	restarted, err := sensor.NewHTTP(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Close()
	count(restarted, 0, total)
	for range 2 {
		if err := restarted.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	count(restarted, 0, 0)
	var before int64
	for i, size := range []int{9, 9, 9, 8} {
		p := page(before)
		if p.Total != total || len(p.Items) != size || (i == 3) != (p.NextBefore == 0) || (before != 0 && p.NextBefore >= before) {
			t.Fatalf("page %d: total=%d returned=%d cursor=%d", i+1, p.Total, len(p.Items), p.NextBefore)
		}
		for _, item := range p.Items {
			expected, ok := want[item.EventID]
			if !ok || item.ReadOutcome != expected || item.Generation != 1 || item.SensorID != "edge-01-http" || item.Created <= 0 || item.Recorded <= 0 {
				t.Fatalf("unexpected or duplicate outcome on page %d, state=%s reason=%s", i+1, item.State, item.Reason)
			}
			delete(want, item.EventID)
		}
		before = p.NextBefore
	}
	var originals, paired int
	err = center.Store.DB.QueryRowContext(ctx, `SELECT count(*),count(r.event_id) FROM events e
 JOIN event_evidence a ON e.id=a.event_id LEFT JOIN swarm_read_results r ON r.event_id=e.id
 WHERE a.node_id='edge-01' AND e.target='status'`).Scan(&originals, &paired)
	if err != nil || len(want) != 0 || originals != total || paired != total {
		t.Fatalf("unmatched=%d originals=%d paired=%d: %v", len(want), originals, paired, err)
	}
	if valid, err := center.Store.VerifyAudit(ctx); err != nil || !valid {
		t.Fatal("invalid audit chain", err)
	}
	t.Log("35 originals and distinct results, 32 committed before lost ACK, 35 replayed, 0 pending, pages 9+9+9+8")
}
