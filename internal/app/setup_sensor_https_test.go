package app

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

func localCertificateDirectory(t *testing.T) string {
	t.Helper()
	path, err := privatefile.MkdirTemp(t.TempDir(), "sensor-")
	if err != nil {
		t.Fatal("cannot create private test directory")
	}
	return path
}

func TestLoopbackSensorCertificate(t *testing.T) {
	dir := localCertificateDirectory(t)
	if err := provisionSensorHTTPS(dir); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 3 {
		t.Fatal("unexpected certificate files")
	}
	var identities []os.FileInfo
	read := func(name, kind string) []byte {
		t.Helper()
		path := filepath.Join(dir, name)
		info, err := privatefile.StatRegular(path)
		if err != nil {
			t.Fatal("expected a private regular file")
		}
		for _, original := range identities {
			if os.SameFile(original, info) {
				t.Fatal("TLS files must be distinct")
			}
		}
		identities = append(identities, info)
		raw, err := os.ReadFile(path)
		block, rest := pem.Decode(raw)
		if err != nil || block == nil || len(rest) != 0 || block.Type != kind || !bytes.Equal(pem.EncodeToMemory(block), raw) {
			t.Fatal("expected exactly one PEM item")
		}
		return raw
	}
	cert := read("sensor-cert.pem", "CERTIFICATE")
	key := read("sensor-key.pem", "PRIVATE KEY")
	defer clear(key)
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil || len(pair.Certificate) != 1 {
		t.Fatal("server must present only its leaf")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA || !leaf.BasicConstraintsValid ||
		leaf.KeyUsage != x509.KeyUsageDigitalSignature || len(leaf.ExtKeyUsage) != 1 ||
		leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth || len(leaf.IPAddresses) != 1 ||
		!leaf.IPAddresses[0].Equal(net.IPv4(127, 0, 0, 1)) || leaf.Subject.CommonName != "" ||
		len(leaf.DNSNames)+len(leaf.EmailAddresses)+len(leaf.URIs) != 0 {
		t.Fatal("unexpected sensor identity or usage")
	}
	rootBlock, _ := pem.Decode(read("sensor-ca.pem", "CERTIFICATE"))
	root, err := x509.ParseCertificate(rootBlock.Bytes)
	if err != nil || !root.IsCA || !root.MaxPathLenZero || !root.BasicConstraintsValid ||
		root.CheckSignatureFrom(root) != nil || root.KeyUsage != x509.KeyUsageCertSign ||
		len(root.PermittedIPRanges) != 1 || root.PermittedIPRanges[0].String() != "127.0.0.1/32" ||
		bytes.Equal(root.RawSubjectPublicKeyInfo, leaf.RawSubjectPublicKeyInfo) {
		t.Fatal("unexpected issuing CA")
	}
	now := time.Now()
	for _, item := range []*x509.Certificate{leaf, root} {
		public, ok := item.PublicKey.(*ecdsa.PublicKey)
		if !ok || public.Curve != elliptic.P256() || item.NotBefore.After(now) || !item.NotAfter.After(now) ||
			item.NotAfter.Sub(item.NotBefore) != 90*24*time.Hour || item.SerialNumber.Sign() < 1 {
			t.Fatal("expected a short-lived P-256 certificate")
		}
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	opts := x509.VerifyOptions{Roots: roots, DNSName: "127.0.0.1", CurrentTime: now}
	if chains, err := leaf.Verify(opts); err != nil || len(chains) != 1 || len(chains[0]) != 2 {
		t.Fatal("cannot verify local server chain")
	}
	for _, change := range []func(*x509.VerifyOptions){
		func(v *x509.VerifyOptions) { v.DNSName = "localhost" },
		func(v *x509.VerifyOptions) { v.DNSName = "127.0.0.2" },
		func(v *x509.VerifyOptions) { v.DNSName = "::1" },
		func(v *x509.VerifyOptions) { v.CurrentTime = leaf.NotAfter.Add(time.Second) },
		func(v *x509.VerifyOptions) { v.KeyUsages = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} },
		func(v *x509.VerifyOptions) { v.Roots = x509.NewCertPool() },
	} {
		bad := opts
		change(&bad)
		if _, err := leaf.Verify(bad); err == nil {
			t.Fatal("unexpected trust outside the selected loopback scope")
		}
	}
	// Exercise the standard TLS client and server without a listener or any
	// access to the computer's certificate authorities.
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if a.SetDeadline(now.Add(5*time.Second)) != nil || b.SetDeadline(now.Add(5*time.Second)) != nil {
		t.Fatal("could not bound TLS test")
	}
	server := tls.Server(a, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}})
	client := tls.Client(b, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: opts.DNSName, RootCAs: roots})
	done := make(chan error, 1)
	go func() { done <- server.HandshakeContext(t.Context()) }()
	if err := client.HandshakeContext(t.Context()); err != nil || <-done != nil ||
		len(client.ConnectionState().PeerCertificates) != 1 {
		t.Fatal("local TLS handshake did not complete")
	}
}

func TestLoopbackSensorProvisionBoundaries(t *testing.T) {
	for _, name := range []string{"sensor-ca.pem", "sensor-cert.pem", "sensor-key.pem"} {
		t.Run(name, func(t *testing.T) {
			dir := localCertificateDirectory(t)
			target := filepath.Join(dir, name)
			marker := []byte("synthetic pre-existing file")
			if privatefile.WriteExclusive(target, marker) != nil {
				t.Fatal("fixture creation failed")
			}
			if cleanup, err := provisionSensorHTTPSWithRollback(dir); err == nil || cleanup != nil {
				t.Fatal("accepted occupied target")
			}
			files, err := os.ReadDir(dir)
			saved, readErr := os.ReadFile(target)
			if err != nil || readErr != nil || len(files) != 1 || !bytes.Equal(saved, marker) {
				t.Fatal("changed an occupied target or published a partial group")
			}
		})
	}
	dir := localCertificateDirectory(t)
	if provisionSensorHTTPS(filepath.Join(dir, "missing")) == nil {
		t.Fatal("missing role directory accepted")
	}
	if runtime.GOOS != "windows" {
		if os.Chmod(dir, 0o755) != nil || provisionSensorHTTPS(dir) == nil {
			t.Fatal("shared role directory accepted")
		}
		if os.Chmod(dir, 0o700) != nil {
			t.Fatal("cannot restore test permissions")
		}
	}
	link := filepath.Join(t.TempDir(), "alias")
	if os.Symlink(dir, link) == nil && provisionSensorHTTPS(link) == nil {
		t.Fatal("linked role directory accepted")
	}
}

func TestLoopbackSensorProvisionRollback(t *testing.T) {
	dir := localCertificateDirectory(t)
	cleanup, err := provisionSensorHTTPSWithRollback(dir)
	if err != nil || cleanup == nil {
		t.Fatal("provision did not return rollback")
	}
	ca := filepath.Join(dir, "sensor-ca.pem")
	marker := []byte("synthetic replacement")
	if os.Rename(ca, filepath.Join(dir, "original.pem")) != nil || privatefile.WriteExclusive(ca, marker) != nil {
		t.Fatal("cannot install synthetic replacement")
	}
	cleanup()
	for _, name := range []string{"sensor-cert.pem", "sensor-key.pem"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("setup-owned item retained after rollback")
		}
		if privatefile.WriteExclusive(path, marker) != nil {
			t.Fatal("cannot install synthetic marker")
		}
	}
	cleanup()
	for _, name := range []string{"sensor-cert.pem", "sensor-key.pem", "sensor-ca.pem"} {
		if saved, err := os.ReadFile(filepath.Join(dir, name)); err != nil || !bytes.Equal(saved, marker) {
			t.Fatal("rollback changed a replacement")
		}
	}
}
