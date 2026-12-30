package bizsim

func cloudCopies(p Recipe) Recipe {
	p.States["deficient"] = "副本缺失待补"
	limit := p.Steps[0].Max * 3
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("stored", "exception", "deficient", "登记抽检缺失副本", platformNumber("lost_copies", "缺失副本数", 1, limit)),
			platformStep("deficient", "resolve", "deficient", "补齐物理副本", platformNumber("replacement", "此次补齐副本数", 1, limit)),
			platformStep("deficient", "reinspect", "stored", "确认副本恢复齐全"),
		},
		labels: map[string]string{"copy_gap": "尚缺副本", "retained_days": "实存副本保留量"},
		allow: func(r Record, s Step) bool {
			if r.State != "deficient" {
				return true
			}
			return (s.Action == "resolve") == (platformValue(&r, "copy_gap") > 0)
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			current := platformValue(r, "stored_copies")
			switch c.Action {
			case "exception":
				current -= platformValue(r, "lost_copies")
			case "resolve":
				current += platformValue(r, "replacement")
			case "stock":
			default:
				return ""
			}
			total := platformValue(r, "copy_total")
			if current < 0 || current > total {
				return "invalid_fields"
			}
			cloudSet(r, "stored_copies", current)
			cloudSet(r, "copy_gap", total-current)
			cloudSet(r, "retained_days", current*platformValue(r, "retention_days"))
			return ""
		},
	})
}

// Allocation by cost centre leaves the full hold in place until settlement.
// Reauditing a charge invalidates every prior split.
func cloudCharges(p Recipe) Recipe {
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			cloudAmount("audited", "assign", "audited", "计入直接费用", limit),
			cloudAmount("audited", "handover", "audited", "计入分摊费用", limit),
		},
		labels: map[string]string{"direct": "直接费用", "shared": "分摊费用", "unassigned": "未分配费用"},
		allow: func(r Record, s Step) bool {
			left := platformValue(&r, "unassigned")
			switch s.Action {
			case "assign", "handover":
				return left > 0
			case "sign":
				return left == 0 || left == platformValue(&r, "actual")
			}
			return true
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			direct, shared := platformValue(r, "direct"), platformValue(r, "shared")
			actual := platformValue(r, "actual")
			switch c.Action {
			case "inspect", "rework":
				direct, shared = 0, 0
			case "assign":
				direct += c.Quantity
			case "handover":
				shared += c.Quantity
			case "sign":
				if direct+shared == 0 {
					direct = actual
				}
			default:
				return ""
			}
			if direct+shared > actual {
				return "invalid_quantity"
			}
			cloudSet(r, "direct", direct)
			cloudSet(r, "shared", shared)
			cloudSet(r, "unassigned", actual-direct-shared)
			return ""
		},
	})
}

func cloudRetain(p Recipe) Recipe {
	return cloudExtend(p, cloudRule{
		steps:  []Step{cloudAmount("sorted", "resolve", "sorted", "补正无效项（不含重复）", p.Steps[0].Max)},
		labels: map[string]string{"salvaged": "补正入库量"},
		allow:  func(r Record, s Step) bool { return s.Action != "resolve" || platformValue(&r, "invalid") > 0 },
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "inspect" {
				cloudSet(r, "salvaged", 0)
			}
			if c.Action != "resolve" {
				return ""
			}
			n := platformValue(r, "invalid") - c.Quantity
			if n < 0 {
				return "invalid_quantity"
			}
			cloudSet(r, "invalid", n)
			cloudSet(r, "kept", platformValue(r, "kept")+c.Quantity)
			cloudSet(r, "salvaged", platformValue(r, "salvaged")+c.Quantity)
			r.Fields["decision"] = "入库"
			return ""
		},
	})
}

func cloudReceipts(p Recipe) Recipe {
	return cloudExtend(p, cloudRule{
		steps:  []Step{cloudAmount("retry", "ship", "retry", "分批补回缺失回执", p.Steps[0].Max)},
		labels: map[string]string{"resent": "本轮已补交", "await_receipt": "本轮待补交"},
		allow: func(r Record, s Step) bool {
			return s.Action != "ship" || r.State != "retry" || platformValue(&r, "await_receipt") > 0
		},
		apply: func(ctx Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "assign":
				if r.Fields["order"] != "顺序" {
					return ""
				}
				for _, o := range ctx.Records {
					if o.Fields["order"] == "顺序" && o.State != "delivered" {
						return "capacity_exceeded"
					}
				}
			case "rework":
				cloudSet(r, "resent", 0)
				r.Fields["await_receipt"] = r.Fields["missing"]
			case "ship":
				if old.State != "retry" {
					return ""
				}
				sent := platformValue(old, "resent") + c.Quantity
				left := platformValue(old, "missing") - sent
				if left < 0 {
					return "invalid_quantity"
				}
				cloudSet(r, "resent", sent)
				cloudSet(r, "await_receipt", left)
			case "reinspect":
				if platformValue(old, "resent") > 0 && platformValue(r, "missing") < platformValue(old, "await_receipt") {
					return "invalid_fields"
				}
				r.Fields["await_receipt"] = r.Fields["missing"]
			}
			return ""
		},
	})
}

func cloudAlerts(p Recipe) Recipe {
	return cloudExtend(p, cloudRule{
		steps:  []Step{platformStep("recovering", "escalate", "recovering", "将未恢复项移交专项组", platformNumber("elapsed", "已等待分钟", 1, 1440))},
		labels: map[string]string{"transferred": "移交未恢复数量", "waiting_cost": "移交前影响量（条·分）"},
		allow:  func(r Record, s Step) bool { return s.Action != "escalate" || r.Fields["team"] == "值班组" },
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			switch c.Action {
			case "escalate":
				r.Fields["team"] = "专项组"
				cloudSet(r, "transferred", cloudRemaining(r))
				cloudSet(r, "waiting_cost", cloudRemaining(r)*platformValue(r, "elapsed"))
			case "followup":
				if platformValue(r, "impact") < platformValue(r, "waiting_cost") {
					return "invalid_fields"
				}
			}
			return ""
		},
	})
}

func cloudScale(p Recipe) Recipe {
	p.States["staged"] = "分批扩容中"
	p.Reserved = append(p.Reserved, "staged")
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(cloudAmount("evaluated", "allocate", "staged", "追加本批份额", limit), "decision", "扩大"),
			cloudAmount("staged", "allocate", "staged", "继续追加份额", limit),
			platformStep("staged", "handover", "expanded", "移交全量验收"),
			platformStep("staged", "cancel", "restored", "撤回已追加份额"),
		},
		labels: map[string]string{"pending_growth": "尚待扩容"},
		allow: func(r Record, s Step) bool {
			if r.State != "staged" || s.Action == "cancel" {
				return true
			}
			return (s.Action == "allocate") == (platformValue(&r, "pending_growth") > 0)
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			n := platformValue(r, "covered")
			if c.Action == "allocate" && old.State != "pending" {
				n = platformValue(old, "covered") + c.Quantity
				if n > r.Quantity {
					return "invalid_quantity"
				}
				cloudSet(r, "covered", n)
			}
			cloudSet(r, "pending_growth", r.Quantity-n)
			return ""
		},
	})
}

func cloudReplace(p Recipe) Recipe {
	p.States["draining"] = "新旧副本并存"
	p.Reserved = append(p.Reserved, "draining")
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("expanded", "handover", "draining", "登记并存的旧副本", platformNumber("legacy", "旧副本数", 1, p.Steps[0].Max)),
			cloudAmount("draining", "checkout", "draining", "分批退回旧副本", p.Steps[0].Max),
			platformStep("draining", "sign", "accepted", "核准替换结果"),
			platformStep("draining", "cancel", "restored", "撤回本批替换"),
		},
		labels: map[string]string{"overlap": "并存副本总量"},
		allow: func(r Record, s Step) bool {
			if r.State != "draining" || s.Action == "cancel" {
				return true
			}
			return (s.Action == "checkout") == (platformValue(&r, "legacy") > 0)
		},
		apply: func(ctx Context, old *Record, c Command, r *Record) string {
			n := platformValue(r, "legacy")
			switch c.Action {
			case "handover":
				if n > r.Quantity {
					return "invalid_fields"
				}
				// The temporary overlap pool is separate from the rollout slots.
				used := n
				for _, o := range ctx.Records {
					if o.State == "draining" {
						used += platformValue(&o, "legacy")
					}
				}
				if used > p.Steps[0].Max {
					return "capacity_exceeded"
				}
			case "checkout":
				n -= c.Quantity
				if n < 0 {
					return "invalid_quantity"
				}
			case "cancel":
				if old.State != "draining" {
					return ""
				}
				n = 0
			case "sign":
				if old.State != "draining" {
					return ""
				}
			default:
				return ""
			}
			cloudSet(r, "legacy", n)
			cloudSet(r, "overlap", platformValue(r, "covered")+n)
			return ""
		},
	})
}

func cloudSchedule(p Recipe) Recipe {
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("paused", "handover", "running", "将未办余量改排至空闲班次并续办",
				platformChoice("shift", "新班次", "早班", "中班", "晚班"),
				platformChoice("lane", "新作业线", "甲线", "乙线")),
		},
		labels: map[string]string{"rescheduled": "改排数量", "previous_slot": "上次班次及作业线"},
		apply: func(ctx Context, old *Record, c Command, r *Record) string {
			if old.State != "paused" || c.Action != "handover" {
				return ""
			}
			for _, o := range ctx.Records {
				if o.Fields["shift"] == r.Fields["shift"] && o.Fields["lane"] == r.Fields["lane"] && p.held(o) > 0 {
					return "capacity_exceeded"
				}
			}
			r.Fields["previous_slot"] = old.Fields["shift"] + " · " + old.Fields["lane"]
			cloudSet(r, "rescheduled", cloudRemaining(r))
			return ""
		},
	})
}
