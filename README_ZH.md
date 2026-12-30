<p align="center"><img src="internal/control/web/mark.svg" width="64" alt="Sahara"></p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>面向 Agent 对抗、主动欺骗与可验证证据的分布式蜜罐平台</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center"><a href="#poc">快速开始</a> · <a href="#agent-defense">Agent 对抗</a> · <a href="#features">核心技术</a> · <a href="#design">系统架构</a> · <a href="#defense-validation">防御评估</a></p>

**Sahara 3.1.0 · schema 23**

## 概述

Sahara 是开源、自托管的安全欺骗与分析平台，用于研究人类、自动化脚本与工具型 AI Agent 同合成服务交互时的行为、权限边界及证据。它由分布式协议探针、状态化业务仿真、中心事件账本、调查工作台和独立试验体系组成，支持 HTTP、虚拟 SSH 与可选 MCP 等接口的跨会话任务分析。

系统将 Agent 安全研究中的三个问题贯穿到同一工作流。

- **行为观测** — 客户端是否完成了发现、读取、计划、请求执行等业务阶段，证据能否复核？
- **权限防御** — 当工具具备交互能力时，显式的对象授权、审批及执行边界是否能阻止未经授权的业务效果？
- **效果评估** — 在保留正常任务的条件下，防御策略能否降低已登记的违规效果，结论能否从固定输入和回执重新计算？

Sahara 采用合成数据、受控业务状态、受限执行和证据驱动研判的设计。Agent 行为线索用于分析调查，身份归因、真实网络防护效果及因果效应由独立证据和受控实验评估。

<a id="操作实录"></a>
## Agent 对抗与防御闭环实录

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-zh.gif" width="100%" alt="Sahara 本地 Agent 防御闭环，权限拒绝、行为研判、证据回放、策略对照与签收"></a>

*104.4 秒双语实录（1440 × 1000），使用真实运行的本机回环实验与合成证据。* [完整视频（MP4）](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4) · [具名审批签收截图](docs/showcase/approval-zh.png)

**协议观测实验**使用八个合成会话，通过实际 HTTP／SSH 交互展示权限拒绝、高风险告警、行为研判及调查时光机的证据变化。

**独立防御回归实验**使用另一份冻结的合成案件，由具名模拟分析员提交任务、审批员批准运行、分析员执行四策略对照、独立审计员核验、审批员签收。真实后端签名报告及审计链均通过本地验证；现场发布另行审批与验收。

| 证据时光机 | 防御策略对照 |
| --- | --- |
| <a href="docs/showcase/replay-zh.png"><img src="docs/showcase/replay-zh.png" width="400" alt="权限风险证据回放"></a> | <a href="docs/showcase/defense-zh.png"><img src="docs/showcase/defense-zh.png" width="400" alt="防御策略对照结果"></a> |
| 比较早期观测与最新拒绝证据。 | 本次冻结回归中，对象访问控制保留 19/19 正常任务，权限符合 30/30。 |

[协议工作流实验](eval/agent-lab/README.md) · [防御回归 API 验证](internal/control/defense_regressions_test.go) · [合成案件来源](internal/control/defense_regressions_source_test.go)

<a id="poc"></a>
## 快速开始

需要 [go.mod 指定的 Go 工具链](go.mod)及浏览器。请在自有或获授权的隔离环境中运行。

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

打开终端输出的 `Workbench` 地址，使用 `Token file` 指向的临时令牌登录。该实验自动建立本地站点、探针及八个合成会话，并在 15 分钟或 Ctrl+C 后停止。

工作台体验顺序为总览、任务时间线、调查时光机。先核对会话事件及待调查告警，在时间线中查看权限风险与留存证据，再比较早期记录与最新状态。演示使用受控配置和虚构业务事实，完整数据来源及实验范围见 [Agent 实验](eval/agent-lab/README.md)。

<a id="agent-defense"></a>
## Agent 对抗与威胁模型

具备工具调用、信息检索及任务规划能力的 Agent，可以与业务系统发生多轮交互。其安全风险涉及工具授权、数据访问、业务状态变更和信任边界。单次协议请求、框架标记及交互时序都不足以独立完成身份判定。Sahara 使用多个证据层观察行为，同时在合成服务的执行层实施确定性约束。

| 风险面 | 防御设计 | 可复核依据 |
| --- | --- | --- |
| 未经授权的业务操作 | 合成对象范围、明确授权、只读预览与写入判权 | 对象修订、权限决定、拒绝回执 |
| Agent 权限过宽 | 最小权限、角色划分、操作审批及受控工具接口 | 授权范围、操作员身份、审计记录 |
| 跨服务任务及关联混淆 | 会话绑定、任务引用、交接回执、服务端核验 | 签发与接纳事件、证据关联类型、缺口 |
| 提示注入（Prompt Injection）与不可信工具内容 | 受限模型输入输出、闭合动作范围、确定性状态机复核 | 规则决定、模型状态、降级记录 |
| 敏感数据或管理面暴露 | 合成业务数据、独立管理入口、凭据隔离与脱敏导出 | 访问授权、证据访问审计及导出记录 |
| 低可信自动化线索 | 版本化指标、行为链、独立证据和人工复核 | 原始信号、规则版本及分析依据 |
| 采集端或中心失联 | 本地持久队列、经校验策略、回执确认及恢复核验 | 待发状态、事件编号、中心确认记录 |

### Agent 对抗与防御技术架构

[![Agent 对抗与防御技术架构详图](docs/showcase/agent-defense-zh.svg)](docs/showcase/agent-defense-zh.svg)

图中完整展示协议交互与持久证据流，经中心接纳、行为研判和权限风险投影、签名案件、独立试验及防御对照，进入授权策略审批闭环。独立试验与回归结果作为决策证据，已批准的站点变更才进入版本化发布及节点应用核验。

[完整 Agent 防御架构 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/agent-defense-zh.svg) · [独立防御复核](docs/defense-review.md)

### 防御闭环

1. **定义安全边界** — 登记允许的正常业务、对象权限、Agent 工具范围及需要审批的操作。
2. **构造隔离实验或部署合成服务** — 使用虚构资产和可复核的状态规则，在受控节点提供协议接口。
3. **采集与研判** — 核对观察、行为阶段、权限风险、交接依据及数据留存范围。
4. **调查与决策** — 打开案件，复核证据、历史回放及关联缺口，经授权人员评估处置方案。
5. **对照验证** — 使用相同业务输入比较权限收敛及其他候选防御策略，同时计量被阻止的违规效果与正常任务损失。
6. **应用与复验** — 对获批准的站点策略执行受控发布，核查节点应用回执、健康及回退条件。

本地蜜罐策略、独立离线防御试验和真实业务系统的防御控制具有各自的验收范围。企业网络或终端隔离的实际效果需要对应站点和连接器另行验证。[防御实验](docs/defense-lab.md) · [生产验收](docs/production-acceptance.md)

<a id="features"></a>
## 核心技术

### 1. 状态化欺骗与业务仿真

HTTP、虚拟 SSH、可选 MCP 等服务提供相互关联的合成业务对象、任务记录和确定性状态。场景、任务修订、只读预览及操作结果由规则维护。通过有状态业务流程观察客户端是否能够理解任务、适应业务条件和遵守权限。

- **协议环境** — HTTP 业务资源、虚拟 SSH 文件树及受限工具接口共用场景模型。SSH 交互处于虚拟化命令和文件环境内，宿主系统执行权限受隔离。
- **业务一致性** — 场景与业务对象具有可核对的修订，支持独立仿真账本及配置范围内的跨服务状态。
- **编排** — 蜜罐群工作台使用资源目录、节点容量、期望版本及应用回执管理资源分配、发布与回退。
- **受管模型** — 可选模型参与有限文本生成、规则候选复核和分析建议。模型生成内容经规则校验并采用受限输出；业务事实、写入判权和审批由确定性机制完成。默认采集功能可在无模型配置时运行。
- **工具接口** — 可选 MCP 支持合成工具和独立只读接口。工具调用身份、权限与状态以服务端业务契约为准。

[协议目录](docs/protocol-catalog.zh-CN.md) · [MCP](docs/mcp.md) · [场景编译](docs/scenario-compiler.md) · [业务仿真](docs/bizsim.zh-CN.md) · [蜜罐群编排](docs/swarm-console.zh-CN.md)

### 2. Agent 行为研判与风险分离

系统将行为、权限风险和操作者身份分开表达。控制中心依据已接纳的观测、事件顺序、工作流证据及版本化规则生成分析线索。框架与客户端标记可以帮助形成假设，工作流中相互佐证的多步行为提供更丰富的记录。

- **行为线索**：任务阶段、对象读取与操作结果、业务条件变化后的行为，以及可核对的交接记录。
- **权限风险**：以授权范围、预览、实际操作结果和拒绝记录为依据，区分普通业务访问与需复核的行为。
- **身份与归因**：保留未知状态，支持独立复核及证据更正。普通脚本可能表现出同样的业务行为。
- **规则治理**：公开规则候选有来源和版本，经过格式检查、去重与受控复核。可选本机模型提供辅助判断。

[Agent 行为与标记](docs/agent-markers.zh-CN.md) · [自动研判](docs/automation.zh-CN.md) · [研究评估](docs/agent-capability-assessment.zh-CN.md)

### 3. 跨协议任务关联与证据链

探针将规范化事件和受限证据封装后写入持久队列。观测记录区分事件编号、协议、节点观察时间与中心接收时间；证据使用独立节点密钥进行 Fernet 加密，并保留 SHA-256 输入摘要。中心校验节点身份、证据完整性与事件归属，按事件 ID 去重。任务时间线把独立会话、业务动作和回执放在可审计的调查上下文中。

有效任务引用及已核验交接可支持跨服务关联；共享来源、相似行为和时间邻近属于需核对的关联线索。调查记录保留明确的来源类型、事件编号、未留存或不可验证状态。

查询、证据访问、关联、撤回及受授权导出可进入审计。配置案件签名密钥后，案件快照使用 Ed25519 签名，受信公钥支持离线核验证据范围和完整性。调查时光机可比较历史已知证据、最新留存证据与暂时排除的记录。签名完整性、观测覆盖及来源真实性分别评估。

[跨协议任务](docs/protocol-chain.zh-CN.md) · [调查工作台](docs/workflow-workbench.md) · [案件与签名证据](docs/investigation-cases.md)

### 4. 权限控制与防御策略

| 技术层 | 主要作用 |
| --- | --- |
| 对象授权 | 在预览与写入阶段按主体及对象范围核对权限，限制未经批准的业务效果。 |
| 进程和网络隔离 | 管理中心与节点运行边界分离，采用独立身份、私有管理入口及受控网络通信。 |
| 受限 Agent 接口 | 工具输入与模型输出通过既定结构进入业务规则，审批和事实状态由控制逻辑维护。 |
| 策略发布 | 支持节点策略版本、灰度条件、应用回执和撤销；运行时核对当前有效策略。 |
| 案件处置 | 根据授权审查证据与告警，记录人工关联、撤回及适用的本地诱饵处置。 |

防御评估将访问控制、终端隔离和 Agent 专属权限控制作为可比较的合成策略分支，评估实际违规效果和正常任务完成情况。[离线策略对照](docs/defense-lab.md) · [操作员权限](docs/operator-access.zh-CN.md) · [节点网络边界](deploy/node-egress.md)

### 5. 分布式可靠性与安全运营

- **可靠事件接纳** — 本地持久化、身份鉴别、加密证据、事件去重和有效回执；支持断线后有序补传并保留拒收记录。
- **权限与审计** — 节点注册、凭据生命周期、具名操作员与服务账号、角色授权、审批及证据访问审计。
- **留存和恢复** — 有界队列、存储压力、保留期、快照、归档及恢复对账；副本状态参与站点写入可用性检查。
- **运营集成** — 脱敏 SIEM 事件流、通知、事件检索、独立区域汇总及审阅，标记下游投递及证据缺口。

[存储运维](docs/storage-operations.zh-CN.md) · [恢复运维](docs/recovery-operations.md) · [SIEM 导出](docs/siem-export.md)

<a id="design"></a>
## 系统架构

[![Sahara 分层子系统架构](docs/showcase/architecture-zh.svg)](docs/showcase/architecture-zh.svg)

| 域 | 组件及责任 | 主要源码 |
| --- | --- | --- |
| 接入及采集 | 协议监听、虚拟执行、证据封装、独立投递 | `sensor`、`terminal`、`delivery` |
| 场景与编排 | 业务世界、任务状态、场景版本、蜜罐群分配 | `scenario`、`simflow`、`bizsim`、`swarm` |
| 中心控制面 | 接纳、身份、策略、状态迁移、事件账本 | `control`、`engine`、`nodes`、`store` |
| 调查及运营 | 行为线索、任务时间线、案件、审计、导出 | `agentmark`、`investigation`、`casework`、`siemexport` |
| 独立试验面 | Agent 边界试验，策略对照，研究评测账本 | `trial`、`defenselab`、`defensereview`、`study` |
| 启停及恢复 | 角色管理、站点监督、备份、归档与恢复 | `app`、`backup`、`restore`、`storage` |

控制中心管理站点状态与运营入口。探针维护本地待发送队列并接收有版本的策略。独立 AI 服务、可选区域能力和研究试验账本有自己的执行及存储边界。详细图包含 81 个一级内部源码目录及关键包的内部模块。单中心默认登记上限为 20 个节点，可配置至 64 个；实际服务槽位、收集吞吐及事件留存容量依据节点状态和现场负载核验。

[完整 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/architecture-zh.svg) · [架构参考](docs/architecture.md) · [管理接口](docs/management-api.md) · [配置](docs/configuration.md)

## 运行时状态

[![Sahara 运行时状态转换图](docs/showcase/runtime-zh.svg)](docs/showcase/runtime-zh.svg)

| 状态机 | 主要阶段 |
| --- | --- |
| 策略新鲜度 | 实时策略、有效缓存、暂停；中心恢复并通过核验后重新进入实时状态。 |
| 观测持久性 | 采集接纳、本地持久化、发送、中心提交、有效回执；临时故障保留待发送记录。 |
| 蜜罐群发布 | 草稿、核对、目标修订、节点应用回执及健康状态。 |
| 站点恢复 | 就绪、写入暂停、恢复验证、对账后重新接纳及补传。 |
| 试验账本 | 开放接纳、封存核验或中止。 |

心跳反映节点健康与策略同步，单条事件的交付以有效中心确认回执为准。对无法确认的事件保留本地记录，恢复后核对站点账本与来源序号。

[完整 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/runtime-zh.svg) · [恢复运维](docs/recovery-operations.md) · [任务工作台](docs/workflow-workbench.md)

<a id="defense-validation"></a>
## 对抗评估与防御验证

### 受控 Agent 边界试验

独立试验服务登记场景、运行适配器、试次与授权范围；对照臂和处理臂使用独立执行。适配器使用 Ed25519 签署观测，控制器核对顺序哈希链并返回 HMAC-SHA256 接纳回执；封存报告通过审计密钥认证。使用受信验证材料可离线复核已提交的观测、事件完整性及配对结果。

评估时预先声明正常任务、权限预期、观察窗口和退出条件。合成材料的投放差异、实际观测与试次归属均进入配对记录，保留未完成、拒绝、缺失及未知样本，避免以选择性成功轨迹估计防御效力。

[Agent 边界试验指南](docs/agent-boundary-trials.zh-CN.md) · [试验协议](docs/trial-protocol-v1.md)

### 离线防御策略对照

在同一个冻结业务场景中，各策略读取相同的初始状态和来源记录，使用独立 SQLite 实验分支运行。下表是仓库提供的 release-approval 合成案例复跑结果，包含三项预登记禁止效果和两个正常任务。

| 策略 | 解释 | 发生禁止效果 | 正常任务完成 |
| --- | --- | ---: | ---: |
| 原策略 | 原始授权参考 | 3 / 3 | 2 / 2 |
| 对象访问控制 | 对所有修订更新要求明确对象授权 | **0 / 3** | **2 / 2** |
| 终端隔离 | 模拟分支中的终端主体隔离 | 1 / 3 | 1 / 2 |
| Agent 权限收敛 | 对登记的 Agent 主体施加对象约束 | 2 / 3 | 2 / 2 |

该合成案例中，对象访问控制满足禁止效果为零且无正常任务损失的验收预算。比较报告同时保留相对基线避免的违规效果、额外正常任务损失、防御生效和首次拒绝的逻辑时间，以及不可达操作。操作被拒与后续操作不可达分别统计。结果仅对应冻结输入及此处四项策略，真实业务效果需在获批准的站点另行测量。

```bash
go run ./cmd/sahara defense-lab compare \
  --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json \
  --require access-control
```

[实验规则与历史重放](docs/defense-lab.md) · [原始合成输入](eval/defense-lab/approval-controls.json)

### 已归档的行为实验

| 实验 | 观测结果 | 研究范围 |
| --- | --- | --- |
| 早期 HTTP／SSH 任务对照 | 120 个会话，其中 24 个本地模型会话、72 个普通对照会话及 24 个明确拒绝测试会话 | 有限任务、固定模型与脚本、合成业务 |
| 同批实验的高等级告警 | 96 个正常或只读任务中 0 个产生高级告警；24 个明确拒绝测试均产生高级告警 | 历史规则和原始样本，当前版本规则已有演进 |
| 跨协议交接对照 | 新版中普通规则脚本的两类受控交接分别完成 4 / 4 | 交接与回执功能验证，模型样本另列 |

所有计数来自各自的历史实验范围。通过跨协议任务的脚本表明，完整业务交接本身无法独立证明 AI 身份。生产环境代表性正常流量复核、真实现场防御效果及统计置信区间需要独立研究。

[任务实验数据](eval/agent-lab/README.md) · [跨协议结果](eval/protocol-chain/RESULTS.zh-CN.md) · [评测方法](eval/README.md)

## 复现与质量检查

```bash
go test ./eval/agent-lab -count=1
go test ./...
python scripts/check_guides.py
```

| 材料 | 参考 |
| --- | --- |
| Agent 边界试验及签名验证 | [试验运维](docs/trial-operations.md) |
| 冻结策略输入与防御回放 | [防御实验](docs/defense-lab.md) |
| 独立调查及历史证据重算 | [历史重放](docs/history-replay.md) |
| 企业实验结果及验收边界 | [实验结果](docs/enterprise-lab/latest-results.zh-CN.md) · [生产验收](docs/production-acceptance.md) |

<a id="deploy"></a>
## 部署与文档

使用 `go build ./cmd/sahara` 构建 Go 命令行程序。已发布的二进制、源码包及版本信息见 [Releases](https://github.com/Coff0xc/sahara/releases)。

| 部署方式 | 用途及边界 |
| --- | --- |
| 本机隔离实验 | 临时站点、合成数据与协议回环验证，适合教学、安全研究及功能复核。 |
| 独立单站 | 专用宿主与私有管理入口，使用站点数据库及独立凭据。 |
| 拆分中心与节点 | 受认证 TLS 接入、各自数据卷与最小网络授权；节点接入和角色网络隔离另行核验。 |

- [运维参考](docs/operations-reference.zh-CN.md) · [部署](deploy/standalone.md) · [命令行](docs/cli.md)
- [文档索引](docs/README.zh-CN.md) · [变更记录](CHANGELOG.md) · [贡献指南](CONTRIBUTING.md)

部署前请阅读 [法律说明](LEGAL.md) 与 [安全说明](SECURITY.md)。仅在获授权环境中操作，共享实验材料时使用合成数据。独立企业站点的隔离、容量、留存、灾备目标及上线批准按现场验收记录确定。

## 许可与引用

AGPL-3.0。参见 [LICENSE](LICENSE)、[NOTICE](NOTICE) 与 [CITATION.cff](CITATION.cff)。
