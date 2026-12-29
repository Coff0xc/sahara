"""Build or verify a separate, incomplete-by-design guide supplement.

Only locally trusted scripts supply policy. Never import or run anything from
the input capture, destination, or a linked document. Exit 1 keeps unresolved
links visible. Exit 2 rejects invalid evidence or a failed safety check.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import runpy
import tempfile
from collections import Counter
from pathlib import Path, PurePosixPath
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
GUIDES = runpy.run_path(str(ROOT / "scripts/check_guides.py"))
PREVIEW = runpy.run_path(str(ROOT / "scripts/preview_source.py"))
SOURCE = PREVIEW["SOURCE"]
WORKLIST = "docs/enterprise-honeynet-worklist.json"
# Exact reviewed public text, canonical Git line endings. This never changes
# the official source inventory. Only the public notice is allowed in evidence.
TRACKED = {
    "docs/agent-pilot/README.md": (
        "fe750173e90046d3eaac16f9770385dc0b5582f54155ff5ebb59c516649058cc"
    ),
    "docs/evidence/README.md": "9c25f1956f759af7b0921d5ea9e51662c3ac24e1bd72ea96e7ef085422831dd8",
    "deploy/admin-https.md": "75f29d4951371548e89ada93b2e0070135d1af62cd6677ffed86fcb36f8a3a56",
    "deploy/node-egress.md": "0e12f7f35af71286c9f8a90e5e2f6f2ba9e14b19a84be8639d86ba3e5f605d03",
    "compose.yaml": "31d3ec9e920957f9a5cef83f9a1f17962a95bf906c7a7754ad25ad0a8fee509a",
    "deploy/compose.node.yaml": "fefeb7653240be2a1a6315fb1bd3ab606c94e7cf8ef1dafc9be41b054fda4e55",
    "deploy/compose.hub.yaml": "59151c73fdf8c90a37bdfc07e3fd1a4b2c5382f328b915e80521da070d116e99",
    "deploy/compose.standalone.yaml": "13891cf4ef863df7d7953763148f1524b2f50a2f21985c57ac7bb97c9c7f6540",
    "CONTRIBUTING.md": "15b33a0e880fbb4c37b8a34fead0f5657416b267ae2644b889629c2e9ef32b88",
    "eval/README.md": "19553f724e5037b4d08be60fd11be9c0275846631df3d330cc2382df90087db7",
    "eval/agent-lab/README.md": "ad7f9c424dd9d835024f02cd5d091c9ed463bc798a9617476a812efc28a3d009",
    "eval/corpus/README.md": "fee9280cc24c1fbff1244f5b8e8603896d4a14e20ad5affd7a4b6e4c5e187899",
    "eval/issue-33/README.md": "6de5ab06d88e0579091b28ef600fffff7e34559d3fd330ab941b9160cdb864f6",
    "eval/protocol-chain/README.md": (
        "cf9dfce621ebfd0cbe99485bcfce5a74688eeaed8d179376e9ffc4ceb9090062"
    ),
    "eval/protocol-chain/review/README.zh-CN.md": (
        "045db1cc77e8aa066c480faa2638f2c314c3d1672b82077d6374c2636ecfcbef"
    ),
    "eval/recovery/README.md": "6c5d5f08d04a4ec07cf4d17b5cd1f5761da60a368aa165b205e4ebcab36fd246",
    "docs/research-v2.5/assessment.md": (
        "02615c2e8fe936eb3431f8cc526864cf796012fbf13a4ca2723ac527067f758a"
    ),
    "docs/research-v2.5/evidence-key-lifecycle.md": (
        "980b425ea4759f7226f0accc6afedf192410172c10d975a8ce8902cd858fc14d"
    ),
    "docs/research-v2.5/fingerprint-review.md": (
        "6129b2b56dbe87bf99f950fa260a8961b02d7f51b644a618f6cc893ff1280497"
    ),
    "docs/research-v2.5/function-coverage.md": (
        "e246aa3086e67263d73dd86e0afbf1cff765b15e12cd68aa130b65bacd24a337"
    ),
    "docs/research-v2.5/review-http.md": (
        "0eb9bd575d21f386f43749affc0ecab523241b547976a377237fad70de201645"
    ),
    "docs/research-v2.5/review-keyring.md": (
        "c29b3a2af5d9c72d3839141eeb836500a0f02eb18091a4a4134fd7eb52ebb510"
    ),
    "docs/research-v2.5/review-terminal-status.md": (
        "709d133a852c2f96a1e5dedcbbe94ca819b2121ce7984e31fc320cdbdf0d3349"
    ),
    "docs/research-v2.5/vendor-landscape.md": (
        "88589a8b684fc492aa77665f49ceeaca3b8c6bcddefb0a905d6f6a773e4662c9"
    ),
}
# Only the individually reviewed synthetic summaries for this preview.
REPORTS = {
    "docs/enterprise-lab/console-comparison.json": (
        "9cfffc4d11d842fd04594c018cf23062c9138c2a15ca62f404feef00932ecc97"
    ),
    "docs/enterprise-lab/delivery-checks.json": (
        "8a6d8812aad20ba708f6a0ff0c047583525e33d3de78a61f4d65c0d77a3513ac"
    ),
    "docs/enterprise-lab/delivery-comparison.json": (
        "dfa323a5412b0c6280663695a020f2691ceb17fe7b6f91c825bbb11cbe3bf534"
    ),
    "docs/enterprise-lab/integrated-checks.json": (
        "3f1e6d2ecdb409c3865c2ae3d8453d8145b1352649f0e0291ae7176d00f8150f"
    ),
    "docs/enterprise-lab/m0-checks.json": (
        "f9e1ffd87a542fb6668973318cc23b870a8fced74aa42a72c6be04a8976eb971"
    ),
    "docs/enterprise-lab/m0-comparison.json": (
        "b85d6884702218ce2f014980878cdc5686527fb054bb31053ebb01e7154049bc"
    ),
    "docs/enterprise-lab/replay-comparison.json": (
        "aa4be7f35b7db4f9f7022b2eeae07e5583d3e0d162c2d3dff8c6c13867784ce9"
    ),
    "docs/enterprise-lab/review-samples.json": (
        "db478ec7058e89e1dfe3cedad454057743d41519193e7dfbf6ee5fdef65a5970"
    ),
}


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def canonical(value):
    return (
        json.dumps(value, sort_keys=True, ensure_ascii=True, indent=2, allow_nan=False) + "\n"
    ).encode("ascii")


def unique(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs), "duplicate JSON field")
    return obj


def read_json(raw):
    def reject(_):
        raise ValueError("non-finite JSON number")

    return json.loads(raw.decode("utf-8"), object_pairs_hook=unique, parse_constant=reject)


def directory(path):
    path = Path(path).absolute()
    require(".." not in path.parts and not path.anchor.startswith(("\\\\", "//")), "unsafe root")
    for part in [*reversed(path.parents), path]:
        require(GUIDES["kind"](part) == "dir", "directory required")
    return path


def safe_name(name):
    require(
        PREVIEW["portable"](name)
        and SOURCE["portable_name"](name)
        and not SOURCE["sensitive_path"](PurePosixPath(name)),
        "unsafe name",
    )


def read(root, name):
    safe_name(name)
    path = SOURCE["regular_source"](root, name)
    with path.open("rb") as f:
        stat = os.fstat(f.fileno())
        require(stat.st_nlink == 1 and os.path.samestat(stat, path.lstat()), "input changed")
        data = f.read((1 << 20) + 1)
    require(len(data) <= 1 << 20, "metadata or guide too large")
    return data


def write_new(root, name, data):
    safe_name(name)
    path = root / name
    parent = root
    for component in PurePosixPath(name).parts[:-1]:
        parent = parent / component
        if not os.path.lexists(parent):
            parent.mkdir(mode=0o700)
        require(GUIDES["kind"](parent) == "dir", "unsafe output component")
    with path.open("xb") as f:
        f.write(data)


def inventory(root):
    guides = GUIDES["Guides"](root)
    names = sorted(x.relative_to(root).as_posix() for x in guides.walk(root, ""))
    files, dirs = set(), {}
    for name in names:
        safe_name(name)
        require(SOURCE["register_portable_path"](name, files, dirs), "case collision")
    return names


def prepare_copy(frozen, fresh, pin):
    source = directory(frozen / "source")
    capture = read_json(read(frozen, "capture.json"))
    sums = read(frozen, "SOURCE-SHA256SUMS")
    require(
        sha(sums) == pin and isinstance(capture, dict) and capture.get("source_sha256") == pin,
        "unexpected source manifest",
    )
    names = inventory(source)
    require(
        capture.get("files") == len(names)
        and re.fullmatch("[a-f0-9]{40}", str(capture.get("base_commit"))),
        "invalid preview descriptor",
    )
    # Derive all paths from a checked directory walk, never from a supplied
    # text manifest. The preview copier also rejects links and unstable inputs.
    require(PREVIEW["manifest"](source, tuple(names)) == sums, "preview differs from manifest")
    require(PREVIEW["manifest"](source, tuple(names), fresh) == sums, "preview changed")
    return capture["base_commit"], names, sums


def local_target(doc, raw):
    path = raw[1:-1] if raw.startswith("<") else raw
    url = urlsplit(re.sub(r"\\([() ])", r"\1", path))
    value = unquote(url.path, errors="strict")
    require(
        not url.netloc and not url.scheme and value and not value.startswith("/"), "nonlocal target"
    )
    parents = list(PurePosixPath(doc).parent.parts)
    components = value.split("/")
    while components and components[0] in (".", ".."):
        if components.pop(0) == "..":
            require(parents, "target outside checkout")
            parents.pop()
    # Never collapse an unverified path component before a later '..'.
    target = "/".join(parents + components)
    # Preserve the three public policy names as separate diagnostics. They
    # remain outside the supplement allowlist and can never be read or copied.
    policy_names = {
        ".github/workflows/release.yml",
        ".github/workflows/verify.yaml",
        ".gitleaks.toml",
    }
    require(target in policy_names or PREVIEW["portable"](target), "nonportable target")
    return target


class Missing(GUIDES["Guides"]):
    """Observe the standard checker's decisions without suppressing any failure."""

    def __init__(self, root):
        super().__init__(root)
        self.targets = Counter()

    def link(self, name, raw):
        try:
            super().link(name, raw)
        except ValueError as error:
            if str(error) == "missing target or incorrect case":
                try:
                    key = local_target(name, raw)
                except ValueError:
                    key = "(nonportable or unsafe reference)"
                self.targets[key] += 1
            raise


def inspect(root):
    review = Missing(root)
    try:
        review.check(False)
    except ValueError:
        require(
            len(review.issues) == sum(review.targets.values()) and review.issues,
            "guide failure other than a missing link",
        )
    return review


def tracked(root, base):
    args = ("--", *sorted(TRACKED))
    git = SOURCE["git"]
    require(git(root, "rev-parse", "HEAD").decode().strip() == base, "checkout changed")
    committed = {}
    for row in git(root, "ls-tree", "-rz", base, *args).split(b"\0"):
        if row:
            details, key = row.split(b"\t", 1)
            mode, kind, oid = details.split()
            if mode == b"100644" and kind == b"blob":
                committed[key.decode("ascii")] = oid
    result = set()
    for row in git(root, "ls-files", "--stage", "-z", *args).split(b"\0"):
        if row:
            details, key = row.split(b"\t", 1)
            mode, oid, stage = details.split()
            name = key.decode("ascii")
            if mode == b"100644" and stage == b"0" and committed.get(name) == oid:
                result.add(name)
    return result


def check_worklist(raw, pin):
    require(sha(raw) == pin, "worklist changed since review")
    data = read_json(raw)
    require(
        isinstance(data, dict)
        and data.get("format") == "sahara-enterprise-worklist-v1"
        and data.get("plan") == "docs/enterprise-honeynet-upgrade.zh-CN.md",
        "unexpected worklist",
    )
    tasks = data.get("tasks")
    require(
        isinstance(tasks, list)
        and all(isinstance(x, dict) for x in tasks)
        and [x.get("id") for x in tasks] == [f"E{i:02}" for i in range(1, 49)]
        and all(
            x.get("assignee") == "Codex"
            and x.get("reviewer") is None
            and x.get("reviewed_at") is None
            for x in tasks
        ),
        "worklist outside reviewed lab scope",
    )
    text = json.dumps(data, ensure_ascii=False)
    require(
        not re.search(
            r"(?i)private key|secret|password|token|bearer |https?://|[a-z]:[/\\]|"
            r"\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b|[\w.+-]+@[\w.-]+\.[a-z]{2,}",
            text,
        ),
        "worklist needs a new privacy review",
    )


def reviewed_documents(base):
    # The frozen lab capture predates the release tag and proxy changes.
    if base == "5a5703b58c586907a03e85a19c74c5fb8fd3ec10":
        return TRACKED | {
            "compose.yaml": "e836086294e45882f2421acca02ee81f4914c2eaa07df972bf17cf8a67ef3fd1",
            "deploy/admin-https.md": "7bc4da9fd24f75365e07b7b39db96c523d0383feab2e6972c5448e49ad14e778",
            "deploy/compose.hub.yaml": "d2f2c9c3b56945ca346ae2637495c054fdb558ab73e968530c61264a81ec81ea",
            "deploy/compose.node.yaml": "b50e45f288c07792757bfe9c40f34278aeb7322caa7efd221c294ccad8b28b41",
            "deploy/compose.standalone.yaml": "18d04256ab66baa10959462db757013c3ceb5d2eddce75fc2d4dcc02c52a2c91",
            "docs/agent-pilot/README.md": "49df3d48ff4a82515f7a79fec7e63722c20636924f1a52c0459fa81fa4b8f368",
        }
    # Preserve the reviewed 3.0.0 documents for its known source trees.
    if base in {
        "1a5f1d8e4b11b33021dd46891eaa4628fe0ab48b",
        "38a43d4a16857a469fb562481ecb065d75b35e06",
        "a73b6259ad099b5b2a93c71f1132add4c4225df8",
        "27a0c70ea9a41e37c8ce7899abd1ed9c2cece164",
    }:
        return TRACKED | {
            "compose.yaml": "3ad4bfdc7cd17cac15ec8ad7c45696e3430ba559e94b4b7b2ebd0b4d881c1f94",
            "deploy/admin-https.md": "18c78ae8c752e8cc8a6bbfc08bca438cc219ced2a169d315d8d02338da3444a9",
            "deploy/compose.hub.yaml": "9d899d1f2ca337ee47edc3ebd22a5360ed436488aee316c2af10d81967afa855",
            "deploy/compose.node.yaml": "68a812a253174a0039189f9d17341911fbf37466934a1f91cd23344ed53eee4b",
            "deploy/compose.standalone.yaml": "cd71f70144b2731d3e8e475b9d6a6c9da0eddb33b7fb1d30e55c20abc149f13c",
            "docs/agent-pilot/README.md": "ae1aeac354bd120250686d662da41ab2b65f746a6189165f9fbbd9c6d520f4de",
        }
    return TRACKED


def material(root, name, worklist_pin, tracked_names, *, base=None):
    safe_name(name)
    if name in TRACKED:
        require(name in tracked_names, "missing or modified Git index entry: " + name)
        data = read(root, name).replace(b"\r\n", b"\n")
        require(sha(data) == reviewed_documents(base)[name], "public document no longer matches review: " + name)
    elif name in REPORTS:
        data = read(root, name)
        require(sha(data) == REPORTS[name], "synthetic summary no longer matches review: " + name)
    elif name == WORKLIST and worklist_pin:
        data = read(root, name)
        check_worklist(data, worklist_pin)
    else:
        raise ValueError("not an approved dependency")
    return data


def reason(name):
    if name == WORKLIST:
        return "worklist_pin_required"
    if name.startswith(
        ("outputs/", "eval/issue-33/followup", "eval/protocol-chain/results", "docs/evidence/")
    ):
        return "raw_evidence_excluded"
    if name.startswith(("scripts/", ".github/", "src/", "tests/")) or name.endswith(
        (".sh", ".py", ".ps1", ".toml")
    ):
        return "code_or_configuration_excluded"
    if name == "CHANGELOG.md":
        return "changed_since_git_review"
    return "outside_reviewed_text_and_examples"


def stage_pack(frozen, package, source_pin, worklist_pin=None, verify_pin=None):
    frozen = directory(frozen)
    package = Path(package).absolute()
    directory(package.parent)
    require(
        not package.is_relative_to(frozen)
        and not package.is_relative_to(ROOT)
        and ".." not in package.parts,
        "destination inside protected tree",
    )
    require(source_pin is not None, "independent source pin required")
    for pin in (source_pin, worklist_pin, verify_pin):
        require(pin is None or re.fullmatch("[a-f0-9]{64}", pin), "expected lowercase SHA-256")
    verifying = verify_pin is not None
    if verifying:
        directory(package)
        require(
            set(inventory(package))
            <= {"manifest.json"} | {"files/" + k for k in (*TRACKED, *REPORTS, WORKLIST)},
            "unapproved supplement entries",
        )
        require(sha(read(package, "manifest.json")) == verify_pin, "untrusted supplement")
    else:
        require(not os.path.lexists(package), "new directory required")
    permitted = set(TRACKED) | set(REPORTS)
    if worklist_pin:
        permitted.add(WORKLIST)
    payload = {}
    temp_parent = directory(tempfile.gettempdir())
    require(
        not temp_parent.is_relative_to(frozen) and not temp_parent.is_relative_to(ROOT),
        "unsafe temporary root",
    )
    with tempfile.TemporaryDirectory(prefix="sahara-guide-check-", dir=temp_parent) as temp:
        fresh = Path(temp)
        base, names, sums = prepare_copy(frozen, fresh, source_pin)
        registered = set(TRACKED) if verifying else tracked(ROOT, base)
        initial = review = inspect(fresh)
        while candidates := sorted((review.targets.keys() & permitted) - payload.keys()):
            for name in candidates:
                origin = package / "files" if verifying else ROOT
                data = material(origin, name, worklist_pin, registered, base=base)
                write_new(fresh, name, data)
                payload[name] = data
            review = inspect(fresh)
        require(PREVIEW["manifest"](fresh, tuple(names)) == sums, "original files changed")
        require(
            PREVIEW["manifest"](frozen / "source", tuple(names)) == sums, "frozen input changed"
        )
        result = {
            "format": "sahara-public-guide-supplement-v1",
            "source_sha256": source_pin,
            "base_commit": base,
            "source_files": len(names),
            "initial_links_missing": len(initial.issues),
            "initial_targets": len(initial.targets),
            "remaining_links_missing": len(review.issues),
            "remaining_targets": [
                {"path": k, "links": n, "reason": reason(k)}
                for k, n in sorted(review.targets.items())
            ],
            "files": {
                name: {
                    "sha256": sha(data),
                    "bytes": len(data),
                    "basis": "git_review"
                    if name in TRACKED
                    else "reviewed_worklist"
                    if name == WORKLIST
                    else "synthetic_summary",
                }
                for name, data in sorted(payload.items())
            },
            "counts": dict(review.counts),
            "guides_pass": not review.issues,
            "field_authorized": False,
            "release_authorized": False,
        }
    meta = canonical(result)
    if verifying:
        require(sha(meta) == verify_pin, "replayed report differs from supplement")
    else:
        package.mkdir(mode=0o700)
        for name, data in sorted(payload.items()):
            write_new(package, "files/" + name, data)
        write_new(package, "manifest.json", meta)
    require(
        inventory(package) == sorted(["manifest.json"] + ["files/" + name for name in payload]),
        "extra package entries",
    )
    require(
        read(package, "manifest.json") == meta
        and all(read(package, "files/" + k) == v for k, v in payload.items()),
        "supplement bytes differ",
    )
    return {**result, "pack_sha256": sha(meta)}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("build", "verify"))
    parser.add_argument("frozen", type=Path)
    parser.add_argument("package", type=Path)
    parser.add_argument("--source-sha256", required=True)
    parser.add_argument("--worklist-sha256")
    parser.add_argument("--pack-sha256")
    args = parser.parse_args(argv)
    try:
        require(
            (args.mode == "verify") == (args.pack_sha256 is not None),
            "supply an independent pack pin only for verification",
        )
        report = stage_pack(
            args.frozen,
            args.package,
            args.source_sha256.lower(),
            args.worklist_sha256.lower() if args.worklist_sha256 is not None else None,
            args.pack_sha256.lower() if args.pack_sha256 is not None else None,
        )
        code = 0 if report["guides_pass"] else 1
    except (OSError, UnicodeError, ValueError, RecursionError, SOURCE["PackageError"]) as error:
        report = {"error": str(error), "guides_pass": False, "release_authorized": False}
        code = 2
    print(json.dumps(report, sort_keys=True))
    return code


if __name__ == "__main__":
    raise SystemExit(main())
