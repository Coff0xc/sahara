package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/Coff0xc/sahara/internal/atomicview"
	"github.com/Coff0xc/sahara/internal/bizsim"
)

func TestLocalImportAndReplay(t *testing.T) {
	t.Setenv("SAHARA_COMPONENT_DIR", "")
	const file = "factory-production-output.json"
	data, err := os.ReadFile("../../internal/atomicview/components/" + file)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("card.json", data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"check", "card.json"}, {"import", "card.json", "."}, {"preview", file, "demo.html"}} {
		if err := run(args); err != nil {
			t.Fatal(args, err)
		}
	}
	for _, bad := range [][]string{
		{"check", "../card.json"}, {"check", "https://invalid.test/item.json"}, {"check", "//share/card.json"},
		{"import", "card.json", "."}, {"import", "card.json", ".."}, {"preview", file, "demo.html"},
		{"preview", file, "module.js"}, {"preview", file, "../bad.html"},
	} {
		if run(bad) == nil {
			t.Fatal("unexpectedly accepted", bad)
		}
	}
	page, err := os.ReadFile("demo.html")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(page, []byte(atomicview.Template("factory-production-output"))) ||
		!bytes.Contains(page, []byte("connect-src 'none'")) || !bytes.Contains(page, []byte(`"on_hand":"11"`)) ||
		!bytes.Contains(page, []byte(`"shipped":"11"`)) || bytes.Contains(page, []byte("fetch(")) {
		t.Fatal("preview must use embedded layout, local records and no transport")
	}
	for _, tag := range []string{"style", "script"} {
		_, rest, ok := strings.Cut(string(page), "<"+tag+">")
		code, _, closed := strings.Cut(rest, "</"+tag+">")
		if !ok || !closed || !strings.Contains(string(page), tag+"-src "+hash(code)) {
			t.Fatal("incorrect CSP hash", tag)
		}
	}
}

func TestConvertAndPreview(t *testing.T) {
	data, err := os.ReadFile("examples/production-panel.html")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("input.html", data, 0600); err != nil {
		t.Fatal(err)
	}
	const id = "factory-production-output"
	if run([]string{"convert", id, "input.html", "card.json"}) == nil {
		t.Fatal("missing authorization")
	}
	for _, args := range [][]string{
		{"convert", "--authorized", id, "input.html", "card.json"},
		{"import", "card.json", "."},
		{"preview", id + ".json", "demo.html"},
	} {
		if err := run(args); err != nil {
			t.Fatal(args, err)
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SAHARA_COMPONENT_DIR", dir)
	html, err := os.ReadFile("demo.html")
	template := atomicview.Template(id)
	if err != nil || !strings.Contains(template, `id="atomic-card"`) || !strings.Contains(template, "av-indigo") || !bytes.Contains(html, []byte(template)) {
		t.Fatal("missing imported card in preview or runtime", err)
	}
}

func TestSimulate(t *testing.T) {
	for _, resource := range bizsim.Resources() {
		t.Run(resource, func(t *testing.T) {
			frames, err := simulate(resource)
			if err != nil || len(frames) < 2 {
				t.Fatal("no replay", err)
			}
			if len(frames[0].Next) == 1 && frames[0].Next["cancel"] != 0 {
				t.Fatal("sample can only cancel")
			}
			for _, f := range frames {
				if len(f.Next) == 0 && len(f.Record.NextActions) > 0 {
					t.Errorf("no continuation at %s %s", f.Record.State, f.Record.NextActions)
				}
				for action, index := range f.Next {
					to := frames[index]
					if to.Command.Action != action || to.Command.ID != f.Record.ID || to.Record.Revision != f.Record.Revision+1 {
						t.Fatal("replay lost record or revision")
					}
				}
			}
			if resource == "factory-production-output" {
				index := 0
				for _, a := range []string{"inspect", "rework", "reinspect", "stock", "ship", "ship"} {
					next, ok := frames[index].Next[a]
					if !ok {
						t.Fatal("missing action", a)
					}
					index = next
				}
				end := frames[index].Record
				if end.State != "shipped" || end.Fields["shipped"] != "11" || end.Fields["scrap"] != "1" || end.Fields["on_hand"] != "0" {
					t.Fatal("inventory mismatch")
				}
			}
		})
	}
}

func TestOrdinaryMappingEditor(t *testing.T) {
	input, err := os.ReadFile("examples/ordinary.html")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.WriteFile("source.html", input, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"map", "--authorized", "factory-production-output", "source.html", "editor.html"}
	if run(append([]string{"map"}, args[2:]...)) == nil {
		t.Fatal("missing authorization")
	}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	if run(args) == nil {
		t.Fatal("overwrote editor")
	}
	data, err := os.ReadFile("editor.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(data)
	for _, s := range []string{"演练甲", "虚构业务样例", "复核结果", "<table", "fetch(", "innerHTML"} {
		if strings.Contains(page, s) {
			t.Fatal("source or unsafe operation copied", s)
		}
	}
	for _, s := range []string{"仅识别位置", "fields.on_hand", "appendAtomicView", "connect-src 'none'", "createObjectURL"} {
		if !strings.Contains(page, s) {
			t.Fatal("missing", s)
		}
	}
	for _, tag := range []string{"script", "style"} {
		_, body, ok := strings.Cut(page, "<"+tag+">")
		code, _, closed := strings.Cut(body, "</"+tag+">")
		if !ok || !closed || !strings.Contains(page, tag+"-src "+hash(code)) {
			t.Fatal("invalid CSP", tag)
		}
	}
}
