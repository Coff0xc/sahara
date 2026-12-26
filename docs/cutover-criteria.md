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

在完整检出中复核。先用[示例策略](../eval/study/cutover-policy.example.json)制作站点私有副本。用完整候选提交和实际站点代号生成计划，`environment` 必须与现场清单的 `site` 一致。在收集前由独立负责人批准预算，固定下列三个字段。

| 策略字段 | 来源 |
| --- | --- |
| `study_plan_digest` | `study inventory` 对该计划报告的 `plan_digest` |
| `binary_sha256` | 已核验发布清单中实际部署的候选二进制摘要 |
| `analyst_allocation_sha256` | 该候选原始 `allocation.csv` 字节的 SHA-256 |

按[现场核验](../eval/recovery/site.md)、[双语登记](../eval/study/analyst-registration.md)和[正常任务复算](../eval/study/normal-risk.md)收集材料。使用受保护的站点环境提供 `TRAP_AUDIT_KEY`，不得将密钥、实名同意记录或生产数据库上传到 CI。现场文件使用内嵌核验脚本和本机 Python 3.12 复算。预先批准的摘要文件保存在现场证据目录之外，也可使用 `--site-review-key` 和独立核实的审核人公钥代替 `--site-pins`。签名模式需安装锁定的 cryptography 依赖。

Before enrollment, pin the plan digest, release binary digest and exact allocation CSV digest in the approved policy. Use the same site alias and full candidate revision across the inputs. Keep the study records and site approvals private. Supply the audit key through the protected site environment. The embedded verifier checks all three field exercises using Python 3.12. Trust either independent manifest digests or a separately approved review public key.

```sh
go run ./eval/study cutover --plan "$PRIVATE/plan.json" --policy "$PRIVATE/policy.json" \
  --observations "$PRIVATE/observations.jsonl" --labels "$PRIVATE/labels.jsonl" \
  --predictions "$PRIVATE/predictions.jsonl" --ledgers "$PRIVATE/ledgers" \
  --site-root "$PRIVATE/site" --site-pins "$APPROVED_PINS" \
  --recovery "$PRIVATE/site-recovery.json" --analyst-allocation "$PRIVATE/allocation.csv" \
  --analyst-consent "$PRIVATE/consent.csv" --analyst-responses "$PRIVATE/responses.jsonl" \
  --require-ready
```

`--study-report` 仅供汇总预演，不能与四项原始输入混用。复算时保留现场三项的 `field_status`、恢复数据的 `recovery_source`、误报原始复算标志及登记覆盖数。缺样本、未冻结策略、待核验材料或实验室恢复记录均维持 `pilot`。现场证据校验失败即返回非零。通过标准也仍需现场人员审核代表性、调查结论和仅副本掉线等独立演练。

Aggregated `--study-report` input is preview-only. A production decision requires recomputation from the four raw inputs, confirmed enrollment, approved field records and site recovery readings. Keep the separate replica-only outage drill and human sign-off in the site runbook.

恢复文件顶层字段为 `version`（1）、`build`（候选 SHA）、`environment`、`topology`、`source`（`site` 或 `lab`）和 `runs`。`runs` 以表中的场景为键，每条记录包含 `rto_ms`、`checkpoint_age_ms`、`lost_acknowledged`、`lost_durable`、`duplicate_rows` 和 `verified`。TCP 重连队列模式无快照，`checkpoint_age_ms` 使用 `null`。缺失证据可省略整项，缺失字段不得补 0。`verified` 只有在上述校验和对账已经完成时才能为真。

Use the [example policy](../eval/study/cutover-policy.example.json) to start. Omit unavailable inputs when generating a pilot report. `--require-ready` returns a failing exit code while a criterion is outstanding. The JSON reports counts, intervals and the budget outcome for each declared cell and each recovery scenario. `criteria_met` records evidence against the configured limits and requires an operator decision before release. Analyst, study and recovery inputs remain operator-verified records. The checker does not contact a site or publish anything.

Actions runs the three lab exercises and publishes the sanitized `cutover-result.json` with the recovery drill artifact. Reuse the commands from the workflow for local rehearsal. Record deployment-specific availability, rollback ownership and the approved release decision in the [production acceptance runbook](production-acceptance.md).
