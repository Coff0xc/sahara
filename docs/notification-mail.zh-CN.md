# 受信邮件中继

邮件通知默认关闭。独立控制中心可以通过一个固定的受信中继向一个固定的值班邮箱发送脱敏摘要。仅中继确认 SMTP 接收后才标记为已送达。该状态无法证明最终送到邮箱、已读或完成处置。Sahara 不读取退信邮箱，也不接收异步 DSN。需要追踪后续退信时请查中继记录。

`TRAP_SMTP_PORT` 是低交互蜜罐的监听端口，和此出站配置无关。`sahara setup` 管理的单机站点不允许引用外部中继文件。预检、备份、恢复和启用检查会拒绝不支持的配置。独立部署应另行保管中继配置与访问权限，数据库备份不含该文件。

## 准备配置

1. 仅在获授权的独立控制中心配置 `TRAP_NOTIFICATION_MAIL_FILE`，指定本机私有目录中以 `.mail.json` 结尾的规范绝对路径。使用服务账号独占读写的常规文件，禁止共享路径、符号链接与硬链接。Unix 目录和文件建议分别为 0700、0600，Windows 使用受限 ACL。请勿放入仓库、站点目录或 Web 静态目录。
2. 将下列虚构地址按批准的收发范围替换。配置最大 16 KiB，UTF-8 JSON，字段区分大小写。未知字段和重复字段会导致启动失败。
3. 在维护窗口重启。启动只做本地配置检查，无试发。文件缺失、权限或内容错误会阻止启用。首次配置还需管理员提交和独立审批。

```json
{
  "domain": "sample.invalid",
  "relay": "smtp.sample.invalid",
  "from": "alerts@sample.invalid",
  "to": "duty@sample.invalid",
  "max_per_minute": 4
}
```

- `domain` 使用小写 ASCII 域名。`relay` 必须是该域或其子域，禁止 IP、端口和 URL。收件地址和发件地址属于相同的受信域，必须不同。仅支持简单 ASCII 邮箱，禁止显示名、多收件人、抄送及自定义邮件头。
- 中继支持授权网段免登录或 TLS 内的 AUTH PLAIN。需要登录时在私有文件中同时增加 `username` 和 `password`，分别最多 128 与 256 个可打印 ASCII 字符。请勿将值输入控制台、日志或命令行。客户端不发送蜜罐交互中出现的任何账号或口令。
- `max_per_minute` 为 1 至 60 的整数。每个 UTC 自然分钟按它与 `TRAP_NOTIFICATION_PER_MINUTE` 的较小值限制尝试次数。重试、更正、重放和配置修订共享同一个持久预算。
- 只支持 TCP 465 隐式 TLS，最低 TLS 1.2，按系统信任链和配置的中继主机名验证证书。SMTP 交互从 TLS 建立后开始，不尝试明文、STARTTLS、其他端口、代理或 MX 路由。全部解析地址须通过现有通知出站检查，私有网段按需使用 `TRAP_WEBHOOK_ALLOWED_CIDRS` 精确授权，禁止回环及链路本地。单次超时 8 秒，接收的 TLS 与 SMTP 数据总计最多 256 KiB。参见 [隐式 TLS 提交规范](https://www.rfc-editor.org/rfc/rfc8314.html) 和 [Go TLS 配置](https://pkg.go.dev/crypto/tls#Config)。

## 预览、审批和停用

- 打开「诱饵」→「告警通知」，选择「电子邮件」。未配置时仍可预览合成样例。配置后核对受信域、有效限速与配置指纹，选择类别、风险门槛和合并窗口，提交独立审批。每个站点最多一个邮件连接器，占用一个连接器名额。
- 管理员 `GET /api/v1/connectors` 的 `mail` 返回可用性、固定 `connector_id`、受信域、有效速率和指纹。提交到 `PUT /api/v1/connectors/{connector_id}`，只传 `label`、`expected_version`、`mail_profile` 和 `policy`。`mail_profile` 取当前 `mail.fingerprint`，策略 `template` 取 `email`。不传 `url` 和 `secret`。`mail://` 开头的公开域摘要仅用于显示。
- 审批员应经独立渠道向持有私有配置的运维人员核对指纹及授权范围。此处 `destination_sha256` 表示以审计密钥计算的 HMAC-SHA256 配置指纹，覆盖文件全部字节，不能用普通文件摘要比对。控制台不显示邮箱、登录名、认证材料及中继响应原文。
- 私有文件在启动时读取。文件改动在重新启动时生效，换行或空白变化也会使旧审批失效。删除环境变量并重启即可关闭。变更或移除时旧的活动和待审配置自动撤销，未完成投递取消并写入 `connector_mail_profile_changed` 审计。请在轮换前核查队列，重新提交和审批后只处理新事件。需要立即暂停时在控制台撤销连接器。
- 标题固定为 `Sahara security notification`。正文只含类别、风险、UTC 时间、摘要编号和可选的合并计数。每次重试使用相同 Message-ID。更正邮件使用新的 Message-ID，正文沿用原摘要编号，无法删除收件箱中的副本。预览命令和投递生命周期见[告警通知策略](notification-policy.zh-CN.md)。

## 接收结果与运行维护

| 场景 | 队列及处置 |
| --- | --- |
| DATA 结束后中继确认 | `delivered`。QUIT 失败不触发重复投递 |
| `smtp_temporary`、`smtp_transport`、`smtp_tls` | SMTP 4xx、传输或 TLS 握手问题，按 10、20、40、80、160、320、640 秒退避，最多尝试 8 次。限速可能延后执行 |
| `smtp_certificate` 或 `smtp_auth` | 证书验证失败、认证方式不支持或永久认证失败，进入死信。核验中继身份和授权 |
| `smtp_recipient_rejected` 或 `smtp_rejected` | 收件地址或其他阶段的 5xx 拒绝，进入死信。请核对中继日志和投递范围 |
| `smtp_receipt_unknown` | 消息结束后缺少明确回执，或上一次进程在投递中断开且租约过期。停止自动重试，核对中继日志后按需申请重放，需独立批准。可能重复收件 |

各尝试结果计入 `sahara_notification_email_total{outcome="…"}` 和连接器 `outcomes.mail_*`。签收数包含更正邮件。队列、死信、限流和延迟沿用现有通知指标，审计中仅存结果分类和关联标识。同步响应分类依据 [SMTP 命令和返回码](https://www.rfc-editor.org/rfc/rfc5321.html)，异步退信不计入这些指标。

## 本机验收

```sh
go test ./internal/notify ./internal/control ./internal/app ./internal/config -run TestNotificationMail -count=1
```

套件使用随机回环端口、临时证书和合成地址，测试专用拨号器只连接本机接收端。覆盖认证、证书和明文拒绝、4xx、5xx、回执丢失、异常重启、限速、重放审批、更正、配置轮换、审计及站点备份恢复边界。设置 `SAHARA_UI_PYTHON` 和 `SAHARA_UI_CHROMIUM` 后运行 `go test ./internal/control -run TestNotificationPolicyBrowser -count=1` 可检查浏览器审批流程。测试不连接真实服务或收件人。
