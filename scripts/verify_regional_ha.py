"""Independently reconcile an isolated, three-round Sahara WAL rehearsal."""

import argparse
import hashlib
import json
import re
import sys
import uuid
from pathlib import Path

SCOPE = dict(
    tenant_id="synthetic",
    region_id="apac",
    site_id="site-a",
    site_lineage="recovery-a",
    owner_region="local",
)
HEX = re.compile("[0-9a-f]{64}")
LSN = re.compile("([0-9A-F]{1,8})/([0-9A-F]{1,8})")
ROUND_KEYS = set(
    (
        "round control_exit cuts gap history passed primary_fault rebuild replayed_lsn "
        "replica_restart return_ms return_witness source_stopped takeover_ms takeover_witness"
    ).split()
)
CONTROL_KEYS = {"owner", "revision", "rule_cursor", "scope", "term", "edit_head"}
# The fixed placement and exercise are defined in internal/regional/cluster_test.go
# and switch_test.go. No candidate is allowed to nominate a replacement owner.
OWNERS = ("ac344ea9-07f8-4379-aa11-0b389d29e21d", "bc344ea9-07f8-4379-aa11-0b389d29e21d")


def check(condition, message):
    if not condition:
        raise ValueError(message)


def unique(pairs):
    d = {}
    for k, v in pairs:
        check(k not in d, "duplicate field")
        d[k] = v
    return d


def fields(obj, names):
    check(type(obj) is dict and obj.keys() == names, "unexpected fields")


def numbers(obj, keys):
    check(all(type(obj[k]) is int for k in keys), "integer required")


def digest(value):
    return type(value) is str and HEX.fullmatch(value) and value != "0" * 64


def verify(rounds, *, require_receipt_head=False, require_claim_history=False):
    check(type(rounds) is list and len(rounds) == 3, "missing round")
    witnesses, archives, edit_heads = set(), set(), set()
    claims = set()
    # Deterministic input creates identical event chains. Random edit IDs
    # and history fixtures produce independent control chains and archives.
    reference = {}
    receipt_profile = None
    claim_profile = None
    for number, item in enumerate(rounds, 1):
        fields(item, ROUND_KEYS)
        numbers(item, ("round", "control_exit", "return_ms", "takeover_ms"))
        check(
            type(item["round"]) is int and item["round"] == number and item["passed"] is True,
            "invalid round",
        )
        check(
            item["control_exit"] == 43
            and item["replica_restart"] is True
            and item["source_stopped"] is True
            and item["primary_fault"] == "immediate"
            and item["gap"] == "WAL receiver stopped; stale cut excluded"
            and item["rebuild"] == "fresh physical standby; WAL delta replayed",
            "fault coverage",
        )
        for field in ("return_witness", "takeover_witness"):
            check(type(item[field]) is str and item[field] not in OWNERS, "invalid witness")
            w = uuid.UUID(item[field])
            check(
                str(w) == item[field] and w.version == 4 and w not in witnesses,
                "invalid or reused witness",
            )
            witnesses.add(w)
        for field in ("return_ms", "takeover_ms"):
            check(type(item[field]) is int and item[field] > 0, "missing time")
        lsns = []
        check(type(item["replayed_lsn"]) is list, "invalid WAL series")
        for x in item["replayed_lsn"]:
            check(type(x) is str, "invalid WAL position")
            match = LSN.fullmatch(x)
            check(match, "invalid WAL position")
            lsns.append(tuple(int(n, 16) for n in match.groups()))
        check(
            len(lsns) == 4 and lsns[0] != (0, 0) and lsns == sorted(set(lsns)),
            "WAL position not advancing",
        )
        history = item["history"]
        if claim_profile is None:
            claim_profile = type(history) is dict and "claim_history" in history
            check(claim_profile or not require_claim_history, "missing current claim history")
        fields(history, {"manifest_sha256", "rechecked", "tables", "rows", "replies"} | ({"claim_history"} if claim_profile else set()))
        numbers(history, ("tables", "rows", "replies"))
        sha = history["manifest_sha256"]
        expected_history = (87, 92, 2) if claim_profile else (86, 87, 2)
        check(
            digest(sha)
            and sha not in archives
            and history["rechecked"] is True
            and (history["tables"], history["rows"], history["replies"]) == expected_history,
            "invalid history",
        )
        if claim_profile:
            claim = history["claim_history"]
            fields(claim, {"rows", "sha256", "generation", "active"})
            numbers(claim, ("rows", "generation"))
            check(claim["rows"] == 1 and claim["generation"] == 1 and claim["active"] is True and digest(claim["sha256"]) and claim["sha256"] not in claims,
                  "invalid review claim history")
            claims.add(claim["sha256"])
        archives.add(sha)
        cuts = item["cuts"]
        check(type(cuts) is list and len(cuts) == 6, "missing cut")
        a, b = OWNERS
        heads, edits, receipts = {}, {}, {}
        for i, cut in enumerate(cuts):
            if receipt_profile is None:
                check(type(cut) is dict, "missing cut")
                receipt_profile = "receipt_head" in cut
                check(receipt_profile or not require_receipt_head, "no receipt chain")
            fields(
                cut,
                {"control", "summary", "position", "epoch"}
                | ({"receipt_head"} if receipt_profile else set()),
            )
            c, s = cut["control"], cut["summary"]
            fields(c, CONTROL_KEYS | ({"target"} if i == 4 else set()))
            fields(s, {"Events", "CaseRevisions", "Sessions", "Pending", "Head"})
            numbers(c, ("rule_cursor",))
            numbers(s, ("Sessions", "Pending"))
            observed = (
                s["Events"],
                s["CaseRevisions"],
                cut["position"],
                cut["epoch"],
                c["term"],
                c["revision"],
            )
            expected = (
                (1, 1, 1, 2, 1, 2),
                (2, 2, 1, 2, 1, 2),
                (3, 2, 1, 2, 1, 2),
                (4, 3, 4, 5, 2, 4),
                (4, 3, 4, 6, 2, 5),
                (5, 3, 5, 8, 3, 6),
            )[i]
            check(
                all(type(n) is int for n in observed)
                and observed == expected
                and s["Sessions"] == 1
                and s["Pending"] == s["Events"] - cut["position"],
                "business totals",
            )
            check(
                c["scope"] == SCOPE
                and c["rule_cursor"] == 1
                and c["owner"] == (b if i in (3, 4) else a)
                and c.get("target", "") == (a if i == 4 else ""),
                "owner or scope",
            )
            for ledger, pos, value in (
                (heads, s["Events"], s["Head"]),
                (edits, c["revision"], c["edit_head"]),
            ):
                check(digest(value) and ledger.setdefault(pos, value) == value, "divergent ledger")
            check(reference.setdefault(i, s["Head"]) == s["Head"], "inconsistent event chains")
            if receipt_profile:
                value = cut["receipt_head"]
                check(
                    digest(value) and receipts.setdefault(cut["position"], value) == value,
                    "divergent receipts",
                )
        check(
            len(set(heads.values())) == 5 and len(set(edits.values())) == 4, "repeated ledger head"
        )
        check(edit_heads.isdisjoint(edits.values()), "reused control chain")
        edit_heads.update(edits.values())
        if receipt_profile:
            check(len(set(receipts.values())) == 3, "repeated receipt head")
    return {
        "rounds": len(rounds),
        "archive_checks": len(archives),
        "witnesses": len(witnesses),
        "takeover_ms": [r["takeover_ms"] for r in rounds],
        "return_ms": [r["return_ms"] for r in rounds],
        "receipt_heads_checked": receipt_profile,
        "within_120s": all(r["takeover_ms"] <= 120000 for r in rounds),
        "field_verified": False,
    }


def read_report(path, expected_sha256=None):
    with Path(path).open("rb") as f:
        data = f.read(262145)
    check(len(data) <= 262144, "oversized input")
    actual = hashlib.sha256(data).hexdigest()
    if expected_sha256 is not None:
        check(digest(expected_sha256) and expected_sha256 == actual, "rehearsal digest mismatch")
    lines = data.decode("utf-8-sig").splitlines()
    if lines and lines[0] == "Loopback SCRAM login and SELECT 1 passed.":
        check(
            lines[-1] == "Stopped the local cluster and removed its private directory.",
            "incomplete rehearsal",
        )
        lines = lines[1:-1]
    return [json.loads(row, object_pairs_hook=unique) for row in lines], actual


def read(path):
    return read_report(path)[0]


def verify_report(path, expected_sha256=None, *, require_receipt_head=False, require_claim_history=False):
    """Bind all bytes, including random edit heads, WAL positions and timing.

    The expected value belongs to a separately retained lab record. A locally
    recomputed checksum on its own cannot establish the origin of a report.
    """
    rounds, actual = read_report(path, expected_sha256)
    return dict(
        verify(rounds, require_receipt_head=require_receipt_head, require_claim_history=require_claim_history),
        report_sha256=actual,
        digest_checked=expected_sha256 is not None,
    )


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("report", type=Path)
    parser.add_argument("--sha256", help="separately retained SHA-256 of the original file bytes")
    parser.add_argument(
        "--require-receipt-head",
        action="store_true",
        help="reject historical logs without per-checkpoint receipt digests",
    )
    parser.add_argument("--require-claim-history", action="store_true",
                        help="require the current independently verified persistent review claim history")
    args = parser.parse_args(argv)
    try:
        result = verify_report(
            args.report, args.sha256, require_receipt_head=args.require_receipt_head, require_claim_history=args.require_claim_history
        )
    except (ValueError, TypeError, OSError, KeyError, AttributeError, RecursionError, IndexError):
        print("invalid or incomplete synthetic rehearsal", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0 if result["within_120s"] else 1


if __name__ == "__main__":
    sys.exit(main())
