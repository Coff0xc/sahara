package bizsim

import (
	"fmt"
	"strconv"
)

const (
	roomInventory = "hospitality-room-inventory"
	ticksPerNight = SceneCycle
)

func init() {
	Register(roomInventory, reduceStay)
	RegisterView(roomInventory, stayView)
	RegisterSeed(roomInventory, stayArrivals)
	for _, alias := range []string{"hospitality-booking-summary", "hospitality-housekeeping", "hospitality-checkin-counts", "hospitality-occupancy-trends"} {
		RegisterAlias(alias, roomInventory)
	}
}

type roomStock struct {
	capacity, reserved, assigned, occupied, dirty, waiting int
	taken                                                  map[string]bool
}

func (s roomStock) available() int {
	return s.capacity - s.reserved - s.assigned - s.occupied - s.dirty
}

// A slowdown can take idle rooms out of service, never revoke a reservation
// or release a room that is still occupied or awaiting housekeeping.
func rooms(ctx Context, kind string) roomStock {
	s := roomStock{capacity: 4, taken: make(map[string]bool)}
	if kind == "suite" {
		s.capacity = 2
	}
	if ctx.Scene.Version != 0 {
		pulse := ctx.Scene.At("hospitality", ctx.Tick)
		s.capacity = min(s.capacity, 1+pulse.Capacity/20)
	}
	for _, r := range ctx.Records {
		if r.Fields["room_type"] != kind {
			continue
		}
		switch r.State {
		case "waiting":
			s.waiting++
			continue
		case "reserved":
			s.reserved++
			continue
		case "assigned":
			s.assigned++
		case "occupied":
			s.occupied++
		case "dirty":
			s.dirty++
		default:
			continue
		}
		s.taken[r.Fields["room"]] = true
	}
	s.capacity = max(s.capacity, s.reserved+s.assigned+s.occupied+s.dirty)
	return s
}

func newStay(kind string, nights int, state string) Record {
	rate := 480
	if kind == "suite" {
		rate = 920
	}
	return Record{
		State: state, Quantity: nights, NextActions: []string{"assign", "cancel"},
		Fields: map[string]string{"room_type": kind, "nightly_cny": strconv.Itoa(rate), "quote_cny": strconv.Itoa(rate * nights)},
	}
}

func reduceStay(ctx Context, current *Record, cmd Command) (Record, string) {
	if current == nil {
		if cmd.Action != "create" || cmd.Quantity < 1 || cmd.Quantity > 7 {
			return Record{}, "invalid_quantity"
		}
		kind := "standard"
		if len(cmd.Fields) != 0 {
			kind = cmd.Fields["room_type"]
			if len(cmd.Fields) != 1 || kind != "standard" && kind != "suite" {
				return Record{}, "invalid_fields"
			}
		}
		if rooms(ctx, kind).available() == 0 {
			return Record{}, "capacity_exceeded"
		}
		return newStay(kind, cmd.Quantity, "reserved"), ""
	}
	if len(cmd.Fields) != 0 || cmd.Quantity != 0 {
		return Record{}, "invalid_fields"
	}
	r := current.clone()
	f := r.Fields
	switch {
	case cmd.Action == "assign" && (r.State == "reserved" || r.State == "waiting"),
		cmd.Action == "rework" && r.State == "assigned" && f["previous_room"] == "":
		stock := rooms(ctx, f["room_type"])
		if r.State != "reserved" && stock.available() == 0 {
			return Record{}, "capacity_exceeded"
		}
		for i := 1; i <= stock.capacity; i++ {
			room := fmt.Sprintf("SIM-%s-%02d", f["room_type"], i)
			if !stock.taken[room] {
				if cmd.Action == "rework" {
					f["previous_room"] = f["room"]
				}
				f["room"] = room
				r.State, r.NextActions = "assigned", []string{"checkin", "cancel"}
				return r, ""
			}
		}
		return Record{}, "capacity_exceeded"
	case cmd.Action == "cancel" && (r.State == "reserved" || r.State == "waiting" || r.State == "assigned"):
		r.State, r.NextActions = "cancelled", []string{}
	case cmd.Action == "checkin" && r.State == "assigned":
		f["scene_version"] = strconv.Itoa(ctx.Scene.Version)
		f["checkin_tick"] = strconv.FormatInt(ctx.Tick, 10)
		f["due_tick"] = strconv.FormatInt(ctx.Tick+int64(r.Quantity)*ticksPerNight, 10)
		r.State, r.NextActions = "occupied", []string{"extend", "checkout"}
	case cmd.Action == "extend" && r.State == "occupied" && r.Quantity < 14:
		due, err := strconv.ParseInt(f["due_tick"], 10, 64)
		rate, rateErr := strconv.Atoi(f["nightly_cny"])
		if err != nil || rateErr != nil {
			return Record{}, "state_conflict"
		}
		r.Quantity++
		f["quote_cny"] = strconv.Itoa(rate * r.Quantity)
		f["due_tick"] = strconv.FormatInt(due+ticksPerNight, 10)
		if r.Quantity == 14 {
			r.NextActions = []string{"checkout"}
		}
	case cmd.Action == "checkout" && r.State == "occupied":
		f["checkout_version"] = strconv.Itoa(ctx.Scene.Version)
		f["checkout_tick"] = strconv.FormatInt(ctx.Tick, 10)
		r.State, r.NextActions = "dirty", []string{"clean"}
	case cmd.Action == "clean" && r.State == "dirty":
		r.State, r.NextActions = "ready", []string{}
	default:
		return Record{}, "state_conflict"
	}
	return r, ""
}

func stayView(ctx Context) []Record {
	stock := map[string]roomStock{"standard": rooms(ctx, "standard"), "suite": rooms(ctx, "suite")}
	for i := range ctx.Records {
		r := &ctx.Records[i]
		f := r.Fields
		s := stock[f["room_type"]]
		f["capacity"], f["available"] = strconv.Itoa(s.capacity), strconv.Itoa(s.available())
		f["reserved"], f["assigned"] = strconv.Itoa(s.reserved), strconv.Itoa(s.assigned)
		f["occupied"], f["dirty"] = strconv.Itoa(s.occupied), strconv.Itoa(s.dirty)
		f["waiting"] = strconv.Itoa(s.waiting)
		f["occupancy_pct"] = fmt.Sprintf("%.2f", 100*float64(s.occupied)/float64(s.capacity))
		f["stay_status"] = r.State
		switch r.State {
		case "assigned":
			r.NextActions = []string{"checkin", "cancel"}
			if s.available() > 0 && f["previous_room"] == "" {
				r.NextActions = append(r.NextActions, "rework")
			}
		case "waiting":
			r.NextActions = []string{"cancel"}
			if s.available() > 0 {
				r.NextActions = []string{"assign", "cancel"}
			}
		case "occupied":
			due, _ := strconv.ParseInt(f["due_tick"], 10, 64)
			if f["scene_version"] != strconv.Itoa(ctx.Scene.Version) {
				f["stay_status"] = "paused"
			} else if ctx.Tick >= due {
				f["stay_status"] = "checkout_due"
			}
		}
	}
	return ctx.Records
}
