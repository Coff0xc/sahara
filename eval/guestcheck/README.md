# Isolated Linux guest checks

Run these checks from the repository root. They exercise the Linux executable, file permissions, recovery mirror, queue and process restarts, doctor, encrypted site restore and the previous control schema migration. Every test binary runs as UID/GID 65534. The small init is compiled only with the `sahara_guestcheck` tag. It runs as PID 1, mounts kernel interfaces, requires loopback as the only interface, and launches the fixed suites. There is no guest shell, NIC, host filesystem mapping or block drive. The wrapper terminates its own diskless QEMU process at the final marker.

The matrix also checks calendar reporting, offline indicator records, event review, backup selection, and a synthetic device handoff across HTTP or private HTTPS, SSH and MCP. Its 21 test packages cover local certificate renewal, the installation wizard's synthetic path and confirmation contracts, explicit SMTP STARTTLS, fixed synthetic Redis and MySQL catalogs, organization-only sign-in policy, reconciliation against a synthetic directory export and separately retained ECS aggregates, including the ledger continuity and site-path isolation checks. Browser flows and third-party SDKs run on the host. Only three public examples under `docs/scenarios` (the device handoff, inventory and earlier artifact-search template) are added to the matrix image. The host verifies all three against fixed digests before packing them read-only. They are excluded from every recovery drill. No host checkout is shared with a guest.

## Inputs

Supply a trusted, independently verified QEMU installation, a Linux kernel including initramfs, devtmpfs and networking support, Python 3.11+ and the Go version pinned in `go.mod`. Do not pass an installed site, credentials or customer data. Use an empty work directory on a private local filesystem. A successful run leaves binaries, an uncompressed RAM disk, `guest.log` and `report.json` under that directory. Provide at least 2 GiB for guest RAM in addition to QEMU, build tools and the host.

The compatibility run uses QEMU TCG, two emulated CPUs, 2 GiB RAM, and the `vmlinuz-virt` kernel from each corresponding [Alpine virtual image](https://alpinelinux.org/downloads/). The wrapper accepts x86-64 bzImage, raw arm64 Image, or arm64 EFI zboot with a gzip payload. It neither downloads nor installs these prerequisites. See [QEMU Linux boot](https://www.qemu.org/docs/master/system/linuxboot.html), [Linux initramfs format](https://docs.kernel.org/driver-api/early-userspace/buffer-format.html) and the [Linux zboot header](https://github.com/torvalds/linux/blob/master/drivers/firmware/efi/libstub/zboot-header.S).

## Reproduce one architecture

Set `work`, `kernel` and `emulator` to absolute paths. On arm64 change `arch` to `arm64` and supply `qemu-system-aarch64` and the corresponding kernel. Pass `--firmware` with the QEMU firmware directory when using a portable installation.

```sh
set -eu
arch=amd64
: "${work:?}" "${kernel:?}" "${emulator:?}"
d="$work/$arch"
mkdir "$d"
export CGO_ENABLED=0 GOOS=linux GOARCH="$arch"
go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o "$d/sahara" ./cmd/sahara
go build -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -tags=sahara_guestcheck -o "$d/init" ./eval/guestcheck
for pkg in privatefile store model opsreport sourcecontext investigation scenario engine sensor control casework study config httpserver operator directoryreview analytics lureproto terminal quarantine app; do
  go test -mod=readonly -trimpath -buildvcs=false -ldflags='-s -w' -c -o "$d/$pkg.test" "./internal/$pkg"
done
python3 -B -m unittest eval.guestcheck.test_run eval.guestcheck.test_review
python3 -B eval/guestcheck/run.py --arch "$arch" --directory "$d" \
  --kernel "$kernel" --qemu "$emulator" --output "$d-check"
```

To validate a packaged build, substitute its extracted Linux executable for the first build, and compile the remaining tests and init from the corresponding source. Require a matching `artifacts.sahara` SHA-256 and `passed: true`. Each output directory must be new. The host independently checks the guest architecture, user, executable digest, the start and pass frames for the exact top-level test set, explicitly required SMTP, PTY, offline reference, status template and nested analytics segment child tests, suite completion, timeout, skips and failure signals. Missing tests, skipped tests and conflicting trailing console evidence fail the run. Hashes describe observed inputs, not the trustworthiness of the toolchain. Use the signed release manifest for released binaries.

These are compatibility and functional checks. Physical storage durability, KVM isolation, multi-machine networking, native ARM hardware, operator workloads and capacity require independent trials.

### Timing and boot evidence

For this RAM-only test profile, the emulated amd64 PC uses the Linux [`noapic` option](https://docs.kernel.org/admin-guide/kernel-parameters.html). One earlier unmodified PC trial stopped during IO-APIC timer setup before user space and ran zero Sahara tests. Keep that attempt separate from successful boots. The arm64 virtual machine uses its own console and default interrupts. These options affect only the emulator. They do not modify the machine being evaluated or provide installation guidance for real systems.

The host stores the kernel command line in `kernel_options`. Reconciliation checks it against the architecture and requires the same kernel, CPU profile, candidate, init, application test binary and RAM size across drills. A timeout or boot failure is not a passing record. There is no virtual time acceleration. Both host elapsed time and test time must cover the requested interruption.
