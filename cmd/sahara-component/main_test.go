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

func TestSimulate(t *testing.T) {
	for _, resource := range bizsim.Resources() {
		t.Run(resource, func(t *testing.T) {
			frames, err := simulate(resource)
			if err != nil || len(frames) < 2 {
				t.Fatal("no replay", err)
			}
			for _, f := range frames {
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
