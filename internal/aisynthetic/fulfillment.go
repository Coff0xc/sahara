package aisynthetic

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// The first three states correspond to the purchase list's pending, shipped
// and delivered filters. A partial receipt stays in transit until closed.
const (
	reserved = iota + 1
	dispatched
	received
	settled
	returned
)

var businessTerms = strings.NewReplacer(
	"库存", " stock ", "仓储", " stock ", "可用", " available ", "剩余", " available ",
	"物流", " shipment ", "发运单", " shipment ", "配送", " shipment ", "运单", " shipment ",
	"账单", " invoice ", "发票", " invoice ", "应收", " invoice ",
	"业务摘要", " overview ", "摘要", " overview ", "概览", " overview ",
	"原始状态", " baseline ", "恢复原状", " baseline ", "结束推演", " baseline ",
	"假设", " hypothetical ", "如果", " hypothetical ", "推演", " hypothetical ",
	"发货", " dispatch ", "签收", " receive ", "收货", " receive ", "结算", " settle ", "退回", " return ",
	"这批", " these ", "这些", " these ", "它们", " these ", "它", " it ", "这单", " it ", "这", " this ",
	"现在", " now ", "关联", " linked ", "状态", " status ", "后", " after ", "再", " then ",
	"余量", " remaining ", "剩下", " remaining ", "还", " ", "了", " ", "会怎样", " ", "怎么样", " ", "如何", " ",
)

// apply separates business questions from order selectors. Only the user
// turns supply selectors. Answers, including text resembling an ID or state,
// never participate in the reconstructed projection.
func (q *OrderQuery) apply(text string) bool {
	q.zh = strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	text = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(text), "."))
	words := strings.Fields(businessTerms.Replace(orderTerms.Replace(text)))
	if len(words) == 0 || len(words) > 40 {
		return false
	}
	var topic string
	setTopic := func(name string) {
		if topic == "" || topic == name {
			topic = name
		} else {
			topic = "overview"
		}
	}
	var action, units int
	var hypothetical, baseline, explicitOrders, singular, summary bool
	var selectors []string
	for _, word := range words {
		switch {
		case strings.HasPrefix(word, "shipment-"):
			selectors = append(selectors, "po-"+strings.TrimPrefix(word, "shipment-"))
			word = "shipment"
		case strings.HasPrefix(word, "inv-"):
			selectors = append(selectors, "po-"+strings.TrimPrefix(word, "inv-"))
			word = "invoice"
		case strings.HasPrefix(word, "item-"):
			if word != "item-lamp" && word != "item-chair" && word != "item-desk" {
				return false
			}
			selectors = append(selectors, strings.TrimPrefix(word, "item-"))
			word = "stock"
		}
		switch word {
		case "inventory", "stock", "available":
			setTopic("stock")
		case "shipment", "shipments", "shipping", "delivery", "tracking":
			setTopic("shipment")
		case "invoice", "invoices", "billing":
			setTopic("invoice")
		case "overview":
			topic = "overview"
		case "baseline":
			baseline = true
		case "hypothetical", "if", "simulate", "suppose":
			hypothetical = true
		case "dispatch", "ships", "ship", "receive", "arrives", "settle", "return":
			if action != 0 {
				return false
			}
			action = map[string]int{"dispatch": dispatched, "ships": dispatched, "ship": dispatched, "receive": received, "arrives": received, "settle": settled, "return": returned}[word]
		case "it", "its", "this", "that":
			singular = true
		case "status":
			if len(selectors) > 0 && selectors[len(selectors)-1] == "by" {
				selectors = append(selectors, word)
			} else if topic == "" {
				topic = "overview"
			}
		case "these", "those", "linked", "now", "after", "then", "remaining", "we", "remainder",
			"what", "show", "me", "please", "the", "of", "in", "only", "and", "are", "there", "for", "is", "their", "them", "ones", "one", "how", "amount", "details", "which", "cny", "units", "purchase":
			continue
		case "sample":
			hypothetical = true
		case "summary", "summarize", "total", "average", "count", "many", "much":
			summary = true
		default:
			if action == received && len(word) > 0 && word[0] >= '0' && word[0] <= '9' {
				n, err := strconv.ParseUint(word, 10, 8)
				if err != nil || n == 0 || units != 0 {
					return false
				}
				units = int(n)
				continue
			}
			if word == "order" || word == "orders" || strings.HasPrefix(word, "po-") {
				explicitOrders = true
			}
			selectors = append(selectors, word)
		}
	}
	if baseline && action != 0 || topic == "" && action == 0 && !baseline && !summary && len(selectors) == 0 {
		return false
	}
	q.notice = label{}
	if baseline {
		q.projection = nil
		q.page = 0
	}
	if topic == "" && !explicitOrders {
		topic = q.topic
	}
	if action != 0 || baseline {
		topic = "overview"
	}
	if summary && topic == "" {
		selectors = append(selectors, "summary")
	}
	if !q.active && topic != "" && action == 0 && !baseline && !singular {
		selectors = append(selectors, "orders")
	}
	if len(selectors) > 0 {
		if !q.selectOrders(selectors) {
			return false
		}
	} else if !q.active || topic == "" {
		return false
	}
	q.topic = topic
	if action != 0 || singular {
		rows := q.focused(q.rows())
		if len(rows) != 1 {
			q.notice = label{"Sample data · Select one order by ID or position first.", "模拟数据 · 请先按编号或序号选中一笔订单。"}
			return true
		}
		if action != 0 {
			if !hypothetical {
				q.notice = label{"Read-only sample. No changes applied. Ask “what if” to preview.", "模拟数据只读，未执行变更。可用“假设”推演。"}
			} else {
				q.project(rows[0], action, units)
			}
		}
	}
	return true
}

func (q OrderQuery) focused(rows []order) []order {
	if q.view != "detail" {
		return rows
	}
	if q.detail < 0 || q.detail >= len(rows) {
		return nil
	}
	return rows[q.detail : q.detail+1]
}

type lot struct{ stage, accepted, back int }

func (q OrderQuery) lot(o order) lot {
	if l, ok := q.projection[o.id]; ok {
		return l
	}
	l := lot{stage: o.fields[status]}
	if l.stage == received || l.stage == settled {
		l.accepted = o.units
	}
	return l
}

func (q *OrderQuery) project(o order, next, units int) {
	l := q.lot(o)
	remaining := o.units - l.accepted
	switch {
	case l.stage == reserved && next == dispatched, l.stage == received && next == settled:
		l.stage = next
	case l.stage == dispatched && next == received && units <= remaining:
		if units == 0 {
			units = remaining
		}
		l.accepted += units
		if l.accepted == o.units {
			l.stage = received
		}
	case l.stage == dispatched && next == returned:
		l.stage, l.back = returned, remaining
		if l.accepted > 0 {
			l.stage = received
		}
	default:
		q.notice = label{"What-if unavailable for this stage. No changes applied.", "当前状态不支持该推演，未执行变更。"}
		return
	}
	if q.projection == nil {
		q.projection = make(map[string]lot)
	}
	q.projection[o.id] = l
	// Pin the chosen identity, since a new stage can leave the prior filter.
	for i, row := range sampleOrders() {
		if row.id == o.id {
			q.filters = [3]int{}
			q.minCents, q.maxCents, q.page, q.desc = 0, 100_000_000, 0, false
			q.view, q.detail = "detail", i
			break
		}
	}
}

var itemIDs = [...]string{"", "item-lamp", "item-chair", "item-desk"}

// Every shipment leaves the same sample warehouse. Count all its reservations,
// even if only one of the destinations is in the current result.
func (q OrderQuery) stock(item int) string {
	onHand, held, transit := [...]int{0, 48, 26, 18}[item], 0, 0
	for _, o := range q.snapshot() {
		if o.fields[product] != item {
			continue
		}
		l := q.lot(o)
		switch l.stage {
		case reserved:
			held += o.units
		case dispatched:
			transit += o.units - l.accepted
			onHand -= o.units
		case received, settled:
			onHand -= l.accepted
		}
	}
	format := label{"%s · on hand %d, reserved %d, available %d, in transit %d", "%s · 现存 %d，预留 %d，可用 %d，在途 %d"}.text(q.zh)
	return fmt.Sprintf(format, itemIDs[item], onHand, held, onHand-held, transit)
}

func (q OrderQuery) businessAnswer(rows []order) string {
	pick := func(en, zh string) string { return label{en, zh}.text(q.zh) }
	rows = q.focused(rows)
	if len(rows) == 0 {
		return pick("Sample data · No matching orders.", "模拟数据 · 未找到匹配订单。")
	}
	var total totals
	var due, paid, transit, delivered, held, back int
	var products [4]bool
	for _, o := range rows {
		total.add(o)
		products[o.fields[product]] = true
		l := q.lot(o)
		delivered += l.accepted
		back += l.back
		switch l.stage {
		case reserved:
			held += o.units
		case dispatched:
			transit += o.units - l.accepted
		case received:
			due += l.accepted * o.unitCents
		case settled:
			paid += l.accepted * o.unitCents
		}
	}
	var out strings.Builder
	out.WriteString(pick("Sample data · Order value · ", "模拟数据 · 订单原值 · ") + total.format(q.zh))
	if q.topic == "overview" || q.topic == "shipment" {
		fmt.Fprintf(&out, pick("\nReserved %d, in transit %d, received %d, returned %d", "\n已预留 %d，在途 %d，实收 %d，已退回 %d"), held, transit, delivered, back)
	}
	if q.topic == "overview" || q.topic == "invoice" {
		fmt.Fprintf(&out, pick("\nInvoiced after settlement %s, awaiting settlement %s", "\n已结算开账 %s，待结算 %s"), money(paid), money(due))
	}
	if q.topic == "stock" || q.topic == "overview" {
		out.WriteString(pick("\nCentral warehouse · all destinations", "\n中心仓 · 全部目的地"))
		for item, selected := range products {
			if selected {
				out.WriteString("\n" + q.stock(item))
			}
		}
	}
	if q.topic == "overview" && len(rows) > 1 {
		return out.String()
	}
	if len(rows) > pageSize {
		q.page = min(q.page, (len(rows)-1)/pageSize)
		fmt.Fprintf(&out, pick("\nPage %d/%d", "\n第 %d/%d 页"), q.page+1, (len(rows)+pageSize-1)/pageSize)
		rows = rows[q.page*pageSize : min((q.page+1)*pageSize, len(rows))]
	}
	for _, o := range rows {
		id := strings.TrimPrefix(o.id, "PO-")
		fmt.Fprintf(&out, "\n%s · %s × %d", o.id, itemIDs[o.fields[product]], o.units)
		if q.topic == "shipment" || q.topic == "overview" {
			fmt.Fprintf(&out, " · shipment-%s → %s · %s", id, dimensions[region][o.fields[region]].text(q.zh), dimensions[status][o.fields[status]].text(q.zh))
		}
		if q.topic == "invoice" || q.topic == "overview" {
			l := q.lot(o)
			if l.stage == received || l.stage == settled {
				if l.stage == settled {
					out.WriteString(" · INV-" + id)
				} else {
					out.WriteString(pick(" · Estimate", " · 预计"))
				}
				fmt.Fprintf(&out, " · %d × %s = %s", l.accepted, money(o.unitCents), money(l.accepted*o.unitCents))
			} else {
				out.WriteString(pick(" · No active invoice", " · 无有效账单"))
			}
		}
	}
	return out.String()
}
