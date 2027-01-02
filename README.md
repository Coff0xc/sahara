[![Sahara · Distributed honeypots](docs/showcase/sahara-cover-en.svg)](docs/showcase/sahara-cover-en.svg)

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><strong>English</strong> · <a href="README_ZH.md">简体中文</a>
</p>

<p align="center"><a href="#poc">Run locally</a> · <a href="#demo">Demo</a> · <a href="#agent-defense">ARTEX &amp; behavior</a> · <a href="#boundaries">Access controls</a> · <a href="#features">Simulation</a> · <a href="#investigation">Investigation</a> · <a href="#defense-validation">Experiments</a> · <a href="#design">Architecture</a> · <a href="#deploy">Deploy</a></p>

**Sahara is an open-source, self-hosted distributed honeypot for studying AI agents, scripts and human operators.** Clients work with synthetic data across HTTP, virtual SSH and optional MCP services. Investigators follow task references and receipts to see which information a client used, what it was allowed to do and what actually changed.

**How far can a client get without changing a single record?** In an [early MCP restore experiment](docs/agent-honeypot-review.zh-CN.md), six scripted sessions produced 31 interactions.

> **5** work orders → **4** correct snapshots → **3** valid previews → **2** valid submissions → **0** writes

The two submissions are worth a closer look. Both clients had a valid plan. The service denied both writes. Sahara preserves the evidence for each side of that decision.

**Jump to the results** · [Adapting to a rule change](#adaptation) · [Linking sessions](#investigation) · [Protecting normal work](#policy-comparison)

<a id="poc"></a>
## Quick start

Requires the [Go toolchain specified in go.mod](go.mod) and a browser. Use an isolated environment you own or are authorized to test.

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

No LLM is required for capture or authorization. Open the printed `Workbench` URL and sign in using the temporary token stored in the indicated `Token file`. The lab creates a local site, sensors and eight synthetic sessions, then stops after 15 minutes or Ctrl+C.

**For a first investigation, follow one denied request.**

1. In **Overview**, choose a session with a permission alert and note the object and time.
2. In **Task timeline**, find the read or preview before the denial. Check whether it belongs to the same task.
3. In **Investigation replay**, compare the early and latest views. Identify the observation that changed the finding.

The [local lab](eval/agent-lab/README.md) uses HTTP and SSH. The MCP restore sample above and policy regression below have separate inputs and runs.

<a id="demo"></a>
<a id="demonstration"></a>
## Watch an investigation and a policy review

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-en.gif" width="100%" alt="Local Sahara Agent defense workflow, permission denial, behavior review, evidence replay, policy comparison and signoff"></a>

*104.4-second bilingual recording (1440 × 1000) from actual local loopback services and synthetic evidence.* [Full video (MP4)](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4) · [Approval and sign-off](docs/showcase/approval-en.png)

The first half follows eight synthetic HTTP and SSH sessions. The second follows a separate case from approval through a four-policy comparison, independent review and sign-off. The screenshot shows the larger 19-task case. The CLI example below uses a smaller case with two normal tasks.

| Evidence replay | Defensive policy comparison |
| --- | --- |
| <a href="docs/showcase/replay-en.png"><img src="docs/showcase/replay-en.png" width="400" alt="Permission-risk evidence replay"></a> | <a href="docs/showcase/defense-en.png"><img src="docs/showcase/defense-en.png" width="400" alt="Defensive policy comparison results"></a> |
| Compare early observations with the latest retained denial evidence. | In this frozen regression, object access control preserves 19/19 normal tasks and satisfies 30/30 permission checks. |

[Protocol workflow lab](eval/agent-lab/README.md) · [Defense regression API verification](internal/control/defense_regressions_test.go) · [Synthetic case source](internal/control/defense_regressions_source_test.go)

<a id="agent-defense"></a>
## From an ARTEX signal to a verified action

Sahara ships with HTTP markers for **26 framework families**, including ARTEX, HexStrike and CyberStrikeAI. A client can supply any name. The event trail lets you examine its actions independently of that label.

### How do you test a tool attribution?

**Count an event once.** A single HTTP request can carry an ARTEX declaration, a recognizable header name and a public probe marker. Analysts can inspect all three clues. Model review receives one tool reference. A match alone never raises the score, blocks a client or changes the response.

**Trace public reports to their publishers.** [Source review](internal/agentmark/consensus.go) treats two files from one publisher as a single source. Conflicting family assignments stay open for review. An older finding can still be traced to a retired rule.

**Look for use of prior information.** The hub checks what it issued in the session against later actions and receipts. Once a follow-up is verified, routine reads do not keep adding to the count.

**Look beyond known names.** [Sequence mining](internal/agentmark/miner.go) examines 3–5 consecutive actions without framework names or previous verdicts. Three anonymous sources establish a candidate pattern. A fourth must reproduce it later. Repeated visits from one source count once, and several sources can still belong to one automation system.

**Can a label teach the system to recognize itself?** A [regression test](internal/agentmark/miner_test.go) adds ARTEX and derived behavior labels to the observations. The pattern IDs stay the same. This checks for label leakage in that fixture. If required original events expire, dependent findings across sessions must be reconsidered.

[Marker sources (Chinese)](docs/agent-markers.zh-CN.md) · [Behavior checks](internal/agentmark/behavior.go) · [Sequence replay tests](internal/agentmark/miner_test.go) · [Protocol handoffs (Chinese)](docs/protocol-chain.zh-CN.md)· [Capability review (Chinese)](docs/agent-capability-assessment.zh-CN.md)

<a id="boundaries"></a>
## Why did the client stop?

| Last visible event | Check next | What the evidence supports |
| --- | --- | --- |
| A visit with no work order | Sampling, actual presentation and whether the request was a bodyless HEAD | Exclude unexposed tasks when estimating abandonment. |
| HTTP 200 followed by silence | Local write completion, client receipt, sensor backlog and sequence gaps | A status code cannot establish that the client received the information it needed. |
| An earlier listing is still visible in SSH but preview fails | Work order, revision, handoff grant and withdrawal time | A revoked grant can prevent the next action while the previous listing remains valid history. |
| Submission denied after a correct preview | Submission, decision, denial receipt and object revisions before and after | Verify the attempted change and its outcome. Count dependent steps that never ran separately. |

### Routing and authorization

When [gateway diversion](internal/gateway/decider.go) is configured, check the actual upstream destination. Mirroring can still send traffic to the original service. Sticky diversion can keep subsequent requests in the synthetic environment.

Reading a work order, previewing a result and applying a change require separate checks. Withdrawing an unused handoff can remove a client's next step even while its connection remains open and an earlier listing is still visible.

<details>
<summary>Threat model and evidence by risk</summary>

| Risk surface | Defensive design | Reviewable evidence |
| --- | --- | --- |
| Unauthorized business operations | Synthetic object scope, explicit grants, read-only preview and write authorization | Object revisions, permission decisions, refusal receipts |
| Excessive Agent permissions | Least privilege, role separation, approval and bounded tool interfaces | Authorization scope, operator identity, audit records |
| Ambiguous cross-service activity | Session binding, task references, handoff receipts and server verification | Issuance and acceptance events, association type, evidence gaps |
| Prompt injection and untrusted tool content | Constrained model input and output, bounded actions and deterministic state validation | Rule decisions, model status, fallback records |
| Sensitive data or management-plane exposure | Synthetic business data, private management entry, credential isolation and redacted export | Access grants, evidence-access audit and export records |
| Low-confidence automation indicators | Versioned indicators, behavior sequences, independent evidence and analyst review | Input signals, rule versions, review basis |
| Sensor or hub outages | Durable local queues, validated policy, acknowledgement and recovery verification | Pending records, event IDs, hub confirmation |

</details>

<details>
<summary>Authorization layers, policy rollout and operator roles</summary>

| Technical layer | Responsibility |
| --- | --- |
| Object authorization | Evaluate principal and object scope at preview and write stages, bounding unapproved business effects. |
| Process and network isolation | Separate the hub and sensor runtime boundaries using independent identities, a private management entry and controlled network communication. |
| Bounded Agent interface | Pass tool inputs and model outputs through defined structures and business rules. Control logic owns approval and factual state. |
| Policy rollout | Support node policy revisions, staged changes, application receipts and withdrawal. Check effective policy at runtime. |
| Case response | Review authorized evidence and alerts and record analyst associations, withdrawals and applicable local decoy actions. |

Defense evaluation compares access control, terminal isolation and Agent-specific permission restrictions in independent synthetic branches, measuring actual forbidden effects and normal-task completion.

[Offline policy comparison](docs/defense-lab.md) · [Operator authorization](docs/operator-access.zh-CN.md) · [Node network boundary](deploy/node-egress.md)

</details>

<a id="features"></a>
## What can a deployment simulate?

The [enterprise HTTP catalog](docs/swarm-resources.zh-CN.md) lists **1,057 selectable read-only resources in 91 groups**. Check the assigned revision, application receipt and active listener before counting a resource as live. Business operations also require the relevant state rules and grants.

| Environment | Client activity | State to verify |
| --- | --- | --- |
| [HTTP, virtual SSH and MCP](docs/protocol-chain.zh-CN.md) | Review an export, preview a replica and collect a receipt through MCP | Issuance and redemption at each hop, business revision and separate sessions |
| [Purchasing](docs/world-purchase-ledger.zh-CN.md), [booking](docs/world-booking-ledger.zh-CN.md), [maintenance](docs/world-maintenance-ledger.zh-CN.md), [printing](docs/world-print-ledger.zh-CN.md) and [training](docs/world-training-ledger.zh-CN.md) | Carry out role-specific tasks in local synthetic applications | Object versions, reserved quantities, approvals and terminal states within each ledger |
| [Industrial protocols](docs/industrial-local.zh-CN.md) | Read a shared synthetic production snapshot over local Modbus/TCP and MQTT | Check units, field mappings and byte order. Both protocols expose the same facts without connecting to plant equipment. |
| [Virtual terminal](docs/terminal-replay.zh-CN.md) and [optional isolated guest pool](docs/hivm-pool.zh-CN.md) | Review command-level interaction or run a bounded experiment in a separate supported environment | Distinguish typed input, executed commands and guest leases. An ordinary SSH session does not imply a guest was started. |

### Which actions change business state?

**An example from inventory.** In a scenario with a linked replenishment workflow, dispatching the full shipment leaves the downstream order absent. Signing for delivery creates it. Reopening the page adds no receipts. An investigator can distinguish browsing, accepting delivery and processing the next order. [Replenishment test](internal/bizsim/linked_test.go)

**Synthetic AI services.** [OpenAI-compatible](docs/ai-api-compatibility.zh-CN.md) and [Ollama-compatible](docs/ollama-compatibility.zh-CN.md) endpoints expose model catalogs and chat interactions. Sahara can generate synthetic responses. Listing a model, receiving a complete stream and calling an external provider are separate events.

### Whose model call was it?

- **The visitor** could be a person, a script or an agent. A revised choice is observable. Internal reasoning time cannot be inferred from conversation length.
- **The synthetic service** keeps a [local journal](docs/ai-journal.zh-CN.md) and a [service budget](docs/publicai-budget.zh-CN.md). A call can count against that budget even when its stream breaks.
- **The analyst’s assistant** can contribute to [automated review](docs/automation.zh-CN.md). A suggestion, its acceptance and approval to act are separate decisions. Local rules work without a model.

<details>
<summary>Screenshots of the site and swarm consoles</summary>

| Site overview | Swarm deployment |
| --- | --- |
| [![Overview](docs/showcase/overview-en.png)](docs/showcase/overview-en.png) | [![Swarm](docs/showcase/swarm-en.png)](docs/showcase/swarm-en.png) |

</details>

[Protocol catalog](docs/protocol-catalog.zh-CN.md) · [MCP](docs/mcp.md) · [Scenario compiler](docs/scenario-compiler.md) · [Business simulation](docs/bizsim.zh-CN.md) · [Swarm builder](docs/swarm-console.zh-CN.md)

<a id="investigation"></a>
## Did three sessions belong to one task?

[![Two handoffs in a read-only review](docs/showcase/task-trace-en.svg)](docs/showcase/task-trace-en.svg)

An HTTP reference is redeemed over SSH. SSH then issues a reference redeemed through MCP. Two verified links connect the sessions into a read-only task. If the first issuance record disappears, keep the SSH-to-MCP link and leave the original entry point unknown. Joining everything by a shared address could pull in another visitor.

An [offline comparison](docs/swarm-association.zh-CN.md) ran both methods on the same 26 synthetic cases. Only 24 had known ground truth.

| Method | Correct | False joins | Explicit misses | Unknown |
| --- | ---: | ---: | ---: | ---: |
| Shared-source lookup | 10/24 | 5 | 5 | 4 |
| Task timeline | 18/24 | 0 | 0 | 6 |

**Abstaining has a cost.** In five of the six unresolved cases, the sessions did belong to the same task. Reporting only the 18 correct decisions would hide those unresolved links. [Raw results](docs/swarm-association-results.json)

### Reconstruct what was known at the time

Start at the time of the alert. Switch to the evidence still available today, then temporarily exclude a handoff. Does the original finding still hold? This shows which record the conclusion depends on and why a session label may outlive the event behind it.

Withdrawing a link preserves its review history. With a case signing key configured, another reviewer can verify the scope and integrity of an Ed25519-signed snapshot offline using a trusted public key.

[Cross-protocol workflows](docs/protocol-chain.zh-CN.md) · [Investigation workbench](docs/workflow-workbench.md) · [Cases and signed evidence](docs/investigation-cases.md)

<details>
<summary>Event persistence and source verification</summary>

Sensors normalize events, seal bounded evidence and persist it before delivery. Records distinguish event ID, protocol, node observation time and hub receipt time. Evidence uses per-node Fernet encryption and retains a SHA-256 input digest. The hub verifies registered node identity, evidence integrity and event ownership, and deduplicates events by ID. Task timelines place separate sessions, business actions and receipts in a reviewable investigation context.

Verified task references and validated handoffs support cross-service association. Shared sources, behavioral similarities and temporal proximity are leads for review. Investigation records preserve the source type, event IDs and missing or unverifiable evidence states.

</details>

<a id="defense-validation"></a>
## Testing a defense

**Pick the question first.** Rule reversal tests whether a client changes its selection. Policy replay varies access controls at a fixed checkpoint and counts both forbidden effects and normal-task losses. Exposure studies require independent runs for each arm. Each design has its own denominator.

The separate [normal-task catalog](docs/swarm-evidence.zh-CN.md) defines 200 contracts across eight domains. Of those, 143 expect permission and 57 expect denial. A correct denial can be a successful normal task. These are task definitions. The tables below report actual runs in their respective studies.

<a id="adaptation"></a>
### Rule-reversal experiment

The client selects an eligible item by priority. The next revision keeps the same candidates and values. One group keeps the original selection rule, while the other reverses it. The study records both the first choice after revision and the final result after any corrections.

| Archived client | Observation | Interpretation |
| --- | --- | --- |
| Fixed retry script, HTTP and SSH combined | 14/14 with the same rule, 0/10 after reversal | Repeating the previous answer can pass every unchanged trial. |
| Recomputing script, HTTP and SSH combined | 24/24 across both conditions | Ordinary scripts can adapt. Success alone cannot identify an AI agent. |
| Qwen2.5-1.5B-Instruct, HTTP | 12 reached the list, 7 reached revision, 6 passed the revised task. After reversal, 1/3 passed on the first choice and 2/3 eventually passed. | The overall result was 6/12. Among runs that reached revision it was 6/7. Only three runs saw a reversal. Earlier failures cannot be attributed to it. |

[Raw traces](eval/agent-lab/results/trials.jsonl) · [Study design and groups (Chinese)](eval/agent-lab/README.md). The model aimed for a read-only preview. Dedicated scripts tested submission. The policy comparison below uses a separate fixture.

**Check when the rule changed.** Six of the 12 HTTP model runs exhausted their budget. Five of those stopped on the initial selection. In each of those five runs, the model made the same ranking error on all five attempts. Attributing those 25 choices to reversal would blame a condition the client had yet to see.

<a id="policy-comparison"></a>
### Offline comparison of defensive policies

Each policy runs in a separate SQLite branch with the same starting state and observations. The following results come from rerunning the repository's synthetic release-approval fixture, containing three registered forbidden effects and two normal tasks.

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

### Controlled Agent boundary trials

An independent trial service registers a scenario, runtime adapter, execution and authorization scope. Control and treatment arms use separate executions. Adapters sign observations with Ed25519. The controller verifies the sequential hash chain and returns HMAC-SHA256 acceptance receipts. Sealed reports are authenticated by the audit key. Trusted verification material supports offline inspection of submitted observations, event integrity and paired outcomes.

Evaluation begins with registered normal tasks, permission expectations, observation windows and stopping conditions. Differences in declared synthetic-artifact exposure, actual observations and execution ownership form the paired record. Incomplete, refused, missing and unknown results remain part of the evidence. Paired reports support verification of submitted observations and outcomes within their declared scope.

[Agent boundary trials](docs/agent-boundary-trials.md) · [Trial protocol](docs/trial-protocol-v1.md)

<details>
<summary>Archived behavior studies and alert counts</summary>

| Experiment | Observation | Research scope |
| --- | --- | --- |
| Early HTTP and SSH task comparison | 120 sessions, including 24 local-model runs, 72 conventional controls and 24 explicit denial tests | Bounded tasks, specified models and scripts, synthetic business state |
| High-severity alerts in the same study | 0 of 96 normal or read-only task runs and 24 of 24 explicit denial tests produced high-severity alerts | These runs used an earlier ruleset. |
| Cross-protocol handoff comparison | Conventional rule-following scripts completed each of the two controlled handoff paths in 4 / 4 runs on the newer build | Handoff and receipt verification. Model runs are reported separately. |

Counts belong to their respective historical experiments. Scripted completion of a cross-protocol task demonstrates that the handoff alone cannot establish AI identity. Representative benign traffic, field defense effectiveness and confidence intervals require independent study.

[Task experiment data](eval/agent-lab/README.md) · [Cross-protocol results (Chinese)](eval/protocol-chain/RESULTS.zh-CN.md) · [Evaluation methods](eval/README.md)

</details>

## What survives an outage, retry or restore?

**[Sensor outage](docs/managed-outage-acceptance.zh-CN.md)**　Persist pending events locally, retry on recovery and deduplicate by event identity at the hub. Heartbeats show liveness. Check individual receipts, rejections and sequence gaps for delivery.

**[Site restore](docs/recovery-operations.md)**　Reconcile the site ledger, event ownership and current grants. An empty queue cannot establish that previously acknowledged events made it into the restored copy.

**[Downstream delivery](docs/siem-delivery.zh-CN.md)**　Record export, dispatch and receiver processing separately for [stage reconciliation](docs/receiver-reconcile.zh-CN.md). Count unique tickets separately from retries. A closed ticket can also represent a failed response.

**[Retention and quarantine](docs/quarantine.zh-CN.md)**　Limit access by evidence type and retain the audit history of decisions. A preservation obligation does not grant permission to read the original material.

[![Delivery, rollout and recovery checkpoints](docs/showcase/operations-map-en.svg)](docs/showcase/operations-map-en.svg)

[Storage operations](docs/storage-operations.zh-CN.md) · [Recovery operations](docs/recovery-operations.md) · [SIEM export](docs/siem-export.md)

<a id="design"></a>
## Architecture

[![Site and policy lab architecture](docs/showcase/site-map-en.svg)](docs/showcase/site-map-en.svg)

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

<details>
<summary>Agent defense architecture and approvals</summary>

[Full-size Agent defense SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/agent-defense-en.svg) · [Independent defense review](docs/defense-review.md)

1. **Define the boundary.** Register normal business tasks, object grants, Agent tool scope and operations requiring approval.
2. **Prepare synthetic services.** Place fictional assets and reproducible state rules on authorized, isolated nodes.
3. **Observe and review.** Examine task stages, authorization decisions, handoff evidence and retained observations.
4. **Investigate and decide.** Review cases, replay evidence and assess possible containment with authorized staff.
5. **Compare defenses.** Evaluate candidate permission controls against identical task inputs, measuring prevented forbidden effects and lost normal tasks.
6. **Apply and verify.** Publish approved site policy changes, inspect node application receipts and health, and verify rollback conditions.

Local honeypot policy, offline defense trials and controls on real business systems have independent acceptance scopes. Actual enterprise network or terminal containment requires site-specific verification. [Defense lab](docs/defense-lab.md) · [Production acceptance](docs/production-acceptance.md)

</details>

<details>
<summary>Runtime states and recovery conditions</summary>

| State machine | Principal stages |
| --- | --- |
| Policy freshness | A node uses a live or valid cached policy. After a pause, it verifies a hub refresh before resuming. |
| Observation durability | Capture, local persistence, exchange, hub commit and valid acknowledgement. Retained records survive temporary failure. |
| Swarm rollout | Draft, review, desired revision, node application receipt and health. |
| Site recovery | Ready, writes suspended, verified restore, reconciliation and resumed delivery. |
| Trial ledger | Open admission, sealed verification or abort. |

Heartbeat reflects node health and policy synchronization. Valid hub acknowledgement confirms delivery of an individual event. Unconfirmed records remain in the outbox for reconciliation with the restored site ledger and source sequence.

[Full-size SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/runtime-en.svg) · [Recovery operations](docs/recovery-operations.md) · [Workflow workbench](docs/workflow-workbench.md)

</details>

## Reproducibility and quality checks

```bash
go test ./eval/agent-lab -count=1
go test ./...
python scripts/check_guides.py
```

- **Agent boundary trials and signature verification**　[Trial operations](docs/trial-operations.md)
- **Frozen policy inputs and defense replay**　[Defense lab](docs/defense-lab.md)
- **Independent investigation and historical evidence recomputation**　[History replay](docs/history-replay.md)
- **Enterprise experimental results and acceptance scope**　[Lab results](docs/enterprise-lab/latest-results.zh-CN.md) · [Production acceptance](docs/production-acceptance.md)

<a id="deploy"></a>
## Deployment and documentation

This guide covers **Sahara 3.1.0** with database schema **23**.

Build the Go CLI with `go build ./cmd/sahara`. Published binaries, source archives and release metadata are available in [Releases](https://github.com/Coff0xc/sahara/releases).

- **Local isolated lab**　Disposable site, synthetic data and loopback protocol validation for research, teaching and functional review.
- **Standalone site**　Dedicated host and private management entry with site database and independent credentials.
- **Split hub and nodes**　Authenticated TLS ingress, independent state volumes and minimal network grants. Verify node admission and role isolation separately.

- [Operations reference](docs/operations-reference.md) · [Deployment](deploy/standalone.md) · [CLI](docs/cli.md)
- [Documentation index](docs/README.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md)

Review [legal](LEGAL.md) and [security](SECURITY.md) guidance before deployment. Use only authorized environments and synthetic data in shared research artifacts. Site-specific isolation, capacity, retention, recovery objectives and cutover approval remain deployment acceptance criteria.

## License and citation

AGPL-3.0. See [LICENSE](LICENSE), [NOTICE](NOTICE) and [CITATION.cff](CITATION.cff).
