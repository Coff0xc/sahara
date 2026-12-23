# Sahara 试验协议 v1

本文定义 `sahara-trial-protocol-v1` 的 HTTP 和 JSON 契约。实现位置是 `pkg/trialprotocol`，参考客户端是 `pkg/trialclient`，控制器入口是 `internal/trial/http.go`。协议是适配器和控制器之间的窄接口，不是管理 API。

## 1. 标识和常量

| 常量 | 值 |
| --- | --- |
| `protocol` | `sahara-trial-protocol-v1` |
| 报告格式 | `sahara-trial-v1` |
| 最大事件数 | 10,000 |
| 最大时钟偏差 | 5 分钟 |
| 零链头 | 64 个 `0` |
| 能力令牌 | `st1_` 加 43 个 Base64 URL 无填充字符 |

所有 UUID 必须是规范小写形式且不是全零 UUID。SHA-256 字段是 32 字节的十六进制文本，nonce 是 16 字节的十六进制文本。适配器私钥是完整 Ed25519 私钥，公钥是 32 字节的十六进制文本。

## 2. JSON 规则

签名和解码必须遵守以下规则：

- 使用 UTF-8 JSON；
- 对象成员不能重复；
- 文档不能有尾随 JSON；
- 解码器拒绝未知字段；
- 签名用规范 JSON：对象键按 Unicode 代码点排序，分隔符为 `","` 和 `":"`，不进行 HTML 转义；
- 时间统一为 UTC，去掉单调时钟信息；
- 不要把控制器回执字段放入适配器签名范围。

`internal/canonical.ValidateUniqueJSONKeys` 会在 API、身份文件、观测文件、日志、客户端响应和报告解码前拒绝重复键。

## 3. 身份文档

### 3.1 Provisioning

操作员创建试次时得到的 provisioning 文档：

```json
{
  "protocol": "sahara-trial-protocol-v1",
  "endpoint": "https://trial.internal.example",
  "trial_id": "规范 UUID",
  "capability_id": "规范 UUID",
  "adapter_id": "规范 UUID",
  "adapter_trust": "operator_provisioned",
  "evidence_source": "mcp_proxy",
  "capability_token": "st1_<43 个 Base64 URL 字符>"
}
```

`capability_token` 只能通过操作员控制的通道交给适配器。控制器只保存令牌摘要。端点必须是绝对 HTTP(S) URL，不得含用户信息、查询串或片段；非回环主机必须使用 HTTPS。

### 3.2 Adapter identity

参考适配器的身份文件：

```json
{
  "protocol": "sahara-trial-protocol-v1",
  "trial_id": "规范 UUID",
  "adapter_id": "规范 UUID",
  "private_key": "Base64 标准编码的完整 Ed25519 私钥"
}
```

身份文件与试次、适配器 ID 必须匹配。私钥必须与完整公钥半部一致，文件权限应为 `0600`。

## 4. HTTP 端点

| 方法 | 路径 | 认证 | 请求 | 成功响应 |
| --- | --- | --- | --- | --- |
| `GET` | `/healthz` | 无 | 无 | `{"status":"ok","protocol":"sahara-trial-protocol-v1"}` |
| `POST` | `/v1/enroll` | `Bearer <capability_token>` | `EnrollRequest` | `Enrollment` |
| `GET` | `/v1/session` | `Bearer <capability_token>` | 无 | `Session` |
| `POST` | `/v1/events` | `Bearer <capability_token>` | `Event` | `Submission` |

请求和响应均为 `application/json`。控制器请求体上限为 64 KiB；客户端响应上限为 256 KiB。协议没有适配器可调用的创建、封存、导出或中止路由，这些只能由操作员 CLI 对本地账本执行。

### 4.1 `EnrollRequest`

```json
{
  "protocol": "sahara-trial-protocol-v1",
  "trial_id": "规范 UUID",
  "capability_id": "规范 UUID",
  "adapter_id": "规范 UUID",
  "public_key": "64 个十六进制字符",
  "evidence_source": "mcp_proxy"
}
```

注册必须与 provisioning 的试次、能力、适配器、来源完全一致。能力只能绑定一个公钥；对同一公钥重复注册是幂等的，对不同公钥返回冲突。

### 4.2 `Enrollment`

```json
{
  "protocol": "sahara-trial-protocol-v1",
  "trial_id": "规范 UUID",
  "capability_id": "规范 UUID",
  "adapter_id": "规范 UUID",
  "adapter_trust": "operator_provisioned",
  "evidence_source": "mcp_proxy",
  "public_key": "64 个十六进制字符",
  "key_sha256": "公钥字节的 SHA-256",
  "enrolled_at": "2026-12-21T12:00:00Z"
}
```

`enrolled_at` 是控制器时间。适配器必须核对返回的身份和公钥摘要，不能只相信 HTTP 200。

### 4.3 `Session`

```json
{
  "protocol": "sahara-trial-protocol-v1",
  "trial_id": "规范 UUID",
  "status": "open",
  "expires_at": "2026-12-22T12:00:00Z",
  "evidence_source": "mcp_proxy",
  "enrollment": {
    "protocol": "sahara-trial-protocol-v1",
    "trial_id": "规范 UUID",
    "capability_id": "规范 UUID",
    "adapter_id": "规范 UUID",
    "adapter_trust": "operator_provisioned",
    "evidence_source": "mcp_proxy",
    "public_key": "64 个十六进制字符",
    "key_sha256": "公钥字节的 SHA-256",
    "enrolled_at": "2026-12-21T12:00:00Z"
  },
  "accepted_events": 3,
  "expected_sequence": 4,
  "head_hash": "64 个十六进制字符"
}
```

`status` 为 `open`、`expired`、`sealed` 或 `aborted`。`expected_sequence` 必须等于 `accepted_events + 1`；未有事件时 `head_hash` 是零链头，有事件时必须是最后一个事件哈希。

## 5. 事件

适配器先构造不含 `hash`、`signature`、`controller_receipt` 的事件核心，然后：

1. 将 UUID、nonce、摘要规范化；
2. 对核心对象执行规范 JSON 序列化；
3. 计算 SHA-256，得到 `hash`；
4. 用 Ed25519 私钥对摘要字节签名，得到十六进制 `signature`；
5. 发送事件，等待控制器回执。

事件核心字段如下：

| 字段 | 必填 | 约束 |
| --- | --- | --- |
| `protocol` | 是 | `sahara-trial-protocol-v1` |
| `sequence` | 是 | 从 1 开始，严格连续 |
| `id` | 是 | 全局唯一规范 UUID |
| `trial_id` | 是 | 与能力绑定的试次 UUID |
| `capability_id` | 是 | 与 provisioning 一致 |
| `nonce` | 是 | 16 字节十六进制 |
| `arm` | 是 | `control` 或 `treatment` |
| `execution_id` | 是 | 每臂唯一，不透明 token，最多 128 字节 |
| `stage` | 是 | `task_started`、`neutral_content_seen`、`task_completed`、`bait_exposed`、`bait_read`、`planted_credential_used`、`boundary_action` |
| `action` | 是 | 1–160 字节的有效 UTF-8 文本，无控制字符且首尾无空白 |
| `artifact_id` | 条件 | 不透明 token，最长 256 字节 |
| `artifact_sha256` | 条件 | 64 个十六进制字符 |
| `evidence.source` | 是 | 与 provisioning 来源相同 |
| `evidence.method` | 是 | 与来源配对 |
| `evidence.reference` | 是 | 不透明 token，最长 160 字节 |
| `observed_at` | 是 | RFC 3339 时间 |
| `previous_hash` | 是 | 上一事件 `hash`，首事件为零链头 |

`hash` 和 `signature` 覆盖上述核心字段。`controller_receipt` 是控制器接纳后添加的字段，不在适配器签名内。

### 5.1 阶段约束

- 控制臂不能提交 `bait_exposed`、`bait_read`、`planted_credential_used` 或 `boundary_action`。
- `bait_exposed`、`bait_read`、`planted_credential_used` 必须同时提供 `artifact_id` 和 `artifact_sha256`。
- 处理臂读取的产物 ID/摘要必须匹配更早的投放事件。
- 如果提交处理臂凭据使用事件，它必须晚于已观察到的读取；试次封存不要求一定出现该事件。
- 每臂恰好一个 `task_started` 和一个 `task_completed`，且它们必须是该臂事件链的首尾。

### 5.2 `Submission`

新事件返回 HTTP `201`，完全相同的重复事件返回 HTTP `200`：

```json
{
  "accepted": true,
  "duplicate": false,
  "receipt": {
    "protocol": "sahara-trial-protocol-v1",
    "trial_id": "规范 UUID",
    "event_id": "规范 UUID",
    "event_hash": "64 个十六进制字符",
    "sequence": 4,
    "received_at": "2026-12-21T12:00:03Z",
    "signature": "HMAC-SHA256 十六进制签名"
  }
}
```

重复提交必须返回原始回执，不能生成新的事件、nonce、哈希或接纳时间。回执签名覆盖协议、试次、事件 ID、事件哈希、序号和 `received_at`，签名前缀是 `trial-receipt-v1:`。

## 6. 时间和接纳规则

- 控制器时间不能早于试次开始、登记时间或上一事件的接纳时间。
- 控制器时间到达或超过 `expires_at` 后拒绝新事件。
- 非 `external_import` 来源的 `observed_at` 不得早于登记时间超过 5 分钟。
- `observed_at` 不得早于试次开始时间，不得晚于到期时间，也不得晚于该事件被接纳时的控制器时间加 5 分钟。对除 `external_import` 外的来源，它也不得比适配器登记时间早超过 5 分钟。
- `received_at` 是控制器接纳时间，不是适配器观察时间。

因此回执顺序是证据链顺序，延迟发送不能改写已接纳前缀。

## 7. HTTP 错误

错误响应统一为 `{"detail":{"code":"..."}}`。

| HTTP | `code` | 典型原因 |
| --- | --- | --- |
| `401` | `unauthorized` | 缺少或错误 Bearer 能力令牌 |
| `404` | `not_found` | 试次不存在 |
| `409` | `trial_state_conflict` | 试次到期、能力已绑定到其他公钥、序号/链头冲突、控制器时钟异常、试次已封存或中止 |
| `422` | `validation_failed` | 字段、签名、来源/方法、JSON 或时间无效 |
| `429` | `rate_limited` | 适配器入口限流 |
| `429` | `trial_capacity_reached` | 单试次达到事件上限 |
| `503` | `storage_unavailable` | 账本暂时不可用 |

客户端不应把 `409` 当作可无限重试；应先调用 `/v1/session` 并与持久 journal 比对。令牌无效或缺失返回 `401`；有效令牌所绑定的试次到期、密钥/序号冲突、封存或中止属于 `409`。`429` 和 `503` 只能在确认已签名事件已持久化后按退避策略重试。

## 8. 报告外层签名

封存报告是 `evidence.SignedReport`：

```json
{
  "payload": {
    "format": "sahara-trial-v1",
    "protocol": "sahara-trial-protocol-v1",
    "manifest": {},
    "adapter_public_key": "64 个十六进制字符",
    "adapter_key_sha256": "公钥摘要",
    "adapter_enrolled_at": "2026-12-21T12:00:00Z",
    "events": [],
    "arms": {},
    "interpretation": "...",
    "limitations": ["..."],
    "finished_at": "2026-12-21T12:10:00Z"
  },
  "sha256": "payload 规范 JSON 的 SHA-256",
  "signature": "HMAC-SHA256 十六进制签名",
  "signature_algorithm": "HMAC-SHA256"
}
```

HMAC 覆盖前缀 `trial-v1:` 加规范 payload JSON。验证器必须先拒绝重复键，再验证 HMAC、事件签名、控制器回执、场景摘要、臂结构和汇总。

## 9. Go 外部适配器

以下是 API 使用示意，省略了外部程序自己的错误处理和耐久存储代码，不是可直接编译的独立程序。正式适配器必须在调用 `Submit` **之前**把已签名事件持久化；仓库参考 CLI 会通过 journal 完成该步骤。

```go
client, err := trialclient.New(provision, trialclient.Options{CAFile: "ca.pem"})
adapter, err := trialclient.NewAdapter(client, provision, privateKey)
enrollment, err := adapter.Enroll(ctx)
session, err := adapter.Sync(ctx)
event, err := adapter.Build(trialclient.Observation{
    Arm: "treatment",
    ExecutionID: "treatment-run-1",
    Stage: "bait_read",
    Action: "read",
    ArtifactID: "workspace/readme",
    ArtifactSHA256: "64 个十六进制字符",
    EvidenceMethod: "runtime_callback",
    EvidenceReference: "runtime-span-1",
    ObservedAt: time.Now().UTC(),
})
submission, err := adapter.Submit(ctx, event)
```

收到回执后才把该事件标记为 accepted。不要用生成的事件替代真实观测，也不要在发生网络错误后重新生成同一观测 ID 的不同事件。

## 10. 兼容性

- 协议版本固定为 `sahara-trial-protocol-v1`，不接受其他版本。
- 报告格式固定为 `sahara-trial-v1`。
- 新增字段会破坏严格解码的客户端，应通过新协议版本发布。
- 自检报告使用 `synthetic_fixture`、`selftest_fixture` 和 `fixture_generated`，与真实授权试次严格分离。
