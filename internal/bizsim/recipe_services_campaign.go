package bizsim

// Coupons and loyalty credits distinguish allocation, actual distribution
// (the original sign counter), net use, reversals and expiry. A reversal
// never increases the quantity originally issued.
func svcCampaign(p *Recipe, id string) {
	loyalty := id == "retail-loyalty-program"
	use, undo, label, back := "redeem", "void_qty", "登记核销", "撤销核销"
	if loyalty {
		use, undo, label, back = "exchange", "refund_qty", "登记兑换", "兑换退回"
	}
	svcAdd(p, nil, svcMove("claimed", "checkout", "expired", "", "结束活动并收回余额"))
	for _, state := range []string{"issued", "claimed"} {
		svcAdd(p, nil, svcMove(state, "inspect", state, "", label, svcCount(use, "本次数量", 1, 100)),
			svcMove(state, "resolve", state, "", back, svcCount(undo, "本次退回数量", 1, 100)))
	}
	p.Labels["net_used"], p.Labels["spendable"], p.Labels["reversed"] = "净使用量", "已领可用量", "累计退回"
	p.Labels["withdrawn"], p.Labels["forfeited"] = "收回未领量", "已领失效量"
	p.Labels["pool_limit"] = "单批期容量"
	if loyalty {
		p.Labels["spendable"] = "已领余额（到期冻结）"
		p.Labels["expires_at"], p.Labels["issue_scene"] = "失效时刻", "发放场景"
	}
	p.Guard = func(ctx Context, r Record, step Step) bool {
		if loyalty && (r.State == "issued" || r.State == "claimed") && step.Action != "checkout" {
			if svcN(&r, "issue_scene") != ctx.Scene.Version || ctx.Tick >= int64(svcN(&r, "expires_at")) {
				return false
			}
		}
		switch step.Action {
		case "inspect":
			return svcN(&r, "spendable") > 0
		case "resolve":
			return svcN(&r, "net_used") > 0
		}
		return true
	}
	p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
		used, distributed := svcN(n, "net_used"), svcN(n, "processed")
		switch c.Action {
		case "allocate":
			if reason := svcPool(ctx, cur, n, 250, []string{"issued"}, "round"); reason != "" {
				return reason
			}
			svcSet(n, "pool_limit", 250)
			if loyalty {
				svcSet(n, "issue_scene", ctx.Scene.Version)
				svcSet(n, "expires_at", int(ctx.Tick+SceneCycle))
			}
		case "inspect":
			used += svcN(n, use)
		case "resolve":
			used -= svcN(n, undo)
			svcSet(n, "reversed", svcN(n, "reversed")+svcN(n, undo))
		case "checkout":
			svcSet(n, "withdrawn", n.Quantity-distributed)
			svcSet(n, "forfeited", distributed-used)
			svcSet(n, "spendable", 0)
			return ""
		case "sign":
		default:
			return ""
		}
		if used < 0 || used > distributed {
			return "invalid_fields"
		}
		svcSet(n, "net_used", used)
		svcSet(n, "spendable", distributed-used)
		return ""
	}
}

// Allocate immutable, sequential ranges of fictitious catalog numbers.
// Expired and partially claimed sets never recycle a prior identifier.
func svcCollection(p *Recipe) {
	p.Labels["pool_limit"] = "单批期容量"
	p.Labels["serial_first"], p.Labels["serial_last"], p.Labels["serial_through"] = "首编号", "末编号", "已领至"
	p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
		switch c.Action {
		case "allocate":
			if reason := svcPool(ctx, cur, n, 250, []string{"issued"}, "round"); reason != "" {
				return reason
			}
			svcSet(n, "pool_limit", 250)
			last := 0
			for _, r := range ctx.Records {
				last = max(last, svcN(&r, "serial_last"))
			}
			svcSet(n, "serial_first", last+1)
			svcSet(n, "serial_last", last+n.Quantity)
		case "sign":
			svcSet(n, "serial_through", svcN(n, "serial_first")+svcN(n, "processed")-1)
		}
		return ""
	}
}

func svcAdvertising(p *Recipe, id string) {
	const seconds = 180
	p.Labels["pool_limit"] = "时段上限"
	if id == "internet-ad-inventory" {
		svcAdd(p, nil, svcMove("booked", "assign", "booked", "", "改排未投放广告位", svcChoice("period", "目标时段", "日间", "晚间")))
		p.Labels["former_period"], p.Labels["prior_delivery"] = "原时段", "原时段已投放"
		p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != "assign" || r.Fields["former_period"] == "" }
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "assign" {
				if n.Fields["period"] == cur.Fields["period"] {
					return "invalid_fields"
				}
				n.Fields["former_period"] = cur.Fields["period"]
				svcSet(n, "prior_delivery", svcN(n, "processed"))
			}
			if c.Action != "allocate" && c.Action != "assign" {
				return ""
			}
			svcSet(n, "pool_limit", 180)
			return svcPool(ctx, cur, n, 180, []string{"booked"}, "period")
		}
		return
	}

	// A media break must fit contiguously. Keep its position through
	// acceptance. A partially played segment may not be moved.
	p.Labels["start_second"], p.Labels["end_second"] = "起始秒", "结束秒"
	svcAdd(p, nil, svcMove("booked", "assign", "booked", "", "调整起播位置", svcCount("start_second", "起始秒", 1, seconds)))
	p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != "assign" || svcN(&r, "processed") == 0 }
	p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
		if c.Action != "allocate" && c.Action != "assign" {
			return ""
		}
		var occupied [seconds + 1]bool
		requested := n.Quantity
		for _, r := range ctx.Records {
			if r.ID == cur.ID || (r.State != "booked" && r.State != "delivered") || r.Fields["period"] != n.Fields["period"] {
				continue
			}
			start, end := svcN(&r, "start_second"), svcN(&r, "end_second")
			if r.FlowVersion == 0 {
				// Legacy bookings have no fixed position. Deduct unplayed
				// time without inventing a position on an existing receipt.
				requested += r.Quantity - svcN(&r, "processed")
				continue
			}
			requested += r.Quantity
			if start < 1 || end < start || end > seconds {
				return "capacity_exceeded"
			}
			for i := start; i <= end; i++ {
				occupied[i] = true
			}
		}
		if requested > seconds {
			return "capacity_exceeded"
		}
		first, last := 1, seconds
		if c.Action == "assign" {
			first = svcN(n, "start_second")
			last = first + n.Quantity - 1
			if last > seconds || first == svcN(cur, "start_second") {
				return "invalid_fields"
			}
		}
		run := 0
		for i := first; i <= last; i++ {
			if occupied[i] {
				run = 0
				continue
			}
			run++
			if run == n.Quantity {
				svcSet(n, "pool_limit", seconds)
				svcSet(n, "start_second", i-run+1)
				svcSet(n, "end_second", i)
				return ""
			}
		}
		return "capacity_exceeded"
	}
}
