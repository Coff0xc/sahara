# Three independent severity reviews

Use the two offline commands to measure agreement on a predeclared frame of **events or sessions**, one unit at a time. The organizer supplies categorical predictions and ratings. The tool makes no model calls, contacts no service, reads no site data and performs no response action. It does not infer who generated an event.

## Why freeze a frame

Hive-AI §8.3 reports an independent three-person severity review of 100 events drawn from three model output bands. Low severity was outside that draw. Its separate rule assessment uses sessions. The distinction matters for both the unit of analysis and the population that the ratings represent. [Publisher, §8.3 and Figure 6](https://link.springer.com/article/10.1007/s10207-026-01307-0) and [published PDF](https://link.springer.com/content/pdf/10.1007/s10207-026-01307-0.pdf#page=10).

The examples here use invented counts. They do not reconstruct the paper’s ratings. See the [research review, A17](../../docs/production-readiness-research/deep-a.zh-CN.md) for the study-specific limitations. Sahara keeps six explicit strata, three pairwise comparisons and a separate comparison against a human majority.

## 1. Prepare a private registration

Before any responses, establish the population window, unit and inclusion criteria, the severity rubric, predictor build and configuration, sample sizes, reviewer assignment, exclusions and analysis plan. Keep this protocol and its approval record in the organizer’s private register. Choose the seed once using independent randomness. Record the frame SHA-256 in a separately controlled, dated register before handing out assignments. The command binds the exact bytes, including whitespace. A digest by itself cannot prove who registered the plan or when.

Use UTF-8 JSON without a BOM. The following **fixture** can be saved as `frame.json`. Its sequential identifiers and repeated digest digits are reserved for demonstration. For an approved deidentified assessment, use fresh random, non-meaningful references independent of prediction, stratum, ordering and identity. Do not encode an event ID, a timestamp, an address, a username, an identity hash or any secret. Keep all original records, assignment mappings and review materials outside these files.

```json
{
  "version": 1,
  "source": "fixture",
  "unit": "event",
  "predictor": "model",
  "predictor_sha256": "2222222222222222222222222222222222222222222222222222222222222222",
  "rubric_sha256": "3333333333333333333333333333333333333333333333333333333333333333",
  "design": "stratified_random",
  "seed": "1111111111111111111111111111111111111111111111111111111111111111",
  "reviewers": [
    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    "cccccccccccccccccccccccccccccccc"
  ],
  "strata": [
    {"band":"low","population":8,"draw":2},
    {"band":"medium","population":2,"draw":2},
    {"band":"high","population":0,"draw":0},
    {"band":"critical","population":0,"draw":0},
    {"band":"unknown","population":0,"draw":0},
    {"band":"not_analyzed","population":0,"draw":0}
  ],
  "roster": [
    {"ref":"00000000000000000000000000000001","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000002","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000003","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000004","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000005","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000006","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000007","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000008","unit":"event","prediction":"low"},
    {"ref":"00000000000000000000000000000009","unit":"event","prediction":"medium"},
    {"ref":"0000000000000000000000000000000a","unit":"event","prediction":"medium"}
  ]
}
```

The input has a closed schema. Mixed units, duplicate fields, foreign fields and invalid references fail validation.

| Field | Registration contract |
| --- | --- |
| `source`, `unit`, `predictor` | `fixture` or `deidentified`, `event` or `session`, `rule` or `model`. Each roster row repeats the registered unit. Use a different frame for every change of unit, build, rubric or source. |
| `predictor_sha256`, `rubric_sha256`, `seed` | 64 lower-case hexadecimal characters each. Hash a versioned predictor manifest and a finalized rubric separately. The scorer checks format and registration, not the underlying files. |
| `reviewers`, `ref` | Three distinct reviewer slots in order. Every reviewer and every item must have its own unique 32-character lower-case hexadecimal reference. |
| `strata` | All six bands in the order shown, including explicit zeros. A known unclassified output is `unknown`. An item without an analysis is `not_analyzed`. Neither enters the four severity classes. An empty stratum and one of unknown size must remain distinct. |
| `design: stratified_random` | Supply the complete roster, including skipped items. Counts must equal registered populations. Draws range from zero to the stratum size. At least one item must be drawn overall. |
| `design: observed_only` | For historical or convenience selections, supply only already-selected references. Each draw equals its supplied roster count. Each population can be `null` or an integer between draw and 100,000,000. Suppress all population scores even if historical totals are known. |

The frame can hold up to 100,000 rows and 16 MiB. Each of the three JSONL inputs is limited to 32 MiB, with a 2 KiB line buffer. Use distinct regular local files with `.json` and `.jsonl` suffixes in a private directory. Restrict the directory before redirecting output. Keep packets and reports separate from the frame and from each other. The commands write JSON to standard output, with no automatic encryption, publishing or retention.

## 2. Distribute only the packet and neutral materials

```sh
go run ./eval/study agreement-freeze --frame frame.json > packet.json
```

For probability sampling the command sorts references in each band, shuffles without replacement and takes the registered draw. It then sorts all selected references together and separately shuffles the presentation order. Version 1 uses Go’s `math/rand/v2` ChaCha8 and Shuffle seeded by the SHA-256 bytes of `sahara-agreement-v1/<domain>/<seed>` with `draw/<band>` or `packet` as the domain. Keep the registered command build and packet to check reproducibility. The program cannot test for seed shopping, omitted frame members or a nonrandom mapping from identities to references.

The packet contains exactly `version`, `frame_sha256`, `unit` and `items`. It has no predictor, risk band, reviewer roster, output, seed or stratum grouping. Give each authorized reviewer only their individual reviewer reference, this packet, the frozen rubric and separately prepared neutral materials indexed by the opaque references. Keep prediction labels, cues in filenames, allocation information and other reviewers’ answers hidden. Reviewers must work independently. If review materials reveal the predictor or independent review cannot be confirmed, mark the affected ratings accordingly. Use a separate custodian to check the reviewers’ independence, assignment and provenance. The tool cannot authenticate a person or verify a self-report.

## 3. Collect one independent JSONL file per reviewer

One line per returned rating. Replace the example digest and references with the registered digest, that reviewer’s own reference and a reference in the packet.

```json
{"frame_sha256":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","unit":"event","reviewer":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","ref":"00000000000000000000000000000001","severity":"medium","independent_blind":true}
```

- `severity` is `low`, `medium`, `high`, `critical` or `unknown`. Explicit uncertainty and missing responses have separate counts. Omit a line for a missing answer. An empty reviewer file preserves all assignments as missing.
- `independent_blind` is mandatory. Use `false` whenever blinding or independence is unconfirmed. Such ratings remain in the descriptive sample. They block estimates for affected comparisons.
- Repeated answers, a different frame digest, a different unit, swapped slots, out-of-sample items and additional fields reject the entire run. There is no comments field.

Set `FRAME_SHA256` from the independent registration, without regenerating it from the file under review. Here is the scoring command for a POSIX shell.

```sh
go run ./eval/study agreement-score --frame frame.json --sha256 "$FRAME_SHA256" \
  --review-1 first.jsonl --review-2 second.jsonl --review-3 third.jsonl > agreement.json
```

For PowerShell use one line and `$env:FRAME_SHA256` for the registered value. Save inputs as UTF-8 without a BOM. Keep the report private, since small cells may be recognizable when joined with outside knowledge. The report omits reviewer and item references. Check command success before accepting redirected output.

## 4. Read the denominators

The top-level and stratum counts show drawn items, each reviewer’s known, unknown, missing and unconfirmed-blind ratings, and usable pairs in order 1–2, 1–3, 2–3. A pair uses the intersection of known four-class answers. A missing third answer does not change the first pair. Do not pool pair counts as independent items.

- A majority requires two identical known labels. The report distinguishes three unanimous, a two-to-one split, and two agreeing with the third unavailable.
- No majority means three distinct labels or too few usable votes to agree. Any disagreement means at least two different known labels, which can coexist with a majority.
- `classified_predictions` counts outputs in the four severity classes. `prediction_and_majority` counts their intersection with an available human majority. A two-vote majority with a missing third answer contributes only to sample statistics for the predictor.
- Each stratum includes its raw pairwise matrices and majority-by-predictor matrix. Counts of unknown or unreviewed items stay in coverage. Unknown is never imputed as low.

All confusion matrices use the order low, medium, high, critical. For a pair, the first reviewer supplies rows and the second supplies columns. Precision and recall are directional. For the predictor comparison, rows are human majority and columns are predicted severity. A consensus is a reference with its own measurement error. Review agreement cannot establish operational detection rates or attribution.

Let `M` be the matrix total, `r_i` row sums and `c_i` column sums. Observed agreement is diagonal sum divided by `M`. Expected agreement is `sum(r_i*c_i)/M²`. Nominal Cohen’s κ is `(observed - expected)/(1 - expected)`. A constant shared class makes κ undefined even when both raters agree completely. [Cohen’s original paper](https://journals.sagepub.com/doi/full/10.1177/001316446002000104) and [Cohen’s κ definition](https://scikit-learn.org/stable/modules/generated/sklearn.metrics.cohen_kappa_score.html).

For class `i` with diagonal cell `t_i`, precision is `t_i/c_i`, recall is `t_i/r_i` and F1 is `2*t_i/(r_i+c_i)`. Each zero denominator yields JSON `null`. If the class occurs on just one side, F1 is zero. Four-class macro F1 requires all four F1 values. [F1 definition and denominator conventions](https://scikit-learn.org/stable/modules/generated/sklearn.metrics.f1_score.html).

### Population limits

`sample_unweighted` is descriptive for usable pairs. `full_frame_design_weighted` targets the entire registered population. The predictor also has a separate target `classified_predictions_only_design_weighted` restricted to the four output bands. Each sampled band contributes its cell counts times `N_h/n_h` to estimated totals. Metrics are recomputed from the summed cells. [Penn State STAT 506, stratified population totals](https://online.stat.psu.edu/stat506/Lesson06).

This adjusts for allocation across strata. It gives no partial credit for adjacent labels. `observed_pairs` is the actual usable sample count and `matrix_total` is the sum of cell weights, which may include fractional estimates. The ratios and κ are plug-in estimates. The tool makes no claim of unbiasedness, statistical significance or confidence coverage. Repeated events within sessions, shared stimuli, reviewer drift, clustering and nonresponse require separate design and uncertainty analysis.

When `estimates` is null, inspect `blocked_by`. Any unknown total, nonprobability design, zero target size or nonempty unsampled stratum blocks the affected target. Pair estimates require both answers known and independent for every sampled item in scope. Predictor estimates require all three such answers and a majority for every sampled item in scope. Positive populations with unknown or skipped outputs block a full-frame four-class predictor estimate even if all human reviews are complete. The classified subset can still be assessed when its own conditions hold. A missing positive low stratum blocks even that subset. Neither estimates nor counts justify assigning outcomes to skipped items.

## 5. Reproduce the arithmetic on fixtures

```sh
go test -p 1 -count=1 -run '^TestAgreement' ./internal/study ./eval/study
```

The stratified fixture above draws two of eight low and both medium items. In packet order among low predictions, all three reviewers assign the first low and the second medium. They assign both medium predictions medium. The raw majority-by-predictor cells for low and medium are `[[1,0],[1,2]]`. Observed agreement is 3/4, expected agreement is 1/2 and κ is 1/2. Expanding by 4 and 1 gives `[[4,0],[4,2]]`, observed agreement 6/10, expected agreement 44/100 and κ of 2/7. Medium recall changes from 2/3 to 1/3. These estimates describe this sampling exercise only.

A second six-item fixture contains one unanimous answer, one two-to-one split, one three-way split, one agreeing pair plus an explicit unknown, one disagreeing pair plus a missing answer and one completely missing item. The usable pair counts are 5, 3 and 3. Three majorities contribute to the raw predictor matrix. None of those comparisons supports a full-frame estimate.

Further tests cover withheld low items, unknown historical denominators, a single constant class, unconfirmed independence, missing reviewer files versus empty ones, digest changes, mixed units, duplicate or out-of-sample answers, a neutral packet and the end-to-end CLI with invented ratings. No human responses or live observations are used.
