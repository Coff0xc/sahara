"use strict";

// Session path and provenance share the session-scoped, redacted read.
window.sessionPath = (() => {
  const root = $("session-path");
  const t = consoleText;
  const layers = ["edge", "office", "core", "data"];
  const pageSize = 4;
  let generation = 0, snapshot, planned, scope, basis, page, selected;

  function clear() {
    generation++;
    snapshot = selected = null;
    planned = false;
    scope = basis = "";
    page = 0;
    root.replaceChildren();
    root.hidden = true;
    window.sessionProvenance?.clear();
  }

  function button(label, cls, click) {
    const el = node("button", label, cls);
    el.type = "button";
    el.onclick = click;
    return el;
  }

  async function load(id) {
    if (!id || id !== state.selected || state.tab !== "sessions" || !state.token) return;
    clear();
    const request = generation, token = state.token, site = state.enterprise;
    const current = () => request === generation && id === state.selected &&
      state.token === token && state.enterprise === site;
    root.hidden = false;
    root.append(node("small", t("正在读取引导链路…", "Loading session path…")));
    try {
      const data = await json("/api/v1/sessions/" + encodeURIComponent(id) + "/path");
      if (!current()) return;
      if (state.tab !== "sessions" || data?.session_id !== id || !data.observed || !data.planned) {
        throw new Error("Invalid session path");
      }
      snapshot = data;
      render();
    } catch (error) {
      if (!current()) return;
      snapshot = null;
      root.replaceChildren(node("small", error.status === 403
        ? t("当前账号无权读取链路。", "Session path access denied.")
        : t("引导链路读取失败。", "Session path unavailable.")),
        button(t("重试", "Retry"), "text-button", () => load(id)));
      return;
    }
    window.sessionProvenance?.render(snapshot);
  }

  function layerLabel(layer) {
    switch (layer) {
      case "edge": return t("接入层", "Edge");
      case "office": return t("办公层", "Office");
      case "core": return t("核心层", "Core");
      case "data": return t("数据层", "Data");
      default: return t("未分层", "Unassigned");
    }
  }

  // Only the current published plan carries these business relationships.
  function planLabel(kind) {
    switch (kind) {
      case "remote_access": return t("远程接入", "Remote access");
      case "sign_in": return t("登录", "Sign-in");
      case "access_review": return t("权限复核", "Access review");
      case "file_access": return t("文件访问", "File access");
      case "knowledge_index": return t("知识索引", "Indexing");
      case "file_backup": return t("文件备份", "Backup");
      case "dashboard": return t("指标展示", "Dashboard");
      case "service_alert": return t("服务告警", "Service alert");
      case "runbook": return t("操作手册", "Runbook");
      case "business_metrics": return t("业务指标", "Metrics");
      case "workspace_view": return t("共享账本", "Shared ledger");
      case "shipment_handoff": return t("出库托运", "Shipping");
      case "freight_volume": return t("货运量", "Freight");
      case "delivery_metrics": return t("交付指标", "Delivery");
      case "room_service": return t("客房服务", "Room service");
      case "appointment": return t("预约", "Appointment");
      case "permit_review": return t("许可审核", "Permit review");
      case "archive": return t("归档", "Archive");
      case "sales_total": return t("销售汇总", "Sales");
      case "stock_change": return t("库存变动", "Stock change");
      case "pickup_stock": return t("自提库存", "Pickup stock");
      case "power_demand": return t("用电需求", "Power");
      case "cooling": return t("制冷", "Cooling");
      case "maintenance": return t("维护", "Maintenance");
      default: return t("计划关联", "Planned link");
    }
  }

  function gapLabel(reason) {
    switch (reason) {
      case "no_verified_link": return t("无可核实的跨协议交接", "No verified cross-protocol handoff");
      case "retention_gap": return t("留存缺口", "Retention gap");
      case "issued_only": return t("仅签发", "Issued only");
      case "expired": return t("过期未兑换", "Expired without redemption");
      case "revoked": return t("已撤销", "Revoked");
      case "missing_endpoint": return t("端点缺失", "Missing endpoint");
      case "unverified": return t("交接待复核", "Unverified handoff");
      case "truncated": return t("达到读取上限", "Read limit reached");
      case "unknown": return t("未分类", "Unclassified");
      default: return t("证据不完整", "Incomplete evidence");
    }
  }

  const category = n => planned ? n.layer : n.protocol;
  const describe = value => planned ? layerLabel(value) : value?.toUpperCase() || t("未知协议", "Unknown");
  function title(n) {
    if (planned) return n.label || n.id;
    switch (n.target) {
      case "workflow": return t("业务流程", "Workflow");
      case "login": return t("登录入口", "Sign-in");
      case "business": return t("业务服务", "Business service");
      case "web": return t("网页服务", "Web service");
      case "terminal": return t("终端交互", "Terminal");
      default: return t("未分类", "Unclassified");
    }
  }
  function name(n) {
    return planned ? title(n) : describe(category(n)) + " · " + title(n);
  }
  const rank = n => planned ? (layers.indexOf(n.layer) + 1 || layers.length + 1) : n.seq;
  const edgeTitle = (a, b) => name(a) + " → " + name(b);

  // Keep original endpoints when filtering. A gap or a filtered node never
  // authorizes a shortcut. Unconnected observations remain selectable.
  function graphRows(graph) {
    const nodes = new Map((graph.nodes || []).map(n => [n.id, n]));
    const connected = new Set();
    const rows = [];
    let missing = 0, unverified = 0;
    for (const edge of graph.edges || []) {
      if (!planned && edge.basis !== "workflow_handoff") { unverified++; continue; }
      const a = nodes.get(edge.from), b = nodes.get(edge.to);
      if (!a || !b) { missing++; continue; }
      connected.add(a.id);
      connected.add(b.id);
      rows.push({a, b, edge, order:planned ? rank(a) : edge.first_at});
    }
    for (const a of nodes.values()) {
      if (!connected.has(a.id)) rows.push({a, order:planned ? rank(a) : a.first_at});
    }
    rows.sort((x, y) => x.order - y.order);
    return {nodes, rows, missing, unverified};
  }

  function filter(values, label, display, value, change) {
    const select = node("select");
    select.setAttribute("aria-label", label);
    select.add(new Option(label, ""));
    for (const key of new Set(values)) {
      if (key) select.add(new Option(display(key), key));
    }
    select.value = value;
    select.onchange = () => {
      change(select.value);
      selected = null;
      page = 0;
      render(select.getAttribute("aria-label"));
    };
    return select;
  }

  function showFacts(box, row, item) {
    const isEdge = item === row.edge;
    const summary = isEdge ? edgeTitle(row.a, row.b) : title(item);
    const context = isEdge ? (planned ? planLabel(item.kind) : t("已核验交接", "Verified handoff"))
      : describe(category(item));
    const lines = [node("strong", context + " · " + summary)];
    if (planned) {
      lines.push(node("small", isEdge ? row.a.id + " → " + row.b.id : item.id, "mono"));
    } else {
      const count = t("共 " + num(item.count) + " 次", "Count " + num(item.count));
      const order = (isEdge ? t("交接 #", "Link #") : t("节点 #", "Node #")) + item.seq;
      const detail = isEdge ? t("签发 → 兑换", "Issue → redemption")
        : item.selected ? t("当前会话", "Selected session") : t("关联会话端点", "Linked endpoint");
      lines.push(node("small", [order, count, detail].filter(Boolean).join(" · ")));
      const times = [item.first_at, item.last_at].filter(v => v > 0).map(fmtTime);
      if (times.length) lines.push(node("small", (isEdge ? t("兑换时间 ", "Redeemed ") : t("观测时间 ", "Seen ")) +
        [...new Set(times)].join(" — ")));
    }
    box.replaceChildren(...lines);
  }

  function draw(rows, host, facts) {
    const controls = new Map();
    function select(row, item) {
      selected = item;
      for (const [el, target] of controls) el.setAttribute("aria-pressed", String(target === item));
      showFacts(facts, row, item);
    }
    function endpoint(row, item) {
      const el = button(undefined, "sp-node", () => select(row, item));
      const tag = describe(category(item));
      const prefix = planned ? item.id.split("/")[0] + " · " : "";
      const label = title(item);
      el.append(node("small", planned ? tag : "#" + item.seq + " · " + tag),
        node("span", label.startsWith(prefix) ? label.slice(prefix.length) : label));
      if (!planned && item.selected) el.classList.add("sp-current");
      el.title = planned ? item.id : name(item) + (item.selected ? t(" · 当前会话", " · Selected session") : "");
      controls.set(el, item);
      return el;
    }
    let previous, current, initial;
    for (const row of rows) {
      const {a, b, edge} = row;
      if (previous !== a) {
        current = node("div", undefined, "sp-branch");
        current.append(endpoint(row, a));
        host.append(current);
        previous = a;
      }
      if (edge) {
        const link = button(undefined, "sp-link", () => select(row, edge));
        const label = planned ? planLabel(edge.kind) : "#" + edge.seq + t(" 交接", " Handoff");
        link.append(node("span", label));
        link.setAttribute("aria-label", label + " · " + edgeTitle(a, b));
        controls.set(link, edge);
        const path = node("div", undefined, "sp-route");
        path.append(link, endpoint(row, b));
        current.append(path);
      } else {
        current.append(node("small", planned ? t("无计划连线", "No planned link")
          : t("未留存相邻连线", "No retained link"), "sp-alone"));
      }
      if (selected && [a, b, edge].includes(selected)) initial = row;
    }
    if (initial) select(initial, selected);
    else select(rows[0], rows[0].edge || rows[0].a);
  }

  function render(focus) {
    if (!snapshot) return;
    const graph = planned ? snapshot.planned : snapshot.observed;
    const header = node("div", undefined, "sp-header");
    const heading = node("h3", t("企业引导链路", "Enterprise path"));
    heading.id = "sp-title";
    root.setAttribute("aria-labelledby", heading.id);
    header.append(heading);
    const modes = node("div", undefined, "sp-modes");
    for (const mode of [false, true]) {
      const toggle = button(mode ? t("发布计划", "Published plan") : t("会话实测", "Observed"), "", () => {
        if (mode === planned) return;
        planned = mode;
        scope = basis = "";
        page = 0;
        selected = null;
        render("mode");
      });
      toggle.setAttribute("aria-pressed", String(planned === mode));
      modes.append(toggle);
    }
    header.append(modes, button(t("刷新", "Refresh"), "text-button", () => load(snapshot.session_id)));
    root.replaceChildren(header);
    if (focus === "mode") modes.children[Number(planned)].focus({preventScroll:true});
    if (planned && graph.status !== "available") {
      root.append(node("small", graph.status === "restricted"
        ? t("当前权限无法查看本站计划。", "Your role cannot view the local plan.")
        : t("暂无可用的本站发布计划。", "No published plan is available for this site.")));
      return;
    }
    const {nodes, rows, missing, unverified} = graphRows(graph);
    const explanation = planned
      ? t("本站当前发布版本 ", "Current local revision ") + (graph.revision ?? "—") +
        t(" · 虚线表示逻辑关联，不能证明历史访问。", " · Dashed links show design only. Historical access is unverified.")
      : t("橙色左线标记当前会话。节点按首次出现编号，已核验交接按首次兑换单独编号。",
        "Orange left borders mark this session. Nodes follow first observation. Verified links follow first redemption.");
    root.append(node("small", explanation, "sp-note"));
    const warnings = [];
    if (!planned) {
      const gaps = graph.gaps || [];
      for (const gap of gaps) warnings.push(gapLabel(gap.reason) + " × " + num(gap.count));
      if (graph.truncated && !gaps.some(g => g.reason === "truncated")) warnings.push(gapLabel("truncated"));
    }
    if (missing) warnings.push(gapLabel("missing_endpoint") + " × " + num(missing));
    if (unverified) warnings.push(gapLabel("unverified") + " × " + num(unverified));
    if (warnings.length) root.append(node("small", warnings.join(" · "), "sp-warning"));
    if (!nodes.size) {
      root.append(node("small", planned ? t("计划中暂无节点。", "No nodes in this plan.")
        : t("没有可显示的留存事件。", "No retained events to display.")));
      return;
    }

    const tools = node("div", undefined, "sp-tools");
    const categories = [...nodes.values()].sort((a,b) => rank(a) - rank(b)).map(category);
    tools.append(filter(categories, planned ? t("全部层级", "All layers") : t("全部协议", "All protocols"),
      describe, scope, v => scope = v));
    if (!planned) tools.append(filter(["current", "handoff"], t("全部记录", "All records"),
      v => v === "current" ? t("涉及当前会话", "Touches this session") : t("仅核实交接", "Verified links"),
      basis, v => basis = v));
    const matching = rows.filter(({a,b,edge}) => {
      if (scope && category(a) !== scope && !(b && category(b) === scope)) return false;
      if (basis === "current") return a.selected || b?.selected;
      return basis !== "handoff" || edge?.basis === "workflow_handoff";
    });
    const visible = matching.slice(page * pageSize, (page + 1) * pageSize);
    const totalNodes = new Set(matching.flatMap(r => r.b ? [r.a, r.b] : [r.a])).size;
    const totalLinks = matching.filter(r => r.edge).length;
    tools.append(node("small", num(totalNodes) + t(" 个节点 · ", " nodes · ") + num(totalLinks) + t(" 条连线", " links")));
    root.append(tools);
    for (const el of tools.children) {
      if (focus && el.getAttribute("aria-label") === focus) el.focus({preventScroll:true});
    }
    if (!visible.length) {
      root.append(node("small", t("没有符合筛选条件的记录。", "No matches for these filters.")),
        button(t("清除筛选", "Clear filters"), "text-button", () => { scope = basis = ""; render("mode"); }));
      return;
    }
    const canvas = node("div", undefined, planned ? "sp-map sp-plan" : "sp-map");
    const facts = node("div", undefined, "sp-facts");
    facts.setAttribute("role", "status");
    draw(visible, canvas, facts);
    root.append(canvas);
    if (matching.length > pageSize) {
      const pager = node("div", undefined, "sp-pages");
      const pages = Math.ceil(matching.length / pageSize);
      const move = delta => { page += delta; selected = null; render("page"); };
      const prev = button(t("上一页", "Previous"), "", () => move(-1));
      const next = button(t("下一页", "Next"), "", () => move(1));
      prev.disabled = page === 0;
      next.disabled = page + 1 === pages;
      pager.append(prev, node("small", (page + 1) + " / " + pages), next);
      root.append(pager);
      if (focus === "page") (next.disabled ? prev : next).focus();
    }
    root.append(facts);
  }

  document.addEventListener("sahara:clear-workflow", () => { if (!state.token) clear(); });
  window.addEventListener("sahara:language", () => render());
  return {load, clear};
})();
