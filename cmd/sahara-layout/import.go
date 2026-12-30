package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Coff0xc/sahara/internal/atomicview"
)

const maxSource = 64 << 10

var invalidSource = errors.New("expected a balanced static layout with six built-in areas and supported attributes only")

// Read only a constrained, balanced HTML skeleton. No page parser, CSS engine,
// URLs, external entities, or source strings reach the editor or runtime.
func importPage(resource string, data []byte) (atomicview.PageLayout, error) {
	p := atomicview.PageLayout{Version: 1, Authorized: true, Synthetic: true, Resource: resource, Palette: "teal", Gap: 16, View: "board"}
	if len(data) > maxSource || !utf8.Valid(data) {
		return p, invalidSource
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	count, depth, slotDepth := 0, 0, 0
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return p, invalidSource
		}
		switch v := tok.(type) {
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(v)) > 0 {
				return p, invalidSource
			}
		case xml.Comment:
		case xml.EndElement:
			if depth == slotDepth {
				slotDepth = 0
			}
			depth--
		case xml.StartElement:
			count++
			depth++
			tag := v.Name.Local
			if v.Name.Space != "" || count > 256 || depth > 12 || depth == 1 && (count != 1 || tag != "main") {
				return p, invalidSource
			}
			switch tag {
			case "main":
				if depth != 1 {
					return p, invalidSource
				}
			case "div", "section", "header", "nav", "aside", "article", "h1", "h2", "h3", "p", "span", "strong", "small", "ul", "ol", "li", "table", "thead", "tbody", "tr", "td", "th":
			default:
				return p, invalidSource
			}
			attrs := map[string]string{}
			for _, a := range v.Attr {
				k := a.Name.Local
				if a.Name.Space != "" || attrs[k] != "" || a.Value == "" {
					return p, invalidSource
				}
				switch k {
				case "id", "class", "style":
				case "data-area", "data-span":
					if depth == 1 {
						return p, invalidSource
					}
				case "data-palette", "data-gap", "data-view":
					if depth != 1 {
						return p, invalidSource
					}
				default:
					return p, invalidSource
				}
				attrs[k] = a.Value
			}
			if depth == 1 {
				if !theme(&p, attrs) {
					return p, invalidSource
				}
				continue
			}
			if slotDepth > 0 {
				if attrs["style"] != "" || attrs["data-area"] != "" || attrs["data-span"] != "" {
					return p, invalidSource
				}
				continue
			}
			area := attrs["data-area"]
			if area == "" {
				for _, hint := range strings.Fields(attrs["id"] + " " + attrs["class"]) {
					switch hint {
					case "title", "toolbar", "filters", "summary", "history", "board":
						area = hint
					case "page-title":
						area = "title"
					case "tools":
						area = "toolbar"
					case "list":
						area = "board"
					}
					if area != "" {
						break
					}
				}
			}
			if area == "" {
				area = map[string]string{"h1": "title", "nav": "filters", "aside": "history", "table": "board"}[tag]
			}
			if area == "" {
				if attrs["style"] != "" || attrs["data-span"] != "" {
					return p, invalidSource
				}
				continue
			}
			span := width(attrs)
			if span < 1 {
				return p, invalidSource
			}
			if tag == "table" && attrs["data-area"] == "" && area == "board" {
				p.View = "list"
			}
			p.Blocks = append(p.Blocks, atomicview.PageBlock{Slot: area, Span: span})
			slotDepth = depth
		default:
			return p, invalidSource
		}
	}
	if depth != 0 {
		return p, invalidSource
	}
	return p, p.Validate()
}

func theme(p *atomicview.PageLayout, a map[string]string) bool {
	if a["data-palette"] != "" {
		p.Palette = a["data-palette"]
	}
	if a["data-gap"] != "" {
		p.Gap, _ = strconv.Atoi(a["data-gap"])
	}
	if a["data-view"] != "" {
		p.View = a["data-view"]
	}
	for _, item := range strings.Split(a["style"], ";") {
		if strings.TrimSpace(item) == "" {
			continue
		}
		name, v, ok := strings.Cut(item, ":")
		if !ok {
			return false
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(name) {
		case "display":
			if v != "grid" {
				return false
			}
		case "gap":
			if !strings.HasSuffix(v, "px") {
				return false
			}
			n, err := strconv.Atoi(strings.TrimSuffix(v, "px"))
			if err != nil || n < 4 || n > 32 {
				return false
			}
			p.Gap = 8
			if n >= 12 {
				p.Gap = 16
			}
			if n >= 20 {
				p.Gap = 24
			}
		case "color", "--accent":
			if len(v) != 7 || v[0] != '#' {
				return false
			}
			color, err := strconv.ParseUint(v[1:], 16, 24)
			if err != nil {
				return false
			}
			best := 1 << 30
			for _, swatch := range []struct {
				name    string
				r, g, b int
			}{
				{"teal", 9, 93, 98}, {"cobalt", 36, 75, 149}, {"plum", 113, 53, 118}, {"ochre", 136, 71, 20}, {"forest", 39, 98, 59},
			} {
				r, g, b := int(color>>16)-swatch.r, int(color>>8&255)-swatch.g, int(color&255)-swatch.b
				if d := r*r + g*g + b*b; d < best {
					best = d
					p.Palette = swatch.name
				}
			}
		default:
			return false
		}
	}
	return true
}

func width(a map[string]string) int {
	span := a["data-span"]
	for _, c := range strings.Fields(a["class"]) {
		if strings.HasPrefix(c, "col-") && span == "" {
			span = strings.TrimPrefix(c, "col-")
		}
	}
	if a["style"] != "" {
		name, v, _ := strings.Cut(strings.TrimSuffix(strings.TrimSpace(a["style"]), ";"), ":")
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(name) {
		case "grid-column":
			if !strings.HasPrefix(v, "span ") {
				return 0
			}
			span = strings.TrimSpace(strings.TrimPrefix(v, "span "))
		case "width":
			if !strings.HasSuffix(v, "%") {
				return 0
			}
			n, err := strconv.Atoi(strings.TrimSuffix(v, "%"))
			if err != nil || n < 1 || n > 100 {
				return 0
			}
			return (12*n + 50) / 100
		default:
			return 0
		}
	}
	if span == "" {
		return 12
	}
	n, _ := strconv.Atoi(span)
	return n
}
