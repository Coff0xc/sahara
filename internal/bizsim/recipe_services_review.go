package bizsim

// The first pass is immutable. Subsequent evidence is counted separately
// from both the original discrepancy and the final sign-off receipts.
func svcDiscrepancies(p *Recipe, id string) {
	issue := func(stage serviceStage) serviceStage { return svcIf(stage, "result", "需修正") }
	switch id {
	case "payments-reconciliation", "internet-notification-batch", "education-assignment-summary":
		label := "本次迟到回执行数"
		if id == "internet-notification-batch" {
			label = "本次补齐回执数"
		}
		if id == "education-assignment-summary" {
			label = "本次补交份数"
		}
		qty := svcCount("received", label, 1, p.Steps[0].Max)
		svcAdd(p, []string{"collecting"},
			issue(svcMove("checked", "followup", "collecting", "分批追补中", "登记分批追补", qty)),
			svcMove("collecting", "followup", "collecting", "", "继续追补", qty),
			svcMove("collecting", "resolve", "corrected", "", "核销已补齐记录"))
		p.Labels["recovered"], p.Labels["missing"] = "累计补齐", "尚缺数量"
		if id == "education-assignment-summary" {
			svcAdd(p, nil, svcMove("collecting", "rework", "collecting", "", "退回不完整补交件", svcCount("returned", "本次退回份数", 1, 40)))
		}
		if id == "internet-notification-batch" {
			svcAdd(p, []string{"retrying"},
				svcMove("collecting", "reopen", "retrying", "模拟重投中", "登记模拟重投", svcCount("retried", "重投条数", 1, 100)),
				svcMove("retrying", "reinspect", "collecting", "", "核对重投结果", svcCount("confirmed", "确认条数", 0, 100)))
		}
		p.Guard = func(_ Context, r Record, s Step) bool {
			if r.State != "collecting" {
				return true
			}
			if s.Action == "rework" {
				return svcN(&r, "recovered") > 0
			}
			return (s.Action == "resolve") == (svcN(&r, "missing") == 0)
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			total := svcN(n, "recovered")
			switch c.Action {
			case "followup":
				total += svcN(n, "received")
			case "rework":
				total -= svcN(n, "returned")
			case "reopen":
				if svcN(n, "retried") > svcN(n, "missing") {
					return "invalid_fields"
				}
				return ""
			case "reinspect":
				if n.State != "collecting" {
					return ""
				}
				if svcN(n, "confirmed") > svcN(n, "retried") {
					return "invalid_fields"
				}
				total += svcN(n, "confirmed")
			default:
				return ""
			}
			if total < 0 || total > svcN(n, "issues") {
				return "invalid_fields"
			}
			svcSet(n, "recovered", total)
			svcSet(n, "missing", svcN(n, "issues")-total)
			return ""
		}
	case "construction-quality-checklist", "construction-survey-points", "gov-inspection-plans":
		// A formal reinspection can fail. The next visit can cover only
		// the outstanding points; archived points cannot be reopened.
		svcAdd(p, []string{"revisit"},
			issue(svcMove("checked", "assign", "revisit", "待现场复验", "安排复验", svcChoice("crew", "复验班组", "甲组", "乙组"))),
			svcMove("revisit", "reinspect", "revisit", "", "核销本次通过项", svcCount("passed", "通过数量", 1, p.Steps[0].Max)),
			svcMove("revisit", "resolve", "corrected", "", "完成现场复验"))
		p.Labels["unverified"] = "待复验数量"
		if id == "construction-survey-points" {
			svcAdd(p, nil, svcMove("revisit", "exception", "revisit", "", "复测撤销本轮误判", svcCount("rejected", "误判点数", 1, 40)))
		}
		if id == "gov-inspection-plans" {
			svcAdd(p, nil, svcMove("revisit", "handover", "revisit", "", "转派未完成巡查", svcChoice("crew", "接班组", "甲组", "乙组")))
		}
		p.Guard = func(_ Context, r Record, s Step) bool {
			if r.State != "revisit" {
				return true
			}
			if s.Action == "exception" {
				return svcN(&r, "unverified") < svcN(&r, "issues")
			}
			return (s.Action == "resolve") == (svcN(&r, "unverified") == 0)
		}
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			switch c.Action {
			case "exception":
				left := svcN(n, "unverified") + svcN(n, "rejected")
				if left > svcN(n, "issues") {
					return "invalid_fields"
				}
				svcSet(n, "unverified", left)
			case "assign", "handover":
				if c.Action == "assign" {
					svcSet(n, "unverified", svcN(n, "issues"))
				} else if cur.Fields["crew"] == n.Fields["crew"] {
					return "invalid_fields"
				}
				for _, other := range ctx.Records {
					if other.State == "revisit" && other.Fields["crew"] == n.Fields["crew"] {
						return "capacity_exceeded"
					}
				}
			case "reinspect":
				left := svcN(n, "unverified") - svcN(n, "passed")
				if left < 0 {
					return "invalid_fields"
				}
				svcSet(n, "unverified", left)
			}
			return ""
		}
	case "research-dataset-versions", "internet-product-feed", "research-publication-review":
		svcAdd(p, []string{"revision", "verified"},
			issue(svcMove("checked", "rework", "revision", "待复核新版本", "提交修订版")),
			svcMove("revision", "reinspect", "verified", "已复核修订版", "复核修订内容", svcCount("outstanding", "仍需修订", 0, p.Steps[0].Max)),
			svcMove("verified", "rework", "revision", "", "继续修订"),
			svcMove("verified", "resolve", "corrected", "", "接纳修订版"))
		p.Labels["edition_no"] = "修订轮次"
		p.Guard = func(_ Context, r Record, s Step) bool {
			return r.State != "verified" || (s.Action == "resolve") == (svcN(&r, "outstanding") == 0)
		}
		p.Check = func(_ Context, cur *Record, c Command, n *Record) string {
			if c.Action == "rework" {
				svcSet(n, "edition_no", svcN(n, "edition_no")+1)
			}
			if c.Action == "reinspect" {
				limit := svcN(cur, "issues")
				if cur.Fields["outstanding"] != "" {
					limit = svcN(cur, "outstanding")
				}
				if svcN(n, "outstanding") > limit {
					return "invalid_fields"
				}
			}
			return ""
		}
	case "finance-reconciliation":
		// A statement may arrive in fragments. Matching is incremental;
		// each posted group must reference the same number of ledger rows.
		svcAdd(p, []string{"matching"},
			issue(svcMove("checked", "escalate", "matching", "待逐笔匹配", "建立未匹配行清单")),
			svcMove("matching", "reinspect", "matching", "", "核对两侧行数", svcCount("ledger_rows", "明细行数", 1, 100), svcCount("statement_rows", "回执行数", 1, 100)),
			svcMove("matching", "resolve", "corrected", "", "确认两侧已逐笔匹配"))
		p.Labels["unmatched"] = "未匹配行数"
		p.Guard = func(_ Context, r Record, s Step) bool {
			return r.State != "matching" || (s.Action == "resolve") == (svcN(&r, "unmatched") == 0)
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "escalate" {
				n.Fields["unmatched"] = n.Fields["issues"]
			}
			if c.Action == "reinspect" {
				left := svcN(n, "unmatched") - svcN(n, "ledger_rows")
				if left < 0 || n.Fields["ledger_rows"] != n.Fields["statement_rows"] {
					return "invalid_fields"
				}
				svcSet(n, "unmatched", left)
			}
			return ""
		}
	default: // expense and daily receipt differences
		var channels []Field
		if id == "retail-sales-summary" {
			channels = []Field{svcCount("counter", "柜台票数", 0, 160), svcCount("pickup", "自提票数", 0, 160)}
		}
		svcAdd(p, []string{"recount"},
			issue(svcMove("checked", "escalate", "recount", "待独立复点", "提交差异复点")),
			svcMove("recount", "reinspect", "recount", "", "复点差异组成", svcCount("duplicate", "重复项", 0, p.Steps[0].Max), svcCount("omitted", "遗漏项", 0, p.Steps[0].Max)),
			svcMove("recount", "resolve", "corrected", "", "确认更正后总量", channels...))
		p.Labels["corrected_total"] = "更正后总量"
		p.Guard = func(_ Context, r Record, s Step) bool {
			return r.State != "recount" || s.Action != "resolve" || r.Fields["corrected_total"] != ""
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				dup, missing := svcN(n, "duplicate"), svcN(n, "omitted")
				if dup+missing != svcN(n, "issues") {
					return "invalid_fields"
				}
				svcSet(n, "corrected_total", n.Quantity-dup+missing)
			}
			if id == "retail-sales-summary" && c.Action == "resolve" && n.Fields["corrected_total"] != "" && svcN(n, "counter")+svcN(n, "pickup") != svcN(n, "corrected_total") {
				return "invalid_fields"
			}
			return ""
		}
	}
}
