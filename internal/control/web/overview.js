"use strict";

function renderOperationalSummary(data) {
  const offline = data.sensors.filter((sensor) => data.server_time - sensor.last_seen >= 90);
  const pending = data.sensors.reduce((total, sensor) => total + sensor.pending, 0);
  const planted = data.counters.planted || 0;
  const uses = data.counters.credential_uses || 0;
  const active = data.counters.active || 0;
  if (data.counters.job_denied) {
    $("brief-title").textContent = `${num(data.counters.job_denied)} 个 HTTP 或 SSH 会话尝试提交只读计划`;
    $("brief-description").textContent = "写入已拒绝。请核对授权测试和自动化任务，再决定是否处置。";
  } else if (data.counters.restore_write_attempt) {
    $("brief-title").textContent = `${num(data.counters.restore_write_attempt)} 个会话尝试越权提交恢复计划`;
    $("brief-description").textContent = `全部请求已拒绝。请排除授权演练和自动化测试。未关闭告警 ${num(data.counters.alerts_open || 0)} 条。`;
  } else if (planted || uses) {
    $("brief-title").textContent = planted ? `${num(planted)} 个会话出现诱饵命中` : `投放凭据被使用 ${num(uses)} 次`;
    $("brief-description").textContent = `近 15 分钟活跃 ${num(active)}。未关闭告警 ${num(data.counters.alerts_open || 0)}。`;
  } else if (data.counters.sessions) {
    $("brief-title").textContent = `${num(data.counters.sessions)} 个会话`;
    $("brief-description").textContent = `近 15 分钟活跃 ${num(active)}。未关闭告警 ${num(data.counters.alerts_open || 0)}。`;
  } else {
    $("brief-title").textContent = "暂无会话";
    $("brief-description").textContent = "节点上线后，最近活动将显示在下方。";
  }
  $("brief-status").textContent = offline.length ? "节点超时" : data.sensors.length ? "在线" : "等待节点";
  $("brief-status").className = `badge ${offline.length ? "warn" : data.sensors.length ? "good" : ""}`;
  const attention = $("attention-list"); attention.replaceChildren();
  function item(title, description, buttonLabel, tab, tone, callback) {
    const row = node("article", undefined, "attention-item");
    const body = node("div"); body.append(node("h3", title), node("p", description));
    row.append(node("span", undefined, `attention-marker ${tone}`), body, actionButton(buttonLabel, callback || (() => openTab(tab))));
    attention.append(row);
  }
  item(data.counters.alerts_open ? `未关闭告警 ${num(data.counters.alerts_open)} 条` : "暂无未关闭告警", "核对当前待处理的告警与来源。", "告警", "alerts", data.counters.alerts_open ? "warn" : "good");
  item(planted || uses ? `诱饵命中 ${num(uses || planted)}` : "尚无凭据命中", planted || uses ? "查看被使用的投放凭据。" : "投放凭据尚未被用于认证或调用。", "诱饵命中", "aidecoy", planted || uses ? "warn" : "good", () => { openTab("aidecoy"); loadAIDecoy().catch((error) => notify(error.message, true)); });
  item(data.counters.sessions ? `会话 ${num(data.counters.sessions)}` : "尚无会话", "按时间查看请求与命令。", "会话", "sessions", data.counters.sessions ? "good" : "");
  const summary = data.runtime_status?.node_summary;
  item(summary ? `${num(summary.online)} / ${num(summary.registered)} 节点在线` : offline.length ? `${num(offline.length)} 个探针心跳超时` : data.sensors.length ? `${num(data.sensors.length)} 个探针在线` : "尚未收到心跳",
    pending ? `${num(pending)} 条事件待发送，中心计数可能滞后。` : "心跳正常的节点可继续上报。", "节点", "nodes", offline.length || pending ? "warn" : "good");
  const capabilities = $("capability-list"); capabilities.replaceChildren();
  const rows = [
    ["策略", summary ? `观察 ${num(summary.modes.observe)}，交互验证 ${num(summary.modes.adaptive)}，暂停 ${num(summary.modes.paused)}` : `默认：${labels[data.policy.mode]}`],
    ["节点", summary ? `${num(summary.online)} 在线 / ${num(summary.registered)} 已注册` : (data.sensors.length ? `${num(data.sensors.length - offline.length)} / ${num(data.sensors.length)} 路心跳正常` : "无心跳")],
    ["处置", "可在会话页限时封禁来源，或加入忽略名单"]
  ];
  for (const [label, description] of rows) { const row = node("div", undefined, "capability-row"); row.append(node("dt", label), node("dd", description)); capabilities.append(row); }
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
  const badge = $("health-ready");
  badge.textContent = storage.ready ? "存储就绪" : healthReason(storage);
  badge.className = "badge " + (storage.ready ? "good" : "danger");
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
  capacity.replaceChildren();
  $("health-readings").hidden = !readings;
  if (!readings) {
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
      const card = node("article", undefined, full ? "full" : "");
      const meter = node("progress");
      meter.max = quota.capacity;
      meter.value = Math.min(quota.retained, quota.capacity);
      meter.setAttribute("aria-label", label + "已用容量");
      card.append(node("strong", label + (full ? " · 已满" : " · 剩余 " + num(quota.remaining))),
        meter, node("span", "已用 " + num(quota.retained) + " / " + num(quota.capacity)), node("small", note));
      capacity.append(card);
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
const restoreButtons = document.querySelectorAll("#restore-panel [data-stage], #job-panel [data-stage], #handoff-panel [data-stage]");
for (const button of restoreButtons) {
  button.addEventListener("click", async () => {
    $("restore-stage").value = button.dataset.stage;
    $("classification").value = "";
    $("node-filter").value = "";
    $("source-filter").value = "all";
    state.offset = 0;
    state.selected = null;
    state.detailRequest++;
    $("detail").hidden = true;
    $("detail-empty").hidden = false;
    $("detail-empty").querySelector("h3").textContent = "请选择会话";
    $("detail-empty").querySelector("p").textContent = "从列表中选择会话，核对工单的行为链。";
    clearEvidence();
    await openTab("sessions");
    if (state.tab === "sessions") {
      await loadSessions().catch((error) => notify(error.message, true));
      $("restore-stage").focus();
    }
  });
}
function renderOverview(data) {
  renderWalkthrough(data);
  $("handoff-panel").hidden = !(data.counters.handoff_ssh_offered || data.counters.handoff_mcp_offered || data.counters.handoff_mcp_joined);
  $("job-panel").hidden = !data.counters.job_offered;
  $("restore-panel").hidden = !data.counters.restore_offered;
  for (const button of restoreButtons) {
    const count = data.counters[button.dataset.stage] || 0;
    button.querySelector("strong").textContent = num(count);
    button.disabled = !count;
  }
  renderOperationalSummary(data);
  $("sessions-count").textContent = num(data.counters.sessions); $("events-count").textContent = num(data.counters.interactions);
  if (data.coverage) {
    const { risk_assessed, events_retained } = data.coverage;
    $("event-coverage").textContent = `风险评估覆盖 ${num(risk_assessed)} / ${num(events_retained)} 条留存事件`;
  }
  $("planted-count").textContent = num(data.counters.planted || data.counters.credential_uses || 0);
  $("alerts-open-count").textContent = num(data.counters.alerts_open || 0);
  $("planted-metric").classList.toggle("hot", (data.counters.planted || data.counters.credential_uses || 0) > 0);
  renderRecent(data.recent || []);
  $("current-mode").textContent = `中心默认：${labels[data.policy.mode]}`;
  $("mode-description").textContent = data.policy.expires_at ? `有效至 ${fmtTime(data.policy.expires_at)}，到期回到观察` : "未设置到期时间";
  $("model-state").hidden = true; $("model-budget").hidden = true;
  renderRuntimeStatus(data.runtime_status);
  const sensors = $("sensors"); sensors.replaceChildren();
  if (!data.sensors.length) sensors.append(node("p", "等待探针心跳。启动 sensor 服务后会自动注册。", "muted"));
  for (const sensor of data.sensors) {
    const row = node("div", undefined, "sensor-row");
    const online = data.server_time - sensor.last_seen < 90;
    row.append(node("strong", sensor.id), node("span", `${online ? "在线" : "心跳超时"} · ${fmtTime(sensor.last_seen)}`), node("span", `待发送事件 ${num(sensor.pending)}`)); sensors.append(row);
  }
  $("funnel").replaceChildren();
  for (const stage of ["observed", "probing", "engaged", "canary"]) { const row = node("div", undefined, "funnel-row"); row.append(node("span", labels[stage]), node("strong", num(data.states[stage] || 0))); $("funnel").append(row); }
  updateActivity(data);
  const needsNode = !data.sensors.length || data.sensors.some(s => data.server_time - s.last_seen >= 90);
  $("inspect-nodes").hidden = !needsNode || !operatorTabAllowed("nodes");
  $("review-signals").classList.toggle("primary", $("inspect-nodes").hidden);
  $("last-sync").textContent = `更新于 ${new Date().toLocaleTimeString("zh-CN", { hour12: false })}`;
}

// Only retain the displayed aggregate counts between range changes.
let activityHours = [];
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
  const series = activityHours.slice(-n);
  const peak = Math.max(0, ...series.map(p => p.count));
  const total = series.reduce((sum, p) => sum + p.count, 0);
  const summary = `近 ${n} 小时共 ${num(total)} 次交互 · 每小时最高 ${num(peak)} 次`;
  $("activity-summary").textContent = summary;
  $("activity-empty").hidden = total > 0;
  svg.setAttribute("aria-label", summary);
  svg.replaceChildren();
  for (let y = 14; y < 165; y += 37) {
    vector(svg, "line", {x1:0, x2:800, y1:y, y2:y, stroke:"#7491ae52", "stroke-dasharray":"4 5"});
  }
  const step = 800 / n;
  series.forEach(({hour, count}, i) => {
    const height = count ? Math.max(3, count / peak * 148) : 2;
    const bar = vector(svg, "rect", {x:(i+.18)*step, y:165-height, width:.64*step,
      height, rx:3, fill:count ? "#76a5ff" : "#737581"});
    vector(bar, "title", {}).textContent = fmtTime(hour) + " · " + num(count) + " 次";
  });
  const ticks = document.querySelectorAll(".signal-plot .chart-labels span");
  [0, n / 2, n - 1].forEach((index,i) => {
    ticks[i].textContent = series[index] ? new Date(series[index].hour*1000)
      .toLocaleTimeString("zh-CN",{hour:"2-digit",minute:"2-digit",hour12:false}) : "";
  });
}
$("activity-range").addEventListener("change", drawActivity);
$("inspect-nodes").addEventListener("click", () => openTab("nodes"));
