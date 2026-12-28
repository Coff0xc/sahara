# 拆分站点的控制中心中断验收

这是显式开启的本机演练，使用同一个已核对摘要的候选程序创建三个独立服务进程。一个 HTTPS 控制中心和两台拥有独立身份、部署目录、队列及端口的 HTTP 采集节点，全部只监听 `127.0.0.1`。测试生成一次性密钥和 TLS 根，不读取真实站点，也不连接外部服务。此测试覆盖单机多进程和真实 SQLite 持久化。跨主机网络、断电和磁盘损坏需要另行验收。

## 如何执行

使用配套版本的仓库源码、已备齐依赖的 Go 环境、可信候选程序、空闲的私有临时目录及独立的私有报告目录。密钥与合成数据只限本次测试工作目录。Windows 的临时目录和报告目录必须使用受限 ACL。Unix 使用 `0700` 目录且所在卷允许启动自有程序。报告必须是尚不存在的 `.json` 文件。摘要为从可信发布记录独立核对的 64 个小写十六进制字符。测试会验证源程序和本次私有副本，只运行副本。

先在仓库根目录执行 40 秒短测，验证环境、队列回放和进程清理。PowerShell 示例需要先设置本次演练的实际绝对路径和可信摘要。

```powershell
$env:TEMP = 'C:\private\drill\tmp'
$env:TMP = $env:TEMP
$env:GOTMPDIR = $env:TEMP
$env:GOPROXY = 'off'
$env:SAHARA_SPLIT_BINARY = 'C:\private\release\sahara-windows-amd64.exe'
$env:SAHARA_SPLIT_SHA256 = '<核准的候选程序摘要>'
$env:SAHARA_SPLIT_OUTAGE_SECONDS = '40'
$env:SAHARA_SPLIT_REPORT = 'C:\private\drill\reports\split-short.json'
go test ./internal/app -run '^TestSplitSiteOutageAcceptance$' -count=1 -timeout 7m -v
```

短测通过后保持同一个候选和摘要，改用新的报告文件。正式验收要求完整经过 1800 秒，运行时禁用睡眠和休眠。

```powershell
$env:SAHARA_SPLIT_OUTAGE_SECONDS = '1800'
$env:SAHARA_SPLIT_REPORT = 'C:\private\drill\reports\split-1800.json'
go test ./internal/app -run '^TestSplitSiteOutageAcceptance$' -count=1 -timeout 36m -v
```

Linux 示例同样需设置真实且受信的绝对路径及摘要。环境变量仅对这一条命令生效。短测时同步更改秒数和报告文件名。

```sh
TMPDIR=/private/drill/tmp GOTMPDIR=/private/drill/tmp GOPROXY=off \
SAHARA_SPLIT_BINARY=/private/release/sahara-linux-amd64 \
SAHARA_SPLIT_SHA256="$APPROVED_SHA256" \
SAHARA_SPLIT_OUTAGE_SECONDS=1800 \
SAHARA_SPLIT_REPORT=/private/drill/reports/split-1800.json \
go test ./internal/app -run '^TestSplitSiteOutageAcceptance$' -count=1 -timeout 36m -v
```

未设置这四个 `SAHARA_SPLIT_*` 变量时测试会跳过，跳过不能作为验收结果。设置不全、程序摘要不符、输出路径不安全或目标已存在时拒绝运行。每次演练都应使用新的报告路径。避免把变量长期写入系统环境。

## 实际流程

1. 只在临时回环地址启动控制中心，校验一次性 TLS 根及就绪响应。通过真实批量注册和激活流程准备两套设备身份。各自安装节点，启动两个独立采集进程。
2. 每节点预热一次 `GET /api/status`。核对正常响应、中心中一条新事件及空队列。随后终止本次测试创建的中心子进程，确认 TLS 就绪不可达且端口可重新占用。
3. 以 10 秒固定间隔对每节点各发一次相同的无参读取。记录响应状态、队列中实际新增的事件 ID、被动采集标志和容量拒收计数。不手工写入队列，不注入模拟积压，不替采集器重试。中断期间预期页面返回 503，是否持久接纳需单独核对。
4. 中途依次终止并重启两个自有采集进程。按需要调用 `fleet doctor --recover` 验证和恢复已提交 WAL，再核对重启前后的 ID 集合和被动标记完全一致。两台节点均须继续接纳。未完成中断时长或采样偏离计划超过 5 秒均判失败。
5. 重新启动原 TLS 中心，等待产品自身的后台回放。核对两份队列排空、中心事件与原 ID 一致、请求指纹存在、证据和节点关联正确、SIEM 位置存在且不重复。每节点再发一次正常读取，确认新增两条不同的事件。静置 6 秒后再次核对事件集合和空队列，最后停止本次拥有的子进程。

## 报告判读

文件 `sahara-split-outage-v1` 不输出节点名、路径、端口、原始 ID、请求、凭据或证据。计数和候选摘要仍应按内部验收数据保管。

- 正式验收需同时核对测试成功、候选程序摘要、`passed=true`、`full_1800s_accepted=true` 及 `center_offline_ms>=1800000`。40 秒短测永远不能替代长测。
- 长测每台节点应有 180 次中断期读取，`persisted_ids` 与 `outage_reads` 相等，`capacity_refusals` 和 `unattributed_reads` 均为零。`outage_http_503` 表示业务回复不可用。`passive_ids` 表示原始事件标明了被动采集，最终队列深度需为零。
- `rpo_missing_persisted_ids` 按已持久接纳的唯一 ID 计缺失数。它不代表时间型 RPO，也不包含无法确认或拒收的请求。`missing_warmup_ids`、`duplicate_rows`、`unexpected_rows` 也应为零。新增事件以独立 ID 校验，不能仅靠总行数抵消重复和缺失。
- `restart_to_storage_ready_ms`、`restart_to_backlog_reconciled_ms` 和 `restart_to_new_events_verified_ms` 分别从中心重启尝试开始，量到存储就绪、积压对账完成和恢复后两次新事件确认。最后一项作为本演练的业务恢复时间。`outage_to_new_events_verified_ms` 还包含计划内中断。均为本次观测值，不能直接当作 SLA。
- 中间故障会中止后续步骤。`last_phase` 标识最后阶段，未取得的关键时长和对账值为 `null`。失败时只保留截至中止的观察，不据未运行的步骤推断零损失。信号中断或系统故障可能导致报告缺失，应先核实测试进程及临时材料的状态。
