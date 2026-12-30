"use strict";

// Deliberately closed set of actions. Neither prompts nor evidence become
// commands, arbitrary URLs, HTTP methods, markup or model instructions.
const assistantSkills = (() => {
  const en=()=>document.documentElement.lang.startsWith("en");
  const t=(zh,english)=>en()?english:zh;
  const sceneQuestion=/AI\s*业务场景|业务仿真|合成数据状态|场景运行状态|business scenes?|scene status/i;
  const specs=[
    ["automatic-review","automation","自动研判","Automatic reviews","自动研判最近触发了哪些任务","Show recent automatic reviews",/行为学习|学到的行为链|跨协议行为|跨节点行为|公开规则源|来源发现|learned sequences?|behavior learning|feed discovery|智能体规则库|规则同步|规则库更新|自动研判|触发任务|自动任务|任务触发|indicator library|indicator sync|automatic reviews?|review rules?|automation tasks?/i],
    ["swarm-rollback","swarm","回滚方案","Roll back","恢复上一版蜜罐群","Restore the previous swarm",/回滚|上一版|roll ?back|previous (version|swarm|plan)/i],
    ["swarm-withdraw","swarm","撤下服务","Withdraw services","预览撤下全部蜜罐群服务","Preview withdrawing all swarm services",/撤下|下线|撤掉|撤销部署|卸载|withdraw|undeploy|remove (?:all )?(?:services|swarm)/i],
    ["source-containment","sessions","来源处置","Source controls","核对当前会话的封禁范围","Review containment for this session",/解封|封禁|阻断|拉黑|取消封锁|封锁|隔离来源|\b(?:block|unblock|contain|containment|release)\b/i],
    ["node-policy","policy","节点策略","Node policy","查看当前默认策略","Show the default policy",/策略|暂停|恢复诱捕|观察模式|交互验证|\b(?:policy|pause|resume|adaptive|observe)\b/i],
    ["swarm-status","swarm","部署核对","Rollout status","查看拓扑和部署回执","Check topology and rollout receipts",/拓扑|回执|部署进度|部署状态|蜜罐群状态|部署了|已部署|topology|receipts?|rollout|swarm status|deployment status/i],
    ["event-search","event-search","事件检索","Event search","找出最近 24 小时的高风险 HTTP 事件","Find high-risk HTTP events in the last 24 hours",/检索事件|搜索事件|事件检索|事件记录|(?:高风险|中风险|低风险|异常|http|ssh|mcp).*事件|查.*事件|找.*事件|\bevents?\b/i],
    ["advisory-review","sessions","披露时间对照","Advisories","最近会话有 0day 或 1day 线索吗","Review disclosure timing for the latest session",/通告|披露|漏洞|(?:0|1|n|zero|one)[ -]?day|advisori|advisory|disclosure|CVE/i],
    ["source-correlation","sessions","来源关联","Source correlation","溯源最近一次会话","Trace the latest session",/溯源|关联来源|来源关联|查来源|它的来源|关联会话|来自哪里|同源|跨节点|追踪|trace|correlat|related session|origin|source ref|its source/i],
    ["swarm-plan","swarm","编排与部署","Plan a swarm","为金融和云资产规划 3 台节点共 18 项服务","Plan 18 services on 3 nodes for finance and cloud",/编排|规划|构建|部署|布置|搭建|起一组|蜜罐群|几个蜜罐|多少种蜜罐|\b(?:plan|build|construct|deploy|swarm|honeypots?|catalog)\b/i],
    ["alert-review","alerts","告警分级","Alerts","有哪些高优先级告警","Review open alerts",/告警|警报|alerts?|alarms?/i],
    ["case-queue","case-queue","案件队列","Case queue","还有多少未分配的案件","How many cases are unassigned?",/案件|工单队列|待分派|待分配|\bcases?\b/i],
    ["audit-review","audit","审计核验","Audit integrity","校验审计链","Verify the audit chain",/审计|audit/i],
    ["operations-report","ops-report","运营报告","Operations report","汇总最近 7 天的运营报告","Summarize the last 7 days",/报告|报表|周报|日报|月报|近\s*\d+\s*天|report|\d+\s*days/i],
    ["delivery-review","queue-review","投递与积压","Delivery queues","检查死信与投递积压","Check dead letters and backlog",/死信|积压|投递|待发|队列|隔离记录|dead.letter|backlog|deliver|queue/i],
    ["session-review","sessions","会话研判","Session review","分析最新会话，有 Agent 参与吗","Does the latest session look like an agent?",/会话|攻击|非人|自动化|行为链|研判|分析|脚本|机器人|入侵|\b(?:agents?|sessions?|bot|automation|activity|attack|analy[sz]e)\b/i],
    ["node-status","nodes","节点巡检","Node status","哪些节点心跳异常","Which nodes have stale heartbeats?",/节点|探针|心跳|在线|离线|设备|nodes?|sensors?|heartbeat|offline/i],
    ["site-health","overview","站点巡检","Site health","帮我做一次全站巡检","Run a site health check",/巡检|站点|概况|情况|健康|容量|运维|异常|状态|总览|最近怎么样|运行|overview|health|status|capacity|checkup/i]
  ];
  const catalog=specs.map(([id,tab,zh,english,example,sample,match])=>({id,tab,match,title:()=>t(zh,english),example:()=>t(example,sample)}));
  const allowed=s=>!!s&&operatorTabAllowed("assistant")&&operatorTabAllowed(s.tab)&&(!["source-containment","delivery-review"].includes(s.id)||siteAdministrator()||s.id==="delivery-review"&&operatorTabAllowed("ops-report"));
  const permitted=()=>catalog.filter(allowed);
  const enabled=s=>allowed(s)&&assistantHarness.enabled(s.id);
  const available=()=>catalog.filter(enabled);
  const lookup=id=>catalog.find(s=>s.id===id);
  const memory=new Map();
  async function guide(id){
    const skill=lookup(id);
    if(!skill||!allowed(skill))return "";
    if(!memory.has(id)){
      const response=await fetch("/assets/skills/"+id+"/SKILL.md",{redirect:"error",credentials:"same-origin"});
      if(!response.ok)throw Error("guide");
      memory.set(id,await response.text());
    }
    return memory.get(id).split(en()?"## English":"## 中文")[1].split("## ")[0].trim();
  }
  const yes=(x,zh,english)=>x?t(zh,english):"";
  const sessionID=/\b[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}\b/i;
  const sessionSkills=["session-review","source-correlation","source-containment","advisory-review"];
  const numberWords={"一":1,"两":2,"二":2,"三":3,"四":4,"五":5,"六":6,"七":7,"八":8,"九":9,"十":10,one:1,two:2,three:3,four:4,five:5,six:6,seven:7,eight:8,nine:9,ten:10};
  function normalize(q){
    const numerals=digits=>{
      let sum=0,unit=0;
      for(const d of digits){
        if(d==="十"||d==="百"){sum+=(unit||1)*(d==="百"?100:10);unit=0;}
        else unit=numberWords[d]||0;
      }
      return String(sum+unit);
    };
    return q.normalize("NFKC").toLowerCase().replace(/([零一二三四五六七八九两十百]+)(?=\s*(?:台|个|项|天|种|组|号|节点|服务))|\b(one|two|three|four|five|six|seven|eight|nine|ten)\b/g,v=>numberWords[v]??numerals(v));
  }
  const counts=q=>({
    nodes:q.match(/(\d+)\s*(?:台|个?\s*(?:节点|探针|设备|蜜罐(?!服务))|nodes?|sensors?|devices?|hosts?)/)?.[1],
    total:q.match(/(\d+)\s*(?:项|种|个?\s*(?:服务|资源)|services?|profiles?|resources?)/)?.[1]
  });
  function language(q){
    for(const [lang,pattern] of Object.entries({zh:/中文|汉语|chinese/i,en:/英文|英语|english/i,fr:/法语|法文|french/i,ja:/日语|日文|japanese/i,de:/德语|德文|german/i,es:/西班牙|spanish/i,auto:/自动匹配|自动语言|auto language/i})){
      if(pattern.test(q))return lang;
    }
  }
  const nextPage=q=>/^(?:下一页|继续翻页|再查一页|next page|more events)[。.!！?？]*$/i.test(q);
  function route(q,context){
    if(nextPage(q))return lookup("event-search");
    if(/^(?:发布|确认发布|publish)$/.test(q))return lookup("swarm-plan");
    const exact=q.match(/^\/([a-z-]+)(?:\s|$)/);
    if(exact)return lookup(exact[1]);
    if(sceneQuestion.test(q))return lookup("swarm-status");
    if(/^(?:review|analy[sz]e|trace) (?:result|item|event)\s*#?\d+\b/i.test(q))return lookup(q.startsWith("trace")?"source-correlation":"session-review");
    if(context.plan&&/^(?:改成|改为|用|换成|只要|调成|再加|调整|再换|增加|改用|change|switch|make (?:it|that)|use|instead|add|set )/i.test(q)&&!/(?:策略|policy)/i.test(q))return lookup("swarm-plan");
    if(context.plan&&(/^\d+\s*(?:台|项|种|nodes?|services?)/.test(q)||q.length<14&&language(q)))return lookup("swarm-plan");
    if(context.session&&/^(?:还有呢|然后呢|为什么|有何依据|依据|why|tell me more|evidence|details)/i.test(q))return lookup("session-review");
    if(agentMarkers.familyIn(q)&&!sessionID.test(q)&&!/封禁|阻断|block|contain|溯源|trace/i.test(q))return lookup("event-search");
    if(sessionID.test(q)&&!catalog.some(s=>s.match.test(q)))return lookup("session-review");
    return catalog.find(s=>s.match.test(q));
  }
  function fail(text){return {text,actions:[],failed:true};}
  const go=(tab,label)=>({kind:"page",tab,label});
  function pageAnswer(q){
    const button=Array.from(document.querySelectorAll(".nav-button")).filter(b=>operatorTabAllowed(b.dataset.tab))
      .map(b=>({tab:b.dataset.tab,zh:workspaceTitles[b.dataset.tab]}))
      .find(({tab,zh})=>[zh,englishUI[zh],tab].some(s=>s&&q.includes(s.toLowerCase())));
    if(!button)return;
    const {tab,zh}=button;
    return {text:t("可以在“"+zh+"”中继续。请在原页面核对并提交变更。","Continue in "+(englishUI[zh]||tab)+". Review changes on that page."),actions:[go(tab,t("打开"+zh,"Open "+(englishUI[zh]||tab)))]};
  }
  async function reviewSession(skill,q,context,read,at,selected){
    const explicit=q.match(sessionID)?.[0];
    const latest=/最近|最新|上一条|last|latest|recent/i.test(q);
    const picked=/当前|所选|这个|选中|current|selected/i.test(q)&&selected;
    let id=explicit||(!latest&&(picked||context.session?.id||selected));
    if(skill.id==="source-containment"&&(latest||!explicit&&!picked)){
      const text=t("请在会话页选中目标后说“封禁当前会话”，或提供完整会话编号。","Select a specific session first or include its full ID. Containment requires an explicit target.");
      return {text,actions:[go("sessions",t("选择会话","Choose session"))]};
    }
    let protocol=context.session&&context.session.id===id?context.session.protocol:"";
    if(!id){
      const {items}=await read("/sessions?limit=1&offset=0&source_filter=exclude");
      if(!items?.length)return fail(t("还没有可供核对的会话。已忽略的来源不在本次查询内。","No visible sessions. Ignored sources are excluded."));
      id=items[0].id;
      protocol=items[0].transport;
    }
    const ref=encodeURIComponent(id);
    const summary=await read("/sessions/"+ref+"/analysis");
    if(!protocol){
      const head=await read("/sessions/"+ref+"?after=1000000000");
      protocol=head.transport;
    }
    const a=sessionTriage.review(summary,protocol);
    context.session={id,protocol};
    const info=summary.assessment?.evidence_status;
    const counts=skill.id==="source-correlation"?
      {related:(summary.related_sessions||[]).length,sensors:new Set((summary.related_sessions||[]).map(i=>i.sensor_id)).size,references:(summary.source_refs||[]).length}:
      {events:a.events.length,incomplete:Number(a.partial),handoffs:Number(a.handoff),chains:a.chain.length,indicators:a.framework.length,denied:Number(a.denied),tasks:(summary.workflow_tasks||[]).length};
    const lines=[t("会话 ","Session ")+id, t("留存 ","Retained ")+(info?info.retained_events+" / "+info.recorded_steps:"—")+"  ·  "+protocol.toUpperCase()];
    const actions=[{kind:"session",id,tab:"sessions",label:t("核对会话","Open session")}];
    if(/摘要|总结|summari[sz]e|summary/i.test(q)){
      const tasks=summary.workflow_tasks||[];
      lines.push(t("调查摘要 · 任务 ","Investigation summary · Tasks ")+tasks.length);
      for(const task of tasks.slice(0,6)){
        const ids=new Set(task.events.map(e=>e.event_id));
        const links=task.edges.filter(e=>e.association==="verified_reference"&&!e.revoked_at&&ids.has(e.origin_event_id)&&ids.has(e.destination_event_id));
        lines.push((task.task_id||task.entry)+" · "+task.scenario_version+" · "+t("已验证交接 ","Verified links ")+links.length);
        for(const e of task.events.slice(-3))lines.push(e.event_id+" · "+e.protocol+" · "+e.action+" · "+(e.risk_level||t("未知","Unknown"))+(e.business?" · r"+e.business.revision:""));
        for(const link of links.slice(0,3))lines.push(link.origin_event_id+" → "+link.destination_event_id);
        if(task.gaps.length)lines.push(t("待核 ","Unresolved ")+task.gaps.join(" · "));
      }
      if(!tasks.length)lines.push(t("缺少任务证据，交接和影响未知。","No task evidence. Handoffs and impact unknown."));
      else lines.push(t("最多六个任务，每项展示最后三条事件及前三条验证关系。","Up to six tasks, last three events and first three verified links per task."));
      return {text:lines.join("\n"),actions,counts};
    }
    for(const task of summary.workflow_tasks||[]){
      const ids=new Set(task.events.map(e=>e.event_id));
      const edges=task.edges.filter(e=>e.association==="verified_reference"&&!e.revoked_at&&ids.has(e.origin_event_id)&&ids.has(e.destination_event_id));
      lines.push(t("已验证交接 ","Verified handoffs ")+edges.length+" / "+task.edges.length);
      for(const edge of edges.slice(0,3))lines.push(edge.origin_event_id+" → "+edge.destination_event_id);
      if(task.gaps?.length)lines.push(t("待核 ","Unresolved ")+task.gaps.join(" · "));
    }
    if(summary.source_scope && ["source-containment","source-correlation"].includes(skill.id)) lines.push(sourceScopeWarning(summary.source_scope));
    if(skill.id==="source-containment"){
      const release=/解封|撤销|解除|unblock|release/i.test(q);
      const active=(summary.containment_expires_at||0)>Date.now()/1000;
      lines.push(active?t("指令有效至 ","Active until ")+fmtTime(summary.containment_expires_at):t("当前没有有效的会话封禁。","No active block on this session."));
      lines.push(t("仅限本探针识别的来源。共享出口可能影响其他访客。规则随探针同步，中心不确认实际拦截。","Limited to this sensor. Shared egress may affect other visitors. Sensors sync asynchronously. Enforcement is unconfirmed."));
      if(active===release && (release || !["loopback","multiple"].includes(summary.source_scope)))actions.push({kind:"contain",id,release,tab:"sessions",label:release?t("核对解封","Review release"):t("核对封禁 15 分钟","Review 15 min block")});
    }else if(skill.id==="source-correlation"){
      const related=summary.related_sessions||[], sensors=new Set(related.map(i=>i.sensor_id));
      lines.push(t("匿名来源引用 ","Anonymous source references ")+(summary.source_refs||[]).length+t(" 个，关联会话 "," · Related sessions ")+related.length+t(" 条，涉及探针 "," · Sensors ")+sensors.size);
      for(const s of related.slice(0,4)){
        lines.push(s.sensor_id+" · "+s.transport.toUpperCase()+" · "+fmtTime(s.last_seen));
        actions.push({kind:"follow",tab:"sessions",id:s.id,protocol:s.transport,label:t("分析 ","Review ")+s.id.slice(0,8)});
      }
      lines.push(t("按相同匿名来源关联，最多返回 20 条。代理或共享出口可能混入不同操作者，无法由此确认个人身份。","Up to 20 related sessions by anonymous source. Proxies and shared networks can mix operators. Identity is unverified."));
    }else{
      const actors={unknown:t("证据不足","Insufficient evidence"),automation:t("自动化线索","Automation indicator"),context:t("使用过上下文","Context observed"),agent:t("疑似 Agent 参与","Possible agent activity")};
      lines.push(actors[a.actor]+" · "+(a.partial?t("样本不完整","Incomplete sample"):t("仅作复核提示","Review only")));
      if(a.chain.length)lines.push(t("行为链命中，需要核对是否为授权脚本。","Behavior sequence matched. Check for approved automation."));
      if(a.framework.length)lines.push(a.framework.map(agentMarkers.describe).join(" / "));
      const reasons=[yes(a.trace,"工具调用标记","Tool marker"),yes(a.context,"复用会话线索","Context reuse"),yes(a.handoff,"核验过的协议交接","Verified handoff"),yes(a.adaptation,"规则变化后选对","Adapted to rule change"),yes(a.denied,"越权提交被拒","Rejected write")].filter(Boolean);
      if(reasons.length)lines.push(reasons.join(" · "));
      for(const e of a.events.slice(-3))lines.push("#"+e.seq+"  "+[...e.signals].join(" · "));
      if(a.matches.length){
        for(const {item,prior,event} of a.matches.slice(0,4))lines.push(item.id+" · #"+event.seq+" · "+(prior?t("披露前线索","Before disclosure"):t("披露后线索","After disclosure")));
      }else lines.push(a.review==="unexplained"?t("多项异常需要复核。","Multiple indicators need review."):t("暂无匹配的公开通告。可在会话内导入已核实的通告摘要。","No matching advisory. Import verified metadata in the session."));
      lines.push(t("脚本或人工也能产生这些行为。时间与信号不能证明 0day、1day 或攻击成功。","Scripts or people can produce similar activity. Timing and signals cannot confirm a zero-day, one-day or successful attack."));
      actions.push({kind:"ask",requires:"source-correlation",label:t("继续溯源","Trace origin"),query:"/source-correlation "+id});
    }
    return {text:lines.join("\n"),actions,counts};
  }
  async function swarm(skill,q,context,read){
    if(skill.id==="swarm-status"&&sceneQuestion.test(q)){
      const data=await read("/scenes");
      return {text:sceneOperations.summary(data),actions:[{kind:"scenes",tab:"swarm",label:t("打开 AI 业务场景","Open AI scenes")}]};
    }
    const site=await read("/swarm");
    const {plan,previous,nodes,catalog,reports,now}=site;
    const eligible=nodes.filter(n=>n.registration==="active");
    const ready=n=>n.services.some(s=>s.name==="http"&&s.state==="ready")&&n.desired_policy.mode!=="paused";
    eligible.sort((a,b)=>Number(ready(b))-Number(ready(a)));
    const sum=cards=>cards.reduce((n,c)=>n+c.services.length,0);
    const lines=[],actions=[];
    const draft=(cards,review,label)=>{
      actions.push({kind:"stage",tab:"swarm",label,proposal:{revision:plan.revision,cards,review}});
    };
    const count=counts(q);
    const follow=context.plan&&(/改成|改为|改用|改到|调整|继续|这份|这个|上面|刚才|换成|再加|多加|切换|只要|增加|change|make (?:it|that)|instead|update|switch|add|use |^用|^\d/.test(q)||q.length<14&&language(q));
    if(skill.id==="swarm-status"){
      const all=plan.cards.concat((previous?.cards||[]).filter(c=>!plan.cards.some(o=>o.node===c.node)&&eligible.some(n=>n.id===c.node&&n.registration_version===c.generation)));
      const current=c=>{
        const r=reports[c.node];
        return r&&r.revision===plan.revision&&r.generation===c.generation&&now-r.at<=30;
      };
      lines.push("v"+plan.revision+" · "+plan.cards.length+t(" 个节点，"," nodes · ")+sum(plan.cards)+t(" 项服务。"," profiles."));
      lines.push(t("含撤下目标，新鲜回执 ","Fresh receipts including withdrawals ")+all.filter(current).length+" / "+all.length);
      for(const c of all)lines.push(c.node+" · "+(current(c)?t("已回执","Acknowledged"):t("待核对","Pending review")));
      actions.push({kind:"live",tab:"swarm",label:t("查看动态拓扑","Open live topology")});
      return {text:lines.join("\n"),actions,counts:{nodes:plan.cards.length,services:sum(plan.cards),targets:all.length,fresh:all.filter(current).length}};
    }else if(skill.id==="swarm-rollback"){
      if(!previous)return fail(t("尚无上一版可载入。","No previous revision is available."));
      lines.push("v"+plan.revision+" → v"+previous.revision+t(" 的配置。将重新发布为新版本。"," configuration. Restoring it creates a new revision."));
      lines.push(previous.cards.map(c=>c.node+" × "+c.services.length).join(" · ")||t("上一版为空，恢复将撤下全部服务。","Previous plan is empty. Restoring it withdraws all services."));
      draft(previous.cards,true,t("核对回滚草稿","Review rollback"));
    }else if(skill.id==="swarm-withdraw"){
      const ids=q.split(/[^a-z0-9_-]+/i);
      const all=/全部|所有|全站|\ball\b/.test(q);
      if(!plan.cards.length)return fail(t("已发布方案中还没有服务。","The published plan has no services."));
      const targets=plan.cards.filter(c=>ids.includes(c.node));
      if((all&&targets.length)||(!all&&!targets.length))return fail(t("请指明要撤下服务的节点编号，或明确说“撤下全部蜜罐群服务”。","Specify the node ID or explicitly request withdrawal of all swarm services."));
      const remove=all?plan.cards:targets;
      lines.push(t("准备撤下以下节点的全部仿真 HTTP 服务，节点登记与历史记录会保留。","Withdraw all simulated HTTP services on the following nodes. Registration and history are preserved."));
      lines.push(remove.map(c=>c.node+" × "+c.services.length).join(" · "));
      draft(plan.cards.filter(c=>!remove.includes(c)),true,t("核对撤下草稿","Review withdrawal"));
    }else if(/多少种|有哪些|目录|catalog|how many|what kinds/.test(q)){
      lines.push(catalog.length+t(" 项只读 HTTP 资源，分属 "," read-only HTTP resources across ")+new Set(catalog.map(s=>s.group)).size+t(" 个分组。每台最多 "," groups. Up to ")+site.max_services+t(" 项。"," per node."));
      lines.push(Object.values(site.groups).map(v=>t(...v)).join(" · "));
      actions.push(go("swarm",t("浏览目录","Browse catalog")));
    }else if(/^(?:部署|发布|确认部署|开始部署|部署草稿|部署这个|部署它|确认发布|deploy|publish|deploy it|deploy this plan|deploy draft)[。！! ]*$/.test(q)){
      if(context.plan){
        const p=context.plan;
        if(p.revision!==plan.revision)return fail(t("站点版本已变化，请重新生成草稿。","The site revision changed. Generate a fresh draft."));
        lines.push(t("核对对话草稿。若已在画布修改，请直接从画布发布。","Review the conversation draft. Publish any canvas edits directly from the canvas."));
        draft(p.cards,true,t("核对对话草稿","Review chat draft"));
      }else{
        lines.push(t("将在编排画布上打开当前草稿进行确认。","Review the current canvas draft before publishing."));
        actions.push({kind:"review",tab:"swarm",label:t("核对画布草稿","Review canvas draft")});
      }
    }else{
      const last=follow?context.plan:null;
      const slotsFor=id=>Math.min(site.max_services,site.service_limits?.[id]??24);
      const targets=eligible.filter(node=>slotsFor(node.id)>0);
      const base=Number(count.nodes??last?.nodes??Math.min(3,site.max_nodes,targets.length||3));
      const add=last&&/再加|多加|增加|\badd\b/.test(q);
      const n=base+(add&&count.nodes?last.nodes:0);
      const total=Number(count.total??last?.total??Math.min(catalog.length,n*6))+(add&&count.total?last.total:0);
      const per=/每台|每个节点|per (?:node|sensor)/.test(q);
      const amount=per&&count.total?n*Number(count.total):total;
      if(n<1||n>site.max_nodes)return fail(t("本站节点数范围为 1–","Site node range is 1–")+site.max_nodes);
      const slots=Array.from({length:n},(_,i)=>slotsFor(targets[i]?.id));
      const capacity=Math.min(catalog.length,slots.reduce((sum,value)=>sum+value,0));
      if(amount<n||amount>capacity||per&&count.total&&slots.some(value=>value<Number(count.total)))
        return fail(t("每台至少 1 项，不能超过各节点上限。可分配的不重复服务最多 ","Use at least one service per node within its limit. Maximum unique services: ")+capacity);
      const prompt=((last?.prompt||"")+" "+q).trim().slice(-600);
      const lang=language(q)||last?.lang||"auto";
      const result=swarmPlanner.plan(prompt,catalog,targets,n,amount,site.groups,plan.cards,false,Infinity,slotsFor);
      const cards=result.cards.map(c=>({...c,language:lang}));
      context.plan={revision:plan.revision,prompt,lang,nodes:n,total:amount,cards};
      const find=id=>catalog.find(s=>s.id===id);
      lines.push(t("基于当前 v","Based on v")+plan.revision+" · "+n+t(" 台节点，"," nodes · ")+amount+t(" 项服务，响应语言 "," services · language ")+lang);
      for(const c of cards){
        const names=c.services.slice(0,3).map(id=>t(find(id).zh,find(id).en));
        lines.push((c.node||t("待绑定","Unbound"))+"   "+names.join(" / ")+(c.services.length>3?"  +"+(c.services.length-3):""));
      }
      if(targets.length<n)lines.push(t("可绑定设备不足。未绑定的节点无法发布。","More registrations required. Unbound nodes cannot be deployed."));
      lines.push(t("载入会替换画布草稿，可撤销。发布后会替换全站资源配置。","Loading replaces the editable draft and can be undone. Publishing replaces the site-wide plan."));
      draft(cards,false,t("放入编排画布","Load into builder"));
      if(targets.length>=n)draft(cards,true,t("核对并部署","Review deployment"));
    }
    return {text:lines.join("\n"),actions};
  }

  function eventFilters(q,at){
    const filters={};
    const id=q.match(sessionID)?.[0];
    if(id)filters.event_id=q.includes("ssh-close-"+id)?"ssh-close-"+id:id;
    const protocols=new Set(q.match(/\b(?:http|ssh|mcp|redis|mysql|ftp|smtp)\b/g));
    if(protocols.size>1)return null;
    const protocol=[...protocols][0];
    if(protocol)filters.protocol=protocol;
    for(const [value,match] of [["high",/高风险|高危|high.risk/],["medium",/中风险|中危|medium.risk/],["low",/低风险|低危|low.risk/]]){
      if(match.test(q)){if(filters.risk)return null;filters.risk=value;}
    }
    const time=q.match(/(\d+)\s*(小时|天|hours?|days?)/);
    if(time){
      const hours=Number(time[1])*(/天|day/.test(time[2])?24:1);
      if(!hours||hours>2160)return null;
      filters.from=new Date(at-3600000*hours).toISOString();
    }
    const code=q.match(/\b(scanner|agent_trace|semantic_followup|sensitive_path|sql_probe|shell_probe|instruction_override)\b/)?.[0];
    if(code)filters.signal=code;
    const family=agentMarkers.familyIn(q);
    if(family)filters.keyword="_"+family;
    const name=q.match(/(?:节点|\bnode)\s+([\w-]+)/)?.[1];
    if(name)filters.node_id=name;
    return filters;
  }
  async function operations(skill,q,context,read,at){
    const lines=[],actions=[];
    let counts={};
    const open=()=>actions.push(go(skill.tab,t("打开原页面","Open workspace")));
    switch(skill.id){
      case "event-search":{
        const more=nextPage(q);
        if(more&&(!context.search?.cursor||at))return fail(t("请在有更多结果的检索后单独请求下一页。","Ask for the next page separately after a search with more results."));
        const filters=more?context.search.filters:eventFilters(q,at||Date.now());
        if(!filters)return {...fail(t("请指定单一协议和风险等级，时间限 1 小时至 90 天。","Use one protocol, one risk level and a 1 hour to 90 day window.")),stop:true};
        if(at)filters.until=new Date(at).toISOString();
        const page=await read("/event-search",filters,more?context.search.cursor:"");
        counts={scanned:page.scanned,matches:page.items.length,high:page.items.filter(e=>e.risk==="high").length,missing:page.unavailable_sequences,more:Number(!!page.next_cursor)};
        context.search={filters,cursor:page.next_cursor,rows:page.items.slice(0,3).map(e=>({id:e.session_id,protocol:e.protocol}))};
        context.session=undefined;
        const target=page.items.find(e=>e.session_id);
        if(target)context.session={id:target.session_id,protocol:target.protocol};
        if(page.pages>1)lines.push(t("累计页数 ","Pages combined ")+page.pages);
        if(target)lines.push(t("后续以首个匹配会话为准 ","Follow first matching session ")+target.session_id);
        const scope=Object.values(filters).join(" · ");
        lines.push(scope||t("本站全部留存事件","All retained site events"));
        lines.push((page.pages>1?t("累计核对 ","Total examined "):t("本页核对 ","Examined on this page "))+page.scanned+t(" 条，匹配 "," · Matches ")+page.items.length);
        if(page.next_cursor)lines.push(t("还有更早记录，可输入“下一页”。","More records available. Ask for the next page."));
        if(page.unavailable_sequences)lines.push(t("缺失序号 ","Unavailable sequences ")+page.unavailable_sequences);
        for(const [index,e] of page.items.slice(0,3).entries()){
          if(agentMarkers.summary(e.signals))lines.push(agentMarkers.summary(e.signals));
          lines.push((index+1)+". "+e.protocol.toUpperCase()+" · "+e.risk+" · "+e.event_id);
          if(e.session_id&&operatorTabAllowed("sessions"))actions.push({kind:"follow",id:e.session_id,tab:"sessions",label:t("核对 ","Review ")+e.session_id.slice(0,8)});
        }
        actions.push({kind:"events",filters,tab:skill.tab,label:t("打开筛选结果","Open filtered events")});
        break;
      }
      case "automatic-review":{
        const x=await read("/automation");
        lines.push(x.rule.config.enabled&&x.scope_current?t("已启用","Enabled"):t("已暂停或场景待核对","Disabled or scope needs review"));
        if(x.library){
          const lib=x.library;
          lines.push(lib.families+t(" 个框架系列 · "," framework families · ")+lib.current.program.rules.length+t(" 条扩展规则"," feed indicators"));
          lines.push((lib.config.enabled?t("定时同步","Scheduled"):t("手动同步","Manual"))+" · "+(lib.last?fmtTime(lib.last):t("尚未同步","Not synced"))+" · "+lib.outcome);
          const d=lib.current.discovery;
          if(d)lines.push(t("发现仓库 ","Repositories found ")+d.found+t(" · 多源验证 "," · Corroborated ")+(d.proofs||[]).length+t(" · 待佐证 "," · Pending ")+d.pending);
          if(lib.last)lines.push(t("重复 ","Duplicates ")+lib.stats.duplicates+t(" · 未通过 "," · Excluded ")+lib.stats.skipped+t(" · AI 暂缓 "," · AI held ")+lib.stats.held);
        }
        if(x.learning){
          const l=x.learning,patterns=l.study.patterns||[];
          lines.push(t("学习样本 ","Sessions studied ")+l.sessions+t(" · 已学习行为链 "," · Learned sequences ")+patterns.length+t(" · 跨节点 "," · Cross-node ")+patterns.filter(p=>p.cross_node).length+t(" · 跨协议 "," · Cross-protocol ")+patterns.filter(p=>p.cross_protocol).length);
          if(patterns.length)lines.push(t("共享出口可能产生误关联。请逐步核对样本。","Shared egress can cause false links. Inspect the recorded steps."));
        }
        lines.push(t("通告摘要 ","Advisories ")+x.advisories+" · "+t("最近记录 ","Recent tasks ")+x.runs.length);
        for(const r of x.runs.slice(0,4))lines.push(fmtTime(r.created)+" · "+r.trigger+" · "+r.result.source+" · "+r.result.focus);
        open();break;
      }
      case "site-health":{
        const h=await read("/health");
        const r=h.readings;
        counts={ready:typeof h.storage?.ready==="boolean"?Number(h.storage.ready):undefined,events:r?.ordinary?.retained,capacity:r?.ordinary?.capacity,offline:r?.offline_nodes,paused:r?.paused_nodes};
        lines.push(h.storage?.ready?t("存储就绪","Storage ready"):t("存储待核对","Check storage"));
        if(r){
          for(const [key,caption] of [["ordinary",t("普通事件","Events")],["ssh_lifecycle",t("SSH 连接","SSH connections")],["agent",t("内部 Agent 动作","Agent actions")]]){
            const x=r[key];
            lines.push(caption+"   "+num(x.retained)+" / "+num(x.capacity)+"  ·  "+t("剩余 ","Free ")+num(x.remaining));
          }
          lines.push(t("心跳不全 ","Incomplete heartbeats ")+r.offline_nodes+t(" 台，策略暂停 "," · Paused ")+r.paused_nodes);
          if(r.ordinary.remaining===0||r.ordinary.retained>=.8*r.ordinary.capacity)lines.push(t("普通事件接近上限，请核对保留周期和备份。","Review retention and backups. Event storage is near capacity."));
        }else lines.push(t("容量和队列暂时不可读。","Capacity and queue readings unavailable."));
        open();
        actions.push({kind:"ask",requires:"node-status",label:t("检查节点","Inspect nodes"),query:"/node-status"});
        break;
      }
      case "delivery-review":{
        const r=(await read("/health")).readings;
        if(!r)return fail(t("本次未取得队列读数。","Queue readings unavailable."));
        const x=r.queues;
        counts={dead:r.dead_letters,failed:r.retraction_failed,fresh:x.fresh,stale:x.stale,unknown:x.unknown,pending:x.fresh?x.pending:undefined};
        lines.push(t("通知死信 ","Dead letters ")+r.dead_letters+t(" 条，撤回失败 "," · Failed retractions ")+r.retraction_failed);
        lines.push(t("队列报告有效 ","Fresh queue reports ")+x.fresh+t("，过期 "," · Stale ")+x.stale+t("，未报 "," · Missing ")+x.unknown);
        lines.push(x.fresh?t("有效报告中待发 ","Pending in fresh reports ")+x.pending:t("没有新鲜报告，积压未知。","No fresh reports. Backlog unknown."));
        open();break;
      }
      case "node-status":{
        const {items,limit}=await read("/nodes");
        counts={nodes:items.length,online:items.filter(n=>!n.revoked&&n.online).length,revoked:items.filter(n=>n.revoked).length};
        lines.push(t("已登记 ","Registered ")+items.length+" / "+limit);
        for(const n of items)lines.push(n.id+"  ·  "+(n.revoked?t("已撤销","Revoked"):n.online?t("在线","Online"):t("心跳不全","Incomplete heartbeat")));
        open();break;
      }
      case "node-policy":{
        const {items}=await read("/nodes");
        const keys=q.split(/[^a-z0-9_-]+/);
        const targets=items.filter(n=>keys.includes(n.id.toLowerCase()));
        const global=/默认|全站|default|site-wide/.test(q);
        if(targets.length>1||global&&targets.length)return fail(t("请一次核对一个节点或中心默认策略。","Specify one node or the site default."));
        const id=targets[0]?.id||"";
        if(!id&&!global)return {text:t("请给出一个确切的节点编号，或指定中心默认策略。\n","Choose a node ID or specify the site default.\n")+items.map(n=>n.id).join(" · "),actions:[go("policy",t("查看策略","Open policy"))]};
        const policy=await read(id?"/nodes/"+encodeURIComponent(id)+"/policy":"/policy");
        lines.push((id||t("中心默认","Site default"))+" · v"+policy.version+" · "+policy.mode+" · "+policy.sample_percent+"%");
        lines.push(policy.expires_at?t("当前到期时间 ","Expires ")+fmtTime(policy.expires_at):t("未设置到期时间。","No expiry set."));
        const mode=/暂停|pause/.test(q)?"paused":/交互验证|adaptive/.test(q)?"adaptive":/恢复诱捕|观察模式|resume|observe/.test(q)?"observe":"";
        const ttl=/24\s*(小时|h)/.test(q)?86400:/1\s*(小时|h)/.test(q)?3600:900;
        if(mode){
          lines.push(t("可预填模式 ","Prepare ")+mode+" · "+ttl/60+t(" 分钟。仅在策略页保存后生效。"," min. Review and save in the policy editor."));
        }
        actions.push({kind:"policy",id,tab:"policy",version:policy.version,mode,ttl,label:t("核对策略","Review policy")});
        break;
      }
      case "alert-review":{
        const {items}=await read("/alerts?limit=20&offset=0&status=open&source_filter=exclude");
        const high=items.filter(x=>(x.permission_risk?.level||x.severity)==="high");
        counts={sample:items.length,high:high.length};
        lines.push(t("最近 20 条可见待查告警中，实际返回 ","Open alerts returned (latest 20 visible) ")+items.length+t(" 条，高优先级 "," · High priority ")+high.length);
        for(const i of high.concat(items.filter(x=>!high.includes(x))).slice(0,4)){
          lines.push(i.sensor_id+" · "+(i.permission_risk?.level||i.severity)+" · "+fmtTime(i.updated));
          if(operatorTabAllowed("sessions"))actions.push({kind:"follow",id:i.session_id,tab:"sessions",label:t("分析 ","Review ")+i.session_id.slice(0,8)});
        }
        open();break;
      }
      case "audit-review":{
        const audit=await read("/audit?limit=5");
        counts={verified:typeof audit.valid==="boolean"?Number(audit.valid):undefined,sample:audit.items.length};
        lines.push(audit.valid?t("审计链校验通过","Audit chain verified"):t("审计链校验未通过","Audit verification failed"));
        for(const entry of audit.items)lines.push("#"+entry.id+" · "+entry.action+" · "+fmtTime(entry.created));
        open();break;
      }
      case "case-queue":{
        const all=await read("/case-queue?status=open&limit=1");
        const unassigned=await read("/case-queue?status=open&scope=unassigned&limit=1");
        counts={open:all.total,unassigned:unassigned.total};
        lines.push(t("未结案件 ","Open cases ")+all.total+t(" 件，未分配 "," · Unassigned ")+unassigned.total);
        open();break;
      }
      case "operations-report":{
        const days=Number(q.match(/(\d+)\s*(天|days?)/)?.[1]||(/日报/.test(q)?1:/月报/.test(q)?30:7));
        if(days<1||days>90)return fail(t("报告范围为 1–90 天。","Choose 1–90 days."));
        const r=await read("/reports/operations?timezone=UTC&days="+days);
        counts={days,active:r.days_with_events};
        lines.push(t("UTC 滚动窗口 ","UTC rolling window ")+days+t(" 天，以下分别为本期与上期。"," days · current / previous"));
        for(const [key,label] of [["events",t("交互","Interactions")],["sessions",t("会话","Sessions")],["risk_high",t("高风险","High risk")],["alerts_new",t("新增告警","New alerts")]]){
          const field=r.sections.flatMap(s=>s.rows).find(row=>row.id===key);
          if(field){counts[key]=field.count;counts["previous_"+key]=field.previous;}
          if(field)lines.push(label+"   "+num(field.count)+" / "+num(field.previous));
        }
        lines.push(t("有留存事件的日期 ","Days with retained events ")+r.days_with_events+" / "+r.window.days);
        actions.push({kind:"report",days,tab:"ops-report",label:t("打开同范围报告","Open matching report")});
        break;
      }
    }
    return {text:lines.join("\n"),actions,counts,stop:skill.id==="event-search"&&!context.session};
  }
  async function answer(input,context,run,planned,at){
    const q=normalize(input);
    if(/^(?:打开|进入|前往|跳到|open |go to )/.test(q)){
      const answer=pageAnswer(q);
      if(answer)return answer;
    }
    // Workflows with their own authorization, one-time downloads or independent
    // approval stay in the native workspace. Never replay a button by text.
    const workflows=[
      ["workflow",/时间线|交接记录|工作流|timeline|workflow/],
      ["scenarios",/场景(?:部署|分配|版本|日历)|发布场景|scenario/],
      ["operations",/通知|诱饵资源|轮换诱饵|通知策略|connector|notification/],
      ["aidecoy",/诱饵命中|蜜饵|decoy hits?/],
      ["defense",/回归测试|防御验证|defense|regression/],
      ["agents",/内部代理|内部 agent|代理基线|internal agent/],
      ["ai-trials",/ai\s*试验|试验计划|ai trials?/],
      ["operators",/操作员|人员权限|组织登录|登录策略|operators?|sign-in policy/],
      ["approvals",/待我审批|待审批|待批准|approvals?/],
      ["evidence-access",/申请取证|取证申请|evidence access/],
      ["external-observations",/外部观测|脱敏批次|external observations?/],
      ["sources",/忽略来源|白名单|ignored sources?|allowlist/],
      ["nodes",/登记设备|注册节点|批量登记|设备登记|登记节点|接入探针|enroll|register (?:a )?(?:node|sensor)/]
    ];
    const page=!planned&&!q.startsWith("/")&&workflows.find(([tab,pattern])=>pattern.test(q)&&operatorTabAllowed(tab));
    if(page){
      const tab=page[0],zh=workspaceTitles[tab];
      return {text:t("已定位到“"+zh+"”。请在原页面核对目标、权限及变更。","Continue in "+(englishUI[zh]||tab)+" to review the scope and permissions."),actions:[go(tab,t("打开"+zh,"Open "+(englishUI[zh]||tab)))]};
    }
    const skill=planned||route(q,context);
    if(!skill)return pageAnswer(q)||{...fail(t("我没有确定对应的操作。可以从技能库选一项，或告诉我具体的节点、会话或要查看的指标。","Choose a skill or name the node, session or metric to review.")),library:true};
    if(!allowed(skill))return fail(t("当前账号无此权限。请查看可用技能。","Your role cannot use this skill."));
    if(!enabled(skill))return {...fail(skill.title()+t(" 已停用，请在技能库中启用。"," is disabled. Enable it in Skills.")),library:true};
    if(["session-review","source-correlation"].includes(skill.id)&&!sessionID.test(q)){
      const pick=q.match(/第\s*([一二三四五六七八九十]|\d+)\s*条|(?:result|item|event)\s*#?(\d+)\b/i);
      if(pick){
        const row=context.search?.rows[(numberWords[pick[1]]||Number(pick[1]||pick[2]))-1];
        if(!row?.id||!enabled(lookup("event-search")))return fail(t("没有可核对的对应记录。请检查最近一次事件检索。","No matching session. Review the last event search."));
        context.session=row;
      }
    }
    const read=async (path,filters,cursor)=>{
      if(path==="/event-search"){
        const page={items:[],scanned:0,unavailable_sequences:0,next_cursor:cursor,pages:0};
        do{
          const part=await run.read(skill,path,{...filters,limit:20,cursor:page.next_cursor});
          page.pages++;page.items.push(...part.items);page.scanned+=part.scanned;page.unavailable_sequences+=part.unavailable_sequences||0;
          page.next_cursor=part.next_cursor;
        }while(page.next_cursor&&page.pages<(planned?5:1));
        return page;
      }
      return run.read(skill,path);
    };
    const result=await (sessionSkills.includes(skill.id)?reviewSession:skill.id.startsWith("swarm-")?swarm:operations)(skill,q,context,read,at,run.selected);
    return {...result,skill:skill.id,actions:result.actions?.map(a=>({...a,skill:skill.id}))};
  }
  async function respond(input,context,run,confirmed=false){
    const clauses=input.split(/(?:然后|接着|再帮我|并且|[；;]|,?\s*then\s+|\s+and then\s+)/i).map(q=>q.trim()).filter(Boolean);
    if(clauses.length<2||input.startsWith("/"))return answer(input,context,run);
    if(clauses.some(q=>nextPage(normalize(q))))return fail(t("请单独请求下一页。","Ask for the next page separately."));
    if(clauses.length>run.steps)return fail(t("超出本次步骤上限，未执行。上限为 ","No queries sent. Step limit exceeded · ")+run.steps);
    const at=confirmed?.at||Date.now();
    const plan=clauses.map(q=>{
      const trace=/追踪任务|任务交接|时间线|交接证据|timeline|task handoff|trace (the |its )?task|摘要|总结|summari[sz]e|summary/i.test(q);
      const skill=trace?lookup("session-review"):route(normalize(q),context);
      const filters=skill?.id==="event-search"?eventFilters(normalize(q),at):undefined;
      return {q,trace,skill,filters};
    });
    const blocked=plan.findIndex(x=>!x.skill||x.filters===null||!enabled(x.skill)||["swarm-plan","swarm-rollback","swarm-withdraw","source-containment","node-policy"].includes(x.skill.id));
    if(blocked!==-1)return fail(t("未执行。请核对技能开关、只读范围与权限，步骤 ","No queries sent. Check skill, scope and access at step ")+(blocked+1));
    const estimate=plan.reduce((n,x)=>n+(x.skill.id==="event-search"?5:sessionSkills.includes(x.skill.id)?3:x.skill.id==="case-queue"?2:1),0);
    const text=[t("本站只读 · 已核对页面权限 · 预计最多 ","Site read-only · View access checked · Up to ")+estimate+t(" 次查询，预算 "," requests · Budget ")+run.requests,
      plan.map((x,i)=>(i+1)+". "+x.q+" · "+x.skill.title()+(x.filters?" · "+Object.values(x.filters).join(" · ")+" → "+new Date(at).toISOString()+t(" · 最多五页，取首个会话"," · ≤5 pages, first session"):"")).join("\n")],actions=[];
    const binding={at,id:context.session?.id||"",selected:run.selected,search:context.search,skills:plan.map(x=>x.skill.id).join(",")};
    if(confirmed&&(confirmed.id!==binding.id||confirmed.selected!==binding.selected||confirmed.search!==binding.search||confirmed.skills!==binding.skills||Date.now()-at>300000))return fail(t("计划过期或会话有变，请重新提问。","Plan expired or context changed. Ask again."));
    if(!confirmed&&(plan.length>=3||plan.some(x=>x.filters)||estimate>run.requests))return {text:text.join("\n"),actions:[{kind:"run-plan",label:t("执行只读查询","Run read-only plan"),query:input,binding}]};
    const started=performance.now();
    for(const [i,{q,skill,trace}] of plan.entries()){
      const label=(i+1)+". "+skill.title();
      if(!run.alive())throw Error("stopped");
      if(trace&&!context.session&&!sessionID.test(q)){
        text.push(label+t(" · 无可追踪的会话，停止。"," · No session to follow. Stopped."));break;
      }
      try{
        const tick=performance.now();
        const stepContext={...context};
        const reply=await answer(q,stepContext,run,skill,at);
        if(!reply.failed)Object.assign(context,stepContext);
        text.push(label+" · "+Math.round(performance.now()-tick)+" ms\n"+reply.text);
        actions.push(...(reply.actions||[]));
        if(!reply.skill||reply.stop||reply.failed){text.push(t("没有足够的结果，后续步骤未执行。","Insufficient results. Remaining steps skipped."));break;}
      }catch(err){
        if(!run.alive())throw err;
        text.push(label+" · "+run.diagnose(err)+t(" 后续步骤未执行。"," Remaining steps skipped."));break;
      }
    }
    text.push(Math.round(performance.now()-started)+" ms");
    return {text:text.join("\n\n"),actions};
  }
  return {answer:respond,guide,lookup,available,permitted,enabled};
})();
