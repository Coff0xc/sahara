// Business calculations and linked progress use only admitted list facts.

const downstream = new Map();
function indexProgress(data) {
  downstream.clear();
  for (const p of data.progress || []) {
    const route = data.routes?.find(r => r.from === resource && r.to === p.target_resource);
    if (route) downstream.set(p.source_id, {route, p});
  }
}
function progressFor(row) { return downstream.get(row.id); }

function meter(parent, label, current, max) {
  if (!(max > 0 && current >= 0 && current <= max)) return;
  const bar = document.createElement("progress");
  bar.max = max;
  bar.value = current;
  bar.setAttribute("aria-label", label);
  parent.append(bar);
}
function renderProgress(parent, row) {
  const info = progressFor(row);
  if (!info) return;
  const {route, p} = info;
  const status = {pending:"待接收", accepted:"已接收", completed:"已完成", partial:"部分完成",
    mixed:"分项结算", exception:"异常", returned:"已退回"}[p.status];
  const values = ["接收 " + p.accepted, "完成 " + p.completed, "待办 " + p.remaining];
  if (p.exception) values.push("待办中异常 " + p.exception);
  if (p.closed_exception) values.push("终止隔离 " + p.closed_exception);
  if (p.returned) values.push("已退回 " + p.returned);
  parent.append(node("strong", route.name + " · " + status + " · " + p.quantity + (route.unit || "")));
  meter(parent, "下游完成量", p.completed, p.quantity);
  parent.append(node("div", values.join(" · ")));
}
function attention(row) {
  const f = row.fields || {};
  if (row.state === "intake_hold") return f.review_issue + (row.next_actions?.includes("resolve") ? " · 可纠正" : " · 仅可终止");
  if (row.state === "intake_review") return f.review_status === "已纠正" ? "已纠正 · 等待再次复核" : "请核对进件数量";
  if (f.sla === "overdue" || f.stay_status === "checkout_due") return terms[f.sla] || terms[f.stay_status];
  if (row.state === "exception" && freight) return ["damage","temperature"].includes(f.reason) ? "仅可退回余件" : "运输中断";
  if (progressFor(row)?.p.exception) return "下游有未处理异常";
  if (["needs_rework","discrepancy","deficient","frozen","stalled","paused","missed"].includes(row.state) ||
    row.next_actions?.includes("reinspect")) return stateName(row.state) + " · 请核对处置条件";
  return "";
}

function slotInfo(slot, skip) {
  const held = (snapshot.records || []).filter(r => r.fields?.slot === slot && ["booked","arrived","paused"].includes(r.state));
  const limit = Number(held[0]?.fields.slot_limit ?? creation.max);
  const others = held.filter(r => r.id !== skip);
  const used = others.reduce((total, r) => total + r.quantity - Number(r.fields.processed || 0), 0);
  const tables = resource === "hospitality-restaurant-seating" ?
    Math.floor(limit / 4) - others.reduce((total,r) => total + Math.ceil(r.quantity / 4), 0) : null;
  return {free:Math.max(0, limit - used), limit, held, tables};
}

function pickRecords(title, rows) {
  if (busy || pending || stale) return;
  const list = node("div", "", "pick-list");
  for (const r of rows) {
    const row = rowsByID.get(r.id)?.row;
    if (row) list.append(button([row.id, stateName(row.state), row.quantity + unit, attention(row)]
      .filter(Boolean).join(" · "), () => details(row)));
  }
  openPanel(title, list);
}

function showInsights(data) {
  const rows = data.records || [];
  const cells = [];
  function group(name, caption, records, used, capacity) {
    const b = button("", () => pickRecords(name, records));
    b.disabled = !records.length;
    b.append(node("strong", name), node("span", caption));
    meter(b, name + "占用", used, capacity);
    cells.push(b);
  }
  const first = rows[0]?.fields;
  if (profile?.labels?.slot_limit) {
    const slots = profile.steps.flatMap(s => s.fields?.find(f => f.key === "slot")?.options || []);
    for (const slot of new Set(slots)) {
      const {free, limit, held, tables} = slotInfo(slot);
      if (tables != null) group(slot, "余 " + tables + " 桌 · 每桌 4 人", held, limit/4 - tables, limit/4);
      else group(slot, "余 " + free + " / " + limit + unit, held, limit - free, limit);
    }
  } else if (profile?.labels?.lane && profile.labels.finish) {
    const schedule = rows.filter(r => ["booked","in_use","paused"].includes(r.state)).sort((a,b) => a.fields.start - b.fields.start);
    for (const lane of new Set(schedule.map(r => r.fields.lane))) {
      const entries = schedule.filter(r => r.fields.lane === lane);
      group(lane, entries.map(r => r.fields.start + "–" + r.fields.finish + "时").join(" · "), entries);
    }
  } else if (freight && first?.free_v1 != null) {
    for (const i of [1,2,3]) {
      const vehicle = "V" + i, free = Number(first["free_v" + i]);
      const cargo = rows.filter(r => r.fields.vehicle === vehicle && Number(r.fields.loaded) > 0);
      const loaded = cargo.reduce((total,r) => total + Number(r.fields.loaded), 0);
      const closed = cargo.some(r => r.state !== "allocated");
      group(vehicle, closed ? "已封车 · 载有 " + loaded + unit : "可装 " + free + " / " + i * 20 + unit, cargo, loaded, i * 20);
    }
  } else if (rooms) {
    for (const type of ["standard","suite"]) {
      const matches = rows.filter(r => r.fields?.room_type === type);
      const f = matches[0]?.fields;
      if (f) group(terms[type], "可订 " + f.available + " · 在住 " + f.occupied + " · 待清洁 " + f.dirty, matches);
    }
  } else if (production && first?.free_slots != null) {
    const stock = rows.filter(r => Number(r.fields.on_hand) > 0);
    group("仓位", "可用 " + first.free_slots + " / " + first.slots, stock, first.slots - first.free_slots, first.slots);
    for (const k of ["first_stock","repaired_stock"]) {
      const batches = stock.filter(r => Number(r.fields[k]) > 0);
      if (batches.length) group(fieldName(k), batches.reduce((n,r) => n + Number(r.fields[k]), 0) + unit, batches);
    }
  } else if (tickets && first) {
    const queue = rows.filter(r => r.state === "queued").sort((a,b) => a.fields.queue_position - b.fields.queue_position);
    if (queue.length) group("受理队列", queue.length + " 单 · 空闲坐席 " + first.free_agents, queue);
    group("专席", first.specialist_free === "true" ? "可转入" : "办理中", rows.filter(r => r.state === "escalated"));
    if (first.crew_free != null) group("现场班组", first.crew_free === "true" ? "可派出" : "已派出", rows.filter(r => r.state === "onsite"));
  } else if (profile?.labels?.copy_total) {
    const batches = rows.filter(r => Number(r.fields.copy_total) > 0);
    const total = batches.reduce((n,r) => n + Number(r.fields.copy_total), 0);
    const present = r => Number(r.fields.present ?? r.fields.stored_copies ?? 0);
    const stored = batches.reduce((n,r) => n + present(r), 0);
    if (total) group("实存副本", stored + " / " + total + " 份", batches, stored, total);
    const missing = batches.filter(r => r.state !== "copying" && present(r) < Number(r.fields.copy_total));
    if (missing.length) group("待补清单", missing.length + " 批", missing);
  } else if (["retail-stock-movement","wms"].includes(resource)) {
    const byZone = new Map();
    for (const r of rows) {
      if (!["held","discrepancy"].includes(r.state)) continue;
      const key = r.fields.zone + " · " + r.fields.sku;
      if (!byZone.has(key)) byZone.set(key, []);
      byZone.get(key).push(r);
    }
    for (const [key, batches] of byZone) {
      const held = batches.reduce((n,r) => n + r.quantity - Number(r.fields.processed || 0), 0);
      const usable = batches.reduce((n,r) => n + Number(r.fields.usable ?? r.quantity - Number(r.fields.processed || 0)), 0);
      group(key, "实存 " + usable + " / 预留 " + held + unit, batches, usable, held);
    }
  } else if (portions?.length) {
    for (const step of portions) {
      const active = rows.filter(r => r.state === step.from && r.next_actions?.includes(step.action) && stepFor(r, step.action) === step);
      if (!active.length) continue;
      const total = active.reduce((n,r) => n + r.quantity, 0);
      const done = active.reduce((n,r) => n + Number(r.fields.processed || 0), 0);
      group(step.label, "已办 " + done + " / " + total + unit, active, done, total);
    }
  }
  const review = rows.filter(r => ["intake_review","intake_hold"].includes(r.state));
  if (review.length) group("场景进件", review.length + " 条待核或隔离", review);
  byID("insights").replaceChildren(...cells);
}

function factsPanel(row) {
  const area = node("div", "", "facts-panel");
  const f = row.fields || {};
  if (Number(f.scene_version) > 0 && row.id.startsWith("SIM-")) {
    const facts = ["场景 " + f.scene_version, f.arrival_tick != null && "第 " + f.arrival_tick + " 刻进件",
      f.demand != null && "需求 " + f.demand, f.backlog != null && "积压 " + f.backlog, f.review_status];
    area.append(node("strong", facts.filter(Boolean).join(" · ")));
    const choices = (creation?.fields || []).filter(field => field.options?.length && f[field.key] != null);
    if (choices.length) area.append(node("div", choices.map(field => field.label + " " + f[field.key]).join(" · ")));
  }
  renderProgress(area, row);
  return area;
}

// Use the same operands shown in the record. No form mutation here can
// introduce a command field or permit an action withheld by the server.
function enhanceDecision(form, fields, row, action, rejected) {
  if (!row) return;
  const f = row.fields || {};
  const n = key => fields.get(key)?.valueAsNumber;
  const read = key => fields.get(key)?.value;
  const result = node("div", "", "decision estimate");
  result.setAttribute("aria-live", "polite");
  form.append(result);
  if (fields.has("verified_qty") && !rejected) fields.get("verified_qty").value = "";
  function preview() {
    const notes = [], estimates = [];
    const estimate = text => estimates.push(text);
    function requireAmount(key, amount, exact = false) {
      const input = fields.get(key);
      if (!input || !Number.isInteger(amount)) return;
      const message = fieldName(key) + (exact ? "须为 " : "不得超过 ") + amount;
      input.setCustomValidity((exact ? n(key) !== amount : n(key) > amount) ? message : "");
      notes.push(message);
    }
    if (row.state === "intake_review") {
      requireAmount("verified_qty", row.quantity, true);
      if (fields.has("review_issue")) notes.push("隔离后暂停办理。严重异常只能终止进件。");
    } else if (row.state === "intake_hold") {
      notes.push(f.review_issue + (action === "cancel" ? " · 终止后无法恢复。" : " · 纠正后仍需按量复核。"));
    } else if (production) {
      if (action === "inspect") estimate("一次合格 " + (row.quantity - n("defects")) + unit);
      if (action === "reinspect") estimate("报废 " + (f.defects - n("recovered")) + unit);
      if (action === "stock") {
        const stock = row.quantity - f.scrap;
        const slots = resource === "machining-jobs" && row.flow_version ? Math.ceil(stock / 12) * 12 : stock;
        notes.push("入库 " + stock + unit + " · 需 " + slots + " 个仓位 · 可用 " + f.free_slots);
      }
      if (action === "ship") {
        const qty = n("quantity");
        estimate("余库 " + (f.on_hand - qty) + unit + " · 分 " + Math.ceil(qty / 60) + " 单托运");
        if (f.first_stock != null) estimate("其中一次合格 " + Math.min(qty, f.first_stock) + " · 返工合格 " + Math.max(0, qty - f.first_stock));
      }
    } else if (freight) {
      if (action === "allocate") {
        const free = Number(f["free_" + read("vehicle").toLowerCase()]);
        const invalid = free < row.quantity;
        fields.get("vehicle").setCustomValidity(invalid ? "车辆不可用或余量不足，请重新配车。" : "");
        notes.push(invalid ? "车辆不可用或余量不足。" : "配车后可再装 " + (free - row.quantity) + unit);
      }
      if (action === "sign") estimate("累计签收 " + (+f.signed + n("quantity")) + unit + " · 未签 " + (f.loaded - n("quantity")) + unit);
      if (action === "resolve" && read("decision") === "return") notes.push("保留已签 " + f.signed + unit + " · 退回 " + f.loaded + unit);
      if (["temperature","damage"].includes(read("reason"))) notes.push("此类异常仅允许退回未签货件。");
    } else if (rooms && action === "extend") {
      notes.push("续住后共 " + (row.quantity + 1) + " 晚 · 合计 ¥" + (+f.quote_cny + +f.nightly_cny));
    } else if (profile) {
      requireAmount("residual", Number(f.repair_qty ?? f.defects));
      requireAmount("accepted_qty", Number(f.accepted), true);
      requireAmount("counted_qty", row.quantity - Number(f.processed || 0), true);
      requireAmount("returned_qty", Number(f.loose), true);
      requireAmount("second_grade", Number(f.split_qty ?? n("split_qty")));
      requireAmount("rejected_qty", Number(f.recovery_qty));
      if (fields.has("rejected_qty") && f.split_qty != null && f.recovery_qty != null) {
        const usable = Number(f.split_qty) + Number(f.recovery_qty) - n("rejected_qty");
        estimate("可用 " + usable + unit + " · 废弃 " + (row.quantity - usable) + unit);
      }
      requireAmount("exclude_time", Number(f.duration) - 1);
      requireAmount("missing_points", row.quantity - 1);
      for (const key of ["recovery_qty","loss_qty","retry_ok"]) requireAmount(key, Number(f.balance));
      if (profile.labels.slot_limit) {
        requireAmount("leaving", Number(f.present) - 1);
        requireAmount("elapsed", row.quantity - 1);
      }
      if (["retail-stock-movement","wms","retail-pickup-orders"].includes(resource)) {
        const left = row.quantity - Number(f.processed || 0);
        requireAmount("short", left);
        requireAmount("recount", left, true);
        requireAmount("replaced", Number(f.short), true);
        if (fields.has("short")) estimate("可用 " + (left - n("short")) + unit);
      }
      if (f.physical != null) requireAmount("recount", Number(f.physical), true);
      if (f.copy_total != null) {
        requireAmount("lost_copies", Number(f.stored_copies));
        requireAmount("replacement", Number(f.copy_gap));
        requireAmount("absent", Number(f.stored_copies));
        requireAmount("recovered", Number(f.absent));
        const change = n("replacement") || -n("lost_copies") || n("quantity") * f.copies || 0;
        const missing = n("absent") ?? Number(f.absent || 0) - (n("recovered") || 0);
        const after = Number(f.stored_copies || 0) + change - missing;
        estimate("预计实存 " + after + " / " + f.copy_total + " 份 · 保留量 " + after * f.retention_days + " 份·日");
      }
    }
    const invalid = Array.from(fields.values()).some(el => !el.validity.valid);
    if (!invalid) notes.push(...estimates);
    result.textContent = notes.join(" · ");
  }
  form.addEventListener("input", preview);
  preview();
}
