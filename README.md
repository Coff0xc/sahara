<p align="center">
  <img src="internal/control/web/mark.svg" alt="" width="64">
</p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>Build a honeypot swarm. Follow a task across protocols. Verify the evidence.</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img alt="CI" src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg"></a>
  <a href="go.mod"><img alt="Go 1.27.5" src="https://img.shields.io/badge/Go-1.27.5-137768"></a>
  <a href="LICENSE"><img alt="AGPL-3.0" src="https://img.shields.io/badge/License-AGPL--3.0-c94b21"></a>
  <a href="https://github.com/Coff0xc/sahara/stargazers"><img alt="GitHub stars" src="https://img.shields.io/github/stars/Coff0xc/sahara?style=flat&amp;color=e99b4a"></a>
</p>

<p align="center">
  <strong>English</strong> · <a href="README_ZH.md">简体中文</a> &nbsp; / &nbsp;
  <a href="docs/showcase/sahara-tour.mp4"><strong>▶ 27s demo</strong></a> &nbsp;·&nbsp;
  <a href="#quick-start">Quick start</a> &nbsp;·&nbsp;
  <a href="#architecture">Architecture</a> &nbsp;·&nbsp;
  <a href="docs/README.md">Docs</a>
</p>

**Sahara is a self-hosted honeypot platform for investigating human, scripted and AI agent activity.** Give visitors a synthetic workplace with web apps, a virtual SSH shell and MCP tools. Follow the choices they make, even when a task moves from one service to another.

[![Sahara in English. The demo recorded 49 events in eight sessions and blocked two submissions.](docs/showcase/overview-en.png)](docs/showcase/overview-en.png)

**The first case you can reproduce** · Two sessions tried to submit a read-only plan. Both writes were blocked. Open the two sessions to compare what each saw, which clues they followed and where they tried to change state. The demo runs on loopback with synthetic data and needs no model key.

## Quick start

Install [Go 1.27.5 or later](go.mod), then run the disposable workbench from a checkout.

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

1. Open the URL printed after `Workbench`. Sign in with the temporary token from the path printed next to `Token file`. Use **EN** to switch languages.
2. Check **Overview**, then open **Sessions**. Compare the HTTP and SSH jobs. Open **Task timeline** to inspect the order of events and the denied submissions.
3. Press **Ctrl+C** to stop. The lab cleans up its temporary state on exit and stops automatically after 15 minutes.

**Current development build · 2.14.0-dev · schema 23**

For a persistent site, [build the CLI and run the local setup wizard](docs/operations-reference.md#quick-start). Before opening a schema 22 site, stop it, check its backup and [upgrade into a new directory](docs/site-upgrade.zh-CN.md).

[Development checks and limits for 40 upgrades (Chinese)](docs/upgrade-40.zh-CN.md) · [Regression, trials and pilots (Chinese)](docs/acceptance-workflows.zh-CN.md). The first successful gap supplement upgrades the external observation ledger to v3. Preserve an offline backup before upgrading. Older programs cannot read v3.

In AI trials, the [honeypot alert benchmark](docs/fact-benchmark.zh-CN.md) compares R8 with earlier policies on the same synthetic observations. Inspect reliability, source pairs, errors that both policies made and terminal outcomes before and after collection. Ties remain undecided. Replay with `sahara fact-benchmark --verify report.json --require-current-majority --require-improvement --require-safety --require-shared`.

## Build a swarm

Drag a service onto a node, or open the assistant with **Alt + J** and try *“Plan three nodes with 18 services for finance and cloud infrastructure.”* Check the proposed assignments, confirm the revision, then follow each node's heartbeat. The planner uses a local bilingual catalog. Rollback restores the previous plan.

| English · offline builder | 简体中文 · 本地演示 |
| --- | --- |
| [![A draft with office, cloud and compute nodes in the English builder](docs/showcase/swarm-en.png)](docs/showcase/swarm-en.png) | [![中文编排画布中的办公中心、云平台与算力集群](docs/showcase/swarm-zh.png)](docs/showcase/swarm-zh.png) |

[**▶ Watch the 27-second walkthrough**](docs/showcase/sahara-tour.mp4) · [Download MP4](https://raw.githubusercontent.com/Coff0xc/sahara/main/docs/showcase/sahara-tour.mp4) · [Chinese dashboard](docs/showcase/overview-zh.png)

The video uses simulated nodes and receipts. A live rollout needs registered HTTP sensors. **1,045 read-only HTTP resources** in **90 groups** share existing listeners. A plan can assign up to **24 resources per node** across **20 nodes**. Each resource has its own route and response fields. [Explore the catalog](docs/swarm-resources.zh-CN.md).

## What you can investigate

| Question | Where to look |
| --- | --- |
| Did a task move from HTTP to SSH to MCP? | Trace single-use handoffs, revision changes and missing receipts in the [task timeline](docs/workflow-workbench.md). A shared address alone is insufficient to verify a handoff. |
| What if the client has no recognizable signature? | Review recurring 3–5 step sequences across retained sessions. The miner checks for a later repeat from a separate source. Each step links to the underlying session. [Behavior learning](docs/agent-markers.zh-CN.md) |
| Where did a framework label come from? | Inspect the matching channel and rule version. Start with 39 framework families. Opt into public source discovery, track candidates awaiting corroboration and roll back an update. [Detection rules](docs/agent-markers.zh-CN.md) |
| Can I review an alert without sending traffic to a model? | Use [18 built-in assistant skills](docs/assistant.zh-CN.md), deterministic checks and [scheduled reviews](docs/automation.zh-CN.md). Optional local model review uses selected fields. |
| Can another analyst check my conclusion? | Export a [signed, redacted case](docs/investigation-cases.md), verify it offline and compare policies against the same recorded events in the [defense lab](docs/defense-lab.md). |

**A useful distinction** · A task receipt can establish a handoff. Repeated timing and a framework marker can suggest automation. Neither proves who operated the client, whether an AI chose the action or whether an exploit succeeded.

## Architecture

[![Nine steps from approved plan to sensor, durable outbox, hub, storage, review and export](docs/showcase/architecture-en.svg)](docs/showcase/architecture-en.svg)

- **Management** · Operators approve a revision in the private console. Registered sensors fetch assignments on heartbeat and report the version they applied.
- **Collection** · Nodes seal evidence and queue deliveries locally. The hub deduplicates event IDs, checks handoffs and persists sessions in SQLite. A synchronous recovery replica is optional.
- **Review** · Learned labels remain separate from recorded events. Source reads are audited. Analysts can send [redacted ECS events](docs/siem-export.md) to a SIEM.
- **Separate services** · The [AI decoy](docs/ai-decoy-v2.4.md) and [controlled agent trials](docs/agent-boundary-trials.md) keep independent records. [Modbus/TCP and MQTT fixtures](docs/industrial-local.zh-CN.md) run on loopback only.

[Trust boundaries](docs/architecture.md) · [Protocol catalog](docs/protocol-catalog.zh-CN.md) · [Configuration](docs/operations-reference.md#configuration) · [Capacity results](docs/operations-reference.md#capacity-and-acceptance) · [Recovery](docs/recovery-operations.md)

## Get involved

A useful first contribution is a **synthetic scenario with an expected timeline**. Describe the normal task, the action that should be denied and the evidence a reviewer should find. [Contributing](CONTRIBUTING.md) · [Roadmap](docs/roadmap.zh-CN.md) · [Changes](CHANGELOG.md)

If Sahara helped you reproduce an investigation, **[star the repository](https://github.com/Coff0xc/sahara)** to help other defenders find it.

Use only on isolated systems you own or have written permission to instrument. Keep real traffic and credentials out of issues. [Report security concerns privately](SECURITY.md) · [Acceptable use](LEGAL.md) · [AGPL-3.0](LICENSE) · [Notices](NOTICE)
