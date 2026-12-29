"""Offline JSON fixtures only. No executables, requests or load generators."""

import hashlib
import json
import runpy
from pathlib import Path

import pytest

HERE = Path(__file__).resolve().parent
TOOL = runpy.run_path(str(HERE / "enterprise_reconcile.py"))
SAMPLES = runpy.run_path(str(HERE.parents[1] / "tests/test_capacity_summary.py"))
RECONCILE = TOOL["reconcile"]
MS = 1_000_000


def fixture(folder, index=0):
    folder.mkdir()
    # Existing 100k synthetic JSON generator and timeline fixture. It builds
    # values in memory and never invokes the run-acceptance entry point.
    report, _ = SAMPLES["FIXTURE"](24, "a" * 64)
    report["max_steady_p99_ms"] = 500
    start = SAMPLES["START"] + index * 600_000 * MS
    for i, phase in enumerate(report["phases"]):
        SAMPLES["timed_phase"](phase, start + i * 61_000 * MS, 300 + index)
    receipt = {
        "passed": True,
        "workers": 24,
        "binary_sha256": report["binary_sha256"],
        "capacity_sha256": "b" * 64,
        "process_returncode": 0,
        "exit_code": 0,
        "started_utc_ns": start - 10_000 * MS,
        "ended_utc_ns": start + 410_000 * MS,
    }
    SAMPLES["save"](folder, report, receipt)
    return report, receipt


def phase_for_seconds(seconds):
    phase = SAMPLES["FIXTURE"](24, "c" * 64)[0]["phases"][1]
    SAMPLES["timed_phase"](phase, SAMPLES["START"], 300)
    n = 175 * seconds
    phase["confirmed"] = phase["offered"] = n
    phase["confirmed_per_second"] = n / (seconds + 0.025)
    for key in ("scheduled_to_ack", "request_to_ack", "scheduled_to_worker"):
        phase[key]["n"] = n
    for key in ("by_second", "acks_by_second", "client_queue_peak_by_second"):
        phase[key] = phase[key][:seconds]
    # This fixture records 20 scrapes. They all belong to this shorter run.
    for i, sample in enumerate(phase["reads"]["metrics"]["samples"]):
        sample["offset_ms"] = i * 1000
    return phase


def test_original_strict_rounds_do_not_imply_e19(tmp_path):
    inputs = [tmp_path / str(i) for i in range(3)]
    for i, path in enumerate(inputs):
        fixture(path, i)
    result = RECONCILE(inputs)
    assert result["status"] == "development"
    assert not result["measurement_complete"] and not result["capacity_approved"]
    assert "independent_rounds_unverified" not in result["issues"]
    for record in result["rounds"]:
        assert record["legacy_all_phases_match"]
        steady, burst, tail = record["phases"]
        assert steady["status"] == tail["status"] == "underfed"
        assert steady["target_confirmation_shortfall"] == 87000
        assert tail["target_confirmation_shortfall"] == 27000
        assert steady["management_reads"]["workflow"]["n"] == 20
        assert burst["sampled_control_counters"]["deltas"]["ingest_items"] == 76
        assert burst["client_queue_peak"] == 1
        assert record["recovery"]["legacy_recovery_reconciled"]
        assert "short_replay_over_60s" in record["recovery"]["issues"]
    assert "five_investigator_workload" in result["unobserved_in_production_report"]


def test_exact_burst_then_generator_and_service_failures():
    phase = phase_for_seconds(30)
    check = TOOL["inspect_phase"]
    valid = check(phase, 30, 24)
    assert valid["timeline_reconciled"] and valid["status"] == "reported_counts_reconciled"
    assert valid["reported_send_lower_bound"] == 5250
    # Reproduce the historical counts in RESULTS.md using a synthetic
    # per-second distribution. Do not attribute this trace to that run.
    left = 2091
    for row in phase["by_second"]:
        lost = min(left, 100)
        left -= lost
        row["client_queue_full"] = lost
        row["confirmed"] -= lost
        for key in (*TOOL["LEGACY"]["STAGES"], "scheduled_to_ack"):
            if key != "dispatch_lag":
                row[key]["n"] -= lost
        phase["acks_by_second"][row["second"]] -= lost
    assert not left
    phase.update(confirmed=3159, client_queue_full=2091, confirmed_per_second=3159 / 30.025)
    for key in ("scheduled_to_ack", "request_to_ack", "scheduled_to_worker"):
        phase[key]["n"] = 3159
    measured = check(phase, 30, 24)
    assert measured["timeline_reconciled"] and measured["generator_unsent"] == 2091
    assert measured["reported_send_lower_bound"] == 3159 and measured["status"] == "underfed"
    assert (
        measured["retryable_rejections"] == 0
        and "ledger_loss_or_duplicate" not in measured["issues"]
    )
    phase["by_second"][0]["not_dispatched"] += 1
    assert not check(phase, 30, 24)["timeline_reconciled"]


def test_acknowledgement_lag_is_not_generator_loss():
    phase = phase_for_seconds(30)
    phase["acks_by_second"][-1] -= 1
    phase["acks_by_second"].append(1)
    result = TOOL["inspect_phase"](phase, 30, 24)
    assert result["acknowledged_after_scheduled_buckets"] == 1
    assert result["generator_unsent"] == 0 and result["unconfirmed"] == 0
    phase["acks_by_second"][0] += 1
    assert not TOOL["inspect_phase"](phase, 30, 24)["timeline_reconciled"]


def test_undispatched_and_uncertain_failures_are_not_acks():
    phase = phase_for_seconds(30)
    row = phase["by_second"][0]
    row.update(confirmed=172, not_dispatched=1, retryable_rejections=1, other_failures=1)
    for key in (*TOOL["LEGACY"]["STAGES"], "scheduled_to_ack"):
        row[key]["n"] = 174 if key in ("dispatch_lag", "queue_wait") else 172
    phase.update(
        confirmed=5247, retryable_rejections=1, other_failures=1, confirmed_per_second=5247 / 30.025
    )
    phase["acks_by_second"][0] -= 3
    phase["scheduled_to_worker"]["n"] = 5249
    phase["scheduled_to_rejection"]["n"] = 1
    phase["request_to_ack"]["n"] = phase["scheduled_to_ack"]["n"] = 5247
    result = TOOL["inspect_phase"](phase, 30, 24)
    assert result["timeline_reconciled"]
    assert result["generator_unsent"] == 1
    assert result["reported_send_lower_bound"] == 5248
    assert result["worker_started"] == 5249
    assert result["unconfirmed"] == 3 and result["status"] == "underfed"
    assert "server_retryable_refusals" in result["issues"]
    assert "failed_with_unknown_delivery" in result["issues"]


def test_slot_latency_cannot_replace_aggregate_budget(tmp_path):
    folder = tmp_path / "one"
    report, receipt = fixture(folder)
    steady = report["phases"][0]
    steady["scheduled_to_ack"].update(p95_ms=1100, p99_ms=3100, p999_ms=3600, max_ms=4000)
    SAMPLES["save"](folder, report, receipt)
    run = RECONCILE([folder])["rounds"][0]
    assert run["phases"][0]["scheduled_clock_exceeds_steady_limits"]
    assert "legacy_all_phases_gate_not_met" in run["failures"]


def test_long_outage_keeps_short_replay_separate(tmp_path):
    folder = tmp_path / "one"
    report, receipt = fixture(folder)
    report.update(outage_seconds=1800, max_recovery_time_ms=2100000)
    report["recovery"].update(outage_before_restore_ms=1800000, outage_to_reconciled_ms=1940001)
    receipt["ended_utc_ns"] += 1800000 * MS
    SAMPLES["save"](folder, report, receipt)
    recovery = RECONCILE([folder])["rounds"][0]["recovery"]
    assert recovery["profile"] == "long_outage"
    assert recovery["planned_backlog_shortfall"] == 80000
    assert "no_continuous_arrival_measurement" in recovery["issues"]
    assert "short_replay_over_60s" not in recovery["issues"]
    report["recovery"].update(lost_acknowledged=1, duplicate_rows=2, replayed=10009)
    SAMPLES["save"](folder, report, receipt)
    recovery = RECONCILE([folder])["rounds"][0]["recovery"]
    assert "ledger_loss_or_duplicate" in recovery["issues"]
    assert recovery["remaining_after_replay"] == 1
    assert not recovery["legacy_recovery_reconciled"]


def test_missing_samples_repeated_rounds_and_invalid_receipts(tmp_path):
    folder = tmp_path / "one"
    report, receipt = fixture(folder)
    result = RECONCILE([folder, folder / "report.json", folder])
    for record in result["rounds"]:
        assert {"duplicate_report", "overlapping_runs"} <= set(record["failures"])
    phase = report["phases"][0]
    del phase["by_second"]
    phase["reads"]["metrics"]["samples"][1]["counters"]["sahara_control_write_starts_total"] = 7
    SAMPLES["save"](folder, report, receipt)
    record = RECONCILE([folder])["rounds"][0]
    first = record["phases"][0]
    assert first["not_dispatched"] is None and first["generator_unsent"] is None
    assert "missing_or_invalid_counter_samples" in first["issues"]
    (folder / "status.json").write_text("{}")
    record = RECONCILE([folder])["rounds"][0]
    assert "missing_or_invalid_receipt" in record["failures"]


@pytest.mark.parametrize(
    "field,bad",
    [
        ("confirmed", True),
        ("confirmed", -1),
        ("offered", 2.25),
        ("other_failures", 1),
        ("offered_per_second", float("nan")),
    ],
)
def test_bad_values_never_pass(tmp_path, field, bad):
    folder = tmp_path / "one"
    report, receipt = fixture(folder)
    report["phases"][0][field] = bad
    SAMPLES["save"](folder, report, receipt)
    result = RECONCILE([folder])
    assert "invalid_report" in result["rounds"][0]["failures"]
    json.dumps(result, allow_nan=False)


def test_cli_redacts_failure_and_is_read_only(tmp_path, capsys):
    folder = tmp_path / "one"
    report, receipt = fixture(folder)
    report.update(failure="private fixture detail", passed=False)
    SAMPLES["save"](folder, report, receipt)
    before = {p: hashlib.sha256(p.read_bytes()).digest() for p in folder.iterdir()}
    assert TOOL["main"]([str(folder)]) == 1
    text = capsys.readouterr().out
    assert "private fixture detail" not in text and "original_drill_failed_or_unknown" in text
    assert before == {p: hashlib.sha256(p.read_bytes()).digest() for p in folder.iterdir()}
    malformed = tmp_path / "malformed"
    malformed.write_text('{"workers":24,"workers":16}')
    assert TOOL["main"]([str(malformed)]) == 2
