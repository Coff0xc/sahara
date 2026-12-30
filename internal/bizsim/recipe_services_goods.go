package bizsim

import "strconv"

func serviceGoods(info ResourceInfo) Recipe {
	switch info.ID {
	case "hr", "education-internship-placements":
		return svcPlan(info.Name+"岗位批次", "岗", 48, 12,
			svcStart("requested", "待核编", "填报岗位需求", svcChoice("team", "岗位组", "运营", "设计", "技术")),
			svcMove("requested", "inspect", "verified", "编制已核", "核对编制"),
			svcMove("verified", "allocate", "open", "名额开放", "开放名额"),
			svcPart("open", "checkin", "filled", "到岗完毕", "登记到岗", 12))
	case "finance":
		return svcReview("报销凭证包", "张", "登记凭证", "勾稽票据", "不符张数", "补齐凭证", "归档凭证", 30)
	case "mes":
		return svcPlan("产线排程批", "件", 180, 60,
			svcStart("planned", "待排产", "登记排产量"),
			svcMove("planned", "allocate", "scheduled", "已排线", "排定线别", svcChoice("line", "产线", "L02", "L07")),
			svcMove("scheduled", "depart", "running", "模拟生产中", "开始批次"),
			svcPart("running", "handover", "finished", "完工", "登记完工量", 60))
	case "wms", "retail-stock-movement":
		return svcPlan(info.Name+"调拨单", "件", 180, 60,
			svcStart("requested", "待备货", "申请调拨", svcChoice("sku", "货品", "A-12", "B-14", "C-16"), svcChoice("zone", "发出仓区", "常规区", "周转区")),
			svcMove("requested", "allocate", "held", "库存已锁定", "锁定库存"),
			svcPart("held", "ship", "shipped", "已全数发出", "登记出库", 60),
			svcMove("shipped", "sign", "received", "收货完毕", "确认到货"))
	case "retail-pickup-orders":
		return svcPlan("门店自提包", "件", 80, 20,
			svcStart("requested", "待拣选", "登记自提需求"),
			svcMove("requested", "allocate", "picked", "已拣选", "分配提货区", svcChoice("zone", "货区", "常温", "冷藏")),
			svcMove("picked", "inspect", "ready", "待提取", "复核件数"),
			svcMove("ready", "sign", "collected", "已取走", "确认交接"),
			svcMove("ready", "cancel", "cancelled", "已撤回", "超期退架"))
	case "retail-returns-desk":
		return svcPlan("退回商品批", "件", 60, 20,
			svcStart("requested", "待验收", "登记退回"),
			svcMove("requested", "inspect", "checked", "已验货", "登记品相", svcChoice("condition", "品相", "完整", "包装破损", "待鉴别")),
			svcIf(svcMove("checked", "stock", "restocked", "已重新入库", "返架"), "condition", "完整"),
			svcIf(svcMove("checked", "exception", "isolated", "已隔离", "转隔离区"), "condition", "包装破损"),
			svcIf(svcMove("checked", "exception", "isolated", "已隔离", "转隔离区"), "condition", "待鉴别"))
	case "retail-coupon-campaign", "retail-loyalty-program", "web3-nft-collections":
		unit := map[string]string{"retail-coupon-campaign": "张", "retail-loyalty-program": "点", "web3-nft-collections": "份"}[info.ID]
		return svcPlan(info.Name+"配额", unit, 500, 100,
			svcStart("planned", "待确认", "拟定配额", svcChoice("round", "批期", "首批", "追加")),
			svcMove("planned", "allocate", "issued", "已分配", "分配演练额度"),
			svcPart("issued", "sign", "claimed", "已领完", "登记领取量", 100),
			svcMove("issued", "checkout", "expired", "已截止", "截止并收回余额"))
	case "retail-pos-checkouts":
		return svcPlan("模拟收银班次", "台", 8, 4,
			svcStart("requested", "待开台", "申请收银台"),
			svcMove("requested", "assign", "open", "营业中", "登记开台", svcChoice("shift", "班次", "早班", "晚班")),
			svcMove("open", "checkout", "counted", "已扎账", "登记小票量", svcCount("receipts", "小票数", 0, 500)),
			svcMove("counted", "sign", "closed", "已交班", "核对并交班"))
	case "retail-sales-summary":
		return svcReview("门店销售日报", "张", "汇集小票", "比对日报", "异常票数", "修正小票", "归档日报", 80)
	case "retail-basket-analysis":
		return svcSplit(svcPlan("购物篮样本", "篮", 240, 60,
			svcStart("pending", "待分析", "抽取购物篮"),
			svcMove("pending", "inspect", "classified", "已分组", "统计多件篮", svcCount("multi", "多件篮数", 0, 60)),
			svcMove("classified", "sign", "published", "已汇总", "确认购物篮构成")), "multi", "single", "单件篮数")
	case "agriculture-crop-plans", "agriculture-harvest-estimate":
		p := svcPlan(info.Name+"地块", "公顷", 120, 30,
			svcStart("planned", "待划分", "登记面积"),
			svcMove("planned", "allocate", "allocated", "已分区", "登记区域", svcChoice("plot", "分区", "东区", "西区")),
			svcMove("allocated", "inspect", "estimated", "已估产", "选择模拟单产", svcChoice("yield_kg", "每公顷千克数", "4500", "5500", "6000")),
			svcMove("estimated", "sign", "confirmed", "已确认", "确认估算"))
		p.Labels["estimate_kg"] = "预计总量（千克）"
		p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				rate, _ := strconv.Atoi(c.Fields["yield_kg"])
				next.Fields["estimate_kg"] = strconv.Itoa(rate * next.Quantity)
			}
			return ""
		}
		return p
	case "agriculture-grain-storage", "agriculture-seed-inventory":
		unit := "吨"
		if info.ID == "agriculture-seed-inventory" {
			unit = "袋"
		}
		return svcPlan(info.Name+"收发批", unit, 180, 60,
			svcStart("pending", "待收货", "登记入库量"),
			svcMove("pending", "stock", "stored", "在库", "分配仓区", svcChoice("bin", "仓区", "一仓", "二仓", "三仓")),
			svcPart("stored", "ship", "depleted", "已出清", "登记领用", 60))
	case "agriculture-produce-grading":
		return svcSplit(svcPlan("果蔬分级批", "箱", 180, 60,
			svcStart("pending", "待分级", "送交分级"),
			svcMove("pending", "inspect", "graded", "已分级", "统计一级品", svcCount("first", "一级箱数", 0, 60)),
			svcMove("graded", "stock", "stored", "已入库", "分级入库")), "first", "second", "二级箱数")
	case "agriculture-traceability-lots":
		return svcPlan("溯源包装批", "箱", 180, 60,
			svcStart("registered", "已登记", "建立溯源批", svcChoice("origin", "产区", "北区", "南区")),
			svcMove("registered", "inspect", "verified", "标签已核", "核对箱签"),
			svcPart("verified", "ship", "shipped", "发运完成", "逐批交运", 60))
	case "agriculture-equipment-bookings", "construction-crane-hours":
		return svcBooking(info.Name+"排班", "小时", 8, "预排工时", "开始计时", "结束班次")
	case "construction-budget-lines":
		return svcBudget("工程预算分项", "额度", "编列分项", "复核工程量", "登记进度消耗", 100)
	case "construction-change-orders":
		return svcPlan("工程变更包", "项", 30, 10,
			svcStart("submitted", "待评估", "提交变更", svcChoice("scope", "变更范围", "设计", "工序", "材料")),
			svcMove("submitted", "inspect", "assessed", "已评估", "评估工期", svcCount("days", "增补天数", 0, 30)),
			svcMove("assessed", "rework", "revised", "待重评", "退回修订"),
			svcMove("revised", "reinspect", "assessed", "已评估", "重评工期", svcCount("days", "增补天数", 0, 30)),
			svcMove("assessed", "sign", "approved", "变更已确认", "确认模拟变更"))
	case "construction-quality-checklist":
		return svcReview("施工验收单", "项", "提交验收", "核查验收项", "整改项数", "复核整改结果", "确认验收", 30)
	case "construction-survey-points":
		return svcReview("测量控制网", "点", "登记测点", "校核测点", "超差点数", "登记复测结果", "提交控制网", 40)
	}
	return Recipe{}
}
