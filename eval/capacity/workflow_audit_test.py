"""Synthetic protocol fixtures, independent of the private benchmark folder."""

import hashlib
import importlib.util
import tempfile
import unittest
from pathlib import Path

spec = importlib.util.spec_from_file_location(
    "workflow_audit", Path(__file__).with_name("workflow_audit.py")
)
audit = importlib.util.module_from_spec(spec)
spec.loader.exec_module(audit)


def build(root, regression=0, hot=100, changed=101):
    hashes = []
    for side in ["before", "after"]:
        content = b"fixture-" + side.encode()
        (root / f"final-{side}.test.exe").write_bytes(content)
        hashes.append(hashlib.sha256(content).hexdigest())
    for disk, drive in enumerate("CD"):
        summary = list(hashes)
        for i, (pair, mode, side) in enumerate(audit.SCHEDULE):
            tag = f"fix-{drive}-{pair}-{mode}-{side}"
            summary.append(f"2026-12-29T{disk + 1:02}:{i:02}:00+00:00 {tag} other=[]")
            pages = mode == "pages"
            fixed = mode in ("steady", "changing")
            base = "BenchmarkWorkflow" + (
                "Pages" if pages else "PageFixed" if fixed else "PageGeneration"
            )
            lines = [
                "goos: windows",
                "goarch: amd64",
                "pkg: github.com/Coff0xc/sahara/eval/capacity",
                "cpu: synthetic",
                base,
            ]
            prefix = "    workflow_" + ("pages" if pages else "fixed") + "_test.go:12: "
            cold = 9000 + i + 100 * disk
            for size in [100, 1000, 10000] if pages else [10000]:
                label = base + "/" + ("tasks-" + str(size) if pages else mode)
                lines += [label, prefix + "clock=QueryPerformanceCounter frequency_hz=10000000"]
                if not pages:
                    lines.append(
                        prefix + f"first_read_us={cold} sessions=10000 tasks=10000 risk_rows=40"
                    )
                    summary.append(lines[-1])
                if fixed:
                    lines += [
                        prefix + "target_writes_per_s=100 target_reads_per_s=10 acknowledged=1000 "
                        "validated_pages=100 events=11010 "
                        "actual_writes_per_s=100.000 max_dispatch_delay_us=0",
                        prefix + "store_starts=1000 store_commits=1000 ingress_items=1000 "
                        "ingress_batches=1000 mutex_ns=0 begin_ns=1 "
                        "apply_ns=2 manifest_ns=0 commit_ns=3",
                    ]
                    summary.extend(lines[-2:])
                    ack = 100 + (regression if i == 1 else 0)
                    payload = [("ack", ack, 1000), ("scheduled", ack, 1000), ("read", 333, 100)]
                elif pages:
                    payload = [("alternating", 70, 100), ("repeat", hot, 100)]
                else:
                    payload = [("changed", changed, 100)]
                result = label + "-4 1 10000000000 ns/op"
                for group, value, count in payload:
                    lines.append(
                        prefix
                        + group
                        + "_http_us_in_order=["
                        + " ".join([str(value)] * count)
                        + "]"
                    )
                    result += f" {value} {group}-median-us {value} {group}-p95-us"
                if pages:
                    lines.append(prefix + f"sessions=10000 tasks={size} first_http_us={cold}")
                    result += f" {cold} first-us"
                else:
                    result += " 4096 process-peak-B 1024 sample-heap-max-B"
                lines.append(result)
                summary.append(result)
            lines.append("PASS")
            summary.append("PASS")
            (root / (tag + ".log")).write_text("\n".join(lines), encoding="utf-8")
        (root / f"fix-{drive}.log").write_text("\n".join(summary), encoding="utf-8")
        (root / f"run-{drive}.log").write_text(
            "\n".join(summary) + f"\n2026-12-29T{disk + 1:02}:59:00+00:00", encoding="utf-8"
        )
    return hashes


class AuditTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.hashes = build(self.root)

    def test_frozen(self):
        r = audit.audit(self.root, *self.hashes)
        self.assertTrue(r["performance_pass"])
        self.assertEqual(r["raw_logs"], 22)
        self.assertTrue(audit.audit(self.root, *self.hashes, r["evidence_sha256"])["valid"])
        for pins in [self.hashes[::-1], self.hashes + ["f" * 64], self.hashes[:1]]:
            with self.assertRaises(ValueError):
                audit.audit(self.root, *pins)

    def test_no_cancellation_between_pairs(self):
        for options, valid in [
            ({"regression": 10}, True),
            ({"regression": 11}, False),
            ({"hot": 1001}, False),
            ({"changed": 30001}, False),
        ]:
            build(self.root, **options)
            self.assertEqual(audit.audit(self.root)["performance_pass"], valid)

    def test_corruption(self):
        for name, old, new in [
            ("fix-C-a-changing-after.log", "PASS", "status=404\nPASS"),
            ("fix-D-b-changing-before.log", "PASS", "FAIL"),
            ("fix-C-b-steady-before.log", "100 100]", "100]"),
            ("fix-C-b-steady-before.log", "100 ack-p95-us", "99 ack-p95-us"),
            ("fix-C-read-external-after.log", "101 changed-median-us", "91 changed-median-us"),
            ("fix-C-read-pages-after.log", "tasks=1000 ", "tasks=100 "),
            ("fix-D-read-tracked-after.log", "changed_http", "repeat_http"),
            ("fix-C-a-steady-after.log", "acknowledged=1000", "acknowledged=999"),
            ("run-C.log", "other=[]", "other=[go 1]"),
            ("fix-C.log", "a-steady-before", "b-steady-before"),
        ]:
            with self.subTest(name=name, old=old):
                p = self.root / name
                data = p.read_text(encoding="utf-8")
                self.assertIn(old, data)
                p.write_text(data.replace(old, new, 1), encoding="utf-8")
                with self.assertRaises(ValueError):
                    audit.audit(self.root)
                p.write_text(data, encoding="utf-8")

    def test_order_and_missing(self):
        for name in ("fix-D.log", "run-D.log"):
            p = self.root / name
            p.write_text(p.read_text().replace("a-steady-before", "b-steady-before"))
        with self.assertRaisesRegex(ValueError, "ABBA"):
            audit.audit(self.root)
        build(self.root)
        (self.root / "fix-C-read-pages-after.log").unlink()
        with self.assertRaises(ValueError):
            audit.audit(self.root)

    def test_identical_executables(self):
        (self.root / "final-before.test.exe").write_bytes(b"fixture-after")
        with self.assertRaisesRegex(ValueError, "identical"):
            audit.audit(self.root)

    def test_nearest_rank(self):
        self.assertEqual(audit.check_samples(list(range(1, 101)), "95", "50.9")["p95_us"], 95)
        with self.assertRaises(ValueError):
            audit.check_samples(list(range(1, 101)), "96", "50.9")


if __name__ == "__main__":
    unittest.main()
