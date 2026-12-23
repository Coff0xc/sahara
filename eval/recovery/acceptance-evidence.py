#!/usr/bin/env python3
"""Bind the sanitized local rehearsal readings to a study plan."""

import argparse
import json
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--plan", required=True, type=Path)
    parser.add_argument("--replay", required=True, type=Path)
    parser.add_argument("--restore", required=True, type=Path)
    parser.add_argument("--rollback", required=True, type=Path)
    args = parser.parse_args()
    plan = json.loads(args.plan.read_text())
    runs = {
        name: json.loads(path.read_text())["acceptance"]
        for name, path in (
            ("collector_replay", args.replay),
            ("hub_restore", args.restore),
            ("version_rollback", args.rollback),
        )
    }
    print(json.dumps({
        "version": 1, "build": plan["build"], "environment": plan["environment"],
        "topology": "split", "source": "lab", "runs": runs,
    }, sort_keys=True))


if __name__ == "__main__":
    main()
