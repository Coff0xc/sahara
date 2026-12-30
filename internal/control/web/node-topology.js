"use strict";

let topologyRequest = 0, topologySnapshot;
const topologyFilter = {query:"", health:"", pending:false, selected:"", page:0};
const topologyText = (zh,en) => document.documentElement.lang.startsWith("en") ? en : zh;

function clearNodeTopology() {
  topologyRequest++;
  topologySnapshot = null;
  Object.assign(topologyFilter, {query:"", health:"", pending:false, selected:"", page:0});
  $("node-topology-content").replaceChildren();
  $("node-topology-status").textContent = "";
}

function topologyState(key) {
  const names = {
    ready:["就绪","Ready"], reported:["已报告","Reported"], degraded:["待核查","Needs review"],
    stale:["心跳过期","Stale"], unknown:["未确认","Unknown"], revoked:["已撤销","Revoked"],
    disabled:["未启用","Disabled"], empty:["尚无节点","No nodes"],
    matched:["策略匹配","Policy matched"], mismatched:["与期望策略不同","Policy mismatch"],
    incomplete_or_mismatched:["设备回执未完全匹配","Receipts incomplete or mismatched"],
    not_reported:["尚无策略回执","No receipt"], cached:["使用保守缓存","Cached policy"],
    paused:["暂停","Paused"], expired:["已过期","Expired"], observe:["观察","Observe"], adaptive:["交互验证","Adaptive"],
    verified:["审计已核验","Audit verified"], current_version_unconfirmed:["未确认当前版本","Current version unconfirmed"],
    active:["有效","Active"], awaiting_activation:["待激活核对","Awaiting activation"], activated:["已有激活回执","Activation recorded"],
    no_current_model_report:["缺少当前模型快照","No model snapshot"], awaiting_current_registration_heartbeat:["等待当前登记凭据上报","Awaiting current registration heartbeat"],
    registration_revoked:["登记撤销","Registration revoked"], heartbeat_expired:["超过心跳时效","Heartbeat expired"],
    authenticated_heartbeat:["已认证的心跳","Authenticated heartbeat"], reported_listener_ready:["自报告监听就绪","Listener reported ready"],
    reported_listener_unavailable:["自报告监听未就绪","Listener reported unavailable"], reported_disabled:["自报告未启用","Reported disabled"],
    reported_enabled:["自报告已启用","Reported enabled"], no_current_protocol_report:["缺少当前协议快照","No protocol snapshot"],
    not_yet_valid:["尚未生效","Not yet valid"]
  };
  return key && Object.hasOwn(names,key) ? topologyText(...names[key]) : key || "—";
}

function topologyDetails(title) {
  const details = node("details");
  details.append(node("summary", title));
  return details;
}

function topologyInspector(root, item, record) {
  const t = topologyText, name = topologyState;
  const title = node("div", undefined, "ov-line");
  title.append(node("h3", item.label), node("span", name(item.state), "badge ov-" + item.state));
  const identity = node("small", item.id + t(" · 登记版本 ", " · Registration v") + item.registration_version);
  const actions = node("div", undefined, "operations-actions");
  if (record) {
    actions.append(actionButton(t("节点会话","Sessions"), async () => {
      await openTab("sessions");
      if (state.tab !== "sessions") return;
      $("node-filter").value = item.id;
      if ($("node-filter").value !== item.id) return;
      state.offset = 0;
      await loadSessions();
    }), actionButton(t("节点策略","Policy"), async () => {
      await openTab("policy");
      if (state.tab !== "policy") return;
      $("policy-node").value = item.id;
      if ($("policy-node").value === item.id) await loadPolicy();
    }), actionButton(t("凭据与管理","Manage node"), () => {
      // Jump to the original version-bound actions and their confirmation flow.
      const row = $("node-rows").children[state.nodes.indexOf(record)];
      if (!row) return;
      row.tabIndex = -1;
      row.focus();
      row.scrollIntoView({block:"center"});
    }));
  }
  actions.append(actionButton(t("节点审计","Audit"), () => {
    $("audit-filter").reset();
    $("audit-node_id").value = item.id;
    return openTab("audit");
  }));
  root.replaceChildren(title, identity, actions);
  if (!record) root.append(node("p", t("登记清单与快照不一致，请刷新。","Registration differs from the snapshot. Refresh to reconcile."), "ops-report-error"));
  const count = n => Number.isFinite(n) ? num(n) : "—";
  const policy = p => "#" + p.version + " · " + name(p.mode) + " · " +
    (p.expires_at ? t("有效期至 ","Expires ") + fmtTime(p.expires_at) : t("未设有效期","No expiry"));
  root.append(node("p", t("待发送 ","Pending ") + count(record?.sensors?.length ? record.pending : null) +
    t("　会话 "," · Sessions ") + count(record?.sessions)),
    node("p", t("中心期望策略 ","Desired policy ") + policy(item.desired_policy) + " · " + name(item.policy_report), "muted"));
  const services = node("div", undefined, "ov-services");
  const optional = item.services.filter(s => !s.required);
  const extra = topologyDetails(t("可选服务与模型","Optional services and models") + " · " + optional.length);
  for (const s of item.services) {
    const row = node("div", undefined, "ov-service");
    const line = node("div", undefined, "ov-line");
    line.append(node("strong", s.name.toUpperCase()), node("span", name(s.state), "ov-" + s.state));
    row.append(line, node("small", name(s.reason) + (s.reported_at ? " · " + fmtTime(s.reported_at) : "")));
    if (s.policy_status) row.append(node("small", s.policy_status === "stale" ? t("策略回执已过期","Stale policy receipt") : name(s.policy_status)));
    if (s.policy_receipt?.policy) row.append(node("small", t("实际策略 ","Effective policy ") + policy(s.policy_receipt.policy)));
    (s.required ? services : extra).append(row);
  }
  root.append(services);
  if (optional.length) root.append(extra);
  if (item.scenarios?.length) {
    const scenarios = topologyDetails(t("场景分配","Scenarios") + " · " + item.scenarios.length);
    for (const s of item.scenarios) {
      const stage = t(scenarioLifecycleLabel(s), s.registration_revoked ? "Registration revoked" :
        s.state === "active" ? "Active · " + scenarioReportState(s) : s.state);
      scenarios.append(node("p", s.scenario_id + t(" · 期望版本 #"," · Desired #") + s.desired_revision +
        t(" · 节点报告 "," · Reported ") + (s.reported_revision ? "#" + s.reported_revision : "—") + " · " + stage));
    }
    root.append(scenarios);
  }
  const history = topologyDetails(t("设备生命周期 · ","Device lifecycle · ") + name(item.lifecycle_status));
  if (item.lifecycle?.length) history.append(opsReportTable(t(["时间","操作","执行人","版本","批次","归档摘要"],["Time","Action","Actor","Version","Batch","Archive digest"]),
    item.lifecycle.map(e=>[fmtTime(e.created),e.action,e.actor || "—",e.version ?? "—",e.batch_id || "—",e.archive_sha256 || "—"]), t("zh","en")));
  else history.append(node("p", t("暂无可见记录。","No visible records.")));
  root.append(history);
}

function renderTopologySite(root, site) {
  const t = topologyText, f = topologyFilter, pageSize = 6;
  const registry = new Map(state.nodes.map(n => [n.id,n]));
  const rows = site.nodes.map(item => {
    const n = registry.get(item.id);
    const record = n?.version === item.registration_version && n.revoked === (item.state === "revoked") ? n : null;
    const pending = record?.sensors?.length && Number.isFinite(record.pending) ? record.pending : null;
    return {item, record, pending};
  });
  const bar = node("div", undefined, "ov-line ov-filters");
  const search = node("input");
  search.type = "search";
  search.placeholder = t("搜索名称或节点编号","Search label or node ID");
  search.setAttribute("aria-label", search.placeholder);
  search.value = f.query;
  const filter = node("select");
  filter.setAttribute("aria-label", t("节点健康状态","Node health"));
  const states = ["degraded","reported","ready","revoked"];
  for (const key of ["",...states]) {
    const count = key ? rows.filter(r => r.item.state === key).length : rows.length;
    filter.add(new Option((key ? topologyState(key) : t("全部状态","All states")) + " · " + num(count),key));
  }
  filter.value = f.health;
  const checkbox = node("input");
  checkbox.type = "checkbox";
  checkbox.checked = f.pending;
  const pendingOnly = node("label");
  pendingOnly.append(checkbox, t("有积压","With backlog") + " · " + num(rows.filter(r=>r.pending > 0).length));
  const count = node("span", undefined, "muted");
  count.setAttribute("role","status");
  bar.append(search, filter, pendingOnly, count);
  const board = node("div", undefined, "ov-board");
  const draw = () => {
    const q = f.query.trim().toLowerCase();
    const matches = rows.filter(r => (!q || (r.item.id + " " + r.item.label).toLowerCase().includes(q)) &&
      (!f.health || f.health === r.item.state) && (!f.pending || r.pending > 0));
    matches.sort((a,b) => (b.pending ?? -1) - (a.pending ?? -1) || a.item.id.localeCompare(b.item.id));
    count.textContent = num(matches.length) + " / " + num(rows.length);
    const groups = !f.health && matches.length > pageSize;
    const pages = Math.ceil(matches.length / pageSize);
    f.page = Math.max(0, Math.min(f.page,pages - 1));
    const visible = matches.slice(f.page * pageSize,(f.page + 1) * pageSize);
    const map = node("div", undefined, "ov-map");
    const center = node("div", undefined, "ov-hub");
    center.append(node("strong", t("控制中心","Control center")), node("small", t("当前站点","Current site") + " · " + topologyState(site.state)));
    const tree = node("div", undefined, "ov-tree");
    map.append(center,tree);
    const detail = node("section", undefined, "ov-inspector");
    detail.setAttribute("aria-live","polite");
    board.replaceChildren(map,detail);
    board.classList.toggle("ov-summary",groups || !matches.length);
    if (!matches.length) {
      tree.append(node("p", rows.length ? t("没有匹配的节点。","No matching nodes.") : t("尚无登记节点。","No registered nodes.")));
      tree.append(actionButton(rows.length ? t("清除筛选","Clear filters") : t("注册节点","Register node"), () => {
        if (!rows.length) return $("new-node-id").focus();
        filter.value = search.value = "";
        checkbox.checked = false;
        change();
        search.focus();
      }));
      return;
    }
    const branch = (key, title, sub, value, click) => {
      const button = node("button", undefined, "ov-branch ov-" + key);
      button.type = "button";
      const label = node("span");
      label.append(node("strong", title), node("small", sub));
      button.append(label, node("span", value, "ov-value"));
      button.addEventListener("click",click);
      tree.append(button);
      return button;
    };
    if (groups) {
      for (const key of states) {
        const group = matches.filter(r=>r.item.state === key);
        if (!group.length) continue;
        const selectedIndex = group.findIndex(r => r.item.id === f.selected);
        const label = t("有积压 ","With backlog ") + num(group.filter(r=>r.pending > 0).length);
        const groupButton = branch(key,topologyState(key),label + (selectedIndex < 0 ? "" : t(" · 已选 "," · Selected ") + f.selected),
          num(group.length) + t(" 台 ›"," nodes ›"), () => {
            f.health = filter.value = key;
            f.page = selectedIndex < 0 ? 0 : Math.floor(selectedIndex / pageSize);
            draw();
            board.querySelector("[aria-pressed=true]").focus();
          });
        if (selectedIndex >= 0) groupButton.setAttribute("aria-current","true");
      }
      return;
    }
    const selected = visible.find(r => r.item.id === f.selected) || visible[0];
    const choose = (row,button) => {
      f.selected = row.item.id;
      for (const b of tree.children) b.setAttribute("aria-pressed",String(b === button));
      topologyInspector(detail,row.item,row.record);
    };
    let active;
    for (const row of visible) {
      const {item,pending} = row;
      const btn = branch(item.state,item.label,item.id + " · " + topologyState(item.state),
        t("待发 ","Pending ") + (pending === null ? "—" : num(pending)),() => choose(row,btn));
      if (row === selected) active = btn;
    }
    choose(selected,active);
    if (f.health) {
      const back = actionButton(t("← 全部状态","← All states"), () => {
        filter.value = "";
        change();
        (board.querySelector("[aria-current=true], [aria-pressed=true]") || filter).focus();
      });
      back.className = "text-button";
      map.prepend(back);
    }
    if (pages > 1) {
      const pager = node("div", undefined, "page-controls");
      const move = delta => {
        f.page += delta;
        draw();
        board.querySelector("[aria-pressed=true]").focus();
      };
      const prev = actionButton(t("上一页","Previous"), () => move(-1)), next = actionButton(t("下一页","Next"), () => move(1));
      prev.disabled = f.page === 0;
      next.disabled = f.page === pages - 1;
      pager.append(node("span",(f.page+1)+" / "+pages),prev,next);
      map.append(pager);
    }
  };
  function change() {
    Object.assign(f,{query:search.value,health:filter.value,pending:checkbox.checked,page:0});
    draw();
  }
  search.addEventListener("input",change);
  filter.addEventListener("change",change);
  checkbox.addEventListener("change",change);
  root.append(bar, board, node("small", t("连线表示登记归属。超过 6 台时按健康状态分组。待发数取各传感器最后一次心跳，可能过期，缺报显示为 —。",
    "Lines show registration. Above six nodes, select a health group. Pending counts use the last sensor reports, which may be stale. Missing readings show —.")));
  draw();
}

function renderNodeTopology(result) {
  const t = topologyText;
  const target = $("node-topology-content");
  target.replaceChildren();
  target.setAttribute("translate","no");
  $("node-topology-status").textContent = fmtTime(result.generated_at) + t(" · 依据已认证的节点报告"," · Authenticated node reports");
  for (const site of result.sites) renderTopologySite(target, site);
  const batches = topologyDetails(t("设备登记回执","Enrollment receipts") + (result.fleet_enrollments_audit_verified ?
    " · " + result.fleet_enrollments.length : t(" · 审计未核验"," · Audit unverified")));
  if (result.fleet_enrollments_audit_verified) {
    for (const r of result.fleet_enrollments) {
      batches.append(node("p", [t("批次 ","Batch ") + r.batch_id, topologyState(r.state), r.node_ids.join(", "),
        t("首次安装截止 ","Install by ") + fmtTime(r.expires_at) + (r.installation_expired ? t("（已过期）"," (expired)") : ""),
        r.prepared_by && t("准备人 ","Prepared by ") + r.prepared_by, r.activated_at && t("激活回执 ","Activation ") + fmtTime(r.activated_at),
        r.activated_by && t("激活人 ","Activated by ") + r.activated_by].filter(Boolean).join(" · ")));
    }
    if (!result.fleet_enrollments.length) batches.append(node("p",t("尚无批次准备记录。","No batches prepared.")));
  } else batches.append(node("p", t("未能验证批次审核记录的完整性。","Batch audit integrity could not be verified.")));
  const access = topologyDetails(t("访问治理 · 服务账号 ","Access governance · Service accounts ") + result.service_accounts.length);
  access.append(node("p",result.operator_sso_required ? t("组织登录必需","SSO required") : t("组织登录未强制","SSO optional")));
  const accounts = node("ul");
  for (const a of result.service_accounts) {
    accounts.append(node("li", [a.id,a.role,topologyState(a.status),t("有效期至 ","Expires ") + fmtTime(a.expires_at)].join(" · ")));
  }
  access.append(accounts, actionButton(t("管理审计记录","Audit log"), () => openTab("audit")));
  target.append(batches,access);
}

window.addEventListener("sahara:language", () => {
  if (topologySnapshot && state.tab === "nodes" && siteAdministrator()) renderNodeTopology(topologySnapshot);
});

async function loadNodeTopology() {
  const token = state.token, generation = ++topologyRequest;
  const current = () => state.tab === "nodes" && siteAdministrator() && token === state.token && generation === topologyRequest;
  const target = $("node-topology-content"), status = $("node-topology-status");
  topologySnapshot = null;
  target.replaceChildren();
  status.textContent = topologyText("正在读取站点状态…","Loading site status…");
  try {
    const result = await json("/api/v1/site-topology");
    if (!current()) return;
    renderNodeTopology(result);
    topologySnapshot = result;
  } catch (error) {
    if (!current()) return;
    target.replaceChildren();
    status.textContent = error.status === 403 ? topologyText("需要站点管理员权限。","Site administrator access required.") :
      error.status === 401 ? topologyText("登录已过期，请重新连接。","Session expired. Sign in again.") :
      topologyText("站点状态不可用，请刷新或查看下方登记清单。","Site status unavailable. Refresh or use the inventory below.");
  }
}
