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
  const describe=()=>t("仅本页内存 · 退出后清空。请勿输入密码或密钥。","Page memory only. Cleared on sign-out. Keep secrets out of chat.");
  function controls(){
    const button=$("ask-sahara");
    button.title=t("打开运维助手","Open assistant")+" (Alt J)";
    button.setAttribute("aria-label",button.title);
    button.querySelector("span").textContent=t("运维助手","Assistant");
    $("ask-title").textContent=t("本地对话","Local chat");
    $("ask-new").textContent=t("＋ 新对话","+ New");
    $("ask-library").textContent=view==="skills"?t("返回对话","Back to chat"):t("技能库","Skills");
    $("ask-library").setAttribute("aria-pressed",String(view==="skills"));
    $("ask-settings").textContent=view==="settings"?t("返回对话","Back to chat"):t("运行与工具","Run & tools");
    $("ask-settings").setAttribute("aria-pressed",String(view==="settings"));
    $("ask-settings").disabled=busy;
    $("ask-clear").textContent=t("清空","Clear");
    $("ask-close").textContent=t("返回工作台","Return");
    $("ask-limits").textContent=describe();
    input.placeholder=t("描述目标，或输入 / 查看技能","Describe your goal or enter / for skills");
    input.setAttribute("aria-label",t("向助手提问","Ask the assistant"));
    $("ask-send").textContent=busy?t("停止","Stop"):t("发送 ↑","Send ↑");
    input.required=!busy;
    input.readOnly=busy;
    log.setAttribute("aria-busy",String(busy));
    const target=current.context.session?.id;
    status(busy?t("正在核对…","Checking…"):target?t("会话 ","Session ")+target:t("本地技能 · Enter 发送","Local skills · Enter to send"));
    $("ask-library").disabled=busy;
  }
  const bottom=()=>{log.scrollTop=log.scrollHeight;};
  function stop(){
    sequence++;
    busy=false;
    controls();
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
    if(logout){harness.reset();previous=undefined;}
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
      node("p",t("我可以查询本站数据，结合当前会话分析线索，也能帮你规划蜜罐群。","Check site readings, examine a session or draft a swarm.")));
    const choices=node("div",undefined,"ask-choices");
    const options=skills.available();
    const order=["site-health","session-review","swarm-plan","source-correlation","alert-review","operations-report","audit-review"];
    const ordered=order.map(id=>options.find(s=>s.id===id)).filter(Boolean);
    for(const s of [...new Set([...ordered,...options])].slice(0,4)){
      const b=action("",()=>ask("/"+s.id+" "+s.example()));
      b.append(node("strong",s.title()),node("span",s.example()));
      choices.append(b);
    }
    if(!options.length&&skills.permitted().length){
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
      node("p",t("每次提问最多 1–5 步、1–25 次查询，每页计一次。设置仅在本次登录生效。","Set 1–5 steps and 1–25 reads per question. Each page counts once. Settings last for this sign-in.")),
      node("h3",t("只读工具 · MCP","Read-only tools · MCP")),
      node("p",t("仅在此页面内发现和调用已启用的工具。请求只发往本站，结果进入当前对话。","Discovery and calls stay in this page. Only this site receives queries. Results appear in this chat.")),list);
    log.scrollTop=0;
    bounds.onchange=e=>{
      const field=e.target,key=field.id.slice(4);
      if(!field.reportValidity()){field.value=harness.settings()[key];return;}
      harness.configure(key,field===tools?tools.checked:field.valueAsNumber);
      drawSide();
      if(field===tools)showSettings();
    };
    if(!limits.tools){list.append(node("p",t("工具已关闭，仍可直接提问。","Tools off. Chat remains available.")));return;}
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
      caption.append(node("strong",skill?skill.title():"Sahara"),node("small",m.at));
      item.append(caption);
    }
    item.append(node("p",m.text));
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
    input.value=current.draft="";
    if(/^(?:\/|help|技能|技能库|帮助|你好|hi|hello|你能做什么)[?？!！]*$/i.test(text)){
      view="skills";draw();return;
    }
    view="chat";
    const seq=++sequence;
    const alive=()=>seq===sequence&&visible();
    const ctx={...current.context};
    if(follow)ctx.session={id:follow.id,protocol:follow.protocol};
    busy=true;
    add({user:true,text});
    try{
      let result;
      if(tool){
        const response=await harness.rpc({jsonrpc:"2.0",id:seq,method:"tools/call",params:tool},alive,ctx);
        const output=response.result;
        result=output?{skill:tool.name,text:output.content[0].text,sources:output._meta?.sources,tool:true,failed:output.isError}:
          {text:t("工具不可用，请检查运行设置和参数。","Tool unavailable. Check settings and arguments.")+" · "+response.error.code};
      }else result=await harness.execute(text,ctx,alive,confirmed,current.selected);
      if(alive()){
        if(!result.failed){
          current.context=ctx;
          if(current.selected!==ctx.session?.id)current.selected=undefined;
        }
        add(result);
      }
    }catch(err){
      if(alive())add({text:err.status===403?t("当前账号没有相应权限。","Not authorized for this operation."):t("未取得可用数据。请核对目标、连接和权限。","No verified result. Check the target, connection and permissions.")});
    }finally{
      if(alive()){busy=false;controls();input.focus();bottom();}
    }
  }
  async function navigate(a){
    if(!visible()||busy||(a.tab&&!operatorTabAllowed(a.tab))||!usable(a))return;
    if(a.kind==="ask")return ask(a.query);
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
      current.context.session={id:current.selected};
  }
  function leave(){
    if(busy)stop();
  }
  function open(){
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
