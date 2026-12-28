"""Review pinned loopback recovery drills. Never execute or publish candidate files."""
from __future__ import annotations

import argparse
from datetime import datetime
from hashlib import sha256
import json
import math
from pathlib import Path
import re
import runpy

HERE = Path(__file__).resolve().parent
GUEST = runpy.run_path(str(HERE / "run.py"))
KIT = runpy.run_path(str(HERE.parents[1] / "scripts" / "verify-preview.py"))
DRILLS = GUEST["DRILLS"]
check = GUEST["_check"]
read = KIT["local"]
decode = KIT["strict_json"]
HEX = KIT["HEX"]
PACKAGE = "github.com/Coff0xc/sahara/internal/app"


def digest(b: bytes) -> str:
    return sha256(b).hexdigest()


def stamp(s: str) -> datetime:
    t = datetime.fromisoformat(s)
    check(t.utcoffset() is not None)
    return t


def windows_record(directory: Path, sha: str, mode: str, seconds: int) -> dict:
    """Require one completed named Go test, an unchanged pin, and the process result."""
    result = read(directory, "drill.json", 16 << 10)
    log = read(directory, "test.jsonl", 2 << 20)
    check(read(directory, "exit.txt", 16).strip() == b"0")
    events = []
    for line in log.splitlines():
        row = decode(line)
        check(row["Package"] == PACKAGE and row["Action"] in ("output", "start", "run", "pass"))
        check(row.get("Test") in (None, DRILLS[mode]))
        if row["Action"] != "output":
            events.append(row)
        else:
            check(not any(s in row["Output"] for s in ("--- FAIL:", "--- SKIP:", "panic:", "fatal error:", "DATA RACE")))
    test = DRILLS[mode]
    check([(v["Action"], v.get("Test")) for v in events] == [
        ("start", None), ("run", test), ("pass", test), ("pass", None)])
    times = [stamp(row["Time"]) for row in events]
    check(times == sorted(times))
    elapsed = events[2]["Elapsed"]
    check(type(elapsed) in (float, int) and math.isfinite(elapsed) and
          type(events[3]["Elapsed"]) in (float, int) and events[3]["Elapsed"] + .011 >= elapsed)
    check(abs((times[2] - times[1]).total_seconds() - elapsed) < 5)
    doc = decode(result)
    GUEST["_check_aggregate"](doc, "amd64", sha, mode, seconds, round(elapsed * 1000), system="windows")
    start = stamp(doc["started_utc"])
    end = stamp(doc["finished_utc" if mode == "managed" else "ended_utc"])
    check((start - times[1]).total_seconds() >= -2 and (times[2] - end).total_seconds() >= -2)
    return {"mode": mode, "log_sha256": digest(log), "report_sha256": digest(result),
            "elapsed_seconds": elapsed, "report": doc}


def linux_record(directory: Path, arch: str, sha: str, mode: str, seconds: int) -> dict:
    """Repeat the serial transcript checks. Stage output excludes unrated console text."""
    raw = read(directory, "report.json", 64 << 10)
    log = read(directory, "guest.log", 4 << 20)
    meta = decode(raw)
    check(meta["arch"] == arch and meta["passed"] is True and meta["timeout"] is False)
    check(meta.get("kernel_options") == GUEST["kernel_options"](arch))
    check(meta.get("machine") == ("pc" if arch == "amd64" else "virt") and meta.get("cpu_model") == "max" and
          type(meta.get("cpus")) is int and meta["cpus"] == 2)
    check(meta["environment"] == "linux_qemu_tcg_ram_only_no_nic" and
          meta["test_uid"] == 65534 and meta["ram_mib"] == 2048)
    check(type(meta["elapsed_seconds"]) in (int, float) and 0 < meta["elapsed_seconds"] <= 7200)
    check(meta["log_sha256"] == digest(log) and log.endswith(b"\n"))
    lines = log.decode("utf-8", errors="replace").splitlines()
    check(meta["guest"] == next((v for v in lines if v.startswith("GUEST ")), ""))
    banner = re.fullmatch(rf"GUEST linux/{arch} kernel=([a-zA-Z0-9._+-]{{1,128}}) test_uid=65534 sha256={sha}",
                          meta["guest"])
    check(banner is not None)
    expected = {"app.test", "sahara", "init"}
    if mode == "matrix":
        expected.update(pkg + ".test" for pkg in GUEST["SUITES"])
        expected.update(GUEST["EXAMPLES"])
        check(all(meta["artifacts"].get(k) == pin for k, pin in GUEST["EXAMPLES"].items()))
    artifacts = meta["artifacts"]
    check(set(artifacts) == expected and artifacts["sahara"] == sha)
    for value in [*artifacts.values(), meta["qemu_sha256"], meta["kernel_sha256"], meta["ramdisk_sha256"]]:
        check(bool(HEX.fullmatch(value)))
    env = {"qemu_sha256": meta["qemu_sha256"], "kernel_sha256": meta["kernel_sha256"],
           "machine": meta["machine"], "cpu_model": meta["cpu_model"], "cpus": 2,
           "kernel": banner[1], "kernel_options": meta["kernel_options"], "uid": 65534, "ram_mib": 2048,
           "init_sha256": artifacts["init"], "app_test_sha256": artifacts["app.test"]}
    item = {"mode": mode, "environment": env, "log_sha256": digest(log), "metadata_sha256": digest(raw),
            "elapsed_seconds": meta["elapsed_seconds"], "ramdisk_sha256": meta["ramdisk_sha256"]}
    if mode == "matrix":
        check("drill" not in meta and GUEST["verify_guest"](lines, arch, sha))
        tests = [s.split()[2] for s in lines if s.startswith("--- PASS: Test")]
        check(meta["tests"] == tests)
        return {**item, "tests": tests, "artifacts": artifacts}
    check(meta["drill"] == mode and meta["seconds"] == seconds)
    body = GUEST["drill_payload"](lines, arch, sha, mode, seconds, meta["drill_nonce"],
                                  meta["elapsed_seconds"], meta["tests"])
    check(body is not None and body == read(directory, "drill.json", 8192))
    check(digest(body) == meta["drill_report_sha256"])
    return {**item, "report_sha256": digest(body), "report": decode(body)}


def review_target(root: Path, target: str, pin: str, seconds: int) -> dict:
    check(target in KIT["PACKAGED"] and HEX.fullmatch(pin) and seconds in (40, 1800))
    prefix = root / target.replace("/", "-")
    arch = target.split("/")[1]
    win = target == "windows/amd64"
    out = {"target": target, "binary_sha256": pin,
           "environment": "windows_native_loopback" if win else "linux_qemu_tcg_ram_only_no_nic"}
    if not win:
        out["matrix"] = linux_record(prefix / "matrix", arch, pin, "matrix", seconds)
    entries = []
    for mode in DRILLS:
        folder = prefix / f"{mode}-{seconds}"
        if win:
            item = windows_record(folder, pin, mode, seconds)
        else:
            item = linux_record(folder, arch, pin, mode, seconds)
            check(item["environment"] == out["matrix"]["environment"])
        entries.append(item)
    check(len({v["log_sha256"] for v in entries}) == len(entries))
    return {**out, "drills": entries}


def review(kit: Path, checksums_sha256: str, records: Path, target: str, seconds: int) -> dict:
    verified = KIT["verify"](kit, checksums_sha256)
    sums = read(kit, "SHA256SUMS", 8192)
    data = read(kit, "PREVIEW.json", 16 << 10)
    check(digest(sums) == checksums_sha256 and
          (digest(data) + "  PREVIEW.json") in sums.decode("ascii").splitlines())
    manifest = decode(data)
    goals = sorted(KIT["PACKAGED"]) if target == "all" else [target]
    result = []
    for platform in goals:
        try:
            result.append(review_target(records, platform, manifest["targets"][platform]["sha256"], seconds))
        except (OSError, ValueError, KeyError, TypeError, IndexError, OverflowError):
            raise ValueError("missing or invalid " + platform + " drill evidence") from None
    return {"format": "sahara-local-preview-drills-v1", "checksums_sha256": checksums_sha256,
            "source_sha256": verified["source_sha256"], "control_schema": manifest["control_schema"],
            "outage_seconds": seconds, "scope": "rehearsal" if seconds == 40 else "local_30_minute_drill",
            "platforms": result, "all_packaged_targets": target == "all",
            "validated_drill_reports": len(result) * len(DRILLS),
            "production_approved": False, "signed": False}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--checksums-sha256", required=True)
    parser.add_argument("--records", required=True, type=Path)
    parser.add_argument("--seconds", required=True, type=int, choices=(40, 1800))
    parser.add_argument("--target", choices=["all", *sorted(KIT["PACKAGED"])], default="all")
    parser.add_argument("--output", type=Path, required=True)
    args = parser.parse_args()
    try:
        check(not args.output.resolve().is_relative_to(args.directory.resolve()))
        result = review(args.directory, args.checksums_sha256, args.records, args.target, args.seconds)
        body = (json.dumps(result, indent=2, allow_nan=False, sort_keys=True) + "\n").encode("ascii")
        with args.output.open("xb") as dst:
            dst.write(body)
        print(json.dumps({"scope": result["scope"], "validated_drill_reports": result["validated_drill_reports"],
                          "summary_sha256": digest(body)}))
    except (ValueError, OSError, KeyError, TypeError, IndexError, OverflowError):
        parser.exit(1, "No accepted summary. Check the pinned kit, complete drill records and a new output path.\n")


if __name__ == "__main__":
    main()
