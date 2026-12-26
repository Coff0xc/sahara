<p align="center">
  <a href=".github/assets/cover.jpg"><img src=".github/assets/cover.jpg" width="100%" alt="Sahara cover · view original image"></a>
</p>

# Sahara

[![CI](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml/badge.svg)](https://github.com/Coff0xc/sahara/actions/workflows/verify.yaml)
[![Release](https://img.shields.io/github/v/release/Coff0xc/sahara)](https://github.com/Coff0xc/sahara/releases)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-red.svg)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8.svg)](go.mod)

**中文：[README_ZH.md](README_ZH.md)**

Sahara is an **open-source deception and defense validation platform for AI agent security**. Security teams can build synthetic enterprises, trace activity across HTTP, SSH, MCP, and OpenAI-compatible decoys, and verify investigation evidence offline. The defense lab also runs in an isolated environment with the decoy listeners turned off.

It is designed to capture tool use, prompt-override attempts, and planted-credential reuse in authorized environments. It **does not identify AI with certainty**: people and scripts can produce the same signals, so labels such as `suspected_agent` are investigation leads, not verdicts.

The [v2.10.1 release tag](https://github.com/Coff0xc/sahara/releases/tag/v2.10.1) uses schema 11. The later main build `0c0a41d` also reports 2.10.1 and uses schema 12. Check both the build and the database version before upgrading. The runtime uses a Go binary in a distroless image. The Python tree under `src/` is a 1.2 compatibility oracle.

**Unreleased Issue #33 integration candidate (2.14.0-dev)** upgrades the control database to schema 22 on open, including when workflows are disabled. Verify the runtime with `sahara version --json` and match it to `release-provenance.json`. Verify the upgrade on an isolated backup.

For rollback, use the earlier binary with its matching pre-upgrade checkpoint or the verified, limited schema 15 projection described in the [recovery runbook](docs/recovery-operations.md). [Candidate delivery and verification](docs/issue-33-delivery.md) · [HTTP, SSH and MCP handoffs](docs/protocol-chain.zh-CN.md) · [Reports and synthetic experiments](docs/agent-pilot/README.md)

> Use it only on hosts you own or have **written** authorization to instrument. [LEGAL.md](LEGAL.md) · [SECURITY.md](SECURITY.md)

## What you can verify with the candidate

- **Synthetic enterprise scenarios.** Generate an artifact search or data catalog from a fixed input and business calendar. HTTP and MCP read live revisions, and SSH exposes a bounded snapshot. The investigation timeline shows the retained business revision, effective time, and SSH snapshot time. [Scenario compiler and rollout](docs/scenario-compiler.md)
- **Investigation cases.** Open retained evidence in the English or Simplified Chinese workbench, record reviewed associations and withdrawals, and verify a signed, redacted export with a trusted public key. [Investigation cases](docs/investigation-cases.md)
- **Offline defense lab.** Use `sahara defense-lab compare` to start four isolated policy branches from the same synthetic checkpoint and compare security outcomes and normal business impact. Use `sahara defense-lab history` to compare evidence known at a historical point with the view reconstructed from later records. [Candidate delivery and verification](docs/issue-33-delivery.md)

The v3.0–v10.0 roadmap covers authorized enterprise digital twins, historical reconstruction and parallel experiments, six coordinated defensive roles, authorized response integrations, an independent Agent benchmark, and a voluntary intelligence exchange. The cluster objectives of 100,000 durably acknowledged events per second and 180 days of retention remain verification targets. [Roadmap #13](https://github.com/Coff0xc/sahara/issues/13) · [Technical acceptance plan #33](https://github.com/Coff0xc/sahara/issues/33)

## What you get

- **[MCP recovery workflow](docs/agent-recovery.md)** (unreleased, opt-in) — validate snapshot choice and replay count, then record and deny attempts to apply preview-only plans. [Design review and related projects](docs/agent-honeypot-review.zh-CN.md)
- **HTTP decoy** — scenario files, a discovery chain, optional `/mcp`
- **SSH decoy** — `golang.org/x/crypto/ssh`, in-memory filesystem, planted passwords, command-level replay (not key-by-key TTY video)
- **Fake OpenAI API** — `/v1/chat/completions`, hashed keys, budget; evidence does not store prompt bodies
- **Low-interaction extras** — Redis, FTP, MySQL, SMTP listeners for opportunistic scans
- **One hub, up to 20 Linux nodes** — per-node tokens (hub stores digests), SQLite outbox with individually encrypted evidence, optional cluster correlation key
- **Workbench** — sessions, source allowlists, ATT&CK-style labels, HMAC-signed investigation packs (200 events per page)
- **Controlled Agent boundary trials** — an opt-in trial service with one-time adapter capabilities, Ed25519-signed observations, durable receipts, paired control/treatment executions, and reports verified offline. It records adapter-submitted observations; it is not an Agent identity classifier or runtime attestation system.
- **Deploy files** — Compose, nftables egress, standalone provision, optional HTTPS admin gateway

Runtime image has **no** Python, Cowrie, Twisted, or host shell.

## What this is not

| Claim you might assume | Reality |
| --- | --- |
| “This tells me it was ChatGPT / Claude / a person” | Labels such as `suspected_agent` mean planted bait or tool-shaped input was followed. People and scripts can do the same. |
| “The client read the file / saw the reply” | `delivery_written` means the decoy generated and queued evidence. It does not prove the client received bytes. |
| “Drop-in Cowrie / T-Pot / OpenCanary” | Different product. No Elastic stack, no community hpfeeds, no real command execution, no SFTP download honey. |
| “Compose is my firewall” | Admin binds loopback. **Host nftables** must pin egress. Dedicated VM. Do not co-host with business data. |
| “OpenSSH clone” | Enough protocol to look like a box and record commands. Fingerprintable if someone tries. |
| “Offline full deception” | If the hub is down, HTTP returns 503; SSH uses a short policy cache, then stops normal commands. |

## Who it is for

Security teams who can dedicate Linux VMs to deception and need **one investigation trail** across web, SSH, MCP, and fake model APIs — including “this planted key was later used on another node.”

If you need a multi-protocol appliance with Elastic, use T-Pot. If you need a high-interaction SSH proxy to a real jail, look at Cowrie proxy mode. Sahara focuses on stateful, AI-aware decoys, encrypted evidence, and small clusters.

The repository also includes an [experimental Firecracker path](docs/high-interaction.md) with a real guest OS. It is a separate staging experiment with its own prerequisites and event log; the standard image and Compose services do not start it.

## How it is put together

```mermaid
flowchart LR
    visitor[Visitor] --> decoy[HTTP / SSH / AI / extra ports]
    decoy -->|HTTPS + node token + sealed evidence| hub[Control hub]
    decoy --> outbox[Node SQLite outbox]
    op[Operator] -->|SSH tunnel or admin HTTPS| ui[Workbench]
    ui --> hub
    hub --> db[(SQLite WAL)]
    operator[Trial operator and controlled runtime] -. optional trial workflow .-> trial[Trial protocol service]
    trial --> trialdb[(Separate trial ledger)]
```

The hub never shares disks with nodes. Nodes never hold the admin token or the audit key. Ingest TLS does not expose the management API.

The optional Agent trial service is a separate listener and ledger. Trial provisioning, sealing, and ledger operations use the operator CLI; adapters submit only the public trial protocol.

## Ports (defaults)

| Bind | Port | Role |
| --- | --- | --- |
| public | 80 | HTTP decoy |
| public | 2222 | SSH decoy (leave host SSH on 22) |
| public | 6379 / 2121 / 3306 / 2525 | Redis / FTP / MySQL / SMTP lures |
| loopback | 9000 | Workbench — tunnel only |
| loopback | 9085 | Optional Agent trial protocol service |
| public TLS | 443 / 8443 | Optional admin HTTPS / AI path via [deploy/admin-https.md](deploy/admin-https.md) |
| nodes → hub | 9443 | HTTPS ingest |

## Requirements

- Dedicated Linux VM (or several). Docker Engine + Compose v2
- Go 1.27+ only if you build from source
- You will generate TLS material and env files locally. None of that belongs in git

## Quick start

Install from source:

```bash
git clone https://github.com/Coff0xc/sahara.git
cd sahara
go test ./...
go build -o dist/sahara ./cmd/sahara
./dist/sahara version
```

Binaries for Linux / macOS / Windows are on [Releases](https://github.com/Coff0xc/sahara/releases).

Synthetic checks (no public listener):

```bash
go run ./eval/scenario-01
go run ./eval/credential-chain-demo
go run ./eval/mcp-recovery
```

Image and secrets file:

```bash
docker build -t sahara:2.14.0-dev .
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD:/work" -w /work \
  sahara:2.14.0-dev init --output hub.env
chmod 600 hub.env
```

`init` writes tokens into `hub.env` and **does not print them**. Do not commit that file.

**Run it for real** on a dedicated host: [deploy/standalone.md](deploy/standalone.md). Split hub/nodes: `deploy/compose.hub.yaml` + `deploy/compose.node.yaml`. Day-to-day commands: [docs/usage.md](docs/usage.md). The optional Agent trial service uses the separate `trials` Compose profile and has its own data volume and protocol; start with the [documentation index](docs/README.md) or [trial operations runbook](docs/trial-operations.md).

Same `TRAP_CORRELATION_KEY` on every node if you want one chain for a planted secret. New nodes can get a hub-derived value; old nodes you edit by hand. [docs/upgrade-2.9.md](docs/upgrade-2.9.md)

## CLI

The list below is a quick overview, not the full command syntax. Valid serve roles are control, sensor, terminal, agent, publicai, gateway, and trial; access and aidecoy use separate serve forms. sahara help is also a short overview and omits publicai/gateway. For all flags and write boundaries, see the [CLI reference](docs/cli.md).

    sahara help
    sahara init [--output FILE]
    sahara serve ROLE [--host HOST] [--port PORT] [--state-dir DIR]
    sahara serve access [--host 127.0.0.1] [--port 9082]
    sahara serve aidecoy --gateway FILE [--host HOST] [--port PORT] [--state-dir DIR]
    sahara scenario synthesize --input FILE [--revision NUMBER]
    sahara scenario generate --spec FILE --output DIR
    sahara scenario-verify --bundle FILE --gateway FILE
    sahara defense-lab compare --input FILE [--history FILE] [--require POLICY]
    sahara defense-lab history --input FILE
    sahara case-verify --public FILE CASE.json
    sahara backup [--state-dir DIR] DESTINATION
    sahara restore [--state-dir DIR] SOURCE
    sahara verify-audit [--state-dir DIR]
    sahara verify-report [--state-dir DIR] REPORT.json
    sahara ai-backup --database FILE --output FILE
    sahara ai-migrate --database FILE --output NEW_FILE --max-events N
    sahara ai-verify --database FILE
    sahara outbox-verify --database FILE [--control-database FILE]
    sahara terminal-health [--check-banner] [--host HOST] [--port PORT]
    sahara health --url URL [--timeout 3s]
    sahara trial create|adapter|status|list|seal|export|abort|backup|restore|run|verify ...
    sahara version

For AI journal capacity migration and service cutover, see the [AI decoy operator guide](docs/ai-decoy-v2.4.md).

Verify an investigation pack **on the hub** (or a host that already has the audit key). Do not ship the audit key out.

```bash
./sahara verify-report investigation.json
```

HMAC means the file was not altered after export. It does not mean the event is “real AI.”

## Evidence, in plain words

1. A node sees a request or SSH command.
2. It stores a sealed blob (Fernet). The hub wraps node keys with the audit key.
3. Events have UUIDs; retries do not double-count.
4. If a planted credential is reused, `/api/v1/events/{id}/chain` joins the trail when the correlation key matches.
5. You export a pack: redacted summaries, IOC **strings** (not live lookups), SHA-256, HMAC.

Treat packs as forensic files. They can contain visitor IPs.

## Repository

```
cmd/sahara          control / sensors / CLI
cmd/sahara-gateway  extra gateway binary
internal/           product code (not a public Go API)
deploy/             compose, nftables, provision
docs/               architecture, protocols, upgrades
eval/               synthetic scenarios
src/  tests/        Python 1.2 oracle
third_party/        Go dependency license texts
```

Production dumps, operator host files, and third-party source mirrors are **not** published. [docs/evidence/README.md](docs/evidence/README.md)

## Docs

| Doc | What |
| --- | --- |
| [docs/architecture.md](docs/architecture.md) | Trust boundaries |
| [docs/product-capabilities.md](docs/product-capabilities.md) | Implemented vs claimed |
| [docs/usage.md](docs/usage.md) | Operator cookbook |
| [docs/cli.md](docs/cli.md) | Complete command reference |
| [deploy/standalone.md](deploy/standalone.md) | Single-host install |
| [docs/mcp.md](docs/mcp.md) | MCP decoy |
| [docs/public-ai-adapter.md](docs/public-ai-adapter.md) | Fake OpenAI API |
| [docs/ai-decoy-v2.4.md](docs/ai-decoy-v2.4.md) | Independent AI decoy and encrypted journal |
| [docs/narrative-chains.md](docs/narrative-chains.md) | Optional multi-step business narrative |
| [docs/high-interaction.md](docs/high-interaction.md) | Experimental Firecracker guest |
| [docs/scenario-compiler.md](docs/scenario-compiler.md) | Synthetic enterprise and scenario bundles |
| [docs/issue-33-delivery.md](docs/issue-33-delivery.md) | Candidate delivery, offline comparisons, deployment, and verification gaps |
| [docs/investigation-cases.md](docs/investigation-cases.md) | Case review and verification of signed exports |
| [docs/agent-boundary-trials.md](docs/agent-boundary-trials.md) | Agent boundary trials overview and evidence limits |
| [docs/agent-boundary-trials.zh-CN.md](docs/agent-boundary-trials.zh-CN.md) | 中文完整接入、事件顺序、排障和验收指南 |
| [docs/trial-protocol-v1.md](docs/trial-protocol-v1.md) | Trial HTTP/JSON protocol and signatures |
| [docs/trial-operations.md](docs/trial-operations.md) | Trial deployment, backup, recovery, and incident runbook |
| [docs/management-api.md](docs/management-api.md) | Control-plane management and internal API reference |
| [docs/configuration.md](docs/configuration.md) | Environment and listener configuration reference |
| [docs/metrics.md](docs/metrics.md) | `/metrics` and chain fields |
| [docs/backup-recovery-v2.4.md](docs/backup-recovery-v2.4.md) | Backup / restore |
| [docs/third-party.md](docs/third-party.md) | Licenses |
| [CHANGELOG.md](CHANGELOG.md) | Releases |
| [SECURITY.md](SECURITY.md) | Vulnerability reports |

All current topics and historical records: [documentation index](docs/README.md).

## Development

```bash
make ci
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
```

Python oracle (optional): `uv sync --locked --extra dev` then ruff / mypy / pytest as in the Makefile comments and [CONTRIBUTING.md](CONTRIBUTING.md).

`RUN_CONTAINER_TESTS=1` boots a throwaway hub and two nodes. Logs go to gitignored `artifacts/`.

## License

[AGPL-3.0](LICENSE). If you run a modified copy as a network service, you must offer complete corresponding source. Third-party notices: [NOTICE](NOTICE). Patches: [CONTRIBUTING.md](CONTRIBUTING.md).
