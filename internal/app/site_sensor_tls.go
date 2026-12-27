package app

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/Coff0xc/sahara/internal/config"
)

const sensorHTTPSNotice = "Web 采集端将仅接受 HTTPS。回环证书有效期 90 天，需手动更新。请为专用客户端指定 sensor/sensor-ca.pem，系统信任和控制台协议不变。"
const sensorHTTPSEnv = "TRAP_SENSOR_TLS_CERT=sensor-cert.pem\nTRAP_SENSOR_TLS_KEY=sensor-key.pem\nTRAP_SENSOR_TLS_CA=sensor-ca.pem\n"

var errSiteSensorTLS = errors.New("local sensor HTTPS requires a private key, server certificate for 127.0.0.1 and trusted CA in the sensor directory")

func resolveSiteSensorTLS(cfg *config.Config, dir, role string) error {
	if cfg.SensorTLSCert == "" && cfg.SensorTLSKey == "" && cfg.SensorTLSCA == "" {
		return nil
	}
	if role != "sensor" {
		return errSiteSensorTLS
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return errSiteSensorTLS
	}
	// A site can be moved between Windows and Linux. Use portable local
	// names, without aliases or references outside the sensor role.
	seen := make(map[string]bool)
	for _, ref := range []*string{&cfg.SensorTLSCert, &cfg.SensorTLSKey, &cfg.SensorTLSCA} {
		name := strings.ToLower(*ref)
		if !safeSnapshotName(*ref) || filepath.Base(*ref) != *ref || strings.HasPrefix(name, ".") || seen[name] {
			return errSiteSensorTLS
		}
		switch filepath.Ext(name) {
		case ".pem", ".crt", ".key":
		default:
			return errSiteSensorTLS
		}
		seen[name] = true
		*ref = filepath.Join(dir, *ref)
	}
	return nil
}

func (s localSite) sensorOrigin(secure bool) string {
	if secure {
		return "https://" + s.address("sensor")
	}
	return "http://" + s.address("sensor")
}

// The health and sample clients never present credentials or consult system
// roots. A missing site root must not switch a configured sensor to HTTP.
func (s localSite) sensorProbe(transport *http.Transport, cfg config.Config) (string, error) {
	if cfg.SensorTLSCert == "" && cfg.SensorTLSKey == "" && cfg.SensorTLSCA == "" {
		return s.sensorOrigin(false), nil
	}
	if cfg.SensorTLSCert == "" || cfg.SensorTLSKey == "" {
		return "", errSiteSensorTLS
	}
	roots, err := sensorTLSRoots(cfg.SensorTLSCA)
	if err != nil {
		return "", errSiteSensorTLS
	}
	transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return s.sensorOrigin(true), nil
}

type verifiedSensorTLS struct {
	leaf    *x509.Certificate
	options x509.VerifyOptions
	until   time.Time
}

func siteSensorCertificate(node config.Config, at time.Time) (verifiedSensorTLS, error) {
	var result verifiedSensorTLS
	pair, err := loadSensorTLSAt(node, at)
	if err != nil || pair == nil || pair.Leaf == nil {
		return result, errSiteSensorTLS
	}
	roots, err := sensorTLSRoots(node.SensorTLSCA)
	if err != nil {
		return result, errSiteSensorTLS
	}
	opts := x509.VerifyOptions{DNSName: "127.0.0.1", Roots: roots, CurrentTime: at, Intermediates: x509.NewCertPool()}
	for _, der := range pair.Certificate[1:] {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return result, errSiteSensorTLS
		}
		opts.Intermediates.AddCert(cert)
	}
	chains, err := pair.Leaf.Verify(opts)
	if err != nil || len(chains) == 0 {
		return result, errSiteSensorTLS
	}
	until := pair.Leaf.NotAfter
	for _, cert := range chains[0] {
		if cert.NotAfter.Before(until) {
			until = cert.NotAfter
		}
	}
	if !at.Before(until) {
		return result, errSiteSensorTLS
	}
	return verifiedSensorTLS{pair.Leaf, opts, until}, nil
}

func (r *doctorReport) inspectSensorTLS(node config.Config) {
	if node.SensorTLSCert == "" && node.SensorTLSKey == "" && node.SensorTLSCA == "" {
		r.add("sensor.tls", "disabled", "Loopback sensor uses HTTP.")
		return
	}
	at := time.Now()
	// Only an authenticated archive being checked for explicit renewal
	// may use its creation time. Control and restored files stay on now.
	if !r.archivedSensorAt.IsZero() {
		at = r.archivedSensorAt
	}
	cert, err := siteSensorCertificate(node, at)
	if err != nil {
		// A retired, byte-for-byte verified site may outlive its certificates.
		// The live doctor and startup do not have a historical timestamp.
		if !r.retiredTLSAt.IsZero() {
			old, oldErr := siteSensorCertificate(node, r.retiredTLSAt)
			if oldErr == nil && r.expiredWhileDisabled(old.leaf, old.options) {
				r.renewTLS = true
				r.add("sensor.tls", "warning", "Sensor certificate expired while disabled. Renew it before use.")
				return
			}
		}
		r.add("sensor.tls", "fail", errSiteSensorTLS.Error())
		return
	}
	status := "pass"
	if time.Until(cert.until) < 30*24*time.Hour {
		status = "warning"
	}
	r.add("sensor.tls", status, "Sensor HTTPS certificate chain valid for 127.0.0.1 until "+cert.until.UTC().Format(time.RFC3339)+".")
}
