package control

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/delivery"
	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/operator"
)

// No notification worker is started. These isolated rows exercise only the
// same read and authorization surfaces used by the embedded console.
func queueReviewFixture(t *testing.T) *controlFixture {
	t.Helper()
	f := newControlFixture(t)
	_, err := f.server.Store.DB.Exec(`
 INSERT INTO connectors(id,label,url,secret,status,version,created,updated)
 VALUES('01234567-1111-4111-8111-22222222abcd','local-only','https://example.invalid/hidden-route','hidden-secret','active',2,1,1);
 WITH RECURSIVE seed(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seed WHERE n<54)
 INSERT INTO notification_events(id,kind,payload,created)
 SELECT printf('deadbeef-3100-4000-9066-%012d',n),'test','{"note":"hidden-payload"}',1 FROM seed;
 WITH data AS (SELECT id, CAST(substr(id,-3) AS INTEGER) n FROM notification_events)
 INSERT INTO notification_deliveries(id,connector_id,event_id,status,attempts,next_attempt,created,updated,connector_version,error_class,retraction_of)
 SELECT printf('delivery-%03d',n),'01234567-1111-4111-8111-22222222abcd',id,
 CASE n WHEN 53 THEN 'replay_approval' WHEN 54 THEN 'retraction_failed' ELSE 'dead_letter' END,
 2,0,1,1700000000-n,2,
 CASE n WHEN 1 THEN 'wecom_receipt_unknown' WHEN 2 THEN 'smtp_receipt_unknown' WHEN 3 THEN 'handoff_unconfirmed'
 WHEN 4 THEN 'hidden-free-text' WHEN 53 THEN 'http_429' ELSE 'transport' END,
 CASE n WHEN 1 THEN 'delivery-054' ELSE '' END FROM data;`)
	if err != nil {
		t.Fatal("cannot seed synthetic notification records", err)
	}
	for _, h := range []heartbeatInput{
		{SensorID: "edge-01-agent", AgentDead: &delivery.AgentDeadSummary{
			Limit: 10, Total: 10, Invalid: 2, Control409: 1, Control422: 7, UnderHour: 3, Older: 6, UnknownAge: 1,
		}},
		{SensorID: "edge-01-ssh", Pending: 13, Queue: &model.QueueUsage{
			Capacity: 10, Ordinary: model.QueueLane{Depth: 3, Oldest: time.Now().Add(-time.Hour).Unix()},
			Lifecycle: model.QueueLane{Depth: 10, Oldest: time.Now().Add(-2 * time.Hour).Unix()}, ReplayFailure: 5,
		}},
	} {
		if res := f.request(t, "POST", "/internal/v1/heartbeat", f.node, h); res.Code != 200 {
			t.Fatal("synthetic queue heartbeat rejected", res.Code)
		}
	}
	return f
}

func checkQueueReviewUnchanged(t *testing.T, f *controlFixture) {
	t.Helper()
	var dead, pending, correction, other int
	err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FILTER(WHERE status='dead_letter'),
 COUNT(*) FILTER(WHERE status='replay_approval'),COUNT(*) FILTER(WHERE status='retraction_failed'),
 COUNT(*) FILTER(WHERE attempts<>2) FROM notification_deliveries`).Scan(&dead, &pending, &correction, &other)
	if err != nil || dead != 52 || pending != 1 || correction != 1 || other != 0 {
		t.Fatal("queue review changed notification state", err)
	}
	var actions int
	if err := f.server.Store.DB.QueryRow(`SELECT COUNT(*) FROM audit WHERE action IN ('notification_replay','notification_reject','notification_cancel','notification_attempt')`).Scan(&actions); err != nil || actions != 0 {
		t.Fatal("unexpected delivery action")
	}
}

func TestQueueReviewAccess(t *testing.T) {
	f := queueReviewFixture(t)
	const health = "/api/v1/health"
	const page = "/api/v1/deliveries?status=dead_letter&limit=50"
	const approvals = "/api/v1/approvals"
	for _, role := range []string{"admin", operator.Auditor, operator.Approver, operator.Evidence} {
		t.Run(role, func(t *testing.T) {
			token := f.admin
			if role != "admin" {
				token = loginTestOperator(t, f, provisionTestOperator(t, f, role))
			}
			for route, allowed := range map[string]bool{
				health: role == "admin" || role == operator.Auditor,
				page:   role == "admin", approvals: role == operator.Approver,
			} {
				r := f.request(t, "GET", route, token, nil)
				if !allowed {
					denied := r.Code == 403
					if role == "admin" && route == approvals {
						denied = r.Code == 401 || r.Code == 503
					}
					if !denied || strings.Contains(r.Body.String(), "delivery-") {
						t.Fatal("queue disclosure outside role", role, route)
					}
					continue
				}
				var data struct {
					Items      []any           `json:"items"`
					Deliveries []any           `json:"deliveries"`
					Next       string          `json:"next_cursor"`
					Readings   *healthReadings `json:"readings"`
				}
				if r.Code != 200 || r.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(r.Body.Bytes(), &data) != nil ||
					strings.Contains(r.Body.String(), "hidden-payload") || strings.Contains(r.Body.String(), "hidden-secret") {
					t.Fatal("unexpected queue response", role, route, r.Code)
				}
				switch route {
				case health:
					if data.Readings == nil || data.Readings.DeadLetters != 52 || data.Readings.RetractionFailed != 1 ||
						data.Readings.Queues.Pending != 13 || data.Readings.Queues.Unknown != 1 ||
						strings.Contains(r.Body.String(), "delivery-") {
						t.Fatal("incomplete queue diagnostic or sensitive details")
					}
					node := data.Readings.Nodes["edge-01"]
					if node.AgentDead == nil || node.AgentDead.Summary == nil || node.AgentDead.Summary.Total != 10 {
						t.Fatal("missing independent Agent summary")
					}
				case page:
					if len(data.Items) != 50 || data.Next == "" {
						t.Fatal("missing delivery page")
					}
				case approvals:
					if len(data.Deliveries) != 1 || strings.Contains(r.Body.String(), "delivery-001") {
						t.Fatal("wrong approval scope")
					}
				}
			}
		})
	}
	checkQueueReviewUnchanged(t, f)
}

func TestQueueReviewBrowser(t *testing.T) {
	python := os.Getenv("SAHARA_UI_PYTHON")
	if python == "" {
		t.Skip("set SAHARA_UI_PYTHON for queue review browser checks")
	}
	f := queueReviewFixture(t)
	hub := httptest.NewServer(f.server.Handler)
	defer hub.Close()
	lines := []string{hub.URL, f.admin, testOperatorPass, provisionTestOperator(t, f, operator.Auditor), provisionTestOperator(t, f, operator.Approver)}
	script, err := os.ReadFile("testdata/queue_review.py")
	if err != nil {
		t.Fatal("queue browser fixture unavailable")
	}
	runOpsConsole(t, python, string(script), lines)
	checkQueueReviewUnchanged(t, f)
}
