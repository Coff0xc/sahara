"use strict";

const timelineLabels = {
  en: {
    title: "Task timeline", heading: "Investigation tasks", description: "Trace protocol handoffs and evidence provenance.",
    stage: "Stage", risk: "Permission risk", version: "Scenario version", gap: "Evidence gaps",
    all: "All", any: "Any gap", none: "No recorded gaps", prev: "Previous page", next: "Next page", back: "All tasks",
    reload: "Reload timeline", loading: "Loading retained evidence…", idle: "Reload to view retained evidence.",
    empty: "No matching tasks.", unauthorized: "Sign in again to view this task.", failure: "Unable to load retained evidence.",
    inspect: "View task", session: "Open session and signed export", evidence: "Evidence event",
    receipt: "MCP receipt", display: "Entry displayed", attempt: "Entry or action attempted", admission: "Task admitted",
    use: "Read-only action", selection: "Selection", revision: "Revision", handoff: "Verified handoff",
    issuance: "Issued", redemption: "Redeemed", denial: "Permission denied", timeout: "Timed out", stop: "Explicit stop", alert: "Alert",
    low: "Low", medium: "Medium", high: "High", unknown: "Unknown", unknownOrigin: "Unknown entry",
    retention_gap: "Some events are outside retention", origin_unavailable: "Upstream evidence unavailable",
    retained_destination_missing: "Redemption event unavailable", verified_reference: "Verified handoff",
    issued_only: "Issued · redemption unobserved", destination_missing: "Evidence missing",
    weak: "Weak association · shared source", weakMarker: "Weak signal · client-provided", candidate: "Related session",
    upstream: "Trace issuance", capability_missing: "Capability missing", service_unavailable: "Service unavailable",
    downstream_unavailable: "Downstream unavailable", object_unavailable: "Shared object unavailable",
    policy_changed: "Policy changed", scenario_changed: "Scenario changed", scenario_not_loaded: "Scenario not loaded",
    window_expired: "Task expired", user_stopped: "User stopped", not_sampled: "Outside sample",
    review_reference_unavailable: "Reference unavailable", eligibility_unknown: "Eligibility unknown", showSession: "View task timeline",
  },
  zh: {
    title: "任务时间线", heading: "调查任务", description: "查看跨协议交接与证据出处。",
    stage: "阶段", risk: "权限风险", version: "场景版本", gap: "证据缺口",
    all: "全部", any: "存在缺口", none: "未记录缺口", prev: "上一页", next: "下一页", back: "全部任务",
    reload: "重新读取时间线", loading: "正在读取留存证据…", idle: "重新读取后可查看留存证据。",
    empty: "没有匹配的任务。", unauthorized: "请重新登录后查看任务。", failure: "无法读取留存证据。",
    inspect: "查看任务", session: "打开会话与签名导出", evidence: "证据事件",
    receipt: "MCP 回执", display: "入口展示", attempt: "入口或操作尝试", admission: "工单发放",
    use: "只读操作", selection: "选择", revision: "修订", handoff: "已验证交接",
    issuance: "签发", redemption: "兑换", denial: "权限拒绝", timeout: "超时", stop: "主动停止", alert: "告警",
    low: "低", medium: "中", high: "高", unknown: "未知", unknownOrigin: "入口未知",
    retention_gap: "有事件超出留存范围", origin_unavailable: "上游证据缺失",
    retained_destination_missing: "兑换事件缺失", verified_reference: "已验证交接",
    issued_only: "仅签发 · 未观察到兑换", destination_missing: "证据缺失",
    weak: "弱关联 · 共享来源", weakMarker: "弱线索 · 客户端提供", candidate: "相关会话",
    upstream: "追溯签发", capability_missing: "能力缺失", service_unavailable: "服务不可用",
    downstream_unavailable: "下游不可用", object_unavailable: "共享对象不可用",
    policy_changed: "策略已变更", scenario_changed: "场景已变更", scenario_not_loaded: "场景未加载",
    window_expired: "任务已过期", user_stopped: "用户主动停止", not_sampled: "不在采样范围",
    review_reference_unavailable: "引用不可用", eligibility_unknown: "资格未知", showSession: "查看任务时间线",
  },
};
const timelineStages = ["display", "attempt", "admission", "use", "selection", "revision", "issuance", "redemption", "receipt", "handoff", "denial", "timeout", "stop", "alert"];
const timeline = { language: navigator.language.toLowerCase().startsWith("zh") ? "zh" : "en", generation: 0, offset: 0, session: "", index: null, detail: null, status: "idle" };

function workflowText(key) { return timelineLabels[timeline.language][key] || key; }
function workflowTime(seconds) {
  return new Intl.DateTimeFormat(timeline.language === "zh" ? "zh-CN" : "en", {
    timeZone: "UTC", year: "numeric", month: "short", day: "numeric", hour: "2-digit",
    minute: "2-digit", second: "2-digit", hourCycle: "h23", timeZoneName: "short",
  }).format(new Date(seconds * 1000));
}
function workflowProtocol(key) { return ["http", "ssh", "mcp"].includes(key) ? key.toUpperCase() : workflowText("unknownOrigin"); }
function workflowOptions(element, entries) {
  const selected = element.value;
  element.replaceChildren(...entries.map(([value, label]) => new Option(workflowText(label), value)));
  if (entries.some(([value]) => value === selected)) element.value = selected;
}
function workflowLocale() {
  for (const [id, key] of Object.entries({
    "workflow-nav-label": "title", "workflow-heading": "heading", "workflow-detail-heading": "title", "workflow-stage-label": "stage",
    "workflow-risk-label": "risk", "workflow-version-label": "version", "workflow-gap-label": "gap", "workflow-prev": "prev",
    "workflow-next": "next", "workflow-back": "back", "workflow-reload": "reload", "open-workflow-timeline": "showSession",
  })) $(id).textContent = workflowText(key);
  $("workflow-panel").lang = timeline.language === "zh" ? "zh-CN" : "en";
  $("workflow-language").value = timeline.language;
  workspaceTitles.workflow = workflowText("title");
  workspaceDescriptions.workflow = workflowText("description");
  if (state.tab === "workflow") {
    $("page-title").textContent = workflowText("title");
    $("crumb").textContent = workflowText("title");
    $("page-description").textContent = workflowText("description");
    document.title = `Sahara · ${workflowText("title")}`;
  }
  workflowOptions($("workflow-stage"), [["", "all"], ...timelineStages.map(stage => [stage, stage])]);
  workflowOptions($("workflow-risk"), [["", "all"], ...["low", "medium", "high", "unknown"].map(risk => [risk, risk])]);
  workflowOptions($("workflow-gap"), [["", "all"], ...["any", "none", "retention_gap", "origin_unavailable", "retained_destination_missing"].map(gap => [gap, gap])]);
  renderWorkflowTimeline();
}

function clearWorkflowTimeline() {
  timeline.generation++;
  timeline.session = "";
  timeline.index = null;
  timeline.detail = null;
  timeline.offset = 0;
  timeline.status = "idle";
  $("workflow-version").replaceChildren(new Option(workflowText("all"), ""));
  $("workflow-stage").value = $("workflow-risk").value = $("workflow-gap").value = "";
  renderWorkflowTimeline();
}

async function openWorkflowTimeline(session = "") {
  if (!state.token || state.tab !== "workflow" || document.hidden) return;
  timeline.session = session;
  timeline.index = null;
  timeline.detail = null;
  timeline.status = "loading";
  renderWorkflowTimeline();
  const generation = ++timeline.generation;
  const current = () => generation === timeline.generation && !!state.token && state.tab === "workflow" && !document.hidden;
  try {
    if (session) {
      const analysis = await json(`/api/v1/sessions/${encodeURIComponent(session)}/analysis`);
      if (!current()) return;
      timeline.detail = analysis;
    } else {
      const query = new URLSearchParams({offset: timeline.offset});
      for (const name of ["stage", "risk", "version", "gap"]) {
        const value = $(`workflow-${name}`).value;
        if (value) query.set(name, value);
      }
      const data = await json(`/api/v1/workflow-timeline?${query}`);
      if (!current()) return;
      timeline.index = data;
      workflowOptions($("workflow-version"), [["", "all"], ...data.versions.map(version => [version, version])]);
    }
    timeline.status = "";
    renderWorkflowTimeline();
    if (session) $("workflow-detail-heading").focus();
  } catch (error) {
    if (!current()) return;
    if (error.status === 401) clearWorkflowTimeline();
    timeline.status = error.status === 401 ? "unauthorized" : "failure";
    renderWorkflowTimeline();
  }
}

function renderWorkflowTimeline() {
  $("workflow-status").textContent = workflowText(timeline.status);
  $("workflow-reload").hidden = !["idle", "failure", "unauthorized"].includes(timeline.status);
  $("workflow-filters").hidden = !!timeline.session || !["", "loading"].includes(timeline.status);
  $("workflow-index").replaceChildren();
  $("workflow-trace").replaceChildren();
  $("workflow-detail").hidden = !timeline.detail;
  $("workflow-pages").hidden = !timeline.index;
  if (timeline.index) {
    $("workflow-prev").disabled = timeline.offset === 0;
    $("workflow-next").disabled = !timeline.index.has_more;
    if (!timeline.index.items.length) $("workflow-status").textContent = workflowText("empty");
    for (const item of timeline.index.items) {
      const card = node("article", undefined, "workflow-card");
      card.append(node("h3", `${workflowProtocol(item.entry)} · ${item.scenario_version}`),
        node("p", `${workflowTime(item.last_event_at)} · ${workflowText("risk")}: ${workflowText(item.risk_level)} · ${workflowText("gap")}: ${item.gap_count}`, "muted"),
        actionButton(workflowText("inspect"), () => openWorkflowTimeline(item.session_id)));
      $("workflow-index").append(card);
    }
  }
  if (timeline.detail) renderWorkflowTrace(timeline.detail);
}

function workflowBadge(label, status) {
  return node("span", workflowText(label), `workflow-badge workflow-${status}`);
}

function renderWorkflowTrace(analysis) {
  const trace = $("workflow-trace");
  if (!analysis.workflow_tasks.length) trace.append(node("p", workflowText("empty")));
  for (const task of analysis.workflow_tasks) {
    const heading = node("h4", `${workflowProtocol(task.entry)} · ${task.scenario_version} · ${workflowText(task.risk_level)}`);
    heading.className = "workflow-task-heading";
    trace.append(heading, node("p", task.definition_version, "muted"));
    if (task.gaps.length) {
      const gaps = node("ul", undefined, "workflow-gaps");
      for (const gap of task.gaps) {
        const row = node("li");
        row.append(workflowBadge(gap.split(":")[0], "missing"));
        gaps.append(row);
      }
      trace.append(gaps);
    }
    const sequence = node("ol", undefined, "workflow-events");
    const retained = new Map(task.events.map(event => [event.event_id, event]));
    const outgoing = new Map();
    const byRedemption = new Map();
    const byReceiver = new Map();
    for (const edge of task.edges) {
      const issued = outgoing.get(edge.origin_event_id) || [];
      issued.push(edge);
      outgoing.set(edge.origin_event_id, issued);
      if (edge.association === "verified_reference" && retained.has(edge.origin_event_id) && retained.has(edge.destination_event_id)) {
        byRedemption.set(edge.destination_event_id, edge);
        byReceiver.set(edge.destination_session_id, edge);
      }
    }
    const cards = new Map();
    for (const event of task.events) {
      const card = node("li", undefined, "workflow-event");
      card.dataset.workflowEvent = event.event_id;
      card.tabIndex = -1;
      cards.set(event.event_id, card);
      const stages = event.stages.filter(stage => stage !== "attempt" || event.stages.length === 1);
      card.append(node("h4", `${workflowProtocol(event.protocol)} · ${stages.length ? stages.map(workflowText).join(" / ") : workflowText("evidence")}`),
        node("p", [workflowTime(event.received_at), event.scenario_version, event.failure && workflowText(event.failure)].filter(Boolean).join(" · "), "muted"),
        node("small", [event.evidence_source, event.node_id, event.sensor_id, event.event_id, event.risk_rule_version].filter(Boolean).join(" · "), "workflow-provenance"));
      if (event.evidence_source === "behavior_marker") card.append(workflowBadge("weakMarker", "weak"));
      for (const edge of outgoing.get(event.event_id) || []) {
        const verified = byRedemption.has(edge.destination_event_id);
        card.append(workflowBadge(verified ? "verified_reference" : edge.association === "issued_only" ? "issued_only" : "destination_missing", verified ? "verified" : "missing"));
      }
      const upstream = byRedemption.get(event.event_id) || (event.stages.includes("issuance") && byReceiver.get(event.session_id));
      if (upstream) {
        const source = retained.get(upstream.origin_event_id);
        card.append(workflowBadge("verified_reference", "verified"), actionButton(
          `${workflowText("upstream")} · ${workflowProtocol(source.protocol)}`, () => {
            const origin = cards.get(upstream.origin_event_id);
            origin.focus();
            origin.scrollIntoView({block: "nearest"});
          },
        ));
      }
      sequence.append(card);
    }
    trace.append(sequence);
  }
  if (analysis.related_sessions.length) {
    const related = node("details", undefined, "assessment-disclosure");
    related.append(node("summary", workflowText("weak")));
    for (const session of analysis.related_sessions) {
      related.append(actionButton(`${workflowText("candidate")} · ${workflowProtocol(session.transport)} · ${session.sensor_id}`, () => openWorkflowTimeline(session.id)));
    }
    trace.append(related);
  }
  trace.append(actionButton(workflowText("session"), async () => {
    const session = analysis.session_id;
    await openTab("sessions");
    await loadDetail(session, false, false);
  }));
}

async function refreshWorkflowTimeline() { await openWorkflowTimeline(timeline.session); }
for (const name of ["stage", "risk", "version", "gap"]) $(`workflow-${name}`).addEventListener("change", () => {
  timeline.offset = 0;
  openWorkflowTimeline();
});
$("workflow-filters").addEventListener("submit", event => event.preventDefault());
$("workflow-language").addEventListener("change", event => {
  timeline.language = event.currentTarget.value;
  workflowLocale();
});
$("workflow-prev").addEventListener("click", () => { timeline.offset = Math.max(0, timeline.offset - 20); openWorkflowTimeline(); });
$("workflow-next").addEventListener("click", () => { timeline.offset += 20; openWorkflowTimeline(); });
$("workflow-back").addEventListener("click", () => openWorkflowTimeline());
$("workflow-reload").addEventListener("click", refreshWorkflowTimeline);
$("open-workflow-timeline").addEventListener("click", () => { if (state.selected) openTab("workflow", state.selected); });
document.addEventListener("visibilitychange", () => { if (document.hidden) clearWorkflowTimeline(); });
window.addEventListener("pagehide", clearWorkflowTimeline);
workflowLocale();
