package controlclient

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/testutil"
)

func TestFleetPinnedClient(t *testing.T) {
	now := time.Now()
	ca, pair := testutil.FleetTLS(t, now)
	other, _ := testutil.FleetTLS(t, now)
	stale, _ := testutil.FleetTLS(t, now.Add(-72*time.Hour))
	var received atomic.Int32
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-test-only" {
			t.Error("device auth missing")
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	target.TLS = &tls.Config{Certificates: []tls.Certificate{pair}}
	target.StartTLS()
	defer target.Close()
	cfg := config.Defaults()
	cfg.ControlURL = target.URL
	cfg.ControlPinnedCA = ca
	cfg.SensorToken = "synthetic-test-only"
	client, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	tr := client.Transport.(*http.Transport)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) || !pool.Equal(tr.TLSClientConfig.RootCAs) || tr.Proxy != nil || tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("not exclusively pinned")
	}
	if _, err := Do(t.Context(), cfg, client, "GET", "/local", nil, 512); err != nil || received.Load() != 1 {
		t.Fatal("pinned TLS", err)
	}
	invalid := cfg
	invalid.ControlPinnedCA = other
	wrong, err := New(invalid)
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.CloseIdleConnections()
	if _, err := Do(t.Context(), invalid, wrong, "GET", "/local", nil, 512); err == nil || received.Load() != 1 {
		t.Fatal("untrusted listener received device data")
	}
	for _, mutate := range []func(*config.Config){
		func(c *config.Config) { c.ControlPinnedCA = []byte{} },
		func(c *config.Config) { c.ControlPinnedCA = append(append([]byte{}, ca...), other...) },
		func(c *config.Config) { c.ControlPinnedCA = stale },
		func(c *config.Config) { c.ControlURL = "http://127.0.0.1" },
		func(c *config.Config) { c.ControlURL += "/extra" },
		func(c *config.Config) { c.ControlCA = "another.pem" },
		func(c *config.Config) { c.ControlAllowHTTP = true },
	} {
		bad := cfg
		mutate(&bad)
		if _, err := New(bad); err == nil {
			t.Fatal("invalid pin combination accepted")
		}
	}
}
