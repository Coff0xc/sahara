package bizsim

import "strconv"

func plantRun(object, unit string, limit int, allocate, complete string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"running", "paused"},
		States: map[string]string{"planned": "待安排", "running": "加工中", "paused": "暂停待复核", "completed": "全部完工", "cancelled": "已撤销"},
		Labels: map[string]string{
			"processed": "累计完工", "remaining": "未完工", "passes": "累计过板趟数",
			"overburden": "伴生剥离量（吨）", "film_m": "包装膜用量（米）",
			"cycle_s": "标准合装工时（秒）", "wrapped_kg": "已包装纸卷净重（千克）",
		},
		Steps: []Step{
			plantBegin("planned", "登记"+object, limit),
			plantStep("planned", "allocate", "running", allocate),
			plantStep("planned", "cancel", "cancelled", "撤销计划"),
			plantPortion("running", "stock", "completed", complete, limit),
			plantStep("running", "exception", "paused", "登记停工", plantChoice("hold", "停工原因", "缺料", "待检", "交班")),
			plantStep("paused", "resolve", "running", "核准复工"),
		},
		Check: func(ctx Context, _ *Record, c Command, r *Record) string {
			if c.Action != "stock" {
				return ""
			}
			done := plantInt(r, "processed")
			switch ctx.Resource {
			case "electronics-reflow":
				r.Fields["passes"] = strconv.Itoa(2 * done)
			case "mining-ore":
				r.Fields["overburden"] = plantRatio(done*3, 2)
			case "packaging-run":
				r.Fields["film_m"] = plantRatio(done, 5)
			case "automotive-marriage":
				r.Fields["cycle_s"] = strconv.Itoa(done * 142)
			case "paper-packing":
				r.Fields["wrapped_kg"] = strconv.Itoa(done * 500)
			}
			return ""
		}}
}

func plantTransfer(object, unit string, limit int) Recipe {
	capacity := limit
	if unit != "辆" {
		capacity *= 2
	}
	return Recipe{Object: object, Unit: unit, Capacity: capacity, Reserved: []string{"allocated", "moving", "delayed", "arrived"},
		States: map[string]string{"planned": "待调度", "allocated": "已配运力", "moving": "在途", "delayed": "暂停交接", "arrived": "待接收", "received": "全量接收", "cancelled": "已撤销"},
		Labels: map[string]string{"tonnes": "核载吨数"},
		Steps: []Step{
			plantBegin("planned", "登记"+object, limit),
			plantStep("planned", "allocate", "allocated", "配发运力"),
			plantStep("allocated", "depart", "moving", "登记发运"),
			plantStep("allocated", "cancel", "cancelled", "退回调度"),
			plantStep("moving", "handover", "arrived", "移交接收区"),
			plantStep("moving", "exception", "delayed", "暂缓交接", plantChoice("hold", "异常", "通道占用", "接收区满")),
			plantStep("delayed", "resolve", "moving", "恢复转运"),
			plantStep("arrived", "sign", "received", "确认整批接收"),
		},
		Check: func(ctx Context, _ *Record, _ Command, r *Record) string {
			if ctx.Resource == "mining-haul" {
				r.Fields["tonnes"] = strconv.Itoa(r.Quantity * 70)
			}
			return ""
		}}
}

func plantDispatch(object, unit string, limit int, inspect, ship string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"pending", "held", "released"},
		States: map[string]string{"pending": "待核对", "held": "冻结待复盘", "released": "可发放", "shipped": "已发清", "cancelled": "已退库"},
		Labels: map[string]string{"processed": "累计发放", "remaining": "待发余量", "components": "已领元件数", "brackets": "支架领用数", "motors": "电机领用数", "packs": "可包装包数"},
		Steps: []Step{
			plantBegin("pending", "登记"+object, limit),
			plantStep("pending", "inspect", "released", inspect),
			plantStep("pending", "exception", "held", "冻结差异批", plantChoice("variance", "差异类别", "数量不符", "标识不符")),
			plantStep("held", "resolve", "pending", "复盘后重核"),
			plantStep("held", "cancel", "cancelled", "整批退库"),
			plantPortion("released", "ship", "shipped", ship, limit),
		},
		Check: func(ctx Context, _ *Record, c Command, r *Record) string {
			if c.Action != "ship" {
				return ""
			}
			done := plantInt(r, "processed")
			switch ctx.Resource {
			case "electronics-components":
				r.Fields["components"] = strconv.Itoa(120 * done)
			case "production-kit-issue":
				r.Fields["motors"] = strconv.Itoa(done)
				r.Fields["brackets"] = strconv.Itoa(done * 2)
			case "packaging-film":
				r.Fields["packs"] = strconv.Itoa(done * 5)
			}
			return ""
		}}
}

// Whole containers and loose pieces are recomputed from the cumulative
// quantity. A partial run can complete a previously open container.
func plantPack(object, unit string, limit, size int, container string) Recipe {
	p := plantRun(object, unit, limit, "领取包材", "登记装"+container+"量")
	p.Labels = map[string]string{"processed": "累计装入", "remaining": "待装数量", "per_container": "每" + container + "容量", "full": "整" + container + "数", "loose": "未满" + container + "余量"}
	p.Check = func(_ Context, _ *Record, _ Command, r *Record) string {
		n := plantInt(r, "processed")
		r.Fields["per_container"] = strconv.Itoa(size)
		r.Fields["full"] = strconv.Itoa(n / size)
		r.Fields["loose"] = strconv.Itoa(n % size)
		return ""
	}
	return p
}

func plantWeigh() Recipe {
	return Recipe{Object: "出场称重单", Unit: "千克", Capacity: 80000, Reserved: []string{"gross", "weighed"},
		States: map[string]string{"gross": "已登记毛重", "weighed": "待复核净重", "signed": "净重已签认", "voided": "作废"},
		Labels: map[string]string{"net": "出场净重（千克）"},
		Steps: []Step{
			plantBegin("gross", "登记毛重", 40000),
			plantStep("gross", "inspect", "weighed", "登记皮重", plantNumber("tare", "皮重（须低于毛重）", 0, 39999)),
			plantStep("weighed", "sign", "signed", "签认净重"),
			plantStep("weighed", "reopen", "gross", "申请重称"),
			plantStep("gross", "cancel", "voided", "作废称重单"),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "inspect" {
				net := r.Quantity - plantInt(r, "tare")
				if net <= 0 {
					return "invalid_count"
				}
				r.Fields["net"] = strconv.Itoa(net)
			}
			return ""
		}}
}
