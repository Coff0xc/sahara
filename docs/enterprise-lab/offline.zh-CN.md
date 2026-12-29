# E15 本地断联与恢复演练

`offline` 仅接受合成演练输入。它在新建私有临时目录运行 SQLite，不访问任何站点、不使用客户凭据、不修改现有传感器缓存。检查点用于验证恢复次序和队列确认语义。报告中 `simulated_time` 恒为真，`field_authorized` 恒为假。

## 运行样例

```powershell
Get-Content -Raw -Encoding utf8 eval/enterprise/offline.synthetic.json | go run ./eval/enterprise offline
```

样例引用 E14 合成基线摘要和站点归属。输入时间推进 24 小时，总部链路中断期间站内授权、写入权威和 30 小时离线预算仍有效。第 2 步及第 6 步实际关闭并重新打开检查点库。重连先核对撤销、权威代次与目标版本，接着按顺序确认摘要和回执。重复确认不会消费下一项。队列清空并观察 30 秒模拟时间后返回 `review_only`。命令不会自动推广。

| 报告字段 | 含义 |
| --- | --- |
| `checked_at`、`confirmed_at` | 本机检查时刻、合成场景的上次可信授权时刻。两者不可混算。 |
| `link` | `hq_lost` 为总部失联，`region_lost` 为地区失联，`center_lost` 为站点中心与运行节点失联，`online` 为链路已通。 |
| `ack_cursor`、`pending`、`next` | 已连续确认的最后序号、未确认数量和下一个可复核的摘要引用。队列只保存获准的摘要或回执编号及摘要值。 |
| `phase`、`reason` | 本步的演练结果和暂停原因。`reconciled` 表示本次已核对身份、撤销及版本。`replay_pending` 仍待补齐，`settling` 正在观察，`review_only` 表示可以交人工复核。 |
| `local_alerts_allowed`、`cache_mode` | 本步是否允许本地告警、中心失联时的保守缓存状态。未生成任何真实告警。 |

输出退出码 0 表示演练进入可复核状态，1 表示出现暂停或尚未恢复，2 表示输入、存储或输出失败。`go run` 会包装非零退出码，自动化区分失败原因时使用已编译的工具。

## 安全与恢复规则

- 有效期、站点权威租期和最长离线时长各自约束可执行动作。任一边界到达即停。时钟不可用或回拨时暂停，重新核验前不得启用断联自治。
- 本地紧急停用和同一站点、同一权威代次的撤销优先于过期、旧版本、时钟和回执。停用标记跨重启保留，本工具没有解除动作。远端失联时不能保证立即收到撤销。
- 以实际可用空间与输入模拟值的较小者检查余量。容量不足、错序确认、摘要不符和跨范围授权都不推进确认游标。模拟值不会给本机增加可用磁盘。
- 节点失联沿用 `model.PolicyReceipt.Valid` 的限制，演练仅将最多五分钟且未过期的保守缓存标为观察。实际传感器仍由现有认证缓存、实时策略和健康检查决定，不延长生产时限。
- 重连须独立提交 `gateway_check`，不能在同一步夹带确认。仅允许与本地批准快照相符的权威、版本和摘要。回执序号、类别与摘要必须等于队首，不能跳过缺项。
- `OpenOffline` 要求独立私有目录、专用密钥及与初始快照一致的授权。仅首次使用独占创建。续用时拒绝缺库、错误密钥、检查点篡改和跨站绑定。每次重开都清除上次在线核验及稳定时间。待确认项和游标在 SQLite 同一事务提交，保存独立的 HMAC 校验值。
- 命令行仅在单次演练内复用该库，退出时清理本次临时文件。对账留存应在受控目录保留合成输入和输出。回退时停用演练工具即可，无需迁移生产库。检查点认证不能替代独立长期防回滚水位或真实网关签名。

## 复现结果

```powershell
& scripts/test-windows.ps1 -Packages @('-v','-run','^TestOffline','-bench','^BenchmarkOfflineCheckpoint$','-benchtime=100x','./internal/federation','./eval/enterprise')
& scripts/test-windows.ps1 -Packages @('-v','-count=3','-run','^TestOfflineInterruptedWrite$','./internal/federation')
& scripts/test-windows.ps1 -Packages @('-v','-cover','-run','^Test(Offline|Region)','./internal/federation','./eval/enterprise')
```

2026-12-29 本机 Windows amd64、Go 1.27.5，6 项断联测试通过。100 次无新排队项的本地检查点提交测得 4591769 ns/op。该值只描述当前主机的合成事务。子进程在第二笔确认事务尚未提交时直接退出，连续三轮均恢复到游标 1、待确认 1，重试后游标 2、待确认 0。另测了授权先到期、时钟回拨、低盘、错误代次、错误回执、紧急撤销、数据库写入故障及检查点损坏。

本次实验只验证本地进程异常退出和合成时间线。尚未进行硬件断电、真实 24 小时断网、跨地区网关同步、真实补签及现场值班验证。现有线上采集和推送路径尚未采用本演练状态机。
