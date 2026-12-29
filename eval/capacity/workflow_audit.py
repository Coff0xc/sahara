"""Read-only verifier for the two-drive E20 run.ps1 protocol. No Go invocation."""

import argparse
import datetime as dt
import hashlib
import json
import re
import sys
from pathlib import Path
from statistics import median

VERSION = "sahara-e20-audit-v1"
FIXED = ("steady", "changing")
SCHEDULE = [
    (pair, mode, side)
    for mode in FIXED
    for pair, side in (("a", "before"), ("a", "after"), ("b", "after"), ("b", "before"))
]
SCHEDULE += [("read", mode, "after") for mode in ("tracked", "external", "pages")]
LIMITS = {
    "miss_median_us": 30000,
    "miss_p95_us": 60000,
    "hot_median_us": 1000,
    "ack_p95_regression_pct": 10,
}


def require(ok, message):
    if not ok:
        raise ValueError(message)


def read_file(root, name, hashes, binary=False):
    path = root / name
    require(not path.is_symlink() and path.is_file(), name + ": missing or linked")
    limit = 256 << 20 if binary else 1 << 20
    require(0 < path.stat().st_size <= limit, name + ": invalid size")
    h = hashlib.sha256()
    with path.open("rb") as src:
        if binary:
            for block in iter(lambda: src.read(1 << 20), b""):
                h.update(block)
        else:
            data = src.read(limit + 1)
            require(len(data) <= limit, name + ": oversized")
            h.update(data)
    hashes[name] = h.hexdigest()
    if binary:
        return h.hexdigest()
    lines = data.decode("utf-8-sig").splitlines()
    require(
        lines
        and not any(
            re.search(r"(?i)\b(?:fail\w*|panic|fatal|errors?|status=404)\b", line) for line in lines
        ),
        name + ": failure or 404",
    )
    return lines


def timestamp(value):
    stamp = dt.datetime.fromisoformat(value)
    require(stamp.tzinfo is not None, "timestamp lacks timezone")
    return stamp


def check_samples(values, p95, reported):
    ordered = sorted(values)
    raw = median(ordered)
    tail = ordered[(95 * len(ordered) + 99) // 100 - 1]
    require(float(p95) == tail, "incorrect P95")
    # Go prints medians from nanoseconds. Raw samples are truncated to us.
    rounding = 0.5 * 10 ** (-len(reported.partition(".")[2]))
    require(raw - rounding <= float(reported) < raw + 1 + rounding, "incorrect median")
    return {
        "n": len(values),
        "raw_median_us": raw,
        "reported_median_us": float(reported),
        "p95_us": tail,
        "max_us": ordered[-1],
    }


def parse_run(lines, mode):
    pages = mode == "pages"
    fixed = mode in FIXED
    base = "BenchmarkWorkflow" + ("Pages" if pages else "PageFixed" if fixed else "PageGeneration")
    require(
        lines[:3]
        == ["goos: windows", "goarch: amd64", "pkg: github.com/Coff0xc/sahara/eval/capacity"]
        and len(lines) > 5
        and re.fullmatch(r"cpu: .+", lines[3])
        and lines[4] == base,
        "wrong benchmark header",
    )
    data = iter(lines[5:])
    selected = []
    output = []
    raw = {}
    file = "pages" if pages else "fixed"

    def take(pattern, keep=False):
        row = next(data, "")
        match = re.fullmatch(pattern, row)
        require(match, "missing or unexpected benchmark line: " + pattern[:68])
        if keep:
            selected.append(row)
        return match

    def log(pattern, keep=False):
        return take(r" +workflow_" + file + r"_test\.go:[0-9]+: " + pattern, keep)

    def samples(label, count):
        row = log(label + r"_http_us_in_order=\[([1-9][0-9]*(?: [1-9][0-9]*)*)\]")
        values = [int(v) for v in row[1].split()]
        require(len(values) == count, label + ": incorrect sample count")
        return values

    for size in (100, 1000, 10000) if pages else (10000,):
        bench = base + "/" + ("tasks-" + str(size) if pages else mode)
        take(bench)
        hz = log(r"clock=QueryPerformanceCounter frequency_hz=([1-9]\d*)")
        rec = {"tasks": size, "sessions": 10000, "clock_hz": int(hz[1])}
        if not pages:
            rec["cold_us"] = int(
                log(r"first_read_us=([1-9]\d*) sessions=10000 tasks=10000 risk_rows=40", True)[1]
            )
        if fixed:
            load = log(
                r"target_writes_per_s=100 target_reads_per_s=10 acknowledged=1000 "
                r"validated_pages=100 events=11010 "
                r"actual_writes_per_s=([0-9]+\.[0-9]{3}) max_dispatch_delay_us=(\d+)",
                True,
            )
            rec.update(
                actual_writes_per_s=float(load[1]),
                max_dispatch_delay_us=int(load[2]),
                acknowledged=1000,
                validated_pages=100,
                events=11010,
                target_writes_per_s=100,
                target_reads_per_s=10,
            )
            keys = (
                "store_starts store_commits ingress_items ingress_batches "
                "mutex_ns begin_ns apply_ns manifest_ns commit_ns"
            ).split()
            store = dict(
                zip(
                    keys,
                    map(int, log(" ".join(k + r"=(\d+)" for k in keys), True).groups()),
                    strict=True,
                )
            )
            require(
                store["store_starts"] == store["store_commits"] >= store["ingress_batches"] > 0
                and store["ingress_items"] == 1000
                and store["ingress_batches"] <= 1000,
                "store count mismatch",
            )
            rec["store"] = store
            raw = {
                "ack": samples("ack", 1000),
                "scheduled": samples("scheduled", 1000),
                "read": samples("read", 100),
            }
            lags = [x - y for x, y in zip(raw["scheduled"], raw["ack"], strict=True)]
            # The scheduler sleeps once per deadline; some starts precede it.
            # Preserve early dispatches. Go's maxLate starts at zero.
            rec.update(early_dispatches=sum(n < 0 for n in lags), min_dispatch_delay_us=min(lags))
            require(
                all(i * 10000 + n >= 0 for i, n in enumerate(lags))
                and 0 <= max(0, max(lags)) - rec["max_dispatch_delay_us"] <= 1,
                "invalid dispatch delay",
            )
        elif pages:
            raw = {"alternating": samples("alternating", 100), "repeat": samples("repeat", 100)}
            rec["cold_us"] = int(log(rf"sessions=10000 tasks={size} first_http_us=([1-9]\d*)")[1])
        else:
            raw = {"changed": samples("changed", 100)}
        metric_line = take(
            bench + r"-4\s+1\s+([1-9]\d*) ns/op((?:\s+[0-9]+(?:\.[0-9]+)? [a-zA-Z0-9-]+)+)", True
        )
        rec["elapsed_ns"] = int(metric_line[1])
        fields = metric_line[2].split()
        metrics = dict(zip(fields[1::2], fields[::2], strict=True))
        expected = {k + suffix for k in raw for suffix in ("-median-us", "-p95-us")}
        expected |= {"first-us"} if pages else {"process-peak-B", "sample-heap-max-B"}
        require(
            metrics.keys() == expected and len(fields) == 2 * len(expected),
            "missing or duplicate metrics",
        )
        for k, values in raw.items():
            rec[k] = check_samples(values, metrics[k + "-p95-us"], metrics[k + "-median-us"])
        if fixed:
            require(
                abs(1e12 / rec["elapsed_ns"] - rec["actual_writes_per_s"]) < 0.01,
                "arrival count/time mismatch",
            )
        if pages:
            require(float(metrics["first-us"]) == rec["cold_us"], "cold read mismatch")
        else:
            for key in ("process-peak-B", "sample-heap-max-B"):
                rec[key] = int(metrics[key])
                require(rec[key] > 0, "missing peak memory")
        if not fixed:
            miss = rec["alternating" if pages else "changed"]
            rec["miss_pass"] = (
                max(miss["raw_median_us"], miss["reported_median_us"]) <= LIMITS["miss_median_us"]
                and miss["p95_us"] <= LIMITS["miss_p95_us"]
            )
            if pages:
                rec["hot_pass"] = (
                    max(rec["repeat"]["raw_median_us"], rec["repeat"]["reported_median_us"])
                    <= LIMITS["hot_median_us"]
                )
        output.append(rec)
    take("PASS", True)
    require(next(data, None) is None, "trailing output")
    return output, selected, raw


def compare(before, after):
    a = sorted(before)[(95 * len(before) + 99) // 100 - 1]
    b = sorted(after)[(95 * len(after) + 99) // 100 - 1]
    return {
        "before_us": a,
        "after_us": b,
        "n_each": len(before),
        "delta_pct": round((b - a) * 100 / a, 6),
        "pass": b * 100 <= a * (100 + LIMITS["ack_p95_regression_pct"]),
    }


def audit(root, before_sha256=None, after_sha256=None, evidence_sha256=None):
    root = Path(root)
    hashes = {}
    sides = ("before", "after")
    binaries = {s: read_file(root, f"final-{s}.test.exe", hashes, True) for s in sides}
    require(binaries["before"] != binaries["after"], "identical binaries")
    require(bool(before_sha256) == bool(after_sha256), "supply both build pins")
    if before_sha256 is not None:
        require(
            [v.lower() for v in (before_sha256, after_sha256)] == list(binaries.values()),
            "build pin mismatch",
        )
    report = {
        "format": VERSION,
        "field_authorized": False,
        "limits": LIMITS,
        "drives": {},
        "binaries": binaries,
        "build_pins_checked": before_sha256 is not None,
        "evidence_pin_checked": evidence_sha256 is not None,
        "sha256": hashes,
    }
    machine = None
    fingerprints = set()
    for d in "CD":
        summary = read_file(root, f"fix-{d}.log", hashes)
        console = read_file(root, f"run-{d}.log", hashes)
        require(
            console[:-1] == summary and [v.lower() for v in summary[:2]] == list(binaries.values()),
            d + ": summary or binary mismatch",
        )
        drive = {"runs": {}, "ack_pairs": {}, "pooled_descriptive": {}}
        report["drives"][d] = drive
        pos = 2
        prev = None
        ack = {}
        for pair, mode, side in SCHEDULE:
            tag = f"fix-{d}-{pair}-{mode}-{side}"
            m = re.fullmatch(
                r"(\S+) " + tag + r" other=\[([a-zA-Z0-9., -]*)\]",
                summary[pos] if pos < len(summary) else "",
            )
            require(m, tag + ": incorrect ABBA sequence")
            start = timestamp(m[1])
            require(prev is None or start > prev, tag + ": timestamps out of order")
            prev = start
            pos += 1
            name = tag + ".log"
            rows = read_file(root, name, hashes)
            require(hashes[name] not in fingerprints, name + ": reused raw log")
            fingerprints.add(hashes[name])
            try:
                records, selected, raw = parse_run(rows, mode)
            except ValueError as e:
                raise ValueError(name + ": " + str(e)) from e
            host = (rows[3], records[0]["clock_hz"])
            machine = machine or host
            require(host == machine, name + ": machine mismatch")
            require(
                summary[pos : pos + len(selected)] == selected,
                name + ": summary disagrees with raw log",
            )
            pos += len(selected)
            drive["runs"][tag] = {"started": m[1], "coexisting": m[2], "measurements": records}
            if mode in FIXED:
                ack[pair, mode, side] = raw["ack"]
        require(
            pos == len(summary) and timestamp(console[-1]) > prev,
            d + ": extra summary rows or missing finish",
        )
        for mode in FIXED:
            for pair in "ab":
                drive["ack_pairs"][pair + "-" + mode] = compare(
                    *(ack[pair, mode, s] for s in sides)
                )
            drive["pooled_descriptive"][mode] = compare(
                *(ack["a", mode, s] + ack["b", mode, s] for s in sides)
            )
        drive["pass"] = all(x["pass"] for x in drive["ack_pairs"].values()) and all(
            r.get("miss_pass", True) and r.get("hot_pass", True)
            for x in drive["runs"].values()
            for r in x["measurements"]
        )
    manifest = "".join(f"{hashes[k]}  {k}\n" for k in sorted(hashes))
    pin = hashlib.sha256(manifest.encode("ascii")).hexdigest()
    require(evidence_sha256 is None or evidence_sha256.lower() == pin, "evidence pin mismatch")
    report.update(
        evidence_sha256=pin,
        raw_logs=len(fingerprints),
        cpu=machine[0],
        valid=True,
        performance_pass=all(x["pass"] for x in report["drives"].values()),
    )
    return report


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root")
    for key in ("before", "after", "evidence"):
        parser.add_argument("--" + key + "-sha256")
    args = parser.parse_args(argv)
    try:
        result = audit(**vars(args))
        code = 0 if result["performance_pass"] else 1
    except (ValueError, OSError, OverflowError) as e:
        result = {"format": VERSION, "valid": False, "performance_pass": False, "error": str(e)}
        code = 2
    print(json.dumps(result, sort_keys=True, allow_nan=False))
    return code


if __name__ == "__main__":
    sys.exit(main())
