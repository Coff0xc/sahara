"use strict";

// A scene is generated once. All monitoring reads use the control clock and
// signed-in workspace, and never invoke the model or contact a sensor.
const sceneOperations = (() => {
  const t = consoleText, path = "/api/v1/scenes";
  const groups = {
    manufacturing:["制造","Manufacturing"], logistics:["物流","Logistics"],
    hospitality:["酒店","Hospitality"], support:["服务支持","Support"],
    commerce:["商贸","Commerce"], operations:["运营","Operations"]
  };
  const group = key => Object.hasOwn(groups,key) ? t(...groups[key]) : key;
  const version = value => value ? "v"+value : t("停用","Off");
  const schedule = minutes => minutes ? t("每 ","Every ")+minutes+t(" 分钟"," min") : t("手动","Manual");
  const stamp = at => at ? fmtTime(at) : "—";
  const unknown = () => t("未知","Unknown");
  const source = row => row.automatic ? t("自动生成","Scheduled") : t("手动生成","Manual");
  function bands(sample) {
    const labels = ["0","1","2–5","6–20","21–100","101+"];
    if (!Array.isArray(sample) || sample.length!==3 ||
        !sample.every(n=>Number.isInteger(n) && n>=0 && n<labels.length)) return "—";
    return sample.map(n=>labels[n]).join(" / ");
  }
  const observedBands = (entry,key) => bands(entry.observed_hour?.[key]);
  const committedBands = (entry,key) => bands(entry?.committed_hour?.[key]);
  function timing(data) {
    const limit = data.timeout_seconds ? t("超时阈值 ","Timeout ")+data.timeout_seconds+" s" : "";
    const elapsed = data.last_attempt?.elapsed_ms;
    const text = data.busy ? t("生成中","Generating")+(data.busy_since?t(" · 开始于 "," · Started ")+stamp(data.busy_since):"") :
      Number.isFinite(elapsed) && data.last_attempt?.at ? t("上次耗时 ","Last duration ")+elapsed+" ms" : "";
    return [text,limit].filter(Boolean).join(" · ");
  }
  function eventList(scene, key) {
    return scene?.events.filter(e=>e.group===key).map(e=>
      (e.kind==="surge"?t("需求 +","Demand +"):t("产能 −","Capacity −"))+e.percent+"% · "+
      e.tick+"–"+((e.tick+e.duration-1)%144)+(e.parent?" ← #"+e.parent:"")
    ).join(" / ") || "—";
  }
  function button(label, run, cls) {
    const b = node("button",label,cls);
    b.type = "button";
    b.onclick = run;
    return b;
  }
  function row(...items) {
    const r = node("div",undefined,"scene-row");
    r.append(...items);
    return r;
  }
  function table(headers, rows) {
    const wrap = node("div",undefined,"table-scroll"), el = node("table");
    wrap.tabIndex = 0;
    wrap.setAttribute("role","region");
    wrap.setAttribute("aria-label",headers.join(" · "));
    const head = el.createTHead().insertRow(), body = el.createTBody();
    for (const h of headers) head.append(node("th",h));
    for (const cells of rows) {
      const r = body.insertRow();
      cells.forEach((value,i) => {
        const cell = r.insertCell();
        cell.dataset.label = headers[i];
        cell.append(value ?? "—");
      });
    }
    wrap.append(el);
    return wrap;
  }
  function receipts(data, site, details=false) {
    if (!site) return null;
    const rows = [];
    let acknowledged = 0, total = 0;
    const nodes = new Map(site.nodes.map(n=>[n.id,n]));
    for (const c of site.plan.cards || []) {
      const services = c.services.filter(id=>site.eligible.has(id));
      if (!services.length) continue;
      const n = nodes.get(c.node), r = site.reports?.[c.node], s = r?.scene;
      const reason = n?.registration!=="active" || n.registration_version!==c.generation ? t("登记变更","Registration changed") :
        !r || r.generation!==c.generation || r.revision!==site.plan.revision ? t("等待部署回执","Awaiting rollout") :
        !(site.now-r.at>=0 && site.now-r.at<30) ? t("回执过期","Stale receipt") :
        !s || !data.distribution_revision ? t("无场景回执","No scene receipt") :
        s.revision!==data.distribution_revision || s.version!==(data.active?.version||0) ? t("版本未同步","Version mismatch") : "";
      total += services.length;
      if (!reason) acknowledged += services.length;
      if (details) rows.push([n?.label ? n.label+" · "+c.node : c.node, services.join(" · "),
        s ? "r"+s.revision+" / "+version(s.version) : "—", s?.tick, stamp(r?.at),
        node("strong",reason || t("节点已确认","Acknowledged"),reason ? "scene-warn" : "scene-ok")]);
    }
    return {rows, acknowledged, total};
  }
  function summary(data) {
    const active = data.active, attempt = data.last_attempt;
    const lines = [
      t("合成业务 · 控制端 ","Simulation · Control ")+version(active?.version)+" · "+t("分发修订 ","Distribution ")+"r"+data.distribution_revision,
      t("最近生成 ","Latest plan ")+(data.history?.length ? version(data.history[0].scene.version) : "—")+" · "+schedule(data.refresh_minutes),
      t("今日共享调用（UTC）","Shared calls today (UTC) ")+data.daily_used+" / "+data.daily_limit
    ];
    if (active) {
      lines.push(t("时间片 ","Tick ")+data.current_tick+" · "+t("完成 / 积压","Completed / Backlog"));
      for (const item of active.industries) {
        const key = item.group;
        const p = data.pulses?.[key];
        if (p) lines.push(group(key)+" "+p.completed+" / "+p.backlog+" · "+sceneImpact.policy(item));
      }
    }
    if (attempt?.at) lines.push(stamp(attempt.at)+" · "+attempt.reason);
    if (timing(data)) lines.push(timing(data));
    if (data.committed_hour) {
      lines.push(t("近一小时确认提交 · 创建 / 后续变更 / 取消","Confirmed in the last hour · Created / Changed / Canceled"));
      for (const key of Object.keys(groups)) lines.push(group(key)+" "+committedBands(data,key));
    }
    if (data.review_hour) {
      lines.push(t("近一小时复核回执分档 · 通过 / 隔离 / 已纠正","Review bands in the last hour · Passed / Held / Corrected"));
      for (const key of Object.keys(groups)) lines.push(group(key)+" "+bands(data.review_hour[key]));
    }
    lines.push(t("仅查询控制端。请在 AI 业务场景中核对实例回执。","Control data only. Check receipts in AI scenes."));
    return lines.join("\n");
  }

  function open() {
    if (!state.token || !siteAdministrator() || !operatorTabAllowed("swarm") || $("scene-operations")) return;
    const view = workspaceEntry.read();
    const dialog = node("dialog"), header = node("header"), headline = node("div");
    dialog.id = "scene-operations";
    dialog.setAttribute("aria-label",t("AI 业务场景","AI business scenes"));
    dialog.translate = false;
    const close = () => dialog.close();
    const current = () => dialog.open && view.current() && siteAdministrator() && operatorTabAllowed("swarm");
    const info = node("small"), status = node("div",undefined,"scene-note");
    const stats = node("dl"), nav = node("nav"), body = node("section");
    nav.setAttribute("aria-label",t("业务场景视图","Business scene views"));
    const refresh = button(t("刷新","Refresh"),()=>load());
    const generate = button(t("生成新预览","Generate preview"),()=>review("generate"),"primary");
    headline.append(node("h2",t("AI 业务场景","AI business scenes")),info);
    header.append(headline,row(generate,refresh,button(t("关闭","Close"),close,"text-button")));
    status.setAttribute("role","status");
    let data, site, selected, timer, reviewMode = false, writing = false, reading = false, stale = false;
    let tab = "live";
    const memory = {};
    const panels = [
      ["live",t("实时活动","Activity")],["feedback",t("生成依据","Inputs")],["impact",t("办理试算","Intake")],["compare",t("版本与启停","Versions")],
      ["instances",t("实例确认","Receipts")],["calls",t("调用与费用","Usage")]
    ];
    for (const [id,title] of panels) nav.append(button(title,()=>show(id)));
    dialog.append(header,stats,nav,status,body);
    document.body.append(dialog);
    function cleanup() {
      clearInterval(timer);
      view.signal.removeEventListener("abort",close);
      window.removeEventListener("sahara:language",close);
      dialog.remove();
    }
    dialog.onclose = cleanup;
    view.signal.addEventListener("abort",close,{once:true});
    window.addEventListener("sahara:language",close,{once:true});
    dialog.showModal();

    function notice(message, error = false) {
      status.classList.toggle("scene-warn",error);
      status.textContent = message;
    }
    function jump(destination, label) {
      return button(label,async()=>{
        close();
        if (state.tab!==destination) await openTab(destination);
        if (state.tab==="model-access" && destination==="model-access") $("model-access-jump").click();
      },"text-button");
    }
    function controls() {
      refresh.disabled = reading || writing || reviewMode;
      generate.disabled = !data?.configured || stale || writing || reviewMode || data.busy || data.daily_used>=data.daily_limit;
      for (const [i,b] of [...nav.children].entries()) {
        b.disabled = !data || writing || reviewMode;
        b.setAttribute("aria-pressed",String(panels[i][0]===tab));
      }
    }
    function show(id) {
      if (!current() || reviewMode || writing || !data) return;
      tab = id;
      render();
      body.scrollTop = 0;
    }
    function metric(title, value, detail, cls) {
      const item = node("div");
      item.append(node("dt",title),node("dd",value,cls),node("small",detail));
      stats.append(item);
    }
    function render(previous) {
      controls();
      const active = data.active, result = receipts(data,site,tab==="instances"), last = data.last_attempt;
      const failed = last?.reason && last.reason!=="accepted";
      stats.replaceChildren();
      metric(t("控制端激活","Active at control"),version(active?.version),t("分发修订 ","Distribution ")+"r"+data.distribution_revision,active?"scene-ok":"");
      metric(t("已确认实例","Instances acknowledged"),result?.total ? result.acknowledged+" / "+result.total : "—",
        !result ? t("回执读取失败","Read failed") : result.total ? t("按节点回执统计","By node receipt") : t("无已发布实例","None published"),
        result && result.acknowledged<result.total ? "scene-warn":"");
      metric(t("生成方式","Generation"),schedule(data.refresh_minutes),data.next_refresh_at ? stamp(data.next_refresh_at) :
        data.busy ? t("生成中","Generating") : t("最新版本 ","Latest ")+(data.history?.length ? version(data.history[0].scene.version) : "—"));
      metric(t("今日共享调用 · UTC","Shared calls · UTC"),data.daily_used+" / "+data.daily_limit,
        !data.configured ? t("未配置模型","No model") : failed ? t("最近调用失败","Last call failed") : t("受管模型","Managed model"),(!data.configured||failed)?"scene-warn":"");
      // Keep focused tables and scroll positions across unchanged heartbeats.
      if (previous && (tab==="live" || tab==="feedback")) {
        const signature = x => JSON.stringify([x.revision,x.configured,x.busy,x.busy_since,x.last_attempt,x.using_previous,
          x.daily_used>=x.daily_limit,tab==="live"?[x.current_tick,x.pulses,x.deployed]:[x.committed_hour,x.review_hour]]);
        if (signature(data)===signature(previous)) return;
      }
      body.replaceChildren();
      if (tab!=="calls" && (failed || !data.configured || data.using_previous || data.daily_used>=data.daily_limit)) {
        const warning = !data.configured ? t("请先配置受管模型。","Configure a managed model.") :
          data.daily_used>=data.daily_limit ? t("今日共享额度已用完。","Daily budget reached.") :
          t("最近一次生成异常 · ","Last generation issue · ")+(last?.reason||unknown());
        body.append(row(node("strong",warning+(data.using_previous?t(" · 沿用旧版"," · Previous retained"):""),"scene-warn"),
          button(t("核对调用","Inspect call"),()=>show("calls"),"text-button")));
      }
      if (data.busy) body.append(node("strong",timing(data)));
      if (tab==="live") activity(active);
      if (tab==="feedback") feedback();
      if (tab==="impact") impact();
      if (tab==="compare") compare();
      if (tab==="instances") instances(result);
      if (tab==="calls") calls(last);
    }
    function activity(active) {
      if (!active) {
        body.append(node("h3",t("尚未激活 AI 场景","No active AI scene")),
          node("p",t("保留原有快照。选择已生成版本或生成新预览，核对变更后再激活。","Existing snapshots remain. Review a saved or new preview before activation.")));
        if (data.history?.length) body.append(button(t("查看最新预览","Review latest preview"),()=>show("compare")));
        return;
      }
      const rows = active.industries.map(({group:key})=>{
        const p = data.pulses?.[key];
        const kind = p?.kind==="surge" ? t("需求上升","Surge") : p?.kind==="slowdown" ? t("产能下降","Slowdown") : p ? t("常态","Steady") : "—";
        return [group(key), data.deployed?.[key], kind, p?.demand, p?.capacity, p?.completed,
          node("strong",p?.backlog??"—",p?.backlog ? "scene-warn":""),
          p?.capacity ? Math.round(100*p.completed/p.capacity)+"%" : "—"];
      });
      body.append(row(node("h3",t("当前时间片 ","Current tick ")+data.current_tick+" · "+active.tick_seconds+t(" 秒 / 片"," s/tick")),
        node("small",t("起点 ","Start ")+stamp(active.start_unix)),
        button(t("试算当前版本","Simulate active"),()=>{selected=active.version;show("impact");},"text-button")),
        table([t("行业","Industry"),t("发布实例","Published"),t("事件","Event"),t("需求","Demand"),t("产能","Capacity"),
          t("完成","Done"),t("片末积压","Backlog"),t("产能利用率","Utilization")],rows),
        node("p",t("利用率按本片完成量与产能计算。积压可跨片消化，数据按模拟时钟推进。","Utilization is completed work divided by capacity. Backlog can carry over between simulated ticks.")));
      events(active, data.history?.find(h=>h.scene.version===active.version),true);
    }
    function events(scene, record, live) {
      const list = scene.events.map((e,i)=>{
        const parent = e.parent || record?.parents?.[i];
        const running = live && (data.current_tick-e.tick+144)%144<e.duration;
        return ["#"+(i+1),group(e.group),e.kind==="surge"?t("需求 +","Demand +")+e.percent+"%":t("产能 −","Capacity −")+e.percent+"%",
          node("span",e.tick+" – "+((e.tick+e.duration-1)%144)+(running?t(" · 当前"," · Now"):""),running?"scene-ok":""),
          parent ? "#"+parent+" → #"+(i+1) : t("起因","Origin")];
      });
      body.append(node("h3",t("事件因果 · 144 片循环","Events · 144-tick cycle")),
        table(["#",t("行业","Industry"),t("变化","Effect"),t("时间片","Ticks"),t("前序事件","Cause")],list));
    }
    function versionPicker(history, destination) {
      const picker = node("select");
      picker.setAttribute("aria-label",t("选择场景版本","Scene version"));
      for (const h of history) picker.add(new Option(version(h.scene.version)+" · "+stamp(h.generated_at)+
        (h.scene.version===data.active?.version?t(" · 已激活"," · Active"):t(" · 未激活"," · Inactive")),h.scene.version));
      picker.value = String(selected);
      picker.onchange = ()=>{
        selected = Number(picker.value);
        show(destination);
        body.querySelector("select").focus();
      };
      return picker;
    }
    function impact() {
      const history = [...(data.history||[])];
      // A long-running active plan may already have left the preview history.
      if (data.active && !history.some(h=>h.scene.version===data.active.version))
        history.push({scene:data.active,activeOnly:true});
      const entry = history.find(h=>h.scene.version===selected) || history[0];
      if (!entry) {
        body.append(node("p",t("请先生成预览，再试算受控进件。","Generate a preview to simulate intake.")));
        return;
      }
      selected = entry.scene.version;
      body.append(row(node("h3",t("进件试算 · 只读","Intake simulation · Read only")),versionPicker(history,"impact"),
        entry.activeOnly?button(t("核对回执","Check receipts"),()=>show("instances"),"text-button"):
          button(t("核对启停","Review activation"),()=>show("compare"),"text-button")));
      sceneImpact.panel({body,data:{...data,history},site,entry,group,table,version,memory,current});
    }
    function feedback() {
      const history = data.history || [];
      const entry = history.find(h=>h.scene.version===selected) || history[0];
      const heading = row(node("h3",t("业务反馈 · 近一小时","Business feedback · Last hour")));
      if (entry) {
        selected = entry.scene.version;
        heading.append(versionPicker(history,"feedback"));
      }
      const columns = [t("行业","Industry"),t("当前确认提交","Confirmed now")];
      if (entry) columns.push(t("生成时确认提交","Confirmed at generation"),t("生成时预检","Preflights at generation"));
      const rows = Object.keys(groups).map(key=>{
        const values = [group(key),committedBands(data,key)];
        if (entry) values.push(committedBands(entry,key),observedBands(entry,key));
        return values;
      });
      body.append(heading,
        node("p",t("提交按创建 / 后续变更 / 取消分档，只计已核对的节点回执，排除读取和重放。预检按读取 / 变更 / 拒绝分档，读取含轮询。",
          "Commit bands show creates / updates / cancellations from matched node receipts, excluding reads and replays. Preflights show reads / changes / rejections and include polling.")),
        table(columns,rows),
        node("p",t("每列取对应时点之前一小时。— 表示没有可用观测，心跳可能尚未送达。","Each window covers the preceding hour. — means unavailable. The heartbeat may still be pending.")));
      if (!entry) return;
      sceneImpact.evidence({body,data,entry,group,table,bands});
      const next = entry.scene, base = entry.based_on_version;
      const old = history.find(h=>h.scene.version===base)?.scene || (data.active?.version===base?data.active:null);
      body.append(row(node("h3",t("参考计划与生成结果","Reference and result")+" · "+(base?version(base):"—")+" → "+version(selected)),
        button(t("核对启停","Review activation"),()=>show("compare"),"text-button")));
      if (!old) {
        body.append(node("p",base?t("参考版本已不在可读记录中，无法计算差异。","Reference outside retained history. Changes unavailable."):
          t("生成时没有启用参考计划。","No active plan at generation.")));
        return;
      }
      const delta = n => n>0?"+"+n:String(n);
      body.append(node("p",t("每片秒数 ","Seconds per tick ")+old.tick_seconds+" → "+next.tick_seconds+
        t(" · 差值按生成结果减参考值计算。"," · Change equals result minus reference.")),
        table([t("行业","Industry"),t("需求变化","Demand Δ"),t("产能变化","Capacity Δ"),t("原事件","Previous events"),t("新事件","New events")],
          next.industries.map(item=>{
            const before = old.industries.find(a=>a.group===item.group);
            return [group(item.group),before?delta(item.demand-before.demand):"—",before?delta(item.capacity-before.capacity):"—",
              eventList(old,item.group),eventList(next,item.group)];
          })));
    }
    function compare() {
      const active = data.active;
      const history = data.history || [];
      if (!history.length) {
        body.append(node("p",t("暂无可选版本。请先生成预览。","Generate a preview to see saved versions.")));
        return;
      }
      const entry = history.find(h=>h.scene.version===selected) || history[0], next = entry.scene;
      selected = next.version;
      body.append(row(node("h3",t("对比版本","Compare versions")),button(t("查看生成依据","Review inputs"),()=>show("feedback"),"text-button"),
        button(t("试算进件变化","Compare intake"),()=>show("impact")),versionPicker(history,"compare")),
        node("p",[entry.model,source(entry),t("参考版本 ","Based on ")+(entry.based_on_version?version(entry.based_on_version):"—"),
          t("种子 ","Seed ")+next.seed,t("起点 ","Start ")+stamp(next.start_unix),t("调用 ","Call ")+entry.call_id].join(" · ")));
      const before = active ? version(active.version) : t("原快照","Snapshot");
      const load = item => item ? item.demand+" / "+item.capacity : "—";
      body.append(table([t("行业","Industry"),t("发布实例","Published"),before+t(" · 需求 / 产能"," · Demand / cap."),
        version(next.version)+t(" · 需求 / 产能"," · Demand / cap."),t("基础负载","Base load"),t("偏好与抽检比例","Lane / sample rate"),
        t("读取 / 变更 / 拒绝","Reads / Changes / Rejected")],
        next.industries.map(item=>{
          const old = active?.industries.find(a=>a.group===item.group);
          return [group(item.group),data.deployed?.[item.group],load(old),load(item),
            node("strong",Math.round(item.demand*100/item.capacity)+"%",item.demand>item.capacity?"scene-warn":""),
            [sceneImpact.policy(old),sceneImpact.policy(item)].join(" → "),observedBands(entry,item.group)];
        })));
      body.append(node("p",t("末列为生成前一小时的预检频次档位。读取含轮询，变更只计预检通过，最终提交请查业务历史。— 表示缺少观测。",
        "Last column shows preflight bands for the hour before generation. Reads include polling. Check business history for committed changes. — indicates missing observations.")));
      body.append(node("p",t("时间片（秒） ","Seconds per tick ")+(active?.tick_seconds??"—")+" → "+next.tick_seconds+
        t(" · 事件数 "," · Events ")+(active?.events.length??"—")+" → "+next.events.length+
        t(" · 基础负载超过 100% 时，正常需求已高于产能。"," · Above 100% means base demand exceeds capacity.")));
      events(next,entry,false);
      const minutes = node("input");
      minutes.type = "number";
      minutes.min = 0;
      minutes.max = 1440;
      minutes.required = true;
      minutes.value = data.refresh_minutes;
      const label = node("label",t("自动更新间隔（分钟） ","Auto-update interval (minutes) "));
      label.append(minutes);
      const apply = button(next.version===active?.version?t("核对调度","Review schedule"):t("核对激活 ","Review activation ")+version(next.version),()=>{
        minutes.setCustomValidity(minutes.valueAsNumber>0 && minutes.valueAsNumber<60 ? t("填 0 或 60 至 1440。","Enter 0 or 60–1440.") : "");
        if (minutes.reportValidity()) review("apply",next.version,minutes.valueAsNumber);
      },"primary");
      const update = ()=>{
        apply.disabled = stale || data.busy || (minutes.valueAsNumber>0 && !data.configured) ||
          (next.version===active?.version && minutes.valueAsNumber===data.refresh_minutes);
      };
      minutes.oninput = update;
      update();
      const actions = row(label,apply);
      if (active) {
        const stop = button(t("停用当前版本","Deactivate current"),()=>review("stop",0,0));
        stop.disabled = stale;
        actions.append(stop);
      }
      body.append(node("p",t("填 0 保持手动。60 至 1440 分钟会定期调用模型并自动激活通过校验的版本，失败沿用旧版。","0 keeps manual control. Every 60–1440 minutes the model can generate and activate validated versions. Failures retain the previous version.")),actions);
    }
    function instances(result) {
      body.append(row(node("h3",t("已发布的 HTTP 实例","Published HTTP instances")),
        jump("nodes",t("核查节点心跳","Check node health"))),
        node("p",t("按登记代次、部署修订、分发修订和场景版本匹配 30 秒内的节点回执。确认仅代表节点应用配置，不能证明每个实例发生过访问。",
          "Receipts under 30 seconds must match registration, rollout, distribution and scene. A node receipt confirms configuration, not traffic on each instance.")));
      if (result?.rows.length) body.append(table([t("节点","Node"),t("实例","Instances"),t("修订 / 版本","Revision / version"),
        t("时间片","Tick"),t("回执时间","Received"),t("状态","Status")],result.rows));
      else body.append(node("p",result?t("无已发布实例。","No published instances."):t("未取得部署数据，请刷新。","Rollout data unavailable. Refresh to retry.")));
      if (state.tab!=="swarm") body.append(jump("swarm",t("打开蜜罐群","Open swarm")));
    }
    function calls(last) {
      body.append(row(node("h3",t("最近生成尝试","Latest attempt")),jump("model-access",t("查看模型接入与审计","Setup and audit"))));
      if (!data.busy && timing(data)) body.append(node("strong",timing(data)));
      if (last?.at) {
        const count = last.usage_state==="invalid" ? undefined : last.usage?.total_tokens;
        body.append(node("p",[stamp(last.at),source(last),last.model,last.call_id].filter(Boolean).join(" · ")),
          table([t("结果","Outcome"),t("额度预留","Reserved"),t("用量状态","Usage"),"Token",t("费用","Cost")],
            [[last.reason||unknown(),last.reserved?t("已预留","Yes"):t("未预留","No"),last.usage_state||unknown(),count??unknown(),last.price??unknown()]]));
      } else body.append(node("p",t("还没有生成记录。","No attempts recorded.")));
      if (last?.reason && last.reason!=="accepted") {
        const advice = {
          timeout:t("调用超时。先核对调用审计及额度预留，再决定是否重新生成。","Timed out. Verify the receipt and reservation before generating again."),
          invalid_response:t("输出校验未通过。请核对模型的结构化输出能力。","Validation failed. Check structured output support."),
          model_unconfigured:t("请先配置受管模型。","Configure a managed model first."),
          budget_exceeded:t("共享额度已用尽，请等待 UTC 日额度重置。","Shared quota exhausted. Wait for the UTC daily reset."),
          provider_rejected:t("模型服务拒绝请求，请核对接入配置和调用审计。","The provider rejected the request. Check setup and audit.")
        };
        body.append(node("p",Object.hasOwn(advice,last.reason)?advice[last.reason]:t("请核对模型接入及最近一次调用。","Check setup and the latest call."),"scene-warn"));
        const recovery = row();
        if (data.active) recovery.append(button(t("核对当前运行版本","Check active version"),()=>{selected=data.active.version;show("compare");}));
        if (!generate.disabled) recovery.append(button(t("重新生成预览","Generate another preview"),()=>review("generate")));
        body.append(recovery);
      }
      if (data.history?.length) {
        body.append(node("h3",t("已校验的版本","Validated versions")),table([t("版本","Version"),t("生成时间","Generated"),
          t("来源","Source"),t("模型","Model"),t("调用标识","Call ID")],data.history.map(h=>[
            button(version(h.scene.version),()=>{selected=h.scene.version;show("compare");},"text-button"),
            stamp(h.generated_at),source(h),h.model,h.call_id])));
      }
    }
    function review(action, target, minutes) {
      if (!current() || writing || reviewMode || stale) return;
      reviewMode = true;
      controls();
      const isNew = action==="generate", result = receipts(data,site);
      const title = isNew ? t("生成未激活预览","Generate inactive preview") :
        action==="stop" ? t("停用场景并停止自动更新","Deactivate and disable updates") : t("确认版本和调度","Confirm version and schedule");
      const copy = isNew ? t("将发起一次新的受管调用并占用共享额度。参考发布数量、上期模拟负载和近一小时的预检与确认提交频次档位。仅生成预览，保持当前分发版本和调度。","Starts a new budgeted call using deployment, simulation, preflight and confirmed commit bands. Distribution and scheduling remain unchanged.") :
        version(data.active?.version)+" → "+version(target)+" · "+schedule(data.refresh_minutes)+" → "+schedule(minutes)+
        t(" · 当前发布实例 "," · Currently published ")+(result?.total??unknown())+"。 "+
        (target===0?t("节点同步后恢复原快照。","Nodes return to snapshots after sync."):
          minutes?t("后续生成将自动激活并消耗共享额度。","Future updates auto-activate and consume shared quota."):
          t("控制端激活后仍需核对节点回执。","Verify node receipts after activation."));
      const cancel = button(t("取消","Cancel"),()=>{reviewMode=false;render();nav.children[panels.findIndex(([id])=>id===tab)].focus();});
      const submit = button(isNew?t("确认生成","Generate"):t("确认变更","Confirm change"),()=>save(action,target,minutes),"primary");
      body.replaceChildren(node("h3",title),node("p",copy),row(cancel,submit));
      body.scrollTop = 0;
      cancel.focus();
    }
    function failure(error) {
      const hints = {
        403:t("当前身份或站点策略未授权此操作。","This account or site policy does not permit this operation."),
        409:t("修订有变化或请求已受理，请核对最新版本。","Revision changed or request already handled. Check versions."),
        429:t("额度不足或正在生成，请检查调用状态。","Check the quota or a running generation."),
        502:t("模型调用或输出校验失败，请检查调用记录。","Model or validation failed. Inspect the call."),
        503:t("请核对模型配置和服务状态。","Check model setup and availability."),
        504:t("模型调用超时，请核对最近尝试和预算预留。","Model timed out. Check the latest attempt and reservation.")
      };
      return hints[error.status] || t("未能确认结果，请刷新核对后再操作。","Result unconfirmed. Refresh before another change.");
    }
    async function readSite() {
      try {
        const cached = site;
        const swarm = await json("/api/v1/swarm"+(cached?"?light=1":""));
        swarm.catalog ??= cached?.catalog;
        swarm.business_profiles ??= cached?.business_profiles;
        swarm.eligible = cached?.eligible || new Set(swarm.catalog.filter(s=>s.group!=="fulfillment").map(s=>s.id));
        return swarm;
      } catch { return null; }
    }
    function update(next, swarm, previous) {
      data = next;
      site = swarm;
      stale = false;
      info.textContent = t("隔离仿真 · 合成数据 · 读取于 ","Isolated simulation · Synthetic · Read ")+new Date().toLocaleTimeString(document.documentElement.lang);
      render(previous);
    }
    async function save(action, target, minutes) {
      if (!current() || !reviewMode || writing) return;
      writing = true;
      const isNew = action==="generate", revision = data.revision;
      notice(isNew?t("正在生成预览，关闭面板不会撤销请求。","Generating. Closing does not cancel the request."):t("正在提交…","Saving…"));
      body.replaceChildren();
      let progress;
      if (isNew) {
        const started = performance.now();
        const clock = node("p");
        body.append(clock);
        const tick = ()=>{
          if (!current()) return clearInterval(progress);
          clock.textContent = t("本次请求已等待 ","Request elapsed ")+Math.floor((performance.now()-started)/1000)+" s"+
            (data.timeout_seconds?t(" · 模型超时阈值 "," · Model timeout ")+data.timeout_seconds+" s":"");
        };
        tick();
        progress = setInterval(tick,1000);
      }
      controls();
      try {
        const payload = isNew ? {revision,request_id:crypto.randomUUID()} : {revision,version:target,refresh_minutes:minutes};
        const next = await json(path+(isNew?"/generate":""),{method:isNew?"POST":"PUT",body:JSON.stringify(payload),redirect:"error"});
        if (!current()) return;
        const swarm = await readSite();
        if (!current()) return;
        tab = isNew?"compare":"instances";
        selected = isNew?next.history[0].scene.version:target;
        if (!isNew && target && target!==data.active?.version) {
          memory.version = target;
          memory.base = data.active?.version||0;
        }
        reviewMode = writing = false;
        update(next,swarm);
        notice(isNew?t("预览已生成，尚未激活。","Preview generated. Inactive."):t("控制端已更新，请核对实例确认。","Control updated. Check receipts."));
      } catch (error) {
        if (!current()) return;
        reviewMode = writing = false;
        tab = "calls";
        stale = true;
        render();
        await load(failure(error));
      } finally { clearInterval(progress); }
    }
    async function load(problem = "") {
      if (!current() || reading || writing || reviewMode) return;
      reading = true;
      controls();
      if (!data) notice(t("读取场景和实例…","Reading scenes and instances…"));
      const previous = data;
      try {
        const [next,swarm] = await Promise.all([json(path),readSite()]);
        if (!current() || reviewMode || writing || previous!==data) return;
        update(next,swarm,stale?null:previous);
        notice(problem,!!problem);
      } catch (error) {
        if (!current() || reviewMode || writing || previous!==data) return;
        stale = true;
        if (error.status===403) {
          data = site = null;
          stats.replaceChildren();
          body.replaceChildren();
          info.textContent = "";
          clearInterval(timer);
        }
        if (data) {site=null;render();}
        notice((problem || failure(error))+t(" 数据待核实，暂不可提交。"," Data unverified. Changes disabled."),true);
      } finally {
        reading = false;
        if (current()) controls();
      }
    }
    load();
    timer = setInterval(()=>{
      if (current() && !document.hidden && (tab==="live" || tab==="instances" || tab==="feedback" || data?.busy) &&
          !body.contains(document.activeElement) && tab!=="compare" && tab!=="impact") load();
    },12000);
  }
  return {open,summary};
})();
