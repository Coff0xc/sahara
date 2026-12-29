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
        out.append(node("strong",(data.benchmark?t("历史依赖复核","Historical dependency assessment"):data.source==="synthetic"?t("合成","Synthetic"):t("授权标注","Authorized annotations"))+" · "+t(...labels[a.outcome])),
          node("p",t("首次依据不足的结论 ","First unsupported conclusion ")+(a.first_unsupported||"—")+t(" · 首次反证 "," · First counterevidence ")+(a.first_contradiction||"—")+t(" · 冲突后再引用 "," · Reused after conflict ")+(a.first_reuse_after_conflict||"—")),
          node("p",t("冲突后首次引用的结论 ","First conclusion reusing contested facts ")+(a.first_conclusion_reuse_after_conflict||"—")),
          node("p",t("受影响的派生事实 ","Dependent facts ")+(a.dependent_steps?.join(", ")||"—")+t(" · 已撤回 "," · Withdrawn ")+(a.withdrawn_facts?.join(", ")||"—")),
          node("p",data.trace_sha256,"mono"));
        if(data.report_sha256)out.append(node("p",t("已核验关联报告，轨迹标注另核。","Linked report verified. Annotations require separate validation.")+" "+data.report_sha256,"mono"));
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
            e.status===409&&body.includes('"benchmark"')?t("步骤或评测参数与重算结果不一致。请从原始案例重新载入。","The trace or parameters differ from the recomputed benchmark. Load the original case again."):e.message;
        }
      }
      finally{run.disabled=false;}
    });
    root.append(node("summary",t("黑板事实与过早结论复核","Shared facts and premature conclusions")),
      node("p",t("仅限合成或获授权的脱敏步骤。按序号引用，支持记录来自外部标注。提前结束的原因和防御效果仍须独立验证。","Synthetic or authorized redacted steps only. References use step numbers. Annotations do not establish why an agent stopped or whether defenses worked.")),sample,file,input,run,out);
  }
  document.addEventListener("sahara:clear-workflow",clear);
  window.addEventListener("sahara:language",()=>{if(state.token&&state.tab==="ai-trials")open();});
  return {open,clear,importSynthetic:trace=>loadSynthetic?.(trace)};
})();
