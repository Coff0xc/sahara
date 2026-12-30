package atomicview

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// These assets participate in the same fixed hashes as the built-in page.
// A layout can never add a stylesheet, script, handler or text fragment.
//
//go:embed page_layout.css
var PageCSS string

//go:embed page_layout.js
var PageJS string

type PageBlock struct {
	Slot string `json:"slot"`
	Span int    `json:"span"`
}

type PageLayout struct {
	Version    int         `json:"version"`
	Authorized bool        `json:"authorized"`
	Synthetic  bool        `json:"synthetic"`
	Resource   string      `json:"resource"`
	Palette    string      `json:"palette"`
	Gap        int         `json:"gap"`
	View       string      `json:"view"`
	Blocks     []PageBlock `json:"blocks"`
}

func (p PageLayout) Validate() error {
	if p.Version != 1 || !p.Authorized || !p.Synthetic || !bizsim.Registered(p.Resource) {
		return errors.New("expected an authorized synthetic page for a registered resource")
	}
	switch p.Palette {
	case "teal", "cobalt", "plum", "ochre", "forest":
	default:
		return errors.New("unsupported page palette")
	}
	if p.View != "board" && p.View != "list" || p.Gap != 8 && p.Gap != 16 && p.Gap != 24 {
		return errors.New("expected board/list and 8, 16 or 24 px gap")
	}
	minSpan := map[string]int{"title": 3, "toolbar": 3, "filters": 4, "summary": 3, "history": 3, "board": 6}
	for _, b := range p.Blocks {
		if minSpan[b.Slot] == 0 || b.Span < minSpan[b.Slot] || b.Span > 12 {
			return errors.New("invalid or repeated page slot or span")
		}
		delete(minSpan, b.Slot)
	}
	if len(minSpan) != 0 {
		return errors.New("all six page slots are required")
	}
	return nil
}

func ParsePage(data []byte) (PageLayout, error) {
	var p PageLayout
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if len(data) > MaxBytes || !utf8.Valid(data) || !json.Valid(data) || !checkTokens(json.NewDecoder(bytes.NewReader(data)), 0) || d.Decode(&p) != nil {
		return PageLayout{}, malformed
	}
	if err := p.Validate(); err != nil {
		return PageLayout{}, err
	}
	return p, nil
}

// PageTemplate always rechecks the file, including the exact resource alias.
func PageTemplate(resource string) string {
	data := readLocalBundle(resource, ".page.json")
	if len(data) == 0 {
		return ""
	}
	p, err := ParsePage(data)
	if err != nil || p.Resource != resource {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, `<template id="atomic-page"><div class="ap-grid ap-%s ap-gap%d ap-%s">`, p.Palette, p.Gap, p.View)
	for _, b := range p.Blocks {
		fmt.Fprintf(&out, `<div class="ap-block ap-w%d" data-area="%s"></div>`, b.Span, b.Slot)
	}
	out.WriteString("</div></template>")
	return out.String()
}
