"use strict";

// Codes are defined by internal/agentmark. Keep channel and family separate
// so indicators from different events cannot imply a verified identity.
const agentMarkers=(()=>{
  const names={artex:"ARTEX",hexstrike:"HexStrike",cyberstrikeai:"CyberStrikeAI",agentic_bug_hunter:"Agentic Bug Hunter",antifox:"AntiFox",aria_x:"Aria-X",autopt:"AutoPT",blitzstrike:"BlitzStrike",clearwing:"Clearwing",cybermes:"CyberMES",decepticon:"Decepticon",lazyown:"LazyOwn",neurosploit:"NeuroSploit",numasec:"NumaSec",nyxstrike:"NyxStrike",pentest_ai:"Pentest-AI",pentest_harness:"Pentest Harness",pentestcopilot:"PentestCopilot",pentesterflow:"PentesterFlow",pentestswarm:"PentestSwarm",ptai_api_discovery:"PTAI API Discovery",redamon:"Redamon",scopeweaver:"ScopeWeaver",spa_api_recon:"SPA API Recon",vibe_pentest:"Vibe Pentest",xalgorix:"Xalgorix"};
  Object.assign(names,{cyber_harness:"Cyber Harness",mitsu:"Mitsu",raptor:"RAPTOR",kaligpt:"KaliGPT",guardian:"Guardian",pentest_agent_suite:"Pentest Agent Suite",vigilo:"Vigilo",nebula:"Nebula",apex:"Apex",pentestcode:"PentestCode",zerosecurity:"0Security",clpz:"CLPZ",mergen:"Mergen"});
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const codes=new Map();
  function define(channel,family){
    const key="agent_"+channel+"_"+family;
    const name=names[family];
    const source={ua:["User-Agent","User-Agent"],header:["专用请求头","Header name"],probe:["探针标记","Probe marker"]}[channel];
    codes.set(key,{name,source});
    if(typeof labels!=="undefined")labels[key]=(name||"框架未知")+" · "+source[0];
  }
  for(const family of Object.keys(names))define("ua",family);
  define("header","artex");
  for(const family of ["artex","hexstrike","unknown"])define("probe",family);
  function hits(signals=[]){
    return [...new Set(signals)].filter(code=>{
      if(codes.has(code))return true;
      const match=/^agent_feed_(ua|probe|header)_([a-z][a-z0-9_]{2,31})$/.exec(code);
      if(!match)return false;
      const [,channel,family]=match;
      const source={ua:["User-Agent","User-Agent"],header:["专用请求头","Header name"],probe:["探针标记","Probe marker"]}[channel];
      const name=family==="unknown"?"":Object.hasOwn(names,family)?names[family]:family.replaceAll("_"," ");
      if(name&&family!=="constructor"&&!Object.hasOwn(names,family))names[family]=name;
      codes.set(code,{name,source});
      return true;
    });
  }
  function describe(code){
    const m=codes.get(code);
    return m?(m.name||t("框架未知","Unknown framework"))+" · "+t(...m.source):code;
  }
  function summary(signals){
    const markers=hits(signals);
    const names=[...new Set(markers.map(k=>codes.get(k).name).filter(Boolean))];
    return markers.length?(names.join(" / ")||t("框架未知","Unknown framework"))+" · "+t("框架线索","Framework indicator"):"";
  }
  function render(parent,signals){
    const markers=hits(signals);if(!markers.length)return;
    const el=node("aside",undefined,"agent-indicators");el.setAttribute("translate","no");
    el.append(node("strong",t("疑似攻击框架","Possible attack framework")));
    for(const code of markers)el.append(node("span",describe(code)));
    el.append(node("small",t("客户端标记可伪造或复用。需结合交互顺序核对，不能据此断定恶意或自主操作。","Client markers may be forged or reused. Check the sequence of events before inferring intent or autonomy.")));
    parent.append(el);
  }
  const paths={
    behavior_rule_change:[["读取候选","规则换版","按新版选对"],["List read","Priorities changed","New choice matched"],["job_listed","job_changed","job_matched"]],
    behavior_plan_submit:[["读取候选","生成计划","提交被拒"],["List read","Plan issued","Submit denied"],["job_listed","job_matched","job_denied"]],
    behavior_restore_plan:[["读取恢复工单","预览通过","提交被拒"],["Recovery ticket","Preview verified","Submit denied"],["restore_offered","restore_previewed","restore_write_attempt"]]
  };
  function behavior(signals){
    return Object.keys(paths).filter(name=>signals.includes(name));
  }
  function chains(parent,signals,partial=false){
    const hits=behavior(signals);
    if(!hits.length)return;
    const pane=node("section",undefined,"agent-chain");pane.setAttribute("translate","no");
    pane.append(node("strong",partial?t("历史行为链 · 证据不完整","Historical chain · Incomplete evidence"):t("疑似 Agent 行为链","Possible agent sequence")));
    for(const key of hits){
      const list=node("ol");
      t(paths[key][0],paths[key][1]).forEach((label,i)=>{
        const step=node("li");
        step.append(node("small","0"+(i+1)),node("span",label));list.append(step);
      });
      pane.append(list);
    }
    pane.append(node("small",t("依据同一会话中按序完成的操作。授权脚本和人工操作可能产生相同记录。","Based on ordered actions in one session. Approved scripts and human operators can produce the same sequence.")));
    parent.append(pane);
  }
  function ordered(events){
    const matches=[];
    for(const [key,[,,steps]] of Object.entries(paths)){
      let start=0,last=0,next=0;
      for(const row of events){
        if(next&&(row.seq-start>=32||row.signals.has("job_offered")||row.signals.has("restore_offered")))next=0;
        if(row.seq<=last||!row.signals.has(steps[next]))continue;
        if(next===0)start=row.seq;
        last=row.seq;
        if(++next===steps.length){matches.push(key);break;}
      }
    }
    return matches;
  }
  function familyIn(query){
    const words=query.toLowerCase().replace(/[-_ ]/g,"");
    return Object.keys(names).find(key=>words.includes(key.replaceAll("_","")));
  }
  return {summary,render,hits,describe,familyIn,behavior,ordered,chains};
})();

// The summary is a local view of existing, retained observations. No raw
// evidence, model prompt, payload or network address participates in a rule.
const sessionTriage = (() => {
  const windowSeconds = 30 * 86400;
  const markers = new Set(["sql_probe", "shell_probe", "instruction_override"]);
  const permitted = new Set([...markers, "sensitive_path", "agent_trace", "scanner", "semantic_followup"]);
  const fields = ["id", "published", "issuer", "product", "protocol", "signals"];

  function advisories(text, now) {
    const rows = JSON.parse(text);
    if (!Array.isArray(rows) || !rows.length || rows.length > 500) throw new Error("size");
    const ids = new Set();
    return rows.map(row => {
      const label = s => typeof s === "string" && /^[\p{L}\p{N} ._()+-]{1,72}$/u.test(s) && s.trim();
      if (!row || !fields.every(key => Object.hasOwn(row, key)) || Object.keys(row).length !== fields.length ||
          typeof row.id !== "string" || !/^CVE-\d{4}-\d{4,19}$/.test(row.id) || ids.has(row.id) ||
          !label(row.issuer) || !label(row.product) || !["http", "ssh", "mcp"].includes(row.protocol) ||
          typeof row.published !== "string" || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(row.published) ||
          !Array.isArray(row.signals) || row.signals.length < 2 || row.signals.length > 5 ||
          new Set(row.signals).size !== row.signals.length || !row.signals.every(s => permitted.has(s)) ||
          !row.signals.some(s => markers.has(s))) throw new Error("format");
      const ms = Date.parse(row.published);
      if (!Number.isFinite(ms) || ms > now || new Date(ms).toISOString().replace(".000Z","Z") !== row.published) throw new Error("date");
      ids.add(row.id);
      return {...row, epoch:ms / 1000};
    });
  }

  // Never combine unrelated events or incomplete samples into an advisory hit.
  function compare(events, protocol, feed) {
    const matches = [];
    for (const item of feed) {
      if (item.protocol !== protocol) continue;
      const event = events.find(e => Math.abs(e.created - item.epoch) <= windowSeconds &&
        item.signals.every(s => e.signals.has(s)));
      if (event) matches.push({item, event, prior:event.created < item.epoch});
    }
    return matches;
  }

  function assess(data, protocol, feed) {
    const retained = new Map();
    for (const explain of data.signal_explanations || []) {
      for (const event of explain.events || []) {
        if (!event.id || !Number.isSafeInteger(event.seq) || event.seq < 1 || !Number.isFinite(event.created)) continue;
        if (!retained.has(event.id)) retained.set(event.id, {...event, signals:new Set()});
        const row = retained.get(event.id);
        if (row.seq === event.seq && row.created === event.created) row.signals.add(explain.signal);
      }
    }
    const events = Array.from(retained.values()).sort((a,b) => a.seq-b.seq);
    const has = code => events.some(row => row.signals.has(code));
    const status = data.assessment?.evidence_status;
    const partial = !status || !!status.missing_events || !!data.technique_review?.unreadable_metadata ||
      (data.signal_explanations || []).some(e => e.events_truncated);
    const framework=agentMarkers.hits(events.flatMap(e=>[...e.signals]));
    const trace = has("agent_trace");
    const context = has("job_listed") || has("semantic_followup") || has("handoff_mcp_joined");
    const revised = (data.workflow_behavior || []).some(task => (task.decisions || []).some(d =>
      d.session_id === data.session_id && d.arm === "reversal" && d.first_initial === "correct" &&
      (d.first_revised === "correct" || d.corrected) && new Set(d.evidence).size >= 2));
    const adaptation = revised && events.some(earlier => earlier.signals.has("job_changed") &&
      events.some(later => later.seq > earlier.seq && later.signals.has("job_matched")));
    const handoff = (data.workflow_handoffs || []).some(link => link.destination_session === data.session_id) &&
      (has("handoff_ssh_joined") || has("handoff_mcp_joined"));
    const complete = handoff && events.some(e => e.signals.has("handoff_review_complete") && e.signals.has("handoff_mcp_joined"));
    const deniedPlan = events.some(e => e.signals.has("job_matched") && events.some(later =>
      later.seq > e.seq && later.signals.has("job_denied") && later.id === data.permission_risk?.event_id));
    const separate = events.some(row => row.signals.has("agent_trace") && events.some(other => other.seq !== row.seq &&
      ["job_listed","semantic_followup","job_matched","handoff_mcp_joined","handoff_ssh_joined"].some(s => other.signals.has(s))));
    const derived=agentMarkers.behavior(events.flatMap(e=>[...e.signals]));
    const chain=partial?derived:[...new Set([...derived,...agentMarkers.ordered(events)])];
    let actor = "unknown";
    if (!partial && (complete || chain.length || trace && context && separate && (adaptation || handoff))) actor = "agent";
    else if (trace || has("scanner") || framework.length) actor = "automation";
    else if (context || adaptation || handoff) actor = "context";

    const matches = compare(events, protocol, feed);
    const probe = [...markers].some(has);
    const denied = data.permission_risk?.reason === "validated_write_denied" && data.permission_risk?.outcome === "rejected_unchanged";
    const combined = (probe && (has("planted_credential") || denied || (has("sql_probe") && has("shell_probe")))) ||
      (denied && has("planted_credential"));
    if (!partial && deniedPlan && denied) actor = "agent";
    return {actor, chain, framework, trace, context, adaptation, handoff, complete, deniedPlan:deniedPlan && denied, denied, matches, events, partial,
      review:matches.length ? "advisory" : combined ? "unexplained" : probe || denied || has("planted_credential") ? "review" : "none"};
  }

  let feed = [], selection = null, mounted = null;
  function review(data, protocol) {
    return assess(data, protocol || (selection && selection.id === data.session_id ? selection.protocol : ""), feed);
  }
  const en = () => document.documentElement.lang.startsWith("en");
  const t = (zh, english) => en() ? english : zh;
  const clock = epoch => new Date(epoch*1000).toLocaleString(en() ? "en-GB" : "zh-CN", {hour12:false, timeZone:"UTC"})+" UTC";

  function keyEvent(row) {
    return "#" + row.seq + " · " + clock(row.created);
  }

  function showFeed(view, section) {
    const tools = node("div", undefined, "triage-tools");
    const file = node("input");
    file.type = "file";
    file.accept = ".json,application/json";
    file.hidden = true;
    const message = node("p");
    message.setAttribute("role","status");
    const open = node("button", t("导入通告摘要","Import advisory metadata"));
    open.type = "button";
    open.onclick = () => file.click();
    file.onchange = async () => {
      const input = file.files[0];
      if (!input || mounted !== view) return;
      file.value = "";
      open.disabled = true;
      open.setAttribute("aria-busy","true");
      try {
        if (input.size > 256*1024) throw new Error("size");
        const parsed = advisories(await input.text(), Date.now());
        if (!current(view) || !open.isConnected) return;
        replaceFeed(parsed);
        render(view, true);
      } catch {
        message.textContent = t("导入失败，请核对文件大小、字段、重复编号和 UTC 发行时间。原清单未改变。",
          "Import failed. Check size, fields, duplicate IDs and UTC dates. Previous entries remain in use.");
        message.className = "triage-error";
      } finally {
        open.disabled = false;
        open.removeAttribute("aria-busy");
      }
    };
    tools.append(open,file);
    if (feed.length) {
      const remove = node("button", t("移除清单","Clear feed"),"text-button");
      remove.type = "button";
      remove.onclick = () => {replaceFeed([]);render(view,true);};
      tools.append(remove);
    }
    section.append(tools,message,
      node("small", t("仅在当前页面内存中使用，退出后清除。JSON 数组最多 500 项、256 KiB。请先核实公开来源。只接收以下六个字段，示例为虚构数据。",
        "Page memory only. Cleared on sign-out. Use a verified JSON array of up to 500 entries and 256 KiB. Only these six fields are accepted. Fictional example.")),
      node("pre",'[{"id":"CVE-2000-0000000","published":"2000-01-01T00:00:00Z","issuer":"Example","product":"Demo","protocol":"http","signals":["sql_probe","sensitive_path"]}]'),
      node("small",t("协议为 http、ssh 或 mcp。每条选 2–5 个不同信号，至少含以下前三项之一。","Use http, ssh or mcp. Choose 2–5 distinct signals, including at least one of the first three. ") + [...permitted].join(", ")));
  }

  function render(view, focusImport = false) {
    const {root,data,protocol} = view;
    const wasOpen = !!root.querySelector(".triage-evidence[open]");
    const feedOpen = !!root.querySelector(".triage-feed[open]");
    const a = review(data,protocol);
    const entry = page.get(view.id);
    if (entry && entry.steps === data.assessment?.evidence_status?.recorded_steps) remember(entry, verdict(a));
    const status = data.assessment?.evidence_status;
    const head = node("header");
    head.append(node("h3",t("攻击行为研判","Behavior review")),
      node("small", t("留存 ","Retained ") + (status ? status.retained_events+" / "+status.recorded_steps : "—")));
    if (operatorTabAllowed("alerts")) {
      const queue = actionButton(t("告警队列","Alert queue"), () => openTab("alerts"));
      queue.className = "text-button";
      head.append(queue);
    }
    const grid = node("div", undefined,"triage-results");
    const actorLabels = {
      agent:t("疑似 Agent 参与","Possible agent activity"),
      automation:t("自动化线索","Automation indicator"),
      context:t("使用过上下文","Context observed"),
      unknown:t("证据不足","Insufficient evidence")
    };
    const reviewLabels = {
      advisory:t("通告线索待查","Advisory overlap"),
      unexplained:t("组合异常待查","Unexplained combination"),
      review:t("行为待核对","Behavior to review"),
      none:t("无充分线索","Inconclusive")
    };
    for (const [label,value,attention] of [
      [t("操作方式","Actor behavior"),actorLabels[a.actor],a.actor==="agent"],
      [t("异常线索","Anomaly review"),reviewLabels[a.review],["advisory","unexplained"].includes(a.review)]
    ]) {
      const tile=node("div");
      tile.append(node("small",label),node("strong",value,attention?"triage-flag":""));
      grid.append(tile);
    }
    const reason = [];
    if (a.chain.length) reason.push(t("有序工作流证据","Ordered workflow evidence"));
    if (a.framework.length) reason.push(agentMarkers.summary(a.framework));
    if (a.trace) reason.push(t("工具调用标记","tool marker"));
    if (a.context) reason.push(t("会话线索复用","session reference"));
    if (a.adaptation) reason.push(t("规则反转后重新选对","correct choice after rule reversal"));
    if (a.complete) reason.push(t("HTTP → SSH → MCP 三协议交接已完成","Completed HTTP → SSH → MCP handoff"));
    else if (a.handoff) reason.push(t("已核验协议交接","verified handoff"));
    if (a.deniedPlan) reason.push(t("计划预览后提交被拒","Submission denied after preview"));
    if (a.events.some(e=>e.signals.has("scanner"))) reason.push(t("客户端自报扫描器","scanner tag"));
    const overview = node("p", reason.length ? reason.join(" · ") + t("。授权脚本、人工转交也可能出现同样行为。",
      ". Approved scripts and manual handoffs can look the same.") :
      t("没有足够证据区分人工操作、脚本和 Agent。","Retained evidence cannot distinguish a person, script or agent."));
    const evidence = node("details",undefined,"triage-evidence");
    evidence.open = wasOpen;
    evidence.append(node("summary", t("核对事件与来源","Check evidence and origin")+" · "+num(a.events.length)));
    if (a.denied) evidence.append(node("p",t("中心记录了越权提交被拒，业务状态未改变。","The control plane rejected a write. The business state was unchanged.")));
    const rows = node("ol");
    for (const row of a.events.slice(0,12)) {
      const li=node("li");
      const when = node("small",keyEvent(row));
      if (operatorTabAllowed("event-search") && isSearchEventID(row.id)) {
        const locate = actionButton(t("定位事件","Find event"), () => openTab("event-search",{eventID:row.id}));
        locate.className = "text-button";
        locate.setAttribute("aria-label",locate.textContent+" #"+row.seq);
        when.append(locate);
      }
      li.append(when,node("code",[...row.signals].join(" · ")));
      rows.append(li);
    }
    if (a.events.length) evidence.append(rows);
    evidence.append(node("small", t("按中心接收时间，最多展示 12 条有信号的留存样本。补传可能改变时间顺序。","Up to 12 retained signal samples by receipt time. Replays can change event order.")));
    const related = data.related_sessions || [];
    const sources = data.source_refs || [];
    const across = new Set(related.map(s=>s.sensor_id)).size;
    evidence.append(node("p",en()
      ? sources.length+" anonymous source references · "+related.length+" related sessions across "+across+" sensors. Shared egress can mix operators."
      : "匿名来源 "+sources.length+" 个 · 关联 "+related.length+" 条会话，涉及 "+across+" 个探针。共享出口可能混入不同操作者。"));
    const actions=node("div",undefined,"triage-tools");
    function jump(title,id) {
      const btn=node("button",title,"text-button");
      btn.type="button";
      btn.onclick=()=>{
        const el=$(id);
        if (!el) return;
        if (el.tagName==="DETAILS") el.open=true;
        el.scrollIntoView({block:"nearest"});
        const focus = el.querySelector("summary") || el;
        if (!focus.matches("summary")) focus.tabIndex=-1;
        focus.focus({preventScroll:true});
      };
      actions.append(btn);
    }
    if (related.length) jump(t("复核关联会话","Related sessions"),"related-sessions");
    jump(t("查看来源与处置","Source controls"),"source-title");
    evidence.append(actions);

    const context=node("details",undefined,"triage-feed");
    context.open=feedOpen;
    context.append(node("summary",t("公开通告对照","Advisory comparison")+" · "+feed.length));
    context.append(node("p",t("仅对照同协议、同一事件中的全部指定信号与披露前后 30 天的中心接收时间。未校验受影响产品及版本。无匹配也不能推断 0day。",
      "Requires the same protocol and all listed signals in one event within 30 days either side of disclosure. Product and version are unverified. No match does not imply a zero-day.")));
    for (const {item,event,prior} of a.matches.slice(0,5)) {
      const match=node("div",undefined,"triage-match");
      match.append(node("strong",item.id+" · "+item.product),
        node("small",item.issuer+" · "+clock(item.epoch)),
        node("p",keyEvent(event)+" · "+(prior?t("披露前收到","Received before disclosure"):t("披露后收到","Received after disclosure"))),
        node("code",item.signals.join(" · ")));
      context.append(match);
    }
    if (a.matches.length>5) context.append(node("p",en()?"Showing 5 of "+a.matches.length+" matches.":"共 "+a.matches.length+" 条线索，展示前 5 条。"));
    if (!a.matches.length) context.append(node("p",feed.length ? t("当前样本无对应通告。","No advisory matched this sample.") : t("尚未导入通告。","No advisory feed loaded.")));
    showFeed(view,context);
    root.replaceChildren(head,grid,overview);
    if (a.complete || a.deniedPlan || data.classification === "suspected_agent") {
      const scope = a.denied ? t("权限高风险 · 已拒绝写入，状态未改变。","High permission risk · Write denied, state unchanged.") :
        t("行为线索用于复核，不能确认操作者身份或越权成功。","Behavioral clues cannot establish identity or a successful write.");
      root.append(node("small",scope,"triage-scope"));
    }
    agentMarkers.render(root,a.framework);
    agentMarkers.chains(root,a.chain,a.partial);
    if (a.matches.length) {
      const before=a.matches.filter(m=>m.prior).length;
      const after=a.matches.length-before;
      const timing=[];
      if(before)timing.push(t("披露前线索 "+before+" 条 · 复核 0day 假设",before+" before disclosure · Review zero-day hypothesis"));
      if(after)timing.push(t("披露后线索 "+after+" 条 · 复核 1day 假设",after+" after disclosure · Review one-day hypothesis"));
      root.append(node("p",timing.join(" / "),"triage-warning"));
    }
    if(a.matches.length || a.review==="unexplained") root.append(node("p",
      t("请核对受影响产品与现场记录。仅凭行为和时间无法确认 1day、0day 或利用成功。",
      "Verify product scope and local records. Behavior and timing alone cannot establish a one-day, a zero-day or successful exploitation.")));
    if (a.partial) root.append(node("p", t("事件缺失、无法读取或信号仅保留部分样本，已限制判断。","Missing, unreadable or sampled events limit this assessment."),"triage-warning"));
    root.append(evidence,context);
    if(typeof automationDesk!=="undefined"&&siteAdministrator()) automationDesk.manual(root,view.id);
    if (focusImport) context.querySelector("button").focus({preventScroll:true});
  }

  function current(view) {
    return mounted === view && view.root.isConnected && state.token &&
      state.tab === "sessions" && state.selected === view.id && !document.hidden;
  }

  // The list keeps only a short-lived label per session. A new page replaces
  // the queue. Requests already in flight still count against the global cap.
  const cache = new Map(), page = new Map(), running = new Set();
  let generation = 0, queue = [];
  const labels = {
    pending:["多信号待查","Review signals"], error:["研判暂不可用","Unavailable"],
    advisory:["通告线索","Advisory lead"], unexplained:["复合异常","Mixed signals"],
    agent:["疑似 Agent","Possible agent"], automation:["自动化线索","Automation clue"],
    unknown:["证据不足","Inconclusive"], review:["待核对","Needs review"]
  };
  function verdict(result) {
    if (result.review === "advisory") return "advisory";
    if (result.actor === "agent") return "agent";
    if (result.review === "unexplained") return "unexplained";
    if (result.actor === "automation") return "automation";
    return result.review === "review" ? "review" : "unknown";
  }
  function paint(tag, kind) {
    if (!tag) return;
    tag.dataset.kind = kind;
    tag.textContent = t(...labels[kind]);
  }
  function replaceFeed(next) {
    generation++;
    queue = [];
    cache.clear();
    feed = next;
    for (const entry of page.values()) paint(entry.tag,"pending");
  }
  function cached({id,steps,transport}) {
    const item = cache.get(id);
    return item && item.steps === steps && item.transport === transport && item.until > Date.now() ? item.kind : "";
  }
  function remember({id,steps,transport,tag},kind) {
    cache.delete(id);
    cache.set(id,{steps,transport,kind,until:Date.now()+(kind==="error"?15000:90000)});
    if (cache.size>64) cache.delete(cache.keys().next().value);
    paint(tag,kind);
  }
  function mark(category,session) {
    const signals = new Set(session.signals || []);
    const family=agentMarkers.summary([...signals]);
    if(family){
      const marker=node("small",family,"agent-marker");
      marker.setAttribute("translate","no");
      category.append(marker);
    }
    const behavior=agentMarkers.behavior([...signals]);
    if(behavior.length)category.append(node("small",t("行为链命中","Behavior sequence"),"agent-marker"));
    if (!behavior.length && (signals.size < 2 || ![...markers,"agent_trace","scanner","planted_credential","job_matched","restore_write_attempt","job_denied"].some(key => signals.has(key)))) return;
    const tag = node("small",undefined,"triage-list");
    tag.setAttribute("translate","no");
    paint(tag,cached(session)||"pending");
    category.append(tag);
  }
  function permittedPage() {
    return state.tab==="sessions" && state.token && !document.hidden && operatorTabAllowed("sessions");
  }
  function live(task) {
    const entry=page.get(task.id);
    return generation===task.generation && entry?.row.isConnected && entry.steps===task.steps &&
      entry.transport===task.transport && permittedPage() ? entry : null;
  }
  async function update(task) {
    const {id,steps,transport,view}=task;
    running.add(id);
    try {
      const fresh = await json("/api/v1/sessions/"+encodeURIComponent(id)+"/analysis");
      const entry = live(task);
      if (!entry || fresh.session_id!==id) return;
      if (view && current(view)) {
        if (view.root.contains(document.activeElement)) return;
        view.data=fresh;
        render(view);
      } else if (state.selected!==id && fresh.assessment?.evidence_status?.recorded_steps===steps) {
        remember(entry,verdict(review(fresh,transport)));
      }
    } catch {
      const entry = live(task);
      if (!entry || (state.selected===id && (!view || !current(view)))) return;
      remember(entry,"error");
      if (view && current(view) && !view.root.querySelector(".triage-error")) {
        view.root.append(node("p",t("研判更新失败，保留上次结果。","Refresh failed. Showing the last assessment."),"triage-error"));
      }
    } finally {
      running.delete(id);
      drain();
    }
  }
  function drain() {
    while (running.size<2 && queue.length) {
      const task = queue.shift();
      if (!live(task) || running.has(task.id) || cached(task)) continue;
      if (task.view && (!current(task.view) || task.view.root.contains(document.activeElement))) continue;
      if (!task.view && state.selected===task.id) continue;
      update(task);
    }
  }
  function watch(items) {
    queue=[];
    page.clear();
    if (!permittedPage()) return;
    const rows = new Map(Array.from($("session-rows").rows,row=>[row.dataset.sessionId,row]));
    for (const {id,steps,transport} of items) {
      const row=rows.get(id);
      if (!row || page.has(id) || !Number.isSafeInteger(steps)) continue;
      const tag=row.querySelector(".triage-list");
      const entry={id,steps,transport,row,tag};
      page.set(id,entry);
      if (running.has(id) || cached(entry)) continue;
      if (state.selected===id) {
        if (!mounted || !current(mounted) || mounted.root.contains(document.activeElement)) continue;
        if (mounted.data.assessment?.evidence_status?.recorded_steps===steps) {
          remember(entry,verdict(review(mounted.data,mounted.protocol)));
        } else queue.unshift({id,steps,transport,generation,view:mounted});
      } else if (tag) queue.push({id,steps,transport,generation});
    }
    queue=queue.slice(0,4);
    drain();
  }

  function track(id, protocol) {
    if (mounted && mounted.id !== id) mounted=null;
    selection={id,protocol};
  }
  function mount(parent,id,data) {
    if (id!==data.session_id) return;
    const root=node("section",undefined,"session-triage");
    root.setAttribute("translate","no");
    mounted={id,root,data,protocol:selection?.id===id?selection.protocol:""};
    render(mounted);
    parent.append(root);
  }
  function clear() {
    selection=null;
    mounted=null;
    replaceFeed([]);
    page.clear();
  }
  if (typeof window !== "undefined") {
    window.addEventListener("sahara:language",()=>{
      if (mounted?.root.isConnected) render(mounted);
      for (const tag of document.querySelectorAll(".triage-list")) paint(tag,tag.dataset.kind);
    });
  }
  return {track,mark,mount,clear,watch,review,assess,advisories};
})();

// loadAlerts owns pagination and versioned actions. Narrow only its rendered
// page, without fetching extra records or interpreting translated labels.
const alertTriage = (() => {
  const rows = $("alert-rows"), high = $("alert-high");
  const resume = $("alert-resume"), cases = $("alert-cases");
  const manual = $("alert-manual"), records = $("alert-correlations");
  let generation = 0;
  function hideRecords() {
    generation++;
    manual.setAttribute("aria-expanded","false");
    records.hidden = true;
    records.replaceChildren();
  }
  async function loadRecords(offset = 0) {
    if (!state.token || state.tab !== "alerts" || !operatorTabAllowed("workflow")) return;
    const at = ++generation, token = state.token, t = consoleText;
    const current = () => token === state.token && at === generation && state.tab === "alerts";
    manual.setAttribute("aria-expanded","true");
    records.hidden = false;
    records.replaceChildren(node("p",t("正在核对案件记录…","Checking case reviews…")));
    try {
      const data = await json("/api/v1/alerts?view=corroborated&source_filter=all&limit=5&offset="+offset);
      if (!current()) return;
      records.replaceChildren(node("small",t("独立列出人工印证的事件序列，含白名单来源。仅显示未撤回且两端事件仍在的关联，不计入告警总数，也不能据此确认身份。",
        "Active human-correlated sequences with both events retained, including allowlisted sources. Separate from alerts. Identity is unverified.")));
      for (const item of data.items) {
        const line = node("div");
        const inspect = actionButton(t("核对案件 ","Review case ")+item.case_id.slice(0,8),async () => {
          if (!current()) return;
          await openTab("workflow",{workflowSession:item.session_id});
          if (token===state.token && state.tab==="workflow" && timeline.session===item.session_id)
            await openInvestigationCase(item.anchor_event,item.case_id);
        });
        line.append(inspect,node("span",fmtTime(item.reviewed_ms/1000)),node("code",item.anchor_event.slice(0,8)+" ↔ "+item.event_id.slice(0,8)));
        records.append(line);
      }
      if (!data.items.length) records.append(node("p",t("本页暂无有效印证记录。","No current corroboration records on this page.")));
      const tools = node("div",undefined,"triage-tools");
      if (offset) tools.append(actionButton(t("上一页","Previous"),()=>loadRecords(offset-5)));
      tools.append(actionButton(t("重新核对","Recheck"),()=>loadRecords(offset)));
      if (data.more) tools.append(actionButton(t("下一页","Next"),()=>loadRecords(offset+5)));
      records.append(tools);
    } catch (error) {
      if (current()) records.replaceChildren(node("p",error.message || t("核对失败，请重试。","Review failed. Retry."),"triage-error"));
    }
  }
  manual.onclick = () => records.hidden ? loadRecords() : hideRecords();
  new MutationObserver(() => {
    if ($("alerts-panel").hidden) hideRecords();
  }).observe($("alerts-panel"),{attributes:true,attributeFilter:["hidden"]});
  function prepare() {
    state.alertOffset = 0;
    $("alert-filter").value = "open";
    $("alert-source-filter").value = "all";
    high.setAttribute("aria-pressed","false");
  }
  function annotate(cell, item) {
    if (!item.behavior_review) return;
    const label = node("small",undefined,"alert-behavior");
    label.setAttribute("translate","no");
    label.dataset.basis = item.behavior_review;
    describe(label);
    cell.prepend(label);
  }
  function describe(label) {
    const names = {
      handoff_review_complete:["三协议交接","Three-protocol handoff"],
      behavior_plan_submit:["预览后拒写","Write denied after preview"],
      behavior_restore_plan:["恢复提交被拒","Restore denied"],
      behavior_rule_change:["规则调整与工具线索","Rule adaptation and tool trace"],
      diagnostic_with_tool_trace:["诊断回执与工具线索","Diagnostic follow-up and tool trace"]
    };
    const pair = names[label.dataset.basis];
    label.textContent = consoleText("行为待复核","Behavior review")+(Array.isArray(pair) ? " · "+consoleText(...pair) : "");
  }
  function render() {
    const t = consoleText;
    const items = Array.from(rows.rows);
    const important = items.filter(row => row.querySelector(".badge.danger"));
    const narrowed = important.length > 0 && high.getAttribute("aria-pressed") === "true";
    for (const row of items) row.hidden = narrowed && !important.includes(row);
    high.hidden = !important.length;
    high.setAttribute("aria-pressed",String(narrowed));
    high.textContent = t("仅本页高优先级","High priority on this page")+" · "+num(important.length);
    $("alert-page-count").textContent = t("本页显示 ","Showing on this page ")+num(narrowed ? important.length : items.length)+" / "+num(items.length);
    $("alert-title").textContent = t("告警研判","Alert review");
    $("alert-instructions").textContent = t("按更新时间倒序。权限风险与行为关注分开判断。先核对会话证据，再接手或关闭。",
      "Newest updates first. Permission risk is separate from behavior review. Inspect evidence before taking or closing an alert.");
    resume.textContent = t("全部待调查（含白名单）","All open alerts, including allowlisted sources");
    resume.hidden = !narrowed && !state.alertOffset && $("alert-filter").value === "open" && $("alert-source-filter").value === "all";
    cases.hidden = !operatorTabAllowed("case-queue");
    cases.textContent = t("案件队列","Case queue");
    $("alert-agents").hidden = !operatorTabAllowed("sessions");
    $("alert-agents").textContent = t("疑似 Agent 会话（含无告警）","Possible agent sessions, including those without alerts");
    manual.hidden = !operatorTabAllowed("workflow");
    manual.textContent = t("人工印证序列","Human-correlated sequences");
  }
  $("alert-agents").onclick = () => openSessionQueue("", "suspected_agent");
  high.onclick = () => {
    high.setAttribute("aria-pressed",String(high.getAttribute("aria-pressed") !== "true"));
    render();
  };
  onTask(resume, "click", async () => {
    prepare();
    try { await loadAlerts(); } catch (error) { notify(error.message,true); }
  });
  cases.onclick = () => openTab("case-queue");
  for (const id of ["alert-filter","alert-source-filter","alerts-previous","alerts-next"]) {
    const button = $(id);
    button.addEventListener(button.tagName === "SELECT" ? "change" : "click", () => high.setAttribute("aria-pressed","false"),true);
  }
  document.addEventListener("sahara:clear-workflow", () => {
    if (state.token) return;
    hideRecords();
    prepare();
    $("alert-source-filter").value = "exclude";
  });
  new MutationObserver(render).observe(rows,{childList:true});
  window.addEventListener("sahara:language",() => {
    render();
    rows.querySelectorAll(".alert-behavior").forEach(describe);
    if (!records.hidden) hideRecords();
  });
  render();
  return {prepare,annotate};
})();
