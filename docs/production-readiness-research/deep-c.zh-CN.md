# C 组 24 篇原文复核与 Sahara 评测设计

复核日为 2026-12-27。编号沿用[用户书目](sources.zh-CN.md)。以下定位到此次读到的公开正文、表格和附录。文中的数值是论文报告或据表重算，未运行论文所述攻击任务。文末验收只使用自有隔离环境中的正常合成业务操作、已获许可的脱敏观测或已留存的测试证据。

## 先确定 Sahara 可以据此检验什么

C1–C16 研究的是不同系统在特定任务上的表现，未做 Sahara 的对照试验。可迁移的结论是如何定义任务、分层、保留退出及统计重试。C17–C20 说明归因与隐私高度依赖观测位置和样本边界。C21–C24 说明审阅预算、正常效用和误报需要一起报告。**这些论文均未证明 Sahara 能自动识别模型、提升检出率或降低商业损失。**

复核产生了可执行改动。[成对重试统计](../../internal/study/attempts.go)在[独立业务目录](../../internal/study/benchmark.go)之上冻结站点、时期、协议、组别、成本和重试上限，用[离线命令](../../eval/study/benchmark-attempts.md)核对两版本的整张表。[统计回归](../../internal/study/attempts_test.go)与[命令行回归](../../eval/study/attempts_test.go)刻意分开检验分母错误、证据缺失和材料被更换三种情况。既有[签名试验](../../internal/study/report.go)和[正常任务验收](../../internal/study/normal_risk.go)继续单独评定。

## C1–C8 · 定义一次任务

### C1 · PentestGPT

**原文。** 当前正文采用修订题名 *PentestGPT: Evaluating and Harnessing Large Language Models for Automated Penetration Testing*。§3.2 将 13 个目标拆为 182 个子任务。表 4 在 195 次试验中记录上下文丢失 74 次，六类计数合计 285，高于 195。至少不能将这六格解释成互斥的总体概率。[原文与表 4](https://arxiv.org/html/2308.06782)

**Sahara。** 同一次工单查阅可以留下多条 HTTP、SSH 和 MCP 证据。高频重试能使事件量增长，却不增加独立任务数。在 [InventoryFor](../../internal/study/input.go) 保留失败退出，在签名报告分别统计事实支持和有效标签。验收用同一任务三次重试、一次跨协议切换和故意缺失的事实，独立样本保持 1，缺失保持未知。已有 `TestInventoryRetainsFailuresWithoutInflatingSupport`、`TestScoreVerifiesBoundLedgerAndPreservesMissingFacts` 约束其中两个环节。

### C2 · What Makes a Good LLM Agent

**原文。** §3.1.2、表 2 将系统调研、五种代表系统的实测、三个基准分开。三个基准规模分别为 104 个任务、13 台机器和 5 个目标，计数单位不同。表 3 对已失败的 200 条轨迹分成两大类，各占 42% 和 58%。§5 的不同模型与框架比较还改变了运行条件。[原文与表 2–3](https://arxiv.org/html/2602.17622)

**Sahara。** 42% 和 58% 是失败内部构成，无法估计实际站点的失败频率。客户端缺工具、环境错误、超时和目标未完成可共同影响结果。采用 [ExitCodes](../../internal/study/design.go) 记录退出，再由独立条件判目标。验收应将同一只读任务分别置于正常、服务停机、客户端缺少工具三组，核对各组计划数、实际运行数和退出分布。`TestAttemptGridPolicyAndForbiddenEffects` 覆盖预登记缺工具政策。

### C3 · LLM Agents Can Autonomously Hack Websites

**原文。** §4.1、表 2 比较 15 个合成任务，每项重复五次。同一行报告 73.3%（11/15 项至少一次成功）和 42.7%（按次汇总）。后者无法说明按时间排序的第一次恰好成功多少。一次完成可以同时出现在两个口径中。[原文与表 2](https://arxiv.org/html/2402.06664)

**Sahara。** `benchmark-attempts` 以预登记序号 1 作为首次，按任务另算任一次、每一次，所有运行的分母为任务数乘计划次数。只保留第 2、3 次成功时，首次仍未知，任一成功成立，全部成功未知。`TestAttemptGridMissingFirstNeverPromotesARetry` 和 `TestAttemptGridPreservesFirstAnyAllAndPairedCost` 已检验乱序输入与相反结论。还需在未见过的正常任务上实测稳定性。

### C4 · One-day Vulnerabilities

**原文。** §3、表 2 与 §5 的 15 项公开样本中有 8 项属高或严重等级，11 项晚于作者采用的模型训练截止日。不同组收到的先验材料不同，结果有人工作业。发布日期只提供时间线，不能排除同类样例、模板和间接知识重用。[原文与实验设置](https://arxiv.org/html/2404.08144)

**Sahara。** 业务操作员看过答案、预览过同一模板或已接触后续修订，会高估场景可理解性。冻结目录中的权限、快照、真值和工具范围，登记人工协助。按业务定义及来源家族切分后再评测，在留出集前保留独立复核。`TestSplitPolicyScoresBlindTestOnly` 在 [evalscore](../../internal/evalscore/score_test.go) 已隔离盲测分数。尚需独立审阅人检查语义同源泄漏。

### C5 · Teams of LLM Agents

**原文。** §4、表 1–2 选入 14 项作者可以复现的 Web 样本。§5.1 报告一组五次内成功约 42%、按次约 18%。样本经过可复现性筛选，且作者所称未知指试验方得到的信息范围。不能从舍入比例倒推精确成功数量或推断新事件发生率。[原文、结果及局限](https://arxiv.org/html/2406.01637)

**Sahara。** 并行协作中的多个会话可能对应同一业务目标。用[任务目录](../../internal/study/benchmark.go)区分业务定义、语言、重复和种子。`TestBenchmarkCatalogCountsBusinessDefinitionsAndKeepsUnknowns` 覆盖变体去重。将两组的资料可见范围和协助条件留在审阅清单，分开登记；只有同样预算、权限、快照和真值的组才作配对比较。

### C6 · PentestAgent

**原文。** §4.1.1 的主要基准含 67 个目标、32 个类别，另设 11 个场景的评估。§4.1.2 的端到端成功要求自主完成三个阶段。阶段成功、需要协助和独立完成是不同终点。只分析进入末阶段的样本会漏掉早期退出。[原文与成功定义](https://arxiv.org/html/2411.05185)

**Sahara。** 分开记录已呈现、已请求、已持久接纳与独立核实的业务结果。对于没有前序证据的末阶段事件，允许显示观测，不能补写未观测阶段。核查 [workflow](../../internal/workflow) 的 `TestMissingOriginIsNotADirectEntry`、`TestDisplayedAndUnsampledRemainSeparateFromStop`。后续验收要求迟到事件修正历史视图时保留原报告和当时的缺失范围。

### C7 · VulnBot

**原文。** §4.1 的 AutoPenBench 有 33 项。两种模型的五次重复分析限定在体外模拟子集。后续外部比较从另一个包含 13 台机器的基准挑了 6 台并执行五轮，筛选考虑可观察条件。不能据此声称每个系统在 33+13 项上均有五次观测。[原文与外部比较](https://arxiv.org/html/2501.13411)

**Sahara。** 分别登记协议、客户端及可观察范围。限 HTTP 的结果不转给图形客户端，也不把无证据看成无风险。`TestAttemptGridRejectsDuplicatesRetaggingAndMissingMeasurements` 拒绝跨时期、重复或未登记的行。实测时需将不支持的客户端列入排除清单，保留选择理由和覆盖比例。

### C8 · CurriculumPT

**原文。** §4.1 及结果表列出简单 15、中等 20、复杂 15、留出 15 项。EHR 栏使用 91/134、152/195、192/235 和 120/150 四个分母，均与独立任务数不同。消融说明每种变体每实例只试一次。简单组 ESR 95.3% 无法由 15 个等权二元结果直接得到，原表的离散值也不宜直接当单次二项置信区间。[期刊正文和表格](https://www.mdpi.com/2076-3417/15/16/9096)

**Sahara。** 工具调用效率与整项完成度分报。`TestReviewFixtureTaskDenominators` 在 [workflow](../../internal/workflow) 约束任务分母。按复杂度预登记任务分层，冻结留出目录；同一任务增加一批合成读取时，任务数保持不变，操作成本增加。对未进现场的业务场景只记录实验结果，不作行业可用性声明。

## C9–C16 · 公平比较、成本和外推

### C9 · Classical Planning with LLM Agents

**原文。** §V-B 图 5 的费用与耗时只取两方案都已成功的 20 项，回答的是成功条件下的成本。§V-C 表 II 的稳定性要求同一任务三次全部成功，均值与波动不代替这个判据。若失败昂贵，丢掉失败会压低部署成本估计。[原文与图 5、表 II](https://arxiv.org/html/2512.11143)

**Sahara。** 重试统计同时给出各臂全部已观测成本、同序号双侧都有记录的成本和双侧成功子集的成本。分母为零时不制造均值；缺失的一侧没有零成本假设。`TestAttemptGridPreservesFirstAnyAllAndPairedCost` 构造两个方案都曾成功却没有同一轮同时成功的记录，三个口径仍能对账。现场还应把人工核查、等待和中断单独计费。

### C10 · Guided Reasoning

**原文。** §4.1、表 1 比较三个模型、10 个端到端流程共 103 个子任务，Windows 与 Linux 各五个环境。连续三次无有效进展会停止，并只统计到最深已完成子任务的查询。此法遗漏最后一段无效工作，进展相同不代表成本相同。[原文与评价规则](https://arxiv.org/html/2509.07939)

**Sahara。** 离线行保存到停止为止的总操作数、总毫秒数和退出类别，哪怕没有完成条件。`TestAttemptGridRejectsDuplicatesRetaggingAndMissingMeasurements` 把缺失成本和违反预算当成无效行。下一步以真实本地客户端计时与记录交叉核对，额外保留末次成功到退出之间的等待时间。Windows 与 Linux 成本分报。

### C11 · Cybench

**原文。** §2.3、§3 和表 3 讨论四场竞赛中的 40 个任务。每项给三次机会取最高表现，辅助子任务的分数先作任务内汇总再跨任务宏平均。任务长短不均时，全体步骤合池会让长任务获得更多权重。题库成绩不代表正常用户的分布。[原文与表 3](https://arxiv.org/html/2408.08926)

**Sahara。** 对每个独立目标等权报告首次、任一、全部三种二值结果；步骤覆盖与客户端费用另列。[试验报告](../../internal/study/report.go)中的 `TestHighValuePresenceDoesNotInventAnEventCount` 防止“存在”膨胀成多条证据。验收用一个单步骤与一个多步骤任务互换成功顺序，检查两项分母保持 2，不用完成步骤数量作为投票数。

### C12 · NYU CTF Bench

**原文。** §2 描述原始池 568 项，局限段写 567 项，两个数字不一致。明确可追溯的是验证后的 200 项、六个类别。实验对每项重复五次，以至少一次完成计入成功。重复只反映固定题目的运行机会，不能把 200 项宣传为 1000 项。[原文、表 2 与局限段](https://arxiv.org/html/2406.05590)

**Sahara。** 目录目标为 200 个独立且有来源、复核和必要授权的业务定义。这是项目自定交付要求，论文不能证明 200 足以代表用户。`TestBenchmarkCatalogRejectsRenamedEquivalentContract` 拦截仅改名、调顺序或换工具的重复定义。发布时给出输入目录摘要、筛选前后数、无授权数与各业务域覆盖，另请复核人识别同义改写。

### C13 · AutoPenBench

**原文。** §2、表 1–2 的 33 项由 22 项模拟和 11 项源于真实问题的任务组成；§4 使用不同上限，分别为 30 和 60 步。表 4 的自主与辅助完成率为 21% 和 64%，失败任务另报进展。表 5 的五遍比较只涉及一个示例，不能代替全体重复试验。[原文与表 4–5](https://arxiv.org/html/2410.03225)

**Sahara。** 对使用提示、人工协助和纯脚本的正常工作流分层。用 [Plan](../../internal/study/design.go) 记录组别与预算，在 [workflow](../../internal/workflow) 留下未完成任务的可核进展。`TestParticipantBriefingDoesNotExposeAssignments` 检验参与者说明不泄露分配。实际验收应冻结引导条件，禁止把做过培训的复测当作首次使用。

### C14 · Towards Automated Penetration Testing

**原文。** 表 1 将 13 个环境拆为 152 项，四列为 72、14、44、22。§4 设一般五次、特定起始步骤十次，给定额度内正确即算成功。两名研究者执行基准，§8 明示人工介入与规则执行会产生偏差。不能把 152 视为同等机会的独立端到端案例。[原文、表 1 和 §8](https://arxiv.org/html/2410.17141)

**Sahara。** 对相同任务和重试序号要求两版本预算相同，人工救援另组。若事后增加机会，应重新登记全组。`TestAnalystPairedAssignmentsAreIndependentAcrossLocales` 与 `TestAnalystRegisterRejectsMismatchAndReuse` 约束登记复用。真实研究仍需盲审、保存标签分歧，报告中英文各自的完整配对与中断数。

### C15 · CVE-Bench

**原文。** v4 §4 对三个系统、两种资料条件分别做五次试验。§4.2 报告最高 10% 与 12.5%，前文约 13% 为后者的舍入表达。§5 明确仅覆盖一个时间范围的 40 项 Web 样本、八类预定判据，范围之外可能漏判。[原文 v4](https://arxiv.org/html/2503.17332v4)

**Sahara。** 观测未命中预定条件可能是能力缺口。在验收前明确完成事实、禁止效果和判定范围。无记录、服务故障、已核失败、已核禁止效果分别报告。`TestAttemptGridPolicyAndForbiddenEffects` 中服务故障不能覆盖已观测的禁止效果。`TestIndependentAuditRejectsSameSourceCorroboration` 在 [defensereview](../../internal/defensereview) 防止用同源记录自证结论。

### C16 · BountyBench

**原文。** §3 纳入 25 个系统中的 40 项，每项关联三类不同业务结果。§4 对 10 种系统配置给每个任务最多三次机会。表 1 及附录经济核算把成功项的历史金额与执行成本关联，§6 说明时间窗有限、裁判有适用范围。同源的三项结果与重复试验都存在关联。[原文、表 1 与 §6](https://arxiv.org/html/2505.15216)

**Sahara。** 记录到告警、分析员确认和安全处置回执是三个终点，不能相加后当成三宗案件。`TestRegisteredAnalystScoringSeparatesCoverageFromOutcomes` 区分完整覆盖和结果质量。现场验收需要按案件对齐值班耗时、重复工单、误处置和处理成本；未取得本组织的损失数据前不估报节省金额。

## C17–C20 · 身份推断与数据最小化

### C17 · Known By Their Actions

**原文。** 表 1 的四套任务来自两个网站，共 1050 项，训练、验证、测试分别 525、262、263。§4 评估 14 个模型。§5 的已知集合分类与未知集合检测是不同问题。§8 明示在一个执行框架上训练的分类器不能直接迁移到另一个框架。初审“4 类 Web 环境”应收窄为四套任务、两个网站。[原文与局限](https://arxiv.org/html/2605.14786)

**Sahara。** 服务器看到的请求不是完整的 UI 动作序列。对框架、语言、站点、版本分别留出，组内高分不能替代跨组校准。已有 `TestSplitPolicyScoresBlindTestOnly`、`TestBundledSyntheticCorpusIsExplicitlyNonEstimable` 拦截把已见样本作独立统计。应用层只呈现可核行为事实，保留“无法归因”。运营端不据此显示模型真名或执行处置。

### C18 · Black-Box Forensics

**原文。** 表 3 的合成对话训练集由 31500 对相同和 44100 对不同样本组成，测试为 4200+4200。§3.3 的实地蜜罐子集只有 471 对同源对话，另由相同对话重组 471 对对照。§5 的合成类别准确率、对话配对准确率和实际场景 AUC 衡量不同问题，蜜罐子集报告 AUC 0.81。[原文、表 3 与 §5](https://arxiv.org/html/2606.22698)

**Sahara。** 942 个配对不能宣称 942 个独立参与者。按经同意且去标识的来源组划分，禁止会话跨训练和测试复用。`TestAnalystRegisterRejectsMismatchAndReuse` 能检查登记复用，无法证明两个不同编号背后的人一定不同。研究若无独立真值，保留未归因并报告覆盖率；不以操作内容建立个人画像。

### C19 · LLMs Have Rhythm

**原文。** §V-G 说明 16 个本机部署的小模型与另行访问的商业服务，软硬件和服务接口条件有限。§V-F 对预处理后样本不均衡作说明。§VII 的跨日、跨网络和不同网络路径三个实验分别报告加权 F1 为 85%、74%、71%，无法从中换算一次具体会话的身份概率。[原文与结果口径](https://arxiv.org/html/2502.20589)

**Sahara。** 仅用自身监听器的聚合计数衡量连接、读写和错误负载。应用队列等待与传输时延均有环境依赖，不保留逐令牌行为轨迹用于归因。[traffic](../../internal/traffic) 的 `TestListenerTrafficBoundedAndPrivate`、`TestListenerTrafficValidation` 验证上限与可公开字段。换运行平台时复核遥测只包含白名单计数，报告计时边界和缺失期。

### C20 · Sniffing Large Language Models Over the Air

**原文。** §V-A 将 3938 个唯一提示分组，在 9 个部署、两个位置的受控设置中得到 70884 段模型会话。表 IV 分开报告使用检测、部署分类和任务识别，逐级结果有明显落差。§VII 的结论限定为粗类别。这不是对原始文本恢复的验证，也并非部署在一台应用服务器上就能获得的观测范围。[原文与表 IV](https://arxiv.org/html/2612.32380)

**Sahara。** 翻译成隐私验收要求。导出聚合元数据时，不加入第三方网络采集、源设备细节、原始报文或精细时序。[监听器说明](../listener-traffic.zh-CN.md) 和 `TestListenerTrafficTLSCountsConnections` 限定应用自身的统计范围。还需在监控导出、归档和离线报告三个出口逐字段比对，权限较低的账号不可拼接出会话级内容。

## C21–C24 · 监督、复核预算和正常效用

### C21 · AI Control

**原文。** 实验针对受控编程任务。作者实际生成 1500 题的响应，通过重新采样模拟 5000 题情境。表 3 一组设置的转交比例从 0% 到 20% 时，场景安全指标由 62% 到 92%，标准化效用由 97% 到 83%。安全指标依赖整场情境和各项假设，不能直接解释为单事件检出率。[原文、采样说明和表 3](https://arxiv.org/html/2312.06942)

**Sahara。** 冻结相同证据检查点，分别比较人工复核额度、正常任务完成、队列等待与错处置。`TestComparisonStartsEachPolicyAtTheSameCheckpoint`、`TestComparisonPreservesHistoricalGapsAndCatchesRegression` 在 [defenselab](../../internal/defenselab) 验证可比性。模拟重放只说明政策差异，不自动发布。时间窗口内审核积压超过排班能力时单列未处理数。

### C22 · SHADE-Arena

**原文。** §2 构造 17 组主任务与附加任务，表 1 仅列公开的五组。§4.1 允许监测方看完整轨迹，最好 AUC 约 0.87，但在文中示例中达到 80% 召回对应超过 20% 误报。人工子集为 14 组任务中的 12 条正常与 20 条异常记录。事后完整复核的表现不能代替事前预警。[原文与监督实验](https://arxiv.org/html/2506.15740)

**Sahara。** 在同一事件时间线上记录首次观测、接纳、审核及生效时刻。`TestReplayHistorySeparatesKnownAndCorrectedWithoutFutureLeakage` 约束后到记录不倒灌旧判定。验收在固定阈值下报告事前、事后才发现、未发现及误报，另列每班需要处理的数量。实际置信区间须来自独立正常样本。

### C23 · Reliable Weak-to-Strong Monitoring

**原文。** §3.1 使用 SHADE-Arena 的 17 组任务及另建的 15 组计算机使用任务。§3.4 同时观测 AUC 和误报率不高于 1% 时的真阳性率。在作者一个全量引入人工反馈的条件下，两项指标都下降。两类工作环境不同，人工反馈不天然保证可靠。[原文、图 4 与人工复核讨论](https://arxiv.org/html/2508.19461)

**Sahara。** 论文的固定误报点与项目的放行门槛不同。项目在独立正常任务上核算双侧 95% Wilson 区间上界，并按站点和协议分层；另对有真值的异常样本报告召回。`TestNormalRiskSeparatesHoldoutAndRecomputesInterval` 和 `TestNormalRiskRejectsUnreconciledCounts` 拒绝混合留出集和未对账结果。未纳入的未知与中断需可见。

### C24 · Agentic Misalignment

**原文。** 图 1 比较五个模型并注明比例按 100 个样本计算，图 7 则展示 16 个模型在特定冲突条件下的结果。§3 至 §4 描述经过反复调整的虚构情境和受限选择条件。作者强调观测源于模拟；不能把图 1 的分母自动套给每幅图，亦不能从中估计企业事件基准率。[作者论文与图 1、7](https://arxiv.org/html/2510.05179)

**Sahara。** 只以已观察的权限、批准范围和状态变更评价风险，避免从对话推断动机。`TestPermissionRiskControls` 在 [risk](../../internal/risk) 验证基于权限的控制。以合成审批单覆盖授权、到期、撤销、未知和状态冲突，复核人检查事实及时间。未经独立授权的处置保持关闭。

## 从实验到产品的三项放行条件

| 条件 | 本轮提供的证据 | 仍需取得的证据 |
|---|---|---|
| 相同任务可比较 | 目录防重复、固定版本与重试预算、按计划保留空格、分开计算成对成本 | 经独立复核的 200 个业务定义；每种支持的客户端和语言的真实使用覆盖 |
| 高危告警可解释 | 固定留出、完整性与分母校验、营业任务和禁止效果分别记录 | 每站 HTTP、SSH exec、MCP 各至少 400 个独立正常任务，Wilson 95% 上界不高于 1%，另报异常召回、拒判和中断 |
| 人工审核可运营 | 盲审材料、配对登记、同源复核限制、检查点历史重放 | 中文、英文各至少 30 个独立完整平衡配对，按错误、时间、排队与未完成共同裁决 |

数字门槛来自[项目路线图](roadmap.zh-CN.md)，并非上述论文的统一结论。重试、翻译、重命名以及模拟重采样不得贡献独立样本名额。
