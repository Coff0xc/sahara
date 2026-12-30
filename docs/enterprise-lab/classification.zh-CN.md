# E32 站内事件分类、展示聚合和采集缺口

[分类器](../../internal/enterprise/classification.go)在一个站点、一个恢复谱系、一个已结束的观察窗口内复算事件。它复用 [E09](event-envelope.zh-CN.md) 归属及去重逻辑。现有原始检索仍可逐条查证。当前交付含 Go 接口、本地合成命令行和受限本站管理状态回执查询。其余六类事件的生产采集适配、前端及跨区传输仍待接入。

## 映射版本

`sahara-classification-v1` 区分活动来源 `origin` 和记录种类 `code`。例如演练访问可使用 `interaction` 记录种类和 `exercise` 来源。分类、层次由代码和已验证动作推导。每个独立的派生判断、案件或处置记录须有自己的事件号，复用原观察号会触发冲突。

| 类别 | 输入代码及条件 | 层次 |
| --- | --- | --- |
| 访问 `access` | `interaction` 的普通观察、`ssh_closed` 的已关闭连接 | 原始观察 `observation` |
| 业务 `business` | `interaction` 的 `projects`、现有 job 操作及回执、restore 操作 | 原始观察 |
| 关联 `association` | `event_risk`，或 `case_opened`、`case_associate`、`case_withdraw` | 派生判断 `decision` 或案件 `case` |
| 管理 `management` | `enterprise_inventory_updated`、`enterprise_inventory_confirmed`、`case_revoke_decoy` | 处置 `action` |
| 模型 `model` | `advisory_review`、`review_task_comparison` | 派生判断 |
| 健康 `health` | `ingress_health`、`heartbeat` | 原始观察 |
| 协作 `collaboration` | `evidence_requested`、`evidence_approved`、`evidence_rejected`、`evidence_revoked`、`workflow_handoff_revoked` | 处置 |

输入使用 `ClassificationSample` 包装 E09 v2 活动。站内适配器负责提供独立核准的 `ClassificationWindow`、服务端分类代码、实际风险等级及认证后的 `EventAuthority`。单次最多 100,000 条。分类器在 `ClassifyEvents` 中调用 `RecordVerified` 核对站点、节点和代次。现有审计动作与健康计数转为独立 v2 活动的生产适配器仍待接入。无可靠时间的历史记录继续使用原始检索，不能强行塞入观察窗口。

## 本站管理状态回执查询

`POST /api/v1/enterprise/activity-classification` 使用当前本站具名分析员的 `observations/investigate` 权限。请求只包含已知的 `event_ids`（1–64 个互异回执编号）、`from` 与 `until`（已结束的分钟对齐窗口，最长 24 小时）。查询不接受站点、节点、风险、来源或覆盖声明。回执、批准记录及本地审计签名在同一读取事务内校验。固定的原状态观察经原输入摘要、回执内容摘要和观察指纹复核后，使用版本 `sahara-activity-classification-v1` 的 `activity_status` 管理处置映射。沿用正常状态回执中的来源与结果，风险显示未知。成功与失败的正常自检均属于管理样本。

全部请求回执可证实且位于窗口中时，`source_status=sampled`；仅部分可证实为 `partial`；无可证实样本时为 `unknown`，`recorded=null`。任何这些状态均不能证明类别完整覆盖，七类总体计数、真实交互告警数、监测失败数、重投及冲突总体数保持 `null` 或 `unknown`。查询不返回输入事件编号、观察指纹、节点、授权或原件。区域权威已接管时，本地旧活动记录不能作为当前来源，状态保持 `unknown`。每次正常读取均在返回前记录最小审计收据，现有逐条查证入口仍可使用。

## 复算与降噪

- 观察窗口采用 UTC 左闭右开区间，起止均对齐整分钟，最长 24 小时。按原始接纳顺序处理，保留首次接收时间。窗口结束后才收到的事件仍按原观察时间重算原窗口。重新生成该窗口时应替换旧结果，禁止相加。
- 事件身份沿用企业、站点、恢复谱系与事件号。同号同内容记作重投。同号异内容、代码或风险变化隔离，展示首次记录并标注 `conflict`，不与其他记录合并。`submitted = recorded + replayed + quarantined`。`displayed` 是组数，各组 `recorded` 之和等于已接纳的独立事件数。
- 先按观察时间和事件号排序。在同一个 UTC 自然分钟内，仅完整采集、低风险、成功、时钟同步、来源已知、无告警引用或冲突的重复观察可合并。按观察内容、节点及代次、对象版本、动作、来源、证据可用性与晚到状态分组。仅在计算展示键的副本中去掉事件号与密文，保留会话、方法及信号等差异。每组保留首末时间。决策、案件与处置始终逐条展示。
- 晚到阈值与现有遥测一致，为 300 秒。时钟误差范围跨越判定阈值、观察晚于接收、时钟不同步或误差达到 1 分钟时，时间分类为 `unknown`。误差范围可能跨分钟时也不会合并。
- `coverage` 逐类声明同一窗口的独立采集状态。仅 `complete` 能给出总数，包括有依据的零。`partial`、`failed` 或缺报的类别显示 `status=unknown` 和 `total=null`，另列 `health_alerts`。`recorded` 只表示收到的独立记录。`monitor_failures` 单列监测失败。`verified_interaction_alerts` 仅计算认证交互中真实存在的不同告警号，自检、生成、运维与演练均不增加该项。
- `Groups[i].Index` 保留每个原始事件号、已确认的证据引用和两种时间。`Scope` 与 `Conflicts` 可供同一站点的授权调用者核查。上述字段均排除在报告 JSON 外。查询原件仍须独立鉴权。此本地报告不得传给总部，不能替代 [E16 签名汇总](summary.zh-CN.md)。

## 合成演练

仓库根目录运行下列 PowerShell 样例。输入只接受 `synthetic`、最多 1 MiB 的单个 JSON 对象。命令行复用 E09 `Replay`，拒绝通过输入自行指定认证材料、真实交互来源或告警标识。报告明确标注 `field_authorized=false`。

```powershell
@'
{
  "source": "synthetic",
  "window": {
    "mapping_version": "sahara-classification-v1",
    "scope": {
      "tenant_id": "synthetic", "region_id": "apac", "site_id": "station-a",
      "owner_region": "apac", "site_lineage": "recovery-a"
    },
    "from": "2026-01-01T00:00:00Z", "until": "2026-01-01T00:01:00Z",
    "coverage": [
      {"category":"access","status":"complete"},
      {"category":"business","status":"complete"},
      {"category":"association","status":"complete"},
      {"category":"management","status":"complete"},
      {"category":"model","status":"complete"},
      {"category":"health","status":"complete"},
      {"category":"collaboration","status":"complete"}
    ]
  },
  "samples": [
    {
      "code":"interaction", "risk":"low",
      "activity": {
        "version":2, "origin":"exercise", "clock_quality":"synchronized",
        "clock_error_ms":2, "result":"success",
        "observed_at":"2026-01-01T00:00:08Z", "received_at":"2026-01-01T00:00:09Z",
        "observation":{
          "event_id":"50000000-0000-4000-8000-000000000001",
          "sensor_id":"node-01-http", "transport":"http", "target":"status", "method":"GET",
          "session_key":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
          "peer_ref":"bbbbbbbbbbbbbbbbbbbbbbbb", "signals":[]
        }
      }
    }
  ]
}
'@ | go run ./eval/enterprise classification
```

样例投入、接纳、展示各 1 条，演练贡献的真实告警为 0。将 `health` 覆盖状态改成 `failed` 可复核缺采提示。编译后的命令以 0 表示正常，以 1 表示有冲突、采集缺口或监测故障，以 2 表示输入或输出错误。发生错误时丢弃不完整的输出，修复后从原始有序输入重新生成。回退时停止调用分类器，保留原记录及独立采集状态，直接使用原事件检索。该实现没有数据库迁移或新写入路径。

## 回归证据

```powershell
& ./scripts/test-windows.ps1 -Packages @('-count=3','-v','-run','^TestClassification|^TestEvent(ConcurrentRetry|LegacyAndActivity|ReplayIsolationAndRecovery)$|^TestSummary','-bench','^BenchmarkClassification$','-benchmem','-benchtime=10x','./internal/enterprise','./eval/enterprise','./internal/federation')
```

2026-12-29 在 Windows amd64 隔离环境执行三轮。六项 E32 主测试覆盖七类成功、失败、重投、晚到、时钟边界、身份与跨域拒绝、缺采、冲突隔离及证据索引对账，另有 E09 和 E16 回归。三轮均通过。合成基准每次输入 1,024 条低风险重复观察，得到 1 个展示组及 1,024 条站内索引。每轮 10 次，平均每次分别为 26.819、31.326、23.771 毫秒。仅含本地内存复算，未测网络、数据库、生产告警链路或现场降噪效果。
