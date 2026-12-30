package bizsim

func svcMerchandise(p *Recipe, id string) {
	switch id {
	case "retail-stock-movement", "wms":
		svcAdd(p, []string{"discrepancy"},
			svcMove("held", "exception", "discrepancy", "出库暂停", "登记实存短缺", svcCount("short", "缺货件数", 1, 60)),
			svcMove("discrepancy", "resolve", "held", "", "补齐并复点余货", svcCount("recount", "余货实点件数", 1, 60)))
		p.Labels["usable"] = "实存可发件数"
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			outstanding := n.Quantity - svcN(n, "processed")
			switch c.Action {
			case "allocate":
				if reason := svcPool(ctx, cur, n, 60, []string{"held", "discrepancy"}, "sku", "zone"); reason != "" {
					return reason
				}
				svcSet(n, "usable", outstanding)
			case "ship":
				svcSet(n, "usable", outstanding)
			case "exception":
				if svcN(n, "short") > outstanding {
					return "invalid_fields"
				}
				svcSet(n, "usable", outstanding-svcN(n, "short"))
			case "resolve":
				if svcN(n, "recount") != outstanding {
					return "invalid_fields"
				}
				svcSet(n, "usable", outstanding)
			}
			return ""
		}
	case "retail-pickup-orders":
		svcAdd(p, []string{"repick"},
			svcMove("picked", "exception", "repick", "待补拣", "登记缺件", svcCount("short", "待补件数", 1, 20)),
			svcMove("repick", "rework", "picked", "", "补拣并重新复核", svcCount("replaced", "补拣件数", 1, 20)),
			svcMove("repick", "cancel", "cancelled", "", "缺货退架"))
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "allocate" {
				return svcPool(ctx, cur, n, 40, []string{"picked", "ready", "repick"}, "zone")
			}
			if svcN(n, "short") > n.Quantity || c.Action == "rework" && n.Fields["short"] != n.Fields["replaced"] {
				return "invalid_fields"
			}
			return ""
		}
	case "retail-returns-desk":
		svcAdd(p, nil, svcIf(svcMove("checked", "reinspect", "checked", "", "复验待鉴别商品", svcChoice("finding", "鉴别结论", "完整", "包装破损")), "condition", "待鉴别"))
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				n.Fields["condition"] = n.Fields["finding"]
			}
			return ""
		}
	case "retail-pos-checkouts":
		svcAdd(p, []string{"counting"},
			svcMove("counted", "exception", "counting", "待复点", "登记交班小票差异", svcCount("actual", "交班实点张数", 0, 500)),
			svcMove("counting", "resolve", "counted", "", "核销差异", svcCount("change", "小票增减数", -500, 500)))
		p.Labels["receipt_delta"] = "小票差额"
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			switch c.Action {
			case "assign":
				return svcPool(ctx, cur, n, 4, []string{"open", "counted", "counting"}, "shift")
			case "exception":
				delta := svcN(n, "actual") - svcN(n, "receipts")
				if delta == 0 {
					return "invalid_fields"
				}
				svcSet(n, "receipt_delta", delta)
			case "resolve":
				if n.Fields["change"] != n.Fields["receipt_delta"] {
					return "invalid_fields"
				}
				n.Fields["receipts"] = n.Fields["actual"]
				svcSet(n, "receipt_delta", 0)
			}
			return ""
		}
	case "agriculture-grain-storage", "agriculture-seed-inventory":
		field := svcChoice("bin", "目标仓区", "一仓", "二仓", "三仓")
		svcAdd(p, nil, svcMove("stored", "handover", "stored", "", "移仓剩余库存", field))
		p.Labels["previous_bin"] = "原仓区"
		if id == "agriculture-seed-inventory" {
			p.Labels["kg"] = "库存重量（千克）"
			svcAdd(p, []string{"counting"},
				svcMove("stored", "exception", "counting", "盘重待核", "登记实点重量", svcCount("weighed", "实点千克", 0, 1200)),
				svcMove("counting", "resolve", "stored", "", "复核重量差异", svcCount("kg_change", "重量更正（千克）", -1200, 1200)))
			p.Labels["kg_delta"] = "尚差千克"
		} else {
			// A split grain release ties up the reserved tonnage in the
			// same bin. Only the uncommitted portion can be withdrawn.
			svcAdd(p, nil, svcMove("stored", "allocate", "stored", "", "预留出仓吨位", svcCount("earmark", "本次预留吨数", 1, 60)),
				svcMove("stored", "resolve", "stored", "", "解除预留", svcCount("unhold", "解除吨数", 1, 60)))
			p.Labels["held_tons"], p.Labels["free_tons"] = "已预留吨数", "可直接出仓吨数"
			p.Guard = func(_ Context, r Record, s Step) bool {
				if r.State != "stored" {
					return true
				}
				switch s.Action {
				case "ship", "allocate":
					return svcN(&r, "free_tons") > 0
				case "resolve":
					return svcN(&r, "held_tons") > 0
				case "handover":
					return svcN(&r, "held_tons") == 0
				}
				return true
			}
		}
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "handover" {
				if n.Fields["bin"] == cur.Fields["bin"] {
					return "invalid_fields"
				}
				n.Fields["previous_bin"] = cur.Fields["bin"]
			}
			if n.Fields["bin"] == "" {
				return ""
			}
			remaining := n.Quantity - svcN(n, "processed")
			if id == "agriculture-seed-inventory" {
				svcSet(n, "kg", 20*remaining)
				if c.Action == "exception" {
					delta := svcN(n, "kg") - svcN(n, "weighed")
					if delta == 0 {
						return "invalid_fields"
					}
					svcSet(n, "kg_delta", delta)
				}
				if c.Action == "resolve" {
					if n.Fields["kg_change"] != n.Fields["kg_delta"] {
						return "invalid_fields"
					}
					svcSet(n, "kg_delta", 0)
				}
			} else {
				held := svcN(n, "held_tons")
				if c.Action == "allocate" {
					held += svcN(n, "earmark")
				}
				if c.Action == "resolve" {
					held -= svcN(n, "unhold")
				}
				if held < 0 || held > remaining {
					return "invalid_quantity"
				}
				svcSet(n, "held_tons", held)
				svcSet(n, "free_tons", remaining-held)
			}
			if c.Action == "stock" || c.Action == "handover" {
				return svcPool(ctx, cur, n, 60, []string{"stored", "counting"}, "bin")
			}
			return ""
		}
	case "agriculture-traceability-lots":
		svcAdd(p, []string{"unlabelled"},
			svcMove("verified", "exception", "unlabelled", "余箱待补签", "隔离缺签余箱", svcCount("missing", "缺签箱数", 1, 60)),
			svcMove("unlabelled", "reinspect", "verified", "", "复核补签", svcCount("labels", "补签箱数", 1, 60)))
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "exception" && svcN(n, "missing") > n.Quantity-svcN(n, "processed") || c.Action == "reinspect" && n.Fields["labels"] != n.Fields["missing"] {
				return "invalid_fields"
			}
			return ""
		}
	}
}
