package bizsim

import "strconv"

func refineSystemChecks(bind systemBinder) {
	bind(defectSeverity, "ci-quality", "devtools-lint", "edge-rules", "localstack-certification", "packages-resolution")
	bind(inventoryReconciliation, "desktop-inventory", "edge-sites", "iot-registry", "telecom-sim-inventory")
	bind(independentReview, "developer-code-coverage", "devtools-format", "iot-schema", "filesystem-checks")
	bind(recoverySample, "netstack-drops", "telecom-call-quality", "telecom-cell-availability")
	bind(tailAnalysis, "blockio-latency", "netstack-rtt", "scheduler-latency", "filesystem-sync")
	bind(buildDelay, "ci-compile", "ci-duration")
	bind(coolingReview, "kernel-thermal")
	bind(pressureStudy, "isolation-pressure", "kernel-load", "memory-pressure", "scheduler-balance", "scheduler-pressure")
	bind(dutyCycle, "blockio-busy", "kernel-uptime", "scheduler-idle")
	bind(energyStudy, "performance-energy", "kernel-power")
	bind(counterStudy, "memory-faults", "netstack-packets", "performance-cycles", "performance-frequency", "performance-instructions", "performance-syscalls")
}

// A waiver can never cover a blocking defect or more than five percent
// of a batch. A rejected waiver resumes the original correction path.
func defectSeverity(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"classified": "已区分阻断项", "waiver": "已附条件放行"},
		labels:  map[string]string{"advisory": "提示项", "waived": "豁免项"},
		reserve: []string{"classified"},
		steps: []Step{
			platformWhen(platformStep("checked", "escalate", "classified", "分级审查", platformNumber("blocking", "阻断项数", 0, limit)), "result", "待纠正"),
			platformStep("classified", "sign", "waiver", "豁免非阻断项（最多5%）"),
			platformStep("classified", "rework", "correcting", "退回缺陷清单"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "classified" || s.Action != "sign" || platformValue(&r, "blocking") == 0 && 20*platformValue(&r, "failed") <= r.Quantity
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch c.Action {
			case "escalate":
				count := platformValue(n, "failed") - platformValue(n, "blocking")
				if count < 0 {
					return "invalid_fields"
				}
				n.Fields["advisory"] = strconv.Itoa(count)
			case "sign":
				if old.State == "classified" {
					n.Fields["waived"] = old.Fields["advisory"]
				}
			}
			return ""
		},
	}
}

func inventoryReconciliation(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"tracing": "追查账实差额", "reconciled": "已核销差额"},
		labels:  map[string]string{"found": "累计找回", "missing_assets": "未找到", "written_off": "核销数量"},
		reserve: []string{"tracing"},
		steps: []Step{
			platformWhen(platformStep("checked", "assign", "tracing", "追查未匹配资产", platformChoice("register", "核对来源", "调拨簿", "退库簿")), "result", "待纠正"),
			systemUnits("tracing", "stock", "tracing", "分次确认找回", limit),
			platformStep("tracing", "resolve", "accepted", "确认账实相符"),
			platformStep("tracing", "exception", "reconciled", "登记损失并结案", platformNumber("loss", "核销数（等于未找到）", 1, limit)),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "tracing" || (s.Action == "resolve") == (platformValue(&r, "missing_assets") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			switch {
			case c.Action == "assign":
				n.Fields["missing_assets"] = old.Fields["failed"]
			case c.Action == "stock":
				left := platformValue(old, "missing_assets") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["found"] = strconv.Itoa(platformValue(old, "failed") - left)
				n.Fields["missing_assets"] = strconv.Itoa(left)
			case c.Action == "resolve":
				n.Fields["passed"] = strconv.Itoa(n.Quantity)
				n.Fields["failed"] = "0"
				n.Fields["result"] = "已找回"
			case old.State == "tracing" && c.Action == "exception":
				if platformValue(n, "loss") != platformValue(old, "missing_assets") {
					return "invalid_fields"
				}
				n.Fields["written_off"] = n.Fields["loss"]
				n.Fields["passed"] = strconv.Itoa(n.Quantity - platformValue(n, "loss"))
				n.Fields["failed"] = n.Fields["loss"]
				n.Fields["result"] = "差额已核销"
			}
			return ""
		},
	}
}

// A second independent count is reconciled conservatively. The disputed
// count cannot be overwritten by a client-supplied outcome.
func independentReview(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"compared": "双人复核完成"},
		labels:  map[string]string{"variance": "两次计数差", "confirmed_failures": "从严认定数"},
		reserve: []string{"compared"},
		steps: []Step{
			platformStep("checked", "followup", "compared", "独立复点", platformNumber("second_count", "复点未通过数", 0, limit)),
			platformStep("compared", "sign", "accepted", "双重确认通过"),
			platformStep("compared", "resolve", "correcting", "按较大差额退回纠正"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "compared" || (s.Action == "sign") == (platformValue(&r, "confirmed_failures") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "followup" {
				second, first := platformValue(n, "second_count"), platformValue(old, "failed")
				if second > n.Quantity {
					return "invalid_fields"
				}
				n.Fields["variance"] = strconv.Itoa(max(first, second) - min(first, second))
				n.Fields["confirmed_failures"] = strconv.Itoa(max(first, second))
			}
			if c.Action == "resolve" {
				n.Fields["failed"] = n.Fields["confirmed_failures"]
				n.Fields["passed"] = strconv.Itoa(n.Quantity - platformValue(n, "failed"))
				n.Fields["result"] = "待纠正"
			}
			return ""
		},
	}
}

func recoverySample(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"outage": "恢复核验中"},
		labels:  map[string]string{"restored": "累计恢复", "unresolved": "仍异常"},
		reserve: []string{"outage"},
		steps: []Step{
			platformWhen(platformStep("checked", "escalate", "outage", "建立异常恢复清单"), "result", "待纠正"),
			systemUnits("outage", "resolve", "outage", "逐批确认恢复", limit),
			platformStep("outage", "followup", "correcting", "转交全量复检"),
			platformStep("outage", "exception", "isolated", "隔离未恢复部分"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "outage" || (s.Action == "followup") == (platformValue(&r, "unresolved") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "escalate" {
				n.Fields["unresolved"] = old.Fields["failed"]
				n.Fields["restored"] = "0"
			}
			if c.Action == "resolve" {
				left := platformValue(old, "unresolved") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["unresolved"] = strconv.Itoa(left)
				n.Fields["restored"] = strconv.Itoa(platformValue(old, "restored") + c.Quantity)
			}
			if old.State == "outage" && c.Action == "exception" {
				n.Fields["failed"] = old.Fields["unresolved"]
				n.Fields["passed"] = strconv.Itoa(n.Quantity - platformValue(n, "failed"))
				n.Fields["result"] = "残余已隔离"
			}
			return ""
		},
	}
}

func tailAnalysis(_ int) systemRule {
	return systemRule{
		states:  map[string]string{"tail": "长尾定位", "localized": "已定位"},
		labels:  map[string]string{"spread": "95分位与中位差", "unexplained": "待解释时延"},
		reserve: []string{"tail", "localized"},
		steps: []Step{
			platformWhen(platformStep("measured", "escalate", "tail", "分析长尾时延"), "verdict", "超限"),
			platformStep("tail", "assign", "localized", "分解额外耗时（原单位）", platformNumber("queue_cost", "排队贡献", 0, 10000), platformNumber("service_cost", "服务贡献", 0, 10000)),
			platformStep("localized", "rework", "repeat", "按定位结果复测"),
			platformStep("localized", "reopen", "tail", "补核未解释部分"),
			platformStep("localized", "exception", "breach", "登记未定位超限"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "localized" || (s.Action == "rework") == (platformValue(&r, "unexplained") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "escalate" {
				n.Fields["spread"] = strconv.Itoa(platformValue(old, "p95") - platformValue(old, "median"))
			}
			if c.Action == "assign" {
				gap := platformValue(old, "spread") - platformValue(n, "queue_cost") - platformValue(n, "service_cost")
				if gap < 0 {
					return "invalid_fields"
				}
				n.Fields["unexplained"] = strconv.Itoa(gap)
			}
			return ""
		},
	}
}

func buildDelay(_ int) systemRule {
	return systemRule{
		states:  map[string]string{"timed": "已拆分等待时间", "rescheduled": "已预约空闲构建窗"},
		labels:  map[string]string{"run_seconds": "净构建时长（秒）"},
		reserve: []string{"timed", "rescheduled"},
		steps: []Step{
			platformWhen(platformStep("measured", "inspect", "timed", "分解构建耗时", platformNumber("wait_seconds", "排队耗时（秒）", 0, 6000)), "verdict", "超限"),
			platformStep("timed", "assign", "rescheduled", "改约构建窗", platformChoice("build_window", "构建窗", "晨间", "午间", "夜间")),
			platformStep("timed", "rework", "repeat", "复测净构建耗时"),
			platformStep("rescheduled", "depart", "repeat", "按新窗口复测"),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "timed" || s.Action != "assign" || platformValue(&r, "wait_seconds") > 0
		},
		check: func(ctx Context, old *Record, c Command, n *Record) string {
			if old.State == "measured" && c.Action == "inspect" {
				run := platformValue(old, "p95") - platformValue(n, "wait_seconds")
				if run <= 0 {
					return "invalid_fields"
				}
				n.Fields["run_seconds"] = strconv.Itoa(run)
			}
			if c.Action == "assign" {
				for _, o := range ctx.Records {
					if o.State == "rescheduled" && o.Fields["build_window"] == n.Fields["build_window"] {
						return "capacity_exceeded"
					}
				}
			}
			return ""
		},
	}
}

func coolingReview(_ int) systemRule {
	return systemRule{
		states:  map[string]string{"cooling": "降温观测", "stabilized": "已达回测条件"},
		labels:  map[string]string{"drop_c": "降温幅度（℃）"},
		reserve: []string{"cooling", "stabilized"},
		steps: []Step{
			platformWhen(platformStep("measured", "assign", "cooling", "进入降温观测"), "verdict", "超限"),
			platformStep("cooling", "inspect", "stabilized", "确认降温", platformNumber("cooled", "降温后温度（℃）", 10, 120)),
			platformStep("cooling", "exception", "breach", "登记持续过热"),
			platformStep("stabilized", "followup", "repeat", "转入复测"),
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if old.State == "cooling" && c.Action == "inspect" {
				value := platformValue(n, "cooled")
				drop := platformValue(old, "peak") - value
				if drop <= 0 || value < platformValue(old, "ambient") {
					return "invalid_fields"
				}
				n.Fields["drop_c"] = strconv.Itoa(drop)
			}
			return ""
		},
	}
}

func pressureStudy(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"balancing": "分摊压力样本", "balanced": "缓解结果待复查"},
		labels:  map[string]string{"affected_pct": "异常占比（%）", "outstanding": "待缓解样本"},
		reserve: []string{"balancing", "balanced"},
		steps: []Step{
			platformStep("review", "assign", "balancing", "安排压力分摊", platformChoice("relief", "分摊方式", "错峰", "轮换")),
			systemUnits("balancing", "resolve", "balancing", "确认缓解样本", limit*60),
			platformStep("balancing", "followup", "balanced", "复核缓解结果"),
			platformStep("balanced", "sign", "archived", "确认压力已缓解"),
		},
		allow: func(r Record, s Step) bool {
			if r.State == "review" && s.Action == "resolve" {
				return platformValue(&r, "outliers")*2 <= platformValue(&r, "samples")
			}
			return r.State != "balancing" || (s.Action == "resolve") == (platformValue(&r, "outstanding") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "inspect" {
				n.Fields["affected_pct"] = strconv.Itoa(100 * platformValue(n, "outliers") / max(1, platformValue(n, "samples")))
			}
			if old.State == "review" && c.Action == "assign" {
				n.Fields["outstanding"] = old.Fields["outliers"]
			}
			if old.State == "balancing" && c.Action == "resolve" {
				left := platformValue(old, "outstanding") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["outstanding"] = strconv.Itoa(left)
			}
			return ""
		},
	}
}

// Divide the sampled device-time, not just the number of devices. Every
// second must be classified before a utilization statement can be accepted.
func dutyCycle(_ int) systemRule {
	return systemRule{
		states: map[string]string{"partitioned": "已分解观测时间"},
		labels: map[string]string{"unknown_seconds": "未分类资源秒", "busy_pct": "运行占比（%）"},
		steps: []Step{
			platformStep("summarized", "followup", "partitioned", "分解累计观测时长", platformNumber("busy_seconds", "运行资源秒", 0, 1000000), platformNumber("idle_seconds", "空闲资源秒", 0, 1000000)),
			platformStep("partitioned", "sign", "archived", "确认占比"),
			platformStep("partitioned", "rework", "summarized", "补录观测区间"),
			platformStep("partitioned", "escalate", "review", "复查异常窗口"),
		},
		allow: func(r Record, s Step) bool {
			if r.State == "summarized" && r.Fields["unknown_seconds"] != "" {
				return s.Action == "followup"
			}
			if r.State != "partitioned" {
				return true
			}
			switch s.Action {
			case "escalate":
				return platformValue(&r, "outliers") > 0
			case "sign":
				return platformValue(&r, "unknown_seconds") == 0 && platformValue(&r, "outliers") == 0
			}
			return true
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action != "followup" {
				return ""
			}
			total := old.Quantity * platformValue(old, "seconds")
			busy := platformValue(n, "busy_seconds")
			gap := total - busy - platformValue(n, "idle_seconds")
			if gap < 0 || total <= 0 {
				return "invalid_fields"
			}
			n.Fields["unknown_seconds"] = strconv.Itoa(gap)
			n.Fields["busy_pct"] = strconv.Itoa(100 * busy / total)
			return ""
		},
	}
}

func energyStudy(_ int) systemRule {
	return systemRule{
		states: map[string]string{"energy": "能耗已折算", "overrun": "能耗异常已登记"},
		labels: map[string]string{"watt_seconds": "累计能耗（瓦秒）", "excess_ws": "超额（瓦秒）"},
		steps: []Step{
			platformStep("summarized", "inspect", "energy", "核算观测窗总能耗", platformNumber("watts", "单体平均功率（瓦）", 1, 1000), platformNumber("budget_wh", "总预算（瓦时）", 1, 1000000)),
			platformStep("energy", "sign", "archived", "核销预算"),
			platformStep("energy", "escalate", "overrun", "登记异常原因", platformChoice("cause", "原因", "负载变化", "观测偏差")),
			platformStep("energy", "rework", "summarized", "退回核量"),
			platformStep("overrun", "followup", "review", "转交样本复查"),
		},
		allow: func(r Record, s Step) bool {
			if r.State == "summarized" && r.Fields["watt_seconds"] != "" {
				return s.Action == "inspect"
			}
			if r.State != "energy" || s.Action == "rework" {
				return true
			}
			return (s.Action == "escalate") == (platformValue(&r, "excess_ws") > 0 || platformValue(&r, "outliers") > 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if old.State == "summarized" && c.Action == "inspect" {
				ws := old.Quantity * platformValue(old, "seconds") * platformValue(n, "watts")
				n.Fields["watt_seconds"] = strconv.Itoa(ws)
				n.Fields["excess_ws"] = strconv.FormatInt(max(0, int64(ws)-int64(platformValue(n, "budget_wh"))*3600), 10)
			}
			return ""
		},
	}
}

func counterStudy(limit int) systemRule {
	return systemRule{
		states:  map[string]string{"resampling": "剔除失效样本待补采"},
		labels:  map[string]string{"missing_samples": "缺少样本", "replaced": "有效补采数"},
		reserve: []string{"resampling"},
		steps: []Step{
			platformStep("review", "rework", "resampling", "剔除异常值并补采"),
			systemUnits("resampling", "stock", "resampling", "补入有效样本", limit*60),
			platformStep("resampling", "sign", "archived", "确认补齐"),
			platformStep("resampling", "exception", "archived", "记录无法补齐", platformChoice("gap_reason", "缺口原因", "窗口结束", "计数中断")),
		},
		allow: func(r Record, s Step) bool {
			return r.State != "resampling" || (s.Action == "sign") == (platformValue(&r, "missing_samples") == 0)
		},
		check: func(_ Context, old *Record, c Command, n *Record) string {
			if c.Action == "rework" {
				n.Fields["missing_samples"] = old.Fields["outliers"]
			}
			if c.Action == "stock" {
				left := platformValue(old, "missing_samples") - c.Quantity
				if left < 0 {
					return "invalid_quantity"
				}
				n.Fields["missing_samples"] = strconv.Itoa(left)
				n.Fields["replaced"] = strconv.Itoa(platformValue(old, "outliers") - left)
			}
			return ""
		},
	}
}
