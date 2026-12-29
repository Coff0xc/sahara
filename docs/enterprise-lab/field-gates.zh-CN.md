# E41、E42 候选索引与逐站恢复复验

此工具只读隔离的本机副本，不运行候选程序，不采样、不连站点、不签名、不改变配置。沿用[研究计划](../../internal/study/design.go)、[切换策略](../cutover-criteria.md)、[试点签名](../pilot-acceptance.zh-CN.md)、[独立现场核验](../../eval/recovery/site.md)及 [v2 回执核对](../../eval/recovery/reconcile.py)。使用仓库锁定的 Python 与 cryptography。数据、匿名映射与审批密钥在站点分开保管。不要把原件提交到仓库或 CI。

## 执行顺序

1. 由发布人建立候选资料目录 `ROOT`，按下文放置实际冻结制品与逐站资料。将独立审核资料保存在根目录外的 `TRUST`。核验时限制写入，文件不使用符号链接、重解析点、硬链接或 SQLite 边车。所有秒均为 UTC Unix 秒，`_ms` 表示毫秒。候选、报告和策略的摘要为小写 SHA-256。
2. 运行 `identify` 取得 `candidate_sha256` 和 `identity.required_reports`。补齐所有启用项目相同候选的重新实测。保留失败、跳过与原始命令输出。按下文放置报告后运行 `freeze`，以 UTF-8 无 BOM 保存索引到独立位置。
3. 初次 `check` 重新读取所有文件。`index_sha256` 是索引 JSON 对象规范化后计算的摘要，键排序，UTF-8，无缩进和空格。核对候选、各项报告原件和部署一致性后，由独立发布审核人签发 E41。报告摘要及退出码不能证明验收通过。完整源码清单、已有 `scripts/accept-development.py` 验证、未覆盖的完整回归、已启用模块和全部人工门槛仍须独立核实。
4. 在批准后、正式观测前按站点执行授权演练。将每站完整材料送入 `check`，以复算出的 `sites[站点].evidence_sha256` 交独立人员签发 E42。原始结果不得因签收而修改。再由相应站点复核人按原流程执行第 0 日 `pilot witness`，保留原始字节。重新运行 `check`。
5. `identify` 和 `freeze` 退出 0 只表示索引生成成功。`check` 退出 0 只表示 `records_verified`，2 为 `pending`，1 为 `failed`。`field_authorized` 始终为 false。缺一站不得放行。合成资料永远在待验状态。E37 目前只有合成检查，已登记接收端时会持续阻断。区域集群仍需适用于其角色的独立现场核验器及观测协议。两种情况均不能套用旧版单站结论。旧版站点仍须完成原始输入的 `cutover --require-ready`、连续 30 日 `pilot verify --strict` 及 E46 独立签收。

```sh
python -B -X utf8 eval/recovery/enterprise_gates.py identify --root "$ROOT"
python -B -X utf8 eval/recovery/enterprise_gates.py freeze --root "$ROOT" > "$INDEX"
python -B -X utf8 eval/recovery/enterprise_gates.py check --root "$ROOT" --index "$INDEX" --trust "$TRUST"
python -B -X utf8 -m unittest -v eval.recovery.enterprise_gates_test
```

## 候选与分站目录

`ROOT/candidate.json` 固定下列结构。示例为合成模板，须使用本次提交的完整 40 位 Git 摘要。`ROOT/sahara.bin` 为待核对的程序原始字节，名为 bin 仅用于归档，不执行。目录名仅使用小写字母开头的英文、数字与连字符，最多 48 字符。

```json
{"format":"sahara-enterprise-candidate-v2","build":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","sites":["north","south"],"scope":"synthetic","profile":"scoped","enabled":["E36"]}
```

- `scope` 为 `synthetic` 或 `field`。基础报告要求 E02、E03、E04、E18、E19、E23、E24、E26、E35、E39 与 `enabled`。完整企业规格 `full_enterprise` 与 E46 共用封版前的 P0 清单，自动要求 E01–E19、E21–E26、E32–E35、E39，以及 E20、E27–E31、E36–E38、E40 的专项实验报告。即使 `enabled` 为空，E01–E40 也必须逐项提交。旧索引如有缺项应重新封版及独立签收。区域集群还要求 E22，有接收端还要求 E37。每项 `reports/E02.json` 等含 `format=sahara-candidate-check-v1`、`task`、`candidate_sha256`、`artifact_sha256`、整数 `exit_code`。归档对应原始报告为 `reports/E02.evidence`。跨任务重复文件、候选不符或非零退出码阻断封版。旧的报告汇总不能替代逐项证据。
- 各站放在 `ROOT/站点别名`。`deployment.json` 包含 `format=sahara-enterprise-deployment-v2`、`site`、`topology`、`components` 和 `receivers`。每组件含 `id`、`role`、`domain`、`generation`、`key_generation`、`binary_sha256`、`config_sha256`，逐一核对 `components/编号.bin` 与 `components/编号.config`。只保存批准归档的配置材料，禁止收集口令。`single` 有一个 node、一个 hub，`split` 一个 hub、至多 20 个 node。`regional-cluster` 另有 gateway、database、replica、worker，hub 和 worker 各自须跨故障域，主库与副本也要分离。`receivers` 为独立接收端摘要数组。
- `authorization.json` 包含 `format=sahara-enterprise-authorization-v1`、`site`、互不相同的 `operator`、`observer`、`reviewer` 代号和正整数 `retention_days`。`stop_rule_sha256`、`withdrawal_sha256` 对应 `stop_rule.txt` 和 `withdrawal.txt`。`coverage` 下 `authorization`、`clock`、`certificate`、`monitor` 各为开始和结束两个秒值，必须覆盖整段 30 日窗口。资料范围、校时精度、证书与监测账号效力仍需独立核实。
- `plan.json` 使用原研究计划，`environment` 为站点别名。`allocation.csv` 用[原分配表](../../eval/study/analyst-registration.md)，跨站人员编号不得复用。`policy.json` 用[切换示例](../../eval/study/cutover-policy.example.json)并补入 `binary_sha256`、`study_plan_digest`、`analyst_allocation_sha256`。计划使用规范化摘要，程序和 CSV 按原始字节。登记不算真人配对。区域扩展必须用 `version=2` 和 `topology=regional-cluster`，拒绝改挂在 split 下。
- `pilot.json` 使用已签名的实际计划原件，`candidate_sha256` 对应程序字节，另外两个摘要对应部署与授权文件。`day0.json` 是该计划的第 0 日独立签名回执。当前检查范围为无可选 `objectives` 的基础计划，带扩展目标者须保留原件并补充适配，不能删除已签字段。集群实验计划使用 `sahara-enterprise-cluster-plan-v2` 与 `sahara-enterprise-cluster-spec-v2`，仅用于扩展验证，旧工具不会接收此格式。

## E42 逐站核对

`site-recovery.json` 沿用原 v1 恢复报告，`source` 为 `lab` 或 `site`，区域扩展为 v2。每个节点分开建 `drills/collector_replay-节点编号`，其他子目录为 `hub_restore`、`version_rollback`、`replica_only`。区域集群增加 `writer_fence`、`application_takeover`。

- 各子目录包含 `drill.json`、`receipts.json`、独立关闭的 `control.db` 和 `verification.json`。使用 v2 内容回执，逐条核对密文、请求指纹、已确认和持久队列。每轮保留此前确认、队列和新确认，使用不同的演练号、事件号、账本和快照。真实现场还核对 schema 23 及原 `control-recovery-verify` 输出。原始审计验签和钥匙代次仍由独立人员在受控环境复核。
- `drill.json` 包含 `format=sahara-enterprise-drill-v2`、`site`、`scenario`、`index_sha256`、`run_id`、`component`、`generation`、`key_generation`、`domain`、`fault_utc_ms`、`checkpoint_utc_ms`、`resume_ms`、`audit_ms`、`drained_ms`、`new_ack_ms`、`new_ack_id`、`queue_start`、`queue_end`、`extra`。以故障开始为零点，使用单调时间实测恢复、审计、排空和新确认。新确认晚于审计及排空，限时以此刻为准。每站取最差节点。短断 ≤60 秒，中心恢复与版本回退各 ≤900 秒，后两项检查点年龄 ≤300 秒，其他场景检查点为 null。核对策略中更严格的限制。
- `extra` 通常为空对象。仅副本故障记录 `replica_domain`、`write_rejected_ms`、`repaired_ms`、`replica_verified_ms`。集群写入权或应用接管记录 `successor`、`prior_epoch`、`accepted_epoch`、`stale_epoch_rejected_ms`、`accepted_ms`。生效方必须是独立故障域中的匹配角色。字段校验不能证明真实故障，保留仲裁和写入端拒绝原件。
- 真实单站另在 `field` 下按[现场手册](../../eval/recovery/site.md)保存独立存储、断电和生产 WAN 三项原始目录及各自的 `approval.sig`。直接调用原核验逻辑复算，不能提交只有状态的摘要。

`TRUST/release.pem` 和 `TRUST/witness.pem` 为独立受信的 Ed25519 公钥。E41 的 `E41.json` 和 `E41.sig` 放在 TRUST 下。E42 的同名对应文件放在 `TRUST/站点别名`。采用原始 JSON 字节上的 64 字节分离签名。决定内容严格包含 `format=sahara-enterprise-approval-v2`、`phase`、`site`、`index_sha256`、`evidence_sha256`、`decision=approve`、`reviewer`、`reviewed_utc`。E41 的 site 为 `batch`，证据摘要为组合候选摘要。E42 使用本次核对返回的逐站摘要。签署时点必须在有效次序内。程序不接收签名私钥，也无法仅凭公钥证明自然人互相独立。

[可执行合成样例](../../eval/recovery/enterprise_gates_test.py)包含两站隔离、签名、版本混用、项缺失、时限、快照篡改及集群拒绝路径。仅供实验。失败或待验时暂停现场窗口，保全完整目录、旧索引、签收及缺陷记录，核实负责人后重新演练。版本、拓扑、组件配置、计划或授权改变时用新批次，禁止覆盖原始检查结果。停用增量工具不改变旧站服务及既有签名验证器。
