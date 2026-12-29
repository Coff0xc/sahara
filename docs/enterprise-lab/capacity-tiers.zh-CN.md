# E24 区域容量复算与配额复核

[离线复算器](../../eval/capacity/enterprise_tiers.py) 只读本地文件，使用 Python 3.11 以上版本的标准库。每次核对一个区域、一份冻结的多档预算。它不会启动压测、访问数据库、连接站点或变更配置。当前只验证了合成输入上的复算逻辑，没有取得区域额定容量。

## 复现与退出状态

从仓库根目录运行。第二条命令只在新目录中生成标为 `synthetic` 的九份测试夹具，模拟小档三个拓扑各三轮。换用一个尚不存在的私有临时路径，不要覆盖旧证据。

```powershell
python -B -X utf8 eval/capacity/enterprise_tiers_test.py -v
$d = Join-Path $env:TEMP ("sahara-e24-" + [guid]::NewGuid().ToString("N"))
python -B -X utf8 -c "import runpy,sys;runpy.run_path('eval/capacity/enterprise_tiers_test.py')['synthetic_bundle'](sys.argv[1])" $d
$rounds = (Get-ChildItem -LiteralPath $d -Filter 'round-*.json' | Sort-Object Name).FullName
python -B -X utf8 eval/capacity/enterprise_tiers.py (Join-Path $d 'budget.json') @rounds
```

仅给预算时报告各档缺失的轮次。可在最后重复传 `--e19 REPORT`，使用[现有单站对账器](../../eval/capacity/enterprise_reconcile.py)复算原始 `report.json` 和同目录 `status.json`。旧报告没有持久入队到确认的完整时钟及持续恢复负荷，不能充作本工具的区域轮次。

- 退出 1 表示没有资格签发容量。示例应返回 `kind=synthetic`、`capacity_approved=false`、`specification_tiers=[]`，小档仅通过数字核对，大档还缺测且峰值超配。合成耗时仅代表读取与复算耗时。
- 退出 2 表示预算或输入无法解释，例如重名 JSON 键、布尔值冒充计数、轮次格式错误。站点字段缺失、时序不全或来源不符会在 `failures`、`sites.*.issues`、`invalid_stage` 和 `missing_or_invalid` 中保留，不按零填补。
- 当前工具不返回放行状态。[E22 多实例](regional-store.zh-CN.md)与 [E23 独立接管和回迁](failover.zh-CN.md)的现场证据须另外复核。复制报告、改写来源标签或填写通过标志都无法解除这个限制。

## 事前冻结预算

[测试中的 budget 和 sample](../../eval/capacity/enterprise_tiers_test.py) 给出完整可解析字段。记录使用 UTF-8 JSON。预算最多 1 MiB，单轮最多 64 MiB，每批至多 256 轮。站点、队列、地区、档名、实例和轮次均使用长度不超过 64 的脱敏标识，由小写字母、数字、连字符和下划线组成，首字符为字母或数字。时间为 UTC 整秒。数量、费用和时间序列均为非负整数。预算阈值均大于零。

| 预算字段 | 采集和登记要求 |
|---|---|
| `format`、`kind`、`region`、`registered_at`、`currency` | 格式为 `sahara-e24-budget-v1`。夹具用 `synthetic`，获准隔离试验用 `lab`。预先登记区域和三位大写货币代码，保留外部登记时间凭据。 |
| `profiles` | 分别为原中心 `original`、优化单站 `optimized`、区域集群 `regional` 登记 `binary_sha256` 与 `environment_sha256`。环境清单记录硬件、介质、副本、网络、预热、采样时钟和工作负荷分布。摘要使用小写十六进制。 |
| `sites`、`affected_site` | 登记 2 至 64 站和一个受补传影响的站点。每站独占 `queue_id` 和 `queue_events`，指定 `event_bytes` 平均字节下限、`retention_days`、`readers` 至少五席、`reads_per_second` 至少每席每秒一次。 |
| 每站时限与成本 | `p95_ms` 不超过 1000，`p99_ms` 不超过 3000，`read_p99_ms` 为查询上限，`recovery_seconds` 不超过 600。`cost_limit_micros_per_million` 为每百万确认事件可花费的货币微单位。 |
| `tiers` | 每档映射全部站点至额定每秒事件数。各档按总额定量排序，升档时每站不能降额，至少一站提高。突发上限按两倍额定量复算。 |
| `limits` | 区域 `peak_eps`、`queue_events`、`storage_bytes`、`reserve_bytes`、`cost_limit_micros_per_million`、`min_fallback_requests` 和 `min_replay_requests`。成本按同一币种、同一分摊口径登记。 |

固定预算原始字节的 SHA-256，测量后不得改签。变更候选版本、站点、环境或额度须新开批次。摘要只校验材料间的一致性，无法证明来源、登记时间、实付成本或真实隔离。保留原始计数、逐事件观测、队列隔离记录、账单与运行日志供独立复算。

## 每个档位的原始观测

每轮 `format=sahara-e24-round-v1`，提交 `kind`、`budget_sha256`、`tier`、`mode`、唯一 `run_id`、匹配该模式的 `profile`、`started_at` 和 `ended_at`。每档每种模式至少三轮，不重叠。登记必须早于首轮，终点不晚于复算时刻。每轮连续 5700 秒，按稳态 `steady` 3600 秒、突发 `burst` 300 秒、持续恢复 `recovery` 1800 秒排列。不能把三个短阶段拼成一个长阶段。收集失败轮次并一并提交。

1. 区域 `free_bytes` 每秒一个可用空间读数。`overlay` 记录受影响站点、`fallback_requests` 和 `fallback_completed`、`replay_requests` 和 `replay_confirmed`，两组分别足量且无缺口，`expired_writes` 和 `duplicate_effects` 必须为零。区域另附 `exit`，列出至少两个 `apis`、两个 `workers`、退出的 `instance`、突发期间的 `exit_s` 和重新就绪的 `ready_s`。秒数相对本轮开头，恢复上限按 E23 建议的 120 秒核对。另留进程记录，不能把实例重启计作主备验收。
2. `sites` 必须与预算完全匹配。每站报告实际 `queue_id` 和 `queue_events`、至少十万条 `seed_sessions` 及 `seed_encrypted_evidence`。`phases` 包含上述三个分段。每段 `sent`、`durable`、`acked`、`pending`、`peak`、`readers` 和 `reads` 分别为逐秒新送达、持久入队、确认、秒末待传、秒内峰值、活跃查询席位和完成查询数组。轮初队列为空，跨段连续记账。每秒送达须为额定的 1、2、1 倍，不能以补发抵消短缺。重复重放另列，不能计入新送达。
3. 每段 `event_bytes` 为新送达总字节，`rejected`、`failed`、`read_errors` 为各自计数。`enqueue_ack_ms` 按本段入队批次统计到最终确认的耗时，`read_ms` 按查询完成统计。两者使用按毫秒升序的 `[[毫秒,次数],…]` 精确频数，次数须与对应总量匹配。各站及区域按累计频数的最近秩计算。受影响站核对稳态确认延迟，其他站三段均核对，查询延迟各段全查。
4. 每站 `ledgers` 独立提供 `sent`、`durable`、`confirmed`、`committed` 四份集合。各自的 `ranges` 是从 1 到该轮该站新送达总数的有序闭区间。按原始记录排序，重复项不得去重。`content_sha256` 按相同的规范记录序列独立计算，含轮次、站点、序号与内容摘要。四份须一致，跨轮跨站不得复用。工具检查区间与摘要，不读取原始事件正文。
5. 每段 `cost_micros` 记录本站分摊的费用，单位为指定货币的百万分之一。每项共享费用只分摊一次。用费用之和乘一百万，再除以确认件数之和并向上取整。零确认时记为未知。区域曲线按绝对数量合并，不平均站点分位数或单位成本。

## 决策、限制与回退

- `proposed_quotas` 给出逐站额定、峰值和独立队列。留存下界按事件字节数乘以额定留存期件数、额外 300 秒额定件数和满队列件数之和估算。另计预留空间。还需用[容量规划](../capacity-plan.zh-CN.md)核对索引、WAL、备份及副本等支出。
- 逐秒核对期初待传加新入队等于确认加期末待传。恢复以稳态末待传为基线，按最后一次高于基线后的首秒计时，反弹会延长恢复时间。轮末须清空。`max_sampled_backlog` 是区域同时刻秒末合计的峰值，秒内峰值逐站单列。
- `scale_triggers` 保留配额超订、预留空间不足以及区域模式任一站的延迟、队列、恢复、成本超限。原中心和优化单站超限保留在比较轮次中。出现缺口先补齐证据。单站挤占时退回独立站点或降档，区域预算不足时先补配置与容量测量，再重跑全部拓扑。
- `highest_contiguous_numeric_tier` 只显示自最低档连续满足数字条件的最高档。任何候选均需独立复核。停用时撤下复算器及同名测试即可，不涉及数据库回滚或线上限额变化。保留旧预算、失败记录和核对结果。
