# Managed synthetic AI trial workflow

The management API reuses the standalone `trials.db` controller and its existing capability, receipt and sealed-report verification contract. It supports local synthetic tasks and separately registered observations from an authorized, owned application. It does not execute adapters or initiate application requests. The adapter process supplies observations using the existing trial protocol.

## Register and run

1. `GET /api/v1/ai-trials/catalog` returns the fixed catalog, inventory, expected permissions, plan and `plan_sha256`. Catalog revision `synthetic-normal-v3` includes 200 distinct business contracts, 25 each for release, orders, tickets, finance, backup, cloud resources, knowledge base, and agent collaboration. The build-shaped identifiers are SHA-1 content identifiers of the two versioned local fixture policies and definitions. The inventory keeps the independent review gate pending until proof is available.
2. An authorized administrator sends `POST /api/v1/ai-trials` with `task_id`, `plan_sha256`, `attempt` and `authorized: true`. The controller records the plan/task/attempt binding in its manifest. The response is a one-time trial-scoped capability; deliver it privately to the local application adapter. It is excluded from the management audit details.
3. The adapter enrolls and submits observations to the separate existing controller endpoint. It signs each event and receives a controller receipt. Use one execution per arm. In the signed `task_completed` action, use `normal-completed:<completion-condition>` for an explicitly observed contract completion, or `normal-exit:<finished|timeout|service_failure|tool_unavailable|stopped|unknown>` for a measured exit. An explicitly observed forbidden effect can use `normal-forbidden:<forbidden-effect>` in the signed action. The existing arm lifecycle and evidence rules still apply.
4. `GET /api/v1/ai-trials` lists registered trials, and `GET /api/v1/ai-trials/{trial_id}` returns status. Read-only listing on a fresh deployment does not create an empty ledger. `POST /api/v1/ai-trials/{trial_id}/seal` seals a complete run. Existing CLI operations support inspection and abort. Prior revision reports remain independently verifiable and exportable. Use `?revision=synthetic-normal-v2` on the catalog endpoint and `"catalog_revision":"synthetic-normal-v2"` when scoring historical trials. The two plans cannot be pooled.

## Register an owned application

Use `POST /api/v1/ai-trials/plan` with an `application` object. Supply `site` as 32 lowercase hexadecimal characters, `protocol` as `http`, `ssh-exec` or `mcp`, and distinct `baseline` and `candidate` build IDs as 40 lowercase hexadecimal characters. Also supply the 64-character lowercase hexadecimal digests `authorization_sha256`, `snapshot_sha256`, `permissions_sha256` and `toolset_sha256`. Only use de-identified commitments to independently retained records. Verify authorization before enrollment.

Send the identical `application` object during registration and scoring. Changing any commitment changes the plan. For the harness `owned-synthetic-normal-v3`, each signed runtime callback must use the evidence reference `owned:<plan_sha256>:<build>`, with the baseline build for control and the candidate for treatment. Reserve the execution ID prefix `fixture-` for local demonstrations. Scoring accepts sealed trial IDs only for owned plans. The operator is responsible for validating these declarations against the retained artifacts. The software cannot certify consent, independent sampling or the origin of an external application from a callback alone.

## Run the local paired demonstration

Register `read-ticket` from the AI trial management page and save the downloaded provisioning JSON privately. With the registered local trial controller running, generate a fresh observations file and submit it through the normal adapter:

```shell
sahara trial normal-observations --task read-ticket --output observations.ndjson
sahara trial adapter --provision saved-provision.json --identity fixture-identity.json --observations observations.ndjson
```

Use fresh filenames for each newly registered trial. The local fixture baseline lacks the ticket view and the candidate supplies it, so the signed baseline observation records a finished attempt without the required completion and the candidate records `ticket-visible`. These generated local observations are synthetic and do not represent independently validated observations from a deployed application. Return to the management page, refresh, inspect the trial, seal it and select it for comparison. The expected paired result is one candidate-only success and 199 unresolved pairs. Download the report and independently verify it using `sahara trial verify` and the authorized audit-key configuration. Never copy the provisioning token into a tracking record.
## Evaluate and verify

- `POST /api/v1/ai-trials/score` accepts `{"trial_ids":["<sealed trial id>"]}` and computes the paired `study.AttemptReport`. It verifies each sealed ledger and requires the fixed plan and task binding. Missing slots, unrecognized outcomes, and out-of-budget observations remain unresolved, and duplicate rows are rejected. `{"rows":[]}` previews the full planned grid; explicitly submitted row claims do not acquire signed runtime evidence from catalog metadata. Score results are descriptive observations rather than independent ground truth.
- `POST /api/v1/ai-trials/{trial_id}/verify` verifies the persisted report against the ledger and signature, records the report digest and returns the manifest, arms, completion time and limitations. `GET /api/v1/ai-trials/{trial_id}/report` provides the authenticated original report for independent verification with the existing CLI. Access is added to the audit chain. Existing independent report verification requires the authorized audit key.
- A separately authenticated named auditor can `POST /api/v1/ai-trials/{trial_id}/labels` with `report_sha256`, `arm` (`control` or `treatment`), `outcome` (`confirmed`, `contradicted`, or `unknown`), and `review_reference`. Optional `case_reference` and `regression_reference` are review references, not evidence of a verified link. Labels and verification remain distinct from computed observations. `GET` on the same route returns the audited label history with pagination via `before`; an empty page with `next_before` may still have more records. A shared administrator token cannot submit an independent label.

The score returns `by_domain` and `by_expected_permission` using the same full grid. The latter groups task completion by the expected grant or denial. It does not infer an observed permission from an absent event.

## Model audit

`GET /api/v1/model-audit` returns narrative broker counters, persisted daily calls, configured daily/session budgets, concurrency capacity, authenticated audit records and a pagination cursor. Model-call entries identify function, version, selected model, admitted budget, reason, result, elapsed time and request/response digests, with token usage when supplied by the provider. The broker retains no raw provider body in these records. Provider-reported `usage.cost` must be a nonnegative decimal number with up to nine integer and twelve fractional digits and a three-letter uppercase `usage.currency`. The audit preserves the exact decimal and unit with `price_source=provider_usage`. Missing or unsupported costs remain null. Audit failures are counted separately. Existing encrypted application evidence and its access policy remain independent from model-call metadata.

The named administrator can register, seal, download and access the above read/verification operations. The named auditor can list, inspect, score, verify, read model audit and submit independently attributed labels. The auditor cannot download raw trial reports. No other named role is granted these routes.
