"""Offline, inert reader for the exact operational documents in an evaluation bundle."""
from __future__ import annotations

import base64
from hashlib import sha256
from html import escape
import posixpath
from pathlib import Path
import re
from urllib.parse import unquote, urlsplit

try:
    from markdown_it import MarkdownIt
except ImportError:  # Keep the offline kit browsable in a standard-library-only checkout.
    MarkdownIt = None

HOME = "START-HERE.zh-CN.md"
OFFLINE_EDITORS = {"docs/status-template-v2/editor.html", "docs/scenarios/editor.html"}
# The mutable engineering worklist is reviewed and packaged separately.
SOURCE_ONLY_REFERENCES = {"docs/enterprise-honeynet-worklist.json"}
GROUPS = (
    ("开始使用", "setup-wizard wizard-install self-test capacity-plan private-dir first-investigation product-acceptance local-preview setup site-runtime event-search case-queue"),
    ("企业工作台", "swarm-console swarm-business swarm-data swarm-evidence swarm-association swarm-receivers swarm-benchmark"),
    ("运行与恢复", "health-operations support-report storage-operations site-snapshots control-snapshot site-upgrade control-upgrade "
                 "site-autostart site-retirement offline-updates checkpoints ai-journal agent-deadletter "
                 "managed-outage-acceptance split-outage-acceptance pilot-acceptance"),
    ("人员与权限", "operator-access operator-sso directory-review service-accounts access-baseline site-access-check site-access-proof"),
    ("事件与运营", "case-comparison operations-reports operations-integration protocol-health protocol-catalog terminal-replay listener-traffic offline-source-context technique-review quarantine notification-policy "
                 "notification-mail notification-wecom notification-handoff siem-delivery siem-receivers siem-wazuh analytics"),
    ("部署与场景", "scenarios/README scenario-management http-review device-handoff-acceptance fleet fleet-cli fleet-device fleet-cold-recovery sites-status"),
    ("离线评测", "behavior-study"),
    ("服务兼容性", "http-compatibility ssh-compatibility mcp-compatibility mcp-readonly ai-api-compatibility "
                 "ollama-compatibility publicai-budget low-interaction-compatibility mysql-compatibility smtp-starttls status-template status-template-v2/README"),
)
FENCE = re.compile(r"^ {0,3}([`]{3,}|[\x7e]{3,})")
LINK = re.compile(r'(!?)\[([^\]\n]+)\]\(([^()\s<>]+)(?:\s+"[^"]*")?\)')
TITLE = re.compile(r"^\s*# (.+)$", re.MULTILINE)


def ordered(paths: set[str]):
    yield "开始使用", HOME
    seen = {HOME}
    for heading, names in GROUPS:
        for stem in names.split():
            path = f"docs/{stem}.zh-CN.md"
            if path in paths:
                yield heading, path
                seen.add(path)
    for path in sorted(paths - seen):
        yield ("模板与样例" if path.endswith(".json") else
               "其他中文资料" if path.endswith(".zh-CN.md") else "参考资料与历史记录"), path


def destination(href: str, current: str, documents: set[str]) -> str | None:
    try:
        parts = urlsplit(href)
    except ValueError:
        return None
    if parts.scheme or parts.netloc or parts.query:
        return None
    path = unquote(parts.path)
    if "\\" in path or path.startswith("/") or ":" in path:
        return None
    relative = posixpath.normpath(posixpath.join(posixpath.dirname(current), path)) if path else current
    return relative if relative in documents else None


def portable_markdown(name: str, contents: str, paths: set[str], editors: set[str] | None = None) -> str:
    """Preserve code samples. Mark source-only references in the reading copy, never the source archive."""
    available = paths | (editors or set())
    fence = ""
    result = []

    def replace(match):
        image, text, href = match.groups()
        if not image and (destination(href, name, available) or re.match(r"^https?://", href, re.I)):
            return match.group(0)
        # Missing operations documents in the same directory are packaging errors.
        base = posixpath.normpath(posixpath.join(posixpath.dirname(name), href.split("#")[0]))
        if base in SOURCE_ONLY_REFERENCES:
            return text + "（源码参考）"
        if base.startswith("docs/") and base.count("/") == 1 and base.endswith((".md", ".json")):
            raise ValueError("unresolved operational document: " + name + " -> " + base)
        if name == HOME:
            raise ValueError("unresolved startup instructions")
        return text + "（源码参考）"

    for line in contents.splitlines(keepends=True):
        marker = FENCE.match(line)
        if marker:
            if not fence:
                fence = marker[1]
            elif marker[1].startswith(fence) and not line[marker.end():].strip():
                fence = ""
        if fence or marker or line.startswith(("    ", "\t")):
            result.append(line)
        else:
            result.append(LINK.sub(replace, line))
    return "".join(result)


def render_text(renderer, current: str, contents: str, refs: dict[str, str]) -> str:
    if current.endswith(".json") or not renderer:
        return "<pre><code>" + escape(contents) + "</code></pre>"
    tokens = renderer.parse(contents)
    # HTML disabled. No navigation to network resources, scriptable URLs or disk paths.
    # The inline token list contains matching link opens/closes in source order.
    for token in tokens:
        # Markdown tables encode alignment as inline CSS, forbidden offline.
        token.attrs.pop("style", None)
        if not token.children:
            continue
        links = []
        for item in token.children:
            if item.type == "link_open":
                href = item.attrGet("href") or ""
                key = destination(href, current, refs)
                links.append(key is not None)
                item.attrs = {}
                if key:
                    item.attrSet("href", "#" + refs[key])
                else:
                    item.tag = "span"
                    item.attrSet("class", "external")
            elif item.type == "link_close":
                if not links.pop():
                    item.tag = "span"
            elif item.type == "image":
                item.type, item.tag, item.attrs = "text", "", {}
                item.children = None
    return renderer.renderer.render(tokens, renderer.options, {})


def document_paths(files) -> set[str]:
    return {p for p in files if p in {HOME, "SECURITY.md", "LEGAL.md"} or
            p.startswith("docs/") and p.endswith((".md", ".json"))}


def render(files: dict[str, bytes], target: str, metadata: dict, template: bytes | None = None) -> bytes:
    template = template if template is not None else Path(__file__).with_name("preview-manual.html").read_bytes()
    layout = template.decode("utf-8").replace("\r\n", "\n").replace("\r", "\n")
    paths = document_paths(files)
    editors = set(files) & OFFLINE_EDITORS
    if HOME not in paths:
        raise ValueError("missing startup instructions")
    refs = {p: "start" if p == HOME else "guide-" + sha256(p.encode()).hexdigest()[:14] for p in paths}
    if len(set(refs.values())) != len(refs):
        raise ValueError("ambiguous guide reference")
    md = MarkdownIt("commonmark", {"html": False, "linkify": False}).enable("table") if MarkdownIt else None
    nav, articles = [], []
    current = ""
    for group, name in ordered(paths):
        body = files[name].decode("utf-8-sig")
        if name.endswith(".md"):
            body = portable_markdown(name, body, paths, editors)
            files[name] = body.encode("utf-8")
        title = TITLE.search(body)
        label = ("安装与首次访问" if name == HOME else title[1].strip() if title else posixpath.basename(name))
        if name.startswith("docs/") and name.count("/") > 1 and not title:
            label = name.removeprefix("docs/")
        label = label.replace(chr(96), "").removeprefix("Sahara ").strip()
        if group != current:
            current = group
            nav.append("<h3>" + escape(group) + "</h3>")
        code = refs[name]
        nav.append(f'<a href="#{code}" data-guide="{code}">{escape(label)}</a>')
        html = render_text(md, name, body, refs)
        if not title or not md:
            html = "<h1>" + escape(label) + "</h1>" + html
        articles.append(f'<article id="{code}" data-section="{escape(group)}" data-path="{escape(name)}">{html}</article>')
    values = {
        "VERSION": escape(metadata["version"]), "TARGET": escape(target), "NUMBER": str(int(metadata["preview"])),
        "SCHEMA": str(int(metadata["control_schema"])), "TOTAL": str(len(paths)), "NAV": "".join(nav),
        "DOCS": "\n".join(articles), "SOURCE": escape(metadata["source_sha256"][:12]),
    }
    for tag in ("style", "script"):
        section, = re.findall(f"<{tag}>(.*?)</{tag}>", layout, re.DOTALL)
        digest = base64.b64encode(sha256(section.encode("utf-8")).digest()).decode("ascii")
        values[tag.upper() + "_HASH"] = digest
    if set(re.findall(r"@@([A-Z_]+)@@", layout)) != set(values):
        raise ValueError("mismatched offline manual template")
    return re.sub(r"@@([A-Z_]+)@@", lambda m: values[m[1]], layout).encode("utf-8")
