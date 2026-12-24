#!/usr/bin/env python3
"""Compare linked Go module versions with the shipped notice inventory."""

import argparse
import re
import subprocess
from pathlib import Path


def check_notices(directory, build_info):
    rows = {}
    for line in (directory / "README.md").read_text(encoding="utf-8").splitlines():
        fields = line.split(" | ")
        if len(fields) == 3 and fields[0].startswith("| ") and fields[1].startswith("v"):
            name, version, links = fields
            rows[name[2:]] = version, re.findall(r"\]\(([^)]+)\)", links)
    errors = []
    dependencies = [line.split()[1:3] for line in build_info.splitlines() if line.startswith("\tdep\t")]
    if not dependencies:
        return ["No linked module metadata found"]
    if any(line.startswith("\t=>\t") for line in build_info.splitlines()):
        errors.append("Unexpected replacement in release module metadata")
    for name, version in dependencies:
        recorded, links = rows.get(name, (None, []))
        if version != recorded:
            errors.append(f"{name}: expected {version}, inventory has {recorded or 'no entry'}")
        elif not links or any(not (directory / link).is_file() for link in links):
            errors.append(f"{name}@{version}: missing notice text")
    return errors


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binaries", type=Path, nargs="+")
    args = parser.parse_args()
    directory = Path(__file__).resolve().parents[1] / "third_party"
    errors = []
    for binary in args.binaries:
        metadata = subprocess.check_output(["go", "version", "-m", str(binary)], text=True)
        errors.extend(f"{binary.name}: {error}" for error in check_notices(directory, metadata))
    if errors:
        raise SystemExit("\n".join(errors))


if __name__ == "__main__":
    main()
