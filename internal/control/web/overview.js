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
    $("brief-description").textContent = `全部请求已拒绝。请排除授权演练和自动化测试。待调查告警 ${num(data.counters.alerts_open || 0)} 条。`;
  } else if (planted || uses) {
    $("brief-title").textContent = planted ? `${num(planted)} 个会话出现诱饵命中` : `投放凭据被使用 ${num(uses)} 次`;
    $("brief-description").textContent = `近 15 分钟活跃 ${num(active)}。待调查告警 ${num(data.counters.alerts_open || 0)}。`;
  } else if (data.counters.alerts_open) {
    $("brief-title").textContent = num(data.counters.alerts_open) + " 条告警待调查";
    $("brief-description").textContent = "先核对会话和来源，再接手或关闭告警。";
  } else if (data.counters.sessions) {
    $("brief-title").textContent = `${num(data.counters.sessions)} 个会话`;
    $("brief-description").textContent = `近 15 分钟活跃 ${num(active)}。待调查告警 ${num(data.counters.alerts_open || 0)}。`;
  } else {
    $("brief-title").textContent = "暂无会话";
    $("brief-description").textContent = "节点上线后，最近活动将显示在下方。";
  }
  updateReading($("brief-status"), offline.length ? "节点超时" : data.sensors.length ? "探针在线" : "等待节点",
    offline.length ? "warn" : data.sensors.length ? "good" : "");
  $("active-count").textContent = "近 15 分钟活跃 " + num(active);
  $("hit-description").textContent = "涉及会话 " + num(planted);
  const summary = data.runtime_status?.node_summary;
  const capabilities = $("capability-list"); capabilities.replaceChildren();
  const rows = [
    ["策略", summary ? `观察 ${num(summary.modes.observe)}，交互验证 ${num(summary.modes.adaptive)}，暂停 ${num(summary.modes.paused)}` : `默认：${labels[data.policy.mode]}`],
    ["节点", summary ? `${num(summary.online)} 在线 / ${num(summary.registered)} 已注册` : (data.sensors.length ? `${num(data.sensors.length - offline.length)} / ${num(data.sensors.length)} 路心跳正常` : "无心跳")],
    ["待发送", num(pending) + " 条事件" + (pending ? "，中心计数可能滞后" : "")],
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
function renderWatch({watch,capacity_trend:trend}){
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const list=$("duty-watch");
  list.hidden=!watch?.length||!operatorTabAllowed("workflow");
  if(!list.contains(document.activeElement)){
    list.replaceChildren(node("h2",t("值班优先复核","Shift priorities")));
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
      const row=node("p");
      row.append(btn,node("span"," "+[...reasons,owner,t("上次更新 ","Updated ")+fmtTime(c.updated_ms/1000)].join(" · ")));
      list.append(row);
    }
  }
  const box=$("capacity-trend");
  const last=trend?.points?.at(-1);
  box.hidden=!last;
  if(!last){box.replaceChildren();return;}
  box.replaceChildren(node("summary",t("容量与断线风险","Capacity and outages")+" · "+last.retained+" / "+trend.capacity+" · "+t("心跳超时 ","Stale sensors ")+last.offline));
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

function renderOverview(data) {
  renderWatch(data);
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
  updateReading($("sessions-count"), num(data.counters.sessions));
  updateReading($("events-count"), num(data.coverage?.events_retained ?? data.counters.interactions));
  $("event-coverage").textContent = "请求与命令";
  if (data.coverage) {
    const { risk_assessed, events_retained } = data.coverage;
    $("event-coverage").textContent = `已评估风险 ${num(risk_assessed)} / ${num(events_retained)} 条`;
  }
  updateReading($("planted-count"), num(data.counters.credential_uses || 0));
  updateReading($("alerts-open-count"), num(data.counters.alerts_open || 0));
  $("planted-metric").classList.toggle("hot", (data.counters.planted || data.counters.credential_uses || 0) > 0);
  if (!$("recent-rows").contains(document.activeElement)) renderRecent(data.recent || []);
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
  renderStages(data.states);
  updateActivity(data);
  const needsNode = !data.sensors.length || data.sensors.some(s => data.server_time - s.last_seen >= 90);
  $("inspect-nodes").hidden = !needsNode || !operatorTabAllowed("nodes");
  $("view-alerts").classList.toggle("primary", !needsNode && !!data.counters.alerts_open);
  $("review-signals").classList.toggle("primary", !needsNode && !data.counters.alerts_open && !!(data.counters.planted || data.counters.credential_uses));
  document.querySelector('[data-jump="alerts"]').classList.toggle("hot", !!data.counters.alerts_open);
  $("last-sync").textContent = `更新于 ${new Date().toLocaleTimeString("zh-CN", { hour12: false })}`;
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
  const summary = `近 ${n} 小时共 ${num(total)} 次交互 · 每小时最高 ${num(peak)} 次`;
  $("activity-summary").textContent = summary;
  $("activity-empty").hidden = total > 0;
  svg.setAttribute("aria-label", summary);
  svg.replaceChildren();
  const tick = Math.max(1, Math.ceil(peak / 4)), step = 800 / n;
  const tickFormat = new Intl.NumberFormat("zh-CN", {notation:"compact", maximumSignificantDigits:3});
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
    vector(bar, "title", {}).textContent = fmtTime(hour) + " · " + num(count) + " 次";
    if (i % (n / 6) === 0) {
      axis.append(node("span", new Date(hour*1000).toLocaleTimeString("zh-CN", {hour:"2-digit", minute:"2-digit", hour12:false})));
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
window.addEventListener("sahara:language",hourActions);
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
  hint.textContent = new Date(hour*1000).toLocaleString("zh-CN", {month:"numeric", day:"numeric", hour:"2-digit", minute:"2-digit", hour12:false}) + " · " + num(count) + " 次";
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
$("logout").addEventListener("click", () => { selectedStage = null; pickedHour=null; });
for (const link of document.querySelectorAll("[data-jump]")) {
  link.onclick = () => {
    // The overview includes records from suppressed sources, unlike the default lists.
    if (link.dataset.jump === "alerts") {
      state.alertOffset = 0;
      $("alert-filter").value = "open";
      $("alert-source-filter").value = "all";
    }
    if (link.dataset.jump === "sessions") {
      state.offset = 0;
      $("source-filter").value = "all";
      for (const id of ["node-filter","classification","restore-stage"]) $(id).value = "";
    }
    openTab(link.dataset.jump);
  };
}
$("activity-range").addEventListener("change", () => {
  drawActivity();
  showInteraction($("activity"));
});
$("inspect-nodes").addEventListener("click", () => openTab("nodes"));
