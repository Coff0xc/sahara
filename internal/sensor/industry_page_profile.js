// The page embeds a single compiled recipe as inert data. Labels are never
// selectors or markup. A step only describes how to submit a server-offered action.
const profile = JSON.parse(document.documentElement.dataset.profile);
const creation = profile?.steps.find(step => step.action === "create");
const stageKeys = profile ? [...new Set(profile.steps.map(step => step.to).filter(s => !s.startsWith("intake_")))] : [];
const working = new Set(profile?.steps.map(step => step.from));
const portions = profile?.steps.filter(step => step.partial);

function stepFor(row, action) {
  if (!profile) return null;
  return profile.steps.find(step => step.from === (row?.state || "") && step.action === action &&
    Object.entries(step.when || {}).every(([key, value]) => row?.fields?.[key] === value));
}

function actionName(row, action) {
  return stepFor(row, action)?.label || actions[action];
}

function stateName(state) {
  return (profile ? profile.states[state] : terms[state]) || state;
}

function fieldName(key) {
  return profile?.labels?.[key] || captions[key] || key;
}

function valueName(v) {
  const source = snapshot?.routes?.find(edge => edge.from === v);
  if (source) return source.name;
  return !profile && Object.hasOwn(terms, v) ? terms[v] : v;
}

function profileColumns() {
  // Use exact state names, including alternative outcomes. Only combine
  // states when a long workflow would leave a row of very narrow columns.
  const groups = [[], [], []];
  for (const state of stageKeys) groups[profileLane(state)].push(stateName(state));
  return groups.map((group,i) => group.length > 2 ? [profile.object, "处理中", "已结束"][i] :
    group.join(" / ") || ["待核对","异常隔离","已结束"][i]);
}

function profileLane(state) {
  return state === creation.to || state === "intake_review" ? 0 : working.has(state) ? 1 : 2;
}

function fillProfileForm(form, field, row, step) {
  const f = row?.fields || {};
  const summary = node("div", "", "decision");
  const progress = node("div", "", "text-secondary");
  summary.append(node("strong", profile.object), progress);
  form.append(summary);
  let amount;
  if (step.max > 0) {
    const max = step.partial ? Math.min(step.max, Number(f.remaining ?? row.quantity)) : step.max;
    amount = field("quantity", (step.partial ? "本次" : "") + "数量 · " + profile.unit, null, max, step.min);
  }
  const controls = new Map();
  for (const rule of step.fields || []) {
    let max = rule.max;
    if (row && rule.key === "defects") max = Math.min(max, row.quantity);
    if (rule.key === "residual" && f.defects != null) max = Math.min(max, Number(f.defects));
    if (row && profile.resource === "supply-returns" && ["restock","isolated"].includes(rule.key)) {
      max = Math.min(max, row.quantity);
    }
    controls.set(rule.key, field(rule.key, rule.label, rule.options?.length ? rule.options.map(v => [v, v]) : null, max, rule.min));
  }
  function preview() {
    const parts = [];
    const qty = amount?.valueAsNumber;
    const remaining = step.partial ? Number(f.remaining ?? row.quantity) - qty : 0;
    const to = step.partial && remaining > 0 ? step.from : step.to;
    if (row) parts.push(stateName(row.state));
    parts.push(stateName(to));
    progress.textContent = "预计 " + (row?.state === to ? "保持" + stateName(to) : parts.join(" → "));
    if (step.partial && amount.validity.valid) {
      progress.append(" · 尚余 " + remaining + profile.unit);
    } else if (step.partial) {
      progress.textContent = "请核对本次办理数量";
    }
    const available = f.available ?? snapshot.records?.[0]?.fields?.available;
    if (available != null && profile.reserved?.includes(step.to)) {
      progress.append(" · 总可用量 " + available + profile.unit);
    }
    const note = text => progress.append(node("div", text));
    const number = key => controls.get(key)?.valueAsNumber;
    if (row && profile.resource === "supply-returns" && controls.has("restock") && controls.has("isolated")) {
      const sum = number("restock") + number("isolated");
      const valid = sum === row.quantity;
      const message = "归库和隔离合计须为 " + row.quantity + profile.unit;
      controls.get("isolated").setCustomValidity(valid ? "" : message);
      note((Number.isFinite(sum) ? "已分拣 " + sum + " / " + row.quantity + profile.unit : "请填写两项数量") +
        (valid ? "，已核对。" : "，" + message + "。"));
    }
    if (row && controls.has("slot") && profile.labels?.slot_limit) {
      const slot = controls.get("slot").value;
      const {free, limit, tables} = slotInfo(slot, row.id);
      const reason = step.action === "assign" && slot === f.slot ? "请改选其他场次。" :
        free < row.quantity || tables != null && Math.ceil(row.quantity / 4) > tables ? "该场次余量不足。" : "";
      controls.get("slot").setCustomValidity(reason);
      note((tables != null ? slot + "可订 " + tables + " 桌，本单需 " + Math.ceil(row.quantity / 4) + " 桌" :
        slot + "可用 " + free + " / " + limit + profile.unit) + (reason ? "，" + reason : ""));
    }
    if (row && controls.has("lane") && profile.labels.finish) {
      const lane = controls.get("lane").value;
      const start = number("start") ?? Number(f.start), end = start + row.quantity;
      const occupied = snapshot.records?.some(r => r.id !== row.id && ["booked","in_use","paused"].includes(r.state) &&
        r.fields.lane === lane && start < Number(r.fields.finish) && Number(r.fields.start) < end);
      const reason = end > 24 ? "结束不得晚于 24 时。" : occupied ? "该时段已被占用。" :
        step.action !== "assign" && lane === f.lane && start === Number(f.start) ? "请更改资源或时段。" : "";
      (controls.get("start") || controls.get("lane")).setCustomValidity(reason);
      if (Number.isFinite(start)) note(start + " 时至 " + end + " 时" + (reason ? "，" + reason : ""));
    }
    if (row && controls.get("defects")?.validity.valid) note("初检合格 " + (row.quantity - number("defects")) + profile.unit);
    if (row && Number.isFinite(number("copies")) && controls.has("retention_days")) {
      const total = row.quantity * number("copies");
      note("共需存放 " + total + " 份副本" + (Number.isFinite(number("retention_days")) ?
        " · 保留量 " + total * number("retention_days") + " 份·日" : ""));
    }
    if (Number.isFinite(number("gross") - number("tare"))) {
      const net = number("gross") - number("tare");
      note(net > 0 ? "净重 " + net : "毛重须大于皮重。");
    }
    if (number("low") > number("high")) note("下限不能高于上限。");
  }
  form.addEventListener("input", preview);
  preview();
}

function describeProfile(row) {
  const f = row.fields || {};
  const names = (creation.fields || []).map(rule => f[rule.key]).filter(Boolean);
  return [profile.object, ...names.slice(0, 2)];
}

function renderFacts(container, row) {
  const f = row.fields || {};
  const values = [];
  if (f.source_id) values.push("来自 " + f.source_id);
  const partial = portions.find(s => s.from === row.state && stepFor(row, s.action) === s) ||
    (f.processed != null && portions.find(s => s.to === row.state));
  if (partial) {
    const done = Number(f.processed || 0);
    const bar = document.createElement("progress");
    bar.max = row.quantity;
    bar.value = done;
    bar.setAttribute("aria-label", partial.label);
    container.append(bar);
    values.push(partial.label + " " + done + " / " + row.quantity + profile.unit);
  }
  const inputs = new Set(creation.fields?.map(rule => rule.key));
  const extra = Object.entries(f).filter(([key]) => !inputs.has(key) && profile.labels?.[key] &&
    !["source_id","source_resource","processed","remaining","capacity","available","demand","arrival_tick","scene_version","backlog"].includes(key));
  for (const [key, value] of extra.slice(0,2)) values.push(fieldName(key) + " " + value);
  if (values.length) container.append(node("div", values.join(" · ")));
}

function relatedLink(route, text) {
  // Only the same-origin published path from the list response is eligible.
  // Never put document numbers, workspace identifiers or codes in the URL.
  const a = node("a", text);
  if (/^\/[a-z0-9_./-]+$/.test(route.path) && !route.path.startsWith("//") && !route.path.split("/").includes("..")) {
    a.href = route.path;
    a.referrerPolicy = "no-referrer";
  }
  return a;
}

function showFlow(data) {
  byID("flow").hidden = false;
  const object = profile?.object || (rooms ? "客房状态" : tickets ? "坐席调度" : freight ? "车辆调度" : "批次与库存");
  setText(byID("object"), object + " · " + unit);
  const f = data.records?.find(r => r.fields?.capacity != null)?.fields;
  setText(byID("capacity"), !profile ? "" : f?.available != null ?
    "当前可用 " + f.available + " / " + f.capacity + " " + unit : "基础容量 " + profile.capacity + " " + unit);
  const stages = byID("stages");
  const counts = new Map(stageKeys.map(state => [state,0]));
  for (const r of data.records || []) counts.set(r.state, (counts.get(r.state) || 0) + 1);
  if (!counts.has(selectedStage)) selectedStage = "";
  const existing = new Map(Array.from(stages.children, b => [b.dataset.state,b]));
  const buttons = [];
  for (const [state,count] of counts) {
    const b = existing.get(state) || button("", () => {
      selectedStage = selectedStage === state ? "" : state;
      render();
    });
    setText(b, stateName(state) + " · " + count);
    b.dataset.state = state;
    buttons.push(b);
  }
  reconcile(stages, buttons);
  showInsights(data);
  const routes = byID("routes");
  routes.replaceChildren();
  for (const route of data.routes || []) {
    const outgoing = route.from === resource;
    routes.append(relatedLink(route, (outgoing ? "后续 · " : "来源 · ") + route.name));
  }
}

function recordLinks(row) {
  const links = node("div", "", "related");
  const f = row.fields || {};
  for (const route of snapshot.routes || []) {
    const incoming = route.from === f.source_resource && route.to === resource && f.source_id;
    const outgoing = route.from === resource && (route.state ? route.state === row.state : f.dispatch_ref);
    if (!incoming && !outgoing) continue;
    const ref = incoming || (!route.state ? f.dispatch_ref : row.id);
    const a = relatedLink(route, (incoming ? "查看来源 · " : route.label + " → ") + route.name);
    if (!a.href) continue;
    const result = node("div", "", "link-results");
    result.setAttribute("role", "status");
    const published = () => snapshot?.routes?.some(r => r.path === route.path && r.from === route.from && r.to === route.to);
    const lookup = button(incoming ? "回查上游" : "回查下游", async () => {
      if (busy || stale || pending || !published()) {
        result.textContent = "请先刷新并核对发布状态。";
        return;
      }
      const version = snapshot.workspace_version;
      lookup.disabled = true;
      result.textContent = "查询中…";
      try {
        const list = await api("list", null, route.path);
        if (version !== snapshot?.workspace_version || version !== list.workspace_version ||
          !published()) throw new Error();
        const matches = list.records?.filter(r => incoming ? r.resource === route.from && r.id === ref :
          r.resource === route.to && (route.state ? r.fields?.source_resource === resource && r.fields.source_id === ref :
            r.fields?.dispatch_ref === ref));
        result.replaceChildren();
        for (const r of matches || []) {
          result.append(node("div", r.id + " · v" + r.revision + " · 数量 " + r.quantity +
            (incoming ? "" : route.unit || "") + (r.next_actions?.length ? " · 可续办" : " · 暂无操作")));
        }
        if (!matches?.length) result.textContent = "本次未查到关联记录，请核对空间和进度。";
      } catch {
        result.textContent = "暂时无法回查，请刷新并核对发布范围与工作区。";
      } finally { lookup.disabled = false; }
    });
    links.append(a, node("small", "关联编号 " + ref), lookup, result);
  }
  return links;
}

// A persisted receipt stores the resulting record. Compare adjacent records
// with the same ID, never the currently visible projection of another row.
function transitionText(before, after, action) {
  const review = after.fields?.review_revision === String(after.revision);
  const step = stepFor(before, action) || profile?.steps.find(s =>
    s.action === action && (!review || s.from.startsWith("intake_")) &&
    (s.to === after.state || s.partial && s.from === after.state));
  const from = before?.state || step?.from;
  const transition = (from && from !== after.state ? stateName(from) + " → " : "") + stateName(after.state);
  return (step?.label || actions[action]) + " · " + transition;
}

function changes(before, after) {
  const result = [];
  if (!before || before.quantity !== after.quantity) {
    result.push((before ? before.quantity + " → " : "") + after.quantity + unit);
  }
  for (const [key, value] of Object.entries(after.fields || {})) {
    const old = before?.fields?.[key];
    if (old === value || ["capacity","available","scene_version","arrival_tick","backlog","demand"].includes(key)) continue;
    result.push(fieldName(key) + " " + (old == null ? "" : valueName(old) + " → ") + valueName(value));
  }
  return result;
}
