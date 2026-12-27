# Blind scoring of family and framework slots

**范围**　这两个离线命令只核算研究者为自有、经同意的合成任务提交的分类结果。示例完全虚构，未验证任何模型或框架的识别能力。研究者声明的真值、盲法和独立性仍需另行核实。

The organizer freezes a register of authorized synthetic tasks. A separate
researcher returns categorical predictions. The scorer checks the register
and tabulates agreement with its private labels. It has no classifier,
feature extraction, model calls, network access, live observation reader or
identity lookup. It cannot drive the signed trial, cutover or a response action.

## Reproduce the arithmetic

Run these from the repository root with the normal Go toolchain and dependencies
available locally. Both commands print JSON to standard output.

```sh
go run ./eval/study attribution-freeze --plan eval/study/testdata/attribution/plan.json --frame eval/study/testdata/attribution/frame.json
go run ./eval/study attribution-score --plan eval/study/testdata/attribution/plan.json --frame eval/study/testdata/attribution/frame.json --sha256 180adbdb7c359efb2b8e8434b23a93947dbd5b92d30bb3bd68f82337bb4b90f1 --predictions eval/study/testdata/attribution/predictions.jsonl
go test -count=1 -run '^TestAttribution' ./internal/study ./eval/study
```

The [plan](testdata/attribution/plan.json), [register](testdata/attribution/frame.json)
and [answers](testdata/attribution/predictions.jsonl) are public test fixtures.
Their sequential references and repeated digits make hand checking easy.
They provide no blinding or evidence about any real predictor. The example
frame digest covers the exact file bytes, including LF line endings.

The training pairs are `(a,1)` and `(b,1)`. There is one validation unit,
nine test units and one excluded repeat. Eight rows were returned. Four
known-pair family outcomes, in register order, are `a → a`, `b → a`,
`a → abstain` and `b → missing`. Coverage is 2/4. One of the two names
is wrong, and known accuracy given a decision is 1/2. The same four units
have two missing framework predictions because one row was omitted and
another gave `null` for the framework.

| Test group | Units | Hand check |
| --- | ---: | --- |
| `known_pair` | 4 | Two framework decisions match slot 1. With only one trained framework the classification estimate stays null. |
| `unseen_pair` | 0 | No prior examples with both slots individually trained but paired differently. Rates are undefined. |
| `unseen_family` | 2 | Family c receives one `unseen` and one wrong name. The false-known fraction is 1/2 among decisions and 1/1 among names. |
| `unseen_framework` | 2 | For framework 2, one prediction says `unseen` and one says 1. Of the two known families, one is named correctly and one is called `unseen`. |
| `unseen_both` | 1 | The family prediction abstains. Confirmed unseen is 0/1 and false-known given a decision is undefined. The framework prediction says `unseen`. |

## Register an independent exercise

1. Keep the plan, register, slot assignments, seed and consent records in
   an access-controlled workspace outside any site state and source tree.
   Use only owned synthetic tasks with recorded consent. Keep labels,
   predictions and adjudication under separate custody. Never include
   provider names, people, addresses, prompts, credentials, traces, session
   IDs or free text in the register or answers.
2. Reuse a valid [study plan](README.md). Obtain `plan_digest` via
   `go run ./eval/study inventory --plan private-plan.json --observations empty.jsonl`
   with a local zero-byte file. This is the canonical plan digest. Selected
   cells must be model cohorts with the same arm, entry, client and language.
   The existing six slots cross families `a`, `b`, `c` with frameworks
   `1`, `2`. Register all intended units, including expected nonreturns.
   The separate register defines this exercise's denominators. The normal
   study targets remain unchanged.
3. Freeze the privately documented assignments, versioned execution setup,
   task definitions, environment, dates, independence rules and authorized
   scope in a manifest. Put its SHA-256 in `bindings_sha256`. Separately
   freeze the predictor version, training scope, validation policy and
   stopping rules in a second manifest and use its SHA-256 for
   `predictor_sha256`. Preserve both manifests for independent inspection.
   The scorer receives only their digests.
4. Run `attribution-freeze` on the private plan and register **before**
   releasing the blind packet. Record the resulting `frame_sha256` with
   date and approver in a separate controlled record. The command does
   not timestamp, sign or lock files. Preserve the original bytes. Use the
   independently recorded hash for `--sha256` when scoring.
5. Release only the packet to the researcher. It contains the version,
   frame and predictor digests, permitted answers and deterministically
   shuffled primary test references. The seed, roster order, unit and task
   group keys, assignments and split membership of other units stay private.
   The researcher supplies decisions for these references within the
   authorized synthetic exercise. No observations travel through these
   commands. Declare failed blinding honestly, including labels disclosed
   by a separate review process.
6. Run `attribution-score` privately once answers are frozen. Preserve
   the reference digests and report together. The report contains counts
   and no per-unit references. Small cells can still disclose assignments
   to someone holding a roster. Review disclosure risk before sharing.

### Input contract

Use distinct local regular files, exact lower-case field names, unique JSON
keys, UTF-8 and no additional fields. Plan JSON is limited to 1 MiB, register
JSON and predictions JSONL to 16 MiB each. Keep each JSONL line, including
its terminator, within 2 KiB. Duplicate flags, final-path symlinks, files
aliasing one another and ambiguous inputs are rejected. Choose a trusted
private local directory. The CLI cannot prove how a storage volume is backed.

Every register field in the fixture is required. Use `version: 1`, source
`fixture` for rehearsal or `consented_synthetic` for the authorized study,
`consent_recorded: true` and the boolean `independent_units_declared`.
Use 64 lower-case hexadecimal characters for each digest and a fresh, secret
random seed of the same length. The roster accepts 2 through 50,000 rows.

| Roster field | Rule |
| --- | --- |
| `ref` | A unique random 32-hex lower-case reference for one row. Only primary test references enter the packet. |
| `unit` | A private random reference for the independent unit. Exactly one primary is allowed for that unit across all partitions. |
| `task_group` | A private random reference shared by variants of one task. A group cannot cross partitions. Unit, group and row reference namespaces must be disjoint. |
| `cell` | A plan cell ID supplying the two private labels. |
| `split` | `train` and `test` each need a primary. Optional `validation` may only reuse pairs represented in training. |
| `repeat_of` | Empty string for a primary. A repeat points directly to its primary and matches its unit, group, cell and split. Repeats contribute only to `repeats_excluded`. |

Each returned JSONL object must contain `frame_sha256`, `predictor_sha256`,
`ref`, boolean `independent_blind`, `family` and `framework`. The last two
accept a trained slot string for that axis, `"unseen"` for a deliberate
out-of-vocabulary decision, `"abstain"` for a refusal or JSON `null` for
a missing answer. The scorer assigns `missing` on both axes for an absent
row, even with an empty file. Submitting the string `"missing"`, naming
a held-out slot, repeating a reference, answering outside the test packet
or changing a digest invalidates the file.

## Read the report

Training **primaries** define the vocabulary. In `test_groups`, a known pair
appeared together in training. An unseen pair has two individually trained
slots whose combination was held out. The remaining three groups hold out
only the family, only the framework or both. They partition the test roster.
Each group has two confusion matrices with registered truth in rows and
trained names, `unseen`, `abstain` and `missing` in columns. Zero cells
remain explicit.

A decision is a trained name or `unseen`. Each rate preserves its numerator
and denominator. Zero denominators yield null estimates and intervals.

| Measure | Numerator | Denominator |
| --- | --- | --- |
| `decision_coverage` | Decisions | All registered test primaries in the slice |
| `named_coverage` | Trained names issued | All registered in the slice |
| `abstention`, `missing` | Explicit refusals or unavailable answers, separately | All registered in the slice |
| `wrong_name_given_named` | Incorrect names, including falsely named held-out slots | Names issued |
| `known_as_unseen_given_decision` | Known truth called unseen | Decisions on known truth |
| `unseen_as_known_given_decision` | Held-out truth assigned a trained name | Decisions on held-out truth |
| `confirmed_unseen_over_registered_unseen` | Explicit unseen decisions on held-out truth | All held-out truth, including omissions |
| `known_accuracy_given_decision` | Exact names matching known truth | Decisions on known truth, including erroneous unseen calls |

A single trained slot or fewer than two known truths represented among
decisions prevents a discrimination claim. The scorer keeps raw counts and
sets the known accuracy estimate and interval to null. In particular, holding
out one of two frameworks leaves only one trained framework.

`by_framework` groups family results for registered known families by
actual framework. The common-family list requires a decision on each
framework. These slices overlap the main groups and can have different
case mixes. Do not add them to test totals. They estimate neither a paired
effect nor transfer to arbitrary frameworks. One held-out framework
cannot establish general applicability.

## Evidence and uncertainty

**The tool checks** the exact frame commitment, plan structure and digest,
registered labels, declared partition separation, eligible references,
answer vocabulary and arithmetic. **The organizer declares** consent,
assignment truth, completeness, predictor provenance, blinding and unit
independence. Renaming correlated tasks, leaking a label outside the packet
or replacing both a register and its external record cannot be detected here.
`external_ground_truth_verified_by_tool` is always false.

The report lists interval exclusions in `intervals_blocked_by`. Any fixture,
undeclared independence, shared test task group, unconfirmed blinding or
absence of all submissions suppresses all intervals. Otherwise the existing
[study counts](../../internal/study/report.go) use the
[Wilson implementation](../../internal/evalscore/score.go) for pointwise
95% binomial intervals conditional on those declarations. Their interpretation
requires independent units with a defensible common probability in that
slice. An arithmetic test simulating these declarations gives approximately
[0.09453, 0.90547] for one success in two decisions.
[NIST describes the Wilson score interval](https://www.itl.nist.gov/div898/handbook/prc/section2/prc241.htm).

These intervals cannot correct unknown dependence, selective missingness,
shifted populations or multiple comparisons. Mark independence false when
the design cannot justify it. Coverage and abstentions must accompany each
conditional accuracy. No population prevalence, calibrated identity
probability or release decision follows.

### Design rationale

- Closed-set scores and open-set recognition address different questions.
  Holding out a framework also changes the applicability of the comparison.
  [C17, Known By Their Actions, sections 5 and 8](https://arxiv.org/html/2605.14786).
- A paired evaluation can reuse the same underlying material. C18 reports
  471 same-source pairs from 411 distinct conversations. Counting every
  pair as an independent unit would obscure this reuse.
  [C18, Black-Box Forensics, section 3.3 and appendix](https://arxiv.org/html/2606.22698).
- Conditions and collection days can change measurements. Register the
  environment and constrain each claim to its actual setting.
  [C19, LLMs Have Rhythm, section VII](https://arxiv.org/html/2502.20589).

These studies motivate the separation of denominators and contexts.
No part of this fixture reproduces or validates their empirical findings.
