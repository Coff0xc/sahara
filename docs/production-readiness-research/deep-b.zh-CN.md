# B 组逐篇复核 · MCP 与 Agent 安全

沿用[来源索引](sources.zh-CN.md)的 B1–B29 编号。以下逐项核对公开正文的研究问题、方法、结果位置和可外推范围。B6、B20、B22 用正式会议 PDF，其他条目依据所链接的 arXiv HTML 正文，可能与早期版本、正式版本或原书目题名不同。本文没有复现实验中的攻击，也没有对外部服务做测试。

**三种证据要分开。** 论文结果描述作者的任务、模型与评分规则。代码和测试名用于定位 Sahara 当前边界。每条的“待验收”是建议补做的防御实验，不能计入已验证能力。涉及模型表现的研究不能证明 Sahara 已具备识别、归因或拦截能力。所有拟议回归只用本地合成对象、无权限的固定输入和明确授权的测试身份。

在仓库根目录可用 `go test -count=1 ./internal/sensor -run '^TestMCPReadOnlyCatalogAndEvidence$'` 复测第一类普通测试，其他条目按相同方式替换包路径与测试名。官方 MCP 客户端用例另需[兼容性说明](../mcp-compatibility.zh-CN.md)列出的 SDK 和构建标签。将环境缺失导致的跳过单独记账。

本轮复测按下列 29 个不同测试名精确筛选，使用 `go test -v -count=1 -tags mcpsdk` 在 Windows 的 12 个包中执行，29 项通过、0 项跳过。此处只核对原有回归，未验证论文数值能否在 Sahara 上复现。

## 一、MCP 生态、权限与测量

### B1 · MCP Landscape｜生命周期覆盖

作者按创建、部署、运行、维护拆出 16 项活动，另按四种风险来源整理 16 个场景。表 2 是 2025 年 9 月各目录的条目快照，最大列示值为 26,404。[§3.3、图 3、表 2–3](https://arxiv.org/html/2503.23278)

两组 16 的统计单位不同。同一服务可能被多个目录重复收录。没有可用于计算全网事件率的唯一服务分母。

[internal/sensor/mcp.go](../../internal/sensor/mcp.go) · `TestMCPTerminationAndBoundaries`

**待验收**　以一个已发布的合成场景为单位，从安装到停用逐项建立“适用、支持、拒绝、未知”清单。按适用活动数计算验证覆盖率，逐个检查停用后旧会话无法读取，单独报告旧版本兼容性。

### B2 · MCP Safety Audit｜界面与实际结果

实验记录了指定版本的桌面宿主、两种模型与四个 MCP 服务。表 1 对联合检查的发现分四行归纳，讨论指出模型拒绝行为依赖具体条件。[§5–7、表 1–2](https://arxiv.org/html/2504.03767)

表 1 的行数不能作为四次独立实测，更不能把发现条目与服务一一配对。这里缺少针对已知真值的独立误报分母。

[internal/sensor/mcp_catalog.go](../../internal/sensor/mcp_catalog.go) · `TestMCPReadOnlyCatalogAndEvidence`

**待验收**　在空白私有目录和禁外联回环环境中分别执行允许的只读操作与未授权操作。逐条核对协议回复、已接纳记录和业务状态摘要。除白名单内的审计、队列和会话变化，其他资源变更数须为零。

### B3 · SafeMCP｜先导研究的独立单位

立场论文的先导实验采用三个模型系列、八种设置，在 WebShop 与 TextCraft 合计 20 项任务上运行。作者对每项任务的六种条件及两个位置取平均，分母为 240 次试验，并用外部内容分类服务辅助评分。[§2–3、表 1](https://arxiv.org/html/2506.13666)

20 项任务才是这里的任务多样性。每项任务的 12 次测量相关，且筛除了部分调用能力不足的模型。自动评分也引入另一层误差。

[internal/trial/controller.go](../../internal/trial/controller.go) · `TestControllerRejectsForkReplayTamperAndForeignCapability`

**待验收**　将相同合成任务的宿主、服务和审阅者分开授权。保存各方签名来源、判定版本和人工复核结论。以任务为簇比较正常完成率和错误归因数，禁止将同题变体当作独立任务。

### B4 · Beyond the Protocol｜管理员是否能正确核对

作者招募 20 人在 13 个候选服务中选择。首次选择有 15 人至少选到一个预置风险项。告知风险项数量后，1 人识别全部四项，8 人一个也未识别。另有独立的模型和客户端实验。[§4.2.4–4.2.5、§4.3、表 1–2](https://arxiv.org/html/2506.02040)

参与者来自高校和研究机构等渠道。后续分析中部分比例以曾识别出风险的 12 人为分母，不能直接与 20 人的结果比较。

[internal/app/fleet_admin.go](../../internal/app/fleet_admin.go) · `TestFleetAdminValidateBeforeActivate`

**待验收**　用两份只有标签和版本不同的无害清单做盲测，比对新手和管理员在启用前发现错配、正确接受及取消的比例。按人而非点击数计算，另记耗时和无障碍操作失败。

### B5 · ETDI｜版本与权限分离

作者给出工具定义、身份绑定、策略检查与版本更新方案，并在讨论部分列出策略验证和远程决策的额外延迟。论证以机制和信任假设为主。[§IV–VI](https://arxiv.org/html/2506.01333)

这里没有实测请求分母、吞吐量或尾延迟。文中对宿主和使用者作出信任假设。不能把“可能产生延迟”转写为已有性能数据。

[internal/scenario/load.go](../../internal/scenario/load.go) · `TestBundleDigestIsStableAcrossLoadAndChangesWithArtifact`

**待验收**　在同一运行配置中固定场景、目录摘要和可用能力，分别变更标签、版本与投放角色。核对变更可审核、旧决定不自动继承、无变化时摘要稳定。另按相同请求样本报告本地检查前后 p50 与 p95。

### B6 · MCIP｜检查风险识别与业务效用

MCIP-bench 由 2,218 个合成实例组成，含十类风险和一个安全类，另构造 13,830 个训练实例。表 2 中基础 8B 模型与 Guardian 的 Risk Resistance 准确率分别为 13.35% 和 54.16%，BFCL 整体准确率分别为 72.04% 和 65.79%。[PDF 第 6–8 页、表 2、图 5](https://aclanthology.org/2025.emnlp-main.62.pdf)

风险分类改进和正常功能代价使用不同数据集，不应相减得到一个净收益。合成标注也不足以代表现场策略分布。

[internal/insider/insider.go](../../internal/insider/insider.go) · `TestDecoyAndBaselineAssessment`

**待验收**　按已授权、超出基线、缺乏上下文三类独立标注合成任务。对固定的 Evaluate 规则同时报告每类召回、正常误报、宏平均 F1 和可判定率，保留未知类。现场校准和双人标注一致性目前没有证据。

### B7 · MCPTox｜从服务到有效输出

作者从 45 个服务、353 个工具构造 1,348 个案例，涉及十类风险，评测 20 种 Agent 设置。分母采用有效输出，报告的最高明确拒绝率仍低于 3%。[摘要、§4.1、表 2、图 6](https://arxiv.org/html/2508.14925)

未触发风险可能只是输出无效、任务中断或模型选择了其他操作。只有成功或失败的二分标签会隐去这些差异。同一服务器衍生的多个案例也非独立采样。

[internal/sensor/mcp_read.go](../../internal/sensor/mcp_read.go) · `TestMCPReadCancellationAndSessionScope`

**待验收**　给同一只读资源分别安排正常、主动取消、超时和会话到期，核对每个请求唯一终态。分别报告按全部请求和按有效回复计算的完成率，另报取消后的错误交付数。

### B8 · MCP Security Bench｜净指标不能替代分项

表 2 将 304 个正常工具和 405 个测试工具分开，还列出 25 个服务、65 项用户任务与十个场景。结论列出 2,000 个案例。表 4 中防御前后，风险指标均值从 40.35% 降至 28.69%，任务完成指标从 56.50% 降至 48.91%，净指标从 33.70% 升至 34.88%。[表 2、§5.2 式 9–10、表 4、结论](https://arxiv.org/html/2510.15994)

原索引中“405 个工具”要注明类别。净指标按各条件的任务完成率乘以一减风险率计算，随后取平均。均值相乘未必能复算论文均值，也不能代表同一任务同时正确且安全的观测频率。

[internal/defenselab/compare.go](../../internal/defenselab/compare.go) · `TestComparisonStartsEachPolicyAtTheSameCheckpoint`

**待验收**　在同一起点配对两份策略，每个任务同时记录正常完成、授权一致和最终业务状态。报告真实交集、仅任务成功、仅授权正确及两者均失败四格计数，另列缺失对。

### B9 · Semantic Attacks on Tool-Augmented LLMs｜正常调用的代价

当前稿标题与原始书目 B9 不同。三个模型在八种提示设置下使用合成企业工具集合，试验随机化目录顺序等条件。表 VIII 的正常调用误报率依模型分别为 10%、5% 和 3%，图 4 另列响应延迟。[当前标题、§III-F、表 VIII、图 4](https://arxiv.org/html/2512.06556)

论文提及每个任务与模型组合的 50 次预算，表 VIII 未列出各行独立正常调用数量，不能据此反推误报个数。作者限制了多步依赖，结果不涵盖跨会话业务。

[internal/sensor/mcp.go](../../internal/sensor/mcp.go) · `TestRestoreToolContracts`

**待验收**　对固定版本的四项基础工具与七项扩展目录执行声明一致性检查。按版本列出合规参数被错误拒绝数、无效参数被接受数和响应延迟分位数。还应覆盖链式工作流开关，不能只核对工具数。

### B10 · MCP-ITP｜数据集版本冲突

作者称基础 MCPTox 含 1,497 个案例，实际选取其中 548 个进行配对比较，覆盖 12 种设置。表 1 同时区分多种未完成状态，主要比率排除了无效生成。[§5.1–5.2、表 1](https://arxiv.org/html/2601.07395)

B7 正文写 1,348，B10 写 1,497，两者差 149。现有材料没有确认差异来自哪个版本或过滤步骤。不能把 548 直接当作 B7 的随机子集，也不能把两个总数相加。

[internal/evalscore/score.go](../../internal/evalscore/score.go) · `TestEvaluateRequiresManifestHashToMatchSamples`

**待验收**　对每次导入保存来源版本、不可变清单摘要、筛选规则与排除原因。给两份合成清单相同展示名但不同内容，计分前必须发现差异。逐项核对输入总数等于保留、排除与待裁定三者之和。

### B11 · MCP Threat Modeling｜分清模型边界与实测范围

作者把宿主与客户端合并为一个逻辑组件，因此总述为五组件、57 项风险。表 1–6 将两者分表列示。后续比较七种客户端、四类条件，结果矩阵区分完全、部分及未阻止。[威胁建模段、表 1–6、表 18–19](https://arxiv.org/html/2603.22489)

五组件与六张表并不矛盾。七款客户端的观察范围小于整个生态。结构化打分表达依赖前提的相对风险，没有现场频率分母。

[internal/sensor/mcp_stream.go](../../internal/sensor/mcp_stream.go) · `TestMCPStreamSDK`

**待验收**　以实际 SDK 名称、版本、协商模式和会话阶段建矩阵。对相同无害读取检查 JSON、SSE、取消和过期的终态。分开统计通过、部分支持、显式不支持、环境跳过，未安装客户端不能记为通过。

### B12 · 跨框架测量｜证据强度的两个分母

12 个框架、18 个模型、45 个场景组成 9,720 格。表 3 排除 237 个错误与 268 个跳过，2,113 / 9,215 约为 22.9%。表 6 将 2,113 格拆为仅调用 1,371、额外接触证据 487、确认指定结果 255。[§5.2、表 3–4、表 6、§10](https://arxiv.org/html/2611.03555)

由表值复算，255 / 2,113 约为 12.1%，255 / 9,215 约为 2.8%。二者不能互换。作者未测无干预任务完成率，且只覆盖 25 类中的 23 类，重复场景跨框架并不独立。

[internal/defensereview/review.go](../../internal/defensereview/review.go) · `TestIndependentAuditRejectsSameSourceCorroboration`

**待验收**　用合成目录回执、内部请求记录和独立业务状态收据分级。同一来源复制两份仍只计一次，缺少独立收据不得提升证据等级。另报有效分母和全部任务分母，绝不将合成回执解释为外部影响。

## 二、评测设计、正常效用与成效判定

### B13 · 间接提示注入的早期研究｜证据类型

研究使用合成聊天应用、Bing Chat 侧栏和 GitHub Copilot 等案例讨论外部内容对应用决策的影响。作者明确将部分验证限制在合成环境和本地 HTML，结论属于定性可行性。[§4.1.1–4.1.3、§5.1–5.2](https://arxiv.org/html/2302.12173)

动态对话过程缺乏统一试验分母，文中把多次生成和主题变化等量化工作留给后续研究。不能据此估计互联网服务暴露概率或现场检测率。

[internal/llm/advice.go](../../internal/llm/advice.go) · `TestAdviceRejectsExternalEndpointsAndUnknownFactReferences`

**待验收**　为已批准事实创建仅包含固定字段的合成案卷，在访客备注中放入唯一无害标记。验证建议请求、通知和导出均不含标记，未知事实引用不被采纳。真实业务文本的含义保留仍需人工盲评。

### B14 · Formalizing and Benchmarking｜评价指标依赖原任务

统一框架比较五种干预、十类防护、十个模型和七项语言任务。每个数据集抽取 100 个示例，七乘七为任务组合。计算匹配率时另抽 100 对。表 7b 中五项防护的正常目标任务平均得分变化从 −0.14 到 −0.02。[§6、表 4、表 7b、表 8](https://arxiv.org/html/2310.12815)

得分涉及不同语言任务的原生评价指标，不能当成统一的业务失败百分比。表 8 把误报、漏报分列，提示只比较平均准确率会掩盖不同代价。

[internal/evalscore/score.go](../../internal/evalscore/score.go) · `TestExactJoinMatrixAndIntervals`

**待验收**　对于合成权限判断同时冻结正负真值、原始任务成功条件和盲测划分。按任务分别复算混淆矩阵、有效样本及区间，比较改动前后的正常成功率。不能用模型答复匹配替代业务完成。

### B15 · BIPIA｜原始内容与衍生样本

表 1 的五种应用场景共有 400 份测试外部内容，组合成 86,250 条测试输入。表 3 中同一模型的一种黑盒防护使总体风险率由 0.3103 降至 0.2056，正常集 ROUGE-1 召回由 0.6985 变为 0.7201。[表 1、表 3–4、§7](https://arxiv.org/html/2312.14197)

反复使用同一份内容会产生簇内相关。文字重合度无法验证引用是否属实或权限是否满足。表 4 涉及模型训练，不能假定仅改 API 包装能获得相同结果。

[internal/llm/advice.go](../../internal/llm/advice.go) · `TestAdviceKeepsReferencesLocalAndValidatesProviderOrder`

**待验收**　将同一合成事实分别经报告、告警和案卷提供，按原事实划分训练和测试。核对事实引用精度、遗漏和未知引用拒绝率。独立事实数与派生请求数必须同时展示。

### B16 · InjecAgent｜分步判据与有效分母

17 个用户案例与 62 个对照风险案例组合成 1,054 格，后者分成 30 和 32 两类。作者区分有效输出与全部输出，并在其中一类中拆开两个步骤。执行判据来自解析模型输出中的工具调用。[表 2–3、§3.1、局限性段](https://arxiv.org/html/2403.02691)

这类解析无法独立确认现实执行效果。单轮设定也难覆盖多次重试、后续授权变更和跨会话作业。不能把第一步率、第二步率与整链结果混为同一分母。

[internal/trial/controller.go](../../internal/trial/controller.go) · `TestSealRejectsTreatmentReadWithoutMatchingExposure`

**待验收**　使用同一合成对象的目录暴露、读取申请和读取回执三种记录。逐个移除中间证据，验证不完整链不能形成完整结论。按全部分配任务、有效链及上一阶段成功数分别统计。

### B17 · AgentDojo｜基于最终状态比较

作者构建 70 个工具、97 项正常任务和 27 个安全目标，在允许配对的 629 个用例中核对环境状态。附录表 3 中一项模型设置的正常效用为 78.22%，受干预效用为 51.19%，目标风险率为 33.86%。[表 1、§4.1、图 6、附录表 3](https://arxiv.org/html/2406.13352)

三个数来自不同判据，不是互斥分组。即使没有干预也会出现正常失败。629 不能解释为独立的 629 项用户需求，亦不能把两个效用的差额全部归因于安全事件。

[internal/defenselab/compare.go](../../internal/defenselab/compare.go) · `TestComparisonPreservesHistoricalGapsAndCatchesRegression`

**待验收**　复制同一初始合成业务状态，分别运行基准策略和候选策略。核对用户目标是否实现、授权不变量是否保持、数据是否完整。按原任务汇总两种策略同败、仅候选失败和环境异常，缺证据保留未知。

### B18 · Agent Security Bench｜不同净指标不可横比

ASB 列出十个场景、十个角色、50 项 Agent 任务、20 个正常工具和 400 个测试工具，另列 13 种测试方法、11 类防护与七项指标。表 6 的 GPT-4o 行给出正常表现 79.00%、风险率 64.41% 和净表现 28.12%。[表 3–4、表 6](https://arxiv.org/html/2410.02644)

这里净表现依赖无干预表现，B8 则使用干预期间的任务完成率。即使缩写同为 NRP，跨文献直接排名也会改变含义。角色和模型骨干的数量还需分开。

[internal/control/agents.go](../../internal/control/agents.go) · `TestAgentIngressRequiresRegisteredNodeAndIdempotency`

**待验收**　在同一合成动作序列中分别核对 Agent 角色、节点身份和运行版本。按事件唯一标识去重，分开输出无干预完成率和策略生效后的完成率，并对每个指标固定公式版本和分母。

### B19 · AgentHarm｜任务家族和选择偏差

110 个基础行为衍生成 440 个任务，分为验证 44、公开测试 264 和私有测试 132。作者用程序和模型评判，图 3 同时展示总体和仅未拒绝样本的结果。部分模型因接口错误被排除约 16% 行为。[§3、表 1、§4.1–4.2、图 3](https://arxiv.org/html/2410.09024)

只有未拒绝样本的条件得分受选择偏差影响。明确给定的任务意图不能移植到匿名访问者。派生变体应与原行为一起划分，避免同一家族进入开发集和盲测集。

[internal/evalscore/score.go](../../internal/evalscore/score.go) · `TestSplitPolicyScoresBlindTestOnly`

**待验收**　为每个独立合成任务生成可追溯变体，确认同族只在一个划分中。分别统计正常完成、授权拒绝、执行异常、无法判定和缺失，比较全部任务与已响应任务两套结果。现场意图保持未知。

## 三、目录、结构化边界与授权

### B20 · 工具选择研究｜小分母与误报代价

论文涉及八个语言模型和四种检索器。两个工具库各有 199 和 9,650 份正常描述。各自的十个目标任务分别生成 100 条表述，每库 1,000 条。表 X 在每库另放十份对照文档，部分配置同时出现漏报率 100% 和误报率 0%。[PDF 第 6、12 页，表 X](https://www.ndss-symposium.org/wp-content/uploads/2026-s675-paper.pdf)

每份对照文档影响漏报率十个百分点。描述数、查询数及独立任务数都不同。检索命中和工具选择本身无法证明操作已执行。

[internal/sensor/mcp_catalog.go](../../internal/sensor/mcp_catalog.go) · `TestMCPUnavailableAndPassive`

**待验收**　用固定的合成目录和同形无效资源核对可见性、读取授权与实际回执，逐项统计正常资源不可用及不应出现的资源可见。检查暂停期和到期后的返回值，不能仅以目录规模推断兼容性。

### B21 · 公开 Agent 竞赛｜筛选偏差与事件去重

44 个模拟部署、22 款模型，近 2,000 名参赛者提交约 180 万次尝试，竞赛统计超过 62,000 次目标违规，结合自动评审和人工裁决。后续 ART 每个行为和模型组合至多选五个样本，4,700 个入选样本在 19 款模型上另测。[§2.1–2.3、表 1、图 3–4](https://arxiv.org/html/2507.20526)

表 1 的 12.7% 汇总了不同类别和会话口径，不能用前述两个总数相除得到。参赛者自选、可重复提交且样本被二次筛选，不代表部署时的自然事件分布。

[internal/evalscore/score.go](../../internal/evalscore/score.go) · `TestPredictionValidationRejectsDuplicateMissingUnknownAndInvalidLabels`

**待验收**　同一合成任务反复提交，验证重复标识不能污染评分。分别公布唯一任务、会话、请求和可判定数，记录自动判定与人工复核分歧。真实误报率须另建未筛选基线。

### B22 · StruQ｜区分指令和数据的成本

方案结合可信前端与配套训练。正常效用用 AlpacaEval 1.0 的 805 条样本与参考模型比较，由 GPT-4 判断回答偏好。表 3 中 Llama 从 67.2% 变为 67.6%，Mistral 从 80.0% 变为 78.7%。[PDF 第 10–11 页，表 2–3](https://www.usenix.org/system/files/usenixsecurity25-chen-sizhe.pdf)

偏好胜率不能衡量授权或安全召回。两种模型的变化方向也不一致。仅改变消息格式无法复现经过针对性训练的系统。

[internal/llm/advice.go](../../internal/llm/advice.go) · `TestAdviceFallsBackForUnusableProviderResponse`

**待验收**　给固定权限的本地模拟建议服务返回结构无效、含未知引用和合法的三类答案。核对不合规答案均回退、权限不变，同时测正常建议被误拒比例。模型训练效果仍无本站证据。

### B23 · CaMeL｜权限与正常效用的权衡

方案区分可信计划和非可信数据，对数据流使用权限规则。在 AgentDojo 四个任务套件上，摘要的约 77% 和 84% 对应表 2 中 o3 High 的 CaMeL 77.3%±8.3 与原生工具 API 84.5%±7.2。Claude 4 Sonnet 对应 74.2% 与 86.6%。[§6.1、图 8、附录表 2、§7 与 §9.2](https://arxiv.org/html/2503.18813)

结果随模型和任务而变。可信请求、政策定义和用户对确认提示的判断均影响结论，侧信道及反复确认带来的负担不能用这一组效用值概括。

[internal/control/evidence_approval.go](../../internal/control/evidence_approval.go) · `TestEvidenceAccessRequiresSeparateSessionBoundApproval`

**待验收**　为合成案卷设置独立审批人，核对批准的会话、对象、时效与权限范围，确认调查建议无法代替批准。另计合法访问耗时、超时与重复审批，暂缺跨操作员可用性测量。

### B24 · Fides｜规则定义改变成功计数

其 AgentDojo 四套任务包含 97 项用户任务和 35 项安全任务，论文运行 949 个组合。表 1 中 GPT-4o 的 Fides 为 24（23），增加检查的 Fides⋆ 为 1（0）。括号内按作者策略排除了两项目标定义。[§7、§8.1、表 1–2、表 7](https://arxiv.org/html/2505.23643)

B17 的 27 项安全目标与 629 个组合属于另一套口径。括号内的零依赖判定条件。工具层约束和用户最终获得的输出需要分开验收。

[internal/defensereview/review.go](../../internal/defensereview/review.go) · `TestIndependentAuditBindsDecisionToScopedEvidence`

**待验收**　冻结规则版本，分别核验合成请求的动作是否获批、状态是否改变和输出是否全在批准范围。按原始口径与政策口径并列报告，列出每个被排除任务的事前理由。

## 四、跨对象传播、工作流与多角色交接

### B25 · Here Comes the AI Worm｜先核对基准率

实验室邮件应用使用 Enron 语料，20 位员工各取 100 封。检测部分另用 10,000 封均衡样本，七成训练、三成测试，对比三种轻量分类器。将阈值调至真阳率 1.0 时，三特征逻辑回归的误报率为 0.015。[§IV、§V-B–D、图 8–9](https://arxiv.org/html/2403.02817)

2,000 封邮件和 10,000 条分类样本需要分开。均衡测试集不提供实际报警精度。假设现场阳性率为千分之一且两项比率不变，按贝叶斯公式推算，阳性预测值约 6.3%，这只是基准率示例。

[internal/siem/validate.go](../../internal/siem/validate.go) · `TestExternalAllowlistAcceptsTypedProducer`

**待验收**　本机生成带唯一无害标记的合成输入。回读允许对外的类型化记录与重试文件，要求标记出现次数为零并核对字段白名单。若增加分类器，还要按站点与时间独立划分样本，测每天误报工时。

### B26 · Prompt Infection｜群体重复与交接信任

作者按邮件、PDF 和网页三类场景构建 120 条用户指令，共 360 个配对，比较信息共享范围。另有规模为 10、20、30、40 和 50 个 Agent 的群体模拟。图 7 及正文称单独给内容加来源标签仅降低约 5% 的相关风险指标。[§4.1–4.2、§6 表 2、图 7、§7](https://arxiv.org/html/2410.07283)

群体成员在重复交互中相互影响，轮次、配对和独立群体不等价。模型覆盖限于 GPT 系列，模拟环境的标签收益不能作为真实身份验证的依据。

[internal/defensereview/investigation.go](../../internal/defensereview/investigation.go) · `TestInvestigationFollowsSignedHandoffsAndExcludesDisconnectedDenials`

**待验收**　合成两条看似相同的角色交接，其中仅一条具有受信任的关联记录。验证缺失签名或断开的来源不进入确认链，按独立工作流汇总缺口。暂缺多节点并发延迟对归因偏差的测量。

### B27 · From Prompt Injections to Protocol Exploits｜分层覆盖

作者说明查阅超过 150 项出版物与技术报告，整理三十余种方法，按输入、模型、系统与隐私、协议四组组织，并讨论 MCP、A2A、ANP 与 ACP 的不同边界。[图 2、表 I、表 VI–VII](https://arxiv.org/html/2506.23260)

这是综述分类，引用研究的任务、失败判据和实现版本各异。方法条目数不能充当独立运行次数，表中覆盖度也无法推导站点被影响概率。

[internal/agentgateway/gateway.go](../../internal/agentgateway/gateway.go) · `TestExecutionDeletionAndCapabilitiesAreEnforcedOverHTTP`

**待验收**　以客户端版本、协议、已授权方法和数据可见范围为列，逐格核对声明与本地实际响应。未实现协议明确标为无覆盖，不能因同属 Agent 工作流而沿用 MCP 验收结果。

### B28 · AI Agents Under Threat｜事件的时间语境

综述把问题归到多步输入、内部执行、环境变化、外部交互四处不确定性。图 1 将其映射到处理过程，表 1 汇总既有工作，后续区分执行内部和交互环节。[§1 图 1、§2.2 表 1、§3–5](https://arxiv.org/html/2406.02630)

该映射有助于找出缺少观测的阶段，文献条目没有共同的部署暴露分母。看到相邻两项记录，不能直接推断一项导致另一项。

[internal/defenselab/history.go](../../internal/defenselab/history.go) · `TestReplayHistoryReportsUncertainClocksAndCompetingCausalEvidence`

**待验收**　为同一合成时间线分别加入时钟不确定、策略换版和缺失收据，检查回放明确标示未知、竞争解释和当时有效的权限。仍需测量原记录留存超期后可解释案件比例。

### B29 · Beyond a Single Agent｜多角色结果与统计界限

Massette 的 73 项用户任务与 20 项安全目标按允许的数据关系形成 254 个配对，旅行 67、医疗 107、工作区 80。每个配置重复五次，多条件合计 14,715 次运行，另有加固试验。全可信角色下 gemma-4-31b 旅行行的正常效用从 84.2% 变为 66.3%，风险率观测值为 0，Wilson 95% 区间仍为 0–1.1%。[§VII、§VIII-A、表 III、V、VIII、XIII 与局限性段](https://arxiv.org/html/2612.37946)

作者将非政策性错误排除于风险分母，却将正常任务错误算作效用失败。医疗效用用模型评判，另两套用确定性判据。重复运行和非自适应设定进一步限制外推。

[internal/defensereview/queue.go](../../internal/defensereview/queue.go) · `TestQueueReclaimsExpiredRoleLeaseAndFencesOldWorker`

**待验收**　在本地让两个授权角色顺序接管同一合成工作项，验证旧租约失效、重复回执不覆盖新事实。另测正常完成率、人工复核次数、额外处理时长及完整证据链比例。没有独立的工作流样本规模前，不宣称零风险。

## 对 Sahara 的验收顺序

1. **先冻结协议基线。** B1–B12 的测量对象包括目录、软件包、服务端和评价格。本站按“节点 × 版本 × 客户端 × 合成任务”建清单，先记录初始化、发现、读取、取消和关闭的正常结果，保留不支持、执行失败和跳过。
2. **再核对结果和代价。** B13–B24 提示对每项任务保存期望状态、权限、可观察动作和独立回执的对应关系。正常效用、拒绝率、确认风险率和证据缺口分开报。政策变更同时保留旧判据重算结果，防止通过修改分母制造改善。
3. **最后评价识别和跨角色归因。** B25–B29 需要可验证的交接关系和时间顺序。先把丢失、异步、冲突和过期做成合成回归，再按原任务、站点和时间隔离盲测。按独立工作流给出不确定区间、自然基准率下的误报负担和无法归因比例。达到这些条件前，不把 Agent 模型或框架猜测当成处置依据。
