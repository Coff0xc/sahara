# 指标字典（阶段 0 交付）

生成日期：2026-11-30。依据：本轮阅读并修改的 Go 源码与 `go test ./...`（go1.27.4 windows/amd64，退出码 0）。
本文件只描述**代码现在怎么写、分母是什么**。任何生产读数必须另行标注时间与来源；本文件不提供生产数字。

## 1. 诱饵命中（`internal/store/decoys.go`）

| 字段 | 真实含义 | 分母 | 不能拿来做结论 |
|---|---|---|---|
| `hits` | `/lures/<id>` 被访问的次数，含旧代、撤销后、删除后 | 无分母，是计数 | 不等于被读取，不等于有人看过正文 |
| `resolved_hits` | 命中时内容成功生成并返回 200 的次数 | `hits` 的子集 | **不证明送达**；现在另有 `delivery_state` |
| `metadata_hits` | HEAD 请求命中的次数 | `hits` 的子集 | 不证明读到正文 |
| `unavailable_hits` | 命中但诱饵不可用 | `hits` 的子集 | — |
| `suppressed_hits` | 命中但策略暂停，返回 503 | `hits` 的子集 | — |
| `unknown_outcome_hits` | 命中但无 outcome 记录（含历史数据） | `hits` 的子集 | 不能当作失败 |
| `delivery_generated` | 内容已生成（`delivery_state=generated`） | 有 outcome 的命中 | 生成≠写入网卡 |
| `delivery_written` | 传感器写响应字节无错误（`write_succeeded`） | 有 outcome 的命中 | **写入成功≠客户端读取**；控制面不可达时回执会丢 |
| `discovery_links` | 生成的发现链引用数 | 计数 | 不等于被点击 |
| `benign_hits` / `malicious_hits` / `unknown_hits` | 人工分类结果 | 全部 `hits` | 未分类占多数时不能算比例 |
| `classified_hits` | `benign_hits + malicious_hits` | — | — |
| `normal_touch_ratio` | `benign_hits / classified_hits` | **只**在已人工分类的命中间 | **不是** false-positive rate；FP/(FP+TN) 需要同来源的“未命中访问”做分母，本库不保留 |

`normal_touch_ratio` 原名 `false_positive_rate`，2026-11-30 改名。改名原因：旧名会被读成“全部访问里的误报率”，但代码分母只有已分类命中。

### 真正的 FP/(FP+TN) 需要什么

1. 同一时间窗内所有访问（含未命中诱饵的访问）作为总体；
2. 对总体抽样并人工判定“正常/恶意”；
3. FP = 正常访问被判为命中事件的那部分。

第 1 步当前无法从 `decoys` 表得到，因为未命中访问只存在于 `events`，且没有与诱饵命中做同一总体抽样。因此现阶段只能报 `normal_touch_ratio`，不能报误报率。

## 2. 送达状态机（`decoy_hit_outcomes.delivery_state`）

| 状态 | 写入者 | 含义 |
|---|---|---|
| `generated` | 中心引擎（`engine.go`） | 内容生成成功 |
| `write_attempted` | 预留，当前无写入者 | 写入开始 |
| `write_succeeded` | 节点（`/internal/v1/delivery`） | 节点写完响应字节且无错误 |
| `unknown` | 默认 / 旧数据 | 无法证明 |

状态单向推进。节点可从 `generated` 直接上报 `write_succeeded`，也可先记录 `write_attempted`。不允许回退或重复计数。节点只能上报自己节点名下命中的事件。回执是尽力而为：控制面不可用时丢失，不影响响应。

## 3. 会话与关联（`sessions`）

| 字段 | 含义 | 边界 |
|---|---|---|
| `session_key` | 节点计算的会话键 | 见下 |
| `correlation_key` | 主关联键：`HMAC(TRAP_CORRELATION_KEY, "credential:<id>")` 前 32 位 | 为空表示没有 token 链；不会用 IP 伪造 |
| `peer_ref` | 来源 IP 的 HMAC | 辅助信号 |
| `steps` / `score` | 会话内事件数 / 规则分 | 分不是校准概率 |
| `unattributed_login` 信号 | 登录成功但未匹配任何种植凭据 | 不是“陌生人”身份，只表示没有 token 归因 |

HTTP 采集点：`internal/sensor/http.go`。命中种植凭据时写 `correlation_key`；否则留空。
SSH：`internal/terminal/session.go` 登录成功且命中种植凭据时写同一键。
低交互服务中仅 Redis 保留既有合成标记的命中记录。FTP 和 SMTP 不请求口令，也不再提供口令命中指标。各服务的观测范围见[低交互协议兼容性](low-interaction-compatibility.zh-CN.md)。

### 关联键的密钥来源（阶段 1 补）

- 密钥是 `TRAP_CORRELATION_KEY`，由中心在注册节点时写入 `node.env`，值来自中心 wrapping 密钥的派生（`HMAC(wrapping, "correlation-v1")`），因此**跨节点一致、重启稳定**。
- 节点侧若未配置，退回 per-node `TRAP_PRIVACY_KEY`：单节点可用，**多节点会断链**，这是兼容旧配置的降级路径，不是推荐配置。
- `key_scheme=per_node_fallback` 的链不保证跨节点：事件里会显式记录该值，`/chain` 会返回 `complete=false` 与 warning。
- **轮换边界**：更换中心 wrapping 密钥（或手工改 `TRAP_CORRELATION_KEY`）后，新事件与旧 `correlation_key` 不再相等，**旧链会断开**，历史事件仍按原键可查，但不会自动并入新链。轮换需要显式迁移或接受断链。

**已知边界**：NAT 后的多个操作者共享 `peer_ref`；同一 Agent 的多个工具可能拆到不同 `session_key`。`correlation_key` 只能解决“同一 token 的跨请求关联”，不能解决“同一人”的识别。

## 4. 队列与节点（`delivery.QueueStats`、sensor health）

| 指标 | 含义 | 不能拿来做结论 |
|---|---|---|
| `ordinary` / `lifecycle` | 两个 lane 的待发数 | 不等于未采集 |
| `deferred` / `deferred_by_status` | 被拒 payload/背压的记录数 | 400/409/422 是 payload 问题，429/503 是背压 |
| `retry_attempts` | 重试次数合计 | — |
| `lane_retries` | 当前阻塞 lane 的 head 状态 | — |
| `HTTPPassiveQueued` | 离线被动留证入队数 | — |
| `HTTPPassiveQueueFull` | 入队失败（容量满） | — |
| `inflight` / `connections` | 活动请求/连接 | 秒级快照，不是累计人数 |

Agent gateway 默认只允许回环客户端，分布式 Compose 还允许指定的网桥网关地址。`GET /_sensor/healthz` 返回 `pending`、`dead_lettered`、`delivery_failures`、`accepted`、`last_success` 和 workspace usage。只有 pending 和死信均为 0，且最近一次同步在 90 秒内时才返回 200；否则返回 503 `status=degraded`。该 health 只描述本节点 Agent gateway 的队列/同步条件，不代表外部客户端成功读取，也不替代 sensor / terminal 健康状态。Malformed/身份不匹配的已存行会按原始 payload 移入死信并继续当前批健康项；死信上限等于 `TRAP_SPOOL_LIMIT`。满载时保留源行并返回错误，不清理已有死信或 outbox 记录。

## 5. 不能用于结论的指标（汇总）

- `resolved_hits`、`delivery_written`：不证明客户端读取或理解。
- `normal_touch_ratio`：不是误报率。
- `score`：固定权重和，不是概率。
- `coverage`、`hits` 增长：不能推断“诱捕效果提升”，除非有同窗口对照。
- 任何“AI 占比”：当前无对照评测集，未测。

## 6. 回溯查询

`GET /api/v1/events/{event_id}/chain`（管理员）与 `store.TraceByEvent` 返回：根事件、`correlation_key`、`credential_id/placement_id`、按 `created` 排序的全部同键事件、涉及的协议集合，以及固定的边界说明。没有键的事件只返回自身，不会借用别人的链。

演示数据：`eval/credential-chain-demo.json`（合成数据，非公网实测），命令 `go run ./eval/credential-chain-demo`。

## 7. 容量与覆盖 / Capacity and coverage

| Prometheus 指标 | 含义 / Meaning |
|---|---|
| `sahara_events_retained`, `sahara_events_capacity`, `sahara_events_remaining` | 实际留存普通事件、配置上限与剩余数。会话步数和 SSH lifecycle 保有独立口径。 Actual retained events, configured cap and free slots. |
| `sahara_events_exhaustion_seconds` | 以最近五分钟留存的中心到达事件速率估算，忽略清理及未来突发。满额为 0，其余无可用速率时不输出样本。 Estimated seconds to fill at the last five minutes’ retained arrival rate. A full center reports 0. An idle non-full center has no estimate. |
| `sahara_events_capacity_refusals_total` | 本中心进程因普通事件容量上限返回的拒收次数。 The control process’s ordinary capacity refusals. |
| `sahara_events_risk_assessed` | 留存事件中实际有版本化风险判断的数量。工作台显示已评估数/留存事件数，缺评估的历史事件仍可调查。 Retained events with stored risk decisions. Missing historical decisions are visible in coverage. |
| `sahara_collector_queue_depth`, `sahara_collector_queue_remaining`, `sahara_collector_queue_oldest_seconds` | 已注册、最近 90 秒更新的 HTTP/SSH 采集器快照，按普通与生命周期队列分别上报。空队列年龄为 0。 Fresh registered-collector telemetry by lane. An empty lane reports age 0. |
| `sahara_collector_queue_refusals_total`, `sahara_collector_replay_failures_total` | 采集器进程的满额拒绝与补传失败尝试次数。重启会重置，重复失败可多次计入。 Process counters count attempts and reset on collector restart. |
| `sahara_collector_queue_reporting` | 90 秒内上报容量数据的采集器数。旧版与暂时离线的采集器没有细分队列样本，已有心跳待发计数保持原语义。 Number of fresh queue reporters. Prior builds and stale collectors lack the detailed lane samples. |

新队列指标仅使用已注册节点 ID、`http`/`ssh` 和 `ordinary`/`lifecycle` 标签，不使用会话、事件、来源或用户输入。按 20 个注册节点计算，单项分 lane 指标最多 80 条活动时间序列。使用获准的管理员凭据或独立的 [`monitor` 服务账号](service-accounts.zh-CN.md)读取指标。先升级控制面再滚动升级采集器。详见 [容量复现与证据](../eval/capacity/RESULTS.md)。

## 8. 通知投递与恢复 / Notification delivery and recovery

| 指标 | 口径 |
|---|---|
| `sahara_notification_delivered_total` | 自 schema 18 版本启用起确认成功的投递次数，包括已确认的撤回通知。 |
| `sahara_notification_delivery_delay_seconds` | 从首次入队到首次得到成功确认的秒数分布，包括聚合窗口、限频等待和重试。 |
| `sahara_notification_retries_scheduled_total` | 返回队列等待重试的尝试次数。 |
| `sahara_notification_aggregated_total` | 合入其他通知的连接器事件数。底层事件仍单独留存。 |
| `sahara_notification_omitted_total{reason="capacity"}` | 因全中心通知积压上限省略的新增连接器投递数。 |
| `sahara_notification_dead_letters_total{reason=...}` | 进入死信的次数，原因仅使用有限类别。 |
| `sahara_notification_superseded_outcomes_total` | 已被取消或接管的领取，其本地后续观察结果以独立审计登记的次数；这些结果不改变有效投递计数或状态。 |
| `sahara_notification_claim_released_total{reason=...}` | 可以明确核实尚未启动发送而释放尝试预约的次数。配额仍保守扣减，与实际网络重试统计分开。 |
| `sahara_notification_backlog` | 占用全中心通知容量的待处理或失败工作数。 |
| `sahara_notification_failed_backlog`, `sahara_notification_oldest_failed_seconds` | 正在退避的失败投递、待审批重放、死信及失败撤回的积压数和最老年龄。 |
| `sahara_notification_rate_delayed` | 已到期、当前连接器分钟配额耗尽的工作数。 |

新增累计指标随中心数据库保留。升级前的历史投递继续用现有状态指标查询。指标标签无连接器、来源或告警 ID。容量与异常处置见 [SIEM 与通知运维](siem-export.md)。

## 同步副本 WAL

启用控制副本时，空闲写入立即开始。已有并发积压在写入交接期间可以合批，等待预算从最早入队时刻起算，单项为 3 毫秒，两项为 12 毫秒，达到 3 项即启动写入调度。后台每 400 毫秒尝试在两个卷执行被动检查点。两侧使用 SQLite WAL 和 FULL 同步。写入成功继续等待两侧提交完成。检查点将已提交的 WAL 页面写回数据库文件。

| 指标 | 含义 |
|---|---|
| `sahara_control_checkpoint_pending_frames{volume="primary"}` | 上次有效检查点后主卷待写回的页数。 |
| `sahara_control_checkpoint_pending_frames{volume="replica"}` | 上次有效检查点后副本卷待写回的页数。 |
| `sahara_control_checkpoint_errors_total` | 控制进程启动后的检查点错误次数。 |
| `sahara_control_replica_refusals_total` | 当前进程因副本不可用或配对不一致而拒绝的请求。 |

长时间打开的读事务会限制检查点进度。发现待写回页数持续增加时，同时检查卷空间、读取请求的持续时间和 I/O 延迟。恢复或复制期间须保留可用 WAL。

### 写入延迟与数据库连接池

| 指标 | 含义 |
|---|---|
| `sahara_control_ingest_wait_seconds` | 从事件入队到调度的延迟直方图，以已调度请求为单位。 |
| `sahara_control_ingest_canceled_queued_total` | 单库模式下在实际分派前取消并从待处理队列移除的请求数，含已经选为组长仍在等待写入权的请求。配对模式仍等待该组的持久化结果。 |
| `sahara_control_ingest_pending`, `sahara_control_ingest_pending_limit` | 普通观察与模型回执写入队列的即时待分派请求数及固定上限（256）。另最多有一组 16 个请求正在执行。 |
| `sahara_control_ingest_in_flight` | 已分派但尚未结束的当前写入批次请求数，包括等待最终持久化结果。 |
| `sahara_control_ingest_oldest_pending_seconds` | 最旧待分派请求等候时间；空队列时为零。 |
| `sahara_control_ingest_queue_refusals_total` | 写入队列满时在事务之前拒绝的请求数。HTTP 返回 `503 ingest_queue_full` 与 `Retry-After: 1`。节点保留未确认记录后重试；该计数独立于事件留存容量及副本拒绝。 |
| `sahara_control_write_pending`, `sahara_control_write_oldest_pending_seconds` | 等待单一写入权的队列即时总数及最旧等待时间，包含普通写入、已接纳观察组长以及检查点等内部等待。空队列等候时间为零。 |
| `sahara_control_write_ordinary_pending`, `sahara_control_write_ordinary_pending_limit` | 普通 `Store.Write` 请求的待授予写入权数量及固定上限（256）。观察组长已经在接纳队列计入配额，检查点等待也有单独的生命周期限制。 |
| `sahara_control_write_canceled_before_acquire_total` | 普通写入在获得写入权之前取消或到期的请求数，含排队中的遥测写入。 |
| `sahara_control_write_queue_refusals_total` | 普通写入队列饱和且未运行事务回调而拒绝的次数。适用的控制 HTTP 入口返回 `503 write_queue_full` 和 `Retry-After: 1`；该计数独立于接纳队列、副本和数据库错误。 |
| `sahara_control_write_mutex_seconds`, `sahara_control_write_begin_seconds` | 写入互斥等待和取得连接、开始数据库事务的耗时直方图。 |
| `sahara_control_write_apply_seconds`, `sahara_control_write_manifest_seconds`, `sahara_control_write_commit_seconds` | 事务业务逻辑、配对副本清单与 SQLite 提交的耗时直方图。分别按实际执行的阶段采样。 |
| `sahara_control_db_pool_connections_{max,open,in_use,idle}` | 控制库连接池上限与即时连接数。配对副本的固定写入连接也计入连接池。 |
| `sahara_control_db_pool_waits_total`, `sahara_control_db_pool_wait_nanoseconds_total` | 控制库连接池等待次数和累计等待时间。 |
| `sahara_control_retention_prune_runs_total`, `sahara_control_retention_prune_errors_total`, `sahara_control_retention_prune_nanoseconds_total` | 在线普通留存维护的已完成尝试、返回错误及累计耗时（含等待）。要求归档的站点跳过自动清理，计数不增加。 |
| `sahara_control_retention_prune_batches_total`, `sahara_control_retention_prune_logical_rows_total` | 在线维护确认成功的批次及已有主库逻辑删除行数累计。批次含独立调查对账，逻辑删除含已证明的关联级联。后续批次中断时保留已确认计数。 |
| `sahara_control_retention_reconciled_total` | 在线批次确认提交的调查修订数，独立于删除行数。 |
| `sahara_control_retention_budget_stops_total` | 已成功耗尽单次维护批次数量预算且未进行空队列确认的次数。既不表示已确认仍有积压，也不表示数据已全部处理。时间预算中断或其他失败另计错误。 |

直方图含 `_bucket`、`_sum` 和 `_count`，上界以秒为单位，进程重启后重新累计。写入阶段统计包含取得写入权之后的失败尝试，不能作为持久接纳次数。事件调度时间和组长等锁时间存在重叠，分别复核 P95 与 P99。普通写入和观察组长依队列顺序交接写入权；组长取得写入权后按单组上限收集待分派观察。授予写入权前的普通写入与单库观察请求可依据上下文撤销并释放等待位置。配对观察请求既有持久化失败优先级保持有效。

队列满拒绝仍登记到有界接纳遥测缓冲区，但不为本次拒绝同步等待持久化。之后的常规批次或正常关闭补写；如果进程异常退出或环形缓冲区发生覆盖，未观测区间仍标记为覆盖缺口。已经进入持久化中的收据批次与新收据使用互不重复的半开时间区间，写入失败保留未覆盖的记录以便重试。

## 控制中心运行错误（开发版，控制库 23）

以下 `GET /metrics` 计数随控制进程重启清零。多个来源都可能报告同一次请求。排查时先按操作区分，再对照[就绪状态和接纳容量](health-operations.zh-CN.md)、具体事件和接收回执。

| 指标 | 含义与操作建议 |
|---|---|
| `sahara_control_operation_failures_total{operation="storage"}` | 进入通用存储错误处理的操作，包括副本失败。同步核对 `sahara_control_replica_refusals_total`。两者有重叠。 |
| `sahara_control_operation_failures_total{operation="investigation"}` | 调查与证据读取路径中未能归入权限、缺失或版本冲突的错误。可能需要核查密钥、存储和完整性。仅凭这个数不能断定证据被修改。 |
| `sahara_control_operation_failures_total{operation="narrative_preparation"}` | 可选合成回复的调用准备失败，例如预算预留失败。服务仍会尝试保存本地回复。相同事件重试命中已保存的回复时不会再请求生成。 |
| `sahara_storage_failures_total` | 兼容既有监控，按同一时刻读取的上述三项求和。原先把单一请求取消和超时也计入该总数，现单列这两类。 |
| `sahara_storage_interruptions_total{reason="canceled"}` 或 `{reason="deadline"}` | 唯一原因可追溯到上下文取消或期限已到。例如关闭页面时取消了在途查询。若同时含存储错误，仍按相应操作错误分类。 |
| `sahara_narrative_results_total{outcome="accepted"}`、`{outcome="failed"}`、`{outcome="skipped"}` | 进程内回复组件接受一条合规文本、调用或返回校验失败、配置或并发或预算等条件使调用跳过。这里不含准备失败及缓存重放。成功接收文本仍需单独验证落库和送达。 |

调用方收到 `503 storage_interrupted` 或因连接中断无法获得响应时，写入结果可能未知。先以事件或操作标识核对实际持久化结果。继续提交时须遵守原接口的幂等和修订要求。仅凭重试成功次数不能推断事件总数。

新增中心进程计数 `sahara_control_correlation_bindings_total{status="current|fallback|not_current"}`，仅计已接纳的注册节点新事件的凭据绑定，同一事件重试不重复计数。异常绑定仍保留原始关联键及证据，查询链时如所选派生键不匹配当前中心密钥，将追加 `correlation_key_not_current` 缺口并标记不完整；历史合法轮换也可能产生此提示。核对节点配置与历史轮换记录，不据此丢弃旧记录。

HTTP 探针直接回环 `/_sensor/healthz` 增加 `mcp_session_capacity`，报告当前未过期会话数、全局与单来源上限、最大来源占用和两类容量拒绝计数。不会输出来源或会话标识；旧中心的 v1 heartbeat 格式保持兼容。
