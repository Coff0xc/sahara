"""Verify development artifacts offline, including adverse timing results."""

import argparse
import json
from pathlib import Path
from zipfile import BadZipFile

from verify_delivery import file_matches, require
from verify_wave4 import HERE, check


def local_name(name):
    require(
        isinstance(name, str)
        and name not in ("", ".", "..")
        and not any(c in name for c in "/\\:")
        and name == Path(name).name,
        "invalid evidence name",
    )
    return name


def check_replay(lab, build, pins):
    ai = lab / "e27-28-final"
    replay = lab / "e29-31-final" / "wave6-01"
    require(not any(d.is_symlink() for d in (ai, replay, replay.parent)), "linked evidence")
    file_matches(ai / "summary.json", pins["drafts"])
    info = json.loads((ai / "summary.json").read_bytes())
    require(info["source_sha256"] == build["source"]["source_sha256"], "draft source")
    require(
        info["same_simulated_approved_package"] is True
        and info["live_model_used"] is False
        and info["field_verified"] is False
        and info["release_authorized"] is False,
        "simulated model scope",
    )
    require([r["copy"] for r in info["results"]] == ["a", "b"], "draft replicas")
    for r, n in zip(info["results"], [20, 3], strict=True):
        log = ai / local_name(r["raw_log"])
        file_matches(log, r["log_sha256"])
        lines = log.read_text(encoding="utf-8-sig").splitlines()
        passed = [s.split()[2] for s in lines if s.startswith("--- PASS: ")]
        require(
            len(passed) == len(set(passed)) == n and sorted(passed) == sorted(r["passed"]),
            "draft tests",
        )
        require(
            not any(s.strip().startswith(("--- FAIL:", "--- SKIP:", "FAIL")) for s in lines),
            "draft failure",
        )
    file_matches(replay / "SHA256SUMS", pins["replay"])
    expected = {
        "steps.jsonl",
        "summary.json",
        "e29-review.log",
        "e31-audit.log",
        "e31-regressions.log",
    }
    for line in (replay / "SHA256SUMS").read_text("ascii").splitlines():
        digest, name = line.split("  ", 1)
        require(name in expected, "replay member")
        expected.remove(name)
        file_matches(replay / name, digest)
    require(not expected, "incomplete replay")
    report = json.loads((replay / "summary.json").read_bytes())
    file_matches(
        lab / "wave6/offline-tools/enterprise-windows-amd64.exe", report["enterprise_sha256"]
    )
    file_matches(lab / "wave6/tools.json", report["tools_sha256"])
    file_matches(replay / "steps.jsonl", report["steps_sha256"])
    file_matches(replay.parent / "comparison.json", pins["comparison"])
    comparison = json.loads((replay.parent / "comparison.json").read_bytes())
    require(
        comparison["manifests"]["wave6-01"] == pins["replay"]
        and comparison["identical_e29_e30_e31"] is True
        and comparison["identical_inputs"] == 15
        and comparison["timing_only"] == ["e31-regressions"],
        "cross-version comparison",
    )
    require(
        report["source"] == "synthetic"
        and report["steps"] == 15
        and report["laboratory_replay_pass"] is True
        and report["field_authorized"] is False
        and report["release_authorized"] is False
        and report["independent_human_reviews"] == 0
        and report["E30"]["verified_clients"] == 0,
        "replay scope",
    )
    sums = (lab / "wave6/delivery-build/SOURCE-SHA256SUMS").read_text("ascii")
    frozen = {name: digest for digest, name in (s.split("  ", 1) for s in sums.splitlines())}
    oracles = report["independent_oracles_sha256"]
    require(set(oracles) == {"value_audit.py", "value_audit_test.py"}, "value checks")
    for file, digest in oracles.items():
        require(frozen["eval/enterprise/" + file] == digest, "value audit source")
    diffs = report["E31"]["audit"]["differences"]
    require(
        len(diffs) == 8 and all(type(n) is int and n == 0 for n in diffs.values()),
        "value differences",
    )
    return report["steps"]


def check_current(lab):
    result = check(lab, "wave6")
    checks = json.loads((HERE / "wave6-checks.json").read_bytes())
    build = json.loads((HERE / "wave6-comparison.json").read_bytes())
    result["synthetic_replay_steps"] = check_replay(lab, build, checks["synthetic"])
    from eval.capacity.workflow_audit import audit

    timing = json.loads((lab / "wave6-performance.json").read_bytes())
    observed = audit(
        lab / "e20-w6-sealed",
        timing["binaries"]["before"],
        timing["binaries"]["after"],
        checks["frozen_workflow_sha256"],
    )
    require(timing == observed and timing["valid"] is True, "frozen workflow data")
    require(checks["performance_pass"] is timing["performance_pass"], "performance status mismatch")
    require(checks["regression_pass"] is True, "regression status mismatch")
    result["over_limit_ack_pairs"] = [
        f"{drive}-{name}"
        for drive, row in timing["drives"].items()
        for name, pair in row["ack_pairs"].items()
        if pair["pass"] is False
    ]
    result["frozen_performance_pass"] = timing["performance_pass"]
    result["regression_pass"] = True
    result["prior_paced_run"] = json.loads((lab / "e36-audit-v3-closed.log").read_bytes())["status"]
    result["scope"] = "development evidence integrity only"
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="dist/_enterprise-lab-02")
    args = parser.parse_args()
    try:
        summary = check_current(args.root.resolve(strict=True))
        print(json.dumps(summary, sort_keys=True))
        if summary["frozen_performance_pass"] is not True:
            raise SystemExit(1)
    except (OSError, ValueError, TypeError, IndexError, KeyError, BadZipFile) as exc:
        raise SystemExit(f"verification failed: {exc}") from None
