# 控制中心健康、接纳容量与通知死信

管理台的**总览 → 存储与接纳容量**显示主库、恢复副本、普通事件、SSH 连接记录和内部 Agent 动作的独立状态。发生故障时，先确认受影响的范围，再核对实际提交和恢复后的补传结果。

## 监控入口

多个独立中心可以在运维机上运行[多中心只读巡检](sites-status.zh-CN.md)。每站使用独立监控凭据和可信 TLS 根，生成脱敏 JSON 或离线 HTML。单站授权失败或超时会保留其他中心的读数。

| GET 路径 | 身份 | 判断方式 |
|---|---|---|
| `/healthz` | 无需令牌 | 进程响应时返回 200。数据库断开时仍可存活。 |
| `/readyz` | 无需令牌 | 主库路径及计数可读、已配置的恢复副本可用、各卷可用空间均达到 `TRAP_MINIMUM_DISK_MB` 时返回 200。否则返回 503 和简短原因。 |
| `/api/v1/health` | 管理员、审计员或 monitor 服务账号 | 只读诊断。读取成功返回 HTTP 200，另查 `storage.ready` 和 `readings`。即使副本故障导致策略读取受阻，此入口仍可从主库采样。 |
| `/api/v1/overview` | 管理员 | `runtime_status.health` 提供相同的诊断字段，同时展示节点的生效策略及服务能力。总览返回 503 时，已登录的浏览器会尝试单独获取诊断。 |
| `/metrics` | 管理员或 monitor 服务账号 | 提供 Prometheus 指标。采集失败时应另外告警，不能沿用旧值判断服务健康。 |

`storage.reason` 的 `storage_unavailable` 表示主库或所在目录不可读，`replica_unavailable` 表示恢复副本不可用，`disk_pressure` 表示至少一卷的可用空间不足。磁盘阈值用 MiB 配置，接口返回字节。未配置副本时看 `replica_configured=false`。未获取到的磁盘读数为 `null`。

就绪探针不写入测试事件。存储就绪时，某一类事件仍可能因为配额、身份、限流或策略而无法接纳。磁盘阈值用于就绪判断，不能据此推断所有写入已经停止。诊断是多次读取的运行快照，事件对账应使用已持久化记录。

值班时用 [运行错误指标](metrics.md) 区分存储、调查和合成回复准备失败。中断操作另计取消和到期，页面离开也可能触发取消。写入结果未知时先核对原事件。运营报告提供[协议运行状态](protocol-health.zh-CN.md)，可以按节点查看最近心跳中启用的能力和计数。

## 内部 Agent 的隔离队列

管理员可以在总览检查积压。管理员和审计员可在运营报告查看各网关的最近读数。页面中的当前快照独立于报告日期窗口。通知连接器的投递死信和 Agent 网关的隔离记录分别统计。

在 `readings.nodes[节点 ID].agent_dead` 查看 `state`。有效身份上报后的 90 秒内为 `fresh`，过期为 `stale`。没有报告、旧版不提供、节点身份代次不符时无法判定。节点撤销后不再采信。只有新鲜的报告含 `summary`，没有读数不能解释为队列已清空。

| 指标 | 解读 |
|---|---|
| `sahara_agent_deadletter_report_fresh`、`sahara_agent_deadletter_timestamp_seconds` | 是否有新鲜报告，中心收到报告的 Unix 时间。无时间时不输出时间序列。 |
| `sahara_agent_deadletter_depth`、`sahara_agent_deadletter_limit` | 当前条数和上限。达到上限时先在网关审查留存与投递状态。 |
| `sahara_agent_deadletter_by_reason`、`sahara_agent_deadletter_by_age` | 按原因和停留时长分别汇总。两种分组各自包含同一批记录，不能相加。 |

全部为带 `node` 标签的瞬时值。网关主机上的[本机复核](agent-deadletter.zh-CN.md)可检查条目、加密归档和独立验证。中心不持有网关的原始隔离队列。时钟原因的预检提示仅保存在当前中心内存，超过核对期限、中心重启或节点身份变更后不可据此恢复投递。中心定期清理过期提示，即使站点要求归档后才能清理已接纳证据。

## 排查与恢复

1. **先检查存储。** 若恢复副本不可用，核对原有卷、路径、权限及主副本一致性。保留数据库和配套日志，按[恢复手册](recovery-operations.md)处理。确认恢复后，检查 `/readyz`、新事件确认和积压清空三项。
2. **核对独立限额。** `readings.ordinary`、`readings.ssh_lifecycle`、`readings.agent` 依次给出普通事件、连接记录和内部动作的已用量、上限和余量。SSH 还受单节点限额约束，`readings.nodes[节点 ID].ssh_lifecycle_remaining` 取节点与全局剩余额度中的较小值。满额时，新的同类事件可被拒收，已接纳事件的相同重试仍可确认。核对留存、归档和可用空间后再调整限额。
3. **判断增长趋势。** `events_exhaustion_seconds` 用近五分钟仍留存的普通事件估算填满所需秒数，假设速度不变且不清理。满额为 0，无可用速率为 `null`。该值不能预测实际磁盘耗尽时间。
4. **检查节点。** 总览中的“检查节点”可跳到节点管理。未吊销节点的 HTTP 和 SSH 心跳都在 90 秒内才算在线。暂停数是中心有效策略的计数，不能代替节点应用回执。队列按 HTTP、SSH 两个采集器统计，`fresh`、`stale`、`unknown` 分别为 90 秒内有效、已过期、当前无上报。中心重启后需等下一次心跳。只将有效上报计入待发总数和已满队列数。上报不全时，零待发不能证明所有节点都已排空。
5. **检查通知。** “管理死信”和“查看撤回失败”直接进入相应列表。核对事件、连接器、尝试次数和错误分类，在处理接收端问题后申请重放。重放仍需独立审批。列表按最近更新时间倒序，更新时间相同时按记录 ID 升序。处理中的记录可能变更，返回首页可查看最新进展。
6. **核对证书与备份。** `tls` 只检查中心启动时实际载入的叶证书时间范围，提前 14 天提示到期。外层代理证书、域名和信任链应分别验证。替换证书文件后重启中心以载入新证书。独立试恢复的 `control_backup` 回执见[检查点说明](checkpoints.zh-CN.md)，缺失或无法验证的记录不能证明备份可恢复。

`readings=null` 表示容量或节点数据读取失败，应将这些项目视为未知。界面提示“上次总览 · 同步失败”时，之前的会话数与活动列表尚未刷新。

## 通知历史与采集指标

管理员可用 `GET /api/v1/deliveries?status=dead_letter&limit=50` 查询死信。下页原样传回 `next_cursor` 作为 `cursor` 并保持筛选条件。空游标表示本次查询结束。每页 1 至 200 条，切换状态应重新从第一页开始。无查询参数的旧客户端仍收到最多 200 条记录和各状态的全局计数。游标适合实时浏览，不提供冻结时间点的导出保证。

| 指标 | 运维含义 |
|---|---|
| `sahara_control_ready`、`sahara_control_primary_readable` | 中心存储就绪与主库可读，1 表示通过。 |
| `sahara_control_disk_free_bytes{volume}`、`sahara_control_disk_minimum_bytes` | 主卷和已配置的副本卷分别比较最低空间阈值，不能把两卷相加。 |
| `sahara_control_tls_not_before_seconds`、`sahara_control_tls_not_after_seconds` | 实际载入证书的起止 Unix 时间。无证书时省略样本。 |
| `sahara_nodes_offline`、`sahara_nodes_paused` | 未吊销节点中的心跳不全数与有效暂停策略数。 |
| `sahara_collector_queue_fresh{node,protocol}`、`sahara_collector_queue_last_report_seconds{node,protocol}` | 容量上报是否有效与最后上报的 Unix 时间。未知时不发布上报时间。 |
| `sahara_collector_queue_full_lanes`、`sahara_agent_events_remaining` | 有效上报中的已满队列数与中心内部动作剩余额度。 |
| `sahara_notification_deliveries{status="dead_letter"}` | 当前待处理的通知死信数。 |

更多指标见[指标说明](metrics.md)。

## 本地回归

运行 `go test -count=1 ./internal/control ./internal/notify`。浏览器用例需将 `SAHARA_UI_PYTHON` 设为已安装 Playwright 的 Python 路径。使用现有 Chromium 时再设置 `SAHARA_UI_CHROMIUM` 为浏览器可执行文件路径。运行 `go test -count=1 -v ./internal/control -run '^TestHealthConsole$'`，确认输出为 PASS。浏览器测试使用本机临时中心、合成通知和模拟的总览故障，不会发送真实通知。
