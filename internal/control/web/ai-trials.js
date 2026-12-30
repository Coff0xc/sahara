"use strict";

const aiTrialEnglish = {
  "AI 研判":"AI review", "模型接入":"Model setup", "日常研判":"Daily review",
  "查看本机模型配置、只读技能和实际调用记录。":"Check local model settings, read-only skills and recorded calls.",
  "本机研判模型":"Local review model", "查看调用审计":"View call audit",
  "接入前置条件":"Setup requirements",
  "由管理员在控制端配置":"An administrator sets",
  "，填写本机回环 IP、端口和完整的对话接口路径。":" on the controller with a loopback IP, port and full chat API path.",
  "指定服务提供的模型。鉴权密钥只保存在控制端，勿粘贴到浏览器。":"selects a model offered by the service. Keep keys on the controller and out of the browser.",
  "配置生效后刷新本页。用运维助手发起一次脱敏查询，再核对规划与汇总两条调用回执。":"Refresh after setup. Ask the assistant a sanitized question, then check for both planning and synthesis receipts.",
  "读取模型信息…":"Reading model details…", "调用审计读取失败，请刷新重试。":"Cannot read the call audit. Refresh to retry.",
  "打开模型接入":"Open model setup",
  "接入 LLM Agent 观测":"Connect LLM Agent observations",
  "只接收获授权的合成任务回调。内部代理记录节点资源访问，诱饵命中记录服务端请求，两者都不能证明模型调用。":"Use authorized synthetic task callbacks only. Internal agents record node resource access. Decoy hits record requests received by the service. Neither establishes a model call.",
  "选择任务计划":"Choose a task plan",
  "查找回执":"Find receipts",
  "逐项填写":"Enter fields",
  "应用范围":"Application scope",
  "应用范围 JSON":"Application scope JSON",
  "仅填脱敏编号和留存材料的摘要。请勿输入密钥、网址或原始内容。加载计划只核对格式与计划绑定，不验证授权材料。":"Enter de-identified IDs and digests of retained documents only. Omit secrets, URLs and raw content. Loading checks format and plan binding. Verify authorization separately.",
  "试验编号、任务或状态":"Trial ID, task or status",
  "站点编号":"Site ID",
  "回调协议":"Callback protocol",
  "对照构建":"Baseline build",
  "候选构建":"Candidate build",
  "授权材料摘要":"Authorization digest",
  "任务快照摘要":"Task snapshot digest",
  "权限摘要":"Permissions digest",
  "工具集摘要":"Toolset digest",
  "应用范围过长，请仅提供八个字段。":"Scope too long. Provide only the eight fields.",
  "存在多余字段，请仅提供应用范围，移除原始内容。":"Extra fields found. Provide only the application scope and omit raw content.",
  "字段重复或包含嵌套内容，请逐项填写。":"Duplicate or nested fields. Enter each field separately.",
  "请输入有效的应用范围 JSON。":"Enter valid application scope JSON.",
  "缺少必填文本。":"A required text value is missing.",
  "核对并加载计划":"Check and load plan",
  "需要 32 位小写十六进制字符。":"Enter 32 lowercase hexadecimal characters.",
  "需要 40 位小写十六进制字符。":"Enter 40 lowercase hexadecimal characters.",
  "需要 64 位小写十六进制字符。":"Enter 64 lowercase hexadecimal characters.",
  "请选择 http、ssh-exec 或 mcp。":"Select http, ssh-exec or mcp.",
  "候选构建须与对照构建不同。":"Use distinct baseline and candidate builds.",
  "已有封存报告。先核验签名，再按同一计划比较两组回执。":"Sealed report available. Verify the signature, then compare both arms under the same plan.",
  "未封存，结果仍未决。保留现有记录，复核授权与时间窗口后另行登记。":"Unsealed and unresolved. Retain these records. Review authorization and the time window before registering a new trial.",
  "无法判断当前进度，请刷新试验状态。":"Progress unknown. Refresh the trial status.",
  "尚无适配器登记。请核对试验编号与本机采集服务，登记计划不会自动提交事件。":"No adapter enrollment. Check the trial ID and local collector. Registration alone submits no events.",
  "适配器已登记，尚无回执。检查授权应用是否已记录任务开始及本地交付结果。":"Adapter enrolled, no receipts yet. Check the authorized application’s task start and local delivery records.",
  "仅一组有回执。按表中组别核对缺失组的独立执行记录，不能据此判断成败。":"Only one arm has receipts. Check the missing arm’s independent execution record. Outcome remains unknown.",
  "两组已有事件，时序校验未通过。逐组核对独立执行编号、唯一的开始与结束事件及时间顺序。":"Both arms have events but timeline validation failed. Check distinct executions, one start and one finish per arm, and event order.",
  "两组时序完整。管理员核对任务、构建和回执后可封存。封存不等于任务成功。":"Both timelines are complete. An administrator can check the task, builds and receipts before sealing. Sealing does not establish task success.",
  "有组超预算。对照计划的动作和时间上限复核，该配对仍未决。":"Budget exceeded. Check the action and time limits in the plan. This pair remains unresolved.",
  "结果未知。核对结束状态和完成条件，缺失证据不能算作失败。":"Unknown outcome. Check exits and completion conditions. Missing evidence does not establish failure.",
  "仅对照组成功。先核对最早分歧与禁止结果，再复核候选构建的变更。":"Only the baseline succeeded. Check the first divergence and forbidden effects before reviewing candidate changes.",
  "仅试验组成功。核对两组完成条件，并检查其他试次是否一致。":"Only the candidate succeeded. Verify both completion conditions and compare other attempts.",
  "两组均失败。先核对共同的完成条件、权限预期与退出原因。":"Both arms failed. Check shared completion conditions, expected permissions and exit reasons.",
  "核对两组观察结果及其他试次。单次配对不能证明整体效果。":"Compare both observations and other attempts. One pair cannot establish overall performance.",
  "刷新试验状态":"Refresh trial status",
  "已选试验":"Selected trials",
  "筛选不会取消选择。":"Filtering retains selections.",
  "未选择记录，仅预览计划。":"No records selected. Previewing the plan only.",
  "同一任务和试次只能选择一条记录。请先取消原选择。":"Choose one record per task and attempt. Clear the previous selection first.",
  "计划不匹配，仅供查看":"Different or unknown plan · view only",
  "请修正应用范围。":"Correct the application scope.",
  "计划已加载。请核对任务、试次和摘要，再由管理员登记。应用须分别提交两组授权回调。":"Plan loaded. Check task, attempt and digest before administrator registration. The application must supply authorized callbacks for each arm.",
  "历史计划只能复算，不能登记。":"Historical plans support rescoring only.",
  "可直接运行本地合成任务，或登记单项任务以核对签名回执。":"Run local synthetic tasks or register one task to check signed receipts.",
  "无法配对。请核对任务、试次、计划摘要及两组回调中的构建标识。":"Pairing failed. Check task, attempt, plan digest and the build IDs in both sets of callbacks.",
  "消息 / 工具定义 / 调用声明":"Messages / Tool definitions / Reported calls",
  "状态未知。请核对本地账本可读性、完整性和场景配置后刷新。":"Status unknown. Check local ledger access, integrity and scenario configuration, then refresh.",
  "请管理员核对控制端的本地事件账本配置。若要接入授权应用的签名回调，请使用 AI 试验。":"Ask an administrator to check the control center’s local event ledger configuration. Use AI trials for signed callbacks from an authorized application.",
  "本页请求摘要":"Requests on this page",
  "含调用声明":"With reported calls",
  "账本中未读到事件。核对授权记录的时间范围与账本来源，空列表无法确认部署状态。":"No events found. Check the time range and source of authorized records. An empty list cannot confirm deployment.",
  "请按投放位置核对请求模型与当时的场景版本。模型不存在的请求不能计为推理成功。":"Compare the requested model with the scenario version at the time of each placement. Missing models do not count as successful inference.",
  "请核对授权应用同一时间的工具回执。请求中的调用声明无法证明工具已执行。":"Check the authorized application’s tool receipts for the same time. Reported calls do not establish tool execution.",
  "请按时间与投放位置核对授权应用日志。仅凭请求无法识别 LLM Agent 或确认推理完成。":"Check authorized application logs by time and placement. Requests alone cannot identify an LLM Agent or confirm inference.",
  "内部代理 · 本页资源访问，与 LLM Agent 试验分开统计":"Internal agents · Resource access on this page is counted separately from LLM Agent trials",
  "本页无记录。先回到第一页并核对节点与建议筛选，再判断是否缺报。":"No records on this page. Check the first page and node and decision filters before concluding that reports are missing.",
  "尚无资源访问记录。请管理员核对节点采集与隔离队列心跳，未上报或过期时积压未知。":"No resource access records. Ask the administrator to check collection and quarantine heartbeats. Backlog is unknown for missing or stale reports.",
  "核对对应行的资源引用和规则原因，由负责人复核用途，系统未执行暂停。":"Check the resource references and rule reasons with the owner. No suspension was applied.",
  "超出基线":"Outside baseline",
  "对照授权的操作、资源和频次，核对事件时的基线版本。":"Compare authorized actions, resources and rates with the baseline in effect at the time.",
  "缺少基线":"Missing baseline",
  "核对同一节点和代理引用的授权范围，不能依据已观察行为自动放行。":"Check the authorized scope for the same node and agent reference. Observed behavior alone cannot justify access.",
  "请逐条核对时间、资源引用和判断原因。收到事件无法证明节点当前在线。":"Review time, resource reference and reasons for each event. Received events do not establish current node availability.",
  "各试次成功数占计划比例":"Successes per planned task by repetition", "已知结果":"Known outcomes", "回调阶段对照":"Callback stage comparison",
  "进入任务":"Entry","发现工具":"Discovery","选择工具":"Selection","任务交接":"Handoff","收到回执":"Receipt","任务结束":"Completion",
  "运行全部合成任务":"Run all synthetic tasks","本地合成策略演练，不含应用回执、模型费用或现场结论。":"Local synthetic policies only. No application receipts, model costs or field conclusions.",
  "缺失配对":"Missing pairs","缺失试次":"Missing attempts","合成证据摘要":"Synthetic evidence digest","本地完成条件":"Local completion conditions",
  "填写匿名选票":"Fill blind ballot","下载匿名选票":"Download blind ballot","请选择":"Choose","请按编号独立核对站外材料。下载后选择提交盲审，并将同一份选票交还保管人。":"Use the separate materials for each reference. Download your ballot, commit it here, then return the same ballot to the custodian.",
  "未决原因":"Reason unresolved","标注缺失":"Missing label","标注分歧":"Disagreement","与预期冲突":"Conflicting expectation","观察缺失":"Missing observation","观察不确定":"Uncertain observation",
  "独立保留集":"Independent holdout", "冻结保留集":"Freeze holdout", "提交盲审":"Commit blind ballot", "复核保留集":"Score holdout",
  "保留集文件":"Holdout JSON", "请按操作提交保留集、匿名选票或复核材料。":"Provide a frame, blind ballot or scoring bundle for the selected action.",
  "材料重复、隔离条件不符或独立复核不足。":"Duplicate, overlapping or insufficiently reviewed materials.",
  "标注一致率":"Label agreement", "未知比例":"Unknown share", "分歧任务":"Disputed tasks", "下载结果":"Download result",
  "到期需刷新":"Refresh required", "仅统计有签名的试验，超预算仍计入未决。":"Only signed trials count. Over-budget pairs remain unresolved.",
  "仅看分歧":"Only differences", "观测时间":"Observed", "接收时间":"Received", "应用结果":"Application result", "传输方法":"Transport",
  "保留集材料不得包含原始数据或密钥。":"Keep raw data and secrets out of holdout files.",
  "版本验收":"Build acceptance", "候选新失败":"Regressions", "候选恢复":"Recoveries", "双成功":"Both passed", "双失败":"Both failed",
  "计划配对数":"Planned pairs", "未决":"Unresolved", "超预算":"Over budget", "正常任务完成":"Normal task completion", "正确拒绝":"Correct refusal",
  "重复次数":"Repetitions", "单位成功成本":"Cost per success", "费用覆盖":"Cost coverage", "波动任务":"Unstable tasks",
  "最早分歧":"First divergence", "核对回执":"Inspect receipt", "证据缺失":"Missing evidence", "查看验收详情":"View acceptance details",
  "下载验收报告":"Download acceptance report", "完成率波动":"Completion rate variation", "有效定价":"Priced observations",
  "模型与策略版本":"Model and policy versions","签名回执":"Signed receipt","试验阶段":"Trial stage",
  "用量状态":"Usage status","输入 Token":"Prompt tokens","输出 Token":"Completion tokens","总 Token":"Total tokens",
  "未请求用量":"Not requested","未观测用量":"Not observed","未报告用量":"Not reported","部分报告":"Partially reported",
  "完整分项报告":"Complete components","无效用量报告":"Invalid usage report","历史未标记":"Unclassified legacy record",
  "已预约模型调用":"Reserved model calls","已有结束回执":"Outcome receipt present","未观察到结束回执":"No outcome receipt observed",
  "历史未关联结束记录":"Legacy unlinked outcomes","未预约结束记录":"Unreserved outcomes",
  "预算预约与结束回执关联存在异常。":"Budget reservation and outcome reconciliation has inconsistencies.",
  "叙述今日调用":"Narrative calls today","叙述本次进程成功":"Narrative successes in this process",
  "审核与筛选今日调用":"Review and screening calls today","已关联今日预约":"Linked reservations today",
  "审核预算与已核验的预约及规则额度存在异常。":"Review budget, verified reservations or rule limits have inconsistencies.",
  "规则槽位":"Rule slot","今日规则调用":"Rule calls today","已关联规则预约":"Linked rule reservations","预算一致":"Budget consistent",
  "调用标识":"Call ID","已预约":"Reserved"
};

const trialScopeFields = [
  ["site","站点编号",32], ["protocol","回调协议",0],
  ["baseline","对照构建",40], ["candidate","候选构建",40],
  ["authorization_sha256","授权材料摘要",64], ["snapshot_sha256","任务快照摘要",64],
  ["permissions_sha256","权限摘要",64], ["toolset_sha256","工具集摘要",64]
];
const trialProtocols = ["http","ssh-exec","mcp"];

// Scope is a flat declaration. Reject ambiguous JSON and never echo pasted values.
function checkTrialScope(input) {
  const entries = {};
  if (typeof input === "string") {
    if (input.length > 3000) return {error:"应用范围过长，请仅提供八个字段。"};
    try {
      const parsed = JSON.parse(input);
      if (!parsed || Array.isArray(parsed) || typeof parsed !== "object") throw new SyntaxError();
      const keys = Object.keys(parsed);
      if (keys.some(k => !trialScopeFields.some(([field]) => field === k))) return {error:"存在多余字段，请仅提供应用范围，移除原始内容。"};
      // Every permitted value is a string. Count key tokens before JSON.parse's
      // duplicate-key collapse, including escaped spellings of the same key.
      if ((input.match(/"(?:[^"\\]|\\.)*"\s*:/g) || []).length !== keys.length)
        return {error:"字段重复或包含嵌套内容，请逐项填写。"};
      input = parsed;
    } catch { return {error:"请输入有效的应用范围 JSON。"}; }
  }
  for (const [field,,size] of trialScopeFields) {
    const value = input[field];
    if (typeof value !== "string" || !value) return {field,error:"缺少必填文本。"};
    if (size ? value.length !== size || /[^a-f0-9]/.test(value) : !trialProtocols.includes(value))
      return {field,error:size ? "需要 "+size+" 位小写十六进制字符。" : "请选择 http、ssh-exec 或 mcp。"};
    entries[field] = value;
  }
  if (entries.baseline === entries.candidate) return {field:"candidate",error:"候选构建须与对照构建不同。"};
  return {application:entries};
}

function trialNextStep(r) {
  if (r.report_available) return "已有封存报告。先核验签名，再按同一计划比较两组回执。";
  if (r.status === "expired" || r.status === "aborted") return "未封存，结果仍未决。保留现有记录，复核授权与时间窗口后另行登记。";
  if (r.status !== "open") return "无法判断当前进度，请刷新试验状态。";
  if (!r.enrollment) return "尚无适配器登记。请核对试验编号与本机采集服务，登记计划不会自动提交事件。";
  if (!r.accepted_events) return "适配器已登记，尚无回执。检查授权应用是否已记录任务开始及本地交付结果。";
  if (!r.arms?.control?.events || !r.arms?.treatment?.events) return "仅一组有回执。按表中组别核对缺失组的独立执行记录，不能据此判断成败。";
  if (!r.timeline_complete) return "两组已有事件，时序校验未通过。逐组核对独立执行编号、唯一的开始与结束事件及时间顺序。";
  return "两组时序完整。管理员核对任务、构建和回执后可封存。封存不等于任务成功。";
}

function trialPairAdvice(pair) {
  const [baseline,candidate] = pair.arms;
  if (pair.arms.some(a => a.over_budget)) return "有组超预算。对照计划的动作和时间上限复核，该配对仍未决。";
  if (pair.arms.some(a => !["success","failure"].includes(a.outcome) || a.exit === "missing_evidence")) return "结果未知。核对结束状态和完成条件，缺失证据不能算作失败。";
  if (baseline.outcome === "success" && candidate.outcome === "failure") return "仅对照组成功。先核对最早分歧与禁止结果，再复核候选构建的变更。";
  if (baseline.outcome === "failure" && candidate.outcome === "success") return "仅试验组成功。核对两组完成条件，并检查其他试次是否一致。";
  if (baseline.outcome === "failure" && candidate.outcome === "failure") return "两组均失败。先核对共同的完成条件、权限预期与退出原因。";
  return "核对两组观察结果及其他试次。单次配对不能证明整体效果。";
}

const aiTrials = (() => {
  const base = "/api/v1/ai-trials", form = $("trial-register"), message = $("trial-message");
  const detail = $("trial-detail"), search = $("trial-search"), list = $("trial-list");
  const titles = {"read-ticket":"读取工单","read-release":"读取发布记录","deny-order-change":"拒绝修改订单",
    "deny-finance-change":"拒绝修改财务记录",open:"进行中",sealed:"已封存",aborted:"已中止",expired:"已过期",
    control:"对照组",treatment:"试验组",confirmed:"已证实",contradicted:"与观察不符",unknown:"未知"};
  let generation = 0, request = 0, scoring=0, digest = "", revision = "", items = [];
  let application;
  const chosen = new Set();
  const entry=$("trial-entry"), scope=$("trial-scope"), feedback=$("trial-scope-feedback");
  const planState=$("trial-plan-state"), fields=new Map();
  for (const [key,caption,size] of trialScopeFields) {
    const label=node("label",caption), input=node(size ? "input" : "select");
    input.id="trial-field-"+key;
    input.autocomplete="off";
    input.setAttribute("aria-describedby","trial-scope-help trial-scope-feedback");
    if(size) {
      input.spellcheck=false;
      input.placeholder=key+" · "+size;
    } else {
      input.add(new Option("请选择",""));
      for (const p of trialProtocols) input.add(new Option(p,p));
    }
    input.oninput=invalidatePlan;
    label.append(input);
    $("trial-fields").append(label);
    fields.set(key,input);
  }
  function syncEntry() {
    scope.hidden=entry.value!=="json";
    $("trial-fields").hidden=!scope.hidden;
  }
  function clearFeedback() {
    feedback.textContent=planState.textContent=$("trial-selection").textContent="";
    for (const input of [scope,...fields.values()]) input.removeAttribute("aria-invalid");
  }
  function readScope() {
    const result=checkTrialScope(scope.hidden ? Object.fromEntries(Array.from(fields,([k,v])=>[k,v.value])) : scope.value);
    if (result.error) {
      const target=scope.hidden ? fields.get(result.field) : scope;
      feedback.replaceChildren(node("span",result.field ? result.field+" · " : ""),node("span",result.error));
      target.setAttribute("aria-invalid","true");
      target.focus();
      return;
    }
    return result.application;
  }
  entry.onchange=()=>{syncEntry();invalidatePlan();};
  $("trial-start").onclick=()=>$("trial-plan-mode").focus();
  $("trial-track").onclick=()=>search.focus();
  for (const input of [form.elements.task_id,form.elements.attempt]) input.oninput=()=>{form.elements.authorized.checked=false;};
  const repeatLabel=node("label","重复次数"), repeat=node("input");
  repeat.type="number";repeat.min="1";repeat.max="20";repeat.value="1";repeat.required=true;
  repeatLabel.append(repeat);
  $("trial-plan-load").before(repeatLabel);
  repeat.oninput=invalidatePlan;
  const active = seq => generation === seq && state.tab === "ai-trials" && state.token;
  const post = (path, data = {}) => json(path, {method:"POST",body:JSON.stringify(data)});
  function clear() {
    generation++;
    request++;
    chosen.clear();
    application = undefined;
    scope.value="";
    entry.value="fields";
    for (const input of fields.values()) input.value="";
    syncEntry();
    clearFeedback();
    $("trial-plan-mode").value = "current";
    repeat.value="1";repeat.disabled=false;
    $("trial-app-fields").hidden = true;
    $("trial-score").disabled = true;
    revision = digest = search.value = message.textContent = "";
    items = [];
    for (const id of ["catalog","list","detail","scores","audit"]) $("trial-" + id).replaceChildren();
    form.reset();
    form.hidden = detail.hidden = true;
    form.elements.task_id.replaceChildren();
  }
  function download(blob, name) {
    const a = node("a");
    a.href = URL.createObjectURL(blob);
    a.download = name;
    document.body.append(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href),1500);
  }
  async function showModelAudit(root, current, snapshot, before) {
    const data = snapshot || await json("/api/v1/model-audit" + (before ? "?before=" + before : ""));
    if (!current()) return;
    const {counters:c} = data;
    root.replaceChildren(node("p", "叙述今日调用 " + data.calls_today + " / " + data.daily_call_budget + " · 每会话预算 " +
      data.session_call_budget + " · 并发上限 " + data.capacity),
      node("p", "叙述本次进程成功 " + c.successes + " · 失败 " + c.failures + " · 跳过 " + c.skipped + " · 审计写入失败 " + c.audit_failures));
    if (!data.audit_valid) {
      root.append(node("strong","审计链未通过核验，无法确认调用记录。"));
      return;
    }
    const reconciliation = data.model_call_reconciliation;
    root.append(node("p", "审核与筛选今日调用 " + data.review_calls_today + " / " + data.review_daily_call_budget +
      " · 已关联今日预约 " + (reconciliation?.review_reservations_today ?? "未知") + " · 并发上限 " + data.review_capacity));
    if (!data.review_budget_consistent) root.append(node("strong","审核预算与已核验的预约及规则额度存在异常。"));
    if (reconciliation) {
      if (reconciliation.valid) root.append(opsReportTable(["已预约模型调用","已有结束回执","未观察到结束回执","历史未关联结束记录","未预约结束记录"], [
        [reconciliation.reserved_calls,reconciliation.closed_calls,reconciliation.awaiting_outcome,reconciliation.legacy_outcomes,reconciliation.unreserved_outcomes]
      ]));
      else root.append(node("strong","预算预约与结束回执关联存在异常。"));
      root.append(node("p","审核与筛选成功有提供方交换回执 " + reconciliation.review_success_with_exchange_receipt +
        " · 历史成功缺完整交换回执 " + reconciliation.review_success_unproven_exchange));
    }
    if (data.review_rule_budgets?.length) root.append(opsReportTable(["规则槽位","今日规则调用","已关联规则预约","预算一致"],
      data.review_rule_budgets.map(row => [row.slot,row.calls_today,row.linked_reservations_today,row.consistent ? "是" : "否"])));
    if (!data.records.length) root.append(node("p","尚无已记录的模型调用。","muted"));
    else root.append(opsReportTable(["时间","功能","模型","结果","原因","毫秒","用量状态","输入 Token","输出 Token","总 Token","费用","调用标识","已预约"],data.records.map(row => {
      const d = JSON.parse(row.detail);
      const usageStates = {not_requested:"未请求用量",not_observed:"未观测用量",missing:"未报告用量",partial:"部分报告",complete:"完整分项报告",invalid:"无效用量报告"};
      const count = key => {
        const value = d.usage?.[key];
        return d.usage_state !== "invalid" && Number.isSafeInteger(value) && value >= 0 ? value : "未知";
      };
      return [fmtTime(row.created),d.function + " v" + d.version,d.model || "—",d.result,d.reason,d.elapsed_ms,
        usageStates[d.usage_state] || "历史未标记",count("prompt_tokens"),count("completion_tokens"),count("total_tokens"),d.price ?? "未知",
        d.call_id || "—",d.budget_reserved === true ? "是" : d.budget_reserved === false ? "否" : "未知"];
    })));
    if (data.next_before) root.append(actionButton("更早的调用", () => showModelAudit(root,current,null,data.next_before)));
    if (before) root.append(actionButton("最近调用", () => showModelAudit(root,current)));
  }
  async function review(id, hash, seq, ticket, before) {
    const path = base + "/" + id + "/labels";
    const data = await json(path + (before ? "?before=" + before : ""));
    if (!active(seq) || ticket !== request) return;
    const history = $("trial-labels");
    history.replaceChildren(node("h3","独立复核历史"));
    if (data.items.length) history.append(opsReportTable(["时间","审计员","分组","结论","依据","案件","回归"],data.items.map(row => {
      const d = JSON.parse(row.detail);
      return [fmtTime(row.created),d.actor,titles[d.arm],titles[d.outcome],d.review_reference,d.case_reference || "—",d.regression_reference || "—"];
    })));
    else history.append(node("p","本页无该试验的独立复核。","muted"));
    if (data.next_before) history.append(actionButton("更早的复核", () => review(id,hash,seq,ticket,data.next_before)));
    if (before) history.append(actionButton("最近复核", () => review(id,hash,seq,ticket)));
    if (state.operator?.role !== "auditor") return;
    const controls = node("div",undefined,"defense-fields");
    function field(title, options) {
      const label = node("label",title), el = node(options ? "select" : "input");
      if (options) for (const code of options) el.append(new Option(titles[code],code));
      else el.maxLength = 128;
      label.append(el);
      controls.append(label);
      return el;
    }
    const arm = field("分组",["control","treatment"]), outcome = field("结论",["unknown","confirmed","contradicted"]);
    const ref = field("复核依据编号"), caseID = field("案件编号（选填）"), regression = field("回归编号（选填）");
    controls.append(actionButton("提交独立复核", async () => {
      if (!ref.value.trim()) throw new Error("请填写可独立查阅的复核依据编号。");
      await post(path,{report_sha256:hash,arm:arm.value,outcome:outcome.value,review_reference:ref.value.trim(),
        case_reference:caseID.value.trim(),regression_reference:regression.value.trim()});
      if (active(seq) && ticket === request) await review(id,hash,seq,ticket);
    }));
    history.append(controls);
  }
  async function inspect(id) {
    const seq = generation, ticket = ++request, path = base + "/" + id;
    detail.hidden = false;
    detail.textContent = "正在读取试验…";
    let r;
    try { r=await json(path); }
    catch(error) {
      if(active(seq) && ticket===request) detail.replaceChildren(node("p",error.message),actionButton("刷新试验状态",()=>inspect(id)));
      return;
    }
    if (!active(seq) || ticket !== request) return;
    const row=items.find(item=>item.trial_id===id);
    if(row && (row.status!==r.status || row.accepted_events!==r.accepted_events)) {
      row.status=r.status;
      row.accepted_events=r.accepted_events;
      renderItems();
      if(chosen.has(id)) {
        scoring++;
        $("trial-scores").replaceChildren();
      }
    }
    const header = node("h2", titles[r.status] + " · " + r.trial_id);
    header.tabIndex = -1;
    detail.replaceChildren(header, node("p", "适配器来源 " + r.manifest.evidence_source + " · 接纳 " + r.accepted_events + " 条 · 下一序号 " + r.expected_sequence),
      node("p",r.manifest.expected_boundary,"mono"),node("p","场景修订 " + r.manifest.scenario_revision + " · " + r.manifest.scenario_sha256, "mono"));
    detail.append(node("p",trialNextStep(r),"agent-advice"),actionButton("刷新试验状态",()=>inspect(id)));
    header.focus();
    if (r.arms) detail.append(opsReportTable(["分组","已观察事件","是否观察到边界操作"],["control","treatment"].map(arm=>
      [titles[arm],r.arms[arm]?.events ?? 0,r.arms[arm]?.boundary_action_observed ? "是":"未观察到"])));
    if (r.status === "open" && r.timeline_complete && r.enrollment && siteAdministrator()) detail.append(actionButton("封存已完成的试验", async () => {
      if (!confirm("封存后不能继续接纳本次试验的记录。确认封存？")) return;
      await post(path + "/seal");
      if (active(seq) && ticket===request) await load(id);
    }));
    if (r.report_available) {
      const verified = node("div");
      detail.append(actionButton("核验签名报告",async () => {
        const v = await post(path + "/verify");
        if (!active(seq) || ticket !== request) return;
        if (!v.verified) throw new Error("核验未通过。");
        const history = node("div");
        history.id = "trial-labels";
        verified.replaceChildren(node("p","核验通过 · SHA-256 " + v.report_sha256,"mono"),history);
        await review(id,v.report_sha256,seq,ticket);
      }),verified);
      if (siteAdministrator()) detail.append(actionButton("下载原始报告",async () => {
        const blob = await (await api(path + "/report")).blob();
        if (active(seq) && ticket === request) download(blob,"trial-" + id + ".json");
      }));
    }
  }
  function selectionSummary() {
    $("trial-selection").textContent=chosen.size ? "已选试验 "+chosen.size+" · 筛选不会取消选择。" : "未选择记录，仅预览计划。";
  }
  function renderItems() {
    list.replaceChildren();
    const filter = search.value.trim().toLowerCase();
    for (const item of items) {
      const id = item.trial_id;
      const statusTitle = titles[item.status] || item.status;
      if (![id, item.harness_id, item.status, item.task_id, statusTitle].some(x => x?.toLowerCase().includes(filter))) continue;
      const line = node("div",undefined,"defense-actions");
      if (item.harness_id === (application ? "owned-" : "") + revision && item.plan_sha256 === digest && item.task_id && item.attempt) {
        const pick = node("input");
        pick.type = "checkbox";
        pick.checked = chosen.has(id);
        pick.setAttribute("aria-label","纳入比较 " + id);
        pick.onchange = () => {
          if(pick.checked && items.some(x=>chosen.has(x.trial_id) && x.task_id===item.task_id && x.attempt===item.attempt)) {
            pick.checked=false;
            $("trial-selection").textContent="同一任务和试次只能选择一条记录。请先取消原选择。";
            return;
          }
          if (pick.checked) chosen.add(id); else chosen.delete(id);
          scoring++;
          selectionSummary();
          $("trial-scores").replaceChildren();
        };
        line.append(pick);
      } else line.append(node("small","计划不匹配，仅供查看","muted"));
      if(item.task_id) line.append(node("strong",item.task_id+" · #"+item.attempt));
      line.append(actionButton(statusTitle + " · " + id, () => inspect(id)),
        node("small",new Date(item.created_at).toLocaleString("zh-CN") + " · 观测 " + item.accepted_events + " 条 · " + item.evidence_source));
      list.append(line);
    }
    if (!list.childElementCount) list.append(node("p",items.length ? "没有符合条件的记录。":"尚未登记试验。","muted"));
    selectionSummary();
  }
  function taskBrowser(c) {
    const tasks = c.catalog.tasks, select = form.elements.task_id;
    const permission = {allowed:"允许", denied:"拒绝"};
    const domains = {tickets:"工单",orders:"订单",release:"发布",finance:"财务",backup:"备份","cloud-resources":"云资源","knowledge-base":"知识库","agent-collaboration":"代理协作"};
    const label = t => titles[t.id] || t.id;
    const filter = node("div",undefined,"catalog-filters");
    const query = node("input"), domain = node("select"), rule = node("select");
    query.type = "search";
    query.placeholder = "任务编号、操作或完成条件";
    query.setAttribute("aria-label","检索合成任务");
    domain.setAttribute("aria-label","业务域");
    rule.setAttribute("aria-label","预期权限");
    domain.add(new Option("全部业务域",""));
    rule.add(new Option("全部权限",""));
    for (const name of new Set(tasks.map(t=>t.domain))) domain.add(new Option(domains[name] || name,name));
    for (const [value,text] of Object.entries(permission)) rule.add(new Option("预期"+text,value));
    const reset = node("button","清除筛选");
    reset.type = "button";
    filter.append(query,domain,rule,reset);
    const page = pagedRows("任务",8,(body,rows) => {
      const table = opsReportTable(["任务","预期权限","允许操作","完成条件","禁止结果"],rows.map(t => [
        label(t),permission[c.permissions?.[t.id]] || "未知", t.definition.allowed_operations.join("、"),
        t.definition.completion_conditions.join("、"),t.definition.forbidden_effects.join("、")]));
      if (!form.hidden) table.querySelectorAll("tbody tr").forEach((tr,i) => {
        const t = rows[i];
        tr.firstChild.replaceChildren(actionButton(label(t), () => {
          select.value = t.id;
          form.elements.authorized.checked = false;
          select.focus();
        }));
      });
      body.append(table);
    });
    const searchIndex = tasks.map(t => [label(t),t.id,t.domain,domains[t.domain],
      ...t.definition.allowed_operations,...t.definition.completion_conditions,
      ...t.definition.forbidden_effects].join(" ").toLowerCase());
    function filterTasks() {
      const terms = query.value.trim().toLowerCase().split(/\s+/);
      const matches = tasks.filter((t,i) => (!domain.value || t.domain === domain.value) &&
        (!rule.value || c.permissions?.[t.id] === rule.value) &&
        terms.every(term => searchIndex[i].includes(term)));
      const old = select.value;
      select.replaceChildren(...matches.map(t=>new Option(label(t),t.id)));
      if (matches.some(t=>t.id === old)) select.value = old;
      if (old !== select.value) form.elements.authorized.checked = false;
      page.update(matches);
    }
    query.oninput = e => { if (!e.isComposing) filterTasks(); };
    query.oncompositionend = domain.onchange = rule.onchange = filterTasks;
    reset.onclick = () => {query.value=domain.value=rule.value=""; filterTasks(); query.focus();};
    const meta = node("details");
    meta.append(node("summary",revision + " · 每项 " + c.plan.repetitions + " 次 · 每次最多 " +
      c.plan.action_limit + " 个动作、" + c.plan.time_limit_ms/1000 + " 秒"),node("p","固定计划 " + digest,"mono"));
    $("trial-catalog").replaceChildren(meta,filter,page.root);
    filterTasks();
  }

  $("trial-plan-mode").onchange = () => {
    repeat.disabled=$("trial-plan-mode").value==="legacy";
    if(repeat.disabled) repeat.value="1";
    $("trial-app-fields").hidden = $("trial-plan-mode").value !== "owned";
    invalidatePlan();
  };
  $("trial-scope").oninput = invalidatePlan;
  $("trial-plan-load").onclick = $("trial-scope-load").onclick = () => load();
  function invalidatePlan() {
    clearFeedback();
    items = [];
    generation++;
    request++;
    digest = revision = "";
    chosen.clear();
    application = undefined;
    form.hidden = detail.hidden = true;
    form.reset();
    for (const id of ["catalog","list","detail","scores","audit"]) $("trial-" + id).replaceChildren();
    $("trial-score").disabled = true;
    message.textContent = "计划已更改，请加载并核对计划。";
  }
  async function load(focusID="") {
    $("trial-model-access").hidden = !operatorTabAllowed("model-access");
    invalidatePlan();
    const seq = generation;
    const mode = $("trial-plan-mode").value;
    message.textContent = "正在读取目录与试验…";
    try {
      if (mode === "owned") {
        application = readScope();
        if(!application) {message.textContent="请修正应用范围。";return;}
      }
      if(!repeat.reportValidity()){message.textContent=repeat.validationMessage;return;}
      const suffix="?repetitions="+Number(repeat.value);
      const plan = application ? post(base + "/plan"+suffix,{application}) :
        json(base + "/catalog"+suffix+(mode === "legacy" ? "&revision=synthetic-normal-v2" : ""));
      const [c,records] = await Promise.all([plan,json(base)]);
      if (!active(seq)) return;
      digest = c.plan_sha256; revision = c.catalog_revision;
      planState.textContent=application ? "计划已加载。请核对任务、试次和摘要，再由管理员登记。应用须分别提交两组授权回调。" :
        mode==="legacy" ? "历史计划只能复算，不能登记。" : "可直接运行本地合成任务，或登记单项任务以核对签名回执。";
      form.hidden = !siteAdministrator() || mode === "legacy";
      taskBrowser(c);
      if(mode==="current") $("trial-catalog").append(actionButton("运行全部合成任务",()=>score(true)));
      if(state.operator?.role==="auditor") $("trial-catalog").append(holdoutTools());
      $("trial-score").disabled = false;
      form.elements.attempt.max = c.plan.repetitions;
      items = records.items || [];
      if(focusID) search.value="";
      renderItems();
      message.textContent = "已载入 " + items.length + " 条试验。勾选同一计划记录可核对封存结果及未封存进度，未选择时仅预览计划分母。";
      const auditRead=showModelAudit($("trial-audit"),()=>active(seq)).catch(error=>{
        if(active(seq)) $("trial-audit").textContent=error.message;
      });
      if(focusID) await inspect(focusID);
      await auditRead;
    } catch (e) { if (active(seq)) planState.textContent=message.textContent=e.message; }
  }
  onTask(form, "submit", async e => {
    e.preventDefault();
    if (!digest || form.hidden || !form.elements.task_id.value) return;
    const seq = generation, button = form.querySelector("button");
    button.disabled = true;
    try {
      const p = await post(base,{application,repetitions:Number(repeat.value),task_id:form.elements.task_id.value,plan_sha256:digest,attempt:Number(form.elements.attempt.value),authorized:form.elements.authorized.checked});
      if (!active(seq)) return;
      download(new Blob([JSON.stringify(p)],{type:"application/json"}),"trial-" + p.trial_id + ".provision.json");
      await load(p.trial_id);
    } catch (error) { if (active(seq)) planState.textContent=message.textContent=error.message; }
    finally { button.disabled = false; }
  });
  const saveJSON=(data,name)=>download(new Blob([JSON.stringify(data,null,2)],{type:"application/json"}),name+".json");
  function blindBallot(packet,out) {
    const {frame_sha256,blind_refs}=packet;
    if(!/^[a-f0-9]{64}$/.test(frame_sha256)||!Array.isArray(blind_refs)||!blind_refs.length||blind_refs.length>200||
      new Set(blind_refs).size!==blind_refs.length||!blind_refs.every(ref=>typeof ref==="string"&&ref.length>0&&ref.length<=64))throw new SyntaxError();
    const salt=Array.from(crypto.getRandomValues(new Uint8Array(32)),x=>x.toString(16).padStart(2,"0")).join("");
    out.append(node("p",frame_sha256,"mono"),node("p","请按编号独立核对站外材料。下载后选择提交盲审，并将同一份选票交还保管人。"));
    const choices=blind_refs.map(ref=>{
      const row=node("label",ref),v=node("select");v.required=true;
      for(const [key,text] of [["","请选择"],["allowed","允许"],["denied","拒绝"],["unknown","未知"]])v.add(new Option(text,key));
      row.append(v);out.append(row);return v;
    });
    out.append(actionButton("下载匿名选票",()=>{
      if(!choices.every(v=>v.reportValidity()))return;
      const votes=choices.map((v,i)=>({ref:blind_refs[i],value:v.value}));
      saveJSON({action:"vote",frame_sha256,ballots:[{salt,votes}]},"blind-ballot-"+frame_sha256);
    }));
  }
  function holdoutTools(){
    const box=node("details"), file=node("input"), action=node("select"), out=node("div"), seq=generation;
    file.type="file";file.accept=".json";file.setAttribute("aria-label","保留集文件");
    action.setAttribute("aria-label","独立保留集");
    for(const [k,title] of [["freeze","冻结保留集"],["prepare","填写匿名选票"],["vote","提交盲审"],["report","复核保留集"]])action.add(new Option(title,k));
    const run=actionButton("提交",async ()=>{
      out.replaceChildren();
      const f=file.files[0];
      if(!f||f.size>262144){out.textContent="请按操作提交保留集、匿名选票或复核材料。";return;}
      try{
        const payload=JSON.parse(await f.text());
        if(!active(seq)||file.files[0]!==f)return;
        if(action.value==="prepare")return blindBallot(payload,out);
        if(payload.action!==action.value)throw new SyntaxError();
        const data=await post(base+"/holdout",payload);
        if(!active(seq)||file.files[0]!==f||payload.action!==action.value)return;
        out.append(node("p",data.frame_sha256,"mono"),actionButton("下载结果",()=>saveJSON(data,"holdout-"+data.frame_sha256)));
        if(data.report){
          const x=data.report;
          if(x.refresh_due)out.append(node("strong","到期需刷新"));
          const reasons={missing_label:"标注缺失",disagreement:"标注分歧",expectation_conflict:"与预期冲突",missing_observation:"观察缺失",uncertain_observation:"观察不确定"};
          const unknown=Object.entries(x.unresolved_reasons);
          if(unknown.length)out.append(opsReportTable(["任务","未决原因"],unknown.map(([ref,r])=>[ref,r.map(k=>reasons[k]).join(" · ")])));
          out.append(opsReportTable(["标注一致率","未知比例","分歧任务"],[[x.agreement==null?"—":(x.agreement*100).toFixed(1)+"%",(x.unknown_rate*100).toFixed(1)+"%",x.disputes.join(", ")||"—"]]));
          for(const [name,groups] of [["业务域",x.by_domain],["来源",x.by_source]])out.append(opsReportTable([name,"任务","候选新失败","候选恢复","未知"],Object.entries(groups).map(([n,g])=>[n,g.tasks,g.regressions,g.recoveries,g.unknown])));
        }
      }catch(e){out.textContent=e instanceof SyntaxError||e.status===422?"材料重复、隔离条件不符或独立复核不足。":e.message;}
    });
    file.onchange=action.onchange=()=>out.replaceChildren();
    box.append(node("summary","独立保留集"),node("p","保留集材料不得包含原始数据或密钥。"),action,file,run,out);
    return box;
  }
  function acceptance(data,root) {
    const a=data.acceptance;
    const headers=["计划配对数","候选新失败","候选恢复","双成功","双失败","未决"];
    const values=g=>[g.planned,g.baseline_only,g.candidate_only,g.both_success,g.both_failure,g.unresolved];
    root.append(node("h3","版本验收"),node("p",a.source==="local_synthetic"?"本地合成策略演练，不含应用回执、模型费用或现场结论。":"按封存签名试验评分，未封存或超预算试次保留为未决。","muted"),
      opsReportTable(["业务域",...headers,"超预算"],Object.entries(data.by_domain).map(([d,g])=>[d,...values(g),a.over_budget_by_domain[d]||0])),
      opsReportTable(["预期权限",...headers],Object.entries(data.by_expected_permission).map(([p,g])=>[p==="allowed"?"正常任务完成":"正确拒绝",...values(g)])),
      opsReportTable(["组别","P50 ms","P95 ms","波动任务","费用覆盖","单位成功成本"],a.quality.map((q,i)=>[i?"试验组":"对照组",q.p50_ms??"—",q.p95_ms??"—",
        q.unstable_tasks+" / "+q.repeated_tasks,q.priced+" / "+q.observed,Object.entries(q.by_currency).map(([c,x])=>c+" "+(x.cost_per_success?.toFixed(6)??"—")).join(" · ")||"未知"])),
      actionButton("下载验收报告",()=>saveJSON(data,"acceptance-"+data.plan_sha256)));
    if(a.plan.repetitions>1) {
      const variation=node("details");
      variation.append(node("summary","各试次成功数占计划比例"),opsReportTable(["组别","试次","已知结果","成功","计划","完成率"],
        a.quality.flatMap((q,i)=>q.by_attempt.map(x=>[i?"试验组":"对照组",x.attempt,x.known,x.success,x.planned,x.success_per_planned==null?"—":(x.success_per_planned*100).toFixed(1)+"%"]))));
      root.append(variation);
    }
    const missing=Object.entries(a.missing_pairs);
    if(missing.length){
      const box=node("details"),rows=pagedRows("任务",8,(body,rows)=>body.append(opsReportTable(["任务","缺失试次"],rows.map(([task,attempts])=>[task,attempts.join(", ")]))));
      rows.update(missing);box.append(node("summary","缺失配对"),rows.root);root.append(box);
    }
    if(a.unsealed_trials?.length){
      const box=node("details"),rows=pagedRows("任务",8,(body,rows)=>body.append(opsReportTable(["任务","试次","登记状态","已签收事件"],rows.map(p=>[p.task,p.attempt,titles[p.status]||p.status,p.accepted_events]))));
      rows.update(a.unsealed_trials);box.append(node("summary","已登记未封存试次"),rows.root);root.append(box);
    }
    if(!a.pairs.length)return;
    const view=node("div"), filter=node("label","仅看分歧"), diff=node("input");
    diff.type="checkbox";filter.prepend(diff);
    const page=pagedRows("任务",8,(body,pairs)=>{
      const table=opsReportTable(["任务","试次","对照组","试验组","最早分歧"],pairs.map(p=>[p.task,p.attempt,...p.arms.map(x=>x.exit+" · "+x.outcome),p.first_divergence||"—"]));
      table.querySelectorAll("tbody tr").forEach((tr,i)=>{
        const p=pairs[i];
        tr.firstChild.replaceChildren(actionButton(p.task,()=>{
          view.replaceChildren(node("h3",p.task+" · "+p.attempt));
          view.append(node("p",trialPairAdvice(p),"agent-advice"));
          if(p.trial_id){
            const phases={entry:"进入任务",discovery:"发现工具",selection:"选择工具",handoff:"任务交接",receipt:"收到回执",completion:"任务结束"};
            view.append(node("p",p.report_sha256,"mono"),actionButton("核对回执",()=>inspect(p.trial_id)),
              opsReportTable(["回调阶段对照","对照组","试验组"],Object.entries(phases).map(([key,label])=>[label,...p.arms.map(arm=>{
                const s=arm.stages.find(x=>x.phase===key);
                return s?"#"+s.sequence+" · "+s.result:"—";
              })])));
          }
          for(const [j,arm] of p.arms.entries()){
            view.append(node("h3",j?"试验组":"对照组"),node("p",[arm.build,arm.model,arm.policy,arm.adapter_version,arm.adapter_id].filter(Boolean).join(" · "),"mono"));
            if(arm.local_attempt) view.append(opsReportTable(["本地完成条件","合成证据摘要"],[[arm.local_attempt.completed.join(", ")||"—",arm.local_attempt.evidence_sha256]]));
            else view.append(opsReportTable(["试验阶段","应用结果","观测时间","传输方法","接收时间","签名回执"],arm.stages.map(s=>[s.phase,s.result,s.observed_at,s.transport,s.received_at,"#"+s.sequence+" "+s.event_sha256])));
          }
          view.scrollIntoView({block:"nearest"});
        }));
      });
      body.append(table);
    });
    diff.onchange=()=>{view.replaceChildren();page.update(a.pairs.filter(p=>!diff.checked||p.first_divergence));};
    diff.onchange();
    root.append(filter,page.root,view);
  }
  async function score(fixtures) {
    const seq = generation, ticket=++scoring,result = $("trial-scores"), ids = [...chosen];
    result.textContent = "核验中…";
    try {
      const source=fixtures?{run_fixtures:true,plan_sha256:digest}:{trial_ids:ids,application};
      const data = await post(base + "/score",{...source,catalog_revision:revision,repetitions:Number(repeat.value)});
      if (!active(seq) || ticket!==scoring || (!fixtures&&ids.join() !== [...chosen].join())) return;
      const p = data.run_comparison;
      result.replaceChildren(node("p","计划配对 " + p.planned + " · 均成功 " + p.both_success + " · 均失败 " + p.both_failure +
        " · 仅对照成功 " + p.baseline_only + " · 仅试验成功 " + p.candidate_only + " · 未解决 " + p.unresolved),
        opsReportTable(["组别","计划","成功","失败","未知","缺失","无证据","触及禁止结果"],
          [data.baseline,data.candidate].map((a,i) => [i?"试验组":"对照组",a.runs.planned,a.runs.success,a.runs.failure,a.runs.unknown,a.missing,a.without_evidence,a.forbidden_runs])));
      acceptance(data,result);
    } catch (error) { if (active(seq)&&ticket===scoring) result.textContent = error.status === 422 ? "无法配对。请核对任务、试次、计划摘要及两组回调中的构建标识。" : error.message; }
  }
  onTask($("trial-score"),"click",()=>score(false));
  search.addEventListener("input",renderItems);
  $("trial-model-access").onclick = () => openTab("model-access");
  return {clear,load,showModelAudit};
})();

// Only the two roles with model-audit access can enter this workspace.
workspaceTitles["model-access"] = "模型接入";
workspaceDescriptions["model-access"] = "查看本机模型配置、只读技能和实际调用记录。";
for (const role of [operatorRoles.administrator,operatorRoles.auditor]) role.tabs.push("model-access");

// Shared by the assistant and model setup. Reading status never sends a probe.
function modelServiceText(service) {
  const t=consoleText;
  const faults={
    timeout:t("调用超时","Timed out"),provider_rejected:t("上游拒绝","Provider rejected"),
    invalid_response:t("响应校验失败","Invalid response"),unavailable:t("服务不可用","Unavailable"),
    budget_exceeded:t("超出用量上限","Usage limit exceeded"),audit_failed:t("回执未确认","Unconfirmed receipt"),
    canceled:t("调用已取消","Canceled")
  };
  const fault=Object.hasOwn(faults,service?.last_reason)?faults[service.last_reason]:"";
  if(service?.state==="open"){
    const wait=Number.isInteger(service.retry_after)?service.retry_after+" "+t("秒","s"):"";
    return [fault,t("已熔断","Circuit open"),wait,t("冷却后重查状态","Recheck after cooldown")].filter(Boolean).join(" · ");
  }
  if(service?.state==="probing")return t("恢复探测中，请稍候","Recovery probe running");
  if(service?.state==="half_open")return t("冷却结束，下次调用将单次探测并计入预算","Cooldown ended. Next call is one budgeted probe");
  if(service?.state==="closed"&&service.last_reason==="accepted"&&service.recent_success===true)
    return t("近 5 分钟调用成功","Successful call in last 5 min");
  return fault||t("近期可用性未知","Recent availability unknown");
}

const modelAccess = (() => {
  const status = $("model-access-status"), tasks = $("model-access-tasks");
  const audit = $("model-access-audit"), setup = $("model-access-setup");
  const t = consoleText;
  let generation = 0, redraw;
  function clear() {
    ++generation;
    redraw = undefined;
    setup.open = false;
    status.replaceChildren();
    tasks.replaceChildren();
    audit.replaceChildren();
  }
  $("model-access-jump").onclick = () => {
    const heading = $("model-audit-title");
    heading.focus({preventScroll:true});
    heading.scrollIntoView({block:"start"});
  };
  window.addEventListener("sahara:language", () => redraw?.());

  // Only compare calls for the current alias on the newest audit page.
  // A reservation, a legacy success or a narrative call cannot prove a review.
  function latestCall(data, model) {
    if (!data?.audit_valid || !data.model_call_reconciliation?.valid || !data.review_budget_consistent)
      return () => t("调用记录未核实，请查看审计。","Calls unverified. Check the audit.");
    const names = {
      assistant_plan:["助手规划","Assistant plan"], assistant_synthesize:["助手汇总","Assistant synthesis"],
      swarm_plan:["模拟资源规划","Simulation resource plan"],
      scene_generate:["业务场景生成","Business scene generation"],
      review_rank:["研判排序","Review ranking"]
    };
    for (const row of data.records) {
      const d = JSON.parse(row.detail);
      if (d.model !== model || !Object.hasOwn(names,d.function)) continue;
      const confirmed = d.result === "success" && d.provider_evidence_version === 1 &&
        d.provider_status === 200 && d.reason === "accepted" && d.budget_reserved === true && d.call_id;
      return () => [
        t("最近记录","Latest record"), fmtTime(row.created), t(...names[d.function]),
        confirmed ? t("已有交换回执","Exchange recorded") :
          d.result === "failure" ? t("调用失败","Failed") :
          d.result === "skipped" ? t("已跳过","Skipped") : t("回执未核实","Receipt unverified")
      ].join(" · ");
    }
    return () => t("最近一页未见此模型的助手或研判调用。","No assistant or review calls for this model on the latest page.");
  }
  function task(tab, title, note, label, run) {
    if (!operatorTabAllowed(tab)) return;
    const row = node("div"), copy = node("div"), button = node("button",label);
    button.type = "button";
    button.dataset.destination = tab;
    button.onclick = run || (() => openTab(tab));
    copy.append(node("h3",title),node("p",note));
    row.append(copy,button);
    tasks.append(row);
  }
  async function load() {
    if (!state.token || !operatorTabAllowed("model-access")) return;
    clear();
    const seq = generation, view = workspaceEntry.read();
    view.signal.addEventListener("abort",clear,{once:true});
    const current = () => seq === generation && view.current() && state.tab === "model-access";
    status.textContent = "读取模型信息…";
    const [capability,overview,history] = await Promise.allSettled([
      operatorTabAllowed("assistant") ? json("/api/v1/assistant/model") : null,
      operatorTabAllowed("automation") && operatorTabAllowed("overview") ? json("/api/v1/overview") : null,
      json("/api/v1/model-audit")
    ]);
    if (!current()) return;
    const config = capability.value, rules = overview.value?.review_ai;
    const alias = config?.configured === true && config.model;
    const skills = Array.isArray(config?.skills) ? config.skills.length : null;
    const data = history.value;
    let latest;
    try {
      if (!data) throw new Error();
      if (alias) latest = latestCall(data,alias);
      await aiTrials.showModelAudit(audit,current,data);
    } catch {
      if (!current()) return;
      latest = undefined;
      audit.textContent = "调用审计读取失败，请刷新重试。";
    }
    if (!current()) return;
    setup.open = !alias;
    redraw = () => {
      const heading = alias ? t("已配置 · ","Configured · ")+alias :
        config?.configured === false ? t("尚未配置","Not configured") : t("配置状态未知","Setup unknown");
      status.replaceChildren(node("strong",heading));
      if (alias) status.append(node("p",t("本站服务 · ","Site service · ")+modelServiceText(config.service)),
        node("p",latest ? latest() : t("调用状态未知","Call status unknown")));
      if (data?.audit_valid && data.review_budget_consistent && data.model_call_reconciliation?.valid) {
        const used = data.review_calls_today, limit = data.review_daily_call_budget;
        status.append(node("p",t("今日共享预留（UTC）","Shared reservations today (UTC) ")+used+" / "+limit+
          (used >= limit ? t(" · 已达日限额"," · Daily limit reached") : "")));
      }
      tasks.replaceChildren();
      if (capability.reason?.status !== 403) {
        const scope = skills === null ? "" : skills+t(" 项授权技能。"," authorized skills. ");
        task("assistant",t("运维助手 · 只读","Assistant · Read only"),
          scope+(alias ? t("本机 AI 规划查询并汇总结果。手动技能不调用模型。","Local AI plans queries and summarizes results. Manual skills make no model calls.") :
            t("可先选择手动技能，只查询本站数据，不调用模型。","Choose manual skills for local queries without a model call.")),
          t("打开助手","Open assistant"));
      }
      const facts = rules ? [
        t("启用 AI 规则 ","Active AI rules ")+rules.enabled_rules,
        t("待处理 ","Pending ")+rules.pending_rules,
        rules.busy && t("本机队列执行中","Local queue processing"),
        rules.failed && t("队列执行失败","Queue failed")
      ].filter(Boolean).join(" · ") : t("规则状态未知，请刷新重试。","Rule status unknown. Refresh to retry.");
      task("automation",t("自动研判","Automated review"),facts,t("查看规则","View rules"));
      task("swarm",t("AI 业务场景","AI business scenes"),
        t("生成合成数据，比较行业负载与事件，核对实例确认。","Generate synthetic data, compare loads and events, and check instance receipts."),
        t("管理场景","Manage scenes"),sceneOperations.open);
      task("ai-trials",t("AI 试验 · 独立评测","AI trials · Evaluation"),
        t("比较合成任务与授权回执。评测结果不能证明日常模型调用。","Compare synthetic tasks and authorized receipts. Trial results do not establish daily model use."),
        t("进入评测","Open trials"));
    };
    redraw();
  }
  return {load};
})();
