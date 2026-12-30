package bizsim

// The shared pool limits outstanding allocations. Specific activities
// may reserve an additional exclusive resource or move an existing hold.
func svcGroupedWork(p *Recipe, id string) {
	action, key, pools := "allocate", "pool", 2
	switch id {
	case "agriculture-crop-plans", "agriculture-harvest-estimate":
		key = "plot"
		svcYield(p, id)
	case "hr", "education-internship-placements":
		action, key, pools = "inspect", "team", 3
		svcPlacement(p, id)
	case "healthcare-bed-availability", "education-residence-capacity":
		key = "area"
		if id == "education-residence-capacity" {
			svcTransfer(p, "occupied", "assign", key, "在住换区", "东区", "西区")
		} else {
			svcAdd(p, []string{"isolated"},
				svcMove("dirty", "exception", "isolated", "清洁批待复核", "隔离未通过的床位", svcCount("blocked", "隔离床数", 1, 20)),
				svcMove("isolated", "resolve", "dirty", "", "复核并返回待清洁批", svcCount("restored", "复核床数", 1, 20)))
			p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
				if c.Action == "exception" && svcN(n, "blocked") > n.Quantity-svcN(n, "processed") || c.Action == "resolve" && n.Fields["restored"] != n.Fields["blocked"] {
					return "invalid_fields"
				}
				return ""
			}
		}
	case "hospitality-shuttle-routes", "healthcare-referral-network":
		action, key = "assign", "route"
		if id == "hospitality-shuttle-routes" {
			svcTransfer(p, "assigned", "handover", key, "发车前改线", "东线", "西线")
		} else {
			svcAdd(p, []string{"tracing"},
				svcMove("sent", "exception", "tracing", "回联待追补", "登记缺失回联", svcCount("missing", "缺联份数", 1, 14)),
				svcMove("tracing", "resolve", "sent", "", "补齐剩余回联", svcCount("receipts", "本次补联", 1, 14)),
				svcMove("tracing", "followup", "tracing", "", "分批追补回联", svcCount("receipts", "本次补联", 1, 14)))
			p.Labels["missing_left"] = "仍缺回联"
			p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
				outstanding := n.Quantity - svcN(n, "processed")
				switch c.Action {
				case "exception":
					if svcN(n, "missing") > outstanding {
						return "invalid_fields"
					}
					svcSet(n, "missing_left", svcN(n, "missing"))
				case "resolve", "followup":
					left := svcN(n, "missing_left") - svcN(n, "receipts")
					if left < 0 || (left == 0) != (c.Action == "resolve") {
						return "invalid_fields"
					}
					svcSet(n, "missing_left", left)

				}
				return ""
			}
			p.Guard = func(_ Context, r Record, s Step) bool {
				return s.Action != "followup" || svcN(&r, "missing_left") > 1
			}
		}
	case "mes":
		key = "line"
		p.Guard = func(ctx Context, r Record, s Step) bool {
			return s.Action != "depart" || !svcBusy(ctx, r, "line", "running")
		}
	case "healthcare-equipment-cycles":
		svcAdd(p, []string{"paused"},
			svcMove("allocated", "exception", "paused", "设备组停用", "暂停本组设备"),
			svcMove("paused", "resolve", "allocated", "", "恢复本组设备"))
		p.Guard = func(ctx Context, r Record, s Step) bool {
			return r.State != "allocated" || !svcBusy(ctx, r, "pool", "paused")
		}
	}
	check := p.Check
	limit := p.Capacity / pools
	p.Labels["pool_limit"] = "分组容量"
	p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
		if check != nil {
			if code := check(ctx, cur, c, n); code != "" {
				return code
			}
		}
		if c.Action == action || cur != nil && cur.Fields[key] != n.Fields[key] {
			svcSet(n, "pool_limit", limit)
			return svcPool(ctx, cur, n, limit, p.Reserved, key)
		}
		return ""
	}
}

func svcBusy(ctx Context, r Record, key, state string) bool {
	for _, other := range ctx.Records {
		if other.State == state && other.Fields[key] == r.Fields[key] && other.ID != r.ID {
			return true
		}
	}
	return false
}

func svcTransfer(p *Recipe, state, action, key, label, a, b string) {
	svcAdd(p, nil, svcMove(state, action, state, "", label, svcChoice(key, "改至", a, b)))
	p.Labels["previous_"+key] = "调整前分组"
	p.Check = func(_ Context, cur *Record, c Command, n *Record) string {
		if c.Action == action {
			if n.Fields[key] == cur.Fields[key] {
				return "invalid_fields"
			}
			n.Fields["previous_"+key] = cur.Fields[key]
		}
		return ""
	}
}

func svcYield(p *Recipe, id string) {
	if id == "agriculture-crop-plans" {
		svcAdd(p, nil, svcMove("allocated", "assign", "allocated", "", "登记实种面积", svcCount("planted_ha", "实种公顷", 1, 30)))
		p.Labels["fallow_ha"] = "休耕公顷"
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			planted := svcN(n, "planted_ha")
			if c.Action == "assign" {
				if planted > n.Quantity {
					return "invalid_fields"
				}
				svcSet(n, "fallow_ha", n.Quantity-planted)
			}
			if c.Action == "inspect" && planted > 0 {
				svcSet(n, "estimate_kg", planted*svcN(n, "yield_kg"))
			}
			return ""
		}
		return
	}
	// A repeated field survey replaces the sample, never weighting it twice.
	svcAdd(p, nil, svcMove("estimated", "reinspect", "estimated", "", "按抽样区修正估算",
		svcCount("sample_ha", "抽样公顷", 1, 30), svcChoice("sample_yield", "样区每公顷千克数", "4500", "5500", "6000")))
	p.Labels["forecast_delta"] = "较初估变化（千克）"
	p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
		if c.Action == "reinspect" {
			area, rate := svcN(n, "sample_ha"), svcN(n, "yield_kg")
			if area > n.Quantity {
				return "invalid_fields"
			}
			delta := area * (svcN(n, "sample_yield") - rate)
			svcSet(n, "forecast_delta", delta)
			svcSet(n, "estimate_kg", n.Quantity*rate+delta)
		}
		return ""
	}
}

func svcPlacement(p *Recipe, id string) {
	if id == "hr" {
		svcAdd(p, nil, svcMove("open", "checkout", "closed", "停止招聘", "保留已到岗并收回空缺"))
		p.Labels["vacancies_returned"] = "收回空缺"
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "checkout" {
				svcSet(n, "vacancies_returned", n.Quantity-svcN(n, "processed"))
			}
			return ""
		}
		return
	}
	svcAdd(p, nil, svcMove("verified", "assign", "verified", "", "预留专属带教组", svcChoice("mentor", "带教组", "甲组", "乙组")))
	p.Check = func(ctx Context, _ *Record, c Command, n *Record) string {
		if c.Action == "assign" && (svcBusy(ctx, *n, "mentor", "verified") || svcBusy(ctx, *n, "mentor", "open")) {
			return "capacity_exceeded"
		}
		return ""
	}
}
