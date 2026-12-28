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
