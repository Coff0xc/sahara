package bizsim

import "strconv"

func transitProfile(info ResourceInfo) Recipe {
	switch info.ID {
	case "logistics-dock-slots":
		return transitSlot("月台预约", "月台", "卸货开始", "月台释放", "东台", "西台")
	case "logistics-driver-shifts":
		return transitSlot("轮值排班", "班组", "登记接班", "登记交班", "一班", "二班")
	case "logistics-route-plans":
		return transitSlot("干线班次表", "班线", "登记出发", "到站销班", "北线", "南线")
	case "ports-berths":
		return transitSlot("泊位时段表", "泊位", "记录靠泊", "记录离泊", "散货泊位", "集装箱泊位")
	case "ports-calls":
		return transitSlot("靠港引航计划", "引航组", "登记引航开始", "确认引航结束", "甲组", "乙组")
	case "rail-departure":
		return transitSlot("班列发车计划", "发车窗口", "登记编组就绪", "登记发车", "一股道", "二股道")
	case "transport-airport-gates":
		return transitSlot("机位占用计划", "机位", "登记靠位", "确认离位", "近机位", "远机位")
	case "logistics-depot-throughput":
		return transitTransfer("分拨作业批", "件", "登记到货", "核定单轮分拣件数", "按轮登记分拣", "移交出站区", 240, 60)
	case "logistics-pallet-returns":
		return transitTransfer("托盘回收批", "板", "登记应还托盘", "核定单车回收量", "登记本车回收", "办理回库", 80, 20)
	case "ports-gate":
		return transitTransfer("集卡进出记录", "车", "登记入场车辆", "登记每批可核销车数", "核销出场车辆", "核清进出记录", 60, 10)
	case "rail-arrival":
		return transitTransfer("到站编组记录", "辆", "登记到站车数", "核对分组车数上限", "登记分组解编", "移交货场", 60, 15)
	case "rail-return":
		return transitTransfer("空车回送清单", "辆", "登记待回空车", "核对每列可编车数", "登记本列回送", "确认接收空车", 90, 30)
	case "rail-unload":
		return transitTransfer("卸货短驳单", "吨", "登记卸车吨位", "核定短驳车载重", "登记本车转运", "收货点签收", 120, 20)
	case "aviation-bag-drop":
		return transitTransfer("行李托运批", "件", "登记托运件数", "核对单车装载上限", "按车交运行李", "确认装运清单", 180, 30)
	case "aviation-transfer":
		return transitTransfer("中转行李交接单", "件", "登记中转件数", "核对单柜容量", "登记本柜转交", "衔接航段签收", 120, 24)
	case "maritime-delivery":
		return transitTransfer("海运交付回单", "箱", "登记提单箱数", "核定单批提箱上限", "登记分批提箱", "签回交付单", 150, 30)
	case "logistics-delivery-performance":
		return transitDuration("配送时效对照单", "约定送达时长", "实际配送时长", 1440)
	case "ports-dwell":
		return transitDuration("港区停留核算单", "计划停留时长", "实计停留时长", 2880)
	case "rail-dwell":
		return transitDuration("编组停留统计单", "计划编组时长", "实计编组时长", 360)
	case "aviation-ground-time":
		return transitDuration("过站保障核时单", "计划过站时长", "实计过站时长", 180)
	case "coldchain-doors":
		return transitDuration("库门使用时长单", "计划开门时长", "累计开门时长", 60)
	case "coldchain-exceptions", "coldchain-crossdock", "coldchain-readings":
		return coldReview(info)
	case "coldchain-sensors":
		return utilityAudit("温度记录仪核验单", "台", "登记应校台数", "离线缺记录台数", "核对记录完整性", "补录校验凭证", 80)
	case "aviation-cleaning":
		return utilityAudit("客舱保洁检查表", "区", "登记保洁分区", "未通过分区数", "抽查清洁结果", "登记返清复验", 20)
	case "maritime-documents":
		return utilityAudit("海运单证清单", "份", "登记应交单证", "待补单证数", "核对单证齐套性", "核验补交单证", 100)
	case "ports-customs":
		return utilityAudit("通关进度清单", "票", "登记申报票数", "待补件票数", "核对回执", "复核补件回执", 100)
	case "aviation-punctuality":
		return freightBalance("放行准点统计", "班", "登记计划班数", "延误班数", "准点班数", "核对延误记录", "确认准点率", 180)
	case "aviation-movements":
		return freightBalance("航班起降班次表", "班", "登记起降总班数", "降落班数", "起飞班数", "核对降落记录", "确认起降构成", 240)
	case "aviation-boarding":
		return freightBalance("登机人数统计", "人次", "登记应登机人数", "未登机人数", "已登机人数", "核对未登机数", "确认登机率", 400)
	case "ports-yard":
		return freightBalance("堆场箱位表", "箱位", "登记总箱位", "占用箱位", "可用箱位", "复核堆存", "确认余位", 500)
	case "maritime-cargo":
		return freightBalance("货类分布表", "吨", "登记总货量", "散货吨数", "非散货吨数", "复核货类", "确认货类占比", 1000)
	case "transport-bicycle-docks":
		return freightBalance("单车停靠表", "位", "登记车桩总数", "已停靠数", "可停靠数", "复点单车", "核定空位", 120)
	case "transport-parking-zones":
		return freightBalance("停车分区余位表", "车位", "登记分区泊位", "占用泊位", "剩余泊位", "核对占用", "确认可用泊位", 600)
	case "transport-route-occupancy":
		return freightBalance("线路载客台账", "人次", "登记核定运力", "空余座位", "载客量", "核对空余座位", "确认满载率", 180)
	case "transport-station-flow":
		return freightBalance("车站客流分布", "人次", "登记进出站合计", "进站人次", "出站人次", "核对进站计数", "确认进出构成", 2000)
	case "maritime-freight":
		return freightCost("海运运费核算单", "箱", "登记承运箱数", "每箱运费", 160, 2000)
	case "transport-fare-collection":
		return freightCost("票务对账单", "张", "登记售票数", "单票票价", 600, 50)
	case "transport-toll-transactions":
		return freightCost("通行汇总单", "车次", "登记同档通行车次", "每车次费额", 800, 100)
	case "ports-weighing":
		return transitWeight()
	}
	return Recipe{}
}

// Each synthetic resource has its own one-day planning board. Reservations
// are half-open intervals; cancellation and recorded checkout release them.
func transitSlot(object, resource, begin, end, a, b string) Recipe {
	return Recipe{Object: object, Unit: "小时", Capacity: 48, Reserved: []string{"booked", "in_use"},
		States: map[string]string{"open": "待排期", "booked": "已排期", "in_use": "已开始", "done": "已结束", "cancelled": "已取消"},
		Labels: map[string]string{"finish": "结束时刻（时）"},
		Steps: []Step{
			freightStart("open", "申请占用时长", 8),
			{From: "open", Action: "assign", To: "booked", Label: "安排当日时段", Fields: []Field{freightChoice("lane", resource, a, b), freightNumber("start", "开始时刻（结束不得晚于24时）", 0, 23)}},
			{From: "booked", Action: "checkin", To: "in_use", Label: begin},
			{From: "in_use", Action: "checkout", To: "done", Label: end},
			{From: "booked", Action: "cancel", To: "cancelled", Label: "撤销预约"},
		},
		Check: func(ctx Context, _ *Record, c Command, next *Record) string {
			if c.Action != "assign" {
				return ""
			}
			start := freightValue(next, "start")
			finish := start + next.Quantity
			if finish > 24 {
				return "invalid_fields"
			}
			for _, other := range ctx.Records {
				if (other.State == "booked" || other.State == "in_use") && other.Fields["lane"] == next.Fields["lane"] &&
					start < freightValue(&other, "finish") && freightValue(&other, "start") < finish {
					return "state_conflict"
				}
			}
			next.Fields["finish"] = strconv.Itoa(finish)
			return ""
		},
	}
}

func transitTransfer(object, unit, create, limit, transfer, finish string, total, batch int) Recipe {
	// A completed transfer frees handling capacity before receipt review.
	return Recipe{Object: object, Unit: unit, Capacity: total * 3, Reserved: []string{"arrived", "allocated"},
		States: map[string]string{"arrived": "待分批", "allocated": "分批办理中", "transferred": "待核收", "signed": "已核收"},
		Labels: map[string]string{"trips": "已办批次", "min_trips": "最少批次"},
		Steps: []Step{
			freightStart("arrived", create, total),
			{From: "arrived", Action: "allocate", To: "allocated", Label: limit, Fields: []Field{freightNumber("batch_limit", "每批上限（"+unit+"，整单至多32批）", 1, batch)}},
			freightPart("allocated", "handover", "transferred", transfer+"（不超过每批上限）", batch),
			{From: "transferred", Action: "sign", To: "signed", Label: finish},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			n := freightValue(next, "batch_limit")
			switch c.Action {
			case "allocate":
				trips := (next.Quantity + n - 1) / n
				if trips > 32 {
					return "invalid_fields"
				}
				next.Fields["min_trips"] = strconv.Itoa(trips)
			case "handover":
				trips := freightValue(next, "trips") + 1
				if c.Quantity > n || freightValue(next, "remaining") > (32-trips)*n {
					return "invalid_quantity"
				}
				next.Fields["trips"] = strconv.Itoa(trips)
			}
			return ""
		},
	}
}

func transitDuration(object, plan, actual string, limit int) Recipe {
	return Recipe{Object: object, Unit: "分钟", Capacity: 4 * limit, Reserved: []string{"planned", "measured", "explained"},
		States: map[string]string{"planned": "待核时", "measured": "时长已比对", "explained": "已登记超时原因", "done": "核时完成"},
		Labels: map[string]string{"overrun": "超时分钟", "timing": "核时结果"},
		Steps: []Step{
			freightStart("planned", "登记"+plan, limit),
			{From: "planned", Action: "inspect", To: "measured", Label: "核对实际记录", Fields: []Field{freightNumber("minutes", actual+"（分钟）", 1, limit*3)}},
			{From: "measured", Action: "sign", To: "done", Label: "确认按时", When: map[string]string{"timing": "按时"}},
			{From: "measured", Action: "exception", To: "explained", Label: "登记超时原因", When: map[string]string{"timing": "超时"}, Fields: []Field{freightChoice("delay", "原因", "等待交接", "排队积压", "作业延长")}},
			{From: "explained", Action: "resolve", To: "done", Label: "复核超时记录"},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				late := max(0, freightValue(next, "minutes")-next.Quantity)
				next.Fields["overrun"] = strconv.Itoa(late)
				next.Fields["timing"] = "按时"
				if late > 0 {
					next.Fields["timing"] = "超时"
				}
			}
			return ""
		},
	}
}

func transitWeight() Recipe {
	return Recipe{Object: "箱重核验单", Unit: "千克", Capacity: 120000, Reserved: []string{"declared", "weighed"},
		States: map[string]string{"declared": "待称重", "weighed": "已核重", "signed": "净重一致", "disputed": "已移交差异复核"},
		Labels: map[string]string{"net": "实测净重", "delta": "净重差额", "result": "核重结论"},
		Steps: []Step{
			freightStart("declared", "登记申报净重", 30000),
			{From: "declared", Action: "inspect", To: "weighed", Label: "核算净重", Fields: []Field{freightNumber("gross", "毛重（须高于皮重）", 2, 40000), freightNumber("tare", "皮重", 1, 10000)}},
			{From: "weighed", Action: "sign", To: "signed", Label: "确认净重", When: map[string]string{"result": "一致"}},
			{From: "weighed", Action: "exception", To: "disputed", Label: "移交重量差异", When: map[string]string{"result": "不符"}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				net := freightValue(next, "gross") - freightValue(next, "tare")
				if net <= 0 {
					return "invalid_fields"
				}
				next.Fields["net"] = strconv.Itoa(net)
				next.Fields["delta"] = strconv.Itoa(net - next.Quantity)
				next.Fields["result"] = "一致"
				if net != next.Quantity {
					next.Fields["result"] = "不符"
				}
			}
			return ""
		},
	}
}

func coldReview(info ResourceInfo) Recipe {
	object, unit, create, finish := "温度采样批", "次", "登记采样次数", "确认采样记录"
	if info.ID == "coldchain-crossdock" {
		object, unit, create, finish = "冷链越库批", "箱", "登记越库箱数", "移交越库单"
	}
	if info.ID == "coldchain-exceptions" {
		object, unit, create, finish = "温度异常复核单", "条", "登记待复核条数", "确认复核区间内"
	}
	return Recipe{Object: object, Unit: unit, Capacity: 480, Reserved: []string{"pending", "checked", "held"},
		States: map[string]string{"pending": "待核温", "checked": "已比对温区", "held": "已暂停交接", "accepted": "核温通过", "reviewed": "隔离记录已归档"},
		Labels: map[string]string{"band_result": "温区比对"},
		Steps: []Step{
			freightStart("pending", create, 120, freightChoice("band", "模拟温区（℃）", "2至8", "15至25")),
			{From: "pending", Action: "inspect", To: "checked", Label: "核对全批温度范围", Fields: []Field{freightNumber("low", "最低温（℃）", 0, 40), freightNumber("high", "最高温（不得低于最低温）", 0, 40)}},
			{From: "checked", Action: "handover", To: "accepted", Label: finish, When: map[string]string{"band_result": "区间内"}},
			{From: "checked", Action: "exception", To: "held", Label: "标记超温并暂停交接", When: map[string]string{"band_result": "区间外"}},
			{From: "held", Action: "resolve", To: "reviewed", Label: "记录复核去向", Fields: []Field{freightChoice("review", "处置记录", "转隔离台账", "转退货复核")}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				low, high := freightValue(next, "low"), freightValue(next, "high")
				if low > high {
					return "invalid_fields"
				}
				a, b := 2, 8
				if next.Fields["band"] == "15至25" {
					a, b = 15, 25
				}
				next.Fields["band_result"] = "区间内"
				if low < a || high > b {
					next.Fields["band_result"] = "区间外"
				}
			}
			return ""
		},
	}
}
