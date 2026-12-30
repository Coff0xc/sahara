"""Private Windows/Unix loopback rehearsal. No existing server, service, or data directory is accepted."""
import argparse
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import time
import uuid

if __package__:
    from .test_regional_postgres import (
        HOST, ROOT, USER, WINDOWS, local_directory, new_private_root, private_diagnostics_directory,
        retain_server_diagnostics, temporary_postgres,
    )
else:
    from test_regional_postgres import (
        HOST, ROOT, USER, WINDOWS, local_directory, new_private_root, private_diagnostics_directory,
        retain_server_diagnostics, temporary_postgres,
    )


def require(ok, reason):
    if not ok:
        raise RuntimeError(reason)


def until(read, reason, seconds=30):
    deadline = time.monotonic() + seconds
    while not read():
        require(time.monotonic() < deadline, reason)
        time.sleep(0.075)


class Pair:
    def __init__(self, binary, env):
        self.bin = local_directory(binary)
        self.env = env
        self.root = new_private_root(env)
        self.identity = self.root.stat()
        self.live = {}
        self.ports = {}
        self.history = None
        self.synced = {}
        self.program = self.root / ("switch.test.exe" if WINDOWS else "switch.test")

    def compile(self):
        subprocess.run(["go", "test", "-c", "-mod=readonly", "-o", str(self.program), "./internal/regional"],
                       cwd=ROOT, env=self.env, check=True, timeout=180)

    def run(self, name, *args, check=True, server=False):
        exe = self.bin / (name + (".exe" if WINDOWS else ""))
        require(exe.is_file() and not exe.is_symlink(), "missing tool " + name)
        # The password is ephemeral, and absent from command lines, configs and reports.
        env = dict(self.env, PGPASSWORD=self.env["SAHARA_TEST_PG_PASSWORD"], PGSSLMODE="disable",
                   PGCONNECT_TIMEOUT="4", PGAPPNAME="shadow_lab")
        with (self.root / "operations.log").open("ab") as log:
            return subprocess.run([str(exe), *args], cwd=self.root, env=env, stdin=subprocess.DEVNULL,
                                  stdout=log if server else subprocess.PIPE, stderr=log, check=check, timeout=90)

    def sql(self, label, query):
        return self.run("psql", "-X", "-qAt", "-w", "-h", HOST, "-p", self.ports[label], "-U", USER,
                        "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", query).stdout.strip().decode("ascii")

    def config(self, label, setting):
        with (local_directory(self.root / label) / "postgresql.conf").open("a", encoding="ascii") as f:
            f.write("\n" + setting + "\n")

    def upstream(self, label, source):
        self.synced = {k: v for k, v in self.synced.items() if k[1] != label}
        info = ""
        if source:
            info = f"host={HOST} port={self.ports[source]} user={USER} sslmode=disable connect_timeout=3 application_name=sahara_replica"
        self.config(label, f"primary_conninfo = '{info}'")
        if label in self.live:
            require(self.sql(label, "SELECT pg_reload_conf()") == "t", "reload failed")

    def new(self, label, source=None):
        require(label not in self.ports and not (self.root / label).exists(), "not a fresh destination")
        port = self.ports[source] if source else self.env["SAHARA_TEST_PG_PORT"]
        self.run("pg_basebackup", "-w", "-h", HOST, "-U", USER, "-p", port, "-X", "stream",
                 "-c", "fast", "-D", label)
        with socket.socket() as sock:
            sock.bind((HOST, 0))
            self.ports[label] = str(sock.getsockname()[1])
            require(sum(p == self.ports[label] for p in self.ports.values()) == 1, "port collision")
            self.config(label, f"listen_addresses='{HOST}'\nport={self.ports[label]}\n"
                        "hot_standby=on\nwal_keep_size='32MB'\nwal_retrieve_retry_interval='250ms'")
        self.upstream(label, source)
        if source:
            (self.root / label / "standby.signal").touch(exist_ok=False)
        self.start(label)

    def start(self, label):
        data = local_directory(self.root / label)
        self.live[label] = data.stat()
        self.run("pg_ctl", "start", "-D", label, "-w", "-t", "45", "-l", label + ".log", server=True)
        pid = (data / "postmaster.pid").read_bytes().splitlines()
        require(len(pid) >= 8 and pid[3].decode() == self.ports[label] and pid[5].decode() == HOST,
                "unexpected postmaster")
        require(self.sql(label, "SELECT 1") == "1", "server not ready")

    def stopped(self, label):
        data = local_directory(self.root / label)
        return (self.run("pg_ctl", "status", "-D", label, check=False).returncode == 3
                and not (data / "postmaster.pid").exists())

    def stop(self, label, mode="fast"):
        data = local_directory(self.root / label)
        require(os.path.samestat(data.stat(), self.live[label]), "database identity changed")
        if not self.stopped(label):
            self.run("pg_ctl", "stop", "-m", mode, "-w", "-t", "45", "-D", label)
        require(self.stopped(label), "postmaster still running")
        del self.live[label]

    def catch_up(self, primary, standby):
        until(lambda: self.sql(standby, "SELECT count(*) FROM pg_stat_wal_receiver WHERE status='streaming'") == "1",
              "no streaming receiver")
        lsn = self.sql(primary, "SELECT pg_current_wal_flush_lsn()")
        require(all(c in "0123456789ABCDEF/" for c in lsn) and lsn.count("/") == 1, "unexpected LSN")
        until(lambda: self.sql(standby, f"SELECT pg_last_wal_replay_lsn()>='{lsn}'::pg_lsn") == "t", "standby behind")
        self.synced[primary, standby] = lsn
        return lsn

    def call(self, label, phase, cut=None, witness=""):
        if phase != "inspect":
            self.synced = {k: v for k, v in self.synced.items() if k[0] != label}
        env = dict(self.env, SAHARA_REHEARSAL_PHASE=phase, SAHARA_TEST_PG_PORT=self.ports[label])
        result = subprocess.run([str(self.program), "-test.run=^TestRegionalSwitch$", "-test.timeout=20s"],
                                env=dict(env, TEMP=str(self.root), TMP=str(self.root), TMPDIR=str(self.root)),
                                cwd=ROOT / "internal" / "regional",
                                input=json.dumps({"Cut": cut, "Witness": witness, "History": self.history}).encode(),
                                stdout=subprocess.PIPE, stderr=subprocess.STDOUT, timeout=30)
        # Retain the actual helper output for every phase, including the
        # deliberately terminated control process. Private HISTORY witness
        # bodies stay in the isolated comparison process.
        out = result.stdout.replace(self.env["SAHARA_TEST_PG_PASSWORD"].encode(), b"[redacted]")
        log = b"\n".join(line for line in out.splitlines() if not line.startswith(b"HISTORY "))
        with (self.root / "helper-steps.log").open("ab") as output:
            output.write(f"--- {label} {phase} exit={result.returncode} ---\n".encode("ascii"))
            output.write(log + b"\n")
        if phase == "controller-exit":
            require(result.returncode == 43, "postcommit exit missing")
            return
        if result.returncode:
            (self.root / "helper-failure.log").write_bytes(log)
            raise RuntimeError("regional phase failed: " + phase)
        if phase == "seed":
            pins = [line[8:] for line in result.stdout.splitlines() if line.startswith(b"HISTORY ")]
            require(len(pins) == 1, "missing historical witness")
            self.history = json.loads(pins[0])
        lines = [line[4:] for line in result.stdout.splitlines() if line.startswith(b"CUT ")]
        require(len(lines) == 1, "no verified cut")
        return json.loads(lines[0])

    def promote(self, old, candidate, expected, phase):
        require(old not in self.live and self.stopped(old), "old primary not isolated")
        lsn = self.synced.pop((old, candidate), None)
        require(candidate in self.live and lsn, "no verified WAL position for this pair")
        require(self.sql(candidate, f"SELECT pg_is_in_recovery() AND pg_last_wal_replay_lsn()>='{lsn}'::pg_lsn") == "t",
                "candidate has not replayed the witnessed position")
        require(self.call(candidate, "inspect") == expected, "standby differs from witness")
        fence = str(uuid.uuid4())
        self.run("pg_ctl", "promote", "-D", candidate, "-w", "-t", "30")
        require(self.sql(candidate, "SELECT pg_is_in_recovery()") == "f" and self.stopped(old), "promotion not exclusive")
        return self.call(candidate, phase, expected, fence), fence

    def round(self, index):
        a, b, back = (f"r{index}{suffix}" for suffix in ("a", "b", "back"))
        self.history = None
        self.new(a)
        seed = self.call(a, "seed")
        self.new(b, a)
        initial = self.catch_up(a, b)
        require(self.call(b, "inspect") == seed, "seed did not replicate")
        self.stop(b)
        outage = self.call(a, "replica-down", seed)
        self.start(b)
        replica = self.catch_up(a, b)
        require(self.call(b, "inspect") == outage, "standby restart mismatch")
        # Interrupt only this standby's WAL connection. Never alter host networking.
        self.upstream(b, None)
        until(lambda: self.sql(b, "SELECT count(*) FROM pg_stat_wal_receiver") == "0", "receiver did not detach")
        self.call(a, "controller-exit", outage)
        restored = self.call(a, "recover")
        require(restored["summary"]["Events"] == 3 and self.call(b, "inspect") == outage and restored != outage,
                "missing replication gap")
        self.upstream(b, a)
        applied = self.catch_up(a, b)
        require(self.call(b, "inspect") == restored, "recovered cut mismatch")
        started = time.monotonic()
        self.stop(a, "immediate")
        taken, witness = self.promote(a, b, restored, "takeover")
        elapsed = round((time.monotonic() - started) * 1000)
        # Rebuild the original logical location as a standby, in a new
        # directory. Never restart the divergent old data as a writer.
        self.new(back, b)
        self.catch_up(b, back)
        require(self.call(back, "inspect") == taken, "rejoin mismatch")
        frozen = self.call(b, "freeze", taken)
        returned_lsn = self.catch_up(b, back)
        started = time.monotonic()
        self.stop(b)
        returned, return_witness = self.promote(b, back, frozen, "return")
        reverse_ms = round((time.monotonic() - started) * 1000)
        require(self.stopped(a) and self.stopped(b), "obsolete process found")
        self.stop(back)
        history = dict(self.history["Report"])
        claim = self.history["Claim"]
        claim_table = self.history["Manifest"]["tables"]["review_readonly_claims"]
        history["claim_history"] = dict(rows=claim_table["rows"], sha256=claim_table["sha256"],
                                        generation=claim["Generation"], active=claim["Active"] == 1)
        return dict(round=index, primary_fault="immediate", replica_restart=True, control_exit=43,
                    gap="WAL receiver stopped; stale cut excluded", source_stopped=True,
                    rebuild="fresh physical standby; WAL delta replayed", takeover_ms=elapsed, return_ms=reverse_ms,
                    takeover_witness=witness, return_witness=return_witness,
                    replayed_lsn=[initial, replica, applied, returned_lsn],
                    history=history, cuts=[seed, outage, restored, taken, frozen, returned], passed=True)

    def close(self, passed, diagnostics_dir=None):
        require(os.path.samestat(self.identity, local_directory(self.root).stat()), "lab directory changed")
        failure = None
        try:
            for label in reversed(list(self.live)):
                try:
                    self.stop(label)
                except BaseException as exc:
                    if failure is None:
                        failure = exc
            require(os.path.samestat(self.identity, local_directory(self.root).stat()), "lab directory changed")
            if diagnostics_dir is not None:
                names = ("operations.log", "helper-steps.log", "helper-failure.log", *(label + ".log" for label in self.ports))
                retain_server_diagnostics(self.root, diagnostics_dir, names, self.env["SAHARA_TEST_PG_PASSWORD"])
            if failure is not None:
                raise failure
            if passed:
                shutil.rmtree(self.root)
        finally:
            if self.root.exists():
                print("Private diagnostic files retained at", self.root, file=sys.stderr)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--bin", type=Path, required=True)
    parser.add_argument("--rounds", type=int, choices=(1, 2, 3), default=3)
    parser.add_argument("--diagnostics-dir", type=Path, help="existing private local directory for redacted process logs")
    args = parser.parse_args()
    diagnostics_dir = private_diagnostics_directory(args.diagnostics_dir) if args.diagnostics_dir else None
    with temporary_postgres(args.bin, replication=True, diagnostics_dir=diagnostics_dir) as env:
        h = Pair(args.bin, env)
        ok = False
        try:
            h.compile()
            for i in range(1, args.rounds+1):
                print(json.dumps(h.round(i), sort_keys=True), flush=True)
            ok = True
        finally:
            h.close(ok, diagnostics_dir)


if __name__ == "__main__":
    main()
