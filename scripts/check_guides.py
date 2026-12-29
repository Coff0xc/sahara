#!/usr/bin/env python3
"""Check Sahara's local Markdown destinations and round-two evidence offline.

Run without options in a full checkout. Use --round2 in a preview source tree
to check the three inventory documents and their direct targets only. Tests
are located statically in Go source, never run or credited as passing here.
"""
from __future__ import annotations

import argparse
from collections import Counter
import json
from pathlib import Path
import re
import stat
import sys
from urllib.parse import unquote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
RESEARCH = "docs/production-readiness-research/"
ROUND2, AUDIT, ROADMAP = (RESEARCH + name + ".zh-CN.md" for name in ("round2", "source-audit", "roadmap"))
# One historical report links to its author's private output. Never try to
# open that file or extend the exception to arbitrary paths ending in .log.
HISTORICAL = (RESEARCH + "test-evidence.zh-CN.md", "D:/Project/Github/sahara-review-build-84d5a02/test.stdout.log")
EXPECTED = {f"P{level}-{i:02}" for level, size in enumerate((6, 7, 6)) for i in range(1, size + 1)}
FENCE = re.compile(r"^ {0,3}(`{3,}|~{3,})(.*)$")
CODE = re.compile(r"(?<!`)(`+)(?!`).+?(?<!`)\1(?!`)")
BRACKETS = re.compile(r"\\.|[\[\]]")
DEST = re.compile(r"""\s*(<[^>]*>|(?:[^\s()\\]|\\.|\((?:[^()\\]|\\.)*\))*)"""
                  r"""(?:\s+(?:"[^"]*"|'[^']*'|\([^)]*\)))?\s*\)""")
REFERENCE = re.compile(r"^ {0,3}\[(?!\^)[^]]+\]:\s*(<[^>]*>|\S*)")
TEST_NAME = re.compile(r"\bTest[A-Z0-9_]\w*\b", re.ASCII)
GO_NONCODE = re.compile(r"""//[^\n]*|/\*[\s\S]*?\*/|`[^`]*`|"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'""")
GO_TEST = re.compile(r"^\s*func\s+(Test[A-Z0-9_]\w*)\s*\(\s*(?:\w+\s+)?\*testing\.T\s*,?\s*\)\s*\{",
                     re.M | re.ASCII)


def prose(text: str) -> list[str]:
    """Keep source line numbers, including for nested examples in long fences."""
    fence = ""
    result = []
    for line in text.splitlines():
        marker = FENCE.match(line)
        if fence:
            if marker and marker[1].startswith(fence) and not marker[2].strip():
                fence = ""
            line = ""
        elif marker:
            fence = marker[1]
            line = ""
        result.append(line)
    return result


def destinations(line: str):
    # The repository uses inline links, images and reference definitions.
    line = CODE.sub(" ", line)
    ref = REFERENCE.match(line)
    if ref:
        yield ref[1]
        return
    # Count both the screenshot and its containing link in [![...](...)](...).
    depth = skip = 0
    for bracket in BRACKETS.finditer(line):
        if bracket.start() < skip:
            continue
        if bracket[0] == "[":
            depth += 1
        elif bracket[0] == "]" and depth:
            depth -= 1
            if line.startswith("(", bracket.end()):
                dest = DEST.match(line, bracket.end() + 1)
                if not dest:
                    raise ValueError("malformed link destination")
                skip = dest.end()
                yield dest[1]


# Repository guides also use standalone named anchors. Keep them separate
# from heading slug generation, including when an explicit id matches a title.
NAMED_ANCHOR = re.compile(r""" {0,3}<a[ \t]+(?:id|name)=(["'])([\w.:-]+)\1[ \t]*></a>[ \t]*""")


def headings(lines: list[str]) -> set[str]:
    result = set()
    for line in lines:
        match = re.match(r"^ {0,3}#{1,6}\s+(.+)", line)
        if not match:
            continue
        title = re.sub(r"\[([^]]+)\]\([^)]*\)", r"\1", match[1]).lower().strip()
        base = re.sub(r"[^\w -]", "", title).strip().replace(" ", "-")
        slug, n = base, 0
        while slug in result:
            n += 1
            slug = f"{base}-{n}"
        result.add(slug)
    in_comment = False
    for line in lines:  # prose() already removed fenced examples
        if not in_comment and (anchor := NAMED_ANCHOR.fullmatch(line)):
            result.add(anchor[2])
        if in_comment or "<!--" in line:
            for marker in re.finditer(r"<!--|-->", CODE.sub(" ", line)):
                in_comment = marker[0] == "<!--"
    return result


def kind(path: Path) -> str:
    info = path.lstat()
    reparse = getattr(info, "st_file_attributes", 0) & getattr(stat, "FILE_ATTRIBUTE_REPARSE_POINT", 0)
    if stat.S_ISLNK(info.st_mode) or reparse:
        raise ValueError("symbolic link or reparse point")
    if stat.S_ISDIR(info.st_mode):
        return "dir"
    if stat.S_ISREG(info.st_mode):
        return "file"
    raise ValueError("not a regular file or directory")


class Guides:
    def __init__(self, root: Path):
        self.root = root.absolute()
        if kind(self.root) != "dir":
            raise ValueError("checkout must be a directory")
        self.names = {}
        self.cache = {}
        self.counts = Counter()
        self.issues = []

    def children(self, folder: Path):
        if folder not in self.names:
            self.names[folder] = {p.name for p in folder.iterdir()}
        return self.names[folder]

    def local(self, relative: str) -> Path:
        # Walk exactly spelled components even on case-insensitive filesystems.
        # Never follow a link, including a link before a subsequent "..".
        path = self.root
        if relative.startswith("/") or re.search(r"[\\:\x00-\x1f]", relative):
            raise ValueError("absolute or non-portable path")
        for part in relative.split("/"):
            if kind(path) != "dir":
                raise ValueError("non-directory path component")
            if part == "..":
                if path == self.root:
                    raise ValueError("outside checkout")
                path = path.parent
            elif part not in ("", "."):
                if part not in self.children(path):
                    raise ValueError("missing target or incorrect case")
                path = path / part
        kind(path)
        return path

    def walk(self, directory: Path, suffix: str):
        for name in sorted(self.children(directory)):
            path = directory / name
            if kind(path) == "dir":
                if suffix != "_test.go" or name not in ("vendor", "testdata") and not name.startswith((".", "_")):
                    yield from self.walk(path, suffix)
            elif name.endswith(suffix):
                yield path

    def lines(self, path: Path):
        if path not in self.cache:
            self.cache[path] = prose(path.read_text(encoding="utf-8-sig"))
        return self.cache[path]

    def link(self, name: str, raw: str):
        url = raw[1:-1] if raw.startswith("<") else raw
        if (name, url) == HISTORICAL:
            self.counts["historical_outputs_skipped"] += 1
            return
        url = re.sub(r"\\([() ])", r"\1", url)
        parts = urlsplit(url)
        if parts.scheme in ("http", "https", "mailto", "tel", "ftp"):
            self.counts["external_skipped"] += 1
            return
        if parts.scheme or parts.netloc or url.startswith(("/", "\\")) or url != url.strip():
            raise ValueError("unexpected absolute path or URI")
        if re.search(r"%(?![0-9a-fA-F]{2})", parts.path + "#" + parts.fragment):
            raise ValueError("invalid percent encoding")
        dest = unquote(parts.path, errors="strict")
        fragment = unquote(parts.fragment, errors="strict")
        if not dest:
            if not url.startswith("#") or not fragment:
                raise ValueError("empty local destination")
            path = self.local(name)
        else:
            if dest.startswith("/"):
                raise ValueError("absolute local path")
            path = self.local(f"{Path(name).parent.as_posix()}/{dest}")
        if fragment:
            if path.suffix.lower() == ".md":
                if fragment not in headings(self.lines(path)):
                    raise ValueError("unknown heading")
            elif loc := re.fullmatch(r"L(\d+)(?:-L(\d+))?", fragment):
                if not 1 <= int(loc[1]) <= int(loc[2] or loc[1]) <= len(self.lines(path)):
                    raise ValueError("line range outside target")
        self.counts["local_links"] += 1

    def document(self, name: str):
        lines = self.lines(self.local(name))
        self.counts["guides"] += 1
        for number, line in enumerate(lines, 1):
            try:
                for raw in destinations(line):
                    try:
                        self.link(name, raw)
                    except (ValueError, OSError) as exc:
                        self.issues.append(f"{name}:{number}: {raw!r}: {exc}")
            except ValueError as exc:
                self.issues.append(f"{name}:{number}: {exc}")

    def modules(self, name: str, title: str, total: int) -> list[str]:
        lines = self.lines(self.local(name))
        rows = []
        active = False
        for line in lines:
            if re.match(rf"^\|\s*{title}\s*\|", line):
                active = True
            elif active and line.startswith("|"):
                first = line.split("|")[1].strip()
                if not re.fullmatch(r":?-+:?", first):
                    if not re.fullmatch(r"`[a-z0-9_]+`(?:、`[a-z0-9_]+`)*", first):
                        self.issues.append(f"{name}: invalid module row {first!r}")
                    rows.extend(re.findall(r"`([a-z0-9_]+)`", first))
            else:
                active = False
        if len(rows) != total or len(set(rows)) != total:
            self.issues.append(f"{name}: expected {total} distinct {title} entries, found {len(set(rows))}")
        return rows

    def command_index(self):
        # In gofmt output a single tab is the top-level dispatch. Restrict
        # the scan to Run so nested fleet commands cannot be counted twice.
        runner = self.local("internal/app/run.go").read_text(encoding="utf-8-sig")
        dispatcher = runner.partition("func Run(")[2].partition("\n}")[0]
        names = re.findall(r'^\tcase "([a-z][a-z0-9-]*)"', dispatcher, re.M)
        table = self.local("internal/app/help_topics.go").read_text(encoding="utf-8-sig")
        rows = table.partition("var publicTopics = []helpTopic{\n")[2].partition("\n}")[0]
        topics = []
        for row in rows.splitlines():
            if not row.strip().startswith('{"') or not row.endswith("},"):
                raise ValueError("command index: malformed topic")
            fields = json.loads("[" + row.strip()[1:-2] + "]")
            if len(fields) != 6 or not all(isinstance(f, str) and f for f in fields):
                raise ValueError("command index: incomplete topic")
            name, section, _, manual, summary, _ = fields
            topics.append((section, name, summary, manual))
        body = "\n".join(self.lines(self.local("docs/cli.md")))
        overview = body.partition("## 命令概览\n")[2].partition("\n## ")[0]
        catalog = []
        section = ""
        for row in overview.splitlines():
            if row.startswith("### "):
                section = row[4:]
            if row.startswith("| `"):
                match = re.fullmatch(r"\| `([a-z][a-z0-9-]*)` \| \[([^\]]+)\]\(([^)]+)\) \|", row)
                if not match:
                    raise ValueError("command index: malformed command row")
                catalog.append((section, *match.groups()))
        if (not names or len(set(names)) != len(names) or Counter(names) != Counter(t[1] for t in topics)
                or catalog != topics):
            raise ValueError("command index: public dispatch, help topics and docs/cli.md disagree")
        for _, _, _, guide in topics:
            if not guide.endswith(".md") or ".." in guide.split("/") or kind(self.local("docs/" + guide)) != "file":
                raise ValueError("command index: missing manual")
        self.counts["public_commands"] = len(names)

    def inventories(self):
        self.command_index()
        for name in (ROADMAP, ROUND2):
            codes = re.findall(r"^\|\s*(P\d+-[\w-]+)", "\n".join(self.lines(self.local(name))), re.M)
            if Counter(codes) != Counter(EXPECTED):
                self.issues.append(f"{name}: roadmap missing {sorted(EXPECTED - set(codes))}, "
                                   f"extra or duplicate {sorted((Counter(codes) - Counter(EXPECTED)).elements())}")
        self.counts["roadmap_ids"] = len(EXPECTED)
        old = self.modules(AUDIT, "模块", 51)
        folder = self.local("internal")
        actual = {n for n in self.children(folder) if kind(folder / n) == "dir"}
        additions = len(actual - set(old))
        added = self.modules(ROUND2, "新增目录", additions)
        stated = set(old + added)
        if set(old) & set(added) or stated != actual:
            self.issues.append(f"{ROUND2}: internal directory mismatch, unlisted {sorted(actual - stated)}, "
                               f"missing {sorted(stated - actual)}, repeated {sorted(set(old) & set(added))}")
        self.counts["internal_directories"] = len(actual)
        body = "\n".join(self.lines(self.local(ROUND2)))
        totals = re.search(r"基线\D{0,10}(\d+)\s*个\s*`internal`\s*一级目录[^\n]*?当前\D{0,10}(\d+)\s*个[^\n]*?新增\D{0,10}(\d+)\s*个", body)
        if not totals or totals.groups() != ("51", str(len(actual)), str(additions)):
            self.issues.append(f"{ROUND2}: expected stated baseline 51, current {len(actual)} and additions {additions}")
        cited = set(TEST_NAME.findall(body))
        if not cited:
            self.issues.append(f"{ROUND2}: missing Go test references")
        defined = set()
        for name in ("cmd", "internal", "eval", "pkg"):
            if name in self.children(self.root):
                for path in self.walk(self.local(name), "_test.go"):
                    source = GO_NONCODE.sub(" ", path.read_text(encoding="utf-8-sig"))
                    defined.update(GO_TEST.findall(source))
        for test in sorted(cited - defined):
            self.issues.append(f"{ROUND2}: missing Go test {test}")
        self.counts["referenced_go_tests"] = len(cited)

    def check(self, round2: bool):
        if round2:
            names = [ROUND2, ROADMAP, AUDIT]
        else:
            names = ["README.md", "README_ZH.md"]
            for folder in ("docs", "eval/study", "eval/guestcheck"):
                names.extend(p.relative_to(self.root).as_posix() for p in self.walk(self.local(folder), ".md"))
        for name in names:
            self.document(name)
        self.inventories()
        if self.issues:
            raise ValueError("\n".join(self.issues))
        return {"scope": "round2" if round2 else "checkout", **self.counts}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT, help="checkout or preview source directory")
    parser.add_argument("--round2", action="store_true", help="limit guides to round2, roadmap and source-audit")
    args = parser.parse_args(argv)
    try:
        print(json.dumps(Guides(args.root).check(args.round2), sort_keys=True))
    except (OSError, ValueError) as exc:
        print(str(exc), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
