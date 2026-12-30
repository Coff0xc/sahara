package bizsim

// Returning free capacity is independent of withdrawing a sub-allocation.
// A partial return must never move the remaining limit below the live grant.
func cloudDelegation(p Recipe) Recipe {
	limit := p.Steps[0].Max
	steps := []Step{
		cloudAmount("active", "assign", "active", "分派空闲份额", limit),
		cloudAmount("active", "handover", "active", "交回已分派份额", limit),
	}
	labels := map[string]string{"granted": "已分派", "grantable": "未分派可归还"}
	queues := p.Resource == "middleware-pools" || p.Resource == "middleware-threads"
	switch {
	case queues:
		labels["backed_up"] = "等待空闲席位"
		steps = append(steps, cloudAmount("active", "exception", "active", "满载时登记排队请求", limit),
			cloudAmount("active", "resolve", "active", "撤销等待请求", limit))
	case p.Resource == "kubeops-allocatable" || p.Resource == "k8s-resource-quotas":
		steps = append(steps, platformStep("active", "inspect", "active", "调整保障预留", platformNumber("protected", "不可分派的保障核数", 0, limit)))
	}
	return cloudExtend(p, cloudRule{
		steps: steps, labels: labels,
		allow: func(r Record, s Step) bool {
			switch s.Action {
			case "assign", "checkout":
				return platformValue(&r, "grantable") > 0
			case "exception":
				return platformValue(&r, "grantable") == 0 && platformValue(&r, "backed_up") < limit
			case "resolve":
				return platformValue(&r, "backed_up") > 0
			case "handover":
				return platformValue(&r, "granted") > 0
			}
			return true
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			used := platformValue(r, "granted")
			waiting := platformValue(r, "backed_up")
			switch c.Action {
			case "assign":
				used += c.Quantity
			case "handover":
				if c.Quantity > used {
					return "invalid_quantity"
				}
				used -= c.Quantity
				// Waiting work takes the newly freed places before a return.
				served := min(waiting, c.Quantity)
				used += served
				waiting -= served
			case "exception":
				waiting += c.Quantity
			case "resolve":
				waiting -= c.Quantity
			case "checkout", "checkin", "inspect":
			default:
				return ""
			}
			free := cloudRemaining(r) - used - platformValue(r, "protected")
			if free < 0 || waiting < 0 || waiting > limit {
				return "invalid_quantity"
			}
			if queues {
				cloudSet(r, "backed_up", waiting)
			}
			cloudSet(r, "granted", used)
			cloudSet(r, "grantable", free)
			return ""
		},
	})
}

func cloudStorage(p Recipe) Recipe {
	limit := p.Steps[0].Max
	steps := []Step{
		cloudAmount("active", "stock", "active", "写入模拟存量", limit),
		cloudAmount("active", "clean", "active", "回收未保护存量", limit),
	}
	if p.Resource != "docker-disk-usage" {
		steps = append(steps, cloudAmount("active", "extend", "active", "保留指定存量", limit), cloudAmount("active", "rework", "active", "解除存量保留", limit))
	}
	return cloudExtend(p, cloudRule{
		steps: steps, labels: map[string]string{"stored": "在用空间", "pinned": "保留空间", "free_space": "可退空间", "reclaimable": "可回收存量"},
		allow: func(r Record, s Step) bool {
			used, held := platformValue(&r, "stored"), platformValue(&r, "pinned")
			switch s.Action {
			case "stock", "checkout":
				return used < cloudRemaining(&r)
			case "clean", "extend":
				return held < used
			case "rework":
				return held > 0
			}
			return true
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			used, held := platformValue(r, "stored"), platformValue(r, "pinned")
			switch c.Action {
			case "stock":
				used += c.Quantity
			case "clean":
				used -= c.Quantity
			case "extend":
				held += c.Quantity
			case "rework":
				held -= c.Quantity
			case "checkin", "checkout":
			default:
				return ""
			}
			free := cloudRemaining(r) - used
			if free < 0 || held < 0 || held > used {
				return "invalid_quantity"
			}
			cloudSet(r, "stored", used)
			cloudSet(r, "pinned", held)
			cloudSet(r, "free_space", free)
			cloudSet(r, "reclaimable", used-held)
			return ""
		},
	})
}

func cloudMemory(p Recipe) Recipe {
	limit := p.Steps[0].Max
	p.States["resident"] = "工作集占用中"
	p.Reserved = append(p.Reserved, "resident")
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("active", "inspect", "resident", "登记工作集", platformNumber("live", "常驻 MiB", 1, limit), platformNumber("cache", "可回收缓存 MiB", 0, limit)),
			cloudAmount("resident", "clean", "resident", "回收缓存", limit),
			platformStep("resident", "handover", "active", "结束本次工作负载"),
		},
		labels: map[string]string{"peak": "历史峰值 MiB", "headroom": "剩余内存 MiB"},
		allow:  func(r Record, s Step) bool { return s.Action != "clean" || platformValue(&r, "cache") > 0 },
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			live, cache := platformValue(r, "live"), platformValue(r, "cache")
			switch c.Action {
			case "clean":
				cache -= c.Quantity
			case "handover":
				live, cache = 0, 0
			case "inspect", "checkin", "checkout":
			default:
				return ""
			}
			if live+cache > cloudRemaining(r) || cache < 0 {
				return "invalid_fields"
			}
			cloudSet(r, "live", live)
			cloudSet(r, "cache", cache)
			cloudSet(r, "peak", max(platformValue(r, "peak"), live+cache))
			cloudSet(r, "headroom", cloudRemaining(r)-live-cache)
			return ""
		},
	})
}

// Slots are ordinal positions in a fictional pool. A request for a block
// conflicts on any overlap, and checkout gives back the high end first.
func cloudSlots(p Recipe) Recipe {
	half := p.Capacity / 2
	return cloudExtend(p, cloudRule{
		steps:  []Step{platformStep("held", "assign", "held", "指定连续席位", platformNumber("slot_start", "起始席位（同池不可重叠）", 1, half))},
		labels: map[string]string{"slot_end": "末席编号"},
		apply: func(ctx Context, old *Record, c Command, r *Record) string {
			start := platformValue(r, "slot_start")
			if c.Action == "checkout" && start > 0 {
				cloudSet(r, "slot_end", start+cloudRemaining(r)-1)
				if r.State == "released" {
					cloudSet(r, "slot_start", 0)
					cloudSet(r, "slot_end", 0)
				}
				return ""
			}
			if c.Action != "assign" && c.Action != "checkin" {
				return ""
			}
			last := half - r.Quantity + 1
			if start > last {
				return "invalid_fields"
			}
			for pos := max(1, start); pos <= last; pos++ {
				if start != 0 && pos != start {
					break
				}
				end := pos + r.Quantity - 1
				free := true
				for _, other := range ctx.Records {
					if other.ID == old.ID || other.Fields["pool"] != r.Fields["pool"] || other.State != "held" && other.State != "active" {
						continue
					}
					if pos <= platformValue(&other, "slot_end") && end >= platformValue(&other, "slot_start") {
						free = false
						break
					}
				}
				if free {
					cloudSet(r, "slot_start", pos)
					cloudSet(r, "slot_end", end)
					return ""
				}
			}
			return "capacity_exceeded"
		},
	})
}

func cloudStandby(p Recipe) Recipe {
	limit := p.Steps[0].Max
	p.States["covering"] = "备用席位接替中"
	p.Reserved = append(p.Reserved, "covering")
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("active", "assign", "active", "划分主用与备用", platformNumber("standby", "备用数量（至少保留一个主用）", 0, limit-1)),
			cloudAmount("active", "exception", "covering", "登记主用缺口并接替", limit),
			platformStep("covering", "resolve", "active", "原席位恢复并退还备用"),
		},
		labels: map[string]string{"primary": "主用席位", "cover": "接替席位", "spare": "剩余备用"},
		allow:  func(r Record, s Step) bool { return s.Action != "exception" || platformValue(&r, "standby") > 0 },
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			standby, cover := platformValue(r, "standby"), 0
			if c.Action == "exception" {
				cover = c.Quantity
			}
			if c.Action == "checkout" {
				standby = max(0, standby-c.Quantity)
			}
			primary := cloudRemaining(r) - standby
			if primary < 1 && r.State != "released" || cover > min(primary, standby) {
				return "invalid_fields"
			}
			cloudSet(r, "standby", standby)
			cloudSet(r, "primary", primary)
			cloudSet(r, "cover", cover)
			cloudSet(r, "spare", standby-cover)
			return ""
		},
	})
}

func cloudWindow(p Recipe) Recipe {
	p.States["booked"] = "已预约独占窗口"
	p.Reserved = append(p.Reserved, "booked")
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("held", "assign", "booked", "锁定独占时间段", platformNumber("begin", "起始小时", 0, 23), platformNumber("duration", "占用小时", 1, 24)),
			platformStep("booked", "checkin", "active", "按预约领用"),
			platformStep("booked", "cancel", "cancelled", "撤回预约"),
		},
		labels: map[string]string{"until": "结束小时（不含）", "slot_hours": "预留席位小时"},
		apply: func(ctx Context, _ *Record, c Command, r *Record) string {
			if c.Action != "assign" {
				return ""
			}
			begin := platformValue(r, "begin")
			end := begin + platformValue(r, "duration")
			if end > 24 {
				return "invalid_fields"
			}
			for _, o := range ctx.Records {
				if (o.State == "booked" || o.State == "active") && o.Fields["pool"] == r.Fields["pool"] && platformValue(&o, "begin") < end && platformValue(&o, "until") > begin {
					return "capacity_exceeded"
				}
			}
			cloudSet(r, "until", end)
			cloudSet(r, "slot_hours", (end-begin)*r.Quantity)
			return ""
		},
	})
}

func cloudMeter(p Recipe) Recipe {
	instances := p.Resource == "cloud-compute-instances"
	limit := p.Steps[0].Max
	field := platformNumber("metered", "本次核销量", 1, limit)
	if instances {
		field = platformNumber("hours", "本次运行小时", 1, 24)
	}
	p.States["metered"] = "用量待核销"
	p.Reserved = append(p.Reserved, "metered")
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("active", "inspect", "metered", "登记增量用量", field),
			platformStep("metered", "sign", "active", "核销本次用量"),
			platformStep("metered", "rework", "active", "撤销本次读数"),
		},
		labels: map[string]string{"usage_total": "累计核销量", "unbilled": "本次待核销", "meter_balance": "剩余可核销"},
		allow: func(r Record, s Step) bool {
			return instances || s.Action != "inspect" || platformValue(&r, "meter_balance") > 0
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			used, pending := platformValue(r, "usage_total"), platformValue(r, "unbilled")
			balance := platformValue(old, "meter_balance")
			switch c.Action {
			case "inspect":
				pending = platformValue(r, "metered")
				if instances {
					pending = cloudRemaining(r) * platformValue(r, "hours")
				} else if pending > balance {
					return "invalid_fields"
				}
				balance -= pending
			case "sign":
				used += pending
				pending = 0
			case "rework":
				balance += pending
				pending = 0
			case "checkin":
				balance = r.Quantity
			case "checkout":
				balance = min(balance, cloudRemaining(r))
			default:
				return ""
			}
			cloudSet(r, "usage_total", used)
			cloudSet(r, "unbilled", pending)
			if !instances {
				cloudSet(r, "meter_balance", balance)
			}
			return ""
		},
	})
}
