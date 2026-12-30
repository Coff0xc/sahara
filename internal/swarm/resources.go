package swarm

import (
	"encoding/json"
	"strings"
)

// The names and translations below belong to the embedded, read-only HTTP
// samples. IDs, machine-readable units, and business references are stable
// across languages. The controller never sends sample data to a node.
type resourceNames [6]string // zh, en, ja, es, fr, de

type resource struct {
	slug, zh, en, snapshot string
}

type industry struct {
	id      string
	names   resourceNames
	samples []resource
}

var industries = []industry{
	{"internet", resourceNames{"互联网", "Internet services", "インターネット", "Internet", "Services Internet", "Internetdienste"}, []resource{
		{"cdn-traffic", "边缘分发流量", "CDN traffic", `{"edge":"west-4","traffic":{"requests":45000,"cache_hits":41400},"hit_ratio":0.92}`},
		{"edge-cache", "缓存对象分布", "Edge cache", `{"edge":"west-4","objects":7820,"size_gib":72,"eviction":{"policy":"lru","count":40}}`},
		{"api-latency", "网关时延", "API latency", `{"route":"catalog","duration_ms":{"p50":8,"p95":21,"p99":37}}`},
		{"search-index", "检索索引", "Search index", `{"index":"catalog","documents":31640,"shards":{"primary":3,"replica":3}}`},
		{"feature-rollout", "功能灰度", "Feature rollout", `{"release":"web-82","split":{"stable":85,"preview":15},"experiment":"layout-b"}`},
		{"release-jobs", "发布任务", "Release jobs", `{"release":"web-82","stages":["compile","review","rollout"],"completed":2,"environment":"preview"}`},
		{"page-vitals", "页面性能", "Page vitals", `{"page":"storefront","vitals":{"lcp_ms":1340,"inp_ms":125,"cls":0.04}}`},
		{"traffic-channels", "访问渠道", "Traffic channels", `{"sessions":8600,"sources":{"direct":4200,"search":3000,"referral":1400}}`},
		{"notification-batch", "消息批次", "Notification batch", `{"batch":"NT-5","queued":600,"sent":587,"failed":3,"pending":10}`},
		{"content-review", "内容复核", "Content review", `{"queue":"publications","entries":34,"counts":{"approved":21,"returned":6,"waiting":7}}`},
		{"ad-inventory", "广告位计划", "Ad inventory", `{"campaign":"CP-78","slots":8,"impressions":48000,"clicks":720}`},
		{"product-feed", "商品目录同步", "Product feed", `{"feed":"catalog","source":"warehouse","exported":31640,"rejected":18,"interval_min":30}`},
	}},
	{"finance", resourceNames{"金融服务", "Financial services", "金融サービス", "Servicios financieros", "Services financiers", "Finanzdienste"}, []resource{
		{"clearing-batches", "清算批次", "Clearing batches", `{"batch":"CB-7","currency":"CNY","lines":2800,"amounts":{"debit":480000,"credit":480000}}`},
		{"settlement-window", "结算窗口", "Settlement window", `{"batch":"CB-7","time_zone":"UTC","opens":"07:00","closes":"08:00"}`},
		{"reconciliation", "对账摘要", "Reconciliation", `{"batch":"CB-7","matched":2798,"pending_review":2,"total":2800}`},
		{"atm-capacity", "自助终端容量", "ATM capacity", `{"region":"west","devices":{"total":24,"available":22,"maintenance":2}}`},
		{"branch-queues", "网点排队", "Branch queues", `{"branch":"B-07","counters":5,"visitors":{"waiting":12,"served":210}}`},
		{"fund-valuations", "基金估值", "Fund valuations", `{"fund":"F-4","currency":"CNY","units":50000,"net_value":62500,"value_per_unit":1.25}`},
		{"loan-portfolio", "信贷组合", "Loan portfolio", `{"segment":"retail","contracts":1782,"exposure_cny":34000000,"maturity_months":{"median":17}}`},
		{"insurance-reserves", "保险准备金", "Insurance reserves", `{"class":"property","currency":"CNY","reserved":285000,"claims":73}`},
		{"claims-review", "理赔复核", "Claims review", `{"class":"property","claims":73,"stages":{"open":21,"closed":52}}`},
		{"portfolio-limits", "组合限额", "Portfolio limits", `{"portfolio":"F-4","limit_cny":90000,"utilization_cny":62500}`},
		{"treasury-balance", "资金头寸", "Treasury balance", `{"currency":"CNY","balances":{"opening":550000,"closing":574700},"inflow":77500,"outflow":52800}`},
		{"audit-sampling", "抽样复核", "Audit sampling", `{"batch":"CB-7","population":2800,"sample":140,"checks":["balance","cutoff"]}`},
	}},
	{"energy", resourceNames{"能源", "Energy", "エネルギー", "Energía", "Énergie", "Energie"}, []resource{
		{"solar-output", "光伏发电", "Solar output", `{"array":"PV-08","capacity_kw":950,"output_kw":736,"panels":1900}`},
		{"wind-farm", "风场出力", "Wind farm", `{"farm":"WF-3","turbines":{"online":16,"total":18},"generation_kw":20800}`},
		{"battery-storage", "储能电量", "Battery storage", `{"bank":"B-8","capacity_kwh":4000,"stored_kwh":2860,"charge_percent":71.5}`},
		{"grid-load", "电网负荷", "Grid load", `{"zone":"G-1","load_kw":{"actual":72600,"forecast":73500},"interval_min":15}`},
		{"meter-coverage", "计量覆盖", "Meter coverage", `{"zone":"G-1","meters":{"total":19000,"reporting":18920}}`},
		{"energy-trades", "电能交易", "Energy trades", `{"market":"day-ahead","contracts":37,"volume_mwh":860,"settlement_currency":"CNY"}`},
		{"inverter-fleet", "逆变器运行", "Inverter fleet", `{"array":"PV-08","units":19,"online":19,"efficiency_pct":98.1}`},
		{"charging-stations", "充电站点", "Charging stations", `{"station":"CH-9","ports":{"total":12,"occupied":5,"idle":7}}`},
		{"line-inspections", "线路巡检", "Line inspections", `{"line":"LN-3","planned_km":82,"completed_km":77,"observations":2}`},
		{"thermal-generation", "火电供能", "Thermal generation", `{"plant":"TP-1","generation_mwh":1240,"fuel_tonnes":372,"period_hours":24}`},
		{"emissions-balance", "碳排放台账", "Emissions balance", `{"plant":"TP-1","quantity_tonnes":781.2,"factor_kg_per_mwh":630,"volume_mwh":1240}`},
		{"maintenance-window", "机组检修", "Maintenance window", `{"farm":"WF-3","work_items":["T-02","T-09"],"duration_hours":14}`},
	}},
	{"telecom", resourceNames{"通信", "Telecommunications", "通信", "Telecomunicaciones", "Télécommunications", "Telekommunikation"}, []resource{
		{"cell-availability", "基站可用性", "Cell availability", `{"district":"D-6","sites":{"total":224,"available":220},"technology":"5G"}`},
		{"fiber-spans", "光纤链路", "Fiber spans", `{"span":"FB-032","length_km":28,"strands":48,"in_use":32}`},
		{"roaming-usage", "漫游汇总", "Roaming usage", `{"region":"R-6","sessions":822,"volume_gib":242,"billing_cycle":"Q2"}`},
		{"spectrum-allocation", "频段分配", "Spectrum allocation", `{"band":"training-band","channels":{"total":24,"assigned":20}}`},
		{"call-quality", "通话质量", "Call quality", `{"site":"D-6","samples":4400,"voice":{"mos":4.3,"jitter_ms":7}}`},
		{"sms-delivery", "短信投递", "SMS delivery", `{"batch":"S-22","submitted":4100,"delivered":4094,"expired":6}`},
		{"broadband-plans", "宽带套餐", "Broadband plans", `{"plan":"BR-5","speed_mbps":{"download":1000,"upload":100},"contracts":340}`},
		{"transit-utilization", "骨干链路用量", "Transit utilization", `{"link":"TR-5","bandwidth_gbps":100,"inbound_gbps":53,"outbound_gbps":26}`},
		{"service-outages", "服务中断记录", "Service outages", `{"ticket":"INC-40","district":"D-6","impact":{"sites":4,"minutes":32}}`},
		{"number-capacity", "号码资源池", "Number capacity", `{"pool":"P-08","available":4500,"assigned":15400,"reserved":100,"total":20000}`},
		{"sim-inventory", "卡片库存", "SIM inventory", `{"depot":"DEP-12","lots":15,"inactive_units":3000,"dispatched_units":1200}`},
		{"billing-cycle", "计费周期", "Billing cycle", `{"cycle":"Q2","records":{"accepted":340200,"review":860},"export_batches":41}`},
	}},
	{"developer", resourceNames{"个人开发者", "Independent developer", "個人開発", "Desarrollo independiente", "Développement indépendant", "Einzelentwicklung"}, []resource{
		{"project-board", "项目看板", "Project board", `{"project":"atlas","issues":{"open":8,"closed":51},"milestone":"v2.1"}`},
		{"local-builds", "本地构建", "Local builds", `{"project":"atlas","build":42,"targets":["linux","windows"],"elapsed_sec":74}`},
		{"package-mirror", "软件包镜像", "Package mirror", `{"repository":"atlas","packages":38,"cached_versions":189,"used_mib":308}`},
		{"test-runs", "测试执行", "Test runs", `{"build":42,"suites":7,"passed":143,"skipped":3,"failed":0}`},
		{"code-coverage", "代码覆盖", "Code coverage", `{"build":42,"lines":{"total":2400,"covered":2184},"percentage":91}`},
		{"workspace-storage", "工作区容量", "Workspace storage", `{"workspace":"WS-4","disk":{"used_gib":62,"total_gib":120}}`},
		{"task-schedule", "定时任务", "Task schedule", `{"task":"report-export","cadence_min":120,"runs":{"success":48,"failure":0}}`},
		{"local-notes", "开发笔记", "Local notes", `{"notebook":"atlas","sections":["setup","design","tests"],"pages":28}`},
		{"static-site", "静态站点", "Static site", `{"site":"atlas-pages","build":42,"output":{"pages":38,"images":64}}`},
		{"device-matrix", "兼容性矩阵", "Device matrix", `{"project":"atlas","platforms":["desktop","tablet","mobile"],"scenarios":28}`},
		{"release-notes", "版本说明", "Release notes", `{"milestone":"v2.1","changes":{"fixes":7,"features":3},"build":42}`},
		{"artifact-index", "制品索引", "Artifact index", `{"build":42,"formats":["zip","tar"],"size_mib":{"linux":18,"windows":21}}`},
	}},
	{"web3", resourceNames{"Web3", "Web3", "Web3", "Web3", "Web3", "Web3"}, []resource{
		{"chain-head", "链高度", "Chain head", `{"chain":"labnet","height":82010,"finalized":82008,"peers":12}`},
		{"block-index", "区块索引", "Block index", `{"chain":"labnet","indexed_height":82008,"distance_to_head":2}`},
		{"validator-set", "验证节点集", "Validator set", `{"epoch":310,"validators":{"total":32,"active":31}}`},
		{"epoch-calendar", "纪元进度", "Epoch calendar", `{"epoch":310,"slots":{"elapsed":14,"total":32}}`},
		{"rpc-metrics", "节点接口统计", "RPC metrics", `{"chain":"labnet","requests":4200,"errors":12,"p95_ms":32}`},
		{"mempool-summary", "待处理交易池", "Mempool summary", `{"chain":"labnet","transactions":{"pending":128,"queued":17}}`},
		{"contract-catalog", "合约目录", "Contract catalog", `{"chain":"labnet","contracts":{"registered":37,"archived":4}}`},
		{"governance-votes", "治理投票", "Governance votes", `{"proposal":"P-12","votes":{"yes":162,"no":21,"abstain":17},"ballots":200}`},
		{"asset-pools", "资产池汇总", "Asset pools", `{"market":"training","pair":"LAB-DMO","balances":{"lab":2400,"dmo":9600}}`},
		{"nft-collections", "数字藏品集合", "NFT collections", `{"collection":"paper-seasons","issued":248,"maximum":360}`},
		{"bridge-checkpoints", "跨链检查点", "Bridge checkpoints", `{"channel":"demo-link","last_finalized":82008,"packets":{"confirmed":352,"pending":3}}`},
		{"rollup-batches", "汇总批次", "Rollup batches", `{"chain":"labnet","batch":902,"transactions":244,"proofs":{"queued":1}}`},
	}},
	{"aiasset", resourceNames{"AI 基础资产", "AI assets", "AI 資産", "Activos de IA", "Ressources IA", "KI-Ressourcen"}, []resource{
		{"model-registry", "模型版本索引", "Model registry", `{"model":"atlas-lite","revision":17,"format":"weights","parameters_millions":520}`},
		{"dataset-cards", "数据集卡片", "Dataset cards", `{"dataset":"manuals-3","splits":{"train":8000,"test":1000,"validation":1000},"rows":10000}`},
		{"training-jobs", "训练任务", "Training jobs", `{"run":"T-72","model":"atlas-lite","dataset":"manuals-3","epochs":8}`},
		{"evaluation-suite", "评测集", "Evaluation suite", `{"run":"T-72","cases":1000,"results":{"passed":927,"failed":73}}`},
		{"embedding-index", "向量索引", "Embedding index", `{"dataset":"manuals-3","dimension":768,"vectors":10000,"metric":"cosine"}`},
		{"feature-store", "特征库", "Feature store", `{"view":"doc-quality","dimensions":12,"refresh_hours":6,"entities":10000}`},
		{"inference-pools", "推理实例池", "Inference pools", `{"model":"atlas-lite","replicas":{"desired":6,"available":6}}`},
		{"prompt-library", "提示模板目录", "Prompt library", `{"library":"editorial","categories":["summary","extraction","translation"],"templates":24}`},
		{"annotation-batches", "标注批次", "Annotation batches", `{"batch":"AB-63","dataset":"manuals-3","rows":500,"reviewed":478}`},
		{"experiment-tracker", "实验跟踪", "Experiment tracker", `{"run":"T-72","hyperparameters":{"batch":32,"warmup_steps":500},"steps":2000}`},
		{"inference-latency", "推理耗时", "Inference latency", `{"model":"atlas-lite","tokens_per_sec":89,"first_token_ms":{"p50":114,"p95":280}}`},
		{"data-lineage", "数据血缘", "Data lineage", `{"upstream":"manuals-3","transform":"normalize","output":"doc-quality","revision":3}`},
	}},
	{"compute", resourceNames{"AI 算力集群", "Compute clusters", "計算クラスター", "Clústeres de cálculo", "Grappes de calcul", "Rechencluster"}, []resource{
		{"gpu-nodes", "加速节点", "GPU nodes", `{"cluster":"calc-west","nodes":16,"devices_per_node":8,"devices":128}`},
		{"gpu-allocation", "加速卡分配", "GPU allocation", `{"cluster":"calc-west","slots":{"total":128,"busy":112,"available":16}}`},
		{"job-queue", "作业调度队列", "Job queue", `{"queue":"training","waiting":12,"running":14,"priority":"standard"}`},
		{"fabric-traffic", "集群互联", "Fabric traffic", `{"cluster":"calc-west","links":64,"throughput_gbps":{"rx":284,"tx":266}}`},
		{"rack-thermal", "机柜温度", "Rack thermal", `{"rack":"R-14","inlet_c":21,"outlet_c":31,"samples":48}`},
		{"power-budget", "功耗预算", "Power budget", `{"cluster":"calc-west","power_kw":{"limit":130,"current":97}}`},
		{"checkpoint-storage", "检查点存储", "Checkpoint storage", `{"volume":"CP-3","space_tib":{"total":120,"used":79},"snapshots":921}`},
		{"collective-benchmark", "集合通信基准", "Collective benchmark", `{"job":"BENCH-7","workers":16,"bandwidth_gbps":186,"latency_us":18}`},
		{"group-quotas", "项目配额", "Group quotas", `{"project":"research","cluster":"calc-west","gpu_hours":{"allocated":14000,"used":8321}}`},
		{"accelerator-health", "加速器健康", "Accelerator health", `{"cluster":"calc-west","healthy":126,"maintenance_due":2,"total":128}`},
		{"job-accounting", "作业用量", "Job accounting", `{"queue":"training","jobs":{"completed":132},"gpu_hours":10721,"interval_days":7}`},
		{"node-pools", "计算分区", "Node pools", `{"cluster":"calc-west","pools":{"training":12,"inference":4},"total_nodes":16}`},
	}},
	{"gov", resourceNames{"政务", "Public services", "行政サービス", "Servicios públicos", "Services publics", "Verwaltung"}, []resource{
		{"permit-register", "许可事项台账", "Permit register", `{"district":"D-2","permits":284,"counts":{"approved":241,"review":43}}`},
		{"civic-appointments", "办事预约", "Civic appointments", `{"hall":"H-7","slots":{"total":300,"booked":173}}`},
		{"public-tenders", "公共采购招标", "Public tenders", `{"tender":"TN-48","category":"maintenance","bids":6,"stage":"review"}`},
		{"grant-plans", "专项资金计划", "Grant plans", `{"program":"GP-4","projects":14,"budget_cny":2400000,"awarded_cny":1670000}`},
		{"public-assets", "公共资产台账", "Public assets", `{"district":"D-2","assets":{"buildings":26,"vehicles":42}}`},
		{"municipal-bulletins", "公告目录", "Municipal bulletins", `{"issue":"2026-06","sections":["services","planning","events"],"items":17}`},
		{"council-calendar", "议程日历", "Council calendar", `{"session":"S-18","topics":8,"minutes_published":6}`},
		{"records-archive", "档案归集", "Records archive", `{"collection":"planning","boxes":428,"digitized":316,"retention_years":15}`},
		{"service-requests", "民生工单", "Service requests", `{"district":"D-2","requests":172,"pending":18,"closed":154}`},
		{"open-statistics", "开放统计目录", "Open statistics", `{"series":"regional-transport","frequency":"monthly","periods":36}`},
		{"land-parcels", "用地台账", "Land parcels", `{"zone":"Z-03","parcels":72,"area_ha":431,"zoning":"public"}`},
		{"inspection-plans", "现场检查计划", "Inspection plans", `{"district":"D-2","visits":{"planned":82,"completed":69}}`},
	}},
	{"cloud", resourceNames{"云资产", "Cloud assets", "クラウド資産", "Activos en la nube", "Ressources cloud", "Cloud-Ressourcen"}, []resource{
		{"regions", "区域资源", "Regions", `{"region":"west","zones":["west-a","west-b"],"class":"standard"}`},
		{"compute-instances", "云主机资源", "Compute instances", `{"region":"west","instances":{"running":48,"stopped":12},"total":60}`},
		{"vpc-networks", "云网络目录", "VPC networks", `{"network":"NET-6","region":"west","subnets":4,"connected_instances":42}`},
		{"block-volumes", "云硬盘", "Block volumes", `{"inventory":"west","volumes":67,"capacity_gib":5360,"attached":58}`},
		{"load-balancers", "负载均衡器", "Load balancers", `{"balancer":"LB-8","backends":{"total":12,"healthy":11}}`},
		{"autoscaling-groups", "弹性伸缩组", "Autoscaling groups", `{"group":"APP-4","capacity":{"minimum":4,"desired":12,"maximum":24}}`},
		{"database-instances", "托管数据库", "Database instances", `{"database":"inventory","storage_gib":256,"replicas":2,"region":"west"}`},
		{"function-metrics", "函数计算指标", "Function metrics", `{"function":"render-preview","invocations":2456,"duration_ms":{"mean":128},"memory_mib":256}`},
		{"message-queues", "消息队列", "Message queues", `{"queue":"updates","messages":{"ready":48,"inflight":12},"consumers":3}`},
		{"dns-zones", "解析区域", "DNS zones", `{"zone":"demo.invalid","records":24,"revision":405}`},
		{"billing-estimate", "费用预估", "Billing estimate", `{"region":"west","currency":"CNY","costs":{"compute":582,"storage":131,"total":713}}`},
		{"service-quotas", "服务限额", "Service quotas", `{"region":"west","vcpu":{"limit":512,"used":192},"volumes":{"limit":100}}`},
	}},
	{"k8s", resourceNames{"Kubernetes 集群", "Kubernetes clusters", "Kubernetes クラスター", "Clústeres Kubernetes", "Clusters Kubernetes", "Kubernetes-Cluster"}, []resource{
		{"nodes", "节点清单", "Nodes", `{"cluster":"reporting-prod","workers":{"total":6,"ready":6},"allocatable":{"cores":96}}`},
		{"pods", "工作负载实例", "Pods", `{"namespace":"reporting","pods":{"running":14,"pending":1,"total":15}}`},
		{"deployments", "无状态部署", "Deployments", `{"namespace":"reporting","deployment":"report-api","replicas":{"available":4,"desired":4}}`},
		{"stateful-sets", "有状态副本集", "Stateful sets", `{"namespace":"reporting","name":"report-db","replicas":3,"volume_claims":3}`},
		{"daemon-sets", "节点守护集", "Daemon sets", `{"namespace":"ops","name":"log-forwarder","scheduled":6,"ready":6}`},
		{"services", "服务清单", "Services", `{"namespace":"reporting","service":"report-api","endpoints":4,"protocol":"HTTP"}`},
		{"ingress-rules", "入口规则", "Ingress rules", `{"namespace":"reporting","host":"reports.example.invalid","backend":"report-api"}`},
		{"resource-quotas", "命名空间配额", "Resource quotas", `{"namespace":"reporting","cpu":{"limit":40,"used":24},"memory_gib":{"limit":96}}`},
		{"persistent-volumes", "持久卷", "Persistent volumes", `{"namespace":"reporting","claims":3,"volumes":{"bound":3},"storage_gib":300}`},
		{"horizontal-scaling", "自动扩缩容", "Horizontal scaling", `{"target":"report-api","replicas":{"current":4,"min":2,"max":8},"cpu_target_pct":65}`},
		{"cron-jobs", "定时作业", "Cron jobs", `{"namespace":"ops","name":"archive-reports","schedule_hours":24,"history":{"successful":7}}`},
		{"rollout-history", "滚动更新历史", "Rollout history", `{"deployment":"report-api","revisions":[14,15,16],"active_revision":16}`},
	}},
	{"docker", resourceNames{"Docker 容器", "Docker containers", "Docker コンテナ", "Contenedores Docker", "Conteneurs Docker", "Docker-Container"}, []resource{
		{"containers", "容器清单", "Containers", `{"host":"builder-6","count":9,"states":{"running":7,"exited":2}}`},
		{"images", "镜像索引", "Images", `{"repository":"finance/reporting","tags":["1.8","1.9"],"size_mib":142}`},
		{"volumes", "数据卷清单", "Volumes", `{"host":"builder-6","volumes":6,"space_gib":{"used":140,"total":240}}`},
		{"networks", "容器网络", "Networks", `{"network":"reporting-internal","driver":"bridge","endpoints":4}`},
		{"build-cache", "构建缓存", "Build cache", `{"builder":"builder-6","layers":92,"reclaimable_mib":1890}`},
		{"compose-projects", "编排项目", "Compose projects", `{"project":"reporting","services":["api","worker","preview"],"instances":4}`},
		{"container-stats", "容器用量", "Container stats", `{"container":"report-api-1","cpu_percent":16.8,"memory_mib":{"current":280,"limit":512}}`},
		{"image-history", "镜像历史", "Image history", `{"repository":"finance/reporting","tag":1.9,"layers":12,"parent_layers":8}`},
		{"health-checks", "容器健康", "Health checks", `{"container":"report-api-1","checks":{"total":120,"passing":119},"interval_sec":30}`},
		{"disk-usage", "容器存储汇总", "Disk usage", `{"host":"builder-6","usage_gib":{"images":20,"volumes":140,"cache":5}}`},
		{"engine-info", "引擎状态", "Engine info", `{"host":"builder-6","architecture":"amd64","cpu_count":16,"memory_gib":64}`},
		{"event-stream", "容器事件摘要", "Event stream", `{"host":"builder-6","counts":{"create":8,"start":7,"stop":2},"period_hours":24}`},
	}},
	{"vm", resourceNames{"虚拟机", "Virtual machines", "仮想マシン", "Máquinas virtuales", "Machines virtuelles", "Virtuelle Maschinen"}, []resource{
		{"hypervisors", "虚拟化宿主", "Hypervisors", `{"cluster":"virtual-west","hosts":4,"sockets_per_host":2,"physical_cores":128}`},
		{"guest-inventory", "客体清单", "Guest inventory", `{"cluster":"virtual-west","guests":{"powered_on":37,"powered_off":7},"total":44}`},
		{"datastores", "数据存储", "Datastores", `{"datastore":"DS-3","capacity_tib":48,"free_tib":19,"attached_hosts":4}`},
		{"snapshots", "快照清单", "Snapshots", `{"guest":"VM-31","snapshot_count":3,"disk_delta_gib":17,"retention_days":7}`},
		{"live-migrations", "热迁移作业", "Live migrations", `{"guest":"VM-31","source":"HV-3","destination":"HV-4","elapsed_sec":96}`},
		{"virtual-switches", "虚拟交换机", "Virtual switches", `{"switch":"VS-2","uplinks":4,"ports":{"total":128,"used":56}}`},
		{"templates", "虚机模板", "Templates", `{"template":"base-linux-4","disk_gib":40,"vcpu":4,"ram_gib":8}`},
		{"resource-pools", "虚拟资源池", "Resource pools", `{"pool":"apps","guests":27,"reservations":{"vcpu":72,"ram_gib":164}}`},
		{"guest-tools", "客体工具", "Guest tools", `{"guest":"VM-31","heartbeat":"normal","uptime_hours":162,"build":314}`},
		{"disk-latency", "虚拟磁盘延迟", "Disk latency", `{"datastore":"DS-3","latency_ms":{"read":2.1,"write":4.8},"iops":1480}`},
		{"availability-groups", "高可用组", "Availability groups", `{"cluster":"virtual-west","hosts":4,"tolerated_failures":1,"protected_guests":37}`},
		{"replication-jobs", "虚拟机复制", "Replication jobs", `{"guest":"VM-31","target_datastore":"DS-4","last_replica_age_min":24,"delta_mib":82}`},
	}},
	{"healthcare", resourceNames{"医疗", "Healthcare", "医療", "Salud", "Santé", "Gesundheitswesen"}, []resource{
		{"bed-availability", "床位使用", "Bed availability", `{"ward":"W-4","beds":{"total":72,"occupied":51,"cleaning":4,"free":17}}`},
		{"clinic-slots", "门诊预约", "Clinic slots", `{"clinic":"outpatient","slots":240,"scheduled":213,"waiting_list":8}`},
		{"lab-turnaround", "检验时效", "Lab turnaround", `{"lab":"L-5","specimens":183,"turnaround_min":{"p50":41,"p95":83}}`},
		{"imaging-queue", "影像队列", "Imaging queue", `{"modality":"MRI","queue":8,"completed":21,"average_wait_min":19}`},
		{"equipment-cycles", "设备使用周期", "Equipment cycles", `{"equipment":"IM-12","cycles":345,"service_after_cycles":400}`},
		{"inventory-lots", "耗材批次", "Inventory lots", `{"store":"ST-4","category":"gauze","lots":12,"packages":520}`},
		{"theater-bookings", "手术室排班", "Theater bookings", `{"theaters":6,"available_hours":48,"booked_hours":37}`},
		{"staffing-levels", "科室排班", "Staffing levels", `{"ward":"W-4","shifts":{"day":12,"night":5}}`},
		{"sterile-supply", "消毒供应", "Sterile supply", `{"batch":"SS-22","trays":38,"checks":{"accepted":38,"returned":0}}`},
		{"referral-network", "转诊协同", "Referral network", `{"network":"R-8","facilities":7,"referrals":{"sent":36,"received":21}}`},
		{"visit-counts", "就诊统计", "Visit counts", `{"clinic":"outpatient","visits":{"completed":184,"scheduled":213},"no_shows":7}`},
		{"facility-workorders", "院务维修", "Facility workorders", `{"campus":"C-02","workorders":{"open":12,"closed":37},"priority":{"high":2}}`},
	}},
	{"education", resourceNames{"教育", "Education", "教育", "Educación", "Éducation", "Bildung"}, []resource{
		{"course-catalog", "课程目录", "Course catalog", `{"term":"fall","courses":{"required":18,"elective":42},"departments":6}`},
		{"enrollment", "注册人数", "Enrollment", `{"term":"fall","students":{"full_time":2140,"part_time":310},"total":2450}`},
		{"classrooms", "教室资源", "Classrooms", `{"room":"C-17","capacity":48,"equipment":["display","audio"]}`},
		{"timetable", "教务排课", "Timetable", `{"room":"C-17","lessons":18,"weekdays":["mon","tue","wed","thu","fri"]}`},
		{"exam-sessions", "考务安排", "Exam sessions", `{"term":"fall","sessions":64,"rooms":21,"seats":3120}`},
		{"library-loans", "图书借阅", "Library loans", `{"branch":"central","volumes":25600,"borrowed":1280,"returned_today":72}`},
		{"learning-media", "教学资源", "Learning media", `{"course":"CS-18","videos":38,"materials":62,"video_hours":41}`},
		{"assignment-summary", "作业统计", "Assignment summary", `{"course":"CS-18","assigned":46,"submitted":44,"reviewed":40}`},
		{"scholarship-funds", "奖学金计划", "Scholarship funds", `{"term":"fall","awards":45,"budget_cny":180000,"paid_cny":144000}`},
		{"residence-capacity", "宿舍资源", "Residence capacity", `{"building":"H-3","beds":{"total":360,"assigned":344}}`},
		{"internship-placements", "实习岗位", "Internship placements", `{"term":"fall","partners":13,"available":182,"filled":168}`},
		{"campus-events", "校园活动", "Campus events", `{"event":"EV-72","capacity":240,"registrations":181,"volunteers":16}`},
	}},
	{"retail", resourceNames{"零售", "Retail", "小売", "Comercio minorista", "Commerce de détail", "Einzelhandel"}, []resource{
		{"store-directory", "门店目录", "Store directory", `{"region":"east","stores":{"total":28,"open":26,"refit":2}}`},
		{"pos-checkouts", "收银终端", "POS checkouts", `{"store":"S-14","lanes":8,"active_lanes":7,"receipts":324}`},
		{"sales-summary", "销售汇总", "Sales summary", `{"store":"S-14","receipts":324,"amount_cny":24300,"average_cny":75}`},
		{"sku-pricing", "商品价格", "SKU pricing", `{"sku":"A-12","currency":"CNY","regular":80,"promotional":72}`},
		{"stock-movement", "商品流水", "Stock movement", `{"sku":"A-12","opening":64,"receipts":120,"sold":47,"closing":137}`},
		{"supplier-orders", "供应商订单", "Supplier orders", `{"order":"PO-0412","sku":"A-12","units":48,"destination":"WH-3"}`},
		{"returns-desk", "退货台账", "Returns desk", `{"cases":27,"approvals":{"accepted":21,"pending":6}}`},
		{"loyalty-program", "会员积分", "Loyalty program", `{"tier":"standard","points":{"issued":8300,"redeemed":5010},"active_members":720}`},
		{"coupon-campaign", "优惠活动", "Coupon campaign", `{"campaign":"Q2-6","coupons":{"issued":2100,"redeemed":820}}`},
		{"basket-analysis", "购物篮分析", "Basket analysis", `{"store":"S-14","baskets":324,"items":972,"average_units":3}`},
		{"pickup-orders", "自提订单", "Pickup orders", `{"store":"S-14","prepared":63,"collected":51,"ready":12}`},
		{"shelf-plan", "货架陈列", "Shelf plan", `{"zone":"Z-41","sku":"A-12","facings":6,"units_per_facing":8}`},
	}},
	{"factory", resourceNames{"工业制造", "Manufacturing", "製造業", "Fabricación", "Industrie", "Fertigung"}, []resource{
		{"work-orders", "工单调度", "Work orders", `{"order":"WO-18","line":"L02","batch":"B-1149","target_units":200}`},
		{"bill-of-materials", "物料清单", "Bill of materials", `{"order":"WO-18","parts_per_unit":{"motor":1,"bracket":2},"revision":4}`},
		{"production-output", "生产日报", "Production output", `{"batch":"B-1149","produced":145,"accepted":142,"rework":3}`},
		{"quality-inspections", "质量检查", "Quality inspections", `{"batch":"B-1149","inspected":145,"defects":{"surface":2,"fit":1}}`},
		{"machine-hours", "设备工时", "Machine hours", `{"machine":"MC-17","hours":{"scheduled":12,"running":10.5}}`},
		{"tool-life", "刀具寿命", "Tool life", `{"tool":"TL-17","installed_on":"MC-17","cycles":{"current":780,"limit":1000}}`},
		{"assembly-stations", "装配工位", "Assembly stations", `{"line":"L02","stations":{"total":16,"active":15}}`},
		{"maintenance-orders", "设备保养", "Maintenance orders", `{"order":"PM-18","line":"L07","task":"inspection","duration_min":45}`},
		{"batch-traceability", "批次追溯", "Batch traceability", `{"lot":"RM-41","batch":"B-1149","output_line":"L02"}`},
		{"scrap-analysis", "报废分析", "Scrap analysis", `{"period":"Q2","scrap_kg":{"metal":44,"plastic":12},"total_kg":56}`},
		{"plant-efficiency", "工厂产能利用", "Plant efficiency", `{"plant":"F-04","capacity_daily":5000,"produced_daily":4450,"utilization_pct":89}`},
		{"agv-fleet", "运输车队", "AGV fleet", `{"plant":"F-04","vehicles":{"moving":8,"idle":3,"charging":1}}`},
	}},
	{"logistics", resourceNames{"物流", "Logistics", "物流", "Logística", "Logistique", "Logistik"}, []resource{
		{"shipment-batches", "发运批次", "Shipment batches", `{"shipment":"SH-42","origin":"WH-3","destination":"DC-2","parcels":96}`},
		{"manifest-review", "装运清单", "Manifest review", `{"shipment":"SH-42","parcels":96,"verified":93,"awaiting_review":3}`},
		{"fleet-dispatch", "车辆调度", "Fleet dispatch", `{"depot":"DC-2","vehicles":{"assigned":29,"available":12,"total":41}}`},
		{"route-plans", "线路计划", "Route plans", `{"route":"RT-08","stops":12,"distance_km":184,"expected_min":296}`},
		{"parcel-tracking", "包裹轨迹", "Parcel tracking", `{"shipment":"SH-42","phases":["accepted","sorted","in-transit"],"events":3}`},
		{"depot-throughput", "分拨吞吐", "Depot throughput", `{"depot":"DC-2","hourly":{"received":1820,"sorted":1750},"backlog":70}`},
		{"cold-chain", "冷链温度", "Cold chain", `{"container":"CC-12","temperature_c":{"min":2.7,"max":4.3},"samples":288}`},
		{"dock-slots", "月台时段", "Dock slots", `{"warehouse":"WH-3","bays":12,"slots":{"total":96,"booked":71}}`},
		{"freight-rates", "运输费率", "Freight rates", `{"route":"RT-08","currency":"CNY","base":120,"per_kg":1.8}`},
		{"driver-shifts", "班次统计", "Driver shifts", `{"depot":"DC-2","shifts":{"active":28,"planned":12},"relief":3}`},
		{"delivery-performance", "送达时效", "Delivery performance", `{"route":"RT-08","deliveries":{"total":250,"on_time":235},"percent":94}`},
		{"pallet-returns", "托盘回收", "Pallet returns", `{"warehouse":"WH-3","pallets":{"sent":137,"returned":118,"outstanding":19}}`},
	}},
	{"transport", resourceNames{"交通运输", "Transport", "交通", "Transporte", "Transports", "Verkehr"}, []resource{
		{"train-timetable", "列车时刻", "Train timetable", `{"line":"R-2","departure":"06:30","arrival":"07:16","stops":12}`},
		{"station-flow", "车站客流", "Station flow", `{"station":"ST-12","entries":13460,"exits":12830,"peak_hour":8}`},
		{"bus-arrivals", "到站预报", "Bus arrivals", `{"stop":"BS-6","route":"B-28","arrivals_min":[3,16,29]}`},
		{"route-occupancy", "线路载客", "Route occupancy", `{"route":"B-28","passengers":47,"capacity":80}`},
		{"fare-collection", "票务汇总", "Fare collection", `{"zone":"central","journeys":32600,"fare_total_cny":97800}`},
		{"parking-zones", "停车管理", "Parking zones", `{"lot":"PK-8","spaces":{"total":260,"used":216,"free":44}}`},
		{"roadworks", "道路养护", "Roadworks", `{"project":"RW-27","phase":"surface","distance_km":18,"lanes":2}`},
		{"bridge-conditions", "桥梁巡检", "Bridge conditions", `{"bridge":"BR-8","inspections":4,"observations":{"minor":3,"major":0}}`},
		{"toll-transactions", "收费通行汇总", "Toll transactions", `{"gate":"TG-7","vehicles":{"light":4200,"heavy":1800},"total":6000}`},
		{"ferry-crossings", "轮渡班次", "Ferry crossings", `{"vessel":"F-2","trips":12,"seats":240,"crossing_min":18}`},
		{"airport-gates", "机场机位", "Airport gates", `{"terminal":"T-3","gates":{"total":24,"used":17,"available":7}}`},
		{"bicycle-docks", "单车停靠点", "Bicycle docks", `{"hub":"BC-3","stands":42,"bicycles":26,"available_stands":16}`},
	}},
	{"utilities", resourceNames{"公用事业", "Public utilities", "公共事業", "Servicios básicos", "Services collectifs", "Versorgung"}, []resource{
		{"water-supply", "区域供水", "Water supply", `{"district":"D-4","daily_m3":{"supplied":21200,"metered":20240,"loss":960}}`},
		{"reservoir-levels", "蓄水池水位", "Reservoir levels", `{"reservoir":"RS-8","capacity_m3":80000,"stored_m3":61800,"measured_depth_m":6.2}`},
		{"pipe-surveys", "管线巡查", "Pipe surveys", `{"grid":"G-8","length_km":{"total":185,"surveyed":172}}`},
		{"wastewater-treatment", "污水处理", "Wastewater treatment", `{"plant":"WT-09","daily_capacity_m3":34000,"processed_m3":31600}`},
		{"waste-collection", "环卫收集", "Waste collection", `{"district":"D-4","routes":16,"quantities_tonnes":{"general":34,"recycling":18}}`},
		{"street-lighting", "路灯运维", "Street lighting", `{"grid":"G-8","luminaires":{"total":640,"active":622},"maintenance":18}`},
		{"air-observations", "环境观测", "Air observations", `{"station":"E-21","air_c":22.4,"humidity_pct":67,"samples":96}`},
		{"heating-demand", "供暖用量", "Heating demand", `{"region":"north","area_m2":63500,"energy_gj":248}`},
		{"meter-installations", "表计安装", "Meter installations", `{"district":"D-4","installations":{"planned":140,"completed":130}}`},
		{"district-cooling", "区域供冷", "District cooling", `{"plant":"DC-6","thermal_mw":14.2,"buildings_served":24}`},
		{"billing-statements", "账单汇总", "Billing statements", `{"district":"D-4","statements":{"issued":3200,"settled":2940}}`},
		{"maintenance-notices", "维护公告", "Maintenance notices", `{"notice":"NW-9","grid":"G-8","duration_min":45,"category":"lighting"}`},
	}},
	{"construction", resourceNames{"建筑工程", "Construction", "建設", "Construcción", "Bâtiment", "Bauwesen"}, []resource{
		{"project-phases", "建设阶段", "Project phases", `{"project":"PX-07","phases":["design","foundation","structure","finish"],"completed":2}`},
		{"site-diary", "工地日志", "Site diary", `{"project":"PX-07","shift":"day","weather":"clear","crews":4}`},
		{"drawing-revisions", "图纸版本", "Drawing revisions", `{"drawing":"BL-014","project":"PX-07","revision":8,"discipline":"structure"}`},
		{"material-receipts", "材料签收", "Material receipts", `{"lot":"ST-8","material":"steel","delivered_kg":4800,"accepted_kg":4800}`},
		{"concrete-batches", "混凝土批次", "Concrete batches", `{"batch":"CB-18","volume_m3":42,"samples":6,"zone":"west"}`},
		{"crane-hours", "起重设备工时", "Crane hours", `{"asset":"CR-2","hours":{"active":7.5,"idle":1.5},"lifts":43}`},
		{"budget-lines", "工程预算", "Budget lines", `{"project":"PX-07","budget_cny":4200000,"committed_cny":3210000,"paid_cny":2400000}`},
		{"progress-claims", "工程计量", "Progress claims", `{"project":"PX-07","claim":"CL-3","amount_cny":193000,"phase":"structure"}`},
		{"survey-points", "测量控制点", "Survey points", `{"plot":"P-6","points":{"total":240,"verified":232}}`},
		{"quality-checklist", "质量验收", "Quality checklist", `{"project":"PX-07","checks":{"passed":131,"pending":8,"returned":3}}`},
		{"change-orders", "工程变更", "Change orders", `{"project":"PX-07","changes":7,"changes_approved":5,"net_delta_cny":18800}`},
		{"handover-documents", "移交资料", "Handover documents", `{"project":"PX-07","archive":{"drawings":27,"manuals":12,"reports":43}}`},
	}},
	{"agriculture", resourceNames{"农业", "Agriculture", "農業", "Agricultura", "Agriculture", "Landwirtschaft"}, []resource{
		{"field-plots", "地块信息", "Field plots", `{"farm":"F-2","plots":14,"hectares":{"cropped":88,"fallow":12}}`},
		{"crop-plans", "种植计划", "Crop plans", `{"farm":"F-2","crop":"wheat","allocated_ha":44,"season":"autumn"}`},
		{"soil-moisture", "土壤墒情", "Soil moisture", `{"plot":"P-3","depth_cm":20,"moisture_pct":28,"samples":24}`},
		{"irrigation-ledger", "灌溉台账", "Irrigation ledger", `{"plot":"P-3","water_m3":114,"area_ha":6,"duration_min":155}`},
		{"weather-stations", "农田气象", "Weather stations", `{"farm":"F-2","station":"WX-1","rainfall_mm":7.2,"wind_mps":3.1}`},
		{"seed-inventory", "种子库存", "Seed inventory", `{"lot":"SD-8","crop":"wheat","weight_kg":2140,"bags":107}`},
		{"harvest-estimate", "收成预测", "Harvest estimate", `{"crop":"wheat","area_ha":44,"yield_tonnes_per_ha":5.5,"estimate_tonnes":242}`},
		{"grain-storage", "粮仓库存", "Grain storage", `{"silo":"SG-3","capacity_tonnes":320,"stored_tonnes":174,"crop":"wheat"}`},
		{"greenhouse-climate", "温室环境", "Greenhouse climate", `{"house":"GH-5","climate":{"humidity_pct":74,"air_c":24.1}}`},
		{"equipment-bookings", "农机预约", "Equipment bookings", `{"farm":"F-2","tractors":4,"reserved_hours":22,"available_hours":32}`},
		{"produce-grading", "农产品分级", "Produce grading", `{"batch":"PR-09","grades":{"first":220,"second":80,"reject":8},"units":308}`},
		{"traceability-lots", "产品溯源", "Traceability lots", `{"batch":"PR-09","plot":"P-3","farm":"F-2","packages":30}`},
	}},
	{"media", resourceNames{"传媒", "Media", "メディア", "Medios", "Médias", "Medien"}, []resource{
		{"editorial-calendar", "编辑日历", "Editorial calendar", `{"desk":"culture","articles":{"planned":34,"ready":23}}`},
		{"asset-library", "媒资目录", "Asset library", `{"collection":"C-78","video_hours":84,"audio_hours":210,"images":1800}`},
		{"transcode-jobs", "转码任务", "Transcode jobs", `{"job":"TC-84","source":"V-17","profiles":["360p","720p","1080p"],"elapsed_sec":288}`},
		{"stream-quality", "播放质量", "Stream quality", `{"stream":"V-17","views":4800,"startup_ms":{"p95":940},"buffering_pct":0.7}`},
		{"channel-schedule", "播出编排", "Channel schedule", `{"channel":"LAB-TV","shows":18,"duration_min":1440,"live_min":120}`},
		{"rights-window", "授权窗口", "Rights window", `{"asset":"V-17","market":"regional","valid_days":90,"remaining_days":31}`},
		{"caption-tracks", "字幕轨", "Caption tracks", `{"asset":"V-17","languages":["en","zh","fr"],"duration_sec":840,"tracks":3}`},
		{"podcast-episodes", "播客节目", "Podcast episodes", `{"series":"P-19","episodes":38,"seasons":3,"average_min":32}`},
		{"ad-breaks", "广告时段", "Ad breaks", `{"channel":"LAB-TV","breaks":24,"sold_seconds":860,"available_seconds":1440}`},
		{"distribution-packages", "发行包", "Distribution packages", `{"package":"D-81","asset":"V-17","target_channels":3,"formats":["video","captions"]}`},
		{"subscriber-tiers", "订阅分层", "Subscriber tiers", `{"total":18000,"tiers":{"standard":14000,"plus":4000}}`},
		{"engagement-stats", "内容互动", "Engagement stats", `{"asset":"V-17","reactions":{"likes":430,"saves":72},"comments":51}`},
	}},
	{"research", resourceNames{"科研", "Research", "研究", "Investigación", "Recherche", "Forschung"}, []resource{
		{"study-register", "课题登记", "Study register", `{"project":"RS-41","field":"astronomy","stage":"analysis","teams":3}`},
		{"instrument-bookings", "仪器预约", "Instrument bookings", `{"instrument":"OPT-2","slots":{"available":42,"reserved":31}}`},
		{"observation-runs", "观测批次", "Observation runs", `{"project":"RS-41","instrument":"OPT-2","run":"OBS-7","frames":940}`},
		{"experiment-design", "实验设计", "Experiment design", `{"project":"RS-41","factors":["exposure","filter"],"trials":12,"replicates":4}`},
		{"sample-archive", "样本归档", "Sample archive", `{"collection":"OBS-7","files":940,"volume_gib":68,"format":"image"}`},
		{"notebook-index", "研究笔记", "Notebook index", `{"project":"RS-41","notebooks":17,"review":{"complete":15,"open":2}}`},
		{"analysis-pipelines", "分析流程", "Analysis pipelines", `{"run":"OBS-7","stages":["align","stack","measure"],"progress":{"completed":3}}`},
		{"dataset-versions", "数据版本", "Dataset versions", `{"collection":"OBS-7","current":5,"archived":4,"records":940}`},
		{"grant-ledger", "经费执行", "Grant ledger", `{"project":"RS-41","funds":{"budget_cny":900000,"spent_cny":627000}}`},
		{"publication-review", "论文审阅", "Publication review", `{"project":"RS-41","papers":8,"decisions":{"accepted":3,"pending":5}}`},
		{"lab-capacity", "实验室容量", "Lab capacity", `{"facility":"OPTICS","workstations":18,"workstations_busy":14,"instruments":7}`},
		{"compute-awards", "科研算时分配", "Compute awards", `{"project":"RS-41","allocated_core_hours":12000,"used_core_hours":8820}`},
	}},
	{"hospitality", resourceNames{"酒店服务", "Hospitality", "宿泊業", "Hostelería", "Hôtellerie", "Hotellerie"}, []resource{
		{"room-inventory", "客房库存", "Room inventory", `{"hotel":"HT-6","rooms":{"total":180,"occupied":144,"available":30,"maintenance":6}}`},
		{"booking-summary", "预订概况", "Booking summary", `{"hotel":"HT-6","reservations":{"confirmed":127,"waiting":12}}`},
		{"housekeeping", "客房清洁", "Housekeeping", `{"hotel":"HT-6","tasks":{"assigned":72,"completed":59}}`},
		{"nightly-rates", "房型价格", "Nightly rates", `{"hotel":"HT-6","currency":"CNY","price":{"standard":480,"suite":920}}`},
		{"checkin-counts", "到店统计", "Checkin counts", `{"hotel":"HT-6","expected":52,"arrived":37,"remaining":15}`},
		{"restaurant-seating", "餐厅排位", "Restaurant seating", `{"venue":"R-22","tables":{"total":28,"booked":18},"seats":106}`},
		{"event-venues", "会场预约", "Event venues", `{"hall":"H-5","capacity":240,"bookings":8,"layout":"theatre"}`},
		{"linen-inventory", "布草管理", "Linen inventory", `{"hotel":"HT-6","stock":{"clean":820,"laundry":128,"in_use":432}}`},
		{"service-desk", "服务请求", "Service desk", `{"hotel":"HT-6","requests":24,"resolved":19,"pending":5}`},
		{"minibar-stock", "客房用品库存", "Minibar stock", `{"depot":"MB-4","items":42,"restock":{"units":124,"categories":5}}`},
		{"occupancy-trends", "入住率", "Occupancy trends", `{"hotel":"HT-6","available_rooms":174,"sold_rooms":144,"occupancy_pct":82.76}`},
		{"shuttle-routes", "接送班次", "Shuttle routes", `{"route":"HT-6-A","trips":12,"seats_per_trip":14,"passengers":123}`},
	}},
}

var baseNames = map[string]resourceNames{
	"identity": {"身份与访问", "Identity and access", "ID とアクセス", "Identidad y acceso", "Identité et accès", "Identität und Zugriff"},
	"office":   {"办公协作", "Collaboration", "共同作業", "Colaboración", "Collaboration", "Zusammenarbeit"},
	"business": {"企业业务", "Business applications", "業務アプリ", "Aplicaciones empresariales", "Applications métier", "Geschäftsanwendungen"},
	"platform": {"研发平台", "Developer platform", "開発基盤", "Plataforma de desarrollo", "Plateforme de développement", "Entwicklungsplattform"},
	"data":     {"数据服务", "Data services", "データサービス", "Servicios de datos", "Services de données", "Datendienste"},
}

var presentation = map[string][6]string{}

func init() {
	industries = append(industries, industrialIndustries...)
	industries = append(industries, systemsIndustries...)
	industries = append(industries, platformIndustries...)
	industries = append(industries, manufacturingIndustries...)
	industries = append(industries, operationsIndustries...)
	industries = append(industries, enterpriseIndustries...)
	industries = append(industries, fulfillmentIndustry())
	sectors := make(map[string]resourceNames)
	for name, labels := range baseNames {
		sectors[name] = labels
	}
	for _, g := range industries {
		sectors[g.id] = g.names
		for _, r := range g.samples {
			Catalog = append(Catalog, Service{
				ID: g.id + "-" + r.slug, Group: g.id, ZH: r.zh, EN: r.en, Path: "/" + g.id + "/v1/" + r.slug, Body: r.snapshot,
			})
		}
	}
	for _, item := range Catalog {
		presentation[item.ID] = localizedSnapshots(item, sectors[item.Group])
	}
}

// GroupNames returns the extra sectors for the bilingual catalog filter.
func GroupNames() map[string][2]string {
	out := make(map[string][2]string, len(industries))
	for _, g := range industries {
		out[g.id] = [2]string{g.names[0], g.names[1]}
	}
	return out
}

var languages = [6]string{"zh", "en", "ja", "es", "fr", "de"}
var accessText = resourceNames{
	"只读合成数据", "Read-only synthetic data", "読み取り専用の合成データ",
	"Datos sintéticos de solo lectura", "Données synthétiques en lecture seule", "Schreibgeschützte synthetische Daten",
}

// All resources are fixed objects, except the original Git project list.
// Preserve its array contract and add the same metadata to each object.
func localizedSnapshots(item Service, names resourceNames) [6]string {
	var records []map[string]any
	list := strings.HasPrefix(item.Body, "[")
	input := item.Body
	if !list {
		input = "[" + input + "]"
	}
	if err := json.Unmarshal([]byte(input), &records); err != nil || len(records) == 0 {
		panic("invalid built-in service " + item.ID)
	}
	var result [6]string
	for i := range languages {
		for _, record := range records {
			record["snapshot"] = snapshotMetadata(names, i)
		}
		var payload any = records
		if !list {
			payload = records[0]
		}
		data, err := json.Marshal(payload)
		if err != nil {
			panic(err)
		}
		result[i] = string(data)
	}
	return result
}

func snapshotMetadata(names resourceNames, i int) map[string]string {
	return map[string]string{
		"language": languages[i], "sector": names[i], "access": accessText[i], "as_of": "2026-06-30T08:00:00Z",
	}
}

// Render selects a precomputed response by catalog ID. Unknown language
// tags fall back to English. Arbitrary request content is never reflected.
func Render(item Service, lang string) string {
	out, ok := presentation[item.ID]
	if !ok {
		return "null"
	}
	return out[languageIndex(lang)]
}

func languageIndex(lang string) int {
	short, _, _ := strings.Cut(strings.TrimSpace(lang), "-")
	for i, code := range languages {
		if strings.EqualFold(short, code) {
			return i
		}
	}
	return 1
}
