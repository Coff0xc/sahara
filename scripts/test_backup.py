"""Local tests use synthetic data and never contact Docker or production."""
from contextlib import closing
import importlib.util
import io
import os
from pathlib import Path
import re
import sqlite3
import subprocess
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest import mock

sys.path.insert(0, str(Path(__file__).resolve().parent.parent / "deploy"))
import backup_support as support

spec = importlib.util.spec_from_file_location("verify_backup", Path(__file__).with_name("verify-backup.py"))
verify = importlib.util.module_from_spec(spec)
spec.loader.exec_module(verify)
backup_spec = importlib.util.spec_from_file_location("production_backup", Path(__file__).resolve().parent.parent / "deploy" / "backup-production.py")
production = importlib.util.module_from_spec(backup_spec)
backup_spec.loader.exec_module(production)


class BackupTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.root = Path(self.temp.name)

    def tearDown(self):
        self.temp.cleanup()

    def test_wal_snapshot_contains_committed_rows_and_does_not_modify_source(self):
        source, target = self.root / "live.db", self.root / "saved.db"
        with closing(sqlite3.connect(source)) as writer:
            writer.execute("PRAGMA journal_mode=WAL")
            writer.execute("CREATE TABLE outbox(id TEXT PRIMARY KEY,payload TEXT,created REAL)")
            writer.execute("INSERT INTO outbox VALUES('one','{}',1)")
            writer.commit()
            before = {suffix: Path(str(source) + suffix).read_bytes() for suffix in ("", "-wal")}
            summary = support.snapshot(source, target, "sensor")
            self.assertEqual(summary["counts"], {"outbox": 1})
            for suffix, contents in before.items():
                self.assertEqual(Path(str(source) + suffix).read_bytes(), contents)
            writer.execute("INSERT INTO outbox VALUES('two','{}',2)")
            writer.commit()
            self.assertEqual(support.db_summary(target, "sensor")["counts"], {"outbox": 1})
            with self.assertRaises(FileExistsError):
                support.snapshot(source, target, "sensor")

    def test_missing_source_does_not_create_database(self):
        source = self.root / "missing.db"
        with self.assertRaises(FileNotFoundError):
            support.snapshot(source, self.root / "saved.db", "sensor")
        self.assertFalse(source.exists())

    def test_manifest_hash_inventory_and_traversal(self):
        with support.create_file(self.root / "sample") as stream:
            stream.write(b"secret synthetic sample")
        manifest = {"format": 1, "complete": True, "image_id": "sha256:" + "a" * 64,
                    "files": {"sample": {"bytes": (self.root / "sample").stat().st_size, "sha256": support.digest(self.root / "sample")}}}
        support.write_json(self.root / "manifest.json", manifest)
        self.assertEqual(support.read_manifest(self.root)["image_id"], manifest["image_id"])
        for invalid in ("../escape", "/absolute", "a/../b", "a//b", "a\\b"):
            with self.assertRaises(support.BackupError):
                support.relative_file(self.root, invalid)
        (self.root / "sample").write_bytes(b"tampered")
        with self.assertRaises(support.BackupError):
            support.read_manifest(self.root)

    def test_symlink_and_hardlink_rejected(self):
        source = self.root / "source"
        source.write_bytes(b"data")
        linked = self.root / "hardlink"
        try:
            os.link(source, linked)
        except OSError:
            self.skipTest("hardlinks unavailable")
        with self.assertRaises(support.BackupError):
            support.copy_regular(linked, self.root / "output")

    def test_copy_tree_preserves_contents_but_restricts_permissions(self):
        source, target = self.root / "source", self.root / "copy"
        source.mkdir()
        (source / "secret.env").write_bytes(b"KEY=synthetic-test-only\n")
        support.copy_tree(source, target)
        self.assertEqual((source / "secret.env").read_bytes(), (target / "secret.env").read_bytes())
        if os.name != "nt":
            self.assertEqual((target / "secret.env").stat().st_mode & 0o777, 0o600)
            self.assertEqual(target.stat().st_mode & 0o777, 0o700)

    def test_verification_container_timeout_cleans_only_its_own_name(self):
        with mock.patch.object(verify, "command", side_effect=subprocess.TimeoutExpired("docker", 1)) as invoke:
            with mock.patch.object(verify.subprocess, "run", return_value=subprocess.CompletedProcess([], 0)) as cleanup:
                with self.assertRaises(subprocess.TimeoutExpired):
                    verify.application("sha256:" + "a" * 64, self.root, self.root / "private.env", ["ai-verify", "--database", "/restore/ai.db"], 1)
                arguments = invoke.call_args.args[0]
                name = arguments[arguments.index("--name") + 1]
                self.assertTrue(name.startswith("sahara-restore-check-"))
                self.assertEqual(arguments[arguments.index("--network") + 1], "none")
                self.assertIn("--env-file", arguments)
                self.assertEqual(cleanup.call_args.args[0], ["docker", "--host", "unix:///var/run/docker.sock", "rm", "--force", name])

    def test_outbox_verification_records_complete_counts(self):
        result = verify.outbox_result("Outbox verified: 3 observations, 2 encrypted evidence records.\n", 3)
        self.assertEqual(result, {"observations": 3, "encrypted_evidence": 2, "key_pairing": "verified"})

    def test_keyring_verification_uses_private_env_files_only(self):
        hub, node = self.root / "hub.env", self.root / "node.env"
        with mock.patch.object(verify, "command", return_value="ok") as invoke:
            verify.application("sha256:" + "a" * 64, self.root, node,
                               ["outbox-verify", "--control-database", "/restore/control/control.db"], 10, keyring_env=hub)
        args = invoke.call_args.args[0]
        files = [args[i + 1] for i, value in enumerate(args) if value == "--env-file"]
        self.assertEqual(files, [str(hub), str(node)])
        self.assertIn("--control-database", args)

    def test_control_schema8_requires_key_history_table(self):
        path = self.root / "control.db"
        with closing(sqlite3.connect(path)) as writer:
            writer.executescript("PRAGMA user_version=8;CREATE TABLE audit(id);CREATE TABLE events(id);CREATE TABLE nodes(id);")
            with self.assertRaisesRegex(support.BackupError, "missing_evidence_key_history"):
                support.db_summary(path, "control")
            writer.execute("CREATE TABLE node_evidence_key_history(node_id,retired_version,wrapped_key,retired_at)")
            writer.commit()
        self.assertEqual(support.db_summary(path, "control")["user_version"], 8)

    def test_old_layout_cannot_impersonate_merged_or_future_control_schema(self):
        path = self.root / "control.db"
        with closing(sqlite3.connect(path)) as writer:
            writer.executescript("""
                CREATE TABLE audit(id);
                CREATE TABLE events(id);
                CREATE TABLE nodes(id);
                CREATE TABLE node_evidence_key_history(node_id);
                PRAGMA user_version=22;
            """)
            with self.assertRaisesRegex(support.BackupError, "incomplete_control_schema"):
                support.db_summary(path, "control")
            writer.execute(f"PRAGMA user_version={support.MAX_CONTROL_SCHEMA + 1}")
            with self.assertRaisesRegex(support.BackupError, "unsupported_control_schema"):
                support.db_summary(path, "control")

    def go_control_23_layout(self):
        # Use the authoritative Go declarations for the fixture. The Python
        # validation must independently recognize their indexes and schema.
        store = Path(__file__).resolve().parents[1] / "internal" / "store"
        ddl = []
        for file, name in (("case_assignments.go", "caseAssignmentSchema"),
                           ("evidence_access.go", "evidenceAccessSchema")):
            source = (store / file).read_text(encoding="utf-8")
            match = re.search(r"const " + name + r" = `([^`]+)`", source, re.DOTALL)
            self.assertIsNotNone(match, name)
            ddl.append(match[1])
        return "\n".join(ddl)

    def control_layout_fixture(self, name, version=23, layout=None):
        path = self.root / (name + ".db")
        with closing(sqlite3.connect(path)) as writer:
            # The legacy inventory is intentionally skeletal. These are
            # backup metadata fixtures, not runnable control applications.
            writer.executescript("""
                CREATE TABLE audit(id);
                CREATE TABLE events(id);
                CREATE TABLE nodes(id);
                CREATE TABLE node_evidence_key_history(node_id);
                CREATE TABLE requests(id);
                CREATE TABLE event_evidence(id);
                CREATE TABLE recovery_pair (
                    id INTEGER PRIMARY KEY CHECK(id=1),
                    commit_id TEXT NOT NULL,
                    writing INTEGER NOT NULL DEFAULT 0
                );
                CREATE TABLE siem_stream(id);
                CREATE TABLE siem_offsets(id);
                CREATE TABLE credential_links(id);
                CREATE TABLE workflow_revision(id);
                CREATE TABLE workflow_handoff_revocations(id);
                CREATE TABLE investigation_cases(id TEXT PRIMARY KEY);
                CREATE TABLE investigation_case_advisory_reviews(id);
                INSERT INTO audit VALUES (1);
                INSERT INTO events VALUES (1),(2);
                INSERT INTO nodes VALUES (1);
            """)
            if version >= 23:
                writer.executescript(self.go_control_23_layout() if layout is None else layout)
            writer.execute(f"PRAGMA user_version={version}")
            writer.commit()
        return path

    def test_control_schema22_predecessor_remains_supported(self):
        path = self.control_layout_fixture("predecessor", version=22)
        self.assertEqual(support.db_summary(path, "control"), {
            "user_version": 22, "counts": {"audit": 1, "events": 2, "nodes": 1},
        })

    def test_control_schema23_snapshot_preserves_new_layout_and_rows(self):
        source = self.control_layout_fixture("complete")
        with closing(sqlite3.connect(source)) as writer:
            writer.executescript("""
                INSERT INTO investigation_cases VALUES ('case-synthetic');
                INSERT INTO investigation_case_assignments VALUES ('case-synthetic',1,'operator-a','open',1);
                INSERT INTO investigation_case_assignment_history VALUES (
                    'case-synthetic',1,'operation-synthetic','operator-a','claim','operator-a','open',1);
                INSERT INTO evidence_access_requests
                    (id,requester,session_ref,resource,object_id,reason,state,requested,expires,version)
                    VALUES ('request-synthetic','operator-a','session-synthetic','session','event-synthetic',
                            'synthetic review','pending',1,2,1);
            """)
            writer.commit()
        expected = {"user_version": 23, "counts": {"audit": 1, "events": 2, "nodes": 1}}
        before = source.read_bytes()
        self.assertEqual(support.db_summary(source, "control"), expected)
        target = self.root / "complete-snapshot.db"
        self.assertEqual(support.snapshot(source, target, "control"), expected)
        self.assertEqual(source.read_bytes(), before)
        with closing(sqlite3.connect(target)) as copied:
            self.assertEqual(copied.execute("SELECT owner,version FROM investigation_case_assignments").fetchall(),
                             [("operator-a", 1)])
            self.assertEqual(copied.execute("SELECT action,version FROM investigation_case_assignment_history").fetchall(),
                             [("claim", 1)])
            self.assertEqual(copied.execute("SELECT state,version FROM evidence_access_requests").fetchall(),
                             [("pending", 1)])

    def pair_control_fixture(self, path):
        # Extract the guard template independently from the Go writer. This
        # catches drift between the actual persisted SQL and the backup check.
        replica = Path(__file__).resolve().parents[1] / "internal" / "store" / "replica.go"
        source = replica.read_text(encoding="utf-8")
        match = re.search(r"guard := fmt.Sprintf\(`(CREATE TRIGGER [^`]+)`", source, re.DOTALL)
        self.assertIsNotNone(match)
        tables = (
            "investigation_case_assignments",
            "investigation_case_assignment_history",
            "evidence_access_requests",
        )
        with closing(sqlite3.connect(path)) as writer:
            writer.execute("INSERT INTO recovery_pair(id,commit_id) VALUES(1,'synthetic')")
            for table in tables:
                for action in ("INSERT", "UPDATE", "DELETE"):
                    writer.execute(match[1] % (
                        f'"protect_{action}_{table}"', action, f'"{table}"',
                    ))
            writer.commit()

    def test_control_schema23_snapshot_preserves_paired_writer_guards(self):
        source = self.control_layout_fixture("paired")
        self.pair_control_fixture(source)
        before = source.read_bytes()
        target = self.root / "paired-snapshot.db"
        expected = {"user_version": 23, "counts": {"audit": 1, "events": 2, "nodes": 1}}
        self.assertEqual(support.snapshot(source, target, "control"), expected)
        self.assertEqual(source.read_bytes(), before)
        self.assertEqual(support.db_summary(target, "control"), expected)
        with closing(sqlite3.connect(target)) as copied:
            self.assertEqual(copied.execute(
                "SELECT count(*) FROM sqlite_schema WHERE type='trigger'"
            ).fetchone()[0], 9)

    def test_control_schema23_rejects_inconsistent_paired_writer_guards(self):
        guard = "protect_INSERT_investigation_case_assignments"
        for name in ("missing", "changed", "extra", "unpaired"):
            with self.subTest(name=name):
                path = self.control_layout_fixture("paired-" + name)
                self.pair_control_fixture(path)
                with closing(sqlite3.connect(path)) as writer:
                    if name == "missing":
                        writer.execute("DROP TRIGGER " + guard)
                    elif name == "changed":
                        sql = writer.execute("SELECT sql FROM sqlite_schema WHERE name=?", (guard,)).fetchone()[0]
                        writer.execute("DROP TRIGGER " + guard)
                        writer.execute(sql.replace("protected control writer required", "unexpected message"))
                    elif name == "extra":
                        writer.execute("""CREATE TRIGGER unexpected_review AFTER INSERT
 ON investigation_case_assignments BEGIN SELECT 1; END""")
                    else:
                        writer.execute("DELETE FROM recovery_pair")
                    writer.commit()
                with self.assertRaisesRegex(support.BackupError, "incomplete_control_schema"):
                    support.db_summary(path, "control")

    def test_control_schema23_requires_new_and_baseline_tables(self):
        for table in ("investigation_case_assignments", "investigation_case_assignment_history",
                      "evidence_access_requests", "workflow_revision"):
            with self.subTest(table=table):
                path = self.control_layout_fixture("missing-" + table)
                with closing(sqlite3.connect(path)) as writer:
                    writer.execute("DROP TABLE " + table)
                    writer.commit()
                with self.assertRaisesRegex(support.BackupError, "incomplete_control_schema"):
                    support.db_summary(path, "control")

    def test_control_schema23_requires_new_explicit_indexes(self):
        for index in ("case_assignments_owner", "evidence_access_expiry"):
            with self.subTest(index=index):
                path = self.control_layout_fixture("missing-" + index)
                with closing(sqlite3.connect(path)) as writer:
                    writer.execute("DROP INDEX " + index)
                    writer.commit()
                with self.assertRaisesRegex(support.BackupError, "incomplete_control_schema"):
                    support.db_summary(path, "control")

    def test_control_schema23_rejects_changed_keys_columns_and_index_definitions(self):
        layout = self.go_control_23_layout()
        replacements = (
            ("assignment-pk", "case_id TEXT PRIMARY KEY REFERENCES", "case_id TEXT REFERENCES"),
            ("history-pk", "\n PRIMARY KEY(case_id,version),", ""),
            ("history-unique", ",\n UNIQUE(case_id,operation_id)", ""),
            ("request-pk", " id TEXT PRIMARY KEY,", " id TEXT,"),
            ("request-unique", ",\n UNIQUE(session_ref,resource,object_id)", ""),
            ("request-column", "object_id TEXT NOT NULL, reason TEXT NOT NULL,", "object_id TEXT NOT NULL,"),
            ("assignment-check", "version INTEGER NOT NULL CHECK(version>=1)", "version INTEGER NOT NULL"),
            ("owner-index", "investigation_case_assignments(owner,status)", "investigation_case_assignments(status,owner)"),
            ("expiry-index", "evidence_access_requests(expires)", "evidence_access_requests(requested)"),
        )
        for name, expected, replacement in replacements:
            with self.subTest(name=name):
                self.assertIn(expected, layout)
                altered = layout.replace(expected, replacement, 1)
                path = self.control_layout_fixture("wrong-" + name, layout=altered)
                with self.assertRaisesRegex(support.BackupError, "incomplete_control_schema"):
                    support.db_summary(path, "control")

    def test_future_schema_rejects_even_complete_23_layout(self):
        path = self.control_layout_fixture("future", version=24)
        with self.assertRaisesRegex(support.BackupError, "unsupported_control_schema"):
            support.db_summary(path, "control")

    def test_outbox_without_evidence_does_not_claim_key_pairing(self):
        for observations in (0, 3):
            result = verify.outbox_result(
                f"Outbox verified: {observations} observations, 0 encrypted evidence records.\n"
                "No encrypted evidence was available; key pairing could not be verified.\n", observations)
            self.assertEqual(result["observations"], observations)
            self.assertEqual(result["encrypted_evidence"], 0)
            self.assertEqual(result["key_pairing"], "not_tested")

    def test_outbox_verifier_inconsistent_or_unrecognized_output_fails(self):
        for output, expected in (
            ("", 0),
            ("Outbox verified: 0 observations, 0 encrypted evidence records.", 0),
            ("Outbox verified: 2 observations, 3 encrypted evidence records.", 2),
            ("Outbox verified: 3 observations, 2 encrypted evidence records.", 4),
            ("Outbox verified: 3 observations, 2 encrypted evidence records.\nUnexpected output", 3),
        ):
            with self.assertRaises(support.BackupError):
                verify.outbox_result(output, expected)

    def test_public_ai_uses_the_supported_outbox_schema(self):
        path = self.root / "public-ai.db"
        with closing(sqlite3.connect(path)) as db:
            db.execute("CREATE TABLE outbox(id TEXT,payload TEXT,created REAL)")
            db.execute("INSERT INTO outbox VALUES('one','{}',1)")
            db.commit()
        self.assertEqual(support.db_summary(path, "public-ai")["counts"], {"outbox": 1})

    def test_manifest_database_topology_is_exactly_four_or_five_services(self):
        for services in (support.CORE_SERVICES, support.CORE_SERVICES | support.OPTIONAL_SERVICES):
            selected = support.database_services(services)
            manifest = {"databases": {name: {} for name in selected},
                        "volumes": {name: name + "-data" for name in selected},
                        "files": {"databases/" + name + ".db": {} for name in selected}}
            self.assertEqual(set(verify.manifest_databases(manifest)), set(services))
        for services in (support.CORE_SERVICES - {"control"},
                         support.CORE_SERVICES | {"trials"},
                         support.CORE_SERVICES | support.OPTIONAL_SERVICES | {"extra"}):
            with self.assertRaisesRegex(support.BackupError, "supported_service_topology_required"):
                support.database_services(services)
        selected = support.database_services(support.CORE_SERVICES | support.OPTIONAL_SERVICES)
        manifest = {"databases": {name: {} for name in selected},
                    "volumes": {name: name + "-data" for name in selected},
                    "files": {"databases/" + name + ".db": {} for name in selected}}
        manifest["volumes"].pop("public-ai")
        with self.assertRaisesRegex(support.BackupError, "backup_service_topology_mismatch"):
            verify.manifest_databases(manifest)
        manifest["volumes"]["public-ai"] = "public-ai-data"
        manifest["files"]["databases/unknown.db"] = {}
        with self.assertRaisesRegex(support.BackupError, "database_inventory_mismatch"):
            verify.manifest_databases(manifest)
        self.assertEqual(verify.outbox_services_for(support.database_services(support.CORE_SERVICES)),
                         ("sensor", "terminal"))
        self.assertEqual(verify.outbox_services_for(selected),
                         ("sensor", "terminal", "public-ai"))

    def test_readonly_source_rejects_updates(self):
        path = self.root / "readonly.db"
        with closing(sqlite3.connect(path)) as db:
            db.execute("CREATE TABLE outbox(id TEXT,payload TEXT)")
        with closing(support.sqlite_ro(path)) as db:
            with self.assertRaises(sqlite3.OperationalError):
                db.execute("INSERT INTO outbox VALUES('id','payload')")

    def _complete_backup(self, include_public_ai: bool, invalid_public_ai_scenario: bool = False):
        profile = "with-public-ai" if include_public_ai else "four-service"
        install = self.root / ("install-" + profile)
        install.mkdir(mode=0o700)
        (install / "backups").mkdir(mode=0o700)
        (install / "deploy").mkdir(mode=0o700)
        (install / "deploy" / "compose.yaml").write_text("synthetic fixture")
        scene = install / "secrets" / "scenario-v1"
        scene.mkdir(mode=0o700, parents=True)
        for name in ("hub.env", "node.env", "aidecoy.env"):
            (install / "secrets" / name).write_text("TEST=synthetic-secret\n")
        for name in ("bundle.json", "gateway.json", "spec.json"):
            (scene / name).write_text("{}")
        (install / "release.env").write_text("TEST=fixture\n")
        roots, services = {}, {}
        selected = support.database_services(
            support.CORE_SERVICES | (support.OPTIONAL_SERVICES if include_public_ai else frozenset())
        )
        for service, filename in selected.items():
            root = self.root / service
            root.mkdir(mode=0o700)
            roots[service] = root
            with closing(sqlite3.connect(root / filename)) as db:
                if service == "control":
                    db.executescript("PRAGMA user_version=7;CREATE TABLE audit(id);CREATE TABLE events(id);CREATE TABLE nodes(id);")
                elif service == "aidecoy":
                    db.executescript("CREATE TABLE journal_meta(id,version,capacity);INSERT INTO journal_meta VALUES(1,1,100);CREATE TABLE journal_events(id);")
                else:
                    db.execute("CREATE TABLE outbox(id,payload,created)")
                    if service == "public-ai":
                        db.execute("INSERT INTO outbox VALUES('public-ai-event','{}',1)")
                db.commit()
            services[service] = {"service": service, "running": True, "image_id": "sha256:" + "a" * 64, "mounts": []}
            if service in ("control", "terminal", "public-ai", "aidecoy"):
                destination = "/scenario/gateway.json" if service == "aidecoy" else "/scenario"
                source = scene / "gateway.json" if service == "aidecoy" else scene
                if service == "public-ai" and invalid_public_ai_scenario:
                    source = scene.parent / "different-scenario"
                services[service]["mounts"].append({"Destination": destination,
                    "Type": "bind", "RW": False, "Source": str(source)})
        (roots["terminal"] / "ssh_host_ed25519_key").write_text("synthetic key fixture")
        args = SimpleNamespace(project="fixture", skip_admin_tls=True, timeout=5)
        with mock.patch.object(production, "inspect_project", return_value=services):
            with mock.patch.object(production, "data_volume", side_effect=lambda c: (roots[c["service"]], c["service"] + "-data")):
                with mock.patch("sys.stdout", new_callable=io.StringIO):
                    if invalid_public_ai_scenario:
                        with self.assertRaisesRegex(support.BackupError, "scenario_mount_mismatch"):
                            production.produce_locked(args, install, install / "backups")
                        return None
                    final = production.produce_locked(args, install, install / "backups")
        manifest = support.read_manifest(final)
        self.assertEqual(manifest["scenario_directory"], "secrets/scenario-v1")
        self.assertEqual(set(manifest["databases"]), set(selected))
        self.assertEqual(set(manifest["volumes"]), set(selected))
        self.assertEqual(
            verify.manifest_databases(manifest),
            selected,
        )
        self.assertIn("hostkeys/ssh_host_ed25519_key", manifest["files"])
        self.assertIn("secrets/scenario-v1/bundle.json", manifest["files"])
        self.assertFalse(any(path.name.startswith(".incomplete") for path in (install / "backups").iterdir()))
        return manifest

    def test_complete_four_database_backup_manifest_and_scene(self):
        manifest = self._complete_backup(include_public_ai=False)
        self.assertEqual(set(manifest["databases"]), set(support.CORE_SERVICES))

    def test_complete_five_database_backup_includes_public_ai_outbox(self):
        manifest = self._complete_backup(include_public_ai=True)
        self.assertEqual(set(manifest["databases"]),
                         set(support.CORE_SERVICES | support.OPTIONAL_SERVICES))
        self.assertIn("public-ai", manifest["databases"])
        self.assertIn("databases/public-ai.db", manifest["files"])
        self.assertEqual(manifest["databases"]["public-ai"]["counts"]["outbox"], 1)

    def test_public_ai_requires_the_same_readonly_scenario_mount(self):
        self.assertIsNone(self._complete_backup(include_public_ai=True, invalid_public_ai_scenario=True))


if __name__ == "__main__":
    unittest.main(verbosity=2)
