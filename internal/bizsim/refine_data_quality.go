package bizsim

func refineDataQuality(plans map[string]Recipe) {
	// Disputed annotations and relevance judgments can be adjudicated in
	// subsets. Confirmed defects still need the normal correction cycle.
	dataExtension{
		reserved: []string{"disputed"},
		steps: []Step{
			platformWhen(platformStep("checked", "escalate", "disputed", "提交争议复裁"), "result", "待纠正"),
			platformStep("disputed", "inspect", "disputed", "分批裁定", platformNumber("accepted_count", "改判通过", 0, 400), platformNumber("rejected_count", "维持不合格", 0, 400)),
			platformWhen(platformStep("disputed", "resolve", "checked", "汇总裁定结果"), "undecided", "0"),
		},
		states: map[string]string{"disputed": "复裁中"},
		labels: map[string]string{"undecided": "未裁定数量", "upheld": "维持不合格合计"},
		allow: func(r Record, a string) bool {
			if a == "escalate" {
				return r.Fields["undecided"] == ""
			}
			return r.State != "disputed" || a != "inspect" || platformValue(&r, "undecided") > 0
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "escalate":
				r.Fields["undecided"] = old.Fields["failed"]
			case "inspect":
				if old.State != "disputed" {
					return ""
				}
				yes, no := platformValue(r, "accepted_count"), platformValue(r, "rejected_count")
				left := platformValue(old, "undecided") - yes - no
				if left < 0 || yes+no == 0 {
					return "invalid_fields"
				}
				dataSet(r, "undecided", left)
				dataSet(r, "upheld", platformValue(old, "upheld")+no)
			case "resolve":
				failed := platformValue(old, "upheld")
				dataSet(r, "failed", failed)
				dataSet(r, "passed", r.Quantity-failed)
				if failed == 0 {
					r.Fields["result"] = "通过"
				}
			}
			return ""
		},
	}.apply(plans, "aiasset-annotation-batches", "rag-candidates", "rag-rerank")
	// Document repair and reconciliation require accounting for the exact
	// correction set once the operator chooses itemized reconciliation.
	for _, spec := range []struct {
		ids   []string
		label string
	}{
		{[]string{"rag-citations", "aiasset-dataset-cards", "warehouse-dimensions"}, "补齐映射或引用"},
		{[]string{"rag-freshness"}, "更换过期版本"},
		{[]string{"warehouse-reconcile"}, "核平差异批次"},
		{[]string{"inference-stop-reasons"}, "核对终止原因"},
	} {
		steps := []Step{platformStep("correcting", "stock", "correcting", spec.label, platformNumber("fixed", "本次已纠正数量", 1, 256))}
		if spec.ids[0] == "warehouse-reconcile" {
			steps = append(steps, platformWhen(platformStep("checked", "inspect", "checked", "拆分长短款", platformNumber("surplus", "多计批次", 0, 100)), "result", "待纠正"))
		}
		dataExtension{steps: steps,
			labels: map[string]string{"repair_count": "待复核纠正量", "short": "少计批次"},
			allow: func(r Record, a string) bool {
				return a != "stock" || platformValue(&r, "repair_count") < platformValue(&r, "failed")
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				failed := platformValue(old, "failed")
				switch c.Action {
				case "stock":
					n := platformValue(old, "repair_count") + platformValue(r, "fixed")
					if n > failed {
						return "invalid_fields"
					}
					dataSet(r, "repair_count", n)
				case "reinspect":
					n := platformValue(old, "repair_count")
					if n > 0 && failed-platformValue(r, "failed") > n {
						return "invalid_fields"
					}
					if n > 0 {
						dataSet(r, "repair_count", 0)
					}
				case "inspect":
					if old.State == "checked" {
						surplus := platformValue(r, "surplus")
						if surplus > failed {
							return "invalid_fields"
						}
						dataSet(r, "short", failed-surplus)
					}
				}
				return ""
			},
		}.apply(plans, spec.ids...)
	}
	dataExtension{
		steps: []Step{
			platformWhen(platformStep("checked", "clean", "pruned", "仅淘汰冷条目"), "result", "待纠正"),
			platformStep("pruned", "sign", "isolated", "保留活跃条目并结账"),
		},
		states: map[string]string{"pruned": "待确认淘汰数量"},
		labels: map[string]string{"evicted": "已淘汰条数", "protected_keys": "保留条数"},
		allow:  func(r Record, a string) bool { return a != "clean" || platformValue(&r, "passed") > 0 },
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if c.Action == "clean" {
				r.Fields["evicted"] = r.Fields["passed"]
				r.Fields["protected_keys"] = r.Fields["failed"]
			}
			return ""
		},
	}.apply(plans, "cache-eviction")

	// Only derived checks with actual alternate copies may retry a second
	// copy. The number of available rounds comes from the sealed source.
	dataExtension{
		steps: []Step{
			platformWhen(platformStep("checked", "followup", "checked", "复核下一副本", platformNumber("readable", "本轮可读份数", 0, 32)), "result", "待纠正"),
		},
		labels: map[string]string{"attempts": "已检副本轮数"},
		allow: func(r Record, a string) bool {
			return a != "followup" || platformValue(&r, "copies") > max(1, platformValue(&r, "attempts"))
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action != "followup" {
				return ""
			}
			failed := platformValue(old, "failed") - platformValue(r, "readable")
			if failed < 0 {
				return "invalid_fields"
			}
			dataSet(r, "attempts", max(1, platformValue(old, "attempts"))+1)
			dataSet(r, "failed", failed)
			dataSet(r, "passed", r.Quantity-failed)
			if failed == 0 {
				r.Fields["result"] = "通过"
			}
			return ""
		},
	}.apply(plans, "backup-checks")

	dataCleanup(plans)
	dataMeasurements(plans)
}

func dataCleanup(plans map[string]Recipe) {
	for _, spec := range []struct {
		ids            []string
		source, action string
	}{
		{[]string{"rag-dedup", "warehouse-dedup"}, "duplicates", "复核误判重复项"},
		{[]string{"warehouse-cleanse", "rag-corpus", "aiasset-feature-store", "streaming-joins"}, "invalid", "修复无效项"},
	} {
		dataExtension{
			steps: []Step{
				platformStep("sorted", "resolve", "sorted", spec.action, platformNumber("restored", "本次恢复量", 1, 256)),
				platformStep("sorted", "inspect", "sorted", "复查保留项", platformNumber("rejected", "追加排除数", 1, 256)),
			},
			allow: func(r Record, a string) bool {
				if r.State != "sorted" {
					return true
				}
				if a == "resolve" {
					return platformValue(&r, spec.source) > 0
				}
				if a == "inspect" {
					return platformValue(&r, "kept") > 0
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				if old.State != "sorted" || (c.Action != "resolve" && c.Action != "inspect") {
					return ""
				}
				delta := platformValue(r, "restored")
				key := spec.source
				if c.Action == "inspect" {
					delta = -platformValue(r, "rejected")
					key = "invalid"
				}
				left, kept := platformValue(old, key)-delta, platformValue(old, "kept")+delta
				if min(left, kept) < 0 {
					return "invalid_fields"
				}
				dataSet(r, key, left)
				dataSet(r, "kept", kept)
				r.Fields["decision"] = "入库"
				if kept == 0 {
					r.Fields["decision"] = "排除"
				}
				return ""
			},
		}.apply(plans, spec.ids...)
	}
	dataExtension{
		steps: []Step{
			platformWhen(platformStep("evaluated", "rework", "pilot", "替换异常先行分片", platformNumber("swapped", "本次替换数", 1, 24)), "decision", "恢复"),
		},
		labels: map[string]string{"unreplaced": "未替换异常分片"},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "rework" {
				bad := platformValue(old, "failures") - platformValue(r, "swapped")
				if bad < 0 {
					return "invalid_fields"
				}
				dataSet(r, "unreplaced", bad)
			}
			if c.Action == "inspect" && platformValue(old, "unreplaced") > platformValue(r, "failures") {
				return "invalid_fields"
			}
			return ""
		},
	}.apply(plans, "aiasset-embedding-index", "rag-index")
}

func dataMeasurements(plans map[string]Recipe) {
	// The selected component is a subdivision of the observed tail or
	// temperature rise. Unattributed excess must be measured again.
	for _, spec := range []struct {
		ids                  []string
		low, high, component string
	}{
		{[]string{"compute-rack-thermal", "datacenter-airflow"}, "ambient", "peak", "回风温升（℃）"},
		{[]string{"inference-first-response", "aiasset-inference-latency", "inference-queue"}, "median", "p95", "排队增加量（毫秒）"},
		{[]string{"accelerator-latency", "compute-collective-benchmark"}, "median", "p95", "同步等待增加量（微秒）"},
		{[]string{"database-replicas", "database-slow", "messaging-latency"}, "median", "p95", "等待增加量（毫秒）"},
		{[]string{"streaming-watermark"}, "median", "p95", "乱序等待增加量（秒）"},
		{[]string{"warehouse-freshness"}, "median", "p95", "上游延后量（分钟）"},
	} {
		thermal := spec.high == "peak"
		steps := []Step{
			platformWhen(platformStep("measured", "inspect", "measured", "核实差值来源", platformNumber("component", spec.component, 0, 5000)), "verdict", "超限"),
		}
		if thermal {
			steps = append(steps, platformWhen(platformStep("measured", "resolve", "repeat", "登记改善目标并复测", platformNumber("cool", "计划降低温度（℃）", 1, 110)), "verdict", "超限"))
		} else {
			steps = append(steps, platformWhen(platformStep("measured", "escalate", "breach", "记录尾部偏差来源并结案"), "verdict", "超限"))
		}
		dataExtension{
			steps:  steps,
			labels: map[string]string{"spread": "观测差值", "residual": "尚未归因差值", "target_peak": "目标峰值", "reduction": "峰值变化（下降为正）"},
			allow: func(r Record, a string) bool {
				if r.State != "measured" {
					return true
				}
				switch a {
				case "resolve", "inspect":
					return platformValue(&r, "spread") > 0
				case "escalate":
					return r.Fields["residual"] == "0" && platformValue(&r, "spread") > 0
				case "exception":
					return r.Fields["component"] == ""
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				if c.Action == "resolve" {
					drop := platformValue(r, "cool")
					if drop > platformValue(old, "spread") {
						return "invalid_fields"
					}
					dataSet(r, "target_peak", platformValue(old, "peak")-drop)
				}
				if r.State != "measured" {
					return ""
				}
				if old.State == "measured" {
					remaining := platformValue(old, "spread") - platformValue(r, "component")
					if remaining < 0 {
						return "invalid_fields"
					}
					dataSet(r, "residual", remaining)
					return ""
				}
				if thermal && c.Action == "reinspect" {
					dataSet(r, "reduction", platformValue(old, "peak")-platformValue(r, "peak"))
				}
				dataSet(r, "spread", platformValue(r, spec.high)-platformValue(r, spec.low))
				if old.Fields["component"] != "" {
					r.Fields["component"] = ""
					r.Fields["residual"] = ""
				}
				return ""
			},
		}.apply(plans, spec.ids...)
	}
}
