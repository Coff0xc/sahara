package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Coff0xc/sahara/internal/enterprise"
	"github.com/Coff0xc/sahara/internal/privatefile"
)

func TestChainCommand(t *testing.T) {
	binding := "synth/east/northwind/east"
	b, err := enterprise.ParseBinding(binding)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "review")
	if err = privatefile.Mkdir(dir); err != nil {
		t.Fatal(err)
	}
	spec := enterprise.SyntheticCalendar(b)
	p, err := enterprise.CompileCalendar(b, spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = enterprise.PublishCalendar(dir, b, spec, p.SHA256); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 2, 22, 14, 0, 0, 0, time.UTC)
	batch := enterprise.ReviewBatch{Format: "sahara-synthetic-review-v1", Package: p.SHA256, Watermark: at}
	for i, step := range []string{"search", "manifest", "artifact_receipt"} {
		r, ok := p.At("artifact-search", at, at)
		if !ok {
			t.Fatal("no revision")
		}
		e := enterprise.ReviewRead{ID: "read-" + step, Template: r.Template, Object: r.ObjectID, Edition: r.Edition, Revision: r.Revision, Digest: r.SHA256, Step: step,
			Protocol: []string{"http", "ssh", "mcp"}[i], Observed: at, Received: at, Outcome: "ok"}
		if i > 0 {
			e.Parent = batch.Events[i-1].ID
		}
		batch.Events = append(batch.Events, e)
	}
	check := func(key, pin string, code int) enterprise.ReviewResult {
		t.Helper()
		raw, err := json.Marshal(batch)
		if err != nil {
			t.Fatal(err)
		}
		var data bytes.Buffer
		if status := runChain([]string{key, dir, pin}, bytes.NewReader(raw), &data); status != code {
			t.Fatalf("exit %d expected %d", status, code)
		}
		var out enterprise.ReviewResult
		if code == 2 {
			if data.Len() != 0 {
				t.Fatal("partial result on invalid input")
			}
		} else if json.Unmarshal(data.Bytes(), &out) != nil || out.FieldAuthorized || out.Package != pin || out.Binding != b || strings.Contains(data.String(), "inventory_sha256") {
			t.Fatal("unsafe result")
		}
		return out
	}
	if got := check(binding, p.SHA256, 0); got.Receipts != 1 || len(got.Rows) != 3 {
		t.Fatal(got)
	}
	check("synth/west/northwind/east", p.SHA256, 2)
	check(binding, strings.Repeat("1", 64), 2)
	batch.Events = batch.Events[1:]
	if got := check(binding, p.SHA256, 1); got.Receipts != 0 || got.Unresolved != 2 {
		t.Fatal(got)
	}
	batch.Watermark = at.Add(-time.Second)
	if got := check(binding, p.SHA256, 1); len(got.Rows) != 0 {
		t.Fatal(got)
	}
}
