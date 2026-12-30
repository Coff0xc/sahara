"""Independently reconcile actual internal activity physical rehearsal records."""

import argparse
import json
from pathlib import Path
import re
import sys
import uuid

if __package__:
    from .verify_regional_ha import LSN, check, digest, fields, numbers, read_report
else:
    from verify_regional_ha import LSN, check, digest, fields, numbers, read_report


PHASES = {
    # Independent regional sequence, local signed sequence, grants, accepted, pending.
    "seed": (3, 3, 1, 1, False),
    "postcommit": (5, 4, 2, 2, True),
    "stale": (3, 4, 1, 1, True),
    "takeover": (5, 5, 2, 2, False),
    "precommit": (6, 6, 3, 2, True),
    "returned": (7, 7, 3, 3, False),
}
ROUND_KEYS = set(PHASES) | set(("round passed primary_fault return_fault source_stopped stale_prefix_rejected "
                               "rebuilt field_verified takeover_ms return_ms takeover_witness return_witness replayed_lsn").split())
PROOF_KEYS = {"region", "confirmed", "pending", "pending_change_sha256", "grants", "accepted", "conflicts", "expected_receipt_sha256"}
IDENTITY_KEYS = {"format", "authority_id", "backend", "scope"}
SCOPE = {"tenant_id": "regional-activity", "region_id": "east", "site_id": "store", "owner_region": "resident-east"}


def uuid4_text(value):
    check(type(value) is str, "invalid witness identity")
    parsed = uuid.UUID(value)
    check(parsed.version == 4 and str(parsed) == value, "invalid witness identity")
    return value


def verify(rounds):
    check(type(rounds) is list and len(rounds) == 3, "three actual rounds required")
    identities, lineages, witnesses, all_receipts, all_heads, all_intents = set(), set(), set(), set(), set(), set()
    for index, item in enumerate(rounds, 1):
        fields(item, ROUND_KEYS)
        numbers(item, ("round", "takeover_ms", "return_ms"))
        check(item["round"] == index and item["passed"] is True and item["field_verified"] is False,
              "invalid same-host round")
        check(item["primary_fault"] == item["return_fault"] == "immediate" and
              all(item[k] is True for k in ("source_stopped", "rebuilt", "stale_prefix_rejected")), "fault coverage missing")
        for name in ("takeover_witness", "return_witness"):
            value = uuid4_text(item[name])
            check(value not in witnesses, "reused promotion witness")
            witnesses.add(value)
        check(all(item[k] > 0 for k in ("takeover_ms", "return_ms")), "missing physical recovery time")
        check(type(item["replayed_lsn"]) is list and len(item["replayed_lsn"]) == 3, "missing physical WAL positions")
        lsns = []
        for raw in item["replayed_lsn"]:
            check(type(raw) is str and LSN.fullmatch(raw), "invalid WAL position")
            lsns.append(tuple(int(value, 16) for value in raw.split("/")))
        check(lsns[0] != (0, 0) and lsns == sorted(set(lsns)), "WAL positions failed to advance")
        heads = {}
        identity = None
        receipts, intents = {}, {}
        for phase, (regional, confirmed, grants, accepted, pending) in PHASES.items():
            proof = item[phase]
            fields(proof, PROOF_KEYS)
            numbers(proof, ("grants", "accepted", "conflicts"))
            check((proof["grants"], proof["accepted"], proof["conflicts"]) == (grants, accepted, 0) and
                  proof["pending"] is pending, "incorrect durable business or pending count")
            intent = proof["pending_change_sha256"]
            check(digest(intent) if pending else intent == "", "incorrect signed pending change witness")
            if pending:
                intents[phase] = intent
            for name, sequence in (("region", regional), ("confirmed", confirmed)):
                cp = proof[name]
                fields(cp, IDENTITY_KEYS | {"sequence", "head"})
                numbers(cp, ("sequence",))
                check(cp["sequence"] == sequence and digest(cp["head"]) and
                      heads.setdefault(sequence, cp["head"]) == cp["head"], "signed prefix changed")
                current = {key: cp[key] for key in IDENTITY_KEYS}
                if identity is None:
                    identity = current
                check(identity == current, "wrong recovered authority")
            value = proof["expected_receipt_sha256"]
            check(digest(value), "missing immutable receipt witness")
            receipts[phase] = value
        fields(identity["scope"], set(SCOPE) | {"site_lineage"})
        lineage = identity["scope"]["site_lineage"]
        check(identity["format"] == "sahara-regional-activity-authority-v1" and identity["backend"] == "postgres" and
              all(identity["scope"][k] == v for k, v in SCOPE.items()) and type(lineage) is str and
              re.fullmatch("site-[0-9a-f]{48}", lineage) and lineage not in lineages, "wrong synthetic source lineage")
        authority = uuid4_text(identity["authority_id"])
        check(authority not in identities, "reused authority")
        identities.add(authority)
        lineages.add(lineage)
        check(len(heads) == len(set(heads.values())) == 5 and all_heads.isdisjoint(heads.values()), "reused signed heads")
        all_heads.update(heads.values())
        check(receipts["postcommit"] == receipts["takeover"] == receipts["stale"] and
              receipts["precommit"] == receipts["returned"] and len(set(receipts.values())) == 3 and
              all_receipts.isdisjoint(receipts.values()), "receipt replaced, duplicated, or reused")
        all_receipts.update(receipts.values())
        check(intents["postcommit"] == intents["stale"] and len(set(intents.values())) == 2 and
              all_intents.isdisjoint(intents.values()), "pending signed intent changed or reused")
        all_intents.update(intents.values())
    return dict(rounds=len(rounds), authorities=len(identities), witnesses=len(witnesses),
                receipt_witnesses=len(all_receipts), signed_heads=len(all_heads), signed_pending_changes=len(all_intents),
                stale_prefix_checks=len(rounds), postcommit_recoveries=len(rounds), precommit_recoveries=len(rounds),
                takeover_ms=[r["takeover_ms"] for r in rounds], return_ms=[r["return_ms"] for r in rounds],
                within_120s=all(r[k] <= 120000 for r in rounds for k in ("takeover_ms", "return_ms")),
                field_verified=False)


def verify_report(path, expected_sha256):
    check(digest(expected_sha256), "missing independent report digest")
    rounds, actual = read_report(path, expected_sha256)
    return dict(verify(rounds), report_sha256=actual, digest_checked=True)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("report", type=Path)
    parser.add_argument("--sha256", required=True, help="separately retained hash of the original file")
    args = parser.parse_args(argv)
    try:
        result = verify_report(args.report, args.sha256)
    except (ValueError, TypeError, OSError, KeyError, AttributeError, RecursionError, IndexError):
        print("invalid or incomplete physical internal activity rehearsal", file=sys.stderr)
        return 1
    print(json.dumps(result, sort_keys=True))
    return 0 if result["within_120s"] else 1


if __name__ == "__main__":
    sys.exit(main())
