package world

import (
	"cmp"
	"fmt"
	"slices"
)

func printIntegrity(message string) error { return fmt.Errorf("%w: %s", ErrLedgerIntegrity, message) }

// Independently reconstruct order quantities, historical paper commitments,
// actual work-slot occupation and quality losses from every batch milestone.
func validatePrintState(spec PrintSpec, state PrintState) error {
	normal, genesis, err := initializePrint(spec)
	if err != nil || ledgerDigest(normal) != ledgerDigest(spec) || state.Version != spec.Version || state.WorldID != spec.WorldID || state.Site != spec.Site || state.Clock < spec.Clock || state.Clock > maxLedgerClock || state.Revision < 0 || state.Revision > MaxLedgerEvents ||
		len(state.Materials) != len(genesis.Materials) || len(state.Lines) != len(genesis.Lines) || len(state.Actors) != len(genesis.Actors) || !slices.Equal(state.Products, genesis.Products) || len(state.Orders) > maxPrintOrders || len(state.Batches) > maxPrintBatches || state.Orders == nil || state.Batches == nil {
		return printIntegrity("state does not match genesis")
	}
	for i, a := range state.Actors {
		if a.LedgerActorSpec != genesis.Actors[i].LedgerActorSpec {
			return printIntegrity("printing actor identity changed")
		}
	}
	for i, m := range state.Materials {
		if m.PrintMaterialSpec != genesis.Materials[i].PrintMaterialSpec {
			return printIntegrity("material identity changed")
		}
	}
	for i, line := range state.Lines {
		if line.PrintLineSpec != genesis.Lines[i].PrintLineSpec {
			return printIntegrity("virtual line identity changed")
		}
	}
	requested := map[int64]bool{}
	for i, order := range state.Orders {
		owner := state.actorIndex(order.CustomerID)
		if !ledgerID(order.ID, "order") || i > 0 && state.Orders[i-1].ID >= order.ID || owner < 0 || state.Actors[owner].Role != PrintCustomer || state.productIndex(order.ProductID) < 0 ||
			order.Units < 1 || order.Units > 1000 || order.RequestedAt < spec.Clock || order.RequestedAt > state.Clock || order.RequestedRevision < 1 || order.RequestedRevision > state.Revision || requested[order.RequestedRevision] ||
			order.Deadline <= order.RequestedAt || order.Deadline > order.RequestedAt+maxLedgerDue || order.Deadline > maxLedgerClock || order.Revision < 1 || order.Revision > state.Revision-order.RequestedRevision+1 || order.AcceptedUnits < 0 || order.AcceptedUnits > order.Units || order.DeliveredUnits < 0 || order.DeliveredUnits > order.AcceptedUnits {
			return printIntegrity("invalid order identity, owner, units or timeline")
		}
		requested[order.RequestedRevision] = true
		if err := validatePrintOrderTimeline(state, order); err != nil {
			return err
		}
	}
	events := make([]printMilestone, 0, len(state.Batches)*4)
	for i, batch := range state.Batches {
		orderIndex, found := state.orderIndex(batch.OrderID)
		lineIndex := state.lineIndex(batch.LineID)
		if !ledgerID(batch.ID, "batch") || i > 0 && state.Batches[i-1].ID >= batch.ID || !found || lineIndex < 0 {
			return printIntegrity("invalid or duplicate batch identity")
		}
		order, line := state.Orders[orderIndex], state.Lines[lineIndex]
		product := state.Products[state.productIndex(order.ProductID)]
		if order.ApprovedRevision == 0 || line.Class != product.LineClass || batch.Units < 1 || batch.Units > 100 || batch.Sheets != batch.Units*product.SheetsPerUnit || batch.Units*product.MinutesPerUnit > 480 ||
			batch.ScheduledAt < order.ApprovedAt || batch.ScheduledAt > state.Clock || batch.ScheduledRevision <= order.ApprovedRevision || batch.ScheduledRevision > state.Revision || batch.Start < batch.ScheduledAt || batch.Start > maxLedgerClock || batch.End != batch.Start+batch.Units*product.MinutesPerUnit*60 || batch.End >= order.Deadline || batch.Revision < 1 || batch.Revision > state.Revision-batch.ScheduledRevision+1 {
			return printIntegrity("batch product, material, booking window or revision differs")
		}
		if err := validatePrintBatchTimeline(state, order, line, batch); err != nil {
			return err
		}
		events = append(events, printMilestone{batch.ScheduledRevision, i, "schedule"})
		if batch.StartedRevision != 0 {
			events = append(events, printMilestone{batch.StartedRevision, i, "start"})
		}
		if batch.FinishedRevision != 0 {
			events = append(events, printMilestone{batch.FinishedRevision, i, "finish"})
		}
		if batch.ClosedRevision != 0 {
			events = append(events, printMilestone{batch.ClosedRevision, i, "close"})
		}
	}
	return reconcilePrintTimeline(genesis, state, events)
}

func validatePrintOrderTimeline(state PrintState, order PrintOrder) error {
	if order.ApprovedRevision == 0 {
		if order.ApprovedAt != 0 {
			return printIntegrity("approval time without revision")
		}
	} else if order.ApprovedRevision <= order.RequestedRevision || order.ApprovedRevision > state.Revision || order.ApprovedAt < order.RequestedAt || order.ApprovedAt >= order.Deadline || order.ApprovedAt > state.Clock {
		return printIntegrity("invalid order approval")
	}
	if terminalPrintOrder(order.Status) {
		if order.ClosedRevision <= order.RequestedRevision || order.ClosedRevision <= order.ApprovedRevision || order.ClosedRevision > state.Revision || order.ClosedAt < order.RequestedAt || order.ClosedAt < order.ApprovedAt || order.ClosedAt > state.Clock ||
			order.Status == PrintOrderExpired && order.ClosedAt < order.Deadline || order.Status != PrintOrderExpired && order.ClosedAt >= order.Deadline {
			return printIntegrity("invalid terminal print order")
		}
	} else if order.ClosedAt != 0 || order.ClosedRevision != 0 || state.Clock >= order.Deadline {
		return printIntegrity("open order is closed or expired")
	}
	approved := order.ApprovedRevision != 0
	switch order.Status {
	case PrintOrderRequested, PrintOrderRejected:
		if !approved && order.AcceptedUnits == 0 && order.DeliveredUnits == 0 {
			return nil
		}
	case PrintOrderApproved:
		if approved && order.AcceptedUnits < order.Units && order.DeliveredUnits == 0 {
			return nil
		}
	case PrintOrderReady:
		if approved && order.AcceptedUnits == order.Units && order.DeliveredUnits == 0 {
			return nil
		}
	case PrintOrderDelivered:
		if approved && order.AcceptedUnits == order.Units && order.DeliveredUnits == order.Units {
			return nil
		}
	case PrintOrderCancelled, PrintOrderExpired:
		if (approved || order.AcceptedUnits == 0) && order.DeliveredUnits == 0 {
			return nil
		}
	}
	return printIntegrity("order status and accepted or delivered quantities disagree")
}

func validatePrintBatchTimeline(state PrintState, order PrintOrder, line PrintLine, batch PrintBatch) error {
	started, finished, closed := batch.StartedRevision != 0, batch.FinishedRevision != 0, batch.ClosedRevision != 0
	var revision int64 = 1
	if !started {
		if batch.StartedAt != 0 {
			return printIntegrity("batch start without revision")
		}
	} else {
		if batch.StartedAt != batch.Start || batch.StartedAt > state.Clock || batch.StartedRevision <= batch.ScheduledRevision || batch.StartedRevision > state.Revision {
			return printIntegrity("actual batch start does not match booking")
		}
		revision++
	}
	if !finished {
		if batch.FinishedAt != 0 {
			return printIntegrity("batch finish without revision")
		}
	} else {
		if !started || batch.FinishedAt != batch.End || batch.FinishedAt > state.Clock || batch.FinishedRevision <= batch.StartedRevision || batch.FinishedRevision > state.Revision {
			return printIntegrity("actual batch finish does not match work duration")
		}
		revision++
	}
	if !closed {
		if batch.ClosedAt != 0 || batch.AcceptedUnits != 0 || batch.RejectedUnits != 0 || batch.DiscardedUnits != 0 || batch.InspectorID != "" || terminalPrintBatch(batch.Status) || terminalPrintOrder(order.Status) {
			return printIntegrity("open batch includes terminal output")
		}
	} else {
		if !terminalPrintBatch(batch.Status) || batch.ClosedAt < batch.ScheduledAt || batch.ClosedAt < batch.StartedAt || batch.ClosedAt < batch.FinishedAt || batch.ClosedAt > state.Clock || batch.ClosedRevision <= batch.ScheduledRevision || batch.ClosedRevision <= batch.StartedRevision || batch.ClosedRevision <= batch.FinishedRevision || batch.ClosedRevision > state.Revision ||
			terminalPrintOrder(order.Status) && (batch.ClosedAt > order.ClosedAt || batch.ClosedRevision > order.ClosedRevision) {
			return printIntegrity("invalid batch closure")
		}
		revision++
	}
	if batch.Revision != revision || batch.AcceptedUnits < 0 || batch.RejectedUnits < 0 || batch.DiscardedUnits < 0 || batch.AcceptedUnits > batch.Units || batch.RejectedUnits > batch.Units || batch.DiscardedUnits > batch.Units {
		return printIntegrity("batch revision or output quantity differs")
	}
	if batch.Status != PrintBatchInspected && (batch.InspectorID != "" || batch.AcceptedUnits != 0 || batch.RejectedUnits != 0) {
		return printIntegrity("uninspected material counted as accepted or rejected")
	}
	switch batch.Status {
	case PrintBatchScheduled:
		if !started && !finished && !closed && batch.DiscardedUnits == 0 && state.Clock <= batch.Start && state.Actors[state.actorIndex(line.OperatorID)].Active {
			return nil
		}
	case PrintBatchRunning:
		if started && !finished && !closed && batch.DiscardedUnits == 0 && state.Clock <= batch.End && state.Actors[state.actorIndex(line.OperatorID)].Active {
			return nil
		}
	case PrintBatchAwaitingQuality:
		if started && finished && !closed && batch.DiscardedUnits == 0 && state.Clock < order.Deadline {
			return nil
		}
	case PrintBatchInspected:
		inspector := state.actorIndex(batch.InspectorID)
		if started && finished && closed && inspector >= 0 && state.Actors[inspector].Role == PrintQuality && batch.AcceptedUnits+batch.RejectedUnits == batch.Units && batch.DiscardedUnits == 0 && batch.ClosedAt < order.Deadline {
			return nil
		}
	case PrintBatchCancelled:
		if !started && !finished && closed && batch.DiscardedUnits == 0 && batch.ClosedAt <= batch.Start {
			return nil
		}
	case PrintBatchExpired:
		if closed && (!started && !finished && batch.DiscardedUnits == 0 && batch.ClosedAt > batch.Start || started && finished && batch.DiscardedUnits == batch.Units && batch.ClosedAt >= order.Deadline) {
			return nil
		}
	case PrintBatchInterrupted:
		if started && !finished && closed && batch.DiscardedUnits == batch.Units {
			return nil
		}
	}
	return printIntegrity("batch progress and independently accounted output disagree")
}

type printMilestone struct {
	revision int64
	batch    int
	action   string
}

func reconcilePrintTimeline(genesis, state PrintState, events []printMilestone) error {
	slices.SortFunc(events, func(a, b printMilestone) int {
		if n := cmp.Compare(a.revision, b.revision); n != 0 {
			return n
		}
		if n := cmp.Compare(a.action, b.action); n != 0 {
			return n
		}
		return cmp.Compare(state.Batches[a.batch].ID, state.Batches[b.batch].ID)
	})
	materials, lines := slices.Clone(genesis.Materials), slices.Clone(genesis.Lines)
	pending, accepted, acceptedRevisions := make([]int64, len(state.Orders)), make([]int64, len(state.Orders)), make([]int64, len(state.Orders))
	bookings := map[string]map[string]PrintBatch{}
	running := map[string]string{}
	for i, event := range events {
		if i > 0 && events[i-1].revision == event.revision && (events[i-1].action != "close" || event.action != "close") {
			return printIntegrity("incompatible batch changes have same revision")
		}
		batch := state.Batches[event.batch]
		orderIndex, _ := state.orderIndex(batch.OrderID)
		order := state.Orders[orderIndex]
		product := state.Products[state.productIndex(order.ProductID)]
		material := &materials[state.materialIndex(product.MaterialID)]
		line := &lines[state.lineIndex(batch.LineID)]
		operator := line.OperatorID
		switch event.action {
		case "schedule":
			if batch.Units > order.Units-pending[orderIndex]-accepted[orderIndex] || batch.Sheets > material.OnHandSheets-material.ReservedSheets {
				return printIntegrity("historical order or paper allocation exceeded capacity")
			}
			for _, existing := range bookings[operator] {
				if batch.Start < existing.End && existing.Start < batch.End {
					return printIntegrity("historical virtual operator slots overlap")
				}
			}
			if bookings[operator] == nil {
				bookings[operator] = map[string]PrintBatch{}
			}
			bookings[operator][batch.ID] = batch
			pending[orderIndex] += batch.Units
			material.ReservedSheets += batch.Sheets
			line.BookedBatches++
		case "start":
			if _, found := bookings[operator][batch.ID]; !found || running[operator] != "" || line.ActiveBatchID != "" || material.ReservedSheets < batch.Sheets || material.OnHandSheets < batch.Sheets {
				return printIntegrity("batch start without paper, slot or available operator")
			}
			running[operator], line.ActiveBatchID = batch.ID, batch.ID
			material.ReservedSheets -= batch.Sheets
			material.OnHandSheets -= batch.Sheets
			material.ConsumedSheets += batch.Sheets
		case "finish":
			if !releasePrintRunning(bookings, running, line, batch) {
				return printIntegrity("finished batch not occupying actual virtual slot")
			}
		case "close":
			if batch.StartedRevision == 0 {
				if _, found := bookings[operator][batch.ID]; !found || material.ReservedSheets < batch.Sheets {
					return printIntegrity("cancelled allocation not actually reserved")
				}
				delete(bookings[operator], batch.ID)
				line.BookedBatches--
				material.ReservedSheets -= batch.Sheets
			} else if batch.FinishedRevision == 0 && !releasePrintRunning(bookings, running, line, batch) {
				return printIntegrity("interrupted batch not actually occupying slot")
			}
			if pending[orderIndex] < batch.Units {
				return printIntegrity("batch closure without outstanding demand allocation")
			}
			pending[orderIndex] -= batch.Units
			accepted[orderIndex] += batch.AcceptedUnits
			if batch.AcceptedUnits > 0 {
				acceptedRevisions[orderIndex]++
			}
			material.WasteSheets += (batch.RejectedUnits + batch.DiscardedUnits) * product.SheetsPerUnit
		}
	}
	if !slices.Equal(materials, state.Materials) || !slices.Equal(lines, state.Lines) {
		return printIntegrity("material balance or virtual line occupancy does not reconcile")
	}
	for i, order := range state.Orders {
		revision := int64(1) + acceptedRevisions[i]
		if order.ApprovedRevision != 0 {
			revision++
		}
		if terminalPrintOrder(order.Status) {
			revision++
		}
		if order.Revision != revision || order.AcceptedUnits != accepted[i] || order.AcceptedUnits+pending[i] > order.Units || terminalPrintOrder(order.Status) && pending[i] != 0 {
			return printIntegrity("order output and pending production do not reconcile")
		}
	}
	return nil
}

func releasePrintRunning(bookings map[string]map[string]PrintBatch, running map[string]string, line *PrintLine, batch PrintBatch) bool {
	if _, found := bookings[line.OperatorID][batch.ID]; !found || running[line.OperatorID] != batch.ID || line.ActiveBatchID != batch.ID {
		return false
	}
	delete(bookings[line.OperatorID], batch.ID)
	delete(running, line.OperatorID)
	line.ActiveBatchID = ""
	line.BookedBatches--
	return true
}
