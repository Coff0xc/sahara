package swarm

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
)

func TestFulfillmentBalances(t *testing.T) {
	type record = map[string]any
	read := func(slug, query string) record {
		t.Helper()
		item, ok := Lookup("fulfillment-" + slug)
		data, err := RenderQuery(item, "zh-CN", query)
		var page record
		if !ok || err != nil || len(data) > 4096 || json.Unmarshal([]byte(data), &page) != nil ||
			page["snapshot"].(record)["language"] != "zh" || page["count"] != float64(len(page["rows"].([]any))) {
			t.Fatal(slug, query, err)
		}
		return page
	}
	orders := read("orders", "")["rows"].([]any)
	if len(orders) != 7 {
		t.Fatal("order book size", len(orders))
	}
	for rev := 1; rev <= 3; rev++ {
		query := "revision=" + strconv.Itoa(rev)
		for _, order := range orders {
			id := order.(record)["order_id"].(string)
			q := query + "&order_id=" + id
			line := read("orders", q)["rows"].([]any)[0].(record)
			total := func(slug, field string) int {
				t.Helper()
				page := read(slug, q+"&status="+line["status"].(string))
				rows := page["rows"].([]any)
				if page["revision"] != float64(rev) || len(rows) > 1 {
					t.Fatal(q, slug)
				}
				n := int(page[field].(float64))
				if len(rows) == 0 {
					if n != 0 {
						t.Fatal("empty result had nonzero amount", slug, q)
					}
				} else if row := rows[0].(record); row["order_id"] != id || row["status"] != line["status"] || row[field] != page[field] {
					t.Fatal("row mismatch", slug, q)
				}
				return n
			}
			units, price := int(line["ordered_units"].(float64)), int(line["unit_cents"].(float64))
			reserved := total("reservations", "reserved_units")
			shipped := total("dispatches", "shipped_units")
			open := total("transit", "in_transit")
			received := total("receipts", "received_units")
			returned := total("returns", "returned_units")
			net := total("restock", "net_issued_units")
			if units != reserved+shipped || shipped != received+open+returned || returned > 0 && (net != shipped-returned || open != 0) ||
				received != total("quality", "held_units")+total("putaway", "available_units") {
				t.Fatal("quantity mismatch", q)
			}
			invoice := total("invoices", "invoice_cents")
			if (invoice > 0) != (line["status"] == "settled") || invoice+total("accruals", "accrued_cents") != received*price ||
				invoice+total("reconciliation", "outstanding_cents") != (units-returned)*price {
				t.Fatal("amount mismatch", q)
			}
		}
	}
	for _, tc := range []struct {
		slug, query, field string
		want               int
	}{
		{"receipts", "order_id=PO-0412", "received_units", 48},
		{"quality", "order_id=PO-0412", "held_units", 2},
		{"putaway", "order_id=PO-0412", "available_units", 46},
		{"receipts", "order_id=PO-0413&revision=2", "received_units", 4},
		{"returns", "order_id=PO-0413", "returned_units", 2},
		{"invoices", "order_id=PO-0413", "invoice_cents", 7200},
		{"invoices", "status=settled", "invoice_cents", 13200},
		{"returns", "status=returned", "returned_units", 5},
		{"orders", "status=reserved&revision=1", "count", 7},
		{"orders", "order_id=PO-9999", "count", 0},
		{"orders", "order_id=PO-0413&status=reserved", "count", 0},
	} {
		if got := read(tc.slug, tc.query)[tc.field]; got != float64(tc.want) {
			t.Errorf("%v got %v", tc, got)
		}
	}
}

func TestFulfillmentQueryBoundaries(t *testing.T) {
	for _, item := range Catalog {
		if item.Group != "fulfillment" {
			if got, err := RenderQuery(item, "de", "unrelated=value"); err != nil || got != Render(item, "de") {
				t.Fatal("legacy query changed", item.ID)
			}
			continue
		}
		for _, lang := range languages {
			if got, err := RenderQuery(item, lang, "revision=3"); err != nil || got != Render(item, lang) {
				t.Fatal(item.ID, lang, err)
			}
		}
		for _, query := range []string{"status=unknown", "order_id=PO-1", "order_id=", "revision=0", "revision=-1", "revision=03",
			"status=reserved&status=returned", "revision=2&%72evision=1", "status=%zz", "unknown=x", "status=received;revision=1", strings.Repeat("x", 257)} {
			if got, err := RenderQuery(item, "en", query); err != ErrInvalidFilter || got != "" {
				t.Fatalf("invalid selector accepted for %s: %s", item.ID, query)
			}
		}
		if got, err := RenderQuery(item, "en", "revision=4"); err != ErrUnknownRevision || got != "" {
			t.Fatal("unknown revision substituted", item.ID)
		}
	}
}
