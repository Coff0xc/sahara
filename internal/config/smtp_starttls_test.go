package config

import (
	"maps"
	"strings"
	"testing"
)

func TestSMTPStartTLSConfig(t *testing.T) {
	if Defaults().SMTPStartTLS {
		t.Fatal("unexpected SMTP upgrade by default")
	}
	complete := map[string]string{
		"TRAP_SMTP_STARTTLS_ENABLED": "true",
		"TRAP_SMTP_PORT":             "2525",
		"TRAP_SENSOR_TLS_CERT":       "sensor.pem",
		"TRAP_SENSOR_TLS_KEY":        "sensor.key",
		"TRAP_SENSOR_TLS_CA":         "sensor-ca.pem",
	}
	check := func(env map[string]string, wantValid, wantEnabled bool) Config {
		t.Helper()
		c := Defaults()
		err := applyEnvironment(&c, env)
		if err == nil {
			err = c.Validate()
		}
		if (err == nil) != wantValid || (err == nil && c.SMTPStartTLS != wantEnabled) {
			t.Fatalf("unexpected SMTP transport configuration, enabled=%v error=%v", c.SMTPStartTLS, err)
		}
		return c
	}
	c := check(complete, true, true)
	for _, role := range []string{"control", "terminal", "publicai", "trial", "agent"} {
		if err := c.RequireSecrets(role); err == nil || !strings.Contains(err.Error(), "sensor role") {
			t.Fatalf("unexpected STARTTLS access by %s", role)
		}
	}
	for k := range complete {
		incomplete := maps.Clone(complete)
		delete(incomplete, k)
		check(incomplete, k == "TRAP_SMTP_STARTTLS_ENABLED", false)
	}
	for k, v := range map[string]string{
		"TRAP_SMTP_STARTTLS_ENABLED": "auto",
		"TRAP_SMTP_PORT":             "0",
		"TRAP_SENSOR_TLS_CA":         "sensor.pem",
	} {
		invalid := maps.Clone(complete)
		invalid[k] = v
		check(invalid, false, false)
	}
	check(map[string]string{"TRAP_SMTP_PORT": "2525"}, true, false)
	check(map[string]string{"TRAP_SMTP_STARTTLS_ENABLED": "false"}, true, false)
}
