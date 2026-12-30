"use strict";
workspaceTitles.aidecoy = "诱饵命中";
workspaceDescriptions.aidecoy = "投放凭据被用于认证或调用。命中可取证，不表示攻击者身份。";
const aiPanel = node("section", undefined, "tab-panel");
aiPanel.id = "aidecoy-panel";
aiPanel.hidden = true;
const aiCard = node("section", undefined, "panel");
aiCard.append(node("h2", "诱饵命中"));
const aiStatus = node("p", "等待读取部署状态。", "muted");
const aiWarnings = node("div", undefined, "compact-list");
aiWarnings.setAttribute("role", "status");
const aiScenario = node("div", undefined, "compact-list");
const aiReload = actionButton("刷新记录", () => loadAIDecoy().catch(e => notify(e.message, true)));
const aiRows = node("tbody");
const aiTable = node("table"), aiHead = node("thead"), aiHeadRow = node("tr");
for (const title of ["时间", "投放 / 凭据", "动作 / 结果", "消息 / 工具定义 / 调用声明", "证据"]) aiHeadRow.append(node("th", title));
aiHead.append(aiHeadRow); aiTable.append(aiHead, aiRows);
const aiScroll = node("div", undefined, "table-scroll"); aiScroll.append(aiTable);
aiScroll.tabIndex = 0; aiScroll.setAttribute('role', 'region'); aiScroll.setAttribute('aria-label', '蜜饵命中记录，可横向滚动');
const aiEvidence = node("pre", undefined, "evidence-content"); aiEvidence.hidden = true;
const aiAdvice=node("div",undefined,"agent-advice");
aiCard.append(aiStatus, aiWarnings, aiAdvice, aiScenario, aiReload, aiScroll, aiEvidence);
aiCard.append(node("p", "仅表示服务端收到投放凭据或推理请求。请求内容由客户端提交；响应为合成内容，不代表真实上游推理。", "muted"));
aiPanel.append(aiCard);
document.querySelector("#main-content > footer").before(aiPanel);
let aiGeneration = 0;
function clearAIDecoyEvidence() {
  aiGeneration++;
  aiEvidence.textContent = "";
  aiEvidence.hidden = true;
}
async function loadAIDecoy() {
  clearAIDecoy();
  const generation = aiGeneration, token = state.token;
  const current=()=>generation===aiGeneration && token===state.token && state.tab==="aidecoy" && !document.hidden;
  let data;
  try { data=await json("/api/v1/ai-decoy"); }
  catch(error) {
    if(!current()) return;
    aiStatus.textContent="状态未知。请核对本地账本可读性、完整性和场景配置后刷新。";
    throw error;
  }
  if (!current()) return;
  if (!data.configured) {
    aiStatus.textContent = "尚未配置蜜饵观测来源。";
    aiAdvice.append(node("p","请管理员核对控制端的本地事件账本配置。若要接入授权应用的签名回调，请使用 AI 试验。"));
    return;
  }
  const events=data.items || [];
  const requests=events.filter(e=>e.operation==="inference_requested");
  const mismatch=requests.filter(e=>e.outcome==="model_not_found").length;
  const declared=requests.filter(e=>e.tool_call_count>0).length;
  const checks=events.filter(e=>e.operation==="credential_validated").length;
  aiAdvice.append(node("strong","本页请求摘要"),
    node("p",`凭据校验 ${num(checks)} · 推理请求 ${num(requests.length)} · 模型不存在 ${num(mismatch)} · 含调用声明 ${num(declared)}`),
    node("p", !events.length ? "账本中未读到事件。核对授权记录的时间范围与账本来源，空列表无法确认部署状态。" :
      mismatch ? "请按投放位置核对请求模型与当时的场景版本。模型不存在的请求不能计为推理成功。" :
      declared ? "请核对授权应用同一时间的工具回执。请求中的调用声明无法证明工具已执行。" :
      "请按时间与投放位置核对授权应用日志。仅凭请求无法识别 LLM Agent 或确认推理完成。"));
  const stats = data.stats;
  aiStatus.textContent = `已保留 ${num(stats.events)} 条记录，容量 ${num(stats.capacity)}，剩余 ${num(stats.remaining)}。当前显示最近 ${num(events.length)} 条。`;
  const warningLabels = {
    journal_full: "证据账本已满，新请求无法留证。请先完成经验证的备份与容量处理。",
    journal_capacity_high: "证据账本已使用至少 80%，请安排备份与容量处理。",
    placements_without_active_credentials: "部分投放位置已无可用凭据，相关材料无法完成后续验活。",
    credentials_expiring_soon: "部分凭据将在 7 天内到期，请安排场景更新与路径自测。",
    credential_configuration_unavailable: "未读取到凭据配置，无法判断投放材料是否仍有效。"
  };
  for (const warning of data.warnings || []) if (warningLabels[warning]) aiWarnings.append(node("p", warningLabels[warning]));
  if (data.credentials) {
    const c = data.credentials;
    aiScenario.append(node("p", `配置凭据：可用 ${num(c.active)} / 到期 ${num(c.expired)} / 撤销 ${num(c.revoked)}；无可用凭据的投放位置 ${num(c.uncovered_placements)}。`));
    aiScenario.append(node("p", "以上状态依据配置文件计算；网关生效版本和实际路径仍需端到端自测确认。", "muted"));
    for (const p of c.placements) aiScenario.append(node("p", `${p.placement_id} · 可用 ${num(p.active)} · ${p.next_expiry ? `最近到期 ${new Date(p.next_expiry).toLocaleString("zh-CN")}` : '无可用凭据'}`));
  }
  if (data.scenario) {
    const scene = data.scenario;
    aiScenario.append(node("p", `${scene.project_name} · 版本 ${scene.revision} · ${scene.model_id}`));
    for (const placement of scene.placements) aiScenario.append(node("p", `${placement.role_id} → ${placement.path} · ${placement.id}`));
  }
  for (const event of events) {
    const row = node("tr"), identity = node("td"), operation = node("td"), evidence = node("td");
    identity.append(node("strong", event.placement_id), node("small", event.credential_id));
    operation.append(node("strong", event.operation === "credential_validated" ? "凭据校验" : "推理请求"), node("small", event.request_model || "模型列表"));
    operation.append(node("small", `${event.outcome === 'accepted' ? '已记录' : event.outcome === 'model_not_found' ? '模型不存在' : event.outcome}${event.stream ? ' · 流式请求' : ''}`));
    if (state.operator?.role === "administrator" || (!state.operator && state.requireEvidenceApproval)) evidence.append(node("small", "需证据员申请"));
    else evidence.append(actionButton("核查证据", async () => {
      clearAIDecoyEvidence();
      const requestGeneration = aiGeneration, requestToken = state.token;
      try {
        const detail = await json(`/api/v1/ai-decoy/events/${encodeURIComponent(event.event_id)}/evidence`, {method:"POST",body:"{}"});
        if (requestGeneration !== aiGeneration || requestToken !== state.token || state.tab !== "aidecoy" || document.hidden) return;
        aiEvidence.textContent = JSON.stringify(detail, null, 2); aiEvidence.hidden = false;
      } catch (error) { if (requestGeneration === aiGeneration && requestToken === state.token && state.tab === "aidecoy" && !document.hidden) notify(error.message, true); }
    }));
    row.append(node("td", new Date(event.occurred_at).toLocaleString("zh-CN")), identity, operation, node("td", `${event.message_count} / ${event.tool_count} / ${event.tool_call_count}`), evidence);
    aiRows.append(row);
  }
}
onTask($("refresh"), "click", () => { if (state.tab === "aidecoy") return loadAIDecoy().catch(e => notify(e.message,true)); });
function clearAIDecoy() { clearAIDecoyEvidence(); aiRows.replaceChildren(); aiScenario.replaceChildren(); aiWarnings.replaceChildren(); aiAdvice.replaceChildren(); aiStatus.textContent="等待读取部署状态。"; }
$("logout").addEventListener("click", clearAIDecoy);
document.addEventListener("visibilitychange", () => { if (document.hidden) clearAIDecoyEvidence(); });
window.addEventListener("pagehide", clearAIDecoyEvidence);

// Read the same page snapshot as the existing event table. Queue freshness is
// separately reported by the gateway panel and cannot be inferred from events.
function internalAgentAdvice(events, narrowed) {
  if (!events.length) return narrowed ? "本页无记录。先回到第一页并核对节点与建议筛选，再判断是否缺报。" :
    "尚无资源访问记录。请管理员核对节点采集与隔离队列心跳，未上报或过期时积压未知。";
  const count = reason => events.filter(e=>e.reasons?.includes(reason)).length;
  const missing=count("baseline_missing");
  const outside=events.filter(e=>e.reasons?.some(r=>["action_outside_baseline","resource_outside_baseline","rate_outside_baseline"].includes(r))).length;
  const urgent=events.filter(e=>e.decision==="contain_recommended").length;
  const lines=[];
  if(urgent) lines.push("建议暂停 "+num(urgent)+" · 核对对应行的资源引用和规则原因，由负责人复核用途，系统未执行暂停。");
  if(outside) lines.push("超出基线 "+num(outside)+" · 对照授权的操作、资源和频次，核对事件时的基线版本。");
  if(missing) lines.push("缺少基线 "+num(missing)+" · 核对同一节点和代理引用的授权范围，不能依据已观察行为自动放行。");
  if(!lines.length) lines.push("请逐条核对时间、资源引用和判断原因。收到事件无法证明节点当前在线。");
  return lines.join(" ");
}

function mountInternalAgentAdvice() {
  const panel=$("agents-panel"), page=$("agent-page");
  if(!panel || !page) return;
  const note=node("div",undefined,"agent-advice");
  note.append(node("strong","内部代理 · 本页资源访问，与 LLM Agent 试验分开统计"));
  const summary=node("p");
  note.append(summary);
  panel.querySelector(".agent-overview").append(note);
  let snapshot="";
  const reset=()=>{summary.textContent=snapshot="";};
  const update=()=>{
    if(!state.token || state.tab!=="agents" || panel.hidden) return reset();
    const narrowed=state.agentOffset>0 || $("agent-node-filter").value || $("agent-decision-filter").value;
    const value=internalAgentAdvice(state.agentEvents,narrowed);
    if(snapshot!==value) summary.textContent=snapshot=value;
  };
  // The page marker is replaced on every successful response, even for zero rows.
  new MutationObserver(update).observe(page,{childList:true});
  new MutationObserver(reset).observe(panel,{attributes:true,attributeFilter:["hidden"]});
  for(const id of ["agent-node-filter","agent-decision-filter"]) $(id).addEventListener("change",reset);
  for(const id of ["agent-previous","agent-next"]) $(id).addEventListener("click",reset);
  $("logout").addEventListener("click",reset);
}
mountInternalAgentAdvice();
