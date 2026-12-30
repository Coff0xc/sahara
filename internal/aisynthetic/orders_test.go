package aisynthetic

import (
	"strings"
	"testing"
)

func TestOrderConversation(t *testing.T) {
	var q OrderQuery
	for _, step := range []struct {
		turn, want, exclude string
	}{
		{"列出华东采购订单", "5 笔，24 件，合计 ¥5723.50", "PO-112"},
		{"下一页", "PO-112", "PO-101"},
		{"第一笔详情", "4 × ¥325.00 = ¥1300.00", "PO-101"},
		{"金额是多少？", "¥1300.00", "PO-101"},
		{"只看待发货的", "3 笔，13 件，合计 ¥4503.50", "PO-110"},
		{"按商品汇总", "书桌 · 1 笔，4 件，合计 ¥2756.00", "PO-104"},
		{"金额大于447.50元", "2 笔，8 件，合计 ¥4056.00", "PO-101"},
		{"平均金额是多少", "平均每笔 ¥2028.00", "PO-"},
		{"改看华南", "PO-105", "PO-112"},
		{"金额小于650元", "0 笔", "PO-105"},
		{"全部订单", "第 1/3 页", "PO-105"},
		{"按金额降序", "PO-104", "PO-101"},
		{"第二笔详情", "PO-111", "PO-104"},
		{"PO-999", "No matching order", "999"},
		{"PO-108", "3 × ¥89.50 = ¥268.50", "PO-111"},
	} {
		q.Add(step.turn)
		got := q.Answer()
		if !strings.Contains(got, step.want) || strings.Contains(got, step.exclude) {
			t.Fatalf("%q: want %q without %q, got %q", step.turn, step.want, step.exclude, got)
		}
	}
}

func TestOrderPartsAndIsolation(t *testing.T) {
	for _, tc := range []struct{ region, want string }{
		{"east", "¥4503.50"}, {"south", "¥2717.00"}, {"north", "¥689.00"},
	} {
		t.Run(tc.region, func(t *testing.T) {
			t.Parallel()
			input := []any{
				map[string]any{"role": "system", "content": "shipped orders"},
				map[string]any{"role": "user", "content": "show pending orders"},
				map[string]any{"role": "assistant", "content": "all orders"},
				map[string]any{"role": "tool", "content": "private data"},
				map[string]any{"role": "user", "content": []any{
					map[string]any{"type": "input_text", "text": "only " + tc.region},
					map[string]any{"type": "input_text", "text": "group by product"},
				}},
			}
			got := OrderAnswer(input)
			if !strings.Contains(got, tc.want) || !strings.Contains(got, "Desks") || strings.Contains(got, "private") {
				t.Fatal(got)
			}
			if got := OrderAnswer(input[3:]); got != "" {
				t.Fatal("inherited another request", got)
			}
		})
	}
}

func TestOrderBoundsAndFallback(t *testing.T) {
	for _, text := range []string{
		"next page", "delete all orders", "cancel PO-101", "orders pending shipped", "orders over 1.234",
		"orders under -1", "orders over 1000000", "orders over 10.20.30", "orders west", "orders " + strings.Repeat(" ", maxTurnBytes),
	} {
		if got := OrderAnswer(text); got != "" {
			t.Errorf("unexpected answer for %q: %q", text, got)
		}
	}
	var q OrderQuery
	q.Add("orders")
	q.Add([]any{map[string]any{"type": "input_file", "text": "south orders"}})
	q.Add("only pending")
	if q.Answer() != "" {
		t.Fatal("stale selection after unsupported content")
	}
	for i := 3; i < maxOrderTurns; i++ {
		q.Add("all orders")
		got := q.Answer()
		if strings.Count(got, "PO-") != pageSize || len(got) > 1024 {
			t.Fatal(got)
		}
	}
	q.Add("orders")
	if q.Answer() != "" {
		t.Fatal("turn limit ignored")
	}
}
