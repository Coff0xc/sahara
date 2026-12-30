package bizsim

func svcSettlement(p *Recipe, id string) {
	switch id {
	case "payments-settlement":
		svcAdd(p, nil, svcIf(svcMove("checked", "rework", "checked", "", "分次登记模拟差额", svcCount("portion", "本次增减量（同差额方向）", -100000, 100000)), "status", "不符"))
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action != "rework" {
				return ""
			}
			delta, portion := svcN(n, "delta"), svcN(n, "portion")
			if portion == 0 || (delta > 0 && (portion < 0 || portion > delta)) || (delta < 0 && (portion > 0 || portion < delta)) {
				return "invalid_fields"
			}
			left := delta - portion
			svcSet(n, "delta", left)
			svcSet(n, "adjusted", svcN(n, "left_total")-left)
			if left == 0 {
				n.Fields["status"] = "相符"
			}
			return ""
		}
	case "finance-clearing-batches":
		svcAdd(p, []string{"suspended"},
			svcIf(svcMove("checked", "exception", "suspended", "挂账待复核", "暂挂差异行", svcCount("suspense", "挂账行数", 1, 100)), "status", "不符"),
			svcMove("suspended", "reinspect", "checked", "", "复核回执侧合计", svcCount("review_total", "复核模拟单位", 0, 100000)))
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "exception" && svcN(n, "suspense") > n.Quantity {
				return "invalid_fields"
			}
			if c.Action == "reinspect" {
				delta := svcN(n, "left_total") - svcN(n, "review_total")
				svcSet(n, "delta", delta)
				n.Fields["adjusted"] = n.Fields["review_total"]
				if delta == 0 {
					n.Fields["status"] = "相符"
				}
			}
			return ""
		}
	case "finance-treasury-balance":
		svcAdd(p, nil, svcIf(svcMove("checked", "inspect", "checked", "", "核对期初和净变动", svcCount("opening", "期初模拟单位", 0, 100000), svcCount("movement", "净变动", -100000, 100000)), "status", "不符"))
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if _, ok := c.Fields["opening"]; ok && svcN(n, "opening")+svcN(n, "movement") != svcN(n, "left_total") {
				return "invalid_fields"
			}
			return ""
		}
	case "payments-channels", "payments-daily":
		key, label := "correction_qty", "柜面转线上数量"
		if id == "payments-daily" {
			key, label = "carry", "上半日延后行数"
		}
		svcAdd(p, nil, svcMove("split", "rework", "split", "", "更正归属", svcCount(key, label, 1, 100)))
		p.Guard = func(_ Context, r Record, s Step) bool {
			if s.Action != "rework" {
				return true
			}
			if key == "carry" {
				return svcN(&r, "part") > 0
			}
			return svcN(&r, "balance") > 0
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action != "rework" {
				return ""
			}
			move := svcN(n, key)
			if key == "carry" {
				move = -move
			}
			part := svcN(n, "part") + move
			if part < 0 || part > n.Quantity {
				return "invalid_fields"
			}
			svcSet(n, "part", part)
			svcSet(n, "balance", n.Quantity-part)
			return ""
		}
	case "payments-amounts":
		svcAdd(p, []string{"recount"},
			svcMove("split", "exception", "recount", "待复点", "登记另一侧模拟合计", svcCount("counted", "柜面复点单位", 0, 100)),
			svcMove("recount", "resolve", "split", "", "按复点重分"))
		p.Labels["difference"] = "柜面复点差额"
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "exception" {
				if svcN(n, "counted") > n.Quantity || n.Fields["counted"] == n.Fields["balance"] {
					return "invalid_fields"
				}
				svcSet(n, "difference", svcN(n, "counted")-svcN(n, "balance"))
			}
			if c.Action == "resolve" {
				n.Fields["balance"] = n.Fields["counted"]
				svcSet(n, "part", n.Quantity-svcN(n, "balance"))
			}
			return ""
		}
	case "payments-routing":
		svcAdd(p, nil, svcMove("partitioned", "rework", "pending", "", "撤销分区并重新分配"))
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "rework" {
				n.Fields["rows_per_partition"], n.Fields["partitions"] = "0", "0"
			}
			return ""
		}
	case "payments-fees":
		svcAdd(p, []string{"exempted"},
			svcMove("calculated", "rework", "exempted", "已核减", "登记模拟减免", svcCount("exempt", "免计份数", 1, 100)),
			svcMove("exempted", "sign", "closed", "", "复核减免后净量"))
		p.Labels["waived"] = "减免单位"
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "rework" {
				if svcN(n, "exempt") > n.Quantity {
					return "invalid_fields"
				}
				waived := svcN(n, "face") * svcN(n, "exempt") / 500
				svcSet(n, "waived", waived)
				svcSet(n, "fee", svcN(n, "fee")-waived)
				svcSet(n, "net", svcN(n, "gross")-svcN(n, "fee"))
			}
			return ""
		}
	case "finance-audit-sampling", "payments-reviews":
		svcAdd(p, nil, svcMove("reviewed", "extend", "sampled", "", "扩大抽样范围", svcCount("additional", "新增抽样行数", 1, 99)))
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.Action != "extend" || svcN(&r, "sample") < r.Quantity && svcN(&r, "exceptions") > 0
		}
		p.Check = func(_ Context, cur *Record, c Command, n *Record) string {
			if c.Action == "extend" {
				sample := svcN(n, "sample") + svcN(n, "additional")
				if sample > n.Quantity {
					return "invalid_fields"
				}
				svcSet(n, "sample", sample)
			}
			if c.Action == "inspect" && cur.Fields["additional"] != "" {
				diff := svcN(n, "exceptions") - svcN(cur, "exceptions")
				if diff < 0 || diff > svcN(cur, "additional") {
					return "invalid_fields"
				}
			}
			return ""
		}
	}
}

// Supplemental reviews operate only on fictitious evidence counts. They
// cannot transfer funds, issue a payment or address a real recipient.
func svcCasework(p *Recipe, id string) {
	switch id {
	case "payments-receipts":
		svcAdd(p, nil, svcMove("delivered", "exception", "returned", "待重送", "登记退回份数", svcCount("undelivered", "退回份数", 1, 50)),
			svcMove("returned", "handover", "returned", "", "模拟重新交付", svcCount("resent", "本次重送份数", 1, 50)),
			svcMove("returned", "sign", "closed", "", "确认补齐回单"))
		p.Labels["pending_resend"] = "尚未重送"
		p.Guard = func(_ Context, r Record, s Step) bool {
			return r.State != "returned" || (s.Action == "sign") == (svcN(&r, "pending_resend") == 0)
		}
		p.Check = func(_ Context, cur *Record, c Command, n *Record) string {
			if c.Action == "exception" {
				if svcN(n, "undelivered") > n.Quantity {
					return "invalid_fields"
				}
				n.Fields["pending_resend"] = n.Fields["undelivered"]
			}
			if c.Action == "handover" && cur.State == "returned" {
				left := svcN(n, "pending_resend") - svcN(n, "resent")
				if left < 0 {
					return "invalid_fields"
				}
				svcSet(n, "pending_resend", left)
			}
			return ""
		}
	case "payments-statements":
		// A format change requires another template check. Already
		// delivered documents must retain the original format.
		svcAdd(p, nil, svcMove("verified", "rework", "planned", "", "撤回模板并重新核对"))
		p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != "rework" || svcN(&r, "processed") == 0 }
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "inspect" {
				return svcPool(ctx, cur, n, 100, []string{"verified"}, "format")
			}
			return ""
		}
	case "payments-disputes":
		svcAdd(p, []string{"arbitration"},
			svcIf(svcMove("reviewed", "escalate", "arbitration", "交叉复核中", "申请另一组复核", svcChoice("second_desk", "复核组", "甲组", "乙组")), "finding", "留存差异"),
			svcMove("arbitration", "resolve", "reviewed", "", "记录第二意见", svcChoice("second_finding", "第二意见", "保留原结论", "材料齐备")))
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.Action != "escalate" || r.Fields["second_finding"] == ""
		}
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "escalate" {
				if n.Fields["second_desk"] == n.Fields["desk"] {
					return "invalid_fields"
				}
				return svcPool(ctx, cur, n, 20, []string{"arbitration"}, "second_desk")
			}
			return ""
		}
	case "payments-refunds":
		svcAdd(p, []string{"dedup"},
			svcMove("assigned", "reinspect", "dedup", "待消重", "核对重复凭证", svcCount("duplicates", "重复凭证数", 1, 20)),
			svcMove("dedup", "resolve", "assigned", "", "确认唯一凭证", svcCount("unique_docs", "唯一凭证数", 0, 19)))
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.Action != "reinspect" || r.Fields["unique_docs"] == ""
		}
		p.Check = func(_ Context, cur *Record, c Command, n *Record) string {
			if c.Action == "reinspect" && svcN(n, "duplicates") > n.Quantity || c.Action == "resolve" && cur.State == "dedup" && svcN(n, "duplicates")+svcN(n, "unique_docs") != n.Quantity {
				return "invalid_fields"
			}
			return ""
		}
	case "finance-claims-review":
		svcAdd(p, nil, svcMove("incomplete", "handover", "incomplete", "", "转交缺件复核", svcChoice("desk", "接收组", "甲组", "乙组")))
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "handover" && cur.Fields["desk"] == n.Fields["desk"] {
				return "invalid_fields"
			}
			if c.Action == "assign" || c.Action == "handover" {
				return svcPool(ctx, cur, n, 30, []string{"assigned", "incomplete"}, "desk")
			}
			return ""
		}
	}
}
