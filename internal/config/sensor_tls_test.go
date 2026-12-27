package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSensorTLSConfiguration(t *testing.T) {
	c := Defaults()
	if c.SensorTLSCert != "" || c.SensorTLSKey != "" || c.SensorTLSCA != "" {
		t.Fatal("sensor HTTPS must be opt-in")
	}
	dir := t.TempDir()
	for _, vars := range []map[string]string{
		{"TRAP_SENSOR_TLS_CERT": "sensor.pem"},
		{"TRAP_SENSOR_TLS_KEY": "private.pem"},
		{"TRAP_SENSOR_TLS_CA": "root.pem"},
		{"TRAP_SENSOR_TLS_CERT": "same.pem", "TRAP_SENSOR_TLS_KEY": "same.pem"},
		{"TRAP_SENSOR_TLS_CERT": "sensor.pem", "TRAP_SENSOR_TLS_KEY": "private.pem", "TRAP_SENSOR_TLS_CA": "sensor.pem"},
		{"TRAP_SENSOR_TLS_CERT": "sensor.pem", "TRAP_SENSOR_TLS_KEY": "../private.pem"},
		{"TRAP_SENSOR_TLS_CERT": "sensor.pem", "TRAP_SENSOR_TLS_KEY": "private.pem:stream"},
		{"TRAP_SENSOR_TLS_CERT": "//example.invalid/share/cert", "TRAP_SENSOR_TLS_KEY": "private.pem"},
	} {
		bad := Defaults()
		if err := applyEnvironment(&bad, vars); err == nil && bad.Validate() == nil {
			t.Fatal("invalid sensor TLS configuration accepted")
		}
	}
	data := []byte("TRAP_SENSOR_TLS_CERT=leaf.pem\nTRAP_SENSOR_TLS_KEY=private.pem\nTRAP_SENSOR_TLS_CA=root.pem\n")
	if err := os.WriteFile(filepath.Join(dir, ".env"), data, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadDirectory(dir)
	if err != nil || c.SensorTLSCert != "leaf.pem" || c.SensorTLSKey != "private.pem" || c.SensorTLSCA != "root.pem" ||
		c.ControlTLSCert != "" || c.ControlTLSKey != "" || c.ControlCA != "" || c.TrialTLSCert != "" {
		t.Fatal("isolated sensor TLS fields not loaded")
	}
	c.SensorToken, c.PrivacyKey, c.EvidenceKey = strings.Repeat("s", 32), strings.Repeat("p", 32), strings.Repeat("e", 32)
	c.AdminToken, c.AuditKey = strings.Repeat("a", 32), strings.Repeat("b", 32)
	if err = c.RequireSecrets("sensor"); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"control", "agent", "terminal", "gateway", "publicai", "trial"} {
		if c.RequireSecrets(role) == nil {
			t.Fatalf("sensor TLS accepted for %s", role)
		}
	}
	c = Defaults()
	c.SensorTLSCert, c.SensorTLSKey = filepath.Join(dir, "leaf.pem"), filepath.Join(dir, "key.pem")
	if err := c.Validate(); err != nil {
		t.Fatalf("standalone TLS without separate CA should validate: %v", err)
	}
}
