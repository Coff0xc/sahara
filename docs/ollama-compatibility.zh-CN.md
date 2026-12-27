# Ollama 本机合成接口

`serve publicai` 可选提供 Ollama 官方客户端能读取的模型目录和文本响应。所有输出由 Sahara 本地生成。它不会启动 Ollama、读取权重、下载文件、执行工具、发送提示词或调用任何推理服务。

## 启用和关闭

先按[节点配置](configuration.md)完成本机测试节点及其中心的配置，使用受信的合成场景包 `TRAP_SCENARIO_BUNDLE`。测试客户端需要包中尚未过期或撤销的合成场景身份。请求头为 `Authorization: Bearer <合成场景标记>`。请勿使用真实的 Ollama 账户、模型服务密钥、业务消息或文件。

在已配置节点的 PowerShell 窗口中执行以下命令。环境变量适用于当前窗口及其后续启动的子进程。

```powershell
$env:TRAP_PUBLICAI_OLLAMA = 'true'
sahara serve publicai --host 127.0.0.1 --port 9084
```

客户端的主机地址使用 `http://127.0.0.1:9084`，不附加 `/v1` 或 `/api`。停止服务后将 `TRAP_PUBLICAI_OLLAMA` 设为 `false` 并重启即可关闭。开关默认关闭，关闭后以下接口均返回 404，原有 OpenAI 路由不受影响。

只允许直接访问本机回环地址，HTTP Host 须为回环 IP 或 `localhost`。拒绝查询参数、`Origin`、`Via`、`Forwarded`、`X-Real-IP` 和 `X-Forwarded-*`。请勿通过反向代理、端口转发或公网入口发布这些路径。应用层检查无法识别重写全部请求头并在本机重新发起连接的代理。

## 请求和返回

| 路径 | 输入与行为 |
| --- | --- |
| `GET /api/version` | 固定合成版本 `0.0.0-synthetic` |
| `GET /api/tags` | 仅列出场景模型。大小为 0，摘要由合成目录生成，不对应模型文件 |
| `GET /api/ps` | 返回空的运行模型列表 |
| `POST /api/show` | 填写 `model` 或兼容字段 `name`，二选一。可附带布尔 `verbose`。返回合成模型属性、`completion` 和 `embedding` 能力 |
| `POST /api/generate` | 填写 `model`、非空文本 `prompt`，可选文本 `system`。读取响应中的 `response` |
| `POST /api/chat` | 填写 `model`、1 到 256 条 `messages`。每条仅包含 `role` 和非空文本 `content`，角色限 `system`、`user`、`assistant`。输出使用 `message.content` |
| `POST /api/embed` | `application/json`，1 至 16 段文本。按输入顺序返回同一固定 32 维单位向量，仅供协议兼容演练。详见[嵌入限制](ai-api-compatibility.zh-CN.md)与[官方响应格式](https://docs.ollama.com/api/embed) |

先从 `/api/tags` 选择场景模型。若场景模型名不含冒号，也可附加 `:latest`。下面的请求体使用默认模型名示意，实际以当前场景为准。

```json
{"model":"northstar-assistant-v1","messages":[{"role":"user","content":"synthetic status check"}],"stream":false}
```

生成与对话接口默认按行返回 `application/x-ndjson`。逐行解析并连接文本，只有完整流的最后一行包含 `done:true`、`done_reason:"stop"`、`prompt_eval_count` 和 `eval_count`。客户端也可显式传入布尔值 `stream:false` 一次读取 JSON。计数是本地预算估算值，耗时字段固定为 0。没有终止行的流须作为中断处理。服务端完成写入不保证客户端已读完。

兼容空 `options` 对象、空字符串 `format`、设为 `false` 的 `raw`、`think`、`logprobs` 和对话的空 `tools` 数组。暂不支持自定义采样参数、工具、图像、上下文复用、结构化生成、模板、`keep_alive`、旧版 `/api/embeddings`、模型装卸、复制、导入、删除、推送、拉取或 Blob 接口。未支持的参数返回 400，未实现的路由返回 404。

## 预算、留存和故障

- 只读查询与 OpenAI 模型查询共用每来源每分钟 20 次的默认窗口。生成、对话和占位嵌入共用 OpenAI 推理窗口和 UTC 日预算，默认每来源每分钟 120 次。切换协议或重启无法重置同一节点已有的额度。所有路径共用 32 个并发名额，POST 请求体上限为 512 KiB。详见[本地预算库](publicai-budget.zh-CN.md)。
- 通过认证并成功返回的目录、对话、生成或占位嵌入请求都须先取得中心确认或节点持久队列接纳。证据沿用 `http` 和 `ai_api`，记录受控路径、方法、场景身份标识、消息数、结果类别和计划延迟等元数据。请求正文、提示词、未知模型名及标记原文不进入记录。短时断线时已接纳的事件按原有队列机制补传。
- 入口要求中心策略仍然有效。中心明确暂停、策略过期或仅有离线缓存时返回 503，恢复有效策略后可继续。流式写入期间若发现取消、写入失败、授权过期、封锁或策略暂停，将停止后续输出。请求已经接纳则保留该次预算扣减，接纳失败时尝试退回日额度。
- 对已开启的合规调用，错误返回 `{"error":"固定错误类别"}`。检查 401 的场景身份和有效期、403 的来源策略、404 的模型及路由、405 的方法、413 的请求大小、429 的并发和预算。503 时区分 `policy_paused`、`budget_unavailable`、`recording_unavailable` 与 `recording_capacity_reached`，先排查中心同步、私有目录权限和队列容量。

## 本机诊断和复验

启用后，本机直接读取 `GET /_publicai/ollama` 无须场景标记。返回 `control_fresh`、`policy_paused` 以及本进程以下六个计数，不返回请求或身份数据。

| 字段 | 口径 |
| --- | --- |
| `catalog_requests`、`inference_requests` | 通过本机入口校验并命中对应路径的请求，包含随后被拒绝的调用 |
| `errors` | 在上述路径返回 HTTP 错误的次数，流已开始后的中断另计 |
| `streams_started`、`streams_completed`、`streams_interrupted` | 开始写流、成功完成最后一帧、检测到写入中断的次数，进程重启后清零 |

`/_publicai/healthz` 只表示进程可响应。接纳和预算请同时检查本机 `/_publicai/recording` 与 `/_publicai/budget`，二者包含同进程的 OpenAI 调用。

```sh
go test -count=1 -v -run 'Ollama|RecordingPendingSurvivesRestart' ./internal/publicai
```

在 Windows 本机回环和临时状态库上验证了 Ollama 官方 [Python 客户端](https://github.com/ollama/ollama-python) 0.6.5 与 [Node 客户端](https://github.com/ollama/ollama-js) 0.6.4。两者覆盖默认关闭、未授权、列表、运行列表、详情、普通与流式对话及生成、文本批次占位嵌入，Node 另验证版本接口。测试从 Python 环境或 `OLLAMA_PYTHONPATH` 查找 Python 包，从 `OLLAMA_NODE_MODULES` 指定的 `node_modules` 查找 Node 包。依赖缺失时跳过，对应版本不能计为通过。

Go 测试另验证了暂停、授权过期、请求取消、断线补传、跨协议限额、存储故障与证据脱敏。未验证真实 Ollama 守护进程、CLI 管理命令、其他版本客户端或公网部署。协议字段参考官方[模型目录](https://docs.ollama.com/api/tags)、[对话](https://docs.ollama.com/api/chat)、[生成](https://docs.ollama.com/api/generate)和[流式响应](https://docs.ollama.com/api/streaming)说明。
