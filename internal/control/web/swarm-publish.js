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
    chain_unavailable:["该行业的关联流程尚未就绪，请切换行业或检查目录。","Linked workflows unavailable. Choose another industry or check the catalog."],
    chain_capacity:["业务链需要同一节点或已确认同域的节点。请核对分配、单机容量和共享回执。","Check placements, capacity and ledger receipts. The chain needs a single node or confirmed peers."],
    no_nodes:["请登记本站 HTTP 节点，等待监听就绪和策略匹配。","Register a site HTTP node and wait for listener readiness and a matching policy."],
    no_capacity:["没有可用的空闲节点。请检查心跳、策略和服务容量。","No free nodes available. Check heartbeats, policies and service limits."],
    insufficient_capacity:["本次容量不足，请核对新增上限与节点槽位。","Check the new instance limit and available node slots."],
    already_assigned:["节点已有分配，原配置保持不变。","Nodes already assigned. Existing configuration retained."],
    trial_active:["请先完成或回退当前试用。","Complete or roll back the active canary first."],
    approval_required:["本站要求审批，请前往区域治理完成分批发布。","Approval required. Use staged delivery in regional governance."],
    preflight_failed:["预检未通过。请检查节点登记、心跳和业务绑定。","Preflight failed. Check registration, heartbeats and workflow bindings."]
  };
  const targetStates = {
    available:["可用","Available"],assigned:["已有分配","Assigned"],revoked:["登记撤销","Revoked"],
    paused:["策略暂停","Paused"],no_heartbeat:["尚无心跳","No heartbeat"],stale:["心跳过期","Stale heartbeat"],
    policy_mismatch:["策略未同步","Policy mismatch"],not_ready:["未就绪","Not ready"],
    disabled:["服务禁用","Disabled"],site_limit:["站点上限","Site limit"],generation_mismatch:["代次不符","Generation mismatch"],
    receipt_missing:["缺少本版成功回执","Missing acknowledgement"]
  };
  const linkKinds = {
    business_handoff:["业务衔接","Business handoff"],shipment_handoff:["出库转托运","Shipment handoff"],
    workspace_view:["同一工作区视图","Workspace view"],remote_access:["入口依赖","Entry dependency"],
    runbook:["操作手册","Runbook"],business_metrics:["业务指标","Business metrics"],
    sign_in:["接入依赖","Access dependency"],access_review:["授权复核","Access review"],
    file_access:["文件访问","File access"],knowledge_index:["知识索引","Knowledge index"],
    file_backup:["文件备份","File backup"],dashboard:["仪表盘","Dashboard"],service_alert:["服务告警","Service alerts"],
    sales_total:["销售汇总","Sales totals"],available_stock:["可分配库存","Available stock"],
    appointment:["预约","Appointment"],replication:["副本","Replication"],compression:["压缩","Compression"]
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
      const ids = new Map(entries.map(x=>[x.node+"/"+x.service,x.service]));
      for (const link of plan.links) {
        if (!names.has(link.from) || !names.has(link.to)) continue;
        const handoff = ["business_handoff","shipment_handoff"].includes(link.kind);
        const label = Object.hasOwn(linkKinds,link.kind) ? t(...linkKinds[link.kind]) : t("计划依赖","Plan dependency");
        const line = node("div",undefined,handoff?"sap-handoff":"");
        line.append(node("b",label),node("span",names.get(link.from)+" → "+names.get(link.to)));
        if (handoff) {
          const route = site.business_routes?.find(r=>r.from===ids.get(link.from) && r.to===ids.get(link.to));
          line.append(node("small",route?.label || t("在同一工作区满足业务条件后衔接。","Continues within the same workspace once conditions are met.")));
        }
        links.append(line);
      }
      details.append(node("small",t("计划依赖只描述分层关系。业务衔接需要同一账本和工作区，图中不包含实际访问或提交记录。","Dependencies describe the plan. Handoffs require the same ledger and workspace. No traffic or commits are shown.")),links);
    }
  }

  function selection(v, plan) {
    const fields = node("div",undefined,"sap-options");
    const choices = v.templates || [];
    const busy = !!(v.writing || v.confirm);
    function choose(label,id,options,key) {
      const field = node("label",label), select = node("select");
      select.id = id;
      for (const [value,name] of options) select.add(new Option(name,value));
      select.value = v.options[key] ?? "";
      select.disabled = busy;
      select.onchange = ()=>{
        if (view!==v || v.writing || v.confirm) return;
        if (!select.value) delete v.options[key];
        else v.options[key] = key==="industry" ? select.value : Number(select.value);
        check(v,id);
      };
      field.append(select);
      fields.append(field);
    }
    choose(t("业务行业","Industry"),"sap-industry",[
      ["",t("自动选择","Automatic")],
      ...choices.filter(x=>Object.hasOwn(industries,x.industry)).map(x=>[x.industry,industry(x.industry)+
        (x.available===false?t(" · 未就绪"," · Unavailable"):"")])
    ],"industry");
    choose(t("新增实例上限","New instance limit"),"sap-limit",[
      ["",t("按可用容量","Fit capacity")],...Array.from({length:64},(_,i)=>[i+1,i+1])
    ],"service_limit");
    const tune = button(t("自动微调","Auto-fit"),()=>{
      if (view!==v || v.writing || v.confirm || v.reading) return;
      const preferred = v.options.industry || plan?.suggested_industry;
      v.options = choices.some(x=>x.industry===preferred && x.available!==false) ? {industry:preferred} : {};
      check(v,"sap-fit");
    });
    tune.id = "sap-fit";
    tune.disabled = busy || v.reading;
    fields.append(tune);
    const cap = plan?.capacity;
    const hint = node("small",t("微调会解除手动上限，按所选或推荐行业重新预检。","Auto-fit removes the limit and rechecks the selected or recommended industry."));
    if (plan?.suggested_industry) hint.prepend(t("推荐 ","Suggested ")+industry(plan.suggested_industry)+" · ");
    fields.append(hint);
    if (cap) {
      const status = node("div",undefined,"sap-capacity");
      for (const [label,n] of [[t("可用","Available"),cap.available],[t("本次可用","Effective"),cap.effective],
        [t("必需新增","Required"),cap.required],[t("缺口","Shortfall"),cap.shortfall]]) {
        const item = node("span",label+" ");
        item.append(node("strong",n??"—"));
        status.append(item);
      }
      if (cap.shortfall>0) status.classList.add("sap-short");
      fields.append(status);
      const limit = cap.minimum??cap.required;
      if (cap.shortfall>0 && limit>0) {
        const minimum = node("div",undefined,"sap-minimum");
        minimum.append(node("strong",t("最小方案需新增 ","Minimum addition ")+limit+t(" 个实例"," instances")));
        if (cap.available<limit) {
          minimum.append(node("span",t("解除上限后仍缺 ","Still short by ")+(limit-cap.available)+
            t(" 个槽位，请核对可用节点与业务链。"," slots without the limit. Check available nodes and chains.")));
        } else if (limit<=64 && v.options.service_limit!==limit) {
          const retry = button(t("按最小上限预检","Recheck at minimum"),()=>{
            if (view!==v || plan!==v.preview || v.writing || v.confirm || v.reading) return;
            v.options.service_limit = limit;
            check(v,"sap-limit");
          });
          retry.disabled = busy;
          minimum.append(retry,node("small",t("仅预检最小范围，仍需核对节点回执与共享范围。","Checks the smallest scope. Verify receipts and ledger scope.")));
        }
        fields.append(minimum);
      }
      if (plan.diff?.remaining>0) fields.append(node("strong",t("本次未纳入的业务链 ","Chains outside this proposal ")+plan.diff.remaining,"sap-error"));
    }
    return fields;
  }
  function allocation(v,plan) {
    const detail = node("details");
    detail.append(node("summary",t("业务链与节点容量","Chain and capacity")));
    const key = v.options.industry || plan.industry || plan.suggested_industry;
    const tpl = v.templates.find(x=>x.industry===key);
    if (tpl && (!plan.diff || plan.diff.mode==="initial")) {
      const names = new Map(v.ctx.data.catalog.map(s=>[s.id,t(s.zh,s.en)]));
      detail.append(node("strong",industry(key)+t(" · 模板最少实例 "," · Template minimum ")+tpl.minimum));
      if (tpl.chain?.length) detail.append(node("p",tpl.chain.map(id=>names.get(id)||id).join(" → ")));
      if (tpl.services?.length) detail.append(node("small",tpl.services.map(id=>names.get(id)||id).join(" · ")));
    }
    const list = node("div",undefined,"sap-targets");
    for (const r of plan.capacity?.targets || []) {
      const item = node("div");
      item.append(node("strong",r.node),node("span",Object.hasOwn(targetStates,r.reason)?t(...targetStates[r.reason]):t("待核对","Unverified")),
        node("small",t("计划新增 / 可用槽位 ","Add / slots ")+(r.planned??"—")+" / "+(r.slots??"—")));
      const scope = v.ctx.scopeInfo?.(r.node);
      if (scope) item.append(node("small",[scope.label,...scope.peers].join(" · ")));
      list.append(item);
    }
    detail.append(list);
    return detail;
  }

  function chainStatus(v,p) {
    const expand = p.diff?.mode==="expand";
    const chains = expand ? p.diff.chains : [v.templates?.find(x=>x.industry===p.industry)?.chain];
    if (!chains?.[0]?.length) return expand?"unknown":"";
    const placements = new Map();
    for (const c of p.cards) for (const id of c.services)
      placements.set(id,placements.has(id)?null:c.node);
    let shared = false;
    for (const chain of chains) {
      const nodes = chain.map(id=>placements.get(id));
      if (nodes.length<2 || nodes.some(id=>!id)) return "unknown";
      const unique = [...new Set(nodes)];
      for (let i=1;i<unique.length;i++) {
        const peers = v.ctx.scopeInfo?.(unique[i])?.peers;
        if (!unique.slice(0,i).every(id=>peers?.includes(id))) return "unknown";
        shared = true;
      }
    }
    return shared?"shared":"local";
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
      const coverage=chainStatus(v,p);
      title.append(" · "+industry(p.industry));
      const retained = (p.changed_nodes??p.added)-p.added;
      status.textContent = "v"+version+t(" 预检通过 · "," checked · ")+
        (retained?t("补齐已有节点 ","Extend existing nodes ")+retained+" · ":"")+
        t("新增 ","Add ")+p.added+t(" 个节点 / "," nodes / ")+p.added_services+
        t(" 个服务实例，保留已有分配。"," service instances. Keep existing assignments.");
      extra.append(topology(p,t("查看发布计划","Review plan"),site));
      if (coverage) info.append(node("small",coverage==="local"?t("业务链同节点办理","Business chain on one node"):
        coverage==="shared"?t("跨节点账本已确认同域，续办须使用同一授权工作区。","Shared ledger confirmed. Resume in the same authorized workspace."):
          t("业务链共享范围待确认，请刷新心跳并重新预检。","Sharing unconfirmed. Refresh heartbeats and recheck."),coverage==="unknown"?"sap-error":"sap-result"));
      const publish = button(t("一键生成并发布","Generate & publish"),()=>submit(v,p,false),"primary");
      const tune = button(t("在画布微调","Adjust on canvas"),()=>{
        if (view!==v || p!==v.preview || block(v.ctx) || v.writing) return;
        if (!swarmConsole.stage({revision:p.revision,cards:p.cards}))
          status.textContent = t("同步中，请稍后重试微调。","Sync in progress. Try editing again shortly.");
      });
      publish.disabled = !!lock || coverage==="unknown";
      tune.disabled = !!lock;
      actions.append(publish,tune);
    } else if (p) {
      status.textContent = "v"+version+" · "+(p.diff?.mode==="complete" && p.reason==="already_assigned" ?
        t("所选行业的业务链已齐备，无需补齐。","Selected chains are complete. No additions needed.") :
        t(...(Object.hasOwn(reasons,p.reason)?reasons[p.reason]:reasons.preflight_failed)));
      if (p.reason==="approval_required") actions.append(button(t("区域治理","Regional governance"),()=>openTab("enterprise")));
      if (["no_nodes","no_capacity","insufficient_capacity","chain_capacity","preflight_failed"].includes(p.reason))
        actions.append(button(t("管理节点","Manage nodes"),()=>openTab("nodes"),"primary"));
    }
    if (!site.nodes.some(n=>n.registration==="active")) extra.append(setup());
    if (p?.current?.layers?.length) extra.append(topology(p.current,t("已发布分层","Published layers")+" · "+industry(p.current.industry)+" v"+version,site));
    if (lock && p?.reason!=="trial_active") info.append(node("small",lock));
    if (p?.rollback_available && digest(p.rollback_sha256) && p.reason!=="approval_required" && !lock && !v.writing) {
      if (v.confirm) {
        info.append(node("p",t("将撤销上次发布新增的分配，保留原有服务，并发布回退版本。","Undo the last release's additions, keep original services and publish a rollback revision.")));
        actions.replaceChildren(button(t("确认回退","Confirm rollback"),()=>submit(v,p,true),"primary"),
          button(t("取消","Cancel"),()=>{v.confirm=false;draw(v);}));
      } else actions.append(button(t("回退本次发布","Roll back release"),()=>{v.confirm=true;draw(v);}));
    }
    if (!v.writing && !v.reading && !v.confirm) actions.append(button(t("重新预检","Recheck"),()=>check(v),"text-button"));
    if (p?.diff) extra.prepend(swarmDiff.render(v,p,targetStates));
    if (v.templates?.length && !v.confirm) {
      if (p) extra.append(allocation(v,p));
      root.replaceChildren(row,selection(v,p),extra);
    } else root.replaceChildren(row,extra);
  }

  async function check(v, focus) {
    if (view!==v || v.writing) return;
    const seq = ++v.seq;
    v.preview = null;
    v.reading = true;
    v.confirm = false;
    v.error = "";
    draw(v);
    const options = {...v.options};
    if (focus) $(focus)?.focus({preventScroll:true});
    try {
      const p = await json(path+"?"+new URLSearchParams({view:"auto",...options}));
      if (view!==v || seq!==v.seq) return;
      if (p.revision!==v.ctx.data.plan.revision || typeof p.ok!=="boolean" ||
          (p.ok && (!digest(p.plan_sha256) || !Array.isArray(p.cards) || !p.cards.length || !Array.isArray(p.layers) || !p.layers.length || !swarmDiff.valid(p,v.ctx.data.plan.cards))))
        throw new Error();
      if (p.ok && (options.industry && p.industry!==options.industry ||
          options.service_limit && p.added_services>options.service_limit)) throw new Error();
      if (Array.isArray(p.templates)) v.templates = p.templates;
      v.bound = options;
      v.preview = p;
    } catch {
      if (view!==v || seq!==v.seq) return;
      v.error = t("未取得当前版本的预检结果，请同步后重新预检。","Preflight unavailable for this revision. Sync and recheck.");
    } finally {
      if (view===v && seq===v.seq) {
        const restore = v.root.contains(document.activeElement) ? document.activeElement.id : "";
        v.reading=false;
        draw(v);
        if (restore) $(restore)?.focus({preventScroll:true});
      }
    }
  }

  async function submit(v,p,rollback) {
    if (view!==v || v.preview!==p || v.writing || block(v.ctx) || v.ctx.data.plan.revision!==p.revision) return;
    if (rollback ? !v.confirm || !p.rollback_available : !p.ok || chainStatus(v,p)==="unknown") return;
    const plan_sha256 = rollback ? p.rollback_sha256 : p.plan_sha256;
    if (!digest(plan_sha256)) return;
    v.writing = true;
    v.confirm = false;
    v.preview = v.result = null;
    draw(v);
    try {
      const reply = await json(path,{method:"PUT",body:JSON.stringify({
        action:rollback?"auto_rollback":"auto",expected:p.revision,confirm:true,plan_sha256,...(rollback?{}:v.bound)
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
      const scope=ctx.scopeInfo?.(n.id);
      const r = data.reports?.[n.id];
      return [n.id,n.registration,n.registration_version,n.desired_policy.mode,h?.state,h?.policy_status,scope?.label,scope?.peers,
        !!data.ready?.[n.id],r?.generation,r?.revision,r?.checks];
    })]);
    if (!view || view.ctx.epoch!==ctx.epoch) view = {seq:0,ctx,options:{}};
    const v = view, changed = v.key!==key;
    if (v.result && data.plan.revision>v.result.revision) v.result = null;
    const redraw = v.root!==root || block(v.ctx)!==block(ctx);
    Object.assign(v,{root,ctx,key});
    if (changed && !v.writing) check(v);
    else if (redraw) { v.confirm=false; draw(v); }
  };
})();
