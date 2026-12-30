function lane(row) {
  if (profile) return profileLane(row.state);
  if (["shipped","scrapped","signed","returned","ready","cancelled","closed"].includes(row.state)) return 2;
  const initial = rooms ? ["waiting","reserved","assigned"] : freight ? ["queued","allocated"] :
    tickets ? ["queued"] : ["produced","needs_rework","reworked"];
  return initial.includes(row.state) ? 0 : 1;
}
function describe(row) {
  const f = row.fields;
  if (profile) return describeProfile(row);
  if (rooms) return [terms[f.room_type], f.room, "¥" + f.quote_cny];
  if (tickets) return [terms[f.priority] + "工单", f.agent || "队列 " + (f.queue_position || "—"), terms[f.sla]];
  if (freight) return [f.route, f.vehicle, terms[f.reason] || terms[f.eta_status], Number(f.signed) > 0 && "已签 " + f.signed,
    Number(f.loaded) > 0 && "待签 " + f.loaded, Number(f.returned) > 0 && "退回 " + f.returned,
    f.dispatch_ref && f.dispatch_ref + " · 分单 " + f.part];
  const progress = {
    needs_rework:"缺陷 " + f.defects, reworked:"返工 " + f.defects,
    stocked:"在库 " + f.on_hand, shipped:"实发 " + f.shipped, scrapped:"报废 " + f.scrap
  };
  return [terms[f.product], f.line, progress[row.state]];
}
function buttons(row, linked) {
  return (row.next_actions || []).filter(a => !linked.has(a) && (!profile || stepFor(row, a))).map(a => {
    const label = actionName(row, a);
    const b = button(label, () => edit(row, a));
    b.setAttribute("aria-label", label + " " + row.id);
    b.disabled = !snapshot.receipts_remaining;
    return b;
  });
}
function card(row) {
  const fragment = byID("task").content.cloneNode(true);
  const find = s => fragment.querySelector(s);
  find("h3").textContent = describe(row).filter(Boolean).join(" · ");
  find(".identifier").textContent = row.id + "  /  v" + row.revision;
  if (profile) renderFacts(find(".facts"), row);
  const marker = attention(row);
  if (marker) find(".facts").append(node("div", marker, "attention"));
  renderProgress(find(".handoff"), row);
  find(".state").textContent = stateName(row.state);
  find(".amount").textContent = (production ? "批量 " : "") + row.quantity + " " + unit;
  find(".link-muted").onclick = () => details(row);
  find(".link-muted").setAttribute("aria-label", "详情 " + row.id);
  const star = find(".switch-icon");
  star.setAttribute("aria-label", "关注 " + row.id);
  const update = () => {
    star.classList.toggle("active", stars.has(row.id));
    star.setAttribute("aria-pressed", stars.has(row.id));
  };
  update();
  star.onclick = () => {
    if (!stars.delete(row.id)) stars.add(row.id);
    update();
    if (view === "star") render();
  };
  const linked = mountModule(find(".module"), row, "card");
  find(".actions").append(...buttons(row, linked));
  return fragment.firstElementChild;
}

// Keep rows and their controls mounted during clock-only updates. Search
// runs against the precomputed business text, not the DOM or whole response.
const rowsByID = new Map();
const lanes = new Map();
function updateRows(data) {
  const ids = new Set();
  let changed = false;
  for (const row of data.records || []) {
    ids.add(row.id);
    const signature = JSON.stringify([row, progressFor(row), !data.receipts_remaining]);
    if (rowsByID.get(row.id)?.signature === signature) continue;
    const text = [row.id, stateName(row.state), ...describe(row),
      ...(row.next_actions || []).map(a => actionName(row,a)),
      ...Object.entries(row.fields || {}).flatMap(([k,v]) => [fieldName(k), v, valueName(v)])].join(" ").toLowerCase();
    rowsByID.set(row.id, {signature, text, row, element:card(row)});
    changed = true;
  }
  for (const id of rowsByID.keys()) {
    if (ids.has(id)) continue;
    rowsByID.delete(id);
    stars.delete(id);
    changed = true;
  }
  return changed;
}

function reconcile(parent, nodes) {
  const wanted = new Set(nodes);
  for (const child of Array.from(parent.children)) if (!wanted.has(child)) child.remove();
  nodes.forEach((el, i) => {
    if (el !== parent.children[i]) parent.insertBefore(el, parent.children[i] || null);
  });
}

function render() {
  const query = byID("search").value.trim().toLowerCase().split(/\s+/);
  for (const b of byID("stages").children) b.setAttribute("aria-pressed", b.dataset.state === selectedStage);
  const groups = columns.map(() => []);
  for (const row of snapshot?.records || []) {
    if (selectedStage && row.state !== selectedStage) continue;
    if (view === "active" && !row.next_actions?.length || view === "star" && !stars.has(row.id)) continue;
    if (view === "attention" && !attention(row)) continue;
    const cached = rowsByID.get(row.id);
    if (cached && query.every(word => cached.text.includes(word))) groups[lane(row)].push(cached.element);
  }
  const visible = [];
  columns.forEach((title, i) => {
    if (!title || selectedStage && lane({state:selectedStage}) !== i) return;
    if (!lanes.has(i)) {
      const section = byID("column").content.firstElementChild.cloneNode(true);
      lanes.set(i, {section, heading:section.querySelector("h2"), list:section.querySelector(".row-cards"),
        empty:node("div", "", "empty")});
    }
    const {section, heading, list, empty} = lanes.get(i);
    setText(heading, (selectedStage ? stateName(selectedStage) : title) + " · " + groups[i].length);
    if (!groups[i].length) {
      setText(empty, query[0] || view !== "all" ? "无匹配记录" : "暂无记录");
      groups[i].push(empty);
    }
    reconcile(list, groups[i]);
    visible.push(section);
  });
  reconcile(byID("board"), visible);
}
function mountModule(section, row, area) {
  appendAtomicView(section, row, edit, area);
  for (const el of section.querySelectorAll("[data-atom-field]")) {
    el.textContent = el.dataset.atomField === "state" ? stateName(row.state) : valueName(el.textContent);
  }
  const linked = new Set();
  for (const b of section.querySelectorAll("[data-atom-action]")) {
    const action = b.dataset.atomAction;
    if (!row.next_actions?.includes(action) || profile && !stepFor(row, action)) {
      b.remove();
      continue;
    }
    b.disabled = !snapshot.receipts_remaining;
    b.textContent = actionName(row, action);
    linked.add(action);
  }
  return linked;
}
function details(row) {
  if (busy || pending) return;
  const section = document.createElement("section");
  const linked = mountModule(section, row, "detail");
  const shown = new Set(Array.from(section.querySelectorAll("[data-atom-field]"), el => el.dataset.atomField));
  const dl = document.createElement("dl");
  for (const [k, v] of Object.entries(row.fields || {})) {
    if (shown.has("fields." + k)) continue;
    dl.append(node("dt", fieldName(k)), node("dd", valueName(v)));
  }
  const bar = node("div", "", "actions");
  bar.append(...buttons(row, linked));
  openPanel(row.id, node("p", stateName(row.state) + " · " + row.quantity + unit + " · v" + row.revision),
    section, factsPanel(row), recordLinks(row), dl, bar, button("查看办理记录", () => historyFor(row.id)));
}
