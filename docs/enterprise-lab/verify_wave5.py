"""Recheck the local wave 5 bundle. Does not run programs or authorize deployment."""

import argparse
import json
from pathlib import Path
from zipfile import BadZipFile

from verify_wave4 import check

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="dist/_enterprise-lab-02")
    args = parser.parse_args()
    try:
        print(json.dumps(check(args.root.resolve(strict=True), "wave5"), sort_keys=True))
    except (OSError, ValueError, TypeError, IndexError, KeyError, BadZipFile) as exc:
        raise SystemExit(f"verification failed: {exc}") from None
