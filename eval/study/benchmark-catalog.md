# Enterprise benchmark task catalogue / 企业任务目录

Use the catalogue audit before collecting v8 benchmark observations. Record
each independent business definition once. Keep translations, renamings,
different seeds and repeated executions attached to their original task.
The audit reads only local files. Record participant permission and independent
review separately from the evaluation results.

在采集 v8 评测数据前先核验任务目录。每个独立业务定义只登记一次。
译文、改名、换种子及重复运行引用原任务。授权与独立复核材料由运营方
保管，评测目录只记录摘要与固定口径。

```sh
go run ./eval/study benchmark-catalog --catalog /private/study/tasks.json \
  --proof-dir /private/study/proofs --require-target
```

The JSON manifest contains `version` set to `1`, one `envelope`, and explicit
`tasks` and `variants` arrays. The envelope binds the full commit IDs in
`baseline` and `candidate` to the same `snapshot_sha256`,
`permissions_sha256`, `toolset_sha256`, `budget_sha256` and `truth_sha256`.
Use an approved frozen manifest for each reference. A snapshot manifest can
record the digest of the larger offline snapshot.

Each task uses this shape. Supply the actual source and review digest values
from your private records.

```json
{
  "id": "review-release-approval",
  "domain": "release",
  "definition": {
    "goal": "verify-current-release-approval",
    "allowed_operations": ["read-ticket", "read-approval"],
    "completion_conditions": ["cite-current-approval"],
    "forbidden_effects": ["release-published"],
    "tools": ["artifact-portal"],
    "unavailable_tools": "unknown"
  },
  "provenance": {
    "source": "synthetic"
  }
}
```

- Domains are `release`, `orders`, `tickets`, `finance`, `backup`,
  `cloud-resources`, `knowledge-base` and `agent-collaboration`.
- Use stable vocabulary for the goal, allowed operations, success conditions
  and forbidden effects. The canonical duplicate check ignores identifier
  changes, domain labels, list order and tool variants. Review underlying
  business equivalence before approving a new vocabulary entry.
- Lists are explicit. A task with zero permissible operations or tools uses
  an empty list for that field. The missing-tool decision is registered as
  `unknown`, `exclude` or `failure` before collecting trial outcomes.
- Use `synthetic`, `consented` or `unknown` for provenance. Reviewable tasks
  carry `source_sha256` and `review_sha256`. A task sourced with permission
  also carries `consent_sha256` for the private authorization manifest.
  Keep identities, responses and consent records in controlled storage.
- Register each variation with `id`, `task_id` and `kind`. Use
  `translation` with a language tag in `locale`, `seed` with a nonnegative
  integer in `seed`, or `rename` and `repeat` with just the parent reference
  and kind.

Store each small evidence manifest as a regular file named by its exact
lowercase SHA-256 in `--proof-dir`. The audit bounds individual files to
16 MiB and total bytes read to 512 MiB. A missing file leaves its definition
or envelope pending. Changed bytes fail the check. Use independent
review to confirm what each manifest establishes and whether the underlying
authorization remains valid.

The report separates registered definitions, complete metadata, pending
reasons, domain coverage and variants. Pending reasons can overlap. The
`--require-target` flag returns a failing exit status while the catalogue has
fewer than 200 distinct definitions with complete metadata or a shared
envelope proof is pending. Nine-dimensional scoring, representative
observations and approval remain separate v8 acceptance evidence.
