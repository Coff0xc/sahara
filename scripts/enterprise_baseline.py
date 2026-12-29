"""Two isolated development builds. No release signing, uploading or installation."""
from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import runpy
import subprocess

ROOT = Path(__file__).resolve().parents[1]
CAPTURE = runpy.run_path(str(ROOT / "scripts/preview_source.py"))
BUILD = runpy.run_path(str(ROOT / "scripts/build-release.py"))
TARGETS = [("sahara", *target) for target in BUILD["TARGETS"]]
HELPERS = [(name, "linux", "amd64") for name in BUILD["HELPERS"]]
LOCKS = ("go.mod", "go.sum", "uv.lock", "requirements.lock", "cowrie-requirements.lock")
sha = BUILD["sha256"]
FORMAT = "sahara-development-comparison-v1"


def names(targets):
    return {f"{name}-{system}-{arch}" + (".exe" if system == "windows" else "")
            for name, system, arch in targets}


def write(path, value):
    with path.open("x", encoding="utf-8", newline="\n") as out:
        json.dump(value, out, ensure_ascii=False, indent=2, sort_keys=True)
        out.write("\n")


def version(*command):
    return subprocess.check_output(command, cwd=ROOT, text=True).strip()


def inventory(root, included):
    def files(*args):
        raw = CAPTURE["SOURCE"]["git"](root, *args, "-z")
        return set(map(os.fsdecode, raw.rstrip(b"\0").split(b"\0"))) if raw else set()

    tracked = files("ls-files", "--cached")
    modified = files("diff", "--name-only", "HEAD")
    new = files("ls-files", "--others", "--exclude-standard")
    ignored = files("ls-files", "--others", "--ignored", "--exclude-standard", "--directory")
    absent = included - (tracked | new)
    missing_go = {p for p in tracked | new if p.endswith(".go")} - included
    if absent or missing_go:
        raise ValueError(f"unaccounted source files: {sorted(absent | missing_go)}")
    items = []
    for path in sorted(tracked | new | modified | ignored):
        state = ("ignored" if path in ignored else "modified" if path in modified
                 else "untracked" if path in new else "tracked")
        kind = ("experiment" if path.startswith("eval/") else "include") if path in included else "exclude"
        items.append({"path": path, "state": state, "disposition": kind})
    return items


def check_files(folder, expected, files):
    if not expected or set(expected) != files or {p.name for p in folder.iterdir()} != files:
        raise ValueError(f"missing or unexpected artifacts in {folder.name}")
    for file in sorted(files):
        path = folder / file
        if path.is_symlink() or not path.is_file() or path.stat().st_size == 0 or sha(path) != expected[file]:
            raise ValueError(f"artifact differs: {file}")


def check_source(stage, expected):
    listing = (stage / "SOURCE-SHA256SUMS").read_bytes()
    if hashlib.sha256(listing).hexdigest() != expected["source_sha256"]:
        raise ValueError("source inventory digest mismatch")
    entries = [line.split("  ", 1) for line in listing.decode("ascii").splitlines()]
    paths = {p for _, p in entries}
    source = stage / "source"
    actual = {p.relative_to(source).as_posix() for p in source.rglob("*") if not p.is_dir()}
    if len(entries) != expected["files"] or len(paths) != len(entries) or actual != paths:
        raise ValueError("source member mismatch")
    for digest, path in entries:
        file = source / path
        if not CAPTURE["allowed"](path) or file.resolve() != file or sha(file) != digest:
            raise ValueError(f"source differs: {path}")


def verify(folder):
    report = json.loads((folder / "comparison.json").read_text("utf-8"))
    if report["format"] != FORMAT or report["signed"] is not False or report["release_authorized"] is not False:
        raise ValueError("development proof cannot authorize release")
    if report["builds"]["a"] != report["builds"]["b"]:
        raise ValueError("independent builds disagree")
    for label in ("a", "b"):
        stage = folder / label
        check_source(stage, report["source"])
        check_files(stage / "bin", report["builds"][label], names(TARGETS + HELPERS))
    check_files(folder / "rollback", report["rollback"], names(TARGETS))
    if sha(folder / "inventory.json") != report["inventory_sha256"]:
        raise ValueError("inventory differs")
    return report


def compare(folder, original):
    if folder.is_relative_to(ROOT) or folder == original:
        raise ValueError("use a new private folder outside the repository")
    folder.mkdir(mode=0o700)
    prior = json.loads((original / "capture.json").read_text("utf-8"))
    check_source(original, prior)
    rollback = folder / "rollback"
    rollback.mkdir()
    for name, system, arch in TARGETS:
        BUILD["build_program"](original / "source", rollback, name, system, arch)
    old = {name: sha(rollback / name) for name in names(TARGETS)}
    report = {
        "format": FORMAT, "signed": False, "release_authorized": False,
        "rollback_source": prior, "rollback": old, "builds": {},
        "tools": {"go": version("go", "version"), "node": version("node", "--version"),
                  "python": platform.python_version(), "platform": platform.platform()},
        "lock_sha256": {p: sha(ROOT / p) for p in LOCKS},
        "features": {"one_process_sqlite": "preserved", "scope_check": "offline",
                     "regional_failover": "not_verified", "field_collection": "not_authorized",
                     "automatic_sharing": "not_authorized",
                     "site_inventory":"TRAP_ENTERPRISE_SITE", "zone_policy":"TRAP_ENTERPRISE_ZONES",
                     "scoped_operations":"TRAP_ENTERPRISE_POLICY_FILE",
                     "regional_overview":"TRAP_ENTERPRISE_OVERVIEW_DIR",
                     "placement":"named_review_and_publish", "regional_checks":"offline"},
    }
    for label in ("a", "b"):
        stage = folder / label
        capture = CAPTURE["capture"](ROOT, stage)
        if label == "a":
            report["source"] = capture
            rows = inventory(ROOT, set(CAPTURE["inventory"](ROOT)))
            write(folder / "inventory.json", rows)
            report["inventory_sha256"] = sha(folder / "inventory.json")
            report["states"] = dict(Counter(row["state"] for row in rows))
            report["dispositions"] = dict(Counter(row["disposition"] for row in rows))
            def extract(file, pattern):
                return re.search(pattern, (stage / "source" / file).read_text("utf-8"), re.M)[1]
            report["product"] = extract("internal/control/server.go", r'^const Version = "([^"]+)"')
            report["schema"] = int(extract("internal/store/store.go", r"^const SchemaVersion = (\d+)"))
        elif capture != report["source"]:
            raise ValueError("worktree changed between builds")
        out = stage / "bin"
        out.mkdir()
        for command, system, arch in TARGETS + HELPERS:
            path, _ = BUILD["build_program"](stage / "source", out, command, system, arch)
            print(label, path.name, flush=True)
        report["builds"][label] = {name: sha(out / name) for name in names(TARGETS + HELPERS)}
    if report["lock_sha256"] != {p: sha(ROOT / p) for p in LOCKS}:
        raise ValueError("dependency files changed during build")
    write(folder / "comparison.json", report)
    return verify(folder)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--original", type=Path, help="pre-change preview_source.py capture")
    mode.add_argument("--verify", action="store_true")
    args = parser.parse_args()
    dest = args.folder.resolve()
    result = verify(dest) if args.verify else compare(dest, args.original.resolve(strict=True))
    print(json.dumps(result["source"], sort_keys=True))
