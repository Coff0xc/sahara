package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSimFlowConfiguration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger")
	if Defaults().SimFlowEnabled {
		t.Fatal("simulation persistence enabled by default")
	}
	contents := "TRAP_SIMFLOW_ENABLED=true\nTRAP_SIMFLOW_DIR=" + path +
		"\nTRAP_SIMFLOW_SITE=lab-1\nTRAP_SIMFLOW_GENERATION=run-2\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadDirectory(dir)
	if err != nil || !cfg.SimFlowEnabled || cfg.SimFlowDir != path || cfg.SimFlowSite != "lab-1" || cfg.SimFlowGeneration != "run-2" {
		t.Fatalf("simflow role settings not loaded: %v", err)
	}
	for _, dir := range []string{"", "relative", "//host/volume", `\\host\volume`, path + string(filepath.Separator) + "..", path + ":stream", filepath.VolumeName(path) + string(filepath.Separator)} {
		bad := cfg
		bad.SimFlowDir = dir
		if bad.Validate() == nil {
			t.Errorf("accepted invalid simulation directory %q", dir)
		}
	}
	for _, name := range []string{"", "a/b", "-prefix", "Run1", strings.Repeat("a", 33), "x\x00y"} {
		a, b := cfg, cfg
		a.SimFlowGeneration, b.SimFlowSite = name, name
		if a.Validate() == nil || b.Validate() == nil {
			t.Error("invalid simulation site or generation accepted")
		}
	}
	if err := applyEnvironment(&cfg, map[string]string{"TRAP_SIMFLOW_ENABLED": "sometimes"}); err == nil {
		t.Fatal("invalid opt-in accepted")
	}
}
