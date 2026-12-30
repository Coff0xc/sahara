"""Run or independently recheck E21-E23 from one pinned, isolated development snapshot."""

import argparse
import hashlib
import json
import os
import re
import subprocess
import sys
from pathlib import Path

if __package__:
    from . import verify_regional_receipts
    from .enterprise_baseline import check_source
    from .verify_regional_ha import digest, unique, verify_report
else:
    import verify_regional_receipts
    from enterprise_baseline import check_source
    from verify_regional_ha import digest, unique, verify_report

STEPS = (
    ("contract", "TestRegionalContract", []),
    ("history", "TestRegionalHistory", ["--history"]),
    ("cluster", "TestRegionalCluster", ["--cluster"]),
    ("api", "TestRegionalProcessAPI", ["--process-api"]),
    ("mixed", "TestRegionalMixedProcesses", ["--mixed-processes"]),
    ("ha", "", ["--rounds", "3"]),
)
PROFILE = "sahara-regional-lab-chain-v1"
PARTITIONED = "sahara-regional-lab-chain-v2"
CLAIM_HISTORY = "sahara-regional-lab-chain-v3"
PROFILES = {
    PROFILE: STEPS,
    PARTITIONED: (
        *STEPS[:-1],
        ("partitions", "TestRegionalPartitions", ["--partitions"]),
        STEPS[-1],
    ),
}
PROFILES[CLAIM_HISTORY] = PROFILES[PARTITIONED]
RULES = {
    "partitions": (
        r"regions=3 sites=6 attempts_per_site=24 handles=2 trials=6 "
        r"accepted=6 replays_per_kind=138",
        r"handoff=1 term=2 resumed=1 other_sites_committed_while_frozen=5",
        r"handoff=2 term=3 resumed=3 other_sites_committed_while_frozen=5",
        r"receipt_gap_rejected=1 unaffected_sites=5 restored_cut=true",
        r"reopened positions=0,1,2,3,4,5 rules=0,1,2,3,4,5 replays=30 events=30 sessions=6 "
        r"case_revisions=18 pending=0",
    ),
    "contract": (
        r"24 submissions, committed once in (?:\d+m)?\d+(?:\.\d+)?(?:ns|µs|ms|s)",
        r"worker before commit exited 41, pending=3",
        r"worker after commit exited 42, pending=2",
        r"verified three receipts, old worker fenced at epoch 3",
        r"verified before damage: \{Events:3 Sessions:1 "
        r"CaseRevisions:2 Pending:3 Head:([0-9a-f]{64})\}",
    ),
    "history": (
        r"v23 tables=60 rows=54 signed_audit=0 replies=0 first_ms=[0-9]+\.[0-9]+",
        r"v23 tables=86 rows=87 signed_audit=2 replies=2 first_ms=[0-9]+\.[0-9]+",
    ),
    "cluster": (
        r"api instances=2 submitted=2x24 idempotent effects=2 total committed=6 replays=47",
        r"overlap: workers=2 exits=41,42 checkpoint=1 resumed=2 stale_effects=0",
    ),
    "api": (
        r"separate_api_processes=2 loopback_tls=true submissions=48 "
        r"commits=2 replays=46 elapsed_ms=\d+",
        r"lost_response_exit=44 surviving_replay=2 changed_payload=409 "
        r"term=2 old_api=409 checkpoint=3 "
        r"pending=0 handoff_including_startup_ms=\d+",
    ),
    "mixed": (
        r"overlap: workers=2 exits=41,42 checkpoint=1 resumed=2 stale_effects=0",
        r"api_processes=2 worker_processes=2 concurrent_handlers=2 exits=41,42,44 positions=0,1,2 "
        r"stale_rejoin_effects=0 elapsed_ms=\d+",
        r"writer_terms=1,2 receipt_epochs=3,4,7,7 checkpoint=4 "
        r"events=4 cases=1 pending=0 old_api=409",
    ),
}


def require(ok, why):
    if not ok:
        raise ValueError(why)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def small(path):
    require(path.resolve() == path.absolute() and path.is_file(), "missing or redirected record")
    with path.open("rb") as handle:
        data = handle.read(262145)
    require(0 < len(data) <= 262144, "record size")
    return data


def check_envelope(lines):
    require(
        lines[0] == "Loopback SCRAM login and SELECT 1 passed."
        and lines[-1] == "Stopped the local cluster and removed its private directory.",
        "incomplete standalone instance lifecycle",
    )


def check_dual(key, case, data, profile=PROFILE):
    lines = data.decode("utf-8-sig").splitlines()
    check_envelope(lines)
    lines = [line.strip() for line in lines[1:-1]]
    require(lines.pop(0) == "=== RUN   " + case, "wrong contract")
    commits = []
    names = [case + "/" + engine for engine in ("SQLite", "PostgreSQL")]
    patterns = RULES[key]
    current_history = key == "history" and profile == CLAIM_HISTORY
    if current_history:
        patterns += (r"v23 tables=87 rows=92 signed_audit=4 replies=2 first_ms=[0-9]+\.[0-9]+",)
    for name in names:
        require(lines.pop(0) == "=== RUN   " + name, "missing backend")
        for pattern in patterns:
            match = re.fullmatch(r"[a-z_]+_test\.go:\d+: " + pattern, lines.pop(0))
            require(match is not None, "unexpected or missing result in " + name)
            if match.groups():
                commits.append(match.group(1))
    for name in [case, *names]:
        require(
            re.fullmatch(r"--- PASS: " + re.escape(name) + r" \(\d+\.\d+s\)", lines.pop(0)),
            "not a complete pass for " + name,
        )
    require(
        len(lines) >= 2
        and lines.pop(0) == "PASS"
        and re.fullmatch(r"ok\s+github.com/Coff0xc/sahara/internal/regional\s+\d+\.\d+s", lines.pop(0)),
        "unexpected test trailer",
    )
    if current_history:
        cli = "TestRegionalHistoryCLI"
        cli_names = [cli, cli + "/SQLite", cli + "/PostgreSQL"]
        for name in cli_names:
            require(lines.pop(0) == "=== RUN   " + name, "missing actual history CLI contract")
        for name in cli_names:
            require(re.fullmatch(r"--- PASS: " + re.escape(name) + r" \(\d+\.\d+s\)", lines.pop(0)), "history CLI did not pass")
        require(lines.pop(0) == "PASS" and re.fullmatch(r"ok\s+github.com/Coff0xc/sahara/internal/app\s+\d+\.\d+s", lines.pop(0)), "history CLI trailer")
    require(not lines, "unexpected test trailer")
    if key == "contract":
        require(
            len(commits) == 2 and commits[0] == commits[1] and commits[0] != "0" * 64,
            "cross-backend event head mismatch",
        )
        return commits[0]
    return None


def audit(folder, source, profile=PROFILE):
    steps = PROFILES[profile]
    require(digest(source), "invalid source pin")
    require(
        {p.name for p in folder.iterdir()} - {"summary.json"} == {x + ".log" for x, _, _ in steps},
        "incomplete or mixed evidence directory",
    )
    report = dict(
        format=profile,
        source_sha256=source,
        field_verified=False,
        release_authorized=False,
        logs={},
        backends=["SQLite", "PostgreSQL"],
    )
    for key, case, _ in steps:
        path = folder / (key + ".log")
        data = small(path)
        pin = sha(data)
        report["logs"][key] = pin
        if case:
            head = check_dual(key, case, data, profile)
            if head:
                report["contract_head"] = head
        else:
            check_envelope(data.decode("utf-8-sig").splitlines())
            result = verify_report(path, pin, require_receipt_head=True, require_claim_history=profile == CLAIM_HISTORY)
            require(result["rounds"] == 3 and result["within_120s"], "takeover scope")
            report["recovery"] = result
    return report


def encode(report):
    return (json.dumps(report, sort_keys=True, indent=2, allow_nan=False) + "\n").encode("utf-8")


def recheck(folder, pin):
    require(not str(folder).startswith(("//", chr(92) * 2)), "local report folder required")
    raw = small(folder / "summary.json")
    require(digest(pin) and sha(raw) == pin, "must supply the independent summary digest")
    saved = json.loads(raw, object_pairs_hook=unique)
    result = audit(folder, saved["source_sha256"], saved["format"])
    require(encode(result) == raw, "summary drift")
    # Independently recompute the receipt epochs only after matching the
    # supplied, separately retained summary pin and all source log hashes.
    receipts = verify_regional_receipts.verify_report(folder / "ha.log", saved["logs"]["ha"])
    return dict(
        result, matched_cuts=receipts["matched_cuts"], receipt_records=receipts["receipt_records"]
    )


def run(stage, source, pg_bin, folder):
    require(
        not any(str(p).startswith(("//", chr(92) * 2)) for p in (stage, pg_bin, folder)),
        "local paths only",
    )
    require(
        digest(source) and pg_bin.is_absolute(),
        "absolute local PostgreSQL tools and source pin required",
    )
    require(stage.resolve() == stage.absolute() and pg_bin.resolve() == pg_bin, "redirected paths")
    meta = json.loads(small(stage / "capture.json"), object_pairs_hook=unique)
    require(meta["source_sha256"] == source, "wrong source")
    check_source(stage, meta)
    root = stage / "source"
    require(
        not folder.resolve().is_relative_to(stage) and folder.resolve() == folder.absolute(),
        "evidence must use a separate new directory",
    )
    env = dict(
        os.environ,
        GOWORK="off",
        GOPROXY="off",
        GOSUMDB="off",
        GOTOOLCHAIN="local",
        GOFLAGS="-mod=readonly",
        PYTHONDONTWRITEBYTECODE="1",
    )
    env.pop("PYTHONPATH", None)
    folder.mkdir(mode=0o700, exist_ok=False)
    # Select by the verified inventory, never by a user switch that could
    # downgrade a new run to the original six-step protocol.
    partition_case = root / "internal/regional/partitions_test.go"
    claim_case = root / "internal/store/review_claim.go"
    profile = CLAIM_HISTORY if claim_case.is_file() else PARTITIONED if partition_case.is_file() else PROFILE
    for key, case, flags in PROFILES[profile]:
        launcher = "test_regional_postgres.py" if case else "test_regional_ha.py"
        cmd = [
            sys.executable,
            "-B",
            "-X",
            "utf8",
            str(root / "scripts" / launcher),
            "--bin",
            str(pg_bin),
            *flags,
        ]
        # Let each runner finish its own instance shutdown, including on error.
        with (folder / (key + ".log")).open("xb") as output:
            # Fixed interpreter and argv. Only pinned launchers are executed, without a shell.
            result = subprocess.run(  # noqa: S603
                cmd, cwd=root, env=env, stdin=subprocess.DEVNULL, stdout=output, shell=False
            )
        print(f"{key} exit={result.returncode}", file=sys.stderr, flush=True)
        require(result.returncode == 0, "runner failed at " + key)
    check_source(stage, meta)
    raw = encode(audit(folder, source, profile))
    with (folder / "summary.json").open("xb") as output:
        output.write(raw)
    return sha(raw)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    modes = parser.add_subparsers(dest="mode", required=True)
    start = modes.add_parser("run", allow_abbrev=False)
    start.add_argument("--stage", required=True, type=Path)
    start.add_argument("--source-sha256", required=True)
    start.add_argument("--bin", required=True, type=Path)
    start.add_argument("--out", required=True, type=Path)
    verify = modes.add_parser("verify", allow_abbrev=False)
    verify.add_argument("directory", type=Path)
    verify.add_argument("--sha256", required=True)
    args = parser.parse_args()
    try:
        if args.mode == "run":
            pin = run(args.stage.absolute(), args.source_sha256, args.bin, args.out.absolute())
            print(
                json.dumps(dict(summary_sha256=pin, field_verified=False, release_authorized=False))
            )
        else:
            print(json.dumps(recheck(args.directory.absolute(), args.sha256), sort_keys=True))
    except (
        OSError,
        ValueError,
        IndexError,
        KeyError,
        TypeError,
        RecursionError,
        AttributeError,
    ) as exc:
        print("Regional rehearsal incomplete:", type(exc).__name__, file=sys.stderr)
        if isinstance(exc, ValueError) and not isinstance(
            exc, (UnicodeError, json.JSONDecodeError)
        ):
            print(str(exc), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
