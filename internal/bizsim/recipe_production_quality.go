package bizsim

import "strconv"

func plantGate(from, action, to, label, grade string) Step {
	s := plantStep(from, action, to, label)
	s.When = map[string]string{"grade": grade}
	return s
}

// Quarantined units are a subset of the inspected lot. A failed recheck
// cannot release the entire lot into the next process.
func plantInspect(object, unit string, limit int, defectLabel, rework string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"pending", "checked", "repaired", "rechecked"},
		States: map[string]string{"pending": "待检", "checked": "初检完成", "repaired": "整改待复检", "rechecked": "复检完成", "released": "合格放行", "isolated": "整批隔离"},
		Labels: map[string]string{"accepted": "合格数量", "grade": "判定结果"},
		Steps: []Step{
			plantBegin("pending", "登记"+object, limit),
			plantStep("pending", "inspect", "checked", "初检分级", plantNumber("defects", defectLabel, 0, limit)),
			plantGate("checked", "sign", "released", "签字放行", "合格"),
			plantGate("checked", "rework", "repaired", rework, "不合格"),
			plantGate("checked", "exception", "isolated", "整批隔离", "不合格"),
			plantStep("repaired", "reinspect", "rechecked", "复检整改件", plantNumber("residual", "复检仍不合格数", 0, limit)),
			plantGate("rechecked", "sign", "released", "复检放行", "合格"),
			plantGate("rechecked", "exception", "isolated", "隔离复检失败批", "不合格"),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			bad := plantInt(r, "defects")
			switch c.Action {
			case "inspect":
				if bad > r.Quantity {
					return "invalid_count"
				}
			case "reinspect":
				left := plantInt(r, "residual")
				if left > bad {
					return "invalid_count"
				}
				bad = left
			default:
				return ""
			}
			r.Fields["accepted"] = strconv.Itoa(r.Quantity - bad)
			r.Fields["grade"] = "合格"
			if bad > 0 {
				r.Fields["grade"] = "不合格"
			}
			return ""
		}}
}

// Partition one measured lot, so both sides of a material or grade
// balance can never be provided independently by a caller.
func plantSplit(object, unit string, limit int, first, second, confirm string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"pending", "counted", "disputed"},
		States: map[string]string{"pending": "待分计", "counted": "已分计", "disputed": "差异复盘", "confirmed": "结存已确认"},
		Labels: map[string]string{"balance": second, "share": first + "占比（%）"},
		Steps: []Step{
			plantBegin("pending", "登记"+object, limit),
			plantStep("pending", "inspect", "counted", "核计"+first, plantNumber("split_qty", first, 0, limit)),
			plantStep("counted", "sign", "confirmed", confirm),
			plantStep("counted", "exception", "disputed", "标记差异"),
			plantStep("disputed", "reinspect", "counted", "重新核计", plantNumber("split_qty", first, 0, limit)),
		},
		Check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action != "inspect" && c.Action != "reinspect" {
				return ""
			}
			n := plantInt(r, "split_qty")
			if n > r.Quantity {
				return "invalid_count"
			}
			r.Fields["balance"] = strconv.Itoa(r.Quantity - n)
			r.Fields["share"] = plantRatio(n*100, r.Quantity)
			return ""
		}}
}

// Issued serials stay unique for the lifetime of the workspace, while
// cancelled reservations may be reused. No serials are taken from devices.
func plantSerial(object, unit string, limit int, issue string) Recipe {
	return Recipe{Object: object, Unit: unit, Capacity: limit * 2, Reserved: []string{"reserved"},
		States: map[string]string{"pending": "待选号", "reserved": "号段预留", "issued": "已登记", "cancelled": "已退号"},
		Labels: map[string]string{"last_serial": "末号"},
		Steps: []Step{
			plantBegin("pending", "登记"+object, limit),
			plantStep("pending", "allocate", "reserved", "预留连续号段", plantNumber("first_serial", "起始序号", 1, 999999)),
			plantStep("reserved", "sign", "issued", issue),
			plantStep("reserved", "cancel", "cancelled", "释放预留"),
		},
		Check: func(ctx Context, _ *Record, c Command, r *Record) string {
			if c.Action != "allocate" {
				return ""
			}
			start := plantInt(r, "first_serial")
			end := start + r.Quantity - 1
			if end > 999999 {
				return "invalid_range"
			}
			for _, row := range ctx.Records {
				if (row.State == "reserved" || row.State == "issued") && start <= plantInt(&row, "last_serial") && end >= plantInt(&row, "first_serial") {
					return "serial_conflict"
				}
			}
			r.Fields["last_serial"] = strconv.Itoa(end)
			return ""
		}}
}
