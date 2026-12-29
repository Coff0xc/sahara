"use strict";

// Threads stay in this authenticated document. Responses use textContent
// exclusively. Trusted action descriptors are built by the skill handlers.
const saharaAssistant=(()=>{
  const dlg=$("assistant"), log=$("ask-log"), input=$("ask-input"), side=$("ask-history");
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const skills=assistantSkills;
  const fresh=()=>({messages:[],context:{},draft:""});
  let current=fresh(),threads=[current],library=false,sequence=0,busy=false;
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
    $("ask-title").textContent=t("Sahara 助手","Sahara assistant");
    $("ask-new").textContent=t("＋ 新对话","+ New");
    $("ask-library").textContent=library?t("返回对话","Back"):t("技能库","Skills");
    $("ask-library").setAttribute("aria-pressed",String(library));
    $("ask-clear").textContent=t("清空","Clear");
    $("ask-close").setAttribute("aria-label",t("关闭","Close"));
    $("ask-limits").textContent=describe();
    input.placeholder=t("描述目标，或输入 / 查看技能","Describe your goal or enter / for skills");
    input.setAttribute("aria-label",t("向助手提问","Ask the assistant"));
    $("ask-send").textContent=busy?t("停止","Stop"):t("发送 ↑","Send ↑");
    input.required=!busy;
    input.readOnly=busy;
    log.setAttribute("aria-busy",String(busy));
    status(busy?t("正在核对…","Checking…"):t("本地技能 · Enter 发送","Local skills · Enter to send"));
    $("ask-library").disabled=busy;
  }
  const bottom=()=>{log.scrollTop=log.scrollHeight;};
  function stop(){
    sequence++;
    busy=false;
    controls();
  }
  function switchTo(thread){
    stop();library=false;
    current.draft=input.value;
    current=thread;
    input.value=current.draft;
    draw();
    input.focus();
  }
  function create(){
    if(!current.messages.length&&!input.value.trim()){library=false;draw();input.focus();return;}
    const thread=fresh();
    threads.unshift(thread);threads=threads.slice(0,8);
    switchTo(thread);
  }
  function clear(){
    stop();library=false;
    threads=[current=fresh()];
    input.value="";
    log.replaceChildren();side.replaceChildren();
    if(dlg.open)dlg.close();
  }
  function drawSide(){
    side.replaceChildren(node("small",t("本次登录","This sign-in")));
    for(const thread of threads){
      const title=thread.messages.find(m=>m.user)?.text||t("新对话","New chat");
      const b=action(title.slice(0,32),()=>switchTo(thread));
      b.setAttribute("aria-pressed",String(thread===current));
      side.append(b);
    }
    const tabs=document.querySelectorAll(".nav-button:not([hidden])");
    side.append(node("small",t("工作台","Workspace")));
    for(const tab of tabs){
      const key=tab.dataset.tab;
      if(!operatorTabAllowed(key))continue;
      const zh=workspaceTitles[key];
      side.append(action(t(zh,englishUI[zh]||key),()=>navigate({kind:"page",tab:key})));
    }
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
      const b=action("",()=>ask(s.example()));
      b.append(node("strong",s.title()),node("span",s.example()));
      choices.append(b);
    }
    if(!options.length){
      welcome.querySelector("p").textContent=t("本角色可通过页面名称进入已授权的工作台。","Open authorized workspaces by name.");
      for(const tab of document.querySelectorAll(".nav-button:not([hidden])")){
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
    log.replaceChildren(node("h3",t("当前角色可用技能","Your skills")+" · "+skills.available().length));
    for(const s of skills.available()){
      const item=node("article",undefined,"ask-skill");
      const use=action(s.title(),()=>{
        library=false;draw();
        input.value="/"+s.id+" "+s.example();input.focus();
        input.setSelectionRange(s.id.length+2,input.value.length);
      });
      use.append(node("small","/"+s.id));
      item.append(use,node("p",s.example()),guidance(s));
      log.append(item);
    }
    log.scrollTop=0;
  }
  function draw(){
    controls();drawSide();
    log.replaceChildren();
    if(library){showCatalog();return;}
    if(!current.messages.length)intro();
    for(const m of current.messages)bubble(m);
    bottom();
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
      if(m.library)buttons.append(action(t("查看技能","Explore skills"),()=>{library=true;draw();}));
      for(const a of m.actions||[]){
        const button=action(a.label,()=>navigate(a));
        button.dataset.kind=a.kind;
        buttons.append(button);
      }
      item.append(buttons);
    }
    if(m.skill)item.append(guidance(skills.lookup(m.skill)));
    log.append(item);
  }
  function add(m){
    current.messages.push({...m,at:new Date().toLocaleTimeString([], {hour:"2-digit",minute:"2-digit"})});
    if(current.messages.length>40)current.messages.splice(0,2);
    draw();
  }
  async function ask(query,confirmed=false){
    const text=query.trim();
    if(!state.token||busy||!text||!dlg.open)return;
    if(text.length>600||text.includes(state.token)||/(?:bearer\s+\S+|password\s*[:=]|api[_-]?key\s*[:=]|密码\s*[:：=]|密钥\s*[:：=]|-----BEGIN .*PRIVATE KEY-----)/i.test(text)){
      input.value="";status(t("请移除敏感内容，并保持在 600 字以内。","Remove sensitive text and stay within 600 characters."));return;
    }
    input.value=current.draft="";
    if(/^(?:\/|help|技能|技能库|帮助|你好|hi|hello|你能做什么)[?？!！]*$/i.test(text)){
      library=true;draw();return;
    }
    library=false;
    const seq=++sequence;
    const alive=()=>seq===sequence&&!!state.token&&dlg.open;
    const ctx={...current.context};
    busy=true;
    add({user:true,text});
    try{
      const result=await skills.answer(text,ctx,alive,confirmed);
      if(alive()){current.context=ctx;add(result);}
    }catch(err){
      if(alive())add({text:err.status===403?t("当前账号没有相应权限。","Not authorized for this operation."):t("未取得可用数据。请核对目标、连接和权限。","No verified result. Check the target, connection and permissions.")});
    }finally{
      if(alive()){busy=false;controls();input.focus();bottom();}
    }
  }
  async function navigate(a){
    if(!state.token||busy||!dlg.open||(a.tab&&!operatorTabAllowed(a.tab)))return;
    if(a.kind==="ask")return ask(a.query);
    if(a.kind==="run-plan")return ask(a.query,a.binding);
    if(a.kind==="follow"){
      current.context.session={id:a.id,protocol:a.protocol};
      return ask(t("分析会话 ","Analyze session ")+a.id);
    }
    const seq=++sequence;
    const active=()=>seq===sequence&&!!state.token&&state.tab===a.tab&&operatorTabAllowed(a.tab);
    const warn=()=>notify(t("目标或版本已变化，请重新核对。未提交操作。","Target or revision changed. Review again. No operation was submitted."),true);
    dlg.close();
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
          const description=a.release?t("撤销本会话的蜜罐封禁，等待探针同步。","Release this session’s block on next sensor sync."):t("对本探针识别的来源封禁 15 分钟。共享出口的其他访客也可能受影响。","Block this source on the sensor for 15 minutes. Shared networks may be affected.");
          const button=$(a.release?"release-source":"contain-source");
          button.focus();
          if(a.release&&!confirm(description+"\n"+a.id))return;
          if(active()&&state.selected===a.id)button.click();
        }else $("analysis-summary").scrollIntoView({block:"start"});
      }
    }catch{if(active())warn();}
  }
  function show(){
    if(!state.token||$("workspace").hidden||document.querySelector("dialog[open]"))return;
    dlg.showModal();draw();input.focus();
  }
  $("ask-sahara").onclick=show;
  $("ask-new").onclick=create;
  $("ask-library").onclick=()=>{library=!library;draw();};
  $("ask-close").onclick=()=>dlg.close();
  $("ask-clear").onclick=()=>{
    if(!confirm(t("清空本次登录的全部助手对话？","Clear all assistant conversations for this sign-in?")))return;
    clear();show();
  };
  dlg.onclose=()=>{if(busy)stop();};
  $("ask-form").onsubmit=e=>{
    e.preventDefault();
    if(busy)stop();else ask(input.value);
  };
  input.onkeydown=e=>{
    if(e.key==="Enter"&&!e.shiftKey&&!e.isComposing){e.preventDefault();ask(input.value);}
  };
  document.addEventListener("keydown",e=>{
    if(e.altKey&&!e.ctrlKey&&e.key.toLowerCase()==="j"&&state.token){e.preventDefault();show();}
  });
  window.addEventListener("sahara:language",()=>{controls();if(dlg.open)draw();});
  controls();
  return {clear};
})();
