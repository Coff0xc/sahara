"use strict";

// Only fixed industry IDs and counts are planning inputs. The free-text
// manual planner is a separate dialog and never submits to this endpoint.
function swarmAdviceDialog({tr,modal,part,button,select,line,describe,manual,revision,current,services,serviceName,limit,capacities,fits,apply}){
  const d=modal(tr("本机 AI 资源规划","Local AI resource planner"));
  const form=part("form","sw-form"),settings=part("div","sw-controls");
  const groups=[...new Set(Array.from(services.values(),s=>s.group))];
  const industry=select("industry",tr("行业","Industry"),groups.map(g=>[g,describe(g)]),"business",()=>{});
  const amount=(id,value,min,max)=>{
    const el=part("input","",undefined,id);
    el.type="number";el.min=min;el.max=max;el.value=value;el.required=true;
    return el;
  };
  const count=amount("ai-count",Math.max(1,Math.min(3,limit,capacities().length)),1,limit);
  const capacity=()=>capacities().slice(0,+count.value).reduce((a,b)=>a+b,0);
  const initial=Math.min(12,capacity()||12);
  const budget=amount("ai-budget",initial,1,limit*64);
  const maintenance=amount("ai-maintenance",initial,0,limit*64);
  const available=node("small"),error=part("p","error"),preview=part("div","sw-diff",undefined,"ai-preview");
  error.setAttribute("role","alert");preview.setAttribute("aria-live","polite");
  const run=button(tr("生成 AI 预览","Generate AI preview"),null,"primary","preview-ai");
  run.type="submit";
  const rules=button(tr("手动规则模式","Manual rules"),()=>{d.close();manual();},"text-button","manual");
  const actions=part("div","sw-controls");
  actions.append(run,rules);
  settings.append(line(tr("行业","Industry"),industry),line(tr("节点数","Nodes"),count),
    line(tr("实例预算","Instance budget"),budget),line(tr("新增或迁移上限","Max additions or moves"),maintenance));
  form.append(node("p",tr("本机研判模型只接收行业、容量、预算和内置目录编号。每次生成占用研判额度。预览不会改动画布或发布。","The local review model receives only industry, capacity, budgets and built-in catalog IDs. Each run uses review quota. Preview leaves the canvas and published plan unchanged.")),
    settings,available,actions,error,preview);
  d.append(form);
  const stale=tr("版本或设备状态已变，或有试用、扩容待处理。请刷新并重新规划。","Plan or capacity changed, or a canary or expansion is pending. Refresh before planning.");
  const failures={
    model_unconfigured:tr("本机研判模型未配置或配置无效，请检查模型接入。","Local review model not configured or invalid. Check model access."),
    invalid_input:tr("请核对行业、节点和预算。","Check industry, node count and budgets."),
    capacity_exceeded:tr("可用节点或实例容量不足。","Insufficient eligible devices or capacity."),
    invalid_response:tr("模型结果未通过格式、目录、分配或预算校验，已丢弃。","Model output failed format, catalog, placement or budget checks. Preview discarded."),
    daily_limit:tr("今日研判额度已用完。","Daily review quota exhausted."),
    budget_exceeded:tr("模型用量超额，无法生成预览。","Model usage limit exceeded."),
    busy:tr("本机模型正在处理其他请求。","Local model is busy."),
    circuit_open:tr("模型暂时熔断，未发起调用。请在 AI 接入页核对恢复状态。","Circuit open. No model call sent. Check recovery in Model setup."),
    provider_rejected:tr("上游拒绝请求，请核对网关和上游配额。","Provider rejected the request. Check the gateway and provider quota."),
    timeout:tr("模型请求超时，未生成预览。","Model request timed out. No preview generated."),
    duplicate_request:tr("该请求已计入额度，已阻止重复调用。","Already reserved. Duplicate call blocked."),
    audit_failed:tr("模型调用未能写入审计，已阻止预览。","Model audit failed. Preview blocked."),
    budget_unavailable:tr("无法核验研判额度。","Review quota could not be verified."),
    swarm_conflict:stale
  };
  let pending;
  function reset(){
    preview.replaceChildren();error.textContent="";
    available.textContent=tr("按容量优先选择未暂停的已登记节点，可用实例上限 ","Unpaused registrations, largest capacity first. Instance limit ")+capacity();
  }
  form.oninput=reset;
  function render(p){
    const total=p.cards.reduce((n,c)=>n+c.services.length,0);
    const names=ids=>ids.map(id=>serviceName(services.get(id))).join(" / ");
    preview.replaceChildren(node("strong",p.model+" · "+p.call_id),
      node("p",tr("实例 ","Instances ")+total+" / "+budget.value+tr(" · 新增或迁移 "," · Additions or moves ")+p.changes));
    for(const g of p.groups){
      const explain=g.placement==="together"?tr("同组放在同一节点，便于联合核对","Co-locate for joint review"):tr("分散到负载较低的节点，均衡容量","Spread over less loaded devices to balance capacity");
      preview.append(node("p",describe(g.group)+" · "+g.services.length+" × "+g.copies+" · "+explain));
    }
    for(const c of p.cards){
      const row=node("section");
      row.append(node("strong",c.node+" · "+c.services.length),node("p",names(c.services)));
      preview.append(row);
    }
    preview.append(node("p",tr("载入会替换整份画布草稿，可撤销。发布仍需单独核对并确认。","Loading replaces the full canvas draft and can be undone. Publishing requires separate review and confirmation.")),
      button(tr("确认载入草稿","Load draft"),()=>{
        if(!fits(p)){reset();error.textContent=stale;return;}
        d.close();apply(p);
      },"primary","ai-load"));
  }
  form.onsubmit=async e=>{
    e.preventDefault();
    if(pending)return;
    reset();
    if(!current()){error.textContent=stale;return;}
    if(+count.value>capacities().length||+budget.value>capacity()){error.textContent=failures.capacity_exceeded;return;}
    if(+budget.value<+count.value){error.textContent=failures.invalid_input;return;}
    const token=state.token;
    pending=new AbortController();
    const timeout=setTimeout(()=>pending.abort(),140000);
    const controls=[industry,count,budget,maintenance,run];
    controls.forEach(el=>el.disabled=true);
    preview.textContent=tr("正在请求本机模型…","Requesting local model…");
    try{
      const body={request_id:crypto.randomUUID(),revision,industry:industry.value,nodes:+count.value,
        budget:+budget.value,maintenance:Math.min(+budget.value,+maintenance.value)};
      const res=await fetch("/api/v1/swarm/advice",{method:"POST",cache:"no-store",redirect:"error",signal:pending.signal,
        headers:{"Content-Type":"application/json",Authorization:"Bearer "+token},body:JSON.stringify(body)});
      const result=await res.json();
      if(!d.open||state.token!==token)return;
      preview.replaceChildren();
      if(!res.ok){
        error.textContent=failures[result.detail?.code]||tr("模型不可用或权限不足。未生成预览。","Model unavailable or access denied. No preview generated.");
        if(res.status===401&&state.operator)$("logout").click();
      }else if(!fits(result)){error.textContent=stale;}
      else render(result);
    }catch(err){
      preview.replaceChildren();
      error.textContent=err.name==="AbortError"?failures.timeout:tr("未取得有效模型结果，草稿未改变。","No valid model result. Draft unchanged.");
    }finally{
      clearTimeout(timeout);pending=null;controls.forEach(el=>el.disabled=false);
    }
  };
  d.addEventListener("close",()=>pending?.abort(),{once:true});
  reset();d.showModal();industry.focus();
}
