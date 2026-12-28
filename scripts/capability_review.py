"""Build an offline capability review from local research, tests and optional validated records."""
from __future__ import annotations

import argparse
from collections import Counter
from dataclasses import dataclass
from hashlib import sha256
from html import escape
from pathlib import Path
import re
import runpy
from urllib.parse import urlsplit

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
RESEARCH = runpy.run_path(str(HERE / "research-index.py"))
DOCS = RESEARCH["DOCS"]
SECTIONS = {
    1: ("蜜罐核心能力", "protocols",
        "HTTP/HTTPS 蜜罐|SSH 蜜罐|MCP 蜜罐|Redis 蜜罐|MySQL 蜜罐|FTP 蜜罐|SMTP 蜜罐|Telnet、SMB、RDP 等服务|OpenAI 兼容蜜罐|Ollama 等其他 AI 服务蜜罐|高交互蜜罐|蜜罐插件扩展体系".split("|")),
    2: ("AI Agent 安全能力", "agent",
        "Agent 行为识别|人类、脚本与 Agent 分类|模型家族识别|Agent 运行框架识别|行为风险评估|Agent 安全事件归类|AI 辅助事件调查|Agent 安全评测".split("|")),
    3: ("场景与蜜罐管理", "protocols",
        "合成企业环境|业务状态演进|可视化场景编辑器|场景模板库|批量节点部署|场景版本管理|蜜标生命周期管理".split("|")),
    4: ("事件采集与威胁调查", "operations",
        "跨协议事件关联|加密证据及签名验证|SSH 完整会话录像|网络流量元数据采集|全文搜索及高级组合查询|GeoIP、ASN 来源信息查询|IOC 威胁情报关联|ATT&CK 技战术分类|可视化案件关系图|多人协作调查和案件分派|隔离样本检疫与分析管理|定期生成安全运营报告".split("|")),
    5: ("告警与外部平台集成", "operations",
        "风险告警|通用 HTTPS Webhook|告警去重及节流|自定义告警规则管理|邮件通知|Slack、Teams、企业微信等通知|Splunk 专用连接器|Elastic 专用连接器|Wazuh 专用连接器|SOAR 系统集成|工单系统集成|经授权的处置审批与回执".split("|")),
    6: ("分布式架构与数据管理", "deployment",
        "多节点集中管理|断线缓存及重传|完整离线运行能力|自动故障切换|多中心管理|高可用集群|大规模分析存储|数据分层归档|自动备份与恢复|死信队列管理界面|磁盘容量预测与告警|全部数据仓库统一留存管理".split("|")),
    7: ("企业级管理功能", "operations",
        "多用户管理|RBAC 角色权限管理|多因素认证 MFA|SSO 单点登录|LDAP/AD 集成|多租户隔离|用户级操作审计|API 服务账号管理|证据访问审批|数据保留策略管理|安全策略集中编排".split("|")),
    8: ("产品交付能力", "deployment",
        "Windows 原生完整运行|Linux 正式部署|macOS 原生完整运行|ARM64 设备完整验收|图形化安装向导|首次使用配置向导|自动更新管理|统一健康诊断|版本兼容与数据迁移|稳定版发布机制|性能与容量配置建议".split("|")),
}
STATES = ("已有实现", "部分实现", "仅限试验", "尚未实现")
PLATFORMS = ("Windows x64", "Windows x64 竞态", "Linux x64", "Linux ARM64")
FINDINGS = {"source": "只定位源码", "pass": "已通过", "skip": "含跳过", "absent": "未覆盖"}
HEADER = "| 功能 | 判定 | 现有能力 | 操作与源码 | 验证用例 | 缺口与下一步 | 路线图 |"
TASK = re.compile(r"P[012]-[0-9]{2}")
TEST = re.compile(r"Test[A-Z0-9_]\w*", re.ASCII)


def ensure(condition, label):
    if not condition:
        raise ValueError(label)


@dataclass(frozen=True)
class Feature:
    section: int
    number: int
    title: str
    state: str
    scope: str
    links: str
    cases: tuple[str, ...]
    gap: str
    tasks: tuple[str, ...]

    @property
    def key(self):
        return f"f{self.section}-{self.number:02}"


def parse_docs(contents, cases, tasks):
    found = {}
    for source, text in contents.items():
        section, table = None, False
        for line in text.splitlines():
            if line.startswith("## "):
                match = re.fullmatch(r"## ([1-8]) (.+)", line)
                ensure(match and int(match[1]) not in found, "unknown or repeated section")
                section = int(match[1])
                name, document, _ = SECTIONS[section]
                ensure((name, document) == (match[2], source), "wrong section location")
                found[section] = []
                table = False
            elif line.startswith("|"):
                ensure(section is not None and line.endswith("|"), "unscoped row")
                if line == HEADER:
                    ensure(not table, "repeated table")
                    table = True
                    continue
                ensure(table, "unexpected header")
                if re.fullmatch(r"[ |:-]+", line):
                    continue
                fields = [s.strip() for s in line[1:-1].split("|")]
                ensure(len(fields) == 7 and all(fields), "invalid capability row")
                title, state, scope, links, tests, gap, refs = fields
                ensure(state in STATES, "unknown implementation state")
                names = () if tests == "—" else tuple(t[1:-1] for t in tests.split("、"))
                ensure((not names and tests == "—") or tests == "、".join(f"`{n}`" for n in names),
                       "unquoted test name")
                ensure(len(set(names)) == len(names) and all(TEST.fullmatch(n) and len(cases.get(n, [])) == 1
                                                               for n in names), "missing or ambiguous test")
                ensure(names or state == "尚未实现", "implementation without a test")
                roadmap = tuple(refs.split("、"))
                ensure(len(set(roadmap)) == len(roadmap) and all(TASK.fullmatch(r) and r in tasks for r in roadmap),
                       "unknown or repeated roadmap item")
                matches = list(RESEARCH["MARKUP"].finditer(links))
                ensure(any(m[2] for m in matches), "missing source reference")
                for field in (scope, links, gap):
                    for m in RESEARCH["MARKUP"].finditer(field):
                        if m[2]:
                            url = urlsplit(m[2])
                            ensure(not (url.scheme or url.netloc or url.query or "\\" in url.path)
                                   and not url.path.startswith("/"), "capability links must be relative")
                            path = (DOCS / url.path).resolve(strict=True)
                            ensure(path.is_file() and path.is_relative_to(ROOT), "out-of-scope link")
                rows = found[section]
                rows.append(Feature(section, len(rows) + 1, title, state, scope, links, names, gap, roadmap))
    ensure(found.keys() == SECTIONS.keys(), "missing group")
    for group, (_, _, titles) in SECTIONS.items():
        ensure([row.title for row in found[group]] == titles, "missing, repeated or reordered capability")
    return [row for k in SECTIONS for row in found[k]]


def catalogue():
    papers, cases = RESEARCH["collect"]()
    targets, tasks = RESEARCH["roadmap"]()
    ensure(len(tasks) == 19 and targets.keys() <= papers.keys(), "incomplete roadmap")
    sources = {doc: (DOCS / f"coverage-{doc}.zh-CN.md").read_text(encoding="utf-8") for _, doc, _ in SECTIONS.values()}
    rows = parse_docs(sources, cases, tasks)
    return rows, cases, tasks, {task: [p for p in papers if task in targets[p]] for task in tasks}


def windows_results(packages):
    result = {}
    for pkg, record in packages.items():
        skipped = {name.split("/")[0] for name, item in record.tests.items() if item.state == "skip"}
        for name, item in record.tests.items():
            if "/" not in name:
                ensure(item.state in {"pass", "skip"}, "incomplete Windows test")
                result[(pkg, name)] = "skip" if name in skipped else item.state
    return result


def linux_results(suites, passed):
    keys = {("internal/" + package, "Test" + suffix) for package, names in suites.items() for suffix in names}
    ensure(Counter(passed) == Counter(n for _, n in keys), "incomplete guest matrix")
    return {k: "pass" for k in keys}


def evidence(stage, directory, pin, records):
    """Use the original source/kit checks and re-evaluate both Windows logs and both Linux guest matrices."""
    validation = runpy.run_path(str(HERE / "preview_validation.py"))
    reader = runpy.run_path(str(ROOT / "eval/clientcheck/review.py"))
    kit, guest, read = validation["KIT"], validation["DRILLS"], validation["clean_file"]
    raw = read(directory / "PREVIEW.json", 16 << 10)
    manifest = kit["strict_json"](raw)
    kit["verify_manifest"](manifest)
    verified = kit["verify"](directory, pin)
    ensure(verified["source_sha256"] == manifest["source_sha256"] and raw == read(directory / "PREVIEW.json", 16 << 10),
           "changed preview")
    capture = kit["strict_json"](read(stage / "capture.json", 4096))
    ensure(all(capture[k] == manifest[k] for k in ("base_commit", "source_sha256", "files")), "wrong source stage")
    sums = read(stage / "SOURCE-SHA256SUMS", 2 << 20)
    names = tuple(line.split("  ", 1)[1] for line in sums.decode("ascii").splitlines())
    ensure(sha256(sums).hexdigest() == manifest["source_sha256"], "incorrect source hash")
    expected = reader["CAPTURE"]
    ensure(expected["inventory"](ROOT) == names and expected["manifest"](ROOT, names) == sums, "checkout differs from release")
    results = []
    hashes = set()
    for race in (False, True):
        report = validation["regression"](stage, records, manifest, race)
        path = records / "windows-amd64" / ("race" if race else "full") / "test.jsonl"
        body = read(path, reader["MAX_LOG"])
        digest = sha256(body).hexdigest()
        ensure(digest == report["log_sha256"] and digest not in hashes, "replaced Windows transcript")
        hashes.add(digest)
        results.append(windows_results(reader["parse"](body)))
    for arch in ("amd64", "arm64"):
        binary = manifest["targets"]["linux/" + arch]["sha256"]
        report = guest["linux_record"](records / ("linux-" + arch) / "matrix", arch, binary, "matrix", 40)
        results.append(linux_results(guest["GUEST"]["SUITES"], report["tests"]))
    return results, manifest["source_sha256"]


def rollup(results, keys):
    if not keys or not results:
        return "source" if not results and keys else "absent"
    statuses = [m.get(k, "absent") for m in results for k in keys]
    if "skip" in statuses:
        return "skip"
    return "pass" if all(s == "pass" for s in statuses) else "absent"


def option(value, title):
    return f'<option value="{escape(str(value))}">{escape(title)}</option>'


def render(output, results=(), pin=None, papers=None):
    ensure(bool(results) == bool(pin) and (not pin or len(results) == len(PLATFORMS) and
                                         re.fullmatch("[a-f0-9]{64}", pin)), "invalid record set")
    rows, cases, tasks, citations = catalogue()
    para = RESEARCH["paragraph"]
    if papers is not None:
        ensure(papers.parent == output.parent and papers != output and papers.suffix == ".html" and
               re.fullmatch(r"[A-Za-z0-9_.-]+", papers.name) and not papers.is_symlink() and
               papers.is_file() and papers.stat().st_size < 8 << 20 and
               papers.read_bytes() == RESEARCH["render"](papers).encode("utf-8"), "unexpected research index")

    def cite(key):
        if papers is None:
            return RESEARCH["anchor"](key, f"deep-{key[0].lower()}.zh-CN.md", output)
        return f'<a href="{escape(papers.name)}#{key}" target="_blank" rel="noopener noreferrer">{key}</a>'

    def checks(keys):
        if not keys:
            return '<p class="note">暂未列出可直接验证该项的顶层测试。</p>'
        tests = []
        for key in keys:
            path = cases[key[1]][0].relative_to(ROOT).as_posix()
            link = RESEARCH["anchor"](key[1], "../../" + path, output)
            states = "".join(f'<li class="{s}">{label} · {FINDINGS[s]}</li>'
                             for label, s in zip(PLATFORMS, (m.get(key, "absent") for m in results)))
            tests.append(f'<li>{link}<ul class="chips">{states}</ul></li>')
        return '<ul class="tests">' + "".join(tests) + "</ul>"

    def roadmap(code):
        title, goal = tasks[code]
        studies = "".join(cite(p) for p in citations[code])
        return (f'<div class="gate"><b>{code}　{escape(title)}</b>{para(goal, output)}'
                f'<div class="papers"><span>路线图参考</span>{studies}</div></div>')

    cards = []
    counts = Counter(row.state for row in rows)
    case_count = len({test for row in rows for test in row.cases})
    for row in rows:
        section, doc, _ = SECTIONS[row.section]
        state = STATES.index(row.state)
        source = RESEARCH["anchor"]("核对记录", f"coverage-{doc}.zh-CN.md", output)
        keys = [(cases[n][0].parent.relative_to(ROOT).as_posix(), n) for n in row.cases]
        attrs = " ".join(f'data-{label}="{rollup(suites, keys)}"' for label, suites in (
            ("win", results[:2]), ("linux", results[2:]), ("all", results)))
        state_label = "四组均通过" if results and rollup(results, keys) == "pass" else (
            "含跳过项" if results and rollup(results, keys) == "skip" else
            "需补测" if results and keys else "仅源码" if keys else "无直接用例")
        cards.append(f'''<article id="{row.key}" data-section="{row.section}" data-state="{state}"
          data-tasks="{" ".join(row.tasks)}" {attrs}>
          <header><span class="tag t{state}">{row.state}</span><span>{row.section}.{row.number:02}　{escape(section)}</span></header>
          <h2>{escape(row.title)}</h2>
          {para(row.scope, output)}
          <div class="gap"><h3>还缺什么</h3>{para(row.gap, output)}</div>
          <details><summary><span>使用与验收</span><span>{len(keys)} 项测试 · {state_label}</span></summary>
          <div class="inner"><h3>操作与源码</h3>{para(row.links, output)}
          <h3>回归证据</h3>{checks(keys)}
          <h3>工程验收条件</h3>{"".join(roadmap(c) for c in row.tasks)}
          <footer>{source}<a class="permalink" href="#{row.key}">定位此项</a></footer></div></details>
        </article>''')
    proof = ('当前仅核对源码位置，未读取任何运行结果。' if not results else
             'Windows 为本机常规与竞态回归，Linux 为隔离虚拟机内的选定用例。下方按每项列出的全部测试计数，未纳入矩阵的用例不计通过。')
    chips = "".join(f'<button type="button" data-filter="{i}" aria-pressed="false"><span>{s}</span>'
                    f'<strong>{counts[s]}</strong></button>' for i, s in enumerate(STATES))
    evidence_filter = "".join(option(k, s) for k, s in [
        ("all-pass", "四组均通过"), ("win-pass", "Windows 两组通过"), ("linux-pass", "Linux 两组通过"),
        ("all-absent", "至少一组未覆盖，或无直接用例"), ("all-skip", "含跳过项")]) if results else ""
    values = {
        "PROOF": proof, "HASH": f'<code>源码 SHA-256　{pin}</code>' if pin else "",
        "DESCRIPTION": f"{len(rows)} 项 · {len(tasks)} 项工程任务 · {case_count} 个不同测试",
        "CHIPS": chips, "SECTIONS": "".join(option(n, f"{n}　{name}") for n, (name, _, _) in SECTIONS.items()),
        "TASKS": "".join(option(k, k + " " + v[0]) for k, v in tasks.items()),
        "RECORDS": evidence_filter, "DISABLED": "" if results else "disabled", "CARDS": "\n".join(cards),
        "ROADMAP": RESEARCH["anchor"]("研发路线图", "roadmap.zh-CN.md", output),
        "RESEARCH": (f'<a href="{papers.name}" target="_blank" rel="noopener noreferrer">108 篇论文</a>'
                     if papers else RESEARCH["anchor"]("108 篇论文", "README.md", output)),
    }
    raw = (HERE / "capability-review.html").read_text(encoding="utf-8")
    ensure(set(re.findall("@@([A-Z_]+)@@", raw)) == set(values), "template mismatch")
    page = re.sub("@@([A-Z_]+)@@", lambda m: values[m[1]], raw)
    for tag in ("script", "style"):
        inline, = re.findall(f"<{tag}>(.*?)</{tag}>", page, re.S)
        page = page.replace(f"%%{tag}%%", RESEARCH["digest"](inline))
    return page.encode("utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    dest = parser.add_mutually_exclusive_group(required=True)
    dest.add_argument("--output", type=Path)
    dest.add_argument("--verify-html", type=Path)
    for key in ("stage", "records", "directory", "papers"):
        parser.add_argument("--" + key, type=Path)
    parser.add_argument("--checksums-sha256")
    args = parser.parse_args()
    try:
        target = args.output or args.verify_html
        path = target.resolve()
        ensure(path.parent == ROOT / "dist" and path.suffix == ".html" and
               not target.is_symlink() and re.fullmatch(r"[a-zA-Z0-9_.-]+", path.name), "invalid destination")
        supplied = args.stage, args.directory, args.checksums_sha256, args.records
        ensure(all(supplied) or not any(x is not None for x in supplied), "supply a complete set of records")
        results, pin = evidence(*supplied) if all(supplied) else ((), None)
        page = render(path, results, pin, args.papers.absolute() if args.papers else None)
        if args.verify_html:
            ensure(path.is_file() and path.stat().st_size == len(page) and path.read_bytes() == page,
                   "report does not match source and records")
        else:
            path.parent.mkdir(exist_ok=True)
            with path.open("xb") as f:
                f.write(page)
        print("85 capabilities, " + ("4 test records" if results else "source only") + ", SHA256 " + sha256(page).hexdigest())
    except Exception:
        parser.exit(1, "Review failed. Check source, issue inventory, test names, input records and output path.\n")


if __name__ == "__main__":
    main()
