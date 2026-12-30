package world

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The ledger is a synthetic purchase domain. It controls no real assets,
// money, payments or shipments. Prices use whole minor currency units.
const (
	LedgerVersion   = 1
	MaxLedgerOrders = 1024
	MaxLedgerEvents = 10000
	maxLedgerClock  = 4102444800 // 2100-01-01 UTC
	maxLedgerDue    = 90 * 24 * 60 * 60
)

var (
	ErrLedgerPermission = errors.New("ledger permission denied")
	ErrLedgerConflict   = errors.New("ledger version or idempotency conflict")
	ErrLedgerRule       = errors.New("ledger business rule rejected")
	ErrLedgerIntegrity  = errors.New("ledger integrity check failed")
)

type LedgerRole string

const (
	LedgerBuyer     LedgerRole = "buyer"
	LedgerFinance   LedgerRole = "finance"
	LedgerWarehouse LedgerRole = "warehouse"
	LedgerScheduler LedgerRole = "scheduler"
	LedgerAdmin     LedgerRole = "administrator"
	LedgerAuditor   LedgerRole = "auditor"
)

type LedgerAction string

const (
	LedgerDraft    LedgerAction = "draft"
	LedgerSubmit   LedgerAction = "submit"
	LedgerApprove  LedgerAction = "approve"
	LedgerReject   LedgerAction = "reject"
	LedgerAllocate LedgerAction = "allocate"
	LedgerReceive  LedgerAction = "receive"
	LedgerCancel   LedgerAction = "cancel"
	LedgerAdvance  LedgerAction = "advance-clock"
	LedgerRevoke   LedgerAction = "revoke-actor"
)

type LedgerOrderState string

const (
	OrderDraft     LedgerOrderState = "draft"
	OrderSubmitted LedgerOrderState = "submitted"
	OrderApproved  LedgerOrderState = "approved"
	OrderAllocated LedgerOrderState = "allocated"
	OrderReceived  LedgerOrderState = "received"
	OrderRejected  LedgerOrderState = "rejected"
	OrderCancelled LedgerOrderState = "cancelled"
	OrderExpired   LedgerOrderState = "expired"
)

type LedgerItemSpec struct {
	ID          string `json:"id"`
	OnHandUnits int64  `json:"on_hand_units"`
	UnitCents   int64  `json:"unit_cents"`
}

type LedgerActorSpec struct {
	ID   string     `json:"id"`
	Role LedgerRole `json:"role"`
}

type LedgerSpec struct {
	Version     int               `json:"version"`
	WorldID     string            `json:"world_id"`
	Site        string            `json:"site"`
	Clock       int64             `json:"clock_unix_seconds"`
	BudgetCents int64             `json:"budget_cents"`
	Items       []LedgerItemSpec  `json:"items"`
	Actors      []LedgerActorSpec `json:"actors"`
}

type LedgerStock struct {
	LedgerItemSpec
	ReservedUnits int64 `json:"reserved_units"`
}

type LedgerActor struct {
	LedgerActorSpec
	Active bool `json:"active"`
}

type LedgerBudget struct {
	LimitCents    int64 `json:"limit_cents"`
	ReservedCents int64 `json:"reserved_cents"`
	SpentCents    int64 `json:"spent_cents"`
}

type LedgerOrder struct {
	ID         string           `json:"id"`
	BuyerID    string           `json:"buyer_id"`
	ItemID     string           `json:"item_id"`
	Units      int64            `json:"units"`
	PriceCents int64            `json:"price_cents"`
	Deadline   int64            `json:"deadline_unix_seconds"`
	Revision   int64            `json:"revision"`
	Status     LedgerOrderState `json:"status"`
}

type LedgerState struct {
	Version  int           `json:"version"`
	WorldID  string        `json:"world_id"`
	Site     string        `json:"site"`
	Clock    int64         `json:"clock_unix_seconds"`
	Revision int64         `json:"revision"`
	Budget   LedgerBudget  `json:"budget"`
	Items    []LedgerStock `json:"items"`
	Orders   []LedgerOrder `json:"orders"`
	Actors   []LedgerActor `json:"actors"`
}

// A credential identifies a real local synthetic actor. The token is never
// included in a domain command, event, snapshot or verification result.
type LedgerCredential struct {
	Actor string `json:"actor"`
	Token string `json:"token"`
}

// A command carries optimistic revisions of the authoritative world and
// selected order. A command ID may be retried with the exact original content.
type LedgerCommand struct {
	ID                    string       `json:"id"`
	Action                LedgerAction `json:"action"`
	ExpectedWorldRevision int64        `json:"expected_world_revision"`
	OrderID               string       `json:"order_id,omitempty"`
	ExpectedOrderRevision int64        `json:"expected_order_revision,omitempty"`
	ItemID                string       `json:"item_id,omitempty"`
	Units                 int64        `json:"units,omitempty"`
	Deadline              int64        `json:"deadline_unix_seconds,omitempty"`
	AdvanceTo             int64        `json:"advance_to_unix_seconds,omitempty"`
	TargetActor           string       `json:"target_actor,omitempty"`
}

type LedgerEvent struct {
	WorldID        string        `json:"world_id"`
	Sequence       int64         `json:"sequence"`
	Actor          string        `json:"actor"`
	Role           LedgerRole    `json:"role"`
	Command        LedgerCommand `json:"command"`
	EffectiveAt    int64         `json:"effective_at_unix_seconds"`
	ObservedAt     int64         `json:"observed_at_unix_nanoseconds"`
	ChangedOrders  []string      `json:"changed_orders"`
	BeforeSHA256   string        `json:"before_sha256"`
	AfterSHA256    string        `json:"after_sha256"`
	PreviousSHA256 string        `json:"previous_sha256"`
	SHA256         string        `json:"sha256"`
}

// LedgerPreview is a read-only result of the authoritative domain reducer.
// It does not reserve resources, record an event, or guarantee later approval.
type LedgerPreview struct {
	WorldID       string        `json:"world_id"`
	Actor         string        `json:"actor"`
	Role          LedgerRole    `json:"role"`
	Command       LedgerCommand `json:"command"`
	BeforeSHA256  string        `json:"before_sha256"`
	AfterSHA256   string        `json:"after_sha256"`
	ChangedOrders []string      `json:"changed_orders"`
	NextState     LedgerState   `json:"next_state"`
}

func ledgerDigest(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err) // All domain values contain only serializable typed data.
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}

func (event LedgerEvent) digest() string {
	event.SHA256 = ""
	return ledgerDigest(event)
}

// Keep the original purchase event JSON (including changed_orders) stable
// while delegating persistence and replay to the shared domain ledger.
func purchaseEvent(r domainReceipt[LedgerCommand]) LedgerEvent {
	return LedgerEvent{WorldID: r.WorldID, Sequence: r.Sequence, Actor: r.Actor, Role: r.Role,
		Command: r.Command, EffectiveAt: r.EffectiveAt, ObservedAt: r.ObservedAt, ChangedOrders: r.Changed,
		BeforeSHA256: r.BeforeSHA256, AfterSHA256: r.AfterSHA256, PreviousSHA256: r.PreviousSHA256, SHA256: r.SHA256}
}

func (event LedgerEvent) ledgerReceipt() domainReceipt[LedgerCommand] {
	return domainReceipt[LedgerCommand]{WorldID: event.WorldID, Sequence: event.Sequence, Actor: event.Actor, Role: event.Role,
		Command: event.Command, EffectiveAt: event.EffectiveAt, ObservedAt: event.ObservedAt, Changed: event.ChangedOrders,
		BeforeSHA256: event.BeforeSHA256, AfterSHA256: event.AfterSHA256, PreviousSHA256: event.PreviousSHA256, SHA256: event.SHA256}
}

func (command LedgerCommand) ledgerCommandID() string { return command.ID }

func (state LedgerState) ledgerPosition() (string, int64, int64) {
	return state.WorldID, state.Revision, state.Clock
}

func (state LedgerState) ledgerActor(id string) (LedgerActor, bool) {
	if i := state.actorIndex(id); i >= 0 {
		return state.Actors[i], true
	}
	return LedgerActor{}, false
}

func (state LedgerState) ledgerActorIDs() []string {
	ids := make([]string, 0, len(state.Actors))
	for _, actor := range state.Actors {
		ids = append(ids, actor.ID)
	}
	return ids
}

func ledgerID(id, prefix string) bool {
	return validIdentifier(id, 48) && strings.HasPrefix(id, prefix+"-")
}

func validLedgerRole(role LedgerRole) bool {
	return slices.Contains([]LedgerRole{LedgerBuyer, LedgerFinance, LedgerWarehouse, LedgerScheduler, LedgerAdmin, LedgerAuditor}, role)
}

func initializeLedger(spec LedgerSpec) (LedgerSpec, LedgerState, error) {
	if spec.Version != LedgerVersion || !ledgerID(spec.WorldID, "world") || !validIdentifier(spec.Site, 32) ||
		spec.Clock <= 0 || spec.Clock > maxLedgerClock || spec.BudgetCents <= 0 || spec.BudgetCents > 1_000_000_000_000 ||
		len(spec.Items) < 1 || len(spec.Items) > 128 || len(spec.Actors) < 1 || len(spec.Actors) > 128 {
		return LedgerSpec{}, LedgerState{}, fmt.Errorf("%w: invalid world, time or capacity", ErrLedgerRule)
	}
	spec.Items = slices.Clone(spec.Items)
	spec.Actors = slices.Clone(spec.Actors)
	slices.SortFunc(spec.Items, func(a, b LedgerItemSpec) int { return cmp.Compare(a.ID, b.ID) })
	slices.SortFunc(spec.Actors, func(a, b LedgerActorSpec) int { return cmp.Compare(a.ID, b.ID) })
	state := LedgerState{Version: spec.Version, WorldID: spec.WorldID, Site: spec.Site, Clock: spec.Clock,
		Budget: LedgerBudget{LimitCents: spec.BudgetCents}, Orders: []LedgerOrder{}}
	for i, item := range spec.Items {
		if !ledgerID(item.ID, "item") || item.OnHandUnits < 0 || item.OnHandUnits > 1_000_000 || item.UnitCents < 1 || item.UnitCents > 100_000_000 || i > 0 && item.ID == spec.Items[i-1].ID {
			return LedgerSpec{}, LedgerState{}, fmt.Errorf("%w: invalid or duplicate stock item", ErrLedgerRule)
		}
		state.Items = append(state.Items, LedgerStock{LedgerItemSpec: item})
	}
	roles := map[LedgerRole]bool{}
	for i, actor := range spec.Actors {
		if !ledgerID(actor.ID, "actor") || !validLedgerRole(actor.Role) || i > 0 && actor.ID == spec.Actors[i-1].ID {
			return LedgerSpec{}, LedgerState{}, fmt.Errorf("%w: invalid or duplicate actor", ErrLedgerRule)
		}
		roles[actor.Role] = true
		state.Actors = append(state.Actors, LedgerActor{LedgerActorSpec: actor, Active: true})
	}
	for _, role := range []LedgerRole{LedgerBuyer, LedgerFinance, LedgerWarehouse, LedgerScheduler, LedgerAdmin, LedgerAuditor} {
		if !roles[role] {
			return LedgerSpec{}, LedgerState{}, fmt.Errorf("%w: missing local role %s", ErrLedgerRule, role)
		}
	}
	return spec, state, nil
}

func (state LedgerState) actorIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Actors, id, func(actor LedgerActor, target string) int { return cmp.Compare(actor.ID, target) })
	if !found {
		return -1
	}
	return i
}

func (state LedgerState) itemIndex(id string) int {
	i, found := slices.BinarySearchFunc(state.Items, id, func(item LedgerStock, target string) int { return cmp.Compare(item.ID, target) })
	if !found {
		return -1
	}
	return i
}

func (state LedgerState) orderIndex(id string) (int, bool) {
	return slices.BinarySearchFunc(state.Orders, id, func(order LedgerOrder, target string) int { return cmp.Compare(order.ID, target) })
}

func (command LedgerCommand) validate() error {
	if !ledgerID(command.ID, "cmd") || command.ExpectedWorldRevision < 0 || command.ExpectedOrderRevision < 0 || command.ExpectedWorldRevision >= MaxLedgerEvents {
		return fmt.Errorf("%w: invalid command identity or revision", ErrLedgerRule)
	}
	switch command.Action {
	case LedgerDraft:
		if ledgerID(command.OrderID, "order") && ledgerID(command.ItemID, "item") && command.Units > 0 && command.Units <= 1_000_000 && command.Deadline > 0 && command.ExpectedOrderRevision == 0 && command.AdvanceTo == 0 && command.TargetActor == "" {
			return nil
		}
	case LedgerSubmit, LedgerApprove, LedgerReject, LedgerAllocate, LedgerReceive, LedgerCancel:
		if ledgerID(command.OrderID, "order") && command.ExpectedOrderRevision > 0 && command.ItemID == "" && command.Units == 0 && command.Deadline == 0 && command.AdvanceTo == 0 && command.TargetActor == "" {
			return nil
		}
	case LedgerAdvance, LedgerRevoke:
		if command.OrderID == "" && command.ItemID == "" && command.ExpectedOrderRevision == 0 && command.Units == 0 && command.Deadline == 0 {
			if command.Action == LedgerAdvance && command.AdvanceTo > 0 && command.TargetActor == "" ||
				command.Action == LedgerRevoke && command.AdvanceTo == 0 && ledgerID(command.TargetActor, "actor") {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: unexpected or missing command fields", ErrLedgerRule)
}

// reduceLedger applies a command only to a private state copy. A failed
// command leaves the caller's state untouched. The same reducer is used to
// rebuild an independently verified history, without trusting stored results.
func reduceLedger(state LedgerState, actorID string, command LedgerCommand) (LedgerState, []string, error) {
	if err := command.validate(); err != nil {
		return LedgerState{}, nil, err
	}
	actorIndex := state.actorIndex(actorID)
	if actorIndex < 0 || !state.Actors[actorIndex].Active {
		return LedgerState{}, nil, ErrLedgerPermission
	}
	if state.Revision != command.ExpectedWorldRevision || state.Revision >= MaxLedgerEvents {
		return LedgerState{}, nil, ErrLedgerConflict
	}
	actor := state.Actors[actorIndex]
	state.Items = slices.Clone(state.Items)
	state.Orders = slices.Clone(state.Orders)
	state.Actors = slices.Clone(state.Actors)
	changed := []string{}
	switch command.Action {
	case LedgerAdvance:
		if actor.Role != LedgerScheduler {
			return LedgerState{}, nil, ErrLedgerPermission
		}
		if command.AdvanceTo <= state.Clock || command.AdvanceTo > maxLedgerClock {
			return LedgerState{}, nil, fmt.Errorf("%w: clock must advance inside supported time", ErrLedgerRule)
		}
		state.Clock = command.AdvanceTo
		for i := range state.Orders {
			order := &state.Orders[i]
			if order.Deadline > state.Clock || terminalOrder(order.Status) {
				continue
			}
			state.releaseOrder(order)
			order.Status, order.Revision = OrderExpired, order.Revision+1
			changed = append(changed, order.ID)
		}
	case LedgerRevoke:
		if actor.Role != LedgerAdmin || actor.ID == command.TargetActor {
			return LedgerState{}, nil, ErrLedgerPermission
		}
		i := state.actorIndex(command.TargetActor)
		if i < 0 || !state.Actors[i].Active {
			return LedgerState{}, nil, fmt.Errorf("%w: actor unavailable", ErrLedgerRule)
		}
		state.Actors[i].Active = false
	case LedgerDraft:
		if actor.Role != LedgerBuyer {
			return LedgerState{}, nil, ErrLedgerPermission
		}
		i, exists := state.orderIndex(command.OrderID)
		if exists {
			return LedgerState{}, nil, ErrLedgerConflict
		}
		item := state.itemIndex(command.ItemID)
		if item < 0 || len(state.Orders) >= MaxLedgerOrders || command.Deadline <= state.Clock || command.Deadline > state.Clock+maxLedgerDue || command.Deadline > maxLedgerClock {
			return LedgerState{}, nil, fmt.Errorf("%w: item, deadline or order capacity", ErrLedgerRule)
		}
		order := LedgerOrder{ID: command.OrderID, BuyerID: actor.ID, ItemID: command.ItemID, Units: command.Units,
			PriceCents: state.Items[item].UnitCents * command.Units, Deadline: command.Deadline, Revision: 1, Status: OrderDraft}
		state.Orders = slices.Insert(state.Orders, i, order)
		changed = append(changed, order.ID)
	default:
		i, exists := state.orderIndex(command.OrderID)
		if !exists || state.Orders[i].Revision != command.ExpectedOrderRevision {
			return LedgerState{}, nil, ErrLedgerConflict
		}
		order := &state.Orders[i]
		if err := state.transitionOrder(order, actor, command.Action); err != nil {
			return LedgerState{}, nil, err
		}
		order.Revision++
		changed = append(changed, order.ID)
	}
	state.Revision++
	return state, changed, nil
}

func terminalOrder(status LedgerOrderState) bool {
	return slices.Contains([]LedgerOrderState{OrderReceived, OrderRejected, OrderCancelled, OrderExpired}, status)
}

func (state *LedgerState) releaseOrder(order *LedgerOrder) {
	if order.Status == OrderApproved || order.Status == OrderAllocated {
		state.Budget.ReservedCents -= order.PriceCents
	}
	if order.Status == OrderAllocated {
		state.Items[state.itemIndex(order.ItemID)].ReservedUnits -= order.Units
	}
}

func (state *LedgerState) transitionOrder(order *LedgerOrder, actor LedgerActor, action LedgerAction) error {
	var allowed bool
	owner := actor.Role == LedgerBuyer && actor.ID == order.BuyerID
	switch action {
	case LedgerSubmit:
		allowed = owner
	case LedgerApprove, LedgerReject:
		allowed = actor.Role == LedgerFinance
	case LedgerAllocate, LedgerReceive:
		allowed = actor.Role == LedgerWarehouse
	case LedgerCancel:
		allowed = owner || actor.Role == LedgerFinance || actor.Role == LedgerWarehouse
	}
	if !allowed {
		return ErrLedgerPermission
	}
	if terminalOrder(order.Status) || order.Deadline <= state.Clock {
		return fmt.Errorf("%w: order is terminal or expired", ErrLedgerRule)
	}
	stock := &state.Items[state.itemIndex(order.ItemID)]
	switch action {
	case LedgerSubmit:
		if order.Status == OrderDraft {
			order.Status = OrderSubmitted
			return nil
		}
	case LedgerApprove:
		if order.Status == OrderSubmitted && order.PriceCents <= state.Budget.LimitCents-state.Budget.SpentCents-state.Budget.ReservedCents {
			state.Budget.ReservedCents += order.PriceCents
			order.Status = OrderApproved
			return nil
		}
	case LedgerReject:
		if order.Status == OrderSubmitted {
			order.Status = OrderRejected
			return nil
		}
	case LedgerAllocate:
		if order.Status == OrderApproved && order.Units <= stock.OnHandUnits-stock.ReservedUnits {
			stock.ReservedUnits += order.Units
			order.Status = OrderAllocated
			return nil
		}
	case LedgerReceive:
		if order.Status == OrderAllocated {
			stock.ReservedUnits -= order.Units
			stock.OnHandUnits -= order.Units
			state.Budget.ReservedCents -= order.PriceCents
			state.Budget.SpentCents += order.PriceCents
			order.Status = OrderReceived
			return nil
		}
	case LedgerCancel:
		switch order.Status {
		case OrderDraft, OrderSubmitted:
			allowed = owner
		case OrderApproved:
			allowed = actor.Role == LedgerFinance
		case OrderAllocated:
			allowed = actor.Role == LedgerWarehouse
		}
		if !allowed {
			return ErrLedgerPermission
		}
		state.releaseOrder(order)
		order.Status = OrderCancelled
		return nil
	}
	return fmt.Errorf("%w: transition or resource precondition", ErrLedgerRule)
}
