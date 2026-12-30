<p align="center"><img src="internal/control/web/mark.svg" width="64" alt="Sahara"></p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>A distributed honeypot platform for evidence-oriented security research</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><strong>English</strong> · <a href="README_ZH.md">简体中文</a>
</p>

**Sahara 3.1.0 · schema 23**

## Overview

Sahara is an open-source, self-hosted honeypot system for analyzing interactions with synthetic services. It combines distributed sensors, a central state and evidence ledger, and an investigation workbench that reconstructs observable task history across HTTP, virtual SSH and optional MCP interfaces.

Its research focus is the reproducibility of evidence, policy decisions, cross-service associations and investigation outcomes under controlled conditions. Behavior indicators are hypotheses for analyst review. AI identity, population-level detection rates and causal effects require independent evidence and evaluation.

## Demonstration

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-en.gif" width="100%" alt="Sahara local synthetic workbench walkthrough"></a>

*41-second bilingual recording on a disposable loopback lab with synthetic data.* [Full video (MP4)](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4) · [Workflow lab](eval/agent-lab/README.md)

<a id="poc"></a>
## Quick start

Requires the [Go toolchain specified in go.mod](go.mod) and a browser. Use an isolated environment you own or are authorized to test.

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

Open the printed `Workbench` URL and sign in using the temporary token stored in the indicated `Token file`. Inspect **Overview**, **Task timeline** and **Investigation replay**. The lab runs eight synthetic sessions and stops after 15 minutes or Ctrl+C.

<a id="features"></a>
## Research capabilities

| Area | Scope |
| --- | --- |
| Distributed collection | Node registration, policy synchronization, encrypted evidence, persistent outboxes |
| Service simulation | HTTP, virtual SSH, optional MCP, synthetic business workflows and swarm placement |
| Investigation | Event search, task timelines, evidence association, historical replay and signed cases |
| Operations | Role-based access, audit, retention, health, replication and recovery |
| Evaluation | Controlled agent-boundary trials, offline policy comparison and reproducible synthetic experiments |
| Integration | Redacted SIEM feeds, notifications, regional review and delivery reconciliation |

<a id="design"></a>
## Architecture

[![Sahara subsystem architecture](docs/showcase/architecture-en.svg)](docs/showcase/architecture-en.svg)

The control hub owns the site state and management interface. Sensors maintain local delivery queues and receive versioned policies. Optional services and research ledgers have independent execution and storage boundaries.

[Full-size SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/architecture-en.svg) · [Architecture reference](docs/architecture.md) · [Management API](docs/management-api.md) · [Configuration](docs/configuration.md)

## Runtime states

[![Sahara runtime state transitions](docs/showcase/runtime-en.svg)](docs/showcase/runtime-en.svg)

Policy freshness, observation durability and control recovery are distinct state machines. Event delivery is confirmed by a valid hub reply. Retained outbox records support retry and deduplication by event ID.

[Full-size SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/runtime-en.svg) · [Recovery operations](docs/recovery-operations.md) · [Workflow workbench](docs/workflow-workbench.md)

## Reproducibility

```bash
go test ./...
python scripts/check_guides.py
```

| Material | Reference |
| --- | --- |
| Evaluation methods and datasets | [eval/](eval/README.md) |
| Controlled boundary trials | [Trial protocol](docs/trial-protocol-v1.md) |
| Policy comparison | [Defense lab](docs/defense-lab.md) |
| Enterprise experimental results | [Lab results](docs/enterprise-lab/latest-results.zh-CN.md) |

<a id="deploy"></a>
## Deployment and documentation

Build the Go CLI with `go build ./cmd/sahara`. Published binaries, source archives and release metadata are available in [Releases](https://github.com/Coff0xc/sahara/releases).

- [Operations reference](docs/operations-reference.md) · [Deployment](deploy/standalone.md) · [CLI](docs/cli.md)
- [Documentation index](docs/README.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md)

Review [legal](LEGAL.md) and [security](SECURITY.md) guidance before deployment. Use only authorized environments and synthetic data in shared research artifacts.

## License and citation

AGPL-3.0. See [LICENSE](LICENSE), [NOTICE](NOTICE) and [CITATION.cff](CITATION.cff).
