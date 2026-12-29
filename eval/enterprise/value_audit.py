#!/usr/bin/env python3
"""Independently recompute the complete, priced E31 synthetic fixture.

stdin contains the original synthetic batch and the Go report, one JSON line
each. Never opens paths or outputs subjects, evidence, identifiers or raw input.
This small oracle deliberately rejects general customer or partial journals.
"""
import datetime as dt
import json
import math
import re
import sys
from collections import Counter, defaultdict

LINES = ("purchase-review", "artifact-search")
REGIONS = ("synthetic-east", "synthetic-west")
LABOR = ("review_minutes", "supplement_minutes", "withdrawal_minutes", "duplicate_notice_minutes")
CHARGES = LABOR + ("model_millicny", "retention_millicny")
DECISIONS = {"open": {"correct", "incorrect", "withdrawn"},
             "reopened": {"correct", "incorrect", "withdrawn"},
             "withdrawn": {"reopened"}, "correct": {"withdrawn", "reopened"},
             "incorrect": {"withdrawn", "reopened"}}


def require(condition):
    if not condition:
        raise ValueError("unsupported synthetic fixture")


def unique(pairs):
    row = {}
    for key, value in pairs:
        require(key not in row)
        row[key] = value
    return row


def origin(event):
    s = event["origin"]
    require(set(s) == {"tenant_id", "region_id", "owner_region", "site_id", "site_lineage"})
    require(s["tenant_id"] == "synthetic" and s["region_id"] in REGIONS)
    require(s["site_id"] == s["owner_region"] == s["region_id"])
    require(s["site_lineage"] == "synthetic-initial")
    return s["site_id"], s["site_lineage"]


def utc(text):
    require(type(text) is str and re.fullmatch(
        r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9:]{8}(?:\.[0-9]{1,6})?(?:Z|\+00:00)", text))
    value = dt.datetime.fromisoformat(text.replace("Z", "+00:00"))
    require(value.utcoffset() == dt.timedelta(0))
    return value


def check_event(row):
    fields = {"origin", "template", "event_id", "kind", "observed_at", "received_at", "cost"}
    kind = row["kind"]
    require(kind in ("root", "work", "case", "estimate", "missing"))
    if kind in ("root", "work", "case"):
        fields.add("root")
    if kind == "estimate":
        fields.add("estimated_session")
    if kind == "case":
        fields.update(("case", "revision", "status", "review_slot"))
        require(type(row["revision"]) is int and row["revision"] > 0)
        require(type(row["review_slot"]) is int and 1 <= row["review_slot"] <= 9999)
        require(row["status"] in DECISIONS)
        if row["status"] == "correct":
            fields.add("retained_event")
    require(set(row) == fields)
    for key in ("event_id", "case", "root", "estimated_session", "retained_event"):
        if key in fields:
            require(re.fullmatch(r"synthetic-[a-z0-9_-]{1,53}", row[key]))
    require(type(row["cost"]) is dict and set(row["cost"]) == set(CHARGES))
    for item, value in row["cost"].items():
        require(type(value) is int and 0 <= value <= (1440 if item in LABOR else 100_000_000))


def valid_report_types(value, key=""):
    # In Python True == 1. A boolean is not a valid amount, count or revision.
    if type(value) is dict:
        for name, item in value.items():
            valid_report_types(item, name)
    elif type(value) is list:
        for item in value:
            valid_report_types(item)
    elif key == "field_authorized":
        require(value is False)
    elif key in ("correct_cases_per_100_tasks", "minutes_per_correct_close"):
        require(value is None or (type(value) in (int, float) and math.isfinite(value)))
    else:
        require(type(value) in (str, int))


def totals(events, rate):
    costs = {}
    for name in CHARGES:
        values = [e["cost"][name] for e in events]
        require(all(type(v) is int and v >= 0 for v in values))
        costs[name] = sum(values)
    minutes = sum(costs[name] for name in LABOR)
    amount = rate * minutes + costs["model_millicny"] + costs["retention_millicny"]
    return dict(known_costs=costs, known_minutes=minutes, total_millicny=amount, unpriced_operations=0)


def reconcile(batch, result):
    require(type(batch) is dict and type(result) is dict)
    require(set(batch) == {"format", "source", "mode", "from", "until", "known_at",
                           "regions", "labor_millicny_per_minute", "events"})
    require(type(batch["events"]) is list and len(batch["events"]) <= 10000)
    valid_report_types(result)
    require(batch["format"] == result["format"] == "sahara-task-value-v1")
    require(batch["source"] == result["source"] == "synthetic" and result["field_authorized"] is False)
    require(tuple(batch["regions"]) == REGIONS and batch["mode"] == "replay")
    rate = batch["labor_millicny_per_minute"]
    require(rate == result["labor_millicny_per_minute"] and type(rate) is int and 1 <= rate <= 1_000_000)
    start, end, known = (utc(batch[k]) for k in ("from", "until", "known_at"))
    require(start < end <= known == utc(result["known_at"]))
    require(end - start <= dt.timedelta(days=90) and (end - start) % dt.timedelta(seconds=2) == dt.timedelta())
    middle = start + (end - start) / 2

    def cohort(e):
        t = utc(e["observed_at"])
        require(start <= t < end)
        return origin(e)[0], e["template"], "previous" if t < middle else "current"

    distinct, first_estimate = {}, {}
    by_root, excluded = defaultdict(list), defaultdict(list)
    for event in batch["events"]:
        require(type(event) is dict)
        row = dict(event)
        check_event(row)
        require(row["template"] in LINES)
        require(start <= utc(row["observed_at"]) <= utc(row.pop("received_at")) <= known)
        key = origin(row), row["event_id"]
        if key in distinct:
            require(distinct[key] == row)
            continue
        distinct[key] = row
        if row["kind"] in ("missing", "estimate"):
            excluded[cohort(row)].append(row)
            if row["kind"] == "estimate":
                session = origin(row), row["estimated_session"]
                prior = first_estimate.get(session)
                require(prior is None or prior["template"] == row["template"])
                if prior is None or utc(row["observed_at"]) < utc(prior["observed_at"]):
                    first_estimate[session] = row
        else:
            require(row["kind"] in ("root", "work", "case"))
            by_root[origin(row), row["root"]].append(row)

    estimates = Counter(cohort(e) for e in first_estimate.values())
    groups, all_cases = defaultdict(dict), set()
    for key, events in by_root.items():
        primary, = [row for row in events if row["kind"] == "root"]
        require(primary["event_id"] == key[1])
        require(all(e["template"] == primary["template"] for e in events))
        require(all(utc(e["observed_at"]) >= utc(primary["observed_at"]) for e in events))
        history = sorted((e for e in events if e["kind"] == "case"), key=lambda e: e["revision"])
        require(len(history) > 0 and history[0]["status"] == "open")
        require([e["revision"] for e in history] == list(range(1, len(history) + 1)))
        for prev, current in zip(history, history[1:]):
            require(utc(prev["observed_at"]) <= utc(current["observed_at"]))
            require(current["status"] in DECISIONS[prev["status"]])
        last = history[-1]
        case = key[0], last["case"]
        require(case not in all_cases and all(e["case"] == case[1] for e in history))
        require(all(e["retained_event"] == key[1] for e in history if e["status"] == "correct"))
        all_cases.add(case)
        groups[cohort(primary)][key] = (last, events)

    observed = {(g["region"], g["template"], g["period"]): g for g in result["groups"]}
    require(len(observed) == len(result["groups"]) == len(groups) == 8)
    require(observed.keys() == groups.keys())
    differences = Counter({"roots": 0, "replayed": 0, "correct_closed": 0, "costs": 0,
                           "trace": 0, "rates": 0, "states": 0, "windows": 0})
    replayed = len(batch["events"]) - len(distinct)
    differences["replayed"] += abs(replayed - result["replayed"])
    differences["trace"] += int(result["submitted"] != len(batch["events"]) or result["after_watermark"] != 0)
    summary = {name: Counter() for name in LINES}
    for group, tasks in groups.items():
        g = observed[group]
        expected = (start, middle) if group[2] == "previous" else (middle, end)
        differences["windows"] += int((utc(g["from"]), utc(g["until"])) != expected)
        audit = {(origin(a), a["root"]): a for a in g["audit"]}
        require(audit.keys() == tasks.keys() and len(audit) == len(g["audit"]))
        selected = []
        for key, (last, events) in tasks.items():
            a = audit[key]
            differences["trace"] += int((a["case"], a["revision"], a["state"]) !=
                                        (last["case"], last["revision"], last["status"]))
            differences["trace"] += int(sorted(a["event_ids"]) != sorted(e["event_id"] for e in events))
            differences["costs"] += int(a["costs"] != totals(events, rate))
            selected.extend(events)
        states = Counter(last["status"] for last, _ in tasks.values())
        costs = totals(selected, rate)
        count, closed, minutes = len(tasks), states["correct"], costs["known_minutes"]
        differences["roots"] += abs(count - g["independent_tasks"])
        differences["correct_closed"] += abs(closed - g["correct_closed"])
        unresolved = states["open"] + states["reopened"]
        differences["states"] += abs(states["incorrect"] - g["incorrect_closed"])
        differences["states"] += abs(states["withdrawn"] - g["withdrawn"])
        differences["states"] += abs(unresolved - g["unresolved_tasks"])
        differences["costs"] += int(costs != g["verified_task_costs"])
        differences["costs"] += int(totals(excluded[group], rate) != g["estimated_or_missing_costs"])
        differences["trace"] += abs(estimates[group] - g["estimated_sessions"])
        differences["trace"] += abs(sum(e["kind"] == "missing" for e in excluded[group]) - g["unidentified_observations"])
        differences["rates"] += int(g["correct_cases_per_100_tasks"] != 100 * closed / count)
        differences["rates"] += int(g["minutes_per_correct_close"] != (minutes / closed if closed else None))
        summary[group[1]].update(roots=count, correct_closed=closed, minutes=minutes,
                                 total_millicny=costs["total_millicny"], withdrawn=states["withdrawn"],
                                 incorrect_closed=states["incorrect"], unresolved_tasks=unresolved)
    require(all(row["roots"] >= 100 for row in summary.values()))
    return dict(source="synthetic", field_authorized=False, unique_events=len(distinct),
                submissions=len(batch["events"]), replayed=replayed, lines=summary, differences=differences)


def main(stream):
    try:
        docs = []
        for _ in range(2):
            line = stream.readline((1 << 20) + 1)
            require(0 < len(line) <= 1 << 20)
            docs.append(json.loads(line, object_pairs_hook=unique))
        require(stream.read(1) == b"")
        report = reconcile(*docs)
    except (ValueError, KeyError, TypeError, OverflowError, RecursionError):
        print('{"status":"invalid_fixture_or_report"}')
        return 2
    print(json.dumps(report, sort_keys=True))
    return int(any(report["differences"].values()))


if __name__ == "__main__":
    sys.exit(main(sys.stdin.buffer))
