#!/usr/bin/env python3
"""Read only a saved Go JSON transcript and a separately pinned preview source stage."""
from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import dataclass, field
from datetime import datetime
from hashlib import sha256
import json
import math
import os
from pathlib import Path, PurePosixPath
import re
import runpy
import stat
import sys

# Import the trusted review checkout. Never load Python code from the supplied stage.
KIT = runpy.run_path(str(Path(__file__).resolve().parents[2] / "scripts" / "verify-preview.py"))
CAPTURE = KIT["CAPTURE"]
MODULE = "github.com/Coff0xc/sahara/"
MAX_LOG = 32 << 20
MAX_EVENTS = 150000
VERSION = r"(?:0|[1-9][0-9]{0,3})\.(?:0|[1-9][0-9]{0,3})\.(?:0|[1-9][0-9]{0,3})"
BINDING = re.compile(r"sahara-client-v1 pin-check=([a-f0-9]{64}) target=([a-z]+/[a-z0-9]+) go=(go" + VERSION + ")")
SUITE_BINDING = re.compile(r"sahara-suite-v1 pin-check=([a-f0-9]{64}) target=([a-z]+/[a-z0-9]+) go=(go" + VERSION + r") race=(true|false)")
STAMPS = {
    "sensor": "TestHTTPPublicAssetsETagAndSingleRanges",
    "terminal": "TestSSHParamikoLoopback",
    "publicai": "TestOfficialSDKCompatibility",
    "decoyjournal": "TestAIDecoyOfficialTextSDK",
    "lureproto": "TestLowInteractionClients",
}
REQUIRED = {
    "go.mod", "go.sum", "cmd/sahara/main.go", "internal/terminal/ssh_client_test.go",
    "internal/terminal/device_client_test.go", "internal/terminal/device_sdk_test.go",
    "docs/scenarios/enterprise-device-handoff.json", "docs/scenarios/enterprise-device-inventory.json",
    "internal/sensor/http_asset_test.go", "internal/sensor/mcp_sdk_test.go",
    "internal/sensor/mcp_feed_sdk_test.go", "internal/sensor/mcp_2026_sdk_test.go",
    "internal/decoyjournal/text_test.go", "internal/publicai/ollama_test.go",
    "internal/publicai/sdk_compat_test.go", "internal/lureproto/clients_test.go",
    "internal/lureproto/status_test.go", "internal/lureproto/testdata/clients.py",
    "internal/lureproto/testdata/status_clients.py", "internal/lureproto/testdata/clientcheck/main.go",
    "internal/lureproto/testdata/clientcheck/go.mod", "internal/lureproto/testdata/clientcheck/go.sum",
}
# Each fixed pattern has one capture per named component. Both MCP modes
# must agree on the exact SDK version. No unbounded test output is exported.
V = "(" + VERSION + ")"
CASES = {
    ("sensor", STAMPS["sensor"]): (("go_net_http",), ("Go net/http go" + V,)),
    ("terminal", STAMPS["terminal"]): (("paramiko",), ("Paramiko " + V + " on (?:windows|linux|darwin) passed the pinned exec and PTY checks",)),
    ("terminal", "TestDeviceHandoffLoopbackClients"): (("go_net_http",), (
        "Go net/http go" + V + " SSH and MCP device handoff 2025-11-25",)),
    ("terminal", "TestDeviceHandoffPythonClients"): (("httpx", "paramiko", "mcp_python"), (
        "Python httpx " + V + " Paramiko " + V + " mcp " + V + " device handoff 2025-11-25",)),
    ("terminal", "TestDeviceHandoffTLSLoopbackClients"): (("go_net_http",), (
        "Go net/http go" + V + " SSH and HTTPS MCP device handoff 2025-11-25",)),
    ("terminal", "TestDeviceHandoffTLSPythonClients"): (("httpx", "paramiko", "mcp_python"), (
        "Python httpx " + V + " Paramiko " + V + " mcp " + V + " HTTPS device handoff 2025-11-25",)),
    ("sensor", "TestMCPPythonSDK"): (("mcp_python",), tuple(
        "Python mcp " + V + " mode " + mode + " protocol 2025-11-25" for mode in ("legacy", "auto"))),
    ("sensor", "TestMCPReadOnlySDK"): (("mcp_python",), tuple(
        "Python mcp " + V + " " + mode + " read-only 2026-07-28" for mode in ("auto", "2026-07-28"))),
    ("sensor", "TestMCPStreamSDK/Python"): (("mcp_python",), ("Python mcp " + V + " concurrent JSON and SSE",)),
    ("sensor", "TestMCPStreamSDK/Node"): (("mcp_node",), ("Node SDK " + V + " concurrent JSON and SSE",)),
    ("sensor", "TestMCPResourceFeedSDK/Python"): (("mcp_python",), ("Python mcp " + V + " cursor resume, update, read-back and unsubscribe",)),
    ("sensor", "TestMCPResourceFeedSDK/Node"): (("mcp_node",), ("Node SDK " + V + " cursor resume, update, read-back and unsubscribe",)),
    ("publicai", "TestOfficialSDKCompatibility/Python"): (("openai_python",), ("python SDK: PY_OK openai=" + V,)),
    ("publicai", "TestOfficialSDKCompatibility/Node"): (("openai_node",), ("node SDK: NODE_OK openai=" + V,)),
    ("publicai", "TestOllamaOfficialClients/Python"): (("ollama_python",), ("OK ollama-python " + V,)),
    ("publicai", "TestOllamaOfficialClients/Node"): (("ollama_node",), ("OK ollama-js " + V,)),
    ("decoyjournal", "TestAIDecoyOfficialTextSDK/python"): (("openai_python",), ("OpenAI Python " + V,)),
    ("decoyjournal", "TestAIDecoyOfficialTextSDK/node"): (("openai_node",), ("OpenAI Node " + V,)),
    ("lureproto", "TestLowInteractionClients/RedisAndMySQL"): (("go_redis", "go_mysql"), ("go-redis/v9 v" + V + " go-sql-driver/mysql v" + V,)),
    ("lureproto", "TestLowInteractionClients/FTPAndSMTP"): (("python_stdlib",), ("Python stdlib " + V,)),
    ("lureproto", "TestTelnetRealClients/Python"): (("python_stdlib",), ("Python stdlib " + V,)),
    ("lureproto", "TestTelnetRealClients/Curl"): (("curl",), ("curl " + V,)),
    ("lureproto", "TestStatusV2RealClients/Python"): (("python_stdlib",), ("Python stdlib " + V,)),
    ("lureproto", "TestStatusV2RealClients/Curl"): (("curl",), ("curl " + V,)),
}
ROOT_TESTS = {test.split("/")[0]: package for package, test in CASES}
TARGET_PACKAGES = {"internal/" + name for name in STAMPS}
END = {"pass", "skip", "fail"}


class Invalid(ValueError):
    pass


def require(condition, issue="invalid_transcript"):
    if not condition:
        raise Invalid(issue)


def regular(path: Path, directory=False):
    name = str(path)
    require(not name.startswith(("//", "\\\\")) and ":" not in name[len(path.drive):] and ".." not in path.parts, "unsafe_input")
    info = path.lstat()
    require((stat.S_ISDIR if directory else stat.S_ISREG)(info.st_mode) and
            not getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT, "unsafe_input")
    return info


def read(path: Path, maximum: int) -> bytes:
    # Reject parent links as well as links at the final component.
    for part in reversed(path.absolute().parents):
        regular(part, True)
    before = regular(path)
    require(0 < before.st_size <= maximum, "input_size")
    with path.open("rb") as stream:
        require(os.path.samestat(os.fstat(stream.fileno()), before), "input_changed")
        data = stream.read(maximum + 1)
    after = regular(path)
    require(os.path.samestat(before, after) and before.st_size == len(data) == after.st_size and
            before.st_mtime_ns == after.st_mtime_ns, "input_changed")
    return data


def snapshot(stage: Path, pin: str, copy: Path | None = None) -> tuple[set[str], dict[str, str]]:
    require(KIT["HEX"].fullmatch(pin), "invalid_pin")
    sums = read(stage / "SOURCE-SHA256SUMS", 2 << 20)
    require(sha256(sums).hexdigest() == pin, "wrong_source")
    description = KIT["strict_json"](read(stage / "capture.json", 4096))
    require(set(description) == {"files", "base_commit", "source_sha256"} and
            description["source_sha256"] == pin and type(description["files"]) is int and
            re.fullmatch("[0-9a-f]{40}", description["base_commit"]), "wrong_capture")
    names = tuple(line.split("  ", 1)[1] for line in sums.decode("ascii").splitlines())
    require(0 < len(names) == description["files"] <= KIT["MAX_FILES"] and
            tuple(sorted(names)) == names and len(set(n.casefold() for n in names)) == len(names) and
            REQUIRED <= set(names) and all(CAPTURE["allowed"](n) for n in names), "source_inventory")
    root = stage / "source"
    verify_tree(root, names, sums)
    if copy is not None:
        verify_tree(copy, names, sums)
        require(not copy.samefile(root), "expected_separate_copy")
    # This repository's optional guest init has its own build tag. Go also
    # excludes testdata and nested client modules from ./....
    packages = {str(PurePosixPath(n).parent) for n in names if n.endswith(".go")
                and "/testdata/" not in n and not n.startswith("eval/guestcheck/")}
    modules = read(root / "internal/lureproto/testdata/clientcheck/go.mod", 32768).decode("ascii")
    drivers = {}
    for key, name in [("go_mysql", "github.com/go-sql-driver/mysql"), ("go_redis", "github.com/redis/go-redis/v9")]:
        hits = re.findall(r"^\s*" + re.escape(name) + r"\s+v" + V + r"[ \t\r]*$", modules, re.MULTILINE)
        require(len(hits) == 1, "driver_manifest")
        drivers[key] = hits[0]
    return packages, drivers


def verify_tree(root: Path, names: tuple[str, ...], sums: bytes):
    # Match the whole frozen tree, including additional files the Go build could see.
    for part in reversed(root.absolute().parents):
        regular(part, True)
    regular(root, True)
    expected = {root / n for n in names}
    dirs = {root / parent for n in names for parent in PurePosixPath(n).parents}
    pending = [root]
    while pending:
        for file in pending.pop().iterdir():
            if file in dirs:
                regular(file, True)
                pending.append(file)
            else:
                require(file in expected, "extra_source")
                expected.remove(file)
    require(not expected and CAPTURE["manifest"](root, names) == sums, "changed_source")


@dataclass
class Run:
    state: str = "run"
    named: bool = False
    frame: str = ""
    versions: dict[int, tuple[str, ...]] = field(default_factory=dict)
    marker: tuple[str, ...] | None = None
    ssh_system: str | None = None
    suite_marker: tuple[str, ...] | None = None
    schema_marker: tuple[str, ...] | None = None
    line: int = 0


@dataclass
class Package:
    last: datetime
    state: str = "started"
    summary: str = ""
    banner: str = ""
    tests: dict[str, Run] = field(default_factory=dict)
    build_failed: bool = False
    line: int = 0


def output(package: Package, name: str, test: str, text: str):
    clean = text.strip()
    if not test:
        if clean in ("PASS", "FAIL"):
            require(not package.banner, "duplicate_banner")
            package.banner = clean.lower()
        if clean in ("FAIL\t" + MODULE + name + " [setup failed]", "FAIL\t" + MODULE + name + " [build failed]"):
            require(not package.summary, "invalid_package_summary")
            package.summary = "build_failure"
            return
        if clean.startswith(("ok  \t", "FAIL\t", "?   \t")):
            parts = clean.split("\t")
            require(len(parts) == 3 and parts[1] == MODULE + name and not package.summary, "invalid_package_summary")
            status = {"ok": "pass", "FAIL": "fail", "?": "skip"}[parts[0].strip()]
            require("(cached)" not in clean, "cached_run")
            require(parts[2] == "[no test files]" if status == "skip" else
                    re.fullmatch(r"[0-9]+\.[0-9]+s", parts[2]), "invalid_package_summary")
            package.summary = status
        return
    run = package.tests[test]
    if clean.startswith("=== RUN"):
        require(clean == "=== RUN   " + test and not run.named, "duplicate_test")
        run.named = True
    if clean.startswith(("--- PASS:", "--- SKIP:", "--- FAIL:")):
        match = re.fullmatch(r"--- (PASS|SKIP|FAIL): " + re.escape(test) + r" \([0-9]+(?:\.[0-9]+)?s\)", clean)
        require(match and not run.frame, "invalid_test_frame")
        run.frame = match[1].lower()
    short = name.removeprefix("internal/")
    if test.split("/")[0] in ("TestControlSchemaDowngradeMatrix", "TestControlWriterLegacyPrograms"):
        line = re.sub(r"^[A-Za-z0-9_]+_test\.go:[0-9]+: ", "", clean)
        if line.startswith("confirmed original schema"):
            match = re.fullmatch(r"confirmed original schema ([1-9][0-9]?) binary_sha256=([a-f0-9]{64})", line)
            require(match and run.schema_marker is None and run.named and not run.frame and run.state == "run" and
                    "/" in test, "invalid_schema_marker")
            run.schema_marker = match.groups()
        return
    if test == "TestClientSuiteBuild":
        line = re.sub(r"^[A-Za-z0-9_]+_test\.go:[0-9]+: ", "", clean)
        if line.startswith("sahara-suite-v1"):
            marker = SUITE_BINDING.fullmatch(line)
            require(name == "internal/model" and marker and run.suite_marker is None and run.named and
                    not run.frame and run.state == "run", "invalid_suite_marker")
            run.suite_marker = marker.groups()
        return
    if test.split("/")[0] not in ROOT_TESTS:
        return
    line = re.sub(r"^[A-Za-z0-9_]+_test\.go:[0-9]+: ", "", clean)
    if line.startswith("sahara-client-v1"):
        marker = BINDING.fullmatch(line)
        require(marker and test == STAMPS.get(short) and run.marker is None and run.named and
                not run.frame and run.state == "run", "invalid_build_marker")
        run.marker = marker.groups()
    criteria = CASES.get((short, test))
    if not criteria:
        return
    for index, pattern in enumerate(criteria[1]):
        found = re.fullmatch(pattern, line)
        if found:
            require(index not in run.versions and run.named and not run.frame and run.state == "run", "duplicate_version")
            run.versions[index] = found.groups()
            if (short, test) == ("terminal", STAMPS["terminal"]):
                run.ssh_system = line.split(" on ")[1].split()[0]


def parse(data: bytes) -> dict[str, Package]:
    require(data.endswith(b"\n") and len(data) <= MAX_LOG, "truncated_or_oversized")
    require(0 < data.count(b"\n") <= MAX_EVENTS, "invalid_event_count")
    packages: dict[str, Package] = {}
    build_messages, failures, reported = set(), set(), set()
    for line_number, raw in enumerate(data.split(b"\n")[:-1], 1):
        require(0 < len(raw) <= 65536)
        row = KIT["strict_json"](raw)
        action = row["Action"]
        if action in {"build-fail", "build-output"}:
            source = row["ImportPath"]
            require(type(source) is str and 0 < len(source) <= 1024 and source not in failures, "invalid_build_failure")
            if action == "build-output":
                require(set(row) == {"Action", "ImportPath", "Output"} and type(row["Output"]) is str)
                build_messages.add(source)
            else:
                require(set(row) == {"Action", "ImportPath"})
                failures.add(source)
            continue
        require(action in {"start", "run", "pause", "cont", "output"} | END)
        keys = {"Time", "Action", "Package"}
        full = row["Package"]
        require(type(full) is str and full.startswith(MODULE))
        name = full[len(MODULE):]
        require(0 < len(name) <= 160 and re.fullmatch(r"[A-Za-z0-9_/-]+", name))
        when = datetime.fromisoformat(row["Time"])
        require(when.utcoffset() is not None)
        test = row.get("Test", "")
        if "Test" in row:
            require(type(test) is str and 0 < len(test) <= 4096)
            keys.add("Test")
        if action in END:
            keys.add("Elapsed")
            if action == "fail" and not test and "FailedBuild" in row:
                keys.add("FailedBuild")
            elapsed = row["Elapsed"]
            require(type(elapsed) in (float, int) and math.isfinite(elapsed) and 0 <= elapsed <= 86400)
        if action == "output":
            keys.add("Output")
            require(type(row["Output"]) is str)
            if "OutputType" in row:
                keys.add("OutputType")
                require(row["OutputType"] in {"frame", "error", "error-continue"})
        require(set(row) == keys)
        if action == "start":
            require(not test and name not in packages and len(packages) < 1024, "duplicate_or_invalid_package")
            packages[name] = Package(last=when, line=line_number)
            continue
        p = packages.get(name)
        require(p and p.state == "started" and when >= p.last, "out_of_order")
        p.last = when
        if not test:
            if action == "output":
                output(p, name, "", row["Output"])
                continue
            require(action in END and all(t.state in END for t in p.tests.values()), "unfinished_package")
            if "FailedBuild" in row:
                require(row["FailedBuild"] in failures and p.summary == "build_failure" and not p.banner and not p.tests,
                        "invalid_build_failure")
                reported.add(row["FailedBuild"])
                p.build_failed = True
                p.state = "fail"
                continue
            require(p.summary == action and (action == "skip" or p.banner == action), "missing_or_conflicting_package_summary")
            require(action != "skip" or not p.tests and not p.banner, "conflicting_package_skip")
            require(action == "fail" or all(t.state != "fail" for t in p.tests.values()), "hidden_failure")
            p.state = action
            continue
        primary = test.split("/")[0]
        if primary in ROOT_TESTS:
            require(name == "internal/" + ROOT_TESTS[primary], "wrong_test_package")
            require(test == primary or (ROOT_TESTS[primary], test) in CASES, "unexpected_client_subtest")
        run = p.tests.get(test)
        if action == "run":
            require(run is None and (test == primary or primary in p.tests and p.tests[primary].state == "run"), "duplicate_or_orphan_test")
            p.tests[test] = Run(line=line_number)
            continue
        require(run and run.state not in END, "orphan_event")
        if action == "output":
            output(p, name, test, row["Output"])
        elif action in ("pause", "cont"):
            require(run.state == ("run" if action == "pause" else "pause"), "invalid_pause")
            run.state = "pause" if action == "pause" else "run"
        else:
            require(action in END and run.named and run.state == "run" and run.frame == action, "unfinished_test")
            run.state = action
    require(packages and all(p.state in END for p in packages.values()), "unfinished_log")
    require(build_messages <= failures == reported, "go_build_incomplete")
    return packages


def assess(data: bytes, *, scope="legacy", pin=None, target=None, exit_code=None,
           expected=None, drivers=None):
    packages = parse(data)
    reasons = set()
    if scope == "legacy":
        reasons.add("legacy_unbound")
    else:
        require(target in KIT["TARGETS"] and KIT["HEX"].fullmatch(pin) and
                scope in ("clients", "all") and type(exit_code) is int and 0 <= exit_code <= 255, "invalid_binding")
        if set(packages) != (TARGET_PACKAGES if scope == "clients" else expected):
            reasons.add("incomplete_or_unexpected_package_set")
        if exit_code != 0:
            reasons.add("nonzero_go_exit")
    if any(p.state == "fail" for p in packages.values()):
        reasons.add("package_failed")
    if any(p.build_failed for p in packages.values()):
        reasons.add("go_build_failed")
    markers = {}
    for short, stamp in STAMPS.items():
        p = packages.get("internal/" + short)
        marker = p and p.tests.get(stamp) and p.tests[stamp].marker
        if marker:
            markers[short] = marker
        if not p or p.state != "pass":
            reasons.add("required_package_not_passed")
    if set(markers) != set(STAMPS):
        reasons.add("missing_build_marker")
    if len(set(markers.values())) > 1:
        reasons.add("mixed_build_markers")
    if scope != "legacy":
        if any(mark[0] != sha256(pin.encode("ascii")).hexdigest() for mark in markers.values()):
            reasons.add("wrong_source_pin")
        if any(mark[1] != target for mark in markers.values()):
            reasons.add("wrong_build_target")
    inventory = {}
    results = []
    for (short, test), (components, patterns) in CASES.items():
        p = packages.get("internal/" + short)
        parent = p and p.tests.get(test.split("/")[0])
        run = p and p.tests.get(test)
        status = run.state if run else "not_run"
        if status != "pass" or not parent or parent.state != "pass":
            reasons.add("client_not_passed")
        versions = {}
        if run and status == "pass":
            if len(run.versions) != len(patterns):
                reasons.add("missing_version")
            elif len(set(run.versions.values())) != 1:
                reasons.add("mixed_versions")
            else:
                versions = dict(zip(components, run.versions[0], strict=True))
                for k, v in versions.items():
                    if v != inventory.setdefault(k, v):
                        reasons.add("mixed_versions")
                    if drivers and k in drivers and drivers[k] != v:
                        reasons.add("unexpected_driver_version")
                if "httpx" in versions and versions != {"httpx": "0.29.0", "paramiko": "5.1.0", "mcp_python": "2.3.0"}:
                    reasons.add("unexpected_handoff_version")
                if "go_net_http" in versions and any(
                        "go" + versions["go_net_http"] != m[2] for m in markers.values()):
                    reasons.add("mixed_go_toolchains")
                if run.ssh_system and target and target.split("/")[0] != run.ssh_system:
                    reasons.add("wrong_build_target")
        results.append({"package": "internal/" + short, "test": test, "result": status,
                        "parent_result": parent.state if parent and "/" in test else None,
                        "package_result": p.state if p else "not_run", "expected_clients": list(components),
                        "versions": versions or None})
    counts = Counter(r["result"] for r in results)
    return {
        "format": "sahara-clientcheck-v1", "scope": scope,
        "evidence": "go_test_source_only", "binary_exercised": False, "field_validation": False,
        "verified": not reasons, "issues": sorted(reasons),
        "log_sha256": sha256(data).hexdigest(), "source_sha256": pin, "target": target, "go_exit": exit_code,
        "go_version": next(iter(markers.values()))[2] if len(set(markers.values())) == 1 else None,
        "marker_packages": len(markers), "packages": len(packages),
        "failed_packages": sum(p.state == "fail" for p in packages.values()),
        "counts": {s: counts[s] for s in ["pass", "fail", "skip", "not_run"]},
        "passed_without_version": sum(r["result"] == "pass" and not r["versions"] for r in results),
        "checks": results,
    }


class Options(argparse.ArgumentParser):
    def error(self, message):
        raise Invalid("invalid_arguments")


def review(argv):
    parser = Options(description=__doc__, allow_abbrev=False)
    parser.add_argument("--log", type=Path)
    parser.add_argument("--verify-copy", type=Path)
    parser.add_argument("--legacy", action="store_true")
    parser.add_argument("--stage", type=Path)
    parser.add_argument("--sha256")
    parser.add_argument("--target")
    parser.add_argument("--scope", choices=["all", "clients"])
    parser.add_argument("--exit-code", type=int)
    flags = [t.split("=", 1)[0] for t in argv if t.startswith("--")]
    require(len(set(flags)) == len(flags), "duplicate_flag")
    args = parser.parse_args(argv)
    if args.verify_copy is not None:
        require(set(flags) == {"--verify-copy", "--stage", "--sha256"}, "invalid_arguments")
        snapshot(args.stage, args.sha256, args.verify_copy)
        return {"format": "sahara-client-source-v1", "source_sha256": args.sha256,
                "copy_matches_source": True, "client_results_verified": False}
    require(args.log is not None, "invalid_arguments")
    data = read(args.log, MAX_LOG)
    if args.legacy:
        require(set(flags) == {"--log", "--legacy"}, "invalid_arguments")
        return assess(data)
    require(args.sha256 and args.stage and args.target in KIT["TARGETS"] and
            args.exit_code is not None and 0 <= args.exit_code <= 255, "invalid_arguments")
    names, drivers = snapshot(args.stage, args.sha256)
    return assess(data, scope=args.scope or "clients", pin=args.sha256, target=args.target,
                  exit_code=args.exit_code, expected=names, drivers=drivers)


def main(argv):
    try:
        info = review(argv)
    except Exception as exc:
        # Never include paths, tracebacks, subprocess output, supplied flags or failed values.
        issue = str(exc) if isinstance(exc, Invalid) else "invalid_or_unreadable_input"
        print(json.dumps({"format": "sahara-clientcheck-v1", "verified": False, "issues": [issue]}))
        return 2
    print(json.dumps(info, indent=2, sort_keys=True))
    return 0 if info.get("verified") or info.get("copy_matches_source") else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
