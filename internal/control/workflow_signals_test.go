package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/job"
	"github.com/Coff0xc/sahara/internal/store"
)

func TestWorkflowSignalsAreFilterableAndLabeled(t *testing.T) {
	path := filepath.Join("web", "app.js")
	frontend, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, signal := range job.DecisionSignals() {
		if !store.ValidRestoreStage(signal) || !strings.Contains(string(frontend), signal+": ") {
			t.Errorf("missing investigation filter or workbench label for %s", signal)
		}
	}
}
