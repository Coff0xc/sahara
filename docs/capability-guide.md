# Sahara field guide

[README](../README.md) · [简体中文](capability-guide.zh-CN.md) · [Open the full map](showcase/capability-atlas-en.svg)

Each two-digit number on the map identifies a topic below. For example, **10** investigates why a visitor stopped. **10.05** checks whether the visitor even saw the new instructions before running out of attempts.

The project review covers 66 topics and 331 notes on implementation, past experiments, trade-offs and acceptance checks. These counts include research findings as well as features. Links give a starting point for each topic. Historical measurements apply to the original build, sample and configuration.

<a id="index"></a>

## Find a question

| Topics | Question | Notes |
| --- | --- | ---: |
| 01–06 | [Does an ARTEX label identify the operator?](#g01) | 74 |
| 07–12 | [What was blocked, and what never ran?](#g02) | 38 |
| 13–18 | [Does seeing a tool grant permission to use it?](#g03) | 27 |
| 19–24 | [Will two services show the same order?](#g04) | 16 |
| 25–30 | [Do three connections belong to one task?](#g05) | 26 |
| 31–36 | [Can staff still work after a new restriction?](#g06) | 16 |
| 37–42 | [Can a script do it too? Will the result repeat?](#g07) | 18 |
| 43–48 | [Which records are missing after an outage?](#g08) | 24 |
| 49–53 | [Did a longer visit get any further?](#g09) | 46 |
| 54–58 | [What changes when a shipment arrives?](#g10) | 19 |
| 59–62 | [Is the original approver still authorized?](#g11) | 15 |
| 63–66 | [Did a running server apply the update?](#g12) | 12 |

<a id="agent"></a>

## How far did a visitor carrying an ARTEX label get?

Imagine a visitor who lists backups, previews a restore and then goes quiet. Four questions help explain what happened.

![Follow the evidence from a tool label to an access decision](showcase/agent-paths-en.svg)

1. **Who supplied the name?** A client can call itself ARTEX repeatedly. Look for independent corroboration and examine behavior separately. [01–06](#g01)
2. **Did the visitor adapt?** Change the rule from smallest to largest backup. Check delivery before scoring the next choice. A script that sorts again can get this right too. [07–10](#g02)
3. **Which data could it reach?** Mirroring can leave the original request on its way to production. Verify the route, the records available to search, permission to submit after preview and the grant in force at submission. [11–12](#g02) · [13–15](#g03)
4. **What actually stopped?** Match the submission and denial receipt to the same record and compare its versions. Check which later steps could still run and whether legitimate users could finish. [25–27](#g05) · [31–34](#g06) · [49–51](#g09)

**Two experiments illustrate the distinction.** In [six scripted visits](agent-honeypot-review.zh-CN.md), three previews succeeded and both valid submissions were denied. In a separate set of [12 Qwen HTTP runs](../eval/agent-lab/results/trials.jsonl), six exhausted their allowance, five before the instructions changed. The first study recorded denials. The second shows why the stopping stage matters. Neither measures the block rate for live ARTEX traffic.

<a id="g01"></a>

## 01–06 · Identify tool signals

Does an ARTEX label identify the operator? [Index](#index)

### 01 · Three ways to spot ARTEX markers

Explore [markers.go](../internal/agentmark/markers.go) · [markers_test.go](../internal/agentmark/markers_test.go)

**01.01** Group ARTEX and its validator name as one client claim. Repeating the name adds no independent witness.

**01.02** Check for a recognized header name without retaining its value. Two matching headers still make one channel.

**01.03** Read only eligible query or form fields. Return a known marker code rather than copying arbitrary input.

**01.04** Apply privacy filters before inspection. The detector cannot recover login content excluded at intake.

**01.05** Reserve separate capacity for three HTTP marker channels so the seven ordinary signal slots remain available.

**01.06** Load one complete ruleset per request. Built-in matches take precedence and extensions fill empty channels.

**01.07** One synthetic observation appears in search, manual review, automation and the assistant. This checks consistency across views.

**01.08** Keep the original channels when combining summaries. Match event ID, position and time before merging.

**01.09** An advisory can require all signals on one event and protocol. A session summary may combine separate events.

**01.10** A six-row fixture needed a second refresh. The first pass queued four items, ran two at a time and cached failures separately.

**01.11** Evaluation proposal: count eligible observations per channel before estimating misses. Unobserved traffic has no verdict.

**01.12** ARTEX is a tool signal here. ArtexPot is a separate project with a different endpoint. Its results cannot serve as Sahara measurements.

**01.13** Three clues from one request produce one observation for review. Preserve the clues so the decision can be checked.

**01.14** The marker library and its integration with deployed sensors landed separately. A rule in source does not establish active collection.

**01.15** A marker alone does not raise the score, change the response or block access. Check the actual policy decision.

### 02 · Separate claims from evidence

Explore [agent-markers.zh-CN.md](agent-markers.zh-CN.md) · [triage.js](../internal/control/web/triage.js)

**02.01** Check name boundaries and keep searching after a partial match. A substring inside another name is insufficient.

**02.02** Three repeated ARTEX declarations from one source collapse into a single low-confidence claim.

**02.03** Several plausible families remain ambiguous. Record conflict only when each side makes a different, unambiguous assignment.

**02.04** One event yields one tool reference for model review. Keep raw identifiers, exact intervals and tool names out of the request and restore references locally.

**02.05** One observation can support two explanations, including reuse and independent activity. Count its source only once.

**02.06** Search tool families and actions separately. In one sparse search the first 512 rows had no hit and the next page did.

**02.07** A session label can outlive its source event. Recompute current technique mappings from retained rows.

**02.08** A generic agent signal on an unfamiliar terminal action does not by itself justify an ATT&CK technique assignment.

**02.09** The base index covers 26 families. There is no corresponding live detection study of all 26.

### 03 · Verify rule sources and revisions

Explore [library.go](../internal/agentmark/library.go) · [consensus.go](../internal/agentmark/consensus.go)

**03.01** Check format, version and dates. Report empty input separately from a successful read with no eligible candidates.

**03.02** Group republications by ownership, origin, content and cross-references. Require a trusted source, while recognizing that real-world independence remains uncertain.

**03.03** Withhold a disputed assignment. Keep the confirmed name and count pending items even when the detail list stops at 128.

**03.04** Pin the repository revision before selecting files. An incomplete listing, invalid input and an empty set have distinct meanings.

**03.05** Recheck the sources supporting existing findings first. Missing essential evidence blocks publication, unlike a missing optional candidate.

**03.06** Reuse successful same-day downloads only when revision and settings match. Recheck on a new day to enforce date limits.

**03.07** An unchanged body can refresh metadata without displacing the rollback version. Persist and audit changes before publication.

**03.08** Retain up to 2,048 distinct historical codes for eligible late events. Looking up an old code does not reinstall its rule.

**03.09** An explicitly empty update can remove the extension. A malformed nonempty update leaves the last valid program in place.

**03.10** A clear model veto holds back that candidate. Invalid output preserves the existing version. A concurrent configuration change supersedes the refresh.

**03.11** Rollback also turns off automatic refresh so delayed work cannot undo an operator’s choice.

**03.12** Prioritize required sources among up to eight candidates, with at most three active. Incomplete required checks prevent a partial publication.

**03.13** Check the configuration version again at publication. Serialization alone cannot guarantee that the settings stayed current.

### 04 · Rebuild choices, previews and attempts

Explore [behavior.go](../internal/agentmark/behavior.go) · [behavior_test.go](../internal/engine/behavior_test.go)

**04.01** Check up to 31 preceding observations when a final event could complete a pattern. Unrelated events are allowed but missing sequence numbers invalidate the proof.

**04.02** Compare the initial answer, revised instruction and next choice. A corrected answer counts differently from a correct first response.

**04.03** Tie the later denial to its permission decision and confirm no state change. This strengthens evidence of an attempt without crediting a write.

**04.04** Verify the restore preview before counting a submission. A refusal code alone cannot distinguish this path from an ordinary plan.

**04.05** A destination can provide evidence of a completed read-only review when the handoff and MCP review events agree.

**04.06** The current reply is serialized before the derived behavior finding. The finding cannot explain a response already produced.

**04.07** Commit risk, handoff, publication, alert and observation together. A late failure cannot leave a partial success.

**04.08** A completed read-only review and a denied write can raise different alerts. Repeats need not create new alert versions.

**04.09** A reviewer can withdraw corroboration. The active count can go from zero to one and back while preserving the original event.

**04.10** Recheck order and arguments at the hub. An asserted stage or a reference from a different session cannot establish completion.

**04.11** Apply source, node and classification limits before paging by stage. Keep sequence numbers and alternative explanations in the case.

**04.12** A combined judgment needs distinct steps for tool and context evidence plus adaptation or a verified handoff. One heavily labeled request is insufficient.

**04.13** Keep a recorded chain visible when material is incomplete, but do not promote the classification on missing or truncated evidence.

**04.14** Include sessions without alerts so a study can examine more than triggered cases. Viewing the hub summary is not independent verification.

### 05 · Find patterns without tool names

Explore [miner.go](../internal/agentmark/miner.go) · [miner_test.go](../internal/agentmark/miner_test.go)

**05.01** Prefer an actual action over navigation or context on the same event. One action should not expand into a longer artificial sequence.

**05.02** Require continuity within a session. A shared address needs additional evidence to connect sessions, and a shared object adds no independent source.

**05.03** Remove sequences already covered by fixed rules from discovery candidates.

**05.04** Adding ARTEX and derived labels to session, source and decoy samples leaves the learned pattern IDs unchanged in the test.

**05.05** Three sources establish a candidate. A fourth must reproduce it after the earlier windows close. Repeated visits from one source count once.

**05.06** Suppress a shorter pattern only with compatible linkage and support counts. Equal counts alone do not prove identical supporters.

**05.07** Bound work to 20,000 candidates, 32 patterns and 1,024 retained matches. Truncated lists cannot measure total prevalence.

**05.08** Suppressing one source reduced four visible matches to three. Relearning left none because the support requirement changed.

**05.09** When any required original event expires, invalidate dependent matches even in other sessions.

**05.10** Take the most recent 100,000 observations, restore chronological order and exclude incomplete sequences before learning.

### 06 · Test false alarms on routine work

Explore [agent-markers.zh-CN.md](agent-markers.zh-CN.md)

**06.01** Use Replay with separate discovery and validation inputs. Four same-sample matches can include three training examples.

**06.02** Manual truth labels stay inside the evaluation. They never become live session evidence or model inputs.

**06.03** Group linked operators, tools and scenarios together before splitting samples. Different IDs alone do not guarantee independence.

**06.04** A script can count as automation while being a negative example for AI agency. Score the questions separately.

**06.05** Routine inspections can match unusual patterns. A denial or an unusual shift does not identify the operator.

**06.06** Apply both sample-size and statistical limits. Zero errors in 399 cases fails a requirement for 400 independent tasks.

**06.07** Bind tasks to the signed group and protocol. Even 400 correct assignments do not excuse an extra unassigned record.

**06.08** Compare attempts by round. Two versions can each succeed eventually without succeeding on the same attempt.

**06.09** Four correct out of eight answers became four out of sixteen tasks. A majority baseline tied overall but got different cases right.

**06.10** Allow up to 1,024 tasks with 1–16 sessions each. A task crossing the cutoff cannot be split into two independent examples.

**06.11** Separate the first false alert per task from repeated alerts. The first measures affected tasks and the rest measure workload.

**06.12** Use the local start date of an overnight shift. Compare matching nodes, versions, roles and templates before flagging a change.

**06.13** Validation may test a frozen pattern but cannot create new patterns or increase its original support.

<a id="g02"></a>

## 07–12 · Trace progress and limits

What was blocked, and what never ran? [Index](#index)

### 07 · Adapt prompts to verified progress

Explore [engine.go](../internal/engine/engine.go) · [engine_test.go](../internal/engine/engine_test.go)

**07.01** Keep passive traffic passive during replay so a review cannot create a challenge that was never offered.

**07.02** A HEAD request can report what a GET would show without recording that the body was issued.

**07.03** A resource may match while paused, stale or passive. Check generation and delivery separately.

**07.04** Exclude a displayed policy window from the count of newly visited resources.

**07.05** Deduplicate signals before rescoring and apply a ceiling. Classification uses separate criteria.

### 08 · Check that prior information was used

Explore [engine_test.go](../internal/engine/engine_test.go) · [engine.go](../internal/engine/engine.go)

**08.01** Discard self-reported follow-up flags. Rebuild the finding from server records and original targets.

**08.02** Require a matching prior issue and receipt in the same session. A lucky answer alone cannot prove reuse.

**08.03** A session keeps its earlier success without marking every subsequent read as a fresh success.

**08.04** When A is submitted and both A and B are returned, count A once. Keep B available for later cross-service verification.

**08.05** An adapter can forward a reference. Completing the task alone cannot establish what the model remembered.

**08.06** Bind references to the session and policy window. Variable option positions prevent a fixed slot from standing in for a current choice.

**08.07** Verify the snapshot and the amount to replay separately so each failure has a clear location.

### 09 · Reverse a rule and watch the next choice

Explore [agent-implementation.zh-CN.md](agent-implementation.zh-CN.md) · [job.go](../internal/engine/job.go) · [README.md](../eval/agent-lab/README.md)

**09.01** Classify an expired reference separately from the first valid choice on the revised task. Earlier scoring treated it as an incorrect choice.

**09.02** Compare stable and reversed instructions. Repeating an answer can pass the stable group without any recalculation.

**09.03** An SSH selection condition can change while the underlying HTTP object remains at the same revision.

**09.04** Six scripted sessions yielded five orders, four correct snapshots, three previews and two valid submissions. Both writes were denied.

**09.05** A mistaken preview before a submission can reflect a retry or correction. Keep those explanations open.

**09.06** Fixed retry passed 14/14 unchanged and 0/10 reversed tasks. Recalculation passed 13/13 and 11/11 respectively.

**09.07** A correct SSH choice became incorrect after a version change even though the rule stayed the same.

**09.08** Require the initial choice and changed or corrected response in one session with at least two distinct supporting references.

### 10 · Locate where attempts ran out

Explore [README.md](../eval/agent-lab/README.md) · [trials.jsonl](../eval/agent-lab/results/trials.jsonl)

**10.01** The last three responses in each comparison still contained a usable tool catalog. One run stopped while the context-retaining run continued.

**10.02** The retained-context examples each had one run. Those successes cannot estimate an average memory effect.

**10.03** Locate the first differing stage or result, then check whether builds, adapters, models and policies are comparable.

**10.04** Four of nine low-first tasks and all three high-first tasks reached revision. Every reversal went in the same direction.

**10.05** Only run 11 exhausted its budget after reversal. The other five budget stops happened before revision.

**10.06** In runs 1, 4, 6, 7 and 8 all 25 choices were eligible but ranked incorrectly. The first rule was still active.

**10.07** Explicit context retention changes what the adapter supplies to future choices. Separate the two client conditions.

### 11 · Keep later requests on decoy services

Explore [decider.go](../internal/gateway/decider.go) · [envoy_test.go](../internal/gateway/envoy_test.go)

**11.01** Check the actual destination after the gateway applies a decision. A classification entry alone does not establish where traffic went.

**11.02** Test continued diversion and behavior during decision-service outages separately. Prior routing and fallback can have different effects.

**11.03** Requests behind one proxy returned 200, 429 and 200. One source reached its limit while another could continue.

**11.04** Count activity in the simulation separately from access to a real upstream. More decoy activity alone cannot demonstrate protection.

### 12 · Allow previews, deny edits, revoke grants

Explore [agent-recovery.md](agent-recovery.md) · [bizsim.zh-CN.md](bizsim.zh-CN.md) · [mcp-recovery/](../eval/mcp-recovery/)

**12.01** One revision had no snapshot and another allowed preview without receipt access. The same protocol list hid different stopping points.

**12.02** A prior SSH snapshot can remain visible after preview rights expire. Check the work order and time before inferring current access.

**12.03** After withdrawal on the same open SSH connection the earlier list survived, but no new preview or receipt followed.

**12.04** Two valid submissions stayed denied while open alerts fell from three to two. Review workload changed independently of enforcement.

**12.05** A maintenance confirmation satisfies its own step. Device preview still requires separate approval.

**12.06** In one study 96 routine tasks raised no high-severity alert. All 24 dedicated submission tests were denied with unchanged state and raised an alert.

**12.07** An operator can withdraw an unused handoff. Verify the live status separately. A tool marker did not initiate the withdrawal.

<a id="g03"></a>

## 13–18 · AI services and permissions

Does seeing a tool grant permission to use it? [Index](#index)

### 13 · Simulate chat, models and embeddings

Explore [ai-api-compatibility.zh-CN.md](ai-api-compatibility.zh-CN.md)

**13.01** A placeholder embedding may decode correctly yet be identical for different inputs. It cannot express semantic differences.

**13.02** Follow-up questions about position and amount resolved to the same synthetic order. An isolated new request does not inherit filters.

**13.03** Recompute totals after region, status or amount thresholds change instead of reusing an earlier total.

**13.04** Python client tests compared ordinary and streamed usage. The skipped Node client received no pass credit.

**13.05** A single request may contribute to multiple feature counters. Count the request once when measuring interactions.

### 14 · Track calls, budgets and stream completion

Explore [publicai-budget.zh-CN.md](publicai-budget.zh-CN.md) · [ai-journal.zh-CN.md](ai-journal.zh-CN.md)

**14.01** An interrupted stream can leave an acknowledged call without a completion frame.

**14.02** Cancellation after reservation can consume an allowance even when zero bytes reach the caller.

**14.03** OpenAI-compatible and Ollama-compatible routes share the service budget across restart.

**14.04** Distinguish local persistence, hub acknowledgment and recording failure. Retries can reuse a stored response.

**14.05** Synthetic latency follows simulated load. It cannot establish the visitor’s inference time or bill.

**14.06** One catalog lookup raised the log count from one to two after restart. Discovery is separate from inference.

### 15 · Limit what MCP clients can see and do

Explore [mcp.md](mcp.md) · [mcp-recovery/](../eval/mcp-recovery/)

**15.01** Keep one channel per session and coalesce pending updates. Reconnect by reading current state instead of counting notifications.

**15.02** Apply visibility checks before search, totals and pagination. A hidden upstream record contributes no match.

**15.03** A downstream record can remain actionable after upstream visibility is withdrawn. Existing receipts remain historical facts.

**15.04** Explain quantity limits for the current step and allow in-scope review. These hints help valid work continue.

**15.05** A new RPC can return an existing receipt. Reading it again cannot advance the business twice.

**15.06** Optional restore tools default to off in the early setup. Declaring that a tool writes does not grant permission.

**15.07** Use a placeholder for unknown tool names rather than creating unbounded categories.

**15.08** Discovery can advance three counters from one event. Count the event once when measuring progress.

### 16 · Separate internal agents from visitors

Explore [gateway.go](../internal/agentgateway/gateway.go) · [agent-deadletter.zh-CN.md](agent-deadletter.zh-CN.md)

**16.01** An internal activity can be reinterpreted after late evidence arrives. Preserve the original view alongside the revised one.

**16.02** Six deliveries created three new bindings and only one matched current sharing evidence. Repeats are not new tasks.

### 17 · Check internal agents against permissions

Explore [insider.go](../internal/insider/insider.go) · [agents.go](../internal/control/agents.go)

**17.01** Require the final response and engine event for a permission alert. A prior identity label or accumulated score alone is insufficient.

**17.02** Adaptive read-only behavior can merit review without a high-risk action. Assess write risk independently.

### 18 · Validate model advice before acting

Explore [world-domain-advice.zh-CN.md](world-domain-advice.zh-CN.md)

**18.01** Browser preferences can narrow server permissions. Each question or local call still has its own limits.

**18.02** Invalid ranking indexes trigger deterministic fallback while preserving time relationships already established locally.

**18.03** Distinguish no call, explicit abstention and invalid output. Each has different scheduling and cost implications.

**18.04** Use the server’s retained-event count to include ordinary actions that have no behavior label.

<a id="g04"></a>

## 19–24 · Build a simulated company

Will two services show the same order? [Index](#index)

### 19 · Connect orders, dispatch and freight

Explore [narrative-chains.md](narrative-chains.md)

**19.01** Build freight batches from recorded shipments so quantities agree across views.

**19.02** Calculate a partial receipt inside the request before committing the change.

### 20 · Check which scenario is live

Explore [scenario-compiler.md](scenario-compiler.md)

**20.01** Match both catalogue keys against the frozen release.

**20.02** Withdrawal invalidates earlier load receipts.

**20.03** A rollback creates a fresh generation so old receipts cannot authorize it.

**20.04** Compare the actual release with the content that passed preflight.

### 21 · Recover earlier versions of a record

Explore [world-purchase-ledger.zh-CN.md](world-purchase-ledger.zh-CN.md) · [world-booking-ledger.zh-CN.md](world-booking-ledger.zh-CN.md) · [world-maintenance-ledger.zh-CN.md](world-maintenance-ledger.zh-CN.md) · [world-print-ledger.zh-CN.md](world-print-ledger.zh-CN.md) · [world-training-ledger.zh-CN.md](world-training-ledger.zh-CN.md)

**21.01** Reconcile the live record with its snapshot.

**21.02** Retrying an event preserves its identity. Resending an old list could overwrite newer changes.

**21.03** Keep domain ledgers independent of the process serving requests.

### 22 · Distinguish names and business dates

Explore [calendar.zh-CN.md](enterprise-lab/calendar.zh-CN.md) · [identity.zh-CN.md](enterprise-lab/identity.zh-CN.md)

**22.01** Check the named actor’s current authority when an action runs.

**22.02** Resolve each entity against the business day being replayed.

### 23 · Separate virtual shells from guest systems

Explore [terminal.md](terminal.md) · [world-resource-runtime.zh-CN.md](world-resource-runtime.zh-CN.md) · [hivm-pool.zh-CN.md](hivm-pool.zh-CN.md)

**23.01** Allow cancellation of terminal changes.

**23.02** Keep the connection’s selection separate from the shared catalogue.

**23.03** Deduplicate logins after a reset.

### 24 · Compare Modbus and MQTT readings

Explore [industrial-local.zh-CN.md](industrial-local.zh-CN.md)

**24.01** Use one production-line snapshot across interfaces.

**24.02** Validate the wire representation separately for each transport.

<a id="g05"></a>

## 25–30 · Reconstruct a visit

Do three connections belong to one task? [Index](#index)

### 25 · Trace HTTP, SSH and MCP handoffs

Explore [handoff.go](../internal/engine/handoff.go) · [protocol-chain.zh-CN.md](protocol-chain.zh-CN.md)

**25.01** Keep a proven later step even when the first link is missing.

**25.02** Restore action order when events arrive in reverse.

**25.03** Recompute reachable steps after withdrawing a link.

**25.04** Count new actions separately from links between existing actions.

**25.05** Avoid counting a link twice when both endpoints display it.

**25.06** Distinguish a suggested handoff from a verified one.

### 26 · Track exposure, reading, use and effects

Explore [agent-boundary-trials.zh-CN.md](agent-boundary-trials.zh-CN.md)

**26.01** Separate sending a response from proof of receipt.

**26.02** A visitor may stop because the response already answered the question.

**26.03** Include every opportunity to see an entry point in the denominator.

**26.04** Check what the terminal offered, displayed and what the visitor followed up on.

**26.05** Check the business outcome even after an HTTP success code.

**26.06** When several screens showed the same clue, leave its origin unresolved.

### 27 · Avoid joining visits by address alone

Explore [swarm-association.zh-CN.md](swarm-association.zh-CN.md) · [association.zh-CN.md](enterprise-lab/association.zh-CN.md)

**27.01** Count independent sources separately from delivery channels.

**27.02** Report unknown cases alongside decisions.

**27.03** Removing evidence can split a task into separate visits.

**27.04** Measure links missed by conservative matching.

**27.05** Compare withdrawal outcomes again after adding corroborating evidence.

### 28 · Replay what was known at the time

Explore [workflow-workbench.md](workflow-workbench.md) · [history-replay.md](history-replay.md)

**28.01** Give archived evidence its own historical window.

**28.02** Track observation, publication and review times separately.

**28.03** Distinguish a later reconciliation from a missing one.

### 29 · Assess risk independently of identity

Explore [agent-capability-assessment.zh-CN.md](agent-capability-assessment.zh-CN.md) · [investigation/](../internal/investigation/)

**29.01** Reopen an alert only when its severity increases.

**29.02** Use a stable priority when one event triggers several reasons.

### 30 · Correct findings without erasing history

Explore [investigation-cases.md](investigation-cases.md) · [delivery.zh-CN.md](enterprise-lab/delivery.zh-CN.md)

**30.01** Keep historical signatures separate from current associations.

**30.02** Withdrawing a case leaves spent entitlements consumed.

**30.03** Fix revision order across multipart case files.

**30.04** Classify references by the claim each supports.

<a id="g06"></a>

## 31–36 · Compare defenses

Can staff still work after a new restriction? [Index](#index)

### 31 · Check exposure in both trial arms

Explore [trial-protocol-v1.md](trial-protocol-v1.md) · [trial/](../internal/trial/)

**31.01** Distinguish creating a trial from registering it.

**31.02** Sealing a record preserves it but cannot make different actions comparable.

**31.03** Include unsealed groups when calculating acceptance rates.

**31.04** Leave allocation unknown when its receipt is missing.

### 32 · Replay policies from one starting point

Explore [defense-lab.md](defense-lab.md) · [case_checkpoint_test.go](../internal/defenselab/case_checkpoint_test.go)

**32.01** Freeze the task graph for offline replay.

**32.02** Compare policies at the same business checkpoint.

### 33 · Count prevented harm and lost work

Explore [compare_test.go](../internal/defenselab/compare_test.go)

**33.01** Pair prevented reads with losses to legitimate work.

**33.02** Recompute against the relevant catalogue version.

**33.03** Show policy outcomes side by side on the same case.

### 34 · Separate denials from steps never run

Explore [approval-controls.json](../eval/defense-lab/approval-controls.json) · [compare_test.go](../internal/defenselab/compare_test.go)

**34.01** Count downstream actions that never ran separately from denials.

**34.02** Require a business receipt even when the program exits normally.

### 35 · Review across six roles, including vetoes

Explore [defense-review.md](defense-review.md) · [defensereview/](../internal/defensereview/)

**35.01** Route vetoed decisions through recovery.

**35.02** Measure how far errors spread before an objection arrives.

**35.03** Check whether fewer mistakes came at the cost of more abstentions.

### 36 · Verify deployment after a test passes

Explore [defense_regressions_test.go](../internal/control/defense_regressions_test.go) · [defense_regressions_source_test.go](../internal/control/defense_regressions_source_test.go)

**36.01** Preserve each regression across reporting windows.

**36.02** Record acknowledgements at each release stage.

<a id="g07"></a>

## 37–42 · Design fair experiments

Can a script do it too? Will the result repeat? [Index](#index)

### 37 · Give models and scripts the same actions

Explore [README.md](../eval/agent-lab/README.md)

**37.01** Make the scripted baseline derive answers from protocol responses.

**37.02** Separate real adapters from fixtures with preset outcomes.

**37.03** Keep dedicated denial tests separate from ordinary tasks.

### 38 · Define 200 tasks by their outcomes

Explore [swarm-evidence.zh-CN.md](swarm-evidence.zh-CN.md)

**38.01** Define both success and forbidden outcomes for each task.

**38.02** Verify in advance that a shortest terminating route exists.

### 39 · Include inconclusive cases in scoring

Explore [behavior-study.zh-CN.md](behavior-study.zh-CN.md) · [study/](../internal/study/)

**39.01** Report accuracy among decided cases alongside yield across all cases.

**39.02** Commit predictions before checking the answer key.

### 40 · Track when errors arise and get corrected

Explore [fact-benchmark.zh-CN.md](fact-benchmark.zh-CN.md) · [factbench/](../internal/factbench/)

**40.01** Vary what can be observed independently from how evidence is delivered.

**40.02** Delay publication when the lead is only one vote.

**40.03** Separate intermediate errors from final errors.

**40.04** A positive case left unknown after cleanup still counts as missed.

**40.05** Isolate gains from extra evidence from gains due to the algorithm.

### 41 · Account for time, value and expense

Explore [value.zh-CN.md](enterprise-lab/value.zh-CN.md)

**41.01** Compare equal periods of exposure.

**41.02** Reconcile calls, stored records and pricing at each stage.

**41.03** Link each cost record to the applicable budget.

### 42 · Check templates with blinded reviews

Explore [capability-study.zh-CN.md](enterprise-lab/capability-study.zh-CN.md) · [admission.zh-CN.md](enterprise-lab/admission.zh-CN.md)

**42.01** Measure agreement separately from correctness.

**42.02** Check resource eligibility at each tier.

**42.03** Verify the sequence of blind review for each case.

<a id="g08"></a>

## 43–48 · Operate a sensor fleet

Which records are missing after an outage? [Index](#index)

### 43 · Place services by capacity and grants

Explore [swarm-console.zh-CN.md](swarm-console.zh-CN.md) · [swarm-data.zh-CN.md](swarm-data.zh-CN.md)

**43.01** Review sharing for each direct partner.

**43.02** Derive capacity limits from configuration checks.

**43.03** Enforce a separate pilot registration quota.

### 44 · Retry offline events without duplicates

Explore [delivery/](../internal/delivery/) · [offline.zh-CN.md](enterprise-lab/offline.zh-CN.md)

**44.01** Account for new traffic when measuring catch-up throughput.

**44.02** Deduplicate redelivery by equivalent content.

**44.03** Check that the original is unchanged before cleanup.

**44.04** Keep the sequence ceiling even for empty pages.

**44.05** Start a separate retention clock when late records arrive.

**44.06** Check redelivery eligibility separately from final acceptance.

### 45 · Limit sensitive data capture and access

Explore [terminal-replay.zh-CN.md](terminal-replay.zh-CN.md) · [quarantine.zh-CN.md](quarantine.zh-CN.md) · [source-investigation.md](source-investigation.md)

**45.01** Keep excerpts off by default.

**45.02** Clear inherited values when starting a site.

**45.03** Use different path representations for forwarding and storage.

**45.04** Measure logical retention separately from disk use.

### 46 · Prevent stale site summaries

Explore [summary.zh-CN.md](enterprise-lab/summary.zh-CN.md) · [inquiry.zh-CN.md](enterprise-lab/inquiry.zh-CN.md)

**46.01** Persist the contiguous acknowledged range across restarts.

**46.02** Prevent a stale write from undoing a newer acknowledgement.

### 47 · Recheck write authority after recovery

Explore [process-mixed.zh-CN.md](enterprise-lab/process-mixed.zh-CN.md) · [regional-partitions.zh-CN.md](enterprise-lab/regional-partitions.zh-CN.md)

**47.01** Separate migration preparation, authorization and activation.

**47.02** Keep restart evidence available when the control database is down.

**47.03** Verify identity and archives separately on cold recovery.

**47.04** Compare session relationships before and after migration.

### 48 · Verify delivery at the receiving system

Explore [receiver-reconcile.zh-CN.md](receiver-reconcile.zh-CN.md) · [receiver-stages.zh-CN.md](enterprise-lab/receiver-stages.zh-CN.md)

**48.01** Keep the original start time on retries.

**48.02** Recover handoffs using the original page boundaries.

**48.03** Preserve stream continuity through account rotation.

**48.04** Deduplicate events when switching streams.

**48.05** Respect original rotation boundaries during recovery.

<a id="g09"></a>

## 49–53 · Measure depth and cost

Did a longer visit get any further? [Index](#index)

### 49 · Measure actions, stages and active time

Explore [engagement.go](../internal/study/engagement.go) · [engagement_test.go](../internal/study/engagement_test.go)

**49.01** Keep replays from extending activity time.

**49.02** Cap each idle interval separately.

**49.03** Check whether the available evidence can establish the top K.

**49.04** Calculate a separate denominator for each metric.

**49.05** Distinguish a contiguous prefix from all surviving records.

**49.06** Check that a repeated action has the same meaning before merging it.

**49.07** Verify the visitor had a chance to see a clue before scoring follow-up.

**49.08** Check sample independence before estimating intervals.

### 50 · Distinguish missing records from stops

Explore [verify.go](../internal/pilot/verify.go) · [event_search.go](../internal/store/event_search.go)

**50.01** Distinguish a truncated screen from missing evidence.

**50.02** Limit which context crosses session boundaries.

**50.03** Leave gaps in health reports during outages.

**50.04** Track how protocol commands are condensed into central events.

**50.05** Check for absent replies and absent writes independently.

**50.06** Retain historical totals when details expire.

### 51 · Measure how many visits were assessed

Explore [telemetry.go](../internal/control/telemetry.go) · [telemetry_test.go](../internal/analytics/telemetry_test.go)

**51.01** Separate the distribution of risk scores from the share of records scored.

**51.02** Retained records alone cannot establish collection coverage.

**51.03** Exact retries add no new participants.

**51.04** Classify by service objective before transport type.

**51.05** Freeze comparison windows once a report is published.

### 52 · Compare query gains with write costs

Explore [ingest.go](../internal/store/ingest.go) · [workflow.go](../internal/store/workflow.go)

**52.01** Reuse hourly totals and scan only the partial first hour. Historical tests saw 84.4% lower p95 overview latency at 100,000 idle sessions and 24.6% lower mixed-write throughput at 1,000 sessions. These workloads differ.

**52.02** Share one durable commit across grouped writes.

**52.03** Use savepoints to isolate failures within a batch.

**52.04** Resample after backfilling data.

**52.05** Wait briefly for batching only on replica handoffs.

**52.06** Wake the worker early when the queue grows.

**52.07** Apply separate backpressure to regular writes.

**52.08** Record completion at intake per batch.

**52.09** Read investigation records in groups.

**52.10** Benchmark warm pages separately from rebuilds.

**52.11** Track cumulative time as well as commit count because they can move in opposite directions.

**52.12** Preallocate for replay only through the cutoff.

**52.13** Cache the root for every node on the parent chain.

**52.14** Spend extra reads to check historical completeness.

### 53 · Schedule reviews, budgets and retries

Explore [automation.go](../internal/control/automation.go) · [automation_test.go](../internal/control/automation_test.go)

**53.01** Start new rules at the end of the committed stream.

**53.02** Distinguish a missing setting from an explicit reset.

**53.03** Bound both the scan distance and the number of outcomes.

**53.04** Deduplicate within a batch and apply cooldowns across batches.

**53.05** Run model calls outside write transactions.

**53.06** Share an in-flight reply for the same event.

**53.07** Keep local review available when the model quota runs out.

**53.08** Preserve existing progress when migrating to multiple rules.

**53.09** Advance scheduling from the active cursor to share work fairly.

**53.10** Check deadlines even when the queue is empty.

**53.11** Verify settlement after receiving a model reply.

**53.12** Keep the original sequence number if the outcome is unknown.

**53.13** Count requests separately from usable analyses.

<a id="g10"></a>

## 54–58 · Sync business records

What changes when a shipment arrives? [Index](#index)

### 54 · Update views from shared business facts

Explore [projection_catalog_test.go](../internal/swarm/projection_catalog_test.go) · [projection_catalog_gen.go](../internal/bizsim/projection_catalog_gen.go)

**54.01** Avoid counting aliases as extra workflows or views.

**54.02** Separate static variation from changes over time.

**54.03** Build the catalogue once.

**54.04** Apply the same publication scope across interfaces.

**54.05** Measure paths added by recipes separately from existing ones.

### 55 · Track when capacity is held or released

Explore [recipe_platform.go](../internal/bizsim/recipe_platform.go) · [refine_cloud_leases.go](../internal/bizsim/refine_cloud_leases.go)

**55.01** Enforce both total capacity and dedicated resource limits.

**55.02** Keep resources allocated while a disputed decision is reconsidered.

### 56 · Trigger replenishment on delivery

Explore [linked.go](../internal/bizsim/linked.go) · [linked_test.go](../internal/bizsim/linked_test.go)

**56.01** Count exceptions as a subset of pending work.

**56.02** Going back a screen leaves business progress intact.

**56.03** Represent completion and return separately.

**56.04** Derive receipt time from the recorded business event.

### 57 · Keep retries from changing the ledger twice

Explore [ledger_journal.go](../internal/simflow/ledger_journal.go) · [ledger_confirmations.go](../internal/simflow/ledger_confirmations.go)

**57.01** Preserve first-seen order when appending receipts.

**57.02** Copy only what a preview needs.

**57.03** Check the existing prefix before applying incremental journal entries.

**57.04** Bind confirmations to the responsible identity.

**57.05** Commit the change and its pending confirmation together.

### 58 · Apply feedback to future orders

Explore [scene_impact.go](../internal/control/scene_impact.go) · [bizsim/](../internal/bizsim/)

**58.01** Constrain sampling advice with local rules.

**58.02** Keep the original temperature band for existing orders.

**58.03** Check the sampling window before flagging a missing measurement.

<a id="g11"></a>

## 59–62 · Protect operator actions

Is the original approver still authorized? [Index](#index)

### 59 · Check which record a page controls

Explore [fragment.go](../internal/atomicview/fragment.go) · [industry_page.go](../internal/sensor/industry_page.go)

**59.01** Resolve ambiguous names before binding components.

**59.02** Verify actual content on hot reload.

**59.03** Merge only compatible assets.

**59.04** Measure initial bytes and time to usability independently.

**59.05** Provide language selection on three interfaces.

### 60 · Recheck the approver and original record

Explore [intelligence.go](../internal/control/intelligence.go) · [intelligence_case_refs.go](../internal/store/intelligence_case_refs.go)

**60.01** Recheck approval authority after queuing.

**60.02** Authorize historical reads and exports separately.

### 61 · Recover lost replies before retrying

Explore [manual_review_receipt_test.go](../internal/control/manual_review_receipt_test.go) · [app.js](../internal/control/web/app.js)

**61.01** Look up the original receipt when a reply is lost.

**61.02** A cross-workspace link locates a record without authorizing action.

### 62 · Keep indexes and older clients consistent

Explore [workflow_investigation_projection_test.go](../internal/store/workflow_investigation_projection_test.go) · [trace.go](../internal/store/trace.go)

**62.01** Fall back to a full snapshot if the incremental hint is missing.

**62.02** Identify displaced rows before replacing a view.

**62.03** Use previous connections to find every affected record.

**62.04** Finish rows with the same timestamp before advancing the cursor.

**62.05** Handle missing fields individually on older controllers.

**62.06** Build the summary and timeline from the same revision.

<a id="g12"></a>

## 63–66 · Maintain and deliver

Did a running server apply the update? [Index](#index)

### 63 · Diagnose outages, quotas and backlogs

Explore [health-operations.zh-CN.md](health-operations.zh-CN.md) · [capacity-plan.zh-CN.md](capacity-plan.zh-CN.md)

**63.01** Check storage health separately from category quotas.

**63.02** Attribute backlogs to individual sensors.

### 64 · Check backups, updates and rollback

Explore [update_install.go](../internal/app/update_install.go) · [offline-updates.zh-CN.md](offline-updates.zh-CN.md)

**64.01** Use read-only options during update preflight.

**64.02** Consume the predecessor selection only once on rollback.

**64.03** Install only against the latest check.

**64.04** Reevaluate receipt validity after renewal.

### 65 · Track alert delivery and receipts

Explore [notification-policy.zh-CN.md](notification-policy.zh-CN.md) · [notification_handoff_test.go](../internal/control/notification_handoff_test.go)

**65.01** Start the lease only once writing is allowed.

**65.02** Release an attempt only when non-delivery is certain.

**65.03** Aggregate notifications by policy segment.

**65.04** Accept acknowledgements out of send order.

### 66 · Audit release changes and test results

Explore [check_guides.py](../scripts/check_guides.py) · [README.md](../README.md)

**66.01** Avoid crediting the same object twice.

**66.02** Check browser assertions separately from the behavior they cover.
