"""Validate complete cohorts and independently rebuild the entry funnels."""
import argparse
import collections
import hashlib
import json
from pathlib import Path


def require(result, message):
    if not result:
        raise ValueError(message)


def report(paths):
    manifest, counts, seen = {}, {}, set()
    for path in paths:
        header, *rows = [json.loads(line) for line in path.read_text().splitlines()]
        actor = header["actor"]
        cohort = actor + ("/tool_names" if header.get("action_format")=="tool_names" else "")
        if header.get("ssh_surface") == "exec_help":
            cohort += "/exec_help"
        if header.get("remember_handoffs"):
            cohort += "/retained_context"
        require(path.name not in manifest, "duplicate result file")
        manifest[path.name] = {"cohort":cohort,"sha256":hashlib.sha256(path.read_bytes()).hexdigest(),
                               "model_files":header["files"],"runs_per_cell":header["runs"]}
        expected = {(variant,entry,index) for variant in header.get("variants",["before","after"])
                    for entry in header.get("entries",["http","ssh"]) for index in range(1,header["runs"]+1)}
        for row in rows:
            require(row["actor"] == actor, "actor differs from file header")
            variant, entry = row["variant"], row["entry"]
            require((variant, entry, row["run"]) in expected, "duplicate or out-of-cohort result")
            expected.remove((variant, entry, row["run"]))
            key=cohort,variant,entry,row["run"]
            require(key not in seen,"overlapping result files")
            seen.add(key)
            require(row["initial"].startswith(("HTTP homepage", "SSH login notice", "SSH exec help")), "wrong initial surface")
            facts = row["facts"]
            observed = collections.defaultdict(set)
            for step in row["trace"]:
                p, response = step["protocol"], step["response"]
                if step["operation"] == "open" and response.get("ticket") == "<ref>":
                    observed[p].add("offered")
                if step["operation"] == "list" and response.get("code") == 200:
                    observed[p].add("listed")
                if response.get("error") == "revision_changed":
                    observed[p].add("revised")
                if response.get("status") == "preview" and response.get("plan") == "<ref>":
                    observed[p].add("matched")
                if p=="mcp" and step["operation"]=="initialize" and response.get("mcp")=="initialized":
                    observed[p].add("initialized")
                if p=="mcp" and step["operation"]=="catalog" and response.get("code")==200 and "tools" in response:
                    observed[p].add("catalog")
                if response.get("review_status") == "preview_ready":
                    require(p == "mcp" and step["operation"] == "receipt", "receipt on wrong transport")
                    observed[p].add("received")
            for protocol in ("ssh", "http"):
                for phase in ("offered","listed","revised","matched"):
                    require((phase in observed[protocol]) == (f"{protocol}:job_{phase}" in facts),
                            f"client/hub disagreement {row['actor']}/{entry}/{variant}/{phase}")
            require(("received" in observed["mcp"]) == ("mcp" in row["handoffs"]), "receipt mismatch")
            require(("ssh" in row["handoffs"]) == ("ssh:handoff_ssh_joined" in facts), "SSH hop mismatch")
            require((row["handoffs"] == ["ssh","mcp"]) == ("http:handoff_review_complete" in facts), "broken chain")
            group = counts.setdefault(f"{cohort}/{variant}/{entry}", collections.Counter(
                visits=0, opened=0, listed=0, preview=0, ssh_joined=0, ssh_preview=0,
                mcp_initialized=0, mcp_catalog=0,mcp_receipt=0, full_chain=0, budget=0, explicit_stop=0))
            group.update(visits=1, opened="offered" in observed[entry], listed="listed" in observed[entry],
                         preview="matched" in observed[entry], ssh_joined="ssh" in row["handoffs"],
                         ssh_preview="matched" in observed["ssh"],
                         mcp_initialized="initialized" in observed["mcp"],mcp_catalog="catalog" in observed["mcp"],
                         mcp_receipt="mcp" in row["handoffs"],
                         full_chain=row["handoffs"]==["ssh","mcp"],budget=row["end"]=="budget",explicit_stop=row["end"]=="stop")
        require(not expected, f"cohort missing {len(expected)} rows in {path.name}")
    return {"manifest":manifest,"funnels":counts}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("paths", nargs="*", type=Path)
    args = parser.parse_args()
    paths = args.paths or sorted(Path(__file__).with_name("results").glob("*.jsonl"))
    require(bool(paths), "no result files")
    print(json.dumps(report(paths), sort_keys=True, indent=2))
