"""Verify the world inventory CLI against two approved synthetic revisions."""

import argparse
import hashlib
import json
import re
import subprocess
import tempfile
from datetime import UTC, datetime, timedelta
from pathlib import Path

FIXTURES = Path(__file__).resolve().parents[2] / "docs" / "scenarios"
SITE = "northwind"
APPROVAL_DIGESTS = (
    "38c79ee958bac17b9b937aed149b5de7b86af6604482653ec2818d17d70f3dc1",
    "e3ea0c288ef564af33d9d7852386b4ccaa8d418007b735368d694de0af17beda",
)
EXPECTED_DIFF = [
    {"kind": "asset_renamed", "id": "asset-release", "before": "artifact-repository", "after": "build-repository"},
    {"kind": "role_revoked", "id": "role-backup", "before": "backup-inspection"},
    {"kind": "role_renamed", "id": "role-review", "before": "release-review", "after": "artifact-review"},
    {"kind": "permission_revoked", "id": "role-review", "before": "review_receipt"},
    {"kind": "assignment_revoked", "id": "asset-backup", "related": "role-backup"},
    {"kind": "dependency_removed", "id": "asset-backup", "related": "asset-index", "before": "backs_up"},
]


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def invoke(binary, *arguments, rejects=None):
    result = subprocess.run([binary, *arguments], capture_output=True, text=True, timeout=20, check=False)
    operation = " ".join(arguments[:2])
    if rejects is None:
        require(result.returncode == 0, f"{operation} exited with {result.returncode}")
    else:
        require(result.returncode != 0 and not result.stdout and result.stderr.strip() == rejects,
                f"{operation} did not reject without producing a document")
    return result.stdout


def accept(binary, work):
    now = datetime.now(UTC)
    source = json.loads((FIXTURES / "enterprise-artifact-search.json").read_bytes())
    source.update(time_zone="UTC", start_date=now.date().isoformat(), schedule_days=1,
                  business_days=["sun", "mon", "tue", "wed", "thu", "fri", "sat"],
                  placement_until=(now + timedelta(days=2)).replace(microsecond=0).isoformat())
    source_file = work / "enterprise.json"
    source_file.write_text(json.dumps(source), encoding="utf-8")
    specs = [work / "scenario-1.json"]
    specs[0].write_text(invoke(binary, "scenario", "synthesize", "--input", source_file), encoding="utf-8")
    approvals = []
    for revision, reviewed in enumerate(APPROVAL_DIGESTS, 1):
        fixture = FIXTURES / f"enterprise-inventory-r{revision}.json"
        arguments = ("--site", SITE, "--spec", specs[-1], "--input", fixture)
        raw = invoke(binary, "world", "preview", *arguments)
        require(raw == invoke(binary, "world", "preview", *arguments), "repeated preview differed")
        approval = json.loads(raw)["approval"]
        require(approval["sha256"] == reviewed and approval["inventory"]["site"] == SITE and
                approval["inventory"]["revision"] == revision and approval["scenario_revision"] == revision + 1,
                "preview differs from the reviewed fixture")
        require(approval.get("parent_sha256") == (approvals[-1]["sha256"] if approvals else None),
                "preview did not link to its approved parent")
        invoke(binary, "world", "import", *arguments, "--approve-sha256", "0" * 64,
               rejects="inventory no longer matches the approved preview")
        imported = invoke(binary, "world", "import", *arguments, "--approve-sha256", reviewed)
        spec = json.loads(imported)
        require(spec["revision"] == revision + 1 and spec["workflow"]["enterprise"]["inventory"] == approval,
                "imported scenario does not contain the approved inventory")
        specs.append(work / f"scenario-{revision + 1}.json")
        specs[-1].write_text(imported, encoding="utf-8")
        approvals.append({"scenario_revision": spec["revision"], "inventory_revision": revision, "sha256": reviewed})

    comparison = ("--before", specs[1], "--after", specs[2])
    diff = json.loads(invoke(binary, "world", "diff", "--site", SITE, *comparison))
    require(diff["site"] == SITE and [diff["before_sha256"], diff["after_sha256"]] == list(APPROVAL_DIGESTS)
            and diff["changes"] == EXPECTED_DIFF, "unexpected changes in reviewed inventory diff")
    before, after = diff["before_workflow"], diff["after_workflow"]
    require(before["asset_id"] == after["asset_id"] == "asset-release" and before["review_receipt"] and
            not after["review_receipt"] and before["snapshot_available"] and not after["snapshot_available"] and
            before["preview_object"] and after["preview_object"], "preview did not show the effective workflow")
    generated = [json.loads(path.read_bytes())["workflow"]["enterprise"]["events"] for path in specs[1:]]
    calendar = [[event["kind"] for event in sequence if event.get("edition") == 42] for sequence in generated]
    require(calendar == [
        ["build_succeeded", "approved", "withdrawn", "reapproved", "expired"],
        ["build_succeeded", "approved", "snapshot_unavailable", "expired"],
    ], "the reviewed inventory did not alter business events")
    require(all(event["inventory_sha256"] == approvals[index]["sha256"] and event["asset_id"] == "asset-release"
                for index, sequence in enumerate(generated) for event in sequence),
            "a calendar event lacks the approved graph provenance")
    invoke(binary, "world", "diff", "--site", "orchid", *comparison,
           rejects="an enterprise scenario for the expected site is required")

    package = work / "bundle"
    invoke(binary, "scenario", "generate", "--spec", specs[2], "--output", package)
    verification = invoke(binary, "scenario-verify", "--bundle", package / "bundle.json",
                          "--gateway", package / "gateway.json")
    digest = re.fullmatch(r"Scenario verified: 1 placements, 1 credentials, bundle_sha256=([0-9a-f]{64})\."
                          r" Expiry and revocation are preserved; verification does not reactivate them\.\n",
                          verification)
    require(digest is not None, "scenario verifier did not confirm the packaged release")
    return {
        "scenario_id": diff["scenario_id"],
        "approvals": approvals,
        "changes": diff["changes"],
        "effective_workflows": [before, after],
        "business_calendars": calendar,
        "bundle_sha256": digest[1],
        "checks": ["deterministic_preview", "approved_parent_chain", "wrong_approval_rejected",
                   "two_frozen_imports", "exact_inventory_diff", "cross_site_refused", "scenario_bundle_verified",
                   "effective_workflow_diff", "inventory_driven_business_events"],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--source-revision", help="revision recorded by the caller that built the binary")
    args = parser.parse_args()
    if args.source_revision is not None and not re.fullmatch(r"[0-9a-f]{40}", args.source_revision):
        parser.error("--source-revision must be a full Git commit ID")
    binary = args.binary.resolve(strict=True)
    destination = args.output / "world-inventory-result.json"
    if destination.exists():
        parser.error("output report already exists")
    with binary.open("rb") as binary_file:
        binary_digest = hashlib.file_digest(binary_file, "sha256").hexdigest()
    with tempfile.TemporaryDirectory(prefix="sahara-world-acceptance-") as directory:
        evidence = accept(binary, Path(directory))
    version = invoke(binary, "version").strip()
    require(version.startswith("sahara "), "binary did not report a Sahara version")
    report = {"schema_version": 1, "source": "isolated_synthetic_execution",
              "source_revision": args.source_revision, "binary_version": version, "binary_sha256": binary_digest,
              **evidence}
    args.output.mkdir(parents=True, exist_ok=True)
    with destination.open("x", encoding="utf-8") as output:
        output.write(json.dumps(report, ensure_ascii=False, indent=2) + "\n")


if __name__ == "__main__":
    main()
