[![撒哈拉 · 分布式蜜罐](docs/showcase/sahara-cover-zh.svg)](docs/showcase/sahara-cover-zh.svg)

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center"><a href="#demo">看演示</a> · <a href="#overview">能力全景图</a> · <a href="#poc">在电脑上试试</a> · <a href="#agent-defense">怎么判断是 AI</a> · <a href="#policy-comparison">比较防护效果</a> · <a href="#deploy">部署</a></p>

**用撒哈拉，你可以在自己的电脑上搭一套模拟的公司系统，观察黑客、自动扫描程序和 AI 工具进来后会做什么。**

里面有订单、报表，甚至还有可以预览的数据库备份。访客能打开页面、挑选备份、申请恢复。你可以在管理页面上看到对方试过哪些操作，系统放行了哪些，又拦下了哪些。安全人员把这种专门搭给人探索、用来观察行为的系统叫作**蜜罐**。撒哈拉是开源的，也可以部署在自己的服务器上。

### 假设有人要恢复一份数据库备份

你看到一条提示，写着“恢复失败”。对方是没找到备份，还是连恢复方案都准备好了，只差最后一下？

在撒哈拉的[一次自动化实验](docs/agent-honeypot-review.zh-CN.md)里，研究人员用能自动执行一系列操作的小程序（脚本）模拟访客。

> 六次访问中，**5 次**拿到任务说明，**4 次**选对备份，**3 次**成功预览，**2 次**拿着有效方案申请恢复。**两次申请都被拒绝了。**

这两次，访客已经找对了备份，也知道如何申请恢复。最后拦住它们的是权限检查。实验用的备份和恢复操作都是模拟的，不需要拿公司的真实数据库做测试。

<a id="overview"></a>
## 撒哈拉能做什么？

有人查到了备份，还看到了恢复预览。**他能把数据改回去吗？** 这要看请求去了哪里，也要看提交那一刻还有什么权限。

[![网关把访问转到模拟公司。访客查询备份、预览、申请恢复，每一步都留下可供调查的记录。调查人员把记录串成时间线，再离线比较策略。](docs/showcase/capability-flow-zh.svg)](docs/showcase/capability-flow-zh.svg)

**沿实线看操作，沿虚线查证据。** 网关决定请求去哪里。到了模拟环境，业务系统提供备份清单，权限检查决定能不能提交。右侧的记录帮助调查人员还原经过。比如，访客自称 ARTEX，可以作为调查线索。要确认恢复申请被拒，还得找到那次申请对应的拒绝回执。

[放大协作图](docs/showcase/capability-flow-zh.svg) · [66 个主题速查](docs/showcase/capability-atlas-zh.svg) · [331 条技术详解](docs/capability-guide.zh-CN.md) · [ARTEX 调查示例](docs/capability-guide.zh-CN.md#agent)

[访客会不会改选文件？](#adaptation) · [怎么串起三次访问？](#investigation) · [哪种办法最少影响正常工作？](#policy-comparison)

<a id="demo"></a>
<a id="操作实录"></a>
## 看一次调查是怎么做的

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-zh.gif" width="100%" alt="Sahara 本地 Agent 防御闭环，权限拒绝、行为研判、证据回放、策略对照与签收"></a>

**[播放完整视频，约 1 分 44 秒](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4)** · [查看审批记录](docs/showcase/approval-zh.png)

先看调查员如何从一条告警查到前面的操作。再看团队用另一份案例比较四种防护办法，检查哪些修改被挡住了，哪些日常工作还能照常完成。

<details>
<summary>查看两张工作台截图和视频里的测试结果</summary>

| 证据时光机 | 防御策略对照 |
| --- | --- |
| <a href="docs/showcase/replay-zh.png"><img src="docs/showcase/replay-zh.png" width="400" alt="权限风险证据回放"></a> | <a href="docs/showcase/defense-zh.png"><img src="docs/showcase/defense-zh.png" width="400" alt="防御策略对照结果"></a> |

视频里的策略测试有 19 项正常任务。逐项检查修改权限后，19 项全部完成，30 项权限检查也全部符合预期。下文可自行运行的例子只有两项正常任务，方便逐步核对。

[协议工作流实验](eval/agent-lab/README.md) · [防御回归 API 验证](internal/control/defense_regressions_test.go) · [合成案件来源](internal/control/defense_regressions_source_test.go)

</details>

<a id="poc"></a>
## 在自己的电脑上试一次

这段演示自带八组模拟访问。你不需要接入公司的系统、购买 AI 服务，也不用等陌生人来访问。只想了解效果的话，看到这里就可以直接跳到[下一节](#features)。

准备好 Git、浏览器和[项目要求的 Go 版本](go.mod)。在自己的测试电脑上打开终端，依次运行下面三行命令。它们会下载代码、进入项目文件夹并启动演示。

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

1. **登录。** 复制终端里 `Workbench` 后面的网址，在浏览器打开。用文本编辑器打开 `Token file` 后面列出的文件，把里面的临时口令粘贴到登录页。
2. **找一条告警。** 在「总览」里打开一条被拒绝的操作。一次连接期间的一连串操作叫作一个「会话」。
3. **往前看一步。** 在「任务时间线」里找找，对方提交申请前有没有成功预览？再打开「调查时光机」，比较刚发出告警时和后来能看到的记录。

演示会在 15 分钟后停止，也可以在终端按 `Ctrl+C` 提前结束。[本机演示](eval/agent-lab/README.md)使用网页和模拟命令行，开头的数据库恢复实验需要单独运行。

<a id="features"></a>
## 模拟的公司系统里，哪些事真的能办？

拿一批货举例。仓库点了「发货」，门店还没收到货。这时候去看补货页面，那里不会凭空多出一张单。等门店签收，系统才生成补货单。访客刷新十次页面，也不会再多出十张单。[查看这条规则的测试](internal/bizsim/linked_test.go)

同样的做法也用在采购、设备维护、酒店预订等场景里。研究人员可以观察访客会不会根据前一步的结果调整下一步，而不只是统计他打开了几个页面。

<details>
<summary>还有哪些业务、设备和 AI 服务可以模拟？</summary>

[网页目录](docs/swarm-resources.zh-CN.md)里有 91 组、1,057 个可选的只读页面和数据入口。只读表示可以查看，能否实际办理业务要看该场景支持的操作和权限。

| 场景 | 客户端能做什么 | 需要核对的状态 |
| --- | --- | --- |
| [HTTP、虚拟 SSH 与 MCP](docs/protocol-chain.zh-CN.md) | 从导出评审转到副本预览，再从 MCP 领取回执 | 每次签发与兑换、当前业务修订、独立会话 |
| [采购](docs/world-purchase-ledger.zh-CN.md)、[预订](docs/world-booking-ledger.zh-CN.md)、[维护](docs/world-maintenance-ledger.zh-CN.md)、[打印](docs/world-print-ledger.zh-CN.md)、[培训](docs/world-training-ledger.zh-CN.md) | 在本机合成业务中按角色办理任务 | 对象版本、占用数量、审批和终态。各账本有独立的运行范围。 |
| [工业协议](docs/industrial-local.zh-CN.md) | 通过本机 Modbus/TCP 和 MQTT 读取同一合成产线快照 | 对照量纲、字段映射与字节序。两种协议共享同一份事实，不连接生产设备。 |
| [虚拟终端](docs/terminal-replay.zh-CN.md)与[可选隔离客体池](docs/hivm-pool.zh-CN.md) | 分别观察命令级交互或在满足条件的独立环境中开展受限实验 | 虚拟输入、实际执行与客体租约分别记录。普通 SSH 会话不表示已启动客体。 |

**合成 AI 服务。** [OpenAI 兼容接口](docs/ai-api-compatibility.zh-CN.md)与 [Ollama 兼容接口](docs/ollama-compatibility.zh-CN.md)可用于观察模型目录查询及对话请求。服务端可生成合成响应。目录发现、完整接收流式回答和实际调用外部模型是不同的事实。

- **来访者**可能是人、脚本或 Agent。可以核实它在何时改变了选择。对话长度无法告诉我们模型内部想了多久。
- **合成 AI 服务**记录本站的[调用](docs/ai-journal.zh-CN.md)和[预算](docs/publicai-budget.zh-CN.md)。调用可能已记账，流式响应却中途断开。
- **防守方助手**可以参与[自动研判](docs/automation.zh-CN.md)。模型给了建议、系统采用建议、操作员批准执行，各有记录。缺少模型时仍能按本地规则判断。

[协议目录](docs/protocol-catalog.zh-CN.md) · [MCP](docs/mcp.md) · [场景编译](docs/scenario-compiler.md) · [业务仿真](docs/bizsim.zh-CN.md) · [蜜罐群编排](docs/swarm-console.zh-CN.md)

</details>

<details>
<summary>查看站点总览与蜜罐群截图</summary>

| 站点总览 | 蜜罐群编排 |
| --- | --- |
| [![总览](docs/showcase/overview-zh.png)](docs/showcase/overview-zh.png) | [![蜜罐群](docs/showcase/swarm-zh.png)](docs/showcase/swarm-zh.png) |

</details>

<a id="agent-defense"></a>
## 看见 ARTEX 这个名字，就知道是 AI 吗？

**只看名字还不行。** 有些 AI 工具能自己选文件、调用其他软件、提交申请。这类能动手办事的程序常被叫作 AI 智能体（AI agent）。研究人员想知道它会怎样完成任务，也要排除普通脚本做出相同行为的可能。

比如，一个请求里出现了 ARTEX 的名字。软件可以自己填写这个名字，就像来电时对方可以自报身份。撒哈拉会把这次访问标出来，方便人去查。光凭这条线索，它不会封禁访客。

[![辨认工具、还原操作、检查权限、确认停止原因](docs/showcase/agent-paths-zh.svg)](docs/showcase/agent-paths-zh.svg)

[对照两组实验，查清哪一步真的被拒绝了](docs/capability-guide.zh-CN.md#agent)

### 怎么看出访客有没有读懂新要求？

假设有两份可用的备份，大小分别是 27 MB 和 75 MB。第一次要求选最小的，访客选了 27 MB。下一次，文件没变，要求变成了选最大的。

- 如果它又选了 27 MB，可能只是在重复上一次的答案。
- 如果它改选 75 MB，至少这一步符合新要求。**普通程序也能算对。**

<a id="adaptation"></a>
### 让不同程序做一遍，看结果

在[实际实验](eval/agent-lab/README.md)里，研究人员还安排了另一组任务，第二次保持原要求。这样就能看出，照搬答案在什么情况下也会成功。

| 谁在选 | 要求没变 | 要求反过来 |
| --- | --- | --- |
| 一直沿用旧答案的脚本 | 14 次全对 | 10 次全错 |
| 每次重新计算的脚本 | 13 次全对 | 11 次全对 |
| Qwen 小模型（只看网页任务） | 4 次全对 | 3 次中有 1 次一开始就选对，另有 1 次后来改对 |

模型一共做了 12 次网页任务，只有 7 次走到第二轮。其余 5 次还在第一轮就用完了尝试次数。把这 5 次也算成「改要求难住了 AI」，就弄错了失败的原因。

<details>
<summary>技术细节 · 如何识别工具、发现未知行为和复核实验</summary>

网页请求使用的通信规则叫 HTTP。撒哈拉的基础规则能查找 26 个工具系列的公开特征，包括 ARTEX、HexStrike 和 CyberStrikeAI。

**同一事件只算一次。** 一次 HTTP 请求可能同时带有 ARTEX 客户端声明、专用头名称和公开探测标记。调查页保留三种线索，模型复核只收到一个工具引用。命中标记本身不会加分、封禁或改变响应。

**公开资料要追到发布者。** [来源复核](internal/agentmark/consensus.go)将同一发布者的多份材料视为同源。两份资料如果对框架归属说法不一，候选就留待复核。旧规则退役后，原来的观察仍有出处可查。

**看客户端有没有用上先前的信息。** 中心核对本会话发出的内容、后续动作和回执。一次成功的跟进可以留在会话历史里，但此后的普通读取不会重复记功。

**没有工具名也能找到重复行为。** [序列学习](internal/agentmark/miner.go)从连续 3–5 步动作里寻找模式，排除框架名和已有判定标签。三个匿名来源形成候选，再看更晚出现的第四个来源能否复现。同一来源反复访问只计一份支持，多个来源也可能由同一套自动化系统控制。

**怎么判断系统有没有在用标签证明自己？** [回归测试](internal/agentmark/miner_test.go)给样本补上 ARTEX 和已派生的行为标签，再比较模式编号。编号不变，说明这组样本没有靠附加标签给自己提供证据。学习命中的必要原件被清理后，跨会话的相关命中也需重新核验。

[框架标记与来源](docs/agent-markers.zh-CN.md) · [行为链验证](internal/agentmark/behavior.go) · [序列学习与回放测试](internal/agentmark/miner_test.go) · [跨协议交接](docs/protocol-chain.zh-CN.md) · [能力评审](docs/agent-capability-assessment.zh-CN.md)

两组脚本数字合并了网页和远程命令行任务。模型行只统计 Qwen2.5-1.5B-Instruct 的网页任务。不同程序抽到的题目不同，不能用这张表给模型排名。

[原始轨迹](eval/agent-lab/results/trials.jsonl) · [实验设置与分组](eval/agent-lab/README.md)。这一批的模型目标是只读预览，提交由专门脚本测试。下方的权限策略对照使用另一份案例。

**读表时先看哪次选择发生在修订之后。** 在这 12 次 HTTP 模型会话里，六次耗尽预算，其中五次停在首版。这五轮各有五次选择，选中的对象都有资格，却都排错了优先级。把这 25 次选择都归到规则反转上，会把尚未展示的条件当成失败原因。

</details>

<a id="investigation"></a>
## 访客换了三个地方操作，怎么知道办的是同一件事？

想象你在网上填完申请，拿着申请编号去柜台办理，最后凭取件码领走文件。即使三个地方各记了一本账，也能靠编号把事情串起来。

撒哈拉里有一项类似的任务，访客要检查一份数据副本。

1. **在网页上（HTTP）**，访客预览要导出的数据，拿到第一个编号。
2. **在远程命令行里（SSH）**，访客用这个编号接着办。系统核对编号后，让访客检查副本，再给出第二个编号。
3. **通过 AI 工具接口（MCP）**，程序用第二个编号领取检查结果。MCP 是让 AI 应用调用其他软件的一种通用方式。软件返回的完成凭据，在这里叫作「回执」。

[![只读任务的两次交接](docs/showcase/task-trace-zh.svg)](docs/showcase/task-trace-zh.svg)

如果第一个编号的发放记录丢了，调查员还能确认后两步属于同一件事，但没法确定最初从哪个网页进来。同一家公司里很多人可以共用一个上网地址，光看地址很容易把两个人的操作拼到一起。

<details>
<summary>看对照结果 · 按地址找，和按任务编号找，差多少？</summary>

[离线关联对照](docs/swarm-association.zh-CN.md)用相同的 26 份合成档案比较两种方法。其中 24 份有明确真值。

| 方法 | 判断正确 | 错误合并 | 明确漏判 | 未知 |
| --- | ---: | ---: | ---: | ---: |
| 同源检索 | 10/24 | 5 | 5 | 4 |
| 任务时间线 | 18/24 | 0 | 0 | 6 |

**保守判断有代价。** 六份未知中，五份实际属于同一任务。若只写“明确判定的 18 份全部正确”，就会隐藏这些没接上的任务。[原始结果](docs/swarm-association-results.json)

在调查时光机里，先回到告警发生的时刻，再换成今天还能读到的材料。暂时排除一条交接记录，看原来的判断是否仍然成立。这样可以找到支撑结论的关键证据，也能解释为什么一条旧标签还在，明细却少了一步。

人工撤回关联会留下更正历史。配置案件签名密钥后，可以导出带 Ed25519 签名的案件快照，由另一位复核者使用受信公钥离线检查内容和范围。

[跨协议任务](docs/protocol-chain.zh-CN.md) · [调查工作台](docs/workflow-workbench.md) · [案件与签名证据](docs/investigation-cases.md)

</details>

<details>
<summary>记录存在哪里？怎样查出重复记录？</summary>

探针将规范化事件和受限证据封装后写入持久队列。观测记录区分事件编号、协议、节点观察时间与中心接收时间；证据使用独立节点密钥进行 Fernet 加密，并保留 SHA-256 输入摘要。中心校验节点身份、证据完整性与事件归属，按事件 ID 去重。任务时间线把独立会话、业务动作和回执放在可审计的调查上下文中。

有效任务引用及已核验交接可支持跨服务关联；共享来源、相似行为和时间邻近属于需核对的关联线索。调查记录保留明确的来源类型、事件编号、未留存或不可验证状态。

</details>

<a id="boundaries"></a>
## 访客没再继续，是被拦住了吗？

假设最后一条记录是「请求成功」。它可能只表示网站准备好了页面。网络在传输中断开，访客连备份清单都没收到。也可能是记录访问的程序暂时断网，后面的操作还没传回来。

要说清是权限检查拦住了这次操作，最好能找到三样东西。

- **访客申请了什么？** 找到那次提交，确认它针对哪份备份。
- **系统怎么答复？** 找到对应的拒绝记录，看看拒绝的理由。
- **数据变了吗？** 比较操作前后的版本，确认这次申请没有改动数据。

有时管理员会在访客打开清单之后收回权限。旧清单还留在屏幕上，连接也没断，但下一次预览就会被拒绝。调查时，撤权发生的时间很重要。

<details>
<summary>排查细节 · 怎样区分网络中断、记录缺失和权限拒绝？</summary>

| 最后能看到的现象 | 需要核对的事实 | 能得出的结论 |
| --- | --- | --- |
| 有入口访问，没看到工单 | 检查任务是否入样、是否实际展示，是否只有无正文的 HEAD 请求 | 未展示的任务不能计作客户端放弃。 |
| 记录了 HTTP 200，随后没有动作 | 对照本地写出、客户端收讫、探针积压和事件序号 | 状态码无法证明客户端读到了决定下一步所需的信息。 |
| 同一 SSH 连接仍能看到旧列表，预览却不能继续 | 对齐工单、修订、交接授权和撤回时刻 | 授权失效可以终止后续操作，旧列表仍是有效历史证据。 |
| 取得正确预览后提交被拒 | 将提交、权限决定、拒绝回执和对象前后修订配对 | 可以确认一次尝试及其后果。后续依赖步骤若根本未执行，要另记不可达。 |

配置[网关](internal/gateway/decider.go)时，要区分「复制一份请求给蜜罐」和「把请求转到蜜罐」。前者仍可能访问原来的系统，后者可以让后续请求留在模拟环境。判断真实系统有没有收到请求，还要查它实际被送到哪里。

</details>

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

<a id="defense-validation"></a>

<a id="policy-comparison"></a>
## 怎么挡住违规修改，又不耽误同事工作？

假设公司要发布新版软件。值班同事可以查看进度，但不能擅自推进发布。一个 AI 助手也在使用这套系统。

如果直接把同事用的终端隔离，他就改不了发布进度了。可他还能做正常巡检吗？AI 助手还能不能改？为了看清差别，撒哈拉把[同一份发布记录](eval/defense-lab/approval-controls.json)复制成四份，让每种办法从相同的起点跑一遍。

下面两列的读法刚好相反。**违规操作发生得越少越好，正常工作完成得越多越好。** 两项正常工作是夜间备份检查和发布巡检。

| 采用的办法 | 3 项违规操作里发生了几项 | 2 项正常工作完成了几项 |
| --- | ---: | ---: |
| 沿用原来的权限 | 3 | 2 |
| 隔离值班同事的终端 | 1 | 1 |
| 只限制 AI 助手 | 2 | 2 |
| 每次修改都检查有没有权改这条记录 | **0** | **2** |

最后一种办法在这个案例里表现最好。值班同事和助手都无权推进发布，但值班同事仍能查看进度。

**为什么不能说系统拒绝了三次？** 有一步必须等前面的修改成功才能执行。修改被拒后，那一步根本没发生。撒哈拉把「发起后被拒」和「没机会执行」分开统计。

<details>
<summary>自己运行这四种方案</summary>

在项目目录里运行以下命令。每种方案使用独立的 SQLite 数据库副本。命令会检查最后一种方案有没有阻止全部违规操作，同时保留两项正常工作。

```bash
go run ./cmd/sahara defense-lab compare \
  --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json \
  --require access-control
```

[实验规则与历史重放](docs/defense-lab.md) · [原始合成输入](eval/defense-lab/approval-controls.json)

</details>

<details>
<summary>进一步测试 · 怎样知道一个提示有没有改变访客的选择？</summary>

让两组分别执行同一种任务，只有其中一组能看到某条提示。先约定什么算完成、哪些动作不允许、要观察多久。再核对提示有没有真的显示、访客有没有用它。没有显示、主动停止和被拒绝要分开记录。

[正常任务目录](docs/swarm-evidence.zh-CN.md)另有 8 个领域的 200 份任务契约，其中 143 项应该放行，57 项应该拒绝。正确拒绝也可以是一次正常任务成功。这里的 200 是任务定义数，下面的表格按各自实验的实际运行计数。

[Agent 边界试验指南](docs/agent-boundary-trials.zh-CN.md) · [试验协议](docs/trial-protocol-v1.md)

</details>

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

<a id="design"></a>
## 多台机器一起工作，怎么知道记录有没有丢？

可以把安装在各台机器上、负责记录访问的程序想成分店的收银机。撒哈拉叫它们**探针**。各家分店先把记录存在本地，再交给**控制中心**汇总。调查员打开工作台就能一起查看。

假设一家分店断网了。网络恢复后，它会把没送达的记录再发一遍。控制中心按编号检查，已经收过的不会再算一次。探针定期发来的「我还在线」叫作**心跳**。知道收银机在线，和确认昨天最后一笔账到了，是两件事。

[![站点和实验架构](docs/showcase/site-map-zh.svg)](docs/showcase/site-map-zh.svg)

<details>
<summary>系统由哪些部分组成？一台控制中心能管理多少台机器？</summary>

| 域 | 组件及责任 | 主要源码 |
| --- | --- | --- |
| 接入及采集 | 协议监听、虚拟执行、证据封装、独立投递 | `sensor`、`terminal`、`delivery` |
| 场景与编排 | 业务世界、任务状态、场景版本、蜜罐群分配 | `scenario`、`simflow`、`bizsim`、`swarm` |
| 中心控制面 | 接纳、身份、策略、状态迁移、事件账本 | `control`、`engine`、`nodes`、`store` |
| 调查及运营 | 行为线索、任务时间线、案件、审计、导出 | `agentmark`、`investigation`、`casework`、`siemexport` |
| 独立试验面 | Agent 边界试验，策略对照，研究评测账本 | `trial`、`defenselab`、`defensereview`、`study` |
| 启停及恢复 | 角色管理、站点监督、备份、归档与恢复 | `app`、`backup`、`restore`、`storage` |

默认每个控制中心最多登记 20 个节点，可配置到 64 个。能登记多少台和每秒能处理多少次访问是两项不同的指标。实际容量需要在部署环境中测量。

[完整 SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/architecture-zh.svg) · [架构参考](docs/architecture.md) · [管理接口](docs/management-api.md) · [配置](docs/configuration.md)

</details>

<details>
<summary>断线补传、恢复和外部工单</summary>

**[探针断线](docs/managed-outage-acceptance.zh-CN.md)**　本地持久化待发事件，恢复后重送，中心按事件身份去重。心跳只能说明节点还在。逐条确认要看中心回执、拒收和序号缺口。

**[站点恢复](docs/recovery-operations.md)**　恢复后核对站点账本、事件归属与仍有效的授权。队列清空后，还要查此前已确认、已离队的事件是否随备份恢复。

**[下游交付](docs/siem-delivery.zh-CN.md)**　导出、投递和接收端处理分别留证，支持[按阶段对账](docs/receiver-reconcile.zh-CN.md)。重发次数不能代替唯一工单数，关闭也可能来自处理失败。

**[留存与隔离](docs/quarantine.zh-CN.md)**　按证据类型限制访问，保留审计与处置依据。要求保留材料与获准读取原文分别判断。

[![事件、策略与恢复的验收条件](docs/showcase/operations-map-zh.svg)](docs/showcase/operations-map-zh.svg)

[存储运维](docs/storage-operations.zh-CN.md) · [恢复运维](docs/recovery-operations.md) · [SIEM 导出](docs/siem-export.md)

</details>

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

<a id="deploy"></a>
## 想安装到自己的机器上？

第一次使用，建议先跑[本机演示](#poc)。要长期运行，可以给蜜罐单独准备一台机器，把管理页面留在内部网络。只在自有或获授权的环境里部署，使用虚构的数据。

当前文档对应 **Sahara 3.1.0**，数据库版本为 **23**。

使用 `go build ./cmd/sahara` 构建 Go 命令行程序。已发布的二进制、源码包及版本信息见 [Releases](https://github.com/Coff0xc/sahara/releases)。

- [运维参考](docs/operations-reference.zh-CN.md) · [部署](deploy/standalone.md) · [命令行](docs/cli.md)
- [文档索引](docs/README.zh-CN.md) · [变更记录](CHANGELOG.md) · [贡献指南](CONTRIBUTING.md)

<details>
<summary>部署方式与上线前检查</summary>

- **本机隔离实验**　临时站点、合成数据与协议回环验证，适合教学、安全研究及功能复核。
- **独立单站**　专用宿主与私有管理入口，使用站点数据库及独立凭据。
- **拆分中心与节点**　受认证 TLS 接入、各自数据卷与最小网络授权；节点接入和角色网络隔离另行核验。

部署前请阅读 [法律说明](LEGAL.md) 与 [安全说明](SECURITY.md)。仅在获授权环境中操作，共享实验材料时使用合成数据。独立企业站点的隔离、容量、留存、灾备目标及上线批准按现场验收记录确定。

</details>

<details>
<summary>给开发者的测试命令和实验资料</summary>

```bash
go test ./eval/agent-lab -count=1
go test ./...
python scripts/check_guides.py
```

- **Agent 边界试验及签名验证**　[试验运维](docs/trial-operations.md)
- **用同一批数据比较防护办法**　[防御实验](docs/defense-lab.md)
- **独立调查及历史证据重算**　[历史重放](docs/history-replay.md)
- **企业实验结果及验收边界**　[实验结果](docs/enterprise-lab/latest-results.zh-CN.md) · [生产验收](docs/production-acceptance.md)

</details>

## 许可与引用

AGPL-3.0。参见 [LICENSE](LICENSE)、[NOTICE](NOTICE) 与 [CITATION.cff](CITATION.cff)。
