package bizsim

func refineDataSamples(plans map[string]Recipe) {
	// Cache misses consume work. Separate them from bad observations: only
	// the latter require replacement samples before the rate can be used.
	for _, id := range []string{"cache-hit-rate", "inference-cache"} {
		fields := []Field{platformNumber("miss", "未命中样本", 0, 4800), platformNumber("lost", "无效样本", 0, 4800)}
		if id == "inference-cache" {
			fields = append(fields, platformNumber("tokens", "每次命中复用单元", 1, 4096))
		}
		dataExtension{
			steps: []Step{
				platformStep("observing", "checkin", "counted", "按命中情况分类", fields...),
				platformStep("counted", "reinspect", "counted", "回补无效样本", platformNumber("resampled", "补采数", 1, 4800), platformNumber("extra_miss", "其中未命中数", 0, 4800)),
				platformStep("counted", "sign", "archived", "归档完整命中率"),
			},
			states: map[string]string{"counted": "核对有效样本"},
			labels: map[string]string{"hits": "命中样本", "hit_bp": "有效样本命中率（万分比）", "saved": "复用单元总数"},
			allow: func(r Record, a string) bool {
				if r.State != "counted" {
					return true
				}
				if a == "sign" {
					return platformValue(&r, "lost") == 0
				}
				return platformValue(&r, "lost") > 0
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				if r.State != "counted" {
					return ""
				}
				lost, miss := platformValue(r, "lost"), platformValue(r, "miss")
				if c.Action == "reinspect" {
					n, extra := platformValue(r, "resampled"), platformValue(r, "extra_miss")
					if n > platformValue(old, "lost") || extra > n {
						return "invalid_fields"
					}
					lost -= n
					miss += extra
					dataSet(r, "lost", lost)
					dataSet(r, "miss", miss)
				}
				valid := platformValue(r, "samples") - lost
				if miss > valid {
					return "invalid_fields"
				}
				hits := valid - miss
				dataSet(r, "hits", hits)
				if valid > 0 {
					dataSet(r, "hit_bp", hits*10000/valid)
				}
				if id == "inference-cache" {
					dataSet(r, "saved", hits*platformValue(r, "tokens"))
				}
				return ""
			},
		}.apply(plans, id)
	}

	// Compare two binary distributions on equal-size windows. Drift is the
	// absolute difference in population shares, not a count of invalid rows.
	dataExtension{
		steps: []Step{
			platformStep("observing", "checkin", "compared", "对齐样本分布", platformNumber("reference", "基准窗口正类数", 0, 2400), platformNumber("current", "本窗正类数", 0, 2400), platformNumber("tolerance", "容许差值（百分点）", 0, 100)),
			platformStep("compared", "reinspect", "compared", "重采同规模窗口", platformNumber("current", "新窗口正类数", 0, 2400)),
			platformWhen(platformStep("compared", "sign", "archived", "确认分布稳定"), "shifted", "否"),
			platformWhen(platformStep("compared", "escalate", "review", "送审显著漂移"), "shifted", "是"),
		},
		states: map[string]string{"compared": "分布已比较"},
		labels: map[string]string{"distance": "分布差（万分比）", "shifted": "超过容差"},
		check: func(_ Context, _ *Record, _ Command, r *Record) string {
			if r.State != "compared" {
				return ""
			}
			ref, n, total := platformValue(r, "reference"), platformValue(r, "current"), platformValue(r, "samples")
			if max(ref, n) > total || total == 0 {
				return "invalid_fields"
			}
			delta := max(ref, n) - min(ref, n)
			dataSet(r, "distance", delta*10000/total)
			r.Fields["shifted"] = "否"
			if delta*100 > platformValue(r, "tolerance")*total {
				r.Fields["shifted"] = "是"
			}
			return ""
		},
	}.apply(plans, "mlops-drift")

	dataExtension{
		steps: []Step{
			platformStep("observing", "checkin", "mix", "划分查询意图", platformNumber("lookup", "精确查询", 0, 7680), platformNumber("semantic", "语义查询", 0, 7680)),
			platformStep("mix", "rework", "mix", "补标剩余查询", platformNumber("classified", "补标条数", 1, 7680), platformChoice("intent", "意图", "精确", "语义")),
			platformWhen(platformStep("mix", "sign", "archived", "归档已分类查询"), "untyped", "0"),
			platformStep("mix", "exception", "review", "送审未分类查询"),
		},
		states: map[string]string{"mix": "查询意图待确认"},
		labels: map[string]string{"untyped": "未分类查询"},
		allow: func(r Record, a string) bool {
			return (a != "rework" && a != "exception") || platformValue(&r, "untyped") > 0
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if r.State != "mix" {
				return ""
			}
			if c.Action == "rework" {
				key := "lookup"
				if r.Fields["intent"] == "语义" {
					key = "semantic"
				}
				dataSet(r, key, platformValue(r, key)+platformValue(r, "classified"))
			}
			rest := platformValue(r, "samples") - platformValue(r, "lookup") - platformValue(r, "semantic")
			if rest < 0 {
				return "invalid_fields"
			}
			dataSet(r, "untyped", rest)
			return ""
		},
	}.apply(plans, "rag-queries")

	// Integrate uniform samples into card-seconds or watt-seconds. A
	// window with dropped samples cannot silently report a full integral.
	for _, spec := range []struct {
		id, label, unit string
		peak            int
	}{
		{"accelerator-utilization", "占用卡样本", "占用卡秒", 1},
		{"datacenter-loads", "读数合计（W，每路每次最多 5000）", "瓦秒", 5000},
		{"database-queries", "成功查询数", "每秒查询量（千分值）", 1},
	} {
		dataExtension{
			steps: []Step{
				platformStep("observing", "checkin", "measured", "核算有效读数", platformNumber("reading", spec.label, 0, min(3600000, spec.peak*3840)), platformNumber("dropped", "缺测样本", 0, 3840)),
				platformWhen(platformStep("measured", "sign", "archived", "确认窗口完整"), "dropped", "0"),
				platformStep("measured", "rework", "observing", "重采缺测窗口"),
			},
			states: map[string]string{"measured": "读数已核算"},
			labels: map[string]string{"integral": spec.unit},
			allow:  func(r Record, a string) bool { return a != "rework" || platformValue(&r, "dropped") > 0 },
			check: func(_ Context, _ *Record, c Command, r *Record) string {
				if c.Action != "checkin" {
					return ""
				}
				valid := platformValue(r, "samples") - platformValue(r, "dropped")
				reading := platformValue(r, "reading")
				if reading > valid*spec.peak {
					return "invalid_fields"
				}
				result := reading * platformValue(r, "interval")
				if spec.id == "database-queries" {
					result = reading * 1000 / platformValue(r, "seconds")
				}
				dataSet(r, "integral", result)
				return ""
			},
		}.apply(plans, spec.id)
	}
}
