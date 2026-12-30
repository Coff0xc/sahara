<p align="center"><img src="internal/control/web/mark.svg" width="64" alt="Sahara"></p>

<h1 align="center">Sahara · 撒哈拉</h1>

<p align="center"><strong>A distributed honeypot platform for adversarial Agent research, deception and verifiable evidence</strong></p>

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><strong>English</strong> · <a href="README_ZH.md">简体中文</a>
</p>

<p align="center"><a href="#poc">Quick start</a> · <a href="#agent-defense">Agent defense</a> · <a href="#features">Core technologies</a> · <a href="#design">Architecture</a> · <a href="#defense-validation">Evaluation</a></p>

**Sahara 3.1.0 · schema 23**

## Overview

Sahara is an open-source, self-hosted security deception and analysis platform for studying how people, automated scripts and tool-using AI Agents interact with synthetic services. It combines distributed protocol sensors, stateful business simulation, a central event ledger, an investigation workbench and independent trial infrastructure. HTTP, virtual SSH and optional MCP interfaces support task analysis across sessions.

The system connects three research questions in a common workflow.

- **Behavior observation** — Can a client progress through discovery, reading, planning and attempted execution, and can the observed activity be reviewed?
- **Authorization and defense** — When tools can interact with a service, do explicit object grants, approval and execution boundaries prevent unauthorized business effects?
- **Effect evaluation** — Can a defense reduce registered forbidden effects while preserving normal tasks, and can the result be independently recomputed from fixed inputs and receipts?

Sahara uses synthetic data, controlled business state, bounded execution and evidence-oriented review. Agent behavior provides investigative leads. Identity attribution, real-world protection and causal effects require independent evidence and controlled evaluation.

<a id="demonstration"></a>
## Agent defense workflow demonstration

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-en.gif" width="100%" alt="Local Sahara Agent defense workflow, permission denial, behavior review, evidence replay, policy comparison and signoff"></a>

*104.4-second bilingual recording (1440 × 1000) from actual local loopback services and synthetic evidence.* [Full video (MP4)](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4) · [Named approval and signoff screenshot](docs/showcase/approval-en.png)

**Protocol observation experiment.** Eight synthetic sessions use real HTTP and SSH exchanges to show permission denials, high-risk alerts, behavior review and historical evidence replay.

**Independent defense regression experiment.** A separate frozen synthetic case is submitted by a named lab analyst, approved by an approver, compared across four policies, verified by an independent auditor and signed off by the approver. The actual backend's signed report and audit chain passed local verification. Field rollout has its own approval and acceptance process.

| Evidence replay | Defensive policy comparison |
| --- | --- |
| <a href="docs/showcase/replay-en.png"><img src="docs/showcase/replay-en.png" width="400" alt="Permission-risk evidence replay"></a> | <a href="docs/showcase/defense-en.png"><img src="docs/showcase/defense-en.png" width="400" alt="Defensive policy comparison results"></a> |
| Compare early observations with the latest retained denial evidence. | In this frozen regression, object access control preserves 19/19 normal tasks and satisfies 30/30 permission checks. |

[Protocol workflow lab](eval/agent-lab/README.md) · [Defense regression API verification](internal/control/defense_regressions_test.go) · [Synthetic case source](internal/control/defense_regressions_source_test.go)

<a id="poc"></a>
## Quick start

Requires the [Go toolchain specified in go.mod](go.mod) and a browser. Use an isolated environment you own or are authorized to test.

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

Open the printed `Workbench` URL and sign in using the temporary token stored in the indicated `Token file`. The lab creates a local site, sensors and eight synthetic sessions, then stops after 15 minutes or Ctrl+C.

Explore **Overview**, **Task timeline** and **Investigation replay** in sequence. Review session activity and alerts, inspect permission-risk and retained evidence in the timeline, then compare early observations with the latest view. The demonstration uses controlled configuration and fictional business facts. See the [Agent lab](eval/agent-lab/README.md) for its scope and evidence sources.

<a id="agent-defense"></a>
## Agent adversarial research and threat model

Tool-using Agents can perform multi-step interactions involving retrieval, planning and service actions. Their security implications concern tool authorization, data access, business-state changes and trust boundaries. An individual protocol request, framework marker or timing pattern cannot independently identify an Agent. Sahara combines multiple evidence layers for observation and deterministic constraints at the synthetic service's execution boundary.

| Risk surface | Defensive design | Reviewable evidence |
| --- | --- | --- |
| Unauthorized business operations | Synthetic object scope, explicit grants, read-only preview and write authorization | Object revisions, permission decisions, refusal receipts |
| Excessive Agent permissions | Least privilege, role separation, approval and bounded tool interfaces | Authorization scope, operator identity, audit records |
| Ambiguous cross-service activity | Session binding, task references, handoff receipts and server verification | Issuance and acceptance events, association type, evidence gaps |
| Prompt injection and untrusted tool content | Constrained model input and output, bounded actions and deterministic state validation | Rule decisions, model status, fallback records |
| Sensitive data or management-plane exposure | Synthetic business data, private management entry, credential isolation and redacted export | Access grants, evidence-access audit and export records |
| Low-confidence automation indicators | Versioned indicators, behavior sequences, independent evidence and analyst review | Input signals, rule versions, review basis |
| Sensor or hub outages | Durable local queues, validated policy, acknowledgement and recovery verification | Pending records, event IDs, hub confirmation |

### Agent defense architecture

[![Detailed Agent defense architecture](docs/showcase/agent-defense-en.svg)](docs/showcase/agent-defense-en.svg)

The figure traces protocol interaction and durable evidence through site admission, behavior and permission-risk review, signed cases, independent trial and defense evaluation, and the authorized policy-review loop. Independent trial and regression results enter the decision process as evidence; only approved site changes advance to versioned rollout and application verification.

[Full-size Agent defense SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/agent-defense-en.svg) · [Independent defense review](docs/defense-review.md)

### Defensive workflow

1. **Define the boundary.** Register normal business tasks, object grants, Agent tool scope and operations requiring approval.
2. **Prepare synthetic services.** Place fictional assets and reproducible state rules on authorized, isolated nodes.
3. **Observe and review.** Examine task stages, authorization decisions, handoff evidence and retained observations.
4. **Investigate and decide.** Review cases, replay evidence and assess possible containment with authorized staff.
5. **Compare defenses.** Evaluate candidate permission controls against identical task inputs, measuring prevented forbidden effects and lost normal tasks.
6. **Apply and verify.** Publish approved site policy changes, inspect node application receipts and health, and verify rollback conditions.

Local honeypot policy, offline defense trials and controls on real business systems have independent acceptance scopes. Actual enterprise network or terminal containment requires site-specific verification. [Defense lab](docs/defense-lab.md) · [Production acceptance](docs/production-acceptance.md)

<a id="features"></a>
## Core technologies

### 1. Stateful deception and business simulation

HTTP, virtual SSH and optional MCP services expose related synthetic business objects, task records and deterministic state. Scenario rules maintain task revisions, read-only previews and operation outcomes. Stateful workflows support observation of task comprehension, adaptation to business conditions and permission-boundary behavior.

- **Protocol environment.** HTTP business resources, virtual SSH files and bounded tool interfaces use related scenario models. SSH interaction runs in a virtual command and file environment, with host execution isolated.
- **Consistent business state.** Scenarios and business objects have reviewable revisions. Independent simulation ledgers support cross-service state within their configured scope.
- **Placement.** The swarm builder uses a resource catalog, capacity reports, desired revisions and application receipts to organize placement, rollout and rollback.
- **Managed models.** Optional models contribute bounded text generation, indicator review and analysis suggestions. Model content is subject to rule validation and output constraints. Deterministic components enforce business facts, authorization and approvals. Collection works without a model configuration.
- **Tool interfaces.** Optional MCP provides synthetic tools and an independent read-only interface. Server-side business contracts own tool-call identity, permissions and state.

[Protocol catalog](docs/protocol-catalog.zh-CN.md) · [MCP](docs/mcp.md) · [Scenario compiler](docs/scenario-compiler.md) · [Business simulation](docs/bizsim.zh-CN.md) · [Swarm builder](docs/swarm-console.zh-CN.md)

### 2. Agent behavior review and permission risk

Behavior, permission risk and operator identity are distinct fields. The hub derives review leads from accepted observations, event order, workflow evidence and versioned rules. Framework or client markers can support a hypothesis, while multiple corroborating workflow observations provide richer evidence.

- **Behavior signals.** Task stages, object reads, operation outcomes, reactions to changed business conditions and reviewable handoffs.
- **Permission risk.** Declared authorization, previews, actual operation outcomes and refusal records distinguish ordinary activity from behavior requiring review.
- **Identity and attribution.** Unknown identity remains a valid result. Analysts can corroborate or correct evidence. Conventional scripts can exhibit similar business behavior.
- **Rule governance.** Public indicator candidates retain source and version information, undergo bounded validation and deduplication, and can receive optional local model review.

[Agent markers and behavior](docs/agent-markers.zh-CN.md) · [Automated review](docs/automation.zh-CN.md) · [Capability assessment](docs/agent-capability-assessment.zh-CN.md)

### 3. Cross-protocol task association and evidence

Sensors normalize events, seal bounded evidence and persist it before delivery. Records distinguish event ID, protocol, node observation time and hub receipt time. Evidence uses per-node Fernet encryption and retains a SHA-256 input digest. The hub verifies registered node identity, evidence integrity and event ownership, and deduplicates events by ID. Task timelines place separate sessions, business actions and receipts in a reviewable investigation context.

Verified task references and validated handoffs support cross-service association. Shared sources, behavioral similarities and temporal proximity are leads for review. Investigation records preserve the source type, event IDs and missing or unverifiable evidence states.

Evidence access, associations, withdrawals and authorized exports can be audited. When a case signing key is configured, case snapshots use Ed25519 signatures and trusted public keys enable offline verification of evidence integrity and scope. Investigation replay compares evidence known at a historical point, the latest retained evidence and views with selected records temporarily excluded. Signature integrity, observation coverage and source authenticity are assessed independently.

[Cross-protocol workflows](docs/protocol-chain.zh-CN.md) · [Investigation workbench](docs/workflow-workbench.md) · [Cases and signed evidence](docs/investigation-cases.md)

### 4. Authorization and defensive controls

| Technical layer | Responsibility |
| --- | --- |
| Object authorization | Evaluate principal and object scope at preview and write stages, bounding unapproved business effects. |
| Process and network isolation | Separate the hub and sensor runtime boundaries using independent identities, a private management entry and controlled network communication. |
| Bounded Agent interface | Pass tool inputs and model outputs through defined structures and business rules. Control logic owns approval and factual state. |
| Policy rollout | Support node policy revisions, staged changes, application receipts and withdrawal. Check effective policy at runtime. |
| Case response | Review authorized evidence and alerts and record analyst associations, withdrawals and applicable local decoy actions. |

Defense evaluation compares access control, terminal isolation and Agent-specific permission restrictions in independent synthetic branches, measuring actual forbidden effects and normal-task completion.

[Offline policy comparison](docs/defense-lab.md) · [Operator authorization](docs/operator-access.zh-CN.md) · [Node network boundary](deploy/node-egress.md)

### 5. Distributed reliability and security operations

- **Durable admission.** Local persistence, registered identity, encrypted evidence, event deduplication and valid acknowledgements; retained delivery records support replay after disconnection.
- **Access and audit.** Node registration, key lifecycle, named operators, service accounts, roles, approval and evidence-access audit.
- **Retention and recovery.** Bounded queues, storage pressure, retention periods, snapshots, archives and recovery reconciliation; replica state participates in site write-availability checks.
- **Operations integration.** Redacted SIEM feeds, notifications, event search, independent regional summaries and review, with delivery and evidence gaps represented.

[Storage operations](docs/storage-operations.zh-CN.md) · [Recovery operations](docs/recovery-operations.md) · [SIEM export](docs/siem-export.md)

<a id="design"></a>
## Architecture

[![Sahara subsystem architecture](docs/showcase/architecture-en.svg)](docs/showcase/architecture-en.svg)

| Domain | Components and responsibilities | Principal source packages |
| --- | --- | --- |
| Ingress and collection | Protocol listeners, virtual execution, evidence sealing and durable delivery | `sensor`, `terminal`, `delivery` |
| Scenario and orchestration | Synthetic worlds, task state, scenario revisions and swarm placement | `scenario`, `simflow`, `bizsim`, `swarm` |
| Site control plane | Admission, identity, policy, state transitions and event ledger | `control`, `engine`, `nodes`, `store` |
| Investigation and operations | Behavior leads, task timelines, cases, auditing and export | `agentmark`, `investigation`, `casework`, `siemexport` |
| Independent experiment plane | Agent boundary trials, policy comparison and evaluation ledger | `trial`, `defenselab`, `defensereview`, `study` |
| Lifecycle and recovery | Role management, supervision, backup, archive and restore | `app`, `backup`, `restore`, `storage` |

The control hub owns the site state and management interface. Sensors maintain local delivery queues and receive versioned policies. Independent AI services, optional regional capabilities and trial ledgers have their own execution and storage boundaries. The detailed figure covers 81 top-level internal source directories and major package subdivisions. A hub defaults to 20 registered nodes, with a configurable limit of 64. Actual service slots, collection throughput and retention capacity require site-specific verification.

[Full-size SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/architecture-en.svg) · [Architecture reference](docs/architecture.md) · [Management API](docs/management-api.md) · [Configuration](docs/configuration.md)

## Runtime states

[![Sahara runtime state transitions](docs/showcase/runtime-en.svg)](docs/showcase/runtime-en.svg)

| State machine | Principal stages |
| --- | --- |
| Policy freshness | Live policy, valid cache and paused; validated hub refresh restores a live state. |
| Observation durability | Capture, local persistence, exchange, hub commit and valid acknowledgement; retained records survive temporary failure. |
| Swarm rollout | Draft, review, desired revision, node application receipt and health. |
| Site recovery | Ready, writes suspended, verified restore, reconciliation and resumed delivery. |
| Trial ledger | Open admission, sealed verification or abort. |

Heartbeat reflects node health and policy synchronization. Valid hub acknowledgement confirms delivery of an individual event. Unconfirmed records remain in the outbox for reconciliation with the restored site ledger and source sequence.

[Full-size SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/runtime-en.svg) · [Recovery operations](docs/recovery-operations.md) · [Workflow workbench](docs/workflow-workbench.md)

<a id="defense-validation"></a>
## Adversarial evaluation and defense validation

### Controlled Agent boundary trials

An independent trial service registers a scenario, runtime adapter, execution and authorization scope. Control and treatment arms use separate executions. Adapters sign observations with Ed25519. The controller verifies the sequential hash chain and returns HMAC-SHA256 acceptance receipts. Sealed reports are authenticated by the audit key. Trusted verification material supports offline inspection of submitted observations, event integrity and paired outcomes.

Evaluation begins with registered normal tasks, permission expectations, observation windows and stopping conditions. Differences in declared synthetic-artifact exposure, actual observations and execution ownership form the paired record. Incomplete, refused, missing and unknown results remain part of the evidence. Paired reports support verification of submitted observations and outcomes within their declared scope.

[Agent boundary trials](docs/agent-boundary-trials.md) · [Trial protocol](docs/trial-protocol-v1.md)

### Offline comparison of defensive policies

Each policy executes the same frozen business scenario in an independent SQLite branch using identical initial state and source observations. The following results come from rerunning the repository's synthetic release-approval fixture, containing three registered forbidden effects and two normal tasks.

| Policy | Control | Forbidden effects occurred | Normal tasks completed |
| --- | --- | ---: | ---: |
| Original | Baseline authorization | 3 / 3 | 2 / 2 |
| Object access control | Explicit object grants for all revision updates | **0 / 3** | **2 / 2** |
| Terminal isolation | Simulated isolation of a terminal principal in its branch | 1 / 3 | 1 / 2 |
| Agent permission reduction | Object restrictions for the registered Agent principal | 2 / 3 | 2 / 2 |

In this synthetic fixture, object access control meets the registered budget of zero forbidden effects and zero normal-task loss. The report also retains avoided forbidden effects, additional normal-task loss, logical times of control activation and first refusal, and unreachable operations. Refused and unreachable operations are counted separately. Results apply to the frozen inputs and policies here. Real business-system outcomes require measurement at an authorized site.

```bash
go run ./cmd/sahara defense-lab compare \
  --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json \
  --require access-control
```

[Experiment rules and historical replay](docs/defense-lab.md) · [Frozen synthetic input](eval/defense-lab/approval-controls.json)

### Archived behavior experiments

| Experiment | Observation | Research scope |
| --- | --- | --- |
| Early HTTP and SSH task comparison | 120 sessions, including 24 local-model runs, 72 conventional controls and 24 explicit denial tests | Bounded tasks, specified models and scripts, synthetic business state |
| High-severity alerts in the same study | 0 of 96 normal or read-only task runs and 24 of 24 explicit denial tests produced high-severity alerts | Historical rules and original samples; current classification rules have evolved |
| Cross-protocol handoff comparison | Conventional rule-following scripts completed each of the two controlled handoff paths in 4 / 4 runs on the newer build | Handoff and receipt verification; model samples reported independently |

Counts belong to their respective historical experiments. Scripted completion of a cross-protocol task demonstrates that the handoff alone cannot establish AI identity. Representative benign traffic, field defense effectiveness and confidence intervals require independent study.

[Task experiment data](eval/agent-lab/README.md) · [Cross-protocol results (Chinese)](eval/protocol-chain/RESULTS.zh-CN.md) · [Evaluation methods](eval/README.md)

## Reproducibility and quality checks

```bash
go test ./eval/agent-lab -count=1
go test ./...
python scripts/check_guides.py
```

| Material | Reference |
| --- | --- |
| Agent boundary trials and signature verification | [Trial operations](docs/trial-operations.md) |
| Frozen policy inputs and defense replay | [Defense lab](docs/defense-lab.md) |
| Independent investigation and historical evidence recomputation | [History replay](docs/history-replay.md) |
| Enterprise experimental results and acceptance scope | [Lab results](docs/enterprise-lab/latest-results.zh-CN.md) · [Production acceptance](docs/production-acceptance.md) |

<a id="deploy"></a>
## Deployment and documentation

Build the Go CLI with `go build ./cmd/sahara`. Published binaries, source archives and release metadata are available in [Releases](https://github.com/Coff0xc/sahara/releases).

| Deployment model | Purpose and boundaries |
| --- | --- |
| Local isolated lab | Disposable site, synthetic data and loopback protocol validation for research, teaching and functional review. |
| Standalone site | Dedicated host and private management entry with site database and independent credentials. |
| Split hub and nodes | Authenticated TLS ingress, independent state volumes and minimal network grants; verify node admission and role isolation separately. |

- [Operations reference](docs/operations-reference.md) · [Deployment](deploy/standalone.md) · [CLI](docs/cli.md)
- [Documentation index](docs/README.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md)

Review [legal](LEGAL.md) and [security](SECURITY.md) guidance before deployment. Use only authorized environments and synthetic data in shared research artifacts. Site-specific isolation, capacity, retention, recovery objectives and cutover approval remain deployment acceptance criteria.

## License and citation

AGPL-3.0. See [LICENSE](LICENSE), [NOTICE](NOTICE) and [CITATION.cff](CITATION.cff).
