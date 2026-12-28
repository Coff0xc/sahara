# 本机合成 SMTP 的 STARTTLS

独立 `sensor` 可在已有的 SMTP 控制端口上提供可选 TLS 升级。仅用于自有、授权、隔离环境的客户端兼容性验证。初始欢迎语和首次 EHLO 仍是明文。升级前后均禁止认证、投递、收件、正文和转发。没有邮箱、投递队列、外部中继或隐式 TLS 监听器。实际告警邮件的[独立通知渠道](notification-mail.zh-CN.md)另行配置。

## 显式启用

1. 选择已登记且控制策略有效的独立传感器。先在该角色的私有配置中按[采集端 HTTPS 手册](http-compatibility.zh-CN.md)设置 `TRAP_SENSOR_TLS_CERT`、`TRAP_SENSOR_TLS_KEY`、`TRAP_SENSOR_TLS_CA`。本功能要求三项齐全。证书需要匹配回环 IP `127.0.0.1`。服务启动前检查私有文件、证书链、日期、服务器用途和密钥匹配。不要在控制中心、终端或共享配置中填写这组变量。
2. 在同一份配置中设置以下两项。示例的 2525 仅作回环测试，需为空闲且不与其他监听器冲突的端口。每项保留一次。默认端口 0 表示不启用 SMTP，默认开关为 `false`。受管 `setup` 站点不启用附加 SMTP 监听器。

```dotenv
TRAP_SMTP_PORT=2525
TRAP_SMTP_STARTTLS_ENABLED=true
```

3. 从该角色目录运行 `sahara serve sensor --host 127.0.0.1`。Web 入口同时使用 HTTPS。SMTP 复用启动时已经载入内存的同一份服务器证书和私钥，只在客户端请求升级后才协商 TLS。开启 HTTPS 不会自动打开 SMTP 或启用升级，也不会更改 Redis、MySQL、FTP 等端口。
4. 为隔离客户端单独指定本站公开根副本，按连接地址验证 IP 和证书链。不要导入系统信任库、关闭校验、录入账号信息或发送邮件。私钥仅留在采集器。更新证书时需重启此角色，若根发生变更，同步更新专用客户端并分别核对 Web 与 SMTP。若必须使用加密客户端但未发现升级能力、证书验证失败或握手超时，应停止本次连接。

## 正常控制对话

| 阶段 | 应观察到的结果 |
| --- | --- |
| 连接已接纳 | 服务发出 220 欢迎语。普通 HELO 不协商 ESMTP 扩展，使用 EHLO 后看到 HELP 和无参数的 STARTTLS，不含 AUTH 或 PIPELINING。 |
| 升级 | 单独的 STARTTLS 获得 220，然后使用 TLS 1.2 或 1.3。握手开始后不接受明文继续对话。 |
| 重新问候 | 无第二条欢迎语。丢弃之前的问候状态和明文解析缓冲，客户端重新发送 EHLO，只获得 HELP，不再宣告 STARTTLS。 |
| 正常结束 | NOOP、RSET 返回 250，HELP 返回 214，QUIT 返回 221 并关闭。 |

协商次序及握手后的状态重置依据 [RFC 3207 第 4 节](https://www.rfc-editor.org/rfc/rfc3207.html#section-4) 和 [第 4.2 节](https://www.rfc-editor.org/rfc/rfc3207.html#section-4.2)。命令次序与应答分类参考 [RFC 5321 第 4.1.4 节](https://www.rfc-editor.org/rfc/rfc5321.html#section-4.1.4) 和 [第 4.2 节](https://www.rfc-editor.org/rfc/rfc5321.html#section-4.2)。这里仅实现受限控制对话。先要求 EHLO、限制连接时长、拒绝邮件操作与禁用认证均为本地产品边界。

- 默认关闭升级时，STARTTLS 返回 502。开启后缺少 EHLO 或重复升级返回 503，携带参数返回 501。若读取到升级命令后还有已缓冲的明文命令，返回 503 并关闭。开始握手后失败直接断开，不切回明文。
- 控制命令仍须以 CRLF 结尾，单行最多 512 字节。所有附加监听器合计最多 64 条连接。原连接的 8 秒期限和 32 条命令预算跨升级连续生效，含两次 EHLO 和 STARTTLS。若最后一个命令额度用于升级，返回 454 后断开。TLS 握手最多 3 秒，读写均受原连接剩余时间约束。握手通过后恢复原连接的读写期限。暂停、策略失效和停机仍适用。
- 不接受 MAIL、RCPT，客户端可执行重置、查询帮助或退出。AUTH、DATA、BDAT 直接拒绝并关闭，不进入认证或正文读取状态。收到的命令仅做有界分帧和必要的动词、语序判断，不解析认证参数，不回显或保存信封地址、参数或正文。

## 怎么核对状态和留存

在本机用同一专用根验证 HTTPS，读取 `/_sensor/healthz` 的 `lure_protocols`。仅在该监听器启用升级时出现 `smtp_starttls`。以下字段均为本次进程启动以来的累计值，重启后重新计数。

| 位置 | 含义 |
| --- | --- |
| `smtp_starttls.started` | 实际进入握手的次数，不计语法或顺序拒绝 |
| `smtp_starttls.tls12`、`smtp_starttls.tls13` | 对应版本握手成功的次数 |
| `smtp_starttls.failed`、`smtp_starttls.timed_out` | 失败总数及其中的超时次数。超时已包含在失败内，不能相加。进程关闭中断的握手也可能计入失败 |
| `smtp_starttls.auth_refusals` | 升级前后 AUTH 拒绝的合计次数，也包含在通用拒绝数内 |
| `listeners.smtp` | 连接、命令、拒绝、超时等[通用计数](low-interaction-compatibility.zh-CN.md)。非超时握手失败可同时记为 IOErrors |

连接排空后 `started = tls12 + tls13 + failed`。尚有握手时等式左侧可能更大。中心继续接收原有协议汇总，v1 心跳不含这里的 TLS 分项。中心已有的 `login_records` 只表示该协议具备登录计数字段。

**开关会影响登录证据。** 未开启时，原 SMTP 的 AUTH 拒绝仍使用固定结果摘要，既有加密证据按策略包含来源 IP。开启后，该 SMTP 监听器无论对方是否完成升级，都只保留汇总计数，不再为 AUTH 创建登录事件或来源地址证据，不生成逐封邮件记录。历史记录仍服从原有权限和留存规则。拒绝数不代表独立客户端数、已收邮件数或一次成功认证。

## 本机复验

在源码根目录运行。依赖预先备好的 Go 工具链和模块，不需要安装邮件服务器。所有连接只到本轮测试的临时回环地址。

```text
go test -p 1 -count=1 -v -run "^TestSMTP(StartTLS.*|ControlClient)$" ./internal/config ./internal/lureproto ./internal/app
```

- `TestSMTPStartTLSConfig`、`TestSMTPStartTLSOptIn` 验证默认关闭、角色隔离、必需配置和证书缺失拒绝。
- `TestSMTPStartTLSClient` 用 Go `net/smtp` 分别固定 TLS 1.2 和 1.3，核对重新问候、拒绝后的控制对话与正常关闭。`TestSMTPStartTLSSequence`、`TestSMTPStartTLSBufferedBoundary` 核对语序、状态清空和缓冲边界。
- `TestSMTPStartTLSRefusals`、`TestSMTPStartTLSLimits`、`TestSMTPStartTLSFailureAndTimeout`、`TestSMTPStartTLSPauseAndStop` 核对聚合拒绝、零事件、零积压、超限、错根、等待超时、恢复、暂停与关停。
- `TestSMTPStartTLSSensorLoopback` 启动隔离临时中心和实际 `serveSensor` 入口，核实错误根在监听前被拒绝。通过预检后将合成私钥文件移到同目录的空闲名称，核对新建的 HTTPS 和 SMTP TLS 连接仍呈现同一已验证叶证书，并从本机 HTTPS 读取汇总。
- 可按[独立客户端复验](low-interaction-compatibility.zh-CN.md)选择 `TestLowInteractionClients/FTPAndSMTP`，用 Python `smtplib` 复核默认及启用两种对话。该项只接收本轮临时公开根。

这些用例没有注册外部邮箱或发送邮件，未验收跨机部署、长期负载或外部客户端矩阵。
