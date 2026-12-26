"""Verify the operator entry point without stressing a machine in unit tests."""

import hashlib
import json
import os
import runpy
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

RUNNER = Path(__file__).resolve().parents[1] / "eval/capacity/run-acceptance.py"
pytestmark = pytest.mark.skipif(os.name != "posix", reason="Linux acceptance fixture")


def phase(name, rate, workers):
    n = rate * 60
    latency = dict(n=n, p50_ms=20, p95_ms=50, p99_ms=100, p999_ms=550, max_ms=675)
    reads = {
        endpoint: {"latency": dict(n=20, p50_ms=1, p95_ms=2, p99_ms=3), "errors": 0}
        for endpoint in ("metrics", "overview", "workflow")
    }
    reads["metrics"]["checkpoint_peak"] = {
        "primary_wal_frames": 1000,
        "primary_pending_frames": 20,
        "replica_wal_frames": 2000,
        "replica_pending_frames": 50,
        "checkpoint_errors_total": 0,
    }
    return {
        "name": name,
        "offered_per_second": rate,
        "offered": n,
        "confirmed": n,
        "client_queue_full": 0,
        "retryable_rejections": 0,
        "other_failures": 0,
        "client_queue_capacity": workers * 4,
        "client_queue_peak_by_second": [1] * 60,
        "confirmed_per_second": n / 60.025,
        "drain_ms": 25,
        "scheduled_to_ack": {**latency, "p99_ms": 500},
        "scheduled_to_worker": latency.copy(),
        "request_to_ack": latency.copy(),
        "scheduled_to_rejection": dict(n=0, p50_ms=0, p95_ms=0, p99_ms=0, p999_ms=0, max_ms=0),
        "reads": reads,
    }


def fixture_report(workers, binary_sha256):
    expected = {
        "workers": workers,
        "binary_sha256": binary_sha256,
        "scope": "loopback_tls_load_only",
        "seed_sessions": 100000,
        "seed_encrypted_evidence": 100000,
        "phase_seconds": 60,
        "max_burst_p99_ms": 500,
    }
    if workers == 24:
        expected.update(
            scope="loopback_tls_simulated_replica_loss",
            backlog=10000,
            outage_seconds=60,
            max_recovery_time_ms=900000,
        )
    report = {
        **expected,
        "passed": True,
        "measurement_only": False,
        "gomaxprocs": 4,
        "phases": [
            phase(name, eps, workers)
            for name, eps in (("steady", 50), ("burst", 175), ("after_burst", 50))
        ],
    }
    if workers == 24:
        report["recovery"] = {
            "post_replay_replica_verified": True,
            "post_replay_replica_verify_ms": 20000,
            "ready_http_status_during_fault": 503,
            "ingest_http_status_during_fault": 503,
            "metrics_http_status_during_fault": 200,
            "retry_after": "5",
            "lost_acknowledged": 0,
            "lost_durable": 0,
            "duplicate_rows": 0,
            "unexpected_or_mismatched_rows": 0,
            "deliberate_duplicate_replays": 1,
            "in_flight_at_fault": 8,
            "in_flight_confirmed": 0,
            "confirmed_before_recovery": 16501,
            "replayed": 10010,
            "durably_queued": 10010,
            "durably_queued_after_restart": 10010,
            "verified_evidence_before_replay": 116501,
            "verified_evidence_after_replay": 126511,
            "verified_audit_entries": 2,
            "verified_audit_entries_after_replay": 2,
            "outage_before_restore_ms": 60000,
            "restore_started_to_reconciled_ms": 140000,
            "outage_to_reconciled_ms": 200001,
            "restore_and_verify_ms": 26000,
            "reattach_and_ready_ms": 3000,
            "replay_ms": 100000,
            "replay_per_second": 10010 / 100.0005,
        }
    return report, expected


def run_fixture(directory, rc, *, workers=16, mode="valid", login=False, reuse=False):
    binary = directory / "candidate"
    binary.write_bytes(b"synthetic test program")
    executable = directory / "capacity"
    report, _ = fixture_report(workers, hashlib.sha256(binary.read_bytes()).hexdigest())
    if mode == "missing":
        report.pop("recovery")
    elif mode == "exploratory":
        report["measurement_only"] = True
    elif mode == "loss":
        report["phases"][1]["confirmed"] -= 1
    elif mode == "failed":
        report["passed"] = False
    elif mode == "foreign":
        report["binary_sha256"] = "0" * 64
    payload = json.dumps(report)
    if mode == "duplicate":
        payload = '{"passed":false,' + payload[1:]
    if mode == "truncated":
        payload = payload[:-1]
    executable.write_text(
        f"#!{sys.executable}\nimport sys, os, signal\n"
        f"assert sys.argv[sys.argv.index('-production-workers')+1] == '{workers}'\n"
        f"assert ('-production-load-only' in sys.argv) == {workers == 16}\n"
        f"print({payload!r},flush=True)\n"
        f"if {rc}<0: os.kill(os.getpid(),signal.SIGTERM)\n"
        f"sys.exit({rc})\n"
    )
    executable.chmod(0o700)
    out = directory / "run"
    if reuse:
        out.mkdir()
        (out / "report.json").write_text("prior")
    cmd = [
        sys.executable,
        str(RUNNER),
        "--binary",
        str(binary),
        "--capacity",
        str(executable),
        "--output",
        str(out),
    ]
    if workers == 16:
        cmd.append("--compare-16")
    if login:
        # A login shell's failing logout hook must never replace the program's exit status.
        (directory / ".bash_logout").write_text("false\n")
        bash = shutil.which("bash")
        assert bash
        cmd = [bash, "--noprofile", "--login", "-c", 'set -eu; exec "$@"', "check", *cmd]
    result = subprocess.run(  # noqa: S603 - disposable, locally generated child
        cmd, env={**os.environ, "HOME": str(directory)}, timeout=15, capture_output=True
    )
    if reuse:
        assert (out / "report.json").read_text() == "prior"
        assert not (out / "status.json").exists()
        return result.returncode
    status = json.loads((out / "status.json").read_bytes())
    assert status == json.loads(result.stdout)
    assert status["process_returncode"] == rc
    assert status["report_sha256"] == hashlib.sha256((out / "report.json").read_bytes()).hexdigest()
    assert status["exit_code"] == result.returncode
    assert status["passed"] is (result.returncode == 0)
    return result.returncode


@pytest.mark.parametrize("rc", [0, 1, 42, -15])
def test_login_shell_preserves_sixteen_worker_status(tmp_path, rc):
    assert run_fixture(tmp_path, rc, login=True) == (143 if rc < 0 else rc)


@pytest.mark.parametrize(
    "mode", ["duplicate", "truncated", "failed", "foreign", "loss", "missing", "exploratory"]
)
def test_program_success_alone_is_insufficient(tmp_path, mode):
    assert run_fixture(tmp_path, 0, workers=24, mode=mode) == 1


def test_default_baseline_requires_recovery(tmp_path):
    assert run_fixture(tmp_path, 0, workers=24) == 0


def test_never_reuse_results(tmp_path):
    assert run_fixture(tmp_path, 0, reuse=True) == 2


@pytest.mark.parametrize(
    ("path", "invalid"),
    [
        (("gomaxprocs",), 8),
        (("failure",), "succeeded with data loss"),
        (("phases", 1, "reads"), {}),
        (("phases", 1, "reads", "metrics", "checkpoint_peak", "checkpoint_errors_total"), 1),
        (("phases", 1, "reads", "metrics", "checkpoint_peak", "replica_wal_frames"), 0),
        (("phases", 0, "reads", "overview", "errors"), 1),
        (("phases", 2, "reads", "workflow", "latency", "n"), 0),
        (("phases", 1, "scheduled_to_ack", "p99_ms"), 500.001),
        (("phases", 1, "scheduled_to_ack", "p99_ms"), float("nan")),
        (("phases", 1, "scheduled_to_worker", "n"), 10499),
        (("phases", 1, "request_to_ack", "n"), 10500.0),
        (("phases", 1, "scheduled_to_rejection", "n"), 1),
        (("phases", 1, "client_queue_full"), 1),
        (("phases", 1, "client_queue_peak_by_second", 0), 97),
        (("phases", 1, "retryable_rejections"), 1),
        (("phases", 1, "other_failures"), False),
        (("phases", 1, "drain_ms"), float("inf")),
        (("phases", 1, "confirmed_per_second"), 175),
        (("recovery", "lost_acknowledged"), 1),
        (("recovery", "lost_durable"), 1),
        (("recovery", "duplicate_rows"), 1),
        (("recovery", "unexpected_or_mismatched_rows"), 1),
        (("recovery", "outage_to_reconciled_ms"), 900001),
        (("recovery", "outage_before_restore_ms"), 59999),
        (("recovery", "durably_queued_after_restart"), 1),
        (("recovery", "in_flight_confirmed"), 1),
        (("recovery", "replay_per_second"), 90),
        (("recovery", "verified_evidence_before_replay"), 116510),
        (("recovery", "verified_evidence_after_replay"), 0),
        (("recovery", "verified_audit_entries_after_replay"), 1),
        (("recovery", "ready_http_status_during_fault"), 200),
        (("recovery", "post_replay_replica_verified"), 1),
        (("recovery",), []),
    ],
)
def test_inconsistent_child_metrics_fail_even_if_passed(path, invalid):
    matches = runpy.run_path(str(RUNNER))["matches"]
    report, expected = fixture_report(24, "a" * 64)
    assert matches(report, expected)
    obj = report
    for key in path[:-1]:
        obj = obj[key]
    obj[path[-1]] = invalid
    assert not matches(report, expected)


def test_partial_boundary_acks_and_lost_responses_are_valid():
    matches = runpy.run_path(str(RUNNER))["matches"]
    report, expected = fixture_report(24, "a" * 64)
    report["recovery"].update(
        in_flight_confirmed=3,
        confirmed_before_recovery=16504,
        durably_queued=10007,
        durably_queued_after_restart=10007,
        replayed=10007,
        verified_evidence_before_replay=116509,
        replay_per_second=10007 / 100,
    )
    assert matches(report, expected)
