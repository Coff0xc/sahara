"""Shared, standard-library-only helpers for restricted production backups."""
from __future__ import annotations

from collections.abc import Iterable
import hashlib
from contextlib import closing
import json
import os
from pathlib import Path, PurePosixPath
import re
import sqlite3
import stat
import subprocess
import time


class BackupError(Exception):
    """Messages are fixed status codes; never include paths, payloads or secrets."""


# The release builder checks this ceiling against the shipped executable.
MAX_CONTROL_SCHEMA = 23
# Match the new objects in the stock Go schema 23 (case_assignments.go and
# evidence_access.go). This narrow check complements the existing baseline
# inventory. The Go standalone migrator still verifies the complete installed
# layout; never recreate an untrusted database's DDL in the reference.
CONTROL_23_TABLES = (
    "investigation_case_assignments",
    "investigation_case_assignment_history",
    "evidence_access_requests",
)
CONTROL_23_LAYOUT = """
CREATE TABLE IF NOT EXISTS investigation_case_assignments (
 case_id TEXT PRIMARY KEY REFERENCES investigation_cases(id),
 version INTEGER NOT NULL CHECK(version>=1),
 owner TEXT NOT NULL CHECK(length(owner)<=32),
 status TEXT NOT NULL CHECK(status IN ('open','closed')),
 updated_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS case_assignments_owner ON investigation_case_assignments(owner,status);
CREATE TABLE IF NOT EXISTS investigation_case_assignment_history (
 case_id TEXT NOT NULL REFERENCES investigation_case_assignments(case_id),
 version INTEGER NOT NULL CHECK(version>=1),
 operation_id TEXT NOT NULL,
 actor TEXT NOT NULL,
 action TEXT NOT NULL CHECK(action IN ('claim','assign','release','close','reopen')),
 owner TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('open','closed')),
 changed_ms INTEGER NOT NULL,
 PRIMARY KEY(case_id,version),
 UNIQUE(case_id,operation_id)
);
CREATE TABLE IF NOT EXISTS evidence_access_requests(
 id TEXT PRIMARY KEY,
 requester TEXT NOT NULL, session_ref TEXT NOT NULL,
 resource TEXT NOT NULL, object_id TEXT NOT NULL, reason TEXT NOT NULL,
 state TEXT NOT NULL CHECK (state IN ('pending','approved','rejected','revoked')),
 requested INTEGER NOT NULL, expires INTEGER NOT NULL,
 decided INTEGER NOT NULL DEFAULT 0, reviewer TEXT NOT NULL DEFAULT '',
 version INTEGER NOT NULL,
 UNIQUE(session_ref,resource,object_id)
);
CREATE INDEX IF NOT EXISTS evidence_access_expiry ON evidence_access_requests(expires);
"""
# Both queue indexes arrived together during v23. The older cases table
# (cases.go) is needed here only to build the companion index locally.
CONTROL_23_QUEUE_LAYOUT = """
CREATE TABLE IF NOT EXISTS investigation_cases (
 id TEXT PRIMARY KEY, anchor_event TEXT NOT NULL UNIQUE, anchor_session TEXT NOT NULL,
 revision INTEGER NOT NULL CHECK(revision>=1), created_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS case_queue_created ON investigation_cases(created_ms DESC,id);
CREATE INDEX IF NOT EXISTS case_queue_modified ON investigation_case_assignments(updated_ms DESC,case_id);
"""
CORE_SERVICES = frozenset({"sensor", "terminal", "aidecoy", "control"})
OPTIONAL_SERVICES = frozenset({"public-ai"})
DATABASES = {
    "sensor": "outbox.db",
    "terminal": "terminal-outbox.db",
    "public-ai": "outbox.db",
    "aidecoy": "ai-events.db",
    "control": "control.db",
}


def require(condition: bool, code: str) -> None:
    if not condition:
        raise BackupError(code)


def database_services(services: Iterable[str]) -> dict[str, str]:
    """Return DB files for one supported deployment topology only."""
    names = set(services)
    require(names in (CORE_SERVICES, CORE_SERVICES | OPTIONAL_SERVICES),
            "supported_service_topology_required")
    return {service: filename for service, filename in DATABASES.items() if service in names}


def no_symlinks(path: Path) -> Path:
    path = path.absolute()
    for item in (path, *path.parents):
        require(not item.is_symlink(), "symlink_not_allowed")
    return path


def regular(path: Path, maximum: int = 8 << 30) -> os.stat_result:
    info = no_symlinks(path).stat()
    require(stat.S_ISREG(info.st_mode) and 0 <= info.st_size <= maximum, "invalid_source_file")
    require(info.st_nlink == 1, "hardlink_not_allowed")
    return info


def private_dir(path: Path, create: bool = False, root_owned: bool = True) -> Path:
    path = no_symlinks(path)
    if create:
        path.mkdir(mode=0o700, parents=False, exist_ok=False)
    info = path.stat()
    require(stat.S_ISDIR(info.st_mode), "invalid_private_directory")
    if os.name != "nt":
        require(stat.S_IMODE(info.st_mode) == 0o700, "private_directory_mode_required")
        require(not root_owned or info.st_uid == 0, "root_directory_owner_required")
    return path


def fsync_dir(path: Path) -> None:
    if os.name != "nt":
        fd = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(fd)
        finally:
            os.close(fd)


def create_file(path: Path):
    no_symlinks(path.parent)
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0), 0o600)
    return os.fdopen(fd, "wb")


def write_json(path: Path, value: object) -> None:
    with create_file(path) as stream:
        stream.write((json.dumps(value, indent=2, sort_keys=True) + "\n").encode())
        stream.flush()
        os.fsync(stream.fileno())


def digest(path: Path) -> str:
    regular(path)
    value = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b""):
            value.update(chunk)
    return value.hexdigest()


def copy_regular(source: Path, destination: Path, maximum: int = 64 << 20) -> dict:
    before = regular(source, maximum)
    value = hashlib.sha256()
    with source.open("rb") as incoming, create_file(destination) as outgoing:
        opened = os.fstat(incoming.fileno())
        require((opened.st_dev, opened.st_ino) == (before.st_dev, before.st_ino), "source_changed")
        total = 0
        for chunk in iter(lambda: incoming.read(1 << 20), b""):
            total += len(chunk)
            require(total <= maximum, "source_too_large")
            value.update(chunk)
            outgoing.write(chunk)
        outgoing.flush()
        os.fsync(outgoing.fileno())
    after = regular(source, maximum)
    require((before.st_dev, before.st_ino, before.st_size, before.st_mtime_ns) ==
            (after.st_dev, after.st_ino, after.st_size, after.st_mtime_ns), "source_changed")
    require(total == before.st_size, "source_changed")
    return {"bytes": total, "sha256": value.hexdigest(), "original_mode": stat.S_IMODE(before.st_mode)}


def files_in_tree(root: Path, maximum_files: int = 4096, maximum_file_bytes: int = 64 << 20) -> list[Path]:
    no_symlinks(root)
    require(root.is_dir(), "source_directory_missing")
    result = []
    for current, directories, files in os.walk(root, followlinks=False):
        for directory in directories:
            no_symlinks(Path(current) / directory)
        for filename in files:
            path = Path(current) / filename
            regular(path, maximum_file_bytes)
            result.append(path)
            require(len(result) <= maximum_files, "too_many_files")
    return sorted(result)


def copy_tree(source: Path, destination: Path) -> None:
    before = files_in_tree(source)
    destination.mkdir(mode=0o700)
    total = 0
    for path in before:
        target = destination / path.relative_to(source)
        target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        total += copy_regular(path, target)["bytes"]
        require(total <= 256 << 20, "tree_too_large")
    require(before == files_in_tree(source), "source_tree_changed")


def sqlite_ro(path: Path) -> sqlite3.Connection:
    regular(path)
    db = sqlite3.connect(path.absolute().as_uri() + "?mode=ro", uri=True, timeout=5)
    db.execute("PRAGMA trusted_schema=OFF")
    db.execute("PRAGMA query_only=ON")
    return db


def require_control_23_layout(db: sqlite3.Connection) -> None:
    query = """SELECT type,name,tbl_name,coalesce(sql,'') FROM sqlite_schema
               WHERE tbl_name IN (?,?,?) OR name IN ('case_queue_created','case_queue_modified')
               ORDER BY type,name"""
    with closing(sqlite3.connect(":memory:")) as reference:
        reference.executescript(CONTROL_23_LAYOUT)
        # Only pre-queue catalogs can lack both indexes. Either member or
        # any later audit lookup requires the full pair with its exact DDL.
        if db.execute("""SELECT 1 FROM sqlite_schema WHERE name COLLATE NOCASE IN
                         ('case_queue_created','case_queue_modified','audit_scene',
                          'audit_by_action','audit_by_actor','audit_by_time') LIMIT 1""").fetchone():
            reference.executescript(CONTROL_23_QUEUE_LAYOUT)
        # Paired control stores also persist the writer guards from
        # internal/store/replica.go. Construct their expected DDL locally
        # so missing, altered or unexpected triggers still fail validation.
        if db.execute("SELECT EXISTS(SELECT 1 FROM recovery_pair)").fetchone()[0]:
            reference.execute("""CREATE TABLE recovery_pair (
 id INTEGER PRIMARY KEY CHECK(id=1), commit_id TEXT NOT NULL, writing INTEGER NOT NULL DEFAULT 0
)""")
            for table in CONTROL_23_TABLES:
                for action in ("INSERT", "UPDATE", "DELETE"):
                    reference.execute(
                        f"""CREATE TRIGGER "protect_{action}_{table}" BEFORE {action} ON main."{table}"
 WHEN EXISTS(SELECT 1 FROM recovery_pair WHERE writing=0)
 BEGIN SELECT RAISE(ABORT,'protected control writer required'); END"""
                    )
        want = reference.execute(query, CONTROL_23_TABLES).fetchall()
    have = db.execute(query, CONTROL_23_TABLES).fetchall()
    require(have == want, "incomplete_control_schema")


def db_summary(path: Path, service: str) -> dict:
    with closing(sqlite_ro(path)) as db:
        require(db.execute("PRAGMA integrity_check").fetchall() == [("ok",)], "database_integrity_failed")
        version = db.execute("PRAGMA user_version").fetchone()[0]
        tables = {row[0] for row in db.execute("SELECT name FROM sqlite_schema WHERE type='table'")}
        if service == "control":
            require(1 <= version <= MAX_CONTROL_SCHEMA and {"audit", "events", "nodes"} <= tables, "unsupported_control_schema")
            if version >= 8:
                require("node_evidence_key_history" in tables, "missing_evidence_key_history")
            # Earlier development branches reused schema numbers. Check the
            # merged schema's required stores only once that layout is mandatory.
            if version >= 22:
                require({
                    "requests", "event_evidence", "recovery_pair", "siem_stream", "siem_offsets",
                    "credential_links", "workflow_revision", "workflow_handoff_revocations",
                    "investigation_cases", "investigation_case_advisory_reviews",
                } <= tables, "incomplete_control_schema")
            if version >= 23:
                require_control_23_layout(db)
            counts = {name: db.execute("SELECT count(*) FROM " + name).fetchone()[0] for name in ("audit", "events", "nodes")}
        elif service == "aidecoy":
            require({"journal_meta", "journal_events"} <= tables, "unsupported_ai_schema")
            metadata = db.execute("SELECT version,capacity FROM journal_meta WHERE id=1").fetchall()
            require(len(metadata) == 1 and metadata[0][0] == 1, "unsupported_ai_schema")
            counts = {"journal_events": db.execute("SELECT count(*) FROM journal_events").fetchone()[0], "capacity": metadata[0][1]}
            require(0 <= counts["journal_events"] <= counts["capacity"], "invalid_ai_capacity")
        else:
            require(service in ("sensor", "terminal", "public-ai") and "outbox" in tables, "unsupported_outbox_schema")
            counts = {"outbox": db.execute("SELECT count(*) FROM outbox").fetchone()[0]}
        return {"user_version": version, "counts": counts}


def snapshot(source: Path, destination: Path, service: str, timeout: float = 120) -> dict:
    regular(source)
    with create_file(destination):
        pass
    started = time.monotonic()
    def progress(status, remaining, total):
        require(time.monotonic() - started <= timeout, "database_backup_timeout")
    # No immutable flag: committed pages may still reside in the source WAL.
    incoming = sqlite_ro(source)
    outgoing = sqlite3.connect(destination)
    try:
        incoming.backup(outgoing, pages=256, progress=progress, sleep=0.05)
        outgoing.execute("PRAGMA journal_mode=DELETE")
        outgoing.commit()
    finally:
        outgoing.close()
        incoming.close()
    with destination.open("r+b") as stream:
        os.fsync(stream.fileno())
    return db_summary(destination, service)


def command(args: list[str], timeout: float = 120) -> str:
    # Do not inherit application secrets; arguments must never contain values.
    if args[0] == "docker":
        # Ignore persisted remote Docker contexts: this is a local-host tool.
        args = ["docker", "--host", "unix:///var/run/docker.sock", *args[1:]]
    result = subprocess.run(args, capture_output=True, text=True, timeout=timeout,
                            env={"PATH": os.environ.get("PATH", ""), "LC_ALL": "C"})
    require(result.returncode == 0, "subprocess_failed")
    return result.stdout.strip()


def relative_file(root: Path, relative: str) -> Path:
    require(isinstance(relative, str) and "\\" not in relative and "\x00" not in relative, "invalid_manifest_path")
    parsed = PurePosixPath(relative)
    require(not parsed.is_absolute() and parsed.parts and all(x not in ("", ".", "..") for x in parsed.parts), "invalid_manifest_path")
    require(parsed.as_posix() == relative, "invalid_manifest_path")
    path = no_symlinks(root.joinpath(*parsed.parts))
    require(path.is_relative_to(root.absolute()), "invalid_manifest_path")
    return path


def read_manifest(root: Path) -> dict:
    path = root / "manifest.json"
    regular(path, 4 << 20)
    manifest = json.loads(path.read_text(encoding="utf-8"))
    require(manifest.get("format") == 1 and manifest.get("complete") is True, "unsupported_manifest")
    require(isinstance(manifest.get("files"), dict) and len(manifest["files"]) <= 8192, "invalid_manifest_files")
    require(re.fullmatch(r"sha256:[a-f0-9]{64}", manifest.get("image_id", "")) is not None, "invalid_image_id")
    actual = {x.relative_to(root).as_posix() for x in files_in_tree(root, 8193, 8 << 30)} - {"manifest.json"}
    require(actual == set(manifest["files"]), "backup_inventory_mismatch")
    for relative, expected in manifest["files"].items():
        path = relative_file(root, relative)
        require(path.stat().st_size == expected["bytes"] and digest(path) == expected["sha256"], "backup_hash_mismatch")
        if os.name != "nt":
            info = path.stat()
            require(info.st_uid == 0 and stat.S_IMODE(info.st_mode) == 0o600, "backup_file_permissions")
    return manifest
