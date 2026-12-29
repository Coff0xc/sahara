# Sahara 3.0 datasheet

[Product overview](../README.md) · [简体中文](datasheet.zh-CN.md) · [Configuration](operations-reference.md) · [Changelog](../CHANGELOG.md)

**3.0.0 · Control schema 23 · Self-hosted · AGPL-3.0**

For isolated deception sites, SOC case review and agent permission trials. The limits below describe software settings. Measure throughput, sustainable concurrency, recovery time and disk consumption on the target system.

## Distribution and data

| Item | Specification | Deployment check |
| --- | --- | --- |
| Native programs | Windows, Linux and macOS, each on amd64 and arm64 | Run `version --json` and `self-test` on the target device |
| Container and helpers | Linux amd64 image and two separate Linux amd64 isolation helpers | Validate host capabilities, isolation and capacity separately |
| Supply chain | Source, CycloneDX SBOM, provenance, release notes and SHA-256 inventory | 14 release attachments. Authenticate digests independently. Signed offline updates require separate approval |
| Local build | Go 1.27.5. The demo uses synthetic data on loopback | Provide cached dependencies or access to a Go module source |
| Storage boundary | One SQLite control database per site, local node outboxes, optional synchronous recovery replica | Budget separately for the primary, WAL, queues, replica, backups and independent journals |
| Outputs | Redacted ECS 8.17 events, NDJSON, signed cases, audit and operations reports | Pseudonymous case IDs remain linkable within a site. Restrict case access and distribute verification keys independently |

## Services and networking

| Role | Program port or path | Deployment notes |
| --- | --- | --- |
| Private control hub | `9000` | Console and management API. Split deployments expose node TLS ingress on `9443` |
| HTTP / MCP | `8080`, `/mcp` | Shared listener. The program defaults MCP off. Standalone Compose enables it |
| Virtual SSH | `2222` | The standard emulator records activity and keeps commands inside the simulation |
| Redis, FTP, MySQL, SMTP decoys | Disabled by default | Standalone Compose enables `6379`, `2121`, `3306` and `2525` respectively |
| AI journal / compatible API | `9083` / `9084` | Optional HTTPS ingress on `8443` defaults to `9083` |
| Internal agent / boundary trials | `9090` / `9085` | Separate roles. Back up the trial ledger independently |
| Management login / gateway | `9082` / `9099` | Trusted networks only. Management login and API authorization are separate checks |

Standard roles bind to loopback by default. Check Compose host mappings before exposing approved decoy ports. HTTP jobs, SSH jobs and cross-protocol handoffs have separate opt-in settings. Modbus/TCP and MQTT fixtures run on loopback only.

## Placement and capacity

| Parameter | Default or specification | Scope |
| --- | --- | --- |
| Resource catalog | 1,045 resources in 90 groups | Read-only HTTP paths, up to 24 assigned per node |
| `TRAP_MAX_NODES` | 20 | 1–20 registered nodes per hub |
| `TRAP_RETENTION_DAYS` | 7 days | 1–365 days. Check retention holds separately |
| `TRAP_MAX_EVENTS` | 100,000 | 100–10,000,000 hub events. The hub refuses new events at capacity |
| `TRAP_SPOOL_LIMIT` | 10,000 | 10–100,000 rows per queue using this limit |
| `TRAP_MINIMUM_DISK_MB` | 64 MiB | Free-space readiness threshold. Size the full volume independently |
| `TRAP_SSH_CONNECTIONS` | 64 | Configurable ceiling of 1–1,024 concurrent connections |
| `TRAP_NOTIFICATION_PER_MINUTE` | 30 | 1–600 attempts per connector per UTC minute |

## Pilot acceptance worksheet

| Check | Record at the site | Acceptance criterion |
| --- | --- | --- |
| Alerts and review | Routine task, authorized denial, false positives and reviewer | Reviewer distinguishes both tasks and locates the underlying events |
| Deployment | Planned and applied revisions, route check, end-to-end receipt | Matching revisions and a confirmed test receiver |
| Queue and recovery | Sustained and peak rates, p95, backlog, duplicates, missing IDs, RTO and RPO | Zero loss of durably queued observations in the agreed outage window. Report checkpoint loss separately |
| Data control | Owner, access log, key generations and retention period | Site approval, verified restore into a separate directory and successful signature check |

[Architecture](showcase/architecture-en.svg) · [Runtime states](showcase/runtime-en.svg) · [Synthetic results and missed targets](enterprise-lab/latest-results.zh-CN.md) · [Production acceptance](production-acceptance.md)
