<p align="center">
  <img src="internal/control/web/mark.svg" width="68" alt="">
</p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>跨协议蜜罐平台 · 从一次告警还原整条任务链</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/releases/tag/v3.0.1"><img src="https://img.shields.io/badge/Sahara-v3.0.1-F34D18" alt="Sahara v3.0.1"></a>
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.5-087768" alt="Go 1.27.5"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-223448" alt="AGPL-3.0"></a>
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong> &nbsp; | &nbsp;
  <a href="#poc">试点演练</a> ·
  <a href="#features">产品功能</a> ·
  <a href="#design">产品架构</a> ·
  <a href="#deploy">部署</a> ·
  <a href="docs/datasheet.zh-CN.md">产品数据表</a> ·
  <a href="CHANGELOG.md">更新日志</a>
</p>

## 撒哈拉是什么？

**撒哈拉是一个可以自行安装、管理和使用的开源蜜罐平台，适合安全调查、软件测试和教学。** 蜜罐是一套专门用于观察访问行为的模拟服务。它可以表现为网站、服务器终端或企业内部应用，其中使用的是虚构业务数据，可以在自己的计算机或隔离实验网络中运行。

普通的访问日志告诉我们哪个请求在什么时候到达。撒哈拉进一步帮助我们了解一次任务经历了哪些步骤、不同服务上的记录是否属于同一项任务，以及哪些操作被允许或拒绝。管理员可以在浏览器里查看记录、还原经过、整理案件并交给同事复核。重复操作等行为线索可以用来研究自动化脚本和 AI 工具的活动，需要结合原始证据判断。

例如，两个会话先后提交了只读计划。它们执行的是同一张工单吗？哪一步被拒绝了？值班员当时掌握的证据，够不够支持今天的结论？

## 操作实录

[![中文操作实录。从总览打开任务时间线，筛选高权限风险，查看 SSH 任务并回放证据](docs/showcase/investigation-zh.gif)](docs/showcase/investigation-zh.gif)

*18 秒操作实录 · 本机合成数据 · 总览 → 任务时间线 → 权限风险「高」 → 调查时光机*　[静态截图](docs/showcase/replay-zh.png) · [蜜罐群演示视频](docs/showcase/sahara-tour.mp4)

**Sahara 3.0.1 · schema 23**　[下载与完整变更](https://github.com/Coff0xc/sahara/releases/tag/v3.0.1) · [中文文档](docs/README.zh-CN.md) · [从旧版迁移](#upgrade)

<a id="poc"></a>
## 推荐 PoC

先用一台开发机跑完一次调查。需要 [Go 1.27.5](go.mod)，无需模型密钥、容器或公网入口。

```bash
git clone --branch v3.0.1 --depth 1 https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

也可解压发行附件 `sahara-source.tar.gz`，在源码根目录运行最后一条命令。依赖首次下载需要可用的 Go 模块源。

| 步骤 | 操作 | 验收标准 |
| --- | --- | --- |
| 1 · 进入临时站点 | 打开终端中 `Workbench` 后的网址，从 `Token file` 指向的临时文件读取令牌登录 | 总览能看到 8 个合成会话。此次实录保留 49 条事件 |
| 2 · 定位拒绝 | 在「任务时间线」把「权限风险」设为「高」 | 找到 HTTP 和 SSH 各一项。打开 SSH 任务，指认「权限拒绝」和告警 |
| 3 · 复核判断 | 打开「调查时光机」，比较第一步和最后一步，再退回上一步 | 能解释哪些证据改变了风险判断。两次拒绝本身无法证明两个会话属于同一任务 |
| 4 · 结束试点 | 记录结论和证据缺口，按 `Ctrl+C` | 临时工作台停止并清理状态，最长运行 15 分钟 |

第二轮可按[三协议试点](docs/protocol-chain.zh-CN.md)验证已确认交接，再请另一位分析员[离线核验签名案件](docs/investigation-cases.md)。验收记录应列出已验证交接、只有同源线索的会话和缺失回执，方便交班时逐项核对。

<a id="features"></a>
## 产品功能与截图

| 功能 | 可完成的工作 |
| --- | --- |
| [蜜罐群编排](docs/swarm-console.zh-CN.md) | 从目录选资源，按区域排布节点，预览变更，单节点试用，核对应用版本并回退 |
| [模拟网络服务](docs/protocol-catalog.zh-CN.md) | 查看网页、虚拟终端及其他有限模拟服务的支持范围 |
| [事件检索](docs/event-search.zh-CN.md) | 按时间、事件和会话寻找记录，打开具体的访问过程 |
| [跨协议场景](docs/workflow-workbench.md) | 让 HTTP、虚拟 SSH 和 MCP 共享只读任务对象，沿单次交接检查工单、修订和回执 |
| [行为研判](docs/agent-markers.zh-CN.md) | 查看框架标记的来源和规则版本，查找跨会话重复序列，定时复核或选用本地模型 |
| [调查与案件](docs/case-queue.zh-CN.md) | 分派负责人，保护留存，回放迟到证据，临时排除事件，比较并导出签名版本 |
| [运营与权限](docs/operator-access.zh-CN.md) | 区分人员账号、审批与服务账号，核对证据访问、证书、容量和积压 |
| [下游交付](docs/siem-export.md) | 按游标拉取脱敏 ECS 事件，识别留存缺口，核对通知、死信和下游回执 |
| [防御验证](docs/defense-lab.md) | 用同一批合成观测对照多套策略，核查正常任务是否仍能完成 |
| [智能体边界试验](docs/agent-boundary-trials.zh-CN.md) | 分开保留对照组与试验组的授权、回执和结果，支持封存和离线复核 |
| [运维助手](docs/assistant.zh-CN.md) | 用自然语言查询事件、节点状态和整理调查计划 |
| [健康、备份与恢复](docs/recovery-operations.md) | 检查服务健康、备份是否完整，并核对测试站点恢复结果 |

| 值班总览 | 调查回放 |
| --- | --- |
| [![总览显示 49 条留存事件、8 个会话与 2 条待调查告警](docs/showcase/overview-zh.png)](docs/showcase/overview-zh.png) | [![回放面板并排展示选定时点与最新留存证据](docs/showcase/replay-zh.png)](docs/showcase/replay-zh.png) |
| 从待调查告警进入会话，核对风险来自哪一步。 | 比较选定时点和最新留存记录，确认哪些事件迟到。 |

[![蜜罐群离线画布，办公中心、云平台与算力集群共分配 11 个服务](docs/showcase/swarm-zh.png)](docs/showcase/swarm-zh.png)

*编排示例使用离线模拟节点和回执。实际发布需要已登记的 HTTP 节点。节点自检通过后，还要从获准的测试网络验证可达性。*

### 蜜罐编排操作演示

[![27 秒真实工作台操作录像，展示总览和蜜罐群配置](docs/showcase/sahara-tour.gif)](docs/showcase/sahara-tour.mp4)

动图由原始双语操作录像转换。点击可观看完整 MP4。

### 案件调查与证据回执

| 案件调查 | 证据回执 |
| --- | --- |
| [![案件调查控制台](docs/screenshots/case-zh.png)](docs/screenshots/case-zh.png) | [![证据回执页面](docs/screenshots/receipt-zh.png)](docs/screenshots/receipt-zh.png) |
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

| 产品 | 优先考虑的场景 | 常用调查入口 |
| --- | --- | --- |
| [Cowrie](https://docs.cowrie.org/en/latest/README.html) | 复盘 SSH 或 Telnet 终端操作，使用模拟 Shell 或代理后端 | 终端回放、JSON 日志 |
| [OpenCanary](https://github.com/thinkst/opencanary) | 在内网布置多个诱饵服务，发现意外访问 | [Syslog 或 Webhook 通知](https://opencanary.readthedocs.io/en/latest/starting/configuration.html) |
| [T-Pot](https://github.com/telekom-security/tpotce) | 组合 Cowrie、Dionaea 等多个蜜罐，集中观察活动 | Kibana 仪表盘、实时地图 |
| [Dionaea](https://github.com/DinoTools/dionaea) | 通过网络服务仿真开展恶意样本捕获研究 | 协议日志、样本捕获记录 |
| **Sahara** | 追踪同一业务任务在网页、虚拟终端和工具之间如何流转 | 任务时间线、交接回执、证据回放、签名案件 |

比较按各项目公开的工作方式整理。协议数量、识别率和性能需要在相同环境下单独测量。

<a id="design"></a>
## 产品架构

[![从访客和私有管理入口，到采集节点、控制中心、独立账本、恢复副本及下游系统的完整架构图](docs/showcase/architecture-zh.svg)](docs/showcase/architecture-zh.svg)

管理端审核版本，节点在心跳时拉取计划并回报应用结果。采集端先在本地排队，中心确认后才能移除对应待发记录。一个控制库定义一个站点边界。需要独立授权或留存策略的组织，应分别部署控制中心和数据库。[信任边界与数据流](docs/architecture.md)

## 运行时状态图

[![节点实时、缓存、暂停状态，事件排队、提交、确认与重试，以及配对副本恢复分支](docs/showcase/runtime-zh.svg)](docs/showcase/runtime-zh.svg)

排障时先核对三个状态。**策略**决定节点能否继续服务，**回执**决定待发记录能否出队，**恢复核验**决定恢复副本能否接管。心跳正常无法代替事件签收。恢复到早期检查点后，单独核对其后已确认的记录。

## 产品数据表

| 项目 | 3.0.1 规格 |
| --- | --- |
| 交付 | Windows、Linux、macOS 的 amd64 与 arm64 原生程序，Linux amd64 容器镜像，源码、SBOM、来源记录和 SHA-256 清单 |
| 目录与编排 | 90 组、1,045 个可选只读 HTTP 资源。每节点最多 24 个，每中心最多 20 个登记节点 |
| 存储与留存 | SQLite，默认留存 7 天、最多 100,000 条中心事件。按配置限制的队列默认 10,000 条 |
| 分析与集成 | 中英文控制台、管理 API、脱敏 ECS 8.17 事件流、签名案件、独立试验账本 |
| 主要协议 | HTTP、虚拟 SSH、可选 MCP，以及其他有限模拟服务和合成 AI API 接口 |
| 开发语言与许可证 | Go 1.27.5、AGPL-3.0 |

[查看完整 Datasheet](docs/datasheet.zh-CN.md) · [协议清单](docs/protocol-catalog.zh-CN.md) · [容量与验收](docs/operations-reference.zh-CN.md#容量与验收)

<a id="deploy"></a>
## 部署方案

| 方案 | 建议环境 | 首次检查 |
| --- | --- | --- |
| [个人工作台](docs/setup-wizard.zh-CN.md) | 本机独立目录，单人持续调查 | 核对下载来源和摘要，执行 `self-test`，再用 `local` 建站 |
| [单机 Compose](deploy/standalone.md) | 专用 Linux 虚拟机，Docker Engine 和 Compose v2 | 配置主机出站规则，验证备份与私有管理入口 |
| [中心](deploy/compose.hub.yaml) + [节点](deploy/compose.node.yaml) | 隔离网段或多个站点 | 独立节点凭据、受信 TLS、[出站控制](deploy/node-egress.md)，先验证一个节点的投递和恢复 |

新建本机站点可从源码运行以下命令。Windows 使用 `sahara.exe`。生产环境应先完成[站点验收](docs/production-acceptance.md)，记录容量、误报、值班交接与恢复目标。

```bash
go build -o sahara ./cmd/sahara
./sahara version --json
./sahara self-test
./sahara local
```

<a id="upgrade"></a>
## 从旧版迁移

**先停写并保留旧程序、密钥和一致备份。** v2.10.1 标签使用库版本 11，部分后续同名构建使用 12。较早的独立库和已配对主库按[恢复流程](docs/recovery-operations.md)迁入空目录。符合条件的 22 版库按[受管整站](docs/site-upgrade.zh-CN.md)或[未配对独立中心](docs/control-upgrade.zh-CN.md)选择迁移命令。外部观测台账在首次成功补传后升级到 v3，回退要用旧台账副本。

仅在自有或获书面授权的隔离环境使用。行为标记不能证明 AI 身份。公开问题请使用合成数据。[贡献指南](CONTRIBUTING.md) · [私密报告](SECURITY.md) · [使用边界](LEGAL.md) · [AGPL-3.0](LICENSE) · [第三方声明](NOTICE)
