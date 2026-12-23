# 脱敏事件导出 / SIEM event export

管理员通过 `GET /api/v1/events/siem` 拉取留存事件。响应为版本 1 页，每条记录采用 Elastic Common Schema 8.17 字段和 `sahara.*` 扩展。现有 JSONL 导出和签名调查包保留各自的格式与用途。

Administrators can poll the retained event feed. The response is a versioned page of ECS documents. Index the objects in `events[]` individually. The existing NDJSON and signed investigation endpoints retain their contracts.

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
2. 原子确认本页入库后，保存 `stream_id` 和 `next_cursor`。下次请求带上二者。使用流和事件 ID 幂等接收。分页重试可重复投递，首次接收端无需按时间排序。
3. `high_watermark` 表示本次快照已分配的最大序号。`unavailable_sequences` 是请求游标到下一个游标之间的留存缺口，可在空页出现。不要把缺口填成事件。检查本地归档或升级前备份。
4. 流发生变化，或恢复点早于游标时，接口返回 HTTP 409 `siem_cursor_mismatch`。运维人员核对旧流与接收端确认点，再选择可用检查点。并发新写入由后续轮询取得。

## 回环验收 / Local receiver

在已授权的隔离控制面上用管理员凭据读取一页。下面命令仅调用回环地址，先令 `SAHARA_ADMIN_TOKEN` 和端口与本地夹具一致。

```sh
curl --fail --silent --show-error \
  -H "Authorization: Bearer ${SAHARA_ADMIN_TOKEN}" \
  'http://127.0.0.1:9000/api/v1/events/siem?limit=200' > /tmp/sahara-siem-page.json
python3 eval/siem/receiver.py --database /tmp/sahara-local-siem.db < /tmp/sahara-siem-page.json
python3 eval/siem/receiver.py --database /tmp/sahara-local-siem.db < /tmp/sahara-siem-page.json
```

示例接收器用 `(stream_id,event.id)` 去重，可接受乱序分页。第二次导入报告重复。生产接收端应独立保存游标和处理缺口。普通巡检在端到端回归中保留低风险口径，有效权限拒绝保留 `validated_write_denied`、`permission-risk-v1` 与 `rejected_unchanged`。在 ECS 平台建立 `sahara.*` 模板后，将 `events[]` 中各条对象入库。

版本 1 允许添加可选字段，接收端应忽略未知字段。改名、移除字段、修改枚举语义或改变游标解释时使用新的 schema 版本并并行提供迁移期。保留原事件 ID 与旧导出兼容。
