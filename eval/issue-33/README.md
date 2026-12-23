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
