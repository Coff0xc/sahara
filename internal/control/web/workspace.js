"use strict";

// Search uses the same authorized entrance buttons as primary navigation.
const workspaceSearch = $("workspace-search-dialog");
const workspaceQuery = $("workspace-query");
const workspaceResults = $("workspace-results");

// Page links are the source of truth for role visibility, compact navigation and search.
const deck = $("pages");
const regions = Array.from(deck.querySelectorAll(".nav-region"));
const pageIcons = {
  "model-access": "M9 3v3m6-3v3M9 18v3m6-3v3M3 9h3m-3 6h3m12-6h3m-3 6h3M6 6h12v12H6zM10 10h4v4h-4z",
  enterprise: "M3 21V7l9-4 9 4v14H3ZM8 10h1m6 0h1M8 14h1m6 0h1M10 21v-4h4v4",
  assistant: "M20 12v5a2 2 0 0 1-2 2H9l-5 3v-3H3V5h9M7 10h3m-3 4h7M17 2l1.5 3.5L22 7l-3.5 1.5L17 12l-1.5-3.5L12 7l3.5-1.5z",
  automation: "M4 7h16M4 12h9M4 17h7M15 16l2 2 4-5M6 4v5m5 1v4m-4 1v4",
  swarm: "M10 3h4v4h-4zM3 17h5v4H3zm13 0h5v4h-5zM12 7v5H5.5v5m6.5-5h6.5v5",
  overview: "M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z",
  alerts: "M5 10a7 7 0 1 1 14 0v4l2 3H3l2-3zM10 21h4",
  "event-search": "M13 4H4v16h8M7 8h5m-5 4h2M20 14a4 4 0 1 1-8 0 4 4 0 1 1 8 0Zm-1 3 3 3",
  aidecoy: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM16 12a4 4 0 1 1-8 0 4 4 0 1 1 8 0Zm-4 0L21 3",
  "external-observations": "M2 12s4-7 10-7 10 7 10 7-4 7-10 7S2 12 2 12ZM15 12a3 3 0 1 1-6 0 3 3 0 1 1 6 0Z",
  "case-queue": "M3 5h7l2 3h9v12H3zM7 12h9m-9 4h6",
  sessions: "M3 4h18v13H9l-6 4zM7 9h10M7 13h6",
  workflow: "M3 3h6v6H3zM6 9v8h8m0-3h7v6h-7zM13 6h8m-4-3 4 3-4 3",
  "evidence-access": "M5 10h14v11H5zM8 10V7a4 4 0 0 1 8 0v3m-4 5v2",
  scenarios: "M2 7l10-5 10 5-10 5zM2 12l10 5 10-5M2 17l10 5 10-5",
  operations: "M12 2l9 5v10l-9 5-9-5V7zm0 20V12L3 7m9 5 9-5M7 5l10 5",
  defense: "M4 5l8-3 8 3v6q0 7-8 11-8-4-8-11ZM8 12l3 3 5-6",
  "ai-trials": "M8 3h8m-6 0v6l-6 10q-1 2 2 2h12q3 0 2-2L14 9V3M8 14h8",
  nodes: "M9 2h6v6H9zM2 16h6v6H2zm14 0h6v6h-6zM12 8v4m-7 4v-4h14v4",
  agents: "M3 6h18v13H3zM9 11v3m6-3v3M12 6V2M1 11v3m22-3v3",
  policy: "M3 7h4m4 0h10M3 17h10m4 0h4M7 5h4v4H7zm6 10h4v4h-4z",
  sources: "M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM6 6l12 12",
  "ops-report": "M4 3v17h17M9 15V9m5 6V5m5 10v-4",
  "queue-review": "M3 7l3-4h12l3 4v13H3zM3 13h5l2 3h4l2-3h5m-9-8v4m0 2v.2",
  audit: "M5 3h10l4 4v14H5zM9 9h4m-4 4h6m-6 4h5",
  operators: "M3 20a6 6 0 0 1 12 0M13 7a4 4 0 1 1-8 0 4 4 0 1 1 8 0Zm4-3a4 4 0 0 1 0 7m0 3a6 6 0 0 1 4 6",
  approvals: "M8 5H4v16h16V5h-4M8 3h8v4H8zm0 11 3 3 5-6"
};
function addPageIcon(button, tab) {
  const icon = vector(button, "svg", {viewBox:"0 0 24 24", class:"icon", "aria-hidden":"true"});
  vector(icon, "path", {d:pageIcons[tab]});
  button.prepend(icon);
}
// Keep page identity on the original navigation controls. Search, browser
// history and keyboard navigation can still reach a folded section.
const folds = new Map();
const visitedPages = [];
const shortcuts = regions.map(region => {
  const pages = region.querySelectorAll(".nav-button");
  for (const page of pages) {
    addPageIcon(page, page.dataset.tab);
    page.title = workspaceTitles[page.dataset.tab];
  }
  const heading = region.querySelector("h2");
  const name = heading.textContent;
  if (pages.length > 1 && region.id !== "nav-overview") {
    const toggle = node("button",name,"nav-fold");
    toggle.type = "button";
    toggle.setAttribute("aria-expanded","true");
    toggle.onclick = () => {
      const folded = region.classList.toggle("folded");
      toggle.setAttribute("aria-expanded",String(!folded));
    };
    heading.replaceChildren(toggle);
    folds.set(region,toggle);
  }
  const button = node("button");
  button.type = "button";
  button.setAttribute("aria-label", name);
  button.setAttribute("aria-controls", region.id);
  addPageIcon(button, region.id === "nav-overview" ? "overview" : pages[0].dataset.tab);
  button.append(node("span", ({"AI 研判":"AI", "防御验证":"防御", "AI 试验":"评测", "运营管理":"运营"})[name] || name));
  button.onclick = () => {
    const page = region.querySelector(".active:not([hidden]):enabled") ||
      region.querySelector(".nav-button:not([hidden]):enabled");
    page?.click();
  };
  $("workspace-groups").append(button);
  return button;
});

function revealPage() {
  const link = deck.querySelector(".active:not([hidden])");
  if (!link || !deck.clientWidth) return;
  const viewport = deck.getBoundingClientRect();
  let bounds = link.getBoundingClientRect();
  // Keep adjacent AI tasks visible together on the horizontal page strip.
  if (link.closest("#nav-assistant") && $("workspace-groups").clientWidth) {
    const group = $("nav-assistant").getBoundingClientRect();
    if (group.width + 24 <= viewport.width) bounds = group;
  }
  if (bounds.left < viewport.left || bounds.right > viewport.right) {
    deck.scrollLeft += bounds.left - viewport.left - 12;
  }
  if (bounds.top < viewport.top || bounds.bottom > viewport.bottom) {
    deck.scrollTop += bounds.top - viewport.top - 12;
  }
}
function syncWorkspaceNavigation() {
  regions.forEach((region, i) => {
    const pages = [...region.querySelectorAll(".nav-button:not([hidden])")];
    const active = pages.find(b => b.classList.contains("active"));
    region.hidden = shortcuts[i].hidden = !pages.length;
    shortcuts[i].disabled = pages.every(b => b.disabled);
    shortcuts[i].setAttribute("aria-pressed", String(Boolean(active)));
    if (active) {
      if (folds.has(region)) {
        region.classList.remove("folded");
        folds.get(region).setAttribute("aria-expanded","true");
      }
      const group = region.querySelector("h2").textContent, title = workspaceTitles[state.tab];
      $("crumb").textContent = (group === title || group === (typeof englishUI !== "undefined" && englishUI[title])) ? title : group + " / " + title;
    }
  });
  if (state.token && visitedPages[0] !== state.tab && deck.querySelector(".active:not([hidden]):enabled")) {
    const prior = visitedPages.indexOf(state.tab);
    if (prior >= 0) visitedPages.splice(prior,1);
    visitedPages.unshift(state.tab);
    visitedPages.length = Math.min(6,visitedPages.length);
  }
  $("last-sync").hidden = state.tab !== "overview";
  $("poll-rate").hidden = !["overview","sessions","agents","scenarios"].includes(state.tab);
  revealPage();
}
new ResizeObserver(revealPage).observe(deck);
$("home").onclick = () => {
  const first = deck.querySelector(".nav-button:not([hidden]):enabled:not([data-tab=assistant],[data-tab=model-access])");
  if (first) { first.click(); window.scrollTo(0, 0); }
};
$("collapse").onclick = () => {
  const compact = $("workspace").classList.toggle("compact");
  const toggle = $("collapse");
  toggle.setAttribute("aria-expanded", String(!compact));
  toggle.title = compact ? "展开侧栏" : "折叠侧栏";
  toggle.setAttribute("aria-label", toggle.title);
};
const motionButtons = [$("motion"), $("workspace-motion")];
function setMotion(paused) {
  document.documentElement.classList.toggle("motion-off", paused);
  for (const button of motionButtons) {
    button.title = paused ? "开启界面动效" : "关闭界面动效";
    button.setAttribute("aria-label", button.title);
    button.querySelector("path").setAttribute("d", paused ? "M7 5l11 7-11 7z" : "M9 5v14M15 5v14");
  }
}
const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)");
setMotion(reducedMotion.matches);
reducedMotion.addEventListener("change", event => setMotion(event.matches));
for (const button of motionButtons) {
  button.onclick = () => setMotion(!document.documentElement.classList.contains("motion-off"));
}

// Only animate a changed reading or a deliberate interaction.
function showInteraction(element) {
  if (!document.documentElement.classList.contains("motion-off")) element.classList.add("responding");
}
function clearResponse(event) {
  if (event.target.classList.contains("responding")) event.target.classList.remove("responding");
}
document.addEventListener("animationend", clearResponse);
document.addEventListener("animationcancel", clearResponse);
document.addEventListener("click", event => {
  const button = event.target.closest("button:enabled");
  if (button && !button.matches(".nav-button, #motion, #workspace-motion, .readings button, .stage")) showInteraction(button);
}, true);

// Index operator vocabulary in both languages without indexing evidence or
// storing search history. Visibility and permissions are checked on every use.
const workspaceTerms = {
  alerts: "待办 告警 接手 处置 未处理 排查 待调查 open alert assign",
  sessions: "活动 访问记录 会话详情 来源 SSH 重放 回放 来源关联 investigate replay activity",
  "case-queue": "立案 结案 分派 负责人 交接 跟进 证据 审阅 cases assign handover",
  "event-search": "日志 搜索 时间范围 请求 过滤 查找 log event history filter",
  workflow: "任务链 时间轴 回执 拒绝 交接 跨协议 追踪 task timeline handoff trace",
  nodes: "拓扑图 探针 健康 心跳 离线 积压 接入 在线 topology sensor offline heartbeat",
  scenarios: "仿真引擎 运行状态 同步 版本 分配 部署 simulation engine status",
  swarm: "画布 编排 拓扑 资源 规划 蜜罐群 canvas plan",
  "ops-report": "周报 月报 日报 报表 趋势 统计 数据分析 运营报告 dashboard trends reports",
  "model-access": "模型接入 模型配置 接入配置 AI 状态 大模型 模型调用审计 模型用量 预算 本机模型 llm setup model calls audit usage",
  assistant: "日常研判 AI 助手 问答 运维助手 工具 手动技能 只读查询 harness skill mcp help chat",
  automation: "日常研判 后台规则 定时 智能研判 模型分析 自动化 review rules",
  "ai-trials": "智能体接入 智能体试验 合成任务 评测试验 评测 回执 agent llm evaluation benchmark",
  "queue-review": "投递失败 重试 死信 重新发送 delivery retry"
};
document.addEventListener("sahara:clear-workflow",() => {
  if (!state.token) visitedPages.length = 0;
});
function renderWorkspaceSearch() {
  const query = workspaceQuery.value.trim().toLocaleLowerCase();
  const terms = query.split(/\s+/).filter(Boolean);
  workspaceResults.replaceChildren();
  const matches = [];
  for (const button of document.querySelectorAll(".nav-button")) {
    if (button.hidden || button.disabled || !operatorTabAllowed(button.dataset.tab)) continue;
    const tab = button.dataset.tab;
    const title = workspaceTitles[tab];
    const description = workspaceDescriptions[tab];
    const group = button.closest(".nav-region").querySelector(".nav-region-heading").textContent;
    const keywords = [title, description, group, tab, englishUI[title],englishUI[description],workspaceTerms[tab]].join(" ").toLocaleLowerCase();
    if (!terms.every(term => keywords.includes(term))) continue;
    const result = node("button", undefined, "workspace-result");
    result.type = "button";
    addPageIcon(result, tab);
    result.append(node("strong", title), node("span", group + " · " + description));
    result.addEventListener("click", () => {
      workspaceSearch.close();
      openTab(tab);
      $("page-title").focus();
    });
    const titles = [title, tab, englishUI[title]].filter(Boolean).map(value => value.toLocaleLowerCase());
    const recent = visitedPages.indexOf(tab);
    const score = !query ? (recent > 0 ? 10 - recent : 0) :
      titles.includes(query) ? 3 : titles.some(value => value.includes(query)) ? 2 :
      workspaceTerms[tab]?.includes(query) ? 1 : 0;
    if (!query && recent > 0) {
      const label = node("small",document.documentElement.lang === "en" ? "Recent" : "最近访问","workspace-recent");
      label.setAttribute("translate","no");
      result.append(label);
    }
    matches.push({result, score});
  }
  matches.sort((a, b) => b.score - a.score);
  workspaceResults.append(...matches.map(match => match.result));
  const count = workspaceResults.children.length;
  $("workspace-search-status").textContent = count ? `找到 ${count} 个入口` : "没有符合条件的入口";
}

function openWorkspaceSearch() {
  if ($("workspace").hidden || document.querySelector("dialog[open]")) return;
  workspaceQuery.value = "";
  renderWorkspaceSearch();
  workspaceSearch.showModal();
  workspaceQuery.focus();
}

$("workspace-search").addEventListener("click", openWorkspaceSearch);
$("workspace-search-close").addEventListener("click", () => workspaceSearch.close());
workspaceQuery.addEventListener("input", renderWorkspaceSearch);
workspaceSearch.addEventListener("close", () => {
  workspaceQuery.value = "";
  workspaceResults.replaceChildren();
});
workspaceSearch.addEventListener("keydown", event => {
  if (event.isComposing) return;
  if (event.key === "Escape") {
    event.preventDefault();
    workspaceSearch.close();
    return;
  }
  if (!["ArrowDown", "ArrowUp", "Enter"].includes(event.key)) return;
  const options = Array.from(workspaceResults.children);
  if (!options.length) return;
  if (event.key === "Enter" && event.target === workspaceQuery) {
    event.preventDefault();
    options[0].click();
    return;
  }
  if (event.key === "Enter") return;
  const index = options.indexOf(document.activeElement);
  const next = event.key === "ArrowDown" ? index + 1 : index < 0 ? options.length - 1 : index - 1;
  event.preventDefault();
  (options[next] || workspaceQuery).focus();
});

document.addEventListener("keydown", event => {
  if (event.key.toLowerCase() !== "k" || !(event.ctrlKey || event.metaKey) || event.altKey || $("workspace").hidden) return;
  if (document.querySelector("dialog[open]")) return;
  event.preventDefault();
  openWorkspaceSearch();
});
syncWorkspaceNavigation();

// Keep large local result sets out of the DOM. Server-cursor tables retain
// their own next/previous controls.
function pagedRows(label, size, render) {
  const root = node("div", undefined, "paged-rows");
  const body = node("div"), footer = node("div", undefined, "page-controls");
  const status = node("span");
  status.setAttribute("role","status");
  let page = 0, rows = [];
  const back = node("button","上一页"), next = node("button","下一页");
  back.type = next.type = "button";
  back.onclick = () => show(page - 1);
  next.onclick = () => show(page + 1);
  // The synchronous page change owns the buttons' disabled states.
  function show(index) {
    const pages = Math.max(1, Math.ceil(rows.length / size));
    page = Math.max(0,Math.min(index,pages-1));
    body.replaceChildren();
    if (rows.length) render(body,rows.slice(page*size,(page+1)*size));
    else body.append(node("p","没有符合条件的" + label + "。","muted"));
    status.textContent = label + " " + num(rows.length) + " 条 · " + (page+1) + " / " + pages;
    back.disabled = page === 0;
    next.disabled = page === pages - 1;
  }
  footer.append(status,back,next);
  root.append(body,footer);
  return {root, update(items) {rows=items; show(0);}};
}

function returnControl(){
  const back=$("return-top");
  back.hidden=scrollY<Math.max(480,innerHeight*.7)||!state.token;
  back.title=consoleText("回到顶部","Back to top");
  back.setAttribute("aria-label",back.title);
}
$("return-top").onclick=()=>{
  $("page-title").tabIndex=-1;
  $("page-title").focus({preventScroll:true});
  window.scrollTo({top:0,behavior:document.documentElement.classList.contains("motion-off")?"auto":"smooth"});
};
window.addEventListener("scroll",returnControl,{passive:true});
window.addEventListener("sahara:language",returnControl);
returnControl();
