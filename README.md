[![Sahara · Distributed honeypots](docs/showcase/sahara-cover-en.svg)](docs/showcase/sahara-cover-en.svg)

<p align="center">
  <a href="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml"><img src="https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Coff0xc/sahara/releases"><img src="https://img.shields.io/github/v/release/Coff0xc/sahara" alt="Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-334155" alt="AGPL-3.0"></a>
  <br><strong>English</strong> · <a href="README_ZH.md">简体中文</a>
</p>

<p align="center"><a href="#demo">Watch the demo</a> · <a href="#overview">Features</a> · <a href="#poc">Try it locally</a> · <a href="#agent-defense">Can you tell it’s AI?</a> · <a href="#policy-comparison">Compare defenses</a> · <a href="#deploy">Deploy</a></p>

**Sahara lets you run a fictional company’s computer systems and watch what hackers, automated scanners and AI tools do when they find them.**

Visitors can open reports, look up orders and even preview a database restore. From a separate dashboard, you can follow their actions and see which requests were allowed or blocked. Security teams call a system built to attract and observe this kind of activity a **honeypot**. Sahara is open source and runs on your own hardware.

### Someone tried to restore a database. How close did they get?

A log entry says “restore failed.” Did the visitor struggle to find a backup, or did they have a working plan and lack permission to run it?

In [one experiment](docs/agent-honeypot-review.zh-CN.md), researchers used scripts to simulate six visits.

> **5** visits reached the instructions. **4** picked the right backup. **3** produced a valid preview. **2** submitted a valid restore plan. **Both requests were denied.**

Those last two visitors made it all the way to the permission check. The team could see exactly where they stopped without putting a real company database at risk.

<a id="overview"></a>
## What can you do with Sahara?

A visitor finds a backup and previews a restore. **Can they actually change the data?** That depends on where the request goes and what the visitor is allowed to do when they submit it.

[![The gateway diverts a visit to a simulated company. A backup search, preview and restore request leave records that investigators connect into a timeline for offline policy comparison.](docs/showcase/capability-flow-en.svg)](docs/showcase/capability-flow-en.svg)

**Follow the solid arrows for actions and the dotted arrows for evidence.** The gateway decides where the request goes. In the simulated company, the service lists backups and checks permission again at submission. Investigators follow the records on the right. A client calling itself ARTEX gives them a lead. To confirm a denial, they need the receipt for that particular restore request.

[Enlarge diagram](docs/showcase/capability-flow-en.svg) · [66-topic index](docs/showcase/capability-atlas-en.svg) · [331 technical notes](docs/capability-guide.md) · [ARTEX example](docs/capability-guide.md#agent)

[Did the visitor adapt?](#adaptation) · [How do three visits fit together?](#investigation) · [Which policy kept normal work running?](#policy-comparison)

<a id="demo"></a>
<a id="demonstration"></a>
## Watch an investigation

<a href="https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4"><img src="docs/showcase/investigation-en.gif" width="100%" alt="Local Sahara Agent defense workflow, permission denial, behavior review, evidence replay, policy comparison and signoff"></a>

**[Watch the full 1 min 44 sec video](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/sahara-tour.mp4)** · [View the approval record](docs/showcase/approval-en.png)

Follow an alert back to the actions that triggered it. Then watch the team use a separate case to compare four ways of restricting access and check whether people can still do their jobs.

<details>
<summary>See the screenshots and results from the video</summary>

| Evidence replay | Defensive policy comparison |
| --- | --- |
| <a href="docs/showcase/replay-en.png"><img src="docs/showcase/replay-en.png" width="400" alt="Permission-risk evidence replay"></a> | <a href="docs/showcase/defense-en.png"><img src="docs/showcase/defense-en.png" width="400" alt="Defensive policy comparison results"></a> |

The video uses 19 routine tasks. Checking permissions for each item let all 19 finish, and all 30 permission checks matched expectations. The smaller example below has two routine tasks so you can follow each one.

[Protocol workflow lab](eval/agent-lab/README.md) · [Defense regression API verification](internal/control/defense_regressions_test.go) · [Synthetic case source](internal/control/defense_regressions_source_test.go)

</details>

<a id="poc"></a>
## Try it on your computer

The demo creates eight simulated visits. You can explore them without connecting a company network, paying for an AI service or waiting for visitors. Prefer to keep reading? [See what the visitors can do](#features).

You’ll need Git, a browser and [the Go version listed here](go.mod). Open a terminal on a test computer you control. These commands download Sahara, open the project folder and start the demo.

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go run ./eval/agent-lab -workbench
```

1. **Sign in.** Open the address next to `Workbench` in your browser. Open the file named next to `Token file` in a text editor and paste the temporary token into the sign-in page.
2. **Pick an alert.** In **Overview**, open a denied action. The activity recorded during one connection is called a *session*.
3. **Look back one step.** In **Task timeline**, check whether the visitor obtained a preview before submitting the request. In **Investigation replay**, compare what was known at the time of the alert with what became visible later.

The demo stops after 15 minutes. Press `Ctrl+C` in the terminal to stop it earlier. This [local demo](eval/agent-lab/README.md) uses a website and a simulated command line. The database restore experiment above runs separately.

<a id="features"></a>
## What can visitors actually do?

Consider a shipment to a store. The warehouse marks it as dispatched. If a visitor checks the replenishment page now, there’s no new order. When the store signs for the delivery, an order appears. Reloading the page ten times won’t create ten more orders. [See the test for this workflow](internal/bizsim/linked_test.go)

Sahara also simulates purchasing, equipment maintenance and hotel bookings. This gives researchers a way to see whether visitors use information from one step to decide what to do next.

<details>
<summary>Explore the service catalog, industrial devices and AI simulations</summary>

The [web catalog](docs/swarm-resources.zh-CN.md) lists 1,057 read-only resources in 91 groups. A listing lets a visitor inspect data. Changing it requires a supported business operation and permission.

| Environment | Client activity | State to verify |
| --- | --- | --- |
| [HTTP, virtual SSH and MCP](docs/protocol-chain.zh-CN.md) | Review an export, preview a replica and collect a receipt through MCP | Issuance and redemption at each hop, business revision and separate sessions |
| [Purchasing](docs/world-purchase-ledger.zh-CN.md), [booking](docs/world-booking-ledger.zh-CN.md), [maintenance](docs/world-maintenance-ledger.zh-CN.md), [printing](docs/world-print-ledger.zh-CN.md) and [training](docs/world-training-ledger.zh-CN.md) | Carry out role-specific tasks in local synthetic applications | Object versions, reserved quantities, approvals and terminal states within each ledger |
| [Industrial protocols](docs/industrial-local.zh-CN.md) | Read a shared synthetic production snapshot over local Modbus/TCP and MQTT | Check units, field mappings and byte order. Both protocols expose the same facts without connecting to plant equipment. |
| [Virtual terminal](docs/terminal-replay.zh-CN.md) and [optional isolated guest pool](docs/hivm-pool.zh-CN.md) | Review command-level interaction or run a bounded experiment in a separate supported environment | Distinguish typed input, executed commands and guest leases. An ordinary SSH session does not imply a guest was started. |

**Synthetic AI services.** [OpenAI-compatible](docs/ai-api-compatibility.zh-CN.md) and [Ollama-compatible](docs/ollama-compatibility.zh-CN.md) endpoints expose model catalogs and chat interactions. Sahara can generate synthetic responses. Listing a model, receiving a complete stream and calling an external provider are separate events.

- **The visitor** could be a person, a script or an agent. A revised choice is observable. Internal reasoning time cannot be inferred from conversation length.
- **The synthetic service** keeps a [local journal](docs/ai-journal.zh-CN.md) and a [service budget](docs/publicai-budget.zh-CN.md). A call can count against that budget even when its stream breaks.
- **The analyst’s assistant** can contribute to [automated review](docs/automation.zh-CN.md). A suggestion, its acceptance and approval to act are separate decisions. Local rules work without a model.

[Protocol catalog](docs/protocol-catalog.zh-CN.md) · [MCP](docs/mcp.md) · [Scenario compiler](docs/scenario-compiler.md) · [Business simulation](docs/bizsim.zh-CN.md) · [Swarm builder](docs/swarm-console.zh-CN.md)

</details>

<details>
<summary>Screenshots of the site and swarm consoles</summary>

| Site overview | Swarm deployment |
| --- | --- |
| [![Overview](docs/showcase/overview-en.png)](docs/showcase/overview-en.png) | [![Swarm](docs/showcase/swarm-en.png)](docs/showcase/swarm-en.png) |

</details>

<a id="agent-defense"></a>
## Can Sahara tell whether a visitor is using AI?

**A name alone won’t tell you.** Some AI tools can choose files, call other software and submit requests on their own. These programs are often called *AI agents*. A script following fixed instructions can perform many of the same actions.

Suppose a request carries the name ARTEX. Software can supply its own name, much like a caller introducing themselves over the phone. Sahara flags the request for review. The name alone won’t get the visitor blocked.

[![Identify a tool signal, trace actions, check permissions and explain the stop](docs/showcase/agent-paths-en.svg)](docs/showcase/agent-paths-en.svg)

[Compare two experiments to see which actions were actually denied](docs/capability-guide.md#agent)

### Did the visitor notice the instructions changed?

Imagine two available backups, 27 MB and 75 MB. The visitor is asked to pick the smaller one and chooses 27 MB. Next time the files stay the same, but the instructions say to pick the larger one.

- Picking 27 MB again is consistent with repeating the previous answer.
- Switching to 75 MB follows the new instruction. **A simple script can do that too.**

<a id="adaptation"></a>
### How different programs handled the change

The [study](eval/agent-lab/README.md) also included tasks where the instruction stayed the same. That gives you a way to see when repeating an answer works.

| Who made the choice? | Same instruction | Reversed instruction |
| --- | --- | --- |
| Script that reused its answer | 14 of 14 correct | 0 of 10 correct |
| Script that recalculated | 13 of 13 correct | 11 of 11 correct |
| Qwen model, web tasks only | 4 of 4 correct | 1 of 3 correct on the first try, 2 of 3 after retries |

Only seven of the model’s twelve web runs reached the second round. The other five ran out of attempts in round one. A change the model never saw cannot explain those five failures.

<details>
<summary>Technical notes on tool signals, unfamiliar behavior and the experiment</summary>

HTTP is the protocol used for web requests. Sahara checks those requests against public markers for 26 tool families, including ARTEX, HexStrike and CyberStrikeAI.

**Count an event once.** A single HTTP request can carry an ARTEX declaration, a recognizable header name and a public probe marker. Analysts can inspect all three clues. Model review receives one tool reference. A match alone never raises the score, blocks a client or changes the response.

**Trace public reports to their publishers.** [Source review](internal/agentmark/consensus.go) treats two files from one publisher as a single source. Conflicting family assignments stay open for review. An older finding can still be traced to a retired rule.

**Look for use of prior information.** The hub checks what it issued in the session against later actions and receipts. Once a follow-up is verified, routine reads do not keep adding to the count.

**Look beyond known names.** [Sequence mining](internal/agentmark/miner.go) examines 3–5 consecutive actions without framework names or previous verdicts. Three anonymous sources establish a candidate pattern. A fourth must reproduce it later. Repeated visits from one source count once, and several sources can still belong to one automation system.

**Can a label teach the system to recognize itself?** A [regression test](internal/agentmark/miner_test.go) adds ARTEX and derived behavior labels to the observations. The pattern IDs stay the same. This checks for label leakage in that fixture. If required original events expire, dependent findings across sessions must be reconsidered.

[Marker sources (Chinese)](docs/agent-markers.zh-CN.md) · [Behavior checks](internal/agentmark/behavior.go) · [Sequence replay tests](internal/agentmark/miner_test.go) · [Protocol handoffs (Chinese)](docs/protocol-chain.zh-CN.md) · [Capability review (Chinese)](docs/agent-capability-assessment.zh-CN.md)

The script rows combine web and remote terminal tasks. The Qwen2.5-1.5B-Instruct row covers web tasks only. Clients received different problems, so the table is unsuitable for ranking models.

[Raw traces](eval/agent-lab/results/trials.jsonl) · [Study design and groups (Chinese)](eval/agent-lab/README.md). The model aimed for a read-only preview. Dedicated scripts tested submission. The policy comparison below uses a separate fixture.

**Check when the rule changed.** Six of the 12 HTTP model runs exhausted their budget. Five of those stopped on the initial selection. In each of those five runs, the model made the same ranking error on all five attempts. Attributing those 25 choices to reversal would blame a condition the client had yet to see.

</details>

<a id="investigation"></a>
## How can you follow one task across three services?

Think of filling out an application online, giving the reference number to a clerk and getting a pickup code for the finished document. Three desks can keep separate records. The numbers tell you which records go together.

Here’s how a visitor checks a copy of a file in Sahara.

1. **On the website (HTTP)** the visitor previews an export and receives a reference number.
2. **In a remote terminal (SSH)** the visitor uses that number to continue. The service verifies it, lets the visitor check the copy and issues a second reference.
3. **Through a tool interface (MCP)** a program uses the second reference to collect a receipt confirming the review. MCP is a standard way for AI applications to call other software.

[![Two handoffs in a read-only review](docs/showcase/task-trace-en.svg)](docs/showcase/task-trace-en.svg)

If the record of the first number being issued goes missing, you can still connect the last two steps. The original entry point remains unknown. Matching by internet address alone could mix up two people who share an office network.

<details>
<summary>Compare matching by source with following a task</summary>

An [offline comparison](docs/swarm-association.zh-CN.md) ran both methods on the same 26 synthetic cases. Only 24 had known ground truth.

| Method | Correct | False joins | Explicit misses | Unknown |
| --- | ---: | ---: | ---: | ---: |
| Shared-source lookup | 10/24 | 5 | 5 | 4 |
| Task timeline | 18/24 | 0 | 0 | 6 |

**Abstaining has a cost.** In five of the six unresolved cases, the sessions did belong to the same task. Reporting only the 18 correct decisions would hide those unresolved links. [Raw results](docs/swarm-association-results.json)

Start at the time of the alert. Switch to the evidence still available today, then temporarily exclude a handoff. Does the original finding still hold? This shows which record the conclusion depends on and why a session label may outlive the event behind it.

Withdrawing a link preserves its review history. With a case signing key configured, another reviewer can verify the scope and integrity of an Ed25519-signed snapshot offline using a trusted public key.

[Cross-protocol workflows](docs/protocol-chain.zh-CN.md) · [Investigation workbench](docs/workflow-workbench.md) · [Cases and signed evidence](docs/investigation-cases.md)

</details>

<details>
<summary>Event persistence and source verification</summary>

Sensors normalize events, seal bounded evidence and persist it before delivery. Records distinguish event ID, protocol, node observation time and hub receipt time. Evidence uses per-node Fernet encryption and retains a SHA-256 input digest. The hub verifies registered node identity, evidence integrity and event ownership, and deduplicates events by ID. Task timelines place separate sessions, business actions and receipts in a reviewable investigation context.

Verified task references and validated handoffs support cross-service association. Shared sources, behavioral similarities and temporal proximity are leads for review. Investigation records preserve the source type, event IDs and missing or unverifiable evidence states.

</details>

<a id="boundaries"></a>
## Did the system stop the visitor?

Suppose the last entry says “success.” The website may have started sending a page just before the connection dropped. The visitor might never have received the list of backups. Or the software recording visits may have gone offline, with more events waiting to be sent.

To establish that a permission check stopped a change, look for three things.

- **The request.** Which backup did the visitor ask to restore?
- **The decision.** Did the service deny that specific request, and why?
- **The result.** Compare the versions before and after the request. Did anything change?

An administrator can also withdraw permission after the visitor opens a list. The list may still be on screen and the connection may still be open when the next preview is denied. The timing of the withdrawal matters.

<details>
<summary>Troubleshooting delivery, missing records and denials</summary>

| Last visible event | Check next | What the evidence supports |
| --- | --- | --- |
| A visit with no work order | Sampling, actual presentation and whether the request was a bodyless HEAD | Exclude unexposed tasks when estimating abandonment. |
| HTTP 200 followed by silence | Local write completion, client receipt, sensor backlog and sequence gaps | A status code cannot establish that the client received the information it needed. |
| An earlier listing is still visible in SSH but preview fails | Work order, revision, handoff grant and withdrawal time | A revoked grant can prevent the next action while the previous listing remains valid history. |
| Submission denied after a correct preview | Submission, decision, denial receipt and object revisions before and after | Verify the attempted change and its outcome. Count dependent steps that never ran separately. |

When configuring the [gateway](internal/gateway/decider.go), distinguish sending a copy to the honeypot from redirecting traffic to it. With a copy, the original service can still receive the request. Check the actual destination before concluding that access was prevented.

</details>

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

<a id="defense-validation"></a>

<a id="policy-comparison"></a>
## Can you block an unauthorized change without disrupting work?

A company is about to release new software. The operator on duty can check its status but cannot move the release forward without approval. An AI assistant also has access to the system.

Isolating the operator’s terminal would stop the operator from making changes. Would it also prevent a routine inspection? Could the assistant still make the change? Sahara runs four copies of the [same release scenario](eval/defense-lab/approval-controls.json) so each policy starts with the same records.

Read the two columns in opposite directions. **Fewer unauthorized actions and more completed tasks are better.** The two routine tasks are a nightly backup check and a release inspection.

| Policy | Unauthorized actions that occurred (out of 3) | Routine tasks completed (out of 2) |
| --- | ---: | ---: |
| Keep the original permissions | 3 | 2 |
| Isolate the operator’s terminal | 1 | 1 |
| Restrict only the AI assistant | 2 | 2 |
| Check permission to edit each record | **0** | **2** |

Checking each record worked best in this example. Neither the operator nor the assistant could advance the release, and the operator could still inspect it.

**Why doesn’t the last row mean three requests were denied?** One action depended on a previous change succeeding. When the service denied that change, the later action never ran. Sahara counts a denial separately from a step that was never reached.

<details>
<summary>Run this comparison yourself</summary>

Run this in the project folder. Each policy gets its own SQLite database copy. The command checks that the last policy prevented every unauthorized action while preserving both routine tasks.

```bash
go run ./cmd/sahara defense-lab compare \
  --input eval/defense-lab/approval-controls.json \
  --history eval/defense-lab/approval-history.json \
  --require access-control
```

[Experiment rules and historical replay](docs/defense-lab.md) · [Frozen synthetic input](eval/defense-lab/approval-controls.json)

</details>

<details>
<summary>How to test whether a clue changed what a visitor did</summary>

Run the task twice under comparable conditions. Only one group gets the clue. Define success, prohibited actions and the observation period in advance. Check who actually saw the clue and who used it. Keep missed exposure, voluntary stops and denials separate.

The separate [normal-task catalog](docs/swarm-evidence.zh-CN.md) defines 200 contracts across eight domains. Of those, 143 expect permission and 57 expect denial. A correct denial can be a successful normal task. These are task definitions. The tables below report actual runs in their respective studies.

[Agent boundary trials](docs/agent-boundary-trials.md) · [Trial protocol](docs/trial-protocol-v1.md)

</details>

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

<a id="design"></a>
## How do you know whether all the records arrived?

Each machine can run a small program called a **sensor**. Think of a till in a shop. Each till saves its own records and sends them to a central system. Sahara calls that central system the **hub**. You can review all the visits in one dashboard.

If a shop loses its connection, the sensor sends outstanding records when it reconnects. The hub checks each record’s ID so a retry won’t count twice. A regular “I’m here” message from a sensor is called a **heartbeat**. Knowing the till is online doesn’t tell you whether yesterday’s last transaction arrived.

[![Site and policy lab architecture](docs/showcase/site-map-en.svg)](docs/showcase/site-map-en.svg)

<details>
<summary>Architecture, source packages and sensor limits</summary>

| Domain | Components and responsibilities | Principal source packages |
| --- | --- | --- |
| Ingress and collection | Protocol listeners, virtual execution, evidence sealing and durable delivery | `sensor`, `terminal`, `delivery` |
| Scenario and orchestration | Synthetic worlds, task state, scenario revisions and swarm placement | `scenario`, `simflow`, `bizsim`, `swarm` |
| Site control plane | Admission, identity, policy, state transitions and event ledger | `control`, `engine`, `nodes`, `store` |
| Investigation and operations | Behavior leads, task timelines, cases, auditing and export | `agentmark`, `investigation`, `casework`, `siemexport` |
| Independent experiment plane | Agent boundary trials, policy comparison and evaluation ledger | `trial`, `defenselab`, `defensereview`, `study` |
| Lifecycle and recovery | Role management, supervision, backup, archive and restore | `app`, `backup`, `restore`, `storage` |

A hub accepts up to 20 registered nodes by default, configurable to 64. The number of nodes you can register says little about how much traffic they can handle. Measure that on the intended hardware.

[Full-size SVG](https://github.com/Coff0xc/sahara/raw/refs/heads/main/docs/showcase/architecture-en.svg) · [Architecture reference](docs/architecture.md) · [Management API](docs/management-api.md) · [Configuration](docs/configuration.md)

</details>

<details>
<summary>Delivery retries, recovery and external tickets</summary>

**[Sensor outage](docs/managed-outage-acceptance.zh-CN.md)**　Persist pending events locally, retry on recovery and deduplicate by event identity at the hub. Heartbeats show liveness. Check individual receipts, rejections and sequence gaps for delivery.

**[Site restore](docs/recovery-operations.md)**　Reconcile the site ledger, event ownership and current grants. An empty queue cannot establish that previously acknowledged events made it into the restored copy.

**[Downstream delivery](docs/siem-delivery.zh-CN.md)**　Record export, dispatch and receiver processing separately for [stage reconciliation](docs/receiver-reconcile.zh-CN.md). Count unique tickets separately from retries. A closed ticket can also represent a failed response.

**[Retention and quarantine](docs/quarantine.zh-CN.md)**　Limit access by evidence type and retain the audit history of decisions. A preservation obligation does not grant permission to read the original material.

[![Delivery, rollout and recovery checkpoints](docs/showcase/operations-map-en.svg)](docs/showcase/operations-map-en.svg)

[Storage operations](docs/storage-operations.zh-CN.md) · [Recovery operations](docs/recovery-operations.md) · [SIEM export](docs/siem-export.md)

</details>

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

<a id="deploy"></a>
## Ready to install Sahara?

Start with the [local demo](#poc). For a longer run, use a dedicated machine and keep the dashboard on a private network. Use fictional data and deploy only in environments you own or have permission to test.

This guide covers **Sahara 3.1.0** with database schema **23**.

Build the Go CLI with `go build ./cmd/sahara`. Published binaries, source archives and release metadata are available in [Releases](https://github.com/Coff0xc/sahara/releases).

- [Operations reference](docs/operations-reference.md) · [Deployment](deploy/standalone.md) · [CLI](docs/cli.md)
- [Documentation index](docs/README.md) · [Changelog](CHANGELOG.md) · [Contributing](CONTRIBUTING.md)

<details>
<summary>Deployment options and checks before going live</summary>

- **Local isolated lab**　Disposable site, synthetic data and loopback protocol validation for research, teaching and functional review.
- **Standalone site**　Dedicated host and private management entry with site database and independent credentials.
- **Split hub and nodes**　Authenticated TLS ingress, independent state volumes and minimal network grants. Verify node admission and role isolation separately.

Review [legal](LEGAL.md) and [security](SECURITY.md) guidance before deployment. Use only authorized environments and synthetic data in shared research artifacts. Site-specific isolation, capacity, retention, recovery objectives and cutover approval remain deployment acceptance criteria.

</details>

<details>
<summary>Tests and experiment references for developers</summary>

```bash
go test ./eval/agent-lab -count=1
go test ./...
python scripts/check_guides.py
```

- **Agent boundary trials and signature verification**　[Trial operations](docs/trial-operations.md)
- **Frozen policy inputs and defense replay**　[Defense lab](docs/defense-lab.md)
- **Independent investigation and historical evidence recomputation**　[History replay](docs/history-replay.md)
- **Enterprise experimental results and acceptance scope**　[Lab results](docs/enterprise-lab/latest-results.zh-CN.md) · [Production acceptance](docs/production-acceptance.md)

</details>

## License and citation

AGPL-3.0. See [LICENSE](LICENSE), [NOTICE](NOTICE) and [CITATION.cff](CITATION.cff).
