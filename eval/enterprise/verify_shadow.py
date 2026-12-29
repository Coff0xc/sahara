"""Pinned R7 shadow replay. No publication, original observations, or network."""
import argparse
from collections import Counter
import hashlib
import json
import math
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
PIN = "2a2f922f0af439b0d614c32bc42af1f3e4be66753001df454206cbe00dd1de3e"
REGISTRATION = ROOT / "docs/enterprise-lab/r7-registration.json"
PIN_WAVE3 = "cf2f2c2ae325f83c1bc64484fb00edf242e35c8156135dff41743adc17bc8522"
WAVE3 = ROOT / "docs/enterprise-lab/r7-registration-wave3.json"


def require(value, reason):
    if not value:
        raise ValueError(reason)


def sha(raw):
    return hashlib.sha256(raw).hexdigest()


def pinned(path, pin):
    raw = path.read_bytes()
    require(sha(raw) == pin, "registration changed")
    return json.loads(raw)


def registration(expected=None):
    # Choose by exact pre-enrolled source bytes alone. Never try a second
    # cohort on quality failure or attach the original seeds to changed code.
    first = pinned(REGISTRATION, PIN)
    actual = {p.relative_to(ROOT).as_posix(): sha(p.read_bytes())
              for p in (ROOT / "internal/factbench").glob("*.go") if not p.name.endswith("_test.go")}
    entry = "internal/app/fact_benchmark.go"
    actual[entry] = sha((ROOT / entry).read_bytes())
    plan, selected = first, PIN
    if first["policy_files"] != actual:
        plan, selected = pinned(WAVE3, PIN_WAVE3), PIN_WAVE3
        require(plan["previous_sha256"] == PIN and not set(first["seeds"]).intersection(plan["seeds"]),
                "registration sequence")
        changed = {"created", "seeds", "policy_files", "previous_sha256"}
        require({k: v for k, v in plan.items() if k not in changed} ==
                {k: v for k, v in first.items() if k not in changed}, "quality gates changed")
    require(expected is None or expected == selected, "incorrect registration for this source")
    require(len(set(plan["seeds"])) == 2 and plan["pairs"] == 200 and not plan["sharing"], "invalid registration")
    require(actual == plan["policy_files"], "unregistered policy files or bytes")
    return dict(plan, registration_sha256=selected)


def wrong_publications(arm, truth):
    # Do not infer a withdrawal from a correct final decision. It must name
    # the earlier conclusion in the board's invalidation list.
    wrong, timeline, previous = {}, [], -1
    steps = arm["trace"]["steps"] or []
    for frame in arm["timeline"]:
        at = frame["at_ms"]
        require(at >= previous, "regressing clock")
        previous = at
        for index in frame.get("invalidated", []):
            if index in wrong:
                row = wrong[index]
                require(row["withdrawn_ms"] is None, "duplicate withdrawal")
                row.update(withdrawn_ms=at, delay_ms=at - row["published_ms"])
                timeline.append([at, index, "withdrawn"])
        for change in frame.get("changes", []):
            index = change["step"]
            require(0 < index <= len(steps), "invalid step")
            kind = steps[index - 1]["kind"]
            if kind == "fact":
                timeline.append([at, index, "provisional"])
            if kind != "conclusion":
                continue
            state = "local" if frame["action"] == "local" else "candidate"
            timeline.append([at, index, state])
            if change["claim"] != truth:
                require(index not in wrong, "duplicate decision")
                wrong[index] = dict(step=index, published_ms=at, withdrawn_ms=None, delay_ms=None)
    require(len(wrong) == arm["metrics"]["wrong_conclusions"], "wrong conclusion count differs")
    return list(wrong.values()), timeline


def evaluate(report, arm_name):
    total = Counter(correct=0, false_positives=0, abnormal_missed_including_unknown=0, unknown=0,
                    wrong_conclusions=0, withdrawn=0)
    ledger, delays = [], []
    for c in report["cases"]:
        arm, truth = c[arm_name], c["truth"]
        final = arm["verdict"]
        require(final in ("unknown", "normal", "anomaly"), "invalid verdict")
        total["correct"] += final == truth
        total["false_positives"] += truth == "normal" and final == "anomaly"
        total["abnormal_missed_including_unknown"] += truth == "anomaly" and final != "anomaly"
        total["unknown"] += final == "unknown"
        errors, states = wrong_publications(arm, truth)
        total["wrong_conclusions"] += len(errors)
        delays.extend(x["delay_ms"] for x in errors if x["delay_ms"] is not None)
        ledger.append(dict(id=c["id"], truth=truth, verdict=final, errors=errors, transitions=states))
    total["withdrawn"] = len(delays)
    total["unresolved"] = total["wrong_conclusions"] - len(delays)
    for k in ("wrong_conclusions", "correct", "false_positives"):
        require(total[k] == report[arm_name][k], "aggregate mismatch")
    require(total["unknown"] == report[arm_name]["abstained"], "unknown mismatch")
    metrics = dict(total)
    metrics["withdrawn_only_p95_ms"] = sorted(delays)[math.ceil(len(delays)*.95)-1] if delays else None
    metrics["manual_minutes_per_100"] = None
    return metrics, ledger


def compare(raw, collected):
    require(raw["seed"] == collected["seed"] and not raw["collect"] and collected["collect"], "different batches")
    for k in ("original_sha256", "reserve_sha256"):
        require(raw["collection"][k] == collected["collection"][k], "different evidence source")
    require(len(raw["cases"]) == len(collected["cases"]) == 200, "wrong denominator")
    seen, keys = set(), set()
    for i, (a, b) in enumerate(zip(raw["cases"], collected["cases"]), 1):
        require(a["id"] == b["id"] == i and a["truth"] == b["truth"], "case identity")
        require(b["collection"]["original_count"] == len(a["events"]) and
                b["events"][:len(a["events"])] == a["events"], "unmatched raw observations")
        seen.add(a["truth"])
        keys.update(e["evidence_sha256"] for e in b["events"])
        keys.update(x["proof_sha256"] for x in b["collection"]["checks"] if x.get("proof_sha256"))
    require(seen == {"normal", "anomaly"} and sum(c["truth"] == "normal" for c in raw["cases"]) == 100,
            "unexpected class balance")
    return keys


def run_one(bin_path, folder, plan, seed, arm):
    file = folder / f"{seed}-{arm}.json"
    cmd = [str(bin_path), "fact-benchmark"]
    args = ["--version", plan["version"], "--suite", plan["suite"], "--seed", str(seed), "--pairs", "200"]
    if arm == "collect":
        args.append("--collect")
    proc = subprocess.run(cmd + args, capture_output=True, check=True, timeout=120)
    with file.open("xb") as f:
        f.write(proc.stdout)
    data = json.loads(proc.stdout)
    report, pin = data["report"], data["report_sha256"]
    require(report["suite"] == plan["suite"] and report["version"] == plan["version"] and
            report["pairs"] == plan["pairs"] and report["seed"] == seed, "report mismatch")
    verified = subprocess.run(cmd + ["--verify", str(file), "--expect-sha256", pin] + plan["gates"],
                              capture_output=True, timeout=120)
    # A failed quality gate still emits the verified report. An invalid
    # replay, configuration failure or absent report must never score.
    require(verified.stdout == proc.stdout, "independent replay failed")
    diagnostics = verified.stderr.decode("utf-8", errors="strict").strip()
    require(verified.returncode == 0 or "--require-" in diagnostics, "unexpected verification failure")
    return report, dict(report_sha256=pin, gate_exit=verified.returncode, gate_result=diagnostics)


def run(bin_path, folder, expected=None):
    plan = registration(expected)
    require(bin_path.is_file() and not bin_path.is_symlink(), "local executable required")
    program_sha = sha(bin_path.read_bytes())
    folder.mkdir(mode=0o700, exist_ok=False)
    result = dict(format="sahara-r7-shadow-evaluation-v1", registration_sha256=plan["registration_sha256"],
                  automatic_sharing=False, field_verified=False, batches=[])
    evidence = set()
    for seed in plan["seeds"]:
        raw, before = run_one(bin_path, folder, plan, seed, "raw")
        collected, after = run_one(bin_path, folder, plan, seed, "collect")
        keys = compare(raw, collected)
        require(not evidence.intersection(keys), "evidence overlap")
        evidence.update(keys)
        original, old_rows = evaluate(raw, "review")
        same, base_rows = evaluate(collected, "r6")
        updated, new_rows = evaluate(collected, "review")
        blocks = ["manual_minutes_unmeasured"]
        if before["gate_exit"] or after["gate_exit"]:
            blocks.append("joint_quality")
        for k in plan["process"]:
            if k == "manual_minutes_per_100":
                continue
            regressed = updated[k] < same[k] if k == "correct" else updated[k] > same[k]
            if regressed:
                blocks.append(k)
        if updated["unresolved"]:
            blocks.append("unresolved_publications")
        p95 = updated["withdrawn_only_p95_ms"]
        if p95 is None or p95 > plan["withdrawal_p95_limit_ms"]:
            blocks.append("withdrawal_time_unverified")
        details = [{"id": i+1, "r7_raw": old_rows[i], "r6_same": base_rows[i], "r7_same": new_rows[i]}
                   for i in range(plan["pairs"])]
        archive = json.dumps(details, sort_keys=True, separators=(",", ":")).encode("ascii")
        with (folder / f"{seed}-transitions.json").open("xb") as f:
            f.write(archive)
        result["batches"].append(dict(seed=seed, unique_proofs=len(keys), raw=before, collected=after,
                                      r7_raw=original, r6_same=same, r7_same=updated,
                                      transitions_sha256=sha(archive), blockers=blocks))
    require(registration() == plan and sha(bin_path.read_bytes()) == program_sha, "inputs changed")
    result["program_sha256"] = program_sha
    with (folder / "summary.json").open("x", encoding="utf-8", newline="\n") as f:
        json.dump(result, f, sort_keys=True, indent=2)
        f.write("\n")
    return result


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--sahara", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--registration-sha256", choices=(PIN, PIN_WAVE3))
    options = parser.parse_args()
    report = run(options.sahara.absolute(), options.out, options.registration_sha256)
    for item in report["batches"]:
        print(item["seed"], "shadow", ", ".join(item["blockers"]))
    sys.exit(int(any(x["blockers"] for x in report["batches"])))
