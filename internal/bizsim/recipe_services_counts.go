package bizsim

func svcCensus(p *Recipe, id string) {
	switch id {
	case "agriculture-produce-grading":
		svcAdd(p, []string{"sorting"},
			svcMove("graded", "reinspect", "sorting", "复选中", "抽取二级品复选", svcCount("resort", "复选箱数", 1, 60)),
			svcMove("sorting", "resolve", "graded", "", "确认改级", svcCount("promoted", "转为一级", 0, 60)))
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.Action != "reinspect" || svcN(&r, "second") > 0 && r.Fields["resort"] == ""
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" && svcN(n, "resort") > svcN(n, "second") {
				return "invalid_fields"
			}
			if c.Action == "resolve" {
				promoted := svcN(n, "promoted")
				if promoted > svcN(n, "resort") {
					return "invalid_fields"
				}
				svcSet(n, "first", svcN(n, "first")+promoted)
				svcSet(n, "second", n.Quantity-svcN(n, "first"))
			}
			return ""
		}
	case "education-enrollment":
		svcAdd(p, nil,
			svcMove("verified", "rework", "pending", "", "变更学习形式并重新查验", svcChoice("mode", "学习形式", "全日制", "非全日制")))
		p.Check = func(ctx Context, cur *Record, c Command, n *Record) string {
			if c.Action == "rework" && n.Fields["mode"] == cur.Fields["mode"] {
				return "invalid_fields"
			}
			if c.Action == "inspect" {
				return svcPool(ctx, cur, n, 40, []string{"verified", "enrolled"}, "mode")
			}
			return ""
		}
	case "finance-insurance-reserves":
		svcAdd(p, []string{"counted"}, svcMove("counted", "reopen", "counted", "", "复开已结事项", svcCount("reopened", "本次复开件数", 1, 30)))
		p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != "reopen" || svcN(&r, "closed_cases") > 0 }
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reopen" {
				closed := svcN(n, "closed_cases") - svcN(n, "reopened")
				if closed < 0 {
					return "invalid_fields"
				}
				svcSet(n, "closed_cases", closed)
				svcSet(n, "open_cases", n.Quantity-closed)
			}
			return ""
		}
	case "healthcare-visit-counts":
		svcAdd(p, nil, svcMove("counted", "followup", "counted", "", "补登迟到人次", svcCount("late", "本次迟到人次", 1, 20)))
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.Action != "followup" || svcN(&r, "absent") > 0 && r.Fields["source_resource"] == ""
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "followup" {
				present := svcN(n, "present") + svcN(n, "late")
				if present > n.Quantity {
					return "invalid_fields"
				}
				svcSet(n, "present", present)
				svcSet(n, "absent", n.Quantity-present)
			}
			return ""
		}
	case "retail-basket-analysis":
		svcAdd(p, []string{"weighted"},
			svcMove("classified", "inspect", "weighted", "已统计件数", "核算多件篮商品量", svcCount("items", "多件篮商品总件数", 2, 600)),
			svcMove("weighted", "sign", "published", "", "归档篮均件数"))
		p.Labels["total_items"], p.Labels["avg_hundredths"] = "商品总件数", "篮均件数（百分之一件）"
		p.Guard = func(_ Context, r Record, s Step) bool {
			return s.From != "classified" || (s.Action == "inspect") == (svcN(&r, "multi") > 0)
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if n.State == "weighted" {
				if svcN(n, "items") < 2*svcN(n, "multi") {
					return "invalid_fields"
				}
			}
			if c.Action == "inspect" {
				total := svcN(n, "single") + svcN(n, "items")
				svcSet(n, "total_items", total)
				svcSet(n, "avg_hundredths", total*100/n.Quantity)
			}
			return ""
		}
	}
}

func svcDistribution(p *Recipe, id string) {
	switch id {
	case "internet-cdn-traffic", "internet-traffic-channels", "media-engagement-stats":
		// Subdivide only the remainder; cached hits, direct sessions and
		// saves have already been counted in the first pass.
		key, caption, other, otherLabel := "origin", "回源成功数", "failed", "回源失败数"
		if id == "internet-traffic-channels" {
			key, caption, other, otherLabel = "search", "搜索访问量", "referral", "引荐访问量"
		}
		if id == "media-engagement-stats" {
			key, caption, other, otherLabel = "likes", "点赞数", "comments", "评论数"
		}
		svcAdd(p, []string{"detailed"},
			svcMove("counted", "inspect", "detailed", "分类已细分", "细分剩余样本", svcCount(key, caption, 0, 100)),
			svcMove("detailed", "sign", "reported", "", "归档细分统计"))
		p.Labels[other] = otherLabel
		if id == "internet-cdn-traffic" {
			svcAdd(p, nil, svcMove("detailed", "resolve", "detailed", "", "核销重试成功数", svcCount("retry_ok", "重试成功数", 1, 100)))
		}
		p.Guard = func(_ Context, r Record, s Step) bool {
			if s.From == "counted" && s.Action == "inspect" {
				return svcN(&r, "other") > 0
			}
			if s.Action == "resolve" {
				return svcN(&r, "failed") > 0
			}
			return true
		}
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if n.State != "detailed" {
				return ""
			}
			amount := svcN(n, key)
			if c.Action == "resolve" {
				amount += svcN(n, "retry_ok")
			}
			if amount > svcN(n, "other") {
				return "invalid_fields"
			}
			svcSet(n, key, amount)
			svcSet(n, other, svcN(n, "other")-amount)
			return ""
		}
	case "media-subscriber-tiers", "web3-mempool-summary":
		action, label := "extend", "将标准订阅转入进阶层"
		if id == "web3-mempool-summary" {
			action, label = "allocate", "将待处理快照条目编入队列"
		}
		svcAdd(p, nil, svcMove("counted", action, "counted", "", label, svcCount("moved", "本次转入量", 1, 100)))
		p.Guard = func(_ Context, r Record, s Step) bool { return s.Action != action || svcN(&r, "other") > 0 }
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == action {
				moved := svcN(n, "moved")
				if moved > svcN(n, "other") {
					return "invalid_fields"
				}
				svcSet(n, "part", svcN(n, "part")+moved)
				svcSet(n, "other", n.Quantity-svcN(n, "part"))
			}
			return ""
		}
	}
}

// Use synthetic service targets, never live measurements. Tail breaches
// require an explicit disposition or a repeat observation of the same batch.
func svcMeasurement(p *Recipe, id string) {
	key, label, limit := "timeouts", "超时次数", 500
	switch id {
	case "internet-page-vitals":
		key, label, limit = "slow_pages", "慢页面数", 2500
	case "media-stream-quality":
		key, label, limit = "stalls", "发生卡顿的播放数", 1800
	case "web3-rpc-metrics":
		key, label, limit = "errors", "错误响应数", 800
	}
	svcAdd(p, []string{"investigating", "reviewed"},
		svcMove("measured", "exception", "investigating", "待复测", "抽查超时段", svcCount(key, label, 0, 100)),
		svcMove("investigating", "reinspect", "measured", "", "更新复测分位", p.Steps[1].Fields...),
		svcMove("investigating", "escalate", "reviewed", "保留偏差", "登记偏差原因", svcChoice("cause", "模拟原因", "样本偏移", "负载集中", "排队积压")),
		svcMove("reviewed", "sign", "reported", "", "归档偏差报告"))
	p.Labels["target_ms"], p.Labels["initial_p95"] = "模拟P95目标（毫秒）", "初测P95"
	p.Guard = func(_ Context, r Record, s Step) bool {
		return s.From != "measured" || (s.Action == "exception") == (svcN(&r, "p95") > limit)
	}
	p.Check = func(_ Context, cur *Record, c Command, n *Record) string {
		if c.Action == "inspect" {
			svcSet(n, "target_ms", limit)
			n.Fields["initial_p95"] = c.Fields["p95"]
		}
		if c.Action == "exception" && svcN(n, key) > n.Quantity {
			return "invalid_fields"
		}
		if c.Action == "reinspect" {
			low, mid, high := svcN(n, "p50"), svcN(n, "p95"), svcN(n, "p99")
			if low > mid || mid > high {
				return "invalid_fields"
			}
			svcSet(n, "spread", high-low)
		}
		return ""
	}
}

// Only offline interval arithmetic. The head is a high-water mark, the
// index commits adjacent ranges in order, and checkpoint gaps can suspend
// inspection without losing a previously confirmed prefix.
func svcIntervals(p *Recipe, id string) {
	switch id {
	case "web3-chain-head":
		p.Check = func(ctx Context, _ *Record, c Command, n *Record) string {
			if c.Action == "allocate" {
				for _, other := range ctx.Records {
					if svcN(&other, "last_block") >= svcN(n, "first_block") {
						return "state_conflict"
					}
				}
			}
			return ""
		}
	case "web3-block-index":
		p.Guard = func(ctx Context, r Record, s Step) bool {
			if s.Action == "sign" {
				for _, other := range ctx.Records {
					if other.Fields["last_block"] != "" && svcN(&other, "last_block")+1 == svcN(&r, "first_block") && other.State != "archived" {
						return false
					}
				}
			}
			return true
		}
	case "web3-bridge-checkpoints":
		svcAdd(p, []string{"interrupted"},
			svcMove("located", "exception", "interrupted", "检查点缺失", "记录首个缺失位置"),
			svcMove("interrupted", "resolve", "located", "", "核对续接位置", svcCount("resume_block", "续接位置", 1, 1000063)))
		p.Labels["missing_block"] = "首个缺失位置"
		p.Check = func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "exception" {
				svcSet(n, "missing_block", svcN(n, "first_block")+svcN(n, "processed"))
			}
			if c.Action == "resolve" && n.Fields["resume_block"] != n.Fields["missing_block"] {
				return "invalid_fields"
			}
			return ""
		}
	}
}
