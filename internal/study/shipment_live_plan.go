package study

import (
	"net/http"
	"slices"
	"time"

	"github.com/Coff0xc/sahara/internal/world"
)

type ShipmentStep struct {
	Role    world.LedgerRole      `json:"role"`
	Command world.ShipmentCommand `json:"command"`
}

// ShipmentExample provides synthetic inputs only. The caller creates fresh
// private actor credentials and chooses a distinct world identity.
func ShipmentExample(worldID string) (world.ShipmentSpec, []ShipmentStep) {
	spec := world.ShipmentSpec{
		Version: world.ShipmentVersion, WorldID: worldID, Clock: 1800000000,
		Stock: []world.ShipmentStockSpec{
			{Site: "east", ItemID: "item-paper", OnHand: 8, UnitCents: 125},
			{Site: "west", ItemID: "item-paper", OnHand: 0, UnitCents: 125},
		},
	}
	for _, role := range []world.LedgerRole{world.LedgerAdmin, world.LedgerAuditor, world.LedgerBuyer, world.LedgerFinance, world.ShipmentReceiver, world.LedgerScheduler, world.LedgerWarehouse} {
		spec.Actors = append(spec.Actors, world.LedgerActorSpec{ID: "actor-" + string(role), Role: role})
	}
	return spec, []ShipmentStep{
		{world.LedgerBuyer, world.ShipmentCommand{ID: "cmd-request", Action: "request", OrderID: "order-paper", ItemID: "item-paper", FromSite: "east", ToSite: "west", Units: 6, Deadline: spec.Clock + 3600}},
		{world.LedgerWarehouse, world.ShipmentCommand{ID: "cmd-reserve", Action: "reserve", ExpectedWorldRevision: 1, OrderID: "order-paper", ExpectedOrderRevision: 1}},
		{world.LedgerWarehouse, world.ShipmentCommand{ID: "cmd-dispatch", Action: "dispatch", ExpectedWorldRevision: 2, OrderID: "order-paper", ExpectedOrderRevision: 2, ShipmentID: "shipment-paper"}},
		{world.ShipmentReceiver, world.ShipmentCommand{ID: "cmd-receive", Action: "receive", ExpectedWorldRevision: 3, OrderID: "order-paper", ExpectedOrderRevision: 3, ShipmentID: "shipment-paper", Units: 6}},
		{world.LedgerFinance, world.ShipmentCommand{ID: "cmd-settle", Action: "settle", ExpectedWorldRevision: 4, OrderID: "order-paper", ExpectedOrderRevision: 4}},
	}
}

const (
	shipmentRequestBudget = 64
	shipmentTimeBudget    = 2 * time.Minute
)

type shipmentLiveStep struct {
	ShipmentStep
	Status       int
	Expected     world.ShipmentState
	Changed      []string
	RestoreAfter bool
}

type shipmentLivePlan struct {
	Genesis world.ShipmentSpec
	Initial world.ShipmentState
	Goals   []string
	Steps   []shipmentLiveStep
}

// The expected balances are fixed independently of the production reducer.
func buildShipmentLivePlan() shipmentLivePlan {
	spec, inputs := ShipmentExample("world-shipment-live")
	state := world.ShipmentState{Version: spec.Version, WorldID: spec.WorldID, Clock: spec.Clock, Orders: []world.ShipmentOrder{}}
	for _, actor := range spec.Actors {
		state.Actors = append(state.Actors, world.LedgerActor{LedgerActorSpec: actor, Active: true})
	}
	for _, row := range spec.Stock {
		state.Stock = append(state.Stock, world.ShipmentStock{ShipmentStockSpec: row})
	}
	plan := shipmentLivePlan{Genesis: spec, Initial: state, Goals: []string{
		"reserve-available-stock-and-refuse-shortage",
		"dispatch-and-restore-in-transit",
		"receive-and-settle-actual-units",
		"replay-reservation-after-settlement",
	}}
	order := world.ShipmentOrder{OrderID: "order-paper", BuyerID: "actor-buyer", ItemID: "item-paper", FromSite: "east", ToSite: "west", Units: 6, Deadline: spec.Clock + 3600}
	for i, input := range inputs {
		state.Stock = slices.Clone(state.Stock)
		state.Revision = int64(i + 1)
		order.Revision = state.Revision
		switch input.Command.Action {
		case "request":
			order.Status = "requested"
		case "reserve":
			order.Status = "reserved"
			state.Stock[0].Reserved = 6
		case "dispatch":
			order.Status, order.ShipmentID = "dispatched", "shipment-paper"
			state.Stock[0].OnHand, state.Stock[0].Reserved, state.Stock[0].InTransit = 2, 0, 6
		case "receive":
			order.Status, order.ReceivedUnits = "received", 6
			state.Stock[0].InTransit, state.Stock[1].OnHand = 0, 6
		case "settle":
			order.Status, order.InvoiceCents = "settled", 750
		}
		state.Orders = []world.ShipmentOrder{order}
		changed := []string{order.OrderID}
		if order.ShipmentID != "" {
			changed = append(changed, order.ShipmentID)
		}
		plan.Steps = append(plan.Steps, shipmentLiveStep{ShipmentStep: input, Status: http.StatusOK, Expected: state, Changed: changed, RestoreAfter: input.Command.Action == "dispatch"})
	}
	extra := inputs[0]
	extra.Command.ID, extra.Command.OrderID, extra.Command.ExpectedWorldRevision = "cmd-shortage", "order-shortage", 5
	state.Revision = 6
	state.Orders = []world.ShipmentOrder{order, {OrderID: "order-shortage", BuyerID: "actor-buyer", ItemID: "item-paper", FromSite: "east", ToSite: "west", Units: 6, Deadline: spec.Clock + 3600, Status: "requested", Revision: 1}}
	reserve := inputs[1]
	reserve.Command.ID, reserve.Command.OrderID, reserve.Command.ExpectedWorldRevision = "cmd-short-reserve", "order-shortage", 6
	cancel := ShipmentStep{world.LedgerBuyer, world.ShipmentCommand{ID: "cmd-cancel", Action: "cancel", ExpectedWorldRevision: 6, OrderID: "order-shortage", ExpectedOrderRevision: 1}}
	plan.Steps = append(plan.Steps, shipmentLiveStep{ShipmentStep: extra, Status: http.StatusOK, Expected: state, Changed: []string{"order-shortage"}},
		shipmentLiveStep{ShipmentStep: reserve, Status: http.StatusUnprocessableEntity, Expected: state})
	state.Revision = 7
	state.Orders = slices.Clone(state.Orders)
	state.Orders[1].Status, state.Orders[1].Revision = "cancelled", 2
	plan.Steps = append(plan.Steps, shipmentLiveStep{ShipmentStep: cancel, Status: http.StatusOK, Expected: state, Changed: []string{"order-shortage"}})
	return plan
}

func shipmentLivePlanDigest(plan shipmentLivePlan) string {
	return businessDigest(struct {
		Plan         shipmentLivePlan
		Checks       []string
		HTTPBudget   int
		TimeBudgetMS int64
	}{plan, []string{"preview-no-write", "buyer-view", "live-backup-restore", "exact-retry-and-conflict", "auditor-replay", "http-and-cli-history"}, shipmentRequestBudget, shipmentTimeBudget.Milliseconds()})
}
