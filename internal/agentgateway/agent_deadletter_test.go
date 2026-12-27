package agentgateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/insider"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/google/uuid"
)

func TestAgentDeadletterManualInterruptionAndUncertainReceipt(t *testing.T) {
	for _, mode := range []string{"denied", "expired", "restart", "unavailable", "wrong_id", "missing_ack"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			g, _ := testGateway(t)
			var reviewed, healthy atomic.Int32
			var id string
			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/internal/v1/heartbeat":
					_, _ = w.Write([]byte(`{"status":"ok"}`))
				case "/internal/v1/agent-actions/preflight":
					if mode == "denied" {
						w.WriteHeader(403)
						return
					}
					json.NewEncoder(w).Encode(map[string]string{"status": "eligible", "event_id": id})
				case "/internal/v1/agent-actions":
					var sent insider.Action
					if json.NewDecoder(r.Body).Decode(&sent) != nil {
						t.Error("invalid test event")
					}
					if sent.EventID != id {
						healthy.Add(1)
						w.WriteHeader(202)
						return
					}
					reviewed.Add(1)
					if mode == "unavailable" {
						w.WriteHeader(503)
						return
					}
					w.WriteHeader(202)
					if mode == "wrong_id" {
						_, _ = w.Write([]byte(`{"event_id":"unexpected"}`))
					}
				default:
					t.Error("unexpected path")
				}
			}))
			defer hub.Close()
			g.Config.ControlURL = hub.URL
			g.Outbox.BindAgent(g.Config)
			a := queueAgentAction(t, g)
			id = a.EventID
			d, err := g.Outbox.BeginDispatch(ctx, a)
			if err != nil || g.Outbox.RejectDispatch(ctx, d, "control_422") != nil {
				t.Fatal("rejection setup")
			}
			page, err := g.Outbox.ListDead(ctx, "", 10)
			if err != nil || len(page.Items) != 1 || !page.Items[0].Candidate {
				t.Fatal("local review candidate")
			}
			ref, digest := page.Items[0].Ref, strings.Repeat("a", 64)
			raw, err := g.Outbox.ArchiveOriginal(ctx, ref)
			if err != nil || g.Outbox.RecordAgentArchive(ctx, ref, digest) != nil {
				t.Fatal("archive receipt")
			}
			if err = g.Outbox.ResolveDead(ctx, ref, digest, "requeue", raw, func(context.Context, string, float64) error { return nil }); err != nil {
				t.Fatal(err)
			}
			if mode == "restart" {
				if _, err = g.Outbox.BeginDispatch(ctx, a); err != nil {
					t.Fatal(err)
				}
				if g.Outbox.Close() != nil {
					t.Fatal("cannot close queue")
				}
				reopened, e := delivery.OpenAgentOutbox(ctx, g.Outbox.Path, g.Config.SpoolLimit)
				if e != nil {
					t.Fatal(e)
				}
				g.Outbox = reopened
				g.Outbox.BindAgent(g.Config)
			}
			if mode == "expired" {
				g.now = func() time.Time { return time.Now().Add(11 * time.Minute) }
			}
			queueAgentAction(t, g)
			for range 3 {
				if err = g.Synchronize(ctx); err != nil {
					t.Fatal(err)
				}
			}
			var want int32 = 1
			if mode == "denied" || mode == "expired" || mode == "restart" {
				want = 0
			}
			page, err = g.Outbox.ListDead(ctx, "", 10)
			if err != nil || len(page.Items) != 1 || page.Items[0].Candidate || page.Summary.Other != 1 || reviewed.Load() != want || healthy.Load() != 1 {
				t.Fatal("manual delivery repeated or healthy tail stuck", reviewed.Load(), healthy.Load(), err)
			}
			audit, err := g.Outbox.ListAgentReviews(ctx, "", 10)
			if err != nil || len(audit.Entries) != 3 || audit.Entries[2].Action != "unconfirmed" {
				t.Fatal("missing interrupted receipt", err)
			}
		})
	}
}

func TestAgentDeadletterTelemetryNegotiatesAndWithdraws(t *testing.T) {
	g, _ := testGateway(t)
	ctx := t.Context()
	a := queueAgentAction(t, g)
	if err := g.Outbox.Reject(ctx, a, "private-reason"); err != nil {
		t.Fatal(err)
	}
	var count atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var report struct {
			Sensor  string                     `json:"sensor_id"`
			Pending int                        `json:"pending"`
			Dead    *delivery.AgentDeadSummary `json:"agent_dead"`
		}
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if r.URL.Path != "/internal/v1/heartbeat" || dec.Decode(&report) != nil || report.Pending != 0 {
			t.Error("unexpected heartbeat")
		}
		switch n := count.Add(1); n {
		case 1, 4, 5:
			if report.Dead != nil {
				t.Error("legacy center received extension", n)
			}
		case 2, 3:
			if report.Dead == nil || !report.Dead.Valid() || report.Dead.Total != 1 || report.Dead.Other != 1 || report.Dead.UnderHour != 1 {
				t.Error("bad summary")
			}
			if n == 3 {
				w.WriteHeader(422)
				return
			}
		default:
			t.Error("extra request")
		}
		if count.Load() >= 4 {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		} else {
			_, _ = w.Write([]byte(`{"status":"ok","agent_dead_version":1}`))
		}
	}))
	defer hub.Close()
	g.Config.ControlURL = hub.URL
	for range 4 {
		if err := g.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if count.Load() != 5 || g.reportDead.Load() {
		t.Fatal("negotiation downgrade failed")
	}
	health := request(g, http.MethodGet, "/_sensor/healthz", "127.0.0.1:5121", nil)
	if health.Code != 503 || !strings.Contains(health.Body.String(), `"agent_dead"`) {
		t.Fatal("local degraded summary missing")
	}
	for _, s := range []string{a.EventID, a.Principal, a.Resource, "private-reason"} {
		if strings.Contains(health.Body.String(), s) {
			t.Fatal("leaked detail")
		}
	}
}

func TestAgentDeadletterFullSkipsCorruptHeadAndPermanentFailures(t *testing.T) {
	g, _ := testGateway(t)
	ctx := t.Context()
	g.Outbox.DeadLetterLimit = 1
	existing := queueAgentAction(t, g)
	if err := g.Outbox.Reject(ctx, existing, "control_409"); err != nil {
		t.Fatal(err)
	}
	damaged := uuid.NewString()
	if _, err := g.Outbox.DB.Exec("INSERT INTO agent_outbox VALUES(?,?,?)", damaged, "{malformed", model.Epoch(time.Now().Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{}
	for _, status := range []int{400, 409, 422, 202} {
		action := queueAgentAction(t, g)
		ids[action.EventID] = status
	}
	var calls atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/heartbeat" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		var a insider.Action
		if json.NewDecoder(r.Body).Decode(&a) != nil || ids[a.EventID] == 0 {
			t.Error("invalid source sent")
			w.WriteHeader(500)
			return
		}
		calls.Add(1)
		w.WriteHeader(ids[a.EventID])
	}))
	defer hub.Close()
	g.Config.ControlURL = hub.URL
	for range 2 {
		if err := g.Synchronize(ctx); err != nil {
			t.Fatal(err)
		}
	}
	page, err := g.Outbox.ListDead(ctx, "", 10)
	if err != nil || calls.Load() != 4 || page.Held != 4 || page.Summary.Total != 1 {
		t.Fatal("full queue did not hold permanent failures", err, calls.Load(), page.Held)
	}
	if n, err := g.Outbox.Pending(ctx); err != nil || n != 4 {
		t.Fatal("healthy tail not drained", n, err)
	}
	g.Outbox.DeadLetterLimit = 10
	if err = g.Synchronize(ctx); err != nil {
		t.Fatal(err)
	}
	page, err = g.Outbox.ListDead(ctx, "", 10)
	if err != nil || calls.Load() != 4 || page.Held != 0 || page.Summary.Total != 5 || page.Summary.Control400 != 1 || page.Summary.Control409 != 2 || page.Summary.Control422 != 1 || page.Summary.Invalid != 1 {
		t.Fatal("held promotion failed", err, page.Summary)
	}
	var retained string
	if err = g.Outbox.DB.QueryRow("SELECT payload FROM agent_deadletter WHERE id=?", damaged).Scan(&retained); err != nil || retained != "{malformed" {
		t.Fatal("damaged bytes lost")
	}
	for _, item := range page.Items {
		if item.Candidate {
			t.Fatal("held item silently made eligible")
		}
	}
}
