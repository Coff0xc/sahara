# 公开 AI 诱饵适配器

代码：`internal/publicai`。本文描述 Go 当前实现；旧的 v2.4/v2.5 部署和研究记录不替代当前目标主机验收。

## 红线（不可配置）

1. **不转发**：适配器没有上游 URL、没有 API key、没有模型客户端。合成响应是唯一代码路径。删除或修改此行为属于改产品边界，不是调参。
2. **不碰旧网关**：`internal/agentgateway` 仍只接受 loopback；公开入口是独立进程 `serve publicai`。
3. **不落内容**：只保留协议路径、认证类别、模型名、消息数量、token 估算、credential/placement、关联键。消息正文与工具参数不写入摘要或证据。
4. 缺失、格式错误、未知、过期或撤销的 key 返回 `401 invalid_api_key`；服务会尝试记录 `unknown_key`，但运行时记录错误不会改变该 HTTP 状态。

## 端点与响应形态

| 端点 | 方法 | 行为 |
|---|---|---|
| `/v1/models` | GET | 返回配置的单一模型；每 IP 每分钟独立限额 |
| `/v1/chat/completions` | POST | 合成补全；`stream=true` 返回 SSE chunk 与 `[DONE]` |
| `/v1/responses` | POST | 合成 `response` 对象，结构与 OpenAI Responses 基础字段一致 |
| `/_publicai/healthz` | GET | 固定 200 liveness；不检查中心连通、凭据覆盖或队列容量 |

响应元数据：`id` 前缀为 `chatcmpl-` / `resp_`，`created` 为当前时间，`model` 为场景模型名，`usage` 的 prompt/completion/total 三个数自洽。答案从固定语义池按请求哈希选择，同一请求稳定，不包含 system 文本、密钥或内部标识。

## 预算（默认值，可配置）

| 维度 | 默认 | 超限行为 |
|---|---|---|
| 单 key 每日调用 | 2000 | 429 `insufficient_quota` + `Retry-After: 3600` |
| 单 key 每日 token | 2,000,000 | 同上 |
| 单 IP 每日调用 | 5000 | 同上 |
| 单 IP 每日 token | 5,000,000 | 同上 |
| 单 IP 每分钟请求 | 120 | 429 `rate_limit_exceeded` |
| `/v1/models` 每 IP 每分钟 | 20 | 429，并记录 `model_enumeration` 事件 |
| 并发 | 32 | 429 `rate_limit_exceeded` |
| 请求体 | 512 KiB | 413 `invalid_request_error` |

预算在进程内按 UTC 日切分；重启后重置。这是**防滥用**，不是计费。未知 key 在认证点返回，不经过已认证请求的每分钟请求窗口；并发限制仍生效。来源预算和每分钟表均有有限容量，因此不能当成任意来源数下的严格全局配额。

`TRAP_PUBLICAI_LATENCY_MS=0..15000` 设置合成延迟中位数（毫秒），0 默认关闭。实现采用对数正态采样（sigma 默认 0.6，单次最大 20 秒），在成功认证并记录推理观测后、响应前等待，并遵守请求取消。证据中的 `latency_ms` 是计划等待时间，不等于客户端实测耗时；尚未验证该延迟能否降低识别率。

## 攻击者视角的探测成本

以下为代码可推出的结论，不是公网实测：

- 探测“是否蜜罐”最便宜的方式是看响应头与错误体。适配器不发送 `Server` 以外的内部标识，错误体只用 OpenAI 风格四字段。
- 枚举 key 空间需要真实请求。认证失败会尝试生成 `unknown_key` 观测，但记录是尽力而为；未知 key 在 `/v1/models` 的已认证模型枚举限额前已返回 401。有效种植 key 调用 models 才会经过 20 次/分钟限额并尝试记录 `model_enumeration`。入口还需代理限流。
- 超长上下文在 512 KiB 处被拒，且只记录 `body_too_large`，不保存内容；攻击者不能靠“塞大 payload 看回显”提取系统信息。
- 注入 prompt 的响应与普通请求同池，不含 system 文本；但“响应不泄漏”只证明适配器没有回显，不证明攻击者相信这是真实模型。
- 这些是代码推论，不是公网测试结论；key 若被拿到官方域名使用，本服务看不到。

## 未测

- 与不同版本官方 OpenAI 客户端的兼容矩阵。仓库含可选 Python/Node SDK 兼容测试；缺依赖时测试会 skip，skip 不是通过。
- 真实公网流量下的误报、滥用率与预算分布。
- 响应延迟分布是否改变对手行为或行为指纹。当前延迟合成仅是配置和计时机制，没有效果测量。

## `publicai` 与独立 `aidecoy` 的区别

`serve publicai` 使用节点 `sensor.Runtime` 和本地 outbox；它的 `record` 调用是尽力而为，记录失败不会阻止 200 合成响应，因此不能用 200 证明证据已落盘。默认 standalone Compose 的 8443 TLS 路径连接的是独立 `aidecoy` 的 9083；`public-ai` profile 只在宿主 loopback 发布 9084，不自动修改 TLS 反向代理。

`serve aidecoy` 使用只含哈希凭据的 gateway 文件和独立加密 `ai-events.db`，Recorder 落盘是响应前门槛；容量满返回 503 `journal_capacity_reached`，其他记录失败返回 503 `recording_unavailable`。运行中的 journal 不会在线扩容或自动淘汰；满库可先停止写入，再用 `ai-migrate` 生成经过验证的更大容量副本。操作员需自行验证、改挂载并切换，原库保留。完整说明见 [AI 诱饵与场景包](ai-decoy-v2.4.md)。两类服务的端口、命令和密钥来源见[配置参考](configuration.md)及[CLI 参考](cli.md)。
