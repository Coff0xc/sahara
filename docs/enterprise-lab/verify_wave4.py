"""Shared offline validation for local development builds and regression evidence."""

import argparse
import collections
import json
import sys
from pathlib import Path
from zipfile import BadZipFile

from verify_delivery import file_matches, require, verify

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(ROOT))


def regression(path):
    counts = collections.Counter()
    with path.open(encoding="utf-8-sig") as handle:
        for line in handle:
            obj = json.loads(line)
            action, test = obj["Action"], obj.get("Test", "")
            require(
                action not in ("fail", "build-fail"),
                f"failed Go action in {test or obj.get('Package', 'unknown')}",
            )
            if action in ("pass", "skip") and "/" not in test:
                counts[("test_" if test else "pkg_") + action] += 1
    return dict(counts)


def check(lab, version="wave4"):
    require(version in ("wave4", "wave5", "wave6"), "edition")
    prefix = version + "-"
    comparison = json.loads((HERE / (prefix + "comparison.json")).read_bytes())
    checks = json.loads((HERE / (prefix + "checks.json")).read_bytes())
    require(
        checks["release_authorized"] is False and checks["scope"] == "synthetic-local", "lab scope"
    )
    wave = lab / version
    info = verify(wave / "delivery-build", comparison, checks)
    file_matches(wave / "offline-tools/study-windows-amd64.exe", checks["study_tool"]["sha256"])
    file_matches(lab / (prefix + "go.jsonl"), checks["suite"]["log_sha256"])
    require(regression(lab / (prefix + "go.jsonl")) == checks["suite"]["top_level"], "Go counts")
    require(regression(lab / (prefix + "ui.jsonl")) == checks["browser"], "browser counts")
    for name, expected in checks["extra_archives"].items():
        require(name == Path(name).name, "unexpected archive name")
        file_matches(wave / name, expected)
    for name, expected in checks["evidence_sha256"].items():
        require(name == Path(name).name, "unexpected local path")
        file_matches(lab / name, expected)
    for name, expected in checks["review_tools"].items():
        require((ROOT / name).resolve().is_relative_to(ROOT), "unexpected local script")
        file_matches(ROOT / name, expected)
    from scripts.enterprise_regional_check import recheck

    chain = {
        "wave4": "regional-chain-01",
        "wave5": "regional-chain-05",
        "wave6": "regional-chain-06",
    }[version]
    result = recheck(lab / chain, checks["chain_sha256"])
    require(result["source_sha256"] == comparison["source"]["source_sha256"], "regional source")
    workflow = json.loads((lab / (prefix + "audit.json")).read_bytes())
    require(
        workflow["performance_pass"] is True and workflow["evidence_pin_checked"] is True,
        "workflow performance report",
    )
    require(workflow["evidence_sha256"] == checks["workflow_evidence_sha256"], "workflow pin")
    from eval.capacity.workflow_audit import audit

    folder = "e20-final" if version == "wave4" else "e20-queue-final"
    bound = workflow["binaries"]
    observed = audit(
        lab / folder, bound["before"], bound["after"], checks["workflow_evidence_sha256"]
    )
    require(observed == workflow, "workflow recomputation")
    if version != "wave4":
        require("partitions" in result["logs"], "partition drill")
    return dict(
        info,
        offline_tools=2,
        suite=checks["suite"]["top_level"],
        receipt_records=result["receipt_records"],
        cuts=result["matched_cuts"],
        lab_evidence_hashes_checked=True,
        field_verified=False,
    )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="dist/_enterprise-lab-02")
    args = parser.parse_args()
    try:
        print(json.dumps(check(args.root.resolve(strict=True)), sort_keys=True))
    except (OSError, ValueError, TypeError, IndexError, KeyError, BadZipFile) as exc:
        raise SystemExit(f"verification failed: {exc}") from None
