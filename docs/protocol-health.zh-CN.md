# 节点协议运行状态

管理员或审计员可在“运营报告”中展开“协议运行状态”，选择一个已注册的 HTTP 采集节点，查看该进程最新的 MCP、Redis、FTP、MySQL、SMTP、Telnet 和只读状态服务数据。旁边的“监听器流量快照”可以核对连接、字节与持续时间。“Agent 隔离队列”是单独的网关汇总。三个面板共用一次私有健康读取，与报告日期筛选独立。下载的 JSON、HTML 运营报告不包含这些实时样本。

## 部署和确认

1. 使用独立注册的 HTTP 采集器和支持本扩展的中心。保留节点自己的身份、管理地址与证书配置。旧共享身份、SSH 采集器和 Agent 网关均无法提交本组计数。
2. 沿用原有配置。MCP 使用 `TRAP_MCP_ENABLED`。附加服务各用 `TRAP_REDIS_PORT`、`TRAP_FTP_PORT`、`TRAP_MYSQL_PORT`、`TRAP_SMTP_PORT`、`TRAP_TELNET_PORT`、`TRAP_STATUS_PORT`。端口为 0 时该服务关闭。状态服务需要已校验的本地 `TRAP_STATUS_TEMPLATE_FILE`。查看面板无需额外开放端口、启用服务或配置外部平台。
3. 首次心跳用于协商，等下一次成功心跳后刷新。正常同步的默认间隔是 5 秒，失败时有退避。观察新鲜度，再确认所选节点和服务启用状态。MCP 启用表示路由已配置，附加服务启用表示监听器已绑定。访问策略暂停、网络不可达或客户端提前离开均可能使业务不可用。
4. 命令行采集器可读取私有 `GET /api/v1/health` 的 `readings.nodes[节点名].protocol_health`。监控系统使用已有的 `monitor` 只读服务账号，配合 `X-Sahara-Service-Role: monitor` 限定作用域。私有 `GET /metrics` 也支持这个作用域。不要向公共面板转发整份管理健康响应。公共 `/healthz` 和 `/readyz` 不提供协议计数。

可以先在采集器本机核对回环端点 `/_sensor/healthz` 的 `mcp` 和 `lure_protocols.listeners`。本机附带的状态模板诊断不会复制进心跳。中心只接收下文的固定投影。

## 新鲜度与重启

| 状态 | 解释 | 建议 |
| --- | --- | --- |
| `fresh` | 同一注册代次收到合法快照，接收后尚未满 90 秒 | 查看 `reported_at` 和 `summary`。其中零值只描述该进程截至采样时的观察。 |
| `unknown` | 未协商、缺少本轮字段、注册已轮换、中心重启，或本次读取早于并发到达的新样本 | 核对 HTTP 节点和双方版本，等待下一次成功上报。不要当作零流量。 |
| `stale` | 距中心接收已满 90 秒 | 仅保留接收时间，隐藏计数。检查节点心跳、时钟和中心连通性。 |
| 节点无 `protocol_health` 或 `readings` 不可用 | 可能已撤销、中心版本较旧或健康查询失败 | 核查注册表及数据库健康。缺失的样本不能补零。 |

`reported_at` 是中心接收时间，单位为 Unix 秒。中心仅在内存中按节点和注册代次保留最后一个样本。有效 HTTP 心跳省略本扩展会撤下先前样本，其他角色心跳不会延长或清除它。轮换后旧代次样本不再可见。撤销节点不展示协议数据和相应指标。重启中心后等待重新上报。重启探针后活动数和累计量重新开始。

短暂断线期间同一进程仍继续累计，恢复后可以看到新总数。不会补传每个时间点，无法恢复重启前尚未上报的增量，也不能从两次采样推出期间的并发峰值。这里没有历史时间序列、事件级回放或可补算的全站吞吐率。请勿把不同节点、角色、代次或服务的分母混算。

## 先分清计量单位

每个 `summary.services` 项都有 `protocol` 和 `enabled`。未启用项的所有能力均为假且计数均为零。启用的服务按支持范围解释字段。

| 字段 | 含义 |
| --- | --- |
| `accepted`、`active`、`rejected` | TCP 接入累计数、当前活动连接数、连接容量或策略拒绝次数。已接入后才拒绝的连接也计入接入累计。 |
| `commands`、`refused` | 完成基本分帧和策略检查的命令数，以及本地协议拒绝数。MySQL 在首条命令前处理问候，因此存在零命令但有拒绝或登录记录的连接。 |
| `limited`、`malformed`、`timed_out`、`io_errors` | 因协议预算、帧错误、截止时间、其他读写错误而结束的交互。与普通命令拒绝分别统计。 |
| `login_records` | v1 表示 Redis、FTP、MySQL、SMTP 这四类协议有登录计数字段。普通只读操作不创建登录事件。单独开启 [SMTP STARTTLS](smtp-starttls.zh-CN.md) 后认证拒绝只计汇总，登录记录列保持零。TLS 升级结果仅在本机 `lure_protocols.smtp_starttls` 查看。 |
| `catalog`、`negotiations` | Telnet 和状态服务的只读目录能力。协商次数仅适用于 Telnet。 |
| `help`、`status`、`list`、`show`、`version`、`quit` | 只读查询分类。这里的 `version` 是版本查询次数，未包含模板版本值。 |
| `navigation`、`phase`、`next`、`prev`、`boundary` | 是否支持有限状态导航、阶段查询、前进、后退、触及边界。边界拒绝也计入 `refused`，不能再相加。 |

### 记录结果

四个支持登录观察的服务与 MCP 各自报告这三个互斥结果。它们反映当次处理能够确认的最强持久化边界。

- `recorded` 表示已得到中心确认。
- `queued` 表示仅确认本地持久队列已接纳。稍后补发成功不会回写这个历史分类，也不会增加一次新的观察。当前积压请查看队列深度。
- `record_errors` 表示未能确认任何持久接纳，包括证据封装或队列写入失败。优先核查磁盘、队列容量和本机诊断。不能由这个计数断言某个具体事件丢失。

只读 Telnet 和状态服务不使用登录观察。这两个服务的记录结果不显示为已记录的零条登录。监听器流量、命令、登录事件和 MCP 操作各有自己的计量单位。不要将它们相加或从命令总数中直接减去登录记录数来计算只读成功量。

## MCP 能力与用量

启用时 `summary.mcp` 声明会话入口 `protocol_version=2025-11-25` 和独立只读入口 `readonly_version=2026-07-28`。资源、提示模板和订阅均已声明。会话入口支持既有合成工具目录，独立只读入口 `readonly_tools=false`。关闭时版本为空、能力标记为假且 `counters` 为空对象。协议细节见[会话入口](mcp-compatibility.zh-CN.md)和[只读入口](mcp-readonly.zh-CN.md)。

操作分类只计通过方法及参数校验、进入原有观察记录路径的请求。两个入口的同名操作合并。它们不能证明最终响应已写出、读到或生效。无效 HTTP 请求、进入观察路径前的拒绝、暂停期间的被动 HTTP 记录各有其他处理路径。

| `mcp.counters` 分组 | 解释 |
| --- | --- |
| `initialize`、`tools_list`、`tools_call`、`resources_list`、`templates_list`、`resources_read`、`prompts_list`、`prompts_get`、`subscribe`、`unsubscribe`、`discover`、`listen` | 已校验的固定操作次数。没有动态方法名、工具名、资源 URI 或提示参数。 |
| `recorded`、`queued`、`record_errors`、`rpc_errors` | 前三项包含既有观察路径中的 POST、GET 通知流与 DELETE 会话结束。通知、错误等可能有记录但没有对应的业务操作计数。`rpc_errors` 仅计进入该路径前已知的协议或工具参数错误。 |
| `sessions`、`session_limit`、`sessions_refused`、`subscriptions`、`subscription_limit_per_session` | 未过期会话、容量、创建拒绝、当前资源订阅数及单会话上限。 |
| `reads_active`、`read_limit`、`read_limit_per_session`、`feeds_active`、`feed_limit` | 活动读取和通知流共享的总量及上限。只读入口的活动量已包含在对应总量中。 |
| `reads_refused`、`reads_conflicted`、`reads_timed_out`、`reads_disconnected`、`reads_cancelled`、`cancellations_ignored` | 会话读取的拒绝、冲突、超时、断开和取消处理。 |
| `streams_started`、`streams_completed`、`streams_interrupted`、`progress_sent` | 会话入口 POST 事件流与进度通知。 |
| `feeds_started`、`feeds_refused`、`feeds_conflicted`、`feeds_resumed`、`resource_updates_sent`、`resource_updates_replayed`、`feed_write_failures` | 会话入口 GET 通知流。重放属于已发送更新的一部分。 |
| `readonly_reads_active`、`readonly_feeds_active`、`readonly_feeds_per_source` | 独立只读入口的活动读取、通知流、固定的单来源流上限。没有来源或来源分类。 |
| `readonly_accepted`、`readonly_rejected`、`readonly_refused`、`readonly_acknowledged`、`readonly_updates`、`readonly_completed`、`readonly_write_failures` | 独立只读入口的接纳、协议校验拒绝、容量拒绝、监听确认、更新、正常完成和写失败。部分拒绝与 RPC 错误描述同一次请求。 |

## 心跳协议和容量

注册 HTTP 采集器先发送原有心跳。只有 `POST /internal/v1/heartbeat` 成功并返回 `status=ok` 及数字 `protocol_health_version=1`，才在后续心跳携带 `protocol_health`。它与 `listener_traffic_version` 和 `pilot_counters_version` 分别协商。中心主动降级时，若携带协议扩展的心跳得到 422 或 413，采集器先只剥离这项并重试一次，保留队列、流量及试点字段。旧扩展仍得到 422 时才按原有逻辑继续回退。权限错误和网络错误不会触发这种重试。

版本 1 的结构见 [ProtocolHealth](../internal/model/protocol_health.go)。扩展最多 8 KiB，整份心跳仍限 16 KiB。客户端发现整包过大时省略协议扩展。服务数组固定为 Redis、FTP、MySQL、SMTP、Telnet 和状态服务六项，顺序固定。所有必填字段、类型、数值上限、MCP 版本、能力组合和服务名都经过校验。字段缺失、重复、额外字段、错误大小写、空值或未知服务会被拒绝。同时提交监听器或工作流摘要时，服务启用集合与 MCP 开关必须一致。值超出 53 位安全整型范围时拒绝，不做截断。

中心以注册身份绑定节点及代次。该扩展没有独立存储、请求正文、来源地址、凭据、客户端或会话标识、工具参数、模板标识、模板摘要、文件名或自定义标签。健康样本由节点自行报告，无法替代签名证据、可用性探测或审计。

## 私有指标

全部使用 gauge。仅保留现有注册节点名 `node` 以及固定的 `protocol`、`field` 或 `feature`。不要把进程累计量当作跨重启单调递增的时间序列。

| 指标 | 使用建议 |
| --- | --- |
| `sahara_protocol_report_fresh` | 仅当值为 1 时读取能力和计数。 |
| `sahara_protocol_timestamp_seconds` | 最近接收时刻。无样本时省略。 |
| `sahara_protocol_enabled` | 每个有效节点的 MCP 与六项附加服务启用标记。 |
| `sahara_protocol_feature` | 仅列已声明的能力。支持 `resources`、`prompts`、`subscriptions`、`tools`、`readonly_endpoint`、`login_records`、`catalog`、`navigation`。 |
| `sahara_protocol_value` | 每个已启用协议的适用字段。例 `sahara_protocol_value{protocol="mcp",field="record_errors"}`。不适用项不生成序列。 |

### 回归验证

```sh
go test -p 1 -count=1 -run '^TestProtocolHealth|^TestListenerTraffic' ./internal/model ./internal/sensor ./internal/lureproto ./internal/control
go test -p 1 -race -count=1 -run '^TestProtocolHealth' ./internal/model ./internal/sensor ./internal/lureproto ./internal/control
go test -p 1 -tags mcpsdk -count=1 -run '^TestMCP.*SDK$' ./internal/sensor
```

最后一条需要已安装的 Python MCP 客户端和 `MCP_NODE_MODULES` 指定的 Node SDK 目录。未配置时跳过的客户端不能计作通过。详见[客户端验收说明](mcp-compatibility.zh-CN.md)。

测试仅使用临时合成数据与本机回环。中心联测同时绑定六种服务，对五个服务发起只读查询，保留 MySQL 空闲样本，核对 MCP 发现请求本身只生成一条既有观察。另有单独的记录结果、断线、拒绝、过期、轮换、重启和字段约束测试。未验证公网可达性、大型节点群容量、外部监控系统持续抓取或真实运营效果。
