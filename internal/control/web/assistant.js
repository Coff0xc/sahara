"use strict";

// Threads stay in this authenticated document. Responses use textContent
// exclusively. Trusted action descriptors are built by the skill handlers.
const saharaAssistant=(()=>{
  const panel=$("assistant-panel"), log=$("ask-log"), input=$("ask-input"), side=$("ask-history");
  // Add the local workspace without changing any role's landing page or data grants.
  for(const role of Object.values(operatorRoles))role.tabs.push("assistant");
  const visible=()=>!!state.token&&state.tab==="assistant"&&!panel.hidden&&operatorTabAllowed("assistant");
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const skills=assistantSkills,harness=assistantHarness;
  const fresh=()=>({messages:[],context:{},draft:""});
  let current=fresh(),threads=[current],view="chat",sequence=0,busy=false,previous;
  const usable=a=>[a.skill,a.requires,a.kind==="follow"?"session-review":null]
    .every(id=>!id||skills.enabled(skills.lookup(id)));
  const action=(label,fn,cls="")=>{
    const b=node("button",label,cls);
    b.type="button";
    b.onclick=fn;
    return b;
  };
  const status=text=>{$("ask-status").textContent=text;};
  const mode=node("select"), modelLabel=node("small"), modelBar=node("div",undefined,"ask-model");
  mode.id="ask-mode";
  mode.append(new Option("","ai"),new Option("","manual"));
  const ai=()=>mode.value==="ai";
  let config={},checking=false,configRequest=0,controller;
  const retry=action("",loadModel,"text-button");
  const auditButton=()=>action(t("查看模型调用审计","View model call audit"),()=>navigate({kind:"page",tab:"model-access"}),"ask-audit text-button");
  retry.id="ask-model-refresh";
  modelLabel.id="ask-model-status";
  modelLabel.setAttribute("role","status");
  modelBar.append(mode,modelLabel,retry);
  $("ask-form").prepend(modelBar);
  mode.onchange=()=>{view="chat";draw();input.focus();};
  async function loadModel(background=false){
    if(!visible()||busy)return;
    const ticket=++configRequest, scope=workspaceEntry.read();
    checking=background!==true;controls();
    let result;
    try{
      result=await json("/api/v1/assistant/model",{redirect:"error"});
      if(typeof result?.configured!=="boolean"||result.configured&&(!Array.isArray(result.skills)||typeof result.model!=="string"||!result.model.trim()))throw Error("model");
    }catch(err){result={error:err.status||true};}
    if(ticket!==configRequest||!scope.current()||!visible())return;
    config=result;checking=false;
    if(!busy&&ai()&&view==="chat"&&!current.messages.length)draw();else controls();
  }
  function modelStatus(){
    if(checking)return t("正在检查模型…","Checking model…");
    if(config.error===403)return t("此角色无模型权限","Model access denied");
    if(config.error)return t("无法读取模型配置","Model settings unavailable");
    if(!config.configured)return t("未配置本机模型","Local model not configured");
    if(!harness.settings().tools)return t("本地工具已关闭","Local tools disabled");
    return config.model+" · "+harness.candidates(config).length+t(" 项只读技能"," read-only skills")+" · "+modelServiceText(config.service);
  }
  function controls(){
    const button=$("ask-sahara");
    button.title=t("打开运维助手","Open assistant")+" (Alt J)";
    button.setAttribute("aria-label",button.title);
    button.querySelector("span").textContent=t("运维助手","Assistant");
    $("ask-title").textContent=ai()?t("本机研判","Local analysis"):t("手动查询","Manual query");
    $("ask-new").textContent=t("＋ 新对话","+ New");
    $("ask-library").textContent=view==="skills"?t("返回对话","Back to chat"):t("技能库","Skills");
    $("ask-library").setAttribute("aria-pressed",String(view==="skills"));
    $("ask-settings").textContent=view==="settings"?t("返回对话","Back to chat"):t("运行与工具","Run & tools");
    $("ask-settings").setAttribute("aria-pressed",String(view==="settings"));
    $("ask-settings").disabled=busy;
    $("ask-clear").textContent=t("清空","Clear");
    $("ask-close").textContent=t("返回工作台","Return");
    mode.options[0].textContent=t("本机 AI","Local AI");
    mode.options[1].textContent=t("手动技能","Manual");
    mode.setAttribute("aria-label",t("运行方式","Run mode"));
    mode.disabled=busy;
    retry.textContent=t("重查","Recheck");
    retry.disabled=busy||checking;
    retry.hidden=!ai();
    modelLabel.textContent=ai()?modelStatus():t("仅执行本地技能，不调用模型","Local skills only. No model calls.");
    $("ask-limits").textContent=ai()?t("本机模型接收问题和本轮、上轮统计。勿输入身份、业务原文或密钥。/ 指令仅手动查询。","Local AI receives your question and current and prior counts. Omit personal data, raw records and secrets. / runs manually."):
      t("仅本页内存 · 退出后清空。请勿输入密码或密钥。","Page memory only. Cleared on sign-out. Keep secrets out of chat.");
    input.placeholder=ai()?t("描述要核对的问题，最多 300 字。输入 / 选择手动技能","Ask a question in up to 300 characters. Use / for manual skills"):t("描述目标，或输入 / 查看技能","Describe your goal or enter / for skills");
    input.setAttribute("aria-label",t("向助手提问","Ask the assistant"));
    $("ask-send").textContent=busy?t("停止","Stop"):t("发送 ↑","Send ↑");
    input.required=!busy;
    input.readOnly=busy;
    log.setAttribute("aria-busy",String(busy));
    const target=current.context.session?.id;
    status(busy?t("正在核对…","Checking…"):target?t("会话 ","Session ")+target:t("Enter 发送 · Shift + Enter 换行","Enter to send · Shift + Enter for a new line"));
    $("ask-library").disabled=busy;
  }
  const bottom=()=>{log.scrollTop=log.scrollHeight;};
  function stop(){
    sequence++;
    controller?.abort();
    controller=undefined;
    if(busy&&current.messages.at(-1)?.user){
      current.messages.at(-1).stopped=true;
    }
    busy=false;
    if(visible())draw();
  }
  function switchTo(thread){
    stop();view="chat";
    current.draft=input.value;
    current=thread;
    input.value=current.draft;
    draw();
    input.focus();
  }
  function create(){
    if(!current.context.session&&!current.messages.length&&!input.value.trim()){view="chat";draw();input.focus();return;}
    const thread=fresh();
    threads.unshift(thread);threads=threads.slice(0,8);
    switchTo(thread);
  }
  function clear(logout=true){
    if(logout){harness.reset();previous=undefined;config={};configRequest++;checking=false;mode.value="ai";}
    view="chat";
    threads=[current=fresh()];
    stop();
    input.value="";
    log.replaceChildren();side.replaceChildren();
  }
  function drawSide(){
    side.replaceChildren(node("small",t("本次登录","This sign-in")));
    for(const thread of threads){
      const title=thread.messages.find(m=>m.user)?.text||t("新对话","New chat");
      const b=action(title.slice(0,32),()=>switchTo(thread));
      b.setAttribute("aria-pressed",String(thread===current));
      side.append(b);
    }
    const limits=harness.settings();
    side.append(node("small",t("本次运行上限","Run limits")));
    side.append(action(t(limits.steps+" 步 · "+limits.requests+" 次查询",limits.steps+" steps · "+limits.requests+" reads"),()=>{if(!busy){view="settings";draw();}}));
  }
  function intro(){
    const welcome=node("div",undefined,"ask-welcome");
    const mark=node("img");mark.src="/assets/mark.svg";mark.alt="";
    welcome.append(mark,node("h3",t("今天要查什么？","What would you like to check?")),
      node("p",ai()?t("本机模型规划只读查询，依据实际结果给出带引用的研判。","The local model plans read-only queries and cites the results in its assessment."):
        t("按技能查询、分析会话或准备编排草稿。","Run a skill, inspect a session or prepare a swarm draft.")));
    const choices=node("div",undefined,"ask-choices");
    const options=ai()?(checking?[]:harness.candidates(config)):skills.available();
    const order=["site-health","session-review","swarm-plan","source-correlation","alert-review","operations-report","audit-review"];
    const ordered=order.map(id=>options.find(s=>s.id===id)).filter(Boolean);
    for(const s of [...new Set([...ordered,...options])].slice(0,4)){
      const b=action("",()=>ai()?ask(s.example()):ask("/"+s.id+" "+s.example()));
      b.append(node("strong",s.title()),node("span",s.example()));
      choices.append(b);
    }
    if(ai()&&!options.length){
      welcome.querySelector("p").textContent=checking?modelStatus():modelStatus()+t("。可检查配置和技能开关，或选择手动查询。",". Check settings and skills, or select manual queries.");
      if(!checking&&operatorTabAllowed("model-access"))choices.append(auditButton());
      if(!checking)choices.append(action(t("使用手动技能","Use manual skills"),()=>{mode.value="manual";mode.onchange();}));
    }else if(!options.length&&skills.permitted().length){
      welcome.querySelector("p").textContent=t("全部技能已停用。可在技能库中重新启用。","All skills are off. Enable them in Skills.");
    }else if(!options.length){
      welcome.querySelector("p").textContent=t("本角色可通过页面名称进入已授权的工作台。","Open authorized workspaces by name.");
      for(const tab of document.querySelectorAll(".nav-button:not([hidden])")){
        if(tab.disabled||tab.dataset.tab==="assistant"||!operatorTabAllowed(tab.dataset.tab))continue;
        const zh=workspaceTitles[tab.dataset.tab];
        choices.append(action(t(zh,englishUI[zh]||zh),()=>navigate({kind:"page",tab:tab.dataset.tab})));
      }
    }
    welcome.append(choices);
    log.append(welcome);
  }
  function guidance(skill){
    const wrap=node("details",undefined,"ask-help");
    wrap.append(node("summary",t("操作依据","Skill guidance")+" · "+skill.title()));
    const body=node("p");wrap.append(body);
    wrap.ontoggle=async()=>{
      if(!wrap.open||body.textContent)return;
      try{body.textContent=await skills.guide(skill.id);}
      catch{body.textContent=t("技能说明暂时不可用。","Skill guide unavailable.");}
    };
    return wrap;
  }
  function showCatalog(){
    const permitted=skills.permitted();
    log.replaceChildren(node("h3",t("已启用技能","Enabled skills")+" · "+skills.available().length+" / "+permitted.length));
    if(!permitted.length)log.append(node("p",t("当前角色没有可用技能。","No skills for this role.")));
    for(const s of permitted){
      const item=node("article",undefined,"ask-skill");
      const use=action(s.title(),()=>{
        mode.value="manual";
        view="chat";draw();
        input.value="/"+s.id+" "+s.example();input.focus();
        input.setSelectionRange(s.id.length+2,input.value.length);
      });
      use.append(node("small","/"+s.id));
      use.disabled=!skills.enabled(s);
      const toggle=node("input");
      toggle.type="checkbox";toggle.checked=!use.disabled;
      toggle.dataset.skill=s.id;
      toggle.setAttribute("aria-label",s.title());
      toggle.onchange=()=>{
        harness.toggle(s.id,toggle.checked);
        controls();
        const top=log.scrollTop;
        showCatalog();
        log.scrollTop=top;
        log.querySelector('[data-skill="'+s.id+'"]').focus({preventScroll:true});
      };
      const label=node("label",toggle.checked?t("启用","On"):t("停用","Off"));
      label.prepend(toggle);
      item.append(label,use,node("p",s.example()),guidance(s));
      log.append(item);
    }
    log.scrollTop=0;
  }
  function numberField(label,id,value,max){
    const wrap=node("label",label);
    const field=node("input");
    Object.assign(field,{id,type:"number",min:1,max,value,required:true});
    wrap.append(field);
    return wrap;
  }
  async function showSettings(){
    const limits=harness.settings();
    const bounds=node("div",undefined,"ask-bounds");
    bounds.append(numberField(t("最多步骤","Step limit"),"ask-steps",limits.steps,5),
      numberField(t("最多查询","Request limit"),"ask-requests",limits.requests,25));
    const tools=node("input");
    tools.id="ask-tools";tools.type="checkbox";tools.checked=limits.tools;
    const label=node("label",t("本地工具","Local tools"));
    label.prepend(tools);bounds.append(label);
    const list=node("div",undefined,"ask-tools");
    log.replaceChildren(node("h3",t("运行约束 · Harness","Run limits · Harness")),bounds,
      node("p",t("手动查询最多 5 步，本机 AI 最多 4 步。每页计一次查询，模型调用另计。设置仅在本次登录生效。","Up to 5 manual steps or 4 AI steps. Each page costs one read. Model calls count separately. Settings last for this sign-in.")),
      node("h3",t("只读工具 · MCP","Read-only tools · MCP")),
      node("p",t("仅在此页面内发现和调用已启用的工具。请求只发往本站，结果进入当前对话。","Discovery and calls stay in this page. Only this site receives queries. Results appear in this chat.")),list);
    log.scrollTop=0;
    bounds.onchange=e=>{
      const field=e.target,key=field.id.slice(4);
      if(!field.reportValidity()){field.value=harness.settings()[key];return;}
      harness.configure(key,field===tools?tools.checked:field.valueAsNumber);
      controls();drawSide();
      if(field===tools)showSettings();
    };
    if(!limits.tools){list.append(node("p",t("工具已关闭。可使用手动查询。","Tools off. Manual queries remain available.")));return;}
    const response=await harness.rpc({jsonrpc:"2.0",id:1,method:"tools/list"});
    if(!list.isConnected)return;
    if(!response.result?.tools.length)list.append(node("p",t("没有可用工具，请核对权限和技能开关。","No tools available. Check access and skills.")));
    for(const tool of response.result?.tools||[]){
      const row=node("div"),title=node("strong",tool.title);
      title.append(node("small",tool.name));
      row.append(title);
      const properties=tool.inputSchema.properties;
      if(properties.days)row.append(numberField(t("天数","Days"),"ask-days",properties.days.default,properties.days.maximum));
      if(properties.target){
        const select=node("select");
        select.setAttribute("aria-label",tool.title);
        select.append(new Option(t("对话中的会话","Chat session"),"context"),new Option(t("最新会话","Latest session"),"latest"));
        select.value=current.context.session?"context":"latest";
        row.append(select);
      }
      const call=action(t("查询","Run"),()=>{
        const args={};
        if(properties.days){
          const days=$("ask-days");
          if(!days.reportValidity())return;
          args.days=days.valueAsNumber;
        }
        if(properties.target)args.target=row.querySelector("select").value;
        ask(tool.title+" · "+tool.name+" "+Object.values(args).join(" "),false,{name:tool.name,arguments:args});
      });
      call.dataset.tool=tool.name;
      call.setAttribute("aria-label",call.textContent+" · "+tool.title);
      row.append(call);
      list.append(row);
    }
  }
  function draw(){
    controls();drawSide();
    log.replaceChildren();
    if(view==="skills"){showCatalog();return;}
    if(view==="settings"){showSettings();return;}
    if(!current.messages.length)intro();
    for(const m of current.messages)bubble(m);
    if(current.messages.length)bottom();else log.scrollTop=0;
  }
  function bubble(m){
    const item=node("article",undefined,m.user?"ask-user":"ask-reply");
    if(!m.user){
      const caption=node("div",undefined,"ask-byline");
      const skill=m.skill&&skills.lookup(m.skill);
      const label=m.ai?t("AI 研判","AI assessment"):m.modelAttempt?t("未生成 AI 研判","No AI assessment"):t("手动查询","Manual query");
      caption.append(node("strong",label+(skill?" · "+skill.title():"")),node("small",m.at));
      if(m.ai)caption.append(node("small",m.calls[0].model));
      item.append(caption);
    }
    item.append(node("p",m.text));
    if(m.stopped)item.append(node("small",t("已停止，后续结果将被忽略。","Stopped. Late results will be ignored.")));
    if(m.ai){
      item.append(node("p",t("引用仅来自本轮页面汇总，未经服务端独立核验，不是服务端原始证据。模型研判仅供复核。",
        "Citations refer to this turn’s page summaries. The server has not independently verified them. They are not original server evidence. Review the assessment manually."),"ask-provenance"));
    }
    if(m.calls?.length){
      const audit=node("details",undefined,"ask-help ask-model-trace");
      audit.append(node("summary",t("模型调用","Model calls")+" · "+m.calls.length),
        node("p",m.calls.map(c=>(c.phase==="plan"?t("规划","Plan"):t("合成","Synthesis"))+" · "+c.model+" · "+c.id).join("\n")),
        node("small",t("调用编号仅用于核对调用记录。","Call IDs identify model requests only.")));
      item.append(audit);
    }
    if(m.failed&&m.results?.length)item.append(node("p",t("仅保留本轮已完成的只读查询，未自动重试。","Only completed reads from this turn are shown. No automatic retry.")));
    for(const result of m.results||[]){
      if(!skills.enabled(skills.lookup(result.skill)))continue;
      const source=node("details",undefined,"ask-help ask-fact");
      source.open=!!m.failed;
      source.dataset.skillId=result.skill;
      const label=m.citations?.includes(result.skill)?t("引用 · 本轮页面汇总","Cited · Page summary"):t("站内查询","Site read");
      source.append(node("summary",label+" · "+skills.lookup(result.skill).title()+" · "+result.skill),
        node("p",result.text),node("small",result.summary));
      item.append(source);
    }
    if(m.modelAttempt&&operatorTabAllowed("model-access"))item.append(auditButton());
    if(m.actions?.length||m.library){
      const buttons=node("div",undefined,"ask-actions");
      if(m.library)buttons.append(action(t("查看技能","Explore skills"),()=>{if(!busy){view="skills";draw();}}));
      for(const a of m.actions||[]){
        const button=action(a.label,()=>navigate(a));
        button.dataset.kind=a.kind;
        button.disabled=!usable(a);
        buttons.append(button);
      }
      item.append(buttons);
    }
    if(m.sources?.length){
      const trace=node("details",undefined,"ask-help ask-sources");
      trace.append(node("summary",(m.tool?"MCP · ":"")+t("本站查询来源","Site queries")+" · "+m.sources.length));
      trace.append(node("p",m.sources.map(x=>x.skill+" · "+x.endpoint+" · "+x.ms+" ms"+(x.error?" · "+x.error:"")).join("\n")));
      item.append(trace);
    }
    if(m.skill)item.append(guidance(skills.lookup(m.skill)));
    log.append(item);
  }
  function add(m){
    current.messages.push({...m,at:new Date().toLocaleTimeString([], {hour:"2-digit",minute:"2-digit"})});
    if(current.messages.length>40)current.messages.splice(0,2);
    draw();
  }
  async function ask(query,confirmed=false,tool=null,follow=null){
    const text=query.trim();
    if(!visible()||busy||!text)return;
    if(text.length>600||text.includes(state.token)||/(?:bearer\s+\S+|password\s*[:=]|api[_-]?key\s*[:=]|密码\s*[:：=]|密钥\s*[:：=]|-----BEGIN .*PRIVATE KEY-----)/i.test(text)){
      input.value="";status(t("请移除敏感内容，并保持在 600 字以内。","Remove sensitive text and stay within 600 characters."));return;
    }
    const model=ai()&&!tool&&!follow&&!confirmed&&!text.startsWith("/");
    if(model&&!harness.validQuestion(text)){
      status(t("请移除身份、网址和敏感内容，并限制在 300 字内。","Remove identifiers, URLs and secrets. Use at most 300 characters."));return;
    }
    if(model&&checking){status(modelStatus());return;}
    input.value=current.draft="";
    if(text==="/"||!model&&/^(?:help|技能|技能库|帮助|你好|hi|hello|你能做什么)[?？!！]*$/i.test(text)){
      view="skills";draw();return;
    }
    view="chat";
    const seq=++sequence, scope=workspaceEntry.read(), thread=current;
    const alive=()=>seq===sequence&&scope.current()&&thread===current&&visible();
    const ctx={...current.context};
    if(!model)delete ctx.facts;
    if(follow)ctx.session={id:follow.id,protocol:follow.protocol};
    busy=true;
    add({user:true,text});
    try{
      let result;
      if(model){
        ++configRequest;
        controller=new AbortController();
        if(!config.configured||!harness.candidates(config).length)
          result={failed:true,text:modelStatus()+t("。请核对模型接入和技能开关，或选择手动技能。",". Check model setup and enabled skills, or select manual skills.")};
        else result=await harness.execute(text,ctx,alive,false,current.selected,{config,progress:message=>{if(alive())status(message);},signal:controller.signal});
        result.modelAttempt=true;
      }else if(tool){
        const response=await harness.rpc({jsonrpc:"2.0",id:seq,method:"tools/call",params:tool},alive,ctx);
        const output=response.result;
        result=output?{skill:tool.name,text:output.content[0].text,sources:output._meta?.sources,tool:true,failed:output.isError}:
          {text:t("工具不可用，请检查运行设置和参数。","Tool unavailable. Check settings and arguments.")+" · "+response.error.code};
      }else result=await harness.execute(text,ctx,alive,confirmed,current.selected);
      if(alive()){
        if(!result.failed||result.readOnly){
          current.context=ctx;
          if(current.selected!==ctx.session?.id)current.selected=undefined;
        }else if(model)delete current.context.facts;
        add(result);
      }
    }catch(err){
      if(alive())add({modelAttempt:model,text:err.status===403?t("当前账号没有相应权限。","Not authorized for this operation."):t("未取得可用数据。请核对目标、连接和权限。","No verified result. Check the target, connection and permissions.")});
    }finally{
      if(alive()){
        controller=undefined;busy=false;controls();input.focus();bottom();
        if(model&&config.configured)loadModel(true);
      }
    }
  }
  async function navigate(a){
    if(!visible()||busy||(a.tab&&!operatorTabAllowed(a.tab))||!usable(a))return;
    if(a.kind==="ask")return ask(a.query);
    if(a.kind==="scenes")return sceneOperations.open();
    if(a.kind==="run-plan")return ask(a.query,a.binding);
    if(a.kind==="follow"){
      return ask("/session-review "+a.id,false,null,a);
    }
    const seq=++sequence;
    const active=()=>seq===sequence&&!!state.token&&state.tab===a.tab&&operatorTabAllowed(a.tab);
    const warn=()=>notify(t("目标或版本已变化，请重新核对。未提交操作。","Target or revision changed. Review again. No operation was submitted."),true);
    try{
      if(a.kind==="live"){$("open-live-map").click();return;}
      if(a.kind==="report"){
        Object.assign(opsReportView,{zone:"UTC",days:String(a.days),period:"",end:"",start:""});
        opsReportFilters();
      }
      await openTab(a.tab);
      if(!active())return;
      if(a.kind==="stage"&&!swarmConsole.stage(a.proposal))warn();
      if(a.kind==="review"&&!swarmConsole.inspectDraft())notify(t("当前没有待发布的草稿。","No unpublished draft."),true);
      if(a.kind==="events"){
        for(const [key,value] of Object.entries(a.filters)){
          const el=$("search-"+key);
          if(key==="from"){
            const date=new Date(value);
            el.value=new Date(date.getTime()-date.getTimezoneOffset()*60000).toISOString().slice(0,16);
          }else el.value=value;
          el.dispatchEvent(new Event("change",{bubbles:true}));
        }
        await refreshEventSearch();
      }
      if(a.kind==="policy"){
        $("policy-node").value=a.id;
        if($("policy-node").value!==a.id)return warn();
        await loadPolicy();
        if(!active()||state.policyScope!==a.id||state.policy?.version!==a.version)return warn();
        if(a.mode){
          document.querySelector('input[name="mode"][value="'+a.mode+'"]').checked=true;
          $("ttl").value=String(a.ttl);
          notify(t("仅已预填，请核对影响范围与有效期后保存。","Draft only. Review scope and duration before saving."));
        }
      }
      if(a.kind==="session"||a.kind==="contain"){
        await loadDetail(a.id,false,false);
        if(!active()||state.selected!==a.id||$("detail").hidden)return;
        if(a.kind==="contain"&&siteAdministrator()){
          $(a.release?"release-source":"contain-source").focus();
          notify(t("请在会话页核对来源范围并手动确认。","Check the source scope and confirm on the session page."));
        }else $("analysis-summary").scrollIntoView({block:"start"});
      }
    }catch{if(active())warn();}
  }
  function show(){
    if(!state.token||!operatorTabAllowed("assistant")||$("workspace").hidden||document.querySelector("dialog[open]"))return;
    openTab("assistant");
  }
  function enter(tab){
    previous=tab;
    current.selected=tab==="sessions"&&operatorTabAllowed("sessions")?state.selected:undefined;
    if(current.selected&&current.selected!==current.context.session?.id)
      current.context={...current.context,session:{id:current.selected},facts:undefined};
  }
  function leave(){
    configRequest++;checking=false;
    if(busy)stop();
  }
  function open(){
    loadModel();
    draw();
    input.focus({preventScroll:true});
  }
  $("ask-sahara").onclick=show;
  $("ask-new").onclick=create;
  $("ask-library").onclick=()=>{view=view==="skills"?"chat":"skills";draw();};
  $("ask-settings").onclick=()=>{view=view==="settings"?"chat":"settings";draw();};
  $("ask-close").onclick=()=>{
    const target=[...document.querySelectorAll(".nav-button:not([hidden]):enabled")].find(b=>b.dataset.tab===previous);
    if(target)target.click();else document.querySelector(".nav-button:not([hidden]):enabled:not([data-tab=assistant])")?.click();
  };
  $("ask-clear").onclick=()=>{
    if(!confirm(t("清空本次登录的全部助手对话？","Clear all assistant conversations for this sign-in?")))return;
    clear(false);open();
  };
  $("ask-form").onsubmit=e=>{
    e.preventDefault();
    if(busy)stop();else ask(input.value);
  };
  input.onkeydown=e=>{
    if(e.key==="Enter"&&!e.shiftKey&&!e.isComposing){e.preventDefault();ask(input.value);}
  };
  document.addEventListener("keydown",e=>{
    if(e.altKey&&!e.ctrlKey&&e.key.toLowerCase()==="j"&&state.token&&operatorTabAllowed("assistant")){e.preventDefault();show();}
  });
  window.addEventListener("sahara:language",()=>{controls();if(visible())draw();});
  controls();
  return {clear,enter,open,leave};
})();
