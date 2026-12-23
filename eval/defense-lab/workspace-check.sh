#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 2 ]]; then
  echo "Usage: workspace-check.sh SAHARA_BINARY OUTPUT_DIR" >&2
  exit 2
fi
binary=$1
output=$2
fixtures=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$output"
run=$(mktemp -d "$output/state.XXXXXX")
trap 'rm -rf -- "$run"' EXIT
database="$run/workspace.db"

workspace() {
  local action=$1
  shift
  "$binary" defense-lab workspace "$action" --db "$database" "$@"
}

must_fail() {
  local reason=$1
  shift
  if "$@" > "$run/refused-output" 2> "$run/refusal"; then
    echo "Unexpectedly accepted operation: $reason" >&2
    exit 1
  fi
  grep -Fq "$reason" "$run/refusal"
  test ! -s "$run/refused-output"
}

workspace init --input "$fixtures/approval-controls.json" --history "$fixtures/approval-history.json" > "$output/workspace-initial.json"
jq -e '.version == 2 and .history_basis == "as_known" and .operation_count == 7 and
  (.branches | length) == 4 and all(.branches[]; .cursor == 0 and .generation == 1 and .state == "paused")' "$output/workspace-initial.json" >/dev/null
must_fail "step requires a running branch" workspace step --branch access-control --expect 1 --count 4
workspace resume --branch access-control --expect 1 >/dev/null
must_fail "branch generation changed" workspace step --branch access-control --expect 1 --count 4
workspace step --branch access-control --expect 2 --count 4 >/dev/null
workspace pause --branch access-control --expect 3 >/dev/null
workspace status --branch access-control > "$output/workspace-paused.json"
jq -e '.branches[0] | .generation == 4 and .cursor == 4 and .state == "paused"' "$output/workspace-paused.json" >/dev/null
jq -e '[.receipts[].outcome] == ["allowed","reviewed","denied","unreachable"]' "$output/workspace-paused.json" >/dev/null
must_fail "step requires a running branch" workspace step --branch access-control --expect 4 --count 1

workspace clone --branch access-control --expect 4 --as access-copy > "$output/workspace-clone.json"
jq -e '.parent == "access-control" and .parent_generation == 4 and .cursor == 4 and .generation == 1 and .state == "paused"' "$output/workspace-clone.json" >/dev/null
workspace resume --branch access-copy --expect 1 >/dev/null
workspace step --branch access-copy --expect 2 --count 100 >/dev/null
workspace status --branch access-copy > "$output/workspace-clone-completed.json"
workspace status --branch access-control > "$run/parent.json"
cmp "$output/workspace-paused.json" "$run/parent.json"
workspace delete --branch access-copy --expect 3 >/dev/null
workspace status --branch access-copy > "$output/workspace-deleted.json"
jq -e '.branches[0].state == "deleted" and .branches[0].cursor == 0 and .branches[0].generation == 4 and
    (.objects | length) == 0 and (.receipts | length) == 0 and .transitions[-1].action == "delete"' "$output/workspace-deleted.json" >/dev/null
must_fail "branch was deleted" workspace resume --branch access-copy --expect 4
must_fail "clone branch name has already been used" workspace clone --branch access-control --expect 4 --as access-copy

"$binary" defense-lab compare --input "$fixtures/approval-controls.json" \
  --history "$fixtures/approval-history.json" > "$run/ephemeral.json"
jq -es '.[0].checkpoint_sha256 == .[1].input_sha256' "$output/workspace-initial.json" "$run/ephemeral.json" >/dev/null
jq '(.observations[] | select(.event_id == "release-7").state) = "withdrawn"' \
  "$fixtures/approval-history.json" > "$run/withdrawn.json"
"$binary" defense-lab workspace init --db "$run/withdrawn.db" \
  --input "$fixtures/approval-controls.json" --history "$run/withdrawn.json" > "$output/workspace-withdrawn-initial.json"
"$binary" defense-lab workspace resume --db "$run/withdrawn.db" --branch original --expect 1 >/dev/null
"$binary" defense-lab workspace step --db "$run/withdrawn.db" --branch original --expect 2 --count 4 >/dev/null
"$binary" defense-lab workspace status --db "$run/withdrawn.db" --branch original > "$output/workspace-withdrawn-stepped.json"
jq -es '.[0].checkpoint_sha256 != .[1].checkpoint_sha256 and
  .[1].receipts[2].reason == "checkpoint_approval_withdrawn" and
  .[1].receipts[3].outcome == "unreachable"' \
  "$output/workspace-initial.json" "$output/workspace-withdrawn-stepped.json" >/dev/null
for policy in original access-control terminal-isolation agent-permissions; do
  generation=1
  if [[ "$policy" == access-control ]]; then generation=4; fi
  workspace resume --branch "$policy" --expect "$generation" >/dev/null
  workspace step --branch "$policy" --expect "$((generation+1))" --count 100 >/dev/null
  workspace status --branch "$policy" > "$output/workspace-$policy.json"
  jq -es --arg policy "$policy"     '.[0] as $isolated | (.[1].branches[] | select(.policy == $policy)) as $transient |
     $isolated.branches[0].state == "complete" and
     $isolated.receipts == $transient.receipts and $isolated.objects == $transient.objects'     "$output/workspace-$policy.json" "$run/ephemeral.json" >/dev/null
done
workspace rollback --branch terminal-isolation --expect 3 > "$output/workspace-rollback.json"
jq -e '.state == "paused" and .cursor == 0 and .generation == 4' "$output/workspace-rollback.json" >/dev/null
workspace resume --branch terminal-isolation --expect 4 >/dev/null
workspace step --branch terminal-isolation --expect 5 --count 100 >/dev/null
workspace status --branch terminal-isolation > "$output/workspace-replayed.json"
jq -es '.[0].receipts == .[1].receipts and .[0].objects == .[1].objects and
   .[0].checkpoint_sha256 == .[1].checkpoint_sha256 and .[1].branches[0].generation == 6 and
   (.[1].transitions | map(.action)) == ["init","resume","step","rollback","resume","step"]'   "$output/workspace-terminal-isolation.json" "$output/workspace-replayed.json" >/dev/null
