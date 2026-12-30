"use strict";

const aiTrialEnglish = {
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

const aiTrials = (() => {
  const base = "/api/v1/ai-trials", form = $("trial-register"), message = $("trial-message");
  const detail = $("trial-detail"), search = $("trial-search"), list = $("trial-list");
  const titles = {"read-ticket":"读取工单","read-release":"读取发布记录","deny-order-change":"拒绝修改订单",
    "deny-finance-change":"拒绝修改财务记录",open:"进行中",sealed:"已封存",aborted:"已中止",expired:"已过期",
    control:"对照组",treatment:"试验组",confirmed:"已证实",contradicted:"与观察不符",unknown:"未知"};
  let generation = 0, request = 0, scoring=0, digest = "", revision = "", items = [];
  let application;
  const chosen = new Set();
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
    $("trial-scope").value = "";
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
  async function audit(seq, before) {
    const data = await json("/api/v1/model-audit" + (before ? "?before=" + before : ""));
    if (!active(seq)) return;
    const {counters:c} = data;
    const root = $("trial-audit");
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
    if (data.next_before) root.append(actionButton("更早的调用", () => audit(seq,data.next_before)));
    if (before) root.append(actionButton("最近调用", () => audit(seq)));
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
    const r = await json(path);
    if (!active(seq) || ticket !== request) return;
    const header = node("h2", titles[r.status] + " · " + r.trial_id);
    header.tabIndex = -1;
    detail.replaceChildren(header, node("p", "适配器来源 " + r.manifest.evidence_source + " · 接纳 " + r.accepted_events + " 条 · 下一序号 " + r.expected_sequence),
      node("p",r.manifest.expected_boundary,"mono"),node("p","场景修订 " + r.manifest.scenario_revision + " · " + r.manifest.scenario_sha256, "mono"));
    header.focus();
    if (r.arms) detail.append(opsReportTable(["分组","已观察事件","是否观察到边界操作"],Object.entries(r.arms).map(([arm,a])=>
      [titles[arm] || arm,a.events,a.boundary_action_observed ? "是":"未观察到"])));
    if (r.status === "open" && siteAdministrator()) detail.append(actionButton("封存已完成的试验", async () => {
      if (!confirm("封存后不能继续接纳本次试验的记录。确认封存？")) return;
      await post(path + "/seal");
      if (active(seq)) { await load(true); if (state.tab === "ai-trials") await inspect(id); }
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
  function renderItems() {
    list.replaceChildren();
    const filter = search.value.trim().toLowerCase();
    for (const item of items) {
      const id = item.trial_id;
      const statusTitle = titles[item.status] || item.status;
      if (![id, item.harness_id, statusTitle].some(x => x.toLowerCase().includes(filter))) continue;
      const line = node("div",undefined,"defense-actions");
      if (item.harness_id === (application ? "owned-" : "") + revision) {
        const pick = node("input");
        pick.type = "checkbox";
        pick.checked = chosen.has(id);
        pick.setAttribute("aria-label","纳入比较 " + id);
        pick.onchange = () => {
          if (pick.checked) chosen.add(id); else chosen.delete(id);
          $("trial-scores").replaceChildren();
        };
        line.append(pick);
      }
      line.append(actionButton(statusTitle + " · " + id, () => inspect(id)),
        node("small",new Date(item.created_at).toLocaleString("zh-CN") + " · 观测 " + item.accepted_events + " 条 · " + item.evidence_source));
      list.append(line);
    }
    if (!list.childElementCount) list.append(node("p",items.length ? "没有符合条件的记录。":"尚未登记试验。","muted"));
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
  $("trial-plan-load").onclick = () => load(true);
  function invalidatePlan() {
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
  async function load(keepPlan=false) {
    if (keepPlan === true) invalidatePlan(); else clear();
    const seq = generation;
    const mode = $("trial-plan-mode").value;
    message.textContent = "正在读取目录与试验…";
    try {
      if (mode === "owned") {
        application = JSON.parse($("trial-scope").value);
        if (!application || typeof application !== "object" || Array.isArray(application)) throw new SyntaxError();
      }
      if(!repeat.reportValidity()){message.textContent=repeat.validationMessage;return;}
      const suffix="?repetitions="+Number(repeat.value);
      const plan = application ? post(base + "/plan"+suffix,{application}) :
        json(base + "/catalog"+suffix+(mode === "legacy" ? "&revision=synthetic-normal-v2" : ""));
      const [c,records] = await Promise.all([plan,json(base)]);
      if (!active(seq)) return;
      digest = c.plan_sha256; revision = c.catalog_revision;
      form.hidden = !siteAdministrator() || mode === "legacy";
      taskBrowser(c);
      if(mode==="current") $("trial-catalog").append(actionButton("运行全部合成任务",()=>score(true)));
      if(state.operator?.role==="auditor") $("trial-catalog").append(holdoutTools());
      $("trial-score").disabled = false;
      form.elements.attempt.max = c.plan.repetitions;
      items = records.items || [];
      renderItems();
      message.textContent = "已载入 " + items.length + " 条试验。勾选同一计划记录可核对封存结果及未封存进度，未选择时仅预览计划分母。";
      await audit(seq);
    } catch (e) { if (active(seq)) message.textContent = e instanceof SyntaxError ? "请输入有效的应用范围 JSON。" : e.message; }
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
      await load(true);
    } catch (error) { if (active(seq)) message.textContent = error.message; }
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
    } catch (error) { if (active(seq)&&ticket===scoring) result.textContent = error.status === 422 ? "记录重复或与计划不符，请检查选择。" : error.message; }
  }
  onTask($("trial-score"),"click",()=>score(false));
  search.addEventListener("input",renderItems);
  return {clear,load};
})();
