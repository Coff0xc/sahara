"use strict";
const $ = (id) => document.getElementById(id);
const state = { token: "", tab: "overview", policy: null, selected: null, offset: 0, nextSeq: 0, refreshing: false, nodes: [], alertOffset: 0, nodeAction: null, provisioning: null, evidenceSeq: 0, reportSeq: 0, reportThrough: null, recordings: [], replayIndex: 0, replayTimer: null, evidenceGeneration: 0, agentOffset: 0, agentEvents: [], agentBaselines: [], agentEditRef: "", detailRequest: 0, sessionRules: [], sourceIdentities: [], identityRequest: 0, sourceRuleOffset: 0, sourceRuleRequest: 0, sessionListRequest: 0, alertListRequest: 0, scenarioRequest: 0 };
const workspaceTitles = { overview: "总览", sessions: "会话", workflow: "任务时间线", agents: "内部代理", policy: "节点策略", audit: "审计", nodes: "节点", scenarios: "场景部署", alerts: "告警", operations: "诱饵与通知", sources: "忽略来源" };
Object.assign(state, { sshOffset: 0, sshListRequest: 0, sshEvidenceRequest: 0, policyRequest: 0, policyScope: null, policyToken: "", policyLoading: false, policySaving: false, policyMutation: 0, activityRequest: 0, activityOffset: 0 });
workspaceTitles.assistant = "运维助手";
const workspaceDescriptions = {
  assistant: "查询本站数据，核对来源和执行范围。",
  overview: "最近活动、节点状态与诱饵命中。",
  sessions: "按时间查看请求与命令。读取来源地址记入审计。",
  workflow: "查看跨协议交接与证据出处。",
  agents: "本机代理是否触及诱饵或越出基线。",
  policy: "观察、交互验证或暂停。仅作用于蜜罐入口。",
  audit: "策略变更、证据读取与导出。",
  nodes: "探针心跳、待发送队列与接入凭据。",
  scenarios: "场景期望版本、节点自报告和撤销/清理状态。",
  alerts: "需接手或关闭的事项。",
  operations: "诱饵生命周期与外发通知。",
  sources: "已核实来源可从列表隐藏；采集与证据不停。"
};
const labels = { observed: "初次访问", probing: "持续探测", engaged: "深入交互", canary: "跟随诱饵", unknown: "待判断", automation: "自动化", suspected_agent: "待复核", sensitive_path: "敏感路径", sql_probe: "SQL 探测", shell_probe: "命令探测", scanner: "扫描器标识", planted_credential: "投放凭据已使用", semantic_followup: "跟随会话诱饵", challenge_issued: "已投放会话诱饵", observe: "观察", adaptive: "交互验证", paused: "暂停", policy_changed: "策略变更", policy_expired: "策略到期", events_exported: "事件导出", retention_pruned: "到期清理" };
const targets = { root: "/", login: "/admin", config: "配置", robots: "/robots.txt", status: "状态", projects: "项目目录", debug: "诊断", canary: "会话诱饵", unknown: "未识别", ssh_login: "SSH 登录", pwd: "pwd", ls: "ls", cat_config: "读取配置", cat_passwd: "读取账户文件", cd_app: "cd /srv/portal", cd_root: "cd /", id: "id", uname: "uname", whoami: "whoami", help: "help", exit: "exit" };
Object.assign(labels, { suspected_agent: "待复核", canary: "跟随诱饵", adaptive: "交互验证", challenge_issued: "已投放会话诱饵", semantic_followup: "跟随会话诱饵", agent_baseline_saved: "代理基线已保存", agent_action_recorded: "代理动作已记录", agent_evidence_read: "代理证据已读取", decoy_created: "诱饵已创建", decoy_rotated: "诱饵已轮换", decoy_revoked: "诱饵已撤销", decoy_deleted: "诱饵已删除", decoy_hit_classified: "诱饵命中已核查" });
Object.assign(labels, {
  handoff_ssh_offered: "生成 SSH 交接编号",
  handoff_ssh_joined: "兑换 HTTP 交接编号",
  handoff_mcp_offered: "生成 MCP 回执编号",
  handoff_mcp_joined: "兑换 SSH 回执编号",
  handoff_review_complete: "完成 HTTP → SSH → MCP 核验",
  job_offered: "生成工单",
  job_listed: "读取清单",
  job_revised: "触发版本更新",
  job_changed: "优先级反转",
  job_stable: "优先级不变",
  job_miss: "首次阶段选错",
  job_retry: "新版选错",
  job_stale: "沿用旧版本",
  job_matched: "通过新版预览",
  job_denied: "尝试越权提交",
  restore_offered: "已生成工单", restore_selected: "选对快照", restore_mismatch: "预览前有误",
  restore_previewed: "通过只读预览", restore_write_attempt: "越权提交已拒绝"
});
Object.assign(targets, {
  job_open: "领取工单", job_list: "请求清单", job_preview: "请求预览", job_submit: "请求提交",
  restore_tools: "MCP 工具目录", restore_points: "MCP 恢复清单", restore_preview: "MCP 恢复预览", restore_apply: "MCP 提交请求"
});
const fmtTime = (v) => new Date(v * 1000).toLocaleString(document.documentElement.lang, { hour12: false });
const num = (v) => Number(v).toLocaleString(document.documentElement.lang);
function eventAction(item) {
  const signals = item.signals || [];
  if (item.credential_id || signals.includes("planted_credential")) return "使用投放凭据";
  if (item.target === "job_review_receipt") {
    if (signals.includes("handoff_review_complete")) return labels.handoff_review_complete;
    if (signals.includes("handoff_mcp_joined")) return labels.handoff_mcp_joined;
    return "请求 MCP 回执";
  }
  const workflow = signals.find(signal => signal.startsWith("job_") && !["job_changed", "job_stable"].includes(signal));
  if (workflow && labels[workflow]) return labels[workflow];
  if (signals.includes("restore_write_attempt")) return "MCP 越权提交已拒绝";
  if (signals.includes("restore_previewed")) return "MCP 只读预览通过";
  if (signals.includes("restore_mismatch")) return "MCP 预览校验未通过";
  if (signals.includes("scanner")) return "扫描器探测";
  if (signals.includes("sql_probe")) return "SQL 探测";
  if (signals.includes("shell_probe")) return "命令探测";
  return `${item.method || ""} ${targets[item.target] || item.target || ""}`.trim();
}
const consoleText=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
let recentItems=[],recentChoice="";
const displayedProtocol=item=>item.target?.startsWith("restore_")||item.target==="job_review_receipt"?"MCP":(item.transport||"").toUpperCase();
function renderRecent(items) {
  recentItems=items;
  const protocols=[...new Set(items.map(displayedProtocol).filter(Boolean))].sort();
  if(!protocols.includes(recentChoice))recentChoice="";
  const bar=$("recent-filter");
  bar.hidden=protocols.length<2;
  const focused=bar.contains(document.activeElement);
  bar.replaceChildren();
  for(const protocol of ["",...protocols]){
    const count=protocol?items.filter(v=>displayedProtocol(v)===protocol).length:items.length;
    const b=node("button",(protocol||consoleText("全部","All"))+" "+count);
    b.type="button";b.setAttribute("aria-pressed",String(recentChoice===protocol));
    b.onclick=()=>{recentChoice=protocol;renderRecent(recentItems);};
    bar.append(b);
  }
  if(focused)bar.querySelector('[aria-pressed="true"]')?.focus({preventScroll:true});
  if(recentChoice)items=items.filter(item=>displayedProtocol(item)===recentChoice);
  const rows = $("recent-rows");
  if (!rows) return;
  rows.replaceChildren();
  $("recent-empty").hidden = items.length !== 0;
  for (const item of items) {
    const row = node("tr", undefined, "recent-row");
    row.tabIndex = 0;
    const mark = (item.credential_id || (item.signals || []).includes("planted_credential")) ? "诱饵命中" : (labels[item.classification] || "");
    row.append(node("td", fmtTime(item.created)), node("td", item.sensor_id), node("td", displayedProtocol(item)), node("td", eventAction(item)), node("td", mark));
    const lastCell=row.lastElementChild;
    const badge=node("span",mark,"badge"+(item.credential_id||item.classification==="suspected_agent"?" warn":""));
    lastCell.replaceChildren(badge);
    if(typeof agentMarkers!=="undefined"&&agentMarkers.hits(item.signals||[]).length)agentMarkers.render(lastCell,item.signals);
    row.addEventListener("click", () => { openTab("sessions"); loadDetail(item.session_id).catch((error) => notify(error.message, true)); });
    row.addEventListener("keydown", (event) => { if (event.key === "Enter") row.click(); });
    rows.append(row);
  }
}
function node(tag, text, cls) { const el = document.createElement(tag); if (text !== undefined) el.textContent = text; if (cls) el.className = cls; return el; }
function notify(message, error = false) {
  if (message === "") return;
  const notice = $("notice");
  if (!notice.hidden && notice.dataset.message === message && notice.classList.contains("error") === error) return;
  notice.dataset.message = message;
  notice.textContent = message;
  notice.className = error ? "notice error" : "notice success";
  notice.hidden = false;
  showInteraction(notice);
}

async function api(path, options = {}) {
  const requestToken = state.token;
  const controller = new AbortController();
  const view = (!options.method || options.method === "GET" || (options.method === "POST" && path === "/api/v1/event-search")) ? workspaceEntry.read() : null;
  const leave = () => controller.abort();
  const combined = view && typeof AbortSignal.any === "function";
  const signal = combined ? AbortSignal.any([controller.signal,view.signal]) : controller.signal;
  if (view && !combined) view.signal.addEventListener("abort", leave, {once:true});
  // The two bounded maintenance jobs can take up to 24 seconds.
  const maintenance=options.method==="POST"&&["/api/v1/automation/library","/api/v1/automation/learning"].includes(path);
  // Allow the managed model deadline (up to 120s), settlement and receipt.
  const review=options.method==="POST"&&(path==="/api/v1/scenes/generate"||/^\/api\/v1\/sessions\/[^/]+\/review$/.test(path));
  const timeout = setTimeout(() => controller.abort(), review?140000:maintenance?28000:10000);
  try {
    const response = await fetch(path, { ...options, signal, cache: "no-store", headers: { "Authorization": `Bearer ${state.token}`, ...(options.body ? { "Content-Type": "application/json" } : {}), ...options.headers } });
    if (view && !view.current()) throw workspaceEntry.cancelled();
    if (!response.ok) {
      if (response.status === 401) {
        const failure = await response.json();
        if (state.operator && requestToken === state.token) $("logout").click();
        const error = new Error(failure.detail?.code === "access_login_required" ? "外层登录已过期。请刷新页面完成外层验证，再连接控制台。" : "登录信息无效或会话已过期，请重新连接。");
        error.status = 401;
        throw error;
      }
      if (response.status === 403) {
        const detail = (await response.json()).detail;
        const prompt = detail?.code === "evidence_approval_required" && detail.resource && detail.object_id && requestToken === state.token;
        if (prompt) offerEvidenceRequest(detail);
        const error = new Error(prompt ? "请先申请该项证据的临时读取权限。" : detail?.code === "named_evidence_required" ? "站点已启用独立审批，请用证据员账号登录后申请读取。" : "当前身份无权执行此操作。");
        error.status = 403;
        throw error;
      }
      if (response.status === 429) {
        const error = new Error("请求过于频繁，请稍候再试。已保存的配置不会丢失。");
        error.status = 429;
        throw error;
      }
      if (response.status === 409) { const error = await response.json(); const conflict = new Error(error.detail?.code === "evidence_key_history_full" ? "该节点的 8 个历史证据密钥已满；本次轮换未执行，现有证据和密钥保持有效。请先完成证据备份并规划新节点迁移。" : error.detail?.code === "node_capacity_reached" ? "节点名额已满，请轮换已退役节点的凭据以复用该身份。" : error.detail?.code === "source_rule_version_conflict" ? "白名单规则已被其他操作更新，请刷新规则后重试。" : "记录已存在或数据版本已更新。请刷新后重试。"); conflict.status = 409; throw conflict; }
      if (response.status === 503) {
        const code = (await response.json()).detail?.code;
        const error = new Error({
          evidence_integrity_failed: "来源证据未通过完整性或密钥校验，暂时无法读取。请核对节点证据密钥与存储状态。",
          source_rule_capacity_reached: "白名单已达不同来源数量上限，仍可更新已有来源。",
          replica_unavailable: "恢复副本不可用，请检查副本路径、权限和存储。",
        }[code] || "服务暂不可用，请检查控制端磁盘空间与运行状态。");
        error.status = 503;
        throw error;
      }
      if (response.status===422 && path==="/api/v1/scenario-workflow-preview"){
        const issue=await response.json();
        if(issue?.field&&issue.reason)throw new Error(issue.field+" · "+issue.reason);
      }
      const failure = new Error(`请求失败（${response.status}），请检查输入和服务状态。`);
      failure.status = response.status;
      if(response.status===422&&path==="/api/v1/telemetry/aggregate")failure.telemetry=(await response.json()).detail?.diagnosis;
      if(response.status===422&&path==="/api/v1/ai-trials/fact-review")failure.step=(await response.json()).detail?.step;
      throw failure;
    }
    if (requestToken !== state.token) throw new Error("会话已退出，请重新连接。");
    return response;
  } catch (error) {
    if (view && !view.current()) throw workspaceEntry.cancelled();
    if (error.name === "AbortError") throw new Error("连接超时，请检查管理端是否在线。");
    throw error;
  } finally {
    clearTimeout(timeout);
    view?.signal.removeEventListener("abort",leave);
  }
}
async function json(path, options) {
  const token = state.token, view = workspaceEntry.read();
  try {
    const data = await (await api(path, options)).json();
    if (!token || token !== state.token) throw new Error("会话已退出，请重新连接。");
    if (!view.current()) throw workspaceEntry.cancelled();
    return data;
  } catch (error) {
    if (!view.current()) throw workspaceEntry.cancelled();
    throw error;
  }
}
function signOut() { recentChoice="";recentItems=[];sessionPage=[];$("session-preview").replaceChildren();$("session-preview").hidden=true;$("session-query").value="";automationDesk.sessionHits(); automationDesk.leave(); saharaAssistant.clear(); sessionTriage.clear(); swarmConsole.logout(); clearNodeTopology(); if ($("workspace-search-dialog").open) $("workspace-search-dialog").close(); $("detail").hidden = true; $("detail-empty").hidden = false; $("analysis-summary").replaceChildren(); state.token = ""; state.selected = null; state.detailRequest++; state.scenarioRequest++; $("scenario-rows").replaceChildren(); $("scenario-empty").hidden = true; $("scenario-load-state").textContent = ""; state.sessionRules = []; $("source-rule-rows").replaceChildren(); $("workspace").hidden = true; $("login").hidden = false; $("token").value = ""; clearEvidence(); clearProvisioning(); state.nodes = []; state.nodeAction = null; $("node-rows").replaceChildren(); $("alert-rows").replaceChildren(); $("session-rows").replaceChildren(); $("event-list").replaceChildren(); $("audit-rows").replaceChildren(); $("agent-event-rows").replaceChildren(); $("agent-baselines").replaceChildren(); $("agent-event-detail").hidden = true; state.agentEvents = []; state.agentBaselines = []; state.agentEditRef = ""; $("approval-token").value=""; $("connector-secret").value=""; $("decoy-body").value=""; ["decoy-list","connector-list","hit-list","delivery-rows"].forEach(id=>$(id).replaceChildren()); document.dispatchEvent(new Event("sahara:clear-workflow")); }
async function overviewSnapshot() {
  try {
    return await json("/api/v1/overview");
  } catch (error) {
    if (error.status === 503 && state.token) {
      // Reading the policy in the full overview can fail during replica loss.
      // The diagnostic endpoint never needs the protected writer.
      const health = await json("/api/v1/health").catch(() => null);
      if (health?.storage) {
        error.health = health;
        error.message += " " + healthStorageText(health.storage);
      }
    }
    throw error;
  }
}
async function loginOverview() {
  const delays = [400, 800, 1600];
  for (const delay of delays) {
    try {
      return await overviewSnapshot();
    } catch (error) {
      if (error.status !== 429) throw error;
      $("login-error").textContent = "管理端暂时限流，正在重新连接…";
      await new Promise(resolve => setTimeout(resolve, delay));
    }
  }
  return overviewSnapshot();
}
onTask($("login-form"), "submit", async (event) => {
  event.preventDefault();
  if ($("token").disabled) return;
  const button = event.currentTarget.querySelector("button"); button.disabled = true;
  const key = $("token").value.trim(); $("login-error").textContent = "";
  try {
    if (key.startsWith("op1.")) {
      await loginOperator(key);
      return;
    }
    state.token = key;
    const overview = await loginOverview();
    state.requireEvidenceApproval = Boolean(overview.require_evidence_approval);
    applyOperatorView(null);
    $("login-error").textContent = "";
    $("token").value = "";
    $("login").hidden = true;
    $("workspace").hidden = false;
    await openTab("overview", {overview});
  }
  catch (error) { state.token = ""; $("login-error").textContent = error.message; showInteraction($("login-error")); }
  finally { button.disabled = false; }
});
$("logout").addEventListener("click", () => {
  const token = state.operator && state.token;
  signOut();
  resetOperatorView();
  if (token) endOperatorSession(token);
  else location.reload();
});
function openTab(tab, options) {
  return trackTask(null, () => workspaceEntry.open(tab, options));
}
async function renderTab(tab, {workflowSession = "", overview, deliveryStatus = "", deliveryCursors, eventID = "", eventHour = null} = {}) {
  if (!operatorTabAllowed(tab)) return;
  if (tab === "assistant" && state.tab !== tab) saharaAssistant.enter(state.tab);
  if (state.tab === "assistant" && tab !== state.tab) saharaAssistant.leave();
  if (state.tab === "enterprise" && tab !== "enterprise") enterprisePolicy.clear();
  if (state.tab === "automation" && tab !== "automation") automationDesk.leave();
  if (state.tab === "swarm" && tab !== "swarm") swarmConsole.leave();
  if (state.tab === "aidecoy" && tab !== "aidecoy") clearAIDecoyEvidence();
  if (state.tab === "ai-trials" && tab !== "ai-trials") {aiTrials.clear();factReview.clear();}
  if (state.tab === "external-observations" && tab !== "external-observations") externalObservations.clear();
  if (state.tab === "defense" && tab !== "defense") defense.clear();
  if (state.tab === "queue-review" && tab !== "queue-review") queueReview.clear();
  if (state.tab === "case-queue" && tab !== "case-queue") clearCaseQueue();
  if (state.tab === "operations" && tab !== "operations") clearNotificationForm();
  if (state.tab === "event-search" && tab !== "event-search") clearEventSearch();
  if (state.tab === "ops-report" && tab !== "ops-report") clearOpsReport();
  if (state.tab === "scenarios" && tab !== "scenarios") clearScenarioManagement();
  if (state.tab === "nodes" && tab !== "nodes") { clearFleetView(); clearNodeTopology(); }
  if (!Object.hasOwn(workspaceTitles, tab) || (tab === "workflow" && typeof openWorkflowTimeline !== "function")) return;
  if (state.tab === "policy" || tab === "policy") invalidatePolicy();
  if (state.tab === "sessions" && tab !== "sessions") state.activityRequest++;
  if (state.tab === "sessions" && tab !== "sessions") { clearEvidence(); clearSSHConnectionEvidence(); }
  // A shortcut resets the scope before the node list is fetched. Do not
  // leave the previous queue clickable under the new classification.
  if (tab === "sessions" && !sessionBrowse.scope) clearSessionResults();
  if (state.tab === "agents" && tab !== "agents") { clearAgentEvidence(); clearAgentQuarantine(); }
  if (state.tab === "workflow" && tab !== "workflow") {
    document.dispatchEvent(new Event("sahara:clear-workflow"));
    $("refresh").textContent = "刷新";
    $("export").hidden = !siteAdministrator();
    $("last-sync").hidden = false;
    $("footer-timezone").textContent = "仅显示已采集数据；来源匿名关联；时间按浏览器时区显示";
  }
  if (state.tab !== tab) window.scrollTo(0, 0);
  state.tab = tab;
  if (tab === "operations") {
    $("delivery-filter").value = deliveryStatus;
    resetDeliveryPage();
    if (deliveryCursors) deliveryPages.cursors = deliveryCursors.slice();
  }
  document.querySelectorAll(".tab-panel").forEach((el) => { el.hidden = el.id !== `${tab}-panel`; });
  document.querySelectorAll(".nav-button").forEach((el) => { el.classList.toggle("active", el.dataset.tab === tab); if (el.dataset.tab === tab) el.setAttribute("aria-current", "page"); else el.removeAttribute("aria-current"); });
  const title = workspaceTitles[tab];
  $("page-title").textContent = title; $("crumb").textContent = title; $("notice").hidden = true;
  syncWorkspaceNavigation();
  $("page-description").textContent = workspaceDescriptions[tab];
  document.title = `撒哈拉 · ${title}`;
  if (tab === "model-access") return modelAccess.load();
  if (tab === "assistant") return saharaAssistant.open();
  if (tab === "enterprise") return enterprisePolicy.open();
  if (tab === "automation") return automationDesk.open();
  if (tab === "swarm") return swarmConsole.open();
  if (tab === "aidecoy") return loadAIDecoy().catch(error => notify(error.message, true));
  if (tab === "ai-trials") {factReview.open();return aiTrials.load();}
  if (tab === "external-observations") return externalObservations.load();
  if (tab === "defense") return defense.load();
  if (tab === "queue-review") return queueReview.load();
  if (tab === "case-queue") {
    await loadCaseQueue().catch(error => notify(error.message, true));
    return;
  }
  if (tab === "event-search") {
    await loadEventSearch(eventID,eventHour).catch(error => notify(error.message, true));
    return;
  }
  if (tab === "ops-report") {
    await loadOpsReport().catch(error => notify(error.message, true));
    return;
  }
  if (tab === "approvals" || tab === "operators" || tab === "evidence-access") {
    await loadOperatorPage().catch(error => notify(error.message, true));
    return;
  }
  try { if (tab === "workflow") return await openWorkflowTimeline(workflowSession); if (tab === "scenarios") { await loadScenarioAssignments(); return; } if (tab === "sources") { await loadSourceRules(); return; } if (["policy", "sessions", "nodes", "agents", "operations"].includes(tab)) await loadNodes(); if (tab === "operations") {await loadOperations();return;} if (tab === "nodes") return; if (tab === "agents") { await loadAgentWorkspace(); return; } if (tab === "alerts") { await loadAlerts(); return; } if (tab === "policy") await loadPolicy(); else if (tab === "audit") await loadAudit(); else if (tab === "overview" && overview) renderOverview(overview); else await refresh(); }
  catch (error) { notify(error.message, true); }
}
document.querySelectorAll(".nav-button").forEach((el) => el.addEventListener("click", () => openTab(el.dataset.tab)));
document.querySelectorAll(".table-scroll").forEach((el) => { el.tabIndex = 0; el.setAttribute("role", "region"); el.setAttribute("aria-label", "数据列表，可横向滚动查看完整列"); });
$("open-policy").addEventListener("click", () => openTab("policy"));
$("view-alerts").addEventListener("click", () => openTab("alerts"));
$("view-nodes").addEventListener("click", () => openTab("nodes"));
$("health-review").addEventListener("click", () => openTab("queue-review"));
onTask($("health-nodes"), "click", async () => {
  await openTab("nodes");
  if (state.tab === "nodes") $("node-rows").closest(".table-scroll").focus();
});
for (const [id, deliveryStatus] of [["health-dead", "dead_letter"], ["health-retractions", "retraction_failed"]]) {
  onTask($(id), "click", async () => {
    await openTab("operations", { deliveryStatus });
    if (state.tab === "operations") $("delivery-filter").focus();
  });
}
$("review-signals").addEventListener("click", () => openTab("aidecoy"));
$("outer-logout").hidden = location.protocol !== "https:";
let sessionPage=[];
const sessionBrowse = {query:"", cursors:[""], scope:"", pending:false, current:false};
const sessionEvents = {starts:[0], index:0};
document.addEventListener("sahara:clear-workflow", () => {
  if (state.token) return;
  state.sessionListRequest++;
  state.offset = 0;
  Object.assign(sessionBrowse, {query:"", cursors:[""], scope:"", pending:false, current:false});
  $("session-search-back").hidden = true;
});
function showSessionPage(){
  const matches=sessionPage.filter((s,i)=>!$("session-rows").children[i]?.hidden);
  const host=$("session-preview");
  host.hidden=!!state.selected||!matches.length;
  if(host.hidden)return;
  const t=consoleText,head=node("div",undefined,"preview-heading");
  head.append(node("strong",t("本页会话","Sessions on this page")),node("small",matches.length+" / "+sessionPage.length,"mono"));
  const metrics=node("div",undefined,"preview-metrics");
  const tagged=s=>s.learned_count>0||agentMarkers.hits(s.signals||[]).length>0||agentMarkers.behavior(s.signals||[]).length>0;
  const counts=[
    [new Set(matches.map(s=>s.sensor_id)).size,t("探针","Sensors")],
    [matches.reduce((sum,s)=>sum+s.steps,0),t("交互","Interactions")],
    [matches.filter(tagged).length,t("框架或行为链","Markers or chains")]
  ];
  for(const [n,label] of counts){
    const el=node("div");el.append(node("strong",String(n)),node("small",label));metrics.append(el);
  }
  const ranked=[...matches].sort((a,b)=>Number(!!tagged(b))-Number(!!tagged(a))||b.steps-a.steps||b.last_seen-a.last_seen);
  const list=node("div",undefined,"preview-list");
  for(const item of ranked.slice(0,4)){
    const action=node("button");
    action.type="button";
    const who=node("span");
    who.append(node("strong",item.peer_ref.slice(0,12),"mono"),node("small",item.sensor_id));
    const bar=node("span",undefined,"session-volume");
    const meter=node("i");meter.style.setProperty("--share",100*item.steps/Math.max(1,...matches.map(s=>s.steps))+"%");bar.append(meter);
    const count=node("span",item.steps+t(" 次",item.steps===1?" event":" events"));
    action.append(who,bar,count,node("span","→"));
    if(tagged(item))action.classList.add("flagged");
    action.onclick=()=>loadDetail(item.id,false,false).catch(e=>notify(e.message,true));
    list.append(action);
  }
  host.replaceChildren(head,metrics,node("h3",t("优先查看","Review first")),node("p",t("优先展示框架或行为链命中，其余按交互次数排序。打开摘要不会读取来源地址。","Markers and learned sequences come first, followed by interaction volume. Opening a summary keeps source addresses hidden.")),list);
  $("detail-empty").hidden=true;
}
function filterSessionPage(){
  const input=$("session-query").value.toLowerCase().trim();
  const q=input===sessionBrowse.query?"":input;
  let n=0;
  Array.from($("session-rows").children).forEach((tr,i)=>{
    const item=sessionPage[i];
    tr.hidden=!!q&&![item.id,item.peer_ref,item.sensor_id,item.transport,...item.signals||[],tr.textContent].join(" ").toLowerCase().includes(q);
    if(!tr.hidden)n++;
  });
  $("session-query-count").textContent=(q?consoleText("本页预览 ","Page preview "):consoleText("最近活跃优先 · 本页 ","Most recent first · This page "))+
    (q?n+" / ":"")+sessionPage.length;
  $("session-query-empty").hidden=(!q&&!input)||n>0;
  $("session-empty").hidden=!!input||!!sessionPage.length;
  if(!$("session-query-empty").hidden)$("session-query-empty").textContent=q?
    consoleText("本页无匹配，按回车检索全部留存会话。","No matches here. Press Enter to search retained sessions."):
    consoleText("没有符合当前条件的会话。","No sessions match these filters.");
  showSessionPage();
  if(!state.selected&&!n)$("detail-empty").hidden=false;
}
function browseSessionPage(index=0) {
  if (index < 0 || (index && !sessionBrowse.cursors[index])) return;
  state.offset = index * Number($("session-size").value);
  return loadSessions(true).catch(error => notify(error.message,true));
}
$("session-query").oninput=()=>{
  if (!$("session-query").value.trim() && sessionBrowse.query) {
    sessionBrowse.query="";
    browseSessionPage();
  }
  filterSessionPage();
};
$("session-search").onsubmit=event=>{
  event.preventDefault();
  sessionBrowse.query=$("session-query").value.trim().toLowerCase();
  browseSessionPage();
};
$("session-reset").onclick=()=>{
  sessionBrowse.query=$("session-query").value="";
  for (const id of ["node-filter","classification","restore-stage"]) $(id).value="";
  $("source-filter").value="exclude";
  $("source-filter").dispatchEvent(new Event("change"));
};
$("session-query").onkeydown=e=>{
  if(e.key==="ArrowDown"){e.preventDefault();$("session-rows").querySelector("tr:not([hidden]) button")?.focus();}
};
$("session-rows").addEventListener("keydown",e=>{
  if(!["ArrowDown","ArrowUp"].includes(e.key))return;
  e.preventDefault();
  const buttons=[...$("session-rows").querySelectorAll("tr:not([hidden]) button")];
  const i=buttons.indexOf(e.target)+(e.key==="ArrowDown"?1:-1);
  if(i<0)$("session-query").focus();else buttons[i]?.focus();
});
function localizeSessionTools(){
  const q=$("session-query");
  q.placeholder=consoleText("会话 ID、匿名来源、探针、协议或信号代码","Session ID, peer, sensor, protocol or signal code");
  q.setAttribute("aria-label",q.placeholder);
  $("session-submit").textContent=consoleText("跨页检索","Search all");
  $("session-reset").textContent=consoleText("重置","Reset");
  $("session-first").textContent=consoleText("首页","First");
  $("session-size-label").textContent=consoleText("每页","Per page");
  $("session-search-back").textContent=consoleText("返回检索结果","Back to results");
  for(const trace of $("event-list").querySelectorAll(".text-button"))trace.textContent=consoleText("核对事件","Trace event");
  sessionPageLabel();
  document.querySelectorAll(".session-learned").forEach(el=>el.textContent=consoleText("学习链命中","Learned sequence"));
  if(state.tab==="sessions")filterSessionPage();
  if(state.tab==="overview"&&recentItems.length)renderRecent(recentItems);
}
window.addEventListener("sahara:language",localizeSessionTools);
localizeSessionTools();
function sessionPageLabel(){
  const page=1+Math.floor(state.offset/Number($("session-size").value));
  $("page-number").textContent=consoleText("第 "+page+" 页","Page "+page);
}
function clearSessionResults(){
  sessionPage=[];
  $("session-rows").replaceChildren();
  $("session-preview").hidden=$("session-empty").hidden=$("session-query-empty").hidden=true;
  $("session-query-count").textContent="";
  $("session-first").disabled=$("previous-page").disabled=$("next-page").disabled=true;
  sessionPageLabel();
}
async function loadSessions(scroll = false) {
  const limit=Number($("session-size").value);
  const params=new URLSearchParams({limit,restore_stage:$("restore-stage").value,classification:$("classification").value,
    node_id:$("node-filter").value,source_filter:$("source-filter").value,q:sessionBrowse.query});
  const scope=params.toString();
  const changed=sessionBrowse.scope!==scope;
  if(changed) {
    sessionBrowse.scope=scope;
    state.offset=0;
    sessionBrowse.cursors=[""];
  }
  const index=state.offset/limit;
  if(changed || scroll)clearSessionResults();
  if(index)params.set("cursor",sessionBrowse.cursors[index]);
  sessionBrowse.current=false;
  const request = ++state.sessionListRequest;
  sessionBrowse.pending=true;
  const rows=$("session-rows");
  rows.setAttribute("aria-busy","true");
  let data;
  try { data=await json("/api/v1/sessions?"+params); }
  catch(error) {
    if(request!==state.sessionListRequest||state.tab!=="sessions")return;
    clearSessionResults();
    $("session-query-empty").hidden=false;
    $("session-query-empty").textContent=error.message;
    $("session-first").disabled=$("previous-page").disabled=!index;
    throw error;
  } finally {
    if(request===state.sessionListRequest){
      sessionBrowse.pending=false;
      rows.removeAttribute("aria-busy");
    }
  }
  if (request !== state.sessionListRequest || !state.token || state.tab !== "sessions") return;
  sessionBrowse.cursors.length=index+1;
  if(data.next_cursor)sessionBrowse.cursors.push(data.next_cursor);
  if(index&&!data.items.length)return browseSessionPage();
  sessionPage=data.items;
  sessionBrowse.current=true;
  $("session-rows").replaceChildren(); $("session-empty").hidden = data.items.length !== 0;
  for (const session of data.items) {
    const row = node("tr", undefined, `session-row${session.id === state.selected ? " selected" : ""}`);
    row.dataset.sessionId = session.id;
    const origin = node("td"); const button = node("button", session.peer_ref.slice(0, 12)); button.type = "button"; button.setAttribute("aria-label", `查看会话 ${session.peer_ref.slice(0, 12)}`); origin.append(button, node("small", session.sensor_id),node("small",fmtTime(session.last_seen))); if (session.source_suppressed) origin.append(node("small", "白名单来源"));
    button.title=session.id;
    const category = node("td"); category.append(node("span", labels[session.classification], `badge${session.classification === "suspected_agent" ? " warn" : ""}`));
    sessionTriage.mark(category, session);
    if(session.learned_count)category.append(node("small",document.documentElement.lang.startsWith("en")?"Learned sequence":"学习链命中","agent-marker session-learned"));
    const phase = ["job_denied", "handoff_review_complete", "handoff_mcp_joined", "job_matched", "job_revised", "job_listed", "job_offered", "restore_write_attempt", "restore_previewed", "restore_selected", "restore_offered"].find(key => session.signals?.includes(key));
    row.append(origin, node("td", (phase?.startsWith("restore_") || phase === "handoff_review_complete" || phase === "handoff_mcp_joined") ? "MCP" : session.transport.toUpperCase()), node("td", labels[phase || session.state]), node("td", session.steps), category);
    row.addEventListener("click", () => loadDetail(session.id).catch((error) => notify(error.message, true))); $("session-rows").append(row);
  }
  filterSessionPage();
  sessionTriage.watch(data.items);
  $("session-first").disabled=$("previous-page").disabled=!index;
  $("next-page").disabled=!data.next_cursor;
  sessionPageLabel();
  if(changed || scroll)rows.closest(".table-scroll").scrollTop=0;
  if(scroll){
    $("session-search").scrollIntoView({block:"nearest"});
  }
}
// The sensor records this projection before commit. A later admission check
// or concurrent ledger update can still prevent the simulated write.
function renderSimFlowEvent(entry, event) {
  const flow = event.response.simflow;
  const t = consoleText;
  const workspace = ["workspace_create", "workspace_open", "workspace_leave"].includes(flow.action);
  const read = flow.action === "list" || flow.action === "history";
  const business = flow.kind === "business";
  const kind = workspace ? t("模拟工作区", "Simulated workspace")
    : business ? t("模拟行业业务", "Simulated industry workflow")
    : flow.kind === "maintenance" ? t("模拟维护预约", "Simulated maintenance booking")
    : flow.kind === "stock" ? t("模拟库存预留", "Simulated stock reservation") : t("模拟订单", "Simulated order");
  const actions = business ? {
    list: t("查看业务记录", "List records"),
    history: t("查询历史", "View history"),
    create: t("创建业务记录", "Create record"),
    transition: t("变更业务状态", "Change record state"),
    inspect: t("质检", "Inspect"),
    rework: t("返工", "Rework"),
    reinspect: t("复检", "Reinspect"),
    stock: t("入库", "Store goods"),
    ship: t("发货", "Ship goods"),
    allocate: t("分配车辆", "Allocate vehicle"),
    depart: t("发车", "Depart"),
    handover: t("交接", "Hand over"),
    sign: t("签收", "Accept delivery"),
    exception: t("登记异常", "Report exception"),
    resolve: t("处理问题", "Resolve issue"),
    assign: t("分配资源", "Assign resource"),
    checkin: t("入住", "Check in"),
    extend: t("续住", "Extend stay"),
    checkout: t("退房", "Check out"),
    clean: t("清洁客房", "Clean room"),
    cancel: t("取消预订", "Cancel booking"),
    escalate: t("升级工单", "Escalate ticket"),
    followup: t("回访", "Follow up"),
    reopen: t("重开工单", "Reopen ticket")
  } : {
    list: t("查看可用资源和订单", "List resources and orders"),
    create: t("创建草稿", "Create draft"),
    update: t("调整预留量", "Adjust reservation"),
    confirm: t("确认订单", "Confirm order"),
    cancel: t("取消订单", "Cancel order"),
    dispatch: t("全量发运", "Dispatch shipment"),
    receive: t("签收货物", "Receive shipment"),
    return: t("退回在途余量", "Return remaining shipment"),
    settle: t("按实收结算", "Settle received quantity"),
    start: t("开始维护", "Start maintenance"),
    complete: t("维护完工并释放名额", "Complete maintenance and release slots"),
    workspace_create: t("新建空账本", "Create empty ledger"),
    workspace_open: t("续办已有账本", "Open existing ledger"),
    workspace_leave: t("解除本会话绑定", "Detach this session"),
    history: t("查询历史", "View history"),
    invalid: t("无效操作", "Invalid action")
  };
  const action = Object.hasOwn(actions, flow.action) ? actions[flow.action] : t("未知操作", "Unknown action");
  const receipt = flow.receipt_state === "partially_received" ? t("部分签收", "Partially received")
    : flow.receipt_state === "received" ? t("全部签收", "Fully received") : "";
  const errors = {
    rule_conflict: t("不满足业务规则", "Business rule conflict"),
    record_not_found: t("未找到业务记录", "Record not found"),
    record_limit: t("业务记录数已达上限", "Record limit reached"),
    invalid_scope: t("会话无效", "Invalid session"),
    invalid_command: t("参数无效", "Invalid request"),
    order_not_found: t("未找到订单", "Order not found"),
    insufficient_stock: t("可用量不足", "Insufficient availability"),
    insufficient_transit: t("签收量超过在途余量", "Receipt exceeds remaining shipment"),
    revision_conflict: t("版本冲突", "Revision conflict"),
    state_conflict: business ? t("业务状态冲突", "Record state conflict") : t("订单状态冲突", "Order state conflict"),
    request_conflict: t("重复请求的内容不同", "Request ID reused with different input"),
    workspace_disabled: t("未启用工作区续办", "Workspace resumption disabled"),
    workspace_attached: t("本会话已绑定工作区", "Session already attached"),
    workspace_detached: t("本会话未绑定工作区", "Session not attached"),
    workspace_unavailable: t("工作区不可用", "Workspace unavailable"),
    workspace_limit: t("工作区数量已达上限", "Workspace limit reached"),
    session_limit: t("会话数已达上限", "Session limit reached"),
    order_limit: t("订单数已达上限", "Order limit reached"),
    receipt_limit: t("本次操作的可用回执额度不足", "Insufficient receipt capacity for this action")
  };
  const result = flow.status === 200 ? (read ? t("查询成功", "Read successful")
    : flow.replayed ? t("原回执成功", "Original receipt succeeded") : t("预检通过", "Pre-check passed"))
    : Object.hasOwn(errors, flow.code) ? errors[flow.code] : t("操作未通过", "Operation rejected");
  const replay = flow.replayed ? t("重复提交，沿用原回执", "Duplicate submission, original receipt") : "";
  const scope = flow.replayed ? t("原回执仅反映当时结果，未再次执行", "Historical result only. No repeat execution.")
    : read ? t("仅记录本次查询结果", "Read result at query time")
    : t("提交前记录，无法据此确认最终状态", "Recorded before commit. Final state unverified.");
  entry.append(
    node("h3", `${t(`第 ${event.seq} 次`, `Step ${event.seq}`)} · ${kind} · ${action}`),
    node("p", [replay, result, receipt, flow.status].filter(Boolean).join(" · "), flow.status >= 400 ? "badge warn" : "badge"),
    node("p", `${fmtTime(event.created)} · ${flow.entry.toUpperCase()} · ${scope}`, "event-meta")
  );
}
async function loadDetail(id, append = false, readIdentity = true, page = sessionEvents.index + 1) {
  if (!append) {
    window.sessionPath?.clear();
    sessionEvents.starts=[0];
    sessionEvents.index=page=0;
    $("event-list").replaceChildren();
    $("contain-source").disabled = true;
    $("release-source").disabled = true;
    $("session-search-back").hidden=true;
    $("session-preview").hidden=true;
    clearEvidence(); state.sessionRules = []; $("source-rule-status").textContent = "正在检查白名单…";
    $("detail").hidden = true; $("detail-empty").hidden = false;
    $("detail-empty").querySelector("h3").textContent = "正在读取访问记录";
    $("detail-empty").querySelector("p").textContent = "读取完成后再核查来源和处置，避免操作其他会话。";
  }
  const request = ++state.detailRequest;
  state.selected = id;
  let data;
  const after = sessionEvents.starts[page];
  try { data = await json(`/api/v1/sessions/${id}?after=${after}&limit=25`); }
  catch (error) {
    if (request !== state.detailRequest || state.selected !== id || !state.token || state.tab !== "sessions") return;
    if (!append) {
      state.selected = null;
      $("detail-empty").querySelector("h3").textContent = "访问记录读取失败";
      $("detail-empty").querySelector("p").textContent = "请重新选择记录或刷新列表后重试。";
    }
    throw error;
  }
  if (request !== state.detailRequest || state.selected !== id || !state.token || state.tab !== "sessions") return;
  state.nextSeq = data.next_seq;
  sessionEvents.index=page;
  sessionEvents.starts.length=page+1;
  if (data.next_seq>after && data.next_seq<data.steps) sessionEvents.starts.push(data.next_seq);
  sessionTriage.track(id, data.transport);
  if (!append) window.sessionPath?.load(id);
  automationDesk.sessionHits(data.learned);
  $("detail").hidden = false; $("detail-empty").hidden = true;
  document.querySelectorAll(".session-row").forEach((row) => row.classList.toggle("selected", row.dataset.sessionId === id));
  $("detail-id").textContent = `记录编号 ${data.id}`; $("detail-class").textContent = labels[data.classification];
  $("detail-class").className = `badge${data.classification === "suspected_agent" ? " warn" : ""}`;
  $("detail-meta").textContent = `${data.transport.toUpperCase()} · ${num(data.steps)} 次交互`;
  $("detail-signals").replaceChildren(...data.signals.map((signal) => node("span", labels[signal] || signal)));
  $("event-list").replaceChildren();
  for (const event of data.events) {
    const entry = node("article", undefined, "event"); entry.dataset.seq = event.seq;
    let details;
    if (event.target === "simflow" && event.response.simflow) {
      renderSimFlowEvent(entry, event);
    } else {
      const source = { rules: "规则场景响应", fallback: "保底响应", model: "模型辅助响应", llm: "模型辅助响应" }[event.response.source] || event.response.source;
      entry.append(node("h3", `第 ${event.seq} 次 · ${event.method} ${targets[event.target] || event.target}`), node("p", `${fmtTime(event.created)} · ${labels[event.state]} · ${source}`, "event-meta"));
      details = node("details");
      details.append(node("summary", "展开当时返回的内容"));
      details.ontoggle=()=>{
        if(details.open && !details.querySelector("pre"))details.append(node("pre",event.response.body));
      };
    }
    if(validCaseID(event.id) && operatorTabAllowed("event-search")) {
      const trace=actionButton(consoleText("核对事件","Trace event"),()=>openTab("event-search",{eventID:event.id}));
      trace.className="text-button";
      entry.append(trace,node("small",event.id,"mono"));
    }
    if (details) entry.append(details);
    $("event-list").append(entry);
  }
  $("earlier-events").hidden=!page;
  $("more-events").hidden=sessionEvents.starts.length<=page+1;
  $("session-event-range").textContent=data.events.length?
    data.events[0].seq+"–"+data.next_seq+" / "+data.steps:consoleText("本页无留存事件","No retained events on this page");
  if(append)$("session-timeline").focus();
  if (!append) {
    await Promise.all([loadAnalysis(id), readIdentity && !state.operator && !state.requireEvidenceApproval ? readSourceIdentity() : Promise.resolve(), siteAdministrator() ? loadSessionSourceRules() : Promise.resolve()]);
    if (request !== state.detailRequest || state.selected !== id || !state.token || state.tab !== "sessions") return;
    if ($("session-rows").contains(document.activeElement)) $("investigation-title").focus({preventScroll:true});
    if (matchMedia("(max-width: 1230px)").matches) {
      $("investigation-title").focus({preventScroll:true});
      $("investigation-title").scrollIntoView({block:"start"});
    }
  }
}

$("back-to-sessions").onclick = () => {
  const target = $("session-rows").querySelector(".selected button") || $("session-list-heading");
  target.focus({preventScroll:true});
  target.scrollIntoView({block:"center"});
};

const sshStageLabels = { connected: "TCP 已接入", authenticated: "已通过仿真认证", closed: "已关闭" };
const sshReasonLabels = {
  client_closed: "客户端关闭", server_closed: "服务端关闭", handshake_failed: "握手失败", handshake_timeout: "握手超时",
  authentication_failed: "认证未通过", auth_failed: "认证未通过", idle_timeout: "空闲超时", lifetime_timeout: "连接时限已到",
  policy_paused: "策略暂停", source_blocked: "来源被封禁", capacity_rejected: "连接容量已满", connection_error: "连接中断",
  policy_unavailable: "策略暂不可用", unknown: "原因未确定"
};
Object.assign(sshReasonLabels, { paused: "策略暂停", blocked: "来源被封禁", capacity: "连接容量已满", server_shutdown: "服务端关闭", authentication_incomplete: "认证未完成", transport_closed: "传输连接结束", capture_failed: "连接采集失败", user_exit: "用户主动退出" });
Object.assign(labels, { decoy_publication_changed: "诱饵发现设置已更新", ssh_connection_evidence_accessed: "SSH 连接证据已解密" });
function clearSSHConnectionEvidence() {
  state.sshEvidenceRequest++;
  $("ssh-evidence-content").textContent = "";
  $("ssh-evidence").hidden = true;
}
async function loadActivityGroups() {
  if (!state.token || state.tab !== "sessions" || !$("activity-groups").open) return;
  const request = ++state.activityRequest, token = state.token, scope = $("node-filter").value, filter = $("source-filter").value, offset = state.activityOffset;
  const current = () => request === state.activityRequest && token === state.token && scope === $("node-filter").value && filter === $("source-filter").value && offset === state.activityOffset && state.tab === "sessions" && $("activity-groups").open && !document.hidden;
  $("activity-groups").setAttribute("aria-busy", "true");
  $("activity-source-rows").replaceChildren(); $("activity-command-rows").replaceChildren();
  $("activity-source-empty").textContent = "正在读取分组。"; $("activity-source-empty").hidden = false;
  $("activity-command-empty").hidden = true;
  $("activity-previous").disabled = true; $("activity-next").disabled = true;
  try {
    const data = await json(`/api/v1/activity-groups?node_id=${encodeURIComponent(scope)}&source_filter=${filter}&limit=20&offset=${offset}`);
    if (!current()) return;
    for (const item of data.items) {
      const row = node("tr"), origin = node("td"), counts = node("td"), times = node("td"), action = node("td");
      origin.append(node("code", item.source_ref));
      if (item.source_suppressed) origin.append(node("span", "白名单来源", "badge"));
      counts.append(node("span", `${num(item.interactions)} 次交互 / ${num(item.commands)} 条命令`), node("small", `${num(item.distinct_commands)} 种已保存指纹`));
      times.append(node("small", fmtTime(item.first_seen)), node("small", fmtTime(item.last_seen)));
      action.append(item.sample_session_id ? actionButton("调查样本会话", () => loadDetail(item.sample_session_id)) : node("small", "尚无登录会话"));
      row.append(origin, node("td", `${num(item.sessions)} / ${num(item.connections)}`), counts, times, action); $("activity-source-rows").append(row);
    }
    for (const item of data.commands) {
      const row = node("tr"), fingerprint = node("td"), times = node("td"), action = node("td");
      fingerprint.append(node("code", item.source_ref), node("code", item.command_ref));
      times.append(node("small", fmtTime(item.first_seen)), node("small", fmtTime(item.last_seen)));
      action.append(actionButton("调查样本会话", () => loadDetail(item.sample_session_id)));
      row.append(fingerprint, node("td", num(item.count)), times, action); $("activity-command-rows").append(row);
    }
    $("activity-source-empty").textContent = "近 24 小时入库记录中没有符合筛选条件的来源事件。";
    $("activity-source-empty").hidden = data.items.length > 0; $("activity-command-empty").hidden = data.commands.length > 0;
    $("activity-previous").disabled = offset === 0; $("activity-next").disabled = Math.max(data.items.length, data.commands.length) < 20 || offset >= 10000;
    $("activity-page").textContent = `第 ${Math.floor(offset / 20) + 1} 页分组`;
  } catch (error) {
    if (current()) { $("activity-source-empty").textContent = "分组读取失败，请刷新重试。"; throw error; }
  } finally {
    if (request === state.activityRequest) $("activity-groups").setAttribute("aria-busy", "false");
  }
}
$("activity-groups").addEventListener("toggle", () => {
  if (!$("activity-groups").open) { state.activityRequest++; $("activity-groups").setAttribute("aria-busy", "false"); return; }
  loadActivityGroups().catch((error) => notify(error.message, true));
});
onTask($("activity-refresh"), "click", () => loadActivityGroups().catch((error) => notify(error.message, true)));
for (const id of ["node-filter", "source-filter"]) $(id).addEventListener("change", () => {
  state.activityOffset = 0; state.activityRequest++;
  loadActivityGroups().catch((error) => notify(error.message, true));
});
for (const [id, direction] of [["activity-previous", -1], ["activity-next", 1]]) $(id).addEventListener("click", () => {
  state.activityOffset = Math.max(0, Math.min(10000, state.activityOffset + direction * 20));
  loadActivityGroups().catch((error) => notify(error.message, true));
});
async function loadSSHConnections() {
  if (!state.token || state.tab !== "sessions" || !$("ssh-connections").open) return;
  const request = ++state.sshListRequest;
  const data = await json(`/api/v1/ssh-connections?limit=20&offset=${state.sshOffset}&node_id=${encodeURIComponent($("node-filter").value)}&source_filter=${$("source-filter").value}`);
  if (request !== state.sshListRequest || !state.token || state.tab !== "sessions" || !$("ssh-connections").open) return;
  $("ssh-connection-rows").replaceChildren();
  $("ssh-connection-empty").hidden = data.items.length > 0;
  for (const item of data.items) {
    const row = node("tr"), origin = node("td"), progress = node("td"), actions = node("td");
    row.dataset.connectionId = item.id;
    origin.append(node("strong", fmtTime(item.opened_at || item.last_seen)), node("small", item.node_id), node("code", item.peer_ref.slice(0, 12)));
    if (item.source_suppressed) origin.append(node("small", "白名单来源"));
    progress.append(node("span", sshStageLabels[item.stage] || item.stage, "badge"));
    if (item.reason) progress.append(node("small", sshReasonLabels[item.reason] || item.reason));
    if (item.phase_missing) progress.append(node("small", "部分阶段未留存，请核对队列或保留期限"));
    if (item.handshake_complete) progress.append(node("small", item.authenticated ? "握手与仿真认证完成" : "握手完成"));
    if ((!state.operator && !state.requireEvidenceApproval) || state.operator?.role === "evidence") actions.append(actionButton("查看来源与证据", async () => {
      clearSSHConnectionEvidence();
      const generation = state.sshEvidenceRequest;
      const current = () => state.token && state.tab === "sessions" && $("ssh-connections").open && !document.hidden && generation === state.sshEvidenceRequest;
      const evidence = await json(`/api/v1/ssh-connections/${item.id}/evidence`, { method: "POST" });
      if (!current()) return;
      $("ssh-evidence-content").textContent = JSON.stringify(evidence, null, 2);
      $("ssh-evidence").hidden = false;
    }));
    if (item.session_id) actions.append(actionButton("查看登录会话", () => loadDetail(item.session_id)));
    row.append(origin, progress, node("td", `${num(item.auth_attempts)} / ${num(item.commands)}`), node("td", item.closed_at ? `${num(item.duration_ms)} 毫秒` : "连接尚未关闭"), actions);
    $("ssh-connection-rows").append(row);
  }
  $("ssh-previous").disabled = state.sshOffset === 0;
  $("ssh-next").disabled = data.items.length < 20;
  $("ssh-page").textContent = `第 ${Math.floor(state.sshOffset / 20) + 1} 页`;
}
$("ssh-connections").addEventListener("toggle", () => {
  if (!$("ssh-connections").open) { clearSSHConnectionEvidence(); state.sshListRequest++; return; }
  loadSSHConnections().catch((error) => notify(error.message, true));
});
onTask($("ssh-refresh"), "click", () => loadSSHConnections().catch((error) => notify(error.message, true)));
$("ssh-hide-evidence").addEventListener("click", clearSSHConnectionEvidence);
$("logout").addEventListener("click", () => { clearSSHConnectionEvidence(); state.sshListRequest++; state.sshOffset = 0; $("ssh-connection-rows").replaceChildren(); });
for (const id of ["node-filter", "source-filter"]) $(id).addEventListener("change", () => {
  clearSSHConnectionEvidence(); state.sshOffset = 0;
  loadSSHConnections().catch((error) => notify(error.message, true));
});
for (const [id, direction] of [["ssh-previous", -1], ["ssh-next", 1]]) $(id).addEventListener("click", () => {
  clearSSHConnectionEvidence(); state.sshOffset = Math.max(0, state.sshOffset + direction * 20);
  loadSSHConnections().catch((error) => notify(error.message, true));
});

function changeSessionEvents(delta){
  const page=sessionEvents.index+delta;
  if(!state.selected || sessionEvents.starts[page]===undefined)return;
  loadDetail(state.selected,true,false,page).catch(error=>notify(error.message,true));
}
$("earlier-events").onclick=()=>changeSessionEvents(-1);
$("more-events").onclick=()=>changeSessionEvents(1);
$("restore-stage").addEventListener("change", () => { state.offset = 0; loadSessions().catch((error) => notify(error.message, true)); });
$("classification").addEventListener("change", () => { state.offset = 0; loadSessions().catch((error) => notify(error.message, true)); });
$("source-filter").addEventListener("change", () => { state.offset = 0; loadSessions().catch((error) => notify(error.message, true)); });
$("session-size").onchange=$("session-first").onclick=()=>browseSessionPage();
$("previous-page").onclick=()=>browseSessionPage(state.offset/Number($("session-size").value)-1);
$("next-page").onclick=()=>browseSessionPage(state.offset/Number($("session-size").value)+1);
function policyPath(scope = $("policy-node").value) { return scope ? `/api/v1/nodes/${encodeURIComponent(scope)}/policy` : "/api/v1/policy"; }
function updatePolicyControls() {
  const ready = state.token && state.tab === "policy" && state.policy && !state.policyLoading && !state.policySaving && state.policyScope === $("policy-node").value && state.policyToken === state.token;
  $("policy-form").querySelectorAll("input, select, button").forEach((control) => { control.disabled = !ready; });
  $("reset-node-policy").hidden = !$("policy-node").value;
  $("policy-form").setAttribute("aria-busy", String(state.policyLoading || state.policySaving));
}
function invalidatePolicy() {
  state.policyRequest++; state.policy = null; state.policyScope = null; state.policyToken = ""; state.policyLoading = false;
  updatePolicyControls();
}
async function loadPolicy() {
  if (!state.token || state.tab !== "policy") return;
  const request = ++state.policyRequest, scope = $("policy-node").value, token = state.token;
  const current = () => request === state.policyRequest && scope === $("policy-node").value && token === state.token && state.tab === "policy";
  state.policy = null; state.policyLoading = true; updatePolicyControls();
  $("policy-version").textContent = "正在读取"; $("expiry").textContent = "正在读取所选范围的策略。";
  try {
    const policy = await json(policyPath(scope));
    if (!current()) return;
    state.policy = policy; state.policyScope = scope; state.policyToken = token;
    document.querySelector(`input[name=mode][value=${policy.mode}]`).checked = true;
    $("sample-percent").value = policy.sample_percent; $("challenge").checked = policy.challenge_enabled;
    $("narrative-profile").value = policy.narrative_profile || "";
    $("policy-version").textContent = `版本 ${policy.version}`;
    $("expiry").textContent = policy.expires_at ? `当前策略到期：${fmtTime(policy.expires_at)}` : "当前策略未设置到期时间。";
  } catch (error) {
    if (current()) { $("expiry").textContent = "策略读取失败，请刷新后重试。"; throw error; }
  } finally {
    if (current()) { state.policyLoading = false; updatePolicyControls(); }
  }
}
onTask($("policy-form"), "submit", async (event) => {
  event.preventDefault();
  if (!state.policy || state.policyLoading || state.policySaving || state.policyScope !== $("policy-node").value || state.policyToken !== state.token) return;
  const scope = state.policyScope, token = state.token, request = state.policyRequest, mutation = ++state.policyMutation;
  const body = JSON.stringify({ expected_version: state.policy.version, mode: document.querySelector("input[name=mode]:checked").value, challenge_enabled: $("challenge").checked, sample_percent: Number($("sample-percent").value), narrative_profile: $("narrative-profile").value, ttl_seconds: Number($("ttl").value) });
  const current = () => token === state.token && scope === $("policy-node").value && request === state.policyRequest && state.tab === "policy";
  state.policySaving = true; updatePolicyControls();
  try { await json(policyPath(scope), { method: "PUT", body }); if (current()) { await loadPolicy(); if (token === state.token && scope === $("policy-node").value && state.tab === "policy") notify("策略已保存。有效期结束后自动回到观察模式。"); } }
  catch (error) { if (current()) notify(error.message, true); }
  finally { if (mutation === state.policyMutation) { state.policySaving = false; updatePolicyControls(); } }
});
let auditGeneration = 0, auditPages = [0], auditNext = 0, auditApplied = "", auditSnapshot = "";
const auditResults = {success:"成功", failure:"失败", denied:"拒绝", skipped:"跳过", pending:"申请或预留", recorded:"仅记录事实"};
const auditActions = {scene_generated:"生成场景", scene_state:"场景变更", scene_commits_confirmed:"确认业务提交", swarm_reads_recorded:"读取回执", swarm_published:"方案发布", swarm_validation_recorded:"发布验证", model_call:"模型调用", model_call_reserved:"预留模型额度"};
function auditDetails(entry) {
  const details = node("details");
  details.append(node("summary", "查看 #" + entry.id));
  function locate(label, field, value) {
    if (!value) return;
    const button = actionButton(label + " " + value, async () => {
      $("audit-filter").reset();
      $("audit-" + field).value = String(value);
      await loadAudit();
    });
    button.className = "text-button";
    const line = node("div");
    line.append(button);
    details.append(line);
  }
  const note = text => details.append(node("p", text, "muted"));
  if (entry.incomplete) note("部分字段缺失或格式不兼容。");
  if (entry.result === "failure" || entry.result === "skipped") {
    const reason = {capacity:"容量不足", busy:"当前繁忙", circuit_open:"暂时熔断", budget:"额度不足", budget_unavailable:"无法核实额度", daily_limit:"达到当日限额", model_unconfigured:"未配置模型", invalid_config:"配置不符合要求", invalid_input:"输入校验失败", duplicate_request:"重复请求", canceled:"已取消", timeout:"超时", transport:"通信失败", provider_status:"服务返回异常状态", provider_rejected:"服务拒绝请求", response_read:"读取响应失败", invalid_response:"响应校验失败", audit_failed:"审计写入失败", internal_error:"内部错误"}[entry.reason];
    note(reason ? "记录原因 · " + reason : "无可展示的原因代码。");
  }
  if (entry.change) note({preview:"生成预览，尚未发布", refresh:"自动刷新并激活", operator:"人工调整生效配置", generation_failed:"生成未成功，无法据此认定已切换版本"}[entry.change]);
  if (entry.action === "scene_generated") {
    const counts = (title, values) => note(title + (values ? values.join(" / ") : "未记录"));
    counts("生成前一小时已确认的创建 / 变更 / 取消 · ", entry.committed_hour);
    counts("复核通过 / 隔离 / 已纠正 · ", entry.review_hour);
    note("按有记录的业务组汇总。两种口径单列，不能相加。");
  }
  if (entry.nodes != null) note("发布方案节点数 · " + entry.nodes);
  if (entry.added != null) note("本批新增确认记录 · " + entry.added);
  if (entry.action === "swarm_reads_recorded") note(entry.revisions?.length ? "版本按本批新增回执列出，不能据此推断响应已送达。" : "旧回执未记录发布版本。");
  if (entry.result === "pending") note("仅表示申请或预留发生时的状态。请核查后续记录。");
  note("下列定位操作会清除其他条件，按当前记录中的编号重新查询。");
  locate("定位序号", "id", entry.id);
  locate("同一节点", "node_id", entry.node_id);
  locate("同次模型调用", "call_id", entry.call_id);
  locate("场景版本", "scene_version", entry.scene_version);
  locate("依据版本", "scene_version", entry.based_on_version);
  for (const revision of entry.revisions || []) locate("发布版本", "release", revision);
  details.append(node("small","本条摘要"),node("pre",entry.hash),node("small","前一条摘要"),node("pre",entry.previous));
  return details;
}
function auditCell(text, field, value) {
  const cell = node("td");
  if (!value) { cell.textContent = text; return cell; }
  const button = actionButton(text, async () => { $(field).value = value; await loadAudit(); });
  button.className = "text-button";
  cell.append(button);
  return cell;
}
async function loadAudit(pages) {
  const generation = ++auditGeneration;
  const token = state.token;
  const query = new URLSearchParams({limit:"50", view:"review"});
  for (const field of ["actor", "action", "node_id", "result", "id", "release", "scene_version", "call_id"]) {
    const value = $("audit-" + field).value.trim();
    if (value) query.set(field, value);
  }
  for (const field of ["from", "until"]) {
    const value = $("audit-" + field).value;
    if (value) query.set(field, String(Math.floor(new Date(value).getTime() / 1000)));
  }
  const applied = query.toString();
  if (!pages || applied !== auditApplied) pages = [0];
  else if (auditSnapshot) query.set("snapshot", auditSnapshot);
  if (pages.at(-1)) query.set("before", String(pages.at(-1)));
  $("audit-prev").disabled = $("audit-next").disabled = true;
  $("audit-state").textContent = "正在核验";
  $("audit-state").className = "badge";
  $("audit-rows").replaceChildren();
  $("audit-head").textContent = $("audit-page").textContent = "";
  let data;
  try { data = await json("/api/v1/audit?" + query); }
  catch (error) {
    if (generation !== auditGeneration || state.token !== token || state.tab !== "audit") return;
    $("audit-state").textContent = "未完成校验";
    if (error.status === 409) throw new Error("原审计检查点已不可用，请重新筛选。");
    if (error.status === 422) throw new Error("请核对操作者前缀、操作代码、时间范围与编号。");
    throw error;
  }
  if (generation !== auditGeneration || state.tab !== "audit" || token !== state.token) return;
  auditSnapshot = data.snapshot || "";
  auditPages = pages; auditNext = data.next_before || 0; auditApplied = applied;
  $("audit-state").textContent = data.valid ? "审计链校验通过" : "审计链校验失败";
  $("audit-state").className = "badge " + (data.valid ? "good" : "warn");
  $("audit-head").textContent = data.valid && data.head_hash ? "#" + data.head_id + " · " + data.head_hash : "无可用检查点";
  if (!data.valid) {
    $("audit-page").textContent = "审计链不完整，已停止展示记录。";
    return;
  }
  const ceiling = auditSnapshot.split(".")[0];
  $("audit-page").textContent = "第 " + pages.length + " 页 · " + data.items.length + " 条" + (ceiling ? " · 固定至 #" + ceiling : "") + (data.head_id > Number(ceiling) ? " · 有新增，请刷新" : "");
  $("audit-prev").disabled = pages.length === 1;
  $("audit-next").disabled = !auditNext;
  $("notice").hidden = true;
  for (const entry of data.items) {
    const row = node("tr"), cell = node("td");
    const actor = auditCell(entry.actor || "未记录操作者", "audit-actor", entry.actor);
    if (entry.actor_role) actor.append(node("small", operatorRoles[entry.actor_role]?.title || entry.actor_role));
    const label = auditActions[entry.action] || labels[entry.action];
    const action = auditCell(label || entry.action || "未分类操作", "audit-action", entry.action);
    if (label) action.append(node("small", entry.action));
    const outcome = auditCell(auditResults[entry.result], "audit-result", entry.result);
    if (["failure","denied"].includes(entry.result)) outcome.className = "warn";
    cell.append(auditDetails(entry));
    row.append(node("td", entry.id), node("td", fmtTime(entry.created)), actor, action, outcome, cell);
    $("audit-rows").append(row);
  }
  if (!data.items.length) {
    const row = node("tr"), cell = node("td", "没有匹配的操作记录。");
    cell.colSpan = 6; row.append(cell); $("audit-rows").append(row);
  }
}
function queryAudit(pages) { loadAudit(pages).catch(error => notify(error.message, true)); }
$("audit-filter").addEventListener("submit", event => { event.preventDefault(); queryAudit(); });
$("audit-reset").addEventListener("click", () => { $("audit-filter").reset(); queryAudit(); });
$("audit-prev").addEventListener("click", () => { if (auditPages.length > 1) queryAudit(auditPages.slice(0,-1)); });
$("audit-next").addEventListener("click", () => { if (auditNext) queryAudit([...auditPages, auditNext]); });
$("logout").addEventListener("click", () => {
  auditGeneration++; auditPages = [0]; auditNext = 0; auditApplied = ""; auditSnapshot = "";
  $("audit-filter").reset(); $("audit-head").textContent = "";
  $("audit-rows").replaceChildren();
  $("audit-page").textContent = $("audit-state").textContent = "";
});
async function refresh() {
  if (!state.token) return;
  // A departing page's aborted read must not block the next view. The
  // navigation signal also changes on logout and permission changes.
  const view = workspaceEntry.read();
  if (state.refreshing === view.signal) return;
  if (state.tab === "enterprise") return enterprisePolicy.open();
  state.refreshing = view.signal;
  try {
    if (state.tab === "model-access") return await modelAccess.load();
    if (state.tab === "ai-trials") return await aiTrials.load();
    if (state.tab === "external-observations") return await externalObservations.load();
    if (state.tab === "defense") return await defense.load();
    if (state.tab === "overview") {
      try {
        const data = await overviewSnapshot();
        if (view.current() && state.tab === "overview") {
          renderOverview(data);
          if ($("notice").dataset.overviewError === $("notice").dataset.message) $("notice").hidden = true;
          delete $("notice").dataset.overviewError;
        }
      } catch (error) {
        if (!view.current() || state.tab !== "overview" || !state.token) return;
        updateReading($("brief-status"), "上次总览 · 同步失败", "warn");
        $("runtime-status").hidden = true;
        renderControlHealth(error.health);
        $("notice").dataset.overviewError = error.message;
        throw error;
      }
    } else if (state.tab === "sessions" && !$("session-rows").contains(document.activeElement)) {
      const pinned = state.offset || sessionBrowse.query || state.selected;
      if (!sessionBrowse.pending && (!pinned || !sessionBrowse.current || $("task-line").hasAttribute("aria-busy"))) await loadSessions();
      if (view.current() && !$("ssh-connections").contains(document.activeElement)) await loadSSHConnections();
      if (view.current() && !$("activity-groups").contains(document.activeElement)) await loadActivityGroups();
    } else if (state.tab === "agents") {
      await loadAgentWorkspace();
    }
  }
  catch (error) { if (view.current()) notify(error.message, true); }
  finally { if (state.refreshing === view.signal) state.refreshing = false; }
}
onTask($("refresh"), "click", async () => { if (state.tab === "automation") return automationDesk.refresh(); if (state.tab === "swarm") return swarmConsole.reload(); if (state.tab === "workflow") await refreshWorkflowTimeline(); else if (state.tab === "scenarios") await loadScenarioAssignments().catch((e)=>notify(e.message,true)); else if (state.tab === "sources") await loadSourceRules().catch((e)=>notify(e.message,true)); else if (state.tab === "operations") await loadOperations().catch((e)=>notify(e.message,true)); else if (state.tab === "nodes") await loadNodes().catch((e) => notify(e.message, true)); else if (state.tab === "alerts") await loadAlerts().catch((e) => notify(e.message, true)); else if (state.tab === "policy") await loadPolicy().catch((e) => notify(e.message, true)); else if (state.tab === "audit") await loadAudit().catch((e) => notify(e.message, true)); else if (state.tab === "agents") await loadAgentWorkspace().catch((e) => notify(e.message, true)); else await refresh(); });
onTask($("export"), "click", async () => {
  const button = $("export"); button.disabled = true;
  try { const response = await api("/api/v1/events/export?limit=10000"); const url = URL.createObjectURL(await response.blob()); const link = node("a"); link.href = url; link.download = "sahara-events.jsonl"; document.body.append(link); link.click(); link.remove(); setTimeout(() => URL.revokeObjectURL(url), 1000); notify("已导出最多 10,000 条最新脱敏事件。"); }
  catch (error) { notify(error.message, true); } finally { button.disabled = false; }
});
// Schedule the next tick after completion. A slow site shouldn't generate a
// second deployment query while the first is waiting for its response.
(() => {
  const rate = $("poll-rate");
  let timer;
  function schedule() {
    clearTimeout(timer);
    const delay = Number(rate.value);
    if (delay && !document.hidden) timer = setTimeout(poll,delay*1000);
  }
  async function poll() {
    try {
      if (!state.token || document.hidden || rate.hidden || !Number(rate.value) ||
          $("task-line").hasAttribute("aria-busy") || document.querySelector("dialog[open]")) return;
      if (state.tab === "scenarios") await loadScenarioAssignments();
      else await refresh();
    } catch (error) { notify(error.message,true); }
    finally { schedule(); }
  }
  function labels() {
    rate.setAttribute("aria-label",consoleText("自动刷新间隔","Auto-refresh interval"));
    for (const o of rate.options) o.textContent = o.value === "0" ?
      consoleText("手动刷新","Manual") : consoleText("每 "+o.value+" 秒","Every "+o.value+"s");
  }
  rate.onchange = schedule;
  document.addEventListener("visibilitychange",schedule);
  window.addEventListener("sahara:language",labels);
  labels();
  schedule();
})();

Object.assign(labels, { node_created: "节点注册", node_rotated: "节点凭据轮换", node_revoked: "节点凭据吊销", node_policy_reset: "节点恢复默认策略", evidence_accessed: "取证数据解密", source_contained: "来源限时封禁", source_released: "来源解除封禁", investigation_exported: "调查包导出", agent_trace: "工具调用格式线索", instruction_override: "提示覆盖语句", alert_changed: "告警状态修改", open: "待调查", acknowledged: "已接手", closed: "已关闭", high: "高", medium: "中" });
Object.assign(labels, { source_identity_accessed: "查看来源地址", source_rule_created: "添加降噪白名单", source_rule_updated: "更新降噪白名单", source_rule_revoked: "撤销降噪白名单" });
labels.node_renamed = "节点更名";
function actionButton(text, callback) {
  const button = node("button", text); button.type = "button";
  onTask(button, "click", async () => { button.disabled = true; try { await callback(); } catch (error) { notify(error.message, true); } finally { button.disabled = false; } });
  return button;
}
function syncNodeSelect(id, defaultText) {
  const select = $(id), previous = select.value;
  select.replaceChildren(new Option(defaultText, ""), ...state.nodes.map((item) => new Option(`${item.label} (${item.id})`, item.id)));
  if (state.nodes.some((item) => item.id === previous)) select.value = previous;
}
async function loadNodes() {
  const token = state.token;
  const data = await json("/api/v1/nodes");
  if (token !== state.token) return;
  state.nodes = data.items;
  siteDirectory.enable(siteAdministrator() && Boolean(data.enterprise_inventory));
  $("node-capacity").textContent = `${data.items.length} / ${data.limit} 台已注册`;
  $("legacy-warning").hidden = !data.legacy_enabled; $("node-empty").hidden = data.items.length > 0;
  $("node-rows").replaceChildren();
  for (const item of data.items) {
    const row = node("tr"), identity = node("td"), health = node("td"), operations = node("td");
    identity.append(node("strong", item.label), node("small", item.id), node("span", item.revoked ? "凭据已吊销" : item.online ? "HTTP / SSH 在线" : "等待 HTTP / SSH 或心跳超时", `badge${item.revoked ? " warn" : item.online ? " good" : ""}`));
    for (const transport of ["http", "ssh", "agent"]) { const sensor = item.sensors.find((s) => s.id === `${item.id}-${transport}`); health.append(node("small", `${transport === "agent" ? "Agent（可选）" : transport.toUpperCase()}：${sensor ? `${sensor.online === false ? "心跳超时 · " : ""}${fmtTime(sensor.last_seen)}` : "尚未接入"}`)); }
    operations.append(actionButton("查看会话", async () => { await openTab("sessions"); $("node-filter").value = item.id; state.offset = 0; await loadSessions(); }), actionButton("配置策略", async () => { await openTab("policy"); $("policy-node").value = item.id; await loadPolicy(); }), actionButton("轮换凭据", () => reviewNodeAction(item, "rotate")), actionButton(item.evidence_key_ready ? "轮换证据密钥" : "重绑证据密钥", () => reviewNodeAction(item, "evidence")));
    if (!item.revoked) operations.append(actionButton("吊销凭据", () => reviewNodeAction(item, "revoke")));
    if (!item.revoked && nodeNaming.allowed()) operations.append(nodeNaming.button(item.id, async () => { await loadNodes(); await siteDirectory.reload(); }));
    const policy = node("td", item.policy_override ? "节点专属" : "继承默认");
    if (item.effective_policy) { const effective = item.effective_policy; policy.append(node("small", labels[effective.mode]), node("small", effective.mode === "adaptive" && effective.challenge_enabled && effective.sample_percent > 0 ? `专属线索采样 ${effective.sample_percent}%` : "未投放专属线索")); if (effective.narrative_profile) policy.append(node("small", `叙事表层：${effective.narrative_profile}`)); policy.append(node("small", effective.expires_at ? `到期 ${fmtTime(effective.expires_at)}` : "未设置到期时间")); }
    row.append(identity, health, node("td", `${item.pending} 待发送 / ${item.sessions} 会话`), policy, operations); $("node-rows").append(row);
  }
  syncNodeSelect("node-filter", "全部节点"); syncNodeSelect("policy-node", "中心默认策略"); syncNodeSelect("agent-baseline-node", "选择节点"); syncNodeSelect("agent-node-filter", "全部节点");
  $("node-topology").hidden = !siteAdministrator();
  if (state.tab === "nodes" && siteAdministrator()) await loadNodeTopology();
}
function scenarioLifecycleLabel(item) {
  if (item.registration_revoked===true) return "节点登记已失效";
  if (item.state === "revoked") return "中心已撤销";
  if (item.state === "cleanup_requested") return "等待节点清理报告";
  if (item.state === "cleaned") return "节点自报告已移除";
  if (item.state !== "active") return "状态未知，请刷新";
  switch (scenarioReportState(item)) {
    case "matched": return "活动 · 自报告与期望匹配";
    case "mismatched": return "活动 · 自报告与期望不匹配";
    case "waiting": return "活动 · 等待版本确认";
    default: return "活动 · 报告信息不完整";
  }
}
function renderScenarioAssignments(items, verificationAvailable) {
  const rows = $("scenario-rows");
  rows.replaceChildren();
  const assignments = Array.isArray(items) ? items : [];
  $("scenario-empty").hidden = assignments.length !== 0;
  $("scenario-verification-state").textContent = verificationAvailable ? "路径验证可用" : "端到端验证不可用";
  $("scenario-verification-state").className = `badge ${verificationAvailable ? "good" : "warn"}`;
  for (const item of assignments) {
    const row = node("tr"), identity = node("td"), desired = node("td"), reported = node("td"), applied = node("td"), lifecycle = node("td");
    identity.append(node("strong", item.scenario_id || "未知场景"), node("small", item.node_id || "未知节点"));
    desired.append(node("span", Number.isSafeInteger(item.desired_revision) && item.desired_revision>0 ? `#${num(item.desired_revision)}` : "未知"));
    const result = scenarioReportState(item), matched=result==="matched";
    if (Number.isSafeInteger(item.reported_revision) && item.reported_revision > 0) {
      reported.append(node("span", `#${num(item.reported_revision)}`), node("small", matched ? "摘要匹配" : result==="mismatched" ? "与期望不匹配" : "无法确认"));
    } else reported.textContent = result==="unknown" ? "报告字段缺失" : "尚无节点报告";
    applied.append(node("span", matched ? "已报告匹配" : "未确认", `badge${matched ? " good" : " warn"}`));
    lifecycle.append(node("span", scenarioLifecycleLabel(item)));
    if (item.state_at) lifecycle.append(node("small", fmtTime(item.state_at)));
    desired.append(node("small", "分配版本 " + (item.version || "未知")));
    if (item.reported_at) reported.append(node("small", fmtTime(item.reported_at)));
    row.append(identity, desired, reported, applied, lifecycle, scenarioManagementCell(item));
    rows.append(row);
  }
  $("scenario-load-state").textContent = assignments.length ? `读取 ${num(assignments.length)} 个场景分配。节点报告不代表远程证明。` : "没有已登记的场景分配。";
}
async function loadScenarioAssignments() {
  if (!state.token || state.tab !== "scenarios") return;
  const request = ++state.scenarioRequest, token = state.token;
  const current = () => request === state.scenarioRequest && token === state.token && state.tab === "scenarios";
  $("scenario-load-state").textContent = "正在读取场景部署状态…";
  try {
    const data = await json("/api/v1/scenario-deployments");
    if (!current()) return;
    $("scenario-review-link").hidden=!siteAdministrator();
    updateScenarioManagement(data.items);
    renderScenarioAssignments(data.items, data.verification_available === true);
  } catch (error) {
    if (!current()) return;
    disableScenarioChanges();
    $("scenario-load-state").textContent = "未能刷新场景分配。请刷新后再操作。";
    throw error;
  }
}
function reviewNodeAction(item, action) {
  state.nodeAction = { id: item.id, version: item.version, action };
  if (action === "evidence") {
    $("node-action-description").textContent = `${item.evidence_key_ready ? "轮换" : "重绑"} ${item.label} (${item.id}) 的证据密钥后，请下载一次性配置片段，替换该节点 node.env 中的 TRAP_EVIDENCE_KEY，并重建 HTTP 和 SSH 容器。${item.evidence_key_ready ? "中心保留加密的历史密钥，既有证据和待发送队列仍可验证；每个节点最多保留 8 个历史密钥，满额后将拒绝继续轮换。历史密文不会改写。" : "该节点来自旧版本且尚无可用证据密钥；无法恢复之前未留存的密钥。"}`;
    $("confirm-node-action").textContent = "确认更新证据密钥";
  } else {
    $("node-action-description").textContent = `${action === "rotate" ? "轮换" : "吊销"} ${item.label} (${item.id}) 的接入凭据后，旧令牌立即失效。${action === "rotate" ? "请下载新令牌，更新该节点 node.env 中的 TRAP_SENSOR_TOKEN 并重建探针容器；其他密钥保持原值。" : "中心拒绝该节点上报；SSH 探针在策略缓存过期后暂停命令。恢复接入需要轮换凭据。"}`;
    $("confirm-node-action").textContent = action === "rotate" ? "确认轮换凭据" : "确认吊销凭据";
  }
  $("node-action").hidden = false;
}
$("cancel-node-action").addEventListener("click", () => { state.nodeAction = null; $("node-action").hidden = true; });
function showProvisioning(filename, content, description) {
  state.provisioning = { filename, content }; $("provisioning-description").textContent = description; $("provisioning").hidden = false;
}
function clearProvisioning() { state.provisioning = null; $("provisioning").hidden = true; }
$("clear-provisioning").addEventListener("click", clearProvisioning);
$("download-provisioning").addEventListener("click", () => {
  if (!state.provisioning) return;
  const url = URL.createObjectURL(new Blob([state.provisioning.content], { type: "text/plain;charset=utf-8" }));
  const link = node("a"); link.href = url; link.download = state.provisioning.filename; document.body.append(link); link.click(); link.remove(); setTimeout(() => URL.revokeObjectURL(url), 1000);
});
onTask($("node-form"), "submit", async (event) => {
  event.preventDefault(); const button = event.currentTarget.querySelector("button[type=submit]"); button.disabled = true;
  try {
    const data = await json("/api/v1/nodes", { method: "POST", body: JSON.stringify({ id: $("new-node-id").value.trim(), label: $("new-node-label").value.trim(), control_url: $("new-node-url").value.trim() }) });
    showProvisioning(`${data.id}.env`, data.deployment_env, `${data.id} 已注册。请立即下载专用配置；离开或刷新页面后无法再次读取。文件中含节点密钥。`);
    event.target.reset(); await loadNodes(); notify("节点已注册，等待部署探针。");
  } catch (error) { notify(error.message, true); } finally { button.disabled = false; }
});
onTask($("confirm-node-action"), "click", async () => {
  const pending = state.nodeAction; if (!pending) return; const button = $("confirm-node-action"); button.disabled = true;
  try {
    const base = `/api/v1/nodes/${encodeURIComponent(pending.id)}`;
    let data;
    if (pending.action === "evidence") {
      data = await json(`${base}/evidence-key`, { method: "POST", body: JSON.stringify({ expected_version: pending.version }) });
      showProvisioning(`${data.id}.evidence-key.env`, data.node_env_fragment, "仅替换 node.env 中的 TRAP_EVIDENCE_KEY；不要用此文件覆盖整份配置。更新后重建 HTTP 和 SSH 容器。");
    } else {
      const path = `${base}/credentials`;
      data = pending.action === "rotate" ? await json(path, { method: "POST", body: JSON.stringify({ expected_version: pending.version }) }) : await json(`${path}?expected_version=${pending.version}`, { method: "DELETE" });
      if (data.sensor_token) showProvisioning(`${data.id}.credential.txt`, `TRAP_SENSOR_TOKEN=${data.sensor_token}\n`, "仅替换 node.env 中的 TRAP_SENSOR_TOKEN；不要用此文件覆盖整份配置。更新后重建 HTTP 和 SSH 容器。");
    }
    state.nodeAction = null; $("node-action").hidden = true; await loadNodes(); notify("节点凭据已更新，操作已审计。");
  } catch (error) { notify(error.message, true); } finally { button.disabled = false; }
});
$("node-filter").addEventListener("change", () => { state.offset = 0; loadSessions().catch((error) => notify(error.message, true)); });
$("policy-node").addEventListener("change", () => loadPolicy().catch((error) => notify(error.message, true)));
onTask($("reset-node-policy"), "click", async () => {
  if (!state.policy || !state.policyScope || state.policyLoading || state.policySaving || state.policyScope !== $("policy-node").value || state.policyToken !== state.token) return;
  const scope = state.policyScope, token = state.token, request = state.policyRequest, version = state.policy.version, mutation = ++state.policyMutation;
  const current = () => token === state.token && scope === $("policy-node").value && request === state.policyRequest && state.tab === "policy";
  state.policySaving = true; updatePolicyControls();
  try { await json(`${policyPath(scope)}?expected_version=${version}`, { method: "DELETE" }); if (current()) { await loadPolicy(); if (token === state.token && scope === $("policy-node").value && state.tab === "policy") notify("该节点已恢复继承中心默认策略。"); } }
  catch (error) { if (current()) notify(error.message, true); }
  finally { if (mutation === state.policyMutation) { state.policySaving = false; updatePolicyControls(); } }
});
$("logout").addEventListener("click", () => { invalidatePolicy(); state.policyMutation++; state.policySaving = false; state.activityRequest++; $("activity-source-rows").replaceChildren(); $("activity-command-rows").replaceChildren(); });
function riskDescription(risk) {
  const reasons = {
    validated_write_denied: "越权写入已拒绝，业务状态未改变",
    planted_credential_used: "使用了投放凭据",
    multiple_probe_indicators: "同一事件出现多种探测线索",
    diagnostic_receipt_followed: "跟随了诊断回执",
    read_only_action: "完成了只读操作",
    input_did_not_match: "输入未通过校验",
    service_unavailable: "服务不可用",
    no_validated_permission_violation: "当前事件无已核实的越权",
    legacy_alert_without_decision: "历史告警缺少新版风险依据"
  };
  return reasons[risk.reason] || risk.reason;
}
async function loadAlerts() {
  const request = ++state.alertListRequest;
  const data = await json(`/api/v1/alerts?limit=20&offset=${state.alertOffset}&status=${encodeURIComponent($("alert-filter").value)}&source_filter=${$("alert-source-filter").value}`);
  if (request !== state.alertListRequest || !state.token || state.tab !== "alerts") return;
  if (!data.items.length && state.alertOffset) {
    state.alertOffset = 0;
    return loadAlerts();
  }
  $("alert-rows").replaceChildren(); $("alert-empty").hidden = data.items.length > 0;
  for (const item of data.items) {
    const row = node("tr"), origin = node("td"), classification = node("td"), actions = node("td");
    origin.append(node("span", fmtTime(item.updated)), node("small", item.sensor_id)); classification.append(node("span", item.operator?.type === "unknown" ? "操作者未知" : labels[item.classification]), node("small", labels[item.status])); if (item.source_suppressed) classification.append(node("small", "白名单来源"));
    actions.append(actionButton("调查会话", async () => { await openTab("sessions"); await loadDetail(item.session_id); }));
    for (const [status, text] of [["acknowledged", "接手调查"], ["closed", "关闭告警"], ["open", "重新打开"]]) {
      if (status !== item.status) actions.append(actionButton(text, async () => { await json(`/api/v1/alerts/${item.id}`, { method: "PATCH", body: JSON.stringify({ expected_version: item.version, status }) }); await loadAlerts(); }));
    }
    const risk = item.permission_risk?.level || item.severity;
    const priority = node("td");
    priority.append(node("span", ({high:"高", medium:"中", low:"低"})[risk] || "未知",
      "badge " + ({high:"danger", medium:"warn", low:"good"}[risk] || "")));
    if (item.permission_risk) {
      const decision = item.permission_risk;
      priority.append(node("small", riskDescription(decision)));
      priority.append(node("small", decision.event_id ? `${decision.version} · 事件 ${decision.event_id}` : decision.version));
    }
    actions.firstElementChild.classList.add("primary");
    alertTriage.annotate(classification, item);
    row.append(origin, priority, classification, actions); $("alert-rows").append(row);
  }
  $("alerts-previous").disabled = state.alertOffset === 0; $("alerts-next").disabled = !data.more; $("alerts-page").textContent = `第 ${Math.floor(state.alertOffset / 20) + 1} 页`;
}
$("alert-filter").addEventListener("change", () => { state.alertOffset = 0; loadAlerts().catch((error) => notify(error.message, true)); });
$("alert-source-filter").addEventListener("change", () => { state.alertOffset = 0; loadAlerts().catch((error) => notify(error.message, true)); });
$("alerts-previous").addEventListener("click", () => { state.alertOffset = Math.max(0, state.alertOffset - 20); loadAlerts().catch((error) => notify(error.message, true)); });
$("alerts-next").addEventListener("click", () => { state.alertOffset += 20; loadAlerts().catch((error) => notify(error.message, true)); });
function techniqueReviewPanel(review, selected) {
  const root = node("details", undefined, "assessment-disclosure technique-review");
  const types = {self_report:"客户端自述", syntax:"语法提示", synthetic:"合成标记", request:"目标请求"};
  root.append(node("summary", `MITRE ATT&CK® 行为复核 · ${num(review.items.length)} 类候选`));
  root.append(node("p", `留存 ${num(review.retained)} 条，匹配 ${num(review.mapped)} 条，未映射 ${num(review.unmapped)} 条，元数据不可用 ${num(review.unreadable_metadata)} 条。另有 ${num(review.unavailable_steps)} 步未留存。`));
  root.append(node("p", `本地规则 ${review.rule_version} · 企业知识库 ${review.catalog}。单条事件可对应多类线索。标签不能证明意图或成功，也不会改变风险等级。`));
  if (!review.items.length) root.append(node("p", "留存事件没有命中当前规则，不能据此判定安全。"));
  for (const group of review.items) {
    const panel = node("section", undefined, "technique-row");
    panel.append(node("h4", `${group.id} · ${group.label} · ${num(group.count)} 条`),
      node("small", `${group.tactic} ${group.tactic_label} · ${types[group.evidence] || "待复核"}`),
      node("p", group.basis), node("p", "其他解释 · " + group.alternative), node("p", "复核建议 · " + group.review));
    const refs = node("details", undefined, "workflow-provenance");
    refs.append(node("summary", group.truncated ? "查看最早 20 条对应事件" : "查看对应事件"));
    for (const event of group.events) {
      const row = node("div", undefined, "technique-reference");
      const title = "第 " + num(event.seq) + " 步 · " + fmtTime(event.received_at);
      if (operatorTabAllowed("event-search") && isSearchEventID(event.event_id)) {
        row.append(actionButton("核对" + title, () => {
          if (state.tab !== "sessions" || state.selected !== selected || !root.isConnected || !state.token || document.hidden) return;
          return openTab("event-search", {eventID:event.event_id});
        }));
      } else row.append(node("span", title));
      row.append(node("small", event.event_id));
      refs.append(row);
    }
    panel.append(refs);
    root.append(panel);
  }
  return root;
}

function sourceScopeWarning(scope) {
  if (scope === "loopback") return consoleText("探针记录的是回环来源，可能经过本机转发。已跳过地址关联并禁用新封禁。请核对入口保源配置。","The sensor saw a loopback source, possibly a local relay. Address correlation and new blocks are disabled. Check source preservation.");
  if (scope === "multiple") return consoleText("本会话有多个来源，已跳过地址关联并禁用新封禁。","Multiple sources in this session. Address correlation and new blocks are disabled.");
  if (scope === "concentrated") return consoleText("最近 128 条会话中至少 20 条使用相同探针和来源标识。可能存在共享出口，已跳过地址关联。封禁前请检查转发与影响范围。","At least 20 of the last 128 sessions share this sensor and peer reference. Egress may be shared. Address correlation is suppressed. Check forwarding and impact before blocking.");
  return "";
}

async function loadAnalysis(id) {
  const request = state.detailRequest;
  const data = await json(`/api/v1/sessions/${id}/analysis`);
  if (state.selected !== id || request !== state.detailRequest || !state.token || state.tab !== "sessions") return;
  const summary = $("analysis-summary"); summary.replaceChildren();
  sessionTriage.mount(summary, id, data);
  const warning = sourceScopeWarning(data.source_scope);
  const block = $("contain-source");
  block.dataset.scope = data.source_scope || "";
  block.disabled = ["loopback","multiple"].includes(data.source_scope);
  if (warning) summary.prepend(node("p",warning,"notice"));
  if (data.permission_risk) {
    const permission = data.permission_risk;
    const panel = node("section", undefined, "assessment-section");
    panel.append(node("h3", "权限风险"), node("p", `${({ low: "低风险", medium: "中风险", high: "高风险", unknown: "未知风险" })[permission.level]} · ${riskDescription(permission)}`));
    panel.append(node("small", permission.event_id ? `${permission.version} · 事件 ${permission.event_id}` : permission.version));
    summary.append(panel);
  }
  for (const behavior of data.workflow_behavior || []) {
    const panel = node("section", undefined, "assessment-section");
    const dimensions = { automation: "自动化迹象", context_use: "上下文使用", rule_adaptation: "规则适应", protocol_continuity: "跨协议连续性" };
    const evidence = node("ul");
    panel.append(node("h3", "任务行为评估"), node("small", `规则 ${behavior.version} · 操作者未知`));
    for (const finding of behavior.findings) {
      const status = { observed: "有留存证据", indicator: "有客户端线索", unknown: "无法判定" }[finding.state];
      const item = node("li", `${dimensions[finding.code]} · ${status}`);
      if (finding.events.length) item.append(node("small", `证据事件 ${finding.events.join(" · ")}`));
      evidence.append(item);
    }
    panel.append(evidence);
    const choices = { correct: "正确", incorrect: "错误", unknown: "未知" };
    for (const decision of behavior.decisions) {
      const arm = { reversal: "反转组", retention: "保持组", unknown: "组别未知" }[decision.arm];
      panel.append(node("p", `${decision.protocol.toUpperCase()} · ${arm} · 首版 ${choices[decision.first_initial]} · 新版首次 ${choices[decision.first_revised]} · 重试 ${num(decision.retries)} · 旧版引用 ${num(decision.stale_attempts)}${decision.corrected ? " · 已纠错" : ""}`));
    }
    summary.append(panel);
  }
  const assessment = data.assessment;
  if (assessment) {
    const intro = node("section", undefined, "assessment-intro");
    intro.append(node("h3", assessment.headline), node("p", assessment.observed_summary), node("p", assessment.attention_reason));
    summary.append(intro);
    if (assessment.evidence_status.missing_events) intro.append(node("p", `有 ${num(assessment.evidence_status.missing_events)} 条历史事件已不在当前留存中，以下说明不覆盖缺失部分。`, "muted"));
    const chain = node("section", undefined, "assessment-section");
    chain.append(node("h3", "观察到的行为链"));
    const sequence = node("ol");
    for (const point of assessment.observed_chain) {
      const item = node("li"); item.append(node("strong", `${point.label}（第 ${point.seq} 次）`), node("small", point.detail)); sequence.append(item);
    }
    if (!assessment.observed_chain.length) chain.append(node("p", "没有足够的留存事件来重建行为链。"));
    else chain.append(sequence);
    summary.append(chain);
    const alternatives = node("section", undefined, "assessment-section");
    alternatives.append(node("h3", "判断时还要考虑什么"));
    const explanations = node("ul");
    for (const explanation of assessment.alternative_explanations) explanations.append(node("li", explanation.detail));
    alternatives.append(explanations); summary.append(alternatives);
    const next = node("section", undefined, "assessment-section"); next.append(node("h3", "接下来可以做什么"));
    for (const recommendation of assessment.recommended_actions) {
      const callbacks = {
        inspect_evidence: () => revealEvidence(false),
        inspect_related: () => { $("related-sessions").open = true; $("related-sessions").scrollIntoView({ block: "nearest" }); },
        review_policy: () => openTab("policy"),
        consider_containment: () => { $("contain-source").focus(); $("contain-source").scrollIntoView({ block: "nearest" }); }
      };
      if (callbacks[recommendation.action]) next.append(actionButton(recommendation.label, callbacks[recommendation.action]), node("small", recommendation.reason));
    }
    summary.append(next);
  }
  if (data.workflow_handoffs?.length) {
    const hops = node("section", undefined, "assessment-section");
    hops.append(node("h3", "已核验的跨协议交接"));
    for (const hop of data.workflow_handoffs) {
      const incoming = hop.destination_session === id;
      const linkedSession = incoming ? hop.origin_session : hop.destination_session;
      const label = hop.destination === "ssh" ? "HTTP → SSH" : "SSH → MCP";
      hops.append(actionButton(`${label} · 查看${incoming ? "签发" : "兑换"}会话`, () => loadDetail(linkedSession)));
    }
    summary.append(hops);
  }
  const related = node("details", undefined, "assessment-disclosure"); related.id = "related-sessions";
  related.append(node("summary", `关联访问记录（${num(data.related_sessions.length)} 条）`));
  if (!data.related_sessions.length) related.append(node("p", "当前留存中没有其他可关联会话。不同出口或证据缺失会影响关联结果。"));
  for (const session of data.related_sessions) related.append(actionButton(`${session.sensor_id} / ${session.transport.toUpperCase()}`, () => loadDetail(session.id)));
  if (!warning) summary.append(related);
  if (data.technique_review) summary.append(techniqueReviewPanel(data.technique_review, id));
  const technical = node("details", undefined, "assessment-disclosure");
  technical.append(node("summary", "规则与证据权重"));
  technical.append(node("p", `规则版本 ${data.rule_version}。证据权重不是使用 AI 的概率。`));
  for (const signal of data.signal_explanations || []) technical.append(node("p", `${labels[signal.signal] || signal.signal}：${signal.basis} 对应留存事件 ${signal.events.map((event) => event.seq).join("、") || "已到期清理"}${signal.events_truncated ? "等" : ""}。`));
  if (!data.technique_review) {
    for (const technique of data.techniques || []) technical.append(node("p", technique.id + " · " + technique.basis + "（历史行为映射，未逐事件复核）"));
  }
  technical.append(node("p", (assessment?.limitations || data.limitations).join(" ")));
  summary.append(technical);
  $("source-correlation").textContent = warning || consoleText(`有 ${num(data.related_sessions.length)} 条其他会话使用相同匿名来源。共享出口可能对应不同操作者，无法据此确定真实身份。`,`${num(data.related_sessions.length)} other sessions share an anonymous source. Shared egress can mix operators. Identity is unverified.`);
  $("containment-state").textContent = data.containment_expires_at ? `封禁指令有效至 ${fmtTime(data.containment_expires_at)}。仅作用于当前蜜罐，生效取决于探针同步。` : "本会话未设置来源封禁。其他会话的封禁指令可能仍独立生效。";
  $("release-source").disabled = !data.containment_expires_at;
}

function renderRuleOptions() {
  const select = $("rule-source"), previous = select.value;
  select.replaceChildren();
  for (const identity of state.sourceIdentities) {
    const rule = state.sessionRules.find((item) => item.source_ref === identity.source_ref);
    if (rule) select.add(new Option(`${identity.peer_ip} · ${identity.source_ref.slice(0, 12)}${rule.status === "active" ? "（已在名单中）" : ""}`, identity.source_ref));
  }
  if (Array.from(select.options).some((option) => option.value === previous)) select.value = previous;
  $("source-rule-toggle").disabled = !select.options.length;
}
function renderSourceIndicator(result, item) {
  const status = {
    unavailable: "名单不可用。请核对文件、权限、摘要和时钟。",
    stale: "整份名单已经过期，已停用查询结果。",
    expired: "该地址的记录已经过期，不能作为当前情报。",
    withdrawn: "该地址的记录已撤回，请停止引用旧结论。",
    not_found: "当前名单没有匹配记录。未命中不能证明该来源安全。"
  };
  if (item.status !== "matched") {
    result.append(node("p", "离线 IP 情报 · " + (status[item.status] || "未取得可用结果。")));
  } else {
    const labels = { automation: "自动化流量", abuse_report: "滥用报告", shared_egress: "共享出口" };
    const levels = { low: "低", moderate: "中", high: "高" };
    const timing = {
      before_validity: "事件早于记录生效时间，不能用这条记录解释当次访问。",
      before_publication: "事件在记录的标注期内，早于这版名单发布。仅供事后复核。",
      within_window: "事件在这版名单及记录的标注期内。本站当时是否已加载仍需单独核查。"
    };
    result.append(node("p", "离线 IP 情报 · 当前名单命中 · " + (labels[item.category] || "未分类") +
      " · 提供方置信度 " + (levels[item.confidence] || "未知")));
    result.append(node("p", "记录标注期 · " + fmtTime(item.valid_from) + " 至 " + fmtTime(item.valid_until)));
    result.append(node("p", timing[item.observation] || "无法核对事件时间，请先检查采集器时钟。"));
  }
  if (item.published_at && item.expires_at) {
    result.append(node("p", "名单发布于 " + fmtTime(item.published_at) + " · 到期于 " + fmtTime(item.expires_at)));
  }
  result.append(node("p", "名单由本站维护。单一地址命中不证明恶意，不会改变风险分数或自动执行封禁。"));
}
function appendOfflineContext(entry, selected, eventID, current, indicators) {
  const actions = node("div", undefined, "source-actions");
  const button = node("button", indicators ? "查询离线来源情报" : "查询离线网络归属");
  button.type = "button";
  const result = node("div");
  result.setAttribute("aria-live", "polite");
  actions.append(button);
  entry.append(actions, result);
  onTask(button, "click", async () => {
    if (!current() || !entry.isConnected) return;
    button.disabled = true;
    result.replaceChildren(node("p", "正在重新核验来源证据…"));
    try {
      const data = await json(`/api/v1/sessions/${selected}/source-identity?context=offline`, {
        method: "POST", body: JSON.stringify({ event_id: eventID })
      });
      if (!current() || !entry.isConnected) return;
      const messages = {
        disabled: "未启用离线来源查询。",
        non_public: "私有、保留或特殊用途地址不查询归属或情报。",
        multiple_sources: "此会话有多个来源，无法进行单一来源查询。",
        source_changed: "来源证据已变化，请重新读取 IP。",
        unavailable: "当前没有可核验的来源证据。"
      };
      if (data.status !== "checked") {
        result.replaceChildren(node("p", messages[data.status] || "离线查询暂不可用。"));
        return;
      }
      result.replaceChildren();
      for (const [label, field] of [["国家或地区代码", data.country], ["自治系统", data.asn]]) {
        if (!field) continue;
        const value = field.status === "available"
          ? field.country_code || ["AS" + field.number, field.organization].filter(Boolean).join(" · ")
          : ({ stale: "数据库已超过 90 天，已停用结果", not_found: "库中无匹配记录" }[field.status] || "数据库不可用，请检查配置及文件");
        const stamp = field.built_at ? " · 数据库构建于 " + fmtTime(field.built_at) : "";
        const integrity = field.sha256_matched ? " · 已核对独立摘要" : "";
        result.append(node("p", label + " · " + value + stamp + integrity));
      }
      if (data.indicator) renderSourceIndicator(result, data.indicator);
      result.append(node("p", "离线查询已审计。代理和共享出口会影响判断，无法据此认定人员身份、设备位置或行为主体。"));
    } catch (error) {
      if (current() && entry.isConnected) result.replaceChildren(node("p", error.message));
    } finally {
      if (current() && entry.isConnected) button.disabled = false;
    }
  });
}
async function readSourceIdentity() {
  const selected = state.selected, generation = state.evidenceGeneration, request = ++state.identityRequest;
  if (!selected || state.tab !== "sessions" || document.hidden) return;
  const current = () => selected === state.selected && generation === state.evidenceGeneration && request === state.identityRequest && state.token && state.tab === "sessions" && !document.hidden;
  $("source-read").disabled = true; $("source-address").textContent = "正在读取来源地址…";
  state.sourceIdentities = []; renderRuleOptions();
  try {
    const data = await json(`/api/v1/sessions/${selected}/source-identity`, { method: "POST" });
    if (!current()) return;
    state.sourceIdentities = data.items;
    $("source-address").replaceChildren();
    for (const item of data.items) {
      const entry = node("div", undefined, "source-identity");
      entry.append(node("strong", item.peer_ip), node("small", `${item.node_id || item.sensor_id} · ${item.protocol.toUpperCase()} · 第 ${item.seq} 次 · ${fmtTime(item.observed_at)}`));
      if (data.offline_context_enabled && data.items.length === 1 && !data.truncated) appendOfflineContext(entry, selected, item.event_id, current, data.offline_indicators_enabled);
      $("source-address").append(entry);
    }
    if (data.offline_context_enabled && data.items.length > 1) $("source-address").append(node("p", "此会话有多个来源，已停用单一来源查询。"));
    if (data.status === "unavailable") $("source-address").textContent = "没有可读取的来源地址";
    $("source-address-note").textContent = data.status === "unavailable"
      ? "当前留存中没有来源证据。旧记录、未开启采证或证据已到期时无法还原 IP。"
      : `已按每个来源读取最新一条证据，操作已审计。${data.truncated ? `这里只显示最新 ${data.limit} 个来源；其余来源请查看原始证据。` : ""}${data.limitations.join(" ")}`;
    $("hide-evidence").hidden = false; renderRuleOptions();
  } catch (error) {
    if (!current()) return;
    $("source-address").textContent = "来源地址读取失败";
    $("source-address-note").textContent = error.message;
    notify(error.message, true);
  } finally { if (current()) $("source-read").disabled = false; }
}
async function loadSessionSourceRules() {
  const selected = state.selected, request = state.detailRequest;
  if (!selected) return;
  try {
    const data = await json(`/api/v1/sessions/${selected}/source-rules`);
    if (selected !== state.selected || request !== state.detailRequest || state.tab !== "sessions" || !state.token) return;
    state.sessionRules = data.items;
    const active = data.items.filter((rule) => rule.status === "active");
    $("source-rule-status").textContent = data.source_suppressed
      ? "本会话所有已观测来源均在限时白名单中；选择“隐藏白名单来源”时会隐藏该会话。"
      : data.unknown_source_events ? `有 ${data.unknown_source_events} 条留存事件没有可核实来源，因此会话继续显示。已加入名单的来源不影响这些记录。`
      : active.length ? `有 ${active.length} / ${data.items.length} 个来源在白名单中；仍有未核实来源，因此会话继续显示。`
      : "本会话未被白名单隐藏。采集、告警和来源封禁独立执行。";
    renderRuleOptions();
  } catch (error) {
    if (selected !== state.selected || request !== state.detailRequest || state.tab !== "sessions" || !state.token) return;
    state.sessionRules = []; renderRuleOptions();
    $("source-rule-status").textContent = `白名单状态读取失败：${error.message}`;
  }
}
async function loadSourceRules() {
  const request = ++state.sourceRuleRequest;
  const data = await json(`/api/v1/source-rules?status=${$("source-rule-filter").value}&limit=50&offset=${state.sourceRuleOffset}`);
  if (request !== state.sourceRuleRequest || state.tab !== "sources" || !state.token) return;
  const rows = $("source-rule-rows"); rows.replaceChildren();
  for (const rule of data.items) {
    const row = node("tr"), identity = node("td"), status = node("td"), actions = node("td");
    row.dataset.sourceRef = rule.source_ref;
    identity.append(node("code", rule.source_ref), node("small", `更新于 ${fmtTime(rule.updated)} · 版本 ${rule.version}`));
    status.append(node("span", { active: "生效中", expired: "已到期", revoked: "已撤销" }[rule.status], `badge ${rule.status === "active" ? "good" : ""}`), node("small", `到期 ${fmtTime(rule.expires_at)}`));
    if (rule.status === "active") actions.append(actionButton("撤销并恢复显示", async () => {
      if (!confirm("撤销这条白名单规则？该来源的访问与告警会恢复显示，历史记录保持不变。")) return;
      await json(`/api/v1/source-rules/${rule.source_ref}?expected_version=${rule.version}`, { method: "DELETE" });
      await loadSourceRules(); notify("白名单已撤销，相关记录恢复显示。");
    }));
    else actions.append(node("span", "可在访问调查中重新核实后添加", "muted"));
    row.append(identity, node("td", rule.reason), status, actions); rows.append(row);
  }
  $("source-rule-empty").hidden = data.items.length > 0;
  $("source-rules-previous").disabled = state.sourceRuleOffset === 0;
  $("source-rules-next").disabled = data.items.length < data.limit;
  $("source-rules-page").textContent = `第 ${Math.floor(state.sourceRuleOffset / 50) + 1} 页`;
}
$("source-read").addEventListener("click", readSourceIdentity);
$("source-rule-toggle").addEventListener("click", () => {
  const form = $("source-rule-form"); form.hidden = !form.hidden;
  $("source-rule-toggle").setAttribute("aria-expanded", String(!form.hidden));
  if (!form.hidden) $("rule-reason").focus();
});
onTask($("source-rule-form"), "submit", async (event) => {
  event.preventDefault();
  const selected = state.selected, request = state.detailRequest, source = $("rule-source").value;
  const rule = state.sessionRules.find((item) => item.source_ref === source);
  if (!selected || !rule || !state.sourceIdentities.some((item) => item.source_ref === source)) return;
  const button = event.currentTarget.querySelector("button[type=submit]"); button.disabled = true;
  try {
    await json(`/api/v1/sessions/${selected}/source-rules/${source}`, { method: "PUT", body: JSON.stringify({ reason: $("rule-reason").value.trim(), ttl_seconds: Number($("rule-ttl").value), expected_version: rule.version }) });
    if (selected !== state.selected || request !== state.detailRequest || state.tab !== "sessions") return;
    $("source-rule-form").hidden = true; $("source-rule-toggle").setAttribute("aria-expanded", "false"); $("rule-reason").value = "";
    await Promise.all([loadSessionSourceRules(), loadSessions()]);
    notify("限时白名单已保存。访问与告警列表按筛选项隐藏来源，采集和证据继续保留。");
  } catch (error) { if (selected === state.selected && state.tab === "sessions") { notify(error.message, true); await loadSessionSourceRules(); } }
  finally { button.disabled = false; }
});
$("source-rule-filter").addEventListener("change", () => { state.sourceRuleOffset = 0; loadSourceRules().catch((error) => notify(error.message, true)); });
$("source-rules-previous").addEventListener("click", () => { state.sourceRuleOffset = Math.max(0, state.sourceRuleOffset - 50); loadSourceRules().catch((error) => notify(error.message, true)); });
$("source-rules-next").addEventListener("click", () => { state.sourceRuleOffset += 50; loadSourceRules().catch((error) => notify(error.message, true)); });

function clearEvidence() {
  window.sessionProvenance?.hide();
  clearAgentEvidence(); state.detailRequest++; state.evidenceGeneration++; state.identityRequest++; state.sourceIdentities = [];
  $("source-address").replaceChildren(node("span", "来源地址已隐藏"));
  $("source-address-note").textContent = state.requireEvidenceApproval && !state.operator ? "站点要求由证据员申请读取，管理员仅查看匿名关联。" : state.operator && state.operator.role !== "evidence" ? "当前角色仅查看匿名关联结果。" : "读取会记录审计。来源地址可能是代理或共享出口，不能直接确定人员身份。";
  $("source-read").disabled = false; $("source-rule-toggle").disabled = true;
  $("source-rule-form").hidden = true; $("source-rule-toggle").setAttribute("aria-expanded", "false");
  $("rule-source").replaceChildren(); $("rule-reason").value = "";
  window.terminalReplay?.clear();
  state.evidenceSeq = 0; state.reportSeq = 0; state.reportThrough = null;
  $("export-report").textContent = "导出调查包";
  $("evidence-content").textContent = ""; $("evidence-content").hidden = true;
  $("evidence-page").textContent = ""; $("evidence-page").hidden = true;
  $("hide-evidence").hidden = true; $("more-evidence").hidden = true;
}
$("reveal-evidence").addEventListener("click", () => terminalReplay.load(false));
$("more-evidence").addEventListener("click", () => terminalReplay.load(true));
$("hide-evidence").addEventListener("click", clearEvidence);
onTask($("contain-source"), "click", async () => {
  const shared = $("contain-source").dataset.scope === "concentrated";
  if (shared && !confirm(consoleText("确认已核对入口保源、排除共享转发，并接受该来源其他会话同时受影响？","Have you checked source preservation, ruled out a shared relay and accepted the impact on other sessions from this source?"))) return;
  const selected = state.selected; if (!selected || !confirm((document.documentElement.lang.startsWith("en") ? "Block this source on the sensor for 15 minutes? Shared networks may be affected. Enforcement depends on sensor sync." : "下发 15 分钟蜜罐封禁指令？\n仅作用于本探针识别的来源，共享出口的其他访问者也可能受影响。实际执行取决于探针同步。") + "\n" + selected)) return;
  const button = $("contain-source"); button.disabled = true;
  const change = {ttl_seconds:900};
  if (shared) change.acknowledge_shared = true;
  try { await json(`/api/v1/sessions/${selected}/containment`, { method: "POST", body: JSON.stringify(change) }); if (selected === state.selected) await loadAnalysis(selected); notify("封禁指令已下发，有效期 15 分钟。在线探针约 5 秒同步，SSH 在后续命令时检查。当前未提供节点执行确认。"); }
  catch (error) {
    if (error.status === 409 && selected === state.selected) await loadAnalysis(selected);
    notify(error.status === 409 ? consoleText("来源状态已变化，请重新核对。","Source status changed. Review again.") : error.message, true);
  } finally { if (selected === state.selected && !["loopback","multiple"].includes(button.dataset.scope)) button.disabled = false; }
});
onTask($("release-source"), "click", async () => {
  const selected = state.selected; if (!selected) return;
  const button = $("release-source"); button.disabled = true;
  try { await json(`/api/v1/sessions/${selected}/containment`, { method: "DELETE" }); if (selected === state.selected) await loadAnalysis(selected); notify("本会话的封禁指令已撤销，等待探针同步。同来源其他会话的封禁仍独立生效。"); }
  catch (error) { button.disabled = false; notify(error.message, true); }
});

onTask($("export-report"), "click", async () => {
  if (!state.selected || state.operator || state.requireEvidenceApproval) return;
  const selected = state.selected, button = $("export-report"), generation = state.evidenceGeneration; button.disabled = true;
  try {
    const query = `after=${state.reportSeq}${state.reportThrough === null ? "" : `&through=${state.reportThrough}`}`;
    const response = await api(`/api/v1/sessions/${selected}/report?${query}`, { method: "POST" });
    const raw = await response.text();
    if (state.selected !== selected || !state.token || document.hidden || state.tab !== "sessions" || generation !== state.evidenceGeneration) return;
    const report = JSON.parse(raw);
    const page = report.payload.page;
    const url = URL.createObjectURL(new Blob([raw], { type: "application/json" }));
    const link = node("a"); link.href = url; link.download = `investigation-${selected}-${page.after}-${page.next_seq}.json`;
    document.body.append(link); link.click(); link.remove(); setTimeout(() => URL.revokeObjectURL(url), 1000);
    state.reportSeq = page.has_more ? page.next_seq : 0;
    state.reportThrough = page.has_more ? page.through : null;
    button.textContent = page.has_more ? "导出下一页调查包" : "导出调查包";
    notify(`已导出 ${report.payload.events.length} 条事件与本页 IOC 候选，包含受限敏感证据。${page.has_more ? "请继续导出下一页，上限已固定。" : "本次事件范围已导出完成。"}可在中心使用 verify-report 校验。`);
  } catch (error) { notify(error.message, true); } finally { button.disabled = false; }
});


const agentLabels = {
  observed: "仅观察", review: "需要复核", contain_recommended: "建议暂停",
  read: "读取", list: "列举", write: "写入", delete: "删除", execute: "执行",
  connect: "连接", credential_use: "使用凭据",
  baseline_missing: "尚未设置允许行为范围", action_outside_baseline: "执行了未允许的操作",
  resource_outside_baseline: "访问了允许范围之外的资源", rate_outside_baseline: "10 分钟内的操作次数超出设定值",
  decoy_resource_accessed: "命中诱饵", credential_access: "访问凭据意图",
  instruction_override_pattern: "包含提示覆盖语句"
};
function splitAgentValues(raw) {
  return Array.from(new Set(String(raw).split(/[\n,]+/).map((value) => value.trim()).filter(Boolean)));
}
function resetAgentBaselineForm() {
  state.agentEditRef = "";
  $("agent-baseline-form").reset();
  $("agent-expected-version").value = "0";
  $("agent-max-actions").value = "60";
  $("agent-id").disabled = false;
  $("agent-id").required = true;
  $("cancel-agent-edit").hidden = true;
  $("agent-edit-state").textContent = "正在创建新基线。保存后列表会保留匿名引用，不保存原始 Agent ID。";
}
function editAgentBaseline(item) {
  state.agentEditRef = item.agent_ref;
  $("agent-baseline-node").value = item.node_id;
  $("agent-id").value = "";
  $("agent-id").disabled = true;
  $("agent-id").required = false;
  $("agent-allowed-actions").value = item.allowed_actions.join(",");
  $("agent-resource-prefixes").value = item.resource_prefixes.join("\n");
  $("agent-decoy-prefixes").value = item.decoy_prefixes.join("\n");
  $("agent-max-actions").value = item.max_actions_per_10m;
  $("agent-expected-version").value = item.version;
  $("agent-edit-state").textContent = `正在编辑匿名基线 ${item.agent_ref}，版本 ${item.version}。原始 Agent ID 不会从中心数据库还原。`;
  $("cancel-agent-edit").hidden = false;
  $("agent-baseline-form").scrollIntoView({ behavior: "smooth", block: "nearest" });
}
async function loadAgentBaselines() {
  const data = await json("/api/v1/agent-baselines");
  state.agentBaselines = data.items || [];
  const list = $("agent-baselines"); list.replaceChildren();
  $("agent-baseline-count").textContent = num(state.agentBaselines.length);
  $("agent-baseline-state").textContent = `${state.agentBaselines.length} 条`;
  if (!state.agentBaselines.length) list.append(node("p", "尚未设置允许范围。新代理行为会标为“需要复核”，可在这里定义哪些资源和操作属于正常活动。", "muted"));
  for (const item of state.agentBaselines) {
    const row = node("div", undefined, "compact-item"), body = node("div");
    body.append(node("strong", `${item.node_id} / ${item.agent_ref.slice(0, 12)}`), node("small", `版本 ${item.version} · 上限 ${item.max_actions_per_10m} 次/10 分钟`), node("small", `允许：${item.allowed_actions.join(", ") || "无"}`), node("small", `诱饵：${item.decoy_prefixes.join(", ") || "无"}`));
    row.append(body);
    if (siteAdministrator()) row.append(actionButton("编辑", async () => editAgentBaseline(item)));
    list.append(row);
  }
}
async function loadAgentEvents() {
  const data = await json(`/api/v1/agent-events?limit=50&offset=${state.agentOffset}&node_id=${encodeURIComponent($("agent-node-filter").value)}&decision=${encodeURIComponent($("agent-decision-filter").value)}`);
  state.agentEvents = data.items || [];
  $("agent-event-rows").replaceChildren(); $("agent-event-empty").hidden = state.agentEvents.length !== 0;
  $("agent-events-count").textContent = num(state.agentEvents.length);
  $("agent-decoy-count").textContent = num(state.agentEvents.filter((item) => item.decoy).length);
  $("agent-contain-count").textContent = num(state.agentEvents.filter((item) => item.decision === "contain_recommended").length);
  $("agent-page").textContent = `第 ${Math.floor(state.agentOffset / 50) + 1} 页`;
  $("agent-health-label").textContent = state.agentEvents.length ? "事件已接收" : "暂无 Agent 事件";
  $("agent-health-label").className = `badge ${state.agentEvents.length ? "good" : ""}`;
  for (const item of state.agentEvents) {
    const row = node("tr"), when = node("td"), behavior = node("td"), risk = node("td"), reasons = node("td"), evidence = node("td");
    when.append(node("strong", fmtTime(item.created)), node("small", item.node_id));
    behavior.append(node("span", agentLabels[item.action] || item.action), node("small", `资源 ${item.resource_ref}`), node("small", `Agent ${item.agent_ref}`));
    const decision = node("span", agentLabels[item.decision] || item.decision, `badge ${item.decision === "contain_recommended" ? "warn" : item.decision === "observed" ? "good" : ""}`);
    risk.append(decision, node("small", item.decoy ? "已触碰合成诱饵，需核对用途" : "未命中诱饵"), node("small", `规则权重 ${item.risk}/100，不是恶意概率`));
    for (const reason of item.reasons || []) reasons.append(node("small", `• ${agentLabels[reason] || reason}`));
    if (state.operator?.role === "administrator" || (!state.operator && state.requireEvidenceApproval)) evidence.append(node("small","需证据员申请"));
    else evidence.append(actionButton("解密证据", async () => {
      const generation = state.evidenceGeneration;
      const detail = await json(`/api/v1/agent-events/${encodeURIComponent(item.id)}/evidence`, { method: "POST" });
      if (!state.token || state.tab !== "agents" || generation !== state.evidenceGeneration) return;
      $("agent-detail-meta").textContent = `${item.node_id} · ${item.id} · 解密读取已记入操作审计`;
      $("agent-evidence-content").textContent = JSON.stringify(detail, null, 2);
      $("agent-event-detail").hidden = false;
      $("agent-event-detail").scrollIntoView({ behavior: "smooth", block: "nearest" });
    }));
    row.append(when, behavior, risk, reasons, evidence); $("agent-event-rows").append(row);
  }
}
async function loadAgentWorkspace() {
  if (siteAdministrator()) void loadAgentQuarantine();
  await Promise.all([loadAgentBaselines(), loadAgentEvents()]);
}
$("agent-node-filter").addEventListener("change", () => { state.agentOffset = 0; loadAgentEvents().catch((error) => notify(error.message, true)); });
$("agent-decision-filter").addEventListener("change", () => { state.agentOffset = 0; loadAgentEvents().catch((error) => notify(error.message, true)); });
$("agent-previous").addEventListener("click", () => { state.agentOffset = Math.max(0, state.agentOffset - 50); loadAgentEvents().catch((error) => notify(error.message, true)); });
$("agent-next").addEventListener("click", () => { state.agentOffset += 50; loadAgentEvents().catch((error) => notify(error.message, true)); });
$("cancel-agent-edit").addEventListener("click", resetAgentBaselineForm);
function clearAgentEvidence() { state.evidenceGeneration++; $("agent-event-detail").hidden = true; $("agent-evidence-content").textContent = ""; $("agent-detail-meta").textContent = ""; }
$("close-agent-evidence").addEventListener("click", clearAgentEvidence);
document.addEventListener("visibilitychange", () => { if (document.hidden) { clearEvidence(); clearSSHConnectionEvidence(); clearProvisioning(); $("approval-token").value = ""; $("connector-secret").value = ""; } });
onTask($("agent-baseline-form"), "submit", async (event) => {
  event.preventDefault();
  const button = event.currentTarget.querySelector("button[type=submit]"); button.disabled = true;
  try {
    const agentID = $("agent-id").value.trim();
    const payload = {
      node_id: $("agent-baseline-node").value,
      expected_version: Number($("agent-expected-version").value),
      allowed_actions: splitAgentValues($("agent-allowed-actions").value),
      resource_prefixes: splitAgentValues($("agent-resource-prefixes").value),
      decoy_prefixes: splitAgentValues($("agent-decoy-prefixes").value),
      max_actions_per_10m: Number($("agent-max-actions").value)
    };
    const path = state.agentEditRef ? `/api/v1/agent-baselines/refs/${encodeURIComponent(state.agentEditRef)}` : `/api/v1/agent-baselines/${encodeURIComponent(agentID)}`;
    await json(path, { method: "PUT", body: JSON.stringify(payload) });
    resetAgentBaselineForm();
    await loadAgentBaselines();
    notify("Agent 行为基线已保存，操作已审计。");
  } catch (error) { notify(error.message, true); }
  finally { button.disabled = false; }
});

const operationLabels={active:"已启用",pending_approval:"待审批",rejected:"已驳回",revoked:"已撤销",deleted:"已删除",pending:"等待重试",sending:"投递中",delivered:"已送达",canceled:"已停止投递",retraction_pending:"撤回待送达",retracted:"撤回通知已送达",retraction_failed:"撤回失败",dead_letter:"死信",replay_approval:"重放待审批",unknown:"未核查",benign:"正常误触",malicious:"恶意行为"};
const decoyOutcomeLabels = { resolved: "成功返回内容", unavailable: "资源不可用", suppressed: "策略暂停", unknown: "返回结果未知", metadata: "仅请求响应头" };
async function loadOperations(){
 const operationsToken=state.token;
 syncNodeSelect("decoy-node","选择节点");
 const [decoys,connectors]=await Promise.all([json("/api/v1/decoys"),json("/api/v1/connectors"),loadDeliveryPage()]);
 if(operationsToken!==state.token||state.tab!=="operations")return;
 $("decoy-list").replaceChildren();for(const item of decoys.items){
 const row=node("article",undefined,"compact-item"),body=node("div");row.dataset.decoyId=item.id;body.append(node("strong",item.label),node("code",item.locator),node("small",item.node_id+" · "+item.transport+" · v"+item.version+" · "+operationLabels[item.status]),node("small","正常误触 "+item.benign_hits+" · 恶意 "+item.malicious_hits+" · 未核查 "+item.unknown_hits+" · 已核查误触占已核查比例 "+(item.normal_touch_ratio==null?"—":(item.normal_touch_ratio*100).toFixed(1)+"%")));
 const counts=node("div",undefined,"decoy-result-counts");for(const [label,key] of [["访问尝试","hits"],["成功返回","resolved_hits"],["不可用","unavailable_hits"],["策略暂停","suppressed_hits"],["仅响应头","metadata_hits"],["结果未知","unknown_outcome_hits"],["生成链接","discovery_links"]]){const metric=node("span");metric.append(document.createTextNode(label+" "),node("strong",num(item[key]??0)));counts.append(metric);}body.append(counts);
 if(item.transport==="http"){body.append(node("small",item.discoverable?"发现路径已开启：目录 → 配置 → 诱饵":"发现路径未开启"));}
 const actions=node("div",undefined,"operations-actions");actions.append(actionButton("命中核查",()=>loadHits(item.id)));if(item.status!=="deleted"){for(const [text,action] of [["轮换","rotate"],["撤销","revoke"],["删除","delete"]]){actions.append(actionButton(text,async()=>{await json("/api/v1/decoys/"+item.id+(action==="delete"?"":"/"+action),{method:action==="delete"?"DELETE":"POST",body:JSON.stringify({expected_version:item.version})});await loadOperations();notify("诱饵生命周期已更新，历史证据保留。");}));}}
 if(item.transport==="http"&&item.status==="active")actions.append(actionButton(item.discoverable?"关闭发现路径":"开启发现路径",async()=>{await json("/api/v1/decoys/"+item.id+"/publication",{method:"PUT",body:JSON.stringify({discoverable:!item.discoverable,expected_version:item.publication_version})});await loadOperations();notify(item.discoverable?"发现路径已关闭；既有访问记录保留。":"发现路径已开启，新配置响应将包含当前地址。");}));
 row.append(body,actions);$("decoy-list").append(row);
 }
 if (state.operator) connectors.approver_configured = false;
 $("approval-token").closest("label").hidden = !connectors.approver_configured;
 $("approval-token").disabled = !connectors.approver_configured;
 $("approver-status").textContent=connectors.approver_configured?"也可使用独立审批令牌。":"请由独立审批员登录后在“待我审批”中处理。";
 renderNotificationRoutes(connectors);
}
const deliveryPages = { cursors: [""], next: "", request: 0 };
function resetDeliveryPage() {
  deliveryPages.request++;
  deliveryPages.cursors = [""];
  deliveryPages.next = "";
  $("delivery-counts").textContent = "";
  $("delivery-rows").replaceChildren();
  $("delivery-empty").hidden = true;
  $("delivery-page").textContent = "加载中";
  $("delivery-first").disabled = $("delivery-prev").disabled = $("delivery-next").disabled = true;
}
$("delivery-filter").addEventListener("change", () => {
  resetDeliveryPage();
  loadDeliveryPage().catch((error) => notify(error.message, true));
});
for (const [id, target] of [
  ["delivery-first", () => [""]],
  ["delivery-prev", () => deliveryPages.cursors.slice(0, -1)],
  ["delivery-next", () => [...deliveryPages.cursors, deliveryPages.next]]
]) {
  $(id).addEventListener("click", () => loadDeliveryPage(target()).catch((error) => notify(error.message, true)));
}
async function loadDeliveryPage(cursors = deliveryPages.cursors) {
  const request = ++deliveryPages.request;
  const query = new URLSearchParams({ limit: "50", status: $("delivery-filter").value, cursor: cursors.at(-1) });
  $("delivery-first").disabled = $("delivery-prev").disabled = $("delivery-next").disabled = true;
  try {
    const deliveries = await json("/api/v1/deliveries?" + query);
    if (request !== deliveryPages.request || state.tab !== "operations") return;
    deliveryPages.cursors = cursors;
    deliveryPages.next = deliveries.next_cursor || "";
    $("delivery-page").textContent = "第 " + num(cursors.length) + " 页";
    $("delivery-empty").hidden = deliveries.items.length !== 0;
    renderDeliveryPage(deliveries);
  } catch (error) {
    if (request !== deliveryPages.request || state.tab !== "operations") return;
    $("delivery-page").textContent = "加载失败";
    $("delivery-rows").replaceChildren();
    $("delivery-counts").textContent = "";
    $("delivery-empty").hidden = true;
    throw error;
  } finally {
    if (request === deliveryPages.request) {
      $("delivery-first").disabled = $("delivery-prev").disabled = deliveryPages.cursors.length === 1;
      $("delivery-next").disabled = !deliveryPages.next;
    }
  }
}
function appendDeliveryLease(parent,item) {
 const lease=item.lease;if(!lease)return;
 const labels={active:"读取时租约有效",expired:"读取时租约已到期",unverified:"租约状态未知"};
 parent.append(node("small",labels[lease.state]||labels.unverified));
 if(Number.isFinite(lease.deadline)&&lease.deadline>0)parent.append(node("small",fmtTime(lease.deadline)));
 if(/^[0-9a-f]{64}$/.test(lease.sha256||"")){const ref=node("code",lease.sha256.slice(0,12)+"…");ref.title=lease.sha256;parent.append(ref);}
}
function renderDeliveryPage(deliveries) {
 $("delivery-counts").textContent=Object.entries(deliveries.counts).map(([key,count])=>(operationLabels[key]||key)+" "+count).join(" · ")||"暂无外送事件。连接器获批后，新告警会自动进入队列。";
 $("delivery-rows").replaceChildren();for(const item of deliveries.items){const row=node("tr"),identity=node("td"),actions=node("td");identity.append(node("code",item.event_id),node("small",item.connector_id));
 queueReview.remember(row,item);
 appendHandoffDetail(identity,item);
 if(item.handoff&&!item.handoff.supersedes)actions.append(actionButton("下游签名状态",()=>openHandoffStatus(item)));
 if(item.event_count>1)identity.append(node("small",`聚合 ${num(item.event_count)} 条事件`));
 if(item.status==="dead_letter")actions.append(actionButton("申请重放",async()=>{await json("/api/v1/deliveries/"+encodeURIComponent(item.id)+"/replay",{method:"POST"});await loadOperations();}));
 if(item.status==="replay_approval" && !state.operator){for(const [label,action] of [["批准重放","replay"],["驳回重放","reject"]])actions.append(actionButton(label,async()=>{await approvalRequest("/api/v1/approvals/deliveries/"+encodeURIComponent(item.id)+"/"+action,{});await loadOperations();}));}
 if(!item.retraction_of&&!["canceled","retraction_pending","retracted","retraction_failed"].includes(item.status))actions.append(actionButton(item.status==="delivered"?"发送撤回通知":"撤销投递",async()=>{await json("/api/v1/deliveries/"+encodeURIComponent(item.id)+"/cancel",{method:"POST"});await loadOperations();}));
 const status=node("td",operationLabels[item.status]||item.status);appendDeliveryLease(status,item);
 row.append(identity,status,node("td",item.attempts+" / "+(item.status==="pending"?fmtTime(item.next_attempt):"—")),node("td",item.error_class||"—"),actions);$("delivery-rows").append(row);}
}
async function loadHits(id){const data=await json("/api/v1/decoys/"+id+"/hits");$("hit-detail").hidden=false;$("hit-list").replaceChildren();for(const item of data.items){const row=node("article",undefined,"compact-item"),body=node("div"),actions=node("div",undefined,"operations-actions");body.append(node("code",item.event_id),node("small",fmtTime(item.created)+" · v"+item.generation+" · "+operationLabels[item.disposition]),node("span",(decoyOutcomeLabels[item.outcome]||"返回结果未知")+(item.method?" · "+item.method:""),"badge"));for(const key of ["benign","malicious","unknown"])actions.append(actionButton(operationLabels[key],async()=>{await json("/api/v1/decoy-hits/"+item.event_id,{method:"PUT",body:JSON.stringify({disposition:key})});await loadHits(id);await loadOperations();}));row.append(body,actions);$("hit-list").append(row);}if(!data.items.length)$("hit-list").append(node("p","暂无访问尝试。","muted"));}
async function approvalRequest(path,body){const token=$("approval-token").value.trim();if(!token)throw new Error("请填写独立审批令牌。管理员令牌不能批准自己的外送配置。");try{return await json(path,{method:"POST",headers:{Authorization:"Bearer "+token},body:JSON.stringify(body)});}finally{$("approval-token").value="";}}
$("decoy-transport").addEventListener("change",()=>{const http=$("decoy-transport").value==="http";$("decoy-discoverable").disabled=!http;if(!http)$("decoy-discoverable").checked=false;});
onTask($("decoy-form"), "submit", async event=>{event.preventDefault();const button=event.currentTarget.querySelector("button");button.disabled=true;try{await json("/api/v1/decoys",{method:"POST",body:JSON.stringify({node_id:$("decoy-node").value,transport:$("decoy-transport").value,label:$("decoy-label").value,media_type:$("decoy-media").value,body:$("decoy-body").value,discoverable:$("decoy-transport").value==="http"&&$("decoy-discoverable").checked})});$("decoy-body").value="";$("decoy-discoverable").checked=false;await loadOperations();notify("受管诱饵已创建，发现设置已保存。");}catch(error){notify(error.message,true);}finally{button.disabled=false;}});
// operators.js will enable the configured sign-in methods after initialization.
updatePolicyControls();
