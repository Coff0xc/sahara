package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/config"
	"github.com/Coff0xc/sahara/internal/fernet"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestSimFlowRoleBoundary(t *testing.T) {
	cfg := config.Defaults()
	cfg.SimFlowEnabled = true
	cfg.SimFlowSite, cfg.SimFlowGeneration = "lab", "exercise"
	cfg.StateDir = filepath.Join(t.TempDir(), "state")
	if err := privatefile.Mkdir(cfg.StateDir); err != nil {
		t.Fatal(err)
	}
	cfg.SimFlowDir = filepath.Join(cfg.StateDir, "absent")
	cfg.SensorToken, cfg.PrivacyKey = strings.Repeat("s", 40), strings.Repeat("p", 40)
	var err error
	cfg.EvidenceKey, err = fernet.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}

	adapter, _, err := openHTTPSensorWithScenario(t.Context(), cfg, "publicai")
	if err != nil {
		t.Fatal(err)
	}
	if adapter.SimFlowEnabled() {
		t.Error("model adapter opened a simulation ledger")
	}
	if err := adapter.Close(); err != nil {
		t.Fatal(err)
	}
	if v, _, err := openHTTPSensorWithScenario(t.Context(), cfg, "sensor"); err == nil || v != nil || !strings.Contains(err.Error(), "TRAP_SIMFLOW_DIR") {
		t.Fatal("sensor did not report missing private ledger directory")
	}
}
