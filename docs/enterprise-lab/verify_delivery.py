"""Offline consistency check for the development copies. No signature or deployment."""
import argparse
import hashlib
import json
from pathlib import Path
import zipfile

HERE = Path(__file__).resolve().parent


def require(condition, name):
    if not condition:
        raise ValueError(name)


def sha(handle):
    return hashlib.file_digest(handle, "sha256").hexdigest()


def file_matches(path, expected):
    require(path.is_file() and not path.is_symlink(), path.name)
    with path.open("rb") as source:
        require(sha(source) == expected, path.name)


def archive(path, expected, source):
    # The outer hash is compared before decoding any members. Never extract.
    file_matches(path, expected)
    with zipfile.ZipFile(path) as z:
        entries = z.namelist()
        require(len(entries) == source["files"] + 2 == len(set(entries)), path.name)
        require(json.loads(z.read("capture.json")) == source, "capture")
        raw = z.read("SOURCE-SHA256SUMS")
        require(hashlib.sha256(raw).hexdigest() == source["source_sha256"], "manifest")
        members = {"capture.json", "SOURCE-SHA256SUMS"}
        for line in raw.decode("ascii").splitlines():
            digest, name = line.split("  ", 1)
            member = "source/" + name
            require(member not in members, member)
            members.add(member)
            with z.open(member) as data:
                require(sha(data) == digest, member)
        require(set(entries) == members, "archive members")


def verify(folder, comparison, checks):
    require(comparison["signed"] is False and comparison["release_authorized"] is False, "scope")
    require(checks["source"] == comparison["source"], "source mismatch")
    require(json.loads((folder / "comparison.json").read_bytes()) == comparison, "comparison")
    files = comparison["builds"]["a"]
    require(files == comparison["builds"]["b"], "paired builds")
    for sub, expected in [("bin", files), ("rollback", comparison["rollback"])]:
        root = folder / sub
        require(not root.is_symlink() and {p.name for p in root.iterdir()} == set(expected), sub)
        for name, digest in expected.items():
            require(name == Path(name).name, sub)
            file_matches(root / name, digest)
    file_matches(folder / "inventory.json", comparison["inventory_sha256"])
    file_matches(folder / "SOURCE-SHA256SUMS", comparison["source"]["source_sha256"])
    for name, key in [("source.zip", "source"), ("original-source.zip", "rollback_source")]:
        archive(folder / name, checks["archive_sha256"][name], comparison[key])
    file_matches(folder.parent / "offline-tools" / "enterprise-windows-amd64.exe",
                 checks["offline_tool"]["sha256"])
    return {"files": comparison["source"]["files"], "programs": len(files),
            "rollback_programs": len(comparison["rollback"]), "archives": 2,
            "offline_tools": 1, "release_authorized": False}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("folder", type=Path, help="local delivery-build directory")
    args = parser.parse_args()
    try:
        print(json.dumps(verify(args.folder, json.loads((HERE / "delivery-comparison.json").read_bytes()),
                                json.loads((HERE / "delivery-checks.json").read_bytes()))))
    except (OSError, ValueError, IndexError, KeyError, TypeError, zipfile.BadZipFile) as e:
        raise SystemExit(f"verification failed: {e}") from None
