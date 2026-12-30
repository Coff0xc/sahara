package simflow

// Each order has a dedicated slot for one successful terminal write. This
// leaves maxReceipts ordinary slots and a hard total of maxReceipts+maxOrders.
// Errors are ordinary receipts, even for an attempted terminal operation.
func terminalReceipt(action string, status int) bool {
	return status == 200 && (action == "cancel" || action == "complete" || action == "settle")
}

// The cheapest route out of a draft is cancellation. After confirmation
// there must be room to dispatch and clear transit, or start maintenance.
// Settlement and completion use the dedicated terminal slot.
func (o Order) reserve() int {
	switch o.State {
	case "confirmed":
		if o.maintenance() {
			return 1
		}
		return 2
	case "dispatched", "partially_received":
		return 1
	}
	return 0
}

type receiptBudget struct {
	remaining int
	reserved  int
}

func (s *session) budget() receiptBudget {
	b := receiptBudget{remaining: maxReceipts}
	for _, r := range s.receipts {
		if !terminalReceipt(r.cmd.Action, r.result.Status) {
			b.remaining--
		}
	}
	for _, o := range s.orders {
		b.reserved += o.reserve()
	}
	return b
}

func (b receiptBudget) free() int { return b.remaining - b.reserved }

// One create action is advertised for the whole catalog. Allow a new draft
// only if even a stock order could be created, confirmed and fulfilled.
func (b receiptBudget) canCreate() bool { return b.free() >= 4 }

func (b receiptBudget) report(r Result) Result {
	r.ReceiptsRemaining = b.remaining
	r.ReceiptsReserved = b.reserved
	return r
}

// Limit hints describe the snapshot being returned. In particular, last-slot
// receipt of a shipment must close transit, not leave a partial balance.
func (b receiptBudget) view(o Order) Order {
	o.NextActions = o.writes()
	if o.State == "draft" {
		confirmed := o
		confirmed.State = "confirmed"
		if b.free() < 1+confirmed.reserve() {
			o.NextActions = []string{"update", "cancel"}
		}
		if b.free() < 1 {
			o.NextActions = []string{"cancel"}
		}
	}
	if o.InTransit > 0 {
		o.ReceiveMin = 1
		if b.free() == 0 {
			o.ReceiveMin = o.InTransit
		}
	}
	if len(o.NextActions) == 0 {
		o.NextActions = []string{"history"}
	}
	return o
}
