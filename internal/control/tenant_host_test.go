package control

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/google/uuid"
)

func TestSharedTenantCenterTLSHostIsolation(t *testing.T) {
	makeTenant := func(name string, serial int64) (TenantConfig, *x509.Certificate) {
		t.Helper()
		cfg := config.Defaults()
		cfg.StateDir = filepath.Join(t.TempDir(), "private")
		if err := privatefile.Mkdir(cfg.StateDir); err != nil {
			t.Fatal(err)
		}
		cfg.EnterpriseSite = name + "/region/site/region"
		secret := func() string { return uuid.NewString() + uuid.NewString() }
		cfg.AdminToken, cfg.SensorToken, cfg.PrivacyKey, cfg.AuditKey = secret(), secret(), secret(), secret()
		host := name + ".sahara.localhost"
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		leaf := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, BasicConstraintsValid: true, IsCA: true}
		certificate, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		privateKey, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		cfg.ControlTLSCert = filepath.Join(cfg.StateDir, "control-cert.pem")
		cfg.ControlTLSKey = filepath.Join(cfg.StateDir, "control-key.pem")
		if err := privatefile.WriteExclusive(cfg.ControlTLSCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificate})); err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteExclusive(cfg.ControlTLSKey, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateKey})); err != nil {
			t.Fatal(err)
		}
		parsed, err := x509.ParseCertificate(certificate)
		if err != nil {
			t.Fatal(err)
		}
		return TenantConfig{Host: host, Config: cfg}, parsed
	}
	a, certA := makeTenant("tls-tenant-a", 1)
	b, certB := makeTenant("tls-tenant-b", 2)
	center, err := NewTenantCenter(t.Context(), []TenantConfig{a, b})
	if err != nil {
		t.Fatal(err)
	}
	defer center.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- center.Serve(ctx, address) }()
	stopped := false
	defer func() {
		cancel()
		if !stopped {
			<-done
		}
	}()
	request := func(sni, host, token string, cert *x509.Certificate) (int, error) {
		roots := x509.NewCertPool()
		roots.AddCert(cert)
		transport := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{ServerName: sni, RootCAs: roots, MinVersion: tls.VersionTLS12}}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
		req, err := http.NewRequestWithContext(ctx, "GET", "https://"+address+"/api/v1/sessions", nil)
		if err != nil {
			return 0, err
		}
		req.Host = host
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		return res.StatusCode, err
	}
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	for {
		if status, err := request(a.Host, a.Host, a.Config.AdminToken, certA); err == nil && status == 200 {
			break
		}
		select {
		case err := <-done:
			stopped = true
			t.Fatal("shared TLS listener failed to start", err)
		case <-deadline.C:
			t.Fatal("tenant TLS listener did not become ready")
		case <-time.After(25 * time.Millisecond):
		}
	}
	for _, item := range []struct {
		sni, host, token string
		cert             *x509.Certificate
		want             int
	}{
		{a.Host, b.Host, b.Config.AdminToken, certA, 421},
		{b.Host, a.Host, a.Config.AdminToken, certB, 421},
		{b.Host, b.Host, a.Config.AdminToken, certB, 401},
		{b.Host, b.Host, b.Config.AdminToken, certB, 200},
	} {
		if status, err := request(item.sni, item.host, item.token, item.cert); err != nil || status != item.want {
			t.Fatal("unexpected tenant TLS/Host authorization", status, item.want, err)
		}
	}
	if _, err := request("unregistered.sahara.localhost", a.Host, a.Config.AdminToken, certA); err == nil {
		t.Fatal("unregistered tenant completed a TLS handshake")
	}
	cancel()
	if err := <-done; err != nil {
		stopped = true
		t.Fatal(err)
	}
	stopped = true
}
