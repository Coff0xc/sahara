<p align="center">
  <img src="internal/control/web/mark.svg" width="68" alt="Sahara">
</p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>跨协议蜜罐平台 · 从一次告警还原整条任务链</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Coff0xc/sahara?color=087768" alt="Go (go.mod)"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-223448" alt="AGPL-3.0"></a>
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong> &nbsp; | &nbsp;
  <a href="#poc">试点演练</a> ·
  <a href="#features">产品功能</a> ·
  <a href="#design">产品架构</a> ·
  <a href="#deploy">部署</a> ·
  <a href="#产品数据表">产品数据表</a> ·
  <a href="CHANGELOG.md">更新日志</a>
</p>

<details>
<summary>Contents / 目录</summary>

- [撒哈拉是什么？](#撒哈拉是什么)
- [操作实录](#操作实录)
- [环境要求](#环境要求)
- [推荐 PoC](#poc)
- [产品功能与截图](#features)
- [解决方案](#解决方案)
- [同类产品怎么选](#同类产品怎么选)
- [产品架构](#design)
- [运行时状态图](#运行时状态图)
- [产品数据表](#产品数据表)
- [部署方案](#deploy)
- [从旧版迁移](#upgrade)
- [常见问题与排障](#常见问题与排障)
- [许可证](#许可证)
- [参与贡献](#参与贡献)

</details>

## 撒哈拉是什么？

**撒哈拉是一个可以自行安装、管理和使用的开源蜜罐平台，适合安全调查、软件测试和教学。** 蜜罐是一套专门用于观察访问行为的模拟服务。它可以表现为网站、服务器终端或企业内部应用，其中使用的是虚构业务数据，可以在自己的计算机或隔离实验网络中运行。

普通的访问日志告诉我们哪个请求在什么时候到达。撒哈拉进一步帮助我们了解一次任务经历了哪些步骤、不同服务上的记录是否属于同一项任务，以及哪些操作被允许或拒绝。管理员可以在浏览器里查看记录、还原经过、整理案件并交给同事复核。重复操作可作为自动化活动的线索，仍需结合原始证据判断。单凭行为标记无法确认访问者是 AI 智能体。

例如，两个会话先后尝试提交只读计划。它们执行的是同一张工单吗？哪一步被拒绝了？值班员当时掌握的证据，够不够支持今天的结论？

## 操作实录

<a href="docs/showcase/replay-zh.png"><img src="docs/showcase/investigation-zh.gif" width="900" alt="操作实录。在任务时间线筛选高权限风险，打开 SSH 任务并回放证据"></a>

*18 秒操作实录 · 本机合成数据 · 总览 → 任务时间线 → 权限风险「高」 → 调查时光机*　[操作实录（GIF）](docs/showcase/investigation-zh.gif) · [静态截图](docs/showcase/replay-zh.png) · [蜜罐群演示视频（中英双语）](docs/showcase/sahara-tour.mp4)

**Sahara 3.1.0 · schema 23**　[下载与发布说明](https://github.com/Coff0xc/sahara/releases/tag/v3.1.0) · [中文文档](docs/README.zh-CN.md) · [从旧版迁移](#upgrade)

## 环境要求

| 项目 | 本机演练要求 |
| --- | --- |
| Go | 从源码运行需要 [Go 1.27.5](go.mod) |
| 系统与架构 | 原生发行包面向 Windows、Linux 和 macOS，均提供 amd64、arm64 两种架构 |
| Docker | 本机演练无需 Docker。单机 Compose 方案使用 Linux、Docker Engine 和 Compose v2 |
| 本机环境 | 可写的私有临时目录、可用的回环端口和启用 JavaScript 的浏览器。仅克隆仓库时需要 Git |
| 网络 | 提前取得源码和本地缺少的 Go 模块。演练使用本机回环端口，无需公网入口或模型密钥 |

<a id="poc"></a>
## 推荐 PoC

> **仅在自有或已获书面授权的隔离环境中使用。** 公开 Issue 仅使用合成数据，切勿附上令牌、真实流量或案件导出文件。

先在开发机上完成一次调查。使用工作台期间请保持终端运行。

```bash
git clone --branch v3.1.0 --depth 1 https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

也可解压发行附件 `sahara-source.tar.gz`，在源码根目录运行最后一条命令。依赖首次下载需要可用的 Go 模块源。

| 步骤 | 操作 | 验收标准 |
| --- | --- | --- |
| 1 · 进入临时站点 | 打开终端中 `Workbench` 后的网址，从 `Token file` 指向的临时文件读取令牌登录 | 总览能看到 8 个合成会话。此次实录保留 49 条事件 |
| 2 · 定位拒绝 | 在「任务时间线」把「权限风险」设为「高」 | 找到 HTTP 和 SSH 各一项。打开 SSH 任务，指认「权限拒绝」和告警 |
| 3 · 复核判断 | 打开「调查时光机」，比较第一步和最后一步，再退回上一步 | 能解释哪些证据改变了风险判断。两次拒绝本身无法证明两个会话属于同一任务 |
| 4 · 结束试点 | 记录结论和证据缺口，按 `Ctrl+C` | 临时工作台停止并尝试清理状态。打印地址后最多运行 15 分钟 |

第二轮可按[三协议试点](docs/protocol-chain.zh-CN.md)验证已确认交接，再请另一位分析员[离线核验签名案件](docs/operations-reference.zh-CN.md#核验签名案件)。验收记录应列出已验证交接、只有同源线索的会话和缺失回执，方便交班时逐项核对。

<a id="features"></a>
## 产品功能与截图

| 功能 | 可完成的工作 |
| --- | --- |
| [蜜罐群编排](docs/swarm-console.zh-CN.md) | 按区域编排资源，预览容量，单节点试用，核对应用版本并回退。受管模型生成的合成场景可经预览、激活后随心跳分发 |
| [模拟网络服务](docs/protocol-catalog.zh-CN.md) | 核对网页、虚拟终端和其他服务的支持范围，在[行业演练](docs/bizsim.zh-CN.md)中跟踪一批合成产品从生产到质检的过程 |
| [事件检索](docs/event-search.zh-CN.md) | 按时间、事件和会话寻找记录，打开具体的访问过程 |
| [跨协议场景](docs/protocol-chain.zh-CN.md) | 让 HTTP、虚拟 SSH 和 MCP 共享只读任务对象，沿单次交接检查工单、修订和回执 |
| [行为研判](docs/agent-markers.zh-CN.md) | 查看框架标记的来源和规则版本，查找跨会话重复序列，定时复核或选用本地模型 |
| [调查与案件](docs/case-queue.zh-CN.md) | 分派负责人，保护留存，回放迟到证据，临时排除事件，比较并导出签名版本 |

<details>
<summary>更多运营与复核功能</summary>

| 功能 | 可完成的工作 |
| --- | --- |
| [运营与权限](docs/operator-access.zh-CN.md) | 区分人员账号、审批与服务账号，核对证据访问、证书、容量和积压 |
| [下游交付](docs/siem-export.md) | 按游标拉取脱敏 ECS 事件，识别留存缺口，核对通知、死信和下游回执 |
| [防御验证](docs/defense-lab.md) | 用同一批合成观测对照多套策略，核查正常任务是否仍能完成 |
| [智能体边界试验](docs/agent-boundary-trials.zh-CN.md) | 分开保留对照组与试验组的授权、回执和结果，支持封存和离线复核 |
| [运维助手](docs/assistant.zh-CN.md) | 用自然语言查询事件、节点状态和整理调查计划 |
| 离线布局 | 从源码构建 [sahara-component](cmd/sahara-component/README.zh-CN.md) 和 [sahara-layout](cmd/sahara-layout/README.zh-CN.md)，将获授权且已去标识的静态 HTML 映射到内置区块，在本机校对并导出 |
| [健康、备份与恢复](docs/recovery-operations.md) | 检查服务健康、备份是否完整，并核对测试站点恢复结果 |

</details>

| 值班总览 | 调查回放 |
| --- | --- |
| <a href="docs/showcase/overview-zh.png"><img src="docs/showcase/overview-zh.png" width="440" alt="总览显示 49 条留存事件、8 个会话与 2 条待调查告警"></a> | <a href="docs/showcase/replay-zh.png"><img src="docs/showcase/replay-zh.png" width="440" alt="回放面板并排展示选定时点与最新留存证据"></a> |
| 从待调查告警进入会话，核对风险来自哪一步。 | 比较选定时点和最新留存记录，确认哪些事件迟到。 |

### 蜜罐编排操作演示

<a href="docs/showcase/sahara-tour.mp4"><img src="docs/showcase/swarm-zh.png" width="900" alt="蜜罐群离线画布在办公中心、云平台与算力集群分配了 11 个服务。点击观看双语录像"></a>

点击上图观看 27 秒双语演示，了解工作台总览和蜜罐群配置。[完整录像（MP4）](docs/showcase/sahara-tour.mp4) · [动图（GIF）](docs/showcase/sahara-tour.gif) · [画布原图](docs/showcase/swarm-zh.png)

*编排示例使用离线模拟节点和回执。实际发布需要已登记的 HTTP 节点。节点自检通过后，还要从获准的测试网络验证可达性。*

### 案件调查与证据回执

| 案件调查 | 证据回执 |
| --- | --- |
| <a href="docs/screenshots/case-zh.png"><img src="docs/screenshots/case-zh.png" width="440" alt="案件调查控制台"></a> | <a href="docs/screenshots/receipt-zh.png"><img src="docs/screenshots/receipt-zh.png" width="440" alt="控制台中的证据回执"></a> |
| 集中整理相关记录，便于团队交接。 | 核对具体操作对应的证据和回执。 |

## 解决方案

| 场景 | 推荐做法 | 交付结果 |
| --- | --- | --- |
| SOC 值班与交班 | 从告警回到时间线，逐条核对证据出处，留存需要复核的事件 | 含责任人、证据缺口和版本差异的[案件](docs/case-comparison.zh-CN.md) |
| 分支机构诱饵覆盖 | 中心维护模板，先在一个站点试用，再按区域核对心跳、路由和队列 | [节点清单](docs/fleet.zh-CN.md)、应用版本及回退记录 |
| AI 应用上线前评估 | 给同一合成业务任务设置两套权限，分别检查正常任务与被拒绝操作 | 可重复的[策略对照](docs/operations-reference.zh-CN.md#离线比较策略)与限制说明 |
| 断网恢复演练 | 保留发送队列，在隔离副本上恢复，按事件标识对账 | 恢复耗时、重复数、缺失量与[回退依据](docs/recovery-operations.md) |
| 软件开发与测试 | 查看样例任务时间线，核对正常操作和拒绝操作的记录 | 可重复验证的权限测试结果 |
| 高校教学与实验 | 在本机完成一次合成事件调查，讨论每个结论所依据的记录 | 同学或老师能够独立复核的调查练习 |

## 同类产品怎么选

如果只需回放 SSH 或 Telnet 终端会话，可优先评估 Cowrie。需要核对任务在多个服务之间的交接和证据时，再考虑撒哈拉。

| 项目与核验版本 | 主要协议示例 | 适合的调查 | 从哪里查起 | 主项目许可[^versions] |
| --- | --- | --- | --- | --- |
| [Cowrie](https://github.com/cowrie/cowrie/blob/v3.1.14/README.rst) [v3.1.14](https://github.com/cowrie/cowrie/releases/tag/v3.1.14) | SSH、Telnet | 回看模拟 Shell 或代理会话中的终端操作 | 会话回放、JSON 日志 | [BSD-3-Clause](https://github.com/cowrie/cowrie/blob/v3.1.14/LICENSE.rst) |
| [OpenCanary](https://github.com/thinkst/opencanary) [v0.9.10](https://github.com/thinkst/opencanary/releases/tag/v0.9.10) | FTP、HTTP(S)、SSH、RDP、Redis | 发现内网诱饵服务收到的意外访问 | [Syslog 或 Webhook 通知](https://github.com/thinkst/opencanary/blob/v0.9.10/docs/starting/configuration.rst) | [BSD-3-Clause](https://github.com/thinkst/opencanary/blob/v0.9.10/LICENSE) |
| [T-Pot](https://github.com/telekom-security/tpotce) [24.04.1](https://github.com/telekom-security/tpotce/releases/tag/24.04.1) | SSH、Telnet、SMB 等，取决于组件 | 集中查看 Cowrie、Dionaea 等多个蜜罐的事件 | Kibana 仪表盘、实时地图 | [GPL-3.0-only](https://github.com/telekom-security/tpotce/blob/24.04.1/CITATION.cff) |
| [Dionaea](https://github.com/DinoTools/dionaea) [0.11.0](https://github.com/DinoTools/dionaea/commit/fc5d86b7c7456281ec7c0877d3cb80fa58a09283) | SMB、FTP、HTTP、MQTT、SIP | 研究模拟网络服务捕获的恶意样本 | 连接事件、样本记录 | [GPL-2.0-or-later](https://github.com/DinoTools/dionaea/blob/0.11.0/doc/source/licensing.rst) |
| **Sahara** [v3.1.0](https://github.com/Coff0xc/sahara/releases/tag/v3.1.0) | HTTP、虚拟 SSH、可选 MCP | 追踪同一业务任务在网页、虚拟终端和工具间的交接 | 任务时间线、交接回执、证据回放、签名案件 | [AGPL-3.0](LICENSE) |

[^versions]: 2026-12-30（UTC）核对的版本为 Cowrie v3.1.14、OpenCanary v0.9.10、T-Pot 24.04.1、Dionaea 0.11.0 和 Sahara v3.1.0。上游项目资料及许可链接为英文。协议仅列示例，实际可用范围取决于配置。[T-Pot 组件](https://github.com/telekom-security/tpotce/blob/24.04.1/README.md#licenses)和 [Dionaea 的部分文件](https://github.com/DinoTools/dionaea/blob/0.11.0/README.md#licenses)另有许可。协议覆盖、识别率和吞吐量需在相同环境、相同负载下另行测试。

<a id="design"></a>
## 产品架构

<a href="docs/showcase/architecture-zh.svg"><img src="docs/showcase/architecture-zh.svg" width="900" alt="私有管理入口、访客服务、登记节点、控制中心、独立账本、恢复及导出路径"></a>

管理端审核版本，节点在心跳时拉取计划并回报应用结果。采集端先在本地排队，中心确认后才能移除对应待发记录。一个控制库定义一个站点边界。需要独立授权或留存策略的组织，应分别部署控制中心和数据库。[信任边界与数据流](docs/architecture.md)

## 运行时状态图

<a href="docs/showcase/runtime-zh.svg"><img src="docs/showcase/runtime-zh.svg" width="900" alt="节点策略的三种状态（实时、缓存、暂停），以及事件排队、中心确认、重试和副本恢复流程"></a>

**沿箭头方向阅读。** 青绿色实线表示投递和确认，金色实线表示异常分支，青绿色虚线表示保留的事件返回队列重试，灰色实线表示恢复操作的先后顺序。上方青绿色、金色和灰色圆点分别表示中心策略、缓存降级和等待同步。三种状态并列展示，节点重启时也可直接进入缓存状态。

| 状态 | 含义 | 进入条件 | 离开条件或后续处理 |
| --- | --- | --- | --- |
| `live` | 节点持有近期的中心策略 | 最近 30 秒内收到有效且未过期的中心策略 | 刷新成功则继续使用，否则检查缓存。即便策略是最新的，中心也可以明确要求暂停 |
| `cached` | 使用保守策略，健康状态降级 | 没有近期有效的中心策略，但本地副本校验通过、未过期，且距原始保存时间不超过 5 分钟 | 收到最新策略后回到 `live`，副本过期或失效后转入 `paused`。要求中心实时确认的操作仍暂停 |
| `paused` | 等待可用策略 | 没有近期有效的中心策略，也没有可用缓存。即使策略尚未过期，超过 30 秒未刷新也可能暂停 | 成功取得有效中心策略后回到 `live` |
| 未记录 | 本地没有持久化副本 | 队列已满或存储故障等原因导致写入失败 | 检查存储和容量。未写入的事件无法由队列自动重发 |
| 本地已记录 | 事件保存在 SQLite 待发队列中 | 本地写入成功 | 节点发送事件，中心核验证据并按事件 ID 去重 |
| 中心已提交 | 事件已写入中心 | 中心核验节点和证据后提交成功 | 节点收到有效回复后可以出队，回复丢失时仍会重试 |
| 保留待重试 | 节点尚未确认交付 | 没有收到有效回复，包括中心提交后回复丢失 | 沿用原事件 ID 重试。HTTP 429/503 触发退避，400/409/422 将该条记录延后 60 秒，其他符合条件的记录可继续投递 |
| 交付已确认 | 节点已核验中心回复 | 中心接收事件，节点收到有效回复 | 移除本地待发副本，中心记录仍受留存策略约束 |
| 恢复中 | 暂停写入 | 主库存储卷丢失，或必要的配对副本不可用（写入返回 HTTP 503） | 保留节点队列。若主库卷丢失，使用匹配的审计密钥在新目录恢复，核对记录、重新配对副本并确认中心就绪后再接入 |

心跳正常不能证明事件已签收。从检查点恢复后，请将检查点之后的每条回执与恢复记录逐一核对。详见[节点运行逻辑](internal/sensor/runtime.go)、[策略缓存](internal/sensor/policy_cache.go)和[恢复手册](docs/recovery-operations.md)。

## 产品数据表

| 项目 | 3.1.0 规格 |
| --- | --- |
| 交付 | Windows、Linux、macOS 的 amd64 与 arm64 原生程序，Linux amd64 容器镜像，源码、SBOM、来源记录和 SHA-256 清单 |
| 目录与编排 | 91 组、1,057 个 HTTP 资源。按节点最新申报容量分配，每节点最多 64 个，无有效申报时最多 24 个。每中心默认允许登记 20 个节点，上限可配置到 64 个 |
| 业务演练 | 533 个行业入口支持办理合成业务，同类流程可共用规则。只有同一工作区内已授权、已发布的直接上下游服务才能互查进度 |
| 存储与留存 | 控制库使用 SQLite。中心默认留存 7 天，最多保留 100,000 条事件。采用 `TRAP_SPOOL_LIMIT` 的队列默认各容纳 10,000 条记录 |
| 业务账本 | 默认使用会话内存。单机多进程可另用 SQLite 账本，跨主机可选用专用 [PostgreSQL 账本](docs/simflow-postgres.zh-CN.md)续办同一工作区中的合成业务 |
| 分析与集成 | 中英文控制台、管理 API、脱敏 ECS 8.17 事件流、签名案件、独立试验账本 |
| 主要协议 | HTTP、虚拟 SSH、可选 MCP，以及其他有限模拟服务和合成 AI API 接口 |
| 开发语言与许可证 | Go 1.27.5、AGPL-3.0 |

[上版数据表（3.0.1，仅供参考）](docs/datasheet.zh-CN.md) · [协议清单](docs/protocol-catalog.zh-CN.md) · [容量与验收（3.0.1 参考）](docs/operations-reference.zh-CN.md#容量与验收)

<a id="deploy"></a>
## 部署方案

| 方案 | 建议环境 | 首次检查 |
| --- | --- | --- |
| [个人工作台](docs/setup-wizard.zh-CN.md) | 本机独立目录，单人持续调查 | 核对下载来源和摘要，执行 `self-test`，再用 `local` 建站 |
| [单机 Compose](deploy/standalone.md) | 专用 Linux 虚拟机，Docker Engine 和 Compose v2 | 配置主机出站规则，验证备份与私有管理入口 |
| [中心](deploy/compose.hub.yaml) + [节点](deploy/compose.node.yaml) | 隔离网段或多个站点 | 独立节点凭据、受信 TLS、[出站控制（英文）](deploy/node-egress.md)，先验证一个节点的投递和恢复 |

Linux 或 macOS 用户可从源码运行以下命令新建本机站点。Windows 用户请看 [PowerShell 用法](#常见问题与排障)。生产环境应先完成[站点验收](docs/production-acceptance.md)，记录容量、误报、值班交接与恢复目标。

```bash
go build -o sahara ./cmd/sahara
./sahara version --json
./sahara self-test
./sahara local
```

<a id="upgrade"></a>
## 从旧版迁移

**先停写并保留旧程序、密钥和一致备份。** 从 3.0.1 升到 3.1.0 时，控制库仍为 23 版。请验证恢复流程，核对共享账本配置和节点版本。**若需降级，先用 3.1.0 完成一次普通发布。** 旧版无法读取新版的自动发布回执。

v2.10.1 标签使用库版本 11，部分后续同名构建使用 12。较早的独立库和已配对主库按[恢复流程](docs/recovery-operations.md)迁入空目录。符合条件的 22 版库按[受管整站](docs/site-upgrade.zh-CN.md)或[未配对独立中心](docs/control-upgrade.zh-CN.md)选择迁移命令。外部观测台账在首次成功补传后升级到 v3，回退要用旧台账副本。

## 常见问题与排障

| 问题 | 排查方法 |
| --- | --- |
| Go 模块下载失败怎么办？ | 运行 `go version` 并对照 [go.mod](go.mod)。在仓库根目录通过获准的模块源执行 `go mod download`。离线演练请在断网前备好缓存 |
| 为什么浏览器打开的是业务页面？ | 请打开本次终端输出中 `Workbench` 后的网址。`HTTP` 和 `SSH` 分别指向模拟服务 |
| 提示端口被占用怎么办？ | 临时演练自动选择回环端口。持久站点可先用 `./sahara local --status` 查看是否已在运行。确认站点已停止后，再用 `./sahara local --doctor` 检查端口 |
| 登录令牌在哪里？ | 打开 `Token file` 后路径指向的临时文件 `admin.token`，用文件内容登录。若路径已过期或找不到文件，重新启动临时工作台，使用新路径和新令牌。请勿把令牌粘贴到 Issue |
| 为什么工作台运行 15 分钟后打不开了？ | 从终端打印 `Workbench` 地址起计时，操作不会延长这 15 分钟。重新运行可开始新演练。要留存记录，请用[持久站点](#deploy)，它不受此时限约束 |
| 启动时为什么提示 `TRAP_AIDECOY_GATEWAY`？ | 该变量有值时演练程序会退出。请在未加载部署配置的新终端里启动 |
| Windows PowerShell 如何运行？ | 在源码根目录执行 `go build -o sahara.exe ./cmd/sahara`，再依次执行 `.\sahara.exe version --json`、`.\sahara.exe self-test` 和 `.\sahara.exe local` |
| Compose 提示没有权限访问 Docker 套接字怎么办？ | 确认目标 Docker Engine 已启动，当前账号已获访问授权。权限问题请由主机管理员处理。临时工作台无需 Docker |

## 许可证

撒哈拉采用 [AGPL-3.0（英文）](LICENSE)。根据[第 13 条（英文）](LICENSE#L540-L551)，如果你修改了撒哈拉，并允许用户通过网络与修改版交互，就必须在显著位置向所有这类用户提供通过常规方式从网络服务器免费下载该版本对应源代码的途径。另见[使用边界（英文）](LEGAL.md)和[第三方声明（英文）](NOTICE)。

## 参与贡献

- 提交拉取请求前请阅读[贡献指南（英文）](CONTRIBUTING.md)。
- 每次改动尽量聚焦一个问题，附上可用合成数据复现的验证步骤。
- 安全问题请按照[安全策略（英文）](SECURITY.md)私下报告。
