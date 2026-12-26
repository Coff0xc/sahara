# 控制端管理与内部 API（当前实现）

本文依据当前 Go 路由与 handler 整理控制端接口，版本基线为 `2.14.0-dev`。路由注册见 internal/control/server.go。额外路由实现在 source_rules.go、ssh_lifecycle.go、operations.go、aidecoy.go、scenario_deployments.go。请求字段和响应语义以当前源码为准，不构成长期兼容承诺。

Schema 12 增加了场景期望部署与节点加载报告表。管理员可以通过 API 按已登记节点分配版本/摘要；管理台“场景部署”页提供只读 desired/reported/applied/lifecycle 状态和刷新。UI 不提供分配、撤销或清理写操作，`verified` 仍不可用。

本文仅涵盖控制端的 /api/v1、/internal/v1、健康检查和指标接口。Agent boundary trial 使用独立服务，见 [试验协议 v1](trial-protocol-v1.md)；原生 MCP 是探针端 /mcp，见 [MCP 文档](mcp.md)；OpenAI-compatible AI decoy 是探针端业务 API，见 [AI 诱饵说明](ai-decoy-v2.4.md)。这些接口不属于本页管理 API。

## 认证与边界

- GET /healthz、GET /readyz 不要求 Bearer。healthz 只表示进程可响应；readyz 还检查 SQLite 查询和状态目录剩余空间。探活成功不证明节点或业务功能已经验证。
- /api/v1 管理接口要求 Authorization: Bearer <TRAP_ADMIN_TOKEN>，但审批端点使用独立 approver token。缺失或错误管理员 token 返回 401 unauthorized 和 WWW-Authenticate: Bearer。应通过 TLS 管理入口或受保护的本机通道访问；部署边界见 [架构说明](architecture.md)。
- /api/v1/approvals 及其子路由使用 TRAP_APPROVER_TOKEN。未配置返回 503 approver_not_configured；普通管理员 Bearer 不能代替审批身份。
- /internal/v1 使用已登记节点的 Bearer token。身份由凭据映射确定，handler 会核对节点所有权。旧式共享 token 仅在显式兼容配置启用时供部分请求使用，生产节点应采用逐节点凭据。不要对浏览器或普通管理员客户端开放内部接口。
- JSON 写请求需要 Content-Type: application/json，拒绝未知字段、重复 key、非法 UTF-8 以及额外尾随 JSON 值。多数管理文档请求上限 16 KiB，节点事件上限 512 KiB；实际大小由 handler 使用的解码器决定。
- 有界并发与限流可能返回 503 concurrency_limit 或 429 rate_limited（带 Retry-After）。统一错误格式为 {"detail":{"code":"..."}}；默认响应带 Cache-Control: no-store。

## 公共探活和管理面

| 方法与路径 | 认证 | 用途 |
|---|---|---|
| GET /healthz | 无 | 进程活性，返回 status=ok。 |
| GET /readyz | 无 | 检查数据库和磁盘余量；失败为 503 storage_unavailable 或 503 disk_pressure。 |
| GET /、GET /assets/... | 静态文件 | 内嵌管理台 HTML/资源，不是数据 API。公网场景可再加外层 HTTPS 门禁。 |
| GET /api/v1/events/siem | 管理员 | 带版本的 ECS 事件增量页。支持稳定游标、脱敏字段及留存缺口。见 [SIEM 导出](siem-export.md)。 |
| GET /metrics | 管理员 | Prometheus 文本指标：留存计数、认证/限流/存储失败、节点在线/待发、SSH 生命周期容量与通知队列等。不是持久审计导出。 |

## 会话、调查与导出

[恢复工单](agent-recovery.md)在 `GET /api/v1/overview` 的 `counters` 中新增 `restore_offered`、`restore_selected`、`restore_previewed`、`restore_write_attempt` 和 `restore_mismatch`。这些键也可用作 `GET /api/v1/sessions` 的 `restore_stage` 参数值，空值表示全部，未知阶段返回 422。按会话计数，允许阶段重叠。筛选与来源、分类和节点条件共同作用于分页之前。包含工单投放的会话在分析中使用规则标识 `behavior-v2+restore-v1`。

内部 `POST /internal/v1/interact` 增加 `restore_tools`、`restore_points`、`restore_preview` 和 `restore_apply` 目标，仅接受已注册节点的 HTTP POST 交互及绑定的密封证据。预览和提交通过可选 `restore` 对象传递 `reference_sha256`，预览还需 `replay_sha256`。阶段结果由中心计算，禁止节点直接指定。

| 方法与路径 | 用途、主要参数与边界 |
|---|---|
| GET /api/v1/overview | 总览、runtime status、模型调用计数。配置状态不等于部署版本确认。 |
| GET /api/v1/sessions | 会话摘要。limit 默认 50，范围 1–200；offset 默认 0，范围 0–10000。可用 classification=unknown|automation|suspected_agent、node_id、source_filter=all|exclude|only 筛选；来源过滤在分页前执行。 |
| GET /api/v1/sessions/{session_id} | 单会话/事件页；after 序号游标默认 0，允许 0–1,000,000,000。 |
| GET /api/v1/sessions/{session_id}/analysis | 规则型调查结果与依据，不直接返回解密证据，不确认 AI 身份。 |
| POST /api/v1/sessions/{session_id}/source-identity | 审计后解密最多八个代表来源地址，并绑定节点、sensor、protocol、event、序号和时间；完整性校验失败整体返回 503 evidence_integrity_failed。 |
| POST /api/v1/sessions/{session_id}/evidence?after=N | 按序号游标获取受控原始证据；审计解密读取。响应按敏感取证材料保护。 |
| POST /api/v1/sessions/{session_id}/report?after=N&through=M | 下载调查包 JSON；包含的受限证据/IOC 可能敏感，需限制存储与传递。 |
| POST /api/v1/sessions/{session_id}/containment | 以 JSON ttl_seconds 下发本探针来源封禁，允许 60–86400 秒；成功只表示中心保存了指令，不表示节点已经执行。 |
| DELETE /api/v1/sessions/{session_id}/containment | 撤销该会话设置的封禁指令；不修改业务网或第三方防火墙。 |
| GET /api/v1/events/{event_id}/chain | 由登录事件查询凭据使用链摘要；无链时 404 event_not_found。 |
| GET /api/v1/events/export?limit=N | 下载脱敏 JSONL，limit 默认 1000、范围 1–10000；导出前记录 events_exported 审计。含 peer_ref 等匿名引用和元数据，不含来源 IP 或解密证据。 |
| GET /api/v1/activity-groups?node_id=...&source_filter=...&limit=N&offset=N | 近 24 小时活动分组；limit 默认 20、范围 1–200；offset 默认 0、范围 0–10000。分组不是人员身份。 |

常见读取示例：

~~~sh
curl --fail --silent --show-error \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  'https://control.example/api/v1/sessions?limit=50&offset=0&source_filter=exclude'

curl --fail --silent --show-error \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  'https://control.example/api/v1/events/export?limit=1000' \
  -o events.jsonl
~~~

将示例 token 替换为安全注入的凭据，不要把真实值写入 shell 历史或普通日志。

## 告警、策略与节点凭据

| 方法与路径 | 用途和写入要求 |
|---|---|
| GET /api/v1/alerts?status=...&source_filter=...&limit=N&offset=N | 告警列表；status 为空或 open|acknowledged|closed。limit 默认 50、1–200；offset 默认 0、0–10000。 |
| PATCH /api/v1/alerts/{alert_id} | 校验后更新告警状态、处理字段等；状态冲突为 409 record_conflict。 |
| GET /api/v1/policy、PUT /api/v1/policy | 读取/更改全局策略。PUT 字段包括 expected_version、mode、challenge_enabled、sample_percent、ttl_seconds 和可选 narrative_profile。mode 为 observe|adaptive|paused；TTL 60–86400 秒、sample 0–100。并发版本不符返回 409 policy_version_conflict。 |
| GET /api/v1/nodes、POST /api/v1/nodes | 列出或注册节点；创建体为 id、label、control_url。成功时一次性返回 provisioning/节点凭据材料，立即安全保存；列表不再返回明文 token。 |
| POST /api/v1/nodes/{node_id}/credentials | JSON body 带 expected_version 轮换节点凭据；成功响应含新的一次性 provisioning 材料。 |
| DELETE /api/v1/nodes/{node_id}/credentials?expected_version=N | 版本匹配时撤销节点凭据。 |
| POST /api/v1/nodes/{node_id}/evidence-key | JSON body 带 expected_version 轮换节点证据密钥。历史 key 保留有界，满额返回 409 evidence_key_history_full。 |
| GET /api/v1/nodes/{node_id}/policy、PUT /api/v1/nodes/{node_id}/policy、DELETE /api/v1/nodes/{node_id}/policy?expected_version=N | 读取、覆盖或重置节点策略。PUT 使用与全局策略相同结构及版本 CAS；DELETE 恢复继承并需要版本。 |
| PUT /api/v1/scenarios/{scenario_id}/nodes/{node_id}/deployment | 管理员指定期望场景 revision 与完整 bundle SHA-256，body 为 `revision`、`sha256`、`expected_version`。首次创建版本为 0；更新需提交当前 assignment version 且场景 revision 默认严格增加。已发布的工作流可传 `rollback:true` 显式切回更早的已发布版本。更新会清除旧的 applied 报告；冲突返回 409。hash 可从 `sahara scenario-verify --bundle BUNDLE --gateway GATEWAY` 的 `bundle_sha256` 字段取得。 |
| POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/revoke | 管理员以 `expected_version` CAS 撤回当前 assignment。成功后清除中心的 applied 报告并拒绝该 assignment 的后续加载报告；这只是中心 assignment 状态变更，不会在节点上禁用凭据、撤销 key、停止 listener 或删除文件。 |
| POST /api/v1/scenarios/{scenario_id}/nodes/{node_id}/cleanup | 管理员以当前 version 请求清理，只有 revoked 状态可进入 `cleanup_requested`。节点在操作员本地移除对应场景后，以 Bearer 身份调用 `/internal/v1/scenario/cleanup-report`，提交 `scenario_id`、精确 revision 和 `removed:true`；这是节点自报告，不是文件系统证明。 |
| GET /api/v1/scenario-deployments?scenario_id=... | 管理员读取全部 assignment，或按场景筛选。返回 desired、latest reported、applied revision/hash/time 与 assignment version。`applied=true` 表示已登记节点持有的 Bearer 凭据提交了与当前 desired 完全相同的 revision/hash；这是节点认证的自报告，不是远程证明。响应固定给出 `verification_available=false`，当前不报告 `health` 或 `verified`。 |
| POST /internal/v1/scenario/report | 节点定期提交 `scenario_id`、`revision`、`sha256`。已发布工作流还须匹配 `workflow_sha256`。已撤销或清理的版本拒绝加载报告。服务端从该请求已认证的 Bearer token 取得 node ID；请求体不能提供 node ID。没有该场景 assignment 时返回 `assigned=false`，不影响普通策略和 outbox 同步。较低 revision 或同 revision、与已记录摘要冲突的延迟消息返回 409，不能回退已 applied 状态；先前记录为 mismatch 时，后续报告期望摘要可以纠正它。 |
| POST /internal/v1/scenario/cleanup-report | 只接受已认证节点；仅在管理员先发 cleanup 请求后、revision 与 desired 完全一致且 body 明确带 `removed:true` 时确认清理。重复、错版本、`removed:false` 或未请求的清理报告返回 409。 |

该切片只跟踪节点已经本地加载的完整 bundle；管理员仍需按现有部署方式将配置文件分发到 HTTP/SSH/public-AI 对应节点。撤回只改变中心 assignment 状态，不会撤销节点凭据、禁用 key、停止 listener 或自动删除配置。清理要求由管理员显式发起，再由节点在操作员移除文件后自报告 `removed:true`。清理完成后，管理员可分配新的工作流。系统不自动执行失败回滚、不检查节点 listener health，也不完成 SSH→Web→AI 路径测试。`verified` 必须等路径产生的事件 ID 与 assignment/revision 绑定后才能实现；当前所有返回对象中 `verified=false`。`aidecoy` 单独进程只持 gateway hash 配置，没有这个节点 bundle 报告。

策略更新的 body 字段示例，expected_version 必须替换为刚读出的版本：

~~~sh
curl --fail-with-body -X PUT 'https://control.example/api/v1/policy' \
  -H 'Authorization: Bearer ADMIN_TOKEN' \
  -H 'Content-Type: application/json' \
  --data '{"expected_version":7,"mode":"observe","challenge_enabled":false,"sample_percent":100,"ttl_seconds":3600}'
~~~

使用 GET 读取当前版本后再更新。收到 409 时重新读取、检查并发修改，再决定是否提交，不能盲目重放旧写请求。节点创建和凭据轮换的明文材料只应经 TLS 交付并写入受限文件。

## Gateway 和来源规则

| 方法与路径 | 用途、主要参数和边界 |
|---|---|
| GET /api/v1/gateway/rules、POST /api/v1/gateway/rules、DELETE /api/v1/gateway/rules/{id} | 管理网关规则；保存体含规则字段与 expected_updated，版本冲突返回 409 version_conflict。删除不存在项返回 404。 |
| GET /api/v1/gateway/decisions?limit=N | 最近决策，limit 默认 200、范围 1–1000；没有 offset 游标。 |
| GET /api/v1/source-rules?status=active|all&limit=N&offset=N | 来源规则列表，limit 默认 50、范围 1–200；offset 默认 0、范围 0–10000。 |
| GET /api/v1/sessions/{session_id}/source-rules | 单会话来源规则状态、抑制状态和未知来源事件数。 |
| PUT /api/v1/sessions/{session_id}/source-rules/{source_ref} | 为在会话中已观察来源创建/更新规则；JSON 提供 reason、ttl_seconds、expected_version。 |
| DELETE /api/v1/source-rules/{source_ref}?expected_version=N | 撤销指定版本并保留历史；未观察来源或 CAS 冲突为 409 source_not_observed/source_rule_version_conflict。 |

来源过滤只改变列表显示，不停止采集、告警、通知或证据保留。来源读取和封禁语义见 [来源调查与封禁](source-investigation.md)。

## SSH、Agent 与 AI-decoy 运营视图

| 方法与路径 | 用途、主要参数和边界 |
|---|---|
| GET /api/v1/ssh-connections?node_id=...&source_filter=...&limit=N&offset=N | SSH lifecycle 列表；limit 默认 50、范围 1–200；offset 默认 0、范围 0–10000。 |
| POST /api/v1/ssh-connections/{connection_id}/evidence | 审计并解密连接阶段证据，校验 event/节点/sensor/protocol/来源绑定；完整性错误为 503 evidence_integrity_failed。 |
| GET /api/v1/agent-baselines、PUT /api/v1/agent-baselines/{agent_id}、PUT /api/v1/agent-baselines/refs/{agent_ref} | 列出或更新节点 Agent 基线；body 含 node_id、基线限制字段和 expected_version。冲突为 409 agent_baseline_conflict。 |
| GET /api/v1/agent-events?node_id=...&decision=...&limit=N&offset=N | Agent 动作评估列表；decision 为 observed|review|contain_recommended；limit 默认 50、1–200；offset 默认 0、0–100000。 |
| POST /api/v1/agent-events/{event_id}/evidence | 审计后解密并返回绑定校验的 Agent 观测。 |
| GET /api/v1/ai-decoy | AI-decoy 配置状态、容量警告与最近最多 100 条脱敏事件；脱敏列表省去来源 IP、摘录和 User-Agent。deployment_confirmation 固定为 unknown。 |
| POST /api/v1/ai-decoy/events/{event_id}/evidence | 审计后读取单条 AI-decoy 原始 journal 事件。 |

以上 Agent/AI 路由是控制端运营视图。Agent 试验服务另有自己的 /v1 协议，AI-decoy 的 /v1/chat/completions 是探针业务仿真接口，二者不由这里的控制 API 代替。

## 诱饵、通知和审计

| 方法与路径 | 认证 | 用途 |
|---|---|---|
| GET /api/v1/decoys、POST /api/v1/decoys | 管理员 | 列出/创建诱饵；创建体为受校验 DecoyInput，需绑定已注册节点。 |
| POST /api/v1/decoys/{id}/{action}（action=rotate 或 revoke）、DELETE /api/v1/decoys/{id} | 管理员 | 生命周期变更；JSON body 要有当前 expected_version。 |
| GET /api/v1/decoys/{id}/hits、PUT /api/v1/decoy-hits/{id} | 管理员 | 查询命中，并将 disposition 标记为 benign、malicious 或 unknown。 |
| PUT /api/v1/decoys/{id}/publication | 管理员 | body 含 discoverable 布尔值和 expected_version。 |
| GET /api/v1/connectors、PUT /api/v1/connectors/{id}、POST /api/v1/connectors/{id}/revoke | 管理员 | 查看/保存/撤销通知连接器；受输入校验与允许 CIDR 策略限制。 |
| GET /api/v1/deliveries、POST /api/v1/deliveries/{id}/{action}（action=replay 或 cancel） | 管理员 | 查看队列、聚合事件数 `event_count`、统计、重放或取消。写调用成功不表示目标系统已经接收。 |
| GET /api/v1/approvals、POST /api/v1/approvals/connectors/{id}/{action}（action=approve 或 reject） | 审批 token | 查询待审批并批准/拒绝连接器操作。 |
| POST /api/v1/approvals/deliveries/{id}/{action}（action=replay 或 reject） | 审批 token | 批准/拒绝通知重放。 |
| GET /api/v1/audit | 管理员 | 校验 HMAC 审计链并返回审计条目；属于敏感元数据读取。 |

decoys、connectors、deliveries 当前没有统一 limit/offset 参数，不能假定支持分页。运营容量错误可能为 503 operation_capacity，状态冲突为 409 operation_conflict。连接器保存时要求 HTTPS URL 和 32–256 字符 secret；连接器目标受 DNS/IP allow policy 限制，保存后进入待审批状态。通知相关能力边界见 [产品能力说明](product-capabilities.md)。告警通知的容量、去重及失败恢复见 [SIEM 与通知运维](siem-export.md)。

## 节点内部 API

下列端点供受管节点与中心通信，均要求节点 Bearer 和节点级限流。节点身份来自凭据映射，不由 body 任意声明。

| 方法与路径 | 方向与用途 |
|---|---|
| POST /internal/v1/interact | 节点上报 HTTP/SSH 观测和加密证据；事件体上限 512 KiB。事件 ID 用于幂等重试。 |
| POST /internal/v1/heartbeat | 节点上报运行心跳/指标并更新在线快照。 |
| GET /internal/v1/policy | 节点拉取自身有效策略。 |
| GET /internal/v1/directives | 节点拉取作用于自身的处置指令。 |
| POST /internal/v1/agent-actions | 登记节点报告 Agent 动作并取得受限仿真回复/风险判断；legacy token 返回 403 registered_node_required。 |
| POST /internal/v1/delivery | 节点回报通知交付状态，只允许回报属于该节点的任务。 |

错误包括 401 unauthorized、403 node_identity_mismatch/registered_node_required、409 资源或事件冲突、422 validation_failed、429 rate_limited、503 capacity_reached/storage_unavailable。429/503 不应直接被解释成事件未接纳；调用方要按事件 ID 和对应重试契约处理。

## 分页、并发和错误

多数列表用 limit + offset，参数范围按上述每条路由分别校验；范围错误返回 422 validation_failed。会话事件用 after 序号游标，不是普通 offset，也不代表固定快照。Gateway decisions 只读最近 N 条。分页响应一般返回 items 和实际 limit/offset。来源过滤已注明在分页前执行的路由除外，不要自行假设过滤顺序。

CAS 字段因资源而异：策略、节点凭据/密钥、诱饵、Agent baseline 和 source rule 使用 expected_version（有些撤销路由放在 query）；gateway rule 使用 expected_updated。告警和通知动作有自己的状态机，不能假定接受通用版本字段。冲突后重新 GET 和审核状态，不自动盲重试。

常见错误码有 401 unauthorized、404 *_not_found、409 *_conflict、422 validation_failed、429 rate_limited、503 storage_unavailable 和 503 concurrency_limit。证据验证错误 503 evidence_integrity_failed 表示无法安全提供证据，不表示无证据。错误响应使用 detail.code；不要把敏感响应体写入常规日志。

## 敏感数据处理

- 普通列表、overview、activity groups 和 /events/export 使用匿名来源引用或汇总；事件 JSONL 导出会写审计记录。
- /sessions/{id}/source-identity、/sessions/{id}/evidence、/sessions/{id}/report、SSH/Agent/AI-decoy evidence 属高敏感读取面，会进行解密、归属/完整性校验，部分还明确写审计。不要将来源 IP、原始证据、调查包或 provisioning 输出写入公共日志、工单或无访问控制的对象存储。
- 解密依赖节点证据密钥和中心审计密钥。不要手工改库以绕过密钥、归属或完整性检查。
- 导出文件即使不含 IP，也可能含攻击者输入摘要、时间、资源引用或 IOC；按调查材料授权访问并设定保留期。

进一步语义见 [架构边界](architecture.md)、[来源调查](source-investigation.md)、[SSH 连接记录](capture-completion.md)、[产品能力边界](product-capabilities.md) 和 [Agent 边界试验](agent-boundary-trials.md)。

### 权限风险

v2.12.0 开发版在会话分析、调查包、事件导出和告警列表中提供 `permission_risk`。新告警通知附带同一判定。版本 `permission-risk-v1` 记录等级、处置优先级、原因、证据事件及可核实的操作结果。只有中心确认的越权写入拒绝且业务状态未改变才进入高优先级。诊断回执和只读完成保留行为证据，匿名操作者保持未知。旧字段 `classification` 和告警 `severity` 继续用于兼容查询，缺少新版判定的旧告警显示历史来源。

数据库升级到 schema 14，增加事件与告警判定表。升级前应备份数据和保留审计配置，回退须恢复升级前备份。

### Workflow investigation workspace

`GET /api/v1/workflow-timeline` requires the center administrator token. The response contains up to 20 task summaries, the retained scenario versions and `has_more`. The optional `offset`, `stage`, `risk`, `version` and `gap` filters run before pagination. Stages include `selection`, `revision`, `issuance`, `redemption`, `receipt` and `denial`. Risk levels are `low`, `medium`, `high` and `unknown`. The gap filter accepts `any`, `none`, `retention_gap`, `origin_unavailable` and `retained_destination_missing`.

`GET /api/v1/sessions/{id}/analysis` provides retained task events, event and session identifiers, sensor identity, permission-risk rule version and scenario version where available. A verified edge requires retained issuance and redemption records. A shared-source session appears as a weak association and never supplies an upstream event. The signed investigation report preserves this provenance and rule version. The workspace downloads the original signed response only while the originating view remains active. Verify the report with `sahara verify-report` and the original center audit configuration.

The current development branch uses schema 22. It reconciles two earlier schema 19 layouts and retains event-level credential links, workflow summary revisions, signed cases and optional control replica pairing. Schema 17 introduces the retained ECS sequence and schema 18 adds notification grouping, rate accounting and delivery measurements. For the tested return to schema 15, use the [verified terminal export](recovery-operations.md) after quiescing all writers. The v2.14 milestone introduced schema 16 and retained risk-assessment coverage under `overview.coverage`. The v2.13 development build advances the database to schema 15 for immutable workflow releases. Use the matching version to open an upgraded database. Scenario rollback changes the assigned revision and is separate from database restore.

## 凭据调查与记录状态

管理员使用 `GET /api/v1/events/{event_id}/chain`。默认选取该事件实际提交的凭据，其次按凭据 ID 选择生成的材料。`root_bindings` 列出根事件关联的凭据、投放点、角色和密钥方案。用 `?credential_id=...` 查询同一根事件的其他材料。选择未绑定的凭据返回 404。事件列表只包含直接证据，同会话背景通过原会话接口单独查阅。

| 字段 | 判读 |
|---|---|
| `events[].relation` | `presented` 为提交凭据，`generated` 为生成材料，`presented_and_generated` 同时发生，`unbound` 缺乏事件级关联。生成不证明网络写出、访客读取或验证通过。 |
| `gaps` | `event_binding_unavailable` 表示缺事件级证据，`different_binding` 表示存在不同的键、投放点或方案，`per_node_fallback` 限制到已注册节点或未注册探针，`retention_gap` 表示同一凭据有记录被清理。 |
| `complete` | 表示所选关联未发现已知缺口。不能推断用户身份或全部采集成功。密钥轮换造成的异键关联保持分离。 |

升级中心后再启用发送 `disclosures` 的节点。历史会话首键仅供兼容，不用于追溯。没有事件键的旧事件只返回自身。清理事件时一并删除其关系，最后一条关系清除后删除缺口标记。

`publicai` 成功返回模型列表、聊天、Responses 或 SSE 前，必须已持久入队。容量耗尽返回 503 和 `recording_capacity_reached`，封装或存储失败返回 503 和 `recording_unavailable`，两者都带 `Retry-After`。此时退回推理日配额，保留每分钟限流。鉴权、格式或配额错误仍按原 4xx 语义拒绝，记录失败计入相应统计。断连与中心 429/503 下已持久入队的请求可以继续成功，后续按原 ID 补传。

回环 `GET /_publicai/recording` 仅返回当前进程在响应时的累计分类。`queued` 记录当时仅本地确认的次数，`confirmed` 记录已收到中心确认的次数，`capacity_refused` 和 `recording_failed` 记录未持久化的两类失败。补传不回写历史分类。队列深度单独查询。反向代理应显式禁止外部访问该路径。
