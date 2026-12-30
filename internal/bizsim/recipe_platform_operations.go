package bizsim

import "strconv"

func refineSystemOperations(bind systemBinder) {
	bind(buildAcceptance, "ci-queue", "developer-local-builds", "devtools-docs", "localstack-rebuild")
	bind(queueBackpressure, "blockio-queue-depth", "kernel-tasks", "netstack-backlog", "scheduler-queues")
	bind(shiftChange, "desktop-refresh", "developer-project-board", "developer-task-schedule", "edge-jobs", "scheduler-migration")
	bind(reclaimAudit, "memory-reclaim", "filesystem-writeback")
	bind(pilotRecovery, "desktop-migration", "desktop-updates", "edge-updates", "iot-firmware", "localstack-rollout")
	bind(previewApproval, "devtools-previews", "packages-publish")
	bind(incidentRecurrence, "desktop-support", "telecom-service-outages")
	bind(syncCheckpoint, "edge-sync", "iot-twins", "localstack-migration")
	bind(deliveryDispute, "iot-messages", "iot-receipts", "packages-downloads", "telecom-sms-delivery")
	bind(dedupAppeal, "iot-dedup")
	bind(usageSplit, "kernel-cpu-time", "netstack-bytes")
	bind(billingCorrection, "telecom-billing-cycle", "telecom-roaming-usage")
}

// A completed job's handoff counter remains final. Returned artifacts have
// their own repair balance, so signing cannot count the same output twice.
func buildAcceptance(limit int) systemRule {
	return systemRule{
		states: map[string]string{"returned": "交付物退修中", "fixed": "已补齐待复核"},
		labels: map[string]string{"to_fix": "待补交", "replaced": "已补交"},
		steps: []Step{
			systemUnits("ready", "rework", "returned", "退回不合格交付物", limit),
			systemUnits("returned", "stock", "returned", "补交合格交付物", limit),
			platformStep("returned", "handover", "fixed", "提交修订版"),
			platformStep("fixed", "reinspect", "ready", "确认修订通过"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "returned" || (s.Action == "stock") == (platformValue(&r, "to_fix") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "rework" {
				if c.Quantity > n.Quantity {
					return "invalid_quantity"
				}
				n.Fields["to_fix"] = strconv.Itoa(c.Quantity)
				n.Fields["replaced"] = "0"
			}
			if c.Action == "stock" {
				left := platformValue(old, "to_fix") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["to_fix"] = strconv.Itoa(left)
				n.Fields["replaced"] = strconv.Itoa(platformValue(old, "replaced") + c.Quantity)
			}
			return ""
		},
	}
}

func queueBackpressure(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"limited": "限流窗口生效"},
		labels:  map[string]string{"window_left": "本窗剩余量"},
		reserve: []string{"limited"},
		steps: []Step{
			platformStep("running", "allocate", "limited", "按余量划分处理窗口", platformNumber("window_size", "单窗上限", 1, limit)),
			platformStep("limited", "checkin", "running", "开启处理窗口"),
			platformStep("running", "extend", "running", "补充已耗尽窗口", platformNumber("window_size", "下一窗上限", 1, limit)),
		},
		allow: func(r Record, s Step) bool {
			if r.State != "running" {
				return true
			}
			set := r.Fields["window_size"] != ""
			switch s.Action {
			case "allocate":
				return !set
			case "extend":
				return set && platformValue(&r, "window_left") == 0
			case "handover":
				return !set || platformValue(&r, "window_left") > 0
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "allocate", "extend":
				size := platformValue(n, "window_size")
				remaining := leasedUnits(old)
				if c.Action == "allocate" && size > remaining {
					return "invalid_fields"
				}
				n.Fields["window_left"] = strconv.Itoa(min(size, remaining))
			case "handover":
				if old.Fields["window_size"] != "" {
					left := platformValue(old, "window_left") - c.Quantity
					if left < 0 {
						return "invalid_quantity"
					}
					n.Fields["window_left"] = strconv.Itoa(left)
				}
			}
			return ""
		},
	}
}

func shiftChange(_ int) systemRule {
	return systemRule{
		steps: []Step{
			platformStep("booked", "extend", "booked", "调换班次", platformChoice("next_shift", "改排班次", "早班", "中班", "晚班")),
			platformStep("paused", "assign", "booked", "换线续办", platformChoice("next_lane", "改排作业线", "甲线", "乙线")),
		},
		labels: map[string]string{"previous_shift": "调换前班次", "previous_lane": "调换前作业线"},
		check: func(ctx Context, old *Record, c Command, n *Record) string {
			if old.State == "paused" && c.Action == "assign" {
				if n.Fields["next_lane"] == old.Fields["lane"] {
					return "invalid_fields"
				}
				n.Fields["previous_lane"], n.Fields["lane"] = old.Fields["lane"], n.Fields["next_lane"]
			} else if c.Action == "extend" {
				if n.Fields["next_shift"] == old.Fields["shift"] {
					return "invalid_fields"
				}
				n.Fields["previous_shift"], n.Fields["shift"] = old.Fields["shift"], n.Fields["next_shift"]
			} else {
				return ""
			}
			plan := profiles[ctx.Resource]
			for _, r := range ctx.Records {
				if r.ID != old.ID && plan.held(r) > 0 && r.Fields["lane"] == n.Fields["lane"] && r.Fields["shift"] == n.Fields["shift"] {
					return "capacity_exceeded"
				}
			}
			return ""
		},
		// A moved job keeps its handed-off quantity. It cannot be cancelled
		// through the initial booking screen once any work was delivered.
		allow: func(r Record, s Step) bool { return s.Action != "cancel" || platformValue(&r, "processed") == 0 },
	}
}

func reclaimAudit(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"blocked": "仍有占用", "cleared": "等待再次确认"},
		labels:  map[string]string{"locked": "待释放量"},
		reserve: []string{"blocked", "cleared"},
		steps: []Step{
			systemUnits("running", "inspect", "blocked", "记录暂不可回收量", limit),
			systemUnits("blocked", "clean", "blocked", "解除占用", limit),
			platformStep("blocked", "followup", "cleared", "提交可回收证明"),
			platformStep("cleared", "resolve", "running", "恢复办理"),
			platformStep("blocked", "exception", "paused", "转交等待资源"),
			platformStep("paused", "reopen", "blocked", "继续解除占用"),
		},
		allow: func(r Record, s Step) bool {
			if r.State == "paused" {
				return (platformValue(&r, "locked") > 0) == (s.Action == "reopen")
			}
			if r.State == "blocked" {
				return (s.Action == "followup") == (platformValue(&r, "locked") == 0)
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "inspect":
				if c.Quantity > leasedUnits(old) {
					return "invalid_quantity"
				}
				n.Fields["locked"] = strconv.Itoa(c.Quantity)
			case "clean":
				left := platformValue(old, "locked") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["locked"] = strconv.Itoa(left)
			}
			return ""
		},
	}
}

func pilotRecovery(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"repair": "先行批次修正中", "retest": "修正待复测"},
		labels:  map[string]string{"to_repair": "待修正量", "rolled_back": "恢复原版数量"},
		reserve: []string{"repair", "retest"},
		steps: []Step{
			platformWhen(platformStep("evaluated", "rework", "repair", "只修正先行异常项"), "decision", "恢复"),
			systemUnits("repair", "resolve", "repair", "分批登记修正", limit),
			platformStep("repair", "handover", "retest", "提交先行复测"),
			platformStep("retest", "reinspect", "evaluated", "复测修正项", platformNumber("residual", "剩余异常数", 0, limit)),
			platformStep("repair", "cancel", "restored", "终止修正并恢复原版"),
		},
		allow: func(r Record, s Step) bool {
			if r.State != "repair" || s.Action == "cancel" {
				return true
			}
			return (s.Action == "resolve") == (platformValue(&r, "to_repair") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "rework":
				n.Fields["to_repair"] = old.Fields["failures"]
			case "resolve":
				left := platformValue(old, "to_repair") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["to_repair"] = strconv.Itoa(left)
			case "reinspect":
				failures := platformValue(n, "residual")
				if failures > platformValue(old, "failures") {
					return "invalid_fields"
				}
				n.Fields["failures"] = n.Fields["residual"]
				if failures == 0 {
					n.Fields["decision"] = "扩大"
					if platformValue(n, "pilot_size") == n.Quantity {
						n.Fields["decision"] = "验收"
					}
				}
			case "cancel":
				if n.State == "restored" {
					n.Fields["rolled_back"] = old.Fields["covered"]
					n.Fields["covered"] = "0"
				}
			}
			return ""
		},
	}
}

func previewApproval(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"preview": "意见征集中", "withdrawn": "预览已撤回"},
		labels:  map[string]string{"approval_pct": "赞同比例（%）"},
		reserve: []string{"preview"},
		steps: []Step{
			platformWhen(platformStep("evaluated", "assign", "preview", "按先行份数征集意见"), "decision", "扩大"),
			platformStep("preview", "inspect", "evaluated", "汇总意见（至少三分之二赞同）", platformNumber("votes", "赞同数", 0, limit)),
			platformStep("preview", "cancel", "withdrawn", "撤回预览"),
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if old.State != "preview" {
				return ""
			}
			if c.Action == "cancel" {
				n.Fields["covered"] = "0"
				return ""
			}
			total, votes := platformValue(old, "pilot_size"), platformValue(n, "votes")
			if total <= 0 || votes > total {
				return "invalid_fields"
			}
			n.Fields["approval_pct"] = strconv.Itoa(100 * votes / total)
			if 3*votes < 2*total {
				n.Fields["decision"] = "恢复"
			}
			return ""
		},
	}
}

func incidentRecurrence(limit int) systemRule {
	return systemRule{
		states: map[string]string{"relapse": "复发待处理", "verified_recovery": "复发已处理"},
		labels: map[string]string{"affected_again": "复发量", "pending_again": "待恢复量"},
		steps: []Step{
			systemUnits("watch", "reopen", "relapse", "登记回访复发", limit),
			systemUnits("relapse", "resolve", "relapse", "确认复发项恢复", limit),
			platformStep("relapse", "inspect", "verified_recovery", "复查恢复结果"),
			platformStep("verified_recovery", "sign", "watch", "转入再次回访"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "relapse" || (s.Action == "resolve") == (platformValue(&r, "pending_again") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "reopen" {
				if c.Quantity > old.Quantity {
					return "invalid_quantity"
				}
				n.Fields["affected_again"] = strconv.Itoa(c.Quantity)
				n.Fields["pending_again"] = strconv.Itoa(c.Quantity)
			}
			if old.State == "relapse" && c.Action == "resolve" {
				left := platformValue(old, "pending_again") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["pending_again"] = strconv.Itoa(left)
			}
			return ""
		},
	}
}

func syncCheckpoint(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"offline": "中断待核对", "resync": "补齐中断缺口"},
		labels:  map[string]string{"checkpoint": "已交付断点", "gap_left": "待补齐"},
		reserve: []string{"offline", "resync"},
		steps: []Step{
			platformStep("dispatching", "exception", "offline", "冻结已交付断点"),
			platformStep("offline", "inspect", "resync", "确认对端持有量", platformNumber("received", "对端已接收", 0, limit)),
			systemUnits("resync", "handover", "resync", "补交断点前缺口", limit),
			platformStep("resync", "resolve", "dispatching", "按断点续传"),
		},
		allow: func(r Record, s Step) bool {
			if r.State == "dispatching" && s.Action == "exception" {
				return platformValue(&r, "processed") > 0
			}
			return r.State != "resync" || (s.Action == "handover") == (platformValue(&r, "gap_left") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch old.State {
			case "dispatching":
				if c.Action == "exception" {
					n.Fields["checkpoint"] = old.Fields["processed"]
				}
			case "offline":
				gap := platformValue(old, "checkpoint") - platformValue(n, "received")
				if gap < 0 {
					return "invalid_fields"
				}
				n.Fields["gap_left"] = strconv.Itoa(gap)
			case "resync":
				if c.Action == "handover" {
					gap := platformValue(old, "gap_left") - c.Quantity
					if gap < 0 {
						return "invalid_quantity"
					}
					n.Fields["gap_left"] = strconv.Itoa(gap)
				}
			}
			return ""
		},
	}
}

func deliveryDispute(limit int) systemRule {
	return systemRule{
		states: map[string]string{"disputed": "缺失回执核查中", "partial_delivery": "已按实际回执结清"},
		labels: map[string]string{"unconfirmed": "未核销缺口", "lost": "确认损失"},
		steps: []Step{
			platformWhen(platformStep("checked", "escalate", "disputed", "按回执争议核量"), "gap", "有"),
			systemUnits("disputed", "resolve", "disputed", "补录有效回执", limit),
			platformStep("disputed", "sign", "delivered", "核齐全部回执"),
			platformStep("disputed", "exception", "partial_delivery", "按实结算损失", platformNumber("loss_count", "确认损失（等于剩余缺口）", 1, limit)),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "disputed" || (s.Action == "sign") == (platformValue(&r, "unconfirmed") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "escalate":
				n.Fields["unconfirmed"] = old.Fields["missing"]
			case "resolve":
				left := platformValue(old, "unconfirmed") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["unconfirmed"] = strconv.Itoa(left)
				n.Fields["missing"] = strconv.Itoa(left)
				n.Fields["confirmed"] = strconv.Itoa(n.Quantity - left)
				if left == 0 {
					n.Fields["gap"] = "无"
				}
			case "exception":
				if n.Fields["loss_count"] != old.Fields["unconfirmed"] {
					return "invalid_fields"
				}
				n.Fields["lost"] = n.Fields["loss_count"]
			}
			return ""
		},
	}
}

func dedupAppeal(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"appeal": "重复项复议"},
		labels:  map[string]string{"original_duplicates": "初判重复数"},
		reserve: []string{"appeal"},
		steps: []Step{
			platformStep("sorted", "escalate", "appeal", "复核疑似重复项"),
			platformStep("appeal", "resolve", "sorted", "恢复误判的有效消息", platformNumber("false_matches", "误判数", 0, limit)),
		},
		allow: func(r Record, s Step) bool { return s.Action != "escalate" || platformValue(&r, "duplicates") > 0 },
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "escalate" {
				n.Fields["original_duplicates"] = old.Fields["duplicates"]
			}
			if c.Action == "resolve" {
				restored := platformValue(n, "false_matches")
				left := platformValue(old, "duplicates") - restored
				if left < 0 {
					return "invalid_fields"
				}
				n.Fields["duplicates"] = strconv.Itoa(left)
				kept := platformValue(old, "kept") + restored
				n.Fields["kept"] = strconv.Itoa(kept)
				if kept > 0 {
					n.Fields["decision"] = "入库"
				}
			}
			return ""
		},
	}
}

func usageSplit(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"apportioned": "待确认分摊"},
		labels:  map[string]string{"shared": "共用部分"},
		reserve: []string{"apportioned"},
		steps: []Step{
			platformStep("audited", "assign", "apportioned", "按用途分摊实耗", platformNumber("primary", "主营用量", 0, limit), platformNumber("secondary", "辅助用量", 0, limit)),
			platformStep("apportioned", "sign", "settled", "按分项核销"),
			platformStep("apportioned", "rework", "audited", "重分实耗"),
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "assign" {
				shared := platformValue(old, "actual") - platformValue(n, "primary") - platformValue(n, "secondary")
				if shared < 0 {
					return "invalid_fields"
				}
				n.Fields["shared"] = strconv.Itoa(shared)
			}
			return ""
		},
	}
}

func billingCorrection(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"disputed": "用量异议", "adjusted": "差额已核减"},
		labels:  map[string]string{"net_usage": "核减后实耗", "released_budget": "总退回量"},
		reserve: []string{"disputed", "adjusted"},
		steps: []Step{
			platformStep("audited", "exception", "disputed", "申请用量核减", platformNumber("claimed", "争议量", 1, limit)),
			platformStep("disputed", "resolve", "adjusted", "核实可减免量", platformNumber("credit", "核准减免", 0, limit)),
			platformStep("adjusted", "sign", "settled", "按核减后实耗结算"),
			platformStep("adjusted", "reopen", "disputed", "申请复议"),
		},
		allow: func(r Record, s Step) bool { return s.Action != "exception" || platformValue(&r, "actual") > 0 },
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "exception":
				if platformValue(n, "claimed") > platformValue(old, "actual") {
					return "invalid_fields"
				}
			case "resolve":
				credit := platformValue(n, "credit")
				if credit > platformValue(old, "claimed") {
					return "invalid_fields"
				}
				n.Fields["net_usage"] = strconv.Itoa(platformValue(old, "actual") - credit)
				n.Fields["released_budget"] = strconv.Itoa(platformValue(old, "refund") + credit)
			case "sign":
				if old.State == "adjusted" {
					n.Fields["actual"] = old.Fields["net_usage"]
					n.Fields["refund"] = old.Fields["released_budget"]
				}
			}
			return ""
		},
	}
}
