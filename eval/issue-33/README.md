# Issue #33 validation evidence

These records are from the December 23, 2026 Cloud validation. The fixtures
use synthetic data. Production rollout uses a separate site acceptance gate. The acceptance scope is documented
in the [delivery report](../../docs/issue-33-delivery.md).

| Artifact | Execution |
| --- | --- |
| `history.json`, `defense-comparison.json`, `defense-regression.json` | Installed CLI entry points with all listeners stopped. A/A matches. A weaker access scope fails the registered gate. The comparison and history checks include an independently retained late withdrawal. |
| `case.json`, `case-after-retention.json`, `case.pub` | Actual redacted case exports from the authenticated API before and after a retained origin was removed. Verify with the dedicated example public key. |
| `protocol.json` | Loopback pilot and two enterprise bundles with real processes, HTTP, Paramiko exec and PTY, and two independent MCP transports. Recovery uses the real encrypted evidence and audit storage. |
| `workbench-browser.json`, `deployment-checks.json`, `egress.txt` | Chromium 156 scripts for English, narrow Simplified Chinese, keyboard navigation, private download and logout, plus real Compose, browser, and isolated network namespace tests. HTML interaction timing belongs to these scripts. |
| `capacity-baseline.jsonl`, `capacity-candidate.jsonl` | Same-workload synthetic SQLite control-plane runs at 1,000, 10,000, 50,000 and 100,000 seeded sessions. Each scale runs 1,200 writes and both read endpoints. |
| `ab-*.jsonl`, `ab-anchor.txt` | Repeated A/B/B/A trials at 10,000 and 100,000 sessions using PR #32 and the candidate. Both binaries use the same anchor, request volume and sampling instructions. |
| `replay-1000.json`, `outage-30m-10000.json`, `pressure-10000.json` | Real loopback outage and restart, 30 minutes of paced inputs, ID-by-ID reconciliation, queue refusals, and separate real HTTP 429 and 503 responses. |
| `restore-two-nodes.json`, `schema-*-20-*.json` | Two-node restore and rollback from schema 11, 12, 15 and 18. The post-checkpoint missing events are deliberately retained negative controls. |

Re-run the commands from the repository root:

```sh
bash eval/defense-lab/check.sh "$(command -v sahara)" /path/to/defense-results
sahara case-verify --public eval/issue-33/results/case.pub eval/issue-33/results/case.json
sahara case-verify --public eval/issue-33/results/case.pub eval/issue-33/results/case-after-retention.json
GOMAXPROCS=4 bash eval/capacity/compare.sh /path/to/capacity-results
GOMAXPROCS=4 go run ./eval/capacity -recovery 10000 -outage 30m
GOMAXPROCS=4 go run ./eval/capacity -pressure 10000
```

To generate a new verified case pair, create an empty directory for the example
files and run:

```sh
SAHARA_TEST_CASE_CAPTURE_DIR=/absolute/empty/path   go test ./internal/control -run '^TestWorkflowTimelineTracesRetainedEventsAndSignedProvenance$' -count=1
```

Each capture uses a fresh signing key. The capture files include the public key.

Follow the CI protocol and deployment jobs for the pinned test dependencies and
exact commands. To verify the collected files, run `sha256sum -c SHA256SUMS`
inside `results/`. [CI workflow](../../.github/workflows/verify.yaml)

## Schema 21 and follow-up

The local reports under `followup/` use synthetic data and isolated processes.
The persistent workspace reports use `2bfb47a56762f48d596bfa31cd3d6933386bde0e`
for the replay implementation and were generated before committing that
implementation. The protocol, recovery and inventory reports use runtime code from
`ac615546fc2812c652a882382280021aeb506ccb`. Hosted verification reruns the
checks against the current PR checkout.

| Artifact | Execution |
| --- | --- |
| `workspace/*.json` | Fresh CLI processes, four paused branches, exact agreement with the disposable comparison and a repeated terminal-isolation replay after rollback. Covers generation checks, clone lineage and deletion. |
| `advisory-review.json` | Authenticated management API histories for the original assessment, the later catalog candidate, retraction after source retention expires, and the corrected catalog. Includes the audit API verification result and the three matching receipt digests. |
| `benchmark-catalog.json` | Actual CLI run on the `c6b8dbe` catalogue implementation. One synthetic definition and two translations remain one definition, with zero complete metadata entries because independent review is absent. The 200-definition gate exits 1. |
| `world-inventory-result.json` | Two approved imports into an existing synthetic scenario, exact six-change diff and verified bundle. Checks a wrong approval and an independent site mismatch. |
| `recovery/schema-*-21-*.json` | Actual upgrade to 21 and restore of the previous backup, from official 2.10.1 (schema 11), main `0c0a41d`, `d4b0888`, draft #32 `f581416` and the preceding candidate `84d8985`. Wrong-key restore and high-schema use by the previous binary were refused throughout. |
| `recovery/{rollback,verified,loss,pending}.json` | One unchanged receipt-ledger digest across all three reconciliation reports. The upgraded backup retained all three registered IDs, the older checkpoint retained one, and an absent backup left all three unknown. |
| `protocol.json`, `two-node-restore.json` | Subsequent HTTP, SSH exec, SSH PTY and two-client MCP regression and real two-node restore. Checks 110 encrypted retained evidence rows, eight verified handoffs and one expected missing post-checkpoint acknowledgement in the restore drill. |
| `capacity-smoke.jsonl`, `replay-1000.json`, `pressure-10000.json` | Single-center capacity smoke, 1,000 queued inputs surviving restart with zero missing or duplicate rows, and separate 10,000 durable refusal pressure with HTTP 429 and 503 observed. |
| `outage-30m-10000.json` | Actual 30-minute loopback interruption using the archived `ac61554` runtime source. All 10,000 inputs survived restart and were reconciled by ID. The center drained the backlog in 44.09 seconds while acknowledging 7,596 concurrent writes. |
| `paired-capacity/`, `candidate-ab/` | Same-fixture sequential measurements at four scales with the instrumented schema 15 baseline, followed by A/B/B/A against the preceding schema 20 candidate at 10,000 and 100,000 sessions. The latter preserves the shared time anchor and exact source commits. |
| `deployment-acceptance.json`, `workflow-browser.json` | Actual Docker Compose and Chromium results on the local cloud. Five deployment tests and 13 selected live browser tests passed. The separate scripted UI regression ran English desktop, Simplified Chinese narrow layout and English keyboard flow. |

```sh
binary="$(command -v sahara)"
bash eval/defense-lab/workspace-check.sh "$binary" /path/to/workspace-results
python3 eval/issue-33/world-inventory.py --binary "$binary" --output /path/to/world-results
bash eval/recovery/reconcile-drill.sh /path/to/previous-sahara "$binary" /path/to/recovery-results
GOMAXPROCS=4 go run ./eval/capacity -recovery 10000 -outage 30m
go test ./internal/control ./internal/store -run 'Test(CaseAdvisory|ExactAdvisory)' -count=1
(cd eval/issue-33/followup && sha256sum -c SHA256SUMS)
```

Regenerate the advisory review capture with an existing empty directory.
The example records use synthetic observations and catalogs. The test
checks the three receipt digests against the audit API and exports only the
case histories and selected audit receipt metadata.

```sh
SAHARA_TEST_ADVISORY_CAPTURE_DIR=/absolute/empty/path go test -count=1 -v ./internal/control -run '^TestCaseAdvisoryReevaluationPreservesHistoryAndRetraction$'
```
