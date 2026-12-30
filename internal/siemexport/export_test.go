package siemexport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/google/uuid"
)

func syntheticPage() siem.Page {
	event := siem.FromRecord(siem.Record{ID: uuid.NewString(), Sequence: 1, Created: 1760000000.5, Protocol: "http", Action: "root"}, nil, nil)
	return siem.Page{SchemaVersion: 1, StreamID: uuid.NewString(), NextCursor: 1, HighWatermark: 1, Events: []siem.Event{event}}
}

func syntheticConfig(t *testing.T, rawURL string) Config {
	t.Helper()
	dir := t.TempDir()
	auth := filepath.Join(dir, "auth")
	if err := privatefile.Mkdir(auth); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(auth, "collector.token")
	if err := privatefile.WriteExclusive(token, []byte("sa1.collector."+rand.Text()+rand.Text()+"\n")); err != nil {
		t.Fatal(err)
	}
	return Config{TokenFile: token, URL: rawURL, Directory: filepath.Join(dir, "local"), Rate: 120, Limit: 3,
		MaxPages: 1, MaxBytes: 1 << 20, Format: "ecs", Interval: time.Second}
}

func TestOfflineFormatsAndAllowlist(t *testing.T) {
	p := syntheticPage()
	raw, _ := json.Marshal(p)
	raw = bytes.Replace(raw, []byte(`"network":{`), []byte(`"network":{"unknown":"untrusted-extra",`), 1)
	center := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/events/siem" || r.Method != "GET" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer sa1.collector.") {
			t.Error("unexpected center request")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(raw)
	}))
	defer center.Close()
	for _, format := range []string{"ecs", "elastic", "splunk"} {
		t.Run(format, func(t *testing.T) {
			c := syntheticConfig(t, center.URL)
			c.Format = format
			rep, err := Pull(t.Context(), c)
			if err != nil || rep.Events != 1 || rep.Pending || rep.Segments != 1 {
				t.Fatal(rep, err)
			}
			data, err := os.ReadFile(filepath.Join(c.Directory, segmentName(1)))
			if err != nil || bytes.Contains(data, []byte("untrusted-extra")) || !bytes.HasSuffix(data, []byte("\n")) {
				t.Fatal(err)
			}
			parts := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
			id := p.Events[0].Event.ID
			var event siem.Event
			switch format {
			case "elastic":
				var meta struct{ Index map[string]string }
				if len(parts) != 2 || json.Unmarshal(parts[0], &meta) != nil ||
					meta.Index["_id"] != id || meta.Index["_index"] != "sahara-events" || json.Unmarshal(parts[1], &event) != nil {
					t.Fatal("bulk frame")
				}
			case "splunk":
				var frame struct {
					Time               float64
					Source, Sourcetype string
					Event              siem.Event
				}
				if len(parts) != 1 || json.Unmarshal(parts[0], &frame) != nil || frame.Time != 1760000000.5 ||
					frame.Source != "sahara" || frame.Sourcetype != "sahara:ecs" {
					t.Fatal("HEC frame")
				}
				event = frame.Event
			default:
				if len(parts) != 1 || json.Unmarshal(parts[0], &event) != nil {
					t.Fatal("ECS frame")
				}
			}
			if !siem.ValidExternal(event) || event.Event.ID != id {
				t.Fatal("event mismatch")
			}
		})
	}
}

func TestRecoverPendingBeforeAndAfterLink(t *testing.T) {
	p := syntheticPage()
	for _, state := range []string{"before", "after", "conflict"} {
		t.Run(state, func(t *testing.T) {
			ctx := t.Context()
			dir := filepath.Join(t.TempDir(), "ledger")
			source := digest([]byte("center"))
			l, err := openLedger(ctx, dir, source, "ecs", false)
			if err != nil {
				t.Fatal(err)
			}
			if err := l.stage(ctx, 0, 0, p, "ecs", 1<<20); err != nil {
				t.Fatal(err)
			}
			var data []byte
			if err := l.db.QueryRow("SELECT pending FROM pages WHERE id=1").Scan(&data); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(dir, segmentName(1))
			if state != "before" {
				if state == "conflict" {
					data = []byte("existing private output")
				}
				if err := privatefile.WriteExclusive(target, data); err != nil {
					t.Fatal(err)
				}
			}
			if err := l.db.Close(); err != nil {
				t.Fatal(err)
			}
			status, err := Status(ctx, dir)
			if err != nil || !status.Pending || status.Cursor != 0 || status.Events != 0 {
				t.Fatal(status, err)
			}
			reopened, err := openLedger(ctx, dir, source, "ecs", false)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.db.Close()
			err = reopened.publish(ctx)
			observed, readErr := os.ReadFile(target)
			if readErr != nil || !bytes.Equal(data, observed) {
				t.Fatal("overwrote unexpected destination")
			}
			if state == "conflict" {
				if !errors.Is(err, errLocal) {
					t.Fatal("accepted different content", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := reopened.publish(ctx); err != nil {
				t.Fatal(err)
			}
			if err := reopened.stage(ctx, 0, 0, p, "ecs", 1<<20); !errors.Is(err, errLocal) {
				t.Fatal("stale writer advanced cursor")
			}
			status, err = Status(ctx, dir)
			if err != nil || status.Pending || status.Cursor != 1 || status.Events != 1 || status.Segments != 1 {
				t.Fatal(status, err)
			}
		})
	}
}

func TestExportStatusReconcilesIdentityIndex(t *testing.T) {
	for _, format := range []string{"ecs", "elastic", "splunk"} {
		t.Run(format, func(t *testing.T) {
			ctx := t.Context()
			dir := filepath.Join(t.TempDir(), "ledger")
			l, err := openLedger(ctx, dir, digest([]byte("center")), format, false)
			if err != nil {
				t.Fatal(err)
			}
			defer l.db.Close()
			first := syntheticPage()
			second := syntheticPage()
			second.StreamID = first.StreamID
			second.Events[0].Event.Sequence = 2
			second.NextCursor, second.HighWatermark = 2, 2
			if err := l.stage(ctx, 0, 0, first, format, 1<<20); err != nil {
				t.Fatal(err)
			}
			if err := l.publish(ctx); err != nil {
				t.Fatal(err)
			}
			if err := l.stage(ctx, 1, 1, second, format, 1<<20); err != nil {
				t.Fatal(err)
			}
			status, err := Status(ctx, dir)
			if err != nil || !status.Pending || status.Events != 1 {
				t.Fatalf("valid staged publication: %+v %v", status, err)
			}
			id, replacement := second.Events[0].Event.ID, uuid.NewString()
			if _, err := l.db.ExecContext(ctx, "UPDATE seen SET event_id=? WHERE event_id=?", replacement, id); err != nil {
				t.Fatal(err)
			}
			if _, err := Status(ctx, dir); !errors.Is(err, errLocal) {
				t.Fatalf("pending identity substitution was reported valid: %v", err)
			}
			if _, err := l.db.ExecContext(ctx, "UPDATE seen SET event_id=? WHERE event_id=?", id, replacement); err != nil {
				t.Fatal(err)
			}
			if err := l.publish(ctx); err != nil {
				t.Fatal(err)
			}
			id = first.Events[0].Event.ID
			if _, err := l.db.ExecContext(ctx, "UPDATE seen SET event_id=? WHERE event_id=?", replacement, id); err != nil {
				t.Fatal(err)
			}
			if _, err := Status(ctx, dir); !errors.Is(err, errLocal) {
				t.Fatalf("published identity substitution was reported valid: %v", err)
			}
			if _, err := l.db.ExecContext(ctx, "UPDATE seen SET event_id=? WHERE event_id=?", id, replacement); err != nil {
				t.Fatal(err)
			}
			status, err = Status(ctx, dir)
			if err != nil || status.Pending || status.Events != 2 || status.Pages != 2 {
				t.Fatalf("restored export did not reconcile: %+v %v", status, err)
			}
			// Each page alone names an indexed ID and the overall count still
			// matches. Only reconciling the identity multiset detects a repeat
			// across pages and a different, now unrepresented indexed ID.
			path := filepath.Join(dir, segmentName(2))
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			duplicate := second.Events[0]
			duplicate.Event.ID = first.Events[0].Event.ID
			var payload bytes.Buffer
			if err := encode(json.NewEncoder(&payload), format, duplicate); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, payload.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := l.db.ExecContext(ctx, "UPDATE pages SET size=?,digest=? WHERE id=2", payload.Len(), digest(payload.Bytes())); err != nil {
				t.Fatal(err)
			}
			if _, err := Status(ctx, dir); !errors.Is(err, errLocal) {
				t.Fatalf("cross-page repeated identity was reported valid: %v", err)
			}
			if err := os.WriteFile(path, original, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := l.db.ExecContext(ctx, "UPDATE pages SET size=?,digest=? WHERE id=2", len(original), digest(original)); err != nil {
				t.Fatal(err)
			}
			if status, err := Status(ctx, dir); err != nil || status.Events != 2 {
				t.Fatalf("restored segments did not reconcile: %+v %v", status, err)
			}
		})
	}
}

func TestReadOnlyTransport(t *testing.T) {
	for _, raw := range []string{"http://localhost", "http://192.0.2.1", "https://u:p@example.test", "https://example.test/path", "https://example.test?key=private", "https://example.test#fragment", "https://example.test:0", "https://example.test:99999", "http://127.0.0.1:90/%2F"} {
		if _, err := origin(raw); !errors.Is(err, errURL) {
			t.Fatal("accepted unsafe origin", raw)
		}
	}
	for _, raw := range []string{"http://[::1]:9000", "http://127.0.0.1", "https://example.test:443/"} {
		if _, err := origin(raw); err != nil {
			t.Fatal(err)
		}
	}
	var reached atomic.Int32
	endpoint := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1) })
	dest := httptest.NewServer(endpoint)
	defer dest.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, dest.URL, http.StatusFound)
	}))
	defer redir.Close()
	tlsServer := httptest.NewTLSServer(endpoint)
	defer tlsServer.Close()
	for _, base := range []string{redir.URL, tlsServer.URL} {
		cfg := syntheticConfig(t, base)
		if r, err := Pull(t.Context(), cfg); err == nil || r.Events != 0 || r.Requests != 1 {
			t.Fatal("untrusted center accepted", r, err)
		}
	}
	cfg := syntheticConfig(t, dest.URL)
	for _, bad := range []string{"administrator", "sa1.bad.\r\nextra", "sa1.wrong.short", strings.Repeat("X", 300)} {
		if err := os.WriteFile(cfg.TokenFile, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Pull(t.Context(), cfg); !errors.Is(err, errToken) {
			t.Fatal(err)
		}
	}
	if reached.Load() != 0 {
		t.Fatal("request escaped permitted origin")
	}
}

func TestRetryAfterAndDisconnect(t *testing.T) {
	if backoff("3", 0) != 3*time.Second || backoff("4000", 0) >= 0 || backoff("bad", 2) != 4*time.Second {
		t.Fatal("retry policy")
	}
	p := syntheticPage()
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") != "0" {
			t.Error("advanced cursor on failure")
		}
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
		case 2:
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "512")
			_, _ = w.Write([]byte("{"))
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(p)
		}
	}))
	defer server.Close()
	cfg := syntheticConfig(t, server.URL)
	cfg.Retries = 2
	r, err := Pull(t.Context(), cfg)
	if err != nil || r.Events != 1 || r.Retries != 2 || r.Requests != 3 || r.Cursor != 1 {
		t.Fatal(r, err)
	}
}

func TestGracefulStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { cancel(); <-r.Context().Done() }))
	defer server.Close()
	cfg := syntheticConfig(t, server.URL)
	cfg.Follow = true
	r, err := Pull(ctx, cfg)
	if err != nil || r.State != "stopped" || r.Cursor != 0 || r.Events != 0 {
		t.Fatal(r, err)
	}
}

func TestRefuseMalformedPage(t *testing.T) {
	for _, mutate := range []func(*siem.Page){
		func(p *siem.Page) { p.SchemaVersion++ },
		func(p *siem.Page) { p.HighWatermark++ },
		func(p *siem.Page) { p.Missing++ },
		func(p *siem.Page) { p.Events[0].Event.Sequence++ },
		func(p *siem.Page) { p.Events[0].Event.ID = "private-text" },
		func(p *siem.Page) { p.Events[0].Event.Action = "unapproved" },
		func(p *siem.Page) { p.Events[0].Sahara.Stages = []string{"untrusted"} },
		func(p *siem.Page) { p.Events[0].Sahara.SessionID = "untrusted" },
		func(p *siem.Page) { p.Events[0].Sahara.EvidenceGaps = []string{"unknown"} },
	} {
		p := syntheticPage()
		mutate(&p)
		if validPage(p, p.StreamID, 0, 3) {
			t.Fatal("malformed page accepted")
		}
	}
}
