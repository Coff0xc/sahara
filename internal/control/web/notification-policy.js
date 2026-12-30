"use strict";

const routeKinds = { "alert.raised": "告警", "agent.assessment": "Agent 评估", "decoy.hit": "蜜标命中" };
const routeChoices = { "alert.raised": "route-alert", "agent.assessment": "route-agent", "decoy.hit": "route-decoy" };
const routeOutcomes = {
  filtered_kind:"未选类别", below_threshold:"低于门槛", muted:"已静默", invalid_route:"策略异常",
  aggregated:"已合并", omitted_capacity:"队列已满", individual:"逐条投递",
  mail_accepted:"中继接收", mail_temporary:"暂时拒收", mail_rejected:"永久拒收", mail_recipient_rejected:"收件地址拒收",
  mail_transport:"连接失败", mail_tls:"TLS 失败", mail_certificate:"证书拒绝", mail_auth:"认证失败",
  mail_receipt_unknown:"接收结果待核查", mail_payload_invalid:"摘要异常",
  wecom_accepted:"机器人接口接收", wecom_busy:"服务繁忙", wecom_limited:"触发限流",
  wecom_rejected:"明确拒绝", wecom_receipt_unknown:"接收结果待核查",
  handoff_accepted:"确认接收", handoff_unconfirmed:"未确认", handoff_retry:"已安排重试", handoff_rejected:"明确拒绝",
  handoff_correction_accepted:"确认收到更正", handoff_correction_unconfirmed:"更正未确认"
};
let routeEdit = null, routeGeneration = 0, routePreviewRequest = 0;
const privateTemplates=["email","ticket","soar"];
const wecomConnectorID="7ad82790-1951-4f61-b044-09defdb0caae";
const singleRouteTemplates=[...privateTemplates,"wecom"];
let privateProfiles={}, profileRoutes=new Set();

let handoffStatusGeneration = 0, handoffStatusSelection = null;
const handoffStatusNames = {unknown:"未知",opened:"已打开",in_progress:"处理中",awaiting_approval:"等待批准",approved:"已批准",denied:"已拒绝",completed:"已完成",failed:"失败",closed:"已关闭"};
function clearHandoffStatus() {
  ++handoffStatusGeneration;
  handoffStatusSelection = null;
  const dialog = $("handoff-status-dialog");
  if (dialog.open) dialog.close();
  $("handoff-status-view").replaceChildren();
  $("handoff-status-feedback").textContent = "";
  $("handoff-status-file").value = "";
  $("handoff-status-file").disabled = true;
  $("handoff-status-submit").disabled = true;
}
function handoffStatusCurrent(selection) {
  return selection === handoffStatusSelection && selection.generation === handoffStatusGeneration &&
    state.token === selection.token && state.tab === "operations" && $("handoff-status-dialog").open && !document.hidden;
}
function renderHandoffStatus(selection, result) {
  if (!handoffStatusCurrent(selection)) return;
  const view = $("handoff-status-view");
  view.replaceChildren(node("p", "接收方状态 · " + (handoffStatusNames[result.reported_state] || "未知")));
  if (result.authenticated_receipt) {
    view.append(node("p", result.current_profile ? "接收方签名已核验" : "历史签名已核验 · 配置已失效"),
      node("p", "接收方编号 · " + result.external_reference),
      node("p", "修订 " + result.revision + " · " + fmtTime(result.observed_at)),
      node("code", result.receipt_sha256));
  } else {
    view.append(node("p", "暂无经签名的下游状态。"));
  }
  selection.canSubmit = Boolean(result.current_profile && result.accepted_receipt_sha256);
  $("handoff-status-file").disabled = !selection.canSubmit;
  $("handoff-status-submit").disabled = !selection.canSubmit;
}
async function openHandoffStatus(item) {
  if (!item.handoff || item.handoff.supersedes || !state.token || state.tab !== "operations") return;
  clearHandoffStatus();
  const selection = {generation:handoffStatusGeneration,token:state.token,path:"/api/v1/deliveries/"+encodeURIComponent(item.id)+"/handoff-status",canSubmit:false};
  handoffStatusSelection = selection;
  $("handoff-status-dialog").showModal();
  $("handoff-status-feedback").textContent = "正在读取签名状态…";
  try {
    const result = await json(selection.path);
    if (!handoffStatusCurrent(selection)) return;
    renderHandoffStatus(selection,result);
    $("handoff-status-feedback").textContent = "";
  } catch (error) { if (handoffStatusCurrent(selection)) $("handoff-status-feedback").textContent=error.message; }
}
onTask($("handoff-status-submit"), "click", async () => {
  const selection=handoffStatusSelection, file=$("handoff-status-file").files[0];
  if (!selection || !handoffStatusCurrent(selection) || !selection.canSubmit) return;
  if (!file || file.size < 1 || file.size > 4096) { $("handoff-status-feedback").textContent="请选择不超过 4 KiB 的签名 JSON 文件。"; return; }
  $("handoff-status-submit").disabled=true;
  try {
    const body=await file.text();
    if (!handoffStatusCurrent(selection)) return;
    const result=await json(selection.path,{method:"POST",body});
    if (!handoffStatusCurrent(selection)) return;
    renderHandoffStatus(selection,result);
    $("handoff-status-feedback").textContent="签名状态已登记。";
  } catch(error) {
    if (handoffStatusCurrent(selection)) $("handoff-status-feedback").textContent=error.message;
  } finally {
    if (handoffStatusCurrent(selection)) { $("handoff-status-file").value=""; $("handoff-status-submit").disabled=!selection.canSubmit; }
  }
});
$("handoff-status-close").addEventListener("click",clearHandoffStatus);
$("handoff-status-dialog").addEventListener("close",()=>{if (!$("handoff-status-dialog").open) clearHandoffStatus();});

function appendHandoffDetail(cell,item) {
  if (item.error_class==="wecom_receipt_unknown") cell.append(node("small","企业微信回执不明，已停止自动重试。请先在群内核对，重放可能重复。"));
  if (item.error_class==="wecom_rejected") cell.append(node("small","请核实机器人是否可用及群组权限。"));
  if (item.error_class==="wecom_limited") cell.append(node("small","企业微信通知受到限流。可按时间窗口合并通知。"));
  const h=item.handoff;
  if (!h) return;
  const channel=h.channel==="ticket" ? "工单" : "SOAR";
  cell.append(node("small",channel+"交接 · "+h.handoff_key),node("small","事件键 · "+h.event_key));
  if (h.supersedes) cell.append(node("small","更正原交接 · "+h.supersedes));
  if (item.status==="delivered") cell.append(node("small","接收端已签收，处置进度未知。"));
  if (item.error_class==="handoff_unconfirmed") cell.append(node("small","未确认接收，请按交接编号核对后再申请重放。"));
  if (item.error_class==="handoff_rejected") cell.append(node("small","接收端签名拒绝。"));
}

function routeSummary(p) {
  if (!p) return "兼容格式 v1 · 全部类别 · 蜜标每 30 秒合并 · 其他逐条投递";
  const formats={slack:"Slack 文本",wecom:"企业微信（群机器人）",teams_card:"Teams 卡片（签名网关）",webhook:"Webhook v2",email:"电子邮件（仅确认中继接收）",
    ticket:"工单交接（仅确认签收）",soar:"SOAR 交接（仅确认签收）"};
  const parts = [formats[p.template], p.kinds.map(k => routeKinds[k]).join("、")];
  if (p.kinds.includes("alert.raised")) parts.push(p.minimum_severity === "high" ? "仅高危" : "中危及以上");
  if (p.kinds.includes("agent.assessment")) parts.push("Agent ≥ " + p.minimum_agent_risk);
  parts.push(p.window_seconds ? "每 " + p.window_seconds + " 秒合并" : "逐条投递");
  if (p.mute_from) parts.push("静默 " + fmtTime(p.mute_from) + " 至 " + fmtTime(p.mute_until));
  return parts.join(" · ");
}

function notificationDescription(item) {
  return [item.label, item.url, "版本 " + item.version,
    item.unavailable ? "配置不可用，请驳回或重新提交" : routeSummary(item.policy),
    routeFingerprint(item)].filter(Boolean).join(" · ");
}
function routeFingerprint(item) {
  return item.destination_sha256 && (privateTemplates.includes(item.policy?.template) ? "中继配置指纹 " : "地址 SHA-256 ") + item.destination_sha256;
}

function renderNotificationRoutes(connectors) {
  privateProfiles={...connectors.handoffs,email:connectors.mail?.configured ? connectors.mail : null};
  profileRoutes=new Set(connectors.items.map(item=>item.id));
  updateRouteFields();
  const list = $("connector-list");
  list.replaceChildren();
  for (const item of connectors.items) {
    const row = node("article", undefined, "compact-item");
    const body = node("div"), actions = node("div", undefined, "operations-actions");
    body.append(node("strong", item.label + " · " + operationLabels[item.status] + " · v" + item.version),
      node("small",item.url),node("small",item.unavailable ? "配置不可用，请重新提交。" : routeSummary(item.policy)));
    if (item.destination_sha256) body.append(node("small",routeFingerprint(item)));
    if (item.legacy_storage) body.append(node("small","旧存储格式，重新提交可加密保存完整路径。"));
    if (item.outcomes) body.append(node("small","本连接器跨版本累计 · " +
      Object.entries(item.outcomes).map(([key,count]) => (routeOutcomes[key] || key) + " " + num(count)).join(" · ")));
    actions.append(actionButton("编辑并重新审批", () => editNotificationRoute(item)));
    if (item.status === "pending_approval" && connectors.approver_configured) {
      for (const [label,action] of [["批准","approve"],["驳回","reject"]]) {
        if (action === "approve" && item.unavailable) continue;
        actions.append(actionButton(label,async () => {
          if (!confirm(label + "此申请？\n" + notificationDescription(item))) { $("approval-token").value=""; return; }
          await approvalRequest("/api/v1/approvals/connectors/" + item.id + "/" + action,{expected_version:item.version});
          await loadOperations();
        }));
      }
    }
    if (item.status !== "revoked") actions.append(actionButton("撤销连接器", async () => {
      if (!confirm("撤销后将停止新通知并取消尚未完成的投递，已送达的消息不受影响。确认撤销 " + item.label + "？")) return;
      await json("/api/v1/connectors/" + item.id + "/revoke",{method:"POST",body:JSON.stringify({expected_version:item.version})});
      await loadOperations();
    }));
    row.append(body,actions);
    list.append(row);
  }
}

function clearRouteSecrets() {
  $("approval-token").value = $("connector-url").value = $("connector-secret").value = "";
}
function clearRoutePreview() {
  routePreviewRequest++;
  $("route-examples").replaceChildren();
  $("route-preview").disabled=false;
  $("route-summary").textContent="预览只使用固定样例，无需地址或密钥。";
}
function updateRouteFields() {
  const template=$("route-template").value;
  const slack=template==="slack", email=template==="email", wecom=template==="wecom";
  const fixed=privateTemplates.includes(template);
  $("route-secret-label").textContent=wecom ? "群机器人的 key" : "HMAC 签名密钥";
  $("connector-secret").minLength=wecom ? 36 : 32;
  $("connector-secret").placeholder=wecom ? "仅填 key 值，不含网址" : "32 至 256 字节";
  $("route-secret").hidden = $("connector-secret").disabled = slack || fixed;
  $("connector-secret").required = !slack && !fixed;
  $("route-address").hidden = $("connector-url").disabled = fixed || wecom;
  $("connector-url").required = !(fixed || wecom);
  $("route-template").disabled = singleRouteTemplates.includes(routeEdit?.policy?.template);
  for (const option of $("route-template").options) {
    option.disabled=!!routeEdit && !$("route-template").disabled && singleRouteTemplates.includes(option.value);
  }
  const panel=$("route-mail");
  panel.hidden=!fixed;
  panel.replaceChildren();
  if (fixed) {
    const profile=privateProfiles[template];
    if (profile) {
      panel.append(node("strong",email ? profile.domain+" · 每分钟最多 "+profile.max_per_minute+" 次 · 强制 TLS" :
        profile.origin+" · 每次验证签名回执"),node("small","中继配置指纹 "+profile.fingerprint));
      if (profileRoutes.has(profile.connector_id) && !routeEdit) panel.append(node("small","已有此类连接器。请在下方列表选择「编辑并重新审批」。"));
    } else panel.append(node("strong","仅可预览。请先在独立控制中心配置私有中继并重启。"));
  }
  $("route-save").disabled=privateSubmissionBlocked();
  $("route-level").disabled = !$("route-alert").checked;
  $("route-risk").disabled = !$("route-agent").checked;
  $("route-hint").textContent=wecom ?
    "固定发送到 qyapi.weixin.qq.com，每分钟最多 20 次。只发摘要，回执不明时停止重试。撤回另发更正。"+
    (privateSubmissionBlocked() ? "已有企业微信连接器，请在下方列表编辑并重新审批。" : "请独立核对完整地址的 SHA-256 指纹。") : email ?
    "仅向私有配置中的固定地址发送脱敏摘要。中继接收后仍可能退信。撤回会另发更正邮件，无法删除原件。" : fixed ?
    "仅向已授权的接收端交接脱敏摘要。签收只确认对方收到，处置进度未知。重试沿用交接编号，更正单独签收。" : slack ?
    "仅支持 hooks.slack.com 的 Incoming Webhook 地址。只发送文本摘要，重试可能重复，撤回会另发更正消息。" :
    $("route-template").value==="teams_card" ? "发送 Adaptive Card 1.2 到可信 HTTPS 网关，由网关验签并处理租户权限。这里确认的是网关收件，撤回会另发更正卡片。" :
    "发送事件编号、类型、时间和风险摘要，使用 HMAC 签名。接收方需支持 v2。";
}
function privateSubmissionBlocked() {
  const template=$("route-template").value, profile=privateProfiles[template];
  if (template==="wecom") return routeEdit ? routeEdit.id!==wecomConnectorID : profileRoutes.has(wecomConnectorID);
  return privateTemplates.includes(template) && (!profile ||
    (routeEdit ? routeEdit.id!==profile.connector_id : profileRoutes.has(profile.connector_id)));
}
function clearNotificationForm() {
  clearHandoffStatus();
  routeGeneration++;
  routeEdit=null;
  $("connector-form").reset();
  $("connector-form").querySelector("details").open=false;
  $("route-feedback").textContent="";
  $("route-mode").textContent="新增连接器";
  $("route-save").disabled=false;
  clearRouteSecrets();
  updateRouteFields();
  clearRoutePreview();
}
function localRouteTime(unix) {
  const date = new Date(unix*1000);
  return new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,16);
}
function editNotificationRoute(item) {
  clearNotificationForm();
  routeEdit=item;
  const p=item.policy;
  if (p) {
    $("route-template").value=p.template;
    for (const [kind,id] of Object.entries(routeChoices)) $(id).checked=p.kinds.includes(kind);
    $("route-level").value=p.minimum_severity;
    $("route-risk").value=p.minimum_agent_risk;
    $("route-window").value=p.window_seconds;
    if (p.mute_until > Date.now()/1000) {
      $("route-from").value=localRouteTime(p.mute_from);
      $("route-until").value=localRouteTime(p.mute_until);
      $("connector-form").querySelector("details").open=true;
    }
  }
  $("connector-label").value=item.label;
  $("route-mode").textContent="编辑 " + item.label + " · v" + item.version +
    (p?.template==="wecom" ? "，请重新填写机器人 key" : privateTemplates.includes(p?.template) ? "，请核对当前中继指纹" : "，需重新输入完整地址和适用的密钥");
  $("route-feedback").textContent= p ? "提交后即停用旧版本，审批通过后才会恢复。" :
    "本次编辑将升级为摘要格式。请确认接收方支持新格式。";
  updateRouteFields();
  $("route-template").focus();
}
function readRoutePolicy() {
  const kinds=Object.keys(routeChoices).filter(k => $(routeChoices[k]).checked);
  if (!kinds.length) throw new Error("至少选择一个事件类别。");
  const p={
    template:$("route-template").value, kinds,
    minimum_severity:$("route-level").value,
    minimum_agent_risk:$("route-risk").disabled ? 35 : Number($("route-risk").value),
    window_seconds:Number($("route-window").value)
  };
  if (!Number.isInteger(p.minimum_agent_risk) || p.minimum_agent_risk < 35 || p.minimum_agent_risk > 100) throw new Error("Agent 最低分须为 35 到 100 之间的整数。");
  if ($("route-from").value || $("route-until").value) {
    p.mute_from=Date.parse($("route-from").value)/1000;
    p.mute_until=Date.parse($("route-until").value)/1000;
    if (!(p.mute_from>0 && p.mute_until>Math.max(Date.now()/1000,p.mute_from) &&
        p.mute_until-p.mute_from<=7*86400 && p.mute_from<=Date.now()/1000+30*86400))
      throw new Error("检查起止时间。静默最多 7 天，可提前 30 天安排，结束时间须在未来。");
  }
  return p;
}

onTask($("route-preview"), "click", async () => {
  clearRoutePreview();
  const request=routePreviewRequest;
  $("route-preview").disabled=true;
  try {
    const policy=readRoutePolicy();
    const out=await json("/api/v1/connectors/preview",{method:"POST",body:JSON.stringify(policy)});
    if (request!==routePreviewRequest || state.tab!=="operations") return;
    $("route-summary").textContent="每项模拟同时出现两次，共 12 条，预计入队 " +
      out.samples.reduce((n,s)=>n+s.queued,0) + " 条。未对外发送。";
    for (const item of out.samples) {
      const title=[routeKinds[item.kind],item.level && (item.level==="high"?"高危":"中危"),
        item.risk && item.risk+" 分",routeOutcomes[item.outcome]].filter(Boolean).join(" · ");
      if (!item.example) { $("route-examples").append(node("p",title,"muted")); continue; }
      const detail=node("details");
      detail.append(node("summary",title+" · 查看示例"),node("pre",JSON.stringify(item.example,null,2),"evidence-content"));
      $("route-examples").append(detail);
    }
  } catch (err) {
    if (request===routePreviewRequest) $("route-summary").textContent=err.message;
  } finally { if (request===routePreviewRequest) $("route-preview").disabled=false; }
});

onTask($("connector-form"), "submit", async event => {
  event.preventDefault();
  const generation=routeGeneration;
  $("route-save").disabled=true;
  try {
    const p=readRoutePolicy();
    let id, destination;
    const data={label:$("connector-label").value.trim(),expected_version:routeEdit?.version || 0,policy:p};
    if (privateTemplates.includes(p.template)) {
      if (privateSubmissionBlocked()) throw new Error("请检查中继配置和已有连接器。");
      const profile=privateProfiles[p.template];
      id=profile.connector_id;
      const email=p.template==="email";
      data[email ? "mail_profile" : "handoff_profile"]=profile.fingerprint;
      destination=(email ? profile.domain+" · 每分钟最多 "+profile.max_per_minute+" 次" : profile.origin)+"\n配置指纹 "+profile.fingerprint;
    } else if (p.template==="wecom") {
      if (privateSubmissionBlocked()) throw new Error("已有企业微信连接器，请选择编辑。");
      id=wecomConnectorID;
      data.secret=$("connector-secret").value;
      if (!/^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$/.test(data.secret)) throw new Error("仅填写 key 的 36 位小写值，保留连字符。");
      destination="企业微信 · qyapi.weixin.qq.com";
    } else {
      const endpoint=$("connector-url").value;
      let url;
      try { url=new URL(endpoint); } catch { throw new Error("请填写完整 HTTPS 地址。"); }
      if (url.protocol!=="https:" || url.username || url.password || /[?#\s]/.test(endpoint)) throw new Error("请使用不含账号、查询参数和片段的 HTTPS 地址。");
      destination=url.origin;
      id=routeEdit?.id || crypto.randomUUID();
      data.url=endpoint;
      data.secret=$("connector-secret").value;
    }
    const changes=routeEdit ? "提交即暂停原配置，取消未完成的投递并重新审批。\n" : "";
    if (!confirm(changes+"确认提交独立审批？\n"+destination+"\n"+routeSummary(p))) return;
    clearRouteSecrets();
    await json("/api/v1/connectors/"+id,{method:"PUT",body:JSON.stringify(data)});
    if (generation!==routeGeneration) return;
    clearNotificationForm();
    $("route-feedback").textContent="已提交独立审批。通过前不投递。";
    await loadOperations().catch(()=>notify("已提交，列表刷新失败，请刷新核对。",true));
  } catch(err) {
    if (generation!==routeGeneration) return;
    $("route-feedback").textContent=err.status===409 ? "版本已变更，请刷新后重新选择连接器。" :
      err.status===422 ? "请检查接收地址、密钥长度及策略参数，重新填写敏感字段后再提交。" : err.message;
  } finally { if (generation===routeGeneration) $("route-save").disabled=privateSubmissionBlocked(); }
});
$("connector-form").addEventListener("input",event=>{
  if (event.target.id.startsWith("route-")) {
    if (event.target.id==="route-template") clearRouteSecrets();
    updateRouteFields();
    clearRoutePreview();
  }
});
$("route-clear").addEventListener("click",clearNotificationForm);
$("logout").addEventListener("click",()=>{privateProfiles={};profileRoutes.clear();clearNotificationForm();});
document.addEventListener("visibilitychange",()=>{ if (document.hidden) { clearRouteSecrets(); clearHandoffStatus(); } });
window.addEventListener("pagehide",()=>{clearRouteSecrets(); clearHandoffStatus();});
clearNotificationForm();
