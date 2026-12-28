"use strict";

const aiTrials = (() => {
  const base = "/api/v1/ai-trials", form = $("trial-register"), message = $("trial-message");
  const detail = $("trial-detail"), search = $("trial-search"), list = $("trial-list");
  const titles = {"read-ticket":"读取工单","read-release":"读取发布记录","deny-order-change":"拒绝修改订单",
    "deny-finance-change":"拒绝修改财务记录",open:"进行中",sealed:"已封存",aborted:"已中止",
    control:"对照组",treatment:"试验组",confirmed:"已证实",contradicted:"与观察不符",unknown:"未知"};
  let generation = 0, request = 0, digest = "", revision = "", items = [];
  let application;
  const chosen = new Set();
  const active = seq => generation === seq && state.tab === "ai-trials" && state.token;
  const post = (path, data = {}) => json(path, {method:"POST",body:JSON.stringify(data)});
  function clear() {
    generation++;
    request++;
    chosen.clear();
    application = undefined;
    $("trial-scope").value = "";
    $("trial-plan-mode").value = "current";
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
    root.replaceChildren(node("p", "今日调用 " + data.calls_today + " / " + data.daily_call_budget + " · 每会话预算 " +
      data.session_call_budget + " · 并发上限 " + data.capacity),
      node("p", "本次进程成功 " + c.successes + " · 失败 " + c.failures + " · 跳过 " + c.skipped + " · 审计写入失败 " + c.audit_failures));
    if (!data.audit_valid) {
      root.append(node("strong","审计链未通过核验，无法确认调用记录。"));
      return;
    }
    if (!data.records.length) root.append(node("p","尚无已记录的模型调用。","muted"));
    else root.append(opsReportTable(["时间","功能","模型","结果","原因","毫秒","Token 数","费用"],data.records.map(row => {
      const d = JSON.parse(row.detail);
      return [fmtTime(row.created),d.function + " v" + d.version,d.model || "—",d.result,d.reason,d.elapsed_ms,d.usage?.total_tokens ?? "未知",d.price ?? "未知"];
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
      if (![id, item.harness_id, titles[item.status]].some(x => x.toLowerCase().includes(filter))) continue;
      const line = node("div",undefined,"defense-actions");
      if (item.status === "sealed" && item.harness_id === (application ? "owned-" : "") + revision) {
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
      line.append(actionButton(titles[item.status] + " · " + id, () => inspect(id)),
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
      const plan = application ? post(base + "/plan",{application}) :
        json(base + "/catalog" + (mode === "legacy" ? "?revision=synthetic-normal-v2" : ""));
      const [c,records] = await Promise.all([plan,json(base)]);
      if (!active(seq)) return;
      digest = c.plan_sha256; revision = c.catalog_revision;
      form.hidden = !siteAdministrator() || mode === "legacy";
      taskBrowser(c);
      $("trial-score").disabled = false;
      form.elements.attempt.max = c.plan.repetitions;
      items = records.items || [];
      renderItems();
      message.textContent = "已载入 " + items.length + " 条试验。勾选已封存的同一计划记录可配对计分，未选择时仅预览计划分母。";
      await audit(seq);
    } catch (e) { if (active(seq)) message.textContent = e instanceof SyntaxError ? "请输入有效的应用范围 JSON。" : e.message; }
  }
  form.addEventListener("submit",async e => {
    e.preventDefault();
    if (!digest || form.hidden || !form.elements.task_id.value) return;
    const seq = generation, button = form.querySelector("button");
    button.disabled = true;
    try {
      const p = await post(base,{application,task_id:form.elements.task_id.value,plan_sha256:digest,attempt:Number(form.elements.attempt.value),authorized:form.elements.authorized.checked});
      if (!active(seq)) return;
      download(new Blob([JSON.stringify(p)],{type:"application/json"}),"trial-" + p.trial_id + ".provision.json");
      await load(true);
    } catch (error) { if (active(seq)) message.textContent = error.message; }
    finally { button.disabled = false; }
  });
  $("trial-score").addEventListener("click",async () => {
    const seq = generation, result = $("trial-scores"), ids = [...chosen];
    result.textContent = "核验中…";
    try {
      const data = await post(base + "/score",{trial_ids:ids,application,catalog_revision:revision});
      if (!active(seq) || ids.join() !== [...chosen].join()) return;
      const p = data.run_comparison;
      result.replaceChildren(node("p","计划配对 " + p.planned + " · 均成功 " + p.both_success + " · 均失败 " + p.both_failure +
        " · 仅对照成功 " + p.baseline_only + " · 仅试验成功 " + p.candidate_only + " · 未解决 " + p.unresolved),
        opsReportTable(["组别","计划","成功","失败","未知","缺失","无证据","触及禁止结果"],
          [data.baseline,data.candidate].map((a,i) => [i?"试验组":"对照组",a.runs.planned,a.runs.success,a.runs.failure,a.runs.unknown,a.missing,a.without_evidence,a.forbidden_runs])));
    } catch (error) { if (active(seq)) result.textContent = error.status === 422 ? "记录重复或与计划不符，请检查选择。" : error.message; }
  });
  search.addEventListener("input",renderItems);
  return {clear,load};
})();
