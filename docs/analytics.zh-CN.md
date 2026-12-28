# 离线二级分析存储

已签名站点摘要的独立汇总与 PostgreSQL 导入请看[企业站点与遥测核对](swarm-data.zh-CN.md)。下文介绍本地 ECS 分析库。

`sahara analytics` 用已经授权的 [ECS 导出](siem-export.md) 做长期趋势统计。先在受控环境完成导出，再把一份完整、停写、已核准的本地导出目录交给分析机。分析机仅需 Sahara 程序、私有目录和足够的本机磁盘。命令不需要服务账号，不联系中心，不访问 `control.db`，不注册常驻任务。导入完成后，查询与本地复核不再需要导出目录。

适合按小时、天或月统计交互、SSH 生命周期、风险分布及证据缺口。二级库在单个 SQLite 文件内按 UTC 月份建立独立统计表，查询跳过不相交月份。它可以移走长期趋势查询的读负担。原始事件检索、证据保存、中心备份、分布式存储、故障切换和高可用仍需各自的系统。统计结果不能重建原事件。

## 准备来源与目标

1. 只接受既有 `siem pull --format ecs` 写出的 v1 私有目录，其中包含 `siem-export.db` 和已发布的 `part-*.ndjson`。不要提供单独的 JSON、任意 NDJSON、Elastic 或 Splunk 格式、未结束的导出、运营报告或真实控制库。导出目录仍含源事件引用，按授权资料保管，不应提供给只需统计结果的人员。
2. 在分析机使用独立的普通用户和本机磁盘。下文以 `ecs-copy` 表示停写的受控导出，`trend` 表示另行准备的私有空目录或已有二级库。可用 `sahara private-dir create --dir NEW_ABS_DIR` 创建新的目标目录，将 `NEW_ABS_DIR` 替换为 `trend` 的本机绝对路径。不要让两个目录嵌套、共享文件、使用符号链接或映射到网络盘。请将工作目录放在安装目录和站点目录之外，可以和站点并列。所有父目录也应由受信任的本地账户控制。
3. 不要同时运行导出写入和分析导入。先离线复核完整的源目录，再做增量计划。核对独立保管的导出来源摘要、页数、游标、已接受的缺口与流变更。如果原始来源或授权不可确认，停止导入。

```text
sahara siem status --directory ecs-copy
sahara analytics plan --source ecs-copy --store trend
```

源检查要求状态 `verified_local`、格式 `ecs`，且无待发布页。`origin_sha256` 是原导出器登记的来源摘要，不能代替原中心身份认证。保留传输时独立登记的可信清单。分析命令只检查本地材料，不签发源证明，也无法独自发现整个来源和二级库一同回退。分析计划使用 SHA-256 做内容核对，不能抵御有权替换全部材料并重新批准的人。

## 逐批导入与中断恢复

`plan` 只读，默认从下一页开始，最多选 64 页。可限定闭区间，例如下例仅在来源确有前两页且二级库为空时使用。

```text
sahara analytics plan --source ecs-copy --store trend --from-page 1 --through-page 2
```

审核 `from_page` 到 `through_page`、`origin_sha256`、`source_pages_at_review`、`source_bytes_in_range`、`source_events_in_range`、`source_duplicates_in_range`、`unavailable_sequences_in_range`、`stream_changes_in_range` 及 `late_before_retention`。确认页范围、来源和缺口均已获准后，使用计划输出原样填入页号与 `confirmation_sha256`。在 PowerShell 中可分开执行以下两行。

```powershell
$approved = Read-Host '输入本次导入计划的 confirmation_sha256'
sahara analytics ingest --source ecs-copy --store trend --from-page 1 --through-page 2 --approve-sha256 $approved
```

- 审核摘要绑定两个本机目录、来源摘要、起止页、截至末页的整个账本前缀及二级库留存下界。新到的后续页不改变已核准的前缀。摘要不会读取操作者的签名密钥，也不表示两人审批。
- 源账本最多 100 万页。单批至多 1024 页且合计不超过 1 GiB，每页至多 500 条原始序列记录、8 MiB 文件，每条规范 JSON 含换行至多 64 KiB。遇到字节上限时，缩短页范围。多批可接续，不支持跳过未消费的前缀。页号从 1 开始。
- 计划和实际写入都核对全账本的连续页号、登记事件总量与去重索引总数，并验证所选前缀的目录、账本版本、来源、游标与水位、缺口区间、文件长度、摘要、换行、ECS 类型及字段白名单。已有二级库的留存记录总数也须与其 ID 指纹总数相符。历史部分比对账本元数据前缀，仅重读本批的分段正文。核对所有旧分段仍需 `siem status`，索引总数一致不能独立证明其逐条成员关系。规范化前后的字节必须一致，未支持的新字段会被拒绝。
- 页内重复身份直接拒绝。跨页身份冲突在写事务中复核，冲突页整体回滚。对已发布页的重试只有前缀一致才可跳过，`already_committed_pages` 标明重试数。源导出器已丢弃的重复正文无法复核，只保留其 `source_duplicates` 计数。
- 每页的去重索引、各月统计与进度在同一事务中提交。批次中途失败时，已提交的前缀仍可查询，剩余页没有成功保证。出现 `incomplete`、非零退出码、被中止或没有收到输出时，先查 `status`，保留现场。输入和留存下界未变时，可重试完全相同的页范围和批准摘要。若 SQLite 回滚日志仍需恢复，先停其他写入者，重试原获准写命令，不要手工删日志。初次建库若在写入有效结构前被中断，应保留未完成目录并选择新的私有空目录。
- 上游接受恢复后的新流时，页序继续，流内游标可以重新从零开始。分析库按已核准的导出页接续，记录 `stream_changes`。来源变化、页回退、旧前缀重写或冲突都不能用跳过参数解决。查清来源，必要时在新的私有空目录从完整可信导出重建。

继续运行 `plan` 核对下一批。返回 `no_new_export_pages` 仅表示现有导出中没有更新的本地页；首次检查尚未发布任何页的空账本时也会返回此状态，且不会建立二级库或给出导入确认摘要。`cursor` 或 `cursor_at_range_end` 小于相应的 `high_watermark` 时，导出尚未走到该次水位。二者相等也不能证明现场此刻无新数据。

## 查询和本地核对

```text
sahara analytics status --store trend
sahara analytics query --store trend --from 2024-01-01 --to 2024-04-01 --bucket month
sahara analytics query --store trend --from 2024-02-01 --to 2024-02-02 --bucket hour --protocol ssh
```

`status` 只读检查本地 SQLite 结构、快速完整性、分区行数与总量、各月去重索引数量及进度对账。它会扫描二级库，应与普通查询分开安排。它不重新导入来源，也不表示每个统计值已由外部签名认证。

`query` 在一个只读快照中读取相交月份的小时统计。可并行运行多个读者。写入串行，遇到忙或状态变化时等待其他任务结束再重试。不要在网络文件系统共享 SQLite 文件。高负载时避免同时进行留存操作和长时间复核。

- `--from` 为包含的 UTC 日期，`--to` 为不包含的 UTC 日期。接受 1970–2099 年的事件，最晚结束边界为 `2100-01-01`。默认按天。`hour` 最长 31 天，`day`、`month` 最长 3660 天。月查询首尾只计用户选择的日期。
- 省略 `--protocol` 时同时输出全部观察值和分协议合计。可按 `http`、`ssh`、`mcp`、`redis`、`ftp`、`smtp`、`mysql`、`unknown` 中一项筛选。协议使用 ECS 的 `network.protocol`。此口径与 [运营报告](operations-reports.zh-CN.md) 的中心事件范围和协议推断不同。不能直接比较两份总数。
- `series` 的 `observed` 表示实际保留的观测值。`no_observations` 表示筛选后未观察到记录。`retired` 表示该月早于留存下界。后两者均不输出数值对象。缺口、未部署、无访问、晚到、尚未导出等情况不能靠空桶区分。`unavailable_sequences` 为整个已消费前缀的缺失序号总数，因缺少时间，不能分配给某一天或某个协议。不要将空桶解释为零访问或计算在线率。
- `records` 同时包括 `interactions` 和 `ssh_lifecycle`。`assessed_interactions` 仅含低、中、高风险交互。`rejected_unchanged` 是高风险中的已拒绝子集。高风险比例的分母使用 `assessed_interactions`，分母为零时比例未知。`events_with_evidence_gaps` 和 `capture_unavailable` 均按记录计数，前者不按缺口项重复计数。指标不验证证据内容或可解密性。
- `partitions_read` 可用于核对实际选中的月份。结果中的 `committed_pages`、`source_events`、`retained_events`、`retired_events`、`late_before_retention` 等为全库进度，不受查询筛选影响。全库满足 `source_events = retained_events + retired_events + late_before_retention`。

## 只处理二级库留存

默认不自动清理。先独立确认长期归档要求和可信来源可用性，再选择一个已到达的 UTC 月初。例如保留 2024 年 2 月起的统计。

```text
sahara analytics retain --store trend --before 2024-02-01
```

这一步只生成计划。核对 `selected_partitions`、`selected_events_and_id_fingerprints`、`remaining_if_applied` 和日期。**确认后不可在该库中撤销下界**。即使选中的分区为空，下界也会前移并改变后续接纳行为。确认仅用于这份二级库，不能使用导入计划的摘要。

```powershell
$retention = Read-Host '输入本次留存计划的 confirmation_sha256'
sahara analytics retain --store trend --before 2024-02-01 --approve-sha256 $retention
sahara analytics status --store trend
```

确认绑定目录、截止月、消费前缀和全库分区计数。期间若导入新页或已执行其他留存，重新核对计划。一次事务处理截止月之前的整个分区、相应 ID 指纹和留存下界。只清理分析库。源账本、控制库、归档和备份不受影响。SQLite 释放的页可被后续写入复用，主文件长度不保证缩小。

保留总进度和前缀摘要防止重放。晚到且事件时间早于下界的记录只增加 `late_before_retention`，不会重建已清理月份。ID 指纹仅为按导出来源区分的 SHA-256 值，用于本地冲突检查，不输出原始 ID。过期指纹清除后，二级库不能独立识别原 ID 被改换时间重新送入的情况。保留完整受授权导出和独立交接记录。若确需回补更早时间，重新获得授权后在新的私有空目录重建。

## 本机合成验收

在专用私有临时目录和本地已具备依赖的源码环境中进行。测试不需要现场目录或网络服务。

```powershell
go test -p 1 ./internal/analytics ./internal/app -run '^TestAnalytics' -count=1
$env:SAHARA_ANALYTICS_BENCH_EVENTS = '1000'
go test -p 1 ./internal/analytics -run '^$' -bench '^BenchmarkAnalyticsPipeline$' -benchtime=1x -count=1 -timeout 30m
```

基准只接受显式单次运行。默认 1000 条，最多 200 万条。每页最多 500 条，合成事件均匀覆盖 2024 年第一季度，按默认每批最多 64 页分批导入。`pages`、`batches` 分别记录已成功导入的页数和批数。提高数量前先评估临时卷空间、预算和负载。`ndjson_B` 为分段逻辑字节，`store_B` 为统计库主文件逻辑长度，均未计文件系统分配、源账本、临时日志与备份。`plan_ms` 和 `ingest_ms` 分开统计，`status_ms` 是本地复核时间，`month_mean_ms` 和 `quarter_mean_ms` 各为 5 次查询的均值。月度期望条数由合成源独立计算并在查询和状态核对时复验。`offline_records/s` 只计离线导入阶段，不能当作中心接纳 EPS、峰值容量、稳定性或生产可用性证明。
