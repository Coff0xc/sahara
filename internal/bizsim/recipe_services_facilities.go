package bizsim

import "strconv"

// Each of three independent windows has a hard limit. The scene also
// bounds total staffing across windows. Cancellation or checkout frees it.
func svcBooking(object, unit string, window int, open, arrive, finish string) Recipe {
	p := svcPlan(object, unit, window*3, window,
		svcStart("requested", "待排期", open),
		svcMove("requested", "allocate", "booked", "已留位", "锁定时段", svcChoice("slot", "时段", "第一场", "第二场", "第三场")),
		svcMove("booked", "checkin", "arrived", "使用中", arrive),
		svcMove("booked", "cancel", "cancelled", "已撤回", "释放预留"),
		svcMove("arrived", "checkout", "completed", "已完成", finish))
	p.Labels["slot_limit"] = "每场上限"
	p.Check = func(ctx Context, _ *Record, c Command, next *Record) string {
		if c.Action != "allocate" {
			return ""
		}
		total := next.Quantity
		for _, r := range ctx.Records {
			if (r.State == "booked" || r.State == "arrived") && r.Fields["slot"] == c.Fields["slot"] {
				total += r.Quantity
			}
		}
		if total > window {
			return "capacity_exceeded"
		}
		next.Fields["slot_limit"] = strconv.Itoa(window)
		return ""
	}
	return p
}

func svcArchive(object, unit, open, inspect, store string, limit int) Recipe {
	return svcPlan(object, unit, limit*4, limit,
		svcStart("received", "待编目", open),
		svcMove("received", "inspect", "indexed", "已编目", inspect, svcChoice("series", "目录分区", "甲", "乙", "丙")),
		svcPart("indexed", "stock", "archived", "已归档", store, limit))
}

func serviceFacilities(info ResourceInfo) Recipe {
	switch info.ID {
	case "gov-civic-appointments":
		return svcBooking("政务窗口预约", "名额", 8, "发起预约", "窗口签到", "确认受理")
	case "gov-permit-register":
		p := svcPlan("模拟事项登记单", "件", 32, 8,
			svcStart("submitted", "待检齐", "接收登记材料"),
			svcMove("submitted", "inspect", "reviewed", "已清点", "检查材料", svcChoice("docs", "材料情况", "齐全", "待补")),
			svcIf(svcMove("reviewed", "rework", "supplemented", "已补件", "登记补件"), "docs", "待补"),
			svcMove("supplemented", "reinspect", "complete", "已齐备", "确认补件齐备"),
			svcIf(svcMove("reviewed", "sign", "registered", "已登记", "登记入册"), "docs", "齐全"),
			svcMove("complete", "sign", "registered", "已登记", "登记入册"))
		p.Labels["slot"] = "预约场次"
		p.Labels["docs"], p.Labels["initial_docs"] = "当前材料情况", "初检材料情况"
		p.Check = func(_ Context, _ *Record, c Command, next *Record) string {
			switch c.Action {
			case "inspect":
				next.Fields["initial_docs"] = c.Fields["docs"]
			case "reinspect":
				next.Fields["docs"] = "齐全"
			}
			return ""
		}
		return p
	case "gov-grant-plans":
		return svcBudget("专项计划批", "额度", "编报专项", "核对计划表", "登记计划执行量", 80)
	case "gov-inspection-plans":
		return svcReview("巡查安排", "处", "登记巡查范围", "汇总巡查结果", "待复查处数", "复查销项", "归档巡查记录", 24)
	case "gov-records-archive":
		p := svcArchive("政务卷宗", "卷", "接收卷宗", "核对卷目", "登记入档", 8)
		p.Labels["slot"], p.Labels["docs"] = "预约场次", "归档材料情况"
		return p
	case "healthcare-clinic-slots":
		return svcBooking("门诊窗口排班", "名额", 8, "申请窗口时段", "登记到场", "结束窗口服务")
	case "healthcare-theater-bookings":
		return svcBooking("场地排班单", "小时", 8, "申请场地时段", "登记场地启用", "交还场地")
	case "healthcare-visit-counts":
		p := svcSplit(svcPlan("到场核对批", "人次", 80, 20,
			svcStart("pending", "待统计", "登记预约总量"),
			svcMove("pending", "inspect", "counted", "已清点", "清点到场数", svcCount("present", "到场人次", 0, 20)),
			svcMove("counted", "sign", "closed", "已汇总", "核对人次合计")), "present", "absent", "未到人次")
		p.Labels["slot"] = "预约场次"
		split := p.Check
		p.Check = func(ctx Context, cur *Record, c Command, next *Record) string {
			if c.Action == "inspect" && next.Fields["source_resource"] == "healthcare-clinic-slots" && c.Fields["present"] != strconv.Itoa(next.Quantity) {
				return "invalid_fields"
			}
			return split(ctx, cur, c, next)
		}
		return p
	case "healthcare-bed-availability", "education-residence-capacity":
		return svcPlan(info.Name+"分配批", "床", 60, 20,
			svcStart("requested", "待分床", "申请床位"),
			svcMove("requested", "allocate", "reserved", "已预留", "登记分区", svcChoice("area", "区域", "东区", "西区")),
			svcMove("reserved", "checkin", "occupied", "使用中", "确认启用"),
			svcMove("reserved", "cancel", "cancelled", "已撤回", "解除预留"),
			svcMove("occupied", "checkout", "dirty", "待清洁", "登记腾空"),
			svcPart("dirty", "clean", "ready", "已恢复", "清洁并释放", 20))
	case "healthcare-equipment-cycles":
		return svcPlan("设备使用台账", "次", 120, 30,
			svcStart("planned", "待分配", "预排使用次数"),
			svcMove("planned", "allocate", "allocated", "已排期", "分配设备组", svcChoice("pool", "设备组", "甲组", "乙组")),
			svcPart("allocated", "checkout", "recorded", "次数已核销", "登记使用次数", 30))
	case "healthcare-facility-workorders":
		return svcPlan("院务设施报修批", "处", 24, 6,
			svcStart("reported", "待派工", "登记设施类别", svcChoice("site", "区域", "公共区", "办公区")),
			svcMove("reported", "assign", "assigned", "已分派", "分派班组", svcChoice("crew", "班组", "一班", "二班")),
			svcMove("assigned", "resolve", "fixed", "待验收", "登记完工"),
			svcMove("fixed", "rework", "assigned", "已分派", "退回返工"),
			svcMove("fixed", "sign", "accepted", "已验收", "确认验收"))
	case "healthcare-referral-network", "hospitality-shuttle-routes":
		unit, object, send, receive := "份", "协同交接清单", "移交模拟清单", "回收签收联"
		if info.Group == "hospitality" {
			unit, object, send, receive = "座", "酒店接驳班次", "登记发车", "登记到站"
		}
		return svcPlan(object, unit, 56, 14,
			svcStart("planned", "待安排", "登记批次"),
			svcMove("planned", "assign", "assigned", "已分配", "分配路线", svcChoice("route", "路线", "东线", "西线")),
			svcMove("assigned", "depart", "sent", "在途", send),
			svcPart("sent", "sign", "received", "已交接", receive, 14))
	case "healthcare-imaging-queue", "healthcare-lab-turnaround", "research-observation-runs":
		return svcPlan(info.Name+"排期批", "批", 32, 8,
			svcStart("waiting", "排队中", "登记模拟批次"),
			svcMove("waiting", "assign", "running", "计时中", "分配处理窗口", svcChoice("desk", "窗口", "甲", "乙")),
			svcMove("running", "checkout", "timed", "已计时", "登记周转时间", svcCount("minutes", "周转分钟", 1, 720)),
			svcMove("timed", "sign", "closed", "已归档", "归档时效记录"))
	case "education-enrollment":
		return svcPlan("学期注册批", "人", 80, 20,
			svcStart("pending", "待查验", "登记名额", svcChoice("mode", "学习形式", "全日制", "非全日制")),
			svcMove("pending", "inspect", "verified", "已查验", "核对名额"),
			svcMove("verified", "sign", "enrolled", "已注册", "确认注册"))
	case "education-internship-placements":
		return serviceGoods(info)
	case "education-campus-events":
		return svcBooking("校园活动席位", "名额", 8, "申请活动场次", "活动签到", "登记离场")
	case "education-scholarship-funds":
		return svcBudget("奖学金计划", "名额", "申请名额", "核对名额", "登记模拟使用量", 20)
	case "education-assignment-summary":
		return svcReview("作业收交批", "份", "登记提交总数", "核对作业", "待补交份数", "登记补交", "分批登记批阅", 40)
	case "education-library-loans":
		return svcPlan("图书借阅批", "册", 100, 10,
			svcStart("requested", "待取书", "提交借阅量"),
			svcMove("requested", "checkout", "borrowed", "借阅中", "登记借出"),
			svcMove("borrowed", "extend", "renewed", "已续借", "续借一次"),
			svcMove("borrowed", "handover", "returning", "归还中", "发起归还"),
			svcMove("renewed", "handover", "returning", "归还中", "发起归还"),
			svcPart("returning", "stock", "returned", "已还清", "登记还书上架", 10))
	case "hospitality-restaurant-seating":
		return svcBooking("用餐席位", "位", 12, "申请餐位", "登记入席", "清台释放")
	case "hospitality-linen-inventory":
		p := svcPlan("客房布草周转批", "套", 96, 24,
			svcStart("returned", "待清点", "接收退房布草"),
			svcMove("returned", "inspect", "counted", "已清点", "确认送洗类别", svcChoice("wash", "洗涤批别", "常规", "单独")),
			svcMove("counted", "clean", "washed", "待入库", "登记洗毕"),
			svcPart("washed", "stock", "stored", "已入净库", "清点入库", 24))
		p.Labels["room_type"] = "来源房型"
		return p
	case "research-compute-awards":
		return svcBudget("算时配额单", "核时", "申请核时", "核对用量计划", "登记已用核时", 240)
	case "research-grant-ledger":
		return svcBudget("研究经费计划", "额度", "编列课题额度", "核对执行依据", "记录已用额度", 80)
	case "research-lab-capacity":
		return svcBooking("研究工位预约", "席", 6, "申请工位", "登记入座", "释放工位")
	case "research-sample-archive":
		return svcArchive("观测样本文件", "份", "提交观测文件", "核对目录", "分批入库", 60)
	case "research-notebook-index":
		return svcArchive("研究笔记目录", "篇", "接收笔记", "编制索引", "归入笔记库", 24)
	case "research-dataset-versions":
		return svcReview("数据版本记录", "条", "提交版本批", "验证记录", "不符条数", "修订版本", "封存版本", 100)
	case "research-publication-review":
		return svcReview("论文评审批", "篇", "登记稿件", "汇总意见", "待修稿数", "登记修订", "归档评审", 12)
	}
	return Recipe{}
}
