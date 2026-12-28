package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http/httptest"
	"net/smtp"
	"os"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/control"
	"github.com/Coff0xc/sahara/internal/model"
)

// Both listeners must present the same preflighted certificate. No client
// certificates, host trust store, external mail server or messages are used.
func TestSMTPStartTLSSensorLoopback(t *testing.T) {
	root, site := testLocalSite(t)
	center, err := site.roleConfig(root, "control")
	if err != nil {
		t.Fatal("control fixture")
	}
	hub, err := control.New(t.Context(), center)
	if err != nil {
		t.Fatal("control unavailable")
	}
	defer hub.Close()
	policy, err := hub.Store.Policy(t.Context(), "")
	if err != nil {
		t.Fatal("synthetic policy unavailable")
	}
	if _, ok, err := hub.Store.ChangePolicy(t.Context(), model.PolicyChange{
		ExpectedVersion: policy.Version, Mode: "observe", TTLSeconds: 900,
	}, ""); err != nil || !ok {
		t.Fatal("synthetic policy not enabled")
	}
	hubHTTP := httptest.NewServer(hub.Handler)
	defer hubHTTP.Close()
	cfg, err := site.roleConfig(root, "sensor")
	if err != nil {
		t.Fatal("sensor fixture")
	}
	cfg.StateDir, cfg.ControlURL = testPrivateParent(t), hubHTTP.URL
	pki := isolatedSensorPair(t, time.Now(), nil)
	cfg.SensorTLSCert, cfg.SensorTLSKey, cfg.SensorTLSCA = pki.SensorTLSCert, pki.SensorTLSKey, pki.SensorTLSCA
	cfg.SMTPStartTLS = true
	webPort, smtpPort := wizardPort(t), wizardPort(t)
	webAddr, smtpAddr := webPort.Addr().String(), smtpPort.Addr().String()
	cfg.HTTPPort = webPort.Addr().(*net.TCPAddr).Port
	cfg.SMTPPort = smtpPort.Addr().(*net.TCPAddr).Port
	if cfg.Validate() != nil || cfg.RequireSecrets("sensor") != nil {
		t.Fatal("invalid synthetic SMTP configuration")
	}
	roots, err := sensorTLSRoots(cfg.SensorTLSCA)
	if err != nil {
		t.Fatal("test trust root unavailable")
	}
	// With a foreign issuer the process must stop in preflight, even when
	// neither configured socket is available yet.
	invalid := cfg
	invalid.SensorTLSCA = isolatedSensorPair(t, time.Now(), nil).SensorTLSCA
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := serveSensor(ctx, invalid, webAddr); err != errSensorTLSCert {
		t.Fatal("foreign issuer not rejected before binding")
	}
	_ = webPort.Close()
	_ = smtpPort.Close()
	client, stop := runSensorTLSFixture(t, cfg, webAddr)
	defer stop()
	if os.Rename(cfg.SensorTLSKey, cfg.SensorTLSKey+".retired") != nil {
		t.Fatal("could not isolate the synthetic server key")
	}
	raw, err := net.DialTimeout("tcp4", smtpAddr, 3*time.Second)
	if err != nil {
		t.Fatal("SMTP listener unavailable")
	}
	defer raw.Close()
	if raw.SetDeadline(time.Now().Add(8*time.Second)) != nil {
		t.Fatal("test deadline unavailable")
	}
	mail, err := smtp.NewClient(raw, "127.0.0.1")
	if err != nil || mail.Hello("review.invalid") != nil {
		t.Fatal("synthetic SMTP session unavailable")
	}
	if ok, _ := mail.Extension("STARTTLS"); !ok {
		t.Fatal("missing STARTTLS offer")
	}
	if mail.StartTLS(&tls.Config{ServerName: "127.0.0.1", RootCAs: roots, MinVersion: tls.VersionTLS12}) != nil {
		t.Fatal("sensor STARTTLS negotiation failed")
	}
	state, ok := mail.TLSConnectionState()
	if !ok || len(state.VerifiedChains) != 1 || len(state.PeerCertificates) != 2 {
		t.Fatal("unexpected SMTP certificate chain")
	}
	if ok, _ := mail.Extension("STARTTLS"); ok || mail.Noop() != nil || mail.Reset() != nil || mail.Quit() != nil {
		t.Fatal("unexpected SMTP controls")
	}
	resp, err := client.Get("https://" + webAddr + "/_sensor/healthz")
	if err != nil {
		t.Fatal("HTTPS unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.TLS == nil || len(resp.TLS.VerifiedChains) != 1 ||
		len(resp.TLS.PeerCertificates) != 2 || !bytes.Equal(state.PeerCertificates[0].Raw, resp.TLS.PeerCertificates[0].Raw) {
		t.Fatal("expected identical preloaded certificates")
	}
	var report struct {
		Lures struct {
			Upgrades  map[string]uint64                                               `json:"smtp_starttls"`
			Listeners map[string]struct{ Recorded, Refused, Queued, Commands uint64 } `json:"listeners"`
		} `json:"lure_protocols"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(body) > 65536 || json.Unmarshal(body, &report) != nil {
		t.Fatal("invalid health report")
	}
	upgrade, counts := report.Lures.Upgrades, report.Lures.Listeners["smtp"]
	if len(upgrade) != 6 || upgrade["started"] != 1 || upgrade["tls12"]+upgrade["tls13"] != 1 ||
		upgrade["failed"] != 0 || counts.Commands != 6 || counts.Recorded+counts.Queued+counts.Refused != 0 {
		t.Fatal("incorrect aggregate health")
	}
	stop()
	var n int
	if hub.Store.DB.QueryRow("SELECT count(*) FROM events").Scan(&n) != nil || n != 0 {
		t.Fatal("SMTP control dialogue persisted an event")
	}
}
