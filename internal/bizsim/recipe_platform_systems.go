package bizsim

import (
	"maps"
	"strconv"
)

// Extend the compiled catalog without changing old step inputs or the engine's
// partial-progress key. Extra counters describe other quantities (occupied
// space, missing acknowledgements, etc.), never a second copy of processed.
type systemRule struct {
	states, labels map[string]string
	reserve        []string
	steps          []Step
	allow          func(Record, Step) bool
	check          func(Context, *Record, Command, *Record) string
}

type systemBinder func(func(int) systemRule, ...string)

func refineSystems(plans map[string]Recipe) {
	bind := func(makeRule func(int) systemRule, ids ...string) {
		for _, id := range ids {
			base, ok := plans[id]
			if !ok || base.Guard != nil {
				panic("bizsim: invalid system extension " + id)
			}
			plans[id] = extendSystem(base, makeRule(base.Steps[0].Max))
		}
	}
	bind(windowReservation, "ci-runners", "edge-compute", "isolation-cpu", "isolation-processes")
	bind(spaceAccounting(false), "developer-workspace-storage", "filesystem-allocation", "filesystem-inodes", "isolation-memory", "memory-capacity")
	bind(spaceAccounting(true), "ci-cache", "packages-cache", "memory-cache", "edge-buffer")
	bind(rateContract, "blockio-iops", "blockio-throughput", "edge-uplink", "telecom-transit-utilization")
	bind(returnQuarantine, "netstack-tcp", "telecom-number-capacity")
	refineSystemChecks(bind)
	refineSystemOperations(bind)
}

func extendSystem(base Recipe, rule systemRule) Recipe {
	p := base
	maps.Copy(p.States, rule.states)
	if p.Labels == nil {
		p.Labels = make(map[string]string)
	}
	maps.Copy(p.Labels, rule.labels)
	p.Reserved = append(p.Reserved, rule.reserve...)
	p.Steps = append(p.Steps, rule.steps...)
	isAdded := func(state, action string) bool {
		for i := range rule.steps {
			s := &rule.steps[i]
			if s.From == state && s.Action == action {
				return true
			}
		}
		return false
	}
	p.Guard = func(_ Context, r Record, s Step) bool {
		if r.FlowVersion == 0 {
			return !isAdded(r.State, s.Action)
		}
		return rule.allow == nil || rule.allow(r, s)
	}
	p.Check = func(ctx Context, old *Record, cmd Command, next *Record) string {
		// The legacy hooks match action names alone. Do not invoke one when a
		// later stage reuses that verb with a different meaning.
		if base.Check != nil && (old == nil || old.FlowVersion == 0 || !isAdded(old.State, cmd.Action)) {
			if code := base.Check(ctx, old, cmd, next); code != "" {
				return code
			}
		}
		if old == nil || old.FlowVersion == 0 || rule.check == nil {
			return ""
		}
		return rule.check(ctx, old, cmd, next)
	}
	return p
}

func systemUnits(from, action, to, label string, limit int) Step {
	return Step{From: from, Action: action, To: to, Label: label, Min: 1, Max: limit}
}

func leasedUnits(r *Record) int { return r.Quantity - platformValue(r, "processed") }

// A dedicated window reserves a pool's single exclusive lane, including
// across partial returns. Intervals are half open; adjacent slots can coexist.
func windowReservation(_ int) systemRule {
	return systemRule{
		states:  map[string]string{"scheduled": "已预订专用时段"},
		labels:  map[string]string{"end_hour": "结束时刻", "unit_hours": "预订资源小时", "unused_hours": "退回资源小时"},
		reserve: []string{"scheduled"},
		steps: []Step{
			platformStep("held", "assign", "scheduled", "预订专用时段", platformNumber("start_hour", "起始小时", 0, 23), platformNumber("hours", "时长（当日内）", 1, 24)),
			platformStep("scheduled", "checkin", "active", "按预约领用"),
			platformStep("scheduled", "cancel", "cancelled", "释放时段及预留"),
			platformStep("active", "inspect", "active", "核对专用时段用量", platformNumber("elapsed", "实际用时（小时）", 0, 24)),
		},
		allow: func(r Record, s Step) bool {
			if r.State != "active" || r.Fields["hours"] == "" {
				return s.Action != "inspect"
			}
			return (s.Action == "checkout") == (r.Fields["elapsed"] != "")
		},
		check: func(ctx Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "assign":
				start := platformValue(n, "start_hour")
				hours := platformValue(n, "hours")
				end := start + hours
				if end > 24 {
					return "invalid_fields"
				}
				for i := range ctx.Records {
					r := &ctx.Records[i]
					if (r.State == "scheduled" || r.State == "active") && r.Fields["pool"] == n.Fields["pool"] && r.Fields["hours"] != "" &&
						start < platformValue(r, "end_hour") && end > platformValue(r, "start_hour") {
						return "capacity_exceeded"
					}
				}
				n.Fields["end_hour"] = strconv.Itoa(end)
				n.Fields["unit_hours"] = strconv.Itoa(hours * n.Quantity)
			case "inspect":
				spare := platformValue(old, "hours") - platformValue(n, "elapsed")
				if spare < 0 {
					return "invalid_fields"
				}
				n.Fields["unused_hours"] = strconv.Itoa(spare * n.Quantity)
			}
			return ""
		},
	}
}

// Tracked allocations must be emptied before capacity can return to the
// pool. A dirty cache additionally requires writeback before reclamation.
func spaceAccounting(buffer bool) func(int) systemRule {
	return func(limit int) systemRule {
		r := systemRule{
			states:  map[string]string{"occupied": "占用待回收"},
			labels:  map[string]string{"in_use": "已占用", "dirty": "待回写", "reclaimable": "可回收"},
			reserve: []string{"occupied"},
			steps: []Step{
				systemUnits("active", "stock", "occupied", "登记占用", limit),
				systemUnits("occupied", "clean", "occupied", "分批回收空闲空间", limit),
				platformStep("occupied", "sign", "active", "核对已清空"),
			},
			allow: func(r Record, s Step) bool {
				switch s.Action {
				case "clean":
					return platformValue(&r, "reclaimable") > 0
				case "ship":
					return platformValue(&r, "dirty") > 0
				case "sign":
					return platformValue(&r, "in_use") == 0
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, n *Record) string {
				used, dirty := platformValue(old, "in_use"), platformValue(old, "dirty")
				switch c.Action {
				case "stock":
					used = c.Quantity
					dirty = platformValue(n, "dirty")
					if used > leasedUnits(old) || dirty > used {
						return "invalid_quantity"
					}
				case "ship":
					dirty -= c.Quantity
				case "clean":
					used -= c.Quantity
				default:
					return ""
				}
				if dirty < 0 || used < dirty {
					return "invalid_quantity"
				}
				n.Fields["in_use"] = strconv.Itoa(used)
				if buffer {
					n.Fields["dirty"] = strconv.Itoa(dirty)
				}
				n.Fields["reclaimable"] = strconv.Itoa(used - dirty)
				return ""
			},
		}
		if buffer {
			r.steps[0].Fields = []Field{platformNumber("dirty", "其中待回写数量", 0, limit)}
			r.steps = append(r.steps, systemUnits("occupied", "ship", "occupied", "分批确认回写", limit))
		}
		return r
	}
}

func rateContract(limit int) systemRule {
	peak := platformNumber("peak_rate", "观测峰值", 0, 2*limit)
	return systemRule{
		states:  map[string]string{"metered": "峰值已记录", "throttled": "等待限额复测"},
		labels:  map[string]string{"excess_rate": "超出额度", "margin": "剩余速率"},
		reserve: []string{"metered", "throttled"},
		steps: []Step{
			platformStep("active", "inspect", "metered", "测算速率余量", peak),
			platformStep("metered", "sign", "active", "确认在额内"),
			platformStep("metered", "rework", "throttled", "登记超额调整"),
			platformStep("throttled", "reinspect", "metered", "核对调整后峰值", peak),
			platformStep("throttled", "exception", "active", "登记停用超额负载"),
		},
		allow: func(r Record, s Step) bool {
			if r.State != "metered" {
				return true
			}
			return (s.Action == "sign") == (platformValue(&r, "excess_rate") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action != "inspect" && c.Action != "reinspect" && c.Action != "exception" {
				return ""
			}
			if c.Action == "exception" {
				n.Fields["peak_rate"] = "0"
			}
			delta := leasedUnits(old) - platformValue(n, "peak_rate")
			n.Fields["excess_rate"] = strconv.Itoa(max(0, -delta))
			n.Fields["margin"] = strconv.Itoa(max(0, delta))
			return ""
		},
	}
}

func returnQuarantine(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"quarantine": "暂缓再分配", "verified": "已核清占用"},
		labels:  map[string]string{"pending_clear": "待解除占用"},
		reserve: []string{"quarantine", "verified"},
		steps: []Step{
			systemUnits("active", "exception", "quarantine", "登记残留占用", limit),
			systemUnits("quarantine", "resolve", "quarantine", "分批解除残留", limit),
			platformStep("quarantine", "inspect", "verified", "复核已无残留"),
			platformStep("verified", "sign", "active", "允许归还"),
			platformStep("verified", "reopen", "quarantine", "登记复发", platformNumber("recurring", "复发数量", 1, limit)),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "quarantine" || (s.Action == "resolve") == (platformValue(&r, "pending_clear") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			pending := c.Quantity
			switch c.Action {
			case "reopen":
				pending = platformValue(n, "recurring")
			case "resolve":
				pending = platformValue(old, "pending_clear") - c.Quantity
			case "exception":
			default:
				return ""
			}
			if pending < 0 || pending > leasedUnits(old) {
				return "invalid_quantity"
			}
			n.Fields["pending_clear"] = strconv.Itoa(pending)
			return ""
		},
	}
}
