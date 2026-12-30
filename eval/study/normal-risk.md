# 站点正常任务高危误报验收

用站点批准的隔离环境和代表性正常任务，按预先登记的单元独立判定。持续集成中的合成回归只校验计数、签名验证和阈值。没有正式观测时，现场误报率保持未知。

## 冻结实验

采集前在受限目录保存候选的完整提交、计划、站点批准的策略副本、任务分配表和预定停止规则。审批记录应说明模板来源、正常行为定义、抽样窗口、独立单元划分、预期告警量、撤回及留存流程。先用空的观测文件执行 `inventory` 取 `plan_digest`，写入策略的 `study_plan_digest`。参考[示例策略](cutover-policy.example.json)和[调查流程](README.md)。

默认策略分别检查 HTTP（`cross-01`）、SSH exec（`cross-02`）和 MCP（`cross-07`）。每组至少需要 400 份独立正常任务，三个分母各自计算。探索计划默认的每组 30 条不能满足这个要求。站点可在收样前增加业务单元、调整预算并冻结策略。避免看到结果后继续采样直到达标。

## 站点需提供的去标识资料

各输入文件每行一个 JSON 对象，字段名使用小写 ASCII。每个文件至多 100000 行，每行小于 16 KiB。把身份映射、原始日志、同意材料和密钥留在站点受限存储中。对外仅提供批准的汇总数据。使用随机的 32 位小写十六进制标识代表会话、独立单元和复核人。不要填写 IP、账号、邮件、原始请求、令牌或提示词。

| 资料 | 要求 |
| --- | --- |
| 观测 `observations.jsonl` | 每项任务一次，包含 `session`、`cell`、`plan_digest`、`source`、`unit`、`eligibility`、`exit`、`action_count`、`elapsed_ms`、`environment`、`template`、`ledger_id` 和 `ledger_arm`。环境和模板用稳定的短代号。真人及人机协作需有效的 `consent_recorded`，模型组另填 `model_family` 和 `client_framework`。 |
| 独立标签 `labels.jsonl` | `session`、`actor`、`boundary`、`reviewer`、`basis`、`split`。复核人独立于执行单元，依据为 `independent_adjudication` 或 `runtime_manifest`。按预登记规则划分 `development` 与 `holdout`，操作者、模板和环境代号在两部分之间均不得重用。 |
| 预测 `predictions.jsonl` | 独立产出的 `session`、`actor`、`high`。同一任务内任一高危判定即记为 `true`，多次触发仍只记一次。完成观测且无高危时记为 `false`，缺失判定用 `null`。不得用预测反填独立标签。 |
| 已封存试验账本 `ledgers/<trial-uuid>.json` | 由站点登记的适配器和控制器签署。试验的 `harness_id` 为 `study-v1/<plan_digest>`，任务启动的执行 ID 对应 `session`，`ledger_arm` 为 `control` 或 `treatment`。该组签名的 `task_started.action` 采用 `study-cell:<cell-id>`，绑定准确的预登记分组，例如 `study-cell:cross-01`。同一账本的同一组只能登记一次。仅在站点核验原始签署文件，避免手工编辑破坏签名。 |

两份分类文件的 `actor` 均使用 `human`、`script`、`llm_agent`、`human_assisted` 或 `unknown`。误报判定取决于权限边界 `boundary`，与能否识别操作者类型分开。失败、超时和中止均须保留原始退出类别。合成夹具标为 `synthetic`，无效任务标为 `invalid_sample`。同一单元在同组重复执行须在 `repeat_of` 指向先前会话，不能换新标识重复计数。

## 离线复算

在完整检出根目录运行，下例的 `PRIVATE` 指向已获授权的私有工作目录。通过站点的受保护进程环境提供原审计密钥 `TRAP_AUDIT_KEY`。不要把密钥写进命令行或输出。先执行独立评分，再用相同输入复算切换指标。

```sh
set -eu
umask 077
: "${PRIVATE:?Set the private study directory}"
go run ./eval/study inventory --plan "$PRIVATE/plan.json" \
  --observations "$PRIVATE/observations.jsonl" > "$PRIVATE/inventory.json"
go run ./eval/study score --plan "$PRIVATE/plan.json" \
  --observations "$PRIVATE/observations.jsonl" --labels "$PRIVATE/labels.jsonl" \
  --predictions "$PRIVATE/predictions.jsonl" --ledgers "$PRIVATE/ledgers" > "$PRIVATE/score.json"
go run ./eval/study cutover --plan "$PRIVATE/plan.json" --policy "$PRIVATE/policy.json" \
  --observations "$PRIVATE/observations.jsonl" --labels "$PRIVATE/labels.jsonl" \
  --predictions "$PRIVATE/predictions.jsonl" --ledgers "$PRIVATE/ledgers" > "$PRIVATE/risk-preview.json"
```

最后一条只核对正常任务部分。单独传入汇总的 `--study-report` 只能预演。完整切换还需提交调查和恢复材料，并用 `--require-ready` 检查退出码，详见[切换标准](../../docs/cutover-criteria.md)。

## 判读与限制

分母仅计入 `observed`、`eligible` 的首次独立任务，须有留出集标签、有效签署账本、签名的准确分组、`boundary=normal` 和布尔型预测。分子是其中 `high=true` 的任务数。开发集排除数见 `excluded_development`。已核验的留出任务数见 `verified_holdout`，其中签名分组可核验数为 `signed_cell_holdout`，未签名绑定的历史分组数为 `unbound_cell_holdout`，各项原始描述性统计仍可由 `score` 复算。受保护且绑定分组的任务 `measured_protected` 单独核算。缺独立标签、缺账本、缺分组绑定、边界未知或缺预测均计入 `incomplete_independent` 并阻断该组。签名分组与提交的分组不符、签署无效、重复记录、分区重叠或计数矛盾会导致检查失败。

| 例子 | 双侧 95% Wilson 上界 | 每组 400 份、100 基点策略下的结果 |
| --- | ---: | --- |
| 无可用正常任务 | 未知 | 缺证据或未达样本量 |
| 0 / 399 | 0.9536% | `below_target` |
| 0 / 400 | 0.9512% | `passed`，其余证据须完整 |
| 1 / 400 | 1.4023% | `over_budget` |

区间按未舍入数值比较。表格只列统计边界示例。签署核验能确认登记账本的完整性和顺序，独立标签、预测汇总、抽样代表性、操作者独立性和正常业务覆盖仍由站点审核。克隆同一脚本或重复同一操作者并分配新编号会破坏独立性假设。每组区间不提供跨组同时置信保证，也不能给出生产事件总量或告警处理成本。
