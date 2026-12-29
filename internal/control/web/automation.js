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
    trace_origin:["关联匿名来源","Correlate anonymous sources"],
    review_alternative:["统计无上述信号的样本","Count samples without listed indicators"]
  };
  const taskLabel=key=>tasks[key]?t(...tasks[key]):key;
  const describe=s=>s?.scenario?s.scenario+" · r"+s.revision+" / "+s.node+" · v"+s.version:t("全站","Site-wide");
  const explain=r=>{
    if(r.source==="model")return t("本机模型排序","Local model ranking");
    const why={disabled:["未启用模型","Model disabled"],timeout:["模型超时","Timeout"],busy:["模型忙","Model busy"],unavailable:["模型不可用","Unavailable"],invalid_response:["模型输出未通过校验","Invalid model output"],budget_exceeded:["超出模型预算","Model budget exceeded"],single_candidate:["仅一项可选","Single option"],invalid_config:["配置无效","Invalid configuration"],daily_limit:["已达日限额","Daily limit reached"]};
    return t("规则排序","Rule ranking")+" · "+(why[r.reason]?t(...why[r.reason]):r.reason);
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
  function reviewBody(r){
    const box=node("div",undefined,"auto-result");
    const badges=node("div",undefined,"auto-tags");
    badges.append(node("span",explain(r),"badge "+(r.source==="model"?"good":"")));
    badges.append(node("small",t("本次分析 ","Sampled ")+r.sample+t(" 条 · 留存 "," · Retained ")+r.retained+" / "+r.steps));
    box.append(badges);
    const unit={
      trace_origin:t(" 条关联会话，最多 20 条"," related sessions, capped at 20"),
      check_event_gap:t(" 条未留存事件"," events missing"),
      review_before:t(" 条通告",r.count===1?" advisory":" advisories"),review_after:t(" 条通告",r.count===1?" advisory":" advisories")
    };
    box.append(node("strong",taskLabel(r.focus)+" · "+r.count+(unit[r.focus]||t(" 条样本"," samples"))));
    if(r.sample<r.steps)box.append(node("p",t("留存缺失或超过最近 64 条样本，复核时请结合完整时间线。","Incomplete or sampled evidence. Review the full timeline."),"auto-caution"));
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
        matches.append(evidence);
      }
      box.append(matches);
    }
    if(!r.before.length&&!r.after.length)box.append(node("small",t("站点通告清单无对应项。没有匹配不能推断 0day。","No match in the site feed. This does not imply a zero-day.")));
    agentMarkers.render(box,r.signals);
    agentMarkers.chains(box,r.signals,r.sample<r.steps);
    if(r.signals.length)box.append(node("code",r.signals.join(" · ")));
    box.append(node("small",t("建议复核顺序","Suggested order"),"muted"),node("p",r.tasks.map(taskLabel).join("  →  ")));
    box.append(node("small",t("时间与信号重叠无法确认受影响版本、攻击成功或操作者身份。","Timing and indicators cannot establish product version, successful exploitation or identity.")));
    return box;
  }

  function manual(parent,id){
    const area=node("div",undefined,"auto-manual");
    const hint=node("small",t("使用中心保存的通告清单和最近 64 条留存事件。仅向已配置的本机模型发送枚举标签。","Uses the site feed and up to 64 retained events. Only fixed labels reach a configured loopback model."));
    const result=node("div");result.setAttribute("role","status");
    const run=btn(t("运行 AI 辅助复核","Run assisted review"),async()=>{
      if(!siteAdministrator()||state.selected!==id||state.tab!=="sessions")return;
      run.disabled=true;run.setAttribute("aria-busy","true");
      result.textContent=t("正在核对…","Reviewing…");
      try{
        const r=await json("/api/v1/sessions/"+encodeURIComponent(id)+"/review",{method:"POST",body:'{"confirm":true}'});
        if(parent.isConnected&&state.selected===id&&r.session===id)result.replaceChildren(reviewBody(r));
      }catch(e){result.textContent=e.message;}
      finally{run.disabled=false;run.removeAttribute("aria-busy");}
    },"","manual");
    area.append(run,hint,result);parent.append(area);
  }

  let epoch=0,seq=0,interval,view,scopes=[],draft,feed,base=0,saving=false,dirty=false;
  const active=()=>!!state.token&&siteAdministrator()&&state.tab==="automation"&&!root.hidden;
  function leave(){
    ++epoch;++seq;clearInterval(interval);
    root.querySelector("dialog[open]")?.close();
    root.replaceChildren();
    view=draft=feed=undefined;scopes=[];dirty=saving=false;
  }
  function snapshot(){
    const version=view.rule.version;
    base=version;draft=JSON.parse(JSON.stringify(view.rule.config));
    if(!draft.task)draft.task="auto";
    dirty=false;feed=undefined;
  }
  function setDirty(){dirty=true;stateLine();}
  function notice(text="",bad=false){
    const n=$("auto-notice");if(!n)return;
    n.textContent=text;n.hidden=!text;n.classList.toggle("error",bad);
  }
  function stateLine(){
    if(!view||!$("auto-state"))return;
    libraryLine();learningLine();
    const r=view.rule,enabled=r.config.enabled,live=enabled&&view.scope_current&&!view.failed;
    const title=!enabled?t("未启用","Off"):!view.scope_current?t("需重新绑定","Rebind scope"):view.failed?t("重试中","Retrying"):view.busy?t("执行中","Processing"):t("监测中","Monitoring");
    const badge=node("span",title,"badge "+(live?"good":enabled?"warn":""));
    const last=enabled&&view.last_check?fmtTime(view.last_check):"—";
    $("auto-state").replaceChildren(badge,node("span","v"+r.version+" · "+describe(r.config.scope)),node("small",t("最近检查 ","Last check ")+last+" · "+t("进度 #","Cursor #")+r.cursor));
    $("auto-model").textContent=view.model_configured?t("已配置本机模型 · 每日上限 ","Local model configured · Daily cap ")+view.daily_limit:t("未配置本机模型 · 使用规则排序","No model configured · Rule ranking");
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
    const priority=field("action",["auto","trace_origin","review_automation","review_anomaly","check_event_gap"].map(key=>[key,taskLabel(key)]),draft.task);
    priority.onchange=()=>{draft.task=priority.value;setDirty();};
    const cooldown=field("cooldown",[[0,t("逐条处理","Every event")],[60,t("1 分钟","1 minute")],[300,t("5 分钟","5 minutes")],[900,t("15 分钟","15 minutes")]],String(draft.cooldown));
    cooldown.onchange=()=>{draft.cooldown=+cooldown.value;setDirty();};
    pane.append(label(t("执行的只读任务","Read-only task"),priority),label(t("同会话、同触发条件的冷却时间","Cooldown by session and trigger"),cooldown),
      check(t("允许本机 AI 排序","Allow local AI ranking"),"assist",draft.assist,v=>{draft.assist=v;setDirty();}),
      tag(node("small"),"model"));
    const meta=node("details",undefined,"auto-feed");
    meta.append(tag(node("summary"),"feed-count"));
    const file=tag(node("input"),"file");file.type="file";file.accept="application/json,.json";
    const info=node("p",t("单独保存到控制中心，供自动任务和手动复核共用。仅导入已核实的公开通告摘要，每项 2–5 个标记，最多 500 项、256 KiB。与会话页临时清单分开。","Persist verified public metadata on the hub for automatic and manual reviews. Separate from the temporary session feed. Up to 500 entries, 2–5 indicators each, 256 KiB."));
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
    const bottom=node("div",undefined,"auto-buttons");
    bottom.append(btn(t("重新载入","Reload"),()=>refresh(true),"","restore"),btn(t("核对变更","Review changes"),confirmSave,"primary","save"));
    pane.append(meta,bottom);
    return pane;
  }
  function confirmSave(){
    if(saving||!dirty||base!==view.rule.version)return;
    const modal=node("dialog",undefined,"auto-confirm");
    const title=draft.enabled?t("确认启用自动研判","Enable automatic review"):t("保存为停用状态","Save with automation off");
    modal.setAttribute("aria-label",title);
    modal.append(node("h2",title),node("p",describe(draft.scope)+" · "+taskLabel(draft.task)),
      node("p",draft.triggers.map(k=>t(...triggers[k])).join(" · ")+" / "+draft.cooldown+"s"),
      node("p",draft.assist?t("允许向本机已配置的模型提交固定类别。","Allow fixed categories to reach the configured local model."):t("仅使用规则排序。","Use rule-based ranking only.")),
      node("p",t("每次保存从新的事件序号开始，不补跑历史或旧规则尚未处理的记录。任务只读，不执行封禁或修改部署。","Saving starts at the new event watermark. Historical and pending events are skipped. Reviews cannot block traffic or deploy changes.")));
    if(feed!==undefined)modal.append(node("p",t("替换持久化通告清单，保存条数 ","Replace saved advisory feed with entries ")+feed.length,"auto-caution"));
    const page=epoch;
    const submit=btn(t("确认保存","Confirm save"),async()=>{
      if(!active()||page!==epoch||saving)return;
      const input={confirm:true,expected:base,config:draft,advisories:feed};
      saving=true;submit.disabled=true;
      submit.setAttribute("aria-busy","true");
      try{
        await json("/api/v1/automation",{method:"PUT",body:JSON.stringify(input)});
        if(!active()||page!==epoch)return;
        dirty=false;modal.close();
        await refresh(true);
      }catch(e){
        if(active()&&page===epoch){modal.close();notice(e.message,true);}
      }finally{if(page===epoch){saving=false;stateLine();}}
    },"primary","confirm");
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
    const signature=rows.map(r=>r.sequence).join(",");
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
      detail.append(summary,reviewBody(r.result),node("small",t("触发事件 ","Event ")+r.event,"mono"),actions);box.append(detail);
    }
  }
  function build(){
    if(!active()||!view)return;
    const expanded=[...root.querySelectorAll(".auto-library[open]")].map(d=>d.id);
    root.replaceChildren();
    const banner=node("div",undefined,"auto-bar");
    banner.append(tag(node("div"),"state"),btn(t("查看场景分配","View assignments"),()=>openTab("scenarios"),"text-button"));
    const right=node("section",undefined,"panel auto-log");
    const top=node("div",undefined,"section-heading");
    top.append(node("h2",t("最近任务","Recent reviews")),tag(node("small"),"size"));
    right.append(top,tag(node("div"),"list"));
    const group=node("div",undefined,"auto-layout");group.append(edit(),right);
    const msg=tag(node("p",undefined,"notice"),"notice");msg.hidden=true;msg.setAttribute("role","status");
    root.append(banner,msg);
    const modules=node("div",undefined,"review-modules");
    if(view.library)modules.append(ruleLibrary());
    if(view.learning)modules.append(learningPanel());
    if(modules.childElementCount)root.append(modules);
    root.append(group);
    stateLine();runs();
    for(const id of expanded)if($(id))$(id).open=true;
  }
  async function refresh(rebuild=false){
    if(!active())return;
    const request=++seq,page=epoch;
    try{
      const [status,deployments]=await Promise.all([json("/api/v1/automation"),rebuild||!view?json("/api/v1/scenario-deployments"):null]);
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
    leave();if(!active())return;
    root.append(node("p",t("正在载入规则…","Loading rule…"),"muted"));
    interval=setInterval(()=>{if(active()&&!document.hidden&&!saving&&!root.querySelector("dialog[open]"))refresh();},5000);
    await refresh(true);
  }
  $("scenario-review-link").onclick=()=>openTab("automation");
  window.addEventListener("sahara:language",()=>{if(active()&&view)build();if(state.tab==="sessions")sessionHits(selectedHits);});
  return {open,leave,manual,refresh,sessionHits};
})();
