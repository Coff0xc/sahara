<p align="center">
  <a href=".github/assets/cover.jpg"><img src=".github/assets/cover.jpg" width="100%" alt="Sahara 封面 · 点击查看原图"></a>
</p>

# Sahara

[![CI](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg)](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml)
[![Release](https://img.shields.io/github/v/release/Coff0xc/sahara)](https://github.com/Coff0xc/sahara/releases)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-red.svg)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8.svg)](go.mod)

**English: [README.md](README.md)**

Sahara 是面向 AI Agent 安全的**开源诱捕与防御验证平台**。安全团队可以构建合成企业，追踪 HTTP、SSH、MCP 和 OpenAI 兼容接口诱饵中的活动，并离线校验调查证据。关闭诱饵监听后，也可在隔离环境里运行防御实验。

它面向授权环境中的工具调用、提示词覆盖尝试和种植凭据复用等行为，帮助安全人员保留调查线索。Sahara **不会断言访问者一定是 AI**：人和脚本也可能复现相同信号，`suspected_agent` 等标签只能作为调查线索，不能直接当作结论。

**Issue #33 集成候选版本 2.14.0-dev，尚未发布。** 打开控制库即迁移至 schema 22，关闭任务开关时也会迁移。用 `sahara version --json` 核对二进制与 `release-provenance.json`，再用隔离备份验证升级。

回退时使用旧程序与升级前的配套检查点。符合条件的 schema 15 回退也可按[恢复手册](docs/recovery-operations.md)校验后使用兼容投影。 [候选交付与验证](docs/issue-33-delivery.md) · [部署与测试](docs/protocol-chain.zh-CN.md) · [报告、截图与复验材料](docs/agent-pilot/README.md)

**本分支试点**　[HTTP 与 SSH 多阶段蜜罐实施方案](docs/agent-implementation.zh-CN.md) · [模型与普通脚本的对照实验](eval/agent-lab/README.md)。执行 `go run ./eval/agent-lab -workbench` 在回环地址查看八个脚本会话的阶段与证据。两个业务开关默认关闭。

发布标签 [v2.10.1](https://github.com/Coff0xc/sahara/releases/tag/v2.10.1) 对应 schema 11。后续主干构建 `0c0a41d` 也报告 2.10.1，使用 schema 12。升级前请同时核对构建和数据库版本。运行时使用 Go 二进制与 distroless 镜像，`src/` 里的 Python 1.2 用于迁移对照。

> 只许部署在你拥有、或已有**书面授权**的主机上。[LEGAL.md](LEGAL.md) · [SECURITY.md](SECURITY.md)

## 当前候选版本可验证的能力

- **合成企业场景。** 从固定输入与业务日历生成制品检索或数据目录。HTTP 和 MCP 读取实时业务修订，SSH 提供有界快照。调查时间线显示已留存的业务修订、生效时间和 SSH 快照时间。[场景编译与灰度部署](docs/scenario-compiler.md)
- **调查案件。** 从已留存证据在中英文工作台创建案件，记录经审核的关联及撤回，并使用受信任的公钥离线验证脱敏签名报告。[调查案件](docs/investigation-cases.md)
- **离线防御实验。** 通过 `sahara defense-lab compare` 从同一合成检查点启动四个独立策略分支，对照安全结果与正常业务影响。通过 `sahara defense-lab history` 对照历史时点当时已知的证据与基于后到记录重建的视图。[候选交付与验证](docs/issue-33-delivery.md)

v3.0–v10.0 路线图包含授权构建企业数字孪生、历史回溯与平行实验、六个防御角色协作、企业防御响应接入、独立 Agent 基准和自愿情报交换。集群每秒持久确认 10 万条事件及留存 180 天属于待验证目标。[路线图 #13](https://github.com/Coff0xc/sahara/issues/13) · [技术验收方案 #33](https://github.com/Coff0xc/sahara/issues/33)

## 你实际拿到什么

- **[MCP 恢复工单](docs/agent-recovery.md)**（本分支新增，默认关闭）。验证快照选择、回放量和只读预览后的越权提交，所有写入均拒绝。[设计评审和同类项目对照](docs/agent-honeypot-review.zh-CN.md)
- **HTTP 诱饵**：场景文件、发现链，可选 `/mcp`
- **SSH 诱饵**：`golang.org/x/crypto/ssh`、内存文件系统、种植密码、命令级回放（不是逐键 TTY 录像）
- **假 OpenAI API**：`/v1/chat/completions`，哈希凭据、预算；证据不存 prompt 正文
- **低交互端口**：Redis / FTP / MySQL / SMTP，接扫段流量
- **一个中心，最多 20 台 Linux 节点**：每节点独立令牌（中心只存摘要）、SQLite 待发队列中的敏感证据单独加密、可选集群关联键
- **工作台**：会话、来源白名单、ATT&CK 风格标签、HMAC 签名调查包（每页 200 条）
- **Agent 边界试验**：一次性适配器能力、Ed25519 事件签名、控制器回执、控制/处理双执行、产物来源链和可离线复核报告
- **部署文件**：Compose、nftables 出站、单机 provision、可选 HTTPS 管理入口

运行镜像里**没有** Python、Cowrie、Twisted、宿主 shell。

试验服务是可选的独立 HTTP 服务，使用自己的账本卷与协议；它只接收受控运行时适配器提交的观测，不负责给访问者判定 AI 身份，也不证明适配器观测完整。完整入口见[中文文档导航](docs/README.zh-CN.md)。

## 它不是什么

| 容易误会的说法 | 实际情况 |
| --- | --- |
| “这能判断是 ChatGPT / Claude / 某个人” | `suspected_agent` 只表示跟上了种植诱饵或工具形态输入。人和脚本同样能做到。 |
| “对方已经读到文件 / 看到回复” | `delivery_written` 表示诱饵生成并入队了证据，不证明客户端收到字节。 |
| “Cowrie / T-Pot / OpenCanary 换皮” | 不是同一类产品。没有 Elastic、没有社区 hpfeeds、不在宿主执行命令、没有 SFTP 下载蜜罐。 |
| “Compose 就是防火墙” | 管理口绑回环。出站必须靠**宿主 nftables**。专用虚拟机，禁止和业务共机。 |
| “完整 OpenSSH” | 协议够用来装成一台机器并记命令。认真做指纹就能看出来。 |
| “断线还能完整诱捕” | 中心挂了 HTTP 回 503；SSH 策略缓存很短，超时后停止正常命令。 |

## 给谁用

能使用专用 Linux 机器做诱捕、希望 Web / SSH / MCP / 假模型 API **共用一条调查链**的安全团队——包括“这把种植密钥后来在另一台节点上又出现了”。

要带 Elastic 的全家桶用 T-Pot。要把 SSH 代理进真实 jail 用 Cowrie proxy。Sahara 专注于有状态、面向 AI Agent 的诱饵，加密证据和小规模集群。

仓库另含[实验性 Firecracker 路径](docs/high-interaction.md)，运行真实客体系统。它是有独立前置条件和事件日志的 staging 实验，标准镜像与 Compose 不会启动它。

## 结构

```mermaid
flowchart LR
    visitor[来访] --> decoy[HTTP / SSH / AI / 其它端口]
    decoy -->|HTTPS + 节点令牌 + 密封证据| hub[中心]
    decoy --> outbox[节点 SQLite outbox]
    op[运维] -->|SSH 隧道或管理 HTTPS| ui[工作台]
    ui --> hub
    hub --> db[(SQLite WAL)]
    op[试验操作员和受控运行时] -. 可选试验流程 .-> trial[试验协议服务]
    trial --> trialdb[(独立试验账本)]
```

中心和节点不共享磁盘。节点没有管理员令牌、也没有审计密钥。采集 TLS 不开放管理 API。

可选 Agent 边界试验服务使用独立监听和账本。创建、封存及账本操作由操作员 CLI 执行；适配器只调用公开试验协议。

## 默认端口

| 绑定 | 端口 | 用途 |
| --- | --- | --- |
| 公网 | 80 | HTTP 诱饵 |
| 公网 | 2222 | SSH 诱饵（宿主管理 SSH 留在 22） |
| 公网 | 6379 / 2121 / 3306 / 2525 | Redis / FTP / MySQL / SMTP |
| 回环 | 9000 | 工作台，只走隧道 |
| 回环 | 9085 | 可选的 Agent 边界试验适配器入口 |
| 公网 TLS | 443 / 8443 | 可选管理 HTTPS / AI 入口，见 [deploy/admin-https.md](deploy/admin-https.md) |
| 节点 → 中心 | 9443 | HTTPS 采集 |

## 环境

- 专用 Linux 虚拟机（或若干台）。Docker Engine + Compose v2
- 从源码编译才需要 Go 1.27+
- TLS 和 env 在本机生成，不要进 git

## 最短路径

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go test ./...
go build -o dist/sahara ./cmd/sahara
./dist/sahara version
```

Linux / macOS / Windows 预编译包在 [Releases](https://github.com/Coff0xc/sahara/releases)。

不对外监听的合成检查：

```bash
go run ./eval/scenario-01
go run ./eval/credential-chain-demo
go run ./eval/mcp-recovery
```

镜像和密钥文件：

```bash
docker build -t sahara:2.14.0-dev .
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
  sahara:2.14.0-dev init --output hub.env
chmod 600 hub.env
```

`init` 把令牌写进 `hub.env`，**不打印**。不要提交这个文件。

**真正跑起来**：专用机器看 [deploy/standalone.md](deploy/standalone.md)。中心/节点分离用 `deploy/compose.hub.yaml` 和 `deploy/compose.node.yaml`。日常命令：[docs/usage.md](docs/usage.md)。

要跨节点串种植凭据，所有节点用同一条 `TRAP_CORRELATION_KEY`。新节点可由中心派生；旧节点手工改。[docs/upgrade-2.9.md](docs/upgrade-2.9.md)

## 命令速览

下面是常用入口速览，不是完整参数表。serve 通用角色为 control、sensor、terminal、agent、publicai、gateway 和 trial；access 与 aidecoy 使用单独的 serve 形式。sahara help 也只输出简版，且未列 publicai/gateway。完整 flags 和写入边界见[CLI 参考](docs/cli.md)。

    sahara help
    sahara init [--output FILE]
    sahara serve ROLE [--host HOST] [--port PORT] [--state-dir DIR]
    sahara serve access [--host 127.0.0.1] [--port 9082]
    sahara serve aidecoy --gateway FILE [--host HOST] [--port PORT] [--state-dir DIR]
    sahara scenario synthesize --input FILE [--revision NUMBER]
    sahara scenario generate --spec FILE --output DIR
    sahara scenario-verify --bundle FILE --gateway FILE
    sahara defense-lab compare --input FILE [--history FILE] [--require POLICY]
    sahara defense-lab history --input FILE
    sahara case-verify --public FILE CASE.json
    sahara backup [--state-dir DIR] DESTINATION
    sahara restore [--state-dir DIR] SOURCE
    sahara verify-audit [--state-dir DIR]
    sahara verify-report [--state-dir DIR] REPORT.json
    sahara ai-backup --database FILE --output FILE
    sahara ai-migrate --database FILE --output NEW_FILE --max-events N
    sahara ai-verify --database FILE
    sahara outbox-verify --database FILE [--control-database FILE]
    sahara terminal-health [--check-banner] [--host HOST] [--port PORT]
    sahara health --url URL [--timeout 3s]
    sahara trial create|adapter|status|list|seal|export|abort|backup|restore|run|verify ...
    sahara version

AI journal 满额后的离线扩容和服务切换步骤见[AI 诱饵运维说明](docs/ai-decoy-v2.4.md)。

调查包在**中心**（或已有审计密钥的机器）上校验。不要把审计密钥寄出去。

```bash
./sahara verify-report investigation.json
```

HMAC 只说明导出后没被改。不说明“这是真 AI”。

## 证据在干什么（直说）

1. 节点看到一次 HTTP 或 SSH 命令。
2. 写成 Fernet 密文。节点密钥由中心审计密钥包装。
3. 事件带 UUID，重试不会重复计数。
4. 种植凭据被再次使用时，关联键一致则 `/api/v1/events/{id}/chain` 能串起来。
5. 导出调查包：脱敏摘要、IOC **字符串**（不会真去解析 DNS）、SHA-256、HMAC。

调查包按取证材料保管，里面可能有来源 IP。

## 目录

```
cmd/sahara          中心 / 探针 / CLI
cmd/sahara-gateway  额外网关
internal/           产品代码（不是对外 Go API）
pkg/                试验协议、外部适配器客户端与离线验证器
deploy/             compose、nftables、provision
docs/               架构、协议、升级
eval/               合成场景
src/  tests/        Python 1.2 对照
third_party/        Go 依赖许可文本
```

生产证据包、运维主机文件、第三方源码镜像**不在**公开树。[docs/evidence/README.md](docs/evidence/README.md)

## 文档

| 文档 | 内容 |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | 信任边界 |
| [docs/product-capabilities.md](docs/product-capabilities.md) | 做了什么、没做什么 |
| [docs/usage.md](docs/usage.md) | 操作手册 |
| [docs/cli.md](docs/cli.md) | 完整命令参考 |
| [deploy/standalone.md](deploy/standalone.md) | 单机安装 |
| [docs/mcp.md](docs/mcp.md) | MCP 诱饵 |
| [docs/public-ai-adapter.md](docs/public-ai-adapter.md) | 假 OpenAI API |
| [docs/ai-decoy-v2.4.md](docs/ai-decoy-v2.4.md) | 独立 AI 诱饵与加密证据库 |
| [docs/narrative-chains.md](docs/narrative-chains.md) | 可选多步业务叙事 |
| [docs/high-interaction.md](docs/high-interaction.md) | 实验性 Firecracker 客体 |
| [docs/scenario-compiler.md](docs/scenario-compiler.md) | 合成企业与场景包 |
| [docs/issue-33-delivery.md](docs/issue-33-delivery.md) | 候选交付、离线对照、部署与验证缺口 |
| [docs/investigation-cases.md](docs/investigation-cases.md) | 案件复核与签名导出验证 |
| [docs/agent-boundary-trials.md](docs/agent-boundary-trials.md) | Agent 边界试验英文概述与证据边界 |
| [docs/agent-boundary-trials.zh-CN.md](docs/agent-boundary-trials.zh-CN.md) | 中文完整接入、事件顺序、排障和验收指南 |
| [docs/trial-protocol-v1.md](docs/trial-protocol-v1.md) | 试验 HTTP/JSON 协议与签名规则 |
| [docs/trial-operations.md](docs/trial-operations.md) | 试验部署、备份恢复和事故处置手册 |
| [docs/management-api.md](docs/management-api.md) | 控制端管理与节点内部 API 参考 |
| [docs/configuration.md](docs/configuration.md) | 环境变量和监听配置参考 |
| [docs/metrics.md](docs/metrics.md) | `/metrics` 与关联链 |
| [docs/backup-recovery-v2.4.md](docs/backup-recovery-v2.4.md) | 备份恢复 |
| [docs/third-party.md](docs/third-party.md) | 许可 |
| [CHANGELOG.md](CHANGELOG.md) | 版本 |
| [SECURITY.md](SECURITY.md) | 漏洞报告 |

全部现行主题与历史记录见[中文文档导航](docs/README.zh-CN.md)。

## 开发

```bash
make ci
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

Python 对照见 [CONTRIBUTING.md](CONTRIBUTING.md)。`RUN_CONTAINER_TESTS=1` 会拉起一次性中心和两个节点，日志在被 gitignore 的 `artifacts/`。

## 许可

[AGPL-3.0](LICENSE)。以网络服务方式运行修改版，必须提供完整对应源码。第三方声明：[NOTICE](NOTICE)。贡献：[CONTRIBUTING.md](CONTRIBUTING.md)。
