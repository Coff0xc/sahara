"use strict";
const byID = id => document.getElementById(id);
const dialog = byID("edit");
const resume = byID("resume-input");
const issued = byID("issued");
const quantity = byID("quantity");
const statusLine = byID("status");
const records = byID("records");
const labels = {
  create: "创建草稿", update: "调整数量", confirm: "确认订单", cancel: "取消订单",
  dispatch: "发运", receive: "签收", return: "退回余量", settle: "按实收结算",
  start: "开始维护", complete: "完成维护",
  workspace_create: "新建可续办空间", workspace_open: "继续原业务", workspace_leave: "解除续办"
};
const states = {
  draft: "草稿", confirmed: "已确认", cancelled: "已取消", dispatched: "已发运",
  partially_received: "部分签收", received: "已签收", returned: "余量已退回", settled: "已结算",
  in_progress: "维护中", completed: "维护完成"
};
const money = cents => "¥" + (cents / 100).toFixed(2);
const errors = {
  invalid_command: "请检查数量和订单后再提交。",
  order_not_found: "找不到该订单，请检查当前会话。",
  revision_conflict: "订单版本已变更，请核对最新数量后重新操作。",
  state_conflict: "订单状态已变更，请检查可用操作。",
  request_conflict: "请求编号发生冲突，请核对历史后重新操作。",
  insufficient_stock: "可用量不足，请降低数量后重试。",
  session_limit: "当前会话数已达上限，请稍后刷新。",
  order_limit: "当前空间订单已满，仍可处理已有订单。",
  receipt_limit: "可用回执不足。请按刷新后的可用动作办理，原请求仍能重放。",
  insufficient_transit: "签收数量超过在途数量，请核对后重试。",
  workspace_unavailable: "续办码无效或空间已过期，请核对演练和续办码。",
  workspace_limit: "续办空间已满，请稍后再试。",
  workspace_disabled: "当前演练未启用续办。",
  workspace_attached: "已经进入续办空间，请先解除续办。",
  workspace_detached: "已返回临时空间。",
  workspace_changed: "业务空间已切换，本次操作未提交。请核对当前空间。"
};
let version;
let view = "orders";
let busy = false;
let pending = null;

function node(tag, text, className) {
  const el = document.createElement(tag);
  el.textContent = text;
  if (className) el.className = className;
  return el;
}

function notice(message, error = false) {
  statusLine.textContent = message;
  statusLine.classList.toggle("error", error);
}

function actionButton(action, item, order) {
  const button = node("button", labels[action]);
  button.setAttribute("aria-label", labels[action] + " " + (order?.id || item.id));
  if (["cancel", "return"].includes(action)) button.className = "danger";
  else if (!["create", "update"].includes(action)) button.className = "primary";
  button.onclick = () => edit(action, item, order);
  return button;
}

function inventory(data) {
  const canCreate = data.next_actions.includes("create");
  const full = data.orders?.length >= 32;
  byID("capacity").textContent = "常规回执剩余 " + data.receipts_remaining + " / 128，含履约预留 " +
    data.receipts_reserved + " 个。" +
    (canCreate ? "" : "暂停新建，原请求可重放。");
  byID("inventory").replaceChildren(...data.items.map(item => {
    const row = document.createElement("tr");
    const title = row.insertCell();
    const name = item.name.replace(" / Conveyor inspection slots", " 输送带巡检").replace(" / Scanner maintenance slots", " 扫描仪维护");
    const detail = item.unit_price_cents ? money(item.unit_price_cents) : "维护中 " + item.in_progress;
    title.append(node("strong", item.id), node("small", name + " · " + detail));
    row.insertCell().textContent = item.available;
    row.insertCell().textContent = item.reserved;
    const button = actionButton("create", item);
    button.disabled = !canCreate || !item.available;
    if (button.disabled) {
      button.textContent = canCreate ? "暂无余量" : full ? "订单已满" : "回执不足";
      button.removeAttribute("aria-label");
    }
    row.insertCell().append(button);
    return row;
  }));
}

function shipment(order) {
  const line = node("div", "", "shipment");
  for (const [name, count] of [["已签收", order.received], ["在途", order.in_transit], ["退回", order.returned]]) {
    const label = node("span", name);
    label.append(node("b", count));
    line.append(label);
  }
  const settled = order.state === "settled";
  const amount = settled ? order.settled_cents : order.received * order.unit_price_cents;
  const total = node("span", settled ? "结算金额" : "实收金额");
  total.append(node("b", money(amount)));
  line.append(total);
  return line;
}

function renderEntries(entries, items) {
  const history = view === "history";
  byID("orders").setAttribute("aria-pressed", !history);
  byID("history").setAttribute("aria-pressed", history);
  records.replaceChildren();
  if (!entries.length) {
    const empty = node("div", "", "empty");
    empty.append(node("strong", history ? "暂无操作记录" : "还没有订单"),
      node("p", history ? "创建或修改订单后可在这里查看。" : "从库存中选择一项资源，创建第一笔草稿。"));
    records.append(empty);
  }
  for (const entry of entries.slice().reverse()) {
    const order = history ? entry.order : entry;
    const article = document.createElement("article");
    const head = node("div", "", "entry");
    if (history) head.append(node("span", "#" + entry.sequence + " " + labels[entry.action] + " × " + entry.quantity));
    head.append(node("strong", order.id), node("span", states[order.state], order.state));
    article.append(head, node("p", order.item + " × " + order.quantity + "　·　版本 " + order.revision));
    if (order.dispatched) article.append(shipment(order));
    if (!history) {
      const actions = node("div", "", "actions");
      const item = items.find(i => i.id === order.item);
      for (const action of ["cancel", "update", "confirm", "dispatch", "return", "receive", "settle", "start", "complete"]) {
        if (order.next_actions.includes(action)) actions.append(actionButton(action, item, order));
      }
      if (actions.childElementCount) article.append(actions);
    }
    records.append(article);
  }
}

function edit(action, item, order) {
  if (busy || pending) return;
  const editing = ["create", "update", "receive"].includes(action);
  const max = action === "receive" ? order.in_transit : Math.min(99, item.available + (order?.quantity || 0));
  const min = action === "receive" ? order.receive_min : 1;
  const hints = {
    create: "填写预留数量，限 1 至 " + max + " 的整数。",
    update: "填写调整后的总量，限 1 至 " + max + " 的整数。",
    confirm: "确认后将占用以上数量，不能再修改或取消。",
    cancel: "取消将释放以上预留数量，无法撤销。",
    dispatch: "一次发运全部货物。可否分批签收取决于发运后的可用回执。",
    receive: min > 1 ? "仅剩预留回执，请一次签收全部 " + max + " 件，或返回后退回余量。" :
      "剩余在途 " + max + " 件。本次最多签收 " + max + " 件。",
    return: "将剩余在途的 " + order?.in_transit + " 件全部退回库存，此后不能再签收。",
    start: "开始维护，名额将保留至维护完成。",
    complete: "确认完工并释放本次占用的全部维护名额。"
  };
  if (action === "settle") {
    hints.settle = "按实收 " + order.received + " 件 × " + money(order.unit_price_cents) +
      " 结算，共 " + money(order.received * order.unit_price_cents) + "。结算后不能更改。";
  }
  byID("quantity-label").textContent = action === "receive" ? "本次签收数量" : "预留数量";
  quantity.min = min;
  quantity.value = action === "update" ? order.quantity : min;
  quantity.max = max;
  const subject = (order ? order.id + " · " : "") + item.id + (order ? " × " + order.quantity : "");
  promptAction(action, subject, hints[action], editing, cmd => {
    cmd.request_id = Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-");
    if (order) Object.assign(cmd, {id: order.id, revision: order.revision});
    else cmd.item = item.id;
    if (editing) cmd.quantity = quantity.valueAsNumber;
  });
}

function promptAction(action, subject, hint, editing, fill) {
  byID("title").textContent = labels[action];
  byID("subject").textContent = subject;
  byID("editor").hidden = quantity.disabled = !editing;
  byID("resume").hidden = resume.disabled = action !== "workspace_open";
  byID("hint").textContent = hint;
  byID("submit").textContent = labels[action];
  byID("back").onclick = () => dialog.close();
  dialog.querySelector("form").onsubmit = event => {
    event.preventDefault();
    if (busy || pending) return;
    const cmd = {action, workspace_version: version};
    fill(cmd);
    resume.value = "";
    dialog.close();
    run("orders", cmd);
  };
  dialog.showModal();
  if (editing) quantity.select();
  if (!resume.disabled) resume.focus();
}

function spaceInfo(data) {
  version = data.workspace_version;
  const shared = data.workspace_shared;
  byID("mode").textContent = shared ? "可续办空间" : "临时空间";
  byID("lifetime").textContent = shared
    ? "创建后 24 小时内可凭续办码再次进入。"
    : "仅本次会话可见，有效期 15 分钟。";
  byID("spaces").hidden = !data.workspace_enabled;
  byID("new-space").hidden = byID("open-space").hidden = shared;
  byID("leave-space").hidden = !shared;
}

function changeSpace(action) {
  if (busy || pending) return;
  const leaving = action === "workspace_leave";
  const subject = leaving ? "返回本次会话的临时空间。"
    : "临时订单保留在本次会话中，解除续办后可返回。";
  const hints = {
    workspace_create: "创建空白空间，不转入临时订单。续办码仅显示一次，有效期 24 小时。",
    workspace_open: "仅填写本次演练签发的 36 位续办码。请勿输入真实账号或密码。",
    workspace_leave: "不会删除空间内的订单。请确认已留存续办码，再次进入时需要使用。"
  };
  promptAction(action, subject, hints[action], false, cmd => {
    if (action === "workspace_open") cmd.resume_code = resume.value;
  });
}

// No code in navigation, storage, automatic retries or a restored page.
dialog.onclose = () => { resume.value = ""; };
issued.onclose = () => { byID("issued-code").textContent = ""; };
byID("saved").onclick = () => issued.close();
window.addEventListener("pagehide", () => {
  resume.value = "";
  byID("issued-code").textContent = "";
  dialog.close();
  issued.close();
});
window.addEventListener("pageshow", event => { if (event.persisted) run("orders"); });

async function request(action, command) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 12000);
  try {
    const options = {
      mode: "same-origin", credentials: "same-origin", cache: "no-store",
      redirect: "error", signal: controller.signal, headers: {Accept: "application/json"}
    };
    if (command) {
      options.method = "POST";
      options.headers["Content-Type"] = "application/json";
      options.body = JSON.stringify(command);
    }
    const response = await fetch(command ? location.pathname : "?action=" + action, options);
    const result = await response.json().catch(() => null);
    if (!response.ok && response.status < 500) {
      const error = new Error();
      error.status = response.status;
      error.code = result?.code || result?.detail?.code;
      throw error;
    }
    if (!response.ok || !result?.workspace_version) throw new Error();
    return result;
  } finally {
    clearTimeout(timer);
  }
}

// Serial requests keep slow reads from replacing a newer receipt. Only a
// missing receipt retains a command for explicit retry with its original key.
async function run(target, command, returnFocus) {
  if (busy) return;
  busy = true;
  byID("refresh").disabled = true;
  byID("retry").hidden = true;
  const workspace = document.querySelector(".workspace");
  const spaces = byID("spaces");
  spaces.inert = workspace.inert = true;
  notice(command ? "正在提交…" : "正在刷新…");
  let message = "";
  let failed = false;
  let loaded = false;
  let canLeave = false;
  let focusOrder;
  let receiptVersion;
  try {
    if (command) {
      // Only business writes have an idempotency key. Never retry a switch
      // or issue a second code when delivery of the first one was uncertain.
      pending = command.request_id ? command : null;
      try {
        const result = await request("", command);
        receiptVersion = result.workspace_version;
        if (result.resume_code) {
          byID("issued-code").textContent = result.resume_code;
          issued.showModal();
        }
        focusOrder = result.order?.id;
        message = (focusOrder ? focusOrder + " · " : "") + labels[command.action] + "成功" +
          (result.replayed ? "（已核对原回执）" : "");
      } catch (error) {
        if (!error.status && pending) throw error;
        pending = null;
        if (error.status === 403 && error.code !== "workspace_disabled") throw error;
        failed = true;
        message = errors[error.code] || (error.status ? "提交被拒绝，请核对后重试。" :
          "未收到空间切换回执，请核对当前空间。若新建时未收到续办码，请先解除再新建。");
      } finally {
        delete command.resume_code;
      }
      pending = null;
    }
    const data = await request("list");
    spaceInfo(data);
    if (receiptVersion && receiptVersion !== version) {
      focusOrder = null;
      failed = true;
      message = "操作已在原空间完成。当前空间已切换，请核对后继续。";
    }
    if (data.code === "workspace_unavailable" && data.workspace_shared) {
      canLeave = true;
      notice("当前空间已过期或不可用，请解除续办并返回临时空间。", true);
      return;
    }
    if (data.code !== "ok") throw new Error();
    let entries = data.orders;
    if (target === "history") {
      const history = await request("history");
      if (history.workspace_version !== version || history.code !== "ok") throw new Error();
      entries = history.history;
    }
    view = target;
    inventory(data);
    renderEntries(entries || [], data.items);
    loaded = true;
    notice(message || (view === "history" ? "按操作顺序倒排，最多显示最近 64 条记录。" :
      "草稿预留资源，取消后释放。货物按实收结算，维护完工后归还名额。"), failed);
  } catch (error) {
    if (error.status === 403) {
      notice("会话无效或来源受限，请重新加载本页并允许同源 Cookie。", true);
      byID("refresh").onclick = () => location.reload();
      byID("refresh").textContent = "重新加载";
    } else if (pending) {
      notice("尚未收到回执。请重试原请求，避免重复提交。", true);
      byID("retry").hidden = false;
    } else {
      notice((message ? message + " " : "") + (errors[error.code] || "未能读取最新数据，请稍后刷新。"), true);
    }
  } finally {
    busy = false;
    workspace.inert = !loaded;
    spaces.inert = !loaded && !canLeave;
    if (!loaded && !pending) {
      records.replaceChildren();
      byID("inventory").replaceChildren();
      byID("capacity").textContent = "";
    }
    byID("refresh").disabled = !!pending;
    if (focusOrder && loaded) {
      const row = Array.from(records.children).find(el => el.querySelector("strong")?.textContent === focusOrder);
      if (row) {
        row.tabIndex = -1;
        row.focus({preventScroll: true});
        row.scrollIntoView({block: "nearest"});
      }
    } else if (command || !loaded) statusLine.focus();
    else if (returnFocus) returnFocus.focus({preventScroll: true});
  }
}

byID("new-space").onclick = () => changeSpace("workspace_create");
byID("open-space").onclick = () => changeSpace("workspace_open");
byID("leave-space").onclick = () => changeSpace("workspace_leave");
byID("retry").onclick = () => run("orders", pending);
byID("refresh").onclick = () => run(view, null, byID("refresh"));
byID("orders").onclick = () => run("orders", null, byID("orders"));
byID("history").onclick = () => run("history", null, byID("history"));
run("orders");
