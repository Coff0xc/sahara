<p align="center">
  <img src="internal/control/web/mark.svg" width="68" alt="">
</p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>Trace a task across decoy services, from first contact to a verifiable case</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/releases/tag/v3.0.0"><img src="https://img.shields.io/badge/Sahara-v3.0.0-F34D18" alt="Sahara v3.0.0"></a>
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.5-087768" alt="Go 1.27.5"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-223448" alt="AGPL-3.0"></a>
</p>

<p align="center">
  <strong>English</strong> · <a href="README_ZH.md">简体中文</a> &nbsp; | &nbsp;
  <a href="#poc">Try it</a> ·
  <a href="#features">Features</a> ·
  <a href="#design">Architecture</a> ·
  <a href="#deploy">Deploy</a> ·
  <a href="docs/datasheet.md">Datasheet</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

## What is Sahara?

**Sahara is an open-source, self-hosted honeypot platform for security investigations, software testing and education.** A honeypot is a simulated service built to observe how visitors interact with it. Sahara provides virtual websites, terminals and tool interfaces with fictional business data. You can run them on your own computer or isolated test network.

Traditional access logs tell you which request arrived and when. Sahara also lets you follow a task across services, find the step at which an operation was allowed or denied, review the available evidence and share a case with another investigator. The web console brings the records together. Repeated steps can suggest scripted or AI agent activity and need to be reviewed alongside the underlying evidence.

For example, two sessions tried to submit a read-only plan. Did they share a task? Which action was denied? Could an analyst have reached the same conclusion before the last records arrived?

## Recorded walkthroughs

[![Screen recording. Filter the task timeline for high permission risk, open the SSH task and replay the evidence](docs/showcase/investigation-en.gif)](docs/showcase/investigation-en.gif)

*18-second recording on a local synthetic site · Overview → Task timeline → High permission risk → Investigation replay*　[Still image](docs/showcase/replay-en.png) · [Swarm video](docs/showcase/sahara-tour.mp4)

**Sahara 3.0.0 · schema 23**　[Downloads and release notes](https://github.com/Coff0xc/sahara/releases/tag/v3.0.0) · [Documentation](docs/README.md) · [Upgrade guide](#upgrade)

<a id="poc"></a>
## Recommended proof of concept

Start with one investigation on a development machine. The lab uses [Go 1.27.5](go.mod) and works without a model key, containers or a public endpoint.

```bash
git clone --branch v3.0.0 --depth 1 https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

Alternatively, extract `sahara-source.tar.gz` from the release and run the last command at its root. The first build needs access to any Go modules missing from your cache.

| Step | What to do | What to verify |
| --- | --- | --- |
| 1 · Open the lab | Visit the URL printed after `Workbench`. Sign in with the temporary token from the path next to `Token file`. Select **EN** if needed | Overview shows eight synthetic sessions. The recorded run retained 49 events |
| 2 · Find the denials | Open **Task timeline** and set **Permission risk** to **High** | Find an HTTP task and an SSH task. Open the SSH task and locate the denial and alert |
| 3 · Check the decision | Open **Investigation replay**. Compare the first step with **Latest**, then move back one step | Explain which evidence changed the risk assessment. Two denials alone cannot link the sessions to a single task |
| 4 · Finish | Record your conclusion and any missing evidence. Press `Ctrl+C` | The lab stops and removes its temporary state. It also expires after 15 minutes |

For a second trial, reproduce a [verified three-protocol handoff](docs/protocol-chain.zh-CN.md) and ask a second analyst to [verify a signed case offline](docs/investigation-cases.md). Record verified links, shared-source leads and missing receipts separately.

<a id="features"></a>
## Features and screenshots

| Capability | What operators can do |
| --- | --- |
| [Swarm builder](docs/swarm-console.zh-CN.md) | Place resources by zone, preview changes, pilot one node, check applied revisions and roll back |
| [Simulated services](docs/protocol-catalog.zh-CN.md) | Review the supported web, virtual terminal and other limited network service simulations |
| [Event search](docs/event-search.zh-CN.md) | Find an observation by time, event or session and open the associated records |
| [Cross-protocol workflows](docs/workflow-workbench.md) | Share a read-only task across HTTP, virtual SSH and MCP. Inspect revisions, single-use handoffs and receipts |
| [Behavior review](docs/agent-markers.zh-CN.md) | Trace framework indicators to rules and sources, find recurring sequences and schedule reviews with optional local models |
| [Investigations](docs/investigation-cases.md) | Assign cases, hold records, replay late evidence, temporarily exclude events and compare signed exports |
| [Access and operations](docs/operator-access.zh-CN.md) | Separate operator, approver and service roles. Review access logs, certificate status, storage and queue pressure |
| [SIEM integration](docs/siem-export.md) | Pull redacted ECS events by cursor, identify retention gaps and reconcile notifications, dead letters and downstream receipts |
| [Defense lab](docs/defense-lab.md) | Compare policies on the same synthetic observations and check which routine tasks still complete |
| [Agent boundary trials](docs/agent-boundary-trials.md) | Keep permissions, receipts and outcomes for control and treatment groups, seal results and verify them offline |
| [Operations assistant](docs/assistant.zh-CN.md) | Search events and node information and prepare investigation or operations plans |
| [Health, backup and recovery](docs/recovery-operations.md) | Review service health, verify backups and check the result of restoring a test site |

| On shift | Investigation replay |
| --- | --- |
| [![Overview with 49 retained events, eight sessions and two pending alerts](docs/showcase/overview-en.png)](docs/showcase/overview-en.png) | [![Replay compares evidence available at a selected step with the latest retained evidence](docs/showcase/replay-en.png)](docs/showcase/replay-en.png) |
| Start with the open alerts and find the action behind each one. | Check what arrived after the original decision. |

[![Offline swarm canvas showing 11 services on office, cloud and compute nodes](docs/showcase/swarm-en.png)](docs/showcase/swarm-en.png)

*The offline builder simulates nodes and receipts. A live rollout needs registered HTTP sensors. Check network reachability separately after local route checks pass.*

### Honeypot configuration in action

[![27-second recorded walkthrough of the dashboard and honeypot configuration](docs/showcase/sahara-tour.gif)](docs/showcase/sahara-tour.mp4)

The GIF comes from the original bilingual operation recording. Click it to open the full MP4.

### Cases and evidence

| Case investigation | Evidence receipt |
| --- | --- |
| [![Case investigation console](docs/screenshots/case-en.png)](docs/screenshots/case-en.png) | [![Evidence receipt in the console](docs/screenshots/receipt-en.png)](docs/screenshots/receipt-en.png) |
| Collect related records and review the investigation. | Inspect the evidence supporting a specific action. |

## Solutions

| Scenario | Recommended approach | Deliverable |
| --- | --- | --- |
| SOC shift handover | Follow an alert to its timeline, inspect event provenance and retain the relevant records | An [assigned case](docs/case-queue.zh-CN.md) with evidence gaps and revision history |
| Branch office coverage | Own templates centrally, pilot one site, then check heartbeats, routes and backlog by zone | [Inventory](docs/fleet.zh-CN.md), applied revisions and rollback record |
| Pre-release AI evaluation | Give the same synthetic task two permission policies. Check both ordinary and denied operations | Reproducible [policy comparison](docs/operations-reference.md#compare-policies-offline) and limitations |
| Outage rehearsal | Preserve queued work, restore into an isolated copy and reconcile event IDs | Recovery time, duplicates, missing records and [rollback criteria](docs/recovery-operations.md) |
| Software development and testing | Review the sample task timeline and check how routine and denied actions are recorded | Reproducible access-control findings |
| Classroom or research lab | Work through the local synthetic demonstration and discuss which records support each finding | A small investigation that classmates can reproduce |

## Choosing a honeypot

| Project | A good fit when you need to | Where to look |
| --- | --- | --- |
| [Cowrie](https://docs.cowrie.org/en/latest/README.html) | Investigate SSH or Telnet sessions with an emulated shell or backend proxy | Terminal replays and JSON logs |
| [OpenCanary](https://github.com/thinkst/opencanary) | Detect unexpected access to decoy services on a private network | [Syslog or webhook notifications](https://opencanary.readthedocs.io/en/latest/starting/configuration.html) |
| [T-Pot](https://github.com/telekom-security/tpotce) | Observe several honeypots such as Cowrie and Dionaea together | Kibana dashboards and live maps |
| [Dionaea](https://github.com/DinoTools/dionaea) | Study malware sample capture through network service simulations | Protocol and sample capture logs |
| **Sahara** | Trace a business task through web apps, a virtual terminal and tools | Handoff receipts, task timelines, evidence replay and signed cases |

The comparison covers documented workflows. Protocol coverage, detection rates and throughput need a controlled test with the same workload.

<a id="design"></a>
## Architecture

[![Private management, visitor services, registered nodes, the control hub, independent journals, recovery and export paths](docs/showcase/architecture-en.svg)](docs/showcase/architecture-en.svg)

Operators approve revisions. Nodes fetch assignments on heartbeat and report what they applied. Sensors queue observations locally and remove delivered records after the hub acknowledges them. Each control database defines a site. Use separate control instances and databases for organizations with independent access or retention policies. [Trust boundaries and data flow](docs/architecture.md)

## Runtime states

[![Policy transitions between live, cached and paused, delivery through local queue and hub confirmation, retry and replica recovery](docs/showcase/runtime-en.svg)](docs/showcase/runtime-en.svg)

Check three states independently. **Policy** determines whether a node may serve. **Acknowledgement** determines whether it can retire queued work. **Recovery verification** determines when a restored site can resume. A heartbeat alone cannot confirm delivery. After checkpoint recovery, reconcile records acknowledged after the checkpoint.

## Product datasheet

| Category | Sahara 3.0.0 |
| --- | --- |
| Distribution | Native Windows, Linux and macOS programs for amd64 and arm64. Linux amd64 image, source, SBOM, provenance and SHA-256 inventory |
| Catalog and placement | 1,045 selectable read-only HTTP resources in 90 groups. Up to 24 per node and 20 registered nodes per hub |
| Storage | SQLite. Defaults of seven days, 100,000 hub events and 10,000 rows per queue governed by the spool limit |
| Interfaces | English and Simplified Chinese console, management API, redacted ECS 8.17 feed, signed cases and separate trial ledger |
| Main protocols | HTTP, virtual SSH and optional MCP; additional limited simulations and synthetic AI API interfaces |
| Development and license | Go 1.27.5, AGPL-3.0 |

[Full datasheet](docs/datasheet.md) · [Protocol catalog](docs/protocol-catalog.zh-CN.md) · [Capacity and acceptance](docs/operations-reference.md#capacity-and-acceptance)

<a id="deploy"></a>
## Deployment options

| Topology | Choose it for | First checks |
| --- | --- | --- |
| [Personal workbench](docs/setup-wizard.zh-CN.md) | A persistent site in a new local directory | Authenticate the download and digest, run `self-test`, then create a site with `local` |
| [Standalone Compose](deploy/standalone.md) | One dedicated Linux VM with Docker Engine and Compose v2 | Enforce host egress controls and verify backups and private management access |
| [Hub](deploy/compose.hub.yaml) and [nodes](deploy/compose.node.yaml) | Isolated network segments or multiple sites | Individual node credentials, trusted TLS and [egress controls](deploy/node-egress.md). Verify one node through delivery and recovery |

For a new local site, build from source as follows. Use `sahara.exe` on Windows. Before a production cutover, document capacity, false positives, alert ownership and recovery objectives in the [site acceptance runbook](docs/production-acceptance.md).

```bash
go build -o sahara ./cmd/sahara
./sahara version --json
./sahara self-test
./sahara local
```

<a id="upgrade"></a>
## Upgrading from an earlier release

**Stop writes and retain the old program, matching keys and a consistent backup.** The v2.10.1 tag used database version 11. Later builds with the same label may use 12. Follow the [recovery procedure](docs/recovery-operations.md) for older standalone databases and paired primaries. For eligible version 22 layouts choose [managed site](docs/site-upgrade.zh-CN.md) or [unpaired hub](docs/control-upgrade.zh-CN.md) migration. The first successful gap supplement upgrades the external observation ledger to v3. Keep the old ledger for rollback.

Use isolated systems you own or have written permission to instrument. Behavioral signals cannot establish AI identity. Use synthetic data in public issues. [Contributing](CONTRIBUTING.md) · [Private reports](SECURITY.md) · [Acceptable use](LEGAL.md) · [AGPL-3.0](LICENSE) · [Notices](NOTICE)
