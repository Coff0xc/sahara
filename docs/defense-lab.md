# Offline defense validation / 离线防御验证

Run the case in a local workspace with all Sahara listeners stopped.

```sh
sahara defense-lab history --input eval/defense-lab/history.json > history.json
sahara defense-lab compare --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json --require access-control > comparison.json
bash eval/defense-lab/check.sh "$(command -v sahara)" /path/to/lab-results
```

历史工具在同一业务时点生成两份视图。原貌按当时已收到的记录投影，事后校正允许纳入晚到的记录。每份结果保留事件编号、修订与来源缺口。用 `--history` 绑定同一世界和时点的观测。实验初始修订必须与原貌匹配，校正记录作为独立事实保留。来源缺口或不确定记录会阻止结果通过验收门槛。[历史数据契约](history-replay.md)

策略实验把合成对象和修订写入只读基准快照。四个策略各使用独立的 SQLite 副本，第五次执行复验原策略。每个可达步骤在事务内应用判权和对象更新。输入定义精确顺序、公共任务和依赖关系。前序失败后的步骤记录为不可达，部署或调查结论不会据此补写原始事件。

| Policy | Control under test |
| --- | --- |
| `original` | Keep the supplied principal's original permission to advance a revision |
| `access-control` | Require an explicit object grant for every revision update |
| `terminal-isolation` | After the recorded review reaches a terminal principal, isolate it within that branch |
| `agent-permissions` | Require the explicit object grant for an agent's revision updates |

Normal and forbidden-operation labels are supplied in the frozen input and used for scoring. Each normal task completes only when all its declared operations succeed. A protected read permitted after an earlier change and a committed unauthorized revision change both count as forbidden effects in this fixture. A denial and an unreachable operation are counted separately. Logical timestamps in the report belong to the case timeline. Compute and analyst costs have no measured value in this fixture.

Use `--require POLICY` as a regression gate. Missing historical outcomes, baseline disagreement, or a failed registered budget cause a non-zero exit after writing the JSON report. The included script proves that a permissive access-scope regression fails the gate. Keep the pristine case, observed outcome labels, and SHA-256 of the report with the review record. The disposable SQLite copies are removed at the end of each invocation.

此路径接受授权脱敏记录和合成操作。企业连接器、真实终端隔离、暂停续跑或恢复全天候业务现场需要后续验收。用生产控制端的授权回执与探测核实现场效果。
