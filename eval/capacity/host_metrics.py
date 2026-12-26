"""Optional Linux diagnostics for the protected load runner.

Read cumulative host and cgroup v2 counters, never run external commands or
change cgroup membership. The child inherits the runner's cgroup. Observations
include unrelated processes and may reflect virtualized devices.
"""

import hashlib
import json
import sys
import threading
import time
from pathlib import Path

INTERVAL_NS = 250_000_000
PROC = Path("/proc")
CGROUP = Path("/sys/fs/cgroup")
CPU = ("cpu_ticks", "iowait_ticks", "steal_ticks")
GROUP = ("usage_usec", "throttled_usec", "nr_throttled")
DISK = ("writes", "write_ms", "busy_ms", "flushes", "flush_ms")


def cpu_ticks():
    with (PROC / "stat").open("rb") as stream:
        row = stream.readline().split()
    if len(row) < 9 or row[0] != b"cpu":
        raise ValueError("invalid aggregate CPU row")
    # guest and guest_nice already contribute to user and nice.
    ticks = list(map(int, row[1:9]))
    return sum(ticks), ticks[4], ticks[7]


def group_cpu():
    with (PROC / "self/cgroup").open(encoding="utf-8") as membership:
        group = next(line[3:].strip() for line in membership if line.startswith("0::/"))
    path = Path(group)
    if ".." in path.parts:
        raise ValueError("unresolvable v2 membership")
    with (CGROUP / path.relative_to("/") / "cpu.stat").open(encoding="ascii") as stream:
        counters = dict(line.split() for line in stream)
    return tuple(int(counters[k]) if k in counters else None for k in GROUP)


def disk_counters(device):
    with (PROC / "diskstats").open("rb") as stream:
        for line in stream:
            fields = line.split()
            if len(fields) >= 14 and fields[2] == device:
                # Older kernels and partitions can omit the two flush counters.
                return tuple(
                    int(fields[i]) if i < len(fields) else None for i in (7, 10, 12, 18, 19)
                )
    raise ValueError("device absent")


def capture(device, limitations):
    sample = {"monotonic_ns": time.monotonic_ns(), "utc_ns": time.time_ns()}
    for name, keys, read in (
        ("cpu", CPU, cpu_ticks),
        ("cgroup_v2", GROUP, group_cpu),
        ("disk", DISK, lambda: disk_counters(device)),
    ):
        try:
            values = read()
            if any(value is not None and value < 0 for value in values):
                raise ValueError("negative counter")
        except (OSError, ValueError, StopIteration):
            values = (None,) * len(keys)
        if None in values:
            limitations.add(name + "_counters_incomplete")
        sample.update(zip(keys, values, strict=True))
    return sample


def collect(output, device, stop, summary):
    limitations = set()
    sha256 = hashlib.sha256()
    any_data = False
    try:
        with output.open("xb") as stream:
            deadline = time.monotonic_ns()
            while True:
                final = stop.is_set()
                sample = capture(device, limitations)
                any_data |= any(sample[k] is not None for k in (CPU[0], GROUP[0], DISK[0]))
                raw = (json.dumps(sample, separators=(",", ":")) + "\n").encode("ascii")
                stream.write(raw)
                sha256.update(raw)
                summary["samples"] += 1
                if final:
                    break
                deadline += INTERVAL_NS
                now = time.monotonic_ns()
                if deadline <= now:
                    missed = (now - deadline) // INTERVAL_NS + 1
                    summary["missed_intervals"] += missed
                    deadline += missed * INTERVAL_NS
                    limitations.add("sampling_delayed")
                stop.wait((deadline - now) / 1e9)
        summary["sha256"] = sha256.hexdigest()
        if summary["samples"] < 2:
            limitations.add("insufficient_samples")
        if any_data:
            summary["status"] = "partial" if limitations else "complete"
    except (OSError, ValueError, RuntimeError):
        limitations.add("sampling_failed")
    finally:
        summary["limitations"] = sorted(limitations)


def monitor(child, output, device):
    """Wait for the child on the original thread and keep its exit code authoritative."""
    summary = {
        "device": device,
        "interval_ms": INTERVAL_NS // 1_000_000,
        "status": "unavailable",
        "samples": 0,
        "missed_intervals": 0,
        "limitations": [],
        "sha256": None,
    }
    if sys.platform != "linux":
        summary["limitations"] = ["linux_only"]
        return child.wait(), summary
    stop = threading.Event()
    try:
        sampler = threading.Thread(
            target=collect, args=(output, device.encode("ascii"), stop, summary), daemon=True
        )
        sampler.start()
    except (RuntimeError, OSError, UnicodeError):
        summary["limitations"] = ["sampler_start_failed"]
        return child.wait(), summary
    try:
        rc = child.wait()
    finally:
        stop.set()
        sampler.join(timeout=2)
    if sampler.is_alive():
        summary = {
            **summary,
            "status": "unavailable",
            "limitations": ["sampler_timeout"],
            "sha256": None,
        }
    return rc, summary
