"use strict";

function caseSourcesPanel(data) {
  const panel = node("details",undefined,"source-history");
  const zh = timeline.language === "zh", t = (cn,en) => zh ? cn : en;
  const title = node("summary",t("跨来源引用与复核","Source references and reviews"));
  const status = node("p",undefined,"muted"), history = node("div");
  const token = state.token, gen = investigationCase.generation;
  const current = () => panel.isConnected && caseCurrent(gen,token);
  const path = "/api/v1/cases/" + data.case.case_id + "/sources";
  const names = {
    external_observation:t("外部观测","External observation"),trial_report:t("试验报告","Trial report"),
    regression:t("回归输入","Regression input"),sample_digest:t("样本保管","Sample custody"),
    sample_analysis:t("静态分析","Static analysis")
  };
  const statuses = {
    retained_digest_verified:"留存摘要已核验",sealed_report_verified:"封存报告已核验",signed_input_verified:"已验签回归输入",
    custody_unverified:"保管待独立核验",case_revised:"案件已修订",withdrawal:"撤回操作",withdrawn:"已撤回",
    event_missing:"事件缺失",retention_pruned:"已超出留存",digest_mismatch:"摘要冲突",binding_mismatch:"绑定不符",
    regression_unavailable:"回归不可查",trial_unavailable:"试验不可查",external_unavailable:"外部来源不可查"
  };
  const canEdit = ["analyst","administrator"].includes(state.operator?.role);
  let request = 0, pending, busy = false, watermark = "";
  status.setAttribute("role","status");
  panel.append(title,node("p",t("摘要只核对引用材料。业务关系由复核人判断，样本保管需单独核验。",
    "Digests verify material only. Review relationships and custody separately.")),status,history);
  async function submit(input) {
    if (busy || !current()) return;
    const key = JSON.stringify(input);
    if (pending?.key !== key) pending = {key,body:JSON.stringify({...input,revision:data.case.revision,operation_id:crypto.randomUUID()})};
    busy = true;
    try {
      await json(path,{method:"POST",body:pending.body});
      if (!current()) return;
      pending = null;
      await load(0);
    } catch (err) {
      if (current()) status.textContent = err.status === 409 ? t("请核对案卷版本、来源和摘要后重试。","Check the revision, source and digest.") : err.message;
    } finally { busy=false; }
  }
  async function load(offset, continueSnapshot=false) {
    const seq = ++request;
    if (!continueSnapshot) watermark="";
    const query = new URLSearchParams({offset:String(offset),limit:"10"});
    if (continueSnapshot && watermark) query.set("watermark",watermark);
    status.textContent = t("正在核查来源…","Checking sources…");
    try {
      const result = await json(path+"?"+query);
      if (!current() || seq !== request) return;
      if (result.revision !== data.case.revision) throw new Error(caseText("conflict"));
      if (!/^[a-f0-9]{64}$/.test(result.watermark || "") || (continueSnapshot && result.page_consistency !== "watermark_matched")) throw new Error(t("来源快照无法核对。","Source snapshot could not be verified."));
      watermark=result.watermark;
      status.textContent = t("引用与撤回记录 ","Decisions: ") + result.total + t(" · 已固定本站引用水位，源可用性实时核查"," · Case reference watermark fixed; source availability rechecked");
      history.replaceChildren();
      for (const item of result.items) {
        const row = node("details");
        const stateText = zh ? statuses[item.state] || "未知 · " + item.state : item.state;
        row.append(node("summary",[names[item.kind],stateText,item.actor,new Date(item.at_unix_ms).toLocaleString()].filter(Boolean).join(" · ")),
          node("p",[item.event_id,item.source_id,item.record_id,item.withdraws,item.analysis?.result].filter(Boolean).join(" → "),"mono"),
          node("p",item.sha256 || item.audit_sha256,"mono"),node("p",item.operation_id,"mono"));
        if (canEdit && item.action === "associate" && item.state !== "withdrawn") {
          row.append(actionButton(t("撤回引用","Withdraw"),() => {
            if (confirm(t("撤回此引用并保留审核记录？","Withdraw and retain the audit record?")+"\n"+item.record_id))
              return submit({action:"withdraw",withdraws:item.operation_id});
          }));
        }
        history.append(row);
      }
      if (offset) history.append(actionButton(t("上一页","Previous"),()=>load(offset-10,true)));
      if (offset+10 < result.total) history.append(actionButton(t("下一页","Next"),()=>load(offset+10,true)));
    } catch (err) {
      if (current() && seq === request) {
        watermark="";
        history.replaceChildren(actionButton(t("刷新来源","Refresh sources"),()=>load(0)));
        status.textContent=err.status===409 ? t("来源历史或案件材料已更新，请从第一页重新核查。","Source history or case material changed. Refresh from the first page.") : err.message;
      }
    }
  }
  panel.ontoggle = () => { if (panel.open) load(0); else request++; };
  if (!canEdit || !data.facts.length) {
    if (!canEdit) panel.append(node("p",t("请使用具名调查员或管理员账号登记。","Use a named analyst or administrator account to register.")));
    return panel;
  }
  const form = node("form",undefined,"defense-fields");
  function field(title,type="input") {
    const label=node("label",title), input=node(type);
    input.required=true;
    label.append(input);
    form.append(label);
    return input;
  }
  const kind=field(t("来源类型","Type"),"select"), event=field(t("事件","Event"),"select");
  for (const [id,name] of Object.entries(names)) {
    if (id !== "trial_report" || siteAdministrator()) kind.add(new Option(name,id));
  }
  for (const f of data.facts) event.add(new Option(f.event_id,f.event_id));
  const source=field(t("来源 / 保管方 UUID","Source / custodian UUID"));
  const record=field(t("记录 UUID","Record UUID"));
  const digest=field("SHA-256");
  digest.pattern="[0-9a-f]{64}";
  const report=field(t("静态分析报告 JSON","Static analysis report JSON"),"textarea");
  report.maxLength=4096;
  function sync() {
    const analysis=kind.value === "sample_analysis";
    for (const el of [source,record,digest,report]) {
      el.disabled = el === report ? !analysis : analysis || (el===source && ["trial_report","regression"].includes(kind.value));
      el.parentElement.hidden=el.disabled;
    }
  }
  kind.onchange=sync;
  sync();
  const button=node("button",t("登记引用","Register reference"),"primary");
  form.append(button);
  form.onsubmit=async e => {
    e.preventDefault();
    const input = {action:"associate",kind:kind.value,event_id:event.value};
    if (!report.disabled) {
      let a;
      try { a=JSON.parse(report.value); } catch { status.textContent=t("请检查报告格式。","Check the report format."); return; }
      if (a?.case_id !== data.case.case_id || a.event_id !== event.value) { status.textContent=caseText("conflict"); return; }
      Object.assign(input,{analysis:a,record_id:a.report_id,source_id:a.analyst_id,sha256:a.sample_sha256});
    } else {
      Object.assign(input,{record_id:record.value.trim(),sha256:digest.value.trim()});
      if (!source.disabled) input.source_id=source.value.trim();
    }
    button.disabled=true;
    try { await submit(input); } finally { button.disabled=false; }
  };
  panel.append(form);
  return panel;
}
