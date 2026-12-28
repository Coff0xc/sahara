"""Exercise the Go release against retained Python 1.2 contracts and data."""

import asyncio
import json
import os
import shutil
import socket
import sqlite3
import subprocess
import sys
import time
from contextlib import closing, contextmanager
from pathlib import Path
from uuid import uuid4

import asyncssh
import httpx
import pytest
from fastapi.testclient import TestClient

from sahara.control import create_control
from sahara.delivery import Outbox
from sahara.evidence import TerminalCapture, capture, verify_report
from sahara.models import Observation
from sahara.store import Store

ROOT = Path(__file__).resolve().parents[1]
GO_INTEGRATION_SCHEMA = 23


@pytest.fixture(autouse=True)
def private_sqlite_files():
    """Python SQLite inherits the caller's umask. Do not change existing files."""
    if os.name == "nt":
        yield
        return
    previous = os.umask(0o077)
    try:
        yield
    finally:
        os.umask(previous)


@pytest.fixture(scope="module")
def go_binary(tmp_path_factory):
    target = tmp_path_factory.mktemp("go-release") / (
        "sahara.exe" if os.name == "nt" else "sahara"
    )
    subprocess.run(  # noqa: S603 - repository-owned build target.
        [shutil.which("go"), "build", "-o", str(target), "./cmd/sahara"],
        cwd=ROOT,
        check=True,
        capture_output=True,
        timeout=120,
    )
    return target


def environment(settings, **changes):
    values = {key: value for key, value in os.environ.items() if not key.startswith("TRAP_")}
    # Children run in fresh empty directories. Prefer this repository's
    # retained Python version even if a different package is installed.
    python_path = (str(ROOT / "src"), values.get("PYTHONPATH", ""))
    values.update(
        PYTHONPATH=os.pathsep.join(filter(None, python_path)),
        TRAP_STATE_DIR=str(settings.state_dir),
        TRAP_ADMIN_TOKEN=settings.admin_token.get_secret_value(),
        TRAP_SENSOR_TOKEN=settings.sensor_token.get_secret_value(),
        TRAP_PRIVACY_KEY=settings.privacy_key.get_secret_value(),
        TRAP_AUDIT_KEY=settings.audit_key.get_secret_value(),
        TRAP_MINIMUM_DISK_MB="0",
    )
    values.update(changes)
    return values


def free_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def run(binary, directory, env, *args, check=True):
    return subprocess.run(  # noqa: S603 - repository binary and generated fixtures.
        [str(binary), *args],
        cwd=directory,
        env=env,
        check=check,
        capture_output=True,
        encoding="utf-8",
        timeout=30,
    )


def rejected(binary, directory, env, reason, *args):
    result = run(binary, directory, env, *args, check=False)
    if result.returncode != 1 or reason not in result.stderr:
        pytest.fail(f"expected controlled rejection during {args[0]}")


@contextmanager
def checkpoint(path):
    """No writer or committed sidecars are allowed for this fixture comparison."""
    wal = path.with_name(path.name + "-wal")
    assert not wal.exists() or wal.stat().st_size == 0
    assert not path.with_name(path.name + "-journal").exists()
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro&immutable=1", uri=True)) as db:
        assert db.execute("PRAGMA integrity_check").fetchall() == [("ok",)]
        assert not db.execute("PRAGMA foreign_key_check").fetchall()
        yield db


def compare_python_rows(source, restored):
    # Query only the twelve tables in the retained schema 2 code. Some have
    # additional columns after migration. Never log row values or key material.
    with checkpoint(source) as old, checkpoint(restored) as new:
        new.row_factory = sqlite3.Row
        for query in (
            "SELECT * FROM sessions ORDER BY id",
            "SELECT * FROM events ORDER BY id",
            "SELECT * FROM requests ORDER BY event_id",
            "SELECT * FROM policy ORDER BY id",
            "SELECT * FROM audit ORDER BY id",
            "SELECT * FROM budget ORDER BY day, session_id",
            "SELECT * FROM sensors ORDER BY id",
            "SELECT * FROM nodes ORDER BY id",
            "SELECT * FROM node_policies ORDER BY node_id",
            "SELECT * FROM event_evidence ORDER BY event_id",
            "SELECT * FROM alerts ORDER BY id",
            "SELECT * FROM containment ORDER BY session_id",
        ):
            rows = old.execute(query)
            fields = [column[0] for column in rows.description]
            migrated = [tuple(row[field] for field in fields) for row in new.execute(query)]
            if rows.fetchall() != migrated:
                pytest.fail(f"legacy data changed in {query.split()[3]}")


def verify_migrated_report(settings, expected, received):
    assert received.status_code == 200
    report = received.json()
    assert verify_report(settings.audit_key.get_secret_value().encode(), report)
    original = expected["payload"]["events"][0]
    item = report["payload"]["events"][0]
    for field in ("id", "seq", "node_id", "target", "method", "state", "score"):
        if original[field] != item[field]:
            pytest.fail("legacy event mismatch")
    for field in ("event_id", "sensor_id", "protocol", "input_sha256"):
        if original["observation"][field] != item["observation"][field]:
            pytest.fail("legacy evidence mismatch")


def verify_isolated_failure(binary, directory, env, migration, stream):
    # The audit chain can still verify if an encrypted observation is
    # damaged. Exercise this gate on a disposable second restore only.
    rehearsal = directory / "damaged-rehearsal"
    database = rehearsal / "control.db"
    isolated = env | {"TRAP_STATE_DIR": str(rehearsal)}
    run(binary, directory, isolated, "restore", "--state-dir", str(rehearsal), str(migration))
    with closing(sqlite3.connect(database)) as db:
        assert db.execute("SELECT uuid FROM siem_stream").fetchone()[0] != stream
        assert db.execute("UPDATE event_evidence SET sealed='damaged'").rowcount == 1
        db.commit()
    run(binary, directory, isolated, "verify-audit")
    rejected(
        binary, directory, isolated, "restored encrypted evidence did not verify",
        "control-recovery-verify", "--database", str(database),
    )


@contextmanager
def service(binary, directory, env, role, port):
    process = subprocess.Popen(  # noqa: S603 - isolated loopback service.
        [str(binary), "serve", role, "--host", "127.0.0.1", "--port", str(port)],
        cwd=directory,
        env=env,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    try:
        with httpx.Client(trust_env=False, timeout=1) as client:
            deadline = time.monotonic() + 20
            while time.monotonic() < deadline:
                if process.poll() is not None:
                    raise AssertionError(f"{role} exited with {process.returncode}")
                try:
                    if role == "terminal":
                        with socket.create_connection(("127.0.0.1", port), timeout=1) as conn:
                            if conn.recv(256).startswith(b"SSH-2.0-"):
                                break
                    elif client.get(f"http://127.0.0.1:{port}/readyz").status_code == 200:
                        break
                except (httpx.HTTPError, OSError):
                    pass
                time.sleep(0.1)
            else:
                raise AssertionError(f"{role} did not become ready")
        yield
    finally:
        process.terminate()
        try:
            process.wait(timeout=15)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=5)


def enroll(client, headers, node_id="migrate-node"):
    response = client.post(
        "/api/v1/nodes",
        headers=headers,
        json={
            "id": node_id,
            "label": "Migration fixture",
            "control_url": "https://hub.example.test",
        },
    )
    assert response.status_code == 201
    return dict(
        line.split("=", 1)
        for line in response.json()["deployment_env"].splitlines()
        if line and not line.startswith("#")
    )


def observation(env, transport="http", terminal=None):
    event = Observation(
        event_id=uuid4(),
        sensor_id=env["TRAP_NODE_ID"] + "-" + transport,
        session_key="a" * 64,
        peer_ref="b" * 24,
        transport=transport,
        target="config" if transport == "http" else "pwd",
        method="GET" if transport == "http" else "SSH",
        respond=transport == "http",
    )
    event.evidence = capture(
        env["TRAP_EVIDENCE_KEY"],
        "192.0.2.51",
        transport,
        "synthetic migration",
        "pwd",
        event.event_id,
        event.sensor_id,
        terminal=terminal,
    )
    return event


def test_python_schema2_data_credentials_evidence_audit_and_rollback(
    go_binary,
    settings,
    tmp_path,
):
    source = tmp_path / "python-v2"
    settings = settings.model_copy(update={"state_dir": source})
    env = environment(settings)
    backup = tmp_path / "backup" / "before-go.db"
    migration = tmp_path / "migration" / "python.db"
    target = tmp_path / "new center"
    for directory in (source, backup.parent, migration.parent):
        run(go_binary, tmp_path, env, "private-dir", "create", "--dir", str(directory))
    headers = {"Authorization": "Bearer " + settings.admin_token.get_secret_value()}
    with TestClient(create_control(settings)) as old:
        node = enroll(old, headers)
        auth = {"Authorization": "Bearer " + node["TRAP_SENSOR_TOKEN"]}
        original = observation(node)
        reply = old.post(
            "/internal/v1/interact", headers=auth, json=original.model_dump(mode="json")
        )
        assert reply.status_code == 200
        session_id = reply.json()["session_id"]
        old_report = old.post(f"/api/v1/sessions/{session_id}/report", headers=headers).json()
        old.app.state.store.backup(backup)
        old_overview = old.get("/api/v1/overview", headers=headers).json()
    # Preserve the native rollback snapshot. Use the original CLI to take
    # the final, stopped checkpoint in a separate private directory.
    rollback_bytes = backup.read_bytes()
    run(sys.executable, tmp_path, env, "-m", "sahara", "verify-audit")
    run(sys.executable, tmp_path, env, "-m", "sahara", "backup", str(migration))
    migration_bytes = migration.read_bytes()
    report_path = tmp_path / "python-report.json"
    report_path.write_text(json.dumps(old_report), encoding="utf-8")
    metadata = json.loads(run(go_binary, tmp_path, env, "version", "--json").stdout)
    assert metadata["control_schema"] == GO_INTEGRATION_SCHEMA
    run(go_binary, tmp_path, env, "verify-report", str(report_path))
    original_db = source / "control.db"
    baseline = original_db.read_bytes()
    with checkpoint(original_db) as db:
        assert db.execute("PRAGMA user_version").fetchone()[0] == 2
        audit_count = db.execute("SELECT COUNT(*) FROM audit").fetchone()[0]
        assert audit_count > 0
    compare_python_rows(original_db, backup)
    compare_python_rows(original_db, migration)

    def preserved():
        for path, expected in (
            (original_db, baseline),
            (backup, rollback_bytes),
            (migration, migration_bytes),
        ):
            if path.read_bytes() != expected:
                pytest.fail("schema 2 source or native snapshot was modified")
            with checkpoint(path) as db:
                assert db.execute("PRAGMA user_version").fetchone()[0] == 2

    run(go_binary, tmp_path, env, "verify-audit")
    preserved()
    rejected(
        go_binary, tmp_path, env, "control schema is incompatible",
        "serve", "control", "--host", "127.0.0.1", "--port", str(free_port()),
    )
    preserved()

    failed = tmp_path / "wrong-key"
    rejected(
        go_binary, tmp_path, env | {"TRAP_AUDIT_KEY": "e" * 48},
        "restored audit chain does not verify",
        "restore", "--state-dir", str(failed), str(migration),
    )
    assert not (failed / "control.db").exists()
    preserved()
    # Only restore may migrate this copy. Use a different directory from
    # both the original center and the failed restore, then check offline.
    env = environment(settings, TRAP_STATE_DIR=str(target))
    run(go_binary, tmp_path, env, "private-dir", "create", "--dir", str(target))
    run(go_binary, tmp_path, env, "restore", "--state-dir", str(target), str(migration))
    database = target / "control.db"
    compare_python_rows(original_db, database)
    with checkpoint(database) as db:
        assert db.execute("PRAGMA user_version").fetchone()[0] == GO_INTEGRATION_SCHEMA
        stream = db.execute("SELECT uuid FROM siem_stream").fetchone()[0]
        assert stream
        assert db.execute("SELECT kind,source_id FROM siem_offsets").fetchall() == [
            ("interaction", str(original.event_id))
        ]
    rejected(
        go_binary, tmp_path, env, "restore destination must be empty",
        "restore", "--state-dir", str(target), str(migration),
    )
    compare_python_rows(original_db, database)
    recovery_command = ("control-recovery-verify", "--database", str(database))
    verified = json.loads(run(go_binary, tmp_path, env, *recovery_command).stdout)
    run(go_binary, tmp_path, env, "verify-audit", "--state-dir", str(target))
    run(go_binary, tmp_path, env, "verify-report", "--state-dir", str(target), str(report_path))
    assert verified["schema"] == GO_INTEGRATION_SCHEMA
    assert verified["audit_key_exercised"] is True
    assert verified["audit_entries"] == audit_count
    assert verified["retained_events"] == verified["encrypted_evidence"] == 1
    verify_isolated_failure(go_binary, tmp_path, env, migration, stream)
    preserved()
    port = free_port()
    with (
        service(go_binary, tmp_path, env, "control", port),
        httpx.Client(
            base_url=f"http://127.0.0.1:{port}",
            trust_env=False,
            timeout=10,
        ) as current,
    ):
        with closing(sqlite3.connect(database.as_uri() + "?mode=ro", uri=True)) as db:
            assert db.execute("PRAGMA user_version").fetchone()[0] == metadata["control_schema"]
            tables = {
                row[0] for row in db.execute("SELECT name FROM sqlite_schema WHERE type='table'")
            }
            assert {
                "workflow_handoff_revocations",
                "investigation_cases",
                "investigation_case_reviews",
                "investigation_case_advisories",
                "investigation_case_advisory_events",
                "investigation_case_advisory_evidence",
                "investigation_case_advisory_reviews",
                "investigation_case_assignments",
                "investigation_case_assignment_history",
                "evidence_access_requests",
            } <= tables
        run(go_binary, tmp_path, env, "verify-audit")
        assert current.get("/internal/v1/policy", headers=auth).status_code == 200
        overview = current.get("/api/v1/overview", headers=headers).json()
        expected_new = {
            name: 0 for name in (
                "restore_offered", "restore_selected", "restore_previewed",
                "restore_write_attempt", "restore_mismatch", "job_offered",
                "job_listed", "job_revised", "job_changed", "job_stable",
                "job_miss", "job_retry", "job_stale", "job_matched", "job_denied",
                "handoff_ssh_offered", "handoff_ssh_joined", "handoff_mcp_offered",
                "handoff_mcp_joined", "handoff_review_complete",
            )
        }
        assert set(old_overview["counters"]) == {
            "sessions", "interactions", "suspected", "planted",
            "credential_uses", "alerts_open", "active",
        }
        assert overview["counters"] == old_overview["counters"] | expected_new
        assert overview["build"] == {
            "version": "2.14.0-dev",
            "database_schema": GO_INTEGRATION_SCHEMA,
        }
        for field in ("states", "protocols", "timeline", "sensors"):
            assert overview[field] == old_overview[field]
        verify_migrated_report(
            settings,
            old_report,
            current.post(f"/api/v1/sessions/{session_id}/report", headers=headers),
        )
        replay = current.post(
            "/internal/v1/interact", headers=auth, json=original.model_dump(mode="json")
        )
        assert replay.status_code == 200
        assert replay.json() == reply.json()
        record = TerminalCapture(
            channel_id="c" * 32,
            offset_ms=1,
            duration_ms=1,
            cwd="/root",
            stdin="pwd",
            stdout="/root\n",
            stderr="",
            exit_status=0,
        )
        second = observation(node, "ssh", record)
        received = current.post(
            "/internal/v1/interact", headers=auth, json=second.model_dump(mode="json")
        )
        assert received.status_code == 200
        ssh_id = received.json()["session_id"]
        report = current.post(f"/api/v1/sessions/{ssh_id}/report", headers=headers).json()
        assert verify_report(settings.audit_key.get_secret_value().encode(), report)
        assert report["payload"]["events"][0]["observation"]["terminal"]["stdin"] == "pwd"
        assert current.get("/api/v1/audit", headers=headers).json()["valid"]
        report_path.write_text(json.dumps(report), encoding="utf-8")
        run(go_binary, tmp_path, env, "verify-report", str(report_path))
        assert (
            current.post(
                "/api/v1/nodes/migrate-node/credentials",
                headers=headers,
                json={"expected_version": 1},
            ).status_code
            == 200
        )
        assert current.get("/internal/v1/policy", headers=auth).status_code == 401
    preserved()
    checked = json.loads(run(go_binary, tmp_path, env, *recovery_command).stdout)
    assert checked["retained_events"] == checked["encrypted_evidence"] == 2
    assert checked["audit_entries"] > audit_count
    with pytest.raises(RuntimeError, match="Unsupported database schema"):
        Store(database, settings.audit_key.get_secret_value()).initialize()
    # Python receives the preserved native snapshot, never the new center.
    rollback = tmp_path / "rollback"
    rolled = settings.model_copy(update={"state_dir": rollback})
    old_env = environment(rolled)
    run(go_binary, tmp_path, old_env, "private-dir", "create", "--dir", str(rollback))
    run(sys.executable, tmp_path, old_env, "-m", "sahara", "restore", str(backup))
    run(sys.executable, tmp_path, old_env, "-m", "sahara", "verify-audit")
    compare_python_rows(original_db, rollback / "control.db")
    with TestClient(create_control(rolled)) as old:
        assert old.get("/internal/v1/policy", headers=auth).status_code == 200
        assert old.get("/api/v1/audit", headers=headers).json()["valid"]
        verify_migrated_report(
            settings,
            old_report,
            old.post(f"/api/v1/sessions/{session_id}/report", headers=headers),
        )
        assert old.get(f"/api/v1/sessions/{ssh_id}", headers=headers).status_code == 404
    preserved()


def test_go_terminal_delivers_python_outbox_to_python_center(
    go_binary,
    settings,
    tmp_path,
):
    headers = {"Authorization": "Bearer " + settings.admin_token.get_secret_value()}
    with TestClient(create_control(settings)) as old:
        node = enroll(old, headers)
        auth = {"Authorization": "Bearer " + node["TRAP_SENSOR_TOKEN"]}
        center_port, terminal_port = free_port(), free_port()
        center_env = environment(settings)
        center = subprocess.Popen(  # noqa: S603 - retained Python compatibility oracle.
            [
                str(Path(os.sys.executable)),
                "-m",
                "sahara",
                "serve",
                "control",
                "--host",
                "127.0.0.1",
                "--port",
                str(center_port),
            ],
            cwd=tmp_path,
            env=center_env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
        )
        try:
            with httpx.Client(trust_env=False, timeout=1) as client:
                for _ in range(100):
                    try:
                        if client.get(f"http://127.0.0.1:{center_port}/healthz").status_code == 200:
                            break
                    except httpx.HTTPError:
                        pass
                    time.sleep(0.1)
                else:
                    pytest.fail("Python center did not start")
                state = tmp_path / "terminal"
                state.mkdir()
                queue = Outbox(state / "terminal-outbox.db", 100)
                queue.initialize()
                queued = observation(node, "ssh")
                queue.put(queued)
                node_env = environment(
                    settings,
                    **{
                        **{key: value for key, value in node.items() if key.startswith("TRAP_")},
                        "TRAP_STATE_DIR": str(state),
                        "TRAP_SENSOR_ID": "migrate-node-ssh",
                        "TRAP_CONTROL_URL": f"http://127.0.0.1:{center_port}",
                        "TRAP_SSH_LIFECYCLE": "false",
                    },
                )
                with service(go_binary, tmp_path, node_env, "terminal", terminal_port):
                    time.sleep(0.3)

                    async def visit():
                        async with asyncssh.connect(
                            "127.0.0.1",
                            terminal_port,
                            username="root",
                            password="synthetic-password",
                            known_hosts=None,
                            connect_timeout=5,
                        ) as connection:
                            assert (await connection.run("pwd", timeout=5)).exit_status == 0

                    asyncio.run(visit())
                    sessions = client.get(
                        f"http://127.0.0.1:{center_port}/api/v1/sessions", headers=headers
                    ).json()["items"]
                    assert sum(item["steps"] for item in sessions) >= 3
                    assert queue.pending() == 0
                    for session in sessions:
                        report = client.post(
                            f"http://127.0.0.1:{center_port}/api/v1/sessions/{session['id']}/report",
                            headers=headers,
                        ).json()
                        assert verify_report(settings.audit_key.get_secret_value().encode(), report)
                assert (
                    client.get(
                        f"http://127.0.0.1:{center_port}/internal/v1/policy", headers=auth
                    ).status_code
                    == 200
                )
        finally:
            center.terminate()
            try:
                center.wait(timeout=10)
            except subprocess.TimeoutExpired:
                center.kill()
                center.wait(timeout=5)
