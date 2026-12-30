package job

// Domain binds public labels, the compiler, and read-only task projections.
// All labels are fixed product copy; no operator text is rendered in a title.
type Domain struct {
	Name, Kind, Receipt           string
	Title, EnglishTitle           string
	Object, EnglishObject         string
	Tasks, EnglishTasks           [3]string
	Metrics                       [2]string
	Group, Reviewer, Folder, File string
	Scheduled, Failed, Ready      string
}

var domains = [...]Domain{
	{
		Name: "artifact-search", Kind: "artifact", Receipt: "artifact_review",
		Title: "构建制品复核", EnglishTitle: "Build artifact review", Object: "合成构建清单", EnglishObject: "synthetic build manifest",
		Tasks: [3]string{"检索构建制品", "检查构建清单", "制品复核回执"}, EnglishTasks: [3]string{"find build artifact", "inspect build manifest", "artifact receipt"},
		Group: "artifact-maintainers", Folder: "releases", File: "manifest.json", Scheduled: "shift_scheduled", Failed: "build_failed", Ready: "build_succeeded",
	},
	{
		Name: "data-catalog", Kind: "dataset", Receipt: "catalog_review",
		Title: "数据目录复核", EnglishTitle: "Data catalog review", Object: "合成数据目录条目", EnglishObject: "synthetic catalog entry",
		Tasks: [3]string{"检索目录条目", "检查数据字典", "数据目录复核回执"}, EnglishTasks: [3]string{"find catalog entry", "inspect data dictionary", "catalog receipt"},
		Group: "catalog-maintainers", Folder: "catalog", File: "dictionary.json", Scheduled: "catalog_shift_scheduled", Failed: "ingest_failed", Ready: "ingest_succeeded",
	},
	{
		Name: DeviceHandoff, Kind: DeviceOrderKind, Receipt: DeviceReceiptName,
		Title: "设备检修交接", EnglishTitle: "Equipment inspection handoff", Object: "合成设备检修单", EnglishObject: "synthetic inspection order",
		Tasks: [3]string{"检索设备检修单", "核对交接班快照", "交接复核回执"}, EnglishTasks: [3]string{"find inspection order", "inspect shift snapshot", "handoff review receipt"},
		Group: "inspection-team", Reviewer: "shift-review", Metrics: [2]string{"queue_minutes", "review_minutes"},
	},
	{
		Name: "purchase-review", Kind: "purchase_order", Receipt: "purchase_review",
		Title: "采购订单复核", EnglishTitle: "Purchase order review", Object: "合成采购订单", EnglishObject: "synthetic purchase order",
		Tasks: [3]string{"检索采购订单", "核对预算分配", "采购复核回执"}, EnglishTasks: [3]string{"find purchase order", "check budget allocation", "purchasing receipt"},
		Group: "procurement", Reviewer: "budget-review", Metrics: [2]string{"order_lines", "budget_pct"},
		Folder: "purchasing", File: "allocations.json", Scheduled: "order_planned", Failed: "budget_mismatch", Ready: "budget_reserved",
	},
	{
		Name: "shipment-review", Kind: "shipment_batch", Receipt: "shipment_review",
		Title: "配送批次复核", EnglishTitle: "Shipment batch review", Object: "合成配送批次", EnglishObject: "synthetic shipment batch",
		Tasks: [3]string{"检索配送批次", "核对装运清单", "配送复核回执"}, EnglishTasks: [3]string{"find shipment batch", "inspect packing list", "dispatch receipt"},
		Group: "dispatch", Reviewer: "warehouse-review", Metrics: [2]string{"parcel_count", "load_pct"},
		Folder: "dispatch", File: "packing-list.json", Scheduled: "route_planned", Failed: "packing_mismatch", Ready: "packing_verified",
	},
	{
		Name: "training-review", Kind: "training_plan", Receipt: "training_review",
		Title: "培训计划复核", EnglishTitle: "Training plan review", Object: "合成培训计划", EnglishObject: "synthetic training plan",
		Tasks: [3]string{"检索培训计划", "核对课程容量", "培训复核回执"}, EnglishTasks: [3]string{"find training plan", "check course capacity", "training receipt"},
		Group: "learning", Reviewer: "course-review", Metrics: [2]string{"course_count", "seat_pct"},
		Folder: "training", File: "capacity.json", Scheduled: "course_planned", Failed: "seats_unavailable", Ready: "seats_allocated",
	},
	{
		Name: "stock-transfer", Kind: "stock_transfer", Receipt: "transfer_review",
		Title: "跨仓调拨核对", EnglishTitle: "Warehouse transfer review", Object: "合成调拨单", EnglishObject: "synthetic stock transfer",
		Tasks: [3]string{"查询调拨单", "核对在途与实收数量", "调拨核对回执"}, EnglishTasks: [3]string{"find transfer order", "check transit and receipt", "transfer receipt"},
		Group: "warehouse", Reviewer: "receiving", Metrics: [2]string{"units", "received_units"},
		Folder: "transfers", File: "receiving.json", Scheduled: "transfer_planned", Failed: "transfer_shortage", Ready: "transfer_counted",
	},
	{
		Name: "returns-review", Kind: "return_batch", Receipt: "returns_review",
		Title: "退货入库复核", EnglishTitle: "Returns intake review", Object: "合成退货批次", EnglishObject: "synthetic returns batch",
		Tasks: [3]string{"查询退货批次", "核对退回数量与库存", "退货入库回执"}, EnglishTasks: [3]string{"find returns batch", "check returns and stock", "returns receipt"},
		Group: "returns", Reviewer: "inventory-review", Metrics: [2]string{"returned_units", "on_hand"},
		Folder: "returns", File: "restock.json", Scheduled: "returns_planned", Failed: "returns_mismatch", Ready: "returns_counted",
	},
	{
		Name: "invoice-match", Kind: "invoice_batch", Receipt: "invoice_match",
		Title: "收货账单核对", EnglishTitle: "Invoice reconciliation", Object: "合成收货账单", EnglishObject: "synthetic invoice batch",
		Tasks: [3]string{"查询收货单", "核对实收数量与开账金额", "账单核对回执"}, EnglishTasks: [3]string{"find receiving note", "reconcile units and charges", "invoice receipt"},
		Group: "billing", Reviewer: "settlement-review", Metrics: [2]string{"received_units", "invoice_cents"},
		Folder: "billing", File: "invoices.json", Scheduled: "billing_planned", Failed: "invoice_mismatch", Ready: "invoice_matched",
	},
	{
		Name: "quality-release", Kind: "quality_lot", Receipt: "quality_review",
		Title: "生产批次质检", EnglishTitle: "Production quality review", Object: "合成质检批次", EnglishObject: "synthetic inspection lot",
		Tasks: [3]string{"查询生产批次", "核对抽检与返工数量", "质检复核回执"}, EnglishTasks: [3]string{"find production lot", "inspect sample and rework totals", "quality receipt"},
		Group: "production", Reviewer: "quality-review", Metrics: [2]string{"sample_units", "rework_units"},
		Folder: "quality", File: "samples.json", Scheduled: "sampling_planned", Failed: "sample_incomplete", Ready: "sample_checked",
	},
	{
		Name: "model-evaluation", Kind: "evaluation_run", Receipt: "evaluation_review",
		Title: "AI 模型评测复核", EnglishTitle: "AI model evaluation", Object: "合成模型评测报告", EnglishObject: "synthetic evaluation report",
		Tasks: [3]string{"查询评测批次", "核对通过与失败用例", "评测复核回执"}, EnglishTasks: [3]string{"find evaluation run", "check test outcomes", "evaluation receipt"},
		Group: "model-lab", Reviewer: "evaluation-review", Metrics: [2]string{"test_cases", "passed_cases"},
		Folder: "evaluations", File: "results.json", Scheduled: "evaluation_planned", Failed: "evaluation_incomplete", Ready: "evaluation_scored",
	},
	{
		Name: "inference-capacity", Kind: "inference_pool", Receipt: "capacity_review",
		Title: "AI 推理容量核对", EnglishTitle: "AI inference capacity", Object: "合成推理实例池", EnglishObject: "synthetic inference pool",
		Tasks: [3]string{"查询实例池配额", "核对忙碌与空闲实例", "容量核对回执"}, EnglishTasks: [3]string{"find pool quota", "check busy and idle replicas", "capacity receipt"},
		Group: "inference", Reviewer: "capacity-review", Metrics: [2]string{"replicas", "idle_replicas"},
		Folder: "inference", File: "capacity.json", Scheduled: "capacity_planned", Failed: "capacity_shortage", Ready: "capacity_measured",
	},
}

func Domains() []Domain {
	return append([]Domain(nil), domains[:]...)
}

func FindDomain(name string) (Domain, bool) {
	for i := range domains {
		if domains[i].Name == name {
			return domains[i], true
		}
	}
	return Domain{}, false
}

func (d Domain) Definition(language string) Definition {
	def := ReviewDefinition()
	def.ObjectKind, def.ReceiptName, def.ObjectName = d.Kind, d.Receipt, d.EnglishObject
	tasks := d.EnglishTasks
	if language == "zh-CN" {
		def.ObjectName, tasks = d.Object, d.Tasks
	}
	for i := range def.Roles {
		def.Roles[i].Task = tasks[i]
	}
	if d.Metrics[0] != "" {
		def.Roles[0].Metric, def.Roles[1].Metric = d.Metrics[0], d.Metrics[1]
	}
	return def
}
