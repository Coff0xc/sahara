"""Rebuild the offline review from its four paper files, catalogue and engineering tasks."""
from __future__ import annotations

import argparse
import base64
from collections import defaultdict
import hashlib
from html import escape
import os
from pathlib import Path
import re
from urllib.parse import quote, urlsplit

ROOT = Path(__file__).resolve().parents[1]
DOCS = ROOT / "docs" / "production-readiness-research"
GROUPS = {"A": "蜜罐与交互", "B": "MCP 与 Agent", "C": "评测与监督", "D": "部署与运营"}
EXCLUDED = {"D1", "D3", "D28"}
LEVEL = {"A20": "摘要", "D24": "摘要"}
TEST = re.compile(r"\bTest[A-Z][A-Za-z0-9_]*", re.ASCII)
MARKUP = re.compile(r"\[([^]\n]+)\]\(([^)\n]+)\)|`([^`\n]+)`|\*\*([^*\n]+)\*\*")
PAPER = re.compile(r"^#{2,3} ([ABCD]\d+)[ 　]+(.+?)\n(.*?)(?=^#{1,3} |\Z)", re.M | re.S)


def anchor(text, url, output):
    parsed = urlsplit(url)
    if parsed.scheme:
        if parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password:
            raise ValueError("unexpected remote citation")
        dest = url
    else:
        path = (DOCS / parsed.path).resolve(strict=True)
        if not path.is_relative_to(ROOT) or parsed.netloc or parsed.query:
            raise ValueError("link outside the checkout")
        dest = quote(Path(os.path.relpath(path, output.parent)).as_posix(), safe="/.-_")
        if parsed.fragment:
            dest += "#" + quote(parsed.fragment, safe="-")
    return f'<a href="{escape(dest)}" target="_blank" rel="noopener noreferrer">{escape(text)}</a>'


def paragraph(text, output):
    result = []
    start = 0
    for m in MARKUP.finditer(text):
        result.append(escape(text[start:m.start()]))
        if m.group(1):
            result.append(anchor(m[1], m[2], output))
        elif m.group(3):
            result.append(f"<code>{escape(m[3])}</code>")
        else:
            result.append(f"<strong>{escape(m[4])}</strong>")
        start = m.end()
    result.append(escape(text[start:]))
    return "<p>" + "".join(result) + "</p>"


def roadmap():
    targets = defaultdict(list)
    entries = {}
    for line in (DOCS / "roadmap.zh-CN.md").read_text(encoding="utf-8").splitlines():
        fields = [s.strip() for s in line.strip("|").split("|")]
        if len(fields) != 4 or not re.match(r"^P[0-2]-\d\d ", fields[0]):
            continue
        key, name = fields[0].split(" ", 1)
        entries[key] = (name, fields[2])
        for part in fields[3].split("、"):
            match = re.fullmatch(r"([A-D])(\d+)(?:–\1(\d+))?", part)
            if not match:
                raise ValueError(f"unexpected roadmap reference {part}")
            for n in range(int(match[2]), int(match[3] or match[2]) + 1):
                targets[match[1] + str(n)].append(key)
    return targets, entries


def test_paths():
    locations = defaultdict(list)
    for sub in ["cmd", "internal", "eval", "pkg"]:
        for path in sorted((ROOT / sub).rglob("*_test.go")):
            for key in re.findall(r"^func (Test[A-Z]\w*)\(", path.read_text(encoding="utf-8"), re.M):
                locations[key].append(path)
    return locations


def collect():
    original = {}
    for key, name in re.findall(r"^\| ([ABCD]\d+) \| (.*?) \| ", (DOCS / "sources.zh-CN.md").read_text(encoding="utf-8"), re.M):
        if key in original:
            raise ValueError("duplicate bibliography number")
        original[key] = name
    if len(original) != 111 or not EXCLUDED.issubset(original):
        raise ValueError("bibliography inventory changed")
    papers = {}
    tests = test_paths()
    for group in GROUPS:
        path = DOCS / f"deep-{group.lower()}.zh-CN.md"
        for m in PAPER.finditer(path.read_text(encoding="utf-8")):
            key, title, body = m.groups()
            if not key.startswith(group) or key not in original or key in papers or key in EXCLUDED:
                raise ValueError(f"unexpected or duplicate paper: {key}")
            title = title.strip(" ·　")
            if not re.search(r"\]\(https://", body):
                raise ValueError(f"missing primary source: {key}")
            case_names = sorted(set(TEST.findall(body)))
            files = sorted({s for s in re.findall(r"\]\(([^)]*?_test\.go)\)", body)})
            if not files and not case_names:
                raise ValueError(f"missing test entry: {key}")
            for test in case_names:
                if not tests.get(test):
                    raise ValueError(f"unable to locate {key} test: {test}")
            papers[key] = (title, original[key], body.strip(), case_names, files)
    if set(papers) != set(original) - EXCLUDED:
        raise ValueError("missing paper")
    return papers, tests


def digest(s):
    return base64.b64encode(hashlib.sha256(s.encode()).digest()).decode("ascii")


def render(output: Path):
    papers, tests = collect()
    targets, tasks = roadmap()
    if set(targets) - set(papers):
        raise ValueError("roadmap cites an unknown study")
    rows, articles = [], []
    for i, (key, (title, original, body, names, files)) in enumerate(papers.items()):
        level = LEVEL.get(key, "相关正文")
        css = "" if key not in LEVEL else " limited"
        tags = targets[key]
        rows.append(f'<button type="button" class="row{css}" data-paper="{key}" data-group="{key[0]}" '
                    f'data-level="{level}" data-tasks="{" ".join(tags)}" aria-controls="p-{key}">'
                    f'<b>{key}</b><span>{escape(title)}</span></button>')
        sections = "".join(paragraph(p.replace("\n", " "), output) for p in body.split("\n\n") if p.strip())
        links = []
        for test in names:
            links.extend(anchor(test, "../../" + p.relative_to(ROOT).as_posix(), output) for p in tests[test])
        links.extend(anchor(Path(name).name, name, output) for name in files)
        follow = "".join(f'<li><b>{task} · {escape(tasks[task][0])}</b>{paragraph(tasks[task][1], output)}</li>'
                         for task in tags)
        if follow:
            follow = f'<section class="todo"><h3>路线图中的验收条件</h3><ul>{follow}</ul></section>'
        visibility = " hidden" if i else ""
        articles.append(f'<article id="p-{key}"{visibility}><header><span>{key} &nbsp; / &nbsp; {GROUPS[key[0]]}</span>'
                        f'<em class="level{css}">{level}</em></header><h2>{escape(title)}</h2>'
                        f'<p class="citation">{escape(original)}</p>{sections}{follow}'
                        f'<section class="tests"><h3>仓库中的测试入口</h3>{"".join(links)}</section>'
                        '<p class="scope">链接指向本地源码。回归只验证对应的软件行为。论文数据、拟议实验和现场成绩分别计量。</p></article>')
    filters = "".join(f'<option value="{k}">{k} · {v}</option>' for k, v in GROUPS.items())
    task_filter = "".join(f'<option value="{k}">{k} · {escape(v[0])}</option>' for k, v in tasks.items())
    links = " · ".join([anchor("工程路线图", "roadmap.zh-CN.md", output),
                        anchor("书目原表", "sources.zh-CN.md", output),
                        anchor("重试统计", "../../eval/study/benchmark-attempts.md", output)])
    return f"""<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none';script-src 'sha256-{digest(JS)}';style-src 'sha256-{digest(CSS)}';base-uri 'none';form-action 'none'">
<title>Sahara · 108 篇论文与产品验收</title><style>{CSS}</style></head>
<body>
<div class="head"><div class="brand"><div class="mark" aria-hidden="true">S</div><div><small>SAHARA &nbsp; / &nbsp; 研究与交付</small><h1>108 篇论文与产品验收</h1></div></div>
<div class="meta"><span>2026.12.27 &nbsp; · &nbsp; 本地研究版</span><div>{links}</div></div></div>
<main><aside><div class="refine">
<label for="q">在 108 篇复核记录中查找</label>
<input id="q" type="search" placeholder="编号、关键词、测试名…" autocomplete="off">
<div class="pair"><select aria-label="研究方向" id="group"><option value="">全部方向</option>{filters}</select>
<select aria-label="证据范围" id="level"><option value="">全部证据</option><option>相关正文</option><option>摘要</option></select></div>
<select aria-label="路线图任务" id="task"><option value="">全部路线图任务与延伸研究</option>{task_filter}</select>
<div class="count"><output aria-live="polite" id="count">108 篇</output><button id="clear" type="button">重置筛选</button></div></div>
<nav id="results" aria-label="论文目录">{"".join(rows)}</nav></aside>
<div class="reader" id="reader"><div class="summary"><strong>核实范围</strong><span>{len(papers) - len(LEVEL)} 篇相关正文　{len(LEVEL)} 篇摘要</span></div>
<div id="empty" hidden><h2>没有匹配的记录</h2><p>请更换关键词或重置筛选。</p></div>
{"".join(articles)}
<footer><button id="prev" type="button">← 上一篇</button><span id="position"></span><button id="next" type="button">下一篇 →</button></footer></div></main>
<script>{JS}</script></body></html>"""

CSS = """
:root{color-scheme:light;--ink:#152f35;--sea:#086858;--line:#d9e2df;--sub:#586b70;--amber:#95500f}
*{box-sizing:border-box}
body{margin:0;background:#f3f5f0;color:var(--ink);font:15px/1.7 system-ui,"Microsoft YaHei UI",sans-serif}
button,input,select{font:inherit;color:inherit}
button,select{cursor:pointer}
[hidden]{display:none!important}
a{color:var(--sea);text-decoration-color:#91b7b2;text-underline-offset:.22em;overflow-wrap:anywhere}
a:hover{color:#9d501a}
:focus-visible{outline:3px solid #db8b32;outline-offset:-2px}
.head{display:flex;justify-content:space-between;align-items:center;gap:12px;background:#11373a;color:white;padding:22px max(4vw,calc((100vw - 1420px)/2))}
.brand,.summary,article header,.count,footer,.pair{display:flex;align-items:center;justify-content:space-between;gap:10px}
.brand{justify-content:flex-start;gap:17px}
.mark{padding:3px 14px;background:#e5b26b;color:#153638;border-radius:3px;font:700 36px/1.28 Georgia,serif}
small,.meta span{font-size:12px;letter-spacing:.085em;color:#c0d7d3}
h1,h2,h3,p,ul{margin:0}
h1{font-size:clamp(19px,2.1vw,27px);font-weight:640;line-height:1.44}
.meta{text-align:right;font-size:14px}
.meta a{color:white;text-decoration-color:#668d89}
main{display:grid;grid-template-columns:minmax(300px,29%) minmax(0,1fr);gap:22px;width:min(1420px,92%);margin:24px auto}
aside,.reader{border:1px solid var(--line);background:white;border-radius:10px;overflow:hidden}
.reader{align-self:start}
aside{align-self:start;position:sticky;top:14px;display:flex;flex-direction:column;max-height:calc(100vh - 50px)}
.refine{padding:17px 18px 6px;border-bottom:1px solid var(--line)}
label{display:block;font-size:14px;font-weight:650}
input,select{display:block;min-width:0;width:100%;padding:9px;margin:7px 0 0;font-size:14px;border:1px solid #becdca;background:#fff;border-radius:5px}
.count,header,.citation,footer,.scope{color:var(--sub);font-size:13px}
.count{margin-top:8px}
button{border:none;background:none;text-align:left}
#clear{padding:5px;font-weight:600;color:var(--sea)}
nav{overflow-y:auto;min-height:0;scrollbar-width:thin}
.row{display:grid;width:100%;grid-template-columns:37px 1fr;text-align:left;align-items:baseline;gap:6px;font-size:14px;line-height:1.55;padding:15px 16px;border-bottom:1px solid #e9efed;border-left:4px solid transparent}
.row b,header>span{color:var(--sea);font:650 14px/1.5 ui-monospace,"Microsoft YaHei",monospace}
.row.limited b{color:var(--amber)}
.row:hover{background:#f0f5f4}
.row[aria-current=true]{border-left-color:var(--sea);background:#e5f3ee;font-weight:620}
.summary{justify-content:flex-start;flex-wrap:wrap;font-size:14px;background:#e6eeea;color:#365d59;padding:12px clamp(18px,3vw,48px)}
.summary strong{margin-right:10px}
article,#empty{padding:30px clamp(22px,3.8vw,58px) 28px;overflow-wrap:anywhere;min-height:56vh}
.level{font-style:normal;border:1px solid #cadbd7;border-radius:12px;color:var(--sea);padding:1px 10px;background:#f0f9f5}
.level.limited{color:var(--amber);background:#fff4e6;border-color:#f3cf9a}
h2{font-size:clamp(22px,2.15vw,31px);line-height:1.42;letter-spacing:-.015em;margin:13px 0 12px}
.citation{padding-bottom:20px;border-bottom:1px solid var(--line);margin-top:0}
p{margin-top:16px;font-size:16px;line-height:1.95}
code{font:14px/1.6 Consolas,monospace;background:#eff4f5;color:#294c5a;border-radius:3px;padding:.14em .26em}
h3{font-size:15px;letter-spacing:.015em}
.todo,.tests{margin-top:22px}
.todo{border-left:3px solid #d79645;background:#fcf7ee;padding:15px 20px}
.todo p,.todo li{font-size:14px;line-height:1.8;margin-top:4px}
ul{padding:5px 0 0 18px}
.tests a{display:block;font-size:14px;margin-top:5px;font-family:Consolas,monospace}
.scope{margin-top:21px}
footer{padding:12px clamp(18px,3vw,48px);border-top:1px solid var(--line);background:#f9fbfa}
footer button{font-weight:620;padding:7px 10px;border:1px solid #c6d5d1;border-radius:5px;background:white;color:var(--sea)}
footer button:disabled{opacity:.46;cursor:default}
@media(max-width:820px){
.head{align-items:flex-start;flex-direction:column;padding:16px;gap:7px}
.mark{font-size:28px;padding:4px 11px}
.meta{font-size:13px}.meta span{display:none}
main{display:block;width:94%;margin:12px auto}
aside{position:static;max-height:none;margin-bottom:12px}
nav{max-height:22vh}.row{padding:11px 14px}
.refine{padding:11px 13px 3px}
input,select{padding:8px}
.summary{font-size:12px;gap:0 6px;padding:11px 16px}
article,#empty{padding:20px 18px}
p{font-size:15px}
}
@media print{aside,.head .meta,footer,.summary{display:none}main{display:block;width:100%}.reader{border:0}.head{color:#142e30;background:none;padding:0}.mark{display:none}a{color:inherit}}
"""

JS = """
'use strict';
const $ = id => document.getElementById(id);
const entries = [...document.querySelectorAll('.row')].map(button=>{
  const id=button.dataset.paper, paper=$('p-'+id);
  return {id,button,paper,text:(id+' '+paper.textContent).toLowerCase()};
});
let shown=[], selected=null;
function choose(entry, move, scroll) {
  selected=entry;
  entries.forEach(item=>{
    item.button.setAttribute('aria-current', String(entry===item));
    item.paper.hidden=item!==entry;
  });
  $('empty').hidden=Boolean(entry);
  const index=shown.indexOf(entry);
  $('prev').disabled=index<1;
  $('next').disabled=index<0||index+1>=shown.length;
  $('position').textContent=entry?(index+1)+' / '+shown.length:'';
  if(!entry)return;
  if(move&&location.hash!=='#'+entry.id) location.hash=entry.id;
  const nav=$('results'), button=entry.button;
  const r=button.getBoundingClientRect(), n=nav.getBoundingClientRect();
  if(r.top<n.top||r.bottom>n.bottom)nav.scrollTop+=r.top-n.top;
  if(scroll) $('reader').scrollIntoView({block:'start'});
}
function filter() {
  const q=$('q').value.toLowerCase().trim(), group=$('group').value, level=$('level').value, task=$('task').value;
  shown=entries.filter(item=>{
    const d=item.button.dataset;
    const matches=/^[abcd][0-9]+$/.test(q)?item.id.toLowerCase()===q:item.text.includes(q);
    const visible=matches && (!group||d.group===group) && (!level||d.level===level) && (!task||d.tasks.split(' ').includes(task));
    item.button.hidden=!visible;
    return visible;
  });
  $('count').textContent=shown.length+' / 108 篇';
  choose(shown.includes(selected)?selected:shown[0],false,false);
}
function reset(){
  for(const id of ['q','group','level','task'])$(id).value='';
  selected=null;
  filter();
}
function fragment(){
  const item=entries.find(row=>row.id===location.hash.slice(1));
  if(!item)return;
  if(!shown.includes(item))reset();
  choose(item,false,false);
}
entries.forEach(item=>item.button.addEventListener('click',()=>choose(item,true,innerWidth<=820||scrollY>95)));
$('q').addEventListener('input',filter);
['group','level','task'].forEach(id=>$(id).addEventListener('change',filter));
$('prev').onclick=()=>choose(shown[shown.indexOf(selected)-1],true,true);
$('next').onclick=()=>choose(shown[shown.indexOf(selected)+1],true,true);
$('clear').onclick=()=>{reset();$('q').focus();location.hash='';};
window.addEventListener('hashchange',fragment);
window.addEventListener('resize',()=>choose(selected,false,false));
filter();
fragment();
"""

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="new .html file in the repository's dist folder")
    args = parser.parse_args()
    dest = args.output.resolve()
    if dest.parent != (ROOT / "dist").resolve() or dest.suffix != ".html" or dest.exists():
        parser.error("use a new HTML filename under dist")
    document = render(dest)
    dest.parent.mkdir(exist_ok=True)
    with dest.open("xb") as f:
        f.write(document.encode("utf-8"))
    print(f"Verified {len(GROUPS)} groups and {document.count('<article ')} articles in {dest.name}")
