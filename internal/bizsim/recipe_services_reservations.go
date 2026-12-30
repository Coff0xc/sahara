package bizsim

// A reschedule moves a hold atomically. The old slot is released only
// when the requested new slot has enough capacity.
func svcReservations(p *Recipe, id string) {
	slots := svcChoice("slot", "新场次", "第一场", "第二场", "第三场")
	window := p.Steps[0].Max
	held := []string{"booked", "arrived"}
	svcAdd(p, nil, svcMove("booked", "assign", "booked", "", "改约场次", slots))
	p.Labels["former_slot"] = "原场次"
	switch id {
	case "gov-civic-appointments", "finance-branch-queues", "healthcare-clinic-slots":
		// Skipped appointments can be called again; only actual check-in
		// can lead to completion and a downstream service record.
		svcAdd(p, nil,
			svcMove("booked", "exception", "missed", "已过号", "登记过号并释放预留"),
			svcMove("missed", "reopen", "requested", "", "重新排号"),
			svcMove("missed", "cancel", "cancelled", "", "结束排号"))
		p.Labels["missed_slot"] = "过号场次"
	case "agriculture-equipment-bookings", "construction-crane-hours", "healthcare-theater-bookings":
		held = append(held, "paused")
		svcAdd(p, []string{"paused"},
			svcMove("arrived", "exception", "paused", "工时暂停", "登记中断前用时", svcCount("elapsed", "已用小时", 0, 7)),
			svcMove("paused", "resolve", "arrived", "", "恢复剩余工时"),
			svcMove("paused", "checkout", "shortened", "提前交还", "终止并退回余时"))
		p.Labels["unused_hours"] = "未用小时"
	case "education-campus-events", "research-lab-capacity":
		svcAdd(p, nil, svcMove("arrived", "handover", "arrived", "", "分批离场", svcCount("leaving", "本次离场席位", 1, window-1)))
		p.Labels["vacated"] = "累计离场席位"
		p.Labels["present"] = "在场席位"
	case "hospitality-restaurant-seating":
		// Parties are seated together; the dining room consists of
		// three four-seat tables per service. A party never shares a table.
		p.Labels["tables"] = "预留桌数"
		svcAdd(p, nil, svcMove("booked", "exception", "absent", "未到店", "登记未到店"))
	}
	p.Guard = func(_ Context, r Record, s Step) bool {
		switch {
		case s.Action == "assign":
			return r.Fields["former_slot"] == ""
		case s.Action == "handover":
			return svcN(&r, "present") > 1
		case s.Action == "exception" && r.State == "arrived":
			return r.Fields["elapsed"] == ""
		}
		return true
	}
	p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
		f := n.Fields
		switch c.Action {
		case "assign", "allocate":
			if c.Action == "assign" {
				if cur.Fields["slot"] == f["slot"] {
					return "invalid_fields"
				}
				f["former_slot"] = cur.Fields["slot"]
			}
			if id == "hospitality-restaurant-seating" {
				tables := (n.Quantity + 3) / 4
				used := tables
				for _, other := range ctx.Records {
					if other.ID != cur.ID && (other.State == "booked" || other.State == "arrived") && other.Fields["slot"] == f["slot"] {
						used += (other.Quantity + 3) / 4
					}
				}
				if used > window/4 {
					return "capacity_exceeded"
				}
				svcSet(n, "tables", tables)
			}
			return svcPool(ctx, cur, n, window, held, "slot")
		case "exception":
			if n.State == "missed" {
				f["missed_slot"] = f["slot"]
			}
			if n.State == "paused" {
				elapsed := svcN(n, "elapsed")
				if elapsed >= n.Quantity {
					return "invalid_fields"
				}
				svcSet(n, "unused_hours", n.Quantity-elapsed)
			}
		case "checkin":
			if p.Labels["present"] != "" {
				svcSet(n, "present", n.Quantity)
			}
		case "handover":
			present := svcN(n, "present") - svcN(n, "leaving")
			if present < 1 {
				return "invalid_fields"
			}
			svcSet(n, "present", present)
			svcSet(n, "vacated", n.Quantity-present)
		case "checkout":
			if f["present"] != "" {
				svcSet(n, "vacated", n.Quantity)
				svcSet(n, "present", 0)
			}
			if n.State == "completed" && f["elapsed"] != "" {
				svcSet(n, "unused_hours", 0)
			}
		}
		return ""
	}
}
