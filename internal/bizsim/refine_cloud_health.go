package bizsim

// A passing window must cover the full original failed set. Intermittent
// failures reset the streak and can be withdrawn for correction at any time.
func cloudStability(p Recipe) Recipe {
	p.States["watch"] = "连续健康观察"
	p.Reserved = append(p.Reserved, "watch")
	step := platformStep("watch", "followup", "watch", "追加复查窗口", platformNumber("unstable", "本窗仍异常数", 0, p.Steps[0].Max))
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(platformStep("checked", "followup", "watch", "启动连续两窗复查"), "result", "待纠正"),
			step,
			platformStep("watch", "rework", "correcting", "退出观察送纠正"),
			platformStep("watch", "sign", "accepted", "连续两窗正常，签认本批"),
		},
		labels: map[string]string{"streak": "连续正常窗口", "watched": "本轮复查数量", "windows": "本轮已查窗口"},
		allow: func(r Record, s Step) bool {
			if r.State != "watch" {
				return true
			}
			return (s.Action == "sign") == (platformValue(&r, "streak") == 2)
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			switch {
			case old.State == "checked" && c.Action == "followup":
				r.Fields["watched"] = r.Fields["failed"]
				cloudSet(r, "streak", 0)
				cloudSet(r, "windows", 0)
			case old.State == "watch" && c.Action == "followup":
				n := platformValue(r, "unstable")
				if n > platformValue(r, "watched") {
					return "invalid_fields"
				}
				streak := 0
				if n == 0 {
					streak = platformValue(r, "streak") + 1
				}
				cloudSet(r, "streak", streak)
				cloudSet(r, "windows", platformValue(r, "windows")+1)
			case old.State == "watch" && c.Action == "sign":
				cloudSet(r, "failed", 0)
				cloudSet(r, "passed", r.Quantity)
				r.Fields["result"] = "通过"
			}
			return ""
		},
	})
}

// An endpoint can become ready only after it appears in the simulated
// service inventory. Merely recording the missing entries never restores it.
func cloudReadiness(p Recipe) Recipe {
	p.States["pending_ready"] = "待登记或恢复就绪"
	p.Reserved = append(p.Reserved, "pending_ready")
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(platformStep("checked", "assign", "pending_ready", "区分未登记与未就绪项", platformNumber("unlisted", "未登记数", 0, limit)), "result", "待纠正"),
			cloudAmount("pending_ready", "stock", "pending_ready", "补登记为待就绪项", limit),
			cloudAmount("pending_ready", "checkin", "pending_ready", "确认本批已就绪", limit),
			platformStep("pending_ready", "handover", "correcting", "全量就绪后送复核"),
		},
		labels: map[string]string{"not_ready": "已登记未就绪", "ready_total": "当前就绪合计"},
		allow: func(r Record, s Step) bool {
			missing, waiting := platformValue(&r, "unlisted"), platformValue(&r, "not_ready")
			switch s.Action {
			case "stock":
				return missing > 0
			case "checkin":
				return waiting > 0
			case "handover":
				return missing+waiting == 0
			}
			return true
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			missing, waiting := platformValue(r, "unlisted"), platformValue(r, "not_ready")
			switch c.Action {
			case "assign":
				waiting = platformValue(r, "failed") - missing
				if waiting < 0 {
					return "invalid_fields"
				}
			case "stock":
				missing -= c.Quantity
				waiting += c.Quantity
			case "checkin":
				waiting -= c.Quantity
			case "inspect", "reinspect":
				cloudSet(r, "ready_total", platformValue(r, "passed"))
				return ""
			default:
				return ""
			}
			if missing < 0 || waiting < 0 {
				return "invalid_quantity"
			}
			cloudSet(r, "unlisted", missing)
			cloudSet(r, "not_ready", waiting)
			cloudSet(r, "ready_total", r.Quantity-missing-waiting)
			return ""
		},
	})
}

// Account for late successes separately from duplicate response records.
// Only still-unresolved requests enter another review cycle.
func cloudOutcomes(p Recipe) Recipe {
	p.States["waiting_receipts"] = "等待迟到回执"
	p.Reserved = append(p.Reserved, "waiting_receipts")
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(platformStep("checked", "followup", "waiting_receipts", "登记待补回执", platformNumber("pending_replies", "可能迟到的回执数", 1, limit)), "result", "待纠正"),
			platformStep("waiting_receipts", "handover", "checked", "核对回执并扣除重复", platformNumber("arrived", "收到回执", 0, limit), platformNumber("duplicate_replies", "其中重复", 0, limit)),
		},
		labels: map[string]string{"late_ok": "累计补确认成功"},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			pending, failed := platformValue(r, "pending_replies"), platformValue(r, "failed")
			switch c.Action {
			case "followup":
				if pending > failed {
					return "invalid_fields"
				}
			case "handover":
				confirmed := platformValue(r, "arrived") - platformValue(r, "duplicate_replies")
				if confirmed < 0 || confirmed > pending {
					return "invalid_fields"
				}
				cloudSet(r, "late_ok", platformValue(r, "late_ok")+confirmed)
				cloudSet(r, "failed", failed-confirmed)
				cloudSet(r, "passed", r.Quantity-failed+confirmed)
				if failed == confirmed {
					r.Fields["result"] = "通过"
				}
			}
			return ""
		},
	})
}
