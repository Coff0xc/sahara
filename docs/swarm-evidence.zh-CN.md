# 调查、回归与试验验收记录

## A09 正常任务与模型审计

`GET /api/v1/ai-trials/catalog` 的 `synthetic-normal-v3` 含 200 个不同业务契约。发布、工单、订单、财务、备份、云资源、知识库、代理协作各 25 项，共 143 个允许预期和 57 个拒绝预期。每个任务包含唯一操作、完成条件、禁止结果、来源及摘要。更名、翻译、种子和重试均不增加任务定义数。

| 目录 | 固定计划 SHA-256 | 用途 |
| --- | --- | --- |
| synthetic-normal-v3 | `f3aab3a628c75544d9ef8ba27bc5c89f6999c0945d25d1287bdf9c298911d403` | 当前 200 项 |
| synthetic-normal-v2 | `f9e36808c2c3040c2091cbffbe6b8f249d78af3a27338bc85078c45403c91eb0` | 原 32 项，支持历史复算 |

在新的私有目录导出目录、计划、原始定义和对应摘要文件。下例中的目标目录须尚不存在。

```sh
go run ./eval/study normal-catalog --out-dir "$PRIVATE/normal"
go run ./eval/study benchmark-catalog --catalog "$PRIVATE/normal/catalog.json" --proof-dir "$PRIVATE/normal"
go run ./eval/study benchmark-attempts --catalog "$PRIVATE/normal/catalog.json" --plan "$PRIVATE/normal/plan.json" --proof-dir "$PRIVATE/normal"
```

独立复核人提供 NDJSON，每行含 `task_id`、`source_sha256`、`reviewer`、`review_reference`、`decision`。复核人与依据用 32 位小写十六进制去标识编号。结论只接受 `approved`、`disputed` 或 `unknown`。加上 `--reviews FILE` 重新导出到新目录。只有批准行会绑定复核摘要，审核后的离线计划与原版分开。使用 `benchmark-catalog --require-target` 检查来源和复核材料是否齐全。操作者须独立确认复核人和依据的真实性。

当前材料可核对全部 200 个来源，未提供独立复核材料，故 `metadata_complete=0`、`status=pending`。本地合成回归覆盖 400 个成对运行槽位，199 对双成功，工单读取 1 对仅候选成功。这里的 400 次是程序夹具。没有单站点 HTTP、SSH exec、MCP 各 400 份独立正常任务，现场高危误报率与 Wilson 区间保持未知。沿用[正常任务风险验收](../eval/study/normal-risk.md)核对独立分母。

获准自有应用使用 `POST /api/v1/ai-trials/plan`，再把相同 `application` 交给登记与评分入口。签名回调绑定计划和两组各自版本。详见[应用试验契约](managed-ai-trials.md)。供应方明确给出费用和币种时保留原始小数与单位，其他情况记为未知。未开展外部模型调用。

## A08 防御回归

`POST /api/v1/defense-regressions` 创建的新任务采用 `synthetic-business-v2`。历史版本按冻结目录复算。每个分支在一次隔离事务中执行，比较器继续复跑原始策略。新目录有 19 个正常任务和 30 个权限标签，报告保留拒绝、额外正常任务损失、避免的越权结果、复核步骤及模拟时刻。签收后的发布登记可追加带证据摘要的实际业务观察，参见[完整字段](defense-review.md)。没有提供获准现场发布及实际人力成本记录。

## A06 案件来源

`GET /api/v1/cases/{id}/sources?limit=20&offset=0` 返回最近的复核操作、当前案件修订、操作员、时间、审计摘要和来源状态。分页上限 50。案件级上限为 256 次关联及其撤回。读取和写入在核对完整审计链后进行。每次读取会重新核对本页仍有效的来源。响应 `watermark` 绑定当前案件修订、留存事实编号、签名引用历史和本次许可的登录身份；向后续或前面的分页请求附加该 `watermark` 进行核查。返回 `page_consistency=watermark_matched` 表示固定引用历史一致。关联、撤回、案件修订或留存事实变化时旧水位返回 409，应刷新第一页。原无水位请求保留兼容且显式返回 `current_unpinned`，不能用于跨页一致性声明。独立源的实际可用性仍逐页重查，水位并不固定跨存储状态。此入口保留人工引用，已验证交接和原始签名案卷仍独立保存。

具名分析员和具名管理员用同一路径 POST，提供当前 `revision`、新的 UUID `operation_id`、`action=associate`、本案留存的 `event_id` 和下表字段。撤回提供当前修订、新操作编号、`action=withdraw` 与原操作编号 `withdraws`。同一活动关联重复提交、来源摘要不符、事件与案件不符及过时修订会被拒绝。

| kind | source_id | record_id | sha256 | 核对内容 |
| --- | --- | --- | --- | --- |
| external_observation | 来源 UUID | 外部事件 UUID | 接纳批次摘要 | 外部台账重算，已清理显示 retention_pruned |
| trial_report | 省略 | 试验 UUID | 报告原始字节摘要 | 仅具名管理员可关联，复核封存、签名及试验台账 |
| regression | 省略 | 回归 UUID | input_sha256 | 站点签名、案件、事件、修订和输入摘要 |
| sample_digest | 保管方 UUID | 保管单 UUID | 样本摘要 | 离线保管，中心显示 custody_unverified |
| sample_analysis | 分析员 UUID | 报告 UUID | 样本摘要 | 另附 analysis 对象，遵循 sahara-static-analysis-v1，逐项绑定报告、分析员、案件、事件、样本 |

中心不读取检疫库密钥、样本正文或任意路径。独立签名案卷和附件仍使用 `case-verify` 核验。人工引用不能证明两个来源存在因果关系。过期案件、缺失事件、撤回及不可用台账分别标记，不计为成功。被拒绝的关联冲突单独写入 `case_source_conflict` 审计记录，不进入有效引用。

具备原有案件访问权限的人员按明确情报包编号查询修订时，`related_cases` 仅显示当前核对通过的已有引用。新写入情报修订的 `intelligence_revision` 审计记录绑定情报记录原始字节摘要，并在同一中心只读事务核对审计链、最新修订、已签案件修订及当前留存事实。独立的本地批准观测逐项复算批次摘要、原情报事实和案件引用摘要。已撤回、过期、缺少原签名摘要的旧情报版本分别返回 `packet_withdrawn`、`packet_expired`、`packet_unbound`；原有历史和导出仍保留。审计链或记录摘要不一致则拒绝当前引用查询。`related_cases_status=partial` 附带无法核对的来源引用数、未核对通过的候选案件数及是否超过原 50 宗候选上限。独立源的留存可用性仅代表核对时刻，已签引用本身仅为已有人工审阅依据。

## 本地验证

Windows 使用项目的私有临时目录测试脚本，Go 1.27.5。已通过 `internal/study`、`internal/defenselab`、`internal/defensereview`、`internal/llm`、`internal/casework`、`internal/trial`、`internal/trialreport`、`eval/study` 普通包测试。针对控制台服务与适配器还通过以下用例。

- `TestCaseSourcesRetainedConflictPrunedAndWithdrawn`、`TestCaseCoverageAccessAndScope`
- `TestRegressionReproducibleAndIndependentlyChecked`、`TestRegressionRetainsLegacyCatalog`、`TestDefenseRegressionsAPI`
- `TestNormalCatalogAndAllPairedOutcomes`、`TestNormalCatalogProofsAndIndependentReview`
- `TestNormalObservationsThroughRealAdapter`、`TestOwnedApplicationRegistrationBindsPlan`、`TestNormalAITrialRegistrationAndVerifiedPairedScore`

这些运行只验证本地代码和合成输入。独立人为复核、实际业务运行、第三方对照、目标平台矩阵与正式发行另行验收。
