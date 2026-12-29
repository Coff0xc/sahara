"""Generate a synthetic catalog in an isolated directory, never in a Go package."""
import argparse
import hashlib
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
LEGACY = {
    "catalog.go": "0c38c67c53feeec88334256b13c7ad397f2a0da636592205f40eb3f83f67661e",
    "verify-indicators.go": "59ef7ff1d90c1fa450e887fc725a5ddb41c1c6b195fc884495fa0a6ee31bb12c",
}
CATALOG = '''package main
import (
    "encoding/json"
    "os"
    "github.com/Coff0xc/sahara/internal/swarm"
)
func main() {
    if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
        "catalog": swarm.Catalog, "groups": swarm.GroupNames(),
    }); err != nil { panic(err) }
}
'''


def archive_boundary(folder):
    # Only two known, stand-alone generated mains. Never hide a package or a test.
    if folder.is_symlink() or folder.resolve() != folder:
        raise ValueError("unexpected archive path")
    files = {p.relative_to(folder).as_posix(): hashlib.sha256(p.read_bytes()).hexdigest()
             for p in folder.rglob("*.go")}
    if files != LEGACY:
        raise ValueError("unexpected Go files in QA archive, leave it unchanged")
    marker = folder / "go.mod"
    module = b"module github.com/Coff0xc/sahara/archived-qa\n"
    if not marker.exists():
        with marker.open("xb") as f:
            f.write(module)
    elif marker.read_bytes() != module:
        raise ValueError("existing module must stay unchanged")


def generate(root):
    dist = root / "dist"
    dist.mkdir(exist_ok=True)
    if dist.resolve() != dist:
        raise ValueError("unexpected dist path")
    stage = Path(tempfile.mkdtemp(prefix="_swarm-qa-", dir=dist))
    source = stage / "catalog.go"
    source.write_text(CATALOG, encoding="utf-8")
    payload = subprocess.check_output(["go", "run", str(source)], cwd=root)
    (stage / "catalog.json").write_bytes(payload)
    return stage


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--isolate-legacy", action="store_true", help="mark only the two known archived mains")
    if parser.parse_args().isolate_legacy:
        archive_boundary(ROOT / "dist" / "swarm-qa")
    else:
        print(generate(ROOT))
