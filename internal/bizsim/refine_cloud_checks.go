package bizsim

// Temporary substitutes are shared across cases of this resource. A repair
// still needs the original inspection; substitutes never count as passes.
func cloudCoverage(p Recipe) Recipe {
	limit := p.Steps[0].Max
	p.States["substituted"] = "临时替补保障中"
	p.Reserved = append(p.Reserved, "substituted")
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(cloudAmount("checked", "assign", "substituted", "申请临时替补", limit), "result", "待纠正"),
			cloudAmount("substituted", "extend", "substituted", "增加替补", limit),
			platformStep("substituted", "handover", "correcting", "交还替补并送复核"),
		},
		labels: map[string]string{"substitutes": "占用替补", "uncovered": "未保障", "spare_limit": "共享替补上限"},
		allow:  func(r Record, s Step) bool { return s.Action != "extend" || platformValue(&r, "uncovered") > 0 },
		apply: func(ctx Context, old *Record, c Command, r *Record) string {
			n := platformValue(r, "substitutes")
			switch c.Action {
			case "assign", "extend":
				n += c.Quantity
				if n > platformValue(r, "failed") {
					return "invalid_quantity"
				}
				busy := n
				for _, other := range ctx.Records {
					if other.ID != old.ID && other.State == "substituted" {
						busy += platformValue(&other, "substitutes")
					}
				}
				if busy > limit {
					return "capacity_exceeded"
				}
			case "handover", "inspect", "reinspect":
				n = 0
			default:
				return ""
			}
			cloudSet(r, "spare_limit", limit)
			cloudSet(r, "substitutes", n)
			cloudSet(r, "uncovered", platformValue(r, "failed")-n)
			return ""
		},
	})
}

func cloudReconcile(p Recipe) Recipe {
	p.States["disputed"] = "差异待逐批勾销"
	p.Reserved = append(p.Reserved, "disputed")
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(platformStep("checked", "assign", "disputed", "区分缺失与重复", platformNumber("absent", "缺失数量", 0, limit)), "result", "待纠正"),
			cloudAmount("disputed", "stock", "disputed", "补录缺失", limit),
			cloudAmount("disputed", "clean", "disputed", "冲销重复", limit),
			platformStep("disputed", "handover", "correcting", "差异清零送复核"),
		},
		labels: map[string]string{"duplicates": "待冲销重复", "net_gap": "净缺口"},
		allow: func(r Record, s Step) bool {
			a, b := platformValue(&r, "absent"), platformValue(&r, "duplicates")
			switch s.Action {
			case "stock":
				return a > 0
			case "clean":
				return b > 0
			case "handover":
				return a+b == 0
			}
			return true
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			a, b := platformValue(r, "absent"), platformValue(r, "duplicates")
			switch c.Action {
			case "assign":
				b = platformValue(r, "failed") - a
			case "stock":
				a -= c.Quantity
			case "clean":
				b -= c.Quantity
			default:
				return ""
			}
			if a < 0 || b < 0 {
				return "invalid_fields"
			}
			cloudSet(r, "absent", a)
			cloudSet(r, "duplicates", b)
			cloudSet(r, "net_gap", a-b)
			return ""
		},
	})
}

func cloudRebuild(p Recipe) Recipe {
	p.States["repairing"] = "分批补齐中"
	p.Reserved = append(p.Reserved, "repairing")
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(cloudAmount("checked", "stock", "repairing", "补齐缺失项", limit), "result", "待纠正"),
			cloudAmount("repairing", "stock", "repairing", "继续补齐", limit),
			platformStep("repairing", "handover", "correcting", "核对补齐结果"),
		},
		labels: map[string]string{"repaired": "本轮补齐", "awaiting": "本轮待补"},
		allow: func(r Record, s Step) bool {
			if r.State != "repairing" {
				return true
			}
			return (s.Action == "stock") == (platformValue(&r, "awaiting") > 0)
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action != "stock" {
				return ""
			}
			n := c.Quantity
			if old.State == "repairing" {
				n += platformValue(old, "repaired")
			}
			left := platformValue(r, "failed") - n
			if left < 0 {
				return "invalid_quantity"
			}
			cloudSet(r, "repaired", n)
			cloudSet(r, "awaiting", left)
			return ""
		},
	})
}

// A second reading may narrow an excess without meeting the selected tier.
// Keep the base verdict; the comparison does not certify a failed sample.
func cloudLatency(p Recipe) Recipe {
	p.States["split"] = "分组复测中"
	p.Reserved = append(p.Reserved, "split")
	limit := p.Steps[0].Max
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(platformStep("measured", "assign", "split", "分离慢组复测", platformNumber("slow", "慢组数量", 1, limit)), "verdict", "超限"),
			cloudAmount("split", "resolve", "split", "完成慢组复核", limit),
			platformStep("split", "handover", "repeat", "合并批次重新测量"),
		},
		labels: map[string]string{"unmeasured": "剩余慢组", "baseline_p95": "复测前 P95", "gain": "P95 降幅（毫秒）"},
		allow: func(r Record, s Step) bool {
			if r.State != "split" {
				return true
			}
			return (s.Action == "resolve") == (platformValue(&r, "unmeasured") > 0)
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			switch c.Action {
			case "assign":
				n := platformValue(r, "slow")
				if n > r.Quantity {
					return "invalid_fields"
				}
				cloudSet(r, "unmeasured", n)
			case "resolve":
				n := platformValue(r, "unmeasured") - c.Quantity
				if n < 0 {
					return "invalid_quantity"
				}
				cloudSet(r, "unmeasured", n)
			case "reinspect":
				before := platformValue(old, "p95")
				cloudSet(r, "baseline_p95", before)
				cloudSet(r, "gain", before-platformValue(r, "p95"))
			}
			return ""
		},
	})
}

func cloudDistribution(p Recipe) Recipe {
	p.States["classified"] = "样本分组待核"
	limit := p.Steps[0].Max * 60
	labels := map[string]string{"mesh-routes": "主路径", "objectstore-distribution": "小对象", "docker-container-stats": "低用量"}
	label := labels[p.Resource]
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("summarized", "assign", "classified", "分组核对样本", platformNumber("segment", label+"样本数", 1, limit), platformNumber("bad_segment", "组内异常", 0, limit)),
			platformStep("classified", "handover", "summarized", "确认分组"),
			platformStep("classified", "rework", "summarized", "退回重分"),
		},
		labels: map[string]string{"other_segment": "其余样本", "other_bad": "其余异常", "distribution": "分组状态"},
		allow: func(r Record, s Step) bool {
			if s.Action == "assign" && r.State == "summarized" {
				return r.Fields["distribution"] != "已核"
			}
			return r.Fields["distribution"] != "待重分"
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			if old.State == "classified" {
				r.Fields["distribution"] = "已核"
				if c.Action == "rework" {
					r.Fields["distribution"] = "待重分"
				}
			}
			if old.State != "summarized" || c.Action != "assign" {
				return ""
			}
			n, bad := platformValue(r, "segment"), platformValue(r, "bad_segment")
			other := platformValue(r, "samples") - n
			rest := platformValue(r, "outliers") - bad
			if bad > n || rest < 0 || rest > other {
				return "invalid_fields"
			}
			cloudSet(r, "other_segment", other)
			cloudSet(r, "other_bad", rest)
			r.Fields["distribution"] = "待核"
			return ""
		},
	})
}

func cloudTrace(p Recipe) Recipe {
	p.States["resampling"] = "待补采"
	p.Reserved = append(p.Reserved, "resampling")
	limit := p.Steps[0].Max * 60
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformStep("review", "rework", "resampling", "剔除无效样本", platformNumber("lost", "需补采的异常样本数", 1, limit)),
			platformStep("resampling", "stock", "resampling", "分批补齐样本", platformNumber("replacement_samples", "本次补采样本数", 1, limit)),
			platformStep("resampling", "handover", "summarized", "合并补采结果", platformNumber("still_bad", "补采中仍异常的样本数", 0, limit)),
		},
		labels: map[string]string{"missing_samples": "待补样本", "replaced": "累计补采"},
		allow: func(r Record, s Step) bool {
			if r.State != "resampling" {
				return true
			}
			return (s.Action == "stock") == (platformValue(&r, "missing_samples") > 0)
		},
		apply: func(_ Context, _ *Record, c Command, r *Record) string {
			lost, outliers := platformValue(r, "lost"), platformValue(r, "outliers")
			switch c.Action {
			case "rework":
				if lost > outliers {
					return "invalid_fields"
				}
				cloudSet(r, "missing_samples", lost)
			case "stock":
				added := platformValue(r, "replacement_samples")
				n := platformValue(r, "missing_samples") - added
				if n < 0 {
					return "invalid_quantity"
				}
				cloudSet(r, "missing_samples", n)
				cloudSet(r, "replaced", platformValue(r, "replaced")+added)
			case "handover":
				bad := platformValue(r, "still_bad")
				if bad > lost {
					return "invalid_fields"
				}
				outliers += bad - lost
				cloudSet(r, "outliers", outliers)
				cloudSet(r, "normal", platformValue(r, "samples")-outliers)
				if outliers == 0 {
					r.Fields["review_needed"] = "否"
				}
			}
			return ""
		},
	})
}

func cloudRequests(p Recipe) Recipe {
	p.States["dedup"] = "重试归并待确认"
	limit := p.Steps[0].Max * 60
	return cloudExtend(p, cloudRule{
		steps: []Step{
			platformWhen(platformStep("summarized", "rework", "dedup", "核对重复请求", platformNumber("retries", "异常中重复计数", 1, limit)), "review_needed", "是"),
			platformStep("dedup", "resolve", "summarized", "按去重后结果复核"),
		},
		labels: map[string]string{"unique_samples": "独立样本", "unique_bad": "独立异常"},
		allow: func(r Record, s Step) bool {
			return s.Action != "rework" || r.Fields["unique_samples"] == "" && platformValue(&r, "samples") > 1
		},
		apply: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "rework" {
				n := platformValue(r, "retries")
				if n > platformValue(r, "outliers") || n >= platformValue(r, "samples") {
					return "invalid_fields"
				}
				cloudSet(r, "unique_samples", platformValue(r, "samples")-n)
				cloudSet(r, "unique_bad", platformValue(r, "outliers")-n)
			}
			if old.State == "dedup" {
				r.Fields["outliers"] = r.Fields["unique_bad"]
				if r.Fields["outliers"] == "0" {
					r.Fields["review_needed"] = "否"
				}
			}
			return ""
		},
	})
}
