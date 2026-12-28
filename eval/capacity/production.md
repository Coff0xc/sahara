# 同步副本容量与恢复演练

演练使用临时库、注册节点和回环 TLS。运行实际的 `sahara serve control`、`restore --from-replica` 和 `control-recovery-verify`。启动前导入 10 万个历史会话及其可解密证据，导入不计入线上吞吐。

## 固定验收入口

在已授权的隔离机器上使用冻结的候选二进制，另行构建同一提交的压测器。固定 `GOMAXPROCS=4`、10 万会话、三个 60 秒阶段和 每阶段 500 毫秒 P99 预算。基准使用 24 个并行请求、96 个队列位置、断线 60 秒和至少 1 万条补传。报告目录必须是已存在的受限目录下的新名字。

```bash
go build -trimpath -buildvcs=false -mod=readonly -o "$PRIVATE/capacity" ./eval/capacity
exec python3 eval/capacity/run-acceptance.py --binary "$CANDIDATE" \
  --capacity "$PRIVATE/capacity" --all-phases --output "$PRIVATE/baseline-24"
```

在单独的任务中运行 16 并发的纯负载对照。该组队列容量为 64，同时改变了并发和排队容量，无法仅由两次运行判定服务器瓶颈。

```bash
exec python3 eval/capacity/run-acceptance.py --binary "$CANDIDATE" \
  --capacity "$PRIVATE/capacity" --compare-16 --output "$PRIVATE/compare-16"
```

独立进程直接启动入口，登录 shell 中将上述 `exec` 作为最后一条命令，避免退出钩子改变任务状态。调度器须同时检查进程退出为 0、`status.json` 和 `report.json` 的 `passed=true`。核对压测器、候选与原始报告摘要，并保留 `progress.log`。未生成最终状态文件时该轮无效。子进程非零退出码原样返回，信号终止以 128 加信号编号返回，子进程成功但报告损坏也会失败。不要覆盖失败样本或通过管道末端的退出码判定成功。

指定两处已挂载的独立存储时，给入口同时传入 `--primary-root` 和 `--replica-root`，自动启用设备检查。通过检查仍需按[现场核验流程](../recovery/site.md)取证。这一入口只跑回环负载和软件故障，不触发断电或生产流量。

## 连续三轮验收

使用同一提交、相同机器与存储配置。先决定轮数与故障预算，串行执行三轮完整场景。每轮独立造数、校验和清理临时数据库。不要在运行期间编译、并发发压或重用已完成的目录。以下命令在仓库根目录执行，`PRIVATE` 指向已有受限目录，`CANDIDATE` 指向冻结的 Linux 可执行文件。若系统允许，设置 `DEVICE` 为已核实的块设备名，例如 `vda`。省略设备名时不采集系统计数器。

```bash
set -eu
umask 077
go build -trimpath -buildvcs=false -mod=readonly -o "$PRIVATE/capacity" ./eval/capacity
args=()
if [[ -n "${DEVICE:-}" ]]; then args+=(--host-metrics "$DEVICE"); fi
runs=("$PRIVATE/round-1" "$PRIVATE/round-2" "$PRIVATE/round-3")
for dir in "${runs[@]}"; do
  test ! -e "$dir"
  rc=0
  python3 eval/capacity/run-acceptance.py --binary "$CANDIDATE" \
    --capacity "$PRIVATE/capacity" --all-phases --output "$dir" "${args[@]}" || rc=$?
  printf '%s\n' "$rc" > "$dir/shell-exit"
done
exec python3 eval/capacity/summarize-acceptance.py --all-phases --binary "$CANDIDATE" \
  --capacity "$PRIVATE/capacity" "${runs[@]}" > "$PRIVATE/summary.json"
```

汇总器只读取文件。三个阶段分别要求 3,000、10,500 和 3,000 条全部确认。逐轮检查退出状态、程序和报告的 SHA-256、时间区间、按秒对账、延迟、读取、检查点、补传及再次恢复。各阶段 P99 每轮都要满足 500 毫秒预算，故障至对账最多 900 秒。以最差轮次评估，保留失败轮次。摘要可以发现文件替换或重复输入造成的不一致。原始记录和采集过程仍需受控保管，离线摘要无法证明操作员提交了全部轮次。

发布验收使用上面的 `--all-phases`，分别限制每轮首段稳态、突发和突发后稳态的端到端 P99，任一阶段超过 500 毫秒即返回非零。单轮和汇总入口均支持该参数。为兼容历史对照，不带参数时只限制突发 P99。核验汇总中的 `latency_scope`、`over_budget_phases` 和各阶段的队列峰值，不能用单轮入口的成功状态替代发布判定。逐秒分位数只用于定位尖峰。

新轮次还要核对程序、单轮回执和汇总中的 `replica_fault_mode`。Windows 用私有权限检查失败模拟副本不可用，标为 `private_acl_check_failed`。Unix 在隔离目录中改名，标为 `path_renamed`。同一组三轮必须使用同种故障。历史数据缺该字段时汇总保留 `null`，不能与明确标记的轮次混用。两者都不能证明物理硬盘故障时的表现。

每一阶段至少要有两次管理采样。检查控制端写入、调度和检查点计数器的完整性、单调性与写入进展，跨阶段重置计数器也会阻断验收。两卷的后台和锁内补写超时按首段第一条至末段最后一条样本的差值分别列出。软预算超时供排查，检查点错误或副本拒写会阻断验收。

### 定位延迟

1. 每段的 `started_utc_ns` 用于对齐主机计数，段内延迟用单调时钟。按计划到达秒分桶的 `by_second` 记录派发滞后、进入工作线程前的排队、构造观测、请求确认和本地对账耗时。各段 P99 不能相加。用 `slowest_ack` 查看同一条事件的各段时间，用 `acks_by_second` 核对实际确认节奏及排空。缺少投递、队满、服务拒收以及提交后恢复丢失分别核算。
2. `reads.metrics.samples` 复用已有管理请求，保留请求开始偏移、完整读数耗时、两卷 WAL 以及写入计数器。累积计数器以相邻采样差值分析。常规每 750 毫秒采样一次，采样期间可能发生多次提交。进程重启后重新建立基线。
3. `sahara_control_ingest_items_total` 除以 `sahara_control_ingest_groups_total` 的区间增量比值表示平均组大小。服务端排队见 `ingest_wait_nanoseconds_total`，互斥、开启事务、业务执行、更新副本清单及提交分别见同前缀的 `write_{mutex,begin,apply,manifest,commit}_nanoseconds_total`。排队时间跨请求累加，可能超过墙钟时间。提交计数包含失败尝试。提交时间覆盖两卷 FULL 同步与 SQLite 自身工作，不能直接当作单卷 fsync 时间。
4. `sahara_control_checkpoint_{primary,replica}_*` 按卷区分后台与写锁内补写，记录耗时、次数、超时及重新核对后跳过的次数。两卷后台各有 800 毫秒预算，大 WAL 回写后可在同一预算中补跑一次。获取本进程写锁后，用 SQLite 的 NOOP 再读当前进度，仅当 WAL 至少 4,096 帧且未回写量仍为 1 至 512 帧才执行 PASSIVE。补写含等锁的预算为 100 毫秒。预算用于取消尚可中止的工作，不能抢占内核中的同步刷盘。保留长期读者快照及两卷 FULL 持久化。
5. `sahara_control_scheduler_slow_samples_total` 统计 Go 调度等待直方图下界至少 10 毫秒的样本。与总调度样本、GC 周期及主机数据结合观察。启用 Linux 采样后，`host-metrics.jsonl` 约每 250 毫秒记录整机 CPU ticks、所在 cgroup v2 的用量和限流、所选块设备的写入及刷新计数。时间差用 `monotonic_ns`，对齐用 `utc_ns`。不可用的字段为 null，检查 `status.json` 中的采样状态和遗漏区间。主机负荷包含其他进程，虚拟盘上的计数无法证明物理盘独立性。采样缺失时仍保留压测的真实退出状态。

## 直接调用压测器

```bash
go build -o /path/to/sahara ./cmd/sahara
GOMAXPROCS=4 go run ./eval/capacity \
  -production-binary /path/to/sahara \
  -production-sessions 100000 -production-workers 24 \
  -steady-eps 50 -burst-eps 175 -production-phase 60s \
  -production-backlog 10000 -production-outage 60s \
  -max-burst-p99 500ms -max-recovery-time 15m > protected-load.json
```

上例使用 24 个并行请求和 96 位客户端队列，把突发 P99 预算设为 500 毫秒，故障至完成对账的预算设为 15 分钟。JSON 的 `scope` 区分回环 TLS 下的模拟故障与纯负载。报告保留并发、阶段时长、目标积压、断线时长和配置的预算。预算为零表示该数值不设限。

三段流量现在默认都必须完整确认，且应有完整的延迟样本、有效管理读数和零检查点错误。每次指标采样都检查副本就绪及两卷 WAL 和检查点指标，概览与工作流读取也校验响应内容。即使省略 `-max-burst-p99`，突发期间丢弃或拒收仍会使演练返回非零并记录 `passed=false`。

旧版省略突发预算即可探索容量。现在须显式指定 `-production-measure-burst`，同时省略 `-max-burst-p99`。探索模式只豁免突发阶段的队满丢弃与可重试拒收，完成测量返回零，其他失败仍返回非零。探索结果始终标记 `measurement_only=true` 和 `passed=false`。自动验收应同时检查退出码为零与 `passed=true`。

`scheduled_to_worker` 只统计进入工作线程的请求，丢弃数单独核算。`client_queue_peak_by_second` 按预定到达秒分桶，记录投递后的等候数峰值。工作线程的并发领取可能使采样值偏低，实际队满由投递失败单独计数。`drain_ms` 为从流量窗口结束到收到最后一个结果的额外时间。确认吞吐的分母包含这段时间。

同口径比较两个二进制时可添加 `-production-load-only`。该模式仍做接纳记录对账，省去故障演练。

历史对照使用原容量夹具。固定 Git 提交、Go 版本、机器、数据时间锚点和采样次数。

```bash
GOMAXPROCS=4 go run ./eval/capacity \
  -replica -sizes 100000 -reads 10 -writes 600 -anchor 1798095780
```

## 流量与读数

- 默认三段流量为稳态、突发和突发后的稳态。生成器按固定时间表投递到有界队列，默认 24 个并行请求。队列满时累计客户端丢弃。`scheduled_to_ack` 从预定到达时刻计时，包含客户端等待与加密证据生成。`request_to_ack` 统计发出请求到收到有效确认的时间。通过 TLS 和注册节点鉴权提交 HTTP、SSH 和 Redis 观测，约占 70%、20% 和 10%。Redis 观测经过与 HTTP 共用的节点入口。
- 每段并行读取概览、指标与工作流列表。指标分别记录两卷 WAL 逻辑帧数和待检查点帧数的采样峰值，以及检查点错误。大文件可能包含已经回写、可供复用的空间。启动配对时先尝试被动检查点。后台在持锁后重新核对小尾帧，再决定是否补一次被动检查点。长读事务仍能保留快照。每卷 32 MiB 的文件保留上限只在日志可重用时生效。P99.9 附带样本数与最大值。样本少于 1,000 时，P99.9 可能等于最大值。
- 演练将节点限流设为每分钟 10,000 个请求，并为历史保留量之外的新写入预留空间，便于在两节点夹具中测服务器和磁盘容量。部署的实际节点配额、证据大小、任务密度及网络往返时间可能改变结果。突发阶段的重试拒收和客户端丢弃分别报告。稳态必须接纳全部输入并成功读取管理接口。可传入 `-min-steady-eps`、`-max-steady-p99`、`-max-recovery-time` 应用现场预算。最后一项包含主动模拟的断线时间。
- 用 `-primary-root` 和 `-replica-root` 指向已经挂载的独立存储来做现场验收。程序只创建和清理它自己生成的随机目录。两处父目录不同并不能证明物理故障域独立。机器压力和卷配置应随出具的结果记录。

## 故障与对账

1. 在并发请求期间移走副本路径。要求 `/readyz` 与新的写入均返回 503。记录写入提示的重试间隔及故障边界的确认和未确认请求。未确认请求原样持久入队。
2. 两个节点在断线窗口内写入合成观测并重开持久队列。演练从默认 30 秒到 30 分钟使用同一流程。将 `-production-outage 30m` 传给程序可执行半小时断线验收。
3. 强制结束控制进程，隔离原主库目录，保留副本 WAL，并从副本恢复到空目录。扫描恢复库的审计和加密证据。对账此前确认的 ID，并核对请求指纹与密文摘要。边界处可能已有完整提交，只接受内容匹配的记录。
4. 重新配对新副本，两个节点补传，重放一条失去回应的已确认记录，然后确认一个新的实时事件。报告从断线到最终对账的 RTO、从着手恢复到对账的时间、补传吞吐、此前确认缺失、持久入队缺失、重复行及内容不符。任一数据完整性差异都会使演练失败。
5. 记录上述 RTO 后停止控制进程，单独从重新配对的副本恢复到另一个空目录。再次检查全部证据可解密、审计链完整、事件 ID、请求指纹和密文摘要匹配。只有全部通过才会写入 `post_replay_replica_verified=true`。这次独立复验的耗时记为 `post_replay_replica_verify_ms`，单独列出，避免扩大前一次故障恢复时间。

这个演练模拟卷路径不可达、进程被杀和主库丢失。物理断电、两卷同时故障和真实 WAN 需要单独验证。

## 现场验收的证据要求

在隔离的 Linux 验收主机给上面的命令增加以下参数，任何路径都应指向专用的空工作区。

```sh
-primary-root /mnt/lab-primary -replica-root /mnt/lab-recovery -require-distinct-devices
```

程序在造数前沿 sysfs 回溯分区及映射设备。共享底层盘、不可追踪的 overlay、无法识别的虚拟盘和缺失的 sysfs 信息均会阻断运行。只有通过此项检查才会写入 `disjoint_block_devices_verified=true`。不同块设备仍可能位于同一物理盘、云存储池、电源或控制器。上线前由现场核对脱敏的设备标识、卷映射及故障域。

1. 在第三台独立主机留存请求 ID、指纹、密文摘要、确认时刻及已持久入队的记录。先做无故障对照，再在授权窗口内分别做主卷失效、仅副本离线和控制主机断电。真实断电要有独立电源控制记录、掉电前后启动标识及文件系统日志。模拟删除路径和强杀进程只能记作软件演练。
2. 使用获批的生产 WAN 测试租户和隔离的两端节点。同步时钟，记录实际往返、丢包、重连、限流和重试。至少保留稳态、突发、断网、重连补传期间的实时写入以及积压清零后的稳态。此工具使用回环 TLS，不能将其报告标记为 WAN 结果。
3. 每一轮都核对确认集合、排队集合和恢复库。任何确认缺失、重复、内容不一致、审计断链或证据不可解密都阻断切换。单列恢复开始至对账完成、故障至对账完成两个区间，按预先批准的现场预算判断。流程及离线回执工具见[恢复手册](../../docs/recovery-operations.md)。
