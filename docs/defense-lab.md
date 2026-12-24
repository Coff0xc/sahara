# Offline defense validation / 离线防御验证

Run the case in a local workspace with all Sahara listeners stopped.

```sh
sahara defense-lab history --input eval/defense-lab/history.json > history.json
sahara defense-lab compare --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json --require access-control > comparison.json
bash eval/defense-lab/check.sh "$(command -v sahara)" /path/to/lab-results
```

历史工具在同一业务时点生成两份视图。原貌按当时已收到的记录投影，事后校正允许纳入晚到的记录。每份结果保留事件编号、修订与来源缺口。用 `--history` 绑定同一世界和时点的观测。实验初始修订必须与原貌匹配。输入可用 `tenant` 绑定期望租户，填写后必须配对相同租户的历史。四个分支读取同一份原貌对象状态和来源事件，比较摘要绑定整个历史报告与执行规则。校正记录独立保留。来源缺口或不确定记录会阻止结果通过验收门槛。

原貌中的 `approved` 和 `available` 允许继续检查策略及权限。`held` 和 `withdrawn` 阻止推进修订，读取和复核仍使用原有权限。`removed` 和 `unknown` 拒绝该对象的操作。回执记录 `checkpoint_state` 和可用的 `checkpoint_event_id`。原貌撤回使已登记的允许记录与重放冲突时，`--require` 会失败，即使候选统计落在预算内。[历史数据契约](history-replay.md)

策略实验把合成对象和修订写入只读基准快照。四个策略各使用独立的 SQLite 副本，第五次执行复验原策略。每个可达步骤在事务内应用判权和对象更新。输入定义精确顺序、公共任务和依赖关系。前序失败后的步骤记录为不可达，部署或调查结论不会据此补写原始事件。

| Policy | Control under test |
| --- | --- |
| `original` | Keep the supplied principal's original permission to advance a revision |
| `access-control` | Require an explicit object grant for every revision update |
| `terminal-isolation` | After the recorded review reaches a terminal principal, isolate it within that branch |
| `agent-permissions` | Require the explicit object grant for an agent's revision updates |

Normal and forbidden-operation labels are supplied in the frozen input and used for scoring. Each normal task completes only when all its declared operations succeed. A protected read permitted after an earlier change and a committed unauthorized revision change both count as forbidden effects in this fixture. A denial and an unreachable operation are counted separately. Logical timestamps in the report belong to the case timeline. Compute and analyst costs have no measured value in this fixture.

Use `--require POLICY` as a regression gate. Missing historical outcomes, baseline disagreement, or a failed registered budget cause a non-zero exit after writing the JSON report. The included script proves that a permissive access-scope regression fails the gate. Keep the pristine case, observed outcome labels, and SHA-256 of the report with the review record. The disposable SQLite copies are removed at the end of each invocation.

## Persistent branch workspace / 持久化实验分支

The workspace stores four branches and their logical replay state in a private local SQLite file. Run each command in a new process or resume on the same host after a restart. The optional linked history binds the seed to the as-known view. Keep the file and its directory under the operator's control.

```sh
sahara defense-lab workspace init --db lab.sqlite \
  --input eval/defense-lab/approval-controls.json --history eval/defense-lab/approval-history.json
sahara defense-lab workspace status --db lab.sqlite --branch access-control
sahara defense-lab workspace resume --db lab.sqlite --branch access-control --expect 1
sahara defense-lab workspace step --db lab.sqlite --branch access-control --expect 2 --count 3
sahara defense-lab workspace pause --db lab.sqlite --branch access-control --expect 3
sahara defense-lab workspace clone --db lab.sqlite --branch access-control --expect 4 --as review-copy
sahara defense-lab workspace rollback --db lab.sqlite --branch review-copy --expect 1
sahara defense-lab workspace delete --db lab.sqlite --branch review-copy --expect 2
bash eval/defense-lab/workspace-check.sh "$(command -v sahara)" /path/to/workspace-results
```

命令输出分支的 `generation`。再次修改前使用最新代次作为 `--expect`。并发请求若使用过时代次会失败，单次 `step` 的对象更新、隔离状态、回执和游标在同一事务提交。每批最多推进 100 项，到达最后一项时分支进入 `complete`。复制保留来源分支、代次和当前状态数据，副本的后续操作独立运行。回滚恢复到冻结输入，删除清理派生状态并保留分支名和操作记录。导出需要保留的回执后再执行回滚或删除。

当前工作区按合成案例的逻辑时间运行。真实终端隔离、企业连接器、外部业务状态回滚和跨主机故障接管需要单独验证，并以授权回执和现场探测为依据。

旧版带历史的工作区保留只读状态和回执，读取时显示 `legacy_revision_only`。用原实验和历史输入初始化新文件可按当前判权重跑，旧回执可继续用于审查。旧版纯合成工作区可按原规则续跑。


## Measure activation and business impact

`first_containment_ms` records the isolation transition at the review step.
A static scope control that directly affects a registered operation is active
from the checkpoint and reports zero. `first_forbidden_refusal_ms` separately
records the arrival of the first refused forbidden operation. An unexercised
control has no measured activation. A reason-only difference does not count
as an outcome change. The report includes outcome differences, avoided
forbidden effects, and additional normal tasks lost relative to the original.

`--require POLICY` continues to check comparability and absolute budget.
Use `--require-gain POLICY` to also require a reduction in forbidden effects
against the original. A policy with the same outcomes cannot satisfy that gate.

A preregistered principal can declare `read_scope` as an object list. Omit it
to keep the original read permission. An explicit empty list grants no reads
in the access-control branch. The agent-permissions branch applies this filter
only to the registered Agent profile. The original branch continues to replay
the historically observed reads. In the signed case fixture, all three
proposed controls change distinct sets of observed outcomes and all fail the
unchanged zero-loss budget. [Scoped comparison evidence](../eval/issue-33/followup/signed-read-scopes.json)
