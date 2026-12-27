package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

// Only locally issued, disposable certificates and private files are used.
func isolatedSensorPair(t *testing.T, at time.Time, edit func(root, intermediate, leaf *x509.Certificate)) config.Config {
	t.Helper()
	dir := testPrivateParent(t)
	newCert := func(id int64, name string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(id), Subject: pkix.Name{CommonName: name},
			NotBefore: at.Add(-time.Hour), NotAfter: at.Add(24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
			KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	}
	root, issuer, leaf := newCert(1, "fixture root"), newCert(2, "fixture issuer"), newCert(3, "fixture leaf")
	leaf.IsCA = false
	leaf.KeyUsage = x509.KeyUsageDigitalSignature
	leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	leaf.DNSNames = []string{"localhost"}
	leaf.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	if edit != nil {
		edit(root, issuer, leaf)
	}
	var signer *ecdsa.PrivateKey
	issue := func(cert, parent *x509.Certificate) []byte {
		t.Helper()
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if signer == nil {
			signer = key
		}
		raw, err := x509.CreateCertificate(rand.Reader, cert, parent, key.Public(), signer)
		if err != nil {
			t.Fatal("test certificate unavailable")
		}
		signer = key
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})
	}
	rootPEM := issue(root, root)
	issuerPEM := issue(issuer, root)
	leafPEM := issue(leaf, issuer)
	der, err := x509.MarshalPKCS8PrivateKey(signer)
	if err != nil {
		t.Fatal(err)
	}
	defer clear(der)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	defer clear(keyPEM)
	cfg := config.Defaults()
	cfg.SensorTLSCert = filepath.Join(dir, "leaf.pem")
	cfg.SensorTLSKey = filepath.Join(dir, "key.pem")
	cfg.SensorTLSCA = filepath.Join(dir, "root.pem")
	for path, raw := range map[string][]byte{
		cfg.SensorTLSCert: append(leafPEM, issuerPEM...), cfg.SensorTLSKey: keyPEM, cfg.SensorTLSCA: rootPEM,
	} {
		if err := privatefile.WriteExclusive(path, raw); err != nil {
			t.Fatal("cannot stage fixture")
		}
	}
	return cfg
}

func TestSensorTLSChainAndRetiredTime(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	if pair, err := loadSensorTLS(config.Defaults()); pair != nil || err != nil {
		t.Fatal("default HTTP changed")
	}
	valid := isolatedSensorPair(t, now, nil)
	for _, pinned := range []bool{true, false} {
		cfg := valid
		if !pinned {
			cfg.SensorTLSCA = ""
		}
		pair, err := loadSensorTLS(cfg)
		if err != nil || pair == nil || pair.Leaf == nil || len(pair.Certificate) != 2 || pair.Leaf.VerifyHostname("127.0.0.1") != nil {
			t.Fatal("valid private chain not usable")
		}
		for _, at := range []time.Time{{}, now.Add(-2 * time.Hour), now.Add(24 * time.Hour)} {
			if _, err := loadSensorTLSAt(cfg, at); err == nil {
				t.Fatal("missing or invalid verification time accepted")
			}
		}
	}
	old := isolatedSensorPair(t, now.Add(-72*time.Hour), nil)
	if _, err := loadSensorTLS(old); err == nil {
		t.Fatal("expired pair accepted at startup")
	}
	if _, err := loadSensorTLSAt(old, now.Add(-72*time.Hour)); err != nil {
		t.Fatal("valid historical material was rejected")
	}
	boundary := isolatedSensorPair(t, now, func(root, issuer, leaf *x509.Certificate) { root.NotAfter = now })
	if _, err := loadSensorTLSAt(boundary, now.Add(-time.Second)); err != nil {
		t.Fatal("valid historical root rejected")
	}
	if _, err := loadSensorTLSAt(boundary, now); err == nil {
		t.Fatal("separate verification root remained usable at expiry")
	}
	for _, change := range []func(*x509.Certificate, *x509.Certificate, *x509.Certificate){
		func(root, issuer, leaf *x509.Certificate) { root.NotAfter = now.Add(-time.Minute) },
		func(root, issuer, leaf *x509.Certificate) { issuer.NotBefore = now.Add(time.Hour) },
		func(root, issuer, leaf *x509.Certificate) { leaf.IsCA = true },
		func(root, issuer, leaf *x509.Certificate) {
			leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		},
		func(root, issuer, leaf *x509.Certificate) { leaf.KeyUsage = x509.KeyUsageKeyEncipherment },
		func(root, issuer, leaf *x509.Certificate) { leaf.DNSNames = nil; leaf.IPAddresses = nil },
	} {
		cfg := isolatedSensorPair(t, now, change)
		if _, err := loadSensorTLS(cfg); err == nil {
			t.Fatal("unusable private server chain accepted")
		}
	}
}

func TestSensorTLSPrivateMaterial(t *testing.T) {
	at := time.Now()
	cfg, other := isolatedSensorPair(t, at, nil), isolatedSensorPair(t, at, nil)
	dir := filepath.Dir(cfg.SensorTLSCert)
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, "private-fixture-"+name)
		if privatefile.WriteExclusive(path, data) != nil {
			t.Fatal("cannot stage private test data")
		}
		return path
	}
	read := func(path string) []byte {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal("test material missing")
		}
		return body
	}
	reject := func(cert, key, ca string) {
		t.Helper()
		wrong := cfg
		wrong.SensorTLSCert, wrong.SensorTLSKey, wrong.SensorTLSCA = cert, key, ca
		pair, err := loadSensorTLS(wrong)
		if err == nil || pair != nil || strings.Contains(err.Error(), dir) || strings.Contains(err.Error(), "private-fixture") ||
			strings.Contains(err.Error(), "BEGIN") || strings.Contains(err.Error(), "fixture leaf") {
			t.Fatal("bad configuration accepted or private diagnostic returned")
		}
	}
	cert, key, ca := cfg.SensorTLSCert, cfg.SensorTLSKey, cfg.SensorTLSCA
	reject("", key, "")
	reject(cert, "", ca)
	reject("", "", ca)
	reject(cert, other.SensorTLSKey, ca)
	reject(cert, key, other.SensorTLSCA)
	reject(cert, key, cert)
	reject(cert, key, filepath.Join(dir, "missing.pem"))
	reject(dir, key, ca)
	reject("relative.pem", key, ca)
	reject(cert, write("big-key", bytes.Repeat([]byte("x"), sensorTLSFileLimit+1)), ca)
	reject(write("big-cert", bytes.Repeat([]byte("x"), sensorTLSChainLimit+1)), key, ca)
	raw := read(cert)
	block, issuer := pem.Decode(raw)
	reject(write("no-issuer", pem.EncodeToMemory(block)), key, ca)
	reject(write("extra", append(raw, issuer...)), key, ca)
	reject(write("foreign", append(raw, read(other.SensorTLSCA)...)), key, "")
	reject(write("leading", append([]byte("private-fixture\n"), raw...)), key, ca)
	reject(write("broken", append([]byte("-----BEGIN CERTIFICATE-----\n"), raw...)), key, ca)
	reject(cert, key, write("no-root", issuer))
	reject(cert, key, write("two-roots", append(read(ca), read(other.SensorTLSCA)...)))
	reject(cert, write("mixed", append(read(key), raw...)), ca)
	if runtime.GOOS != "windows" {
		exposed := write("exposed", read(key))
		if os.Chmod(exposed, 0644) != nil {
			t.Fatal("cannot apply test permissions")
		}
		reject(cert, exposed, ca)
	}
	symlink := filepath.Join(dir, "private-fixture-symlink")
	if os.Symlink(cert, symlink) == nil {
		reject(symlink, key, ca)
	}
	link := filepath.Join(dir, "private-fixture-link")
	if err := os.Link(cert, link); err != nil {
		t.Fatal("private test volume must support hard links")
	}
	reject(link, key, ca)
}

func TestSensorTLSRejectsBeforeBinding(t *testing.T) {
	cfg := isolatedSensorPair(t, time.Now(), func(root, issuer, leaf *x509.Certificate) { leaf.IPAddresses = nil })
	cfg.StateDir = testPrivateParent(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	err := serveSensor(ctx, cfg, "127.0.0.1:0")
	if err == nil || !strings.Contains(err.Error(), "loopback listener") {
		t.Fatal("DNS-only certificate accepted for IP listener")
	}
	cfg.SensorTLSKey = filepath.Join(cfg.StateDir, "missing.pem")
	if err := serveSensor(ctx, cfg, "127.0.0.1:0"); err != errSensorTLSFile {
		t.Fatal("did not reject unavailable key before startup")
	}
	if files, err := os.ReadDir(cfg.StateDir); err != nil || len(files) != 0 {
		t.Fatal("sensor state opened before TLS preflight")
	}
}
