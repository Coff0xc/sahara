# 合成企业场景与本机服务

## 在工作台核对业务事实

使用站点管理员或发布员身份，在[场景部署](scenario-management.zh-CN.md)选择模板。六套模板共用 `GET /api/v1/scenario-templates`、预检、审批、发布、分配和回退流程。输入站点、时区、业务日、修订和种子后，先检查日历，再审批资产清单。更改已核对的规格必须重新预检。

| 新场景与合成输入 | 双角色资产清单 | 上游条件 | 只读任务 |
| --- | --- | --- | --- |
| [采购订单](scenarios/enterprise-purchase-review.json) | [采购与预算复核](scenarios/enterprise-purchase-review-inventory.json) | 预算已预留 | 从订单定位预算分配并核对回执 |
| [配送批次](scenarios/enterprise-shipment-review.json) | [调度与仓库复核](scenarios/enterprise-shipment-review-inventory.json) | 装运清单已校验 | 从配送批次定位装运清单并核对回执 |
| [培训计划](scenarios/enterprise-training-review.json) | [培训与课程复核](scenarios/enterprise-training-review-inventory.json) | 席位已分配 | 从培训计划定位课程容量并核对回执 |

示例中的日期是可重复的历史测试输入。实际预览可使用站点代号 `training-site`，选择覆盖演练期间的日历。表中第一列是合成器输入，不能当作编译后的完整规格提交。第二列可导入工作台。新领域要求清单中有主资产、上游读取、可读快照和两名不同角色。预览角色持有元数据读取与预览许可，另一角色持有元数据读取与回执许可。缺失条件会阻止导入。业务提交保持拒绝。

在测试输入的首个工作日，当地 09:04，HTTP 与 MCP 显示已撤回的第 2 次修订，SSH 保留 09:00 的第 1 次批准快照。六分钟刷新后再核对。比较对象 ID、来源事件、权限、版本、快照时间和摘要，勿把旧快照当作当前实时状态。已审批的清单绑定会随案件事实保存。无绑定的历史数据仍可读取，依赖绑定的回归保留未知。

## 自定义采购与依赖

新建采购模板时，在场景工作台填写合成数量、人民币单价、预算和仓库编号。默认 48 件 × 65 元，预算 5,000 元，仓库 WH-3。预算不足无法通过预检。已批准修订预留 3,120 元并分配 48 件；撤回时两项归零。各协议按自己可见的历史修订读取同一份订单。回执表示已复核合成记录，不证明实际收货。旧规格缺少 `purchase` 时保持原来的内容摘要和响应。

普通复核模板可在 `steps` 中配置最多 24 步。每一步的 `id` 唯一，`after` 只引用前面已声明的步骤。`role` 与 `operation` 必须匹配模板已有的只读能力。`from_revision` 和 `through_revision` 约束生效修订，`when` 选择业务状态。预览会逐步标明可见、修订范围不符、状态不符、缺失权限或未满足的前置步骤。声明用于表达可见条件，不能授予新权限或启动写操作。

若同时验证[企业资源页](swarm-resources.zh-CN.md)，在同一台已登记 HTTP 采集器分配采购场景和对应资源，启用 HTTP 任务、`ops-portal` 以及 100% 的任务采样。采集器对照中心准入结果，只有已加载且仍有效的场景才能生成对应的动态 JSON。可将 `purchase.number`、`revision`、`reserved_cny` 和 `allocated_units` 与历史修订核对。未安装动态采购场景的资源沿用静态样本。

可在 `except_revisions` 数组中排除特定修订。采购步骤的 `allowed_outcomes` 可选 `ready`、`on_hold`、`withdrawn` 或 `closed`。当修订例外覆盖全部窗口或审批状态与结果互斥时，预检会定位冲突字段。展开“冲突与必要依赖”，可单独复跑保留相关声明的缩减请求。此操作不会修改草稿或发布场景。

动态拓扑选择采购节点，点击“核对订单和已发回执”。控制中心从最近 200 条有关工作流事件中筛选当前场景及部署代次的成功读取，按每条事件的观测时间重建对应协议应见的修订。SSH 按快照时刻核对。MCP 回执还要求原始交接事件仍在。同一界面分别列出已发回执、来源缺失与事实不符。过期事件、失败读取和其他代次不会计作已发回执。公开资源只给出同一订单的合成历史和步骤可见性，不返回真实会话或交接关联。

## 核实协议与隔离证据

运维报告按协议列出实现范围、回归入口与最近一次管理员登记的验证结果。通过“蜜罐群”的验证面板登记前，请先核对授权、版本、客户端、时间和证据来源。可本地读取不超过 8 MiB 的 `go test -json` 结果或 `sahara-hivm pool status` JSON。浏览器只提交选定项的摘要和结构化字段。跳过的测试为未知。登记项属于人工确认的记录，不能替代独立验签或现场验收。

在同一授权、任务、模式与版本下，SSH exec、PTY、目录分别比较不同客户端的最新状态摘要和退出码。少于两个客户端或关键字段缺失时记为未知。资源池记录还要对应本站案件中保留的事件与唯一租约，核对终止、清理、回放、残留和预留核秒。预留核秒反映申请规模，不代表实际 CPU 用量或费用。可从案件进入对应的租约视图。对照视图最多取最近 200 条记录。本地回归没有覆盖真实 KVM 隔离环境。

在 exec、PTY 或目录模式，可填写授权代号与合成演练会话 ID，点击“读取授权回放”。此操作沿用原有证据访问审批和审计。一次最多读取 1,000 条完整 SSH 事件。选择一个未截断的只读 `pwd` 或 `ls` 任务。浏览器在本机按命令、工作目录和换行标准化后的输出计算摘要，另取退出码和回放事件编号。验收表不提交终端正文。请分别核对任务间残留和客户端名称，缺失或无法核实的回放不能判为跨客户端一致。

资源池选择已结束的案件回放租约。中心使用当前案件重建签名快照和只读回放请求，核对输入摘要、生命周期、清理结果、预留核秒和回放结果。案件修订变化、保留证据丢失或签名配置不可用时无法完成绑定。手工摘要可记录失败或未知，未绑定案件输入的租约不能登记为通过。绑定仅证明输入与本站案件一致，外部宿主状态和实际清理仍需核验来源。

## 在注册的独立 HTTP 采集器启用本机模型

| 设置 | 示例 | 客户端范围 |
| --- | --- | --- |
| `TRAP_LOCAL_DNS_PORT` | `15353` | Go `net.Resolver` 查询合成 A 记录和不存在的名称 |
| `TRAP_LOCAL_POSTGRES_PORT` | `15432` | `lib/pq v1.12.3` 简单查询固定目录，并检查不支持的查询得到拒绝 |

两项默认均为 0。仅对 `<节点 ID>-http` 独立采集器配置，端口不得与其他配置重复。监听固定在 IPv4 回环地址。启用后重启采集器，两项一起申请端口，绑定失败会释放本轮已打开的端口。原有独立命令仍可单独使用，不上报中心。

HTTP 目录和客户端操作见[协议能力目录](protocol-catalog.zh-CN.md)。Docker、Kubernetes 提供固定 JSON 资源投影，供普通 HTTP 客户端核对名称、版本、容器和期望及就绪副本。共享与桌面目录可沿链接查看内置文件、桌面显示规格和应用列表。未提供 Docker 守护进程、Kubernetes API 服务、SMB 或 RDP 线协议，也不连接宿主资源。

运营报告的「协议状态」显示最近 90 秒节点上报。中心对注册 HTTP 角色协商 `local_models_version=1` 后，节点在 `protocol_health.summary.local_models` 中列出八个有固定名称的模型。DNS 按响应数据包计数，否定应答也算响应。PostgreSQL 仅统计已产生结果或明确拒绝的简单查询。HTTP 仅统计本机命中已知资源的请求，含条件读取。计数随进程重启归零，不保存请求正文，也不会生成访客案件。旧节点缺报时显示未核实。

## 导入已脱敏的第三方观测摘要

在「外部观测」选择格式、核对来源与授权，或为 `sahara siem import` 指定 `--format`。管理员导入 API 沿用 `POST /api/v1/external-observations/import`，增加同名可选查询参数 `format`。留空沿用通用 v1。三种格式均为 Sahara 约定的字段投影，不能直接上传未清理的厂商原始日志。

每批沿用 `schema_version=1`、`source_id`、`authorization_id`、`first_sequence`、`through_sequence` 和 `events`。每条保留稳定的 `event_id` UUID 与递增的 `sequence`，并且只添加表中字段。

| 格式 | 额外字段 | 解释 |
| --- | --- | --- |
| `cowrie-v1` | `timestamp`、`protocol`、`eventid` | RFC 3339 时间，SSH 或 Telnet，`cowrie.login.success` 与 `cowrie.login.failed` 分别表示成功和失败，`cowrie.session.connect` 与 `cowrie.session.closed` 的结果为未知 |
| `tpot-v1` | `@timestamp`、`network.protocol`、`event.outcome` | RFC 3339 时间，点分字段为扁平键，结果限 `success`、`failure`、`denied`、`unknown` |
| `hfish-v1` | `attack_time`、`service_type` | Unix 整秒与服务协议。仅据告警无法确认访问结果，保留未知 |

请在来源侧先做字段筛选。额外字段、重复键、未知协议、错配授权或越界序号会被拒绝。每批最多 4 MiB 和 10,000 条。导入后可按来源与事件 ID 核验规范化摘要、留存状态和缺失序号。回执证明本地接纳，不证明厂商来源身份或现场效果。新协议值会使旧版导入程序无法识别相应记录，回退前请保留相同版本的台账与备份。

## 本地复核记录

Windows amd64、Go 1.27.5、Chrome 159.0.8154.113，使用开发工作树和合成业务。以下测试分别通过。

- `TestIndependentDomainContracts`、`TestSyntheticEnterpriseRelease`、`TestScenarioWorkflowCatalogAndPreview` 核对固定预期、两次发布、历史摘要和权限失配。
- `TestEnterpriseWorkflowRetainsViewsAcrossProtocols`、`TestDeviceHandoffReadOnlyWorkflow` 检查实际业务路径、快照、拒绝、跨日版本、案件证据与回归。五种常规复核在第 20 天投影到同一部署代次的第 62 版、第 81 次修订。
- `TestScenarioReviewBrowser` 在六个模板上分别检查实际页面、历史、JSON 和 320、375、390、768、1366、1440、1920 CSS 像素宽度的溢出。使用桌面浏览器模拟视口。
- `TestManagedLoopbackLifecycle`、`TestNormalModelsLoopback`、`TestLocalResourceContracts`、`TestProtocolHealthRegisteredLoopback`、`TestOpsReportConsole` 核对绑定失败清理、固定资源 ETag 与引用、心跳、指标及运营页。已设置 `SAHARA_TEST_LOCAL_POSTGRES=1`，使用缓存中的独立驱动。
- `TestProjectedObservationReferences` 验证三套已脱敏样例的导入、幂等、缺口、拒绝及精确引用。未使用外部产品实例或真实企业数据。
