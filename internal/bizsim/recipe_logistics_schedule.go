package bizsim

import "strconv"

// A move replaces the previous reservation atomically. The old interval
// remains occupied if validation fails, including after a request replay.
func reviseSlot(p Recipe, id string) Recipe {
	p.Labels["prev_lane"] = "改排前资源"
	p.Labels["prev_start"] = "改排前起点"
	p.Steps = append(p.Steps, Step{From: "booked", Action: "rework", To: "booked", Label: "改排时段或资源", Fields: p.Steps[1].Fields})
	switch id {
	case "logistics-dock-slots", "ports-berths", "transport-airport-gates":
		p.States["paused"] = "作业中断，仍占用"
		p.Reserved = append(p.Reserved, "paused")
		p.Steps = append(p.Steps,
			Step{From: "in_use", Action: "exception", To: "paused", Label: "登记占用中断", Fields: []Field{freightChoice("stop", "原因", "交接等待", "作业滞后")}},
			Step{From: "paused", Action: "resolve", To: "in_use", Label: "确认继续原时段"},
			Step{From: "paused", Action: "cancel", To: "cancelled", Label: "确认腾退占位"})
	case "logistics-driver-shifts", "ports-calls":
		p.Labels["relieved"] = "交班前班组"
		p.Steps = append(p.Steps, Step{From: "in_use", Action: "handover", To: "in_use", Label: "登记替班（接班组全时段须空闲）", Fields: p.Steps[1].Fields[:1]})
	case "rail-departure", "logistics-route-plans":
		p.States["deferred"] = "停班待重排，已让出时段"
		p.Steps = append(p.Steps,
			Step{From: "booked", Action: "exception", To: "deferred", Label: "登记本班停开", Fields: []Field{freightChoice("disruption", "停开原因", "编组未齐", "运力不足")}},
			Step{From: "deferred", Action: "reopen", To: "open", Label: "重新申请时段"})
	}
	p.Check = func(ctx Context, old *Record, c Command, n *Record) string {
		if c.Action != "assign" && c.Action != "rework" && c.Action != "handover" {
			return ""
		}
		start := freightValue(n, "start")
		finish := start + n.Quantity
		if finish > 24 {
			return "invalid_fields"
		}
		if c.Action != "assign" && old.Fields["lane"] == n.Fields["lane"] && old.Fields["start"] == n.Fields["start"] {
			return "invalid_fields"
		}
		for _, r := range ctx.Records {
			if r.ID == n.ID || r.Fields["lane"] != n.Fields["lane"] {
				continue
			}
			switch r.State {
			case "booked", "in_use", "paused":
				if start < freightValue(&r, "finish") && freightValue(&r, "start") < finish {
					return "state_conflict"
				}
			}
		}
		n.Fields["finish"] = strconv.Itoa(finish)
		if c.Action == "rework" {
			n.Fields["prev_lane"], n.Fields["prev_start"] = old.Fields["lane"], old.Fields["start"]
		}
		if c.Action == "handover" {
			n.Fields["relieved"] = old.Fields["lane"]
		}
		return ""
	}
	return p
}

func regroupTransfer(p Recipe, id string) Recipe {
	limit := p.Steps[1].Fields[0].Max
	p.Labels["prior_limit"] = "上次每批上限"
	p.Labels["left_trips"] = "剩余至少批次"
	p.Steps = append(p.Steps, Step{From: "allocated", Action: "rework", To: "allocated", Label: "重排余量批次（保留已办）", Fields: []Field{freightNumber("batch_limit", "调整后每批上限", 1, limit)}})
	if id == "rail-unload" || id == "logistics-depot-throughput" {
		p.States["stalled"] = "余量待改派"
		p.Reserved = append(p.Reserved, "stalled")
		p.Steps = append(p.Steps,
			Step{From: "allocated", Action: "exception", To: "stalled", Label: "登记运力中断"},
			Step{From: "stalled", Action: "assign", To: "allocated", Label: "改派剩余批次", Fields: []Field{freightChoice("replacement", "接替班组", "备用甲组", "备用乙组"), freightNumber("batch_limit", "接替批量上限", 1, limit)}})
	}
	freightCheck(&p, func(_ Context, old *Record, c Command, n *Record) string {
		switch c.Action {
		case "rework", "assign", "handover", "allocate":
			left := n.Quantity - freightValue(n, "processed")
			batch, trips := freightValue(n, "batch_limit"), freightValue(n, "trips")
			if batch < 1 || left > (32-trips)*batch {
				return "invalid_fields"
			}
			if c.Action == "rework" || c.Action == "assign" {
				if c.Action == "rework" && old.Fields["batch_limit"] == n.Fields["batch_limit"] {
					return "invalid_fields"
				}
				n.Fields["prior_limit"] = old.Fields["batch_limit"]
			}
			need := (left + batch - 1) / batch
			n.Fields["left_trips"] = strconv.Itoa(need)
			n.Fields["min_trips"] = strconv.Itoa(trips + need)
		}
		return ""
	})
	return p
}

// The handover ledger remains exact even when receipt review finds a
// shortage. No exception creates a second dispatch or a second receipt.
func holdTransfer(p Recipe, id string) Recipe {
	p.States["short"] = "差件待补交"
	p.Labels["outstanding"] = "仍短少"
	p.Labels["accepted"] = "实收数量"
	p.Steps = append(p.Steps,
		Step{From: "transferred", Action: "exception", To: "short", Label: "登记收货短少", Fields: []Field{freightNumber("shortage", "短少数（不超过整单）", 1, p.Steps[0].Max)}},
		Step{From: "short", Action: "followup", To: "short", Label: "补交差件", Min: 1, Max: p.Steps[0].Max},
		Step{From: "short", Action: "resolve", To: "transferred", Label: "差件补齐，重新核收"})
	// Outstanding bags stay traceable until fully reconciled. Commercial
	// returns or delivery receipts may instead record a documented shortage.
	commercial := id == "logistics-pallet-returns" || id == "maritime-delivery"
	if commercial {
		p.States["settled"] = "差件另案，按实签收"
		p.Steps = append(p.Steps, Step{From: "short", Action: "escalate", To: "settled", Label: "按实收移交未补差件", Fields: []Field{freightNumber("claim", "另案数量（须等于仍短少）", 1, p.Steps[0].Max)}})
	}
	p.Guard = func(_ Context, r Record, s Step) bool {
		if r.State == "short" {
			return (s.Action == "resolve") == (r.Fields["outstanding"] == "0")
		}
		return s.Action != "exception" || r.Fields["shortage"] == ""
	}
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		left := freightValue(n, "outstanding")
		switch c.Action {
		case "exception":
			left = freightValue(n, "shortage")
			if left > n.Quantity {
				return "invalid_fields"
			}
		case "followup":
			left -= c.Quantity
			if left < 0 {
				return "invalid_quantity"
			}
		case "escalate":
			if freightValue(n, "claim") != left {
				return "invalid_fields"
			}
		case "sign":
		default:
			return ""
		}
		n.Fields["outstanding"] = strconv.Itoa(left)
		n.Fields["accepted"] = strconv.Itoa(n.Quantity - left)
		return ""
	})
	return p
}

func delayReview(p Recipe, id string) Recipe {
	maximum := p.Steps[1].Fields[0].Max
	switch id {
	case "coldchain-doors":
		p.States["timed"] = "待核对累计开门记录"
		p.Reserved = append(p.Reserved, "timed")
		p.Labels["rest_time"] = "其余开门时长合计"
		p.Steps = append(p.Steps,
			Step{From: "explained", Action: "reinspect", To: "timed", Label: "按逐次开门记录核查累计时长", Fields: []Field{freightNumber("cycles", "开门次数（每次至少1分钟）", 1, maximum), freightNumber("longest", "最长单次分钟数", 1, maximum)}},
			Step{From: "timed", Action: "sign", To: "done", Label: "核对剩余时长", Fields: []Field{freightNumber("rest_check", "扣除最长一次后的分钟数", 0, maximum)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				others, longest := freightValue(n, "cycles")-1, freightValue(n, "longest")
				rest := freightValue(n, "minutes") - longest
				if rest < others || rest > others*longest {
					return "invalid_fields"
				}
				n.Fields["rest_time"] = strconv.Itoa(rest)
			}
			if c.Action == "sign" && n.Fields["rest_check"] != n.Fields["rest_time"] {
				return "invalid_fields"
			}
			return ""
		})
	case "ports-dwell", "rail-dwell":
		p.States["priced"] = "待复核滞留费用"
		p.Reserved = append(p.Reserved, "priced")
		p.Labels["billable"] = "计费时长（分钟）"
		p.Labels["charge"] = "模拟滞留费"
		p.Steps = append(p.Steps,
			Step{From: "explained", Action: "reinspect", To: "priced", Label: "核算超时滞留费", Fields: []Field{freightNumber("grace", "超时免计分钟", 0, maximum), freightNumber("per_hour", "每小时模拟费额（不足一小时进位）", 1, 100)}},
			Step{From: "priced", Action: "sign", To: "done", Label: "确认滞留费", Fields: []Field{freightNumber("fee", "复算费额", 0, ((maximum+59)/60)*100)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				t := max(0, freightValue(n, "overrun")-freightValue(n, "grace"))
				n.Fields["billable"] = strconv.Itoa(t)
				n.Fields["charge"] = strconv.Itoa((t + 59) / 60 * freightValue(n, "per_hour"))
			}
			if c.Action == "sign" && n.Fields["fee"] != n.Fields["charge"] {
				return "invalid_fields"
			}
			return ""
		})
	case "aviation-ground-time", "logistics-delivery-performance":
		p.Labels["net_minutes"] = "剔除交接等待后分钟数"
		p.States["revised"] = "已复核净时长"
		p.Reserved = append(p.Reserved, "revised")
		p.Steps = append(p.Steps,
			Step{From: "explained", Action: "reinspect", To: "revised", Label: "拆分交接等待时长", When: map[string]string{"delay": "等待交接"}, Fields: []Field{freightNumber("wait", "交接等待分钟数（不超过实际时长）", 1, maximum)}},
			Step{From: "revised", Action: "sign", To: "done", Label: "确认净时长", Fields: []Field{freightNumber("net_check", "净时长（分钟）", 0, maximum)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				net := freightValue(n, "minutes") - freightValue(n, "wait")
				if net < 0 {
					return "invalid_fields"
				}
				n.Fields["net_minutes"] = strconv.Itoa(net)
			}
			if c.Action == "sign" && n.Fields["net_minutes"] != n.Fields["net_check"] {
				return "invalid_fields"
			}
			return ""
		})
	}
	return p
}

func thermalReview(p Recipe, id string) Recipe {
	if id == "coldchain-crossdock" {
		p.States["segregated"] = "待分区移交"
		p.Reserved = append(p.Reserved, "segregated")
		p.Labels["other_boxes"] = "余下隔离箱数"
		p.Steps = append(p.Steps,
			Step{From: "held", Action: "allocate", To: "segregated", Label: "分离退回复核箱", Fields: []Field{freightNumber("return_boxes", "转退货复核箱数", 1, 120)}},
			Step{From: "segregated", Action: "sign", To: "reviewed", Label: "确认其余箱已隔离", Fields: []Field{freightNumber("isolated_boxes", "隔离箱数（整批减退回数）", 0, 120)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "allocate" {
				left := n.Quantity - freightValue(n, "return_boxes")
				if left < 0 {
					return "invalid_fields"
				}
				n.Fields["other_boxes"] = strconv.Itoa(left)
			}
			if c.Action == "sign" && n.Fields["isolated_boxes"] != n.Fields["other_boxes"] {
				return "invalid_fields"
			}
			return ""
		})
	} else {
		p.Labels["out_count"] = "区间外记录总数"
		p.States["quantified"] = "偏离记录已分组"
		p.Reserved = append(p.Reserved, "quantified")
		p.Steps = append(p.Steps,
			Step{From: "held", Action: "reinspect", To: "quantified", Label: "按原温区复核偏离次数", Fields: []Field{freightNumber("below", "低于下限次数", 0, 120), freightNumber("above", "高于上限次数", 0, 120)}},
			Step{From: "quantified", Action: "handover", To: "reviewed", Label: "移交温度异常记录"})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				lo, hi := 2, 8
				if n.Fields["band"] == "15至25" {
					lo, hi = 15, 25
				}
				below, above := freightValue(n, "below"), freightValue(n, "above")
				if below+above > n.Quantity || (below > 0) != (freightValue(n, "low") < lo) || (above > 0) != (freightValue(n, "high") > hi) {
					return "invalid_fields"
				}
				n.Fields["out_count"] = strconv.Itoa(below + above)
			}
			return ""
		})
	}
	return p
}
