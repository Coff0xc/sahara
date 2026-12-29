"""Read-only E20 write latency diagnostics. The original ABBA gate always wins."""

import argparse
import itertools
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from eval.capacity.workflow_audit import audit, compare, parse_run, read_file, require

HERE = Path(__file__).resolve().parent
TRIALS = ("a-before", "a-after", "b-after", "b-before")


def describe(samples):
    """Describe contiguous requests above one 10 ms dispatch interval, in source order."""
    require(bool(samples) and all(type(v) is int and v >= 0 for v in samples), "invalid latencies")
    runs = []
    for slow, values in itertools.groupby(enumerate(samples, 1), lambda v: v[1] > 10000):
        if slow:
            group = list(values)
            runs.append((len(group), group[0][0], max(t for _, t in group)))
    ordered = sorted(samples)
    return {
        "over_10ms": sum(n for n, _, _ in runs),
        "segments": len(runs),
        "longest_segments": [
            {"first_request": start, "length": length, "peak_us": peak}
            for length, start, peak in sorted(runs, key=lambda r: -r[0])[:3]
        ],
        "p95_us": ordered[(95 * len(samples) + 99) // 100 - 1],
        "p99_us": ordered[(99 * len(samples) + 99) // 100 - 1],
        "max_us": ordered[-1],
    }


def inspect(lab):
    checks = json.loads((HERE / "wave6-checks.json").read_bytes())
    original = lab / "e20-w6-sealed"
    diagnostic = lab / "e20-wave6-trace"
    report = audit(original, evidence_sha256=checks["frozen_workflow_sha256"])
    builds = report["binaries"]
    hashes = {}
    schedule = read_file(diagnostic, "schedule.txt", hashes)
    require(
        schedule
        == [
            f"candidate {builds['after']} baseline {builds['before']} "
            + " ".join(TRIALS)
            + " C steady separate diagnostic only 4 runs"
        ],
        "traced build or order mismatch",
    )
    results = {}
    for label, folder in (("original", original), ("traced", diagnostic)):
        rows, values = {}, {}
        for trial in TRIALS:
            pair, side = trial.split("-")
            path = (f"fix-C-{pair}-steady-{side}" if label == "original" else trial) + ".log"
            record, _, samples = parse_run(read_file(folder, path, hashes), "steady")
            if label == "original":
                require(hashes[path] == report["sha256"][path], "original log changed")
            else:
                for ext in (".trace", "-syscall.pprof", "-syscall.txt", "-sync.pprof", "-sync.txt"):
                    read_file(folder, trial + ext, hashes, binary=True)
            values[trial] = samples["ack"]
            rows[trial] = {
                "ack": describe(samples["ack"]),
                "dispatch_max_us": record[0]["max_dispatch_delay_us"],
                "store": record[0]["store"],
            }
        results[label] = {
            "runs": rows,
            "pairs": {p: compare(values[p + "-before"], values[p + "-after"]) for p in "ab"},
        }
    require(len({hashes[k + ".trace"] for k in TRIALS}) == 4, "reused trace")
    return {
        "format": "sahara-e20-write-diagnostic-v1",
        "workflow_sha256": report["evidence_sha256"],
        "files": hashes,
        "c_steady": results,
        "performance_pass": report["performance_pass"],
        "release_authorized": False,
        "limitations": ["local_only", "trace_changes_timing", "cumulative_transaction_times"],
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("lab", type=Path)
    options = parser.parse_args()
    try:
        result = inspect(options.lab.resolve(strict=True))
    except (KeyError, ValueError, IndexError, TypeError, OSError, OverflowError) as exc:
        print(json.dumps({"error": str(exc), "valid": False}))
        raise SystemExit(2) from None
    print(json.dumps(result, allow_nan=False, sort_keys=True, indent=2))
    raise SystemExit(0 if result["performance_pass"] else 1)
