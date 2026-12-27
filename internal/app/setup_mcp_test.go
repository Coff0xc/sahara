package app

import (
	"testing"
)

func checkSetupMCP(t *testing.T, root string, s localSite, enabled bool) {
	t.Helper()
	if actual, err := readLocalSite(root); err != nil || actual != s {
		t.Fatal("unexpected local site manifest")
	}
	for _, role := range localRoles {
		cfg, err := s.roleConfig(root, role)
		if err != nil || cfg.MCPEnabled != (enabled && role == "sensor") || cfg.MCPRestoreEnabled || cfg.HTTPJobEnabled || cfg.SSHJobEnabled ||
			cfg.ControlURL != "http://"+s.address("control") {
			t.Fatalf("unexpected local %s profile", role)
		}
	}
}
