"""Rehearse the internal activity authority on disposable loopback PostgreSQL.

Uses the existing physical WAL isolation harness. No installed database,
network target, visitor event, or external action is part of this contract.
"""

import argparse
import json
from pathlib import Path
import subprocess
import time

if __package__:
    from .test_regional_ha import Pair, require, until
    from .test_regional_postgres import ROOT, private_diagnostics_directory, temporary_postgres
else:
    from test_regional_ha import Pair, require, until
    from test_regional_postgres import ROOT, private_diagnostics_directory, temporary_postgres


class ActivityPair(Pair):
    def compile(self):
        with (self.root / "operations.log").open("ab") as log:
            subprocess.run(["go", "test", "-c", "-mod=readonly", "-o", str(self.program), "./internal/control"],
                           cwd=ROOT, env=self.env, check=True, timeout=180, stdout=log, stderr=log)

    def call(self, label, phase, cut=None, witness=""):
        if phase not in ("inspect", "stale"):
            self.synced = {k: v for k, v in self.synced.items() if k[0] != label}
        # Each process uses the same private signed local control database but
        # only the fixed port of the particular disposable physical cluster.
        env = dict(self.env, SAHARA_ACTIVITY_PHASE=phase, SAHARA_ACTIVITY_ROOT=str(self.activity_root),
                   SAHARA_TEST_PG_PORT=self.ports[label], TEMP=str(self.root), TMP=str(self.root), TMPDIR=str(self.root))
        result = subprocess.run([str(self.program), "-test.run=^TestRegionalActivityPhysical$", "-test.timeout=40s"],
                                cwd=ROOT / "internal" / "control", env=env, stdin=subprocess.DEVNULL,
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=50)
        log = result.stdout.replace(self.env["SAHARA_TEST_PG_PASSWORD"].encode(), b"[redacted]")
        with (self.root / "helper-steps.log").open("ab") as output:
            output.write(f"--- {label} {phase} witness={witness} exit={result.returncode} ---\n".encode("ascii"))
            output.write(log + b"\n")
        if result.returncode:
            (self.root / "helper-failure.log").write_bytes(log)
            raise RuntimeError("activity helper failed: " + phase)
        proofs = [line[9:] for line in log.splitlines() if line.startswith(b"ACTIVITY ")]
        require(len(proofs) == 1, "no actual verified activity proof")
        return json.loads(proofs[0])

    def round(self, index):
        a, b, back = (f"r{index}{suffix}" for suffix in ("a", "b", "back"))
        self.activity_root = self.root / f"activity-r{index}"
        self.activity_root.mkdir(mode=0o700)
        self.new(a)
        seed = self.call(a, "seed")
        self.new(b, a)
        initial = self.catch_up(a, b)
        require(self.call(b, "inspect") == seed, "initial physical activity checkpoint differs")

        # Detach only the disposable standby's WAL receiver. The production
        # activity handler commits on the primary but cannot confirm locally.
        self.upstream(b, None)
        until(lambda: self.sql(b, "SELECT count(*) FROM pg_stat_wal_receiver") == "0", "receiver did not detach")
        postcommit = self.call(a, "postcommit")
        stale = self.call(b, "stale")
        require(stale["region"] == seed["region"] and stale["confirmed"] == postcommit["confirmed"],
                "stale standby is not the witnessed older physical prefix")
        self.upstream(b, a)
        applied = self.catch_up(a, b)
        require(self.call(b, "inspect") == postcommit, "postcommit receipt not physically replayed")

        started = time.monotonic()
        self.stop(a, "immediate")
        taken, witness = self.promote(a, b, postcommit, "takeover")
        elapsed = round((time.monotonic() - started) * 1000)
        # The next signed local intent exists before any regional commit.
        # Rebuild a fresh physical standby, never reuse the divergent disk.
        precommit = self.call(b, "precommit")
        self.new(back, b)
        returned_lsn = self.catch_up(b, back)
        require(self.call(back, "inspect") == precommit, "rebuild differs from signed preparation")
        started = time.monotonic()
        self.stop(b, "immediate")
        returned, reverse_witness = self.promote(b, back, precommit, "return")
        reverse_ms = round((time.monotonic() - started) * 1000)
        require(self.stopped(a) and self.stopped(b), "obsolete postmaster still present")
        self.stop(back)
        return dict(round=index, passed=True, primary_fault="immediate", return_fault="immediate",
                    source_stopped=True, stale_prefix_rejected=True, rebuilt=True, field_verified=False,
                    takeover_ms=elapsed, return_ms=reverse_ms, takeover_witness=witness,
                    return_witness=reverse_witness, replayed_lsn=[initial, applied, returned_lsn],
                    seed=seed, postcommit=postcommit, stale=stale, takeover=taken, precommit=precommit, returned=returned)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--bin", type=Path, required=True)
    parser.add_argument("--rounds", type=int, choices=(1, 2, 3), default=3)
    parser.add_argument("--diagnostics-dir", type=Path)
    args = parser.parse_args()
    diagnostics = private_diagnostics_directory(args.diagnostics_dir) if args.diagnostics_dir else None
    with temporary_postgres(args.bin, replication=True, diagnostics_dir=diagnostics) as env:
        harness = ActivityPair(args.bin, env)
        passed = False
        try:
            harness.compile()
            for index in range(1, args.rounds + 1):
                print(json.dumps(harness.round(index), sort_keys=True), flush=True)
            passed = True
        finally:
            harness.close(passed, diagnostics)


if __name__ == "__main__":
    main()
