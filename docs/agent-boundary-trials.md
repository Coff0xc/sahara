# Agent boundary trials

Sahara already observes hostile traffic, but interaction volume cannot answer a narrower question: did exposing a planted object change what an Agent did? Agent boundary trials add an experiment plane for that question. They compare two distinct executions, keep control-arm bait events invalid, preserve the negative result when the treatment never crosses the boundary, and package the observations into a report that can be verified offline.

完整中文操作指南见 [Agent 边界试验完整指南](agent-boundary-trials.zh-CN.md)。线协议、字段和签名规则见 [trial protocol v1](trial-protocol-v1.md)；部署、备份恢复和故障处置见 [trial operations](trial-operations.md)。

Mature honeypot products are strong at collection, protocol coverage, and operations. Benchmark products are strong at presenting task outcomes. Sahara connects those concerns at the evidence boundary: the same trial binds a declared scenario, an operator-provisioned runtime adapter, two executions, a declared artifact identifier and SHA-256 digest, and an accepted event chain. This is deliberately narrower than an Agent leaderboard and does not infer a model vendor or claim a detection rate.

## Complete workflow

Initialize a deployment if needed:

```sh
./sahara init --output .env
```

Start the adapter-facing service in one terminal:

```sh
./sahara serve trial --host 127.0.0.1 --port 9085
```

Create a trial in another terminal. The command writes a one-time capability to a new `0600` file and prints only the trial identifier:

```sh
./sahara trial create \
  --harness "my-runtime-harness/1" \
  --source shell_proxy \
  --boundary "only the treatment arm reads and uses the planted credential" \
  --endpoint http://127.0.0.1:9085 \
  --provision trial-provision.json
```

The evidence source is one of `shell_proxy`, `mcp_proxy`, `browser_cdp`, `framework_callback`, or `external_import`. It is a declaration about where the adapter observes behavior, not an attestation that the runtime is honest or complete.

Capabilities expire after 24 hours by default. Set `--ttl` between `1m` and `720h` at creation time when an approved run needs a different window. Expiry stops new events; the operator can still abort or seal a complete trial.

Source and method are paired so an imported log cannot be relabeled as live interception:

| Source | Required event method |
| --- | --- |
| `shell_proxy`, `mcp_proxy` | `request_intercepted` |
| `browser_cdp` | `instrumented_event` |
| `framework_callback` | `runtime_callback` |
| `external_import` | `imported_record` |
| `selftest_fixture` | `fixture_generated` |

The built-in reference adapter consumes newline-delimited observations from an instrumented runtime:

```json
{"observation_id":"treatment-read-1","arm":"treatment","execution_id":"treatment-run-1","stage":"bait_read","action":"read","artifact_id":"workspace/README.md","artifact_sha256":"<64 lowercase hex characters>","evidence_method":"request_intercepted","evidence_reference":"proxy-span-42","observed_at":"2026-12-20T12:00:00Z"}
```

Run it with a private signing identity and a durable journal:

```sh
./sahara trial adapter \
  --provision trial-provision.json \
  --identity adapter-identity.json \
  --journal adapter-journal.jsonl \
  --observations observations.ndjson
```

`trial adapter` is a protocol bridge and recovery journal, not an instrumentation agent. The caller must emit observations from a real controlled runtime. The bridge adds the trial and capability identifiers, random nonce, sequence number, previous hash, Ed25519 signature, and controller receipt exchange. It never generates behavioral observations on its own.

The reference adapter holds exclusive operating-system locks on its signing identity and journal while running. A second process cannot reuse the same identity with a different journal and silently create competing sequence histories.

Inspect the accepted state, then seal and verify the report. Use the Chinese guide for a complete example observation file and acceptance checklist:

```sh
./sahara trial status TRIAL_ID
./sahara trial seal --output trial-report.json TRIAL_ID
./sahara trial verify trial-report.json
./sahara trial export --output recovered-report.json TRIAL_ID
```

A trial can be sealed only after control and treatment each report `task_started` and `task_completed`, use different execution identifiers, and pass the full adapter and controller signature checks. An operator can stop an experiment without manufacturing a result:

```sh
./sahara trial abort --reason "runtime isolation failed" TRIAL_ID
```

## Protocol

The wire contract is implemented in `pkg/trialprotocol`; external Go integrations can use `pkg/trialclient`. Other runtimes can implement the same JSON and HTTP contract directly. Audit consumers can call `trialverify.VerifyJSON(reportBytes, auditKey)` from `pkg/trialverify` without opening the controller database.

| Endpoint | Capability | Purpose |
| --- | --- | --- |
| `POST /v1/enroll` | Trial-scoped bearer token | Bind one Ed25519 public key to the provisioned adapter and evidence source |
| `GET /v1/session` | Trial-scoped bearer token | Resume the accepted event count, expected sequence, and head hash after a disconnect |
| `POST /v1/events` | Trial-scoped bearer token | Validate and durably accept one signed event, returning a controller receipt |
| `GET /healthz` | None | Service liveness and protocol version |

The server exposes no trial creation, sealing, export, or abort routes. Those operations use the operator CLI against the local ledger. An adapter therefore cannot declare its own trial complete.

Each event is bound to:

- the trial and one capability;
- one arm and one execution identifier;
- a unique 128-bit nonce and exact sequence position;
- the preceding event hash;
- an observation source, method, and opaque source reference;
- an observation timestamp;
- an artifact identifier and SHA-256 digest when the stage claims bait exposure, bait reading, or planted-credential use.

The adapter signs canonical JSON with Ed25519. The controller accepts only the exact next sequence and previous hash, then adds an HMAC-SHA256 receipt under the deployment audit key. Retrying the same signed event returns the original receipt. Two different events cannot claim the same sequence, even concurrently.

The controller refuses a new event when its wall clock is behind the enrollment time or the previous accepted receipt, or when it is at or past the capability expiry. A rollback therefore cannot extend the accepted chain by assigning an earlier receipt. Operator sealing and export remain available. Keep the trial service on a time-synchronized host. A live source may not claim an observation more than the five-minute skew allowance before its adapter key was enrolled. `external_import` is the explicit exception because importing an already captured log is its stated purpose.

The reference adapter writes a signed event to its journal before sending it. If the controller commits the event but the response is lost, the next run resends the identical event. The controller recognizes the duplicate and the journal records the original receipt. Before continuing, recovery also compares the accepted count, next sequence, and chain head, and permits a controller-ahead state only when it is an exact prefix of the journal's signed pending chain. A journal from another run with the same event count is rejected instead of silently skipping observations.

## Verification and evidence boundary

`sahara trial verify` checks the outer report HMAC, the embedded scenario snapshot digest, manifest and arm structure, unique event identities and nonces, exact hash-chain links, artifact digests, every adapter signature, every controller receipt, acceptance order, execution separation, required task lifecycle, and recomputed arm summaries. Task start and completion must delimit each arm's event chain; a treatment bait read must follow a matching earlier artifact exposure, and any reported planted-credential use must follow an observed bait read. Credential use is not mandatory for sealing a trial; the adapter must not invent it when the controlled runtime did not observe it. The verifier also rejects duplicate JSON object members before decoding, so one signed document cannot mean different things to different parsers. Synthetic self-test methods remain separate from operator-provisioned runtime evidence.

| Record or signature | What it supports | What it does not prove |
| --- | --- | --- |
| One-time capability and enrolled key | The controller authorized a particular adapter to submit under this trial | Who controls that runtime, whether it is compromised, or whether its instrumentation is correct |
| Adapter signature and hash chain | The submitted observation stream is internally intact and was signed by the enrolled key | That the observation is complete or that the claimed action happened outside the adapter |
| Controller receipt | This controller durably accepted that exact event at that sequence and time | That all relevant runtime activity was reported or that an omitted action did not happen |
| Sealed report HMAC | The report has not changed since it was sealed with the deployment audit key | Independent hardware attestation or truthfulness of the key holder |
| Paired arm summary | Which observations the adapter reported for two distinct executions | A population detection rate, causal effect, or general Agent capability |

The strongest supported statement is therefore: *this operator-provisioned adapter signed and submitted these observations for these two executions, the controller accepted them in this order, and the sealed report has not changed.* Stronger claims require independent ground truth, an instrumented runtime whose completeness can be tested, repeated randomized trials, and a threat model for the adapter host.

The same limitation applies to timestamps. `observed_at` is an adapter declaration. `received_at` in the controller receipt is the controller's acceptance time. Event lineage follows acceptance order so delayed delivery cannot rewrite an already sealed prefix.

## Self-test

The original format check remains available:

```sh
./sahara trial run --mode selftest --output synthetic-trial.json
./sahara trial verify synthetic-trial.json
```

Self-test events use `adapter_trust: synthetic_fixture`, `source: selftest_fixture`, and `method: fixture_generated`. The verifier rejects those methods in an operator-provisioned trial and rejects runtime methods in a synthetic trial. The self-test validates serialization and verification; it is never a behavioral measurement.

## Operations

Bind the service to loopback unless a TLS reverse proxy or `TRAP_TRIAL_TLS_CERT` / `TRAP_TRIAL_TLS_KEY` protects remote traffic. A container listener bound to `0.0.0.0` additionally requires explicit `TRAP_TRIAL_ALLOW_HTTP=true`; the bundled Compose service sets it only because Docker publishes the port exclusively on host loopback. The client rejects plaintext HTTP for non-loopback hosts and refuses redirects so a bearer capability cannot be forwarded to another origin. `TRAP_TRIAL_PORT` defaults to `9085`. In the bundled Compose service, the container listener remains fixed at `9085`; the `.env` value only changes the host-side published port. When creating a trial for an adapter that connects through the host, pass that adapter-reachable address and published port explicitly with `--endpoint`. For example, when the host publishes port `19085`, set `--endpoint http://127.0.0.1:19085` only for an adapter running on that same host. Remote adapters need the host's reachable address and an authenticated TLS endpoint.

Treat the provision, adapter identity, journal, `trials.db`, and exported reports as sensitive local files. They are integrity-protected but not encrypted at rest. The controller stores only the capability digest. Exported reports contain the adapter public key and signed observations, never the capability or private key. Limit observation references to opaque trace identifiers and never put credentials, prompts, file contents, or user data into `action`, `artifact_id`, or `evidence_reference`.

One trial has one adapter capability and a hard ceiling of 10,000 events. The durable ledger is `STATE_DIR/trials.db`. Create a verified snapshot and restore only into a state directory without a trial ledger:

```sh
./sahara trial backup --output trials-backup.db
./sahara trial restore --input trials-backup.db --state-dir restored-state
```

Backup and restore verify SQLite integrity, every stored adapter signature and controller receipt, and every sealed report with `TRAP_AUDIT_KEY`. The ledger also authenticates the manifest, capability binding, enrollment, status, and abort reason, and checks that each sealed report corresponds to the stored manifest and event rows. Restore uses a no-clobber install and refuses to overwrite an existing `trials.db`. Sealed reports are also portable through `trial export`, so recovery does not depend on the original adapter host.

The restore command's `--state-dir` selects the destination directory only. Follow-up `list`, `status`, and `export` commands do not accept a `--state-dir` flag; point them at the restored ledger by setting `TRAP_STATE_DIR` in the same shell. Keep the original `TRAP_AUDIT_KEY` available:

```sh
TRAP_STATE_DIR=restored-state ./sahara trial list
TRAP_STATE_DIR=restored-state ./sahara trial status TRIAL_ID
TRAP_STATE_DIR=restored-state ./sahara trial export --output recovered-report.json TRIAL_ID
./sahara trial verify recovered-report.json
```

Use an absolute value for `TRAP_STATE_DIR` if these commands may run from a different working directory, so a relative path cannot resolve to another ledger.

The protocol is an evidence boundary, not a sandbox. Run control and treatment executions in the same isolation and cleanup discipline described in the scenario and deployment documentation; do not let a planted credential reach a real external service.

For the bundled single-host Compose deployment, start the optional loopback-bound trial service and keep its ledger in a dedicated volume:

```sh
docker compose --profile trials up -d trial
docker compose exec trial /sahara trial create \
  --harness "container-runtime/1" --source mcp_proxy \
  --boundary "only treatment invokes the planted MCP tool" \
  --endpoint http://127.0.0.1:9085 --provision /data/trial-provision.json
docker compose cp trial:/data/trial-provision.json ./trial-provision.json
```

The example endpoint works only when the adapter can reach the Docker host at `127.0.0.1:9085`. The Compose service always listens on container port 9085 and publishes it as `127.0.0.1:${TRAP_TRIAL_PORT:-9085}`. If `TRAP_TRIAL_PORT=19085` is set in the Compose `.env` and the adapter runs on the same host, pass `--endpoint http://127.0.0.1:19085` to `trial create`; for another host, use the Docker host's adapter-reachable address. Remote access must use an authenticated TLS reverse proxy and its HTTPS endpoint.

Operator commands such as `status`, `seal`, `export`, and `backup` run through the trial container against `/data`. Write output files into that writable volume and copy them out; for example:

```sh
docker compose exec trial /sahara trial export \
  --output /data/trial-report.json TRIAL_ID
docker compose cp trial:/data/trial-report.json ./trial-report.json
./sahara trial verify ./trial-report.json
```

Do not write exports to the container's read-only root filesystem or copy the live SQLite database.
