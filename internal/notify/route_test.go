package notify

import (
	"encoding/json"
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

func TestNotificationLegacyAndPolicyEgress(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "managed"
		if legacy {
			name = "legacy"
		}
		t.Run(name, func(t *testing.T) {
			m, db := fixture(t)
			ctx := t.Context()
			var calls atomic.Int32
			recv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				raw, _ := io.ReadAll(r.Body)
				var packet struct {
					Type        string `json:"type"`
					Version     int    `json:"schema_version"`
					Attachments []struct {
						Type    string          `json:"contentType"`
						URL     json.RawMessage `json:"contentUrl"`
						Content struct {
							Type    string                        `json:"type"`
							Version string                        `json:"version"`
							Body    []struct{ Type, Text string } `json:"body"`
						} `json:"content"`
					} `json:"attachments"`
				}
				if json.Unmarshal(raw, &packet) != nil || r.Header.Get("X-Sahara-Signature") != "sha256="+Signature([]byte(strings.Repeat("s", 48)), r.Header.Get("X-Sahara-Timestamp"), r.Header.Get("Idempotency-Key"), raw) {
					t.Error("invalid body/signature")
				}
				if legacy {
					if packet.Type != "alert.raised" || packet.Version != 1 {
						t.Error("legacy contract changed")
					}
				} else {
					if packet.Type != "message" || len(packet.Attachments) != 1 || strings.Contains(string(raw), "synthetic-id") {
						t.Error("unexpected card envelope")
						return
					}
					a := packet.Attachments[0]
					if a.Type != "application/vnd.microsoft.card.adaptive" || string(a.URL) != "null" || a.Content.Type != "AdaptiveCard" || a.Content.Version != "1.2" || len(a.Content.Body) != 1 || a.Content.Body[0].Type != "TextBlock" || !strings.Contains(a.Content.Body[0].Text, "Sahara") {
						t.Error("invalid card")
					}
				}
				w.WriteHeader(202)
			}))
			defer recv.Close()
			url := recv.URL + "/synthetic-path"
			id := uuid.NewString()
			if legacy {
				vault, err := fernet.ParseKey(m.wrapping)
				if err != nil {
					t.Fatal(err)
				}
				sealed, err := vault.Encrypt([]byte(strings.Repeat("s", 48)))
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.DB.Exec(`INSERT INTO connectors(id,label,url,secret,status,version,created,updated)
				VALUES (?,'synthetic',?,?,'pending_approval',1,1,1)`, id, url, sealed); err != nil {
					t.Fatal(err)
				}
			} else {
				p := examplePolicy()
				p.Template, p.WindowSeconds = "teams_card", 0
				if _, err := m.Save(ctx, id, Input{Label: "synthetic", URL: url, Secret: strings.Repeat("s", 48), Policy: &p}); err != nil {
					t.Fatal(err)
				}
			}
			items, err := m.List(ctx)
			if err != nil || len(items) != 1 || items[0].LegacyStorage != legacy || items[0].URL != recv.URL {
				t.Fatal("unsafe listing", items, err)
			}
			if err := m.Transition(ctx, id, "approve", 1); err != nil {
				t.Fatal(err)
			}
			if err := db.EnqueueNotification(ctx, "synthetic-id", "alert.raised", map[string]any{"severity": "high"}); err != nil {
				t.Fatal(err)
			}
			if err := m.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err := m.Deliveries(ctx)
			if err != nil || len(jobs) != 1 || jobs[0].ErrorClass != "transport" || calls.Load() != 0 {
				t.Fatal("production transport did not deny loopback", jobs, err)
			}
			// Only now install the TLS fixture's test transport.
			m.Client = recv.Client()
			m.now = func() time.Time { return time.Now().Add(time.Minute) }
			if err := m.Dispatch(ctx); err != nil || calls.Load() != 1 {
				t.Fatal("test dispatch", err, calls.Load())
			}
		})
	}
}

func TestNotificationDescriptorMismatchFailsClosed(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	p := examplePolicy()
	p.WindowSeconds = 0
	id := uuid.NewString()
	input := Input{Label: "sample", URL: "https://127.0.0.1/local", Secret: strings.Repeat("s", 48), Policy: &p}
	if _, err := m.Save(ctx, id, input); err != nil {
		t.Fatal(err)
	}
	var original string
	if err := db.DB.QueryRow("SELECT url FROM connectors WHERE id=?", id).Scan(&original); err != nil {
		t.Fatal(err)
	}
	change := func(raw string) {
		if _, err := db.DB.Exec("UPDATE connectors SET url=? WHERE id=?", raw, id); err != nil {
			t.Fatal(err)
		}
	}
	modified := strings.Replace(original, `"minimum_severity":"high"`, `"minimum_severity":"medium"`, 1)
	change(modified)
	if err := m.Transition(ctx, id, "approve", 1); err != store.ErrStateConflict {
		t.Fatal("approved unbound descriptor")
	}
	change(original)
	if err := m.Transition(ctx, id, "approve", 1); err != nil {
		t.Fatal(err)
	}
	change("unknown:unavailable")
	if err := db.EnqueueNotification(ctx, "first", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	items, err := m.List(ctx)
	if err != nil || len(items) != 1 || !items[0].Unavailable || items[0].Outcomes["invalid_route"] != 1 {
		t.Fatal("invalid route", items, err)
	}
	change(modified)
	if err := db.EnqueueNotification(ctx, "second", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].ErrorClass != "key_unavailable" {
		t.Fatal("invalid route attempted delivery", jobs, err)
	}
	var count int
	if err := db.DB.QueryRow("SELECT count(*) FROM notification_events").Scan(&count); err != nil || count != 2 {
		t.Fatal("facts lost", err)
	}
}
