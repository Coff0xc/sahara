package bizsim

func refineDataAccounting(plans map[string]Recipe) {
	// Metered entries establish a floor on final usage. Corrections reduce
	// that floor, not the approved budget or another project's allowance.
	for _, spec := range []struct{ id, units, price string }{
		{"compute-job-accounting", "计费卡数", "运行小时"},
		{"warehouse-usage", "并发核数", "使用小时"},
		{"mlops-budget", "训练轮次", "每轮金额（元）"},
		{"inference-generation", "生成批次", "每批千单元"},
	} {
		dataExtension{
			steps: []Step{
				platformStep("funded", "stock", "funded", "登记计费明细", platformNumber("units", spec.units, 1, 4000), platformNumber("price", spec.price, 1, 4000)),
				platformStep("funded", "resolve", "funded", "冲回重复记账", platformNumber("credit", "冲回额度", 1, 4000)),
			},
			labels: map[string]string{"metered": "明细净额", "balance": "可继续计量", "unitemized": "无明细用量"},
			allow: func(r Record, a string) bool {
				switch a {
				case "stock":
					return platformValue(&r, "metered") < r.Quantity
				case "resolve":
					return platformValue(&r, "metered") > 0
				case "cancel":
					return platformValue(&r, "metered") == 0
				}
				return true
			},
			check: func(_ Context, old *Record, c Command, r *Record) string {
				n := platformValue(old, "metered")
				switch c.Action {
				case "stock":
					n += platformValue(r, "units") * platformValue(r, "price")
				case "resolve":
					n -= platformValue(r, "credit")
				case "inspect":
					rest := platformValue(r, "actual") - n
					if rest < 0 {
						return "invalid_fields"
					}
					dataSet(r, "unitemized", rest)
					return ""
				default:
					return ""
				}
				if n < 0 || n > r.Quantity {
					return "invalid_fields"
				}
				dataSet(r, "metered", n)
				dataSet(r, "balance", r.Quantity-n)
				return ""
			},
		}.apply(plans, spec.id)
	}
	dataExtension{
		steps: []Step{
			platformStep("running", "exception", "interrupted", "登记中断前用时", platformNumber("segment", "本段运行小时", 1, 23)),
			platformStep("interrupted", "resolve", "running", "从断点恢复占用"),
		},
		states:   map[string]string{"interrupted": "卡组暂停计时"},
		reserved: []string{"interrupted"},
		labels:   map[string]string{"logged": "已记运行小时", "left_hours": "尚可运行小时"},
		allow: func(r Record, a string) bool {
			return a != "exception" || platformValue(&r, "logged")+1 < platformValue(&r, "hours")
		},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "exception" {
				used := platformValue(old, "logged") + platformValue(r, "segment")
				left := platformValue(r, "hours") - used
				if left < 1 {
					return "invalid_fields"
				}
				dataSet(r, "logged", used)
				dataSet(r, "left_hours", left)
			}
			if c.Action == "checkout" && platformValue(r, "elapsed") < platformValue(old, "logged") {
				return "invalid_fields"
			}
			return ""
		},
	}.apply(plans, "compute-gpu-allocation")

	dataExtension{
		steps: []Step{
			platformWhen(platformStep("reviewed", "resolve", "reviewed", "等量替换交叉样本", platformNumber("replacement", "替换条数", 1, 600)), "decision", "重分"),
		},
		labels: map[string]string{"replaced_total": "本次划分累计替换"},
		check: func(_ Context, old *Record, c Command, r *Record) string {
			if c.Action == "allocate" {
				dataSet(r, "replaced_total", 0)
			}
			if c.Action != "resolve" {
				return ""
			}
			n := platformValue(r, "replacement")
			overlap := platformValue(old, "overlap") - n
			if overlap < 0 {
				return "invalid_fields"
			}
			dataSet(r, "overlap", overlap)
			dataSet(r, "replaced_total", platformValue(old, "replaced_total")+n)
			if overlap == 0 {
				r.Fields["decision"] = "冻结"
			}
			return ""
		},
	}.apply(plans, "mlops-splits")

	// Sealed batches only enter the derived readability queue once. If
	// the manifest comparison finds missing copies, repair those physical
	// copies without double-counting logical sets or retention days.
	dataExtension{
		steps: []Step{
			platformStep("stored", "inspect", "verified", "核对封存清单", platformNumber("absent", "缺失副本数", 0, 96)),
			platformStep("verified", "rework", "verified", "补齐所缺副本", platformNumber("recovered", "本次补齐副本", 1, 96)),
			platformWhen(platformStep("verified", "sign", "sealed", "签认完整清单"), "absent", "0"),
		},
		states: map[string]string{"verified": "已核清单待封存"},
		labels: map[string]string{"present": "清单实有副本"},
		allow:  func(r Record, a string) bool { return a != "rework" || platformValue(&r, "absent") > 0 },
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if r.State != "verified" {
				return ""
			}
			absent := platformValue(r, "absent")
			if c.Action == "rework" {
				absent -= platformValue(r, "recovered")
			}
			if absent < 0 || absent > platformValue(r, "stored_copies") {
				return "invalid_fields"
			}
			dataSet(r, "absent", absent)
			dataSet(r, "present", platformValue(r, "stored_copies")-absent)
			return ""
		},
	}.apply(plans, "backup-copies", "backup-database")

	dataExtension{
		steps: []Step{
			platformStep("recovering", "exception", "stalled", "登记阻塞范围", platformNumber("blocked", "受阻未恢复量", 1, 128)),
			platformStep("stalled", "resolve", "stalled", "分批解除阻塞", platformNumber("cleared", "解除阻塞量", 1, 128)),
			platformWhen(platformStep("stalled", "checkin", "recovering", "恢复原进度"), "blocked", "0"),
		},
		states:   map[string]string{"stalled": "排除恢复阻碍中"},
		reserved: []string{"stalled"},
		allow: func(r Record, a string) bool {
			return r.State != "stalled" || a != "resolve" || platformValue(&r, "blocked") > 0
		},
		check: func(_ Context, _ *Record, c Command, r *Record) string {
			if r.State != "stalled" {
				return ""
			}
			n := platformValue(r, "blocked")
			if c.Action == "resolve" {
				n -= platformValue(r, "cleared")
			}
			if n < 0 || n > dataLeft(r) {
				return "invalid_fields"
			}
			dataSet(r, "blocked", n)
			return ""
		},
	}.apply(plans, "accelerator-congestion", "datacenter-service", "streaming-backpressure")
}
