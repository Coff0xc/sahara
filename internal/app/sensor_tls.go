package app

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/storage"
)

const (
	sensorTLSFileLimit  = 32 << 10
	sensorTLSChainLimit = 128 << 10
	sensorTLSMaxChain   = 8
)

var (
	errSensorTLSFile = errors.New("sensor TLS requires bounded private PEM files at absolute local paths")
	errSensorTLSCert = errors.New("invalid sensor TLS certificate chain or validity period")
	errSensorTLSKey  = errors.New("invalid or mismatched sensor TLS private key")
	errSensorTLSCA   = errors.New("invalid sensor TLS verification root")
)

// Resolve only local private files. Never pass through an OS, PEM or X.509
// error, which can contain a path, certificate identity or untrusted text.
func readSensorTLSFile(path string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.HasPrefix(filepath.FromSlash(path), `\\`) ||
		strings.Contains(path[len(filepath.VolumeName(path)):], ":") {
		return nil, errSensorTLSFile
	}
	dir, err := storage.CanonicalDirectory(filepath.Dir(path))
	if err != nil {
		return nil, errSensorTLSFile
	}
	f, err := storage.OpenPrivate(filepath.Join(dir, filepath.Base(path)))
	if err != nil {
		return nil, errSensorTLSFile
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() < 1 || info.Size() > limit {
		return nil, errSensorTLSFile
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(body)) != info.Size() {
		clear(body)
		return nil, errSensorTLSFile
	}
	return body, nil
}

// pem.Decode can skip unrelated text or a malformed first block. Each
// consumed section here must consist of exactly one headerless PEM block.
func sensorTLSBlock(raw []byte) (*pem.Block, []byte) {
	raw = bytes.TrimSpace(raw)
	marker := []byte("-----BEGIN ")
	if !bytes.HasPrefix(raw, marker) {
		return nil, nil
	}
	block, rest := pem.Decode(raw)
	if block == nil || len(block.Headers) != 0 || bytes.Count(raw[:len(raw)-len(rest)], marker) != 1 {
		return nil, nil
	}
	return block, bytes.TrimSpace(rest)
}

func sensorTLSRoots(path string) (*x509.CertPool, error) {
	raw, err := readSensorTLSFile(path, sensorTLSFileLimit)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	block, rest := sensorTLSBlock(raw)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) > 0 {
		return nil, errSensorTLSCA
	}
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !root.IsCA || !root.BasicConstraintsValid || !bytes.Equal(root.RawSubject, root.RawIssuer) ||
		root.CheckSignatureFrom(root) != nil {
		return nil, errSensorTLSCA
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	return roots, nil
}

func sensorTLSChain(raw []byte, at time.Time) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	for len(raw) > 0 {
		block, rest := sensorTLSBlock(raw)
		if block == nil || block.Type != "CERTIFICATE" || len(chain) >= sensorTLSMaxChain {
			return nil, errSensorTLSCert
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || at.Before(cert.NotBefore) || !at.Before(cert.NotAfter) || len(cert.UnhandledCriticalExtensions) > 0 {
			return nil, errSensorTLSCert
		}
		if len(chain) == 0 {
			if cert.IsCA || len(cert.DNSNames)+len(cert.IPAddresses) == 0 ||
				(cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageDigitalSignature == 0) {
				return nil, errSensorTLSCert
			}
		} else {
			prev := chain[len(chain)-1]
			if !cert.IsCA || !bytes.Equal(prev.RawIssuer, cert.RawSubject) || prev.CheckSignatureFrom(cert) != nil {
				return nil, errSensorTLSCert
			}
			for _, seen := range chain {
				if seen.Equal(cert) {
					return nil, errSensorTLSCert
				}
			}
		}
		chain = append(chain, cert)
		raw = rest
	}
	if len(chain) == 0 {
		return nil, errSensorTLSCert
	}
	last := chain[len(chain)-1]
	if bytes.Equal(last.RawIssuer, last.RawSubject) && last.CheckSignature(last.SignatureAlgorithm, last.RawTBSCertificate, last.Signature) != nil {
		return nil, errSensorTLSCert
	}
	return chain, nil
}

func loadSensorTLS(cfg config.Config) (*tls.Certificate, error) {
	return loadSensorTLSAt(cfg, time.Now())
}

// Only authenticated historical checks of a disabled site can provide an
// earlier time. Live startup always goes through loadSensorTLS above.
func loadSensorTLSAt(cfg config.Config, at time.Time) (*tls.Certificate, error) {
	if err := cfg.ValidateSensorTLS(); err != nil {
		return nil, err
	}
	if cfg.SensorTLSCert == "" {
		return nil, nil
	}
	if at.IsZero() {
		return nil, errSensorTLSCert
	}
	certPEM, err := readSensorTLSFile(cfg.SensorTLSCert, sensorTLSChainLimit)
	if err != nil {
		return nil, err
	}
	defer clear(certPEM)
	chain, err := sensorTLSChain(certPEM, at)
	if err != nil {
		return nil, err
	}
	opts := x509.VerifyOptions{
		CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		Intermediates: x509.NewCertPool(), Roots: x509.NewCertPool(),
	}
	for _, cert := range chain[1:] {
		opts.Intermediates.AddCert(cert)
	}
	if cfg.SensorTLSCA != "" {
		opts.Roots, err = sensorTLSRoots(cfg.SensorTLSCA)
		if err != nil {
			return nil, err
		}
	} else {
		// A standalone server may have only its public chain. Check the
		// supplied portion, without consulting the system trust store or
		// asserting that clients trust this local endpoint.
		opts.Roots.AddCert(chain[len(chain)-1])
	}
	paths, err := chain[0].Verify(opts)
	if err != nil || len(paths) == 0 {
		return nil, errSensorTLSCert
	}
	// Apply the same exclusive expiry instant to a separate trust root.
	for _, cert := range paths[0] {
		if !at.Before(cert.NotAfter) {
			return nil, errSensorTLSCert
		}
	}
	keyPEM, err := readSensorTLSFile(cfg.SensorTLSKey, sensorTLSFileLimit)
	if err != nil {
		return nil, err
	}
	defer clear(keyPEM)
	key, rest := sensorTLSBlock(keyPEM)
	if key == nil {
		return nil, errSensorTLSKey
	}
	clear(key.Bytes)
	if len(rest) > 0 || (key.Type != "PRIVATE KEY" && key.Type != "EC PRIVATE KEY" && key.Type != "RSA PRIVATE KEY") {
		return nil, errSensorTLSKey
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil || len(pair.Certificate) != len(chain) {
		return nil, errSensorTLSKey
	}
	pair.Leaf = chain[0]
	return &pair, nil
}
