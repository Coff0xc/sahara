"""Synthetic tests against the stock schema produced by this checkout's Go store."""
import contextlib
import hashlib
import io
import json
import os
import re
import shutil
import sqlite3
import subprocess
import sys
import tempfile
import time
import unittest
from pathlib import Path
from unittest import mock

HERE = Path(__file__).resolve().parent
ROOT = next(p for p in HERE.parents if (p / "go.mod").is_file())
sys.path.insert(0, str(HERE))
import enterprise_snapshot as snap  # noqa: E402

# Generate an independent current schema. Tests must break on actual DDL drift.
GO_FIXTURE = r"""
package main

import (
    "context"
    "crypto/sha256"
    "database/sql"
    "encoding/hex"
    "os"
    "path/filepath"
    "strings"

    "github.com/Coff0xc/sahara/internal/privatefile"
    "github.com/Coff0xc/sahara/internal/store"
)

func main() {
    if (len(os.Args)!=2 && (len(os.Args)!=3 || os.Args[2]!="claim")) || privatefile.Mkdir(os.Args[1])!=nil {os.Exit(2)}
    ctx:=context.Background()
    s,err:=store.Open(ctx,filepath.Join(os.Args[1],"control.db"),strings.Repeat("s",48))
    if err!=nil {os.Exit(3)}
    if err=store.CheckControlUpgradeLayout(ctx,s.DB,23);err!=nil {os.Exit(4)}
    if len(os.Args)==3 {
        if err=s.SaveReviewRule(ctx,store.RuleChange{Slot:1,Options:[]byte(`{"enabled":true,"assist":false,"task":"check_event_gap","triggers":["anomaly"]}`)});err!=nil {os.Exit(6)}
        if err=s.Write(ctx,func(tx *sql.Tx) error {
            request:=sha256.Sum256([]byte("synthetic status request"))
            _,err:=tx.Exec(`INSERT INTO sessions(id,sensor_id,session_key,peer_ref,transport,first_seen,last_seen,steps,state,score,classification,signals,cwd,canary,targets)
                    VALUES('2e51a1e0-3b3d-4ae2-a62a-19073517bb30','fixture-http','fixture','private','http',1,1,1,'observed',0,'unknown','[]','','','[]');
                    INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
                    VALUES('3d795848-0dc2-402e-a0cc-9ccca4ac467e','2e51a1e0-3b3d-4ae2-a62a-19073517bb30',1,1,'status','GET','[]','observed',0,'{}');
                    INSERT INTO requests(event_id,fingerprint) VALUES('3d795848-0dc2-402e-a0cc-9ccca4ac467e',?)`,hex.EncodeToString(request[:]))
            return err
        });err!=nil {os.Exit(7)}
        claim,won,err:=s.ClaimReadOnlyReview(ctx,store.ReviewClaimRequest{Slot:1,Version:1,Owner:"fa1582df-548f-4cff-8078-349d83553e54"})
        if err!=nil || !won || claim.Generation!=1 {os.Exit(8)}
        if err=s.CommitReviewBatch(ctx,store.ReviewBatch{Slot:1,Version:1,End:1,Claim:&claim});err!=nil {os.Exit(9)}
    }
    if err=s.Close();err!=nil {os.Exit(5)}
}
"""


def fixture(folder, claim=False):
    program = folder / "fixture.go"
    program.write_text(GO_FIXTURE, encoding="utf-8")
    result = subprocess.run(
        ["go", "run", str(program), str(folder / "private")] + (["claim"] if claim else []),
        cwd=ROOT, env=dict(os.environ, GOPROXY="off", GOSUMDB="off", GOWORK="off"),
        capture_output=True, timeout=180, check=False,
    )
    if result.returncode:
        raise RuntimeError(f"stock Go fixture failed ({result.returncode}), check local toolchain and dependencies")
    return folder / "private" / "control.db"


def optional_ddl():
    # Only read the checkout's static declarations for the synthetic fixture.
    # No input snapshot can supply executable statements.
    def source(package, filename, pattern):
        text = (ROOT / "internal" / package / (filename + ".go")).read_text(encoding="utf-8")
        return re.search(pattern, text, re.DOTALL)[1]

    for filename, names in (
        ("ingress_batches", "ingressSchema"), ("regression_schema", "regressionSchema"),
        ("management", "updateSchema"), ("directory", "directorySchema inventoryReceiptSchema"),
        ("enterprise_policy", "enterpriseHoldSchema"), ("placement", "placementSchema"),
        ("enterprise_duty", "dutySchema"), ("review_rules", "reviewSchema reviewBudgetSchema"),
        ("review_claim", "reviewClaimSchema"),
        ("release", "planTable"), ("learning", "learningSchema"), ("intelligence", "intelSchema"),
    ):
        package = "control" if filename in ("learning", "intelligence") else "store"
        for name in names.split():
            yield source(package, filename, rf"const {name} = `([^`]+)`")
    yield source("store", "review_rules", r'const reviewUsageSchema = "([^"]+)"')
    yield source("store", "release", r"const swarmTables = planTable \+ `([^`]+)`")
    yield source("control", "indicator_library", r'"(CREATE TABLE IF NOT EXISTS indicator_library[^"]+)"')
    for filename in ("review_comparison", "swarm_validation", "swarm_value", "watch"):
        yield source("control", filename, r"`(CREATE TABLE IF NOT EXISTS [^`]*)`")


def investigation_ddl():
    source = (ROOT / "internal/store/workflow_investigation.go").read_text(encoding="utf-8")
    return re.search(r"const workflowInvestigationSchema = `([^`]+)`", source, re.DOTALL)[1]


def write(path, script):
    with contextlib.closing(sqlite3.connect(path)) as db, db:
        db.executescript(script)


def seed(path, reverse=False):
    # Shape-only, made-up receipts and chain links. No real identities, audit
    # keys, customer traffic or deliveries are needed by this comparison.
    with contextlib.closing(sqlite3.connect(path)) as db, db:
        db.execute("PRAGMA foreign_keys=ON")
        db.executemany(
            "INSERT INTO nodes VALUES (?, 'synthetic-private', ?, 'seed', 1, 1, ?, '')",
            [(f"node-{n}", f"token-{n}", n) for n in ([1, 0] if reverse else [0, 1])],
        )
        db.executescript("""
            INSERT INTO sessions VALUES
              ('sid','node-0','key','peer','https',1.25,2,2,'ok',1,'lab','[]','','','[]','','');
            INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
              VALUES ('evt','sid',1,1.25,'lab','GET','[]','ok',1,'synthetic-private'),
                     ('related','sid',2,2,'lab','GET','[]','ok',1,'{}');
            INSERT INTO event_evidence VALUES ('evt','node-0','synthetic-private','ref');
            INSERT INTO workflow_handoffs VALUES ('proof','node-0','ssh','lab','evt','',10,1);
            INSERT INTO workflow_handoff_revocations VALUES ('evt',5);
            INSERT INTO investigation_cases VALUES ('case','evt','sid',3,1000);
            INSERT INTO investigation_case_reviews VALUES
              ('case','op',2,'{"action":"associate","event_id":"related"}','{"action":"associate"}'),
              ('case','withdrawal',3,'{"action":"withdraw","withdraws":"op"}','{"withdraws":"op"}');
            INSERT INTO investigation_case_assignments VALUES ('case',1,'lab','open',2000);
            INSERT INTO investigation_case_assignment_history VALUES
              ('case',1,'claim','lab','claim','lab','open',2000);
            INSERT INTO notification_events VALUES ('notice','lab','{}',1);
        """)
        db.executemany("INSERT INTO requests VALUES (?, ?)", [("evt", "a" * 64), ("related", "b" * 64)])
        db.executemany("INSERT INTO audit VALUES (?,1,'lab','{}',?,?)",
                       [(1, "0" * 64, "1" * 64), (2, "1" * 64, "2" * 64)])


def stamp(path):
    return path.stat().st_mtime_ns, hashlib.sha256(path.read_bytes()).digest()


def measure():
    """Optional end-to-end read timing, excluding synthetic input creation."""
    with tempfile.TemporaryDirectory(prefix="_snapshot-bench-", dir=HERE) as folder:
        source = fixture(Path(folder))
        candidate = source.with_name("candidate.db")
        with contextlib.closing(sqlite3.connect(source)) as db, db:
            db.execute("PRAGMA foreign_keys=ON")
            db.execute("""INSERT INTO sessions VALUES
                ('s','node','key','peer','https',1,10000,10000,'ok',1,'lab','[]','','','[]','','')""")
            db.executemany("""INSERT INTO events(id,session_id,seq,created,target,method,signals,state,score,response)
                VALUES (?,'s',?,?,'lab','GET','[]','ok',1,'{}')""",
                           ((str(i), i, i) for i in range(1, 10001)))
            db.executemany("INSERT INTO requests VALUES (?,?)",
                           ((str(i), hashlib.sha256(str(i).encode()).hexdigest()) for i in range(1, 10001)))
        shutil.copyfile(source, candidate)
        times = []
        for _ in range(3):
            start = time.perf_counter()
            rc, report = snap.compare([source, candidate])
            times.append(round(time.perf_counter() - start, 4))
            if rc or any(report["source"]["tables"][t]["rows"] != 10000 for t in ("events", "requests")):
                raise RuntimeError("synthetic benchmark did not reconcile")
        print(json.dumps({"sqlite": sqlite3.sqlite_version, "rows_per_events_and_requests": 10000,
                          "bytes_per_snapshot": source.stat().st_size, "wall_seconds": times}))


class SnapshotTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        # The temporary Go program must live under the module for internal imports.
        work = tempfile.TemporaryDirectory(prefix="_snapshot-", dir=HERE)
        cls.addClassCleanup(work.cleanup)
        cls.stock = fixture(Path(work.name))

    def setUp(self):
        folder = tempfile.TemporaryDirectory(dir=self.stock.parent)
        self.addCleanup(folder.cleanup)
        self.source = Path(folder.name) / "private-source.db"
        self.candidate = Path(folder.name) / "private-candidate.db"
        for path in (self.source, self.candidate):
            shutil.copyfile(self.stock, path)

    def run_check(self, expected, *args):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = snap.main(args or [self.source, self.candidate])
        text = out.getvalue()
        self.assertEqual(err.getvalue(), "")
        for forbidden in ("synthetic-private", "private-candidate", "private-source", "secret_table",
                          "token-0", "a" * 64, str(HERE), str(HERE).replace("\\", "\\\\")):
            self.assertNotIn(forbidden, text)
        report = json.loads(text)
        self.assertEqual(rc, expected, report.get("error"))
        self.assertEqual(report["status"], ("same", "different", "invalid")[expected])
        self.assertFalse(report["audit_mac_verified"])
        if expected == 2:
            self.assertNotIn("source", report)
            self.assertNotIn("candidate", report)
        return report

    def test_v23_insert_trigger_compatibility(self):
        with contextlib.closing(sqlite3.connect(self.source)) as db, db:
            db.executescript("DROP INDEX audit_by_action; DROP INDEX audit_by_actor; DROP INDEX audit_by_time;"
                             "DROP INDEX audit_scene; DROP INDEX case_queue_created; DROP INDEX case_queue_modified;")
            db.execute("DROP INDEX audit_investigation_origin_commitment")
            db.executescript("DROP INDEX events_workflow_object_latest; DROP INDEX events_workflow_list_latest;")
            risk = db.execute(
                "SELECT sql FROM sqlite_schema WHERE name='refresh_event_risk_INSERT'"
            ).fetchone()[0]
            old_risk = risk.replace(
                " BEFORE INSERT ON event_risk ", " AFTER INSERT ON event_risk "
            ).replace(" OR NEW.rowid IN (SELECT rowid FROM event_risk)", "")
            db.execute("DROP TRIGGER refresh_event_risk_INSERT")
            db.execute(old_risk)
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_RISK_FIX)
            current = db.execute(
                "SELECT sql FROM sqlite_schema WHERE name='refresh_events_INSERT'"
            ).fetchone()[0]
            old = current.replace(" BEFORE INSERT ON events ", " AFTER INSERT ON events ").replace(
                " OR EXISTS (SELECT 1 FROM events WHERE id=NEW.id)"
                " OR EXISTS (SELECT 1 FROM events WHERE rowid=NEW.rowid)", ""
            )
            db.execute("DROP TRIGGER refresh_events_INSERT")
            db.execute(old)
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_REPLACE_FIX)
            db.execute("DROP TRIGGER refresh_event_risk_INSERT")
            db.execute(risk)
            # New risk trigger plus old events trigger was never a valid catalog.
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)
            db.execute("DROP TRIGGER refresh_event_risk_INSERT")
            db.execute(old_risk)
            db.execute("DROP TRIGGER refresh_events_INSERT")
            db.execute(old.replace("generation+1", "generation+2"))
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)

    def test_v23_workflow_index_compatibility(self):
        with contextlib.closing(sqlite3.connect(self.source)) as db, db:
            self.assertEqual(snap.inventory(db)[1], snap.CORE)
            db.execute("DROP INDEX audit_by_action")
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)
            db.execute("CREATE INDEX audit_by_action ON audit(id)")
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)
            db.executescript("DROP INDEX audit_by_action; DROP INDEX audit_by_actor; DROP INDEX audit_by_time;")
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_AUDIT_FILTER_INDEXES)
            db.execute("DROP INDEX audit_scene")
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_SCENE_INDEX)
            db.execute("DROP INDEX case_queue_created")
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)
            db.execute("DROP INDEX case_queue_modified")
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_CASE_QUEUE_INDEXES)
            db.execute("DROP INDEX audit_investigation_origin_commitment")
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_INVESTIGATION_SCOPE)
            db.execute("CREATE INDEX audit_investigation_origin_commitment ON audit(id)")
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)
            db.execute("DROP INDEX audit_investigation_origin_commitment")
            db.execute("DROP INDEX events_workflow_object_latest")
            with self.assertRaisesRegex(snap.Rejected, "schema"):
                snap.inventory(db)
            db.execute("DROP INDEX events_workflow_list_latest")
            self.assertEqual(snap.inventory(db)[1], snap.CORE_BEFORE_WORKFLOW_INDEXES)
        # Lookup-only DDL does not change the logical snapshot.
        self.assertEqual(self.run_check(0)["source"]["schema_sha256"],
                         snap.CORE_BEFORE_WORKFLOW_INDEXES)

    def test_investigation_optional_layout(self):
        write(self.source, investigation_ddl())
        with contextlib.closing(sqlite3.connect(self.source)) as db, db:
            self.assertIn("workflow_investigation_revisions", snap.inventory(db)[0])
            db.execute("CREATE INDEX unexpected_investigation_lookup ON workflow_investigation_revisions(revision)")
            with self.assertRaisesRegex(snap.Rejected, "optional_schema"):
                snap.inventory(db)

    def test_readonly_claim_optional_layout_and_dependency(self):
        claim = (ROOT / "internal/store/review_claim.go").read_text(encoding="utf-8")
        rules = (ROOT / "internal/store/review_rules.go").read_text(encoding="utf-8")
        write(self.source, re.search(r"const reviewClaimSchema = `([^`]+)`", claim, re.DOTALL)[1])
        with contextlib.closing(sqlite3.connect(self.source)) as db, db:
            with self.assertRaisesRegex(snap.Rejected, "optional_dependency"):
                snap.inventory(db)
        write(self.source, re.search(r"const reviewSchema = `([^`]+)`", rules, re.DOTALL)[1])
        with contextlib.closing(sqlite3.connect(self.source)) as db, db:
            self.assertIn("review_readonly_claims", snap.inventory(db)[0])
            db.execute("CREATE INDEX unexpected_claim_lookup ON review_readonly_claims(generation)")
            with self.assertRaisesRegex(snap.Rejected, "optional_schema"):
                snap.inventory(db)

    def test_go_created_claim_optional_layout(self):
        with tempfile.TemporaryDirectory(prefix="_snapshot-claim-", dir=HERE) as folder:
            source = fixture(Path(folder), claim=True)
            self.assertIn("review_readonly_claims", snap.pin_closed(source)["tables"])
            with contextlib.closing(sqlite3.connect(source)) as db:
                tables, _ = snap.inventory(db)
                self.assertIn("review_readonly_claims", tables)
                self.assertIn("review_rules", tables)
                snap.check_audit(db, tables)
                self.assertEqual(db.execute(
                    "SELECT generation,cursor,active FROM review_readonly_claims WHERE slot=1"
                ).fetchone(), (1, 1, 0))
                self.assertEqual(db.execute(
                    "SELECT action FROM audit WHERE action IN ('review_claim_acquired','review_claim_released') ORDER BY id"
                ).fetchall(), [("review_claim_acquired",), ("review_claim_released",)])

    def test_independent_import_pin(self):
        self.assertEqual(snap.pin_closed(self.source), snap.summarize(self.source))
        with mock.patch.object(snap, "file_state", side_effect=[(1, 2), (1, 3)]):
            with self.assertRaisesRegex(snap.Rejected, "snapshot_changed"):
                snap.pin_closed(self.source)
        self.source.with_name(self.source.name + "-wal").touch()
        with self.assertRaisesRegex(snap.Rejected, "sqlite_sidecar"):
            snap.pin_closed(self.source)

    def test_stock_and_cli(self):
        report = self.run_check(0)
        self.assertEqual(len(report["source"]["tables"]), 60)
        self.assertEqual(report["source"]["schema_sha256"], snap.CORE)
        self.assertEqual(report["source"], report["candidate"])
        p = subprocess.run([sys.executable, "-B", str(HERE / "enterprise_snapshot.py"),
                            str(self.source), str(self.candidate)], capture_output=True, timeout=45)
        self.assertEqual(p.returncode, 0)
        self.assertEqual(p.stderr, b"")
        self.assertEqual(json.loads(p.stdout), report)

    def test_physical_order_ignored_inputs_unchanged(self):
        seed(self.source)
        seed(self.candidate, reverse=True)
        before = [stamp(p) for p in (self.source, self.candidate)]
        self.assertNotEqual(before[0][1], before[1][1])
        report = self.run_check(0)
        self.assertEqual(report, self.run_check(0))
        self.assertEqual([stamp(p) for p in (self.source, self.candidate)], before)
        self.assertEqual(set(self.source.parent.iterdir()), {self.source, self.candidate})
        for name in ("events", "requests", "investigation_case_reviews", "audit"):
            self.assertEqual(report["source"]["tables"][name]["rows"], 2)

    def test_typed_values_and_differences(self):
        self.assertEqual(len({snap.encode(v) for v in (None, "", b"", 0, 0.0, "0", b"0")}), 7)
        self.assertNotEqual(snap.encode("ab") + snap.encode("c"), snap.encode("a") + snap.encode("bc"))
        seed(self.source)
        shutil.copyfile(self.source, self.candidate)
        write(self.candidate, "UPDATE events SET response=CAST(response AS BLOB) WHERE id='evt'")
        self.assertEqual(self.run_check(1)["differences"],
                         {"events": ["sha256"], "workflow_revision": ["sha256"]})
        write(self.candidate, """
            UPDATE requests SET fingerprint=lower(hex(zeroblob(32))) WHERE event_id='evt';
            UPDATE sessions SET first_seen=1.2500000001;
            UPDATE nodes SET revoked=0;
            UPDATE event_evidence SET source_ref='changed';
            UPDATE investigation_cases SET revision=2;
            DELETE FROM investigation_case_reviews WHERE operation_id='withdrawal';
            UPDATE investigation_case_assignments SET status='closed';
            UPDATE investigation_case_assignment_history SET actor='other';
            DELETE FROM workflow_handoff_revocations;
            UPDATE audit SET detail='{"test":1}' WHERE id=2;
            UPDATE notification_events SET payload='{"revision":2}';
            UPDATE sqlite_sequence SET seq=1000;
        """)
        changes = self.run_check(1)["differences"]
        for table in ("events", "requests", "sessions", "nodes", "event_evidence", "investigation_cases",
                      "investigation_case_assignments", "investigation_case_assignment_history", "audit",
                      "notification_events", "sqlite_sequence"):
            self.assertEqual(changes[table], ["sha256"])
        for table in ("investigation_case_reviews", "workflow_handoff_revocations"):
            self.assertEqual(changes[table], ["rows", "sha256"])

    def test_optional_groups(self):
        for ddl in optional_ddl():
            write(self.candidate, ddl)
        write(self.candidate, investigation_ddl())
        report = self.run_check(1)
        self.assertEqual(set(report["differences"]), set(snap.GROUP))
        self.assertEqual(report["differences"]["ingress_batches"], ["added"])
        shutil.copyfile(self.candidate, self.source)
        self.run_check(0)
        for path in (self.source, self.candidate):
            seed(path)
            items = ["one", "two", "one"]
            if path == self.candidate:
                items.sort()
            with contextlib.closing(sqlite3.connect(path)) as db, db:
                db.executemany("INSERT INTO chain_hits VALUES (?, 'evt','evt','related',NULL,NULL)",
                               [(item,) for item in items])
        self.run_check(0)
        write(self.candidate, "DELETE FROM chain_hits WHERE rowid=1")
        self.assertEqual(self.run_check(1)["differences"], {"chain_hits": ["rows", "sha256"]})
        write(self.candidate, "DROP TABLE capacity_samples")
        self.assertEqual(self.run_check(2)["error"]["code"], "optional_schema")

    def test_malformed_catalog_and_version(self):
        for stmt in ("PRAGMA user_version=22", "PRAGMA user_version=24", "DROP TABLE requests",
                     "DROP TABLE investigation_case_assignment_history", "DROP TRIGGER siem_add_event",
                     "ALTER TABLE events ADD COLUMN secret_table INTEGER", "CREATE TABLE secret_table(a)",
                     "CREATE INDEX secret_table ON audit(action)", "CREATE VIEW secret_table AS SELECT 1"):
            with self.subTest(stmt=stmt):
                shutil.copyfile(self.stock, self.candidate)
                write(self.candidate, stmt)
                self.assertEqual(self.run_check(2)["error"]["side"], "candidate")
        shutil.copyfile(self.candidate, self.source)
        self.assertEqual(self.run_check(2)["error"]["side"], "source")

    def test_invalid_history(self):
        seed(self.source)
        for stmt, code in (
            ("UPDATE audit SET previous='bad' WHERE id=2", "audit_chain"),
            ("DELETE FROM audit WHERE id=1", "audit_chain"),
            ("UPDATE audit SET action='ingress_ledger_enabled'", "missing_ledger"),
            ("UPDATE audit SET action='review_claim_acquired'", "missing_ledger"),
            ("UPDATE requests SET event_id='absent' WHERE event_id='evt'", "foreign_key"),
            ("UPDATE nodes SET id=NULL WHERE id='node-1'", "ambiguous_key"),
            ("INSERT INTO sqlite_sequence VALUES ('siem_offsets',100)", "ambiguous_key"),
            ("UPDATE sessions SET first_seen=1e999", "nonfinite"),
        ):
            with self.subTest(stmt=stmt):
                shutil.copyfile(self.source, self.candidate)
                write(self.candidate, stmt)
                self.assertEqual(self.run_check(2)["error"]["code"], code)

    def test_wal_and_sidecars(self):
        with contextlib.closing(sqlite3.connect(self.candidate)) as db:
            self.assertEqual(db.execute("PRAGMA journal_mode=WAL").fetchone(), ("wal",))
            db.execute("PRAGMA user_version=23")
            db.commit()
            self.assertTrue(Path(str(self.candidate) + "-wal").exists())
            self.assertEqual(self.run_check(2)["error"]["code"], "sqlite_sidecar")
        self.run_check(0)
        for suffix in ("-shm", "-journal", "-wal"):
            sidecar = Path(str(self.source) + suffix)
            sidecar.touch()
            self.assertEqual(self.run_check(2)["error"]["code"], "sqlite_sidecar")
            self.assertTrue(sidecar.exists())
            sidecar.unlink()

    def test_invalid_alias_changed_and_recovery(self):
        self.run_check(2, self.source)
        self.run_check(2, self.source, self.source)
        self.run_check(2, self.source, self.candidate.with_suffix(".none"))
        self.run_check(2, self.source, self.candidate.parent)
        self.run_check(2, self.source, "//invalid.invalid/no-network")
        for data in (b"synthetic-private", self.stock.read_bytes()[:5000]):
            self.candidate.write_bytes(data)
            before = stamp(self.candidate)
            self.run_check(2)
            self.assertEqual(stamp(self.candidate), before)
        shutil.copyfile(self.stock, self.candidate)
        real = snap.summarize

        def concurrent_change(path):
            result = real(path)
            if path == self.candidate:
                write(self.source, "INSERT INTO notification_events VALUES ('n','lab','{}',0)")
            return result

        with mock.patch.object(snap, "summarize", side_effect=concurrent_change):
            self.assertEqual(self.run_check(2)["error"]["code"], "snapshot_changed")
        self.run_check(1)
        shutil.copyfile(self.stock, self.source)
        self.run_check(0)


if __name__ == "__main__":
    unittest.main()
