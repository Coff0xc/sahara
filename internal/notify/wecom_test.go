package notify

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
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

const sampleWeCom = "11111111-2222-4333-8444-555555555555"

func sampleBot() Input {
	p := examplePolicy()
	p.Template, p.WindowSeconds = "wecom", 0
	return Input{Label: "测试群", Secret: sampleWeCom, Policy: &p}
}

func TestWeComDestinationAndPreview(t *testing.T) {
	m, db := fixture(t)
	ctx := t.Context()
	for _, invalid := range []func(*Input){
		func(i *Input) { i.URL = wecomEndpoint + i.Secret },
		func(i *Input) { i.Secret = wecomEndpoint + i.Secret },
		func(i *Input) { i.Secret += "&other=1" },
		func(i *Input) { i.Secret = " " + i.Secret },
		func(i *Input) { i.Secret = strings.Repeat("a", 36) },
		func(i *Input) { i.Secret = "AAAA1111-2222-4333-8444-555555555555" },
		func(i *Input) { i.MailProfile = strings.Repeat("a", 64) },
		func(i *Input) { i.HandoffProfile = strings.Repeat("a", 64) },
		func(i *Input) { i.Label = "other " + uuid.NewString() },
		func(i *Input) { i.Label = "key=" + i.Secret },
		func(i *Input) { i.Label = "@all" },
		func(i *Input) { i.Label = "https://qyapi.weixin.qq.com" },
	} {
		in := sampleBot()
		invalid(&in)
		if _, err := m.Save(ctx, WeComConnectorID, in); err == nil {
			t.Fatal("unexpected submission")
		}
	}
	in := sampleBot()
	if _, err := m.Save(ctx, uuid.NewString(), in); !errors.Is(err, store.ErrNotificationPolicy) {
		t.Fatal(err)
	}
	if _, err := m.Save(ctx, WeComConnectorID, Input{Label: "reserved", URL: "https://example.invalid", Secret: sampleWeCom}); !errors.Is(err, store.ErrNotificationPolicy) {
		t.Fatal(err)
	}
	vault, err := fernet.ParseKey(m.wrapping)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := vault.Encrypt([]byte(sampleWeCom))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := m.openDestination(vault, WeComConnectorID, 1, "https://example.invalid", legacy); err == nil {
		t.Fatal("legacy binding allowed")
	}
	got, err := m.Save(ctx, WeComConnectorID, in)
	if err != nil || got.URL != "https://qyapi.weixin.qq.com" || got.Status != "pending_approval" || got.Fingerprint != fmt.Sprintf("%x", sha256.Sum256([]byte(wecomEndpoint+in.Secret))) {
		t.Fatal("invalid approval record", err)
	}
	addWeComAlert(t, m, "before-approval")
	if jobs, err := m.Deliveries(ctx); err != nil || len(jobs) != 0 {
		t.Fatalf("premature queue len %d %v", len(jobs), err)
	}
	var sealed, descriptor string
	if err := db.DB.QueryRow("SELECT secret,url FROM connectors WHERE id=?", got.ID).Scan(&sealed, &descriptor); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sealed+descriptor, in.Secret) || strings.Contains(descriptor, "?key=") {
		t.Fatal("plaintext key")
	}
	if _, _, _, err := m.openDestination(vault, got.ID, 2, descriptor, sealed); err == nil {
		t.Fatal("mismatched generation")
	}
	in.Policy.WindowSeconds = 300
	preview, err := PreviewPolicy(*in.Policy, time.Now())
	if err != nil || !preview.Synthetic || len(preview.Samples) != 6 {
		t.Fatal(err)
	}
	body := preview.Samples[3].Body
	if !bytes.Contains(body, []byte(`"msgtype":"text"`)) || !bytes.Contains(body, []byte("300 秒内")) || bytes.Contains(body, []byte(sampleWeCom)) {
		t.Fatal("preview")
	}
	if _, err := wecomText(strings.Repeat("词", 683)); err == nil {
		t.Fatal("oversize UTF-8 text")
	}
	if _, err := wecomText(strings.Repeat("a", 2048)); err != nil {
		t.Fatal(err)
	}
}

func addWeComAlert(t *testing.T, m *Manager, id string) {
	t.Helper()
	if err := m.Store.EnqueueNotification(t.Context(), id, "alert.raised", map[string]any{"severity": "high", "sensor_id": "private", "title": "private @all"}); err != nil {
		t.Fatal(err)
	}
}

func receiveWeCom(t *testing.T, handler http.HandlerFunc) (*Manager, *time.Time, *httptest.Server) {
	t.Helper()
	m, _ := fixture(t)
	receiver := httptest.NewTLSServer(handler)
	t.Cleanup(receiver.Close)
	m.Client.Transport = localNotificationFixture{receiver}
	if _, err := m.Save(t.Context(), WeComConnectorID, sampleBot()); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(t.Context(), WeComConnectorID, "approve", 1); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(time.Hour).Truncate(time.Minute)
	m.now = func() time.Time { return now }
	return m, &now, receiver
}

func assertWeComMetrics(t *testing.T, m *Manager, expected ...string) {
	t.Helper()
	lines, err := m.MetricLines(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	text := "\n" + strings.Join(lines, "\n") + "\n"
	if strings.Contains(text, sampleWeCom) {
		t.Fatal("exposed key")
	}
	for _, line := range expected {
		if !strings.Contains(text, "\n"+line+"\n") {
			t.Error("missing", line)
		}
	}
}

func TestWeComUncertainReplayAndCorrection(t *testing.T) {
	ctx := t.Context()
	posts := make(chan string, 6)
	var calls atomic.Int32
	m, now, _ := receiveWeCom(t, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		var body struct {
			Kind string            `json:"msgtype"`
			Text map[string]string `json:"text"`
		}
		if err != nil || json.Unmarshal(raw, &body) != nil || body.Kind != "text" || len(body.Text) != 1 || !strings.Contains(body.Text["content"], "Sahara ·") || !strings.Contains(body.Text["content"], "UTC") ||
			bytes.Contains(raw, []byte(sampleWeCom)) || bytes.Contains(raw, []byte("private")) || bytes.Contains(raw, []byte("@all")) {
			t.Error("unexpected request body")
		}
		if r.Method != "POST" || r.URL.Path != "/cgi-bin/webhook/send" || r.URL.RawQuery != "key="+sampleWeCom || r.Header.Get("X-Sahara-Event-ID") != "" || r.Header.Get("Idempotency-Key") != "" || r.Header.Get("X-Sahara-Signature") != "" || r.TLS == nil {
			t.Error("unexpected destination")
		}
		posts <- body.Text["content"]
		if calls.Add(1) == 1 {
			fmt.Fprint(w, `{"errcode":"0","errmsg":"private-receipt"}`)
			return
		}
		fmt.Fprint(w, `{"errcode":0,"errmsg":"ok"}`)
	})
	addWeComAlert(t, m, "private-event")
	dispatch := func() {
		t.Helper()
		if err := m.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	dispatch()
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "dead_letter" || jobs[0].ErrorClass != "wecom_receipt_unknown" {
		t.Fatal(jobs, err)
	}
	*now = now.Add(2 * time.Hour)
	dispatch()
	if len(posts) != 1 {
		t.Fatal("retried uncertain response")
	}
	for _, decision := range []bool{false, true} {
		if err := m.ChangeDelivery(ctx, jobs[0].ID, "replay", decision); err != nil {
			t.Fatal(err)
		}
		dispatch()
		if !decision && len(posts) != 1 {
			t.Fatal("unapproved replay")
		}
	}
	if len(posts) != 2 {
		t.Fatal("replay missing")
	}
	if err := m.ChangeDelivery(ctx, jobs[0].ID, "cancel", false); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(3 * time.Second)
	dispatch()
	if len(posts) != 2 {
		t.Fatal("cooldown not enforced")
	}
	assertWeComMetrics(t, m, "sahara_notification_rate_delayed 1")
	*now = now.Add(2 * time.Millisecond)
	dispatch()
	if len(posts) != 3 {
		t.Fatal("correction missing")
	}
	first, second, third := <-posts, <-posts, <-posts
	if first != second || !strings.Contains(third, "撤回") || !strings.Contains(third, reference("private-event")) {
		t.Fatal("correction drift")
	}
	assertWeComMetrics(t, m, `sahara_notification_wecom_total{outcome="accepted"} 2`, `sahara_notification_wecom_total{outcome="receipt_unknown"} 1`, `sahara_notification_dead_letters_total{reason="wecom"} 1`)
	var audit string
	if err := m.Store.DB.QueryRow("SELECT group_concat(detail) FROM audit").Scan(&audit); err != nil || strings.Contains(audit, "private-receipt") || strings.Contains(audit, sampleWeCom) || !strings.Contains(audit, "wecom_receipt_unknown") {
		t.Fatal("audit privacy", err)
	}
}

func TestWeComReceipts(t *testing.T) {
	for _, invalid := range []string{`{}`, `null`, `[0]`, `{"ERRCODE":0}`, `{"errcode":0,"ErrCode":0}`, `{"errcode":0,"errcode":0}`, `{"errcode":null}`, `{"errcode":"0"}`, `{"errcode":0.0}`, `{"errcode":true}`, `{"errcode":0}{}`, `{"errcode":0}` + strings.Repeat(" ", 4096), "{\"errcode\":0,\"msg\":\"\xff\"}"} {
		if _, ok := wecomCode([]byte(invalid)); ok {
			t.Error("ambiguous response")
		}
	}
	for _, tc := range []struct {
		status int
		code   int
		class  string
		stop   bool
		delay  int
	}{
		{200, 0, "", false, 0}, {200, -1, "wecom_busy", false, 0}, {200, 45009, "wecom_limited", false, 60}, {200, 45033, "wecom_limited", false, 60},
		{200, 93000, "wecom_rejected", true, 0}, {200, 93001, "wecom_rejected", true, 0}, {200, 12345, "wecom_rejected", true, 0},
		{429, 0, "wecom_limited", false, 93}, {429, 45009, "wecom_limited", false, 93}, {400, 0, "wecom_rejected", true, 0},
		{408, 0, "wecom_receipt_unknown", true, 0}, {502, 0, "wecom_receipt_unknown", true, 0}, {201, 0, "wecom_receipt_unknown", true, 0},
		{307, 0, "wecom_receipt_unknown", true, 0},
	} {
		t.Run(fmt.Sprintf("%d/%d", tc.status, tc.code), func(t *testing.T) {
			m, _ := fixture(t)
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Retry-After", "93")
				w.Header().Set("Location", "https://example.invalid/redirected")
				w.WriteHeader(tc.status)
				fmt.Fprintf(w, `{"errcode":%d,"errmsg":"ignored"}`, tc.code)
			}))
			defer server.Close()
			m.Client.Transport = localNotificationFixture{server}
			class, stop, delay := m.sendWeCom(t.Context(), []byte(sampleWeCom), []byte("{}"))
			if class != tc.class || stop != tc.stop || delay != tc.delay || calls.Load() != 1 {
				t.Fatal(class, stop, delay, calls.Load())
			}
		})
	}
}
func TestWeComLimitSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	var calls, other atomic.Int32
	m, now, receiver := receiveWeCom(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/other" {
			other.Add(1)
			w.WriteHeader(204)
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "125")
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, `{"errcode":0}`)
	})
	addWeComAlert(t, m, "first")
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 1 {
		t.Fatal(err)
	}
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "pending" || jobs[0].ErrorClass != "wecom_limited" || jobs[0].NextAttempt < epoch(now.Add(125*time.Second)) {
		t.Fatal(jobs, err)
	}
	n, err := New(m.Store, "")
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	n.now = m.now
	n.Client.Transport = localNotificationFixture{receiver}
	approved(t, n, "https://example.invalid/other")
	addWeComAlert(t, n, "second")
	*now = now.Add(124 * time.Second)
	for range 3 {
		if err := n.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 || other.Load() != 1 {
		t.Fatal(calls.Load(), other.Load())
	}
	assertWeComMetrics(t, n, `sahara_notification_wecom_total{outcome="limited"} 1`, "sahara_notification_rate_delayed 1")
	*now = now.Add(time.Second)
	if err := n.Dispatch(ctx); err != nil || calls.Load() != 2 {
		t.Fatal("restart dispatch", err)
	}
	*now = now.Add(4 * time.Second)
	if err := n.Dispatch(ctx); err != nil || calls.Load() != 3 {
		t.Fatal("delayed retry", err)
	}
	if _, err := n.Store.DB.Exec("UPDATE notification_rate SET used=20 WHERE connector_id=?", WeComConnectorID); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(5 * time.Second)
	addWeComAlert(t, n, "rate-full")
	for range 2 {
		if err := n.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 || other.Load() != 2 {
		t.Fatal(calls.Load(), other.Load())
	}
	assertWeComMetrics(t, n, "sahara_notification_rate_delayed 1")
	*now = now.Add(time.Minute)
	if err := n.Dispatch(ctx); err != nil || calls.Load() != 4 {
		t.Fatal("minute reset", err)
	}
	n.PerMinute = 2
	if n.wecomLimit() != 2 {
		t.Fatal("lower site limit ignored")
	}
}
func TestWeComBusyAndCrash(t *testing.T) {
	ctx := t.Context()
	var calls atomic.Int32
	m, now, _ := receiveWeCom(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"errcode":-1}`)
	})
	addWeComAlert(t, m, "busy")
	for range 6 {
		if err := m.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Attempts != 4 || calls.Load() != 4 || jobs[0].Status != "dead_letter" {
		t.Fatal(jobs, err)
	}
	addWeComAlert(t, m, "interrupted")
	if _, err := m.Store.DB.Exec("UPDATE notification_deliveries SET status='sending',attempts=1,lease_until=0 WHERE event_id='interrupted'"); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil || calls.Load() != 4 {
		t.Fatal("repeated interrupted request", err)
	}
	var audited int
	if err := m.Store.DB.QueryRow("SELECT count(*) FROM audit WHERE action='notification_wecom_interrupted'").Scan(&audited); err != nil || audited != 1 {
		t.Fatal(audited, err)
	}
	assertWeComMetrics(t, m, `sahara_notification_wecom_total{outcome="busy"} 4`, `sahara_notification_wecom_total{outcome="receipt_unknown"} 1`, `sahara_notification_dead_letters_total{reason="lease_expired"} 1`)
}
