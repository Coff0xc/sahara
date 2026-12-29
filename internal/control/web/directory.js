"use strict";

const siteDirectory = (() => {
  const root = $("enterprise-directory");
  const endpoint = "/api/v1/enterprise/inventory";
  let epoch = 0, preview = null, snapshot = null;
  const text = (zh, en) => document.documentElement.lang === "en" ? en : zh;
  const feedback = message => { $("directory-status").textContent = message; };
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
    $("directory-report").textContent = "";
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
  function fill(value) {
    invalidate();
    snapshot = value;
    const filter = $("directory-filter"), selected = filter.value;
    filter.replaceChildren(option("", text("全部节点","All nodes")));
    for (const item of value.nodes) {
      if (!item.revoked) filter.append(option(item.key, item.label + " · " + item.node_id));
    }
    if (selected && [...filter.options].some(o => o.value === selected)) filter.value = selected;
    relationships();
    $("directory-location").textContent = [value.tenant_id, value.region_id, value.site_id].join(" / ")
      + " · " + text("数据驻留 ", "Residency ") + value.owner_region + " · v" + value.revision;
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
    feedback(value.nodes.length ? text("仅管理归属，不改变运行配置。", "Assignments do not change running services.") : text("尚无登记节点", "No registered nodes"));
  }
  async function request(path, options, done, errorLabel = $("directory-status")) {
    invalidate();
    const current = epoch, token = state.token;
    const active = () => current === epoch && state.token === token && siteAdministrator() && !root.hidden;
    try {
      const value = await json(path, options);
      if (active()) done(value);
    } catch (error) {
      if (active()) errorLabel.textContent = error.status === 409 ? text("登记或版本已变化，请重新读取。", "Registration or revision changed. Reload the directory.") : error.message;
    }
  }
  async function load() {
    feedback(text("正在读取目录…", "Loading inventory…"));
    await request(endpoint, {}, fill);
  }
  function enable(visible) {
    if (!visible) return clear();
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
  onTask($("directory-check"), "click", async () => {
    const file = $("directory-profile").files[0], label = $("directory-report");
    invalidate();
    if (!file || file.size === 0 || file.size > 65536) {
      label.textContent = text("请选择不超过 64 KiB 的 JSON 请求文件。", "Choose a JSON request file up to 64 KiB.");
      return;
    }
    const current = epoch;
    let data;
    try { data = new TextDecoder("utf-8",{fatal:true}).decode(await file.arrayBuffer()); }
    catch {
      if (current === epoch) label.textContent = text("无法读取 UTF-8 请求。","Cannot read a UTF-8 request.");
      return;
    }
    if (current !== epoch || root.hidden) return;
    await request("/api/v1/enterprise/plan/preview", {method:"POST",body:data}, result => {
      const actions = {keep:text("保留","Keep"),add:text("新增","Add"),move:text("迁移","Move"),withdraw:text("撤下","Withdraw")};
      const status = {ready:text("已具备","Ready"),needs_position:text("需提供位置","Position needed"),unavailable:text("不可覆盖","Unavailable")};
      label.textContent = result.blockers.length ? text("预检受阻，未发布。","Preview blocked. No changes made.") :
        text("仅供审阅 · 计划摘要 ","Preview only · Plan digest ") + result.plan_sha256.slice(0,16);
      const gaps = $("directory-gaps");
      for (const code of result.blockers) gaps.append(node("li",code));
      for (const z of result.zones) gaps.append(node("li",[z.zone_id, status[z.status] || z.status,...(z.gaps || [])].join(" · ")));
      for (const d of result.changes) $("directory-changes").append(row(actions[d.action] || d.action,d.zone_id,d.service,d.from_instance_id,d.to_instance_id));
    }, label);
  });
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
      if (!snapshot.zones.includes(zone)) return feedback(text("请输入有效安全区标识。", "Enter a valid zone ID."));
      assignments.push({node_id: current.node_id, generation: current.generation, zone_id: zone, exposure});
    }
    if (!approval || !assignments.length) return feedback(text("请填写审批编号并确认归属或暴露属性。", "Enter an approval reference and confirm assignments or exposure."));
    const op = "op-" + Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16).padStart(8,"0")).join("");
    const body = {operation_id:op, approval_ref:approval, expected_revision:snapshot.revision, plan_revision:snapshot.plan_revision, assignments};
    await request(endpoint + "/preview", {method:"POST", body:JSON.stringify(body)}, value => {
      preview = {...body, digest:value.digest};
      for (const item of assignments) {
        const old = snapshot.nodes.find(n => n.node_id === item.node_id);
        const details = old.instances.map(i => i.service + " · " + exposureName(old.exposure?.[i.service]) + " → " + exposureName(item.exposure[i.service]));
        $("directory-diff").append(node("li", [item.node_id, (old.zone_id || "—") + " → " + item.zone_id, ...details].join(" · ")));
      }
      feedback(text("待确认版本 ", "Pending revision ") + value.revision + " · " + value.digest.slice(0,12));
      $("directory-apply").disabled = !value.changed;
    });
  });
  onTask($("directory-apply"), "click", async () => {
    if (!preview) return;
    const body = JSON.stringify(preview);
    await request(endpoint, {method:"PUT", body}, value => {
      fill(value);
      $("directory-approval").value = "";
      feedback(text("已保存版本 ", "Saved revision ") + value.revision);
    });
  });
  document.addEventListener("sahara:clear-workflow", clear);
  $("logout").addEventListener("click", clear);
  window.addEventListener("pagehide", clear);
  window.addEventListener("sahara:language", () => {
    if (root.open && !root.hidden && snapshot) {
      clear();
      root.hidden = false;
    }
  });
  return {enable};
})();
