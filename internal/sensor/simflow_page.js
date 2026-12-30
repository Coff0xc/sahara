"use strict";
const byID = id => document.getElementById(id);
const dialog = document.querySelector("dialog");
const quantity = byID("quantity");
const statusLine = byID("status");
const records = byID("records");
const labels = {create: "创建草稿", update: "调整数量", confirm: "确认订单", cancel: "取消订单"};
const states = {draft: "草稿", confirmed: "已确认", cancelled: "已取消"};
const errors = {
  invalid_command: "请检查数量和订单后再提交。",
  order_not_found: "找不到该订单，请检查当前会话。",
  revision_conflict: "订单版本已变更，请核对最新数量后重新操作。",
  state_conflict: "订单状态已变更，仅草稿可以操作。",
  request_conflict: "请求编号发生冲突，请核对历史后重新操作。",
  insufficient_stock: "可用量不足，请降低数量后重试。",
  session_limit: "当前会话数已达上限，请稍后刷新。",
  order_limit: "本次会话订单已满，仍可处理已有草稿。",
  receipt_limit: "本次会话已达操作上限，仍可查看记录。"
};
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
  const button = node("button", labels[action], action === "cancel" ? "danger" : "");
  button.setAttribute("aria-label", labels[action] + " " + (order?.id || item.id));
  if (action === "confirm") button.className = "primary";
  button.onclick = () => edit(action, item, order);
  return button;
}

function inventory(data) {
  const canCreate = data.next_actions.includes("create");
  byID("inventory").replaceChildren(...data.items.map(item => {
    const row = document.createElement("tr");
    const title = row.insertCell();
    const name = item.name.replace("Conveyor inspection slots", "输送带巡检").replace("Scanner maintenance slots", "扫描仪维护");
    title.append(node("strong", item.id), node("small", name));
    row.insertCell().textContent = item.available;
    row.insertCell().textContent = item.reserved;
    const button = actionButton("create", item);
    button.disabled = !canCreate || !item.available;
    if (button.disabled) {
      button.textContent = canCreate ? "暂无余量" : "订单已满";
      button.removeAttribute("aria-label");
    }
    row.insertCell().append(button);
    return row;
  }));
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
    if (history) head.append(node("span", "#" + entry.sequence + " " + labels[entry.action]));
    head.append(node("strong", order.id), node("span", states[order.state], order.state));
    article.append(head, node("p", order.item + " × " + order.quantity + "　·　版本 " + order.revision));
    if (!history && order.state === "draft") {
      const actions = node("div", "", "actions");
      const item = items.find(i => i.id === order.item);
      for (const action of ["cancel", "update", "confirm"]) {
        if (order.next_actions.includes(action)) actions.append(actionButton(action, item, order));
      }
      article.append(actions);
    }
    records.append(article);
  }
}

function edit(action, item, order) {
  if (busy || pending) return;
  const editing = action === "create" || action === "update";
  const max = Math.min(99, item.available + (order?.quantity || 0));
  byID("title").textContent = labels[action];
  byID("subject").textContent = (order ? order.id + " · " : "") + item.id + (order ? " × " + order.quantity : "");
  byID("editor").hidden = quantity.disabled = !editing;
  quantity.value = order?.quantity || 1;
  quantity.max = max;
  byID("hint").textContent = editing ? "填写预留总量，限 1 至 " + max + " 的整数。" :
    action === "confirm" ? "确认将扣减以上预留数量，订单无法再修改或取消。" : "取消将释放以上预留数量，订单无法再修改。";
  byID("submit").textContent = labels[action];
  byID("back").onclick = () => dialog.close();
  dialog.querySelector("form").onsubmit = event => {
    event.preventDefault();
    if (busy || pending) return;
    const cmd = {action, request_id: Array.from(crypto.getRandomValues(new Uint32Array(4))).join("-")};
    if (order) Object.assign(cmd, {id: order.id, revision: order.revision});
    else cmd.item = item.id;
    if (editing) cmd.quantity = quantity.valueAsNumber;
    dialog.close();
    run("orders", cmd);
  };
  dialog.showModal();
  if (editing) quantity.select();
}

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
    if (!response.ok || result?.code !== "ok") throw new Error();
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
  workspace.inert = true;
  notice(command ? "正在提交…" : "正在刷新…");
  let message = "";
  let failed = false;
  let loaded = false;
  try {
    if (command) {
      pending = command;
      try {
        const result = await request("", command);
        message = result.order.id + " · " + labels[command.action] + "成功" + (result.replayed ? "（已核对原回执）" : "");
      } catch (error) {
        if (!error.status) throw error;
        pending = null;
        if (error.status === 403) throw error;
        failed = true;
        message = errors[error.code] || "提交被拒绝，请核对订单后重试。";
      }
      pending = null;
    }
    const data = await request("list");
    const entries = target === "history" ? (await request("history")).history : data.orders;
    view = target;
    inventory(data);
    renderEntries(entries || [], data.items);
    loaded = true;
    notice(message || (view === "history" ? "按操作顺序倒排，最多显示最近 64 条记录。" : ""), failed);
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
    byID("refresh").disabled = !!pending;
    if (command || !loaded) statusLine.focus();
    else if (returnFocus) returnFocus.focus({preventScroll: true});
  }
}

byID("retry").onclick = () => run("orders", pending);
byID("refresh").onclick = () => run(view, null, byID("refresh"));
byID("orders").onclick = () => run("orders", null, byID("orders"));
byID("history").onclick = () => run("history", null, byID("history"));
run("orders");
