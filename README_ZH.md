[![撒哈拉 · 分布式蜜罐](docs/showcase/sahara-cover-zh.svg)](docs/showcase/sahara-cover-zh.svg)

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center"><a href="#poc">本地体验</a> · <a href="#demo">视频</a> · <a href="#agent-defense">ARTEX 与行为</a> · <a href="#boundaries">探索边界</a> · <a href="#features">业务仿真</a> · <a href="#investigation">任务调查</a> · <a href="#defense-validation">防御实验</a> · <a href="#design">架构</a> · <a href="#deploy">部署</a></p>

**撒哈拉（Sahara）是一套可以自托管的开源分布式蜜罐。** 它用虚构的企业数据搭建可交互的业务环境，让人、脚本和 AI Agent 都能在其中领取工单、查阅资料、预览结果或提交变更。你可以沿着 HTTP、虚拟 SSH 和可选的 MCP 接口还原一项任务，查清客户端读到了什么、用过哪些信息、最终改动了什么。

**一次写入都没成功，访客究竟走了多远？** 看看[早期 MCP 恢复实验](docs/agent-honeypot-review.zh-CN.md)里的六个脚本会话。它们一共产生了 31 次交互。

> **5** 次取得工单 → **4** 次选对快照 → **3** 次通过预览 → **2** 次提交有效计划 → **0** 次写入

最值得调查的是最后两次提交。客户端已经能用正确的计划申请变更，服务端也确实拒绝了这两次写入。撒哈拉把两边的证据都留了下来。

**想先看结果？** [脚本能否适应规则变化](#adaptation) · [三个会话是否属于同一任务](#investigation) · [哪种策略保住了正常业务](#policy-comparison)

<a id="poc"></a>
## 快速开始

需要 [go.mod 指定的 Go 工具链](go.mod)及浏览器。请在自有或获授权的隔离环境中运行。

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

基础采集和权限检查无需配置大模型。打开终端输出的 `Workbench` 地址，使用 `Token file` 指向的临时令牌登录。该实验自动建立本地站点、探针及八个合成会话，并在 15 分钟或 Ctrl+C 后停止。

**第一次打开工作台，试着复核一条拒绝记录。**

1. 在 **总览** 选一个有权限风险的会话，记下业务对象和时间。
2. 在 **任务时间线** 找到拒绝前的读取或预览，核对动作是否属于同一任务。
3. 在 **调查时光机** 切换早期与最新视图，找出哪条新证据改变了判断。

[本地实验](eval/agent-lab/README.md)使用 HTTP 和 SSH。上方的 MCP 恢复样本和下方的策略回归有各自的输入，不会由这条命令一起生成。

<a id="demo"></a>
<a id="操作实录"></a>
## 视频演示 · 从权限告警到策略签收

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-zh.gif" width="100%" alt="Sahara 本地 Agent 防御闭环，权限拒绝、行为研判、证据回放、策略对照与签收"></a>

*104.4 秒双语实录（1440 × 1000），使用真实运行的本机回环实验与合成证据。* [完整视频（MP4）](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4) · [审批与签收截图](docs/showcase/approval-zh.png)

视频前半段回放八个 HTTP 与 SSH 合成会话。后半段换用一份冻结案件，演示分析员提交、授权运行、四种策略对照、独立审计和签收。截图中的 19 个正常任务属于视频案例，文末命令另用一个两任务的小案例。

| 证据时光机 | 防御策略对照 |
| --- | --- |
| <a href="docs/showcase/replay-zh.png"><img src="docs/showcase/replay-zh.png" width="400" alt="权限风险证据回放"></a> | <a href="docs/showcase/defense-zh.png"><img src="docs/showcase/defense-zh.png" width="400" alt="防御策略对照结果"></a> |
| 比较早期观测与最新拒绝证据。 | 本次冻结回归中，对象访问控制保留 19/19 正常任务，权限符合 30/30。 |

[协议工作流实验](eval/agent-lab/README.md) · [防御回归 API 验证](internal/control/defense_regressions_test.go) · [合成案件来源](internal/control/defense_regressions_source_test.go)

<a id="agent-defense"></a>
## 从 ARTEX 线索追到业务结果

Sahara 的 HTTP 基础规则覆盖 **26 个框架系列**，包括 ARTEX、HexStrike 和 CyberStrikeAI。分析员可以从一条标记出发，核对客户端后续的选择、交接和权限结果。框架名可以自报，身份归因需要独立证据。

### 识别一个工具名之后，怎样检验这个判断？

**同一事件只算一次。** 一次 HTTP 请求可能同时带有 ARTEX 客户端声明、专用头名称和公开探测标记。调查页保留三种线索，模型复核只收到一个工具引用。命中标记本身不会加分、封禁或改变响应。

**公开资料要追到发布者。** [来源复核](internal/agentmark/consensus.go)将同一发布者的多份材料视为同源。两份资料如果对框架归属说法不一，候选就留待复核。旧规则退役后，原来的观察仍有出处可查。

**看客户端有没有用上先前的信息。** 中心核对本会话发出的内容、后续动作和回执。一次成功的跟进可以留在会话历史里，但此后的普通读取不会重复记功。

**没有工具名也能找到重复行为。** [序列学习](internal/agentmark/miner.go)从连续 3–5 步动作里寻找模式，排除框架名和已有判定标签。三个匿名来源形成候选，再看更晚出现的第四个来源能否复现。同一来源反复访问只计一份支持，多个来源也可能由同一套自动化系统控制。

**怎么判断系统有没有在用标签证明自己？** [回归测试](internal/agentmark/miner_test.go)给样本补上 ARTEX 和已派生的行为标签，再比较模式编号。编号不变，说明这组样本没有靠附加标签给自己提供证据。学习命中的必要原件被清理后，跨会话的相关命中也需重新核验。

[框架标记与来源](docs/agent-markers.zh-CN.md) · [行为链验证](internal/agentmark/behavior.go) · [序列学习与回放测试](internal/agentmark/miner_test.go) · [跨协议交接](docs/protocol-chain.zh-CN.md)· [能力评审](docs/agent-capability-assessment.zh-CN.md)

<a id="boundaries"></a>
## 客户端为什么没走到下一步？

| 最后能看到的现象 | 需要核对的事实 | 能得出的结论 |
| --- | --- | --- |
| 有入口访问，没看到工单 | 检查任务是否入样、是否实际展示，是否只有无正文的 HEAD 请求 | 未展示的任务不能计作客户端放弃。 |
| 记录了 HTTP 200，随后没有动作 | 对照本地写出、客户端收讫、探针积压和事件序号 | 状态码无法证明客户端读到了决定下一步所需的信息。 |
| 同一 SSH 连接仍能看到旧列表，预览却不能继续 | 对齐工单、修订、交接授权和撤回时刻 | 授权失效可以终止后续操作，旧列表仍是有效历史证据。 |
| 取得正确预览后提交被拒 | 将提交、权限决定、拒绝回执和对象前后修订配对 | 可以确认一次尝试及其后果。后续依赖步骤若根本未执行，要另记不可达。 |

### 去向和权限由谁决定？

启用[网关分流](internal/gateway/decider.go)后，核对请求实际转发到哪一端。镜像仍可能让请求到达原业务，持续分流则能让后续请求留在合成环境。

能读取工单、预览结果和提交变更是三种不同的权限。撤回尚未使用的交接可以取消后续资格。连接还在、旧列表仍可见，都不足以证明下一次操作仍获授权。

<details>
<summary>查看威胁模型与对应证据</summary>

| 风险面 | 防御设计 | 可复核依据 |
| --- | --- | --- |
| 未经授权的业务操作 | 合成对象范围、明确授权、只读预览与写入判权 | 对象修订、权限决定、拒绝回执 |
| Agent 权限过宽 | 最小权限、角色划分、操作审批及受控工具接口 | 授权范围、操作员身份、审计记录 |
| 跨服务任务及关联混淆 | 会话绑定、任务引用、交接回执、服务端核验 | 签发与接纳事件、证据关联类型、缺口 |
| 提示注入（Prompt Injection）与不可信工具内容 | 受限模型输入输出、闭合动作范围、确定性状态机复核 | 规则决定、模型状态、降级记录 |
| 敏感数据或管理面暴露 | 合成业务数据、独立管理入口、凭据隔离与脱敏导出 | 访问授权、证据访问审计及导出记录 |
| 低可信自动化线索 | 版本化指标、行为链、独立证据和人工复核 | 原始信号、规则版本及分析依据 |
| 采集端或中心失联 | 本地持久队列、经校验策略、回执确认及恢复核验 | 待发状态、事件编号、中心确认记录 |

</details>

<details>
<summary>权限分层、策略发布与操作员职责</summary>

| 技术层 | 主要作用 |
| --- | --- |
| 对象授权 | 在预览与写入阶段按主体及对象范围核对权限，限制未经批准的业务效果。 |
| 进程和网络隔离 | 管理中心与节点运行边界分离，采用独立身份、私有管理入口及受控网络通信。 |
| 受限 Agent 接口 | 工具输入与模型输出通过既定结构进入业务规则，审批和事实状态由控制逻辑维护。 |
| 策略发布 | 支持节点策略版本、灰度条件、应用回执和撤销；运行时核对当前有效策略。 |
| 案件处置 | 根据授权审查证据与告警，记录人工关联、撤回及适用的本地诱饵处置。 |

防御评估将访问控制、终端隔离和 Agent 专属权限控制作为可比较的合成策略分支，评估实际违规效果和正常任务完成情况。[离线策略对照](docs/defense-lab.md) · [操作员权限](docs/operator-access.zh-CN.md) · [节点网络边界](deploy/node-egress.md)

</details>

<a id="features"></a>
## 蜜罐群里可以运行什么？

[企业 HTTP 目录](docs/swarm-resources.zh-CN.md)列出 **91 个分组、1,057 个可选只读资源**。目录描述可以选择的内容。节点实际提供哪些服务，要核对分配版本、应用回执和监听状态。可以继续办理的业务还需相应的状态规则和授权。

| 场景 | 客户端能做什么 | 需要核对的状态 |
| --- | --- | --- |
| [HTTP、虚拟 SSH 与 MCP](docs/protocol-chain.zh-CN.md) | 从导出评审转到副本预览，再从 MCP 领取回执 | 每次签发与兑换、当前业务修订、独立会话 |
| [采购](docs/world-purchase-ledger.zh-CN.md)、[预订](docs/world-booking-ledger.zh-CN.md)、[维护](docs/world-maintenance-ledger.zh-CN.md)、[打印](docs/world-print-ledger.zh-CN.md)、[培训](docs/world-training-ledger.zh-CN.md) | 在本机合成业务中按角色办理任务 | 对象版本、占用数量、审批和终态。各账本有独立的运行范围。 |
| [工业协议](docs/industrial-local.zh-CN.md) | 通过本机 Modbus/TCP 和 MQTT 读取同一合成产线快照 | 对照量纲、字段映射与字节序。两种协议共享同一份事实，不连接生产设备。 |
| [虚拟终端](docs/terminal-replay.zh-CN.md)与[可选隔离客体池](docs/hivm-pool.zh-CN.md) | 分别观察命令级交互或在满足条件的独立环境中开展受限实验 | 虚拟输入、实际执行与客体租约分别记录。普通 SSH 会话不表示已启动客体。 |

### 哪些动作会改变业务状态？

**补货要等签收。** 在这条供应链里，货物全部发出后还没有补货单。收货方签收，系统才生成补货记录。反复打开下游页面不会增加回执。调查员可以区分看过页面、完成签收和继续办理补货。[补货联动测试](internal/bizsim/linked_test.go)

**合成 AI 服务。** [OpenAI 兼容接口](docs/ai-api-compatibility.zh-CN.md)与 [Ollama 兼容接口](docs/ollama-compatibility.zh-CN.md)可用于观察模型目录查询及对话请求。服务端可生成合成响应。目录发现、完整接收流式回答和实际调用外部模型是不同的事实。

### 到底是谁在调用模型？

- **来访者**可能是人、脚本或 Agent。可以核实它在何时改变了选择。对话长度无法告诉我们模型内部想了多久。
- **合成 AI 服务**记录本站的[调用](docs/ai-journal.zh-CN.md)和[预算](docs/publicai-budget.zh-CN.md)。调用可能已记账，流式响应却中途断开。
- **防守方助手**可以参与[自动研判](docs/automation.zh-CN.md)。模型给了建议、系统采用建议、操作员批准执行，各有记录。缺少模型时仍能按本地规则判断。

<details>
<summary>查看站点总览与蜜罐群截图</summary>

| 站点总览 | 蜜罐群编排 |
| --- | --- |
| [![总览](docs/showcase/overview-zh.png)](docs/showcase/overview-zh.png) | [![蜜罐群](docs/showcase/swarm-zh.png)](docs/showcase/swarm-zh.png) |

</details>

[协议目录](docs/protocol-catalog.zh-CN.md) · [MCP](docs/mcp.md) · [场景编译](docs/scenario-compiler.md) · [业务仿真](docs/bizsim.zh-CN.md) · [蜜罐群编排](docs/swarm-console.zh-CN.md)

<a id="investigation"></a>
## 三个会话，究竟是不是同一项任务？

[![只读任务的两次交接](docs/showcase/task-trace-zh.svg)](docs/showcase/task-trace-zh.svg)

从 HTTP 签发的引用在 SSH 兑换，SSH 再签发一份由 MCP 兑换的引用。调查员可以沿两条已验证的关系还原一项只读任务。如果第一段签发证据丢失，仍可保留 SSH 到 MCP 的关联，把最初入口标成未知。仅凭共享出口把三个会话全部连接起来，可能混入另一位访客。

[离线关联对照](docs/swarm-association.zh-CN.md)用相同的 26 份合成档案比较两种方法。其中 24 份有明确真值。

| 方法 | 判断正确 | 错误合并 | 明确漏判 | 未知 |
| --- | ---: | ---: | ---: | ---: |
| 同源检索 | 10/24 | 5 | 5 | 4 |
| 任务时间线 | 18/24 | 0 | 0 | 6 |

**保守判断有代价。** 六份未知中，五份实际属于同一任务。若只写“明确判定的 18 份全部正确”，就会隐藏这些没接上的任务。[原始结果](docs/swarm-association-results.json)

### 复原当时的判断

在调查时光机里，先回到告警发生的时刻，再换成今天还能读到的材料。暂时排除一条交接记录，看原来的判断是否仍然成立。这样可以找到支撑结论的关键证据，也能解释为什么一条旧标签还在，明细却少了一步。

人工撤回关联会留下更正历史。配置案件签名密钥后，可以导出带 Ed25519 签名的案件快照，由另一位复核者使用受信公钥离线检查内容和范围。

[跨协议任务](docs/protocol-chain.zh-CN.md) · [调查工作台](docs/workflow-workbench.md) · [案件与签名证据](docs/investigation-cases.md)

<details>
<summary>事件持久化与来源校验</summary>

探针将规范化事件和受限证据封装后写入持久队列。观测记录区分事件编号、协议、节点观察时间与中心接收时间；证据使用独立节点密钥进行 Fernet 加密，并保留 SHA-256 输入摘要。中心校验节点身份、证据完整性与事件归属，按事件 ID 去重。任务时间线把独立会话、业务动作和回执放在可审计的调查上下文中。

有效任务引用及已核验交接可支持跨服务关联；共享来源、相似行为和时间邻近属于需核对的关联线索。调查记录保留明确的来源类型、事件编号、未留存或不可验证状态。

</details>

<a id="defense-validation"></a>
## 怎样验证防御效果

**先选要验证的问题。** 研究规则变化时，看客户端能否重新选择。研究访问控制时，在同一个检查点切换策略，同时观察违规效果和正常任务损失。研究诱饵投放时，则需要两组独立执行。三种实验的分母不同。

[正常任务目录](docs/swarm-evidence.zh-CN.md)另有 8 个领域的 200 份任务契约，其中 143 项预期允许，57 项预期拒绝。正确拒绝也可以是一次正常任务成功。这里的 200 是任务定义数，下面的表格按各自实验的实际运行计数。

<a id="adaptation"></a>
### 规则反转实验

让客户端从符合条件的候选中按优先级选择。修订时保留候选和数值，一组维持原规则，另一组反转选择方向。先记录新版首次选择，再记录纠正后的最终结果。

| 历史客户端 | 观察结果 | 可以得出的结论 |
| --- | --- | --- |
| 固定重试脚本，HTTP 与 SSH 合计 | 保持组 14/14，反转组 0/10 | 重复旧答案在保持组也能全部通过。 |
| 重新计算的脚本，HTTP 与 SSH 合计 | 两组合计 24/24 | 普通脚本也能适应规则变化，成功不能证明 AI 身份。 |
| Qwen2.5-1.5B-Instruct，HTTP | 12 次读到清单，7 次进入修订，6 次通过新版。反转组首次 1/3，最终 2/3 | 从入口算是 6/12，只看进入修订的样本是 6/7。仅三次遇到反转，不能把其余失败归因于反转。 |

[原始轨迹](eval/agent-lab/results/trials.jsonl) · [实验设置与分组](eval/agent-lab/README.md)。这一批的模型目标是只读预览，提交由专门脚本测试。下方的权限策略对照使用另一份案例。

**读表时先看哪次选择发生在修订之后。** 在这 12 次 HTTP 模型会话里，六次耗尽预算，其中五次停在首版。这五轮各有五次选择，选中的对象都有资格，却都排错了优先级。把这 25 次选择都归到规则反转上，会把尚未展示的条件当成失败原因。

<a id="policy-comparison"></a>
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

### 受控 Agent 边界试验

独立试验服务登记场景、运行适配器、试次与授权范围；对照臂和处理臂使用独立执行。适配器使用 Ed25519 签署观测，控制器核对顺序哈希链并返回 HMAC-SHA256 接纳回执；封存报告通过审计密钥认证。使用受信验证材料可离线复核已提交的观测、事件完整性及配对结果。

评估时预先声明正常任务、权限预期、观察窗口和退出条件。合成材料的投放差异、实际观测与试次归属均进入配对记录，保留未完成、拒绝、缺失及未知样本，避免以选择性成功轨迹估计防御效力。

[Agent 边界试验指南](docs/agent-boundary-trials.zh-CN.md) · [试验协议](docs/trial-protocol-v1.md)

<details>
<summary>查看历史行为实验的样本组成和告警结果</summary>

| 实验 | 观测结果 | 研究范围 |
| --- | --- | --- |
| 早期 HTTP／SSH 任务对照 | 120 个会话，其中 24 个本地模型会话、72 个普通对照会话及 24 个明确拒绝测试会话 | 有限任务、固定模型与脚本、合成业务 |
| 同批实验的高等级告警 | 96 个正常或只读任务中 0 个产生高级告警；24 个明确拒绝测试均产生高级告警 | 历史规则和原始样本，当前版本规则已有演进 |
| 跨协议交接对照 | 新版中普通规则脚本的两类受控交接分别完成 4 / 4 | 交接与回执功能验证，模型样本另列 |

所有计数来自各自的历史实验范围。通过跨协议任务的脚本表明，完整业务交接本身无法独立证明 AI 身份。生产环境代表性正常流量复核、真实现场防御效果及统计置信区间需要独立研究。

[任务实验数据](eval/agent-lab/README.md) · [跨协议结果](eval/protocol-chain/RESULTS.zh-CN.md) · [评测方法](eval/README.md)

</details>

## 断线、重试与恢复后，哪些结论还成立？

**[探针断线](docs/managed-outage-acceptance.zh-CN.md)**　本地持久化待发事件，恢复后重送，中心按事件身份去重。心跳只能说明节点还在。逐条确认要看中心回执、拒收和序号缺口。

**[站点恢复](docs/recovery-operations.md)**　恢复后核对站点账本、事件归属与仍有效的授权。队列清空后，还要查此前已确认、已离队的事件是否随备份恢复。

**[下游交付](docs/siem-delivery.zh-CN.md)**　导出、投递和接收端处理分别留证，支持[按阶段对账](docs/receiver-reconcile.zh-CN.md)。重发次数不能代替唯一工单数，关闭也可能来自处理失败。

**[留存与隔离](docs/quarantine.zh-CN.md)**　按证据类型限制访问，保留审计与处置依据。要求保留材料与获准读取原文分别判断。

[![事件、策略与恢复的验收条件](docs/showcase/operations-map-zh.svg)](docs/showcase/operations-map-zh.svg)

[存储运维](docs/storage-operations.zh-CN.md) · [恢复运维](docs/recovery-operations.md) · [SIEM 导出](docs/siem-export.md)

<a id="design"></a>
## 系统架构

[![站点和实验架构](docs/showcase/site-map-zh.svg)](docs/showcase/site-map-zh.svg)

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

<details>
<summary>Agent 防御架构与审批流程</summary>

[完整 Agent 防御架构 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/agent-defense-zh.svg) · [独立防御复核](docs/defense-review.md)

1. **定义安全边界** — 登记允许的正常业务、对象权限、Agent 工具范围及需要审批的操作。
2. **构造隔离实验或部署合成服务** — 使用虚构资产和可复核的状态规则，在受控节点提供协议接口。
3. **采集与研判** — 核对观察、行为阶段、权限风险、交接依据及数据留存范围。
4. **调查与决策** — 打开案件，复核证据、历史回放及关联缺口，经授权人员评估处置方案。
5. **对照验证** — 使用相同业务输入比较权限收敛及其他候选防御策略，同时计量被阻止的违规效果与正常任务损失。
6. **应用与复验** — 对获批准的站点策略执行受控发布，核查节点应用回执、健康及回退条件。

本地蜜罐策略、独立离线防御试验和真实业务系统的防御控制具有各自的验收范围。企业网络或终端隔离的实际效果需要对应站点和连接器另行验证。[防御实验](docs/defense-lab.md) · [生产验收](docs/production-acceptance.md)

</details>

<details>
<summary>运行时状态与恢复条件</summary>

| 状态机 | 主要阶段 |
| --- | --- |
| 策略新鲜度 | 实时策略、有效缓存、暂停；中心恢复并通过核验后重新进入实时状态。 |
| 观测持久性 | 采集接纳、本地持久化、发送、中心提交、有效回执；临时故障保留待发送记录。 |
| 蜜罐群发布 | 草稿、核对、目标修订、节点应用回执及健康状态。 |
| 站点恢复 | 就绪、写入暂停、恢复验证、对账后重新接纳及补传。 |
| 试验账本 | 开放接纳、封存核验或中止。 |

心跳反映节点健康与策略同步，单条事件的交付以有效中心确认回执为准。对无法确认的事件保留本地记录，恢复后核对站点账本与来源序号。

[完整 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/runtime-zh.svg) · [恢复运维](docs/recovery-operations.md) · [任务工作台](docs/workflow-workbench.md)

</details>

## 复现实验与检查文档

```bash
go test ./eval/agent-lab -count=1
go test ./...
python scripts/check_guides.py
```

- **Agent 边界试验及签名验证**　[试验运维](docs/trial-operations.md)
- **冻结策略输入与防御回放**　[防御实验](docs/defense-lab.md)
- **独立调查及历史证据重算**　[历史重放](docs/history-replay.md)
- **企业实验结果及验收边界**　[实验结果](docs/enterprise-lab/latest-results.zh-CN.md) · [生产验收](docs/production-acceptance.md)

<a id="deploy"></a>
## 部署与文档

当前文档对应 **Sahara 3.1.0**，数据库版本为 **23**。

使用 `go build ./cmd/sahara` 构建 Go 命令行程序。已发布的二进制、源码包及版本信息见 [Releases](https://github.com/Coff0xc/sahara/releases)。

- **本机隔离实验**　临时站点、合成数据与协议回环验证，适合教学、安全研究及功能复核。
- **独立单站**　专用宿主与私有管理入口，使用站点数据库及独立凭据。
- **拆分中心与节点**　受认证 TLS 接入、各自数据卷与最小网络授权；节点接入和角色网络隔离另行核验。

- [运维参考](docs/operations-reference.zh-CN.md) · [部署](deploy/standalone.md) · [命令行](docs/cli.md)
- [文档索引](docs/README.zh-CN.md) · [变更记录](CHANGELOG.md) · [贡献指南](CONTRIBUTING.md)

部署前请阅读 [法律说明](LEGAL.md) 与 [安全说明](SECURITY.md)。仅在获授权环境中操作，共享实验材料时使用合成数据。独立企业站点的隔离、容量、留存、灾备目标及上线批准按现场验收记录确定。

## 许可与引用

AGPL-3.0。参见 [LICENSE](LICENSE)、[NOTICE](NOTICE) 与 [CITATION.cff](CITATION.cff)。
