package bizsim

import "strconv"

func transitOperations(id string, p Recipe) Recipe {
	switch id {
	case "ports-weighing":
		p.States["reweighed"] = "已复磅待核"
		p.Reserved = append(p.Reserved, "reweighed")
		p.Labels["corrected_net"] = "复磅净重"
		p.Labels["recheck"] = "复磅结论"
		p.Steps = append(p.Steps,
			Step{From: "weighed", Action: "reinspect", To: "reweighed", Label: "沿用原皮重复磅", When: map[string]string{"result": "不符"}, Fields: []Field{freightNumber("new_gross", "复磅毛重（高于原皮重）", 2, 40000)}},
			Step{From: "reweighed", Action: "sign", To: "signed", Label: "确认复磅吻合", When: map[string]string{"recheck": "一致"}},
			Step{From: "reweighed", Action: "exception", To: "disputed", Label: "双次不符转复核", When: map[string]string{"recheck": "不符"}})
		freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
			if c.Action == "reinspect" {
				net := freightValue(n, "new_gross") - freightValue(n, "tare")
				if net <= 0 {
					return "invalid_fields"
				}
				n.Fields["corrected_net"] = strconv.Itoa(net)
				n.Fields["recheck"] = "不符"
				if net == n.Quantity {
					n.Fields["recheck"] = "一致"
				}
			}
			return ""
		})
	case "coldchain-sensors", "maritime-documents", "ports-customs":
		return auditRecovery(p, true)
	case "aviation-cleaning":
		return auditRecovery(p, false)
	case "maritime-freight", "transport-toll-transactions", "transport-fare-collection":
		return costAdjustment(p)
	case "transport-parking-zones", "ports-yard":
		return positionHold(p, "预留空位", "取消预留")
	case "transport-bicycle-docks":
		return balanceMovement(p, "登记还车", "登记取车")
	case "transport-route-occupancy":
		return balanceMovement(p, "到站下车", "到站上车")
	case "aviation-boarding":
		return balanceMovement(p, "撤销登机", "补登实际登机人数")
	case "aviation-punctuality", "transport-station-flow", "aviation-movements", "maritime-cargo":
		return accountComposition(p, id)
	case "logistics-dock-slots", "ports-berths", "transport-airport-gates", "logistics-driver-shifts", "logistics-route-plans", "ports-calls", "rail-departure":
		return reviseSlot(p, id)
	case "rail-unload", "rail-arrival", "rail-return", "logistics-depot-throughput", "ports-gate":
		return regroupTransfer(p, id)
	case "aviation-bag-drop", "aviation-transfer", "logistics-pallet-returns", "maritime-delivery":
		return holdTransfer(p, id)
	case "ports-dwell", "rail-dwell", "aviation-ground-time", "logistics-delivery-performance", "coldchain-doors":
		return delayReview(p, id)
	case "coldchain-exceptions", "coldchain-crossdock", "coldchain-readings":
		return thermalReview(p, id)
	}
	return p
}

func accountComposition(p Recipe, id string) Recipe {
	labels := map[string][]string{
		"aviation-punctuality":   {"始发延误", "前序延误"},
		"aviation-movements":     {"到港终到", "到港经停"},
		"transport-station-flow": {"直进站", "换乘进站"},
		"maritime-cargo":         {"干散货", "液散货"},
	}[id]
	p.Labels["detail_total"] = "已细分数量"
	p.States["itemized"] = "待核分项"
	p.Reserved = append(p.Reserved, "itemized")
	p.Steps = append(p.Steps,
		Step{From: "counted", Action: "reinspect", To: "itemized", Label: "分项复核：" + p.Steps[1].Label, Fields: []Field{freightNumber("first_kind", labels[0], 0, p.Steps[0].Max), freightNumber("second_kind", labels[1], 0, p.Steps[0].Max)}},
		Step{From: "itemized", Action: "resolve", To: "counted", Label: "采用分项合计并重算"})
	freightCheck(&p, func(_ Context, _ *Record, c Command, n *Record) string {
		switch c.Action {
		case "reinspect":
			sum := freightValue(n, "first_kind") + freightValue(n, "second_kind")
			if sum > n.Quantity {
				return "invalid_fields"
			}
			n.Fields["detail_total"] = strconv.Itoa(sum)
		case "resolve":
			setFreightBalance(n, freightValue(n, "detail_total"))
		}
		return ""
	})
	return p
}
