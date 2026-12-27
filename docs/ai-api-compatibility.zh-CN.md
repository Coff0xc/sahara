# 合成 AI API 兼容范围

两个 Go 服务都只返回场景中的合成数据，不连接推理提供商、不执行工具、不下载客户端提供的内容。客户端测试使用本机回环地址和合成场景数据。以下结果只覆盖表中的协议操作。

| 功能 | `serve publicai` | `serve aidecoy` |
| --- | --- | --- |
| `GET /v1/models` | 场景配置的单个模型 | 场景配置的单个模型 |
| `GET /v1/models/{model}` | 模型详情与列表条目一致，二者共用每分钟查询限额 | 模型详情与列表条目一致，沿用来源和场景身份限额 |
| `POST /v1/chat/completions` | 合成消息、估算用量、可选 SSE | 固定合成消息、可选 SSE，无推理用量 |
| `POST /v1/responses` | 单条文本输出，JSON 或 SSE | 固定合成消息，支持同一 JSON 和 SSE 格式 |
| `POST /v1/embeddings` | 固定 32 维占位向量 | 固定 32 维占位向量 |
| [Ollama 本机合成接口](ollama-compatibility.zh-CN.md) | 默认关闭，显式开启后支持目录、详情、版本、运行列表、生成、对话和占位嵌入 | 未提供 |
| 接纳记录 | 节点持久化队列或中心确认 | 独立加密日志持久化 |

Ollama 的生成与对话默认逐行输出 NDJSON，嵌入使用一次性 JSON。它们与公开服务上的 OpenAI 接口共用配额、并发限制和证据接纳流程。独立服务使用自己的场景注册表、并发与分钟限额、加密日志。

## OpenAI 流式响应

使用 JSON 布尔值 `stream: true` 开启流式响应。Chat 请求通过 `messages` 传入非空数组。Responses 使用 `input`，支持字符串或非空数组。公开适配器两者都提供时按对应端点字段计量，拒绝重复 JSON 字段、缺失有效输入或非法流式参数。

独立服务的 Responses 需要合法场景模型名和非空文本，或 1 至 128 条文本消息。消息限 `user`、`developer`、`system`、`assistant`，`content` 接受非空文本或最多 32 项 `input_text`。支持文本 `instructions`。可显式提供 `store:false`、`background:false`、`parallel_tool_calls:false`、`tools:[]` 及 `tool_choice:"none"`。不提供历史续写、后台任务、工具、文件、音视频或外部地址读取。其他输入字段会返回 400。

- Chat 依次返回角色、文本和结束原因为 `stop` 的消息块。公开适配器默认保留独立的估算用量块，允许用 `stream_options.include_usage=false` 关闭。最后一帧为 `data: [DONE]`。
- Responses 的事件序号从零开始。创建和处理状态之后分别返回消息、文本内容、文本增量及各自的完成事件。最后一帧为 `response.completed`，包含完整响应和估算用量，流随之结束。相同输入在流式和普通 JSON 模式下返回一致的合成文本和用量。
- 各帧分别写入并刷新。检测到请求取消、写入失败或刷新失败时停止输出，不追加成功结束标记。服务端接纳记录只表示已接收该请求，无法证明客户端收到了每一帧。

## 嵌入仅供协议兼容测试

两个服务都支持 [OpenAI 嵌入响应格式](https://developers.openai.com/api/reference/resources/embeddings/methods/create)。启用 Ollama 的本机公开适配器还支持 [`POST /api/embed`](https://docs.ollama.com/api/embed)。用途是验证客户端能否提交文本批次、按顺序取得向量、处理错误及完成用量核算。

**所有输入的结果均为同一固定向量**，第一项为 1，后 31 项为 0。向量不包含文本、模型或场景身份特征，不可用于搜索、相似度比较、聚类、模型质量评价或身份识别。未提供真实嵌入模型和推理后端。

- 按目录填写 `model`。请求使用 `application/json`。输入可为单段非空文本或 1 至 16 段文本数组，每段最多 8,192 个 UTF-8 字节，合计不超过 16,384 字节，同时受服务原有请求体上限约束。可选 `dimensions` 只接受 32。无流式输出。
- OpenAI 接口可选 `encoding_format`，缺省返回浮点数组，`base64` 返回小端 float32 的编码。按输入顺序从 0 编号。估算用量仅计输入，`total_tokens` 等于 `prompt_tokens`。
- Ollama 可选布尔 `truncate` 和空 `options`。超出本地字节上限一律拒绝，不静默截断。返回 `embeddings` 数组与估算的 `prompt_eval_count`。不提供旧的 `/api/embeddings`。

```json
{"model":"northstar-assistant-v1","input":["synthetic A","synthetic B"],"dimensions":32}
```

## 容量、错误与留存

已授权模型查询找不到匹配时返回 404。公开适配器用固定路由名记录模型详情请求，独立日志对未知名称只记录摘要。请求的未知模型名不会被原样存入证据或返回给客户端。两个服务都必须在完成规定的记录后才能返回成功或开始输出 SSE。持久化失败返回 503。已有的拒收、重试、断线补传与敏感内容约束仍生效。

公开适配器的 Chat、Responses、嵌入和 Ollama 文本操作共用每日调用及估算用量限额。每个嵌入批次计一次调用，逐条估算输入用量。日配额在 UTC 午夜重新计算，滚动分钟窗口跨午夜延续。两者都保存在节点状态目录下的私有 `publicai-budget.db`，进程重启后沿用已有计数。接纳失败时尝试退回当日预留。若退款写入失败或进程在预留后退出，额度可能被保守扣留。成功接纳后取消连接也占用预算。

独立服务默认每分钟每来源及每个场景身份各 120 次、并发 32、正文 128 KiB。限额仅在进程内保留。其 Responses 与嵌入沿用 `inference_requested` 动作，加密记录新增可选 `api` 字段区分 `responses` 与 `embeddings`。历史事件省略该字段并保留原摘要。新接口即使启用了旧 Chat 的片段选项也不写片段、客户端名称或用户代理。原有加密来源地址、请求体 SHA-256、时间、场景标识、模型、输入数量、流式标记和结果仍属受限记录。日志满时返回 `503 journal_capacity_reached`，写入不可用时返回 `503 recording_unavailable`。客户端中断、身份过期或撤销时停止后续输出，已接纳记录保留。

每日计数表可容纳合计 4096 个来源及场景身份条目。两个分钟窗口各容纳 4096 个来源。满表时保留有效计数，拒绝需要新条目的请求并返回 429。预算存储不可用时返回 503，服务不会退回内存计数。默认值见[公开适配器说明](public-ai-adapter.md)，本机状态查询及恢复步骤见[预算运维说明](publicai-budget.zh-CN.md)。

## 复验

在仓库根目录运行以下命令。Windows 测试临时目录需限制为测试用户、系统及本机管理员可访问。

```sh
go test -count=1 ./internal/aisynthetic ./internal/aidecoy ./internal/decoyjournal ./internal/publicai
go test -count=1 -v -run 'TestOfficialSDKCompatibility|TestAIDecoyOfficialTextSDK|TestOllamaOfficialClients' ./internal/publicai ./internal/decoyjournal
```

第二项使用本机 Python 的 `openai` 及 `PUBLICAI_NODE_MODULES` 指定目录下的 Node `openai`，Ollama 环境见[本机验收说明](ollama-compatibility.zh-CN.md)。依赖缺失时会标记为跳过，不能计作该客户端通过。Windows 本次回环验收使用 Python SDK 3.60.0 与 Node SDK 6.16.0，分别核对两个服务的 Responses 普通和流式输出、嵌入批次和读取格式，另验公开适配器的模型目录、详情、Chat 普通与流式请求。独立服务的八条合成请求使用真实加密临时库，关闭日志后两个新接口均返回 503，在只读重开后逐条验证。历史格式固定样本的规范化字节、摘要及重试幂等另有回归。

未验证其他 SDK 版本、推理服务行为、音视频、后台任务、响应历史查询或生产代理对流式帧的缓冲行为。接口形状参考官方[模型查询](https://developers.openai.com/api/reference/resources/models/methods/retrieve/)、[Chat 接口](https://developers.openai.com/api/reference/resources/chat/subresources/completions/methods/create/)和 [Responses 流式事件](https://developers.openai.com/api/reference/resources/responses/streaming-events/)。
