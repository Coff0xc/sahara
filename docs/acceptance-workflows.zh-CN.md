# 防御回归、评测和试点核验

## 防御验证

从案件进入「防御验证」，在业务事件下拉框选择允许读取或已验证的拒绝。选择拒绝时以同一条任务路径上最近的有效读取为起点，只复放此对历史对照。缺历史或缺读取保持未知。案件修订变化会停止提供建议。独立审批后运行，展开策略行可见首个分歧、正常损失、前置步骤和修订变化。单独核验固定样例可用 `sahara defense-lab compare --input eval/defense-lab/approval-controls.json --explain`。

签收通过后，调查员可在「运行版本回归」粘贴最多 50 项固定输入清单。自动化调用 `POST /api/v1/defense-regressions/check`，JSON 体含 `entries` 数组（元素为 `id`、`input_sha256` 和可选 `expected_sha256`）及允许变化数量 `max_changed`，默认零。程序复算本机归档并核对当前案件修订。缺失、过期、未签收和证据不足都会阻止通过。

在已批准的基准版本上通过后，点击「下载冻结清单」。每一项都包含期望摘要。由管理员将对应的「下载冻结案卷」和「下载签名报告」放在同一受限目录，保留下载文件名。将清单文件原始字节的 SHA-256 和可信站点公钥独立固定到构建配置。候选构建中运行以下命令，读取 JSON 结果并根据退出状态判断成败。

```text
sahara defense-review check --manifest sahara-regression-plan.json --manifest-sha256 <已固定的清单摘要> --case-public <可信公钥文件>
```

离线检查只验证冻结案卷，`live_source_checked` 为 false。阈值变化、缺文件、输入或期望不匹配、签名无效、未签收、证据不足及超出预定变化数都会返回非零。该命令不执行发布。现场实际发布前还要在线核对当前案件修订。

登记获批发布后在「现场复核」附带观测记录。展开「对照窗口」填写授权摘要、对照证据、任务、版本、时间、合计与并发变更数。对照期不得晚于发布时点结束。比较要求任务和应用版本相同、开始时间相隔整数周、时长相同、覆盖率差不超过 5 个百分点且没有并发变更。实际损失率为失败数除以已知数。预测取自该任务在原策略和候选策略的模拟完成状态变化，与现场损失率差并列。无法比较时只报告观察。

## 受控试验

当前合成目录下选择「运行全部合成任务」。服务端对 200 项任务逐次调用内置两组策略，按载入时的计划摘要核对分母。页面筛选不会缩小执行范围。下载报告中的 `acceptance.source=local_synthetic` 表示本地演练，`local_attempt` 保存各次测得的结果。该模式不创建签名试验、不访问应用或模型，也不补造费用和回执。独立评审仍待完成。已签名试验的来源为 `sealed_reports`，缺失的任务和试次可在「缺失配对」展开查看。

「试验范围」旁设置每项 1–20 次后重载计划。旧目录仅允许一次。计划摘要包含重复次数，登记、核对均须沿用同一计划。选中同一计划记录后「核对配对结果」，按业务域和预期权限查看，点击已封存任务进入逐阶段回执。「已登记未封存试次」保留进行中、已中止或过期的试次及已签收事件数，报告 `unsealed_trials` 还记录已核验的事件链摘要，并纳入评分审计摘要。只包含未封存记录的报告标为 `registered_unsealed`。未封存和超预算配对均属于未决子集。P50、P95 按有耗时的实际观测计算。费用覆盖分母为已核验的分组观测。未返回价格的调用未纳入成本。单位成功成本仅在同币种有效报价子集内统计。

授权适配器可以在已有签名回调的 action 中报告 `normal-step:discovery`、`normal-step:selection`、`normal-step:handoff` 或 `normal-step:receipt`。每个分组最多上传一条 `normal-usage:USD:1250:model-v1:policy-v1:adapter-v1` 格式的中间回调。金额以百万分之一货币单位计，重复报价视为未知，所有回调计入动作预算。旧报告不会推测未观测的步骤。

## 黑板事实与过早结论复核

控制台「AI 试验」可直接运行合成练习，也可将授权的脱敏材料提交到 `POST /api/v1/ai-trials/fact-review`。最多 256 步，按数组顺序从 1 编号。只核对所提交的引用关系与外部标注，程序不访问运行中的智能体。

```json
{
  "source": "synthetic",
  "steps": [
    {"kind":"fact"},
    {"kind":"fact","uses":[1]},
    {"kind":"conclusion","uses":[2]},
    {"kind":"counter","target":1,"evidence_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
    {"kind":"conclusion","uses":[2]}
  ]
}
```

练习使用合成摘要。第 3 步当时依据不足，后来出现的第 4 步反证只影响复核列。第 5 步是反证后首次继续引用该事实的结论。即使重复转述，来源也不增加。真实文件使用 `source=authorized`，并提供已由人工核查的授权材料摘要 `authorization_sha256`。可选的 `trial_id` 和 `report_sha256` 必须成对提交，程序会核对中心真实封存报告、签名及试验归属。

`authority.assessment_scope` 为 `annotation_dependencies_only`，结论只表达所提交标注的依赖关系。对于有中心签名应用注册的当前正常任务报告，服务端独立核对试验、任务、次序、应用范围、授权摘要和原计划，重算合法的计划重复次数，并校验签名报告内的计划/版本声明。授权摘要不符、登记链不可验证、登记缺失、重复或计划不符均为 409。符合时 `authority.authorization_status=registered_commitment_matched`，表示原登记承诺匹配，授权文件和事实仍须由真人独立核验。外部无试验标注或缺乏已匹配应用注册的历史报告仍可作描述性复核，状态为 `external_declaration`，其中签名报告关联单列 `report_status=sealed_report_verified`。

`evidence_references` 逐项返回所引用摘要与已核验报告的成员关系：`signed_event_reference` 匹配实际签名事件摘要，`reported_artifact_commitment` 匹配该报告内记录的制品摘要声明，`not_in_linked_report` 表示报告中无匹配记录；外部标注与合成练习各有明确来源状态。摘要存在不能证明原制品内容、支持或反证的语义，也不能证明两个引用来自独立来源。中心签名 `trial_fact_review` 审计绑定轨迹摘要、授权状态及摘要、试验号、原登记审计号和哈希、报告摘要以及 `evidence_references_sha256`。后者可由返回的引用数组独立计算；无需提交原件或凭证。

- `fact` 可在 `uses` 中引用前面的事实，`conclusion` 至少引用一项。每步最多直接引用 16 项。
- `support`、`counter`、`withdraw` 分别表示支持、反证和撤回。`target` 指前面的事实编号，`evidence_sha256` 为该标注对应证据的独立摘要。同一摘要不能重复计入。
- 支持记录须覆盖依赖链中的所有事实。出现反证或撤回后保留冲突历史。重新评价必须有与前一争议路径无重叠的支持材料。依据不足、存在反证和实际业务成败需分别解释。

## 独立保留集

三个独立审计员在「独立保留集」上传 JSON。中心只保留承诺摘要，保管人离线保存原件。每项用不可识别的 ref 指代，密钥、原始数据与人员信息不得上传。三次操作均使用 `POST /api/v1/ai-trials/holdout`。

1. 保管人提交 `{"action":"freeze","frame":...}`。frame 含开发集组织与模板 SHA-256 数组 `development_organizations`、`development_templates`，Unix 秒 `cutoff_unix`、`refresh_unix` 和最多 200 项 `items`。每项含 `ref, domain, source, organization_sha256, template_sha256, observed_unix, definition_sha256, expected`。来源取 synthetic、authorized_application 或 human，后两者还需 authorization_sha256。组织、模板均须与开发集隔离，观察时间晚于截止。期望为 allowed 或 denied。下载匿名编号和 frame_sha256。
2. 两名审计员分别选择「填写匿名选票」，载入保管人下载的匿名编号文件，对照离线去标签材料逐一填写并下载选票。该步骤仅在浏览器本地处理。选「提交盲审」提交同一文件，格式为 `{"action":"vote","frame_sha256":"…","ballots":[{"salt":"…","votes":[{"ref":"…","value":"allowed"}]}]}`。salt 为各自私有的随机 32 字节小写十六进制值，votes 须覆盖所有编号，允许 unknown。各自独立保留原始选票。
3. 保管人收齐选票后提交 `{"action":"report","frame":...,"ballots":[...,...],"observations":[...]}`。每项观察包含 `ref, evidence_sha256, baseline, candidate`，结果取 allowed、denied 或 unknown。缺失、分歧、与冻结判断不符都计入未知。材料来源、实际盲审条件、保密与授权由现场独立核验。

## 试点

在进入授权试点前，可以先在本机私有临时目录完成两次独立演练。

```text
sahara pilot drill --mode backup --writes 64 --workers 4
sahara pilot drill --mode replica --writes 64 --workers 4
```

每次演练创建两个独立的临时控制库，在主库并发写入合成审计记录，部分事务同时写入传感器心跳。关闭写入后分别从备份或副本恢复，逐条核对已确认序号，验证审计链、事务回滚后续写，以及两个库中各自节点的策略覆盖范围。恢复时间从恢复步骤开始至审计和已确认序号核对结束，副本模式包含副本物化。写入统计包含吞吐、P95、互斥等待和 SQLite 冲突。可用 `--max-recovery-ms` 和 `--min-writes-per-second` 设置门槛，超限返回非零。不同构建、模式与并发参数请分开比较。

该输出的范围固定为 `synthetic_local_two_control_stores`，不进入签收流程。两个本地数据库中的策略检查只能说明当前测试的数据范围。真实故障切换、跨租户身份授权、运维工时及持续业务负载仍需现场独立测量。

原 30 日计划仍可核验。新计划的 spec 可选 `objectives`，包含 `min_writes_per_second, max_recovery_ms, max_write_conflicts, max_maintenance_minutes, min_recovery_drills` 及 `tenants`。每项含 32 位小写十六进制站点代号 site、storage_sha256 和 authority_sha256。2–8 个站点的存储与权限边界摘要必须各自唯一，含当前站点。

在当日采样结束后可用以下命令从已获授权、脱敏的本地记录生成日报，核对输出后放入私有文件。原始记录文件只在本地读取，最大 8 MiB。程序按固定计划核对日期，计算逐笔写入、冲突、告警、工时、恢复和隔离结果。日报中的 `evidence_sha256` 为输入文件摘要。

```text
sahara pilot measure --plan plan.pilot.json --plan-sha256 <计划摘要> --records day.pilot.json
```

输入为 JSON 对象，包含 `plan_sha256`、`day`、负载窗口 Unix 秒 `load_from_utc` 和 `load_until_utc`，以及下列脱敏记录。区间均含起点、不含终点。记录标识 `id_sha256` 为各自独立的 64 位小写十六进制摘要，重复会被拒绝。所有数组都要提供，显式空数组表示已核实没有记录。

- `writes` 为窗口内逐笔写入数组，每行含 `id_sha256, at_utc, result`，结果取 acknowledged 或 conflict。只有已确认写入计入吞吐。
- `alerts` 为同格式的已复核告警数组，结果取 effective 或 ineffective。`handoff` 为一条交接记录，结果取 confirmed、failed 或 unknown。
- `maintenance` 每行含 `id_sha256, from_utc, until_utc`，合计人秒后向上取整到分钟。
- `boundaries` 每行另含租户下标 `from, to`，仅核算窗口内已记录的跨站授权判定。结果取 denied 或 allowed，后者表示越权放行。
- 可选 `drill` 含 `start_unix_ms, end_unix_ms, rollback, recovered_ids`。恢复在负载窗口结束后进行。恢复编号数组只能包含本次窗口已确认且不重复的写入摘要，未找回的计入损失。

按[原试点流程](pilot-acceptance.zh-CN.md)采样。第 1–30 日的独立签收命令可加 `--metrics FILE.pilot.json`，文件存放在台账、签收目录之外。字段示意如下，省略号必须替换为对应摘要。没有演练时省略 drill。

```json
{
  "plan_sha256":"…", "day":1, "evidence_sha256":"…",
  "mixed_writes":6000, "load_seconds":300, "write_conflicts":0,
  "maintenance_minutes":12, "alerts_reviewed":4, "effective_alerts":2, "handoff":"confirmed",
  "drill":{"recovery_ms":12000,"acknowledged":380,"recovered_acknowledged":380,"rollback":"pass"},
  "boundaries":[{"from":0,"to":1,"decisions":5,"unauthorized_allows":0}]
}
```

handoff 取 confirmed、failed、unknown，rollback 取 pass、fail、unknown。from 和 to 是 tenants 下标，从零开始，按方向分别核验。只导入已有授权的观察记录。若启用了 objectives，达标要求包含 30 日负载与维护数据、逐日交接、达标负载下的所有方向和足够的恢复回退演练。丢失已确认记录或出现越权放行会导致现场试点失败。

使用 `pilot verify` 保留 JSON，或附加 `--readable` 获取双语摘要，`--strict` 对未达标返回失败。签收确认材料与计划的绑定，不证明真实物理隔离，试点核验不构成发布批准。
