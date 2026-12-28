package app

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

var errSensorRenewal = errors.New("sensor renewal requires an authenticated site snapshot with the standard loopback-only setup certificate, private key and CA")

// The public receipt is bound to the authenticated archive including its
// creation time, and to every byte of the newly prepared site, including the
// new control stream. A later directory inventory has a different timestamp.
// No path, key, certificate or access identity is included in the CLI output.
func sensorRenewalReceipt(pass string, archive, restored siteManifest) string {
	if pass == "" || archive.Created.IsZero() || archive.Schema != restored.Schema ||
		archive.Format != snapshotFormat || restored.Format != snapshotFormat {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(pass))
	mac.Write([]byte("sahara/site-sensor-https-renewal/v1\x00"))
	out := json.NewEncoder(mac)
	restored.Created = time.Time{}
	if out.Encode(archive) != nil || out.Encode(restored) != nil {
		return ""
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func verifySensorRenewalReceipt(pass string, archive, restored siteManifest, receipt string) bool {
	return len(receipt) == sha256.Size*2 && hmac.Equal([]byte(receipt), []byte(sensorRenewalReceipt(pass, archive, restored)))
}

func loopbackSensorPurpose(c *x509.Certificate) bool {
	pub, ok := c.PublicKey.(*ecdsa.PublicKey)
	return ok && pub.Curve == elliptic.P256() && len(c.ExtKeyUsage) == 1 &&
		c.ExtKeyUsage[0] == x509.ExtKeyUsageServerAuth && len(c.UnknownExtKeyUsage) == 0 &&
		len(c.DNSNames)+len(c.EmailAddresses)+len(c.URIs) == 0
}

func renewableSensorPair(node config.Config, at time.Time) bool {
	if filepath.Base(node.SensorTLSCert) != "sensor-cert.pem" || filepath.Base(node.SensorTLSCA) != "sensor-ca.pem" ||
		filepath.Base(node.SensorTLSKey) != "sensor-key.pem" {
		return false
	}
	cert, err := siteSensorCertificate(node, at)
	if err != nil || !loopbackSensorPurpose(cert.leaf) || cert.leaf.KeyUsage != x509.KeyUsageDigitalSignature ||
		len(cert.leaf.IPAddresses) != 1 || !cert.leaf.IPAddresses[0].Equal(net.IPv4(127, 0, 0, 1)) ||
		cert.leaf.Subject.String() != "O=Sahara local sensor" {
		return false
	}
	caPEM, err := readSensorTLSFile(node.SensorTLSCA, sensorTLSFileLimit)
	if err != nil {
		return false
	}
	block, rest := sensorTLSBlock(caPEM)
	if block == nil || len(rest) != 0 {
		return false
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || ca.Subject.String() != "CN=Sahara local sensor CA" || !loopbackSensorPurpose(ca) ||
		!ca.MaxPathLenZero || ca.KeyUsage != x509.KeyUsageCertSign || !ca.PermittedDNSDomainsCritical ||
		len(ca.PermittedIPRanges) != 1 || ca.PermittedIPRanges[0].String() != "127.0.0.1/32" ||
		!ca.NotBefore.Equal(cert.leaf.NotBefore) || !ca.NotAfter.Equal(cert.leaf.NotAfter) ||
		ca.NotAfter.Sub(ca.NotBefore) != 90*24*time.Hour || cert.leaf.CheckSignatureFrom(ca) != nil {
		return false
	}
	pair, err := loadSensorTLSAt(node, at)
	return err == nil && pair != nil && len(pair.Certificate) == 1 && pair.Leaf.Equal(cert.leaf)
}

// This operates only in a private temporary reconstruction. The source site
// and ciphertext are never opened for writing. Re-check the entire snapshot
// at the real current time before allowing either verification or publication.
func renewArchivedSensorHTTPS(ctx context.Context, stage string, before siteManifest, at time.Time) (siteManifest, error) {
	var empty siteManifest
	cfg, err := snapshotScope(stage, before)
	if err != nil || at.IsZero() || at.After(time.Now()) || !renewableSensorPair(cfg["sensor"], at) {
		return empty, errSensorRenewal
	}
	dir := filepath.Join(stage, "sensor")
	changed := map[string]bool{"sensor/sensor-ca.pem": true, "sensor/sensor-cert.pem": true, "sensor/sensor-key.pem": true}
	for _, role := range cfg {
		for _, ref := range []string{role.ControlTLSCert, role.ControlTLSKey, role.ControlCA, role.CaseSigningKeyFile, role.ScenarioBundle} {
			for name := range changed {
				if strings.EqualFold(ref, filepath.Join(stage, filepath.FromSlash(name))) {
					return empty, errSensorRenewal
				}
			}
		}
	}
	for name := range changed {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		path := filepath.Join(stage, filepath.FromSlash(name))
		info, err := privatefile.StatRegular(path)
		was := before.source[name]
		if err != nil || was == nil || !os.SameFile(info, was) || !info.ModTime().Equal(was.ModTime()) ||
			info.Size() != was.Size() || os.Remove(path) != nil {
			return empty, errSnapshotChanged
		}
	}
	if _, err := provisionSensorHTTPSWithRollback(dir); err != nil {
		return empty, errSnapshotIO
	}
	after, err := inventorySite(ctx, stage)
	if err != nil || before.Schema != after.Schema || len(before.Files) != len(after.Files) {
		return empty, errSnapshotVerify
	}
	for i, old := range before.Files {
		now := after.Files[i]
		if now.Name != old.Name || (changed[old.Name] && old.Hash == now.Hash) || (!changed[old.Name] && old != now) {
			return empty, errSnapshotVerify
		}
	}
	if err := validateSnapshotSite(ctx, stage, after); err != nil {
		return empty, err
	}
	return after, nil
}
