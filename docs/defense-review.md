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
