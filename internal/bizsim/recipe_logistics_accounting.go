package bizsim

import "strconv"

func setFreightBalance(r *Record, part int) {
	r.Fields["part"] = strconv.Itoa(part)
	r.Fields["balance_qty"] = strconv.Itoa(r.Quantity - part)
	pct := (100*part + r.Quantity/2) / r.Quantity
	r.Fields["measured_pct"] = strconv.Itoa(pct)
	r.Fields["balance_pct"] = strconv.Itoa(100 - pct)
}

func utilityOperations(id string, p Recipe) Recipe {
	switch id {
	case "energy-thermal-generation":
		p.States["distributed"] = "待核对供出分项"
		p.Reserved = append(p.Reserved, "distributed")
		p.Labels["export_gap"] = "供出量减结算量"
		p.Steps = append(p.Steps,
			Step{From: "counted", Action: "handover", To: "distributed", Label: "分列送出和结算口径", Fields: []Field{freightNumber("settled_energy", "已结算供电量", 0, 2000)}},
			Step{From: "distributed", Action: "resolve", To: "counted", Label: "核对未结算供出量", Fields: []Field{freightNumber("unsettled", "未结算量（不含厂用）", 0, 2000)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "handover" {
				diff := freightValue(n, "balance_qty") - freightValue(n, "settled_energy")
				if diff < 0 {
					return "invalid_fields"
				}
				n.Fields["export_gap"] = strconv.Itoa(diff)
			}
			if c.Action == "resolve" && n.Fields["unsettled"] != n.Fields["export_gap"] {
				return "invalid_fields"
			}
			return ""
		})
	case "building-chiller":
		p.Labels["adjusted_cop"] = "计入辅机后系统能效比（百分数）"
		p.States["system_calc"] = "系统能效待核实"
		p.Reserved = append(p.Reserved, "system_calc")
		p.Steps = append(p.Steps,
			Step{From: "calculated", Action: "reinspect", To: "system_calc", Label: "另核含辅机的系统能效", Fields: []Field{freightNumber("aux", "同期辅机耗电量（千瓦时）", 1, 5000)}},
			Step{From: "system_calc", Action: "resolve", To: "calculated", Label: "复核系统能效后返回单机核算", Fields: []Field{freightNumber("system_check", "系统能效百分数（向下取整）", 0, 1500000)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				n.Fields["adjusted_cop"] = strconv.Itoa(100 * freightValue(n, "cooling") / (n.Quantity + freightValue(n, "aux")))
			}
			if c.Action == "resolve" && n.Fields["system_check"] != n.Fields["adjusted_cop"] {
				return "invalid_fields"
			}
			return ""
		})
	case "energy-charging-stations", "grid-meter-gaps", "energy-meter-coverage":
		return auditRecovery(p, true)
	case "building-lighting", "energy-line-inspections", "building-service-round", "utilities-pipe-surveys", "utilities-meter-installations":
		return auditRecovery(p, false)
	case "water-intake", "water-meters", "water-pumping", "building-lifts":
		return meterBreakdown(p, id)
	case "grid-line-loss", "water-balance", "water-leak-review":
		return accountDifference(p, id)
	case "grid-storage-headroom", "energy-emissions-balance":
		return positionHold(p, "冻结未用额度", "释放冻结额度")
	case "energy-battery-storage":
		return balanceMovement(p, "登记后续放电量", "登记同期回充量")
	case "building-occupancy":
		return balanceMovement(p, "补登离楼人数", "冲减重复离楼记录")
	case "utilities-wastewater-treatment", "utilities-water-supply":
		return finishBalance(p)
	case "grid-forecast-error", "energy-grid-load", "grid-feeders", "water-supply-zones", "building-airflow":
		return deviationSamples(p, id)
	case "utilities-billing-statements":
		return costAdjustment(p)
	}
	return p
}

// A supplementary report closes only the missing part. A physical inspection
// instead records which part still fails, requiring another visit or referral.
func auditRecovery(p Recipe, reports bool) Recipe {
	limit := p.Steps[0].Max
	p.Labels["unresolved"] = "仍待核对数"
	p.Labels["recovered"] = "已补核数"
	p.States["referred"] = "未核实部分已转人工"
	p.Steps = append(p.Steps, Step{From: "pending", Action: "escalate", To: "referred", Label: "移交无法核实部分", Fields: []Field{freightNumber("referral", "移交数（等于仍待核对数）", 1, limit)}})
	if reports {
		p.Steps = append(p.Steps, Step{From: "pending", Action: "followup", To: "pending", Label: "分批补报并核销", Min: 1, Max: limit})
	} else {
		p.States["failed"] = "复验仍有缺项"
		p.Reserved = append(p.Reserved, "failed")
		p.Steps = append(p.Steps,
			Step{From: "pending", Action: "exception", To: "failed", Label: "记录复验未过项", Fields: []Field{freightNumber("failed_count", "仍未通过数（不超过待核对数）", 1, limit)}},
			Step{From: "failed", Action: "assign", To: "pending", Label: "安排复访", Fields: []Field{freightChoice("revisit", "复访安排", "现场复查", "补验回执")}})
	}
	p.Guard = func(_ Context, r Record, s Step) bool {
		if r.State != "pending" {
			return true
		}
		if s.Action == "reinspect" {
			return !reports || r.Fields["unresolved"] == "" || r.Fields["unresolved"] == "0" || r.Fields["recovered"] == "0"
		}
		return r.Fields["unresolved"] != "0"
	}
	freightCheck(&p, func(_ Context, old *Record, c Command, n *Record) string {
		if old == nil {
			return ""
		}
		left := freightValue(old, "missing") - freightValue(old, "recovered")
		switch c.Action {
		case "rework":
			left = freightValue(n, "missing")
		case "followup":
			if c.Quantity > left {
				return "invalid_quantity"
			}
			left -= c.Quantity
		case "exception":
			if freightValue(n, "failed_count") > left {
				return "invalid_fields"
			}
			left = freightValue(n, "failed_count")
		case "escalate":
			if freightValue(n, "referral") != left {
				return "invalid_fields"
			}
		case "reinspect":
			left = 0
		default:
			return ""
		}
		n.Fields["unresolved"] = strconv.Itoa(left)
		n.Fields["recovered"] = strconv.Itoa(freightValue(n, "missing") - left)
		return ""
	})
	return p
}

// The two periods must add up to the observed difference. A reset is a
// different reading method, preserving both old and new register endpoints.
func meterBreakdown(p Recipe, id string) Recipe {
	p.Labels["before_change"] = "换表前增量"
	p.Labels["after_change"] = "换表后增量"
	p.Steps = append(p.Steps, Step{From: "declared", Action: "handover", To: "compared", Label: "按换表记录核算", Fields: []Field{
		freightNumber("old_open", "旧表期初", 0, 1000000), freightNumber("old_close", "旧表拆表读数", 0, 1000000),
		freightNumber("new_open", "新表起始读数", 0, 1000000), freightNumber("new_close", "新表期末", 0, 1000000)}})
	if id == "water-meters" || id == "water-intake" {
		p.States["split"] = "已核分表差额"
		p.Reserved = append(p.Reserved, "split")
		p.Labels["unmetered"] = "总表减分表"
		p.Steps = append(p.Steps,
			Step{From: "investigating", Action: "reinspect", To: "split", Label: "按两组分表复算", Fields: []Field{freightNumber("branch_a", "甲组读数增量", 0, 10000), freightNumber("branch_b", "乙组读数增量", 0, 10000)}},
			Step{From: "split", Action: "sign", To: "closed", Label: "复核总分差额", Fields: []Field{freightNumber("checked_gap", "未分配用量（应等于总表减分表）", 0, 10000)}})
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		switch c.Action {
		case "handover":
			a := freightValue(n, "old_close") - freightValue(n, "old_open")
			b := freightValue(n, "new_close") - freightValue(n, "new_open")
			if a < 0 || b < 0 || a+b > 10000 {
				return "invalid_fields"
			}
			n.Fields["before_change"], n.Fields["after_change"] = strconv.Itoa(a), strconv.Itoa(b)
			n.Fields["observed"] = strconv.Itoa(a + b)
			recordVariance(n, a+b-n.Quantity)
		case "reinspect":
			gap := freightValue(n, "observed") - freightValue(n, "branch_a") - freightValue(n, "branch_b")
			if gap < 0 {
				return "invalid_fields"
			}
			n.Fields["unmetered"] = strconv.Itoa(gap)
		case "sign":
			if n.Fields["checked_gap"] != n.Fields["unmetered"] {
				return "invalid_fields"
			}
		}
		return ""
	})
	return p
}

// Explain only the difference, not the entire metered quantity. The residual
// is explicitly unresolved until it has been assigned or sent for review.
func accountDifference(p Recipe, id string) Recipe {
	causes := []string{"表计误差", "统计时差", "待核损耗"}
	if id == "water-balance" {
		causes = []string{"冲洗用水", "厂内自用", "待核损耗"}
	}
	if id == "water-leak-review" {
		causes = []string{"未计量用水", "抄表时差", "待查漏损"}
	}
	p.States["explaining"] = "差量分解中"
	p.States["flagged"] = "差量已转查"
	p.Reserved = append(p.Reserved, "explaining")
	p.Labels["unexplained"] = "尚未归类"
	for i, label := range causes {
		p.Labels["reason_"+strconv.Itoa(i)] = label
	}
	p.Steps = append(p.Steps,
		Step{From: "counted", Action: "exception", To: "explaining", Label: "分解差额来源"},
		Step{From: "explaining", Action: "allocate", To: "explaining", Label: "登记差量分项", Min: 1, Max: p.Steps[0].Max, Fields: []Field{freightChoice("category", "差量类别", causes...)}},
		Step{From: "explaining", Action: "escalate", To: "flagged", Label: "转查未归类差量"},
		Step{From: "explaining", Action: "resolve", To: "counted", Label: "确认差量已全部分解"})
	diff := "balance_qty"
	if id == "water-balance" {
		diff = "part"
	}
	p.Guard = func(_ Context, r Record, s Step) bool {
		if s.Action == "exception" {
			return freightValue(&r, diff) > 0 && r.Fields["unexplained"] == ""
		}
		if r.State == "explaining" {
			return (s.Action == "resolve") == (r.Fields["unexplained"] == "0")
		}
		return true
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		switch c.Action {
		case "exception":
			n.Fields["unexplained"] = n.Fields[diff]
		case "allocate":
			left := freightValue(n, "unexplained") - c.Quantity
			if left < 0 {
				return "invalid_quantity"
			}
			for i, label := range causes {
				if label == n.Fields["category"] {
					key := "reason_" + strconv.Itoa(i)
					n.Fields[key] = strconv.Itoa(freightValue(n, key) + c.Quantity)
				}
			}
			n.Fields["unexplained"] = strconv.Itoa(left)
		}
		return ""
	})
	return p
}

// Frozen headroom cannot be spent or double-counted. Keep it separate from
// physical occupancy and require release or conversion before reconciliation.
func positionHold(p Recipe, hold, release string) Recipe {
	p.States["held"] = "余量已冻结"
	p.Reserved = append(p.Reserved, "held")
	p.Labels["free_qty"] = "未冻结余量"
	p.Labels["locked"] = "冻结数"
	p.Steps = append(p.Steps,
		Step{From: "counted", Action: "allocate", To: "held", Label: hold, Min: 1, Max: p.Steps[0].Max},
		Step{From: "held", Action: "cancel", To: "counted", Label: release},
		Step{From: "held", Action: "checkin", To: "counted", Label: "转为实际占用（不超过冻结数，释放余量）", Min: 1, Max: p.Steps[0].Max})
	p.Guard = func(_ Context, r Record, s Step) bool {
		return s.Action != "allocate" || freightValue(&r, "balance_qty") > 0
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		if c.Action == "allocate" {
			if c.Quantity > freightValue(n, "balance_qty") {
				return "invalid_quantity"
			}
			n.Fields["locked"] = strconv.Itoa(c.Quantity)
		}
		if c.Action == "checkin" {
			if c.Quantity > freightValue(n, "locked") {
				return "invalid_quantity"
			}
			setFreightBalance(n, freightValue(n, "part")+c.Quantity)
		}
		if c.Action == "cancel" || c.Action == "checkin" {
			n.Fields["locked"] = "0"
		}
		if n.Fields["balance_qty"] != "" {
			n.Fields["free_qty"] = strconv.Itoa(freightValue(n, "balance_qty") - freightValue(n, "locked"))
		}
		return ""
	})
	return p
}

func balanceMovement(p Recipe, increase, decrease string) Recipe {
	limit := p.Steps[0].Max
	p.Steps = append(p.Steps,
		Step{From: "counted", Action: "checkout", To: "counted", Label: increase, Min: 1, Max: limit},
		Step{From: "counted", Action: "rework", To: "counted", Label: decrease, Min: 1, Max: limit})
	p.Guard = func(_ Context, r Record, s Step) bool {
		switch s.Action {
		case "checkout":
			return freightValue(&r, "balance_qty") > 0
		case "rework":
			return freightValue(&r, "part") > 0
		}
		return true
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		part := freightValue(n, "part")
		switch c.Action {
		case "checkout":
			part += c.Quantity
		case "rework":
			part -= c.Quantity
		default:
			return ""
		}
		if part < 0 || part > n.Quantity {
			return "invalid_quantity"
		}
		setFreightBalance(n, part)
		return ""
	})
	return p
}

func finishBalance(p Recipe) Recipe {
	p.States["settling"] = "余量分批核销中"
	p.Reserved = append(p.Reserved, "settling")
	p.Steps = append(p.Steps,
		Step{From: "counted", Action: "followup", To: "settling", Label: "跟进剩余数量"},
		Step{From: "settling", Action: "stock", To: "settling", Label: "按批补记完成量", Min: 1, Max: p.Steps[0].Max},
		Step{From: "settling", Action: "resolve", To: "counted", Label: "核销完毕，返回复核"})
	p.Guard = func(_ Context, r Record, s Step) bool {
		left := freightValue(&r, "balance_qty")
		switch s.Action {
		case "stock", "followup":
			return left > 0
		case "resolve":
			return left == 0
		}
		return true
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		if c.Action == "stock" {
			if c.Quantity > freightValue(n, "balance_qty") {
				return "invalid_quantity"
			}
			setFreightBalance(n, freightValue(n, "part")+c.Quantity)
		}
		return ""
	})
	return p
}

func deviationSamples(p Recipe, id string) Recipe {
	limit := p.Steps[1].Fields[0].Max
	p.States["sampled"] = "已复测"
	p.Reserved = append(p.Reserved, "sampled")
	p.Labels["adjusted"] = "复测均值（向下取整）"
	p.Labels["adjustment"] = "均值与原始观测差"
	p.Steps = append(p.Steps,
		Step{From: "investigating", Action: "reinspect", To: "sampled", Label: "按等长时段复测", Fields: []Field{freightNumber("first", "第一时段", 0, limit), freightNumber("second", "第二时段", 0, limit)}},
		Step{From: "sampled", Action: "sign", To: "closed", Label: "核实复测均值", Fields: []Field{freightNumber("mean", "复测均值", 0, limit)}})
	if id == "grid-forecast-error" || id == "energy-grid-load" {
		p.Labels["peak"] = "最高观察值"
		p.Steps = append(p.Steps, Step{From: "sampled", Action: "escalate", To: "investigating", Label: "峰值超过预期，退回复查"})
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.Action != "escalate" || freightValue(&r, "peak") > r.Quantity
		}
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		if c.Action == "reinspect" {
			a, b := freightValue(n, "first"), freightValue(n, "second")
			mean := (a + b) / 2
			n.Fields["adjusted"] = strconv.Itoa(mean)
			n.Fields["adjustment"] = strconv.Itoa(mean - freightValue(n, "observed"))
			if id == "grid-forecast-error" || id == "energy-grid-load" {
				n.Fields["peak"] = strconv.Itoa(max(a, b))
			}
		}
		if c.Action == "sign" && n.Fields["mean"] != n.Fields["adjusted"] {
			return "invalid_fields"
		}
		return ""
	})
	return p
}

func costAdjustment(p Recipe) Recipe {
	p.States["revised"] = "已复算待确认"
	p.Reserved = append(p.Reserved, "revised")
	p.Labels["revised_total"] = "改按两档计费合计"
	p.Steps = append(p.Steps,
		Step{From: "disputed", Action: "rework", To: "revised", Label: "按两档费率复算", Fields: []Field{freightNumber("other_qty", "另档数量", 1, p.Steps[0].Max), freightNumber("other_rate", "另档单价", 1, p.Steps[0].Fields[0].Max)}},
		Step{From: "revised", Action: "sign", To: "posted", Label: "复算相符，确认"},
		Step{From: "revised", Action: "reopen", To: "disputed", Label: "仍有差额，退回核查"})
	p.Guard = func(_ Context, r Record, s Step) bool {
		return r.State != "revised" || (s.Action == "sign") == (r.Fields["revised_total"] == r.Fields["reported"])
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		if c.Action == "rework" {
			q := freightValue(n, "other_qty")
			if q > n.Quantity || n.Fields["other_rate"] == n.Fields["rate"] {
				return "invalid_fields"
			}
			n.Fields["revised_total"] = strconv.Itoa(q*freightValue(n, "other_rate") + (n.Quantity-q)*freightValue(n, "rate"))
		}
		return ""
	})
	return p
}
