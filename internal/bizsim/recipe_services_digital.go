package bizsim

import "strconv"

func serviceDigital(info ResourceInfo) Recipe {
	switch info.ID {
	case "internet-api-latency", "internet-page-vitals", "media-stream-quality", "web3-rpc-metrics":
		label := map[string]string{"internet-api-latency": "请求时延", "internet-page-vitals": "页面加载", "media-stream-quality": "起播耗时", "web3-rpc-metrics": "节点响应"}[info.ID]
		p := svcPlan(label+"分位样本", "条", 400, 100,
			svcStart("pending", "待统计", "登记离线样本"),
			svcMove("pending", "inspect", "measured", "已统计", "录入时延分位", svcCount("p50", "P50 毫秒", 1, 60000), svcCount("p95", "P95 毫秒", 1, 60000), svcCount("p99", "P99 毫秒", 1, 60000)),
			svcMove("measured", "sign", "reported", "已归档", "归档分位摘要"))
		p.Labels["spread"] = "P99 与 P50 差值（毫秒）"
		p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				low, _ := strconv.Atoi(c.Fields["p50"])
				mid, _ := strconv.Atoi(c.Fields["p95"])
				high, _ := strconv.Atoi(c.Fields["p99"])
				if low > mid || mid > high {
					return "invalid_fields"
				}
				next.Fields["spread"] = strconv.Itoa(high - low)
			}
			return ""
		}
		return p
	case "internet-cdn-traffic":
		return svcRatio("边缘请求样本", "次", "缓存命中", "命中次数", "未命中次数")
	case "internet-traffic-channels":
		return svcRatio("访问来源样本", "次", "直接访问", "直接访问量", "非直接访问量")
	case "media-engagement-stats":
		return svcRatio("互动样本", "条", "收藏", "收藏量", "其他互动")
	case "media-subscriber-tiers":
		return svcRatio("订阅结构样本", "份", "进阶订阅", "进阶订阅量", "标准订阅量")
	case "web3-mempool-summary":
		return svcRatio("离线队列快照", "条", "排队条目", "排队条数", "待处理条数")
	case "internet-ad-inventory", "media-ad-breaks":
		unit := "位"
		if info.Group == "media" {
			unit = "秒"
		}
		p := svcPlan(info.Name+"排期", unit, 360, 90,
			svcStart("planned", "待排期", "登记投放计划"),
			svcMove("planned", "allocate", "booked", "已预留", "分配时段", svcChoice("period", "投放时段", "日间", "晚间")),
			svcMove("booked", "cancel", "released", "未交付排期已释放", "仅释放未交付排期"),
			svcPart("booked", "handover", "delivered", "模拟交付完成", "登记交付量", 90),
			svcMove("delivered", "sign", "closed", "已验收", "确认排期履约"))
		// Closing the unused portion preserves delivery receipts. The
		// remaining counter describes the undelivered volume, not a hold.
		p.Labels["processed"], p.Labels["remaining"] = "累计已交付量", "未交付量"
		p.Labels["released_qty"] = "已释放排期量"
		p.Check = func(_ Context, current *Record, c Command, next *Record) string {
			if c.Action == "cancel" && current.State == "booked" {
				next.Fields["released_qty"] = strconv.Itoa(p.held(*current))
			}
			return ""
		}
		return p
	case "internet-content-review", "media-editorial-calendar":
		return svcPlan(info.Name+"稿件批", "篇", 48, 12,
			svcStart("draft", "待初审", "登记稿件", svcChoice("category", "栏目", "资讯", "专题", "简报")),
			svcMove("draft", "inspect", "reviewed", "初审完毕", "初审", svcChoice("decision", "初审意见", "通过", "退修")),
			svcIf(svcMove("reviewed", "rework", "revised", "待复审", "登记修订"), "decision", "退修"),
			svcMove("revised", "reinspect", "accepted", "复审完毕", "复审确认"),
			svcIf(svcMove("reviewed", "allocate", "scheduled", "已排期", "排入日历", svcChoice("edition", "版次", "早版", "晚版")), "decision", "通过"),
			svcMove("accepted", "allocate", "scheduled", "已排期", "排入日历", svcChoice("edition", "版次", "早版", "晚版")),
			svcPart("scheduled", "sign", "archived", "归档完成", "确认版面归档", 12))
	case "internet-product-feed":
		return svcReview("商品目录批", "条", "登记目录条目", "校验条目", "退回条目数", "修正目录", "确认模拟同步", 100)
	case "internet-notification-batch":
		return svcReview("模拟通知回执批", "条", "登记回执总量", "核对回执", "缺失回执", "补记离线回执", "封存通知摘要", 100)
	case "internet-search-index":
		return svcArchive("检索文档批", "篇", "登记文档数量", "核对文档目录", "登记索引进度", 100)
	case "web3-nft-collections":
		return serviceGoods(info)
	case "web3-block-index", "web3-bridge-checkpoints", "web3-chain-head":
		// Synthetic height ranges only. No chain client or transaction.
		p := svcPlan(info.Name+"模拟区间", "块", 256, 64,
			svcStart("pending", "待定位", "登记区间长度"),
			svcMove("pending", "allocate", "located", "已定位", "指定离线起点", svcCount("first_block", "区间起点", 1, 1000000)),
			svcPart("located", "inspect", "indexed", "核对完成", "登记连续核对块数", 64),
			svcMove("indexed", "sign", "archived", "快照已归档", "归档区间"))
		p.Labels = map[string]string{"last_block": "区间终点", "cursor": "已核对至"}
		p.Check = func(ctx Context, cur *Record, c Command, next *Record) string {
			start, _ := strconv.Atoi(next.Fields["first_block"])
			switch c.Action {
			case "allocate":
				end := start + next.Quantity - 1
				for _, r := range ctx.Records {
					if r.ID == cur.ID || r.Fields["first_block"] == "" {
						continue
					}
					lo, _ := strconv.Atoi(r.Fields["first_block"])
					hi, _ := strconv.Atoi(r.Fields["last_block"])
					if start <= hi && end >= lo {
						return "state_conflict"
					}
				}
				next.Fields["last_block"] = strconv.Itoa(end)
			case "inspect":
				done, _ := strconv.Atoi(next.Fields["processed"])
				next.Fields["cursor"] = strconv.Itoa(start + done - 1)
			}
			return ""
		}
		return p
	}
	return Recipe{}
}

func svcRatio(object, unit, category, part, other string) Recipe {
	return svcSplit(svcPlan(object, unit, 400, 100,
		svcStart("pending", "待分类", "登记样本总量"),
		svcMove("pending", "inspect", "counted", "已分类", "统计"+category, svcCount("part", part, 0, 100)),
		svcMove("counted", "sign", "reported", "摘要已归档", "确认样本构成")), "part", "other", other)
}
