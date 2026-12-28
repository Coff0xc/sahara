# 遥测对账

管理员可用 `GET /api/v1/telemetry?from=2026-12-01T00:00:00Z&until=2026-12-02T00:00:00Z&timezone=Asia%2FShanghai&bucket=hour` 查询。默认最近 24 小时、UTC，左闭右开。小时窗口最长 31 天，按日最长 91 天。可按 `node_id`、`protocol`、任务族 `task_family`（`job`、`restore`、`ssh_lifecycle`、`other`）及证据覆盖 `evidence`（`gap`、`complete`）筛选留存数据，查询超时 10 秒。事件检索使用相同的时间与节点条件、既有游标分页。

- `totals` 和 `series` 统计中心接收时刻落入窗口的留存交互及 SSH 关闭记录。证据缺口按缺少采集或交互风险评估的记录取并集，不推断任务链缺口。空桶标为 `no_observations`。只有保留独立观察时间的 SSH 关闭记录可判断历史迟到，延迟至少 300 秒计入 `late`。分母见 `observed_time_available`。
- `repeated_low_risk_groups` 按节点、协议、安全动作聚合重复的低风险交互，列出最多 100 组及首尾流序号。这些事件仍可检索，组内序号可能不连续。分组不等于同一事件重投。
- `high_watermark = retained_sequences + unavailable_sequences` 是整个中心流的统计。已移除序号不分配时间。清理和带归档摘要的清理计数独立汇总现存留存审计中的交互条数。旧库首次生成序号时只为留存事件编号，迁移前清理可以有审计记录且不产生序号缺口。审计计数不代表缺口数，零值仅表示未查到对应清理条数。归档摘要不能证明归档当前仍可恢复。
- `stages.ingress` 覆盖全站通过节点中间件的 interact 请求，按处理完成时间计数。收到数等于新接纳、重复、拒收和失败之和。容量和副本不可用分别计入拒收子项 `capacity_refusals` 与 `replica_refusals`。其他接纳前存储错误计入失败。接纳后生成回复失败会减少确认数，保留原有接纳或重复分类。新接纳含 SSH 中间阶段，进入事件流的子集见 `new_stream_records`。确认数表示中心生成成功回复，不能证明客户端收到。迟到统计限有观察时间的新接纳。
- 入站计数仅保存完成时间和结果标志。满 128 条，或距批次起点已达 5 秒后再次收到请求，以及正常关闭时，尝试将未写入的回执批量提交到 schema 23 的可选表 `ingress_batches`。进程异常中断可能丢失尚未提交的尾批。写入失败时最多暂存 65,536 条，后续请求触发重试。每次写入按站点保留天数清理已整体过期的计数批次，最长按 91 天计算。入站计数为运维统计，独立于业务证据归档，回退到 schema 15 不携带这些计数。
- 查询按左闭右开窗口合并已提交批次和内存计数。`persisted_receipts` 为窗口内已提交条数，`batch_write_failures` 为当前进程提交失败累计次数，`coverage_gaps` 是窗口内无跟踪区段数，包含重启间隔、覆盖丢失及超出观测边界的区段。检查 `coverage` 与跟踪起止时间。没有覆盖的时段不能推断为零。
- 队列和监听器是全站最新心跳，90 秒过期，保留未知和过期状态。队列深度是当前值，重放失败和拒收是采集进程累计值，勿与窗口计数相加。

[已登记签名站点与独立 PostgreSQL 汇总](swarm-data.zh-CN.md)优先使用 `view=signed`。旧格式跨站汇总需先为独立站点指定相同的起止、时区与筛选条件，追加 `view=summary`，把各站响应装入 JSON 对象的 `sites` 数组并提交 `POST /api/v1/telemetry/aggregate`。只读合并 2 至 32 个来源，最多 512 KiB。校验分项、窗口及流 UUID 唯一性。来源由管理员提供，未独立认证。恢复副本可能生成新 UUID，须排除重叠历史。

本地基准使用 `go test ./internal/analytics -run '^$' -bench '^BenchmarkTelemetryLedger$' -benchtime=1x -benchmem`，单写入器写入 1,000 个正常合成交互，随后读取五次。Windows amd64、i7-11800H 本次均值为每条 1,801 微秒、每次查询 5.053 毫秒、逻辑数据库每条增长 1,696 字节，五次读取累计分配 4,856,000 字节。此测量不含 WAL、网络、整站并发或长期留存，保留原有时间索引及数据库版本。
