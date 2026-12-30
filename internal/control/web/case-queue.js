"use strict";

const queueStart = {offset:0, cursor:"", watermark:"", focus:""};
const queueDefaults = {...queueStart, limit:12, owner:"", status:"", reference:"", anchor:""};
const caseQueue = {...queueDefaults, generation:0, pending:null, busy:false};
const queueActionLabels = {claim: "领取", assign: "转派", release: "释放", close: "结案", reopen: "重开"};
for (const [action, label] of Object.entries(queueActionLabels)) labels["case_assignment_" + action] = "案件" + label;

function clearCaseQueue() {
  caseQueue.generation++;
  Object.assign(caseQueue, {pending:null, busy:false});
  if (!state.token) Object.assign(caseQueue,queueDefaults);
  const root = $("case-queue-content");
  if (root) { root.inert = false; root.replaceChildren(); }
}
document.addEventListener("sahara:clear-workflow",()=>{
  if(!state.token)clearCaseQueue();
});
window.addEventListener("sahara:language",()=>{
  if(state.tab!=="case-queue" || !$("queue-reference"))return;
  const input=$("queue-reference");
  input.placeholder=consoleText("支持部分编号","Partial ID accepted");
  input.parentNode.firstChild.data=consoleText("案件、锚点事件或会话 ID","Case, anchor event or session ID");
  const anchor=$("queue-anchor");
  anchor.parentNode.firstChild.data=consoleText("锚点证据","Anchor evidence");
  anchor.options[1].text=consoleText("已留存","Retained");
  anchor.options[2].text=consoleText("已过期","Expired");
  $("queue-limit").parentNode.firstChild.data=consoleText("每页","Per page");
  for(const el of document.querySelectorAll("#queue-list .queue-refs summary"))el.textContent=consoleText("锚点与会话","Anchor and session");
  for(const el of document.querySelectorAll("#queue-list .queue-trace"))el.textContent=consoleText("核对锚点","Trace anchor");
  const jump=$("case-queue-content").querySelector(".queue-jump");
  if(jump){
    jump.querySelector("input").setAttribute("aria-label",consoleText("目标页码","Go to page"));
    jump.querySelector("button").textContent=consoleText("跳转","Go");
  }
});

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

function queuePager(page, total, change, jump = false) {
  const row = node("div", undefined, "pagination operations-actions");
  const prev = actionButton("上一页", () => change(Math.max(0, page.offset - page.limit)));
  const next = actionButton("下一页", () => change(page.offset + page.limit));
  prev.disabled = !page.offset;
  next.disabled = page.offset + page.limit >= total;
  row.append(prev, node("span", "第 " + (1 + Math.floor(page.offset / page.limit)) + " 页，共 " + total + " 条"), next);
  if(jump && total>page.limit) {
    const form=node("form",undefined,"queue-jump");
    const field=node("input");
    field.type="number";
    field.min=1;
    field.max=Math.ceil(total/page.limit);
    field.required=true;
    field.value=1+Math.floor(page.offset/page.limit);
    field.setAttribute("aria-label",consoleText("目标页码","Go to page"));
    form.append(field,node("span","/ "+field.max),node("button",consoleText("跳转","Go")));
    form.onsubmit=e=>{e.preventDefault();change((field.valueAsNumber-1)*page.limit);};
    row.append(form);
  }
  return row;
}

async function loadCaseQueue() {
  const token = state.token;
  if (!token || state.tab !== "case-queue" || caseQueue.busy) return;
  const generation = ++caseQueue.generation;
  const root = $("case-queue-content");
  root.classList.add("panel");
  root.replaceChildren(node("p", "正在读取案件队列…"));
  const query = new URLSearchParams({limit:caseQueue.limit});
  if (caseQueue.cursor) query.set("cursor",caseQueue.cursor);
  else {
    if (caseQueue.offset) query.set("offset",caseQueue.offset);
    if (caseQueue.watermark) query.set("watermark",caseQueue.watermark);
  }
  if (caseQueue.reference) query.set("reference",caseQueue.reference);
  if (caseQueue.anchor) query.set("anchor",caseQueue.anchor);
  if (caseQueue.status) query.set("status", caseQueue.status);
  if (caseQueue.owner.startsWith("@")) query.set("scope", caseQueue.owner.slice(1));
  else if (caseQueue.owner) query.set("owner", caseQueue.owner);
  try {
    const page = await json("/api/v1/case-queue?" + query);
    if (!queueActive(generation, token)) return;
    if (page.offset !== caseQueue.offset || (caseQueue.watermark && page.watermark !== caseQueue.watermark) ||
        (page.offset && !page.items.length)) {
      return queueChanged();
    }
    caseQueue.watermark = page.watermark;
    renderCaseQueue(root, page);
  } catch (error) {
    if (!queueActive(generation, token)) return;
    if (error.status === 409) return queueChanged();
    root.replaceChildren(node("p", error.message), actionButton("重试", loadCaseQueue),actionButton("重置",resetCaseQueue));
  }
}

function queueChanged(){
  caseQueue.generation++;
  Object.assign(caseQueue,queueStart,{pending:null,busy:false});
  const root=$("case-queue-content");
  root.inert=false;
  const notice=node("p",consoleText("案件队列已变化，请保留当前筛选刷新并从第一页重新核对。",
    "The case queue changed. Refresh from page one with the current filters."));
  notice.setAttribute("role","alert");
  root.replaceChildren(notice,actionButton(consoleText("刷新队列","Refresh queue"),loadCaseQueue));
}

function resetCaseQueue(){
  Object.assign(caseQueue,queueDefaults);
  return loadCaseQueue();
}

function renderCaseQueue(root, page) {
  const generation=caseQueue.generation, token=state.token;
  const current=()=>queueActive(generation,token) && !caseQueue.busy && !dirty;
  let dirty=false;
  const filters = node("form", undefined, "operations-actions queue-filters");
  const reference=node("input");
  reference.type="search";
  reference.id="queue-reference";
  reference.autocomplete="off";
  reference.maxLength=36;
  reference.pattern="[a-fA-F0-9\\-]{1,36}";
  reference.value=caseQueue.reference;
  reference.placeholder=consoleText("支持部分编号","Partial ID accepted");
  const label=node("label",consoleText("案件、锚点事件或会话 ID","Case, anchor event or session ID"),"filter-label");
  label.append(reference);
  filters.append(label);
  const owners = new Set([...page.owners, ...page.analysts]);
  if (caseQueue.owner && !caseQueue.owner.startsWith("@")) owners.add(caseQueue.owner);
  filters.append(queueSelect("负责人", "queue-owner", [
    ["", "全部负责人"], ["@mine", "我的案件"], ["@unassigned", "未分配"],
    ...Array.from(owners, id => [id, queueName(id)])
  ], caseQueue.owner));
  filters.append(queueSelect("处理状态", "queue-status", [
    ["", "全部状态"], ["open", "待处理"], ["closed", "已结案"]
  ], caseQueue.status));
  filters.append(queueSelect(consoleText("锚点证据","Anchor evidence"),"queue-anchor",[
    ["","全部"],["retained",consoleText("已留存","Retained")],["missing",consoleText("已过期","Expired")]
  ],caseQueue.anchor),queueSelect(consoleText("每页","Per page"),"queue-limit",
    [12,24,48].map(n=>[n,n]),caseQueue.limit),node("button","检索","primary"),actionButton("重置",resetCaseQueue));
  filters.addEventListener("change",event=>{
    if(event.target.tagName==="SELECT")filters.requestSubmit();
  });
  filters.addEventListener("submit", event => {
    event.preventDefault();
    if(!queueActive(generation,token) || caseQueue.busy)return;
    Object.assign(caseQueue,queueStart);
    caseQueue.reference=reference.value.trim();
    caseQueue.anchor=$("queue-anchor").value;
    caseQueue.limit=Number($("queue-limit").value);
    caseQueue.owner = $("queue-owner").value;
    caseQueue.status = $("queue-status").value;
    loadCaseQueue();
  });
  const summary=node("div",undefined,"queue-summary");
  const count=node("strong", page.total ? (page.offset+1)+"–"+(page.offset+page.items.length)+" / "+page.total : "0","mono");
  count.setAttribute("role","status");
  summary.append(count,node("span","按最近更新排序。结案只改变队列状态，重开后回到未分配。","capability-note"));
  root.replaceChildren(filters,summary);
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
      if(!current())return;
      const token = state.token;
      caseQueue.focus=item.case_id;
      await openTab("workflow", {workflowSession: item.anchor_session});
      if (state.token===token && state.tab==="workflow" && timeline.session===item.anchor_session) {
        investigationReturn("case-queue");
      }
      if (includeCase && state.token === token && state.tab === "workflow" && timeline.session === item.anchor_session) {
        await openInvestigationCase(item.anchor_event, item.case_id);
      }
    };
    actions.append(actionButton("查看案件", () => open(true)), actionButton("调查时间线", () => open(false)));
    if(item.anchor_retained && operatorTabAllowed("event-search")){
      const trace=actionButton(consoleText("核对锚点","Trace anchor"),()=>{
        if(!current())return;
        caseQueue.focus=item.case_id;
        return openTab("event-search",{eventID:item.anchor_event});
      });
      trace.className="queue-trace";
      actions.append(trace);
    }
    const toggle = actionButton("变更历史", async () => {
      if(!current())return;
      history.hidden = !history.hidden;
      toggle.setAttribute("aria-expanded", String(!history.hidden));
      if (!history.hidden) await queueHistory(history, item, 0);
    });
    toggle.setAttribute("aria-expanded", "false");
    actions.append(toggle);
    const change = (action, assignee = "") => current() && changeCaseAssignment(item, action, assignee);
    if (active) {
      actions.append(item.owner ? actionButton("释放", () => change("release")) : actionButton("领取", () => change("claim")));
      const options = page.analysts.filter(id => id !== item.owner);
      if (options.length) {
        const target = node("select");
        target.setAttribute("aria-label", "选择接收案件的调查员");
        target.append(new Option("选择调查员", ""));
        // A large analyst directory should not multiply by the page size.
        const populate=()=>{
          if(target.options.length===1)target.append(...options.map(id=>new Option(id,id)));
        };
        if(options.length<=20)populate();
        target.addEventListener("focus",populate);
        target.addEventListener("pointerdown",populate);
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
    const refs=node("details",undefined,"queue-refs");
    refs.append(node("summary",consoleText("锚点与会话","Anchor and session")),
      node("code",item.anchor_event),node("code",item.anchor_session));
    card.append(refs);
    if (!item.anchor_retained) card.append(node("p", "锚点已超出留存范围，可在案件中查看证据缺口。", "muted"));
    card.append(actions, history);
    list.append(card);
  }
  const pager=queuePager(page, page.total, offset => {
    if(!current())return;
    // Only an arbitrary page jump needs a numbered position. Keep the
    // watermark on jumps and when returning from an investigation.
    caseQueue.cursor = (offset === page.offset + page.limit ? page.next_cursor :
      offset === page.offset - page.limit ? page.prev_cursor : "") || "";
    caseQueue.offset = offset;
    root.scrollIntoView({block:"start"});
    return loadCaseQueue();
  },true);
  root.append(pager);
  // Partial or invalid input must not leave actionable old results visible.
  filters.addEventListener("input",()=>{
    if(!current())return;
    dirty=true;
    list.inert=pager.inert=true;
    list.replaceChildren();
    pager.remove();
    summary.replaceChildren(node("p",consoleText("筛选条件已修改，请检索。","Filters changed. Run the search.")));
  });
  if(caseQueue.focus) {
    const card=Array.from(list.children).find(el=>el.dataset.caseId===caseQueue.focus);
    card?.querySelector("button")?.focus({preventScroll:true});
    card?.scrollIntoView({block:"center"});
    caseQueue.focus="";
  }
}

async function queueHistory(root, item, offset) {
  const generation = caseQueue.generation, token = state.token;
  root.replaceChildren(node("p", "正在读取历史…"));
  try {
    const page = await json("/api/v1/cases/" + item.case_id + "/assignments?limit=10&offset=" + offset);
    if (!queueActive(generation, token)) return;
    root.replaceChildren();
    if (page.current.version !== item.version) {
      if(root.isConnected)queueChanged();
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
    const request = {operation_id: crypto.randomUUID(), action, expected_version: item.version, assignee,
      watermark:caseQueue.watermark};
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
    if (error.status === 409) return queueChanged();
    if (error.status === 422) {
      caseQueue.pending = null;
      notify("接收账号不可用，请重新选择有效的调查员。", true);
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
  Object.assign(caseQueue,queueStart);
  await loadCaseQueue();
}
