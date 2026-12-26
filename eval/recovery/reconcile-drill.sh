#!/usr/bin/env bash
set -euo pipefail

if [[ "$#" != 3 ]]; then
  printf 'Usage: %s PREVIOUS_BINARY CURRENT_BINARY OUTPUT_DIR\n' "$0" >&2
  exit 2
fi
previous=$1
current=$2
output=$3
script_dir=$(cd -- "$(dirname -- "$0")" && pwd)
mkdir -p -- "$output"
private=$(mktemp -d)
trap 'rm -rf -- "$private"' EXIT

python3 "$script_dir/rollback.py" --previous "$previous" --current "$current" \
  --capture-receipts "$private/capture" > "$output/rollback.json"
receipts="$private/capture/upgrade/receipts.json"
python3 "$script_dir/reconcile.py" --require-content --receipts "$receipts" \
  --snapshot "$private/capture/upgrade/control.db" > "$output/verified.json"

python3 "$script_dir/reconcile.py" --require-content --receipts "$receipts" \
  --snapshot "$private/capture/rollback/control.db" > "$output/projected.json"

loss_code=0
python3 "$script_dir/reconcile.py" --require-content --receipts "$receipts" \
  --snapshot "$private/capture/checkpoint/control.db" > "$output/loss.json" || loss_code=$?
test "$loss_code" -eq 1

pending_code=0
python3 "$script_dir/reconcile.py" --require-content --receipts "$receipts" > "$output/pending.json" || pending_code=$?
test "$pending_code" -eq 2

jq -es '
  .[0] as $verified | .[1] as $loss | .[2] as $pending | .[3] as $projected |
  all(.[]; .version == 2 and .verification == "content" and .scope == "lab") and
  (map(.ledger_sha256) | unique | length == 1) and
  ($verified.status == "verified" and $verified.snapshot_schema > $loss.snapshot_schema and
    $verified.counts.checkpointed.present == 1 and $verified.counts.acknowledged.present == 2) and
  ($projected.status == "verified" and $projected.snapshot_schema == $loss.snapshot_schema and
    $projected.counts.checkpointed.present == 1 and $projected.counts.acknowledged.present == 2) and
  ($loss.status == "failed" and $loss.counts.checkpointed.present == 1 and
    $loss.counts.acknowledged.missing == 2 and $loss.violations == ["acknowledged_event_missing"]) and
  ($pending.status == "pending" and $pending.counts.checkpointed.unknown == 1 and
    $pending.counts.acknowledged.unknown == 2 and $pending.pending_sources == ["center_snapshot"])
' "$output/verified.json" "$output/loss.json" "$output/pending.json" "$output/projected.json" >/dev/null
