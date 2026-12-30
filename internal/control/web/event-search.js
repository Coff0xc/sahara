"use strict";

labels.events_searched = "检索脱敏事件";
const eventFinder = {generation: 0, filters: {}, cursors: [""], offset: 0};
let eventReturn = null;

// Keep only the submitted query and seek positions in memory. Results are
// fetched again under the current authorization, including on browser back.
function rememberEventResult(id) {
  eventReturn = {filters:eventFinder.filters, cursors:eventFinder.cursors.slice(),
    offset:eventFinder.offset, expanded:$("search-filters").open, id};
}

function investigationReturn(tab) {
  $("investigation-return")?.remove();
  const button=actionButton(tab==="case-queue"?consoleText("返回案件队列","Back to case queue"):
    consoleText("返回检索结果","Back to results"),()=>openTab(tab));
  button.id="investigation-return";
  button.dataset.tabTarget=tab;
  $("workflow-back").after(button);
}
window.addEventListener("sahara:language",()=>{
  const button=$("investigation-return");
  if(button)investigationReturn(button.dataset.tabTarget);
});
document.addEventListener("sahara:clear-workflow",()=>{
  $("investigation-return")?.remove();
  if (!state.token)eventReturn=null;
});
$("session-search-back").onclick=()=>openTab("event-search");
let openedWalkthrough = false;
function clearWalkthrough() {
  openedWalkthrough = false;
  $("local-walkthrough").open = false;
  $("local-walkthrough").hidden = true;
  $("walkthrough-event").value = "";
  for (const id of ["walkthrough-status", "walkthrough-ready", "walkthrough-error"]) $(id).textContent = "";
}
function renderWalkthrough(data) {
  if (data.managed_local !== true || state.operator || !state.token) { clearWalkthrough(); return; }
  const panel = $("local-walkthrough");
  const service = data.runtime_status, health = service?.health;
  const status = service?.node_summary;
  const online = status && status.online > 0 && !status.modes.paused;
  const ready = online && health?.storage?.ready && health?.readings?.ordinary?.remaining > 0;
  panel.hidden = false;
  if (!openedWalkthrough) {
    panel.open = !data.counters.interactions;
    openedWalkthrough = true;
  }
  $("walkthrough-status").textContent = ready ? "核对本机采集结果" : "先检查运行状态";
  $("walkthrough-ready").textContent = ready
    ? "已收到节点心跳，中心仍有事件容量。示例命令还会在发送前核对三个本机服务。"
    : "先检查节点、暂停策略和存储容量。保持启动窗口打开，用 local --status 确认三个角色都已就绪。";
}
$("walkthrough-nodes").addEventListener("click", () => openTab("nodes"));
onTask($("walkthrough-form"), "submit", async event => {
  event.preventDefault();
  const field = $("walkthrough-event"), id = field.value.trim();
  if (state.operator || !state.token || state.tab !== "overview" || $("local-walkthrough").hidden) return;
  if (!isSearchEventID(id) || id.length !== 36) {
    $("walkthrough-error").textContent = "只需完整的 36 位事件 ID，请勿输入密钥或令牌。";
    field.value = "";
    field.focus();
    return;
  }
  $("walkthrough-error").textContent = "";
  field.value = "";
  await openTab("event-search", {eventID:id});
  if (state.tab === "event-search") $("search-event_id")?.focus();
});
const searchStates = {observed:"初次访问", probing:"持续探测", engaged:"深入交互", canary:"跟随诱饵", closed:"已关闭", unknown:"未知"};
const searchLevels = {high:"高风险", medium:"中风险", low:"低风险", unknown:"风险未知"};
const searchSources = {interaction:"交互事件", ssh_closed:"SSH 连接结束"};
const searchTargets = {...targets, login:"登录", connection_closed:"连接结束", interaction_observed:"交互已记录"};
const searchReasons = {
  no_validated_permission_violation:"未确认越权", validated_write_denied:"已拒绝写入", planted_credential_used:"已使用投放凭据",
  multiple_probe_indicators:"多种探测信号", service_unavailable:"服务不可用", diagnostic_receipt_followed:"跟随诊断线索",
  read_only_action:"只读操作", input_did_not_match:"输入不匹配"
};

function clearEventSearch() {
  if(!state.token)eventReturn=null;
  eventFinder.generation++;
  Object.assign(eventFinder, {filters:{}, cursors:[""], offset:0});
  $("event-search-content")?.replaceChildren();
}

function eventSearchField(title, name, type, entries = {}) {
  const label = node("label", title, "filter-label");
  const control = node(type === "select" ? "select" : "input");
  control.name = name;
  control.id = "search-" + name;
  if (type === "select") {
    control.append(new Option("全部", ""));
    for (const [value, text] of Object.entries(entries)) control.append(new Option(text, value));
  } else {
    control.type = type;
    control.autocomplete = "off";
    if (type === "datetime-local") control.step = 1;
    else control.maxLength = name === "keyword" ? 128 : name === "event_id" ? 46 : 32;
  }
  label.append(control);
  return label;
}

async function loadEventSearch(eventID = "",eventHour=null) {
  if (!state.token || state.tab !== "event-search") return;
  const resume = !eventID && eventHour===null ? eventReturn : null;
  eventReturn=null;
  $("session-search-back").hidden=true;
  clearEventSearch();
  const root = $("event-search-content");
  root.classList.add("panel");
  const form = node("form");
  form.id = "event-search-form";
  form.autocomplete = "off";
  const top = node("div", undefined, "workflow-badges");
  const protocols = Object.fromEntries(["http","ssh","mcp","redis","mysql","ftp","smtp","unknown"].map(code => [code, code === "unknown" ? "未知" : code.toUpperCase()]));
  top.append(eventSearchField("精确事件 ID", "event_id", "text"), eventSearchField("关键词", "keyword", "search"), eventSearchField("节点 ID", "node_id", "text"),
    eventSearchField("开始时间（含）", "from", "datetime-local"), eventSearchField("结束时间（不含）", "until", "datetime-local"));
  const filters = node("div", undefined, "workflow-badges");
  filters.append(eventSearchField("事件类型", "kind", "select", searchSources),
    eventSearchField("协议", "protocol", "select", protocols), eventSearchField("风险", "risk", "select", searchLevels),
    eventSearchField("事件状态", "state", "select", searchStates), eventSearchField("信号", "signal", "select"),
    eventSearchField("动作", "action", "select"), eventSearchField("战术", "tactic", "select"),
    eventSearchField("技术", "technique", "select"));
  const context = node("p", undefined, "capability-note");
  context.id = "event-technique-scope";
  const controls = node("div", undefined, "operations-actions");
  const submit = node("button", "检索", "primary");
  submit.type = "submit";
  controls.append(submit, actionButton("重置", async () => { form.reset(); await refreshEventSearch(); }));
  const advanced = node("details");
  advanced.id = "search-filters";
  advanced.open = !matchMedia("(max-width: 760px)").matches;
  const filterTitle = node("summary", "协议、风险与行为筛选");
  const filterCount = node("span");
  filterTitle.append(filterCount);
  const showCount = () => {
    const count = [...filters.querySelectorAll("select")].filter(field => field.value).length;
    filterCount.textContent = count ? "已选 " + count + " 项" : "";
  };
  filters.addEventListener("change", showCount);
  form.addEventListener("reset", () => { filterCount.textContent = ""; });
  advanced.append(filterTitle, filters, context);
  form.append(top, advanced, node("p", "时间按浏览器本地时区输入。最多 8 个关键词，以空格分隔，所有词均须命中。仅搜索事件与会话 ID、节点、时间及允许展示的元数据，不检索载荷或来源。", "capability-note"), controls);
  const status = node("p", undefined, "capability-note");
  status.id = "event-search-summary";
  status.setAttribute("role","status");
  const results = node("div", undefined, "workflow-events");
  results.id = "event-search-results";
  const pages = node("div", undefined, "pagination operations-actions");
  pages.id = "event-search-pages";
  root.append(form, status, results, pages);
  $("search-keyword").placeholder = "如 HTTP 配置";
  $("search-event_id").placeholder = "UUID 或 ssh-close-…";
  $("search-event_id").value = eventID;
  if(Number.isSafeInteger(eventHour)&&eventHour>0){
    for(const [key,stamp] of [["from",eventHour],["until",eventHour+3600]]){
      const date=new Date(stamp*1000);
      const field=$("search-"+key);
      const local=new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,19);
      field.value=local;
      // Preserve the chosen instant during a repeated daylight-saving hour.
      field.dataset.utc=date.toISOString();
      field.dataset.local=field.value;
    }
  }
  const restrictTechniques = () => {
    const tactic = $("search-tactic").value, techniques = $("search-technique");
    for (const option of techniques.options) {
      option.disabled = Boolean(option.value && tactic && option.dataset.tactic !== tactic);
      if (option.disabled && option.selected) techniques.value = "";
    }
  };
  $("search-tactic").addEventListener("change", restrictTechniques);
  form.addEventListener("reset", () => {
    for (const opt of $("search-technique").options) opt.disabled = false;
  });
  onTask(form, "submit", event => { event.preventDefault(); return refreshEventSearch(); });
  form.addEventListener("input", () => {
    ++eventFinder.generation;
    status.textContent = "条件已修改，请重新检索。";
    results.replaceChildren();
    pages.replaceChildren();
  });
  if(resume) {
    advanced.open=resume.expanded;
    Object.assign(eventFinder,{filters:resume.filters,cursors:resume.cursors,offset:resume.offset});
    const restoreFields=()=>{
      for(const [key,value] of Object.entries(resume.filters)){
        const field=form.elements.namedItem(key);
        if(!field)continue;
        if(key==="from"||key==="until"){
          const date=new Date(value);
          field.value=new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,19);
          field.dataset.local=field.value;
          field.dataset.utc=value;
        } else field.value=value;
      }
      restrictTechniques();
      showCount();
    };
    restoreFields();
    await eventSearchPage(resume.offset,restoreFields,resume.id);
  } else await refreshEventSearch();
}

async function refreshEventSearch() {
  const form = $("event-search-form");
  if (!form || !state.token || state.tab !== "event-search") return;
  const values = {limit: 20};
  for (const [key, value] of new FormData(form)) {
    if (!value.trim()) continue;
    if(key==="from"||key==="until"){
      const {local,utc}=form.elements.namedItem(key).dataset;
      values[key]=local===value&&utc?utc:new Date(value).toISOString();
    }else values[key]=value.trim();
  }
  if ((values.from && values.until && values.from >= values.until) ||
      (values.node_id && !/^[a-z0-9][a-z0-9-]{0,31}$/.test(values.node_id)) ||
      (values.keyword && values.keyword.split(/\s+/).length > 8)) {
    $("event-search-summary").textContent = "请检查节点 ID、关键词数量和起止时间。";
    return;
  }
  if (values.event_id && !isSearchEventID(values.event_id)) {
    $("event-search-summary").textContent = "请输入完整事件 UUID。SSH 结束事件保留 ssh-close- 前缀，历史 legacy- 引用请用关键词检索。";
    return;
  }
  Object.assign(eventFinder, {filters: values, cursors:[""], offset:0});
  await eventSearchPage(0);
}

async function eventSearchPage(index, restoreFields, focusID) {
  const generation = ++eventFinder.generation, token = state.token;
  const current = () => generation === eventFinder.generation && state.token === token && state.tab === "event-search";
  const status = $("event-search-summary"), results = $("event-search-results"), pages = $("event-search-pages");
  if (!token || !current() || !status || eventFinder.cursors[index] === undefined) return;
  pages.replaceChildren();
  results.replaceChildren();
  status.textContent = "正在读取本页留存事件…";
  try {
    const body = JSON.stringify({...eventFinder.filters, cursor:eventFinder.cursors[index]});
    const page = await json("/api/v1/event-search", {method:"POST", body});
    if (!current()) return;
    for (const [key, options, names] of [["signal", page.signal_options, labels], ["action", page.action_options, searchTargets]]) {
      const select = $("search-" + key);
      if (select.options.length === 1) {
        for (const code of options) select.append(new Option(names[code] ? names[code] + " · " + code : code, code));
      }
    }
    const catalog = new Map((page.technique_options || []).map(item => [item.id, item]));
    if (catalog.size) {
      $("event-technique-scope").textContent = `MITRE ATT&CK® ${page.catalog} · ${page.mapping_version}。仅显示本站规则覆盖的行为线索。选择战术后可筛选对应技术，需在会话中复核。`;
      const tactic = $("search-tactic"), technique = $("search-technique");
      if (technique.options.length === 1) {
        const added = new Set();
        for (const item of catalog.values()) {
          if (!added.has(item.tactic)) {
            tactic.append(new Option(item.tactic + " · " + item.tactic_label, item.tactic));
            added.add(item.tactic);
          }
          const option = new Option(item.id + " · " + item.label, item.id);
          option.dataset.tactic = item.tactic;
          technique.append(option);
        }
      }
    }
    restoreFields?.();
    eventFinder.offset = index;
    eventFinder.cursors.length = index + 1;
    if (page.next_cursor) eventFinder.cursors.push(page.next_cursor);
    const summary = ["按中心登记顺序倒序，检索上界为序号 " + page.high_watermark + "。",
      "本页扫描 " + page.scanned + " 条，上限 " + page.scan_limit + " 条，匹配 " + page.items.length + " 条。"];
    if (page.unavailable_sequences) summary.push("本段有 " + page.unavailable_sequences + " 个序号已不可用，可能受留存清理影响。");
    if (eventFinder.filters.event_id) summary.push("已按完整事件 ID 定位，并核对其他筛选条件。");
    else if (page.next_cursor) summary.push("还有更早的记录可扫描。");
    else summary.push("已到留存范围末端。");
    if (page.has_newer) summary.push("检索开始后有更新，重新检索可查看。");
    status.textContent = summary.join("");
    if (!page.items.length) results.append(node("p", eventFinder.filters.event_id ? "当前留存范围内没有符合全部条件的记录。请核对站点、事件 ID 和其他筛选条件。" : page.next_cursor ? "本页无匹配，可继续扫描更早的事件。" : "本页无匹配。", "muted"));
    let focus;
    for (const item of page.items) {
      const card=eventSearchResult(item,catalog);
      results.append(card);
      if(item.event_id===focusID)focus=card;
    }
    const turn=target=>{
      status.scrollIntoView({block:"start"});
      return eventSearchPage(target);
    };
    const prev = actionButton("上一页", () => turn(index-1));
    const next = actionButton("继续检索", () => turn(index+1));
    prev.disabled = !index;
    next.disabled = !page.next_cursor;
    pages.append(prev, node("span", "第 " + (index+1) + " 页"), next);
    if(focus) {
      focus.querySelector("button")?.focus({preventScroll:true});
      focus.scrollIntoView({block:"center"});
    }
  } catch (error) {
    if (!current()) return;
    const conflict = error.status === 409;
    status.textContent = conflict ? "事件流或检索条件已变化，请重新开始检索。" : error.message;
    pages.append(actionButton(conflict ? "重新检索" : "重试", conflict ? () => {
      if(!restoreFields)return refreshEventSearch();
      eventFinder.cursors=[""];
      return eventSearchPage(0,restoreFields);
    } : () => eventSearchPage(index,restoreFields,focusID)));
  }
}

function isSearchEventID(value) {
  return /^(ssh-close-)?[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value);
}

function eventSearchResult(item, catalog = new Map()) {
  const card = node("article", undefined, "workflow-event");
  const heading = node("h4", item.protocol.toUpperCase() + " · " + (searchTargets[item.action] || item.action) + " · " + searchSources[item.kind]);
  const meta = node("div", undefined, "workflow-badges");
  const location = item.node_id ? item.node_id + (item.node_source === "sensor_name" ? "（按探针名对应）" : "") : "节点未知";
  meta.append(node("span", searchLevels[item.risk], "workflow-badge workflow-risk-" + item.risk),
    node("span", searchStates[item.state]), node("span", location, "workflow-provenance"),
    node("time", new Date(item.received_at).toLocaleString("zh-CN", {hour12:false}) + " · 序号 " + item.sequence));
  card.append(heading, meta);
  if (item.risk_reason) card.append(node("p", searchReasons[item.risk_reason] || item.risk_reason, "capability-note"));
  agentMarkers.render(card,item.signals);
  agentMarkers.chains(card,item.signals);
  const markers=agentMarkers.hits(item.signals);
  const otherSignals=item.signals.filter(code=>!markers.includes(code));
  if (otherSignals.length) card.append(node("p", otherSignals.map(code => labels[code] || code).join(" · "), "workflow-provenance"));
  if (item.techniques?.length) {
    const clues = item.techniques.map(id => catalog.get(id)).filter(Boolean);
    if (clues.length) card.append(node("p", "待复核 · " + clues.map(t => t.id + " " + t.label).join(" / "), "workflow-provenance"));
  }
  card.append(node("p", "事件 " + item.event_id + (item.session_id ? " · 会话 " + item.session_id : ""), "workflow-provenance"));
  if (item.session_id && validCaseID(item.session_id)) {
    const actions = node("div", undefined, "operations-actions");
    const trace=async()=>{
      rememberEventResult(item.event_id);
      const loaded=await openTab("workflow",{workflowSession:item.session_id});
      if(state.tab==="workflow" && timeline.session===item.session_id)investigationReturn("event-search");
      return loaded;
    };
    actions.append(actionButton("查看会话", async () => {
      const token = state.token;
      rememberEventResult(item.event_id);
      await openTab("sessions");
      if (state.token === token && state.tab === "sessions") {
        await loadDetail(item.session_id, false, false);
        if(state.tab==="sessions" && state.selected===item.session_id && eventReturn)$("session-search-back").hidden=false;
      }
    }), actionButton("调查时间线", trace));
    if (item.kind === "interaction" && validCaseID(item.event_id) &&
        (siteAdministrator() || state.operator.role === "analyst")) {
      const openCase = actionButton("打开或新建案件", async () => {
        const token = state.token;
        if (!token || state.tab !== "event-search" || !card.isConnected || document.hidden) return;
        const loaded = await trace();
        if (loaded && state.token === token && timeline.session === item.session_id &&
            state.tab === "workflow" && !document.hidden && timeline.detail) {
          await openInvestigationCase(item.event_id);
        }
      });
      openCase.title = "已有案件会直接打开。首次操作会在案件队列中建立一条待处理记录。";
      actions.append(openCase);
    }
    card.append(actions);
  } else card.append(node("p", "无可直接打开的留存会话。", "muted"));
  return card;
}
