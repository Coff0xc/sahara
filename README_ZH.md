[![Sahara · AI Agent Honeypot](.github/assets/cover.jpg)](.github/assets/cover.jpg)

# Sahara

[![CI](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg)](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml)
[![Release](https://img.shields.io/github/v/release/Coff0xc/sahara)](https://github.com/Coff0xc/sahara/releases)
[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8.svg)](go.mod)
[![License](https://img.shields.io/badge/license-AGPL--3.0-red.svg)](LICENSE)

[English](README.md) · [界面截图](#界面截图) · [快速开始](#快速开始) · [功能参数](#功能参数) · [未来规划](#未来规划) · [中文文档](docs/README.zh-CN.md)

Sahara 是面向安全运营、事件调查和 AI Agent 评测团队的**开源蜜罐与防御实验平台**。你可以搭建一个合成企业，观察访客如何使用网页、终端和工具接口，再把一次访问整理成能离线复核的案件。也可以关闭全部监听，在同一份历史数据上比较不同防御策略。

例如，一张只读工单从 HTTP 发出，在 SSH 中完成预览，最后由 MCP 返回回执。调查员可以从回执反查两次交接，核对每一步看到的版本、权限决定和缺失的证据。即使多个会话共用一个 IP，系统也只把有交接证据的步骤标为已验证。

[新版功能清单、实际入口与验收步骤](docs/product-acceptance.zh-CN.md)

**当前开发源码版本为 2.14.0-dev，控制库使用 schema 23。** 这是尚未正式发布的试点版本。用 `setup` 建立的上一版站点（控制库 22）须停机后[升级到新目录](docs/site-upgrade.zh-CN.md)。本版中心和网关启动时会拒绝旧库，混用历史程序仍可能改写原库。先按[独立中心停机迁移](docs/control-upgrade.zh-CN.md)预检。`verify-audit` 只读核验。升级前请先[验证备份与回退](#部署与升级)。

> 仅限自有或已获书面授权的隔离环境。`suspected_agent` 是调查线索，人和脚本也可能产生相同行为。请遵守[使用边界](LEGAL.md)与[安全策略](SECURITY.md)。

## 界面截图

**管理台总览** · 本地演示生成了 8 个 HTTP 和 SSH 会话。两次尝试提交只读计划的请求均被拒绝。点击工单阶段可查看对应会话。

[![管理台展示 8 个会话、49 条事件和 2 条未关闭告警，以及只读工单各阶段的会话数](docs/screenshots/overview-zh.png)](docs/screenshots/overview-zh.png)

**跨协议调查** · 下面两张截图来自另一项合成任务。左侧从 MCP 回执追溯到 SSH 和 HTTP，右侧案件保留了 18 条事件和 2 次已验证交接。点击图片可看原图。

| [任务时间线](docs/workflow-workbench.md) | [调查案件](docs/investigation-cases.md) |
| --- | --- |
| [![SSH 签发与 MCP 兑换回执，支持追溯到上游签发事件](docs/screenshots/receipt-zh.png)](docs/screenshots/receipt-zh.png) | [![调查案件展示已验证交接、影子规则、人工关联和下载签名案件包入口](docs/screenshots/case-zh.png)](docs/screenshots/case-zh.png) |

## 核心功能

| 任务 | Sahara 提供的能力 | 参考 |
| --- | --- | --- |
| 构建合成企业 | 生成制品检索、数据目录与业务日历，检查对象引用，按节点分配场景版本并核对加载结果 | [场景编译](docs/scenario-compiler.md) · [资产导入](docs/world-inventory.md) |
| 观察访问行为 | HTTP 页面与只读工单、SSH 虚拟文件系统与命令记录、MCP 恢复预览及回执。可选 Redis、FTP、MySQL、SMTP 低交互监听 | [SSH](docs/terminal.md) · [MCP](docs/mcp.md) · [恢复工单](docs/agent-recovery.md) |
| 观察模型接口 | OpenAI 兼容的合成响应，支持投放凭据关联。独立 AI 诱饵另有加密日志及摘录上限 | [合成 API](docs/public-ai-adapter.md) · [独立日志](docs/ai-decoy-v2.4.md) |
| 调查与交付 | 按任务阶段、风险、版本和证据缺口筛选。复核或撤回人工关联，导出签名案件和脱敏 ECS 事件 | [案件](docs/investigation-cases.md) · [SIEM](docs/siem-export.md) |
| 验证防御策略 | 离线重建历史，比较四种策略对违规操作和正常任务的影响。实验分支可暂停、复制、回滚和续跑 | [防御实验](docs/defense-lab.md) |
| 评测受控 Agent | 独立试验服务接收运行时适配器的签名观测，保存控制器回执和产物来源，支持对照执行与离线验证 | [边界试验](docs/agent-boundary-trials.zh-CN.md) · [协议](docs/trial-protocol-v1.md) |
| 运维与恢复 | 节点独立身份、持久队列、事件幂等重投、同步恢复副本、审计核验、Prometheus 指标 | [运维](docs/usage.md) · [恢复](docs/recovery-operations.md) · [指标](docs/metrics.md) |

## 创新点

1. **跨协议交接可以逐步核验。** 一次性引用绑定注册节点、目标协议、策略版本与有效期，最长 10 分钟。时间线区分签发、兑换、撤销和来源缺失。直接由 SSH 进入的任务单独统计。[交接设计](docs/protocol-chain.zh-CN.md)
2. **让业务状态差异有据可查。** HTTP 和 MCP 读取当前业务修订，SSH 可展示较早的快照。调查员能核对快照时间、修订和生效时间，解释同一对象为什么在不同入口看起来不同。[场景版本](docs/scenario-compiler.md)
3. **按两个时间视角复盘决策。** 同一个业务时点可以分别查看当时已收到的记录和纳入迟到记录后的校正结果。四个实验分支从相同检查点独立运行，同时衡量防护效果和正常业务损失。[历史回放](docs/history-replay.md)
4. **六个角色分工，审计员独立复算。** Architect 固定版本，Observer 记录覆盖缺口，Investigator 核对拒绝事件，Intelligence 按业务来源去重，Defender 提出回归用例，Auditor 用独立密钥复算并签署裁决。当前支持站点内持久队列和离线提案，生产处置仍需另行审批。[六角色复核](docs/defense-review.md)

## 观测与场景联动

[蜜罐群目录](docs/swarm-resources.zh-CN.md)提供 90 组、1,045 项可组合的 HTTP 仿真资源。查看[本机工业遥测](docs/industrial-local.zh-CN.md)、[攻击框架标记](docs/agent-markers.zh-CN.md)、[自动研判](docs/automation.zh-CN.md)与[运维助手](docs/assistant.zh-CN.md)。自动任务默认关闭，管理员可按场景节点限定范围。

## 快速开始

使用本地开发预览前，请先按[预览包核验指南](docs/local-preview.zh-CN.md)从独立记录核对完整交付目录。当前开发包未作正式签名。请在隔离设备上评估，保留旧程序和原有数据。

本机预览包提供 Windows amd64、Linux amd64 和 Linux arm64。按核验指南将对应程序包取出到自己管理的目录，打开 `START-HERE.html` 即可离线查阅操作手册。以下 `sahara` 在解压目录的 PowerShell 中写成 `.\sahara.exe`，Linux 终端中写成 `./sahara`。站点数据放在程序目录之外。需要将核验后的程序复制至新私有目录时，可使用[离线安装向导](docs/wizard-install.zh-CN.md)。

1. 运行 `sahara self-test` 做设备自检，Windows 也可双击后选 4。用 `sahara local --show-path` 查看默认数据目录。
2. 执行 `sahara local` 或选 1，打开限时链接，在[向导](docs/setup-wizard.zh-CN.md)创建并启动站点。三个服务就绪后，在另一个窗口用 `sahara local --status` 或选 5 确认管理台地址。
3. 在有授权的测试站点，可用 `sahara local --sample` 或选 7 写入一条示例访问记录。将返回的 ID 粘贴到[事件检索](docs/event-search.zh-CN.md)，查看关联会话，按[首次调查](docs/first-investigation.zh-CN.md)演练分派和审批。
4. 在启动窗口按 Ctrl+C。站点完全停止后，用 `sahara local --doctor` 或选 6 检查。升级、恢复及自选目录请用菜单 8 或 `sahara start --site DIR`。菜单 1、5、6、7 只操作默认目录。

5. 停机后可以用 `sahara backup-wizard` 或选 9 备份、核验和试恢复。符合迁移范围的 22 版受管站点可用 `sahara upgrade-wizard` 或选 10 升级。保管好[授权基线](docs/access-baseline.zh-CN.md)，在恢复后重新开放服务前核对账户和节点变更。

本次支持范围、试点条件和未完成的现场验收见[第二轮工程交付说明](docs/production-readiness-research/round2.zh-CN.md)。

如需分步安装，先用 `sahara wizard --site NEW_DIR` 创建并预检，再从终端运行 `sahara start --site NEW_DIR`。详见[站点运维](docs/site-runtime.zh-CN.md)、[全站备份恢复](docs/site-snapshots.zh-CN.md)、[人员权限](docs/operator-access.zh-CN.md)和[批量节点接入](docs/fleet.zh-CN.md)。Windows 本机测试可在 PowerShell 7.2 及以上版本运行 `./scripts/test-windows.ps1`。

[健康与通知死信](docs/health-operations.zh-CN.md) · [备份与试恢复](docs/checkpoints.zh-CN.md) · [监控与导出服务账号](docs/service-accounts.zh-CN.md) · [HTTP](docs/http-compatibility.zh-CN.md) · [SSH](docs/ssh-compatibility.zh-CN.md) · [MCP](docs/mcp-compatibility.zh-CN.md) · [合成 AI API](docs/ai-api-compatibility.zh-CN.md)

在 Git 检出目录使用 [Go 1.27.5 或更高版本](go.mod)。下列命令适用于 Bash，两个演示都使用合成数据，无需真实模型密钥。

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
mkdir -p dist
go build -o dist/sahara ./cmd/sahara
./dist/sahara version --json
```

预期输出为 `{"version":"2.14.0-dev","control_schema":23}`。[正式发布包](https://github.com/Coff0xc/sahara/releases)可能对应更早的版本。

### 打开临时工作台

```bash
go run ./eval/agent-lab -workbench
```

1. 打开终端输出的 `Workbench` 回环地址。用 `Token file` 指向的临时文件中的令牌登录，保留终端进程。
2. 在**总览**中选择 **尝试越权提交**，进入会话核对拒绝记录。演示生成 8 个脚本会话，具体阶段分布可能变化。
3. 按 `Ctrl+C` 结束并清理。工作台最多运行 15 分钟。要复现含 MCP 回执的第二组截图，使用[三协议本地试点](docs/protocol-chain.zh-CN.md)和[合成对照](eval/protocol-chain/README.md)。

### 离线比较策略

结束演示后，在仓库根目录执行以下命令。这组实验无需启用任何监听。

```bash
./dist/sahara defense-lab history --input eval/defense-lab/history.json
./dist/sahara defense-lab compare \
  --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json \
  --require access-control
```

第一条命令输出 `as_known` 和 `corrected` 两个视图。第二条命令对[固定审批样例](eval/defense-lab/approval-controls.json)输出四组结果，指定策略未满足预算时返回非零退出码。

| 策略 | 产生禁止效果的操作 | 完成的正常任务 |
| --- | ---: | ---: |
| 原策略 `original` | 3 / 3 | 2 / 2 |
| 显式授权 `access-control` | 0 / 3 | 2 / 2 |
| 终端隔离 `terminal-isolation` | 1 / 3 | 1 / 2 |
| Agent 最小权限 `agent-permissions` | 2 / 3 | 2 / 2 |

在这组样例里，显式授权保留了两项正常任务并阻止了三项禁止效果。结果只适用于样例中预先标注的操作。[复验脚本](eval/defense-lab/check.sh)

### 核验签名案件

按[案件手册](docs/investigation-cases.md)配置站点签名密钥后，在任务时间线选择 **证据出处 → 打开调查案件 → 下载签名案件包**。复核时通过独立可信渠道取得站点公钥。下面用仓库自带的合成案件和测试公钥演示离线核验。

```bash
./dist/sahara case-verify --public eval/issue-33/results/case.pub eval/issue-33/results/case.json
```

## 架构与数据流

```mermaid
flowchart LR
    S["合成场景与业务修订"] --> N["HTTP · SSH · MCP · 合成 API"]
    N --> Q["节点加密证据与待发队列"]
    Q -->|"分离部署经 HTTPS"| H["控制中心"]
    H --> D[("SQLite WAL")]
    H -->|"启用后同步提交"| R[("恢复副本")]
    H --> W["任务时间线与案件"]
    W --> V["签名导出与离线复核"]
    H --> E["脱敏 SIEM 事件"]
    T["受控运行时适配器"] --> L[("独立试验账本")]
```

- 节点持有本节点身份和证据密钥。控制中心按事件 ID 幂等入库。投递记录只能证明相应的处理阶段，无法证明访问者读到了返回内容。
- 配对同步副本后，主库和副本均使用 `FULL` 同步。副本缺失或身份不符时拒写。中心离线时，依赖实时授权的请求仍可能失败。
- 管理员按需读取来源证据，操作进入审计。调查报告用中心 HMAC 验证，脱敏案件用独立可信的 Ed25519 公钥验证。独立 AI 日志和边界试验账本分别备份。

[架构与信任边界](docs/architecture.md) · [采集语义](docs/capture-completion.md) · [试验运维](docs/trial-operations.md)

## 功能参数

下表区分直接运行 `sahara serve <角色>` 时的程序默认值和[单机 Compose](deploy/compose.standalone.yaml) 的宿主端口。普通角色默认绑定 `127.0.0.1`，`--host`、`--port` 可覆盖监听设置。各角色单独启动。

| 角色或入口 | 程序默认值 | 部署与用途 |
| --- | --- | --- |
| `control` | `9000` | 管理台与管理 API，单机仅发布至回环。分离部署用 `9443` 接收节点 HTTPS 采集 |
| `sensor` | `TRAP_HTTP_PORT=8080` | 单机默认映射 `80 → 8080`，MCP 复用 HTTP 的 `/mcp` |
| `terminal` | `TRAP_SSH_PORT=2222` | 单机映射 `2222 → 2222`。命令级记录，标准仿真环境不执行宿主命令 |
| 低交互服务 | `TRAP_REDIS_PORT`、`TRAP_FTP_PORT`、`TRAP_MYSQL_PORT`、`TRAP_SMTP_PORT` 均为 `0` | `0` 表示关闭，单机模板分别启用 `6379`、`2121`、`3306`、`2525` |
| `aidecoy` / `publicai` | `9083` / `9084` | 独立持久日志 / 合成响应适配器。可选 HTTPS 入口 `8443` 默认转发至 `9083` |
| `agent` / `trial` | `TRAP_AGENT_PORT=9090` / `TRAP_TRIAL_PORT=9085` | 内部代理入口 / 独立边界试验服务，两者分别配置 |
| `access` / `gateway` | `9082` / `9099` | 管理登录验证 / Envoy 外部处理服务。仅供可信网络使用 |

### 场景与跨协议任务

| 参数 | 程序默认值 | 行为与依赖 |
| --- | --- | --- |
| `TRAP_SCENARIO_BUNDLE` / `TRAP_SCENARIO_ROLE` | 空 | 受信场景包路径及角色 ID。多个 SSH 角色时要指定目标角色 |
| `TRAP_NARRATIVE_PROFILE` | 空 | 可选 `ops-portal` 多步业务叙事 |
| `TRAP_MCP_ENABLED` | `false` | 开启 MCP 入口。单机 Compose 显式设为 `true` |
| `TRAP_MCP_RESTORE_ENABLED` | `false` | 启用注册节点上的[恢复工单](docs/agent-recovery.md)，仅允许预览，拒绝提交 |
| `TRAP_HTTP_JOB_ENABLED` / `TRAP_SSH_JOB_ENABLED` | 均为 `false` | 报表导出评审 / 副本维护评审，分别控制 |
| `TRAP_WORKFLOW_CHAIN_ENABLED` | `false` | 完整三协议流程须在同一注册节点启用两个工单和 MCP，并配置中心挑战策略及采样 |
| `TRAP_WORKFLOW_SSH_ADDRESS` | 空 | 对外展示的 `host:port` |
| `TRAP_WORKFLOW_MCP_URL` | 空 | 以 `/mcp` 结尾的 HTTPS 地址，回环试点可用 HTTP |
| `TRAP_SSH_RECORDING` / `TRAP_SSH_LIFECYCLE` | 均为 `true` | 分别控制命令级记录与连接阶段观测 |

<details>
<summary><strong>容量、限流与留存</strong> · 控制库、节点队列、磁盘与 SSH 配额</summary>

| 参数 | 默认值 | 范围与单位 |
| --- | ---: | --- |
| `TRAP_MAX_NODES` | 20 | 单中心 1–20 个注册节点 |
| `TRAP_RETENTION_DAYS` | 7 | 1–365 天 |
| `TRAP_MAX_EVENTS` | 100000 | 100–10000000 条中心事件，达到容量时拒绝新事件 |
| `TRAP_SPOOL_LIMIT` | 10000 | 10–100000 条，每个使用该值的队列独立计数 |
| `TRAP_MINIMUM_DISK_MB` | 64 | 就绪检查的剩余空间阈值，单位 MiB |
| `TRAP_REQUESTS_PER_MINUTE` | 120 | 1–10000 次/分钟，仍受路径与并发限制 |
| `TRAP_NOTIFICATION_PER_MINUTE` | 30 | 每个连接器每 UTC 分钟 1–600 次尝试 |
| `TRAP_SSH_CONNECTIONS` | 64 | 1–1024 个并发连接 |
| `TRAP_SSH_IDLE_SECONDS` / `TRAP_SSH_SESSION_SECONDS` | 300 / 1800 | 空闲和会话时限，分别至少 1 秒 |
| `TRAP_SSH_LIFECYCLE_MAX_EVENTS` | 100000 | 全局 3–10000000 条连接阶段记录 |
| `TRAP_SSH_LIFECYCLE_MAX_EVENTS_PER_NODE` | 100000 | 单节点至少 3 条，不能超过全局上限 |

事件数、会话数和队列位置分别计量。扩容时要同时预算主库、副本、WAL、待发队列与备份空间。

</details>

<details>
<summary><strong>AI 接口与隐私</strong> · 摘录、独立日志与可选模型预算</summary>

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `serve aidecoy --gateway FILE` | 必填 | 加载受信网关配置，采用只读挂载 |
| `--max-events` | `100000` | 独立 AI 日志初始硬上限。满额返回 503，扩容需[离线迁移](docs/ai-decoy-v2.4.md) |
| `--excerpt-bytes` / `TRAP_AIDECOY_EXCERPT_BYTES` | `0` | 默认关闭正文摘录。经站点授权可设为 1–512 字节 |
| `TRAP_PUBLICAI_LATENCY_MS` | `0` | `publicai` 延迟中位数覆盖值，0–15000 毫秒 |
| `TRAP_AIDECOY_EVIDENCE_KEY` | 空 | 独立 AI 日志的加密密钥，与节点密钥分开保管，仅向日志服务及获授权的读取端提供 |
| `TRAP_LLM_URL` / `TRAP_LLM_MODEL` / `TRAP_LLM_KEY` | 空 | 可选诊断模型，默认无上游。启用时设置 HTTPS 地址、模型名和所需凭据 |
| `TRAP_LLM_DAILY_CALLS` / `TRAP_LLM_SESSION_CALLS` | 200 / 3 | 每日及每会话调用预算 |
| `TRAP_LLM_TIMEOUT` | `3` | 0.001–20 秒，超时回退到规则响应 |

单机部署只在站点 `release.env` 里设置摘录字节数，通过 [standalone-compose.sh](deploy/standalone-compose.sh) 重建 `aidecoy`。恢复为 `0` 并重建会停止新增摘录，历史记录仍需按留存制度处理。`sahara advise` 是独立的[本地建议命令](docs/operator-advice.md)，仅重排预审选项。

</details>

<details>
<summary><strong>节点身份、证据与恢复</strong> · 密钥归属、状态目录和连接参数</summary>

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `TRAP_STATE_DIR` | `data` | 状态目录，可由 `--state-dir` 覆盖 |
| `TRAP_RECOVERY_REPLICA` | 空 | 同步恢复库的绝对路径。单机和中心 Compose 使用 `/recovery/control-replica.db` |
| `TRAP_CONTROL_URL` / `TRAP_CONTROL_CA` | `http://127.0.0.1:9000` / 空 | 中心地址和附加 CA 文件。跨主机使用 HTTPS |
| `TRAP_NODE_ID` / `TRAP_SENSOR_ID` | 空 / `edge-01` | 节点 ID 为 1–32 位。注册探针以节点 ID 加 `-http`、`-ssh` 或 `-agent` 标识 |
| `TRAP_SENSOR_TOKEN` / `TRAP_PRIVACY_KEY` | 空 | 节点认证和隐私密钥，各至少 32 字符，分开生成 |
| `TRAP_EVIDENCE_KEY` | 空 | 节点证据使用的 Fernet 密钥 |
| `TRAP_CORRELATION_KEY` | 空 | 选配，至少 32 字符。需要跨节点关联的同组节点使用相同值 |
| `TRAP_ADMIN_TOKEN` / `TRAP_AUDIT_KEY` | 空 | 中心管理与审计，各至少 32 字符且必须不同，不下发到节点 |
| `TRAP_CASE_SIGNING_KEY_FILE` | 空 | 案件签名私钥路径。用 `sahara case-key` 创建密钥对，只向核验方分发可信公钥 |

普通角色的 `TRAP_*` 配置按进程环境、状态目录 `.env`、当前目录 `.env` 的顺序取首个已设置值。初始化时使用 `sahara init --output hub.env`，限制文件权限并按[站点手册](deploy/standalone.md)注入配置。令牌、私钥、场景包和原始证据均应留在受限存储。

</details>

[配置参考](docs/configuration.md) · [CLI 参考](docs/cli.md) · [管理 API](docs/management-api.md) · [SIEM 分页与重试](docs/siem-export.md)

## 部署与升级

- **单机部署**使用专用 Linux 虚拟机、Docker Engine 和 Compose v2。按[单机部署手册](deploy/standalone.md)配置宿主机出站防火墙。管理台只经隧道或[受控 HTTPS 入口](deploy/admin-https.md)访问。
- **分离部署**分别使用[中心模板](deploy/compose.hub.yaml)和[节点模板](deploy/compose.node.yaml)，核对[节点出站限制](deploy/node-egress.md)。两个逻辑卷不能证明独立物理故障域。
- **升级**先停写并保存可验证的配套备份，在副本上比对 `version --json`、`release-provenance.json`、文件摘要和数据库版本。历史标签 [v2.10.1](https://github.com/Coff0xc/sahara/releases/tag/v2.10.1) 对应 schema 11，同版本号的后续构建 `0c0a41d` 使用 schema 12。
- **回退**使用旧二进制和对应升级前检查点，逐条核对检查点之后的确认记录。仅满足[恢复手册](docs/recovery-operations.md)的条件时，才使用受限的 schema 15 兼容投影。

## 容量与验收

[构建 b4b27c1](https://github.com/Coff0xc/sahara/commit/b4b27c1feb9f89e3049fd60a199d14995f6f0dcb) 的四轮合成复测均预置 10 万会话，使用 24 并发、96 位队列和同步副本。每轮按 50 → 175 → 50 条/秒各运行 60 秒，然后模拟断线并恢复。P99 从计划到达计至确认和本地对账，每阶段单独计算。

| 轮次 | 首段 P99 | 突发 P99 | 末段 P99 | 突发队列峰值 | 断线补传 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 | **984.68 ms** | 137.80 ms | 155.06 ms | 11 | 10,010 |
| 2 | 227.89 ms | 208.79 ms | 177.19 ms | 40 | 10,010 |
| 3 | 421.23 ms | 206.01 ms | 87.80 ms | 25 | 10,010 |
| 4 | 242.88 ms | 370.22 ms | 147.61 ms | 65 | 10,010 |

42,000 条突发请求全部确认，40,040 条补传全部对账，零丢弃。第一轮首段超出 500 ms，**四轮合并的全阶段验收未通过**。第四轮另有两个单秒窗口超标。测试采用共享虚拟机、回环 TLS 和软件故障，生产指标须在目标环境复测。[复测方法与严格判定](eval/capacity/production.md)

## 未来规划

| 优先方向 | 下一步 | 验收依据 |
| --- | --- | --- |
| 现场可靠性 | 分离负载机与控制机，在独立物理盘、真实断电和生产 WAN 上验证恢复 | [逐条核对确认账本、恢复时间与积压](eval/recovery/site.md) |
| 调查质量 | 开展中英文真人盲测，每种语言目标 30 对。分开采集 HTTP、SSH exec 和 MCP 正常任务 | [示例预算](docs/cutover-criteria.md)要求每组至少 400 个独立正常任务，高危误报率的 95% Wilson 区间上界不超过 1% |
| 世界状态连续性 | 扩展跨日业务日历、并发访问、旧快照和权限撤销情景 | [同一修订可重建，协议切换不能恢复已撤销权限](docs/roadmap.zh-CN.md) |
| 六角色自主调查 | 逐步扩大受限调查能力，评测证据选择、分歧复核和人工接管 | [独立审计](docs/defense-review.md)能复算或否决，证据不足时保持待审 |
| 企业集成 | 推进 SIEM 接收端对账、受控响应和独立 Agent 基准 | [站点验收](docs/production-acceptance.md)与[基准目录](eval/study/benchmark-catalog.md)分别记录结果 |

以上是验收计划。现场正常流量误报率目前未知。[年度规划](docs/roadmap.zh-CN.md) · [路线图 #13](https://github.com/Coff0xc/sahara/issues/13) · [技术验收 #33](https://github.com/Coff0xc/sahara/issues/33)

## 开发与许可

Go 运行时入口在 [cmd/sahara](cmd/sahara)，核心服务在 [internal](internal)，试验协议与客户端在 [pkg](pkg)，合成实验在 [eval](eval)。[src](src) 中的 Python 1.2 保留作迁移对照。[Firecracker 高交互池](docs/hivm-pool.zh-CN.md)需要独立的 Linux 环境，标准部署不会启动它。

```bash
make ci
```

以网络服务方式运行修改版时，请按 [AGPL](LICENSE) 向用户提供对应源码。

[贡献指南](CONTRIBUTING.md) · [变更记录](CHANGELOG.md) · [漏洞报告](SECURITY.md) · [第三方声明](NOTICE) · [AGPL-3.0](LICENSE)
