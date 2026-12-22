# Changelog

All notable changes to Sahara are documented here.

Format based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
Version numbers are the `control.Version` string in `internal/control/server.go`.

## [Unreleased]

### Added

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
