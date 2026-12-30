package app

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/swarm"
)

func TestSetupSwarmBudget(t *testing.T) {
	cfg := config.Defaults()
	if cfg.MaxNodes != 20 || cfg.SwarmSlots != swarm.LegacyServices {
		t.Fatal("legacy defaults changed")
	}
	for _, key := range []string{"TRAP_AIDECOY_DATABASE", "TRAP_AIDECOY_GATEWAY", "TRAP_AIDECOY_EVIDENCE_KEY"} {
		t.Setenv(key, "")
	}
	path := filepath.Join(t.TempDir(), "isolated")
	setup := func(nodes, slots string) error {
		return runSetup(t.Context(), []string{"--site", path, "--max-nodes", nodes, "--swarm-slots", slots, "--json"}, nil, io.Discard, io.Discard)
	}
	if setup("65", "24") == nil || setup("64", "65") == nil || setup("1", "-1") == nil {
		t.Fatal("invalid setup accepted")
	}
	if err := setup("64", "64"); err != nil {
		t.Fatal(err)
	}
	site, err := readLocalSite(path)
	if err != nil {
		t.Fatal(err)
	}
	hub, err := site.roleConfig(path, "control")
	if err != nil || hub.MaxNodes != enterprise.PlanNodeLimit {
		t.Fatal("registration limit not persisted", err)
	}
	node, err := site.roleConfig(path, "sensor")
	if err != nil || node.SwarmSlots != swarm.MaxServices {
		t.Fatal("route budget not persisted", err)
	}
	for _, addr := range []string{site.address("sensor"), "[::1]:8080"} {
		if validateSwarmListener(node, addr) != nil {
			t.Fatal("declared loopback rejected")
		}
	}
	for _, addr := range []string{"0.0.0.0:8080", "[::]:8080", "localhost:8080", "127.0.0.1:8081", "bad"} {
		if validateSwarmListener(node, addr) == nil {
			t.Fatal("undeclared address accepted")
		}
	}
}
