# Documentation index

The [root README](../README.md) explains the product and quick start. The [Chinese index](README.zh-CN.md) maps the same material for Chinese-speaking operators. Read [LEGAL.md](../LEGAL.md) and [SECURITY.md](../SECURITY.md) before deployment.

## Start here

| Goal | Document | Scope |
| --- | --- | --- |
| Review new activity | [Framework markers](agent-markers.zh-CN.md) · [Automatic review](automation.zh-CN.md) · [Industrial services](industrial-local.zh-CN.md) | Passive HTTP indicators, scenario rules, disclosure checks and local telemetry |
| Operate a swarm | [Assistant](assistant.zh-CN.md) · [Resource catalog](swarm-resources.zh-CN.md) · [Session review](session-triage.zh-CN.md) · [Bilingual skills](../internal/control/web/skills) | Local assistant, sensor receipts, anonymous source correlation and advisory timing |
| Check permissions and investigate | [Private directory](private-dir.zh-CN.md) · [First case](first-investigation.zh-CN.md) · [Protocol status](protocol-health.zh-CN.md) · [Access baseline](access-baseline.zh-CN.md) | Local setup, operations and recovery checks (Chinese) |
| Start a personal site | [Install a verified program](wizard-install.zh-CN.md) · [Wizard](setup-wizard.zh-CN.md) · [Supervisor](site-runtime.zh-CN.md) · [Snapshots](site-snapshots.zh-CN.md) · [Retirement](site-retirement.zh-CN.md) | Local sites, recovery and offline checks |
| Administer a site | [Operators](operator-access.zh-CN.md) · [SSO](operator-sso.zh-CN.md) · [Offline directory review](directory-review.zh-CN.md) · [Batch enrollment](fleet.zh-CN.md) · [Storage](storage-operations.zh-CN.md) · [Updates](offline-updates.zh-CN.md) | Privileged operations, trust and boundaries |
| Investigate and deliver | [Assignments](case-queue.zh-CN.md) · [Search](event-search.zh-CN.md) · [Case comparison](case-comparison.zh-CN.md) · [Quarantine](quarantine.zh-CN.md) · [SSH playback](terminal-replay.zh-CN.md) · [Notifications](notification-policy.zh-CN.md) · [Mail](notification-mail.zh-CN.md) · [Handoff](notification-handoff.zh-CN.md) · [SIEM](siem-receivers.zh-CN.md) · [Wazuh](siem-wazuh.zh-CN.md) · [Reports](operations-reports.zh-CN.md) · [Offline analytics](analytics.zh-CN.md) | Team workflows and delivery semantics |
| Understand what is implemented and what remains an investigation lead | [Product capabilities](product-capabilities.md) | Current scope, comparisons, evidence limits |
| Get oriented in the code and runtime boundaries | [Architecture](architecture.md) | Hub, sensors, data flow and trust boundaries |
| Install one host or a split hub/node deployment | [Standalone deployment](../deploy/standalone.md); [hub Compose](../deploy/compose.hub.yaml); [node Compose](../deploy/compose.node.yaml); [node egress boundary](../deploy/node-egress.md) | Deployment topology, host firewall, and distributed-node egress allowlist |
| Operate the product day to day | [Usage](usage.md) | CLI and operator cookbook |
| Plan development and acceptance | [12-month product and engineering roadmap (Chinese)](roadmap.zh-CN.md) | Milestones, interaction, evidence, evaluation, and rollout criteria |
| Find every document in this tree | [Documentation source index](README.md) | This page |

## Interfaces and configuration

| Document | Contents |
| --- | --- |
| [Configuration reference](configuration.md) | Environment variables, defaults, role and loading boundaries |
| [CLI reference and command index](cli.md) | Commands, flags, key sources, output and write boundaries |
| [Control management API](management-api.md) | Authenticated control API, node-internal API, pagination and sensitive operations |
| [Metrics](metrics.md) | Prometheus metrics and chain fields |
| [MCP decoy](mcp.md) | Optional probe-side MCP protocol |
| [OpenAI-compatible decoy](public-ai-adapter.md) | Synthetic `/v1/chat/completions` API |
| [Independent AI decoy and journal](ai-decoy-v2.4.md) | `serve aidecoy`, hashed gateway credentials, durable encrypted evidence |
| [Business narrative chain](narrative-chains.md) | `ops-portal` discovery, policy toggle and credential handoff |
| [Scenario compiler](scenario-compiler.md) | Scenario bundle authoring, validation, and current deployment boundary |
| [Terminal](terminal.md) | SSH implementation and virtual filesystem |
| [Source investigation](source-investigation.md) | Source-address access, allowlists, and containment boundaries |
| [Capture and connection records](capture-completion.md) | Discovery links, text commands, SSH lifecycle and response outcomes |
| [Experimental high-interaction VM](high-interaction.md) | Separate Firecracker staging path; integration and acceptance limits |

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
| [Node outbox archive](outbox-archive.md) | Encrypted segments, external checkpoint, verify-before-prune and transactional restore |
| [Schema 8 → 11 upgrade](upgrade-2.9.md) | Upgrade and compatibility notes |
| [Evidence policy](evidence/README.md) | Why deployment and raw evidence bundles are not public |
| [Third-party notices](third-party.md) | Runtime and bundled dependency license inventory |
| [Changelog](../CHANGELOG.md) | Public change history |
| [Source maintenance](source-maintenance.md) | Go runtime, retained Python compatibility oracle and release contents |
| [Contributing](../CONTRIBUTING.md) | Build, formatting, checks and contribution rules |

## Research, verification, and historical records

| Area | Documents |
| --- | --- |
| Historical v2.5 assessment | [Assessment](research-v2.5/assessment.md), [function coverage](research-v2.5/function-coverage.md), [vendor landscape](research-v2.5/vendor-landscape.md), [fingerprint review](research-v2.5/fingerprint-review.md) |
| Design references | [Research-to-module mapping](reference-integration.md), [research overview](research.md), [dated research](research-2026-11-25.md) |
| Offline evaluation | [Evaluator usage and limits](../eval/README.md#offline-scorer), [labeled corpus v1](../eval/corpus/README.md) |
| Upgrades and rollback | [Current pilot and schema 23](recovery-operations.md) · [Managed site migration](site-upgrade.zh-CN.md) · [Historical schema 11 to 12 transition](upgrade-2.10.1.md) |
| Planned delivery | [Next iterations](next-iterations.md) |
| Earlier reliability and verification | [Reliability v2.4](reliability-v2.4.md), [deploy acceptance history](deploy-acceptance.md), [verification record](verification.md) |
| v2.4 records | [Release](release-v2.4.md), [acceptance](acceptance-v2.4.md), [AI quality](quality-ai-v2.4-review.md), [production review](production-review-v2.4.md) |
| v2.4.1 records | [Quality](quality-v2.4.1.md), [acceptance](acceptance-v2.4.1.md) |
| v2.5 records | [Release](release-v2.5.md), [acceptance](acceptance-v2.5.md), [key lifecycle](research-v2.5/evidence-key-lifecycle.md), [HTTP review](research-v2.5/review-http.md), [keyring review](research-v2.5/review-keyring.md), [terminal review](research-v2.5/review-terminal-status.md) |
| Earlier implementation reviews | [Go migration](refactor.md), [targeted review](review-2026-11-25.md), [implementation review](implementation-review-2026-11-25.md) |
| Capture and comparison snapshots | [Capture diagnosis](capture-diagnosis-2026-11-25.md), [decoy comparison](decoy-comparison-2026-11-25.md), [external compatibility lessons](true-referees.md) |
| Unexecuted collection plan | [Public capture window](public-window-plan.md) |

Historical acceptance records describe the execution and artifacts available at the time. They are not proof that another machine, build, release, or present-day deployment has passed the same checks.

References to withheld evidence lead to the [public evidence policy](evidence/README.md). Original archive locations are retained in link titles; the files themselves are not published.
