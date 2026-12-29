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
HELPERS = ("sahara-hivm", "sahara-guest")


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


def release_changes(source, version):
    label = "Unreleased" if "-" in version else version
    sections = (source / "CHANGELOG.md").read_text(encoding="utf-8").split("\n## ")
    entries = [s.partition("\n")[2].strip() for s in sections[1:] if s.split(maxsplit=1)[:1] == [f"[{label}]"]]
    if len(entries) != 1 or not entries[0]:
        raise ValueError(f"expected one nonempty changelog entry for {label}")
    return entries[0]


def release_notes(revision, metadata, image, changes):
    version, schema = metadata["version"], metadata["control_schema"]
    guides = f"{SOURCE}/blob/{revision}/docs"
    return (
        f"# Sahara {version}\n\n"
        f"Built from `{revision}`. Control schema **{schema}**. Use `sahara version --json` to confirm both. "
        "Cross-build checks do not certify operation on the target device. "
        "Development and prerelease builds are for isolated evaluation only.\n\n"
        f"{changes}\n\n"
        "## Native installation / 原生安装\n\n"
        "Select one standalone file for your operating system and CPU. "
        "The local preview kit and its START-HERE.html are separate from this delivery.\n\n"
        "| Platform | amd64 | arm64 |\n| --- | --- | --- |\n"
        "| Windows | `sahara-windows-amd64.exe` | `sahara-windows-arm64.exe` |\n"
        "| Linux | `sahara-linux-amd64` | `sahara-linux-arm64` |\n"
        "| macOS | `sahara-darwin-amd64` | `sahara-darwin-arm64` |\n\n"
        "Verify the file against an independently authenticated digest. Copy it to a new, user-owned "
        "application directory as `sahara.exe` or `sahara`. Keep existing programs and state separate. "
        "On Linux and macOS, grant execute permission to the owner of this verified copy. "
        "Run `.\\sahara.exe self-test` or `./sahara self-test` first. "
        "For a new personal site, use `local` with the same command path.\n\n"
        "正式渠道按平台提供单独程序。先独立核对来源和摘要，再把适用程序复制到全新的个人程序目录，"
        "命名为 `sahara.exe` 或 `sahara`。保留原版和独立站点目录。先运行 `self-test`，"
        "全新站点再运行 `local`。已有站点先核对备份、版本和迁移方案，切勿覆盖旧程序或数据。\n\n"
        f"[离线安装向导]({guides}/wizard-install.zh-CN.md) · [首次设置与登录]({guides}/setup-wizard.zh-CN.md) · "
        f"[站点迁移]({guides}/site-upgrade.zh-CN.md) · "
        f"[独立中心迁移]({guides}/control-upgrade.zh-CN.md) · [离线更新]({guides}/offline-updates.zh-CN.md)\n\n"
        "## Verification / 交付核对\n\n"
        "`SHA256SUMS` covers the 12 release assets and `release-provenance.json`. "
        "A checksum list alone does not establish publisher identity. Signed offline updates require "
        "separate issuer approval, trust material and a detached signature. "
        "The source archive contains `SOURCE-SHA256SUMS`, the operating guides in `docs/`, "
        "`docs/scenarios/editor.html`, `docs/status-template-v2/editor.html` and third-party notices in `third_party/`. "
        "源码包内附逐文件清单、操作手册、离线场景与模板编辑器和依赖许可。请先核验源码包再打开其中的文件。\n\n"
        f"The Linux amd64 image contains the verified executable. Image config digest `{image['config_digest']}`. "
        "The two Linux amd64 Firecracker helpers are separate. Verify isolation and capacity on the approved host.\n\n"
        f"The schema 15 rollback drill uses `{ROLLBACK}` and its verified backup. "
        "Rehearse recovery into a separate state directory before resuming traffic. "
        f"See the [production acceptance runbook]({guides}/production-acceptance.md).\n"
    )


def write_release_inventory(stage, revision, tree, metadata, image, builds, helpers):
    """Mirror the fixed inventory consumed by internal/updates/release.go."""
    if not all(re.fullmatch(r"[0-9a-f]{40}", value) for value in (revision, tree)):
        raise ValueError("unsupported release commit or source tree identity")
    # Rehearsals may be prereleases. A numeric tag must also be usable by
    # the strict offline updater (three canonical, nonnegative 31-bit parts).
    version = metadata["version"]
    if "-" not in version and (
        not re.fullmatch(r"(?:0|[1-9][0-9]{0,9})(?:\.(?:0|[1-9][0-9]{0,9})){2}", version)
        or any(int(n) > 2**31 - 1 for n in version.split("."))
    ):
        raise ValueError("stable version incompatible with the offline updater")
    programs = {f"{system}/{arch}": f"sahara-{system}-{arch}" + (".exe" if system == "windows" else "")
                for system, arch in TARGETS}
    helper_names = {name: f"{name}-linux-amd64" for name in HELPERS}
    if ({key: path.name for key, (path, _) in builds.items()} != programs
            or {key: path.name for key, (path, _) in helpers.items()} != helper_names
            or image.get("target") != IMAGE_TARGET or image.get("archive") != "sahara-image-linux-amd64.tar"
            or image.get("control_schema") != metadata["control_schema"]):
        raise ValueError("unexpected release target inventory")
    toolchain = builds[IMAGE_TARGET][1]["GoVersion"]
    if not toolchain.startswith("go1.") or len(toolchain) > 32:
        raise ValueError("unsupported Go toolchain identity")
    expected = {
        *programs.values(), *helper_names.values(), "sahara-source.tar.gz",
        "sahara.sbom.cdx.json", "sahara-image-linux-amd64.tar", "release-notes.md",
    }
    files = {}
    if {path.name for path in stage.iterdir()} != expected:
        raise ValueError("missing or additional release assets")
    for name in sorted(expected):
        path = stage / name
        limit = 256 << 20 if name in programs.values() else 4 << 30
        if (path.is_symlink() or not path.is_file() or path.stat().st_nlink != 1
                or not 0 < path.stat().st_size <= limit):
            raise ValueError("release assets must be regular files within the offline update limits")
        files[name] = sha256(path)
    if image.get("binary_sha256") != files[programs[IMAGE_TARGET]]:
        raise ValueError("release binary differs from the verified image")
    write_json(stage / "release-provenance.json", {
        "format": 1, "source": SOURCE, "commit": revision, "tree": tree, "version": metadata["version"],
        "control_schema": metadata["control_schema"],
        "built_at": dt.datetime.now(dt.UTC).isoformat(), "go_version": toolchain,
        "programs": programs, "helpers": helper_names, "image": image, "sha256": files,
        "rollback": {"tested_commit": ROLLBACK, "schema": 15, "requires_its_verified_backup": True},
    })
    files["release-provenance.json"] = sha256(stage / "release-provenance.json")
    checksums = "".join(f"{digest}  {name}\n" for name, digest in sorted(files.items()))
    (stage / "SHA256SUMS").write_bytes(checksums.encode("ascii"))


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
        run("python3", ROOT / "scripts/package-source.py", "--release", "--output", archive)
        source = workspace / "source"
        with tarfile.open(archive) as package:
            package.extractall(source, filter="data")
        run("sha256sum", "--quiet", "--strict", "--check", "SOURCE-SHA256SUMS", cwd=source)
        run("bash", ROOT / "scripts/check-release-source.sh", archive)
        builds = {f"{system}/{arch}": build_program(source, stage, "sahara", system, arch) for system, arch in TARGETS}
        helpers = {name: build_program(source, stage, name, "linux", "amd64") for name in HELPERS}
        run("python3", source / "scripts/check-release-notices.py",
            *[binary for binary, _ in [*builds.values(), *helpers.values()]])
        if "preview-case|request-case" not in run(helpers["sahara-hivm"][0], "pool", "--help", capture=True):
            raise ValueError("high-interaction pool helper command is missing")
        binary = builds[IMAGE_TARGET][0]
        metadata = candidate_metadata(source, binary, expected_version)
        version = metadata["version"]
        image, packages = validate_image(source, binary, stage, revision, metadata, workspace)
        write_sbom(stage, version, revision, builds, helpers, image, packages)
        if (run("git", "rev-parse", "HEAD", capture=True) != revision
                or run("git", "status", "--porcelain", "--untracked-files=no", capture=True)):
            raise ValueError("tracked source changed during release verification")
        changes = release_changes(source, version)
        (stage / "release-notes.md").write_text(release_notes(revision, metadata, image, changes), encoding="utf-8")
        write_release_inventory(stage, revision, tree, metadata, image, builds, helpers)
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
