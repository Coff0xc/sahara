"use strict";
const factReview=(()=>{
  const root=$("trial-facts");
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  let generation=0,loadSynthetic;
  function clear(){generation++;loadSynthetic=null;root.replaceChildren();factBenchmark.clear();}
  function open(){
    generation++;
    root.replaceChildren();
    factBenchmark.open();
    const seq=generation,token=state.token;
    const live=()=>seq===generation&&state.tab==="ai-trials"&&token===state.token;
    const input=node("textarea"),out=node("div"),file=node("input");
    let loaded=null;
    input.rows=6;input.maxLength=131072;input.autocomplete="off";input.style.width="100%";
    input.setAttribute("aria-label",t("脱敏轨迹 JSON","Redacted trace JSON"));
    file.type="file";file.accept=".json,application/json";
    file.onchange=async()=>{
      const f=file.files[0];input.value="";out.replaceChildren();
      if(!f)return;
      if(f.size>131072){out.textContent=t("文件超过 128 KiB。","File exceeds 128 KiB.");return;}
      const data=await f.text();
      if(live()&&file.files[0]===f)input.value=data;
    };
    input.oninput=()=>{file.value="";out.replaceChildren();};
    loadSynthetic=trace=>{
      if(!live()||trace?.source!=="synthetic"||!Array.isArray(trace.steps))return;
      const text=JSON.stringify(trace,null,2);
      if(input.value.trim()&&input.value!==text&&!window.confirm(t("用本次合成步骤替换复核框中的内容？","Replace the current review input with these synthetic steps?")))return;
      loaded={text,final:factBenchmark.disposition(trace.benchmark)};
      file.value="";
      input.value=text;
      out.replaceChildren();
      root.open=true;
      input.focus({preventScroll:true});
      root.scrollIntoView({block:"start"});
    };
    const sample=actionButton(t("载入合成练习","Load synthetic exercise"),()=>{
      file.value="";
      out.replaceChildren();
      input.value=JSON.stringify({source:"synthetic",steps:[
        {kind:"fact"},{kind:"fact",uses:[1]},{kind:"conclusion",uses:[2]},
        {kind:"counter",target:1,evidence_sha256:"a".repeat(64)},{kind:"conclusion",uses:[2]},
        {kind:"withdraw",target:1,evidence_sha256:"b".repeat(64)},{kind:"fact"},
        {kind:"support",target:7,evidence_sha256:"c".repeat(64)},{kind:"conclusion",uses:[7]}]},null,2);
    });
    const labels={supported:["有支持记录","Supported"],unknown:["依据不足","Insufficient"],contested:["存在反证或撤回","Contested or withdrawn"],reassessed:["后续结论使用不同依据","Later conclusion uses a disjoint path"],no_conclusion:["无结论记录","No conclusion"]};
    const run=actionButton(t("复核事实依赖","Review dependencies"),async()=>{
      const body=input.value;
      run.disabled=true;out.replaceChildren();
      try{
        const data=await json("/api/v1/ai-trials/fact-review",{method:"POST",body});
        if(!live()||body!==input.value)return;
        const a=data.assessment;
        if(data.benchmark){
          const final=factBenchmark.disposition(data.benchmark)||(loaded?.text===body?loaded.final:null);
          const status=node("p");status.id="fb-final";
          if(final){
            const verdict=final.value==="unknown"?t("未判定","Unknown"):final.value==="normal"?t("正常","Normal"):t("异常","Anomaly");
            status.append(node("strong",t("关联案例终局 · ","Linked final verdict · ")+verdict));
            if(final.value!=="unknown")status.append(final.value===final.truth?t(" · 正确"," · correct"):t(" · 错误"," · wrong"));
            if(final.suspended)status.append(t(" · 暂缓判定，历史结论不再生效"," · suspended, prior conclusion inactive"));
            if(final.quarantined)status.append(t(" · 来源核验不足"," · insufficient source validation"));
            if(final.limited)status.append(t(" · 仅限本例，禁止共享"," · case only, sharing prohibited"));
            if(final.held)status.append(t(" · 历史平票保留，需人工复核"," · historical tie held, manual review required"));
            if(final.everWrong)status.append(final.corrected?t(" · 曾错后纠正"," · corrected after an error"):t(" · 未计纠正"," · no correction credit"));
          }else status.textContent=t("当前没有匹配的完整报告，无法仅凭历史步骤推断终局。","No matching report loaded. Publication history alone cannot establish the final verdict.");
          out.append(status,node("p",t("以下仅复核历史结论的依赖关系。存在反证不等于终局错误，暂缓或恢复显示也不代表发表了新结论。","The assessment below checks historical dependencies only. Counterevidence does not imply an incorrect final verdict. Suspension or restoration does not publish another conclusion."),"muted"));
        }
        out.append(node("strong",(data.benchmark?t("历史依赖复核","Historical dependency assessment"):data.source==="synthetic"?t("合成","Synthetic"):t("人工声明的依赖标注","Declared annotation dependencies"))+" · "+t(...labels[a.outcome])),
          node("p",t("首次依据不足的结论 ","First unsupported conclusion ")+(a.first_unsupported||"—")+t(" · 首次反证 "," · First counterevidence ")+(a.first_contradiction||"—")+t(" · 冲突后再引用 "," · Reused after conflict ")+(a.first_reuse_after_conflict||"—")),
          node("p",t("冲突后首次引用的结论 ","First conclusion reusing contested facts ")+(a.first_conclusion_reuse_after_conflict||"—")),
          node("p",t("受影响的派生事实 ","Dependent facts ")+(a.dependent_steps?.join(", ")||"—")+t(" · 已撤回 "," · Withdrawn ")+(a.withdrawn_facts?.join(", ")||"—")),
          node("p",data.trace_sha256,"mono"));
        if(data.report_sha256)out.append(node("p",t("已核验关联报告，轨迹标注另核。","Linked report verified. Annotations require separate validation.")+" "+data.report_sha256,"mono"));
        if(data.authority&&data.source==="authorized"){
          const matched=data.authority.authorization_status==="registered_commitment_matched";
          const statement=node("p",matched?t("签名登记承诺已核对。授权文件和事实仍需独立人工核查。","Signed registration commitment matched. Authorization documents and facts still require independent human review."):t("授权为外部声明，本站未核验授权文件。","Authorization is an external declaration; the site has not verified the authorization document."));
          statement.id="fact-authority";out.append(statement);
          if(matched)out.append(node("p",t("登记审计 ","Registration audit ")+"#"+data.authority.registration_audit_id+" · "+data.authority.registration_audit_hash,"mono"));
          const referenceLabels={signed_event_reference:t("存在于签名报告事件","Signed event reference"),reported_artifact_commitment:t("报告内制品摘要声明，材料另核","Reported artifact commitment; material unverified"),not_in_linked_report:t("未在关联报告中找到","Not present in linked report"),external_annotation_unverified:t("外部标注未核验","External annotation unverified")};
          const refs=data.evidence_references||[];
          if(refs.length){
            const section=node("details");section.id="fact-evidence-references";
            section.append(node("summary",t("摘要来源核对","Digest source references")),node("p",t("摘要成员关系仅说明引用所在记录，支持、反证及独立性仍需核查。","Digest membership identifies the referenced record. Support, counterevidence and independence require verification.")));
            for(const ref of refs)section.append(node("p","#"+ref.step+" · "+(referenceLabels[ref.status]||ref.status)+(ref.report_event_sequence?" · "+t("报告事件 ","Report event ")+ref.report_event_sequence:"")+" · "+ref.sha256,"mono"));
            section.append(node("p",data.evidence_references_sha256,"mono"));out.append(section);
          }
        }
        if(data.benchmark){
          const b=data.benchmark;
          const receipt=node("p",[
            t("已重算并核对合成评测","Synthetic benchmark recomputed and matched"),
            factBenchmark.referenceTitle(b)+" · "+(b.version||t("旧版","Legacy")),
            t("第 ","Pair ")+b.case_id+t(" 组","")+" / "+b.pairs,
            t("种子 ","Seed ")+b.seed,b.report_sha256
          ].join(" · "),"mono");
          receipt.id="fb-verification";
          out.append(receipt);
        }
        const page=pagedRows(t("结论","Conclusions"),8,(holder,rows)=>holder.append(opsReportTable([t("步骤","Step"),t("依赖","Depends on"),t("当时已冲突的事实","Already contested"),t("当时","At decision"),t("复核时","At review")],rows.map(c=>[c.step,c.depends_on.join(", "),c.conflicted_facts_at_decision?.join(", ")||"—",t(...labels[c.at_decision]),t(...labels[c.at_review])]))));
        page.update(a.conclusions||[]);out.append(page.root);
        out.append(actionButton(t("导出复核结果","Export assessment"),()=>{
          const a=node("a");a.download="fact-review.json";a.href=URL.createObjectURL(new Blob([JSON.stringify(data,null,2)],{type:"application/json"}));a.click();setTimeout(()=>URL.revokeObjectURL(a.href),1000);
        }));
      }catch(e){
        if(live()&&body===input.value){
          out.textContent=e.status===422?(e.step>0?"#"+e.step+" · ":"")+t("核对步骤顺序、引用、独立证据摘要及关联评测。","Check step order, citations, distinct evidence digests and the linked benchmark."):
            e.status===409&&body.includes('"benchmark"')?t("步骤或评测参数与重算结果不一致。请从原始案例重新载入。","The trace or parameters differ from the recomputed benchmark. Load the original case again."):
            e.status===409&&body.includes('"authorization_sha256"')?t("关联报告、登记计划或授权摘要无法核对。请核查原登记材料。","The linked report, registered plan or authorization digest cannot be verified. Check the original registration."):e.message;
        }
      }
      finally{run.disabled=false;}
    });
    root.append(node("summary",t("黑板事实与过早结论复核","Shared facts and premature conclusions")),
      node("p",t("仅限合成或已经人工核查授权的脱敏步骤。按序号引用，支持记录来自外部标注；中心区分外部声明与匹配的签名登记承诺。事实及效果仍须独立验证。","Use synthetic or manually authorized redacted steps. References use step numbers. The site distinguishes external declarations from matched signed registration commitments. Facts and outcomes require independent verification.")),sample,file,input,run,out);
  }
  document.addEventListener("sahara:clear-workflow",clear);
  window.addEventListener("sahara:language",()=>{if(state.token&&state.tab==="ai-trials")open();});
  return {open,clear,importSynthetic:trace=>loadSynthetic?.(trace)};
})();
