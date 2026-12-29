"""Recompute receipts for the fixed synthetic Sahara regional WAL exercise."""

import argparse
import hashlib
import json
import stat
import sys
from pathlib import Path

if __package__:
    from . import verify_regional_ha as ha
else:
    import verify_regional_ha as ha

# This is the exact fixture in internal/regional/{regional,switch}_test.go.
# The event audit heads were identical in the two independently run archives
# regional-rehearsal{,-v2}.ndjson. They bind the inputs, replies and case edits.
# The report has no event bodies. Anchor the audit heads here so a *different*
# internally consistent event history cannot substitute for this fixture.
EVENT_HEADS = (
    "1077ecc4836cf71b2f1a3601bb236bc088dc9208500c36a59d5fd76491983fdf",
    "3eeb16f5886af580aa8c7a33097498e010c1629bc12da72175c632b2cd2beb0b",
    "f23454fed5b99068aa0476f556da005137ed24065149287d78e697fee801d594",
    "26b1db145e1d9ca430171f1d7c52691cf948ccd42453178a37aec59598a213b2",
    "3850e3cf72894ccfec891fd7dfb8b2b3d8651322c46b7ac224240d495dd5d68a",
)
# Consumer epochs at receipt commit, not the writer term or later cut epoch.
RECEIPT_EPOCHS = (2, 5, 5, 5, 8)


def edit_hash(obj):
    # Go's editHash uses json.Marshal with struct field order preserved.
    # All validated inputs to this fixture are ASCII.
    wire = json.dumps(obj, separators=(",", ":"), allow_nan=False).encode("ascii")
    return hashlib.sha256(wire).hexdigest()


def _recheck_round(row):
    cuts = row["cuts"]
    scope = cuts[0]["control"]["scope"]
    site = "/".join(scope[k] for k in ("tenant_id", "site_id", "site_lineage"))
    home = "/".join(scope[k] for k in ("tenant_id", "region_id", "site_id", "owner_region"))
    heads = {}
    for cut in cuts:
        summary = cut["summary"]
        seq = summary["Events"]
        ha.check(summary["Head"] == EVENT_HEADS[seq - 1], "unexpected exercise history")
        heads[seq] = summary["Head"]

    # Mirror internal/regional/check.go independently of the Go process.
    # During the outage events 2 and 3 were logged but had no receipts yet.
    chain = edit_hash(["sahara-regional-receipts-v1", site, home])
    receipts = {}
    for seq, epoch in enumerate(RECEIPT_EPOCHS, start=1):
        chain = edit_hash(
            {
                "Prior": chain,
                "Event": f"50000000-0000-4000-8000-{seq:012x}",
                "Digest": heads[seq],
                "Sequence": seq,
                "Epoch": epoch,
            }
        )
        receipts[seq] = chain
    for cut in cuts:
        ha.check(receipts[cut["position"]] == cut["receipt_head"], "receipt chain mismatch")
    return len(receipts), len(cuts)


def verify_report(path, expected_sha256):
    """Require a separately retained checksum, including original line endings."""
    ha.check(ha.digest(expected_sha256), "missing or invalid external digest")
    path = Path(path)
    ha.check(not str(path).startswith(("//", "\\\\")), "local report required")
    ha.check(stat.S_ISREG(path.lstat().st_mode), "regular report required")
    result = ha.verify_report(path, expected_sha256, require_receipt_head=True)
    ha.check(result["within_120s"] and not result["field_verified"], "exercise limits")
    # The HA verifier returns totals. Re-open through its bounded strict parser
    # with the *same* mandatory pin, so changing the file between reads fails.
    rounds, _ = ha.read_report(path, expected_sha256)
    records = cuts = 0
    for row in rounds:
        checked, matched = _recheck_round(row)
        records += checked
        cuts += matched
    ha.check(records == 15 and cuts == 18, "incomplete exercise")
    return dict(
        result,
        format="sahara-regional-receipt-recheck-v1",
        source="synthetic_loopback",
        receipt_records=records,
        matched_cuts=cuts,
    )


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("report", type=Path)
    parser.add_argument(
        "--sha256", required=True, help="independently retained SHA-256 of the file"
    )
    args = parser.parse_args(argv)
    try:
        report = verify_report(args.report, args.sha256)
    except (ValueError, TypeError, OSError, KeyError, AttributeError, RecursionError, IndexError):
        print("invalid or inconsistent synthetic receipt evidence", file=sys.stderr)
        return 1
    print(json.dumps(report, sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
