"use strict";

// The server generates the entire proposal. A click authorizes exactly the
// revision and digest on screen. Canvas changes use the existing review flow.
window.renderSwarmPublish = (() => {
  const t = consoleText, path = "/api/v1/swarm";
  const industries = {
    manufacturing:["制造","Manufacturing"], logistics:["物流","Logistics"],
    hospitality:["酒店","Hospitality"], support:["服务支持","Support"],
    commerce:["商贸","Commerce"], operations:["运营","Operations"]
  };
  const layers = {edge:["接入","Edge"],office:["办公","Office"],core:["核心业务","Core"],data:["数据","Data"]};
  const reasons = {
    no_nodes:["请登记本站 HTTP 节点，等待监听就绪和策略匹配。","Register a site HTTP node and wait for listener readiness and a matching policy."],
    no_capacity:["没有可用的空闲节点。请检查心跳、策略和服务容量。","No free nodes available. Check heartbeats, policies and service limits."],
    insufficient_capacity:["空闲容量不足以覆盖四层服务。请核对节点容量。","Free capacity cannot cover all four layers. Check node limits."],
    already_assigned:["节点已有分配，原配置保持不变。","Nodes already assigned. Existing configuration retained."],
    trial_active:["请先完成或回退当前试用。","Complete or roll back the active canary first."],
    approval_required:["本站要求审批，请前往区域治理完成分批发布。","Approval required. Use staged delivery in regional governance."],
    preflight_failed:["预检未通过。请检查节点登记、心跳和业务绑定。","Preflight failed. Check registration, heartbeats and workflow bindings."]
  };
  const digest = value => typeof value === "string" && /^[0-9a-f]{64}$/.test(value);
  const industry = key => Object.hasOwn(industries,key) ? t(...industries[key]) : t("企业","Enterprise");
  let view;

  function button(label,run,cls) {
    const el = node("button",label,cls);
    el.type = "button";
    el.onclick = run;
    return el;
  }

  function setup() {
    const details = node("details"), command = "sahara setup-auto --start-publish";
    const copy = button(t("复制命令","Copy command"), async () => {
      try {
        await navigator.clipboard.writeText(command);
        copy.textContent = t("已复制","Copied");
      } catch {
        copy.textContent = t("请手动复制","Copy manually");
      }
    });
    details.append(node("summary",t("另建独立站点","Create a separate site")),
      node("p",t("在程序目录外的本机私有工作目录运行。独立新站仅在本机回环地址启动，等待节点心跳后发布，不修改本站。按 Ctrl+C 停止。去掉 --start-publish 仅写入离线草案。",
        "Run in a private local folder outside the application directory. The new site starts on loopback and publishes after a heartbeat. This site stays unchanged. Press Ctrl+C to stop. Omit --start-publish to create an offline draft only.")),
      node("code",command)," ",copy);
    return details;
  }

  function topology(plan,title,site) {
    const details = node("details"), grid = node("div",undefined,"sap-grid");
    details.append(node("summary",title));
    details.ontoggle = () => {
      if (!details.open || grid.parentNode) return;
      fillTopology(details,grid,plan,site);
    };
    return details;
  }

  function fillTopology(details,grid,plan,site) {
    const catalog = new Map(site.catalog.map(s=>[s.id,t(s.zh,s.en)]));
    const entries = plan.layers || [];
    const names = new Map(entries.map(x=>[x.node+"/"+x.service,x.node+" / "+(catalog.get(x.service)||x.service)]));
    for (const [key,label] of Object.entries(layers)) {
      const items = entries.filter(x=>x.layer===key);
      const group = node("div");
      group.append(node("strong",t(...label)+" · "+items.length));
      for (const item of items) group.append(node("span",names.get(item.node+"/"+item.service)));
      grid.append(group);
    }
    details.append(grid);
    if (plan.links?.length) {
      const links = node("div",undefined,"sap-links");
      for (const link of plan.links) {
        if (names.has(link.from) && names.has(link.to))
          links.append(node("span",names.get(link.from)+" → "+names.get(link.to)));
      }
      details.append(node("small",t("计划中的逻辑关联，不代表实际访问。","Planned relationships only. No traffic is implied.")),links);
    }
  }

  function block({data,dirty,busy}) {
    if (dirty) return t("画布有未发布的修改。请先处理草稿，或重新载入已发布版本。","Resolve canvas edits or restore the published plan first.");
    if (busy) return t("请先完成当前发布或分批扩容。","Finish the current release or batch expansion first.");
    return data.trial ? t(...reasons.trial_active) : "";
  }

  function draw(v) {
    const {root,ctx,preview:p,result} = v, site = ctx.data;
    const lock = block(ctx), version = site.plan.revision;
    const row = node("div",undefined,"sap-row"), info = node("div",undefined,"sap-info");
    const actions = node("div",undefined,"sap-actions"), extra = node("div",undefined,"sap-extra");
    const title = node("h2",t("企业仿真","Enterprise simulation"));
    const status = node("p");
    status.setAttribute("role","status");
    info.append(title,status);
    row.append(info,actions);
    if (result) {
      const text = result.rollback ? t("已提交回退","Rollback submitted") : t("已发布","Published");
      const outcome = node("strong",text+" v"+result.revision+(result.replayed?t(" · 已确认原提交"," · Original submission confirmed"):""),"sap-result");
      if (!result.rollback) outcome.append(t(" · 新增 "," · Added ")+result.added+t(" 个节点 / "," nodes / ")+result.services+t(" 个实例"," instances"));
      if (version===result.revision) outcome.append(t(" · 节点应用情况见下方回执"," · See node acknowledgements below"));
      else if (version<result.revision) outcome.append(t(" · 等待同步"," · Awaiting sync"));
      info.prepend(outcome);
    }
    if (v.writing) status.textContent = t("正在提交，请等待控制端确认…","Submitting. Waiting for confirmation…");
    else if (v.reading) status.textContent = t("正在核对本站节点与容量…","Checking site nodes and capacity…");
    else if (v.error) {
      status.textContent = v.error;
      status.className = "sap-error";
    } else if (p?.ok) {
      title.append(" · "+industry(p.industry));
      status.textContent = "v"+version+t(" 预检通过 · 新增 "," checked · Add ")+p.added+t(" 个节点 / "," nodes / ")+p.added_services+
        t(" 个服务实例，保留已有分配。"," service instances. Keep existing assignments.");
      extra.append(topology(p,t("查看发布计划","Review plan"),site));
      const publish = button(t("一键生成并发布","Generate & publish"),()=>submit(v,p,false),"primary");
      const tune = button(t("在画布微调","Adjust on canvas"),()=>{
        if (view!==v || p!==v.preview || block(v.ctx) || v.writing) return;
        if (!swarmConsole.stage({revision:p.revision,cards:p.cards}))
          status.textContent = t("同步中，请稍后重试微调。","Sync in progress. Try editing again shortly.");
      });
      publish.disabled = tune.disabled = !!lock;
      actions.append(publish,tune);
    } else if (p) {
      status.textContent = "v"+version+" · "+t(...(Object.hasOwn(reasons,p.reason)?reasons[p.reason]:reasons.preflight_failed));
      if (p.reason==="approval_required") actions.append(button(t("区域治理","Regional governance"),()=>openTab("enterprise")));
      if (["no_nodes","no_capacity","insufficient_capacity","preflight_failed"].includes(p.reason))
        actions.append(button(t("管理节点","Manage nodes"),()=>openTab("nodes"),"primary"));
    }
    if (!site.nodes.some(n=>n.registration==="active")) extra.append(setup());
    if (p?.current?.layers?.length) extra.append(topology(p.current,t("已发布分层","Published layers")+" · "+industry(p.current.industry)+" v"+version,site));
    if (lock && p?.reason!=="trial_active") info.append(node("small",lock));
    if (p?.rollback_available && digest(p.rollback_sha256) && p.reason!=="approval_required" && !lock && !v.writing) {
      if (v.confirm) {
        info.append(node("p",t("将撤销本次新增分配，并发布回退版本。","Withdraw the additions and publish a rollback revision.")));
        actions.replaceChildren(button(t("确认回退","Confirm rollback"),()=>submit(v,p,true),"primary"),
          button(t("取消","Cancel"),()=>{v.confirm=false;draw(v);}));
      } else actions.append(button(t("回退本次发布","Roll back release"),()=>{v.confirm=true;draw(v);}));
    }
    if (!v.writing && !v.reading && !v.confirm) actions.append(button(t("重新预检","Recheck"),()=>check(v),"text-button"));
    root.replaceChildren(row,extra);
  }

  async function check(v) {
    if (view!==v || v.writing) return;
    const seq = ++v.seq;
    v.preview = null;
    v.reading = true;
    v.confirm = false;
    v.error = "";
    draw(v);
    try {
      const p = await json(path+"?view=auto");
      if (view!==v || seq!==v.seq) return;
      if (p.revision!==v.ctx.data.plan.revision || typeof p.ok!=="boolean" ||
          (p.ok && (!digest(p.plan_sha256) || !Array.isArray(p.cards) || !p.cards.length || !Array.isArray(p.layers) || !p.layers.length || !(p.added>0 && p.added_services>0))))
        throw new Error();
      v.preview = p;
    } catch {
      if (view!==v || seq!==v.seq) return;
      v.error = t("未取得当前版本的预检结果，请同步后重新预检。","Preflight unavailable for this revision. Sync and recheck.");
    } finally {
      if (view===v && seq===v.seq) { v.reading=false; draw(v); }
    }
  }

  async function submit(v,p,rollback) {
    if (view!==v || v.preview!==p || v.writing || block(v.ctx) || v.ctx.data.plan.revision!==p.revision) return;
    if (rollback ? !v.confirm || !p.rollback_available : !p.ok) return;
    const plan_sha256 = rollback ? p.rollback_sha256 : p.plan_sha256;
    if (!digest(plan_sha256)) return;
    v.writing = true;
    v.confirm = false;
    v.preview = v.result = null;
    draw(v);
    try {
      const reply = await json(path,{method:"PUT",body:JSON.stringify({
        action:rollback?"auto_rollback":"auto",expected:p.revision,confirm:true,plan_sha256
      })});
      if (view!==v) return;
      if (reply.ok!==true || reply.revision!==p.revision+1 || reply.plan_sha256!==plan_sha256) throw new Error();
      v.result = {revision:reply.revision,replayed:reply.replayed,rollback,added:reply.added??p.added,services:reply.added_services??p.added_services};
    } catch (e) {
      if (view!==v) return;
      v.error = e.status===409 ? t("方案或修订已变化，请重新预检。","Plan or revision changed. Recheck before publishing.") :
        e.status===403 ? t("本站未授权本次发布。请检查权限与审批要求。","Release denied. Check permissions and approvals.") :
        t("提交结果未确认。请先核对当前版本，再重新预检。","Submission unconfirmed. Verify the current revision before rechecking.");
    }
    if (view!==v) return;
    await swarmConsole.reload(true);
    if (view!==v) return;
    v.writing = false;
    if (v.result) check(v);
    else draw(v);
  }

  // Reuse the canvas refresh. Changes to readiness invalidate a proposal,
  // but ordinary heartbeats must not close the operator's open details.
  return ctx => {
    if (!ctx) { view=null; return; }
    const root = $("sw-auto-publish");
    if (!root) return;
    const {data} = ctx;
    const key = JSON.stringify([data.plan.revision,!!data.trial,data.service_limits,data.nodes.map(n=>{
      const h = n.services.find(s=>s.name==="http");
      return [n.id,n.registration,n.registration_version,n.desired_policy.mode,h?.state,h?.policy_status];
    })]);
    if (!view || view.ctx.epoch!==ctx.epoch) view = {seq:0,ctx};
    const v = view, changed = v.key!==key;
    if (v.result && data.plan.revision>v.result.revision) v.result = null;
    const redraw = v.root!==root || block(v.ctx)!==block(ctx);
    Object.assign(v,{root,ctx,key});
    if (changed && !v.writing) check(v);
    else if (redraw) { v.confirm=false; draw(v); }
  };
})();
