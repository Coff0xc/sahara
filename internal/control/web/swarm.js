"use strict";

workspaceTitles.swarm = "蜜罐群";
workspaceDescriptions.swarm = "编排企业服务，在已登记的 HTTP 探针上部署并核对回执。";
labels.swarm_published = "发布蜜罐群";

const swarmConsole = (() => {
  const root = $("swarm-panel");
  const tr = (zh,en) => document.documentElement.lang.startsWith("en") ? en : zh;
  const languages = {auto:"Auto", zh:"中文", en:"English", ja:"日本語", es:"Español", fr:"Français", de:"Deutsch"};
  const groupNames = {
    identity:["身份与接入","Identity"], office:["办公协作","Collaboration"], business:["企业业务","Business"],
    platform:["研发平台","Engineering"], data:["数据平台","Data"], general:["综合企业","Enterprise"],
    software:["软件研发","Software"]
  };
  const describe = group => tr(...(groupNames[group] || [group, group]));
  let data, cards, services, selected=-1, epoch=0, timer, loading=false, submitting=false, request=0;
  let history=[], mode="edit", base=0, dirty=false, drag=null, lastCounts={}, group="", search="", layoutHint="";
  const active = () => !root.hidden && state.tab==="swarm" && !!state.token && siteAdministrator();
  const copy = value => JSON.parse(JSON.stringify(value));
  const serviceName = s => tr(s.zh,s.en);
  const registration = c => data.nodes.find(n=>n.id===c.node && n.registration_version===c.generation && n.registration==="active");
  const eligible = () => data.nodes.filter(n=>n.registration==="active");
  const rows = () => mode==="edit" ? cards : data.plan.cards;
  const svg = (box,name,attrs) => vector(box,name,attrs);
  function part(tag,cls,text,id){
    const item=node(tag,text,cls);
    if(id)item.id="sw-"+id;
    return item;
  }
  function button(label,run,cls="",id) {
    const el=part("button",cls,label,id);
    el.type="button";
    el.onclick=run;
    return el;
  }
  function select(id,label,entries,value,onChange){
    const el=part("select","",undefined,id);
    el.setAttribute("aria-label",label);
    for(const [key,title] of entries)el.add(new Option(title,key));
    el.value=value;
    el.onchange=()=>onChange(el.value);
    return el;
  }
  function line(label,control){
    const el=node("label",label);
    el.append(control);
    return el;
  }
  function icon(group){
    const el=part("span","sw-glyph");
    const g=svg(el,"svg",{viewBox:"0 0 24 24",class:"icon","aria-hidden":"true"});
    const paths=[
      "M3 7l9-4 9 4-9 4zM3 12l9 4 9-4M3 17l9 4 9-4",
      "M4 4h16v16H4zM4 10h16M10 10v10",
      "M12 3 3 7v5q0 5 9 10 9-5 9-10V7ZM8 12l3 3 5-6",
      "M3 5h18v14H3zM7 10l3 2-3 2m6 0h4",
      "M3 18h18M5 14V9m7 5V4m7 10v-7"
    ];
    svg(g,"path",{d:paths[Math.abs(Object.keys(groupNames).indexOf(group))%paths.length]});
    return el;
  }
  function message(value,failed=false){
    const el=$("sw-feedback"); if(!el)return;
    el.textContent=value;
    el.classList.toggle("error",failed);
    el.hidden=!value;
  }
  function undoPoint(){
    history.push({cards:copy(cards),selected,dirty,base});
    layoutHint="";
    if(history.length>30)history.shift();
    dirty=true;
  }
  function change(fn){
    if(mode!=="edit"||submitting)return;
    undoPoint();
    fn();
    paint();
  }
  function undo(){
    if(!history.length)return;
    ({cards,selected,dirty,base}=history.pop());layoutHint="";
    paint();
  }
  function resetDraft(plan){
    cards=copy(plan.cards);
    base=plan.revision;
    selected=cards.length?0:-1;
    history=[];dirty=false;
    layoutHint="";
  }
  function setMode(next){
    mode=next;
    selected=rows().length?0:-1;
    build();
  }
  function modal(title){
    const dialog=part("dialog","sw-dialog");
    const heading=part("header","section-heading");
    heading.append(node("h2",title),button(tr("关闭","Close"),()=>dialog.close(),"text-button"));
    dialog.append(heading);
    dialog.setAttribute("aria-label",title);
    root.append(dialog);
    dialog.onclose=()=>dialog.remove();
    return dialog;
  }
  function position(i){
    const width=$("sw-view")?.clientWidth||730;
    const n=Math.max(1,Math.floor((width-14)/242));
    const start=Math.max(12,Math.round((width-Math.min(n,i+1)*242)/2));
    return {x:Math.min(5000,(i%n)*242+(i===0?start:14)),y:130+Math.floor(i/n)*208};
  }
  function arrange(list){
    const width=$("sw-view")?.clientWidth||730;
    const n=Math.min(Math.max(1,list.length),Math.max(1,Math.floor((width-12)/242)));
    list.forEach((c,i)=>{
      c.x=Math.max(14,Math.round((width-242*n)/2)+10)+i%n*242;
      c.y=130+Math.floor(i/n)*208;
    });
  }
  function newCard(service,coords){
    if(cards.length>=20)return message(tr("已达到 20 个节点上限。","The site supports up to 20 nodes."),true);
    const available=eligible().find(n=>!cards.some(c=>c.node===n.id));
    change(()=>{
      cards.push({node:available?.id||"",generation:available?.registration_version||0,language:"auto",services:service?[service]:[],...coords||position(cards.length)});
      selected=cards.length-1;
      if(!coords)arrange(cards);
    });
    $("sw-card-"+selected)?.scrollIntoView({block:"nearest",inline:"nearest"});
  }
  function add(id,index=selected,coords){
    const c=cards[index];
    if(!c)return newCard(id,coords);
    if(c.services.includes(id))return message(tr("此节点已有该服务。","This node already includes that service."),true);
    if(c.services.length>=data.max_services)return message(tr("已达到单节点服务上限。","Service limit reached on this node."),true);
    change(()=>{selected=index;c.services.push(id);});
  }

  function build(){
    if(!active()||!data)return;
    root.replaceChildren();
    const panel=part("section","sw-workbench");
    const bar=part("div","sw-toolbar");
    const modes=part("div","sw-tabs");
    for(const [key,title] of [["edit",tr("编排画布","Builder")],["live",tr("动态拓扑","Live topology")]]){
      const tab=button(title,()=>setMode(key),"",key);
      tab.setAttribute("aria-pressed",String(key===mode));
      modes.append(tab);
    }
    const controls=part("div","sw-controls");
    if(mode==="edit"){
      controls.append(button(tr("撤销","Undo"),undo,"","undo"),
        button(tr("自动排列","Arrange"),()=>change(()=>arrange(cards))),
        button(tr("＋ 节点","+ Node"),()=>newCard(),"","add"),
        button(tr("AI 规划","AI planner"),planDialog,"sw-ai","ai"),
        button(tr("核对并部署","Review & deploy"),review,"primary","review"));
    }else{
      controls.append(button(tr("管理设备","Manage devices"),()=>openTab("nodes")),
        button(tr("载入上一版","Load previous"),()=>{
          const previous=copy(data.previous.cards);
          mode="edit";undoPoint();cards=previous;selected=cards.length?0:-1;build();
          message(tr("已将上一版载入草稿。核对并部署后才会生效。","Previous plan loaded into the draft. Review and deploy to apply."));
        },"","previous"));
      controls.lastChild.disabled=!data.previous;
    }
    bar.append(modes,controls);
    const metrics=part("div","sw-metrics",undefined,"metrics");
    const info=part("p","notice",undefined,"feedback");info.hidden=true;info.setAttribute("role","status");
    const stage=part("div","sw-stage "+mode);
    panel.append(bar,metrics,info,stage);
    root.append(panel);
    if(mode==="edit"){
      const shelf=part("aside","sw-shelf");
      const searchBox=part("input","",undefined,"search");
      searchBox.type="search";searchBox.placeholder=tr("查找服务或路径","Find a service or path");
      searchBox.setAttribute("aria-label",searchBox.placeholder);
      searchBox.value=search;
      searchBox.oninput=()=>{search=searchBox.value;drawShelf();};
      const entries=Array.from(new Set(data.catalog.map(s=>s.group)),k=>[k,describe(k)]);
      const filters=select("group",tr("行业与领域","Industry"),[["",tr("全部领域","All industries")],...entries],group,value=>{group=value;drawShelf();});
      shelf.append(part("strong","",tr("服务目录","Services"),"total"),searchBox,filters,part("div","sw-list",undefined,"list"));
      stage.append(shelf);
      drawShelf();
    }
    const view=part("div","sw-viewport",undefined,"view");
    const map=part("div","sw-map",undefined,"map");
    view.tabIndex=0;view.setAttribute("aria-label",tr("拓扑画布","Topology canvas"));
    view.append(map);stage.append(view);
    resizeCanvas.disconnect();resizeCanvas.observe(view);
    view.ondragover=e=>{if(mode==="edit")e.preventDefault();};
    view.ondrop=e=>{
      e.preventDefault();
      const id=e.dataTransfer.getData("text/plain");
      if(mode!=="edit"||!services.has(id))return;
      const target=e.target.closest("[data-card]");
      const b=map.getBoundingClientRect();
      add(id,target?+target.dataset.card:-1,{x:Math.max(4,Math.min(5000,Math.round(e.clientX-b.left-105))),y:Math.max(110,Math.min(5000,Math.round(e.clientY-b.top-30)))});
    };
    panel.append(part("div","sw-inspector",undefined,"inspector"));
    const footer=part("div","sw-footer");
    footer.append(node("small",tr("服务共用节点 HTTP 监听器，仅提供合成数据的 GET / HEAD 读取。连线表示中心管理关系。","Read-only synthetic GET / HEAD services share the node’s HTTP listener. Lines represent management links.")));
    if(mode==="edit")footer.append(button(tr("重新载入已发布版本","Restore published plan"),()=>{change(()=>{cards=copy(data.plan.cards);base=data.plan.revision;selected=cards.length?0:-1;dirty=false;});},"text-button","restore"));
    panel.append(footer);
    paint();
  }
  function drawShelf(){
    const list=$("sw-list");list.replaceChildren();
    const q=search.toLowerCase().trim();
    const filtered=data.catalog.filter(s=>(!group||s.group===group)&&[s.en,s.zh,s.id,s.path,describe(s.group)].join(" ").toLowerCase().includes(q));
    $("sw-total").textContent=tr("服务目录","Services")+" · "+filtered.length;
    let count=0;
    function more(){
      for(const s of filtered.slice(count,count+40)){
        const el=button("",()=>add(s.id),"sw-item");
        el.dataset.service=s.id;el.draggable=true;
        el.title=serviceName(s)+" · GET "+s.path;
        el.ondragstart=e=>{e.dataTransfer.setData("text/plain",s.id);e.dataTransfer.effectAllowed="copy";};
        el.append(icon(s.group),node("span",serviceName(s)),node("span","+"));
        list.append(el);
      }
      count+=40;
      if(count<filtered.length)list.append(button(tr("显示更多","Show more"),e=>{e.currentTarget.remove();more();},"text-button"));
    }
    more();list.scrollTop=0;
    if(!filtered.length)list.append(node("p",tr("没有匹配项","No results"),"muted"));
  }
  function liveCards(){
    const list=data.nodes.map(n=>{
      const c=data.plan.cards.find(p=>p.node===n.id);
      return {node:n.id,generation:n.registration_version,services:[],...c};
    });
    arrange(list);
    return list;
  }
  function currentList(){
    if(mode==="live")return liveCards();
    if(!drag&&$("sw-view")?.clientWidth<480){
      const mobile=copy(cards);
      arrange(mobile);
      return mobile;
    }
    return cards;
  }
  const resizeCanvas=new ResizeObserver(()=>{
    if(active()&&data&&$("sw-map")&&!drag)paint();
  });
  function stateFor(c){
    const n=data.nodes.find(n=>n.id===c.node);
    if(!n)return [tr("待绑定","Unbound"),""];
    if(n.registration!=="active")return [tr("已撤销","Revoked"),"danger"];
    if(n.registration_version!==c.generation)return [tr("重新绑定","Rebind"),"warn"];
    const h=n.services.find(s=>s.name==="http");
    const a=data.reports[c.node];
    if(h?.state==="stale"||!h?.reported_at||data.now-h.reported_at>90)return [tr("等待心跳","No heartbeat"),"warn"];
    if(n.desired_policy.mode==="paused")return [tr("策略暂停","Paused"),"warn"];
    if(mode==="edit"&&dirty)return [tr("草稿","Draft"),""];
    if(!a||a.generation!==c.generation||a.revision!==data.plan.revision)return [tr("等待回执","Pending"),"warn"];
    if(data.now-a.at>30)return [tr("回执过期","Stale"),"warn"];
    if(h.policy_status==="matched"&&h.state==="reported")return [tr("配置已应用","Applied"),"good"];
    if(h.policy_status!=="matched"||h.state!=="ready")return [tr("待核查","Check status"),"warn"];
    return [tr("运行中","Running"),"good"];
  }
  function countFor(c){
    const r=data.reports[c.node];
    if(!r||r.generation!==c.generation||r.revision!==data.plan.revision)return null;
    return Object.values(r.counts).reduce((a,b)=>a+b,0);
  }
  function confirmed(c){
    const r=data.reports[c.node];
    return registration(c)&&r?.generation===c.generation&&r.revision===data.plan.revision&&data.now-r.at<=30;
  }
  function metrics(){
    const holder=$("sw-metrics");
    const withdrawn=(data.previous?.cards||[]).filter(c=>!data.plan.cards.some(t=>t.node===c.node)&&registration(c));
    const targets=data.plan.cards.concat(withdrawn);
    const n=targets.length, done=targets.filter(confirmed).length;
    const labels=part("div","sw-stats");
    const count=rows().reduce((sum,c)=>sum+c.services.length,0);
    labels.append(part("strong","",mode==="edit"?tr("草稿","Draft"):tr("实时状态","Live")),
      node("span",rows().length+tr(" 个节点",rows().length===1?" node":" nodes")+" · "+count+tr(" 项服务",count===1?" service":" services")),
      node("small",tr("已登记 ","Registered ")+eligible().length+" / "+(data.max_nodes||20)));
    const status=part("div","sw-status");
    status.append(node("span","v"+data.plan.revision+"  "+tr("部署回执 ","Acknowledged ")+done+" / "+n));
    let progress=$("sw-progress");
    if(!progress){
      progress=part("progress","",undefined,"progress");
      progress.setAttribute("aria-label",tr("节点回执","Node acknowledgements"));
      holder.append(labels,status,progress);
    }else{
      holder.children[0].replaceWith(labels);
      holder.children[1].replaceWith(status);
    }
    progress.hidden=!n;progress.max=n||1;progress.value=done;
    progress.style.setProperty("--part",(n?done/n*100:0)+"%");
    if(mode==="edit"){
      $("sw-undo").disabled=!history.length||submitting;
      $("sw-review").disabled=submitting||(!dirty&&base===data.plan.revision);
      $("sw-add").disabled=cards.length>=20;
      if(data.plan.revision!==base)message(tr("中心已有较新的版本。请先载入已发布版本。","A newer revision exists. Restore the published plan first."),true);
    }
  }
  function links(list){
    const map=$("sw-map");
    const width=Math.max($("sw-view").clientWidth,...list.map(c=>c.x+238));
    const height=Math.max(465,...list.map(c=>c.y+206));
    map.style.width=width+"px";map.style.height=height+"px";
    const lines=$("sw-links");
    lines.replaceChildren();
    for(const c of list){
      const x=c.x+110;
      svg(lines,"path",{d:"M"+width/2+" 76 C"+width/2+" 112 "+x+" "+(c.y-42)+" "+x+" "+c.y,
        class:stateFor(c)[1]||"quiet"});
    }
  }
  function beginDrag(e,i,el){
    if(e.button!==0||mode!=="edit"||submitting||$("sw-view").clientWidth<480)return;
    const c=cards[i],x=c.x,y=c.y;
    const grip=e.currentTarget;
    grip.setPointerCapture(e.pointerId);
    drag=grip;
    let moved=false;
    grip.onpointermove=ev=>{
      const dx=Math.round(ev.clientX-e.clientX),dy=Math.round(ev.clientY-e.clientY);
      if(!moved&&Math.abs(dx)+Math.abs(dy)<4)return;
      if(!moved){undoPoint();moved=true;}
      c.x=Math.max(4,Math.min(5000,x+dx));c.y=Math.max(104,Math.min(5000,y+dy));
      el.style.left=c.x+"px";el.style.top=c.y+"px";
      links(cards);
    };
    grip.onlostpointercapture=()=>{
      drag=null;grip.onpointermove=null;grip.onlostpointercapture=null;
      selected=i;paint();
    };
  }
  function drawCard(c,i){
    const n=data.nodes.find(v=>v.id===c.node);
    const el=part("article","sw-card",undefined,"card-"+i);
    el.dataset.card=i;
    el.style.left=c.x+"px";el.style.top=c.y+"px";
    const label=n?.label||c.node||tr("新节点 ","New node ")+(i+1);
    const title=button("",()=>{selected=i;paint();$("sw-card-"+i)?.querySelector("button")?.focus({preventScroll:true});},"sw-grip");
    title.setAttribute("aria-pressed",String(i===selected));
    title.setAttribute("aria-label",label);
    title.append(icon("platform"),node("strong",label),node("span",mode==="edit"?"⠿":"→"));
    if(mode==="edit"&&$("sw-view").clientWidth>=480){
      title.onpointerdown=e=>beginDrag(e,i,el);
      title.onkeydown=e=>{
        const move={ArrowLeft:[-12,0],ArrowRight:[12,0],ArrowDown:[0,12],ArrowUp:[0,-12]}[e.key];
        if(!move)return;
        e.preventDefault();
        change(()=>{selected=i;c.x=Math.max(4,Math.min(5000,c.x+move[0]));c.y=Math.max(104,Math.min(5000,c.y+move[1]));});
        $("sw-card-"+i).querySelector("button").focus();
      };
    }
    const labels=part("div","sw-row");
    const [txt,tone]=stateFor(c);
    labels.append(node("span",txt,"badge "+tone),node("small",c.node||"—"));
    const list=part("div","sw-chips");
    for(const id of c.services.slice(0,2))list.append(node("span",serviceName(services.get(id))));
    if(c.services.length>2)list.append(node("span","+"+(c.services.length-2)));
    if(!c.services.length)list.append(node("small",mode==="edit"?tr("拖入服务或点选左侧项目","Drop or select services"):tr("未分配企业服务","No profiles assigned")));
    const count=mode==="edit"&&dirty?null:countFor(c);
    const foot=part("div","sw-row");
    foot.append(node("small",c.services.length+tr(" 项服务"," services")),node("small",tr("读取 ","Reads ")+(count===null?"—":num(count))));
    el.classList.toggle("chosen",selected===i);
    el.append(title,labels,list,foot);
    el.onclick=e=>{if(!e.target.closest("button")){selected=i;paint();}};
    if(lastCounts[c.node]!==undefined&&count!==null&&count>lastCounts[c.node])showInteraction(el);
    lastCounts[c.node]=count;
    return el;
  }
  function drawInspector(list){
    const box=$("sw-inspector"); box.replaceChildren();
    const c=mode==="edit"?cards[selected]:list[selected];
    if(!c){
      box.append(node("p",mode==="edit"?tr("选择服务即可创建节点。点击卡片标题查看分配，拖动标题可调整位置。","Choose a service to create a node. Drag a card by its title or use arrow keys to move it."):tr("选择节点查看服务状态。","Select a node to inspect its services."),"muted"));
      box.append(button(tr("登记设备","Register device"),()=>openTab("nodes"),"text-button"));
      return;
    }
    const title=part("div","sw-controls");
    const n=data.nodes.find(v=>v.id===c.node);
    if(mode==="edit"){
      const choices=[["",tr("稍后绑定设备","Bind device later")],...eligible().filter(n=>!cards.some((v,i)=>i!==selected&&v.node===n.id)).map(n=>[n.id,n.label+" · "+n.id])];
      title.append(line(tr("目标设备","Device"),select("target",tr("目标设备","Device"),choices,registration(c)?c.node:"",v=>change(()=>{
        c.node=v;c.generation=eligible().find(n=>n.id===v)?.registration_version||0;
      }))));
      title.append(line(tr("响应语言","Response language"),select("language",tr("响应语言","Response language"),Object.entries(languages),c.language||"auto",v=>change(()=>{c.language=v;}))));
      title.append(button(tr("移除节点","Remove node"),()=>change(()=>{cards.splice(selected,1);selected=Math.min(selected,cards.length-1);}),"text-button","remove"));
      if(!eligible().length)title.append(button(tr("登记设备","Register devices"),()=>openTab("nodes")));
    }else{
      title.append(node("strong",n?.label||c.node),node("small",tr("策略 ","Policy ")+tr(labels[n?.desired_policy.mode]||"—",n?.desired_policy.mode||"—")+" · "+languages[c.language||"auto"]));
      for(const svc of n?.services||[]){
        if(svc.state==="disabled")continue;
        title.append(node("span",svc.name.toUpperCase()+" · "+tr(({reported:"已上报",ready:"就绪",degraded:"异常",stale:"已过期",unknown:"未上报",revoked:"已撤销"})[svc.state]||svc.state,svc.state),"badge "+(svc.state==="ready"?"good":"")));
      }
    }
    box.append(title);
    const chips=part("div","sw-inventory");
    for(const id of c.services){
      const item=services.get(id);
      const amount=confirmed(c)?data.reports[c.node].counts[id]:null;
      const chip=part("div","sw-service");
      const label=node("div");
      label.append(node("strong",serviceName(item)),node("code","GET "+item.path));
      chip.append(label);
      if(mode==="edit"){
        const remove=button("×",()=>change(()=>{c.services=c.services.filter(k=>k!==id);}),"text-button");
        remove.setAttribute("aria-label",tr("移除 ","Remove ")+serviceName(item));chip.append(remove);
      }else chip.append(node("small",amount??"—"));
      chips.append(chip);
    }
    if(c.services.length)box.append(chips);
    if(mode==="live"){
      const r=data.reports[c.node];
      box.append(node("small",r?tr("最近回执 ","Last acknowledgement ")+fmtTime(r.at)+" · v"+r.revision+tr(" · 读取次数为本版本本次进程累计值"," · Reads since process start or revision change"):tr("该设备尚未回报。","No acknowledgement received.")));
    }
  }
  function paint(){
    if(!active()||!data||!$("sw-map")||drag)return;
    message(layoutHint?layoutHint():"");metrics();
    const list=currentList(),map=$("sw-map");
    map.replaceChildren();
    svg(map,"svg",{id:"sw-links","aria-hidden":"true"});
    const hub=part("div","sw-hub");
    hub.append(icon("identity"),node("strong",tr("控制中心","Control hub")),node("small","v"+data.plan.revision));
    map.append(hub);
    links(list);
    if(!list.length){
      const empty=part("div","sw-empty");
      empty.append(node("h2",mode==="edit"?tr("构建第一组蜜罐","Build your first swarm"):tr("等待设备登记","No devices registered")),
        node("p",mode==="edit"?tr("从目录拖入服务，或描述你的业务，让 AI 生成一份可编辑的方案。","Drag in a service or describe your environment to generate an editable plan."):tr("登记 HTTP 探针后可在此查看心跳与部署回执。","Register an HTTP sensor to see heartbeat and rollout status.")));
      if(mode==="edit")empty.append(button(tr("生成 AI 方案","Generate a plan"),planDialog,"primary"));
      else empty.append(button(tr("前往节点","Open devices"),()=>openTab("nodes"),"primary"));
      map.append(empty);
    }else list.forEach((c,i)=>map.append(drawCard(c,i)));
    drawInspector(list);
  }
  function planDialog(){
    const d=modal(tr("AI 自主规划","AI planner"));
    const form=part("form","sw-form");
    const prompt=part("textarea","",undefined,"prompt");
    prompt.required=true;prompt.maxLength=600;prompt.rows=3;
    prompt.placeholder=tr("例如，金融总部，三台设备，重点覆盖支付、办公和云资产","Example: a finance office with payments, collaboration and cloud services");
    const samples=part("div","sw-controls");
    for(const key of ["ics","kernel","finance","energy","telecom","cloud","compute","web3"]){
      const term=describe(key);
      samples.append(button(term,()=>{prompt.value=(prompt.value+" "+term).trim();prompt.focus();}));
    }
    function amount(id,value,max){
      const input=part("input","",undefined,id);
      input.type="number";input.min="1";input.max=max;input.required=true;input.value=value;
      return input;
    }
    const count=amount("count",Math.min(3,eligible().length||3),20);
    const limit=amount("limit",12,Math.min(20*data.max_services,data.catalog.length));
    const lang=select("response",tr("响应语言","Language"),Object.entries(languages),"auto",()=>{});
    const settings=part("div","sw-controls");
    settings.append(line(tr("节点数","Nodes"),count),line(tr("服务总数","Services"),limit),line(tr("响应语言","Responses"),lang));
    const run=button(tr("生成并放入画布","Generate draft"),null,"primary","generate");run.type="submit";
    const error=part("p","error");error.setAttribute("role","alert");
    form.append(node("p",tr("本地 AI 使用双语文本分类与容量约束分配服务。描述不会发送到外部。新方案会替换当前草稿，可撤销。","Local text classification matches services to your needs and device limits. No prompt leaves this browser. The new draft can be undone.")),
      line(tr("业务需求","Requirements"),prompt),samples,settings,error,run);
    d.append(form);
    form.onsubmit=e=>{
      e.preventDefault();
      if(!prompt.value.trim()||+limit.value<+count.value||+limit.value>+count.value*data.max_services){
        error.textContent=tr("请输入业务描述，每个节点需要 1 至 24 项服务。","Enter requirements and choose 1–24 services per node.");return;
      }
      const ready=n=>n.services.some(s=>s.name==="http" && s.state==="ready") && n.desired_policy.mode!=="paused";
      const candidates=eligible().slice().sort((a,b)=>Number(ready(b))-Number(ready(a)));
      const plan=swarmPlanner.plan(prompt.value, data.catalog,candidates,+count.value,+limit.value,data.groups);
      d.close();
      change(()=>{
        layoutHint=()=>tr("匹配方向 · ","Matched sector · ")+describe(plan.topic);
        cards=plan.cards.map(c=>({...c,language:lang.value}));
        arrange(cards);selected=0;
      });
    };
    d.showModal();prompt.focus();
  }

  function review(){
    if(base!==data.plan.revision)return message(tr("版本已改变，请载入已发布版本。","Revision conflict. Restore the published plan."),true);
    if(cards.some(c=>!registration(c)||!c.services.length))return message(tr("每个节点都要绑定已登记设备，并至少选择一项服务。","Bind each node to a registered device and choose at least one service."),true);
    const desired=copy(cards), version=base, gen=epoch;
    const d=modal(tr("核对部署","Review deployment"));
    d.append(node("p",tr("这将替换本站的企业 HTTP 服务配置。在线探针通过心跳自动应用，离线设备重连后应用。","This replaces the site's enterprise HTTP plan. Online sensors apply it on heartbeat. Offline devices apply it on reconnect.")));
    const items=part("div","sw-diff");
    for(const c of desired){
      const item=node("section");
      item.append(node("strong",c.node+" · "+languages[c.language||"auto"]),node("p",c.services.map(id=>serviceName(services.get(id))).join(" · ")));
      items.append(item);
    }
    for(const c of data.plan.cards.filter(c=>!desired.some(t=>t.node===c.node)))items.append(node("p",tr("撤下服务 · ","Withdraw services · ")+c.node,"notice error"));
    const agree=part("input","",undefined,"approve");agree.type="checkbox";
    const check=node("label");check.append(agree,tr("已核对目标与变更，确认发布此版本","I reviewed the targets and approve this revision"));
    const submit=button(tr("确认部署","Deploy"),null,"primary","publish");
    const error=node("p",undefined,"error");error.setAttribute("role","alert");
    submit.disabled=true;agree.onchange=()=>{submit.disabled=!agree.checked||submitting;};
    d.append(items,check,error,submit);
    onTask(submit,"click",async()=>{
      if(!agree.checked||submitting||gen!==epoch||!active())return;
      submitting=true;agree.disabled=submit.disabled=true;
      try{
        await json("/api/v1/swarm",{method:"PUT",body:JSON.stringify({expected:version,cards:desired,confirm:true})});
        if(!active()||gen!==epoch)return;
        d.close();dirty=false;mode="live";selected=0;
        await reload(true);
      }catch(e){
        error.textContent=e.message;
        agree.checked=false;
      }finally{
        submitting=false;agree.disabled=false;
        if(active()&&data&&$("sw-metrics"))metrics();
      }
    });
    d.showModal();
  }
  async function reload(rebuild=false){
    if(!active())return;
    const seq=++request,gen=epoch;
    loading=true;
    try{
      const result=await json("/api/v1/swarm"+(data?"?light=1":""));
      if(!active()||gen!==epoch||seq!==request)return;
      const first=!data;
      if(first){
        services=new Map(result.catalog.map(s=>[s.id,s]));
        Object.assign(groupNames,result.groups);
      }
      data={...data,...result};
      if(!cards||(!dirty&&base!==data.plan.revision))resetDraft(data.plan);
      if(first||rebuild||!$("sw-map"))build();
      else if(mode==="live"){
        const old=lastLive,focus=document.activeElement.closest("[data-card]")?.dataset.card;
        const latest=JSON.stringify([data.nodes.map(n=>[n.id,n.state,n.registration_version,n.label,n.desired_policy.mode,n.services.map(s=>[s.name,s.state,s.policy_status])]),data.plan,data.reports,currentList().map(c=>stateFor(c))]);
        lastLive=latest;
        if(old!==latest){
          paint();
          if(focus!==undefined)$("sw-card-"+focus)?.querySelector("button")?.focus({preventScroll:true});
        }
      }else if(!drag){
        metrics();
        if(!dirty&&!root.contains(document.activeElement))paint();
      }
    }catch(e){
      if(active()&&gen===epoch&&seq===request){
        if(data){
          data.reports={};
          if(!drag)paint();
          message(tr("同步失败，状态待核实。","Sync failed. Status unconfirmed.")+" "+e.message,true);
        }else root.replaceChildren(node("p",e.message,"notice error"));
      }
    }finally{if(seq===request)loading=false;}
  }
  let lastLive="",wantLive=false;
  function leave(){
    ++epoch;++request;clearInterval(timer);resizeCanvas.disconnect();drag=null;loading=false;
    root.querySelector("dialog[open]")?.close();root.replaceChildren();
  }
  function logout(){
    leave();cards=data=services=null;history=[];lastCounts={};base=0;mode="edit";dirty=false;
    selected=-1;group=search=layoutHint=lastLive="";wantLive=false;
  }
  async function open(){
    leave();
    if(wantLive){mode="live";wantLive=false;}
    if(!active())return;
    root.append(node("p",tr("正在载入服务目录…","Loading catalog…"),"muted"));
    timer=setInterval(()=>{if(active()&&!document.hidden&&!loading&&!submitting&&!drag)reload();},5000);
    await reload(true);
  }
  window.addEventListener("sahara:language",()=>{
    if(active()&&data){root.querySelector("dialog[open]")?.close();build();}
  });
  $("open-live-map").onclick=()=>{wantLive=true;openTab("swarm");};
  // The assistant may stage a proposal. Publishing always goes through the
  // same target and revision checks, review screen and consent as the canvas.
  function stage(proposal) {
    if(!active()||!data||submitting||loading||proposal.revision!==data.plan.revision) return false;
    mode="edit";
    undoPoint();
    cards=copy(proposal.cards);
    const needsLayout=cards.some(c=>!Number.isInteger(c.x)||!Number.isInteger(c.y));
    if(needsLayout)arrange(cards);
    base=proposal.revision;
    selected=cards.length?0:-1;
    build();
    if(needsLayout){arrange(cards);paint();}
    if(proposal.review) review();
    return true;
  }
  function inspectDraft() {
    if(!active()||!data||!cards||!dirty)return false;
    setMode("edit");
    review();
    return true;
  }
  return {open,leave,logout,reload,stage,inspectDraft};
})();
