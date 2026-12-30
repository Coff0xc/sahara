"use strict";

const timelineLabels = {
  en: {
    replayChanged: "Evidence changed. Reload the task.",
    changed: "The task list has changed. Reload to start at the first page.",
    title: "Task timeline", heading: "Investigation tasks", description: "Follow a task across sessions and check which events support each handoff.",
    guide: "Investigation steps", choose: "Select a task", locate: "Find key steps", review: "Check evidence and sessions", replay: "Replay the task",
    latest: "Latest event", taskSession: "Session", noTasks: "No retained tasks yet.",
    emptyHint: "Check recent sessions for activity. Refresh this list after new task events arrive.",
    filteredHint: "Try a different stage or clear the filters to see all retained tasks.",
    noTrace: "No task events remain for this session. Check the session record or return to the task list.",
    forbidden: "Your account cannot view this evidence. Check your access with an administrator.",
    gone: "This session is unavailable. Return to the list to select another task.",
    browse: "Browse sessions", returnTrace: "Back to previous task", steps: "Filter steps", events: "Events",
    sessions: "Related sessions", verified: "Verified handoffs", unverified: "No verified handoff in the retained evidence.",
    verifiedHint: "Both issuance and redemption are on record. Select a handoff to locate its receiving event.",
    weakHint: "Shared sources and client markers are leads. They cannot establish a handoff or identify an operator.",
    openRecord: "Open session", pickSession: "Session to inspect", clue: "Follow lead", jump: "Go to event",
    marker: "Client marker", failures: "Failures", origin_missing: "Issuance missing", retained_origin_missing: "Issuance event unavailable",
    stage: "Stage", risk: "Permission risk", version: "Scenario version", gap: "Evidence gaps",
    all: "All", any: "Any gap", none: "No recorded gaps", prev: "Previous page", next: "Next page", back: "Back to tasks", clearFilters: "Clear filters", shown: "Tasks on this page", refresh: "Refresh", footer: "Retained evidence only · Times in UTC",
    reload: "Reload timeline", loading: "Loading retained evidence…", idle: "Reload to view retained evidence.",
    empty: "No matching tasks.", unauthorized: "Sign in again to view this task.", failure: "Unable to load retained evidence.",
    inspect: "View timeline", session: "Open session for signed export", evidence: "Evidence event", provenance: "View evidence source",
    receipt: "Receipt", display: "Entry displayed", attempt: "Entry or action attempted", admission: "Task admitted",
    use: "Read-only action", selection: "Selection", revision: "Revision", handoff: "Verified handoff",
    issuance: "Issued", redemption: "Redeemed", denial: "Permission denied", timeout: "Timed out", stop: "Explicit stop", alert: "Alert",
    low: "Low", medium: "Medium", high: "High", unknown: "Unknown", unknownOrigin: "Unknown entry",
    retention_gap: "Some events are outside retention", origin_unavailable: "Upstream evidence unavailable",
    retained_destination_missing: "Redemption event unavailable", verified_reference: "Verified handoff",
    investigation_review_required: "Handoff evidence needs review", investigation_review: "Investigation review required",
    issued_only: "Issued · redemption unobserved", destination_missing: "Evidence missing",
    weak: "Weak association · shared source", weakMarker: "Weak signal · client-provided", candidate: "Related session",
    upstream: "Trace issuance", capability_missing: "Capability missing", service_unavailable: "Service unavailable",
    downstream_unavailable: "Downstream unavailable", object_unavailable: "Shared object unavailable",
    policy_changed: "Policy changed", scenario_changed: "Scenario changed", scenario_not_loaded: "Scenario not loaded",
    window_expired: "Task expired", user_stopped: "User stopped", not_sampled: "Outside sample",
    businessRevision: "Business revision", snapshotAt: "Snapshot at", effectiveAt: "Effective at",
    approved: "Approved", reapproved: "Approved again", withdrawn: "Withdrawn", expired: "Expired",
    inspection_due: "Awaiting inspection", inspection_ready: "Inspection report ready", inspection_missing: "Inspection report missing",
    handoff_open: "Open for review", handoff_blocked: "Handoff on hold", recheck_due: "Recheck due",
    recheck_blocked: "Recheck blocked", handoff_ready: "Ready after recheck", handoff_closed: "Review window closed", handoff_overdue: "Handoff overdue",
    reviewEligible: "Order eligible at observation", reviewIneligible: "Order ineligible at observation",
    reviewDeadline: "Order deadline", reviewCutoff: "Window closes",
    pending: "Pending", unavailable: "Unavailable", backup_snapshot: "Backup snapshot", live: "Live view",
    business_revision_changed: "Business revision changed. List the available records again.",
    business_object_unavailable: "Business object unavailable for preview.",
    business_permission_unavailable: "The current inventory restricts this operation.",
    business_snapshot_unavailable: "The current inventory has no available SSH snapshot.",
    review_permission_unavailable: "The current inventory has no review receipt grant.",
    handoff_revoked: "Handoff revoked", handoff_expired: "Handoff expired",
    handoff_already_redeemed: "Already redeemed", handoff_receipt_reread: "Receipt read again", handoff_malformed: "Invalid reference format",
    review_reference_unavailable: "Reference unavailable", eligibility_unknown: "Eligibility unknown", showSession: "View task timeline",
  },
  zh: {
    replayChanged: "证据已变化，请重新读取任务。",
    changed: "任务清单已变化。请重新读取，从第一页开始查看。",
    title: "任务时间线", heading: "调查任务", description: "沿任务时间线查看各会话，核对交接依据。",
    guide: "调查步骤", choose: "选择任务", locate: "定位关键步骤", review: "核对证据与关联会话", replay: "回放任务",
    latest: "最近事件", taskSession: "会话", noTasks: "暂无留存任务。",
    emptyHint: "可先查看近期会话。收到新的任务事件后，刷新列表即可查看。",
    filteredHint: "换一个阶段，或清除筛选查看全部留存任务。",
    noTrace: "此会话没有留存的任务事件。可查看会话记录，或返回列表选择其他任务。",
    forbidden: "当前账号无权查看这些证据，请联系管理员核对访问权限。",
    gone: "此会话已不可用，请返回列表选择其他任务。",
    browse: "查看会话列表", returnTrace: "返回上个任务", steps: "筛选步骤", events: "事件",
    sessions: "关联会话", verified: "已证实的交接", unverified: "留存证据中没有已证实的交接。",
    verifiedHint: "签发和兑换事件均已留存。选择交接可定位到接收事件。",
    weakHint: "共享来源和客户端标记仅供排查，无法据此确认交接或操作者身份。",
    openRecord: "查看关联会话", pickSession: "选择要查看的会话", clue: "查看线索", jump: "定位事件",
    marker: "客户端标记", failures: "操作失败", origin_missing: "签发事件缺失", retained_origin_missing: "签发事件缺失",
    stage: "阶段", risk: "权限风险", version: "场景版本", gap: "证据缺口",
    all: "全部", any: "存在缺口", none: "未记录缺口", prev: "上一页", next: "下一页", back: "返回任务列表", clearFilters: "清除筛选", shown: "本页任务", refresh: "刷新", footer: "仅显示留存证据 · 时间统一为 UTC",
    reload: "重新读取时间线", loading: "正在读取留存证据…", idle: "重新读取后可查看留存证据。",
    empty: "没有匹配的任务。", unauthorized: "请重新登录后查看任务。", failure: "无法读取留存证据。",
    inspect: "查看时间线", session: "打开会话以导出签名报告", evidence: "证据事件", provenance: "查看证据出处",
    receipt: "回执", display: "入口展示", attempt: "入口或操作尝试", admission: "工单发放",
    use: "只读操作", selection: "选择", revision: "修订", handoff: "已验证交接",
    issuance: "签发", redemption: "兑换", denial: "权限拒绝", timeout: "超时", stop: "主动停止", alert: "告警",
    low: "低", medium: "中", high: "高", unknown: "未知", unknownOrigin: "入口未知",
    retention_gap: "有事件超出留存范围", origin_unavailable: "上游证据缺失",
    retained_destination_missing: "兑换事件缺失", verified_reference: "已验证交接",
    investigation_review_required: "交接依据需复核", investigation_review: "调查待复核",
    issued_only: "仅签发 · 未观察到兑换", destination_missing: "证据缺失",
    weak: "弱关联 · 共享来源", weakMarker: "弱线索 · 客户端提供", candidate: "相关会话",
    upstream: "追溯签发", capability_missing: "能力缺失", service_unavailable: "服务不可用",
    downstream_unavailable: "下游不可用", object_unavailable: "共享对象不可用",
    policy_changed: "策略已变更", scenario_changed: "场景已变更", scenario_not_loaded: "场景未加载",
    window_expired: "任务已过期", user_stopped: "用户主动停止", not_sampled: "不在采样范围",
    businessRevision: "业务修订", snapshotAt: "快照时间", effectiveAt: "生效时间",
    approved: "已批准", reapproved: "重新批准", withdrawn: "已撤回", expired: "已过期",
    inspection_due: "待检修", inspection_ready: "检修报告就绪", inspection_missing: "缺少检修报告",
    handoff_open: "交接窗口开放", handoff_blocked: "交接暂缓", recheck_due: "等待复检",
    recheck_blocked: "复检未通过", handoff_ready: "复检完成", handoff_closed: "复核窗口已关闭", handoff_overdue: "交接逾期",
    reviewEligible: "读取时可复核", reviewIneligible: "读取时不可复核", reviewDeadline: "检修单截止", reviewCutoff: "本次窗口截止",
    pending: "等待发布", unavailable: "不可用", backup_snapshot: "备份快照", live: "实时视图",
    business_revision_changed: "业务修订已变更，请重新列出可用记录。",
    business_object_unavailable: "业务对象无法预览。",
    business_permission_unavailable: "当前资产清单限制了这项操作。",
    business_snapshot_unavailable: "当前资产清单没有可用的 SSH 快照。",
    review_permission_unavailable: "当前资产清单没有评审回执权限。",
    handoff_revoked: "交接已撤销", handoff_expired: "交接已过期",
    handoff_already_redeemed: "引用已兑换", handoff_receipt_reread: "回执已重读", handoff_malformed: "引用格式错误",
    review_reference_unavailable: "引用不可用", eligibility_unknown: "资格未知", showSession: "查看任务时间线",
  },
};
const timelineStages = ["display", "attempt", "admission", "use", "selection", "revision", "issuance", "redemption", "receipt", "handoff", "denial", "timeout", "stop", "alert"];
const timeline = { language: navigator.language.toLowerCase().startsWith("zh") ? "zh" : "en", generation: 0, offset: 0, cursor: "", session: "", index: null, detail: null, status: "idle", trail: [], filters: [] };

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
function workflowLocale(render = true) {
  for (const [id, key] of Object.entries({
    "workflow-nav-label": "title", "workflow-heading": "heading", "workflow-detail-heading": "title", "workflow-stage-label": "stage",
    "workflow-risk-label": "risk", "workflow-version-label": "version", "workflow-gap-label": "gap", "workflow-prev": "prev",
    "workflow-next": "next", "workflow-back": "back", "workflow-reload": "reload", "open-workflow-timeline": "showSession",
    "workflow-clear-filters": "clearFilters",
  })) $(id).textContent = workflowText(key);
  $("workflow-panel").lang = timeline.language === "zh" ? "zh-CN" : "en";
  $("workflow-guide").setAttribute("aria-label", workflowText("guide"));
  $("workflow-guide").replaceChildren(...["choose", "locate", "review", "replay"].map(key => node("li", workflowText(key))));
  $("workflow-language").value = timeline.language;
  workspaceTitles.workflow = workflowText("title");
  workspaceDescriptions.workflow = workflowText("description");
  if (state.tab === "workflow") {
    $("page-title").textContent = workflowText("title");
    $("crumb").textContent = workflowText("title");
    $("page-description").textContent = workflowText("description");
    document.title = `Sahara · ${workflowText("title")}`;
    $("footer-timezone").textContent = workflowText("footer");
    $("refresh").textContent = workflowText("refresh");
    $("export").hidden = true;
    $("last-sync").hidden = true;
  }
  workflowOptions($("workflow-stage"), [["", "all"], ...timelineStages.map(stage => [stage, stage])]);
  workflowOptions($("workflow-risk"), [["", "all"], ...["low", "medium", "high", "unknown"].map(risk => [risk, risk])]);
  workflowOptions($("workflow-gap"), [["", "all"], ...["any", "none", "retention_gap", "origin_unavailable", "retained_destination_missing", "investigation_review_required"].map(gap => [gap, gap])]);
  if (render) {
    renderWorkflowTimeline();
    if (typeof renderCaseWorkspace === "function") renderCaseWorkspace();
  }
}

function clearWorkflowTimeline() {
  timeline.generation++;
  timeline.trail = [];
  timeline.filters = [];
  timeline.session = "";
  timeline.index = null;
  timeline.detail = null;
  timeline.offset = 0;
  timeline.cursor = "";
  timeline.status = "idle";
  $("workflow-version").replaceChildren(new Option(workflowText("all"), ""));
  $("workflow-stage").value = $("workflow-risk").value = $("workflow-gap").value = "";
  renderWorkflowTimeline();
}

async function openWorkflowTimeline(session = "", trail = []) {
  if (!state.token || state.tab !== "workflow" || document.hidden) return;
  document.dispatchEvent(new Event("sahara:clear-case"));
  workflowLocale(false);
  timeline.trail = trail;
  timeline.filters = [];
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
      if (timeline.cursor) query.set("cursor", timeline.cursor);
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
    if (session) {
      const receipt = timeline.detail.workflow_tasks.flatMap(task => task.events).find(event =>
        event.session_id === session && event.stages.includes("receipt"));
      const card = receipt && Array.from($("workflow-trace").querySelectorAll("[data-workflow-event]"))
        .find(item => item.dataset.workflowEvent === receipt.event_id);
      (card || $("workflow-detail-heading")).focus();
      // A result from an abandoned or failed navigation cannot open a case.
      return current() && timeline.session === session;
    }
  } catch (error) {
    if (!current()) return;
    timeline.detail = timeline.index = null;
    if (error.status === 401) clearWorkflowTimeline();
    if (!session && error.status === 409) {
      timeline.cursor = "";
      timeline.offset = 0;
      timeline.status = "changed";
    } else if (error.status === 403) timeline.status = "forbidden";
    else if (session && error.status === 404) timeline.status = "gone";
    else timeline.status = error.status === 401 ? "unauthorized" : "failure";
    renderWorkflowTimeline();
  }
}

function renderWorkflowTimeline() {
  const next = $("workflow-next-action");
  next.replaceChildren();
  $("workflow-guide").hidden = !!timeline.session;
  $("workflow-back").textContent = workflowText(timeline.trail.length ? "returnTrace" : "back");
  if (timeline.trail.length) next.append(actionButton(workflowText("back"), () => returnWorkflowList(timeline.trail[0])));
  $("workflow-status").textContent = workflowText(timeline.status);
  $("workflow-reload").hidden = !["idle", "failure", "unauthorized", "changed", "replayChanged", "forbidden"].includes(timeline.status);
  $("workflow-filters").hidden = !!timeline.session || ["idle", "unauthorized", "forbidden"].includes(timeline.status);
  $("workflow-index").replaceChildren();
  $("workflow-trace").replaceChildren();
  $("workflow-detail").hidden = !timeline.detail;
  $("workflow-heading").hidden = !!timeline.session;
  $("workflow-back").hidden = !timeline.session;
  const activeFilters = ["stage", "risk", "version", "gap"].some(name => $(`workflow-${name}`).value);
  $("workflow-clear-filters").hidden = $("workflow-filters").hidden || !activeFilters;
  $("workflow-pages").hidden = !timeline.index || (!timeline.index.has_more && timeline.offset === 0);
  if (timeline.index) {
    $("workflow-prev").disabled = timeline.offset === 0;
    $("workflow-next").disabled = !timeline.index.has_more;
    const count = timeline.index.items.length;
    $("workflow-status").textContent = count
      ? `${workflowText("shown")} · ${num(count)}` : workflowText(activeFilters ? "empty" : "noTasks");
    if (!count) {
      next.append(node("p", workflowText(activeFilters ? "filteredHint" : "emptyHint")));
      if (!activeFilters) {
        $("workflow-reload").hidden = false;
        if (operatorTabAllowed("sessions")) next.append(actionButton(workflowText("browse"), () => openTab("sessions")));
      }
    }
    for (const item of timeline.index.items) {
      const card = node("article", undefined, "workflow-card");
      card.dataset.workflowSession = item.session_id;
      const heading = `${workflowProtocol(item.entry)} · ${item.scenario_version}`;
      const facts = node("div", undefined, "workflow-card-facts");
      const meta = node("div", undefined, "wf-list-meta");
      meta.append(node("code", item.session_id.slice(0, 8)), node("span", workflowText("latest")), workflowTimestamp(item.last_event_at));
      facts.append(node("h3", heading), meta);
      const badges = node("div", undefined, "workflow-badges");
      badges.append(workflowBadge(`${workflowText("risk")} · ${workflowText(item.risk_level)}`, `risk-${item.risk_level}`));
      if (item.gap_count) {
        badges.append(workflowBadge(`${workflowText("gap")} · ${num(item.gap_count)}`, "missing"));
      }
      const inspect = actionButton(workflowText("inspect"), () => openWorkflowTimeline(item.session_id));
      inspect.setAttribute("aria-label", `${workflowText("inspect")} · ${heading} · ${item.session_id}`);
      card.append(facts, badges, inspect);
      $("workflow-index").append(card);
    }
  }
  next.hidden = !next.childElementCount;
  if (timeline.detail) renderWorkflowTrace(timeline.detail);
  if (typeof workflowReplay !== "undefined") workflowReplay.render(timeline.detail);
}

function workflowTimestamp(seconds) {
  const time = node("time", workflowTime(seconds), "muted");
  time.dateTime = new Date(seconds * 1000).toISOString();
  return time;
}

function workflowBadge(label, status) {
  return node("span", workflowText(label), `workflow-badge workflow-${status}`);
}

function workflowSessions(analysis, sessions, links) {
  const panel = node("aside", undefined, "wf-sessions");
  panel.append(node("h3", workflowText("sessions")));
  if (operatorTabAllowed("sessions")) {
    const picker = node("select");
    picker.setAttribute("aria-label", workflowText("pickSession"));
    for (const [id, protocol] of sessions) {
      picker.add(new Option([protocol, id.slice(0, 8)].filter(Boolean).join(" · "), id));
    }
    picker.value = analysis.session_id;
    const open = actionButton(workflowText(state.operator ? "openRecord" : "session"), async () => {
      const session = picker.value;
      const token = state.token;
      await openTab("sessions");
      if (token === state.token && state.tab === "sessions" && !document.hidden) await loadDetail(session, false, false);
    });
    panel.append(picker, open);
  }
  panel.append(node("h4", workflowText("verified")), node("p", workflowText(links.childElementCount ? "verifiedHint" : "unverified")));
  if (links.childElementCount) panel.append(links);
  const leads = analysis.related_sessions.filter(session => !sessions.has(session.id));
  const clues = node("div", undefined, "wf-clues");
  clues.append(node("h4", workflowText("weak")), node("p", workflowText("weakHint")));
  if (leads.length) {
    const related = node("details");
    related.append(node("summary", `${workflowText("clue")} · ${num(leads.length)}`));
    for (const session of leads) {
      const label = [workflowProtocol(session.transport), session.sensor_id, session.id.slice(0, 8)].filter(Boolean).join(" · ");
      related.append(actionButton(label, () => openWorkflowTimeline(session.id, [...timeline.trail, analysis.session_id])));
    }
    clues.append(related);
  }
  panel.append(clues);
  return panel;
}

function workflowStepFilter(index, task, cards, endpoints) {
  const controls = node("div", undefined, "wf-steps");
  controls.setAttribute("role", "group");
  controls.setAttribute("aria-label", workflowText("steps"));
  const counts = new Map();
  const rows = task.events.map(event => {
    const keys = ["all", ...event.stages];
    if (endpoints.has(event.event_id)) keys.push("handoff");
    if (event.failure) keys.push("failures");
    if (event.evidence_source === "behavior_marker") keys.push("marker");
    for (const key of keys) counts.set(key, (counts.get(key) || 0) + 1);
    return {card: cards.get(event.event_id), keys};
  });
  const buttons = new Map();
  function filter(key) {
    timeline.filters[index] = key;
    for (const [name, button] of buttons) button.setAttribute("aria-pressed", String(name === key));
    for (const row of rows) row.card.hidden = !row.keys.includes(key);
  }
  for (const key of ["all", "handoff", "receipt", "alert", "failures", ...timelineStages, "marker"]) {
    if (!counts.has(key) || buttons.has(key)) continue;
    const button = node("button", `${workflowText(key)} · ${num(counts.get(key))}`);
    button.type = "button";
    button.addEventListener("click", () => filter(key));
    controls.append(button);
    buttons.set(key, button);
  }
  filter(timeline.filters[index] || "all");
  function jump(id) {
    const card = cards.get(id);
    if (card.hidden) filter("all");
    card.focus();
    card.scrollIntoView({block: "nearest"});
  }
  return {controls, jump};
}

function renderWorkflowTrace(analysis) {
  const trace = node("div", undefined, "wf-tasks");
  const sessions = new Map([[analysis.session_id, ""]]);
  const links = node("div", undefined, "wf-links");
  const title = $("workflow-detail-heading");
  title.textContent = workflowText("title");
  if (!analysis.workflow_tasks.some(task => task.events.length)) trace.append(node("p", workflowText("noTrace"), "wf-no-trace"));
  for (const [index, task] of analysis.workflow_tasks.entries()) {
    if (!task.events.length) continue;
    const label = `${workflowProtocol(task.entry)} · ${task.scenario_version}`;
    if (analysis.workflow_tasks.length === 1) title.textContent = label;
    else trace.append(node("h3", `#${index + 1} · ${label}`, "workflow-task-heading"));
    const summary = node("div", undefined, "workflow-badges workflow-task-meta");
    summary.append(node("strong", `${workflowText("events")} · ${num(task.events.length)}`),
      workflowBadge(`${workflowText("risk")} · ${workflowText(task.risk_level)}`, `risk-${task.risk_level}`),
      node("small", task.definition_version));
    trace.append(summary);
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
    const endpoints = new Set();
    for (const edge of task.edges) {
      const issued = outgoing.get(edge.origin_event_id) || [];
      issued.push(edge);
      outgoing.set(edge.origin_event_id, issued);
      if (edge.association === "verified_reference" && edge.origin_session_id && edge.destination_session_id &&
          retained.get(edge.origin_event_id)?.session_id === edge.origin_session_id &&
          retained.get(edge.destination_event_id)?.session_id === edge.destination_session_id) {
        endpoints.add(edge.origin_event_id);
        endpoints.add(edge.destination_event_id);
        byRedemption.set(edge.destination_event_id, edge);
        byReceiver.set(edge.destination_session_id, edge);
      }
    }
    const cards = new Map();
    for (const [number, event] of task.events.entries()) {
      sessions.set(event.session_id, workflowProtocol(event.protocol));
      const card = node("li", undefined, "workflow-event");
      card.dataset.workflowEvent = event.event_id;
      card.tabIndex = -1;
      cards.set(event.event_id, card);
      const stages = event.stages.filter(stage => stage !== "attempt" || event.stages.length === 1);
      const heading = node("h4", `${workflowProtocol(event.protocol)} · ${stages.length ? stages.map(workflowText).join(" / ") : workflowText("evidence")}`);
      heading.prepend(node("span", "#" + (number + 1), "wf-number"));
      const metadata = node("div", undefined, "workflow-event-meta");
      metadata.append(workflowTimestamp(event.received_at), node("code", `${workflowText("taskSession")} · ${event.session_id.slice(0, 8)}`));
      if (event.scenario_version && event.scenario_version !== task.scenario_version) metadata.append(node("small", event.scenario_version));
      if (event.failure) metadata.append(node("small", workflowText(event.failure)));
      if (event.business) {
        const { revision, view } = event.business;
        metadata.append(node("small", `${workflowText("businessRevision")} ${revision} · ${workflowText(view.status)}`));
        if (view.source === "backup_snapshot") {
          metadata.append(node("small", `${workflowText("snapshotAt")} ${workflowTime(Date.parse(view.snapshot_at) / 1000)}`));
        }
        if (view.effective_at) {
          metadata.append(node("small", `${workflowText("effectiveAt")} ${workflowTime(Date.parse(view.effective_at) / 1000)}`));
        }
        // The state comes from the captured snapshot. Eligibility was
        // evaluated at observation, never inferred from the viewer's clock.
        const order = view.record?.maintenance;
        const purchase=view.record?.purchase;
        if(purchase&&purchase.revision===revision){
          const t=(zh,en)=>timeline.language==="zh"?zh:en;
          metadata.append(node("small",[purchase.number,purchase.warehouse,
            t("预算预留 ","Budget reserved ")+purchase.reserved_cny+" / "+purchase.budget_cny+" CNY",
            t("已分配 ","Allocated ")+purchase.allocated_units+" / "+purchase.units,
            t("预计复核结果 ","Expected review ")+t(({ready:"可复核",withdrawn:"已撤回",closed:"已关闭",on_hold:"暂缓"})[purchase.review]||purchase.review,purchase.review)].join(" · ")));
        }
        if (order && typeof view.preview_allowed === "boolean") {
          metadata.append(node("small", workflowText(view.preview_allowed ? "reviewEligible" : "reviewIneligible")));
          const cutoff = Date.parse(order.preview_until);
          const deadline = Date.parse(order.review_deadline);
          if (Number.isFinite(cutoff) && cutoff < deadline)
            metadata.append(node("small", `${workflowText("reviewCutoff")} ${workflowTime(cutoff / 1000)}`));
          if (Number.isFinite(deadline))
            metadata.append(node("small", `${workflowText("reviewDeadline")} ${workflowTime(deadline / 1000)}`));
        }
      }
      card.append(heading, metadata);
      const actions = node("div", undefined, "workflow-event-actions");
      if (event.evidence_source === "behavior_marker") actions.append(workflowBadge("weakMarker", "weak"));
      for (const edge of outgoing.get(event.event_id) || []) {
        const verified = byRedemption.get(edge.destination_event_id) === edge;
        if (edge.revoked_at != null) {
          actions.append(workflowBadge("handoff_revoked", "missing"), workflowTimestamp(edge.revoked_at));
        } else {
          const reason = ["issued_only", "investigation_review", "origin_missing"].includes(edge.association) ? edge.association : "destination_missing";
          actions.append(workflowBadge(verified ? "verified_reference" : reason, verified ? "verified" : "missing"));
        }
      }
      const upstream = byRedemption.get(event.event_id) || (event.stages.includes("issuance") && byReceiver.get(event.session_id));
      if (upstream) {
        const source = retained.get(upstream.origin_event_id);
        if (!outgoing.has(event.event_id)) actions.append(workflowBadge("verified_reference", "verified"));
        actions.append(actionButton(`${workflowText("upstream")} · ${workflowProtocol(source.protocol)}`, () => steps.jump(upstream.origin_event_id)));
        if (byRedemption.has(event.event_id)) {
          const route = `${workflowProtocol(source.protocol)} → ${workflowProtocol(event.protocol)}`;
          const prefix = analysis.workflow_tasks.length > 1 ? `#${index + 1} · ` : "";
          links.append(actionButton(`${prefix}${route} · ${workflowText("jump")} #${number + 1}`, () => steps.jump(event.event_id)));
        }
      }
      if (actions.childElementCount) card.append(actions);
      const provenance = node("details", undefined, "workflow-provenance");
      provenance.append(node("summary", workflowText("provenance")),
        node("small", [event.evidence_source, event.node_id, event.sensor_id, event.session_id, event.event_id, event.scenario_version, event.risk_rule_version].filter(Boolean).join(" · ")));
      if ((siteAdministrator() || state.operator.role === "analyst") && typeof openInvestigationCase === "function" && validCaseID(event.event_id)) {
        provenance.append(actionButton(caseText("open"), () => openInvestigationCase(event.event_id)));
      }
      card.append(provenance);
      sequence.append(card);
    }
    const steps = workflowStepFilter(index, task, cards, endpoints);
    trace.append(steps.controls, sequence);
  }
  $("workflow-trace").append(trace, workflowSessions(analysis, sessions, links));
}

async function refreshWorkflowTimeline() { await openWorkflowTimeline(timeline.session, timeline.trail); }
for (const name of ["stage", "risk", "version", "gap"]) $(`workflow-${name}`).addEventListener("change", () => {
  timeline.offset = 0;
  timeline.cursor = "";
  openWorkflowTimeline();
});
$("workflow-filters").addEventListener("submit", event => event.preventDefault());
$("workflow-language").addEventListener("change", event => {
  timeline.language = event.currentTarget.value;
  workflowLocale();
});
$("workflow-prev").addEventListener("click", () => {
  if (!timeline.index || !timeline.offset) return;
  timeline.cursor = timeline.index.previous_cursor || "";
  timeline.offset = Math.max(0, timeline.offset - 20);
  openWorkflowTimeline();
});
$("workflow-next").addEventListener("click", () => {
  if (!timeline.index?.has_more) return;
  timeline.cursor = timeline.index.next_cursor || "";
  timeline.offset += 20;
  openWorkflowTimeline();
});
async function returnWorkflowList(selected) {
  await openWorkflowTimeline();
  if (!timeline.index) return;
  const card = Array.from($("workflow-index").children).find(item => item.dataset.workflowSession === selected);
  (card?.querySelector("button") || $("workflow-heading")).focus();
}
$("workflow-back").addEventListener("click", () => {
  if (timeline.trail.length) openWorkflowTimeline(timeline.trail.at(-1), timeline.trail.slice(0, -1));
  else returnWorkflowList(timeline.session);
});
$("workflow-clear-filters").addEventListener("click", () => {
  for (const name of ["stage", "risk", "version", "gap"]) $(`workflow-${name}`).value = "";
  timeline.offset = 0;
  timeline.cursor = "";
  $("workflow-stage").focus();
  openWorkflowTimeline();
});
$("workflow-reload").addEventListener("click", refreshWorkflowTimeline);
$("open-workflow-timeline").addEventListener("click", () => { if (state.selected) openTab("workflow", {workflowSession: state.selected}); });
document.addEventListener("sahara:clear-workflow", clearWorkflowTimeline);
document.querySelector('[data-tab="workflow"]').disabled = false;
$("open-workflow-timeline").disabled = false;
document.addEventListener("visibilitychange", () => { if (document.hidden) clearWorkflowTimeline(); });
window.addEventListener("pagehide", clearWorkflowTimeline);
workflowLocale();
