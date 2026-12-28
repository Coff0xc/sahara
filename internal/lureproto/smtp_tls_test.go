package lureproto

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/model"
	"github.com/Coff0xc/sahara/internal/sensor"
	"github.com/Coff0xc/sahara/internal/store"
	"github.com/Coff0xc/sahara/internal/testutil"
)

const smtpTestDomain = "review.invalid"

type smtpFixture struct {
	*Server
	db      *store.Store
	trust   *tls.Config
	rootPEM []byte
}

type smtpDeadlineRecorder struct {
	net.Conn
	firstSetAt time.Time
	deadlines  []time.Time
}

func (c *smtpDeadlineRecorder) SetDeadline(until time.Time) error {
	if len(c.deadlines) == 0 {
		c.firstSetAt = time.Now()
	}
	c.deadlines = append(c.deadlines, until)
	return c.Conn.SetDeadline(until)
}

func smtpTestCertificate(t *testing.T, rt *sensor.Runtime) (*tls.Certificate, *tls.Config, []byte) {
	t.Helper()
	ca, pair := testutil.FleetTLS(t, time.Now())
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	roots := x509.NewCertPool()
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		t.Fatal("invalid temporary TLS materials")
	}
	pair.Leaf = leaf
	// Unit-test the in-memory listener API. The app-level test reads
	// actual private files and verifies the chain before binding.
	rt.Config.SMTPPort = 2525
	rt.Config.SensorTLSCert, rt.Config.SensorTLSKey, rt.Config.SensorTLSCA = "leaf.pem", "leaf.key", "ca.pem"
	return &pair, &tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12}, ca
}

func startSMTPFixture(t *testing.T, timeout time.Duration) smtpFixture {
	t.Helper()
	rt, db := lureRuntime(t)
	pair, trust, ca := smtpTestCertificate(t, rt)
	rt.Config.SMTPStartTLS = true
	s, err := open(rt, Bind{SMTP: "127.0.0.1:0"}, pair)
	if err != nil {
		t.Fatal(err)
	}
	s.timeout = timeout
	done := make(chan error, 1)
	go func() { done <- s.Serve(t.Context()) }()
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	return smtpFixture{s, db, trust, ca}
}

func (s smtpFixture) totals(t *testing.T) (ProtocolStats, smtpUpgradeStats) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for s.Stats()["smtp"].Active != 0 && time.Now().Before(until) {
		time.Sleep(10 * time.Millisecond)
	}
	local := s.Report()
	p := local["listeners"].(map[string]ProtocolStats)["smtp"]
	upgrade := local["smtp_starttls"].(smtpUpgradeStats)
	if p.Active != 0 || upgrade.Started != upgrade.TLS12+upgrade.TLS13+upgrade.Failed || upgrade.AuthRefusals > p.Refused ||
		upgrade.Failed < upgrade.TimedOut || p.Recorded+p.Queued+p.RecordErrors != 0 {
		t.Fatalf("invalid or undrained SMTP counters %+v %+v", p, upgrade)
	}
	raw, err := json.Marshal(local)
	if err != nil || strings.Contains(string(raw), smtpTestDomain) || strings.Contains(string(raw), "127.0.0.1") {
		t.Fatal("unexpected SMTP health content")
	}
	h := model.ProtocolHealth{Version: 1, MCP: model.MCPHealth{Counters: map[string]uint64{}}, Services: s.ProtocolServices()}
	if !h.Valid() || !s.Runtime.Traffic.Snapshot().Valid("http") {
		t.Fatal("unexpected heartbeat counters")
	}
	var n int
	if err := s.db.DB.QueryRow("SELECT count(*) FROM events").Scan(&n); err != nil || n != 0 {
		t.Fatal("control exchanges must not create login evidence")
	}
	if pending, err := s.Runtime.Outbox.Pending(t.Context()); err != nil || pending != 0 {
		t.Fatal("unexpected control exchanges in the local queue")
	}
	return p, upgrade
}

func TestSMTPStartTLSOptIn(t *testing.T) {
	rt, _ := lureRuntime(t)
	pair, _, _ := smtpTestCertificate(t, rt)
	bind := Bind{SMTP: "127.0.0.1:0"}
	off, err := open(rt, bind, pair)
	if err != nil {
		t.Fatal(err)
	}
	defer off.Close()
	if off.smtpTLS != nil || off.Report()["smtp_starttls"] != nil {
		t.Fatal("Web certificate enabled SMTP upgrades implicitly")
	}
	rt.Config.SMTPStartTLS = true
	if s, err := Open(rt, bind); err == nil {
		s.Close()
		t.Fatal("configured listener silently fell back to plaintext")
	}
	if s, err := open(rt, Bind{FTP: "127.0.0.1:0"}, pair); err == nil {
		s.Close()
		t.Fatal("missing SMTP address")
	}
	if s, err := open(rt, bind, &tls.Certificate{}); err == nil {
		s.Close()
		t.Fatal("empty certificate")
	}
}

func TestSMTPStartTLSClient(t *testing.T) {
	s := startSMTPFixture(t, readDeadline)
	for _, v := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		conn := dial(t, s.Addr("smtp"))
		defer conn.Close()
		client, err := smtp.NewClient(conn, "127.0.0.1")
		if err != nil || client.Hello(smtpTestDomain) != nil {
			t.Fatal("SMTP greeting failed")
		}
		if ok, arg := client.Extension("STARTTLS"); !ok || arg != "" {
			t.Fatal("missing parameterless STARTTLS")
		}
		conf := s.trust.Clone()
		conf.MinVersion, conf.MaxVersion = v, v
		if err := client.StartTLS(conf); err != nil {
			t.Fatal("SMTP STARTTLS failed")
		}
		state, ok := client.TLSConnectionState()
		if !ok || state.Version != v || len(state.VerifiedChains) != 1 || state.DidResume {
			t.Fatal("expected a fresh authenticated TLS connection")
		}
		for _, name := range []string{"STARTTLS", "AUTH", "PIPELINING", "CHUNKING"} {
			if ok, _ := client.Extension(name); ok {
				t.Fatalf("unexpected %s after upgrade", name)
			}
		}
		if ok, _ := client.Extension("HELP"); !ok || client.Noop() != nil {
			t.Fatal("post-upgrade controls unavailable")
		}
		for _, fn := range []func(string) error{client.Mail, client.Rcpt} {
			var e *textproto.Error
			if !errors.As(fn("sample@"+smtpTestDomain), &e) || e.Code != 554 || strings.Contains(e.Msg, smtpTestDomain) {
				t.Fatal("unexpected envelope response")
			}
		}
		if client.Reset() != nil || client.Quit() != nil {
			t.Fatal("control exchange did not recover from refusal")
		}
	}
	p, u := s.totals(t)
	if p.Accepted != 2 || p.Commands != 16 || p.Refused != 4 || u != (smtpUpgradeStats{Started: 2, TLS12: 1, TLS13: 1}) {
		t.Fatalf("client statistics %+v %+v", p, u)
	}
}

func smtpReply(t *testing.T, client *textproto.Conn, command string, expected int) string {
	t.Helper()
	if command != "" {
		if err := client.PrintfLine("%s", command); err != nil {
			t.Fatal("SMTP control write failed")
		}
	}
	code, text, err := client.ReadResponse(0)
	if err != nil || code != expected || strings.Contains(text, smtpTestDomain) {
		t.Fatalf("SMTP status %d expected %d", code, expected)
	}
	return text
}

func (s smtpFixture) dialog(t *testing.T, encrypted bool) (net.Conn, *textproto.Conn) {
	t.Helper()
	conn := dial(t, s.Addr("smtp"))
	t.Cleanup(func() { _ = conn.Close() })
	client := textproto.NewConn(conn)
	smtpReply(t, client, "", 220)
	if !encrypted {
		return conn, client
	}
	smtpReply(t, client, "EHLO "+smtpTestDomain, 250)
	smtpReply(t, client, "STARTTLS", 220)
	secure := tls.Client(conn, s.trust.Clone())
	if err := secure.HandshakeContext(t.Context()); err != nil {
		t.Fatal("failed to secure test dialogue")
	}
	return secure, textproto.NewConn(secure)
}

func TestSMTPStartTLSSequence(t *testing.T) {
	s := startSMTPFixture(t, readDeadline)
	conn, plain := s.dialog(t, false)
	smtpReply(t, plain, "STARTTLS", 503)
	smtpReply(t, plain, "HELO "+smtpTestDomain, 250)
	smtpReply(t, plain, "STARTTLS", 503)
	offer := smtpReply(t, plain, "EHLO "+smtpTestDomain, 250)
	if strings.Count(offer, "STARTTLS") != 1 || strings.Contains(offer, "AUTH") {
		t.Fatal("wrong EHLO extensions")
	}
	smtpReply(t, plain, "STARTTLS invalid", 501)
	smtpReply(t, plain, "STARTTLS ", 501)
	smtpReply(t, plain, "sTaRtTlS", 220)
	secure := tls.Client(conn, s.trust.Clone())
	if err := secure.HandshakeContext(t.Context()); err != nil {
		t.Fatal("failed to secure test dialogue")
	}
	inner := textproto.NewConn(secure)
	// No second banner. A valid plaintext greeting cannot authorize even the
	// bounded, refused envelope operation after the TLS step.
	smtpReply(t, inner, "MAIL FROM:<>", 503)
	if strings.Contains(smtpReply(t, inner, "EHLO "+smtpTestDomain, 250), "STARTTLS") ||
		strings.Contains(smtpReply(t, inner, "HELP", 214), "STARTTLS") {
		t.Fatal("TLS advertised inside TLS")
	}
	smtpReply(t, inner, "STARTTLS", 503)
	smtpReply(t, inner, "MAIL FROM:<>", 554)
	smtpReply(t, inner, "NOOP", 250)
	smtpReply(t, inner, "QUIT", 221)
	expectClosed(t, secure)
	p, u := s.totals(t)
	if u.Started != 1 || p.Refused != 7 {
		t.Fatalf("sequence statistics %+v %+v", p, u)
	}
}

func TestSMTPStartTLSRefusals(t *testing.T) {
	s := startSMTPFixture(t, readDeadline)
	for _, encrypted := range []bool{false, true} {
		for _, step := range []struct {
			command string
			status  int
		}{{"AUTH", 502}, {"DATA", 554}, {"BDAT 0 LAST", 554}} {
			conn, client := s.dialog(t, encrypted)
			smtpReply(t, client, "EHLO "+smtpTestDomain, 250)
			smtpReply(t, client, step.command, step.status)
			expectClosed(t, conn)
		}
	}
	p, u := s.totals(t)
	if p.Refused != 6 || u.Started != 3 || u.AuthRefusals != 2 || p.Commands != 18 {
		t.Fatalf("refusal statistics %+v %+v", p, u)
	}
}

func TestSMTPStartTLSLimits(t *testing.T) {
	s := startSMTPFixture(t, readDeadline)
	conn, client := s.dialog(t, true)
	for range maxCommands - 2 {
		smtpReply(t, client, "NOOP", 250)
	}
	expectClosed(t, conn)
	conn, client = s.dialog(t, false)
	smtpReply(t, client, "EHLO "+smtpTestDomain, 250)
	for range maxCommands - 2 {
		smtpReply(t, client, "NOOP", 250)
	}
	smtpReply(t, client, "STARTTLS", 454)
	expectClosed(t, conn)
	conn, client = s.dialog(t, true)
	smtpReply(t, client, strings.Repeat("x", maxLine), 500)
	expectClosed(t, conn)
	p, u := s.totals(t)
	if p.Limited != 2 || p.Commands != 2*maxCommands+2 || p.Malformed != 1 || u.Started != 2 {
		t.Fatalf("budget statistics %+v %+v", p, u)
	}
	t.Run("restore_session_deadline", func(t *testing.T) {
		rt, _ := lureRuntime(t)
		pair, trust, _ := smtpTestCertificate(t, rt)
		server := &Server{Runtime: rt, smtpTLS: &tls.Config{Certificates: []tls.Certificate{*pair}, MinVersion: tls.VersionTLS12, MaxVersion: tls.VersionTLS13, SessionTicketsDisabled: true}}
		front, back := net.Pipe()
		defer front.Close()
		defer back.Close()
		ctx, cancel := context.WithTimeout(t.Context(), readDeadline)
		defer cancel()
		until, _ := ctx.Deadline()
		observed := &smtpDeadlineRecorder{Conn: back}
		dialogue := &session{server: server, conn: observed, ctx: ctx, kind: "smtp"}
		done := make(chan error, 1)
		go func() {
			_, err := dialogue.smtpHandshake()
			done <- err
		}()
		if err := tls.Client(front, trust).HandshakeContext(ctx); err != nil {
			t.Fatal("temporary TLS handshake failed")
		}
		if err := <-done; err != nil {
			t.Fatal("temporary server TLS handshake failed", err)
		}
		if len(observed.deadlines) < 2 || !observed.deadlines[0].Before(until) ||
			!observed.deadlines[0].After(observed.firstSetAt) || observed.deadlines[0].Sub(observed.firstSetAt) > smtpHandshakeTimeout ||
			!observed.deadlines[len(observed.deadlines)-1].Equal(until) {
			t.Fatal("handshake did not restore the original socket deadline")
		}
	})
}

func TestSMTPStartTLSFailureAndTimeout(t *testing.T) {
	s := startSMTPFixture(t, readDeadline)
	untrusted, plain := s.dialog(t, false)
	smtpReply(t, plain, "EHLO "+smtpTestDomain, 250)
	smtpReply(t, plain, "STARTTLS", 220)
	other := s.trust.Clone()
	other.RootCAs = x509.NewCertPool()
	var unknown x509.UnknownAuthorityError
	if !errors.As(tls.Client(untrusted, other).HandshakeContext(t.Context()), &unknown) {
		t.Fatal("untrusted issuer accepted")
	}
	_ = untrusted.Close()
	conn, plain := s.dialog(t, false)
	smtpReply(t, plain, "EHLO "+smtpTestDomain, 250)
	smtpReply(t, plain, "STARTTLS", 220)
	// Let the TLS-only handshake expire before the 8-second connection cap.
	_ = conn.SetReadDeadline(time.Now().Add(smtpHandshakeTimeout + 2*time.Second))
	var ne net.Error
	if n, err := conn.Read(make([]byte, 1)); n != 0 || err == nil || errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("unexpected control response to incomplete handshake")
	}
	p, u := s.totals(t)
	if p.TimedOut != 1 || u.TimedOut != 1 || u.Failed != 2 || u.Started != 2 || p.Commands != 4 {
		t.Fatalf("failed handshake statistics %+v %+v", p, u)
	}
	secure, client := s.dialog(t, true)
	smtpReply(t, client, "EHLO "+smtpTestDomain, 250)
	smtpReply(t, client, "QUIT", 221)
	expectClosed(t, secure)
	_, u = s.totals(t)
	if u.Started != 3 || u.Failed != 2 {
		t.Fatal("listener did not recover")
	}
}

func TestSMTPStartTLSBufferedBoundary(t *testing.T) {
	rt, _ := lureRuntime(t)
	pair, _, _ := smtpTestCertificate(t, rt)
	s := &Server{Runtime: rt, stats: map[string]*ProtocolStats{"smtp": {}}, smtpTLS: &tls.Config{Certificates: []tls.Certificate{*pair}, MinVersion: tls.VersionTLS12}}
	// net.Pipe delivers both lines to one read deterministically. The server
	// must not start TLS or process a buffered plaintext NOOP as a new command.
	front, back := net.Pipe()
	defer front.Close()
	defer back.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	until, _ := ctx.Deadline()
	_ = front.SetDeadline(until)
	_ = back.SetDeadline(until)
	c := &session{server: s, conn: back, ctx: ctx, kind: "smtp"}
	done := make(chan error, 1)
	go func() {
		done <- c.serveSMTP()
		_ = back.Close()
	}()
	raw := textproto.NewConn(front)
	smtpReply(t, raw, "", 220)
	smtpReply(t, raw, "EHLO "+smtpTestDomain, 250)
	send(t, front, "STARTTLS\r\nNOOP\r\n")
	smtpReply(t, raw, "", 503)
	expectClosed(t, front)
	if err := <-done; err != nil {
		t.Fatal("unexpected SMTP command processing")
	}
	if p := s.Stats()["smtp"]; p.Commands != 2 || p.Refused != 1 || s.smtpUpgrades.Started != 0 {
		t.Fatal("unexpected buffered command at the transport boundary")
	}
}

func TestSMTPStartTLSPauseAndStop(t *testing.T) {
	s := startSMTPFixture(t, readDeadline)
	idle, pending := s.dialog(t, false)
	smtpReply(t, pending, "EHLO "+smtpTestDomain, 250)
	secure, client := s.dialog(t, true)
	smtpReply(t, client, "EHLO "+smtpTestDomain, 250)
	smtpReply(t, pending, "STARTTLS", 220)
	if _, _, err := s.db.ChangePolicy(t.Context(), model.PolicyChange{ExpectedVersion: 2, Mode: "paused", TTLSeconds: 900}, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Runtime.Synchronize(t.Context()); err != nil {
		t.Fatal("pause not available")
	}
	send(t, secure, "NOOP\r\n")
	expectClosed(t, secure)
	// Wait for the handler to classify the policy stop before canceling the
	// parent. Shutdown alone is intentionally not classified as a rejection.
	until := time.Now().Add(2 * time.Second)
	for s.Stats()["smtp"].Rejected == 0 && time.Now().Before(until) {
		time.Sleep(5 * time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, idle)
	p := s.Stats()["smtp"]
	if p.Active != 0 || p.Rejected < 1 || p.Commands != 5 {
		t.Fatalf("pause did not close the active dialogue: %+v", p)
	}
}
