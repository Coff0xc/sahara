package bizsim

// Each busy counter belongs to one lease. Sub-allocations fence releases
// without reserving the same unit twice against the shared pool.
func dataLeaseLimits(plans map[string]Recipe) {
	dataExtension{
		states:   map[string]string{"draining": "等待缓存客户端退出"},
		reserved: []string{"draining"},
		steps: []Step{
			platformStep("active", "depart", "draining", "停止接收新连接并排空"),
			platformStep("draining", "clean", "draining", "确认已退出连接", platformNumber("closed", "本次退出数", 1, 200)),
			platformWhen(platformStep("draining", "resolve", "active", "完成排空并解锁额度"), "busy", "0"),
		},
		allow: func(r Record, a string) bool {
			if a == "depart" || r.State == "draining" && a == "clean" {
				return platformValue(&r, "busy") > 0
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if old.State == "draining" && c.Action == "clean" {
				busy := platformValue(old, "busy") - platformValue(r, "closed")
				if busy < 0 {
					return "invalid_fields"
				}
				dataSet(r, "busy", busy)
				dataSet(r, "idle", dataLeft(r)-busy)
			}
			return ""
		},
	}.apply(plans, "cache-clients")

	dataExtension{
		steps: []Step{
			platformStep("active", "assign", "active", "将连接绑定到事务", platformNumber("bound", "新增事务连接数", 1, 120)),
			platformStep("active", "sign", "active", "完成事务并解除绑定", platformNumber("finished", "完成事务数", 1, 120)),
			platformStep("active", "exception", "active", "撤销未完成事务绑定"),
		},
		labels: map[string]string{"transactions": "未结束事务连接", "rolled_back": "累计回退连接"},
		allow: func(r Record, a string) bool {
			n := platformValue(&r, "transactions")
			switch a {
			case "assign", "clean":
				return platformValue(&r, "busy") > n
			case "sign", "exception":
				return n > 0
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			n := platformValue(old, "transactions")
			switch c.Action {
			case "assign":
				n += platformValue(r, "bound")
			case "sign":
				n -= platformValue(r, "finished")
			case "exception":
				dataSet(r, "rolled_back", platformValue(old, "rolled_back")+n)
				n = 0
			case "clean":
			default:
				return ""
			}
			if n < 0 || n > platformValue(r, "busy") {
				return "invalid_fields"
			}
			dataSet(r, "transactions", n)
			return ""
		},
	}.apply(plans, "database-connections")

	dataExtension{
		states:   map[string]string{"publishing": "等待在途发布确认"},
		reserved: []string{"publishing"},
		steps: []Step{
			platformStep("active", "ship", "publishing", "登记并发发布", platformNumber("per_sender", "每个生产端的在途批次", 1, 100)),
			platformStep("publishing", "sign", "publishing", "核销发布回执", platformNumber("acks", "本次确认批次", 1, 2400)),
			platformWhen(platformStep("publishing", "resolve", "active", "结束发布并释放生产端"), "inflight", "0"),
		},
		labels: map[string]string{"inflight": "在途批次"},
		allow: func(r Record, a string) bool {
			if a == "ship" {
				return platformValue(&r, "busy") > 0
			}
			return a != "sign" || platformValue(&r, "inflight") > 0
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "ship" {
				dataSet(r, "inflight", platformValue(old, "busy")*platformValue(r, "per_sender"))
			}
			if c.Action == "sign" {
				pending := platformValue(old, "inflight") - platformValue(r, "acks")
				if pending < 0 {
					return "invalid_fields"
				}
				dataSet(r, "inflight", pending)
			}
			if c.Action == "resolve" {
				dataSet(r, "busy", 0)
				dataSet(r, "idle", dataLeft(old))
			}
			return ""
		},
	}.apply(plans, "messaging-publishers")

	dataExtension{
		steps: []Step{
			platformStep("active", "extend", "active", "按共享前缀接入新序列", platformNumber("prefix_blocks", "共享块数", 1, 512), platformNumber("suffix_blocks", "新增独占块数", 1, 512)),
			platformStep("active", "handover", "active", "结束共享序列并释放独占块"),
		},
		labels: map[string]string{"pinned": "不可回收块数"},
		allow: func(r Record, a string) bool {
			pinned, busy := platformValue(&r, "pinned"), platformValue(&r, "busy")
			switch a {
			case "extend":
				return pinned == 0 && busy > 0 && busy < dataLeft(&r)
			case "handover":
				return pinned > 0
			case "clean":
				return busy > pinned
			}
			return true
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			busy := platformValue(r, "busy")
			switch c.Action {
			case "extend":
				prefix, suffix := platformValue(r, "prefix_blocks"), platformValue(r, "suffix_blocks")
				if prefix > busy || busy+suffix > dataLeft(r) {
					return "invalid_fields"
				}
				dataSet(r, "pinned", prefix+suffix)
				busy += suffix
			case "handover":
				busy -= platformValue(r, "suffix_blocks")
				dataSet(r, "pinned", 0)
			case "clean":
				if busy < platformValue(r, "pinned") {
					return "invalid_fields"
				}
			default:
				return ""
			}
			dataSet(r, "busy", busy)
			dataSet(r, "idle", dataLeft(r)-busy)
			return ""
		},
	}.apply(plans, "inference-kv-capacity")
}

func dataPowerLimits(plans map[string]Recipe) {
	dataExtension{
		steps: []Step{
			platformStep("active", "assign", "active", "启用作业能耗预算", platformNumber("energy_cap", "剩余任务预算（kWh）", 1, 960)),
			platformStep("active", "stock", "active", "按当前功率计量", platformNumber("hours", "本段运行小时", 1, 48)),
			platformStep("active", "extend", "active", "追加作业能耗预算", platformNumber("increment", "新增 kWh", 1, 960)),
		},
		labels: map[string]string{"consumed": "已用电量（kWh）", "energy_left": "剩余电量（kWh）"},
		allow: func(r Record, a string) bool {
			cap := platformValue(&r, "energy_cap")
			switch a {
			case "assign":
				return cap == 0
			case "stock":
				return platformValue(&r, "load") > 0 && platformValue(&r, "energy_left") >= platformValue(&r, "load")
			case "extend":
				return cap > 0 && cap < 960
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			cap, used := platformValue(r, "energy_cap"), platformValue(old, "consumed")
			switch c.Action {
			case "assign":
			case "stock":
				used += platformValue(r, "load") * platformValue(r, "hours")
			case "extend":
				cap += platformValue(r, "increment")
			default:
				return ""
			}
			if used > cap || cap > 960 {
				return "invalid_fields"
			}
			dataSet(r, "energy_cap", cap)
			dataSet(r, "consumed", used)
			dataSet(r, "energy_left", cap-used)
			return ""
		},
	}.apply(plans, "compute-power-budget")

	// Headroom is part of the lease. It cannot also power a load or be
	// returned while the redundant feed is armed.
	dataExtension{
		steps: []Step{
			platformStep("active", "allocate", "active", "保留供电冗余", platformNumber("headroom", "预留冗余（kW）", 1, 80)),
			platformStep("active", "rework", "active", "取消冗余预留"),
		},
		labels: map[string]string{"usable_kw": "扣除冗余后可用功率"},
		allow: func(r Record, a string) bool {
			h := platformValue(&r, "headroom")
			if r.State != "active" {
				return true
			}
			switch a {
			case "allocate":
				return h == 0 && platformValue(&r, "load") < dataLeft(&r)
			case "rework":
				return h > 0
			case "inspect", "checkout":
				return platformValue(&r, "load")+h < dataLeft(&r)
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if old.State != "active" {
				return ""
			}
			if c.Action == "rework" {
				dataSet(r, "headroom", 0)
			}
			free := dataLeft(r) - platformValue(r, "load") - platformValue(r, "headroom")
			if free < 0 {
				return "invalid_quantity"
			}
			dataSet(r, "usable_kw", free)
			return ""
		},
	}.apply(plans, "datacenter-power")

	dataExtension{
		states:   map[string]string{"burst": "突发流量消化中"},
		reserved: []string{"burst"},
		steps: []Step{
			platformStep("active", "exception", "burst", "登记突发排队量", platformNumber("backlog_mb", "排队数据量（MB）", 1, 4096)),
			platformStep("burst", "handover", "burst", "按空闲带宽消化", platformNumber("duration", "持续秒数", 1, 3600)),
			platformWhen(platformStep("burst", "resolve", "active", "确认排队清空"), "pending_mbit", "0"),
		},
		labels: map[string]string{"pending_mbit": "待传输兆比特"},
		allow: func(r Record, a string) bool {
			if a == "exception" {
				return dataLeft(&r) > platformValue(&r, "load")
			}
			return a != "handover" || platformValue(&r, "pending_mbit") > 0
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "exception" {
				dataSet(r, "pending_mbit", 8*platformValue(r, "backlog_mb"))
			}
			if c.Action == "handover" {
				free := dataLeft(old) - platformValue(old, "load")
				dataSet(r, "pending_mbit", max(0, platformValue(old, "pending_mbit")-free*platformValue(r, "duration")))
			}
			return ""
		},
	}.apply(plans, "cache-traffic")
}
