package config

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/fernet"
)

func TestOrganizationOperatorConfiguration(t *testing.T) {
	if c := Defaults(); c.RequireOperatorOIDC || c.RequireOperatorOIDCSet {
		t.Fatal("legacy configuration changed")
	}
	oidc := filepath.Join(t.TempDir(), "staff.oidc.json")
	for _, test := range []struct {
		option              string
		profile, tls, valid bool
	}{
		{"true", false, false, false},
		{"true", true, false, false},
		{"true", true, true, true},
		{"false", false, false, true},
		{"", true, true, false},
		{"0", true, true, false},
		{"FALSE", true, true, false},
	} {
		c := Defaults()
		env := map[string]string{"TRAP_REQUIRE_OPERATOR_OIDC": test.option}
		if test.profile {
			env["TRAP_OPERATOR_OIDC_FILE"] = oidc
		}
		if test.tls {
			env["TRAP_CONTROL_TLS_CERT"], env["TRAP_CONTROL_TLS_KEY"] = "tls.pem", "tls.key"
		}
		if (applyEnvironment(&c, env) == nil && c.Validate() == nil) != test.valid {
			t.Fatal("unexpected organization option result", test)
		}
		if test.valid && (!c.RequireOperatorOIDCSet || c.RequireOperatorOIDC != (test.option == "true")) {
			t.Fatal("explicit option not preserved")
		}
	}
}

func TestOrganizationOperatorControlOnly(t *testing.T) {
	c := Defaults()
	c.SensorToken, c.PrivacyKey = strings.Repeat("s", 40), strings.Repeat("p", 40)
	c.AdminToken, c.AuditKey = strings.Repeat("a", 40), strings.Repeat("u", 40)
	var err error
	if c.EvidenceKey, err = fernet.GenerateKey(); err != nil {
		t.Fatal(err)
	}
	c.OperatorOIDCFile = filepath.Join(t.TempDir(), "staff.oidc.json")
	c.ControlTLSCert, c.ControlTLSKey = "tls.pem", "tls.key"
	for _, required := range []bool{false, true} {
		c.RequireOperatorOIDC = required
		if err := c.Validate(); err != nil {
			t.Fatal(err)
		}
		for _, role := range []string{"control", "sensor", "terminal", "agent", "publicai", "trial"} {
			err := c.RequireSecrets(role)
			if required && role != "control" {
				if err == nil || err.Error() != "required organization login is only available for standalone control" {
					t.Fatalf("expected organization policy refusal for %s", role)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		}
	}
}
