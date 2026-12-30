package bizsim

import "strconv"

func init() {
	for _, group := range []string{"supply", "logistics", "transport", "ports", "maritime", "rail", "aviation", "coldchain", "energy", "grid", "utilities", "building", "water"} {
		RegisterDomain(group, freightProfile)
	}
}

// Explicit catalog IDs keep new projections read-only until their rules exist.
func freightProfile(info ResourceInfo) Recipe {
	p := freightBase(info)
	if len(p.Steps) == 0 {
		return p
	}
	switch info.Group {
	case "energy", "grid", "water", "utilities", "building":
		return utilityOperations(info.ID, p)
	case "supply":
		return supplyOperations(info.ID, p)
	default:
		return transitOperations(info.ID, p)
	}
}

// Extend a compiled recipe once, preserving all existing fields, commands
// and counters. The same guard drives discovery and admission of a step.
func freightCheck(p *Recipe, check func(Context, *Record, Command, *Record) string) {
	previous := p.Check
	p.Check = func(ctx Context, before *Record, cmd Command, next *Record) string {
		if previous != nil {
			if code := previous(ctx, before, cmd, next); code != "" {
				return code
			}
		}
		return check(ctx, before, cmd, next)
	}
}

func freightBase(info ResourceInfo) Recipe {
	switch info.ID {
	case "supply-replenishment":
		p := freightReserve("发出仓补货计划", "登记发出仓缺口", "锁定补货库存", "reserved", "已锁定补货", "stock", "分批备齐补货", "ready", "已备妥待装运")
		p.Steps[0].Fields = freightDestination()
		return p
	case "supply-allocation":
		p := freightReserve("订单分配单", "登记订单", "分配库存", "allocated", "已分配", "ship", "发料出库", "released", "已发料")
		p.States["verified"] = "已核单"
		p.Reserved = append(p.Reserved, "verified")
		p.Steps[2].From = "verified"
		p.Steps = append(p.Steps, Step{From: "allocated", Action: "inspect", To: "verified", Label: "核对拣货清单", Fields: []Field{freightChoice("pick", "拣货凭据", "整单清单", "合并清单")}})
		return p
	case "supply-packing":
		return freightLoad(true)
	case "logistics-manifest-review":
		return freightLoad(false)
	case "supply-dispatch":
		return freightDispatch()
	case "supply-returns":
		return freightReturns()
	case "supply-demand":
		return freightMaterials(false)
	case "supply-stock":
		return freightMaterials(true)
	}
	switch info.Group {
	case "energy", "grid", "water", "utilities", "building":
		return utilityProfile(info)
	default:
		return transitProfile(info)
	}
}

func freightMaterials(stock bool) Recipe {
	p := Recipe{Object: "物料需求测算", Unit: "件", Capacity: 480, Reserved: []string{"open", "calculated"},
		States: map[string]string{"open": "待核算", "calculated": "已计算净需求", "confirmed": "需求已核实"},
		Labels: map[string]string{"net": "待采购件数", "surplus": "满足需求后结余"},
		Steps: []Step{
			freightStart("open", "登记需求量", 120),
			{From: "open", Action: "inspect", To: "calculated", Label: "抵扣可用库存", Fields: []Field{freightNumber("on_hand", "现有件数", 0, 480)}},
			{From: "calculated", Action: "sign", To: "confirmed", Label: "复核净需求", Fields: []Field{freightNumber("confirmed", "待采购件数复核值", 0, 120)}},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				diff := next.Quantity - freightValue(next, "on_hand")
				if stock {
					diff = next.Quantity + freightValue(next, "inbound") - freightValue(next, "issued")
					if diff < 0 {
						return "invalid_fields"
					}
				} else {
					next.Fields["surplus"] = strconv.Itoa(max(0, -diff))
				}
				next.Fields["net"] = strconv.Itoa(max(0, diff))
			}
			if c.Action == "sign" && next.Fields["confirmed"] != next.Fields["net"] {
				return "invalid_fields"
			}
			return ""
		},
	}
	if stock {
		p.Object = "物料收发存台账"
		p.States["calculated"], p.States["confirmed"] = "已核算结存", "结存已确认"
		p.Labels = map[string]string{"net": "期末结存"}
		p.Steps[0] = freightStart("open", "登记期初结存", 240)
		p.Steps[1].Label = "登记本期收发"
		p.Steps[1].Fields = []Field{freightNumber("inbound", "入库件数", 0, 240), freightNumber("issued", "出库件数（不超过期初加本期入库）", 0, 480)}
		p.Steps[2].Label = "核对期末结存"
		p.Steps[2].Fields = []Field{freightNumber("confirmed", "实盘结存（须与期末结存一致）", 0, 480)}
	}
	return p
}

func freightChoice(key, label string, options ...string) Field {
	return Field{Key: key, Label: label, Options: options}
}

func freightDestination() []Field {
	return []Field{freightChoice("sku", "货品", "A-12", "B-14", "C-16"), freightChoice("zone", "补回原发出仓区", "常规区", "周转区")}
}

func freightNumber(key, label string, min, max int) Field {
	return Field{Key: key, Label: label, Min: min, Max: max}
}

// Numeric command fields have already passed the engine's decimal bounds.
func freightValue(r *Record, key string) int {
	n, _ := strconv.Atoi(r.Fields[key])
	return n
}

func freightStart(state, label string, max int, fields ...Field) Step {
	return Step{Action: "create", To: state, Label: label, Min: 1, Max: max, Fields: fields}
}

func freightPart(from, action, to, label string, max int) Step {
	return Step{From: from, Action: action, To: to, Label: label, Min: 1, Max: max, Partial: true}
}

func freightReserve(object, create, lock, held, heldLabel, action, release, done, doneLabel string) Recipe {
	return Recipe{
		Object: object, Unit: "件", Capacity: 480, Reserved: []string{"requested", held},
		States: map[string]string{"requested": "待分配", held: heldLabel, done: doneLabel, "cancelled": "已撤销"},
		Labels: map[string]string{"free_stock": "分配后余量"},
		Steps: []Step{
			freightStart("requested", create, 120, freightChoice("zone", "备货区", "常规区", "周转区")),
			{From: "requested", Action: "allocate", To: held, Label: lock, Fields: []Field{freightNumber("stock_count", "可用件数（须覆盖整单）", 1, 480)}},
			freightPart(held, action, done, release, 120),
			{From: "requested", Action: "cancel", To: "cancelled", Label: "撤销申请"},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "allocate" {
				free := freightValue(next, "stock_count") - next.Quantity
				if free < 0 {
					return "invalid_fields"
				}
				next.Fields["free_stock"] = strconv.Itoa(free)
			}
			return ""
		},
	}
}

// A packing plan uses the minimum number of containers for the selected
// specification. A partial last container must also appear on the receipt.
func freightLoad(packing bool) Recipe {
	object, create, pack, loaded, verify, verified := "装运清单", "登记待装件数", "按托位装载", "loaded", "清点实装托数", "verified"
	container := "托"
	if packing {
		object, create, pack, loaded, verify, verified = "发运装箱单", "登记待装箱件数", "选择箱规", "boxed", "复核实装箱数", "packed"
		container = "箱"
	}
	p := Recipe{Object: object, Unit: "件", Capacity: 480, Reserved: []string{"open", loaded},
		States: map[string]string{"open": "待装载", loaded: "待清点", verified: "已核实", "cancelled": "已撤销"},
		Labels: map[string]string{"containers": "应装" + container + "数", "last_load": "末" + container + "件数"},
		Steps: []Step{
			freightStart("open", create, 120),
			{From: "open", Action: "allocate", To: loaded, Label: pack, Fields: []Field{freightChoice("pack_size", "每"+container+"件数", "6", "12", "24")}},
			{From: loaded, Action: "inspect", To: verified, Label: verify, Fields: []Field{freightNumber("counted", "实装"+container+"数（须与应装一致）", 1, 20)}},
			{From: "open", Action: "cancel", To: "cancelled", Label: "撤销备装"},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			switch c.Action {
			case "allocate", "rework":
				size := freightValue(next, "pack_size")
				if size <= 0 {
					return "invalid_fields"
				}
				next.Fields["containers"] = strconv.Itoa((next.Quantity + size - 1) / size)
				next.Fields["last_load"] = strconv.Itoa((next.Quantity-1)%size + 1)
			case "inspect":
				if next.Fields["containers"] != next.Fields["counted"] {
					return "invalid_fields"
				}
			}
			return ""
		},
	}
	p.Steps = append(p.Steps, Step{From: loaded, Action: "rework", To: loaded, Label: "更改装载规格并重算末" + container, Fields: p.Steps[1].Fields})
	freightCheck(&p, func(_ Context, old *Record, c Command, n *Record) string {
		if c.Action == "rework" && n.Fields["pack_size"] == old.Fields["pack_size"] {
			return "invalid_fields"
		}
		return ""
	})
	if packing {
		p.Labels["zone"] = "上游备货区"
		p.Labels["pick"] = "拣货凭据"
	} else {
		p.Steps[0].Fields = freightDestination()
		p.States["handed"] = "已交接"
		p.Reserved = append(p.Reserved, verified)
		p.Steps = append(p.Steps, Step{From: verified, Action: "handover", To: "handed", Label: "交接装运清单", Fields: []Field{freightChoice("line", "承运线路", "干线", "支线")}})
	}
	return p
}

func freightDispatch() Recipe {
	return Recipe{Object: "发运交接单", Unit: "件", Capacity: 480, Reserved: []string{"pending", "scheduled", "dispatched"},
		States: map[string]string{"pending": "待配车", "scheduled": "已配车", "dispatched": "在途待签收", "delivered": "全部签收", "cancelled": "已撤销"},
		Labels: map[string]string{"space_left": "剩余载位（件）", "zone": "上游备货区", "pick": "拣货凭据", "pack_size": "每箱件数", "counted": "实装箱数"},
		Steps: []Step{
			freightStart("pending", "登记待发货件", 120),
			{From: "pending", Action: "assign", To: "scheduled", Label: "核定车辆运力", Fields: []Field{freightChoice("vehicle_load", "单车载位（件）", "20", "40", "60"), freightNumber("vehicles", "车数（总载位须覆盖整单）", 1, 6)}},
			{From: "scheduled", Action: "depart", To: "dispatched", Label: "登记发运", Fields: []Field{freightChoice("route", "配送方式", "直送", "经分拨站")}},
			freightPart("dispatched", "sign", "delivered", "登记本次签收", 120),
			{From: "scheduled", Action: "cancel", To: "cancelled", Label: "撤销发车计划"},
		},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "assign" {
				spare := freightValue(next, "vehicle_load")*freightValue(next, "vehicles") - next.Quantity
				if spare < 0 {
					return "invalid_fields"
				}
				next.Fields["space_left"] = strconv.Itoa(spare)
			}
			return ""
		},
	}
}

func freightReturns() Recipe {
	return Recipe{Object: "逆向物流分拣单", Unit: "件", Capacity: 480, Reserved: []string{"received", "sorted"},
		States: map[string]string{"received": "退件待清点", "sorted": "已分拣", "returned": "分类交接完成"},
		Steps: []Step{
			freightStart("received", "登记退件", 120),
			{From: "received", Action: "inspect", To: "sorted", Label: "分拣核对（合计须等于退件数）", Fields: []Field{freightNumber("restock", "可归库件数", 0, 120), freightNumber("isolated", "隔离件数", 0, 120)}},
			{From: "sorted", Action: "handover", To: "returned", Label: "移交归库", When: map[string]string{"has_hold": "否"}},
			{From: "sorted", Action: "handover", To: "returned", Label: "登记隔离件去向并移交", When: map[string]string{"has_hold": "是"}, Fields: []Field{freightChoice("hold_route", "隔离去向", "复检区", "返修区")}},
		},
		Labels: map[string]string{"has_hold": "含隔离件", "condition": "退货品相"},
		Check: func(_ Context, _ *Record, c Command, next *Record) string {
			if c.Action == "inspect" {
				n := freightValue(next, "isolated")
				if n+freightValue(next, "restock") != next.Quantity {
					return "invalid_fields"
				}
				next.Fields["has_hold"] = "否"
				if n > 0 {
					next.Fields["has_hold"] = "是"
				}
			}
			return ""
		},
	}
}
