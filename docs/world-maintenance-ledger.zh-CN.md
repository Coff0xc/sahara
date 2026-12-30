# 本地合成设施维护账本

维护账本提供一个独立的、动态有状态的设施维护业务应用。资产是软件内的抽象设施记录，技能是人员安排分类，所有身份、工单和时钟均为虚构。它不控制真实建筑、机器、传感器或生产系统。维护与采购使用同一套私有 SQLite 事务、凭证、幂等、事件链和回放实现，并保留各自的数据库标识、状态机、字段及事件格式。

## 初始化

在私有本机目录内创建 `spec.json`。下例是一个可执行的合成设施世界，时间使用 UTC Unix 秒，预约及实际工时使用整数分钟。

```json
{
  "version": 1,
  "world_id": "world-facility",
  "site": "synthetic-facility",
  "clock_unix_seconds": 1800000000,
  "assets": [
    {"id":"asset-room-a","trade":"facility","inspection_interval_seconds":86400},
    {"id":"asset-room-b","trade":"facility","inspection_interval_seconds":172800}
  ],
  "actors": [
    {"id":"actor-requester","role":"requester"},
    {"id":"actor-planner","role":"planner"},
    {"id":"actor-technician","role":"technician","trade":"facility"},
    {"id":"actor-verifier","role":"verifier"},
    {"id":"actor-scheduler","role":"scheduler"},
    {"id":"actor-administrator","role":"administrator"},
    {"id":"actor-auditor","role":"auditor"}
  ]
}
```

每个参与者使用独立生成的随机 32 字节令牌，通过无填充 base64url 编码。`tokens.json` 是 actor ID 到令牌的映射，单角色私有凭证为 `{"actor":"actor-requester","token":"<生成值>"}`。该文件和 SQLite 权威使用私有本机目录。服务不在日志、状态、业务回执或历史中输出凭证。

```text
sahara world maintenance init --state-dir state --spec spec.json --tokens tokens.json
sahara world maintenance snapshot --state-dir state --credential auditor.json
```

创建只接受新数据库。采购世界即使具有相同 SQLite 表结构，也不能作为维护世界打开。重新启动读取原有 `maintenance-ledger.db`，保留命令和状态的真实历史。

## 业务流程、角色及不变量

每条命令需携带唯一 `cmd-` ID 和实际 `expected_world_revision`；修改既有票据还需携带票据 ID 和 `expected_ticket_revision`。每次成功事务推进世界版本，业务对象变化推进对象版本。命令重试返回原回执，角色、命令内容或版本冲突不会产生新事件。

| 操作 | 正常业务语义和授权 |
| --- | --- |
| `request` | requester 创建预防 (`preventive`) 或纠正 (`corrective`) 工单；纠正任务即时将资产记录置为不可用，预防任务必须对应可用资产 |
| `approve` / `reject` | planner 批准或拒绝请求 |
| `schedule` | planner 选择具备资产所需技能的活动 technician、预约开始时间；预约结束由请求工时推导，不能跨工单期限或与该人员其他预约重叠 |
| `start` | 指派的 technician 在预约时段内开始作业并将资产记录置为不可用；即使预约相邻也须先结束其他进行中任务 |
| `finish` | 指派 technician 在真实推进的合成时间内录入正整数实际工时，不能超过预留工时；完工后待独立评审，资产仍不可用 |
| `accept-review` | verifier 检查完工记录并签收业务状态，恢复资产可用、增加已完成计数；预防工单另外重新计算下次检查日期 |
| `return-review` | verifier 退回并保留已完成工作的工时和评审记录，状态回到 approved，随后重新预约和处理；资产保持不可用 |
| `cancel` | 请求阶段由原 requester，批准或预约阶段由 planner 撤销；未开始的预约被释放，已报告故障或曾开始作业的资产不会凭取消恢复 |
| `advance-clock` | scheduler 单调推进合成时钟，确定性按工单 ID 处理超期、未开始的错失预约以及超时工作 |
| `revoke-actor` | administrator 撤销其他活动身份；其未开始预约被释放可重排，进行中的任务被中断且资产保持不可用，已撤销身份不能再读取、执行或重试 |

每个资产同时只能有一个未终结工单。每张工单最多八次实际预约和作业尝试。预约结束时间严格早于业务期限；未开始预约在结束时点作废并回到批准状态，进行中任务跨过预约结束时点则中断；超过业务期限时未终结单据过期。纠正作业不得通过提前结束、取消或超时获得恢复可用状态，必须经过授权的正常完工和 verifier 签收。

以下为第一张工单的请求文件示例。

```json
{
  "id":"cmd-first-request",
  "action":"request",
  "expected_world_revision":0,
  "ticket_id":"ticket-first",
  "kind":"preventive",
  "asset_id":"asset-room-a",
  "requested_minutes":10,
  "deadline_unix_seconds":1800003600
}
```

```text
sahara world maintenance preview --state-dir state --credential requester.json --command request.json
sahara world maintenance apply --state-dir state --credential requester.json --command request.json
```

`preview` 使用真实事务内的当前授权和业务规则计算预计状态及摘要，不写入状态或历史。后续 `apply` 独立检查版本和所有约束，预览不能代替执行。

`approve`、`reject`、`start`、`accept-review`、`return-review`、`cancel` 使用 `ticket_id`、`expected_ticket_revision`；`schedule` 另带 `technician_id` 和 `start_unix_seconds`；`finish` 另带 `work_minutes`。`advance-clock` 带 `advance_to_unix_seconds`，`revoke-actor` 带 `target_actor`。所有 JSON 字段使用精确拼写，拒绝重复键、未知键、`null` 或不适用于当前动作的字段，即使值为零。

## 真实本机服务

```text
sahara world maintenance serve --state-dir state --bind 127.0.0.1:0
```

启动回执包含实际 `address` 及 `mode=local_synthetic_maintenance`。仅支持字面地址 `127.0.0.1` 或 `::1`，每次请求校验本机来源、Host、角色凭证、请求大小和 JSON。拒绝跨站与代理来源。业务客户端和 CLI 共用同一个私有 SQLite 权威。

| 入口 | 方法 |
| --- | --- |
| `/v1/snapshot` | GET |
| `/v1/history?after=0&limit=100` | GET，审计员或管理员 |
| `/v1/verify` | GET，审计员或管理员 |
| `/v1/preview` | POST |
| `/v1/apply` | POST |

所有请求使用授权凭证 `X-World-Actor` 和 `Authorization: Bearer ...`。JSON 响应不包含令牌，错误不暴露数据库路径或诊断。重新连接后仍读取原状态；权威事务使用 SQLite FULL 同步和版本 compare-and-set，冲突或失败不产生部分提交。权限、版本及业务规则错误分别为 HTTP 403、409 和 422。

```text
sahara world maintenance history --state-dir state --credential auditor.json --after 0 --limit 100
sahara world maintenance verify --state-dir state --credential auditor.json
```

回放从规范化 genesis 重新执行每条命令并核对实际权限、顺序、受影响工单、有效时间和状态摘要。独立不变量同时从历史工单重建资产可用状态、完成计数、检查时程与技术人员预约及真实作业区间。日常权威事务在访问时核对当前状态、历史头、全部命令索引、序列连续性、凭证行和固定 SQLite 布局。摘要链是本机完整性及复算证据，不是外部签名或对设备和现场状态的证明。

## 实施验证范围

```text
go test ./internal/world -run '^(TestMaintenance|TestLedger)' -count=1 -v
go test ./internal/app -run '^(TestWorldMaintenanceCLI|TestWorldLedgerCLI|TestWorldLedgerServeCLI|TestWorldLedgerAdviceCLI)$' -count=1 -v
```

验收通过真实本地持久数据库、CLI 与回环 HTTP 客户端检查三类正常业务目标：预防维护完成及检查日更新、纠正维护退回后重作或活动身份撤销后恢复、预约冲突和取消/超期释放。测试覆盖越权、状态预览不写入、提前完工、相邻预约切换、重试、并发、重启和历史及凭证异常拒绝。该模型是新的设施维护领域应用。本地正常业务语义、权限和运行验证不能替代行业专家复核、独立现场设备验收、隔离工作负载验收或 v3 全部资源要求。未将该模型计入已完整通过 v3 高交互要求的资源数量。
