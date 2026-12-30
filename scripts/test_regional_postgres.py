"""Run the regional contract on a disposable loopback PostgreSQL server.

python -B scripts/test_regional_postgres.py --bin ABSOLUTE_PATH_TO_PG_BIN [--smoke | --partitions]
Supply a trusted local installation. On Unix run as an unprivileged user.
No installed service, connection string or existing cluster is used.
"""

import argparse
from contextlib import contextmanager
import os
from pathlib import Path
import secrets
import shutil
import socket
import subprocess
import sys


ROOT = Path(__file__).resolve().parents[1]
WINDOWS = os.name == "nt"
HOST = "127.0.0.1"
USER = "sahara_lab"

# Mirror scripts/test-windows.ps1. Apply the private ACL at directory creation,
# before initdb writes either the temporary password file or any cluster data.
CREATE_PRIVATE = r"""
$ErrorActionPreference = 'Stop'
$root = [IO.DirectoryInfo]::new($env:SAHARA_LAB_ROOT)
if ($root.Exists) { throw 'Lab directory already exists.' }
$acl = [Security.AccessControl.DirectorySecurity]::new()
$acl.SetAccessRuleProtection($true, $false)
foreach ($sid in @([Security.Principal.WindowsIdentity]::GetCurrent().User,
                   [Security.Principal.SecurityIdentifier]::new('S-1-5-18'),
                   [Security.Principal.SecurityIdentifier]::new('S-1-5-32-544'))) {
    $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new(
        $sid, 'FullControl', 'ContainerInherit, ObjectInherit', 'None', 'Allow'))
}
[IO.FileSystemAclExtensions]::Create($root, $acl)
"""


def local_directory(path):
    path = Path(path)
    if not path.is_absolute() or str(path).startswith(("//", "\\\\")):
        raise ValueError("expected an absolute local directory")
    if WINDOWS:
        import ctypes
        if ctypes.windll.kernel32.GetDriveTypeW(path.anchor) not in (3, 6):
            raise ValueError("use a local fixed disk or RAM disk")
    if path.resolve(strict=True) != path or not path.is_dir():
        raise ValueError("use the canonical directory, without links")
    return path


def new_private_root(env):
    parent = local_directory(os.environ["TEMP"] if WINDOWS else os.getenv("TMPDIR", "/tmp"))
    if parent.is_relative_to(ROOT):
        raise ValueError("use a private temporary location outside the checkout")
    root = parent / ("sahara-regional-" + secrets.token_hex(16))
    if WINDOWS:
        subprocess.run(["pwsh", "-NoProfile", "-NonInteractive", "-Command", CREATE_PRIVATE],
                       env=dict(env, SAHARA_LAB_ROOT=str(root)), cwd=parent, check=True)
    else:
        root.mkdir(mode=0o700)
    return local_directory(root)


def diagnostic_bytes(path, password):
    if path.is_symlink():
        raise RuntimeError("unexpected PostgreSQL diagnostic file")
    if not path.exists():
        return None
    if not path.is_file():
        raise RuntimeError("unexpected PostgreSQL diagnostic file")
    with path.open("rb") as source:
        raw = source.read((8 << 20) + 1)
    if len(raw) > 8 << 20:
        raise RuntimeError("PostgreSQL diagnostic exceeds the retained log bound")
    return raw.replace(password.encode("ascii"), b"[redacted]")


def private_diagnostics_directory(path):
    folder = local_directory(path)
    if not WINDOWS and folder.stat().st_mode & 0o077:
        raise ValueError("diagnostic directory must be private")
    return folder


def retain_server_diagnostics(root, destination, names, password, *, prefix=""):
    """Retain only explicitly named diagnostic logs, outside the cluster."""
    folder = private_diagnostics_directory(destination)
    if folder.is_relative_to(root):
        raise ValueError("diagnostics must be retained outside the private cluster directory")
    for name in names:
        if Path(name).name != name or Path(prefix + name).name != prefix + name:
            raise ValueError("invalid diagnostic log name")
        raw = diagnostic_bytes(root / name, password)
        if raw is not None:
            with (folder / (prefix + name)).open("xb") as output:
                output.write(raw)


def emit_server_diagnostics(root, password):
    """Keep the isolated postmaster's diagnostics with the test output."""
    for name in ("launcher.log", "server.log"):
        raw = diagnostic_bytes(root / name, password)
        if raw is None:
            continue
        print(f"--- disposable PostgreSQL {name} ---", flush=True)
        sys.stdout.buffer.write(raw + b"\n")
        sys.stdout.buffer.flush()


@contextmanager
def temporary_postgres(bin_dir, *, replication=False, report_logs=False, diagnostics_dir=None):
    """Yield an environment only after this instance accepts a SCRAM login."""
    folder = local_directory(bin_dir)
    if diagnostics_dir is not None:
        diagnostics_dir = private_diagnostics_directory(diagnostics_dir)
    tools = {}
    for name in ("initdb", "pg_ctl", "postgres", "psql"):
        exe = folder / (name + ".exe" if WINDOWS else name)
        if not exe.is_file() or exe.is_symlink():
            raise ValueError(f"missing local executable {name}")
        tools[name] = str(exe)
    env = {k: v for k, v in os.environ.items()
           if not k.upper().startswith(("PG", "SAHARA_TEST_PG_", "DATABASE_URL"))}
    env.update(GOPROXY="off", GOSUMDB="off", GOWORK="off", GOTOOLCHAIN="local")
    root = new_private_root(env)
    root_identity = root.stat()
    data = root / "pgdata"
    pwfile = root / "bootstrap.pw"
    password = secrets.token_hex(32)
    started = False
    stopped = False

    def run(tool, *args, extra=None, check=True):
        # The Windows postmaster can inherit pg_ctl's pipe handles. Let the
        # launcher exit independently of the server and keep startup diagnostics
        # in this private directory for a failed launch.
        if tool == "pg_ctl" and args[0] == "start":
            with (root / "launcher.log").open("xb") as diag:
                return subprocess.run([tools[tool], *args], cwd=root, env=env, stdin=subprocess.DEVNULL,
                                      stdout=diag, stderr=diag, check=True, timeout=90)
        return subprocess.run([tools[tool], *args], cwd=root, env={**env, **(extra or {})},
                              stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                              check=check, timeout=90)

    try:
        try:
            with pwfile.open("xb") as out:
                out.write(password.encode("ascii") + b"\n")
            run("initdb", "-D", "pgdata", "-U", USER, "-E", "UTF8", "--locale=C",
                "--auth=scram-sha-256", "--pwfile=bootstrap.pw", "--no-instructions")
        finally:
            pwfile.unlink(missing_ok=True)
        local_directory(data)
        data_identity = data.stat()
        (data / "pg_hba.conf").write_text(
            f"host postgres {USER} {HOST}/32 scram-sha-256\n"
            + (f"host replication {USER} {HOST}/32 scram-sha-256\n" if replication else ""), encoding="ascii")
        with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
            sock.bind((HOST, 0))
            port = str(sock.getsockname()[1])
            with (data / "postgresql.conf").open("a", encoding="ascii") as cfg:
                cfg.write(f"\nlisten_addresses = '{HOST}'\nport = {port}\n"
                          "unix_socket_directories = ''\npassword_encryption = 'scram-sha-256'\n")
        # If start fails or is interrupted, shutdown must still be attempted.
        started = True
        run("pg_ctl", "start", "-D", "pgdata", "-w", "-t", "45", "-l", "server.log")
        lines = (data / "postmaster.pid").read_bytes().splitlines()
        if len(lines) < 8 or lines[3] != port.encode() or lines[5] != HOST.encode() or lines[7].strip() != b"ready":
            raise RuntimeError("local postmaster did not confirm the expected port and address")
        result = run("psql", "-X", "-qAt", "-w", "-h", HOST, "-p", port, "-U", USER,
                     "-d", "postgres", "-c", "SELECT 1", extra={
                         "PGPASSWORD": password, "PGCONNECT_TIMEOUT": "5", "PGSSLMODE": "disable"})
        if result.stdout.strip() != b"1":
            raise RuntimeError("SELECT 1 failed")
        print("Loopback SCRAM login and SELECT 1 passed.", flush=True)
        yield dict(env, SAHARA_TEST_PG_PORT=port, SAHARA_TEST_PG_PASSWORD=password)
    finally:
        try:
            if not os.path.samestat(root_identity, local_directory(root).stat()):
                raise RuntimeError("lab directory changed")
            try:
                if started:
                    if not os.path.samestat(data_identity, local_directory(data).stat()):
                        raise RuntimeError("cluster directory changed")
                    run("pg_ctl", "stop", "-D", "pgdata", "-m", "fast", "-w", "-t", "45")
                    status = run("pg_ctl", "status", "-D", "pgdata", check=False)
                    if status.returncode != 3 or (data / "postmaster.pid").exists():
                        raise RuntimeError("cannot verify local cluster shutdown")
                stopped = True
            finally:
                if report_logs:
                    emit_server_diagnostics(root, password)
                if diagnostics_dir is not None:
                    retain_server_diagnostics(root, diagnostics_dir, ("launcher.log", "server.log"), password, prefix="seed-")
            shutil.rmtree(root)
        except BaseException:
            reason = "cleanup incomplete" if stopped else "shutdown not confirmed"
            print(f"{reason}; inspect private lab at {root}", file=sys.stderr)
            raise
        if started:
            print("Stopped the local cluster and removed its private directory.", flush=True)


def run_contract(env, name="TestRegionalContract"):
    if name not in ("TestRegionalContract", "TestRegionalCluster", "TestRegionalHistory",
                    "TestRegionalProcessAPI", "TestRegionalMixedProcesses", "TestRegionalPartitions", "TestRegionalHistoryCLI",
                    "TestRegionalReviewAuthority", "TestRegionalRecoveryReviewControl",
                    "TestRegionalActivityAuthority", "TestRegionalActivityControl", "TestRegionalActivityAuthorityCLI"):
        raise ValueError("unknown contract")
    package = {"TestRegionalHistoryCLI": "./internal/app", "TestRegionalRecoveryReviewControl": "./internal/control",
               "TestRegionalActivityAuthorityCLI": "./internal/app", "TestRegionalActivityControl": "./internal/control"}.get(name, "./internal/regional")
    if WINDOWS:
        # The Windows runner already sets -count=1 and creates a private Go TEMP.
        command = ["pwsh", "-NoProfile", "-NonInteractive", "-Command",
                   f"& ./scripts/test-windows.ps1 -Packages @('-v','-run','^{name}$','{package}')"]
    else:
        command = ["go", "test", "-v", "-count=1", "-run", f"^{name}$", package]
    result = subprocess.run(command, cwd=ROOT, env=env, stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    log = result.stdout.replace(env["SAHARA_TEST_PG_PASSWORD"].encode("ascii"), b"[redacted]")
    sys.stdout.buffer.write(log)
    sys.stdout.buffer.flush()
    result.check_returncode()
    lines = [line.lstrip() for line in log.splitlines()]
    for required in (name, name + "/SQLite", name + "/PostgreSQL"):
        passed = f"--- PASS: {required} (".encode("ascii")
        if not any(line.startswith(passed) for line in lines):
            raise RuntimeError(f"{required} did not pass or was skipped")
    if any(line.startswith(b"--- SKIP: ") or line == b"testing: warning: no tests to run" for line in lines):
        raise RuntimeError(f"{name} emitted an unexpectedly skipped test")


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--bin", required=True, type=Path, help="absolute directory of trusted local PostgreSQL tools")
    parser.add_argument("--diagnostics", action="store_true", help="include private disposable server diagnostics in redacted test output")
    parser.add_argument("--smoke", action="store_true", help="verify startup and SELECT 1 only, without running Go")
    parser.add_argument("--cluster", action="store_true", help="exercise two API replicas and two overlapping workers")
    parser.add_argument("--process-api", action="store_true", help="exercise TLS API replicas in two separate processes")
    parser.add_argument("--mixed-processes", action="store_true",
                        help="overlap two loopback TLS API processes with two worker crashes")
    parser.add_argument("--history", action="store_true", help="import and compare synthetic v23 history")
    parser.add_argument("--review-authority", action="store_true", help="exercise durable recovery reviews and the normal control API")
    parser.add_argument("--activity-authority", action="store_true", help="exercise the internal status activity authority, normal control API and offline migration")
    parser.add_argument("--partitions", action="store_true",
                        help="exercise six sites sharing a shadow ledger during a single-site handback")
    args = parser.parse_args()
    if sum((args.smoke, args.cluster, args.history, args.review_authority, args.activity_authority, args.process_api, args.mixed_processes, args.partitions)) > 1:
        parser.error("choose either a smoke check or a contract")
    if not args.smoke and not (ROOT / "go.mod").is_file():
        parser.error("run the contract from this repository's scripts directory")
    with temporary_postgres(args.bin, report_logs=args.diagnostics) as env:
        if not args.smoke:
            name = "TestRegionalContract"
            if args.partitions:
                name = "TestRegionalPartitions"
            elif args.mixed_processes:
                name = "TestRegionalMixedProcesses"
            elif args.process_api:
                name = "TestRegionalProcessAPI"
            elif args.history:
                name = "TestRegionalHistory"
            elif args.review_authority:
                name = "TestRegionalReviewAuthority"
            elif args.activity_authority:
                name = "TestRegionalActivityAuthority"
            elif args.cluster:
                name = "TestRegionalCluster"
            run_contract(env, name)
            if args.history:
                run_contract(env, "TestRegionalHistoryCLI")
            elif args.review_authority:
                run_contract(env, "TestRegionalRecoveryReviewControl")
            elif args.activity_authority:
                run_contract(env, "TestRegionalActivityControl")
                run_contract(env, "TestRegionalActivityAuthorityCLI")


if __name__ == "__main__":
    main()
