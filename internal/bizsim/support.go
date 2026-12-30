package bizsim

import (
	"cmp"
	"slices"
	"strconv"
)

const (
	civicDesk = "gov-service-requests"
	hotelDesk = "hospitality-service-desk"
)

func init() {
	for _, resource := range []string{civicDesk, hotelDesk} {
		Register(resource, reduceTicket)
		RegisterSeed(resource, ticketArrivals)
		RegisterView(resource, ticketView)
	}
}

func ticketArrivals(ctx Context) []Record {
	prefix := "CIV"
	if ctx.Resource == hotelDesk {
		prefix = "DESK"
	}
	return serviceArrivals(ctx, "support", prefix, func(tick, sample int64) Record {
		priority := "normal"
		if sample%3 == 0 {
			priority = "urgent"
		}
		return queuedTicket(priority, tick, ctx.Scene.Version)
	})
}

func queuedTicket(priority string, tick int64, version int) Record {
	deadline := tick + 6
	if priority == "urgent" {
		deadline = tick + 2
	}
	return Record{
		State: "queued", Quantity: 1, NextActions: []string{"assign"},
		Fields: map[string]string{"priority": priority, "scene_version": strconv.Itoa(version), "due_tick": strconv.FormatInt(deadline, 10)},
	}
}

type deskStaff struct {
	free             int
	agent            string
	specialist, crew bool
}

// Escalation transfers the case to one specialist and frees the intake
// agent. A smaller shift never preempts an already assigned case.
func staff(ctx Context) deskStaff {
	seats := 3
	if ctx.Scene.Version != 0 {
		seats = min(3, 1+ctx.Scene.At("support", ctx.Tick).Capacity/30)
	}
	used := make(map[string]bool)
	s := deskStaff{specialist: true, crew: true}
	for _, r := range ctx.Records {
		switch r.State {
		case "assigned":
			used[r.Fields["agent"]] = true
		case "escalated":
			s.specialist = false
		case "onsite":
			s.crew = false
		}
	}
	s.free = max(0, seats-len(used))
	if s.free > 0 {
		for i := 1; i <= seats; i++ {
			id := "SIM-A" + strconv.Itoa(i)
			if !used[id] {
				s.agent = id
				break
			}
		}
	}
	return s
}

func reduceTicket(ctx Context, current *Record, cmd Command) (Record, string) {
	if current == nil {
		if cmd.Action != "create" || cmd.Quantity != 1 {
			return Record{}, "invalid_quantity"
		}
		priority := "normal"
		if len(cmd.Fields) != 0 {
			priority = cmd.Fields["priority"]
			if len(cmd.Fields) != 1 || priority != "normal" && priority != "urgent" {
				return Record{}, "invalid_fields"
			}
		}
		return queuedTicket(priority, ctx.Tick, ctx.Scene.Version), ""
	}
	if len(cmd.Fields) != 0 || cmd.Quantity != 0 {
		return Record{}, "invalid_fields"
	}
	r := current.clone()
	f := r.Fields
	switch {
	case cmd.Action == "assign" && r.State == "queued":
		agent := staff(ctx).agent
		if agent == "" {
			return Record{}, "capacity_exceeded"
		}
		f["agent"], f["team"] = agent, "intake"
		f["assigned_version"] = strconv.Itoa(ctx.Scene.Version)
		f["assigned_tick"] = strconv.FormatInt(ctx.Tick, 10)
		r.State, r.NextActions = "assigned", []string{"escalate", "resolve"}
	case cmd.Action == "handover" && ctx.Resource == civicDesk && r.State == "assigned" && f["previous_agent"] == "":
		agent := staff(ctx).agent
		if agent == "" {
			return Record{}, "capacity_exceeded"
		}
		// Keep the original deadline and first response time across a transfer.
		f["previous_agent"], f["agent"] = f["agent"], agent
	case cmd.Action == "depart" && ctx.Resource == hotelDesk && r.State == "assigned":
		if !staff(ctx).crew {
			return Record{}, "capacity_exceeded"
		}
		f["agent"], f["team"] = "SIM-F1", "field"
		r.State, r.NextActions = "onsite", []string{"resolve"}
	case cmd.Action == "escalate" && r.State == "assigned":
		if !staff(ctx).specialist {
			return Record{}, "capacity_exceeded"
		}
		f["agent"], f["team"] = "SIM-S1", "specialist"
		r.State, r.NextActions = "escalated", []string{"resolve"}
	case cmd.Action == "resolve" && (r.State == "assigned" || r.State == "escalated" || r.State == "onsite"):
		f["resolved_version"] = strconv.Itoa(ctx.Scene.Version)
		f["resolved_tick"] = strconv.FormatInt(ctx.Tick, 10)
		r.State, r.NextActions = "resolved", []string{"followup"}
		if f["reopened"] == "" {
			r.NextActions = append(r.NextActions, "reopen")
		}
	case cmd.Action == "reopen" && r.State == "resolved" && f["reopened"] == "":
		r = queuedTicket("urgent", ctx.Tick, ctx.Scene.Version)
		r.Fields["reopened"] = "yes"
	case cmd.Action == "followup" && r.State == "resolved":
		r.State, r.NextActions = "closed", []string{}
	default:
		return Record{}, "state_conflict"
	}
	return r, ""
}

// Recommend the earliest deadline first. Manual dispatch remains possible
// for any queued case; deadline ties break by arrival and then stable ID.
func ticketView(ctx Context) []Record {
	shift := staff(ctx)
	var queue []*Record
	for i := range ctx.Records {
		r := &ctx.Records[i]
		f := r.Fields
		f["free_agents"] = strconv.Itoa(shift.free)
		if ctx.Resource == hotelDesk {
			f["crew_free"] = strconv.FormatBool(shift.crew)
		}
		f["specialist_free"] = strconv.FormatBool(shift.specialist)
		delete(f, "queue_position")
		due, _ := strconv.ParseInt(f["due_tick"], 10, 64)
		at, version := ctx.Tick, strconv.Itoa(ctx.Scene.Version)
		if resolved, ok := f["resolved_tick"]; ok {
			at, _ = strconv.ParseInt(resolved, 10, 64)
			version = f["resolved_version"]
		}
		f["sla"] = "on_time"
		if f["scene_version"] != version {
			f["sla"] = "paused"
		} else if at > due {
			f["sla"] = "overdue"
		}
		switch r.State {
		case "queued":
			queue = append(queue, r)
			r.NextActions = []string{}
			if shift.free > 0 {
				r.NextActions = []string{"assign"}
			}
		case "assigned":
			r.NextActions = []string{"resolve"}
			if ctx.Resource == civicDesk && shift.free > 0 && f["previous_agent"] == "" {
				r.NextActions = append(r.NextActions, "handover")
			}
			if ctx.Resource == hotelDesk && shift.crew {
				r.NextActions = append(r.NextActions, "depart")
			}
			if shift.specialist {
				r.NextActions = append([]string{"escalate"}, r.NextActions...)
			}
		}
	}
	slices.SortFunc(queue, func(a, b *Record) int {
		x, _ := strconv.ParseInt(a.Fields["due_tick"], 10, 64)
		y, _ := strconv.ParseInt(b.Fields["due_tick"], 10, 64)
		// A paused clock has no comparable deadline in this scene.
		if (a.Fields["sla"] == "paused") != (b.Fields["sla"] == "paused") {
			if a.Fields["sla"] == "paused" {
				return 1
			}
			return -1
		}
		return cmp.Or(cmp.Compare(x, y), cmp.Compare(a.Tick, b.Tick), cmp.Compare(a.ID, b.ID))
	})
	for i, r := range queue {
		r.Fields["queue_position"] = strconv.Itoa(i + 1)
	}
	return ctx.Records
}
