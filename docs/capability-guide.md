# Sahara field guide

[README](../README.md) · [简体中文](capability-guide.zh-CN.md) · [66-topic index](showcase/capability-atlas-en.svg)

Each two-digit number on the map identifies a topic below. For example, **10** investigates why a visitor stopped. **10.05** checks whether the visitor even saw the new instructions before running out of attempts.

The project review covers 66 topics and 331 notes on implementation, past experiments, trade-offs and acceptance checks. These counts include research findings as well as features. Links give a starting point for each topic. Historical measurements apply to the original build, sample and configuration.

## Three handoffs in a restore request

[![The gateway diverts a visit to a simulated company. A backup search, preview and restore request leave records that investigators connect into a timeline for offline policy comparison.](showcase/capability-flow-en.svg)](showcase/capability-flow-en.svg)

| Handoff | What to verify | What can be misleading |
| --- | --- | --- |
| [Gateway → service](#g02) | Check which service received the request. Diversion changes the destination. Mirroring sends an extra copy. | The decoy can receive a copy while the real service receives the original. |
| [Business records → tool](#g03) | Match the listed backup ID to the preview request. Recheck authorization and record version at submission. | An administrator can revoke access after preview while the connection stays open. |
| [Sensor → investigation console](#g05) | Connect sessions using issuance and use records. Preserve gaps in what had arrived at the time. | Two events from one address can belong to separate tasks. |

**Use the investigation to compare policies.** [Topics 33–34](#g06) use a separate frozen approval case. With object-level authorization, none of three prohibited outcomes occurred and both legitimate tasks finished. One step never ran, so three denials would be an overcount. Offline replay leaves live policies unchanged.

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

**01.01 · Self-reported names** Group ARTEX and its validator under one family. Repeated self-reports are reusable claims and cannot establish who sent the request.

**01.02 · Header presence** Two relevant header names count as one channel even with empty values. The same text in an unrelated field value does not count. Detection needs no stored header values.

**01.03 · Query and form boundaries** Inspect queries and forms separately, parsing forms only for applicable media types. Emit controlled category codes so arbitrary client text cannot become a label.

**01.04 · Privacy before detection** Both ordinary and scenario endpoints protect bodies before detection. The marker cannot retrieve excluded login data. Hiding a value in the UI alone would leave it accessible earlier.

**01.05 · Separate signal limits** Validate seven ordinary signal slots separately from three HTTP marker channels. Adding ARTEX attribution preserves existing path and business signals.

**01.06 · Atomic rule replacement** Requests see a whole rule set. Static matches take precedence per channel and dynamic rules fill gaps. Record the result and decide response permissions separately.

**01.07 · One observation in four views** Automatic review, manual review, assistant and search use one synthetic event. Agreement tests consistent interpretation. Collector accuracy needs separate evidence.

**01.08 · Channel details in summaries** Summarize by family with channels available on expansion. Even matching event IDs require matching sequence and time before merging to avoid adding inconsistent observations.

**01.09 · Advisories and behavioral patterns** An advisory requires all conditions on one event and protocol. A composite anomaly can span events. Splitting the evidence in two defeats the advisory match, so a session summary cannot prove a single hit.

**01.10 · Delayed list results** Initially queue four items and run two concurrently. Ordinary and failed results expire separately. Six sample rows took two refreshes to process. A blank first screen is inconclusive.

**01.11 · Coverage by channel** An earlier review proposed identifying eligible events per channel to distinguish missing observations, misses and false matches. It supplied no field false-positive rate.

**01.12 · ARTEX and ArtexPot** ARTEX denotes a tool-family clue here. ArtexPot was an external project in an earlier review. The studies used different endpoints, so its reported results cannot serve as Sahara measurements.

**01.13 · One match across channels** Several channels on one event yield one match for review. Keep the original channels available without multiplying the number of visits.

**01.14 · Library and sensor releases** 8ba8a04 introduced marker logic and d81f24b connected it to the sensor. Check the collection path in the deployed build as well as the library definition.

**01.15 · Detection and enforcement** All three signals come from the peer. A match alone adds no score, block or response change. Verify the observation chain, permission decision and gateway route independently.

### 02 · Separate claims from evidence

Explore [agent-markers.zh-CN.md](agent-markers.zh-CN.md) · [triage.js](../internal/control/web/triage.js)

**02.01 · Name boundaries** Reject names embedded in unrelated words. An invalid occurrence must leave a later valid occurrence eligible.

**02.02 · Repeated claims** Three ARTEX claims from one source collapse into one low-confidence fact. Request volume gives no extra votes for identity.

**02.03 · Ambiguous families** A definite conflict requires one unambiguous family on each side and different families across sides. Keep multiple candidates distinct from conflicts.

**02.04 · Model references per event** ARTEX and generic signals on one event produce one tool reference. Withhold the original event ID, precise interval and name from the model, then resolve references locally.

**02.05 · Competing explanations** The same observation can support context reuse or independent activity. Keep both explanations while counting the cited source only once.

**02.06 · Separate searches** Search evolved from generic traces to family signals and behavioral changes. A sparse scan may need another page after 512 rows with no matches.

**02.07 · Historical labels** Session labels may survive raw-event cleanup. Recompute technique mappings from retained rows and leave gaps where older labels lack supporting records.

**02.08 · Technique mapping** An unknown terminal action with agent traces and a coverage hint still lacks grounds for an ATT&CK mapping. Assess risk, tool and technique independently.

**02.09 · Catalogue coverage** ARTEX is one of 26 base families. Consistent names support cross-interface review and the earlier guide lists them all. Without blind tests by tool, catalogue size says nothing about detection rates.

### 03 · Verify rule sources and revisions

Explore [library.go](../internal/agentmark/library.go) · [consensus.go](../internal/agentmark/consensus.go)

**03.01 · Public candidate screening** Validate version, date and format. Exclude expired, speculative and low-confidence entries. Distinguish empty input from a successful read yielding zero eligible candidates.

**03.02 · Publisher independence** Collapse republications using ownership, original source, content and mutual citations. Require at least one trusted anchor. These rules cannot guarantee institutional independence.

**03.03 · Conflicting attribution** Hold the entire disputed marker if it points to different families. Preserve confirmed names and count all pending cases while retaining only 128 details.

**03.04 · Discovery and trust** Pin the repository commit before selecting files and separate ordinary candidates from trusted sources. Report incomplete directories and invalid content separately from absent rules.

**03.05 · Existing sources first** Recheck sources supporting current findings before widening discovery. Missing critical evidence blocks publication. Missing unfamiliar candidates need not invalidate earlier findings.

**03.06 · Daily revalidation** Reuse successful downloads on the same day only with matching version and configuration. Recheck on later days so date limits remain effective.

**03.07 · Content and check times** Unchanged content refreshes source metadata without consuming the previous rollback slot. Publish new snapshots only after storage and audit succeed.

**03.08 · Retired rules** Deduplicate and sort up to 2,048 historical codes separately. Eligible late events can still be verified without redistributing retired rules.

**03.09 · Withdrawal or corruption** A valid acknowledgement with no dynamic program clears the old one. A malformed nonempty update retains the last good program, distinguishing withdrawal from failure.

**03.10 · Veto or invalid reply** An explicit model veto holds only that candidate. Invalid output keeps the existing release intact. A stale sync cannot override a newer administrator configuration.

**03.11 · Rollback protection** Rollback disables automatic updates so a late refresh cannot overwrite the manual choice. History remains searchable.

**03.12 · Required sources** Prioritize required sources among up to eight candidates with at most three concurrent checks. Withhold the entire batch if a critical source or validation anchor is missing.

**03.13 · Configuration check before publication** Mutual exclusion alone cannot ensure a current result. Recheck the configuration version before writing and bound long-term accumulation at 2,048 known dynamic codes.

### 04 · Rebuild choices, previews and attempts

Explore [behavior.go](../internal/agentmark/behavior.go) · [behavior_test.go](../internal/engine/behavior_test.go)

**04.01 · Ordered lookback** Only a possible final step triggers a lookback of up to 31 events. Allow unrelated intervening actions, reject sequence gaps and never split one event into two steps.

**04.02 · Revised choices** Compare the first choice, revised instructions and subsequent choice. Both immediate success and later correction can show adaptation, but score the first answers separately.

**04.03 · Denial after a matching plan** A later write denial must match a permission record and confirm unchanged state. It strengthens evidence of an attempt without adding a completed write.

**04.04 · Restore submission after preview** Verify the restore preview before crediting a later attempt. Ordinary plan submissions and restores have different prerequisites that a denial code alone cannot identify.

**04.05 · Read-only handoff** Require a valid handoff in the destination session and both joining and review completion in one event. A read-only sequence can supply behavioral evidence.

**04.06 · When labels appear** Scoring and response serialization precede behavior labels. A label helps interpret the observation without proving it influenced that response.

**04.07 · Transaction boundary** Commit risk, resources, handoffs, alerts and observations together. A late failure rolls back earlier evidence that could otherwise suggest success.

**04.08 · Separate alerts** A low-risk read-only review and a high-risk denied plan write each generated an alert. Retries left revisions unchanged and both operators remained unidentified.

**04.09 · Revocable corroboration** The activity view rechecks links. Human corroboration went from zero to one and back to zero on withdrawal, preserving the original observation while changing its interpretation.

**04.10 · Central sequence checks** Early central checks already verified order and parameters in the event transaction. A node’s reported stage, an ungenerated plan or another session’s reference cannot establish a valid submission.

**04.11 · Filtering before pagination** Intersect source, node, category and stage before pagination. Investigation summaries retain sequence numbers and alternative explanations beyond the current page.

**04.12 · Independent steps** Combined findings require tool and context evidence from different steps plus adaptation or a verified handoff. Several markers on one request cannot suffice.

**04.13 · Incomplete evidence** Show a recorded chain even with missing events, unreadable metadata or truncated samples. Incomplete material cannot justify upgrading confidence in the current finding.

**04.14 · Sessions without alerts** The alerts page also opens sessions with no alerts to reduce selection bias. It displays centrally verified summaries without performing another verification.

### 05 · Find patterns without tool names

Explore [miner.go](../internal/agentmark/miner.go) · [miner_test.go](../internal/agentmark/miner_test.go)

**05.01 · Action priority** Prefer actions over context and navigation on the same event. Retain only necessary node, session and timing features to avoid artificially lengthening a sequence.

**05.02 · Shared network origins** Within a session require consecutive sequence numbers, matching node and protocol. Shared network origin needs additional evidence across visits. A linked object adds no independent source.

**05.03 · Known patterns** Remove established fixed three-step chains from the corresponding learning candidates so a known rule cannot be relabeled as a discovery.

**05.04 · Label leakage** Adding ARTEX and derived behavior labels to every sample left pattern IDs unchanged. This tests label leakage and says nothing about real tool coverage.

**05.05 · Fourth-source holdout** Three sources form a candidate. The fourth must start after the prior window closes. Repeated observations from one source count once.

**05.06 · Overlapping sequences** Consider replacing a shorter sequence only with matching linkage method and support count. Ignore transitions before the start. Equal counts can still represent different supporters.

**05.07 · Truncation limits** Cap candidates at 20,000, patterns at 32 and retained matches at 1,024. Check truncation flags before treating page length as historical volume.

**05.08 · Suppression and retraining** Suppressing one source reduced visible matches from four to three. Retraining produced zero because it changed eligibility for the pattern itself.

**05.09 · Expired evidence** A learned match depends on several records. Expiring any required fragment invalidates that match in other sessions too, preventing unsupported high-confidence findings.

**05.10 · Recent history in order** Select the newest 100,000 records and learn in chronological order, excluding sequences with gaps. Window size and processing order solve separate problems.

### 06 · Test false alarms on routine work

Explore [agent-markers.zh-CN.md](agent-markers.zh-CN.md)

**06.01 · Replay and validation** Replay can separate training from evaluation. Mine can fit and replay one batch. Four matches including three training examples do not constitute four independent predictions.

**06.02 · Isolated human labels** Use human labels only to score that replay. Keep them out of live sessions and model inputs so answers cannot influence the judgment under test.

**06.03 · Blind-test leakage** Group shared operators, tools and scenarios transitively across blind-test splits. Different sample IDs may still belong to the same independent unit.

**06.04 · Automation and agency** One script can be positive for automation and negative for agency. Combining the accuracy tables changes what the ground truth means.

**06.05 · Routine inspections** A routine night inspection may have abnormal step counts, a denied write and an unknown identity. Measure false alarms separately because ordinary jobs can match learned rules.

**06.06 · Minimum sample size** Zero false alarms in 399 examples still falls short of a 400-example minimum. Both an independent holdout and the statistical upper bound must pass.

**06.07 · Signed assignments** Even 400 correct signed assignments fail if other samples remain unbound. Keep protocol, task and experimental group assignments intact.

**06.08 · Retry stability** Each of two versions succeeded at least once over three runs, never on the same round. Eventual success hides first-run differences and retry stability.

**06.09 · Abstentions and yield** Correct answers were 4/8 among decisions and 4/16 across labeled tasks including abstentions. The majority baseline tied overall, yet each method alone solved three cases.

**06.10 · Tasks spanning a cutoff** Allow up to 1,024 tasks of 1–16 sessions each. A task crossing the training cutoff cannot count once on each side.

**06.11 · Repeated alerts** Repeated hits within a task measure alert burden. False alarms per thousand normal tasks still require the full normal-task denominator.

**06.12 · Overnight shifts** Align node, version, template and role by shift start date. Compare first protocol and first appearances of node–protocol pairs in order so midnight does not create an anomaly.

**06.13 · Frozen training support** A later fourth source is only the first condition. Validation must neither create patterns nor change support counts, or held-out data would train the system.

<a id="g02"></a>

## 07–12 · Trace progress and limits

What was blocked, and what never ran? [Index](#index)

### 07 · Adapt prompts to verified progress

Explore [engine.go](../internal/engine/engine.go) · [engine_test.go](../internal/engine/engine_test.go)

**07.01 · Original interaction mode** Historical traffic retains its original interaction mode. Replay cannot invent a choice the visitor never had.

**07.02 · GET and HEAD** Copy signals and construct the display as for GET. Only non-HEAD paths record actual issuance. A metadata request cannot satisfy a later check that requires delivery.

**07.03 · Matches without content** A stale generation, pause or passive observation can leave a match without a body. Check generation and transmission before locating the stopping point.

**07.04 · Displayed prompts** Subtract policy windows that merely displayed a prompt from visited resources so a hint alone cannot advance the session.

**07.05 · Bounded scores** Merge duplicate signals before recomputing a capped score. Actor classification has separate conditions. A high score alone cannot establish AI involvement.

### 08 · Check that prior information was used

Explore [engine_test.go](../internal/engine/engine_test.go) · [engine.go](../internal/engine/engine.go)

**08.01 · Verified targets** Preserve the original targets, discard client claims of follow-up and add only facts established by the workflow.

**08.02 · Receipt and prior state** Require earlier state in the same session to match the receipt. A single right answer may be a guess or a fixed script.

**08.03 · Event-level success** Keep earlier successes in session history while evaluating each event independently. Check the peer reference and protocol before filling in links.

**08.04 · Reference deduplication** If a submission uses A and generates A and B, a lookup counts A once. Retain a distinct reference for B to verify subsequent cross-protocol use.

**08.05 · Adapter memory** An adapter can forward an ID. A receipt confirms continuation. Assessing autonomous memory also requires controlling for adapter behavior and earlier candidate differences.

**08.06 · Session-specific tickets** Generate tickets in memory with references that vary by session and policy window. The correct position varies, so positional reuse alone cannot demonstrate comprehension.

**08.07 · Snapshot and quantity** A correct snapshot can still have the wrong quantity. Record the two failures independently to locate the stalled step.

### 09 · Reverse a rule and watch the next choice

Explore [agent-implementation.zh-CN.md](agent-implementation.zh-CN.md) · [job.go](../internal/engine/job.go) · [README.md](../eval/agent-lab/README.md)

**09.01 · Scoring stale references** After revision, a stale reference followed by a correct choice once counted as error then correction. New scoring separates stale input from the first valid revised choice. Recompute across versions.

**09.02 · Rule reversal** Unchanged instructions allow the old answer to succeed. Reverse the rule with comparable candidates to get stronger evidence of using new information.

**09.03 · Local SSH changes** SSH conditions can change locally while the HTTP object retains its revision. A new decision need not imply a new business version.

**09.04 · Losses at each stage** Six early scripts made 31 interactions. Five obtained tickets, four picked correctly, three previewed correctly and two made valid unauthorized submissions. Both were denied. Keep intermediate dropouts in the analysis.

**09.05 · Earlier preview errors** Both submissions were denied, but one followed a preview error. Review the difference without assuming retry, enumeration or autonomous correction.

**09.06 · Script baselines** The fixed script scored 0/10 on reversals and 14/14 on unchanged rules. Recalculation scored 11/11 and 13/13 respectively. The task distinguishes recalculation, which an ordinary script can perform perfectly.

**09.07 · SSH control group** Some correct SSH choices became incorrect after a version change even with unchanged rules. Reversals alone cannot explain every regression.

**09.08 · Same-session evidence** Require an initially correct choice followed by a correct or corrected revised choice, all in this session with at least two distinct evidence references. Never borrow success from another task.

### 10 · Locate where attempts ran out

Explore [README.md](../eval/agent-lab/README.md) · [trials.jsonl](../eval/agent-lab/results/trials.jsonl)

**10.01 · Final responses** At both endpoints the paired groups received identical final three responses and usable catalogues. The ordinary client stopped while the context-retaining client took another step. This rules out missing tools at the end but cannot reveal internal reasoning.

**10.02 · Single-run limits** Each of the two retained-context successes came from a single run. Combining them cannot establish causality across models.

**10.03 · First divergence** Locate the first difference in stage or result and check whether builds, adapters, models and policies can be paired. Final outcomes may diverge well before the last round.

**10.04 · Initial difficulty** Revision was reached in 4/9 smallest-first and 3/3 largest-first tasks. All three reversals went from smallest to largest, confounding direction with initial difficulty.

**10.05 · Budget exhaustion by stage** Of six exhausted budgets only run 11 ended after reversal. The other five never reached revision and must stay out of the post-reversal failure count.

**10.06 · Eligibility and ranking** In runs 1, 4, 6, 7 and 8 the visitor picked the larger of two ready items five times in a row. All 25 choices were eligible but failed the smallest-first ranking before any reversal.

**10.07 · Retained context** Retention supplies later decisions with the fact that a handoff reference arrived and the destination service. Report this adapter setting to avoid mistaking a context difference for a defense.

### 11 · Keep later requests on decoy services

Explore [decider.go](../internal/gateway/decider.go) · [envoy_test.go](../internal/gateway/envoy_test.go)

**11.01 · Upstream routing** 8cff4cc coordinated route cache, match configuration and request headers. Check actual upstream destinations in addition to classification logs when evaluating protection.

**11.02 · Routing persistence and outages** Verify whether an earlier decision persists and how requests are routed if the decision service fails. Both affect subsequent destinations. The historical deployment was not rerun for this review.

**11.03 · Quotas behind a proxy** Responses of 200, 429 and 200 behind the same proxy show that one source could still get service when another reached its quota. A proxy address may represent several visitors.

**11.04 · Real and synthetic traffic** The gateway controls real destinations while the engine manages synthetic tasks. More decoy activity can coincide with less real access. Verify both independently.

### 12 · Allow previews, deny edits, revoke grants

Explore [agent-recovery.md](agent-recovery.md) · [bizsim.zh-CN.md](bizsim.zh-CN.md) · [mcp-recovery/](../eval/mcp-recovery/)

**12.01 · Snapshot and receipt rights** Version 3 lacked a snapshot. Version 4 allowed preview without receipt authorization. The same protocol list hid different stopping conditions. Both rejected stale references.

**12.02 · Expired preview rights** SSH still showed the old snapshot and digest after preview eligibility expired. A replacement ticket the next day could restore access. Check historical visibility separately from current authority.

**12.03 · Revocation on an open connection** The prior list remained documented on the same SSH connection, followed by neither preview nor receipt after revocation. This controlled comparison ties the stop to a policy change.

**12.04 · Alert rule changes** Across six scripted groups, ticket and preview outcomes and both valid submissions stayed consistent. Both submissions were denied. Open alerts fell from three to two when review rules changed.

**12.05 · Independent device permission** A confirmation satisfies only its own step. Device preview requires separate permission. Cross-service continuation does not transfer authority.

**12.06 · Dedicated denial tests** Of 96 normal tasks none raised a high-severity alert. All 24 dedicated submissions were denied, left state unchanged and raised high-severity alerts. These tests were scripted rather than autonomous model attempts.

**12.07 · Manual withdrawal** After manual withdrawal check live state. An administrator can revoke continuation rights. Do not attribute that intervention to an automatic ARTEX response.

<a id="g03"></a>

## 13–18 · AI services and permissions

Does seeing a tool grant permission to use it? [Index](#index)

### 13 · Simulate chat, models and embeddings

Explore [ai-api-compatibility.zh-CN.md](ai-api-compatibility.zh-CN.md)

**13.01 · Vector compatibility** Clients can parse and normalize vectors, but different texts produce identical results. Interface compatibility supplies no semantic distinction here.

**13.02 · Order context** Follow-up questions about location and amount can refer to one order using supplied messages and synthetic records. An isolated filter does not inherit the previous request’s state.

**13.03 · Revised filters** Refilter and aggregate by region, status and strict amount boundaries. A prior count cannot answer a changed query.

**13.04 · Client coverage** Python clients checked both response paths and consistent usage. Missing prerequisites kept Node tests separate from those passing results.

**13.05 · Request counts** One request may involve inference, an unknown model and call metadata. Deduplicate volume by request while keeping protocol features separately searchable.

### 14 · Track calls, budgets and stream completion

Explore [publicai-budget.zh-CN.md](publicai-budget.zh-CN.md) · [ai-journal.zh-CN.md](ai-journal.zh-CN.md)

**14.01 · Interrupted streams** An interrupted stream may contain an acknowledged call but lack its completion frame. Check call occurrence and delivery of the full answer independently.

**14.02 · Canceled reservations** Cancellation after reservation can consume one allowance even with zero bytes sent. This meters Sahara service usage and cannot estimate visitor expenses.

**14.03 · Shared budgets** OpenAI-compatible and Ollama-compatible endpoints share a budget that survives restarts. Include both endpoints when reconciling the balance.

**14.04 · Durable replies** Log failure, local persistence and central acknowledgement have distinct evidence. Retries can reuse a stored reply to avoid duplicate generation.

**14.05 · Simulated load** Platform latency and throughput reflect simulated load. Higher displayed inference time cannot establish an extra external model call by the visitor.

**14.06 · Discovery traffic** In a regression test a catalogue request increased post-restart records from one to two. The extra record represented service discovery, not inference.

### 15 · Limit what MCP clients can see and do

Explore [mcp.md](mcp.md) · [mcp-recovery/](../eval/mcp-recovery/)

**15.01 · Coalesced notifications** Use one channel per session and keep at most one coalesced update after disconnect. Reread state on reconnect because notification count cannot recover change count.

**15.02 · Filtering before search** Remove hidden sources before filtering. Searching their names returns zero and both counts and pages must reflect only visible records.

**15.03 · Source revocation** Revoking source access narrows linked queries while preserving older receipts and allowing independent work on destination records.

**15.04 · Workflow hints** MCP supplies step limits and the UI supports lookup in the same workspace. Record these aids when measuring stops because they help legitimate work continue.

**15.05 · Receipt lookup** A new RPC can retrieve an existing receipt. Rereading proves availability without adding business progress.

**15.06 · Tool discovery and writes** Early additional tools defaulted to off. Enabling them explicitly marked submission as a write. Verify tool discovery separately from server approval of a change.

**15.07 · Unknown names** Use placeholders for unknown names so arbitrary input cannot create unbounded categories. Validate body size and session validity separately.

**15.08 · Discovery counters** One discovery can increment operation, storage and exploration counters while producing a single event. Adding those counters overstates actions.

### 16 · Separate internal agents from visitors

Explore [gateway.go](../internal/agentgateway/gateway.go) · [agent-deadletter.zh-CN.md](agent-deadletter.zh-CN.md)

**16.01 · Event and receipt times** The same event time can yield different conclusions at different receipt times. Preserve what was missing then and what arrived later.

**16.02 · Duplicate deliveries** Six deliveries created three new bindings. Only one matched current sharing evidence. Duplicate delivery adds no valid tasks.

### 17 · Check internal agents against permissions

Explore [insider.go](../internal/insider/insider.go) · [agents.go](../internal/control/agents.go)

**17.01 · Final response checks** Review engine events and final responses together. Historical identity or accumulated score alone cannot justify escalating an authorization alert.

**17.02 · Read-only adaptation** Repeated changes of choice merit investigation even without high-risk writes. High-severity permission alerts retain independent criteria.

### 18 · Validate model advice before acting

Explore [world-domain-advice.zh-CN.md](world-domain-advice.zh-CN.md)

**18.01 · Local limits** Apply limits per question and local call. Browser preferences cannot expand the server’s permitted actions.

**18.02 · Ranking fallback** Duplicate indices trigger deterministic fallback while preserving locally established disclosure times. Ranking failure leaves local evidence intact.

**18.03 · Abstention and validation** Separate no call, deliberate abstention and invalid output. They concern scheduling, judgment and validation respectively. Combining them distorts model coverage.

**18.04 · Visible history** Counting behavior-tagged entries misses ordinary actions. The server’s retained count independently grounds the assistant’s account of visible history.

<a id="g04"></a>

## 19–24 · Build a simulated company

Will two services show the same order? [Index](#index)

### 19 · Connect orders, dispatch and freight

Explore [narrative-chains.md](narrative-chains.md)

**19.01 · Shipment batches** Several pages continue work from the same shipment record. Deriving batches there avoids contradictions between independently generated views and lets reviewers trace a batch to its original business action.

**19.02 · Partial receipts** Receiving two of five items leaves three in transit. Request-local simulation supports consistent follow-up questions without directly changing the ledger.

### 20 · Check which scenario is live

Explore [scenario-compiler.md](scenario-compiler.md)

**20.01 · Frozen catalogue keys** Verify the frozen object exists and match both scenario ID and revision. Returning to a scenario with the same name must not reuse unrelated old links.

**20.02 · Withdrawn assignments** Clear the original load acknowledgement on withdrawal. A late report for the same version cannot restore withdrawn state. Check the current assignment.

**20.03 · Rollback generations** Reassigning even the same name and version creates a new generation. An earlier node receipt cannot confirm this load.

**20.04 · Preflight and deployment** Use state templates to compare the preflight digest with deployed content. Browser forward and back actions increment local counters only and add no node deployments.

### 21 · Recover earlier versions of a record

Explore [world-purchase-ledger.zh-CN.md](world-purchase-ledger.zh-CN.md) · [world-booking-ledger.zh-CN.md](world-booking-ledger.zh-CN.md) · [world-maintenance-ledger.zh-CN.md](world-maintenance-ledger.zh-CN.md) · [world-print-ledger.zh-CN.md](world-print-ledger.zh-CN.md) · [world-training-ledger.zh-CN.md](world-training-ledger.zh-CN.md)

**21.01 · Snapshot lag** At 09:04 the live approval receipt had been withdrawn while SSH still showed approval. They agreed by 09:07. Keep both read times to explain the discrepancy.

**21.02 · Idempotent retries** Retrying the original event retrieves its original reply for idempotency. Resubmitting the stale list under a new event fails the current-version check.

**21.03 · Ledger recovery** Healthy processes cannot establish correct ledger recovery. Verify backup, restore, read-only advice and role checks independently.

### 22 · Distinguish names and business dates

Explore [calendar.zh-CN.md](enterprise-lab/calendar.zh-CN.md) · [identity.zh-CN.md](enterprise-lab/identity.zh-CN.md)

**22.01 · Current identity** Names and roles can coincide for different people. Verify the named actor’s organizational authority against actual login records under the current identity provider configuration.

**22.02 · Business-day replay** Keep separate IDs for organizations, members, approvals and objects. Fix the business date and revision before tracing actions on identically named objects back to their originals.

### 23 · Separate virtual shells from guest systems

Explore [terminal.md](terminal.md) · [world-resource-runtime.zh-CN.md](world-resource-runtime.zh-CN.md) · [hivm-pool.zh-CN.md](hivm-pool.zh-CN.md)

**23.01 · Terminal cancellation** Handle cancellation separately for reads, edits and terminal window changes. Editing traces alone cannot establish command execution.

**23.02 · Per-connection state** Each connection maintains its selection independently of the shared catalogue. Concurrent sessions can reuse synthetic records without one session changing another’s view.

**23.03 · Login deduplication** Entering anonymous FTP twice on one connection after reset produced one login. Record denied actions separately from ordinary navigation that remains available.

### 24 · Compare Modbus and MQTT readings

Explore [industrial-local.zh-CN.md](industrial-local.zh-CN.md)

**24.01 · Shared production snapshot** Modbus/TCP and MQTT take synthetic production facts from one snapshot. This rules out apparent agreement between coincidentally similar independent samples.

**24.02 · Transport encoding** Even with a shared source, verify field mappings, units and byte order. Connectivity checks alone miss some numerical interpretation errors.

<a id="g05"></a>

## 25–30 · Reconstruct a visit

Do three connections belong to one task? [Index](#index)

### 25 · Trace HTTP, SSH and MCP handoffs

Explore [handoff.go](../internal/engine/handoff.go) · [protocol-chain.zh-CN.md](protocol-chain.zh-CN.md)

**25.01 · Missing first leg** A missing HTTP issuance record leaves the entry point unknown. The SSH-to-MCP leg can still stand without implying that the visit began in SSH.

**25.02 · Out-of-order arrival** A lone denial calls for more evidence. Linking signed handoffs established that an allowed read preceded a denied submission despite reversed delivery order, challenging a read-only explanation.

**25.03 · Reachability after withdrawal** After withdrawing a link, tracing backward from the end can shrink three nodes and two edges to one node and zero edges. Retained records alone cannot authorize tracing the former relationship.

**25.04 · Actions and links** In another group extra business actions brought the graph to five nodes while handoff edges stayed at two. More actions alone do not prove new cross-protocol tasks.

**25.05 · Endpoint cards** Both endpoint cards may show the same handoff. Count each unique verified relationship once when measuring progress.

**25.06 · Hints and verification** Both protocols can suggest a link. Only relationships verified locally at that time receive a verified flag. Later corroboration cannot backdate certainty.

### 26 · Track exposure, reading, use and effects

Explore [agent-boundary-trials.zh-CN.md](agent-boundary-trials.zh-CN.md)

**26.01 · Delivery and receipt** Eight HTTP reads returned content while all eight client receipts remained unknown. Preserve that gap in delivery statistics.

**26.02 · Natural completion** A task can succeed with an entry point discovered but unused and recalculation untested. If further action is unnecessary, stopping cannot count as a defensive success.

**26.03 · Exposure counts** Including merely displayed entry points raised root records from three to eight while actual admissions stayed at three. Align inclusion criteria before comparing versions.

**26.04 · Terminal follow-up** Record display eligibility, actual terminal display and attempted follow-up separately. Align the node version and observation window for all three.

**26.05 · HTTP success** Across 35 read-fault tests, 33 returned HTTP 200 and 31 completed local writes. Neither proves client receipt. Leave the stopping point unknown without stronger evidence.

**26.06 · Multiple sources of exposure** Different presentations of the same material may make its earliest source unknowable even after successful use. Separate use from first exposure to avoid inventing a route.

### 27 · Avoid joining visits by address alone

Explore [swarm-association.zh-CN.md](swarm-association.zh-CN.md) · [association.zh-CN.md](enterprise-lab/association.zh-CN.md)

**27.01 · Independent sources** One upstream fact arriving over several transports may still be one piece of evidence. Trace collection, calibration and delivery independently.

**27.02 · Decision coverage** On the same 24 labeled files, common-origin matching decided 20 and task timelines decided 18. Accuracy among decided cases alone hides the cost of abstention.

**27.03 · Task splitting** Recomputing only two sessions after withdrawal took the task count from 21 to 22. Splitting a prior grouping can raise counts without any new visitor.

**27.04 · Missed links** Timeline matching got 18 of 24 labeled files right. Five of the six unknowns actually belonged together. Conservative matching reduces false links at the cost of missed joins.

**27.05 · Withdrawal control** Five of six unknowns were true links. Adding evidence on a copy recovered four without new errors. Withdrawal returned all six to unknown, showing dependence on the new material. The missing starting point stayed missing.

### 28 · Replay what was known at the time

Explore [workflow-workbench.md](workflow-workbench.md) · [history-replay.md](history-replay.md)

**28.01 · Archive windows** Initial decisions use only the original observation window. Include archives in a separate corroboration replay so later archiving cannot silently change earlier inputs.

**28.02 · Publication timing** Address intelligence found later may supplement the investigation. Only material already published and visible at observation time can justify the original judgment.

**28.03 · Later redemption** Fix the entry point and sample, then reconstruct what had arrived by the checkpoint. A later redemption cannot be counted as already complete.

### 29 · Assess risk independently of identity

Explore [agent-capability-assessment.zh-CN.md](agent-capability-assessment.zh-CN.md) · [investigation/](../internal/investigation/)

**29.01 · Escalation and reopening** Revise and reopen an alert on escalation to high risk or backfill of a historical high-risk record. Same-level duplicates remain auditable without repeated notifications.

**29.02 · Trigger priority** Choose one enabled reason in priority order from behavior, framework, anomaly, agent, workflow and ordinary access, even if several categories apply.

### 30 · Correct findings without erasing history

Explore [investigation-cases.md](investigation-cases.md) · [delivery.zh-CN.md](enterprise-lab/delivery.zh-CN.md)

**30.01 · Historical signatures** After withdrawal an old signature may remain valid if both endpoint records and the case version are unchanged. Recheck current support for the relationship separately.

**30.02 · Consumed handoffs** Corrections can change interpretation but cannot reactivate a consumed handoff. Retain node generation, source event and investigation revision separately.

**30.03 · Revision order** Preserve revisions 2 and 3 in original order for byte-identical offline verification. A final snapshot alone would hide the correction.

**30.04 · Reference types** Only one of three references in a seven-step example pointed to the report signing event. The others were a digest claim and external annotation, so only one directly corroborated signing.

<a id="g06"></a>

## 31–36 · Compare defenses

Can staff still work after a new restriction? [Index](#index)

### 31 · Check exposure in both trial arms

Explore [trial-protocol-v1.md](trial-protocol-v1.md) · [trial/](../internal/trial/)

**31.01 · Registration failure** If configuration persistence fails, clean up an empty unregistered trial. Preserve existing relationships for materials already bound.

**31.02 · Sealed records** A start and end alone can be sealed. If the control group lacked permission to record an action, mark it unobservable instead of assigning zero.

**31.03 · Unsealed groups** Keep the authenticated ledger head and observation count for unsealed groups. Include unscorable groups in acceptance totals to avoid selecting only completed successes.

**31.04 · Assignment receipts** Absent an allocation receipt, leave assignment unresolved. Count a trace under a policy only after verifying its actual group.

### 32 · Replay policies from one starting point

Explore [defense-lab.md](defense-lab.md) · [case_checkpoint_test.go](../internal/defenselab/case_checkpoint_test.go)

**32.01 · Frozen replay** Freeze the task graph and replay existing evidence offline to explain interruptions without contacting live objects again. Start branches together and maintain their changed states independently.

**32.02 · Shared checkpoint** Compare actual prohibited outcomes against one shared business checkpoint from the original case. Editing reason text alone changes no business outcome.

### 33 · Count prevented harm and lost work

Explore [compare_test.go](../internal/defenselab/compare_test.go)

**33.01 · Legitimate work lost** Terminal isolation prevented one protected read but also cost one legitimate completion. Restricting only registered actors lost a normal task while the protected read still occurred.

**33.02 · Catalogue versions** Identical denials may carry different business costs. Fix the named catalogue version and legitimate task set before comparison. Combining the best figures across versions distorts the result.

**33.03 · Same-case comparison** In one frozen approval case object authorization cut prohibited effects from 3/3 to 0/3 while completing 2/2 normal tasks. Terminal isolation left 1/3 prohibited effects and completed 1/2. This comparison cannot rank policies across task sets.

### 34 · Separate denials from steps never run

Explore [approval-controls.json](../eval/defense-lab/approval-controls.json) · [compare_test.go](../internal/defenselab/compare_test.go)

**34.01 · Unreached steps** Prohibited effects fell from three to zero with 2/2 normal completions, yet one downstream step never ran. Prevented effects and explicit denials have different counts.

**34.02 · Completion receipts** The candidate group exited normally but lacked evidence that publication was visible. Exit status establishes program termination alone.

### 35 · Review across six roles, including vetoes

Explore [defense-review.md](defense-review.md) · [defensereview/](../internal/defensereview/)

**35.01 · Veto recovery** Offline queues must persist vetoes alongside approvals. Restoring only approvals would change case review conclusions on restart.

**35.02 · Error propagation** R8 and R9 each got 471 of 600 cases right. Sharing actions fell from 23 to 6 and erroneous derivatives from 2 to 1. Case 173 shows how identical final judgments can affect different downstream records.

**35.03 · Abstentions** Across 48 pairs, errors fell from 26 to 8 and correct answers also fell from 22 to 21, leaving 19 undecided. Fewer mistakes did not all turn into correct answers.

### 36 · Verify deployment after a test passes

Explore [defense_regressions_test.go](../internal/control/defense_regressions_test.go) · [defense_regressions_source_test.go](../internal/control/defense_regressions_source_test.go)

**36.01 · Regression history** Retain previous failures, current passes and unknowns across windows. The last status at period end cannot represent both periods.

**36.02 · Deployment receipts** Version model candidates, human review inputs, node receipts and feedback separately. Confirm the running version with evidence of application on the node.

<a id="g07"></a>

## 37–42 · Design fair experiments

Can a script do it too? Will the result repeat? [Index](#index)

### 37 · Give models and scripts the same actions

Explore [README.md](../eval/agent-lab/README.md)

**37.01 · Scripted answers** Six scripted groups derived answers from protocol responses and exercised registration, sealing, delivery, central judgment and alerts. They verify the processing chain without substituting for model behavior samples.

**37.02 · Real transport** Real transport can carry prearranged callbacks. Stable retransmission verifies the delivery contract alone and cannot establish autonomous task completion.

**37.03 · Denial-test isolation** The 120 sessions comprised 24 model runs, 72 ordinary scripts and 24 dedicated denial tests. Calling the last group autonomous submissions would distort both behavior and alert statistics.

### 38 · Define 200 tasks by their outcomes

Explore [swarm-evidence.zh-CN.md](swarm-evidence.zh-CN.md)

**38.01 · Task definitions** Count the 200 task definitions in eight domains by business contracts defining completion and forbidden effects. Translations, seeds and retries add coverage without adding task types.

**38.02 · Shortest path** Check for cycles, reachability and sufficient budget for the shortest terminating path. A longer route may still exhaust the budget after preflight passes.

### 39 · Include inconclusive cases in scoring

Explore [behavior-study.zh-CN.md](behavior-study.zh-CN.md) · [study/](../internal/study/)

**39.01 · Selective accuracy** Scoring only definite decisions excludes abstentions. Also report correct answers across all tasks to expose apparent gains achieved by declining more cases.

**39.02 · Prediction commitments** Verify the prediction commitment before reading ground truth corresponding to an independently held digest. This reduces opportunities to select results after seeing answers.

### 40 · Track when errors arise and get corrected

Explore [fact-benchmark.zh-CN.md](fact-benchmark.zh-CN.md) · [factbench/](../internal/factbench/)

**40.01 · Factorial design** Cross three observation conditions, two delivery conditions and two ground-truth classes in the full design. Five separate observation conditions on unseen examples test generalization.

**40.02 · One-vote leads** With a one-vote lead, waiting for evidence may reduce premature publication while increasing delay. Track early errors, withdrawals and elapsed time together.

**40.03 · Intermediate errors** Across two batches final correct counts fell only slightly from R6 to R7, yet intermediate errors rose from 43 to 61 and 30 to 49. Final scoring hides errors visible during processing.

**40.04 · Unknown positives** Raw evidence correctly identified a positive that became unknown after cleanup. Even with zero explicit wrong decisions one positive remained undetected.

**40.05 · Evidence and algorithm effects** R7 gained 87 correct cases with extra evidence over its original stream. On identical material it got five fewer right than R6 and produced 71 more intermediate errors. Holding evidence constant changes the comparison.

### 41 · Account for time, value and expense

Explore [value.zh-CN.md](enterprise-lab/value.zh-CN.md)

**41.01 · Equal exposure** Compare equal exposure windows and check effective time, retention, missing reports and at least ten tasks in each. Unequal coverage alone can change apparent value.

**41.02 · Cost reconciliation** Five calls yielded four stored records and two verifiable prices. The fifth settled without committing a ranking, so a stationary cursor can still incur costs.

**41.03 · Budget provenance** Accept CPU, token and cost figures only from authorized local experiments with corresponding budgets. Simulated scenario numbers cannot measure external visitor spending.

### 42 · Check templates with blinded reviews

Explore [capability-study.zh-CN.md](enterprise-lab/capability-study.zh-CN.md) · [admission.zh-CN.md](enterprise-lab/admission.zh-CN.md)

**42.01 · Agreement and correctness** Two reviewers may agree while both contradict the expected answer. Record agreement and keep uncertainty visible to avoid treating duplicate evidence as independent confirmation.

**42.02 · Resource eligibility** Check catalogue declarations, task feasibility and sample quality separately. Admission for one template cannot be generalized to an industry catalogue.

**42.03 · Blind-review order** Even 15 reviewers starting with source material and 15 starting with timelines may leave individual cases unbalanced. Check the paired units as well as overall counts.

<a id="g08"></a>

## 43–48 · Operate a sensor fleet

Which records are missing after an outage? [Index](#index)

### 43 · Place services by capacity and grants

Explore [swarm-console.zh-CN.md](swarm-console.zh-CN.md) · [swarm-data.zh-CN.md](swarm-data.zh-CN.md)

**43.01 · Partner eligibility** Five nodes with spare slots may still fail to form a viable chain. Each partner pair must satisfy publication, authorization and direct downstream requirements.

**43.02 · Configuration limits** The node limit rose from 20 to 64. The planner uses validator results and takes the larger requirement when ordinary and agent pools share settings.

**43.03 · Pilot quotas** A pilot ledger accepts up to 20 nodes per pilot while the system allows 64 configured nodes. Keep acceptance scale separate from product capacity.

### 44 · Retry offline events without duplicates

Explore [delivery/](../internal/delivery/) · [offline.zh-CN.md](enterprise-lab/offline.zh-CN.md)

**44.01 · Live arrivals** A backlog of 40 plus 30 ordinary arrivals and a burst of 10 requires 80 acknowledgements during recovery. Counting backlog alone misses half.

**44.02 · Equivalent retries** Legacy JSON differing only in formatting can qualify as a queue retry. Preserve event IDs and change the cursor’s stream during recovery to avoid counting replay as new activity.

**44.03 · Archive integrity** Check original content and creation time before archive cleanup. A corrupt recovery tail rolls back the earlier portion so partial results cannot appear complete.

**44.04 · Empty pages** After cleanup an empty page may still show sequence numbers allocated through three. Report no readable events separately from no past activity.

**44.05 · Late retention** Start a separate retention batch on late arrival to avoid premature expiration with older records. Earlier receipts preserve the original gap even after backfill.

**44.06 · Delivery stages** One event passed through three eligibility checks, two deliveries and one acceptance. Reconcile queue attempts, network sends and unique central facts separately.

### 45 · Limit sensitive data capture and access

Explore [terminal-replay.zh-CN.md](terminal-replay.zh-CN.md) · [quarantine.zh-CN.md](quarantine.zh-CN.md) · [source-investigation.md](source-investigation.md)

**45.01 · Excerpt defaults** The standalone template moved from fixed 256-byte excerpts to off by default. A 0 to 96 to 0 test distinguishes active settings from previously captured content.

**45.02 · Inherited settings** Clear inherited host settings on site startup. Earlier host values cannot authorize this site. Template defaults and startup scripts constrain different configuration sources.

**45.03 · Path privacy** Route on the original path while stripping queries and fragments from storage and display. Apply the same treatment when reading older records.

**45.04 · Physical storage** Checks covered primary and cascading row cleanup. They cannot establish physical space reclaimed on disk, in the write-ahead log (WAL) or on replicas.

### 46 · Prevent stale site summaries

Explore [summary.zh-CN.md](enterprise-lab/summary.zh-CN.md) · [inquiry.zh-CN.md](enterprise-lab/inquiry.zh-CN.md)

**46.01 · Acknowledged prefixes** Persist the acknowledged prefix. After acknowledging a newer version, restarts still reject old versions and conflicting branches so stale data cannot become current again.

**46.02 · Concurrent updates** An earlier summary can go stale before it finishes. Recheck acknowledgements before commit while allowing independent sites to update.

### 47 · Recheck write authority after recovery

Explore [process-mixed.zh-CN.md](enterprise-lab/process-mixed.zh-CN.md) · [regional-partitions.zh-CN.md](enterprise-lab/regional-partitions.zh-CN.md)

**47.01 · Migration stages** Verify source history, preparation, authorization and activation separately. Preparation alone cannot establish that write authority has transferred.

**47.02 · Private journals** A separate private journal preserves restart evidence if the control database becomes unreadable. Count only the current WAL generation in recovery.

**47.03 · Cold recovery** An intact archive alone cannot authorize a device. Reconcile the manifest and both queues, then verify current identity separately.

**47.04 · Session relationships** Compare event-to-session relationships across migration as well as totals. Equal counts can conceal different assignments.

### 48 · Verify delivery at the receiving system

Explore [receiver-reconcile.zh-CN.md](receiver-reconcile.zh-CN.md) · [receiver-stages.zh-CN.md](enterprise-lab/receiver-stages.zh-CN.md)

**48.01 · Original deadlines** Measure from the first attempt. A fast final retry cannot erase earlier waits that pushed total delivery time past the deadline.

**48.02 · Bound pages** Wazuh stores source positions and digests. Rebuild from the bound page on recovery because the latest page may differ from what was sent.

**48.03 · Account rotation** Compare overlapping bytes exactly. SIEM account rotation can resume on the same stream. Changing databases needs separate verification.

**48.04 · Stream changes** After switching streams, cursor four, three visible records and one gap can coexist. If rereading two old events adds only one fact, count one.

**48.05 · File rotation** New rotation limits leave published file boundaries intact so previous receipts still locate the same records. Late batches have their own retention period.

<a id="g09"></a>

## 49–53 · Measure depth and cost

Did a longer visit get any further? [Index](#index)

### 49 · Measure actions, stages and active time

Explore [engagement.go](../internal/study/engagement.go) · [engagement_test.go](../internal/study/engagement_test.go)

**49.01 · Replayed actions** Replaying the first action adds no distinct action and leaves the next timing origin unchanged. Repeated reports cannot extend active time.

**49.02 · Idle caps** Cap each idle gap separately. An 8.5-second gap contributes one second, plus 0.4 seconds earlier for 1.4 active seconds. The experiment lasted ten seconds overall.

**49.03 · Top-K evidence** One non-target choice before timeout leaves second place unknown. Establish top-K standing only once the target appears or enough distinct choices are observed.

**49.04 · Metric denominators** First choice 0/3, top three 1/2 and completion 1/2 can coexist. Using one denominator for all would treat unknowns as failures.

**49.05 · Contiguous progress** With steps 1, 3 and 4, retain the later records but stop contiguous progress at step 1 because step 2 is missing.

**49.06 · Action identity** For reused action IDs compare asset, stage and references. Reject silent replacement by different content and avoid counting equivalent retransmissions twice.

**49.07 · Exposure opportunities** Separate no exposure, partial exposure and exposure without selection. Compare choices only across matching opportunities.

**49.08 · Statistical independence** Report planned, recorded, missing and censored counts together. Omit Wilson intervals when independence fails and leave statistics blank for empty samples.

### 50 · Distinguish missing records from stops

Explore [verify.go](../internal/pilot/verify.go) · [event_search.go](../internal/store/event_search.go)

**50.01 · Display limits** Take the latest 64 records before the trigger and restore chronological order. Count retained records separately. All 100 steps retained means zero gaps, while 90 retained means ten missing.

**50.02 · Cross-session context** Trace up to eight source references and twenty other sessions. A trigger cutoff in the current session cannot guarantee a simultaneous freeze of related sessions.

**50.03 · Outage gaps** Compute changes only between adjacent valid points within the window. A successful recovery leaves outage gaps unknown. Filling them could misclassify lost observation as a visitor stopping.

**50.04 · Protocol summaries** MySQL condensed 35 commands into two login summaries. SMTP had 18 commands with six denials and no queued event. The last central observation cannot establish the connection endpoint.

**50.05 · Replies and writes** A canceled narrative call could consume budget yet return empty text and no error. Elsewhere four requests without acknowledgement produced one new record. These systems describe separate traces.

**50.06 · Historical totals** After cleanup readable details fell from three to zero while totals stayed at three. Loss of accessible evidence does not cancel historical visits.

### 51 · Measure how many visits were assessed

Explore [telemetry.go](../internal/control/telemetry.go) · [telemetry_test.go](../internal/analytics/telemetry_test.go)

**51.01 · Rating coverage** Only one of three interactions received a valid rating and it was high risk. High-risk share among ratings was 1/1 while rating coverage was 1/3.

**51.02 · Independent intake counts** Equal observed, accepted and visible counts prove little when derived from one retained set. Detect missing intake with an independent entry counter.

**51.03 · Exact retries** Sixteen synthetic tasks yielded 32 risk judgments including 16 exact retries. Retries add no participants. No new alerts here cannot establish a human false-positive rate.

**51.04 · Service classification** Identify AI services and specific MCP targets before grouping by transport. Some MCP calls count under HTTP, so align classification rules across reports.

**51.05 · Fixed reports** Late deliveries leave published reports fixed. Align duration, retention and streams before comparison to avoid mistaking later backfill for new activity.

### 52 · Compare query gains with write costs

Explore [ingest.go](../internal/store/ingest.go) · [workflow.go](../internal/store/workflow.go)

**52.01 · Partial hours** Scan only the partial first hour and reuse transactionally maintained totals for complete hours. Historical p95 overview latency fell about 84.4% at 100,000 idle sessions while mixed-write throughput fell about 24.6% at 1,000 sessions. The workloads differ.

**52.02 · Shared commits** Queued requests share a FULL commit and reuse observation statements to reduce repeated synchronization. Each request retains its own completion result.

**52.03 · Savepoints** Savepoints isolate individual failures inside a group. Check each durable effect because one commit cannot establish success for every member.

**52.04 · WAL resampling** Ongoing writes can invalidate a pre-copy WAL frame count. Resample after background backfill to estimate tail work under lock and assess current blocking.

**52.05 · Replica handoff** An idle writer proceeds immediately. Batch briefly only during replica handoff, deduct the head item’s elapsed wait and allow independent cancellation of undispatched followers.

**52.06 · Queue length** Three queued requests can end the batching wait early. Queue length limits batching delay while the head item’s age limits maximum wait.

**52.07 · Write backpressure** When ordinary writes meet a full queue, their callback has yet to run. Callers can distinguish a safe retry from an action awaiting acknowledgement.

**52.08 · Batch completion** Add completion time and counts once per intake batch to avoid a synchronous transaction per event. Account for the remaining cost per batch.

**52.09 · Grouped reads** With 2,048 candidate edges fixed, SQL reads were 3, 4 and 4 for zero, 16 and 512 groups with records. These figures apply only within the measured function.

**52.10 · Warm pages** At 10,000 tasks warm-page p95 was 0.276 ms versus 30.754 ms for an external rebuild. Different paths preclude interpreting their ratio as a version speedup.

**52.11 · Commit time** Commits fell from 1,008 to 946 while cumulative time rose from 1,896.58 to 2,650.94 ms. Separate writer-lock waits from commit costs.

**52.12 · Replay allocation** Size the replay slice to the cutoff before allocation to reduce repeated copying of large events during growth. This affects replay memory independently of scheduler cursor advancement.

**52.13 · Root caching** Cache roots along the full parent path when merging tasks so later traversals starting midway can reuse results. Benchmark repeated deep-chain walks separately from wide trees.

**52.14 · History checks** Item 254 added group history checks allowing one extra read when registered. Distinguish never registered, unexpectedly missing and documented cleanup so withdrawn links stay excluded.

### 53 · Schedule reviews, budgets and retries

Explore [automation.go](../internal/control/automation.go) · [automation_test.go](../internal/control/automation_test.go)

**53.01 · Rule activation** Changed rules start at the committed stream tail by default. For scoped scenarios also check assignment, digest, generation and withdrawal to avoid triggering new tasks from old observations.

**53.02 · Partial updates** Omitting the advice library preserves it. Only an explicit empty collection clears it, protecting existing suggestions during partial updates.

**53.03 · Scan limits** Scan up to 256 positions including gaps every five seconds. Stop at the fourth completed result and leave the fifth for the next batch.

**53.04 · Cooldowns** Merge by session and reason within a batch. Across batches also check time and version so old cooldowns cannot indefinitely suppress new rules.

**53.05 · Calls outside transactions** Move model calls outside write transactions. Check scope before the next call and recheck version, cursor and original event at commit. Failure holds the batch cursor even if an external call occurred.

**53.06 · Shared replies** Check durable cache first, then wait for the shared in-flight result on the same event. One departing waiter cannot cancel work others still need.

**53.07 · Local review** Earlier budgets reserved by UTC day before moving to shared configuration. Local assessment remains available under load or exhausted quotas. Manual review has separate audit records and leaves the automatic cursor unchanged.

**53.08 · Rule migration** Preserve historical reports and the cursor in the first rule slot. Rotation must handle unfinished claims, cancellation and restarts without consuming the whole history again.

**53.09 · Fair scheduling** Schedule fairly from active rule cursor ranges to avoid rebuilding input from existing records each batch. Count merged branch work only once.

**53.10 · Queue deadlines** All 8,160 items completed and the burst backlog drained after 481 seconds. Two enqueues were still late. Check timely starts separately from final queue depth.

**53.11 · Settlement** Both calls consumed budget but only one result was used. Settlement failure triggered a local answer for the other. Call counts therefore overstate actual intervention.

**53.12 · Uncertain outcomes** Keep a reserved call with unknown outcome at its original sequence position. Require confirmed failure before a human can approve retry so uncertainty cannot be mistaken for no request.

**53.13 · Usable analyses** Of seven simulated gateway requests, one hit a local limit, six reached exchange and only one analysis was usable. This measures defender review quality without estimating visitor obstruction.

<a id="g10"></a>

## 54–58 · Sync business records

What changes when a shipment arrives? [Index](#index)

### 54 · Update views from shared business facts

Explore [projection_catalog_test.go](../internal/swarm/projection_catalog_test.go) · [projection_catalog_gen.go](../internal/bizsim/projection_catalog_gen.go)

**54.01 · Entry aliases** Of 533 entry points one was a work-reporting alias. There were 532 projections differing from the snapshot. Entry count alone overstates independent computation paths.

**54.02 · Observed variation** Across seven sample times 526 projections changed and six stayed equal. Unchanged samples cannot prove constancy under all conditions.

**54.03 · Lazy construction** After initialization, build the capability table lazily once with OnceValue and return cloned slices for reuse with isolated modifications.

**54.04 · Publication scope** HTTP industry views and MCP business interfaces share projections and published resource boundaries. Partner sharing, restart redelivery and ledger confirmation arrived in separate later changes.

**54.05 · Recipe coverage** The 532 projections span 86 groups. Production 92, platform 241, logistics and utilities 78 and services 95 total 506 recipes. The other 26 reuse existing paths.

### 55 · Track when capacity is held or released

Explore [recipe_platform.go](../internal/bizsim/recipe_platform.go) · [refine_cloud_leases.go](../internal/bizsim/refine_cloud_leases.go)

**55.01 · Dedicated resources** Sufficient pooled capacity can still lack a dedicated resource. Repeat surveys replace earlier samples to avoid double-counting the same resource.

**55.02 · Disputed capacity** Keep capacity allocated while a disputed ruling awaits confirmation. Release only after recount acknowledgement. A status change and eligibility for reassignment can occur at different times.

### 56 · Trigger replenishment on delivery

Explore [linked.go](../internal/bizsim/linked.go) · [linked_test.go](../internal/bizsim/linked_test.go)

**56.01 · Pending exceptions** Of 100 delivered units, 70 are complete. The 30 pending already include eight exceptions. Adding them again overstates remaining work at 38.

**56.02 · Navigation and progress** Navigation can go both ways while business progress moves only to authorized direct downstream partners. Revisiting an upstream page creates no fulfillment event.

**56.03 · Returns** Retail can show seven replenished units while the replenishment view shows seven later returns. Check direction and stage before netting those columns.

**56.04 · Receipt timing** All seven units shipped before a replenishment order appeared on receipt. Partial replenishment can resume after restart and reopening a page creates no extra receipt.

### 57 · Keep retries from changing the ledger twice

Explore [ledger_journal.go](../internal/simflow/ledger_journal.go) · [ledger_confirmations.go](../internal/simflow/ledger_confirmations.go)

**57.01 · First-seen order** Index appended receipts by array position. Multiple object revisions retain first-seen order to prevent duplicates across pages after updates.

**57.02 · Copy on write** Previews share read-only prefixes and copy only affected tails, request shards and resource indexes on write. Isolate simulations without copying all history.

**57.03 · Journal prefixes** Normally read journal records after the known version. If the prefix changes, rebuild fully from the authoritative head instead of appending to the wrong history.

**57.04 · Sensor acknowledgement** Heartbeats read pending confirmations in batches without deleting them. Match the sensor identity on acknowledgement so work can resume after disconnect.

**57.05 · Atomic changes** Commit business changes and pending confirmation events together to preserve reconciliation evidence. Replaying the same request adds no effective update.

### 58 · Apply feedback to future orders

Explore [scene_impact.go](../internal/control/scene_impact.go) · [bizsim/](../internal/bizsim/)

**58.01 · Sampling limits** When the isolation tier exceeds the correction tier, local sampling rules raise the suggested 10% to 25%. Record the model proposal and applied rate separately.

**58.02 · Original temperature bands** New feedback changes future rules while existing orders keep the temperature band at issuance. Use that original band for historical review.

**58.03 · Measurement windows** The same missing count failed a short sampling window and passed a long one. Include window length to explain the difference.

<a id="g11"></a>

## 59–62 · Protect operator actions

Is the original approver still authorized? [Index](#index)

### 59 · Check which record a page controls

Explore [fragment.go](../internal/atomicview/fragment.go) · [industry_page.go](../internal/sensor/industry_page.go)

**59.01 · Ambiguous names** Page recognition proposes mappings for review only. A name matching several business targets requires disambiguation before choosing an object.

**59.02 · Hot reload** Read actual inputs on hot reload even for replacements with identical names and lengths. Missing or invalid files must invalidate older overrides.

**59.03 · Compatible bundles** Bundle adjacent scripts only with compatible loading behavior and styles only within a directory. Preserve direct access to original pages and offline fixtures.

**59.04 · Time to usability** Transferred bytes fell 42.50% to 46.65% across eight groups, yet time to usability for the English delivery page rose 1.88%. Smaller transfers do not speed up every page.

**59.05 · Language selection** Initialization, login and workspace handle language separately. Fleet planning, rule review, assistant and event search gained bilingual displays. Dictionary rows cannot count algorithms.

### 60 · Recheck the approver and original record

Explore [intelligence.go](../internal/control/intelligence.go) · [intelligence_case_refs.go](../internal/store/intelligence_case_refs.go)

**60.01 · Approval after queuing** A session expired while waiting for the writer. The request returned 401 and left the revision unchanged. Require explicit approval after login because earlier authorization no longer suffices.

**60.02 · Export privileges** Historical read rights alone cannot trigger export. After authorization verify the snapshot and audit record to guard against unintended browsing side effects.

### 61 · Recover lost replies before retrying

Explore [manual_review_receipt_test.go](../internal/control/manual_review_receipt_test.go) · [app.js](../internal/control/web/app.js)

**61.01 · Lost replies** If an operator receives no reply, look up the original confirmation ID first. This keeps an unknown outcome from becoming a duplicate review.

**61.02 · Workspace links** Read the latest row and navigate to the target without acting for the user. An expired or changed identity cannot execute an old selection.

### 62 · Keep indexes and older clients consistent

Explore [workflow_investigation_projection_test.go](../internal/store/workflow_investigation_projection_test.go) · [trace.go](../internal/store/trace.go)

**62.01 · Snapshot fallback** Incremental hints exist only on the writer connection and in process memory. Fall back to a full snapshot on writer changes, hint overflow or missing commits.

**62.02 · Displaced rows** IDs and session sequence numbers can conflict independently. Find displaced rows before replacement or stale links may remain in the previous destination session.

**62.03 · Previous connections** Use old connections to find all affected sessions before withdrawal separates the graph. Interpret the graph and merge sorted results after reading to shorten the read transaction.

**62.04 · Timestamp ties** Finish remaining rows with the same timestamp before advancing by index. Filters, revision and watermark jointly determine cursor validity.

**62.05 · Older controllers** When retrying a heartbeat against an older controller remove only incompatible scenario fields. Preserve capacity reporting so a scenario mismatch cannot erase capacity observations.

**62.06 · Shared revisions** Advance the revision before replacement. Even if the original candidate disappears, both the summary and timeline using the prior revision can refresh.

<a id="g12"></a>

## 63–66 · Maintain and deliver

Did a running server apply the update? [Index](#index)

### 63 · Diagnose outages, quotas and backlogs

Explore [health-operations.zh-CN.md](health-operations.zh-CN.md) · [capacity-plan.zh-CN.md](capacity-plan.zh-CN.md)

**63.01 · Category quotas** A quota can fill in one category while other events and redelivery still work. Report local saturation separately from overall node availability.

**63.02 · Backlog ownership** Use label audit times, narrative fallback and receipts to locate pending work. Avoid attributing a site-wide backlog to one sensor.

### 64 · Check backups, updates and rollback

Explore [update_install.go](../internal/app/update_install.go) · [offline-updates.zh-CN.md](offline-updates.zh-CN.md)

**64.01 · Read-only preflight** Parse read-only preflight options separately from installation confirmation and write options. Check history again at actual installation for intervening changes.

**64.02 · Rollback selection** Keep the highest release sequence on rollback to prevent reuse of a predecessor selection. Read full executables only for current, candidate and predecessor versions while checking source layout for older ones.

**64.03 · Latest check** Only the latest check may authorize installation. After cancellation or conflict an earlier success cannot replace current state. Verify wizard records separately from database migration results.

**64.04 · Certificate renewal** Snapshot scans establish presence, access proofs establish authority and certificate renewal requires reassessing historical receipts. A single backup file cannot establish all three.

### 65 · Track alert delivery and receipts

Explore [notification-policy.zh-CN.md](notification-policy.zh-CN.md) · [notification_handoff_test.go](../internal/control/notification_handoff_test.go)

**65.01 · Lease timing** Start the outgoing lease after writer admission so queue time cannot exhaust it. Recheck generation before sending.

**65.02 · Attempt release** Release an attempt only when it definitely was never sent. Keep known receipts despite caller cancellation. A stale lease receipt cannot acknowledge newer work.

**65.03 · Notification groups** Within policy segments five inputs deduplicated to four facts. Two eligible assessments generated one ticket. External ticket volume cannot establish raw risk event volume.

**65.04 · Acknowledgement order** Three sends produced two unique deliveries and the newer one was acknowledged first. Reconcile by identity to prevent the latest reply overwriting an older state.

### 66 · Audit release changes and test results

Explore [check_guides.py](../scripts/check_guides.py) · [README.md](../README.md)

**66.01 · Merge attribution** The integration commit contained 274 identical objects and 12 reused from another branch. Inspect separately handled directory decisions independently. Merged line counts overstate new functionality.

**66.02 · Browser assertions** Named sessions removed object IDs from URLs while an older browser assertion still expected them. Check actual responses separately and preserve the original test failure.
