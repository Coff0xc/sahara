"""Capture a fixed, local development tree for preview builds and test runs.

The official release workflow requires a clean checkout. This separate tool
intentionally includes newly written source files, never a workstation dump.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path, PurePosixPath
import re
import runpy

ROOT = Path(__file__).resolve().parents[1]
SOURCE = runpy.run_path(str(ROOT / "scripts" / "package-source.py"))
FIXED = {
    "cmd/sahara-hivm/acceptance.md",
    "eval/study/runtime-live.py",
    "scripts/enterprise_regional_check.py", "scripts/test_enterprise_regional_check.py",
    "scripts/verify_regional_receipts.py", "scripts/test_verify_regional_receipts.py",
    "scripts/enterprise_guide_pack.py", "scripts/test_enterprise_guide_pack.py",
    "eval/enterprise/fairness_audit.py", "eval/enterprise/fairness_audit_test.py",
    "eval/enterprise/local_review_pacing_audit.py", "eval/enterprise/test_local_review_pacing_audit.py",
    "docs/enterprise-lab/regional-partitions.zh-CN.md", "docs/enterprise-lab/regional-chain.zh-CN.md",
    "docs/enterprise-lab/wave4-comparison.json",
    # Public lab instructions only. Never include a local database, private approval or raw field log.
    *(f"docs/enterprise-lab/{name}" for name in (
        "README.md", "admission.zh-CN.md", "ai-drafts.zh-CN.md",
        "ai-remediation.zh-CN.md", "association.zh-CN.md", "authorization.zh-CN.md",
        "calendar.zh-CN.md", "capability-study.zh-CN.md", "capability.zh-CN.md",
        "capacity-tiers.zh-CN.md", "classification.zh-CN.md", "delivery.zh-CN.md",
        "event-envelope.zh-CN.md", "failover.zh-CN.md", "fairness.zh-CN.md",
        "field-gates.zh-CN.md", "field-release.zh-CN.md", "identity.zh-CN.md",
        "inquiry.zh-CN.md", "lifecycle.zh-CN.md", "local-ranking.zh-CN.md",
        "migration.zh-CN.md", "offline.zh-CN.md", "planner.zh-CN.md",
        "process-api.zh-CN.md", "process-mixed.zh-CN.md", "r7-shadow.zh-CN.md",
        "receiver-stages.zh-CN.md", "region.zh-CN.md", "regional-dr.zh-CN.md",
        "regional-drill.zh-CN.md", "regional-integration.zh-CN.md", "regional-store.zh-CN.md",
        "regression.zh-CN.md", "review-chain.zh-CN.md", "summary.zh-CN.md",
        "value.zh-CN.md", "workflow-timeline.zh-CN.md", "workspace-entry.zh-CN.md",
    )),
    "docs/enterprise-lab/r7-shadow-results.json", "docs/enterprise-lab/baseline-map.json",
    "eval/capacity/workflow_audit.py", "eval/capacity/workflow_audit_test.py", "eval/enterprise/value_audit_test.py",
    "scripts/enterprise_baseline.py", "scripts/test_enterprise_baseline.py", "scripts/test_regional_postgres.py", "scripts/test_regional_postgres_test.py",
    "scripts/test_regional_ha.py", "scripts/test_regional_ha_test.py", "scripts/verify_regional_ha.py",
    "docs/enterprise-lab/regional-rehearsal-v2.ndjson", "docs/enterprise-lab/regional-rehearsal.ndjson",
    "scripts/swarm-qa.py", "scripts/test-aidecoy-ui.cjs", "scripts/test-workflow-ui.cjs",
    "scripts/accept-development.py", "scripts/test_accept_development.py", *SOURCE["V3_PUBLIC_RECORDS"],
    "internal/control/web/mark.svg", "internal/control/web/sahara.jpg",
    "docs/AOF-Tracker-LICENSE.txt", "docs/ThreatDefence-LICENSE.txt",
    "eval/recovery/site.py", "eval/recovery/reconcile.py", "eval/enterprise/value_audit.py",
    "docs/enterprise-lab/r7-registration-wave3.json", "docs/enterprise-lab/r7-shadow-results-wave3.json",
    "eval/enterprise/verify_shadow.py", "eval/enterprise/test_verify_shadow.py", "docs/enterprise-lab/r7-registration.json",
    "eval/recovery/enterprise_dr.py", "eval/recovery/enterprise_dr_test.py",
    "eval/recovery/enterprise_release.py", "eval/recovery/enterprise_release_test.py",
    "eval/recovery/enterprise_gates.py", "eval/recovery/enterprise_gates_test.py",
    "eval/recovery/enterprise_snapshot.py", "eval/recovery/enterprise_snapshot_test.py",
    "eval/capacity/enterprise_reconcile.py", "eval/capacity/enterprise_reconcile_test.py",
    "eval/capacity/enterprise_tiers.py", "eval/capacity/enterprise_tiers_test.py",
    "eval/capacity/run-acceptance.py", "eval/capacity/summarize-acceptance.py", "eval/capacity/host_metrics.py",
    "tests/test_capacity_runner.py", "tests/test_capacity_summary.py",
    *(f"eval/enterprise/{mode}.synthetic.json" for mode in ("scope", "plan", "lifecycle", "region", "offline")),
    *SOURCE["CONSOLE_FILES"], *SOURCE["SHOWCASE_FILES"],
    "LICENSE", "NOTICE", "LEGAL.md", "SECURITY.md", "go.mod", "go.sum", "README.md", "README_ZH.md", "CHANGELOG.md",
    "deploy/backup_support.py", "deploy/standalone.md", "scripts/build-release.py", "scripts/package-source.py",
    "scripts/check-release-notices.py", "scripts/schema-15.commit",
    "scripts/preview_source.py", "scripts/build-preview.py", "scripts/test_build_preview.py",
    "scripts/preview_manual.py", "scripts/preview-manual.html", "scripts/test_preview_manual.py",
    "scripts/preview_validation.py", "scripts/preview-validation.html", "scripts/test_preview_validation.py",
    "scripts/check_guides.py", "scripts/test_check_guides.py",
    "scripts/capability_review.py", "scripts/test_capability_review.py", "scripts/capability-review.html",
    "scripts/verify-preview.py", "scripts/test_verify_preview.py",
    "scripts/test-windows.ps1", "scripts/test-scenario-review.ps1", "scripts/research-index.py", "scripts/test_research_index.py",
    *SOURCE["ACCEPTANCE_FILES"], *SOURCE["SWARM_RESULTS"],
    "internal/app/wizardweb/install_browser.py",
    "docs/directory-review.schema.json", "docs/scenarios/test_editor.py",
    "eval/corpus/v1/manifest.json", "eval/corpus/v1/samples.jsonl",
    "eval/protocol-chain/review/observations.json", "eval/agent-lab/results/trials.jsonl",
    "eval/defense-lab/approval-controls.json", "eval/defense-lab/approval-history.json",
    "eval/defense-lab/history.json", *SOURCE["STUDY_FILES"],
    "scripts/test_package_source.py",
}
NOTICE_FILES = {"LICENSE", "LICENSE-3RD-PARTY.md", "LICENSE-GO", "LICENSE-LOGO",
                "LICENSE-MMAP-GO", "LICENSE-SQLITE", "LICENSE-SQLITE_VEC",
                "NOTICE", "NOTICE.txt", "PATENTS", "README.md"}
PUBLIC_EXAMPLES = {
    "docs/scenarios": {"README.zh-CN.md", "editor.html", "artifact-search.json", "data-catalog.json",
                       *(PurePosixPath(n).name for n in SOURCE["SWARM_EXAMPLES"]),
                       "enterprise-artifact-search.json", "enterprise-data-catalog.json",
                       "enterprise-inventory-r1.json", "enterprise-inventory-r2.json",
                       "enterprise-device-handoff.json", "enterprise-device-inventory.json"},
    "docs/handoff-v1": {"correction.example.json", "event.example.json", "event.schema.json",
                        "policy.example.json", "receipt.example.json", "receipt.schema.json"},
    "docs/status-template-v1": {"packing.example.json", "schema.json"},
    "docs/status-template-v2": {"README.zh-CN.md", "editor.html", "packing-line.example.json", "print-queue.example.json", "schema.json"},
}
EVAL_GO = {"enterprise", "agent-lab", "capacity", "corpus-hash", "credential-chain-demo", "guestcheck", "mcp-recovery",
           "migration-rehearsal", "recovery", "scenario-01", "score", "study"}
MAX_FILE = 16 << 20
MAX_TREE = 128 << 20


def portable(name: str) -> bool:
    return all(len(p) <= 255 and re.fullmatch(r"[a-zA-Z0-9_][a-zA-Z0-9_.+@-]*", p) and not p.endswith(".")
               and not re.fullmatch(r"(?i)(con|prn|aux|nul|com\d|lpt\d)(\..*)?", p)
               for p in name.split("/"))


def allowed(name: str) -> bool:
    path = PurePosixPath(name)
    if not portable(name) or SOURCE["sensitive_path"](path):
        return False
    if name in FIXED:
        return True
    if name.startswith(("internal/", "cmd/", "pkg/", "deploy/workflow-init/")) and path.suffix == ".go":
        return True
    if name.startswith("eval/") and len(path.parts) == 3 and path.suffix == ".go":
        return path.parts[1] in EVAL_GO
    if name.startswith("internal/"):
        if re.fullmatch(r"internal/control/web/skills/[a-z-]+/SKILL\.md", name):
            return True
        if path.parent.as_posix() in {"internal/app/wizardweb", "internal/control/web", "internal/access/web"}:
            return path.suffix in {".js", ".css", ".html"} or path.name == "browser.py"
        if path.parent.as_posix() in {"internal/control/testdata", "internal/lureproto/testdata",
                                     "internal/app/testdata"}:
            return path.suffix == ".py"
        return name in {"internal/lureproto/testdata/clientcheck/go.mod", "internal/lureproto/testdata/clientcheck/go.sum",
                        "internal/localproto/testdata/clientcheck/go.mod", "internal/localproto/testdata/clientcheck/go.sum"}
    if name.startswith("third_party/"):
        return path.name in NOTICE_FILES
    if path.parent.as_posix() in PUBLIC_EXAMPLES:
        return path.name in PUBLIC_EXAMPLES[path.parent.as_posix()]
    if name.startswith("docs/"):
        return path.suffix == ".md" and path.parent.as_posix() in {"docs", "docs/production-readiness-research"}
    return path.parent.as_posix() in {"eval/guestcheck", "eval/study", "eval/capacity"} and path.suffix == ".md"


def inventory(root: Path) -> tuple[str, ...]:
    raw = SOURCE["git"](root, "ls-files", "--cached", "--others", "--exclude-standard", "-z", "--",
                        "cmd", "internal", "pkg", "third_party", "docs", "eval", "deploy", "scripts",
                        "tests", "go.mod", "go.sum", "LICENSE", "NOTICE", "LEGAL.md", "SECURITY.md",
                        "README.md", "README_ZH.md")
    names = tuple(sorted(n for n in map(os.fsdecode, raw.split(b"\0")) if n and allowed(n)))
    if not {"go.mod", "go.sum", "LICENSE", "NOTICE", "cmd/sahara/main.go", "third_party/README.md",
            "internal/control/web/index.html", "internal/app/wizardweb/index.html",
            *SOURCE["ASSOCIATION_FIXTURES"]}.issubset(names):
        raise ValueError("missing application source, study fixtures, web entry or notice inventory")
    files, directories = set(), {}
    for name in names:
        if not SOURCE["register_portable_path"](name, files, directories):
            raise ValueError("ambiguous preview paths")
    return names


def manifest(root: Path, names: tuple[str, ...], target: Path | None = None) -> bytes:
    total = 0
    entries = []
    captured = {}
    for name in names:
        if not allowed(name):
            raise ValueError("refusing unapproved preview entry")
        origin = SOURCE["regular_source"](root, name)
        with origin.open("rb") as handle:
            if not os.path.samestat(origin.lstat(), os.fstat(handle.fileno())):
                raise ValueError("preview source changed during capture")
            data = handle.read(MAX_FILE + 1)
        total += len(data)
        if len(data) > MAX_FILE or total > MAX_TREE:
            raise ValueError("unexpected preview source size")
        if target is not None:
            captured[name] = data
        entries.append(f"{hashlib.sha256(data).hexdigest()}  {name}\n")
    hashes = "".join(entries).encode("ascii")
    if target is not None:
        if manifest(root, names) != hashes:
            raise ValueError("source changed during capture, use a fresh stage")
        for name, data in captured.items():
            dest = target / name
            dest.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            with dest.open("xb") as f:
                f.write(data)
    return hashes


def capture(root: Path, stage: Path) -> dict:
    root = root.resolve(strict=True)
    if Path(os.fsdecode(SOURCE["git"](root, "rev-parse", "--show-toplevel")).strip()).resolve() != root:
        raise ValueError("expected a local Git checkout")
    stage = stage.resolve(strict=False)
    if stage.is_relative_to(root):
        raise ValueError("use a new staging directory outside the repository")
    rev = SOURCE["git"](root, "rev-parse", "HEAD").decode("ascii").strip()
    if not re.fullmatch(r"[0-9a-f]{40}", rev):
        raise ValueError("unable to identify the base commit")
    names = inventory(root)
    stage.mkdir(mode=0o700)
    source = stage / "source"
    source.mkdir(mode=0o700)
    hashes = manifest(root, names, source)
    if inventory(root) != names or manifest(source, names) != hashes:
        raise ValueError("source changed during capture, use a fresh stage")
    if SOURCE["git"](root, "rev-parse", "HEAD").decode("ascii").strip() != rev:
        raise ValueError("base commit changed during capture")
    result = {"base_commit": rev, "files": len(names), "source_sha256": hashlib.sha256(hashes).hexdigest()}
    (stage / "SOURCE-SHA256SUMS").write_bytes(hashes)
    (stage / "capture.json").write_bytes((json.dumps(result, sort_keys=True) + "\n").encode("ascii"))
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", type=Path, help="new private directory outside the Git checkout")
    print(json.dumps(capture(ROOT, parser.parse_args().stage), indent=2))
