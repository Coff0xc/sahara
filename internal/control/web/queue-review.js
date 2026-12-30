"use strict";

// This tab only reads the current center. Transfers to an existing workflow
// resolve a fresh row and focus it, never invoke an action or borrow a token.
const queueReview = (() => {
  const tab = "queue-review";
  const el = name => $("qr-" + name);
  const panels = ["notifications", "isolated", "collectors"];
  const rows = new WeakMap();
  const role = () => !state.operator || state.operator.role === "administrator" ? "admin" : state.operator.role;
  const active = () => state.tab === tab && state.token && !document.hidden &&
    ["admin", "auditor", "approver"].includes(role());
  const integer = n => Number.isSafeInteger(n) && n >= 0;
  const timeOK = n => Number.isFinite(n) && n > 0 && n < 253402300800;
  const stamp = n => timeOK(n) ? fmtTime(n) : "时间未知";
  const source = name => el(name).querySelector("strong");
  const statusLabels = {
    dead_letter: "通知死信", retraction_failed: "撤回失败", replay_approval: "重放待审批",
    pending: "等待重试", sending: "投递中", retraction_pending: "撤回待送达"
  };
  const issueLabels = {
    smtp_temporary: "邮件中继暂时拒收", smtp_rejected: "邮件中继拒收", smtp_recipient_rejected: "收件地址拒收",
    smtp_tls: "邮件中继 TLS 失败", smtp_certificate: "邮件中继证书无效", smtp_auth: "邮件中继认证失败",
    smtp_transport: "邮件连接失败", smtp_receipt_unknown: "邮件接收结果不明",
    wecom_busy: "企业微信繁忙", wecom_limited: "企业微信限流", wecom_rejected: "企业微信拒绝",
    wecom_receipt_unknown: "企业微信回执不明", handoff_unconfirmed: "交接签收未确认",
    handoff_retry: "交接需重试", handoff_rejected: "接收端明确拒绝交接",
    transport: "连接异常", response_read: "未能读完回执", unexpected_receipt: "回执格式异常",
    lease_elapsed_before_send: "投递前租约到期", interrupted_before_send: "投递前中断", lease_check_failed: "投递租约核查失败",
    key_unavailable: "连接器凭据不可用", payload_invalid: "通知摘要异常", attempts_exhausted:"已达到尝试上限"
  };
  let generation = 0, request = 0, selected = "notifications", deliveries, health;
  let timer = 0, filter = "", relation = null;
  const elapsed = item => Math.max(0, performance.now() - item.start, Date.now() - item.started);
  const start = () => ({start: performance.now(), started: Date.now()});
  const current = id => active() && generation === id;
  function summary(name, count, note, warn = false) {
    source(name).textContent = count;
    source(name).classList.toggle("qr-warn", warn);
    el(name).querySelector("small").textContent = note;
  }
  function clear() {
    ++generation;
    ++request;
    clearTimeout(timer);
    health = deliveries = relation = null;
    filter = "";
    selected = "notifications";
    for (const name of panels) {
      summary(name, "—", "");
      el(name).hidden = true;
      el(name).setAttribute("aria-pressed", "false");
    }
    for (const id of ["role", "permissions", "heading", "items", "notes", "status", "paging", "filters"]) el(id).replaceChildren();
    el("details").hidden = true;
    $("export").hidden = !siteAdministrator();
    $("last-sync").hidden = false;
  }

  function expire() {
    if (!active()) return;
    clearTimeout(timer);
    let wait = Infinity;
    // A client pause cannot extend a heartbeat's allowed 90 seconds. Leave
    // one second for truncation in the server's Unix-second timestamps.
    if (health?.data) {
      const remaining = 89000 - elapsed(health);
      if (remaining <= 0) health = {expired: true};
      else wait = remaining;
    }
    if (deliveries?.items) {
      const remaining = 90000 - elapsed(deliveries);
      if (remaining <= 0) {
        deliveries = {status: deliveries.status, expired: true};
        relation = null;
      } else wait = Math.min(wait, remaining);
    }
    const groups = health?.data ? nodeGroups(health) : null;
    if (groups) wait = Math.min(wait, groups.wait);
    render(groups);
    if (Number.isFinite(wait)) timer = setTimeout(expire, Math.max(1, Math.ceil(wait)));
  }

  async function load() {
    if (!active()) return;
    const previous = selected;
    const status = deliveries?.status;
    clear();
    $("export").hidden = $("last-sync").hidden = true;
    const id = generation, me = role();
    el("role").textContent = {admin:"管理员", auditor:"审计员", approver:"审批员"}[me];
    el("permissions").textContent = {
      admin: "可核对投递明细并转到原记录申请重放，仍需独立审批。网关原件只在对应设备处理。",
      auditor: "仅查看中心健康汇总，无通知明细和处置权限。网关隔离由获授权的设备人员复核。",
      approver: "仅查看本页重放申请。请在待我审批中独立复核。不能查看其他投递或节点积压。"
    }[me];
    for (const name of panels) el(name).hidden = me === "approver" && name !== "notifications";
    selected = me === "approver" ? "notifications" : previous;
    el("details").hidden = false;
    const jobs = [];
    if (me !== "approver") {
      health = {...start(), busy: true};
      const clock = health;
      jobs.push(json("/api/v1/health", {redirect:"error", mode:"same-origin"})
        .then(data => {
          if (!current(id)) return;
          if (!timeOK(data?.checked_at) || !data.readings?.nodes ||
              typeof data.readings.nodes !== "object" || Array.isArray(data.readings.nodes)) throw new Error();
          const {dead_letters, retraction_failed, nodes} = data.readings;
          // Keep only the fields needed by the queue view, not the entire
          // health response (protocol, volume and certificate metadata).
          const minimal = Object.fromEntries(Object.entries(nodes).map(([id,n]) =>
            [id, {agent_dead:n?.agent_dead, queues:n?.queues}]));
          health = {...clock, data:{checked_at:data.checked_at, readings:{dead_letters, retraction_failed, nodes:minimal}}};
        }).catch(() => { if (current(id)) health = {failed:true}; })
        .finally(() => { if (current(id)) expire(); }));
    }
    if (me !== "auditor") jobs.push(page(me === "approver" ? "replay_approval" : status || "dead_letter"));
    expire();
    await Promise.all(jobs);
  }

  async function page(status, cursors = [""]) {
    if (!active() || role() === "auditor" || !Object.hasOwn(statusLabels, status)) return;
    const approvals = role() === "approver";
    if (approvals && status !== "replay_approval") return;
    const id = generation, seq = ++request, clock = start();
    deliveries = {status, busy: true};
    expire();
    const query = new URLSearchParams({status, limit:"50", cursor:cursors.at(-1)});
    try {
      const data = await json(approvals ? "/api/v1/approvals" : "/api/v1/deliveries?" + query,
        {redirect:"error", mode:"same-origin"});
      if (!current(id) || seq !== request) return;
      const items = approvals ? data.deliveries : data.items;
      if (!Array.isArray(items) || items.length > (approvals ? 200 : 50) ||
          !items.every(item => item?.status === status && typeof item.id === "string" && item.id.length > 0 &&
            item.id.length <= 200 && typeof item.connector_id === "string" && typeof item.event_id === "string" &&
            integer(item.attempts) && integer(item.connector_version) && timeOK(item.updated) &&
            typeof item.error_class === "string" && integer(item.event_count) && item.event_count > 0)) throw new Error();
      const totals = {};
      if (!approvals) {
        if (!data.counts || typeof data.counts !== "object" || Array.isArray(data.counts) ||
            typeof data.next_cursor !== "string" || data.next_cursor.length > 1024 ||
            (data.next_cursor && cursors.includes(data.next_cursor))) throw new Error();
        for (const key of Object.keys(statusLabels)) {
          const count = Object.hasOwn(data.counts, key) ? data.counts[key] : 0;
          if (!integer(count)) throw new Error();
          totals[key] = count;
        }
      }
      deliveries = {...clock, status, items, totals, cursors, next:approvals ? "" : data.next_cursor};
    } catch {
      if (!current(id) || seq !== request) return;
      deliveries = {status, failed:true};
    }
    if (current(id) && seq === request) expire();
  }

  function nodeGroups(snapshot) {
    const result = {isolated: [], collectors: [], wait:Infinity};
    const at = snapshot.data.checked_at;
    const elapsedMS = elapsed(snapshot);
    function record(name, type, sample, extract) {
      let item = {name, type, state:"未上报"};
      const seen = sample?.reported_at;
      const remaining = (89 - (at - seen)) * 1000 - elapsedMS;
      if (sample?.state === "stale" || sample?.state === "fresh" && remaining <= 0) {
        item = {...item, state:"已过期", seen};
      } else if (sample?.state === "fresh" && timeOK(seen) && seen <= at) {
        const fields = extract(sample);
        if (fields) {
          result.wait = Math.min(result.wait, remaining);
          item = {...item, ...fields, seen, full: fields.full, fresh:true};
        } else item.state = "未核验";
      } else if (sample && sample.state !== "unknown") item.state = "未核验";
      (type === "Agent" ? result.isolated : result.collectors).push(item);
    }
    for (const [name, node] of Object.entries(snapshot.data.readings.nodes)) {
      if (!node?.queues && !node?.agent_dead) continue; // revoked or out of scope
      if (!/^[a-z0-9][a-z0-9-]{0,31}$/.test(name)) continue;
      record(name, "Agent", node.agent_dead, agentFields);
      for (const type of ["http","ssh"]) record(name, type.toUpperCase(), node.queues?.[type], s => laneFields(s.usage, at));
    }
    const rank = item => item.full ? 0 : item.count ? 1 : !item.fresh ? 2 : 3;
    for (const list of [result.isolated, result.collectors]) {
      list.sort((a,b) => rank(a) - rank(b) || a.name.localeCompare(b.name) || a.type.localeCompare(b.type));
    }
    return result;
  }

  function agentFields({summary:x}) {
    const causes = [["格式或标识异常","invalid"],["中心拒绝 400","control_400"],["冲突 409","control_409"],
      ["校验 422","control_422"],["其他","other"]];
    const ages = [["不足 1 小时","under_hour"],["1 至不足 24 小时","under_day"],
      ["至少 24 小时","older"],["时长未知","unknown_age"]];
    const valid = fields => fields.every(([,key]) => integer(x[key])) &&
      fields.reduce((sum,[,key]) => sum + x[key], 0) === x.total;
    const describe = fields => fields.filter(([,key]) => x[key]).map(([label,key]) => label + " " + num(x[key])).join(" · ");
    if (!integer(x?.total) || x.total > 100000 || !integer(x.limit) || x.limit < 1 || x.limit > 100000 ||
        !valid(causes) || !valid(ages)) return null;
    return {count:x.total, full:x.total >= x.limit, limit:"隔离上限 " + num(x.limit),
      reason:describe(causes) || "本次未见隔离", when:describe(ages),
      next:x.invalid ? "保留异常原件，先核对格式和归属。" : x.total ? "由网关维护者逐项封存和核验。" : "继续核对后续心跳。"};
  }

  function laneFields(x, at) {
    const lanes = [x?.ordinary,x?.lifecycle], cap = x?.capacity_per_lane;
    if (!integer(cap) || cap < 10 || cap > 100000 ||
        !lanes.every(l => integer(l?.depth) && l.depth <= 100000 &&
          integer(l.oldest_unix) && (l.depth === 0) === (l.oldest_unix === 0))) return null;
    const count = x.ordinary.depth + x.lifecycle.depth;
    const oldest = Math.min(...lanes.filter(l => l.depth).map(l => l.oldest_unix));
    const failures = integer(x.replay_failures) ? num(x.replay_failures) : "未知";
    return {count, full:lanes.some(l => l.depth >= cap), limit:"每通道上限 " + num(cap),
      reason:"普通 " + num(x.ordinary.depth) + " · 生命周期 " + num(x.lifecycle.depth),
      when:count ? "最早待发 " + (oldest <= at ? stamp(oldest) : "时间异常") : "未见待发",
      next:"进程累计重传失败 " + failures + " 次。具体原因需在设备核对。"};
  }

  const status = (message, warn = false) => {
    el("status").setAttribute("role", warn ? "alert" : "status");
    el("status").textContent = message;
  };
  function guidance(text, title, steps) {
    const details = node("details");
    const list = node("ol");
    for (const [step, command] of steps) {
      const item = node("li",step);
      if (command) item.append(node("code",command));
      list.append(item);
    }
    details.append(node("summary",title),list);
    el("notes").replaceChildren(node("p",text),details);
  }
  function facts(title, detail, className = "") {
    const block = node("div");
    block.append(node("strong",title,className));
    if (detail) block.append(node("small",detail));
    return block;
  }
  function selectFilter(label, options, value, change) {
    const group = node("label",label,"qr-filter"), pick = node("select");
    for (const [key,name] of options) pick.append(new Option(name,key));
    pick.value = value;
    pick.addEventListener("change", () => change(pick.value));
    group.append(pick);
    el("filters").append(group);
  }
  function guidanceNodes(agent) {
    if (agent) {
      guidance("仅见上报的原因和时长分布，二者分别合计。网关可不部署，缺报不能按零处理。",
        "在网关保留原件并复核",[
          ["仅由获授权的网关维护者在对应设备的私有目录列出摘要。DIR 替换为该网关的状态目录。","sahara agent-deadletter list --state-dir DIR --limit 20"],
          ["逐条核对来源与版本。先用 archive 加密封存，再用 verify 独立验回。保管好原件、密钥及审批材料。"],
          ["按权限核验本机审计。中心无法替代网关审批，也不能读取隔离原文。","sahara agent-deadletter audit --state-dir DIR --limit 20"]
        ]);
    } else {
      guidance("这些是尚待确认的记录，不能当作死信。普通与生命周期通道各自计量。进程重启会重置失败次数。",
        "核对积压并保护持久队列",[
          ["核对中心的存储、接纳配额、策略和节点身份。不要手动改库或清空队列。"],
          ["在采集设备查看本机存储摘要，DIR 为对应服务的私有状态目录。受管站点改用 --site DIR。","sahara storage report --state-dir DIR"],
          ["恢复正常投递后手动刷新。积压下降只说明此时待发量变化，仍要按已持久接纳的记录独立对账。"]
        ]);
    }
  }

  function renderNodes(list) {
    const agent = selected === "isolated";
    el("heading").textContent = agent ? "Agent 隔离记录" : "采集端待发队列";
    guidanceNodes(agent);
    if (!list) return unavailable(health);
    const names = [...new Set(list.map(item => item.name))].sort();
    selectFilter("节点", [["","全部节点"], ...names.map(name => [name,name])],filter,
      value => { filter = value; expire(); });
    const items = list.filter(item => !filter || item.name === filter);
    status("中心检查 " + stamp(health.data.checked_at) + " · 仅采用 90 秒内的心跳。满载与积压优先显示。");
    if (!items.length) el("items").append(node("p", "没有可核对的节点上报。请核对部署与登记状态。"));
    for (const item of items) {
      const row = node("article",undefined,"qr-row qr-node");
      row.append(facts(item.name + " · " + item.type, item.seen ? "上报 " + stamp(item.seen) : "上报时间未知"));
      if (!item.fresh) {
        row.append(facts(item.state,"数量未知"),facts("请复核设备状态","检查部署、心跳与节点登记版本。"));
      } else {
        row.append(facts(num(item.count) + " 条" + (item.full ? " · 已满" : ""),item.limit,item.full ? "qr-reason" : ""),
          facts(item.reason,item.when),node("small",item.next));
      }
      el("items").append(row);
    }
  }

  function unavailable(snapshot) {
    if (snapshot?.busy) status("正在核对，请稍候…");
    else status(snapshot?.expired ? "快照已过期，请手动刷新。" :
      "无法核验本项读数。请核对当前权限、中心与存储状态，再刷新。", true);
  }

  function issue(item) {
    if (item.status === "retraction_failed") return "更正通知未确认";
    if (Object.hasOwn(issueLabels,item.error_class)) return issueLabels[item.error_class];
    if (/^http_[1-5]\d\d$/.test(item.error_class)) return "接收端 HTTP " + item.error_class.slice(-3);
    return item.error_class ? "其他异常，需核查" : "未报告错误分类";
  }
  function advice(item) {
    if (item.status === "retraction_failed") return "仅复核关联更正单。原投递不能直接重放。";
    if (item.status === "retraction_pending") return "等待关联更正单的投递结果，勿重复撤回。";
    if (item.status === "pending") return "下次计划 " + stamp(item.next_attempt);
    if (item.status === "sending") return "等待处理结果，勿并行发起其他投递。";
    if (["wecom_receipt_unknown","smtp_receipt_unknown","handoff_unconfirmed","transport","response_read","unexpected_receipt"].includes(item.error_class)) {
      return "可能已接收。先与接收方对账，避免重复。";
    }
    if (item.status === "replay_approval") return "请独立核对原投递、接收结果及重复风险。";
    if (item.retraction_of) return "核对更正对象和原始回执，再决定是否申请重放。";
    return "核对连接器版本及接收记录，再决定是否申请重放。";
  }
  const ref = id => /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(id)
    ? id.slice(0,8) + "…" + id.slice(-4) : "见原记录";

  async function locate(item, pageData) {
    if (!active() || pageData !== deliveries || role() === "auditor") return;
    if (elapsed(pageData) >= 90000) return expire();
    const token = state.token, approve = role() === "approver";
    const target = approve ? "approvals" : "operations";
    const expected = generation + 1; // leaving this page invalidates the snapshot
    await openTab(target, {deliveryStatus:item.status, deliveryCursors:pageData.cursors});
    if (!state.token || state.token !== token || state.tab !== target || document.hidden || generation !== expected) return;
    const body = $(approve ? "approval-rows" : "delivery-rows");
    const matches = Array.from(body.children).filter(row => {
      const fresh = rows.get(row);
      return fresh && ["id","event_id","connector_id","connector_version","status","attempts","error_class","updated","retraction_of","event_count"]
        .every(key => fresh[key] === item[key]);
    });
    if (matches.length !== 1 || !$("notice").hidden) {
      notify("原记录已变化或未能重新核对。请刷新后再复核，尚未提交任何操作。", true);
      return;
    }
    const row = matches[0];
    row.classList.add("qr-selected");
    row.tabIndex = -1;
    row.focus({preventScroll:true});
    row.scrollIntoView({block:"center",inline:"nearest"});
  }

  function renderDelivery(item, data) {
    const row = node("article",undefined,"qr-row");
    const source = item.handoff?.channel === "ticket" ? "工单" : item.handoff?.channel === "soar" ? "SOAR" : "连接器";
    const identity = facts(source + " " + ref(item.connector_id), "版本 " + item.connector_version + " · 尝试 " + num(item.attempts) + " 次");
    const original = item.retraction_of ? "更正通知" : "事件 " + ref(item.event_id);
    const info = facts(original + (item.event_count > 1 ? " · 聚合 " + num(item.event_count) + " 条" : ""), "更新 " + stamp(item.updated));
    appendDeliveryLease(info,item);
    const button = actionButton(role() === "approver" ? "定位审批申请" : "定位投递记录", () => locate(item, data));
    row.append(identity,info,facts(issue(item),advice(item),"qr-reason"),button);
    if (item.status === "retraction_failed") {
      info.append(actionButton("查找更正死信", () => {
        if (!active() || data !== deliveries || role() !== "admin") return;
        relation = item.id;
        return page("dead_letter");
      }));
    }
    el("items").append(row);
  }

  function renderDeliveries() {
    const me = role(), data = deliveries;
    el("heading").textContent = me === "approver" ? "重放申请" : "通知投递";
    guidance(me === "auditor" ? "健康接口只提供死信与撤回失败计数，明细由管理员复核。" :
      "处置前在原页面重新核对完整标识、连接器版本及最新状态。短编号仅供区分，定位不会申请重放或批准投递。",
      "如何核对接收结果",[
        ["保留原始记录与接收端回执。连接中断或回执不明时可能已收到消息。先核对接收方、关联编号与送达时间。"],
        ["死信需由管理员申请重放，再由独立人员审批。获批只安排重新投递。审批前应确认同一版本连接器仍有效。"],
        ["撤回失败指原记录的更正通知没有成功送达。原投递和更正单可能同时出现，不能相加当作不同事件。"],
        ["由授权人员结合审计记录核对申请、审批和后续投递尝试。接收方确认也不能证明处置完成。"]
      ]);
    if (me === "auditor") {
      if (!health?.data || !integer(health.data.readings.dead_letters) || !integer(health.data.readings.retraction_failed)) return unavailable(health);
      status("中心检查 " + stamp(health.data.checked_at) + " · 当前角色不能查看原投递。");
      return;
    }
    if (me === "admin") {
      const options = Object.entries(statusLabels).map(([key,name]) =>
        [key,data?.totals ? name + " · " + num(data.totals[key]) : name]);
      selectFilter("状态",options,data?.status || "dead_letter",key => {
        relation = null;
        return page(key);
      });
    }
    if (!data?.items) return unavailable(data);
    const shown = relation ? data.items.filter(item => item.retraction_of === relation) : data.items;
    const header = "本机读取 " + stamp(data.started/1000) + " · ";
    if (me === "approver") status(header + "仅列最近最多 200 条待审批重放，不代表全部通知。");
    else if (relation) {
      status(header + "只在本页死信中核对关联更正。没有匹配时请继续翻页或核对重放待审批记录。");
      el("filters").append(actionButton("显示全部死信",() => { relation = null; expire(); }));
    } else status(header + "按更新时间倒序。页间状态可能改变，计数与明细分次读取。");
    if (!shown.length) el("items").append(node("p", "本页没有匹配的记录。"));
    for (const item of shown) renderDelivery(item,data);
    if (me === "admin") {
      const controls = el("paging");
      controls.append(node("span","第 " + num(data.cursors.length) + " 页 · 本页显示 " + num(shown.length) + " 条"));
      const move = (label, cursors, disabled) => {
        const button = actionButton(label,() => page(data.status,cursors));
        button.disabled = disabled;
        controls.append(button);
      };
      move("首页",[""],data.cursors.length === 1);
      move("上一页",data.cursors.slice(0,-1),data.cursors.length === 1);
      move("下一页",[...data.cursors,data.next],!data.next);
      controls.hidden = false;
    }
  }

  function render(groups) {
    const me = role(), data = me === "auditor" ? health : deliveries;
    const stats = me === "auditor" ? data?.data?.readings : data?.totals;
    const dead = me === "auditor" ? stats?.dead_letters : stats?.dead_letter;
    const failed = stats?.retraction_failed;
    const missing = d => d?.busy ? "核对中" : d?.expired ? "已过期" : "未核验";
    if (me === "approver" && data?.items) {
      summary("notifications",num(data.items.length) + " 条申请","仅限待审批重放",data.items.length > 0);
    } else if (integer(dead) && integer(failed)) {
      summary("notifications",num(dead) + " 条死信", "撤回失败 " + num(failed) +
        (me === "admin" ? " · 重放待审批 " + num(stats.replay_approval) : " · 仅汇总"),dead > 0 || failed > 0);
    } else summary("notifications",missing(data),"请核对当次读取状态");
    if (me !== "approver") for (const name of ["isolated","collectors"]) {
      const list = groups?.[name], known = list?.filter(item => item.fresh);
      const total = known?.reduce((sum,item) => sum + item.count,0);
      const full = known?.filter(item => item.full).length;
      const note = list?.length ? "有效上报 " + num(known.length) + " / " + num(list.length) +
        (full ? " · 已满 " + num(full) : "") : "无可核验上报";
      const reading = known?.length ? (known.length < list.length ? "已知 " : "") + num(total) + " 条" : missing(health);
      summary(name,reading,note,total > 0 || full > 0);
    }
    for (const name of panels) el(name).setAttribute("aria-pressed", String(selected === name));
    const refocus = el("filters").contains(document.activeElement);
    for (const id of ["items","notes","paging","filters"]) el(id).replaceChildren();
    el("paging").hidden = true;
    if (selected === "notifications") renderDeliveries();
    else renderNodes(groups?.[selected]);
    if (refocus) el("filters").querySelector("select")?.focus({preventScroll:true});
  }

  for (const name of panels) el(name).addEventListener("click", () => {
    if (!active() || el(name).hidden) return;
    selected = name;
    filter = "";
    expire();
  });
  onTask($("refresh"), "click", () => { if (active()) return load(); });
  document.addEventListener("sahara:clear-workflow", () => { if (!state.token) clear(); });
  function pause() {
    if (state.tab !== tab) return;
    clear();
    $("export").hidden = $("last-sync").hidden = true;
    el("permissions").textContent = "已清除上次读数。请手动刷新后复核。";
  }
  document.addEventListener("visibilitychange", () => { if (document.hidden) pause(); });
  window.addEventListener("pagehide",pause);
  return {load, clear, remember: (row,item) => rows.set(row,item)};
})();
