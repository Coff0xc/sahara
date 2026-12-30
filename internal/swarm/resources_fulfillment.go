package swarm

import (
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Three immutable cuts of one synthetic shipment book, independent of the
// node's plan revision and any separately running business application.
const fulfillmentRevision = 3

type fulfillmentOrder struct {
	id, item, destination             string
	units, unitCents                  int
	shipped, received, returned, held int
	settled                           bool
}

func (o fulfillmentOrder) status() string {
	switch {
	case o.shipped == 0:
		return "reserved"
	case o.shipped > o.received+o.returned:
		return "dispatched"
	case o.received == 0:
		return "returned"
	case o.settled:
		return "settled"
	default:
		return "received"
	}
}

func (o fulfillmentOrder) at(revision int) fulfillmentOrder {
	switch revision {
	case 1: // Before dispatch.
		o.shipped, o.received, o.returned, o.held, o.settled = 0, 0, 0, 0, false
	case 2: // First deliveries, before returns and settlement.
		o.received = min(o.received, o.shipped/2)
		o.returned, o.held, o.settled = 0, 0, false
	}
	return o
}

func (o fulfillmentOrder) shipment() string { return "shipment-" + strings.TrimPrefix(o.id, "PO-") }

type fulfillmentRow = map[string]any

// A row exists only when the corresponding operation has taken place.
// The measure is summed after filtering, in units or CNY cents as labelled.
type fulfillmentView struct {
	slug, zh, en, measure string
	project               func(fulfillmentOrder) fulfillmentRow
}

var fulfillmentViews = []fulfillmentView{
	{"orders", "仓间履约订单", "Fulfillment orders", "ordered_units", func(o fulfillmentOrder) fulfillmentRow {
		return fulfillmentRow{"to_site": o.destination, "ordered_units": o.units, "unit_cents": o.unitCents, "order_cents": o.units * o.unitCents}
	}},
	{"reservations", "源仓占用明细", "Origin reservations", "reserved_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.shipped != 0 {
			return nil
		}
		return fulfillmentRow{"from_site": "WH-1", "reserved_units": o.units, "reserved_cents": o.units * o.unitCents}
	}},
	{"dispatches", "仓间出库清单", "Transfer dispatches", "shipped_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.shipped == 0 {
			return nil
		}
		return fulfillmentRow{"shipment_id": o.shipment(), "from_site": "WH-1", "to_site": o.destination, "shipped_units": o.shipped}
	}},
	{"transit", "在途未签收余额", "Outstanding transit", "in_transit", func(o fulfillmentOrder) fulfillmentRow {
		open := o.shipped - o.received - o.returned
		if open == 0 {
			return nil
		}
		return fulfillmentRow{"shipment_id": o.shipment(), "in_transit": open, "transit_cents": open * o.unitCents}
	}},
	{"receipts", "分批收货明细", "Partial delivery receipts", "received_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.received == 0 {
			return nil
		}
		first := o.at(2).received
		return fulfillmentRow{"shipment_id": o.shipment(), "to_site": o.destination, "received_units": o.received, "first_units": first, "additional_units": o.received - first}
	}},
	{"quality", "收货批次质检", "Receipt lot inspection", "held_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.received == 0 {
			return nil
		}
		return fulfillmentRow{"inspected_units": o.received, "accepted_units": o.received - o.held, "held_units": o.held}
	}},
	{"putaway", "目标仓可用入库", "Destination putaway", "available_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.received == 0 {
			return nil
		}
		return fulfillmentRow{"site": o.destination, "on_hand_added": o.received, "available_units": o.received - o.held, "quarantined_units": o.held}
	}},
	{"returns", "未签收余量退回", "Undelivered returns", "returned_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.returned == 0 {
			return nil
		}
		return fulfillmentRow{"shipment_id": o.shipment(), "returned_units": o.returned, "excluded_cents": o.returned * o.unitCents}
	}},
	{"restock", "退回源仓复核", "Origin restock audit", "net_issued_units", func(o fulfillmentOrder) fulfillmentRow {
		if o.returned == 0 {
			return nil
		}
		return fulfillmentRow{"site": "WH-1", "issued_units": o.shipped, "restocked_units": o.returned, "net_issued_units": o.shipped - o.returned}
	}},
	{"accruals", "实收待结算", "Unbilled receipts", "accrued_cents", func(o fulfillmentOrder) fulfillmentRow {
		if o.received == 0 || o.settled {
			return nil
		}
		return fulfillmentRow{"received_units": o.received, "accrued_cents": o.received * o.unitCents, "ready_to_settle": o.status() == "received" && o.held == 0}
	}},
	{"invoices", "实收开账明细", "Settled receipt invoices", "invoice_cents", func(o fulfillmentOrder) fulfillmentRow {
		if !o.settled {
			return nil
		}
		return fulfillmentRow{"invoice_id": "INV-" + strings.TrimPrefix(o.id, "PO-"), "received_units": o.received, "unit_cents": o.unitCents, "invoice_cents": o.received * o.unitCents}
	}},
	{"reconciliation", "履约金额勾稽", "Fulfillment reconciliation", "outstanding_cents", func(o fulfillmentOrder) fulfillmentRow {
		billed := 0
		if o.settled {
			billed = o.received * o.unitCents
		}
		gross, excluded := o.units*o.unitCents, o.returned*o.unitCents
		return fulfillmentRow{"gross_cents": gross, "returned_cents": excluded, "billed_cents": billed, "outstanding_cents": gross - excluded - billed}
	}},
}

var fulfillmentBook []fulfillmentOrder
var fulfillmentNames = resourceNames{"履约核算", "Fulfillment accounting", "出荷・精算", "Gestión de entregas", "Suivi des livraisons", "Lieferabrechnung"}

func fulfillmentIndustry() industry {
	// Link the first lot to the existing synthetic supply snapshots, never
	// to a live purchase binding. Reject inconsistent embedded data at init.
	var receipt struct {
		Order, Warehouse string
		Received         int `json:"received_units"`
	}
	var acceptance struct {
		Order    string
		Accepted int `json:"accepted_units"`
		Held     int `json:"held_units"`
	}
	for _, g := range industries {
		if g.id != "supply" {
			continue
		}
		for _, r := range g.samples {
			switch r.slug {
			case "receipts":
				if err := json.Unmarshal([]byte(r.snapshot), &receipt); err != nil {
					panic(err)
				}
			case "acceptance":
				if err := json.Unmarshal([]byte(r.snapshot), &acceptance); err != nil {
					panic(err)
				}
			}
		}
	}
	n := receipt.Received
	if receipt.Order == "" || receipt.Warehouse == "" || receipt.Order != acceptance.Order || n <= 0 || n != acceptance.Accepted+acceptance.Held {
		panic("inconsistent synthetic supply receipt")
	}
	fulfillmentBook = []fulfillmentOrder{
		{receipt.Order, "A-12", receipt.Warehouse, n, 2500, n, n, 0, acceptance.Held, false},
		{"PO-0413", "B-14", "WH-2", 8, 1200, 8, 6, 2, 0, true},
		{"PO-0414", "C-16", "WH-2", 5, 800, 5, 0, 5, 0, false},
		{"PO-0415", "D-18", "WH-3", 12, 3500, 12, 4, 0, 1, false},
		{"PO-0416", "E-20", "WH-4", 9, 900, 0, 0, 0, 0, false},
		{"PO-0417", "F-22", "WH-4", 4, 1500, 4, 4, 0, 0, true},
		{"PO-0418", "G-24", "WH-2", 7, 2000, 7, 7, 0, 0, false},
	}
	g := industry{id: "fulfillment", names: fulfillmentNames}
	for _, view := range fulfillmentViews {
		g.samples = append(g.samples, resource{view.slug, view.zh, view.en, view.render(fulfillmentRevision, "", "", nil)})
	}
	return g
}

func (v fulfillmentView) render(revision int, id, status string, meta map[string]string) string {
	rows := []fulfillmentRow{}
	total := 0
	for _, original := range fulfillmentBook {
		o := original.at(revision)
		if id != "" && o.id != id || status != "" && o.status() != status {
			continue
		}
		row := v.project(o)
		if row == nil {
			continue
		}
		row["order_id"], row["status"], row["item_id"] = o.id, o.status(), o.item
		total += row[v.measure].(int)
		rows = append(rows, row)
	}
	result := map[string]any{"revision": revision, "count": len(rows), "rows": rows, v.measure: total}
	if meta != nil {
		result["snapshot"] = meta
	}
	data, err := json.Marshal(result)
	if err != nil {
		panic(err)
	}
	return string(data)
}

var (
	ErrInvalidFilter   = errors.New("invalid fulfillment filter")
	ErrUnknownRevision = errors.New("unknown fulfillment revision")
	fulfillmentID      = regexp.MustCompile(`^PO-[0-9]{4}$`)
)

// RenderQuery preserves the original snapshot behavior for other services.
// Only bounded selectors over built-in records are accepted for fulfillment.
func RenderQuery(item Service, lang, raw string) (string, error) {
	if raw == "" || item.Group != "fulfillment" {
		return Render(item, lang), nil
	}
	if len(raw) > 256 {
		return "", ErrInvalidFilter
	}
	q, err := url.ParseQuery(raw)
	if err != nil || len(q) == 0 {
		return "", ErrInvalidFilter
	}
	revision := fulfillmentRevision
	for key, values := range q {
		if len(values) != 1 || values[0] == "" {
			return "", ErrInvalidFilter
		}
		switch key {
		case "order_id":
			if !fulfillmentID.MatchString(values[0]) {
				return "", ErrInvalidFilter
			}
		case "status":
			switch values[0] {
			case "reserved", "dispatched", "received", "returned", "settled":
			default:
				return "", ErrInvalidFilter
			}
		case "revision":
			revision, err = strconv.Atoi(values[0])
			if err != nil || revision <= 0 || strconv.Itoa(revision) != values[0] {
				return "", ErrInvalidFilter
			}
		default:
			return "", ErrInvalidFilter
		}
	}
	if revision > fulfillmentRevision {
		return "", ErrUnknownRevision
	}
	for _, view := range fulfillmentViews {
		if item.ID == "fulfillment-"+view.slug {
			return view.render(revision, q.Get("order_id"), q.Get("status"), snapshotMetadata(fulfillmentNames, languageIndex(lang))), nil
		}
	}
	return "null", nil
}
