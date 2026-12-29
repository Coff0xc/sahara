# E09 事件信封和本地对账

本次提供已落库事件的受控查询、合成事件的流式回放，以及 E18 多站恢复子实验。原采集接口、已签名原件和生产统计口径保持原样。v2 真实活动来源接入仍待完成，未签发客户现场结论。

## 核对一条站内记录

配置并确认 E06 站点目录，使用已有认证请求 `GET /api/v1/enterprise/events/{event_id}`。普通交互使用小写 UUID，SSH 关闭记录使用事件检索返回的 `ssh-close-` 前缀。接口不接收查询参数。启用区域策略后，仅站点分析员的 `investigate` 与 `observations` 授权组合可查。未启用区域策略时沿用管理员和分析员访问限制。

服务端先核对本地绑定，再在同一读取事务校验数据库归属和查询记录。返回 `Cache-Control: no-store`。审计写入失败不返回事件。未绑定站点、未知事件、跨站请求和非法编号均有独立错误。响应无地址、源标识、会话密钥、密文、响应正文或身份映射。查询结果只用于站内调查，跨区传输仍须授权。

| 输入 | v2 投影 |
| --- | --- |
| E06 初始目录摘要和首条审计链散列 | 结合企业及站点派生 `site_lineage`，恢复时更换 SIEM 流号不更换谱系。首版目录和审计链必须一并保留。 |
| `events`、`requests` | 沿用事件号、原请求摘要、接收时间、已有动作白名单。没有摘要的旧记录省略字段。 |
| `ssh_lifecycle` 关闭记录 | 事件号去除显示前缀，同时保留现有观察和接收时间。 |
| 证据或连接记录 | 有关联记录时保留证据引用和已知节点，不凭传感器名称猜测节点。旧库不借用现任节点代次和安全区。 |
| 风险决定 | 仅当存在对应行时返回 `decision_ref` 以便站内定位。风险分数不等同于告警。 |
| 旧格式缺失的来源、结果和时钟质量 | 显式返回 `unknown`。未知的观察时间、代次、对象修订等字段省略。 |

## 流式回放

在仓库根目录用 PowerShell 运行以下合成样例。每行必须是单独的 JSON 对象。

```powershell
$old = '{"event_id":"fe38cb04-b16a-4bd3-ab21-92d8d38a9a4e","sensor_id":"node-01-http","session_key":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","peer_ref":"bbbbbbbbbbbbbbbbbbbbbbbb","transport":"http","target":"status","method":"GET"}'
$next = '{"version":2,"origin":"inspection","observed_at":"2026-01-01T00:00:00Z","received_at":"2026-01-01T00:00:01Z","clock_quality":"synchronized","clock_error_ms":20,"result":"success","observation":' + $old.Replace('fe38cb04','fe38cb05') + '}'
@($old,$old,$next) | go run ./eval/enterprise events synthetic/apac/site-a/local initial
```

最后一行应包含 `complete=true`、`accepted=2`、`replayed=1`、`quarantined=0`、`visitors=0` 和 `alerts=0`。旧格式沿用原 `model.Observation` 校验，摘要与现有引擎及 SSH 生命周期一致。v2 包裹原观察，补充来源、两类时间、时钟质量、毫秒误差、结果及可选的对象修订。时钟质量为 `unknown` 时省略误差。时间输出统一为 UTC。

- 命令行提供整个输入流的固定站点和谱系。单条数据不能指定企业、区域、代次、访客标识或告警。仅接受 `operations`、`inspection`、`test`、`generation`、`exercise`、`unknown`。离线输入自报 `interaction` 会失败。
- 服务端适配方法 `RecordVerified` 仅供完成身份、证据和活动来源校验的受信调用方使用。只有已确认的业务交互可贡献访客和告警，分别按真实源引用和告警号去重。该方法尚未接管原采集器。
- 企业、站点、谱系和事件号确定唯一记录。接收时间改变仍返回首次结果。观察内容或来源改变时输出冲突摘要，不替换首条，不写真实告警或访客。相同站点谱系变更区域归属须经迁移，不能用新范围读取旧回执。
- 每行上限 1 MiB，每次最多 100000 个不同事件。命令只保留进程内对账状态，重启需从首行重放同一批准文件。丢弃没有完整结尾的输出。输出仍属于站内资料，应存放在受控目录。
- 编译产物退出码 0 表示成功，1 表示有隔离冲突，2 表示输入、输出或容量异常。`go run` 会包装非零退出码，自动化区分错误时直接运行编译后的程序。

## 本机验证和回退

```powershell
& scripts/test-windows.ps1 -Packages @('-v','-cover','-run','^(TestEventLegacyAndActivity|TestEventReplayIsolationAndRecovery|TestEventInvalidOrUntrusted|TestEventConcurrentRetry|TestEventReplayCLI|TestEnterpriseEventProjection|TestEnterpriseEventAPI|TestEventMultisiteRecovery)$','-bench','^BenchmarkEventReplay$','-benchtime=1000x','./internal/enterprise','./internal/store','./eval/enterprise','./internal/control')
& scripts/test-windows.ps1 -Packages @('-v','-count=3','-run','^TestEventMultisiteRecovery$','./eval/enterprise')
```

2026-12-29，Windows amd64、Go 1.27.5，覆盖率模式 8 项通过。针对同一条合成记录的解码与重放基准 1000 次，38322 ns/op。该数字不含真实采集、数据库或网络成本。接口故障注入会出现一次存储错误日志，测试验证拒绝披露、修复后可查并验证审计链。

E18 子实验在单机新建 6 套独立成对 SQLite 库，每站登记 4 个同名节点，复用 4 个 UUID。首轮曾错误地假定物化即换流，现按暂存、验证审计、重置恢复身份、重开对账的顺序校验。独立 3 轮结果一致，每轮 24 个首次接收、40 次重放、32 次同号异内容隔离、30 次跨站拒绝。仅改动一个亚太站的目录，其他 5 站目录保持不变。欧洲两站从副本恢复并更换流号。真实访客和告警贡献均为 0。未演练广域链路、地区控制器、案件合并、现场负载或真实 24 小时断联。

回退可停止使用回放程序并切回原事件检索入口。未引入新的事件表或迁移，保留既有审计和证据。故障恢复须使用项目现有的受控备份流程，不应在活动库手工重置 SIEM 流。
