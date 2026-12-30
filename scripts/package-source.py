#!/usr/bin/env python3
"""Package tracked Go release source, never untracked workstation state."""

from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import stat
import subprocess
import tarfile
from html.parser import HTMLParser
from pathlib import Path, PurePosixPath

ROOT_FILES = (
    "Dockerfile", ".dockerignore", "compose.yaml", "go.mod", "go.sum", "README.md", "README_ZH.md",
    "LICENSE", "NOTICE", "LEGAL.md", "SECURITY.md", "CHANGELOG.md", "CONTRIBUTING.md", "CITATION.cff",
)
REQUIRED_ROOT_FILES = set(ROOT_FILES) | {"pkg/trialprotocol/protocol.go", "pkg/trialclient/client.go"}
SOURCE_DIRS = ("cmd", "internal", "pkg", "third_party", "deploy", "scripts", "docs", ".github")
# Include the study CLI that ships the offline verifier. Never glob participant
# records, local predictions, evidence, or the rest of the evaluation tree.
ASSOCIATION_FIXTURES = (
    "eval/study/testdata/association-input.json", "eval/study/testdata/association-truth.json",
)
STUDY_FILES = (
    *ASSOCIATION_FIXTURES,
    "eval/study/analyst.html", "eval/study/cutover-policy.example.json", "eval/study/test_analyst_browser.py",
    "eval/study/runtime-live.py",
    "eval/study/testdata/attribution/plan.json", "eval/study/testdata/attribution/frame.json",
    "eval/study/testdata/attribution/predictions.jsonl",
    "eval/study/testdata/lab-task-plan.json", "eval/study/testdata/lab-task-trace.json",
    "eval/study/testdata/synthetic-artifacts.json",
    "eval/recovery/verify.go", "eval/recovery/site.py", "eval/recovery/reconcile.py",
    "eval/recovery/enterprise_snapshot.py", "eval/recovery/enterprise_snapshot_test.py",
    "eval/recovery/enterprise_dr.py", "eval/recovery/enterprise_dr_test.py",
    "eval/recovery/enterprise_gates.py", "eval/recovery/enterprise_gates_test.py",
    "eval/recovery/enterprise_release.py", "eval/recovery/enterprise_release_test.py",
)

# Only these public synthetic data sets are used by the Go regression tests.
# Neither private study ledgers nor adjacent lab results are release inputs.
GO_TEST_FIXTURES = (
    "eval/corpus/v1/manifest.json", "eval/corpus/v1/samples.jsonl",
    "eval/defense-lab/approval-controls.json", "eval/defense-lab/approval-history.json",
    "eval/defense-lab/history.json", "eval/protocol-chain/review/observations.json",
    "eval/agent-lab/results/trials.jsonl",
)
# The shipped preview and validation scripts import these local tools. Keep the
# public source, fixed pins and synthetic tests together without including any
# adjacent run directories or raw evaluation reports.
ACCEPTANCE_FILES = {
    "eval/agent-lab/main.go",
    *(f"eval/enterprise/{module}{suffix}" for module in (
        "admission", "association", "calendar", "capability", "capability_study", "chain", "classification", "delivery",
        "draft", "draft_local", "events", "fairness", "identity", "inquiry", "lifecycle", "main", "offline", "plan",
        "receiver_stages", "region", "regression", "summary", "takeover_review", "value",
    ) for suffix in (".go", "_test.go")),
    *(f"eval/enterprise/{name}" for name in (
        "events_multisite_test.go", "plan_scope_test.go", "regional_drill_test.go",
        "remediation.go", "summary_demo.go",
        "lifecycle.synthetic.json", "offline.synthetic.json", "plan.synthetic.json", "region.synthetic.json",
        "scope.synthetic.json", "test_verify_shadow.py", "fairness_audit.py", "fairness_audit_test.py",
        "local_review_pacing_audit.py", "test_local_review_pacing_audit.py",
        "value_audit.py", "value_audit_test.py", "verify_shadow.py",
    )),
    *(f"eval/clientcheck/{name}" for name in (
        "README.zh-CN.md", "history-windows.json", "history.py", "review.py", "suite.py",
        "test_history.py", "test_review.py", "test_suite.py",
    )),
    *(f"eval/guestcheck/{name}" for name in (
        "README.md", "drills.md", "init_linux.go", "run.py", "review.py", "test_run.py", "test_review.py",
    )),
    *(f"eval/capacity/{name}" for name in (
        "production.md", "device_linux.go", "device_linux_test.go", "device_other.go", "main.go", "pressure.go",
        "production.go", "production_load.go", "production_recovery.go", "production_rig.go", "production_test.go",
        "production_timeline.go", "production_timeline_test.go", "recovery.go", "workflow_test.go", "write_test.go",
        "run-acceptance.py", "summarize-acceptance.py", "host_metrics.py",
        "enterprise_reconcile.py", "enterprise_reconcile_test.py", "enterprise_tiers.py", "enterprise_tiers_test.py",
        "workflow_clock_windows_test.go", "workflow_clock_other_test.go", "workflow_fixed_test.go",
        "workflow_pages_test.go", "workflow_peak_windows_test.go", "workflow_fullscan_test.go",
        "workflow_audit.py", "workflow_audit_test.py",
    )),
    "tests/test_capacity_runner.py", "tests/test_capacity_summary.py",
}
SWARM_GUIDES = ("swarm-console", "swarm-business", "swarm-data", "swarm-evidence",
                "swarm-association", "swarm-receivers", "swarm-benchmark")
SWARM_RESULTS = {"docs/swarm-association-results.json"}
# The public examples and offline verifiers use these synthetic fixtures and
# build summaries. Do not collect neighboring test runs or operator evidence.
ENTERPRISE_LAB_FILES = {
    f"docs/enterprise-lab/{name}" for name in (
        "baseline-map.json", "console-comparison.json", "delivery-checks.json", "delivery-comparison.json",
        "integrated-checks.json", "integrated-comparison.json", "m0-checks.json", "m0-comparison.json",
        "r7-registration.json", "r7-registration-wave3.json", "r7-shadow-results.json", "r7-shadow-results-wave3.json",
        "regional-checks.json", "regional-comparison.json", "regional-rehearsal-v2.ndjson",
        "regional-rehearsal.ndjson", "replay-comparison.json", "review-samples.json", "wave2-checks.json",
        "wave2-comparison.json", "wave4-checks.json", "wave4-comparison.json", "wave5-checks.json",
        "wave5-comparison.json", "wave6-checks.json", "wave6-comparison.json", "workflow_tail.py",
        "test_verify_delivery.py", "test_verify_wave6.py",
        "verify_delivery.py", "verify_wave2.py", "verify_wave4.py", "verify_wave5.py", "verify_wave6.py",
    )
}
SWARM_EXAMPLES = {
    f"docs/scenarios/enterprise-{domain}-review{suffix}.json"
    for domain in ("purchase", "shipment", "training") for suffix in ("", "-inventory")
}
V3_PUBLIC_RECORDS = {
    "docs/sahara-v3-acceptance-matrix.json",
    "docs/sahara-v3-round4-integration.json",
    "docs/sahara-v3-round5-portability.json",
    "docs/sahara-v3-round5-gates.json",
    "docs/sahara-v3-round5-integration.json",
}

PUBLIC_EXAMPLES = {
    *SWARM_EXAMPLES, *SWARM_RESULTS, *ENTERPRISE_LAB_FILES,
    "docs/enterprise-honeynet-worklist.json", *V3_PUBLIC_RECORDS,
    "docs/directory-review.schema.json", "docs/scenarios/editor.html",
    "docs/scenarios/artifact-search.json", "docs/scenarios/data-catalog.json",
    "docs/scenarios/enterprise-artifact-search.json", "docs/scenarios/enterprise-data-catalog.json",
    "docs/scenarios/enterprise-inventory-r1.json", "docs/scenarios/enterprise-inventory-r2.json",
    "docs/scenarios/enterprise-device-inventory.json", "docs/scenarios/enterprise-device-handoff.json",
    "docs/handoff-v1/correction.example.json", "docs/handoff-v1/event.example.json",
    "docs/handoff-v1/event.schema.json", "docs/handoff-v1/policy.example.json",
    "docs/handoff-v1/receipt.example.json", "docs/handoff-v1/receipt.schema.json",
    "docs/status-template-v1/packing.example.json", "docs/status-template-v1/schema.json",
    "docs/status-template-v2/packing-line.example.json", "docs/status-template-v2/print-queue.example.json",
    "docs/status-template-v2/schema.json", "docs/status-template-v2/editor.html",
}
CONSOLE_FILES = {
    "internal/control/web/mark.svg", "internal/control/web/sahara.jpg",
    *(f"internal/control/web/skills/{skill}/SKILL.md" for skill in (
        "advisory-review", "alert-review", "audit-review", "automatic-review",
        "case-queue", "delivery-review", "event-search", "node-policy", "node-status",
        "operations-report", "session-review", "site-health", "source-containment",
        "source-correlation", "swarm-plan", "swarm-rollback", "swarm-status", "swarm-withdraw",
    )),
    "docs/AOF-Tracker-LICENSE.txt", "docs/ThreatDefence-LICENSE.txt",
}
SHOWCASE_FILES = {
    "docs/showcase/sahara-tour.mp4", "docs/showcase/sahara-tour.gif",
    *(f"docs/showcase/{view}-{lang}.png" for view in ("overview", "swarm", "replay", "defense", "approval") for lang in ("en", "zh")),
    *(f"docs/showcase/{view}-{lang}.svg" for view in ("architecture", "runtime", "agent-defense") for lang in ("en", "zh")),
    *(f"docs/showcase/investigation-{lang}.gif" for lang in ("en", "zh")),
}
REVIEWED_MEDIA = SHOWCASE_FILES | {
    "docs/agent-pilot/Sahara-Agent-Implementation.zh-CN.pdf", "docs/agent-pilot/Sahara-Agent-Review.zh-CN.pdf",
    "docs/agent-pilot/sahara-investigation.png", "docs/agent-pilot/sahara-jobs-investigation.png",
    "docs/agent-pilot/sahara-jobs-workbench.png", "docs/agent-pilot/sahara-protocol-chain-evidence.png",
    "docs/agent-pilot/sahara-protocol-chain-overview.png", "docs/agent-pilot/sahara-workbench.png",
    "docs/agent-pilot/SHA256SUMS", "docs/screenshots/case-en.png", "docs/screenshots/case-zh.png",
    "docs/screenshots/overview-zh.png", "docs/screenshots/receipt-en.png", "docs/screenshots/receipt-zh.png",
}
# These scripts and styles are embedded directly by Go, not linked by WebAssets pages.
DIRECT_WEB_ASSETS = {
    "internal/atomicview/page_layout.css", "internal/atomicview/page_layout.js",
    "internal/atomicview/view.css", "internal/atomicview/view.js",
    "internal/sensor/industry_environment.js",
    "internal/sensor/industry_page.css", "internal/sensor/industry_page_tabler.css",
    "internal/sensor/industry_page.js", "internal/sensor/industry_page_profile.js",
    "internal/sensor/industry_page_board.js", "internal/sensor/industry_page_insights.js",
    "internal/sensor/industry_page_requests.js",
    "internal/sensor/simflow_page.css", "internal/sensor/simflow_page.js",
}
BUSINESS_VIEW_FILES = {
    *DIRECT_WEB_ASSETS,
    "internal/atomicview/components/factory-production-output.json",
    "internal/sensor/industry_page.LICENSE", "internal/sensor/industry_page.md",
    "internal/sensor/industry_page.html", "internal/sensor/simflow_page.html",
    "cmd/sahara-component/README.zh-CN.md",
    "cmd/sahara-component/mapping.html", "cmd/sahara-component/mapping.js", "cmd/sahara-component/mapping.css",
    "cmd/sahara-component/preview.html", "cmd/sahara-component/preview.js", "cmd/sahara-component/preview.css",
    "cmd/sahara-component/examples/ordinary.html", "cmd/sahara-component/examples/production-panel.html",
    "cmd/sahara-component/examples/return-panel.html", "cmd/sahara-component/examples/room-card.json",
    "cmd/sahara-layout/README.zh-CN.md", "cmd/sahara-layout/editor.html", "cmd/sahara-layout/editor.js",
    "cmd/sahara-layout/examples/dispatch.html", "cmd/sahara-layout/examples/workbench.html",
    "cmd/sahara-layout/examples/factory-production-output.page.json",
}
WEB_PAGES = {
    "internal/access/web/login.html": "/_access/",
    "internal/control/web/index.html": "/assets/",
    "internal/app/wizardweb/index.html": "/",
    "internal/app/wizardweb/install.html": "/",
    "docs/scenarios/editor.html": None,
    "docs/status-template-v2/editor.html": None,  # standalone file
}
REQUIRED_RELEASE_FILES = PUBLIC_EXAMPLES | set(GO_TEST_FIXTURES) | set(STUDY_FILES) | set(WEB_PAGES) | ACCEPTANCE_FILES | {
    *BUSINESS_VIEW_FILES, *SHOWCASE_FILES, "docs/datasheet.md", "docs/datasheet.zh-CN.md",
    "docs/production-acceptance.md", "docs/recovery-operations.md", "docs/cli.md", "docs/source-maintenance.md",
    "cmd/sahara-hivm/acceptance.md",
    "internal/app/wizardweb/install_browser.py",
    "docs/scenarios/README.zh-CN.md", "docs/scenarios/test_editor.py",
    "docs/status-template-v2/README.zh-CN.md", "third_party/README.md",
    *(f"docs/{guide}.zh-CN.md" for guide in (
        *SWARM_GUIDES,
        "setup", "setup-wizard", "wizard-install", "self-test", "private-dir", "site-runtime", "support-report",
        "site-autostart", "site-retirement", "site-snapshots", "site-upgrade", "control-upgrade",
        "control-snapshot", "offline-updates", "first-investigation", "operator-access", "status-template",
        "operator-sso", "directory-review", "analytics", "mysql-compatibility", "smtp-starttls",
        "notification-handoff", "operations-reports", "site-access-check", "site-access-proof",
    )),
}
SOURCE_CHECKSUMS = "SOURCE-SHA256SUMS"


def study_source(path: PurePosixPath) -> bool:
    return path.as_posix() in STUDY_FILES or (
        path.parent.as_posix() == "eval/study" and path.suffix in (".go", ".md")
    )


def portable_name(name: str) -> bool:
    """One unambiguous checksum line and a usable path on all release targets."""
    return name.isprintable() and not re.search(r'[<>:"\\|?*]', name) and all(
        not part.endswith((" ", "."))
        and not re.fullmatch(r"(?i)(con|prn|aux|nul|com\d|lpt\d)(\..*)?", part)
        for part in PurePosixPath(name).parts
    )


def register_portable_path(name: str, files: set[str], directories: dict[str, str]) -> bool:
    """Reject collisions among both files and directory names on all targets."""
    parts = name.split("/")
    for count in range(1, len(parts)):
        parent = "/".join(parts[:count])
        key = parent.casefold()
        if key in files or (key in directories and directories[key] != parent):
            return False
        directories[key] = parent
    key = name.casefold()
    if key in files or key in directories:
        return False
    files.add(key)
    return True


def reviewed_source(path: PurePosixPath) -> bool:
    """Allow source and reviewed examples, not arbitrary tracked operator output."""
    name, parent, ext = path.as_posix(), path.parent.as_posix(), path.suffix
    if name.casefold() == "docs/vps-access.md" or any(
        part.casefold() in {".local", ".research", "artifacts", "data", "var", "dist",
                            "deploy-acceptance-out", "sahara-local", "out"} for part in path.parts
    ):
        return False
    if name in ROOT_FILES or name in REQUIRED_RELEASE_FILES or name in CONSOLE_FILES or study_source(path):
        return True
    top = path.parts[0]
    if top == "docs":
        return ext == ".md" or name in REVIEWED_MEDIA
    if top in {"cmd", "pkg"}:
        return ext == ".go"
    if top == "internal":
        return (
            ext == ".go"
            or parent in {"internal/app/wizardweb", "internal/control/web", "internal/access/web"}
            and (ext in {".css", ".js"} or path.name == "browser.py")
            or parent in {"internal/app/testdata", "internal/control/testdata", "internal/lureproto/testdata"}
            and ext == ".py"
            or parent in {"internal/lureproto/testdata/clientcheck", "internal/localproto/testdata/clientcheck"} and path.name in {"go.mod", "go.sum"}
        )
    if top == "scripts":
        return ext in {".py", ".ps1", ".cjs", ".sh"} or name in {
            "scripts/preview-manual.html", "scripts/preview-validation.html", "scripts/capability-review.html",
            "scripts/schema-15.commit",
        }
    if top == "deploy":
        return ext in {".admin", ".conf", ".go", ".md", ".nft", ".py", ".service", ".sh", ".timer", ".yaml"} or name in {
            "deploy/firecracker/guest/etc/fstab", "deploy/firecracker/guest/etc/hostname",
            "deploy/firecracker/guest/etc/hosts", "deploy/firecracker/guest/etc/nginx/sites-available/orchard",
        }
    if top == "third_party":
        return path.name in {
            "README.md", "LICENSE", "LICENSE-3RD-PARTY.md", "LICENSE-GO", "LICENSE-LOGO",
            "LICENSE-MMAP-GO", "LICENSE-SQLITE", "LICENSE-SQLITE_VEC", "NOTICE", "NOTICE.txt", "PATENTS",
        }
    if top == ".github":
        return ext in {".md", ".py", ".yaml", ".yml"} or name in {
            ".github/CODEOWNERS", ".github/assets/cover.jpg",
        }
    return False


class PackageError(Exception):
    """A source or output does not satisfy the release inventory policy."""


class WebAssets(HTMLParser):
    """Check the direct script and stylesheet references in the bytes we ship."""

    def __init__(self, page: str):
        super().__init__()
        self.page = page
        self.files = set()

    def handle_starttag(self, tag, attrs):
        values = dict(attrs)
        if tag == "script" and "src" in values:
            url, extension = values["src"], ".js"
        elif tag == "link" and "stylesheet" in (values.get("rel") or "").lower().split():
            url, extension = values.get("href"), ".css"
        else:
            return
        prefix = WEB_PAGES[self.page]
        if not prefix or not url or not url.startswith(prefix):
            raise PackageError(f"Expected a self-contained release page: {self.page}")
        filename = url[len(prefix):]
        if not re.fullmatch(r"[a-zA-Z0-9_-]+" + re.escape(extension), filename):
            raise PackageError(f"Invalid script or stylesheet location in {self.page}")
        self.files.add((PurePosixPath(self.page).parent / filename).as_posix())


def git(root: Path, *arguments: str) -> bytes:
    executable = shutil.which("git")
    if executable is None:
        raise PackageError("Git is required to determine the tracked release inventory")
    result = subprocess.run(  # noqa: S603 - resolved Git executable and fixed local inventory commands.
        [executable, "-C", str(root), *arguments],
        capture_output=True,
        check=False,
        timeout=30,
    )
    if result.returncode:
        raise PackageError("Cannot read the Git release inventory")
    return result.stdout


def sensitive_path(path: PurePosixPath) -> bool:
    for part in path.parts:
        name = part.lower()
        if (
            name in {"secrets", "certs", "node-certs", "__pycache__", "service-accounts",
                     "control-backup-rehearsal.json"}
            or name == ".env" or name.startswith(".env.")
            or name.startswith("sahara-update.history")
            or re.match(r"^(candidate|release)-[0-9]", name)
            or re.match(r"^change-[0-9]{4}\.json", name)
            or name.endswith((".env", ".key", ".pem", ".p12", ".pfx", ".pyc", ".token"))
            or name.endswith((".tar.age", ".db-journal", ".sqlite-journal", ".sqlite3-journal"))
            or (name.startswith("part-") and name.endswith(".ndjson"))
            or any(marker in name for marker in (
                ".env.", ".key.", ".pem.", ".token.", ".oidc.json", ".directory.json", ".mail.json", ".subject", ".mmdb",
                ".fleet.json", ".fleet.age", ".handoff.json", ".status.json", ".sites.json", ".indicators.json",
                ".access.json", ".self-test.json", ".agent.age", ".ai-journal.age",
                ".pilot.key", ".pilot.pub", ".pilot.json", ".pilot.ndjson",
                ".baseline.key", ".baseline.pub", ".baseline.json",
                ".support.html", ".qkey", ".quarantine.json", ".quarantine.html",
                ".sites-history.json", ".sites-history.key",
                ".case-compare.json", ".case-compare.html", ".behavior.json", ".behavior.html",
                ".sample.", "quarantine.db",
            ))
            or name.endswith(".sample")
            or any(name.endswith(suffix) for suffix in (".db", ".db-wal", ".db-shm"))
            or name.endswith((".sqlite", ".sqlite-wal", ".sqlite-shm"))
            or name.endswith((".sqlite3", ".sqlite3-wal", ".sqlite3-shm"))
        ):
            return True
    return False


def regular_source(root: Path, name: str) -> Path:
    path = root
    parts = PurePosixPath(name).parts
    for index, part in enumerate(parts):
        path = path / part
        try:
            info = path.lstat()
        except OSError as exc:
            raise PackageError(f"Tracked release source is missing: {name}") from exc
        reparse = getattr(info, "st_file_attributes", 0) & getattr(
            stat, "FILE_ATTRIBUTE_REPARSE_POINT", 0
        )
        if stat.S_ISLNK(info.st_mode) or reparse:
            raise PackageError(f"Linked release source is not allowed: {name}")
        if index < len(parts) - 1:
            if not stat.S_ISDIR(info.st_mode):
                raise PackageError(f"Invalid release source directory: {name}")
        elif not stat.S_ISREG(info.st_mode) or info.st_nlink != 1:
            raise PackageError(f"Release source must be a regular unlinked file: {name}")
    return path


def source_inventory(root: Path) -> list[tuple[str, int]]:
    top = Path(os.fsdecode(git(root, "rev-parse", "--show-toplevel")).strip()).resolve()
    if top != root:
        raise PackageError("Run packaging from the release repository root")
    entries = git(root, "ls-files", "--stage", "-z", "--", *ROOT_FILES, *SOURCE_DIRS,
                  "eval/study", "eval/recovery", *GO_TEST_FIXTURES, *sorted(ACCEPTANCE_FILES))
    files = {}
    portable_names = set()
    portable_directories = {}
    for entry in entries.split(b"\0"):
        if not entry:
            continue
        metadata, separator, raw_name = entry.partition(b"\t")
        if not separator:
            raise PackageError("Invalid Git release inventory")
        mode, _, stage = metadata.decode("ascii").split()
        name = os.fsdecode(raw_name)
        path = PurePosixPath(name)
        if (path.parts and path.parts[0] == "eval" and not study_source(path)
                and name not in GO_TEST_FIXTURES and name not in ACCEPTANCE_FILES):
            continue
        if (
            not path.parts or path.is_absolute() or ".." in path.parts or path.as_posix() != name
            or not portable_name(name) or name.casefold() in portable_names
            or not (name in ROOT_FILES or name in ACCEPTANCE_FILES or path.parts[0] in SOURCE_DIRS or path.parts[0] == "eval")
        ):
            raise PackageError("Invalid release source path")
        if PurePosixPath(name.casefold()).is_relative_to("docs/evidence"):
            continue
        if stage != "0" or mode not in {"100644", "100755"}:
            raise PackageError(f"Unmerged or linked release source is not allowed: {name}")
        if sensitive_path(path):
            raise PackageError(f"Unexpected sensitive or generated release source: {name}")
        regular_source(root, name)
        if not reviewed_source(path):
            raise PackageError("Unreviewed release input. Keep reports and runtime data outside the source tree")
        if not register_portable_path(name, portable_names, portable_directories):
            raise PackageError("Invalid release source path")
        files[name] = int(mode, 8) & 0o777
    if not REQUIRED_ROOT_FILES <= files.keys():
        missing = ", ".join(sorted(REQUIRED_ROOT_FILES - files.keys()))
        raise PackageError(f"Required release source files are missing from Git: {missing}")
    return sorted(files.items())


def package(root: Path, output: Path, *, release: bool = False) -> dict:
    root = root.resolve(strict=True)
    files = source_inventory(root)
    if release and (missing := REQUIRED_RELEASE_FILES - dict(files).keys()):
        raise PackageError("Missing release documentation, samples or fixtures: " + ", ".join(sorted(missing)))
    manifest_path = output.with_suffix(output.suffix + ".json")
    if (
        output.exists() or output.is_symlink()
        or manifest_path.exists() or manifest_path.is_symlink()
    ):
        raise PackageError("Archive and manifest destinations must both be new files")
    output.parent.mkdir(parents=True, exist_ok=True)
    archive_created = manifest_created = False
    hashes = {}
    web_assets = set(DIRECT_WEB_ASSETS)
    try:
        with output.open("xb") as destination:
            archive_created = True
            with (
                gzip.GzipFile(filename="", mode="wb", fileobj=destination, mtime=0) as compressed,
                tarfile.open(fileobj=compressed, mode="w", format=tarfile.PAX_FORMAT) as archive,
            ):
                for name, mode in files:
                    source = regular_source(root, name)
                    with source.open("rb") as stream:
                        info = os.fstat(stream.fileno())
                        if not stat.S_ISREG(info.st_mode) or info.st_nlink != 1:
                            raise PackageError(f"Release source changed while reading: {name}")
                        content = stream.read()
                        current = regular_source(root, name).stat()
                        if not os.path.samestat(info, current):
                            raise PackageError(f"Release source changed while reading: {name}")
                    member = tarfile.TarInfo(name)
                    member.size = len(content)
                    member.mode = mode
                    archive.addfile(member, io.BytesIO(content))
                    hashes[name] = hashlib.sha256(content).hexdigest()
                    if release and name in WEB_PAGES:
                        page = WebAssets(name)
                        page.feed(content.decode("utf-8"))
                        page.close()
                        web_assets.update(page.files)
                if release:
                    # A wildcard go:embed can still compile with a missing UI file.
                    embedded = {n for n in hashes if n.startswith("internal/") and n.endswith((".js", ".css"))}
                    if web_assets != embedded:
                        raise PackageError("Missing or unreferenced release scripts or stylesheets")
                    # The signed updater accepts exactly twelve top-level assets.
                    # Keep per-source hashes inside the source asset it authenticates.
                    checksums = "".join(f"{digest}  {name}\n" for name, digest in hashes.items()).encode()
                    member = tarfile.TarInfo(SOURCE_CHECKSUMS)
                    member.size = len(checksums)
                    member.mode = 0o644
                    archive.addfile(member, io.BytesIO(checksums))
        manifest = {
            "archive_sha256": hashlib.sha256(output.read_bytes()).hexdigest(),
            "files": hashes,
        }
        if not release:
            with manifest_path.open("x", encoding="utf-8", newline="\n") as stream:
                manifest_created = True
                stream.write(json.dumps(manifest, indent=2) + "\n")
        return {
            "files": len(files), "bytes": output.stat().st_size,
            "sha256": manifest["archive_sha256"],
        }
    except Exception:
        if manifest_created:
            manifest_path.unlink(missing_ok=True)
        if archive_created:
            output.unlink(missing_ok=True)
        raise


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--release", action="store_true",
                        help="require release materials and embed a file inventory instead of a JSON sidecar")
    args = parser.parse_args()
    try:
        result = package(Path(__file__).resolve().parents[1], args.output, release=args.release)
    except (PackageError, OSError, subprocess.TimeoutExpired) as exc:
        raise SystemExit(str(exc)) from exc
    print(json.dumps(result))


if __name__ == "__main__":
    main()
