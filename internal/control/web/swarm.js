"use strict";

workspaceTitles.swarm = "蜜罐群";
workspaceDescriptions.swarm = "编排企业服务，在已登记的 HTTP 探针上部署并核对回执。";
labels.swarm_published = "发布蜜罐群";

const swarmConsole = (() => {
  const root = $("swarm-panel");
  const tr = (zh,en) => document.documentElement.lang.startsWith("en") ? en : zh;
  const evidenceLabel=key=>{
    const labels={
      protocol:["协议","Protocol"],exec:["单次命令","Exec"],pty:["交互终端","PTY"],directory:["目录","Directory"],pool:["隔离池","Pool"],
      consistent:["状态一致","Consistent"],diverged:["状态不一致","Diverged"],unknown:["未知","Unknown"],pass:["通过","Pass"],fail:["失败","Fail"],
      present:["已保留","Present"],missing:["缺失","Missing"],clear:["无残留","Clear"],detected:["有残留","Detected"],
      draft:["草稿","Draft"],trial:["试用","Canary"],promote:["全量部署","Promotion"],rollback:["回退","Rollback"],
      malicious:["已确认恶意","Malicious"],benign:["正常","Benign"],
      operator_stop:["人工停止","Operator stop"],lease_expired:["租约到期","Lease expired"],interrupted_lifecycle:["生命周期中断","Interrupted lifecycle"],
      running_unit_unverified:["未能核实运行状态","Running unit unverified"],pool_disabled:["资源池已禁用","Pool disabled"],launch_failed:["启动失败","Launch failed"],unverified_launch:["未核实启动","Unverified launch"],
      unit_inactive_and_stage_absent:["单元停止且暂存已移除","Unit inactive and stage absent"],destruction_unverified:["销毁未核实","Destruction unverified"]
    };
    return labels[key]?tr(...labels[key]):key;
  };
  const languages = {auto:"Auto", zh:"中文", en:"English", ja:"日本語", es:"Español", fr:"Français", de:"Deutsch"};
  const groupNames = {
    identity:["身份与接入","Identity"], office:["办公协作","Collaboration"], business:["企业业务","Business"],
    platform:["研发平台","Engineering"], data:["数据平台","Data"], general:["综合企业","Enterprise"],
    software:["软件研发","Software"]
  };
  const describe = group => tr(...(groupNames[group] || [group, group]));
  let data, cards, services, selected=-1, epoch=0, timer, loading=false, submitting=false, request=0;
  let history=[], mode="edit", base=0, dirty=false, drag=null, lastCounts={}, group="", search="", layoutHint="";
  let reasons=new Map();
  let capabilityFilter="", scopeTimer, scopeObserved=0;
  let activeIDs=new Set();
  const industries={
    manufacturing:["制造","Manufacturing"],logistics:["物流","Logistics"],hospitality:["酒店","Hospitality"],
    support:["服务支持","Support"],commerce:["商贸","Commerce"],operations:["运营","Operations"]
  };
  const active = () => !root.hidden && state.tab==="swarm" && !!state.token && siteAdministrator();
  const copy = value => JSON.parse(JSON.stringify(value));
  const serviceName = s => tr(s.zh,s.en);
  const isPurchase=id=>["erp","finance","oa","wms","supply-receipts"].includes(id);
  const isArtifact=id=>["git","ci","registry"].includes(id);
  const fulfillment=s=>["fulfillment-orders","fulfillment-reservations"].includes(s.id);
  const profile=s=>data.business_profiles?.[s.id]||data.business_profiles?.[s.business_resource];
  const routes=s=>(data.business_routes||[]).filter(r=>r.from===s.business_resource||r.to===s.business_resource);
  function capability(s){
    const info=[];
    if(s.business_resource)info.push(tr("行业业务交互","Industry workflow"),profile(s)?.object);
    if(s.mode==="workflow_capable")info.push(tr("可绑定业务场景","Workflow available"),s.template);
    if(fulfillment(s))info.push(tr("履约交互","Fulfillment workflow"));
    if(info.length)return info.filter(Boolean).join(" · ");
    return s.scene_group?tr("只读视图 · 支持场景","Read-only · Scene supported"):
      s.mode==="snapshot"?tr("静态快照","Static snapshot"):tr("未核实","Unverified");
  }
  const scopeReasons = {
    one_way:["仅单向回执 · 同域待确认","One-way receipt · Sharing unconfirmed"],
    awaiting_peer:["等待对端回执","Awaiting peer receipt"],
    generation_mismatch:["节点代次不匹配","Registration generation mismatch"],
    no_heartbeat:["等待节点心跳","Awaiting heartbeat"],
    disabled:["节点服务禁用","Service disabled"],
    paused:["策略暂停","Policy paused"],
    not_ready:["监听未就绪","Listener not ready"],
    policy_mismatch:["策略未同步","Policy mismatch"]
  };
  // Never infer a shared ledger from similar policies, names or a deployment.
  // Advance from server time and discard both sides on any missing heartbeat.
  function scopeInfo(id){
    const scope=data.ledger_scopes?.[id];
    const elapsed=Math.max(performance.now()-observedAt,Date.now()-scopeObserved,0);
    const now=data.now+elapsed/1000;
    const valid=(key,entry)=>entry?.state==="shared" && entry.at>0 && entry.at<=now && activeIDs.has(key);
    const peers=[];
    let expiry=Infinity;
    if(valid(id,scope))for(const peer of scope.peers||[]){
      const other=data.ledger_scopes[peer];
      if(peer===id || !valid(peer,other) || !other.peers?.includes(id))continue;
      // expires_at on older controllers is the earliest deadline across all peers.
      const until=Math.min(scope.peer_expires_at?.[peer]??scope.expires_at,
        other.peer_expires_at?.[id]??other.expires_at);
      if(!Number.isFinite(until)||until<=now)continue;
      expiry=Math.min(expiry,until);
      peers.push(peer);
    }
    if(!peers.length)expiry=scope?.expires_at;
    const stale=scope?.state==="stale"||expiry>0&&expiry<=now;
    const label=peers.length?tr("同域确认","Shared ledger confirmed"):stale?tr("确认已过期","Expired"):
      Object.hasOwn(scopeReasons,scope?.reason)?tr(...scopeReasons[scope.reason]):
      scope?.state==="alone"?tr("未发现同域节点","No matching peer"):
      scope?.state==="unavailable"?tr("跨节点续办不可用","Cross-node resume unavailable"):tr("共享未确认","Sharing unconfirmed");
    return {label,peers,at:scope?.at,remaining:expiry-now};
  }
  function scopeLine(id){
    const el=node("small",undefined,"sw-scope");
    el.dataset.scopeNode=id;
    paintScope(el);
    return el;
  }
  function paintScope(el){
    const s=scopeInfo(el.dataset.scopeNode);
    el.textContent=[s.label,s.peers.join(" · "),s.at?fmtTime(s.at):""].filter(Boolean).join(" · ");
    el.classList.toggle("confirmed",!!s.peers.length);
  }
  function syncScopes(){
    clearTimeout(scopeTimer);
    if(!active()||!data)return;
    root.querySelectorAll("[data-scope-node]").forEach(paintScope);
    root.querySelectorAll("[data-business-status]").forEach(paintBusinessStatus);
    const remaining=data.nodes.map(n=>scopeInfo(n.id).remaining).filter(n=>n>0);
    if(remaining.length)scopeTimer=setTimeout(()=>{
      syncScopes();
      if(active()&&$("sw-metrics"))metrics();
    },Math.min(2147483647,Math.ceil(Math.min(...remaining)*1000)+1));
  }
  const registration = c => data.nodes.find(n=>n.id===c.node && n.registration_version===c.generation && n.registration==="active");
  const eligible = () => data.nodes.filter(n=>n.registration==="active");
  const nodeLimit = () => data.max_nodes || 20;
  const slotsFor = id => Math.min(data.max_services,data.service_limits?.[id]??24);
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
    history.push({cards:copy(cards),selected,dirty,base,reasons});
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
    ({cards,selected,dirty,base,reasons}=history.pop());layoutHint="";
    paint();
  }
  function resetDraft(plan){
    reasons=new Map();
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
  function placements(id){
    return data.plan.cards.filter(c=>c.services.includes(id));
  }
  function paintBusinessStatus(el){
    const id=el.dataset.businessStatus, parent=el.dataset.connectFrom;
    const cards=placements(id);
    const ready=c=>!!data.ready?.[c.node] && confirmed(c) && registration(c) &&
      data.now-data.reports[c.node].at+Math.max((performance.now()-observedAt)/1000,0)<30;
    const published=cards.length?cards.map(c=>c.node+" · "+(ready(c)?tr("就绪","Ready"):tr("待确认","Pending"))).join(" / "):tr("未发布","Unpublished");
    if(!parent){el.textContent=published;return;}
    const sources=placements(parent).filter(ready), targets=cards.filter(ready);
    const same=sources.some(a=>targets.some(b=>a.node===b.node));
    const linked=sources.some(a=>targets.some(b=>scopeInfo(a.node).peers.includes(b.node)));
    el.textContent=published+" · "+(same?tr("同节点可办理","Co-located"):linked?tr("已确认跨节点同域","Shared ledger confirmed"):
      tr("未核实共同办理范围","Common workspace unverified"));
    el.classList.toggle("confirmed",same||linked);
  }
  function businessStatus(id,from=""){
    const el=part("small","sw-placement");
    el.dataset.businessStatus=id;
    el.dataset.connectFrom=from;
    paintBusinessStatus(el);
    return el;
  }
  function businessDialog(id){
    const d=modal(tr("业务链与续办","Workflows & sharing"));
    d.classList.add("sw-business-dialog");
    const entries=data.catalog.filter(s=>s.business_resource);
    const fields=part("div","sw-flow-fields"), content=node("section");
    const query=part("input","",undefined,"flow-query");
    query.type="search";
    query.placeholder=tr("查找业务、动作或路径","Find workflow, action or path");
    query.setAttribute("aria-label",query.placeholder);
    let key="", current=id;
    const scope=select("flow-group",tr("场景行业","Scene industry"),[["",tr("全部行业","All industries")],
      ...Object.entries(industries).map(([id,n])=>[id,tr(...n)])],"",v=>{key=v;filter();});
    const picker=part("select","",undefined,"flow-service");
    picker.setAttribute("aria-label",tr("可办理的业务资源","Interactive resource"));
    const total=part("small","sw-flow-total");
    fields.append(scope,query,picker,total);
    d.append(fields,content);
    function filter(){
      const q=query.value.trim().toLowerCase();
      const list=entries.filter(s=>(!key||s.scene_group===key)&&(!q||
        [s.id,s.zh,s.en,s.path,profile(s)?.object,...(profile(s)?.steps||[])].join(" ").toLowerCase().includes(q)));
      picker.replaceChildren(...list.map(s=>new Option(serviceName(s)+" · "+s.id,s.id)));
      picker.disabled=!list.length;
      total.textContent=list.length+" / "+entries.length+tr(" 个行业办理入口"," workflows");
      if(list.some(s=>s.id===current))picker.value=current;
      current=picker.value;
      display();
    }
    function follow(id){
      current=id;
      key=scope.value=query.value="";
      filter();
      picker.focus({preventScroll:true});
      d.scrollTop=0;
    }
    function display(){
      content.replaceChildren();
      const item=services.get(current);
      if(!item){
        content.append(node("p",tr("没有匹配的可办理资源。请调整筛选。","No interactive resources match the filters.")));
        return;
      }
      const p=profile(item), header=part("div","sw-flow-head");
      const heading=node("div");
      heading.append(node("h3",serviceName(item)),node("code",item.path),businessStatus(item.id));
      header.append(heading);
      if(mode==="edit"){
        const addItem=button(tr("加入画布","Add to draft"),()=>{d.close();add(item.id);},"primary");
        addItem.disabled=submitting||!!cards[selected]?.services.includes(item.id);
        header.append(addItem);
      }
      content.append(header);
      if(p){
        const details=[p.object,p.capacity>0?tr("基础容量 ","Base capacity ")+p.capacity+" "+p.unit:
          tr("数量单位 ","Unit ")+p.unit,describe(item.group)];
        content.append(node("strong",details.join(" · ")),node("p",tr("可用动作随单据状态变化 · ","Actions depend on record state · ")+(p.steps||[]).join(" · ")));
      }
      if(item.mode==="workflow_capable")content.append(node("p",tr("该路径同时支持绑定场景。生效的场景绑定可能优先，请核对节点配置。","An active workflow binding can take precedence. Check node configuration.")+" "+item.template,"sw-binding"));
      const aliases=entries.filter(s=>s.id!==item.id&&s.business_resource===item.business_resource);
      if(aliases.length){
        const names=part("div","sw-controls");
        names.append(node("small",tr("同一业务对象的其他入口","Other views of these records")));
        for(const s of aliases)names.append(button(serviceName(s),()=>follow(s.id),"text-button"));
        content.append(names);
      }
      const links=routes(item);
      content.append(node("h3",tr("上下游衔接","Linked workflows")));
      if(!links.length)content.append(node("p",tr("目录未声明与其他资源的单据衔接。","No record handoff declared.")));
      for(const route of links){
        const outgoing=route.from===item.business_resource;
        const primary=services.get(outgoing?route.to:route.from);
        if(!primary?.business_resource)continue;
        const other=placements(primary.id).length?primary:entries.find(s=>
          s.business_resource===primary.business_resource&&placements(s.id).length)||primary;
        const line=part("div","sw-flow-route"), caption=node("div");
        caption.append(node("strong",(outgoing?tr("下游 · ","Downstream · "):tr("上游 · ","Upstream · "))+serviceName(other)),
          node("p",route.label),node("code",other.path),businessStatus(other.id,item.id));
        if(other!==primary)caption.append(node("small",tr("已发布的别名入口 · 主资源 ","Published alias · Canonical ")+primary.id));
        line.append(caption,button(tr("查看入口","Inspect"),()=>follow(other.id)));
        content.append(line);
      }
      content.append(node("h3",tr("节点续办范围","Workspace sharing")),
        node("p",tr("同域确认只列出心跳已互相确认的节点。续办还需要同一授权工作区和已发布路径。节点就绪和计划关联不能证明单据已提交。","Only mutual ledger confirmations qualify. Resume in the same authorized workspace at a published path. Readiness and planned links do not establish commits.")));
      const table=part("div","sw-scope-list");
      for(const n of eligible()){
        const entry=node("div");
        entry.append(node("strong",n.id),scopeLine(n.id));
        table.append(entry);
      }
      if(!table.childElementCount)table.append(node("small",tr("暂无有效登记节点","No active registrations")));
      content.append(table);
    }
    picker.onchange=()=>{current=picker.value;display();};
    query.oninput=filter;
    filter();
    d.showModal();
  }
  function position(i){
    const width=$("sw-view")?.clientWidth||730;
    const n=Math.max(1,Math.ceil((i+1)/24),Math.floor((width-14)/242));
    const start=Math.max(12,Math.round((width-Math.min(n,i+1)*242)/2));
    return {x:Math.min(5000,(i%n)*242+(i===0?start:14)),y:130+Math.floor(i/n)*208};
  }
  function arrange(list){
    const width=$("sw-view")?.clientWidth||730;
    const n=Math.min(Math.max(1,list.length),Math.max(1,Math.ceil(list.length/24),Math.floor((width-12)/242)));
    list.forEach((c,i)=>{
      c.x=Math.max(14,Math.round((width-242*n)/2)+10)+i%n*242;
      c.y=130+Math.floor(i/n)*208;
    });
  }
  function newCard(service,coords){
    if(cards.length>=nodeLimit())return message(tr("已达到本站节点上限。","Site node limit reached."),true);
    const available=eligible().find(n=>slotsFor(n.id)>0&&!cards.some(c=>c.node===n.id));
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
    if(c.services.length>=slotsFor(c.node))return message(tr("已达到单节点服务上限。","Service limit reached on this node."),true);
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
        button(tr("分批扩容","Expand in batches"),batchDialog,"","batch"),
        button(tr("版本与草稿","Revisions & drafts"),versions,"","versions"),
        button(tr("核对并部署","Review & deploy"),()=>review(),"primary","review"));
    }else{
      controls.append(button(tr("管理设备","Manage devices"),()=>openTab("nodes")),
        button(tr("载入上一版","Load previous"),()=>{
          const previous=copy(data.previous.cards);
          mode="edit";undoPoint();cards=previous;selected=cards.length?0:-1;build();
          message(tr("已将上一版载入草稿。核对并部署后才会生效。","Previous plan loaded into the draft. Review and deploy to apply."));
        },"","previous"));
      controls.lastChild.disabled=!data.previous;
      controls.append(button(tr("调查历史","Investigation history"),investigations,"","investigations"),
        button(tr("诱饵价值","Decoy value"),valueDialog,"","value"),
        button(tr("协议与隔离池验收","Protocol & pool evidence"),()=>validationDialog(),"","validation"));
    }
    controls.prepend(button(tr("AI 业务场景","AI scenes"),sceneOperations.open,"","scenes"),
      button(tr("业务链与续办","Workflows & sharing"),()=>businessDialog(),"","business"));
    bar.append(modes,controls);
    const metrics=part("div","sw-metrics",undefined,"metrics");
    const info=part("p","notice",undefined,"feedback");info.hidden=true;info.setAttribute("role","status");
    const stage=part("div","sw-stage "+mode);
    panel.append(part("section","",undefined,"auto-publish"),bar,metrics,info,part("div","sw-controls sw-trial",undefined,"trial"),part("div","sw-controls sw-trial",undefined,"batch-progress"),stage);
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
      const types=select("capability",tr("按交互能力筛选","Capability"),[
        ["",tr("全部能力","All capabilities")],["business",tr("行业办理","Industry workflows")],
        ["linked",tr("有上下游衔接","Linked workflows")],["alias",tr("同一业务的别名入口","Aliases")],
        ["workflow",tr("可绑定场景","Bindable workflows")],["fulfillment",tr("履约办理","Fulfillment")],
        ["read",tr("只读视图","Read-only views")]
      ],capabilityFilter,v=>{capabilityFilter=v;drawShelf();});
      shelf.append(part("strong","",tr("服务目录","Services"),"total"),searchBox,filters,types,part("div","sw-list",undefined,"list"));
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
    footer.append(node("small",tr("服务共用节点 HTTP 监听器。部分行业支持隔离工作区内的模拟操作。连线表示中心管理关系。","Services share a node HTTP listener. Selected industries support simulated actions in isolated workspaces. Lines represent management links.")));
    if(mode==="edit")footer.append(button(tr("重新载入已发布版本","Restore published plan"),()=>{change(()=>{cards=copy(data.plan.cards);base=data.plan.revision;selected=cards.length?0:-1;dirty=false;});},"text-button","restore"));
    panel.append(footer);
    paint();
  }
  function shelfMatches(){
    const q=search.toLowerCase().trim();
    return data.catalog.filter(s=>{
      if(group&&s.group!==group)return false;
      switch(capabilityFilter){
        case "business": if(!s.business_resource)return false;break;
        case "linked": if(!s.business_resource||!routes(s).length)return false;break;
        case "alias": if(!s.business_resource||s.business_resource===s.id)return false;break;
        case "workflow": if(s.mode!=="workflow_capable")return false;break;
        case "fulfillment": if(!fulfillment(s))return false;break;
        case "read": if(s.business_resource||s.mode!=="snapshot"||fulfillment(s))return false;break;
      }
      return !q||[s.en,s.zh,s.id,s.path,describe(s.group),s.business_resource,profile(s)?.object,...(profile(s)?.steps||[])].join(" ").toLowerCase().includes(q);
    });
  }
  function drawShelf(){
    const list=$("sw-list");list.replaceChildren();
    const filtered=shelfMatches();
    $("sw-total").textContent=tr("服务目录","Services")+" · "+filtered.length;
    let count=0;
    function more(){
      for(const s of filtered.slice(count,count+40)){
        const el=button("",()=>add(s.id),"sw-item");
        el.dataset.service=s.id;el.draggable=true;
        el.title=serviceName(s)+" · GET "+s.path+" · "+capability(s);
        el.ondragstart=e=>{e.dataTransfer.setData("text/plain",s.id);e.dataTransfer.effectAllowed="copy";};
        el.append(icon(s.group),node("span",serviceName(s)),node("span","+"));
        if(s.business_resource){
          const pair=part("div","sw-business-item");
          const inspect=button(routes(s).length?tr("联动","Linked"):tr("办理","Flow"),()=>businessDialog(s.id),"text-button");
          inspect.setAttribute("aria-label",serviceName(s)+tr(" · 业务详情"," · Workflow details"));
          pair.append(el,inspect);
          list.append(pair);
        }else list.append(el);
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
    if(data.now-a.at>=30)return [tr("回执过期","Stale"),"warn"];
    if(c.services.length&&a.failed_checks?.length)return [tr("自检失败","Check failed"),"danger"];
    if(c.services.length&&!a.checks)return [tr("已应用，待自检","Applied, untested"),"warn"];
    if(h.policy_status==="matched"&&h.state==="reported")return [tr("配置已应用","Applied"),"good"];
    if(h.policy_status!=="matched"||h.state!=="ready")return [tr("待核查","Check status"),"warn"];
    if(c.services.length&&!data.ready?.[c.node])return [tr("待核查","Check status"),"warn"];
    if(c.services.length&&!countFor(c))return [tr("自检通过，无读取","Checked, no reads"),"good"];
    return [tr("运行中","Running"),"good"];
  }
  function countFor(c){
    const r=data.reports[c.node];
    if(!confirmed(c))return null;
    return Object.values(r.counts).reduce((a,b)=>a+b,0);
  }
  function confirmed(c){
    const r=data.reports[c.node];
    return registration(c)&&r?.generation===c.generation&&r.revision===data.plan.revision&&data.now-r.at<30;
  }
  function metrics(){
    const holder=$("sw-metrics");
    const withdrawn=(data.previous?.cards||[]).filter(c=>!data.plan.cards.some(t=>t.node===c.node)&&registration(c));
    const targets=data.plan.cards.concat(withdrawn);
    const n=targets.length, done=targets.filter(confirmed).length;
    const labels=part("div","sw-stats");
    const count=rows().reduce((sum,c)=>sum+c.services.length,0);
    labels.append(part("strong","",mode==="edit"?tr("草稿","Draft"):tr("实时状态","Live")),
      node("span",rows().length+tr(" 个节点",rows().length===1?" node":" nodes")+" · "+count+tr(" 个计划实例"," planned instances")),
      node("small",tr("已登记 ","Registered ")+eligible().length+" / "+(data.max_nodes||20)));
    const status=part("div","sw-status");
    const readyCards=data.plan.cards.filter(c=>data.ready?.[c.node]&&confirmed(c));
    const readyCount=readyCards.reduce((sum,c)=>sum+c.services.length,0);
    status.append(node("span","v"+data.plan.revision+"  "+tr("部署回执 ","Acknowledged ")+done+" / "+n),
      node("small"," · "+tr("就绪节点 ","Ready nodes ")+readyCards.length+" / "+data.plan.cards.length+tr(" · 就绪实例 "," · Ready instances ")+readyCount));
    batchProgress();
    window.renderSwarmPublish?.({data,dirty,busy:submitting||!!rollout,epoch,scopeInfo});
    const trial=$("sw-trial");
    trial.hidden=!data.trial;
    if(data.trial){
      const id=data.trial.node,ready=data.ready?.[id];
      const promote=button(tr("核对后扩展","Review promotion"),()=>review("promote"),"primary","promote");
      promote.disabled=!ready||submitting;
      trial.replaceChildren(node("strong",tr("首批 ","Canary ")+id),node("small",ready?tr("当前代次已通过本机自检","Current generation passed local checks"):tr("扩展暂停。需当前代次的应用回执、策略匹配、监听就绪且自检通过。","Promotion paused until the current generation reports application, matching policy, listener readiness and passing checks.")),promote,
        button(tr("核对回退","Review rollback"),()=>review("rollback"),"","rollback"));
    }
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
      $("sw-review").disabled=submitting||!!data.trial||(!dirty&&base===data.plan.revision);
      $("sw-add").disabled=cards.length>=nodeLimit();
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
    title.append(node("span",tr("计划实例 ","Planned instances ")+c.services.length+" / "+slotsFor(c.node),"badge"));
    if(mode==="edit"){
      const choices=[["",tr("稍后绑定设备","Bind device later")],...eligible().filter(n=>!cards.some((v,i)=>i!==selected&&v.node===n.id)).map(n=>[n.id,n.label+" · "+n.id])];
      title.append(line(tr("目标设备","Device"),select("target",tr("目标设备","Device"),choices,registration(c)?c.node:"",v=>change(()=>{
        c.node=v;c.generation=eligible().find(n=>n.id===v)?.registration_version||0;
      }))));
      title.append(line(tr("响应语言","Response language"),select("language",tr("响应语言","Response language"),Object.entries(languages),c.language||"auto",v=>change(()=>{c.language=v;}))));
      if(c.services.some(isPurchase)){
        const required=part("input","",undefined,"require-purchase");required.type="checkbox";required.checked=!!c.require_purchase;
        required.disabled=!!c.require_artifact;
        required.onchange=()=>change(()=>{c.require_purchase=required.checked;});
        title.append(line(tr("采购依赖动态场景，禁用静态回退","Require dynamic purchasing, disable static fallback"),required));
      }
      if(c.services.some(isArtifact)){
        const required=part("input","",undefined,"require-artifact");required.type="checkbox";required.checked=!!c.require_artifact;
        required.disabled=!!c.require_purchase;
        required.onchange=()=>change(()=>{if(required.checked)c.require_artifact=true;else delete c.require_artifact;});
        title.append(line(tr("制品依赖动态场景，禁用静态回退","Require dynamic artifacts, disable static fallback"),required));
      }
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
    if(c.node&&registration(c))box.append(scopeLine(c.node));
    const chips=part("div","sw-inventory");
    for(const id of c.services){
      const item=services.get(id);
      const amount=confirmed(c)?data.reports[c.node].counts[id]:null;
      const chip=part("div","sw-service");
      const label=node("div");
      label.append(node("strong",serviceName(item)),node("code","GET "+item.path));
      label.append(node("small",capability(item)));
      if(item.business_resource)label.append(button(tr("查看办理与下游","Inspect workflow"),()=>businessDialog(id),"text-button sw-inspect-flow"));
      if(mode==="edit"&&reasons.has(id))label.append(node("small",planReason(reasons.get(id))));
      if(mode==="live"&&confirmed(c)){
        const report=data.reports[c.node];
        label.append(node("small",!report.checks?tr("未自检","Unchecked"):report.failed_checks?.includes(id)?tr("自检失败","Check failed"):tr("本机路由自检通过","Local route checked")));
      }
      chip.append(label);
      if(mode==="edit"){
        const remove=button("×",()=>change(()=>{c.services=c.services.filter(k=>k!==id);if(!c.services.some(isPurchase))delete c.require_purchase;if(!c.services.some(isArtifact))delete c.require_artifact;}),"text-button");
        remove.setAttribute("aria-label",tr("移除 ","Remove ")+serviceName(item));chip.append(remove);
      }else chip.append(node("small",amount??"—"));
      chips.append(chip);
    }
    if(c.services.length)box.append(chips);
    if(mode==="live"){
      const r=data.reports[c.node];
      box.append(node("small",r?tr("最近回执 ","Last acknowledgement ")+fmtTime(r.at)+" · v"+r.revision+
        tr(" · 本机路由自检 "," · Local route checks ")+(r.checks??"—")+
        tr(" · 仅统计本进程本配置读取，自检不计入访问。未验证外部可达性。"," · Reads since process or assignment change, excluding checks. External reachability is unverified."):tr("该设备尚未回报。","No acknowledgement received.")));
      if(c.require_artifact)box.append(node("small",confirmed(c)&&r?.artifact?tr("制品自检通过，修订 ","Artifact checks passed, revision ")+r.artifact.revision+" · "+r.artifact.digest.slice(0,12):tr("未核实动态制品场景。","Dynamic artifacts not verified.")));
      box.append(button(tr("响应历史","Response history"),()=>readHistory(c.node),"","read-history"));
      if(confirmed(c)&&r?.read_results){
        const reads=r.read_results, recent=node("details");
        recent.append(node("summary",tr("近期响应","Recent responses")+" · "+reads.recent.length),
          node("p",tr("生成失败 ","Render failures ")+reads.render_failed+tr(" · 写出失败 "," · Write failures ")+reads.write_failed),
          node("small",tr("本机最近 8 条。中心已保存的记录见响应历史。写出完成不证明客户端收到。","Last 8 locally. See response history for saved records. A write does not confirm receipt.")));
        const outcomes={render_failed:tr("生成失败","Render failed"),write_failed:tr("写出失败","Write failed"),write_succeeded:tr("已写出","Written"),result_unknown:tr("结果未知","Unknown")};
        for(const entry of reads.recent.slice().reverse()){
          recent.append(node("p",entry.method+" · "+entry.service+" · "+outcomes[entry.state]+" · "+entry.reason),
            node("small",entry.event_id));
        }
        box.append(recent);
      }
      if(c.services.some(isPurchase)){
        if(confirmed(c))box.append(node("small",r.purchase?tr("本机采购自检通过，修订 ","Local purchase checks passed, revision ")+(r.purchase_revision??"—")+" · "+(r.purchase_digest||"").slice(0,12):tr("未核实动态采购场景。","Dynamic purchasing not verified.")));
        box.append(button(tr("核对订单和已发回执","Reconcile order and issued receipts"),()=>purchaseJournal(c.node),"","purchase-journal"));
      }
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
        node("p",mode==="edit"?tr("从目录拖入服务，或选择行业和容量，让本机模型生成预览。","Drag in a service or choose an industry and capacity for a local model preview."):tr("登记 HTTP 探针后可在此查看心跳与部署回执。","Register an HTTP sensor to see heartbeat and rollout status.")));
      if(mode==="edit")empty.append(button(tr("生成 AI 方案","Generate a plan"),planDialog,"primary"));
      else empty.append(button(tr("前往节点","Open devices"),()=>openTab("nodes"),"primary"));
      map.append(empty);
    }else list.forEach((c,i)=>map.append(drawCard(c,i)));
    drawInspector(list);
  }
  function planReason(r){
    if(r.kind==="step")return r.after?tr("依赖 ","After ")+serviceName(services.get(r.after)):tr("业务入口","Workflow entry");
    return r.kind==="retain"?tr("保留已有覆盖","Retain coverage"):r.kind==="match"?tr("匹配需求","Goal match"):tr("补充行业覆盖","Supplemental coverage");
  }
  function planDialog(){
    const generation=epoch,revision=base;
    const current=()=>active()&&epoch===generation&&mode==="edit"&&!submitting&&!rollout&&!data.trial&&
      base===revision&&data.plan.revision===revision&&performance.now()-observedAt<30000;
    swarmAdviceDialog({tr,modal,part,button,select,line,describe,manual:manualPlanDialog,
      revision,current,services,serviceName,limit:nodeLimit(),
      capacities:()=>eligible().filter(n=>n.desired_policy.mode!=="paused").map(n=>slotsFor(n.id)).filter(Boolean).sort((a,b)=>b-a),
      fits:p=>current()&&p.revision===revision&&p.cards.every(c=>{
        const n=registration(c);
        return n&&n.desired_policy.mode!=="paused"&&c.services.length<=slotsFor(c.node);
      }),
      apply:p=>change(()=>{
        cards=copy(p.cards);arrange(cards);selected=0;reasons=new Map();
        layoutHint=()=>tr("本机模型草稿 · ","Local model draft · ")+p.model+" · "+p.call_id;
      })
    });
  }
  function manualPlanDialog(){
    const d=modal(tr("手动规则规划","Manual rule planner"));
    const form=part("form","sw-form");
    const prompt=part("textarea","",undefined,"prompt");
    prompt.required=true;prompt.maxLength=600;prompt.rows=3;
    prompt.placeholder=tr("例如，金融总部，三台设备，重点覆盖支付、办公和云资产","Example: a finance office with payments, collaboration and cloud services");
    const samples=part("div","sw-controls");
    const addGoal=term=>{prompt.value=(prompt.value+" "+term).trim();form.oninput();prompt.focus();};
    samples.append(button(tr("采购复核","Purchase review"),()=>addGoal(tr("采购复核","purchase review"))));
    for(const key of ["ics","kernel","finance","energy","telecom","cloud","compute","web3"]){
      const term=describe(key);
      samples.append(button(term,()=>addGoal(term)));
    }
    function amount(id,value,max){
      const input=part("input","",undefined,id);
      input.type="number";input.min="1";input.max=max;input.required=true;input.value=value;
      return input;
    }
    const slots=nodeLimit()*data.max_services;
    const count=amount("count",Math.min(3,nodeLimit(),eligible().length||3),nodeLimit());
    const limit=amount("limit",Math.min(12,slots,data.catalog.length),Math.min(slots,data.catalog.length));
    const maintenance=amount("maintenance",slots,slots);
    maintenance.min=0;
    const lang=select("response",tr("响应语言","Language"),Object.entries(languages),"auto",()=>{});
    const settings=part("div","sw-controls");
    const strategy=select("strategy",tr("目标","Goal"),[["wide",tr("高覆盖","Coverage")],["min",tr("最少资源","Minimum")]],"wide",()=>{});
    settings.append(line(tr("节点数","Nodes"),count),line(tr("服务预算","Service budget"),limit),line(tr("新增或迁移上限","Max additions or moves"),maintenance),line(tr("响应语言","Responses"),lang),line(tr("目标","Goal"),strategy));
    const run=button(tr("生成并放入画布","Generate draft"),null,"primary","generate");run.type="submit";
    const error=part("p","error");error.setAttribute("role","alert");
    const comparison=part("div","sw-diff",undefined,"comparison");
    comparison.setAttribute("aria-live","polite");
    const compare=button(tr("比较两种方案","Compare plans"),()=>{
      if(!form.reportValidity())return;
      const plans=[compute(true),compute(false)];
      if(!plans.every(Boolean))return;
      comparison.replaceChildren();
      plans.forEach((p,i)=>{
        const row=node("div"),ids=p.cards.flatMap(c=>c.services);
        row.append(node("strong",i?tr("高覆盖","Coverage"):tr("最少资源","Minimum")),
          node("p",[tr("服务 ","Services ")+ids.length,tr("重复 ","Duplicates ")+(ids.length-new Set(ids).size),
            tr("完整资源链 ","Complete chains ")+p.done+"/"+p.goals,tr("缺少依赖 ","Missing dependencies ")+p.missed.length,
            tr("原位保留 ","Retained in place ")+p.retained,tr("新增或迁移 ","Added or moved ")+p.changes,
            tr("撤下（含迁移） ","Removed (incl. moves) ")+p.removed].join(" · ")));
        if(p.changes>+maintenance.value)row.append(node("small",tr("超出维护预算","Maintenance limit exceeded")));
        comparison.append(row);
      });
    },"","compare");
    form.oninput=()=>{comparison.replaceChildren();error.textContent="";};
    form.append(node("p",tr("手动规则模式按关键词和容量分配服务，不调用模型。描述仅在浏览器内处理。新草稿可撤销。","Manual rules use keywords and capacity in this browser. No model is called. You can undo the draft.")),
      line(tr("业务需求","Requirements"),prompt),samples,settings,compare,comparison,error,run);
    d.append(form);
    function compute(minimal){
      error.textContent="";
      if(!prompt.value.trim()||+limit.value<+count.value||+limit.value>+count.value*data.max_services){
        error.textContent=tr("请输入业务描述，每个节点的服务范围为 ","Enter requirements. Services per node: ")+"1–"+data.max_services;return;
      }
      const rank=n=>n.desired_policy.mode==="paused"?-1:data.ready[n.id]?3:n.services.some(s=>s.name==="http"&&s.state==="ready")?2:0;
      const candidates=eligible().filter(n=>slotsFor(n.id)>0).sort((a,b)=>rank(b)-rank(a)||slotsFor(b.id)-slotsFor(a.id));
      const total=Array.from({length:+count.value},(_,i)=>slotsFor(candidates[i]?.id)).reduce((sum,n)=>sum+n,0);
      if(+limit.value>total){
        error.textContent=tr("所选节点可规划实例上限为 ","The selected nodes allow up to ")+total;return;
      }
      return swarmPlanner.plan(prompt.value, data.catalog,candidates,+count.value,+limit.value,data.groups,data.plan.cards,minimal,+maintenance.value,slotsFor);
    }
    form.onsubmit=e=>{
      e.preventDefault();
      const plan=compute(strategy.value==="min");
      if(!plan)return;
      if(plan.changes>+maintenance.value){
        error.textContent=tr("新增或迁移超出维护预算，请调整目标或预算。","Additions or moves exceed the limit. Adjust the goal or budget.");return;
      }
      d.close();
      change(()=>{
        reasons=plan.reasons;
        layoutHint=()=>[describe(plan.topic),tr("资源链 ","Resource chains ")+plan.done+"/"+plan.goals,
          tr("最少资源 ","Minimum ")+plan.minimum,tr("保留 ","Retained ")+plan.retained,tr("新增或迁移 ","Added or moved ")+plan.changes,
          plan.missed.length?tr("预算不足，缺少 ","Budget shortfall ")+plan.missed.map(id=>serviceName(services.get(id))).join(" / "):"",
          tr("仅为资源方案，动态采购还需在同一节点配置对应场景。","Planned resources only. Dynamic purchasing also needs the matching scenario on each node.")].filter(Boolean).join(" · ");
        cards=plan.cards.map(c=>({...c,language:lang.value}));
        arrange(cards);selected=0;
      });
    };
    d.showModal();prompt.focus();
  }

  // A local sequence of full, revision-bound snapshots. Each batch goes
  // through the existing review and write path. There is no background writer.
  let rollout=null, observedAt=-Infinity;
  const accepting=n=>slotsFor(n.id)>0&&n.registration==="active"&&n.desired_policy?.mode!=="paused"&&
    n.services.some(s=>s.name==="http"&&s.state==="ready"&&s.policy_status==="matched");
  function waveReady(job){
    return active()&&job===rollout&&!dirty&&!data.trial&&data.plan.revision===job.revision&&
      performance.now()-observedAt<30000&&
      job.steps[job.index].cards.every(c=>registration(c)&&c.services.length<=slotsFor(c.node))&&
      job.steps[job.index].delta.every(c=>registration(c)&&accepting(registration(c)))&&
      (!job.index||job.steps[job.index-1].delta.every(c=>data.ready?.[c.node]&&confirmed(c)&&
        data.now-data.reports[c.node].at+(performance.now()-observedAt)/1000<30));
  }
  function batchProgress(){
    const panel=$("sw-batch-progress");
    panel.replaceChildren();
    const job=rollout;
    panel.hidden=!job;
    if(!job)return;
    const done=job.index===job.steps.length;
    const stale=job.revision!==data.plan.revision||data.trial||dirty;
    const previous=job.steps[job.index-1]?.delta||[];
    const pending=previous.filter(c=>!data.ready?.[c.node]||!confirmed(c));
    const text=stale?tr("方案已变化，请停止并重新预览。","Plan changed. Stop and preview again."):
      pending.length?tr("等待本批就绪回执 · ","Waiting for readiness · ")+pending.map(c=>c.node).join(", "):
      done?tr("全部批次已通过就绪检查","All batches passed readiness checks"):
      tr("下一批 · ","Next batch · ")+job.steps[job.index].delta.map(c=>c.node).join(", ");
    panel.append(node("strong",tr("已提交批次 ","Batches submitted ")+job.index+" / "+job.steps.length),node("span",text));
    if(!done&&!stale){
      const next=button(tr("核对下一批","Review next batch"),()=>review("",job),"primary","batch-next");
      next.disabled=submitting||!waveReady(job);
      panel.append(next);
    }
    const stop=button(done?tr("关闭","Close"):tr("停止后续批次","Stop remaining batches"),()=>{rollout=null;metrics();},"text-button","batch-stop");
    stop.disabled=submitting;
    panel.append(stop);
  }
  function batchDialog(){
    if(dirty||data.trial||rollout||base!==data.plan.revision){
      message(tr("请先处理草稿、试用或现有批次，再按已发布版本扩容。","Resolve the draft, canary or current batches before expanding the published plan."),true);
      return;
    }
    const revision=data.plan.revision;
    const d=modal(tr("分批扩容","Expand in batches"));
    const form=part("form","sw-form");
    const ids=shelfMatches().map(s=>s.id);
    const nodes=eligible(),cap=data.max_services;
    const picked=new Set(nodes.filter(accepting).map(n=>n.id));
    const targets=part("fieldset","sw-batch-targets");
    targets.append(node("legend",tr("目标节点 · 已用 / 上限","Targets · Used / limit")));
    for(const n of nodes){
      const used=data.plan.cards.find(c=>c.node===n.id)?.services.length||0;
      const cb=node("input");cb.type="checkbox";cb.value=n.id;
      cb.checked=picked.has(n.id);cb.disabled=!cb.checked;
      cb.onchange=()=>{if(cb.checked)picked.add(n.id);else picked.delete(n.id);preview();};
      const label=node("label");
      label.append(cb,node("span",n.id+" · "+used+" / "+slotsFor(n.id)+(cb.disabled?tr(" · 暂不可分配"," · Unavailable"):"")));
      targets.append(label);
    }
    const fields=part("div","sw-controls");
    function amount(id,label,value,max){
      const input=part("input","",undefined,"batch-"+id);
      input.type="number";input.required=true;input.min=1;input.max=Math.max(1,max);input.value=value;
      fields.append(line(label,input));
      return input;
    }
    const copies=amount("copies",tr("每项服务目标副本","Copies per service"),1,nodes.length);
    const budget=amount("budget",tr("最多新增实例","Max new instances"),Math.max(1,Math.min(cap,ids.length)),nodes.length*cap);
    const size=amount("size",tr("每批节点数","Nodes per batch"),1,nodes.length);
    const status=part("p","",undefined,"batch-capacity");
    status.setAttribute("role","status");
    const diff=part("div","sw-diff",undefined,"batch-preview");
    const run=button(tr("核对第一批","Review first batch"),null,"primary","batch-review");run.type="submit";
    const scope=[group?describe(group):tr("全部领域","All industries"),search.trim()].filter(Boolean).join(" · ");
    form.append(node("p","v"+revision+" · "+scope+" · "+ids.length+" / "+data.catalog.length+tr(" 项目录服务"," catalog services")),
      node("small",tr("按画布目录筛选追加模拟 HTTP 服务。副本分布在不同节点，共用已有监听器。保留原有服务、语言和业务绑定。","Append simulated HTTP services on separate nodes using existing listeners. Existing services, languages and workflow bindings stay in place.")),
      targets,fields,status,diff,node("small",tr("每批需明确批准。上一批就绪后才能继续。停止或退出不会回退已发布批次。","Approve each batch after the previous batch is ready. Stopping or signing out leaves published batches in place.")),run);
    function preview(){
      run.disabled=true;
      diff.replaceChildren();
      const selected=nodes.filter(n=>picked.has(n.id));
      if(!selected.length||!ids.length){
        status.textContent=tr("请选择有就绪 HTTP 和匹配策略的节点，并检查服务目录筛选。","Select a ready HTTP node with matching policy and check the catalog filter.");return;
      }
      copies.max=size.max=selected.length;
      if(!form.checkValidity()){
        status.textContent=tr("请检查副本、预算与批量。副本数和每批节点数不能超过选中节点数。","Check the budget, copies and batch size against selected nodes.");return;
      }
      if(dirty||rollout||revision!==data.plan.revision||data.trial||data.plan.cards.some(c=>!registration(c))||
        selected.some(n=>!data.nodes.some(v=>v.id===n.id&&v.registration_version===n.registration_version&&accepting(v)))){
        status.textContent=tr("登记、状态或版本已变化，请刷新后重新预览。","A registration, readiness or revision changed. Refresh the preview.");return;
      }
      const result=swarmPlanner.expand(data.plan.cards,selected,ids,slotsFor,+copies.value,+budget.value,+size.value);
      if(!result){status.textContent=tr("容量不足，请先核对现有配置。","Check existing assignments against node capacity.");return;}
      status.textContent=[tr("可用容量 ","Free slots ")+result.free,tr("新增实例 ","New instances ")+result.added,
        tr("未满足副本 ","Unfilled copies ")+result.missing,tr("涉及节点 ","Affected nodes ")+result.changed,
        tr("批次 ","Batches ")+result.batches.length].join(" · ");
      for(const [i,step] of result.batches.entries()){
        const row=node("section");
        row.append(node("strong",tr("第 ","Batch ")+(i+1)+tr(" 批","")));
        for(const c of step.delta){
          const used=step.cards.find(v=>v.node===c.node).services.length;
          row.append(node("p",c.node+" · g"+c.generation+" · "+(used-c.added.length)+" → "+used+" / "+slotsFor(c.node)),
            node("small","+ "+c.added.map(id=>serviceName(services.get(id))).join(" · ")));
        }
        diff.append(row);
      }
      run.disabled=!result.added;
      return result;
    }
    form.oninput=preview;
    form.onsubmit=e=>{
      e.preventDefault();
      const plan=preview();
      if(!plan?.added)return;
      const layout=copy(plan.batches.at(-1).cards);
      arrange(layout);
      for(const step of plan.batches)step.cards=step.cards.map((card,i)=>Number.isInteger(card.x)?card:{...card,x:layout[i].x,y:layout[i].y});
      rollout={steps:plan.batches,index:0,revision};
      d.close();
      metrics();
      review("",rollout);
    };
    d.append(form);preview();d.showModal();
  }

  function review(action="",job=null){
    if(job&&!waveReady(job))return;
    if(!action&&(data.trial||base!==data.plan.revision))return message(tr("请先处理试用或载入已发布版本。","Resolve the canary or restore the published plan."),true);
    const desired=copy(job?job.steps[job.index].cards:action==="promote"?data.trial.desired:action==="rollback"?data.rollback:cards),version=data.plan.revision,gen=epoch;
    if(desired.some(c=>!registration(c)||!c.services.length))return message(tr("每个节点都要绑定已登记设备，并至少选择一项服务。","Bind each node to a registered device and choose at least one service."),true);
    if(!action&&desired.some(c=>c.services.length>slotsFor(c.node)))return message(tr("计划超出设备报告的容量，请调整分配。","Plan exceeds reported node capacity. Adjust assignments."),true);
    const d=modal(tr("核对部署","Review deployment"));
    if(job)d.append(node("strong",tr("本次仅提交批次 ","Submit batch ")+(job.index+1)+" / "+job.steps.length+" · "+job.steps[job.index].delta.map(c=>c.node).join(", ")));
    d.append(node("p",tr("这将替换本站的企业 HTTP 服务配置。在线探针通过心跳自动应用，离线设备重连后应用。","This replaces the site's enterprise HTTP plan. Online sensors apply it on heartbeat. Offline devices apply it on reconnect.")));
    const items=part("div","sw-diff");
    const candidates=[["",tr("整站应用","Whole site")]];
    for(const c of desired){
      const item=node("section");
      const before=data.plan.cards.find(v=>v.node===c.node);
      const added=c.services.filter(id=>!before?.services.includes(id)),removed=before?.services.filter(id=>!c.services.includes(id))||[];
      const changed=!before||added.length||removed.length||before.generation!==c.generation||before.language!==c.language||!!before.require_purchase!==!!c.require_purchase||!!before.require_artifact!==!!c.require_artifact||before.services.join()!==c.services.join();
      if(changed)candidates.push([c.node,tr("仅试用 ","Canary only · ")+c.node]);
      item.append(node("strong",c.node+" · "+(before?"g"+before.generation+" "+languages[before.language||"auto"]+" → ":"")+"g"+c.generation+" "+languages[c.language||"auto"]));
      if(!changed)item.append(node("small",tr("配置不变","No service changes")));
      if(before?.require_purchase||c.require_purchase)item.append(node("small",c.require_purchase?tr("必需动态采购，缺少业务自检不扩展。","Dynamic purchasing required. Promotion needs business checks."):tr("将允许回退为静态样本。","Static fallback will be allowed.")));
      if(before?.require_artifact||c.require_artifact)item.append(node("small",c.require_artifact?tr("必需动态制品，缺少业务自检不扩展。","Artifact checks required for promotion."):tr("制品改为静态快照。","Artifacts will use static snapshots.")));
      if(added.length)item.append(node("p","+ "+added.map(id=>serviceName(services.get(id))).join(" · ")));
      if(removed.length)item.append(node("p","− "+removed.map(id=>serviceName(services.get(id))).join(" · ")));
      item.append(node("small",c.services.map(id=>serviceName(services.get(id))).join(" · ")));
      items.append(item);
    }
    for(const c of data.plan.cards.filter(c=>!desired.some(t=>t.node===c.node)))items.append(node("p",tr("撤下服务 · ","Withdraw services · ")+c.node,"notice error"));
    const agree=part("input","",undefined,"approve");agree.type="checkbox";
    const check=node("label");check.append(agree,tr("已核对目标与变更，确认发布此版本","I reviewed the targets and approve this revision"));
    const submit=button(tr("确认部署","Deploy"),null,"primary","publish");
    const error=node("p",undefined,"error");error.setAttribute("role","alert");
    const required=action!=="rollback"&&desired.some(c=>c.require_purchase||c.require_artifact);
    let checked=!required, ready=!required;
    const canSubmit=()=>checked&&(ready||(!action&&first.value!==""));
    submit.disabled=true;
    agree.onchange=()=>{submit.disabled=!agree.checked||submitting||!canSubmit();};
    const first=select("scope",tr("应用范围","Rollout"),candidates,"",()=>{agree.checked=false;submit.disabled=true;});
    if(action)d.append(node("strong",action==="promote"?tr("扩展到完整方案","Promote entire plan"):tr("恢复试用前的有效节点，跳过撤销或换代设备。","Restore pre-trial active nodes. Revoked or rotated devices are excluded.")));
    else if(!job&&candidates.length>1)d.append(line(tr("应用范围","Rollout"),first),node("small",tr("试用只应用所选节点。其余变更（含撤下）需再次确认。","Only the canary changes initially. Other changes, including withdrawals, require a second approval.")));
    d.append(items);
    if(required){
      const summary=part("div","notice",undefined,"preflight");
      summary.setAttribute("role","status");
      summary.textContent=tr("正在核对业务绑定…","Checking workflow bindings…");
      d.append(summary);
      agree.disabled=true;
      const issues={
        node_unavailable:["节点不可用","Node unavailable"],generation_mismatch:["节点代次已变","Node generation changed"],
        missing_bundle:["未装载场景包","Missing bundle"],template_mismatch:["业务模板不符","Wrong template"],
        site_mismatch:["站点不符","Wrong site"],
        version_mismatch:["应用版本不匹配","Applied revision mismatch"],missing_asset:["缺少上游资产或快照","Missing asset or snapshot"],
        permission_missing:["权限或策略不满足","Permission or policy missing"],expired:["已过期","Expired"],
        step_missing:["缺少业务步骤","Missing workflow step"]
      };
      json("/api/v1/swarm",{method:"PUT",body:JSON.stringify({action:"preflight",expected:version,cards:desired})}).then(report=>{
        if(!d.open||!active()||gen!==epoch)return;
        if(report.revision!==version||!Array.isArray(report.checks)||!report.checks.length)throw new Error();
        checked=true;
        ready=report.ok===true&&report.checks.every(item=>item.reason==="ok");
        summary.textContent=ready?tr("业务绑定已核对","Workflow bindings verified")+" · "+report.checks.length:
          tr("正式发布受阻。请先解决以下问题或选择单节点试用。","Full rollout blocked. Resolve the issues below or select a canary.");
        const missing={upstream_data:["缺少上游数据","Missing upstream data"],snapshot:["缺少快照","Missing snapshot"],alias:["缺少业务别名","Missing business alias"]};
        for(const item of report.checks.filter(item=>item.reason!=="ok")){
          const detail=item.reason==="missing_asset"&&missing[item.dependency];
          summary.append(node("p",item.node+" · "+item.service+" · "+tr(...(detail||issues[item.reason]||["待核对","Unverified"]))));
        }
        agree.disabled=!ready&&(!!action||candidates.length===1);
      }).catch(()=>{
        if(d.open&&active()&&gen===epoch)summary.textContent=tr("未取得有效预检结果，请关闭后重试。","No valid preflight results. Close and retry.");
      });
    }
    d.append(check,error,submit);
    onTask(submit,"click",async()=>{
      if(!agree.checked||submitting||gen!==epoch||!active()||!canSubmit())return;
      if(job&&!waveReady(job)){
        agree.checked=false;submit.disabled=true;
        error.textContent=tr("节点状态或版本已变化，请关闭并重新核对。","Readiness or revision changed. Close and review again.");
        return;
      }
      submitting=true;agree.disabled=submit.disabled=true;
      try{
        const reply=await write({action:first.value?"trial":action,node:first.value,expected:version,cards:desired});
        if(!active()||gen!==epoch)return;
        if(job){
          if(reply.revision!==version+1)throw new Error(tr("未确认发布版本，请刷新。","Revision unconfirmed. Refresh before continuing."));
          job.index++;
          job.revision=reply.revision;
        }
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
  const write=payload=>json("/api/v1/swarm",{method:"PUT",body:JSON.stringify({...payload,confirm:true})});
  function evidenceWindow(title,render){
    const d=modal(title),holder=part("div","sw-form");
    const status=node("p",tr("正在读取…","Loading…"),"muted");
    const run=async task=>{
      if(!d.open||holder.inert)return;
      holder.inert=true;
      status.textContent="";
      try{await task();}
      catch(e){status.textContent=e.message;status.className="error";}
      finally{holder.inert=false;}
    };
    d.append(holder,status);d.showModal();
    run(()=>render(d,holder,run));
  }
  function historyPages(title,path,render){
    evidenceWindow(title,async(d,box,run)=>{
      const cursors=[0];
      async function page(before,move){
        const data=await json(path+"&limit=25"+(before?"&before="+before:""));
        if(!d.open)return;
        if(!Array.isArray(data.items)||!Number.isSafeInteger(data.next_before)||data.next_before<0)
          throw new Error(tr("无法核对历史分页。","Could not verify history page."));
        if(move===1)cursors.push(before);
        if(move===-1)cursors.pop();
        const list=part("div","sw-diff"), nav=part("div","sw-controls");
        const prev=button(tr("上一页","Previous"),()=>run(()=>page(cursors.at(-2),-1)));
        const next=button(tr("下一页","Next"),()=>run(()=>page(data.next_before,1)));
        prev.disabled=cursors.length===1;
        next.disabled=!data.next_before;
        nav.append(prev,node("span",tr("第 "+cursors.length+" 页","Page "+cursors.length)),next);
        box.replaceChildren();
        render(data,box,list,run,d);
        if(!data.items.length)list.append(node("p",tr("暂无已保存记录。","No saved records.")));
        box.append(list,nav);
      }
      await page(0,0);
    });
  }
  function readHistory(id){
    historyPages(tr("响应历史","Response history"),"/api/v1/swarm?view=read-history&node="+encodeURIComponent(id),(data,box,list)=>{
      box.append(node("strong",id+tr(" · 累计保存 "," · Recorded ")+data.total+tr(" · 原件已清理 "," · Originals removed ")+data.missing),
        node("small",tr("只展示中心已收到且仍可核对的结果。缺报时状态未知，本地写出成功不等于完成复核。","Only retained results received by the hub are shown. Unreported outcomes are unknown. Writes do not confirm review.")));
      const states={render_failed:tr("生成失败","Render failed"),write_failed:tr("写出失败","Write failed"),write_succeeded:tr("已写出，接收未知","Written, receipt unknown")};
      for(const item of data.items){
        const row=node("section");
        row.append(node("strong",[item.method,item.service,states[item.state]||tr("未知","Unknown")].join(" · ")),
          node("p",["g"+item.generation,"v"+item.plan_revision,item.reason,fmtTime(item.recorded)].join(" · ")), node("code",item.event_id));
        list.append(row);
      }
    });
  }
  function investigations(){
    const path="/api/v1/swarm?view=investigations";
    const states={missing:tr("缺证","Missing evidence"),confirmed:tr("确认","Confirmed"),review:tr("待复核","Needs review")};
    const reasons={
      origin_missing:tr("缺少来源原件","Origin missing"),destination_missing:tr("缺少接收原件","Destination missing"),
      evidence_supplemented:tr("已补齐原件","Evidence supplied"),evidence_withdrawn:tr("依据已撤回","Evidence withdrawn"),
      handoff_revoked:tr("交接已撤销","Handoff revoked"),handoff_expired:tr("交接已过期","Handoff expired"),
      generation_changed:tr("设备已换代","Device rotated"),evidence_pruned:tr("原件已清理","Evidence pruned")
    };
    const line=item=>["#"+item.watermark,"r"+item.revision,states[item.status]||tr("未知","Unknown"),reasons[item.reason]||item.reason,fmtTime(item.recorded_at)].join(" · ");
    historyPages(tr("调查历史","Investigation history"),path,(data,box,list,run,d)=>{
      box.append(node("small",tr("按记录顺序显示。查看当时依据只回放该水位及之前的修订，历史结论不授予当前权限。","Ordered by recording time. Each review shows revisions up to that watermark. Historical decisions grant no current access.")));
      for(const item of data.items){
        const row=node("section"), detail=node("div");
        const inspect=button(tr("查看当时依据","Review at this point"),()=>run(async()=>{
          const q=new URLSearchParams({origin:item.origin_event,generation:item.generation,watermark:item.watermark});
          const history=await json(path+"&"+q);
          if(!d.open||!detail.isConnected)return;
          detail.replaceChildren(...history.items.map(entry=>node("p",line(entry))));
          const effective=node("input"),when=new Date(item.recorded_at*1000),answer=node("div");
          effective.type="datetime-local";effective.step="1";
          if(Number.isFinite(when.valueOf()))effective.value=new Date(when.valueOf()-when.getTimezoneOffset()*60000).toISOString().slice(0,19);
          const label=node("label",tr("有效时点","Effective time"));label.append(effective);
          const query=button(tr("按有效时点复核","Review effective time"),()=>run(async()=>{
            const at=new Date(effective.value).valueOf()/1000;
            if(!Number.isFinite(at)||at<0){answer.replaceChildren(node("p",tr("请选择有效时间。","Choose a valid time.")));return;}
            const pointQuery=new URLSearchParams(q);pointQuery.set("effective_at",String(at));
            const result=await json(path+"&"+pointQuery);
            if(!d.open||!answer.isConnected)return;
            const point=result.as_of;
            const unavailable=point.history_availability==="history_retired"?tr("原调查历史已依据签名留存证明清理。","The original history was retired with a signed retention receipt."):
              point.history_availability==="history_unavailable"?tr("已签名调查历史当前不可用，需复核恢复资料。","A signed investigation history is unavailable. Review recovery material."):
                tr("该时点未保留可确认的调查决定。","No retained decision is known for this time.");
            answer.replaceChildren(node("p",tr("知识水位 ","Knowledge watermark ")+point.knowledge_watermark+" · "+fmtTime(point.effective_at)),
              node("p",point.decision?line(point.decision):unavailable));
          }));
          detail.append(label,query,answer);
        }));
        row.append(node("strong",line(item)),node("p",item.node_id+" · g"+item.generation),
          node("code",item.origin_event+" → "+(item.destination_event||"—")),inspect,detail);
        list.append(row);
      }
    });
  }
  function purchaseJournal(id){
    evidenceWindow(tr("采购修订与回执核对","Purchase revisions and receipts"),async(d,box)=>{
      const journal=await json("/api/v1/swarm?view=purchase&node="+encodeURIComponent(id));
      if(!d.open)return;
      const p=journal.current;
      box.append(node("strong",id+" · "+journal.version+" · g"+journal.generation),
        node("p",p?[p.number,"r"+p.revision,p.warehouse,p.approval,tr("预算预留 ","Reserved ")+p.reserved_cny+"/"+p.budget_cny+" CNY",tr("分配 ","Allocated ")+p.allocated_units+"/"+p.units].join(" · "):tr("当前没有可读取的动态采购单。","No dynamic order is currently available.")),
        node("p",tr("最近复核事件 ","Recent events checked ")+journal.scanned+"/200 · "+tr("本部署代次留存回执 ","Retained receipts for this deployment ")+journal.receipts+" · "+tr("不一致 ","Diverged ")+journal.diverged),
        node("small",tr("仅统计已保留的成功读取，回执还须有关联的来源事件。缺少记录不能判定未曾发生。","Only retained successful reads are reconciled. Receipts also require an origin event. Missing records are inconclusive.")));
      const results={matches:tr("与修订一致","Matches revision"),receipt:tr("已发回执","Issued receipt"),snapshot:tr("符合历史快照","Matches historical snapshot"),missing_origin:tr("来源已缺失","Origin missing"),diverged:tr("事实不符","Diverged")};
      const list=part("div","sw-diff");
      for(const read of journal.records){
        const row=node("section");
        row.append(node("strong",[read.number,"r"+read.revision,read.protocol,results[read.result]].join(" · ")),
          node("p",tr("观测 ","Observed ")+new Date(read.observed_at).toLocaleString()+" · "+tr("快照 ","Snapshot ")+new Date(read.snapshot_at).toLocaleString()),node("code",read.event_id));
        list.append(row);
      }
      box.append(list);
    });
  }
  function versions(){
    evidenceWindow(tr("版本与草稿","Revisions & drafts"),async(d,box,run)=>{
      const {history:releases,draft}=await json("/api/v1/swarm?view=history");
      if(!d.open)return;
      const save=button(tr("保存当前草稿","Save draft"),()=>run(async()=>{
        await write({action:"draft",expected:base,cards,draft:draft?.draft||0});
        d.close();versions();
      }),"","save");
      save.disabled=base!==data.plan.revision||cards.some(c=>!registration(c)||!c.services.length);
      box.append(save,node("small",tr("个人草稿仅保存已绑定的方案。可从最近 30 版载入，重新核对后应用。","Private drafts require bound nodes. Load any of the last 30 revisions for review.")));
      const entries=part("div","sw-diff");
      for(const item of [draft,...releases].filter(Boolean)){
        const row=node("section");
        row.append(node("strong",(item.draft?tr("草稿 #","Draft #")+item.draft+" · ":"")+"v"+item.revision+" · "+(item.owner||"—")),
          node("p",[item.created?fmtTime(item.created):"",evidenceLabel(item.action),item.cards.map(c=>c.node+" × "+c.services.length).join(", ")].filter(Boolean).join(" · ")),
          button(tr("载入画布","Load draft"),()=>{
            d.close();
            change(()=>{cards=copy(item.cards);base=data.plan.revision;selected=cards.length?0:-1;reasons=new Map();});
          }));
        entries.append(row);
      }
      box.append(entries);
    });
  }
  function valueDialog(){
    evidenceWindow(tr("诱饵价值与复核工时","Decoy value & effort"),async(d,box,run)=>{
      const days=select("days",tr("窗口","Window"),[1,7,14,30,45].map(n=>[n,n+tr(" 天"," days")]),1,()=>run(load));
      const output=part("div","sw-diff");
      box.append(line(tr("相邻等长窗口","Adjacent windows"),days),
        node("small",tr("HTTP 按会话，Agent 按执行标识去重。任务在两个窗口内首次保留已确认恶意证据时计一次。仅在每小时有同源观测时比较，建议不自动执行。","HTTP uses sessions, Agent uses execution IDs. Count each task’s first retained malicious finding across both windows. Comparisons require hourly source observations. Recommendations require review.")),output);
      async function load(){
        const {items,from,mid,through}=await json("/api/v1/swarm?view=value&days="+days.value);
        if(!d.open)return;
        output.replaceChildren(node("p",fmtTime(from)+" → "+fmtTime(mid)+" → "+fmtTime(through)));
        if(!items.length)output.append(node("p",tr("暂无诱饵。","No decoys.")));
        const advice={observe:["继续观察","Observe"],inactive:["未投放","Inactive"],review:["人工复核","Review"],rotate:["建议轮换","Consider rotation"],withdraw:["建议撤回","Consider withdrawal"]};
        for(const item of items){
          const row=node("section");
          row.append(node("strong",item.label+" · v"+item.version+" · "+tr(...advice[item.action])),
            node("small",item.observed_hours+" / "+(+days.value*48)+tr(" 小时 · "," hours · ")+(item.complete?tr("当前版本覆盖两个窗口","Current revision spans both windows"):tr("窗口或来源不完整，暂停比较","Incomplete window or source, comparison withheld"))));
          for(const [name,a] of [[tr("本期","Current"),item.current],[tr("上期","Previous"),item.previous]]){
            const rate=item.complete&&a.tasks?(100*a.evidence/a.tasks).toFixed(1):"—";
            const cost=item.complete&&a.cases&&!a.effort_missing?(a.minutes/a.cases).toFixed(1):"—";
            row.append(node("p",[name+" · "+a.hits+tr(" 次命中"," hits"),a.tasks+tr(" 个任务"," tasks"),
              tr("重复 ","Repeats ")+a.repeats,tr("来源缺失 ","Unlinked ")+a.missing,tr("已确认 ","Confirmed ")+a.confirmed,
              tr("正常命中工时 ","Benign minutes ")+a.benign_minutes,tr("缺工时 ","Missing effort ")+a.effort_missing,
              tr("证据/百任务 ","Evidence per 100 ")+rate,tr("分钟/锚点案件 ","Minutes per anchored case ")+cost].join(" · ")));
          }
          const list=node("div");
          row.append(button(tr("登记已判定命中的工时","Record reviewed hit effort"),()=>run(async()=>{
            const {reviews}=await json("/api/v1/swarm?view=value&days="+days.value+"&id="+encodeURIComponent(item.id));
            list.replaceChildren();
            if(!reviews.length)list.append(node("small",tr("尚无人工判定，请先在诱饵管理中复核。","Review hits in decoy management first.")));
            for(const h of reviews){
              const minutes=part("input","");minutes.type="number";minutes.min=0;minutes.max=1440;minutes.value=h.version?h.minutes:"";minutes.required=true;
              list.append(node("code",h.event),line(evidenceLabel(h.disposition)+" · "+tr("分钟","Minutes"),minutes),button(tr("保存","Save"),()=>run(async()=>{
                if(!minutes.reportValidity())return;
                await write({action:"effort",expected:h.version,effort:{event:h.event,minutes:+minutes.value}});
                await load();
              })));
            }
          })),list);
          output.append(row);
        }
      }
      await load();
    });
  }
  async function caseEvidence(id){
    if(!siteAdministrator()||!validCaseID(id))return;
    wantLive=true;
    await openTab("swarm");
    if(active()&&data)validationDialog(id);
  }
  function validationDialog(caseID=""){
    evidenceWindow(tr("授权验收记录","Authorized validation records"),async(d,box,run)=>{
      const {catalog,records,by_mode,comparisons}=await json("/api/v1/swarm?view=validation"+(caseID?"&case_id="+encodeURIComponent(caseID):""));
      if(!d.open)return;
      const summary=part("div","sw-diff");
      for(const [mode,v] of Object.entries(by_mode)){
        summary.append(node("strong",evidenceLabel(mode)+" × "+v.records),node("p",[
          tr("缺回放 ","Missing replay ")+v.missing,tr("有残留 ","Residue ")+v.residue,tr("未知 ","Unknown ")+v.unknown,
          ...(mode==="pool"?[tr("已绑定案件快照 ","Bound to case snapshot ")+v.case_bound,tr("未清理核实 ","Unverified cleanup ")+v.uncleared,tr("中断后收回 ","Recovered ")+v.recovered,
            tr("平均预留核秒 ","Mean reserved CPU seconds ")+(v.reserved_cpu_seconds/v.records).toFixed(1)]:[])].join(" · ")));
      }
      if(!records.length)summary.append(node("p",tr("还没有授权记录，现场验收未知。","No authorized records. Field validation unknown.")));
      for(const p of comparisons)summary.append(node("p",[p.Task,p.Release,evidenceLabel(p.Mode),p.Clients+tr(" 个客户端"," clients"),evidenceLabel(p.Verdict)].join(" · ")));
      for(const v of records){
        const row=node("details");
        row.append(node("summary",[v.protocol,evidenceLabel(v.mode),v.client,v.release,evidenceLabel(v.outcome),fmtTime(v.at),v.lease_proof?tr("已核对案件快照","Case snapshot matched"):v.replay_event?tr("已关联回放事件","Replay event linked"):tr("人工登记","Attested")].join(" · ")),node("pre",JSON.stringify(v,null,2)));
        summary.append(row);
      }
      const form=part("form","sw-form");
      const mode=select("mode",tr("模式","Mode"),["protocol","exec","pty","directory","pool"].map(v=>[v,evidenceLabel(v)]),"protocol",rebuild);
      const protocol=select("protocol",tr("协议","Protocol"),catalog.services.map(s=>[s.protocol,s.protocol]),"http",rebuild);
      const fields=node("div"),outcome=select("outcome",tr("结果","Outcome"),[["unknown",tr("未核实","Unknown")],["pass",tr("通过","Pass")],["fail",tr("失败","Fail")]],"unknown",toggleReason);
      const reason=node("input");reason.maxLength=64;
      const auth=node("input"),release=node("input"),client=node("input"),proof=node("input"),observed=node("input");
      auth.id="sw-authorization";client.id="sw-client";
      for(const input of [auth,client,release,proof,observed])input.required=true;
      observed.type="datetime-local";proof.pattern="[0-9a-f]{64}";release.value=catalog.release;
      for(const input of [reason,auth,client,release])input.pattern="[A-Za-z0-9][A-Za-z0-9._\\-]{0,63}";
      const supplemental={};
      let leaseEvidence,replayEvent;
      const time=at=>{
        const date=new Date(at);
        return new Date(date-date.getTimezoneOffset()*60000).toISOString().slice(0,19);
      };
      observed.step=1;
      function toggleReason(){reason.required=outcome.value!=="pass";reason.disabled=!reason.required;}
      function localReport(){
        const browse=part("input","","","proof-file");browse.type="file";browse.accept=".json,.jsonl,.ndjson";
        const matches=node("div");
        fields.append(line(mode.value==="pool"?tr("从本机 pool status JSON 提取","Read local pool status JSON"):tr("从本机 go test -json 提取","Read local go test -json output"),browse),matches);
        browse.onchange=()=>run(async()=>{
          matches.replaceChildren();
          if(!browse.files.length)return;
          const file=browse.files[0];
          if(file.size>8*1024*1024||!crypto.subtle)throw new Error(tr("需安全上下文，文件上限 8 MiB。","Requires a secure context and a file up to 8 MiB."));
          const raw=await file.text();
          leaseEvidence=undefined;
          const candidates=[];
          if(mode.value==="pool"){
            for(const lease of JSON.parse(raw).leases||[]){
              const end=lease.events?.find(e=>e.state==="finalizing");
              const last=lease.events?.at(-1);
              if(!end||!last||!/^case-[a-f0-9-]{36}$/.test(lease.request?.task)||!["destroyed","quarantined"].includes(last.state)||last.state!==lease.state)continue;
              if(!lease.request.case_replay||!lease.request.replay_world)continue;
              candidates.push({label:lease.id+" · "+lease.state,raw:JSON.stringify(lease),set:()=>{
                leaseEvidence={before_sha256:lease.request.before_sha256,after_sha256:lease.after_sha256,image_sha256:lease.image_sha256,
                  case_result:lease.case_result,seconds:lease.request.seconds,effective_seconds:lease.effective_seconds,
                  events:lease.events.map(({state,reason,at})=>({state,reason,at}))};
                supplemental.event_id.value=lease.request.task.slice(5);
                supplemental.lease.value=lease.id;
                supplemental.end.value=end.reason;
                supplemental.cleanup.value=last.reason;
                supplemental.replay.value=lease.case_result==="matched"&&lease.after_sha256?"present":lease.case_result==="missing"?"missing":"unknown";
                supplemental.residue.value="unknown";
                supplemental.reserved_cpu_seconds.value=lease.effective_seconds*lease.request.vcpus;
                observed.value=time(last.at);
                outcome.value="unknown";reason.value="residue_unchecked";
              }});
            }
          }else {
            const tests=catalog.services.find(p=>p.protocol===protocol.value).client_regressions.flatMap(s=>s.match(/Test[A-Za-z0-9_]+/g)||[]);
            const packageFor=test=>/^Test(SSH|DeviceHandoff)/.test(test)?"terminal":/^Test(HTTP|MCP|NormalModels|LocalResource)/.test(test)?"sensor":/^Test(DNS|Postgres|MQTT|Modbus)/.test(test)?"localproto":"lureproto";
            const lowGroup=["redis","mysql"].includes(protocol.value)?"RedisAndMySQL":"FTPAndSMTP";
            for(const row of raw.split(/\r?\n/)){
              if(!row.trim())continue;
              const entry=JSON.parse(row);
              const test=entry.Test?.split("/")[0];
              if(!tests.includes(test)||!["pass","fail","skip"].includes(entry.Action)||entry.Package!=="github.com/Coff0xc/sahara/internal/"+packageFor(test))continue;
              if(test==="TestLowInteractionClients"?entry.Test!==test+"/"+lowGroup&&!(entry.Test===test&&entry.Action==="skip"):entry.Test!==test)continue;
              candidates.push({label:entry.Test+" · "+entry.Action,raw:row,set:()=>{
                observed.value=time(entry.Time);client.value=entry.Test.replace("/",".");
                outcome.value=entry.Action==="skip"?"unknown":entry.Action;
                reason.value=entry.Action==="skip"?"skipped":entry.Action==="fail"?"regression_failed":"";
              }});
            }
          }
          if(!candidates.length)throw new Error(tr("没有匹配的测试或已结束租约。","No matching tests or completed leases."));
          const pick=select("result",tr("证据条目","Evidence item"),[["",tr("选择记录","Select record")],...candidates.map((c,i)=>[i,c.label])],"",i=>run(async()=>{
            if(i==="")return;
            const selected=candidates[i];
            const digest=await fleetHash(new TextEncoder().encode(selected.raw));
            selected.set();toggleReason();proof.value=digest;
          }));
          matches.append(pick,node("small",mode.value==="pool"?tr("仅导入案件回放租约。提交时中心重建已签名案件输入，核对摘要、核秒与生命周期。原文件留在本机。","Only case replay leases are eligible. The hub rebuilds the signed case input and checks the digest, CPU reservation and lifecycle. The file stays local."):tr("摘要取选中的测试结果行。请核对来源、版本和授权，原文件不会上传。","Digest covers the selected test line. Verify source, release and authorization. The file stays local.")));
        });
      }
      function localReplay(){
        const id=part("input","",undefined,"replay-session"),out=node("div");
        id.pattern="[a-f0-9-]{36}";
        const read=button(tr("读取授权回放","Read authorized replay"),()=>run(async()=>{
          if(!id.value||!id.reportValidity()||!auth.reportValidity())return;
          const session=id.value,rows=[];
          let after=0,through;
          out.replaceChildren();
          do{
            const page=await json("/api/v1/sessions/"+encodeURIComponent(session)+"/evidence?after="+after+(through?"&through="+through:""),{method:"POST"});
            if(!d.open)return;
            through??=page.through;
            if(page.session_id!==session||page.through!==through||page.transport!=="ssh"||page.unavailable_events||page.events_without_evidence||through>1000||page.has_more&&page.next_seq<=after){
              throw new Error(tr("需要完整、至多 1000 条事件的 SSH 演练回放。","A complete SSH training replay of up to 1,000 events is required."));
            }
            rows.push(...page.items);
            if(!page.has_more)break;
            after=page.next_seq;
          }while(after<through);
          const entries=[];
          for(const item of rows){
            const obs=item.observation,t=obs?.terminal;
            if(item.terminal_extent!=="checked"||!t||t.input_rejected||t.metadata_only||t.output_truncated)continue;
            if(mode.value==="directory"?t.action!=="directory":t.channel_mode!==mode.value||t.action!=="command")continue;
            const command=t.stdin.trim();
            if(!["pwd","ls","ls -l","ls -a","ls -la"].includes(command))continue;
            const normalize=s=>s.replace(/\r\n/g,"\n");
            const state=await fleetHash(new TextEncoder().encode(JSON.stringify([command,t.cwd,normalize(t.stdout),normalize(t.stderr)])));
            const digest=await fleetHash(new TextEncoder().encode(JSON.stringify([obs.event_id,state,t.exit_status])));
            entries.push({event:obs.event_id,seq:item.seq,state,digest,command,exit:t.exit_status,at:item.received_at});
          }
          if(!entries.length)throw new Error(tr("没有匹配的完整只读任务。","No matching complete read-only tasks."));
          const choose=select("replay-result",tr("回放事件","Replay event"),[["",tr("选择回放事件","Select replay event")],...entries.map((v,i)=>[i,"#"+v.seq+" · "+v.command+" · "+v.exit])],"",index=>{
            if(index==="")return;
            const r=entries[index];
            replayEvent=r.event;
            proof.value=r.digest;observed.value=time(r.at*1000);
            supplemental.replay.value="present";
            supplemental.task.value=r.command.replaceAll(" ","-");
            supplemental.state_sha256.value=r.state;supplemental.exit_code.value=r.exit;
            outcome.value="unknown";reason.value="residue_unchecked";supplemental.residue.value="unknown";toggleReason();
          });
          out.append(choose);
        }),"","read-replay");
        fields.append(line(tr("已授权合成演练的 SSH 会话 ID","Authorized synthetic SSH session ID"),id),read,
          node("small",tr("此操作使用原有证据权限并记录审计。仅取完整 pwd、ls 输出与目录的本机摘要和退出码。跨任务残留仍需确认。","Uses audited evidence permissions. Only complete pwd or ls results contribute to the local directory and output digest. Verify residue separately.")),out);
      }
      const protocolField=line(tr("协议","Protocol"),protocol);
      function rebuild(){
        leaseEvidence=replayEvent=undefined;
        proof.value=observed.value=client.value=reason.value="";
        outcome.value="unknown";toggleReason();
        protocol.disabled=mode.value!=="protocol";
        if(protocol.disabled)protocol.value="ssh";
        protocolField.hidden=mode.value==="pool";
        fields.replaceChildren(node("small",protocolField.hidden?tr("协议以本站保留事件为准。","Protocol is determined by the retained event."):catalog.services.find(p=>p.protocol===protocol.value).client_regressions.join(" · ")));
        for(const k of Object.keys(supplemental))delete supplemental[k];
        function add(key,label,options){
          const input=options?select("evidence-"+key,label,options.map(k=>[k,evidenceLabel(k)]),options[0],()=>{}):node("input");
          input.id="sw-evidence-"+key;input.required=true;supplemental[key]=input;fields.append(line(label,input));return input;
        }
        if(!protocol.disabled){localReport();return;}
        add("replay",tr("回放","Replay"),["unknown","present","missing"]);
        add("residue",tr("跨任务残留","Cross-task residue"),["unknown","clear","detected"]);
        if(mode.value==="pool"){
          localReport();
          const caseInput=add("case_id",tr("本站案件 ID","Local case ID"));
          caseInput.value=caseID;caseInput.readOnly=!!caseID;
          add("event_id",tr("案件中保留的事件 ID","Retained case event ID"));
          add("lease",tr("租约 ID","Lease ID")).pattern="[a-f0-9]{32}";
          add("end",tr("结束原因","Termination"),["operator_stop","lease_expired","interrupted_lifecycle","running_unit_unverified","pool_disabled","launch_failed","unverified_launch"]);
          add("cleanup",tr("清理证据","Cleanup evidence"),["unknown","unit_inactive_and_stage_absent","destruction_unverified"]);
          const cost=add("reserved_cpu_seconds",tr("预留核秒","Reserved CPU seconds"));cost.type="number";cost.min=1;cost.max=115200;
        }else{
          localReplay();
          add("task",tr("同一测试任务代号","Common test task"));
          const digest=add("state_sha256",tr("状态 SHA-256","State SHA-256"));digest.pattern="[a-f0-9]{64}";digest.required=false;
          const exit=add("exit_code",tr("退出码","Exit code"));exit.type="number";exit.min=0;exit.max=255;exit.required=false;
        }
      }
      if(caseID){mode.value="pool";mode.disabled=true;}
      toggleReason();rebuild();
      const submit=button(tr("确认授权并登记","Confirm authorization & record"),null,"primary","record");submit.type="submit";
      form.append(node("strong",tr("登记授权摘要","Record authorized summary")),
        node("small",tr("保留最近 200 条的对照视图。仅填代号和摘要。通过需完整回放、无残留，以及清理证明或客户端结果。","Compare up to 200 recent records. Enter only identifiers and digests. Pass requires replay, no residue and cleanup or client results.")),
        line(tr("模式","Mode"),mode),protocolField,line(tr("授权代号","Authorization reference"),auth),
        line(tr("客户端代号","Client ID"),client),line(tr("验证版本","Tested release"),release),line(tr("观测时间","Observed at"),observed),
        line(tr("证据 SHA-256","Evidence SHA-256"),proof),fields,line(tr("结果","Outcome"),outcome),line(tr("失败或未知原因代号","Failure or unknown reason code"),reason),submit);
      form.onsubmit=e=>{
        e.preventDefault();
        const record={mode:mode.value,protocol:protocol.value,release:release.value,client:client.value,authorization:auth.value,
          evidence_sha256:proof.value,at:Math.floor(Date.parse(observed.value)/1000),outcome:outcome.value,reason:reason.disabled?"":reason.value};
        for(const [k,input] of Object.entries(supplemental))if(input.value!=="")record[k]=input.type==="number"?+input.value:input.value;
        if(record.event_id)record.task="case-"+record.event_id;
        run(async()=>{
          if(replayEvent)record.replay_event=replayEvent;
          try{await write({action:"validate",record,lease_evidence:leaseEvidence});}
          catch(e){
            if(e.status===409)throw new Error(tr("记录已存在，或案件与事件不匹配。","Duplicate proof or case event mismatch."));
            if(e.status===422)throw new Error(tr("请检查结果、回放、清理与证据字段是否一致。","Check that the result, replay, cleanup and evidence fields agree."));
            throw e;
          }
          if(d.open){d.close();validationDialog(caseID);}
        });
      };
      box.append(summary,form);
    });
  }
  async function reload(rebuild=false){
    if(!active())return;
    const seq=++request,gen=epoch;
    loading=true;
    try{
      const started=performance.now();
      const wallStart=Date.now();
      const result=await json("/api/v1/swarm"+(data?"?light=1":""));
      if(!active()||gen!==epoch||seq!==request)return;
      observedAt=started;
      scopeObserved=wallStart;
      const first=!data;
      if(first){
        services=new Map(result.catalog.map(s=>[s.id,s]));
        Object.assign(groupNames,result.groups);
      }
      data={...data,...result,ledger_scopes:result.ledger_scopes||{}};
      activeIDs=new Set(eligible().map(n=>n.id));
      syncScopes();
      if(!cards||(!dirty&&base!==data.plan.revision))resetDraft(data.plan);
      if(first||rebuild||!$("sw-map"))build();
      else if(mode==="live"){
        const old=lastLive,focus=document.activeElement.closest("[data-card]")?.dataset.card;
        const latest=JSON.stringify([data.nodes.map(n=>[n.id,n.state,n.registration_version,n.label,n.desired_policy.mode,n.services.map(s=>[s.name,s.state,s.policy_status])]),data.plan,data.reports,currentList().map(c=>stateFor(c))]);
        lastLive=latest;
        if(old!==latest){
          paint();
          if(focus!==undefined)$("sw-card-"+focus)?.querySelector("button")?.focus({preventScroll:true});
        }else metrics();
      }else if(!drag){
        if(!dirty&&!root.contains(document.activeElement))paint();
        else metrics();
      }
    }catch(e){
      if(active()&&gen===epoch&&seq===request){
        if(data){
          observedAt=-Infinity;
          data.reports={};data.ready={};data.ledger_scopes={};
          syncScopes();
          if(!drag)paint();
          message(tr("同步失败，状态待核实。","Sync failed. Status unconfirmed.")+" "+e.message,true);
        }else root.replaceChildren(node("p",e.message,"notice error"));
      }
    }finally{if(seq===request)loading=false;}
  }
  let lastLive="",wantLive=false;
  function leave(){
    window.renderSwarmPublish?.(null);
    clearTimeout(scopeTimer);
    ++epoch;++request;clearInterval(timer);resizeCanvas.disconnect();drag=null;loading=false;
    root.querySelector("dialog[open]")?.close();root.replaceChildren();
  }
  function logout(){
    rollout=null;
    reasons=new Map();
    leave();cards=data=services=null;history=[];lastCounts={};base=0;mode="edit";dirty=false;
    activeIDs.clear();
    selected=-1;group=search=capabilityFilter=layoutHint=lastLive="";wantLive=false;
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
    reasons=new Map();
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
  return {open,leave,logout,reload,stage,inspectDraft,caseEvidence};
})();
