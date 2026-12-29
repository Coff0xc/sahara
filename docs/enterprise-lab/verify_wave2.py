"""Check the second local development snapshot without executing any artifact."""
import argparse
import json
from pathlib import Path
from zipfile import BadZipFile

from verify_delivery import file_matches, verify

HERE = Path(__file__).resolve().parent


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path, help="local delivery-build folder")
    args = parser.parse_args()
    checks = json.loads((HERE / "wave2-checks.json").read_bytes())
    comparison = json.loads((HERE / "wave2-comparison.json").read_bytes())
    try:
        result = verify(args.folder, comparison, checks)
        file_matches(args.folder.parent / "wave-frozen.jsonl", checks["suite"]["log_sha256"])
    except (OSError, ValueError, IndexError, KeyError, TypeError, BadZipFile) as err:
        raise SystemExit(f"verification failed: {err}") from None
    print(json.dumps(dict(result, test_log_verified=True)))


if __name__ == "__main__":
    main()
