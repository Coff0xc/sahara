# Go 探针的 MCP 兼容范围

在已注册 HTTP 节点设置 `TRAP_MCP_ENABLED=true` 并重启。地址、节点身份和中心策略沿用 [MCP 入口](mcp.md)。合成数据取自节点当前的服务名称和构建版本。仅使用预定义内容，资源读取没有文件系统、外部 URL 或模型调用入口。

本文描述有状态端点 `/mcp` 的 2025-11-25 契约。需要新版无状态发现和只读订阅的客户端使用独立的 [`/mcp/readonly` 端点](mcp-readonly.zh-CN.md)。两个入口共用读取与通知流总上限。

## 客户端流程

1. 向 `/mcp` 发送 `initialize`。POST 使用 `Content-Type: application/json` 和 `Accept: application/json, text/event-stream`。服务端只协商 [2025-11-25](https://modelcontextprotocol.io/specification/2025-11-25/basic/lifecycle)。客户端在初始化正文里提议其他版本时，服务端返回自己支持的版本。无法采用该版本的客户端应断开。
2. 记录响应的 `Mcp-Session-Id`，后续请求带上该头及 `Mcp-Protocol-Version: 2025-11-25`。发送 `notifications/initialized`，收到空正文的 202。为了兼容已有客户端，同一会话允许省略版本头。重复的会话头、重复或不支持的版本头返回 400。
3. 可按下表完成发布复核。每个目录只含一页，无 `nextCursor`。现有 `tools/list` 和 `tools/call` 保留原有功能开关和审批边界。请求参数支持对象型 `_meta`。
4. 使用空正文的 `DELETE /mcp` 结束会话。服务端返回 204。随后使用该会话的调用或再次删除返回 404。客户端重新初始化即可开启独立会话。

| 操作 | 任务 | 支持范围 |
| --- | --- | --- |
| `resources/list` | 查看当前发布和复核清单 | `ops://staging/release` 与 `ops://staging/review` |
| `resources/read` | 提供 `uri` 读取资料 | 发布 JSON 含 `service`、`build`、`environment`、`record`、`checklist`、`review_window_utc`。清单为纯文本 |
| `resources/templates/list` | 获取构建记录模板 | `ops://staging/builds/{build}` 仅接受上一步返回的当前构建版本，可直接读取发布中的 `record` |
| `prompts/list` | 获取提示名称及参数说明 | `review_release` |
| `prompts/get` | 提供提示名称和参数 | `arguments.build` 必须等于当前构建版本。可选 `focus` 接受 `verification`（默认）或 `compatibility`。返回包含同一构建记录的嵌入资源和一段复核要求 |

## 选择响应格式和取消读取

上述五个只读操作和 `ping` 同时提供 JSON 与 POST SSE。每次 POST 仍需在 `Accept` 中明确接受两种媒体类型，权重均须大于零。只有 SSE 权重较高时才选用流式传输。权重相同或 JSON 优先时直接返回 JSON，初始化和现有工具仍返回 JSON。超过 4096 字节的 `Accept`、无效权重、缺少任意一种媒体类型或仅使用通配符会返回 406。

以下为同一会话中的合成示例。客户端发送各自独立的 HTTP POST，并沿用初始化取得的会话头和协议版本头。

```http
Content-Type: application/json
Accept: application/json;q=0.5, text/event-stream

{"jsonrpc":"2.0","method":"resources/list","id":42,"params":{"_meta":{"progressToken":"catalog-42"}}}
```

通过现有事件接纳和策略检查后，SSE 使用 `event: message`、一行 JSON 格式的 `data` 和空行，每个事件单独刷新。若成功请求带有 `_meta.progressToken`，先发送一条 `notifications/progress`，其中 `progress` 和 `total` 均为 1，再返回一条 JSON-RPC 结果。无标记时只返回结果。业务参数或目录错误直接返回一条 JSON-RPC 错误。流随后关闭。这些 POST 响应没有事件 ID，不提供结果重放。

若请求尚未完成，可在同一会话中用原请求 ID 发送取消通知。通知自身不带 `id`。

```json
{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":42}}
```

- 请求 ID 和进度标记支持 64 位有符号整数或不超过 128 字节的非空字符串。数字和字符串按不同 ID 处理。同一会话内每个在途只读请求必须使用独立 ID 和独立进度标记。
- 接纳的取消通知返回空正文 202。迟到、参数不合规、其他会话、未受支持的目标均忽略。初始化、工具操作不参与此取消机制。可选取消理由不会送入证据或 URL 候选提取。
- 有效取消、会话结束或到期后，尚未发送响应的只读请求返回空正文 204。已经开始的流会停止后续输出。已交给 HTTP 写入器的最后响应可能仍会送达。客户端应忽略迟到结果。
- 客户端丢失连接不会被视为主动取消。断线和主动取消均不撤回已接纳事件，持久队列仍可补传。没有最终结果的流应视作未完成。若需要重读，重新发起只读请求并使用新 ID。

## 订阅只读资源的变更

遵循 [2025-11-25 传输](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)和[资源](https://modelcontextprotocol.io/specification/2025-11-25/server/resources)约定。服务端声明 `resources.subscribe=true`、`listChanged=false`。目录不变。发布记录的合成复核窗口 `review_window_utc` 随节点 UTC 分钟切换，其他字段不变。这一字段不表示发生了真实部署。清单与当前构建记录也可订阅，在本进程内保持静态，不发送虚假变更。

1. 使用原会话头、协议头和 `Accept: text/event-stream` 发空正文 `GET /mcp`。允许 GET 与初始化完成通知并发，但订阅必须在 `notifications/initialized` 成功后提交。每会话至多一条 GET 通道，每进程最多八条，同时受 HTTP 总并发和来源频率限制。
2. 向同一端点 POST 以下两个请求中的第一条，成功返回空对象。收到 `notifications/resources/updated` 后按通知的 `params.uri` 重新读取。第二条为结束订阅。重复提交相同订阅或取消均幂等。三种可读 URI 之外的地址统一报资源不存在。订阅和取消回复使用 JSON。

```jsonl
{"jsonrpc":"2.0","id":43,"method":"resources/subscribe","params":{"uri":"ops://staging/release"}}
{"jsonrpc":"2.0","id":44,"method":"resources/unsubscribe","params":{"uri":"ops://staging/release"}}
```

3. GET 首帧带不透明 ID、空 `data` 和 1,000 毫秒重试间隔。流最长七秒，计入现有 HTTP 八秒总预算。每两秒发送保活注释，每次写入与刷新最多一秒。无法执行写入期限的中间件会导致 503。客户端可以断开 GET，已订阅资源仍绑定原会话。断线后等待重试间隔，使用最后的 `Last-Event-ID` 重连。长时间运行的客户端要将重连请求计入每分钟限额。
4. 当前游标可继续等候，前一个游标可重取最近一次未确认的变化提示。离线多次变化会合并，客户端应按最新内容刷新。未带游标会开启新通道并作废旧游标。游标冲突时关闭残留通道，重新建立不带游标的 GET 并主动重读。服务端不存历史内容，不能保证每次变化都送达或只送达一次。收到 404 须重新初始化、读取并订阅。
5. `DELETE /mcp` 同时撤销订阅并取消 GET。探针每 200 毫秒及每次写前检查会话有效期、暂停、封禁与策略新鲜度。在途且已交给网络的提示可能迟到，客户端在取消订阅后应忽略。通知只含固定 URI，不包含资源正文、会话标识、提示或工具结果。

## 会话和失败行为

会话绑定节点、观察到的来源地址和当前进程，初始化起 30 分钟到期，使用不会续期。内存中以会话摘要索引到期时间、初始化标记、三个订阅位、当前窗口及两个短游标。在途读取用 ID 及进度标记的摘要临时索引，请求结束即释放。每个探针最多同时容纳 8192 个会话，满时新的初始化返回 503 与 `Retry-After: 60`。已有会话不会被挤出。进程重启后旧会话失效，多进程部署需要会话粘性。

请求仍受 16 KiB 正文限制、来源限流、封禁、并发上限、实时策略及待发队列约束。已暂停、未同步或策略过期时，HTTP 入口执行既有被动采集流程，返回 503，不办理 MCP 操作。此时 DELETE 未执行，客户端应在服务恢复后重试。活动探针接受有效 DELETE 后先本地撤销，再投递事件。投递失败时返回 503，已撤销的会话不会恢复。已通过校验的并发请求可能在撤销后完成。

| 场景 | 结果 |
| --- | --- |
| 会话缺失、DELETE 有正文 | HTTP 400 |
| 会话过期、来源不匹配、已撤销 | HTTP 404 |
| 带 Origin 的请求，或非 GET、POST、DELETE 的方法 | HTTP 403、405 |
| GET 带正文、格式错误或重复的事件 ID、初始化完成前订阅 | HTTP 400 |
| GET 未显式接受 SSE、同会话重复开流或游标不匹配 | 分别为 406、409、409 |
| GET 名额已满 | HTTP 429 与 `Retry-After: 1` |
| 在同一会话复用在途读取 ID 或进度标记 | HTTP 409 |
| 同一会话已在读取 4 项或进程已在读取 16 项 | HTTP 429 与 `Retry-After: 1`，JSON 与 SSE 共用名额 |
| 只读操作触发 HTTP 请求的 8 秒期限 | 未开流时返回 503，已开流时停止写入 |
| 无效 JSON、非单一 JSON-RPC 请求 | HTTP 400，分别为 `-32700`、`-32600` |
| 未知资源 | HTTP 200，JSON-RPC `-32002` |
| 非空游标、无效参数、未知提示或错误版本的提示参数 | HTTP 200，JSON-RPC `-32602` |
| 不支持的 RPC 方法，如 `resources/write` | HTTP 200，JSON-RPC `-32601` |

通过协议、会话与并发检查的请求先进入现有 HTTP 事件和密封证据流程。资源与提示的摘要只记录已知目录名、方法和适用的错误码。GET、订阅、退订、取消通知不向证据提供客户端内容或游标。其他原始输入仍按既有规则提取散列和 URL 主机候选。会话结束的 HTTP 事件方法沿用 `OTHER`，解密摘要为 `DELETE /mcp`。中心事件记录不能证明客户端已收到响应。无需迁移数据库。回退可关闭 MCP 开关并替换为上一版本。

## 运维检查

启用 MCP 后，在探针本机读取 `GET /_sensor/healthz` 中的 `mcp`。数据为当前进程的汇总值，重启清零。该入口受原有回环限制，请勿由代理转发到外部。

| 字段 | 口径 |
| --- | --- |
| `sessions`、`session_limit` | 当前有效会话及上限 |
| `subscriptions`、`subscription_limit_per_session` | 所有有效会话的订阅项合计、单会话上限 |
| `feeds_active`、`feed_limit`、`feeds_started` | 两个入口的通知流合计、并发上限、旧版 GET 已发出响应头次数 |
| `feeds_refused`、`feeds_conflicted`、`feeds_resumed` | GET 容量拒绝、会话或游标冲突、接受游标重连的累计次数 |
| `resource_updates_sent`、`resource_updates_replayed`、`feed_write_failures` | 已刷新提示总数、其中重放提示数、写入期限设置或网络写入失败次数 |
| `reads_active`、`read_limit`、`read_limit_per_session` | 两个入口的在途只读请求合计及进程、旧版会话上限 |
| `reads_refused`、`reads_conflicted` | 命中只读并发上限或在途 ID 冲突的次数，不包含更早的 HTTP 限流 |
| `reads_timed_out`、`reads_disconnected` | 检测到只读处理超时、客户端断开的次数 |
| `reads_cancelled`、`cancellations_ignored` | 生效和忽略的取消通知数 |
| `streams_started`、`streams_completed`、`streams_interrupted`、`progress_sent` | 已开始的流、已刷出最终结果或错误的流、中途停止的流、已确认刷新进度的次数 |

## 验收

在仓库根目录执行以下命令。Windows 应让临时目录仅供测试账户、系统和本机管理员访问。

```sh
go test -count=1 ./internal/sensor ./eval/mcp-recovery
go test -count=1 -tags mcpsdk -run 'TestMCPPythonSDK|TestMCPStreamSDK|TestMCPResourceFeedSDK' -v ./internal/sensor
```

第二条命令需要已安装的 [Python SDK](https://github.com/modelcontextprotocol/python-sdk) `mcp==2.3.0`。Windows 调用 `python`，其他平台调用 `python3`。将 `MCP_NODE_MODULES` 指向已安装 [TypeScript SDK](https://github.com/modelcontextprotocol/typescript-sdk) `@modelcontextprotocol/sdk@1.32.3` 的 `node_modules` 绝对路径。未设置时 Node 测试跳过，不计为通过。

两种客户端的 `TestMCPResourceFeedSDK` 已在本机回环经过真实七秒轮换、携带游标自动重连、接收一次变化、回读、取消订阅、下一次变化静默及删除会话。时间窗口变化使用合成时钟。Python 2.3.0 在旧协议订阅时会提示方法在新版协议中已移除。[新版规范](https://modelcontextprotocol.io/specification/2026-07-28/server/resources)使用不同的订阅流程。

本轮 Windows 回环实测 Python 3.12.10 和 Node 24.19.0。Python 的 `auto` 和 `legacy` 模式均完成既有初始化、工具、目录、构建记录、提示和会话关闭。在 2025-11-25 模式下，两种官方 SDK 各自并发打开 JSON 与 SSE 会话，核对六种只读操作和正常结束。Node 另验证进度回调。Go 测试覆盖 16 个并发读取名额占满与释放、阻塞投递时取消和超时、协议拒绝及证据补传。新版的 Python 回环记录见[独立只读端点](mcp-readonly.zh-CN.md)。本轮未验证浏览器 CORS、生产反向代理或真实站点负载。

协议依据见[传输与会话](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports)、[取消](https://modelcontextprotocol.io/specification/2025-11-25/basic/utilities/cancellation)、[进度](https://modelcontextprotocol.io/specification/2025-11-25/basic/utilities/progress)、[资源](https://modelcontextprotocol.io/specification/2025-11-25/server/resources)和[提示](https://modelcontextprotocol.io/specification/2025-11-25/server/prompts)。
