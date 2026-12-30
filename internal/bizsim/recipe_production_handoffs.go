package bizsim

import "strconv"

// Once counting has started, whole-lot acceptance is no longer available.
// Only the final signature, never a partial count, feeds inspection.
func plantReceiving(p Recipe) Recipe {
	p.States["counted"] = "逐批点收完毕"
	p.Labels["processed"] = "累计点收"
	p.Labels["remaining"] = "待点收"
	return plantExtension(p, []Step{
		plantPortion("arrived", "inspect", "counted", "分批点收", p.Steps[0].Max),
		plantStep("counted", "sign", "received", "核销交接总量"),
	}, func(r Record, s Step) bool {
		return s.From != "arrived" || s.Action != "sign" || plantInt(&r, "processed") == 0
	}, nil)
}

// A stopped job can surrender the outstanding part of its shift quota.
// Re-entry competes with other jobs only for what remains to be made.
func plantCarry(p Recipe) Recipe {
	p.States["deferred"] = "已转待排"
	p.Labels["carried"] = "本次转排余量"
	return plantExtension(p, []Step{
		plantStep("paused", "handover", "deferred", "释放本班未完额度"),
		plantStep("deferred", "allocate", "running", "重新排入余量"),
	}, nil, func(_ Context, old *Record, c Command, r *Record) string {
		if c.Action == "handover" {
			r.Fields["carried"] = strconv.Itoa(r.Quantity - plantInt(old, "processed"))
		}
		return ""
	})
}

// A partially emptied wafer carrier is still occupied. An ordinary
// unreserved start picks the first free carrier; a reservation pins one.
func plantCarrier(p Recipe) Recipe {
	p.States["queued"] = "晶圆盒已预留"
	p.Reserved = append(p.Reserved, "queued")
	carriers := []string{"甲盒", "乙盒"}
	return plantExtension(p, []Step{
		plantStep("planned", "assign", "queued", "预留晶圆盒", plantChoice("carrier", "晶圆盒", carriers...)),
		plantStep("queued", "allocate", "running", "按预留盒进站"),
		plantStep("queued", "cancel", "cancelled", "退回晶圆盒"),
	}, nil, func(ctx Context, old *Record, c Command, r *Record) string {
		if old.State != "planned" || c.Action != "assign" && c.Action != "allocate" {
			return ""
		}
		for _, box := range carriers {
			if c.Action == "assign" && box != r.Fields["carrier"] {
				continue
			}
			free := true
			for _, other := range ctx.Records {
				if other.Fields["carrier"] == box && (other.State == "queued" || other.State == "running" || other.State == "paused") {
					free = false
					break
				}
			}
			if free {
				r.Fields["carrier"] = box
				return ""
			}
		}
		return "capacity_exceeded"
	})
}

// Bodies are already on the order. Each needs exactly one chassis, so
// partial chassis receipts cannot authorize a full assembly run.
func plantPairing(p Recipe) Recipe {
	p.States["matching"] = "车身待配底盘"
	p.Labels["missing"] = "欠配底盘数"
	return plantExtension(p, []Step{
		plantStep("planned", "assign", "matching", "核点到货底盘", plantNumber("chassis", "首批底盘数", 0, p.Steps[0].Max)),
		plantStep("matching", "handover", "matching", "登记补到的底盘", plantNumber("added", "补到数", 1, p.Steps[0].Max)),
		plantStep("matching", "allocate", "running", "成对交付合装"),
		plantStep("matching", "cancel", "cancelled", "退回配对计划"),
	}, func(r Record, s Step) bool {
		return s.From != "matching" || s.Action == "cancel" || (s.Action == "allocate") == (plantInt(&r, "missing") == 0)
	}, func(_ Context, old *Record, c Command, r *Record) string {
		missing := r.Quantity - plantInt(r, "chassis")
		switch c.Action {
		case "handover":
			missing = plantInt(old, "missing") - plantInt(r, "added")
		case "assign":
		default:
			return ""
		}
		if missing < 0 {
			return "invalid_count"
		}
		r.Fields["missing"] = strconv.Itoa(missing)
		return ""
	})
}

// Separate water from wet ore before crediting the dry production tally.
// A pending weighing can only be booked once, at its exact net weight.
func plantDryWeight(p Recipe) Recipe {
	p.Labels["dry"] = "本批待入账干重（吨）"
	p.Labels["removed_water"] = "累计扣水（吨）"
	return plantExtension(p, []Step{
		plantStep("running", "inspect", "running", "按水分折干", plantNumber("wet", "湿重（吨）", 1, p.Steps[0].Max*2), plantNumber("water", "扣水（吨）", 0, p.Steps[0].Max)),
		plantStep("running", "reopen", "running", "撤销未入账折干记录"),
	}, func(r Record, s Step) bool {
		switch s.Action {
		case "inspect":
			return plantInt(&r, "dry") == 0
		case "reopen":
			return plantInt(&r, "dry") > 0
		}
		return true
	}, func(_ Context, old *Record, c Command, r *Record) string {
		switch c.Action {
		case "inspect":
			net := plantInt(r, "wet") - plantInt(r, "water")
			if net <= 0 || net > r.Quantity-plantInt(old, "processed") {
				return "invalid_count"
			}
			r.Fields["dry"] = strconv.Itoa(net)
		case "stock":
			if net := plantInt(old, "dry"); net > 0 {
				if net != c.Quantity {
					return "invalid_count"
				}
				r.Fields["removed_water"] = strconv.Itoa(plantInt(old, "removed_water") + plantInt(old, "water"))
			}
			r.Fields["dry"] = "0"
		case "reopen":
			r.Fields["wet"], r.Fields["water"], r.Fields["dry"] = "0", "0", "0"
		}
		return ""
	})
}

// Withholding is not disposal. Only the individually accepted portion
// can be handed over; the rest remains separately accounted in quarantine.
func plantWithhold(p Recipe) Recipe {
	p.States["withheld"] = "扣留部分待核对"
	p.States["partial_release"] = "已分批放行"
	p.Reserved = append(p.Reserved, "withheld")
	p.Labels["released_qty"] = "实际放行件数"
	return plantExtension(p, []Step{
		plantGate("checked", "handover", "withheld", "移交扣留件", "不合格"),
		plantGate("rechecked", "handover", "withheld", "移交复检扣留件", "不合格"),
		plantStep("withheld", "sign", "partial_release", "核对扣留数再放行余件", plantNumber("withheld_qty", "实扣件数", 1, p.Steps[0].Max)),
		plantStep("withheld", "exception", "isolated", "整批停止放行"),
	}, func(r Record, s Step) bool {
		return s.Action != "handover" || plantInt(&r, "accepted") > 0
	}, func(_ Context, old *Record, c Command, r *Record) string {
		if c.Action == "sign" {
			if old.State == "withheld" && plantInt(r, "withheld_qty") != r.Quantity-plantInt(old, "accepted") {
				return "invalid_count"
			}
			r.Fields["released_qty"] = old.Fields["accepted"]
		}
		return ""
	})
}
