package world

import (
	"cmp"
	"slices"
)

// Shipment is a local synthetic inter-site stock ledger. Sites, transfers and
// invoices are records only. No carrier, payment or device adapter is involved.
const (
	ShipmentVersion               = 1
	ShipmentResourceID            = "local-warehouse-shipment-v1"
	ShipmentReceiver   LedgerRole = "receiver"
)

type ShipmentStockSpec struct {
	Site      string `json:"site"`
	ItemID    string `json:"item_id"`
	OnHand    int64  `json:"on_hand"`
	UnitCents int64  `json:"unit_cents"`
}

type ShipmentSpec struct {
	Version int                 `json:"version"`
	WorldID string              `json:"world_id"`
	Clock   int64               `json:"clock_unix_seconds"`
	Stock   []ShipmentStockSpec `json:"stock"`
	Actors  []LedgerActorSpec   `json:"actors"`
}

type ShipmentStock struct {
	ShipmentStockSpec
	Reserved  int64 `json:"reserved"`
	InTransit int64 `json:"in_transit"`
}

type ShipmentOrder struct {
	OrderID       string `json:"order_id"`
	BuyerID       string `json:"buyer_id"`
	ItemID        string `json:"item_id"`
	FromSite      string `json:"from_site"`
	ToSite        string `json:"to_site"`
	Units         int64  `json:"units"`
	Deadline      int64  `json:"deadline_unix_seconds"`
	ShipmentID    string `json:"shipment_id,omitempty"`
	ReceivedUnits int64  `json:"received_units"`
	ReturnedUnits int64  `json:"returned_units"`
	InvoiceCents  int64  `json:"invoice_cents"`
	Status        string `json:"status"`
	Revision      int64  `json:"revision"`
}

type ShipmentState struct {
	Version  int             `json:"version"`
	WorldID  string          `json:"world_id"`
	Clock    int64           `json:"clock_unix_seconds"`
	Revision int64           `json:"revision"`
	Stock    []ShipmentStock `json:"stock"`
	Actors   []LedgerActor   `json:"actors"`
	Orders   []ShipmentOrder `json:"orders"`
}

type ShipmentCommand struct {
	ID                    string `json:"id"`
	Action                string `json:"action"`
	ExpectedWorldRevision int64  `json:"expected_world_revision"`
	OrderID               string `json:"order_id,omitempty"`
	ExpectedOrderRevision int64  `json:"expected_order_revision,omitempty"`
	ItemID                string `json:"item_id,omitempty"`
	FromSite              string `json:"from_site,omitempty"`
	ToSite                string `json:"to_site,omitempty"`
	Units                 int64  `json:"units,omitempty"`
	Deadline              int64  `json:"deadline_unix_seconds,omitempty"`
	ShipmentID            string `json:"shipment_id,omitempty"`
	AdvanceTo             int64  `json:"advance_to_unix_seconds,omitempty"`
}

func (s ShipmentState) ledgerPosition() (string, int64, int64) { return s.WorldID, s.Revision, s.Clock }
func (s ShipmentState) ledgerActor(id string) (LedgerActor, bool) {
	return LedgerState{Actors: s.Actors}.ledgerActor(id)
}
func (s ShipmentState) ledgerActorIDs() []string {
	return LedgerState{Actors: s.Actors}.ledgerActorIDs()
}
func (c ShipmentCommand) ledgerCommandID() string { return c.ID }
func (c ShipmentCommand) validate() error {
	if !ledgerID(c.ID, "cmd") || c.ExpectedWorldRevision < 0 || c.ExpectedWorldRevision >= MaxLedgerEvents {
		return ErrLedgerRule
	}
	base := ShipmentCommand{ID: c.ID, Action: c.Action, ExpectedWorldRevision: c.ExpectedWorldRevision}
	if c.Action == "advance-clock" {
		if c.AdvanceTo <= 0 || c.AdvanceTo > maxLedgerClock {
			return ErrLedgerRule
		}
		base.AdvanceTo = c.AdvanceTo
	} else {
		if !ledgerID(c.OrderID, "order") {
			return ErrLedgerRule
		}
		base.OrderID = c.OrderID
		if c.Action == "request" {
			if !ledgerID(c.ItemID, "item") || !validIdentifier(c.FromSite, 32) || !validIdentifier(c.ToSite, 32) || c.FromSite == c.ToSite || c.Units < 1 || c.Units > 1_000_000 || c.Deadline <= 0 || c.Deadline > maxLedgerClock {
				return ErrLedgerRule
			}
			base.FromSite, base.ToSite, base.ItemID, base.Units, base.Deadline = c.FromSite, c.ToSite, c.ItemID, c.Units, c.Deadline
		} else {
			if c.ExpectedOrderRevision < 1 {
				return ErrLedgerRule
			}
			base.ExpectedOrderRevision = c.ExpectedOrderRevision
			switch c.Action {
			case "reserve", "cancel", "settle":
			case "dispatch", "receive", "return":
				if !ledgerID(c.ShipmentID, "shipment") {
					return ErrLedgerRule
				}
				base.ShipmentID = c.ShipmentID
				if c.Action == "receive" {
					if c.Units < 1 || c.Units > 1_000_000 {
						return ErrLedgerRule
					}
					base.Units = c.Units
				}
			default:
				return ErrLedgerRule
			}
		}
	}
	if c != base {
		return ErrLedgerRule
	}
	return nil
}

func compareStock(a, b ShipmentStockSpec) int {
	return cmp.Or(cmp.Compare(a.Site, b.Site), cmp.Compare(a.ItemID, b.ItemID))
}
func (s ShipmentState) stock(site, item string) *ShipmentStock {
	i, found := slices.BinarySearchFunc(s.Stock, ShipmentStockSpec{Site: site, ItemID: item}, func(a ShipmentStock, b ShipmentStockSpec) int { return compareStock(a.ShipmentStockSpec, b) })
	if !found {
		return nil
	}
	return &s.Stock[i]
}

func initializeShipment(spec ShipmentSpec) (ShipmentSpec, ShipmentState, error) {
	if spec.Version != ShipmentVersion || !ledgerID(spec.WorldID, "world") || spec.Clock <= 0 || spec.Clock > maxLedgerClock || len(spec.Stock) < 2 || len(spec.Stock) > 128 || len(spec.Actors) > 128 {
		return ShipmentSpec{}, ShipmentState{}, ErrLedgerRule
	}
	spec.Stock, spec.Actors = slices.Clone(spec.Stock), slices.Clone(spec.Actors)
	slices.SortFunc(spec.Stock, compareStock)
	slices.SortFunc(spec.Actors, func(a, b LedgerActorSpec) int { return cmp.Compare(a.ID, b.ID) })
	s := ShipmentState{Version: spec.Version, WorldID: spec.WorldID, Clock: spec.Clock, Orders: []ShipmentOrder{}}
	needed := map[LedgerRole]bool{LedgerBuyer: false, LedgerWarehouse: false, ShipmentReceiver: false, LedgerFinance: false, LedgerScheduler: false, LedgerAdmin: false, LedgerAuditor: false}
	for i, a := range spec.Actors {
		if _, ok := needed[a.Role]; !ok || !ledgerID(a.ID, "actor") || i > 0 && spec.Actors[i-1].ID == a.ID {
			return ShipmentSpec{}, ShipmentState{}, ErrLedgerRule
		}
		needed[a.Role] = true
		s.Actors = append(s.Actors, LedgerActor{LedgerActorSpec: a, Active: true})
	}
	for _, ok := range needed {
		if !ok {
			return ShipmentSpec{}, ShipmentState{}, ErrLedgerRule
		}
	}
	prices := map[string]int64{}
	for i, r := range spec.Stock {
		if !validIdentifier(r.Site, 32) || !ledgerID(r.ItemID, "item") || r.OnHand < 0 || r.OnHand > 1_000_000 || r.UnitCents < 1 || r.UnitCents > 100_000_000 ||
			i > 0 && compareStock(spec.Stock[i-1], r) == 0 || prices[r.ItemID] != 0 && prices[r.ItemID] != r.UnitCents {
			return ShipmentSpec{}, ShipmentState{}, ErrLedgerRule
		}
		prices[r.ItemID] = r.UnitCents
		s.Stock = append(s.Stock, ShipmentStock{ShipmentStockSpec: r})
	}
	if len(prices) == len(spec.Stock) {
		return ShipmentSpec{}, ShipmentState{}, ErrLedgerRule
	}
	return spec, s, nil
}

func reduceShipment(s ShipmentState, actorID string, c ShipmentCommand) (ShipmentState, []string, error) {
	if err := c.validate(); err != nil {
		return ShipmentState{}, nil, err
	}
	actor, ok := s.ledgerActor(actorID)
	if !ok || !actor.Active {
		return ShipmentState{}, nil, ErrLedgerPermission
	}
	if s.Revision != c.ExpectedWorldRevision {
		return ShipmentState{}, nil, ErrLedgerConflict
	}
	s.Stock, s.Orders = slices.Clone(s.Stock), slices.Clone(s.Orders)
	s.Revision++
	changed := []string{}
	if c.Action == "advance-clock" {
		if actor.Role != LedgerScheduler {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if c.AdvanceTo <= s.Clock {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		s.Clock = c.AdvanceTo
		for i := range s.Orders {
			o := &s.Orders[i]
			// The deadline governs dispatch only. Stock already in transit
			// must be reconciled explicitly, never lost on clock advance.
			if s.Clock >= o.Deadline && (o.Status == "requested" || o.Status == "reserved") {
				if o.Status == "reserved" {
					s.stock(o.FromSite, o.ItemID).Reserved -= o.Units
				}
				o.Status = "expired"
				o.Revision++
				changed = append(changed, o.OrderID)
			}
		}
		return s, changed, nil
	}
	i, exists := slices.BinarySearchFunc(s.Orders, c.OrderID, func(o ShipmentOrder, id string) int { return cmp.Compare(o.OrderID, id) })
	if c.Action == "request" {
		if actor.Role != LedgerBuyer {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if exists {
			return ShipmentState{}, nil, ErrLedgerConflict
		}
		if len(s.Orders) >= MaxLedgerOrders || c.Deadline <= s.Clock || c.Deadline > s.Clock+maxLedgerDue || s.stock(c.FromSite, c.ItemID) == nil || s.stock(c.ToSite, c.ItemID) == nil {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		o := ShipmentOrder{OrderID: c.OrderID, BuyerID: actor.ID, ItemID: c.ItemID, FromSite: c.FromSite, ToSite: c.ToSite, Units: c.Units, Deadline: c.Deadline, Revision: 1, Status: "requested"}
		s.Orders = slices.Insert(s.Orders, i, o)
		return s, []string{o.OrderID}, nil
	}
	if !exists || s.Orders[i].Revision != c.ExpectedOrderRevision {
		return ShipmentState{}, nil, ErrLedgerConflict
	}
	o := &s.Orders[i]
	from, to := s.stock(o.FromSite, o.ItemID), s.stock(o.ToSite, o.ItemID)
	remaining := o.Units - o.ReceivedUnits
	switch c.Action {
	case "reserve":
		if actor.Role != LedgerWarehouse {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if o.Status != "requested" || from.OnHand-from.Reserved < o.Units {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		from.Reserved += o.Units
		o.Status = "reserved"
	case "cancel":
		if actor.ID != o.BuyerID {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if o.Status != "requested" && o.Status != "reserved" {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		if o.Status == "reserved" {
			from.Reserved -= o.Units
		}
		o.Status = "cancelled"
	case "dispatch":
		if actor.Role != LedgerWarehouse {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if o.Status != "reserved" || slices.ContainsFunc(s.Orders, func(x ShipmentOrder) bool { return x.ShipmentID == c.ShipmentID }) {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		from.Reserved -= o.Units
		from.OnHand -= o.Units
		from.InTransit += o.Units
		o.ShipmentID, o.Status = c.ShipmentID, "dispatched"
	case "receive":
		if actor.Role != ShipmentReceiver {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if o.Status != "dispatched" || o.ShipmentID != c.ShipmentID || c.Units > remaining {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		from.InTransit -= c.Units
		to.OnHand += c.Units
		o.ReceivedUnits += c.Units
		if c.Units == remaining {
			o.Status = "received"
		}
	case "return":
		if actor.Role != LedgerWarehouse {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if o.Status != "dispatched" || o.ShipmentID != c.ShipmentID {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		from.InTransit -= remaining
		from.OnHand += remaining
		o.ReturnedUnits = remaining
		o.Status = "returned"
		if o.ReceivedUnits > 0 {
			o.Status = "received"
		}
	case "settle":
		if actor.Role != LedgerFinance {
			return ShipmentState{}, nil, ErrLedgerPermission
		}
		if o.Status != "received" {
			return ShipmentState{}, nil, ErrLedgerRule
		}
		o.InvoiceCents = o.ReceivedUnits * from.UnitCents
		o.Status = "settled"
	default:
		return ShipmentState{}, nil, ErrLedgerRule
	}
	o.Revision++
	changed = append(changed, o.OrderID)
	if o.ShipmentID != "" {
		changed = append(changed, o.ShipmentID)
	}
	return s, changed, nil
}

// Recompute site balances from original stock and all orders. Incoming units
// can fund later outgoing orders, so check inventory after the full fold.
func validateShipmentState(spec ShipmentSpec, s ShipmentState) error {
	normalized, expected, err := initializeShipment(spec)
	if err != nil || !slices.Equal(normalized.Stock, spec.Stock) || !slices.Equal(normalized.Actors, spec.Actors) ||
		s.WorldID != spec.WorldID || s.Version != spec.Version || s.Clock < spec.Clock || s.Clock > maxLedgerClock ||
		s.Revision < 0 || s.Revision > MaxLedgerEvents || !slices.Equal(expected.Actors, s.Actors) || s.Orders == nil || len(s.Orders) > MaxLedgerOrders {
		return ErrLedgerIntegrity
	}
	seen := map[string]bool{}
	for i, o := range s.Orders {
		buyer, ok := s.ledgerActor(o.BuyerID)
		from, to := expected.stock(o.FromSite, o.ItemID), expected.stock(o.ToSite, o.ItemID)
		if !ok || buyer.Role != LedgerBuyer || !ledgerID(o.OrderID, "order") || i > 0 && s.Orders[i-1].OrderID >= o.OrderID ||
			from == nil || to == nil || from == to || o.Units < 1 || o.Units > 1_000_000 || o.Deadline <= spec.Clock || o.Deadline > maxLedgerClock ||
			o.Deadline > s.Clock+maxLedgerDue || o.Revision < 1 || o.Revision > s.Revision ||
			o.ReceivedUnits < 0 || o.ReceivedUnits > o.Units || o.ReturnedUnits < 0 || o.ReturnedUnits > o.Units-o.ReceivedUnits {
			return ErrLedgerIntegrity
		}
		if o.Status != "settled" && o.InvoiceCents != 0 {
			return ErrLedgerIntegrity
		}
		switch o.Status {
		case "requested", "reserved", "cancelled", "expired":
			if o.ShipmentID != "" || o.ReceivedUnits != 0 || o.ReturnedUnits != 0 {
				return ErrLedgerIntegrity
			}
			if o.Status == "requested" && (o.Revision != 1 || s.Clock >= o.Deadline) ||
				o.Status == "reserved" && (o.Revision != 2 || s.Clock >= o.Deadline) ||
				(o.Status == "expired" || o.Status == "cancelled") && (o.Revision < 2 || o.Revision > 3) ||
				o.Status == "expired" && s.Clock < o.Deadline {
				return ErrLedgerIntegrity
			}
			if o.Status == "reserved" {
				from.Reserved += o.Units
			}
		case "dispatched", "received", "returned", "settled":
			if !ledgerID(o.ShipmentID, "shipment") || seen[o.ShipmentID] || o.Revision < 3 {
				return ErrLedgerIntegrity
			}
			seen[o.ShipmentID] = true
			remaining := o.Units - o.ReceivedUnits - o.ReturnedUnits
			if o.Status == "dispatched" {
				if remaining <= 0 || o.ReturnedUnits != 0 || (o.Revision == 3) != (o.ReceivedUnits == 0) {
					return ErrLedgerIntegrity
				}
			} else if remaining != 0 || o.Revision < 4 || (o.Status == "returned") != (o.ReceivedUnits == 0) {
				return ErrLedgerIntegrity
			}
			if o.Status == "settled" && (o.Revision < 5 || o.InvoiceCents != o.ReceivedUnits*from.UnitCents) {
				return ErrLedgerIntegrity
			}
			from.OnHand -= o.Units - o.ReturnedUnits
			from.InTransit += remaining
			to.OnHand += o.ReceivedUnits
		default:
			return ErrLedgerIntegrity
		}
	}
	for _, item := range expected.Stock {
		if item.OnHand < item.Reserved {
			return ErrLedgerIntegrity
		}
	}
	if !slices.Equal(expected.Stock, s.Stock) {
		return ErrLedgerIntegrity
	}
	return nil
}
