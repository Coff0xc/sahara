# E22 四子进程混合故障与写入权交接

[混合演练](../../internal/regional/process_mixed_test.go)复用[双 API 进程](process-api.zh-CN.md)的回环 TLS、独立连接池和[双工作进程](../../internal/regional/cluster_test.go)的真实数据库事务。旧契约分别验证两类故障。新增契约让两类进程同时参与同一次故障，核对事务提交、客户端重试与消费位置。原 HA 逻辑、业务配置和表结构不变。

## 复现

只在隔离实验机使用已缓存的 Go 依赖。Windows 使用 PowerShell 7 和仓库的私有临时目录运行器。`$bin` 为可信本地 PostgreSQL 可执行文件的绝对目录。回环数据库由启动器新建，禁止使用现有集群、生产地址或真实事件。

```powershell
$env:GOROOT = go env GOROOT
$env:PATH = (Join-Path $env:GOROOT bin) + ';' + $env:PATH
$env:GOTOOLCHAIN = 'local'
& ./scripts/test-windows.ps1 -Packages @('-v','-count=3','-run','^TestRegional(Cluster|ProcessAPI|MixedProcesses)$/^SQLite$','./internal/regional')
go vet ./internal/regional
python -B scripts/test_regional_postgres_test.py --bin "$bin" -v
python -B scripts/test_regional_postgres.py --bin "$bin" --mixed-processes
```

`--mixed-processes` 与 `--cluster`、`--process-api`、`--history`、`--smoke` 互斥。各组单独启动，传入 `--bin` 的同一安装目录可以复用。每次数据库目录、回环端口与口令独立。核对启动器退出码、父测试 `TestRegionalMixedProcesses` 及 SQLite、PostgreSQL 两个子测试的 PASS，还有停止和清理确认。跳过任一后端不计双库通过。

## 证据核对

| 时点 | 应核对的状态 |
|---|---|
| 任期 1 建立 | 两个独立 API 进程共享试用状态。第一次事件提交只建立一条案件修订，消费位置 0。 |
| 工作器事务未提交 | 第一工作器持有代次 2，已暂存第一条回执。第二工作器已启动并等待接手。两个 API 读取同一已提交状态。父进程核对四个不同子进程号，并从两条独立管道收到实际 HTTP 处理入口信号，一条是新事件，一条是重复事件。此时第一笔回执仍不可见。 |
| 中断与重试 | 第一工作器提交前以 41 退出，代次 3 从位置 0 开始，提交第一条回执后以 42 退出。首个 API 持久化第二个事件后未返回应答，以 44 退出。三个数字是预期退出码，不要求三者按数字大小依次退出。幸存 API 重新提交两笔都得到原应答，改写同号内容被拒绝。 |
| 消费恢复 | 父进程核对位置 1、待处理 1，取得代次 4。先前代次 3 的工作器以原身份重新启动，其过期确认和争抢活动租约均被拒绝。代次 4 只推进到位置 2 一次。 |
| 冻结和接管 | 事件 3 到达后旧切点失效。冻结时两端停写，合成见证移交至任期 2。旧 API 返回 409，旧执行者不能确认事件 3。新 API 重试事件 3 并提交、重试事件 4。代次 7 从位置 2 继续，不允许跳过或重复确认。 |
| 停机复核 | 按序逐条核对事件号与回执代次 3、4、7、7。最终位置 4，事件 4，案件修订 1，待处理 0。两个服务停止后重新读取完整切点应一致。 |

首次双库联测的 SQLite 子测试用时 3.78 秒，PostgreSQL 子测试用时 4.06 秒。`elapsed_ms` 单独测量从首批工作器启动前到恢复位置 2 的耗时，包含租约等待。该数值不代表生产接管时间。每个 API 子进程只接受回环 TLS 测试请求，故障触发和时序控制只经过父子管道。

## 失败与回退

任一进程未到达约定时点、切点不一致、旧任期仍可写入或清理未确认，均中止验收并保留完整日志。停止状态不明时保留私有目录，由保管人确认该轮进程和目录身份。不得手动操作其他数据库服务。撤回本演练可恢复原启动器和测试夹具，保留既有两个独立契约和过程证据，无生产回滚或数据库迁移。此项验证仅覆盖同机合成数据，区域物理切换另见[区域联测](regional-integration.zh-CN.md)，现场独立故障域及仲裁仍需另验。
