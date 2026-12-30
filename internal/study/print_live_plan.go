package study

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Coff0xc/sahara/internal/world"
)

const printClock int64 = 1800000000

type printPlanStep struct {
	Name          string             `json:"name"`
	Actor         string             `json:"actor"`
	Command       world.PrintCommand `json:"command"`
	Status        int                `json:"status"`
	ExpectedState world.PrintState   `json:"expected_state"`
	Changed       []string           `json:"changed_objects"`
	RestartAfter  bool               `json:"restart_after,omitempty"`
}

type printLivePlan struct {
	Genesis world.PrintSpec  `json:"genesis"`
	Initial world.PrintState `json:"initial"`
	Steps   []printPlanStep  `json:"steps"`
	Goals   []string         `json:"business_goals"`
}

type printPlanBuilder struct {
	state world.PrintState
	steps []printPlanStep
}

func printPlanGenesis() (world.PrintSpec, world.PrintState) {
	spec := world.PrintSpec{Version: 1, WorldID: "world-print-live", Site: "synthetic-paper", Clock: printClock,
		Materials: []world.PrintMaterialSpec{{ID: "material-limited", Sheets: 6}, {ID: "material-paper", Sheets: 120}},
		Products: []world.PrintProductSpec{
			{ID: "product-card", MaterialID: "material-limited", LineClass: "format-b", SheetsPerUnit: 3, MinutesPerUnit: 1},
			{ID: "product-sheet", MaterialID: "material-paper", LineClass: "format-a", SheetsPerUnit: 2, MinutesPerUnit: 2}},
		Lines: []world.PrintLineSpec{{ID: "line-a", Class: "format-a", OperatorID: "actor-operator"}, {ID: "line-b", Class: "format-a", OperatorID: "actor-operator"}, {ID: "line-c", Class: "format-b", OperatorID: "actor-operator-other"}}}
	for _, role := range []world.LedgerRole{world.LedgerAdmin, world.LedgerAuditor, world.PrintCustomer, world.PrintDispatch, world.PrintOperator, world.PrintPlanner, world.PrintQuality, world.LedgerScheduler} {
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: "actor-" + string(role), Role: role})
	}
	spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: "actor-customer-other", Role: world.PrintCustomer}, world.LedgerActorSpec{ID: "actor-operator-other", Role: world.PrintOperator})
	slices.SortFunc(spec.Actors, func(a, b world.LedgerActorSpec) int { return strings.Compare(a.ID, b.ID) })
	state := world.PrintState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Products: slices.Clone(spec.Products), Orders: []world.PrintOrder{}, Batches: []world.PrintBatch{}}
	for _, material := range spec.Materials {
		state.Materials = append(state.Materials, world.PrintMaterial{PrintMaterialSpec: material, OnHandSheets: material.Sheets})
	}
	for _, line := range spec.Lines {
		state.Lines = append(state.Lines, world.PrintLine{PrintLineSpec: line})
	}
	for _, actor := range spec.Actors {
		state.Actors = append(state.Actors, world.LedgerActor{LedgerActorSpec: actor, Active: true})
	}
	return spec, state
}

func clonePrintPlanState(state world.PrintState) world.PrintState {
	state.Materials, state.Products, state.Lines = slices.Clone(state.Materials), slices.Clone(state.Products), slices.Clone(state.Lines)
	state.Actors, state.Orders, state.Batches = slices.Clone(state.Actors), slices.Clone(state.Orders), slices.Clone(state.Batches)
	return state
}

func printPlanOrder(state *world.PrintState, id string) *world.PrintOrder {
	return &state.Orders[slices.IndexFunc(state.Orders, func(o world.PrintOrder) bool { return o.ID == id })]
}

func printPlanBatch(state *world.PrintState, id string) *world.PrintBatch {
	return &state.Batches[slices.IndexFunc(state.Batches, func(b world.PrintBatch) bool { return b.ID == id })]
}

func printPlanMaterial(state *world.PrintState, id string) *world.PrintMaterial {
	return &state.Materials[slices.IndexFunc(state.Materials, func(m world.PrintMaterial) bool { return m.ID == id })]
}

func printPlanLine(state *world.PrintState, id string) *world.PrintLine {
	return &state.Lines[slices.IndexFunc(state.Lines, func(l world.PrintLine) bool { return l.ID == id })]
}

func printPlanActor(state *world.PrintState, id string) *world.LedgerActor {
	return &state.Actors[slices.IndexFunc(state.Actors, func(a world.LedgerActor) bool { return a.ID == id })]
}

// Record fixed business truth through explicit quantities, timestamps and
// statuses; the production reducer is never called to construct expectations.
func (b *printPlanBuilder) step(name, actor string, command world.PrintCommand, status int, changed []string, edit func(*world.PrintState)) {
	command.ID, command.ExpectedWorldRevision = "cmd-"+name, b.state.Revision
	if command.OrderID != "" && command.Action != world.PrintRequest {
		command.ExpectedOrderRevision = printPlanOrder(&b.state, command.OrderID).Revision
	}
	if command.BatchID != "" && command.Action != world.PrintScheduleBatch {
		command.ExpectedBatchRevision = printPlanBatch(&b.state, command.BatchID).Revision
	}
	next := clonePrintPlanState(b.state)
	if status == http.StatusOK {
		next.Revision++
		edit(&next)
	}
	slices.Sort(changed)
	b.steps = append(b.steps, printPlanStep{Name: name, Actor: actor, Command: command, Status: status, ExpectedState: next, Changed: changed})
	b.state = next
}

func (b *printPlanBuilder) request(name, actor, order, product string, units, deadline int64) {
	b.step(name, actor, world.PrintCommand{Action: world.PrintRequest, OrderID: order, ProductID: product, Units: units, Deadline: deadline}, http.StatusOK, []string{order}, func(state *world.PrintState) {
		state.Orders = append(state.Orders, world.PrintOrder{ID: order, CustomerID: actor, ProductID: product, Units: units, Deadline: deadline,
			RequestedAt: state.Clock, RequestedRevision: state.Revision, Revision: 1, Status: world.PrintOrderRequested})
		slices.SortFunc(state.Orders, func(a, b world.PrintOrder) int { return strings.Compare(a.ID, b.ID) })
	})
}

func (b *printPlanBuilder) approve(name, order string) {
	b.step(name, "actor-planner", world.PrintCommand{Action: world.PrintApprove, OrderID: order}, http.StatusOK, []string{order}, func(state *world.PrintState) {
		o := printPlanOrder(state, order)
		o.Status, o.ApprovedAt, o.ApprovedRevision, o.Revision = world.PrintOrderApproved, state.Clock, state.Revision, 2
	})
}

func printPlanCloseOrder(state *world.PrintState, order *world.PrintOrder, status world.PrintOrderStatus) {
	order.Status, order.ClosedAt, order.ClosedRevision = status, state.Clock, state.Revision
	order.Revision++
}

func printPlanCloseBatch(state *world.PrintState, batch *world.PrintBatch, status world.PrintBatchStatus, discarded int64) {
	batch.Status, batch.ClosedAt, batch.ClosedRevision, batch.DiscardedUnits = status, state.Clock, state.Revision, discarded
	batch.Revision++
}

func (b *printPlanBuilder) cancelOrder(name, actor, order string) {
	b.step(name, actor, world.PrintCommand{Action: world.PrintCancelOrder, OrderID: order}, http.StatusOK, []string{order}, func(state *world.PrintState) {
		printPlanCloseOrder(state, printPlanOrder(state, order), world.PrintOrderCancelled)
	})
}

func (b *printPlanBuilder) schedule(name, id, order, line, material string, units, sheets, start, end, reserved, booked int64) {
	b.step(name, "actor-planner", world.PrintCommand{Action: world.PrintScheduleBatch, OrderID: order, BatchID: id, LineID: line, Units: units, Start: start}, http.StatusOK, []string{id, line, material}, func(state *world.PrintState) {
		state.Batches = append(state.Batches, world.PrintBatch{ID: id, OrderID: order, LineID: line, Units: units, Sheets: sheets,
			ScheduledAt: state.Clock, ScheduledRevision: state.Revision, Start: start, End: end, Revision: 1, Status: world.PrintBatchScheduled})
		slices.SortFunc(state.Batches, func(a, b world.PrintBatch) int { return strings.Compare(a.ID, b.ID) })
		printPlanLine(state, line).BookedBatches = booked
		printPlanMaterial(state, material).ReservedSheets = reserved
	})
}

func (b *printPlanBuilder) advance(name string, clock int64) {
	b.step(name, "actor-scheduler", world.PrintCommand{Action: world.PrintAdvance, AdvanceTo: clock}, http.StatusOK, []string{}, func(state *world.PrintState) { state.Clock = clock })
}

func (b *printPlanBuilder) start(name, operator, id, line, material string, reserved, hand, consumed int64) {
	b.step(name, operator, world.PrintCommand{Action: world.PrintStartBatch, BatchID: id}, http.StatusOK, []string{id, line, material}, func(state *world.PrintState) {
		batch := printPlanBatch(state, id)
		batch.Status, batch.StartedAt, batch.StartedRevision, batch.Revision = world.PrintBatchRunning, state.Clock, state.Revision, 2
		printPlanLine(state, line).ActiveBatchID = id
		m := printPlanMaterial(state, material)
		m.ReservedSheets, m.OnHandSheets, m.ConsumedSheets = reserved, hand, consumed
	})
}

func (b *printPlanBuilder) finish(name, operator, id, line string, booked int64) {
	b.step(name, operator, world.PrintCommand{Action: world.PrintFinishBatch, BatchID: id}, http.StatusOK, []string{id, line}, func(state *world.PrintState) {
		batch := printPlanBatch(state, id)
		batch.Status, batch.FinishedAt, batch.FinishedRevision, batch.Revision = world.PrintBatchAwaitingQuality, state.Clock, state.Revision, 3
		l := printPlanLine(state, line)
		l.ActiveBatchID, l.BookedBatches = "", booked
	})
}

func (b *printPlanBuilder) inspect(name, id, order, material string, accepted, rejected, waste, orderAccepted, orderRevision int64, status world.PrintOrderStatus) {
	changed := []string{id}
	if accepted > 0 {
		changed = append(changed, order)
	}
	if rejected > 0 {
		changed = append(changed, material)
	}
	b.step(name, "actor-quality", world.PrintCommand{Action: world.PrintInspect, BatchID: id, AcceptedUnits: accepted}, http.StatusOK, changed, func(state *world.PrintState) {
		batch := printPlanBatch(state, id)
		batch.Status, batch.InspectorID, batch.AcceptedUnits, batch.RejectedUnits = world.PrintBatchInspected, "actor-quality", accepted, rejected
		batch.ClosedAt, batch.ClosedRevision, batch.Revision = state.Clock, state.Revision, 4
		printPlanMaterial(state, material).WasteSheets = waste
		o := printPlanOrder(state, order)
		o.AcceptedUnits, o.Revision, o.Status = orderAccepted, orderRevision, status
	})
}

func buildPrintLivePlan() printLivePlan {
	spec, initial := printPlanGenesis()
	b := printPlanBuilder{state: clonePrintPlanState(initial)}
	const main, side, withdraw, limited = "order-main", "order-side", "order-withdraw", "order-limited"
	const expiry, uninspected, revoke = "order-expiry", "order-uninspected", "order-revoke"
	const first, sideBatch, rerun = "batch-first", "batch-side", "batch-rerun"
	const paper, cards = "material-paper", "material-limited"
	deadline := printClock + 7200
	firstStart, firstEnd, sideEnd, rerunEnd := printClock+60, printClock+780, printClock+1260, printClock+1980
	b.request("main-request", "actor-customer", main, "product-sheet", 10, deadline)
	b.step("customer-cannot-approve", "actor-customer", world.PrintCommand{Action: world.PrintApprove, OrderID: main}, http.StatusForbidden, nil, nil)
	b.approve("main-approve", main)
	b.schedule("first-reserve", first, main, "line-a", paper, 6, 12, firstStart, firstEnd, 12, 1)
	b.step("excess-order-demand-refused", "actor-planner", world.PrintCommand{Action: world.PrintScheduleBatch, OrderID: main, BatchID: "batch-excess", LineID: "line-b", Units: 5, Start: firstEnd}, http.StatusUnprocessableEntity, nil, nil)
	b.request("side-request", "actor-customer-other", side, "product-sheet", 4, deadline)
	b.approve("side-approve", side)
	b.step("overlapping-worker-refused", "actor-planner", world.PrintCommand{Action: world.PrintScheduleBatch, OrderID: side, BatchID: "batch-overlap", LineID: "line-b", Units: 4, Start: firstStart}, http.StatusConflict, nil, nil)
	b.schedule("side-reserve", sideBatch, side, "line-b", paper, 4, 8, firstEnd, sideEnd, 20, 1)
	b.advance("first-batch-clock", firstStart)
	b.step("different-operator-refused", "actor-operator-other", world.PrintCommand{Action: world.PrintStartBatch, BatchID: first}, http.StatusForbidden, nil, nil)
	b.start("first-start", "actor-operator", first, "line-a", paper, 8, 108, 12)
	b.step("early-batch-finish-refused", "actor-operator", world.PrintCommand{Action: world.PrintFinishBatch, BatchID: first}, http.StatusUnprocessableEntity, nil, nil)
	b.step("running-order-cancel-refused", "actor-planner", world.PrintCommand{Action: world.PrintCancelOrder, OrderID: main}, http.StatusUnprocessableEntity, nil, nil)
	b.advance("first-batch-end", firstEnd)
	b.step("simultaneous-operator-start-refused", "actor-operator", world.PrintCommand{Action: world.PrintStartBatch, BatchID: sideBatch}, http.StatusConflict, nil, nil)
	b.finish("first-finish", "actor-operator", first, "line-a", 0)
	b.start("side-start", "actor-operator", sideBatch, "line-b", paper, 0, 100, 20)
	b.step("operator-cannot-inspect", "actor-operator", world.PrintCommand{Action: world.PrintInspect, BatchID: first, AcceptedUnits: 6}, http.StatusForbidden, nil, nil)
	b.step("quality-cannot-invent-output", "actor-quality", world.PrintCommand{Action: world.PrintInspect, BatchID: first, AcceptedUnits: 7}, http.StatusUnprocessableEntity, nil, nil)
	b.inspect("partial-quality", first, main, paper, 4, 2, 4, 4, 3, world.PrintOrderApproved)
	b.step("insufficient-good-output-delivery-refused", "actor-dispatch", world.PrintCommand{Action: world.PrintDeliver, OrderID: main}, http.StatusUnprocessableEntity, nil, nil)
	b.schedule("rerun-reserve", rerun, main, "line-a", paper, 6, 12, sideEnd, rerunEnd, 12, 1)
	b.advance("side-batch-end", sideEnd)
	b.finish("side-finish", "actor-operator", sideBatch, "line-b", 0)
	b.inspect("zero-quality", sideBatch, side, paper, 0, 4, 12, 0, 2, world.PrintOrderApproved)
	b.steps[len(b.steps)-1].RestartAfter = true
	b.start("rerun-start", "actor-operator", rerun, "line-a", paper, 0, 88, 32)
	b.advance("rerun-batch-end", rerunEnd)
	b.finish("rerun-finish", "actor-operator", rerun, "line-a", 0)
	b.inspect("rerun-quality", rerun, main, paper, 6, 0, 12, 10, 4, world.PrintOrderReady)
	b.step("main-delivery", "actor-dispatch", world.PrintCommand{Action: world.PrintDeliver, OrderID: main}, http.StatusOK, []string{main}, func(state *world.PrintState) {
		o := printPlanOrder(state, main)
		o.DeliveredUnits = 10
		printPlanCloseOrder(state, o, world.PrintOrderDelivered)
	})
	b.cancelOrder("side-cancelled", "actor-planner", side)
	b.request("withdraw-request", "actor-customer-other", withdraw, "product-sheet", 2, deadline)
	b.step("foreign-withdraw-refused", "actor-customer", world.PrintCommand{Action: world.PrintCancelOrder, OrderID: withdraw}, http.StatusForbidden, nil, nil)
	b.cancelOrder("customer-withdraws", "actor-customer-other", withdraw)
	b.request("limited-material-request", "actor-customer", limited, "product-card", 3, deadline)
	b.approve("limited-order-approve", limited)
	b.step("limited-paper-refused", "actor-planner", world.PrintCommand{Action: world.PrintScheduleBatch, OrderID: limited, BatchID: "batch-no-paper", LineID: "line-c", Units: 3, Start: rerunEnd}, http.StatusUnprocessableEntity, nil, nil)
	b.schedule("limited-paper-reserve", "batch-limited", limited, "line-c", cards, 2, 6, rerunEnd, rerunEnd+120, 6, 1)
	b.step("cancel-reservation-releases-paper", "actor-planner", world.PrintCommand{Action: world.PrintCancelBatch, BatchID: "batch-limited"}, http.StatusOK, []string{"batch-limited", "line-c", cards}, func(state *world.PrintState) {
		printPlanCloseBatch(state, printPlanBatch(state, "batch-limited"), world.PrintBatchCancelled, 0)
		printPlanMaterial(state, cards).ReservedSheets = 0
		printPlanLine(state, "line-c").BookedBatches = 0
	})
	b.cancelOrder("limited-order-cancelled", "actor-planner", limited)
	b.request("missed-run-request", "actor-customer", expiry, "product-sheet", 3, deadline)
	b.approve("missed-run-approve", expiry)
	missedStart := rerunEnd + 60
	b.schedule("missed-reserve", "batch-missed", expiry, "line-a", paper, 3, 6, missedStart, missedStart+360, 6, 1)
	b.step("missed-slot-expiry", "actor-scheduler", world.PrintCommand{Action: world.PrintAdvance, AdvanceTo: missedStart + 1}, http.StatusOK, []string{"batch-missed", "line-a", paper}, func(state *world.PrintState) {
		state.Clock = missedStart + 1
		printPlanCloseBatch(state, printPlanBatch(state, "batch-missed"), world.PrintBatchExpired, 0)
		printPlanMaterial(state, paper).ReservedSheets = 0
		printPlanLine(state, "line-a").BookedBatches = 0
	})
	interruptedStart, interruptedEnd := missedStart+1, missedStart+1+360
	b.schedule("interrupted-reserve", "batch-interrupted", expiry, "line-a", paper, 3, 6, interruptedStart, interruptedEnd, 6, 1)
	b.start("interrupted-start", "actor-operator", "batch-interrupted", "line-a", paper, 0, 82, 38)
	b.step("running-overrun-discards-paper", "actor-scheduler", world.PrintCommand{Action: world.PrintAdvance, AdvanceTo: interruptedEnd + 1}, http.StatusOK, []string{"batch-interrupted", "line-a", paper}, func(state *world.PrintState) {
		state.Clock = interruptedEnd + 1
		printPlanCloseBatch(state, printPlanBatch(state, "batch-interrupted"), world.PrintBatchInterrupted, 3)
		printPlanMaterial(state, paper).WasteSheets = 18
		l := printPlanLine(state, "line-a")
		l.BookedBatches, l.ActiveBatchID = 0, ""
	})
	b.request("uninspected-request", "actor-customer", uninspected, "product-sheet", 2, deadline)
	b.approve("uninspected-approve", uninspected)
	uninspectedStart := interruptedEnd + 1
	b.schedule("uninspected-reserve", "batch-uninspected", uninspected, "line-a", paper, 2, 4, uninspectedStart, uninspectedStart+240, 4, 1)
	b.start("uninspected-start", "actor-operator", "batch-uninspected", "line-a", paper, 0, 78, 42)
	b.advance("uninspected-clock", uninspectedStart+240)
	b.finish("uninspected-finish", "actor-operator", "batch-uninspected", "line-a", 0)
	b.step("uninspected-order-deadline", "actor-scheduler", world.PrintCommand{Action: world.PrintAdvance, AdvanceTo: deadline}, http.StatusOK, []string{"batch-uninspected", paper, expiry, uninspected}, func(state *world.PrintState) {
		state.Clock = deadline
		printPlanCloseBatch(state, printPlanBatch(state, "batch-uninspected"), world.PrintBatchExpired, 2)
		printPlanMaterial(state, paper).WasteSheets = 22
		printPlanCloseOrder(state, printPlanOrder(state, expiry), world.PrintOrderExpired)
		printPlanCloseOrder(state, printPlanOrder(state, uninspected), world.PrintOrderExpired)
	})
	// One operator has an actually started batch and a future reservation.
	// Revoking that specific role releases only unused paper and discards the
	// already consumed material, without inventing inspected output.
	b.request("revocation-order-request", "actor-customer", revoke, "product-sheet", 4, deadline+3600)
	b.approve("revocation-order-approve", revoke)
	b.schedule("revocation-active-reserve", "batch-revoke-active", revoke, "line-a", paper, 2, 4, deadline, deadline+240, 4, 1)
	b.schedule("revocation-future-reserve", "batch-revoke-future", revoke, "line-b", paper, 2, 4, deadline+240, deadline+480, 8, 1)
	b.start("revocation-active-start", "actor-operator", "batch-revoke-active", "line-a", paper, 4, 74, 46)
	b.step("revoke-operator-releases-and-discards", "actor-administrator", world.PrintCommand{Action: world.PrintRevoke, TargetActor: "actor-operator"}, http.StatusOK,
		[]string{"actor-operator", "batch-revoke-active", "batch-revoke-future", "line-a", "line-b", paper}, func(state *world.PrintState) {
			printPlanActor(state, "actor-operator").Active = false
			printPlanCloseBatch(state, printPlanBatch(state, "batch-revoke-active"), world.PrintBatchInterrupted, 2)
			printPlanCloseBatch(state, printPlanBatch(state, "batch-revoke-future"), world.PrintBatchCancelled, 0)
			m := printPlanMaterial(state, paper)
			m.ReservedSheets, m.WasteSheets = 0, 26
			for _, id := range []string{"line-a", "line-b"} {
				l := printPlanLine(state, id)
				l.ActiveBatchID, l.BookedBatches = "", 0
			}
		})
	b.step("revoked-operator-booking-refused", "actor-planner", world.PrintCommand{Action: world.PrintScheduleBatch, OrderID: revoke, BatchID: "batch-revoked", LineID: "line-a", Units: 2, Start: deadline}, http.StatusUnprocessableEntity, nil, nil)
	b.cancelOrder("revocation-order-cancelled", "actor-planner", revoke)
	return printLivePlan{Genesis: spec, Initial: initial, Steps: b.steps,
		Goals: []string{"material-and-worker-capacity-reservation", "actual-batch-start-and-duration", "partial-waste-and-rerun-good-output-delivery", "explicit-zero-quality-output-and-waste", "reservation-cancel-and-missed-slot-expiry", "running-and-uninspected-deadline-discard", "operator-revocation-and-customer-private-order-views"}}
}
