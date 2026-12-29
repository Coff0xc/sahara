package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestBusinessCalendarCLI(t *testing.T) {
	const scope = "synth/east/northwind/east"
	dir := filepath.Join(t.TempDir(), "approved")
	if err := privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	run := func(want int, body []byte, args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		if got := runCalendar(args, bytes.NewReader(body), &out); got != want {
			t.Fatalf("expected %d got %d for %v", want, got, args)
		}
		if want == 2 && out.Len() != 0 {
			t.Fatal("rejected input leaked")
		}
		return out.Bytes()
	}
	sample := run(0, nil, "sample", scope)
	preview := run(0, sample, "preview", scope)
	var r struct {
		Authorized *bool                      `json:"field_authorized"`
		Frozen     bool                       `json:"frozen"`
		Package    enterprise.CalendarPackage `json:"package"`
	}
	if err := json.Unmarshal(preview, &r); err != nil || r.Authorized == nil || *r.Authorized || r.Frozen || r.Package.SHA256 == "" || len(r.Package.Days) != 30 {
		t.Fatal("preview", err)
	}
	sha := r.Package.SHA256
	run(2, sample, "publish", scope, dir)
	run(2, sample, "publish", scope, dir, strings.Repeat("f", 64))
	run(2, sample, "publish", "synth/east/foreign/east", dir, sha)
	run(2, append([]byte(`{"seed":1,`), sample[1:]...), "preview", scope)
	run(2, append(sample, '{', '}'), "preview", scope)
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("preview or rejected publish modified storage")
	}
	written := run(0, sample, "publish", scope, dir, sha)
	after := run(0, nil, "show", scope, dir)
	if !bytes.Equal(bytes.Replace(written, []byte(`"action":"publish"`), []byte(`"action":"show"`), 1), after) {
		t.Fatal("show did not replay exact package")
	}
	if err := privatefile.WriteExclusive(filepath.Join(dir, "sahara-calendar-000003.json"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	warning := run(1, nil, "show", scope, dir)
	if err := json.Unmarshal(warning, &r); err != nil || !r.Frozen || r.Package.SHA256 != sha {
		t.Fatal("missing-generation fallback", err)
	}
	run(2, nil, "show", "synth/east/foreign/east", dir)
}
