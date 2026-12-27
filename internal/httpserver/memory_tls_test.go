package httpserver

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/testutil"
	"github.com/Coff0xc/sahara/internal/traffic"
)

func TestRunTLSMemoryPair(t *testing.T) {
	raw, certificate := testutil.FleetTLS(t, time.Now())
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(raw) {
		t.Fatal("fixture root")
	}
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	ready := make(chan struct{})
	cfg := Defaults(addr)
	cfg.TLSCertificate = &certificate
	cfg.Traffic = &traffic.Meter{}
	cfg.OnListening = func(b bool) {
		if b {
			close(ready)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	var accepted atomic.Int32
	go func() {
		done <- Run(ctx, cfg, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.TLS == nil {
				t.Error("unexpected plaintext request")
			}
			accepted.Add(1)
			w.WriteHeader(http.StatusNoContent)
		}))
	}()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("TLS shutdown timeout")
		}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTPS listener not ready")
	}
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		tr := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: version, MaxVersion: version}, ForceAttemptHTTP2: version == tls.VersionTLS13}
		client := &http.Client{Transport: tr, Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Get("https://" + addr + "/")
		if err != nil {
			t.Fatal("local TLS request failed")
		}
		res.Body.Close()
		client.CloseIdleConnections()
		if res.TLS == nil || res.TLS.Version != version || res.StatusCode != http.StatusNoContent {
			t.Fatal("incorrect TLS response")
		}
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	if res, err := client.Get("http://" + addr + "/"); err == nil {
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Fatal("plaintext reached the HTTPS handler")
		}
	}
	if accepted.Load() != 2 {
		t.Fatal("unexpected request admitted")
	}
	stats := cfg.Traffic.Snapshot()
	if !stats.Valid("http") || len(stats) != 1 || stats[0].TLS12 != 1 || stats[0].TLS13 != 1 {
		t.Fatal("missing TLS counters")
	}
}

func TestRunRejectsAmbiguousTLSBeforeListening(t *testing.T) {
	_, good := testutil.FleetTLS(t, time.Now())
	for _, pair := range []*tls.Certificate{{}, {Certificate: good.Certificate}, {PrivateKey: good.PrivateKey}, &good} {
		cfg := Defaults("127.0.0.1:0")
		cfg.TLSCertificate = pair
		if pair == &good {
			cfg.TLSCert, cfg.TLSKey = "fake-cert.pem", "fake-key.pem"
		}
		cfg.OnListening = func(bool) { t.Error("listener opened before TLS validation") }
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		err := Run(ctx, cfg, http.NotFoundHandler())
		cancel()
		if err == nil {
			t.Fatal("bad TLS configuration accepted")
		}
	}
}
