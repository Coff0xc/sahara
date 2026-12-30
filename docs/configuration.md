# 环境变量与配置参考（Go 当前实现）

本页依据 internal/config/config.go 与 internal/app 命令消费者整理。默认值来自 Config.Defaults()；有效范围只在代码有验证时列出。没有默认值或范围验证时明确说明，不推断隐藏默认值。启动行为见 [internal/app/run.go](../internal/app/run.go)。

## 加载方式

调用 config.Load 的命令从内建默认值开始读取进程环境中 TRAP_ 开头的变量，然后读取状态目录/.env，最后尝试当前目录/.env；仅当某键还未设置时文件值才生效，因此进程环境优先、状态目录文件优先于当前目录文件。Windows 环境变量名不区分大小写。文件支持一行 TRAP_NAME=value，首尾单/双引号会移除；不支持 shell 插值。serve 命令的 --state-dir 可覆盖状态目录。

有些组件不调用统一加载器，而直接用 os.Getenv 读取变量。这类值必须放在进程环境或容器 environment 中；只写 .env 不会使消费者看到这些值。它们列于最后一节。

sahara serve control、sensor、terminal、agent、publicai、gateway、trial 使用 SAHARA_BIND 作为默认 host，空值时为 127.0.0.1；命令行 --host、--port 优先。各角色没有统一端口环境变量：默认分别是 control 9000、sensor TRAP_HTTP_PORT、terminal TRAP_SSH_PORT、agent TRAP_AGENT_PORT、publicai 9084、gateway 9099、trial TRAP_TRIAL_PORT。已有受管站点的 control、sensor、terminal 可单独使用 `--site` 读取该站点的对应配置。`serve access` 和 `serve aidecoy` 使用独立 flags 与进程环境，默认分别为 127.0.0.1:9082 和 127.0.0.1:9083，不调用 config.Load。

## 通用身份、密钥与状态目录

| 变量 | 默认 | 格式/校验 | 使用范围和说明 |
|---|---|---|---|
| TRAP_RECOVERY_REPLICA | 直接启动默认关闭，生产 Compose 指向 /recovery/control-replica.db | 绝对文件路径，父目录需提前挂载，属主可写 | 控制中心和共库网关的同步副本。首次启用前停写并备份，配对后丢卷、错配或移除配置会拒绝写入。按[手册](recovery-operations.md)隔离故障域。 |
| TRAP_STATE_DIR | data | 目录路径；--state-dir 可覆盖 | SQLite、outbox 等持久状态目录；使用受限持久卷。 |
| TRAP_ADMIN_TOKEN | 空，control 必须提供 | control 角色要求至少 32 字符，且与同角色其他密钥不同 | 管理 API Bearer，只给管理员。 |
| TRAP_APPROVER_TOKEN | 空，可选 | 设置时至少 32 字符，且不同于 admin/sensor token | 独立通知审批认证。 |
| TRAP_REQUIRE_EVIDENCE_APPROVAL | false | bool，control | 为 true 时禁止管理员令牌直接读取五类原始证据和导出会话调查报告。按[双人审批](operator-access.zh-CN.md)创建证据员和审批员。 |
| TRAP_OPERATOR_OIDC_FILE | 空 | 独立的 TLS 控制中心，现有私有目录下以 `.oidc.json` 结尾的绝对路径 | 可选[组织身份登录](operator-sso.zh-CN.md)。文件含客户端秘密，不能放入发行物。受管回环站点不启用。 |
| TRAP_REQUIRE_OPERATOR_OIDC | false | `true` 或 `false`，仅独立 HTTPS control；为 true 时须配置上述 OIDC 文件 | 强制人员使用组织登录，停用兼容管理员、审批令牌和本地个人会话的认证路径。服务账号、已登记节点继续使用各自专用接口。 |
| TRAP_NOTIFICATION_MAIL_FILE | 空 | 独立 control，私有目录内以 `.mail.json` 结尾的绝对路径 | [固定收件人与 SMTP over TLS 中继](notification-mail.zh-CN.md)。不随数据库备份。 |
| TRAP_NOTIFICATION_HANDOFF_FILE | 空 | 独立 control，私有目录内以 `.handoff.json` 结尾的绝对路径 | [工单与 SOAR 交接](notification-handoff.zh-CN.md)。分别审批并验证接收方签收。 |
| TRAP_GEOIP_COUNTRY_DB | 空 | 独立 control，私有本地目录下的绝对 `.mmdb` 路径，每库最多 64 MiB | 可选[离线来源归属](offline-source-context.zh-CN.md)。仅按已授权单一来源读取国家或地区代码。 |
| TRAP_GEOIP_ASN_DB | 空 | 独立 control，另一份私有本地 `.mmdb` 文件的绝对路径，每库最多 64 MiB | 可独立启用，按已授权单一来源读取 ASN 和组织。两个库均不随安装包提供。 |
| TRAP_GEOIP_COUNTRY_SHA256 | 空 | 与国家库配合的独立取得的 64 位小写十六进制 SHA-256 | 启动时对照实际加载字节。摘要不符仅停用该库；未指定摘要的旧配置不会标记为已核对摘要。 |
| TRAP_GEOIP_ASN_SHA256 | 空 | 与 ASN 库配合的独立取得的 64 位小写十六进制 SHA-256 | 启动时对照实际加载字节。摘要不符仅停用该库；未指定摘要的旧配置不会标记为已核对摘要。 |
| TRAP_SOURCE_INDICATORS_FILE | 空 | 独立 control 下私有 `.indicators.json` 绝对路径，最多 4 MiB、10,000 项 | 单一来源经审计查询[离线 IP 情报](offline-source-context.zh-CN.md)。与国家及 ASN 库分别启用。 |
| TRAP_SOURCE_INDICATORS_SHA256 | 空 | 64 位小写十六进制，和上一项同时设置 | 对照获准加载的整份文件原始字节。更改要重启中心。缺失、冲突或失效的记录不应用于处置。 |
| TRAP_SENSOR_TOKEN | 空 | sensor/terminal/agent 角色要求至少 32 字符并与其他所需密钥不同 | 节点到中心认证；优先使用逐节点凭据。 |
| TRAP_PRIVACY_KEY | 空 | sensor/terminal/agent/control 对应角色要求至少 32 字符且不可与本角色其他密钥复用 | 隐私关联/HMAC 派生用途。 |
| TRAP_CORRELATION_KEY | 空 | 若设置，至少 32 字符；多节点配置需一致 | 跨节点及协议关联投放凭据。不设置时可能退回 per-node 关联并使链不完整。 |
| TRAP_AUDIT_KEY | 空 | control 必须提供，至少 32 字符且在角色内唯一 | 审计 HMAC、报告验证及包装证据密钥。离线保管备份。 |
| TRAP_CASE_SIGNING_KEY_FILE | 空 | 控制端 Ed25519 签名私钥文件路径 | 使用 `sahara case-key` 创建专用密钥对，按[案件手册](investigation-cases.md)独立分发可信公钥。 |
| TRAP_EVIDENCE_KEY | 空 | 必须能解析为 Fernet key；sensor/terminal/agent 角色必需 | 节点本地证据加密与 outbox。密钥轮换要遵循 keyring 与恢复流程。 |
| TRAP_SENSOR_ID | edge-01 | 1–40 位小写字母、数字、连字符 | 探针 ID。设置 node ID 时必须属于该节点且以 -http、-ssh 或 -agent 结尾。 |
| TRAP_NODE_ID | 空 | 1–32 位，小写字母/数字开头，后续可含小写字母、数字、连字符 | 注册节点 ID。设置时要求 persona seed，并检查 sensor ID 归属。 |
| TRAP_PERSONA_SEED | 空 | 可选时必须为 64 位小写十六进制；注册节点必需 | 稳定的合成 Persona 种子，按节点保管。 |
| TRAP_ALLOW_LEGACY_SENSORS | false | bool | 控制端兼容旧式共享 sensor token。迁移后建议保持关闭。 |

Config.RequireSecrets 还会按角色要求 control 具备互不相同的 sensor/privacy/admin/audit secrets；sensor/terminal/agent 具备互不相同的 sensor/privacy/evidence secrets。以上必需密钥各至少 32 字符。可运行 sahara init 初始化所需密钥。

## 中心与节点连接

| 变量 | 默认 | 格式/范围 | 使用范围和说明 |
|---|---|---|---|
| TRAP_MAX_NODES | 20 | 整数 1–64 | 中心登记节点上限。 |
| TRAP_SWARM_SLOTS | 24 | 整数 0–64 | 在探针私有环境设置逻辑服务槽位。0 禁用，超过 24 要求探针监听数字回环地址，且端口与 TRAP_HTTP_PORT 一致。旧节点最多 24 个。 |
| TRAP_CONTROL_URL | http://127.0.0.1:9000 | 绝对 HTTP(S) URL，不含 userinfo、query、fragment；远端默认须 HTTPS | 节点访问中心地址。 |
| TRAP_CONTROL_CA | 空 | CA 文件路径 | 节点 HTTP 客户端附加信任的 CA；空值使用系统信任库。 |
| TRAP_CONTROL_ALLOW_HTTP | false | bool | 显式允许远端明文控制连接。只适用于受隔离网络；loopback 可用 HTTP。 |
| TRAP_CONTROL_TLS_CERT、TRAP_CONTROL_TLS_KEY | 都为空 | 证书/私钥文件路径；必须成对设置 | control 服务 TLS；私钥应限制读取权限。 |
| TRAP_NOTIFICATION_PER_MINUTE | 30 | 整数 1–600 | 中心每连接器每 UTC 分钟最多发起的通知尝试。跨进程重启保留配额状态。 |
| TRAP_WEBHOOK_ALLOWED_CIDRS | 空 | 逗号分隔 CIDR 清单 | 通知目标地址允许策略。公共地址按默认规则处理；私有/特殊网络地址需要显式 CIDR 放行。解析后的地址会在连接时校验。 |

## 监听、诱饵及运行开关

| 变量 | 默认 | 格式/范围 | 使用范围和说明 |
|---|---|---|---|
| TRAP_HTTP_PORT | 8080 | 整数 1–65535 | sensor 的 Web 监听端口。默认 HTTP，选配证书后原端口只接收 HTTPS。 |
| TRAP_SENSOR_TLS_CERT、TRAP_SENSOR_TLS_KEY | 都为空 | 独立 sensor 使用两个不同的规范绝对路径，PEM 证书链和私钥须成对配置 | 同一入口上的网页、MCP 与本机健康检查一起切换，最低 TLS 1.2。启动时核验私有文件、有效期、证书用途和密钥匹配，失败停止，不回落到 HTTP。 |
| TRAP_SENSOR_TLS_CA | 空 | 用于验证上述服务端证书的单张自签根 CA，独立 sensor 可选，使用独立的私有 PEM 文件 | 仅配 CA 会被拒绝。该信任根不用于客户端认证，也不改变 `TRAP_CONTROL_CA` 或系统信任。新建受管站点用 `setup --sensor-https` 生成三份专用文件。详见[HTTPS 预检与更新](http-compatibility.zh-CN.md)。 |
| TRAP_SSH_PORT | 2222 | 整数 1–65535 | SSH terminal listener。 |
| TRAP_AGENT_PORT | 9090 | 整数 1–65535 | Agent gateway listener。 |
| TRAP_AGENT_ENABLED | true | bool | 是否启动/允许节点 Agent gateway。该服务默认只接受回环连接，以单独 `agent_outbox` 重放；待发队列与死信各自最多 `TRAP_SPOOL_LIMIT` 行，满载时保留源证据并施加背压；死信详情没有管理 API。 |
| TRAP_AGENT_TRUSTED_PEER | 空时只允许 loopback | 私有单播 IP；serve agent | 可选允许一个精确 peer 地址访问 Agent 网关。分布式 Compose 用专用 bridge 的宿主网关地址；不要改成整段 CIDR。 |
| TRAP_SCENARIO_BUNDLE | 空表示不加载 | bundle 文件路径；sensor/publicai/terminal 启动 | 加载场景 bundle；只读挂载受信生成产物。 |
| TRAP_SCENARIO_ROLE | 空 | bundle 中角色 ID；sensor/terminal 启动 | terminal bundle 有多个 SSH role 时必须指定；单个时可推导。 |
| TRAP_WORKFLOW_CHAIN_ENABLED | false | bool | 启用[跨协议交接](protocol-chain.zh-CN.md)。需注册节点、HTTP 与 SSH 工单、MCP 及交互验证。 |
| TRAP_WORKFLOW_SSH_ADDRESS | 空 | host:port | 只读评审中展示的 SSH 地址。 |
| TRAP_WORKFLOW_MCP_URL | 空 | HTTPS /mcp 或回环 HTTP /mcp | SSH 预览中展示的 MCP 回执地址。 |
| TRAP_HTTP_JOB_ENABLED | false | bool | 在已注册节点启用报表导出只读工单，需中心允许交互验证、挑战和抽样。 |
| TRAP_SSH_JOB_ENABLED | false | bool | 在已注册节点启用副本维护虚拟命令。有效提交只生成拒绝响应。详见[实施方案](agent-implementation.zh-CN.md)。 |
| TRAP_MCP_RESTORE_ENABLED | false | bool | 已注册 HTTP 节点的[恢复工单](agent-recovery.md)。需同时启用 MCP、交互验证和诊断探针，并命中灰度。 |
| TRAP_MCP_ENABLED | false | bool | 是否启用探针端 MCP 入口；详见 [MCP 说明](mcp.md)。 |
| TRAP_SSH_RECORDING | true | bool | 是否记录 SSH 命令级取证。 |
| TRAP_SSH_REQUIRE_PLANTED | false | bool | 独立虚拟 SSH 节点开启后仅接受所选 SSH 角色下当前有效的场景合成凭据。未配置该角色的凭据时拒绝启动。默认保留宽松的模拟登录。此设置不影响宿主机 SSH。 |
| TRAP_SSH_LIFECYCLE | true | bool | 是否新建 SSH 连接阶段观测。关闭不删除本地已排队阶段。 |
| TRAP_REDIS_PORT | 0，未启用 | 整数 0–65535 | 非零时启用虚拟 Redis 诱饵监听。 |
| TRAP_FTP_PORT | 0，未启用 | 整数 0–65535 | 非零时启用虚拟 FTP 诱饵监听。 |
| TRAP_MYSQL_PORT | 0，未启用 | 整数 0–65535 | 非零时启用虚拟 MySQL 诱饵监听。 |
| TRAP_SMTP_PORT | 0，未启用 | 整数 0–65535 | 非零时启用虚拟 SMTP 诱饵监听。 |
| TRAP_SMTP_STARTTLS_ENABLED | false | 布尔值 | 独立 sensor 的[只读 SMTP STARTTLS](smtp-starttls.zh-CN.md)。需非零 SMTP 端口及通过预检的传感器证书、私钥和 CA。该监听器只汇总拒绝，无登录证据。 |
| TRAP_TELNET_PORT | 0，未启用 | 整数 0–65535，独立 sensor | 只读 Telnet 合成状态监听。可选用下列模板。 |
| TRAP_STATUS_PORT | 0，未启用 | 整数 0–65535，独立 sensor | 只读状态服务，启用时必须配置模板。 |
| TRAP_STATUS_TEMPLATE_FILE | 空 | 私有本机目录下规范绝对 `*.status.json` 路径，需启用 Telnet 或状态端口 | [只读状态模板](status-template-v2/README.zh-CN.md)及离线编辑器。 |
| TRAP_PUBLICAI_LATENCY_MS | 0 | 整数 0–15000 | publicai 合成响应延迟中位数设置；0 不额外增加该延迟。 |
| TRAP_PUBLICAI_OLLAMA | false | bool，publicai | 开启[回环 Ollama 兼容接口](ollama-compatibility.zh-CN.md)，复用合成场景与请求预算。 |
| TRAP_NARRATIVE_PROFILE | 空 | 空或 ops-portal | 受限叙事 profile 名；代码只允许列出的值。 |

HTTP、SSH、Agent、Trial 四个主应用端口必须两两不同。非零 Redis、FTP、MySQL、SMTP、Telnet 和状态服务诱饵端口也必须与其他监听不冲突。Compose 发布到宿主的端口可能另有值，应和容器内监听端口分开检查。

## 同机合成业务续办

默认每个 HTTP、MCP 或虚拟 SSH 会话独享内存账本。即使启用续办，来自同一 IP、同一节点或同一浏览器的不同会话也不会自动合并。服务重启会丢失内存数据。各入口的用法见[续办操作及跨协议示例](simflow.zh-CN.md)和[多行业合成业务演练](bizsim.zh-CN.md)。下文介绍同机 SQLite。跨主机续办请按 [PostgreSQL 配置](simflow-postgres.zh-CN.md)使用 `TRAP_SIMFLOW_POSTGRES_FILE`，与 `TRAP_SIMFLOW_DIR` 互斥，须配置完整的 `TRAP_ENTERPRISE_SITE`。

仅在隔离演练中使用。先以运行服务的本机账户[创建私有目录](private-dir.zh-CN.md)，在同机 sensor 与 terminal 各自的私有配置中填入相同设置，重启对应进程。MCP 使用 sensor 配置，仍需单独开启 `TRAP_MCP_ENABLED`。例如，Linux 下可在两个角色的 `.env` 中写入以下四行，目录应替换为实际路径。

```dotenv
TRAP_SIMFLOW_ENABLED=true
TRAP_SIMFLOW_DIR=/home/lab/Sahara-SimFlow
TRAP_SIMFLOW_SITE=lab-a
TRAP_SIMFLOW_GENERATION=run-1
```

| 变量 | 默认 | 启用时的要求 |
|---|---|---|
| TRAP_SIMFLOW_ENABLED | false | 仅显式开启才打开所选账本。关闭后重启不再访问旧账本，文件仍保留。 |
| TRAP_SIMFLOW_DIR | 空 | 已有的专用本机私有目录，规范绝对路径。Windows 示例为 `D:\Lab\Sahara-SimFlow`。程序只打开目录内固定的 `simflow.db`。 |
| TRAP_SIMFLOW_SITE | 空 | 本地配置的站点标识，1–32 个小写英文字母、数字或连字符，首位为字母或数字。 |
| TRAP_SIMFLOW_GENERATION | 空 | 本轮演练标识，格式同站点。新一轮使用新值，所有参与进程同步更新。 |

仅使用支持 SQLite 锁的本机磁盘。Windows 要求固定盘及私有 ACL，Linux 和 macOS 使用私有目录（建议 0700）。不接受网络共享、符号链接或重定向目录。目录缺失、权限过宽、配置不完整或数据库无法初始化时，启用该功能的服务会停止启动。请检查两端的路径和文件权限，保留原库排查。

同一库按本机角色配置中的 `TRAP_ENTERPRISE_SITE`、站点和代次共同隔离。企业环境应在两个角色上配置相同的完整企业绑定，包括租户。未配置企业绑定时，仅依赖专用目录、站点和代次，请为不同租户分开配置。控制台登录身份不参与账本选择。切换代次不会删除旧数据，切回旧值仍可打开未过期账本。

- `workspace_create` 创建空工作区并仅向参与者返回一次合成续办码。`workspace_open` 用该码显式接入，重启后仍可恢复订单、库存、历史和幂等回执。只通过参与端专用输入传码，勿放进网址、命令行、模型提示、日志或工单。
- 已接入时，须先 `workspace_leave` 再切换。退出只解除当前会话的绑定，并返回其仍有效的内存账本，不复制或删除共享数据。过期和读取失败不会自动回退。新建或接入失败不会覆盖已有绑定。
- 每库最多 512 个有效工作区，有效期从创建起固定 24 小时。过期后不可续办，打开数据库或新建工作区时清理过期记录。并发写入或回执不确定时，先查询最新状态，用原请求号和相同参数重试。中心事件记录操作预检，最终结果以账本回执和最新查询为准。
- 续办码仅用于合成业务，不能用于登录或改变权限。原有认证、会话期限、暂停和证据检查仍生效。公共模型适配器不打开此库。

新站的回环草稿与发布见[本机初始化](setup-auto.zh-CN.md)。调查页可按需配置[来源证据](source-signals.zh-CN.md)与[离线公开通报](kev.zh-CN.md)。

## Trial 服务

| 变量 | 默认 | 格式/范围 | 使用范围和说明 |
|---|---|---|---|
| TRAP_TRIAL_PORT | 9085 | 整数 1–65535 | trial 服务的默认 listener port；命令 --port 可覆盖。 |
| TRAP_TRIAL_TLS_CERT、TRAP_TRIAL_TLS_KEY | 都为空 | 证书和私钥路径，必须成对 | trial TLS。 |
| TRAP_TRIAL_ALLOW_HTTP | false | bool | 允许非 loopback trial listener 在没有 TLS 时启动。远程生产使用 TLS；不要用它向不可信网络开放明文。 |

Trial 使用审计密钥保护账本/报告；独立协议和运维流程见 [Trial 协议](trial-protocol-v1.md) 与 [Trial 运维手册](trial-operations.md)。

## 容量、存储和资源

管理员在“运营报告”的事件接纳服务水平或 `GET /api/v1/telemetry` 的 `stages.ingress_service_levels` 查看分子、分母和观测成功率。计数范围是已进入站点交互处理器的请求，按完成时间统计，包含独立重试，不受报告的节点、协议或任务筛选影响。仅在所选窗口具有完整回执覆盖且存在适用请求时，按当前配置的目标评估错误预算：允许失败数为 `floor(适用请求数 × (10000 − 目标基点) / 10000)`，剩余为允许失败数减去实际失败数。窗口未完整覆盖、无适用请求或目标未配置时，错误预算为空。无法分类的回执从观测次数中排除并将所选窗口标为部分覆盖，单独报告无效回执数量。历史期间不同目标应由运营记录独立核对，当前配置用于本次评估。

| 变量 | 默认 | 格式/范围 | 使用范围和说明 |
|---|---|---|---|
| TRAP_RETENTION_DAYS | 7 | 整数 1–365 | 中心事件保留天数。 |
| TRAP_INGRESS_ADMISSION_SLO_BPS | 0 | 整数 0–10000，control | 站点交互接纳成功率目标（基点，9990 表示 99.90%；0 表示尚未配置）。成功包括新接纳及幂等重试，容量、副本和接纳失败计为错误；验证、政策及冲突拒绝排除。 |
| TRAP_INGRESS_HANDLER_SLO_BPS | 0 | 整数 0–10000，control | 同一适用请求分母的服务端处理完成目标。接纳后未记录处理错误才计入成功，客户端是否收到响应为未知。 |
| TRAP_RETENTION_ARCHIVE_REQUIRED | false | bool，control | 启用后停用中心自动清理。受管站点和未配对的独立中心需按[归档先行维护](storage-operations.zh-CN.md)定期停机创建并核验对应归档，再清理到期中心记录。 |
| TRAP_PILOT_COUNTERS | false | bool，control | [拆分站点观测试点](pilot-acceptance.zh-CN.md)可选择启用。中心通过既有心跳协商，由已登记的 HTTP、SSH 角色附加持久队列拒收计数和起算时间，受保护的健康接口同时报告中心版本、架构版本和节点登记版本。旧节点缺少持久计数时按未知处理。 |
| TRAP_MAX_EVENTS | 100000 | 整数 100–10000000 | 中心事件容量；满时会拒绝新事件。 |
| TRAP_SPOOL_LIMIT | 10000 | 整数 10–100000 | 节点本地交付队列容量，多个组件各自使用配置值；Agent 待发队列和死信分别受此上限约束。增大前评估磁盘和恢复耗时。 |
| TRAP_SSH_LIFECYCLE_MAX_EVENTS | 100000 | 整数 3–10000000 | 中心 SSH lifecycle 全局容量。 |
| TRAP_SSH_LIFECYCLE_MAX_EVENTS_PER_NODE | 100000 | 整数 3 到全局容量，且不能超过全局值 | 单节点 SSH lifecycle 容量。 |
| TRAP_EVIDENCE_ADMISSION_DAYS | 0 | 0 到 TRAP_RETENTION_DAYS，control | 可选的已认证加密证据新事件接纳时间窗。0 保持原离线补传；启用时拒绝过期或超前 5 分钟的首次接纳，留存事件的相同重试仍按原幂等机制处理。 |
| TRAP_REQUESTS_PER_MINUTE | 120 | 整数 1–10000 | 基准请求限流；仍受路径/节点限流和并发闸门约束。 |
| TRAP_TRUSTED_PROXY_CIDRS | 空 | 逗号分隔 IP 或 CIDR，control / sensor / publicai | HTTP 可信代理名单，仅对名单中的直接 TCP 对端解析 X-Forwarded-For。默认忽略转发头。 |
| TRAP_MANAGED_PROXY_CIDRS | 空 | 逗号分隔 IP 或 CIDR | 由内置部署追加的可信代理地址，与手工配置并存。共享回环或宿主桥接入口允许未带头的直连。 |
| TRAP_REQUIRED_PROXY_CIDRS | 空 | 逗号分隔 IP 或 CIDR | 专用代理地址，必须同时提供有效来源链和单一 http/https 协议值；缺失或无效时拒绝。 |
| TRAP_MINIMUM_DISK_MB | 64 | 非负整数，换算字节后须在 int64 范围内 | control readyz 最低磁盘剩余阈值，单位按 MiB 计算。使用[存储巡检](storage-operations.zh-CN.md)提前检查容量并预留恢复空间。 |
| TRAP_SSH_CONNECTIONS | 64 | 整数 1–1024 | SSH 并发连接上限。 |
| TRAP_SSH_IDLE_SECONDS | 300 | 整数，至少 1 | SSH idle 超时秒。 |
| TRAP_SSH_SESSION_SECONDS | 1800 | 整数，至少 1 | SSH session 超时秒。 |

存储、队列和恢复边界见 [产品能力说明](product-capabilities.md) 与 [部署验收](deploy-acceptance.md)。

## 受限模型调用

| 变量 | 默认 | 格式/范围 | 使用范围和说明 |
|---|---|---|---|
| TRAP_LLM_URL | 空，未配置上游 | 绝对 HTTP(S) URL，不含 userinfo、query、fragment | 配置后用于受限文本诊断请求。HTTPS 默认必需。 |
| TRAP_LLM_MODEL | 空 | 配置 URL 时必填；代码未设单独格式范围 | 请求的 model 字段。 |
| TRAP_LLM_KEY | 空 | Bearer credential；未设置最小长度 | 仅发往模型 endpoint，作为第三方密钥保管。 |
| TRAP_LLM_ALLOW_HTTP | false | bool | 明确允许 HTTP 模型 endpoint；只用于隔离测试。 |
| TRAP_LLM_DAILY_CALLS | 200 | 整数；当前无 Validate 范围 | 中心日预算。 |
| TRAP_LLM_SESSION_CALLS | 3 | 整数；当前无 Validate 范围 | 每会话预算。 |
| TRAP_LLM_TIMEOUT | 3 秒 | 0.001–20 秒 | 判定模型调用的最大耗时。达到上限后保存规则回应。中心为回应落盘另留最多 2 秒。 |

以上 TRAP_LLM_* 用于受限合成诊断文本。见 [公开 AI 适配器](public-ai-adapter.md)。

### 回环研判网关与只读助手

在控制中心的私有环境中配置以下参数。全部留空时停用。配置任一非空项后，URL 和实际模型 ID 均必填。配置无效会阻止加载，错误信息不回显配置值。网关应在控制中心所在的网络命名空间内运行，使用本地权重并关闭外部转发。

| 变量 | 默认 | 格式/范围 | 用途 |
|---|---|---|---|
| TRAP_REVIEW_URL | 空 | HTTP(S) 回环 IP、显式端口 1–65535、完整路径 | 例如 `http://127.0.0.1:11434/v1/chat/completions`。拒绝域名、用户信息、查询串、片段和重定向。不使用环境代理。 |
| TRAP_REVIEW_MODEL | 空 | 最长 256 个 ASCII 字符 | 实际请求的模型 ID，如 `team/local-2.5:7b`。以斜杠分隔名称，可用冒号追加标签。每段以字母或数字开头，其余可含字母、数字、点、下划线或连字符。 |
| TRAP_REVIEW_ALIAS | 自动 | 1–96 个 ASCII 字符，字母或数字开头，其余可含字母、数字、下划线或连字符 | 界面、预留和审计共用的公开标识。未指定时沿用符合格式的模型 ID，其余使用 `review-` 加模型 ID 的 SHA-256 前 24 位十六进制字符。 |
| TRAP_REVIEW_KEY | 空 | 可选的 Bearer 令牌，最多 4096 字符 | 仅发送至上述回环地址的 Authorization 请求头。留空不发鉴权头，不继承 TRAP_LLM_KEY。不要把密钥写进模型名、别名或 URL。 |
| TRAP_REVIEW_TIMEOUT | 60 秒 | 0.001–120 秒 | 自动研判、手动复核、助手每个阶段和编排草稿每次调用各自计时。后台筛查另有 6 秒上限。上层请求可提前取消。 |

`configured` 仅说明配置完整且格式有效。检查可用性时，在本地隔离样本上发起对应操作，按调用 ID 核对审计结果。读取配置不会请求网关或消耗额度。网关须支持非流式聊天请求及 `max_completion_tokens`，单条回复的 `finish_reason` 必须为 `stop`，且不能包含工具调用。每次输出上限为 256 个令牌，响应体上限 16 KiB。

自动研判只传固定类别、样本顺序、粗略时间间隔和局部引用。交接标记和已核验关联分开表示。必需 AI 的规则要求两种不同解释、各自的有效引用、局限和有依据的人工复核建议。单条普通事件可以在两种解释中引用同一条记录。旧手动查询可兼容纯排序，必需 AI 的规则拒绝纯排序。助手的规划与综合分开调用，输入限于受约束的问题、允许的技能名和数字摘要。

研判、筛查、助手与编排草稿共享每日 200 次的 UTC 预算。每次请求先预留，已发出的失败请求仍占用预算。缺配为 `model_unconfigured`，格式或引用错误为 `invalid_response`，超时为 `timeout`，本地日限为 `daily_limit`，上游限额或令牌超限为 `budget_exceeded`。未取得有效分析时，必需 AI 的自动研判保留待处理状态。

## 未统一加载的直接环境变量

这些变量由命令或组件直接调用 os.Getenv 读取，不在 config.Load 的映射内。缺少默认值的项目明确写“未设置/启动时报错”，不推断默认。部署时用进程环境或容器 environment 注入。这里包含非 TRAP_ 的 SAHARA_BIND，因为命令启动时直接读它。

| 变量 | 默认/缺省行为 | 格式和消费者 | 说明 |
|---|---|---|---|
| SAHARA_BIND | 空时 serve role 使用 127.0.0.1 | host/IP 字符串；internal/app/run.go | serve control/sensor/terminal/agent/publicai/gateway/trial；--host 覆盖。 |
| TRAP_HUB_HOST / TRAP_HUB_IP | 必填 | 分布式节点 Compose 的中心主机名与固定 IP | 主机名必须与 `TRAP_CONTROL_URL` 一致。地址与端口需匹配[节点宿主机出站策略](../deploy/node-egress.md)，TLS 仍按主机名校验。 |
| TRAP_NODE_EGRESS_NETWORK / TRAP_NODE_EGRESS_BRIDGE | `sahara-node-egress` / `br-sah-node` | Compose 网络名 / Linux bridge 名；compose.node.yaml | 可选覆盖 HTTP/SSH/public-AI 节点出口网络和宿主 nftables 匹配的 bridge。 |
| TRAP_AGENT_EGRESS_NETWORK / TRAP_AGENT_EGRESS_BRIDGE | `sahara-agent-egress` / `br-sah-agent` | Compose 网络名 / Linux bridge 名；compose.node.yaml | 可选覆盖 Agent 专用出口网络和宿主 nftables 匹配的 bridge。Agent 网段与网关分别由 `TRAP_AGENT_SUBNET`、`TRAP_AGENT_GATEWAY` 设定。 |
| SAHARA_NODE_BRIDGES | `br-sah-node,br-sah-agent` | 逗号分隔，唯一 Linux interface 名且每个不超过 15 字符；宿主 `apply-node-egress.py` | 应与节点 Compose 中两种 egress bridge 完全一致；多项目同机时列出所有实际 bridge。 |
| TRAP_ACCESS_USER | 未设置时 access 启动校验失败 | 1–64 个非空白字符；serve access | 外层管理登录用户名。 |
| TRAP_ACCESS_PASSWORD_HASH | 未设置时 access 启动校验失败 | bcrypt hash，cost 10–14；serve access | 密码只存 bcrypt hash。 |
| TRAP_ACCESS_ORIGIN | 未设置时 access 启动校验失败 | HTTPS origin，不带 path/credentials/query/fragment；serve access | 外层登录的可信公开 origin。 |
| TRAP_GATEWAY_DEFAULT_CLUSTER | 空时采用 default | cluster 字符串；serve gateway | Envoy external processor 的 fallback cluster label。 |
| TRAP_GATEWAY_DEBUG | 空时关闭 | 仅精确等于 true 时开启；serve gateway | Gateway debug 开关。 |
| TRAP_AIDECOY_DATABASE | 空表示管理端显示未配置 | AI journal 文件路径；control handler | 设置后管理 API 尝试只读打开 journal。 |
| TRAP_AIDECOY_EVIDENCE_KEY | 未设置会导致 journal 打开/校验失败 | AI journal 加密 key；control、serve aidecoy、AI backup/migrate/verify | 与节点 TRAP_EVIDENCE_KEY 分开管理。 |
| TRAP_AIDECOY_GATEWAY | 空表示 control 不加载配置 | gateway.json 路径；control handler | 供 AI decoy 状态页检查 scenario/credential coverage；只读挂载。serve aidecoy 使用必需的 --gateway CLI flag。 |
| TRAP_AIDECOY_TRUSTED_PROXY | 空表示没有 trusted proxy override | 单个 IP；serve aidecoy | 只信任该 socket peer 转发的 X-Forwarded-For；不能写 CIDR。 |

outbox-verify 命令也通过进程环境直接读取已在统一表出现的 TRAP_EVIDENCE_KEY；使用 --control-database 做 keyring 校验时，还直接读取 TRAP_NODE_ID、TRAP_AUDIT_KEY。因此这几个命令场景下，不能只把相关值放在 config.Load 会读的 .env 里。

## aidecoy 命令行专用默认值

sahara serve aidecoy 不经通用 serve role 和统一配置 loader；它使用 CLI flags：--host 默认 127.0.0.1，--port 默认 9083，--gateway 必填，--state-dir 默认 data，--max-events 默认 100000，--excerpt-bytes 默认 0（关闭摘录）。端口需在 1–65535；max-events 和 excerpt-bytes 会传给 journal/handler。TRAP_AIDECOY_EVIDENCE_KEY 与可选 TRAP_AIDECOY_TRUSTED_PROXY 仍来自进程环境。单机部署通过 [standalone-compose.sh](../deploy/standalone-compose.sh) 清除宿主机继承的同名变量，从站点 `release.env` 读取 `TRAP_AIDECOY_EXCERPT_BYTES`（默认 0，范围 0–512）并传为启动参数。直接使用 Docker Compose 时宿主 shell 的值优先。不要把 AI journal 的本地状态路径与控制端 TRAP_STATE_DIR 混为一谈。

角色启动前检查必需密钥、节点/sensor ID 组合、TLS 文件配对、监听端口冲突、远端 HTTP 限制及磁盘阈值。`ai-backup`、`ai-migrate`、`ai-verify` 从进程环境读取 `TRAP_AIDECOY_EVIDENCE_KEY`，不读配置目录 `.env`。Compose 端口映射、管理入口和部署边界见 [README](../README.md) 与 [架构说明](architecture.md)。

包括备份、离线校验与所有试验命令的参数、输出和写入边界见[完整 CLI 参考](cli.md)。


### HTTP 可信代理

使用反向代理时，在中心、HTTP 探针或 PublicAI 的角色环境文件中配置 `TRAP_TRUSTED_PROXY_CIDRS`。仅填入实际代理的 IP 或受控 CIDR，例如单机回环代理使用 `127.0.0.1`。直连部署保持为空。代理必须覆盖外部提供的 `X-Forwarded-For` 和 `X-Forwarded-Proto`；多级部署必须保证各可信跳正确追加来源并由最后一跳提供可信的协议值。无效的地址链被拒绝。未受信任的直接对端提供的转发头不会用于来源识别。

通过可信代理转发的管理员请求仅在实际 TLS 或可信的 `X-Forwarded-Proto: https` 下满足安全传输校验。探针本地健康及本地模型入口仍要求直接回环。按部署边界限制中心和探针的直接监听端口，避免外部调用绕过代理层。

内置单机 Compose 为仅回环发布的中心和 PublicAI 配置宿主桥接网关 `172.30.80.1`，不会改变公网直连探针的默认信任。分离中心 Compose 使用独立 ingestion 网络和固定入口 IP `172.30.83.2`、固定中心 IP `172.30.83.3`，强制入口提供完整转发头。若网段冲突，同时设置 `TRAP_HUB_INGRESS_SUBNET`、`TRAP_HUB_INGRESS_PROXY_IP` 与 `TRAP_HUB_CONTROL_IP`，并通过角色隔离检查。已有动态 ingestion 网络升级时，先停机并完成经过验证的数据库备份，保留数据卷，按新的网络定义重建网络后再启动，禁止把整个 Docker 网段列为可信代理。
