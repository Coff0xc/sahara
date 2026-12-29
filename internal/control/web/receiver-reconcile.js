"use strict";

window.mountReceiverReconcile = function () {
  const root=$("receiver-reconcile");
  if (!root||!siteAdministrator()||!state.token||state.tab!=="external-observations") return;
  if (root.childElementCount) return;
  const title=node("h3"), hint=node("p",undefined,"muted"), file=node("input"), out=node("div");
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  file.type="file";
  file.accept=".json,application/json";file.multiple=true;
  out.setAttribute("aria-live","polite");
  let report;
  const run=actionButton("",async()=>{
    const selected=[...file.files],token=state.token;
    const current=()=>file.isConnected&&selected.length===file.files.length&&selected.every((f,i)=>file.files[i]===f)&&token===state.token&&siteAdministrator()&&state.tab==="external-observations";
    if(!selected.length||selected.length>32||selected.reduce((n,f)=>n+f.size+1,2)>4*1024*1024){
      out.textContent=t("请选择 1–32 份脱敏 JSON，总计不超过 4 MiB。","Choose 1–32 redacted JSON extracts up to 4 MiB total.");return;
    }
    run.disabled=true;
    report=undefined;
    out.textContent=t("正在核对…","Reconciling…");
    try {
      const texts=await Promise.all(selected.map(f=>f.text()));
      if(!current())return;
      const multi=texts.length>1;
      if(multi)for(const text of texts)JSON.parse(text);
      const data=await json("/api/v1/external-observations/reconcile"+(multi?"?series=true":""),{method:"POST",body:multi?"["+texts.join(",")+"]":texts[0]});
      if(!current())return;
      report=data;
      render();
    }catch(error){
      if(current())out.textContent=error.status===422||error.status===400?
        t("请核对授权、事件编号、时间、摘要和更正顺序。","Check authorization, IDs, timestamps, digests and correction order."):error.message;
    }finally{run.disabled=false;}
  });
  function render(){
    title.textContent=t("接收端对账","Receiver reconciliation");
    hint.textContent=t("可多选同一接收端、授权和时限的文件，按截止时间合并。接收、检索和签收分别核对。","Select files with matching receiver, authorization and deadlines. Reconcile by cutoff time, separately counting receipt, visibility and sign-off.");
    file.setAttribute("aria-label",title.textContent);
    run.textContent=t("核对阶段记录","Reconcile stages");
    if(!report)return;
    const p=report;
    const pct=n=>n==null?"—":(100*n).toFixed(2)+"%";
    const lookup={observed:t("已记录","Observed"),late:t("迟到","Late"),pending:t("待回传","Pending"),
      conflict:t("时序冲突","Conflict"),timeout:t("超时","Timeout"),unmatched:t("缺投递","Missing dispatch"),unlinked:t("缺工单","Missing ticket")};
    const labels=[t("投递","Sent"),t("接收","Received"),t("可查询","Queryable"),t("建单","Ticket"),t("人工签收","Signed")];
    const stages=["sent","received","queryable","ticket","signed"];
    const search=node("input");
    search.type="search";
    search.placeholder=t("事件编号或状态","Event ID or state");
    search.setAttribute("aria-label",search.placeholder);
    const page=pagedRows(t("事件","Events"),10,(body,rows)=>{
      body.append(opsReportTable([t("事件编号","Event ID"),...labels,t("接收份数","Copies")],rows.map(e=>[
        e.event_id,...stages.map(stage=>lookup[e.state[stage]]+(e.times_ms[stage]?" · "+new Date(e.times_ms[stage]).toISOString():"")),e.received_copies
      ])));
    });
    search.oninput=()=>{
      const needle=search.value.trim().toLowerCase();
      page.update((p.items||[]).filter(e=>[e.event_id,...Object.values(e.state).map(s=>lookup[s])].join(" ").toLowerCase().includes(needle)));
    };
    search.oninput();
    out.replaceChildren(opsReportTable([labels[0],labels[1],t("超时漏收率","Missing rate"),t("重复率","Duplicate rate"),t("可查样本","Visible"),"P50 ms","P95 ms",t("签收率","Sign-off rate")],
      [[p.sent,p.received,pct(p.missing_rate),pct(p.duplicate_rate),p.query_count,p.query_p50_ms??"—",p.query_p95_ms??"—",pct(p.signed_rate)]]),
      node("p",t("更正 ","Corrections ")+p.corrections+" · "+t("重复提交 ","Replayed rows ")+p.replayed_rows+" · "+t("缺投递 ","Unmatched ")+p.unmatched),
      node("p",p.files+t(" 份 · 本站仍留存的投递事件 "," files · Sent IDs retained here ")+p.retained_here+"/"+p.sent),node("p",p.batch_sha256,"mono"),search,page.root);
  }
  file.onchange=()=>{report=undefined;out.replaceChildren();};
  root.replaceChildren(title,hint,file,run,out);
  file.addEventListener("receiverlanguage",render);
  render();
};
window.addEventListener("sahara:language",()=>{
  const root=$("receiver-reconcile");
  root?.querySelector("input[type=file]")?.dispatchEvent(new Event("receiverlanguage"));
});
