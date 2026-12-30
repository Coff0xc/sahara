package bizsim

import "strconv"

func plantRatio(n, d int) string {
	return strconv.FormatFloat(float64(n)/float64(d), 'f', 2, 64)
}

func plantHours(object, unit string, limit int, actual, balance string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit, Reserved: []string{"planned", "measured"},
		States: map[string]string{"planned": "待核算", "measured": "实绩待核", "closed": "已结算", "voided": "已作废"},
		Labels: map[string]string{"idle_qty": balance, "utilization": actual + "占比（%）"},
		Steps: []Step{
			plantBegin("planned", "登记"+object, limit),
			plantStep("planned", "inspect", "measured", "登记"+actual, plantNumber("used_qty", actual, 0, limit)),
			plantStep("measured", "sign", "closed", "核准实绩"),
			plantStep("measured", "reopen", "planned", "重新核算"),
			plantStep("planned", "cancel", "voided", "撤销登记"),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action != "inspect" {
				return ""
			}
			used := plantInt(r, "used_qty")
			if used > r.Quantity {
				return "invalid_count"
			}
			r.Fields["idle_qty"] = strconv.Itoa(r.Quantity - used)
			r.Fields["utilization"] = plantRatio(used*100, r.Quantity)
			return ""
		}}
}

// Throughput is units/time, while incident duration is time/incidents.
func plantRate(object, unit string, limit int, duration, rate string, throughput bool) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"sample", "computed", "review"},
		States: map[string]string{"sample": "待计时", "computed": "已核算", "review": "待校时", "confirmed": "已复核"},
		Labels: map[string]string{"average": rate},
		Steps: []Step{
			plantBegin("sample", "登记"+object, limit),
			plantStep("sample", "inspect", "computed", "登记时长", plantNumber("duration", duration, 1, 1440)),
			plantStep("computed", "sign", "confirmed", "确认核算结果"),
			plantStep("computed", "exception", "review", "标记计时偏差"),
			plantStep("review", "resolve", "computed", "重新计时", plantNumber("duration", duration, 1, 1440)),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action != "inspect" && c.Action != "resolve" {
				return ""
			}
			n, d := plantInt(r, "duration"), r.Quantity
			if throughput {
				n, d = d, n
			}
			r.Fields["average"] = plantRatio(n, d)
			return ""
		}}
}

func plantReview(object, unit string, limit int, assign, process, finish string) Recipe {
	// Capacity tracks checks still to perform. Final approval does not
	// consume inspection capacity once the last item has been checked.
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"assigned", "held"},
		States: map[string]string{"pending": "待安排", "assigned": "核对中", "held": "待补充记录", "review": "待验收", "closed": "验收完成"},
		Labels: map[string]string{"processed": "累计核对", "remaining": "待核对"},
		Steps: []Step{
			plantBegin("pending", "登记"+object, limit),
			plantStep("pending", "assign", "assigned", assign),
			plantPortion("assigned", "inspect", "review", process, limit),
			plantStep("assigned", "exception", "held", "报告资料缺口", plantChoice("missing", "缺口类型", "记录缺失", "记录不一致")),
			plantStep("held", "resolve", "assigned", "补齐资料"),
			plantStep("review", "sign", "closed", finish),
		}}
}

func plantRepair(object, unit string, limit int, assign, finish string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit, Reserved: []string{"assigned", "review", "returned"},
		States: map[string]string{"pending": "待派工", "assigned": "已派班组", "review": "待验收", "returned": "待返修", "accepted": "验收通过"},
		Labels: map[string]string{"labor": "累计人分钟", "rounds": "完修次数"},
		Steps: []Step{
			plantBegin("pending", "登记"+object, limit),
			plantStep("pending", "assign", "assigned", assign, plantChoice("crew", "班组", "甲班", "乙班")),
			plantStep("assigned", "resolve", "review", finish, plantNumber("minutes", "本轮每台人分钟", 1, 480)),
			plantStep("review", "reinspect", "accepted", "通过验收"),
			plantStep("review", "exception", "returned", "退回整改", plantChoice("reason", "退回原因", "复检异常", "漏检项目")),
			plantStep("returned", "rework", "assigned", "重新派工", plantChoice("crew", "班组", "甲班", "乙班")),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "resolve" {
				r.Fields["rounds"] = strconv.Itoa(plantInt(r, "rounds") + 1)
				r.Fields["labor"] = strconv.Itoa(plantInt(r, "labor") + r.Quantity*plantInt(r, "minutes"))
			}
			return ""
		}}
}

// These are offline sample summaries. No action writes device parameters.
func plantTrend(object, measurement string, limit int) Recipe {
	readings := []Field{plantNumber("low", "最小值（"+measurement+"）", 0, limit), plantNumber("latest", "末值（"+measurement+"）", 0, limit), plantNumber("high", "最大值（"+measurement+"）", 0, limit)}
	return Recipe{Object: object, Unit: "点", Capacity: 720, Reserved: []string{"sample", "review", "held"},
		States: map[string]string{"sample": "待汇总", "review": "待核验", "held": "样本待核对", "archived": "已归档"},
		Labels: map[string]string{"span": "极差（" + measurement + "）"},
		Steps: []Step{
			plantBegin("sample", "登记"+object, 360),
			plantStep("sample", "inspect", "review", "登记离线统计", readings...),
			plantStep("review", "sign", "archived", "归档统计"),
			plantStep("review", "exception", "held", "标记可疑窗口"),
			plantStep("held", "reinspect", "review", "复核离线样本", readings...),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action != "inspect" && c.Action != "reinspect" {
				return ""
			}
			lo, v, hi := plantInt(r, "low"), plantInt(r, "latest"), plantInt(r, "high")
			if lo > v || v > hi || (r.Quantity == 1 && lo != hi) || (r.Quantity == 2 && lo < v && v < hi) {
				return "invalid_range"
			}
			r.Fields["span"] = strconv.Itoa(hi - lo)
			return ""
		}}
}
