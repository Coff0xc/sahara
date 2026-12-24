# Offline history replay

Use a frozen, authorized inventory of historical observations to compare two views at the same business checkpoint. The history projection reads local structured input and operates with all Sahara listeners stopped. It consumes only scoped identifiers, source positions, timestamps, revisions and one of five state values.

## Select a checkpoint

`checkpoint` fixes the business time for both views. `as_known_at` fixes the receipt cutoff for `as_known`. Both comparisons include events exactly at the cutoff. `corrected` uses later receipts already present in the frozen input, while preserving the business cutoff. The output lists the observations behind each view, with both timestamps in UTC and the source's sequence position. The projection makes no live policy decisions and does not write to the observation source.

The [synthetic fixture](../eval/defense-lab/history.json) contains an approval for artifact 42, a withdrawal effective at 10:25 that arrived at 10:40 and an approval issued after the selected checkpoint. At 10:30, the known view reports the earlier approval. The corrected view at that same time reports the withdrawal. Both exclude the later approval. Two rows with the same immutable event and source position count once. The earliest receipt remains authoritative for visibility. A changed immutable field under the same ID, or two IDs for one source position, rejects the input.

Events use `event_id`, `source`, `sequence`, `occurred_at`, `received_at`, `object`, `revision` and `state`. Provide `previous_event_id` after revision 1. Valid state values are `available`, `approved`, `held`, `withdrawn` and `removed`. Competing revisions and revisions with a missing, time-inconsistent, or unconfirmed parent remain unknown. Events with no recorded occurrence time or a source time later than their receipt are listed as uncertainties if visible for the selected cutoffs. Use a paired tenant and world identifier when exchanging multiple site fixtures. Each document represents one authorized scope.

## Check source completeness

Declare each stream with an `id` and its first expected sequence. Provide monotonic watermarks with `through_sequence`, the business time being certified by that source, and the time at which the certificate reached the collector. A reported missing range includes both endpoint sequence numbers. The replay reports the compressed ranges using the last eligible watermark and records when a source has no applicable watermark, or when its last watermark ends before the chosen checkpoint. A future business watermark cannot define a past missing range. Source declarations travel separately from event revisions. A source can report full sequence coverage while an event still has missing time or causal evidence.

Bounds are 128 sources, 4,096 watermarks and 32,768 supplied observations per file. Numbers are limited to exact JSON integers. Use a different frozen input for larger queries and preserve the set of selected sources, the retained source boundary, and the original receipts. Raw logs, credential material, and production content must stay in the source's approved store. The projection trusts provenance and authorization supplied by the importer. It reports the available evidence and does not recover missing segments or verify source attestation by itself.

Run the deterministic regression and bounded offline cost benchmark.

```sh
sahara defense-lab history --input eval/defense-lab/history.json
go test -race ./internal/defenselab
go test -run '^$' -bench BenchmarkReplayHistoryMaximumFrozenObservations -benchtime=2s ./internal/defenselab
```
