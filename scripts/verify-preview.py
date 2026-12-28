#!/usr/bin/env python3
"""Check a pinned, local, unsigned Sahara kit without running anything from it."""
from __future__ import annotations

import argparse
from hashlib import sha256
import io
import json
import os
from pathlib import Path
import re
import runpy
import stat
import tarfile
import zipfile

HERE = Path(__file__).resolve().parent
BUILD = runpy.run_path(str(HERE / "build-preview.py"))
CAPTURE = BUILD["CAPTURE"]
TARGETS = {"/".join(pair) for pair in BUILD["RELEASE"]["TARGETS"]}
PACKAGED = BUILD["PACKAGED"]
MAX_ARCHIVE = BUILD["MAX_ARCHIVE"]
MAX_TOTAL = BUILD["MAX_TOTAL"]
MAX_FILES = BUILD["MAX_FILES"]
HEX = re.compile(r"[a-f0-9]{64}")


def require(condition, detail="invalid preview structure"):
    if not condition:
        raise ValueError(detail)


def strict_json(data):
    def unique(pairs):
        obj = dict(pairs)
        require(len(obj) == len(pairs), "duplicate key")
        return obj

    def invalid(_):
        raise ValueError("invalid JSON number")

    value = json.loads(data.decode("utf8"), object_pairs_hook=unique, parse_constant=invalid)
    require(type(value) is dict)
    return value


def local(directory: Path, name: str, limit: int) -> bytes:
    require(CAPTURE["portable"](name) and "/" not in name)
    file = directory / name
    before = file.lstat()
    require(stat.S_ISREG(before.st_mode) and 0 < before.st_size <= limit)
    with file.open("rb") as f:
        require(os.path.samestat(before, os.fstat(f.fileno())), "local input changed")
        data = f.read(limit + 1)
    require(len(data) == before.st_size)
    return data


def decode_archive(name: str, contents: bytes, prefix: str) -> dict[str, bytes]:
    """Read bounded members as bytes. Never pass archive paths to an extractor."""
    files = {}
    seen = set()
    directories = {}
    total = 0

    def member(path: str, size: int, mode: int, regular: bool, reader):
        nonlocal total
        require(path.startswith(prefix) and regular and CAPTURE["portable"](path), "unexpected archive entry")
        key = path[len(prefix):]
        require(key and len(path) <= BUILD["MAX_MEMBER_PATH"] and CAPTURE["SOURCE"]["register_portable_path"](key, seen, directories),
                "ambiguous archive entry")
        program = key in ("sahara", "sahara.exe")
        require(mode == (0o755 if program else 0o644), "unexpected file permissions")
        require(0 <= size <= (BUILD["MAX_PROGRAM"] if program else CAPTURE["MAX_FILE"]))
        total += size
        require(total <= MAX_TOTAL and len(files) < MAX_FILES, "preview exceeds the supported size")
        with reader() as src:
            payload = src.read(size + 1)
        require(len(payload) == size, "short archive member")
        files[key] = payload

    if name.endswith(".zip"):
        with zipfile.ZipFile(io.BytesIO(contents)) as archive:
            for info in archive.infolist():
                require(info.orig_filename == info.filename and not info.flag_bits & 1)
                mode = info.external_attr >> 16
                member(info.filename, info.file_size, stat.S_IMODE(mode), stat.S_ISREG(mode),
                       lambda: archive.open(info, "r"))
    elif name.endswith(".tar.gz"):
        with tarfile.open(fileobj=io.BytesIO(contents), mode="r|gz") as archive:
            for info in archive:
                member(info.name, info.size, info.mode, info.type == tarfile.REGTYPE and not info.linkname,
                       lambda: archive.extractfile(info))
    else:
        raise ValueError("unsupported archive")
    require(bool(files) and list(files) == sorted(files), "unordered archive")
    return files


def verify_manifest(summary: dict) -> dict:
    base = {k: v for k, v in summary.items() if k != "targets"}
    require(set(base) == {"version", "channel", "preview", "go", "signed", "control_schema", "source_archive",
                          "source_sha256", "base_commit", "repeated_build_match", "files"})
    require(base["signed"] is False and base["channel"] == "local-unsigned-preview" and
            base["repeated_build_match"] is True and re.fullmatch(r"\d+\.\d+\.\d+-dev", base["version"]))
    require(re.fullmatch(r"go\d+\.\d+\.\d+", base["go"]) and HEX.fullmatch(base["source_sha256"]))
    require(re.fullmatch(r"[a-f0-9]{40}", base["base_commit"]))
    require(all(type(base[key]) is int and 0 < base[key] <= 9999 for key in ("preview", "control_schema", "files")))
    stem = 'sahara-' + base["version"]
    suffix = '-preview-' + str(base["preview"])
    require(base["source_archive"] == stem + "-source" + suffix + ".zip")
    require(set(summary["targets"]) == TARGETS)
    for platform, item in summary["targets"].items():
        require(HEX.fullmatch(item["sha256"]) and type(item["modules"]) is int and item["modules"] >= 0)
        fields = {"sha256", "modules"}
        if platform in PACKAGED:
            fields.add("archive")
            ext = ".zip" if platform.startswith("windows/") else ".tar.gz"
            require(item["archive"] == stem + "-" + platform.replace("/", "-") + suffix + ext)
        require(set(item) == fields)
    return base


def verify_application(files, target, base, item, source):
    binary = "sahara.exe" if target.startswith("windows/") else "sahara"
    require({"LICENSE", "NOTICE", "BUILD.json", "SHA256SUMS", binary, "sahara.sbom.cdx.json",
             "START-HERE.zh-CN.md", "START-HERE.html", "docs/setup-wizard.zh-CN.md", "third_party/README.md"}
            <= set(files), "incomplete operations kit")
    sums = files["SHA256SUMS"]
    require(sums == BUILD["filesums"]({n: b for n, b in files.items() if n != "SHA256SUMS"}),
            "application file digest mismatch")
    required = {n for n in source if n.startswith("third_party/")
                or n in {"LICENSE", "NOTICE", "SECURITY.md", "LEGAL.md"} | BUILD["APP_ASSETS"]
                or n.startswith("docs/") and n.endswith((".md", ".json")) and "/production-readiness-research/" not in n}
    generated = {binary, "BUILD.json", "SHA256SUMS", "sahara.sbom.cdx.json", "START-HERE.zh-CN.md", "START-HERE.html"}
    require(set(files) == required | generated, "application files differ from approved inventory")
    # Previously frozen kits do not contain the additional synthetic domains.
    legacy = (base["version"] == "2.14.0-dev" and base["preview"] <= 8 and
              "internal/job/domains.go" not in source and
              not CAPTURE["SOURCE"]["SWARM_EXAMPLES"].intersection(source))
    if not legacy:
        require(all(source.get(n, b"").strip() for n in CAPTURE["SOURCE"]["ASSOCIATION_FIXTURES"]),
                "missing study fixture in source archive")
    manuals = BUILD["LEGACY_MANUALS"] if legacy else BUILD["REQUIRED_MANUALS"]
    assets = BUILD["LEGACY_ASSETS"] if legacy else BUILD["APP_ASSETS"]
    require(all(files.get(f"docs/{key}.zh-CN.md", b"").strip() for key in manuals),
            "required operations manual missing from both archives")
    require(all(files.get(n) for n in assets), "missing approved offline preview assets")
    documents = BUILD["MANUAL"]["document_paths"](files)
    editors = set(files) & BUILD["MANUAL"]["OFFLINE_EDITORS"]
    for n in required:
        expected = source[n]
        if n.endswith(".md") and n in documents:
            expected = BUILD["MANUAL"]["portable_markdown"](n, expected.decode("utf-8-sig"), documents, editors).encode("utf-8")
        require(files[n] == expected, "license or operational document mismatch")
    require(files["START-HERE.zh-CN.md"] == BUILD["getting_started"](target, base))
    require(sha256(files[binary]).hexdigest() == item["sha256"], "candidate program mismatch")
    require(strict_json(files["BUILD.json"]) == {**base, "target": target, "executable": binary, "sha256": item["sha256"]},
            "candidate metadata mismatch")
    bom = strict_json(files["sahara.sbom.cdx.json"])
    component = bom["metadata"]["component"]
    require(bom["bomFormat"] == "CycloneDX" and bom["specVersion"] == "1.6")
    require(component["hashes"] == [{"alg": "SHA-256", "content": item["sha256"]}]
            and component["version"] == base["version"])
    reference = [entry["bom-ref"] for entry in bom["components"]]
    require(len(reference) == len(set(reference)) == item["modules"])
    require(bom["dependencies"] == [{"ref": "sahara", "dependsOn": reference}])
    attrs = {v["name"]: v["value"] for v in component["properties"]}
    require(attrs == {"sahara:target": target, "sahara:source-sha256": base["source_sha256"],
                      "sahara:channel": base["channel"], "sahara:go-toolchain": base["go"]},
            "SBOM binding mismatch")


def verify(directory: Path, pin: str, extract: str | None = None, output: Path | None = None):
    require(HEX.fullmatch(pin), "require an independently recorded SHA256SUMS digest")
    require((output is None) == (extract is None) and extract in {None, "source", *PACKAGED})
    if output is not None:
        require(not (output.exists() or output.is_symlink()) and output.parent.is_dir() and
                not output.resolve().is_relative_to(directory.resolve()), "choose a new directory outside the kit")
    manifest = local(directory, "SHA256SUMS", 8192)
    require(sha256(manifest).hexdigest() == pin, "the approved SHA256SUMS digest does not match")
    sums = {}
    for line in manifest.decode("ascii").splitlines():
        digest, name = line.split("  ")
        require(HEX.fullmatch(digest) and name not in sums and CAPTURE["portable"](name) and "/" not in name)
        sums[name] = digest
    require(list(sums) == sorted(sums) and len(sums) == 2 + len(PACKAGED) and "PREVIEW.json" in sums)
    require(set(p.name for p in directory.iterdir()) == set(sums) | {"SHA256SUMS"}, "unexpected kit inventory")

    def checked(name):
        payload = local(directory, name, MAX_ARCHIVE)
        require(sha256(payload).hexdigest() == sums[name], "archive digest mismatch")
        return payload

    preview = strict_json(checked("PREVIEW.json"))
    base = verify_manifest(preview)
    require(set(sums) == {base["source_archive"], "PREVIEW.json",
                          *(preview["targets"][platform]["archive"] for platform in PACKAGED)})
    source = decode_archive(base["source_archive"], checked(base["source_archive"]), "sahara-source/")
    require(strict_json(source["PREVIEW.json"]) == base)
    actual = {k: v for k, v in source.items() if k not in {"PREVIEW.json", "SOURCE-SHA256SUMS"}}
    require(len(actual) == base["files"] and all(CAPTURE["allowed"](n) for n in actual))
    require({"go.mod", "go.sum", "cmd/sahara/main.go", "internal/control/web/index.html",
             "internal/app/wizardweb/index.html", "scripts/preview-manual.html"} <= set(actual))
    require(source["SOURCE-SHA256SUMS"] == BUILD["filesums"](actual) and
            sha256(source["SOURCE-SHA256SUMS"]).hexdigest() == base["source_sha256"], "source snapshot mismatch")
    selected = source if extract == "source" else {}
    for target in sorted(PACKAGED):
        item = preview["targets"][target]
        name = item["archive"]
        prefix = "" if name.endswith(".zip") else name.removesuffix(".tar.gz") + "/"
        files = decode_archive(name, checked(name), prefix)
        verify_application(files, target, base, item, actual)
        if extract == target:
            selected = files
        del files
    if output is not None:
        # Materialize only previously verified bytes, never symlinks or archive metadata.
        # Leave a partially written new folder on I/O failure. Do not remove existing data.
        output.mkdir(mode=0o700)
        for name, data in sorted(selected.items()):
            dest = output / name
            dest.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
            require(dest.resolve().is_relative_to(output.resolve()))
            with dest.open("xb") as dst:
                dst.write(data)
            if name in {"sahara.exe", "sahara"}:
                dest.chmod(0o700)
            require(sha256(dest.read_bytes()).digest() == sha256(data).digest(), "output copy mismatch")
    return {"channel": base["channel"], "checksums_sha256": pin, "files": base["files"],
            "source_sha256": base["source_sha256"], "verified_archives": len(PACKAGED) + 1,
            "extracted": extract, "signed": False, "published": False}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--directory", type=Path, required=True)
    parser.add_argument("--checksums-sha256", required=True, help="independently recorded digest of SHA256SUMS")
    parser.add_argument("--extract", choices=sorted({"source", *PACKAGED}))
    parser.add_argument("--output", type=Path, help="new directory under a trusted local parent")
    args = parser.parse_args()
    try:
        print(json.dumps(verify(args.directory, args.checksums_sha256, args.extract, args.output), sort_keys=True))
    except (KeyError, AttributeError, TypeError, ValueError, OSError, EOFError, RecursionError, zipfile.BadZipFile,
            tarfile.TarError) as exc:
        parser.error(f"validation failed ({type(exc).__name__}). Check the pin, complete kit and new output location.")
