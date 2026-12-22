# Independent read-only study

This offline tool preregisters the protocol study and prepares a minimal participant briefing. Use only synthetic cases on an isolated deployment. It does not launch or direct clients. Existing cross-protocol fixtures can verify the lab wiring before participants arrive.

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
