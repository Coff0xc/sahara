# Documentation index

The [root README](../README.md) explains the product and quick start. The [Chinese index](README.zh-CN.md) maps the same material for Chinese-speaking operators. Read [LEGAL.md](../LEGAL.md) and [SECURITY.md](../SECURITY.md) before deployment.

## Start here

| Goal | Document | Scope |
| --- | --- | --- |
| Understand what is implemented and what remains an investigation lead | [Product capabilities](product-capabilities.md) | Current scope, comparisons, evidence limits |
| Get oriented in the code and runtime boundaries | [Architecture](architecture.md) | Hub, sensors, data flow and trust boundaries |
| Install one host or a split hub/node deployment | [Standalone deployment](../deploy/standalone.md); [hub Compose](../deploy/compose.hub.yaml); [node Compose](../deploy/compose.node.yaml) | Deployment topology and host setup |
| Operate the product day to day | [Usage](usage.md) | CLI and operator cookbook |
| Find every document in this tree | [Documentation source index](README.md) | This page |

## Interfaces and configuration

| Document | Contents |
| --- | --- |
| [Configuration reference](configuration.md) | Environment variables, defaults, role and loading boundaries |
| [Control management API](management-api.md) | Authenticated control API, node-internal API, pagination and sensitive operations |
| [Metrics](metrics.md) | Prometheus metrics and chain fields |
| [MCP decoy](mcp.md) | Optional probe-side MCP protocol |
| [OpenAI-compatible decoy](public-ai-adapter.md) | Synthetic `/v1/chat/completions` API |
| [Scenario compiler](scenario-compiler.md) | Scenario bundle authoring, validation, and current deployment boundary |
| [Terminal](terminal.md) | SSH implementation and virtual filesystem |
| [Source investigation](source-investigation.md) | Source-address access, allowlists, and containment boundaries |

The Agent trial service is a separate opt-in interface and ledger, not a route on the management API. Its [trial protocol](trial-protocol-v1.md) is distinct from the MCP and OpenAI-compatible decoys.

## Agent boundary trials

| Document | Use it for |
| --- | --- |
| [English overview](agent-boundary-trials.md) | Product model, protocol summary, verification limits |
| [完整中文指南](agent-boundary-trials.zh-CN.md) | Setup, events, adapter, sealing and operator checks |
| [Protocol v1](trial-protocol-v1.md) | HTTP/JSON wire contract, signatures, timing and errors |
| [Operations runbook](trial-operations.md) | Deployment, permissions, backups, recovery and incident handling |
| [`pkg/trialclient`](../pkg/trialclient/client.go) | Go reference client |
| [`pkg/trialverify`](../pkg/trialverify/verify.go) | Offline report verification entry point |

Trial reports attest to the signed observations and controller receipts represented in the report. They do not attest runtime integrity, observation completeness, AI identity, population detection rates, or causal effect.

## Operations, upgrade, and evidence

| Document | Contents |
| --- | --- |
| [Standalone deployment](../deploy/standalone.md) | Single-host production files and host setup |
| [HTTPS admin gateway](../deploy/admin-https.md) | Optional externally reachable management gateway |
| [Backup and recovery design](backup-recovery-v2.4.md) | Product data backup/recovery constraints and test scope |
| [Schema 8 → 11 upgrade](upgrade-2.9.md) | Upgrade and compatibility notes |
| [Evidence policy](evidence/README.md) | Why deployment and raw evidence bundles are not public |
| [Third-party notices](third-party.md) | Runtime and bundled dependency license inventory |
| [Changelog](../CHANGELOG.md) | Public change history |

## Research, verification, and historical records

| Area | Documents |
| --- | --- |
| Current product/research assessment | [Assessment](research-v2.5/assessment.md), [function coverage](research-v2.5/function-coverage.md), [vendor landscape](research-v2.5/vendor-landscape.md), [fingerprint review](research-v2.5/fingerprint-review.md), [reference integration](reference-integration.md) |
| Planned delivery | [Next iterations](next-iterations.md) |
| Earlier reliability and verification | [Reliability v2.4](reliability-v2.4.md), [deploy acceptance history](deploy-acceptance.md), [verification record](verification.md) |
| Older release material | Files named `release-v2.*.md`, `acceptance-v2.*.md`, `quality-v2.*.md`, and dated `*-2026-11-25.md` are historical snapshots; they may refer to private or unpublished evidence. |

Historical acceptance records describe the execution and artifacts available at the time. They are not proof that another machine, build, release, or present-day deployment has passed the same checks.
