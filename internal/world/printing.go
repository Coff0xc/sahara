package world

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
)

// Printing is a fictional paper-product order and batch accounting domain.
// All workstations are scheduling records; there is no device command or
// physical production, control, delivery or payment interface.
const (
	PrintVersion               = 1
	maxPrintOrders             = 1024
	maxPrintBatches            = 2048
	PrintCustomer   LedgerRole = "customer"
	PrintPlanner    LedgerRole = "planner"
	PrintOperator   LedgerRole = "operator"
	PrintQuality    LedgerRole = "quality"
	PrintDispatch   LedgerRole = "dispatch"
)

type PrintOrderStatus string

const (
	PrintOrderRequested PrintOrderStatus = "requested"
	PrintOrderApproved  PrintOrderStatus = "approved"
	PrintOrderReady     PrintOrderStatus = "ready"
	PrintOrderDelivered PrintOrderStatus = "delivered"
	PrintOrderCancelled PrintOrderStatus = "cancelled"
	PrintOrderRejected  PrintOrderStatus = "rejected"
	PrintOrderExpired   PrintOrderStatus = "expired"
)

type PrintBatchStatus string

const (
	PrintBatchScheduled       PrintBatchStatus = "scheduled"
	PrintBatchRunning         PrintBatchStatus = "running"
	PrintBatchAwaitingQuality PrintBatchStatus = "awaiting_quality"
	PrintBatchInspected       PrintBatchStatus = "inspected"
	PrintBatchCancelled       PrintBatchStatus = "cancelled"
	PrintBatchExpired         PrintBatchStatus = "expired"
	PrintBatchInterrupted     PrintBatchStatus = "interrupted"
)

type PrintAction string

const (
	PrintRequest       PrintAction = "request"
	PrintApprove       PrintAction = "approve"
	PrintDecline       PrintAction = "decline"
	PrintScheduleBatch PrintAction = "schedule-batch"
	PrintStartBatch    PrintAction = "start-batch"
	PrintFinishBatch   PrintAction = "finish-batch"
	PrintInspect       PrintAction = "inspect"
	PrintDeliver       PrintAction = "deliver"
	PrintCancelOrder   PrintAction = "cancel-order"
	PrintCancelBatch   PrintAction = "cancel-batch"
	PrintAdvance       PrintAction = "advance-clock"
	PrintRevoke        PrintAction = "revoke-actor"
)

type PrintMaterialSpec struct {
	ID     string `json:"id"`
	Sheets int64  `json:"sheets"`
}

type PrintProductSpec struct {
	ID             string `json:"id"`
	MaterialID     string `json:"material_id"`
	LineClass      string `json:"line_class"`
	SheetsPerUnit  int64  `json:"sheets_per_unit"`
	MinutesPerUnit int64  `json:"minutes_per_unit"`
}

type PrintLineSpec struct {
	ID         string `json:"id"`
	Class      string `json:"class"`
	OperatorID string `json:"operator_id"`
}

type PrintSpec struct {
	Version   int                 `json:"version"`
	WorldID   string              `json:"world_id"`
	Site      string              `json:"site"`
	Clock     int64               `json:"clock_unix_seconds"`
	Materials []PrintMaterialSpec `json:"materials"`
	Products  []PrintProductSpec  `json:"products"`
	Lines     []PrintLineSpec     `json:"lines"`
	Actors    []LedgerActorSpec   `json:"actors"`
}

type PrintMaterial struct {
	PrintMaterialSpec
	OnHandSheets   int64 `json:"on_hand_sheets"`
	ReservedSheets int64 `json:"reserved_sheets"`
	ConsumedSheets int64 `json:"consumed_sheets"`
	WasteSheets    int64 `json:"waste_sheets"`
}

type PrintLine struct {
	PrintLineSpec
	BookedBatches int64  `json:"booked_batches"`
	ActiveBatchID string `json:"active_batch_id,omitempty"`
}

type PrintOrder struct {
	ID                string           `json:"id"`
	CustomerID        string           `json:"customer_id"`
	ProductID         string           `json:"product_id"`
	Units             int64            `json:"units"`
	Deadline          int64            `json:"deadline_unix_seconds"`
	RequestedAt       int64            `json:"requested_unix_seconds"`
	RequestedRevision int64            `json:"requested_revision"`
	ApprovedAt        int64            `json:"approved_unix_seconds,omitempty"`
	ApprovedRevision  int64            `json:"approved_revision,omitempty"`
	ClosedAt          int64            `json:"closed_unix_seconds,omitempty"`
	ClosedRevision    int64            `json:"closed_revision,omitempty"`
	AcceptedUnits     int64            `json:"accepted_units"`
	DeliveredUnits    int64            `json:"delivered_units"`
	Revision          int64            `json:"revision"`
	Status            PrintOrderStatus `json:"status"`
}

type PrintBatch struct {
	ID                string           `json:"id"`
	OrderID           string           `json:"order_id"`
	LineID            string           `json:"line_id"`
	Units             int64            `json:"units"`
	Sheets            int64            `json:"sheets"`
	ScheduledAt       int64            `json:"scheduled_unix_seconds"`
	ScheduledRevision int64            `json:"scheduled_revision"`
	Start             int64            `json:"start_unix_seconds"`
	End               int64            `json:"end_unix_seconds"`
	StartedAt         int64            `json:"started_unix_seconds,omitempty"`
	StartedRevision   int64            `json:"started_revision,omitempty"`
	FinishedAt        int64            `json:"finished_unix_seconds,omitempty"`
	FinishedRevision  int64            `json:"finished_revision,omitempty"`
	InspectorID       string           `json:"inspector_id,omitempty"`
	ClosedAt          int64            `json:"closed_unix_seconds,omitempty"`
	ClosedRevision    int64            `json:"closed_revision,omitempty"`
	AcceptedUnits     int64            `json:"accepted_units"`
	RejectedUnits     int64            `json:"rejected_units"`
	DiscardedUnits    int64            `json:"discarded_units"`
	Revision          int64            `json:"revision"`
	Status            PrintBatchStatus `json:"status"`
}

type PrintState struct {
	Version   int                `json:"version"`
	WorldID   string             `json:"world_id"`
	Site      string             `json:"site"`
	Clock     int64              `json:"clock_unix_seconds"`
	Revision  int64              `json:"revision"`
	Materials []PrintMaterial    `json:"materials"`
	Products  []PrintProductSpec `json:"products"`
	Lines     []PrintLine        `json:"lines"`
	Actors    []LedgerActor      `json:"actors"`
	Orders    []PrintOrder       `json:"orders"`
	Batches   []PrintBatch       `json:"batches"`
}

type PrintCommand struct {
	ID                    string      `json:"id"`
	Action                PrintAction `json:"action"`
	ExpectedWorldRevision int64       `json:"expected_world_revision"`
	OrderID               string      `json:"order_id,omitempty"`
	ExpectedOrderRevision int64       `json:"expected_order_revision,omitempty"`
	ProductID             string      `json:"product_id,omitempty"`
	Units                 int64       `json:"units,omitempty"`
	Deadline              int64       `json:"deadline_unix_seconds,omitempty"`
	BatchID               string      `json:"batch_id,omitempty"`
	ExpectedBatchRevision int64       `json:"expected_batch_revision,omitempty"`
	LineID                string      `json:"line_id,omitempty"`
	Start                 int64       `json:"start_unix_seconds,omitempty"`
	AcceptedUnits         int64       `json:"accepted_units,omitempty"`
	AdvanceTo             int64       `json:"advance_to_unix_seconds,omitempty"`
	TargetActor           string      `json:"target_actor,omitempty"`
}

func (command PrintCommand) MarshalJSON() ([]byte, error) {
	type wire PrintCommand
	if command.Action != PrintInspect {
		return json.Marshal(wire(command))
	}
	return json.Marshal(struct {
		wire
		AcceptedUnits int64 `json:"accepted_units"`
	}{wire(command), command.AcceptedUnits})
}

func printRoles() []LedgerRole {
	return []LedgerRole{PrintCustomer, PrintPlanner, PrintOperator, PrintQuality, PrintDispatch, LedgerScheduler, LedgerAdmin, LedgerAuditor}
}
func validPrintClass(class string) bool { return class == "format-a" || class == "format-b" }
func terminalPrintOrder(status PrintOrderStatus) bool {
	return slices.Contains([]PrintOrderStatus{PrintOrderDelivered, PrintOrderCancelled, PrintOrderRejected, PrintOrderExpired}, status)
}
func terminalPrintBatch(status PrintBatchStatus) bool {
	return slices.Contains([]PrintBatchStatus{PrintBatchInspected, PrintBatchCancelled, PrintBatchExpired, PrintBatchInterrupted}, status)
}
func bookedPrintBatch(status PrintBatchStatus) bool {
	return status == PrintBatchScheduled || status == PrintBatchRunning
}

func initializePrint(spec PrintSpec) (PrintSpec, PrintState, error) {
	if spec.Version != PrintVersion || !ledgerID(spec.WorldID, "world") || !validIdentifier(spec.Site, 32) || spec.Clock <= 0 || spec.Clock > maxLedgerClock ||
		len(spec.Materials) < 1 || len(spec.Materials) > 128 || len(spec.Products) < 1 || len(spec.Products) > 128 || len(spec.Lines) < 1 || len(spec.Lines) > 128 || len(spec.Actors) < 1 || len(spec.Actors) > 128 {
		return PrintSpec{}, PrintState{}, fmt.Errorf("%w: invalid printing genesis", ErrLedgerRule)
	}
	spec.Materials, spec.Products, spec.Lines, spec.Actors = slices.Clone(spec.Materials), slices.Clone(spec.Products), slices.Clone(spec.Lines), slices.Clone(spec.Actors)
	slices.SortFunc(spec.Materials, func(a, b PrintMaterialSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Products, func(a, b PrintProductSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Lines, func(a, b PrintLineSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Actors, func(a, b LedgerActorSpec) int { return cmp.Compare(a.ID, b.ID) })
	state := PrintState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock, Orders: []PrintOrder{}, Batches: []PrintBatch{}}
	roles := map[LedgerRole]bool{}
	for i, a := range spec.Actors {
		if !ledgerID(a.ID, "actor") || !slices.Contains(printRoles(), a.Role) || i > 0 && a.ID == spec.Actors[i-1].ID {
			return PrintSpec{}, PrintState{}, fmt.Errorf("%w: invalid or duplicate printing identity", ErrLedgerRule)
		}
		roles[a.Role] = true
		state.Actors = append(state.Actors, LedgerActor{LedgerActorSpec: a, Active: true})
	}
	for _, role := range printRoles() {
		if !roles[role] {
			return PrintSpec{}, PrintState{}, fmt.Errorf("%w: missing printing role %s", ErrLedgerRule, role)
		}
	}
	for i, m := range spec.Materials {
		if !ledgerID(m.ID, "material") || m.Sheets < 0 || m.Sheets > 1_000_000_000 || i > 0 && m.ID == spec.Materials[i-1].ID {
			return PrintSpec{}, PrintState{}, fmt.Errorf("%w: invalid or duplicate material", ErrLedgerRule)
		}
		state.Materials = append(state.Materials, PrintMaterial{PrintMaterialSpec: m, OnHandSheets: m.Sheets})
	}
	classes := map[string]bool{}
	for i, line := range spec.Lines {
		operator := state.actorIndex(line.OperatorID)
		if !ledgerID(line.ID, "line") || !validPrintClass(line.Class) || operator < 0 || state.Actors[operator].Role != PrintOperator || i > 0 && line.ID == spec.Lines[i-1].ID {
			return PrintSpec{}, PrintState{}, fmt.Errorf("%w: invalid virtual work slot or operator", ErrLedgerRule)
		}
		classes[line.Class] = true
		state.Lines = append(state.Lines, PrintLine{PrintLineSpec: line})
	}
	for i, p := range spec.Products {
		if !ledgerID(p.ID, "product") || state.materialIndex(p.MaterialID) < 0 || !classes[p.LineClass] || p.SheetsPerUnit < 1 || p.SheetsPerUnit > 100 || p.MinutesPerUnit < 1 || p.MinutesPerUnit > 30 || i > 0 && p.ID == spec.Products[i-1].ID {
			return PrintSpec{}, PrintState{}, fmt.Errorf("%w: invalid product material or capacity contract", ErrLedgerRule)
		}
	}
	state.Products = slices.Clone(spec.Products)
	return spec, state, nil
}

func (state PrintState) actorIndex(id string) int {
	i, ok := slices.BinarySearchFunc(state.Actors, id, func(a LedgerActor, k string) int { return cmp.Compare(a.ID, k) })
	if !ok {
		return -1
	}
	return i
}
func (state PrintState) materialIndex(id string) int {
	i, ok := slices.BinarySearchFunc(state.Materials, id, func(a PrintMaterial, k string) int { return cmp.Compare(a.ID, k) })
	if !ok {
		return -1
	}
	return i
}
func (state PrintState) productIndex(id string) int {
	i, ok := slices.BinarySearchFunc(state.Products, id, func(a PrintProductSpec, k string) int { return cmp.Compare(a.ID, k) })
	if !ok {
		return -1
	}
	return i
}
func (state PrintState) lineIndex(id string) int {
	i, ok := slices.BinarySearchFunc(state.Lines, id, func(a PrintLine, k string) int { return cmp.Compare(a.ID, k) })
	if !ok {
		return -1
	}
	return i
}
func (state PrintState) orderIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(state.Orders, id, func(a PrintOrder, k string) int { return cmp.Compare(a.ID, k) })
}
func (state PrintState) batchIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(state.Batches, id, func(a PrintBatch, k string) int { return cmp.Compare(a.ID, k) })
}
func (state PrintState) ledgerPosition() (string, int64, int64) {
	return state.WorldID, state.Revision, state.Clock
}
func (state PrintState) ledgerActor(id string) (LedgerActor, bool) {
	if i := state.actorIndex(id); i >= 0 {
		return state.Actors[i], true
	}
	return LedgerActor{}, false
}
func (state PrintState) ledgerActorIDs() []string {
	ids := make([]string, 0, len(state.Actors))
	for _, a := range state.Actors {
		ids = append(ids, a.ID)
	}
	return ids
}
func (command PrintCommand) ledgerCommandID() string { return command.ID }

func (command PrintCommand) validate() error {
	if !ledgerID(command.ID, "cmd") || command.ExpectedWorldRevision < 0 || command.ExpectedWorldRevision >= MaxLedgerEvents || command.ExpectedOrderRevision < 0 || command.ExpectedBatchRevision < 0 {
		return ErrLedgerRule
	}
	allowed := PrintCommand{ID: command.ID, Action: command.Action, ExpectedWorldRevision: command.ExpectedWorldRevision}
	switch command.Action {
	case PrintRequest:
		if !ledgerID(command.OrderID, "order") || !ledgerID(command.ProductID, "product") || command.Units < 1 || command.Units > 1000 || command.Deadline < 1 {
			return ErrLedgerRule
		}
		allowed.OrderID, allowed.ProductID, allowed.Units, allowed.Deadline = command.OrderID, command.ProductID, command.Units, command.Deadline
	case PrintApprove, PrintDecline, PrintDeliver, PrintCancelOrder, PrintScheduleBatch:
		if !ledgerID(command.OrderID, "order") || command.ExpectedOrderRevision < 1 {
			return ErrLedgerRule
		}
		allowed.OrderID, allowed.ExpectedOrderRevision = command.OrderID, command.ExpectedOrderRevision
		if command.Action == PrintScheduleBatch {
			if !ledgerID(command.BatchID, "batch") || !ledgerID(command.LineID, "line") || command.Units < 1 || command.Units > 100 || command.Start < 1 {
				return ErrLedgerRule
			}
			allowed.BatchID, allowed.LineID, allowed.Units, allowed.Start = command.BatchID, command.LineID, command.Units, command.Start
		}
	case PrintStartBatch, PrintFinishBatch, PrintInspect, PrintCancelBatch:
		if !ledgerID(command.BatchID, "batch") || command.ExpectedBatchRevision < 1 {
			return ErrLedgerRule
		}
		allowed.BatchID, allowed.ExpectedBatchRevision = command.BatchID, command.ExpectedBatchRevision
		if command.Action == PrintInspect {
			if command.AcceptedUnits < 0 || command.AcceptedUnits > 100 {
				return ErrLedgerRule
			}
			allowed.AcceptedUnits = command.AcceptedUnits
		}
	case PrintAdvance:
		if command.AdvanceTo < 1 {
			return ErrLedgerRule
		}
		allowed.AdvanceTo = command.AdvanceTo
	case PrintRevoke:
		if !ledgerID(command.TargetActor, "actor") {
			return ErrLedgerRule
		}
		allowed.TargetActor = command.TargetActor
	default:
		return ErrLedgerRule
	}
	if command != allowed {
		return ErrLedgerRule
	}
	return nil
}

func reducePrint(state PrintState, actorID string, cmd PrintCommand) (PrintState, []string, error) {
	if err := cmd.validate(); err != nil {
		return PrintState{}, nil, err
	}
	i := state.actorIndex(actorID)
	if i < 0 || !state.Actors[i].Active {
		return PrintState{}, nil, ErrLedgerPermission
	}
	if state.Revision != cmd.ExpectedWorldRevision || state.Revision >= MaxLedgerEvents {
		return PrintState{}, nil, ErrLedgerConflict
	}
	actor := state.Actors[i]
	if actor.Role == PrintCustomer && cmd.Action != PrintRequest && cmd.Action != PrintCancelOrder {
		return PrintState{}, nil, ErrLedgerPermission
	}
	state.Materials, state.Lines, state.Actors, state.Orders, state.Batches = slices.Clone(state.Materials), slices.Clone(state.Lines), slices.Clone(state.Actors), slices.Clone(state.Orders), slices.Clone(state.Batches)
	state.Revision++
	changed := []string{}
	switch cmd.Action {
	case PrintRequest:
		if actor.Role != PrintCustomer {
			return PrintState{}, nil, ErrLedgerPermission
		}
		if err := state.requestPrint(actor.ID, cmd); err != nil {
			return PrintState{}, nil, err
		}
		changed = append(changed, cmd.OrderID)
	case PrintAdvance:
		if actor.Role != LedgerScheduler {
			return PrintState{}, nil, ErrLedgerPermission
		}
		if cmd.AdvanceTo <= state.Clock || cmd.AdvanceTo > maxLedgerClock {
			return PrintState{}, nil, ErrLedgerRule
		}
		state.Clock = cmd.AdvanceTo
		changed = append(changed, state.expirePrint()...)
	case PrintRevoke:
		if actor.Role != LedgerAdmin || actor.ID == cmd.TargetActor {
			return PrintState{}, nil, ErrLedgerPermission
		}
		i := state.actorIndex(cmd.TargetActor)
		if i < 0 || !state.Actors[i].Active {
			return PrintState{}, nil, ErrLedgerRule
		}
		state.Actors[i].Active = false
		changed = append(changed, cmd.TargetActor)
		if state.Actors[i].Role == PrintOperator {
			for i := range state.Batches {
				batch := &state.Batches[i]
				line := state.Lines[state.lineIndex(batch.LineID)]
				if line.OperatorID != cmd.TargetActor || !bookedPrintBatch(batch.Status) {
					continue
				}
				status := PrintBatchCancelled
				if batch.Status == PrintBatchRunning {
					status = PrintBatchInterrupted
				}
				changed = append(changed, state.closePrintBatch(batch, status)...)
			}
		}
	case PrintApprove, PrintDecline, PrintDeliver, PrintCancelOrder, PrintScheduleBatch:
		i, found := state.orderIndex(cmd.OrderID)
		if actor.Role == PrintCustomer && (!found || state.Orders[i].CustomerID != actor.ID) {
			return PrintState{}, nil, ErrLedgerPermission
		}
		if !found || state.Orders[i].Revision != cmd.ExpectedOrderRevision {
			return PrintState{}, nil, ErrLedgerConflict
		}
		if terminalPrintOrder(state.Orders[i].Status) {
			return PrintState{}, nil, ErrLedgerRule
		}
		objects, err := state.transitionPrintOrder(&state.Orders[i], actor, cmd)
		if err != nil {
			return PrintState{}, nil, err
		}
		changed = append(changed, objects...)
	default:
		i, found := state.batchIndex(cmd.BatchID)
		if !found || state.Batches[i].Revision != cmd.ExpectedBatchRevision {
			return PrintState{}, nil, ErrLedgerConflict
		}
		if terminalPrintBatch(state.Batches[i].Status) {
			return PrintState{}, nil, ErrLedgerRule
		}
		objects, err := state.transitionPrintBatch(&state.Batches[i], actor, cmd)
		if err != nil {
			return PrintState{}, nil, err
		}
		changed = append(changed, objects...)
	}
	slices.Sort(changed)
	return state, slices.Compact(changed), nil
}

func (state *PrintState) requestPrint(customer string, cmd PrintCommand) error {
	i, found := state.orderIndex(cmd.OrderID)
	if found {
		return ErrLedgerConflict
	}
	if state.productIndex(cmd.ProductID) < 0 || len(state.Orders) >= maxPrintOrders || cmd.Deadline <= state.Clock || cmd.Deadline > state.Clock+maxLedgerDue || cmd.Deadline > maxLedgerClock {
		return ErrLedgerRule
	}
	o := PrintOrder{ID: cmd.OrderID, CustomerID: customer, ProductID: cmd.ProductID, Units: cmd.Units, Deadline: cmd.Deadline, RequestedAt: state.Clock, RequestedRevision: state.Revision, Revision: 1, Status: PrintOrderRequested}
	state.Orders = slices.Insert(state.Orders, i, o)
	return nil
}

func (state *PrintState) closePrintOrder(order *PrintOrder, status PrintOrderStatus) {
	order.Status, order.ClosedAt, order.ClosedRevision = status, state.Clock, state.Revision
	order.Revision++
}

func (state *PrintState) transitionPrintOrder(order *PrintOrder, actor LedgerActor, cmd PrintCommand) ([]string, error) {
	switch cmd.Action {
	case PrintApprove, PrintDecline:
		if actor.Role != PrintPlanner {
			return nil, ErrLedgerPermission
		}
		if order.Status != PrintOrderRequested {
			return nil, ErrLedgerRule
		}
		if cmd.Action == PrintApprove {
			order.Status, order.ApprovedAt, order.ApprovedRevision = PrintOrderApproved, state.Clock, state.Revision
			order.Revision++
		} else {
			state.closePrintOrder(order, PrintOrderRejected)
		}
	case PrintScheduleBatch:
		if actor.Role != PrintPlanner {
			return nil, ErrLedgerPermission
		}
		if order.Status != PrintOrderApproved {
			return nil, ErrLedgerRule
		}
		return state.schedulePrintBatch(order, cmd)
	case PrintDeliver:
		if actor.Role != PrintDispatch {
			return nil, ErrLedgerPermission
		}
		if order.Status != PrintOrderReady || order.AcceptedUnits != order.Units {
			return nil, ErrLedgerRule
		}
		order.DeliveredUnits = order.AcceptedUnits
		state.closePrintOrder(order, PrintOrderDelivered)
	case PrintCancelOrder:
		if actor.Role == PrintCustomer {
			if actor.ID != order.CustomerID || order.Status != PrintOrderRequested {
				return nil, ErrLedgerPermission
			}
		} else if actor.Role != PrintPlanner {
			return nil, ErrLedgerPermission
		}
		for _, b := range state.Batches {
			if b.OrderID == order.ID && (b.Status == PrintBatchRunning || b.Status == PrintBatchAwaitingQuality) {
				return nil, ErrLedgerRule
			}
		}
		changed := []string{order.ID}
		for i := range state.Batches {
			batch := &state.Batches[i]
			if batch.OrderID == order.ID && batch.Status == PrintBatchScheduled {
				changed = append(changed, state.closePrintBatch(batch, PrintBatchCancelled)...)
			}
		}
		state.closePrintOrder(order, PrintOrderCancelled)
		return changed, nil
	default:
		return nil, ErrLedgerRule
	}
	return []string{order.ID}, nil
}

func (state *PrintState) schedulePrintBatch(order *PrintOrder, cmd PrintCommand) ([]string, error) {
	i, found := state.batchIndex(cmd.BatchID)
	if found {
		return nil, ErrLedgerConflict
	}
	lineIndex := state.lineIndex(cmd.LineID)
	product := state.Products[state.productIndex(order.ProductID)]
	if lineIndex < 0 || len(state.Batches) >= maxPrintBatches || cmd.Start < state.Clock || cmd.Start > maxLedgerClock {
		return nil, ErrLedgerRule
	}
	line := &state.Lines[lineIndex]
	duration := cmd.Units * product.MinutesPerUnit
	end := cmd.Start + duration*60
	if line.Class != product.LineClass || !state.Actors[state.actorIndex(line.OperatorID)].Active || duration > 480 || end >= order.Deadline || end > maxLedgerClock {
		return nil, ErrLedgerRule
	}
	var pending int64
	for _, batch := range state.Batches {
		if batch.OrderID == order.ID && !terminalPrintBatch(batch.Status) {
			pending += batch.Units
		}
		if bookedPrintBatch(batch.Status) {
			other := state.Lines[state.lineIndex(batch.LineID)]
			if (line.ID == other.ID || line.OperatorID == other.OperatorID) && cmd.Start < batch.End && batch.Start < end {
				return nil, ErrLedgerConflict
			}
		}
	}
	material := &state.Materials[state.materialIndex(product.MaterialID)]
	sheets := cmd.Units * product.SheetsPerUnit
	if cmd.Units > order.Units-order.AcceptedUnits-pending || sheets > material.OnHandSheets-material.ReservedSheets {
		return nil, ErrLedgerRule
	}
	material.ReservedSheets += sheets
	line.BookedBatches++
	batch := PrintBatch{ID: cmd.BatchID, OrderID: order.ID, LineID: line.ID, Units: cmd.Units, Sheets: sheets, ScheduledAt: state.Clock, ScheduledRevision: state.Revision, Start: cmd.Start, End: end, Revision: 1, Status: PrintBatchScheduled}
	state.Batches = slices.Insert(state.Batches, i, batch)
	return []string{batch.ID, material.ID, line.ID}, nil
}

func (state *PrintState) batchObjects(batch *PrintBatch) (*PrintOrder, *PrintMaterial, *PrintLine, PrintProductSpec) {
	i, _ := state.orderIndex(batch.OrderID)
	order := &state.Orders[i]
	product := state.Products[state.productIndex(order.ProductID)]
	return order, &state.Materials[state.materialIndex(product.MaterialID)], &state.Lines[state.lineIndex(batch.LineID)], product
}

func (state *PrintState) closePrintBatch(batch *PrintBatch, status PrintBatchStatus) []string {
	_, material, line, _ := state.batchObjects(batch)
	objects := []string{batch.ID, material.ID}
	if batch.Status == PrintBatchScheduled {
		material.ReservedSheets -= batch.Sheets
		line.BookedBatches--
		objects = append(objects, line.ID)
	} else {
		batch.DiscardedUnits = batch.Units
		material.WasteSheets += batch.Sheets
		if batch.Status == PrintBatchRunning {
			line.BookedBatches--
			line.ActiveBatchID = ""
			objects = append(objects, line.ID)
		}
	}
	batch.Status, batch.ClosedAt, batch.ClosedRevision = status, state.Clock, state.Revision
	batch.Revision++
	return objects
}

func (state *PrintState) expirePrint() []string {
	changed := []string{}
	for i := range state.Batches {
		batch := &state.Batches[i]
		if terminalPrintBatch(batch.Status) {
			continue
		}
		order, _, _, _ := state.batchObjects(batch)
		switch {
		case batch.Status == PrintBatchScheduled && (state.Clock > batch.Start || state.Clock >= order.Deadline):
			changed = append(changed, state.closePrintBatch(batch, PrintBatchExpired)...)
		case batch.Status == PrintBatchRunning && (state.Clock > batch.End || state.Clock >= order.Deadline):
			changed = append(changed, state.closePrintBatch(batch, PrintBatchInterrupted)...)
		case batch.Status == PrintBatchAwaitingQuality && state.Clock >= order.Deadline:
			changed = append(changed, state.closePrintBatch(batch, PrintBatchExpired)...)
		}
	}
	for i := range state.Orders {
		order := &state.Orders[i]
		if !terminalPrintOrder(order.Status) && state.Clock >= order.Deadline {
			state.closePrintOrder(order, PrintOrderExpired)
			changed = append(changed, order.ID)
		}
	}
	return changed
}

func (state *PrintState) transitionPrintBatch(batch *PrintBatch, actor LedgerActor, cmd PrintCommand) ([]string, error) {
	order, material, line, product := state.batchObjects(batch)
	if terminalPrintOrder(order.Status) {
		return nil, ErrLedgerRule
	}
	objects := []string{batch.ID}
	switch cmd.Action {
	case PrintStartBatch:
		if actor.Role != PrintOperator || actor.ID != line.OperatorID {
			return nil, ErrLedgerPermission
		}
		if batch.Status != PrintBatchScheduled || state.Clock != batch.Start || line.ActiveBatchID != "" {
			return nil, ErrLedgerRule
		}
		for _, other := range state.Lines {
			if other.OperatorID == actor.ID && other.ActiveBatchID != "" {
				return nil, ErrLedgerConflict
			}
		}
		material.ReservedSheets -= batch.Sheets
		material.OnHandSheets -= batch.Sheets
		material.ConsumedSheets += batch.Sheets
		line.ActiveBatchID = batch.ID
		batch.Status, batch.StartedAt, batch.StartedRevision = PrintBatchRunning, state.Clock, state.Revision
		objects = append(objects, material.ID, line.ID)
	case PrintFinishBatch:
		if actor.Role != PrintOperator || actor.ID != line.OperatorID {
			return nil, ErrLedgerPermission
		}
		if batch.Status != PrintBatchRunning || state.Clock != batch.End || line.ActiveBatchID != batch.ID {
			return nil, ErrLedgerRule
		}
		line.ActiveBatchID = ""
		line.BookedBatches--
		batch.Status, batch.FinishedAt, batch.FinishedRevision = PrintBatchAwaitingQuality, state.Clock, state.Revision
		objects = append(objects, line.ID)
	case PrintInspect:
		if actor.Role != PrintQuality {
			return nil, ErrLedgerPermission
		}
		if batch.Status != PrintBatchAwaitingQuality || cmd.AcceptedUnits > batch.Units || order.AcceptedUnits+cmd.AcceptedUnits > order.Units {
			return nil, ErrLedgerRule
		}
		batch.AcceptedUnits, batch.RejectedUnits = cmd.AcceptedUnits, batch.Units-cmd.AcceptedUnits
		batch.InspectorID, batch.Status, batch.ClosedAt, batch.ClosedRevision = actor.ID, PrintBatchInspected, state.Clock, state.Revision
		if batch.RejectedUnits > 0 {
			material.WasteSheets += batch.RejectedUnits * product.SheetsPerUnit
			objects = append(objects, material.ID)
		}
		if batch.AcceptedUnits > 0 {
			order.AcceptedUnits += batch.AcceptedUnits
			if order.AcceptedUnits == order.Units {
				order.Status = PrintOrderReady
			}
			order.Revision++
			objects = append(objects, order.ID)
		}
	case PrintCancelBatch:
		if actor.Role != PrintPlanner {
			return nil, ErrLedgerPermission
		}
		if batch.Status != PrintBatchScheduled {
			return nil, ErrLedgerRule
		}
		return state.closePrintBatch(batch, PrintBatchCancelled), nil
	default:
		return nil, ErrLedgerRule
	}
	batch.Revision++
	return objects, nil
}
