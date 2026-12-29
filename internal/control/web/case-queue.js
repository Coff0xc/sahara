"use strict";

const caseQueue = {generation: 0, offset: 0, owner: "", status: "", pending: null, busy: false};
const queueActionLabels = {claim: "领取", assign: "转派", release: "释放", close: "结案", reopen: "重开"};
for (const [action, label] of Object.entries(queueActionLabels)) labels["case_assignment_" + action] = "案件" + label;

function clearCaseQueue() {
  caseQueue.generation++;
  Object.assign(caseQueue, {offset: 0, owner: "", status: "", pending: null, busy: false});
  const root = $("case-queue-content");
  if (root) { root.inert = false; root.replaceChildren(); }
}

function queueActive(generation, token) {
  return token && state.token === token && state.tab === "case-queue" && generation === caseQueue.generation;
}

function queueName(id) {
  if (!id) return "未分配";
  return id === "legacy:admin" ? "本地管理员（共享）" : id.replace(/^operator:/, "");
}

function queueSelect(title, id, choices, selected) {
  const label = node("label", title, "filter-label");
  const select = node("select");
  select.id = id;
  for (const [value, text] of choices) select.append(new Option(text, value));
  select.value = selected;
  label.append(select);
  return label;
}

function queuePager(page, total, change) {
  const row = node("div", undefined, "pagination operations-actions");
  const prev = actionButton("上一页", () => change(Math.max(0, page.offset - page.limit)));
  const next = actionButton("下一页", () => change(page.offset + page.limit));
  prev.disabled = !page.offset;
  next.disabled = page.offset + page.limit >= total;
  row.append(prev, node("span", "第 " + (1 + Math.floor(page.offset / page.limit)) + " 页，共 " + total + " 条"), next);
  return row;
}

async function loadCaseQueue() {
  const token = state.token;
  if (!token || state.tab !== "case-queue" || caseQueue.busy) return;
  const generation = ++caseQueue.generation;
  const root = $("case-queue-content");
  root.classList.add("panel");
  root.replaceChildren(node("p", "正在读取案件队列…"));
  const query = new URLSearchParams({offset: caseQueue.offset, limit: 12});
  if (caseQueue.status) query.set("status", caseQueue.status);
  if (caseQueue.owner.startsWith("@")) query.set("scope", caseQueue.owner.slice(1));
  else if (caseQueue.owner) query.set("owner", caseQueue.owner);
  try {
    const page = await json("/api/v1/case-queue?" + query);
    if (!queueActive(generation, token)) return;
    if (page.offset && !page.items.length) {
      caseQueue.offset = Math.max(0, Math.ceil(page.total / page.limit) - 1) * page.limit;
      return loadCaseQueue();
    }
    renderCaseQueue(root, page);
  } catch (error) {
    if (!queueActive(generation, token)) return;
    root.replaceChildren(node("p", error.message), actionButton("重试", loadCaseQueue));
  }
}

function renderCaseQueue(root, page) {
  const filters = node("div", undefined, "operations-actions");
  const owners = new Set([...page.owners, ...page.analysts]);
  if (caseQueue.owner && !caseQueue.owner.startsWith("@")) owners.add(caseQueue.owner);
  filters.append(queueSelect("负责人", "queue-owner", [
    ["", "全部负责人"], ["@mine", "我的案件"], ["@unassigned", "未分配"],
    ...Array.from(owners, id => [id, queueName(id)])
  ], caseQueue.owner));
  filters.append(queueSelect("处理状态", "queue-status", [
    ["", "全部状态"], ["open", "待处理"], ["closed", "已结案"]
  ], caseQueue.status));
  filters.addEventListener("change", () => {
    caseQueue.offset = 0;
    caseQueue.owner = $("queue-owner").value;
    caseQueue.status = $("queue-status").value;
    loadCaseQueue();
  });
  root.replaceChildren(filters, node("p", "按最近更新排序。结案只改变队列状态，重开后回到未分配。", "capability-note"));
  const list = node("div", undefined, "workflow-events");
  list.id = "queue-list";
  root.append(list);
  if (!page.items.length) list.append(node("p", "没有符合条件的案件。可从调查时间线中的事件打开案件。", "muted"));
  for (const item of page.items) {
    const card = node("article", undefined, "workflow-event");
    card.dataset.caseId = item.case_id;
    const active = item.status === "open";
    const inactive = item.owner && item.owner !== "legacy:admin" && !page.analysts.includes(item.owner);
    const heading = node("h4", "案件 " + item.case_id);
    const owner = queueName(item.owner) + (inactive ? "（账号不可用）" : "");
    const summary = node("p", ["负责人 " + owner, "分派版本 " + item.version,
      "证据修订 " + item.case_revision, fmtTime(item.updated_ms / 1000)].join(" · "), "capability-note workflow-provenance");
    summary.prepend(node("span", active ? "待处理" : "已结案", active ? "badge warn" : "badge good"), " ");
    const actions = node("div", undefined, "operations-actions");
    const history = node("div");
    history.hidden = true;
    const open = async includeCase => {
      const token = state.token;
      await openTab("workflow", {workflowSession: item.anchor_session});
      if (includeCase && state.token === token && state.tab === "workflow" && timeline.session === item.anchor_session) {
        await openInvestigationCase(item.anchor_event, item.case_id);
      }
    };
    actions.append(actionButton("查看案件", () => open(true)), actionButton("调查时间线", () => open(false)));
    const toggle = actionButton("变更历史", async () => {
      history.hidden = !history.hidden;
      toggle.setAttribute("aria-expanded", String(!history.hidden));
      if (!history.hidden) await queueHistory(history, item, 0);
    });
    toggle.setAttribute("aria-expanded", "false");
    actions.append(toggle);
    const change = (action, assignee = "") => changeCaseAssignment(item, action, assignee);
    if (active) {
      actions.append(item.owner ? actionButton("释放", () => change("release")) : actionButton("领取", () => change("claim")));
      const options = page.analysts.filter(id => id !== item.owner);
      if (options.length) {
        const target = node("select");
        target.setAttribute("aria-label", "选择接收案件的调查员");
        target.append(new Option("选择调查员", ""), ...options.map(id => new Option(id, id)));
        const assign = actionButton("转派", () => change("assign", target.value));
        assign.disabled = true;
        target.addEventListener("change", () => { assign.disabled = !target.value; });
        actions.append(target, assign);
      }
      actions.append(actionButton("结案", () => change("close")));
    } else {
      actions.append(actionButton("重开", () => change("reopen")));
    }
    actions.firstElementChild.classList.add("primary");
    card.append(heading, summary);
    if (!item.anchor_retained) card.append(node("p", "锚点已超出留存范围，可在案件中查看证据缺口。", "muted"));
    card.append(actions, history);
    list.append(card);
  }
  root.append(queuePager(page, page.total, offset => { caseQueue.offset = offset; return loadCaseQueue(); }));
}

async function queueHistory(root, item, offset) {
  const generation = caseQueue.generation, token = state.token;
  root.replaceChildren(node("p", "正在读取历史…"));
  try {
    const page = await json("/api/v1/cases/" + item.case_id + "/assignments?limit=10&offset=" + offset);
    if (!queueActive(generation, token)) return;
    root.replaceChildren();
    if (page.current.version !== item.version) {
      root.append(node("p", "案件已被更新，请刷新队列。"), actionButton("刷新队列", loadCaseQueue));
      return;
    }
    if (!page.items.length) root.append(node("p", "暂无变更。"));
    for (const row of page.items) {
      const text = ["版本 " + row.version, fmtTime(row.updated_ms / 1000), queueName(row.actor),
        queueActionLabels[row.action], "负责人 " + queueName(row.owner)].join(" · ");
      root.append(node("p", text, "capability-note workflow-provenance"));
    }
    if (item.version > page.limit) root.append(queuePager(page, item.version, next => queueHistory(root, item, next)));
  } catch (error) {
    if (queueActive(generation, token)) root.replaceChildren(node("p", error.message));
  }
}

async function changeCaseAssignment(item, action, assignee) {
  if (caseQueue.busy || !state.token || state.tab !== "case-queue") return;
  const generation = caseQueue.generation, token = state.token;
  const fingerprint = [item.case_id, item.version, action, assignee].join("/");
  if (caseQueue.pending?.fingerprint !== fingerprint) {
    const request = {operation_id: crypto.randomUUID(), action, expected_version: item.version, assignee};
    caseQueue.pending = {fingerprint, request};
  }
  const root = $("case-queue-content");
  caseQueue.busy = true;
  root.inert = true;
  try {
    await json("/api/v1/cases/" + item.case_id + "/assignments",
      {method: "POST", body: JSON.stringify(caseQueue.pending.request)});
    if (!queueActive(generation, token)) return;
    caseQueue.pending = null;
    notify("案件已" + queueActionLabels[action] + (assignee ? "给 " + assignee : "") + "。");
  } catch (error) {
    if (!queueActive(generation, token)) return;
    if (error.status === 409 || error.status === 422) {
      caseQueue.pending = null;
      notify(error.status === 409 ? "分派版本已变化，请核对最新队列再操作。" : "接收账号不可用，请重新选择有效的调查员。", true);
    } else {
      notify(error.message + " 若回执未确认，可重试相同操作。", true);
      return;
    }
  } finally {
    if (queueActive(generation, token)) {
      root.inert = false;
      caseQueue.busy = false;
    }
  }
  await loadCaseQueue();
}
