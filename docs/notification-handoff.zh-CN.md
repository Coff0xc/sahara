# 工单和 SOAR 摘要交接 v1

`ticket` 与 `soar` 让独立控制中心将新事件的脱敏摘要交给两个获授权的接收端。两者分别配置、分别审批，默认关闭。**签收只确认接收端已接受摘要。** Sahara 不会以此认定工单已创建、告警已关闭或处置完成。协议没有控制指令、回调、远程执行或自动处置功能。未联调实际厂商。

## 先离线预览

使用[样例策略](handoff-v1/policy.example.json)，可将 `template` 改为 `soar`。无需接收端、密钥或实际事件。

```sh
sahara notification-preview < docs/handoff-v1/policy.example.json
```

在 PowerShell 中可以使用 `Get-Content -Raw docs/handoff-v1/policy.example.json | sahara notification-preview`。控制台「诱饵」→「告警通知」→「工单交接」或「SOAR 交接」也可预览。模拟编号来自固定样例，预览不排队、不发请求。

## 配置和审批

1. 接收方保管自己的 Ed25519 签收私钥，向控制中心提供对应公钥。双方通过站点认可的私密渠道配置该方向独立的 32 字节随机请求密钥。两个通道的请求密钥必须不同。
2. 在独立控制中心的服务环境中配置 `TRAP_NOTIFICATION_HANDOFF_FILE`，使用本机私有目录中以 `.handoff.json` 结尾的规范绝对路径。文件和目录仅供服务账号访问，禁止共享路径、链接、多重硬链接及仓库内配置。不要把它放入单机站点和静态资源中。数据库备份不含该文件，需另行保管。`setup` 管理站点的预检、备份与恢复均拒绝此项外部配置。
3. 使用下方字段结构。可只保留一个通道。将占位文本替换为实际获批准的值，两个密钥字段都使用带标准填充的 Base64 编码，解码后均为 32 字节。接收端私钥不进入 Sahara。占位值不能启动服务。
4. 在维护窗口重启。无效文件会阻止启动。控制中心读取文件时不会访问接收端。打开通知页面，核对公开主机、用途、配置指纹、筛选和合并范围，提交独立审批。
5. 审批员应通过独立渠道与配置持有人再次核对目标、指纹和外发授权。每个通道只允许一个固定连接器。审批通过后的新事件才进入队列。撤销时取消待投递项。更换目标、请求密钥、签收公钥或移除配置后需重启，对应通道的原审批失效并写入 `connector_handoff_profile_changed` 审计。修改一个通道不会重新定向另一个通道的积压。

```json
{
  "ticket": {
    "url": "https://tickets.sample.invalid/sahara/v1",
    "request_key": "<工单通道独立请求密钥的 Base64>",
    "receipt_public_key": "<工单接收端 Ed25519 公钥的 Base64>"
  },
  "soar": {
    "url": "https://soar.sample.invalid/sahara/v1",
    "request_key": "<SOAR 通道独立请求密钥的 Base64>",
    "receipt_public_key": "<SOAR 接收端 Ed25519 公钥的 Base64>"
  }
}
```

配置文件最大 16 KiB，UTF-8 JSON，字段区分大小写且禁止未知或重复项。URL 仅支持 HTTPS、规范小写域名及可选路径，禁止用户信息、查询串和片段。每次连接按当前 Webhook 出站规则检查全部解析地址，直连获准的地址、验证证书，无代理和重定向。私有网段需运维按范围配置 `TRAP_WEBHOOK_ALLOWED_CIDRS`。测试专用回环传输不会进入生产构建。

管理员通过 `GET /api/v1/connectors` 的 `handoffs.ticket` 或 `handoffs.soar` 读取 `connector_id`、`origin` 和 `fingerprint`。提交 `PUT /api/v1/connectors/{connector_id}` 时只传 `label`、`expected_version`、`policy`、`handoff_profile`。最后一项填当前通道指纹。`policy.template` 需与通道一致。浏览器不可指定目的地址或密钥，旧指纹提交返回 409。公开字段 `destination_sha256` 为以站点审计密钥计算、绑定目标和两把配置密钥的 HMAC-SHA256 指纹。筛选、静默、分组、独立审核与死信重放见[通知策略](notification-policy.zh-CN.md)。

## 接收方契约

- [事件结构](handoff-v1/event.schema.json)、[回执结构](handoff-v1/receipt.schema.json) 使用 [JSON Schema Draft 2020-12](https://json-schema.org/draft/2020-12)。示例包含[首次交接](handoff-v1/event.example.json)、[接收回执](handoff-v1/receipt.example.json)和[更正消息](handoff-v1/correction.example.json)。文件示例末尾的换行不属于 HTTP 正文。示例没有可用签名，实际请求和响应必须通过验证。
- 单条 HTTPS POST，UTF-8 JSON，`schema` 为 `sahara.handoff.v1`。`channel` 为 `ticket` 或 `soar`。`operation` 为 `report` 或 `correction`。事件类型、Unix 秒、事件数量和窗口长度以外，只按类别携带中高危等级或 35 至 100 的 Agent 分数。无原始编号、请求或响应、地址、口令、日志、证据和用户文本。
- `handoff_key` 是该投递的稳定幂等键。`event_key` 是站点内同一代表事件的脱敏关联键。二者均为 64 位小写十六进制串。不同通道为同一代表事件生成不同的交接键，接收方可通过事件键关联。聚合仅标识该窗口的首条事件，需要逐条追踪时选择 `window_seconds=0`。
- 更正以新的交接键独立签收，`supersedes` 指向原交接键，`event_key` 沿用原事件键。原件回执丢失时仍可能发送更正。接收端应同时记录原键和更正关系，防止晚到的原件覆盖更正记录。

### 验证请求并防止重复登记

请求头包含 `Idempotency-Key`、`X-Sahara-Timestamp`、`X-Sahara-Receipt-Challenge` 和 `X-Sahara-Signature`。前三个值分别为正文交接键、十进制 Unix 秒和每次请求独立的随机 UUID。接收方先按双方授权的时钟误差检查时间和挑战值，再用解码后的 `request_key` 对以下字节做 HMAC-SHA256。使用单个 ASCII 句点拼接，正文为原始 UTF-8 字节，未加换行。签名头格式为 `sha256=` 后接小写十六进制摘要，比较时使用常量时间校验。

```text
timestamp + "." + handoff_key + "." + challenge + "." + request_body
```

接收方应先校验签名、用途、正文结构和交接键，再将交接键与请求正文的 SHA-256 在同一事务中持久化，提交成功后才返回 `accepted`。相同键、相同摘要再次出现，只返回针对新挑战的签收结果。相同键、不同摘要需拒绝并人工核查。按组织允许的最长人工重放和备份恢复周期保留去重记录。网络中断、进程退出或管理员重放都可能重复发起请求，接收端需要承担去重。

### 返回签名回执

只接受 HTTP 200 和不超过 4096 字节的 UTF-8 JSON。正文严格包含四个字段，拒绝重复字段和额外信息。

| 字段 | 约束 |
| --- | --- |
| `schema` | 固定 `sahara.handoff.receipt.v1` |
| `handoff_key` | 与收到的请求交接键相同 |
| `request_sha256` | 对实际请求原始正文计算 SHA-256，64 位小写十六进制 |
| `status` | `accepted` 表示已接收，`retry` 表示稍后重试，`rejected` 表示明确拒绝 |

以接收端 Ed25519 私钥签署下列连接后的原始字节。`\n` 各代表单个 LF，末尾不额外添加换行。唯一的 `X-Sahara-Receipt-Signature` 响应头为签名的标准 Base64 字符串。Sahara 通过[标准库 Ed25519 校验](https://pkg.go.dev/crypto/ed25519#Verify)后使用这份回执。

```text
"sahara.handoff.receipt.v1" + "\n" + challenge + "\n" + response_body
```

## 失败、统计和核查

| 情况 | 处理 |
| --- | --- |
| 签名有效，`accepted` | 标记 `delivered`。接收后实际处置进度仍未知 |
| 签名有效，`retry` | `handoff_retry`，排队重试 |
| 网络失败、HTTP 408、429 或 5xx | `handoff_transport`，使用原交接键和新挑战重试 |
| 签名有效，`rejected` | `handoff_rejected`，转入死信 |
| 其他 HTTP 状态、普通 2xx、回执缺失或无效、签名或摘要不符 | `handoff_unconfirmed`，转入死信，核对接收端记录后再申请重放 |

沿用原队列每分钟限额，单次超时 8 秒。自动尝试最多 8 次，以 10 秒为初始间隔按两倍退避。可重试响应中的 `Retry-After` 最多延后 1 小时。人工重放需独立批准。版本变化会取消旧版本未完成的投递。

站内投递详情及 `GET /api/v1/deliveries` 可按 `handoff` 下的两个键和 `supersedes` 对照。`notification_attempt` 审计绑定交接键、事件键、可用的请求和已验证回执摘要、结果类别及更正关系，不保存对方回执原文、签名、路径或密钥。摘要用于与接收端留档比对，单凭摘要无法重新验签。

`sahara_notification_handoff_total{channel,outcome}` 与连接器 `outcomes.handoff_*` 按尝试计数，分为 `accepted`、`retry`、`rejected`、`unconfirmed`、`correction_accepted` 和 `correction_unconfirmed`。计数不能直接用作独立事件数量或工单完成率。

## 人工核对接收后的签名状态记录

独立中心的管理员可在「通知发送记录」原始工单或 SOAR 交接行选择「下游签名状态」核对和导入接收方签名 JSON。窗口退出后清除文件及显示内容。对应管理 API 为 `GET /api/v1/deliveries/{id}/handoff-status` 和同路径 `POST`；`id` 为现有原始工单或 SOAR 投递编号。没有已签接收后状态时，返回 `reported_state: unknown`。原交接签收仍只表示接收。此入口只记录接收方已签声明，不向接收端发起调用、执行处置、创建或关闭外部工单，也不变更本地投递状态。

接收方用当前获准通道的 Ed25519 签收密钥签发 `sahara.handoff.status.v1`。提交包含 `receipt` 对象及标准 Base64 `signature` 字符串。`receipt` 的全部字段为 `schema`、`channel`、`handoff_key`、`request_sha256`、`accepted_receipt_sha256`、`external_reference`、`revision`、`previous_sha256`、`reported_state`、`observed_at`。签名输入是 UTF-8 字节 `sahara.handoff.status.v1`、一个 LF 和按键排序的紧凑 JSON `receipt`。两个摘要必须对应已持久确认的原交接请求与签收，首条 `revision=1` 且 `previous_sha256` 为空，后续使用上一条返回的 `receipt_sha256`。`external_reference` 是接收方创建的稳定不含个人信息的编号，最多 128 个 ASCII 字母、数字、点、下划线、冒号或连字符；不得随同一交接改变。`observed_at` 为不早于接收签收且不晚于当前时刻的 Unix 整秒。

工单的首个状态为 `opened`，后续允许 `in_progress`、`completed`、`failed` 或按有效前序关闭为 `closed`。SOAR 的首个状态为 `awaiting_approval`，后续按明确的签名记录进入 `approved`、`denied` 或 `failed`，取得批准后才接受 `completed`，终结状态可追加 `closed`。跳跃前序、错误版本或绑定、变更编号、回退、失效接收方配置均拒绝导入；完全相同的当前签收重投幂等。每次导入须核对当前签名独立连接器审批及配置版本。已撤销或更改通道配置后的历史签收仍可经管理员核对，`current_profile:false` 显示其历史属性。

签名原文、签名和稳定外部编号密封保存在本站经过认证的历史审计链中，仅此已授权状态读取入口显示外部编号。一般审计记录提供状态、版本和独立摘要，不能由这些字段推断执行效果。真实厂商的状态签发适配器、轮询同步和现场人员核对仍须另经授权联调。

## 本机验收

```sh
go test ./internal/notify ./internal/control ./internal/config ./internal/app -run TestNotificationHandoff -count=1
```

真实签名往返测试只使用随机密钥和本机 TLS 接收端。覆盖首次已接收但回执丢失、重启重送、重复登记保护、错误签名及键值、超长和重复字段、拒绝与更正、权限、备份恢复和文档样例。浏览器验收方法同[通知策略](notification-policy.zh-CN.md)。请在连接实际服务前另行核验双方授权、数据留存、接收端持久去重与处理流程。
