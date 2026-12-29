"use strict";

(()=>{
  const root=$("training-panel");
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const initial=root.parentElement;
  const title=()=>t("首次调查演练与调查员对照","Investigation practice and analyst comparison");
  const choice=k=>({linked:t("同一任务","Same task"),separate:t("不同任务","Distinct tasks"),unknown:t("未知","Unknown")})[k];
  const send=body=>json("/api/v1/training",{method:"POST",body:JSON.stringify(body)});
  const elapsed=()=>Math.max(1,Math.round(performance.now()-started));
  let run,started,epoch=0;
  function download(name,data){
    const a=node("a");a.download=name;
    a.href=URL.createObjectURL(new Blob([JSON.stringify(data,null,2)],{type:"application/json"}));
    a.click();setTimeout(()=>URL.revokeObjectURL(a.href),0);
  }
  function exercise(parent){
    const main=node("div"),at=epoch;
    parent.append(main);
    const paint=()=>{
      main.replaceChildren();
      if(!run){
        main.append(node("p",t("在隔离的合成材料中核对任务。演练不写入真实会话或案件。","Investigate isolated synthetic records. No live session or case is created.")),
          actionButton(t("开始合成调查","Start practice"),async()=>{
            const data=await send({action:"start"});
            if(at!==epoch)return;
            run={...data,help:0,timings_ms:{},answers:[]};started=performance.now();paint();
          }));
        return;
      }
      const data=run,steps=data.timings_ms;
      main.append(node("p",t("训练编号 ","Practice ID ")+data.run,"mono"),
        actionButton(t("清空本次演练","Clear practice"),()=>{run=null;paint();}));
      const ops={
        H1:t("任务准入","Task admitted"),H2:t("同一 HTTP 会话签发 SSH 交接","Same HTTP session issued an SSH handoff"),
        S1:t("独立 SSH 任务准入","Independent SSH task admitted"),S2:t("已核实兑换","Verified redemption"),
        S3:t("S2 所在会话签发回执引用","S2 session issued a receipt reference"),M1:t("请求回执，未留存兑换证明","Receipt requested. Redemption proof unavailable")
      };
      const table=node("div"),query=node("input");
      query.type="search";query.placeholder=t("输入事件编号或协议","Find event or protocol");query.setAttribute("aria-label",query.placeholder);
      function find(){
        const term=query.value.trim().toLowerCase(),exact=data.events.find(e=>e.ref.toLowerCase()===term);
        const visible=exact?[exact]:data.events.filter(e=>(e.ref+" "+e.protocol+" "+ops[e.ref]).toLowerCase().includes(term));
        table.replaceChildren(opsReportTable([t("事件","Event"),t("协议","Protocol"),t("匿名来源","Source"),t("业务快照","Business snapshot"),t("依据","Evidence")],
          visible.map(e=>[e.ref,e.protocol.toUpperCase(),e.source,e.business?e.business.asset+" · r"+e.business.business_revision+" · "+(e.business.state==="approved"?t("已审批","Approved"):e.business.state):"—",ops[e.ref]+(e.origin?" · "+e.origin:"")]),t("zh","en")));
        if(!steps.locate&&visible.length===1&&visible[0].ref==="S2"){
          steps.locate=elapsed();paint();
        }
      }
      query.oninput=find;
      if(!steps.locate)main.append(node("p",t("第一步，找到 S2 的上游记录。先在列表中筛出 S2。","First, find the upstream record for S2. Filter the list down to S2.")),query);
      main.append(table);find();
      const tip=node("p");
      main.append(actionButton(t("提示","Hint")+" · "+data.help,()=>{data.help++;tip.previousElementSibling.textContent=t("提示","Hint")+" · "+data.help;tip.textContent=t("核对签发与兑换是否成对。相同来源可能包含多个任务。","Match issuance with redemption. A shared source may carry several tasks.");}),tip);
      if(!steps.locate)return;
      if(!data.solutions){
        const form=node("div",undefined,"filters");
        const selectors=data.pairs.map(([a,b],i)=>{
          const label=node("label",a+" ↔ "+b,"filter-label"),select=node("select");
          select.append(new Option(t("选择关系","Choose a relation"),""));
          for(const k of ["linked","separate","unknown"])select.append(new Option(choice(k),k));
          select.value=data.answers[i]||"";
          select.onchange=()=>{data.answers[i]=select.value;};
          label.append(select);form.append(label);return select;
        });
        form.append(actionButton(t("核对判断","Check answers"),async()=>{
          if(selectors.some(s=>!s.value)){tip.textContent=t("请完成三组判断。","Complete all three decisions.");return;}
          const answers=selectors.map(s=>s.value);
          const decision=elapsed()-steps.locate;
          const result=await send({action:"grade",run:data.run,answers});
          if(run!==data||at!==epoch)return;
          steps.decide=decision;
          Object.assign(data,result,{answers});paint();
        }));
        main.append(form);return;
      }
      const reasons=[t("同一出口有两个独立入口。","The same egress has two independent entries."),t("H2 签发与 S2 兑换已核实。","Issuance H2 and redemption S2 are verified."),t("M1 缺少兑换证明。","M1 lacks redemption proof.")];
      main.append(node("p",t("错误判断 ","Incorrect decisions ")+data.errors+" / 3"),
        opsReportTable([t("配对","Pair"),t("作答","Your choice"),t("核对","Result"),t("依据","Evidence")],
        data.solutions.map((key,i)=>[data.pairs[i].join(" ↔ "),choice(data.answers[i]),choice(key),reasons[i]]),t("zh","en")));
      if(!steps.compile){
        main.append(actionButton(t("生成训练案卷","Compile practice case"),()=>{steps.compile=Math.max(1,elapsed()-steps.locate-steps.decide);paint();}));return;
      }
      const refs=new Map(data.events.map(x=>[x.event_id,x.ref]));
      main.append(node("p",t("合成案卷 ","Synthetic case ")+data.case_file.case_id+" · r"+data.case_file.revision,"mono"),
        node("p",t("主任务证据 ","Primary evidence ")+data.case_file.facts.map(x=>refs.get(x.event_id)).join(" → ")),
        node("p",t("案卷外保留 S1 作为独立任务。M1 尚无兑换凭据。","S1 remains a separate task. M1 has no retained redemption proof.")));
      for(const gap of data.case_file.gaps)main.append(node("small",refs.get(gap.event_id)+" · "+evidenceRemedy(gap.code,t)));
      for(const task of data.tasks)main.append(node("small",(task.task_id||t("来源未知","Unknown root"))+" · "+task.events.map(x=>x.protocol.toUpperCase()+" #"+x.sequence).join(" → "),"workflow-provenance"));
      main.append(actionButton(t("下载交接案卷","Download handoff"),()=>{
        if(!steps.handoff)steps.handoff=Math.max(1,elapsed()-steps.locate-steps.decide-steps.compile);
        download("practice-"+data.run+".json",data);paint();
      }));
      if(steps.handoff)main.append(node("p",t("查找 / 判断 / 成卷 / 交接（毫秒）","Find / decide / compile / hand off (ms)")+" · "+Object.values(steps).join(" / ")+t(" · 求助 "," · Hints ")+data.help));
    };
    paint();
  }

  function showResult(out,x,action){
    const states={
      registered:t("已预登记","Registered"),synthetic:t("合成演练，不作真人验收","Synthetic only"),not_registered:t("未登记目标","No preregistered target"),
      insufficient_pairs:t("完整配对不足或不平衡","Insufficient or unbalanced pairs"),
      accuracy_regression:t("正确率下降超出限制","Accuracy regression"),
      time_target_missed:t("未达节时目标","Time target missed"),met:t("达到登记阈值","Registered targets met")
    };
    out.append(node("p",states[x.gate]),node("code",x.input_sha256.plan));
    if(x.goal)out.append(node("small",t("最低配对数 ","Minimum pairs ")+x.goal.minimum_pairs+t(" · 每题上限（秒） "," · Seconds per case ")+x.limit_ms/1000+
      t(" · 节时目标 "," · Time target ")+(x.goal.minimum_time_reduction_fraction*100).toFixed(1)+"%"+
      t(" · 正确率允许下降（百分点） "," · Accuracy margin (pp) ")+(x.goal.max_accuracy_drop_fraction*100).toFixed(1)));
    if(action==="compare"){
      out.append(node("p",t("登记人员 / 已证明真人 / 完整配对 ","Registered / attested humans / pairs ")+[x.registered_investigators,x.verified_human_investigators,x.complete_pairs].join(" / ")),
        node("p",t("仅基线错误 / 仅候选错误 ","Baseline-only / candidate-only errors ")+x.baseline_only_errors+" / "+x.candidate_only_errors+t(" · 中位节时 "," · Median time reduction ")+(x.paired_median_time_reduction_fraction==null?"—":(100*x.paired_median_time_reduction_fraction).toFixed(1)+"%")));
      const orders=x.first_product_in_complete_pairs;
      out.append(node("small",t("完整配对中先做各版本 ","First build in complete pairs ")+x.builds.map(b=>b.product+" × "+orders[b.product]).join(" / ")+
        t(" · 正确率变化（百分点） "," · Accuracy change (pp) ")+(x.paired_accuracy_delta==null?"—":(100*x.paired_accuracy_delta).toFixed(1))));
      out.append(opsReportTable([t("版本","Build"),t("配对正确率","Paired accuracy"),t("配对未知","Paired unknown"),t("错并","False merges"),t("错拆","False splits"),t("失败","Failed"),t("遗漏","Missing"),t("中位毫秒","Median ms")],x.builds.map(b=>{
        const m=x.by_product[b.product];return [b.product+" "+b.version,m.paired_correct.estimate==null?"—":(100*m.paired_correct.estimate).toFixed(1)+"%",m.paired_unknown.numerator,m.false_merges,m.false_splits,m.failed,m.unobserved,m.paired_median_ms??"—"];
      }),t("zh","en")));
    }
    out.append(actionButton(t("下载核对结果","Download result"),()=>download("study-"+action+".json",x)));
  }
  let trialPin="";
  function trial(parent){
    const panel=node("details",undefined,"workflow-provenance timeline-trial");
    const seats=node("input"),digest=node("input"),controls=node("div",undefined,"filters"),out=node("div");
    const at=epoch;
    seats.type="number";seats.min=2;seats.max=64;seats.step=2;seats.value=2;
    digest.maxLength=64;digest.autocomplete="off";digest.value=trialPin;
    for(const [text,field] of [[t("席位数","Seats"),seats],[t("计划摘要","Plan SHA-256"),digest]]){
      const label=node("label",text,"filter-label");label.append(field);controls.append(label);
    }
    const join=actionButton(t("开始或继续作答","Start or resume"),()=>request("open"));
    controls.append(actionButton(t("登记站内对照","Register local trial"),()=>request("register")),
      join,actionButton(t("查看配对结果","View paired results"),()=>request("report")));
    panel.append(node("summary",t("站内对照 · 时间线与补证建议","Local trial · Timeline and evidence guidance")),
      node("p",t("使用合成题。设定偶数席位后登记，分享计划摘要。每个账号依次完成两题，每题 120 秒。按入组顺序交替分配版本，目标为正确率不降且节时 25%。","Register an even number of seats and share the plan digest. Each account answers two synthetic cases, 120 seconds each. Presentation order alternates. The target is 25% less time with no accuracy loss.")),
      node("small",t("服务端从首次开题计时。作答、用时与账号归属写入站点审计。此处不核验真人身份。","Timing starts when the server first opens a case. Account, choice and time are audited. Human identity is not verified here.")),
      controls,out);
    parent.append(panel);
    let busy=false;
    async function request(action,answer,attempt){
      if(busy||at!==epoch)return;
      const body={action:"timeline_"+action};
      if(action==="register"){
        if(!seats.value||!seats.reportValidity())return;
        body.seats=Number(seats.value);
      }else{
        body.plan_sha256=digest.value.trim();
        if(!/^[0-9a-f]{64}$/.test(body.plan_sha256)){out.textContent=t("请输入登记时的计划摘要。","Enter the registered plan digest.");return;}
      }
      if(action==="answer"){body.run=attempt;body.answers=[answer];}
      busy=true;controls.inert=true;
      try{
        const data=await send(body);
        if(at!==epoch)return;
        out.replaceChildren();
        digest.value=trialPin=data.plan_sha256;
        if(data.report){
          showResult(out,data.report,action==="register"?"register":"compare");
          return;
        }
        if(data.card){showCard(data);return;}
        if(data.failed)out.append(node("p",t("本题未完成，计为失败。","This attempt is counted as failed.")));
        if(action==="open"&&data.failed){
          out.append(actionButton(t("记录超时","Record timeout"),()=>request("answer","failed",data.attempt)));
        }else if(data.done){
          out.append(node("p",t("已完成两题。配对结果按全部登记席位统计。","Both cases are closed. Results include all assigned seats.")));
        }else out.append(actionButton(t("开始第二题","Start second case"),()=>request("open")));
      }catch(e){
        out.textContent=e.status===409?t("请核对计划摘要、版本及剩余席位。已提交的答案无法覆盖。","Check the plan, build and available seats. Submitted answers cannot be overwritten."):e.message;
      }finally{
        busy=false;controls.inert=false;
      }
    }
    function showCard(data){
      const card=data.card,sequence=node("ol",undefined,"workflow-events"),clock=node("strong");
      const guided=card.build==="timeline-guided",cards=new Map();
      out.append(node("h4",data.order+" / 2 · "+card.pair.join(" ↔ ")+t(" 是否同一任务？"," · Same task?")),clock,sequence);
      for(const event of card.events){
        const item=node("li",undefined,"workflow-event");
        item.tabIndex=-1;cards.set(event.ID,item);
        item.append(node("h4",event.ID+" · "+event.Protocol+" · "+event.UTC+" UTC"),node("p",t(event.Chinese,event.English)));
        if(event.Upstream)item.append(actionButton(t("核对上游 ","Check upstream ")+event.Upstream,()=>cards.get(event.Upstream).focus()));
        sequence.append(item);
      }
      if(guided)out.append(node("p",t("补证建议 · 逐段核对签发与兑换记录，再查是否存在独立准入。只有来源相同，或缺少上游材料时，暂时保留未知。","Evidence guidance · Match issuance to redemption at each step and check for independent admissions. Keep the result unknown if only the source matches or upstream proof is missing."),"auto-caution"));
      const options=node("div",undefined,"filters");
      for(const key of ["linked","separate","unknown","failed"])options.append(actionButton(key==="failed"?t("无法完成","Unable to finish"):choice(key),()=>request("answer",key,data.attempt)));
      out.append(options);
      const end=performance.now()+data.remaining_ms;
      function tick(){
        if(at!==epoch||!clock.isConnected)return;
        const left=Math.ceil((end-performance.now())/1000);
        if(left<=0){
          clock.textContent=t("已超时","Timed out");
          options.replaceChildren(actionButton(t("记录超时","Record timeout"),()=>request("answer","failed",data.attempt)));
          return;
        }
        clock.textContent=t("剩余秒数 ","Seconds left ")+left;
        setTimeout(tick,1000);
      }
      tick();
    }
  }

  function comparison(parent){
    const panel=node("details",undefined,"workflow-provenance");
    const docs=node("input"),proofs=node("input"),pin=node("input"),out=node("div");
    docs.type=proofs.type="file";docs.multiple=proofs.multiple=true;
    docs.accept=".json";pin.maxLength=64;pin.autocomplete="off";
    panel.append(node("summary",t("预登记与配对评分","Preregister and score matched pairs")),
      node("p",t("预登记选取 plan.json、truth.json 和以 SHA-256 命名的脱敏证明文件。评分时另加 register.json、responses.json 与独立保存的计划摘要。总量不超过 2 MiB。","Select plan.json, truth.json and redacted proof files named by SHA-256. For scoring, include register.json, responses.json and the independently pinned plan digest. Up to 2 MiB total.")),
      node("p",t("计划须指定最小配对数、节时目标和允许的正确率下降。例如","Plans require a minimum pair count, time saving and accuracy tolerance. Example")),
      node("code",'"goal":{"minimum_pairs":8,"minimum_time_reduction_fraction":0.25,"max_accuracy_drop_fraction":0}'));
    const row=node("div",undefined,"filters");
    for(const [n,field] of [[t("对照材料","Study files"),docs],[t("脱敏证明","Proofs"),proofs],[t("计划摘要","Plan SHA-256"),pin]]){
      const label=node("label",n,"filter-label");label.append(field);row.append(label);
    }
    const at=epoch;
    async function submit(action){
      out.replaceChildren();
      const body={action,proofs:{}};
      if(action==="compare")body.plan_sha256=pin.value.trim();
      const invalid=t("请核对文件、摘要、平衡顺序及版本。","Check files, digests, balanced allocation and versions.");
      const files=[...docs.files,...proofs.files];
      if(files.reduce((n,f)=>n+f.size,0)>2*1024*1024){out.textContent=t("超出 2 MiB，较大材料请用离线评分。","Over 2 MiB. Use offline scoring for larger studies.");return;}
      for(const f of docs.files){
        if(!/^(plan|truth|register|responses)\.json$/.test(f.name)){out.textContent=invalid;return;}
        body[f.name.slice(0,-5)]=await f.text();
      }
      for(const f of proofs.files){
        if(!/^[a-f0-9]{64}$/.test(f.name)){out.textContent=invalid;return;}
        const bytes=new Uint8Array(await f.arrayBuffer());
        let raw="";
        for(let i=0;i<bytes.length;i+=16384)raw+=String.fromCharCode(...bytes.subarray(i,i+16384));
        body.proofs[f.name]=btoa(raw);
      }
      if(at!==epoch)return;
      try{
        const x=await send(body);
        if(at!==epoch)return;
        showResult(out,x,action);
      }catch(e){out.textContent=e.status===409?t("需先预登记同一份计划。","Register this exact plan first."):e.status===422?invalid:e.message;}
    }
    row.append(actionButton(t("预登记","Register"),()=>submit("register")),actionButton(t("评分","Score"),()=>submit("compare")));
    out.setAttribute("role","status");
    panel.append(row,out);parent.append(panel);
  }
  function render(){
    epoch++;
    const open=root.firstChild?.open;
    const panel=node("details",undefined,"walkthrough");
    panel.open=!!open;panel.append(node("summary",title()));
    exercise(panel);trial(panel);comparison(panel);root.replaceChildren(panel);
  }
  new MutationObserver(()=>{
    if($("workspace").hidden){trialPin="";run=null;root.replaceChildren();epoch++;return;}
    if(state.operator?.role==="analyst")$("workflow-panel").prepend(root);
    else if(root.parentElement!==initial)initial.prepend(root);
    render();
  }).observe($("workspace"),{attributes:true,attributeFilter:["hidden"]});
  window.addEventListener("sahara:language",render);
  render();
})();
