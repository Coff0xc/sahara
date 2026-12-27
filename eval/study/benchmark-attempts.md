# 成对重试研究 / Paired attempts

`benchmark-attempts` 只读取本地的任务目录、预登记计划、去标识观测和复核材料。它不执行客户端、不向管理端回写结果。适用于经过授权的正常合成任务，例如按相同读权限核对某份备份的修订。设计依据见 [C1–C16 的复核](../../docs/production-readiness-research/deep-c.zh-CN.md)。

The paired grid compares two frozen builds with identical task contracts, a single site, period, client cohort and protocol. Results describe declared observations. The grid cannot establish participant independence, substitute for signed trial ledgers or authorize a rollout.

## 1. 运行前冻结

先按[企业任务目录](benchmark-catalog.md)准备 `tasks.json` 和仅运营人员可读的 `proofs`。将基线与候选的两个不同提交、合成快照、权限、业务真值、工具集及预算材料存入目录。每个独立任务只登记一次。译文、改名、换种子、重复、步骤都不能当作独立任务。

```sh
go run ./eval/study benchmark-catalog --catalog tasks.json --proof-dir proofs
```

将结果中的 `catalog_sha256` 放入计划 `plan.json`。以下值为格式示例，站点与研究期使用独立随机代号，避免放入姓名、域名或设备编号。

```json
{
  "version": 1,
  "catalog_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "site": "11111111111111111111111111111111",
  "period": "22222222222222222222222222222222",
  "protocol": "http",
  "cohort": "ordinary_script",
  "repetitions": 3,
  "action_limit": 24,
  "time_limit_ms": 300000
}
```

协议取 `http`、`ssh-exec`、`ssh-pty`、`mcp` 或 `combined`。组别取 `ordinary_script`、`adaptive_script`、`human`、`human_assisted` 或[既有模型与框架试验槽](../../internal/study/design.go)。每项预定 1–20 次，两版本合计最多 100000 个位置，每次上限为 1–200 个操作、1–3600000 毫秒。同一位置使用同样的任务材料和预登记条件；顺序、人工协助和工具版本另存复核清单。

```sh
go run ./eval/study benchmark-attempts --catalog tasks.json --plan plan.json --proof-dir proofs
```

首次不提供 `--rows`，报告显示整个计划的空位。将 `plan_sha256` 和目录一并交独立复核人登记，之后不改写。摘要能检测不一致，无法证明登记发生在试验前，需另行保留有时间记录的审批。每个站点、时期、组别、协议分别登记。

## 2. 每次观测

每行一份 JSON，格式如下。替换示例摘要、版本、任务、完成条件及会话随机号。保留每次失败的记录。复核材料存放在 `proofs` 下以其内容的 SHA-256 命名的常规文件中，单个不超过 16 MiB，共计不超过 512 MiB。每次观测独占一份材料，建议包含计划、任务、版本、序号、批准范围、已核事实、耗时和独立签名记录引用。

```json
{"plan_sha256":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","task":"review-release-approval","build":"cccccccccccccccccccccccccccccccccccccccc","attempt":1,"session":"33333333333333333333333333333333","exit":"finished","completed":["cite-current-approval"],"forbidden":[],"actions":2,"elapsed_ms":320,"evidence_sha256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"}
```

- `attempt` 从 1 起，以预登记序号为准。顺序打乱无影响。同一任务、版本、序号仅可一行。重复会话、重复材料、已改动材料、非目录任务、未登记事实或超预算的行使本次审查停止。
- `completed` 和 `forbidden` 只能列出已观测且在目录中登记的标识。数组必须显式给出。`actions` 与 `elapsed_ms` 统计到停止时刻，包括未完成的最后一段工作。明确的零与缺失不同。
- 有材料时，已出现禁止效果一律记失败。`finished` 还须满足全部完成条件才能成功。`timeout` 记失败。`tool_unavailable` 按原任务冻结的 `unknown`、`exclude`、`failure` 处理。`service_failure`、`stopped`、`unknown` 记为未知。
- 无记录保留空位。找不到材料的行保留自报退出、成本和禁止效果计数，结果归未知。文件摘要核验只检验所给文件的字节一致性。工具不理解材料内容，不能判断提交者的陈述是否真实或材料是否具有独立签名。请由独立复核人对照原始台账，不要提交原始对话或个人信息。

## 3. 读报告

```sh
go run ./eval/study benchmark-attempts --catalog tasks.json --plan plan.json --proof-dir proofs --rows observations.ndjson --require-complete
```

| 字段 | 解释 |
|---|---|
| `first`、`any`、`all` | 每项一次。序号 1、至少一次成功、每次均成功。有一次失败即可否定全成；缺失首次不能用第二次替代。 |
| `runs` | 所有计划次数，重试相关。不可充作独立任务做置信推断。 |
| `planned`、`success`、`possible_success_max` | 完整计划分母、已核成功下限、将未知和排除都作为可能成功时的数学上限。区间反映缺失，不是统计置信区间。 |
| `*_comparison` | 同任务配对，两者成功、两者失败、仅一方成功或尚无确定结论。逐次比较还必须匹配序号。 |
| `all_observed_cost`、`observed_pair_cost`、`both_success_pair_cost` | 每侧全部自报成本、双侧有观测的成本、双侧同轮成功的成本。用各自观测数作分母，零个样本时不报均值。 |
| `results_complete` | 共用资料齐全且所有计划位置均有可核结果。失败也属于确定结果。`--require-complete` 在不完整时输出报告并返回非零。 |
| `catalog_target_met` | 目录另行审核的 200 项元数据目标。小规模试验可完整，但仍未达到目录目标。 |

举例，三次结果分别为未知、成功、成功。按次成功下限为 2/3，首次未知，至少一次成功成立，全部成功未知。若另一版本同一任务三次均失败，两个版本的已知结果仍足以在“至少一次”上作比较，但在“首次”上仍无结论。

回归入口为 `go test -count=1 ./internal/study ./eval/study -run 'TestAttempt|TestBenchmarkAttempts'`。是否放行仍需另看[正常任务门槛](normal-risk.md)和[现场验收](../../docs/cutover-criteria.md)。
