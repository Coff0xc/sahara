package bizsim

import "strconv"

// The opening shortfall bounds the catch-up plan. Only actual make-up
// production reduces the amount to carry into the next shift.
func plantCatchup(p Recipe) Recipe {
	p.States["makeup"] = "缺口补产中"
	p.States["adjusted"] = "补产待核"
	p.Reserved = append(p.Reserved, "makeup", "adjusted")
	p.Labels["carry"] = "下班结转量"
	p.Labels["final_output"] = "实际总产量"
	return plantExtension(p, []Step{
		plantStep("measured", "assign", "makeup", "安排缺口补产", plantNumber("catchup", "计划补产量", 1, p.Steps[0].Max)),
		plantStep("makeup", "stock", "adjusted", "核实补产", plantNumber("made_up", "实际补产量", 0, p.Steps[0].Max)),
		plantStep("adjusted", "sign", "closed", "结转未完量"),
	}, func(r Record, s Step) bool { return s.Action != "assign" || plantInt(&r, "idle_qty") > 0 },
		func(_ Context, _ *Record, c Command, r *Record) string {
			switch c.Action {
			case "assign":
				if plantInt(r, "catchup") > plantInt(r, "idle_qty") {
					return "invalid_count"
				}
			case "stock", "sign":
				extra := plantInt(r, "made_up")
				if extra > plantInt(r, "catchup") {
					return "invalid_count"
				}
				total := plantInt(r, "used_qty") + extra
				r.Fields["final_output"] = strconv.Itoa(total)
				r.Fields["carry"] = strconv.Itoa(r.Quantity - total)
				r.Fields["utilization"] = plantRatio(total*100, r.Quantity)
			}
			return ""
		})
}

func plantLabor(p Recipe) Recipe {
	p.States["shifted"] = "工时转派待核"
	p.Reserved = append(p.Reserved, "shifted")
	p.Labels["corrective"] = "调整后纠正工时"
	p.Labels["preventive"] = "调整后预防工时"
	return plantExtension(p, []Step{
		plantStep("measured", "handover", "shifted", "将预防工时转派抢修", plantNumber("transfer_hours", "转派小时", 1, p.Steps[0].Max)),
		plantStep("shifted", "sign", "closed", "确认分摊工时"),
		plantStep("shifted", "cancel", "measured", "撤销转派"),
	}, func(r Record, s Step) bool { return s.Action != "handover" || plantInt(&r, "idle_qty") > 0 },
		func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action != "handover" && old.State != "shifted" {
				return ""
			}
			if c.Action == "cancel" {
				r.Fields["transfer_hours"] = "0"
			}
			shifted := plantInt(r, "transfer_hours")
			spare := plantInt(r, "idle_qty") - shifted
			if spare < 0 {
				return "invalid_count"
			}
			r.Fields["corrective"] = strconv.Itoa(r.Quantity - spare)
			r.Fields["preventive"] = strconv.Itoa(spare)
			return ""
		})
}

// A single relief crew can cover only one loom bank at a time. The
// reservation remains exclusive until sign-off or withdrawal.
func plantLoom(p Recipe) Recipe {
	p.States["relief"] = "替班组已预留"
	p.Reserved = append(p.Reserved, "relief")
	p.Labels["covered"] = "排班后在用台数"
	return plantExtension(p, []Step{
		plantStep("measured", "allocate", "relief", "为闲置织机安排替班", plantNumber("spare_looms", "替班台数", 1, p.Steps[0].Max)),
		plantStep("relief", "sign", "closed", "确认替班"),
		plantStep("relief", "cancel", "measured", "撤回替班"),
	}, func(r Record, s Step) bool { return s.Action != "allocate" || plantInt(&r, "idle_qty") > 0 },
		func(ctx Context, old *Record, c Command, r *Record) string {
			if c.Action == "allocate" {
				if plantInt(r, "spare_looms") > plantInt(r, "idle_qty") {
					return "invalid_count"
				}
				for _, other := range ctx.Records {
					if other.State == "relief" {
						return "capacity_exceeded"
					}
				}
			}
			if c.Action == "inspect" || c.Action == "cancel" && old.State == "relief" {
				r.Fields["spare_looms"] = "0"
			}
			if r.State == "measured" || r.State == "relief" {
				r.Fields["covered"] = strconv.Itoa(plantInt(r, "used_qty") + plantInt(r, "spare_looms"))
			}
			return ""
		})
}

func plantWeighCheck(p Recipe) Recipe {
	p.States["compared"] = "两次称重待核"
	p.States["settled"] = "复称差异已裁定"
	p.Reserved = append(p.Reserved, "compared", "settled")
	p.Labels["difference"] = "毛重差额（千克）"
	p.Labels["final_gross"] = "核准毛重（千克）"
	return plantExtension(p, []Step{
		plantStep("weighed", "reinspect", "compared", "补录复称毛重", plantNumber("second_gross", "复称毛重（千克）", 1, p.Steps[0].Max)),
		plantStep("compared", "resolve", "settled", "裁定毛重差异", plantChoice("basis", "采信读数", "初称", "复称")),
		plantStep("compared", "sign", "signed", "两次一致签认"),
		plantStep("settled", "sign", "signed", "确认结算净重"),
	}, func(r Record, s Step) bool {
		if s.From != "compared" {
			return true
		}
		return (s.Action == "sign") == (plantInt(&r, "difference") == 0)
	}, func(_ Context, _ *Record, c Command, r *Record) string {
		switch c.Action {
		case "reinspect":
			gross := plantInt(r, "second_gross")
			if gross <= plantInt(r, "tare") {
				return "invalid_count"
			}
			r.Fields["difference"] = strconv.Itoa(gross - r.Quantity)
		case "resolve", "sign":
			gross := r.Quantity
			if r.Fields["basis"] == "复称" {
				gross = plantInt(r, "second_gross")
			}
			r.Fields["final_gross"] = strconv.Itoa(gross)
			r.Fields["net"] = strconv.Itoa(gross - plantInt(r, "tare"))
		}
		return ""
	})
}
