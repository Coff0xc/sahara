package atomicview

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ImportHTML accepts only an explicitly authorized, well-formed fragment.
// Parse into the same closed model as JSON. No original markup, attributes,
// text or style declarations are carried through to the renderer.
func ImportHTML(resource string, data []byte, authorized bool) (View, error) {
	if !authorized || len(data) > MaxBytes || !utf8.Valid(data) {
		return View{}, errors.New("expected an authorized UTF-8 HTML fragment up to 16 KiB")
	}
	c := component{Version: 1, Resource: resource, Authorized: true, Synthetic: true, Palette: "teal", Density: "normal", Radius: "soft", Bindings: map[string]string{}}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var stack []*node
	count, fields, actions := 0, 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return View{}, errors.New("expected balanced HTML with quoted attributes and closed elements")
		}
		switch t := token.(type) {
		case xml.StartElement:
			count++
			if count > 48 || len(stack) >= 6 {
				return View{}, errors.New("fragment exceeds layout limits")
			}
			attrs := map[string]string{}
			for _, a := range t.Attr {
				k := a.Name.Local
				if a.Name.Space != "" || attrs[k] != "" || a.Value == "" || !oneOf(k, "data-region data-palette data-accent data-density data-radius data-field data-action class type style") {
					return View{}, fmt.Errorf("unsupported or duplicate attribute at node %d", count)
				}
				attrs[k] = a.Value
			}
			n := new(node)
			if len(stack) == 0 {
				switch attrs["data-region"] {
				case "detail":
					if c.Layout.Kind != "" {
						return View{}, errors.New("duplicate detail")
					}
					n = &c.Layout
					if accent := attrs["data-accent"]; accent != "" {
						c.Palette = nearestPalette(accent)
						if c.Palette == "" || attrs["data-palette"] != "" {
							return View{}, errors.New("choose one #RRGGBB accent or named palette")
						}
					}
					if s := attrs["data-palette"]; s != "" {
						c.Palette = s
					}
					if s := attrs["data-density"]; s != "" {
						c.Density = s
					}
					if s := attrs["data-radius"]; s != "" {
						c.Radius = s
					}
				case "card":
					if c.Card != nil || hasTheme(attrs) {
						return View{}, errors.New("expected one card using the detail theme")
					}
					c.Card = n
				default:
					return View{}, errors.New("expected data-region detail or card")
				}
			} else {
				if attrs["data-region"] != "" || hasTheme(attrs) {
					return View{}, errors.New("theme or region outside root")
				}
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, node{})
				n = &parent.Children[len(parent.Children)-1]
			}
			if t.Name.Space != "" || !n.fromElement(t.Name.Local, attrs) {
				return View{}, fmt.Errorf("unsupported element or style at node %d", count)
			}
			if key := attrs["data-field"]; key != "" {
				fields++
				n.Slot = "f" + strconv.Itoa(fields)
				c.Bindings[n.Slot] = key
			}
			if action := attrs["data-action"]; action != "" {
				actions++
				n.Slot = "a" + strconv.Itoa(actions)
				c.Bindings[n.Slot] = action
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 {
				return View{}, errors.New("unbalanced fragment")
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			// Labels and example values are always replaced by approved
			// captions or record fields. Container copy cannot be imported.
			if len(bytes.TrimSpace(t)) != 0 && (len(stack) == 0 || !oneOf(stack[len(stack)-1].Kind, "heading value metric badge action")) {
				return View{}, errors.New("only bound leaves may contain placeholder text")
			}
		case xml.Comment: // discarded
		default:
			return View{}, errors.New("instructions and declarations are not supported")
		}
	}
	if len(stack) != 0 || c.Layout.Kind == "" {
		return View{}, errors.New("missing complete detail region")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return View{}, err
	}
	return Compile(raw)
}

func hasTheme(a map[string]string) bool {
	return a["data-palette"] != "" || a["data-density"] != "" || a["data-radius"] != "" || a["data-accent"] != ""
}

// Match an authorized accent to fixed, legible foreground/wash pairs.
// Resolve ties in palette order; never retain the original colour string.
func nearestPalette(accent string) string {
	if len(accent) != 7 || accent[0] != '#' {
		return ""
	}
	rgb, err := hex.DecodeString(accent[1:])
	if err != nil {
		return ""
	}
	best, distance := "", 3*256*256
	for _, pair := range []struct {
		name    string
		r, g, b int
	}{
		{"teal", 0x12, 0x62, 0x57}, {"cobalt", 0x28, 0x55, 0xa0}, {"ochre", 0x8e, 0x49, 0x0e}, {"slate", 0x41, 0x4d, 0x62},
		{"plum", 0x78, 0x38, 0x6c}, {"forest", 0x34, 0x62, 0x2c}, {"brick", 0x98, 0x3f, 0x35}, {"indigo", 0x50, 0x43, 0x97},
	} {
		dr, dg, db := int(rgb[0])-pair.r, int(rgb[1])-pair.g, int(rgb[2])-pair.b
		if d := dr*dr + dg*dg + db*db; d < distance {
			best, distance = pair.name, d
		}
	}
	return best
}

func (n *node) fromElement(tag string, a map[string]string) bool {
	if tag != "button" && (a["data-action"] != "" || a["type"] != "") {
		return false
	}
	if a["data-field"] != "" {
		if !oneOf(tag, "span b strong em small p data td") {
			return false
		}
		n.Kind = "value"
		if tag == "strong" || tag == "b" {
			n.Kind = "metric"
		}
		if tag == "em" {
			n.Kind = "badge"
		}
		if class := a["class"]; class != "" {
			if !oneOf(class, "metric value badge") {
				return false
			}
			n.Kind = class
		}
		return a["style"] == ""
	}
	switch tag {
	case "article", "section", "div", "header", "footer", "aside", "main", "ul", "li", "table", "tbody", "tr":
		n.Kind = "stack"
		if oneOf(tag, "header footer tr") {
			n.Kind = "row"
		}
		layout := false
		for _, class := range strings.Fields(a["class"]) {
			switch {
			case oneOf(class, "stack row grid2 grid3 grid4 split side") && !layout:
				n.Kind = class
				layout = true
			case oneOf(class, "tint outline") && n.Tone == "":
				n.Tone = class
			default:
				return false
			}
		}
		return n.spacing(a["style"])
	case "h2", "h3", "h4":
		n.Kind = "heading"
	case "hr":
		n.Kind = "divider"
	case "button":
		if a["data-action"] == "" || a["type"] != "button" {
			return false
		}
		n.Kind = "action"
	default:
		return false
	}
	return a["class"] == "" && a["style"] == ""
}

// Each declaration maps to a finite built-in class. This is intentionally
// not a CSS parser: unsupported syntax rejects the entire fragment.
func (n *node) spacing(style string) bool {
	seen := map[string]bool{}
	values := map[string]*int{}
	for _, decl := range strings.Split(style, ";") {
		if strings.TrimSpace(decl) == "" {
			continue
		}
		name, value, ok := strings.Cut(decl, ":")
		name, value = strings.TrimSpace(name), strings.Join(strings.Fields(value), " ")
		if !ok || seen[name] {
			return false
		}
		seen[name] = true
		switch name {
		case "padding", "gap", "border-radius":
			if !strings.HasSuffix(value, "px") && value != "0" {
				return false
			}
			digits := strings.TrimSuffix(value, "px")
			i, err := strconv.Atoi(digits)
			if err != nil || i < 0 || i > 32 || strconv.Itoa(i) != digits {
				return false
			}
			values[name] = &i
		case "display":
			if !oneOf(value, "flex grid block") {
				return false
			}
			if value == "flex" && !seen["flex-direction"] {
				n.Kind = "row"
			}
		case "flex-direction":
			if !oneOf(value, "row column") {
				return false
			}
			if value == "column" {
				n.Kind = "stack"
			} else {
				n.Kind = "row"
			}
		case "grid-template-columns":
			switch value {
			case "1fr 1fr", "repeat(2, 1fr)":
				n.Kind = "grid2"
			case "1fr 1fr 1fr", "repeat(3, 1fr)":
				n.Kind = "grid3"
			case "1fr 1fr 1fr 1fr", "repeat(4, 1fr)":
				n.Kind = "grid4"
			case "2fr 1fr":
				n.Kind = "split"
			case "1fr 2fr":
				n.Kind = "side"
			default:
				return false
			}
		case "align-items":
			if value == "" {
				return false
			}
			n.Align = value
		default:
			return false
		}
	}
	n.Padding = values["padding"]
	n.Gap = values["gap"]
	n.Radius = values["border-radius"]
	return true
}
