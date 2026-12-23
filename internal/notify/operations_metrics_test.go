package notify

import (
	"context"
	"crypto/hmac"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestRateLimitedReceiverAcceptsOutOfOrderAndRetriesFrozenAggregation(t *testing.T) {
	ctx := context.Background()
	manager, db := fixture(t)
	type attempt struct{ id, body string }
	var history []attempt
	received := map[string]string{}
	var mu sync.Mutex
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		id := r.Header.Get("Idempotency-Key")
		key := []byte(strings.Repeat("s", 48))
		expected := "sha256=" + Signature(key, r.Header.Get("X-Sahara-Timestamp"), id, raw)
		if !hmac.Equal([]byte(expected), []byte(r.Header.Get("X-Sahara-Signature"))) {
			t.Error("invalid signature")
		}
		mu.Lock()
		defer mu.Unlock()
		history = append(history, attempt{id, string(raw)})
		if prior, existing := received[id]; existing {
			if prior != string(raw) {
				t.Error("retransmission changed its envelope")
			}
		} else {
			received[id] = string(raw)
			if strings.HasSuffix(id, ":older") {
				w.Header().Set("Retry-After", "90")
				w.WriteHeader(503)
				return
			}
		}
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	connector := approved(t, manager, receiver.URL)
	manager.Client = receiver.Client()
	manager.PerMinute = 1
	for _, id := range []string{"older", "newer"} {
		if err := db.EnqueueNotification(ctx, id, "alert.raised", nil); err != nil {
			t.Fatal(err)
		}
	}
	clock := time.Now().UTC().Truncate(time.Minute).Add(61 * time.Second)
	manager.now = func() time.Time { return clock }
	window := clock.Unix()/store.NotificationGroupWindowSeconds - 2
	if _, err := db.DB.Exec(`UPDATE notification_deliveries SET next_attempt=next_attempt-1 WHERE event_id='older';
 INSERT INTO notification_groups(connector_id,connector_version,group_key,window,delivery_id,event_count)
 SELECT connector_id,connector_version,'synthetic',?,id,3 FROM notification_deliveries WHERE event_id='older'`, window); err != nil {
		t.Fatal(err)
	}
	dispatch := func(m *Manager) {
		t.Helper()
		if err := m.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	dispatch(manager)
	metrics, err := manager.MetricLines(ctx)
	if err != nil || !strings.Contains(strings.Join(metrics, "\n"), "sahara_notification_rate_delayed 1") ||
		!strings.Contains(strings.Join(metrics, "\n"), "sahara_notification_failed_backlog 1") {
		t.Fatalf("failed to observe rate and failure: %v %v", metrics, err)
	}
	// A fresh manager immediately sees the durable quota. After it clears,
	// the newer event passes the older one, which is still in Retry-After.
	restart, err := New(db, "")
	if err != nil {
		t.Fatal(err)
	}
	defer restart.Close()
	restart.Client, restart.now, restart.PerMinute = receiver.Client(), manager.now, 1
	dispatch(restart)
	mu.Lock()
	calls := len(history)
	mu.Unlock()
	if calls != 1 {
		t.Fatal("the rate limit reset on manager restart")
	}
	clock = clock.Add(time.Minute)
	dispatch(restart)
	clock = clock.Add(time.Minute)
	dispatch(restart)
	mu.Lock()
	defer mu.Unlock()
	if len(history) != 3 || len(received) != 2 || history[0].id != connector+":older" ||
		history[1].id != connector+":newer" || history[2] != history[0] {
		t.Fatalf("deduplication or retry order: %+v", history)
	}
	var original struct {
		SchemaVersion int `json:"schema_version"`
		Aggregation   struct {
			Count int `json:"event_count"`
		} `json:"aggregation"`
	}
	if err := json.Unmarshal([]byte(history[0].body), &original); err != nil || original.SchemaVersion != 1 || original.Aggregation.Count != 3 {
		t.Fatalf("missing compatibility or aggregate total: %+v %v", original, err)
	}
	metrics, err = restart.MetricLines(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rendered := strings.Join(metrics, "\n") + "\n"
	for _, line := range []string{"sahara_notification_delivered_total 2", "sahara_notification_retries_scheduled_total 1",
		"sahara_notification_failed_backlog 0", "sahara_notification_rate_delayed 0", "sahara_notification_delivery_delay_seconds_count 2"} {
		if !strings.Contains(rendered, line+"\n") {
			t.Fatalf("missing %q in %s", line, rendered)
		}
	}
}
