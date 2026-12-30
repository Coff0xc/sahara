package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/atomicview"
)

const resource = "factory-production-output"

func TestLayoutRoundTrip(t *testing.T) {
	src, err := os.ReadFile("examples/dispatch.html")
	if err != nil {
		t.Fatal(err)
	}
	example, err := os.ReadFile("examples/" + resource + ".page.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := atomicview.ParsePage(example)
	if err != nil {
		t.Fatal(err)
	}
	got, err := importPage(resource, src)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("layout mismatch %v: %+v", err, got)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	write := func(name string, b []byte) {
		if err := os.WriteFile(name, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("input.html", src)
	if run([]string{"edit", resource, "input.html", "draft.html"}) == nil {
		t.Fatal("missing authorization")
	}
	if err := run([]string{"edit", "--authorized", resource, "input.html", "draft.html"}); err != nil {
		t.Fatal(err)
	}
	doc, err := os.ReadFile("draft.html")
	if err != nil || bytes.Contains(doc, []byte("样例标题")) || !bytes.Contains(doc, []byte("sha256-"+hash(script))) || bytes.Contains(doc, []byte("{{")) {
		t.Fatal("editor data or CSP")
	}
	write("export.json", example)
	if err := os.Mkdir("private", 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"install", "export.json", "private"}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	if run(args) == nil {
		t.Fatal("overwrite")
	}
	t.Setenv("SAHARA_COMPONENT_DIR", filepath.Join(dir, "private"))
	view := atomicview.PageTemplate(resource)
	if !strings.Contains(view, "ap-cobalt") || strings.Count(view, "data-area=") != 6 {
		t.Fatal("no installed layout")
	}
	file := filepath.Join("private", resource+".page.json")
	got.View = "list"
	data, _ := json.Marshal(got)
	write(file, data)
	if !strings.Contains(atomicview.PageTemplate(resource), "ap-list") {
		t.Fatal("reload")
	}
	got.Resource = "factory-quality-inspections"
	data, _ = json.Marshal(got)
	write(file, data)
	if atomicview.PageTemplate(resource) != "" {
		t.Fatal("resource mismatch")
	}
	write(file, bytes.Repeat([]byte(" "), atomicview.MaxBytes+1))
	if atomicview.PageTemplate(resource) != "" {
		t.Fatal("oversized")
	}
	for _, path := range []string{"../file.json", "a/../b.json", "https://invalid.local/source.json"} {
		if run([]string{"check", path}) == nil {
			t.Fatal("unexpected path")
		}
	}
}

func TestLayoutRejectsUnsupportedInput(t *testing.T) {
	src, err := os.ReadFile("examples/dispatch.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{`<script></script>`, `<div onclick="x"></div>`, `<img src="/example"/>`, `<form></form>`, `<iframe/>`, `<div style="background:url(x)"/>`, `<nav/>`, `<div data-area="other"/>`, `<div xmlns="https://invalid.local"/>`} {
		data := strings.Replace(string(src), "</main>", tag+"</main>", 1)
		if _, err := importPage(resource, []byte(data)); err == nil {
			t.Fatalf("accepted %s", tag)
		}
	}
}
