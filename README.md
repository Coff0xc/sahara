<p align="center">
  <img src="internal/control/web/mark.svg" width="68" alt="Sahara">
</p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>Trace a task across decoy services, from first contact to a verifiable case</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Coff0xc/sahara?color=087768" alt="Go (go.mod)"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-223448" alt="AGPL-3.0"></a>
</p>

<p align="center">
  <strong>English</strong> · <a href="README_ZH.md">简体中文</a> &nbsp; | &nbsp;
  <a href="#poc">Try it</a> ·
  <a href="#features">Features</a> ·
  <a href="#design">Architecture</a> ·
  <a href="#deploy">Deploy</a> ·
  <a href="#product-datasheet">Datasheet</a> ·
  <a href="CHANGELOG.md">Changelog</a>
</p>

<details>
<summary>Contents / 目录</summary>

- [What is Sahara?](#what-is-sahara)
- [Recorded walkthroughs](#recorded-walkthroughs)
- [Requirements](#requirements)
- [Recommended proof of concept](#poc)
- [Features and screenshots](#features)
- [Solutions](#solutions)
- [Choosing a honeypot](#choosing-a-honeypot)
- [Architecture](#design)
- [Runtime states](#runtime-states)
- [Product datasheet](#product-datasheet)
- [Deployment options](#deploy)
- [Upgrading from an earlier release](#upgrade)
- [FAQ and troubleshooting](#faq-and-troubleshooting)
- [License](#license)
- [Contributing](#contributing)

</details>

## What is Sahara?

**Sahara is an open-source, self-hosted honeypot platform for security investigations, software testing and education.** A honeypot is a simulated service built to observe how visitors interact with it. Sahara provides virtual websites, terminals and tool interfaces with fictional business data. You can run them on your own computer or isolated test network.

Traditional access logs tell you which request arrived and when. Sahara also lets you follow a task across services, find the step at which an operation was allowed or denied, review the available evidence and share a case with another investigator. The web console brings the records together. Repeated steps can suggest automation. Review the underlying evidence before drawing conclusions. Behavior alone cannot establish that an AI agent was involved.

For example, two sessions tried to submit a read-only plan. Did they share a task? Which action was denied? Could an analyst have reached the same conclusion before the last records arrived?

## Recorded walkthroughs

<a href="docs/showcase/replay-en.png"><img src="docs/showcase/investigation-en.gif" width="900" alt="Screen recording. Filter the task timeline for high permission risk, open the SSH task and replay the evidence"></a>

*18-second recording on a local synthetic site · Overview → Task timeline → High permission risk → Investigation replay*　[Recording (GIF)](docs/showcase/investigation-en.gif) · [Still image](docs/showcase/replay-en.png) · [Swarm video (EN/ZH)](docs/showcase/sahara-tour.mp4)

**Sahara 3.1.0 · schema 23**　[Downloads and release notes](https://github.com/Coff0xc/sahara/releases/tag/v3.1.0) · [Documentation](docs/README.md) · [Upgrade guide](#upgrade)

## Requirements

| Component | Local lab |
| --- | --- |
| Go | [Go 1.27.5](go.mod) for the source build |
| OS and CPU | Native release targets are Windows, Linux and macOS on amd64 or arm64 |
| Docker | Optional. The standalone Compose setup uses Docker Engine and Compose v2 on Linux |
| Local environment | A writable private temporary directory, available loopback ports and a browser with JavaScript enabled. Git is needed only to clone the repository |
| Network | Fetch the source and any uncached modules first. The lab uses loopback ports and needs no public endpoint or model key |

<a id="poc"></a>
## Recommended proof of concept

> **Use only an isolated environment you own or have written permission to test.** Use synthetic data only in public issues. Keep tokens, traffic and investigation exports private.

Run one investigation on a development machine. Leave the terminal open while you use the workbench.

```bash
git clone --branch v3.1.0 --depth 1 https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

Alternatively, extract `sahara-source.tar.gz` from the release and run the last command at its root. The first build needs access to any Go modules missing from your cache.

| Step | What to do | What to verify |
| --- | --- | --- |
| 1 · Open the lab | Visit the URL printed after `Workbench`. Sign in with the temporary token from the path next to `Token file`. Select **EN** if needed | Overview shows eight synthetic sessions. The recorded run retained 49 events |
| 2 · Find the denials | Open **Task timeline** and set **Permission risk** to **High** | Find an HTTP task and an SSH task. Open the SSH task and locate the denial and alert |
| 3 · Check the decision | Open **Investigation replay**. Compare the first step with **Latest**, then move back one step | Explain which evidence changed the risk assessment. Two denials alone cannot link the sessions to a single task |
| 4 · Finish | Record your conclusion and any missing evidence. Press `Ctrl+C` | The lab stops and attempts to clean up. It runs for at most 15 minutes after printing the URL |

For a second trial, reproduce a [verified three-protocol handoff (Chinese)](docs/protocol-chain.zh-CN.md) and ask a second analyst to [verify a signed case offline](docs/operations-reference.md#verify-a-signed-case). Record verified links, shared-source leads and missing receipts separately.

<a id="features"></a>
## Features and screenshots

| Capability | What operators can do |
| --- | --- |
| [Swarm builder (Chinese)](docs/swarm-console.zh-CN.md) | Plan by zone, preview capacity, pilot a node, check applied revisions and roll back. Preview and activate synthetic scenes from a managed model for delivery on heartbeat |
| [Simulated services (Chinese)](docs/protocol-catalog.zh-CN.md) | Check protocol limits and follow a synthetic batch from production to inspection in a [business exercise (Chinese)](docs/bizsim.zh-CN.md) |
| [Event search (Chinese)](docs/event-search.zh-CN.md) | Find an observation by time, event or session and open the associated records |
| [Cross-protocol workflows](docs/workflow-workbench.md) | Share a read-only task across HTTP, virtual SSH and MCP. Inspect revisions, single-use handoffs and receipts |
| [Behavior review (Chinese)](docs/agent-markers.zh-CN.md) | Trace framework indicators to rules and sources, find recurring sequences and schedule reviews with optional local models |
| [Investigations](docs/investigation-cases.md) | Assign cases, hold records, replay late evidence, temporarily exclude events and compare signed exports |

<details>
<summary>More features for operators and reviewers</summary>

| Capability | What operators can do |
| --- | --- |
| [Access and operations (Chinese)](docs/operator-access.zh-CN.md) | Separate operator, approver and service roles. Review access logs, certificate status, storage and queue pressure |
| [SIEM integration](docs/siem-export.md) | Pull redacted ECS events by cursor, identify retention gaps and reconcile notifications, dead letters and downstream receipts |
| [Defense lab (EN/ZH)](docs/defense-lab.md) | Compare policies on the same synthetic observations and check which routine tasks still complete |
| [Agent boundary trials](docs/agent-boundary-trials.md) | Keep permissions, receipts and outcomes for control and treatment groups, seal results and verify them offline |
| [Operations assistant (Chinese)](docs/assistant.zh-CN.md) | Search events and node information and prepare investigation or operations plans |
| Offline layouts | Build [sahara-component (Chinese)](cmd/sahara-component/README.zh-CN.md) and [sahara-layout (Chinese)](cmd/sahara-layout/README.zh-CN.md) from source. Map authorized, de-identified static HTML to built-in sections, review locally and export |
| [Health, backup and recovery](docs/recovery-operations.md) | Review service health, verify backups and check the result of restoring a test site |

</details>

| On shift | Investigation replay |
| --- | --- |
| <a href="docs/showcase/overview-en.png"><img src="docs/showcase/overview-en.png" width="440" alt="Overview with 49 retained events, eight sessions and two pending alerts"></a> | <a href="docs/showcase/replay-en.png"><img src="docs/showcase/replay-en.png" width="440" alt="Replay compares evidence available at a selected step with the latest retained evidence"></a> |
| Start with the open alerts and find the action behind each one. | Check what arrived after the original decision. |

### Honeypot configuration in action

<a href="docs/showcase/sahara-tour.mp4"><img src="docs/showcase/swarm-en.png" width="900" alt="Swarm builder with 11 services on office, cloud and compute nodes. Open the bilingual video"></a>

Click the image to watch the 27-second bilingual walkthrough of the dashboard and swarm configuration. [Video (MP4)](docs/showcase/sahara-tour.mp4) · [Recording (GIF)](docs/showcase/sahara-tour.gif) · [Full-size canvas](docs/showcase/swarm-en.png)

*The offline builder simulates nodes and receipts. A live rollout needs registered HTTP sensors. Verify reachability from an authorized test network after local route checks pass.*

### Cases and evidence

| Case investigation | Evidence receipt |
| --- | --- |
| <a href="docs/screenshots/case-en.png"><img src="docs/screenshots/case-en.png" width="440" alt="Case investigation console"></a> | <a href="docs/screenshots/receipt-en.png"><img src="docs/screenshots/receipt-en.png" width="440" alt="Evidence receipt in the console"></a> |
| Collect related records and review the investigation. | Inspect the evidence supporting a specific action. |

## Solutions

| Scenario | Recommended approach | Deliverable |
| --- | --- | --- |
| SOC shift handover | Follow an alert to its timeline, inspect event provenance and retain the relevant records | An [assigned case (Chinese)](docs/case-queue.zh-CN.md) with evidence gaps and revision history |
| Branch office coverage | Own templates centrally, pilot one site, then check heartbeats, routes and backlog by zone | [Inventory (Chinese)](docs/fleet.zh-CN.md), applied revisions and rollback record |
| Pre-release AI evaluation | Give the same synthetic task two permission policies. Check both ordinary and denied operations | Reproducible [policy comparison](docs/operations-reference.md#compare-policies-offline) and limitations |
| Outage rehearsal | Preserve queued work, restore into an isolated copy and reconcile event IDs | Recovery time, duplicates, missing records and [rollback criteria](docs/recovery-operations.md) |
| Software development and testing | Review the sample task timeline and check how routine and denied actions are recorded | Reproducible access-control findings |
| Classroom or research lab | Work through the local synthetic demonstration and discuss which records support each finding | A small investigation that classmates can reproduce |

## Choosing a honeypot

If you only need SSH or Telnet session replay, consider Cowrie first. Sahara is a better fit when you need to verify task handoffs and evidence across services.

| Project and version reviewed | Example protocols | Investigation goal | Where to start | Main project license[^versions] |
| --- | --- | --- | --- | --- |
| [Cowrie](https://github.com/cowrie/cowrie/blob/v3.1.14/README.rst) [v3.1.14](https://github.com/cowrie/cowrie/releases/tag/v3.1.14) | SSH, Telnet | Review terminal activity in an emulated shell or a proxied session | Session replays and JSON logs | [BSD-3-Clause](https://github.com/cowrie/cowrie/blob/v3.1.14/LICENSE.rst) |
| [OpenCanary](https://github.com/thinkst/opencanary) [v0.9.10](https://github.com/thinkst/opencanary/releases/tag/v0.9.10) | FTP, HTTP(S), SSH, RDP, Redis | Detect unexpected access to decoy services on a private network | [Syslog or webhook notifications](https://github.com/thinkst/opencanary/blob/v0.9.10/docs/starting/configuration.rst) | [BSD-3-Clause](https://github.com/thinkst/opencanary/blob/v0.9.10/LICENSE) |
| [T-Pot](https://github.com/telekom-security/tpotce) [24.04.1](https://github.com/telekom-security/tpotce/releases/tag/24.04.1) | SSH, Telnet, SMB, depending on components | Review events from multiple honeypots such as Cowrie and Dionaea together | Kibana dashboards and live maps | [GPL-3.0-only](https://github.com/telekom-security/tpotce/blob/24.04.1/CITATION.cff) |
| [Dionaea](https://github.com/DinoTools/dionaea) [0.11.0](https://github.com/DinoTools/dionaea/commit/fc5d86b7c7456281ec7c0877d3cb80fa58a09283) | SMB, FTP, HTTP, MQTT, SIP | Study malware samples captured by simulated network services | Connection events and sample records | [GPL-2.0-or-later](https://github.com/DinoTools/dionaea/blob/0.11.0/doc/source/licensing.rst) |
| **Sahara** [v3.1.0](https://github.com/Coff0xc/sahara/releases/tag/v3.1.0) | HTTP, virtual SSH, optional MCP | Trace a business task across web apps, a virtual terminal and tools | Task timelines, handoff receipts, evidence replay and signed cases | [AGPL-3.0](LICENSE) |

[^versions]: Versions reviewed on 2026-12-30 (UTC) were Cowrie v3.1.14, OpenCanary v0.9.10, T-Pot 24.04.1, Dionaea 0.11.0 and Sahara v3.1.0. The protocols are examples. Availability depends on configuration. [T-Pot components](https://github.com/telekom-security/tpotce/blob/24.04.1/README.md#licenses) and [some Dionaea files](https://github.com/DinoTools/dionaea/blob/0.11.0/README.md#licenses) have separate licenses. Comparing protocol coverage, detection rates and throughput requires the same environment and workload.

<a id="design"></a>
## Architecture

<a href="docs/showcase/architecture-en.svg"><img src="docs/showcase/architecture-en.svg" width="900" alt="Private management, visitor services, registered nodes, the control hub, independent journals, recovery and export paths"></a>

Operators approve revisions. Nodes fetch assignments on heartbeat and report what they applied. Sensors queue observations locally and remove delivered records after the hub acknowledges them. Each control database defines a site. Use separate control instances and databases for organizations with independent access or retention policies. [Architecture and data flow](docs/operations-reference.md#architecture-and-data-flow) · [Trust boundaries (Chinese)](docs/architecture.md)

## Runtime states

<a href="docs/showcase/runtime-en.svg"><img src="docs/showcase/runtime-en.svg" width="900" alt="Node policy states (live, cached and paused), local event queue, hub acknowledgement, retries and replica recovery"></a>

**Read the arrows in the direction of the arrowhead.** Solid teal arrows show delivery and acknowledgement, solid amber arrows show exceptions, and the dashed teal arrow returns a retained event to the queue for retry. Solid gray arrows give the recovery order. The dots mark a live policy in teal, a cached policy in amber and a paused state in gray. These are alternatives. A node can start in the cached state after a restart.

| State | Meaning | When it starts | What happens next |
| --- | --- | --- | --- |
| `live` | The node has a recent hub policy | A valid, unexpired hub policy arrived within the last 30 seconds | Refresh keeps it live. Otherwise the node checks the cache. The hub can explicitly pause even a live policy |
| `cached` | Conservative policy, degraded health | No fresh hub policy, but a validated, unexpired copy is available within five minutes of its original save time | A fresh policy restores `live`. An expired or unusable copy leads to `paused`. Operations requiring fresh control stay paused |
| `paused` | Waiting for usable policy | No fresh hub policy and no usable cache. A gap of more than 30 seconds can trigger this even before the policy expires | A valid hub refresh restores `live` |
| Not recorded | No durable local copy | The outbox write fails, for example because the queue is full | Check storage and capacity. The queue cannot replay a missing event |
| Queued locally | A SQLite outbox holds the event | The local write succeeds | The node sends it to the hub, which validates the evidence and deduplicates by event ID |
| Stored at hub | The hub committed the event | The node and evidence passed validation and the write succeeded | A valid reply lets the node remove its copy. If the reply is lost, the node retries |
| Still queued | Delivery is unconfirmed | No valid reply, including a lost reply after a hub commit | Retry with the same ID. HTTP 429/503 trigger backoff. HTTP 400/409/422 delay that record for 60 seconds while other eligible records proceed |
| Acknowledged | The node validated the hub reply | The hub accepted the event and the node received a valid response | Remove the local copy. Hub retention still applies |
| Recovery | Writes are suspended | The primary volume is lost or a required replica is unavailable (HTTP 503 on writes) | Preserve queues. After volume loss, restore to a fresh directory with the matching audit key, verify records, pair a fresh replica and check hub readiness before reconnecting |

A heartbeat cannot confirm delivery. After restoring a checkpoint, reconcile all later acknowledgements against the restored records. See the [sensor runtime](internal/sensor/runtime.go), [policy cache](internal/sensor/policy_cache.go) and [recovery runbook](docs/recovery-operations.md).

## Product datasheet

| Category | Sahara 3.1.0 |
| --- | --- |
| Distribution | Native Windows, Linux and macOS programs for amd64 and arm64. Linux amd64 image, source, SBOM, provenance and SHA-256 inventory |
| Catalog and placement | 1,057 HTTP resources in 91 groups. Up to 64 per node with a current capacity report, at most 24 without one. The hub defaults to 20 registered nodes and supports a configured limit of 64 |
| Business exercises | 533 industry entry points support synthetic transactions. Related workflows may share rules. Only authorized, published services in the same workspace can show progress on a direct upstream or downstream task |
| Storage | The control database uses SQLite. Defaults are seven days of retention, 100,000 hub events and 10,000 rows per queue governed by `TRAP_SPOOL_LIMIT` |
| Business ledger | Sessions use memory by default. A dedicated SQLite ledger can share state on one host. An optional [PostgreSQL ledger (Chinese)](docs/simflow-postgres.zh-CN.md) lets several hosts resume work in the same synthetic workspace |
| Interfaces | English and Simplified Chinese console, management API, redacted ECS 8.17 feed, signed cases and separate trial ledger |
| Main protocols | HTTP, virtual SSH and optional MCP, plus additional limited simulations and synthetic AI API interfaces |
| Development and license | Go 1.27.5, AGPL-3.0 |

[Previous release datasheet (3.0.1, for reference only)](docs/datasheet.md) · [Protocol catalog (Chinese)](docs/protocol-catalog.zh-CN.md) · [Capacity and acceptance (3.0.1 reference)](docs/operations-reference.md#capacity-and-acceptance)

<a id="deploy"></a>
## Deployment options

| Topology | Choose it for | First checks |
| --- | --- | --- |
| [Personal workbench (Chinese)](docs/setup-wizard.zh-CN.md) | A persistent site in a new local directory | Authenticate the download and digest, run `self-test`, then create a site with `local` |
| [Standalone Compose (Chinese)](deploy/standalone.md) | One dedicated Linux VM with Docker Engine and Compose v2 | Enforce host egress controls and verify backups and private management access |
| [Hub](deploy/compose.hub.yaml) and [nodes](deploy/compose.node.yaml) | Isolated network segments or multiple sites | Individual node credentials, trusted TLS and [egress controls](deploy/node-egress.md). Verify one node through delivery and recovery |

For a new local site, use the commands below on Linux or macOS. See [Windows instructions](#faq-and-troubleshooting) for PowerShell. Before a production cutover, document capacity, false positives, alert ownership and recovery objectives in the [site acceptance runbook](docs/production-acceptance.md).

```bash
go build -o sahara ./cmd/sahara
./sahara version --json
./sahara self-test
./sahara local
```

<a id="upgrade"></a>
## Upgrading from an earlier release

**Stop writes and retain the old program, matching keys and a consistent backup.** The control database stays at version 23 when upgrading from 3.0.1 to 3.1.0. Verify recovery, shared ledger configuration and node versions. **Before downgrading, complete a regular publication with 3.1.0.** Older builds cannot read the new automatic publication receipts.

The v2.10.1 tag used database version 11. Later builds with the same label may use 12. Follow the [recovery procedure](docs/recovery-operations.md) for older standalone databases and paired primaries. For eligible version 22 layouts choose [managed site (Chinese)](docs/site-upgrade.zh-CN.md) or [unpaired hub (Chinese)](docs/control-upgrade.zh-CN.md) migration. The first successful backfill of missing records upgrades the external observation ledger to v3. Keep the old ledger for rollback.

## FAQ and troubleshooting

| Question | What to check |
| --- | --- |
| Why does Go fail to download a module? | Run `go version` and check [go.mod](go.mod). From the repository root, use `go mod download` with an approved module source. For an offline lab, populate the cache before disconnecting |
| Why does the browser show a service page instead of the console? | Open the URL after `Workbench` in the current terminal. The separate `HTTP` and `SSH` addresses belong to simulated services |
| What if a port is in use? | The temporary lab chooses loopback ports automatically. For a persistent site, check `./sahara local --status` for an existing instance. Run `./sahara local --doctor` only after the site has stopped to check its ports |
| Where is the sign-in token? | Open the temporary `admin.token` file at the path after `Token file` and use its contents. If the path has expired or the file is missing, restart the temporary workbench and use the new path and token. Never post the token in an issue |
| Why did the workbench disappear after 15 minutes? | The timer starts when the terminal prints the `Workbench` URL. Activity does not extend it. Restart the lab for a new session. To keep records, choose [a persistent site](#deploy), which has no such time limit |
| Why does the lab mention `TRAP_AIDECOY_GATEWAY`? | It exits when this variable is set to a nonempty value. Start the lab in a clean shell without deployment settings |
| How do I run Sahara in Windows PowerShell? | From the source root, build with `go build -o sahara.exe ./cmd/sahara`. Run `.\sahara.exe version --json`, `.\sahara.exe self-test` and then `.\sahara.exe local` |
| Why does Compose report permission denied on the Docker socket? | Check that the intended Docker Engine is running and that your account has approved access. Ask the host administrator to correct permissions. The temporary lab does not need Docker |

## License

Sahara uses [AGPL-3.0](LICENSE). Under [section 13](LICENSE#L540-L551), if you modify Sahara and users interact with your version over a network, you must prominently offer all those users free network access to the Corresponding Source of that version through a standard download method. See [acceptable use](LEGAL.md) and [third-party notices](NOTICE).

## Contributing

- Read the [contribution guide](CONTRIBUTING.md) before opening a pull request.
- Keep changes focused and include reproducible checks with synthetic data.
- Report security issues privately through the [security policy](SECURITY.md).
