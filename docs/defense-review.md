# Independent review for an offline defense regression

Use the review pipeline with a v2 or v3 case exported by your site's control service.
The Architect fixes the selected version and inventory. The Observer carries
the observed scope and coverage gaps. The Investigator preserves validated
submit denials. Intelligence deduplicates business source events. The Defender
proposes an offline regression record. Each step binds the digest of the
previous step. The offline Auditor reconstructs those steps from the signed
case and is enrolled with a separate trusted key.

```sh
sahara defense-review plan --case case.json --case-public site.pub > proposal.json
sahara defense-review audit --case case.json --case-public site.pub \
  --proposal proposal.json --audit-private auditor.seed > verdict.json
sahara defense-review verify --case case.json --case-public site.pub \
  --proposal proposal.json --audit verdict.json --audit-public auditor.pub
```

The proposed regression remains pending until this check succeeds. The floor
requires reconstructible history, an allowed read, a retained submit denial
and more than one distinct business source event. Forwarding the same source
on other sessions or protocols supplies no extra source. A case coverage gap
or explicit `--veto` records a signed rejection and produces a failing
verification exit status. Keep the original case, the two trusted public keys,
the proposal and the signed decision together.

Clearance applies to an offline regression candidate. Model-assisted role
execution, ongoing learning and enterprise rollout have separate acceptance.

## Run resident role workers

Initialize a queue in a private directory with durable local storage. Each
queue serves one site and pins the two trusted public keys. The queue copies
the redacted signed case into the local database. Start each role as a
separately supervised process using the same queue flags. Run the Auditor
under a restricted operating identity with access to the auditor seed.
To share the queue across operating identities on Linux, stop the workers
and give a dedicated trusted group access to a private setgid directory and
the queue file with mode `0660`. Keep the auditor seed readable only by the
Auditor identity.

```sh
sahara defense-review queue init --db review.db --site northwind \
  --case-public site.pub --audit-public auditor.pub
sahara defense-review queue enqueue --db review.db --site northwind \
  --case-public site.pub --audit-public auditor.pub --case case.json
sahara defense-review queue worker --db review.db --site northwind \
  --case-public site.pub --audit-public auditor.pub --role architect
sahara defense-review queue worker --db review.db --site northwind \
  --case-public site.pub --audit-public auditor.pub --role auditor --audit-private auditor.seed
sahara defense-review queue status --db review.db --site northwind \
  --case-public site.pub --audit-public auditor.pub --id TASK_ID
```

Start the remaining worker processes with `observer`, `investigator`,
`intelligence` and `defender`. A worker keeps polling until stopped. Use
`--once` when supervising a single attempt. Each role persists its handoff
before the next role can claim the task. A successor can reclaim an
interrupted role after the 30-second lease expires. Completion checks the
lease token and expiry. The Auditor independently reconstructs the proposal
and signs the terminal decision. A task remains pending while that worker
is unavailable. A veto stays visible with its signed reasons.

Queue admission is idempotent for the same signed snapshot and selected event.
The queue retains up to 128 jobs. At capacity, drain and archive the database
under the site's evidence-retention policy and initialize a new queue with the
trusted keys. Stop the workers before taking a file-level backup and use the
SQLite backup procedure for live copies. Store the database and sidecar files
on a private local volume. Keep the archived database and a compatible
binary to inspect results after rollback. A cleared audit is eligible for offline regression.

## 中文

五个角色从签名案卷生成离线回归提案，各步以摘要串起。Auditor 用独立钥匙重算并签署
结论。原貌缺失、对照不齐或同源重复报告会阻止回归放行。人工可附加否决。真实协议
联调中的同源样本已验证否决、同一签名人拒绝以及篡改拒签。

常驻运行时，每个角色只领取当前属于自己的步骤。队列固定站点和两把公钥，案卷按
摘要和选定事件去重。进程退出后，未完成步骤在 30 秒租约到期后可由同角色进程重领。
旧进程无法覆盖新租约。审计员不可用时保留待审状态，重启后仍可验签查看否决结果。

### 无人值守接案与调查边界

给 Architect 增加 `--inbox /path/to/private-inbox`。在受控目录之外写完站点签名的 JSON 案卷，再在同一个文件系统上原子移入。目录仅授权给可信的站点导出进程和只读的 Architect。每 5 秒检查一次，目录最多 128 项。只接受普通的 `.json` 文件，每份至多 2 MiB。软链接、签名错误、站点不匹配及缺少业务锚点的文件均不能启动调查。输出只含已接收的任务 ID 和拒收数。输入由站点按保留策略归档，服务不会删除文件。队列容量包含完成项，轮换前须迁出已接收的旧案卷。使用 `--once` 可以执行一次扫描和一次角色领取。手动选择其他业务事件时仍可用 `queue enqueue --event`。

| 角色 | 独立执行的动作 | 可核对的产物 |
| --- | --- | --- |
| Architect | 从签名锚点双向遍历交接关系，限定场景版本、站点、资产、部署代次与库存 | 会话集合、交接边和排除的孤立凭据数 |
| Observer | 对照会话序号、权威缺口、业务修订前驱及留存检查点 | 缺失原因，包含锚点之后的缺号 |
| Investigator | 排序业务凭据，沿正向交接关系寻找允许读取后被拒绝的提交 | 有序事件 ID 和可追溯的对照 |
| Intelligence | 按来源去重，评估独立性和其他解释 | 来源 ID、重复凭据及孤立会话的影响 |
| Defender | 对照完整时提出离线回归，否则列出补证项 | 读取和拒绝的事件对，或阻断原因 |
| Auditor | 从原案卷重建前五步，核对范围、替代解释与覆盖度，以独立密钥签名 | 含 `challenges` 的签名结论及否决理由 |

这套调查在单份已验证的案卷内确定性运行。一次被拒的提交不足以证明恶意意图；共享出口不能证明操作者相同。补证需要新的站点签名案卷。模型推理、跨案件学习、在线策略更改和外部处置不在这项授权内。升级前停止旧工作进程并备份队列。新版只为 v2 提案签名。待处理的 v1 交接须先核对旧摘要，再从原件重算新版。历史放行仍须满足当前证据门槛。


## Control regression records

The center needs the existing case signing seed. A fresh center without the
seed returns `signing_available: false` and an empty queue. Configure the
seed before creating records. An analyst or administrator submits
`POST /api/v1/defense-regressions` with `case_id`, optional `event_id` and
optional `candidate` (default `access-control`, or `agent-permissions` or
`terminal-isolation`). A repeated definition returns its existing record.
A new case snapshot, selected event, candidate, rule version or catalog
creates a separate definition. A missing business view or insufficient
coverage produces an unapprovable `unknown` record.

Use `GET /api/v1/defense-regressions?case_id=UUID&limit=20&offset=0` to
find records. Append `/{id}` to the collection path for the JSON report.
POST to that detail path with the current `revision` and one `action`.

1. A named approver independent of the creator approves or vetoes the
   fixed inputs with `approve` or `reject`.
2. An analyst or administrator uses `run`. A retry after interruption
   starts from the last committed revision. Repeating a completed run
   adds another numbered result and requires a new signoff.
3. Use `verify` to independently recompute all recorded outcomes. Analysts,
   administrators, approvers and auditors may verify. A named approver
   independent of the creator and runners records `signoff` after replay.
4. A separate `release` action by an approver requires a passing signed
   run and a `release_id` UUID referencing the human release decision.
   This endpoint never changes a live rule. After rollout an analyst or
   administrator records `followup` with `observation` set to `confirmed`,
   `ineffective` or `unknown`. This human observation stays separate
   from the synthetic verdict.

A case revision, including a withdrawn association, blocks further
approval, running, signoff and release on the old record. You can still
verify its frozen report. Recreate against the new case revision.
Each record permits up to 64 runs and 256 decisions.

The report separates the retained read and denial controls from the
registered synthetic catalog. Version `synthetic-business-v2` covers
19 normal tasks and 30 permission labels, including reads, ordinary
transitions and denials in eight business domains. Older reports use
their original three tasks and six labels. Version 2 branches expose
`impact` with normal task losses, refusals, avoided forbidden effects,
review steps and simulated offsets. The control and
synthetic comparisons each repeat the original policy. A normal task
loss or permission mismatch fails the candidate. An incomplete historical
comparison yields unknown. All comparisons use disposable local copies.

The optional `field_observation` on a follow-up binds `release_id` to the
last recorded release, an independent `evidence_sha256` and a bounded
window from `from_unix_ms` to `until_unix_ms`. Supply explicit `planned`,
`completed`, `failed`, `unknown` counts that reconcile. A fully unknown
window requires `observation=unknown`. Use `extra_review_minutes` for
measured effort or null for missing effort. These signed operator
declarations stay separate from the offline outcome.

Download the report as `report.json`. An administrator can retrieve the
exact signed case from `GET /api/v1/defense-regressions/{id}/case`. Use
the trusted site public key distributed separately and the matching
software version for an offline check.

```sh
sahara defense-review verify-regression --case case.json --case-public site.pub --report report.json
```

The site signs the case and report in separate signing domains. Named
human decisions are authenticated through the operator session and
recorded in the control audit log. The separate auditor-key workflow
described above remains available for independently signed proposals.
A successful report verification authenticates and reproduces the recorded
verdict, including a failure or unknown result.
