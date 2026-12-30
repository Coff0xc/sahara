package bizsim

import "strconv"

// The normal allocation books stand-alone material. Explicit linked
// reservations debit only committed upstream supply, never scene offers.
// The workspace transaction serializes competing claims. Cancellation
// restores unissued material; work in progress and completed lots keep it.
func plantSupply(p Recipe, source, label string) Recipe {
	p.States["earmarked"] = "已预留来料"
	p.Reserved = append(p.Reserved, "earmarked")
	p.Labels["drawn"] = "上游领用量"
	return plantExtension(p, []Step{
		plantStep("planned", "assign", "earmarked", label),
		plantStep("earmarked", "allocate", "running", "发料开工"),
		plantStep("earmarked", "cancel", "cancelled", "退还预留料"),
	}, nil, func(ctx Context, old *Record, c Command, r *Record) string {
		if c.Action == "cancel" && old.State == "earmarked" {
			r.Fields["drawn"] = "0"
		}
		if c.Action != "assign" {
			return ""
		}
		supply := 0
		for _, src := range ctx.Related(source) {
			switch source {
			case "semiconductor-probe":
				if src.State == "confirmed" {
					supply += plantInt(&src, "split_qty") + plantInt(&src, "retry_ok")
				}
			case "production-kit-issue":
				supply += plantInt(&src, "processed")
			case "packaging-cartons":
				if src.State == "completed" || src.State == "short_pack" || src.State == "loose_return" {
					supply += plantInt(&src, "full")
				}
			}
		}
		for _, other := range ctx.Records {
			supply -= plantInt(&other, "drawn")
		}
		if supply < r.Quantity {
			return "capacity_exceeded"
		}
		r.Fields["drawn"] = strconv.Itoa(r.Quantity)
		return ""
	})
}

func plantLane(p Recipe, key string) Recipe {
	p.States["waiting"] = "排队待接班"
	p.Labels["turns"] = "交班次数"
	p.Labels["ticket"] = "本班排队号"
	return plantExtension(p, []Step{
		plantStep("planned", "assign", "waiting", "加入班次队列"),
		plantStep("waiting", "allocate", "running", "接班开工"),
		plantStep("waiting", "cancel", "cancelled", "取消排队"),
	}, nil, func(ctx Context, old *Record, c Command, r *Record) string {
		if c.Action == "assign" {
			// Arrival timestamps can belong to different scenes. Assign
			// the turn at commit within the same shift or packing line.
			last := 0
			for _, other := range ctx.Records {
				if other.Fields[key] == r.Fields[key] {
					last = max(last, plantInt(&other, "ticket"))
				}
			}
			r.Fields["ticket"] = strconv.Itoa(last + 1)
		}
		if c.Action == "allocate" {
			for _, other := range ctx.Records {
				if other.Fields[key] != r.Fields[key] || other.ID == old.ID {
					continue
				}
				if other.State == "running" || other.State == "paused" {
					return "capacity_exceeded"
				}
				if other.State == "waiting" && (old.State != "waiting" || plantInt(&other, "ticket") < plantInt(old, "ticket")) {
					return "state_conflict"
				}
			}
		}
		if c.Action == "resolve" && old.Fields["hold"] == "交班" {
			r.Fields["turns"] = strconv.Itoa(plantInt(old, "turns") + 1)
		}
		return ""
	})
}

// An incomplete container is not a full one. Separate the tail into a
// marked short pack or return it loose; do not round up the full count.
func plantTail(p Recipe) Recipe {
	p.States["short_pack"] = "尾包已单封"
	p.States["loose_return"] = "散件已退库"
	p.Labels["short_qty"] = "尾包数量"
	p.Labels["return_qty"] = "退库散件"
	return plantExtension(p, []Step{
		plantStep("completed", "sign", "short_pack", "单独封装尾数"),
		plantStep("completed", "handover", "loose_return", "按散件退库", plantNumber("returned_qty", "实退散件数", 1, p.Steps[0].Max)),
	}, func(r Record, s Step) bool { return s.From != "completed" || plantInt(&r, "loose") > 0 },
		func(_ Context, old *Record, c Command, r *Record) string {
			if old.State != "completed" {
				return ""
			}
			n := plantInt(old, "loose")
			if c.Action == "handover" {
				if n != plantInt(r, "returned_qty") {
					return "invalid_count"
				}
				r.Fields["return_qty"] = strconv.Itoa(n)
			} else {
				r.Fields["short_qty"] = strconv.Itoa(n)
			}
			r.Fields["loose"] = "0"
			return ""
		})
}

// A discrepancy after the first delivery freezes the remaining stock.
// Neither a recount nor a return may touch already delivered units.
func plantRemainder(p Recipe, canReturn bool) Recipe {
	p.States["frozen"] = "待盘余量"
	p.Reserved = append(p.Reserved, "frozen")
	p.Labels["returned_qty"] = "实际退库量"
	steps := []Step{
		plantStep("released", "exception", "frozen", "冻结未发部分", plantChoice("variance", "差异类别", "数量不符", "标识不符")),
		plantStep("frozen", "resolve", "released", "复点未发部分", plantNumber("counted_qty", "未发实存数量", 1, p.Steps[0].Max)),
	}
	if canReturn {
		p.States["returned"] = "余量已退库"
		steps = append(steps, plantStep("frozen", "handover", "returned", "退回全部余量"))
	}
	return plantExtension(p, steps, func(r Record, s Step) bool {
		return s.From != "released" || s.Action != "exception" || plantInt(&r, "processed") > 0
	},
		func(_ Context, old *Record, c Command, r *Record) string {
			if old.State != "frozen" {
				return ""
			}
			left := r.Quantity - plantInt(old, "processed")
			if c.Action == "resolve" && plantInt(r, "counted_qty") != left {
				return "invalid_count"
			}
			if c.Action == "handover" {
				r.Fields["returned_qty"] = strconv.Itoa(left)
			}
			return ""
		})
}

func plantCrew(p Recipe) Recipe {
	p.States["waiting"] = "待接替"
	p.Reserved = append(p.Reserved, "waiting")
	return plantExtension(p, []Step{
		plantStep("assigned", "handover", "waiting", "交班待接替"),
		plantStep("waiting", "assign", "assigned", "重新接班", plantChoice("crew", "接替班组", "甲班", "乙班")),
	}, nil, func(ctx Context, old *Record, c Command, r *Record) string {
		if c.Action != "assign" && c.Action != "rework" {
			return ""
		}
		if old.State == "waiting" && r.Fields["crew"] == old.Fields["crew"] {
			return "state_conflict"
		}
		for _, other := range ctx.Records {
			if other.State == "assigned" && other.Fields["crew"] == r.Fields["crew"] {
				return "capacity_exceeded"
			}
		}
		return ""
	})
}
