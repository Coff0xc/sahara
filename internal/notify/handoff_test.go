package notify

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

// Independent loopback receiver. It simulates durable deduplication by
// committing a key once, even when a previous acknowledgement was lost.
type handoffReceiver struct {
	private    ed25519.PrivateKey
	key        []byte
	server     *httptest.Server
	mu         sync.Mutex
	steps      []string
	challenges map[string]bool
	committed  map[string]string
	received   []handoffNotice
}

func localHandoffReceiver(t *testing.T, steps ...string) *handoffReceiver {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &handoffReceiver{private: private, key: bytes.Repeat([]byte{0x5a}, 32), steps: steps, challenges: map[string]bool{}, committed: map[string]string{}}
	r.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		seq := len(r.received)
		if seq >= len(r.steps) {
			t.Error("unexpected extra attempt")
			w.WriteHeader(400)
			return
		}
		step := r.steps[seq]
		raw, err := io.ReadAll(req.Body)
		var notice handoffNotice
		if err != nil || json.Unmarshal(raw, &notice) != nil || notice.Schema != "sahara.handoff.v1" || req.Method != "POST" || req.URL.Path != "/private/"+notice.Channel {
			t.Error("invalid envelope")
			w.WriteHeader(400)
			return
		}
		if req.Header.Get("X-Sahara-Event-ID") != "" || bytes.Contains(raw, []byte("hidden")) || bytes.Contains(raw, []byte("private")) || strings.Contains(string(raw), "node_id") {
			t.Error("sensitive handoff")
		}
		key := req.Header.Get("Idempotency-Key")
		challenge := req.Header.Get("X-Sahara-Receipt-Challenge")
		if _, err := uuid.Parse(challenge); err != nil || r.challenges[challenge] || key != notice.Key || len(key) != 64 || len(notice.EventKey) != 64 {
			t.Error("bad challenge or event identity")
		}
		r.challenges[challenge] = true
		mac := hmac.New(sha256.New, r.key)
		_, _ = fmt.Fprintf(mac, "%s.%s.%s.", req.Header.Get("X-Sahara-Timestamp"), key, challenge)
		mac.Write(raw)
		if req.Header.Get("X-Sahara-Signature") != fmt.Sprintf("sha256=%x", mac.Sum(nil)) {
			t.Error("bad request authentication")
		}
		r.received = append(r.received, notice)
		digest := fmt.Sprintf("%x", sha256.Sum256(raw))
		if existing, ok := r.committed[key]; ok && existing != digest {
			t.Error("idempotency key changed contents")
		}
		switch step {
		case "temporary":
			w.Header().Set("Retry-After", "75")
			w.WriteHeader(503)
			return
		case "redirect":
			w.Header().Set("Location", "/private/unused")
			w.WriteHeader(307)
			return
		case "accepted", "lost":
			r.committed[key] = digest
		}
		if step == "lost" {
			w.WriteHeader(503)
			return
		}
		status := "accepted"
		if step == "retry" || step == "rejected" {
			status = step
		}
		if step == "completed" {
			status = "completed"
		}
		if step == "wrong-key" {
			key = strings.Repeat("0", 64)
		}
		if step == "wrong-digest" {
			digest = strings.Repeat("0", 64)
		}
		body := []byte(fmt.Sprintf(`{"schema":"sahara.handoff.receipt.v1","handoff_key":"%s","request_sha256":"%s","status":"%s"}`, key, digest, status))
		switch step {
		case "extra":
			body = append(body[:len(body)-1], []byte(`,"other":"hidden-reply"}`)...)
		case "duplicate":
			body = append(body[:len(body)-1], []byte(`,"status":"accepted"}`)...)
		case "oversize":
			body = append(body, bytes.Repeat([]byte(" "), 4097)...)
		case "old":
			challenge = uuid.NewString()
		}
		signed := append([]byte("sahara.handoff.receipt.v1\n"+challenge+"\n"), body...)
		sig := ed25519.Sign(r.private, signed)
		if step == "bad-signature" {
			sig[0] ^= 1
		}
		w.Header().Set("Content-Type", "application/json")
		if step != "unsigned" {
			w.Header().Set("X-Sahara-Receipt-Signature", base64.StdEncoding.EncodeToString(sig))
		}
		if step == "second-header" {
			w.Header().Add("X-Sahara-Receipt-Signature", base64.StdEncoding.EncodeToString(sig))
		}
		if step == "wrong-code" {
			w.WriteHeader(202)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(r.server.Close)
	return r
}

func (r *handoffReceiver) profile(channel string) string {
	return fmt.Sprintf(`{"%s":{"url":"https://relay.sample.invalid/private/%s","request_key":"%s","receipt_public_key":"%s"}}`, channel, channel, base64.StdEncoding.EncodeToString(r.key), base64.StdEncoding.EncodeToString(r.private.Public().(ed25519.PublicKey)))
}

func handoffFile(t *testing.T, data string) string {
	t.Helper()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "handoff")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.handoff.json")
	if err := privatefile.WriteExclusive(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
	return path
}

func (r *handoffReceiver) attach(m *Manager) {
	m.Client.Transport = localNotificationFixture{r.server}
}

func (r *handoffReceiver) activate(t *testing.T, m *Manager, channel string) string {
	t.Helper()
	ctx := t.Context()
	file := handoffFile(t, r.profile(channel))
	r.attach(m)
	if err := m.ConfigureHandoffs(ctx, file); err != nil {
		t.Fatal(err)
	}
	p := examplePolicy()
	p.Template = channel
	p.WindowSeconds = 0
	in := Input{Label: "Synthetic", HandoffProfile: m.HandoffProfiles()[channel].Fingerprint, Policy: &p}
	id := handoffID(channel)
	if _, err := m.Save(ctx, id, in); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(ctx, id, "approve", 1); err != nil {
		t.Fatal(err)
	}
	if err := m.Store.EnqueueNotification(ctx, "hidden-event", "agent.assessment", map[string]any{"node_id": "hidden-node", "risk": 85, "decision": "hidden-decision"}); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestNotificationHandoffProfiles(t *testing.T) {
	ctx := t.Context()
	m, db := fixture(t)
	r := localHandoffReceiver(t)
	if err := m.ConfigureHandoffs(ctx, ""); err != nil || len(m.HandoffProfiles()) != 0 {
		t.Fatal("enabled by default")
	}
	ticket, soar := r.profile("ticket"), r.profile("soar")
	both := ticket[:len(ticket)-1] + "," + soar[1:]
	for _, s := range []string{
		"{}", ticket + ticket, both, strings.Replace(ticket, "ticket", "bad", 1),
		strings.Replace(ticket, "https://", "http://", 1), strings.Replace(ticket, "https://", "https://user@", 1),
		strings.Replace(ticket, "/private/", "/private/?", 1), strings.Replace(ticket, "relay.sample.invalid", "127.0.0.1", 1),
		strings.Replace(ticket, `"url":`, `"url":"https://a.invalid","url":`, 1),
		strings.Replace(ticket, "request_key", "REQUEST_KEY", 1), strings.Replace(ticket, "receipt_public_key", "secret", 1),
		strings.Replace(ticket, base64.StdEncoding.EncodeToString(r.key), "bad", 1),
	} {
		if _, err := parseHandoffProfiles([]byte(s), db.AuditKey); err != ErrHandoffSettings {
			t.Fatal("unsafe profile accepted")
		}
	}
	both = ticket[:len(ticket)-1] + "," + strings.Replace(soar[1:], base64.StdEncoding.EncodeToString(r.key), base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("B"), 32)), 1)
	if err := m.ConfigureHandoffs(ctx, handoffFile(t, both)); err != nil || len(m.HandoffProfiles()) != 2 {
		t.Fatal("paired profiles", err)
	}
	p := examplePolicy()
	p.Template = "ticket"
	in := Input{Label: "Synthetic", Policy: &p, HandoffProfile: m.HandoffProfiles()["ticket"].Fingerprint}
	if _, err := m.Save(ctx, SOARConnectorID, in); !errors.Is(err, store.ErrNotificationPolicy) {
		t.Fatal("channel swapped")
	}
	in.URL = "https://relay.invalid"
	if Validate(in) == nil {
		t.Fatal("URL override accepted")
	}
	in.URL = ""
	if _, err := m.Save(ctx, TicketConnectorID, in); err != nil {
		t.Fatal(err)
	}
	if err := m.ConfigureHandoffs(ctx, handoffFile(t, strings.Replace(ticket, "/private/", "/other/", 1))); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(ctx, TicketConnectorID, "approve", 1); !errors.Is(err, store.ErrStateConflict) {
		t.Fatal("rotated approval active")
	}
	if _, err := m.Save(ctx, TicketConnectorID, in); !errors.Is(err, store.ErrStateConflict) {
		t.Fatal("stale fingerprint accepted")
	}
	sim, err := PreviewPolicy(p, time.Now())
	if err != nil || !bytes.Contains(sim.Samples[1].Body, []byte("sahara.handoff.v1")) || bytes.Contains(sim.Samples[1].Body, []byte("sample-")) {
		t.Fatal("preview", err)
	}
}

func TestNotificationHandoffVerifiesEveryReceipt(t *testing.T) {
	for _, step := range []string{"unsigned", "second-header", "bad-signature", "old", "extra", "duplicate", "oversize", "wrong-code", "completed", "wrong-key", "wrong-digest", "redirect", "rejected"} {
		t.Run(step, func(t *testing.T) {
			m, db := fixture(t)
			r := localHandoffReceiver(t, step)
			r.activate(t, m, "soar")
			if err := m.Dispatch(t.Context()); err != nil {
				t.Fatal(err)
			}
			jobs, err := m.Deliveries(t.Context())
			want := "handoff_unconfirmed"
			if step == "rejected" {
				want = "handoff_rejected"
			}
			if err != nil || len(jobs) != 1 || jobs[0].Status != "dead_letter" || jobs[0].ErrorClass != want || jobs[0].Handoff == nil {
				t.Fatal("receipt accepted", jobs, err)
			}
			var audit string
			if err := db.DB.QueryRow("SELECT group_concat(detail) FROM audit").Scan(&audit); err != nil || strings.Contains(audit, "hidden-reply") || strings.Contains(audit, "private/") || strings.Contains(audit, base64.StdEncoding.EncodeToString(r.key)) {
				t.Fatal("private response or target in audit", err)
			}
		})
	}
}

func TestNotificationHandoffIdempotencyRestartAndCorrection(t *testing.T) {
	for _, channel := range []string{"ticket", "soar"} {
		t.Run(channel, func(t *testing.T) {
			ctx := t.Context()
			m, db := fixture(t)
			r := localHandoffReceiver(t, "temporary", "retry", "lost", "accepted", "accepted")
			file := r.activate(t, m, channel)
			now := time.Now().Add(time.Minute)
			m.now = func() time.Time { return now }
			if err := m.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err := m.Deliveries(ctx)
			if err != nil || len(jobs) != 1 || jobs[0].NextAttempt < epoch(now)+75 || jobs[0].ErrorClass != "handoff_transport" {
				t.Fatal("temporary failure", jobs, err)
			}
			n, err := New(db, "")
			if err != nil {
				t.Fatal(err)
			}
			defer n.Close()
			r.attach(n)
			if err = n.ConfigureHandoffs(ctx, file); err != nil {
				t.Fatal(err)
			}
			n.now = func() time.Time { return now }
			for i := 0; i < 3; i++ {
				now = now.Add(2 * time.Minute)
				if err = n.Dispatch(ctx); err != nil {
					t.Fatal(err)
				}
			}
			jobs, err = n.Deliveries(ctx)
			if err != nil || len(jobs) != 1 || jobs[0].Status != "delivered" || jobs[0].Attempts != 4 || jobs[0].Handoff == nil {
				t.Fatal("receipt", jobs, err)
			}
			first := jobs[0]
			if err = n.ChangeDelivery(ctx, first.ID, "cancel", false); err != nil {
				t.Fatal(err)
			}
			if err = n.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err = n.Deliveries(ctx, "delivered")
			if err != nil || len(jobs) != 1 || jobs[0].Handoff == nil || jobs[0].Handoff.Supersedes != first.Handoff.Key || jobs[0].Handoff.EventKey != first.Handoff.EventKey {
				t.Fatal("correction link", jobs, err)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.committed) != 2 || len(r.received) != 5 || len(r.challenges) != 5 {
				t.Fatal("duplicate committed or challenge reused")
			}
			for _, report := range r.received[:4] {
				if report.Operation != "report" || report.Risk != 85 || report.Key != first.Handoff.Key || report.EventKey != first.Handoff.EventKey {
					t.Fatal("report changed")
				}
			}
			correction := r.received[4]
			if correction.Operation != "correction" || correction.Key == first.Handoff.Key || correction.Supersedes != first.Handoff.Key || correction.EventKey != first.Handoff.EventKey {
				t.Fatal("wrong correction")
			}
			list, err := n.List(ctx)
			if err != nil || len(list) != 1 || list[0].Outcomes["handoff_retry"] != 3 || list[0].Outcomes["handoff_accepted"] != 1 || list[0].Outcomes["handoff_correction_accepted"] != 1 {
				t.Fatal("statistics", list, err)
			}
			lines, err := n.MetricLines(ctx)
			if err != nil || !strings.Contains(strings.Join(lines, "\n"), fmt.Sprintf(`sahara_notification_handoff_total{channel="%s",outcome="accepted"} 1`, channel)) {
				t.Fatal("metrics", err)
			}
			var audit string
			if err = db.DB.QueryRow("SELECT group_concat(detail) FROM audit WHERE action='notification_attempt'").Scan(&audit); err != nil || !strings.Contains(audit, first.Handoff.Key) || !strings.Contains(audit, "receipt_sha256") || strings.Contains(audit, "private/") {
				t.Fatal("no audit binding", err)
			}
			if ok, err := db.VerifyAudit(ctx); err != nil || !ok {
				t.Fatal("audit chain", err)
			}
		})
	}
}

func TestNotificationHandoffContractExamples(t *testing.T) {
	example := func(name string) []byte {
		raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "handoff-v1", name+".example.json"))
		if err != nil {
			t.Fatal(err)
		}
		return bytes.TrimSpace(raw)
	}
	var p store.NotificationPolicy
	if json.Unmarshal(example("policy"), &p) != nil {
		t.Fatal("invalid policy example")
	}
	out, err := PreviewPolicy(p, time.Unix(1893456000, 0))
	if err != nil || !bytes.Equal(example("event"), out.Samples[1].Body) {
		t.Fatal("event example drift", err)
	}
	var report handoffNotice
	if err := json.Unmarshal(out.Samples[1].Body, &report); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	challenge := uuid.NewString()
	body := example("receipt")
	sig := ed25519.Sign(priv, append([]byte("sahara.handoff.receipt.v1\n"+challenge+"\n"), body...))
	if verifyHandoffReceipt(pub, challenge, report.Key, handoffDigest(out.Samples[1].Body), []string{base64.StdEncoding.EncodeToString(sig)}, body) != "accepted" {
		t.Fatal("receipt example drift")
	}
	original := TicketConnectorID + ":sample-2"
	event := "retract:" + original
	link := makeHandoffLink([]byte("synthetic preview"), "ticket", TicketConnectorID+":"+event, event, original)
	raw, _ := json.Marshal(map[string]any{"type": "event.retracted", "id": event, "created": 1893456060, "data": map[string]any{"original_event_id": "sample-2", "original_delivery_id": original}})
	got, err := renderPayload(&p, string(raw), 1, 0, link)
	if err != nil || !bytes.Equal(example("correction"), got) {
		t.Fatal("correction example drift", err)
	}
}
