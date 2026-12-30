package bizsim

import "strconv"

var plantGroups = []string{
	"factory", "production", "quality", "ics", "historian", "maintenance",
	"robotics", "process", "machining", "additive", "electronics", "semiconductor",
	"textile", "automotive", "packaging", "metals", "mining", "paper",
}

func init() {
	for _, group := range plantGroups {
		RegisterDomain(group, plantProfile)
	}
}

// Bind only projected resources. Never infer a workflow from a display
// name, an external input or an unrecognized member of the same group.
func plantProfile(info ResourceInfo) Recipe {
	p := plantBase(info)
	switch info.ID {
	case "production-lot-transfer":
		return plantReceiving(p)
	case "production-backlog":
		return plantCarry(p)
	case "semiconductor-queue":
		return plantCarrier(p)
	case "automotive-marriage":
		return plantPairing(p)
	case "mining-ore":
		return plantDryWeight(p)
	case "quality-release":
		return plantWithhold(p)
	case "factory-tool-life", "ics-drive-hours":
		return plantWear(p, info.ID == "ics-drive-hours")
	case "factory-machine-hours", "robotics-arm-runtime":
		return plantDowntime(p, info.ID == "robotics-arm-runtime")
	case "factory-plant-efficiency":
		return plantCatchup(p)
	case "maintenance-labor":
		return plantLabor(p)
	case "textile-loom":
		return plantLoom(p)
	case "process-weighbridge":
		return plantWeighCheck(p)
	case "mining-haul", "factory-agv-fleet", "robotics-mobile-fleet", "mining-fleet":
		return plantRedelivery(p)
	case "maintenance-inspection-round", "electronics-stencil", "historian-backfill", "mining-restoration", "ics-alarm-summary":
		return plantRevisit(p)
	case "packaging-labels", "automotive-trim", "additive-post", "paper-packing", "electronics-reflow":
		return plantReject(p, p.Unit)
	case "mining-screens":
		return plantReclassify(p, "粗料复筛转细料")
	case "quality-nonconforming":
		return plantReclassify(p, "装配问题复核转外观")
	case "semiconductor-yield":
		return plantReclassify(p, "复测转良品")
	case "machining-chips", "metals-scrap", "packaging-reject", "quality-disposition":
		return plantRecovery(p)
	case "process-batch-yield", "process-mass-balance", "mining-concentrate":
		return plantLoss(p)
	case "semiconductor-bins":
		return plantBins(p)
	case "ics-fieldbus", "robotics-gripper", "semiconductor-probe":
		return plantRetries(p)
	case "maintenance-repair-time", "paper-breaks", "additive-failures":
		return plantTiming(p, false)
	case "packaging-throughput", "mining-crusher", "process-material-flow", "robotics-pick-rate":
		return plantTiming(p, true)
	case "historian-trend-window", "ics-motor-load", "machining-spindle":
		return plantSampleWindow(p)
	case "ics-io-quality", "historian-quality-flags", "robotics-vision":
		return plantSamples(p)
	case "quality-surface", "quality-inspection-plan", "electronics-optical", "automotive-alignment", "automotive-torque":
		return plantBench(p, 1)
	case "machining-tolerance", "additive-scan", "textile-color", "quality-fit-check":
		return plantRemeasure(p)
	case "metals-surface", "textile-inspection", "packaging-codes", "packaging-seal", "electronics-placement":
		return plantSort(p)
	case "production-work-cell":
		return plantSupply(p, "production-kit-issue", "预留已发料包")
	case "semiconductor-assembly":
		return plantSupply(p, "semiconductor-probe", "预留已测试良品")
	case "packaging-pallets":
		return plantSupply(p, "packaging-cartons", "预留已装整箱")
	case "production-shift-log":
		return plantLane(p, "shift")
	case "packaging-run":
		return plantLane(p, "pack_line")
	case "packaging-cartons", "production-packing", "process-bagging":
		return plantTail(p)
	case "metals-shipping", "textile-stock", "paper-warehouse", "additive-dispatch", "mining-stockpile":
		return plantRemainder(p, true)
	case "production-kit-issue", "electronics-components", "packaging-film", "packaging-release", "automotive-release":
		return plantRemainder(p, false)
	case "maintenance-repair-tickets", "maintenance-service-due":
		return plantCrew(p)
	}
	return p
}

func plantBase(info ResourceInfo) Recipe {
	switch info.ID {
	case "production-lot-transfer":
		return plantTransfer("工序交接批", "件", 60)
	case "production-backlog":
		return plantRun("积压排产批", "件", 60, "排入班次", "登记完工")
	case "production-work-cell":
		return plantRun("工序在制批", "件", 60, "分配工位", "移交完工件")
	case "production-shift-log":
		return plantIntake(plantRun("交班产量单", "件", 100, "确认班次", "核销产量"),
			plantChoice("shift", "交班班次", "甲班", "乙班"))
	case "production-kit-issue":
		return plantDispatch("配套料包", "套", 60, "齐套复核", "分批发料")
	case "production-packing":
		return plantPack("成品装箱批", "件", 200, 10, "箱")
	case "factory-tool-life":
		return plantHours("刀具寿命台账", "循环", 1000, "已用循环", "可用循环")
	case "factory-machine-hours":
		return plantHours("设备班次工时", "分钟", 720, "运行分钟", "停机分钟")
	case "factory-plant-efficiency":
		return plantHours("班产定额", "件", 5000, "实际产量", "产能缺口")
	case "factory-agv-fleet":
		return plantTransfer("厂内转运车次", "辆", 12)
	case "quality-inspection-plan":
		return plantInspect("全检批次", "件", 60, "初检缺陷数", "返修")
	case "quality-surface":
		return plantInspect("外观抽检批", "件", 60, "外观不良件", "表面返修")
	case "quality-fit-check":
		return plantInspect("装配匹配批", "套", 60, "不适配套数", "重新选配")
	case "quality-nonconforming":
		return plantSplit("缺陷分类批", "件", 60, "外观不良", "装配不良", "分送处置")
	case "quality-disposition":
		return plantSplit("返工处置批", "件", 60, "修复件数", "报废件数", "确认处置")
	case "quality-release":
		return plantInspect("放行复核单", "件", 60, "需扣留件", "复核整改")
	case "quality-traceability":
		return plantSerial("成品追溯段", "件", 60, "绑定序列")
	case "quality-certificates":
		return plantSerial("检验报告号段", "份", 60, "签发报告")
	case "ics-motor-load":
		return plantTrend("电机负载样本", "千瓦", 200)
	case "ics-drive-hours":
		return plantHours("驱动时长记录", "小时", 3500, "累计运行小时", "保养余时")
	case "ics-fieldbus":
		return plantSplit("离线帧统计", "帧", 2000, "一次接收", "重试帧数", "复核帧数")
	case "ics-io-quality":
		return plantInspect("输入输出采样组", "点", 192, "不确定点", "复核质量码")
	case "ics-alarm-summary":
		return plantIntake(plantReview("历史告警组", "条", 40, "认领复核", "确认告警", "归档摘要"),
			plantChoice("category", "历史记录类型", "离线", "读数异常", "采样缺口"))
	case "historian-trend-window":
		return plantTrend("历史趋势窗口", "读数", 1000)
	case "historian-quality-flags":
		return plantInspect("历史质量样本", "条", 500, "可疑样本", "核对原始标记")
	case "historian-backfill":
		return plantReview("离线缺口清单", "段", 24, "核对缺口", "登记补录", "验收补录")
	case "maintenance-service-due":
		return plantRepair("到期保养批", "台", 8, "安排保养", "登记保养工时")
	case "maintenance-repair-tickets":
		return plantRepair("检修批次", "台", 16, "派驻检修组", "登记完修工时")
	case "maintenance-inspection-round":
		return plantReview("巡检路线", "处", 21, "领取路线", "记录点检", "关闭巡检")
	case "maintenance-repair-time":
		return plantRate("修复时长样本", "台", 16, "累计修复分钟", "平均分钟/台", false)
	case "maintenance-labor":
		return plantHours("维修班组工时", "小时", 48, "纠正工时", "预防工时")
	case "robotics-arm-runtime":
		return plantHours("机械臂工时样本", "分钟", 360, "动作分钟", "空闲分钟")
	case "robotics-gripper":
		return plantSplit("夹持循环记录", "次", 2000, "成功抓取", "漏抓", "核对循环")
	case "robotics-mobile-fleet":
		return plantTransfer("搬运班组", "辆", 8)
	case "robotics-vision":
		return plantIntake(plantInspect("离线定位样本", "帧", 400, "偏移帧数", "标记纠偏"),
			plantChoice("sample", "样本来源", "拾取前", "放置后"))
	case "robotics-pick-rate":
		return plantRate("拾取节拍样本", "件", 2000, "有效分钟", "每分钟拾取件数", true)
	case "process-material-flow":
		return plantRate("进料流量记录", "千克", 8000, "计量小时", "每小时进料千克", true)
	case "process-mass-balance":
		return plantSplit("物料收支批", "千克", 20000, "产出净重", "损耗重量", "平衡确认")
	case "process-batch-yield":
		return plantSplit("成品收率批", "千克", 20000, "成品重量", "非成品重量", "核准收率")
	case "process-bagging":
		return plantPack("成品装袋批", "千克", 2000, 25, "袋")
	case "process-weighbridge":
		return plantWeigh()
	case "machining-chips":
		return plantSplit("切屑回收批", "千克", 90, "回收重量", "废弃重量", "回收交接")
	case "machining-spindle":
		return plantTrend("主轴负载样本", "百分比", 100)
	case "machining-tolerance":
		return plantInspect("公差检验批", "件", 120, "超差件数", "尺寸返修")
	case "additive-post":
		return plantRun("样件后处理批", "件", 48, "分配抛光工位", "完成抛光")
	case "additive-scan":
		return plantInspect("样件扫描批", "件", 48, "偏差超限件", "重新整形")
	case "additive-dispatch":
		return plantIntake(plantDispatch("打印样件批", "件", 48, "核对样件", "样件发放"),
			plantChoice("purpose", "样件用途", "外观评审", "装配验证", "留样"))
	case "additive-failures":
		return plantRate("打印中断记录", "次", 20, "延误总分钟", "平均每次延误分钟", false)
	case "electronics-components":
		return plantDispatch("板卡配料批", "板", 48, "核对元件包", "领用元件")
	case "electronics-placement":
		return plantInspect("贴片抽检批", "点", 500, "偏位点数", "贴片返修")
	case "electronics-stencil":
		return plantReview("钢网检查批", "张", 10, "安排检查", "登记清洁", "复验钢网")
	case "electronics-reflow":
		return plantRun("过板记录批", "板", 48, "分配批次", "登记过板")
	case "electronics-optical":
		p := plantInspect("光学检验批", "板", 48, "标记异常板", "复核焊点")
		p.Labels["passes"] = "上游过板趟数"
		return p
	case "electronics-serial":
		return plantSerial("板卡序列段", "板", 48, "登记序列")
	case "semiconductor-queue":
		return plantRun("在制晶圆批", "片", 25, "分配批位", "登记出站")
	case "semiconductor-probe":
		return plantSplit("晶粒测试批", "颗", 12000, "良品晶粒", "不良晶粒", "锁定分选")
	case "semiconductor-yield":
		return plantSplit("晶圆良率统计批", "颗", 12000, "合格晶粒", "损失晶粒", "发布良率")
	case "semiconductor-assembly":
		return plantRun("合格晶粒封装批", "颗", 1000, "领用晶粒", "登记封装")
	case "semiconductor-bins":
		return plantSplit("封装分档批", "颗", 1000, "甲档晶粒", "乙档晶粒", "确认分档")
	case "textile-loom":
		return plantHours("织机班次", "台", 24, "在用台数", "空闲台数")
	case "textile-stock":
		return plantDispatch("布卷库存批", "卷", 69, "核对布卷库位", "布卷出库")
	case "textile-color":
		return plantIntake(plantInspect("色差复核批", "片", 30, "色差超限片", "重新配色"),
			plantChoice("standard", "对色基准", "原色样", "批次首样"))
	case "textile-inspection":
		return plantInspect("验布批", "米", 500, "不合格米数", "修整布面")
	case "automotive-marriage":
		return plantRun("总装合装批", "辆", 30, "安排合装位", "完成合装")
	case "automotive-torque":
		return plantInspect("紧固点复核批", "点", 120, "异常点数", "登记复紧")
	case "automotive-trim":
		return plantIntake(plantRun("内饰配装批", "套", 30, "领用内饰", "完成配装"),
			plantChoice("trim", "内饰套件", "织物", "复合面料"))
	case "automotive-alignment":
		return plantInspect("定位复核批", "辆", 30, "待调整车辆", "登记调整")
	case "automotive-release":
		return plantDispatch("整车放行批", "辆", 30, "核对放行凭单", "移交车场")
	case "packaging-run":
		return plantIntake(plantRun("包装生产批", "包", 480, "分配包装线", "完成包装"),
			plantChoice("pack_line", "包装线", "甲线", "乙线"))
	case "packaging-film":
		return plantDispatch("包装膜领料批", "米", 200, "核对膜卷", "领用包装膜")
	case "packaging-seal":
		return plantInspect("封口检验批", "包", 480, "封口缺陷包", "重新封装")
	case "packaging-labels":
		return plantRun("标签印制批", "张", 480, "核对版号", "完成贴标")
	case "packaging-codes":
		return plantInspect("条码核验批", "枚", 480, "不可读条码", "重新贴码")
	case "packaging-reject":
		return plantSplit("包装剔除批", "包", 480, "合格包数", "剔除包数", "确认剔除")
	case "packaging-cartons":
		return plantPack("外箱装填批", "包", 960, 24, "箱")
	case "packaging-pallets":
		return plantPack("托盘装载批", "箱", 100, 20, "托")
	case "packaging-throughput":
		return plantRate("包装节拍样本", "包", 3000, "有效生产分钟", "每分钟包数", true)
	case "packaging-release":
		return plantDispatch("包装出库批", "箱", 60, "复核整箱", "交运出库")
	case "metals-shipping":
		return plantDispatch("卷材发运批", "吨", 60, "核准卷重", "卷材交付")
	case "metals-scrap":
		return plantSplit("废料回用批", "千克", 1000, "回用重量", "废弃重量", "回收交账")
	case "metals-surface":
		return plantInspect("板面评级批", "卷", 12, "缺陷卷数", "板面修整")
	case "mining-ore":
		return plantRun("矿石产量批", "吨", 700, "确认采区", "登记产量")
	case "mining-haul":
		return plantTransfer("矿石转运批", "车次", 20)
	case "mining-crusher":
		return plantRate("破碎产能记录", "吨", 8400, "累计工时", "每小时产量", true)
	case "mining-screens":
		return plantSplit("筛分批", "吨", 700, "细料重量", "粗料重量", "分仓确认")
	case "mining-concentrate":
		return plantSplit("选矿批", "吨", 700, "精矿重量", "尾矿重量", "核对产量")
	case "mining-stockpile":
		return plantDispatch("堆场存料批", "吨", 700, "核准可发量", "分批出堆")
	case "mining-fleet":
		return plantTransfer("矿卡出勤批", "辆", 16)
	case "mining-restoration":
		return plantReview("复垦验收地块", "公顷", 23, "划分地块", "验收面积", "完成复垦")
	case "paper-packing":
		return plantIntake(plantRun("纸卷包装批", "卷", 114, "分配工位", "登记包卷"),
			plantChoice("wrapper", "外包装", "防潮膜", "牛皮纸"))
	case "paper-warehouse":
		return plantDispatch("成纸库位批", "卷", 114, "核对存纸", "纸卷发货")
	case "paper-breaks":
		return plantRate("断纸事件组", "次", 12, "累计恢复分钟", "平均恢复分钟", false)
	}
	return Recipe{}
}

func plantIntake(p Recipe, field Field) Recipe {
	p.Steps[0].Fields = []Field{field}
	return p
}

func plantStep(from, action, to, label string, fields ...Field) Step {
	return Step{From: from, Action: action, To: to, Label: label, Fields: fields}
}
func plantBegin(to, label string, limit int) Step {
	return Step{Action: "create", To: to, Label: label, Min: 1, Max: limit}
}
func plantPortion(from, action, to, label string, limit int) Step {
	return Step{From: from, Action: action, To: to, Label: label, Min: 1, Max: limit, Partial: true}
}
func plantNumber(key, label string, low, high int) Field {
	return Field{Key: key, Label: label, Min: low, Max: high}
}
func plantChoice(key, label string, opts ...string) Field {
	return Field{Key: key, Label: label, Options: opts}
}

// Values come from validated numeric fields, or earlier reducer calculations.
func plantInt(r *Record, key string) int {
	n, _ := strconv.Atoi(r.Fields[key])
	return n
}
