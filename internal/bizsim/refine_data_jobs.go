package bizsim

func refineDataJobs(plans map[string]Recipe) {
	// A booked line can take a bounded work plan. Its throughput is per
	// handover, not per order. Pausing and resuming preserves the counters.
	for _, spec := range []struct {
		id, unit, output string
		compress         bool
	}{
		{"rag-chunks", "每篇切片数", "产出切片", false},
		{"rag-embedding", "每批向量数", "产出向量", false},
		{"warehouse-aggregation", "每批源行数", "已汇总源行", false},
		{"inference-batching", "每批请求数", "已处理请求", false},
		{"compute-job-queue", "每作业卡时", "已用卡时", false},
		{"database-maintenance", "每表维护分钟", "已用工时（分钟）", false},
		{"backup-compression", "压缩后百分比", "压缩后占用（GiB）", true},
	} {
		rateMax := 512
		if spec.compress {
			rateMax = 100
		}
		steps := []Step{platformStep("booked", "allocate", "booked", "核定每轮处理上限",
			platformNumber("cost", spec.unit, 1, rateMax), platformNumber("budget", "每轮可用额度（产出单位）", 1, 4096))}
		if spec.compress {
			steps = append(steps, platformStep("ready", "inspect", "ready", "核验可用存储空间", platformNumber("space", "可用 GiB", 1, 4096)))
		} else {
			steps = append(steps, platformStep("paused", "extend", "paused", "增补单轮额度", platformNumber("increase", "新增额度", 1, 4096)))
		}
		dataExtension{
			steps:  steps,
			labels: map[string]string{"batch_max": "每轮可办上限", "output": spec.output, "need_space": "缺口（GiB）"},
			allow: func(r Record, a string) bool {
				switch a {
				case "extend":
					return platformValue(&r, "batch_max") > 0 && platformValue(&r, "batch_max") < dataLeft(&r)
				case "sign":
					return platformValue(&r, "need_space") == 0
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				cost, budget := platformValue(r, "cost"), platformValue(r, "budget")
				scale := 1
				if spec.compress {
					scale = 100
				}
				switch c.Action {
				case "allocate", "extend":
					if c.Action == "extend" {
						budget += platformValue(r, "increase")
						dataSet(r, "budget", budget)
					}
					maxBatch := budget * scale / cost
					if maxBatch == 0 {
						return "invalid_fields"
					}
					dataSet(r, "batch_max", min(maxBatch, r.Quantity))
				case "handover":
					if cost > 0 {
						if c.Quantity > platformValue(old, "batch_max") {
							return "invalid_quantity"
						}
						dataSet(r, "output", platformValue(old, "output")+(c.Quantity*cost+scale-1)/scale)
					}
				case "inspect":
					need := platformValue(r, "output")
					if cost == 0 {
						need = r.Quantity
					}
					dataSet(r, "need_space", max(0, need-platformValue(r, "space")))
				}
				return ""
			},
		}.apply(plans, spec.id)
	}
	// Backfill only the unfinished window. Pending data cannot be handed
	// over before the matching catch-up quantity has been confirmed.
	dataExtension{
		steps: []Step{
			platformStep("running", "inspect", "running", "标记待补算批次", platformNumber("late", "本次迟到批次", 1, 160)),
			platformStep("running", "rework", "running", "登记本次补算", platformNumber("caught", "补算完成批次", 1, 160)),
		},
		labels: map[string]string{"delayed": "仍待补算", "clear": "可交接批次"},
		allow: func(r Record, a string) bool {
			n := platformValue(&r, "delayed")
			switch a {
			case "inspect", "handover":
				return n < dataLeft(&r)
			case "rework":
				return n > 0
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			delayed := platformValue(old, "delayed")
			switch c.Action {
			case "inspect":
				delayed += platformValue(r, "late")
			case "rework":
				delayed -= platformValue(r, "caught")
			case "handover":
			default:
				return ""
			}
			if delayed < 0 || delayed > dataLeft(r) {
				return "invalid_quantity"
			}
			dataSet(r, "delayed", delayed)
			dataSet(r, "clear", dataLeft(r)-delayed)
			return ""
		},
	}.apply(plans, "streaming-late", "messaging-lag")
	dataExtension{
		steps: []Step{platformStep("running", "inspect", "running", "复查装载命中", platformNumber("cold", "尚未命中批次", 0, 32)),
			platformStep("running", "rework", "running", "重新装载冷批次", platformNumber("warmed", "重载批次", 1, 32))},
		labels: map[string]string{"warm": "已命中待交接"},
		allow: func(r Record, a string) bool {
			cold := platformValue(&r, "cold")
			switch a {
			case "rework":
				return cold > 0
			case "inspect", "handover":
				return cold == 0
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if old.State != "running" {
				return ""
			}
			cold := platformValue(r, "cold")
			if c.Action == "rework" {
				cold -= platformValue(r, "warmed")
			}
			if cold < 0 || cold > dataLeft(r) {
				return "invalid_fields"
			}
			dataSet(r, "cold", cold)
			dataSet(r, "warm", dataLeft(r)-cold)
			return ""
		},
	}.apply(plans, "cache-warming")

	dataDispatch(plans)
}

func dataDispatch(plans map[string]Recipe) {
	// An ordered feed can acknowledge a contiguous prefix before the rest
	// ships. A later discrepancy cannot revoke that confirmed prefix.
	dataExtension{
		steps: []Step{
			platformStep("dispatching", "sign", "dispatching", "确认已交付前缀", platformNumber("ack", "本次确认批次", 1, 128)),
			platformStep("retry", "handover", "retry", "分批补回执", platformNumber("recovered", "本次补齐批次", 1, 128)),
		},
		labels: map[string]string{"prefix": "累计确认前缀", "unacked": "已交付未确认", "recovered_sum": "补齐待复查"},
		allow: func(r Record, a string) bool {
			if a == "sign" && r.State == "dispatching" {
				return r.Fields["order"] == "顺序" && platformValue(&r, "unacked") > 0
			}
			if a == "handover" {
				return platformValue(&r, "recovered_sum") < platformValue(&r, "missing")
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "sign", "ship":
				if old.State != "dispatching" {
					return ""
				}
				prefix := platformValue(old, "prefix")
				if c.Action == "sign" {
					prefix += platformValue(r, "ack")
				}
				sent := platformValue(r, "processed")
				if prefix > sent {
					return "invalid_fields"
				}
				dataSet(r, "prefix", prefix)
				dataSet(r, "unacked", sent-prefix)
			case "handover":
				sum := platformValue(old, "recovered_sum") + platformValue(r, "recovered")
				if sum > platformValue(old, "missing") {
					return "invalid_fields"
				}
				dataSet(r, "recovered_sum", sum)
			case "inspect", "reinspect":
				missing := platformValue(r, "missing")
				if missing > r.Quantity-platformValue(old, "prefix") {
					return "invalid_fields"
				}
				if c.Action == "reinspect" {
					if missing+platformValue(old, "recovered_sum") > platformValue(old, "missing") {
						return "invalid_fields"
					}
					dataSet(r, "recovered_sum", 0)
				}
				dataSet(r, "unacked", missing)
			}
			return ""
		},
	}.apply(plans, "messaging-ack", "messaging-batch", "inference-streaming", "streaming-ingest")
	dataExtension{
		steps: []Step{platformStep("checked", "exception", "reconciled", "登记重复回执", platformNumber("overlap", "重复计入的批次", 1, 128)),
			platformStep("reconciled", "rework", "retry", "退回差异批次补交")},
		states: map[string]string{"reconciled": "已核减重复回执"},
		allow:  func(r Record, a string) bool { return a != "exception" || platformValue(&r, "confirmed") > 0 },
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action != "exception" {
				return ""
			}
			count := platformValue(old, "confirmed") - platformValue(r, "overlap")
			if count < 0 {
				return "invalid_fields"
			}
			dataSet(r, "confirmed", count)
			dataSet(r, "missing", r.Quantity-count)
			r.Fields["gap"] = "有"
			return ""
		},
	}.apply(plans, "warehouse-extract", "streaming-sink", "inference-requests")
}
