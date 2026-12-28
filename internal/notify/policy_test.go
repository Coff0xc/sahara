package notify

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

func examplePolicy() store.NotificationPolicy {
	return store.NotificationPolicy{Template: "webhook", Kinds: []string{"alert.raised", "agent.assessment", "decoy.hit"}, MinimumSeverity: "high", MinimumAgentRisk: 70, WindowSeconds: 300}
}

func TestNotificationPreviewPolicy(t *testing.T) {
	now := time.Unix(6000, 0)
	p := examplePolicy()
	out, err := PreviewPolicy(p, now)
	if err != nil || !out.Synthetic || len(out.Samples) != 6 || out.Samples[0].Outcome != "below_threshold" || out.Samples[3].Queued != 1 || !strings.Contains(string(out.Samples[3].Body), `"window_end":6300`) {
		t.Fatalf("preview %+v %v", out, err)
	}
	p.MuteFrom, p.MuteUntil = 6000, 6100
	out, err = PreviewPolicy(p, now)
	if err != nil || out.Samples[1].Outcome != "muted" || out.Samples[1].Body != nil {
		t.Fatal("muted preview", out, err)
	}
	if p.Filter("alert.raised", map[string]any{"severity": "high"}, time.Unix(6100, 0)) != "" {
		t.Fatal("mute did not end")
	}
	for _, invalidate := range []func(*store.NotificationPolicy){
		func(p *store.NotificationPolicy) { p.Template = "unknown" },
		func(p *store.NotificationPolicy) { p.WindowSeconds = 1 },
		func(p *store.NotificationPolicy) { p.MinimumSeverity = "invalid" },
		func(p *store.NotificationPolicy) { p.MinimumAgentRisk = 34 },
		func(p *store.NotificationPolicy) { p.MinimumAgentRisk = 101 },
		func(p *store.NotificationPolicy) { p.Kinds = nil },
		func(p *store.NotificationPolicy) { p.Kinds = []string{"decoy.hit", "decoy.hit"} },
		func(p *store.NotificationPolicy) { p.Kinds = []string{"unknown"} },
		func(p *store.NotificationPolicy) { p.MuteFrom, p.MuteUntil = 1, 6000 },
		func(p *store.NotificationPolicy) { p.MuteFrom, p.MuteUntil = 1, 7*86400+2 },
		func(p *store.NotificationPolicy) { p.MuteFrom, p.MuteUntil = 6000+31*86400, 6001+31*86400 },
	} {
		invalid := examplePolicy()
		invalidate(&invalid)
		if _, err := PreviewPolicy(invalid, now); err == nil {
			t.Fatal("accepted", invalid)
		}
	}
}

func TestNotificationPolicyPersistsFoldsAndAudits(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	const secret = "synthetic-signature-key-only-123456789"
	const path = "/sample/synthetic-path"
	var bodies []string
	recv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != path || r.Header.Get("X-Sahara-Signature") != "sha256="+Signature([]byte(secret), r.Header.Get("X-Sahara-Timestamp"), r.Header.Get("Idempotency-Key"), body) {
			t.Error("bad destination or signature")
		}
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer recv.Close()
	id := uuid.NewString()
	policy := examplePolicy()
	policy.Kinds = []string{"alert.raised", "agent.assessment"}
	input := Input{Label: "synthetic", URL: recv.URL + path, Secret: secret, Policy: &policy}
	item, err := m.Save(ctx, id, input)
	if err != nil || item.URL != recv.URL || item.Fingerprint != fmt.Sprintf("%x", sha256.Sum256([]byte(input.URL))) {
		t.Fatal(item, err)
	}
	var sealed, descriptor string
	if err := db.DB.QueryRow("SELECT url,secret FROM connectors WHERE id=?", id).Scan(&descriptor, &sealed); err != nil || strings.Contains(descriptor+sealed, path) || strings.Contains(descriptor+sealed, secret) {
		t.Fatal("plaintext connector")
	}
	vault, _ := fernet.ParseKey(m.wrapping)
	if _, err := vault.Decrypt(sealed); err == nil {
		t.Fatal("legacy dispatcher could use destination")
	}
	if err := m.Transition(ctx, id, "approve", 1); err != nil {
		t.Fatal(err)
	}
	agent := map[string]any{"node_id": "synthetic-node", "decision": "fixture", "risk": 78, "agent_ref": "not-in-message", "reasons": []string{"not-in-message"}}
	enqueue := func(id, kind string, data map[string]any) {
		t.Helper()
		if err := db.EnqueueNotification(ctx, id, kind, data); err != nil {
			t.Fatal(err)
		}
	}
	enqueue("below", "alert.raised", map[string]any{"severity": "medium"})
	enqueue("filtered", "decoy.hit", nil)
	enqueue("test-1", "agent.assessment", agent)
	enqueue("test-1", "agent.assessment", agent)
	enqueue("test-2", "agent.assessment", agent)
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].EventCount != 2 {
		t.Fatalf("grouping %+v %v", jobs, err)
	}
	m.Client = recv.Client()
	now := time.Unix(int64(jobs[0].NextAttempt), 0)
	m.now = func() time.Time { return now }
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	restart, err := New(db, "")
	if err != nil {
		t.Fatal(err)
	}
	defer restart.Close()
	restart.Client = recv.Client()
	now = now.Add(time.Minute)
	restart.now = func() time.Time { return now }
	if err := restart.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] || strings.Contains(bodies[1], "not-in-message") || strings.Contains(bodies[1], "synthetic-node") {
		t.Fatalf("body %v", bodies)
	}
	var body struct {
		Schema      int `json:"schema_version"`
		Aggregation struct {
			Count int   `json:"event_count"`
			Start int64 `json:"window_start"`
			End   int64 `json:"window_end"`
		} `json:"aggregation"`
	}
	if err := json.Unmarshal([]byte(bodies[1]), &body); err != nil || body.Schema != 2 || body.Aggregation.Count != 2 || body.Aggregation.End-body.Aggregation.Start != 300 {
		t.Fatal("incorrect aggregate", body, err)
	}
	var events, groups int
	var audit string
	if err := db.DB.QueryRow(`SELECT (SELECT count(*) FROM notification_events),(SELECT count(*) FROM audit WHERE action='notification_group_frozen'),group_concat(detail) FROM audit`).Scan(&events, &groups, &audit); err != nil || events != 4 || groups != 1 || strings.Contains(audit, path) || strings.Contains(audit, secret) {
		t.Fatal("facts or audit", events, groups, err)
	}
	rows, err := restart.List(ctx)
	if err != nil || len(rows) != 1 || rows[0].Outcomes["aggregated"] != 1 || rows[0].Outcomes["below_threshold"] != 1 || rows[0].Outcomes["filtered_kind"] != 1 || rows[0].URL != recv.URL {
		t.Fatal("outcomes", rows, err)
	}
	if err := restart.ChangeDelivery(ctx, jobs[0].ID, "cancel", false); err != nil {
		t.Fatal(err)
	}
	if err := restart.Dispatch(ctx); err != nil || len(bodies) != 3 || !strings.Contains(bodies[2], `"original_event_id":"test-1"`) {
		t.Fatal("retraction", err, bodies)
	}
	if ok, err := db.VerifyAudit(ctx); !ok || err != nil {
		t.Fatal("audit chain", err)
	}
}

// RoundTrip always rewrites the synthetic destination to a TLS loopback
// fixture before the test client can put anything on the wire.
type localNotificationFixture struct{ server *httptest.Server }

func (s localNotificationFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	local := r.Clone(r.Context())
	local.URL.Host = s.server.Listener.Addr().String()
	local.Host = local.URL.Host
	return s.server.Client().Transport.RoundTrip(local)
}

func TestNotificationSlackMinimalReceiptAndCorrection(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	p := examplePolicy()
	p.Template, p.WindowSeconds = "slack", 0
	id := uuid.NewString()
	input := Input{Label: "sample", URL: "https://hooks.slack.com/services/synthetic/sample/not-a-real-secret", Policy: &p}
	for _, bad := range []string{"https://example.invalid/services/a/b/c", "https://hooks.slack.com/services/a/b", "https://hooks.slack.com:8443/services/a/b/c", input.URL + "?key=sample", input.URL + "#fake"} {
		invalid := input
		invalid.URL = bad
		if Validate(invalid) == nil {
			t.Fatal("bad slack URL")
		}
	}
	var posts []string
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var msg map[string]string
		if err := json.Unmarshal(raw, &msg); err != nil || len(msg) != 1 || msg["text"] == "" || bytes.Contains(raw, []byte("private")) || r.Header.Get("Idempotency-Key") != "" || r.Header.Get("X-Sahara-Event-ID") != "" {
			t.Error("unexpected template")
		}
		posts = append(posts, msg["text"])
		if len(posts) == 1 {
			fmt.Fprint(w, "not accepted private")
			return
		}
		fmt.Fprint(w, "ok\n")
	}))
	defer receiver.Close()
	m.Client = &http.Client{Transport: localNotificationFixture{receiver}, Timeout: time.Second}
	item, err := m.Save(ctx, id, input)
	if err != nil || strings.Contains(item.URL, "services") {
		t.Fatal("save", err)
	}
	if err := m.Transition(ctx, id, "approve", 1); err != nil {
		t.Fatal(err)
	}
	if err := db.EnqueueNotification(ctx, "private-example-id", "alert.raised", map[string]any{"severity": "high", "sensor_id": "private", "arbitrary": "private"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "dead_letter" || jobs[0].ErrorClass != "unexpected_receipt" {
		t.Fatal(jobs, err)
	}
	for _, approve := range []bool{false, true} {
		if err := m.ChangeDelivery(ctx, jobs[0].ID, "replay", approve); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.ChangeDelivery(ctx, jobs[0].ID, "cancel", false); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil || len(posts) != 3 || posts[0] != posts[1] || !strings.Contains(posts[2], "撤回") || !strings.Contains(posts[2], reference("private-example-id")) {
		t.Fatal("correction", posts, err)
	}
}

func TestNotificationSlackInterruptedReceiptNeedsReview(t *testing.T) {
	ctx := t.Context()
	m, db := fixture(t)
	p := examplePolicy()
	p.Template, p.WindowSeconds = "slack", 0
	id := uuid.NewString()
	var calls atomic.Int32
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 2 {
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Length", "32")
		_, _ = io.WriteString(w, "ok")
	}))
	defer receiver.Close()
	m.Client = &http.Client{Transport: localNotificationFixture{receiver}, Timeout: 3 * time.Second}
	input := Input{Label: "local", URL: "https://hooks.slack.com/services/synthetic/sample/loopback", Policy: &p}
	if _, err := m.Save(ctx, id, input); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(ctx, id, "approve", 1); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"truncated", "lost", "interrupted"} {
		if err := db.EnqueueNotification(ctx, event, "alert.raised", map[string]any{"severity": "high"}); err != nil {
			t.Fatal(err)
		}
		if event == "interrupted" {
			if _, err := db.DB.Exec("UPDATE notification_deliveries SET status='sending',attempts=1,lease_until=0 WHERE event_id='interrupted'"); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	m.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := m.Deliveries(ctx, "dead_letter")
	if err != nil || calls.Load() != 2 || len(jobs) != 3 {
		t.Fatal("ambiguous receipt was retried", jobs, err)
	}
	for _, j := range jobs {
		if j.ErrorClass != "unexpected_receipt" || j.Attempts != 1 {
			t.Fatal("incomplete receipt classification", j)
		}
	}
	var n int
	if err := db.DB.QueryRow("SELECT count(*) FROM audit WHERE action='notification_slack_interrupted'").Scan(&n); err != nil || n != 1 {
		t.Fatal("missing audit", n, err)
	}
}

func TestNotificationSlackRefusalSurvivesTruncatedBody(t *testing.T) {
	for _, tc := range []struct {
		code   int
		status string
	}{{403, "dead_letter"}, {429, "pending"}, {503, "pending"}} {
		t.Run(fmt.Sprint(tc.code), func(t *testing.T) {
			ctx := t.Context()
			m, db := fixture(t)
			p := examplePolicy()
			p.Template, p.WindowSeconds = "slack", 0
			id := uuid.NewString()
			receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Length", "32")
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(tc.code)
				_, _ = io.WriteString(w, "short")
			}))
			defer receiver.Close()
			m.Client = &http.Client{Transport: localNotificationFixture{receiver}, Timeout: 3 * time.Second}
			input := Input{Label: "local", URL: "https://hooks.slack.com/services/synthetic/sample/loopback", Policy: &p}
			if _, err := m.Save(ctx, id, input); err != nil {
				t.Fatal(err)
			}
			if err := m.Transition(ctx, id, "approve", 1); err != nil {
				t.Fatal(err)
			}
			if err := db.EnqueueNotification(ctx, "refused", "alert.raised", map[string]any{"severity": "high"}); err != nil {
				t.Fatal(err)
			}
			if err := m.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err := m.Deliveries(ctx)
			if err != nil || len(jobs) != 1 || jobs[0].Status != tc.status || jobs[0].ErrorClass != fmt.Sprintf("http_%d", tc.code) {
				t.Fatal("discarded explicit HTTP status", jobs, err)
			}
		})
	}
}
