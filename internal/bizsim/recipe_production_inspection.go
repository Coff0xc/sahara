package bizsim

import "strconv"

// A second repair pass can only process failures left by the first.
// A busy bench is released on reinspection, even when that check fails.
func plantBench(p Recipe, benches int) Recipe {
	p.Labels["repair_count"] = "返修轮次"
	p.Labels["repair_qty"] = "本轮返修数"
	p.Labels["restored"] = "累计修复数"
	p.Labels["quarantine"] = "整批隔离数量"
	return plantExtension(p, []Step{
		plantGate("rechecked", "rework", "repaired", "返修复检余件", "不合格"),
	}, func(r Record, s Step) bool {
		return s.From != "rechecked" || s.Action != "rework" || plantInt(&r, "repair_count") < 2
	}, func(ctx Context, old *Record, c Command, r *Record) string {
		switch c.Action {
		case "rework":
			free := benches
			for _, other := range ctx.Records {
				if other.State == "repaired" {
					free--
				}
			}
			if free <= 0 {
				return "capacity_exceeded"
			}
			n := plantInt(old, "defects")
			if old.State == "rechecked" {
				n = plantInt(old, "residual")
			}
			if n <= 0 {
				return "invalid_count"
			}
			r.Fields["repair_count"] = strconv.Itoa(plantInt(old, "repair_count") + 1)
			r.Fields["repair_qty"] = strconv.Itoa(n)
		case "reinspect":
			if plantInt(r, "residual") > plantInt(old, "repair_qty") {
				return "invalid_count"
			}
			r.Fields["restored"] = strconv.Itoa(plantInt(r, "defects") - plantInt(r, "residual"))
		case "exception":
			r.Fields["quarantine"] = strconv.Itoa(r.Quantity)
		}
		return ""
	})
}

// Individual pieces may be sorted out. This does not authorize partial
// release on whole-lot certification or on vehicle checks.
func plantSort(p Recipe) Recipe {
	p.States["segregated"] = "不良品已分拣"
	p.States["salvaged"] = "仅合格品入库"
	p.Reserved = append(p.Reserved, "segregated")
	p.Labels["salvaged_qty"] = "合格品入库数"
	p.Labels["scrap_qty"] = "报废数"
	return plantExtension(p, []Step{
		plantGate("checked", "allocate", "segregated", "分拣不良品", "不合格"),
		plantGate("rechecked", "allocate", "segregated", "分拣未修复件", "不合格"),
		plantStep("segregated", "stock", "salvaged", "核销报废并入库", plantNumber("accepted_qty", "实收合格数量", 1, p.Steps[0].Max)),
		plantStep("segregated", "exception", "isolated", "差异整批隔离"),
	}, func(r Record, s Step) bool { return s.Action != "allocate" || plantInt(&r, "accepted") > 0 },
		func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "stock" {
				accepted := plantInt(r, "accepted")
				if accepted != plantInt(r, "accepted_qty") {
					return "invalid_count"
				}
				r.Fields["salvaged_qty"] = strconv.Itoa(accepted)
				r.Fields["scrap_qty"] = strconv.Itoa(r.Quantity - accepted)
			}
			return ""
		})
}

func plantSamples(p Recipe) Recipe {
	p.States["filtered"] = "疑点已剔除"
	p.States["archived"] = "有效样本已归档"
	p.Reserved = append(p.Reserved, "filtered")
	p.Labels["excluded"] = "剔除点数"
	return plantExtension(p, []Step{
		plantGate("checked", "clean", "filtered", "剔除疑点", "不合格"),
		plantStep("filtered", "sign", "archived", "归档有效样本"),
		plantStep("filtered", "reopen", "pending", "恢复原样本重新核对"),
	}, func(r Record, s Step) bool { return s.Action != "clean" || plantInt(&r, "accepted") > 0 },
		func(_ Context, _ *Record, c Command, r *Record) string {
			switch c.Action {
			case "clean":
				r.Fields["excluded"] = r.Fields["defects"]
			case "reopen":
				r.Fields["excluded"] = "0"
			}
			return ""
		})
}

// A dimensional dispute requires an independent measurement. The
// disputed sample is still blocked while the second count is pending.
func plantRemeasure(p Recipe) Recipe {
	p.States["contested"] = "待独立复测"
	p.Reserved = append(p.Reserved, "contested")
	p.Labels["previous_count"] = "原检不合格数"
	p.Labels["difference"] = "两次检验差额"
	return plantExtension(p, []Step{
		plantStep("checked", "reopen", "contested", "申请独立复测", plantChoice("basis", "复测依据", "基准偏移", "重复读数", "样本混批")),
		plantStep("contested", "inspect", "checked", "登记复测不合格数", p.Steps[1].Fields...),
		plantStep("contested", "exception", "isolated", "无法核实并隔离"),
	}, func(r Record, s Step) bool { return s.Action != "reopen" || r.Fields["basis"] == "" },
		func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "reopen" {
				r.Fields["previous_count"] = old.Fields["defects"]
			}
			if old.State == "contested" && c.Action == "inspect" {
				r.Fields["difference"] = strconv.Itoa(plantInt(r, "defects") - plantInt(old, "previous_count"))
			}
			return ""
		})
}

// Correcting a time series excludes only missing points. A usable range
// must still have enough observations to support the extrema and last value.
func plantSampleWindow(p Recipe) Recipe {
	p.States["filtered"] = "缺测点已扣除"
	p.Reserved = append(p.Reserved, "filtered")
	p.Labels["valid_points"] = "有效点数"
	return plantExtension(p, []Step{
		plantStep("held", "clean", "filtered", "扣除缺测点", plantNumber("missing_points", "缺测点数", 1, p.Steps[0].Max-1)),
		plantStep("filtered", "reinspect", "review", "复核有效读数", p.Steps[1].Fields...),
	}, func(r Record, s Step) bool {
		return s.Action != "clean" || r.Quantity > 1 && r.Fields["missing_points"] == ""
	},
		func(_ Context, _ *Record, c Command, r *Record) string {
			n := r.Quantity - plantInt(r, "missing_points")
			if n < 1 {
				return "invalid_count"
			}
			r.Fields["valid_points"] = strconv.Itoa(n)
			if c.Action == "reinspect" {
				lo, hi, v := plantInt(r, "low"), plantInt(r, "high"), plantInt(r, "latest")
				if n == 1 && lo != hi || n == 2 && v != lo && v != hi {
					return "invalid_range"
				}
			}
			return ""
		})
}
