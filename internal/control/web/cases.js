"use strict";

const caseLabels = {
  en: {
    open: "Open investigation case", title: "Investigation case", loading: "Reading retained evidence…",
    failure: "Unable to load the case.", close: "Close case", export: "Download signed case",
    exportFailure: "Unable to sign or download the case. Verify the site's signing configuration.",
    scenarioVersion: "Scenario version", asset: "Asset", businessRevision: "Business revision",
    inventoryDigest: "Inventory SHA-256", unavailable: "Unavailable",
    ready: "Case revision", facts: "Retained events", verified: "Verified handoffs", gaps: "Evidence gaps",
    reviews: "Review history", related: "Manually associated evidence", shadow: "Shadow rule",
    associate: "Associate an event", association: "Association", withdraw: "Withdraw association",
    withdrawn: "Withdrawn", shared_infrastructure: "Shared infrastructure", revoke_decoy: "Decoy revoked", event: "Related event ID", reason: "Reason",
    material_overlap: "Shared material", corroborated_sequence: "Corroborated sequence",
    possible_common_context: "Possible common context", independent_activity: "Independent activity",
    conflict: "The case changed. Close and reopen it before reviewing again.",
    retry: "The review was not confirmed. Retry to recover its receipt.",
    matched: "Matched", not_matched: "Did not match", insufficient_evidence: "Insufficient evidence",
    anchor_missing: "Anchor event no longer retained", retained_session_missing: "Session no longer retained",
    sequence_missing: "Event sequence has a retention gap", sealed_excerpt_unavailable: "Original excerpt unavailable",
    handoff_origin_missing: "Handoff origin unavailable", handoff_destination_missing: "Handoff destination unavailable",
    handoff_inconsistent: "Handoff evidence is inconsistent", event_limit: "Event limit reached",
    graph_limit: "Session graph limit reached", review_evidence_unavailable: "Reviewed evidence no longer included",
    permission_decision_missing: "Permission decision unavailable",
  },
  zh: {
    open: "打开调查案件", title: "调查案件", loading: "正在读取留存证据…",
    failure: "无法读取案件。", close: "关闭案件", export: "下载签名案件包",
    exportFailure: "无法签名或下载案件包。请核对站点签名配置。",
    scenarioVersion: "场景版本", asset: "资产", businessRevision: "业务修订",
    inventoryDigest: "清单 SHA-256", unavailable: "未留存",
    ready: "案件修订", facts: "留存事件", verified: "已验证交接", gaps: "证据缺口",
    reviews: "审核记录", related: "人工关联证据", shadow: "影子规则",
    associate: "关联事件", association: "关联", withdraw: "撤回关联",
    withdrawn: "已撤回", shared_infrastructure: "共享基础设施", revoke_decoy: "诱饵已撤销", event: "关联事件 ID", reason: "原因",
    material_overlap: "材料重合", corroborated_sequence: "有印证的事件序列",
    possible_common_context: "可能共享上下文", independent_activity: "独立活动",
    conflict: "案件已更新，请关闭并重新打开后再审核。",
    retry: "审核暂未确认。重试可找回回执。",
    matched: "已命中", not_matched: "未命中", insufficient_evidence: "证据不足",
    anchor_missing: "锚点事件已超出留存范围", retained_session_missing: "会话已超出留存范围",
    sequence_missing: "事件序列存在留存缺口", sealed_excerpt_unavailable: "原始证据摘录不可用",
    handoff_origin_missing: "交接起点不可用", handoff_destination_missing: "交接终点不可用",
    handoff_inconsistent: "交接证据不一致", event_limit: "达到事件上限",
    graph_limit: "达到关联会话上限", review_evidence_unavailable: "审核引用未纳入当前证据",
    permission_decision_missing: "权限判定不可用",
  },
};

const investigationCase = {generation: 0, anchor: "", data: null, status: "", pending: null};
function caseText(key) { return caseLabels[timeline.language][key] || key; }
function validCaseID(id) { return /^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(id); }

function clearCaseWorkspace() {
  investigationCase.generation++;
  investigationCase.anchor = "";
  investigationCase.data = null;
  investigationCase.status = "";
  investigationCase.pending = null;
  investigationCase.inFlight = false;
  renderCaseWorkspace();
}

function caseCurrent(generation, token) {
  return generation === investigationCase.generation && token && token === state.token &&
    state.tab === "workflow" && !document.hidden;
}

async function openInvestigationCase(eventID, existingID = "") {
  if (!state.token || state.tab !== "workflow" || document.hidden || !validCaseID(eventID)) return;
  if (existingID && !validCaseID(existingID)) return;
  clearCaseWorkspace();
  // An existing case can outlive its anchor session. Its evidence-gap
  // report must remain readable without opening a second case.
  if (existingID) $("workflow-detail").hidden = false;
  investigationCase.anchor = eventID;
  investigationCase.status = "loading";
  renderCaseWorkspace();
  const generation = investigationCase.generation;
  const token = state.token;
  $("case-heading").focus();
  try {
    const record = existingID ? {case_id: existingID} :
      await json("/api/v1/cases", {method: "POST", body: JSON.stringify({event_id: eventID})});
    if (!caseCurrent(generation, token)) return;
    const data = await json(`/api/v1/cases/${record.case_id}?findings=1`);
    if (!caseCurrent(generation, token)) return;
    investigationCase.data = data;
    investigationCase.status = "";
  } catch (error) {
    if (!caseCurrent(generation, token)) return;
    if (error.status === 401) { clearCaseWorkspace(); return; }
    investigationCase.status = "failure";
  }
  renderCaseWorkspace();
}

function closeInvestigationCase() {
  const anchor = investigationCase.anchor;
  clearCaseWorkspace();
  if (!timeline.detail) {
    $("workflow-detail").hidden = true;
    $("workflow-back").focus();
    return;
  }
  const event = Array.from($("workflow-trace").querySelectorAll("[data-workflow-event]"))
    .find(item => item.dataset.workflowEvent === anchor);
  (event?.querySelector(".workflow-provenance button") || $("workflow-detail-heading")).focus();
}

function caseGroup(parent, label, items, render) {
  if (!items.length) return;
  const section = node("details", undefined, "workflow-provenance");
  section.append(node("summary", `${caseText(label)} · ${items.length}`));
  const list = node("ul", undefined, "case-reference-list");
  const pages=node("div",undefined,"pagination");
  const size=12;
  const show=offset=>{
    list.replaceChildren();
    for (const item of items.slice(offset,offset+size)) {
      const row = node("li");
      row.append(render(item));
      list.append(row);
    }
    if(items.length<=size)return;
    const turn=target=>{
      show(target);
      section.querySelector("summary").focus();
    };
    const prev=actionButton(timeline.language==="zh"?"上一页":"Previous",()=>turn(offset-size));
    const next=actionButton(timeline.language==="zh"?"下一页":"Next",()=>turn(offset+size));
    prev.disabled=!offset;
    next.disabled=offset+size>=items.length;
    pages.replaceChildren(prev,node("span",(offset+1)+"–"+Math.min(items.length,offset+size)+" / "+items.length),next);
  };
  show(0);
  section.append(list);
  if(items.length>size)section.append(pages);
  parent.append(section);
}

// Read only the redacted fields already retained in the authorized case.
function caseFactRow(fact) {
  const row = node("div");
  const stages = fact.stages.map(workflowText).join(" / ") || workflowText("evidence");
  row.append(node("span", `${workflowProtocol(fact.protocol)} · ${stages} · ${fact.event_id}`));
  const version = fact.scenario_version && fact.scenario_version !== "unknown" ? fact.scenario_version : caseText("unavailable");
  const context = [caseText("scenarioVersion") + " " + version];
  const proof = fact.business;
  if (proof?.asset) context.push(caseText("asset") + " " + proof.asset);
  if (proof?.business_revision) context.push(caseText("businessRevision") + " " + proof.business_revision);
  row.append(node("small", context.join(" · "), "muted"));
  if (proof?.inventory_sha256) {
    const digest = node("small", caseText("inventoryDigest") + " ");
    digest.append(node("code", proof.inventory_sha256));
    row.append(digest);
  }
  if(validCaseID(fact.event_id) && operatorTabAllowed("event-search")){
    const trace=actionButton(timeline.language==="zh"?"核对事件":"Trace event",()=>openTab("event-search",{eventID:fact.event_id}));
    trace.className="text-button";
    row.append(trace);
  }
  return row;
}

function renderCaseWorkspace() {
  const panel = $("case-panel");
  panel.hidden = !investigationCase.anchor;
  const content = $("case-content");
  content.replaceChildren();
  // Logout and pagehide must clear case details even if the timeline
  // module could not be loaded and its locale is unavailable.
  if (panel.hidden) {
    $("case-heading").textContent = "";
    $("case-status").textContent = "";
    return;
  }
  $("case-heading").textContent = caseText("title");
  $("case-status").textContent = caseText(investigationCase.status);
  content.append(actionButton(caseText("close"), closeInvestigationCase));
  const data = investigationCase.data;
  if (!data) return;
  if (!investigationCase.status) $("case-status").textContent = `${caseText("ready")} ${data.case.revision} · ${data.case.case_id}`;
  content.append(actionButton(timeline.language === "zh" ? "查看案件队列" : "View case queue", () => openTab("case-queue")));
  if (siteAdministrator()) content.append(actionButton(caseText("export"), saveCaseBundle),
    actionButton(timeline.language==="zh"?"隔离池记录":"Pool evidence",()=>swarmConsole.caseEvidence(data.case.case_id)));
  if (typeof defense !== "undefined" && operatorTabAllowed("defense")) {
    const id = data.case.case_id, generation = investigationCase.generation;
    const coverage = node("div");
    content.append(actionButton(timeline.language === "zh" ? "防御验证" : "Defense regression", () => defense.fromCase(id, data.facts)),
      actionButton(timeline.language === "zh" ? "证据覆盖" : "Evidence coverage", async () => {
        const result = await json("/api/v1/cases/" + id + "/coverage");
        if (generation !== investigationCase.generation) return;
        if (result.case.revision !== data.case.revision) throw new Error(caseText("conflict"));
        const s = result.stages;
        coverage.replaceChildren(node("p", timeline.language === "zh" ? "仅统计当前案卷留存的事件，无法推算未采集的数量。" : "Retained case events only. Missing observations cannot be inferred."),
          opsReportTable(timeline.language === "zh" ? ["观测","接纳","可查","来源可查","权限判定","已复核"] :
            ["Observed","Accepted","Visible","Linked","Decisions","Reviewed"],
            [[s.observed,s.accepted,s.visible,s.source_linked,s.decisions,s.reviewed]],timeline.language));
      }), coverage);
  }
  if (typeof renderCaseSummary === "function") renderCaseSummary(content, data);
  if (typeof caseSourcesPanel === "function") content.append(caseSourcesPanel(data));
  if (typeof renderCaseGraph === "function") renderCaseGraph(content, data);
  caseGroup(content, "facts", data.facts, caseFactRow);
  caseGroup(content, "verified", data.verified_handoffs, edge => node("span", `${edge.origin_event_id} → ${edge.destination_event_id}`));
  caseGroup(content, "related", data.reviewed_related_facts, caseFactRow);
  caseGroup(content, "gaps", data.gaps, gap => node("span",
    [caseText(gap.code), gap.event_id || gap.session_id].filter(Boolean).join(" · ")));
  caseGroup(content, "shadow", data.shadow_findings, finding => node("span", `${caseText(finding.result)} · ${finding.version}`));
  const withdrawals = new Set(data.reviews.filter(review => review.withdraws).map(review => review.withdraws));
  caseGroup(content, "reviews", data.reviews, review => {
    const line = node("div");
    const label = review.action === "associate" ? "association" : review.action === "withdraw" ? "withdrawn" : review.action;
    line.append(node("span", [caseText(label), review.event_id, caseText(review.reason)].filter(Boolean).join(" · ")));
    if (review.action === "associate" && !withdrawals.has(review.operation_id)) {
      const form = node("form", undefined, "filters");
      const reasonLabel = node("label", caseText("reason"), "filter-label");
      const reason = node("select");
      for (const option of ["insufficient_evidence", "shared_infrastructure", "independent_activity"]) {
        reason.append(new Option(caseText(option), option));
      }
      const button = node("button", caseText("withdraw"));
      form.addEventListener("submit", (event) => {
        event.preventDefault();
        submitCaseReview({action: "withdraw", withdraws: review.operation_id, reason: reason.value}, button);
      });
      reasonLabel.append(reason);
      form.append(reasonLabel, button);
      line.append(form);
    }
    return line;
  });
  const form = node("form", undefined, "filters");
  const eventLabel = node("label", caseText("event"), "filter-label");
  const event = node("input");
  event.required = true;
  event.pattern = "[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}";
  event.maxLength = 36;
  eventLabel.append(event);
  const reasonLabel = node("label", caseText("reason"), "filter-label");
  const reason = node("select");
  for (const option of ["possible_common_context", "material_overlap", "corroborated_sequence"]) {
    reason.append(new Option(caseText(option), option));
  }
  reasonLabel.append(reason);
  const submit = node("button", caseText("associate"));
  form.append(eventLabel, reasonLabel, submit);
  form.addEventListener("submit", (e) => {
    e.preventDefault();
    if (validCaseID(event.value)) submitCaseReview({action: "associate", event_id: event.value, reason: reason.value}, submit);
  });
  content.append(form);
}

async function submitCaseReview(input, button) {
  const data = investigationCase.data;
  if (!data || button.disabled || investigationCase.inFlight) return;
  const generation = investigationCase.generation;
  const token = state.token;
  const fingerprint = JSON.stringify(input);
  if (investigationCase.pending?.fingerprint !== fingerprint) {
    investigationCase.pending = {fingerprint, request: {...input, operation_id: crypto.randomUUID(), expected_revision: data.case.revision}};
  }
  const request = investigationCase.pending.request;
  investigationCase.inFlight = true;
  button.disabled = true;
  try {
    await json(`/api/v1/cases/${data.case.case_id}/reviews`, {method: "POST", body: JSON.stringify(request)});
    if (!caseCurrent(generation, token)) return;
    const updated = await json(`/api/v1/cases/${data.case.case_id}?findings=1`);
    if (!caseCurrent(generation, token)) return;
    investigationCase.data = updated;
    investigationCase.pending = null;
    investigationCase.status = "";
    renderCaseWorkspace();
    $("case-heading").focus();
  } catch (error) {
    if (!caseCurrent(generation, token)) return;
    if (error.status === 401) { clearCaseWorkspace(); return; }
    investigationCase.status = error.status === 409 ? "conflict" : "retry";
    $("case-status").textContent = caseText(investigationCase.status);
  } finally {
    if (caseCurrent(generation, token)) investigationCase.inFlight = false;
    button.disabled = false;
  }
}

async function saveCaseBundle() {
  const id = investigationCase.data?.case.case_id;
  if (!id) return;
  const generation = investigationCase.generation;
  const token = state.token;
  try {
    const response = await api(`/api/v1/cases/${id}/export`, {method: "POST"});
    const bundle = await response.blob();
    if (!caseCurrent(generation, token)) return;
    const link = node("a");
    link.href = URL.createObjectURL(bundle);
    link.download = `sahara-case-${id}.json`;
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 0);
  } catch (error) {
    if (!caseCurrent(generation, token)) return;
    if (error.status === 401) { clearCaseWorkspace(); return; }
    $("case-status").textContent = caseText("exportFailure");
  }
}

document.addEventListener("sahara:clear-case", clearCaseWorkspace);
document.addEventListener("sahara:clear-workflow", clearCaseWorkspace);
document.addEventListener("visibilitychange", () => { if (document.hidden) clearCaseWorkspace(); });
window.addEventListener("pagehide", clearCaseWorkspace);
