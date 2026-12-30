"use strict";

const intelDesk=(()=>{
  const host=$("intelligence"),base="/api/v1/external-observations/intelligence";
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const title={trial:["本地试用","Local trial"],reviewed:["复核通过","Reviewed"],withdrawn:["已撤回","Withdrawn"],expired:["已过期","Expired"]};
  const scopes={procurement:["采购","Procurement"],operations:["运维","Operations"],identity:["身份审批","Identity"],other:["其他","Other"]};
  let refs=[],generation=0;
  const clear=()=>{generation++;refs=[];host.replaceChildren();};
  function pick(x,counter){
    if(!siteAdministrator()||refs.length>=16)return;
    refs=refs.filter(r=>r.event_id!==x.event_id);
    refs.push({event_id:x.event_id,source_id:x.source_id,counter});
    open();
  }
  function attach(root,x){
    if(!siteAdministrator())return;
    root.append(actionButton(t("加入支持材料","Add support"),()=>pick(x,false)),actionButton(t("加入反例","Add counterexample"),()=>pick(x,true)));
  }
  async function open(id=""){
    const token=state.token,seq=++generation;
    const live=()=>state.token===token&&generation===seq&&state.tab==="external-observations";
    const status=node("p",undefined,"muted"),list=node("div");
    host.replaceChildren(node("h2",t("脱敏情报包","Redacted intelligence")),status);
    const admin=siteAdministrator();
    const act=async body=>{
      try{
        if(!live())return;
        await json(base,{method:"POST",body:JSON.stringify(body)});
        if(!live())return;
        if(body.action==="trial")refs=[];
        open();
      }catch(e){if(live())status.textContent=t("操作未完成。请核对版本、留存状态和独立复核人。","Check revision, retained evidence and independent reviewer.")+" "+e.message;}
    };
    const scope=node("select"),days=node("input");
    if(admin){
      for(const [k,pair] of Object.entries(scopes))scope.add(new Option(t(...pair),k));
      days.type="number";days.min=1;days.max=90;days.value=30;days.required=true;
      const bar=node("div",undefined,"audit-filter");
      bar.append(node("span",t("适用业务","Scope")),scope,node("span",t("有效天数","Days")),days);
      const trial=actionButton(t("创建试用版","Create trial"),()=>{if(days.reportValidity())act({action:"trial",days:+days.value,scope:scope.value,refs});});
      trial.disabled=!refs.some(r=>!r.counter);bar.append(trial);
      host.append(bar,node("small",t("从留存观测中选择事件。最多 16 项，同一来源只计一次。其他复核人通过后方可导出。","Select up to 16 retained observations. Each source counts once. A different reviewer must approve export.")));
      for(const ref of refs){
        const row=node("p",(ref.counter?t("反例 ","Counterexample "):t("支持 ","Support "))+ref.event_id);
        row.append(actionButton(t("移除","Remove"),()=>{refs=refs.filter(x=>x!==ref);open(id);}));
        host.append(row);
      }
    }
    if(id)host.append(actionButton(t("返回最新版本","Latest revisions"),()=>open()));
    const find=node("input");find.maxLength=36;find.placeholder=t("情报包 UUID","Packet UUID");
    host.append(find,actionButton(t("按编号查版本","Find revisions"),()=>{if(validCaseID(find.value.trim()))open(find.value.trim());else status.textContent=t("请核对编号","Check the identifier");}),list);
    try{
      const {items,related_cases,dependencies,related_cases_status,related_cases_unavailable_references,related_cases_unverified_count,related_cases_truncated}=await json(base+(id?"?id="+id:""));
      if(!live())return;
      status.textContent=(id?t("历史修订","Revision history"):t("近期情报","Recent packets"))+" · "+items.length+" / 50";
      if(related_cases?.length)list.append(node("p",t("共享当前引用的案件（最多 50 宗） ","Cases sharing current references (up to 50) ")+related_cases.join(" · "),"mono"));
      const referenceStatus={verified_current:["已核对当前案件引用","Current case references verified"],
        partial:["引用核对不完整","Reference verification incomplete"],
        packet_unbound:["历史情报版本缺少记录摘要，当前案件引用未知","Historical packet lacks a record digest. Current case references are unknown."],
        packet_withdrawn:["已撤回情报包的历史引用","Historical references of a withdrawn packet"],
        packet_expired:["已过期情报包的历史引用","Historical references of an expired packet"],
        packet_unavailable:["当前情报引用无法核对","Current packet references unavailable"]};
      if(referenceStatus[related_cases_status]){
        list.append(node("p",t(...referenceStatus[related_cases_status]),"muted"));
        if(related_cases_status==="partial"){
          list.append(node("p",t("无法核对的来源引用 ","Unavailable source references ")+related_cases_unavailable_references+" · "+t("未核对通过的案件 ","Unverified cases ")+related_cases_unverified_count+(related_cases_truncated?" · "+t("候选案件超过 50 宗，未全部核对","Candidate cases exceed 50. Verification is limited."):""),"muted"));
        }
      }
      if(dependencies?.length){
        const use=node("details");use.append(node("summary",t("规则与对账历史（最近 100 条）","Rule and receipt history, latest 100")));
        for(const x of dependencies)use.append(node("p","v"+x.packet_version+" · "+(x.kind==="rule"?t("规则 ","Rule ")+"#"+x.slot+" v"+x.version:t("投递 / 接收 / 签收 ","Sent / received / signed ")+x.sent+" / "+x.received+" / "+x.signed+" · "+x.batch_sha256),"mono"));
        list.append(use);
      }
      for(const {packet:p,refs:local} of items){
        const d=node("details"), current=!id||items[0].packet===p;
        const change=action=>act({id:p.id,expected:p.version,action});
        d.append(node("summary",p.id.slice(0,8)+" · v"+p.version+" · "+t(...title[p.status])+" · "+t(...scopes[p.scope])+" · "+p.distinct_sources+t(" 个支持来源"," supporting sources")),
          node("p",p.id+" · "+fmtTime(p.updated)+" → "+fmtTime(p.expires)));
        for(const [i,e] of p.evidence.entries()){
          const row=node("p",(e.counter?t("反例 ","Against "):t("支持 ","For "))+e.protocol+" · "+e.outcome+" · "+e.digest.slice(0,12));
          row.append(actionButton(t("核对原件","Check receipt"),()=>{
            const f=$("external-reference-form");
            f.elements.source.value=local[i].source_id;f.elements.event.value=local[i].event_id;
            f.requestSubmit();f.scrollIntoView({block:"center"});
          }));
          d.append(row);
        }
        if(!id)d.append(actionButton(t("版本历史","History"),()=>open(p.id)));
        if(current&&p.status==="trial"&&(admin||state.operator?.role==="analyst"))d.append(actionButton(t("独立复核通过","Approve as reviewer"),()=>change("approve")));
        if(current&&admin&&p.status!=="withdrawn")d.append(actionButton(t("撤回","Withdraw"),()=>{if(confirm(t("确认撤回当前版本？","Withdraw this revision?")))change("withdraw");}));
        if(current&&admin&&["expired","withdrawn"].includes(p.status))d.append(actionButton(t("用所选证据修订","Revise with selected evidence"),()=>{
          if(!refs.length||!days.reportValidity()){status.textContent=t("先选择新证据。","Select evidence first.");return;}
          act({action:"trial",id:p.id,expected:p.version,days:+days.value,scope:scope.value,refs});
        }));
        if(current&&["reviewed","withdrawn"].includes(p.status))d.append(actionButton(t("导出当前状态","Export current status"),async()=>{
          try{
            const packet=await json(base+"?export=true&id="+p.id);
            if(!live())return;
            const link=node("a");link.href=URL.createObjectURL(new Blob([JSON.stringify(packet,null,2)],{type:"application/json"}));
            link.download="sahara-intel-"+packet.id+"-v"+packet.version+".json";link.click();
            setTimeout(()=>URL.revokeObjectURL(link.href),1000);
          }catch(e){if(live())status.textContent=e.message;}
        }));
        list.append(d);
      }
    }catch(e){if(live())status.textContent=e.message;}
  }
  window.addEventListener("sahara:language",()=>{if(state.token&&state.tab==="external-observations")open();});
  return {open,clear,attach};
})();
