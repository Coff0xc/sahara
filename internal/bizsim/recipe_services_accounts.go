package bizsim

import "strconv"

// These recipes only reconcile fictitious control totals. They accept no
// account, payment instruction, destination or personal identifier.
func serviceAccounts(info ResourceInfo) Recipe {
	switch info.ID {
	case "finance-branch-queues":
		return svcBooking("网点排号批", "号", 5, "登记排号", "窗口叫号", "办结离窗")
	case "finance-clearing-batches", "payments-settlement", "finance-treasury-balance":
		return svcBalance(info.Name + "校验批")
	case "finance-reconciliation":
		return svcReview("对账明细批", "行", "导入模拟行数", "核对明细", "未匹配行数", "核销差异", "封存对账结果", 100)
	case "payments-reconciliation":
		return svcReview("延迟回执批", "行", "登记延迟明细", "比对回执", "缺失回执行数", "补齐迟到回执", "签认核对结果", 80)
	case "finance-audit-sampling", "payments-reviews":
		p := svcPlan(info.Name+"样本框", "行", 400, 100,
			svcStart("pending", "待抽取", "登记总体行数"),
			svcMove("pending", "allocate", "sampled", "已抽样", "确定抽样量", svcCount("sample", "抽样行数", 1, 100)),
			svcMove("sampled", "inspect", "reviewed", "复核完毕", "登记样本异常", svcCount("exceptions", "异常行数", 0, 100)),
			svcMove("reviewed", "sign", "closed", "已归档", "归档抽查记录"))
		p.Labels["passed"] = "样本相符行数"
		p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
			n, _ := strconv.Atoi(next.Fields["sample"])
			issues, _ := strconv.Atoi(next.Fields["exceptions"])
			if issues > n || n > next.Quantity {
				return "invalid_fields"
			}
			if c.Action == "inspect" {
				next.Fields["passed"] = strconv.Itoa(n - issues)
			}
			return ""
		}
		return p
	case "finance-insurance-reserves":
		return svcSplit(svcPlan("模拟准备金台账", "件", 120, 30,
			svcStart("pending", "待清点", "登记案件总量"),
			svcMove("pending", "inspect", "counted", "已清点", "核对结案数", svcCount("closed_cases", "结案数", 0, 30)),
			svcMove("counted", "sign", "recorded", "已归档", "记录未结案基数")), "closed_cases", "open_cases", "未结案数")
	case "finance-claims-review", "payments-disputes", "payments-refunds":
		return svcPlan(info.Name+"材料批", "件", 60, 20,
			svcStart("received", "待审阅", "接收虚构材料"),
			svcMove("received", "assign", "assigned", "待复核", "分派复核组", svcChoice("desk", "复核组", "甲组", "乙组")),
			svcMove("assigned", "exception", "incomplete", "待补充", "登记缺件", svcChoice("missing", "缺件类别", "回执", "摘要", "对照表")),
			svcMove("incomplete", "resolve", "assigned", "待复核", "补录材料"),
			svcMove("assigned", "inspect", "reviewed", "复核完毕", "记录核对意见", svcChoice("finding", "复核意见", "材料齐备", "留存差异")),
			svcMove("reviewed", "followup", "closed", "记录已封存", "登记回访结果", svcChoice("feedback", "回访状态", "已确认", "未应答")))
	case "payments-statements", "payments-receipts":
		return svcPlan(info.Name+"演练批", "份", 200, 50,
			svcStart("planned", "待生成", "登记份数"),
			svcMove("planned", "inspect", "verified", "模板已核", "核对模拟模板", svcChoice("format", "汇总粒度", "逐笔", "日汇总")),
			svcPart("verified", "handover", "delivered", "已交付", "登记模拟交付", 50),
			svcMove("delivered", "sign", "closed", "已签收", "核对签收数"))
	case "payments-routing":
		p := svcPlan("结算分区行批", "行", 400, 100,
			svcStart("pending", "待分区", "登记行批"),
			svcMove("pending", "allocate", "partitioned", "已分区", "均分记录", svcChoice("partitions", "分区数", "1", "2", "4", "8")),
			svcMove("partitioned", "inspect", "verified", "已校验", "复核分区行数"))
		p.Labels["rows_per_partition"] = "每分区行数"
		p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "allocate" {
				parts, _ := strconv.Atoi(c.Fields["partitions"])
				if next.Quantity%parts != 0 {
					return "invalid_quantity"
				}
				next.Fields["rows_per_partition"] = strconv.Itoa(next.Quantity / parts)
			}
			return ""
		}
		return p
	case "payments-fees":
		p := svcPlan("模拟费用汇总批", "份", 400, 100,
			svcStart("pending", "待汇总", "登记样本份数"),
			svcMove("pending", "inspect", "calculated", "已试算", "选择样本面额", svcChoice("face", "每份模拟单位", "500", "1000", "1500")),
			svcMove("calculated", "sign", "closed", "试算完毕", "核对净额"))
		p.Labels = map[string]string{"gross": "总量", "fee": "模拟费用", "net": "净量"}
		p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				face, _ := strconv.Atoi(c.Fields["face"])
				gross := next.Quantity * face
				next.Fields["gross"] = strconv.Itoa(gross)
				next.Fields["fee"] = strconv.Itoa(gross / 500)
				next.Fields["net"] = strconv.Itoa(gross - gross/500)
			}
			return ""
		}
		return p
	case "payments-channels", "payments-amounts", "payments-daily":
		a, b, unit := "线上数量", "柜面数量", "行"
		if info.ID == "payments-amounts" {
			a, b, unit = "线上单位", "柜面单位", "模拟单位"
		}
		if info.ID == "payments-daily" {
			a, b = "上半日行数", "下半日行数"
		}
		return svcSplit(svcPlan(info.Name+"拆分批", unit, 400, 100,
			svcStart("pending", "待汇总", "录入合计"),
			svcMove("pending", "inspect", "split", "已拆分", "核对构成", svcCount("part", a, 0, 100)),
			svcMove("split", "sign", "closed", "已确认", "确认合计")), "part", "balance", b)
	}
	return Recipe{}
}

func svcBalance(object string) Recipe {
	p := svcPlan(object, "行", 400, 100,
		svcStart("pending", "待勾稽", "创建模拟核对批"),
		svcMove("pending", "inspect", "checked", "已勾稽", "录入两侧合计", svcCount("left_total", "账面模拟单位", 0, 100000), svcCount("right_total", "回执模拟单位", 0, 100000)),
		svcIf(svcMove("checked", "resolve", "balanced", "已平衡", "登记差额更正", svcCount("adjustment", "回执侧增减量", -100000, 100000)), "status", "不符"),
		svcIf(svcMove("checked", "sign", "closed", "已封存", "确认平衡并封存"), "status", "相符"),
		svcMove("balanced", "sign", "closed", "已封存", "确认更正后封存"))
	p.Labels = map[string]string{"delta": "待补差额", "status": "勾稽结果", "adjusted": "更正后回执量"}
	p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
		f := next.Fields
		left, _ := strconv.Atoi(f["left_total"])
		right, _ := strconv.Atoi(f["right_total"])
		switch c.Action {
		case "inspect":
			f["delta"] = strconv.Itoa(left - right)
			f["status"] = "相符"
			if left != right {
				f["status"] = "不符"
			}
		case "resolve":
			if f["adjustment"] != f["delta"] {
				return "invalid_fields"
			}
			f["adjusted"], f["delta"], f["status"] = f["left_total"], "0", "相符"
		}
		return ""
	}
	return p
}
