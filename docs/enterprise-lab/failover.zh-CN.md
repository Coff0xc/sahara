# E23 区域接管、单站切库与回迁演练

本手册配合 [E21、E22 影子事务](regional-store.zh-CN.md) 使用。已完成[同机隔离 PostgreSQL 三轮主备与回切](regional-integration.zh-CN.md)。**尚未执行跨主机现场区域切换。** 缺少独立故障域、旧写入端隔离证明或明确移交人时，停止在离线核对阶段。

## 记录与准入

1. 由演练负责人登记站点、驻留区、允许故障类型、数据范围、时限、候选摘要、源与候选库版本、主副本故障域、独立复核人、终止条件和回退负责人。只使用已批准的隔离租户及合成数据。每轮使用独立编号，保留上一轮失败证据。
2. 明确主库、副本、控制服务及单一写入权的判定来源。记录仲裁读数、各成员角色与执行代次、同步状态、复制水位、原站所有待发位置和最后确认来源。无法确定唯一写入者时进入停写排队。记录拒绝与积压，禁止两个控制端同时对外生效。
3. 以独立观测端记录每一笔合成请求的站点、恢复谱系、事件号、内容摘要、发出与确认 UTC 时间、响应摘要以及是否进入持久队列。单列提交与确认之间状态未知的请求。记录观测时钟误差。归档合成授权、节点撤销、案件历史、保全记录、审计链头和实际外送禁用状态。
4. 使用 `python -B eval/recovery/site.py --template` 生成[单站故障空表](../../eval/recovery/site.md)。该工具只适用于原约定的单站存储、断电和 WAN 三种场景。区域演练必须另附下列逐轮证据。空表、开发对账、快进时钟和单站结论均不能替代区域放行。
5. 先在独立目录恢复并按原流程校验签名审计。对关闭的 v23 SQLite 快照使用[快照比较](migration.zh-CN.md)。跨库对照应比较业务字段及规范化结果，禁止把两个引擎的物理文件摘要当作逻辑等价证据。尚未完成全量历史映射时不切库。

### 交接证据离线核对

影子账本的 `regional.Ledger.Snapshot` 提供完整冻结水位，包含恢复谱系、主候选标识、编辑链、事件链、执行代次、投递位置、待发计数以及独立回执链头。使用 `regional.FrozenCutDigest` 或以下离线命令计算并独立保存冻结快照摘要。

```powershell
Get-Content -Raw frozen-cut.json | go run ./eval/enterprise takeover-review cut-digest
```

源和候选侧的授权观察者分别保留写权已停用的记录摘要、故障域摘要及实际快照。观察记录使用 `regional.TakeoverObservation`，分别采用 `source_fenced` 和 `candidate_read_only` 角色，`observed_at`、`valid_until` 为 UTC Unix 秒，有效期最多五分钟。通过 `SigningBytes` 生成规范 JSON 消息，以各自的 Ed25519 密钥生成独立签名。私钥由观察者本地保管，复核所用公钥、两个已登记的故障域摘要、演练编号、冻结摘要和实际冻结时间 `FROZEN_AT`（UTC Unix 秒）须通过独立渠道固定。

```text
enterprise takeover-review verify REVIEW_ID CUT_SHA256 FROZEN_AT SOURCE_PUBLIC_HEX CANDIDATE_PUBLIC_HEX SOURCE_DOMAIN_SHA256 CANDIDATE_DOMAIN_SHA256 < review.json
```

`review.json` 使用 `regional.TakeoverReview` 结构。工具核对签名、时序、角色、独立故障域、冻结水位以及预留摘要。`review_ready=true` 表示证据间一致，报告包含准确的冻结快照与待发计数。状态码 1 对应证据阻塞，状态码 2 对应输入或信任配置无效。所有报告均为 `field_authorized=false`。现场故障域、源端停写、签名者资格及剩余待发记录仍须按本手册独立验收。

## 每个场景独立运行三轮

| 场景 | 现场保留的观测与预期 |
|---|---|
| 主实例故障 | 保留故障开始、原主失去写权、仲裁结果、候选获得新代次、首次确认并可回读的时间。确认后再检查旧代次写入生效数为零。 |
| 仅副本故障 | 主实例持有唯一写权。记录同步降级、拒绝、队列及补齐进度。不能用降级期的异步确认推断无损。 |
| 控制进程退出 | 分开记录提交前和已提交未回执。重传使用原身份及摘要。核对一次生效、返回同一回复、接班游标连续和失效执行者零写入。 |
| 区域分区 | 少数侧未获写权时保持排队。记录两侧各自观察到的角色、代次、最后确认、未确认及恢复顺序。禁止并行启用两侧真实外送。 |
| 旧主恢复 | 先隔离旧主。比较分叉点、变更和审计，核对已确认集合再纳入副本。任何冲突都保留两份独立副本，不能用旧快照覆盖现主。 |

报告每轮原始起止时间，按故障开始到新主第一笔已确认、可回读且唯一写权已核实的合成业务计算接管时长。记录计时不确定度、积压恢复时长和恢复重建时长。建议区域接管不超过 120 秒。没有有效起点或终点时标记未知。E42 的恢复重建计时另计。

## 切换后新增数据与回迁

1. 核对当前唯一写入者、停写点及所有已确认事件集合，核实原写入端隔离，完成最后一批待传核账。先将授权测试读流量切到候选，核对回读、权限与撤销，再按批准的单站移交记录切换测试写权。
2. 在新主新增一批具有独立编号的合成事件，至少包括一次重复提交、一次同号异内容拒绝、一次案件修订及一次撤销。保存新旧站点水位、待发位置、审批和审计链头。若候选出现不一致，停止领取和确认，保留增量，先核账再选唯一写入方。
3. 回迁时再次停写，导出切换以来新增及撤销变更。先在原中心隔离副本按顺序导入，再核对回复、案件、撤销、审计、任务检查点及未确认项。证明新主已失去写权后才允许原中心以更高代次接班。对新增批次全部回读并重复提交，检查无重复新增。
4. 独立复核每个站点及每轮的已确认缺失集合、重复生效集合、同号异内容错误覆盖集合、旧代次生效集合及不明确提交。前三类和旧代次生效均须为零。未确认项须保留原始身份和处置结果。禁止按区域平均掩盖单站失败。保存原始日志摘要、实际环境差异、未通过项和复核结论。任何必要读数缺失均保持待验。

## 本机已有证据

初次生成单站空表并执行原有恢复输入、独立回执和核对程序的 17 个合成回归。`internal/regional` 已在本地两种引擎测试事务回滚、过期持有人拒绝和接管恢复。之后对 [控制台构建](console-comparison.json) 中的 Windows amd64 程序执行三种本机回环演练。每种只运行一次，实际中断约 40 秒，所有已持久化标识的最终缺失和重复均为 0。

| 拓扑 | 已持久化事件 | 从启动恢复到积压核清 | 首批新事件验证 |
|---|---:|---:|---:|
| 单机三角色，快照恢复 | 4 | 9,185 ms | 在线确认 9,119 ms |
| 双节点分离，原中心重启 | 8 | 11,662 ms | 11,697 ms |
| 双节点分离，冷恢复 | 8 | 6,551 ms | 6,584 ms |

冷恢复将中心恢复到新目录，核对两台节点的队列标识并轮换两份设备授权。各行回放负荷很小，独立运行时序不同，不能据此对恢复策略排序。这里没有 1,800 秒完整演练、真实 24 小时断联、区域主备切换、异地分区、回迁或接管时间的证据。

### 复验本地短时断联

在独立 PowerShell 进程中将 `$program` 设为该版程序的规范绝对路径，`$reports` 指向新的私有空目录。检查清单须来自独立保留的开发记录。脚本仅对子进程设置参数，不能重用报告。执行后逐项核对 JSON 的 `passed`、程序摘要、时间和事件集合，原始输出保存在本机实验目录 `console-rehearsals`。

```powershell
$pin = (Get-Content -Raw docs/enterprise-lab/console-comparison.json | ConvertFrom-Json).builds.a.'sahara-windows-amd64.exe'
if ((Get-FileHash -LiteralPath $program -Algorithm SHA256).Hash.ToLowerInvariant() -cne $pin) { throw '程序摘要不符' }
foreach ($name in 'MANAGED','SPLIT','SPLIT_COLD') {
    $prefix = 'SAHARA_' + $name + '_'
    [Environment]::SetEnvironmentVariable($prefix+'BINARY', $program, 'Process')
    [Environment]::SetEnvironmentVariable($prefix+'SHA256', $pin, 'Process')
    [Environment]::SetEnvironmentVariable($prefix+'OUTAGE_SECONDS', '40', 'Process')
    [Environment]::SetEnvironmentVariable($prefix+'REPORT', (Join-Path $reports "$name.json"), 'Process')
}
& ./scripts/test-windows.ps1 -Packages @('-v','-run','^Test(ManagedSiteOutageAcceptance|SplitSiteOutageAcceptance|SplitColdRecoveryAcceptance)$','./internal/app')
```

### 业务复算版复验

同一台 Windows 主机上的[后续开发构建](delivery-comparison.json)另跑一次上述三个场景。复验时改用该清单中 `builds.a` 对应的程序摘要和新私有目录。不要复用控制台旧清单。程序和起止时间见[分场景报告](delivery-checks.json)中的 `outage_rehearsals`。

| 场景 | 实际中断 | 恢复到积压核清 | 恢复到新事件验证 |
|---|---:|---:|---:|
| 单机三角色 | 40,000 ms | 3,645 ms | 在线确认 3,593 ms |
| 双节点原中心重启 | 40,002 ms | 11,687 ms | 11,744 ms |
| 双节点冷恢复 | 40,003 ms | 8,540 ms | 8,592 ms |

各场景已持久化事件的最终缺失和重复均为 0。不同版本的数据分开记录，不合并为独立故障域三轮验收。
