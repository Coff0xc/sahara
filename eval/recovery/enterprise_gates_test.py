"""Local, freshly generated fixtures. No customer material or production keys."""

import base64
import contextlib
import io
import json
import sqlite3
import tempfile
import time
import unittest
import uuid
from pathlib import Path

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, PublicFormat

if __package__:
    from . import enterprise_gates as gates
else:
    import enterprise_gates as gates


def put(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    raw = data if isinstance(data, bytes) else gates.canonical(data)
    path.write_bytes(raw)
    return gates.digest(raw)


def compact(data):
    return json.dumps(data, separators=(",", ":")).encode()


def encoded(raw):
    return base64.b64encode(raw).decode()


def envelope(body, key):
    return compact({"body": body, "signature": encoded(key.sign(compact(body)))})


class Fixture:
    def __init__(self, path, aliases=("north",), topology="split", full=False):
        self.now = int(time.time())
        self.start = (self.now // 86400 + 1) * 86400
        self.root, self.trust, self.index = path / "evidence", path / "trust", path / "index.json"
        self.build = "a" * 40
        self.binary = put(self.root / "sahara.bin", b"synthetic executable artifact")
        self.keys, self.plans = {}, {}
        for name in ["release", "witness"]:
            key = Ed25519PrivateKey.generate()
            self.keys[name] = key
            put(
                self.trust / (name + ".pem"),
                key.public_key().public_bytes(Encoding.PEM, PublicFormat.SubjectPublicKeyInfo),
            )
        put(
            self.root / "candidate.json",
            {
                "format": "sahara-enterprise-candidate-v2",
                "build": self.build,
                "sites": list(aliases),
                "scope": "synthetic",
                "profile": "full_enterprise" if full else "scoped",
                "enabled": ["E36"],
            },
        )
        for n, alias in enumerate(aliases, 1):
            self.site(alias, topology, n)
        identified = gates.freeze(self.root, self.now, reports=False)[0]
        for task in identified["identity"]["required_reports"]:
            checksum = put(
                self.root / "reports" / (task + ".evidence"),
                ("synthetic lab rehearsal " + task).encode(),
            )
            put(
                self.root / "reports" / (task + ".json"),
                {
                    "format": "sahara-candidate-check-v1",
                    "task": task,
                    "candidate_sha256": identified["candidate_sha256"],
                    "artifact_sha256": checksum,
                    "exit_code": 0,
                },
            )
        frozen, local = gates.freeze(self.root, self.now)
        self.frozen = frozen
        self.pin = put(self.index, frozen)
        for alias, (layout, _, _, _) in local.items():
            self.drills(alias, layout)

    def site(self, alias, topology, n):
        folder = self.root / alias
        cluster = topology == gates.REGIONAL
        roles = ["node", "hub"]
        if topology == "split":
            roles.append("node")
        if cluster:
            roles += ["hub", "gateway", "database", "replica", "worker", "worker"]
        components = []
        for i, role in enumerate(roles):
            name = role + str(i)
            base = folder / "components"
            b = put(base / (name + ".bin"), (self.root / "sahara.bin").read_bytes())
            c = put(base / (name + ".config"), ("synthetic-" + name).encode())
            components.append(
                dict(
                    id=name,
                    role=role,
                    domain="fault" + str(i),
                    generation=1,
                    key_generation=2,
                    binary_sha256=b,
                    config_sha256=c,
                )
            )
        deployed = put(
            folder / "deployment.json",
            dict(
                format="sahara-enterprise-deployment-v2",
                site=alias,
                topology=topology,
                components=components,
                receivers=[],
            ),
        )
        auth = put(
            folder / "authorization.json",
            dict(
                format="sahara-enterprise-authorization-v1",
                site=alias,
                operator="operator",
                observer="observer",
                reviewer="reviewer",
                retention_days=45,
                stop_rule_sha256=put(folder / "stop_rule.txt", b"synthetic fixed enrollment"),
                withdrawal_sha256=put(folder / "withdrawal.txt", b"synthetic withdrawal"),
                coverage={
                    k: [self.start - 86400, self.start + 30 * 86400]
                    for k in ("authorization", "certificate", "clock", "monitor")
                },
            ),
        )
        policy = gates.parse((gates.HERE.parent / "study/cutover-policy.example.json").read_bytes())
        cells = [
            dict(
                id=key,
                arm="cross",
                entry=entry,
                client=client,
                cohort="ordinary_script",
                language="en",
                target=400,
            )
            for key, (entry, client) in gates.CELLS.items()
        ]
        digest = put(
            folder / "plan.json",
            dict(
                version=1,
                build=self.build,
                scenario="synthetic",
                environment=alias,
                seed=17,
                limit_seconds=300,
                limit_actions=24,
                cells=cells,
            ),
        )
        lines = ["commit,locale,slot,participant,first_file,second_file"]
        for offset, lang in enumerate(("en", "zh-CN")):
            for j in range(1, 31):
                lines.append(
                    f"{self.build},{lang},{j},{n * 1000 + offset * 100 + j:032x},"
                    f"{lang}/{j:02d}-1.html,{lang}/{j:02d}-2.html"
                )
        allocation = put(folder / "allocation.csv", ("\r\n".join(lines) + "\r\n").encode())
        policy.update(
            binary_sha256=self.binary,
            topology=topology,
            version=2 if cluster else 1,
            analyst_allocation_sha256=allocation,
            study_plan_digest=digest,
        )
        put(folder / "policy.json", policy)
        observer = Ed25519PrivateKey.generate()
        reviewer = Ed25519PrivateKey.generate()
        self.keys[alias] = reviewer
        prefix = "sahara-enterprise-cluster" if cluster else "sahara-pilot"
        version = "v2" if cluster else "v1"
        spec = dict(
            format=f"{prefix}-spec-{version}",
            site=f"{n:032x}",
            scope="synthetic",
            topology=topology,
            nodes=roles.count("node"),
            start_utc=self.start,
            slot_seconds=300,
            max_unplanned_slots=3,
            max_unknown_slots=1,
            max_capacity_refusals=0,
            maintenance=[],
            candidate_sha256=self.binary,
            deployment_manifest_sha256=deployed,
            authorization_sha256=auth,
        )
        plan = dict(
            format=f"{prefix}-plan-{version}",
            spec=spec,
            created_utc=self.now - 900,
            observer_version="synthetic",
            observer_schema=23,
            source_binding="b" * 64,
            observer=encoded(observer.public_key().public_bytes_raw()),
            reviewer=encoded(reviewer.public_key().public_bytes_raw()),
        )
        self.plans[alias] = put(folder / "pilot.json", envelope(plan, observer))

    def drills(self, alias, layout):
        folder = self.root / alias
        runs = {}
        for scenario, target, dirname in gates.exercises(layout):
            where = folder / "drills" / dirname
            fault = (self.now - 500) * 1000
            age = 300000 if scenario in ("hub_restore", "version_rollback") else None
            elapsed = 60000 if scenario == "collector_replay" else 90000
            extra = {}
            if scenario == "replica_only":
                extra = dict(
                    replica_domain="spare",
                    write_rejected_ms=1,
                    repaired_ms=20,
                    replica_verified_ms=300,
                )
            if scenario in ("writer_fence", "application_takeover"):
                extra = dict(
                    successor="replica5" if scenario == "writer_fence" else "hub2",
                    prior_epoch=1,
                    accepted_epoch=2,
                    stale_epoch_rejected_ms=50,
                    accepted_ms=60,
                )
            rows = []
            for state in (["checkpointed"] if age else []) + [
                "acknowledged",
                "queued",
                "acknowledged",
            ]:
                key = str(uuid.uuid4())
                rows.append(
                    dict(
                        event_id=key,
                        state=state,
                        request_sha256=gates.digest(key.encode()),
                        evidence_sha256=gates.digest(("sealed-" + key).encode()),
                    )
                )
            put(
                where / "receipts.json",
                dict(version=2, scope="lab", receipts=rows, pending_sources=[]),
            )
            db = sqlite3.connect(where / "control.db")
            try:
                db.executescript("""PRAGMA user_version=23;
                    CREATE TABLE events(id TEXT);
                    CREATE TABLE requests(event_id TEXT,fingerprint TEXT);
                    CREATE TABLE event_evidence(event_id TEXT,sealed TEXT);
                    CREATE TABLE audit(id INTEGER);
                    INSERT INTO audit VALUES(1);
                """)
                for row in rows:
                    key = row["event_id"]
                    db.execute("INSERT INTO events VALUES(?)", (key,))
                    db.execute("INSERT INTO requests VALUES(?,?)", (key, row["request_sha256"]))
                    db.execute("INSERT INTO event_evidence VALUES(?,?)", (key, "sealed-" + key))
                db.commit()
            finally:
                db.close()
            put(
                where / "verification.json",
                dict(
                    format="sahara-synthetic-inventory-v1",
                    audit_entries=1,
                    retained_events=len(rows),
                    encrypted_evidence=len(rows),
                ),
            )
            put(
                where / "drill.json",
                dict(
                    format="sahara-enterprise-drill-v2",
                    site=alias,
                    scenario=scenario,
                    index_sha256=self.pin,
                    run_id=str(uuid.uuid4()),
                    component=target["id"],
                    generation=1,
                    key_generation=2,
                    domain=target["domain"],
                    fault_utc_ms=fault,
                    checkpoint_utc_ms=fault - age if age else None,
                    resume_ms=1000,
                    audit_ms=2000,
                    drained_ms=3000,
                    new_ack_ms=elapsed,
                    new_ack_id=rows[-1]["event_id"],
                    queue_start=1,
                    queue_end=0,
                    extra=extra,
                ),
            )
            if scenario in gates.LIMITS:
                runs[scenario] = dict(
                    rto_ms=elapsed,
                    checkpoint_age_ms=age,
                    lost_acknowledged=0,
                    lost_durable=0,
                    duplicate_rows=0,
                    verified=True,
                )
        put(
            folder / "site-recovery.json",
            dict(
                version=2 if layout["topology"] == gates.REGIONAL else 1,
                build=self.build,
                environment=alias,
                topology=layout["topology"],
                source="lab",
                runs=runs,
            ),
        )

    def review(self, phase, alias, evidence):
        path = self.trust if phase == "E41" else self.trust / alias
        name = "release" if phase == "E41" else "witness"
        doc = dict(
            format="sahara-enterprise-approval-v2",
            phase=phase,
            site=alias,
            index_sha256=self.pin,
            evidence_sha256=evidence,
            decision="approve",
            reviewer="release" if phase == "E41" else "reviewer",
            reviewed_utc=self.now - (800 if phase == "E41" else 200),
        )
        raw = gates.canonical(doc)
        put(path / (phase + ".json"), raw)
        put(path / (phase + ".sig"), self.keys[name].sign(raw))

    def check(self):
        return gates.verify_batch(self.root, self.index, self.trust, self.now)

    def approve_test_records(self):
        self.review("E41", "batch", self.frozen["candidate_sha256"])
        for alias, row in self.check()["sites"].items():
            self.review("E42", alias, row["evidence_sha256"])
            pin = self.plans[alias]
            body = dict(
                format="sahara-pilot-witness-v1",
                plan_sha256=pin,
                day=0,
                count=0,
                head=pin,
                reviewed_utc=self.now - 100,
            )
            put(self.root / alias / "day0.json", envelope(body, self.keys[alias]))


class GateTest(unittest.TestCase):
    def fixture(self, *args, **kw):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        return Fixture(Path(tmp.name), *args, **kw)

    def test_full_profile_requires_each_pre_freeze_report(self):
        f = self.fixture(full=True)
        required = {f"E{i:02}" for i in range(1, 41)}
        self.assertEqual(set(f.frozen["reports"]), required)
        self.assertEqual(gates.P0, required - gates.FULL)
        self.assertTrue(gates.CORE <= gates.P0)
        # The missing E21 prerequisite was previously discovered only at rollout.
        path = f.root / "reports/E21.evidence"
        path.rename(path.with_suffix(".saved"))
        with self.assertRaises(FileNotFoundError):
            gates.freeze(f.root, f.now)
        scoped = self.fixture()
        self.assertEqual(set(scoped.frozen["reports"]), gates.CORE | {"E36"})

    def test_two_sites_no_release_and_real_signatures(self):
        f = self.fixture(("north", "south"), full=True)
        self.assertTrue(gates.FULL <= set(f.frozen["reports"]))
        self.assertEqual(f.check()["pending"], ["E41_approval_missing", "synthetic_only"])
        f.approve_test_records()
        start = time.perf_counter()
        result = f.check()
        print(f"synthetic_sites=2 drills=10 elapsed_ms={(time.perf_counter() - start) * 1000:.2f}")
        self.assertEqual(result["pending"], ["synthetic_only"])
        self.assertEqual(result["status"], "pending")
        self.assertFalse(result["field_authorized"])
        for row in result["sites"].values():
            self.assertEqual(row["pending"], [])
            self.assertEqual(row["violations"], [])
            self.assertEqual(row["exercise_count"], 5)
            self.assertIn("day0_sha256", row)
        put(f.root / "south/day0.json", (f.root / "north/day0.json").read_bytes())
        result = f.check()
        self.assertEqual(result["status"], "failed")
        self.assertEqual(result["sites"]["south"]["violations"], ["invalid_signature"])
        self.assertFalse(result["sites"]["north"]["violations"])

    def test_candidates_cannot_mix(self):
        f = self.fixture()
        for name in [
            "sahara.bin",
            "north/stop_rule.txt",
            "north/components/node0.config",
            "north/components/hub1.bin",
            "north/allocation.csv",
            "reports/E18.evidence",
        ]:
            path = f.root / name
            before = path.read_bytes()
            with self.subTest(name=name), self.assertRaises(gates.Invalid):
                put(path, before + b"\n")
                f.check()
            put(path, before)
        ref = f.root / "reports/E02.json"
        value = gates.parse(ref.read_bytes())
        value["candidate_sha256"] = "f" * 64
        put(ref, value)
        with self.assertRaisesRegex(gates.Invalid, "candidate_report"):
            f.check()

    def test_legacy_policy_cannot_certify_cluster(self):
        f = self.fixture(topology=gates.REGIONAL)
        f.approve_test_records()
        result = f.check()["sites"]["north"]
        self.assertEqual(result["exercise_count"], 6)
        self.assertIn("regional_pilot_and_site_verifier_required", result["pending"])
        self.assertIn("E22", f.frozen["reports"])
        path = f.root / "north/drills/writer_fence/drill.json"
        obj = gates.parse(path.read_bytes())
        obj["extra"]["accepted_epoch"] = 1
        put(path, obj)
        self.assertIn("ownership_fence", f.check()["sites"]["north"]["violations"])
        path = f.root / "north/policy.json"
        old = gates.parse(path.read_bytes())
        old.update(version=1, topology="split")
        put(path, old)
        with self.assertRaisesRegex(gates.Invalid, "legacy_topology"):
            f.check()

    def test_deadlines_missing_nodes_and_unapproved(self):
        f = self.fixture()
        f.review("E41", "batch", f.frozen["candidate_sha256"])
        result = f.check()["sites"]["north"]
        self.assertEqual(result["pending"], ["E42_approval_missing", "day_zero_missing"])
        for name, key, error in [
            ("collector_replay-node2", "new_ack_ms", "rto_over"),
            ("hub_restore", "checkpoint_utc_ms", "checkpoint_over"),
            ("version_rollback", "key_generation", "drill_binding"),
            ("replica_only", "queue_end", "receipt_mismatch"),
        ]:
            path = f.root / "north/drills" / name / "drill.json"
            before = path.read_bytes()
            row = gates.parse(before)
            row[key] += -1 if key == "checkpoint_utc_ms" else 1
            put(path, row)
            self.assertEqual(f.check()["sites"]["north"]["violations"], [error])
            put(path, before)
        path = f.root / "north/drills/collector_replay-node2/drill.json"
        path.rename(path.with_suffix(".saved"))
        self.assertEqual(f.check()["sites"]["north"]["pending"], ["site_evidence_missing"])

    def test_reconcile_against_snapshot_not_asserted_counters(self):
        f = self.fixture()
        f.approve_test_records()
        path = f.root / "north/drills/hub_restore/control.db"
        old = path.read_bytes()
        for mutation in [
            "DELETE FROM events WHERE rowid=1",
            "INSERT INTO events SELECT id FROM events LIMIT 1",
            "UPDATE event_evidence SET sealed='synthetic-change' WHERE rowid=2",
        ]:
            db = sqlite3.connect(path)
            try:
                db.execute(mutation)
                db.commit()
            finally:
                db.close()
            self.assertEqual(f.check()["sites"]["north"]["violations"], ["receipt_mismatch"])
            put(path, old)
        self.assertEqual(f.check()["status"], "pending")
        path = f.root / "north/site-recovery.json"
        data = gates.parse(path.read_bytes())
        data["runs"]["hub_restore"]["rto_ms"] = 1
        put(path, data)
        self.assertEqual(f.check()["sites"]["north"]["violations"], ["recovery_summary_differs"])

    def test_trust_and_sample_separation(self):
        f = self.fixture()
        f.approve_test_records()
        with self.assertRaisesRegex(gates.Invalid, "trust_inside_evidence"):
            gates.verify_batch(f.root, f.index, f.root / "claimed_pins", f.now)
        put(f.trust / "north/E42.sig", bytes(64))
        self.assertEqual(f.check()["sites"]["north"]["violations"], ["invalid_signature"])
        path = f.root / "north/drills/hub_restore/receipts.json"
        data = gates.parse(path.read_bytes())
        data["scope"] = "site"
        put(path, data)
        self.assertEqual(f.check()["sites"]["north"]["violations"], ["receipt_scope"])

    def test_cli_and_version_guard(self):
        f = self.fixture(topology="single")

        def run(action, want):
            args = [action, "--root", str(f.root)]
            if action == "check":
                args += ["--index", str(f.index), "--trust", str(f.trust)]
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                self.assertEqual(gates.main(args), want)
            return json.loads(out.getvalue())

        self.assertEqual(run("identify", 0)["candidate_sha256"], f.frozen["candidate_sha256"])
        self.assertEqual(run("freeze", 0), f.frozen)
        self.assertEqual(run("check", 2)["status"], "pending")
        put(f.index, b'{"version":1}')
        self.assertEqual(run("check", 1)["violations"], ["freeze_changed"])
        put(f.root / "candidate.json", b'{"format":"x","format":"y"}')
        self.assertEqual(run("check", 1)["status"], "failed")

    def test_window_coverage_and_aliases(self):
        f = self.fixture()
        doc = gates.parse((f.root / "north/authorization.json").read_bytes())
        doc["coverage"]["certificate"][1] -= 1
        with self.assertRaisesRegex(gates.Invalid, "coverage_gap"):
            gates.authorization(f.root / "north", doc, "north", f.start)
        with self.assertRaisesRegex(gates.Invalid, "numeric_range"):
            gates.number(True)
        path = f.root / "north/plan.json"
        put(path, b'{"build":0,"build":1}')
        with self.assertRaises(ValueError):
            f.check()


if __name__ == "__main__":
    unittest.main()
