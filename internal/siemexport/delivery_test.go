package siemexport

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/google/uuid"
)

// Every destination is an ephemeral loopback TLS server, trusted only by
// this test's private CA file. No production credential or target is used.
func destination(t *testing.T, format string, n int, serve http.HandlerFunc) (DeliveryConfig, []string, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "out")
	auth := filepath.Join(root, "private")
	if err := privatefile.Mkdir(auth); err != nil {
		t.Fatal(err)
	}
	key := uuid.NewString()
	prefix := "Splunk "
	if format == "elastic" {
		prefix = "ApiKey "
		key = base64.StdEncoding.EncodeToString([]byte("test:" + uuid.NewString()))
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Method != "POST" || r.URL.RawQuery != "" || r.Header.Get("Authorization") != prefix+key {
			t.Error("unexpected transport")
		}
		w.Header().Set("Content-Type", "application/json")
		serve(w, r)
	}))
	t.Cleanup(server.Close)
	cfg := DeliveryConfig{Directory: dir, URL: server.URL, CredentialFile: filepath.Join(auth, "destination.token"),
		CAFile: filepath.Join(auth, "trusted.pem"), Rate: 120, MaxRequests: 1}
	if err := privatefile.WriteExclusive(cfg.CredentialFile, []byte(key+"\n")); err != nil {
		t.Fatal(err)
	}
	roots := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := privatefile.WriteExclusive(cfg.CAFile, roots); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	l, err := openLedger(ctx, dir, digest([]byte("local-fixture")), format, false)
	if err != nil {
		t.Fatal(err)
	}
	defer l.db.Close()
	p := syntheticPage()
	ids := []string{p.Events[0].Event.ID}
	for i := 1; i < n; i++ {
		e := syntheticPage().Events[0]
		e.Event.Sequence = int64(i + 1)
		ids = append(ids, e.Event.ID)
		p.Events = append(p.Events, e)
	}
	p.NextCursor = int64(n)
	p.HighWatermark = int64(n)
	if err := l.stage(ctx, 0, 0, p, format, 1<<20); err != nil {
		t.Fatal(err)
	}
	if err := l.publish(ctx); err != nil {
		t.Fatal(err)
	}
	return cfg, ids, key
}

func checkPrivate(t *testing.T, c DeliveryConfig, r DeliveryReport, key string) {
	t.Helper()
	db, err := os.ReadFile(filepath.Join(c.Directory, ledgerName))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(r)
	for _, value := range []string{key, "private-response", "private-internal-token", c.URL, c.CredentialFile} {
		if bytes.Contains(db, []byte(value)) || bytes.Contains(raw, []byte(value)) {
			t.Fatal("private metadata retained")
		}
	}
}

func TestElasticIndividualReceiptsAndRestart(t *testing.T) {
	var calls atomic.Int32
	var ids []string
	c, expected, key := destination(t, "elastic", 3, func(w http.ResponseWriter, r *http.Request) {
		round := calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		lines := bytes.Split(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n"))
		if r.URL.Path != "/_bulk" || r.Header.Get("Content-Type") != "application/x-ndjson" || !bytes.HasSuffix(raw, []byte("\n")) ||
			round == 1 && len(lines) != 6 || round > 1 && len(lines) != 2 {
			t.Error("incorrect bulk frame")
			return
		}
		items := []any{}
		for i := 0; i < len(lines); i += 2 {
			var event siem.Event
			if json.Unmarshal(lines[i+1], &event) != nil {
				t.Error("bad document")
				return
			}
			want := i / 2
			if round > 1 {
				want = int(round) - 1
			}
			if event.Event.ID != ids[want] {
				t.Error("duplicate or misdirected item")
			}
			item := map[string]any{"_id": event.Event.ID, "_index": "sahara-events", "status": 201, "result": "created"}
			if round == 1 && i > 0 {
				delete(item, "result")
				item["status"] = 429
				if i == 4 {
					item["status"] = 400
				}
				item["error"] = map[string]string{"reason": "private-response"}
			}
			items = append(items, map[string]any{"index": item})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": round == 1, "items": items})
	})
	ids = expected
	first, err := Deliver(t.Context(), c)
	if !errors.Is(err, errReview) || first.Confirmed != 1 || first.Failed != 1 || first.Retry != 1 ||
		len(first.Issues) != 1 || first.Issues[0].Position != 3 || first.Issues[0].ItemCode != 400 {
		t.Fatal(first, err)
	}
	checkPrivate(t, c, first, key)
	next, err := Deliver(t.Context(), c)
	if !errors.Is(err, errReview) || next.Confirmed != 2 || next.Failed != 1 || next.Retry != 0 || calls.Load() != 2 {
		t.Fatal(next, err)
	}
	review := DeliveryConfig{Directory: c.Directory, ReviewID: next.Issues[0].ReviewID, Decision: "retry"}
	if r, err := Deliver(t.Context(), review); err != nil || r.Ready != 1 || r.Requests != 0 {
		t.Fatal(r, err)
	}
	if _, err := Deliver(t.Context(), review); !errors.Is(err, errReview) {
		t.Fatal("duplicate decision", err)
	}
	done, err := Deliver(t.Context(), c)
	if err != nil || done.Confirmed != 3 || done.State != "settled" || done.Last == nil || done.Last.ItemCode != 201 {
		t.Fatal(done, err)
	}
	if r, err := Deliver(t.Context(), c); err != nil || r.Requests != 0 || calls.Load() != 3 {
		t.Fatal(r, err)
	}
}

func TestSplunkAckPollingSurvivesRestart(t *testing.T) {
	var sent, polls atomic.Int32
	var channel atomic.Value
	c, _, key := destination(t, "splunk", 1, func(w http.ResponseWriter, r *http.Request) {
		ch := r.Header.Get("X-Splunk-Request-Channel")
		if !validStream(ch) {
			t.Error("HEC channel missing")
		}
		switch r.URL.Path {
		case "/services/collector/event":
			sent.Add(1)
			channel.Store(ch)
			_, _ = io.WriteString(w, `{"text":"private-response","code":0,"ackId":0}`)
		case "/services/collector/ack":
			request, _ := io.ReadAll(r.Body)
			if channel.Load() != ch || strings.TrimSpace(string(request)) != `{"acks":[0]}` {
				t.Error("wrong HEC ACK")
			}
			_, _ = io.WriteString(w, `{"acks":{"0":`+strconv.FormatBool(polls.Add(1) > 1)+`}}`)
		default:
			t.Error("unexpected endpoint")
		}
	})
	first, err := Deliver(t.Context(), c)
	if err != nil || first.AwaitingAck != 1 || first.Confirmed != 0 || first.Next <= 0 {
		t.Fatal(first, err)
	}
	other := c
	other.CredentialFile = filepath.Join(filepath.Dir(c.CredentialFile), "next.token")
	if err := privatefile.WriteExclusive(other.CredentialFile, []byte(uuid.NewString())); err != nil {
		t.Fatal(err)
	}
	if _, err := Deliver(t.Context(), other); !errors.Is(err, errDestination) {
		t.Fatal("accepted different pending identity", err)
	}
	if r, err := Deliver(t.Context(), c); err != nil || r.Confirmed != 0 || r.AwaitingAck != 1 {
		t.Fatal(r, err)
	}
	if r, err := Deliver(t.Context(), c); err != nil || r.Confirmed != 1 || r.AwaitingAck != 0 {
		t.Fatal(r, err)
	}
	status, err := DeliveryStatus(t.Context(), c.Directory)
	if err != nil || status.Last == nil || status.Last.Ack == nil || *status.Last.Ack != 0 || status.Last.Reason != "hec_ack" ||
		sent.Load() != 1 || polls.Load() != 2 {
		t.Fatal(status, err)
	}
	checkPrivate(t, c, status, key)
}

func TestUncertainReceiptIsNotAutomaticallyReplayed(t *testing.T) {
	for _, mode := range []string{"no_ack", "malformed", "redirect", "body_lost", "rate", "missing_item"} {
		t.Run(mode, func(t *testing.T) {
			var count atomic.Int32
			format := "splunk"
			if mode == "missing_item" {
				format = "elastic"
			}
			c, _, key := destination(t, format, 1, func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				switch mode {
				case "no_ack":
					_, _ = io.WriteString(w, `{"code":0}`)
				case "malformed":
					_, _ = io.WriteString(w, `{"ackId":2,"ackID":3}`)
				case "redirect":
					http.Redirect(w, r, "/forbidden", http.StatusTemporaryRedirect)
				case "body_lost":
					w.Header().Set("Content-Length", "100")
					_, _ = io.WriteString(w, "{")
				case "rate":
					w.Header().Set("Retry-After", "300")
					w.WriteHeader(429)
					_, _ = io.WriteString(w, `{"code":26}`)
				case "missing_item":
					_, _ = io.WriteString(w, `{"errors":false,"items":[]}`)
				}
			})
			r, err := Deliver(t.Context(), c)
			if mode == "rate" {
				if err != nil || r.Retry != 1 || r.Review != 0 {
					t.Fatal(r, err)
				}
				if r, err := Deliver(t.Context(), c); err != nil || r.Requests != 0 || count.Load() != 1 {
					t.Fatal(r, err)
				}
				return
			}
			if !errors.Is(err, errReview) || r.Review != 1 || r.Confirmed != 0 || len(r.Issues) != 1 {
				t.Fatal(r, err)
			}
			checkPrivate(t, c, r, key)
			if r, err := Deliver(t.Context(), c); !errors.Is(err, errReview) || r.Requests != 0 || count.Load() != 1 {
				t.Fatal(r, err)
			}
			review := DeliveryConfig{Directory: c.Directory, ReviewID: r.Issues[0].ReviewID, Decision: "received"}
			if r, err := Deliver(t.Context(), review); err != nil || r.Manual != 1 || r.Confirmed != 0 || count.Load() != 1 {
				t.Fatal(r, err)
			}
		})
	}
}

func TestDeliveryTransportBoundaries(t *testing.T) {
	var reached atomic.Int32
	c, _, _ := destination(t, "splunk", 1, func(w http.ResponseWriter, r *http.Request) { reached.Add(1) })
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	for _, url := range []string{"http://127.0.0.1:9000", "https://secret@example.invalid", "https://example.invalid", "https://127.0.0.1:9000/a", "https://169.254.169.254", "https://127.0.0.1:443?q=secret"} {
		invalid := c
		invalid.URL = url
		if _, err := newReceiver(invalid, "splunk", ""); !errors.Is(err, errReceiver) {
			t.Fatal("invalid URL accepted")
		}
	}
	invalid := c
	invalid.ReceiverIP = "127.0.0.2"
	if _, err := newReceiver(invalid, "splunk", ""); !errors.Is(err, errReceiver) {
		t.Fatal(err)
	}
	if _, err := newReceiver(c, "elastic", ""); !errors.Is(err, errAuth) {
		t.Fatal("accepted wrong credential type", err)
	}
	invalid = c
	invalid.CAFile = ""
	if r, err := Deliver(t.Context(), invalid); !errors.Is(err, errReview) || r.Review != 1 {
		t.Fatal(r, err)
	}
	invalid = c
	invalid.URL = "https://127.0.0.1:1"
	if _, err := Deliver(t.Context(), invalid); !errors.Is(err, errDestination) {
		t.Fatal(err)
	}
	if reached.Load() != 0 {
		t.Fatal("untrusted TLS receiver got a request")
	}
}

func TestInterruptedDeliveryPersistsReview(t *testing.T) {
	var reached atomic.Int32
	c, _, _ := destination(t, "splunk", 1, func(w http.ResponseWriter, r *http.Request) { reached.Add(1) })
	ctx := t.Context()
	l, err := openLedger(ctx, c.Directory, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	var rep Report
	if err := l.inspect(ctx, true, &rep); err != nil {
		t.Fatal(err)
	}
	r, err := newReceiver(c, rep.Format, rep.Origin)
	if err != nil {
		t.Fatal(err)
	}
	channel, err := l.bind(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.register(ctx, rep); err != nil {
		t.Fatal(err)
	}
	if b, _, err := l.claim(ctx, r.format, channel, c.Rate); err != nil || len(b.jobs) != 1 {
		t.Fatal(err)
	}
	if _, err := l.db.Exec("UPDATE delivery_jobs SET due=0"); err != nil {
		t.Fatal(err)
	}
	if err := l.db.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := Deliver(ctx, c)
	if !errors.Is(err, errReview) || got.Review != 1 || len(got.Issues) != 1 || got.Issues[0].Reason != "interrupted" || reached.Load() != 0 {
		t.Fatal(got, err)
	}
}

func TestStaleHECReceiptDoesNotSendOrPoll(t *testing.T) {
	var reached atomic.Int32
	c, _, _ := destination(t, "splunk", 1, func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		_, _ = io.WriteString(w, `{"ackID":"2"}`)
	})
	ctx := t.Context()
	if r, err := Deliver(ctx, c); err != nil || r.AwaitingAck != 1 {
		t.Fatal(r, err)
	}
	l, err := openLedger(ctx, c.Directory, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.db.Exec("UPDATE delivery_jobs SET ack_started=0"); err != nil {
		t.Fatal(err)
	}
	if err := l.db.Close(); err != nil {
		t.Fatal(err)
	}
	if r, err := Deliver(ctx, c); !errors.Is(err, errReview) || r.Review != 1 || r.Requests != 0 || reached.Load() != 1 {
		t.Fatal(r, err)
	}
}

func TestSplunkRepeatedAcknowledgmentNeedsReview(t *testing.T) {
	var posts, polls atomic.Int32
	c, _, _ := destination(t, "splunk", 2, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/services/collector/event":
			posts.Add(1)
			_, _ = io.WriteString(w, `{"code":0,"ackId":7}`)
		case "/services/collector/ack":
			polls.Add(1)
			_, _ = io.WriteString(w, `{"acks":{"7":true}}`)
		default:
			t.Error("unexpected endpoint")
		}
	})
	ctx := t.Context()
	c.MaxRequests = 2
	first, err := Deliver(ctx, c)
	if err != nil || first.Confirmed != 1 || first.Ready != 1 {
		t.Fatal(first, err)
	}
	// A second run reopens the ledger. Neither a positive poll from the
	// earlier submission nor a repeated number can confirm this event.
	second, err := Deliver(ctx, c)
	if !errors.Is(err, errReview) || second.Confirmed != 1 || second.Review != 1 || len(second.Issues) != 1 || second.Issues[0].Reason != "ack_reused" ||
		second.Issues[0].Position != 2 || second.Issues[0].Ack == nil || *second.Issues[0].Ack != 7 {
		t.Fatal(second, err)
	}
	again, err := Deliver(ctx, c)
	if !errors.Is(err, errReview) || again.Requests != 0 || posts.Load() != 2 || polls.Load() != 1 {
		t.Fatal(again, err)
	}
}
