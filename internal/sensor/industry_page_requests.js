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

async function api(action, cmd, path = "") {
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
    const resp = await fetch(cmd ? location.pathname : path + "?action=" + action, options);
    const data = await resp.json();
    if (!resp.ok || data.simulated !== true || !data.workspace_version) {
      const err = new Error(errors[data.code] || "无法办理，请检查当前参数和服务状态。");
      err.code = data.code;
      err.retry = resp.ok || resp.status >= 500 || resp.status === 408 || resp.status === 429 && data.simulated !== true ||
        !data.code || data.code === "ledger_conflict";
      err.confirmed = data.simulated === true && data.workspace_version === cmd?.workspace_version;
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
  byID("board").inert = Boolean(pending || stale);
  byID("insights").inert = Boolean(pending || stale);
  byID("create").disabled ||= stale;
  byID("workspace").disabled ||= stale && !snapshot?.workspace_shared;
}
let lastFlow = "", lastRoutes = "", idleReads = 0, timerID, stale = true, writing = false;
function clearBoard() {
  snapshot = undefined;
  rowsByID.clear();
  downstream.clear();
  lanes.clear();
  stars.clear();
  lastFlow = lastRoutes = "";
  selectedStage = "";
  byID("search").value = "";
  byID("changes").replaceChildren();
  byID("flow").hidden = true;
  filter("all");
}

async function readBoard(changingSpace = false) {
  const data = await api("list");
  const routes = JSON.stringify(data.routes || []);
  if (snapshot && snapshot.workspace_version !== data.workspace_version) {
    clearBoard();
    if (!changingSpace) notice(errors.workspace_changed);
  } else if (lastRoutes && lastRoutes !== routes) {
    // A withdrawn source must disappear from receipt links too.
    byID("changes").replaceChildren();
  }
  const orderChanged = (data.records || []).some((r, i) => r.id !== snapshot?.records?.[i]?.id);
  const flowKey = JSON.stringify([data.workspace_health, data.receipts_remaining]);
  const flowChanged = lastFlow !== flowKey || lastRoutes !== routes;
  lastRoutes = routes;
  lastFlow = flowKey;
  snapshot = data;
  indexProgress(data);
  stale = false;
  byID("workspace").hidden = !data.workspace_enabled;
  setText(byID("workspace"), data.workspace_shared ? "管理共享空间" : "共享空间续办");
  setText(byID("space"), data.workspace_shared ?
    (data.workspace_health?.backend === "sqlite" ? "本机共享空间" : "共享空间") : "临时空间");
  setText(byID("summary"), "模拟时刻 " + data.tick + " · " + (data.records?.length || 0) +
    " 条记录 · 剩余回执 " + data.receipts_remaining);
  if (updateRows(data) || flowChanged || orderChanged) {
    idleReads = 0;
    showFlow(data);
    render();
  } else idleReads = Math.min(2, idleReads + 1);
}
function failed(err) {
  notice(err.retry === undefined ? "连接中断，请刷新核对最新记录。" : err.message, true);
  if (err.space) {
    clearBoard();
    snapshot = err.space;
    byID("workspace").hidden = false;
    byID("workspace").textContent = "离开失效空间";
    byID("summary").textContent = "共享空间已失效";
    byID("flow").hidden = true;
    byID("board").replaceChildren();
  }
}
async function refresh(automatic = false) {
  if (busy || pending || panel.open || automatic && document.hidden) return;
  lock(true);
  try {
    await readBoard();
    if (byID("feedback").dataset.refresh || !automatic && !byID("changes").childElementCount) notice(automatic ? "" : "已刷新");
    delete byID("feedback").dataset.refresh;
  } catch (err) {
    stale = true;
    idleReads = Math.min(2, idleReads + 1);
    failed(err);
    byID("feedback").dataset.refresh = "yes";
  } finally { lock(false); scheduleRead(); }
}
function scheduleRead() {
  clearTimeout(timerID);
  if (document.hidden || pending || busy || panel.open) return;
  timerID = setTimeout(() => refresh(true), 15000 * (2 ** idleReads));
}

// A missing reply is not a rejection. Hold the original command and ID
// until we get an authoritative result, even if another tab has moved on.
function reviewPending() {
  if (!pending || busy) return;
  const cmd = pending;
  const detail = [cmd.id, cmd.quantity && cmd.quantity + unit,
    ...Object.entries(cmd.fields || {}).map(([k,v]) => fieldName(k) + " " + valueName(v))].filter(Boolean);
  openPanel("未确认的提交", node("p", detail.join(" · ")),
    node("p", "结果尚未确认。按原编号重试可取回已提交的回执。放弃后请先检查操作记录，再决定是否重新办理。"),
    button("按原编号重试", () => write(cmd)),
    button("确认放弃重试并刷新", () => {
      pending = null;
      panel.close();
      refresh();
    }));
}

async function write(cmd, consent) {
  if (busy || (pending && cmd !== pending)) return;
  writing = Boolean(cmd.request_id);
  panel.close();
  lock(true);
  notice("正在提交…");
  const before = cmd.id ? snapshot.records?.find(r => r.id === cmd.id) : null;
  let outcome, rejection, refreshed = false;
  idleReads = 0;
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
    }
  } catch (err) {
    pending = cmd.request_id && (err.retry !== false || pending && !err.confirmed) ? cmd : null;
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
    if (pending) notice("未能确认提交结果。请按原请求重试，或选择核对结果。", true);
    else failed(err);
  }
  if (!pending) {
    try {
      await readBoard(Boolean(outcome) && cmd.action.startsWith("workspace_"));
      refreshed = true;
      if (outcome?.record && snapshot.workspace_version === cmd.workspace_version) {
        byID("changes").append(recordLinks(outcome.record));
      }
    }
    catch (err) {
      stale = true;
      if (outcome) {
        if (cmd.action.startsWith("workspace_")) clearBoard();
        notice("提交已成功，暂时无法读取最新记录，请刷新。", true);
      }
      else failed(err);
    }
  }
  lock(false);
  writing = false;
  scheduleRead();
  // A corrected submission is a new command. Never transfer a previous
  // consent, or bind a draft to another workspace or a later revision.
  if (rejection && refreshed && snapshot.workspace_version === cmd.workspace_version && snapshot.receipts_remaining) {
    const current = cmd.id ? rowsByID.get(cmd.id)?.row : null;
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
  finally { lock(false); scheduleRead(); }
}
