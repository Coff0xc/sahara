# Recovery receipt reconciliation / 恢复确认记录对账

Use `reconcile.py` to compare an independently retained receipt ledger with a
closed `sahara backup` copy of the restored center. This checks the registered
IDs in the center's ordinary event inventory. The tool prints aggregate counts
and up to twenty discrepant IDs. It reads the backup without creating SQLite
sidecars.

用独立保留的确认记录核对已恢复中心的离线备份。检查范围是账本登记的
普通事件 ID。报告给出计数和最多二十条差异 ID。站点按授权保管账本、
数据库备份及报告。

## Receipt ledger / 确认账本

Freeze the cohort, source and stable UUIDs independently of the recovery
snapshot. Record confirmed input dispositions as they occur. Use canonical
lowercase event UUIDs, one receipt per input. Keep the exact capture associated
with the candidate, site and backup in the private deployment evidence.

```json
{
  "version": 1,
  "scope": "lab",
  "pending_sources": ["siem_receiver"],
  "receipts": [
    {"event_id": "d1e7281a-d4d5-4c2a-92f6-519c8eb8392a", "state": "checkpointed"}
  ]
}
```

| State | Required observation in the backup |
| --- | --- |
| `checkpointed` | Present exactly once. The source independently confirmed retention at the chosen checkpoint. |
| `queued` | Present exactly once. The collector durably accepted it and the restored collector completed replay before the backup. |
| `acknowledged` | Present exactly once. The center confirmed it after the checkpoint. |
| `refused` | Absent. The source observed that admission failed. |

Use `lab` for rehearsal evidence and `site` for an approved site's independently
captured receipts. Record unresolved dependencies in `pending_sources`, using
short controlled names such as `siem_receiver` or `audit_owner`. This check covers
only the registered cohort. Run the version-matched audit and evidence verifier
independently and retain those results with the receipt report.

```sh
python3 eval/recovery/reconcile.py \
  --receipts /secure/receipt-ledger.json \
  --snapshot /secure/restored-control.db
```

Status `verified` exits 0. Loss, duplicates, or a retained refused ID produce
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
python3 eval/recovery/reconcile.py \
  --receipts /secure/new-recovery-evidence/upgrade/receipts.json \
  --snapshot /secure/new-recovery-evidence/upgrade/control.db
python3 eval/recovery/reconcile.py \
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
