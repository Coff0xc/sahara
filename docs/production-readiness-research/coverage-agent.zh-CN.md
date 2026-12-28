# AI Agent 安全能力核对

以下八项按站点调查、正常任务评测和控制器签收三个使用场景核对当前源码。编号对应[工程路线图](roadmap.zh-CN.md)。测试名仅定位可复验的入口，当前快照尚需独立人员、任务与设备的效果验收。演练、重复样例和同一参与者的多次尝试不得充当独立现场真值。

## 2 AI Agent 安全能力

| 功能 | 判定 | 现有能力 | 操作与源码 | 验证用例 | 缺口与下一步 | 路线图 |
| --- | --- | --- | --- | --- | --- | --- |
| Agent 行为识别 | 部分实现 | 会话评估按事件顺序展示支持信号、已验证的回执及缺失历史，可回查解释所依赖的记录。 | [能力评审](../agent-capability-assessment.zh-CN.md)、[评估](../../internal/investigation/assessment.go) | `TestAssessmentSeparatesObservedBehaviorFromAttribution`、`TestAssessmentRejectsUnverifiedReceiptAndHandlesMissingHistory` | 同一任务可以由人工、脚本或模型完成。固定未见任务和程序版本，盲测各执行方式的信号命中、误判与缺失。 | P2-04、P2-02 |
| 人类、脚本与 Agent 分类 | 仅限试验 | `study-baseline` 以同意的正常任务汇总区分人工、人机协同、模型代理与脚本，分别统计拒判、单一判断、正确数和多数类对照。 | [登记和计分](../behavior-study.zh-CN.md)、[分类](../../internal/study/behavior_predict.go) | `TestBehaviorReporting`、`TestBehaviorHeldOut` | 暂无真实人群的独立校准。按参与者与任务分离训练、校准和测试，冻结预测后核对真值。样例分数不得用作产品准确率。 | P2-04 |
| 模型家族识别 | 仅限试验 | 离线基线支持三个匿名家族及未见类别。独立评测工具复核标签映射、盲测分派与开放集输出。 | [匿名基线](../behavior-study.zh-CN.md)、[独立评测](../../eval/study/attribution.md)、[计分](../../internal/study/attribution.go) | `TestAttributionFrozenBlindPacket`、`TestAttributionRejectsSplitLeakageAndAliasing` | 未建立真实厂商识别能力。应保留未见家族并在多种框架下交叉验证，分别报告未见误指派、已知拒判与标签未决。 | P2-04 |
| Agent 运行框架识别 | 仅限试验 | 框架试验使用两个匿名代号。另有独立真值框架可区分未见组合、拒绝判断和未知类别。 | [试验口径](../../eval/study/attribution.md)、[候选计分](../../internal/study/behavior_score.go) | `TestAttributionUnknownCombinationAndNoDecision`、`TestAttributionConditionalIntervalsWithheld` | 不能由任务速度直接归因。交叉更换模型、框架和设备，整组留出新组合与新框架，检查是否仍优于同一分母的简单对照。 | P2-04 |
| 行为风险评估 | 部分实现 | 权限规则区分中心确认的拒绝写入、需复核的线索和普通观察，保留规则版本及事件依据。正常任务可另行复算高危误报。 | [正常任务](../../eval/study/normal-risk.md)、[风险规则](../../internal/risk/risk.go) | `TestPermissionRiskControls`、`TestNormalRiskSeparatesHoldoutAndRecomputesInterval` | 每个站点的 HTTP、SSH exec 和 MCP 各需至少 400 个独立正常任务，逐组核对高危误报的 95% Wilson 上界是否不高于 1%。该标准只评风险。 | P2-04 |
| Agent 安全事件归类 | 部分实现 | 可分开查阅权限结果、会话支持记录和有限的 ATT&CK® 对照。保留未归类与复核依据。 | [技术复核](../technique-review.zh-CN.md)、[事件映射](../../internal/model/techniques.go)、[案件规则](../../internal/casework/advisory_review.go) | `TestExactAdvisoryInventoryPositiveBenignAndUnclassified`、`TestTechniqueReviewCountsAndRetention` | 多套规则尚未形成完整的 Agent 事件分类标准。需冻结分类版本、允许多重标签和未知类，由独立复核人对同批正常与异常样本核对一致性。 | P2-04、P1-06 |
| AI 辅助事件调查 | 部分实现 | `advise` 对事先批准的选项排序，仅允许本机模型入口，无法使用模型时回到确定性顺序。案件建议可按原历史复核。 | [本地建议](../operator-advice.md)、[排序](../../internal/llm/advice.go)、[复核记录](../../internal/casework/advisory_review.go) | `TestAdviceKeepsReferencesLocalAndValidatesProviderOrder`、`TestAdviceFallsBackForUnusableProviderResponse`、`TestCaseAdvisoryReevaluationPreservesHistoryAndRetraction` | 排序未证明缩短调查。中英文各至少 30 个独立且顺序平衡的配对，同时衡量误结论、未知、耗时、查询数与中断，不自动采取处置。 | P2-05、P2-03 |
| Agent 安全评测 | 部分实现 | 独立试验工具可登记、签收、封存并复算配对结果、签名事件链及场景摘要。 | [边界试验](../agent-boundary-trials.zh-CN.md)、[试验服务](../../internal/trial/controller.go)、[报告校验](../../internal/trialreport/report.go) | `TestSelfTestProducesVerifiablePairedFixture`、`TestTrialVerifierChecksSignedEventChainAfterReportSignature`、`TestVerifyReportRecomputesTheScenarioSnapshotDigest` | 还需独立运行环境、未见任务和外部监督。分别记录采集、签收、缺失、两组结果及正常任务效用，检查未完成试次是否被漏算。 | P2-02、P2-03 |
