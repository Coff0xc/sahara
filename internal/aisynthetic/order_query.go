package aisynthetic

import (
	"strconv"
	"strings"
	"unicode"
)

// Translate the small Chinese vocabulary to the same tokens as English.
// Consume the whole utterance, including any unsupported conditions.
var orderTerms = strings.NewReplacer(
	"模拟", " sample ", "示例", " sample ",
	"采购订单", " orders ", "采购单", " orders ", "订单", " orders ",
	"华东", " east ", "华南", " south ", "华北", " north ",
	"待发货", " pending ", "未发货", " pending ", "已发货", " shipped ", "已签收", " delivered ",
	"台灯", " lamps ", "椅子", " chairs ", "座椅", " chairs ", "书桌", " desks ",
	"按地区", " by region ", "按区域", " by region ", "按状态", " by status ", "按商品", " by product ",
	"按金额降序", " descending ", "金额从高到低", " descending ",
	"金额最高", " highest ", "最高金额", " highest ", "最大", " largest ",
	"金额", " amount ", "超过", " > ", "大于", " > ", "小于", " < ", "低于", " < ",
	"下一页", " next ", "上一页", " previous ", "重置筛选", " reset ",
	"第一", " first ", "第二", " second ", "第三", " third ", "第四", " fourth ",
	"第1", " first ", "第2", " second ", "第3", " third ", "第4", " fourth ",
	"详情", " details ", "明细", " list ", "列表", " list ", "列出", " list ",
	"统计", " summary ", "汇总", " summary ", "分组", " group ", "平均", " average ",
	"合计", " total ", "总额", " total ", "总计", " total ", "一共", " total ",
	"多少", " count ", "几笔", " count ", "全部", " all ", "所有", " all ",
	"查询", " show ", "查看", " show ", "看看", " show ", "只看", " only ", "改看", " only ",
	"有哪些", " list ", "哪一笔", " one ", "哪笔", " one ", "总共", " total ", "件", " ",
	"其中", " of ", "请", " please ", "帮我", " me ", "笔", " ", "条", " ", "元", " ",
	"有", " ", "是", " ", "的", " ", "呢", " ", "吗", " ", "？", " ", "。", " ", "，", " ",
	"?", " ", ",", " ", "¥", " ", ">", " > ", "<", " < ",
)

func parseCents(s string) (int, bool) {
	whole, frac, decimal := strings.Cut(s, ".")
	if len(whole) == 0 || len(whole) > 6 || decimal && (len(frac) == 0 || len(frac) > 2) {
		return 0, false
	}
	n, err := strconv.ParseUint(whole+(frac + "00")[:2], 10, 32)
	return int(n), err == nil
}

func (q *OrderQuery) apply(text string) bool {
	zh := strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	words := strings.Fields(orderTerms.Replace(strings.ToLower(strings.TrimSuffix(strings.TrimSpace(text), "."))))
	if len(words) == 0 || len(words) > 40 {
		return false
	}
	var fields [3]int
	var orders, reset, summary, list, descending, highest bool
	var pageDelta int
	lower, upper := -1, -1
	group, ordinal, lookup := -1, -1, -1
	for i := 0; i < len(words); i++ {
		word := words[i]
		switch word {
		case "order", "orders":
			orders = true
		case "all", "reset":
			reset = true
		case "show", "me", "please", "purchase", "sample", "the", "of", "in", "only", "and", "are", "there", "for", "what", "is", "their", "them", "ones", "one", "how", "amount", "page", "group", "details", "which", "cny", "units":
			continue
		case "list":
			list = true
		case "summary", "summarize", "total", "average", "count", "many", "much":
			summary = true
		case "next", "previous":
			pageDelta = 1
			if word == "previous" {
				pageDelta = -1
			}
		case "descending":
			descending = true
		case "highest", "largest":
			highest = true
		case "first", "second", "third", "fourth":
			ordinal = map[string]int{"first": 0, "second": 1, "third": 2, "fourth": 3}[word]
		case "by":
			i++
			if i == len(words) || group >= 0 {
				return false
			}
			switch words[i] {
			case "region":
				group = region
			case "status":
				group = status
			case "product":
				group = product
			default:
				return false
			}
		case ">", "over", "above", "<", "under", "below":
			i++
			if i == len(words) {
				return false
			}
			cents, ok := parseCents(words[i])
			if !ok {
				return false
			}
			if word == ">" || word == "over" || word == "above" {
				if lower >= 0 {
					return false
				}
				lower = cents
			} else {
				if upper >= 0 {
					return false
				}
				upper = cents
			}
		default:
			if strings.HasPrefix(word, "po-") {
				if lookup != -1 || len(word) != 6 {
					return false
				}
				if _, err := strconv.ParseUint(word[3:], 10, 16); err != nil {
					return false
				}
				lookup = len(sampleOrders())
				for j, o := range sampleOrders() {
					if strings.EqualFold(word, o.id) {
						lookup = j
						break
					}
				}
				continue
			}
			matched := false
			for field, values := range dimensions {
				for j, value := range values {
					if strings.EqualFold(word, value.en) || field == product && strings.EqualFold(word, strings.TrimSuffix(value.en, "s")) {
						if fields[field] != 0 {
							return false
						}
						fields[field], matched = j, true
					}
				}
			}
			if !matched {
				return false
			}
		}
	}
	if !q.active && !orders && lookup < 0 {
		return false
	}
	filtered := fields != [3]int{} || lower >= 0 || upper >= 0
	if !orders && !reset && !filtered && !list && !summary && !descending && !highest && group < 0 && pageDelta == 0 && ordinal < 0 && lookup < 0 {
		return false
	}
	if !q.active || reset || lookup >= 0 {
		*q = OrderQuery{active: true, turns: q.turns, maxCents: 100_000_000}
	}
	q.zh = zh
	if pageDelta != 0 {
		if q.view != "list" || filtered || group >= 0 || summary || ordinal >= 0 || descending || highest {
			return false
		}
		last := (len(q.rows()) - 1) / pageSize
		q.page = min(last, max(0, q.page+pageDelta))
		return true
	}
	if lookup >= 0 {
		if filtered || group >= 0 || ordinal >= 0 || highest {
			return false
		}
		q.view, q.detail = "detail", lookup
		return true
	}
	if filtered || descending || highest {
		q.page = 0
	}
	for field, v := range fields {
		if v != 0 {
			q.filters[field] = v
		}
	}
	if lower >= 0 {
		q.minCents = lower + 1
	}
	if upper >= 0 {
		q.maxCents = upper - 1
	}
	q.desc = q.desc || descending || highest
	switch {
	case highest || ordinal >= 0:
		q.view, q.detail = "detail", q.page*pageSize+max(0, ordinal)
	case group >= 0:
		q.view, q.group = "group", group
	case summary && q.view == "detail" && !filtered && !orders:
		// A question about the amount of "that one" keeps the selected row.
		return true
	case summary:
		q.view = "summary"
	default:
		q.view = "list"
	}
	return true
}
