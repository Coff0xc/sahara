package bizsim

import "slices"

// Reserve the original sample window while a corrective branch is in
// progress. Corrective work never signs off a measurement: it leads back
// to the existing reinspection step or records a breach.
func dataRecovery(plans map[string]Recipe) {
	begin := func(to, label string, fields ...Field) Step {
		return platformWhen(platformStep("measured", "assign", to, label, fields...), "verdict", "超限")
	}
	repair := func(id string, d dataExtension) {
		for _, s := range d.steps {
			if _, ok := d.states[s.To]; ok && !slices.Contains(d.reserved, s.To) {
				d.reserved = append(d.reserved, s.To)
			}
		}
		d.apply(plans, id)
	}
	repair("accelerator-latency", dataExtension{
		states: map[string]string{"reroute": "等待备用链路", "probe": "备用路径待确认"},
		steps: []Step{
			begin("reroute", "登记受阻链路", platformNumber("affected", "受阻组数", 1, 64)),
			platformStep("reroute", "handover", "probe", "选定独占环路", platformChoice("circuit", "备用环路", "甲环", "乙环")),
			platformStep("probe", "resolve", "repeat", "确认连通组数", platformNumber("reachable", "已连通组数", 1, 64)),
			platformStep("probe", "rework", "reroute", "退回重选环路"),
		},
		check: func(ctx Context, _ *Record, c Command, r *Record) string {
			switch c.Action {
			case "assign":
				if platformValue(r, "affected") > r.Quantity {
					return "invalid_fields"
				}
			case "handover":
				for _, o := range ctx.Records {
					if o.State == "probe" && o.Fields["circuit"] == r.Fields["circuit"] {
						return "capacity_exceeded"
					}
				}
			case "resolve":
				if r.Fields["affected"] != r.Fields["reachable"] {
					return "invalid_fields"
				}
			}
			return ""
		},
	})
	repair("compute-collective-benchmark", dataExtension{
		states: map[string]string{"barrier": "等待集合成员到齐"},
		steps: []Step{
			begin("barrier", "划分同步集合", platformNumber("width", "每集合组数（须整除总组数）", 1, 32)),
			platformStep("barrier", "checkin", "barrier", "登记同步成员到齐", platformNumber("joined", "本次到齐数", 1, 32)),
			platformWhen(platformStep("barrier", "resolve", "repeat", "完整集合重新计时"), "waiting_members", "0"),
		},
		labels: map[string]string{"ready_groups": "已到齐集合数", "waiting_members": "待到齐组数"},
		allow:  func(r Record, a string) bool { return a != "checkin" || platformValue(&r, "waiting_members") > 0 },
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if r.State != "barrier" {
				return ""
			}
			width := platformValue(r, "width")
			if width < 1 || r.Quantity%width != 0 {
				return "invalid_fields"
			}
			left := r.Quantity
			if c.Action == "checkin" {
				left = platformValue(old, "waiting_members") - platformValue(r, "joined")
			}
			if left < 0 {
				return "invalid_fields"
			}
			dataSet(r, "waiting_members", left)
			dataSet(r, "ready_groups", (r.Quantity-left)/width)
			return ""
		},
	})
	repair("database-replicas", dataExtension{
		states: map[string]string{"catchup": "副本追平中"},
		steps: []Step{
			begin("catchup", "核实未同步批次", platformNumber("lag", "初始落后批次", 1, 10000)),
			platformStep("catchup", "stock", "catchup", "登记同步与本轮新增", platformNumber("applied", "已同步批次", 1, 10000), platformNumber("incoming", "本轮新增批次", 0, 10000)),
			platformWhen(platformStep("catchup", "resolve", "repeat", "追平后复测同步延迟"), "outstanding", "0"),
			platformStep("catchup", "exception", "breach", "记录未追平差额"),
		},
		labels: map[string]string{"outstanding": "待同步批次"},
		allow: func(r Record, a string) bool {
			return r.State != "catchup" || a == "resolve" || platformValue(&r, "outstanding") > 0
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "assign" {
				r.Fields["outstanding"] = r.Fields["lag"]
			}
			if c.Action == "stock" {
				left := platformValue(old, "outstanding") + platformValue(r, "incoming") - platformValue(r, "applied")
				if left < 0 || left > 10000 {
					return "invalid_fields"
				}
				dataSet(r, "outstanding", left)
			}
			return ""
		},
	})
	repair("database-slow", dataExtension{
		states: map[string]string{"timing": "慢查询耗时分解", "blocked": "排队等待待核销"},
		steps: []Step{
			begin("timing", "分解尾部耗时", platformNumber("execution", "执行毫秒", 1, 5000), platformNumber("wait_ms", "等待毫秒（合计须等于95分位）", 0, 5000)),
			platformWhen(platformStep("timing", "resolve", "repeat", "执行阶段复测"), "wait_ms", "0"),
			platformStep("timing", "escalate", "blocked", "转交等待队列复核"),
			platformStep("blocked", "clean", "repeat", "确认等待时间消除", platformNumber("saved_ms", "消除等待毫秒", 1, 5000)),
		},
		allow: func(r Record, a string) bool {
			return r.State != "timing" || a != "escalate" || platformValue(&r, "wait_ms") > 0
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "assign" && platformValue(r, "execution")+platformValue(r, "wait_ms") != platformValue(r, "p95") {
				return "invalid_fields"
			}
			if c.Action == "clean" && r.Fields["saved_ms"] != r.Fields["wait_ms"] {
				return "invalid_fields"
			}
			return ""
		},
	})
	repair("aiasset-inference-latency", dataExtension{
		states: map[string]string{"cold": "冷启动样本预热中"},
		steps: []Step{
			begin("cold", "区分冷启动样本", platformNumber("cold_count", "冷启动组数", 1, 100)),
			platformStep("cold", "resolve", "repeat", "核对预热覆盖", platformNumber("primed", "已预热组数", 1, 100)),
			platformStep("cold", "exception", "breach", "保留冷启动基线并记录偏差"),
		},
		labels: map[string]string{"warm_count": "原热启动组数"},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "assign" {
				warm := r.Quantity - platformValue(r, "cold_count")
				if warm < 0 {
					return "invalid_fields"
				}
				dataSet(r, "warm_count", warm)
			}
			if c.Action == "resolve" && r.Fields["primed"] != r.Fields["cold_count"] {
				return "invalid_fields"
			}
			return ""
		},
	})
	repair("inference-first-response", dataExtension{
		states: map[string]string{"prefill": "等待首段预算分配"},
		steps: []Step{
			begin("prefill", "拆分首段耗时", platformNumber("queue_ms", "排队毫秒", 0, 3500), platformNumber("prefill_ms", "首段计算毫秒", 1, 3500)),
			platformStep("prefill", "resolve", "repeat", "核实两阶段耗时改善", platformNumber("cut_wait", "减少排队毫秒", 0, 3500), platformNumber("cut_work", "减少计算毫秒", 0, 3500)),
		},
		labels: map[string]string{"other_ms": "其他开销（毫秒）", "estimated": "调整后预计毫秒"},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			queue, work, tail := platformValue(r, "queue_ms"), platformValue(r, "prefill_ms"), platformValue(r, "p95")
			if c.Action == "assign" {
				if queue+work > tail {
					return "invalid_fields"
				}
				dataSet(r, "other_ms", tail-queue-work)
			}
			if c.Action == "resolve" {
				q, w := platformValue(r, "cut_wait"), platformValue(r, "cut_work")
				if q > queue || w > work || q+w == 0 {
					return "invalid_fields"
				}
				dataSet(r, "estimated", tail-q-w)
			}
			return ""
		},
	})
	repair("inference-queue", dataExtension{
		states: map[string]string{"queueing": "等待分轮消化"},
		steps: []Step{
			begin("queueing", "分配同轮并发名额", platformNumber("parallel", "并发组数", 1, 80)),
			platformStep("queueing", "depart", "queueing", "完成一轮排队"),
			platformWhen(platformStep("queueing", "resolve", "repeat", "队列清空后复测"), "waiting", "0"),
			platformStep("queueing", "extend", "queueing", "增加并发组数", platformNumber("extra", "新增组数", 1, 80)),
		},
		labels: map[string]string{"waiting": "等待组数", "waves": "预计还需轮次"},
		allow: func(r Record, a string) bool {
			if a == "extend" {
				return platformValue(&r, "waves") > 1
			}
			return a != "depart" || platformValue(&r, "waiting") > 0
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if r.State != "queueing" {
				return ""
			}
			n, k := platformValue(old, "waiting"), platformValue(r, "parallel")
			switch c.Action {
			case "assign":
				n = r.Quantity
			case "depart":
				n = max(0, n-k)
			case "extend":
				k += platformValue(r, "extra")
				if k > n {
					return "invalid_fields"
				}
			}
			if k < 1 || k > r.Quantity {
				return "invalid_fields"
			}
			dataSet(r, "parallel", k)
			dataSet(r, "waiting", n)
			dataSet(r, "waves", (n+k-1)/k)
			return ""
		},
	})
	repair("messaging-latency", dataExtension{
		states: map[string]string{"redelivery": "补投延误消息", "ackwait": "核实补投回执"},
		steps: []Step{
			begin("redelivery", "划出待补投组", platformNumber("late_count", "未确认组数", 1, 80)),
			platformStep("redelivery", "ship", "ackwait", "提交本轮补投", platformNumber("sent", "补投组数", 1, 80)),
			platformStep("ackwait", "sign", "redelivery", "登记本轮确认量", platformNumber("acknowledged", "已确认组数", 0, 80)),
			platformWhen(platformStep("redelivery", "resolve", "repeat", "补投确认后复测"), "awaiting", "0"),
		},
		labels: map[string]string{"awaiting": "仍未确认"},
		allow:  func(r Record, a string) bool { return a != "ship" || platformValue(&r, "awaiting") > 0 },
		check: func(_ Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "assign":
				if platformValue(r, "late_count") > r.Quantity {
					return "invalid_fields"
				}
				r.Fields["awaiting"] = r.Fields["late_count"]
			case "ship":
				if platformValue(r, "sent") > platformValue(old, "awaiting") {
					return "invalid_fields"
				}
			case "sign":
				if old.State != "ackwait" {
					return ""
				}
				ack := platformValue(r, "acknowledged")
				if ack > platformValue(old, "sent") {
					return "invalid_fields"
				}
				dataSet(r, "awaiting", platformValue(old, "awaiting")-ack)
			}
			return ""
		},
	})
	repair("streaming-watermark", dataExtension{
		states: map[string]string{"grace": "迟到窗口待核", "late_data": "超窗数据待补算"},
		steps: []Step{
			begin("grace", "核算允许迟到窗口", platformNumber("grace_sec", "允许迟到秒数", 0, 300)),
			platformWhen(platformStep("grace", "resolve", "repeat", "窗口内重测水位"), "overflow", "0"),
			platformStep("grace", "rework", "late_data", "登记超窗补算组", platformNumber("late_groups", "补算组数", 1, 64)),
			platformStep("late_data", "handover", "repeat", "交接完整补算结果", platformNumber("rebuilt", "补算完成组数", 1, 64)),
		},
		labels: map[string]string{"overflow": "超窗秒数"},
		allow: func(r Record, a string) bool {
			return r.State != "grace" || a != "rework" || platformValue(&r, "overflow") > 0
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			switch c.Action {
			case "assign":
				dataSet(r, "overflow", max(0, platformValue(r, "p95")-platformValue(r, "grace_sec")))
			case "rework":
				if r.State == "late_data" && platformValue(r, "late_groups") > r.Quantity {
					return "invalid_fields"
				}
			case "handover":
				if r.Fields["rebuilt"] != r.Fields["late_groups"] {
					return "invalid_fields"
				}
			}
			return ""
		},
	})
	repair("warehouse-freshness", dataExtension{
		states: map[string]string{"upstream": "等待上游批次补齐", "reconciled": "等待入仓核量"},
		steps: []Step{
			begin("upstream", "核实上游断批", platformNumber("missing_batches", "缺失批次", 1, 64)),
			platformStep("upstream", "stock", "upstream", "补到上游批次", platformNumber("received", "本次到达", 1, 64)),
			platformWhen(platformStep("upstream", "inspect", "reconciled", "核对补到批次"), "pending_batches", "0"),
			platformStep("reconciled", "resolve", "repeat", "入仓总量确认", platformNumber("total_batches", "完整批次数", 1, 64)),
			platformStep("reconciled", "rework", "upstream", "退回重复批次", platformNumber("duplicates", "重复批次", 1, 64)),
		},
		labels: map[string]string{"pending_batches": "上游待补批次"},
		allow:  func(r Record, a string) bool { return a != "stock" || platformValue(&r, "pending_batches") > 0 },
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "resolve" && platformValue(r, "total_batches") != r.Quantity {
				return "invalid_fields"
			}
			if r.State != "upstream" {
				return ""
			}
			n := platformValue(r, "missing_batches")
			if n > r.Quantity {
				return "invalid_fields"
			}
			if c.Action == "stock" {
				n = platformValue(old, "pending_batches") - platformValue(r, "received")
			}
			if c.Action == "rework" {
				n = platformValue(r, "duplicates")
			}
			if n < 0 || n > platformValue(r, "missing_batches") {
				return "invalid_fields"
			}
			dataSet(r, "pending_batches", n)
			return ""
		},
	})
}
