"use strict";

// The console is rendered by independently loaded feature modules. Translate
// their presentation at the DOM boundary without rewriting API payloads,
// entered values, evidence, code samples, or the state used for submission.
const uiLanguage = (() => {
  const html=document.documentElement;
  const saved=new WeakMap();
  const sleeping="#workspace[hidden], .tab-panel[hidden]";
  const attrs=["title","aria-label","placeholder","aria-valuetext","alt"];
  const skip='[translate="no"],script,style,noscript,textarea,pre,code,kbd,[contenteditable],.evidence-content,#replay-screen,#source-address,#agent-evidence,#workflow-raw';
  const controls=[$("login-language"),$("console-language")];
  let language="zh-CN";
  function english(text){
    const s=text.trim();
    if(!/[\u3400-\u9fff]/.test(s))return text;
    let out=englishUI[s];
    if(!out){
      const patterns=[
        [/^([\d,]+) 个 HTTP 或 SSH 会话尝试提交只读计划$/,n=>n+" HTTP or SSH session"+(n==="1"?"":"s")+" attempted a read-only submission"],
        [/^按中心登记顺序倒序，检索上界为序号 (\d+)。本页扫描 (\d+) 条，上限 (\d+) 条，匹配 (\d+) 条。(?:本段有 (\d+) 个序号已不可用，可能受留存清理影响。)?(.*)$/,
          (seq,count,limit,hits,gaps,tail)=>`Newest first through #${seq}. Checked ${count} of up to ${limit} records on this page. Matches ${hits}. `+
            (gaps?`Unavailable sequence numbers ${gaps}. Older events may have expired. `:"")+tail.split("。").filter(Boolean).map(s=>english(s+"。")).join(" ")],
        [/^节点 ID$/,()=>"Node ID"],
        [/^如 HTTP 配置$/,()=>"e.g. HTTP configuration"],
        [/^SQL 探测$/,()=>"SQL probe"],
        [/^时间按浏览器本地时区输入。最多 8 个关键词，.*$/,()=>"Use local time. All keywords must match, up to eight separated by spaces. Searches cover event and session IDs, nodes, time and approved metadata. Payloads and source addresses are excluded."],
        [/^(\d+) 条告警待调查$/,n=>n+" open alert"+(n==="1"?"":"s")],
        [/^近 (\d+) 分钟活跃 (.+)$/, (m,n)=>n+" active in "+m+" min"],
        [/^近 (\d+) 小时共 (.+?) 次交互 · 每小时最高 (.+?) 次$/, (h,n,peak)=>h+"h · "+n+" interactions · peak "+peak+" per hour"],
        [/^已评估风险 (.+) 条$/, n=>"Risk assessed "+n],
        [/^涉及会话 (.+)$/, n=>"Sessions involved "+n],
        [/^(.+?) 个会话$/,n=>n+" sessions"],
        [/^(.+?) 个会话出现诱饵命中$/,n=>n+" sessions with decoy hits"],
        [/^(.+?) 次$/,n=>n+" requests"],
        [/^找到 (\d+) 个入口$/,n=>n+" matching pages"],
        [/^(\d+) 个月$/,n=>n+" months"]
      ];
      for(const [pattern,render] of patterns){
        const m=s.match(pattern);
        if(m){out=render(...m.slice(1));break;}
      }
    }
    if(!out){
      // Interpolated labels are split only at their non-CJK parameters.
      out=s.replace(/[\u3400-\u9fff][\u3400-\u9fff，。！？、；：“”《》（）…·「」]*/g,chunk=>{
        if(englishUI[chunk])return " "+englishUI[chunk]+" ";
        return chunk.replace(/[\u3400-\u9fff]+/g,k=>englishUI[k]?" "+englishUI[k]+" ":k);
      }).replace(/[，、]/g,", ").replace(/。/g,". ").replace(/：/g,": ").replace(/；/g,". ").replace(/（/g," (").replace(/）/g,")");
    }
    return text.replace(s,out.replace(/\s+/g," ").replace(/\s+([,.:!?])/g,"$1").trim());
  }
  function localize(el,key,value){
    let records=saved.get(el);
    const prior=records?.[key];
    if(prior&&value===prior.en){
      if(language==="en")return;
      delete records[key];
      if(key==="text")el.data=prior.zh;
      else el.setAttribute(key,prior.zh);
      return;
    }
    if(prior)delete records[key];
    if(language!=="en")return;
    const next=english(value);
    if(next===value)return;
    if(!records){records=Object.create(null);saved.set(el,records);}
    records[key]={zh:value,en:next};
    if(key==="text"){
      const option=el.parentElement;
      if(option instanceof HTMLOptionElement&&!option.hasAttribute("value"))option.value=option.value;
      el.data=next;
    } else el.setAttribute(key,next);
  }
  function render(target){
    if(!target.isConnected)return;
    const element=target.nodeType===3?target.parentElement:target;
    if(!element||element.nodeType!==1||element.closest(skip)||(language==="en"&&element.closest(sleeping)))return;
    function walk(n){
      if(n.nodeType===3){localize(n,"text",n.data);return;}
      if(n.nodeType!==1||n.matches(skip)||(language==="en"&&n.matches(sleeping)))return;
      for(const key of attrs)if(n.hasAttribute(key))localize(n,key,n.getAttribute(key));
      for(const c of n.childNodes)walk(c);
    }
    walk(target);
  }
  const observer=new MutationObserver(records=>{
    for(const m of records){
      if(m.type==="childList"){
        for(const child of m.addedNodes)render(child);
      }else if(m.type==="attributes"){
        if(m.attributeName==="hidden"){
          if(!m.target.hidden && m.target.matches("#workspace, .tab-panel"))render(m.target);
          continue;
        }
        if(m.target.hasAttribute(m.attributeName)&&!m.target.closest(skip))localize(m.target,m.attributeName,m.target.getAttribute(m.attributeName));
      }else render(m.target);
    }
  });
  function apply(lang,remember=false){
    observer.disconnect();
    const restore=language==="en";
    language=lang==="en"?"en":"zh-CN";
    const en=language==="en";
    html.lang=language;
    if(remember){
      try{for(const key of ["ui.language","sahara.language"])localStorage.setItem(key,language);}catch{}
    }
    for(const control of controls){
      control.textContent=en?"中文":"EN";
      control.title=en?"切换到简体中文":"Switch to English";
      control.setAttribute("aria-label",control.title);
    }
    if(remember||en){
      for(const id of ["workflow-language","scenario-comparison-lang"]){
        const field=$(id);
        field.value=en?"en":"zh";
        field.dispatchEvent(new Event("change"));
      }
      if(typeof opsReportView!=="undefined"){
        opsReportView.language=en?"en":"zh";
        if($("ops-report-language")){
          $("ops-report-language").value=opsReportView.language;
          $("ops-report-language").dispatchEvent(new Event("change"));
        }
      }
    }
    // Compact navigation keeps full localized names as accessible labels.
    const shortNames={overview:"Home",assistant:"AI",triage:"Triage",investigation:"Cases",scenarios:"Build",defense:"Test","ai-trials":"Trials",operations:"Ops"};
    for(const button of document.querySelectorAll("#workspace-groups button")){
      const caption=button.querySelector("span");
      caption.setAttribute("translate","no");
      if(!caption.dataset.zh)caption.dataset.zh=caption.textContent;
      caption.textContent=en?shortNames[button.getAttribute("aria-controls").slice(4)]||caption.dataset.zh:caption.dataset.zh;
    }
    window.dispatchEvent(new CustomEvent("sahara:language",{detail:language}));
    // The source document is already Chinese. Translate an English panel on
    // first reveal, but restore all prior translations when switching back.
    if(en||restore){
      render(document.body);
      render(document.querySelector("title"));
    }
    if(en)observer.observe(html,{subtree:true,childList:true,characterData:true,attributes:true,attributeFilter:[...attrs,"hidden"]});
    syncWorkspaceNavigation();
  }
  for(const btn of controls)btn.onclick=()=>apply(language==="en"?"zh-CN":"en",true);
  let preferred;
  try{preferred=localStorage.getItem("ui.language")||localStorage.getItem("sahara.language");}catch{}
  apply(preferred);
  window.addEventListener("storage",e=>{if(e.key==="ui.language"&&e.newValue!==language)apply(e.newValue);});
  return {apply,english};
})();
