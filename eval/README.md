# Eval harness (synthetic)

All data here is **synthetic**. It is not public traffic, not a production
reading, and not evidence of effectiveness against a real attacker.

## Commands

| Command | Notes |
| --- | --- |
| `go test ./...` | Package tests |
| `go test -race ./internal/store ./internal/terminal -run 'TestConcurrentCredential\|TestConcurrentCredentialLogins'` | Concurrent chain and login |
| `go run ./eval/mcp-recovery` | Six scripted controls against a disposable registered MCP sensor and hub. Add `-workbench` for 15 minutes of loopback access. [Guide](../docs/agent-recovery.md) |
| `go run ./eval/credential-chain-demo` | Prints a synthetic chain JSON to stdout |
| `go run ./eval/scenario-01` | Three-role compile + adversarial checks |
| `go run ./eval/score --predictions FILE` | Exact-ID offline scoring for separately generated predictions; see the evaluation section below |

Do not commit command output that contains generated keys. Write it under `eval/**/out/` (gitignored) if you need to keep a local copy.

## Credential-closure tests

| Scenario | Test |
| --- | --- |
| Normal login attributes planted ids | `TestCredentialClosure` |
| Unknown / expired / revoked password stays unattributed | same table tests |
| Cross-node / cross-protocol join | `TestTraceByEventJoinsCrossProtocolChain`, `TestCredentialRefJoinsHTTPAndSSHNodes` |
| Concurrent logins stay distinct | `TestConcurrentCredentialLoginsStayDistinct` |
| Real SSH client records credential id | `TestSSHLoginWritesPlantedCredentialAndCorrelation` |

## Boundaries

- The chain is only as good as `TRAP_CORRELATION_KEY`. Rotating it breaks old chains (see `docs/metrics.md`).
- Deployments created before schema 11 fall back to the per-node privacy key and will not link across nodes.
- OpenAI SDK compatibility: `go test ./internal/publicai -run TestOfficialSDKCompatibility` needs the official Python `openai` package and Node `openai` module (`PUBLICAI_NODE_MODULES=...`). A skip is not a pass.

Deploy-acceptance scripts under `eval/deploy-acceptance/` talk to **your** hosts via environment variables (`HUB`, `NODE_B`, …). They default to skip (exit 77) when Docker / a second host is absent.

## Offline scorer

`eval/score` reads a validated immutable corpus and a separate NDJSON prediction file. It does not run a detector, generate predictions, or modify corpus labels. Every corpus sample must have exactly one prediction for each supported task:

| Task | Gold mapping from corpus labels | Prediction labels |
|---|---|---|
| `actor_type` | `human`, `script`, `llm-agent`; gold `unknown` is excluded | those three labels or `unknown` |
| `automation` | `human` vs `script`/`llm-agent`; gold `unknown` is excluded | `human`, `automated`, or `unknown` |
| `agent_presence` | `human`/`script` vs `llm-agent`; gold `unknown` is excluded | `non-agent`, `agent`, or `unknown` |

Predictions are one JSON object per line, for example:

```json
{"sample_id":"v1-script-001","task":"actor_type","prediction":"script"}
{"sample_id":"v1-script-001","task":"automation","prediction":"automated"}
{"sample_id":"v1-script-001","task":"agent_presence","prediction":"non-agent"}
```

Run the scorer from the repository root; it writes a JSON report to stdout:

```sh
go run ./eval/score --corpus eval/corpus/v1 --predictions predictions.jsonl
```

Use `--min-class-support N` to raise the minimum non-synthetic gold examples required in every class; the CLI floor is 30 and cannot be lowered. To count toward that floor, a sample must have `local-capture` or `public-capture` source, nonempty `captured_at` and `scenario`, and complete ground-truth label provenance: `label_basis` is `independent-adjudication` or `controlled-runtime-manifest`, `labeler_ref` is an opaque, nonempty annotator/manifest reference, and `label_review_status` is `verified`. A source/timestamp alone does not establish independent ground truth. Duplicate, missing, unknown sample IDs, unsupported tasks, invalid task labels, extra JSON fields, duplicate JSON keys, and trailing content are errors. The JSON report separates an all-corpus confusion matrix (descriptive only) from the eligible-only confusion matrix and denominator. If independently documented provenance and class support pass the threshold, only the eligible rows contribute to accuracy and per-class precision, recall, specificity with Wilson 95% intervals. Otherwise estimates are omitted and explicit non-estimable reasons are returned. Unknown gold is kept outside scored denominators; a predicted `unknown` for known gold remains a visible prediction column and is counted as an error.

These fields are declarations that make a dataset auditable; the scorer does not authenticate an annotator or adjudication artifact. Keep independent annotation decisions and any controlled-runtime ground-truth record under separate access control, and do not set `verified` until that review has happened.

For a controlled corpus, add manifest `split_policy` with `method=deterministic-hash-v1`, a non-secret `seed`, explicit positive `weights` for `train`, `validation`, and `blind-test`, and the group keys `operator_ref`, `tool_ref`, `scenario`; each sample then carries one of those split names plus the three opaque grouping fields. `AssignSplits` joins samples transitively when any operator, tool/framework, or scenario value is shared, then hashes a canonical length-prefixed encoding of the seed and each component's sorted dimension values. Every connected component stays in one partition, so a value cannot leak across train, validation, and blind-test. A dataset with one shared scenario may collapse into one component; that exposes a limitation in the dataset's ability to test generalization across scenarios. Observed manifest split counts are validated output and never feed back into assignment. When a policy is present, the scorer uses only `blind-test` rows for estimates and counts every non-blind row as split-excluded, including synthetic and unknown-gold rows. This code provides a reproducible partition primitive and validator; it does not create or secure an access-controlled blind-test set, and the seed is not a security secret.

The bundled v1 corpus contains only eight synthetic script descriptions and no human, known-Agent, or unknown sessions. It therefore produces non-estimable tasks even if a complete prediction file is supplied. The scorer never executes a classifier. It does not calculate discovery/read/use/second-hop rates because those outcomes and denominators are not fields in this corpus; it also cannot certify randomization, disjoint held-out splits, causal effects, or public-traffic generalization. A score must not be presented as an AI detection rate.
