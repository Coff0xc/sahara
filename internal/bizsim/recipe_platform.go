package bizsim

import "strconv"

// All inputs describe fictional work units. No path, host, command, real
// identifier or device handle is carried by a platform transition.
func platformNumber(key, label string, low, high int) Field {
	return Field{Key: key, Label: label, Min: low, Max: high}
}

func platformChoice(key, label string, values ...string) Field {
	return Field{Key: key, Label: label, Options: values}
}

func platformStep(from, action, to, label string, fields ...Field) Step {
	return Step{From: from, Action: action, To: to, Label: label, Fields: fields}
}

func platformBatch(from, action, to, label string, limit int) Step {
	return Step{From: from, Action: action, To: to, Label: label, Min: 1, Max: limit, Partial: true}
}

func platformWhen(step Step, key, value string) Step {
	step.When = map[string]string{key: value}
	return step
}

// All offers may be withdrawn before work starts. Reserve only the states
// that consume the particular pool (e.g. running jobs, not the waiting list).
func platformPlan(object, unit string, capacity, limit int, initial, label string, states map[string]string, reserved []string, steps ...Step) Recipe {
	states["cancelled"] = "已撤销"
	start := Step{Action: "create", To: initial, Label: label, Min: 1, Max: limit}
	steps = append([]Step{start}, steps...)
	steps = append(steps, platformStep(initial, "cancel", "cancelled", "撤销"+object))
	return Recipe{Object: object, Unit: unit, Capacity: capacity, States: states, Reserved: reserved, Steps: steps}
}

// Numeric fields have already passed the recipe's canonical decimal check.
// An absent cumulative count means no batch has been processed yet.
func platformValue(r *Record, key string) int {
	n, _ := strconv.Atoi(r.Fields[key])
	return n
}

func platformLease(object, unit string, capacity, limit int) Recipe {
	half := capacity / 2
	p := platformPlan(object, unit, capacity, limit, "requested", "申请"+object,
		map[string]string{"requested": "待分配", "held": "已预留", "active": "使用中", "released": "已归还"},
		[]string{"held", "active"},
		platformStep("requested", "allocate", "held", "核准份额"),
		platformStep("held", "checkin", "active", "登记领用"),
		platformStep("held", "cancel", "cancelled", "撤销预留"),
		platformBatch("active", "checkout", "released", "分批归还", limit))
	p.Steps[0].Fields = []Field{platformChoice("pool", "资源池（每池上限"+strconv.Itoa(half)+unit+"）", "甲池", "乙池")}
	p.Labels = map[string]string{"pool_limit": "单池上限"}
	p.Check = func(ctx Context, _ *Record, cmd Command, r *Record) string {
		if cmd.Action != "allocate" {
			return ""
		}
		used := r.Quantity
		for _, other := range ctx.Records {
			if other.Fields["pool"] == r.Fields["pool"] && (other.State == "held" || other.State == "active") {
				used += other.Quantity - platformValue(&other, "processed")
			}
		}
		if used > half {
			return "capacity_exceeded"
		}
		r.Fields["pool_limit"] = strconv.Itoa(half)
		return ""
	}
	return p
}

func platformSchedule(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "queued", "加入"+object,
		map[string]string{"queued": "等候排期", "booked": "已排班", "running": "办理中", "paused": "等待补排", "ready": "待验收", "done": "已交接"},
		[]string{"booked", "running", "paused"},
		platformStep("queued", "assign", "booked", "安排专用作业线", platformChoice("lane", "作业线", "甲线", "乙线")),
		platformStep("booked", "depart", "running", "开始本班作业"),
		platformStep("booked", "cancel", "cancelled", "退还班次"),
		platformBatch("running", "handover", "ready", "分批交接", limit),
		platformStep("running", "exception", "paused", "登记中断", platformChoice("delay", "原因", "等待资料", "资源不足")),
		platformStep("paused", "resolve", "running", "确认补齐并续办"),
		platformStep("ready", "sign", "done", "验收交接"))
	p.Steps[0].Fields = []Field{platformChoice("shift", "班次", "早班", "中班", "晚班")}
	p.Check = func(ctx Context, _ *Record, cmd Command, r *Record) string {
		if cmd.Action != "assign" {
			return ""
		}
		for _, o := range ctx.Records {
			if (o.State == "booked" || o.State == "running" || o.State == "paused") && o.Fields["shift"] == r.Fields["shift"] && o.Fields["lane"] == r.Fields["lane"] {
				return "capacity_exceeded"
			}
		}
		return ""
	}
	return p
}

func platformGPU(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "pending", "申请卡组（每组8卡）",
		map[string]string{"pending": "待排期", "allocated": "已锁定卡时", "running": "占用中", "metered": "用量待核", "released": "已结算归还"},
		[]string{"allocated", "running", "metered"},
		platformStep("pending", "allocate", "allocated", "锁定卡时"),
		platformStep("allocated", "checkin", "running", "登记占用"),
		platformStep("allocated", "cancel", "cancelled", "释放卡组"),
		platformStep("running", "checkout", "metered", "登记实际用时", platformNumber("elapsed", "实际小时（不超过预留）", 1, 24)),
		platformStep("metered", "sign", "released", "核销并释放卡组"))
	p.Steps[0].Fields = []Field{platformNumber("hours", "预留小时", 1, 24)}
	p.Labels = map[string]string{"cards": "加速卡数", "reserved_hours": "预留卡时", "used_hours": "实际占用卡时", "unused_hours": "退回卡时"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		cards := r.Quantity * 8
		switch cmd.Action {
		case "allocate":
			r.Fields["cards"] = strconv.Itoa(cards)
			r.Fields["reserved_hours"] = strconv.Itoa(cards * platformValue(r, "hours"))
		case "checkout":
			spent := cards * platformValue(r, "elapsed")
			spare := platformValue(r, "reserved_hours") - spent
			if spare < 0 {
				return "invalid_fields"
			}
			r.Fields["used_hours"] = strconv.Itoa(spent)
			r.Fields["unused_hours"] = strconv.Itoa(spare)
		}
		return ""
	}
	return p
}

func platformBudget(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "proposal", "提交"+object+"上限",
		map[string]string{"proposal": "待核准", "funded": "已冻结额度", "audited": "已对账", "settled": "已结清"},
		[]string{"funded", "audited"},
		platformStep("proposal", "allocate", "funded", "核准并冻结"),
		platformStep("funded", "inspect", "audited", "核对用量", platformNumber("actual", "实际用量（不超过冻结量）", 0, limit)),
		platformStep("funded", "cancel", "cancelled", "解除冻结"),
		platformStep("audited", "sign", "settled", "核销并退回结余"),
		platformStep("audited", "rework", "funded", "退回重核"))
	p.Steps[0].Fields = []Field{platformChoice("account", "分摊科目（专项同时冻结上限为总额度的一半）", "日常", "专项")}
	p.Labels = map[string]string{"refund": "应退结余"}
	p.Check = func(ctx Context, _ *Record, cmd Command, r *Record) string {
		if cmd.Action == "allocate" && r.Fields["account"] == "专项" {
			used := r.Quantity
			for _, o := range ctx.Records {
				if o.Fields["account"] == "专项" && (o.State == "funded" || o.State == "audited") {
					used += o.Quantity
				}
			}
			if used > capacity/2 {
				return "capacity_exceeded"
			}
		}
		if cmd.Action == "inspect" {
			diff := r.Quantity - platformValue(r, "actual")
			if diff < 0 {
				return "invalid_fields"
			}
			r.Fields["refund"] = strconv.Itoa(diff)
		}
		return ""
	}
	return p
}

func platformBackup(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "planned", "登记"+object,
		map[string]string{"planned": "待规划副本", "copying": "分批入库中", "stored": "已入库待封存", "sealed": "已封存"},
		[]string{"copying"},
		platformStep("planned", "allocate", "copying", "核定副本与保留期", platformNumber("copies", "每份副本数", 1, 3), platformNumber("retention_days", "保留天数", 7, 90)),
		platformBatch("copying", "stock", "stored", "分批确认入库", limit),
		platformStep("stored", "sign", "sealed", "封存副本清单"))
	p.Labels = map[string]string{"copy_total": "副本总量", "stored_copies": "已入库副本", "copy_days": "副本保留量（" + unit + "·日）"}
	p.Check = func(ctx Context, _ *Record, cmd Command, r *Record) string {
		copies := platformValue(r, "copies")
		switch cmd.Action {
		case "allocate":
			// Count physical copies as well as logical sets against the simulated
			// duplicator limit. Completed copies no longer occupy the duplicator.
			total := copies * r.Quantity
			busy := total
			for _, other := range ctx.Records {
				if other.State == "copying" {
					busy += platformValue(&other, "copy_total") - platformValue(&other, "stored_copies")
				}
			}
			if busy > capacity {
				return "capacity_exceeded"
			}
			r.Fields["copy_total"] = strconv.Itoa(total)
			r.Fields["copy_days"] = strconv.Itoa(total * platformValue(r, "retention_days"))
		case "stock":
			r.Fields["stored_copies"] = strconv.Itoa(copies * platformValue(r, "processed"))
		}
		return ""
	}
	return p
}

func platformDelivery(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "queued", "登记"+object,
		map[string]string{"queued": "待分配", "dispatching": "分批交付中", "sent": "待核回执", "checked": "已核回执", "retry": "待补回执", "delivered": "交付已确认"},
		[]string{"dispatching"},
		platformStep("queued", "assign", "dispatching", "选定交接方式", platformChoice("order", "处理顺序", "顺序", "并行")),
		platformBatch("dispatching", "ship", "sent", "分批登记交付", limit),
		platformStep("sent", "inspect", "checked", "清点缺失回执", platformNumber("missing", "未确认数量", 0, limit)),
		platformWhen(platformStep("checked", "sign", "delivered", "签收全批"), "missing", "0"),
		platformWhen(platformStep("checked", "rework", "retry", "登记补交"), "gap", "有"),
		platformStep("retry", "reinspect", "checked", "核对剩余缺口", platformNumber("missing", "未确认数量", 0, limit)))
	p.Labels = map[string]string{"confirmed": "已确认数量", "gap": "回执缺口"}
	p.Check = func(_ Context, cur *Record, cmd Command, r *Record) string {
		if cmd.Action == "inspect" || cmd.Action == "reinspect" {
			missing := platformValue(r, "missing")
			if missing > r.Quantity || cmd.Action == "reinspect" && missing >= platformValue(cur, "missing") {
				return "invalid_fields"
			}
			r.Fields["confirmed"] = strconv.Itoa(r.Quantity - missing)
			r.Fields["gap"] = "无"
			if missing > 0 {
				r.Fields["gap"] = "有"
			}
		}
		return ""
	}
	return p
}

// Rechecking a batch may only reduce its unresolved subset. Neither a
// fabricated sign-off nor an oversized correction may certify the batch.
func platformReview(object, unit string, capacity, limit int, defect string) Recipe {
	count := platformNumber("failed", defect+"数量", 0, limit)
	p := platformPlan(object, unit, capacity, limit, "waiting", "提交"+object,
		map[string]string{"waiting": "待检查", "checked": "已检查", "correcting": "待复核", "accepted": "全部通过", "isolated": "未通过项已隔离"},
		[]string{"checked", "correcting"},
		platformStep("waiting", "inspect", "checked", "登记检查结果", count),
		platformWhen(platformStep("checked", "sign", "accepted", "签认全部通过"), "failed", "0"),
		platformWhen(platformStep("checked", "rework", "correcting", "退回不合格项"), "result", "待纠正"),
		platformWhen(platformStep("checked", "exception", "isolated", "隔离未通过项"), "result", "待纠正"),
		platformStep("correcting", "reinspect", "checked", "复核剩余异常", count))
	p.Labels = map[string]string{"passed": "通过数量", "result": "检查结论"}
	p.Check = func(_ Context, old *Record, cmd Command, r *Record) string {
		if cmd.Action != "inspect" && cmd.Action != "reinspect" {
			return ""
		}
		failed := platformValue(r, "failed")
		if failed > r.Quantity || cmd.Action == "reinspect" && failed > platformValue(old, "failed") {
			return "invalid_fields"
		}
		r.Fields["passed"] = strconv.Itoa(r.Quantity - failed)
		r.Fields["result"] = "通过"
		if failed > 0 {
			r.Fields["result"] = "待纠正"
		}
		return ""
	}
	return p
}

func platformCleanse(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "raw", "登记"+object,
		map[string]string{"raw": "待筛选", "sorted": "已分类", "retained": "已入库", "excluded": "全批排除"},
		[]string{"sorted"},
		platformStep("raw", "inspect", "sorted", "去重并分离无效项", platformNumber("duplicates", "重复数", 0, limit), platformNumber("invalid", "其余无效数", 0, limit)),
		platformWhen(platformStep("sorted", "stock", "retained", "接收入库有效项"), "decision", "入库"),
		platformWhen(platformStep("sorted", "exception", "excluded", "登记全批排除"), "decision", "排除"),
		platformStep("sorted", "rework", "raw", "退回重新分类"))
	p.Labels = map[string]string{"kept": "可入库数量", "decision": "处置方式"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		if cmd.Action == "inspect" {
			kept := r.Quantity - platformValue(r, "duplicates") - platformValue(r, "invalid")
			if kept < 0 {
				return "invalid_fields"
			}
			r.Fields["kept"] = strconv.Itoa(kept)
			r.Fields["decision"] = "入库"
			if kept == 0 {
				r.Fields["decision"] = "排除"
			}
		}
		return ""
	}
	return p
}

func platformRollout(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "pending", "拟定"+object,
		map[string]string{"pending": "待核准", "pilot": "先行批次", "evaluated": "先行评估完成", "expanded": "余量已覆盖", "restored": "已恢复原版", "accepted": "已验收"},
		[]string{"pilot", "evaluated", "expanded"},
		platformStep("pending", "allocate", "pilot", "核准先行数量", platformNumber("pilot_size", "先行数量（不超过总数）", 1, limit)),
		platformStep("pilot", "inspect", "evaluated", "复核先行批次", platformNumber("failures", "先行批次异常数", 0, limit)),
		platformWhen(platformStep("evaluated", "extend", "expanded", "覆盖剩余批次"), "decision", "扩大"),
		platformWhen(platformStep("evaluated", "sign", "accepted", "验收先行全量"), "decision", "验收"),
		platformWhen(platformStep("evaluated", "cancel", "restored", "整批恢复原版"), "decision", "恢复"),
		platformStep("expanded", "sign", "accepted", "验收全量"),
		platformStep("expanded", "cancel", "restored", "撤回整批"))
	p.Labels = map[string]string{"covered": "新版覆盖数", "decision": "评估结果"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		pilot := platformValue(r, "pilot_size")
		switch cmd.Action {
		case "allocate":
			if pilot > r.Quantity {
				return "invalid_fields"
			}
			r.Fields["covered"] = strconv.Itoa(pilot)
		case "inspect":
			failures := platformValue(r, "failures")
			if failures > pilot {
				return "invalid_fields"
			}
			switch {
			case failures > 0:
				r.Fields["decision"] = "恢复"
			case pilot == r.Quantity:
				r.Fields["decision"] = "验收"
			default:
				r.Fields["decision"] = "扩大"
			}
		case "extend":
			r.Fields["covered"] = strconv.Itoa(r.Quantity)
		case "cancel":
			r.Fields["covered"] = "0"
		}
		return ""
	}
	return p
}

func platformSampling(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "planned", "安排"+object,
		map[string]string{"planned": "待选采样窗", "observing": "采样中", "summarized": "样本已汇总", "review": "异常复查", "archived": "已归档"},
		[]string{"observing", "review"},
		platformStep("planned", "assign", "observing", "安排采样窗", platformNumber("interval", "间隔秒数", 1, 60)),
		platformStep("observing", "inspect", "summarized", "汇总样本", platformNumber("outliers", "异常样本数", 0, limit*60)),
		platformWhen(platformStep("summarized", "sign", "archived", "归档正常样本"), "outliers", "0"),
		platformWhen(platformStep("summarized", "escalate", "review", "送复查异常样本"), "review_needed", "是"),
		platformStep("review", "resolve", "archived", "确认异常归因", platformChoice("finding", "复核结论", "短时波动", "持续偏离", "采样偏差")))
	p.Steps[0].Fields = []Field{platformNumber("rounds", "采样轮次", 1, 60)}
	p.Labels = map[string]string{"samples": "计划样本数", "seconds": "窗口秒数", "normal": "正常样本数", "review_needed": "需要复查"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		switch cmd.Action {
		case "assign":
			n := platformValue(r, "rounds")
			r.Fields["samples"] = strconv.Itoa(n * r.Quantity)
			r.Fields["seconds"] = strconv.Itoa(n * platformValue(r, "interval"))
		case "inspect":
			outliers := platformValue(r, "outliers")
			good := platformValue(r, "samples") - outliers
			if good < 0 {
				return "invalid_fields"
			}
			r.Fields["normal"] = strconv.Itoa(good)
			r.Fields["review_needed"] = "否"
			if outliers > 0 {
				r.Fields["review_needed"] = "是"
			}
		}
		return ""
	}
	return p
}

func platformLatency(object, unit string, capacity, limit, threshold int, scale string) Recipe {
	return platformThreshold(object, unit, capacity, limit, threshold, scale,
		platformNumber("median", "中位耗时（"+scale+"）", 1, threshold*10),
		platformNumber("p95", "95分位耗时（"+scale+"）", 1, threshold*10), "延时")
}

func platformThermal(object, unit string, capacity, limit, threshold int) Recipe {
	return platformThreshold(object, unit, capacity, limit, threshold, "℃",
		platformNumber("ambient", "环境温度（℃）", 10, 40),
		platformNumber("peak", "峰值温度（℃）", 10, 120), "温度")
}

// Ordered measurements are reported by the simulated exercise operator.
// A breach must go through another review or be explicitly recorded.
func platformThreshold(object, unit string, capacity, limit, threshold int, scale string, low, high Field, metric string) Recipe {
	bound := strconv.Itoa(threshold) + scale
	p := platformPlan(object, unit, capacity, limit, "pending", "发起"+object,
		map[string]string{"pending": "待测量", "measured": "测量完成", "repeat": "等待复测", "closed": "达标归档", "breach": "已登记超限"},
		[]string{"measured", "repeat"},
		platformStep("pending", "inspect", "measured", "填报"+metric, low, high),
		platformWhen(platformStep("measured", "sign", "closed", "确认达标"), "verdict", "达标"),
		platformWhen(platformStep("measured", "rework", "repeat", "申请复测"), "verdict", "超限"),
		platformWhen(platformStep("measured", "exception", "breach", "登记超限并结束"), "verdict", "超限"),
		platformStep("repeat", "reinspect", "measured", "填报复测值", low, high))
	p.Steps[0].Fields = []Field{platformChoice("tier", metric+"上限", bound, strconv.Itoa(threshold*4/5)+scale)}
	p.Labels = map[string]string{"excess": "超限量", "verdict": "判定"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		if cmd.Action != "inspect" && cmd.Action != "reinspect" {
			return ""
		}
		value := platformValue(r, high.Key)
		if value < platformValue(r, low.Key) {
			return "invalid_fields"
		}
		ceiling := threshold
		if r.Fields["tier"] != bound {
			ceiling = threshold * 4 / 5
		}
		r.Fields["excess"] = strconv.Itoa(max(0, value-ceiling)) + scale
		r.Fields["verdict"] = "达标"
		if value > ceiling {
			r.Fields["verdict"] = "超限"
		}
		return ""
	}
	return p
}

func platformIncident(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "reported", "登记"+object+"影响量",
		map[string]string{"reported": "待响应", "assigned": "已调度", "recovering": "恢复中", "watch": "待回访", "closed": "回访完成"},
		[]string{"assigned", "recovering"},
		platformStep("reported", "assign", "assigned", "分派保障组", platformChoice("team", "保障组", "值班组", "专项组")),
		platformStep("assigned", "checkin", "recovering", "确认接手"),
		platformBatch("recovering", "resolve", "watch", "登记本次恢复量", limit),
		platformStep("watch", "followup", "closed", "回访确认全量恢复", platformNumber("minutes", "平均影响时长（分钟）", 1, 1440)))
	p.Labels = map[string]string{"impact": "累计影响量（" + unit + "·分）"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		if cmd.Action == "followup" {
			r.Fields["impact"] = strconv.Itoa(platformValue(r, "minutes") * r.Quantity)
		}
		return ""
	}
	return p
}

func platformSplit(object, unit string, capacity, limit int) Recipe {
	p := platformPlan(object, unit, capacity, limit, "draft", "登记样本（每组十条）",
		map[string]string{"draft": "待划分", "split": "已划分", "reviewed": "已核对交叉项", "frozen": "划分已冻结"},
		[]string{"split", "reviewed"},
		platformStep("draft", "allocate", "split", "分配训练、验证、测试集", platformChoice("ratio", "划分比例", "8:1:1", "7:2:1", "6:2:2")),
		platformStep("split", "inspect", "reviewed", "核对跨集合重复", platformNumber("overlap", "重叠样本数", 0, limit*10)),
		platformWhen(platformStep("reviewed", "sign", "frozen", "冻结无交叉划分"), "overlap", "0"),
		platformWhen(platformStep("reviewed", "rework", "draft", "退回重新划分"), "decision", "重分"))
	p.Labels = map[string]string{"train": "训练条数", "validation": "验证条数", "test": "测试条数", "decision": "复核结论"}
	p.Check = func(_ Context, _ *Record, cmd Command, r *Record) string {
		switch cmd.Action {
		case "allocate":
			train, valid := 8, 1
			switch r.Fields["ratio"] {
			case "7:2:1":
				train, valid = 7, 2
			case "6:2:2":
				train, valid = 6, 2
			}
			r.Fields["train"] = strconv.Itoa(train * r.Quantity)
			r.Fields["validation"] = strconv.Itoa(valid * r.Quantity)
			r.Fields["test"] = strconv.Itoa((10 - train - valid) * r.Quantity)
		case "inspect":
			overlap := platformValue(r, "overlap")
			if overlap > platformValue(r, "validation")+platformValue(r, "test") {
				return "invalid_fields"
			}
			r.Fields["decision"] = "冻结"
			if overlap > 0 {
				r.Fields["decision"] = "重分"
			}
		}
		return ""
	}
	return p
}
