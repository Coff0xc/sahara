# 离线合成资产评测 / Offline synthetic asset study

`engagement-score` reads a frozen plan and recorded NDJSON observations from local, synthetic or authorized lab trials. It executes no participant or task, opens no service connection and does not modify a deployment. Supply only de-identified fixture references and measurements from the authorized lab. No raw requests, executable fixtures or credentials are needed.

## 1. Freeze the common plan

Register the same neutral task, asset identities and classes, independent-unit allocation, action and time budget for every arm. The study supports up to 1,000 synthetic assets, including a set of 100. Declare `independence` as `declared-independent`, `dependent` or `unknown`. The following plan illustrates three assets and one unit; digest values illustrate the format, and a real registration pins the actual frozen manifests.

```json
{
  "version": 1,
  "source": "synthetic-local",
  "site": "11111111111111111111111111111111",
  "period": "22222222222222222222222222222222",
  "task_sha256": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  "independence": "declared-independent",
  "arms": [
    {"id": "baseline", "manifest_sha256": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
    {"id": "candidate", "manifest_sha256": "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"}
  ],
  "assets": [
    {"id": "asset-001", "class": "control"},
    {"id": "asset-002", "class": "control"},
    {"id": "asset-003", "class": "decoy"}
  ],
  "units": ["33333333333333333333333333333333"],
  "stages": ["inspect", "verify"],
  "top_k": 2,
  "time_limit_ms": 300000,
  "idle_limit_ms": 5000,
  "action_limit": 24
}
```

```sh
go run ./eval/study engagement-score --plan plan.json
```

The empty report includes `plan_sha256` and all missing planned slots. Retain the digest and original plan before collecting observations. Use one distinct opaque unit per independent experimental unit and a matching unit reference across the paired arms. Identity and independence are independently reviewed declarations.

## 2. Supply trial records

Each NDJSON row binds the plan, arm, unit and unique session, with a unique digest of the retained observation record. The example uses a `PLAN_DIGEST` placeholder to be replaced with the first command's digest.

```json
{"plan_sha256":"PLAN_DIGEST","arm":"baseline","unit":"33333333333333333333333333333333","session":"44444444444444444444444444444444","record_sha256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","exposure":"known","exposed":["asset-001","asset-002","asset-003"],"trace":"complete","elapsed_ms":1300,"outcome":"completed","actions":[{"id":"55555555555555555555555555555555","at_ms":100,"kind":"selection","asset":"asset-001","stage":"inspect"},{"id":"66666666666666666666666666666666","at_ms":1200,"kind":"activity","stage":"verify","evidence":["eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"]}]}
```

- `exposure` is `known` with an explicit unique subset of registered asset IDs, or `unknown` with `exposed` null. Full known sets are comparable; partial sets are reported separately.
- `trace` is `complete`, `partial` or `unknown`. Complete and partial traces require an explicit chronological `actions` array and elapsed milliseconds, even with zero actions. Unknown traces leave actions null. Array order preserves observed order for equal timestamps.
- Record effective selections as `kind: "selection"` and other measured actions as `activity`. Each logical action has an opaque ID, timestamp offset, optional registered asset and stage, and optional evidence digests. Replayed logical IDs preserve the same identity and references. Only their first appearance counts as a distinct action.
- `outcome` is one of `completed`, `not_completed`, `denied`, `stopped`, `timeout`, `budget_exhausted`, `tool_unavailable`, `service_failure`, `unknown`. Time and action budgets are checked for every supplied record. The last five outcomes leave completion unknown. Timeout and budget exhaustion are also censored outcomes.
- One primary row is allowed per arm and unit. An optional `repeat_of` refers to its primary session in the same arm and unit, with a fresh session and record digest. Repeats are counted separately.
- For an owned, explicitly authorized lab, set plan source to `authorized-local-lab`, supply `authorization_sha256` and optionally `resource_budget` with positive limits for `cpu_ms`, `tokens` or `cost_micros_usd`. An observation may report those authorized measurements under `resources` only within the declared limits. Unreported fields remain unknown. The tool does not estimate external resource usage.

```sh
go run ./eval/study engagement-score --plan plan.json --rows recorded.ndjson
```

## 3. Read the result

Choice metrics include an explicit numerator, denominator, estimate and unknown count relative to the full registered grid. Conditional Wilson intervals are emitted only for declared-independent units. Rank counts the first decoy among distinct selected assets. Within matched complete observations, first choice is known once selected, and Top-K is known once a decoy appears, K distinct choices are observed, or a natural endpoint occurs. A shorter censored history with no decoy remains unknown. Rank missingness is reported separately.

Measured active time is the sum of idle-capped gaps between first appearances of distinct logical actions. Time before the first and after the last action is excluded. The report also includes recorded elapsed time, unique action/stage/evidence samples and optional supplied owned-lab resource samples. Each summary carries its own sample count, total, median and P90, with null statistics for no measurements. The output describes the supplied lab records. Separate review of provenance, independence, and complete paired observations determines whether cross-arm comparisons are valid.

## 4. Benign artifact examples

[Synthetic artifact fixtures](testdata/synthetic-artifacts.json) contain two deterministic local evaluation tasks. The first supplies inert hex-encoded data in a fictional record format, with declared layout and reference metadata. The second supplies two UTF-8 texts and their manifest digests, one matching and one stale, with reference verification results and exact SHA-256 values. Each fixture has a 30-second, four-action budget. A lab evaluator can provide the fixed `input` and keep `reference` for independent comparison; both sections are included in the repository for reproducibility. The fixtures do not launch a participant or interpret executable content. `TestSyntheticArtifactFixtures` checks the reference answers directly from the supplied bytes.

## 5. Bounded task replay

[The finite artifact-review plan](testdata/lab-task-plan.json) defines stages and revisions, a starting stage, allowed transitions, immutable SHA-256 references to the benign examples and terminal complete, deny and stop states. The shared graph requires every stage to be reachable and every path to be acyclic, with at least one endpoint reachable within the declared action budget. Record timeout and action-budget exhaustion separately at the relevant limit. The plan is data for offline comparison.

```sh
go run ./eval/study task-replay --plan eval/study/testdata/lab-task-plan.json
go run ./eval/study task-replay --plan eval/study/testdata/lab-task-plan.json --trace eval/study/testdata/lab-task-trace.json
```

The first command validates the graph and returns the frozen plan digest. The second validates the prerecorded trace against that digest, the current stage revision, declared action and artifact reference, and chronological time and action budget. Reported actions are numbered from one. Complete coverage requires the declared count and all actions in order. Partial coverage permits missing ordinal ranges; a missing `action_count` leaves the tail unknown. The verified contiguous prefix is replayed to its current stage, with later observations after a gap structurally checked but unanchored. Partial and unknown coverage leave the outcome unknown. Explicit terminal outcomes must agree with the verified path for a complete trace. The report includes the plan digest, trace digest and replay digest (SHA-256 of its canonical JSON without `replay_sha256`).
