"""Offline E43–E46 evidence reconciliation. Never issues approvals or changes a site."""

import argparse
import json
import os
import subprocess
import time
from pathlib import Path

if __package__:
    from . import enterprise_gates as gates
else:
    import enterprise_gates as gates

require, fields = gates.require, gates.fields
read, parse, digest = gates.read, gates.parse, gates.digest
check, canon, number = gates.checksum, gates.canonical, gates.number
P0 = gates.P0
PROOFS = ("runtime", "event-integrity", "receiver-review", "regional-summary", "retirement")
STUDY = {
    "observations": "observations.ndjson",
    "labels": "labels.ndjson",
    "predictions": "predictions.ndjson",
    "analyst-responses": "answers.ndjson",
    "analyst-consent": "consent.csv",
    "enterprise-walkthroughs": "walkthroughs.ndjson",
    "enterprise-budget": "budget.json",
}


def schedule(root, frozen):
    raw = read(root / "rollout.json")
    doc = fields(parse(raw), "format index_sha256 automatic_sharing sites")
    require(
        doc["format"] == "sahara-rollout-v1"
        and doc["index_sha256"] == digest(canon(frozen))
        and doc["automatic_sharing"] is False,
        "rollout_binding",
    )
    sites = doc["sites"]
    require(type(sites) is dict and set(sites) == set(frozen["identity"]["sites"]), "site_scope")
    groups = {}
    candidate = parse(read(root / "candidate.json"))
    omitted = P0 - set(frozen["reports"])
    if candidate["profile"] == "full_enterprise":
        require(not omitted and gates.FULL <= set(frozen["reports"]), "required_feature_missing")
    for alias, plan in sites.items():
        fields(
            plan,
            "region order max_events_per_second on_call support_utc rollback_owner emergency_owner "
            "retirement_owner budget_sha256 exclusions scope_sha256",
        )
        region = plan["region"]
        require(gates.identifier(region), "region")
        number(plan["max_events_per_second"], 1, 10**9)
        owners = [
            plan[k] for k in ("on_call", "rollback_owner", "emergency_owner", "retirement_owner")
        ]
        require(all(gates.identifier(k) for k in owners), "responsibility")
        hours = plan["support_utc"]
        require(
            isinstance(hours, list)
            and len(hours) == 2
            and number(hours[0], 0, 23) < number(hours[1], 1, 24),
            "support_window",
        )
        require(
            plan["exclusions"] == sorted(omitted)
            and plan["scope_sha256"] == check(root / alias / "scope.txt")
            and plan["budget_sha256"] == check(root / alias / "study" / "budget.json"),
            "scope_changed",
        )
        groups.setdefault(region, []).append((number(plan["order"], 1, len(sites)), alias))
    for group in groups.values():
        group.sort()
        require([i for i, _ in group] == list(range(1, len(group) + 1)), "sequence")
    return digest(raw), sites, groups


def trusted_program(root, program, expected):
    # Only operator-selected, separately pinned local programs may run.
    require(
        program.is_absolute()
        and (os.name != "nt" or program.suffix.lower() == ".exe")
        and not program.resolve().is_relative_to(root.resolve())
        and gates.hexid(expected)
        and check(program) == expected,
        "verifier_pin",
    )


def invoke(root, program, expected, args):
    trusted_program(root, program, expected)
    env = {
        k: v
        for k, v in os.environ.items()
        if k.upper()
        in {
            "PATH",
            "SYSTEMROOT",
            "TEMP",
            "TMP",
            "WINDIR",
            "HOME",
            "USERPROFILE",
            "LANG",
            "LOCALAPPDATA",
        }
    }
    if args[0] == "cutover" and "TRAP_AUDIT_KEY" in os.environ:
        env["TRAP_AUDIT_KEY"] = os.environ["TRAP_AUDIT_KEY"]
    try:
        # Operator-selected absolute binary, pinned above, rechecked on return.
        # The packet supplies neither the executable nor command arguments.
        result = subprocess.run(  # noqa: S603
            [str(program), *map(str, args)],
            cwd=gates.HERE,
            env=env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            timeout=1800,
            check=False,
        )
    except subprocess.TimeoutExpired:
        raise gates.Invalid("verification_timeout") from None
    trusted_program(root, program, expected)
    require(
        result.returncode == 0 and 0 < len(result.stdout) <= 16 << 20, args[0] + "_strict_check"
    )
    return json.loads(result.stdout, object_pairs_hook=gates.unique_object), digest(result.stdout)


def inventory(folder):
    result = {}
    for name in STUDY.values():
        result[name] = check(folder / name)
    for category in ("ledgers", "walkthroughs"):
        base = folder / category
        require(
            not base.is_symlink() and not getattr(base, "is_junction", lambda: False)(),
            "linked_evidence",
        )
        items = {}
        for item in base.iterdir():
            require(len(items) < 100000, "excess_evidence")
            items[item.name] = check(item)
        require(bool(items), "missing_" + category)
        result[category] = digest(canon(items))
        if category == "walkthroughs":
            rows = read(folder / "walkthroughs.ndjson", 32 << 20).splitlines()
            refs = [parse(row)["walkthrough_sha256"] for row in rows]
            require(
                len(refs) == len(set(refs)) == len(items) and set(refs) == set(items.values()),
                "walkthrough_exhibits",
            )
    return result


def cutover(root, trust, alias, frozen, tools):
    site = root / alias
    source = site / "study"
    ident = frozen["identity"]
    hashes = inventory(source)
    args = [
        "cutover",
        "--require-ready",
        "--site-root",
        site / "field",
        "--site-review-key",
        trust / "witness.pem",
        "--plan",
        site / "plan.json",
        "--policy",
        site / "policy.json",
        "--recovery",
        site / "site-recovery.json",
        "--analyst-allocation",
        site / "allocation.csv",
        "--ledgers",
        source / "ledgers",
    ]
    for flag, name in STUDY.items():
        args += ["--" + flag, source / name]
    report, sha = invoke(root, tools.study, tools.study_sha256, args)
    require(
        inventory(source) == hashes
        and report["environment"] == alias
        and report["build"] == ident["build"]
        and report["plan_digest"] == ident["sites"][alias]["study_plan_digest"]
        and report["status"] == "criteria_met"
        and report["field_status"] == "verified"
        and report["normal_risk_recomputed"] is True
        and report["analyst_allocation_frozen"] is True
        and report["load_status"] == "within_budget"
        and report["recovery_source"] == "site",
        "cutover_mismatch",
    )
    locales = report["locale_results"]
    require(
        set(locales) == {"en", "zh-CN"}
        and all(
            item["status"] == "passed"
            and number(item["pairs"], 30)
            and (item["time_threshold_met"] is False or item["balanced_complete_pairs"] is True)
            for item in locales.values()
        ),
        "analyst_gates",
    )
    return {
        "study_sha256": tools.study_sha256,
        "raw_sha256": digest(canon(hashes)),
        "report_sha256": sha,
        "time_threshold_met": {k: x["time_threshold_met"] for k, x in locales.items()},
    }


def observation_index(root, alias, local, frozen, upstream, tools, now):
    folder = root / alias
    plan = local[1]
    spec = plan["spec"]
    start = spec["start_utc"]
    require(
        spec["topology"] != gates.REGIONAL
        and spec["scope"] == "field"
        and spec["slot_seconds"] == 300,
        "unsupported_pilot",
    )
    require(
        spec["max_unplanned_slots"] <= 4
        and spec["max_unknown_slots"] <= 2
        and spec["max_capacity_refusals"] == 0,
        "pilot_budget",
    )
    end = start + 30 * gates.DAY
    require(end <= now, "window_open")
    pin = frozen["identity"]["sites"][alias]["pilot_plan_sha256"]
    ledger, receipts = folder / "ledger", folder / "receipts"
    require(
        check(ledger / "plan.pilot.json") == pin
        and check(receipts / "review-00.pilot.json") == upstream["day0_sha256"],
        "day_zero",
    )

    def current():
        return [
            (
                check(ledger / f"day-{day:02}.pilot.ndjson"),
                check(receipts / f"review-{day:02}.pilot.json"),
            )
            for day in range(1, 31)
        ]

    before = current()
    args = [
        "pilot",
        "verify",
        "--strict",
        "--plan-sha256",
        pin,
        "--ledger",
        ledger,
        "--receipts",
        receipts,
    ]
    result, report_hash = invoke(root, tools.sahara, tools.sahara_sha256, args)
    require(
        result["format"] == "sahara-pilot-report-v1"
        and result["status"] == "observations_within_budget"
        and result["plan_sha256"] == pin
        and result["start_utc"] == start
        and result["end_utc_exclusive"] == end
        and all(
            result[k] == spec[k]
            for k in (
                "site",
                "topology",
                "scope",
                "candidate_sha256",
                "deployment_manifest_sha256",
                "slot_seconds",
            )
        )
        and result["scheduled_slots"] == result["due_slots"] == result["captured"] == 8640
        and result["missing"] == result["observed_refusals_lower_bound"] == 0
        and number(result["unplanned_unavailable"]) <= spec["max_unplanned_slots"]
        and number(result["unknown"]) <= spec["max_unknown_slots"]
        and len(result["days"]) == 30,
        "pilot_totals",
    )
    days, last = daily_index(plan, pin, result["days"], before, receipts, now)
    require(
        current() == before
        and check(ledger / "plan.pilot.json") == pin
        and check(receipts / "review-00.pilot.json") == upstream["day0_sha256"],
        "observation_changed",
    )
    return {"program_sha256": tools.sahara_sha256, "report_sha256": report_hash, "days": days}, last


def daily_index(plan, pin, reported, before, receipts, now):
    key = gates.decode64(plan["reviewer"], 32)
    start = plan["spec"]["start_utc"]
    require(len(reported) == len(before) == 30, "incomplete_month")
    last = start + 30 * gates.DAY
    days = []
    for day, (row, pair) in enumerate(zip(reported, before, strict=True), 1):
        raw = read(receipts / f"review-{day:02}.pilot.json", 24 << 10)
        doc = gates.envelope(raw, key)
        require(
            digest(raw) == pair[1]
            and doc["format"] == "sahara-pilot-witness-v1"
            and doc["plan_sha256"] == pin
            and doc["head"] == row["day_sha256"]
            and row["day"] == doc["day"] == day
            and row["witnessed"] is True
            and row["missing"] == 0
            and row["due_slots"] == row["captured"] == doc["count"] == 288,
            "daily_index",
        )
        deadline = start + day * gates.DAY
        last = max(last, number(doc["reviewed_utc"], deadline, min(now, deadline + gates.DAY)))
        days.append({"day": day, "records": pair[0], "receipt": pair[1], "head": doc["head"]})
    return days, last


def separate(root, trust, names, plan):
    keys = [gates.reviewer(root, trust, n) for n in names]
    values = {k.public_bytes_raw() for k in keys}
    require(
        len(values) == len(keys)
        and not values.intersection(gates.decode64(plan[k], 32) for k in ("observer", "reviewer")),
        "role_overlap",
    )
    return keys


def verify_site(
    root, trust, alias, frozen, local, upstream, tools, now, registration, scope, previous
):
    folder = root / alias
    pin = digest(canon(frozen))
    layout, plan, _, auth = local
    start = plan["spec"]["start_utc"]
    require(
        upstream["status"] == "records_verified"
        and not layout["receivers"]
        and plan["spec"]["scope"] == "field"
        and layout["topology"] != gates.REGIONAL,
        "field_required",
    )
    _, witness, research, rollout = separate(
        root, trust, ["release", "witness", alias + "-research", alias + "-rollout"], plan
    )
    roles = {auth[k] for k in ("operator", "reviewer", "observer")}
    prereg = gates.decision(
        trust / alias, research, "E43", alias, pin, registration, plan["created_utc"], start - 1
    )
    require(prereg["reviewer"] not in roles, "independent_study")
    require(now >= start + 30 * gates.DAY, "window_open")
    study = cutover(root, trust, alias, frozen, tools)
    observation, last = observation_index(root, alias, local, frozen, upstream, tools, now)
    # The observation API cannot attest these separate operational records.
    proofs = {n: check(folder / "proofs" / (n + ".evidence")) for n in PROOFS}
    require(len(set(proofs.values())) == len(PROOFS), "reused_proof")
    audit = {
        "observation": observation,
        "proofs": proofs,
        "study": study,
        "rollout_sha256": registration,
    }
    digest45 = digest(canon(audit))
    item = {
        "site": alias,
        "region": scope["region"],
        "index_sha256": pin,
        "e42_approval_sha256": upstream["e42_approval_sha256"],
        "e43_approval_sha256": check(trust / alias / "E43.json"),
        "order": scope["order"],
        "e45_evidence_sha256": digest45,
    }
    result = {
        "e45_evidence_sha256": digest45,
        "day_index": observation["days"],
        "time_threshold_met": study["time_threshold_met"],
        "status": "pending",
        "pending": ["E45_signature"],
    }
    try:
        sign = gates.decision(
            trust / alias, witness, "E45", alias, pin, digest45, last, now, auth["reviewer"]
        )
        item["e45_approval_sha256"] = check(trust / alias / "E45.json")
        item["previous_sha256"] = previous[0]
        manifest = digest(canon(item))
        result.update(evidence_sha256=manifest, pending=["E46_signature"])
        review = gates.decision(
            trust / alias,
            rollout,
            "E46",
            alias,
            pin,
            manifest,
            max(previous[1], sign["reviewed_utc"]),
            now,
        )
        require(
            review["reviewer"] not in roles | {prereg["reviewer"]}
            and review["reviewer"]
            not in {
                scope[k]
                for k in ("on_call", "rollback_owner", "emergency_owner", "retirement_owner")
            },
            "independent_rollout",
        )
        result.update(
            status="records_verified",
            pending=[],
            approval_sha256=check(trust / alias / "E46.json"),
            reviewed_utc=review["reviewed_utc"],
        )
    except FileNotFoundError:
        pass
    return result


def reconcile(root, index, trust, tools, now):
    upstream = gates.verify_batch(root, index, trust, now)
    frozen, local = gates.freeze(root, now)
    pin = digest(canon(frozen))
    require(pin == upstream["index_sha256"], "index_changed")
    result = {
        "format": "sahara-rollout-check-v1",
        "status": "pending",
        "field_authorized": False,
        "automatic_sharing": False,
        "index_sha256": pin,
        "sites": {},
        "regions": {},
    }
    registration, scopes, groups = schedule(root, frozen)
    result["registration_sha256"] = registration
    for region, group in sorted(groups.items()):
        previous = (registration, 0)
        area = {"status": "pending", "order": [alias for _, alias in group]}
        result["regions"][region] = area
        for rank, alias in group:
            site = upstream["sites"][alias]
            row = {"status": "pending", "pending": []}
            result["sites"][alias] = row
            if site["status"] != "records_verified" or frozen["identity"]["scope"] != "field":
                row.update(
                    status=site["status"],
                    pending=site["pending"] + upstream["pending"],
                    violations=site["violations"],
                )
                previous = None
                continue
            if previous is None:
                row["pending"].append("previous_review_required")
                continue
            if now < local[alias][1]["spec"]["start_utc"] + 30 * gates.DAY:
                row["pending"].append("window_open")
                previous = None
                continue
            try:
                if rank == 2:
                    # Regional approval follows the first site. It binds the
                    # whole preregistered rollout, never other regions.
                    regional_pin = digest(
                        canon(
                            {
                                "region": region,
                                "first_approval_sha256": previous[0],
                                "registration_sha256": registration,
                            }
                        )
                    )
                    area["evidence_sha256"] = regional_pin
                    key = separate(
                        root,
                        trust,
                        ["release", "witness", "region-" + region]
                        + [a + "-rollout" for _, a in group],
                        local[alias][1],
                    )[2]
                    region_check = gates.decision(
                        trust / ("region-" + region),
                        key,
                        "E46-region",
                        region,
                        pin,
                        regional_pin,
                        previous[1],
                        now,
                    )
                    previous = (
                        check(trust / ("region-" + region) / "E46-region.json"),
                        region_check["reviewed_utc"],
                    )
                row = verify_site(
                    root,
                    trust,
                    alias,
                    frozen,
                    local[alias],
                    site,
                    tools,
                    now,
                    registration,
                    scopes[alias],
                    previous,
                )
                result["sites"][alias] = row
                previous = (
                    (row["approval_sha256"], row["reviewed_utc"])
                    if row["status"] == "records_verified"
                    else None
                )
            except FileNotFoundError:
                row["pending"].append("missing_material")
                previous = None
            except gates.ERRORS as err:
                row.update(status="failed", violations=[gates.issue(err)])
                previous = None
        statuses = {result["sites"][a]["status"] for _, a in group}
        area["status"] = (
            "failed"
            if "failed" in statuses
            else ("records_verified" if statuses == {"records_verified"} else "pending")
        )
    statuses = {area["status"] for area in result["regions"].values()} | {upstream["status"]}
    result["status"] = (
        "failed"
        if "failed" in statuses
        else ("records_verified" if statuses == {"records_verified"} else "pending")
    )
    require(
        schedule(root, frozen)[0] == registration
        and gates.verify_batch(root, index, trust, now) == upstream,
        "batch_changed",
    )
    return result


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    for name in ("root", "index", "trust", "study", "sahara"):
        parser.add_argument("--" + name, type=Path, required=True)
    for name in ("study", "sahara"):
        parser.add_argument("--" + name + "-sha256", required=True)
    args = parser.parse_args(argv)
    try:
        report = reconcile(
            args.root.absolute(),
            args.index.absolute(),
            args.trust.absolute(),
            args,
            int(time.time()),
        )
    except FileNotFoundError:
        report = {"status": "pending", "pending": ["missing_material"], "field_authorized": False}
    except gates.ERRORS as err:
        report = {"status": "failed", "violations": [gates.issue(err)], "field_authorized": False}
    print(json.dumps(report, sort_keys=True))
    return {"records_verified": 0, "pending": 2, "failed": 1}[report["status"]]


if __name__ == "__main__":
    raise SystemExit(main())
