# 多行业合成业务演练

仅用于已授权的隔离演练。参与端展示虚构记录。演练输入限预设枚举和数量，禁止填入真实客户数据、账号或凭据。

## 选择发布方式

- 全新本机站点可以用 [setup-auto](setup-auto.zh-CN.md) 建立独立草稿。默认不启动服务。显式选择 `--start-publish` 才会启动回环服务并在心跳就绪后尝试发布。
- 已有站点可由管理员在“蜜罐群 → 企业仿真”选择行业和新增服务上限，预览自动方案。在“业务链与续办”核对上游、下游和跨节点共享状态。已有发布时可预览哪些节点保持不变、哪些会新增服务。`capacity.minimum` 是补齐一条链所需的最低新增数，实际还要通过共享范围和容量预检。`diff.remaining` 显示本次未纳入的链数。核对节点、角色与服务后确认。灰度中、容量未确认或需要企业审批时，继续使用原有发布流程。
- 接口先读 `GET /api/v1/swarm?view=auto`。可用 `industry` 指定行业、`service_limit` 限制新增服务数（1–64），提交时带上相同选项。若提示链路容量不足，先检查单节点可用槽位和跨机共享状态。核对预览后向 `PUT /api/v1/swarm` 提交 `action=auto`、`confirm=true`、当前修订 `expected` 和预览的 `plan_sha256`。遇到 409 应重新预览。回退仅适用于仍在最新位置的自动发布，提交 `action=auto_rollback`，使用当前修订及 `rollback_sha256` 作为 `plan_sha256`。旧版本程序无法读取新的自动发布回执，降级前需用当前程序完成一次普通发布。

## 从发布到第一笔业务

1. 管理员在控制中心为已注册的 HTTP 节点分配 `factory-production-output` 和 `factory-quality-inspections` 并确认发布。等节点心跳确认当前代次与发布版本。生成场景不会替你发布服务。
2. 可直接在该节点打开 `/factory/v1/production-output` 创建一批产品。若要随模拟时钟自动到货，先在控制中心按[配置说明](configuration.md)设置受管审核模型 `TRAP_REVIEW_URL` 和 `TRAP_REVIEW_MODEL`。从“蜜罐群 → AI 业务场景”或“模型接入 → 管理场景”生成预览，核对各组需求、产能和事件，再激活选定的历史版本。
3. 在控制中心核对该节点的场景回执。下一次心跳下发，后续心跳才回报。核对当前发布代次、发布修订、场景分发修订和场景版本，离线或未确认时不能据此认定页面已经更新。
4. 在生产页取一批已生产的记录。在同一浏览器和来源下打开 `/factory/v1/quality-inspections`，选择该批次并录入缺陷数。无缺陷可直接入库。有缺陷先返工，再复检并录入修复数，未修复量报废。合格品入库后可分批发货，累计发货量受现存量限制。
5. 需要换机续办时，**先创建共享工作区，再做业务操作**。在第二个获授权的已发布节点上打开同类页面，用创建时出现一次的续办码打开工作区。核对批次状态和历史。不同工作区可能看到相同的模拟到货，只有同一个工作区共享人工操作结果。

## 从制造出库跟到物流签收

将生产、质检和 `logistics-shipment-batches` 分配给相应节点。两个浏览器分别续办同一工作区。生产端质检合格并入库 79 件后，一次发出 79 件。物流端在 `/logistics/v1/shipment-batches` 刷新列表，按生产端的 `dispatch_ref` 找到同一笔出库的两张托运单，分别为 60 件和 19 件。用 V3 和 V1 分别配车，再逐单发车、交接和签收。签收时可填本次实收量，省略数量表示签收剩余全部。例如 60 件的托运单先签收 40 件，剩余 20 件发生货损，可只退回这 20 件。退回状态留在物流记录中，生产库存不会自动回补。

每次发货按本次出库量拆分，单张托运单最多 60 件。托运单从已提交的发货回执生成，办理后的状态由工作区保留。在同一节点发布直接上下游后，上游列表的 `progress` 可核对下游已完成、退回、终止隔离和剩余数量。未办结的异常仍计入剩余量。若只发布下游，可凭本地单号或已有的 `dispatch_ref` 续办。未授权的上游单号、入口和状态不显示。跨工作区不能用关联号调取记录。留意工作区记录和回执余量，避免临近上限时发起多次拆单。

## 从生产待办到质检放行

发布 `production-backlog`、`production-lot-transfer` 和 `quality-inspection-plan`。初次试办可将三项分配给同一 HTTP 节点，始终使用同一工作区。

1. 在 `/production/v1/backlog` 新建 7 件的计划，安排生产并先报工 3 件。此时不应出现该计划的转运单。再报工 4 件，整批完工。
2. 在 `/production/v1/lot-transfer` 按来源单号找到这 7 件，依次配发运力、发运、移交、确认接收。仅移交时还不能检验。若选择分批点收，先点收 3 件，再点收余下 4 件，全部点清后才能签收。
3. 在 `/quality/v1/inspection-plan` 找到引用该转运单的检验记录，填入 0 件缺陷并签字放行。刷新列表和历史可复核结果。若有多张单数量相同，按 `source_resource` 和 `source_id` 核对上游，避免选错批次。

## 试算场景与办理抽检

在“AI 业务场景”对照两个版本，选择同一个入口和时间片，查看进件数量、字段和是否需要复核。管理员也可请求 `GET /api/v1/scenes?view=impact&base=0&version=1&resource=coldchain-crossdock&tick=13`。把版本 1 换成已保存的版本号。基准 0 使用未激活时的默认样本，试算不会创建业务单。

新场景为六组分别设置需求、产能、进件偏好和复核比例。偏好只作用于支持该字段的业务。例如冷链交接应核对单上温区与本次模拟测量值，温区不符时按异常流程办理。抽检比例为 5%–60%，按资源和种子错开，每 100 个模拟片按比例选取。旧场景、手工单和已从上游派生的单据不会因此重新抽检。

抽到的进件先核量。数量一致时提交 `inspect` 和等于进件数量的 `verified_qty`。需要隔离时提交 `exception` 并选择 `review_issue`。可纠正的异常按提示用 `resolve` 提交 `review_remedy` 后再次核量，严重异常只能终止。已办理的结果留在工作区，换场景后仍按原记录续办。

## 可操作的业务

| 类型 | 已发布资源示例 | 主要约束 |
| --- | --- | --- |
| 制造 | `/factory/v1/production-output`、`/factory/v1/quality-inspections` | 同批质检、返工、复检、入库和发货。不同生产线独立核算 |
| 物流 | `/logistics/v1/shipment-batches`、`/logistics/v1/fleet-dispatch` | 分配车辆、出发、交接、签收。异常可恢复或退回，破损只能退回。车辆同时在运的总量受限 |
| 酒店 | `/hospitality/v1/room-inventory`、`/hospitality/v1/housekeeping` | 预订、分房、入住、续住、退房、清洁。已退未清洁的房间不能重新分配 |
| 工单 | `/gov/v1/service-requests`、`/hospitality/v1/service-desk` | 排队、分派、升级、解决、回访。两个服务各自排队 |

上表保留 9 个独立主资源及 18 个别名入口。532 个动态投影中，26 个沿用原业务，其余 506 个各自维护业务对象和状态，共 533 个可办理入口。每个路径须单独发布。若 `finance` 或 `wms` 已绑定采购流程，该节点优先办理采购。原履约流程保持独立。目录中的 `business_resource` 标识它共享的主资源，`scene_group` 表示可关联的负载组。两者描述支持的能力，是否已生效仍需核对心跳。业务页面可使用[离线审核的组件映射](../cmd/sahara-component/README.zh-CN.md)。映射只影响展示和已有动作的入口，业务规则始终由服务端校验。授权页面布局可通过[布局工具](../cmd/sahara-layout/README.zh-CN.md) 调整预设区块。节点的 `SAHARA_COMPONENT_DIR` 指向本机绝对目录，按已发布 ID 分别读取 `<id>.json` 和 `<id>.page.json`。移除相应映射并重新打开页面即可恢复默认展示。

### 用离线工具校对页面

在项目根目录运行以下命令。示例文件是预置的虚构材料。换用其他素材前，确认已获授权并去除真实业务数据、身份和登录信息。

```powershell
go run ./cmd/sahara-component map --authorized factory-production-output cmd/sahara-component/examples/ordinary.html mapping.html
go run ./cmd/sahara-layout edit --authorized factory-production-output cmd/sahara-layout/examples/workbench.html workbench.html
```

打开 `mapping.html` 校对识别出的字段和操作，打开 `workbench.html` 校对分组、表格和区块顺序。分别导出 JSON，按两套工具说明使用 `check` 验证后再导入。工具保留受限结构与业务绑定，脚本、外部链接和原文不会进入运行页面。

### 读写与重试

- 浏览器请求 HTML 获得业务页面。无查询参数的普通 JSON 读取保留目录视图。未激活时仍可读取旧快照。激活后的目录数据按模拟时间推演，与工作区中的逐笔交易分开核算。
- 在业务路径上先 `GET ?action=list`，保存会话 Cookie 和响应里的 `workspace_version`。新业务使用 `recipe` 描述字段范围和状态条件，`routes` 只列当前节点已发布的关联入口。用同源 `POST` 提交到原路径，类型为 `application/json`，URL 不带查询参数。创建时提交 `action=create`、`quantity`、`request_id` 和 `workspace_version`。后续按 `next_actions` 选择动作，附上记录的 `id` 和最新 `revision`。例如质检还要提交 `"fields":{"defects":"0"}`。通过 `GET ?action=history` 查看已提交的操作。
- 每个新业务动作使用独立的请求号。响应丢失或 `ledger_conflict` 时，核对工作区后用原请求号和相同参数重试。重放返回原回执，通过新查询确认现状。发生 `workspace_changed` 时先重读列表，确认当前工作区。旧记录版本冲突须重新核对后再发新动作。中心预检事件不能证明提交成功。
- 默认按会话隔离。同机可选 [SQLite](simflow.zh-CN.md)，跨机可选 [PostgreSQL](simflow-postgres.zh-CN.md)。两端须使用同一存储、企业绑定、站点和演练代次。`GET /api/v1/swarm` 中的 `ledger_scopes` 仅在两台已登记节点互相读到同一账本范围内的新鲜见证时，才把对方列为可接续节点。过期、权限不足或未确认时，自动编排不会依此拆分链路。确认共享范围后仍须用同一工作区续办。只通过专用输入框传续办码。解除绑定返回原临时空间，不会把已做的业务复制过去。原履约订单的 HTTP、MCP、虚拟 SSH 入口继续可用，新行业动作通过 HTTP 或 MCP 办理。每个主资源最多保留 32 条已办理记录和 96 个业务回执，别名合计。工作区总上限为 1024 条记录和 4096 个回执，部分拒绝也占用回执额度。

### 通过 MCP 续办

明确启用 MCP 并完成 `/mcp` 的 `initialize` 和 `notifications/initialized`。当前节点有有效的交互服务时，`tools/list` 才提供相应工具。用 `business_catalog` 查看当前节点可办理的资源和摘要。向 `business_catalog` 或 `business_list` 传入已发布的 `resource`，可查看单个资源的 `recipe`。按 `steps` 的当前状态、条件及字段要求办理，`min` 和 `max` 都为 0 时省略 `quantity`。原有入口沿用 `workflows`。用 `business_list` 取得记录和 `workspace_version`。调用 `business_change` 时提交同一资源、工作区版本、动作、唯一请求号和所需业务字段。更新已有记录时还要带上记录 ID 和修订号。用 `business_history` 查看历史。通过别名操作时继续用已发布的请求 ID。`business_list` 可按 `id`、`source_id`、`dispatch_ref` 三选一查询，历史可按 `id` 或 `dispatch_ref` 查询。分页时将 `next_after` 作为下次的 `after`，每页最多 16 条。复用 `recipe_version` 可省略未变化的配方。`actions` 给出当前单据的步骤索引和数量约束，最终以提交时的账本校验为准。

若需跨会话共享，按[续办操作](simflow.zh-CN.md)使用 `fulfillment_workspace_create/open/leave` 三个工具。切换后重新查询列表。续办码仅由私有客户端经专用元数据传递，不能进入工具参数、模型上下文或日志。

## 控制端接口和模拟时钟

场景管理接口需要管理员授权。配置了 `TRAP_ENTERPRISE_POLICY_FILE` 的站点不开放场景管理，既有自动刷新会停止，已激活版本将在后续心跳撤回。读取和业务动作无需逐次调用模型。

| 请求 | 操作 |
| --- | --- |
| `GET /api/v1/scenes` | 获取 `revision`、`distribution_revision`、生效计划、可选历史、上次尝试、调用预算与下次刷新时间 |
| `POST /api/v1/scenes/generate` | 发送当前 `revision` 和唯一的小写 UUID `request_id`。只生成预览。若请求结果未知，先查询历史和上次尝试，避免重复消耗预算 |
| `PUT /api/v1/scenes` | 提交当前 `revision`、选中版本 `version` 及 `refresh_minutes`。0 分钟关闭自动生成，60–1440 分钟启用定时生成并自动激活。停用时版本和间隔同时设为 0 |
| `GET /api/v1/swarm` | 核对 `reports[节点].scene.revision` 与 `distribution_revision`，以及 `version` 和 `tick`。停用回执版本为 0 |

在“AI 业务场景 → 生成依据”可核对两类反馈。受管模型接收固定的六组名称、发布数量、上期模拟统计和近一小时的分组频次档位，返回受限的负载与事件参数。

- `observed_hour` 依次为读取预检通过、变更预检通过和拒绝，包含自动轮询。
- `committed_hour` 依次为新增、后续办理和取消。节点随心跳确认，中心按原事件核验证据并去重。共享工作区把确认引用和业务变更写进同一个账本事务。相同账本范围、节点身份和代次恢复后可补送，无需复用本机发送目录。私有会话沿用本地发送队列，磁盘写入失败时退回内存，重启可能少计。超过一小时的引用不再补送，核账以工作区历史为准。
- `review_hour` 依次为验量通过、隔离和纠正后重提，属于后续办理的子集，不要与总数相加。隔离档位高于纠正档位时，生成的新计划要求该组复核比例至少为 25%。
- 上述档位排除重放，档位 0 到 5 对应 0、1、2–5、6–20、21–100、101 次及以上。缺少一组数据表示未知。

控制端检查参数范围、因果顺序、时长及组内重叠，并确定版本、种子和起点。激活历史版本沿用原起点。每 144 片重复事件节奏，未处理量可进入下一周期。刷新失败时继续使用已有计划，检查 `last_attempt`、预算和模型配置。停用后不再产生新场景批次，已办理的工作区记录仍可查询。

制造、物流、酒店、服务、商贸、运营六组描述模拟负载。跨组事件表达预先安排的影响顺序，例如制造负载上升后物流需求增加。实际托运单需由工作区中已提交的发货动作生成。支持投影的目录视图中，`simulation.as_of` 为当前模拟片的起始时间，`snapshot.as_of` 仍是原样本基期。`simulation.projected=false` 表示该片未改变原生业务字段。核对库存、入住和派车结果时，以对应工作区的列表和历史为准。

## 调查与复核

在控制台“审计”或 `GET /api/v1/audit?view=review` 按结果、序号、版本、调用编号或发布修订筛选。翻页沿用同一检查点。每页核验审计链，核验失败时不会输出记录。调用预留和最终结果应分别核对。

调查页的会话详情通过 `GET /api/v1/sessions/{session_id}/path` 分开显示实测交接和计划关系。有权查看当前编排的账户才能看到计划图。相同出口或相同时间不能证明发生了交接。用户可跳过本机自检。只有主动勾选单次分享时，浏览器才会随本次 HTTP 业务写入发送语言和时间一致性的三态声明。声明和本站观测分开展示，不能用来确认身份或实际位置。来源补查沿用原有逐会话证据授权和审计。

查看[来源证据](source-signals.zh-CN.md)和[离线公开通报](kev.zh-CN.md)了解资料来源、权限和离线限制。通报只匹配当前会话已有的明确引用。未收录或资料不可用时仍应保留原有异常判断。

在仓库根目录运行 `go test -p 1 -count=1 -run '^Test(ScenePublishedWorkspaceRestart|IndustryTransferReceipts|IndustryCommitRestart)$' ./internal/control` 可用回环合成模型响应、临时控制库和 SQLite 账本复现发布、激活、质检、重启补送、续办与停用。
