package simflow

import "strings"

func (o Order) maintenance() bool {
	return strings.HasPrefix(o.Item, "MNT-")
}

// writes is shared by command validation and both levels of next_actions.
// Every call returns a fresh slice so callers can safely modify their views.
func (o Order) writes() []string {
	switch o.State {
	case "draft":
		return []string{"update", "confirm", "cancel"}
	case "confirmed":
		if o.maintenance() {
			return []string{"start"}
		}
		return []string{"dispatch"}
	case "dispatched", "partially_received":
		return []string{"receive", "return"}
	case "received", "returned":
		return []string{"settle"}
	case "in_progress":
		return []string{"complete"}
	}
	return nil
}

// advance updates only the preview copy, after checking the revision and
// allowed writes. Dispatch is all-or-nothing, receipts are incremental, and
// returning closes the shipment even when nothing was received.
func (o *Order) advance(c Command) string {
	switch c.Action {
	case "confirm":
		o.State = "confirmed"
	case "cancel":
		o.State = "cancelled"
	case "dispatch":
		o.Dispatched = o.Quantity
		o.InTransit = o.Quantity
		o.State = "dispatched"
	case "receive":
		if c.Quantity > o.InTransit {
			return "insufficient_transit"
		}
		o.Received += c.Quantity
		o.InTransit -= c.Quantity
		o.State = "partially_received"
		if o.InTransit == 0 {
			o.State = "received"
		}
	case "return":
		o.Returned = o.InTransit
		o.InTransit = 0
		o.State = "returned"
	case "settle":
		// Prices are fixed on creation. At most 99 units at 3750 cents
		// each fit comfortably even on a 32-bit host.
		o.SettledCents = o.Received * o.UnitPriceCents
		o.State = "settled"
	case "start":
		o.State = "in_progress"
	case "complete":
		o.State = "completed"
	}
	return ""
}

// Event.Quantity describes this operation. Event.Order is the cumulative
// snapshot. In particular, a settlement can cover zero units after a return.
func eventQuantity(c Command, o Order) int {
	switch c.Action {
	case "receive":
		return c.Quantity
	case "return":
		return o.Returned
	case "settle":
		return o.Received
	}
	return o.Quantity
}
