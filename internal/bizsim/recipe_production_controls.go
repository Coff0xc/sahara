package bizsim

import "strconv"

// Log additional service life in increments rather than editing an
// already accepted counter. Never exceed the booked cycle or hour limit.
func plantWear(p Recipe, service bool) Recipe {
	p.Labels["advance_total"] = "追加使用量"
	steps := []Step{
		plantStep("measured", "extend", "measured", "追加实际用量", plantNumber("advance", "本次追加", 1, p.Steps[0].Max)),
	}
	if service {
		p.States["due"] = "周期已满待交接"
		p.Reserved = append(p.Reserved, "due")
		steps = append(steps, plantStep("measured", "handover", "due", "列入到期保养清单"), plantStep("due", "sign", "closed", "签收到期记录"))
	}
	return plantExtension(p, steps, func(r Record, s Step) bool {
		if s.Action == "extend" {
			return plantInt(&r, "idle_qty") > 0
		}
		if service && s.From == "measured" && s.Action != "reopen" {
			return (s.Action == "handover") == (plantInt(&r, "idle_qty") == 0)
		}
		return true
	},
		func(_ Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "inspect":
				r.Fields["advance_total"] = "0"
			case "extend":
				n := plantInt(r, "advance")
				used := plantInt(old, "used_qty") + n
				if used > r.Quantity {
					return "invalid_count"
				}
				r.Fields["advance_total"] = strconv.Itoa(plantInt(old, "advance_total") + n)
				r.Fields["used_qty"] = strconv.Itoa(used)
				r.Fields["idle_qty"] = strconv.Itoa(r.Quantity - used)
				r.Fields["utilization"] = plantRatio(used*100, r.Quantity)
			}
			return ""
		})
}

func plantDowntime(p Recipe, motion bool) Recipe {
	p.States["reconciled"] = "停时已分解"
	p.Reserved = append(p.Reserved, "reconciled")
	p.Labels["unplanned"] = "非计划停时"
	p.Labels["availability"] = "排除计划停时后稼动率（%）"
	steps := []Step{
		plantStep("measured", "inspect", "reconciled", "分解停时", plantNumber("planned_idle", "计划停时", 0, p.Steps[0].Max-1)),
		plantStep("reconciled", "sign", "closed", "核准停时"),
		plantStep("reconciled", "reopen", "planned", "退回工时复核"),
	}
	if motion {
		p.States["verified"] = "动作轨迹已核验"
		p.Reserved = append(p.Reserved, "verified")
		steps = append(steps, plantStep("reconciled", "reinspect", "verified", "核对轨迹覆盖时间", plantNumber("motion_min", "有动作记录分钟", 0, p.Steps[0].Max)),
			plantStep("verified", "sign", "closed", "签认轨迹覆盖"))
	}
	return plantExtension(p, steps, func(r Record, s Step) bool {
		return s.From != "measured" || s.Action != "inspect" || plantInt(&r, "idle_qty") > 0
	},
		func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "reinspect" && plantInt(r, "motion_min") != plantInt(old, "used_qty") {
				return "invalid_count"
			}
			if c.Action != "inspect" {
				return ""
			}
			planned := 0
			if old.State == "measured" {
				planned = plantInt(r, "planned_idle")
			}
			if planned > plantInt(r, "idle_qty") || planned >= r.Quantity {
				return "invalid_count"
			}
			r.Fields["planned_idle"] = strconv.Itoa(planned)
			r.Fields["unplanned"] = strconv.Itoa(plantInt(r, "idle_qty") - planned)
			r.Fields["availability"] = plantRatio(plantInt(r, "used_qty")*100, r.Quantity-planned)
			return ""
		})
}

// A partly rejected delivery remains outstanding, so the allocation
// cannot be reused until the discrepancy is resolved.
func plantRedelivery(p Recipe) Recipe {
	p.States["short"] = "到达短缺待补"
	p.Reserved = append(p.Reserved, "short")
	p.Labels["received_qty"] = "已点收"
	return plantExtension(p, []Step{
		plantStep("arrived", "exception", "short", "登记未到数量", plantNumber("short_qty", "未到数量", 1, p.Steps[0].Max)),
		plantStep("short", "resolve", "arrived", "补齐未到部分", plantNumber("supplement", "本次补到", 1, p.Steps[0].Max)),
	}, nil, func(_ Context, old *Record, c Command, r *Record) string {
		switch {
		case old.State == "arrived" && c.Action == "exception":
			missing := plantInt(r, "short_qty")
			if missing > r.Quantity {
				return "invalid_count"
			}
			r.Fields["received_qty"] = strconv.Itoa(r.Quantity - missing)
		case old.State == "short":
			if plantInt(r, "supplement") != plantInt(old, "short_qty") {
				return "invalid_count"
			}
			r.Fields["received_qty"] = strconv.Itoa(r.Quantity)
		case c.Action == "sign":
			r.Fields["received_qty"] = strconv.Itoa(r.Quantity)
		}
		return ""
	})
}

// Failed checks require a second visit to the affected subset. The
// original inspection remains complete and is never counted a second time.
func plantRevisit(p Recipe) Recipe {
	p.States["revisit"] = "待复查"
	p.Labels["open_checks"] = "尚未复查"
	return plantExtension(p, []Step{
		plantStep("review", "reopen", "revisit", "登记复查范围", plantNumber("revisit_qty", "需复查数量", 1, p.Steps[0].Max)),
		plantStep("revisit", "reinspect", "revisit", "分批复查", plantNumber("checked_again", "本次复查数量", 1, p.Steps[0].Max)),
		plantStep("revisit", "sign", "closed", "复查验收"),
	}, func(r Record, s Step) bool {
		if s.From != "revisit" {
			return true
		}
		return (s.Action == "sign") == (plantInt(&r, "open_checks") == 0)
	}, func(_ Context, old *Record, c Command, r *Record) string {
		switch c.Action {
		case "reopen":
			if plantInt(r, "revisit_qty") > r.Quantity {
				return "invalid_count"
			}
			r.Fields["open_checks"] = r.Fields["revisit_qty"]
		case "reinspect":
			left := plantInt(old, "open_checks") - plantInt(r, "checked_again")
			if left < 0 {
				return "invalid_count"
			}
			r.Fields["open_checks"] = strconv.Itoa(left)
		}
		return ""
	})
}

// Production losses are recorded against remaining work, not good
// output. Replacement material must be accounted for before resuming.
func plantReject(p Recipe, unit string) Recipe {
	p.States["shortfall"] = "待补料"
	p.Reserved = append(p.Reserved, "shortfall")
	p.Labels["reject_total"] = "累计报损"
	p.Labels["input_total"] = "累计投料"
	return plantExtension(p, []Step{
		plantStep("running", "rework", "shortfall", "登记工序报损", plantNumber("rejected", "报损"+unit+"数", 1, p.Steps[0].Max)),
		plantStep("shortfall", "resolve", "running", "补足报损用料", plantNumber("replaced", "补料"+unit+"数", 1, p.Steps[0].Max)),
	}, nil, func(_ Context, old *Record, c Command, r *Record) string {
		switch {
		case c.Action == "rework":
			n := plantInt(r, "rejected")
			if n > r.Quantity-plantInt(old, "processed") {
				return "invalid_count"
			}
			r.Fields["reject_total"] = strconv.Itoa(plantInt(old, "reject_total") + n)
		case old.State == "shortfall":
			if plantInt(r, "replaced") != plantInt(old, "rejected") {
				return "invalid_count"
			}
			r.Fields["input_total"] = strconv.Itoa(r.Quantity + plantInt(r, "reject_total"))
		case c.Action == "allocate":
			r.Fields["input_total"] = strconv.Itoa(r.Quantity)
		}
		return ""
	})
}

// A second count can move units between the two classifications without
// modifying the original intake or losing the initial split in history.
func plantReclassify(p Recipe, label string) Recipe {
	p.States["moved"] = "分类调整待核"
	p.Reserved = append(p.Reserved, "moved")
	p.Labels["original_qty"] = "原分类数量"
	return plantExtension(p, []Step{
		plantStep("counted", "handover", "moved", label, plantNumber("reclassify", "从余量转入数", 1, p.Steps[0].Max)),
		plantStep("moved", "sign", "confirmed", "确认调整后分类"),
		plantStep("moved", "exception", "disputed", "退回重盘"),
	}, func(r Record, s Step) bool { return s.Action != "handover" || plantInt(&r, "balance") > 0 },
		func(_ Context, old *Record, c Command, r *Record) string {
			// Only signing a pending adjustment confirms it. A dispute
			// restores the original partition until a new count is entered.
			// Older disputed/recounted receipts may still carry stale inputs.
			if c.Action == "sign" && old.State == "moved" {
				return ""
			}
			if c.Action != "handover" && old.Fields["reclassify"] != "" {
				// Check merges fields into the next receipt, so clear both
				// values explicitly without altering the historical receipt.
				r.Fields["original_qty"], r.Fields["reclassify"] = "", ""
			}
			var n int
			switch {
			case c.Action == "handover":
				n = plantInt(old, "split_qty") + plantInt(r, "reclassify")
				if n > r.Quantity {
					return "invalid_count"
				}
				r.Fields["original_qty"] = old.Fields["split_qty"]
			case c.Action == "exception" && old.State == "moved":
				n = plantInt(old, "original_qty")
			default:
				return ""
			}
			r.Fields["split_qty"] = strconv.Itoa(n)
			r.Fields["balance"] = strconv.Itoa(r.Quantity - n)
			r.Fields["share"] = plantRatio(n*100, r.Quantity)
			return ""
		})
}
