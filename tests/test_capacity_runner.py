"""Verify the operator entry point without stressing a machine in unit tests."""

import hashlib
import importlib
import json
import os
import runpy
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

RUNNER = Path(__file__).resolve().parents[1] / "eval/capacity/run-acceptance.py"
posix_fixture = pytest.mark.skipif(os.name != "posix", reason="requires an executable shebang")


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
            replica_fault_mode="private_acl_check_failed" if os.name == "nt" else "path_renamed",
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


def run_fixture(directory, rc, *, workers=16, mode="valid", login=False, reuse=False, device=None):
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
    if device is not None:
        cmd.extend(["--host-metrics", device])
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
    if device is None:
        assert "host_metrics" not in status and not (out / "host-metrics.jsonl").exists()
    assert status == json.loads(result.stdout)
    assert status["process_returncode"] == rc
    assert status["report_sha256"] == hashlib.sha256((out / "report.json").read_bytes()).hexdigest()
    assert status["exit_code"] == result.returncode
    assert status["passed"] is (result.returncode == 0)
    return result.returncode


@posix_fixture
@pytest.mark.parametrize("rc", [0, 1, 42, -15])
def test_login_shell_preserves_sixteen_worker_status(tmp_path, rc):
    assert run_fixture(tmp_path, rc, login=True) == (143 if rc < 0 else rc)


@pytest.mark.parametrize(
    "mode", ["duplicate", "truncated", "failed", "foreign", "loss", "missing", "exploratory"]
)
@posix_fixture
def test_program_success_alone_is_insufficient(tmp_path, mode):
    assert run_fixture(tmp_path, 0, workers=24, mode=mode) == 1


@posix_fixture
def test_default_baseline_requires_recovery(tmp_path):
    assert run_fixture(tmp_path, 0, workers=24) == 0


@posix_fixture
def test_never_reuse_results(tmp_path):
    assert run_fixture(tmp_path, 0, reuse=True) == 2


@pytest.mark.parametrize("index", [0, 1, 2])
def test_strict_phase_budget_is_validated_from_measurements(index):
    runner = runpy.run_path(str(RUNNER))
    report, expected = fixture_report(24, "a" * 64)
    expected["max_steady_p99_ms"] = 500
    assert not runner["matches"](report, expected)
    report["max_steady_p99_ms"] = 500
    phase = report["phases"][index]
    phase["scheduled_to_ack"]["p99_ms"] = 500
    assert runner["matches"](report, expected)
    phase["scheduled_to_ack"]["p99_ms"] = 500.001
    assert not runner["matches"](report, expected)


@pytest.mark.parametrize("bad_mode", [None, "unverified", ""])
def test_wrong_replica_fault_mode_fails(bad_mode):
    runner = runpy.run_path(str(RUNNER))
    report, expected = fixture_report(24, "a" * 64)
    report["replica_fault_mode"] = bad_mode
    assert not runner["matches"](report, expected)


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


@pytest.fixture
def metrics(monkeypatch, tmp_path):
    monkeypatch.syspath_prepend(str(RUNNER.parent))
    module = importlib.import_module("host_metrics")
    monkeypatch.setattr(module, "PROC", tmp_path / "proc")
    monkeypatch.setattr(module, "CGROUP", tmp_path / "cgroup")
    (module.PROC / "self").mkdir(parents=True)
    (module.PROC / "stat").write_text("cpu 10 20 30 40 50 60 70 80 9 10\ncpu0 1 2 3 4 5 6 7 8\n")
    (module.PROC / "self/cgroup").write_text("0::/service/parent\n")
    (module.CGROUP / "service/parent").mkdir(parents=True)
    (module.CGROUP / "service/parent/cpu.stat").write_text(
        "usage_usec 100\nnr_throttled 4\nthrottled_usec 9200\n"
    )
    (module.PROC / "diskstats").write_text(
        "  8  1 vda1  0 0 0 0 0 0 0 0 0 0 0\n"
        "  8  0 vda  1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17\n"
    )
    return module


def test_host_counters_use_exact_device_cgroup_and_cpu_units(metrics):
    limitations = set()
    current = metrics.capture(b"vda", limitations)
    assert not limitations
    assert current.pop("monotonic_ns") > 0 and current.pop("utc_ns") > 0
    assert current == {
        "cpu_ticks": 360,
        "iowait_ticks": 50,
        "steal_ticks": 80,
        "usage_usec": 100,
        "nr_throttled": 4,
        "throttled_usec": 9200,
        "writes": 5,
        "write_ms": 8,
        "busy_ms": 10,
        "flushes": 16,
        "flush_ms": 17,
    }
    current = metrics.capture(b"vda1", limitations)
    assert current["writes"] == 0 and current["flushes"] is None
    assert limitations == {"disk_counters_incomplete"}


def test_missing_counters_are_unknown_not_zero(metrics):
    (metrics.PROC / "stat").write_text("bad cpu row")
    (metrics.PROC / "self/cgroup").write_text("0::/../../elsewhere\n")
    limitations = set()
    current = metrics.capture(b"missing", limitations)
    assert all(current[k] is None for k in (*metrics.CPU, *metrics.GROUP, *metrics.DISK))
    assert limitations == {
        "cpu_counters_incomplete",
        "cgroup_v2_counters_incomplete",
        "disk_counters_incomplete",
    }


def test_host_metrics_skip_delayed_ticks_without_drift(metrics, monkeypatch, tmp_path):
    # Absolute scheduling skips elapsed slots after a slow sample.
    readings = iter([0, 0, 510_000_000, 750_000_000])
    monkeypatch.setattr(metrics.time, "monotonic_ns", lambda: next(readings))

    class Stop:
        done = False

        def is_set(self):
            return self.done

        def wait(self, seconds):
            assert seconds == 0.24
            self.done = True

    output = tmp_path / "samples"
    summary = {"samples": 0, "missed_intervals": 0}
    metrics.collect(output, b"vda", Stop(), summary)
    assert summary["status"] == "partial" and summary["samples"] == 2
    assert summary["limitations"] == ["sampling_delayed"] and summary["missed_intervals"] == 2
    assert summary["sha256"] == hashlib.sha256(output.read_bytes()).hexdigest()
    assert [json.loads(line)["monotonic_ns"] for line in output.read_bytes().splitlines()] == [
        0,
        750_000_000,
    ]


@pytest.mark.skipif(sys.platform != "linux", reason="Linux host sampling only")
@pytest.mark.parametrize("rc", [0, 42, -15])
def test_host_sampling_never_overrides_exit_or_signal(tmp_path, rc):
    assert run_fixture(tmp_path, rc, device="no-such-block-device") == (143 if rc < 0 else rc)
    summary = json.loads((tmp_path / "run/status.json").read_bytes())["host_metrics"]
    assert summary["interval_ms"] == 250
    assert summary["status"] in {"partial", "unavailable"}
    assert "disk_counters_incomplete" in summary["limitations"]
    data = (tmp_path / "run/host-metrics.jsonl").read_bytes()
    assert summary["sha256"] == hashlib.sha256(data).hexdigest()
    assert summary["samples"] == len(data.splitlines()) > 0
    assert all(json.loads(row)["writes"] is None for row in data.splitlines())


def test_unwritable_output_and_non_linux_preserve_child_status(metrics, monkeypatch, tmp_path):
    class Child:
        def wait(self):
            return 19

    output = tmp_path / "existing.jsonl"
    output.write_bytes(b"prior")
    monkeypatch.setattr(metrics.sys, "platform", "linux")
    rc, status = metrics.monitor(Child(), output, "vda")
    assert rc == 19 and status["status"] == "unavailable"
    assert status["limitations"] == ["sampling_failed"] and output.read_bytes() == b"prior"
    monkeypatch.setattr(metrics.sys, "platform", "other")
    rc, status = metrics.monitor(Child(), output, "vda")
    assert rc == 19 and status["limitations"] == ["linux_only"]
