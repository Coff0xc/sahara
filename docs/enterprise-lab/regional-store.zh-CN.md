# E21 与 E22 区域事务和工作进程恢复

实验只使用独立空库、虚构站点和合成业务。`internal/regional` 是影子事务实现。它复用 E09 的 `EventScope`、`RecordVerified` 和现有 `model.Reply.Validate`。启动单机或现有中心不会创建影子库。当前只有定向验证使用 PostgreSQL 驱动，主程序没有增加 PostgreSQL 连接参数、外送或双写路径。

## 从空库复现

准备已具备 Go 1.27.5 和项目锁定依赖的私有工作副本。执行 `go test -count=1 -v ./internal/regional` 可验证 SQLite。未提供临时 PostgreSQL 条件时会**明确跳过**对应子项。验证两个后端必须执行下面的独立运行器。请使用本机获准且可信的 PostgreSQL 二进制目录，其中应包含 `postgres`、`initdb`、`pg_ctl`、`psql`。Unix 下使用普通用户，Windows 私有目录 ACL 要允许当前用户运行子进程。不要把客户数据库目录、地址或密码传入测试。

```powershell
$env:GOROOT = go env GOROOT
$env:PATH = (Join-Path $env:GOROOT bin) + ';' + $env:PATH
$env:GOTOOLCHAIN = 'local'
$bin = Split-Path -Parent (Get-Command pg_ctl -CommandType Application).Source
python -B scripts/test_regional_postgres.py --bin $bin --smoke
python -B scripts/test_regional_postgres_test.py --bin $bin -v
python -B scripts/test_regional_postgres.py --bin $bin
```

可直接把 `$bin` 设为独立工具目录的绝对路径。脚本剔除继承的数据库配置，创建全新私有临时目录，使用合成账号、随机一次性口令和 SCRAM，只监听回环随机端口。先核对启动记录、端口、地址和 SQL 结果，再运行测试。缺失任一子项、跳过或非零状态均不放行。结束时只停止本次临时实例，核对无运行中进程后清理。若无法确认停机要保留现场，只检查脚本报告的私有目录与对应进程。不要向其他服务发出停止指令。

## 事务边界

| v23 或 E09 的输入 | 影子库处理 |
|---|---|
| 企业、站点、恢复谱系 | `regional_sites` 单独锁定逻辑分区。另校验含行政区和驻留区的完整绑定。SQLite 先取得写权，PostgreSQL 使用站点行锁。 |
| 事件号、规范请求指纹、接收时刻 | `regional_events` 保留去除原始观察字段的事件信封和首次回复。信封内 `fingerprint` 对应原请求指纹。表中 `content_digest` 是 E09 内容摘要，用来判断重放。接收时刻和决策引用不得因重试覆盖。 |
| 传感器及会话键、会话号 | `regional_sessions` 以站点内二元组摘要和 UUID 双向绑定，维护事件数及末序号。原始会话键不进入影子库。SSH 生命周期有独立的 v23 数据结构，此适配器明确拒绝。 |
| 案件修订 | `regional_cases` 只接受下一修订，实验覆盖打开及撤销。原中心的完整案件详情、身份和审批历史仍留在源端。 |
| 审计和可靠待发 | `regional_audit` 和 `regional_outbox` 与业务变更同时提交。摘要链用于跨库比较，不能替代原有签名审计。`Check` 重算链、会话、案件与待处理数。重放也核对该行回复及前序记录。 |
| 任务确认 | `regional_receipts` 存储本地处理结果。只有有效站点、当前持有人、执行代次和下一位置全部匹配时才推进检查点。租约以数据库时间计算，写入端再次检查过期。没有外部发送。 |

当前控制布局为 `sahara-regional-shadow-v3`，允许专用空库及核验通过的 v2 影子库事务升级。v23 控制快照使用[独立预检](migration.zh-CN.md)和[隔离导入及物理主备复核](regional-integration.zh-CN.md)。不能把原控制库作为影子库打开。

## 故障验证与本次结果

2026-12-29 在 Windows amd64 使用临时 PostgreSQL 16.2 及项目已有的 SQLite 驱动，`TestRegionalContract` 的两个后端均通过。二十四路相同提交各产生一次有效变更。内容冲突、范围错误、会话双向映射冲突、过期案件修订和不符合原有回复契约的输入均拒绝。人为使待发表不可用后，新事件及会话增量均回滚，恢复表后可重试。

1. 初始三条事件、一项会话、两条案件修订和三条待处理记录，两个后端的业务链末摘要同为 `55c7fc1c8b98cda2e48063640e990d9546c6803a77af899ab0628295de45afc0`。
2. 第一个子进程在事务内写入接收记录后、提交前退出，退出码 41。独立连接核对仍有三条待处理。第二个进程在租约到期后重新领取，提交后、回执前退出，退出码 42。此时剩余两条。
3. 第三任从位置 1 接管，拒绝旧代次和跳号。两个并发请求竞争同一位置时只有一次生效。确认三条后待处理为零。另一站即使尚无接替者，过期持有人也不能提交。
4. 将已存回复改为格式仍合法的不同正文，重新核对和重传都失败。增加非预期列后无法按原布局重新打开。临时实例停止并核实清理。运行器另有四个检查，包含主动模拟 SQL 回读结果丢失后的停机和清理。

原始日志包括 `e21-pg-combined.log`、`e22-first.log`、`e22-session.log`、`e22-verified.log`、`e22-harness.log` 及 `e21-snapshot-verified.log`。不同开发步骤的摘要不同，最终以 `e22-verified.log` 为准。并发用例的耗时受启动和连接成本影响，不作为吞吐或区域接管目标。

## 处置与后续验证

发现不一致立即停止候选读流量及新任务领取，隔离候选副本，保留两方清单、链头、失败序号和原始输入。原中心继续作为唯一写入方。核对撤销与保全后，从最后一致的冻结点重建专用候选，重放并复核同一输入。不能把影子库中的“已处理”解释成实际接收方确认。

以上为早期独立事务实验。后续[双后端、双 API、交叠工作进程和三轮主备切换实测](regional-integration.zh-CN.md)已覆盖带撤销的 v23 历史、试用发布状态、规则游标、每实例计数与回切。跨主机独立故障域和仲裁仍待批准后验证。
