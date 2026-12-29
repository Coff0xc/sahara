# Changelog

All notable changes to Sahara are documented here.

Format based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Version numbers are the `control.Version` string in `internal/control/server.go`.

## [Unreleased]

- Added timeline replay and read-only evidence exclusion. Operators can inspect which events were available at a selected time and see how the current rules interpret them.
- Preserved investigation revisions across late evidence, withdrawals and recovery. Sensors now retain read results until the control service confirms the matching batch.
- Improved FTP control channel compatibility and expanded local protocol regression coverage.
- Reduced repeated work in timeline replay, shared inventory lookups and the synthetic review queue.
- Added an opt-in, site-bound inventory with explicit zones and exposure, previewed placement changes, separate reviewer and publisher roles, and recoverable canary releases.
- Added scoped retention holds, verified summary windows, regional health views, and offline exercises for event replay, lifecycle receipts and disconnection.
- Added an offline site scope check for three deployment modes. Synthetic reports never authorize field collection.
- Separated ingress ledger setup and flush attempts in control metrics. Swarm and rule changes now persist with local update receipts and replica recovery.

### v3.0.0 development

- Export a versioned redacted ECS feed with durable cursors, task provenance and retention gaps.
- Aggregate repeated decoy notifications, limit delivery attempts by connector and retain evidence when notification capacity is exhausted. Expose durable delivery and failure metrics.

- Verify restored control audit, historical evidence and retained task handoffs offline. Record collector capacity refusals and unavailable live responses across restarts.
- Rehearse dual-node recovery and schema rollback with measured checkpoint loss, and document role-specific backup and key pairing.

### v2.14.0 development

- Retry bounded agent workspace transaction acquisition under SQLite writer contention, preserving capability checks and version increments without repeating an operation or commit.
- Apply the current evidence text redaction policy at capture and authorized historical export, including structured credentials and terminal recordings.
- Add opt-in trusted HTTP proxy attribution and per-source MCP session capacity; keep scoring weights stable against accidental mutation.
- Generate hybrid X25519 and ML-KEM-768 fleet enrollment keys while retaining compatibility with existing classic device keys and recovery artifacts.
- Validate the stock writer guards in paired database backups and accommodate cold management page asset loads within separate bounded gateway quotas.
- Apply trusted forwarding policy to PublicAI and pin the built-in TLS ingress to a mandatory metadata hop, while preserving operator-configured and direct local access.
- Redact historical AI journal reads and the Python compatibility exports, and validate URL host indicators before capture and export.
- Report mismatched shared correlation bindings, expose local MCP session capacity diagnostics and offer an opt-in admission window for new encrypted observations without expiring historical ciphertext.
- Plan and publish groups of HTTP decoys, review node deployment status and roll back a plan from the bilingual console. Add loopback-only Modbus and MQTT telemetry fixtures.
- Tag agent indicators and review correlated activity across sessions, nodes and protocols. Add optional public rule discovery with source checks, version history and rollback.
- Learn recurring behavior sequences from retained events on demand or on a schedule. Link matches to session evidence and support optional local model review.
- Refresh setup, sign-in, dashboards and investigations with keyboard navigation, responsive layouts and an assistant for guided operations.
- Add local site setup, offline preflight, scoped monitoring and SIEM accounts, verified control checkpoints and an optional rehearsal receipt.
- Check Windows file and directory permissions for control state, replica storage and collector queues. Add native Windows and macOS CI jobs.
- Show storage, queue coverage, retention, certificate and capacity diagnostics. Filter and page through delivery failures in the console.
- Extend synthetic HTTP asset handling, virtual SSH file reading, MCP resources, prompts and session termination, and synthetic model details and response streaming.

- Preregister independent protocol comparisons and add signed outcome scoring plus bilingual analyst trial materials.
- Split metrics from the overview and maintain normal event and dashboard counts transactionally in schema 16.
- Publish collector queue and capacity telemetry and add reproducible synthetic load and recovery checks.

### v2.13.0 development

- Compile versioned read-only workflows with synthetic templates, offline preview, per-node canaries and audited rollback.
- Share a read-only task object across verified HTTP, SSH and MCP handoffs and test five client surfaces on loopback.
- Add a bilingual task workbench with UTC timestamps, verified reverse tracing, evidence gaps and byte-preserving signed exports.
- Identify development builds as `2.13.0-dev` and migrate the control database to schema 15.

### v2.12.0 development

- Reconstruct workflow tasks from verified handoffs, with shared task counts and explicit gaps in retained evidence.
- Add versioned behavior assessment and permission risk, with evidence provenance in the API, workbench, exports and notifications.
- Identify the development build as `2.12.0-dev` and migrate to schema 14. Diagnostic receipt use remains observable without raising a high-priority alert.

- Keep HTTP and SSH workflow discovery and admission on the same sample. Report node-local protocol capabilities and suppress handoffs to unavailable destinations.
- Support SSH workflow discovery via read-only help and a service directory, with metadata-only evidence when recording is disabled.
- Identify schema 13 development builds as `2.11.0-dev`. Verify standalone Go source archives, linked module notices, and historical and live protocol checks in CI.

### Added

- Opt-in HTTP → SSH → MCP review handoffs using short-lived, single-use references and auditable links between sessions. Adds a natural-entry comparison runner and migrates the control store to schema 13. See [setup](docs/protocol-chain.zh-CN.md).

- Opt-in, read-only HTTP export and SSH maintenance workflows with a randomized revision, registered-node evidence, denied submissions and investigation filters. Includes a [persistent loopback pilot](docs/agent-implementation.zh-CN.md) and [local model and script comparisons](eval/agent-lab/README.md). Upgrade the control plane first.

- Opt-in MCP recovery ticket with session-bound snapshot selection, read-only preview, denied write attempts, stage filters and evidence-backed investigation summaries. Run `go run ./eval/mcp-recovery -workbench` for the disposable loopback lab. Upgrade the hub before enabling `TRAP_MCP_RESTORE_ENABLED` on registered nodes. See [deployment and rollback](docs/agent-recovery.md).
- Streaming, bounded-memory encrypted node outbox segments with a separate manifest checkpoint, full-archive verification, exact-source transactional pruning, and all-or-nothing idempotent restore (`archive-outbox`, `verify-archive`, `prune-archived-outbox`, `restore-archived-outbox`). A 10,000-row multi-segment queue exercises the archive path. This covers already admitted node outbox records only; it does not enable centerless HTTP/SSH responses or archive hub/AI/Agent storage.
- Distributed node deployment uses a pinned hub address and fail-closed nftables bridge policy; the optional Agent gateway moves off host networking and admits only its configured host-gateway peer. Linux host acceptance remains required before production use.
- Reproducible, group-disjoint evaluation splits with explicit weights and blind-test-only scoring when a split policy is declared. Split counts are verified outputs; this does not create a secured blind-test set or add ground-truth labels.
- Read-only scenario assignment lifecycle view in the management console, plus CAS assignment withdrawal and authenticated node cleanup self-report APIs. Withdrawal does not revoke credentials or remove files from nodes; path verification remains unavailable.
- Scenario deployment feedback API: administrators assign per-node desired bundle revision/digest with compare-and-swap, and registered nodes report loaded bundle identity; status distinguishes desired from self-reported applied and leaves path verification unavailable.
- Opt-in `ops-portal` multi-step web decoy chain (`internal/narrative`, `docs/narrative-chains.md`) with management console hot-toggle (global & per-node `narrative_profile` policy, plus `TRAP_NARRATIVE_PROFILE` fallback), source-map discovery, role-header gating, password body redaction, and scenario-bound `publicai` / SSH handoff.
- `TRAP_PUBLICAI_LATENCY_MS` (`0..15000`) and scenario-contextual synthetic responses in `internal/publicai`.
- Agent boundary trials with operator-provisioned one-time capabilities, Ed25519 adapter enrollment and event signing, durable controller receipts, authenticated ledger metadata, idempotent retry, chain-head-checked reference-adapter recovery, paired control/treatment sealing with artifact-lineage checks, strict JSON parsing, explicit synthetic-versus-runtime evidence separation, public protocol/client/offline-verifier packages, verified report export, and verified trial-ledger backup/restore.
- `sahara serve trial`, `trial create|adapter|status|list|seal|export|backup|restore|abort`, plus the retained `trial run --mode selftest` format check.
- Complete Agent boundary trial documentation: Chinese onboarding and evidence guide, normative protocol v1 reference, and deployment/backup/recovery runbook.
- Control-plane management and internal API reference, environment-variable configuration reference, and a Chinese documentation index.

### Changed

- Production backup and offline verification support both the default four-service topology and the optional `public-ai` fifth service, including its separate outbox and key-pairing check.
- Relicensed the public tree from MIT to **AGPL-3.0**.
- Renamed the project to **Sahara** across the Go module, Python package, CLI, images, environment variables, metrics, wire headers, and deployment paths. Existing investigation packs, AI journals, and live deployments require migration.
- Clarified Sahara's positioning as an AI-aware defensive honeypot; behavioral signals are investigation leads, not proof of AI identity.

### Fixed

- Backfill session `correlation_key` / `key_scheme` in `internal/engine` when a planted credential is disclosed or presented later in an existing session.
- Read trial enrollment and event-chain position from one SQLite snapshot when an adapter syncs a session, preventing a concurrent event commit from mixing the accepted count with a different chain head.
- Return a distinct `journal_capacity_reached` 503 from the standalone AI decoy while preserving `recording_unavailable` for other recorder failures; stored events are never evicted.
- Quarantine malformed or identity-mismatched Agent outbox rows by preserving their original payload in the dead-letter table, then continue replaying healthy queued records.
- Emit the final chat-completion SSE usage frame with consistent chunk metadata and `choices: []`; validate it with a local frame test and optional official SDK checks. The Python 3.60.0 SDK passed in this workspace; the Node SDK was unavailable and skipped.
- Add offline `ai-migrate` for a full AI journal: verify a consistent snapshot, preserve sequence/timestamps/indexes/ciphertext into a larger new database, verify it, and install without replacing the source or switching the service.

### Security

- Upgraded the Go toolchain to 1.27.5 and `golang.org/x/net` to v0.64.0 to address Go standard-library advisories and GO-2026-7051.

## [2.10.1] - 2026-11-30

First public source release.

### Added

- Public GitHub layout: AGPL-3.0 license, legal/security policy, CI, issue/PR templates, Dependabot, release workflow, secret scan.
- Credential correlation across HTTP/SSH/AI (`/api/v1/events/{id}/chain`, `TRAP_CORRELATION_KEY`, schema 11).
- Public OpenAI-compatible adapter (`internal/publicai`, optional `public-ai` profile).
- Scenario compiler and eval harness (`eval/scenario-01`, `eval/credential-chain-demo`, deploy-acceptance scripts).
- Additional gateway / lure-protocol packages used by the 2.9–2.10 work.

### Changed

- Runtime version string set to `2.10.1`. Default compose image tag `sahara:2.10.1`.
- Operator docs rewritten without deployment hostnames or addresses.

### Security

- Production evidence packs, vendor source mirrors, SQLite outbox samples, and operator access notes are excluded from the public tree.

## [2.7.0] - 2026-11-30

HTTP/SSH protocol contract, planted-credential evidence, and exec session mode.

## [2.6.0] - 2026-11-30

Protocol contract, POSIX-ish shell, planted SSH credentials.

## [2.5.0] - 2026-11-29

HTTP pause/offline passive evidence, evidence key history (schema 8), SSH terminal mode, scenario credential status. See `docs/release-v2.5.md`.

## [2.4.1] - 2026-11-28

Collection reliability, evidence integrity, dead-code removal.

## [2.4.0] - 2026-11-28

Versioned scenarios, isolated production operations, standalone compose and host egress. See `docs/release-v2.4.md`.

## [2.3.0]

Imported Go 2.x baseline (HTTP/SSH/MCP hub and nodes, Python 1.2 retained as oracle).
