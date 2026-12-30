package main

import (
	"errors"
	"strconv"
	"strings"

	"github.com/Coff0xc/sahara/internal/atomicview"
)

const maxSource = atomicview.MaxStaticBytes

var errInvalidSource = errors.New("expected a static business layout with recognizable records")

type element = atomicview.StaticNode
type block = atomicview.PageBlock

// Only the fixed kind is exported to the editor. The node is transient.
type signal struct {
	source *element
	kind   string
	rank   int
}

type scan struct {
	chosen   map[string]signal
	explicit map[string]bool
	slots    map[*element]string
	styles   map[*element]map[string]string
	table    *element
}

func importPage(resource string, data []byte) (atomicview.PageLayout, error) {
	page, _, err := analyze(resource, data)
	return page, err
}

func analyze(resource string, data []byte) (atomicview.PageLayout, map[string]string, error) {
	p := atomicview.PageLayout{Version: 2, Authorized: true, Synthetic: true, Resource: resource, Palette: "teal", Gap: 16, View: "board"}
	root, err := atomicview.ParseStatic(data)
	if err != nil {
		return p, nil, err
	}
	s := scan{chosen: map[string]signal{}, explicit: map[string]bool{}, slots: map[*element]string{}, styles: map[*element]map[string]string{}}
	if !s.inspect(root, false) {
		return p, nil, errInvalidSource
	}
	if s.table != nil {
		p.View = "table"
	} else if s.chosen["board"].kind == "list" {
		p.View = "list"
	}
	if len(root.Children) == 1 && root.Children[0].Tag == "main" {
		root = root.Children[0]
	}
	theme(&p, root.Attr, s.styles[root])
	if s.chosen["board"].source == nil {
		return p, nil, errInvalidSource
	}
	evidence := map[string]string{}
	for key, c := range s.chosen {
		s.slots[c.source] = key
		evidence[key] = c.kind
	}
	p.Blocks = s.blocks(root, 0)
	if slot := s.slots[root]; slot != "" {
		p.Blocks = append([]block{{Slot: slot, Span: 12}}, p.Blocks...)
	}
	if p.View == "table" && s.table != nil {
		p.Columns = tableWidths(s.table)
	}
	// Complete absent controls without inventing source nodes or losing operations.
	var before, after []block
	for _, slot := range []string{"title", "toolbar", "filters", "summary", "history"} {
		if evidence[slot] != "" {
			continue
		}
		b := block{Slot: slot, Span: 12}
		if slot == "history" {
			after = append(after, b)
		} else {
			before = append(before, b)
		}
		evidence[slot] = "added"
	}
	p.Blocks = append(append(before, p.Blocks...), after...)
	if len(p.Blocks) == 6 && len(before)+len(after) == 0 && p.View != "table" && len(s.chosen) == 6 {
		flat := true
		for _, b := range p.Blocks {
			flat = flat && len(b.Children) == 0
		}
		if flat {
			p.Version = 1
		}
	}
	return p, evidence, p.Validate()
}

func (s *scan) inspect(n *element, side bool) bool {
	a := n.Attr
	style := map[string]string{}
	for _, part := range strings.Split(strings.ToLower(a["style"]), ";") {
		if k, v, ok := strings.Cut(part, ":"); ok {
			style[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	s.styles[n] = style
	slot, kind, score := "", "", 0
	offer := func(key, why string, rank int) {
		if rank > score {
			slot, kind, score = key, why, rank
		}
	}
	if k, ok := a["data-area"]; ok {
		switch k {
		case "title", "toolbar", "filters", "summary", "history", "board", "navigation":
		default:
			return false
		}
		if s.explicit[k] {
			return false
		}
		s.explicit[k] = true
		offer(k, "marked", 100)
	}
	if a["data-span"] != "" {
		width, err := strconv.Atoi(a["data-span"])
		if err != nil || width < 3 || width > 12 {
			return false
		}
	}
	side = side || n.Tag == "aside"
	for _, k := range strings.FieldsFunc(strings.ToLower(a["role"]+" "+a["class"]+" "+a["id"]), func(c rune) bool { return c == ' ' || c == '-' || c == '_' }) {
		switch k {
		case "toolbar", "tools", "actions":
			offer("toolbar", "toolbar", 80)
		case "search", "filters", "filter":
			offer("filters", "filter", 85)
		case "history", "timeline", "activity", "log":
			offer("history", "history", 85)
		case "summary", "stats", "overview", "kpi", "metrics":
			offer("summary", "summary", 85)
		case "title", "heading":
			offer("title", "heading", 80)
		case "navigation", "menu", "tabs":
			offer("navigation", "nav", 75)
		case "board", "records", "kanban", "list", "table":
			if !side {
				offer("board", "records", 55)
			}
		}
	}
	count := map[string]int{}
	for _, child := range n.Children {
		count[child.Tag]++
	}
	switch n.Tag {
	case "h1":
		offer("title", "heading", 90)
	case "header":
		offer("title", "heading", 35)
	case "h2":
		if !side {
			offer("title", "heading", 15)
		}
	case "nav":
		if len(n.Children) == 0 && n.Text == "" {
			if s.chosen["filters"].kind == "empty-nav" {
				return false
			}
			offer("filters", "empty-nav", 65)
		} else {
			offer("navigation", "nav", 85)
		}
	case "table":
		if !side {
			offer("board", "table", 95)
			if s.table == nil {
				s.table = n
			}
		}
	case "ul", "ol":
		if side {
			offer("history", "history", 55)
		} else if count["li"] >= 1 {
			offer("board", "list", 65)
		}
	case "aside":
		if count["nav"] == 0 {
			offer("history", "aside", 25)
		}
	case "dl":
		offer("summary", "metrics", 70)
	case "article":
		if !side {
			offer("board", "cards", 30)
		}
	}
	if count["article"] >= 2 {
		offer("board", "cards", 70)
	}
	if count["button"] > 0 && n.Tag != "nav" && n.Tag != "article" && !side {
		offer("toolbar", "buttons", 60)
	}
	if slot != "" && score > s.chosen[slot].rank {
		s.chosen[slot] = signal{n, kind, score}
	}
	// Row content cannot become a page command, navigation item, or summary.
	if n.Tag == "table" || n.Tag == "nav" || n.Tag == "ul" || n.Tag == "ol" || n.Tag == "dl" || kind == "cards" {
		return true
	}
	for _, child := range n.Children {
		if !s.inspect(child, side) {
			return false
		}
	}
	return true
}

// A source table may contain any number of columns. The application always
// binds identity, progress and actions. Keep ratios only for matching triples.
func tableWidths(n *element) []int {
	if n.Tag == "tr" || n.Tag == "colgroup" {
		if len(n.Children) != 3 {
			return nil
		}
		tracks := make([]string, 0, 3)
		for _, cell := range n.Children {
			for _, decl := range strings.Split(cell.Attr["style"], ";") {
				if key, value, ok := strings.Cut(decl, ":"); ok && strings.TrimSpace(key) == "width" {
					tracks = append(tracks, strings.TrimSpace(value))
					break
				}
			}
		}
		if len(tracks) == 3 {
			return columnSpans(strings.Join(tracks, " "))
		}
		return nil
	}
	for _, child := range n.Children {
		if cols := tableWidths(child); cols != nil {
			return cols
		}
	}
	return nil
}

func (s *scan) blocks(n *element, depth int) []block {
	var items []block
	style := s.styles[n]
	tracks := columnSpans(style["grid-template-columns"])
	for i, child := range n.Children {
		if s.styles[child] == nil {
			continue
		}
		inner := s.blocks(child, depth+1)
		slot := s.slots[child]
		span := width(child.Attr, s.styles[child])
		if span < 1 || span > 12 {
			span = 12
		}
		if span == 12 && len(tracks) > 0 {
			span = tracks[i%len(tracks)]
		}
		if span == 12 && style["display"] == "flex" && style["flex-direction"] != "column" && len(n.Children) > 1 {
			span = max(3, 12/len(n.Children))
		}
		if slot != "" {
			if slot == "board" {
				span = max(span, 6)
			}
			if slot == "filters" {
				span = max(span, 4)
			}
			leaf := block{Slot: slot, Span: max(3, span)}
			if len(inner) == 0 && (child.Tag != "aside" || len(child.Children) == 0 || depth >= 3) {
				items = append(items, leaf)
				continue
			}
			leaf.Span = 12
			inner = append([]block{leaf}, inner...)
		}
		if len(inner) == 0 {
			continue
		}
		if depth >= 3 {
			items = append(items, inner...)
			continue
		}
		if len(inner) == 1 && child.Tag != "aside" {
			if span < 12 && inner[0].Span == 12 {
				inner[0].Span = max(span, 3, map[string]int{"board": 6, "filters": 4}[inner[0].Slot])
			}
			items = append(items, inner[0])
			continue
		}
		group := "group"
		if child.Tag == "aside" {
			group = "sidebar"
		}
		items = append(items, block{Slot: group, Span: max(3, span), Children: inner})
	}
	return items
}

// Round cumulative boundaries so a 1fr/2fr or 1fr/1fr/2fr row totals 12.
func columnSpans(value string) []int {
	fields := strings.Fields(value)
	if len(fields) < 2 || len(fields) > 4 {
		return nil
	}
	weights := make([]int, len(fields))
	sum := 0
	for i, f := range fields {
		if !strings.HasSuffix(f, "fr") && !strings.HasSuffix(f, "%") {
			return nil
		}
		v, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSuffix(f, "fr"), "%"))
		if err != nil || v < 1 || v > 1000 {
			return nil
		}
		weights[i] = v
		sum += v
	}
	total, used := 0, 0
	for i, w := range weights {
		total += w
		end := min(12-3*(len(weights)-i-1), max(used+3, (total*12+sum/2)/sum))
		weights[i] = end - used
		used = end
	}
	return weights
}

func theme(p *atomicview.PageLayout, a, style map[string]string) {
	if a["data-palette"] != "" {
		p.Palette = a["data-palette"]
	}
	if a["data-view"] != "" {
		p.View = a["data-view"]
	}
	if a["data-gap"] != "" {
		p.Gap, _ = strconv.Atoi(a["data-gap"])
	}
	if gap := style["gap"]; strings.HasSuffix(gap, "px") {
		if n, err := strconv.Atoi(strings.TrimSuffix(gap, "px")); err == nil && n >= 4 && n <= 32 {
			p.Gap = 8
			if n >= 12 {
				p.Gap = 16
			}
			if n >= 20 {
				p.Gap = 24
			}
		}
	}
	for _, key := range []string{"--accent", "color"} {
		hex := style[key]
		if len(hex) != 7 || hex[0] != '#' {
			continue
		}
		color, err := strconv.ParseUint(hex[1:], 16, 24)
		if err != nil {
			continue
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
		break
	}
}

func width(a, style map[string]string) int {
	if span, ok := strings.CutPrefix(style["grid-column"], "span "); ok {
		n, _ := strconv.Atoi(strings.TrimSpace(span))
		return n
	}
	if fraction, ok := strings.CutSuffix(style["width"], "%"); ok {
		if v, err := strconv.ParseFloat(fraction, 64); err == nil && v > 0 && v <= 100 {
			return int(v*0.12 + 0.5)
		}
	}
	if a["data-span"] != "" {
		n, _ := strconv.Atoi(a["data-span"])
		return n
	}
	for _, class := range strings.Fields(a["class"]) {
		if strings.HasPrefix(class, "col-") {
			if n, err := strconv.Atoi(class[strings.LastIndexByte(class, '-')+1:]); err == nil {
				return n
			}
		}
	}
	return 12
}
