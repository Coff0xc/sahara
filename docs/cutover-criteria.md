# 误报与恢复验收 / False-positive and recovery acceptance

本轮状态为试点。已提供可执行的预算和复验入口。当前没有代表性站点正常任务样本，也没有知情同意的中英文真人盲测样本。正常任务误报率保持未知，`en` 和 `zh-CN` 配对样本各为 0。

The current status is pilot. The budget and checks are executable. There are no representative benign-task samples from a deployment site and no consented English or Simplified Chinese blind-review pairs. The benign false-positive rate is unknown and both analyst pair counts are zero.

## 正常任务预算 / Benign-task budget

示例策略对 HTTP、SSH exec 和 MCP 的注册单元分别设定高危误报的 1% 上限。每个单元至少需要 400 条独立正常任务，且双侧 95% Wilson 区间上界不超过 1%。0/400 的上界约为 0.95%。任一任务触发至少一次高危时计为一次误报。留出、独立标签、签名账本、重复单元和缺失预测沿用现有 `study score` 规则。任务组之间不合并分母。缺失标签、未验证账本或缺失分级会阻断该组的判定。该预算相当于每千条正常任务至多 10 条高危误报的目标，告警队列仍需在站点验证。

The example applies a 1% high-severity false-positive budget independently to the registered HTTP, SSH exec and MCP cells. Each cell needs at least 400 independent benign tasks, with the upper bound of a two-sided 95% Wilson interval at most 1%. Count a task once if it receives any high-risk classification. Reuse the study scorer's independently labeled, verified holdout results. Review exclusions and keep repeated trials out of the denominator. Before enrollment, register the enterprise's required workflows, locales, environment, candidate SHA and alert workload. Freeze the sample size, selection rules, cell list, limits and plan digest in restricted storage before inspecting outcomes. Sign-off includes representativeness and the investigator findings.

示例预算是隔离试点的起始目标。站点负责人应在采集前批准覆盖范围、各组样本量、允许的告警负荷和恢复目标。双语调查复核要求每种语言至少 30 个独立完成配对，并由独立人员复核错误、用时及取证次数。合成演练数据不计入真人样本。

The analyst coverage target is 30 complete independent pairs in each language. Review errors, time and evidence checks against the same case pool using the existing blind-review procedure. Keep consent, individual responses, study evidence and approvals private. A pair count is a coverage check and requires separate review of the findings.

## 恢复目标与测量 / Recovery objectives and measurement

| 演练 / Drill | 示例 RTO / Example RTO | 示例 RPO 和完整性 / Example RPO and integrity |
| --- | ---: | --- |
| `collector_replay` | 60 s | 已持久入队和此前已确认的记录缺失均为 0，重复新增为 0 / Zero missing durable or acknowledged records and zero duplicate rows. |
| `hub_restore` | 15 min | 使用至多 5 分钟前的已校验检查点，已确认记录缺失预算为 0 / Verified checkpoint at most five minutes old and zero missing acknowledged records. |
| `version_rollback` | 15 min | 使用至多 5 分钟前的配套版本检查点，已确认记录缺失预算为 0 / Matching-version checkpoint at most five minutes old and zero missing acknowledged records. |

RTO 从首次中断或计划停写开始，到服务恢复、通过审计及必要证据验证、队列对账并成功确认新请求为止。中心故障恢复和版本回退的时间 RPO 以中断或停写时刻减去已验证检查点的采集时刻。若检查点之前或已持久入队的记录缺失，验收失败。检查点之后已确认但未恢复的数量另与预算比较。容量拒收和实时交互降级记录在案，超出队列预算的输入需要人工复核。

Use monotonic elapsed time for the RTO and synchronized UTC for checkpoints across hosts. Record both the verified checkpoint age at the failure boundary and the count of previously acknowledged records absent after reconciliation. The durable loss count covers the checkpoint inventory and retained node queues. Resume only after checking dedicated state, matching keys and versions, audit and applicable evidence, original node authentication, backlog reconciliation and a new acknowledgement. Cancel cutover on missing measurements, integrity failures, lag beyond the approved limit or excess acknowledged loss. Preserve post-cutover state and compare against the site runbook before restoring another matching checkpoint.

对单机和拆分部署分别登记验收。拆分拓扑逐节点覆盖，使用目标站点的存储、网络、凭据代次和告警接收端。记录断线时长、各队列的起始与最终深度、拒收、实时退化及持续写入负荷。30 对真人配对和站点恢复数据均需由实际流程取得。隔离 CI 演练只标为 `lab`。

For each site, use the budget for its own `single` or `split` topology. Exercise every enabled role in that topology. The laboratory reports cover a single collector's durable replay, two-node hub restore and cross-schema rollback. A checkpoint-only control demonstrates the post-checkpoint gap. The protected hub drill recovers from the second volume. The schema 15 drill restores a projection of the verified final snapshot. Each drill reconciles previously acknowledged IDs and rejects any missing or duplicate rows. The results apply to the tested failure boundaries only. A deployment needs its own exercise with independent storage, a coordinated freeze for planned rollback and separate acceptance for optional services.

## 执行 / Run the check

从完整检出运行。将批准的部署策略、数据清单和结果保存在私有工作目录。`study inventory` 可输出冻结时需要写入策略的 `study_plan_digest`。报告将计划绑定候选提交与环境。恢复输入中的 `source` 只能由负责人按实际来源选择。

Run from a full checkout. Keep the inputs and site approval record in private storage. Set `study_plan_digest` on the approved copy of the policy using the `plan_digest` from `study inventory` before collection. Use `study score` to produce the aggregate from the matching plan and signed ledgers.

```sh
go run ./eval/study cutover --plan "$PRIVATE_PLAN" --policy "$APPROVED_POLICY" \
  --study-report "$PRIVATE_STUDY_REPORT" --recovery "$SITE_RECOVERY_EVIDENCE" \
  --analyst-responses "$PRIVATE_ANALYST_RESPONSES" --require-ready
```

恢复文件顶层字段为 `version`（1）、`build`（候选 SHA）、`environment`、`topology`、`source`（`site` 或 `lab`）和 `runs`。`runs` 以表中的场景为键，每条记录包含 `rto_ms`、`checkpoint_age_ms`、`lost_acknowledged`、`lost_durable`、`duplicate_rows` 和 `verified`。TCP 重连队列模式无快照，`checkpoint_age_ms` 使用 `null`。缺失证据可省略整项，缺失字段不得补 0。`verified` 只有在上述校验和对账已经完成时才能为真。

Use the [example policy](../eval/study/cutover-policy.example.json) to start. Omit unavailable inputs when generating a pilot report. `--require-ready` returns a failing exit code while a criterion is outstanding. The JSON reports counts, intervals and the budget outcome for each declared cell and each recovery scenario. `criteria_met` records evidence against the configured limits and requires an operator decision before release. Analyst, study and recovery inputs remain operator-verified records. The checker does not contact a site or publish anything.

Actions runs the three lab exercises and publishes the sanitized `cutover-result.json` with the recovery drill artifact. Reuse the commands from the workflow for local rehearsal. Record deployment-specific availability, rollback ownership and the approved release decision in the [production acceptance runbook](production-acceptance.md).
