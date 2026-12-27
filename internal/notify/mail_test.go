package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/mail"
	"net/textproto"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/google/uuid"
)

const sampleMail = `{"domain":"sample.invalid","relay":"relay.sample.invalid","from":"alert@sample.invalid","to":"duty@sample.invalid","max_per_minute":1,"username":"synthetic-account","password":"synthetic-test-only"}`

func mailFile(t *testing.T, data string) string {
	t.Helper()
	dir, err := privatefile.MkdirTemp(t.TempDir(), "mail")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "fixture.mail.json")
	if err := privatefile.WriteExclusive(path, []byte(data)); err != nil {
		t.Fatal(err)
	}
	return path
}

func mailRequest(m *Manager) Input {
	p := examplePolicy()
	p.Template = "email"
	p.WindowSeconds = 0
	return Input{Label: "Synthetic", MailProfile: m.MailStatus().Fingerprint, Policy: &p}
}

func TestNotificationMailProfile(t *testing.T) {
	ctx := t.Context()
	m, db := fixture(t)
	if m.MailStatus().Configured || m.ConfigureMail(ctx, "") != nil {
		t.Fatal("default mail enabled")
	}
	for _, data := range []string{
		"", "{}", sampleMail + "{}", sampleMail[:len(sampleMail)-1] + `,"to":"extra@sample.invalid"}`,
		sampleMail[:len(sampleMail)-1] + `,"unknown":0}`,
		strings.Replace(sampleMail, "relay.sample.invalid", "relay.onesample.invalid", 1),
		strings.Replace(sampleMail, "relay.sample.invalid", "127.0.0.1", 1),
		strings.Replace(sampleMail, "relay.sample.invalid", "relay.sample.invalid:25", 1),
		strings.Replace(sampleMail, "duty@", "duty@sample.invalid,duty@", 1),
		strings.Replace(sampleMail, "duty@", "duty\\r\\nBcc: extra@", 1),
		strings.Replace(sampleMail, "duty@", "alert@", 1),
		strings.Replace(sampleMail, "duty@sample.invalid", "duty@other.invalid", 1),
		strings.Replace(sampleMail, "minute\":1", "minute\":61", 1),
		strings.Replace(sampleMail, "minute\":1", "minute\":1.5", 1),
		strings.Replace(sampleMail, "\"relay\"", "\"Relay\"", 1),
		strings.Replace(sampleMail, `,"username":"synthetic-account"`, "", 1),
		strings.Replace(sampleMail, "synthetic-account", "bad\\u0000", 1),
	} {
		if _, err := parseMailProfile([]byte(data), db.AuditKey); !errors.Is(err, ErrMailSettings) {
			t.Fatal("accepted malformed profile")
		}
	}
	for _, path := range []string{"relative.mail.json", filepath.Join(t.TempDir(), "missing.mail.json"), mailFile(t, strings.Repeat(" ", 16385)), mailFile(t, "synthetic-test-only")} {
		if err := m.ConfigureMail(ctx, path); err != ErrMailSettings {
			t.Fatal("invalid file or non-static error")
		}
	}
	file := mailFile(t, sampleMail)
	if err := m.ConfigureMail(ctx, file); err != nil {
		t.Fatal(err)
	}
	in := mailRequest(m)
	out, err := PreviewPolicy(*in.Policy, time.Now())
	if err != nil || !bytes.Contains(out.Samples[1].Body, []byte(mailSubject)) {
		t.Fatal("email preview", err)
	}
	if _, err := m.Save(ctx, uuid.NewString(), in); !errors.Is(err, store.ErrNotificationPolicy) {
		t.Fatal("multiple connectors accepted", err)
	}
	for _, bad := range []Input{
		{Label: "sample", URL: "https://sample.invalid", Policy: in.Policy, MailProfile: in.MailProfile},
		{Label: "sample", Secret: "synthetic", Policy: in.Policy, MailProfile: in.MailProfile},
		{Label: "sample", Policy: in.Policy, MailProfile: strings.Repeat("0", 64)},
		{Label: "sample", URL: "https://sample.invalid", Secret: strings.Repeat("a", 48)},
	} {
		if _, err := m.Save(ctx, MailConnectorID, bad); err == nil {
			t.Fatal("arbitrary route accepted")
		}
	}
	if _, err := m.Save(ctx, MailConnectorID, in); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(ctx, MailConnectorID, "approve", 1); err != nil {
		t.Fatal(err)
	}
	if err := db.EnqueueNotification(ctx, "mail-1", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	changed := mailFile(t, strings.Replace(sampleMail, "duty@", "other@", 1))
	n, err := New(db, "")
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	if err = n.ConfigureMail(ctx, changed); err != nil {
		t.Fatal(err)
	}
	jobs, err := n.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "canceled" {
		t.Fatal("stale queue not canceled", jobs, err)
	}
	in.ExpectedVersion = 3
	if _, err = n.Save(ctx, MailConnectorID, in); !errors.Is(err, store.ErrStateConflict) {
		t.Fatal("stale form", err)
	}
	in.MailProfile = n.MailStatus().Fingerprint
	if _, err = n.Save(ctx, MailConnectorID, in); err != nil {
		t.Fatal(err)
	}
	if err = n.ConfigureMail(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if err = n.Transition(ctx, MailConnectorID, "approve", 4); !errors.Is(err, store.ErrStateConflict) {
		t.Fatal("approved after removal", err)
	}
	var revoked int
	if err = db.DB.QueryRow("SELECT count(*) FROM audit WHERE action='connector_mail_profile_changed'").Scan(&revoked); err != nil || revoked != 2 {
		t.Fatal("revoke audit", revoked, err)
	}
}

type testRelay struct {
	addr     string
	trust    *x509.CertPool
	messages chan []byte
	calls    atomic.Int32
}

// Every socket is redirected to this synthetic, isolated listener. The
// relay checks protocol order and never stores AUTH input or logs replies.
func startTestRelay(t *testing.T, modes ...string) *testRelay {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(7), DNSNames: []string{"relay.sample.invalid"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := &testRelay{addr: listener.Addr().String(), trust: x509.NewCertPool(), messages: make(chan []byte, len(modes))}
	r.trust.AddCert(leaf)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, mode := range modes {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
			r.serve(t, conn, tlsConfig, mode)
			conn.Close()
		}
	}()
	t.Cleanup(func() { listener.Close(); <-done })
	return r
}

func (r *testRelay) bind(m *Manager) {
	m.mailRoots = r.trust
	m.mailDial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		r.calls.Add(1)
		if network != "tcp" || addr != "relay.sample.invalid:465" {
			return nil, errors.New("unexpected relay")
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", r.addr)
	}
}

func (r *testRelay) serve(t *testing.T, raw net.Conn, cfg *tls.Config, mode string) {
	if mode == "plaintext" {
		_, _ = io.WriteString(raw, "220 not TLS\r\n")
		return
	}
	c := tls.Server(raw, cfg)
	if err := c.Handshake(); err != nil {
		if mode != "untrusted" {
			t.Error("test TLS handshake")
		}
		return
	}
	defer c.Close()
	reader := textproto.NewReader(bufio.NewReader(c))
	say := func(s string) { _, _ = io.WriteString(c, s+"\r\n") }
	expect := func(prefix string) bool {
		line, err := reader.ReadLine()
		if err != nil || !strings.HasPrefix(line, prefix) {
			t.Error("SMTP order", prefix)
			return false
		}
		return true
	}
	say("220 sample.invalid")
	if !expect("EHLO sahara.invalid") {
		return
	}
	if mode == "noauth" {
		say("250 noauth")
		return
	}
	say("250-sample.invalid\r\n250 AUTH PLAIN")
	if !expect("AUTH PLAIN ") {
		return
	}
	if mode == "auth" {
		say("535 synthetic-reply-private")
		return
	}
	say("235 accepted")
	if !expect("MAIL FROM:<alert@sample.invalid>") {
		return
	}
	say("250 sender ok")
	if !expect("RCPT TO:<duty@sample.invalid>") {
		return
	}
	if mode == "bounce" {
		say("550 synthetic-reply-private")
		return
	}
	say("250 rcpt ok")
	if !expect("DATA") {
		return
	}
	say("354 end with dot")
	message, err := reader.ReadDotBytes()
	if err != nil {
		t.Error("message missing")
		return
	}
	r.messages <- message
	switch mode {
	case "lost":
		return
	case "temporary":
		say("451 synthetic-reply-private")
	case "reject":
		say("554 synthetic-reply-private")
	default:
		say("250 relay accepted")
		if expect("QUIT") {
			say("221 bye")
		}
	}
}

func activateMail(t *testing.T, m *Manager, r *testRelay) string {
	t.Helper()
	ctx := t.Context()
	r.bind(m)
	file := mailFile(t, sampleMail)
	if err := m.ConfigureMail(ctx, file); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Save(ctx, MailConnectorID, mailRequest(m)); err != nil {
		t.Fatal(err)
	}
	if err := m.Transition(ctx, MailConnectorID, "approve", 1); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestNotificationMailSMTPReceipts(t *testing.T) {
	for _, tc := range []struct{ mode, reason, status string }{
		{"bounce", "smtp_recipient_rejected", "dead_letter"},
		{"reject", "smtp_rejected", "dead_letter"},
		{"auth", "smtp_auth", "dead_letter"},
		{"noauth", "smtp_auth", "dead_letter"},
		{"lost", "smtp_receipt_unknown", "dead_letter"},
		{"untrusted", "smtp_certificate", "dead_letter"},
		{"plaintext", "smtp_tls", "pending"},
		{"temporary", "smtp_temporary", "pending"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx := t.Context()
			m, db := fixture(t)
			r := startTestRelay(t, tc.mode)
			activateMail(t, m, r)
			if tc.mode == "untrusted" {
				m.mailRoots = x509.NewCertPool()
			}
			if err := db.EnqueueNotification(ctx, "mail-1", "alert.raised", map[string]any{"severity": "high"}); err != nil {
				t.Fatal(err)
			}
			if err := m.Dispatch(ctx); err != nil {
				t.Fatal(err)
			}
			jobs, err := m.Deliveries(ctx)
			if err != nil || len(jobs) != 1 || jobs[0].Status != tc.status || jobs[0].ErrorClass != tc.reason || jobs[0].Attempts != 1 {
				t.Fatal("SMTP classification", jobs, err)
			}
			checkMailPrivacy(t, m)
		})
	}
}

func checkMailPrivacy(t *testing.T, m *Manager) {
	t.Helper()
	var record string
	if err := m.Store.DB.QueryRow(`SELECT (SELECT group_concat(detail) FROM audit) || (SELECT url||secret FROM connectors WHERE id=?)`, MailConnectorID).Scan(&record); err != nil {
		t.Fatal(err)
	}
	items, err := m.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal([]any{items, m.MailStatus()})
	for _, secret := range []string{"synthetic-reply-private", "duty@", "alert@", "synthetic-account", "synthetic-test-only", "relay.sample.invalid"} {
		if strings.Contains(record+string(raw), secret) {
			t.Fatal("private setting, address or reply exposed")
		}
	}
	if ok, err := m.Store.VerifyAudit(t.Context()); err != nil || !ok {
		t.Fatal("audit chain", err)
	}
}

func TestNotificationMailRestartRateRetryAndCorrection(t *testing.T) {
	ctx := t.Context()
	m, db := fixture(t)
	r := startTestRelay(t, "temporary", "ok", "ok")
	file := activateMail(t, m, r)
	if err := db.EnqueueNotification(ctx, "synthetic-private-id", "agent.assessment", map[string]any{"risk": 82, "node_id": "synthetic-private-node", "decision": "synthetic-private-decision"}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Minute).Add(time.Minute)
	m.now = func() time.Time { return now }
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	n, err := New(db, "")
	if err != nil {
		t.Fatal(err)
	}
	defer n.Close()
	r.bind(n)
	if err = n.ConfigureMail(ctx, file); err != nil {
		t.Fatal(err)
	}
	now = now.Add(20 * time.Second)
	n.now = func() time.Time { return now }
	if err = n.Dispatch(ctx); err != nil || r.calls.Load() != 1 {
		t.Fatal("rate reset after restart", err)
	}
	metrics, err := n.MetricLines(ctx)
	if err != nil || !strings.Contains(strings.Join(metrics, "\n"), "sahara_notification_rate_delayed 1") {
		t.Fatal("rate metric", err)
	}
	now = now.Add(time.Minute)
	if err = n.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := n.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].Status != "delivered" || jobs[0].Attempts != 2 || len(r.messages) != 2 {
		t.Fatal("retry status", jobs, err)
	}
	first, second := <-r.messages, <-r.messages
	if !bytes.Equal(first, second) {
		t.Fatal("message or Message-ID changed on retry")
	}
	read := func(raw []byte) string {
		msg, err := mail.ReadMessage(bytes.NewReader(raw))
		if err != nil || msg.Header.Get("Subject") != mailSubject || msg.Header.Get("Message-ID") == "" || msg.Header.Get("To") != "duty@sample.invalid" {
			t.Fatal("invalid message", err)
		}
		text, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, msg.Body))
		if err != nil || strings.Contains(string(text), "synthetic-private") || !strings.Contains(string(text), reference("synthetic-private-id")) {
			t.Fatal("mail privacy", err)
		}
		return string(text)
	}
	if !strings.Contains(read(first), "82/100") {
		t.Fatal("missing score")
	}
	if err = n.ChangeDelivery(ctx, jobs[0].ID, "cancel", false); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	if err = n.Dispatch(ctx); err != nil || len(r.messages) != 1 || !strings.Contains(read(<-r.messages), "撤回通知") {
		t.Fatal("correction", err)
	}
	items, err := n.List(ctx)
	if err != nil || len(items) != 1 || items[0].Outcomes["mail_accepted"] != 2 || items[0].Outcomes["mail_temporary"] != 1 {
		t.Fatal("mail outcomes", err)
	}
	metrics, err = n.MetricLines(ctx)
	if err != nil || !strings.Contains(strings.Join(metrics, "\n"), `sahara_notification_email_total{outcome="accepted"} 2`) {
		t.Fatal("metrics", err)
	}
	checkMailPrivacy(t, n)
}

func TestNotificationMailInterruptedNeedsReplayAndRetriesAreBounded(t *testing.T) {
	ctx := t.Context()
	m, db := fixture(t)
	r := startTestRelay(t, "ok")
	activateMail(t, m, r)
	if err := db.EnqueueNotification(ctx, "interrupted", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DB.Exec(`UPDATE notification_deliveries SET status='sending',attempts=1,lease_until=1 WHERE event_id='interrupted'`); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := m.Deliveries(ctx)
	if err != nil || len(jobs) != 1 || jobs[0].ErrorClass != "smtp_receipt_unknown" || jobs[0].Status != "dead_letter" || r.calls.Load() != 0 {
		t.Fatal("stale mail lease retried", err)
	}
	if err := m.ChangeDelivery(ctx, jobs[0].ID, "replay", false); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil || r.calls.Load() != 0 {
		t.Fatal("sent before replay approval", err)
	}
	if err := m.ChangeDelivery(ctx, jobs[0].ID, "replay", true); err != nil {
		t.Fatal(err)
	}
	if err := m.Dispatch(ctx); err != nil || r.calls.Load() != 1 {
		t.Fatal("approved replay failed", err)
	}
	if err := db.EnqueueNotification(ctx, "temporary", "alert.raised", map[string]any{"severity": "high"}); err != nil {
		t.Fatal(err)
	}
	var attempts int
	m.mailDial = func(context.Context, string, string) (net.Conn, error) {
		attempts++
		return nil, errors.New("synthetic-reply-private")
	}
	now := time.Now()
	m.now = func() time.Time { return now }
	for i := 0; i < 10; i++ {
		now = now.Add(time.Hour)
		if err := m.Dispatch(ctx); err != nil {
			t.Fatal(err)
		}
	}
	jobs, err = m.Deliveries(ctx, "dead_letter")
	if err != nil || attempts != 8 || len(jobs) != 1 || jobs[0].Attempts != 8 || jobs[0].ErrorClass != "smtp_transport" {
		t.Fatal("unbounded retry", jobs, attempts, err)
	}
	checkMailPrivacy(t, m)
}
