#!/usr/bin/env python3
"""Build pinned historical test inputs from an existing local Git checkout, without executing them."""
from __future__ import annotations

import argparse
from hashlib import sha256
from io import BytesIO
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import zipfile

ROOT = Path(__file__).resolve().parents[2]
BASE = "84d5a028bec9b830ac24d1e265040a233dfcc74e"
COMMITS = {
    "11": "aab68d747287cee8fd7dbe6f2c4227a2982af60b",
    "12": "307064312b584f7ab322b2e59e6f6056ad65f2da",
    "13": "89ae44030c7ad7c3a51a418acb3d7c0038003845",
    "14": "222860bbb61d4c2f79e9603118bb430975fbb449",
    "15": "d4b0888b5e06a9b5a60089bf1ad1ae385ed4e891",
    "16": "d8c99a10bf0c82fb00cfd5ccfe1e605ac157edcf",
    "17": "989f3f1eaa4a2925e0a230c9bba307012576ec97",
    "18": "294600aad1852837040854895c56906fa02b6ebc",
    "19": "e84fa1853a78c3267d9852104f0e12779849b097",
    "19_alt": "9bf8c0f1ed2ce3b8312a9fa3f1728c77179bd663",
    "20": "553705aaa5851bac76570068bcc5c16e71ce13d5",
    "21": "f965bd1cb50ff8f496fcc6d3e74379fa441c38c7",
}

PREVIEW22 = "f83258866ff6e46b11601a2c608add57062fc311b2fea1ca88ecc810e33a59a4"
TOOLCHAIN = "go1.27.5"
RECEIPT = Path(__file__).with_name("history-windows.json")
RECEIPT_SHA256 = "8e3d63907021b9442bad9898dc3a722c1cc1c58972bb6b17478a1257c77aacb2"


def check(condition, reason):
    if not condition:
        raise ValueError(reason)


def expected_pins(receipt=RECEIPT):
    raw = receipt.read_bytes()
    check(sha256(raw).hexdigest() == RECEIPT_SHA256, "unrecognized history receipt")
    data = json.loads(raw)
    check(data["format"] == "sahara-schema-history-v1" and data["go"] == TOOLCHAIN
          and data["target"] == "windows/amd64" and data["executed"] is False
          and {k: p["commit"] for k, p in data["programs"].items()} == COMMITS, "history metadata mismatch")
    return {**{k: p["sha256"] for k, p in data["programs"].items()}, "22": PREVIEW22}


def invoke(tool, args, directory, environment):
    return subprocess.run([tool, *args], check=True, stdout=subprocess.PIPE, stdin=subprocess.DEVNULL,
                          cwd=directory, env=environment, timeout=600).stdout


def extract(raw, source, state, commit):
    portable = runpy.run_path(str(ROOT / "scripts/preview_source.py"))["portable"]
    prefix = "cmd/agentharbor/" if state == "11" else "cmd/sahara/"
    files, seen = {}, set()
    with zipfile.ZipFile(BytesIO(raw)) as z:
        check(z.comment == commit.encode("ascii") and 0 < len(z.infolist()) <= 2000, "archive identity")
        check(sum(i.file_size for i in z.infolist()) <= 32 << 20, "archive size")
        for entry in z.infolist():
            if entry.is_dir():
                continue
            name = entry.filename
            check(entry.orig_filename == name and portable(name) and name.lower() not in seen and
                  entry.external_attr >> 16 in (0, 0o100644, 0o100755), "unexpected archive member")
            check(name in ("go.mod", "go.sum") or
                  name.startswith(("internal/", "pkg/", prefix)) and name.endswith((".go", ".js", ".html", ".css")),
                  "unexpected historical input")
            files[name] = z.read(entry)
            seen.add(name.lower())
    check({"go.mod", "go.sum", "internal/store/store.go", prefix + "main.go"} <= set(files), "missing source")
    version = re.search(rb"(?m)^const SchemaVersion = (\d+)$", files["internal/store/store.go"])
    check(version and version[1].decode() == state.split("_")[0], "schema source mismatch")
    source.mkdir(mode=0o700)
    records = []
    for name, raw in sorted(files.items()):
        dest = source / name
        dest.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        with dest.open("xb") as f:
            f.write(raw)
        records.append(f"{sha256(raw).hexdigest()}  {name}\n")
    return sha256("".join(records).encode("ascii")).hexdigest()


def build(directory):
    pins = expected_pins()
    git, go = shutil.which("git"), shutil.which("go")
    check(git and go, "Git and Go required")
    parent = directory.parent.resolve(strict=True)
    check(not parent.is_relative_to(ROOT) and not directory.exists() and not directory.is_symlink(),
          "choose a new private directory outside this checkout")
    directory = parent / directory.name
    env = dict(os.environ)
    for k in list(env):
        if k.startswith(("TRAP_", "SAHARA_")):
            del env[k]
    env.update(GOWORK="off", GOPROXY="off", GOFLAGS="", CGO_ENABLED="0", GOENV="off",
               GOOS="windows", GOARCH="amd64", GOAMD64="v1", GOEXPERIMENT="", GOMAXPROCS="2",
               GIT_NO_LAZY_FETCH="1", GIT_TERMINAL_PROMPT="0")
    compiler = Path(os.fsdecode(invoke(go, ["env", "GOROOT"], ROOT, env)).strip()) / "bin"
    go = compiler / ("go.exe" if os.name == "nt" else "go")
    env.update(GOTOOLCHAIN="local", PATH=str(compiler) + os.pathsep + env["PATH"])
    check(go.is_absolute() and go.is_file() and invoke(go, ["env", "GOVERSION"], ROOT, env).decode().strip() == TOOLCHAIN,
          "use the pinned Go toolchain")
    directory.mkdir(mode=0o700)
    entries = {}
    for key, commit in COMMITS.items():
        args = ["--no-replace-objects", "-c", "core.autocrlf=false", "-c", "core.eol=lf"]
        invoke(git, args + ["merge-base", "--is-ancestor", commit, BASE], ROOT, env)
        package = "cmd/agentharbor" if key == "11" else "cmd/sahara"
        inputs = ["go.mod", "go.sum", "internal", package] + ([] if key == "11" else ["pkg"])
        raw = invoke(git, args + ["archive", "--format=zip", commit, "--", *inputs], ROOT, env)
        source = directory / ("source-" + key)
        source_id = extract(raw, source, key, commit)
        dest = directory / ("schema-" + key + ".exe")
        invoke(go, ["mod", "verify"], source, env)
        invoke(go, ["build", "-p", "1", "-mod=readonly", "-trimpath", "-buildvcs=false",
                    "-ldflags=-s -w -buildid=", "-o", str(dest), "./" + package], source, env)
        check(dest.is_file() and not dest.is_symlink() and 0 < dest.stat().st_size <= 128 << 20, "missing historical build")
        pin = sha256(dest.read_bytes()).hexdigest()
        check(pin == pins[key], "unexpected historical build for schema " + key)
        entries[key] = {"commit": commit, "source_sha256": source_id, "sha256": pin}
        print(f"schema {key}  {pin}", flush=True)
    report = {"format": "sahara-schema-history-v1", "go": TOOLCHAIN, "target": "windows/amd64",
              "programs": entries, "executed": False}
    receipt = (json.dumps(report, indent=2, sort_keys=True) + "\n").encode("ascii")
    check(sha256(receipt).hexdigest() == RECEIPT_SHA256, "historical source or binary mismatch")
    with (directory / "HISTORY.json").open("xb") as stream:
        stream.write(receipt)
    print("HISTORY.json SHA-256", sha256(receipt).hexdigest())


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    try:
        build(args.output.absolute())
    except (ValueError, OSError, subprocess.SubprocessError, zipfile.BadZipFile) as exc:
        parser.exit(1, "Historical build incomplete. Check local history, private output, compiler and module cache. "
                       + (str(exc) if isinstance(exc, ValueError) else type(exc).__name__) + "\n")


if __name__ == "__main__":
    main()
