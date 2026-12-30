// Industry workflows for the embedded task board.

const byID = id => document.getElementById(id);
const resource = document.documentElement.dataset.canonical;
const titles = {
  "factory-production-output": "工厂产量与质检", "machining-jobs": "机加工工单",
  "electronics-boards": "电路板生产", "automotive-sequence": "整车装配",
  "logistics-shipment-batches": "物流调度", "coldchain-consignment": "冷链运输",
  "hospitality-room-inventory": "客房调度", "hospitality-service-desk": "酒店服务工单",
  "gov-service-requests": "民生服务工单"
};
const rooms = resource === "hospitality-room-inventory";
const tickets = ["gov-service-requests", "hospitality-service-desk"].includes(resource);
const freight = ["logistics-shipment-batches", "coldchain-consignment"].includes(resource);
const production = ["factory-production-output","machining-jobs","electronics-boards","automotive-sequence"].includes(resource);
const unit = profile?.unit || (rooms ? "晚" : tickets ? "单" : "件");
const columns = profile ? profileColumns() : rooms ? ["预订与候补", "在住与清洁", "已结束"] :
  tickets ? ["待分派", "办理与回访", "已关闭"] :
  freight ? ["调度与装车", "运输与交接", "已签收或退回"] :
  ["检验与返工", "入库与发货", "已发货或报废"];
const actions = {
  create: creation?.label || (rooms ? "预订客房" : tickets ? "新建工单" : freight ? "新建运单" : "登记批次"),
  inspect: "质检", rework: "完成返工", reinspect: "复检", stock: "入库", ship: "发货",
  allocate: "配车", depart: "发车", handover: "交接", sign: "签收", exception: "登记异常",
  resolve: freight ? "处理异常" : "解决工单", assign: rooms ? "分房" : "分派",
  checkin: "入住", extend: "续住一晚", checkout: "退房", clean: "完成清洁", cancel: "取消预订",
  escalate: "转专席", followup: "回访结单", reopen: "重新排队",
  workspace_create: "新建共享空间", workspace_open: "继续办理", workspace_leave: "离开共享空间"
};
const terms = {
  produced:"待检验", needs_rework:"待返工", reworked:"待复检", graded:"待入库", stocked:"在库",
  shipped:"已发货", scrapped:"报废", queued:freight ? "待配车" : "排队中", allocated:"已配车",
  in_transit:"在途", handed_over:"已交接", signed:"已签收", exception:"运输异常", returned:"已退回",
  waiting:"候补", reserved:"已预订", assigned:rooms ? "已分房" : "已分派", occupied:"在住",
  dirty:"待清洁", ready:"已清洁", cancelled:"已取消", escalated:"专席办理", resolved:"待回访", closed:"已结束",
  delay:"延误", damage:"货损", blocked:"道路受阻", resume:"恢复运输", return:"整单退回",
  standard:"标准间", suite:"套房", normal:"普通", urgent:"紧急", specialist:"专席", intake:"受理组",
  yes:"是", true:"是", false:"否", overdue:"已超时", on_time:"按时", paused:"暂停",
  late:"延迟", on_schedule:"正常", motor:"电机", shaft:"传动轴", board:"电路板", vehicle:"整车"
};
const captions = {
  dispatch_ref:"出库关联号", ship_qty:"本次发货", part:"分单",
  product:"产品", line:"生产线", first_pass:"一次合格", defects:"缺陷数", recovered:"返工合格",
  scrap:"报废", on_hand:"现存", shipped:"已发货", slots:"仓位", free_slots:"剩余仓位", flagged:"预警数量",
  vehicle:"车辆", route:"线路", capacity:"容量", loaded:"装载", signed:"签收", returned:"退回",
  free_v1:"V1 余量", free_v2:"V2 余量", free_v3:"V3 余量", reason:"异常原因", decision:"处理结果",
  paused_at:"中断阶段", eta_tick:"预计到达时刻", eta_status:"到达进度",
  room_type:"房型", room:"房号", nightly_cny:"每晚（元）", quote_cny:"总价（元）", stay_status:"入住进度",
  reserved:"已预订", available:"可预订", waiting:"候补", assigned:"已分房", occupied:"在住", dirty:"待清洁",
  priority:"优先级", agent:"坐席", team:"组别", sla:"办理时效", queue_position:"排队位置",
  free_agents:"空闲坐席", specialist_free:"专席空闲", reopened:"已重开", assigned_tick:"分派时刻",
  resolved_tick:"解决时刻", due_tick:"到期时刻", scene_version:"场景版本", arrival_tick:"到达时刻",
  assigned_version:"分派场景", resolved_version:"解决场景", pulse:"事件", backlog:"积压量"
};
const errors = {
  workspace_unavailable:"续办码无效或空间已过期。", workspace_changed:"工作区已切换，请核对后重新操作。",
  workspace_limit:"共享空间已满。", workspace_disabled:"当前不支持续办。", workspace_attached:"已进入共享空间。",
  record_not_found:"记录已不在当前场景中。", session_limit:"会话数量已达上限。", receipt_limit:"回执额度已用完。",
  record_limit:"记录数量已达上限。", revision_conflict:"记录已被更新，请重新核对。", state_conflict:"当前状态已变化。",
  storage_full:"仓位不足，请先发货。", vehicle_full:"车辆余量不足，请重新配车。", return_required:"货损只允许退回。",
  capacity_exceeded:profile ? "可用额度不足，请减少本次数量或先处理占用中的记录。" :
    rooms ? "房型已满，请检查可用房量。" : "暂无空闲坐席，请稍后再试。",
  invalid_quantity:"数量超出允许范围，请核对当前余量。", invalid_count:"数量不得超过批量或初检缺陷数。",
  invalid_fields:"请核对必填项、数量合计和单据中已登记的值。", invalid_range:"请核对下限、当前值和上限的关系。",
  serial_conflict:"序号段已占用，请选择未使用的连续序号段。",
  ledger_conflict:"共享账本正在更新。", request_conflict:"请求编号冲突，请核对操作记录。"
};
const panel = byID("panel");
const body = byID("body");
const stars = new Set();
let snapshot, pending, busy = false, view = "all", selectedStage = "";
byID("title").textContent = profile?.name || titles[resource];
document.title = byID("title").textContent + " · 隔离模拟";
byID("create").textContent = "＋ " + actions.create;

function node(tag, text, cls) {
  const el = document.createElement(tag);
  el.textContent = text;
  if (cls) el.className = cls;
  return el;
}
function button(label, click) {
  const b = node("button", label);
  b.type = "button";
  b.onclick = click;
  return b;
}
function notice(text, error = false) {
  byID("feedback").textContent = text;
  byID("feedback").classList.toggle("error", error);
  byID("changes").replaceChildren();
}
function openPanel(title, ...children) {
  byID("heading").textContent = title;
  body.replaceChildren(...children);
  if (!panel.open) panel.showModal();
  panel.scrollTop = 0;
  (body.querySelector("input, select, button") || byID("close")).focus();
}
byID("close").onclick = () => panel.close();
panel.onclose = () => { if (!panel.open) body.replaceChildren(); };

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
  if (freight) return [f.route, f.vehicle, terms[f.reason] || terms[f.eta_status],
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
    b.disabled = Boolean(pending);
    return b;
  });
}
function card(row) {
  const fragment = byID("task").content.cloneNode(true);
  const find = s => fragment.querySelector(s);
  find("h3").textContent = describe(row).filter(Boolean).join(" · ");
  find(".identifier").textContent = row.id + "  /  v" + row.revision;
  if (profile) renderFacts(find(".facts"), row);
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
  return fragment;
}
function render() {
  const query = byID("search").value.trim().toLowerCase();
  for (const b of byID("stages").children) b.setAttribute("aria-pressed", b.dataset.state === selectedStage);
  const groups = columns.map(() => []);
  for (const row of snapshot?.records || []) {
    if (selectedStage && row.state !== selectedStage) continue;
    if (view === "active" && !row.next_actions?.length || view === "star" && !stars.has(row.id)) continue;
    const text = [row.id, stateName(row.state), ...describe(row), ...Object.values(row.fields)].join(" ");
    if (text.toLowerCase().includes(query)) groups[lane(row)].push(row);
  }
  byID("board").replaceChildren(...columns.flatMap((title, i) => {
    if (!title || selectedStage && profileLane(selectedStage) !== i) return [];
    const section = byID("column").content.cloneNode(true);
    section.querySelector("h2").textContent = title + " · " + groups[i].length;
    const list = section.querySelector(".row-cards");
    list.append(...groups[i].map(card));
    if (!groups[i].length) list.append(node("div", query || view !== "all" ? "无匹配记录" : "暂无记录", "empty"));
    return section;
  }));
}
function mountModule(section, row, area) {
  appendAtomicView(section, row, edit, area);
  for (const el of section.querySelectorAll("[data-atom-field]")) {
    el.textContent = el.dataset.atomField === "state" ? stateName(row.state) : valueName(el.textContent);
  }
  const linked = new Set();
  for (const b of section.querySelectorAll("[data-atom-action]")) {
    const action = b.dataset.atomAction;
    b.textContent = actionName(row, action);
    linked.add(action);
  }
  return linked;
}
function details(row) {
  const section = document.createElement("section");
  const linked = mountModule(section, row, "detail");
  const shown = new Set(Array.from(section.querySelectorAll("[data-atom-field]"), el => el.dataset.atomField));
  const dl = document.createElement("dl");
  for (const [k, v] of Object.entries(row.fields)) {
    if (shown.has("fields." + k)) continue;
    dl.append(node("dt", fieldName(k)), node("dd", valueName(v)));
  }
  const bar = node("div", "", "actions");
  bar.append(...buttons(row, linked));
  openPanel(row.id, node("p", stateName(row.state) + " · " + row.quantity + unit + " · v" + row.revision),
    section, recordLinks(row), dl, bar, button("查看办理记录", () => historyFor(row.id)));
}

function edit(row, action, rejected, message) {
  if (busy || pending || !snapshot?.workspace_version) return;
  const step = stepFor(row, action);
  if ((profile && !step) || (row && !row.next_actions?.includes(action))) return;
  const title = actionName(row, action);
  const cmd = {action, workspace_version: snapshot.workspace_version};
  if (row) Object.assign(cmd, {id: row.id, revision: row.revision});
  const form = document.createElement("form");
  const fields = new Map();
  function field(key, label, options, max, min = 1) {
    const wrap = node("label", label);
    const control = document.createElement(options ? "select" : "input");
    control.required = true;
    if (options) {
      for (const [value, caption] of options) control.add(new Option(caption, value));
    } else {
      control.type = "number";
      control.min = min;
      control.max = max;
      control.value = min;
      wrap.append("（" + min + "–" + max + "）");
    }
    control.name = key;
    const saved = key === "quantity" ? rejected?.quantity : rejected?.fields?.[key];
    if (saved != null) control.value = saved;
    fields.set(key, control);
    wrap.append(control);
    form.append(wrap);
    return control;
  }
  const f = row?.fields;
  if (message) {
    const note = node("p", message, "correction");
    note.setAttribute("role", "alert");
    form.append(note);
  }
  if (row) form.append(node("p", row.id + " · " + stateName(row.state) + " · " + row.quantity + unit + " · v" + row.revision));
  if (profile) {
    fillProfileForm(form, field, row, step);
  } else if (action === "create") {
    if (tickets) {
      cmd.quantity = 1;
      field("priority", "优先级", [["normal","普通"],["urgent","紧急"]]);
    } else {
      if (rooms) field("room_type", "房型", [["standard","标准间"],["suite","套房"]]);
      field("quantity", rooms ? "入住晚数" : freight ? "托运件数" : "批次数量", null, rooms ? 7 : freight ? 60 : 200);
    }
  } else if (action === "inspect") {
    field("defects", "检出缺陷数", null, row.quantity, 0);
  } else if (action === "reinspect") {
    field("recovered", "返工合格数，余量报废", null, f.defects, 0);
  } else if (action === "ship") {
    field("quantity", "本次发货数", null, f.on_hand);
  } else if (action === "allocate") {
    field("vehicle", "选择车辆", [1,2,3].map(i => ["V" + i, "V" + i + " · 余量 " + f["free_v" + i] + " / " + i * 20]));
  } else if (action === "exception") {
    field("reason", "异常原因", [["delay","延误"],["damage","货损"],["blocked","道路受阻"]]);
  } else if (action === "resolve" && freight) {
    field("decision", "处理方式", f.reason === "damage" ? [["return","货损，整单退回"]] :
      [["resume","恢复运输"],["return","整单退回"]]);
  }
  const submit = node("button", "确认" + title, "btn btn-primary");
  const consent = environmentChoice(form);
  form.append(submit);
  form.onsubmit = e => {
    e.preventDefault();
    if (busy || pending) return;
    cmd.request_id = Array.from(crypto.getRandomValues(new Uint8Array(16)), n => n.toString(16).padStart(2,"0")).join("");
    for (const [key, input] of fields) {
      if (key === "quantity") cmd.quantity = input.valueAsNumber;
      else (cmd.fields ??= {})[key] = input.type === "number" ? String(input.valueAsNumber) : input.value;
    }
    write(cmd, consent);
  };
  openPanel(title, form);
}
function workspace() {
  if (busy || pending) return;
  const health = snapshot.workspace_health;
  const mode = health?.backend === "postgres" ? "PostgreSQL 共享账本" :
    health?.backend === "sqlite" ? "SQLite 本机账本" : "共享账本";
  const ttl = health?.ttl_hours ? " · 创建后 " + health.ttl_hours + " 小时内有效" : "";
  const availability = health?.state === "full" ? " · 空间已满，仅可续办" :
    health?.state === "unavailable" ? " · 暂不可用，请稍后刷新" : "";
  const status = node("p", mode + ttl + availability, "decision");
  const send = (action, args = {}) => write({action, workspace_version:snapshot.workspace_version, ...args});
  if (snapshot.workspace_shared) {
    openPanel("共享空间", status, node("p", "离开后需使用原续办码才能再次进入。"),
      button("确认离开", () => send("workspace_leave")));
    return;
  }
  const form = document.createElement("form");
  const label = node("label", "输入本次演练签发的续办码");
  const input = document.createElement("input");
  input.autocomplete = "off";
  input.spellcheck = false;
  input.required = true;
  input.pattern = "sf1[.][A-Za-z0-9_\\-]{32}";
  input.maxLength = 36;
  label.append(input);
  const resume = node("button", actions.workspace_open, "btn btn-primary");
  const create = button("创建空白共享空间", () => send("workspace_create"));
  input.disabled = resume.disabled = health?.state === "unavailable";
  create.disabled = resume.disabled || health?.state === "full";
  form.append(label, resume);
  form.onsubmit = e => {
    e.preventDefault();
    send("workspace_open", {resume_code:input.value});
  };
  openPanel("共享空间续办", status, node("p", "进入后使用共享账本。当前临时记录不会合并到共享空间。"),
    node("p", "本地 SQLite 仅支持同机续办。跨主机需双方接入同一 PostgreSQL 账本、使用相同租户和演练范围，并已发布对应业务。"),
    form, node("hr", ""), create);
}

async function api(action, cmd) {
  const stop = new AbortController();
  const timer = setTimeout(() => stop.abort(), 12000);
  try {
    const options = {cache:"no-store", credentials:"same-origin", mode:"same-origin",
      redirect:"error", signal:stop.signal, headers:{Accept:"application/json"}};
    if (cmd) {
      options.method = "POST";
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(cmd);
    }
    const resp = await fetch(cmd ? location.pathname : "?action=" + action, options);
    const data = await resp.json();
    if (!resp.ok || data.simulated !== true || !data.workspace_version) {
      const err = new Error(errors[data.code] || "无法办理，请检查当前参数和服务状态。");
      err.code = data.code;
      err.retry = resp.ok || resp.status >= 500 || data.code === "ledger_conflict";
      if (data.code === "workspace_unavailable" && data.workspace_shared) err.space = data;
      throw err;
    }
    return data;
  } finally {
    clearTimeout(timer);
  }
}
function lock(on) {
  busy = on;
  byID("retry").hidden = byID("discard").hidden = !pending;
  byID("retry").disabled = byID("discard").disabled = on;
  byID("refresh").disabled = byID("history").disabled = on || Boolean(pending);
  byID("workspace").disabled = on || Boolean(pending);
  byID("create").disabled = on || Boolean(pending) || !snapshot?.workspace_version || !snapshot.receipts_remaining;
  byID("board").inert = Boolean(pending);
}
async function readBoard() {
  const data = await api("list");
  if (snapshot && snapshot.workspace_version !== data.workspace_version) {
    stars.clear();
    byID("search").value = "";
    selectedStage = "";
    if (!panel.open) byID("changes").replaceChildren();
    filter("all");
  }
  const changed = JSON.stringify(snapshot) !== JSON.stringify(data);
  snapshot = data;
  byID("workspace").hidden = !data.workspace_enabled;
  byID("workspace").textContent = data.workspace_shared ? "管理共享空间" : "共享空间续办";
  byID("space").textContent = data.workspace_shared ?
    (data.workspace_health?.backend === "sqlite" ? "本机共享空间" : "共享空间") : "临时空间";
  byID("summary").textContent = "模拟时刻 " + data.tick + " · " + (data.records?.length || 0) +
    " 条记录 · 剩余回执 " + data.receipts_remaining;
  if (changed) {
    showFlow(data);
    render();
  }
}
function failed(err) {
  notice(err.retry === undefined ? "连接中断，请刷新核对最新记录。" : err.message, true);
  if (err.space) {
    snapshot = err.space;
    stars.clear();
    byID("workspace").hidden = false;
    byID("workspace").textContent = "离开失效空间";
    byID("summary").textContent = "共享空间已失效";
    byID("flow").hidden = true;
    byID("board").replaceChildren();
  }
}
async function refresh(automatic = false) {
  if (busy || pending || panel.open) return;
  lock(true);
  try {
    await readBoard();
    if (!automatic || byID("feedback").dataset.refresh) notice(automatic ? "" : "已刷新");
    delete byID("feedback").dataset.refresh;
  } catch (err) {
    failed(err);
    byID("feedback").dataset.refresh = "yes";
  } finally { lock(false); }
}
async function write(cmd, consent) {
  if (busy || (pending && cmd !== pending)) return;
  panel.close();
  lock(true);
  notice("正在提交…");
  const before = cmd.id ? snapshot.records?.find(r => r.id === cmd.id) : null;
  let outcome, rejection, refreshed = false;
  try {
    // Keep only the business command for retries, never the optional declaration.
    outcome = await api(cmd.action, consent ? consent(cmd) : cmd);
    pending = null;
    if (outcome.resume_code) {
      openPanel("保存续办码", node("p", "仅本次显示，请妥善保存。SQLite 仅限同机，跨主机需同一 PostgreSQL 账本、租户和演练范围。"),
        node("output", outcome.resume_code));
    }
    const ref = outcome.record?.fields?.dispatch_ref;
    const after = outcome.record;
    notice((outcome.replayed ? "已取回原回执 · " : "已完成 · ") +
      (after ? after.id + " · " + transitionText(before, after, cmd.action) : actions[cmd.action]) +
      (cmd.action === "ship" && ref ? "。如已发布物流调度，请在同一空间搜索出库关联号 " + ref + " 继续配车。" : ""));
    if (after) {
      const diff = changes(before, after);
      if (diff.length) byID("changes").append(node("p", diff.join(" · ")));
      byID("changes").append(recordLinks(after));
    }
  } catch (err) {
    pending = cmd.request_id && err.retry !== false ? cmd : null;
    if (cmd.request_id && !pending && (err.code?.startsWith("invalid_") ||
      ["capacity_exceeded","serial_conflict","vehicle_full","storage_full","return_required","state_conflict"].includes(err.code))) {
      rejection = err.message;
      if (err.code === "capacity_exceeded" && cmd.fields?.slot && profile?.labels?.slot_limit) {
        rejection = "所选时段或总名额不足，请改选其他时段或释放预留。";
      }
      if (err.code === "state_conflict" && cmd.fields?.lane && cmd.fields?.start) {
        rejection = "该时段已有其他安排，请调整开始时刻或选择其他通道。";
      }
    }
    if (pending) notice("未能确认提交结果。请按原请求重试，或刷新后先核对操作记录。", true);
    else failed(err);
  }
  if (!pending) {
    try { await readBoard(); refreshed = true; }
    catch (err) {
      if (outcome) notice("提交已成功，暂时无法读取最新记录，请刷新。", true);
      else failed(err);
    }
  }
  lock(false);
  // A corrected submission is a new command. Never transfer a previous
  // consent, or bind a draft to another workspace or a later revision.
  if (rejection && refreshed && snapshot.workspace_version === cmd.workspace_version && snapshot.receipts_remaining) {
    const current = cmd.id ? snapshot.records?.find(r => r.id === cmd.id) : null;
    if (!cmd.id || current?.revision === cmd.revision) edit(current, cmd.action, cmd, rejection);
  }
}
async function historyFor(id) {
  if (busy || pending) return;
  lock(true);
  panel.close();
  try {
    const data = await api("history");
    if (data.workspace_version !== snapshot?.workspace_version) {
      notice(errors.workspace_changed, true);
      await readBoard();
      return;
    }
    const list = document.createElement("ol");
    const previous = new Map();
    for (const {sequence, action, record:r} of data.history || []) {
      if (id && r.id !== id) continue;
      const before = previous.get(r.id);
      previous.set(r.id, r);
      const item = node("li", "#" + sequence + " · " + transitionText(before, r, action));
      item.append(node("div", r.id + " · v" + r.revision + " · 模拟时刻 " + r.tick, "text-secondary"));
      const diff = changes(before, r);
      if (diff.length) item.append(node("div", diff.join(" · "), "delta"));
      list.prepend(item);
    }
    openPanel("操作记录", list.childElementCount ? list : node("p", "暂无操作记录"));
  } catch (err) { failed(err); }
  finally { lock(false); }
}
function filter(next) {
  view = next;
  selectedStage = "";
  for (const b of byID("filters").querySelectorAll("button")) {
    b.classList.toggle("active", b.dataset.view === view);
    b.setAttribute("aria-pressed", b.dataset.view === view);
  }
  render();
}
byID("create").onclick = () => edit(null, "create");
byID("history").onclick = () => historyFor();
byID("workspace").onclick = workspace;
byID("search").oninput = render;
byID("filters").onclick = e => { if (e.target.dataset.view) filter(e.target.dataset.view); };
byID("refresh").onclick = () => refresh();
byID("retry").onclick = () => write(pending);
byID("discard").onclick = () => { pending = null; refresh(); };
refresh(true);
setInterval(() => {
  if (!document.hidden && !byID("board").contains(document.activeElement)) refresh(true);
}, 15000);
