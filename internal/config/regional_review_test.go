package config

import (
	"path/filepath"
	"testing"
)

func TestRegionalReviewConfiguration(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "review.json")
	for _, fixture := range []struct {
		value, site, policy string
		valid               bool
	}{
		{"", "", "", true},
		{path, "", "", false},
		{path, "tenant-a/asia/site-a/local", "", false},
		{"relative.json", "tenant-a/asia/site-a/local", filepath.Join(root, "policy.json"), false},
		{path, "tenant-a/asia/site-a/local", filepath.Join(root, "policy.json"), true},
	} {
		c := Defaults()
		err := applyEnvironment(&c, map[string]string{"TRAP_REGIONAL_REVIEW_CONFIG": fixture.value, "TRAP_ENTERPRISE_SITE": fixture.site, "TRAP_ENTERPRISE_POLICY_FILE": fixture.policy})
		if err != nil || (c.Validate() == nil) != fixture.valid || c.RegionalReviewConfig != fixture.value {
			t.Fatal("regional review configuration boundary", err)
		}
	}
}
