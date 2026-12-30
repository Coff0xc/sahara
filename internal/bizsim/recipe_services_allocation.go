package bizsim

func svcResourceRules(p *Recipe, id string) {
	switch id {
	case "construction-change-orders":
		// One simulated project allows up to thirty added days per scope.
		// An accepted change stays in the plan; revision returns its hold.
		p.Labels["days_left"] = "本范围核定后剩余天数"
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action != "inspect" && c.Action != "reinspect" {
				return ""
			}
			remaining := 30 - svcN(n, "days")
			for _, r := range ctx.Records {
				if r.ID != cur.ID && r.Fields["scope"] == n.Fields["scope"] && (r.State == "assessed" || r.State == "approved") {
					remaining -= svcN(&r, "days")
				}
			}
			if remaining < 0 {
				return "capacity_exceeded"
			}
			svcSet(n, "days_left", remaining)
			return ""
		}
	case "healthcare-facility-workorders":
		// A crew remains responsible through acceptance or rework.
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "assign" {
				return svcPool(ctx, cur, n, 6, []string{"assigned", "fixed"}, "crew")
			}
			return ""
		}
	case "gov-permit-register":
		// Supplementary documents occupy a separate filing tray until
		// the existing reinspection confirms completeness.
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "inspect" && n.Fields["docs"] == "待补" {
				return svcPool(ctx, cur, n, 8, []string{"reviewed", "supplemented"}, "docs")
			}
			return ""
		}
	case "internet-content-review", "media-editorial-calendar":
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if id == "media-editorial-calendar" && c.Action == "allocate" {
				return svcPool(ctx, cur, n, 24, []string{"scheduled"}, "edition")
			}
			if id == "internet-content-review" && c.Action == "inspect" && n.Fields["decision"] == "退修" {
				return svcPool(ctx, cur, n, 16, []string{"reviewed", "revised"}, "category", "decision")
			}
			return ""
		}
	case "education-library-loans":
		// One simulated service cycle per lending period. A different
		// scene cannot expire a loan from a paused clock.
		p.Labels["return_due"], p.Labels["loan_scene"] = "到期时刻", "借阅场景"
		p.Guard = func(ctx Context, r Record, s Step) bool {
			return s.Action != "extend" || svcN(&r, "loan_scene") != ctx.Scene.Version || ctx.Tick <= int64(svcN(&r, "return_due"))
		}
		p.Check = func(ctx Context, _ *Record, c Command, n *Record) string {
			switch c.Action {
			case "checkout":
				svcSet(n, "loan_scene", ctx.Scene.Version)
				svcSet(n, "return_due", int(ctx.Tick+SceneCycle))
			case "extend":
				svcSet(n, "return_due", svcN(n, "return_due")+int(SceneCycle))
			}
			return ""
		}
	case "web3-chain-head", "web3-block-index", "web3-bridge-checkpoints":
		svcIntervals(p, id)
	case "hospitality-linen-inventory":
		// Suite sets count twice against the washer's load. Clean stock
		// still awaiting shelving no longer occupies a machine.
		p.Labels["load_units"] = "洗涤负荷"
		p.Check = func(ctx Context, _ *Record, c Command, n *Record) string {
			if c.Action != "inspect" {
				return ""
			}
			load := func(r Record) int {
				if r.Fields["room_type"] == "suite" {
					return 2 * r.Quantity
				}
				return r.Quantity
			}
			total := load(*n)
			svcSet(n, "load_units", total)
			for _, other := range ctx.Records {
				if other.State == "counted" && other.Fields["wash"] == n.Fields["wash"] {
					if n.Fields["wash"] == "单独" {
						return "capacity_exceeded"
					}
					total += load(other)
				}
			}
			if total > 48 {
				return "capacity_exceeded"
			}
			return ""
		}
	case "finance-claims-review", "payments-refunds", "payments-disputes", "payments-statements", "payments-receipts":
		svcCasework(p, id)
	case "construction-budget-lines", "education-scholarship-funds", "research-grant-ledger", "research-compute-awards", "gov-grant-plans":
		// Tranches from the same phase share an outstanding allocation.
		// Closure returns only the unused portion, never consumed units.
		limit := p.Steps[0].Max
		svcAdd(p, nil, svcMove("earmarked", "checkout", "released", "余额已收回", "结束计划并释放未使用量"))
		p.Labels["released_qty"] = "收回余额"
		if id == "research-compute-awards" {
			svcAdd(p, []string{"suspended"},
				svcMove("earmarked", "exception", "suspended", "算时冻结", "暂停使用"),
				svcMove("suspended", "resolve", "earmarked", "", "恢复算时"),
				svcMove("suspended", "checkout", "released", "", "释放未用算时"))
		} else if id == "construction-budget-lines" || id == "research-grant-ledger" {
			svcAdd(p, nil, svcMove("earmarked", "extend", "earmarked", "", "结转未用量到下期"))
			p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != "extend" || r.Fields["phase"] != "末期" }
		}
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			switch c.Action {
			case "checkout":
				svcSet(n, "released_qty", n.Quantity-svcN(n, "processed"))
			case "allocate", "extend":
				if c.Action == "extend" {
					n.Fields["phase"] = map[string]string{"首期": "中期", "中期": "末期"}[cur.Fields["phase"]]
				}
				return svcPool(ctx, cur, n, limit, []string{"earmarked", "suspended"}, "phase")
			}
			return ""
		}
	case "healthcare-imaging-queue", "healthcare-lab-turnaround", "research-observation-runs":
		svcAdd(p, nil, svcMove("running", "rework", "waiting", "", "中止计时并退回队列"))
		p.Labels["average_seconds"] = "平均每批秒数"
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "assign" {
				for _, r := range ctx.Records {
					if r.State == "running" && r.Fields["desk"] == n.Fields["desk"] {
						return "capacity_exceeded"
					}
				}
			}
			if c.Action == "checkout" {
				svcSet(n, "average_seconds", 60*svcN(n, "minutes")/n.Quantity)
			}
			return ""
		}
	case "gov-records-archive", "research-sample-archive", "research-notebook-index", "internet-search-index":
		limit := p.Steps[0].Max
		// Cataloguing can only be corrected before the first file is stored.
		svcAdd(p, nil, svcMove("indexed", "rework", "received", "", "撤回编目后重新分区"))
		switch id {
		case "gov-records-archive":
			// A discrepancy in the outstanding bundle must be cleared
			// without reclassifying or deleting its filed prefix.
			svcAdd(p, []string{"incomplete"},
				svcMove("indexed", "exception", "incomplete", "卷宗待补页", "登记缺页卷数", svcCount("incomplete", "缺页卷数", 1, 8)),
				svcMove("incomplete", "resolve", "indexed", "", "复核补齐卷数", svcCount("restored", "补齐卷数", 1, 8)))
		case "research-notebook-index":
			svcAdd(p, nil, svcMove("indexed", "assign", "indexed", "", "定位连续页段", svcCount("first_page", "起始页", 1, 99999)))
			p.Labels["last_page"] = "结束页"
		case "internet-search-index":
			svcAdd(p, []string{"gap"},
				svcMove("indexed", "exception", "gap", "索引中断", "标记断点"),
				svcMove("gap", "reopen", "indexed", "", "从断点恢复", svcCount("resume_at", "续编序号", 1, 100)))
			p.Labels["cursor"] = "应续编序号"
		}
		p.Guard = func(_ Context, r Record, s Step) bool {
			switch s.Action {
			case "rework":
				return svcN(&r, "processed") == 0 && r.Fields["first_page"] == ""
			case "assign":
				return svcN(&r, "processed") == 0 && r.Fields["first_page"] == ""
			case "exception":
				return id != "internet-search-index" || svcN(&r, "processed") > 0
			}
			return true
		}
		if id == "research-sample-archive" {
			p.Labels["stored_mib"] = "已归档容量（MiB）"
		}
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "inspect" {
				return svcPool(ctx, cur, n, limit, []string{"indexed", "gap", "incomplete"}, "series")
			}
			switch id {
			case "gov-records-archive":
				if c.Action == "exception" && svcN(n, "incomplete") > n.Quantity-svcN(n, "processed") || c.Action == "resolve" && n.Fields["restored"] != n.Fields["incomplete"] {
					return "invalid_fields"
				}
			case "internet-search-index":
				if c.Action == "exception" {
					svcSet(n, "cursor", 1+svcN(n, "processed"))
				}
				if c.Action == "reopen" && n.Fields["resume_at"] != n.Fields["cursor"] {
					return "invalid_fields"
				}
			case "research-notebook-index":
				if c.Action == "assign" {
					lo := svcN(n, "first_page")
					hi := lo + n.Quantity - 1
					for _, r := range ctx.Records {
						if r.Fields["series"] == n.Fields["series"] && svcN(&r, "last_page") >= lo && svcN(&r, "first_page") <= hi {
							return "state_conflict"
						}
					}
					svcSet(n, "last_page", hi)
				}
			}
			if c.Action == "stock" && id == "research-sample-archive" {
				svcSet(n, "stored_mib", 74*svcN(n, "processed"))
			}
			return ""
		}
	case "retail-coupon-campaign", "retail-loyalty-program":
		svcCampaign(p, id)
	case "web3-nft-collections":
		svcCollection(p)
	case "internet-ad-inventory", "media-ad-breaks":
		svcAdvertising(p, id)
	case "healthcare-equipment-cycles", "mes", "hr", "education-internship-placements", "healthcare-referral-network", "hospitality-shuttle-routes", "healthcare-bed-availability", "education-residence-capacity", "agriculture-crop-plans", "agriculture-harvest-estimate":
		// Use the business-specific capacity unit: a line, crew, route,
		// growing area or bed wing. The whole resource is
		// still subject to the engine's independently varying scene limit.
		action, key, pools := "allocate", "pool", 2
		switch id {
		case "mes":
			key = "line"
		case "hr", "education-internship-placements":
			action, key, pools = "inspect", "team", 3
		case "hospitality-shuttle-routes", "healthcare-referral-network":
			action, key = "assign", "route"

		case "healthcare-bed-availability", "education-residence-capacity":
			key = "area"

		case "agriculture-crop-plans", "agriculture-harvest-estimate":
			key = "plot"
		}
		limit := p.Capacity / pools
		p.Labels["pool_limit"] = "分组容量"
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action != action {
				return ""
			}
			svcSet(n, "pool_limit", limit)
			return svcPool(ctx, cur, n, limit, p.Reserved, key)
		}
	}
}
