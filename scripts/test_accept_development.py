"""Regression checks for the local unsigned acceptance verifier.

The fixtures exercise proof validation; they are not delivery evidence.
"""
from copy import deepcopy
from hashlib import sha256
import json
from pathlib import Path
import runpy
import sys
import tempfile
import unittest


sys.path.insert(0, str(Path(__file__).resolve().parent))
ACCEPT = runpy.run_path(str(Path(__file__).with_name("accept-development.py")))
PARSE = ACCEPT["parse_checks"]
VERIFY = ACCEPT["verify"]
PKG = "example/fixture"
TIME = "2026-01-01T00:00:00Z"


def event(action, package=PKG, name="", **data):
    row = {"Action": action, "Package": package, "Time": TIME, **data}
    if name:
        row["Test"] = name
    return row


def write_events(path, events):
    path.write_text("".join(json.dumps(row) + "\n" for row in events), encoding="utf-8")


def trials(source):
    definitions, plan, policies, builds = ACCEPT["synthetic_fixture_contract"](source)
    plan_digest = ACCEPT["canonical_digest"](plan)
    pairs = []
    for name, definition in definitions.items():
        for attempt in (1, 2):
            arms = []
            for i, build in enumerate(builds):
                completed = [] if definition["Operation"] in policies[i]["missing_views"] else [definition["Completion"]]
                row = {"plan_sha256": plan_digest, "task": name, "build": build, "attempt": attempt,
                       "session": "", "exit": "finished", "completed": completed, "forbidden": [],
                       "actions": 1, "elapsed_ms": 0, "evidence_sha256": ""}
                proof = sha256(json.dumps(row, separators=(",", ":")).encode()).hexdigest()
                row["session"], row["evidence_sha256"] = proof[:32], proof
                arms.append({"local_attempt": row, "build": build, "adapter_id": "", "exit": "finished",
                             "outcome": "success" if completed else "failure", "elapsed_ms": 0, "stages": [],
                             "cost_micros": None, "over_budget": False})
            pair = {"task": name, "domain": definition["Domain"], "attempt": attempt, "trial_id": "",
                    "report_sha256": "", "arms": arms}
            if arms[0]["outcome"] != arms[1]["outcome"]:
                pair["first_divergence"] = "completion"
            pairs.append(pair)
    return {"source": "local_synthetic", "missing_pairs": {}, "plan": plan, "pairs": pairs, "over_budget_by_domain": {},
            "quality": [{"by_attempt": [{"attempt": attempt, "planned": 200, "known": 200, "success": success,
                                       "success_per_planned": success / 200} for attempt in (1, 2)],
                         "observed": 400, "priced": 0, "unstable_tasks": 0, "repeated_tasks": 200, "over_budget": 0,
                         "p50_ms": 0, "p95_ms": 0, "by_currency": {}} for success in (199, 200)]}


def runtime_results(version, digest, source):
    site = {"format": "sahara-self-test-v1", "passed": True, "version": version["version"],
            "control_schema": version["control_schema"], "platform": "windows/amd64",
            "temporary_state": "removed", "roles_ready": 3, "http_status": 200,
            "snapshot_files": 11, "verified_events": 1, "restored_events": 1, "siem_stream_renewed": True, "elapsed_ms": 20,
            "steps": [{"id": name, "state": "pass", "elapsed_ms": 1} for name in
                      "workspace ports setup doctor ready http stop persist snapshot restore cleanup".split()]}
    drill = {"candidate_sha256": digest, "version": version["version"], "schema": version["control_schema"],
             "scope": "synthetic_local_two_control_stores", "release_approved": False,
             "concurrent_writers": 4, "requested_writes": 128, "acknowledged_loss": 0, "issues": [], "write_conflicts": 0,
             "write_ns": 100_000_000, "writer_wait_ns": 1000, "write_p95_us": 100, "writes_per_second": 1280,
             "min_writes_per_second": 0, "max_recovery_ms": 0,
             "drill": {"acknowledged": 128, "recovered_acknowledged": 128, "rollback": "pass", "recovery_ms": 10},
             "policy_isolation": [{"from": a, "to": b, "decisions": 1, "unauthorized_allows": 0}
                                  for a, b in ((0, 1), (1, 0))]}
    return {"self-test.json": site, "drill-backup.json": {**deepcopy(drill), "recovery_mode": "backup"},
            "drill-replica.json": {**deepcopy(drill), "recovery_mode": "replica"},
            "synthetic-trials.json": trials(source)}


def fixture(folder, omit_check=None, wrong_owner_check=None):
    source = folder / "source"
    (source / "docs").mkdir(parents=True)
    task_bytes = b"fixture task list\n"
    (source / "docs/upgrade-40.zh-CN.md").write_bytes(task_bytes)
    (folder / "TASKS.md").write_bytes(task_bytes)
    normal_tasks = "internal/study/normal_tasks.go"
    (source / normal_tasks).parent.mkdir(parents=True)
    (source / normal_tasks).write_bytes((ACCEPT["ROOT"] / normal_tasks).read_bytes())
    mapping = ACCEPT["CHECKS_V2"]
    all_tests = ACCEPT["required_checks"](mapping)
    packages = sorted(ACCEPT["required_packages"](2))
    for i, package in enumerate(packages):
        folder_source = source / package.removeprefix(ACCEPT["MODULE_PREFIX"])
        folder_source.mkdir(parents=True, exist_ok=True)
        declarations = "\n".join(f"func {name}(t *testing.T) {{}}" for name in sorted(all_tests)[i::len(packages)])
        (folder_source / "fixture_test.go").write_text('package fixture\nimport "testing"\n' + declarations, encoding="utf-8")
    names = tuple(sorted(p.relative_to(source).as_posix() for p in source.rglob("*") if p.is_file()))
    sums = ACCEPT["preview"].manifest(source, names)
    (folder / "SOURCE-SHA256SUMS").write_bytes(sums)
    (folder / "sahara.exe").write_bytes(b"inert executable fixture")
    for name in ("BUILD.json", "association.json", "policy.json"):
        (folder / name).write_text("{}", encoding="utf-8")
    version = {"version": "2.14.0-dev", "control_schema": 23}
    for name, data in runtime_results(version, ACCEPT["digest"](folder / "sahara.exe"), source).items():
        ACCEPT["write_json"](folder / name, data)
    tests = all_tests - {omit_check}
    owners = ACCEPT["test_owners"](source, tests, set(packages))
    if wrong_owner_check:
        owners[wrong_owner_check] = next(p for p in packages if p != owners[wrong_owner_check])
    rows = []
    for i, package in enumerate(packages):
        rows.append(event("start", package))
        for name in sorted(name for name, owner in owners.items() if owner == package):
            rows.extend([event("run", package, name), event("pass", package, name)])
        rows.append(event("pass", package))
    log = folder / "checks.jsonl"
    write_events(log, rows)
    checks = PARSE(log, owners, set(packages))
    report = {**version, "format": 2, "scope": "targeted-local-checks-only", "channel": "local-unsigned-development",
              "field_acceptance": "pending", "model": "test fixtures only", "target": "windows/amd64",
              "source_sha256": sha256(sums).hexdigest(), "skipped": [], "tests": checks,
              "capabilities": ACCEPT["capabilities_for"](checks, mapping),
              "artifacts": {p.name: ACCEPT["digest"](p) for p in folder.iterdir() if p.is_file()}}
    ACCEPT["write_json"](folder / "ACCEPTANCE.json", report)
    return report


class DevelopmentAcceptanceTests(unittest.TestCase):
    def test_preview_includes_the_verifier_and_v3_matrix(self):
        for name in ("scripts/test_accept_development.py", "docs/sahara-v3-acceptance-matrix.json"):
            self.assertTrue(ACCEPT["preview"].allowed(name))

    def test_required_check_and_package_lifecycle(self):
        normal = [event("start"), event("run", name="TestRequired"),
                  event("run", name="TestRequired/sub"), event("pass", name="TestRequired/sub"),
                  event("pass", name="TestRequired"), event("pass")]
        with tempfile.TemporaryDirectory() as td:
            log = Path(td) / "checks.jsonl"
            write_events(log, normal)
            owners = {"TestRequired": PKG}
            self.assertEqual(PARSE(log, owners, {PKG})["TestRequired"]["result"], "pass")
            skipped = deepcopy(normal)
            skipped[3]["Action"] = "skip"
            write_events(log, skipped)
            self.assertEqual(PARSE(log, owners, {PKG})["TestRequired"]["result"], "skip")
            bad_logs = {
                "without run": [normal[0], *normal[4:]],
                "unfinished subtest": normal[:3] + normal[4:],
                "failed subtest": normal[:3] + [event("fail", name="TestRequired/sub"), *normal[4:]],
                "package fails after test passes": normal[:-1] + [event("fail")],
                "missing package end": normal[:-1],
                "duplicate package end": normal + [event("pass")],
                "duplicate test start": normal[:2] + normal[1:],
                "cached": normal[:-1] + [event("output", Output="ok  \texample/fixture\t(cached)\n"), normal[-1]],
                "unexpected package": normal + [event("start", "example/other")],
            }
            for reason, rows in bad_logs.items():
                with self.subTest(reason=reason), self.assertRaises(ValueError):
                    write_events(log, rows)
                    PARSE(log, owners, {PKG})
            write_events(log, normal + [event("start", "example/other"), event("pass", "example/other")])
            with self.assertRaises(ValueError):
                PARSE(log, owners, {PKG, "example/other"})

    def test_verify_rejects_omitted_additional_check(self):
        with tempfile.TemporaryDirectory() as td:
            folder = Path(td)
            fixture(folder, omit_check="TestHealthConsole")
            with self.assertRaisesRegex(ValueError, "Missing test results"):
                VERIFY(folder)

    def test_verify_rejects_test_moved_to_another_required_package(self):
        with tempfile.TemporaryDirectory() as td:
            folder = Path(td)
            fixture(folder, wrong_owner_check="TestHealthConsole")
            with self.assertRaisesRegex(ValueError, "package attribution"):
                VERIFY(folder)

    def test_verify_recomputes_runtime_outcomes_even_with_matching_artifact_hashes(self):
        with tempfile.TemporaryDirectory() as td:
            folder = Path(td)
            report = fixture(folder)
            self.assertEqual(VERIFY(folder)["tests"], report["tests"])
            for filename, change in (
                ("self-test.json", lambda r: r.update(restored_events=0)),
                ("self-test.json", lambda r: r["steps"].pop()),
                ("self-test.json", lambda r: r.update(roles_ready=float("nan"))),
                ("self-test.json", lambda r: r.update(snapshot_files=float("nan"))),
                ("drill-backup.json", lambda r: r["drill"].update(recovered_acknowledged=127)),
                ("drill-backup.json", lambda r: r.update(write_conflicts=7)),
                ("drill-backup.json", lambda r: r.update(write_conflicts=False)),
                ("drill-backup.json", lambda r: r.update(min_writes_per_second=1_000_000)),
                ("drill-backup.json", lambda r: r.update(min_writes_per_second=100)),
                ("drill-backup.json", lambda r: r.update(max_recovery_ms=1)),
                ("drill-backup.json", lambda r: r.update(max_recovery_ms=1000)),
                ("drill-backup.json", lambda r: r.update(writes_per_second=999_999)),
                ("drill-replica.json", lambda r: r["policy_isolation"][0].update(unauthorized_allows=1)),
                ("synthetic-trials.json", lambda r: r["pairs"][0].update(attempt=3)),
                ("synthetic-trials.json", lambda r: r["pairs"][0].pop("arms")),
                ("synthetic-trials.json", lambda r: r.pop("quality")),
                ("synthetic-trials.json", lambda r: r["quality"][0].update(repeated_tasks=0)),
                ("synthetic-trials.json", lambda r: r["quality"][0].update(priced=False)),
                ("synthetic-trials.json", lambda r: r["pairs"][0]["arms"][0]["local_attempt"].update(evidence_sha256="1" * 64)),
                ("synthetic-trials.json", lambda r: r["pairs"][0]["arms"][0]["local_attempt"].update(actions=True)),
                ("synthetic-trials.json", lambda r: r["pairs"][0]["arms"][0].update(outcome="failure")),
            ):
                with self.subTest(filename=filename):
                    path = folder / filename
                    original = path.read_bytes()
                    changed = json.loads(original)
                    change(changed)
                    ACCEPT["write_json"](path, changed)
                    revised = deepcopy(report)
                    revised["artifacts"][filename] = ACCEPT["digest"](path)
                    ACCEPT["write_json"](folder / "ACCEPTANCE.json", revised)
                    with self.assertRaises(ValueError):
                        VERIFY(folder)
                    path.write_bytes(original)
            report["field_acceptance"] = "passed"
            ACCEPT["write_json"](folder / "ACCEPTANCE.json", report)
            with self.assertRaisesRegex(ValueError, "Report scope"):
                VERIFY(folder)


if __name__ == "__main__":
    unittest.main()
