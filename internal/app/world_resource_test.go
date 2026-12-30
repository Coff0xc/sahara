package app

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/study"
)

func TestWorldResourceCatalogCLI(t *testing.T) {
	var output bytes.Buffer
	if err := Run(t.Context(), []string{"world", "resource", "list"}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	var catalog study.LocalResourceCatalog
	if err := json.Unmarshal(output.Bytes(), &catalog); err != nil || catalog.SHA256 == "" || len(catalog.Resources) != 6 || catalog.Resources[0].ID != study.PurchaseResourceID || catalog.Resources[1].ID != study.MaintenanceResourceID || catalog.Resources[2].ID != study.BookingResourceID || catalog.Resources[3].ID != study.TrainingResourceID || catalog.Resources[4].ID != study.PrintResourceID || catalog.Resources[5].ID != study.ShipmentResourceID {
		t.Fatal("local application inventory does not match the executable resource catalog", err)
	}
	for _, resource := range catalog.Resources {
		if len(resource.BusinessGoals) < 3 || len(resource.PlanSHA256) != 64 || resource.Qualification != "local-application-candidate-pending-v3-qualification" {
			t.Fatal("missing independently runnable plan or incorrect qualification")
		}
	}
	output.Reset()
	if err := Run(t.Context(), []string{"world", "resource", "verify", "--id", "unknown-local-resource", "--sha256", strings.Repeat("0", 64)}, &output, io.Discard); err == nil || output.Len() != 0 {
		t.Fatal("unknown resource acquired a verification run")
	}
}
