package app

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"

	"github.com/Coff0xc/sahara/internal/privatefile"
	"github.com/Coff0xc/sahara/internal/siemimport"
)

func TestSIEMImportCLI(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	file := filepath.Join(root, "fixture.json")
	dir := filepath.Join(root, "ledger")
	source := "a1000000-0000-4000-8000-000000000001"
	auth := "a1000000-0000-4000-8000-000000000002"
	raw := []byte(`{"schema_version":1,"source_id":"a1000000-0000-4000-8000-000000000001","authorization_id":"a1000000-0000-4000-8000-000000000002","first_sequence":1,"through_sequence":2,"events":[]}`)
	if err := privatefile.WriteExclusive(file, raw); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	args := []string{"siem", "import", "--file", file, "--directory", dir, "--source", source, "--authorization", auth}
	if err := Run(ctx, args, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var r siemimport.Receipt
	if json.Unmarshal(out.Bytes(), &r) != nil || r.Missing != 2 || r.Accepted != 0 {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := Run(ctx, []string{"siem", "import-status", "--directory", dir}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var report siemimport.Report
	if json.Unmarshal(out.Bytes(), &report) != nil || len(report.Sources) != 1 || report.Sources[0].Through != 2 {
		t.Fatal(out.String())
	}
	if err := Run(ctx, append(args, "--source", source), io.Discard, io.Discard); err == nil {
		t.Fatal("duplicate flag accepted")
	}
}
