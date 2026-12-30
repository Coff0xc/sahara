package bizsim

import "strconv"

func supplyOperations(id string, p Recipe) Recipe {
	switch id {
	case "supply-demand":
		p.States["offsetting"] = "在途物料抵扣中"
		p.Reserved = append(p.Reserved, "offsetting")
		p.Labels["incoming"] = "已确认在途件数"
		p.Steps = append(p.Steps,
			Step{From: "calculated", Action: "allocate", To: "offsetting", Label: "抵扣已落实的在途件数", Min: 1, Max: 120},
			Step{From: "offsetting", Action: "resolve", To: "calculated", Label: "按剩余缺口重算采购量"})
		p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != "allocate" || freightValue(&r, "net") > 0 }
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			switch c.Action {
			case "allocate":
				if c.Quantity > freightValue(n, "net") {
					return "invalid_quantity"
				}
				n.Fields["incoming"] = strconv.Itoa(freightValue(n, "incoming") + c.Quantity)
			case "resolve":
				n.Fields["net"] = strconv.Itoa(n.Quantity - freightValue(n, "on_hand") - freightValue(n, "incoming"))
			}
			return ""
		})
	case "supply-returns":
		p.States["rechecking"] = "隔离件复检中"
		p.Reserved = append(p.Reserved, "rechecking")
		p.Steps = append(p.Steps,
			Step{From: "sorted", Action: "reinspect", To: "rechecking", Label: "登记隔离件复检通过数", When: map[string]string{"has_hold": "是"}, Fields: []Field{freightNumber("cleared", "可转入归库的件数", 1, 120)}},
			Step{From: "rechecking", Action: "resolve", To: "sorted", Label: "重新划分归库与隔离数量"})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			left := freightValue(n, "isolated") - freightValue(n, "cleared")
			if c.Action == "reinspect" && left < 0 {
				return "invalid_fields"
			}
			if c.Action == "resolve" {
				n.Fields["isolated"] = strconv.Itoa(left)
				n.Fields["restock"] = strconv.Itoa(n.Quantity - left)
				if left == 0 {
					n.Fields["has_hold"] = "否"
				}
			}
			return ""
		})
	case "supply-allocation", "supply-replenishment":
		// Reported on-hand stock is a shared snapshot, not a fresh allowance
		// for each claimant. Already shipped quantities no longer block it.
		p.Labels["lock_qty"] = "同区其他单已锁件数"
		p.Labels["stock_count"] = "区内现存件数（含其他单未发锁定量）"
		p.Steps[1].Fields[0].Label = p.Labels["stock_count"]
		freightCheck(&p, func(ctx Context, _ *Record, c Command, next *Record) string {
			if c.Action != "allocate" || next.FlowVersion == 0 {
				return ""
			}
			held := 0
			for _, r := range ctx.Records {
				if r.ID == next.ID || r.Fields["zone"] != next.Fields["zone"] || r.Fields["sku"] != next.Fields["sku"] {
					continue
				}
				switch r.State {
				case "allocated", "verified", "reserved":
					held += r.Quantity - freightValue(&r, "processed")
				}
			}
			free := freightValue(next, "stock_count") - held - next.Quantity
			if free < 0 {
				return "capacity_exceeded"
			}
			next.Fields["lock_qty"] = strconv.Itoa(held)
			next.Fields["free_stock"] = strconv.Itoa(free)
			return ""
		})
	case "supply-stock":
		p.States["discrepancy"] = "盘差待处理"
		p.Reserved = append(p.Reserved, "discrepancy")
		p.Labels["difference"] = "实盘减账面"
		p.Steps = append(p.Steps,
			Step{From: "calculated", Action: "exception", To: "discrepancy", Label: "登记盘点差异", Fields: []Field{freightNumber("physical", "实盘件数（与期末结存不同）", 0, 480)}},
			Step{From: "discrepancy", Action: "resolve", To: "calculated", Label: "按复盘数重算结存", Fields: []Field{freightChoice("cause", "盘差原因", "损耗", "重复记账", "漏记收货"), freightNumber("recount", "复盘件数（须与实盘一致）", 0, 480)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			switch c.Action {
			case "exception":
				delta := freightValue(n, "physical") - freightValue(n, "net")
				if delta == 0 {
					return "invalid_fields"
				}
				n.Fields["difference"] = strconv.Itoa(delta)
			case "resolve":
				delta := freightValue(n, "difference")
				if n.Fields["recount"] != n.Fields["physical"] || delta > 0 && n.Fields["cause"] == "损耗" || delta < 0 && n.Fields["cause"] == "漏记收货" {
					return "invalid_fields"
				}
				n.Fields["net"] = n.Fields["recount"]
			}
			return ""
		})
	case "supply-dispatch":
		p.States["delayed"] = "余货配送暂停"
		p.States["returned"] = "余货已退回"
		p.Reserved = append(p.Reserved, "delayed")
		p.Labels["returned"] = "退回件数"
		p.Steps = append(p.Steps,
			Step{From: "dispatched", Action: "exception", To: "delayed", Label: "暂停剩余配送", Fields: []Field{freightChoice("problem", "中止原因", "收货点关闭", "余货破损")}},
			Step{From: "delayed", Action: "reopen", To: "dispatched", Label: "收货点恢复接货", When: map[string]string{"problem": "收货点关闭"}},
			Step{From: "delayed", Action: "resolve", To: "returned", Label: "退回全部未签收货件", Fields: []Field{freightNumber("return_qty", "退回数量（整单减累计签收）", 1, 120)}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "resolve" {
				if freightValue(n, "return_qty")+freightValue(n, "processed") != n.Quantity {
					return "invalid_fields"
				}
				n.Fields["returned"] = n.Fields["return_qty"]
			}
			return ""
		})
	}
	return p
}
