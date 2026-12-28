# 脱敏事件导出 / SIEM event export

管理员或具有 `siem` 角色的[独立服务账号](service-accounts.zh-CN.md)通过 `GET /api/v1/events/siem` 拉取留存事件。响应为版本 1 页，每条记录采用 Elastic Common Schema 8.17 字段和 `sahara.*` 扩展。现有 JSONL 导出和签名调查包保留各自的格式与用途。

Authorized administrators and dedicated `siem` service accounts can poll the retained event feed. The response is a versioned page of ECS documents. Index the objects in `events[]` individually. The existing NDJSON and signed investigation endpoints have separate authorization requirements and formats.

| 字段 / Field | 口径 / Meaning |
|---|---|
| `@timestamp` | UTC 中心接收时间。中心时钟修正或历史数据可使时间顺序与游标不同。 |
| `event.id`, `event.sequence` | 稳定事件标识与此中心流内的插入序号。旧的非 UUID 标识映射为稳定摘要。SSH 关闭记录使用独立前缀。 |
| `ecs.version`, `event.dataset`, `event.category`, `event.type` | ECS 版本与分类。数据集为 `sahara.interaction` 或 `sahara.ssh_lifecycle`。有效权限拒绝映射为 `denied`。 |
| `event.action`, `event.outcome`, `event.severity` | 有限动作、观察到的结果及可用的风险等级。拒绝且状态未变时，记录受保护操作的结果为 `failure`。其余结果没有确定语义时为 `unknown`。低、中、高风险对应 1、2、3。 |
| `network.protocol` | HTTP、SSH、MCP 或其他已知采集协议。留存证据明确指向 MCP 的 HTTP 内载阶段映射为 `mcp`。 |
| `sahara.source`, `sahara.session_id`, `sahara.stages` | 证据类型、中心会话标识与已观察阶段，例如 `display`、`receipt`、`denial`、`stop`。 |
| `sahara.task` | 有任务上下文时提供任务 ID、可证明的入口及工作流定义版本。留存链无法确定入口时，给出 `unknown`。 |
| `sahara.permission_risk` | 有对应版本化评估时返回等级、规则版本、有限原因及拒绝结果。依据为留存策略判断。 |
| `sahara.evidence_gaps` | `capture_unavailable`、`risk_unavailable`、`retention_gap`、`origin_unavailable`、`retained_destination_missing` 等明确缺口。 |

默认字段采用白名单。原始地址、凭据、请求或回复正文、来源关联令牌、交接证明和密文均不进入此流。任务上下文会随留存范围变化，重复拉取同一个 ID 时当前缺口可能不同。独立 Agent 日志、通知记录和其他取证材料通过各自接口管理。

## 持续拉取 / Polling

1. 从 `after=0` 开始。默认每页 200 条，最大 500 条。
2. 原子确认本页入库后，保存 `stream_id` 和 `next_cursor`。非零游标必须带上流 ID。接收端按中心与事件 ID 幂等入库。分页重试可重复投递，首次接收端无需按时间排序。
3. `high_watermark` 表示本次快照已分配的最大序号。`unavailable_sequences` 是请求游标到下一个游标之间的留存缺口，可在空页出现。不要把缺口填成事件。检查本地归档或升级前备份。
4. 官方 `sahara restore` 为恢复库生成新流 ID，事件 ID 保持稳定。旧流游标或高于当前上界的游标返回 HTTP 409 `siem_cursor_mismatch`。核对恢复点后从新流重新拉取，保留接收端已有记录。直接替换数据卷时需要主动重新初始化接收端游标。并发新写入由后续轮询取得。

## 回环验收 / Local receiver

在已授权的隔离控制面上用管理员凭据读取一页。下面命令仅调用回环地址，先令 `SAHARA_ADMIN_TOKEN` 和端口与本地夹具一致。

```sh
curl --fail --silent --show-error \
  -H "Authorization: Bearer ${SAHARA_ADMIN_TOKEN}" \
  'http://127.0.0.1:9000/api/v1/events/siem?limit=200' > /tmp/sahara-siem-page.json
python3 eval/siem/receiver.py --database /tmp/sahara-local-siem.db < /tmp/sahara-siem-page.json
python3 eval/siem/receiver.py --database /tmp/sahara-local-siem.db < /tmp/sahara-siem-page.json
```

示例接收器每个中心使用独立数据库，按 `event.id` 去重，重建后的流和乱序分页均可接收。第二次导入报告重复。生产接收端应独立保存游标和处理缺口。普通巡检在端到端回归中保留低风险口径，有效权限拒绝保留 `validated_write_denied`、`permission-risk-v1` 与 `rejected_unchanged`。在 ECS 平台建立 `sahara.*` 模板后，将 `events[]` 中各条对象入库。

版本 1 允许添加可选字段，接收端应忽略未知字段。改名、移除字段、修改枚举语义或改变游标解释时使用新的 schema 版本并并行提供迁移期。保留原事件 ID 与旧导出兼容。

## 通知策略与处置 / Notification policy and response

以下默认聚合和签名规则适用于未指定策略的兼容 v1 接收端。控制台新建连接器提供按类别与门槛筛选、限期静默、可选合并窗口、签名摘要 v2、Slack 文本与 Teams 网关卡片，详见[告警通知策略与独立审批](notification-policy.zh-CN.md)。

- 同连接器版本、同节点、同一诱饵及发布代次的命中在 30 秒 UTC 窗口聚合。首个通知保留原投递 ID，窗口结束后尝试发送。多条命中时，原 v1 通知信封增加可选 `aggregation.event_count`、`window_start` 和 `window_end`。一旦开始投递，聚合内容冻结。权限告警、Agent 评估和撤回不参加此聚合。
- 每个连接器每 UTC 分钟默认最多 30 次尝试，`TRAP_NOTIFICATION_PER_MINUTE` 可调。暂缓工作仍在原队列中，连接器之间独立计额。后台每秒最多发起一次投递，应按全中心速率配置目标。限频、先前失败及窗口结束时间都可能使发出顺序与事件顺序不同。
- 重试保持相同投递 ID、事件 ID 和正文。每次传输仍计算现有请求签名。网络故障、HTTP 408／429／5xx 按退避重试，采用有效的 `Retry-After`，上限一小时。永久错误或耗尽八次尝试进入死信。审批后的重放仍沿用原 ID。接收端应幂等，也应兼容可选聚合字段。
- 中心最多保留 100,000 条尚未结算的通知工作，包括死信。满额时新增投递可能省略，`sahara_notification_omitted_total{reason="capacity"}` 记录被省略的连接器投递数。底层事件、风险、调查证据和脱敏导出独立保留。省略项可通过事件流补齐到接收端，无法直接按通知投递 ID 重放。
- 处理异常时先看失败积压、限频暂缓、最老失败年龄和送达延迟。核对目标可用性、证书和密钥，恢复后等待自动重试，再审批仍需要重放的死信。按入口峰值与断线时长安排队列预算。若平台需要长时断线后完整补齐，保留独立事件流游标及接收确认点。

The controlled TLS receiver test persists a delivery, responds with HTTP 503, accepts a newer delivery first, then deduplicates the original retry. It checks identical signed bodies, rate-budget persistence, failed backlog and latency metrics. SQLite tests separately exercise grouping and capacity omissions while preserving the underlying evidence. The local receiver command above exercises out-of-order ECS pages and duplicates. Production webhooks retain the existing DNS, destination and approval controls.

回归命令 / Regression commands

```sh
go test ./internal/control ./internal/engine ./internal/store
go test -v ./internal/notify -run TestRateLimitedReceiverAcceptsOutOfOrderAndRetriesFrozenAggregation
python -m pytest tests/test_siem_receiver.py
```
