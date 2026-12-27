package app

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Coff0xc/sahara/internal/privatefile"
)

// provisionSensorHTTPS is only for the private sensor directory of a new
// loopback site. Neither the control service nor the OS trust store is changed.
func provisionSensorHTTPS(directory string) error {
	_, err := provisionSensorHTTPSWithRollback(directory)
	return err
}

// The caller can use the cleanup only if the rest of the new site fails
// before publication. Never remove a pre-existing name or its replacement.
func provisionSensorHTTPSWithRollback(directory string) (func(), error) {
	if err := privatefile.CheckDirectory(directory); err != nil {
		return nil, err
	}
	dir, err := os.Lstat(directory)
	if err != nil || !dir.IsDir() {
		return nil, errors.New("sensor HTTPS requires a private directory")
	}
	files := [...]struct {
		name string
		body []byte
		info os.FileInfo
	}{
		{name: "sensor-cert.pem"},
		{name: "sensor-ca.pem"},
		{name: "sensor-key.pem"}, // Publish the key last.
	}
	for _, file := range files {
		if _, err := os.Lstat(filepath.Join(directory, file.name)); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("sensor HTTPS requires three new files")
		}
	}
	leaf, ca, key, err := newLoopbackSensorPair()
	if err != nil {
		return nil, err
	}
	defer clear(key)
	files[0].body, files[1].body, files[2].body = leaf, ca, key
	sameDirectory := func() bool {
		current, err := os.Lstat(directory)
		return err == nil && os.SameFile(dir, current) && privatefile.CheckDirectory(directory) == nil
	}
	cleanup := sync.OnceFunc(func() {
		if !sameDirectory() {
			return
		}
		for _, file := range files {
			if file.info == nil {
				continue
			}
			path := filepath.Join(directory, file.name)
			if current, err := os.Lstat(path); err == nil && os.SameFile(current, file.info) &&
				current.Size() == file.info.Size() && current.ModTime().Equal(file.info.ModTime()) {
				_ = os.Remove(path)
			}
		}
	})
	for i := range files {
		if !sameDirectory() {
			cleanup()
			return nil, errors.New("sensor directory changed during setup")
		}
		path := filepath.Join(directory, files[i].name)
		if err := privatefile.WriteExclusive(path, files[i].body); err != nil {
			cleanup()
			return nil, err
		}
		if files[i].info, err = privatefile.StatRegular(path); err != nil {
			cleanup()
			return nil, err
		}
		files[i].body = nil
	}
	return cleanup, nil
}

func newLoopbackSensorPair() (leaf, ca, key []byte, err error) {
	return newLoopbackSensorPairAt(time.Now())
}

// The one-use issuing key lives only in this function. Only the server key
// is encoded. The server presents its leaf, the client pins the separate CA.
func newLoopbackSensorPairAt(now time.Time) (leaf, ca, key []byte, err error) {
	issuer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	server, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, nil, err
	}
	from := now.UTC().Truncate(time.Second).Add(-5 * time.Minute)
	until := from.Add(90 * 24 * time.Hour)
	ip := net.IPv4(127, 0, 0, 1).To4()
	authority := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Sahara local sensor CA"},
		NotBefore: from, NotAfter: until,
		BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		PermittedDNSDomainsCritical: true,
		PermittedIPRanges:           []*net.IPNet{{IP: ip, Mask: net.CIDRMask(32, 32)}},
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, authority, authority, issuer.Public(), issuer)
	if err != nil {
		return nil, nil, nil, err
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		return nil, nil, nil, err
	}
	endpoint := &x509.Certificate{
		Subject:   pkix.Name{Organization: []string{"Sahara local sensor"}},
		NotBefore: from, NotAfter: until,
		BasicConstraintsValid: true, IPAddresses: []net.IP{ip},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	serverDER, err := x509.CreateCertificate(rand.Reader, endpoint, root, server.Public(), issuer)
	if err != nil {
		return nil, nil, nil, err
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(server)
	if err != nil {
		return nil, nil, nil, err
	}
	defer clear(privateDER)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER}), nil
}
