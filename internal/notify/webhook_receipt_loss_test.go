package notify

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/store"
)

func TestWebhookLostResponseReconcilesAndCorrectsAcceptedReceipt(t *testing.T) {
	for _, retry := range []bool{true, false} {
		name := "cancel-before-confirmation"
		if retry {
			name = "retry-after-restart"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			const event = "local-approved-webhook-event"
			path := filepath.Join(t.TempDir(), "control.db")
			key := strings.Repeat("a", 48)
			open := func() (*Manager, *store.Store) {
				t.Helper()
				db, err := store.Open(ctx, path, key)
				if err != nil {
					t.Fatal(err)
				}
				manager, err := New(db, "")
				if err != nil {
					_ = db.Close()
					t.Fatal(err)
				}
				return manager, db
			}
			manager, db := open()
			defer func() { manager.Close(); _ = db.Close() }()
			type received struct {
				ID   string
				Body []byte
			}
			var mu sync.Mutex
			var attempts []received
			effects := map[string][]byte{}
			receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				id := r.Header.Get("Idempotency-Key")
				mac := hmac.New(sha256.New, []byte(strings.Repeat("s", 48)))
				_, _ = mac.Write([]byte(r.Header.Get("X-Sahara-Timestamp") + "." + id + "."))
				_, _ = mac.Write(body)
				if err != nil || id == "" || !hmac.Equal([]byte(r.Header.Get("X-Sahara-Signature")), []byte("sha256="+hex.EncodeToString(mac.Sum(nil)))) {
					t.Error("receiver rejected request signature")
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				mu.Lock()
				attempts = append(attempts, received{ID: id, Body: body})
				if prior, exists := effects[id]; exists {
					if !bytes.Equal(prior, body) {
						t.Error("replayed identity changed the committed effect")
					}
				} else {
					effects[id] = body
				}
				first := len(attempts) == 1
				mu.Unlock()
				if first {
					// The authorized local receiver has committed the effect;
					// terminate the actual TLS reply before sending a status.
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer receiver.Close()
			manager.Client = receiver.Client()
			connector := approved(t, manager, receiver.URL)
			id := connector + ":" + event
			if err := db.EnqueueNotification(ctx, event, "alert.raised", nil); err != nil {
				t.Fatal(err)
			}
			if err := manager.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err := manager.Deliveries(ctx)
			if err != nil || len(jobs) != 1 || jobs[0].ID != id || jobs[0].Status != "pending" || jobs[0].Attempts != 1 || jobs[0].ErrorClass != "transport" {
				t.Fatal("lost actual response was counted as delivered", jobs, err)
			}
			manager.Close()
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			manager, db = open()
			manager.Client = receiver.Client()
			after := time.Now().Add(time.Hour)
			manager.now = func() time.Time { return after }
			wantRequests, wantAttempts := 2, 1
			if retry {
				if err := manager.Dispatch(ctx); err != nil {
					t.Fatal(err)
				}
				jobs, err = manager.Deliveries(ctx)
				if err != nil || len(jobs) != 1 || jobs[0].Status != "delivered" || jobs[0].Attempts != 2 {
					t.Fatal("retry did not reconcile accepted effect", jobs, err)
				}
				wantRequests, wantAttempts = 3, 2
			}
			if err := manager.ChangeDelivery(ctx, id, "cancel", false); err != nil {
				t.Fatal(err)
			}
			if err := manager.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			var status string
			var originalAttempts, correctionAttempts, corrections int
			if err := db.DB.QueryRow(`SELECT status,attempts,
 (SELECT count(*) FROM notification_deliveries WHERE retraction_of=? AND status='delivered'),
 (SELECT attempts FROM notification_deliveries WHERE retraction_of=?)
 FROM notification_deliveries WHERE id=?`, id, id, id).Scan(&status, &originalAttempts, &corrections, &correctionAttempts); err != nil || status != "retracted" || originalAttempts != wantAttempts || corrections != 1 || correctionAttempts != 1 {
				t.Fatal("durable original/correction reconciliation failed", status, originalAttempts, corrections, correctionAttempts, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(attempts) != wantRequests || len(effects) != 2 || attempts[0].ID != id || retry && (attempts[1].ID != id || !bytes.Equal(attempts[0].Body, attempts[1].Body)) {
				t.Fatal("receiver counted duplicate business effects", len(attempts), len(effects))
			}
			var correction struct {
				Type string `json:"type"`
				Data struct {
					EventID    string `json:"original_event_id"`
					DeliveryID string `json:"original_delivery_id"`
				} `json:"data"`
			}
			last := attempts[len(attempts)-1]
			if last.ID == id || json.Unmarshal(last.Body, &correction) != nil || correction.Type != "event.retracted" || correction.Data.EventID != event || correction.Data.DeliveryID != id {
				t.Fatal("correction did not identify the original receiver effect")
			}
			if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
				t.Fatal("audit chain invalid", err)
			}
			t.Logf("actual committed receiver effect, dropped TLS response, persisted restart: requests=%d unique_effects=%d original_attempts=%d correction_attempts=%d", len(attempts), len(effects), originalAttempts, correctionAttempts)
		})
	}
}
