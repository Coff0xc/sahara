package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestRegionalActivityConfiguration(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "activity.json")
	for _, fixture := range []struct {
		value, site, policy string
		valid               bool
	}{
		{"", "", "", true},
		{path, "", "", false},
		{path, "tenant-a/east/site-a/local", "", false},
		{"relative.json", "tenant-a/east/site-a/local", filepath.Join(root, "policy.json"), false},
		{path, "tenant-a/east/site-a/local", filepath.Join(root, "policy.json"), true},
	} {
		c := Defaults()
		err := applyEnvironment(&c, map[string]string{"TRAP_REGIONAL_ACTIVITY_CONFIG": fixture.value, "TRAP_ENTERPRISE_SITE": fixture.site, "TRAP_ENTERPRISE_POLICY_FILE": fixture.policy})
		if err != nil || (c.Validate() == nil) != fixture.valid || c.RegionalActivityConfig != fixture.value {
			t.Fatal("regional activity configuration boundary", err)
		}
	}
	c := Defaults()
	c.RegionalActivityConfig = path
	c.EnterpriseSite, c.EnterprisePolicyFile = "tenant-a/east/site-a/local", filepath.Join(root, "policy.json")
	c.SensorToken, c.PrivacyKey, c.AdminToken, c.AuditKey, c.EvidenceKey = strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40), strings.Repeat("d", 40), strings.Repeat("e", 40)
	if c.RequireSecrets("control") != nil || c.RequireSecrets("sensor") == nil {
		t.Fatal("regional activity was not restricted to the control role")
	}
}
