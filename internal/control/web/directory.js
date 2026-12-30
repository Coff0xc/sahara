"use strict";

const nodeNaming = (() => {
  const pending = new Map();
  const allowed = () => state.operator?.role === "administrator" && state.operator.login === "oidc" &&
    (!state.enterprise || (state.enterprise.inventory && state.enterprise.assign));
  function active(attempt) {
    return allowed() && attempt.token === state.token && attempt.scope === state.enterprise &&
      attempt.manager === state.operator.id && attempt.managerRevision === state.operator.revision;
  }
  function button(id, refreshed) {
    const element = actionButton(consoleText("更名", "Rename"), async () => {
      if (!allowed()) return;
      let attempt = pending.get(id);
      if (attempt && !active(attempt)) { pending.delete(id); attempt = null; }
      const path = "/api/v1/nodes/" + encodeURIComponent(id) + "/label";
      if (attempt) {
        if (!confirm(consoleText("核对原更名请求？", "Verify the same rename?") + "\n" + id + " → " + attempt.body.label)) return;
      } else {
        attempt = {token:state.token, scope:state.enterprise, manager:state.operator.id, managerRevision:state.operator.revision};
        const {current} = await json(path);
        if (!active(attempt) || current.node_id !== id || current.revoked) return;
        const entered = prompt(consoleText("输入节点的新显示名称", "Enter a new display label") + "\n" + id, current.label);
        if (entered === null || !active(attempt)) return;
        const label = entered.trim();
        if (!label || label === current.label || new TextEncoder().encode(label).length > 64) {
          notify(consoleText("请输入不同且不超过 64 UTF-8 字节的名称。", "Choose a different label of up to 64 UTF-8 bytes."), true); return;
        }
        if (!confirm(consoleText("确认更名？", "Confirm rename?") + "\n" + id + " · " + current.label + " → " + label + "\n" +
          consoleText("登记代次与名称修订", "Registration and label revisions") + " " + current.registration_generation + " / " + current.label_revision)) return;
        attempt.body = {request_id:crypto.randomUUID(), expected_generation:current.registration_generation,
          expected_label_revision:current.label_revision, expected_label:current.label, label};
        pending.set(id, attempt);
      }
      try {
        const result = await json(path, {method:"POST", body:JSON.stringify(attempt.body)});
        if (!active(attempt)) return;
        if (result.change?.request_id !== attempt.body.request_id || result.current?.node_id !== id) throw new Error();
        pending.delete(id);
        notify(consoleText("节点名称及签名历史已核对。", "Node label and signed history verified."));
      } catch (error) {
        if (!active(attempt)) return;
        if ([403,409,422].includes(error.status)) {
          pending.delete(id);
          element.textContent = consoleText("更名", "Rename");
          notify(consoleText("当前请求已拒绝，请刷新并核对节点名称及历史。", "Request refused. Reload and verify the node label and history."), true);
        } else {
          element.textContent = consoleText("核对上次更名", "Verify previous rename");
          notify(consoleText("更名结果待核对。再次点击可查询同一请求。", "Rename outcome unconfirmed. Select again to verify the same request."), true);
        }
        return;
      }
      await refreshed();
    });
    if (pending.has(id) && active(pending.get(id))) element.textContent = consoleText("核对上次更名", "Verify previous rename");
    return element;
  }
  $("logout").addEventListener("click", () => pending.clear());
  return {allowed, button};
})();

const siteDirectory = (() => {
  const root = $("enterprise-directory");
  const endpoint = "/api/v1/enterprise/inventory";
  let epoch = 0, preview = null, snapshot = null, planResult = null;
  let snapshotToken = "", snapshotScope = null, statusMessage = ["", ""], planMessage = ["", ""];
  const text = (zh, en) => document.documentElement.lang === "en" ? en : zh;
  const authorized = () => !!state.token && siteAdministrator() && (!state.enterprise || !!state.enterprise.inventory);
  const snapshotAuthorized = () => !snapshot || (snapshotToken === state.token && snapshotScope === state.enterprise);
  function feedback(zh, en = zh, suffix = "") {
    statusMessage = [zh + suffix, en + suffix];
    $("directory-status").textContent = text(...statusMessage);
  }
  function planFeedback(zh, en = zh) {
    planMessage = [zh, en];
    $("directory-report").textContent = text(...planMessage);
  }
  const option = (value, name) => {
    const el = node("option", name);
    el.value = value;
    return el;
  };
  const row = (...values) => {
    const tr = node("tr");
    for (const value of values) tr.append(node("td", value || "—"));
    return tr;
  };
  const exposureName = value => value === "internal" ? text("内部", "Internal") :
    value === "public" ? text("对外", "Public") : text("暴露属性未知", "Exposure unknown");
  function relationships() {
    const layer = $("directory-layer").value, selected = $("directory-filter").value;
    const body = $("directory-edges"), title = $("directory-legend");
    body.replaceChildren();
    const g = snapshot?.graphs;
    if (!g) {
      title.textContent = text("重新读取目录获取关系。", "Reload inventory to see relationships.");
      return;
    }
    const labels = {calls:text("调用","Calls"), reads:text("读取","Reads"), backs_up:text("备份","Backs up"), redeemed:text("已交接","Redeemed")};
    for (const edge of g[layer]) {
      if (selected && edge.node_key !== selected) continue;
      const item = row(edge.from, edge.kind === "assigned" ? exposureName(edge.exposure) : labels[edge.kind], edge.to, edge.reference);
      body.append(item);
    }
    let info = text("已确认归属不表示服务可达。待确认实例 ", "Assignments do not establish reachability. Unconfirmed instances ") + g.unconfirmed;
    if (layer === "dependencies") info = text("已装载场景的合成依赖。访问情况未知。", "Dependencies in applied scenarios. Access is unknown.");
    if (layer === "observations") info = !g.observations_available ? text("此范围未提供行为数据。","Observation data unavailable for this scope.") :
      text("仅显示两端证据仍在的交接。旧事件缺登记代次，仅在全部节点下显示。", "Both ends require retained evidence. Older events lack generations and appear only under All nodes.") +
      (g.sample_limited ? text(" 范围为最近 128 次签发。", " Last 128 issued references only.") : "");
    title.textContent = body.childElementCount + text(" 条 · ", " links · ") + info;
  }
  function clearReport() {
    planResult = null;
    planFeedback("");
    $("directory-gaps").replaceChildren();
    $("directory-changes").replaceChildren();
  }
  function invalidate() {
    clearReport();
    ++epoch;
    preview = null;
    $("directory-apply").disabled = true;
    $("directory-diff").replaceChildren();
  }
  function clear() {
    invalidate();
    snapshot = null;
    snapshotToken = "";
    snapshotScope = null;
    $("directory-profile").value = "";
    $("directory-plan").open = false;
    $("directory-edges").replaceChildren();
    $("directory-filter").replaceChildren();
    $("directory-legend").textContent = "";
    root.hidden = true;
    root.open = false;
    $("directory-rows").replaceChildren();
    $("directory-zones").replaceChildren();
    $("directory-location").replaceChildren();
    $("directory-approval").value = "";
    feedback("");
  }
  function renderLocation(value) {
    const location = $("directory-location");
    location.textContent = [value.tenant_id, value.region_id, value.site_id].join(" / ")
      + " · " + text("数据驻留 ", "Residency ") + value.owner_region + " · v" + value.revision;
    const coverage = value.coverage;
    if (coverage) {
      location.append(node("br"),
        text("计划服务实例 ", "Planned service instances ") + num(coverage.configured_service_instances) + " · " +
        text("归属已确认 ", "Confirmed assignments ") + num(coverage.confirmed_service_assignments) + " · " +
        text("归属待确认 ", "Unconfirmed assignments ") + num(coverage.unconfirmed_service_assignments));
    } else {
      location.append(node("br"), text("重新读取目录获取当前归属统计。", "Reload the directory for current assignment counts."));
    }
    if (!coverage || coverage.state === "unknown") {
      location.append(node("br"), text("实际适用资产、独立业务验证及覆盖率未知。", "Eligible assets, independent business verification and actual coverage are unknown."));
    }
  }
  function fill(value) {
    invalidate();
    snapshot = value;
    snapshotToken = state.token;
    snapshotScope = state.enterprise;
    const filter = $("directory-filter"), selected = filter.value;
    filter.replaceChildren(option("", text("全部节点","All nodes")));
    for (const item of value.nodes) {
      if (!item.revoked) filter.append(option(item.key, item.label + " · " + item.node_id));
    }
    if (selected && [...filter.options].some(o => o.value === selected)) filter.value = selected;
    relationships();
    renderLocation(value);
    $("directory-zones").replaceChildren(...value.zones.map(zone => {
      const option = node("option");
      option.value = zone;
      return option;
    }));
    const rows = $("directory-rows");
    rows.replaceChildren();
    for (const item of value.nodes) {
      const tr = node("tr"), identity = node("td"), zone = node("td"), services = node("td");
      identity.append(node("strong", item.label), node("small", item.node_id + " · " + item.generation));
      if (!item.revoked && nodeNaming.allowed()) identity.append(nodeNaming.button(item.node_id, async () => {
        await load();
        if (state.tab === "nodes" && !state.enterprise) await loadNodes();
      }));
      const field = node("input");
      field.dataset.node = item.node_id;
      field.maxLength = 63;
      field.setAttribute("list", "directory-zones");
      field.setAttribute("aria-label", text("安全区 ", "Zone ") + item.node_id);
      field.value = item.zone_id;
      field.placeholder = text("未分配", "Unassigned");
      field.disabled = item.revoked;
      if (item.revoked) zone.append(node("span", text("已撤销", "Revoked"), "badge warn"));
      else zone.append(field);
      if (!item.instances.length) services.textContent = "—";
      for (const inst of item.instances) {
        const label = node("label", inst.service), select = node("select");
        select.dataset.service = inst.service;
        for (const value of ["", "internal", "public"]) select.append(option(value, exposureName(value)));
        select.value = item.exposure?.[inst.service] || "";
        label.append(select);
        services.append(label);
      }
      tr.append(identity, zone, services);
      rows.append(tr);
    }
    if (value.nodes.length) feedback("仅管理归属，不改变运行配置。", "Assignments do not change running services.");
    else feedback("尚无登记节点", "No registered nodes");
  }
  async function request(path, options, done, errorLabel = $("directory-status")) {
    if (!authorized() || root.hidden || !snapshotAuthorized()) return clear();
    invalidate();
    const current = epoch, token = state.token, scope = state.enterprise;
    const active = () => current === epoch && state.token === token && state.enterprise === scope && authorized() && !root.hidden;
    try {
      const value = await json(path, options);
      if (active()) done(value);
    } catch (error) {
      if (active()) {
        const message = error.status === 409 ? ["登记或版本已变化，请重新读取。", "Registration or revision changed. Reload the directory."] : [error.message, error.message];
        if (errorLabel === $("directory-report")) planFeedback(...message);
        else feedback(...message);
      }
    }
  }
  async function load() {
    feedback("正在读取目录…", "Loading inventory…");
    await request(endpoint, {}, fill);
  }
  function enable(visible) {
    if (!visible || !authorized()) return clear();
    if (!snapshotAuthorized()) clear();
    root.hidden = false;
    if (root.open && !snapshot) return load();
  }
  root.addEventListener("toggle", () => {
    if (root.open && !root.hidden && !snapshot) trackTask(null, load);
  });
  root.addEventListener("input", event => {
    if (event.target === $("directory-layer") || event.target === $("directory-filter")) return;
    invalidate();
    feedback("");
  });
  $("directory-layer").addEventListener("change", relationships);
  $("directory-filter").addEventListener("change", relationships);
  function renderPlan() {
    $("directory-report").textContent = text(...planMessage);
    const gaps = $("directory-gaps"), changes = $("directory-changes");
    gaps.replaceChildren();
    changes.replaceChildren();
    if (!planResult) return;
    const result = planResult, label = $("directory-report");
    const actions = {keep:text("保留","Keep"),add:text("新增","Add"),move:text("迁移","Move"),withdraw:text("撤下","Withdraw")};
    const status = {ready:text("规划条件满足","Planning constraints met"),needs_position:text("需提供位置","Position needed"),unavailable:text("规划条件不足","Planning constraints unmet")};
    label.textContent = result.blockers.length ? text("预检受阻，未发布。","Preview blocked. No changes made.") :
      text("仅供审阅 · 计划摘要 ","Preview only · Plan digest ") + result.plan_sha256.slice(0,16);
    if (result.verification_available !== true) {
      label.append(" · ", text("尚无实际业务验证及资产覆盖证据。", "Actual business verification and asset coverage are unavailable."));
    }
    for (const code of result.blockers) gaps.append(node("li",code));
    for (const z of result.zones) gaps.append(node("li",[z.zone_id, status[z.status] || z.status,...(z.gaps || [])].join(" · ")));
    for (const d of result.changes) changes.append(row(actions[d.action] || d.action,d.zone_id,d.service,d.from_instance_id,d.to_instance_id));
  }
  onTask($("directory-check"), "click", async () => {
    const file = $("directory-profile").files[0], label = $("directory-report");
    invalidate();
    if (!file || file.size === 0 || file.size > 65536) {
      planFeedback("请选择不超过 64 KiB 的 JSON 请求文件。", "Choose a JSON request file up to 64 KiB.");
      return;
    }
    const current = epoch, token = state.token, scope = state.enterprise;
    const active = () => current === epoch && state.token === token && state.enterprise === scope && authorized() && !root.hidden;
    let data;
    try { data = new TextDecoder("utf-8",{fatal:true}).decode(await file.arrayBuffer()); }
    catch {
      if (active()) planFeedback("无法读取 UTF-8 请求。","Cannot read a UTF-8 request.");
      return;
    }
    if (!active()) return;
    await request("/api/v1/enterprise/plan/preview", {method:"POST",body:data}, result => {
      planResult = result;
      renderPlan();
    }, label);
  });
  function renderDiff() {
    const list = $("directory-diff");
    list.replaceChildren();
    if (!preview || !snapshot) return;
    for (const item of preview.assignments) {
      const old = snapshot.nodes.find(n => n.node_id === item.node_id);
      const details = old.instances.map(i => i.service + " · " + exposureName(old.exposure?.[i.service]) + " → " + exposureName(item.exposure[i.service]));
      list.append(node("li", [item.node_id, (old.zone_id || "—") + " → " + item.zone_id, ...details].join(" · ")));
    }
  }
  onTask($("directory-reload"), "click", load);
  onTask($("directory-preview"), "click", async () => {
    if (!snapshot) return;
    const approval = $("directory-approval").value.trim();
    const assignments = [];
    for (const field of root.querySelectorAll("input[data-node]")) {
      const current = snapshot.nodes.find(n => n.node_id === field.dataset.node);
      const zone = field.value.trim();
      const exposure = Object.create(null);
      let different = false;
      for (const select of field.closest("tr").querySelectorAll("select[data-service]")) {
        const service = select.dataset.service;
        if ((current.exposure?.[service] || "") !== select.value) different = true;
        if (select.value) exposure[service] = select.value;
      }
      if (!different && zone === current.zone_id && (!snapshot.changed || !zone)) continue;
      if (!snapshot.zones.includes(zone)) return feedback("请输入有效安全区标识。", "Enter a valid zone ID.");
      assignments.push({node_id: current.node_id, generation: current.generation, zone_id: zone, exposure});
    }
    if (!approval || !assignments.length) return feedback("请填写审批编号并确认归属或暴露属性。", "Enter an approval reference and confirm assignments or exposure.");
    const op = "op-" + Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16).padStart(8,"0")).join("");
    const body = {operation_id:op, approval_ref:approval, expected_revision:snapshot.revision, plan_revision:snapshot.plan_revision, assignments};
    await request(endpoint + "/preview", {method:"POST", body:JSON.stringify(body)}, value => {
      preview = {...body, digest:value.digest};
      renderDiff();
      feedback("待确认版本 ", "Pending revision ", value.revision + " · " + value.digest.slice(0,12));
      $("directory-apply").disabled = !value.changed;
    });
  });
  onTask($("directory-apply"), "click", async () => {
    if (!preview) return;
    const body = JSON.stringify(preview);
    await request(endpoint, {method:"PUT", body}, value => {
      fill(value);
      $("directory-approval").value = "";
      feedback("已保存版本 ", "Saved revision ", value.revision);
    });
  });
  document.addEventListener("sahara:clear-workflow", clear);
  $("logout").addEventListener("click", clear);
  window.addEventListener("pagehide", clear);
  window.addEventListener("sahara:language", () => {
    if (root.hidden) return;
    if (!authorized() || !snapshotAuthorized()) return clear();
    $("directory-status").textContent = text(...statusMessage);
    if (snapshot) {
      $("directory-filter").options[0].textContent = text("全部节点","All nodes");
      relationships();
      renderLocation(snapshot);
      const rows = $("directory-rows");
      for (const field of rows.querySelectorAll("input[data-node]")) {
        field.setAttribute("aria-label", text("安全区 ", "Zone ") + field.dataset.node);
        field.placeholder = text("未分配", "Unassigned");
      }
      for (const badge of rows.querySelectorAll(".badge.warn")) badge.textContent = text("已撤销", "Revoked");
      for (const choice of rows.querySelectorAll("select[data-service] option")) choice.textContent = exposureName(choice.value);
      renderDiff();
    }
    renderPlan();
  });
  return {enable, reload: () => root.open && !root.hidden ? load() : Promise.resolve()};
})();
