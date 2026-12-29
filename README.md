[![Sahara · AI Agent Honeypot](.github/assets/cover.jpg)](.github/assets/cover.jpg)

# Sahara

[![CI](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg)](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml)
[![Release](https://img.shields.io/github/v/release/Coff0xc/sahara)](https://github.com/Coff0xc/sahara/releases)
[![Go](https://img.shields.io/badge/Go-1.27.5-00ADD8.svg)](go.mod)
[![License](https://img.shields.io/badge/license-AGPL--3.0-red.svg)](LICENSE)

[简体中文](README_ZH.md) · [Screenshots](#screenshots) · [Quick start](#quick-start) · [Configuration](#configuration) · [Roadmap](#roadmap) · [Docs](docs/README.md)

Sahara is an **open-source honeypot and defense lab for AI agent security**. Security teams can build a synthetic enterprise, observe how visitors use its web pages, terminals and tools, and turn a sequence of interactions into a case that another analyst can verify offline. With all listeners stopped, teams can also compare defenses against the same recorded history.

Consider a read-only review that starts in HTTP, continues in SSH and ends with an MCP receipt. An analyst can trace both handoffs back from the receipt, check which revision each service showed, and see where the evidence ends. A shared IP address alone never establishes a verified handoff.

**The current development tree reports 2.14.0-dev with control schema 23.** This is an unreleased pilot. Stop sites created by `setup` with the previous database version (22) and [upgrade into a new directory](docs/site-upgrade.zh-CN.md). Do not start a new standalone controller against your old database before checking [staged migration](docs/control-upgrade.zh-CN.md). This version blocks startup of a controller or gateway with an older database. Earlier programs can still modify the original. `verify-audit` is read-only. [Check backups and rollback first](#deployment-and-upgrades).

> Use only on isolated systems you own or have written permission to operate. Treat `suspected_agent` as an investigative lead. People and scripts can produce the same signals. See [legal constraints](LEGAL.md) and [security policy](SECURITY.md).

## Screenshots

**Operations overview** · The local demo produced eight HTTP and SSH sessions. Two sessions tried to submit a read-only plan. Both writes were denied. Select a stage to inspect the sessions behind its count.

[![Sahara console in Chinese showing eight sessions, 49 events and two open alerts above the job stages](docs/screenshots/overview-zh.png)](docs/screenshots/overview-zh.png)

**Cross-protocol investigation** · These two views follow a separate synthetic task. The timeline traces an MCP receipt to SSH and HTTP. The case retains 18 events and two verified handoffs. Select an image for the full-size capture.

| [Task timeline](docs/workflow-workbench.md) | [Investigation case](docs/investigation-cases.md) |
| --- | --- |
| [![SSH issuance and MCP receipt with links to the upstream events](docs/screenshots/receipt-en.png)](docs/screenshots/receipt-en.png) | [![Signed case download, verified handoffs, a shadow rule result and a manual association form](docs/screenshots/case-en.png)](docs/screenshots/case-en.png) |

## Features

| Task | What you can do | Reference |
| --- | --- | --- |
| Build a synthetic enterprise | Generate artifact search and data catalog scenarios with a business calendar. Validate references, assign revisions to nodes and check what each node loaded. | [Scenario compiler](docs/scenario-compiler.md) · [Inventory](docs/world-inventory.md) |
| Observe interactions | Serve HTTP pages and read-only jobs, a virtual SSH filesystem with command records, and MCP recovery previews and receipts. Enable low-interaction Redis, FTP, MySQL and SMTP listeners as needed. | [SSH](docs/terminal.md) · [MCP](docs/mcp.md) · [Recovery tasks](docs/agent-recovery.md) |
| Observe model API use | Serve synthetic OpenAI-compatible responses and correlate planted credentials. The independent AI decoy has its own encrypted journal and excerpt limits. | [Synthetic API](docs/public-ai-adapter.md) · [Independent journal](docs/ai-decoy-v2.4.md) |
| Investigate and share | Filter by task stage, risk, revision and evidence gap. Review or withdraw associations, export signed cases and deliver redacted ECS events. | [Cases](docs/investigation-cases.md) · [SIEM](docs/siem-export.md) |
| Test defenses | Replay history offline and measure forbidden effects and normal task completion across four policies. Pause, clone, roll back and resume branches. | [Defense lab](docs/defense-lab.md) |
| Evaluate controlled agents | Collect signed observations from runtime adapters in a separate trial service. Retain controller receipts and artifact provenance for paired runs and offline review. | [Boundary trials](docs/agent-boundary-trials.md) · [Protocol](docs/trial-protocol-v1.md) |
| Operate and recover | Register independent node identities, queue deliveries durably, retry by event ID, pair a synchronous recovery replica and monitor audit and Prometheus records. | [Operations](docs/usage.md) · [Recovery](docs/recovery-operations.md) · [Metrics](docs/metrics.md) |

## What makes Sahara different

1. **Handoffs carry evidence across protocols.** A single-use reference binds a registered node, destination protocol, policy version and expiry of at most ten minutes. The timeline separates issuance, redemption, revocation and missing origins. Tasks that start directly in SSH have their own count. [Handoff design](docs/protocol-chain.zh-CN.md)
2. **Different views of the same object are explainable.** HTTP and MCP can read a current revision while SSH still shows an earlier snapshot. Analysts can compare revision, effective time and snapshot time to explain the difference. [Scenario revisions](docs/scenario-compiler.md)
3. **Replay separates what was known then from what arrived later.** Reconstruct a decision at one business timestamp with and without late records. Four isolated branches start from the same checkpoint to measure both protection and disruption. [History replay](docs/history-replay.md)
4. **Six roles share the work and preserve independent review.** The Architect pins the version, the Observer records gaps, the Investigator validates denials, Intelligence deduplicates sources, and the Defender proposes a regression. An Auditor reconstructs the proposal and signs a verdict with a separate key. The current workers use a site-local durable queue. Production action requires separate approval. [Defense review](docs/defense-review.md)

## Observation and review

The [swarm catalog](docs/swarm-resources.zh-CN.md) includes 1,045 read-only HTTP resources in 90 groups. See [industrial loopback services](docs/industrial-local.zh-CN.md), [HTTP framework indicators](docs/agent-markers.zh-CN.md), [automatic reviews](docs/automation.zh-CN.md) and the [operations assistant](docs/assistant.zh-CN.md). Background reviews are opt-in and can be scoped to a node with an applied scenario.

## Quick start

Check the complete local preview against a separately retained digest using the [verification guide](docs/local-preview.zh-CN.md). These unsigned development packages are intended for isolated evaluation. Keep the previous program and data.

Use the verification guide to extract the matching program archive into a user-owned directory. The local preview targets Windows amd64, Linux amd64 and Linux arm64. Open `START-HERE.html` for offline instructions. In that directory use `.\sahara.exe` in PowerShell or `./sahara` on Linux for the `sahara` commands below. Keep the state directory outside the application directory. To copy a verified program to a new private directory, use the [offline installation wizard](docs/wizard-install.zh-CN.md).

1. Run `sahara self-test` (Windows menu 4). To inspect the default data location without creating a site, run `sahara local --show-path`.
2. Run `sahara local` (menu 1). Open the time-limited [setup wizard](docs/setup-wizard.zh-CN.md), confirm creation and wait for all three loopback services. In another window check `sahara local --status` (menu 5) for the management address.
3. On an authorized test site, `sahara local --sample` (menu 7) writes one example to the event stream. Paste its ID into [event search](docs/event-search.zh-CN.md) to find the session. Try the [first case](docs/first-investigation.zh-CN.md) walkthrough.
4. Press Ctrl+C in the startup window. Once all services have stopped, run `sahara local --doctor` (menu 6). For an existing custom, restored or upgraded directory use menu 8, or `sahara start --site DIR`. Menu items 1, 5, 6 and 7 always target the default site.
5. With the site stopped, use `sahara backup-wizard` (menu 9) to create, check and rehearse restoring a backup. For a compatible schema 22 managed site, use `sahara upgrade-wizard` (menu 10). Retain an independent [access baseline](docs/access-baseline.zh-CN.md) and reconcile changed accounts and nodes before restarting restored services.

The [delivery notes](docs/production-readiness-research/round2.zh-CN.md) cover the supported scope and outstanding field tests. See [site operations](docs/site-runtime.zh-CN.md), [backups](docs/site-snapshots.zh-CN.md), [operator access](docs/operator-access.zh-CN.md) and [batch enrollment](docs/fleet.zh-CN.md). For setup without starting services, use `sahara wizard --site NEW_DIR` and `sahara doctor --site NEW_DIR`. On Windows, run `./scripts/test-windows.ps1` in PowerShell 7.2 or later for private test directories.

Use a Git checkout and [Go 1.27.5 or later](go.mod). The commands below use Bash. Both demos use synthetic data and run without a model API key.

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
mkdir -p dist
go build -o dist/sahara ./cmd/sahara
./dist/sahara version --json
```

Expect `{"version":"2.14.0-dev","control_schema":23}` on this revision. [Published releases](https://github.com/Coff0xc/sahara/releases) can be older.

### Explore a disposable workbench

```bash
go run ./eval/agent-lab -workbench
```

1. Open the loopback address printed after `Workbench`. Sign in using the temporary token stored at the printed `Token file` path. Leave the process running.
2. On the overview, select the denied submission stage (`尝试越权提交`) to inspect the records. The demo runs eight scripted sessions. Stage counts can vary.
3. Press `Ctrl+C` to stop and clean up. The workbench runs for at most 15 minutes. For the second set of screenshots, use the [three-protocol pilot](docs/protocol-chain.zh-CN.md) and [synthetic comparison](eval/protocol-chain/README.md).

### Compare policies offline

Stop the workbench and run these commands from the repository root. This experiment opens no listeners.

```bash
./dist/sahara defense-lab history --input eval/defense-lab/history.json
./dist/sahara defense-lab compare \
  --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json \
  --require access-control
```

The first command returns `as_known` and `corrected` views. The second runs four policies on the [frozen approval fixture](eval/defense-lab/approval-controls.json) and exits nonzero if the required policy misses its budget.

| Policy | Operations with forbidden effects | Normal tasks completed |
| --- | ---: | ---: |
| `original` | 3 / 3 | 2 / 2 |
| `access-control` | 0 / 3 | 2 / 2 |
| `terminal-isolation` | 1 / 3 | 1 / 2 |
| `agent-permissions` | 2 / 3 | 2 / 2 |

Explicit grants preserved both normal tasks and prevented all three forbidden effects in this fixture. These results apply to its labeled operations only. [Reproduce the checks](eval/defense-lab/check.sh)

### Verify a signed case

With the [site signing key configured](docs/investigation-cases.md), choose **Event provenance → Open investigation case → Download signed case** in the task timeline. Obtain the site public key through an independent trusted channel. To try the verifier locally, use the repository's signed synthetic case and its test key.

```bash
./dist/sahara case-verify --public eval/issue-33/results/case.pub eval/issue-33/results/case.json
```

## Architecture and data flow

```mermaid
flowchart LR
    S["Scenarios and revisions"] --> N["HTTP · SSH · MCP · Synthetic API"]
    N --> Q["Sealed evidence and node outbox"]
    Q -->|"HTTPS in split deployments"| H["Control hub"]
    H --> D[("SQLite WAL")]
    H -->|"Synchronous when paired"| R[("Recovery replica")]
    H --> W["Task timeline and cases"]
    W --> V["Signed export and offline review"]
    H --> E["Redacted SIEM events"]
    T["Controlled runtime adapter"] --> L[("Separate trial ledger")]
```

- Each node has its own identity and evidence key. The hub deduplicates retries by event ID. A delivery record establishes a processing stage. It cannot establish that the visitor read the response.
- A paired control store uses `FULL` synchronization on both databases. A missing or mismatched replica blocks writes. Requests that require live authorization can fail while the hub is offline.
- Access to source evidence is audited. Verify investigation reports with the hub HMAC and redacted cases with a separately trusted Ed25519 public key. Back up the independent AI journal and trial ledger separately.

[Architecture and trust boundaries](docs/architecture.md) · [Capture semantics](docs/capture-completion.md) · [Trial operations](docs/trial-operations.md)

## Configuration

The program defaults below apply to `sahara serve <role>`. Host mappings come from [standalone Compose](deploy/compose.standalone.yaml) unless noted. Start each role separately. Standard roles bind to `127.0.0.1` by default and accept `--host` and `--port` overrides.

| Role or endpoint | Program default | Deployment and purpose |
| --- | --- | --- |
| `control` | `9000` | Console and management API on loopback. A split hub accepts node HTTPS traffic on `9443` |
| `sensor` | `TRAP_HTTP_PORT=8080` | Standalone maps `80 → 8080`. MCP shares `/mcp` on this listener |
| `terminal` | `TRAP_SSH_PORT=2222` | Maps `2222 → 2222`. Records commands. The standard emulator never runs them on the host |
| Low-interaction services | `TRAP_REDIS_PORT`, `TRAP_FTP_PORT`, `TRAP_MYSQL_PORT`, `TRAP_SMTP_PORT` all `0` | `0` disables a listener. Standalone enables `6379`, `2121`, `3306`, `2525` respectively |
| `aidecoy` / `publicai` | `9083` / `9084` | Persistent decoy journal / synthetic API adapter. Optional HTTPS ingress on `8443` defaults to `9083` upstream |
| `agent` / `trial` | `TRAP_AGENT_PORT=9090` / `TRAP_TRIAL_PORT=9085` | Internal agent gateway / independent boundary trial service |
| `access` / `gateway` | `9082` / `9099` | Management login verification / Envoy external processing. Keep on trusted networks |

### Scenarios and workflow controls

| Parameter | Program default | Behavior and dependencies |
| --- | --- | --- |
| `TRAP_SCENARIO_BUNDLE` / `TRAP_SCENARIO_ROLE` | Unset | Trusted bundle path and role ID. Select a role when several SSH roles exist |
| `TRAP_NARRATIVE_PROFILE` | Unset | Optional `ops-portal` business narrative |
| `TRAP_MCP_ENABLED` | `false` | Enables MCP. Standalone Compose explicitly sets `true` |
| `TRAP_MCP_RESTORE_ENABLED` | `false` | Enables the [recovery task](docs/agent-recovery.md) on a registered node. Allows previews and refuses submission |
| `TRAP_HTTP_JOB_ENABLED` / `TRAP_SSH_JOB_ENABLED` | Both `false` | Enable export and replica maintenance reviews separately |
| `TRAP_WORKFLOW_CHAIN_ENABLED` | `false` | For both handoffs, enable both jobs and MCP on the same registered node. Configure hub challenges and sampling |
| `TRAP_WORKFLOW_SSH_ADDRESS` | Unset | Published `host:port` for the review |
| `TRAP_WORKFLOW_MCP_URL` | Unset | HTTPS URL ending in `/mcp`. Loopback pilots may use HTTP |
| `TRAP_SSH_RECORDING` / `TRAP_SSH_LIFECYCLE` | Both `true` | Record SSH commands and connection stages independently |

<details>
<summary><strong>Capacity, rate limits and retention</strong> · Hub, outbox, disk and SSH quotas</summary>

| Parameter | Default | Range and unit |
| --- | ---: | --- |
| `TRAP_MAX_NODES` | 20 | 1–20 registered nodes per hub |
| `TRAP_RETENTION_DAYS` | 7 | 1–365 days |
| `TRAP_MAX_EVENTS` | 100000 | 100–10000000 hub events. New events are refused at capacity |
| `TRAP_SPOOL_LIMIT` | 10000 | 10–100000 rows per queue using this limit |
| `TRAP_MINIMUM_DISK_MB` | 64 | Free-space threshold for readiness, in MiB |
| `TRAP_REQUESTS_PER_MINUTE` | 120 | 1–10000 requests per minute. Route and concurrency limits also apply |
| `TRAP_NOTIFICATION_PER_MINUTE` | 30 | 1–600 attempts per connector per UTC minute |
| `TRAP_SSH_CONNECTIONS` | 64 | 1–1024 concurrent connections |
| `TRAP_SSH_IDLE_SECONDS` / `TRAP_SSH_SESSION_SECONDS` | 300 / 1800 | Idle and session timeouts, each at least 1 second |
| `TRAP_SSH_LIFECYCLE_MAX_EVENTS` | 100000 | 3–10000000 connection lifecycle records globally |
| `TRAP_SSH_LIFECYCLE_MAX_EVENTS_PER_NODE` | 100000 | At least 3 per node, up to the global limit |

Events, sessions and queue slots are separate counts. Budget disk space for the primary database, replica, WAL files, pending deliveries and backups.

</details>

<details>
<summary><strong>AI endpoints and privacy</strong> · Excerpts, independent journal and optional model budgets</summary>

| Parameter | Default | Behavior |
| --- | --- | --- |
| `serve aidecoy --gateway FILE` | Required | Mount trusted gateway configuration read-only |
| `--max-events` | `100000` | Initial hard limit for the AI journal. A full journal returns 503. Expansion requires [offline migration](docs/ai-decoy-v2.4.md) |
| `--excerpt-bytes` / `TRAP_AIDECOY_EXCERPT_BYTES` | `0` | Body excerpts are off. Sites can explicitly authorize 1–512 bytes |
| `TRAP_PUBLICAI_LATENCY_MS` | `0` | Override the synthetic median latency of `publicai` in milliseconds, 0–15000 |
| `TRAP_AIDECOY_EVIDENCE_KEY` | Unset | Independent journal encryption key. Keep separate from node keys and restrict access to the journal service and authorized readers |
| `TRAP_LLM_URL` / `TRAP_LLM_MODEL` / `TRAP_LLM_KEY` | Unset | No diagnostic model upstream by default. Configure the HTTPS endpoint, model and required credential together |
| `TRAP_LLM_DAILY_CALLS` / `TRAP_LLM_SESSION_CALLS` | 200 / 3 | Daily and per-session call budgets |
| `TRAP_LLM_TIMEOUT` | `3` | 0.001–20 seconds. Timeout falls back to a rule-based response |

For standalone deployments, set the excerpt limit in the site's `release.env` and recreate `aidecoy` with [standalone-compose.sh](deploy/standalone-compose.sh). To stop collecting new excerpts, set the limit to `0` and recreate the service. Apply site retention rules to prior records. The separate [local advice command](docs/operator-advice.md) `sahara advise` only ranks preapproved choices.

</details>

<details>
<summary><strong>Node identity, evidence and recovery</strong> · Keys, state and connectivity</summary>

| Parameter | Default | Behavior |
| --- | --- | --- |
| `TRAP_STATE_DIR` | `data` | State directory. Override with `--state-dir` |
| `TRAP_RECOVERY_REPLICA` | Unset | Absolute path to the synchronous replica. Standalone and hub Compose use `/recovery/control-replica.db` |
| `TRAP_CONTROL_URL` / `TRAP_CONTROL_CA` | `http://127.0.0.1:9000` / unset | Hub URL and additional CA file. Use HTTPS across hosts |
| `TRAP_NODE_ID` / `TRAP_SENSOR_ID` | Unset / `edge-01` | Node ID of 1–32 characters. Registered sensor IDs append `-http`, `-ssh` or `-agent` |
| `TRAP_SENSOR_TOKEN` / `TRAP_PRIVACY_KEY` | Unset | Separate node authentication and privacy secrets of at least 32 characters each |
| `TRAP_EVIDENCE_KEY` | Unset | Fernet key for node evidence |
| `TRAP_CORRELATION_KEY` | Unset | Optional, at least 32 characters. Share within the intended cross-node correlation group |
| `TRAP_ADMIN_TOKEN` / `TRAP_AUDIT_KEY` | Unset | Distinct hub management and audit secrets of at least 32 characters each. Keep off nodes |
| `TRAP_CASE_SIGNING_KEY_FILE` | Unset | Case signing key path. Generate with `sahara case-key` and distribute only the trusted public key to reviewers |

For settings handled by the common `TRAP_*` loader, the first value wins in this order — process environment, state directory `.env`, current directory `.env`. Initialize with `sahara init --output hub.env`, restrict file permissions and inject the settings per the [site guide](deploy/standalone.md). Protect tokens, private keys, scenario bundles and raw evidence.

</details>

[Configuration reference](docs/configuration.md) · [CLI reference](docs/cli.md) · [Management API](docs/management-api.md) · [SIEM pagination and retries](docs/siem-export.md)

## Deployment and upgrades

- For **standalone deployments**, use a dedicated Linux VM with Docker Engine and Compose v2. Follow the [standalone guide](deploy/standalone.md) to enforce egress on the host. Reach the console through a tunnel or [restricted HTTPS ingress](deploy/admin-https.md).
- For **split deployments**, use the [hub](deploy/compose.hub.yaml) and [node](deploy/compose.node.yaml) templates with [node egress controls](deploy/node-egress.md). Verify physical failure domains independently of volume names.
- Before an **upgrade**, quiesce writes, retain a verified matching backup, and test migration on a copy. Compare `version --json`, `release-provenance.json`, file digests and database version. The [v2.10.1 tag](https://github.com/Coff0xc/sahara/releases/tag/v2.10.1) used schema 11. A later build `0c0a41d` reported the same version with schema 12.
- For **rollback**, use the earlier binary with its matching pre-upgrade checkpoint. Reconcile acknowledgements after that checkpoint. Use the limited schema 15 projection only when the [recovery runbook](docs/recovery-operations.md) permits it.

## Capacity and acceptance

Four synthetic runs of [build b4b27c1](https://github.com/Coff0xc/sahara/commit/b4b27c1feb9f89e3049fd60a199d14995f6f0dcb) each started with 100,000 sessions, 24 workers, 96 queue slots and synchronous replication. Each ran 50 → 175 → 50 arrivals per second for 60 seconds per phase, then simulated an outage and recovery. Each phase's P99 spans scheduled arrival through acknowledgement and local ledger preparation.

| Run | Initial P99 | Burst P99 | Final P99 | Peak burst queue | Replayed |
| --- | ---: | ---: | ---: | ---: | ---: |
| 1 | **984.68 ms** | 137.80 ms | 155.06 ms | 11 | 10,010 |
| 2 | 227.89 ms | 208.79 ms | 177.19 ms | 40 | 10,010 |
| 3 | 421.23 ms | 206.01 ms | 87.80 ms | 25 | 10,010 |
| 4 | 242.88 ms | 370.22 ms | 147.61 ms | 65 | 10,010 |

All 42,000 burst arrivals were acknowledged and all 40,040 replays reconciled, with zero drops. **The four-run, all-phase gate failed** because the first steady phase exceeded 500 ms. Two individual one-second windows also exceeded 500 ms in run four. These tests used a shared VM, loopback TLS and software fault injection. Validate production objectives on the target infrastructure. [Method and strict gate](eval/capacity/production.md)

## Roadmap

| Priority | Next work | Acceptance evidence |
| --- | --- | --- |
| Site reliability | Separate load and control hosts, then test independent disks, physical power loss and the production WAN | [Reconcile acknowledgements, recovery time and queue drainage](eval/recovery/site.md) |
| Investigation quality | Run blind reviews with 30 independent pairs per language in English and Chinese. Collect benign HTTP, SSH exec and MCP tasks separately | [Example budget](docs/cutover-criteria.md) requires 400 or more independent benign tasks per group and a 95% Wilson upper bound of at most 1% for high-severity false positives |
| World continuity | Extend multi-day calendars, concurrent visits, stale snapshots and revocation tests | [Reconstruct each revision and preserve revocation across protocols](docs/roadmap.zh-CN.md) |
| Autonomous investigation | Expand bounded evidence selection, challenge conflicting findings and test human takeover across all six roles | [Independent review](docs/defense-review.md) can reproduce or veto proposals. Insufficient evidence blocks clearance |
| Enterprise integration | Reconcile SIEM deliveries, test controlled response and develop independent agent benchmarks | Track [site acceptance](docs/production-acceptance.md) and [benchmark coverage](eval/study/benchmark-catalog.md) separately |

These are acceptance targets. The false-positive rate on representative site traffic remains unknown. [Annual plan](docs/roadmap.zh-CN.md) · [Roadmap #13](https://github.com/Coff0xc/sahara/issues/13) · [Technical acceptance #33](https://github.com/Coff0xc/sahara/issues/33)

## Development and license

The Go entry point lives in [cmd/sahara](cmd/sahara), core services in [internal](internal), trial protocols and clients in [pkg](pkg), and synthetic experiments in [eval](eval). The Python 1.2 tree under [src](src) supports migration comparisons. The [experimental Firecracker pool](docs/hivm-pool.md) requires a separate Linux environment and stays outside the standard deployment.

```bash
make ci
```

If you run a modified version as a network service, offer its users the corresponding source under the [AGPL](LICENSE).

[Contributing](CONTRIBUTING.md) · [Changelog](CHANGELOG.md) · [Security reports](SECURITY.md) · [Third-party notices](NOTICE) · [AGPL-3.0](LICENSE)
