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
	Slot     string      `json:"slot"`
	Span     int         `json:"span"`
	Children []PageBlock `json:"children,omitempty"`
}

type PageLayout struct {
	Version    int         `json:"version"`
	Authorized bool        `json:"authorized"`
	Synthetic  bool        `json:"synthetic"`
	Resource   string      `json:"resource"`
	Palette    string      `json:"palette"`
	Gap        int         `json:"gap"`
	View       string      `json:"view"`
	Columns    []int       `json:"columns,omitempty"`
	Blocks     []PageBlock `json:"blocks"`
}

func (p PageLayout) Validate() error {
	if (p.Version != 1 && p.Version != 2) || !p.Authorized || !p.Synthetic || !bizsim.Registered(p.Resource) {
		return errors.New("expected an authorized synthetic page for a registered resource")
	}
	switch p.Palette {
	case "teal", "cobalt", "plum", "ochre", "forest":
	default:
		return errors.New("unsupported page palette")
	}
	if p.View != "board" && p.View != "list" && !(p.Version == 2 && p.View == "table") || p.Gap != 8 && p.Gap != 16 && p.Gap != 24 {
		return errors.New("unsupported page view or gap")
	}
	minSpan := map[string]int{"title": 3, "toolbar": 3, "filters": 4, "summary": 3, "history": 3, "board": 6}
	if p.Columns != nil && (p.View != "table" || len(p.Columns) != 3 ||
		min(p.Columns[0], p.Columns[1], p.Columns[2]) < 3 || max(p.Columns[0], p.Columns[1], p.Columns[2]) > 6 ||
		p.Columns[0]+p.Columns[1]+p.Columns[2] != 12) {
		return errors.New("expected three table columns totalling 12")
	}
	if p.Version == 2 {
		minSpan["navigation"] = 3
	}
	var accept func([]PageBlock, int) bool
	accept = func(blocks []PageBlock, depth int) bool {
		if depth > 3 || len(blocks) == 0 {
			return false
		}
		for _, b := range blocks {
			if b.Span < 3 || b.Span > 12 {
				return false
			}
			if p.Version == 2 && (b.Slot == "group" || b.Slot == "sidebar") {
				if !accept(b.Children, depth+1) {
					return false
				}
				continue
			}
			if b.Children != nil || minSpan[b.Slot] == 0 || b.Span < minSpan[b.Slot] {
				return false
			}
			delete(minSpan, b.Slot)
		}
		return true
	}
	if !accept(p.Blocks, 0) {
		return errors.New("invalid page group, repeated slot or unsupported span")
	}
	delete(minSpan, "navigation")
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
		return PageLayout{}, errMalformed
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
	fmt.Fprintf(&out, `<template id="atomic-page"><div class="ap-grid ap-%s ap-gap%d ap-%s"`, p.Palette, p.Gap, p.View)
	if len(p.Columns) == 3 {
		fmt.Fprintf(&out, ` data-widths="%d %d %d"`, p.Columns[0], p.Columns[1], p.Columns[2])
	}
	out.WriteByte('>')
	writePageBlocks(&out, p.Blocks)
	out.WriteString("</div></template>")
	return out.String()
}

func writePageBlocks(out *strings.Builder, blocks []PageBlock) {
	for _, b := range blocks {
		if len(b.Children) > 0 {
			fmt.Fprintf(out, `<div class="ap-nest ap-%s ap-w%d">`, b.Slot, b.Span)
			writePageBlocks(out, b.Children)
			out.WriteString("</div>")
		} else {
			fmt.Fprintf(out, `<div class="ap-block ap-w%d" data-area="%s"></div>`, b.Span, b.Slot)
		}
	}
}
