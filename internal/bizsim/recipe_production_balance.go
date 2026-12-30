package bizsim

import (
	"slices"
	"strconv"
)

// An extension adds choices to new records without changing the action
// schema, quantity counters or choices of already persisted batches.
func plantExtension(p Recipe, extra []Step, guard func(Record, Step) bool, check func(Context, *Record, Command, *Record) string) Recipe {
	inspect := p.Check
	p.Steps = append(p.Steps, extra...)
	p.Guard = func(_ Context, r Record, s Step) bool {
		if r.FlowVersion == 0 {
			for _, added := range extra {
				if added.From == s.From && added.Action == s.Action {
					return false
				}
			}
			return true
		}
		return guard == nil || guard(r, s)
	}
	p.Check = func(ctx Context, old *Record, c Command, r *Record) string {
		if inspect != nil {
			if reason := inspect(ctx, old, c, r); reason != "" {
				return reason
			}
		}
		if old == nil || old.FlowVersion == 0 || check == nil {
			return ""
		}
		return check(ctx, old, c, r)
	}
	return p
}

// Recovered units must originate in the rejected fraction. Never add
// failed attempts to stock, or count unreprocessed rejects as recovered.
func plantRecovery(p Recipe) Recipe {
	p.States["sorting"] = "回收待验"
	p.States["sorted"] = "回收已核"
	p.Reserved = append(p.Reserved, "sorting", "sorted")
	p.Labels["usable"] = "最终可用量"
	p.Labels["discarded"] = "最终弃置量"
	limit := p.Steps[0].Max
	return plantExtension(p, []Step{
		plantStep("counted", "rework", "sorting", "从余料中回收", plantNumber("recovery_qty", "回收候选量", 1, limit)),
		plantStep("sorting", "reinspect", "sorted", "验收回收部分", plantNumber("rejected_qty", "回收复验不合格量", 0, limit)),
		plantStep("sorted", "sign", "confirmed", "确认回收和弃置"),
	}, func(r Record, s Step) bool {
		return s.Action != "rework" || plantInt(&r, "balance") > 0
	}, func(_ Context, _ *Record, c Command, r *Record) string {
		switch c.Action {
		case "rework":
			if plantInt(r, "recovery_qty") > plantInt(r, "balance") {
				return "invalid_count"
			}
		case "reinspect", "sign":
			if r.State == "counted" {
				return ""
			}
			recovered := plantInt(r, "recovery_qty") - plantInt(r, "rejected_qty")
			if recovered < 0 {
				return "invalid_count"
			}
			usable := plantInt(r, "split_qty") + recovered
			r.Fields["usable"] = strconv.Itoa(usable)
			r.Fields["discarded"] = strconv.Itoa(r.Quantity - usable)
		}
		return ""
	})
}

// A zero-output lot cannot be signed as ordinary yield. Reconcile the
// residual stream into recoverable by-product and irreversible loss.
func plantLoss(p Recipe) Recipe {
	p.States["balanced"] = "余料已对账"
	p.Reserved = append(p.Reserved, "balanced")
	p.Labels["byproduct"] = "可回用余料"
	p.Labels["loss_rate"] = "净损耗率（%）"
	p = plantExtension(p, []Step{
		plantStep("counted", "resolve", "balanced", "分解损耗与余料", plantNumber("loss_qty", "不可回收损耗", 0, p.Steps[0].Max)),
		plantStep("balanced", "sign", "confirmed", "确认三项平衡"),
		plantStep("balanced", "exception", "disputed", "退回重新计量"),
	}, func(r Record, s Step) bool {
		if s.From != "counted" {
			return true
		}
		if s.Action == "resolve" {
			return plantInt(&r, "balance") > 0
		}
		return s.Action != "sign" || plantInt(&r, "split_qty") > 0
	}, func(_ Context, old *Record, c Command, r *Record) string {
		if c.Action == "reinspect" {
			r.Fields["loss_qty"], r.Fields["byproduct"], r.Fields["loss_rate"] = "0", "0", "0.00"
		}
		if c.Action == "resolve" || c.Action == "sign" {
			loss := plantInt(r, "loss_qty")
			if old.State == "counted" && c.Action == "sign" {
				loss = plantInt(r, "balance")
			}
			balance := plantInt(r, "balance") - loss
			if balance < 0 {
				return "invalid_count"
			}
			r.Fields["byproduct"] = strconv.Itoa(balance)
			r.Fields["loss_rate"] = plantRatio(loss*100, r.Quantity)
			r.Fields["loss_qty"] = strconv.Itoa(loss)
		}
		return ""
	})
	// Offer reconciliation before the optional dispute branch.
	i := slices.IndexFunc(p.Steps, func(s Step) bool { return s.Action == "exception" })
	j := slices.IndexFunc(p.Steps, func(s Step) bool { return s.Action == "resolve" })
	p.Steps[i], p.Steps[j] = p.Steps[j], p.Steps[i]
	return p
}

// A second classification can only downgrade units from the top bin.
func plantBins(p Recipe) Recipe {
	p.States["downgraded"] = "降档待复核"
	p.Reserved = append(p.Reserved, "downgraded")
	p.Labels["final_a"] = "复核甲档"
	p.Labels["final_b"] = "复核乙档"
	return plantExtension(p, []Step{
		plantStep("counted", "rework", "downgraded", "复测降档", plantNumber("second_grade", "甲档转乙档数", 1, p.Steps[0].Max)),
		plantStep("downgraded", "sign", "confirmed", "核对两档总量"),
	}, func(r Record, s Step) bool { return s.Action != "rework" || plantInt(&r, "split_qty") > 0 },
		func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "rework" || c.Action == "sign" {
				a := plantInt(r, "split_qty") - plantInt(r, "second_grade")
				if a < 0 {
					return "invalid_count"
				}
				r.Fields["final_a"], r.Fields["final_b"] = strconv.Itoa(a), strconv.Itoa(r.Quantity-a)
			}
			return ""
		})
}

// Throughput excludes confirmed downtime. For incidents, several events
// may overlap: deduct overlap once, never erase an entire observation.
func plantTiming(p Recipe, throughput bool) Recipe {
	label := "重叠时长"
	if throughput {
		label = "停工时长"
	}
	p.States["adjusted"] = "有效时长已核"
	p.Labels["net_time"] = "有效时长"
	p.Reserved = append(p.Reserved, "adjusted")
	extra := []Step{
		plantStep("computed", "clean", "adjusted", "扣除"+label, plantNumber("exclude_time", label+"（与登记时长同单位）", 1, 1439)),
		plantStep("adjusted", "sign", "confirmed", "确认有效时长"),
	}
	if throughput {
		extra = append(extra, plantStep("adjusted", "exception", "review", "退回复核原始时长"))
	}
	return plantExtension(p, extra, func(r Record, s Step) bool {
		return s.Action != "clean" || plantInt(&r, "duration") > 1 && (throughput || r.Quantity > 1)
	}, func(_ Context, _ *Record, c Command, r *Record) string {
		switch c.Action {
		case "inspect", "resolve":
			r.Fields["exclude_time"] = "0"
			r.Fields["net_time"] = r.Fields["duration"]
		case "clean":
			t := plantInt(r, "duration") - plantInt(r, "exclude_time")
			if t <= 0 {
				return "invalid_range"
			}
			r.Fields["net_time"] = strconv.Itoa(t)
			if throughput {
				r.Fields["average"] = plantRatio(r.Quantity, t)
			} else {
				r.Fields["average"] = plantRatio(t, r.Quantity)
			}
		}
		return ""
	})
}

// Repeat observations only for unsuccessful attempts. A repeat adds to
// the actual attempt count but never to the original sample size.
func plantRetries(p Recipe) Recipe {
	p.States["reviewed"] = "补测完成"
	p.Reserved = append(p.Reserved, "reviewed")
	p.Labels["attempts"] = "含补测总次数"
	p.Labels["unresolved"] = "仍未确认数"
	return plantExtension(p, []Step{
		plantStep("counted", "followup", "reviewed", "补测未成功项", plantNumber("retry_ok", "本次补测成功数", 0, p.Steps[0].Max)),
		plantStep("reviewed", "sign", "confirmed", "归档补测结果"),
	}, func(r Record, s Step) bool { return s.Action != "followup" || plantInt(&r, "balance") > 0 }, func(_ Context, _ *Record, c Command, r *Record) string {
		if c.Action == "followup" {
			left := plantInt(r, "balance") - plantInt(r, "retry_ok")
			if left < 0 {
				return "invalid_count"
			}
			r.Fields["attempts"] = strconv.Itoa(r.Quantity + plantInt(r, "balance"))
			r.Fields["unresolved"] = strconv.Itoa(left)
		}
		return ""
	})
}
