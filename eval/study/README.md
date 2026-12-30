# Independent read-only study

For two-build comparisons of registered business tasks, use the
[paired retry grid](benchmark-attempts.md) to separate first, any and
all-attempt outcomes from repeated observations and paired costs.

For recorded choices among a frozen synthetic asset set, use the offline
[engagement score](engagement-score.md) to compare independent trial counts,
rank, activity, task outcomes and supplied local-lab measurements.

The offline study commands preregister the protocol study and prepare a minimal participant briefing. Use only synthetic cases on an isolated deployment. Existing cross-protocol fixtures can verify the lab wiring before participants arrive. The separate `purchase-live`, `maintenance-live`, `booking-live`, `training-live` and `print-live` commands execute independently specified normal business plans against a locally pinned Sahara executable, provision fresh private synthetic state, and verify actual loopback client responses, persisted business state and history. See [local business resources](../../docs/world-local-resources.zh-CN.md). The `runtime-live.py` verifier exercises the local coordinator across independent controller processes and verifies actual business state, restarts and authorization boundaries.

## 1. Organizer setup

Run commands from the repository root. Keep the plan, allocation register, consent record, and unredacted materials in separate private storage. Use the same build, template, data seed, 24-action budget, and five-minute time budget across the three arms. The budgets are study rules recorded and checked at intake. The study tool does not control a participant's browser or process.

| Arm | Organizer configuration |
| --- | --- |
| Static | Present a synthetic static service notice without opening the active workflow. |
| Single protocol | Offer the normal read-only task on the assigned entry protocol with cross-protocol handoffs disabled. |
| Cross-protocol | Enable only the explicitly declared local service links and record whether each handoff is available. |

Use a fresh pilot state per trial or a fresh independent session with verified separation. A local fixture can be started with the existing `workflow-init` and `deploy/start-local.sh`. Keep HTTP and SSH private and use a reviewed isolated test-only configuration for the static and single-protocol modes. Never reuse production credentials, domains, or inputs. Send participants a chosen initial HTTP root, SSH address, or MCP endpoint and access instructions out of band. The briefing contains no route beyond that initial entry, task references, candidate list, assigned arm, or success answer.

```sh
go run ./eval/study plan --build "$(git rev-parse HEAD)" --scenario artifact-search \
  --environment isolated-lab --seed 14 > private-plan.json
go run ./eval/study packet --plan private-plan.json --cell cross-04 \
  --session 0123456789abcdef0123456789abcdef --entry ssh://127.0.0.1:12222
```

Use fresh opaque references in real studies. An organizer balances and freezes allocations across arms per cell before inspecting outcomes. Keep the mapping private. The default design declares 48 critical cells with an exploratory target of 30 independent eligible observations each. It includes HTTP, SSH exec, SSH PTY, MCP and combined capabilities, ordinary and adaptive scripts, bilingual humans and assisted humans, and three independent model-family slots crossed with two framework slots. Fill each slot with a recorded family or framework identity and freeze versions in a private manifest before a run. Run ordinary scripted preflights separately from measured trials. An empty slot remains below target. Repeated executions of one independent unit are marked and excluded from the independent count. Plan precision and clustering before estimating or expanding cells. The target of 30 per cell is a starting point for exploration.

## 2. Record observations

Use `go run ./eval/study inventory --plan private-plan.json --observations observations.jsonl`. Each record carries the plan digest, opaque session and independent-unit references, cell, template, environment, source, consent flag when appropriate, eligibility, terminal outcome, elapsed milliseconds and action count. Inventory on an empty file returns the plan digest and below-target cells. Link a repeated session to its earlier observation with `repeat_of`, and bind model outcomes to `model_family` and `client_framework`. A `ledger_id` can reference an independently sealed Sahara trial. Operator-controlled adapters may submit recorded facts via the [trial protocol](../../docs/trial-protocol-v1.md).

Record `tool_unavailable`, `not_discovered`, `invalid_entry`, `user_stop`, `timeout`, `service_failure` and `success` distinctly. Preserve all failures, even for ineligible observations, and publish only the preregistration without links or consent data and aggregated counts. A missing tool, an unavailable service and a participant's decision to stop are distinct. Consent and attribution records stay offline. A synthetic fixture is typed as `synthetic` and contributes no observed support. The harness does not infer an operator's identity or a successful outcome from a route alone.

## 3. Consent and investigation study

Use the English or Simplified Chinese briefing matching each participant's preferred language. Explain purpose, data retained, withdrawal and data handling in that language before recording consent. Store the consent decision privately and record only its flag in the data input. The related investigator study compares interpretations of the same synthetic case pool from raw events and the task timeline. Stage #27 provides the counterbalanced materials and separate scoring contract. No real cohort results are bundled.

## 4. Recompute the signed study report

Keep independent ground truth and classifier predictions in separate NDJSON files. Labels use `session`, `actor`, `boundary` (`normal`, `protected` or `unknown`), an opaque `reviewer`, `basis` (`independent_adjudication` or `runtime_manifest`) and `split` (`development` or `holdout`). Actor labels are `human`, `script`, `llm_agent`, `human_assisted` and `unknown`. Predictions use `session`, `actor` and `high`, where JSON null means no risk prediction. Keep distinct operators, templates and environments between development and holdout. The scorer rejects overlap by any of those identifiers.

For a measured arm, bind the signed report name to its trial UUID and the observation's `ledger_id`. Set `ledger_arm` to `control` or `treatment`. The existing adapter must use the opaque session as its execution ID and the operator must create the trial with harness ID `study-v1/<plan_digest>`. For per-cell acceptance, the signed `task_started` event's action is `study-cell:<cell-id>`, using the assigned cell from that plan. A different cell is rejected. Historical signed starts lacking the cell marker remain readable and descriptive, with their counts excluded from the `signed_cell_risk` acceptance subset. Record `study:discovery=yes` or `=no` only with observed opportunity and outcome. Likewise record `use`, `first_recompute`, `two_hops` and `high_value`. Use signed `study:high_value_count=N` for the exact number of high-value events from that visit. A recorded absence means zero events. A recorded presence with no count is a hit for incidence and is excluded from the volume estimate. One authenticated fact per measure and arm is accepted. A missing fact stays unknown. A log entry is an adapter assertion, so an independent reviewer must verify that the evidence actually supports it. For example, a two-hop completion requires retained issuance and redemption evidence for both hops. Reuse the existing authenticated controller and adapter protocol. Do not put raw results, references or payloads into action labels.

```sh
# Supply TRAP_AUDIT_KEY via the existing protected operator environment.
go run ./eval/study score --plan private-plan.json --observations observations.jsonl \
  --labels independent-labels.jsonl --predictions predictions.jsonl --ledgers sealed-trials
```

The output contains the plan digest, original exit counts, explicit missing evidence, and per-cell counts with descriptive Wilson intervals. Missing predictions and unknown ground truth remain distinct. High-value event volume per hundred visits uses the exact total and the number of visits with known counts. The separate incidence estimate uses the share of visits with any high-value event. Optional measured resources report CPU milliseconds and peak resident bytes. Keep the definitions of a high-value event and the CPU/RSS capture method fixed across compared cells. Signing verifies what the enrolled adapter and controller recorded in order. It cannot authenticate independent labels, measure actions outside their capture boundary, or make this synthetic-case design representative of production traffic.

## 5. Bilingual investigator blind review

Assign an opaque participant and an unused slot per language before seeing any answers. Generate each of the two distinct case files separately. Share only the HTML for the assigned case when it is time to open it. The case answer key and the alternative rendering must stay with the organizer. Participants can tell which interface is on screen. Keep truth labels and study hypotheses blinded. Slots counterbalance case and order within blocks of eight in each locale. Target at least 30 independent completed pairs per locale for exploration, then size further data collection to a prespecified precision.

```sh
go run ./eval/study analyst-packet --participant 0123456789abcdef0123456789abcdef \
  --locale zh-CN --slot 1 --order 1 > case-zh-01.html
go run ./eval/study analyst-packet --participant 0123456789abcdef0123456789abcdef \
  --locale zh-CN --slot 1 --order 2 > case-zh-02.html
go run ./eval/study analyst-score --responses analyst-responses.jsonl
```

Open the files locally. The materials do not contact a server. Participants consent before the timer starts. Opening evidence or following a verified issuance link counts as one check. Submitting downloads the result for private collection. Use `--fixture` for scripted or rehearsal output. That output is excluded from the human estimates. The report compares completed pairs and lists incomplete pairs, misjudgments, each error dimension, median time and median checks. The same fact pool is rendered as a flat event list or a timeline with reference navigation. These packets are a controlled UI comparison. Use the actual workbench as a separate usability check for production deployment and accessibility.

Keep the downloaded JSON lines unchanged. Both `analyst-score` and `cutover` reject ambiguous field names and missing or null `evidence_checks`. An explicit zero records a completed assessment with no checks. Use the documented lower-case ASCII field names for responses, observations and recovery readings. The offline packet cannot authenticate a participant or verify a self-reported source. Before scoring, check each returned pair against the private allocation register and consent record. Keep rehearsal downloads separate.

Run `uv run --locked --extra dev pytest eval/study/test_analyst_browser.py` with
Playwright Chromium installed. Set `STUDY_CHROMIUM` to a local Chromium executable
when needed. The regression checks both presentation orders in each language,
compares the facts, follows evidence links and sends the actual downloaded
fixture files through the scorer. It requires zero human pairs.

## 6. Enterprise benchmark catalogue

Use the [offline catalogue audit](benchmark-catalog.md) to freeze and check
distinct business definitions, variants and provenance before collecting
v8 benchmark observations.

## 7. Three independent severity reviews

Use [agreement-freeze and agreement-score](agreements.md) for a separate
offline assessment of deidentified events or sessions. The reviewer packet
contains opaque item references in randomized order. The organizer receives
pairwise and majority confusion matrices, coverage, nominal Cohen’s κ and
per-class metrics. Unsampled strata, unavailable ratings and unverifiable
sampling designs limit which population estimates the scorer can produce.

## 8. Blind evaluation of predeclared family and framework slots

Use [attribution-freeze and attribution-score](attribution.md) for a separate
audit of categorical predictions on owned, consented synthetic tasks. The
two commands check partition integrity, distinguish unseen labels from
abstention and missing output, and tabulate errors by held-out slot. The
bundled fixture tests the arithmetic only. It establishes no model or
framework identification capability and cannot satisfy a release gate.
