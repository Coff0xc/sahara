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

func TestLayoutOrdinaryHTML(t *testing.T) {
	src, err := os.ReadFile("examples/workbench.html")
	if err != nil {
		t.Fatal(err)
	}
	p, signals, err := analyze(resource, src)
	if err != nil {
		t.Fatal(err)
	}
	if p.Version != 2 || p.View != "table" || !reflect.DeepEqual(p.Columns, []int{6, 3, 3}) || len(p.Blocks) != 2 {
		t.Fatalf("unexpected table geometry: %+v", p)
	}
	columns := p.Blocks[1].Children
	if len(columns) != 2 || columns[0].Slot != "sidebar" || columns[0].Span != 3 || columns[1].Span != 9 ||
		signals["navigation"] != "nav" || signals["summary"] != "metrics" || signals["history"] != "history" {
		t.Fatalf("unexpected page: %+v %v", columns, signals)
	}
	data, _ := json.Marshal(p)
	doc := editorPage(data, signals)
	for _, forbidden := range []string{"DEMO-A001", "离线演练样本", "本班产量", "按编号查找", "<script src", "{{SIGNALS}}"} {
		if bytes.Contains(data, []byte(forbidden)) || bytes.Contains(doc, []byte(forbidden)) {
			t.Fatalf("source data or unresolved editor token %q", forbidden)
		}
	}
	dir := t.TempDir()
	t.Setenv("SAHARA_COMPONENT_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, resource+".page.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	view := atomicview.PageTemplate(resource)
	for _, want := range []string{"ap-table", "ap-sidebar ap-w3", "ap-group ap-w9", `data-widths="6 3 3"`, `data-area="navigation"`} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %s in %s", want, view)
		}
	}
	for _, change := range [][2]string{
		{`"version":2`, `"version":1`}, {`"slot":"group"`, `"slot":"html"`},
		{`"slot":"navigation"`, `"slot":"title"`}, {`"columns":[6,3,3]`, `"columns":[9,2,1]`},
		{`"columns":[6,3,3]`, `"columns":[3]`}, {`"view":"table"`, `"view":"list"`},
	} {
		x := strings.Replace(string(data), change[0], change[1], 1)
		if _, err := atomicview.ParsePage([]byte(x)); err == nil {
			t.Fatalf("accepted %s", x)
		}
	}
}

func TestLayoutAutoCompletion(t *testing.T) {
	for _, sample := range []struct{ html, view string }{
		{"<main><article>A</article><article>B</article></main>", "board"},
		{"<section><ul><li>sample</li></ul></section>", "list"},
		{"<table><tr><td>sample</td></tr></table>", "table"},
	} {
		p, signals, err := analyze(resource, []byte(sample.html))
		if err != nil || p.View != sample.view || signals["history"] != "added" || len(p.Blocks) != 6 {
			t.Fatalf("%s: %+v %v", sample.html, p, err)
		}
	}
	for _, bad := range []string{"<form/>", "<script/>", "<h1>登录</h1>", `<button onclick="x">text</button>`, `<a href="https://example.invalid">text</a>`} {
		if _, err := importPage(resource, []byte("<main>"+bad+"<table></table></main>")); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}
