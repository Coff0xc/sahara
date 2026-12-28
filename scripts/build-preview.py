#!/usr/bin/env python3
"""Build unsigned local previews from a frozen source tree. Never publish or sign."""
from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import platform
import runpy
import shutil
import stat
import tarfile
import zipfile

HERE = Path(__file__).resolve().parent
CAPTURE = runpy.run_path(str(HERE / "preview_source.py"))
RELEASE = runpy.run_path(str(HERE / "build-release.py"))
NOTICES = runpy.run_path(str(HERE / "check-release-notices.py"))
MANUAL = runpy.run_path(str(HERE / "preview_manual.py"))
PACKAGED = {"windows/amd64", "linux/amd64", "linux/arm64"}
FIXED_UNIX_TIME = 315532800
MAX_ARCHIVE = 160 << 20
MAX_TOTAL = 256 << 20
MAX_FILES = 8192
MAX_PROGRAM = 128 << 20
MAX_MEMBER_PATH = 390


def encoded(value) -> bytes:
    return (json.dumps(value, indent=2, sort_keys=True, ensure_ascii=False) + "\n").encode("utf-8")


def checksum(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def filesums(files: dict[str, bytes]) -> bytes:
    return "".join(f"{checksum(data)}  {name}\n" for name, data in sorted(files.items())).encode("utf-8")


def members(files: dict[str, bytes], prefix: str):
    seen = set()
    directories = {}
    if not 0 < len(files) <= MAX_FILES:
        raise ValueError("invalid archive file count")
    total = 0
    for short, data in sorted(files.items()):
        name = f"{prefix}/{short}" if prefix else short
        if (len(name) > MAX_MEMBER_PATH or not CAPTURE["portable"](name)
                or not CAPTURE["SOURCE"]["register_portable_path"](name, seen, directories)):
            raise ValueError("invalid archive member")
        program = short in ("sahara", "sahara.exe")
        total += len(data)
        if len(data) > (MAX_PROGRAM if program else CAPTURE["MAX_FILE"]) or total > MAX_TOTAL:
            raise ValueError("preview exceeds the supported size")
        yield name, data, 0o755 if program else 0o644


def archive(destination: Path, files: dict[str, bytes], prefix=""):
    entries = list(members(files, prefix))
    if destination.name.endswith(".zip"):
        with zipfile.ZipFile(destination, mode="x") as out:
            for name, data, mode in entries:
                info = zipfile.ZipInfo(name, (1980, 1, 1, 0, 0, 0))
                info.create_system = 3
                info.external_attr = (stat.S_IFREG | mode) << 16
                out.writestr(info, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=6)
        if destination.stat().st_size > MAX_ARCHIVE:
            raise ValueError("preview archive exceeds the supported size")
        with zipfile.ZipFile(destination) as check:
            if check.namelist() != [n for n, _, _ in entries] or check.testzip():
                raise ValueError("ZIP inventory or CRC verification failed")
            for name, data, mode in entries:
                if check.read(name) != data or check.getinfo(name).external_attr >> 16 != stat.S_IFREG | mode:
                    raise ValueError("ZIP verification failed")
        return
    if not destination.name.endswith(".tar.gz"):
        raise ValueError("unsupported local archive")
    with destination.open("xb") as f, gzip.GzipFile(filename="", mode="wb", fileobj=f, mtime=0, compresslevel=6) as gz:
        with tarfile.open(fileobj=gz, mode="w|", format=tarfile.PAX_FORMAT) as out:
            for name, data, mode in entries:
                info = tarfile.TarInfo(name)
                info.mode, info.mtime, info.size = mode, FIXED_UNIX_TIME, len(data)
                out.addfile(info, io.BytesIO(data))
    if destination.stat().st_size > MAX_ARCHIVE:
        raise ValueError("preview archive exceeds the supported size")
    with tarfile.open(destination, mode="r:gz") as check:
        if check.getnames() != [n for n, _, _ in entries]:
            raise ValueError("tar inventory verification failed")
        for name, data, mode in entries:
            info = check.getmember(name)
            if not info.isfile() or info.mode != mode or check.extractfile(info).read() != data:
                raise ValueError("tar verification failed")


def sbom(info: dict, metadata: dict, target: str, digest: str) -> bytes:
    entries = []
    for dep in sorted(info["Deps"], key=lambda d: d["Path"]):
        part = RELEASE["component"]("golang", dep["Path"], dep["Version"])
        part["bom-ref"] = part["purl"]
        entries.append(part)
    app = RELEASE["component"]("golang", RELEASE["MODULE"], metadata["version"])
    app.update({"type": "application", "bom-ref": "sahara", "hashes": [{"alg": "SHA-256", "content": digest}],
                "properties": [{"name": "sahara:channel", "value": "local-unsigned-preview"},
                               {"name": "sahara:source-sha256", "value": metadata["source_sha256"]},
                               {"name": "sahara:go-toolchain", "value": info["GoVersion"]},
                               {"name": "sahara:target", "value": target}]})
    return encoded({"bomFormat": "CycloneDX", "specVersion": "1.6", "version": 1, "metadata": {"component": app},
                    "components": entries, "dependencies": [{"ref": "sahara", "dependsOn": [c["bom-ref"] for c in entries]}]})


def getting_started(target: str, metadata: dict) -> bytes:
    program = r".\sahara.exe" if target.startswith("windows") else "./sahara"
    windows = target.startswith("windows")
    menu = """
## 双击启动

将整包解压到自己的程序目录，双击 ~sahara.exe~。按回车退出菜单。

1. 选 **4** 自检。通过后重新打开程序，选 **1**，在限时向导中创建并启动站点。
2. 保持启动窗口打开，按[首次登录说明](docs/setup-wizard.zh-CN.md)连接管理台。另开窗口选 **5** 查看状态。
3. 需要验证第一条记录时选 **7**。该操作写入一条示例事件。将事件 ID 粘贴到[事件检索](docs/event-search.zh-CN.md)打开会话。
4. 在启动窗口按 Ctrl+C，等三个角色退出后再选 **6** 做停机检查。

菜单 1、5、6、7 只操作默认目录。升级或恢复后，用 **8** 选择已有目录。完全停机后可以选 **9** 运行[备份向导](docs/site-snapshots.zh-CN.md)。本机控制库 22 可用 **10** 打开[升级向导](docs/site-upgrade.zh-CN.md)，保留原站并迁移到新目录。
""" if windows else ""
    return f"""# 第一次运行 Sahara

适用于 {target}，控制库 schema {metadata['control_schema']}。此包没有正式签名。仅用于授权的隔离环境。
不要在公网或现有生产数据库上直接试用。SHA-256 用于核对完整性，不能证明发布者身份。

{menu}
## 终端启动与核对

1. 先把整包解压到自己的目录，使用自己的非特权账号，在包含本程序的目录打开终端。
2. 在终端执行 ~{program} version --json~ 核对版本。执行 ~{program} self-test~ 在临时目录检查本机运行条件。
   通过后用 ~{program} local --show-path~ 查看独立数据目录。遇到权限提示时，先读[私有目录检查](docs/private-dir.zh-CN.md)。
3. 执行 ~{program} local~。首次按终端提示在本机打开限时向导，检查端口与目录，选择“创建并启动”。
4. 等终端显示站点已启动。按 [向导说明](docs/setup-wizard.zh-CN.md) 完成本机登录。
   使用独立的人工账号管理团队权限，避免向他人分享管理员令牌、配置文件或登录截图。
5. 在另一个终端执行 ~{program} local --status~ 查看状态和控制台地址。
6. 可选。在已授权的测试站点运行 ~{program} local --sample~，向本机发送一次示例访问并写入统计。
   将返回的事件 ID 粘贴到[事件检索](docs/event-search.zh-CN.md)，核对 HTTP 记录并打开会话。按[第一宗调查](docs/first-investigation.zh-CN.md)试用案件分派和审批。
7. 返回启动窗口按 Ctrl+C 停止前台服务，等三个角色退出。用 ~{program} local --doctor~ 检查停机状态。
   下次运行 ~{program} local~ 即可使用已有个人站点。
8. 站点正常停止后，按[整站快照](docs/site-snapshots.zh-CN.md)使用 ~{program} backup-wizard~ 备份或试恢复。密钥和归档分开保管。

有多个节点时，用[协议运行状态](docs/protocol-health.zh-CN.md)核对实际启用情况。需要恢复账号和节点的站点，在故障前先准备独立的[授权基线](docs/access-baseline.zh-CN.md)。

## 升级已有站点

先确认控制库版本。开发版程序的版本字符串可能相同。保留原站点和旧程序，关闭全部角色与自动拉起任务。

- 本机三角色站点的控制库 22 先用原程序执行停机检查。阅读[迁移步骤与限制](docs/site-upgrade.zh-CN.md)，准备独立密钥、备份和新目录。
  用本包程序执行 ~{program} site-upgrade --site OLD --output NEW --key FILE.key --backup NEW.tar.age~。
  该命令先生成并回读旧库加密备份，只迁移新副本。替换全部路径参数后再使用。
- 独立中心的控制库 22 必须先核对[独立迁移与回退](docs/control-upgrade.zh-CN.md)。本版中心和网关启动时会拒绝旧库，混用历史程序仍可能改写原库。请勿对独立中心使用本机站点命令。
- 本机三角色站点的控制库 23 可按[整站快照](docs/site-snapshots.zh-CN.md)备份与恢复。独立且未配对的中心另见[独立中心快照](docs/control-snapshot.zh-CN.md)。其他版本或拓扑需另行核实。

复查新目录、撤权记录和 SIEM 游标。使用 ~{program} doctor --site NEW~ 确认后只启动新站点
~{program} start --site NEW~。切勿同时启动两个副本。自选目录的状态命令为 ~{program} local --site NEW --status~。
可先[估算留存和断线所需空间](docs/capacity-plan.zh-CN.md)。运行故障见[本机排障报告](docs/support-report.zh-CN.md)和[站点状态与恢复](docs/site-runtime.zh-CN.md)。移除服务前请读[停用与恢复](docs/site-retirement.zh-CN.md)。

## 包内材料

- ~BUILD.json~ 标识本地快照、编译器、目标平台、程序摘要及匹配的源码包。
- ~SHA256SUMS~ 列出包内文件。源码包包含实际使用的程序源码、依赖清单和测试材料，构建须已有相应 Go 模块缓存。
- 如需把已经独立核验的程序复制到全新的私有目录，按[离线安装向导](docs/wizard-install.zh-CN.md)操作，准备程序本身的可信 SHA-256。
- ~sahara.sbom.cdx.json~ 列出本程序链接的 Go 模块。许可证、第三方声明分别见 LICENSE、NOTICE、third_party。
- [站点管理](docs/setup.zh-CN.md)、[操作员](docs/operator-access.zh-CN.md)、[多中心状态](docs/sites-status.zh-CN.md)、[离线样本检疫](docs/quarantine.zh-CN.md)。
- 用浏览器打开包内的 ~docs/status-template-v2/editor.html~ 编排[只读状态模板](docs/status-template-v2/README.zh-CN.md)。先用合成样例练习，保存后仍需通过本机程序校验。
- 使用 ~docs/scenarios/editor.html~ 离线编排[合成业务场景](docs/scenarios/README.zh-CN.md)，再用本机程序核验导出内容。
- [同案签名对照](docs/case-comparison.zh-CN.md)与[正常任务的离线行为评测](docs/behavior-study.zh-CN.md)使用各自批准的独立材料。支持本机离线报告。

Local unsigned preview for authorized evaluation. Start with ~{program} local~.
Keep the previous binary and an independently verified backup before migrating a site.
A preview does not authorize a production deployment or an automatic update.
""".replace("~", chr(96)).encode("utf-8")


def host_target() -> str:
    system = platform.system().lower()
    machine = platform.machine().lower()
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}.get(machine)
    if (system, arch) not in RELEASE["TARGETS"]:
        raise ValueError("unsupported preview build host")
    return f"{system}/{arch}"


def local_toolchain():
    # A Go launcher may be older than the compiler already selected and
    # cached for go.mod. Pin that installed binary for all child processes.
    offline = {**os.environ, "GOPROXY": "off", "GOWORK": "off", "GOFLAGS": ""}
    root = Path(RELEASE["run"]("go", "env", "GOROOT", capture=True, env=offline))
    compiler = root / "bin" / ("go.exe" if os.name == "nt" else "go")
    if not root.is_absolute() or not compiler.is_file():
        raise ValueError("required local Go toolchain is unavailable")
    os.environ["PATH"] = str(compiler.parent) + os.pathsep + os.environ["PATH"]
    os.environ["GOTOOLCHAIN"] = "local"
    os.environ["GOPROXY"] = "off"
    os.environ["GOWORK"] = "off"
    os.environ["GOFLAGS"] = ""

LEGACY_MANUALS = (
    "setup-wizard", "wizard-install", "site-runtime", "site-retirement", "site-upgrade", "site-snapshots",
    "setup", "operator-access", "sites-status", "event-search", "health-operations",
    "storage-operations", "offline-updates", "self-test", "control-upgrade", "ai-journal",
    "agent-deadletter", "pilot-acceptance", "fleet-cold-recovery", "managed-outage-acceptance",
    "first-investigation", "private-dir", "access-baseline", "protocol-health",
    "capacity-plan", "control-snapshot", "notification-wecom", "support-report",
    "offline-source-context", "technique-review", "quarantine", "scenario-management", "operations-reports", "local-preview",
    "status-template-v2/README", "scenarios/README", "behavior-study", "case-comparison", "device-handoff-acceptance",
    "directory-review", "analytics", "mysql-compatibility", "smtp-starttls",
)
REQUIRED_MANUALS = (*LEGACY_MANUALS, *CAPTURE["SOURCE"]["SWARM_GUIDES"])
STATUS_EDITOR = "docs/status-template-v2/editor.html"
SCENARIO_EDITOR = "docs/scenarios/editor.html"
LEGACY_ASSETS = {STATUS_EDITOR, SCENARIO_EDITOR, "docs/directory-review.schema.json"}
APP_ASSETS = LEGACY_ASSETS | CAPTURE["SOURCE"]["SWARM_EXAMPLES"] | CAPTURE["SOURCE"]["SWARM_RESULTS"]


def application_files(source_files, info, metadata, target, program):
    files = {n: b for n, b in source_files.items() if n.startswith("third_party/")
             or n in {"LICENSE", "NOTICE", "LEGAL.md", "SECURITY.md"} | APP_ASSETS or
             (n.startswith("docs/") and (n.endswith(".md") or n.endswith(".json"))
              and "/production-readiness-research/" not in n)}
    for name in REQUIRED_MANUALS:
        if not files.get(f"docs/{name}.zh-CN.md", b"").strip():
            raise ValueError("missing preview manual: " + name)
    for asset in sorted(APP_ASSETS):
        if not files.get(asset):
            raise ValueError("missing offline preview asset: " + asset)
    binary = "sahara.exe" if target.startswith("windows") else "sahara"
    files[binary] = program
    digest = checksum(program)
    files["BUILD.json"] = encoded({**metadata, "target": target, "executable": binary, "sha256": digest})
    files["sahara.sbom.cdx.json"] = sbom(info, metadata, target, digest)
    files["START-HERE.zh-CN.md"] = getting_started(target, metadata)
    files["START-HERE.html"] = MANUAL["render"](files, target, metadata, source_files.get("scripts/preview-manual.html"))
    files["SHA256SUMS"] = filesums(files)
    return files


def build(stage: Path, output: Path, number: int) -> dict:
    if number < 1 or number > 9999 or output.exists() or output.is_symlink():
        raise ValueError("specify a new preview directory and a positive preview number")
    stage = stage.resolve()
    root = CAPTURE["ROOT"]
    output = output.resolve()
    if output.is_relative_to(stage) or (output.is_relative_to(root) and not output.is_relative_to(root / "dist")):
        raise ValueError("keep preview output in dist or outside the repository and stage")
    captured = CAPTURE["capture"](root, stage)
    source = stage / "source"
    checksums = (stage / "SOURCE-SHA256SUMS").read_bytes()
    names = tuple(line.split("  ", 1)[1] for line in checksums.decode("ascii").splitlines())
    twin = stage / "repeat-source"
    twin.mkdir(mode=0o700)
    if CAPTURE["manifest"](source, names, twin) != checksums:
        raise ValueError("source copy changed before build")
    first, second, ready = stage / "first", stage / "second", stage / "packages"
    for folder in (first, second, ready):
        folder.mkdir(mode=0o700)
    offline = {**os.environ, "GOPROXY": "off", "GOWORK": "off", "GOFLAGS": "", "GOTOOLCHAIN": "local"}
    RELEASE["run"]("go", "mod", "verify", cwd=source, env=offline)
    host = host_target()
    builds = {}
    for system, arch in sorted(RELEASE["TARGETS"], key=lambda t: "/".join(t) != host):
        target = f"{system}/{arch}"
        print("Checking two builds of " + target, flush=True)
        binary, info = RELEASE["build_program"](source, first, "sahara", system, arch)
        compare, again = RELEASE["build_program"](twin, second, "sahara", system, arch)
        if RELEASE["sha256"](binary) != RELEASE["sha256"](compare) or info != again:
            raise ValueError("repeated build mismatch: " + target)
        linked = RELEASE["run"]("go", "version", "-m", binary, capture=True)
        issues = NOTICES["check_notices"](source / "third_party", linked)
        if issues:
            raise ValueError("\n".join(issues))
        builds[target] = (binary, info)
        if target == host:
            candidate = RELEASE["candidate_metadata"](source, binary, None)
            if not candidate["version"].endswith("-dev"):
                raise ValueError("local previews require a development version")
    toolchains = {info["GoVersion"] for _, info in builds.values()}
    if len(toolchains) != 1:
        raise ValueError("inconsistent Go toolchains")
    version = candidate["version"]
    basename = f"sahara-{version}"
    archive_name = f"{basename}-source-preview-{number}.zip"
    metadata = {**captured, "channel": "local-unsigned-preview", "preview": number, "signed": False,
                "version": version, "control_schema": candidate["control_schema"], "go": toolchains.pop(),
                "source_archive": archive_name, "repeated_build_match": True}
    if (checksum(checksums) != captured["source_sha256"]
            or any(CAPTURE["manifest"](s, names) != checksums for s in (source, twin))):
        raise ValueError("staged source content changed")
    source_files = {n: (source / n).read_bytes() for n in names}
    if filesums(source_files) != checksums:
        raise ValueError("source archive differs from staged inputs")
    archive(ready / archive_name, {**source_files, "SOURCE-SHA256SUMS": checksums,
                                  "PREVIEW.json": encoded(metadata)}, "sahara-source")
    targets = {}
    for target, (binary, info) in sorted(builds.items()):
        item = {"sha256": RELEASE["sha256"](binary), "modules": len(info["Deps"])}
        if target in PACKAGED:
            suffix = ".zip" if target.startswith("windows") else ".tar.gz"
            prefix = f"{basename}-{target.replace('/', '-')}-preview-{number}"
            name = prefix + suffix
            files = application_files(source_files, info, metadata, target, binary.read_bytes())
            archive(ready / name, files, "" if suffix == ".zip" else prefix)
            item["archive"] = name
        targets[target] = item
    summary = {**metadata, "targets": targets}
    (ready / "PREVIEW.json").write_bytes(encoded(summary))
    sums = {p.name: RELEASE["sha256"](p) for p in sorted(ready.iterdir())}
    (ready / "SHA256SUMS").write_bytes("".join(f"{v}  {k}\n" for k, v in sums.items()).encode("ascii"))
    output.mkdir(mode=0o700)
    for name in [*sums, "SHA256SUMS"]:
        src = ready / name
        dst = output / name
        with dst.open("xb") as f, src.open("rb") as data:
            shutil.copyfileobj(data, f)
        if RELEASE["sha256"](dst) != RELEASE["sha256"](src):
            raise ValueError("preview copy mismatch")
    return summary


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--stage", type=Path, required=True, help="new private directory outside this checkout")
    parser.add_argument("--output", type=Path, required=True, help="new local preview directory")
    parser.add_argument("--number", type=int, required=True)
    args = parser.parse_args()
    local_toolchain()
    print(json.dumps(build(args.stage, args.output, args.number), indent=2))
