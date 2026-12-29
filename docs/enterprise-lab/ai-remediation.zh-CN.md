# E28 本地受限运维与中止

适用范围是[合成资料实验库](ai-drafts.zh-CN.md)。执行器直接读取经批准的 E27 包、派生索引、本地副本和当前选择。它不接收远程健康报告、脚本、命令、模型端点、文件路径或身份声明。当前不接入站点采集、生产控制器及网络。未执行 E13 真实安装或客户现场修复。

## 可执行动作

| 动作代码 | 使用条件 | 本地副作用及核验 |
|---|---|---|
| `retry_sync` | 包在审批时已登记 `lab_sync_plan`，且缺少本地副本或副本与批准字节不符 | 恢复预先固定的 `lab_copy` 表中对应记录，重新进行字节比对。不会连接外部接收端。 |
| `rebuild_index` | 对象、业务修订、语言或条目序号与批准包不符 | 在事务中只重建目标包的 `lab_index` 派生行，按顺序核对全部记录。 |
| `activate_package` | 目标已批准，其本地副本和索引均正确，当前指针不同 | 将 `lab_active` 唯一指针改为该包，回读目标并复核其他状态。不会修改 E25 或对外发布。 |

只有 `sahara-ai-authority.json` 的 `allowed_actions` 明确允许的动作才出现在建议中。范围、日历版本、审批者、预算、冷却和动作清单纳入策略摘要。切换 `automatic` 不更新摘要或补充预算。涉及网络、扩区、证据、权限、清理和未批准内容的动作均无执行入口。

## 操作与核对

1. 准备 E27 资料库，先用 `enterprise draft replay BINDING PRIVATE_DIR BATCH_SHA256` 核对已批准版本。留存当前版本、审批和队列审计。每项动作都有独立预演和审核。
2. 执行 `enterprise remediation preview BINDING PRIVATE_DIR BATCH_SHA256`。离线规则按允许动作的顺序给出手动建议。`preview-fixture` 仅供测试，它调用现有 `llm.Advise` 的无端点候选排序路径，不发起网络请求。替身只接触封闭动作代码。停用、超时、输出无效或不可用时只保留手动建议。`no_allowed_action` 表示没有满足条件的许可动作，不产生操作摘要。
3. 复核 `result.plan` 中的绑定、日历、策略、包摘要、当前状态、选项、建议来源和代次。确认预演未改变派生数据。独立审核人按 [E27 审批文件](ai-drafts.zh-CN.md) 提供专用私有决定，其中 `sha256` 改为 `result.operation_sha256`，`action` 必须精确匹配 `manual` 或 `apply`。不能重复使用批准业务包时的决定。
4. 运行 `enterprise remediation manual BINDING PRIVATE_DIR OPERATION_SHA256`。只有在隔离演练明确允许、`automatic=true` 且替身给出合法建议时，才可用 `enterprise remediation apply BINDING PRIVATE_DIR OPERATION_SHA256` 验证自动执行分支。两条路径均要求有效的独立审批。不存在后台自动派发循环。
5. 成功后回读 `result.observed` 和 `enterprise draft queue BINDING PRIVATE_DIR`。对同一包继续预演，依次补全本地副本、重建索引、切换指针。预演基于当时状态，另一动作提交后旧代次会失效。需要退回时以先前已批准包重新走完整预演、审批和指针核验流程。

每次调用的成功或拒绝都应结合退出码与返回内容核查。预演成功、`applied` 和 `duplicate` 返回 0。重复执行只记录重试结果，不再次修改业务状态。`authorization_changed`、`approval_required`、`automatic_stopped`、`stale`、`cooldown`、`retry_exhausted`、`budget_exhausted`、`failed` 等返回 1。未知操作、无效输入、存储不可用或审计链损坏通常返回 2。没有观测值时不应推断派生状态为空。无效命令和不能打开私有库的请求只能从调用端留证。

## 中止、故障与验收

- 紧急暂停时由受信管理员在独立位置准备仅将 `automatic` 改为 `false` 的私有配置，核对权限后原子替换。自动路径在动作前及提交前复查，暂停后不再接受新的自动动作。人工路径仍要求有效审批和预算。撤回整个信任文件时两条路径都停止。暂停不能撤销已经提交的动作，须按前述回退步骤复核。
- `operation_budget` 为同一日历内允许的实际尝试总数，取 0 至 100，成功和执行失败均计数。`retry_limit` 为单个包和动作失败后的额外尝试次数，取 0 至 3。切换到手动建议也不能刷新失败次数。`cooldown_seconds` 取 0 至 86400，从上次实际尝试开始计时。预算不代表货币成本，未接入真实计费。补录和重试前应先核对末次回执。
- 执行在 SQLite 立即写事务内串行核对，写后重新读取。派生数据失败时回到保存点，单独记失败。审计写入失败则整个事务回滚。审计包含前一条摘要、版本、操作摘要、目标、主体、动作、审批编号、审批摘要、决定、结果和耗时。审批与审计原件须在独立受控位置留存，实验室本地链不能证明真人签名或防止整库替换。
- 验收用例见[并发与故障测试](../../internal/enterprise/remediation_test.go)和[命令行测试](../../eval/enterprise/draft_test.go)。覆盖跨连接重复请求、应用后回读、建议异常、中止、手工恢复、索引部分写入、冷却、总预算、重试、错域、撤销、审计失败与篡改。保留真实测试日志。并发和耗时数据只代表本机合成演练。正式验收还需独立人员审核、真实授权位置、禁用演练与生产适配器验证。

```powershell
& ./scripts/test-windows.ps1 -Packages @('-v','-count=1','-run','^Test(Remediation|DraftRemediationCLI)','./internal/enterprise','./eval/enterprise')
```

可通过[本机排序预演](local-ranking.zh-CN.md)对已批准的安全选项排序。停用模型时仍可独立审核手工方案。
