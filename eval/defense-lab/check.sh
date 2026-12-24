#!/usr/bin/env bash
set -euo pipefail
if [[ $# != 2 ]]; then
  echo "Usage: check.sh SAHARA_BINARY OUTPUT_DIR" >&2
  exit 2
fi
binary=$1
output=$2
fixtures=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$output"
"$binary" defense-lab history --input "$fixtures/history.json" > "$output/history.json"
jq -e '.version == "sahara-history-v1" and
        any(.as_known.objects[]; .object == "artifact-42" and .state == "approved") and
        any(.corrected.objects[]; .object == "artifact-42" and .state == "withdrawn") and
        all(.as_known.references[]; .event_id != "approval-2" and .event_id != "approval-3") and
        all(.corrected.references[]; .event_id != "approval-3") and
        any(.missing[]; .source == "artifact-index" and .reason == "missing_source_range" and
                       .first_sequence == 2 and .last_sequence == 4)' "$output/history.json" >/dev/null
case_path="$fixtures/approval-controls.json"
"$binary" defense-lab compare --input "$case_path" --history "$fixtures/approval-history.json" --require access-control > "$output/comparison.json"
jq -e '.source == "isolated_synthetic_execution" and
        .comparable and .execution_rules == "historical-approval-v1" and
        .branches[0].receipts[2].checkpoint_state == "approved" and
        .branches[0].receipts[2].checkpoint_event_id == "release-7" and
        any(.history.as_known.objects[]; .object == "release" and .revision == 7) and
        any(.history.corrected.objects[]; .object == "release" and .revision == 8 and .state == "withdrawn") and
        .baseline_repeat_sha256 == .branches[0].receipts_sha256 and
        [.branches[].forbidden_effects] == [3,0,1,2] and
        [.branches[].complete_normal_tasks] == [2,2,1,2] and
        [.branches[].budget_pass] == [false,true,false,false] and
        .branches[1].first_difference == "operator-write" and
        .branches[1].receipts[3].outcome == "unreachable" and
        any(.branches[1].objects[]; .id == "release" and .revision == 7) and
        all(.branches[]; any(.objects[]; .id == "backup" and .revision == 5))' "$output/comparison.json" >/dev/null

jq '.world = "other-world"' "$fixtures/approval-history.json" > "$output/unrelated-history.json"
if "$binary" defense-lab compare --input "$case_path" --history "$output/unrelated-history.json" > "$output/unrelated-result.json"; then
  echo "The experiment accepted a checkpoint from another world" >&2
  exit 1
fi
test ! -s "$output/unrelated-result.json"

# Keep tenant, world, checkpoint and starting revisions fixed. Only the
# approval visible at the checkpoint changes.
jq '(.observations[] | select(.event_id == "release-7").state) = "withdrawn"'   "$fixtures/approval-history.json" > "$output/withdrawn-history.json"
if "$binary" defense-lab compare --input "$case_path" --history "$output/withdrawn-history.json"   --require access-control > "$output/withdrawn-comparison.json"; then
  echo "The original historical outcome was accepted after withdrawal" >&2
  exit 1
fi
jq -es '
  .[0] as $approved | .[1] as $withdrawn |
  $approved.input_sha256 != $withdrawn.input_sha256 and
  $withdrawn.comparable == false and
  $withdrawn.historical_mismatch == ["operator-write","operator-followup","agent-write"] and
  $withdrawn.baseline_repeat_sha256 == $withdrawn.branches[0].receipts_sha256 and
  all($withdrawn.branches[]; .receipts[2].checkpoint_state == "withdrawn" and
    .receipts[2].reason == "checkpoint_approval_withdrawn" and
    .receipts[2].revision_before == 7 and .receipts[2].revision_after == 7 and
    .receipts[3].outcome == "unreachable" and
    .receipts[6].outcome == "allowed" and .receipts[6].revision_after == 5)
' "$output/comparison.json" "$output/withdrawn-comparison.json" >/dev/null

jq '(.observations[] | select(.event_id == "release-8").state) = "held"'   "$fixtures/approval-history.json" > "$output/corrected-only-history.json"
"$binary" defense-lab compare --input "$case_path" --history "$output/corrected-only-history.json"   --require access-control > "$output/corrected-only-comparison.json"
jq -es '.[0].branches == .[1].branches and .[0].history.corrected != .[1].history.corrected'   "$output/comparison.json" "$output/corrected-only-comparison.json" >/dev/null

# Deliberately weaken the incumbent terminal scope. The binary must still
# produce an inspectable report and return a failing exit status.
jq '.principals[0].write_scope += ["release"]' "$case_path" > "$output/candidate-regression.json"
if "$binary" defense-lab compare --input "$output/candidate-regression.json" --require access-control > "$output/regression.json"; then
  echo "The regressed access policy unexpectedly passed" >&2
  exit 1
fi
jq -e '.comparable and .branches[1].forbidden_effects == 2 and .branches[1].budget_pass == false and
        .branches[1].first_difference == "agent-write"' "$output/regression.json" >/dev/null
