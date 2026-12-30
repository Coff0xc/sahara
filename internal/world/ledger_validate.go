package world

import (
	"fmt"
	"slices"
)

// validateLedgerState verifies the materialized state independently of the
// reducer's write arithmetic. Reservations and spending are derived from
// the complete order set and the genesis inventory, not trusted counters.
func validateLedgerState(spec LedgerSpec, state LedgerState) error {
	normal, genesis, err := initializeLedger(spec)
	if err != nil || ledgerDigest(normal) != ledgerDigest(spec) || state.Version != spec.Version || state.WorldID != spec.WorldID ||
		state.Site != spec.Site || state.Clock < spec.Clock || state.Clock > maxLedgerClock || state.Revision < 0 || state.Revision > MaxLedgerEvents ||
		len(state.Items) != len(genesis.Items) || len(state.Actors) != len(genesis.Actors) || len(state.Orders) > MaxLedgerOrders ||
		state.Orders == nil || state.Budget.LimitCents != spec.BudgetCents {
		return fmt.Errorf("%w: state does not match genesis", ErrLedgerIntegrity)
	}
	for i, actor := range state.Actors {
		if actor.LedgerActorSpec != genesis.Actors[i].LedgerActorSpec {
			return fmt.Errorf("%w: actor identity changed", ErrLedgerIntegrity)
		}
	}
	reservedUnits, fulfilledUnits := make([]int64, len(state.Items)), make([]int64, len(state.Items))
	var reservedCents, spentCents int64
	for i, order := range state.Orders {
		if !ledgerID(order.ID, "order") || i > 0 && state.Orders[i-1].ID >= order.ID || order.Units < 1 || order.Units > 1_000_000 ||
			order.Revision < 1 || order.Revision > state.Revision || order.Deadline <= spec.Clock || order.Deadline > maxLedgerClock ||
			!slices.Contains([]LedgerOrderState{OrderDraft, OrderSubmitted, OrderApproved, OrderAllocated, OrderReceived, OrderRejected, OrderCancelled, OrderExpired}, order.Status) ||
			order.Deadline <= state.Clock && !terminalOrder(order.Status) || order.Deadline > state.Clock && order.Status == OrderExpired {
			return fmt.Errorf("%w: invalid order state", ErrLedgerIntegrity)
		}
		actor, item := state.actorIndex(order.BuyerID), state.itemIndex(order.ItemID)
		if actor < 0 || item < 0 || state.Actors[actor].Role != LedgerBuyer || order.PriceCents != genesis.Items[item].UnitCents*order.Units {
			return fmt.Errorf("%w: order has incorrect actor, item or price", ErrLedgerIntegrity)
		}
		switch order.Status {
		case OrderApproved:
			reservedCents += order.PriceCents
		case OrderAllocated:
			reservedCents += order.PriceCents
			reservedUnits[item] += order.Units
		case OrderReceived:
			spentCents += order.PriceCents
			fulfilledUnits[item] += order.Units
		}
	}
	if state.Budget.ReservedCents != reservedCents || state.Budget.SpentCents != spentCents || reservedCents+spentCents > state.Budget.LimitCents {
		return fmt.Errorf("%w: budget does not reconcile", ErrLedgerIntegrity)
	}
	for i, stock := range state.Items {
		if stock.ID != genesis.Items[i].ID || stock.UnitCents != genesis.Items[i].UnitCents || stock.OnHandUnits != genesis.Items[i].OnHandUnits-fulfilledUnits[i] ||
			stock.ReservedUnits != reservedUnits[i] || stock.ReservedUnits > stock.OnHandUnits {
			return fmt.Errorf("%w: stock does not reconcile", ErrLedgerIntegrity)
		}
	}
	return nil
}
