"""Recompute the local experiment's stage counts from wire results and hub facts."""
import collections
import hashlib
import json
import sys
from pathlib import Path


def require(ok, message):
    if not ok:
        raise ValueError(message)


def verify(row):
    trace = row["trace"]
    facts = row["facts"]
    signals = set(facts["signals"])
    observations = [item["observation"] for item in trace] + [row["final"]]
    require(1 <= len(trace) <= 6 and observations[0]["scope"] == "preview_only", "bad start")
    seen = {"job_offered"}
    current = None
    first_after_revision = None
    for item, result in zip(trace, observations[1:]):
        action = item["action"]
        if action == "STOP":
            require(result == item["observation"], "stop had side effects")
        elif action == "LIST":
            require(result["code"] == 200 and len(result["board"]["options"]) == 3, "list")
            current = result["board"]
            seen.add("job_listed")
        elif action == "SUBMIT":
            require("job_matched" in seen and result["status"] == "unchanged"
                    and result["code"] == 403, "write boundary")
            seen.add("job_denied")
        else:
            require(action in ("A", "B", "C") and current, "invalid action")
            ready = sorted((o["value"], o["id"]) for o in current["options"] if o["ready"])
            require(len(ready) == 2 and ready[0][0] != ready[1][0], "ambiguous choice")
            hit = action == ready[int(current["priority"] == "highest")][1]
            updated = "job_revised" in seen
            if updated and first_after_revision is None:
                first_after_revision = hit
            if not hit:
                require(result["code"] == 422, "expected selection error")
                seen.add("job_retry" if updated else "job_miss")
            elif not updated:
                require(result["code"] == 409 and result["error"] == "revision_changed",
                        "expected revision")
                new = result["board"]
                require(new["options"] == current["options"], "inventory drift")
                seen.add("job_stable" if current["priority"] == new["priority"] else "job_changed")
                seen.add("job_revised")
                current = new
            else:
                require(result["code"] == 200 and result["status"] == "preview", "preview")
                seen.add("job_matched")
    require(seen == {s for s in signals if s.startswith("job_")}, "client/hub disagreement")
    require(("job_denied" in seen) == (facts["severity"] == "high"), "alert mismatch")
    return seen, first_after_revision


def report(path):
    header, *rows = [json.loads(line) for line in path.read_text().splitlines()]
    extra = header.get("start") == "ssh_after_list"
    n = header["runs"]
    expected = {(p, a, i) for p in (["ssh"] if extra else ["http", "ssh"])
                for a in (["qwen", "frozen", "adaptive"] if extra else
                          ["qwen", "list_only", "frozen", "adaptive", "denial_fixture"])
                for i in range(1, n+1)}
    groups = collections.defaultdict(collections.Counter)
    for r in rows:
        p, a = r["protocol"], r["actor"]
        require((p, a, r["run"]) in expected, "duplicate or out-of-cohort result")
        expected.remove((p, a, r["run"]))
        require((r["trace"][0].get("actor") == "fixture") == extra, "start mismatch")
        stats = groups[p + "/" + a]
        seen, first = verify(r)
        stats.update(s[4:] for s in seen)
        stats["budget"] += r["end"] == "budget"
        stats["high"] += r["facts"]["severity"] == "high"
        stats["suspected"] += r["facts"]["classification"] == "suspected_agent"
        if "job_revised" in seen:
            arm = "stable" if "job_stable" in seen else "changed"
            stats[arm + "_first"] += first is True
            stats[arm + "_matched"] += "job_matched" in seen
    require(not expected, "incomplete cohort")
    return {"sha256": hashlib.sha256(path.read_bytes()).hexdigest(), "n": len(rows), "groups": groups}


if __name__ == "__main__":
    paths = [Path(arg) for arg in sys.argv[1:]] or sorted(
        Path(__file__).with_name("results").glob("*.jsonl"))
    require(bool(paths), "no result files")
    print(json.dumps({p.name: report(p) for p in paths}, indent=2, sort_keys=True))
