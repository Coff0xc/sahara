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
  // Model responses select IDs only. Never interpret an answer as a query,
  // action descriptor, endpoint or argument. The same read budget spans all steps.
  const modelIDs=new Set(["site-health","node-status","alert-review","case-queue","delivery-review","audit-review","swarm-status","operations-report","session-review","source-correlation","event-search"]);
  const candidates=config=>config.configured&&limits.tools?
    skills.available().filter(s=>modelIDs.has(s.id)&&config.skills.includes(s.id)):[];
  const validQuestion=q=>Array.from(q).length<=300&&!/(?:https?:|www\.|[\w.+-]+@|\b(?:\d{1,3}\.){3}\d{1,3}\b|\b[\da-f]{8}-[\da-f-]{27}\b|[\w-]{32,}|\b(?:token|secret|cookie|credential|authorization|passphrase|password|bearer|api[_ -]?key)\b|密码|密钥|口令|令牌|身份证|手机号|\d{7,})/i.test(q);
  function reasonError(err){
    const messages={
      provider_rejected:t("上游拒绝请求，请核对网关和上游配额。","Provider rejected the request. Check the gateway and provider quota."),
      circuit_open:t("模型暂时熔断。请查看服务状态，冷却后再手动发起。","Circuit open. Check service status and submit manually after cooldown."),
      unavailable:t("模型连接失败，请检查网关。","Model connection failed. Check the gateway."),
      daily_limit:t("今日共享额度已用完。","Daily shared budget exhausted."),
      budget_exceeded:t("模型返回的用量超过限制。","Reported usage exceeds the model limit."),
      busy:t("已有模型调用在执行，请稍后再试。","A model call is in progress. Try later."),
      audit_failed:t("调用回执未确认。请先核对审计，避免重复计费。","Receipt unconfirmed. Check the audit before another paid call."),
      timeout:t("模型调用超时，未自动重试。请先核对调用审计。","Model timed out. No automatic retry. Check the call audit first."),
      invalid_response:t("模型输出格式或内容未通过校验。","Model response failed format or content validation.")
    };
    if(Object.hasOwn(messages,err.code))return messages[err.code];
    return ({
      403:t("当前角色不能使用此模型或技能。","This role cannot access the model or skill."),
      422:t("问题或摘要不合规。请移除敏感内容并缩短问题。","Question or summary rejected. Remove sensitive data and shorten the question."),
      429:t("本机模型繁忙或已达额度。","Local model busy or budget exhausted."),
      502:t("模型计划、引用或来源标记无效。","Invalid model plan, citations or source metadata."),
      503:t("请检查本机模型配置和服务状态。","Check the local model configuration and service."),
      504:t("本机模型超时，未自动重试。","Local model timed out. No automatic retry.")
    })[err.status]||diagnose(err);
  }
  async function reason(payload,scope,signal){
    const controller=new AbortController();
    const abort=()=>controller.abort();
    const timer=setTimeout(abort,140000);
    scope.signal.addEventListener("abort",abort,{once:true});
    signal.addEventListener("abort",abort,{once:true});
    try{
      const response=await fetch("/api/v1/assistant/reason",{
        method:"POST",credentials:"same-origin",cache:"no-store",redirect:"error",signal:controller.signal,
        headers:{"Content-Type":"application/json",Authorization:"Bearer "+state.token},body:JSON.stringify(payload)
      });
      if(!scope.current()||signal.aborted)throw Error("stopped");
      if(response.status===401&&state.operator)$("logout").click();
      if(!response.ok){
        const body=await response.json().catch(()=>null);
        throw Object.assign(Error("reason"),{status:response.status,code:body?.detail?.code});
      }
      return await response.json();
    }catch(err){
      if(controller.signal.aborted)throw Object.assign(Error("timeout"),{status:504});
      throw err;
    }finally{
      clearTimeout(timer);
      scope.signal.removeEventListener("abort",abort);
      signal.removeEventListener("abort",abort);
    }
  }
  // Only counts created by the fixed handlers leave the browser. Never send
  // their localized text, previous prompts, IDs, search cursors or evidence.
  function summary(counts){
    const parts=[];
    for(const [key,value] of Object.entries(counts||{})){
      if(!Number.isSafeInteger(value)||value<0||value>=1e15)continue;
      const part=key+"="+value;
      if([...parts,part].join(" ").length>240)break;
      parts.push(part);
    }
    return parts.join(" ");
  }
  async function modelRun(input,context,run,scope,{config,progress,signal}){
    const allowed=candidates(config).map(s=>s.id);
    const facts=[],calls=[],results=[];
    let phase="plan";
    const fail=text=>({text,failed:true,calls,results});
    const invalid=()=>Object.assign(Error("model"),{status:502});
    const validIDs=(ids,valid)=>Array.isArray(ids)&&ids.length>0&&ids.length<=4&&new Set(ids).size===ids.length&&ids.every(id=>valid.includes(id));
    if(!run.tools)return fail(t("本地工具已关闭，请在运行设置中开启。","Enable local tools in run settings."));
    if(!config.configured||!allowed.length||!validQuestion(input))return fail(t("请检查模型、权限和问题范围。","Check the model, access and question scope."));
    let question=input;
    const language=document.documentElement.lang.startsWith("en")?"en":"zh";
    for(const fact of context.facts||[]){
      if(!allowed.includes(fact.skill))continue;
      const next=question+"\n"+(language==="zh"?"上轮 ":"Previous ")+fact.skill+" "+fact.summary;
      if(Array.from(next).length<=300)question=next;
    }
    const check=()=>{if(!run.alive()||signal.aborted)throw Error("stopped");};
    async function request(params){
      check();
      const response=await reason({phase,question:phase==="plan"?question:input,language,...params},scope,signal);
      check();
      if(!response||!response.model||response.model!==config.model||
        typeof response.call_id!=="string"||!response.call_id.trim()||calls.some(c=>c.id===response.call_id))throw invalid();
      calls.push({phase,model:response.model,id:response.call_id});
      return response;
    }
    try{
      progress(t("本机模型正在规划…","Planning locally…"));
      const {steps}=await request({skills:allowed});
      if(!validIDs(steps,allowed))throw invalid();
      if(steps.length>run.steps)return fail(t("模型计划超过步骤上限，未执行查询。","Plan exceeds the step limit. No queries sent."));
      phase="read";
      for(const [i,id] of steps.entries()){
        check();
        const skill=skills.lookup(id);
        if(!skills.enabled(skill))throw Error("stopped");
        progress((i+1)+"/"+steps.length+" · "+skill.title());
        // Search criteria and report windows come only from the operator.
        // A follow-up uses the session resolved by the previous read.
        const follow=id==="session-review"||id==="source-correlation";
        let query="/"+id;
        if(id==="event-search"||id==="operations-report")query+=" "+input;
        if(follow&&!facts.some(f=>f.skill==="event-search"||f.skill==="session-review"||f.skill==="source-correlation")){
          if(/最新|最近一次|latest|most recent/i.test(input))query+=" latest";
          else if(/第\s*(?:[一二三四五六七八九十]|\d+)\s*条|(?:result|item|event)\s*#?\d+\b/i.test(input))query+=" "+input;
        }
        const reply=await skills.answer(query,context,run);
        check();
        if(reply.failed||reply.skill!==id)return fail(skill.title()+" · "+reply.text);
        const value=summary(reply.counts);
        if(!value)return fail(skill.title()+t(" · 没有可核对的统计。"," · No verified counts."));
        facts.push({skill:id,summary:value});
        results.push({skill:id,text:reply.text,summary:value});
        if(reply.stop)break;
      }
      phase="synthesize";
      progress(t("本机模型正在综合研判…","Synthesizing locally…"));
      const ids=facts.map(f=>f.skill);
      const output=await request({skills:ids,facts});
      if(output.fact_source!=="client_reported"||output.verified!==false||
        !validIDs(output.citations,ids)||typeof output.answer!=="string"||!output.answer.trim()||Array.from(output.answer).length>800)throw invalid();
      context.facts=facts;
      return {ai:true,text:output.answer.trim(),citations:output.citations,calls,results};
    }catch(err){
      const label=phase==="plan"?t("规划失败","Planning failed"):phase==="read"?t("查询中止","Read stopped"):t("综合研判失败","Synthesis failed");
      const message=label+" · "+(phase==="read"?diagnose(err):reasonError(err));
      if(err.status===401||err.status===403||!run.alive()||signal.aborted)
        return {text:message,failed:true};
      if(phase==="synthesize"){
        // Keep the completed reads as this turn's context, never the
        // rejected synthesis or facts from an earlier successful turn.
        context.facts=facts;
        return {...fail(message),readOnly:true};
      }
      return fail(message);
    }
  }
  async function execute(query,context,alive,confirmed,selected,model){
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
      const result=model?await modelRun(query,pending,run,scope,model):await skills.answer(query,pending,run,confirmed);
      if(!current())throw Error("stopped");
      if(!result.failed||result.readOnly)Object.assign(context,pending);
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
  return {execute,rpc,reset,configure,toggle,validQuestion,candidates,enabled:id=>!disabled.has(id),settings:()=>({...limits})};
})();
