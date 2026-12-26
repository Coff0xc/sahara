#!/usr/bin/env python3
"""Build and verify a release candidate without publishing it."""
import argparse
import datetime as dt
import hashlib
import json
import os
from pathlib import Path
import re
import runpy
import shutil
import subprocess
import tarfile
import tempfile
from urllib.parse import quote


ROOT = Path(__file__).resolve().parents[1]
TARGETS = [(system, arch) for system in ("linux", "darwin", "windows") for arch in ("amd64", "arm64")]
ROLLBACK = (ROOT / "scripts/schema-15.commit").read_text(encoding="ascii").strip()
MODULE = "github.com/Coff0xc/sahara"
SOURCE = "https://github.com/Coff0xc/sahara"
IMAGE_TARGET = "linux/amd64"


def run(*args, cwd=ROOT, env=None, capture=False):
    result = subprocess.run(args, cwd=cwd, env=env, text=True, stdout=subprocess.PIPE if capture else None,
                            check=True, timeout=1200)
    return result.stdout.strip() if capture else None


def sha256(path):
    with path.open("rb") as binary:
        return hashlib.file_digest(binary, "sha256").hexdigest()


def write_json(path, value):
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def component(kind, name, version):
    return {"type": "library", "name": name, "version": version,
            "purl": f"pkg:{kind}/{quote(name, safe='/')}@{quote(version, safe='')}"}


def build_program(source, output, command, system, arch):
    name = f"{command}-{system}-{arch}" + (".exe" if system == "windows" else "")
    binary = output / name
    env = {**os.environ, "GOWORK": "off", "GOFLAGS": "", "GOTOOLCHAIN": "local", "GOPROXY": "off",
           "CGO_ENABLED": "0", "GOOS": system, "GOARCH": arch}
    run("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-s -w -buildid=",
        "-o", binary, f"./cmd/{command}", cwd=source, env=env)
    build_info = json.loads(run("go", "version", "-m", "-json", binary, capture=True))
    settings = {entry["Key"]: entry.get("Value", "") for entry in build_info["Settings"]}
    if (settings.get("GOOS"), settings.get("GOARCH"), settings.get("CGO_ENABLED")) != (system, arch, "0"):
        raise ValueError(f"unexpected program target for {name}")
    if build_info["Path"] != f"{MODULE}/cmd/{command}" or any("Replace" in dep for dep in build_info["Deps"]):
        raise ValueError(f"unexpected Go source or dependencies in {name}")
    return binary, build_info


def distro_components(status_dir):
    packages = {}
    for path in sorted(status_dir.iterdir()):
        if not path.is_file() or path.suffix == ".md5sums":
            continue
        fields = dict(re.findall(r"(?m)^(Package|Version|Architecture): (.+)$", path.read_text(encoding="utf-8")))
        if {"Package", "Version", "Architecture"} <= fields.keys():
            name, version, arch = (fields[key] for key in ("Package", "Version", "Architecture"))
            entry = component("deb", "debian/" + name, version)
            entry["purl"] += "?arch=" + quote(arch, safe="")
            entry["name"] = name
            packages[entry["purl"]] = entry
    if not packages:
        raise ValueError("missing image package inventory")
    return list(packages.values())


def validate_readmes(source, metadata):
    for name in ("README.md", "README_ZH.md"):
        path = source / name
        candidates = [
            line for line in path.read_text(encoding="utf-8").splitlines()
            if line.startswith("**") and "schema " in line
        ]
        if len(candidates) != 1 or not re.search(
            r"(?<![\w.-])" + re.escape(metadata["version"]) + r"(?![\w.-])", candidates[0]
        ) or re.findall(r"\bschema (\d+)\b", candidates[0]) != [str(metadata["control_schema"])]:
            raise ValueError(f"{name} candidate version or control schema differs from the binary")


def candidate_metadata(source, binary, expected_version):
    metadata = json.loads(run(binary, "version", "--json", capture=True))
    version, schema = metadata.get("version"), metadata.get("control_schema")
    if (not isinstance(version, str) or not re.fullmatch(r"\d+\.\d+\.\d+(?:-[a-zA-Z0-9.]+)?", version)
            or type(schema) is not int or schema < 1):
        raise ValueError("invalid candidate version or control schema")
    if run(binary, "version", capture=True) != f"sahara {version}":
        raise ValueError("candidate version output disagrees with JSON")
    if expected_version and version != expected_version:
        raise ValueError(f"candidate version {version} differs from tag version {expected_version}")
    validate_readmes(source, metadata)
    support = runpy.run_path(str(source / "deploy" / "backup_support.py"))
    if support.get("MAX_CONTROL_SCHEMA") != schema:
        raise ValueError("production backup control schema differs from the binary")
    return metadata


def validate_image(source, binary, output, revision, metadata, workspace):
    version, schema = metadata["version"], metadata["control_schema"]
    prepared = workspace / "image-context"
    (prepared / "out/data").mkdir(parents=True)
    (prepared / "out/data/.keep").touch()
    shutil.copy2(binary, prepared / "out/sahara")
    image = "sahara-rehearsal:" + workspace.name.lower()
    run("docker", "buildx", "build", "--load", "--platform", IMAGE_TARGET,
        "--build-context", f"prebuilt={prepared}", "--build-arg", "SAHARA_BINARY_SOURCE=prebuilt",
        "--build-arg", f"SAHARA_VERSION={version}", "--build-arg", f"SAHARA_REVISION={revision}",
        "--label", f"org.sahara.control-schema={schema}",
        "--tag", image, source)
    try:
        info, = json.loads(run("docker", "image", "inspect", image, capture=True))
        labels = info["Config"]["Labels"]
        if (f"{info['Os']}/{info['Architecture']}" != IMAGE_TARGET or info["Config"]["User"] != "10001:10001"
                or labels.get("org.opencontainers.image.revision") != revision
                or labels.get("org.opencontainers.image.version") != version
                or labels.get("org.sahara.control-schema") != str(schema)
                or labels.get("org.opencontainers.image.source") != SOURCE):
            raise ValueError("image metadata or runtime identity mismatch")
        container = run("docker", "create", "--network", "none", image, "version", "--json", capture=True)
        try:
            run("docker", "cp", f"{container}:/sahara", workspace / "image-sahara")
            if sha256(workspace / "image-sahara") != sha256(binary):
                raise ValueError("image program does not match the Linux release artifact")
            run("docker", "cp", f"{container}:/var/lib/dpkg/status.d", workspace / "dpkg-status")
            packages = distro_components(workspace / "dpkg-status")
            if json.loads(run("docker", "start", "-a", container, capture=True)) != metadata:
                raise ValueError("image reported a different version or control schema")
        finally:
            run("docker", "rm", container, capture=True)
        archive = output / "sahara-image-linux-amd64.tar"
        run("docker", "image", "save", "--output", archive, image)
        # Record the image config digest used by Docker and the pinned Debian base.
        base = next(line.split()[1] for line in (source / "Dockerfile").read_text().splitlines()
                    if line.startswith("FROM gcr.io/distroless/"))
        return {"target": IMAGE_TARGET, "config_digest": info["Id"], "base": base,
                "control_schema": schema, "binary_sha256": sha256(binary),
                "archive": archive.name, "load_reference": image}, packages
    finally:
        run("docker", "image", "rm", image, capture=True)


def write_sbom(output, version, revision, builds, helpers, image, packages):
    toolchain = {info["GoVersion"] for _, info in [*builds.values(), *helpers.values()]}
    if len(toolchain) != 1:
        raise ValueError("release targets used different Go toolchains")
    bundled = {}
    linked = {}
    for target, (_, info) in {**builds, **{f"{name}/linux/amd64": artifact for name, artifact in helpers.items()}}.items():
        linked[target] = []
        for dep in info["Deps"]:
            entry = component("golang", dep["Path"], dep["Version"])
            key = entry["purl"]
            if key not in bundled:
                bundled[key] = dict(entry, properties=[])
            bundled[key]["properties"].append({"name": "sahara:linked-target", "value": target})
            linked[target].append(key)
    runtime_deps = sorted({key for target in builds for key in linked[target]})
    program = {**component("golang", MODULE, version), "type": "application", "bom-ref": "sahara",
               "externalReferences": [{"type": "vcs", "url": f"{SOURCE}/commit/{revision}"}],
               "properties": [{"name": "sahara:go-toolchain", "value": toolchain.pop()}]}
    base = {"type": "container", "name": image["base"], "bom-ref": "image-base",
            "properties": [{"name": "sahara:image-target", "value": image["target"]}]}
    applications = [{**component("golang", MODULE + "/cmd/" + name, version), "type": "application",
                     "bom-ref": name, "properties": [{"name": "sahara:linked-target", "value": "linux/amd64"}]}
                    for name in helpers]
    for key, entry in bundled.items():
        entry["bom-ref"] = key
    for entry in packages:
        entry["bom-ref"] = entry["purl"]
    write_json(output / "sahara.sbom.cdx.json", {
        "bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1,
        "metadata": {"component": program}, "components": [*bundled.values(), *applications, base, *packages],
        "dependencies": [{"ref": "sahara", "dependsOn": [*runtime_deps, "image-base"]},
                         *({"ref": name, "dependsOn": linked[f"{name}/linux/amd64"]} for name in helpers),
                         {"ref": "image-base", "dependsOn": [entry["bom-ref"] for entry in packages]}],
    })


def build(output, expected_version):
    if run("git", "status", "--porcelain", "--untracked-files=no", capture=True):
        raise ValueError("release requires a clean tracked checkout")
    revision = run("git", "rev-parse", "HEAD", capture=True)
    tree = run("git", "rev-parse", "HEAD^{tree}", capture=True)
    run("git", "merge-base", "--is-ancestor", ROLLBACK, revision)
    if output.exists():
        raise ValueError("choose a new release output directory")
    output.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="release-", dir=output.parent) as scratch:
        workspace = Path(scratch)
        stage = workspace / "artifacts"
        stage.mkdir()
        archive = stage / "sahara-source.tar.gz"
        run("go", "mod", "download")
        run("python3", ROOT / "scripts/package-source.py", "--output", archive)
        source = workspace / "source"
        with tarfile.open(archive) as package:
            package.extractall(source, filter="data")
        run("bash", ROOT / "scripts/check-release-source.sh", archive)
        builds = {f"{system}/{arch}": build_program(source, stage, "sahara", system, arch) for system, arch in TARGETS}
        helpers = {name: build_program(source, stage, name, "linux", "amd64")
                   for name in ("sahara-hivm", "sahara-guest")}
        run("python3", source / "scripts/check-release-notices.py",
            *[binary for binary, _ in [*builds.values(), *helpers.values()]])
        if "preview-case|request-case" not in run(helpers["sahara-hivm"][0], "pool", "--help", capture=True):
            raise ValueError("high-interaction pool helper command is missing")
        binary = builds[IMAGE_TARGET][0]
        metadata = candidate_metadata(source, binary, expected_version)
        version, schema = metadata["version"], metadata["control_schema"]
        image, packages = validate_image(source, binary, stage, revision, metadata, workspace)
        write_sbom(stage, version, revision, builds, helpers, image, packages)
        if (run("git", "rev-parse", "HEAD", capture=True) != revision
                or run("git", "status", "--porcelain", "--untracked-files=no", capture=True)):
            raise ValueError("tracked source changed during release verification")
        (stage / "release-notes.md").write_text(
            f"# Sahara {version}\n\n"
            f"Built from `{revision}`. Verified an independent source archive and all six Linux, macOS and Windows "
            f"programs (amd64 and arm64). The Linux amd64 image contains the identical verified executable.\n\n"
            f"The control database uses schema **{schema}**. The binary reports its version and schema with "
            "`sahara version --json`. Validate any required migration on a verified backup in a separate "
            "state directory before cutover.\n\n"
            "The separate Linux amd64 Firecracker pool and guest programs provide the reviewed case handoff. "
            "Hardware isolation, guest input and capacity must be verified on the approved host.\n\n"
            f"Image config digest `{image['config_digest']}`. Verify all files using `SHA256SUMS`. "
            "See `release-provenance.json`, the CycloneDX inventory and `third_party/` in the source archive.\n\n"
            f"The rollback drill uses `{ROLLBACK}` and its schema 15 backup. Restore a matching checkpoint "
            "to a separate state directory before resuming traffic.\n\n"
            "Deployment scope, pilot features, evaluation gaps and operator sign-off are documented in the "
            f"[production acceptance runbook]({SOURCE}/blob/{revision}/docs/production-acceptance.md).\n",
            encoding="utf-8",
        )
        files = {path.name: sha256(path) for path in sorted(stage.iterdir())}
        write_json(stage / "release-provenance.json", {
            "format": 1, "source": SOURCE, "commit": revision, "tree": tree, "version": version,
            "control_schema": schema,
            "built_at": dt.datetime.now(dt.UTC).isoformat(), "go_version": builds[IMAGE_TARGET][1]["GoVersion"],
            "programs": {target: path.name for target, (path, _) in builds.items()},
            "helpers": {name: path.name for name, (path, _) in helpers.items()}, "image": image, "sha256": files,
            "rollback": {"tested_commit": ROLLBACK, "schema": 15, "requires_its_verified_backup": True},
        })
        files["release-provenance.json"] = sha256(stage / "release-provenance.json")
        checksums = "".join(f"{digest}  {name}\n" for name, digest in sorted(files.items()))
        (stage / "SHA256SUMS").write_text(checksums, encoding="ascii")
        run("sha256sum", "--strict", "--check", "SHA256SUMS", cwd=stage)
        stage.rename(output)
    print(f"Verified candidate {version} at {revision} ({len(builds)} runtime programs, {len(helpers)} isolation helpers, {IMAGE_TARGET} image)")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--expect-version", help="Require the embedded version to match an exact release tag")
    args = parser.parse_args()
    try:
        build(args.output.resolve(), args.expect_version)
    except (ValueError, OSError, subprocess.SubprocessError) as error:
        raise SystemExit(f"Release verification failed: {error}") from error


if __name__ == "__main__":
    main()
