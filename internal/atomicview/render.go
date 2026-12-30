package atomicview

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

//go:embed components/*.json
var components embed.FS

//go:embed view.css
var baseCSS string

// Fixed classes keep component choices out of inline styles and CSP hashes.
var CSS = func() string {
	var css strings.Builder
	css.WriteString(baseCSS)
	for i := 0; i <= 32; i++ {
		fmt.Fprintf(&css, "\n.av-card .av-g%[1]d{gap:%[1]dpx}.av-card .av-p%[1]d{padding:%[1]dpx}.av-card .av-r%[1]d{border-radius:%[1]dpx}", i)
	}
	return css.String()
}()

//go:embed view.js
var JS string

var templates = loadViews(components)

// Only known resources are used as filenames. Aliases share business rules
// but not installation rights. Invalid cards leave the regular page intact.
func loadViews(source fs.FS) map[string]string {
	result := make(map[string]string)
	for _, resource := range bizsim.Resources() {
		data, err := fs.ReadFile(source, "components/"+resource+".json")
		if err != nil {
			continue
		}
		if v, err := Compile(data); err == nil && v.Resource() == resource {
			result[resource] = v.Template()
		}
	}
	return result
}

func (c component) render(cat catalog) string {
	var out strings.Builder
	var draw func(node)
	draw = func(n node) {
		b := c.Bindings[n.Slot]
		switch n.Kind {
		case "stack", "row", "grid2", "grid3", "grid4", "split", "side":
			class := "av-" + n.Kind
			if n.Tone != "" {
				class += " av-" + n.Tone
			}
			if n.Align != "" {
				class += " av-align-" + n.Align
			}
			if n.Gap != nil {
				class += fmt.Sprintf(" av-g%d", *n.Gap)
			}
			if n.Padding != nil {
				class += fmt.Sprintf(" av-p%d", *n.Padding)
			}
			if n.Radius != nil {
				class += fmt.Sprintf(" av-r%d", *n.Radius)
			}
			fmt.Fprintf(&out, `<div class="%s">`, class)
			for _, child := range n.Children {
				draw(child)
			}
			out.WriteString("</div>")
		case "heading":
			fmt.Fprintf(&out, `<strong class="av-heading"><span aria-hidden="true">%s</span> %s</strong>`, cat.icon, cat.title)
		case "divider":
			out.WriteString(`<hr class="av-divider">`)
		case "value", "metric", "badge":
			fmt.Fprintf(&out, `<div class="av-%s"><span>%s</span><b data-atom-field="%s">—</b></div>`, n.Kind, cat.caption(b), b)
		case "action":
			fmt.Fprintf(&out, `<button type="button" class="av-action" data-atom-action="%s">%s</button>`, b, cat.caption(b))
		}
	}
	region := func(id string, layout node) {
		fmt.Fprintf(&out, `<template id="%s"`, id)
		if cat.byState != "" {
			fmt.Fprintf(&out, ` data-actions="%s"`, cat.byState)
		}
		fmt.Fprintf(&out, `><section class="av-card av-%s av-%s av-%s"><strong class="av-mark">模拟业务 · 虚构数据</strong>`, c.Palette, c.Density, c.Radius)
		draw(layout)
		out.WriteString("</section></template>")
	}
	region("atomic-view", c.Layout)
	if c.Card != nil {
		region("atomic-card", *c.Card)
	}
	return out.String()
}
