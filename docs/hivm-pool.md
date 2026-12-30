# Isolated microVM pool

[简体中文](hivm-pool.zh-CN.md)

Use `sahara-hivm pool` on a dedicated, authorized Linux amd64 machine for synthetic workloads that require operating-system semantics. A lease starts an approved Firecracker binary with a clean, read-only image and no guest network, vsock, console input, or Firecracker API socket. The local operator requests each allocation at a task boundary. The operator provides the task identifier and the digest of the evidence at that boundary. Sahara's default HTTP, SSH, and MCP interpretation continues independently. Keep the pool disabled until target-host acceptance passes.

## Installation

1. Use an amd64 Linux host with systemd, cgroup v2 CPU, memory and PID controllers, and a working `/dev/kvm` owned by root with a dedicated group and group read/write permissions. Reserve host capacity for auditing and cleanup. Run one pool configuration per dedicated host.
2. Create a local system account with its own primary group, no login shell, no home, and no additional privileges. Record the numeric UID and GID. The transient unit receives access to the KVM group. Install `sahara-hivm` as `/usr/local/bin/sahara-hivm`.
3. Install approved files into `/var/lib/sahara-hivm-assets` with root ownership. Approve a Firecracker release binary, compatible kernel, inert bootable raw root disk and, if needed, compatible initramfs. Pin each file to its approved SHA-256 digest. The pool checks the digest of each private file copy before startup. The source files and their parent directories must be root-owned, free of symlinks and writable by root alone.
4. Create `/etc/sahara-hivm` owned by root with mode 0750. Store the configuration below as `/etc/sahara-hivm/pool.json` with mode 0600 and replace the IDs and digest strings with the approved values. Leave `/var/lib/sahara-hivm` absent for initialization. Its parent must be root-owned and writable by root alone.

```json
{
  "version": 1,
  "site": "lab-eu",
  "state_dir": "/var/lib/sahara-hivm",
  "run_uid": 61234,
  "run_gid": 61234,
  "firecracker": {
    "path": "/var/lib/sahara-hivm-assets/firecracker",
    "sha256": "FIRECRACKER_SHA256"
  },
  "kernel": {
    "path": "/var/lib/sahara-hivm-assets/kernel",
    "sha256": "KERNEL_SHA256"
  },
  "rootfs": {
    "path": "/var/lib/sahara-hivm-assets/rootfs.ext4",
    "sha256": "ROOTFS_SHA256"
  },
  "max_lease_seconds": 120,
  "max_idle_seconds": 90,
  "max_instances": 2,
  "max_vcpus": 2,
  "max_memory_mib": 512,
  "max_reserved_cpu_seconds": 180,
  "max_asset_bytes": 1073741824
}
```

Use lowercase hexadecimal SHA-256 digests. The optional `initrd` object has the same fields as `kernel`. For an alternate state path use a root-owned parent that the service account can traverse. Use `/var/lib` or `/opt` so the stage is visible inside the systemd service sandbox. Use a local filesystem with durable atomic rename and a dedicated capacity or quota reserved for the pool.

```sh
sudo sahara-hivm pool check
sudo sahara-hivm pool init
sudo sahara-hivm pool status
sudo install -m 0644 deploy/firecracker/sahara-hivm-pool-reconcile.service /etc/systemd/system/
sudo install -m 0644 deploy/firecracker/sahara-hivm-pool-reconcile.timer /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now sahara-hivm-pool-reconcile.timer
sudo sahara-hivm pool enable
```

The supplied units use the default configuration and state paths. Adapt the conditions and command if using another path. `check` validates host prerequisites and stage sizes. `enable` verifies prerequisites and reconciles the existing ledger. The initial ledger is disabled. The configuration fingerprint is pinned when the ledger is created. To change the configuration, stop new reservations, drain the old pool, archive the old private ledger and configuration together, then initialize a dedicated state directory for the new configuration.

## Request, inspect and retire

Run the commands locally as root. Use a unique, site-local synthetic task ID and keep the input evidence object in the approved evidence store.

```sh
before=$(sha256sum /var/lib/sahara-lab/evidence/approved-input.json)
before=${before%% *}
sudo sahara-hivm pool request -task lab-task-001 -before-sha256 "$before" \
  -vcpus 1 -memory-mib 128 -seconds 60
sudo sahara-hivm pool status
sudo sahara-hivm pool retire -lease "$lease_id"
```

Set `lease_id` to the returned `lease.id` before retiring. If approved output evidence exists, pass its verified digest to `retire -after-sha256`. The pool records the supplied digests and host lifecycle independently of the VM. Unit activation proves the sandboxed VMM is running. Workload completion and guest events require separate approved measurements. The ledger stores IDs, digests, reason codes and timestamps. Keep evidence objects and lifecycle output in the authorized site store.

An isolated decision has `tier=isolated`. A protocol decision has `tier=protocol` with a reason such as `pool_disabled`, `quota_reached`, `host_unavailable`, `host_quarantined`, `pool_busy` or `launch_failed`. Retain the returned decision in task evidence so lock contention can be counted. Continue the eligible task through the protocol tier after a protocol decision. Retrying the identical task request returns the active lease or the terminal result. A different request with the same task ID is refused.

| Control | Enforced limit |
| --- | --- |
| Concurrency | Aggregate active and potentially active leases |
| CPU | Per-unit CPU quota and sum of reserved vCPU-seconds |
| Memory | Guest memory plus a 64 MiB VMM allowance per lease and per-unit hard limit |
| Storage | Total bytes reserved for private artifact copies, read-only root drive and stage |
| Network | No guest NIC, isolated host network namespace and no IP socket families for the VMM |
| Lifetime | Earliest of requested duration and idle ceiling. Leases have no renewal and systemd enforces a hard runtime limit |
| Recovery | Disarm the staged executable, stop interrupted, expired or unverified units, verify the cgroup is empty and remove the remaining private stage before releasing capacity |

The ledger caps stored leases at 10,000 per configuration. Plan controlled archival before reaching that limit. Preserve each archive under the site's evidence retention policy. Reconcile also runs before admission to an enabled pool. If strict unit and cgroup checks fail, the ledger disables admission and marks the host quarantined. Once cleanup is independently verified, run `enable` to release quarantine. Status remains queryable while quarantined. `disable`, `reconcile` and `retire` return a failing status while quarantine remains, so operators can alert on the result.

The live pool validates the lifecycle receipt sequence and the sum of all unreleased commitments when reading or saving its ledger. A terminal record must include the reservation, finalization and verified-destruction receipts in order. Preparing, running, finalizing and quarantined leases retain their entire reservation. The `reserved` and `limits` fields in `pool status` report the corresponding instance, vCPU, memory, CPU-second and artifact-byte amounts. These are capacity commitments, not measured resource consumption. The pool rechecks the lease deadline after host verification and durable publication. An elapsed lease is finalized instead of returned as an active decision. An inconsistent ledger is refused without silently dropping uncertain commitments. Preserve the original record and arrange independent host cleanup and verification if its integrity cannot be established.

For an offline review, copy the approved configuration and retained ledger into a private local directory, with private regular-file permissions. Supply the ledger SHA-256 recorded independently when it was retained:

```sh
sahara-hivm pool review-ledger -config ./review/pool.json -ledger ./review/ledger.json \
  -ledger-sha256 "$retained_digest"
```

The command uses the same configuration, lifecycle and aggregate-budget validator as the live path. It reports a `recorded_status` snapshot and `target_host_verified=false`, without opening or starting a VM or contacting the original host. Offline case acceptance also checks chronology and recorded reservation history using the pinned case evidence. An archived or syntactically valid ledger by itself does not establish physical isolation, successful guest execution or verified destruction on its original host.

## Stop and roll back

```sh
sudo sahara-hivm pool disable
sudo sahara-hivm pool status
sudo systemctl disable --now sahara-hivm-pool-reconcile.timer
```

Confirm all leases report `destroyed` before retiring the host, preserve the root-only ledger and its corresponding configuration, then remove the pool units and binary according to the site's retention procedure. If destruction cannot be verified, isolate the host and leave the reconciliation timer active. Base protocol services stay available under their existing deployment and configuration.

## Target-host acceptance

Run with exclusively synthetic images and approved internal evidence. Record the exact commit, Linux/kernel version, systemd version, Firecracker and image digests, machine type and site budget. Capture actual measured results before approving pool use.

| Exercise | Required evidence |
| --- | --- |
| Fresh boot and task isolation | Two sequential leases of the same approved root image with distinct stage directories, verified image digests, empty prior cgroup, missing prior directory and equivalent workload start state |
| Outbound isolation | Dedicated test guest reports the absence of guest NICs and is unable to reach an approved isolated test listener, while an independent host capture observes no guest-originated traffic |
| Resource contention | Concurrent authorized leases at configured limits, recorded CPU and memory observations, refusal counters and a working protocol-tier task while the next lease is refused |
| Interrupted lifecycle | Stop the root operator during staging on the dedicated host, restart the host, then verify boot-ID reconciliation, destroyed unit and stage state, and admission only after recovery |
| Stop and quarantine | Expiry and operator shutdown both remove the unit and stage. In the controlled cleanup-failure exercise, quarantine blocks new admission until cleanup is proven and an operator enables the pool |
| Measured cost | Record lease launch and verified destruction latency, aggregate usage and refusal rates at the proposed site concurrency |

The Go tests verify software invariants and configuration construction. Target-host KVM boot, workload evidence, egress measurements, isolation between guests and power-loss acceptance require the separate host exercises above.

## Bind a retained protocol session

An operator selects a retained HTTP, SSH or MCP read from a v2 signed site case.
An approved business revision and a matching site are required. The preview
fixes the selected session, case and inventory digests, deployment generation,
one vCPU, 128 MiB and the requested lifetime. The explicit approval digest
binds those values to the existing pool request ledger.

```sh
sahara-hivm pool preview-case -case case.json -public site.pub -site northwind
sudo sahara-hivm pool request-case -case case.json -public site.pub \
  -site northwind -approve-sha256 "$REVIEWED_DIGEST"
```

Keep trusted keys and pool configuration under the site's administrative
control. Use the same `-event` and `-seconds` on both commands if overriding
defaults. A repeated request uses the same event task ID. A different approval
for an already reserved event cannot allocate a second guest.

The configured Firecracker guest gets a second read-only drive with one sector
containing the approved task ID and digest. Configure the approved guest image
with the checksummed `sahara-guest-linux-amd64` candidate program and run
`sahara-guest read-case` to read that sector from `/dev/vdb`. Admission
continues through the pool's existing quota, expiry and cleanup paths. Network
and console-input isolation continue to apply. A lease receipt attests to the
host-side lifecycle. Acceptance of guest reading the drive, cross-lease erase
and the power-loss paths requires the dedicated KVM host.

### Restore a scoped business read

Add `-replay` to both `preview-case` and `request-case` and approve the
resulting digest. Use a checksummed image built with the supplied
`sahara-guest-case.service` and guest binary. The image restores the case's
typed business proof from the read-only input and evaluates its retained read.
The proof carries the approved asset, revision, inventory and observed state.
The guest writes a single lease-bound receipt to the fixed result disk and
flushes it. The VMM can write only to that file in its private stage.

After stopping the unit, the host recomputes the expected read and compares the
receipt against the approved input and lease. The ledger records `matched`,
`missing`, or `invalid` before cleanup. Only a match gets a result digest.
The digest is a reconciliation record for the scoped workload. Dedicated KVM
acceptance is still required for image boot, device order, guest flush and
power-loss recovery.

Before returning to a binary that predates scoped replay, drain the pool, retain
the complete newer ledger and approved artifacts, and reinitialize the old
binary against a separate state directory. Keep the newer ledger with its
results and destroyed lease records.
