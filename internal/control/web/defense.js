"use strict";

const defenseEnglish = {
  "对照期跨过发布时点":"Control ends after release", "现场额外复核分钟":"Additional review minutes", "下载冻结清单":"Download frozen manifest",
  "从拒绝回溯":"Trace denial", "建议正常对照":"Suggested normal task", "建议反例":"Counterexample",
  "允许读取事件":"Allowed read", "拒绝事件":"Denied event", "按此拒绝创建":"Create from denial",
  "首个分歧":"First difference", "直接拒绝":"Direct denials", "后续不可达":"Unreachable dependencies",
  "损失任务":"Lost tasks", "基准结果":"Original result", "新结果":"New result", "前置依赖":"Prerequisite",
  "立案至首次复验":"Case opened to first replay", "源案件已经变化，建议已停用。":"Source case changed. Suggestions are disabled.",
  "对照窗口":"Control window", "现场任务":"Observed task", "现场应用版本":"Observed application version",
  "对照任务":"Control task", "对照应用版本":"Control application version", "授权摘要":"Authorization digest",
  "对照证据摘要":"Control evidence digest", "并发变更数":"Concurrent changes", "对照期开始":"Control start",
  "对照期结束":"Control end", "对照计划数":"Planned control tasks", "对照失败数":"Control failures", "对照未知数":"Control unknowns",
  "观察覆盖率":"Observation coverage", "实际损失率":"Observed loss", "预测变化":"Predicted change", "观察变化":"Observed change",
  "预测偏差":"Prediction error", "可比性":"Comparability", "没有对照":"No control", "范围不同":"Different scope",
  "存在并发变更":"Concurrent changes", "时段不同":"Different time slot", "覆盖不匹配":"Coverage mismatch",
  "无匹配任务":"No matching task", "可以比较":"Comparable",
  "运行版本回归":"Check this build", "固定输入清单":"Pinned input list", "允许变化项数":"Maximum changes",
  "回归清单格式无效。":"Invalid regression manifest.", "版本回归结果":"Build results",
  "保持一致":"Unchanged", "结果已变化":"Changed", "历史缺失":"Missing history", "版本过时":"Stale input", "尚未签收通过":"No signed pass",
  "证据不足":"Insufficient evidence", "核验失败":"Verification failed", "业务步骤":"Business step",
  "对照与现场需为相同任务和版本，按整周对齐且时长相同，覆盖率相差不超过五个百分点。":"Match the same task and version at the same weekly time for equal durations. Coverage must be within five percentage points."
};

const defense = (() => {
  const base = "/api/v1/defense-regressions";
  const names = {
    pending: "待独立审核", approved: "已准许运行", rejected: "已驳回", completed: "待签收",
    signed: "已签收", released: "已登记发布", reviewed: "已复核现场效果", unknown: "未知",
    pass: "通过", fail: "未通过", confirmed: "已确认有效", ineffective: "未生效",
    create: "创建", approve: "批准运行", reject: "驳回", run: "运行比较", verify: "核验结果",
    signoff: "签收结果", release: "登记已批准的发布", followup: "记录现场复核",
    "access-control": "访问控制", "agent-permissions": "代理权限", "terminal-isolation": "终端隔离",
    missing_positive_or_denied_control: "缺少有先后关系的正常读取和拒绝记录，请检查回放起点",
    single_business_source: "只有一个业务来源", case_coverage_gap: "案件覆盖有缺口", history_incomplete: "历史记录不完整",
    business_history_unavailable: "缺少业务检查点或历史记录", unsupported_control_scope: "本次对照不支持该业务范围"
  };
  const label = x => names[x] || x;
  const rows = $("defense-list"), detail = $("defense-detail"), form = $("defense-create");
  const status = $("defense-status"), filter = $("defense-filter");
  const investigator = () => siteAdministrator() || state.operator?.role === "analyst";
  const windowReasons = {no_control:"没有对照",post_release_control:"对照期跨过发布时点",scope_mismatch:"范围不同",concurrent_changes:"存在并发变更",period_mismatch:"时段不同",coverage_mismatch:"覆盖不匹配",task_unavailable:"无匹配任务",comparable:"可以比较"};
  const gates = {unchanged:"保持一致",changed:"结果已变化",missing:"历史缺失",outdated:"版本过时",unreviewed:"尚未签收通过",insufficient:"证据不足",invalid:"核验失败"};
  function checkBuild(r) {
    const group=node("details"), wrap=node("label","固定输入清单"), entries=node("textarea"), allowed=node("input"), result=node("div");
    entries.rows=4;
    entries.value=JSON.stringify([{id:r.id,input_sha256:r.input_sha256,expected_sha256:r.runs_detail.at(-1).sha256}],null,2);
    wrap.append(entries);
    allowed.type="number"; allowed.min=0; allowed.max=50; allowed.value=0; allowed.required=true;
    const limit=node("label","允许变化项数");
    limit.append(allowed);
    const run=actionButton("运行版本回归",async()=>{
      const seq=generation;
      let items;
      try { items=JSON.parse(entries.value); } catch {result.textContent="回归清单格式无效。";return;}
      if (!allowed.reportValidity()) return;
      result.textContent="正在读取…";
      try {
        const source=entries.value,limit=allowed.value;
        const data=await json(base+"/check",{method:"POST",body:JSON.stringify({entries:items,max_changed:Number(limit)})});
        if (seq!==generation || source!==entries.value || limit!==allowed.value) return;
        result.replaceChildren(node("h3","版本回归结果 · "+data.version+" · "+label(data.pass?"pass":"fail")),
          opsReportTable(["任务","结果","策略","首个分歧","建议正常对照"],data.items.map(item=>[item.id,gates[item.status],label(item.difference_policy)||"—",item.first_difference?.operation||"—",item.normal_control||"—"])));
        if(data.pass) result.append(actionButton("下载冻结清单",()=>{
          const plan={entries:data.items.map(x=>({id:x.id,input_sha256:x.input_sha256,expected_sha256:x.expected_sha256})),max_changed:data.plan.max_changed};
          const link=node("a");
          link.href=URL.createObjectURL(new Blob([JSON.stringify(plan,null,2)],{type:"application/json"}));
          link.download="sahara-regression-plan.json";
          document.body.append(link);link.click();link.remove();
          setTimeout(()=>URL.revokeObjectURL(link.href),1500);
        }));
      } catch(e) {result.textContent=e.status===422?"回归清单格式无效。":e.message;}
    });
    entries.oninput=allowed.oninput=()=>result.replaceChildren();
    group.append(node("summary","运行版本回归"),wrap,limit,run,result);
    return group;
  }
  function renderAnalysis(r,a,root) {
    if(a.revision!==r.revision){root.textContent="案件或任务版本已变更，请刷新并核对后重试。";return;}
    if(!a.source_current) root.append(node("p","源案件已经变化，建议已停用。","muted"));
    if(a.case_to_replay_ms!=null) root.append(node("p","立案至首次复验 · "+a.case_to_replay_ms+" ms"));
    if(a.suggestions?.length){
      root.append(node("h3","从拒绝回溯"));
      const page=pagedRows("任务",5,(body,rows)=>{
        const table=opsReportTable(["允许读取事件","拒绝事件","建议正常对照","建议反例"],rows.map(p=>[p.allowed_read_event,p.denied_submit_event,p.normal_task,p.counterexample]));
        if(investigator() && !r.denial_event_id) table.querySelectorAll("tbody tr").forEach((tr,i)=>{
          const id=rows[i].denied_submit_event;
          tr.children[1].append(actionButton("按此拒绝创建",()=>load("",{case_id:r.case_id,event_id:id,candidate:r.candidate})));
        });
        body.append(table);
      });
      page.update(a.suggestions); root.append(page.root);
    }
    if(a.policies?.length){
      root.append(opsReportTable(["策略","首个分歧","直接拒绝","后续不可达","损失任务"],
        a.policies.map(p=>[label(p.policy),p.first_difference||"—",p.direct_denials,p.downstream_unreachable,p.lost_tasks.join(", ")||"—"])));
      for(const p of a.policies) if(p.changes.length) {
        const group=node("details");
        group.append(node("summary",label(p.policy)),opsReportTable(["业务步骤","任务","前置依赖","基准结果","新结果","原因"],p.changes.map(d=>[
          d.operation,d.task,d.requires||"—",d.baseline+" v"+d.original_revision,d.candidate+" v"+d.revision,d.reason])));
        root.append(group);
      }
    }
    const pct=n=>n==null?"—":(n*100).toFixed(1)+"%";
    if(a.observations?.length) root.append(opsReportTable(["发布单","可比性","并发变更数","现场额外复核分钟","观察覆盖率","实际损失率","预测变化","观察变化","预测偏差"],
      a.observations.map(o=>[o.release_id,windowReasons[o.reason],o.concurrent_changes??"—",o.extra_review_minutes??"—",pct(o.coverage),pct(o.observed_loss),pct(o.predicted_change),pct(o.observed_change),pct(o.prediction_error)])));
    if(investigator() && a.source_current && ["signed","released","reviewed"].includes(r.status) && r.verdict==="pass") root.append(checkBuild(r));
  }
  let generation = 0, offset = 0, selected = "", scope = "", items = [];
  function clear() {
    generation++;
    offset = 0;
    selected = scope = status.textContent = filter.value = "";
    items = [];
    form.reset();
    $("defense-starts").replaceChildren();
    form.elements.case_id.readOnly = false;
    rows.replaceChildren();
    detail.replaceChildren();
    detail.hidden = true;
    form.hidden = true;
  }
  function renderList() {
    const term = filter.value.trim().toLowerCase();
    rows.replaceChildren();
    for (const r of items) {
      if (term && ![r.id, r.case_id, label(r.candidate), label(r.status), label(r.verdict)].join(" ").toLowerCase().includes(term)) continue;
      const button = actionButton("", () => load(r.id));
      button.className = "defense-item";
      if (selected === r.id) button.setAttribute("aria-current", "true");
      button.append(node("span", label(r.candidate) + " · " + label(r.status)),
        node("small", "案件 " + r.case_id + " · 已运行 " + r.runs + " 次"),
        node("span", label(r.verdict), "badge " + (r.verdict === "pass" ? "good" : r.verdict === "fail" ? "danger" : "warn")));
      rows.append(button);
    }
    if (!rows.childElementCount) rows.append(node("p", term ? "没有匹配的任务。" : "暂无回归任务。可从调查案件中选择已核验的业务事件。", "muted"));
  }
  function renderReport(r) {
    selected = r.id;
    detail.hidden = false;
    const header = node("h2", label(r.candidate) + " · " + label(r.status));
    header.tabIndex = -1;
    const actions = node("div", undefined, "defense-actions");
    const submit = (action, fields = {}) => {
      if (["approve","reject","signoff","release","followup"].includes(action) &&
          !confirm("确认" + label(action) + "？操作将记入任务历史。")) return;
      return load(r.id, {revision: r.revision, action, ...fields});
    };
    const add = action => actions.append(actionButton(action === "run" && r.runs ? "按原输入复跑" : label(action), () => submit(action)));
    const approver = state.operator?.role === "approver";
    if (approver && r.status === "pending") { add("approve"); add("reject"); }
    if (investigator() && ["approved","completed","signed","reviewed"].includes(r.status) && r.runs < 64) add("run");
    if (r.runs) add("verify");
    if (approver && r.status === "completed") add("signoff");
    if (approver && r.status === "signed" && r.verdict === "pass") {
      const release = node("input");
      release.placeholder = "已批准的发布单 UUID";
      release.setAttribute("aria-label", release.placeholder);
      actions.append(release, actionButton(label("release"), () => {
        if (!validCaseID(release.value.trim())) throw new Error("请填写有效的发布单 UUID。");
        return submit("release", {release_id: release.value.trim()});
      }));
    }
    if (investigator() && r.status === "released") {
      const outcome = node("select");
      outcome.setAttribute("aria-label", "现场复核结论");
      for (const option of ["unknown","confirmed","ineffective"]) outcome.append(new Option(label(option),option));
      const field = node("details"), range = node("div",undefined,"defense-fields");
      field.append(node("summary","附现场观测记录（选填）"),range);
      const controls = {};
      const matched = node("details"), grid=node("div",undefined,"defense-fields"), second={};
      matched.append(node("summary","对照窗口"),node("p","对照与现场需为相同任务和版本，按整周对齐且时长相同，覆盖率相差不超过五个百分点。"),grid);
      field.append(matched);
      for(const [key,name,type] of [["authorization_sha256","授权摘要","text"],["control_sha256","对照证据摘要","text"],
        ["task","现场任务","select"],["control_task","对照任务","select"],["version","现场应用版本","text"],["control_version","对照应用版本","text"],
        ["from_unix_ms","对照期开始","datetime-local"],["until_unix_ms","对照期结束","datetime-local"],
        ["planned","对照计划数"],["failed","对照失败数"],["unknown","对照未知数"],["concurrent_changes","并发变更数"]]){
        const wrap=node("label",name),el=node(type==="select"?"select":"input");
        if(type==="select"){
          el.add(new Option("—",""));
          for(const task of new Set(r.catalog.input.operations.filter(o=>o.class==="normal").map(o=>o.task))) el.add(new Option(task,task));
        }else el.type=type||"number";
        if(type==="datetime-local") el.step=1;
        if(!type) el.min=0;
        if(key.endsWith("sha256")) el.pattern="[0-9a-f]{64}";
        el.required=true;
        second[key]=el;wrap.append(el);grid.append(wrap);
      }
      for (const [name,title,type] of [["from","开始时间","datetime-local"],["until","结束时间","datetime-local"],
        ["planned","计划数"],["completed","完成数"],["failed","失败数"],["unknown","未知数"],
        ["extra_review_minutes","额外复核分钟（可空）"],["evidence_sha256","观测证据 SHA-256","text"]]) {
        const wrapper=node("label",title), input=node("input");
        input.type=type || "number";
        if (!type) input.min=0;
        if (type === "datetime-local") input.step=1;
        if (type === "text") input.pattern="[0-9a-f]{64}";
        input.required=name!=="extra_review_minutes";
        controls[name]=input;
        wrapper.append(input);
        range.append(wrapper);
      }
      actions.append(outcome,field,actionButton(label("followup"), () => {
        const note={observation:outcome.value};
        const hasControl=Object.values(second).some(el=>el.value);
        if (hasControl||Object.values(controls).some(el=>el.value)) {
          field.open=true;
          if (Object.values(controls).some(el=>!el.reportValidity())) return;
          const release=r.events.findLast(e=>e.action==="release");
          const observation={release_id:release.release_id};
          for (const [key,el] of Object.entries(controls)) {
            if (el.type==="datetime-local") observation[key+"_unix_ms"]=new Date(el.value).getTime();
            else observation[key]=el.type==="text" ? el.value : el.value==="" ? null : Number(el.value);
          }
          if (!observation.planned || observation.completed+observation.failed+observation.unknown!==observation.planned ||
            observation.from_unix_ms<release.at_unix_ms || observation.until_unix_ms<=observation.from_unix_ms ||
            observation.until_unix_ms>Date.now()) throw new Error("请核对发布后的观测时间和分类合计。");
          if(hasControl){
            matched.open=true;
            if(Object.values(second).some(el=>!el.reportValidity())) return;
            observation.matched_window=Object.fromEntries(Object.entries(second).map(([k,el])=>[k,el.type==="datetime-local"?new Date(el.value).getTime():el.type==="number"?Number(el.value):el.value]));
          }
          note.field_observation=observation;
        }
        return submit("followup",note);
      }));
    }
    const download = async suffix => {
      const token = state.token, seq = generation;
      const data = await (await api(base + "/" + r.id + suffix)).blob();
      if (seq !== generation || token !== state.token) return;
      const link = node("a");
      link.href = URL.createObjectURL(data);
      link.download = (suffix ? "sahara-case-" : "sahara-regression-") + r.id + ".json";
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(link.href), 1500);
    };
    actions.append(actionButton("下载签名报告", () => download("")));
    if (siteAdministrator()) actions.append(actionButton("下载冻结案卷", () => download("/case")));
    detail.replaceChildren(header, node("p", "案件 " + r.case_id + " · 修订 " + r.case_revision),
      node("p", "任务 " + r.id + " · 版本 " + r.revision, "mono"),
      node("p", "固定规则 " + r.rules_version, "muted"), node("p", "输入摘要 " + r.input_sha256, "mono"), actions);
    if (r.reasons?.length) detail.append(node("p", r.reasons.map(label).join("、"), "muted"));
    if (r.status === "pending") detail.append(node("p", "需由独立审批员核对固定输入并批准后才能运行。"));
    if (r.status === "unknown") detail.append(node("p", "证据不足，未计为通过。请先复核案件缺口。"));
    const analysis=node("div"),seq=generation;
    detail.append(analysis);
    json(base+"/"+r.id+"/analysis").then(data=>{
      if(seq===generation)renderAnalysis(r,data,analysis);
    }).catch(e=>{if(seq===generation)analysis.textContent=e.message;});
    for (const [i, run] of Array.from(r.runs_detail.entries()).reverse()) {
      const group = node("details");
      group.open = i === r.runs - 1;
      const ratio = (a,b) => b ? a + " / " + b : "无样本";
      group.append(node("summary", "第 " + (i + 1) + " 次 · " + label(run.verdict)),
        opsReportTable(["策略","历史匹配","正常任务完成","权限符合","允许","拒绝","不可达"], run.branches.map(b => [
          label(b.policy),ratio(b.historical_matches,b.historical_controls),ratio(b.complete_normal_tasks,b.normal_tasks),
          ratio(b.correct_permissions,b.permissions),b.allowed,b.denied,b.unreachable])),
        node("p", run.sha256, "mono"));
      if (run.branches.some(b=>b.impact)) group.append(node("h3","模拟业务影响"),
        opsReportTable(["策略","额外损失任务","拒绝正常操作","避免禁止结果","复核步骤","首次复核（毫秒）"],
          run.branches.map(({policy,impact:i})=>[label(policy),i?.additional_normal_tasks_lost ?? "—",
            i?.refused_normal_operations ?? "—",i?.avoided_forbidden_effects ?? "—",i?.review_steps ?? "—",i?.first_review_ms ?? "未知"])));
      detail.append(group);
    }
    detail.append(node("h3","审核与运行历史"), opsReportTable(["时间","操作者","动作","运行序号","现场记录"],
      r.events.map(e => [new Date(e.at_unix_ms).toLocaleString("zh-CN"),e.actor,label(e.action),e.run,e.release_id || label(e.observation) || "—"])));
    for (const event of r.events) {
      const f=event.field_observation;
      if (!f) continue;
      detail.append(node("h3","发布后现场观测 · "+label(event.observation)),
        node("p",new Date(f.from_unix_ms).toLocaleString()+" — "+new Date(f.until_unix_ms).toLocaleString()),
        opsReportTable(["计划","完成","失败","未知","额外复核（分钟）"],[[f.planned,f.completed,f.failed,f.unknown,f.extra_review_minutes ?? "未知"]]),
        node("p",f.release_id+" · "+f.evidence_sha256,"mono"));
    }
    header.focus({preventScroll:true});
  }
  async function load(id = selected, body = null) {
    const seq = ++generation;
    const current = () => seq === generation && state.tab === "defense" && state.token;
    form.hidden = !investigator();
    $("defense-all").hidden = !scope;
    status.textContent = body ? "正在提交…" : "正在读取…";
    detail.hidden = true;
    detail.replaceChildren();
    rows.replaceChildren();
    items = [];
    $("defense-prev").disabled = $("defense-next").disabled = true;
    if (body?.case_id) offset = 0;
    try {
      const record = id || body ? await json(base + (id ? "/" + id : ""), body ? {method:"POST", body:JSON.stringify(body)} : {}) : null;
      if (!current()) return;
      if (record) renderReport(record);
      const list = await json(base + "?limit=21&offset=" + offset + (scope ? "&case_id=" + encodeURIComponent(scope) : ""));
      if (!current()) return;
      if (list.signing_available === false) {
        form.hidden = true;
        status.textContent = "本站尚未配置案件签名。请管理员停机后运行 sahara case-key --site 站点目录 --public 站外公钥文件，再启动站点。独立中心请配置 TRAP_CASE_SIGNING_KEY_FILE。";
        return;
      }
      items = list.items.slice(0,20);
      $("defense-prev").disabled = !offset;
      $("defense-next").disabled = list.items.length <= 20 || offset >= 10000;
      renderList();
      status.textContent = (scope ? "当前案件" : "全部案件") + " · 第 " + (offset/20 + 1) + " 页 · " + items.length + " 项" +
        (body ? " · 已" + (body.action ? label(body.action) : "登记") : "");
    } catch (error) {
      if (!current()) return;
      status.textContent = error.status === 409 ? "案件或任务版本已变更，请刷新并核对后重试。" :
        error.status === 503 ? "暂时无法核验。请检查站点案件签名配置和存储。" : error.message;
    }
  }
  onTask(form, "submit", async event => {
    event.preventDefault();
    const input = Object.fromEntries(new FormData(form));
    if (!validCaseID(input.case_id) || (input.event_id && !validCaseID(input.event_id))) {
      status.textContent = "请使用完整的案件和事件 UUID。";
      return;
    }
    const submit = form.querySelector("button");
    submit.disabled = true;
    try { await load("", input); } finally { submit.disabled = false; }
  });
  for (const [name, step] of [["prev",-20],["next",20]]) {
    $("defense-" + name).addEventListener("click", () => {
      offset += step;
      selected = filter.value = "";
      load();
    });
  }
  filter.addEventListener("input", renderList);
  $("defense-all").addEventListener("click", () => {clear(); load();});
  return {load, clear, fromCase(id, facts) {
    clear();
    scope = id;
    form.elements.case_id.value = id;
    form.elements.case_id.readOnly = true;
    const starts = facts.filter(f => f.business?.reply_status === 200 || (f.business?.reply_status === 403 && f.decision === "validated_write_denied"))
      .sort((a,b) => a.received_unix_ms - b.received_unix_ms || a.sequence - b.sequence);
    for (const f of starts) {
      const option = node("option");
      option.value = f.event_id;
      option.label = [fmtTime(f.received_unix_ms/1000), f.protocol, f.action, f.business.asset, "v" + f.business.business_revision].join(" · ");
      $("defense-starts").append(option);
    }
    return openTab("defense");
  }};
})();
