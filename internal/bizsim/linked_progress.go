package bizsim

import (
	"slices"
	"strconv"
)

// LinkedProgress is a read-only projection of one authorized, direct
// handoff. Counts are in the downstream unit. Exceptions are a subset
// of the outstanding quantity, not another term in the balance.
type LinkedProgress struct {
	SourceID        string `json:"source_id"`
	TargetResource  string `json:"target_resource"`
	Quantity        int    `json:"quantity"`
	Accepted        int    `json:"accepted"`
	Completed       int    `json:"completed"`
	Returned        int    `json:"returned"`
	ClosedException int    `json:"closed_exception,omitempty"`
	Exception       int    `json:"exception"`
	Remaining       int    `json:"remaining"`
	Status          string `json:"status"`
}

const freightTarget = "logistics-shipment-batches"

// list has already authenticated the workspace. A workspace code is not a
// publication grant. Look at the target index only after checking the
// server-supplied, canonical direct neighbor. Never follow a second hop.
func (w Workspace) linkedProgress(resource string, visible []string, rows []Record) []LinkedProgress {
	target := linkedTargets[resource]
	_, legacy := productionLines[resource]
	if legacy {
		target = freightTarget
	}
	if target == "" || !slices.Contains(visible, target) || len(w.index.resources[resource].latest) == 0 {
		return nil
	}
	downstream := make(map[string]*Record)
	for _, at := range w.index.resources[target].latest {
		r := w.Receipts[at].Record
		downstream[r.ID] = r
	}
	if legacy {
		return w.freightProgress(resource, rows, downstream)
	}
	var out []LinkedProgress
	route := linkedByTarget[target]
	// A linked source can itself be the result of a previous handoff.
	// Apply the same provenance checks as derivation before trusting it.
	parents := make(map[[2]string]Record)
	for parent := linkedByTarget[resource].From; parent != ""; parent = linkedByTarget[parent].From {
		for _, at := range w.index.resources[parent].latest {
			r := w.Receipts[at].Record
			parents[[2]string{r.Resource, r.ID}] = *r
		}
	}
	for _, source := range rows {
		if !linkedSource(source, route, parents) {
			continue
		}
		inherited, ok := linkedFields(source)
		if !ok {
			continue
		}
		p := LinkedProgress{SourceID: source.ID, TargetResource: target, Quantity: linkedQuantity(source)}
		if child := downstream[linkedID(source, target)]; child != nil {
			if child.Revision < 2 || child.Quantity != p.Quantity || child.Fields["source_id"] != source.ID ||
				child.Fields["source_resource"] != resource || !sameLinkedFields(child.Fields, inherited) || !p.measure(*child) {
				continue
			}
		}
		if p.finish() {
			out = append(out, p)
		}
	}
	return out
}

func (p *LinkedProgress) finish() bool {
	p.Remaining = p.Quantity - p.Completed - p.Returned - p.ClosedException
	if p.Quantity <= 0 || p.Accepted > p.Quantity || p.Remaining < 0 || p.Exception > p.Remaining ||
		p.Completed < 0 || p.Returned < 0 || p.ClosedException < 0 || p.Exception < 0 || p.Quantity-p.Remaining+p.Exception > p.Accepted {
		return false
	}
	switch {
	case p.Exception > 0 || p.ClosedException == p.Quantity:
		p.Status = "exception"
	case p.Completed == p.Quantity:
		p.Status = "completed"
	case p.Returned == p.Quantity:
		p.Status = "returned"
	case p.Returned+p.ClosedException > 0:
		p.Status = "mixed"
	case p.Completed > 0:
		p.Status = "partial"
	case p.Accepted > 0:
		p.Status = "accepted"
	default:
		p.Status = "pending"
	}
	return true
}

func linkedCount(r Record, key string) int {
	n, err := strconv.Atoi(r.Fields[key])
	if err != nil || n < 0 || n > r.Quantity {
		return -1
	}
	return n
}

// A packed manifest, a checked lot and an indexed archive are not yet
// delivered. Only actual terminal decisions or credited partial actions
// reduce the balance. A cancelled order is distinct from an isolated lot.
func (p *LinkedProgress) measure(r Record) bool {
	p.Accepted = r.Quantity
	if profiles[r.Resource].States[r.State] == "" {
		return false
	}
	switch r.State {
	case "cancelled", "intake_void":
		p.Returned = r.Quantity
		return true
	case "intake_hold":
		p.Exception = r.Quantity
		return true
	}
	switch r.Resource {
	case "production-lot-transfer":
		if r.State == "received" {
			p.Completed = r.Quantity
		} else if r.State == "delayed" {
			p.Exception = r.Quantity
		}
	case "quality-inspection-plan", "quality-surface", "electronics-optical":
		switch r.State {
		case "released":
			p.Completed = r.Quantity
		case "isolated":
			p.ClosedException = r.Quantity
		case "repaired":
			// Older receipts did not record the per-round repair quantity.
			if r.Fields["repair_qty"] != "" {
				p.Exception = linkedCount(r, "repair_qty")
				break
			}
			fallthrough
		case "checked":
			p.Exception = linkedCount(r, "defects")
		case "rechecked":
			p.Exception = linkedCount(r, "residual")
		}
	case "supply-replenishment", "supply-dispatch", "gov-records-archive", "hospitality-linen-inventory":
		if r.Fields["processed"] != "" || r.Fields["remaining"] != "" {
			p.Completed = linkedCount(r, "processed")
			if p.Completed+linkedCount(r, "remaining") != r.Quantity {
				return false
			}
		}
		switch r.State {
		case "ready", "delivered", "archived", "stored":
			return p.Completed == r.Quantity
		case "delayed":
			p.Exception = r.Quantity - p.Completed
		case "incomplete":
			p.Exception = linkedCount(r, "incomplete")
		case "returned":
			p.Returned = linkedCount(r, "returned")
			return p.Returned > 0 && p.Completed+p.Returned == r.Quantity
		}
	case "logistics-manifest-review":
		if r.State == "handed" {
			p.Completed = r.Quantity
		}
	case "supply-returns":
		if r.State == "returned" {
			p.Completed = r.Quantity
		} else if r.State == "sorted" || r.State == "rechecking" {
			// Reinspection proposes a release. Only resolve updates the split.
			p.Exception = linkedCount(r, "isolated")
			return p.Exception+linkedCount(r, "restock") == r.Quantity
		}
	case "supply-packing":
		if r.State == "packed" {
			p.Completed = r.Quantity
		}
	case "gov-permit-register":
		if r.State == "registered" {
			p.Completed = r.Quantity
		} else if r.Fields["docs"] == "待补" {
			p.Exception = r.Quantity
		}
	case "healthcare-visit-counts":
		if r.State == "closed" {
			p.Completed = r.Quantity
		}
	case "backup-checks":
		switch r.State {
		case "accepted":
			p.Completed = r.Quantity
		case "isolated":
			p.ClosedException = linkedCount(r, "failed")
			p.Completed = linkedCount(r, "passed")
			if p.ClosedException+p.Completed != r.Quantity {
				return false
			}
		case "checked", "correcting":
			p.Exception = linkedCount(r, "failed")
		}
	case "warehouse-cleanse":
		switch r.State {
		case "retained", "excluded":
			p.Completed = linkedCount(r, "kept")
			p.ClosedException = r.Quantity - p.Completed
		case "sorted":
			p.Exception = r.Quantity - linkedCount(r, "kept")
		}
	default:
		return false
	}
	return true
}

// Older production receipts can predate dispatch_ref. Reconstruct the same
// reference from the accepted ship receipt and its cumulative delta, then
// match every individually stored part. Never join by quantity or time.
func (w Workspace) freightProgress(resource string, rows []Record, children map[string]*Record) []LinkedProgress {
	totals := map[string]*LinkedProgress{}
	for _, at := range w.index.resources[resource].history {
		entry := w.Receipts[at]
		if entry.Action != "ship" {
			continue
		}
		r := entry.Record
		p, seen := totals[r.ID]
		if seen && p == nil {
			continue // A previous part did not reconcile. Suppress the entire order.
		}
		if !seen {
			p = &LinkedProgress{SourceID: r.ID, TargetResource: freightTarget}
			totals[r.ID] = p
		}
		total := linkedCount(*r, "shipped")
		qty := total - p.Quantity
		if qty <= 0 || r.Quantity > 200 {
			totals[r.ID] = nil
			continue
		}
		ref := dispatchReference(entry.Key, resource, r.ID, r.Revision, qty)
		p.Quantity = total
		parts := (qty + 59) / 60
		for i := 1; i <= parts; i++ {
			suffix := strconv.Itoa(i)
			part := children[ref+"-"+suffix]
			if part == nil {
				continue
			}
			if part.Quantity != min(qty-(i-1)*60, 60) || part.Fields["dispatch_ref"] != ref ||
				part.Fields["part"] != suffix+"/"+strconv.Itoa(parts) || !p.addFreight(*part) {
				totals[r.ID] = nil
				break
			}
		}
	}
	var out []LinkedProgress
	for _, r := range rows {
		if p := totals[r.ID]; p != nil && p.Quantity == linkedCount(r, "shipped") && p.finish() {
			out = append(out, *p)
		}
	}
	return out
}

func (p *LinkedProgress) addFreight(r Record) bool {
	signed, returned, loaded := linkedCount(r, "signed"), linkedCount(r, "returned"), linkedCount(r, "loaded")
	if signed < 0 || returned < 0 || loaded < 0 || signed+returned+loaded != r.Quantity {
		return false
	}
	switch r.State {
	case "allocated", "in_transit", "handed_over":
		if loaded == 0 || returned != 0 {
			return false
		}
	case "signed":
		if signed != r.Quantity {
			return false
		}
	case "returned":
		if returned == 0 || loaded != 0 {
			return false
		}
	case "exception":
		if loaded == 0 || returned != 0 {
			return false
		}
		p.Exception += loaded
	default:
		return false
	}
	p.Accepted += r.Quantity
	p.Completed += signed
	p.Returned += returned
	return true
}
