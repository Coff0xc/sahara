package aisynthetic

import (
	"fmt"
	"slices"
	"strings"
)

// OrderQuery is rebuilt from the user turns of one request. It never retains
// message text or reads from a live ledger. Its zero value has no active query.
type OrderQuery struct {
	turns              int
	active, zh         bool
	filters            [3]int
	minCents, maxCents int
	page               int
	desc               bool
	view               string
	group, detail      int
	topic              string
	projection         map[string]lot
	notice             label
}

const (
	region = iota
	status
	product
	pageSize      = 4
	maxOrderTurns = 16
	maxTurnBytes  = 512
)

type label struct{ en, zh string }

func (l label) text(zh bool) string {
	if zh {
		return l.zh
	}
	return l.en
}

var dimensions = [3][]label{
	region:  {{}, {"East", "华东"}, {"South", "华南"}, {"North", "华北"}},
	status:  {{}, {"Pending", "待发货"}, {"Shipped", "已发货"}, {"Delivered", "已签收"}, {"Settled", "已结算"}, {"Returned", "已退回"}},
	product: {{}, {"Lamps", "台灯"}, {"Chairs", "座椅"}, {"Desks", "书桌"}},
}

type order struct {
	id               string
	fields           [3]int
	units, unitCents int
}

func (o order) amount() int { return o.units * o.unitCents }

// A fresh array per query keeps sorting and pagination local to the caller.
func sampleOrders() []order {
	return []order{
		{"PO-101", [3]int{1, 1, 1}, 5, 8950},
		{"PO-102", [3]int{2, 2, 2}, 3, 32500},
		{"PO-103", [3]int{3, 3, 3}, 2, 68900},
		{"PO-104", [3]int{1, 1, 3}, 4, 68900},
		{"PO-105", [3]int{2, 1, 2}, 2, 32500},
		{"PO-106", [3]int{3, 2, 1}, 8, 8950},
		{"PO-107", [3]int{1, 3, 2}, 1, 32500},
		{"PO-108", [3]int{2, 3, 1}, 3, 8950},
		{"PO-109", [3]int{3, 1, 3}, 1, 68900},
		{"PO-110", [3]int{1, 2, 1}, 10, 8950},
		{"PO-111", [3]int{2, 1, 3}, 3, 68900},
		{"PO-112", [3]int{1, 1, 2}, 4, 32500},
	}
}

// OrderAnswer handles plain Responses input or decoded message arrays.
// Only explicit user messages contribute to the query in a conversation.
func OrderAnswer(input any) string {
	var q OrderQuery
	switch v := input.(type) {
	case string:
		q.Add(v)
	case []any:
		for _, raw := range v {
			message, ok := raw.(map[string]any)
			if !ok {
				return ""
			}
			if message["role"] == "user" {
				q.Add(message["content"])
			}
		}
	}
	return q.Answer()
}

func userText(content any) string {
	switch v := content.(type) {
	case string:
		if len(v) <= maxTurnBytes {
			return v
		}
	case []any:
		if len(v) > 32 {
			return ""
		}
		var b strings.Builder
		for _, raw := range v {
			part, _ := raw.(map[string]any)
			text, ok := part["text"].(string)
			if !ok || (part["type"] != "text" && part["type"] != "input_text") || b.Len()+len(text)+1 > maxTurnBytes {
				return ""
			}
			b.WriteString(text)
			b.WriteByte(' ')
		}
		return b.String()
	}
	return ""
}

// Add accepts one user turn. Unknown turns break the chain so a follow-up
// cannot accidentally refer to a stale selection from a different topic.
func (q *OrderQuery) Add(content any) {
	q.turns++
	if q.turns > maxOrderTurns || !q.apply(userText(content)) {
		*q = OrderQuery{turns: q.turns}
	}
}

func (q OrderQuery) snapshot() []order {
	rows := sampleOrders()
	for i, row := range rows {
		if projected, ok := q.projection[row.id]; ok {
			rows[i].fields[status] = projected.stage
		}
	}
	return rows
}

func (q OrderQuery) rows() []order {
	rows := q.snapshot()
	rows = slices.DeleteFunc(rows, func(o order) bool {
		for field, value := range q.filters {
			if value != 0 && o.fields[field] != value {
				return true
			}
		}
		return o.amount() < q.minCents || o.amount() > q.maxCents
	})
	if q.desc {
		slices.SortStableFunc(rows, func(a, b order) int { return b.amount() - a.amount() })
	}
	return rows
}

func money(cents int) string { return fmt.Sprintf("¥%d.%02d", cents/100, cents%100) }

type totals struct{ count, units, cents int }

func (t *totals) add(o order) {
	t.count++
	t.units += o.units
	t.cents += o.amount()
}

func (t totals) format(zh bool) string {
	if zh {
		return fmt.Sprintf("%d 笔，%d 件，合计 %s", t.count, t.units, money(t.cents))
	}
	orders, units := "orders", "units"
	if t.count == 1 {
		orders = "order"
	}
	if t.units == 1 {
		units = "unit"
	}
	return fmt.Sprintf("%d %s, %d %s, total %s", t.count, orders, t.units, units, money(t.cents))
}

// Answer returns only fixture values and computed aggregates. An empty
// answer lets each adapter retain its existing non-business fallback.
func (q OrderQuery) Answer() string {
	if !q.active {
		return ""
	}
	pick := func(en, zh string) string { return label{en, zh}.text(q.zh) }
	rows := q.rows()
	var out strings.Builder
	if len(q.projection) > 0 {
		out.WriteString(pick("What-if only · No changes applied\n", "仅为推演 · 未执行任何变更\n"))
	}
	if q.notice.en != "" {
		return out.String() + q.notice.text(q.zh)
	}
	if q.topic != "" {
		return out.String() + q.businessAnswer(rows)
	}
	out.WriteString(pick("Sample orders", "模拟采购订单"))
	for field, value := range q.filters {
		if value != 0 {
			out.WriteString(" · " + dimensions[field][value].text(q.zh))
		}
	}
	if q.view == "detail" {
		if q.detail < 0 || q.detail >= len(rows) {
			return out.String() + pick(" · No matching order.", " · 未找到匹配订单。")
		}
		rows = rows[q.detail : q.detail+1]
	}
	var total totals
	for _, o := range rows {
		total.add(o)
	}
	out.WriteString(" · " + total.format(q.zh))
	if len(rows) == 0 {
		return out.String() + pick(". Try “all orders”.", "。可用“全部订单”重置筛选。")
	}
	switch q.view {
	case "summary":
		avg := (total.cents + total.count/2) / total.count
		out.WriteString(pick(", average per order ", "，平均每笔 ") + money(avg))
		return out.String()
	case "group":
		buckets := make([]totals, len(dimensions[q.group]))
		for _, o := range rows {
			buckets[o.fields[q.group]].add(o)
		}
		for i, t := range buckets {
			if t.count > 0 {
				fmt.Fprintf(&out, "\n%s · %s", dimensions[q.group][i].text(q.zh), t.format(q.zh))
			}
		}
		return out.String()
	case "list":
		pages := (len(rows) + pageSize - 1) / pageSize
		q.page = min(q.page, pages-1)
		if pages > 1 {
			fmt.Fprintf(&out, pick(" · Page %d/%d", " · 第 %d/%d 页"), q.page+1, pages)
		}
		start := q.page * pageSize
		rows = rows[start:min(start+pageSize, len(rows))]
	}
	for _, o := range rows {
		fmt.Fprintf(&out, "\n%s", o.id)
		for field, i := range o.fields {
			out.WriteString(" · " + dimensions[field][i].text(q.zh))
		}
		fmt.Fprintf(&out, " · %d × %s = %s", o.units, money(o.unitCents), money(o.amount()))
	}
	if q.view == "list" && q.page == 0 && total.count > pageSize {
		out.WriteString(pick("\nTry “next page”, “group by status” or “first order shipment”.",
			"\n可追问“下一页”“按状态汇总”或“第一笔的物流”。"))
	} else if q.view == "detail" {
		out.WriteString(pick("\nAsk about stock, shipment or invoice.", "\n可追问库存、物流或账单。"))
	}
	return out.String()
}
