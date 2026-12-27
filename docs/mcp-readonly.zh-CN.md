# MCP 2026-07-28 的独立只读端点

[官方发布公告](https://blog.modelcontextprotocol.io/posts/2026-07-28/)明确这次修订采用无状态请求，并移除旧版初始化、会话头和独立 GET 通道。Sahara 把新版入口放在同一个已注册节点的 `/mcp/readonly`，保留原 `/mcp` 的工具、审批和旧客户端自动协商行为。两者都需启用 `TRAP_MCP_ENABLED=true` 并重启该 HTTP 节点。默认关闭。无需新端口、数据库迁移或外部服务。

| 入口 | 应用范围 | 订阅方式 |
| --- | --- | --- |
| [`/mcp`](mcp-compatibility.zh-CN.md) | 2025-11-25 的有状态资源、提示和已有合成工具 | `resources/subscribe` 加同一会话的 GET SSE，可使用短游标 |
| `/mcp/readonly` | 2026-07-28 的发现、合成资源、提示 | 每个 `subscriptions/listen` 请求各自返回一条 SSE，不保留游标 |

新版不提供工具发现与调用、写入、诊断收据、工作流交接、采样、任务、跨轮补充输入或外部资源访问。没有把旧会话、来源、调用 ID 或客户端名称解释为新版授权。每次请求都重新接受来源封禁、频率、并发、实时策略及事件接纳检查。适用范围仅为现有探针已对外提供的合成只读目录。此接口没有 OAuth 或面向企业内部数据的授权机制。

## 发现及正常操作

[新版协商](https://modelcontextprotocol.io/specification/2026-07-28/basic/lifecycle)允许客户端先发 `server/discover` 或直接采用受支持版本。无须 initialize。下例展示一条独立请求。每次 POST 的 `params._meta` 都需带协议版本和对象型客户端能力，版本与方法必须与 HTTP 头完全匹配。GET 和 DELETE 返回 405。浏览器 Origin 请求返回 403。

```http
POST /mcp/readonly HTTP/1.1
Content-Type: application/json
Accept: application/json, text/event-stream
MCP-Protocol-Version: 2026-07-28
Mcp-Method: server/discover

{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}
```

- [发现](https://modelcontextprotocol.io/specification/2026-07-28/server/discover)列出受支持的版本、合成服务名和构建版本，声明资源订阅与提示。目录保持单页，不发送目录变化通知。
- 支持 `resources/list`、`resources/templates/list`、`resources/read`、`prompts/list`、`prompts/get`。URI、当前构建和复核参数与[合成目录](mcp-compatibility.zh-CN.md)相同。资源读取和提示获取分别要求 `Mcp-Name` 与 `params.uri` 或 `params.name` 一致。处理标准编码标记后按值比较，不对客户端地址作网络或文件解析。[HTTP 头验证](https://modelcontextprotocol.io/specification/2026-07-28/basic/transports/streamable-http)
- 成功响应都使用 `resultType: "complete"`。发现、资源和提示目录、模板以及资源读取使用 `ttlMs: 0`、`cacheScope: "private"`，HTTP 层设置 `Cache-Control: no-store`。客户端应在每次使用时重新读取。[缓存语义](https://modelcontextprotocol.io/specification/2026-07-28/server/utilities/caching)

## 订阅与关闭

以下内容是 `subscriptions/listen` 的请求体。使用上述 POST 头，将 `Mcp-Method` 换成 `subscriptions/listen`，不附加 `Mcp-Name`。

```json
{
  "jsonrpc": "2.0",
  "id": "release-watch",
  "method": "subscriptions/listen",
  "params": {
    "_meta": {
      "io.modelcontextprotocol/protocolVersion": "2026-07-28",
      "io.modelcontextprotocol/clientCapabilities": {}
    },
    "notifications": {
      "resourceSubscriptions": ["ops://staging/release"]
    }
  }
}
```

1. [订阅响应](https://modelcontextprotocol.io/specification/2026-07-28/basic/patterns/subscriptions)的第一条消息为 `notifications/subscriptions/acknowledged`。核对 `params.notifications` 实际接受的 URI。每次最多提交三项，重复项合并。不支持的列表变更类型不进确认结果。没有可确认项目时在确认后立即正常结束。
2. 合成发布的 `review_window_utc` 随 UTC 分钟切换。变化时仅订阅了该 URI 的流获得 `notifications/resources/updated`。其他两项资源保持静态。客户端收到变化提示后重读，不能把时间窗口变更解释为发生了一次真实发布。
3. 通知和终态结果的 `_meta.io.modelcontextprotocol/subscriptionId` 为本次请求 ID。正常情况下，探针约六秒后发送完成结果并结束该 POST，在七秒流预算内留一秒给最后写入。空闲期间每两秒发保活注释。每次写入与刷新上限一秒。已有 HTTP 请求总预算八秒，接纳延迟可缩短实际观察时间。
4. 关闭 HTTP 流即取消。策略暂停、过期、封禁、断连、写超时和非正常中断均可提前终止。无最终结果时应按订阅中断处理。无论正常完成或中断，若要持续观察都需新建订阅并重读最新快照。服务端不保留重放日志。持续订阅须考虑现有来源频率和事件留存预算。

## 失败与监控

| 情况 | 结果 |
| --- | --- |
| 版本头与正文均为另一有效日期版本 | HTTP 400，`-32022`，附请求版本及此端点可接受的版本 |
| 镜像头缺失、重复、值不匹配，或携带旧会话头与游标 | HTTP 400，`-32020`。两个协议不混用 |
| 未声明的方法，包括 `ping`、`tools/call`、旧订阅方法 | HTTP 404，`-32601`，前提是请求已通过头校验 |
| 未知资源、缺少客户端能力、无效参数或超过三条订阅项 | HTTP 200，`-32602`。新版不返回旧的 `-32002` |
| 缺少必需媒体类型、正文类型不合规 | 分别为 HTTP 406、415 |
| 站点暂停、中心不可用、无法保证写入期限 | HTTP 503 或已开流中断 |
| 使用完读取或订阅流名额 | HTTP 429 与 `Retry-After: 1`。来源限流另用原有规则 |

两入口共用 16 个普通读取名额、8 个通知流名额及 HTTP 总并发限制。新版按当前来源临时限制最多四个读取与两条订阅，释放后删除计数键。已接纳的新版请求逐条生成独立观察键，不能用其会话数估算访客数。加密事件摘要仅含固定路径、允许的方法、已知目录名与适用错误码，不传入客户端正文、RPC ID、自定义头或 URI 作为证据内容。原有 HTTP 来源保护和留存政策继续适用。计数不能证明客户端收到结果。

在探针本机 `GET /_sensor/healthz` 检查 `mcp_readonly` 的路径、版本、只读范围及无恢复标记。`mcp` 下的 `reads_active` 与 `feeds_active` 是两个入口的总占用。其他旧版细分统计仍单列。新版字段如下。

| 字段 | 口径 |
| --- | --- |
| `readonly_reads_active`、`readonly_feeds_active`、`readonly_feeds_per_source` | 当前读取与订阅占用、单来源流上限 |
| `readonly_accepted`、`readonly_rejected`、`readonly_refused` | 接纳观察后协议通过、协议拒绝、名额不足。HTTP 入口早期拒绝与存储故障另计 |
| `readonly_acknowledged`、`readonly_updates`、`readonly_completed`、`readonly_write_failures` | 刷出确认、更新、正常结束结果、期限设置或写入失败次数 |

## 复测边界

```sh
go test -count=1 -run '^TestMCPReadOnly' ./internal/sensor
go test -count=1 -tags mcpsdk -run '^TestMCPReadOnlySDK$' -v ./internal/sensor
```

本轮使用 Windows、Python 3.12.10 与本机已安装的 [Python SDK 2.3.0](https://github.com/modelcontextprotocol/python-sdk/releases/tag/v2.3.0)。第二条命令在回环分别用 `auto` 和 `2026-07-28`，验证发现或显式版本、目录、构建记录、提示、订阅首帧、变化后重读、自然结束和提前取消。旧端点另测 `auto` 与 `legacy`。Node SDK 1.32.3 的实测仅覆盖旧协议。本轮没有在公网、商业站点、代理层或新版 TypeScript 客户端验证。
