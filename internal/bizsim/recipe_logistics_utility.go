package bizsim

import "strconv"

// These are synthetic observation sheets. Quantities and readings belong
// solely to the current document; no step issues an equipment command.
func utilityProfile(info ResourceInfo) Recipe {
	switch info.ID {
	case "energy-battery-storage":
		return freightBalance("储能电量台账", "千瓦时", "登记期初电量", "期间放电量", "账面剩余电量", "核对放电记录", "确认余额", 4000)
	case "energy-charging-stations":
		return utilityAudit("站点运营报表", "站", "登记应报站点", "缺报站点数", "核对站点报送", "核对补交报表", 120)
	case "energy-emissions-balance":
		return freightBalance("碳排放预算表", "千克", "登记模拟预算", "已记排放量", "未用预算", "核对预算内用量", "核准预算余量", 5000)
	case "energy-grid-load":
		return utilityDeviation("电网负荷对照表", "千瓦", "计划负荷", "实记负荷", 5000)
	case "energy-line-inspections":
		return utilityAudit("线路巡检记录", "段", "登记应巡段数", "缺少记录段数", "核对巡检覆盖", "复核补充记录", 60)
	case "energy-meter-coverage":
		return utilityAudit("计量覆盖表", "点", "登记计量点", "未覆盖点数", "复核覆盖率", "核对覆盖补录", 300)
	case "energy-thermal-generation":
		return freightBalance("火电供能台账", "兆瓦时", "登记总发电量", "厂用电量", "供出电量", "复核厂用电", "核准供能量", 2000)
	case "grid-feeders":
		return utilityDeviation("馈线负荷复核表", "千瓦", "预计负荷", "实记负荷", 1200)
	case "grid-forecast-error":
		return utilityDeviation("预测偏差复核单", "兆瓦", "预测值", "观察值", 500)
	case "grid-line-loss":
		return freightBalance("线损核算单", "千瓦时", "登记供入电量", "计出电量", "线损电量", "核对出线电量", "确认线损率", 8000)
	case "grid-meter-gaps":
		return utilityAudit("电表缺报清单", "户次", "登记应报户次", "缺报户次", "核对缺报", "核对追补读数", 200)
	case "grid-storage-headroom":
		return freightBalance("储能余量核算单", "千瓦时", "登记额定容量", "已存电量", "可用余量", "核对存量", "确认余量", 6000)
	case "utilities-billing-statements":
		return freightCost("模拟账单汇总", "份", "登记同档账单份数", "单份金额", 300, 500)
	case "utilities-meter-installations":
		return utilityAudit("表计安装验收表", "台", "登记交验台数", "待补验收单数", "核对安装验收单", "复核补交验收单", 120)
	case "utilities-pipe-surveys":
		return utilityAudit("管线巡查单", "段", "登记应巡管段", "待复巡段数", "复核巡查记录", "核对复巡结果", 80)
	case "utilities-wastewater-treatment":
		return freightBalance("污水处理量平衡表", "立方米", "登记进水量", "已处理量", "待处理量", "复核已处理量", "确认处理进度", 5000)
	case "utilities-water-supply":
		return freightBalance("区域供水结算表", "立方米", "登记区域供入量", "结算用量", "未结算量", "核对结算量", "核定未结算量", 5000)
	case "water-balance":
		return freightBalance("水厂水平衡台账", "立方米", "登记原水总量", "自用及损耗量", "出厂水量", "核对自用及损耗", "确认出厂水量", 7000)
	case "water-intake":
		return meterSheet("取水累计量复核单", "立方米", "申报取水量")
	case "water-leak-review":
		return freightBalance("漏损差额复核单", "立方米", "登记管段输入量", "已计量输出量", "待查差量", "比对总分表", "登记差量待查记录", 3000)
	case "water-meters":
		return meterSheet("分区抄表复核单", "立方米", "申报用量")
	case "water-pumping":
		return meterSheet("泵站耗电复核单", "千瓦时", "申报耗电量")
	case "water-supply-zones":
		return utilityDeviation("分区供水计划复核", "立方米", "计划供水量", "实记供水量", 2000)
	case "building-airflow":
		return utilityDeviation("风量观察单", "立方米每时", "基准风量", "观察风量", 3000)
	case "building-chiller":
		return utilityEfficiency()
	case "building-lifts":
		return meterSheet("电梯运行次数统计", "次", "申报运行次数")
	case "building-lighting":
		return utilityAudit("照明分区巡检表", "区", "登记照明分区", "待复检区数", "核对巡检记录", "确认复检记录", 48)
	case "building-occupancy":
		return freightBalance("在楼人数汇总", "人次", "登记累计进入人次", "累计离开人次", "在楼人数", "复核离开人次", "确认匿名汇总", 1500)
	case "building-service-round":
		return utilityAudit("楼宇设施巡检表", "处", "登记巡检点", "缺少回执点数", "核查巡检回执", "复核补交回执", 80)
	}
	return Recipe{}
}

// Partition a single total into disjoint measured and residual amounts.
// Reporting both shares avoids interpreting an unaccounted balance as a loss.
func freightBalance(object, unit, create, part, balance, inspect, finish string, limit int) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: 4 * limit, Reserved: []string{"recorded", "counted"},
		States: map[string]string{"recorded": "总量已登记", "counted": "分项已核对", "balanced": "已确认平衡表"},
		Labels: map[string]string{"balance_qty": balance, "part_pct": part + "占比（%）", "balance_pct": balance + "占比（%）"},
		Steps: []Step{
			freightStart("recorded", create, limit),
			{From: "recorded", Action: "inspect", To: "counted", Label: inspect, Fields: []Field{freightNumber("part", part+"（不得超过总量）", 0, limit)}},
			{From: "counted", Action: "sign", To: "balanced", Label: finish, Fields: []Field{freightNumber("confirmed", balance+"复核值（须与差额一致）", 0, limit)}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			switch c.Action {
			case "inspect":
				n := freightValue(next, "part")
				if n > next.Quantity {
					return "invalid_fields"
				}
				next.Fields["balance_qty"] = strconv.Itoa(next.Quantity - n)
				pct := (100*n + next.Quantity/2) / next.Quantity
				next.Fields["part_pct"] = strconv.Itoa(pct)
				next.Fields["balance_pct"] = strconv.Itoa(100 - pct)
			case "sign":
				if next.Fields["confirmed"] != next.Fields["balance_qty"] {
					return "invalid_fields"
				}
			}
			return ""
		},
	}
}

func freightCost(object, unit, create, rate string, limit, maxRate int) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 4, Reserved: []string{"rated", "checked", "disputed"},
		States: map[string]string{"rated": "待对账", "checked": "已比对", "disputed": "差额待查", "posted": "对账完成", "noted": "差额已记录"},
		Labels: map[string]string{"expected": "应计金额（模拟元）", "variance": "差额（模拟元）", "comparison": "对账结果"},
		Steps: []Step{
			freightStart("rated", create, limit, freightNumber("rate", rate+"（模拟元）", 1, maxRate)),
			{From: "rated", Action: "inspect", To: "checked", Label: "核对汇总金额", Fields: []Field{freightNumber("reported", "报表金额（模拟元）", 0, limit*maxRate)}},
			{From: "checked", Action: "sign", To: "posted", Label: "确认账单相符", When: map[string]string{"comparison": "一致"}},
			{From: "checked", Action: "exception", To: "disputed", Label: "标记差额", When: map[string]string{"comparison": "不符"}},
			{From: "disputed", Action: "resolve", To: "noted", Label: "登记核查依据", Fields: []Field{freightChoice("basis", "差额原因", "数量差异", "费率差异", "期间差异")}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				amount := next.Quantity * freightValue(next, "rate")
				next.Fields["expected"] = strconv.Itoa(amount)
				recordVariance(next, freightValue(next, "reported")-amount)
			}
			return ""
		},
	}
}

func utilityAudit(object, unit, create, missing, inspect, resolve string, limit int) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: 4 * limit, Reserved: []string{"open", "checked", "pending"},
		States: map[string]string{"open": "待检查", "checked": "已清点", "pending": "待补核", "complete": "复核完成"},
		Labels: map[string]string{"initial_pass": "初次通过数", "coverage": "初次覆盖率（%）", "result": "初核结果"},
		Steps: []Step{
			freightStart("open", create, limit),
			{From: "open", Action: "inspect", To: "checked", Label: inspect, Fields: []Field{freightNumber("missing", missing+"（不超过总数）", 0, limit)}},
			{From: "checked", Action: "sign", To: "complete", Label: "确认全部通过", When: map[string]string{"result": "齐全"}},
			{From: "checked", Action: "rework", To: "pending", Label: "登记补核范围", When: map[string]string{"result": "待补"}},
			{From: "pending", Action: "reinspect", To: "complete", Label: resolve, Fields: []Field{freightNumber("verified", "复核数（须与待补数一致）", 1, limit)}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			switch c.Action {
			case "inspect":
				n := freightValue(next, "missing")
				if n > next.Quantity {
					return "invalid_fields"
				}
				next.Fields["initial_pass"] = strconv.Itoa(next.Quantity - n)
				next.Fields["coverage"] = strconv.Itoa((next.Quantity - n) * 100 / next.Quantity)
				next.Fields["result"] = "齐全"
				if n > 0 {
					next.Fields["result"] = "待补"
				}
			case "reinspect":
				if next.Fields["verified"] != next.Fields["missing"] {
					return "invalid_fields"
				}
			}
			return ""
		},
	}
}

func recordVariance(next *Record, diff int) {
	next.Fields["variance"] = strconv.Itoa(diff)
	next.Fields["comparison"] = "一致"
	if diff != 0 {
		next.Fields["comparison"] = "不符"
	}
}

func utilityDeviation(object, unit, planned, actual string, limit int) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 4, Reserved: []string{"declared", "compared", "investigating"},
		States: map[string]string{"declared": "待复核", "compared": "已比对", "investigating": "偏差待核实", "closed": "复核结束"},
		Labels: map[string]string{"variance": "实记减申报", "comparison": "比对结果", "observed": actual},
		Steps: []Step{
			freightStart("declared", "登记"+planned, limit),
			{From: "declared", Action: "inspect", To: "compared", Label: "录入" + actual, Fields: []Field{freightNumber("observed", actual, 0, limit*2)}},
			{From: "compared", Action: "sign", To: "closed", Label: "确认读数一致", When: map[string]string{"comparison": "一致"}},
			{From: "compared", Action: "exception", To: "investigating", Label: "标记偏差", When: map[string]string{"comparison": "不符"}},
			{From: "investigating", Action: "resolve", To: "closed", Label: "登记复核结论", Fields: []Field{freightChoice("reason", "偏差说明", "统计周期不同", "申报差异", "现场记录差异"), freightNumber("confirm", "二次核对值（须与实记一致）", 0, limit*2)}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				recordVariance(next, freightValue(next, "observed")-next.Quantity)
			}
			if c.Action == "resolve" && next.Fields["confirm"] != next.Fields["observed"] {
				return "invalid_fields"
			}
			return ""
		},
	}
}

func meterSheet(object, unit, planned string) Recipe {
	p := utilityDeviation(object, unit, planned, "表底差值", 5000)
	p.Steps[1].Label = "核算两期表底"
	p.Steps[1].Fields = []Field{freightNumber("opening", "期初读数", 0, 990000), freightNumber("closing", "期末读数（增量0至10000）", 0, 1000000)}
	check := p.Check
	p.Check = func(ctx Context, current *Record, c Command, next *Record) string {
		if c.Action == "inspect" {
			actual := freightValue(next, "closing") - freightValue(next, "opening")
			if actual < 0 || actual > 10000 {
				return "invalid_fields"
			}
			next.Fields["observed"] = strconv.Itoa(actual)
		}
		return check(ctx, current, c, next)
	}
	return p
}

func utilityEfficiency() Recipe {
	return Recipe{Object: "冷机能效核算单", Unit: "千瓦时", Capacity: 20000, Reserved: []string{"logged", "calculated"},
		States: map[string]string{"logged": "已登记耗电量", "calculated": "已计算能效比", "verified": "能效比已复核"},
		Labels: map[string]string{"cop": "制冷量与耗电量之比（百分数，向下取整）"},
		Steps: []Step{
			freightStart("logged", "登记耗电量", 5000),
			{From: "logged", Action: "inspect", To: "calculated", Label: "核对同期制冷量", Fields: []Field{freightNumber("cooling", "制冷量（千瓦时）", 0, 30000)}},
			{From: "calculated", Action: "sign", To: "verified", Label: "复核能效比", Fields: []Field{freightNumber("verified_cop", "复算比值（百分数）", 0, 3000000)}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				next.Fields["cop"] = strconv.Itoa(freightValue(next, "cooling") * 100 / next.Quantity)
			}
			if c.Action == "sign" && next.Fields["verified_cop"] != next.Fields["cop"] {
				return "invalid_fields"
			}
			return ""
		},
	}
}
