"use strict";

workspaceTitles.automation="自动研判";
workspaceDescriptions.automation="按场景和行为信号触发复核，核对模型建议与任务记录。";
Object.assign(labels,{chain_learning_updated:"行为学习已更新",indicator_library_updated:"智能体规则库已更新",behavior_rule_change:"规则变化后调整选择",behavior_plan_submit:"计划提交链",behavior_restore_plan:"恢复预览与提交链",review_rule_updated:"自动研判规则已更新",session_reviewed:"手动研判会话"});

const automationDesk=(()=>{
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const root=$("automation-panel");
  const triggers={
    behavior:["多步行为链","Behavior sequence"],framework:["攻击框架标记","Attack framework markers"],anomaly:["风险信号","Risk indicators"],agent:["自动化或上下文线索","Automation or context"],
    workflow:["工单与协议交接","Workflow and handoff"],visit:["其余所有访问","All other interactions"]
  };
  const tasks={
    auto:["按排序执行首项","Run top-ranked review"],
    check_event_gap:["核实留存缺口","Check retention gaps"],
    review_before:["复核披露前线索","Check pre-disclosure leads"],
    review_after:["复核披露后线索","Check post-disclosure leads"],
    review_automation:["统计自动化与上下文线索","Count automation and context indicators"],
    review_anomaly:["统计风险线索","Count risk indicators"],
    trace_task:["核验任务交接","Verify task handoffs"],
    trace_origin:["关联匿名来源","Correlate anonymous sources"],
    review_alternative:["统计无上述信号的样本","Count samples without listed indicators"]
  };
  const taskLabel=key=>tasks[key]?t(...tasks[key]):key;
  const describe=s=>s?.scenario?s.scenario+" · r"+s.revision+" / "+s.node+" · v"+s.version:t("全站","Site-wide");
  const modelReason=reason=>{
    if(reason==="circuit_open")return t("模型暂时熔断，未发起调用。请在 AI 接入页核对恢复状态。","Circuit open. No model call sent. Check recovery in Model setup.");
    if(reason==="model_unconfigured")return t("未配置研判模型","Review model unconfigured");
    if(reason==="prior_result_unavailable")return t("原调用结果不可用","Original outcome unavailable");
    const why={disabled:["未启用模型","Model disabled"],timeout:["模型超时","Timeout"],busy:["模型忙","Model busy"],unavailable:["模型不可用","Unavailable"],invalid_response:["模型输出未通过校验","Invalid model output"],budget_exceeded:["超出模型预算","Model budget exceeded"],single_candidate:["仅一项可选","Single option"],invalid_config:["配置无效","Invalid configuration"],daily_limit:["已达日限额","Daily limit reached"],canceled:["模型调用取消","Model call canceled"],budget_unavailable:["模型预算不可用","Model budget unavailable"],audit_failed:["模型回执写入失败","Model receipt write failed"]};
    return Object.hasOwn(why,reason)?t(...why[reason]):t("未取得有效模型结果","No valid model output");
  };
  const explain=r=>{
    if(r.source==="model")return r.analysis?t("本机模型时序分析","Local sequence analysis"):t("本机模型排序","Local model ranking");
    if(!r.reason||r.reason==="disabled")return t("仅规则排序 · 未使用 AI","Rule ranking only · No AI");
    return t("仅规则结果","Rules only")+" · "+modelReason(r.reason);
  };
  function btn(title,run,cls="",id=""){
    const b=node("button",title,cls);b.type="button";if(id)b.id="auto-"+id;b.onclick=run;return b;
  }
  function tag(el,code){el.id="auto-"+code;return el;}
  function label(title,control){
    const el=node("label",title);el.append(control);return el;
  }
  function field(name,entries,value){
    const el=tag(node("select"),name);
    for(const [id,title] of entries)el.add(new Option(title,id));
    el.value=value;
    return el;
  }
  function check(title,code,on,fn){
    const control=tag(node("input"),code);control.type="checkbox";control.checked=on;
    control.onchange=()=>fn(control.checked);
    const el=node("label",undefined,"auto-check");el.append(control,node("span",title));return el;
  }
  function compareTasks(rows){
    const page=epoch,slotID=slot,dialog=node("dialog",undefined,"auto-confirm");
    const work=node("div"),pairs=rows.map((r,i)=>({sequence:r.sequence,version:r.version,model_first:i%2===0}));
    let index=0;
    dialog.onclose=()=>dialog.remove();
    dialog.append(node("h2",t("隐藏来源的配对复核","Paired review with source labels hidden")),work,btn(t("关闭","Close"),()=>dialog.close(),"text-button"));
    root.append(dialog);dialog.showModal();
    function next(){
      if(!active()||epoch!==page||!dialog.open)return;
      const i=index%rows.length,p=pairs[i],r=rows[i].result;
      const key=(index<rows.length)===p.model_first?"model":"rules";
      const task=key==="model"?r.tasks[0]:r.baseline;
      work.replaceChildren(node("p",(index+1)+" / "+(2*rows.length)+" · "+r.protocol.toUpperCase()+" · "+r.sample+"/"+r.steps),
        node("code",r.signals.join(" · ")),node("strong",taskLabel(task)));
      agentMarkers.render(work,r.signals);
      const start=performance.now();
      for(const [decision,cn,en] of [["accepted","采纳","Accept"],["corrected","需要更正","Correct"],["unknown","无法判断","Unknown"]]){
        work.append(btn(t(cn,en),async()=>{
          if(!active()||epoch!==page||!dialog.open)return;
          p[key]={task,decision,ms:Math.max(1,Math.round(performance.now()-start))};
          if(++index<rows.length*2){next();return;}
          work.replaceChildren(node("p",t("核对留存记录…","Checking retained reports…")));
          try{
            const x=await json("/api/v1/automation/compare",{method:"POST",body:JSON.stringify({slot:slotID,pairs})});
            if(!active()||epoch!==page||!dialog.open)return;
            work.replaceChildren(node("p",t("配对数 ","Pairs ")+x.pairs+t(" · 有签名提供方报价 "," · Provider-priced receipts ")+x.priced));
            for(const [i,k] of [t("规则","Rules"),t("模型","Model")].entries())work.append(node("p",k+" · "+x.elapsed_ms[i]+" ms · "+t("更正 ","Corrections ")+x.corrected[i]+t(" · 未知 "," · Unknown ")+x.unknown[i]));
            work.append(node("p",t("每节省一分钟的模型费用 ","Model cost per minute saved ")+(x.cost_per_minute_saved==null?"—":Object.keys(x.cost)[0]+" "+Number(x.cost_per_minute_saved.toFixed(6)))),
              node("small",t("仅计本轮人工阅读，费用采用签名提供方报价。费用不全、混币、无节时、有未知或更正数上升时不估算。","Review time only, using signed provider pricing. Requires complete single-currency pricing, positive savings, no unknowns and no increase in corrections.")));
          }catch(e){work.textContent=e.status===409?t("配对记录或签名模型回执无法核验。请重新选择已签收的模型排序。","The paired records or signed model receipts cannot be verified. Select rankings with verified receipts."):e.message;}
        }));
      }
    }
    work.append(node("p",t("同一批次分两轮阅读，交替先看规则或模型。计时从每条显示开始。结果仅为本次人工评价。","Two passes over the same batch with alternating presentation order. Timing starts when each item appears. Results reflect this reviewer only.")),btn(t("开始计时","Start timed review"),next));
  }
  function inventoryReview(root,run,item,product){
    const version=node("select"),proof=node("input"),impact=node("input"),note=node("p");
    const current=view.stats.advisory_checks?.find(c=>c.sequence===run.sequence&&c.revision===item.revision&&c.event===item.event);
    const names={unverified:["版本待核","Version unknown"],different_product:["产品名不同，核对别名","Product differs, check aliases"],excluded:["核对版本已排除","Version excluded"],maintenance:["存在正常维护反证","Routine maintenance reported"],in_scope:["版本范围相符","Version in scope"]};
    for(const [key,zh,en] of [["unknown","版本待核","Version unknown"],["included","版本在范围内","Version in scope"],["excluded","版本不在范围内","Version out of scope"]])version.add(new Option(t(zh,en),key));
    let maintenance=false;
    const show=x=>{note.textContent=fmtTime(x.at)+" · "+t(...names[x.status])+" · "+(x.impact_sha256?t("另附影响证据，待独立确认 ","Separate impact evidence, pending review ")+x.impact_sha256:t("业务影响未知","Impact unknown"))+" · "+x.proof_sha256;};
    if(current)show(current);
    proof.placeholder=t("清单与版本核对依据 SHA-256","Inventory and version evidence SHA-256");
    impact.placeholder=t("可选的独立业务影响证据 SHA-256","Optional separate impact SHA-256");
    for(const e of [proof,impact]){e.pattern="[a-f0-9]{64}";e.maxLength=64;}
    proof.required=true;
    const submit=btn(t("登记适用范围","Record scope"),async()=>{
      const page=epoch, name=product.value.trim();
      if(!name){product.focus();return;}
      if(!proof.reportValidity()||!impact.reportValidity())return;
      const data={slot,sequence:run.sequence,event:item.event,revision:item.revision,version_scope:version.value,maintenance,proof_sha256:proof.value,impact_sha256:impact.value};
      submit.disabled=true;
      try{
        data.product_sha256=await nameDigest(name);
        if(!active()||page!==epoch||!submit.isConnected)return;
        const x=await json("/api/v1/automation/advisory",{method:"POST",body:JSON.stringify(data)});
        if(active()&&page===epoch)show(x);
      }catch(e){note.textContent=e.message;}finally{submit.disabled=false;}
    });
    root.append(version,check(t("有正常维护记录","Maintenance documented"),"maintenance-"+run.sequence+"-"+item.event+"-"+item.advisory,false,x=>{maintenance=x;}),proof,impact,submit,note);
  }
  async function nameDigest(name){
    const sum=await crypto.subtle.digest("SHA-256",new TextEncoder().encode(name));
    return Array.from(new Uint8Array(sum),x=>x.toString(16).padStart(2,"0")).join("");
  }
  function sequenceAnalysis(box,r){
    const a=r.analysis;
    if(r.source!=="model"||!a)return;
    const ideas={
      repeat:t("同类信号反复出现，可能是重试","Recurring markers may reflect retries"),
      shift:t("线索类型发生变化，可能进入了另一阶段","A change in markers may indicate a new phase"),
      reuse:t("后续动作可能沿用了先前的上下文","Later activity may reuse prior context"),
      boundary:t("提交或拒绝线索可能与权限边界有关","A write or denial may involve a permission boundary"),
      cadence:t("短间隔操作可能来自同一批任务","Closely spaced events may belong to one batch"),
      separate:t("较长间隔可能分隔了两次独立活动","A longer pause may separate independent activities"),
      routine:t("这些记录也可能来自日常操作","Routine activity could explain these records"),
      unclear:t("现有记录可能不足以关联活动","These observations may be unrelated")
    };
    const cues={
      scan:t("扫描标记","Scan marker"),anomaly:t("异常标记","Anomaly"),sensitive:t("敏感路径","Sensitive path"),
      tool:t("工具标记","Tool marker"),access:t("访问凭据线索","Access marker"),listing:t("列表或选项","List or options"),
      revision:t("修订","Revision"),followup:t("后续选择","Follow-up"),handoff:t("交接","Handoff"),
      denial:t("拒绝标记","Denial marker"),write:t("写入尝试","Write attempt"),sequence:t("行为链","Behavior chain"),
      other:t("无共享标记","No shared marker")
    };
    const gaps={tied:t("同一时刻","Tied"),reversed:t("时钟倒序","Clock regression"),under2s:"<2 s",under1m:"2–<60 s",under5m:"1–<5 min",long:"≥5 min"};
    const limits={
      intent:t("仅凭操作顺序无法判断意图。","Sequence alone cannot establish intent."),
      identity:t("相同标记不能证明是同一操作者。","Matching markers cannot establish identity."),
      outcome:t("仅凭标记无法确认执行结果。","Markers alone cannot establish the outcome."),
      clock:t("时间戳重合或倒序，先后关系待核。","Tied or reversed timestamps leave the timing uncertain."),
      coverage:t("留存存在缺口，可能遗漏了中间步骤。","Missing records may hide intermediate steps.")
    };
    const checks={
      compare_sessions:t("对照关联会话，检查同类顺序是否重复。","Compare linked sessions for the same sequence."),
      check_schedule:t("对照维护窗口和例行任务记录。","Compare maintenance windows and scheduled work."),
      inspect_decision:t("核对权限决定与实际状态变更记录。","Check permission decisions against recorded state changes."),
      check_history:t("对照前一版任务、选项和交接记录。","Compare prior task revisions, choices and handoff records."),
      check_clock:t("对照会话序号与采集时钟。","Compare session ordering with the sensor clock."),
      check_retention:t("核对留存范围和缺失的事件序号。","Check retention and missing event numbers.")
    };
    const refs=new Map();
    for(const [title,arg] of [[t("模型假设","Hypothesis"),a.primary],[t("另一种解释","Alternative"),a.alternative]]){
      const path=arg.evidence.map(c=>{
        if(!refs.has(c.index))refs.set(c.index,{id:c.event,signals:new Set()});
        for(const signal of c.signals||[])refs.get(c.index).signals.add(signal);
        return (gaps[c.gap]?gaps[c.gap]+" → ":"")+"#"+(c.index+1)+" "+cues[c.cue];
      });
      box.append(node("strong",title+" · "+ideas[arg.idea]),node("p",path.join("  ·  "),"mono"));
    }
    box.append(node("small",limits[a.limit]+(r.sample<r.steps?t(" 仅展示部分样本。"," Partial sample."):""),"auto-caution"),
      node("p",t("建议人工核对","Suggested manual check")+" #"+(a.at+1)+" · "+checks[a.next]));
    const proof=node("details",undefined,"auto-matches");
    proof.append(node("summary",t("核对样本与事件编号","Check sample and event IDs")+" · "+refs.size));
    for(const [i,{id,signals}] of [...refs].sort(([x],[y])=>x-y)){
      const row=node("div");row.append(node("code",["#"+(i+1),id,...signals].join(" · ")));proof.append(row);
    }
    proof.append(node("small",t("编号为本次样本顺序。间隔按每条解释中相邻的引用计算，未必是连续事件。","Numbers refer to this sample. Intervals are between citations in each explanation. Other events may intervene.")));
    box.append(proof);
  }
  function reviewBody(r,run){
    const box=node("div",undefined,"auto-result");
    const badges=node("div",undefined,"auto-tags");
    badges.append(node("span",explain(r),"badge "+(r.source==="model"?"good":r.reason&&r.reason!=="disabled"?"warn":"")));
    badges.append(node("small",t("本次分析 ","Sampled ")+r.sample+t(" 条 · 留存 "," · Retained ")+r.retained+" / "+r.steps));
    box.append(badges);
    const unit={
      trace_task:t(" 条核实交接"," verified handoffs"),
      trace_origin:t(" 条关联会话，最多 20 条"," related sessions, capped at 20"),
      check_event_gap:t(" 条未留存事件"," events missing"),
      review_before:t(" 条通告",r.count===1?" advisory":" advisories"),review_after:t(" 条通告",r.count===1?" advisory":" advisories")
    };
    box.append(node("strong",taskLabel(r.focus)+" · "+r.count+(unit[r.focus]||t(" 条样本"," samples"))));
    sequenceAnalysis(box,r);
    if(typeof renderReviewEvidence==="function")renderReviewEvidence(box,r,t);
    for(const [name,ids] of [[t("披露前 · 复核 0day 假设","Before disclosure · Review zero-day hypothesis"),r.before],[t("披露后 · 复核 1day 假设","After disclosure · Review one-day hypothesis"),r.after]]){
      if(ids.length)box.append(node("p",name+" · "+ids.slice(0,3).join(" · ")+(ids.length>3?" +"+(ids.length-3):""),"auto-caution"));
    }
    if(r.matches?.length){
      const matches=node("details",undefined,"auto-matches");
      matches.append(node("summary",t("核对通告和时间","Compare advisory and observation times")+" · "+r.matches.length));
      for(const item of r.matches){
        const evidence=node("div");
        evidence.append(node("strong",item.advisory),node("small",t("观察于 ","Observed ")+fmtTime(item.observed)),
          node("small",t("披露于 ","Published ")+fmtTime(Date.parse(item.published)/1000)),node("code",item.signals.join(" · ")));
        if(item.event)evidence.append(node("small",t("来源 ","Source ")+item.issuer_sha256.slice(0,12)+t(" · 产品 "," · Product ")+item.product_sha256.slice(0,12)+" · "+item.protocol+" · "+item.revision.slice(0,12)),node("code",item.event),node("small",t("产品版本与业务影响待证。请核对资产清单和正常维护记录。","Product version and impact unverified. Compare inventory and routine maintenance records.")));
        if(item.product_sha256&&window.crypto?.subtle){
          const product=node("input"),verdict=node("small");
          product.maxLength=72;product.autocomplete="off";product.placeholder=t("资产清单中的产品名","Inventory product name");
          const compare=btn(t("本地核对","Compare locally"),async()=>{
            const name=product.value.trim();if(!name)return;
            const digest=await nameDigest(name);
            if(product.value.trim()===name)verdict.textContent=digest===item.product_sha256?t("名称相同，仍需确认修订与影响。","Same name. Check version and impact."):t("产品名不符。核对别名，暂不适用。","Name differs. Check aliases before applying.");
          },"text-button");
          product.oninput=()=>{verdict.textContent="";};
          evidence.append(product,compare,verdict);
          if(run&&run.version===view.rule.version)inventoryReview(evidence,run,item,product);
        }
        matches.append(evidence);
      }
      box.append(matches);
    }
    if(!r.before.length&&!r.after.length)box.append(node("small",t("站点通告清单无对应项。没有匹配不能推断 0day。","No match in the site feed. This does not imply a zero-day.")));
    agentMarkers.render(box,r.signals);
    agentMarkers.chains(box,r.signals,r.sample<r.steps);
    if(r.signals.length)box.append(node("code",r.signals.join(" · ")));
    box.append(node("small",t("建议复核顺序","Suggested order"),"muted"),node("p",r.tasks.map(taskLabel).join("  →  ")));
    if(r.review_receipt){
      const receipt=r.review_receipt, proof=node("details",undefined,"auto-review-receipt");
      const states={not_requested:t("未请求模型","Model not requested"),success:t("已验证模型成功回执","Verified model outcome"),failure:t("模型调用失败，规则降级","Model failed, rule fallback"),skipped:t("模型调用未获准","Model call skipped"),awaiting_outcome:t("已预留，结算待核","Reserved, outcome unavailable"),success_not_used:t("模型回执未用于本报告","Model outcome not used in this report"),unverified:t("模型结算未核验","Model settlement unverified")};
      proof.append(node("summary",t("签名复核回执","Signed review receipt")+" #"+receipt.audit_id),
        node("p",(states[receipt.model_outcome_status]||receipt.model_outcome_status)+t(" · 规则 v"," · Rule v")+receipt.rule_version),
        node("p",t("报告摘要 ","Report digest ")+receipt.result_sha256,"mono"),
        node("p",t("源材料摘要 ","Source material digest ")+receipt.source_material_sha256,"mono"),
        node("p",t("通告清单摘要 ","Advisory feed digest ")+receipt.advisories_sha256,"mono"),
        node("p",t("审计签名 ","Audit signature ")+receipt.audit_hash,"mono"));
      if(receipt.model_call_id)proof.append(node("p",t("模型调用 ","Model call ")+receipt.model_call_id,"mono"));
      if(receipt.request_id)proof.append(node("p",t("人工确认编号 ","Confirmation ID ")+receipt.request_id,"mono"));
      if(receipt.outcome_audit_sha256)proof.append(node("p",t("签名结算 ","Signed outcome ")+receipt.outcome_audit_sha256,"mono"));
      if(receipt.provider_price)proof.append(node("p",t("提供方报价 ","Provider-reported price ")+receipt.provider_price));
      box.append(proof);
    }
    box.append(node("small",t("时间与信号重叠无法确认受影响版本、攻击成功或操作者身份。","Timing and indicators cannot establish product version, successful exploitation or identity.")));
    return box;
  }

  function manual(parent,id){
    const area=node("div",undefined,"auto-manual");
    const hint=node("small",t("使用中心通告和最多 64 条留存事件。仅向本机模型发送固定类别、样本顺序和粗略时间间隔。","Uses the site feed and up to 64 retained events. Only fixed categories, sample order and coarse intervals reach the local model."));
    const result=node("div");result.setAttribute("role","status");
    let requestID="",statusOnly=false;
    const label=t("运行 AI 辅助复核","Run assisted review");
    const retryLabel=t("核对已确认的复核请求","Check confirmed review request");
    const reconfirmLabel=t("重新确认此编号","Confirm this request ID again");
    const states={pending:t("已登记，复核待完成。","Registered, review pending."),completed:t("已完成签名复核。","Signed review completed."),cancelled:t("复核请求已取消。","Review request cancelled."),failed:t("复核请求未完成。","Review request failed."),interrupted:t("复核请求中断，须重新确认。","Review interrupted; fresh confirmation required."),superseded:t("原规则版本已过期，须重新确认。","Prior rule version superseded; fresh confirmation required.")};
    function show(r,expected){
      if(!parent.isConnected||state.selected!==id||requestID!==expected)return;
      const status=r.review_request;
      if(!status||status.request_id!==expected){result.textContent=t("无法核对确认编号。","Confirmation ID could not be verified.");return;}
      const proof=node("div");
      proof.append(node("p",states[status.state]||status.state),node("code",status.request_id),node("small",t("审计签名 ","Audit signature ")+status.audit_hash));
      if(status.result_sha256)proof.append(node("small",t("报告摘要 ","Report digest ")+status.result_sha256));
      result.replaceChildren(proof);
      if(status.state==="completed"&&r.session===id&&r.review_receipt)result.append(reviewBody(r));
      if(status.state!=="pending"){requestID="";statusOnly=false;cancel.hidden=true;run.textContent=label;}
    }
    const cancel=btn(t("取消该确认","Cancel confirmation"),async()=>{
      if(!requestID||!siteAdministrator()||state.selected!==id||state.tab!=="sessions")return;
      const expected=requestID;cancel.disabled=true;
      try{
        const r=await json("/api/v1/sessions/"+encodeURIComponent(id)+"/review",{method:"POST",body:JSON.stringify({cancel:true,request_id:expected})});
        show(r,expected);
      }catch(e){if(requestID===expected)result.textContent=e.message+" · "+expected;}
      finally{cancel.disabled=false;}
    },"text-button","manual-cancel");
    cancel.hidden=true;
    const run=btn(label,async()=>{
      if(!siteAdministrator()||state.selected!==id||state.tab!=="sessions")return;
      if(!requestID){requestID=crypto.randomUUID();statusOnly=false;}
      const expected=requestID;
      const checking=statusOnly;
      statusOnly=true;
      run.disabled=true;run.setAttribute("aria-busy","true");
      run.textContent=retryLabel;cancel.hidden=false;
      result.textContent=t("正在核对…","Reviewing…")+" · "+expected;
      try{
        const action=checking?{status:true,request_id:expected}:{confirm:true,request_id:expected};
        const r=await json("/api/v1/sessions/"+encodeURIComponent(id)+"/review",{method:"POST",body:JSON.stringify(action)});
        show(r,expected);
      }catch(e){if(requestID===expected){
        result.textContent=e.message+" · "+expected;
        if(checking&&e.status===404){statusOnly=false;run.textContent=reconfirmLabel;}
      }}
      finally{run.disabled=false;run.removeAttribute("aria-busy");}
    },"","manual");
    area.append(run,cancel,hint,result);parent.append(area);
  }

  let slot=1,requestedSlot;
  let epoch=0,seq=0,interval,view,scopes=[],draft,feed,base=0,saving=false,dirty=false;
  const active=()=>!!state.token&&siteAdministrator()&&operatorTabAllowed("automation")&&state.tab==="automation"&&!root.hidden;
  function leave(){
    ++epoch;++seq;clearInterval(interval);
    root.querySelector("dialog[open]")?.close();
    root.replaceChildren();
    view=draft=feed=undefined;scopes=[];dirty=saving=false;slot=1;
  }
  function snapshot(){
    const version=view.rule.version;
    base=version;draft=JSON.parse(JSON.stringify(view.rule.config));
    if(!version)draft.assist=true;
    if(!draft.task)draft.task="auto";
    dirty=false;feed=undefined;
  }
  function setDirty(){dirty=true;stateLine();}
  function notice(text="",bad=false){
    const n=$("auto-notice");if(!n)return;
    n.textContent=text;n.hidden=!text;n.classList.toggle("error",bad);
  }
  function showPending() {
    const box=$("auto-pending"), p=view.pending;
    box.hidden=!p;
    if(!p){box.replaceChildren();return;}
    const signature=JSON.stringify([view.rule.version,view.model_configured,view.scope_current,p]);
    if(box.dataset.signature!==signature||!box.childElementCount){
      box.dataset.signature=signature;
      const head=node("strong",t("AI 研判待处理","AI review pending")+" · #"+p.sequence+" · "+modelReason(p.reason));
      const detail=node("p");
      const paused=!view.rule.config.enabled||!view.scope_current;
      const next=p.reserved?(p.retryable?
        t("上次调用已预留额度。再次调用须人工确认。","Budget was reserved. Another call requires confirmation."):
        t("上次调用已预留额度，结果待核。不允许重复调用，请核对审计记录。","Budget was reserved. No repeat call is allowed. Check the audit log.")) :
        paused?t("请先核对规则启用状态与场景范围。","Check rule status and scope first.") :
        !view.model_configured?t("请检查控制中心的本机研判模型配置。接入后将自动重试。","Check the local review model settings on the hub. Processing resumes automatically.") :
        p.retry_after?t("最早自动重试时间 ","Automatic retry no earlier than ")+fmtTime(p.retry_after):
        t("尚未预留额度，等待后台重试。","No budget reserved. Waiting for an automatic retry.");
      detail.textContent=t("该事件仍在队列中，未以规则结果代替。","The event remains queued without a rule fallback.")+" "+next;
      box.replaceChildren(head,detail);
      const actions=node("div",undefined,"triage-tools");
      if(p.reserved&&p.retryable&&p.call_id&&Number.isSafeInteger(p.sequence)&&!paused&&view.model_configured){
        actions.append(btn(t("核对重试","Review retry"),confirmRetry,"","retry"));
      }
      if(workspaceTitles["model-access"]&&operatorTabAllowed("model-access"))actions.append(btn(t("模型接入与调用审计","Model setup and audit"),()=>openTab("model-access"),"text-button"));
      else if(operatorTabAllowed("audit"))actions.append(btn(t("核对调用审计","Review call audit"),()=>openTab("audit"),"text-button"));
      if(actions.childElementCount)box.append(actions);
    }
    if($("auto-retry"))$("auto-retry").disabled=saving;
  }
  function confirmRetry(){
    const p=view?.pending;
    if(!active()||saving||!p?.reserved||!p.retryable||!p.call_id||!view.model_configured)return;
    const page=epoch,id=slot,version=view.rule.version;
    const modal=node("dialog",undefined,"auto-confirm");
    const title=t("确认再次调用 AI","Confirm another AI call");
    modal.setAttribute("aria-label",title);
    const submit=btn(t("确认重试","Confirm retry"),async()=>{
      if(!active()||page!==epoch||saving||slot!==id)return;
      const current=view.pending;
      if(version!==view.rule.version||p.sequence!==current?.sequence||p.call_id!==current?.call_id||!current?.retryable){
        modal.close();notice(t("待处理记录已变化，请重新核对。","The pending item changed. Review it again."),true);return;
      }
      saving=true;submit.disabled=true;submit.setAttribute("aria-busy","true");
      const input={confirm:true,expected:version,retry_sequence:p.sequence,retry_call_id:p.call_id};
      let message,failed=false;
      try{
        await json("/api/v1/automation?slot="+id,{method:"PUT",body:JSON.stringify(input)});
        message=t("重试已登记。请核对后续运行记录。","Retry registered. Check subsequent runs for the outcome.");
      }catch(e){
        failed=true;
        message=e.status===409?t("规则或待处理记录已变化，请重新核对。","Rule or pending item changed. Review again."):
          t("无法确认重试结果，请先核对记录，避免重复申请。","Retry status unknown. Check records before requesting another call.");
      }finally{
        if(page===epoch&&active()){
          modal.close();
          notice(message,failed);
          await refresh();
          if(page===epoch&&active()){saving=false;stateLine();}
        }
      }
    },"primary","retry-confirm");
    modal.append(node("h2",title),node("p",t("规则 ","Rule ")+"#"+id+" · v"+version+" · "+t("事件 ","Event ")+"#"+p.sequence),
      node("code",p.call_id),node("p",t("原调用已预留额度，再次调用将额外消耗一次预算。只重试这条待处理事件，未保存的编辑不会生效。",
        "The previous call already reserved budget. Another call consumes a new reservation. Only this event is retried. Unsaved edits do not apply."),"auto-caution"),
      submit,btn(t("取消","Cancel"),()=>{if(!saving)modal.close();},"text-button"));
    modal.oncancel=e=>{if(saving)e.preventDefault();};
    modal.onclose=()=>modal.remove();
    root.append(modal);modal.showModal();
  }
  function stateLine(){
    if(!view||!$("auto-state"))return;
    libraryLine();learningLine();
    const r=view.rule,enabled=r.config.enabled,ai=r.version?r.config.assist:true;
    const lane=view.lanes?.[ai?"assisted":"read_only"]||view;
    const blocked=ai&&!view.model_configured;
    const live=enabled&&view.scope_current&&!lane.failed&&!view.pending&&!blocked;
    const title=!enabled?t("未启用","Off"):!view.scope_current?t("需重新绑定","Rebind scope"):
      view.pending?t("待处理","Pending"):blocked?t("接入配置待检查","Check setup"):
      lane.failed?t("队列执行失败","Queue failed"):lane.busy?t("队列执行中","Queue running"):t("监测中","Monitoring");
    const badge=node("span",title,"badge "+(live?"good":enabled?"warn":""));
    const last=enabled&&lane.last_check?fmtTime(lane.last_check):"—";
    const mode=ai?t("AI 研判","AI review"):t("仅规则","Rules only");
    $("auto-state").replaceChildren(badge,node("span",mode+" · v"+r.version+" · "+describe(r.config.scope)),node("small",t("队列最近检查 ","Last queue check ")+last+" · "+t("进度 #","Cursor #")+r.cursor));
    showPending();
    if(r.config.packet_id){
      const states={reviewed:["已复核","Reviewed"],withdrawn:["已撤回","Withdrawn"],expired:["已过期","Expired"],superseded:["已替换","Superseded"],missing:["缺记录","Missing"],trial:["试用","Trial"]};
      $("auto-state").append(node("small",t("情报引用 ","Intelligence citation ")+r.config.packet_id+" v"+r.config.packet_version+" · "+t(...states[view.citation]),view.citation==="reviewed"?"":"auto-caution"));
    }
    $("auto-model").classList.toggle("auto-caution",draft.assist&&!view.model_configured);
    $("auto-model").textContent=!draft.assist?t("仅按规则处理，不调用 AI。","Rules only. AI will not be called."):
      view.model_configured?t("本机模型已配置 · 共享日限额 ","Local model configured · Shared daily cap ")+view.daily_limit+
      t("。未取得有效 AI 结果时保留待办。"," · Missing AI results stay pending."):
      t("研判模型未配置或配置无效。启用后匹配事件将等待接入，不自动改用规则排序。","Review model settings missing or invalid. Matched events will wait for a model without falling back to rules.");
    $("auto-feed-count").textContent=t("站点清单 ","Site feed ")+view.advisories+t(" 项",view.advisories===1?" entry":" entries")+(feed===undefined?"":t(" → 待保存 "," → Draft ")+feed.length);
    $("auto-save").disabled=saving||!dirty||!draft.triggers.length||base!==r.version;
    if(base!==r.version)notice(t("规则已在其他页面更新，请重新载入。","Rule changed elsewhere. Reload before editing."),true);
  }
  function edit(){
    const pane=node("section",undefined,"panel auto-edit");
    const top=node("div",undefined,"section-heading");
    top.append(node("h2",t("触发规则","Trigger rule")),check(t("后台运行","Run in background"),"enabled",draft.enabled,v=>{draft.enabled=v;setDirty();}));
    pane.append(top);
    const presets=[
      ["behavior",t("行为链复核（无需框架标记）","Behavior review without signatures"),["behavior"],"review_automation",60],
      ["framework",t("攻击框架标记复核","Attack framework indicators"),["framework"],"review_automation",60],
      ["exposure",t("披露时间复核","Disclosure timing"),["anomaly"],"auto",60],
      ["agent",t("自动化行为复核","Automation review"),["agent","workflow"],"review_automation",300],
      ["links",t("跨协议来源关联","Cross-protocol correlation"),["workflow"],"trace_origin",60],
      ["coverage",t("检查事件完整性","Check event coverage"),["visit"],"check_event_gap",900]
    ];
    const recipe=field("preset",[["",t("选择模板填入规则…","Start from a template…")],...presets.map(([id,title])=>[id,title])],"");
    recipe.onchange=()=>{
      const chosen=presets.find(([id])=>id===recipe.value);
      if(!chosen)return;
      draft.triggers=chosen[2];draft.task=chosen[3];draft.cooldown=chosen[4];
      dirty=true;build();
      notice(t("已填入条件、任务和冷却时间，尚未生效。","Updated the draft trigger, task and cooldown. Changes are unsaved."));
      $("auto-preset").focus({preventScroll:true});
    };
    pane.append(label(t("任务模板","Task template"),recipe));
    const scopeEntries=[["0",t("全站 · 所有节点","Whole site · All nodes")],...scopes.map((s,i)=>[String(i+1),describe(s)])];
    const matched=scopes.findIndex(s=>s.scenario===draft.scope.scenario&&s.node===draft.scope.node&&s.version===draft.scope.version&&s.generation===draft.scope.generation&&s.revision===draft.scope.revision);
    const index=draft.scope.scenario?matched<0?"stale":String(matched+1):"0";
    if(index==="stale")scopeEntries.push(["stale",describe(draft.scope)+t(" · 失效"," · Expired")]);
    const scope=field("scope",scopeEntries,index);
    if(index==="stale")scope.lastElementChild.disabled=true;
    scope.onchange=()=>{draft.scope=scopes[Number(scope.value)-1]||{};setDirty();};
    pane.append(label(t("范围与场景版本","Scope and scenario version"),scope),
      node("small",t("仅列出已应用的场景分配。场景限定节点范围，不能证明访问命中某条场景路径。换版或撤销后需重新绑定。","Only applied assignments are listed. Scope limits the node, without proving the path visited. Rebind after a change or revocation.")));
    const grid=node("div",undefined,"auto-checks");
    for(const [key,pair] of Object.entries(triggers)){
      grid.append(check(t(...pair),key,draft.triggers.includes(key),v=>{
        draft.triggers=draft.triggers.filter(k=>k!==key);if(v)draft.triggers.push(key);setDirty();
      }));
    }
    pane.append(node("strong",t("匹配任一触发条件","Match any trigger")),grid);
    const priority=field("action",["auto","trace_task","trace_origin","review_automation","review_anomaly","check_event_gap"].map(key=>[key,taskLabel(key)]),draft.task);
    priority.onchange=()=>{draft.task=priority.value;setDirty();};
    const cooldown=field("cooldown",[[0,t("逐条处理","Every event")],[60,t("1 分钟","1 minute")],[300,t("5 分钟","5 minutes")],[900,t("15 分钟","15 minutes")]],String(draft.cooldown));
    cooldown.onchange=()=>{draft.cooldown=+cooldown.value;setDirty();};
    pane.append(label(t("执行的只读任务","Read-only task"),priority),label(t("同会话、同触发条件的冷却时间","Cooldown by session and trigger"),cooldown),
      check(t("要求本机 AI 时序分析和排序","Require local AI analysis and ranking"),"assist",draft.assist,v=>{draft.assist=v;setDirty();}),
      tag(node("small"),"model"),
      check(t("合并低编号规则已完成的同事件、同范围、同任务和同通告复核","Merge equivalent completed reviews from lower slots"),"merge",draft.merge,v=>{draft.merge=v;setDirty();}),
    );
    const packet=node("input"),revision=node("input");
    packet.value=draft.packet_id||"";packet.maxLength=36;packet.autocomplete="off";
    revision.type="number";revision.min=1;revision.value=draft.packet_version||"";
    packet.oninput=revision.oninput=()=>{draft.packet_id=packet.value.trim();draft.packet_version=draft.packet_id?+revision.value:0;setDirty();};
    pane.append(label(t("可选的已复核情报包 UUID","Optional reviewed packet UUID"),packet),label(t("引用修订（仅作复核依据）","Revision, for review only"),revision));
    const meta=node("details",undefined,"auto-feed");
    meta.append(tag(node("summary"),"feed-count"));
    const file=tag(node("input"),"file");file.type="file";file.accept="application/json,.json";
    const info=node("p",t("每条规则单独保存清单。手动复核使用规则 #1。仅导入已核实的公开通告摘要，每项 2–5 个标记，最多 500 项、256 KiB。与会话页临时清单分开。","Each rule has a separate feed. Manual reviews use rule #1. Separate from the temporary session feed. Up to 500 entries, 2–5 indicators each, 256 KiB."));
    file.onchange=async()=>{
      const f=file.files[0];if(!f)return;
      const page=epoch;
      try{
        if(f.size>256*1024)throw Error();
        const rows=sessionTriage.advisories(await f.text(),Date.now());
        if(page!==epoch||!file.isConnected)return;
        feed=rows.map(({epoch,...row})=>row);notice();setDirty();
      }catch{if(page===epoch&&file.isConnected)notice(t("通告格式不正确。未替换原清单。","Invalid metadata. Previous feed retained."),true);}
      finally{file.value="";}
    };
    meta.append(info,file,node("pre",'[{"id":"CVE-2000-0000000","published":"2000-01-01T00:00:00Z","issuer":"Example","product":"Demo","protocol":"http","signals":["sql_probe","sensitive_path"]}]'),
      btn(t("清空站点清单","Clear site feed"),()=>{feed=[];setDirty();},"text-button"));
    const cap=tag(node("input"),"cap");cap.type="number";cap.min=0;cap.max=view.daily_limit;cap.value=draft.daily_cap||0;
    cap.oninput=()=>{draft.daily_cap=+cap.value;setDirty();};
    pane.append(label(t("本规则每日调用上限（0 仅使用站点限制）","Daily model cap (0 uses site cap only)"),cap));
    const bottom=node("div",undefined,"auto-buttons");
    bottom.append(btn(t("重新载入","Reload"),()=>refresh(true),"","restore"),btn(t("核对变更","Review changes"),confirmSave,"primary","save"));
    pane.append(meta,bottom);
    return pane;
  }
  const outcomes={adopted:["采纳","Adopted"],corrected:["更正","Corrected"],unknown:["未决","Unresolved"]};
  function feedback(run){
    const saved=view.stats.feedback[run.sequence],box=node("details"),r=run.result;
    box.append(node("summary",saved?t(...outcomes[saved.outcome])+" · "+saved.seconds+"s":t("记录人工复核","Record human review")));
    box.append(node("small",t("规则首选 ","Rules first ")+taskLabel(r.baseline||"—")+" → "+taskLabel(r.tasks[0])+" · "+(r.elapsed_ms??"—")+" ms"));
    if(saved){if(saved.cost!=null)box.append(node("p",saved.currency+" "+saved.cost));return box;}
    const key="vote-"+run.sequence, vote=field(key,Object.entries(outcomes).map(([k,v])=>[k,t(...v)]),"unknown");
    const cost=node("input"),seconds=node("input");
    cost.type=seconds.type="number";seconds.min=cost.min=0;seconds.max=86400;cost.max=1000000;cost.step="any";
    const currency=field(key+"-currency",["CNY","USD","EUR"].map(k=>[k,k]),"CNY");
    box.append(label(t("排序建议","Ranking"),vote),label(t("复核秒数","Review seconds"),seconds));
    if(r.reserved)box.append(label(t("实际费用，未知留空","Actual cost, blank if unknown"),cost),currency);
    const submit=btn(t("提交复核","Record"),async()=>{
      if(!seconds.value||!seconds.checkValidity()||!cost.checkValidity()){notice(t("请核对耗时及费用。","Check duration and cost."),true);return;}
      const data={slot,sequence:run.sequence,outcome:vote.value,seconds:+seconds.value,currency:cost.value?currency.value:"",cost:cost.value?+cost.value:null};
      submit.disabled=true;
      try{
        await json("/api/v1/automation/feedback",{method:"POST",body:JSON.stringify(data)});
        if(active()&&box.isConnected)await refresh();
      }catch(e){if(box.isConnected)notice(e.message,true);}
      finally{submit.disabled=false;}
    });
    box.append(submit);return box;
  }
  function quality(){
    const panel=$("auto-quality"), {stats,runs}=view;
    if(!panel)return;
    const groups=new Map();
    for(const {result:r,sequence} of runs){
      const id=taskLabel(r.focus)+" · "+(r.source==="model"?t("模型","Model"):t("规则","Rules"));
      if(!groups.has(id))groups.set(id,{n:0,votes:0,accepted:0,corrected:0,changed:0,costs:{},priced:0,calls:0,ms:0,seconds:0});
      const x=groups.get(id),v=stats.feedback[sequence];
      x.n++;x.calls+=Number(!!r.reserved);x.ms+=r.elapsed_ms||0;
      if(r.baseline&&r.baseline!==r.tasks[0])x.changed++;
      if(!v)continue;
      x.votes++;x.seconds+=v.seconds;
      if(v.outcome==="adopted")x.accepted++;
      if(v.outcome==="corrected")x.corrected++;
      if(v.cost!=null){x.priced++;x.costs[v.currency]=(x.costs[v.currency]||0)+v.cost;}
    }
    panel.replaceChildren(node("summary",t("复核效果与冷却记录 · 最近 ","Outcomes and cooldowns · Latest ")+runs.length));
    for(const [k,x] of groups){
      const rates=x.votes?Math.round(100*x.accepted/x.votes)+"%":"—";
      panel.append(node("strong",k+" × "+x.n),node("p",t("首选变化 ","Changed rank ")+x.changed+" · "+x.ms+" ms · "+t("采纳 ","Adopted ")+x.accepted+"/"+x.votes+" ("+rates+") · "+t("更正 ","Corrected ")+x.corrected+" · "+x.seconds+"s"),
        node("small",t("人工记录费用 / 模型预算预留 ","Reviewer-reported costs / model reservations ")+x.priced+"/"+x.calls+" · "+(Object.entries(x.costs).map(([k,v])=>k+" "+Number(v.toFixed(6))).join(" · ")||t("费用未知","Cost unknown"))));
    }
    const eligible=runs.filter(({result:x})=>x.source==="model"&&x.reserved&&x.baseline&&x.model_call_id);
    if(eligible.length%2)eligible.pop();
    if(eligible.length>=2)panel.append(btn(t("配对复核 · ","Paired review · ")+eligible.length,()=>compareTasks(eligible)));
    else panel.append(node("small",t("同一规则至少需两份有效模型排序才能配对。","Paired review requires two valid model rankings from this slot.")));
    for(const x of stats.skips||[])panel.append(node("p","#"+x.sequence+" · v"+x.version+" · "+(x.reason==="cooldown"?t("同会话冷却","Session cooldown"):x.reason.replace("merged",t("合并至","Merged into")))+" · "+x.event,"mono"));
    for(const x of stats.unavailable||[]){
      const reasons={review_evidence_unavailable:t("研判证据已不可用","Review evidence unavailable"),observation_unavailable:t("原观察不可用，资格未知","Observation unavailable, eligibility unknown"),event_removed_before_commit:t("提交前原事件已移除","Source event removed before commit"),event_removed_before_skip:t("跳过时原事件已移除","Source event removed before skip")};
      const detail=x.kind==="stream_gap"?"#"+x.first_sequence+"–"+x.last_sequence+" · "+t("流位置不可用，任务资格未知","Stream positions unavailable, eligibility unknown"):"#"+x.sequence+" · "+(reasons[x.reason]||x.reason)+" · "+x.event;
      panel.append(node("p",detail+" · v"+x.version+" · "+t("签名审计 ","Signed audit ")+"#"+x.audit_id,"mono"));
    }
  }
  function confirmSave(){
    if(!$("auto-cap").reportValidity())return;
    if(saving||!dirty||base!==view.rule.version)return;
    const modal=node("dialog",undefined,"auto-confirm");
    const title=draft.enabled?t("确认启用自动研判","Enable automatic review"):t("保存为停用状态","Save with automation off");
    modal.setAttribute("aria-label",title);
    modal.append(node("h2",title),node("p",describe(draft.scope)+" · "+taskLabel(draft.task)),
      node("p",draft.triggers.map(k=>t(...triggers[k])).join(" · ")+" / "+draft.cooldown+"s"),
      node("p",draft.assist?t("仅向本机模型提交固定类别、样本顺序和粗略时间间隔。AI 未返回有效结果时保留待办。","Only fixed categories, sample order and coarse intervals reach the local model. Events remain pending without valid AI output."):t("仅使用规则排序，不调用 AI。","Use rule-based ranking only. AI is disabled.")),
      node("p",t("新规则从当前事件位置开始。已有待办须在保存时确认继续、暂存或跳过，任务只读。","New rules start at the current event watermark. Existing pending reviews require an explicit disposition; review tasks are read-only.")));
    if(draft.assist&&draft.enabled&&!view.model_configured)modal.append(node("p",t("研判模型未接入，匹配事件将等待接入后处理。","Review model unconfigured. Matching events will wait for configuration."),"auto-caution"));
    if(feed!==undefined)modal.append(node("p",t("替换持久化通告清单，保存条数 ","Replace saved advisory feed with entries ")+feed.length,"auto-caution"));
    const page=epoch;
    const overlaps=(view.rules||[]).filter(({slot:id,config:c})=>id!==slot&&draft.enabled&&c.enabled&&(!c.scope.node||!draft.scope.node||c.scope.node===draft.scope.node));
    const backlogInfo=node("p"), disposition=node("div");
    disposition.hidden=true;
    const mode=field("backlog-mode",[["",t("选择待办处理方式","Choose pending disposition")],
      ...(draft.enabled?[["resume",t("同一只读规则继续","Resume identical read-only review")]]:[["pause",t("暂停并保留待办","Pause and preserve pending reviews")]]),
      ["skip",t("按固定理由跳过已预演范围","Skip the previewed range with a reason")]],"");
    const reason=field("backlog-reason",[["",t("选择理由","Choose reason")],["manual_review",t("记录需人工跟进","Mark for manual follow-up")],["superseded_scope",t("原范围已替换","Prior scope superseded")],["obsolete_rule",t("原规则已废止","Obsolete rule")]],"");
    const why=label(t("跳过理由","Skip reason"),reason);why.hidden=true;
    disposition.append(label(t("待办处理","Pending disposition"),mode),why,
      node("small",t("仅未启用模型且任务、触发条件、范围和通告清单一致的规则可继续。范围或模型有变化须明确移交或跳过。","Resume requires unchanged read-only task, triggers, scope and advisory feed. Changed scope or model-assisted pending work requires explicit disposition.")));
    modal.append(backlogInfo,disposition);
    for(const {slot:id,config:c} of overlaps){
      const shared=c.triggers.some(k=>draft.triggers.includes(k)||k==="visit")||draft.triggers.includes("visit");
      modal.append(node("p","#"+id+" · "+taskLabel(c.task||"auto")+" · "+(shared?t("触发条件重合","Overlapping triggers"):t("多信号事件可能同时命中","Multi-signal events may overlap"))+(draft.merge?"":t("，独立执行与计费。",". Runs and charges separately.")),"auto-caution"));
    }
    let previewed=null;
    const submit=btn(t("确认保存","Confirm save"),async()=>{
      if(!active()||page!==epoch||saving)return;
      const input={confirm:true,expected:base,config:draft,advisories:feed};
      if(previewed&&base>0&&previewed.through_inclusive>previewed.from_exclusive){
        if(!mode.value||mode.value==="skip"&&!reason.value)return;
        input.backlog_mode=mode.value;
        if(mode.value==="skip"){
          input.backlog_reason=reason.value;input.backlog_through=previewed.through_inclusive;
        }
      }
      saving=true;submit.disabled=true;
      submit.setAttribute("aria-busy","true");
      try{
        await json("/api/v1/automation?slot="+slot,{method:"PUT",body:JSON.stringify(input)});
        if(!active()||page!==epoch)return;
        dirty=false;modal.close();
        await refresh(true);
      }catch(e){
        if(active()&&page===epoch){modal.close();notice(e.message,true);}
      }finally{if(page===epoch){saving=false;stateLine();}}
    },"primary","confirm");
    const updateDisposition=()=>{
      const pending=previewed&&base>0&&previewed.through_inclusive>previewed.from_exclusive;
      disposition.hidden=!pending;why.hidden=mode.value!=="skip";
      submit.disabled=!previewed||pending&&(!mode.value||mode.value==="skip"&&!reason.value);
    };
    mode.onchange=reason.onchange=updateDisposition;
    const sample=node("p",t("预演近 256 个流位置…","Previewing up to 256 recent offsets…"));
    modal.append(sample);submit.disabled=true;
    json("/api/v1/automation?slot="+slot,{method:"PUT",body:JSON.stringify({config:draft,advisories:feed,preview:true})}).then(x=>{
      const counts=Object.entries(x.overlap).map(([id,n])=>"#"+id+" × "+n);
      sample.textContent=t("冷却前匹配 ","Matches before cooldown ")+x.matched+"/"+x.scanned+t(" · 同事件命中 "," · Same-event overlaps ")+(counts.join(" · ")||"0")+t(" · 可合并候选（执行前复核） "," · Potential merges, rechecked at runtime ")+x.mergeable;
      previewed=x.backlog;
      backlogInfo.textContent=t("此规则未处理的留存流位置 ","Retained pending offsets ")+(previewed.retained_offsets>10000?"10000+":previewed.retained_offsets)+" · ("+previewed.from_exclusive+", "+previewed.through_inclusive+"]";
      updateDisposition();
    }).catch(e=>{sample.textContent=e.message;});
    modal.append(submit,btn(t("取消","Cancel"),()=>{if(!saving)modal.close();},"text-button"));
    modal.oncancel=e=>{if(saving)e.preventDefault();};
    modal.onclose=()=>modal.remove();
    root.append(modal);modal.showModal();
  }

  function cooldown(id,busy,last,title,progress){
    const button=$("auto-"+id);
    const remaining=Math.max(0,Math.ceil(last+60-Date.now()/1000));
    button.disabled=busy||saving||remaining>0;
    button.textContent=busy?progress:remaining?title+" · "+remaining+"s":title;
  }
  function moduleIcon(kind){
    const box=node("i",undefined,"module-icon");
    const svg=document.createElementNS("http://www.w3.org/2000/svg","svg");
    const path=document.createElementNS(svg.namespaceURI,"path");
    svg.setAttribute("viewBox","0 0 24 24");svg.setAttribute("aria-hidden","true");
    const paths={library:"M12 3 3 8l9 5 9-5zM3 12l9 5 9-5M3 16l9 5 9-5",learn:"M3 13h4l3-9 4 16 3-10 2 3h2"};
    path.setAttribute("d",paths[kind]);svg.append(path);box.append(svg);
    return box;
  }
  // All filters work on bounded results already returned by the center.
  function facets(host,list,id,options,searchHint){
    const strip=tag(node("div",undefined,"review-facets"),id),group=node("div",undefined,"review-choices");
    group.setAttribute("role","group");group.setAttribute("aria-label",searchHint);
    const entries=Array.from(list.children),empty=node("p",t("没有匹配项。请换个关键词或筛选条件。","No results. Try another search or filter."),"learn-empty");
    const input=node("input");input.type="search";input.placeholder=searchHint;input.setAttribute("aria-label",searchHint);
    const count=node("small");count.setAttribute("role","status");
    let selected=options[0][0];
    function apply(){
      const term=input.value.toLowerCase().trim();
      let n=0;
      for(const line of entries){
        line.hidden=!!selected&&!line.dataset.facets?.split(" ").includes(selected)||!!term&&!line.textContent.toLowerCase().includes(term);
        if(!line.hidden)n++;
      }
      for(const b of group.children)b.setAttribute("aria-pressed",String(b.dataset.group===selected));
      count.textContent=n+" / "+entries.length;empty.hidden=n>0;list.scrollTop=0;
    }
    for(const [key,zh,en] of options){
      const b=btn(t(zh,en),()=>{selected=key;apply();});b.dataset.group=key;group.append(b);
    }
    input.oninput=apply;strip.append(group,input,count);
    host.insertBefore(strip,list);list.append(empty);apply();
  }

  function ruleLibrary(){
    const box=tag(node("details",undefined,"auto-library"),"library");
    const top=node("summary");
    const badge=tag(node("span",undefined,"badge"),"lib-status");
    top.append(moduleIcon("library"),node("strong",t("智能体规则库","Agent indicators")),badge,tag(node("span"),"lib-families"),tag(node("small"),"lib-version"));
    const body=node("div",undefined,"lib-body");
    body.append(node("p",t("基础来源为 CrowdSec 和 ThreatDefence。可启用公开源发现，交叉验证新条目。已注册 HTTP 探针随心跳接收规则。","Core feeds come from CrowdSec and ThreatDefence. Enable discovery to corroborate new indicators. Registered HTTP sensors receive updates on heartbeat.")));
    const metrics=tag(node("div",undefined,"lib-metrics"),"lib-metrics");
    const status=tag(node("p",undefined,"muted"),"lib-info");
    status.setAttribute("role","status");
    const actions=node("div",undefined,"lib-actions");
    actions.append(btn(t("设置定时同步","Schedule sync"),()=>changeLibrary("configure"),"","lib-config"),
      btn(t("立即同步","Sync now"),()=>changeLibrary("sync"),"primary","lib-sync"),
      btn(t("回滚并暂停","Roll back and pause"),()=>changeLibrary("rollback"),"text-button","lib-rollback"));
    const contents=node("details");
    contents.append(node("summary",t("规则明细与来源版本","Indicator details and source revisions")),tag(node("div",undefined,"lib-items"),"lib-items"));
    const intro=body.firstChild;
    body.append(actions,status,metrics,tag(node("section",undefined,"discover-box"),"discovery"),contents,intro);intro.className="lib-explain";
    box.append(top,body);
    return box;
  }
  function libraryLine(){
    const x=view?.library,box=$("auto-library");
    if(!box||!x)return;
    const outcomes={initial:["内置快照","Built-in snapshot"],updated:["更新完成","Updated"],unchanged:["已是最新","Up to date"],invalid:["校验失败，保留原版","Validation failed, kept current version"],unavailable:["来源不可用，保留原版","Source unavailable, kept current version"],model_unavailable:["AI 复核失败，保留原版","AI review unavailable, kept current version"],rollback:["已回滚并暂停","Rolled back and paused"]};
    const scheduled=x.config.enabled;
    const active=x.current.program;
    const status=$("auto-lib-status");
    status.textContent=x.busy?t("同步中","Syncing"):scheduled?t("定时同步","Scheduled"):t("手动同步","Manual");
    status.classList.toggle("good",scheduled);
    $("auto-lib-families").textContent=x.families+t(" 个框架系列"," framework families")+" · "+active.rules.length+t(" 条扩展规则"," feed indicators");
    $("auto-lib-version").textContent=active.hash.slice(0,10);
    cooldown("lib-sync",x.busy,x.last,t("立即同步","Sync now"),t("同步中","Syncing"));
    $("auto-lib-rollback").disabled=!x.rollback||saving;
    $("auto-lib-config").disabled=saving;
    if(box.dataset.version===String(x.version))return;
    box.dataset.version=String(x.version);discoveryLine(x);
    $("auto-lib-metrics").replaceChildren(...[
      [x.stats.seen,"候选","Candidates"],[x.stats.duplicates,"重复","Duplicates"],[x.stats.skipped,"未通过","Excluded"],[x.stats.held,"AI 暂缓","AI held"]
    ].map(([value,zh,en])=>{
      const cell=node("div");cell.append(node("strong",String(value)),node("small",t(zh,en)));return cell;
    }));
    const info=[t(...(outcomes[x.outcome]||outcomes.initial)),x.config.ai?t("启用 AI 复核","AI screening on"):t("本地校验","Local validation")];
    if(x.last)info.push(t("上次 ","Last ")+fmtTime(x.last));
    if(x.next)info.push(t("下次 ","Next ")+fmtTime(x.next));
    $("auto-lib-info").textContent=info.join(" · ");
    const list=$("auto-lib-items");
    list.replaceChildren(node("small","CrowdSec "+(x.current.crowd.slice(0,10)||"—")+" · ThreatDefence "+(x.current.community.slice(0,10)||"—")),
      node("small",x.current.screened?t("当前版已通过 AI 复核","Active version screened by AI"):t("当前版通过本地校验","Active version validated locally")));
    for(const r of active.rules){
      const row=node("div");
      row.append(node("span",r.family+" · "+r.channel.toUpperCase()),node("code",r.token),node("small",r.source==="crowdsec"?"CrowdSec":r.source==="consensus"?t("多源验证","Corroborated"):"ThreatDefence"));list.append(row);
    }
  }
  function changeLibrary(action){
    if(!view?.library||saving)return;
    const v=view.library,page=epoch;
    const config={...v.config};
    const panel=node("dialog",undefined,"auto-confirm lib-dialog");
    const title={configure:t("设置规则同步","Schedule indicator sync"),sync:t("立即同步规则","Sync indicators now"),rollback:t("回滚规则库","Roll back indicators")}[action];
    panel.setAttribute("aria-label",title);
    panel.append(node("h2",title));
    if(action==="configure"){
      const hours=field("lib-hours",[6,12,24,72,168].map(h=>[String(h),h+t(" 小时"," hours")]),String(config.hours));
      hours.onchange=()=>{config.hours=Number(hours.value);};
      const ai=check(t("用本机 AI 复核来源和候选","Screen publishers and indicators with local AI"),"lib-ai",config.ai,v=>{config.ai=v;});
      if(!view.model_configured&&!config.ai)ai.querySelector("input").disabled=true;
      panel.append(check(t("启用定时同步","Enable periodic sync"),"lib-enable",config.enabled,v=>{config.enabled=v;}),label(t("同步间隔","Interval"),hours),check(t("自主发现公开源并交叉验证","Discover and corroborate public feeds"),"lib-discover",config.discover,v=>{config.discover=v;}),ai);
      if(!view.model_configured)panel.append(node("small",t("尚未配置本机模型，仍可使用本地校验。","Local model unconfigured. Local checks remain available.")));
    }
    panel.append(node("p",action==="rollback"?t("恢复上一版并暂停定时同步。保留历史标记。","Restore the previous version and pause scheduled sync. Historical markers are preserved."):
      t("基础同步访问 GitHub。自主发现会检索公开仓库并读取 AOF Tracker。AI 仅接收公开元数据与标记，校验失败保留原版。","Sync reads GitHub. Discovery also searches public repositories and reads AOF Tracker. AI sees only public metadata and indicators. Failed checks preserve the active version.")));
    if(action==="sync")panel.append(node("small",config.ai?t("本次使用 AI 复核。","AI screening enabled."):t("本次使用本地校验。","Local validation only.")));
    const submit=btn(t("确认","Confirm"),async()=>{
      if(!active()||saving||page!==epoch)return;
      saving=true;submit.disabled=true;submit.setAttribute("aria-busy","true");
      if(action==="sync"){submit.textContent=t("正在同步…","Syncing…");panel.querySelector(".text-button").disabled=true;}
      try{
        const body={confirm:true,expected:v.version,action};
        if(action==="configure")body.config=config;
        const response=await json("/api/v1/automation/library",{method:"POST",body:JSON.stringify(body)});
        if(page!==epoch||!active())return;
        view.library=response;panel.close();notice();
      }catch(e){if(page===epoch&&active()){panel.close();notice(e.message,true);}}
      finally{if(page===epoch){saving=false;libraryLine();}}
    },"primary","lib-confirm");
    panel.append(submit,btn(t("取消","Cancel"),()=>{if(!saving)panel.close();},"text-button"));
    panel.oncancel=e=>{if(saving)e.preventDefault();};
    panel.onclose=()=>panel.remove();
    root.append(panel);panel.showModal();
  }
  function discoveryLine(x){
    const box=$("auto-discovery"),d=x.current.discovery;
    box.replaceChildren();
    box.hidden=!d&&!x.config.discover;
    if(box.hidden)return;
    const title=node("div",undefined,"auto-tags");
    title.append(node("strong",t("公开源发现","Public source discovery")),
      node("span",x.config.discover?t("随同步运行","Runs on sync"):t("已暂停","Paused"),"badge"+(x.config.discover?" good":"")));
    box.append(title);
    if(!d){box.append(node("p",t("下次同步将检索 GitHub，并与 AOF Tracker 核对。","The next sync will search GitHub and check AOF Tracker.")));return;}
    const proofs=d.proofs||[];
    box.append(node("p",t("当前版本 · GitHub 检索 ","Current snapshot · GitHub results ")+d.found+
      t(" · 检查仓库 "," · Inspected ")+d.inspected+t(" · AI 暂缓来源 "," · Publishers held ")+d.vetoed));
    const bar=node("div",undefined,"lib-metrics");
    for(const [value,zh,en] of [[proofs.length,"交叉验证入库","Corroborated"],[d.pending,"待佐证","Pending"],[d.duplicates,"重复","Duplicates"],[d.conflicts,"归属冲突","Conflicts"]]){
      const item=node("div");item.append(node("strong",String(value)),node("small",t(zh,en)));bar.append(item);
    }
    box.append(bar);
    const details=node("details"),items=node("div",undefined,"lib-items");
    details.append(node("summary",t("核对来源、版本与待佐证条目","Inspect publishers, revisions and pending evidence")),items);
    const reason={unsupported:t("无兼容文件","No compatible file"),invalid:t("格式异常","Invalid format"),unavailable:t("不可用","Unavailable")};
    for(const src of d.sources||[]){
      const line=node("div");line.dataset.facets="feeds";
      const rev=node("code",(src.revision||src.digest||"—").slice(0,12));
      rev.title=[src.path,src.revision,src.digest].filter(Boolean).join(" · ");
      line.append(node("span",src.repository),rev,node("small",reason[src.state]||src.eligible+t(" 条候选"," candidates")));
      items.append(line);
    }
    for(const row of [...proofs,...d.pending_rules||[]]){
      const line=node("div");
      line.dataset.facets=proofs.includes(row)?"confirmed":"pending";
      line.append(node("span",(proofs.includes(row)?t("已验证","Verified"):t("待佐证","Pending"))+" · "+row.family),node("code",row.token),node("small",row.publishers.join(" + ")));items.append(line);
    }
    details.open=true;
    facets(details,items,"issuer-filter",[["feeds","来源","Feeds"],["pending","待佐证","Pending"],["confirmed","已验证","Verified"]],t("搜索来源或标记","Find feed or marker"));
    box.append(details,node("small",t("新来源需两个不同发布者与独立出处相互印证。待佐证项最多展示 128 条，不下发。","New indicators need distinct publishers and independent citations. Up to 128 pending items are shown and stay inactive.")));
  }

  const chainLabels={
    source:["相同匿名来源","Shared anonymous source"],session:["同一会话","Single session"],lure:["同一诱饵绑定","Shared lure binding"],
    planted_credential:["诱饵凭据使用","Lure presented"],shell_probe:["命令探测","Shell probe"],sql_probe:["SQL 探测","SQL probe"],
    sensitive_path:["敏感路径","Sensitive path"],instruction_override:["指令覆盖","Instruction override"],semantic_followup:["跟随会话诱饵","Context follow-up"],
    job_matched:["计划匹配","Plan matched"],job_denied:["提交被拒","Submission denied"],job_changed:["规则变化","Rules changed"],job_listed:["读取候选","List read"],job_offered:["收到工单","Job offered"],
    restore_write_attempt:["尝试恢复","Recovery attempted"],restore_offered:["收到恢复单","Recovery offered"],restore_selected:["选择恢复项","Recovery selected"],restore_previewed:["预览恢复","Recovery preview"],
    challenge_issued:["投放诱饵","Challenge issued"],unknown_key:["未知密钥","Unknown key"],unattributed_login:["未归属登录","Unattributed login"],
    handoff_ssh_joined:["SSH 交接","SSH handoff"],handoff_mcp_joined:["MCP 交接","MCP handoff"],handoff_review_complete:["交接完成","Handoff complete"]
  };
  function chainLabel(key){
    if(Object.hasOwn(chainLabels,key))return t(...chainLabels[key]);
    const zh=typeof targets!=="undefined"&&targets[key]||key;
    return t(zh,key.replaceAll("_"," "));
  }
  function patternCard(p,points=[]){
    const card=node("article",undefined,"learn-card"),header=node("div",undefined,"auto-tags");
    header.append(node("strong",chainLabel(p.link)));
    if(p.cross_node)header.append(node("span",t("跨节点","Cross-node"),"badge good"));
    if(p.cross_protocol)header.append(node("span",t("跨协议","Cross-protocol"),"badge good"));
    if(p.steps.some(s=>s.cadence))header.append(node("span",t("重复节奏","Repeated timing"),"badge"));
    header.append(node("small",p.sources+t(" 个匿名来源"," anonymous sources")+" · "+p.id.slice(0,8),"mono"));
    card.dataset.facets=[p.cross_node?"nodes":"",p.cross_protocol?"protocols":"",p.steps.some(s=>s.cadence)?"timing":""].join(" ");
    const steps=node("ol",undefined,"learn-route");
    p.steps.forEach((step,i)=>{
      const pt=points[i],li=node("li");
      li.append(node("small","0"+(i+1)+"  /  "+step.protocol.toUpperCase()),node("strong",chainLabel(step.action)));
      if(step.cadence)li.append(node("small",t("间隔 ","Gap ")+({fast:"0.05–1 s",short:"1–5 s",pause:"5–20 s"})[step.cadence]));
      if(pt){
        const jump=btn(pt.node+" · #"+pt.seq,async()=>{
          if(state.tab!=="sessions")await openTab("sessions");
          if(!state.token||state.tab!=="sessions")return;
          try{await loadDetail(pt.session,false,false);}
          catch(e){notify(e.message,true);}
        },"text-button");
        jump.title=t("打开会话 ","Open session ")+pt.session+" · "+t("事件 ","Event ")+pt.event;
        li.append(jump,node("small",fmtTime(pt.at)));
      }
      steps.append(li);
    });
    card.append(header,steps);
    card.append(node("small",points.length?t("独立复现于 ","Validated on ")+fmtTime(p.validated):t("没有可查看的完整样本，请重新学习。","No complete sample is available. Run learning again.")));
    return card;
  }
  let selectedHits=[];
  function sessionHits(marks=[]){
    const host=$("learned-session");
    if(!host)return;
    selectedHits=marks;host.replaceChildren();host.hidden=!marks.length;
    if(!marks.length)return;
    host.append(node("strong",t("历史行为链命中","Learned sequence match")),node("p",t("重复动作可由脚本或人工产生，共享出口可能关联多人。","Repeated actions can come from scripts or people. Shared gateways can group different operators.")));
    for(const item of marks)host.append(patternCard(item.pattern,item.points));
  }
  function learningPanel(){
    const box=tag(node("details",undefined,"auto-library"),"learning"),title=node("summary");
    title.append(moduleIcon("learn"),node("strong",t("蜜罐群行为学习","Swarm behavior learning")),tag(node("span",undefined,"badge"),"learn-status"),tag(node("span"),"learn-count"),tag(node("small"),"learn-next"));
    const body=node("div",undefined,"lib-body");
    const actions=node("div",undefined,"lib-actions");
    actions.append(btn(t("设置定时学习","Schedule learning"),()=>changeLearning("configure"),"","learn-config"),
      btn(t("立即学习","Learn now"),()=>changeLearning("scan"),"primary","learn-scan"),
      btn(t("清除标记并暂停","Clear labels and pause"),()=>changeLearning("clear"),"text-button","learn-clear"));
    const info=tag(node("p",undefined,"muted"),"learn-info");info.setAttribute("role","status");
    body.append(node("p",t("从已注册节点的留存事件中学习 3 至 5 步动作。至少三个匿名来源出现相同顺序，再由更晚的第四个来源独立复现。无需框架标记。","Learn 3–5 ordered actions from registered nodes. Three anonymous sources must repeat a sequence, then a fourth must reproduce it later. No framework marker is required.")),
      tag(node("div",undefined,"lib-metrics"),"learn-metrics"),actions,info,tag(node("div",undefined,"learn-list"),"learn-list"),
      node("small",t("只标记复核线索。共享出口、授权脚本或人工操作可能产生相同轨迹。点击节点可查看对应会话。","For review only. Shared egress, authorized scripts or people can produce similar patterns. Select a node to inspect its session.")));
    const intro=body.firstChild;intro.className="lib-explain";
    body.prepend(actions,info);body.append(intro);
    if(typeof renderValidation==="function")renderValidation(body,t,()=>view.learning.version);
    box.append(title,body);return box;
  }
  function learningLine(){
    const box=$("auto-learning"),l=view?.learning;
    if(!box||!l)return;
    const ps=l.study.patterns||[],status=$("auto-learn-status");
    status.textContent=l.busy?t("学习中","Learning"):l.config.enabled?t("定时学习","Scheduled"):t("手动学习","Manual");
    status.classList.toggle("good",l.config.enabled);
    $("auto-learn-count").textContent=ps.length+t(" 条已学习行为链",ps.length===1?" learned sequence":" learned sequences")+" · "+l.matches+t(" 次留存命中",l.matches===1?" retained match":" retained matches");
    $("auto-learn-next").textContent=l.next?t("下次 ","Next ")+fmtTime(l.next):"";
    cooldown("learn-scan",l.busy,l.last,t("立即学习","Learn now"),t("学习中","Learning"));
    $("auto-learn-config").disabled=saving;
    $("auto-learn-clear").disabled=saving||!l.last&&!l.config.enabled;
    const stamp=[l.version,l.matches].join("-");
    if(box.dataset.study===stamp)return;
    box.dataset.study=stamp;
    $("auto-learn-metrics").replaceChildren(...[[l.nodes,"节点","Nodes"],[l.protocols,"协议","Protocols"],[l.sessions,"会话","Sessions"],[l.events,"事件","Events"]].map(([value,zh,en])=>{
      const cell=node("div");cell.append(node("strong",String(value)),node("small",t(zh,en)));return cell;
    }));
    const info=[l.config.ai?t("已启用本机 AI 复核","Local AI screening on"):t("本地序列学习","Local sequence mining")];
    if(l.last)info.push(t("上次运行 ","Last run ")+fmtTime(l.last));
    info.push(t("候选链 ","Candidates ")+l.study.candidates,t("AI 暂缓 ","AI held ")+l.study.held);
    if(l.study.limited)info.push(t("已达采样或结果上限","Sample or result limit reached"));
    if(l.outcome==="model_unavailable"||l.outcome==="failed")info.unshift(t("学习未完成，保留上次结果","Learning failed. Previous results retained"));
    $("auto-learn-info").textContent=info.join(" · ");
    const list=$("auto-learn-list");list.replaceChildren();$("auto-pattern-filter")?.remove();
    for(const p of ps)list.append(patternCard(p,(l.examples||[]).find(e=>e.pattern===p.id)?.points));
    if(ps.length)facets(list.parentNode,list,"pattern-filter",[["","全部","All"],["nodes","跨节点","Nodes"],["protocols","跨协议","Protocols"],["timing","重复节奏","Timing"]],t("搜索动作、协议或节点","Find action, protocol or node"));
    if(!ps.length)list.append(node("p",l.last?t("暂无通过验证的行为链。先核对节点上报和样本覆盖。","No validated sequences. Check reporting and sample coverage."):t("尚无学习结果。可运行一次或开启定时学习。","No results yet. Run once or set a schedule."),"learn-empty"));
  }
  function changeLearning(action){
    if(!view?.learning||saving)return;
    const current=view.learning,page=epoch,config={...current.config};
    const title={scan:t("学习历史会话","Learn from history"),configure:t("设置行为学习","Configure learning"),clear:t("清除行为学习结果","Clear learning results")}[action];
    const panel=node("dialog",undefined,"auto-confirm lib-dialog");
    panel.setAttribute("aria-label",title);panel.append(node("h2",title));
    if(action==="configure"){
      const interval=field("learn-minutes",[5,15,60,360,1440].map(m=>[String(m),m+t(" 分钟"," minutes")]),String(config.minutes));
      interval.onchange=()=>{config.minutes=Number(interval.value);};
      const ai=check(t("用本机 AI 复核候选行为链","Screen patterns with local AI"),"learn-ai",config.ai,v=>{config.ai=v;});
      if(!view.model_configured&&!config.ai)ai.querySelector("input").disabled=true;
      panel.append(check(t("启用定时学习","Enable scheduled learning"),"learn-enable",config.enabled,v=>{config.enabled=v;}),label(t("学习间隔","Interval"),interval),ai);
      if(!view.model_configured)panel.append(node("small",t("未配置本机模型，仍可使用本地序列学习。","Local model unconfigured. Sequence mining is available.")));
    }
    panel.append(node("p",action==="clear"?t("暂停定时学习并移除派生标记与样本关联，保留原始事件。","Pause learning and remove derived labels and links. Original events are preserved."):
      t("最多分析全站最近 10 万条有来源证据的事件，排除白名单与已撤销节点。每次重新计算并替换标记。AI 仅接收汇总动作和数量。","Recompute labels from up to 100,000 recent site events with source evidence. Allowlisted sources and revoked nodes are excluded. AI sees only aggregate steps and counts.")));
    const submit=btn(t("确认","Confirm"),async()=>{
      if(saving||!active()||page!==epoch)return;
      saving=true;submit.disabled=true;submit.setAttribute("aria-busy","true");
      if(action==="scan"){submit.textContent=t("正在学习…","Learning…");panel.querySelector(".text-button").disabled=true;}
      try{
        const body={expected:current.version,confirm:true,action};
        if(action==="configure")body.config=config;
        await json("/api/v1/automation/learning",{method:"POST",body:JSON.stringify(body)});
        if(page!==epoch||!active())return;
        panel.close();notice();await refresh();
      }catch(e){if(page===epoch&&active()){panel.close();notice(e.message,true);}}
      finally{if(page===epoch){saving=false;learningLine();libraryLine();}}
    },"primary","learn-confirm");
    panel.append(submit,btn(t("取消","Cancel"),()=>{if(!saving)panel.close();},"text-button"));
    panel.oncancel=e=>{if(saving)e.preventDefault();};panel.onclose=()=>panel.remove();
    root.append(panel);panel.showModal();
  }
  function runs(){
    const box=$("auto-list");if(!box)return;
    const rows=view.runs;
    quality();
    const signature=slot+"|"+rows.map(r=>r.sequence+":"+(view.stats.feedback[r.sequence]?.outcome||"")).join(",");
    if(box.dataset.ids===signature)return;
    const opened=new Set([...box.querySelectorAll("details[open]")].map(d=>d.dataset.seq));
    box.dataset.ids=signature;box.replaceChildren();
    $("auto-size").textContent=rows.length+" / 30";
    if(!rows.length){
      const empty=node("div",undefined,"auto-empty");
      const steps=node("div",undefined,"auto-steps");
      for(const [k,zh,en] of [["01","接收事件","Observe"],["02","核对信号","Match"],["03","只读复核","Review"]]){
        const stage=node("div");stage.append(node("small",k),node("strong",t(zh,en)));steps.append(stage);
      }
      empty.append(steps,node("h3",t("暂无任务记录","No reviews yet")),
        node("p",t("保存并启用后，控制中心每 5 秒检查一次新事件。关闭页面后仍会运行。","After enabling, the hub checks for new events every five seconds, even when this page is closed.")));
      box.append(empty);
    }
    for(const r of rows){
      const detail=node("details",undefined,"auto-run");
      detail.dataset.seq=String(r.sequence);
      detail.open=opened.has(String(r.sequence))||!opened.size&&r===rows[0];
      const summary=node("summary");
      summary.append(node("span","#"+r.sequence,"mono"),node("strong",t(...triggers[r.trigger])),node("small",fmtTime(r.created)));
      const actions=node("div",undefined,"auto-buttons");
      actions.append(node("small","v"+r.version+" · "+describe(r.scope)+" · "+r.result.protocol.toUpperCase()),
        btn(t("查看会话","Open session"),async()=>{
          await openTab("sessions");
          if(state.tab!=="sessions"||!state.token)return;
          try{await loadDetail(r.result.session,false,false);}
          catch(e){notify(e.message,true);}
        },"text-button"));
      detail.append(summary,reviewBody(r.result,r),node("small",t("触发事件 ","Event ")+r.event,"mono"),actions,feedback(r));box.append(detail);
    }
  }
  function build(){
    if(!active()||!view)return;
    const expanded=[...root.querySelectorAll(".auto-library[open]")].map(d=>d.id);
    root.replaceChildren();
    const banner=node("div",undefined,"auto-bar");
    const selector=field("slot",Array.from({length:8},(_,i)=>{
      const entry=(view.rules||[]).find(x=>x.slot===i+1);
      return [i+1,"#"+(i+1)+" · "+(entry?(entry.config.enabled?"● ":"○ ")+taskLabel(entry.config.task||"auto"):t("新规则","New rule"))];
    }),String(slot));
    selector.onchange=async()=>{
      if(saving||dirty&&!confirm(t("放弃未保存的编辑？","Discard unsaved edits?"))){selector.value=String(slot);return;}
      const previous=slot;slot=+selector.value;selector.disabled=true;
      root.inert=true;saving=true;
      try{await refresh(true);}
      finally{
        root.inert=false;saving=false;
        if(selector.isConnected){slot=previous;selector.value=String(slot);selector.disabled=false;}
        if(active())stateLine();
      }
    };
    banner.append(label(t("规则","Rule"),selector));
    banner.append(tag(node("div"),"state"));
    if(operatorTabAllowed("scenarios"))banner.append(btn(t("查看场景分配","View assignments"),()=>openTab("scenarios"),"text-button"));
    const right=node("section",undefined,"panel auto-log");
    const top=node("div",undefined,"section-heading");
    top.append(node("h2",t("最近任务","Recent reviews")),tag(node("small"),"size"));
    right.append(top,tag(node("div"),"list"));
    const group=node("div",undefined,"auto-layout");group.append(edit(),right);
    const msg=tag(node("p",undefined,"notice"),"notice");msg.hidden=true;msg.setAttribute("role","status");
    const pending=tag(node("section",undefined,"panel"),"pending");
    pending.hidden=true;
    root.append(banner,msg,pending);
    const modules=node("div",undefined,"review-modules");
    if(view.library)modules.append(ruleLibrary());
    if(view.learning)modules.append(learningPanel());
    if(modules.childElementCount)root.append(modules);
    root.append(tag(node("details",undefined,"panel"),"quality"),group);
    stateLine();runs();
    for(const id of expanded)if($(id))$(id).open=true;
  }
  async function refresh(rebuild=false){
    if(!active())return;
    const request=++seq,page=epoch;
    try{
      const [status,deployments]=await Promise.all([json("/api/v1/automation?slot="+slot),(rebuild||!view)&&operatorTabAllowed("scenarios")?json("/api/v1/scenario-deployments"):null]);
      if(!active()||request!==seq||page!==epoch)return;
      if(deployments)scopes=(deployments.items||[]).filter(a=>a.applied&&a.state==="active"&&!a.registration_revoked).map(a=>({scenario:a.scenario_id,node:a.node_id,version:a.version,revision:a.desired_revision,generation:a.registration_version}));
      const first=!view;
      view=status;
      if(first||rebuild||!dirty&&base!==view.rule.version){snapshot();build();}
      else{stateLine();runs();}
    }catch(e){
      if(!active()||page!==epoch||request!==seq)return;
      if(view)notice(t("刷新失败，保留上次状态。","Refresh failed. Showing the last result.")+" "+e.message,true);
      else root.replaceChildren(node("p",e.message,"notice error"));
    }
  }
  async function open(){
    const requested=requestedSlot;
    requestedSlot=undefined;
    leave();if(!active())return;
    if(requested)slot=requested;
    root.append(node("p",t("正在载入规则…","Loading rule…"),"muted"));
    interval=setInterval(()=>{if(active()&&!document.hidden&&!saving&&!root.querySelector("dialog[open]"))refresh();},5000);
    await refresh(true);
  }
  async function openSlot(id){
    if(!state.token||state.tab!=="overview"||!siteAdministrator()||!operatorTabAllowed("automation"))return;
    requestedSlot=Number.isInteger(id)&&id>=1&&id<=8?id:1;
    try{await openTab("automation");}finally{requestedSlot=undefined;}
  }
  $("scenario-review-link").onclick=()=>openTab("automation");
  window.addEventListener("sahara:language",()=>{if(active()&&view)build();if(state.tab==="sessions")sessionHits(selectedHits);});
  return {open,openSlot,leave,manual,refresh,sessionHits};
})();
