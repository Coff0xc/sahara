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
var CSS string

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

func Template(resource string) string { return templates[resource] }

func (c component) render(cat catalog) string {
	var out strings.Builder
	fmt.Fprintf(&out, `<template id="atomic-view"><section class="av-card av-%s av-%s av-%s"><strong class="av-mark">模拟业务 · 虚构数据</strong>`, c.Palette, c.Density, c.Radius)
	var draw func(node)
	draw = func(n node) {
		b := c.Bindings[n.Slot]
		switch n.Kind {
		case "stack", "row", "grid2", "grid3":
			class := "av-" + n.Kind
			if n.Tone != "" {
				class += " av-" + n.Tone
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
			fmt.Fprintf(&out, `<div class="av-%s"><span>%s</span><b data-atom-field="%s">—</b></div>`, n.Kind, caption(b), b)
		case "action":
			fmt.Fprintf(&out, `<button type="button" class="av-action" data-atom-action="%s">%s</button>`, b, caption(b))
		}
	}
	draw(c.Layout)
	out.WriteString("</section></template>")
	return out.String()
}
