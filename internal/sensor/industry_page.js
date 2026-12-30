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
const unit = profile?.unit || (rooms ? "晚" : tickets ? "单" : resource === "coldchain-consignment" ? "批" : "件");
const columns = profile ? profileColumns() : rooms ? ["预订与候补", "在住与清洁", "已结束"] :
  tickets ? ["待分派", "办理与回访", "已关闭"] :
  freight ? ["调度与装车", "运输与交接", "已签收或退回"] :
  ["检验与返工", "入库与发货", "已发货或报废"];
const actions = {
  create: creation?.label || (rooms ? "预订客房" : tickets ? "新建工单" : freight ? "新建运单" : "登记批次"),
  inspect: "质检", rework: rooms ? "更换房间" : "完成返工", reinspect: "复检", stock: "入库", ship: "发货",
  allocate: "配车", depart: tickets ? "派往现场" : "发车", handover: tickets ? "转交坐席" : "交接",
  sign: "签收", exception: "登记异常",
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
  delay:"延误", damage:"货损", temperature:"温区异常", blocked:"道路受阻", resume:"恢复运输", return:"退回余件",
  onsite:"现场办理", field:"现场班组",
  standard:"标准间", suite:"套房", normal:"普通", urgent:"紧急", specialist:"专席", intake:"受理组",
  yes:"是", true:"是", false:"否", overdue:"已超时", on_time:"按时", paused:"暂停",
  late:"延迟", on_schedule:"正常", motor:"电机", shaft:"传动轴", board:"电路板", vehicle:"整车",
  checkout_due:"应退房", parcel:"包裹", crate:"箱", chilled_lot:"冷链批次"
};
const captions = {
  first_stock:"一次合格在库", repaired_stock:"返工合格在库", previous_room:"原房号", previous_agent:"原坐席",
  trays:"占用托盘", panels:"拼板数", placements:"贴装点数", motors:"电机数", brackets:"支架数", joint_checks:"连接检查数",
  demand:"需求量", review_status:"复核状态", review_issue:"隔离原因", review_remedy:"处置措施", verified_qty:"实核数量",
  dispatch_ref:"出库关联号", ship_qty:"本次发货", part:"分单", unit:"单位", occupancy_pct:"入住率（%）",
  checkin_tick:"入住时刻", checkout_tick:"退房时刻", checkout_version:"退房场景",
  product:"产品", line:"生产线", first_pass:"一次合格", defects:"缺陷数", recovered:"返工合格",
  scrap:"报废", on_hand:"现存", shipped:"已发货", slots:"仓位", free_slots:"剩余仓位", flagged:"预警数量",
  vehicle:"车辆", route:"线路", capacity:"容量", loaded:"装载", signed:"签收", returned:"退回",
  free_v1:"V1 余量", free_v2:"V2 余量", free_v3:"V3 余量", reason:"异常原因", decision:"处理结果",
  paused_at:"中断阶段", eta_tick:"预计到达时刻", eta_status:"到达进度",
  room_type:"房型", room:"房号", nightly_cny:"每晚（元）", quote_cny:"总价（元）", stay_status:"入住进度",
  reserved:"已预订", available:"可预订", waiting:"候补", assigned:"已分房", occupied:"在住", dirty:"待清洁",
  priority:"优先级", agent:"坐席", team:"组别", sla:"办理时效", queue_position:"排队位置",
  free_agents:"空闲坐席", specialist_free:"专席空闲", crew_free:"现场班组空闲", reopened:"已重开", assigned_tick:"分派时刻",
  resolved_tick:"解决时刻", due_tick:"到期时刻", scene_version:"场景版本", arrival_tick:"到达时刻",
  assigned_version:"分派场景", resolved_version:"解决场景", pulse:"事件", backlog:"积压量"
};
const errors = {
  workspace_unavailable:"续办码无效或空间已过期。", workspace_changed:"工作区已切换，请核对后重新操作。",
  workspace_limit:"共享空间已满。", workspace_disabled:"当前不支持续办。", workspace_attached:"已进入共享空间。",
  record_not_found:"记录已不在当前场景中。", session_limit:"会话数量已达上限。", receipt_limit:"回执额度已用完。",
  record_limit:"记录数量已达上限。", revision_conflict:"记录已被更新，请重新核对。", state_conflict:"当前状态已变化。",
  storage_full:"仓位不足，请先发货。", vehicle_full:"车辆余量不足，请重新配车。", return_required:"本次异常只允许退回余件。",
  capacity_exceeded:production ? "复检工位已占用，请先处理待复检批次。" : profile ? "可用额度不足，请减少本次数量或先处理占用中的记录。" :
    rooms ? "房型已满，请检查可用房量。" : "暂无空闲坐席，请稍后再试。",
  invalid_quantity:"数量超出允许范围，请核对当前余量。", invalid_count:"请核对登记数、实核量和未处理余量。",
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
function setText(el, text) {
  if (el.textContent !== text) el.textContent = text;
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
panel.onclose = () => {
  if (!panel.open) {
    body.replaceChildren();
    scheduleRead();
  }
};

function edit(row, action, rejected, message) {
  if (busy || pending || stale || !snapshot?.workspace_version || !snapshot.receipts_remaining) return;
  if (row && rowsByID.get(row.id)?.row !== row) return;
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
      field("quantity", rooms ? "入住晚数" : freight ? "托运数量 · " + unit : "批次数量", null, rooms ? 7 : freight ? 60 : 200);
    }
  } else if (action === "inspect") {
    field("defects", "检出缺陷数", null, row.quantity, 0);
  } else if (action === "reinspect") {
    field("recovered", "返工合格数，余量报废", null, f.defects, 0);
  } else if (action === "ship") {
    field("quantity", "本次发货数", null, f.on_hand);
  } else if (action === "allocate") {
    field("vehicle", "选择车辆", [1,2,3].map(i => ["V" + i, "V" + i + " · 余量 " + f["free_v" + i] + " / " + i * 20]));
  } else if (action === "sign" && freight) {
    const qty = field("quantity", "本次签收", null, f.loaded);
    if (!rejected) qty.value = f.loaded;
  } else if (action === "exception") {
    const reasons = [["delay","延误"],["damage","货损"],["blocked","道路受阻"]];
    if (resource === "coldchain-consignment") reasons.push(["temperature","温区异常"]);
    field("reason", "异常原因", reasons);
  } else if (action === "resolve" && freight) {
    const choices = [["return","退回剩余货件"]];
    if (!["damage","temperature"].includes(f.reason)) choices.unshift(["resume","恢复运输"]);
    field("decision", "处理方式", choices);
  }
  enhanceDecision(form, fields, row, action, rejected);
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
let searchFrame;
function queueSearch(event) {
  if (event.isComposing) return;
  cancelAnimationFrame(searchFrame);
  searchFrame = requestAnimationFrame(render);
}
byID("search").oninput = queueSearch;
byID("search").oncompositionend = queueSearch;
byID("filters").onclick = e => { if (e.target.dataset.view) filter(e.target.dataset.view); };
byID("refresh").onclick = () => refresh();
byID("retry").onclick = () => write(pending);
byID("discard").onclick = reviewPending;
document.addEventListener("visibilitychange", () => {
  if (document.hidden) clearTimeout(timerID);
  else refresh(true);
});
window.addEventListener("beforeunload", event => {
  if (pending || writing) {
    event.preventDefault();
    event.returnValue = true;
  }
});
refresh(true);
