package atomicview

import (
	"errors"
	"fmt"
	"html"
	"strings"
	"unicode"

	"github.com/Coff0xc/sahara/internal/bizsim"
)

// Mapping holds only registry vocabulary, structural positions and closed
// choices. It is review input, not an installable component.
type Mapping struct {
	Resource        string
	Fields, Actions []string
	Captions        map[string]string
	Groups          []CandidateGroup
	Palette         string
	ActionLabels    string
}
type CandidateGroup struct {
	Type, Region string
	Layout       node
	Slots        []Candidate
}
type Candidate struct {
	Slot, Binding, Position, Reason string
}

type recognizer struct {
	Mapping
	vocabulary [2]map[string]string
	counts     [2]int
	exceeded   bool
}

func normalizeHint(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// Two distinct bindings sharing one caption must be disambiguated by the
// reviewer. Never infer an action from slot order or the displayed value.
func (r *recognizer) index(kind int, key, label string) {
	hint := normalizeHint(label)
	if hint == "" {
		return
	}
	if prior, ok := r.vocabulary[kind][hint]; ok && prior != key {
		key = ""
	}
	r.vocabulary[kind][hint] = key
}

var synonyms = map[string][]string{
	"id":             {"编号", "单号", "工单号", "批次号", "批号", "单据编号", "批次编号", "序号", "record id", "batch no", "batch id", "order id"},
	"state":          {"状态", "进度", "当前状态", "status", "stage"},
	"quantity":       {"件数", "总数", "总量", "数量", "批量", "qty", "count", "units"},
	"revision":       {"版本号", "version"},
	"fields.on_hand": {"库存", "在库数", "现存", "stock level"},
	"fields.shipped": {"发货数", "已出库"},
	"fields.line":    {"生产线"}, "fields.product": {"产品名称", "品名"},
	"fields.defects": {"缺陷", "缺陷数", "不良数"},
	"fields.scrap":   {"报废数"}, "fields.recovered": {"修复数", "返工合格数"},
	"inspect": {"检验", "检查", "质检", "开始质检", "inspection"},
	"rework":  {"完成返工"}, "stock": {"入库", "确认入库"}, "ship": {"出库", "发货", "确认发货"},
}

func Recognize(resource string, data []byte, authorized bool) (Mapping, error) {
	if !authorized {
		return Mapping{}, errors.New("authorization required")
	}
	cat, ok := lookup(resource)
	if !ok {
		return Mapping{}, errors.New("unsupported resource")
	}
	body, err := ParseStatic(data)
	if err != nil {
		return Mapping{}, err
	}
	r := recognizer{Mapping: Mapping{Resource: resource, Palette: "teal", Captions: map[string]string{}, ActionLabels: html.UnescapeString(cat.byState)}}
	r.Fields, r.Actions, _ = Bindings(resource)
	for i, keys := range [][]string{r.Fields, r.Actions} {
		r.vocabulary[i] = map[string]string{}
		for _, k := range keys {
			r.Captions[k] = html.UnescapeString(cat.caption(k))
			for _, label := range []string{k, strings.TrimPrefix(k, "fields."), r.Captions[k]} {
				r.index(i, k, label)
			}
			if cat.byState == "" || i == 0 {
				for _, alias := range synonyms[k] {
					r.index(i, k, alias)
				}
			}
		}
	}
	if p, ok := bizsim.Profile(resource); ok {
		for _, s := range p.Steps {
			if s.Action != "create" {
				r.index(1, s.Action, s.Label)
			}
		}
	}
	r.scan(body, nil)
	groups := r.Groups[:0]
	count, last, detail := 2, -1, false
	for _, g := range r.Groups {
		if len(g.Slots) == 0 {
			continue
		}
		count += 1 + len(g.Slots)
		for _, c := range g.Slots {
			if c.Slot[0] == 'f' {
				last = len(groups)
				detail = detail || g.Region == "detail"
				break
			}
		}
		groups = append(groups, g)
	}
	if count > 48 || r.exceeded {
		return Mapping{}, errors.New("too many slots or groups; select a smaller static fragment")
	}
	if last < 0 {
		return Mapping{}, errors.New("no business fields found; select a table, detail or record list")
	}
	if !detail {
		groups[last].Region = "detail"
	}
	r.Groups = groups
	return r.Mapping, nil
}

func (r *recognizer) match(n *StaticNode, label string, kind int) (string, string) {
	keys := r.vocabulary[kind]
	for _, s := range []string{label, n.Attr["aria-label"]} {
		if k := keys[normalizeHint(s)]; k != "" {
			return k, "标签与业务词典匹配"
		}
	}
	for _, s := range strings.Fields(n.Attr["class"] + " " + n.Attr["id"]) {
		if k := keys[normalizeHint(s)]; k != "" {
			return k, "结构标识与业务词典匹配"
		}
	}
	return "", "仅识别位置，需指定或忽略"
}

func (r *recognizer) add(g *CandidateGroup, n *StaticNode, label, pos string, action bool) {
	i, prefix, kind := 0, "f", "value"
	if action {
		i, prefix, kind = 1, "a", "action"
	}
	key, reason := r.match(n, label, i)
	if key == "state" {
		kind = "badge"
	} else if key == "quantity" || !action && oneOf(n.Tag, "strong b") {
		kind = "metric"
	}
	r.counts[i]++
	if r.counts[i] > 32 {
		r.exceeded = true
		return
	}
	slot := fmt.Sprintf("%s%d", prefix, r.counts[i])
	g.Slots = append(g.Slots, Candidate{slot, key, pos, reason})
	g.Layout.Children = append(g.Layout.Children, node{Kind: kind, Slot: slot})
}

func (r *recognizer) group(n *StaticNode, kind, region string) *CandidateGroup {
	g := CandidateGroup{Type: kind, Region: region, Layout: node{Kind: "stack"}}
	if kind == "表格" {
		g.Layout.Kind = "grid2"
	}
	style := n.Attr["style"]
	// A wrapper often holds a heading and delegates all grid sizing
	// to its definition list. Keep the inner grid when it is unambiguous.
	if style == "" {
		for _, c := range n.Children {
			if c.Tag == "dl" {
				style = c.Attr["style"]
				break
			}
		}
	}
	for _, d := range strings.Split(style, ";") {
		key, value, ok := strings.Cut(d, ":")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if oneOf(key, "gap padding border-radius display grid-template-columns flex-direction") {
			spacing := node{Kind: g.Layout.Kind}
			if !spacing.spacing(d) {
				continue
			}
			switch key {
			case "gap":
				g.Layout.Gap = spacing.Gap
			case "padding":
				g.Layout.Padding = spacing.Padding
			case "border-radius":
				g.Layout.Radius = spacing.Radius
			default:
				g.Layout.Kind = spacing.Kind
			}
		}
	}
	return &g
}

func descendants(n *StaticNode, tag string) []*StaticNode {
	var out []*StaticNode
	for _, c := range n.Children {
		if c.Tag == tag {
			out = append(out, c)
		} else if c.Tag != "table" {
			out = append(out, descendants(c, tag)...)
		}
	}
	return out
}

// A table is a prototype of one record. Preserve column order and take the
// union of record actions across example rows, without importing row values.
func (r *recognizer) table(n *StaticNode, g *CandidateGroup) {
	rows := descendants(n, "tr")
	if len(rows) == 0 {
		return
	}
	cells := make([][]*StaticNode, len(rows))
	for i, row := range rows {
		for _, c := range row.Children {
			if oneOf(c.Tag, "td th") {
				cells[i] = append(cells[i], c)
			}
		}
	}
	head := cells[0]
	vertical := len(head) == 2 && head[0].Tag == "th" && head[1].Tag == "td"
	if vertical {
		for i, pair := range cells {
			if len(pair) == 2 {
				pos := fmt.Sprintf("第 %d 行", i+1)
				buttons := descendants(pair[1], "button")
				if len(buttons) == 0 {
					r.add(g, pair[0], pair[0].PlainText(), pos, false)
				}
				for j, b := range buttons {
					r.add(g, b, b.PlainText(), fmt.Sprintf("%s · 按钮 %d", pos, j+1), true)
				}
			}
		}
		return
	}
	for i, h := range head {
		pos := fmt.Sprintf("第 %d 列", i+1)
		var seen = map[string]bool{}
		for rowIndex, values := range cells {
			if i >= len(values) {
				continue
			}
			for j, b := range descendants(values[i], "button") {
				label := b.PlainText()
				key, _ := r.match(b, label, 1)
				if key == "" {
					key = fmt.Sprintf("?%d:%s", j, normalizeHint(label))
				}
				if !seen[key] {
					r.add(g, b, label, fmt.Sprintf("%s · 行 %d 按钮 %d", pos, rowIndex+1, j+1), true)
					seen[key] = true
				}
			}
		}
		if len(seen) == 0 {
			label := ""
			if h.Tag == "th" || len(rows) > 1 {
				label = h.PlainText()
			}
			r.add(g, h, label, pos, false)
		}
	}
}

func (r *recognizer) scan(n *StaticNode, g *CandidateGroup) {
	if oneOf(n.Tag, "nav head title") || n.Attr["role"] == "search" {
		return
	}
	for _, decl := range strings.Split(n.Attr["style"], ";") {
		name, value, _ := strings.Cut(decl, ":")
		if oneOf(strings.TrimSpace(name), "color --accent") {
			if color := nearestPalette(strings.TrimSpace(value)); color != "" {
				r.Palette = color
			}
		}
	}
	if g == nil {
		kind, region := "", "detail"
		switch n.Tag {
		case "table":
			kind, region = "表格", "card"
		case "ul", "ol":
			kind, region = "列表", "card"
		case "article":
			kind, region = "卡片", "card"
		case "dl", "details":
			kind = "详情"
		}
		for _, word := range strings.Fields(strings.ToLower(n.Attr["class"] + " " + n.Attr["id"])) {
			switch word {
			case "card", "record", "item", "panel", "product-card", "order-card":
				kind, region = "卡片", "card"
			case "detail", "details", "record-detail":
				kind = "详情"
			case "toolbar", "filters", "history":
				return
			}
		}
		if kind == "" && n.Tag != "header" && n.Tag != "body" && n.Tag != "main" {
			for _, c := range n.Children {
				hint, _ := r.match(c, c.Text, 0)
				if oneOf(c.Tag, "p span strong dt li") && (len(c.Children) > 0 || strings.ContainsAny(c.Text, "：:") || hint != "") {
					kind = "字段组"
					break
				}
			}
		}
		if kind == "" {
			for _, c := range n.Children {
				r.scan(c, nil)
			}
			return
		}
		g = r.group(n, kind, region)
		defer func() { r.Groups = append(r.Groups, *g) }()
	}
	pos := func(s string) string { return fmt.Sprintf("%s %d", s, len(g.Slots)+1) }
	switch n.Tag {
	case "table":
		r.table(n, g)
		return
	case "button", "a":
		r.add(g, n, n.PlainText(), pos("按钮"), true)
		return
	case "dt":
		r.add(g, n, n.PlainText(), pos("定义项"), false)
		return
	case "dd", "h1", "h2", "h3", "h4", "h5", "h6", "summary":
		return
	}
	if oneOf(n.Tag, "li p div section span strong small em b data time") {
		if k := strings.IndexAny(n.Text, ":："); k > 0 {
			r.add(g, n, n.Text[:k], pos("标签"), false)
			for _, b := range descendants(n, "button") {
				r.scan(b, g)
			}
			return
		}
		if len(n.Children) == 2 && oneOf(n.Children[0].Tag, "span small label b strong") && oneOf(n.Children[1].Tag, "em span strong b data time") {
			// Two independently keyed values are not a label/value pair.
			if k, _ := r.match(n.Children[1], "", 0); k != "" {
				for _, child := range n.Children {
					r.scan(child, g)
				}
				return
			}
			r.add(g, n.Children[0], n.Children[0].PlainText(), pos("成对字段"), false)
			return
		}
		if len(n.Children) == 0 {
			key, _ := r.match(n, "", 0)
			if key != "" || n.Tag == "li" {
				r.add(g, n, "", pos("字段"), false)
			}
			return
		}
	}
	if oneOf(n.Tag, "ul ol") && len(n.Children) > 1 && len(n.Children[0].Children) > 1 {
		// Process only one instance of repeated item cards, not key/value lists.
		first := n.Children[0]
		if len(descendants(first, "button")) > 0 || len(descendants(first, "p")) > 0 {
			r.scan(first, g)
			return
		}
	}
	for _, c := range n.Children {
		r.scan(c, g)
	}
}
