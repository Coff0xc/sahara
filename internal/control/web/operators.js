"use strict";

// The server independently authorizes every request. This view keeps
// irrelevant actions out of the operator's workspace.
const operatorRoles = {
  administrator: { title: "组织管理员", tabs: [
    "overview", "alerts", "sessions", "workflow", "aidecoy", "case-queue", "event-search",
    "nodes", "swarm", "automation", "scenarios", "operations", "policy", "sources", "agents", "audit",
    "ops-report", "queue-review", "operators", "defense", "ai-trials", "external-observations"
  ] },
  analyst:   { title: "调查员", tabs: ["alerts", "sessions", "workflow", "case-queue", "event-search", "defense", "external-observations"] },
  evidence:  { title: "证据员", tabs: ["sessions", "workflow", "aidecoy", "agents", "evidence-access"] },
  auditor:   { title: "审计员", tabs: ["audit", "operators", "ops-report", "queue-review", "defense", "ai-trials", "external-observations"] },
  publisher: { title: "发布员", tabs: ["scenarios"] },
  approver:  { title: "审批员", tabs: ["approvals", "queue-review", "defense"] }
};
const accountStatus = { active: "有效", suspended: "已停用", expired: "已到期", revoked: "已撤销", not_yet_valid: "尚未生效" };
const accountChanges = { create: "创建", rotate: "轮换密钥和口令", enroll: "登记组织账号", renew: "续期组织授权", role: "变更角色", suspend: "停用", resume: "恢复使用", revoke: "撤销" };
Object.assign(workspaceTitles, { "ai-trials": "AI 试验", defense: "防御验证", operators: "人员权限", approvals: "待我审批", "case-queue": "案件队列", "evidence-access": "取证申请" });
Object.assign(workspaceTitles, { "external-observations": "外部观测", "event-search": "事件检索", "ops-report": "运营报告", "queue-review": "死信复核" });
Object.assign(workspaceDescriptions, {
  "external-observations": "核对已授权脱敏来源、接纳范围、留存缺口及可独立引用的事件。",
  "ai-trials": "登记授权的正常任务，核对采集结果、签名报告与独立审核意见。",
  defense: "比较固定业务任务的权限与完成情况。离线结果、发布登记和现场复核分别记录。",
  "event-search": "按关键词、时间和来源筛选脱敏事件，定位相关会话。",
  "ops-report": "按站点时区选择天数或完整日、周、月。核对上期变化与缺失数据，下载中文或英文报告。",
  "queue-review": "按当前权限分开核对死信、隔离和待发记录。仅在打开、翻页或手动刷新时读取本中心。",
  "case-queue": "跟进案件分派、处理进度与协作记录。",
  operators: "查看个人账号的当前权限与本地变更历史。",
  approvals: "核对取证、通知接收方和重放请求，逐项决定是否批准。",
  "evidence-access": "查看当前会话的读取审批和有效期。"
});
Object.assign(labels, {
  operations_report_read: "查看运营报告",
  operator_login: "操作员登录", operator_sso_login: "组织账号登录", operator_logout: "操作员退出",
  operator_login_policy: "变更组织登录要求",
  operator_sessions_read: "查看有效登录", operator_termination_requested: "请求结束指定登录",
  operator_management_requested: "申请人员权限变更", operator_management_committed: "人员权限变更已提交",
  operator_management_confirmed: "确认人员权限变更", operator_management_refused: "人员权限变更被拒绝",
  operator_management_unconfirmed: "人员权限变更待核对",
  operator_denied: "权限拒绝", operator_session_requested: "操作员申请查看会话",
  evidence_requested: "申请读取证据", evidence_approved: "同意读取证据", evidence_rejected: "拒绝读取证据", evidence_revoked: "撤销读取权限"
});

let operatorLastInput = 0, operatorDeadline = 0, operatorIdle = 0, operatorBusy = false, operatorRequest = 0;
function syncOperatorPassword() {
  const personal = $("token").value.trim().startsWith("op1.");
  const input = $("operator-password");
  input.hidden = input.disabled = $("operator-password-label").hidden = !personal;
  input.required = personal;
  if (!personal) input.value = "";
}
$("token").addEventListener("input", syncOperatorPassword);
function operatorTabAllowed(tab) {
  if (state.enterprise) {
    return tab === "enterprise" || (tab === "approvals" && state.enterprise.review)
      || (tab === "evidence-access" && state.enterprise.request)
      || (tab === "event-search" && state.enterprise.investigate);
  }
  if (tab === "enterprise") return false;
  return state.operator ? operatorRoles[state.operator.role].tabs.includes(tab) : !["approvals", "evidence-access"].includes(tab);
}
function siteAdministrator() {
  return !state.operator || state.operator.role === "administrator";
}
function applyOperatorView(account) {
  state.operator = account;
  $("my-logins").hidden = !account;
  $("agent-gateway").hidden = !siteAdministrator();
  $("workspace").classList.toggle("named-user", Boolean(account));
  document.querySelectorAll(".nav-button").forEach(el => { el.hidden = !operatorTabAllowed(el.dataset.tab); });
  syncWorkspaceNavigation();
  for (const id of ["export", "source-rule-toggle", "contain-source", "release-source", "agent-baseline-form"]) $(id).hidden = !siteAdministrator();
  const noEvidence = account ? account.role !== "evidence" : state.requireEvidenceApproval;
  $("export-report").hidden = Boolean(account || state.requireEvidenceApproval);
  for (const id of ["source-read", "reveal-evidence"]) $(id).hidden = Boolean(noEvidence);
  $("source-read").textContent = account ? "按需读取 IP" : "重新读取 IP";
  $("source-address-note").textContent = noEvidence ? "当前角色仅查看匿名关联结果。" : "来源地址可能是代理或共享出口，不能直接确定人员身份。";
  $("operator-identity").textContent = account ? account.id + " · " + operatorRoles[account.role].title : "管理员已连接";
  $("operator-lifetime").textContent = account ? "最长至 " + new Date(operatorDeadline).toLocaleString("zh-CN") : "来源读取与处置均记录审计";
}

async function loginOperator(key) {
  const password = $("operator-password").value;
  $("operator-password").value = "";
  $("token").value = "";
  syncOperatorPassword();
  if (location.protocol !== "https:" && !["127.0.0.1", "localhost", "[::1]"].includes(location.hostname)) throw new Error("个人登录需要本机回环地址或 HTTPS。");
  const response = await fetch("/api/v1/operator/session", {
    method: "POST", cache: "no-store", redirect: "error", signal: AbortSignal.timeout(15000),
    headers: { Authorization: "Bearer " + key, "Content-Type": "application/json" }, body: JSON.stringify({password})
  });
  if (response.status === 429) throw new Error("登录请求过多，请稍后重试。");
  if (response.status === 503) throw new Error("账号库或审计暂不可用，请联系站点管理人员。");
  if (!response.ok) throw new Error("密钥、口令或账号状态无效，请确认后重试。");
  await enterOperatorWorkspace(await response.json());
}

async function enterOperatorWorkspace({session, token, idle_seconds, enterprise}) {
  const role = operatorRoles[session.account.role];
  if (!role || !token) throw new Error("无法确认账号权限。");
  operatorLastInput = Date.now();
  operatorDeadline = Date.parse(session.expires_at);
  operatorIdle = idle_seconds * 1000;
  state.token = token;
  state.enterprise = enterprise || null;
  applyOperatorView(session.account);
  if (state.enterprise) $("export").hidden = true;
  $("login").hidden = true;
  $("workspace").hidden = false;
  await openTab(state.enterprise ? "enterprise" : role.tabs[0]);
}

const oidcPath = "/api/v1/operator/oidc";
async function ssoPost(action) {
  const response = await fetch(oidcPath + "/" + action, {
    method: "POST", headers: { "X-Sahara-Login": "oidc" },
    credentials: "same-origin", cache: "no-store", redirect: "error", signal: AbortSignal.timeout(15000)
  });
  if (!response.ok) throw new Error();
  return response.json();
}

const ssoLogin = $("sso-login");
let organizationRequired = false;
function showLoginOptions(enabled, required) {
  organizationRequired = required;
  const form = $("login-form"), submit = form.querySelector("button[type=submit]");
  form.setAttribute("aria-busy", "false");
  submit.textContent = "连接控制台";
  $("token").value = "";
  syncOperatorPassword();
  form.querySelector("label[for=token]").hidden = required;
  $("token").disabled = $("token").hidden = submit.disabled = submit.hidden = required;
  $("login-hint").textContent = required
    ? enabled ? "本站只允许组织账号登录。请在组织身份平台完成多因素验证。" : "本站只允许组织账号登录。请使用管理员登记的控制台 HTTPS 地址。"
    : "使用个人密钥和口令，或站点管理令牌登录。";
  ssoLogin.hidden = !enabled;
}
ssoLogin.addEventListener("click", async event => {
  event.preventDefault();
  const button = $("login-form").querySelector("button[type=submit]");
  if (ssoLogin.hidden || state.token || (button.disabled && !button.hidden)) return;
  ssoLogin.hidden = button.disabled = true;
  $("token").value = "";
  syncOperatorPassword();
  $("login-error").textContent = "";
  try {
    const {url} = await ssoPost("start");
    const target = new URL(url);
    if (target.protocol !== "https:" || target.username || target.password) throw new Error();
    location.assign(target.href);
  } catch {
    $("login-error").textContent = "无法开始组织登录，请稍后重试。";
    ssoLogin.hidden = false;
    button.disabled = button.hidden;
  }
});

async function initializeSSO() {
  if (location.protocol !== "https:") {
    showLoginOptions(false, false);
    return;
  }
  const response = await fetch(oidcPath, { cache: "no-store", redirect: "error", signal: AbortSignal.timeout(5000) });
  if (!response.ok) throw new Error();
  const modes = await response.json();
  if (typeof modes.enabled !== "boolean" || ("required" in modes && typeof modes.required !== "boolean")) throw new Error();
  showLoginOptions(modes.enabled, modes.required === true);
  const complete = location.hash === "#sso-complete";
  const failed = location.hash === "#sso-failed";
  const button = $("login-form").querySelector("button[type=submit]");
  if (complete || failed) {
    history.replaceState(null, "", "/");
    ssoLogin.hidden = button.disabled = true;
    try {
      if (failed) throw new Error();
      await enterOperatorWorkspace(await ssoPost("complete"));
    } catch {
      $("login-error").textContent = "组织登录未完成。请检查账号授权和多因素验证，或联系站点管理员。";
    } finally { button.disabled = button.hidden; ssoLogin.hidden = !modes.enabled; }
  }
}
initializeSSO().catch(() => {
  ssoLogin.hidden = true;
  $("login-form").setAttribute("aria-busy", "false");
  $("login-hint").textContent = "无法确认本站登录方式。请核对控制台地址和网络后刷新页面。";
});

function resetOperatorView() {
  state.enterprise = null;
  if (typeof clearWalkthrough === "function") clearWalkthrough();
  $("my-logins").hidden = true;
  $("operator-logins").close();
  clearLoginList();
  state.requireEvidenceApproval = false;
  if (typeof aiTrials !== "undefined") aiTrials.clear();
  if (typeof externalObservations !== "undefined") externalObservations.clear();
  if (typeof defense !== "undefined") defense.clear();
  if (typeof clearCaseQueue === "function") clearCaseQueue();
  if (typeof clearEventSearch === "function") clearEventSearch();
  if (typeof clearOpsReport === "function") clearOpsReport();
  operatorRequest++;
  pendingManagedOperators.clear();
  state.operator = null;
  $("operator-password").value = "";
  syncOperatorPassword();
  for (const id of ["operator-rows", "operator-changes", "approval-rows", "access-rows", "evidence-approval-rows"]) $(id).replaceChildren();
  $("evidence-request").close();
  $("operator-history").hidden = true;
}
async function endOperatorSession(token) {
  $("login-form").querySelector("button[type=submit]").disabled = true;
  try {
    const res = await fetch("/api/v1/operator/session", {
      method: "DELETE", headers: { Authorization: "Bearer " + token }, keepalive: true,
      cache: "no-store", redirect: "error", signal: AbortSignal.timeout(4000)
    });
    if (!res.ok && res.status !== 401) throw new Error();
    location.reload();
  } catch {
    $("login-error").textContent = "本页已退出，无法确认服务端注销或审计。请联系管理员停用账号，并刷新本页。";
  }
}
for (const name of ["keydown", "pointerdown", "wheel", "touchstart"]) {
  document.addEventListener(name, () => {
    if (state.operator) {
      if (Date.now() - operatorLastInput >= operatorIdle || Date.now() >= operatorDeadline) $("logout").click();
      else operatorLastInput = Date.now();
    }
  }, {passive: true});
}

async function checkOperatorSession() {
  if (!state.operator || operatorBusy) return;
  if (Date.now() >= operatorDeadline || Date.now() - operatorLastInput >= operatorIdle) {
    $("logout").click();
    return;
  }
  if (document.hidden) return;
  operatorBusy = true;
  try { await json("/api/v1/operator/session"); }
  catch (error) { if (state.operator) notify("暂时无法确认会话状态，请检查连接。", true); }
  finally { operatorBusy = false; }
}
setInterval(checkOperatorSession, 30000);
document.addEventListener("visibilitychange", checkOperatorSession);
window.addEventListener("pageshow", event => { if (event.persisted && state.operator) location.reload(); });

function accountCells(values) {
  const row = node("tr");
  for (const value of values) row.append(node("td", value));
  return row;
}
async function showOperatorHistory(id) {
  const generation = ++operatorRequest;
  $("operator-history").hidden = true;
  const {items} = await json("/api/v1/operators/" + encodeURIComponent(id) + "/history");
  if (state.tab !== "operators" || generation !== operatorRequest) return;
  $("operator-changes").replaceChildren(...items.slice().reverse().map(item => accountCells([
    item.revision, fmtTime(item.changed_at), accountChanges[item.action], operatorRoles[item.role].title, accountStatus[item.status],
    item.management ? item.management.manager_id + " · r" + item.management.manager_revision : consoleText("本机所有者", "Local owner")
  ])));
  $("operator-history-name").textContent = id + " · 变更历史已校验";
  $("operator-history").hidden = false;
  $("operator-history-close").focus();
}
$("operator-history-close").addEventListener("click", () => { operatorRequest++; $("operator-history").hidden = true; });

// A shared owner credential or a directory-scoped site grant never receives
// these controls. The server independently enforces the same boundaries.
const pendingManagedOperators = new Map();
function canManageOperators() {
  return state.operator?.role === "administrator" && state.operator.login === "oidc" && !state.enterprise;
}
function canManageOperator(item) {
  return canManageOperators() && item.id !== state.operator.id && item.role !== "administrator" && item.status !== "revoked";
}
function managedActionText(action) {
  return ({role: consoleText("变更角色", "Change role"), suspend: consoleText("停用", "Suspend"),
    resume: consoleText("恢复使用", "Resume"), revoke: consoleText("撤销", "Revoke")})[action];
}
async function executeManagedOperator(attempt) {
  if (!canManageOperators() || state.operator.id !== attempt.manager || state.operator.revision !== attempt.managerRevision) return;
  try {
    const outcome = await json("/api/v1/operators/" + encodeURIComponent(attempt.id) + "/change", {
      method: "POST", body: JSON.stringify(attempt.body)
    });
    if (outcome.change?.management?.request_id !== attempt.body.request_id || outcome.current?.id !== attempt.id) throw new Error();
    if (outcome.control_audit_status === "recorded") {
      pendingManagedOperators.delete(attempt.id);
      notify(consoleText("账号变更及审计已核对。", "Account change and audit verified."));
    } else if (outcome.control_audit_status === "registry_committed_control_pending") {
      attempt.committed = true;
      notify(consoleText("账号变更已提交，控制审计待对账。请核对本次记录。", "Account change committed, control audit pending. Verify the same request."), true);
    } else throw new Error();
  } catch (error) {
    if (!canManageOperators() || state.operator.id !== attempt.manager || state.operator.revision !== attempt.managerRevision) return;
    if ([403, 409, 422].includes(error.status)) {
      // A stale grant may also refuse a previously sent operation. Do not
      // infer that an earlier ambiguous request failed to commit.
      pendingManagedOperators.delete(attempt.id);
      notify(consoleText("当前请求已拒绝，请刷新并核对已签名变更历史。", "Request refused. Refresh and check signed change history."), true);
    } else {
      notify(consoleText("暂未确认本次变更，请核对同一请求，避免重复提交。", "Change outcome unconfirmed. Verify the same request before submitting another."), true);
    }
  }
  if (state.tab === "operators" && state.token) await loadOperatorPage();
}
async function requestManagedOperator(item, action, role = "") {
  if (!canManageOperator(item) || pendingManagedOperators.has(item.id)) return;
  if (action === "role" && (!operatorRoles[role] || role === item.role || role === "administrator")) {
    notify(consoleText("请选择新的业务角色。", "Select a new operational role."), true);
    return;
  }
  const description = managedActionText(action) + (role ? " → " + operatorRoles[role].title : "");
  if (!confirm(consoleText("确认以下账号变更？", "Confirm account change?") + "\n" + item.id + " · r" + item.revision + "\n" + description + "\n" +
    consoleText("变更成功后，旧授权修订的登录失效。", "Existing sessions under the previous grant expire after the change."))) return;
  const body = {request_id: crypto.randomUUID(), action, expected_revision: item.revision};
  if (action === "role") body.role = role;
  const attempt = {id:item.id, manager:state.operator.id, managerRevision:state.operator.revision, body, committed:false};
  pendingManagedOperators.set(item.id, attempt);
  await executeManagedOperator(attempt);
}
function appendManagedOperatorActions(detail, item) {
  if (!canManageOperators()) return;
  const pending = pendingManagedOperators.get(item.id);
  if (pending) {
    detail.append(node("small", pending.committed ? consoleText("审计待对账", "Audit pending") : consoleText("结果待核对", "Outcome unconfirmed")),
      actionButton(consoleText("核对同一请求", "Verify same request"), () => executeManagedOperator(pending)));
    return;
  }
  if (!canManageOperator(item)) return;
  if (item.status === "active") detail.append(actionButton(managedActionText("suspend"), () => requestManagedOperator(item, "suspend")));
  if (item.status === "suspended" && item.expires_at * 1000 > Date.now()) detail.append(actionButton(managedActionText("resume"), () => requestManagedOperator(item, "resume")));
  if (item.status === "active" || item.status === "suspended") {
    const select = node("select"); select.setAttribute("aria-label", consoleText("新业务角色", "New operational role"));
    select.append(new Option(consoleText("选择业务角色", "Choose role"), ""));
    for (const role of ["analyst", "evidence", "publisher", "auditor", "approver"]) {
      if (role !== item.role) select.append(new Option(operatorRoles[role].title, role));
    }
    detail.append(select, actionButton(managedActionText("role"), () => requestManagedOperator(item, "role", select.value)));
  }
  detail.append(actionButton(managedActionText("revoke"), () => requestManagedOperator(item, "revoke")));
}

let loginListVersion = 0, loginListOwner = null;
function clearLoginList() {
  loginListVersion++;
  loginListOwner = null;
  $("login-list").replaceChildren();
  $("login-list-title").textContent = "";
  $("login-list-info").textContent = "";
  $("login-list-end").hidden = true;
  $("login-list-end").onclick = null;
}
function loginListVisible(version) {
  return version === loginListVersion && $("operator-logins").open && Boolean(state.token);
}
async function showLoginList(id = "", status = "") {
  const version = ++loginListVersion;
  loginListOwner = id;
  const path = id ? "/api/v1/operators/" + encodeURIComponent(id) + "/sessions" : "/api/v1/operator/sessions";
  const canEnd = !id || siteAdministrator();
  const dialog = $("operator-logins");
  $("login-list-title").textContent = id ? id + " · 有效登录" : "我的登录";
  $("login-list-info").textContent = "正在核对登录信息…";
  $("login-list").replaceChildren();
  $("login-list-end").hidden = true;
  $("login-list-end").onclick = null;
  $("login-list-reload").disabled = false;
  if (!dialog.open) dialog.showModal();
  const when = time => new Date(time).toLocaleString("zh-CN", { hour12:false });
  try {
    const {items, current, revision, idle_seconds} = await json(path);
    if (!loginListVisible(version)) return;
    const other = items.filter(item => item.reference !== current);
    const end = async selected => {
      if (!canEnd || !loginListVisible(version) || !selected.length) return;
      const target = id || state.operator.id;
      const scope = selected.length === 1 ? when(selected[0].started_at) + " 建立的登录" : "所列的 " + selected.length + " 次登录";
      if (!confirm("结束 " + target + " 的" + scope + "？")) return;
      for (const b of dialog.querySelectorAll("button:not(#login-list-close)")) b.disabled = true;
      try {
        const {ended} = await json(path + "/revoke", {method:"POST", body:JSON.stringify({
          revision, references:selected.map(item => item.reference)
        })});
        if (loginListVisible(version)) await showLoginList(id, "已结束 " + ended + " 次登录。");
      } catch (error) {
        if (!loginListVisible(version)) return;
        $("login-list-info").textContent = "无法确认是否已退出，请刷新核对。";
        $("login-list-reload").disabled = false;
      }
    };
    $("login-list-info").textContent = status + (items.length ? "当前共有 " + items.length + " 次有效登录。" : "该账号当前没有有效登录。") +
      (canEnd ? "" : "你拥有只读权限。");
    for (const item of items) {
      const li = node("li"), info = node("div"), here = current === item.reference;
      const expiry = Math.min(Date.parse(item.expires_at), Date.parse(item.last_used_at) + idle_seconds * 1000);
      info.append(node("strong", (here ? "本次登录" : "登录") + " · " + when(item.started_at)),
        node("small", (item.account.login === "oidc" ? "组织账号" : "个人密钥与口令") + " · 编号 " + item.reference.slice(-8)),
        node("small", "上次请求 " + when(item.last_used_at)), node("small", "如无新请求，将于 " + when(expiry) + " 失效"));
      li.append(info);
      if (canEnd && !here) li.append(actionButton("结束登录", () => end([item])));
      $("login-list").append(li);
    }
    if (canEnd && other.length > 1) {
      const endAll = $("login-list-end");
      endAll.textContent = current ? "结束其他登录" : "结束所列登录";
      endAll.disabled = endAll.hidden = false;
      endAll.onclick = () => end(other);
    }
  } catch (error) {
    if (loginListVisible(version)) $("login-list-info").textContent = "无法读取有效登录，请刷新并确认账号状态。";
  }
}
$("my-logins").addEventListener("click", () => showLoginList());
$("login-list-reload").addEventListener("click", () => { if (loginListOwner !== null) showLoginList(loginListOwner); });
$("login-list-close").addEventListener("click", () => $("operator-logins").close());
$("operator-logins").addEventListener("close", () => { if (!$("operator-logins").open) clearLoginList(); });

function approvalRow(item, connector) {
  const object = connector ? notificationDescription(item) :
    "连接器 " + item.connector_id + " · " + item.event_id + " · 第 " + item.attempts + " 次尝试";
  const row = accountCells([connector ? "连接器" : "重放", object, fmtTime(item.updated)]);
  if (!connector) queueReview.remember(row,item);
  const actions = node("td");
  for (const [name, action] of [["批准", connector ? "approve" : "replay"], ["驳回", "reject"]]) {
    actions.append(actionButton(name, async () => {
      if (!confirm(name + "以下申请？\n" + object)) return;
      const path = "/api/v1/approvals/" + (connector ? "connectors/" : "deliveries/") + encodeURIComponent(item.id) + "/" + action;
      await json(path, {method:"POST", ...(connector ? {body: JSON.stringify({expected_version: item.version})} : {})});
      await loadOperatorPage();
      notify("决定已记录。实际送达状态由投递记录确认。");
    }));
  }
  row.append(actions);
  return row;
}
const accessKind = { session: "会话证据", source: "来源地址", ssh: "SSH 连接", ai: "AI 请求", agent: "内部代理" };
const accessReason = { triage: "告警核实", case_review: "案件复核", integrity_check: "证据完整性检查" };
const accessState = { pending: "等待审批", approved: "已批准", rejected: "已驳回", revoked: "已撤销" };
let pendingEvidence = null;
function offerEvidenceRequest(detail) {
  const dialog = $("evidence-request");
  if (state.operator?.role !== "evidence" || document.hidden || dialog.open) return;
  pendingEvidence = {resource: detail.resource, object_id: detail.object_id};
  $("access-object").textContent = accessKind[detail.resource] + " · " + detail.object_id;
  $("access-purpose").value = "triage";
  dialog.showModal();
}
$("access-cancel").addEventListener("click", () => $("evidence-request").close());
$("evidence-request").addEventListener("close", () => { pendingEvidence = null; $("access-object").textContent = ""; });
onTask($("evidence-request-form"), "submit", async event => {
  event.preventDefault();
  if (!pendingEvidence || state.operator?.role !== "evidence") return;
  const input = {...pendingEvidence, reason: $("access-purpose").value};
  $("access-submit").disabled = true;
  try {
    const data = await json("/api/v1/evidence-requests", {method:"POST", body:JSON.stringify(input)});
    notify("取证申请 · " + accessState[data.state] + "。请在取证申请中查看进度。");
  } catch (error) { notify(error.message, true); }
  finally { $("access-submit").disabled = false; $("evidence-request").close(); }
});
function evidenceApprovalRow(item) {
  const subject = accessKind[item.resource] + " · " + item.object_id;
  const row = accountCells([item.requester, subject, accessReason[item.reason], fmtTime(item.expires_at)]);
  const decisions = node("td");
  const actions = item.state === "pending" ? [["批准", "approve"], ["驳回", "reject"]] : [["撤销授权", "revoke"]];
  for (const [text, action] of actions) {
    const button = actionButton(text, async () => {
      if (!confirm(text + "以下申请？\n" + item.requester + "\n" + subject + "\n" + accessReason[item.reason])) return;
      await json("/api/v1/approvals/evidence/" + item.id + "/" + action, {method:"POST", body: JSON.stringify({expected_version:item.version})});
      await loadOperatorPage();
      notify("审批决定已记录。");
    });
    button.dataset.decision = action;
    decisions.append(button);
  }
  row.append(decisions);
  return row;
}
async function loadOperatorPage() {
  const tab = state.tab, generation = ++operatorRequest;
  if (tab === "approvals") {
    $("evidence-approval-rows").replaceChildren();
    $("evidence-approval-summary").textContent = "正在读取…";
    $("approval-rows").replaceChildren();
    $("approval-summary").textContent = "正在读取…";
    const evidence = await json("/api/v1/approvals/evidence");
    if (tab !== state.tab || generation !== operatorRequest) return;
    $("evidence-approval-summary").textContent = "待审批 " + evidence.items.filter(item => item.state === "pending").length + " 条，生效中 " + evidence.items.filter(item => item.state === "approved").length + " 条。";
    for (const item of evidence.items) $("evidence-approval-rows").append(evidenceApprovalRow(item));
    if (state.enterprise) {
      $("approval-summary").textContent = consoleText("本站仅开放取证审批。", "Only evidence review is enabled at this site.");
      return;
    }
    const {items, deliveries} = await json("/api/v1/approvals");
    if (tab !== state.tab || generation !== operatorRequest) return;
    $("approval-summary").textContent = "待审批连接器 " + items.length + " 个，本页重放申请 " + deliveries.length + " 条。";
    for (const item of items) $("approval-rows").append(approvalRow(item, true));
    for (const item of deliveries) $("approval-rows").append(approvalRow(item, false));
  } else if (tab === "evidence-access") {
    $("access-rows").replaceChildren();
    $("access-summary").textContent = "正在读取…";
    const {items} = await json("/api/v1/evidence-requests");
    if (tab !== state.tab || generation !== operatorRequest) return;
    $("access-summary").textContent = items.length ? "共 " + items.length + " 条，已过期申请不再显示。" : "当前没有有效期内的申请。";
    for (const item of items) $("access-rows").append(accountCells([accessKind[item.resource] + " · " + item.object_id,
      accessReason[item.reason], fmtTime(item.requested_at), fmtTime(item.expires_at), accessState[item.state]]));
  } else if (tab === "operators") {
    $("operator-history").hidden = true;
    $("operator-rows").replaceChildren();
    $("operator-summary").textContent = "正在核验账号记录…";
    const {items, limit} = await json("/api/v1/operators");
    if (tab !== state.tab || generation !== operatorRequest) return;
    $("operator-management-note").textContent = canManageOperators() ? consoleText(
      "具名组织管理员可停用、恢复、撤销及调整现有业务账号角色。创建、管理员授权和密钥轮换由本机所有者处理。",
      "Named organizational administrators can suspend, resume, revoke and change roles of existing operational accounts. Creation, administrator grants and key rotation remain local owner operations.") : consoleText(
      "由站点所有者在控制主机管理账号。此页按当前身份显示有效授权和签名历史。",
      "Site owners manage accounts on the control host. This page shows current access and signed history.");
    $("operator-summary").textContent = "有效授权 " + items.filter(item => item.status === "active").length + " 人，累计 " + items.length + " / " + limit + " 个账号，含已撤销。" +
      (organizationRequired ? "本站仅允许组织登录，保留的本地账号不能登录。" : "");
    for (const item of items) {
      const method = item.login === "oidc" ? "组织账号" : organizationRequired ? "本地登录已关闭" : "个人密钥与口令";
      const row = accountCells([item.id, method, operatorRoles[item.role].title, accountStatus[item.status], fmtTime(item.expires_at), item.revision]);
      const detail = node("td");
      detail.append(actionButton("查看历史", () => showOperatorHistory(item.id)));
      if (item.status === "active") detail.append(actionButton("有效登录", () => showLoginList(item.id)));
      appendManagedOperatorActions(detail,item);
      row.append(detail);
      $("operator-rows").append(row);
    }
  }
}
onTask($("refresh"), "click", () => {
  if (state.tab === "case-queue") return loadCaseQueue().catch(error => notify(error.message, true));
  if (state.tab === "event-search") return refreshEventSearch().catch(error => notify(error.message, true));
  if (state.tab === "ops-report") return loadOpsReport().catch(error => notify(error.message, true));
  if (["operators", "approvals", "evidence-access"].includes(state.tab)) return loadOperatorPage().catch(error => notify(error.message, true));
});
