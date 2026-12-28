"""Offline checks use synthetic JSON only and deliberately non-executable files."""

import argparse
import hashlib
import json
import runpy
import shutil
import subprocess
import sys
from pathlib import Path

import pytest

TOOL = Path(__file__).resolve().parents[1] / "eval/capacity/summarize-acceptance.py"
COUNTERS = runpy.run_path(str(TOOL))["REQUIRED_COUNTERS"]
FIXTURE = runpy.run_path(str(Path(__file__).with_name("test_capacity_runner.py")))["fixture_report"]
START = 1_700_000_000_000_000_000
SECOND = 1_000_000_000


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def save(folder, report, status):
    payload = folder / "report.json"
    payload.write_text(json.dumps(report))
    status["report_sha256"] = digest(payload)
    (folder / "status.json").write_text(json.dumps(status))


def info(folder):
    return [json.loads((folder / name).read_bytes()) for name in ("report.json", "status.json")]


def timed_phase(phase, start, p99):
    rate = phase["offered_per_second"]
    base = {"steady": 0, "burst": 100, "after_burst": 200}[phase["name"]]
    phase["started_utc_ns"] = start
    phase["scheduled_to_ack"]["p99_ms"] = p99
    phase["request_to_ack"]["max_ms"] = 600
    phase["acks_by_second"] = [rate] * 60
    phase["by_second"] = []
    for i in range(60):
        row = {
            "second": i,
            "offered": rate,
            "confirmed": rate,
            "client_queue_full": 0,
            "other_failures": 0,
            "retryable_rejections": 0,
            "not_dispatched": 0,
            "queue_peak": 1,
            "scheduled_to_ack": {"n": rate, "p99_ms": p99, "max_ms": 675},
            "slowest_ack": {"scheduled_ms": 1000 * i, "total_ms": 675},
        }
        for key, ms in (
            ("dispatch_lag", 1),
            ("queue_wait", 50),
            ("prepare", 10),
            ("request_to_ack", 600),
            ("ack_to_ledger", 14),
        ):
            row[key] = {"n": rate, "p99_ms": ms / 10, "max_ms": ms}
            row["slowest_ack"][key + "_ms"] = ms
        phase["by_second"].append(row)
    metrics = phase["reads"]["metrics"]
    metrics["samples"] = [
        {
            "offset_ms": i * 2500,
            "elapsed_ms": 2,
            "checkpoint": metrics["checkpoint_peak"],
            "counters": {
                **dict.fromkeys(COUNTERS, 0),
                "sahara_control_ingest_items_total": (base + i) * 4,
                "sahara_control_ingest_groups_total": base + i,
                "sahara_control_write_commit_attempts_total": base + i,
            },
        }
        for i in range(metrics["latency"]["n"])
    ]


@pytest.fixture
def bundle(tmp_path):
    binary, capacity = tmp_path / "sahara", tmp_path / "capacity"
    binary.write_bytes(b"candidate")
    capacity.write_bytes(b"capacity")
    folders = []
    for index in range(3):
        folder = tmp_path / str(index)
        folder.mkdir()
        folders.append(folder)
        start = START + index * 600 * SECOND
        report, _ = FIXTURE(24, digest(binary))
        for i, phase in enumerate(report["phases"]):
            timed_phase(phase, start + i * 61 * SECOND, 300 + index * 100)
        status = {
            "process_returncode": 0,
            "exit_code": 0,
            "passed": True,
            "capacity_sha256": digest(capacity),
            "binary_sha256": digest(binary),
            "workers": 24,
            "started_utc_ns": start - 10 * SECOND,
            "ended_utc_ns": start + 410 * SECOND,
        }
        save(folder, report, status)
    return binary, capacity, folders


def run(bundle, *, inputs=None, all_phases=False):
    binary, capacity, folders = bundle
    result = subprocess.run(  # noqa: S603 - fixed local tool, JSON fixtures and inert binaries
        [
            sys.executable,
            str(TOOL),
            "--binary",
            binary,
            "--capacity",
            capacity,
            *(["--all-phases"] if all_phases else []),
            *(folders if inputs is None else inputs),
        ],
        check=False,
        capture_output=True,
        timeout=15,
    )
    assert not result.stderr
    parsed = json.loads(result.stdout)
    assert result.returncode == (0 if parsed["passed"] else 1)
    return parsed


def test_all_runs_and_worst_not_average(bundle):
    report = run(bundle)
    assert report["passed"], report
    assert report["worst"]["burst_p99_ms"] == 500
    assert report["run_count"] == report["required_runs"] == 3
    folders = bundle[-1]
    assert not run(bundle, inputs=folders[:2])["passed"]
    # A fourth failed job must be reported even if the first three passed.
    missing = folders[0].parent / "missing"
    report = run(bundle, inputs=[*folders, missing])
    assert not report["passed"] and report["run_count"] == 4
    assert report["worst"] is None and not report["runs"][-1]["passed"]


def test_fault_types_and_legacy_receipts_remain_distinct(bundle):
    folders = bundle[-1]
    for folder in folders:
        report, status = info(folder)
        report["replica_fault_mode"] = status["replica_fault_mode"] = "path_renamed"
        report["max_steady_p99_ms"] = 500
        status["latency_scope"] = "all_phases"
        save(folder, report, status)
    result = run(bundle, all_phases=True)
    assert result["passed"] and result["replica_fault_mode"] == "path_renamed"
    folder = folders[-1]
    report, status = info(folder)
    status["replica_fault_mode"] = "private_acl_check_failed"
    save(folder, report, status)
    result = run(bundle)
    assert "replica_fault_mode_mismatch" in result["runs"][-1]["failures"]
    report["replica_fault_mode"] = status["replica_fault_mode"]
    save(folder, report, status)
    assert "inconsistent_replica_fault_modes" in run(bundle)["failures"]
    for folder in folders:
        report, status = info(folder)
        report.pop("replica_fault_mode")
        status.pop("replica_fault_mode")
        status.pop("latency_scope")
        save(folder, report, status)
    result = run(bundle, all_phases=True)
    assert result["passed"] and result["replica_fault_mode"] is None


def test_strict_receipt_must_match_child_budget(bundle):
    folder = bundle[-1][1]
    report, status = info(folder)
    status["latency_scope"] = "all_phases"
    status["replica_fault_mode"] = report["replica_fault_mode"]
    report["max_steady_p99_ms"] = 0
    save(folder, report, status)
    assert "inconsistent_or_failed_drill" in run(bundle)["runs"][1]["failures"]


@pytest.mark.parametrize(("index", "phase"), [(0, "steady"), (2, "after_burst")])
def test_steady_excursions_are_visible_and_fail_all_phases_gate(bundle, index, phase):
    limit = run(bundle, all_phases=True)
    assert limit["passed"] and limit["worst"][phase + "_p99_ms"] == 500
    folder = bundle[-1][0]
    payload, status = info(folder)
    payload["phases"][index]["scheduled_to_ack"]["p99_ms"] = 500.001
    save(folder, payload, status)
    burst = run(bundle)
    assert burst["passed"] and burst["latency_scope"] == "burst"
    assert burst["runs"][0]["over_budget_phases"] == [phase]
    strict = run(bundle, all_phases=True)
    assert not strict["passed"] and strict["latency_scope"] == "all_phases"
    assert strict["p99_budget_ms"] == 500
    assert strict["worst"][phase + "_p99_ms"] == 500.001
    assert strict["runs"][0]["failures"] == [phase + "_latency_exceeded"]
    assert all(item["passed"] for item in strict["runs"][1:])


def test_repeated_or_overlapping_runs_are_rejected(bundle):
    folders = bundle[-1]
    copy = folders[0].parent / "copy"
    shutil.copytree(folders[0], copy)
    report = run(bundle, inputs=[copy, *folders])
    for item in report["runs"][:2]:
        assert "duplicate_report" in item["failures"]
    payload, status = info(folders[0])
    status["ended_utc_ns"] = START + 595 * SECOND
    save(folders[0], payload, status)
    report = run(bundle)
    assert "overlapping_runs" in report["runs"][1]["failures"]


def test_checkpoint_timeouts_are_visible_and_counters_must_be_usable(bundle):
    folders = bundle[-1]
    key = "sahara_control_checkpoint_replica_tail_timeouts_total"
    payload, status = info(folders[0])
    for sample in payload["phases"][2]["reads"]["metrics"]["samples"]:
        sample["counters"][key] = 2
    save(folders[0], payload, status)
    summary = run(bundle)
    assert summary["passed"] and summary["worst"]["checkpoint_replica_tail_timeouts"] == 2
    for sample in payload["phases"][1]["reads"]["metrics"]["samples"]:
        sample["counters"][key] = 3
    save(folders[0], payload, status)
    assert "invalid_timeline" in run(bundle)["runs"][0]["failures"]
    for index, folder in enumerate(folders):
        payload, status = info(folder)
        samples = payload["phases"][1]["reads"]["metrics"]["samples"]
        if index == 0:
            for sample in samples:
                sample["counters"][key] = 0
            del samples[1]["counters"][key]
        elif index == 1:
            samples[1]["counters"][key] = 1  # Third sample unexpectedly resets to zero.
        else:
            for sample in samples:
                sample["counters"]["sahara_control_write_commit_attempts_total"] = 0
        save(folder, payload, status)
    summary = run(bundle)
    assert all("invalid_timeline" in r["failures"] for r in summary["runs"])


def test_bad_receipts_and_wrong_executables(bundle):
    binary, capacity, folders = bundle
    binary.write_bytes(b"foreign")
    assert all("executable_digest_mismatch" in r["failures"] for r in run(bundle)["runs"])
    binary.write_bytes(b"candidate")
    capacity.write_bytes(b"other")
    assert not run(bundle)["passed"]
    capacity.write_bytes(b"capacity")
    path = folders[0] / "report.json"
    path.write_bytes(path.read_bytes() + b" ")
    assert "report_digest_mismatch" in run(bundle)["runs"][0]["failures"]
    path.write_bytes(b'{"passed":true,"passed":false}')
    assert not run(bundle)["passed"]


@pytest.mark.parametrize(
    ("path", "bad"),
    [
        (("status", "exit_code"), 1),
        (("status", "process_returncode"), 1),
        (("status", "process_returncode"), False),
        (("status", "passed"), False),
        (("status", "started_utc_ns"), START + SECOND),
        (("report", "phases", 1, "scheduled_to_ack", "p99_ms"), 500.1),
        (("report", "phases", 1, "by_second", 10, "client_queue_full"), 1),
        (("report", "phases", 1, "by_second", 20, "slowest_ack", "total_ms"), 1),
        (("report", "phases", 0, "by_second", 20, "queue_wait", "n"), 49),
        (("report", "phases", 0, "by_second", 10, "second"), 1),
        (("report", "phases", 1, "by_second"), []),
        (("report", "phases", 2, "acks_by_second"), []),
        (("report", "phases", 2, "acks_by_second", 0), 51),
        (("report", "phases", 2, "started_utc_ns"), START),
        (("report", "phases", 1, "reads", "metrics", "samples"), []),
        (("report", "phases", 2, "reads", "overview", "errors"), 1),
        (("report", "recovery", "replayed"), 0),
        (("report", "recovery", "verified_evidence_after_replay"), 0),
        (("report", "recovery", "lost_acknowledged"), 1),
        (("report", "recovery", "outage_to_reconciled_ms"), 900001),
    ],
)
def test_rehashed_inconsistencies_cannot_pass(bundle, path, bad):
    binary, capacity, folders = bundle
    report, status = info(folders[0])
    obj = {"report": report, "status": status}
    for key in path[:-1]:
        obj = obj[key]
    obj[path[-1]] = bad
    save(folders[0], report, status)
    module = runpy.run_path(str(TOOL))
    summary = module["summarize"](
        argparse.Namespace(binary=binary, capacity=capacity, runs=folders, all_phases=False)
    )
    assert not summary["passed"] and summary["runs"][0]["failures"]
    assert all(item["passed"] for item in summary["runs"][1:])


def test_optional_telemetry_digest_is_checked(bundle):
    folder = bundle[-1][0]
    report, status = info(folder)
    host = folder / "host-metrics.jsonl"
    host.write_text(json.dumps({"monotonic_ns": 123, "utc_ns": START}) + "\n")
    status["host_metrics"] = {
        "status": "partial",
        "interval_ms": 250,
        "samples": 1,
        "sha256": digest(host),
    }
    save(folder, report, status)
    assert run(bundle)["passed"]
    host.write_bytes(b"altered")
    assert "inconsistent_host_record" in run(bundle)["runs"][0]["failures"]


def test_restamping_time_and_external_exit_are_not_ignored(bundle):
    folders = bundle[-1]
    (folders[0] / "shell-exit").write_text("1\n")
    report, status = info(folders[1])
    original, _ = info(folders[0])
    for phase, other in zip(report["phases"], original["phases"], strict=True):
        phase["by_second"] = other["by_second"]
    save(folders[1], report, status)
    failed = run(bundle)
    assert not failed["passed"]
    assert "outer_shell_failed" in failed["runs"][0]["failures"]
    assert "duplicate_report" in failed["runs"][1]["failures"]


def test_dropped_before_dispatch_is_not_a_recovery_loss(bundle):
    folder = bundle[-1][0]
    report, status = info(folder)
    phase = report["phases"][1]
    phase["confirmed"] -= 40
    phase["client_queue_full"] = 40
    report["passed"] = False
    status.update(passed=False, exit_code=1, process_returncode=1)
    recovery = report["recovery"]
    for key in (
        "confirmed_before_recovery",
        "verified_evidence_before_replay",
        "verified_evidence_after_replay",
    ):
        recovery[key] -= 40
    save(folder, report, status)
    result = run(bundle)
    failures = result["runs"][0]["failures"]
    assert not result["passed"] and "arrival_loss_or_refusal" in failures
    assert "recovery_evidence_invalid" not in failures
    recovery["lost_acknowledged"] = 1
    save(folder, report, status)
    assert "recovery_evidence_invalid" in run(bundle)["runs"][0]["failures"]
