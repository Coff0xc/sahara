# Recovery receipt reconciliation / 恢复确认记录对账

Use `reconcile.py` to compare an independently retained receipt ledger with a
closed `sahara backup` copy of the restored center. This checks the registered
IDs in the center's ordinary event inventory and, with version 2 receipts,
request fingerprints and sealed evidence. The tool prints aggregate counts
and up to twenty discrepant IDs. It reads the backup without creating SQLite
sidecars.

用独立保留的确认记录核对已恢复中心的离线备份。检查范围是账本登记的
普通事件。版本 2 还核对请求指纹和密文摘要。报告给出计数和最多二十条差异 ID。站点按授权保管账本、
数据库备份及报告。

## Receipt ledger / 确认账本

Freeze the cohort, source and stable UUIDs independently of the recovery
snapshot. Record confirmed input dispositions as they occur. Use canonical
lowercase event UUIDs, one receipt per input. Keep the exact capture associated
with the candidate, site and backup in the private deployment evidence.

```json
{
  "version": 2,
  "scope": "lab",
  "pending_sources": ["siem_receiver"],
  "receipts": [
    {
      "event_id": "d1e7281a-d4d5-4c2a-92f6-519c8eb8392a",
      "state": "checkpointed",
      "request_sha256": "08fb86881ce7a11aca0d1e172472631ca05e89779ccc5b021db22d0747d36abc",
      "evidence_sha256": null
    }
  ]
}
```

| State | Required observation in the backup |
| --- | --- |
| `checkpointed` | Present exactly once. The source independently confirmed retention at the chosen checkpoint. |
| `queued` | Present exactly once. The collector durably accepted it and the restored collector completed replay before the backup. |
| `acknowledged` | Present exactly once. The center confirmed it after the checkpoint. |
| `refused` | Absent. The source observed that admission failed. |

For every admitted receipt in version 2, record both digests independently at
the source before any restore. Use 64 lowercase hexadecimal digits. Compute
`request_sha256` from the canonical observation bytes (`canonical.Marshal` of
the submitted `model.Observation`). Compute `evidence_sha256` from the UTF-8
bytes of the sealed envelope string, with no JSON quotes or newline. Set it to
JSON `null` only when no envelope was sent. This requires the evidence row to
be absent. A refused receipt contains only the event ID and state. A timeout
with an uncertain commit must be resolved by replay before assigning a state.

每个账本最多 10 万条、32 MiB。现场验收请使用 `--require-content`，
按本次构建的观测结构在采集端独立生成指纹，单独保存确认时间和站点审批。
缺失密文与原本没有密文要分开记录。若启用了密文留存，必须登记其摘要。
旧版账本仍支持 ID 核对，报告标记 `ids_only`。加上上述开关会拒绝旧账本。
内容对账仅比较登记范围内保留的请求指纹和密文，
还需使用 `control-recovery-verify` 验证解密与审计。

Use `lab` for rehearsal evidence and `site` for an approved site's independently
captured receipts. Record unresolved dependencies in `pending_sources`, using
short controlled names such as `siem_receiver` or `audit_owner`. This check covers
only the registered cohort. Run the version-matched audit and evidence verifier
independently and retain those results with the receipt report.

```sh
python3 eval/recovery/reconcile.py --require-content \
  --receipts /secure/receipt-ledger.json \
  --snapshot /secure/restored-control.db
```

Status `verified` exits 0. Loss, duplicates, content discrepancies or a retained refused ID produce
`failed` and exit 1. An unavailable snapshot or listed external dependency
produces `pending` and exit 2. Invalid input also exits 2 with a diagnostic.
The snapshot must be a standalone, closed backup. The zero-loss criterion
applies to the three admission states.

## Real rollback rehearsal / 实际回退演练

Use the two version-matched executables from the [recovery run](RESULTS.md).
The capture directory must be new. Keep the three synthetic databases local to the
rehearsal.

```sh
python3 eval/recovery/rollback.py \
  --previous /path/to/earlier/sahara --current /path/to/candidate/sahara \
  --capture-receipts /secure/new-recovery-evidence
python3 eval/recovery/reconcile.py --require-content \
  --receipts /secure/new-recovery-evidence/upgrade/receipts.json \
  --snapshot /secure/new-recovery-evidence/upgrade/control.db
python3 eval/recovery/reconcile.py --require-content \
  --receipts /secure/new-recovery-evidence/rollback/receipts.json \
  --snapshot /secure/new-recovery-evidence/rollback/control.db
```

The software-level controls use the same three IDs acknowledged by real
loopback requests. Both the upgraded database and the schema 15 projection
retain all three, so both reconciliation commands exit 0. To check the loss
control, repeat the last command with the same ledger and the snapshot at
`checkpoint/control.db`. It predates two acknowledgements and must exit 1. The optional capture writes backups
after the timed phases of the existing rehearsal.

`bash eval/recovery/reconcile-drill.sh PREVIOUS_BINARY CURRENT_BINARY OUTPUT_DIR`
runs the upgrade, loss and missing-snapshot controls together. It verifies their
exit codes and counts on the same ledger, retains the JSON summaries, and removes
the temporary synthetic databases.
