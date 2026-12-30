"use strict";

function updateReading(el, text, tone) {
  const changed = el.textContent !== text;
  if (tone !== undefined) {
    for (const name of ["good", "warn", "danger"]) el.classList.toggle(name, name === tone);
  }
  if (changed) {
    el.textContent = text;
    showInteraction(el);
  }
}

// The overview contains retained signals, not a count of unresolved incidents.
// Only live health readings, open alerts and open cases drive the first action.
function renderOperationalSummary(data) {
  const t = consoleText;
  const { counters: counts, sensors, runtime_status: runtime } = data;
  const summary = runtime?.node_summary, health = runtime?.health, readings = health?.readings;
  const stale = sensors.filter(sensor => data.server_time - sensor.last_seen >= 90).length;
  const fresh = sensors.length - stale;
  const valid = summary ? summary.registered - summary.revoked : sensors.length;
  const offline = readings?.offline_nodes ?? stale;
  const paused = readings?.paused_nodes || 0;
  const queued = readings?.queues;
  const pending = queued?.fresh ? queued.pending : null;
  const dead = readings?.dead_letters || 0, failed = readings?.retraction_failed || 0;
  const full = [readings?.ordinary, readings?.ssh_lifecycle, readings?.agent].some(q => q?.remaining === 0);
  const storageBlocked = health?.storage?.ready === false;
  const capacity = storageBlocked || full || !!queued?.full_lanes;
  const unknown = !!health && (!readings || !!(queued?.unknown || queued?.stale));
  const needsNodes = !fresh || !valid || offline || paused || queued?.full_lanes;
  const alerts = counts.alerts_open || 0;
  const watch = data.watch || [];
  const urgent = watch.find(item => item.expiring || item.severity === "high");
  const empty = !counts.sessions && !data.coverage?.events_retained && !counts.interactions;
  let title, description, primary;
  if (capacity) {
    title = storageBlocked ? t("存储未就绪","Storage is unavailable") :
      full ? t("留存容量已满","Retention limit reached") : t("采集队列已满","Collection queue full");
    description = t("新记录可能不完整。先核对存储、各类配额和队列上报。","New records may be incomplete. Check storage, quotas and queue reports.");
    primary = "inspect-health";
  } else if (urgent) {
    title = urgent.expiring ? t("优先保全案件证据","Preserve case evidence first") : t("优先复核高危告警关联案件","Review the case linked to a high-severity alert");
    description = urgent.expiring ? t("锚点事件距留存期限不足六小时或已到期。请尽快核对原始记录。","An anchor event is within six hours of expiry or overdue. Check its record now.") :
      t("核对案件锚点与交接记录，再判断行为影响。","Check the case anchor and handoffs before assessing impact.");
    primary = "inspect-cases";
  } else if (alerts) {
    title = t(num(alerts)+" 条告警待调查","Open alerts · "+num(alerts));
    description = t("先核对会话证据，再接手或关闭。队列包含白名单来源。","Check session evidence before taking or closing an alert. Includes allowlisted sources.");
    primary = "view-alerts";
  } else if (!valid || !fresh || offline) {
    title = !valid ? t("等待接入首个有效节点","Connect an active node") :
      !fresh ? t("尚无有效心跳","No recent heartbeat") : t("部分节点心跳不全","Incomplete node heartbeats");
    description = !valid ? t("在节点页完成注册并启动探针。收到心跳后即可核对采集状态。","Register a node and start its sensors. Check collection after the first heartbeat.") :
      t("检查节点服务和连通性。心跳中断期间的统计可能滞后。","Check node services and connectivity. Counts may lag during an outage.");
    primary = "inspect-nodes";
  } else if (dead || failed) {
    title = t("通知投递需要复核","Notification delivery needs review");
    description = t("死信 "+num(dead)+" 条 · 撤回失败 "+num(failed)+" 条","Dead letters "+num(dead)+" · Failed retractions "+num(failed));
    primary = "inspect-delivery";
  } else if (paused || unknown) {
    title = paused ? t("存在暂停采集的节点","Collection paused on some nodes") : t("采集状态待核实","Check collection status");
    description = paused ? t(num(paused)+" 台节点使用暂停策略，请确认符合当前安排。","Nodes with a paused policy · "+num(paused)+". Check the schedule.") :
      t("容量或队列上报不完整，暂时无法判断积压。","Quota or queue data is incomplete. Backlog is uncertain.");
    primary = paused ? "inspect-nodes" : "inspect-health";
  } else if (watch.length) {
    title = t("有未结案件待跟进","Open cases need follow-up");
    description = t("按优先级核对负责人、交接进度与证据期限。","Check ownership, handoffs and retention deadlines in priority order.");
    primary = "inspect-cases";
  } else if (empty) {
    title = t("探针已接入，等待首次访问","Sensors connected, awaiting first activity");
    description = t("核对节点策略和采集范围。收到请求或命令后会显示趋势与会话。","Check node policies and collection scope. Trends appear after the first request or command.");
    primary = "inspect-nodes";
  } else {
    title = t("暂无待调查告警","No open alerts");
    description = t("近 15 分钟活跃 "+num(counts.active || 0)+" 个会话。可从最近活动核对访问记录。","Active sessions in the last 15 minutes · "+num(counts.active || 0)+". Review the latest activity.");
    primary = "inspect-activity";
  }
  const tone = capacity ? "danger" : needsNodes || unknown ? "warn" : "good";
  const status = [sensors.length ? t("近 90 秒心跳 ","Heartbeats in 90s ")+num(fresh)+" / "+num(sensors.length) :
    t("等待探针首次上报","Awaiting first sensor report")];
  if (pending != null) status.push(t("已上报待发 ","Reported backlog ")+num(pending));
  if (unknown) status.push(t("上报不全","Partial data"));
  updateReading($("brief-status"), status.join(" · "), tone);
  $("brief-title").textContent = title;
  $("brief-description").textContent = description;
  $("overview-panel").dataset.priority = capacity || urgent ? "urgent" : alerts || tone === "warn" || dead || failed ? "attention" : "normal";
  for (const [id, visible, label] of [
    ["inspect-health", capacity || unknown, t("检查容量","Check capacity")],
    ["view-alerts", alerts, t("调查告警","Review alerts") + (primary === "view-alerts" ? "" : " · "+num(alerts))],
    ["inspect-nodes", needsNodes || empty, t("检查节点","Check nodes")],
    ["inspect-delivery", dead || failed, t("复核通知","Review delivery")+" · "+num(dead+failed)],
    ["inspect-cases", watch.length, urgent ? t("查看优先案件","Priority cases") : t("案件队列","Case queue")],
    ["inspect-activity", primary === "inspect-activity", t("查看最近活动","Latest activity")]
  ]) {
    const btn = $(id);
    btn.hidden = !visible;
    btn.classList.toggle("primary", id === primary);
    btn.textContent = label;
  }
  $("inspect-cases").onclick = () => urgent ? focusOverview("duty-watch") : openTab("case-queue");
  $("inspect-delivery").onclick = () => openTab("operations", {deliveryStatus:dead ? "dead_letter" : "retraction_failed"});
  $("overview-patterns").hidden = empty;
  $("overview-recent").hidden = !data.recent?.length;
  $("inspect-activity").hidden ||= !data.recent?.length;
  $("active-count").textContent = "近 15 分钟活跃 " + num(counts.active || 0);
  $("hit-description").textContent = t("命中信号会话 ","Sessions with hit signals ")+num(counts.planted || 0);
  $("reading-scope").textContent = t("统计口径 · 当前留存，含白名单来源","Counting rules · Retained records, including allowlisted sources");
  $("reading-definitions").textContent = t(
    "事件按请求或命令计数，活跃会话按最近一次活动计算。凭据使用按带凭据编号的事件计数，命中信号按会话去重。待调查只统计尚未接手的告警。清理与补传会改变统计。",
    "Events count requests or commands. Activity uses the last session timestamp. Credential uses count events with a credential ID. Hit signals count distinct sessions. Only unacknowledged alerts are open. Pruning and delayed reports can change totals.");
  $("recent-scope").textContent = t("按发生时间倒序，最多 40 条。选择一行查看会话。","Up to 40 events, newest occurrence first. Select a row to review its session.");
  $("sensor-caption").textContent = t("探针心跳明细 · 超时 ","Sensor heartbeats · Stale ")+num(stale)+" / "+num(sensors.length);
  const capabilities = $("capability-list");
  capabilities.replaceChildren();
  const rows = [
    ["策略", summary ? `观察 ${num(summary.modes.observe)}，交互验证 ${num(summary.modes.adaptive)}，暂停 ${num(summary.modes.paused)}` : `默认：${labels[data.policy.mode]}`],
    ["节点", summary ? `${num(summary.online)} 在线 / ${num(summary.registered)} 已注册` : status[0]],
    ["待发送", pending == null ? t("有效上报不足","No fresh reports") : t("有效上报中 ","Fresh reports · ")+num(pending)+t(" 条事件"," events")]
  ];
  for (const [label, description] of rows) {
    const row = node("div", undefined, "capability-row");
    row.append(node("dt", label), node("dd", description));
    capabilities.append(row);
  }
}

function focusOverview(id) {
  const target = $(id);
  target.tabIndex = -1;
  target.focus({preventScroll:true});
  target.scrollIntoView({block:"start"});
}

function healthStorageText(storage) {
  const size = (bytes) => bytes == null ? "未知" : num(Math.floor(bytes / 1048576)) + " MiB";
  const replica = storage.replica_configured
    ? (storage.replica_ready ? "副本可用" : "副本不可用") + "，可用空间 " + size(storage.replica_free_bytes)
    : "未配置副本";
  return (storage.primary_readable ? "主库可读" : "主库不可读") + "，可用空间 " + size(storage.primary_free_bytes) +
    " · " + replica + " · 每卷最低 " + size(storage.minimum_free_bytes);
}
function healthReason(storage) {
  return { storage_unavailable: "检查主库和数据目录", disk_pressure: "磁盘空间低于阈值", replica_unavailable: "恢复副本不可用，暂停受保护写入" }[storage.reason] || "存储未就绪";
}
function renderControlHealth(health) {
  $("control-health").hidden = !health;
  if (!health) return;
  const { storage, readings, tls } = health;
  updateReading($("health-ready"), storage.ready ? "存储就绪" : healthReason(storage), storage.ready ? "good" : "danger");
  $("health-storage").textContent = healthStorageText(storage);
  const notices = [];
  const tlsLabels = { disabled: "中心未启用 TLS", unknown: "证书状态未知", expired: "证书已过期", not_yet_valid: "证书尚未生效", expires_soon: "证书将在 14 天内到期", within_window: "证书在有效期内" };
  const tlsText = tlsLabels[tls.state] || "证书状态未知";
  if (!["disabled", "within_window"].includes(tls.state)) notices.push(tlsText);
  const backup = health.control_backup;
  const rehearsal = backup?.state === "recorded" ? "最近一次中心备份试恢复 " + fmtTime(backup.verified_at) : "未收到可验证的中心备份试恢复记录";
  if (backup?.state === "unknown") notices.push("中心备份试恢复记录无法核验");
  if (health.retention_archive_required) notices.push("已要求归档先行，中心自动清理已停用。请运行 storage check，定期停机核验归档并执行留存维护。");
  $("health-coverage").textContent = tlsText + (tls.not_after ? "，到期时间 " + fmtTime(tls.not_after) : "") +
    " · 中心留存配置 " + num(health.retention_days) + " 天 · " + rehearsal + " · 检查于 " + fmtTime(health.checked_at);
  const capacity = $("health-capacity");
  let index = 0;
  $("health-readings").hidden = !readings;
  if (!readings) {
    capacity.replaceChildren();
    notices.push("未能读取容量和队列，接纳状态未知");
  } else {
    const estimate = readings.events_exhaustion_seconds;
    const trend = estimate == null ? "近 5 分钟无新增留存，暂无预测" :
      estimate === 0 ? "新增普通事件已达上限" :
      "按近 5 分钟速度且不清理，约 " + num(Math.ceil(estimate / 60)) + " 分钟后满";
    for (const [label, quota, note] of [
      ["普通事件", readings.ordinary, trend],
      ["SSH 连接记录", readings.ssh_lifecycle, "每个节点还有独立限额"],
      ["内部 Agent 动作", readings.agent, "与普通事件分开计数"]
    ]) {
      const full = quota.remaining === 0;
      // Keep the progress element mounted to interpolate between readings.
      let card = capacity.children[index++];
      if (!card) {
        card = node("article");
        const meter = node("progress");
        meter.setAttribute("aria-label", label + "已用容量");
        card.append(node("strong"), meter, node("span"), node("small"));
        capacity.append(card);
      }
      const [title, meter, amount, caption] = card.children;
      card.classList.toggle("full", full);
      card.classList.toggle("near-limit", !full && quota.capacity > 0 && quota.retained >= quota.capacity * .8);
      meter.max = quota.capacity;
      meter.value = Math.min(quota.retained, quota.capacity);
      meter.style.setProperty("--used", (100 * meter.position) + "%");
      title.textContent = label + (full ? " · 已满" : " · 剩余 " + num(quota.remaining));
      amount.textContent = "已用 " + num(quota.retained) + " / " + num(quota.capacity);
      caption.textContent = note;
      if (full) notices.push(label + "已满");
      else if (quota.capacity > 0 && quota.retained >= quota.capacity * 0.8) notices.push(label + "已使用 " + num(Math.floor(100 * quota.retained / quota.capacity)) + "%，请检查留存与备份");
    }
    const q = readings.queues;
    const expected = q.fresh + q.stale + q.unknown;
    $("health-queues").textContent = expected
      ? "近 90 秒队列上报 " + num(q.fresh) + " / " + num(expected) +
        (q.fresh ? "，有效上报中待发 " + num(q.pending) + " 条" : "，积压未知") +
        " · 过期 " + num(q.stale) + " · 未上报 " + num(q.unknown) + " · 暂停策略 " + num(readings.paused_nodes) + " 台"
      : "尚无有效注册节点，队列状态未知";
    if (readings.offline_nodes) notices.push(num(readings.offline_nodes) + " 台节点心跳不全");
    if (q.full_lanes) notices.push(num(q.full_lanes) + " 条采集队列已满");
    if (q.unknown + q.stale) notices.push("部分队列状态未知");
    const limited = Object.values(readings.nodes).filter((item) => item.queues && !item.ssh_lifecycle_remaining).length;
    if (limited && readings.ssh_lifecycle.remaining) notices.push(num(limited) + " 台节点的 SSH 连接记录已达限额");
    if (readings.dead_letters) notices.push(num(readings.dead_letters) + " 条通知进入死信");
    const gateway = Object.values(readings.nodes).map(item => item.agent_dead).filter(r => r?.state === "fresh" && r.summary);
    const isolated = gateway.reduce((n, r) => n + r.summary.total, 0);
    const saturated = gateway.filter(r => r.summary.total >= r.summary.limit).length;
    if (isolated) notices.push("已上报的 Agent 节点有 " + num(isolated) + " 条记录被隔离，请到内部代理核查");
    if (saturated) notices.push(num(saturated) + " 台 Agent 的隔离队列已满");
    if (readings.retraction_failed) notices.push(num(readings.retraction_failed) + " 条通知撤回失败");
    $("health-dead").hidden = !readings.dead_letters;
    $("health-retractions").hidden = !readings.retraction_failed;
  }
  $("health-warning").hidden = !notices.length;
  $("health-warning").textContent = notices.join(" · ");
}
function renderQueueStatus(identity, health) {
  if (!health?.queues) return;
  identity.append(node("small", "SSH 连接记录可新增 " + num(health.ssh_lifecycle_remaining) + " 条"));
  for (const protocol of ["http", "ssh"]) {
    const report = health.queues[protocol];
    const usage = report.usage;
    let detail = report.state === "stale" ? "上报过期，最后收到 " + fmtTime(report.reported_at) : "未收到容量上报";
    if (usage) {
      const lane = (sample) => num(sample.depth) + "/" + num(usage.capacity_per_lane) + (sample.depth >= usage.capacity_per_lane ? " 已满" : "");
      detail = "普通 " + lane(usage.ordinary);
      if (protocol === "ssh" || usage.lifecycle.depth) detail += "，连接记录 " + lane(usage.lifecycle);
    }
    identity.append(node("small", protocol.toUpperCase() + " 队列 · " + detail));
  }
}
function renderRuntimeStatus(status) {
  renderControlHealth(status?.health);
  $("runtime-status").hidden = !status;
  if (!status) return;
  const { node_summary: summary, agent, decoys, notifications } = status;
  $("runtime-node-summary").textContent = `已注册 ${num(summary.registered)} 台，在线 ${num(summary.online)} 台，已吊销 ${num(summary.revoked)} 台；${num(summary.overrides)} 台有效节点使用专属策略。`;
  const agentState = agent.gateway_online_nodes ? `${num(agent.gateway_online_nodes)} 台网关心跳正常` : agent.gateway_seen_nodes ? "已接入的网关心跳超时" : "尚未收到网关心跳";
  $("runtime-agent").textContent = `${agentState}；已配置 ${num(agent.baselines)} 条基线，留存 ${num(agent.actions)} 条动作，待发送 ${num(agent.pending)} 条。${agent.actions ? `最近动作 ${fmtTime(agent.last_action_at)}。` : "尚未观察到 Agent 动作。"}`;
  $("runtime-decoys").textContent = `${num(decoys.http_active)} 个有效 HTTP 诱饵，其中 ${num(decoys.http_discoverable)} 个提供公开发现路径。${decoys.http_discoverable ? "已生成路径不代表客户端读取。" : "当前没有可从业务线索发现的受管 HTTP 诱饵。"}`;
  const deliveries = notifications.deliveries;
  $("runtime-notifications").textContent = `${notifications.connectors ? `${num(notifications.active)} 个已启用连接器，${num(notifications.pending_approval)} 个待审批` : "尚未配置通知目的地"}；待发送 ${num((deliveries.pending || 0) + (deliveries.sending || 0))} 条，已送达 ${num(deliveries.delivered || 0)} 条，死信 ${num(deliveries.dead_letter || 0)} 条，重放待审批 ${num(deliveries.replay_approval || 0)} 条。`;
  const rows = $("effective-policy-rows"); rows.replaceChildren();
  for (const item of status.nodes) {
    const policy = item.effective_policy, row = node("tr"), identity = node("td"), current = node("td");
    identity.append(node("strong", item.label), node("small", item.id));
    if (item.revoked) identity.append(node("span", "凭据已吊销", "badge warn"));
    if (!item.revoked) renderQueueStatus(identity, status.health?.readings?.nodes[item.id]);
    if (item.workflow) {
      const health = ["http", "ssh", "mcp"].map((protocol) => {
        const service = item.workflow[protocol];
        const label = service.ready ? "链路就绪" : !service.reported ? "未上报" : !service.fresh ? "上报过期" : service.enabled ? "能力已上报" : "未启用";
        return `${protocol.toUpperCase()} ${label}`;
      });
      identity.append(node("small", health.join(" · ")));
      identity.append(node("small", item.workflow.last_verified_at ? `最近回执 ${fmtTime(item.workflow.last_verified_at)}` : "尚未验证回执"));
    }
    current.append(node("span", labels[policy.mode], "badge"), node("small", `版本 ${policy.version}；${policy.expires_at ? `到期 ${fmtTime(policy.expires_at)}` : "未设置到期时间"}`));
    if (policy.narrative_profile) current.append(node("small", `叙事表层：${policy.narrative_profile}`));
    row.append(identity, node("td", item.policy_source === "override" ? "节点专属" : "继承中心默认"), current, node("td", policy.mode === "adaptive" && policy.challenge_enabled && policy.sample_percent > 0 ? `投放，采样 ${policy.sample_percent}%` : `未投放；配置采样 ${policy.sample_percent}%`));
    rows.append(row);
  }
  $("effective-policy-empty").hidden = status.nodes.length > 0;
}
const restoreButtons = document.querySelectorAll("#workflow-breakdown [data-stage]");
async function openSessionQueue(stage = "", classification = "") {
  if (!operatorTabAllowed("sessions")) return;
  $("restore-stage").value = stage;
  $("classification").value = classification;
  $("node-filter").value = "";
  $("source-filter").value = "all";
  $("session-query").value = "";
  sessionBrowse.query = "";
  sessionBrowse.scope = "";
  sessionBrowse.pending = false;
  sessionBrowse.current = false;
  $("session-search-back").hidden = true;
  state.sessionListRequest++;
  state.offset = state.activityOffset = state.sshOffset = 0;
  state.selected = null;
  state.detailRequest++;
  $("detail").hidden = true;
  $("detail-empty").hidden = false;
  $("detail-empty").querySelector("h3").textContent = "请选择会话";
  $("detail-empty").querySelector("p").textContent = consoleText("选择会话，核对行为与证据。","Select a session to inspect behavior and evidence.");
  clearEvidence();
  await openTab("sessions");
  if (state.tab === "sessions") {
    if (stage) $("restore-stage").focus();
    else if (classification) $("classification").focus();
  }
}
for (const button of restoreButtons) button.onclick = () => openSessionQueue(button.dataset.stage);
$("inspect-job").onclick = () => openSessionQueue("job_denied");
$("inspect-restore").onclick = () => openSessionQueue("restore_write_attempt");
$("inspect-suspected").onclick = () => openSessionQueue("", "suspected_agent");
$("inspect-health").onclick = () => focusOverview("control-health");
$("inspect-activity").onclick = () => focusOverview("overview-recent");

function renderSessionShortcuts(counts) {
  const t = consoleText;
  $("shortcut-caption").textContent = t("留存会话 · 可重叠","Retained sessions · May overlap");
  const shortcuts = [
    ["inspect-job", counts.job_denied, t("HTTP / SSH 提交被拒","HTTP / SSH denied")],
    ["inspect-restore", counts.restore_write_attempt, t("MCP 提交被拒","MCP denied")],
    ["inspect-suspected", counts.suspected, t("疑似 Agent","Possible agent")]
  ];
  $("workflow-shortcuts").hidden = !shortcuts.some(([,count]) => count);
  for (const [id,count,label] of shortcuts) {
    $(id).hidden = !count;
    $(id).textContent = label+" · "+num(count || 0);
  }
  const workflows = [
    ["handoff-panel", t("跨协议交接","Handoffs")],
    ["job-panel", t("只读工单","Read-only jobs")],
    ["restore-panel", t("MCP 恢复","MCP restores")]
  ];
  const visible = [];
  for (const [id, label] of workflows) {
    const hasData = Array.from($(id).querySelectorAll("[data-stage]")).some(btn => counts[btn.dataset.stage]);
    $(id).hidden = !hasData;
    if (hasData) visible.push(label);
  }
  $("workflow-breakdown").hidden = !visible.length;
  $("workflow-caption").textContent = t("按阶段核对会话","Review sessions by stage")+" · "+visible.join(" / ");
}

function renderWatch({watch,capacity_trend:trend}){
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const list=$("duty-watch");
  list.hidden=!watch?.length||!operatorTabAllowed("workflow");
  if(!list.contains(document.activeElement)){
    const head = node("header");
    head.append(node("h2",t("优先复核","Priority cases")), node("small",t("未结案件按优先级展示，最多 3 项","Up to 3 highest-ranked open cases")));
    list.replaceChildren(head);
    for(const c of watch||[]){
      const reasons=[];
      if(c.severity==="high")reasons.push(t("高危告警","High severity"));
      if(c.business_change)reasons.push(t("业务变更或拒绝信号","Business change or denial signal"));
      const step={created:["立案","Opened"],claim:["认领","Claimed"],assign:["分派","Assigned"],release:["释放","Released"],reopen:["重开","Reopened"]}[c.last_action];
      if(step)reasons.push(t("上一步 ","Last action ")+t(...step));
      if(c.outstanding)reasons.push(t("交接未兑换","Unredeemed handoff"));
      if(c.expiring)reasons.push(t("距留存期限不足六小时或已到期","Retention due within six hours or overdue"));
      if(c.missing)reasons.push(t("锚点缺失","Anchor missing"));
      const owner=c.owner||t("未分派","Unassigned");
      const btn=actionButton(t("核对案件 ","Review ")+c.case_id.slice(0,8),async()=>{
        const token=state.token;
        await openTab("workflow",{workflowSession:c.session});
        if(token===state.token&&state.tab==="workflow"&&timeline.session===c.session)await openInvestigationCase(c.event,c.case_id);
      });
      const row=node("div",undefined,"watch-row");
      if(c.expiring || c.severity==="high")row.classList.add("urgent");
      const info=node("div");
      info.append(node("span",reasons.join(" · ")),node("small",owner+" · "+fmtTime(c.updated_ms/1000)));
      row.append(btn,info);
      list.append(row);
    }
  }
  const box=$("capacity-trend");
  const last=trend?.points?.at(-1);
  box.hidden=!last;
  if(!last){box.replaceChildren();return;}
  const summary=box.querySelector("summary") || node("summary");
  summary.textContent=t("容量与断线风险","Capacity and outages")+" · "+num(last.retained)+" / "+num(trend.capacity)+" · "+t("心跳超时 ","Stale sensors ")+num(last.offline)+(trend.stale?t(" · 样本过期"," · Stale sample"):"");
  if (!summary.parentNode) box.append(summary);
  while (summary.nextSibling) summary.nextSibling.remove();
  box.append(node("p",fmtTime(last.at)+" · "+t("在线探针积压 ","Online backlog ")+last.pending+" · "+t("净变化 ","Change ")+(trend.backlog_windows?trend.backlog_change:"—")+" · "+trend.windows+t(" 个五分钟窗口"," five-minute windows")));
  const f=trend.flow,quality=trend.backtest;
  if(f){
    const span=f.until-f.from;
    box.append(node("p",t("最近 ","Latest ")+span+" s · "+t("新增 / 其中迟到 / 自动清理 ","Accepted / late subset / pruned ")+f.accepted+" / "+f.late+" / "+f.removed));
    const names={normal:["常规","Ordinary"],late:["迟到","Late"],investigation:["调查并行","With investigation"]};
    for(const [k,c] of Object.entries(f.cohorts||{}))box.append(node("p",t(...names[k])+" · P95 "+(c.p95_us/1000).toFixed(2)+" ms · "+t("计时 / 请求 ","Timed / requests ")+c.sampled+"/"+c.attempts+t(" · 拒收 / 其中容量 "," · Refusals / capacity ")+c.refused+"/"+c.capacity_refusals+t(" · 重放 / 失败 "," · Replay / failure ")+c.replayed+"/"+c.failed));
    box.append(node("small",t("按写入开始时是否正在查询案件、时间线或事件优先分组。迟到含时钟偏差，未标时间的常规请求可能包含补传。","Overlapping case, timeline or search reads take precedence. Skew can look late. Untimed ordinary traffic may include catch-up.")));
  }
  if(quality?.count)box.append(node("p",t("下五分钟回测 ","Next five-minute backtest ")+quality.count+t(" 窗 · 平均绝对误差 "," windows · MAE ")+quality.mae_events.toFixed(1)+t(" 条 · 报准 / 误报 / 漏报 "," events · Hits / false / missed ")+quality.hits+" / "+quality.false_alerts+" / "+quality.missed_alerts+(quality.hits?t(" · 平均提前 "," · Mean lead ")+quality.lead_seconds+" s":"")));
  if(last.retained+last.pending>=trend.capacity||last.offline)box.append(node("p",t("普通事件、会话时间线和交接证据可能不全。请核对队列、保留策略和归档。","Interaction records, timelines and handoff evidence may be incomplete. Check queues, retention and archives."),"auto-caution"));
  if(trend.stale||!trend.hours)box.append(node("p",t("缺少近期连续样本，暂不预测。","Recent observations insufficient for a forecast.")));
  else{
    const labels=[t("低","Low"),t("中","Median"),t("高","High")];
    for(const [i,h] of trend.hours.entries())box.append(node("p",labels[i]+" · "+Math.round(trend.net_per_hour[i])+t(" 条净增/小时"," net events/hour")+" · "+(h==null?t("当前未增长","No growth"):h.toFixed(2)+t(" 小时至满"," h to capacity"))));
    box.append(node("small",t("按近一小时净留存变化估算，含补传与清理。断线时未计入的积压可能缩短可用时间。","Based on net retention in the last hour, including replay and cleanup. Offline queues may reduce headroom.")));
  }
}

// Review and response generation have distinct endpoints, counters and
// budgets. Keep this strip on the overview snapshot, with no per-slot reads.
const dutyAI = (() => {
  const strip = node("section",undefined,"duty-ai");
  strip.id = "duty-ai";
  strip.hidden = true;
  strip.setAttribute("translate","no");
  $("duty-watch").before(strip);
  function line(note, action) {
    const row = node("div"), title = node("strong"), status = node("span","", "badge");
    const head = node("div"), button = node("button",undefined,"text-button");
    button.type = "button";
    button.onclick = action;
    head.append(title,status);
    note.hidden = false;
    row.append(head,note,button);
    strip.append(row);
    return {row,title,status,note,button};
  }
  const review = line($("model-state"), () => {
    if (state.tab === "overview" && operatorTabAllowed("automation")) {
      automationDesk.openSlot(dutySnapshot?.review_ai?.first_pending_slot);
    }
  });
  const narrative = line($("model-budget"), () => {
    if (state.tab !== "overview") return;
    if (canOpenModelAccess()) openTab("model-access");
    else if (operatorTabAllowed("audit")) openTab("audit");
  });
  function canOpenModelAccess() {
    return !!workspaceTitles["model-access"] && operatorTabAllowed("model-access");
  }
  function clear() {
    strip.hidden = true;
    for (const item of [review,narrative]) item.note.textContent = item.status.textContent = "";
  }
  function render({review_ai:ai, model, llm_calls_today:today}) {
    const t = consoleText;
    if (!state.token || !siteAdministrator() || !operatorTabAllowed("overview")) return clear();
    const count = n => Number.isSafeInteger(n) && n >= 0 ? num(n) : "—";
    const usage = (n,limit) => t("今日预留（UTC）","Reserved today (UTC) ")+count(n)+" / "+count(limit);
    review.row.hidden = !operatorTabAllowed("automation");
    narrative.row.hidden = !model;
    strip.hidden = review.row.hidden && narrative.row.hidden;
    if (!review.row.hidden) {
      review.title.textContent = t("AI 自动研判","AI review");
      const exhausted = ai?.daily_limit > 0 && ai.used_today >= ai.daily_limit;
      const waiting = !!ai?.pending_rules, failed = ai?.failed === true;
      const configured = ai?.configured === true;
      const status = ai?.configured == null ? t("状态未知","Unknown") :
        !configured ? t("接入配置待检查","Check setup") :
        failed ? t("执行失败","Run failed") :
        ai.busy ? t("正在执行","Processing") :
        exhausted ? t("已达日限额","Daily limit reached") :
        waiting ? t("待处理","Pending") :
        ai.enabled_rules ? t("已配置","Configured") : t("无启用规则","No active rules");
      updateReading(review.status,status,failed ? "danger" : !configured || waiting || exhausted ? "warn" : ai.busy ? "good" : "");
      const facts = [t("启用规则 ","Active rules ")+count(ai?.enabled_rules),t("待处理规则 ","Pending rules ")+count(ai?.pending_rules)];
      if (ai?.busy && failed) facts.push(t("正在执行","Processing"));
      if (ai?.daily_limit != null) facts.push(t("共享额度 · ","Shared budget · ")+usage(ai.used_today,ai.daily_limit));
      review.note.textContent = facts.join(" · ");
      review.button.textContent = waiting ? t("处理待办","Review pending") : t("查看研判","Open reviews");
    }
    if (model) {
      narrative.title.textContent = t("AI 仿真应答","AI responses");
      const configured = model.configured ?? model.enabled;
      const status = configured == null ? t("状态未知","Unknown") :
        !configured ? t("模型未配置","Unconfigured") :
        model.daily_limit > 0 && today >= model.daily_limit ? t("已达日限额","Daily limit reached") :
        t("已配置","Configured");
      updateReading(narrative.status,status,!configured || model.failures || model.daily_limit > 0 && today >= model.daily_limit ? "warn" : "");
      narrative.note.textContent = t("本次启动以来成功 / 失败 / 跳过 ","Since startup · Success / failed / skipped ")+
        [model.successes,model.failures,model.skipped].map(count).join(" / ")+" · "+usage(today,model.daily_limit);
      narrative.button.hidden = !canOpenModelAccess() && !operatorTabAllowed("audit");
      narrative.button.textContent = canOpenModelAccess() ? t("模型接入","Model setup") : t("核对审计","Audit log");
    }
  }
  new MutationObserver(() => {
    if ($("notice").dataset.overviewError) strip.hidden = true;
  }).observe($("notice"),{attributes:true,attributeFilter:["data-overview-error"]});
  return {render,clear};
})();

let dutySnapshot;
function renderOverview(data) {
  const {counters, sensors, policy, runtime_status, server_time, coverage, watch, capacity_trend} = data;
  dutySnapshot = {counters, sensors, policy, runtime_status, server_time, coverage, watch, capacity_trend, recent:{length:data.recent?.length},
    model:data.model,review_ai:data.review_ai,llm_calls_today:data.llm_calls_today};
  renderWatch(data);
  renderWalkthrough(data);
  renderSessionShortcuts(data.counters);
  for (const button of restoreButtons) {
    const count = data.counters[button.dataset.stage] || 0;
    button.querySelector("strong").textContent = num(count);
    button.disabled = !count;
  }
  renderOperationalSummary(data);
  updateReading($("sessions-count"), num(data.counters.sessions ?? 0));
  updateReading($("events-count"), num(data.coverage?.events_retained ?? data.counters.interactions ?? 0));
  $("event-coverage").textContent = "请求与命令";
  if (data.coverage) {
    const { risk_assessed, events_retained } = data.coverage;
    $("event-coverage").textContent = `已评估风险 ${num(risk_assessed ?? 0)} / ${num(events_retained ?? 0)} 条`;
  }
  updateReading($("planted-count"), num(data.counters.credential_uses || 0));
  updateReading($("alerts-open-count"), num(data.counters.alerts_open || 0));
  $("review-signals").classList.toggle("hot", !!data.counters.credential_uses);
  if (!$("recent-rows").contains(document.activeElement)) renderRecent(data.recent || []);
  $("current-mode").textContent = `中心默认：${labels[data.policy.mode]}`;
  $("mode-description").textContent = data.policy.expires_at ? `有效至 ${fmtTime(data.policy.expires_at)}，到期回到观察` : "未设置到期时间";
  dutyAI.render(data);
  renderRuntimeStatus(data.runtime_status);
  const sensorList = $("sensors"); sensorList.replaceChildren();
  if (!data.sensors.length) sensorList.append(node("p", "等待探针心跳。启动 sensor 服务后会自动注册。", "muted"));
  for (const sensor of data.sensors) {
    const row = node("div", undefined, "sensor-row");
    const online = data.server_time - sensor.last_seen < 90;
    row.append(node("strong", sensor.id), node("span", `${online ? "在线" : "心跳超时"} · ${fmtTime(sensor.last_seen)}`), node("span", `待发送事件 ${num(sensor.pending)}`)); sensorList.append(row);
  }
  renderStages(data.states);
  updateActivity(data);
  document.querySelector('[data-jump="alerts"]').classList.toggle("hot", !!data.counters.alerts_open);
  $("last-sync").textContent = consoleText("更新于 ","Updated ") + new Date(data.server_time*1000).toLocaleTimeString(document.documentElement.lang, {hour12:false});
}

// Only retain the displayed aggregate counts between range changes.
let activityHours = [], pickedHour=null;
function updateActivity(data) {
  const start = Math.floor(data.server_time / 3600) * 3600 - 23 * 3600;
  const counts = new Map(data.timeline.map(p => [p.hour, p.count]));
  activityHours = Array.from({length:24}, (_, i) => {
    const hour = start + i * 3600;
    return {hour, count:counts.get(hour) || 0};
  });
  drawActivity();
}
function vector(parent, tag, attrs) {
  const el = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [key, value] of Object.entries(attrs)) el.setAttribute(key, value);
  parent.append(el);
  return el;
}
function drawActivity() {
  const svg = $("activity"), n = Number($("activity-range").value);
  $("hour-detail").hidden = true;
  const series = activityHours.slice(-n);
  if (!series.length) return;
  if(!series.some(item=>item.hour===pickedHour))pickedHour=null;
  const peak = Math.max(...series.map(p => p.count));
  const total = series.reduce((sum, p) => sum + p.count, 0);
  const t = consoleText;
  // The last bucket is still filling. Compare two complete hours only.
  const last = series.at(-2).count, delta = last - series.at(-3).count;
  const summary = t(num(total)+" 条留存事件 · 小时峰值 "+num(peak),num(total)+" retained events · Hourly peak "+num(peak));
  const change = delta ? (delta > 0 ? "+" : "−")+num(Math.abs(delta)) : t("持平","No change");
  const comparison = t("上一完整小时 ","Last full hour ")+num(last)+t(" · 较前一小时 "," · vs previous ")+change;
  const current = t("当前小时未结束 · ","Hour in progress · ")+num(series.at(-1).count);
  $("activity-comparison").replaceChildren(node("span", comparison),node("span",current));
  $("activity-summary").textContent = summary;
  $("activity-empty").hidden = total > 0;
  svg.setAttribute("aria-label", [summary, comparison, current].join(" · "));
  svg.replaceChildren();
  const tick = Math.max(1, Math.ceil(peak / 4)), step = 800 / n;
  const tickFormat = new Intl.NumberFormat(document.documentElement.lang, {notation:"compact", maximumSignificantDigits:3});
  const scale = document.querySelector(".plot .scale"), axis = document.querySelector(".chart-labels");
  scale.replaceChildren();
  axis.replaceChildren();
  for (let i = 0; i <= 4; i++) {
    vector(svg, "line", {x1:0, x2:800, y1:i*40, y2:i*40});
    scale.append(node("span", tickFormat.format(tick * (4-i))));
  }
  series.forEach(({hour, count}, i) => {
    const height = count ? Math.max(3, count * 40 / tick) : 2;
    const width = Math.min(40, step * .55);
    const bar = vector(svg, "rect", {x:(i+.5)*step - width/2, y:160-height, width,
      height, rx:3, class:!count ? "zero" : count === peak ? "peak" : "bar"});
    bar.classList.toggle("partial",i===series.length-1);
    vector(bar, "title", {}).textContent = fmtTime(hour) + " · " + num(count) + t(" 条"," events");
    if (i % (n / 6) === 0) {
      axis.append(node("span", new Date(hour*1000).toLocaleTimeString(document.documentElement.lang, {hour:"2-digit", minute:"2-digit", hourCycle:"h23"})));
    }
  });
  hourActions();
}

function hourActions(){
  const el=$("hour-actions"),button=$("hour-open");
  el.hidden=!operatorTabAllowed("event-search");
  const series=activityHours.slice(-Number($("activity-range").value));
  const entry=series.find(item=>item.hour===pickedHour);
  const bars=$("activity").querySelectorAll("rect");
  bars.forEach((r,i)=>r.classList.toggle("picked",!!entry&&series[i]?.hour===pickedHour));
  const text=entry?new Date(entry.hour*1000).toLocaleString(document.documentElement.lang,{month:"short",day:"numeric",hour:"2-digit",minute:"2-digit",hour12:false})+" · "+entry.count+consoleText(" 次交互"," events"):consoleText("点选时段，或用 ← → 逐小时查看","Select an hour or use ← →");
  el.querySelector("small").textContent=text;
  button.textContent=entry?consoleText("检索此时段 →","Search this hour →"):consoleText("检索峰值时段 →","Search peak hour →");
  button.disabled=!entry&&!series.some(item=>item.count>0);
  button.onclick=()=>{
    const hour=entry||series.reduce((best,v)=>!best||v.count>=best.count?v:best,null);
    if(hour)openTab("event-search",{eventHour:hour.hour});
  };
}
function chooseHour(i){
  const series=activityHours.slice(-Number($("activity-range").value));
  const item=series[Math.max(0,Math.min(series.length-1,i))];
  pickedHour=item?.hour??null;hourActions();
}
$("activity").addEventListener("click",event=>{
  const {left,width}=$("activity").getBoundingClientRect();
  if(width)chooseHour(Math.floor((event.clientX-left)/width*Number($("activity-range").value)));
});
$("activity").addEventListener("keydown",event=>{
  const series=activityHours.slice(-Number($("activity-range").value));
  const i=series.findIndex(h=>h.hour===pickedHour);
  if(!["Enter","ArrowLeft","ArrowRight","Home","End","Escape"].includes(event.key))return;
  event.preventDefault();
  if(event.key==="Enter")$("hour-open").click();
  else if(event.key==="Escape"){pickedHour=null;hourActions();}
  else if(event.key==="Home"||event.key==="End")chooseHour(event.key==="Home"?0:series.length-1);
  else chooseHour(i<0?series.length-1:i+(event.key==="ArrowRight"?1:-1));
});
window.addEventListener("sahara:language",()=>{
  if (!dutySnapshot || state.tab !== "overview" || !state.token) return;
  drawActivity();
  if ($("notice").dataset.overviewError) return;
  renderOperationalSummary(dutySnapshot);
  dutyAI.render(dutySnapshot);
  renderSessionShortcuts(dutySnapshot.counters);
  renderWatch(dutySnapshot);
});
new MutationObserver(()=>{
  if (!$("workspace").hidden) return;
  dutySnapshot=undefined;
  dutyAI.clear();
  activityHours=[];
  selectedStage=pickedHour=null;
  $("duty-watch").replaceChildren();
}).observe($("workspace"),{attributes:true,attributeFilter:["hidden"]});
// Use the full hour column as the hit target, including hours with no events.
function inspectHour(event) {
  const svg = $("activity");
  const {left, width} = svg.getBoundingClientRect();
  const series = activityHours.slice(-Number($("activity-range").value));
  if (!series.length || !width) return;
  const position = Math.max(0, Math.min((event.clientX-left) / width, 1));
  const index = Math.min(series.length-1, Math.floor(series.length * position));
  const {hour, count} = series[index];
  const hint = $("hour-detail");
  hint.textContent = new Date(hour*1000).toLocaleString(document.documentElement.lang, {month:"numeric", day:"numeric", hour:"2-digit", minute:"2-digit", hourCycle:"h23"}) + " · " + num(count) + consoleText(" 条"," events");
  hint.hidden = false;
  hint.style.left = Math.max(0, Math.min(position * width - hint.offsetWidth / 2, width - hint.offsetWidth)) + "px";
}
$("activity").addEventListener("pointermove", inspectHour);
$("activity").addEventListener("pointerdown", inspectHour);
$("activity").addEventListener("pointerleave", () => { $("hour-detail").hidden = true; });
$("activity").addEventListener("pointercancel", () => { $("hour-detail").hidden = true; });

// Keep legend buttons in place while the overview refreshes, including keyboard focus.
const stageNames = ["observed", "probing", "engaged", "canary"];
let selectedStage = null;
const segments = new Map();
const stageCircle = {cx:60, cy:60, r:51, pathLength:100};
vector($("stage-chart"), "circle", stageCircle);
for (const stage of stageNames) {
  const arc = vector($("stage-chart"), "circle", {...stageCircle, class:stage});
  const row = node("button", undefined, "stage " + stage);
  row.type = "button";
  row.title = "查看" + labels[stage] + "占比";
  const value = node("strong");
  row.append(node("span", labels[stage]), value);
  $("funnel").append(row);
  segments.set(stage, {arc, row, value, count:0});
  function selectStage() {
    selectedStage = selectedStage === stage ? null : stage;
    paintStages();
    showInteraction($("stage-count"));
  }
  row.onclick = arc.onclick = selectStage;
}
function paintStages() {
  const total = Array.from(segments.values()).reduce((sum, segment) => sum + segment.count, 0);
  let offset = 0;
  for (const [stage, {arc, row, value, count}] of segments) {
    value.textContent = num(count);
    row.disabled = !total;
    row.setAttribute("aria-pressed", String(selectedStage === stage));
    const share = total ? count * 100 / total : 0;
    arc.setAttribute("stroke-dasharray", share + " " + (100 - share));
    arc.setAttribute("stroke-dashoffset", -offset);
    arc.classList.toggle("dim", !!selectedStage && selectedStage !== stage);
    offset += share;
  }
  const selected = segments.get(selectedStage);
  $("stage-count").textContent = selected ? Math.round(100 * selected.count / total) + "%" : num(total);
  $("stage-caption").textContent = selected ? labels[selectedStage] : "会话";
}
function renderStages(states) {
  for (const [stage, segment] of segments) segment.count = states[stage] || 0;
  if (!stageNames.some(stage => states[stage])) selectedStage = null;
  paintStages();
}
// app.js already owns navigation on the briefing and credential buttons.
$("view-alerts").addEventListener("click",()=>alertTriage.prepare(),true);
for (const link of document.querySelectorAll("#overview-panel [data-jump]")) {
  if (link.id === "review-signals") continue;
  link.onclick = () => {
    // The overview includes records from suppressed sources, unlike the default lists.
    if (link.dataset.jump === "alerts") alertTriage.prepare();
    if (link.dataset.jump === "sessions") return openSessionQueue();
    openTab(link.dataset.jump);
  };
}
$("activity-range").addEventListener("change", () => {
  drawActivity();
  showInteraction($("activity"));
});
$("inspect-nodes").addEventListener("click", () => openTab("nodes"));
