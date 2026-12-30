package atomicview

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

const panel = `<section data-region="detail" data-palette="forest" style="gap: 11px">
  <div class="outline" style="padding: 4px; display:grid; grid-template-columns: 2fr 1fr; border-radius: 5px">
    <span data-field="id">discarded text</span>
    <strong data-field="fields.priority">example value</strong>
  </div>
  <button type="button" data-action="assign">discarded button</button>
</section>
<article data-region="card"><em data-field="state">example state</em></article>`

func TestFragmentAndHotLoad(t *testing.T) {
	const resource = "gov-service-requests"
	auto, err := ImportHTML(resource, []byte(strings.Replace(panel, `data-palette="forest"`, `data-accent="#34622D"`, 1)), true)
	if err != nil {
		t.Fatal(err)
	}
	v, err := ImportHTML(resource, []byte(panel), true)
	if err != nil {
		t.Fatal(err)
	}
	if auto.Template() != v.Template() {
		t.Fatal("accent did not resolve to the approved palette")
	}
	for _, s := range []string{`id="atomic-view"`, `class="av-stack av-g11"`, `av-split av-outline av-p4 av-r5`, `data-atom-field="fields.priority"`, `data-atom-action="assign"`, `id="atomic-card"`} {
		if !strings.Contains(v.Template(), s) {
			t.Fatalf("missing %q", s)
		}
	}
	for _, s := range []string{"discarded", "example", "style=", "<article", "<script"} {
		if strings.Contains(v.Template()+string(v.JSON()), s) {
			t.Fatalf("carried input %q", s)
		}
	}
	dir := t.TempDir()
	t.Setenv("SAHARA_COMPONENT_DIR", dir)
	file := filepath.Join(dir, resource+".json")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(v.JSON())
	if Template(resource) != v.Template() {
		t.Fatal("runtime differs from preview")
	}
	updated, err := ImportHTML(resource, []byte(strings.Replace(panel, "forest", "plum", 1)), true)
	if err != nil {
		t.Fatal(err)
	}
	write(updated.JSON())
	if Template(resource) != updated.Template() || v.Template() == updated.Template() {
		t.Fatal("refresh failed")
	}
	for _, bad := range []string{panel, strings.Repeat("x", MaxBytes+1), strings.Replace(desk, resource, "hospitality-service-desk", 1)} {
		write([]byte(bad))
		if Template(resource) != templates[resource] {
			t.Fatal("failed to discard invalid override")
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if Template(resource) != templates[resource] {
		t.Fatal("stale template")
	}
	if err := os.Symlink(filepath.Join(dir, "other.json"), file); err == nil {
		if err := os.WriteFile(filepath.Join(dir, "other.json"), v.JSON(), 0600); err != nil {
			t.Fatal(err)
		}
		if Template(resource) != templates[resource] {
			t.Fatal("followed link")
		}
	}
}

func TestRejectUnsafeFragments(t *testing.T) {
	const id = "gov-service-requests"
	if _, err := ImportHTML(id, []byte(panel), false); err == nil {
		t.Fatal("no authorization")
	}
	for _, bad := range []string{
		`<form/>`, `<input type="password"/>`, `<img src="asset"/>`, `<script/>`, `<iframe/>`, `<style/>`,
		`<a href="other">a</a>`, `<svg/>`, `<div onclick="action"/>`, `<div class="unexpected"/>`,
		`<div style="background:url(other)"/>`, `<div style="gap:33px"/>`, `<div style="gap:1px;gap:2px"/>`,
		`<span data-field="fields.password"/>`, `<span data-field="id" data-field="state"/>`,
		`<button type="submit" data-action="assign"/>`, `<button type="button" data-action="workspace_create"/>`,
		`<span data-field="fields.on_hand"/>`, `<div>unmapped copy</div>`, `<div style="display:none"/>`,
		`<div data-region="card"/>`, `<?xml version="1.0"?>`, `<!DOCTYPE div>`,
	} {
		input := strings.Replace(panel, "</section>", bad+"</section>", 1)
		if _, err := ImportHTML(id, []byte(input), true); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestRecipeFragments(t *testing.T) {
	for _, id := range bizsim.Resources() {
		p, ok := bizsim.Profile(id)
		if !ok {
			continue
		}
		for _, s := range p.Steps {
			if s.Action == "create" {
				continue
			}
			data := `<div data-region="detail"><b data-field="fields.available"/><button type="button" data-action="` + s.Action + `"/></div>`
			v, err := ImportHTML(id, []byte(data), true)
			if err != nil || !strings.Contains(v.Template(), "data-actions=") {
				t.Fatalf("%s %s: %v", id, s.Action, err)
			}
			break
		}
	}
}
