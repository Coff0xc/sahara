<p align="center"><img src="internal/control/web/mark.svg" width="76" alt="Sahara"></p>
<h1 align="center">Sahara · 撒哈拉</h1>
<p align="center"><strong>A self-hosted honeypot platform for investigating activity across simulated services.</strong></p>
<p align="center">English · <a href="README_ZH.md">简体中文</a> · <a href="docs/README.md">Documentation</a> · <a href="https://github.com/Coff0xc/sahara/releases">Releases</a></p>
<p align="center"><a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg" alt="CI"></a> <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPL--3.0-blue" alt="AGPL-3.0"></a> <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.5-00ADD8" alt="Go"></a></p>

## What is Sahara?

A honeypot is a simulated network service designed to observe how clients interact with it. Sahara provides virtual websites, terminals and synthetic business applications that security teams, developers and students can run in their own isolated environments.

A typical log reveals when a request arrived. Sahara helps investigators work out what happened before and after it, which records belong to a task, and which operations succeeded or were denied. Its browser console brings together sessions, events, cases and supporting evidence. Behavioral signals can suggest scripted or AI agent activity and require review alongside the original records.

![Sahara dashboard with synthetic example sessions](docs/showcase/overview-en.png)

## See it in action

[![Recorded walkthrough of the dashboard and honeypot planner](docs/showcase/sahara-tour.gif)](docs/showcase/sahara-tour.mp4)

Click the GIF for the original 27-second recording. The demonstration uses synthetic events, nodes and receipts.

## Screenshots and features

### Honeypot management

Manage simulated services through a visual workspace. Review node health, configuration revisions and deployment receipts. Organize synthetic business environments for controlled research and training.

![Honeypot planner](docs/showcase/swarm-en.png)

### Investigation and cases

Search events, examine session histories and collect related records in cases. Team members can review findings and supporting evidence together.

![Case investigation](docs/screenshots/case-en.png)

### Evidence and receipts

Inspect how records progress across services through the task timeline. Export redacted evidence for independent offline verification.

![Evidence and receipts](docs/screenshots/receipt-en.png)

| Feature | What you can do |
| --- | --- |
| Dashboard | Review events, sessions, alerts and node health |
| HTTP and virtual SSH | Observe website and simulated terminal interactions |
| MCP and synthetic AI APIs | Study tool interfaces and AI client behavior in a controlled lab |
| Low-interaction services | Study limited read-only simulations of common network protocols |
| Scenario management | Manage synthetic business data and lab configurations |
| Node management | Register devices and review heartbeats and applied revisions |
| Event search | Find records by event, session and time |
| Task timeline | Review the order of records and receipts across services |
| Case management | Collect evidence, assign investigations and review findings |
| Behavior analysis | Find recurring steps and automation signals |
| Operations assistant | Search and organize information using natural language |
| Access and audit | Manage operator permissions, approvals and access logs |
| Notifications and SIEM | Deliver events to teams or log management systems |
| Defense lab | Compare defensive policies using existing experimental data |
| Health, backup and recovery | Check service availability and verify recovery results |

See the [capability and acceptance notes](docs/product-capabilities.md) and [documentation](docs/README.md) for implementation scope.

## Product architecture

![Sahara system architecture](docs/showcase/architecture-en.svg)

Simulated services generate observations. Sensors collect and protect these records. The central controller manages nodes, receives records and maintains durable storage. Operators use the web console to investigate sessions and review evidence.

See the [architecture and trust boundaries](docs/architecture.md) for further details.

## Runtime states

```mermaid
flowchart TD
    A["Start services"] --> B["Check configuration and storage"]
    B --> C{"Controller and nodes ready?"}
    C -->|Yes| D["Receive lab traffic"]
    C -->|No| E["Report unhealthy state"]
    E --> B
    D --> F["Create and persist event"]
    F --> G{"Controller accepted event?"}
    G -->|Yes| H["Store, deduplicate and link session"]
    G -->|No| I["Keep pending record in local queue"]
    I --> G
    H --> J["Search and investigate in console"]
    J --> K["Export or archive evidence"]
    D --> L["Stop services and check pending records"]
```

During a temporary disruption, locally queued observations can be retried. Services may reject requests in degraded states. Operators can check health, pending records and delivery receipts to verify recovery.

## Comparison

| Product | Primary use | Typical strengths |
| --- | --- | --- |
| [Sahara](https://github.com/Coff0xc/sahara) | Cross-service investigations and defensive training | Task timelines, cases and evidence review |
| [T-Pot](https://github.com/telekom-security/tpotce) | Integrated honeypot monitoring | Multiple honeypots, log search and visualization |
| [Cowrie](https://github.com/cowrie/cowrie) | SSH / Telnet observation | Virtual terminal, command recording and replay |
| [OpenCanary](https://github.com/thinkst/opencanary) | Internal network alerting | Lightweight, multi-protocol notifications |
| [Dionaea](https://github.com/DinoTools/dionaea) | Malware capture research | Network simulations and sample capture |

The [capability review](docs/product-capabilities.md) records the official sources, reviewed revisions and implementation limits for this comparison.

## Datasheet

| Specification | Details |
| --- | --- |
| Development version | 2.14.0-dev, control schema 23 |
| Language | Go, version in go.mod |
| Management interface | Web, English and Simplified Chinese |
| Storage | SQLite WAL and durable local delivery queues |
| Core protocols | HTTP, SSH, MCP; optional synthetic OpenAI and Ollama-compatible APIs |
| Additional services | Limited Redis, MySQL, FTP, SMTP and Telnet simulations; separate local Modbus/TCP and MQTT labs |
| Management limits | Up to 20 configured nodes per controller and 24 resources per node in a plan. Throughput requires site-specific validation |
| Evidence | Encrypted storage, redacted exports, auditing and offline verification |
| Deployment | Local preview, standalone containers, split controller and nodes |
| Preview platforms | Windows amd64, Linux amd64 and Linux arm64 |
| Optional components | Configured model-assisted review; the demo needs no model key |
| License | AGPL-3.0 |

[Protocol catalog](docs/protocol-catalog.zh-CN.md) · [Capacity planning](docs/capacity-plan.zh-CN.md) · [Product acceptance](docs/product-acceptance.zh-CN.md)

## Deployment options

| Option | Suitable for | Guide |
| --- | --- | --- |
| Temporary local lab | Students, developers and first-time users | Quick start below |
| Persistent local site | Personal research and isolated labs | [Setup wizard](docs/setup-wizard.zh-CN.md) |
| Standalone containers | Dedicated test VM | [Standalone deployment](deploy/standalone.md) |
| Split controller and nodes | Controlled multi-node defensive labs | [Operations reference](docs/operations-reference.md) |
| Backup and upgrades | Existing site operators | [Recovery](docs/recovery-operations.md) · [Upgrade](docs/site-upgrade.zh-CN.md) |

### Quick start

With Go 1.27.5 or later installed, open a terminal and run:

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

Open the local Workbench URL printed in the terminal. Sign in using the temporary token from the displayed Token file. Explore Overview, Sessions and Task timeline using the supplied synthetic data. Press Ctrl+C to exit. The disposable workbench runs for at most 15 minutes.

For a persistent site, follow the [installation and operations reference](docs/operations-reference.md). Evaluate development previews on isolated devices and verify access, network isolation, backup and recovery before deployment.

## Recommended proof of concept

| Experiment | Procedure | Acceptance criteria |
| --- | --- | --- |
| First investigation | Open the demo dashboard and sessions | Each event can be traced to a session |
| Permission review | Inspect the denied actions in the sample timeline | Identify when the denial occurred |
| Evidence handover | Organize and verify sample case evidence | A second investigator can independently review it |
| Recovery exercise | Check health and backups at an isolated test site | Recovered records and site state can be verified |

[First investigation guide](docs/first-investigation.zh-CN.md) · [Acceptance workflows](docs/acceptance-workflows.zh-CN.md)

## Solutions

- **Security operations:** Organize observations into investigation cases for human review and handover.
- **Software development:** Validate access controls in synthetic business environments and retain reviewable records.
- **Teaching and labs:** Learn protocols, logs, sessions and evidence analysis through simulated services.
- **AI security research:** Study automated client behavior and compare defensive policies in authorized, reproducible experiments.

## Documentation and community

[English documentation](docs/README.md) · [中文文档](docs/README.zh-CN.md) · [CLI](docs/cli.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md) · [Roadmap](docs/roadmap.zh-CN.md)

Use Sahara only in isolated environments that you own or have permission to operate. Keep real credentials and private traffic out of public issues. See [Security](SECURITY.md) and [Legal](LEGAL.md).

[AGPL-3.0](LICENSE) · [Third-party notices](NOTICE)
