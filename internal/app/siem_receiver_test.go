package app

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siem"
	"github.com/Coff0xc/sahara/internal/siemexport"
	"github.com/google/uuid"
)

// Exercise actual control -> service-account pull -> durable CLI export ->
// TLS receiver -> persisted status. Only the two original events are valid.
func checkControlReceiver(t *testing.T, source, token, format string, ids [2]string) {
	t.Helper()
	root := t.TempDir()
	auth, dir := filepath.Join(root, "private"), filepath.Join(root, "ledger")
	if err := privatefile.Mkdir(auth); err != nil {
		t.Fatal(err)
	}
	key, ca := filepath.Join(auth, "destination.token"), filepath.Join(auth, "roots.pem")
	prefix, secret := "Splunk ", uuid.NewString()
	if format == "elastic" {
		prefix, secret = "ApiKey ", base64.StdEncoding.EncodeToString([]byte("local:"+rand.Text()))
	}
	if err := privatefile.WriteExclusive(key, []byte(secret)); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var channel string
	var events, polls int
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		body, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil || r.TLS == nil || r.Method != "POST" || r.Header.Get("Authorization") != prefix+secret || bytes.Contains(body, []byte("sa1.")) {
			t.Error("unexpected receiver identity or payload")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if format == "elastic" {
			lines := bytes.Split(bytes.TrimSpace(body), []byte("\n"))
			if r.URL.Path != "/_bulk" || len(lines) != 4 || events != 0 {
				t.Error("unexpected bulk retransmission")
				return
			}
			var items []any
			for i, id := range ids {
				var event siem.Event
				var action map[string]map[string]string
				if json.Unmarshal(lines[2*i], &action) != nil || action["index"]["_id"] != id || json.Unmarshal(lines[2*i+1], &event) != nil || event.Event.ID != id || !siem.ValidExternal(event) {
					t.Error("bulk event not bound to the original ID")
					return
				}
				items = append(items, map[string]any{"index": map[string]any{"_index": "sahara-events", "_id": id, "status": 201, "result": "created"}})
				events++
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"errors": false, "items": items})
			return
		}
		if channel == "" {
			channel = r.Header.Get("X-Splunk-Request-Channel")
		}
		if channel == "" || channel != r.Header.Get("X-Splunk-Request-Channel") {
			t.Error("missing or changed HEC channel")
			return
		}
		switch r.URL.Path {
		case "/services/collector/event":
			var frame struct{ Event siem.Event }
			if events >= len(ids) || polls != events || json.Unmarshal(body, &frame) != nil || frame.Event.Event.ID != ids[events] || !siem.ValidExternal(frame.Event) {
				t.Error("HEC event identity or order changed")
				return
			}
			events++
			_, _ = fmt.Fprintf(w, `{"code":0,"ackId":%d}`, events)
		case "/services/collector/ack":
			if polls+1 != events || string(bytes.TrimSpace(body)) != fmt.Sprintf(`{"acks":[%d]}`, events) {
				t.Error("unrelated acknowledgment")
				return
			}
			polls++
			_, _ = fmt.Fprintf(w, `{"acks":{"%d":true}}`, events)
		default:
			t.Error("unexpected endpoint")
		}
	}))
	defer receiver.Close()
	if err := privatefile.WriteExclusive(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: receiver.Certificate().Raw})); err != nil {
		t.Fatal(err)
	}
	run := func(verb string, args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		err := Run(t.Context(), append([]string{"siem", verb, "--directory", dir}, args...), &out, io.Discard)
		if err != nil || bytes.Contains(out.Bytes(), []byte(secret)) || bytes.Contains(out.Bytes(), []byte("sa1.")) {
			t.Fatal("CLI operation failed or exposed receiver data", verb, err)
		}
		return out.Bytes()
	}
	for i := range 2 {
		run("pull", "--url", source, "--token-file", token, "--format", format, "--rate", "120")
		var delivery siemexport.DeliveryReport
		raw := run("deliver", "--url", receiver.URL, "--credential-file", key, "--ca-file", ca, "--rate", "120")
		if json.Unmarshal(raw, &delivery) != nil || delivery.Confirmed != 2 || delivery.State != "settled" || (i == 1 && delivery.Requests != 0) {
			t.Fatal("delivery did not settle or replay was not idempotent", delivery)
		}
	}
	var status siemexport.DeliveryReport
	if json.Unmarshal(run("delivery-status"), &status) != nil || status.Confirmed != 2 || status.Last == nil || status.Format != format {
		t.Fatal("missing durable receipt", status)
	}
	mu.Lock()
	defer mu.Unlock()
	if events != 2 || format == "splunk" && polls != 2 {
		t.Fatal("unexpected event or poll total", events, polls)
	}
	t.Logf("receiver=%s accepted=%d polls=%d replay_requests=0", format, events, polls)
}
