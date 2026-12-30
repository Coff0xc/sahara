package bizsim

import "strconv"

func refineData(plans map[string]Recipe) {
	refineDataPools(plans)
	refineDataJobs(plans)
	refineDataQuality(plans)
	refineDataSamples(plans)
	refineDataAccounting(plans)
	dataRecovery(plans)
	dataLeaseLimits(plans)
	dataPowerLimits(plans)
}

// Extend the base workflow without replacing its quantity checks, reservation
// logic or partial counter. New actions must have a unique (state, action)
// pair so clients can still select a form using the original step contract.
type dataExtension struct {
	steps          []Step
	states, labels map[string]string
	reserved       []string
	allow          func(Record, string) bool
	check          func(Context, *Record, Command, *Record) string
}

func (d dataExtension) apply(plans map[string]Recipe, ids ...string) {
	for _, id := range ids {
		p, ok := plans[id]
		if !ok {
			panic("bizsim: missing data plan " + id)
		}
		for key, label := range d.states {
			p.States[key] = label
		}
		p.Reserved = append(p.Reserved, d.reserved...)
		if p.Labels == nil {
			p.Labels = map[string]string{}
		}
		for key, label := range d.labels {
			p.Labels[key] = label
		}
		added := map[[2]string]bool{}
		for _, s := range d.steps {
			added[[2]string{s.From, s.Action}] = true
		}
		p.Steps = append(p.Steps, d.steps...)
		baseGuard, baseCheck := p.Guard, p.Check
		p.Guard = func(ctx Context, r Record, s Step) bool {
			if added[[2]string{s.From, s.Action}] {
				if r.FlowVersion == 0 {
					return false
				}
			} else if baseGuard != nil && !baseGuard(ctx, r, s) {
				return false
			}
			return r.FlowVersion == 0 || d.allow == nil || d.allow(r, s.Action)
		}
		p.Check = func(ctx Context, old *Record, cmd Command, r *Record) string {
			// A new step may reuse the action of an unrelated base form.
			if baseCheck != nil && (old == nil || !added[[2]string{old.State, cmd.Action}]) {
				if code := baseCheck(ctx, old, cmd, r); code != "" {
					return code
				}
			}
			if old == nil || old.FlowVersion == 0 || d.check == nil {
				return ""
			}
			return d.check(ctx, old, cmd, r)
		}
		plans[id] = p
	}
}

func dataSet(r *Record, key string, n int) { r.Fields[key] = strconv.Itoa(n) }
func dataLeft(r *Record) int               { return r.Quantity - platformValue(r, "processed") }

func refineDataPools(plans map[string]Recipe) {
	// Busy connections and pinned storage cannot be returned as free
	// capacity. Quarantined units still count until the balance is cleared.
	for _, spec := range []struct {
		ids          []string
		load, unload string
		deferRelease bool
	}{
		{[]string{"database-connections", "cache-clients", "messaging-publishers"}, "登记在途连接", "结清在途连接", false},
		{[]string{"database-storage", "warehouse-facts"}, "登记分区写入量", "回收已迁移空间", true},
		{[]string{"inference-kv-capacity"}, "登记上下文占用块", "释放已结束上下文", false},
		{[]string{"backup-utilization"}, "保留归档空间", "核销到期归档", true},
	} {
		steps := []Step{
			platformStep("active", "stock", "active", spec.load, platformNumber("occupied", "本次占用（不超过空闲）", 1, 4096)),
			platformStep("active", "clean", "active", spec.unload, platformNumber("freed", "本次释放（不超过占用）", 1, 4096)),
		}
		if spec.deferRelease {
			steps = append(steps, platformStep("active", "sign", "active", "确认本次待回收空间已可释放"))
		}
		dataExtension{steps: steps,
			labels: map[string]string{"busy": "使用中", "idle": "可归还", "pending_free": "待核销回收量"},
			allow: func(r Record, a string) bool {
				if r.State != "active" {
					return true
				}
				busy, pending := platformValue(&r, "busy"), platformValue(&r, "pending_free")
				switch a {
				case "stock", "checkout":
					return busy < dataLeft(&r)
				case "clean":
					return busy > pending
				case "sign":
					return pending > 0
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				if old.State != "active" && c.Action != "checkin" {
					return ""
				}
				busy, pending := platformValue(old, "busy"), platformValue(old, "pending_free")
				switch c.Action {
				case "stock":
					busy += platformValue(r, "occupied")
				case "clean":
					pending += platformValue(r, "freed")
					if !spec.deferRelease {
						busy -= pending
						pending = 0
					}
				case "sign":
					busy -= pending
					pending = 0
				}
				if busy < pending || busy > dataLeft(r) {
					return "invalid_quantity"
				}
				dataSet(r, "busy", busy)
				dataSet(r, "idle", dataLeft(r)-busy)
				if spec.deferRelease {
					dataSet(r, "pending_free", pending)
				}
				return ""
			},
		}.apply(plans, spec.ids...)
	}

	// A protection circuit is exclusive across both pools. Its reservation
	// does not change nominal quantity or the original partial return counter.
	dataExtension{
		steps: []Step{
			platformStep("held", "extend", "held", "申请跨池保护通道", platformChoice("route", "保护通道", "环路甲", "环路乙")),
			platformStep("held", "rework", "held", "撤下备用通道"),
			platformStep("active", "handover", "active", "切换主备通道"),
		},
		labels: map[string]string{"path_role": "流量承载", "protected": "保护带宽"},
		allow: func(r Record, a string) bool {
			has := r.Fields["path_role"] != "" && r.Fields["path_role"] != "单路"
			switch a {
			case "extend":
				return !has
			case "rework", "handover":
				return has
			}
			return true
		},
		check: func(ctx Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "extend":
				for _, o := range ctx.Records {
					if o.ID != old.ID && (o.State == "held" || o.State == "active") && o.Fields["route"] == r.Fields["route"] && platformValue(&o, "protected") > 0 {
						return "capacity_exceeded"
					}
				}
				r.Fields["path_role"] = "主路"
				dataSet(r, "protected", r.Quantity)
			case "cancel", "rework":
				if r.Fields["route"] != "" {
					r.Fields["route"] = "无"
					r.Fields["path_role"] = "单路"
					dataSet(r, "protected", 0)
				}
			case "handover":
				if r.Fields["path_role"] == "主路" {
					r.Fields["path_role"] = "备路"
				} else {
					r.Fields["path_role"] = "主路"
				}
			case "checkout":
				if platformValue(old, "protected") > 0 {
					dataSet(r, "protected", dataLeft(r))
				}
			}
			return ""
		},
	}.apply(plans, "compute-fabric-traffic", "accelerator-bandwidth")
	dataMeteredPools(plans)
}

func dataMeteredPools(plans map[string]Recipe) {
	// Peak demand is a simultaneous budget, whereas card-hours are consumed
	// irreversibly within an allocation. A curtailment only lowers the peak.
	for _, spec := range []struct {
		ids        []string
		unit       string
		cumulative bool
	}{
		{[]string{"compute-group-quotas"}, "卡时", true},
		{[]string{"compute-power-budget", "datacenter-power"}, "kW", false},
		{[]string{"cache-traffic"}, "Mbps", false},
	} {
		steps := []Step{platformStep("active", "inspect", "active", "登记实耗", platformNumber("draw", "本次用量（"+spec.unit+"）", 1, 2000))}
		if !spec.cumulative {
			steps = append(steps, platformStep("active", "resolve", "active", "确认削峰", platformNumber("drop", "本次削减量", 1, 2000)))
		}
		dataExtension{steps: steps, labels: map[string]string{"load": "在用份额", "spent": "累计核销", "margin": "未用余量"},
			allow: func(r Record, a string) bool {
				load := platformValue(&r, "load")
				switch a {
				case "resolve":
					return load > 0
				case "inspect":
					return load < dataLeft(&r)
				case "checkout":
					return spec.cumulative || load < dataLeft(&r)
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				if old.State != "active" {
					return ""
				}
				load := platformValue(old, "load")
				switch c.Action {
				case "inspect":
					load += platformValue(r, "draw")
				case "resolve":
					load -= platformValue(r, "drop")
				case "checkout":
					if spec.cumulative {
						spent := min(load, c.Quantity)
						load -= spent
						dataSet(r, "spent", platformValue(old, "spent")+spent)
					}
				}
				if load < 0 || load > dataLeft(r) {
					return "invalid_quantity"
				}
				dataSet(r, "load", load)
				dataSet(r, "margin", dataLeft(r)-load)
				return ""
			},
		}.apply(plans, spec.ids...)
	}

	dataExtension{
		steps: []Step{
			platformStep("held", "inspect", "held", "核算电池续航", platformNumber("energy", "可用电量（kWh）", 1, 600), platformNumber("minutes", "要求支撑分钟", 1, 360)),
			platformStep("held", "rework", "held", "补充电量", platformNumber("added", "补充电量（kWh）", 1, 600)),
		},
		labels: map[string]string{"runtime": "可支撑分钟", "shortfall": "缺少电量（kWh）"},
		allow: func(r Record, a string) bool {
			short := platformValue(&r, "shortfall")
			switch a {
			case "checkin":
				return short == 0
			case "rework":
				return short > 0
			}
			return true
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action != "inspect" && c.Action != "rework" {
				return ""
			}
			energy := platformValue(r, "energy")
			if c.Action == "rework" {
				extra := platformValue(r, "added")
				if extra > platformValue(r, "shortfall") {
					return "invalid_fields"
				}
				energy += extra
				dataSet(r, "energy", energy)
			}
			dataSet(r, "runtime", 60*energy/r.Quantity)
			dataSet(r, "shortfall", max(0, (r.Quantity*platformValue(r, "minutes")+59)/60-energy))
			return ""
		},
	}.apply(plans, "datacenter-ups")
	dataExtension{
		steps: []Step{platformStep("held", "inspect", "held", "核验可借卡", platformNumber("faulty", "待更换卡数", 0, 32)),
			platformStep("held", "resolve", "held", "补齐可借卡", platformNumber("replaced", "本次替换卡数", 1, 32))},
		labels: map[string]string{"usable": "可借卡数"},
		allow: func(r Record, a string) bool {
			n := platformValue(&r, "faulty")
			switch a {
			case "inspect":
				return r.Fields["faulty"] == ""
			case "resolve":
				return n > 0
			case "checkin":
				return n == 0
			}
			return true
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action != "inspect" && c.Action != "resolve" {
				return ""
			}
			bad := platformValue(r, "faulty")
			if c.Action == "resolve" {
				bad -= platformValue(r, "replaced")
			}
			if bad < 0 || bad > r.Quantity {
				return "invalid_fields"
			}
			dataSet(r, "faulty", bad)
			dataSet(r, "usable", r.Quantity-bad)
			return ""
		},
	}.apply(plans, "accelerator-reserve")
}
