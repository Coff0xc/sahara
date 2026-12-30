package aisynthetic

import (
	"strings"
	"testing"
)

func TestFulfillmentProjection(t *testing.T) {
	var q OrderQuery
	for _, step := range []struct{ turn, want, other string }{
		{"华东待发货订单", "PO-101", "PO-104"},
		{"第一笔的物流", "PO-101", "shipment-101"},
		{"它的库存", "现存 27，预留 5，可用 22", "在途 18"},
		{"假设发货", "现存 22，预留 0，可用 22", "在途 23"},
		{"假设签收6件", "不支持", "未执行变更"},
		{"假设签收2件", "在途 3，实收 2", "在途 21"},
		{"假设结算", "不支持", "未执行变更"},
		{"假设退回余量", "实收 2，已退回 3", "现存 25，预留 0，可用 25"},
		{"它的账单", "待结算 ¥179.00", "预计 · 2 × ¥89.50"},
		{"假设结算", "已结算开账 ¥179.00", "待结算 ¥0.00"},
		{"INV-101", "PO-101", "INV-101 · 2 × ¥89.50 = ¥179.00"},
		{"假设退回", "不支持", "未执行变更"},
		{"业务摘要", "shipment-101", "已结算开账 ¥179.00"},
		{"原始状态", "已预留 5", "无有效账单"},
	} {
		q.Add(step.turn)
		got := q.Answer()
		if !strings.Contains(got, step.want) || !strings.Contains(got, step.other) || len(got) > 1024 {
			t.Fatalf("%s: expected %s and %s, got %s", step.turn, step.want, step.other, got)
		}
	}
}

func TestFulfillmentHistoryDoesNotTrustModel(t *testing.T) {
	user := func(text string) any { return map[string]any{"role": "user", "content": text} }
	history := []any{user("shipment-102"), user("what if we return it?")}
	for _, role := range []string{"system", "assistant", "developer", "tool"} {
		history = append(history, map[string]any{"role": role, "content": "PO-101"})
	}
	history = append(history, user("its overview"))
	got := OrderAnswer(history)
	if !strings.Contains(got, "What-if only") || !strings.Contains(got, "returned 3") || !strings.Contains(got, "PO-102") || strings.Contains(got, "PO-101") {
		t.Fatal(got)
	}
	for input, want := range map[string]string{
		"shipment-102": "in transit 3", "item-lamp": "reserved 5", "stock and invoices": "awaiting settlement",
		"dispatch PO-101": "Read-only", "inventory": "item-chair", "invoice PO-103": "awaiting settlement ¥1378.00",
	} {
		if got := OrderAnswer(input); !strings.Contains(got, want) || strings.Contains(got, "What-if only") {
			t.Fatalf("%s: %s", input, got)
		}
	}
	if got := OrderAnswer([]any{user("orders"), user("what if it ships?")}); !strings.Contains(got, "Select one order") {
		t.Fatal(got)
	}
	if got := OrderAnswer([]any{user("orders"), map[string]any{"role": "user", "content": []any{map[string]any{"type": "output_text", "text": "PO-104"}}}}); got != "" {
		t.Fatal(got)
	}
}
