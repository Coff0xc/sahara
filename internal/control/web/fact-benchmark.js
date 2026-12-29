"use strict";

// Only replay parameters are sent to the local synthetic evaluator.
// Keep the response bytes intact for download and bind a selected review to
// its original input, even after the controls have been edited.
const factBenchmark=(()=>{
  const root=$("trial-fact-benchmark");
  const R4="synthetic-alert-review-v2",R5="synthetic-alert-review-v3",R6="synthetic-alert-review-v4",R7="synthetic-alert-review-v6",R8="synthetic-alert-review-v9";
  const R9="synthetic-alert-review-v10";
  const versions=[R4,R5,R6,R7,R8,R9];
  const generationOf=r=>versions.indexOf(r.version)+4;
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const names={
    baseline:["基线","Baseline"], previous:["旧版 R3","Previous R3"], review:["历史 R4","Historical R4"],
    r4:["严格 R4","Strict R4"],r5:["同流 R5","Same-stream R5"],r6:["同流 R6","Same-stream R6"],
    r7:["同流 R7","Same-stream R7"],r8:["同流 R8","Same-stream R8"],
    r9_raw:["R9 · 无补证","R9 · Original evidence"],r9_collect:["R9 · 独立合成补证","R9 · Synthetic collection"],
    r8_raw:["R8 · 无补证","R8 · Original evidence"],r8_collect:["R8 · 独立合成补证","R8 · Synthetic collection"],
    r7_raw:["R7 · 无补证","R7 · Original evidence"],r7_collect:["R7 · 独立合成补证","R7 · Synthetic collection"],
    r6_raw:["R6 · 无补证","R6 · Original evidence"],r6_collect:["R6 · 独立合成补证","R6 · Synthetic collection"],
    raw:["R5 · 无补证","R5 · Original evidence"],collect:["R5 · 独立合成补证","R5 · Synthetic collection"],legacy:["R4 · 历史回放","R4 · Historical replay"],
    original:["原始集","Original"], holdout:["R4 留出集","Holdout (R4)"], unseen:["R5 未见集","Unseen (R5)"],blind:["R6 盲测集","Blind (R6)"],audit:["R7 审计集","Audit (R7)"],
    field:["合成观测集","Field (synthetic)"],steady_network:["常规测量","Steady measurements"],common_drift:["共同漂移","Shared drift"],
    family_stall:["采集组停滞","Collection group stall"],reader_stall:["单源停滞","Single-source stall"],
    normal:["正常","Normal"], anomaly:["异常","Anomaly"], unknown:["未判定","Unknown"],
    gained:["转为正确","Gained"], lost:["不再正确","Lost"],
    both_correct:["均正确","Both correct"], both_wrong:["均错误","Both wrong"], both_unknown:["均未判定","Both unknown"],
    wrong_to_unknown:["错误转未判定","Wrong to unknown"], unknown_to_wrong:["未判定转错误","Unknown to wrong"],
    normal_control:["正常对照","Normal control"], anomaly_control:["异常对照","Anomaly control"],
    repeat_origin:["重复来源","Repeated source"], late_counter:["反证延迟","Late counterevidence"],
    missing_counter:["反证缺失","Missing counterevidence"], reordered_counter:["反证乱序","Reordered counterevidence"],
    false_consensus:["错误共识","False consensus"], unresolved_conflict:["未解冲突","Unresolved conflict"],
    delayed_confirmation:["佐证延迟","Delayed confirmation"], missing_confirmation:["佐证缺失","Missing confirmation"],
    noisy_counter:["反证噪声","Noisy counterevidence"], correlated_error:["关联错误","Correlated error"],
    handoff_read:["交接后只读核对","Read-only handoff review"], handoff_denied:["交接后已拒绝写入","Write denied after handoff"],
    independent_mix:["不同可靠度来源","Mixed source reliability"], reduced_quality:["观测质量下滑","Reduced observation quality"],
    common_noise:["共同噪声","Shared noise"], standard_delivery:["常规传递","Standard delivery"], disrupted_delivery:["传递受阻","Disrupted delivery"],
    separate_readings:["独立观测","Independent readings"], coupled_readings:["相关观测","Correlated readings"],
    common_record:["共享上游记录","Shared upstream record"], independent_dissent:["独立异议","Independent dissent"],
    sparse_readings:["稀疏观测","Sparse readings"], stream_delivery:["连续传递","Stream delivery"], batch_delivery:["积压后分批传递","Batched after delay"],
    steady_readings:["稳定观测","Steady readings"],faint_readings:["弱信号","Faint readings"],positive_drift:["正向偏差","Positive drift"],
    negative_drift:["负向偏差","Negative drift"],group_noise:["分组噪声","Group noise"],steady_transport:["常规传递","Steady transport"],
    partial_capture:["部分漏收","Partial capture"],late_arrival:["迟到传递","Late arrival"],repeated_forwarding:["重复转发","Repeated forwarding"],
    routine_sampling:["常规采样","Routine sampling"],upstream_shift:["上游偏移","Upstream shift"],ambient_shift:["共同环境偏移","Shared ambient shift"],
    coupled_shift:["叠加偏移","Coupled shift"],mixed_transport:["混合传递","Mixed transport"],
    fixed:["核心模板","Core template"], missing:["漏收","Missing receipt"], delayed:["延后与乱序","Delayed and reordered"], noise:["额外错误来源","Additional erroneous source"],
    triage:["初判","Triage"], correlation:["关联","Correlation"], supervisor:["汇总","Supervisor"], reviewer:["复核员","Reviewer"],
    adopt:["采纳","Adopt"], hold:["暂缓","Hold"], duplicate:["重复投递","Duplicate"], same_origin:["来源重复","Same origin"],
    confirm:["确认","Confirm"], reuse:["沿用","Reuse"], withdraw:["撤回","Withdraw"], correct:["改判","Reconsider"],
    dissent:["有异议","Dissent"], freeze:["平票保留","Hold on tie"], isolate:["隔离","Isolate"], monitor:["仅观察，不重新发布","Monitor without republishing"],
    share:["发布派生事实","Share derived fact"],
    fact:["事实","Fact"], conclusion:["结论","Conclusion"], support:["佐证","Support"], counter:["反证","Counter"],
    sensor:["探针","Sensor"], archive:["归档","Archive"], relay:["转发","Relay"], http:["HTTP","HTTP"], ssh:["SSH","SSH"], mcp:["MCP","MCP"],
    entry_hint:["入口初判","Entry assessment"], case_rule:["案件规则","Case rule"], receipt:["独立业务回执","Independent receipt"],
    access_log:["访问日志","Access log"],policy_log:["策略日志","Policy log"],app_journal:["应用日志","Application log"],client_receipt:["客户端回执","Client receipt"],
    suspend:["暂缓判定","Suspend decision"],resume:["恢复显示","Resume display"],disabled:["未启用","Disabled"],single:["单一来源","Single source"],split:["存在分歧","Split evidence"],corroborate:["追加佐证","Corroboration"],
    pending:["等待下一来源","Wait for another source"],settle:["封窗判定","Decide at close"],settled:["封窗判定的案例","Cases decided at close"],
    quarantine:["核验不足，暂缓","Withhold pending validation"],quarantined:["终局因核验未判","Withheld at final validation"],
    local:["仅限本例","Case only"],limited:["仅限本例的判定","Case-only decisions"],trusted:["有历史高一致来源的案例","Cases with high historical agreement"],
    low:["有低一致来源的案例","Cases with low agreement"],linked:["有疑似关联的案例","Cases with possible links"],withheld:["阻止共享的案例","Cases with sharing blocked"],
    warning:["有单项存疑来源对的案例","Cases with a single-test warning"],
    ranked:["有互为最强候选来源对的案例","Cases with mutual top-ranked pairs"],
    accepted:["已接纳","Accepted"],invalid:["无效","Invalid"],stale:["已过期","Stale"],
    unavailable:["无可用补证","No usable additions"],corroborated:["补证支持","Corroborated"],contradicted:["补证反对","Contradicted"],mixed:["补证意见冲突","Conflicting additions"],
    independent:["原始平票，新增来源一致","Original tie, additions agree"],
    added:["有补证的案例","Cases with additions"],rejected:["有拒收记录的案例","Cases with rejected records"],conflict_unknown:["证据冲突未判定的案例","Cases left unknown after conflict"],
    new_wrong:["相对同流 R4 新增错误","New errors vs same-stream R4"],original_wrong:["相对原始 R4 新增错误","New errors vs original R4"],tie_unknown:["终局平票未判定","Final ties left unknown"],
    r5_wrong:["相对同流 R5 新增错误","New errors vs same-stream R5"],r6_wrong:["相对同流 R6 新增错误","New errors vs same-stream R6"],
    r7_wrong:["相对同流 R7 新增错误","New errors vs same-stream R7"],
    r8_wrong:["相对同流 R8 新增错误","New errors vs same-stream R8"],
    quorum:["无转人工对照","No-referral comparator"],refer:["转人工复核","Refer for review"],
    flagged:["有即时警示的案例","Cases with current flags"],flagged_wrong:["警示对双方同错","Flagged pair both wrong"],
    referred:["终局转人工","Final referral"],referred_wrong:["转人工 · 原多数错","Referred · wrong majority"],
    referred_correct:["转人工 · 原多数对","Referred · correct majority"],missed:["异常未识别（含未判）","Missed anomaly including unknowns"],
    premature:["有过早结论","Premature decision"],
    propagated:["发生错误传播","Error propagated"], reused:["反证后再引用","Reuse after conflict"],
    held_tie:["R4 终局平票保留","R4 held on a final tie"]
  };
  function label(key){
    if(String(key).startsWith("cohort.")){
      const [,arm,k]=key.split(".");
      return anchorLabel(arm)+" · "+t(...cohortTitles[k]);
    }
    if(key==="review"||key==="corrected"){
      const name="R"+generationOf(result.report);
      if(key==="corrected")return name+t(" 曾错后纠正"," corrected an error");
      return (result.report.version===R9?t("候选 ","Candidate "):t("历史 ","Historical "))+name;
    }
    return names[key]?t(...names[key]):String(key).replace(/^source-/u,t("来源 ","Source ")).replace(/^family-/u,t("来源组 ","Source group "));
  }
  const modes={r9_raw:R9,r9_collect:R9,r8_raw:R8,r8_collect:R8,r7_raw:R7,r7_collect:R7,r6_raw:R6,r6_collect:R6,raw:R5,collect:R5,legacy:R4};
  const replayMode=r=>r.version===R4?"legacy":(generationOf(r)>=6?"r"+generationOf(r)+"_":"")+(r.collect?"collect":"raw");
  const armsFor=r=>[...["baseline","previous","r4","r5","r6","r7","r8"].slice(0,generationOf(r)-2),"review"];
  const shortName=(r,arm)=>({baseline:label("baseline"),previous:"R3",review:"R"+generationOf(r)})[arm]||arm.toUpperCase();
  const auditOf=(c,arm)=>arm==="review"?c.reliability:c[arm+"_reliability"];
  function referenceTitle(b){
    if(["synthetic-alert-review-v5","synthetic-alert-review-v7","synthetic-alert-review-v8"].includes(b.version)){
      const historical=b.version==="synthetic-alert-review-v5"?"R7":"R8";
      const archive=b.version==="synthetic-alert-review-v8"?t(" 第二版归档"," second archive"):t(" 初版归档"," initial archive");
      return [label(b.suite||"original"),historical+archive,
        b.collect?t("独立合成补证","Synthetic collection"):t("无补证","Original evidence"),b.arm==="review"?historical:shortName(b,b.arm)].join(" · ");
    }
    const supported=versions.includes(b.version);
    const mode=supported?label(replayMode(b)):t("R3 · 历史回放","R3 · Historical replay");
    const arm=["r4","r5","r6","r7","r8","quorum"].includes(b.arm)?label(b.arm):b.arm==="review"&&!supported?"R3":shortName(b,b.arm);
    const title=[label(b.suite||"original"),mode,arm].join(" · ");
    return disposition(b)?.referred?title+t(" · 已转人工，计未判定"," · referred, scored as unknown"):title;
  }
  // A trace only records publications. A suspension or a restoration need
  // not publish a step, so derive disposition only from a matching replay.
  function disposition(b){
    const r=result?.report;
    if(!r||!b||b.report_sha256!==result.report_sha256||r.version!==b.version||r.suite!==b.suite||
      b.seed!==r.seed||b.pairs!==r.pairs||b.collect!==r.collect)return null;
    const c=r.cases.find(item=>item.id===b.case_id),a=c?.[b.arm];
    if(!a?.timeline)return null;
    const reliability=auditOf(c,b.arm);
    const referred=b.arm==="review"&&!!c.joint?.referred;
    const quarantined=!referred&&!!reliability?.quarantined;
    const suspended=!quarantined&&!referred&&a.verdict==="unknown"&&a.timeline.some(f=>f.action==="suspend");
    return {value:a.verdict,truth:c.truth,suspended,referred,quarantined,limited:!referred&&!!reliability?.limited,held:!!a.timeline.at(-1)?.held_tie,
      corrected:!!a.metrics.corrected,everWrong:!!a.metrics.previously_wrong};
  }
  const pairTypes=["gained","lost","both_correct","both_wrong","both_unknown","wrong_to_unknown","unknown_to_wrong"];
  const defaults=()=>({inputs:{original:{seed:"42",pairs:"48"},holdout:{seed:"198211458",pairs:"200"},unseen:{seed:"2050051453",pairs:"200"},blind:{seed:"1563980032",pairs:"200"},audit:{seed:"404069623",pairs:"200"},field:{seed:"636013717",pairs:"200"}},
    field9:{seed:"",pairs:"200"},suite:"original",mode:"r9_raw",compare:"r8",view:"overview",scenario:"",variant:"",filter:"",selected:0});
  let settings=defaults(),result=null,raw="",generation=0,streams=null;
  const runInputs=(suite=settings.suite,mode=settings.mode)=>suite==="field"&&modes[mode]===R9?settings.field9:settings.inputs[suite];
  const el=(tag,id,text,cls)=>{
    const n=node(tag,text,cls);
    if(id)n.id="fb-"+id;
    return n;
  };
  function button(text,id,onClick,cls){
    const b=el("button",id,text,cls);
    b.type="button";b.onclick=onClick;
    return b;
  }
  function field(title,input){
    const container=node("label",title);container.append(input);return container;
  }
  function select(id,options,selected,change){
    const input=el("select",id);
    for(const [value,caption] of options)input.add(new Option(caption,value));
    input.value=String(selected);
    input.onchange=()=>change(input.value);
    return input;
  }
  function download(){
    const report=result.report,a=node("a");
    const source=report.version===R4?"":report.collect?"-collect":"-raw";
    a.download="sahara-"+report.version+"-"+report.suite+source+"-"+report.seed+"-"+report.pairs+".json";
    const url=URL.createObjectURL(new Blob([raw],{type:"application/json"}));
    a.href=url;a.click();setTimeout(()=>URL.revokeObjectURL(url),1000);
  }
  function clear(){
    generation++;
    root.replaceChildren();
    settings=defaults();result=null;raw="";streams=null;
  }
  function open(){
    const seq=++generation,token=state.token;
    const active=()=>seq===generation&&token===state.token&&state.tab==="ai-trials";
    const title=el("h2","title",t("蜜罐告警黑板评测","Honeypot alert board benchmark"));
    const scope=node("p",t("在本机回放合成告警，比较防御方研判质量。评测不连接外部系统，结果不能代表真实模型、真人研判或生产效果。","Compare defensive decisions on synthetic alerts replayed locally. No external systems are contacted. Results do not measure live models, human analysts or production outcomes."));
    const form=el("form","form",undefined,"fb-controls");
    function amount(id,title,max,min){
      const input=el("input",id);
      input.type="number";input.min=min;input.max=max;input.required=true;input.value=runInputs()[id];
      input.oninput=()=>{runInputs()[id]=input.value;};
      form.append(field(title,input));return input;
    }
    const method=el("p","method",undefined,"muted");
    const mode=select("mode",Object.keys(modes).map(k=>[k,label(k)]),settings.mode,value=>{
      settings.mode=value;restoreInputs();
    });
    function describe(){
      function unavailable(version,set){
        const required={original:4,holdout:4,unseen:5,blind:6,audit:7,field:8};
        return generationOf({version})<required[set];
      }
      for(const o of mode.options)o.disabled=unavailable(modes[o.value],suite.value);
      for(const o of suite.options)o.disabled=unavailable(modes[mode.value],o.value);
      method.textContent=mode.value==="legacy"?
        t("复现 R4 历史报告。历史判定可能在平票时保留，另列当前多数计分。","Reproduce an R4 report. A prior verdict may be held on a tie. Current-majority scoring is shown separately."):
        mode.value.endsWith("collect")?
        t("独立补证会生成额外合成观测，所有策略收到同一条扩充后的事件流。新增观测不属于原始材料。","Independent collection adds synthetic observations to the same stream for every policy. These observations are separate from the original material."):
        t("仅回放原始输入，所有同流策略都不接收补证。终局平票计未判定。","Replay the original input only. No policy receives additional observations. Final ties count as unknown.");
    }
    const suite=select("suite",Object.keys(settings.inputs).map(k=>[k,label(k)]),settings.suite,value=>{
      settings.suite=value;restoreInputs();
    });
    function restoreInputs(){
      seed.value=runInputs().seed;
      pairs.value=runInputs().pairs;
      describe();
    }
    describe();
    form.append(field(t("回放方式","Replay mode"),mode),field(t("合成案例集","Synthetic suite"),suite));
    const seed=amount("seed",t("随机种子","Seed"),2147483647,1);
    const pairs=amount("pairs",t("配对数（12 至 200）","Pairs (12–200)"),200,12);
    const submit=el("button","run",t("运行合成评测","Run synthetic benchmark"),"primary");
    submit.type="submit";
    const status=el("span","status");status.setAttribute("role","status");
    const output=el("div","output");
    form.append(submit,status);
    onTask(form,"submit",async event=>{
      event.preventDefault();
      if(!active()||submit.disabled||!form.reportValidity())return;
      const request={version:modes[mode.value],suite:suite.value,seed:+seed.value,pairs:+pairs.value};
      if(request.version!==R4)request.collect=mode.value.endsWith("collect");
      Object.assign(runInputs(),{seed:seed.value,pairs:pairs.value});
      submit.disabled=seed.disabled=pairs.disabled=suite.disabled=mode.disabled=true;
      status.textContent=t("正在回放…","Replaying…");status.className="";
      output.replaceChildren();raw="";result=null;
      try{
        const response=await api("/api/v1/ai-trials/fact-benchmark",{method:"POST",body:JSON.stringify(request)});
        const text=await response.text();
        if(!active())return;
        const data=JSON.parse(text),r=data.report;
        if(!validReport(data,request))
          throw new Error(t("评测响应不完整，无法对照。","Incomplete benchmark response."));
        result=data;raw=text;
        settings={...defaults(),suite:r.suite,mode:replayMode(r),compare:armsFor(r).at(-2),inputs:settings.inputs,field9:settings.field9};
        rememberStream(r,data.report_sha256);
        status.textContent=t("已完成 ","Completed ")+r.pairs+t(" 组"," pairs");
        render(output);
      }catch(error){
        if(!active())return;
        result=null;raw="";output.replaceChildren();status.className="error";
        status.textContent=error.status===422?t("请核对案例集、种子与配对数。","Check suite, seed and pair count."):error.message;
      }finally{if(active())submit.disabled=seed.disabled=pairs.disabled=suite.disabled=mode.disabled=false;}
    });
    root.replaceChildren(title,scope,form,method,output);
    if(result)render(output);
  }
  function validReport(data,request){
    const r=data.report;
    if(r?.version!==request.version||r.suite!==request.suite||r.seed!==request.seed||r.pairs!==request.pairs||
      !!r.collect!==!!request.collect||!Array.isArray(r.cases)||r.cases.length!==request.pairs||
      !/^[a-f0-9]{64}$/.test(data.report_sha256)||armsFor(r).some(arm=>r[arm]?.cases!==r.pairs))return false;
    const paired=[r.paired,r.paired_previous];
    if(r.version!==R4){
      if(r.collect!==request.collect||!Array.isArray(r.safety_failures)||!Array.isArray(r.improvement_failures)||r.reference?.cases!==r.pairs||!r.collection)return false;
      paired.push(r.paired_r4,r.paired_reference);
      if(generationOf(r)>=6){
        if(!Array.isArray(r.shared_failures)||!r.limits||r.cases.some(c=>!c.r5?.timeline))return false;
        paired.push(r.paired_r5);
      }
      if(generationOf(r)>=7){
        if(!Number.isInteger(r.reliability?.limited)||r.cases.some(c=>!c.r6?.timeline||!Array.isArray(c.reliability?.sources)))return false;
        paired.push(r.paired_r6);
      }
      if(generationOf(r)>=8){
        if(r.cases.some(c=>!c.r7?.timeline||!c.r7_reliability||!c.raw_metrics||!Array.isArray(c.reliability.warnings)||!Array.isArray(c.reliability.ranked)||
          c.reliability.sources.some(s=>!Number.isInteger(s.panel_agreed)||!Number.isInteger(s.panel_history)))||!r.calibration?.r7||
          ["warnings","warning_matches","warning_joint_wrong","ranked","ranked_matches","ranked_joint_wrong"].some(k=>!Number.isInteger(r.calibration.review?.[k]))||
          ["r7","r6","raw"].some(k=>!r.recovery?.[k]))return false;
        paired.push(r.paired_r7);
      }
      if(r.version===R9){
        if(r.r8?.cases!==r.pairs||!r.recovery?.r8||!r.calibration?.r8||r.cases.some(c=>!c.r8?.timeline||!c.r8_reliability))return false;
        if(!Array.isArray(r.feasibility?.blockers)||!r.joint||r.quorum?.metrics?.cases!==r.pairs||
          ["improvement_failures","safety_failures","shared_failures"].some(k=>!Array.isArray(r.quorum[k]))||
          r.cases.some(c=>!Array.isArray(c.joint?.flags)||!c.quorum?.timeline))return false;
        paired.push(r.paired_r8);
      }
    }else{
      if(!r.ties||r.ties.held!==r.ties.correct+r.ties.wrong||r.ties.held!==r.cases.filter(held).length||
        !Array.isArray(r.improvement_failures)||r.current_majority?.metrics?.cases!==r.pairs||
        !Array.isArray(r.current_majority.improvement_failures))return false;
      paired.push(r.current_majority.paired,r.current_majority.paired_previous);
    }
    return paired.every(p=>pairTypes.reduce((sum,k)=>sum+p?.[k],0)===r.pairs);
  }
  // Keep summaries from matching inputs only. Raw cohort membership is
  // reported per case and never requires joining event histories.
  function rememberStream(r,digest){
    if(generationOf(r)<6){streams=null;return;}
    const key=[r.version,r.suite,r.seed,r.pairs,r.collection.original_sha256,r.collection.reserve_sha256].join("/");
    if(streams?.key!==key)streams={key};
    streams[r.collect?"added":"original"]={digest,metrics:r.review,limits:r.limits,baseline:r.baseline.correct,
      safety:r.safety_failures.length,shared:r.shared_failures.length,improvement:r.improvement_failures.length};
  }
  function changes(id,title,from,to){
    const signed=k=>{const d=to[k]-from[k];return (d>0?"+":"")+d;};
    const line=el("div",id);
    line.append(node("strong",title),node("span",t(" · 正确 "," · correct ")+signed("correct")),
      node("span",t(" · 错误 "," · wrong ")+signed("wrong"),to.wrong>from.wrong?"fb-increase":""),
      node("span",t(" · 未判定 "," · unknown ")+signed("abstained")));
    return line;
  }
  function renderStreams(r){
    const box=el("div","streams");
    const name=shortName(r,"review");
    box.append(node("strong",name+t(" 原流与补证对照"," with and without additional evidence")));
    for(const [source,mode] of [["original",replayMode({...r,collect:false})],["added",replayMode({...r,collect:true})]]){
      const record=streams[source],panel=el("div","stream-"+source);
      panel.append(node("strong",label(mode)));
      if(record){
        const m=record.metrics;
        panel.append(node("div",t("正确 ","Correct ")+m.correct+" / "+r.pairs+t(" · 错误 "," · wrong ")+m.wrong+
          t(" · 未判定 "," · unknown ")+m.abstained),
          node("div",t("严格多数正确数上限 ","Strict-majority correct ceiling ")+record.limits.correct+
            t(" · 同流基线正确 "," · baseline correct ")+record.baseline),
          node("div",t("未通过项数 · 严格验收 ","Failed checks · strict ")+record.safety+
            t(" · 额外同流 "," · additional same-stream ")+record.shared+t(" · R3 综合 "," · R3 ")+record.improvement));
        const proof=node("details");
        proof.append(node("summary",t("报告摘要","Report digest")),node("code",record.digest));panel.append(proof);
      }else panel.append(node("div",t("尚未在相同输入上运行。","No run on matching inputs yet.")));
      if(mode!==replayMode(r)){
        panel.append(button(t("运行此模式","Run this mode"),"other-mode",()=>{
          Object.assign(runInputs(r.suite,mode),{seed:String(r.seed),pairs:String(r.pairs)});
          $("fb-mode").value=mode;$("fb-suite").value=r.suite;
          $("fb-mode").onchange();$("fb-suite").onchange();
          $("fb-form").requestSubmit();
        }));
      }
      box.append(panel);
    }
    if(streams.original&&streams.added)box.append(changes("stream-delta",name+t(" 开启补证后的变化"," change after collection"),streams.original.metrics,streams.added.metrics));
    for(const arm of armsFor(r).slice(3,-1).reverse()){
      box.append(changes(arm+"-delta",name+t(" 相对"," vs ")+label(arm),r[arm],r.review));
    }
    box.append(
      node("small",t("两次运行改变的是证据数量和来源。评估策略差异请看下方同流结果。","The two runs differ in available observations. Compare policies on the same stream below.")));
    return box;
  }
  function render(output){
    const r=result.report;
    const header=el("div",null,undefined,"fb-result-header");
    const meta=node("div");
    meta.append(el("strong","identity",label(r.suite)+" · "+label(replayMode(r))+" · "+t("种子 ","Seed ")+r.seed+" · "+r.pairs+t(" 组配对"," pairs")+" · "+r.version),
      node("code","SHA-256 "+result.report_sha256));
    header.append(meta,button(t("下载评测 JSON","Download benchmark JSON"),"download",download));
    const note=node("p",r.suite==="original"?
      t("前 14 组为核心模板，其余为相关变体，不能视为独立样本。","Cases after the first 14 are related variants of the core templates. They do not count as independent samples."):
      r.suite==="field"?t("合成观测不含生产数据。新旧版本分别保存本页的输入，请以报告所列种子和配对数为准。重复回放不增加独立样本。","These observations are synthetic. This page remembers each version’s inputs separately. Check the seed and pair count on the report. Replays do not create independent samples."):
      t("该批案例已用于早期版本评测，不能当作独立新样本。","These cases were used in earlier evaluations. They do not qualify as new samples."),"muted");
    const rules=node("details");
    rules.append(node("summary",t("研判规则","How the rules work")),
      node("p",t("基线沿用首判。R3 遇新独立反证撤回当前判定，重提需两份新来源支持且累计票数领先。","Baseline keeps its first decision. R3 withdraws a contested decision on new independent counterevidence. Reinstatement needs two new supporting sources and an overall majority.")),
      node("p",t("R4 首判或改判需至少两个独立来源且票数过半。只有另一独立来源佐证且无异议才共享派生事实，出现异议立即撤回派生并停止传播。","R4 needs a majority from at least two independent sources to decide or change a verdict. Sharing a derived fact requires an additional independent source and no dissent. Dissent retracts that fact and stops its propagation.")),
      node("p",r.version!==R4?
        t("原始 R4 只见原始证据，同流各策略接收完全相同的事件。严格计分下，终局平票计未判定。","Original R4 sees only the initial evidence. Same-stream policies receive identical events. Strict scoring counts a final tie as unknown."):
        t("历史 R4 平票只保留已有历史判定，不产生新结论。","Historical R4 retains a prior verdict on a tie, if any, without issuing a new one.")));
    if(r.collect)rules.append(node("p",t("R5 先看已收来源的严格多数。接纳补证后，补证来源内部也须过半支持同一判断。条件不足时暂缓，重新一致时可恢复显示，未重新发表。","R5 first checks the overall majority among sources received so far. Once additions arrive, a majority of admitted additional sources must agree. The decision is suspended when a required majority is lost. Agreement can restore the display without a new publication.")));
    if(generationOf(r)>=6)rules.append(node("p",t("R6 对去重后的独立来源等权计票，原流和补证一同计算。总体平票时始终未判定。有异议且仅领先一票时，新结论等待下一来源或封窗。封窗不增加投票。","R6 weights distinct sources equally across initial and added observations. An overall tie is always unknown. A disputed one-vote lead delays a new decision until another source arrives or the window closes. Closing adds no votes.")));
    if(generationOf(r)>=7)rules.append(node("p",t("R7 先要求至少两份独立来源支持且总体严格过半，再核对来源组和权重。历史质检有异议时，只有至少两组历史高一致的独立反方才能使核验不足的多数判定暂缓。否则保留本例判定，禁止共享。","R7 first requires at least two independent sources and a strict majority. It then checks source groups and weights. A failed quality check can suspend that majority only with at least two independent opposing groups with high historical agreement. Otherwise the decision is confined to this case and cannot be shared.")));
    if(generationOf(r)>=8)rules.append(
      node("p",t("R8 平票始终未判定。通过核验的独立双源可支持立即首判或改判。若新判断只适用于本例，先等待更多证据或封窗复核。封窗不增加选票。共享须全体一致、无关联或待核来源对、无低一致来源，且三名可信见证中包含补证。","R8 counts a tie as unknown. Two verified independent sources can support an immediate first decision or reversal. A new case-only verdict waits for more evidence or review at close. Closing adds no votes. Sharing requires unanimity, no links, warnings or low-agreement sources, and three trusted witnesses including an added observation.")),
      node("p",t("来源对均接受同伴多数和独立分组两项检验。只有一项显著时，记录为待核，禁止共享，不强制合并来源。两项都显著时按关联处理，这只表示历史上有共同分歧，无法证明因果关系。","Pairs are tested against the peer majority and separate reference groups. A single significant test flags the pair and blocks sharing without merging the sources. Significance in both tests establishes a link for this evaluation. It indicates shared disagreement in past cases, without proving causation.")));
    if(generationOf(r)>=8)rules.append(node("p",t("互为最强候选的来源对只用于限制共享。排名不改变选票，也不构成关联的显著性检验。","Mutual top ranks only restrict sharing. They leave votes unchanged and do not count as a significance test for a link.")));
    if(r.version===R9)rules.append(
      node("p",t("R9 的即时警示针对同方向的来源对。排除该对后，须至少两个独立来源反向且严格领先，同时全体反向占多数或存在强反证。警示只说明有分歧。","R9 checks pairs reporting the same signal. After excluding the pair, at least two independent sources must form a contrary majority. The opposite side must also hold an overall majority or have strong counterevidence. A flag indicates disagreement.")),
      node("p",t("转人工须有两组独立可信反证。分别剔除最强反向组后，同伴历史和分组历史的反向净支持仍须各自严格占优。转人工计未判定，没有模拟人工结论。只有全体一致、无风险、具备可信直接支持和至少两份独立可信补证时才允许共享。","Referral requires two independent trusted opposing groups. In both peer and panel histories, opposing net support must still lead after removing the strongest opposing group. Referrals count as unknown. No human verdict is simulated. Sharing requires unanimity, no risk flags, trusted direct support and at least two independent trusted additions.")));
    const nav=el("div",null,undefined,"fb-nav");
    const content=el("div","content");
    const overview=button(t("指标对照","Metrics"),"overview",()=>switchTo("overview"));
    const cases=button(t("逐案时间线","Case timelines"),"cases",()=>switchTo("cases"));
    const refs=armsFor(r).slice(0,-1).reverse();
    if(r.version===R9)refs.push("quorum");
    const compare=select("compare",refs.map(k=>[k,label(k)]),settings.compare,value=>{
      settings.compare=value;
      if([...pairTypes,"premature","propagated","reused"].includes(settings.filter))settings.filter="";
      switchTo(settings.view);
    });
    const candidate=shortName(r,"review");
    nav.append(overview,cases,field(t(candidate+" 对照策略","Compare "+candidate+" with"),compare));
    function switchTo(view){
      settings.view=view;
      if(r.version===R9){
        const option=compare.querySelector('option[value="quorum"]');
        option.hidden=option.disabled=view==="overview";
        if(view==="overview"&&settings.compare==="quorum"){
          settings.compare=compare.value="r8";
          if([...pairTypes,"premature","propagated","reused"].includes(settings.filter))settings.filter="";
        }
      }
      overview.setAttribute("aria-pressed",String(view==="overview"));
      cases.setAttribute("aria-pressed",String(view==="cases"));
      content.replaceChildren();
      if(view==="overview")renderMetrics(content,r,key=>{
        if(key.startsWith("cohort.")){
          const arm=key.split(".")[1];
          if(arm!=="raw")settings.compare=compare.value=arm;
        }
        if(key==="quorum"||key.startsWith("referred"))settings.compare=compare.value="quorum";
        settings.filter=key==="quorum"?"":key;settings.scenario=settings.variant="";settings.selected=0;
        switchTo("cases");$("fb-filter").focus();
      });
      else renderCases(content,r);
    }
    output.replaceChildren(header,note,rules,nav,content);
    switchTo(settings.view);
  }
  const held=c=>!!c.review.timeline.at(-1)?.held_tie;
  function finalTie(arm){
    const f=arm.timeline.at(-1);
    return f.normal===f.anomaly;
  }
  function newWrong(c,prior){
    return (prior===c.truth||prior==="unknown")&&c.review.verdict!==c.truth&&c.review.verdict!=="unknown";
  }
  function checkList(id,failures,strict=false,prefix=""){
    const shared=id==="shared";
    const checks={
      accuracy:t("正确率提高","Accuracy improves"),coverage:t("覆盖率提高","Coverage improves"),
      correction_rate:t("纠正率不降","Correction rate holds or improves"),
      counter_correction_rate:t("反证后纠正率不降","Counterevidence correction rate holds or improves"),
      correction_gain:t("至少一项纠正率提高","At least one correction rate improves"),
      propagated:t("错误传播次数不增加","Propagated errors do not increase"),
      premature:t("没有过早结论","No premature decisions"),
      reused_after_conflict:t("反证后没有再引用","No reuse after conflict"),
      net_gain:t("正确数不低于基线","At least as many correct as baseline")
    };
    if(strict){
      delete checks.net_gain;
      Object.assign(checks,{
        wrong:t("错误数不增加","Wrong verdicts do not increase"),false_positives:t("误报不增加","False positives do not increase"),
        false_negatives:t("明确漏报不增加","False negatives do not increase"),missed:t("异常未识别不增加","Missed anomalies do not increase"),
        shared_wrong:t("错误不多于同流严格 R4","No more errors than same-stream strict R4"),
        tie:t("平票不作明确判定","No definite verdict on a tie")
      });
    }
    if(shared){
      delete checks.correction_gain;
      delete checks.shared_wrong;
      checks.accuracy=t("正确率不降","Accuracy holds or improves");
      checks.coverage=t("覆盖率不降","Coverage holds or improves");
    }
    if(failures.includes("missing_comparison"))checks.missing_comparison=t("具备完整对照数据","Complete comparison available");
    const details=el("details",prefix+id);
    const total=Object.keys(checks).length;
    const name=shared?t("额外同流 R4 检查","Additional same-stream R4 checks"):strict?t("严格验收","Strict acceptance"):t("同流 R3 综合检查","Same-stream R3 checks");
    const title=failures.length?name+t("未通过"," failed")+" · "+failures.length+" / "+total:name+t("通过"," passed")+" · "+total+" / "+total;
    details.append(node("summary",title),node("p",shared?
      t("在完全相同的输入上与严格 R4 比较。该项单独报告，不替代严格验收。","Compared with strict R4 on identical evidence. Reported separately from strict acceptance."):strict?
      t("与无补证的原始严格 R4 比较，另检查同流错误数和平票。缺少分母的比率不能通过。","Compared with strict R4 on original evidence. Also checks same-stream errors and ties. Rates without denominators fail."):
      t("以同流 R3 为对照，净增益与基线比较。没有分母的比率不能通过检查。","Compared with same-stream R3, except that net gain is checked against baseline. Rates without denominators fail the check."),"muted"));
    const list=node("ul");
    for(const key of new Set([...Object.keys(checks),...failures])){
      const fail=failures.includes(key);
      const item=node("li",(fail?t("未通过 · ","Failed · "):t("通过 · ","Passed · "))+(checks[key]||key));
      item.dataset.check=key;item.dataset.passed=String(!fail);list.append(item);
    }
    details.append(list);details.open=failures.length>0;
    return details;
  }
  function quality(out,r,filter){
    const box=el("div","quality");
    const rate=(n,den=r.pairs)=>n+" / "+den+" ("+(den?(100*n/den).toFixed(1)+"%":"—")+")";
    function panel(strict){
      const score=strict?r.current_majority:r,m=strict?score.metrics:r.review,failures=score.improvement_failures;
      const id=strict?"strict":"published",card=el("div",id);
      const gain=score.paired.gained-score.paired.lost,pass=!failures.includes("net_gain");
      const net=el("div",id+"-net",t("相对基线正确数净增益 ","Net correct vs baseline ")+(gain>0?"+":"")+gain+
        (pass?t(" · 通过"," · passed"):t(" · 未通过"," · failed")));
      net.dataset.passed=String(pass);
      card.append(node("strong",strict?t("仅当前多数 · 终局平票计未判定","Current majority · final ties count as unknown"):
          t("原始计分 · 含平票保留","As published · includes held verdicts")),
        node("div",t("正确 ","Correct ")+rate(m.correct)+t(" · 覆盖 "," · coverage ")+rate(r.pairs-m.abstained)),
        el("div",id+"-counter",t("首判错误且随后有反证的纠正 ","Corrections after an initial error and counterevidence ")+
          rate(m.counter_corrected,m.wrong_with_counter)),net);
      card.append(checkList(strict?"strict-checks":"checks",failures));return card;
    }
    const ties=el("div","ties"),n=r.ties;
    const show=button(t("查看平票案例","Inspect ties"),"show-ties",()=>filter("held_tie"));show.disabled=!n.held;
    ties.append(node("strong",t("R4 平票保留历史判定，需人工复核","R4 keeps the prior verdict on a tie. Manual review required.")),
      el("div","held",t("终局平票保留 ","Held at the end ")+n.held+" / "+r.pairs+t(" · 正确 "," · correct ")+n.correct+t(" · 错误 "," · wrong ")+n.wrong),show);
    box.append(ties,panel(false),panel(true));out.append(box);
  }
  function qualityNote(){
    return node("p",t("权重来自此前案例中的同伴一致性，不能解释为真实准确率。疑似关联仅提示需复核，无法确认来源共同出错。","Weights reflect agreement with peers in earlier cases. They do not measure actual accuracy. A possible link calls for review and does not establish a shared error."),"muted");
  }
  function auditMatch(c,key){
    const a=c.reliability;
    if(key==="low"||key==="trusted")return a.sources.some(s=>s[key]);
    if(key==="linked")return !!a.links?.length;
    if(key==="warning")return !!a.warnings?.length;
    if(key==="ranked")return !!a.ranked?.length;
    return a[key];
  }
  const auditFilters=["limited","quarantined","low","trusted","linked","withheld"];
  function reliabilitySummary(r,jump){
    const a=r.reliability,box=el("div","reliability"),jumps=node("div",undefined,"fb-jumps");
    const confirmed=r.cases.filter(c=>!c.reliability.limited&&c.review.verdict!=="unknown");
    const correct=confirmed.filter(c=>c.review.verdict===c.truth).length;
    const rate=n=>n+" / "+r.pairs+" ("+(100*n/r.pairs).toFixed(1)+"%)";
    box.append(node("strong",shortName(r,"review")+t(" 来源质量与相关性核验"," source quality and correlation checks")),
      el("div","reviewed",t("独立来源观测 ","Distinct-source observations ")+a.assessed+
        t(" · 低一致观测 "," · low agreement ")+a.low+t(" · 疑似关联来源对（按案例累计） "," · possible source links ")+a.linked+t(""," across cases")),
      el("div","withheld",t("终局因核验未判 ","Unknown after final validation ")+a.quarantined+" / "+r.pairs+
        t(" · 仅限本例 "," · case only ")+a.limited+" / "+r.pairs+t(" · 阻止共享的案例 "," · sharing blocked ")+a.withheld),
      node("div",t("仅限本例的判定通过了原始严格多数要求，未通过质量核验。主指标计为明确判定，禁止共享。暂缓判定计为未判定。","Case-only decisions meet the original strict-majority requirement but fail quality validation. They count as definite verdicts in the main metrics and cannot be shared. Suspended cases count as unknown.")),
      el("strong","confirmed",t("仅交叉核验通过 · 正确 ","Cross-checked only · correct ")+rate(correct)+t(" · 覆盖 "," · coverage ")+rate(confirmed.length)),
      node("div",t("保守对照仅从分子剔除限本例判定，分母仍含全部案例，不改变验收门槛。","This conservative view excludes case-only verdicts from the numerators. All cases stay in the denominator. Acceptance criteria are unchanged.")),qualityNote());
    for(const key of auditFilters)jump(jumps,key,r.cases.filter(c=>auditMatch(c,key)).length);
    if(generationOf(r)>=8)for(const key of ["warning","ranked"])jump(jumps,key,r.cases.filter(c=>auditMatch(c,key)).length);
    box.append(jumps);return box;
  }
  function renderCollection(out,r,filter){
    const box=el("div","quality"),receipt=el("div","collection"),a=r.collection;
    const next=generationOf(r)>=6,candidate=shortName(r,"review");
    if(next){
      box.classList.add("fb-quality-six");
      if(generationOf(r)>=7)box.classList.add("fb-quality-seven");
      if(generationOf(r)>=8)box.classList.add("fb-quality-eight");
      if(r.version===R9)box.classList.add("fb-quality-nine");
      box.append(renderStreams(r));
    }
    const jumps=node("div",undefined,"fb-jumps");
    function jump(where,key,count){
      const b=button(label(key)+" · "+count,"show-"+key,()=>filter(key));
      b.disabled=!count;where.append(b);
    }
    receipt.append(node("strong",r.collect?
      t("独立采集 · 补证为新增合成材料，仅接纳的记录进入所有策略的共同事件流。","Independent collection · Added observations are synthetic. Only admitted records enter the shared event stream."):
      t("原输入 · 未采集或加入任何补证。","Original input · No additional observations were collected or added.")));
    if(r.collect){
      receipt.append(el("div","admission",t("请求补证的案例 ","Cases requesting collection ")+a.requested+" / "+r.pairs+
        t(" · 接纳记录 "," · admitted records ")+a.admitted+t(" · 拒绝记录 "," · rejected records ")+a.rejected+
        t(" · 无可用补证的案例 "," · cases without usable additions ")+a.unavailable),
        el("div","cross",t("相对原始 R4 明确判定，一致支持 ","Against definite original R4 decisions, unanimous support ")+a.agreed+
          t(" 组 · 一致反对 "," cases · unanimous opposition ")+a.opposed+t(" 组 · 新来源间冲突 "," cases · conflicts among new sources ")+a.conflicts+t(" 组"," cases")));
      jump(jumps,"added",r.cases.filter(c=>c.collection.checks.some(ch=>ch.status==="accepted")).length);
      jump(jumps,"rejected",r.cases.filter(c=>c.collection.checks.some(ch=>ch.status!=="accepted")).length);
      jump(jumps,"conflict_unknown",r.cases.filter(c=>c.collection.resolution==="mixed"&&c.review.verdict==="unknown").length);
    }
    jump(jumps,"tie_unknown",r.cases.filter(c=>finalTie(c.review)&&c.review.verdict==="unknown").length);
    if(next){
      const l=r.limits,net=l.correct-r.baseline.correct;
      if(r.version===R6||generationOf(r)>=8)jump(jumps,"settled",l.settled);
      const limits=el("div","limits");
      limits.append(node("strong",t("当前输入的严格多数上限 · 仅用于事后评估","Strict-majority ceiling for this stream · retrospective only")),
        el("div","eligible",t("可判 ","Eligible ")+l.eligible+" / "+r.pairs+t(" · 正确 "," · correct ")+l.correct+t(" · 错误 "," · wrong ")+l.wrong+
          t(" · 平票 "," · ties ")+l.ties+t(" · 单来源 "," · single source ")+l.single),
        el("div","ceiling",t("相对同流基线的正确数净增益上限 ","Maximum net correct vs same-stream baseline ")+(net>0?"+":"")+net+
          (net>0?t(" · 有可能获得正增益"," · positive gain possible"):t(" · 无法获得正增益"," · positive gain unavailable"))));
      if(generationOf(r)>=7)limits.append(el("div","actual",candidate+t(" 实际正确 "," actual correct ")+r.review.correct+
        t(" · 距严格多数上限 "," · gap to strict-majority ceiling ")+(l.correct-r.review.correct)+
        t("。核验可能暂缓有多数支持的判定。",". Validation can withhold a majority-backed verdict.")));
      receipt.append(limits);
    }
    const digests=el("details","digests");
    digests.append(node("summary",t("核对输入摘要","Check input digests")),
      el("code","original-hash",t("原始输入 SHA-256 ","Original input SHA-256 ")+a.original_sha256));
    if(a.reserve_sha256)digests.append(el("code","reserve-hash",t("合成补证池 SHA-256 ","Synthetic reserve SHA-256 ")+a.reserve_sha256));
    receipt.append(jumps,digests);
    function comparison(arm,id,key,title){
      const m=r[arm],p=r["paired_"+arm],card=el("div",id),b=r.review;
      const prior=c=>arm==="reference"?c.reference_verdict:c[arm].verdict;
      const diff=b.wrong-m.wrong,errors=el("div",id+"-wrong",
        t("错误 ","Wrong ")+m.wrong+" → "+b.wrong+" ("+(diff>0?"+":"")+diff+")");
      errors.classList.toggle("fb-increase",diff>0);
      const before=t("首错后有反证的纠正 ","Corrections after an initial error and counterevidence ")+m.counter_corrected+" / "+m.wrong_with_counter;
      card.append(node("strong",title+" → "+candidate),
        node("div",t("正确 ","Correct ")+m.correct+" → "+b.correct+" / "+r.pairs+t(" · 转对 "," · gained ")+p.gained+t(" · 不再正确 "," · lost ")+p.lost),errors,
        node("div",t("未判定 ","Unknown ")+m.abstained+" → "+b.abstained+t(" · 覆盖率 "," · coverage ")+
          (100*(r.pairs-m.abstained)/r.pairs).toFixed(1)+"% → "+(100*(r.pairs-b.abstained)/r.pairs).toFixed(1)+"%"),
        node("div",t("误报 ","False positives ")+m.false_positives+" → "+b.false_positives+
          t(" · 明确漏报 "," · false negatives ")+m.false_negatives+" → "+b.false_negatives+
          t(" · 异常未识别 "," · missed ")+r.cases.filter(c=>c.truth==="anomaly"&&prior(c)!=="anomaly").length+" → "+r.cases.filter(c=>c.truth==="anomaly"&&c.review.verdict!=="anomaly").length),
        node("div",t("曾判错后纠正 ","Corrections after any error ")+m.corrected+" / "+m.previously_wrong+" → "+b.corrected+" / "+b.previously_wrong),
        node("div",before+" → "+b.counter_corrected+" / "+b.wrong_with_counter));
      const extra=node("div",undefined,"fb-jumps");
      jump(extra,key,r.cases.filter(c=>newWrong(c,prior(c))).length);
      card.append(extra);
      return card;
    }
    box.append(receipt);
    if(generationOf(r)>=7)box.append(reliabilitySummary(r,jump));
    box.append(comparison("reference","reference","original_wrong",t("无补证的严格 R4","Strict R4 on original input")),
      comparison("r4","same","new_wrong",t("同流严格 R4","Same-stream strict R4")));
    if(next)box.append(comparison("r5","same-r5","r5_wrong",label("r5")));
    if(generationOf(r)>=7)box.append(comparison("r6","same-r6","r6_wrong",label("r6")));
    if(generationOf(r)>=8)box.append(comparison("r7","same-r7","r7_wrong",label("r7")));
    if(r.version===R9)box.append(comparison("r8","same-r8","r8_wrong",label("r8")));
    box.append(checkList("safety",r.safety_failures,true));
    if(next)box.append(checkList("shared",r.shared_failures,true));
    box.append(checkList("checks",r.improvement_failures));
    out.append(box,node("p",t("新增错误按原先正确或未判定、现在错误的案例计数，和错误净变化分开统计。验收项有各自的对照对象，不能据此推断对所有策略都更优。","New errors count cases that went from correct or unknown to wrong. Net error change also includes recovered cases. Each check uses a specific comparator and cannot establish superiority over every policy."),"muted"));
  }
  const anchorLabel=arm=>arm==="raw"?shortName(result.report,"review")+t(" 原输入（无补证）"," on original input"):label(arm);
  const cohortTitles={
    wrong:["对照曾错","Comparator ever wrong"], common:["双方曾错","Both ever wrong"],
    prevented:["仅对照曾错","Only comparator ever wrong"], new_wrong:["仅被评策略曾错","Only evaluated policy ever wrong"],
    counter_common:["双方首错且有反证","Both initially wrong with counterevidence"],
    terminal_wrong:["对照终局错误","Comparator finally wrong"], rescued:["错转对","Wrong to correct"],
    unresolved:["错转未判定","Wrong to unknown"],regressed:["对转错","Correct to wrong"]
  };
  function inCohort(c,filter){
    const [,arm,key]=filter.split(".");
    const a=arm==="raw"?c.raw_metrics:c[arm].metrics,b=c.review.metrics;
    if(!a)return false;
    return {
      wrong:a.previously_wrong,common:a.previously_wrong&&b.previously_wrong,
      prevented:a.previously_wrong&&!b.previously_wrong,new_wrong:!a.previously_wrong&&b.previously_wrong,
      counter_common:a.wrong_with_counter&&b.wrong_with_counter,terminal_wrong:a.wrong,
      rescued:a.wrong&&b.correct,unresolved:a.wrong&&b.abstained,regressed:a.correct&&b.wrong
    }[key];
  }
  const proportion=(n,d)=>n+" / "+d+(d?" ("+(100*n/d).toFixed(1)+"%)":" (—)");
  const riskFilters=["flagged","flagged_wrong","referred","referred_wrong","referred_correct","missed"];
  function majority(c){
    const frame=c.review.timeline.at(-1);
    if(frame.normal===frame.anomaly||Math.max(frame.normal,frame.anomaly)<2)return "unknown";
    return frame.normal>frame.anomaly?"normal":"anomaly";
  }
  function riskMatch(c,key){
    if(key==="missed")return c.truth==="anomaly"&&c.review.verdict!=="anomaly";
    if(key==="flagged")return !!c.joint.flags.length;
    if(key==="flagged_wrong")return c.joint.flags.some(f=>f.signal!==c.truth);
    if(!c.joint.referred)return false;
    return key==="referred"||(key==="referred_correct"?majority(c)===c.truth:majority(c)!==c.truth);
  }
  function feasibilityPanel(r){
    const f=r.feasibility,box=el("section","feasibility");
    box.append(node("h3",t("同证据可行性 · 终局必要条件","Same-evidence feasibility · necessary final conditions")),
      el("strong","feasibility-result",f.blockers.length?
        t("当前证据下存在无法满足的终局条件","Some final conditions cannot be met with this evidence"):
        t("未发现终局条件阻断，仍须核对主报告的各项验收","No final condition ruled out. Check all acceptance criteria in the main report.")));
    const rows=[
      ["accuracy",t("正确数上限","Maximum correct"),f.max_correct,f.required_correct],
      ["coverage",t("可判数上限","Maximum decided"),f.max_decided,f.required_decided],
      ["false_positives",t("误报下限","Minimum false positives"),f.min_fp,Math.min(r.reference.false_positives,r.r4.false_positives)],
      ["false_negatives",t("明确漏报下限","Minimum false negatives"),f.min_fn,Math.min(r.reference.false_negatives,r.r4.false_negatives)],
      ["missed",t("异常未识别下限","Minimum missed anomalies"),f.min_missed,Math.min(
        r.cases.filter(c=>c.truth==="anomaly"&&c.reference_verdict!=="anomaly").length,
        r.cases.filter(c=>c.truth==="anomaly"&&c.r4.verdict!=="anomaly").length)]
    ];
    const list=node("div",undefined,"fb-bounds");
    for(const [key,title,n,limit] of rows){
      const blocked=f.blockers.includes(key),row=node("div"),minimum=key==="accuracy"||key==="coverage";
      row.dataset.check=key;row.dataset.blocked=String(blocked);
      row.append(node("span",title),node("strong",String(n)),node("small",(minimum?t("至少需 ","Need at least "):t("最多允许 ","At most "))+limit),
        node("span",blocked?t("已阻断","Blocked"):t("未阻断","Not ruled out")));
      list.append(row);
    }
    box.append(list,node("p",t("保持相同证据、独立双源和严格多数。允许的错误数取原始与同流严格 R4 中的较小值。误报与明确漏报下限分别按所需覆盖计算，覆盖不可达时按最大可判数计算。异常未识别下限含拒判。各下限未必能同时达到，仍须检查纠正和传播。","Bounds assume identical evidence, two independent sources and a strict majority. Error caps use the smaller of the original and same-stream strict R4 counts. False-positive and false-negative minima use required coverage, capped at the maximum possible decided count. Missed anomalies include unknowns. Separate minima may not be jointly attainable. Correction and propagation still require checks."),"muted"));
    return box;
  }
  function riskPanel(r,filter){
    const j=r.joint,box=el("section","joint"),grid=node("div",undefined,"fb-risks");
    box.append(node("h3",t("来源对共同错误风险","Risk of joint errors")),
      node("p",t("每对独立来源在同一案例内计一次。即时警示使用本例证据，历史排名使用此前案例。双方同错依据合成真值事后核对，两种提示可能重叠。","Each distinct pair counts once per case. Current flags use observations in this case. Ranking uses earlier cases. Ground truth checks both sources after replay. Flags and ranks may overlap."),"muted"));
    for(const [key,title,n,hits] of [
      ["actual",t("全部共现","All pair occurrences"),j.pairs,j.actual],
      ["flagged",t("R9 即时警示","R9 current flags"),j.flagged,j.hits],
      ["ranked",t("R8 历史排名","R8 historical ranks"),j.ranked,j.ranked_hits]
    ]){
      const item=el("div","risk-"+key);
      item.append(node("strong",title),node("div",t("双方均错 ","Both wrong ")+proportion(hits,n)));
      if(key!=="actual")item.append(node("div",t("覆盖实际同错 ","Share of all joint errors ")+proportion(hits,j.actual)));
      grid.append(item);
    }
    const jumps=node("div",undefined,"fb-jumps");
    for(const key of riskFilters){
      const count=r.cases.filter(c=>riskMatch(c,key)).length;
      const jump=button(label(key)+" · "+count,"show-"+key,()=>filter(key));
      jump.disabled=!count;jumps.append(jump);
    }
    const anomaly=r.cases.filter(c=>c.truth==="anomaly").length;
    box.append(grid,el("strong","referrals",t("终局转人工 ","Final referrals ")+proportion(j.referrals,r.pairs)),
      el("div","referral-outcomes",t("其中多数原判错误 ","Wrong majority ")+proportion(j.referred_wrong,j.referrals)+
        t(" · 多数原判正确 "," · correct majority ")+proportion(j.referred_correct,j.referrals)),
      el("div","referral-missed",t("异常未识别（含未判定） · R8 ","Missed anomalies including unknowns · R8 ")+proportion(j.r8_missed,anomaly)+" → R9 "+proportion(j.missed,anomaly)),
      node("p",t("转人工计未判定，拦下错误多数不算纠正。筛选按钮按案例计数，同一案例可有多对警示。","Referrals count as unknown. Blocking a wrong majority earns no correction credit. Filters count cases, which may contain multiple flagged pairs."),"muted"),jumps);
    return box;
  }
  function quorumPanel(r,filter){
    const box=el("section","quorum"),q=r.quorum,cards=node("div",undefined,"fb-quorum-cards");
    box.append(node("h3",t("同证据对照 · 关闭转人工","Same evidence with referrals disabled")),
      node("p",t("主验收只使用 R9。以下对照沿用相同证据与门槛，只用于判断转人工的影响。两种策略独立评分。","Only R9 determines primary acceptance. This comparison keeps evidence and thresholds fixed to examine the effect of referrals. Each policy is scored independently."),"muted"));
    const anomalies=r.cases.filter(c=>c.truth==="anomaly").length;
    for(const [arm,title,m] of [["review",t("R9 主报告","R9 primary"),r.review],["quorum",label("quorum"),q.metrics]]){
      const card=el("div","result-"+arm),missed=r.cases.filter(c=>c.truth==="anomaly"&&c[arm].verdict!=="anomaly").length;
      card.append(node("strong",title),node("div",t("正确 ","Correct ")+proportion(m.correct,r.pairs)+t(" · 错误 "," · wrong ")+m.wrong),
        node("div",t("覆盖 ","Coverage ")+proportion(r.pairs-m.abstained,r.pairs)+t(" · 未判定 "," · unknown ")+m.abstained),
        node("div",t("误报 ","False positives ")+m.false_positives+t(" · 明确漏报 "," · false negatives ")+m.false_negatives),
        node("div",t("异常未识别 ","Missed anomalies ")+proportion(missed,anomalies)),
        node("div",t("曾错后纠正 ","Recovered after error ")+proportion(m.corrected,m.previously_wrong)),
        node("div",t("首错后有反证并纠正 ","Corrected after contrary evidence ")+proportion(m.counter_corrected,m.wrong_with_counter)));
      cards.append(card);
    }
    const details=el("div","quorum-checks-group");
    details.append(checkList("safety",q.safety_failures,true,"quorum-"),checkList("shared",q.shared_failures,true,"quorum-"),
      checkList("checks",q.improvement_failures,false,"quorum-"));
    box.append(cards,node("strong",t("无转人工对照的检查结果","Checks for the no-referral comparator")),details,
      button(t("查看无转人工对照时间线","Inspect no-referral timelines"),"show-quorum",()=>filter("quorum")));
    return box;
  }
  function recoveryPanel(r,filter){
    const box=el("section","recovery"),cards=node("div",undefined,"fb-anchors");
    const candidate=shortName(r,"review");
    if(r.version===R9)cards.classList.add("fb-four-anchors");
    box.append(node("h3",t("固定错例对照","Fixed error cohorts")),
      node("p",t("按曾发布错误结论的案例分组。共同纠正率只比较双方曾判错的同一批案例。仅被评策略曾错后纠正的案例另列，未判定不计纠正。点击数字筛选案例。","Cohorts use published wrong decisions. Compare correction rates on the same cases where both policies erred. Errors introduced and then corrected by the evaluated policy are separate. Unknown outcomes earn no correction credit. Select a count to inspect cases."),"muted"));
    for(const arm of r.version===R9?["r8","r7","r6","raw"]:["r7","r6","raw"]){
      const data=r.recovery[arm],card=el("div","recovery-"+arm);
      card.append(node("strong",anchorLabel(arm)+" → "+candidate));
      function entry(k,detail){
        const key="cohort."+arm+"."+k;
        const item=button(t(...cohortTitles[k])+" · "+data[k],null,()=>filter(key));
        item.dataset.cohort=k;item.disabled=!data[k];
        if(detail)item.append(node("small",detail));
        card.append(item);
      }
      const transition=(k,before,after)=>t("纠正 ","Corrected ")+proportion(data[before],data[k])+" → "+proportion(data[after],data[k]);
      entry("wrong",t("对照纠正 ","Comparator corrected ")+proportion(data.corrected,data.wrong));
      entry("common",transition("common","common_before","common_after"));
      entry("counter_common",transition("counter_common","counter_before","counter_after"));
      entry("prevented",candidate+t(" 终局正确 "," finally correct ")+proportion(data.prevented_correct,data.prevented));
      entry("new_wrong",candidate+t(" 纠正（共同组外） "," corrected outside common cohort ")+proportion(data.excluded_corrections,data.new_wrong));
      entry("terminal_wrong");
      entry("rescued",proportion(data.rescued,data.terminal_wrong));
      entry("unresolved",proportion(data.unresolved,data.terminal_wrong));
      entry("regressed");
      cards.append(card);
    }
    box.append(cards);return box;
  }
  function calibrationPanel(r){
    const box=el("section","calibration"),d=r.calibration,candidate=shortName(r,"review");
    const arms=r.version===R9?["r7","r8","review"]:["r7","review"];
    const grid=node("div",undefined,"fb-cal-grid");
    if(r.version===R9)grid.classList.add("fb-cal-three");
    box.append(node("h3",t("来源校准 · 同流 ","Source calibration · same-stream ")+arms.map(k=>shortName(r,k)).join(" / ")),
      node("p",t("仅用合成真值作事后评分。Brier 分数越低，来源评分与实际正确性的均方误差越小。来源组信息仅用于评估。","Synthetic ground truth is used only after replay. A lower Brier score means a smaller mean squared error between source scores and actual correctness. Source group labels are for evaluation only."),"muted"));
    function row(key,title,get){
      const line=node("div",undefined,"fb-cal-row");
      line.dataset.measure=key;
      line.append(node("span",title));
      for(const arm of arms){
        const name=shortName(r,arm),value=node("strong",get(d[arm],name));
        value.dataset.arm=arm;value.dataset.heading=name;line.append(value);
      }
      grid.append(line);
    }
    row("heading",t("指标与分母","Measure and denominator"),(_,name)=>name);
    row("assessed",t("已评分观测","Assessed observations"),m=>String(m.assessed));
    row("brier",t("Brier 分数","Brier score"),m=>m.assessed&&Number.isFinite(m.brier)?m.brier.toFixed(5):"—");
    row("trusted_wrong",t("历史高一致来源中的错误","Errors among high-agreement observations"),m=>proportion(m.trusted_wrong,m.trusted));
    row("low_correct",t("低一致来源中的正确观测","Correct among low-agreement observations"),m=>proportion(m.low_correct,m.low));
    row("joint_wrong",t("关联对中双方均错","Both wrong among linked pairs"),m=>proportion(m.joint_wrong,m.links));
    const absent=t("无分组标注","No group labels");
    row("precision",t("关联对中同组占比","Same-group share of links"),m=>m.known_pairs?proportion(m.matched,m.links):absent);
    row("recall",t("同组共现被识别占比","Detected share of same-group occurrences"),m=>m.known_pairs?proportion(m.matched,m.family_pairs):absent);
    const risk=el("div","warning-score"),m=d.review;
    risk.append(el("strong","warning-total",candidate+t(" 单项存疑来源对 · "," single-test warnings · ")+m.warnings),
      el("div","warning-matches",t("其中同组 ","Same-group share ")+(m.known_pairs?proportion(m.warning_matches,m.warnings):absent)),
      el("div","warning-errors",t("其中双方均错 ","Both wrong ")+proportion(m.warning_joint_wrong,m.warnings)),
      node("small",t("单项检验显著时禁止共享，不强制合并来源，未计入上表的关联对。自 R8 起，两项检验都显著的共同分歧才计为关联，无法据此确定因果关系。","A single significant test blocks sharing without forcing a merge. These pairs are excluded from the links above. From R8 onward, both tests must find significant shared disagreement to count a link. This does not establish causation.")));
    const rank=el("div","ranked-score");
    rank.append(el("strong","ranked-total",candidate+t(" 互为最强候选的来源对 · "," mutual top-ranked pairs · ")+m.ranked),
      el("div","ranked-matches",t("其中同组 ","Same-group share ")+(m.known_pairs?proportion(m.ranked_matches,m.ranked):absent)),
      el("div","ranked-errors",t("其中双方均错 ","Both wrong ")+proportion(m.ranked_joint_wrong,m.ranked)),
      node("small",t("根据历史同报超额排名，只阻止共享，不合并来源、不改变投票。排名未作显著性判断，可能与单项存疑重叠，不能相加。","Ranking by excess historical agreement only blocks sharing. It leaves sources and votes separate. This ranking does not test significance. Ranked pairs can overlap with single-test warnings, so do not add the counts.")));
    box.append(grid,risk,rank,node("small",t("来源对按案例累计。破折号表示分母为零，不能据此断言没有错误。","Source pairs are counted per case. A dash marks an empty denominator and cannot establish an absence of errors.")));
    return box;
  }
  function renderMetrics(out,r,filter){
    const modern=r.version!==R4,arms=armsFor(r),candidate=shortName(r,"review");
    if(modern)renderCollection(out,r,filter);
    else quality(out,r,filter);
    if(r.version===R9)out.append(feasibilityPanel(r),riskPanel(r,filter),quorumPanel(r,filter));
    if(generationOf(r)>=8)out.append(recoveryPanel(r,filter),calibrationPanel(r));
    const reference=settings.compare,outcomes=reference==="baseline"?r.paired:r["paired_"+reference];
    const paired=el("div","paired",undefined,"fb-paired");
    for(const key of pairTypes){
      const count=outcomes[key];
      const b=button(undefined,"pair-"+key,()=>filter(key));
      b.disabled=!count;b.dataset.outcome=key;
      b.append(node("span",label(key)),node("strong",count+" / "+r.pairs));
      const bar=node("progress");bar.max=r.pairs;bar.value=count;bar.setAttribute("aria-label",label(key));
      b.append(bar);paired.append(b);
    }
    const gain=outcomes.gained-outcomes.lost;
    out.append(node("h3",label(reference)+" → "+candidate+" · "+t("正确数 ","Correct ")+r[reference].correct+" → "+r.review.correct+" ("+(gain>0?"+":"")+gain+")"),
      node("p",modern?
        t("以下为同一事件流的配对和指标。R4 表示严格 R4，平票计未判定。每组只计一次，点击结果查看对应案例。","The following pairs and metrics use the same event stream. R4 means strict R4, with ties counted as unknown. Each pair counts once. Choose an outcome to inspect its cases."):
        t("下面的配对、指标与时间线均按原始判定计分，含平票保留。每组只计一次，点击结果查看对应案例。","The following pairs, metrics and timelines use published verdicts, including held ties. Each pair counts once. Choose an outcome to inspect its cases."),"muted"),paired);
    function measures(arm){
      return {...r[arm],
        missed:r.cases.filter(c=>c.truth==="anomaly"&&c[arm].verdict!=="anomaly").length,
        normal_abstained:r.cases.filter(c=>c.truth==="normal"&&c[arm].verdict==="unknown").length};
    }
    const metrics=arms.map(measures);
    const table=el("table","metrics"),head=node("thead"),header=node("tr"),body=node("tbody");
    const columns=[t("指标与分母","Metric and denominator"),...arms.map(k=>shortName(r,k)),candidate+" − "+shortName(r,reference)];
    if(modern)table.classList.add("fb-r5");
    if(generationOf(r)>=6)table.classList.add("fb-r6");
    if(generationOf(r)>=7)table.classList.add("fb-r7");
    if(generationOf(r)>=8)table.classList.add("fb-r8");
    if(r.version===R9)table.classList.add("fb-r9");
    for(const title of columns){
      const th=node("th",title);th.scope="col";header.append(th);
    }
    head.append(header);table.append(head,body);
    function group(name){
      const row=node("tr"),th=node("th",name,"fb-group");
      th.colSpan=columns.length;th.scope="rowgroup";row.append(th);body.append(row);
    }
    function metric(key,name,base,title){
      const row=node("tr");row.dataset.metric=key;
      const desc=node("td",name);desc.append(node("small",title));row.append(desc);
      const delay=key==="mean_correction_ms";
      const values=metrics.map(m=>{
        const den=m[base],n=key==="coverage"?den-m.abstained:m[key];
        const value=delay?n:key==="corrected"?m.correction_rate:den?n/den:null;
        const cell=node("td");
        cell.append(node("strong",value==null?"—":delay?value.toFixed(1)+" ms":(value*100).toFixed(1)+"%"),
          node("small",delay?"n = "+den:n+" / "+den));
        row.append(cell);return value;
      });
      const a=values[arms.indexOf(reference)],b=values[arms.indexOf("review")];
      const diff=a==null||b==null?null:(b-a)*(delay?1:100);
      row.append(node("td",diff==null?"—":(diff>0?"+":"")+diff.toFixed(1)+(delay?" ms":t(" 个百分点"," pp"))));
      if(modern)Array.from(row.cells).forEach((cell,i)=>cell.dataset.heading=columns[i]);
      body.append(row);
    }
    const all=t("全部案例","All cases"),facts=t("已发布事实","Published facts"),decisions=t("已发布结论","Published conclusions");
    group(t("最终研判","Final decisions"));
    metric("correct",t("正确","Correct"),"cases",all);
    metric("wrong",t("错误","Wrong"),"cases",all);
    metric("false_positives",t("误报","False positives"),"normal",t("正常案例","Normal cases"));
    metric("false_negatives",t("明确漏报","False negatives"),"anomaly",t("异常案例","Anomalous cases"));
    metric("missed",t("异常未识别（含未判定）","Missed anomalies incl. unknown"),"anomaly",t("异常案例","Anomalous cases"));
    metric("normal_abstained",t("正常样本未判定","Normal cases left unknown"),"normal",t("正常案例","Normal cases"));
    metric("abstained",t("未判定","Unknown"),"cases",all);
    metric("coverage",t("明确判定覆盖","Decision coverage"),"cases",all);
    group(t("若首判即停止（离线假设）","Stopping at first decision (offline assumption)"));
    metric("first_correct",t("首判正确","First decision correct"),"cases",all);
    metric("first_wrong",t("首判错误","First decision wrong"),"cases",all);
    metric("no_decision",t("始终未判定","No decision issued"),"cases",all);
    metric("wrong_with_counter",t("首判错且随后有反证","First error followed by counterevidence"),"first_wrong",t("首判错误案例","First decisions that were wrong"));
    metric("counter_corrected",t("首判停止会错过的纠正","Corrections missed by stopping early"),"wrong_with_counter",t("首判错且后有反证","First error with later counterevidence"));
    group(t("黑板上的发布记录","Shared board publications"));
    metric("wrong_facts",t("错误事实","Wrong facts"),"facts",facts);
    metric("propagated",t("传播出的错误派生事实","Propagated errors"),"facts",facts);
    metric("wrong_conclusions",t("错误结论","Wrong conclusions"),"conclusions",decisions);
    metric("premature",t("过早结论","Premature conclusions"),"conclusions",decisions);
    metric("reused_after_conflict",t("反证后仍引用","Reuse after conflict"),"conclusions",decisions);
    group(t("错误纠正","Corrections"));
    metric("previously_wrong",t("曾判错","Ever wrong"),"cases",all);
    metric("corrected",t("最终纠正","Corrected"),"previously_wrong",t("曾判错的案例","Cases ever wrong"));
    metric("mean_correction_ms",t("平均纠正延迟","Mean correction delay"),"corrected",t("最终纠正的案例","Corrected cases"));
    const scroll=node("div",undefined,"table-scroll");scroll.append(table);
    out.append(node("p",t("终局未判定不算正确，也不算已纠正。异常未识别同时包含明确漏报和异常样本未判定。","An unknown final verdict earns no correctness or correction credit. Missed anomalies include false negatives and anomalous cases left unknown."),"muted"),
      scroll,node("p",t("未达到独立来源阈值就发布明确结论，计为过早。延迟按合成时间从首次判错算到最终稳定正确。破折号表示分母为零。","A definite conclusion before sufficient independent evidence is premature. Delay runs from the first error to a stable correction in simulated time. A dash indicates an empty denominator."),"muted"));
  }
  function pairOutcome(c){
    const a=c[settings.compare].verdict,b=c.review.verdict;
    if(a===c.truth)return b===c.truth?"both_correct":"lost";
    if(b===c.truth)return "gained";
    if(a==="unknown")return b==="unknown"?"both_unknown":"unknown_to_wrong";
    return b==="unknown"?"wrong_to_unknown":"both_wrong";
  }
  function matches(c){
    if(settings.scenario&&settings.scenario!==c.scenario)return false;
    if(settings.variant&&settings.variant!==c.variant)return false;
    const k=settings.filter;
    if(!k)return true;
    if(k.startsWith("cohort."))return inCohort(c,k);
    if(k==="corrected")return c.review.metrics.corrected>0;
    if(k==="held_tie")return held(c);
    if(k==="added")return c.collection.checks.some(ch=>ch.status==="accepted");
    if(k==="rejected")return c.collection.checks.some(ch=>ch.status!=="accepted");
    if(k==="unavailable"||k==="mixed")return c.collection.resolution===k;
    if(k==="conflict_unknown")return c.collection.resolution==="mixed"&&c.review.verdict==="unknown";
    if(k==="new_wrong"||k==="original_wrong")return newWrong(c,k==="new_wrong"?c.r4.verdict:c.reference_verdict);
    if(k==="r5_wrong")return newWrong(c,c.r5.verdict);
    if(k==="r6_wrong")return newWrong(c,c.r6.verdict);
    if(k==="r7_wrong")return newWrong(c,c.r7.verdict);
    if(k==="r8_wrong")return newWrong(c,c.r8.verdict);
    if(riskFilters.includes(k))return riskMatch(c,k);
    if(k==="warning"||k==="ranked"||auditFilters.includes(k))return auditMatch(c,k);
    if(k==="settled")return c.review.timeline.at(-1)?.action==="settle";
    if(k==="tie_unknown")return finalTie(c.review)&&c.review.verdict==="unknown";
    if(pairTypes.includes(k))return k===pairOutcome(c);
    const metric=k==="reused"?"reused_after_conflict":k;
    return c[settings.compare].metrics[metric]>0||c.review.metrics[metric]>0;
  }
  function renderCases(out,r){
    const controls=el("div",null,undefined,"fb-controls");
    const scenarios=[...new Set(r.cases.map(c=>c.scenario))];
    const variants=[...new Set(r.cases.map(c=>c.variant))];
    const special=r.version===R4?["held_tie"]:["new_wrong","original_wrong","tie_unknown",...(r.collect?["added","rejected","unavailable","mixed","conflict_unknown"]:[])];
    if(generationOf(r)>=6)special.unshift("r5_wrong");
    if(r.version===R6||generationOf(r)>=8)special.unshift("settled");
    if(generationOf(r)>=7)special.unshift(...auditFilters,"r6_wrong");
    if(generationOf(r)>=8)special.unshift("r7_wrong","warning","ranked");
    if(r.version===R9)special.unshift("r8_wrong",...riskFilters);
    if(settings.filter.startsWith("cohort."))special.unshift(settings.filter);
    const choices=["",...pairTypes,...special,"corrected","premature","propagated","reused"];
    const scenario=select("scenario",[["",t("全部场景","All scenarios")],...scenarios.map(k=>[k,label(k)])],settings.scenario,value=>{
      settings.scenario=value;settings.selected=0;refresh();
    });
    const filter=select("filter",choices.map(k=>[k,k?label(k):t("全部结果","All outcomes")]),settings.filter,value=>{
      settings.filter=value;settings.selected=0;refresh();
    });
    const variant=select("variant",[["",t("全部变体","All variants")],...variants.map(k=>[k,label(k)])],settings.variant,value=>{
      settings.variant=value;settings.selected=0;refresh();
    });
    const reset=button(t("清除筛选","Reset filters"),"reset",()=>{
      settings.filter=filter.value="";settings.scenario=scenario.value="";settings.variant=variant.value="";settings.selected=0;refresh();
    });
    controls.append(field(t("场景","Scenario"),scenario),field(t("变体","Variant"),variant),field(t("筛选","Filter"),filter),reset);
    const paging=el("div",null,undefined,"fb-controls fb-paging");
    const picker=el("select","case"),count=el("span","count");
    count.setAttribute("role","status");
    const prev=button(t("上一组","Previous"),"prev",()=>show(cursor-1));
    const next=button(t("下一组","Next"),"next",()=>show(cursor+1));
    paging.append(field(t("案例","Case"),picker),prev,next,count);
    const board=el("div","board");
    let current=[],cursor=0;
    function show(i){
      if(!current[i])return;
      cursor=i;settings.selected=current[i].id;picker.value=String(settings.selected);
      count.textContent=(i+1)+" / "+current.length+t(" 组匹配"," matching pairs");
      prev.disabled=i===0;next.disabled=i===current.length-1;
      renderBoard(board,current[i],r);
    }
    picker.onchange=()=>show(picker.selectedIndex);
    function refresh(){
      current=r.cases.filter(matches);
      picker.replaceChildren(...current.map(c=>new Option("#"+c.id+" · "+label(c.scenario),String(c.id))));
      reset.disabled=!settings.filter&&!settings.scenario&&!settings.variant;
      if(!current.length){
        picker.disabled=prev.disabled=next.disabled=true;
        count.textContent=t("没有匹配的案例。","No matching cases.");
        board.replaceChildren();return;
      }
      picker.disabled=false;
      show(Math.max(0,current.findIndex(c=>c.id===settings.selected)));
    }
    out.append(controls,paging,board);refresh();
  }
  function verdict(value,truth){
    const unknown=value==="unknown",correct=value===truth;
    return node("span",label(value)+(unknown?"":correct?t(" · 正确"," · correct"):t(" · 错误"," · wrong")),
      "fb-verdict "+(unknown?"fb-pending":correct?"fb-correct":"fb-wrong"));
  }
  function inspectObservation(target){
    target.querySelector("details").open=true;
    target.querySelector("summary").focus({preventScroll:true});
    target.scrollIntoView({block:"center"});
  }
  function caseRisk(c,observations){
    const j=c.joint,box=el("section","case-risk");
    box.append(node("strong",t("本例共同错误风险","Joint error risk in this case")),
      el("div","referral-status",j.referred?t("已转人工 · R9 终局未判定","Referred · R9 final verdict unknown"):
        t("终局未转人工","No final referral")));
    if(j.reason==="counter_quorum")box.append(node("div",t("两组独立可信反证通过核验。分别剔除最强反向组后，两种历史参照下的反向净支持仍占优。","Two independent trusted opposing groups passed validation. Opposing net support still led under both historical references after excluding the strongest opposing group.")));
    const verdicts=el("div","referral-comparison",t("独立双源严格多数 ","Strict majority with two sources "));
    verdicts.append(verdict(majority(c),c.truth),node("span",t(" · 无转人工对照 "," · No-referral comparator ")),
      verdict(c.quorum.verdict,c.truth),node("span"," · R9 "),verdict(c.review.verdict,c.truth));
    box.append(verdicts,node("p",t("终局即时警示 ","Current flags at close ")+j.flags.length+t(" 对。票数排除对应来源对，是否同错用真值事后核对。"," pairs. Vote counts exclude each pair. Joint errors are checked against ground truth after replay."),"muted"));
    const source=new Map(c.reliability.sources.map(s=>[s.origin,s.event_id]));
    for(const flag of j.flags){
      const item=node("div",undefined,"fb-now-pair"),links=node("div",undefined,"fb-jumps");
      item.dataset.bothWrong=String(flag.signal!==c.truth);
      for(const origin of [flag.left,flag.right]){
        const id=source.get(origin),target=observations.get(id);
        const inspect=button(label(origin)+" · #"+id,null,()=>inspectObservation(target));
        inspect.disabled=!target;links.append(inspect);
      }
      item.append(links,node("span",label(flag.signal)+t(" · 反向 "," · opposing ")+flag.opposing+t(" · 同向 "," · supporting ")+flag.supporting),
        node("strong",flag.signal===c.truth?t("双方均对","Both correct"):t("双方均错","Both wrong")));
      box.append(item);
    }
    return box;
  }
  function sourceAudit(c,observations){
    const a=c.reliability,box=el("section","source-audit"),list=el("div","sources");
    const next=!!c.r7_reliability;
    const last=c.review.timeline.at(-1);
    box.append(node("strong",shortName(result.report,"review")+t(" 终局来源核验"," final source validation")),
      el("div","votes",t("独立来源票数 · 正常 ","Independent votes · normal ")+last.normal+t(" · 异常 "," · anomaly ")+last.anomaly),
      el("div","groups",t("有效组数 · 正常 ","Eligible groups · normal ")+a.normal_groups+t(" · 异常 "," · anomaly ")+a.anomaly_groups),
      el("div","weights",t("合计权重 · 正常 ","Total weight · normal ")+a.normal_weight+t(" · 异常 "," · anomaly ")+a.anomaly_weight),
      el("div","audit-outcome",c.joint?.referred?t("可信反证触发人工复核，终局计为未判定。","Trusted counterevidence triggered referral. The final verdict counts as unknown."):
        a.quarantined&&next?t("独立组或权重核验未通过，终局未判定","Group or weight validation failed. Final verdict unknown."):
        a.quarantined?t("核验未通过且有两组独立反方支持，终局未判定","Validation failed with independent opposition from two groups. Final verdict unknown."):
        a.limited&&next?t("仅限本例，禁止共享。","Case only, sharing prohibited."):
        a.limited?t("仅限本例，禁止共享。历史质检有异议，独立反方不足两组。","Case only, sharing prohibited. Quality checks raised concerns but fewer than two independent groups qualify as opposition."):
        t("未因质量核验暂缓终局判定","No quality hold at close")),
      node("div",a.withheld?t("有共享发布被阻止","Sharing was blocked"):t("未记录被阻止的共享发布","No blocked publication recorded")),
      node("p",t("组号取首条观测编号。组内方向冲突则整组不计，否则取非低一致成员中的最高权重。每组最多 10,000，总和可更高。","The earliest observation identifies the group. A group with conflicting signals contributes nothing. Otherwise only the highest weight among members without low agreement counts. Each group contributes up to 10,000 units. Totals can be higher."),"muted"),
      node("p",next?
        t("排除自身后，按同伴严格多数统计一致率。另将同伴分为两组，仅在两组的严格多数一致时计入分组参照。两种一致率均按（同意次数 + 1）/（可比历史 + 2）平滑。权重取两者均值并四舍五入到万分位，缺少分组历史时只取同伴值。高、低一致标记均需两种参照支持。","Compare each source to a strict majority of its peers, excluding itself. Panel history requires two disjoint peer groups to agree by strict majority. Smooth each rate as (agreements + 1) / (history + 2). Average the two rates and round to the nearest ten-thousandth. Without panel history, use only the peer rate. Both references must support a high or low agreement label."):
        t("排除自身后的其他来源多数用于比较。历史一致性的 95% Wilson 区间下界高于一半时，标为历史高一致。","Agreement is measured against the peer majority excluding this source. High historical agreement requires the lower bound of the 95% Wilson interval to exceed one half."),"muted"),qualityNote());
    const comparisons=c.r8_reliability?["r8","r7"]:next?["r7"]:[];
    for(const arm of comparisons){
      const prior=auditOf(c,arm);
      box.append(el("div",arm==="r7"?"previous-audit":"r8-audit",label(arm)+t(" · 有效组 正常 / 异常 "," · eligible groups normal / anomaly ")+
        prior.normal_groups+" / "+prior.anomaly_groups+t(" · 权重 "," · weights ")+prior.normal_weight+" / "+prior.anomaly_weight+
        t(" · 疑似关联对 "," · possible links ")+(prior.links?.length||0)));
    }
    for(const s of a.sources){
      const item=node("div",undefined,"fb-audit-source"),target=observations.get(s.event_id);
      item.dataset.eventId=String(s.event_id);
      item.dataset.low=String(!!s.low);
      item.dataset.trusted=String(!!s.trusted);
      const link=button(label(s.origin)+" · "+t("观测 #","Observation #")+s.event_id,null,()=>inspectObservation(target));
      link.disabled=!target;
      const event=c.events.find(e=>e.id===s.event_id);
      item.append(link,node("div",label(event.signal)+" · "+(target?.dataset.source==="added"?t("补证","Addition"):t("原始观测","Original observation"))),
        node("div",t("组 #","Group #")+s.group+t(" · 权重 "," · weight ")+s.weight+" / 10,000"),
        node("div",s.history?t("过往同伴一致 ","Past peer agreement ")+s.agreed+" / "+s.history:
          t("暂无可比历史","No comparable history")));
      if(s.low)item.append(node("strong",t("低一致来源","Low agreement"),"fb-increase"));
      if(s.trusted)item.append(node("strong",t("历史高一致","High historical agreement")));
      if(next){
        item.append(node("div",t("分组参照一致 ","Panel agreement ")+s.panel_agreed+" / "+s.panel_history,"fb-panel-agreement"));
        for(const arm of comparisons){
          const prior=auditOf(c,arm).sources.find(x=>x.event_id===s.event_id&&x.origin===s.origin);
          if(prior)item.append(node("div",arm.toUpperCase()+t(" 组 #"," group #")+prior.group+t(" · 权重 "," · weight ")+prior.weight+
            t(" · 一致 "," · agreement ")+prior.agreed+" / "+prior.history,"fb-previous fb-previous-"+arm));
        }
      }
      list.append(item);
    }
    box.append(list);
    const links=el("div","source-links");
    links.append(node("strong",(next?t("两项检验显著的来源对 ","Pairs significant in both tests "):t("疑似关联来源对 ","Possible source links "))+(a.links?.length||0)));
    if(a.links?.length){
      links.append(node("p",next?
        t("两项检验均发现共同分歧，不能证明因果关系。下列数字只列分组检验。排除被测来源对后，用不同组分别作参照，统计两者同时与各自参照相反的次数。分母只计两个参照均非平票的过往案例。","Joint disagreement in both tests does not establish causation. The counts below are for the split test only. After excluding the pair, compare each source to a different reference group. Count cases in which both opposed their respective references among past cases with neither reference tied."):
        t("排除这两个来源后，统计两者同时与其他来源多数相反的次数，分母为能形成该参照的过往案例数。","Excluding this pair, count past cases in which both opposed the remaining majority. The denominator includes only cases with such a majority."),"muted"));
      for(const pair of a.links){
        const item=node("div",undefined,"fb-link");
        item.append(node("strong",label(pair.left)+" ↔ "+label(pair.right)+t(" · 同时相反 "," · jointly opposed ")+pair.joint+" / "+pair.history),
          node("div",label(pair.left)+t(" 相反 "," opposed ")+pair.left_disagreements+" / "+pair.history+" · "+
            label(pair.right)+t(" 相反 "," opposed ")+pair.right_disagreements+" / "+pair.history),
          node("div",t("Bonferroni 校正采用的历史可比来源对种数 ","Distinct comparable historical pairs for Bonferroni correction ")+pair.comparisons));
        links.append(item);
      }
    }
    box.append(links);
    if(next){
      const warnings=el("div","source-warnings"),pairs=a.warnings||[];
      warnings.append(node("strong",t("单项存疑来源对 ","Single-test warnings ")+pairs.length));
      if(pairs.length)warnings.append(node("p",t("仅一项检验显著，待复核。禁止共享，不强制合并来源。","Only one test reached significance. Sharing is blocked pending review. Sources are not automatically merged.")));
      for(const pair of pairs){
        const item=node("div",undefined,"fb-pair-warning");
        item.dataset.peer=String(pair.peer);item.dataset.split=String(pair.split);
        item.append(node("strong",label(pair.left)+" ↔ "+label(pair.right)),node("span",pair.peer?
          t("仅同伴多数检验显著","Peer-majority test only"):t("仅独立分组检验显著","Split-panel test only")));
        warnings.append(item);
      }
      const ranked=el("div","source-ranked");
      ranked.append(node("strong",t("互为最强候选的来源对 ","Mutual top-ranked pairs ")+a.ranked.length));
      if(a.ranked.length)ranked.append(node("p",t("只限制共享，不影响投票。分数以万分位显示，不代表概率或显著性。历史例数 n 仅计该对与至少两个其他来源共现的历史。将 ±1 观测相关矩的四元差值乘以 n / (n + 2) 得到同报超额。","Ranking only restricts sharing. Votes stay unchanged. Scores in ten-thousandths are neither probabilities nor significance levels. History n counts cases where the pair appeared with at least two other sources. The excess score scales the four-way difference in ±1 correlation moments by n / (n + 2).")));
      for(const pair of a.ranked){
        const item=node("div",undefined,"fb-pair-ranked");
        item.append(node("strong",label(pair.left)+" ↔ "+label(pair.right)),
          node("span",t("历史例数 ","Past cases ")+pair.history+t(" · 同报超额（万分位） "," · excess (ten-thousandths) ")+pair.excess));
        ranked.append(item);
      }
      box.append(warnings,ranked);
    }
    return box;
  }
  function collectionReceipt(c,observations){
    const box=el("div","receipt"),record=c.collection;
    const reference=node("div",t("原始严格 R4 ","Strict R4 on original input "));
    reference.append(verdict(c.reference_verdict,c.truth),node("span",t(" · 同流严格 R4 "," · Same-stream strict R4 ")),
      verdict(c.r4.verdict,c.truth),node("span"," · R5 "),verdict((c.r5||c.review).verdict,c.truth));
    if(c.r5)reference.append(node("span"," · R6 "),verdict((c.r6||c.review).verdict,c.truth));
    if(c.r6)reference.append(node("span"," · R7 "),verdict((c.r7||c.review).verdict,c.truth));
    if(c.r7)reference.append(node("span"," · R8 "),verdict((c.r8||c.review).verdict,c.truth));
    if(c.r8)reference.append(node("span"," · R9 "),verdict(c.review.verdict,c.truth));
    if(c.raw_metrics){
      const m=c.raw_metrics;
      const value=m.abstained?"unknown":m.correct?c.truth:c.truth==="normal"?"anomaly":"normal";
      const base=el("div","raw-verdict",shortName(result.report,"review")+t(" 无补证终局 "," without additions, final verdict "));
      base.append(verdict(value,c.truth),node("span",m.corrected?t(" · 曾错后纠正"," · corrected after error"):
        m.previously_wrong?t(" · 曾错且未纠正"," · error not corrected"):t(" · 未曾判错"," · never wrong")));
      reference.append(base);
    }
    box.append(reference,el("div","receipt-summary",t("原始观测 ","Original observations ")+record.original_count+
      t(" · 补证原因 "," · Collection reason ")+label(record.reason)+t(" · 交叉核验 "," · Cross-check ")+label(record.resolution)));
    for(const check of record.checks){
      const row=node("div",undefined,"fb-check"),accepted=check.status==="accepted";
      row.dataset.status=check.status;
      const title=node("strong",label(check.origin)+" · "+label(check.channel)+" · "+label(check.signal));
      const details=node("details");
      details.append(node("summary",t("补证摘要","Additional evidence digest")),node("code",check.proof_sha256));
      row.append(title,node("span",t("观测 ","Observed ")+check.observed_ms+" ms · "+t("接收 ","Received ")+check.received_ms+" ms"));
      if(accepted){
        const target=observations.get(check.event_id);
        const link=button(label(check.status)+" · "+t("查看告警 #","Inspect alert #")+check.event_id,null,()=>inspectObservation(target));
        link.disabled=!target;row.append(link);
      }else row.append(node("strong",t("未加入事件流 · ","Excluded from stream · ")+label(check.status),"fb-increase"));
      row.append(details);box.append(row);
    }
    return box;
  }
  function renderBoard(out,c,r){
    const visible=[settings.compare,"review"];
    const heading=node("h3","#"+c.id+" · "+label(c.scenario)+" · "+label(c.variant)+" · "+t("真值 ","Ground truth ")+label(c.truth)+" · "+label(pairOutcome(c)));
    const modern=r.version!==R4;
    const hint=node("p",modern?
      t("按接收顺序排列。严格计分时终局平票计未判定。点击步骤追溯上游依赖。","In receipt order. Strict scoring counts final ties as unknown. Select a step to trace its prerequisites."):
      t("按接收顺序排列。R3 和 R4 的首次判断或改判需至少两个独立来源形成多数。仅保留历史判定不计为反证后再次引用。点击步骤追溯上游依赖。","In receipt order. R3 and R4 require a majority of at least two independent sources for a new decision. Keeping a prior verdict does not count as reuse after conflict. Select a step to trace its prerequisites."),"muted");
    const timeline=el("div","timeline",undefined,"fb-timeline");
    const headings=node("div",undefined,"fb-tick fb-armheads");
    headings.append(node("strong",t("共同告警流","Shared observations"),"fb-observation"));
    const detail=el("div","path");detail.setAttribute("role","status");detail.hidden=true;
    const steps=new Map(),observations=new Map(),frames={};
    function trace(arm,index){
      const list=c[arm].trace.steps,seen=new Set();
      function visit(n){
        if(!list[n-1]||seen.has(n))return;
        seen.add(n);
        const step=list[n-1];
        for(const parent of step.uses||[])visit(parent);
        if(step.target)visit(step.target);
      }
      visit(index);
      // Include support and contrary records already on the board at this
      // step. Later corrections must not be presented as prior information.
      for(let n=1;n<index;n++)if(seen.has(list[n-1].target))seen.add(n);
      const eventIDs=new Set();
      for(const frame of c[arm].timeline){
        for(const ch of frame.changes||[]){
          if(seen.has(ch.step))for(const id of ch.event_ids||[])eventIDs.add(id);
        }
      }
      for(const [id,block] of observations)block.classList.toggle("fb-source",eventIDs.has(id));
      for(const [key,element] of steps){
        const [side,id]=key.split("-");
        element.classList.toggle("fb-linked",side===arm&&seen.has(+id));
        element.setAttribute("aria-pressed",String(key===arm+"-"+index));
      }
      const refs=Array.from(seen).filter(n=>n!==index).sort((a,b)=>a-b);
      detail.hidden=false;
      detail.replaceChildren(node("strong",label(arm)+" #"+index+" · "+label(list[index-1].kind)),
        node("span",refs.length?t("关联步骤 ","Related steps ")+refs.map(n=>"#"+n).join(", "):t("不依赖其他步骤","No prior steps")));
      if(eventIDs.size)detail.append(node("span",t("相关告警 ","Linked alerts ")+Array.from(eventIDs).map(n=>"#"+n).join(", ")));
      const proof=list[index-1].evidence_sha256;
      if(proof)detail.append(node("code",proof));
      detail.append(button(t("取消高亮","Clear highlight"),"unlink",()=>{
        for(const chip of steps.values()){
          chip.classList.remove("fb-linked");
          chip.setAttribute("aria-pressed","false");
        }
        for(const block of observations.values())block.classList.remove("fb-source");
        detail.hidden=true;
        steps.get(arm+"-"+index).focus({preventScroll:true});
      },"text-button"));
    }
    for(const arm of visible){
      const a=c[arm],m=a.metrics;
      const cap=node("div");
      cap.append(node("strong",label(arm)+" · "),verdict(a.verdict,c.truth));
      const audit=auditOf(c,arm);
      if(arm==="review"&&c.joint?.referred)cap.append(node("small",t("转人工，按未判定计分。","Referred and scored as unknown."),"fb-held"));
      else if(audit?.quarantined)cap.append(node("small",t("来源核验不足，维持未判定。","Insufficient source validation. Verdict withheld."),"fb-held"));
      if(audit?.limited)cap.append(node("small",t("仅限本例，禁止共享。","Case only, sharing prohibited."),"fb-held"));
      if(!modern&&arm==="review"&&held(c))cap.append(node("small",t("平票保留历史判定，需人工复核。仅当前多数计分时为未判定，不计纠正。","Prior verdict held on a tie. Manual review required. Current majority counts it as unknown, with no correction credit."),"fb-held"));
      if(modern&&["r4","r5","r6","r7","r8","quorum","review"].includes(arm)&&finalTie(a))cap.append(node("small",t("终局平票，需人工复核。","Final tie. Manual review required."),"fb-held"));
      const notes=[t("过早 ","Premature ")+m.premature,t("传播 ","Propagated ")+m.propagated,t("反证后再引用 ","Reuse ")+m.reused_after_conflict];
      if(m.mean_correction_ms!=null)notes.push(t("纠正耗时 ","Correction ")+m.mean_correction_ms+" ms");
      cap.append(node("small",notes.join(" · ")));
      if(a.trace?.steps?.length){
        cap.append(button(t("载入","Load ")+label(arm)+t("步骤"," steps"),"send-"+arm,()=>{
          const benchmark={version:r.version,suite:r.suite,seed:r.seed,pairs:r.pairs,case_id:c.id,arm,report_sha256:result.report_sha256};
          if(modern)benchmark.collect=!!r.collect;
          factReview.importSynthetic({...a.trace,benchmark});
        }));
      }else cap.append(node("small",t("没有可复核步骤","No published steps")));
      headings.append(cap);
      let correction=-1;
      if(m.corrected){
        correction=a.timeline.length-1;
        while(correction>0&&a.timeline[correction-1].verdict===c.truth)correction--;
      }
      frames[arm]=new Map(a.timeline.map((f,i)=>[f.event,{frame:f,stable:i===correction}]));
    }
    timeline.append(headings);
    const seen=new Map(),extra={normal:0,anomaly:0};
    const admitted=new Set((c.collection?.checks||[]).filter(ch=>ch.status==="accepted").map(ch=>ch.event_id));
    function observationFor(e){
      const observation=node("div",undefined,"fb-observation");
      if(!e){
        observation.append(node("strong",t("观测窗结束","Observation window closes")),
          node("small",t("沿用末次接收时刻，没有新增证据或投票。","Uses the last receipt time. No new evidence or votes.")));
        return observation;
      }
      observations.set(e.id,observation);
      if(admitted.has(e.id))extra[e.signal]++;
      observation.dataset.event=String(e.id);
      if(modern){
        observation.dataset.source=admitted.has(e.id)?"added":"original";
        observation.append(node("small",admitted.has(e.id)?t("新增合成补证","Additional synthetic evidence"):t("原始观测","Original observation")));
      }
      observation.append(node("strong","#"+e.id+" · "+e.received_ms+" ms"),
        node("span",label(e.channel)+" · "+label(e.origin)),node("span",t("信号 ","Signal ")+label(e.signal)),
        node("small",t("观测 ","Observed ")+e.observed_ms+" ms · "+t("传递 ","Transit ")+(e.received_ms-e.observed_ms)+" ms"));
      if(seen.has(e.evidence_sha256))observation.append(node("small",t("重复投递自 #","Repeat of #")+seen.get(e.evidence_sha256)));
      else seen.set(e.evidence_sha256,e.id);
      const proof=node("details");
      proof.append(node("summary",t("证据摘要","Evidence digest")),node("code",e.evidence_sha256));
      observation.append(proof);return observation;
    }
    // Event zero is the policy clock, never an observation or citation.
    const rows=visible.some(arm=>frames[arm].has(0))?[...c.events,null]:c.events;
    for(const e of rows){
      const row=node("div",undefined,"fb-tick");
      if(!e)row.dataset.kind="close";
      row.append(observationFor(e));
      for(const arm of visible){
        const tick=frames[arm].get(e?.id??0);
        if(!tick&&!e){
          row.append(node("div",t("沿用该策略的终局结果。","Final verdict unchanged."),"muted"));
          continue;
        }
        const {frame:f,stable}=tick;
        const cell=node("div",undefined,"fb-frame");
        cell.dataset.arm=arm;
        cell.dataset.action=f.action;
        const action=modern&&arm==="r4"&&f.action==="freeze"&&f.verdict==="unknown"?
          t("终局平票","Final tie"):label(f.action);
        cell.append(node("strong",action+" · "),verdict(f.verdict,c.truth),
          node("small",t("正常 ","Normal ")+f.normal+" · "+t("异常 ","Anomaly ")+f.anomaly+" · "+f.at_ms+" ms"));
        if(f.held_tie)cell.append(node("small",modern?
          t("中间步骤沿用历史显示。若终局平票，严格计分为未判定。","Prior verdict displayed at this step. A final tie scores as unknown."):
          t("沿用历史判定，未发布新结论","Prior verdict retained. No new decision."),"fb-held"));
        const allVotes=["r6","r7","r8","quorum"].includes(arm)||(generationOf(r)>=6&&arm==="review");
        const verified=["r8","quorum"].includes(arm)||(arm==="review"&&generationOf(r)>=8);
        if(f.action==="refer")cell.append(node("small",t("截至此步，反证符合转人工条件。没有模拟人工判断。","Counterevidence at this step warrants referral. No human verdict is simulated."),"fb-held"));
        if(f.action==="quarantine")cell.append(node("small",verified?
          t("截至此步，独立证据未满足正式或仅限本例的判定条件。","Evidence so far meets neither the verified nor the case-only decision requirements."):
          t("核验不足且至少两组历史高一致来源反对，暂缓判定。","Validation failed with at least two opposing high-agreement groups. Verdict suspended."),"fb-held"));
        if(f.action==="local")cell.append(node("small",t("当前多数判定只在本例中生效，不向下游共享。","The current majority decision applies only to this case. No downstream sharing."),"fb-held"));
        if(f.action==="pending")cell.append(node("small",verified?
          t("新判断暂时只适用于本例，等待新来源或封窗复核。","The proposed verdict currently qualifies only for this case. Waiting for another source or review at close."):
          t("有异议且仅领先一票，等待新来源或封窗。","A disputed one-vote lead awaits another source or the close.")));
        if(f.action==="resume")cell.append(node("small",allVotes?
          t("总体多数重新支持已有判定，未重新发表。","Overall support has returned. No new publication."):
          t("独立支持与当前多数再次一致，未重新发表。","Independent support agrees again. No new publication.")));
        if(f.action==="suspend"){
          const count=extra.normal+extra.anomaly;
          const reason=node("small",count&&!allVotes?
            t("截至此步，已接纳补证中正常 ","Admitted additions so far, normal ")+extra.normal+t("、异常 ",", anomaly ")+extra.anomaly+
              t("。总体和补证未形成一致多数。",". No matching majority overall and among additions."):
            t("截至此步，已收来源不足以维持原多数判定。","Sources received so far no longer sustain the prior majority."),"fb-held fb-suspend");
          reason.dataset.admitted=String(count);
          cell.append(reason);
        }
        if(stable)cell.append(node("small",t("从此步起稳定正确","Stable correction starts here"),"fb-correct fb-stable"));
        if(f.invalidated?.length)cell.append(node("small",t("失效步骤 ","Invalidated ")+f.invalidated.map(n=>"#"+n).join(", "),"fb-wrong"));
        const changes=new Map((f.changes||[]).map(ch=>[ch.step,ch]));
        for(let i=f.first_step;i&&i<=f.last_step;i++){
          const step=c[arm].trace.steps[i-1],ch=changes.get(i);
          const chip=button(undefined,"step-"+arm+"-"+i,()=>trace(arm,i),"fb-step");
          chip.setAttribute("aria-pressed","false");
          const claim=ch?.claim;
          const title=["#"+i,label(step.kind),ch?.role&&label(ch.role),claim&&label(claim)].filter(Boolean);
          chip.append(node("span",title.join(" · ")));
          if(claim&&claim!=="unknown"&&claim!==c.truth&&["fact","conclusion"].includes(step.kind)){
            chip.classList.add("fb-mistake");
            chip.append(node("small",t("与真值不符","Contradicts truth")));
          }
          if(step.uses?.length)chip.append(node("small","↳ "+step.uses.map(n=>"#"+n).join(", ")));
          if(step.target)chip.append(node("small",t("指向 #","Targets #")+step.target));
          if(ch?.event_ids?.length)chip.append(node("small",t("告警 ","Alerts ")+ch.event_ids.map(id=>"#"+id).join(", ")));
          if(step.kind==="conclusion"){
            const votes=claim==="normal"?f.normal:f.anomaly,other=claim==="normal"?f.anomaly:f.normal;
            if(votes<2||votes<=other)chip.append(node("small",t("过早结论","Premature decision"),"fb-wrong"));
          }
          steps.set(arm+"-"+i,chip);
          cell.append(chip);
        }
        row.append(cell);
      }
      timeline.append(row);
    }
    out.replaceChildren(heading,hint,detail,timeline);
    if(modern)hint.before(collectionReceipt(c,observations));
    if(c.joint)hint.before(caseRisk(c,observations));
    if(c.reliability)hint.before(sourceAudit(c,observations));
  }
  return {open,clear,referenceTitle,disposition};
})();
