"use strict";

// One bounded run per question or local tool call. The browser preferences
// only narrow the existing API permissions. No user-configured transports.
const assistantHarness=(()=>{
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const skills=assistantSkills;
  const disabled=new Set();
  const defaults={steps:5,requests:25,tools:true};
  let limits={...defaults},revision=0;
  function reset(){
    disabled.clear();
    limits={...defaults};
    revision++;
  }
  function configure(key,value){
    if(key==="tools"?typeof value!=="boolean":
      !["steps","requests"].includes(key)||!Number.isInteger(value)||value<1||value>defaults[key])return false;
    limits[key]=value;
    revision++;
    return true;
  }
  function toggle(id,on){
    if(!skills.permitted().some(s=>s.id===id))return;
    if(on)disabled.delete(id);else disabled.add(id);
    revision++;
  }
  function diagnose(err){
    if(err.message==="budget")return t("查询预算已用完。请缩小范围或调整运行设置。","Request budget exhausted. Narrow the scope or adjust run settings.");
    if(err.message==="stopped")return t("运行条件已变化，请重新提问。","Run settings or context changed. Ask again.");
    const reason={
      401:t("登录已过期，请重新登录。","Session expired. Sign in again."),
      403:t("权限不足，请核对当前角色。","Access denied. Check your role."),
      404:t("未找到目标，请核对编号。","Target missing. Check the identifier."),
      429:t("请求过多，请稍后重试。","Rate limited. Try again later."),
      503:t("站点不可用，请核对存储和服务状态。","Site unavailable. Check storage and service health.")
    };
    return (err.status?"HTTP "+err.status+" · ":"")+(reason[err.status]||t("未取得有效结果，请核对连接和查询条件。","No valid result. Check connectivity and filters."));
  }
  async function execute(query,context,alive,confirmed,selected){
    const sources=[], version=revision, scope=workspaceEntry.read();
    const current=()=>!!state.token&&state.tab==="assistant"&&operatorTabAllowed("assistant")&&scope.current()&&alive()&&version===revision;
    const run={...limits,selected,alive:current,diagnose,async read(skill,path,filters){
      if(!current()||!skills.enabled(skill))throw Error("stopped");
      if(sources.length>=run.requests)throw Error("budget");
      const method=path==="/event-search"?"POST":"GET";
      // Keep filters, session IDs, cursors and node IDs out of diagnostics.
      const endpoint=path.split("?")[0].replace(/^\/(sessions|nodes)\/[^/]+/,"/$1/{id}");
      const source={skill:skill.id,endpoint:method+" /api/v1"+endpoint};
      sources.push(source);
      const start=performance.now();
      try{
        const options={method,redirect:"error"};
        if(method==="POST")options.body=JSON.stringify(filters);
        const data=await json("/api/v1"+path,options);
        if(!current()||!skills.enabled(skill))throw Error("stopped");
        return data;
      }catch(err){
        source.error=diagnose(err);
        throw err;
      }finally{source.ms=Math.round(performance.now()-start);}
    }};
    try{
      if(!current())throw Error("stopped");
      const pending={...context};
      const result=await skills.answer(query,pending,run,confirmed);
      if(!current())throw Error("stopped");
      if(!result.failed)Object.assign(context,pending);
      return {...result,sources};
    }catch(err){
      return {text:diagnose(err),failed:true,sources};
    }
  }

  // In-process JSON-RPC subset only. Tool names are fixed slash commands,
  // never endpoints. No prompt, arbitrary arguments or page actions cross it.
  const names=new Set(["site-health","node-status","alert-review","case-queue","delivery-review","audit-review","swarm-status","operations-report","session-review","source-correlation"]);
  function schema(name){
    const properties={};
    if(name==="operations-report")properties.days={type:"integer",minimum:1,maximum:90,default:7};
    if(name==="session-review"||name==="source-correlation")
      properties.target={type:"string",enum:["context","latest"],default:"context"};
    return {type:"object",properties,additionalProperties:false};
  }
  const object=x=>x!==null&&typeof x==="object"&&!Array.isArray(x);
  const fields=(x,keys)=>object(x)&&Object.keys(x).every(k=>keys.includes(k));
  async function rpc(request,alive=()=>true,context={}){
    const id=Number.isSafeInteger(request?.id)?request.id:null;
    const fail=(code,message)=>({jsonrpc:"2.0",id,error:{code,message}});
    const ok=result=>({jsonrpc:"2.0",id,result});
    if(id===null||!fields(request,["jsonrpc","id","method","params"])||request.jsonrpc!=="2.0"||typeof request.method!=="string")
      return fail(-32600,"Invalid request");
    if(!limits.tools||!state.token||state.tab!=="assistant"||!operatorTabAllowed("assistant")||!alive())
      return fail(-32001,"Local tools unavailable");
    const {method,params={}}=request;
    const tools=skills.available().filter(s=>names.has(s.id));
    if(method==="tools/list"){
      if(!fields(params,[]))return fail(-32602,"Invalid params");
      return ok({tools:tools.map(s=>({
        name:s.id,title:s.title(),description:s.title(),
        inputSchema:schema(s.id),
        annotations:{readOnlyHint:true,openWorldHint:false}
      }))});
    }
    if(method!=="tools/call")return fail(-32601,"Method not found");
    if(!fields(params,["name","arguments"])||!tools.some(s=>s.id===params.name))return fail(-32602,"Invalid params");
    const {name,arguments:args={}}=params;
    const {properties}=schema(name);
    if(!fields(args,Object.keys(properties)))return fail(-32602,"Invalid params");
    let query="/"+name;
    if(properties.days){
      const days=Object.hasOwn(args,"days")?args.days:properties.days.default;
      if(!Number.isInteger(days)||days<1||days>90)return fail(-32602,"Invalid params");
      query+=" "+days+" days";
    }
    if(properties.target){
      const target=Object.hasOwn(args,"target")?args.target:properties.target.default;
      if(!properties.target.enum.includes(target))return fail(-32602,"Invalid params");
      if(target==="latest")query+=" latest";
      else if(!context.session?.id)return ok({isError:true,content:[{type:"text",text:t("本对话尚未关联会话。请先检索事件或选择最新会话。","No session in this chat. Search events or select the latest session.")}]});
    }
    const reply=await execute(query,context,alive);
    return ok({content:[{type:"text",text:reply.text}],isError:!!reply.failed,_meta:{sources:reply.sources}});
  }
  return {execute,rpc,reset,configure,toggle,enabled:id=>!disabled.has(id),settings:()=>({...limits})};
})();
