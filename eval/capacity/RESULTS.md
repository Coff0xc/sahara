# v2.14.0 容量与恢复验证 / Capacity and recovery

## 10 万会话受保护负载

P1 最终提交 `6b5d49e` 按历史口径连跑三轮同步副本测试。每秒确认 65–152 条，写入 P99 为 65–169 ms。另用[受保护负载演练](production.md)测试 10 万历史会话及加密证据，真实 CLI 通过 TLS 接收 HTTP、SSH 和 Redis 观测并同时响应管理查询。

| P2 阶段 | 计划输入 / 秒 | 确认 / 提供 | 确认 / 秒 | 确认 P99 / P99.9 ms |
|---|---:|---:|---:|---:|
| 稳态 | 50 | 1,500 / 1,500 | 50.0 | 449.9 / 538.6 |
| 突发 | 175 | 3,159 / 5,250 | 102.3 | 1,310.2 / 1,358.5 |
| 突发后 | 50 | 1,500 / 1,500 | 50.0 | 202.1 / 258.7 |

三段各 30 秒。突发时 2,091 条到达遇到负载发生器队列满，已发出的请求无服务端临时拒收。延迟包含队列等待。副本路径不可达后写入返回 503，指标保持可读。保留副本 WAL 并隔离原主卷后，6,160 条故障前确认和 10,010 条持久补传对账通过，缺失、重复及内容不一致均为 0。RTO 为 233.8 秒，其中主动断线约 60.2 秒，补传约 151.3 秒。

### 30 分钟断线验收

从干净的产品提交 `c0e6316` 构建正式 CLI，重复 10 万会话负载，并将同宿主机断线窗口延长到 30 分钟。测试的完整 RTO 上限设为 35 分钟，包含注入的断线时间。

| 断线前阶段 | 确认 / 提供 | 确认 / 秒 | 确认 P99 / P99.9 ms |
|---|---:|---:|---:|
| 稳态 | 1,500 / 1,500 | 50.0 | 124.5 / 211.1 |
| 突发 | 3,925 / 5,250 | 127.7 | 1458.5 / 1560.6 |
| 突发后 | 1,500 / 1,500 | 50.0 | 214.8 / 268.4 |

中断 1,800.0 秒后从副本库及其 WAL 恢复。故障前确认 6,926 条，两个节点重开持久队列后补传 10,010 条。逐 ID 检查请求指纹和加密证据摘要，缺失、重复和内容不一致均为 0。开始恢复到完成对账用时 188.7 秒，完整 RTO 1,988.7 秒。

相同负载发生器以反向顺序做了两组 12 秒突发对照。P1 和 P2 分别为 141.8 与 126.3 条/秒、117.5 与 128.0 条/秒。每秒 175 个计划输入均造成客户端队列积压。版本间的吞吐排序随轮次反转，容量结论应结合现场并发预算、存储与网络复验。

该结果来自共享 Linux 环境的回环 TLS 和同宿主机双文件，实际容量仍依赖流量、卷和故障域。schema 19 的写入、工作流查询及双卷开销见[专项复验](schema19.md)。以下为早期 schema 15 → 16 的历史对照。

2026-12-23 UTC · 全合成数据 · loopback only · schema 15 → 16

## 复现 / Reproduce

历史重写后，脚本从[基线文件](../../scripts/schema-15.commit)读取 `d4b0888`。它与原测量使用的 `71b61f5` 具有相同的 Git 树 `592add5c5e9d06b13c4dd3022a1899fb46854d30`。下表保留原测量结果。

```bash
bash eval/capacity/compare.sh /tmp/sahara-capacity-results
go run ./eval/capacity -recovery 1000
```

本次基线为 `71b61f5`。两版在同一 Cloud Linux x86-64 环境顺序运行，共享 AMD EPYC 9V74、4 vCPU 配额、32 GiB 内存上限及本地 overlayfs，Go 1.27.5，`GOMAXPROCS=4`。两版使用同一时间锚点、同一 SQLite WAL/FULL 持久化配置和相同夹具。每会话一个留存事件，约 0.5% 带工作流入口，约 0.5% 带扫描器标记，时间戳从同一锚点按固定间隔向过去分布。各轮先预热，再分别进行 25 次不并发写入的总览和指标请求。随后由 4 个并行客户端写入 1,200 个注册节点 HTTP 观测，另有客户端每 100 ms 尝试依序请求同两个读接口。各请求均经真实控制 HTTP handler，使用回环连接和新建本地数据库。CI 跑较小的回归夹具。

Each latency cell is p50/p95/p99 in milliseconds. Read latency includes HTTP response transfer. Write latency includes arrival at the hub, SQLite commit and acknowledgement. Throughput counts acknowledged writes. Memory reports sampled Go heap during the mixed phase. SQLite pages, RSS, remote TLS, encrypted evidence, denser workflows and multiple hubs require separate measurement.

## 空闲读接口 / Idle read endpoints

| 预置会话 | 构建 | 总览 p50/p95/p99 | 指标 p50/p95/p99 |
|---:|---|---:|---:|
| 1,000 | baseline | 6.79/10.94/15.31 | 6.24/12.76/12.92 |
| 1,000 | current | 2.63/4.04/4.13 | 1.68/3.40/3.64 |
| 10,000 | baseline | 41.94/59.25/133.32 | 44.07/68.07/86.18 |
| 10,000 | current | 8.19/9.31/10.19 | 6.70/8.38/8.92 |
| 50,000 | baseline | 215.55/300.56/301.85 | 217.79/264.07/264.22 |
| 50,000 | current | 33.63/36.62/72.84 | 31.29/35.41/47.22 |
| 100,000 | baseline | 469.63/512.64/553.46 | 473.00/545.80/576.48 |
| 100,000 | current | 63.16/79.99/83.73 | 62.70/67.80/70.82 |

## 并发读写 / Mixed HTTP load

| 预置会话 | 构建 | 写入 p50/p95/p99 ms | 总览 p50/p95/p99 ms (n) | 指标 p50/p95/p99 ms (n) | 写入/s | Mutex / BEGIN 均值 ms | Go heap MiB | DB MiB |
|---:|---|---:|---:|---:|---:|---:|---:|---:|
| 1,000 | baseline | 4.36/8.82/13.94 | 18.23/28.92/28.92 (14) | 15.24/21.29/21.29 (14) | 894.6 | 1.455 / 0.017 | 3.88 | 2.41 |
| 1,000 | current | 6.12/9.76/13.93 | 10.38/19.05/19.05 (18) | 6.74/12.23/12.23 (18) | 674.3 | 1.990 / 0.019 | 4.00 | 2.44 |
| 10,000 | baseline | 5.05/9.67/23.69 | 66.14/148.10/148.10 (13) | 62.96/81.57/81.57 (13) | 732.8 | 1.765 / 0.030 | 4.16 | 7.05 |
| 10,000 | current | 5.06/8.23/12.47 | 15.47/48.20/48.20 (16) | 10.33/50.40/50.40 (16) | 793.8 | 1.650 / 0.019 | 3.99 | 7.09 |
| 50,000 | baseline | 5.93/11.03/15.49 | 227.88/319.13/319.13 (6) | 296.14/321.81/321.81 (6) | 651.3 | 2.050 / 0.020 | 4.31 | 27.89 |
| 50,000 | current | 5.63/9.99/13.27 | 46.88/70.56/70.56 (17) | 43.32/87.49/87.49 (17) | 693.1 | 1.915 / 0.025 | 4.55 | 27.95 |
| 100,000 | baseline | 6.80/13.30/18.56 | 507.63/643.92/643.92 (5) | 471.82/678.92/678.92 (5) | 559.6 | 2.411 / 0.022 | 5.27 | 54.15 |
| 100,000 | current | 6.10/10.52/14.47 | 91.93/106.48/106.48 (11) | 89.14/103.58/103.58 (11) | 663.0 | 1.997 / 0.020 | 5.15 | 54.22 |

混合读的样本数由持续写入时长决定。n 较小的 p95/p99 接近实测最大值，适合作为回归记录。Mutex 是库内写互斥等待，BEGIN 包括从连接池取得连接和 SQLite 取得事务。迁移后小规模写入增加了同步维护计数的成本，100,000 会话下写吞吐和尾延迟都改善。指标保留原有工作流口径，重建耗时随相关证据数量变化。

## 断连与恢复 / Outage and recovery

- 真实回环连接被断开时入队 1,000 条，达到上限后拒绝新的记录并允许已留存 ID 重试。关闭并重开采集器后仍有 1,000 条。
- 重连后，积压在 2.72 秒排空，约 368.1 条/秒，同时确认 588 条持续写入。预先在中心确认一条仍在队列中的事件模拟 ACK 丢失，按事件 ID 核对后缺失 0、重复 0。
- 独立容量测试中，中心满额时已接纳事件可重放，新事件返回 503 和 `Retry-After`。按留存期清理 99 条后，原被拒事件使用相同 ID 提交成功。另有测试逐字段核对增量及原始查询，覆盖 schema 15 回填、乱序、重复、事务回滚、级联删除、清理和重启。

The outage test verifies the durable collector queue and real control endpoint. It uses ordinary synthetic records, a single hub, one HTTP collector and concurrent live traffic. The existing Compose acceptance suite exercises two-node TLS and outage behavior. Capacity for mixed SSH/MCP evidence workloads, cross-region failover and concurrent backups remains deployment-specific.

## 初始部署范围 / Starting deployment envelope

| 项目 | 初始范围 |
|---|---|
| 中心与存储 | 单中心、SQLite WAL 与本地持久卷。升级前保留 schema 15 备份，先升级控制面，再升级采集器。 |
| 留存预算 | 在当前 100,000 事件默认上限下，按 80,000 条留存预警并核对高峰期实际留存。平均接纳速率 × 留存秒数应低于预警容量，预留空间给突发与补传。 |
| 入口压测 | 将 50–100 条/秒作为同等资源和同类夹具的首轮压测负载。正常速率依留存和磁盘预算确定。 |
| 补传假设 | 先提供至少 1,000 条普通 lane 的可用空间，按峰值 × 目标断线时长计算生产上限，同时核对独立 SSH 生命周期 lane。 |
| 运维信号 | 监控剩余容量、预计耗尽时间、最老待发年龄、拒收和补传失败。剩余容量低或年龄持续上升时，根据留存策略清理并保留必要的审计与证据。 |

The deployment figures set initial test targets. Validate peak and sustained throughput, node-local queue storage, clock synchronization and retention with the organization’s own event shape and recovery objective. With 80,000 events and seven-day retention, one hub can average about 0.13 accepted events/s across that period before exceeding the 80% budget. Isolate independent deployments where region-specific retention or residency demands it.

指标字段见 [指标字典](../../docs/metrics.md)。

## Extended outage and reconciliation / 长时间断线与逐条对账

Run the isolated collector and center with reproducible IDs and a real
wall-clock outage. Redirect the result to an operator-owned output directory.

```sh
GOMAXPROCS=4 go run ./eval/capacity -recovery 10000 -outage 30m > outage-30m.json
```

The fixture drops an actual loopback connection, paces 10,000 ordinary
observations into the durable queue during disconnection, and closes and
reopens the collector against the same database. Verify the persisted
refusal count after restart. On reconnect, compare the accepted and refused
ID ranges against the real center database while adding new live records.
A deliberately replayed acknowledgment must remain unique. The separate
capacity check still verifies HTTP 503 with `Retry-After`, cleanup and
successful retry. The short run in CI uses the same reconciliation without
a pacing delay. This command exercises the ordinary collector queue. Evaluate
power loss, a full filesystem, multiple centers, production retention and
failover in separate exercises.

## Loopback refusal pressure / 回环拒收压力

```sh
GOMAXPROCS=4 go run ./eval/capacity -pressure 10000 > pressure.json
```

A single registered collector fills its 100-record queue while the connection
is closed. The run verifies the durable refusal counter and every event ID
after reopening the collector. The collector drains into one center with a
100-event capacity. The same node then submits a separate set of 10,000
requests to the center over loopback. It records the actual HTTP 503
`capacity_reached` and HTTP 429 `rate_limited` responses and validates
`Retry-After`. The final reconciliation covers both rejection groups and
the accepted events. Use the JSON report for the measured counts and duration
of each run.

这项试验分别复核队列容量、中心存储容量和中心限流。一次运行覆盖
同一个采集器与中心，使用独立生成的合成事件 ID。输出 JSON 包含
重启后持久计数、逐条核对范围、实际 HTTP 响应与耗时。
