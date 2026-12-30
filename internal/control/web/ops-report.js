"use strict";

const opsReportDefaults = {zone: "UTC", days: "7", end: "", period: "", start: "", week: "monday", language: "zh", preview: null};
const opsReportView = {generation: 0, ...opsReportDefaults};
const listenerView = { generation: 0, timer: 0 };
const gatewayView = { generation: 0, timer: 0 };
const protocolView = { generation: 0, timer: 0, selected: "" };

function clearAgentQuarantine() {
  ++gatewayView.generation;
  clearTimeout(gatewayView.timer);
  for (const id of ["agent-gateway", "ops-gateway"]) {
    $(id).open = false;
    $(id + "-content").replaceChildren();
    const badge = $(id).querySelector(".badge");
    badge.className = "badge";
    badge.textContent = "展开核查";
  }
}

async function loadAgentQuarantine(sharedHealth) {
  const token = state.token, tab = state.tab;
  if (!token || !["agents", "ops-report"].includes(tab)) return;
  if (!siteAdministrator() && (tab !== "ops-report" || state.operator.role !== "auditor")) return;
  const id = tab === "agents" ? "agent-gateway" : "ops-gateway";
  const panel = $(id), root = $(id + "-content"), badge = panel.querySelector(".badge");
  const generation = ++gatewayView.generation;
  clearTimeout(gatewayView.timer);
  const active = () => generation === gatewayView.generation && token === state.token && tab === state.tab;
  panel.hidden = false;
  const refresh = () => actionButton("刷新隔离队列", loadAgentQuarantine);
  const unknown = (label, message) => {
    if (!active()) return;
    badge.className = "badge";
    badge.textContent = label;
    root.replaceChildren(node("p", message, "muted"), refresh());
  };
  badge.className = "badge";
  badge.textContent = "正在核查";
  root.replaceChildren(node("p", "正在读取节点上报…", "muted"));
  const start = performance.now();
  try {
    const health = await (sharedHealth || json("/api/v1/health"));
    if (!active()) return;
    if (!health.readings?.nodes) throw new Error();
    const rows = [], waiting = [], expired = [];
    let items = 0, full = 0, seconds = 90;
    for (const [name, n] of Object.entries(health.readings.nodes)) {
      const report = n.agent_dead;
      if (!report) continue;
      if (report.state !== "fresh" || !report.summary) {
        if (report.state === "stale") expired.push(name + "（" + fmtTime(report.reported_at) + "）");
        else waiting.push(name);
        continue;
      }
      const x = report.summary;
      seconds = Math.min(seconds, 90 - Math.max(0, health.checked_at - report.reported_at));
      const atLimit = x.total >= x.limit;
      items += x.total;
      if (atLimit) ++full;
      const breakdown = (buckets) => buckets.filter(([, n]) => n > 0)
        .map(([label, count]) => label + " " + num(count)).join(" · ") || "—";
      rows.push([name, num(x.total) + " / " + num(x.limit) + (atLimit ? " 已满" : ""),
        breakdown([["格式或标识异常", x.invalid], ["HTTP 400", x.control_400],
          ["冲突 409", x.control_409], ["校验 422", x.control_422], ["其他", x.other]]),
        breakdown([["不足 1 小时", x.under_hour], ["1 至 24 小时内", x.under_day],
          ["至少 24 小时", x.older], ["时间未知", x.unknown_age]]),
        fmtTime(report.reported_at)]);
    }
    const expire = () => unknown("快照已过期", "请刷新隔离队列，核对最新心跳。");
    const remaining = (seconds - 1) * 1000 - (performance.now() - start);
    if (remaining <= 0) { expire(); return; }
    badge.className = "badge " + (full ? "danger" : items ? "warn" : rows.length ? "good" : "");
    badge.textContent = rows.length ? num(rows.length) + " 台已上报 · " + num(items) + " 条隔离" +
      (full ? " · " + num(full) + " 台已满" : "") : "暂无有效上报";
    root.replaceChildren(node("p", "仅显示 90 秒内有效的 Agent 心跳。节点可不部署此服务，未上报或过期时无法判断积压。", "muted"), refresh());
    if (rows.length) root.append(opsReportTable(["节点", "已隔离 / 上限", "隔离原因", "已隔离时长", "上报时间"], rows));
    if (expired.length) root.append(node("p", "已过期 " + expired.join("，"), "muted"));
    if (waiting.length) root.append(node("p", "未上报 " + waiting.join("，"), "muted"));
    if (items) {
      const note = node("p", full ? "队列已满时新异常记录可能阻塞发送。" : "请在对应设备上复核隔离记录。");
      note.append(node("code", "sahara agent-deadletter list --state-dir DIR"),
        document.createTextNode(" 只列出摘要。先核验加密归档，再按权限处置。"));
      root.append(note);
    }
    gatewayView.timer = setTimeout(expire, remaining);
  } catch {
    unknown("上报状态未知", "暂时无法核对隔离队列，已有记录仍需在设备上检查。");
  }
}

function clearOpsReport() {
  telemetry.clear();
  clearAgentQuarantine();
  ++protocolView.generation;
  clearTimeout(protocolView.timer);
  protocolView.selected = "";
  $("ops-protocols").open = false;
  $("ops-protocols-content").replaceChildren();
  const badge = $("ops-protocols").querySelector(".badge");
  badge.className = "badge";
  badge.textContent = "展开核查";
  opsReportView.generation++;
  listenerView.generation++;
  clearTimeout(listenerView.timer);
  $("ops-traffic-content")?.replaceChildren();
  if ($("ops-traffic")) $("ops-traffic").open = false;
  Object.assign(opsReportView, opsReportDefaults);
  $("ops-report-content")?.replaceChildren();
}

async function loadListenerTraffic(sharedHealth) {
  const token = state.token, root = $("ops-traffic-content");
  if (!token || !root || state.tab !== "ops-report") return;
  const generation = ++listenerView.generation;
  clearTimeout(listenerView.timer);
  const active = () => state.token === token && state.tab === "ops-report" && generation === listenerView.generation;
  const refresh = () => actionButton("刷新流量", loadListenerTraffic);
  const requested = performance.now();
  root.replaceChildren(node("p", "正在检查监听器上报…", "muted"));
  try {
    const health = await (sharedHealth || json("/api/v1/health"));
    if (!active()) return;
    if (!health.readings) throw new Error();
    const {nodes, control_traffic: control} = health.readings;
    const rows = [], unavailable = [];
    let life = 90;
    function append(label, values) {
      for (const r of values || []) {
        const tls = [r.tls12, r.tls13, r.tls_other];
        rows.push([label, r.protocol.toUpperCase(), num(r.accepted) + " / " + num(r.active),
          num(r.received_bytes) + " / " + num(r.sent_bytes), num(r.closed),
          r.closed ? (r.closed_duration_ms / r.closed).toFixed(1) : "—",
          num(r.rejected) + " / " + num(r.limited), tls.some(Boolean) ? tls.map(n => num(n)).join(" / ") : "—"]);
      }
    }
    append("控制中心", control);
    for (const [name, item] of Object.entries(nodes || {})) {
      for (const [role, report] of Object.entries(item.listener_traffic || {})) {
        const label = name + " · " + role.toUpperCase();
        if (report.state === "fresh") {
          life = Math.min(life, 90 - Math.max(0, health.checked_at - report.reported_at));
          append(label, report.listeners);
        } else {
          unavailable.push(label + (report.state === "stale" ? " 已过期" : " 未上报"));
        }
      }
    }
    const expired = () => {
      if (active()) root.replaceChildren(node("p", "流量快照已过期，请重新获取。", "muted"), refresh());
    };
    const remaining = (life - 1) * 1000 - (performance.now() - requested);
    if (remaining <= 0) { expired(); return; }
    root.replaceChildren(node("p", "检查于 " + fmtTime(health.checked_at) +
      "。以下为进程启动以来的累计值，重启后重新计数。与报告日期无关，下载文件不包含此表。", "muted"), refresh());
    if (rows.length) root.append(opsReportTable(["节点与角色", "监听器", "接入 / 在途", "收 / 发字节", "已关闭",
      "平均时长 (ms)", "拒绝 / 限制", "TLS 1.2 / 1.3 / 其他"], rows));
    else root.append(node("p", "暂无有效监听器数据。"));
    if (unavailable.length) root.append(node("p", unavailable.join("，"), "muted"));
    root.append(node("p", "时长仅统计已关闭连接。拒绝与限制按各服务的接纳检查计次。TLS 仅统计本机完成的握手。HTTP 与 MCP 共用监听器。", "muted"));
    listenerView.timer = setTimeout(expired, remaining);
  } catch {
    if (active()) root.replaceChildren(node("p", "暂时无法读取流量快照。"), refresh());
  }
}

const protocolNames = {redis:"Redis", ftp:"FTP", mysql:"MySQL", smtp:"SMTP", telnet:"Telnet", status:"只读状态"};
const localModelNames = {modbus:"Modbus/TCP", mqtt:"MQTT", dns:"DNS", postgresql:"PostgreSQL", "file-model":"文件目录", "cloud-model":"云服务清单",
  "docker-model":"Docker 容器清单", "kubernetes-model":"Kubernetes 部署", "share-model":"只读共享目录", "desktop-model":"桌面资源目录"};
function renderProtocolCatalog(root, health) {
  const catalog = health.protocol_catalog;
  if (catalog?.version !== 1 || !Array.isArray(catalog.services)) return;
  const fresh = report => report?.state === "fresh" &&
    Number.isFinite(report.reported_at) && health.checked_at >= report.reported_at &&
    health.checked_at - report.reported_at < 90;
  const runtime = (item, entry) => {
    const [source, key] = entry.state_source.split(":");
    if (source === "standalone") return "独立本机服务，未上报";
    if (source === "local") return "在节点本机核对";
    if (source === "listener") {
      const report = item.listener_traffic?.[key];
      if (!fresh(report)) return report?.state === "stale" ? "已过期" : "未核实";
      return report.listeners?.some(listener => listener.protocol === key) ? "监听已上报" : "未核实";
    }
    const report = item.protocol_health;
    if (!fresh(report)) return report?.state === "stale" || health.checked_at - report?.reported_at >= 90 ? "已过期" : "未核实";
    if (report.summary?.version !== 1) return "未核实";
    if (source === "model") {
      const model = report.summary.local_models?.find(m => m.protocol === key);
      return typeof model?.enabled === "boolean" ? (model.enabled ? "本机已启用" : "未启用") : "未核实";
    }
    const service = key === "mcp" ? report.summary.mcp : report.summary.services?.find(s => s.protocol === key);
    return typeof service?.enabled === "boolean" ? (service.enabled ? "已启用" : "未启用") : "未核实";
  };
  const list = value => Array.isArray(value) ? value.join(" · ") : "—";
  const details = node("details");
  details.open = true;
  details.append(node("summary", "协议能力目录 v" + catalog.version + " · " + catalog.release));
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  if(catalog.depth)details.append(node("p",[
    t("线协议","Protocols")+" "+catalog.wire_protocols,t("本机 HTTP 投影","Local HTTP projections")+" "+catalog.http_projections,
    t("目录路径","Resource paths")+" "+catalog.catalog_routes,t("业务模板","Business templates")+" "+catalog.business_templates].join(" · ")));
  const depth=entry=>{
    const d=catalog.depth?.[entry.protocol];
    if(!d)return entry.observation;
    const names={dedicated:["独立监听","Dedicated"],shared_http:["共用 HTTP","Shared HTTP"],loopback:["回环","Loopback"],local_projection:["本机投影","Local projection"],fixed:["固定快照","Fixed snapshot"],connection:["连接内","Connection"],workflow:["任务及历史","Workflow & history"],case:["可入案","Case evidence"],login:["仅登录事件","Login events only"],counters:["仅计数","Counters only"],standalone:["无中心记录","Local only"]};
    return [d.listener,d.persistence,d.evidence].map(k=>t(...names[k])).join(" · ");
  };
  const verification=entry=>{
    const v=catalog.depth?.[entry.protocol]?.last;
    if(!v)return t("无验证记录","Unverified");
    const result=t(({pass:"通过",fail:"失败",unknown:"未知"})[v.outcome]||v.outcome,v.outcome);
    return [t("人工登记","Attested"),v.release,v.client,fmtTime(v.at),result,v.reason].filter(Boolean).join(" · ");
  };
  details.append(node("p", "客户端列列出对应回归入口与已固定的依赖版本。运行状态来自节点最近的上报，兼容性须按实际测试记录核验。", "muted"));
  details.append(opsReportTable(["协议", "协议版本 / 配置", "正常操作 / 边界", "客户端回归", "观测范围", t("最后验证","Last validation"), "节点状态"],
    catalog.services.map(entry => [protocolNames[entry.protocol] || localModelNames[entry.protocol] || entry.protocol.toUpperCase(),
      [list(entry.versions), list(entry.config)].join(" · "),
      [list(entry.operations), entry.boundary].join(" · "), list(entry.client_regressions), depth(entry),verification(entry),
      entry.state_source.startsWith("standalone:") ? "独立本机服务，未上报" : Object.entries(health.readings.nodes).map(([id,item]) => id + " · " + runtime(item,entry)).join("；") || "暂无节点"])));
  root.append(details);
}
function renderProtocolSummary(root, summary) {
  const count = n => Number.isSafeInteger(n) && n >= 0 ? num(n) : "—";
  const values = (...items) => items.map(count).join(" / ");
  const features = items => items.filter(pair => pair[1]).map(pair => pair[0]).join("、") || "未声明";
  const mcp = summary.mcp, ops = mcp.counters || {};
  root.append(node("h4", "MCP" + (mcp.enabled ? "" : " · 未启用")));
  if (mcp.enabled) {
    const versions = [mcp.protocol_version && "会话入口 " + mcp.protocol_version,
      mcp.readonly_version && "只读入口 " + mcp.readonly_version].filter(Boolean);
    root.append(node("p", [...versions, "已声明 " + features([["资源",mcp.resources], ["提示模板",mcp.prompts],
      ["订阅",mcp.subscriptions], ["工具",mcp.tools], ["只读工具",mcp.readonly_tools]])].join(" · "), "muted"));
    if (!mcp.readonly_tools) root.append(node("p", "只读入口不提供工具调用。两种入口同名操作合并计数，按通过参数校验并进入记录流程的次数统计。", "muted"));
    const boxes = node("div", undefined, "protocol-counters");
    for (const [title, result] of [
      ["会话 / 上限", values(ops.sessions, ops.session_limit)],
      ["在途读取 / 上限", values(ops.reads_active, ops.read_limit)],
      ["通知流 / 上限", values(ops.feeds_active, ops.feed_limit)],
      ["记录失败", count(ops.record_errors)]
    ]) {
      const metric = node("div");
      metric.append(node("span", title), node("strong", result));
      if (title === "记录失败" && ops.record_errors > 0) metric.classList.add("has-failure");
      boxes.append(metric);
    }
    root.append(boxes);
    const more = node("details");
    more.append(node("summary", "MCP 调用、存储与传输详情"));
    const meters = [
      ["初始化", "initialize"], ["工具列表 / 调用", "tools_list", "tools_call"],
      ["资源列表 / 模板 / 读取", "resources_list", "templates_list", "resources_read"],
      ["提示列表 / 获取", "prompts_list", "prompts_get"], ["订阅 / 取消订阅", "subscribe", "unsubscribe"],
      ["发现 / 监听", "discover", "listen"], ["中心记录 / 本地入队 / 记录失败", "recorded", "queued", "record_errors"],
      ["RPC 错误", "rpc_errors"], ["会话拒绝", "sessions_refused"],
      ["订阅数 / 单会话上限", "subscriptions", "subscription_limit_per_session"],
      ["单会话读取上限", "read_limit_per_session"], ["读取拒绝 / 冲突", "reads_refused", "reads_conflicted"],
      ["读取超时 / 断开", "reads_timed_out", "reads_disconnected"],
      ["取消生效 / 忽略", "reads_cancelled", "cancellations_ignored"],
      ["流式响应开始 / 完成 / 中断", "streams_started", "streams_completed", "streams_interrupted"],
      ["进度通知", "progress_sent"], ["通知流开启 / 拒绝 / 冲突 / 恢复", "feeds_started", "feeds_refused", "feeds_conflicted", "feeds_resumed"],
      ["资源更新 / 其中重放 / 写失败", "resource_updates_sent", "resource_updates_replayed", "feed_write_failures"],
      ["只读入口在途读取 / 通知流 / 每来源流上限", "readonly_reads_active", "readonly_feeds_active", "readonly_feeds_per_source"],
      ["只读入口接纳 / 校验拒绝 / 容量拒绝", "readonly_accepted", "readonly_rejected", "readonly_refused"],
      ["只读入口确认 / 更新 / 完成 / 写失败", "readonly_acknowledged", "readonly_updates", "readonly_completed", "readonly_write_failures"]
    ];
    more.append(opsReportTable(["操作", "次数"], meters.map(([name,...keys]) => [name,values(...keys.map(k => ops[k]))])));
    root.append(more);
  }
  if (Array.isArray(summary.local_models)) {
    root.append(node("h4", "本机只读模型"));
    root.append(node("p", "计数从采集器启动时开始。DNS 按应答数据包、PostgreSQL 按简单查询、目录按资源请求统计。独立命令不计入。", "muted"));
    root.append(opsReportTable(["模型", "节点状态", "已响应", "拒绝或失败"], summary.local_models.map(m => [
      localModelNames[m.protocol] || m.protocol, m.enabled ? "本机已启用" : "未启用",
      m.enabled ? count(m.served) : "—", m.enabled ? count(m.rejected) : "—"
    ])));
  }
  const services = summary.services.filter(s => Object.hasOwn(protocolNames,s.protocol));
  const enabled = services.filter(s => s.enabled);
  const disabled = services.filter(s => !s.enabled).map(s => protocolNames[s.protocol]);
  root.append(node("h4", "附加服务"));
  if (disabled.length) root.append(node("p", "未启用 " + disabled.join("、"), "muted"));
  if (enabled.length) {
    const rows = enabled.map(s => [protocolNames[s.protocol], values(s.accepted,s.active,s.rejected),
      values(s.commands,s.refused), values(s.limited,s.malformed), values(s.timed_out,s.io_errors),
      s.login_records ? values(s.recorded,s.queued,s.record_errors) : "只读计数"]);
    root.append(opsReportTable(["监听器", "接入 / 活动 / 拒绝", "命令 / 拒绝", "受限 / 格式错误",
      "超时 / 读写错误", "登录记录 / 入队 / 失败"], rows));
    const catalogs = enabled.filter(s => s.catalog);
    if (catalogs.length) {
      const details = node("details");
      details.append(node("summary", "只读模板与导航"),
        opsReportTable(["服务", "协商", "帮助 / 状态", "列表 / 详情 / 版本", "阶段 / 下一项 / 上一项 / 边界", "退出"],
          catalogs.map(s => [protocolNames[s.protocol],s.protocol === "telnet" ? count(s.negotiations) : "不适用",values(s.help,s.status),values(s.list,s.show,s.version),
            s.navigation ? values(s.phase,s.next,s.prev,s.boundary) : "未启用导航",count(s.quit)])));
      root.append(details);
    }
  }
  root.append(node("p", "活动量和上限为当前值，其他次数从进程启动开始累计。不同计数可以重叠。本地入队次数不代表当前积压。只读命令不会记为登录。", "muted"));
}

async function loadProtocolHealth(sharedHealth) {
  const token = state.token;
  if (!token || state.tab !== "ops-report" || (!siteAdministrator() && state.operator.role !== "auditor")) return;
  const root = $("ops-protocols-content"), badge = $("ops-protocols").querySelector(".badge");
  const generation = ++protocolView.generation;
  clearTimeout(protocolView.timer);
  const active = () => generation === protocolView.generation && token === state.token && state.tab === "ops-report";
  const refresh = () => actionButton("刷新协议状态", () => loadProtocolHealth());
  const note = (title, message) => {
    if (!active()) return;
    badge.className = "badge";
    badge.textContent = title;
    root.replaceChildren(node("p", message, "muted"), refresh());
  };
  const start = performance.now();
  note("正在核查", "正在读取协议上报…");
  try {
    const health = await (sharedHealth || json("/api/v1/health"));
    if (!active()) return;
    if (!health.readings?.nodes || !Number.isFinite(health.checked_at)) throw new Error();
    const available = [], stale = [], unknown = [];
    let seconds = 90;
    for (const [name, item] of Object.entries(health.readings.nodes)) {
      for (const report of Object.values(item.listener_traffic || {})) {
        const listenerAge = health.checked_at - report.reported_at;
        if (report.state === "fresh" && Number.isFinite(listenerAge) && listenerAge >= 0 && listenerAge < 90)
          seconds = Math.min(seconds, 90-listenerAge);
      }
      const v = item.protocol_health, s = v?.summary;
      const age = health.checked_at - v?.reported_at;
      if (v?.state === "stale" || (v?.state === "fresh" && age >= 90)) {
        stale.push(name);
      } else if (v?.state === "fresh" && Number.isFinite(age) && age >= 0 &&
          s?.version === 1 && s.mcp && Array.isArray(s.services)) {
        seconds = Math.min(seconds, 90-age);
        available.push([name, v]);
      } else unknown.push(name);
    }
    const expiry = () => note("已过期", "协议快照已过期，请刷新后再核对。");
    const remaining = (seconds - 1) * 1000 - (performance.now() - start);
    if (remaining <= 0) { expiry(); return; }
    badge.textContent = available.length ? num(available.length) + " 台已上报" : "暂无有效上报";
    badge.className = "badge" + (available.length ? " good" : "");
    root.replaceChildren(node("p", "仅显示最近 90 秒收到的 HTTP 采集器运行状态，独立于历史日期，不计入下载的报告。", "muted"));
    renderProtocolCatalog(root, health);
    const actions = node("div", undefined, "operations-actions");
    root.append(actions);
    if (available.length) {
      available.sort(([a],[b]) => a.localeCompare(b));
      const select = node("select");
      select.setAttribute("aria-label", "选择协议上报节点");
      for (const [id] of available) select.append(new Option(id, id));
      if (available.some(([id]) => id === protocolView.selected)) select.value = protocolView.selected;
      const detail = node("div",undefined,"protocol-detail");
      const choose = () => {
        if (!active()) return;
        const [name,v] = available[select.selectedIndex];
        protocolView.selected = name;
        detail.replaceChildren(node("p", name + " · " + fmtTime(v.reported_at) + " 上报", "muted"));
        renderProtocolSummary(detail, v.summary);
      };
      select.addEventListener("change", choose);
      actions.append(select);
      root.append(detail);
      choose();
    }
    actions.append(refresh());
    if (stale.length) root.append(node("p", "已过期 " + stale.join("、"), "muted"));
    if (unknown.length) root.append(node("p", "未上报 " + unknown.join("、") + "。请核对节点版本和心跳。", "muted"));
    protocolView.timer = setTimeout(expiry, remaining);
  } catch {
    note("状态未知", "暂时无法读取协议状态。");
  }
}

function opsReportActive(generation, token) {
  return token && token === state.token && state.tab === "ops-report" && opsReportView.generation === generation &&
    (siteAdministrator() || state.operator.role === "auditor");
}

function opsText(zh, en) { return opsReportView.language === "en" ? en : zh; }

const opsWeekdays = ["monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday"];

function opsWeekday(name) {
  return opsText("周" + "一二三四五六日"[opsWeekdays.indexOf(name)], name[0].toUpperCase() + name.slice(1));
}

function opsReportField(key, title, type, choices = []) {
  const label = node("label", title, "filter-label");
  const field = node(type === "select" ? "select" : "input");
  field.id = "ops-report-" + key;
  if (type !== "select") field.type = type;
  for (const [value, name] of choices) field.add(new Option(name, value));
  field.value = opsReportView[key];
  if (type === "number") { field.min = "1"; field.max = "90"; field.required = true; }
  if (type === "date") field.min = "1971-01-01";
  if (type === "text") {
    field.required = true;
    field.maxLength = 128;
    field.placeholder = "Asia/Shanghai";
    field.spellcheck = false;
    field.setAttribute("list", "ops-report-zones");
  }
  label.append(field);
  return label;
}

function opsReportError(error) {
  switch (error.status) {
    case 401: return opsText("登录已过期，请重新连接。", "Session expired. Sign in again.");
    case 403: return opsText("当前身份无权查看运营报告。", "Your role cannot read operations reports.");
    case 429: return opsText("请求过于频繁，请稍后重试。", "Too many requests. Try again shortly.");
    case 422: return opsReportView.period ?
      opsText("请核对站点时区和起始日。所选周期必须已经完整结束，且日期必须符合当地日历。", "Check the timezone and start date. Choose an existing local date in a fully completed period.") :
      opsText("请检查时区、天数和最后计入日，不能选择未来日期。", "Check the timezone, day count and last day. Future dates are not allowed.");
    default:
      if (error instanceof RangeError) return error.message;
      return opsText("报告暂不可用，请检查连接、存储和审计写入状态后重试。", "Report unavailable. Check the connection, storage and audit writer before retrying.");
  }
}

function opsReportParams() {
  const v = opsReportView;
  const timezone = v.zone.trim();
  if (!timezone) throw new RangeError(opsText("请输入站点时区，例如 Asia/Shanghai。", "Enter a site timezone, for example Asia/Shanghai."));
  const params = new URLSearchParams({timezone});
  if (v.language === "en") params.set("language", "en");
  const date = $("ops-report-" + (v.period ? "start" : "end"));
  if (!date.validity.valid) throw new RangeError(opsText("请填写完整的有效日期，最早为 1971 年。", "Enter a complete, valid date from 1971 onward."));
  if (!v.period) {
    if (!/^\d+$/.test(v.days) || Number(v.days) < 1 || Number(v.days) > 90) {
      throw new RangeError(opsText("请输入 1 至 90 的整数天数。", "Enter a whole number of days from 1 to 90."));
    }
    params.set("days", v.days);
    if (v.end) params.set("end", v.end);
    return params;
  }
  params.set("period", v.period);
  if (v.period === "week") params.set("week_start", v.week);
  if (v.start) {
    // UTC is used only for the civil date label. The server resolves the
    // actual timezone, the completion boundary and any skipped local dates.
    const label = new Date(v.start + "T00:00:00Z");
    if (v.period === "week" && (label.getUTCDay() + 6) % 7 !== opsWeekdays.indexOf(v.week)) {
      throw new RangeError(opsText("周报起始日应为", "The first date must be a ") + opsWeekday(v.week));
    }
    if (v.period === "month" && label.getUTCDate() !== 1) {
      throw new RangeError(opsText("月报请选择当月 1 日。", "Choose the first day of the month."));
    }
    params.set("period_start", v.start);
  }
  return params;
}

function opsFilterVisibility() {
  const v = opsReportView;
  for (const [key, visible] of [["week", v.period === "week"], ["start", !!v.period], ["days", !v.period], ["end", !v.period]]) {
    const field = $("ops-report-" + key);
    field.disabled = !visible;
    field.parentElement.hidden = !visible;
  }
  const hint = $("ops-report-hint");
  if (!v.period) {
    hint.textContent = opsText("不填最后计入日时，今天统计到生成时刻。", "Leave the last date blank to include today up to generation time.");
  } else {
    let text = opsText("起始日留空时，选最近一个已结束的完整周期。", "Leave the start blank for the last completed period. ");
    if (v.period === "week") text += opsText("指定日期时请选择", "For a specific week choose ") + opsWeekday(v.week) + opsText("。", ".");
    if (v.period === "month") text += opsText("指定月份时请选择当月 1 日。", "For a specific month choose the first day.");
    hint.textContent = text;
  }
}

function opsReportDownloads(enabled) {
  for (const id of ["ops-report-json", "ops-report-html"]) $(id).disabled = !enabled;
}

function opsReportFilters() {
  const v = opsReportView, root = $("ops-report-content");
  root.lang = opsText("zh-CN", "en");
  const panel = node("section", undefined, "panel ops-report-filters");
  const headline = node("div", undefined, "section-heading");
  headline.append(node("h2", opsText("报告范围", "Report scope")),
    opsReportField("language", "报告语言 / Language", "select", [["zh", "简体中文"], ["en", "English"]]));
  const form = node("form");
  form.noValidate = true;
  const grid = node("div", undefined, "ops-report-grid");
  grid.append(opsReportField("period", opsText("时间窗口", "Window"), "select", [
    ["", opsText("按天数", "Rolling days")], ["day", opsText("完整日报", "Complete day")],
    ["week", opsText("完整周报", "Complete week")], ["month", opsText("完整月报", "Complete month")]]),
    opsReportField("zone", opsText("站点时区", "Site timezone"), "text"),
    opsReportField("days", opsText("天数", "Days"), "number"),
    opsReportField("end", opsText("最后计入日（选填）", "Last date (optional)"), "date"),
    opsReportField("week", opsText("每周起始日", "First weekday"), "select", opsWeekdays.map(day => [day, opsWeekday(day)])),
    opsReportField("start", opsText("周期起始日（选填）", "Start date (optional)"), "date"));
  const zones = node("datalist");
  zones.id = "ops-report-zones";
  for (const zone of ["UTC", "Asia/Shanghai", "Asia/Tokyo", "Europe/London", "Europe/Berlin", "America/New_York", "America/Los_Angeles", "Australia/Sydney"]) {
    zones.append(new Option(zone, zone));
  }
  const hint = node("p", undefined, "muted");
  hint.id = "ops-report-hint";
  const actions = node("div", undefined, "ops-report-actions");
  const refresh = node("button", opsText("更新报告", "Update report"), "primary");
  refresh.type = "submit";
  actions.append(refresh);
  for (const [format, label] of [["json", opsText("下载 JSON", "Download JSON")], ["html", opsText("下载离线 HTML", "Download offline HTML")]]) {
    const button = node("button", label);
    button.id = "ops-report-" + format;
    button.type = "button";
    button.disabled = true;
    button.addEventListener("click", () => downloadOpsReport(format));
    actions.append(button);
  }
  const status = node("p", undefined, "muted");
  status.id = "ops-report-download-status";
  status.setAttribute("role", "status");
  form.append(grid, zones, hint, actions);
  panel.append(headline, form, node("p", opsText(
    "使用 IANA 时区，例如 Asia/Shanghai。查看和下载均重新读取数据并记入审计。日历报告下载沿用已预览的周期。",
    "Use an IANA timezone such as Asia/Shanghai. Views and downloads are re-read and audited. Calendar downloads keep the previewed period."), "muted"), status);
  const output = node("div");
  output.id = "ops-report-results";
  output.setAttribute("aria-live", "polite");
  root.replaceChildren(panel, output);
  opsFilterVisibility();
  $("ops-report-language").addEventListener("change", event => {
    v.language = event.target.value;
    opsReportFilters();
    $("ops-report-language").focus();
    invalidateOpsReport();
  });
  form.addEventListener("input", event => {
    const key = event.target.id.slice("ops-report-".length);
    if (!["period", "zone", "days", "end", "week", "start"].includes(key)) return;
    v[key] = event.target.value;
    if (key === "period") {
      v.start = "";
      $("ops-report-start").value = "";
    }
    opsFilterVisibility();
    invalidateOpsReport();
  });
  form.addEventListener("submit", event => {
    event.preventDefault();
    void loadOpsReport();
  });
}

function invalidateOpsReport() {
  opsReportView.generation++;
  opsReportView.preview = null;
  opsReportDownloads(false);
  $("ops-report-download-status").textContent = "";
  const output = $("ops-report-results");
  output.setAttribute("aria-busy", "false");
  output.replaceChildren(node("p", opsText("条件已更改，请更新报告。", "Filters changed. Update the report."), "muted"));
}

function opsReportTable(headings, rows, language = "zh") {
  const scroll = node("div", undefined, "table-scroll");
  scroll.tabIndex = 0;
  scroll.setAttribute("role", "region");
  scroll.setAttribute("aria-label", language === "en" ? headings.join(", ") + ". Scroll for more columns." : headings.join("、") + "，可横向滚动查看完整列");
  const table = node("table"), head = node("thead"), body = node("tbody");
  const header = node("tr");
  for (const name of headings) header.append(node("th", name));
  head.append(header);
  for (const row of rows) {
    const tr = node("tr");
    for (const value of row) tr.append(node("td", String(value)));
    body.append(tr);
  }
  table.append(head, body);
  scroll.append(table);
  return scroll;
}

function opsReportValue(n, base) {
  if (base === undefined) return num(n);
  if (!base) return opsText("0 / 0（未知）", "0 / 0 (unknown)");
  return num(n) + " / " + num(base) + " (" + (100 * n / base).toFixed(1) + "%)";
}

function opsReportDelta(value) {
  return (value > 0 ? "+" : "") + num(value);
}

function opsChartSelect(label, options) {
  const select = node("select");
  select.setAttribute("aria-label", label);
  for (const [key, text] of options) select.add(new Option(text,key));
  return select;
}

function opsTrend(daily, headings) {
  const t = opsText;
  const panel = node("section", undefined, "panel ov-trend");
  const header = node("div", undefined, "ov-line");
  const keys = ["events","with_evidence","assessed","high"];
  const metric = opsChartSelect(t("趋势指标","Trend metric"), keys.map((k,i) => [k,headings[i+1]]));
  header.append(node("h2", t("每日交互趋势","Daily interactions")),metric);
  panel.append(header);
  if (!daily.length) {
    panel.append(node("p",t("没有逐日统计。","No daily data.")));
    return panel;
  }

  const chart = node("div", undefined, "ov-chart");
  const summary = node("div", undefined, "ov-line");
  const peak = node("small");
  const date = opsChartSelect(t("查看日期","Inspect date"),daily.map((d,i)=>[String(i),d.date]));
  const readout = node("dl", undefined, "ov-readout");
  readout.setAttribute("role","status");
  summary.append(date,peak);
  const inspect = index => {
    const d = daily[index];
    date.selectedIndex = index;
    readout.replaceChildren();
    keys.forEach((key,i) => {
      const cell = node("div");
      cell.append(node("dt",headings[i+1]),node("dd",num(d[key])));
      if (metric.value === key) cell.className = "ov-highlight";
      readout.append(cell);
    });
    for (const bar of chart.querySelectorAll("rect")) {
      bar.classList.toggle("ov-picked", Number(bar.dataset.index) === index);
    }
  };
  const plot = () => {
    chart.replaceChildren();
    const values = daily.map(d=>d[metric.value]);
    const top = Math.max(...values);
    peak.textContent = top ? t("峰值 ","Peak ") + num(top) + " · " + daily[values.indexOf(top)].date :
      t("所选指标本期无记录","No records for this metric");
    if (!top) {
      chart.append(node("p",t("此项每日均为 0。可切换指标或核对日期。","All daily counts are zero. Try another metric or date."),"empty"));
    } else if (document.createElementNS) {
      const svg = (tag, attrs) => {
        const el = document.createElementNS("http://www.w3.org/2000/svg",tag);
        for (const [key,val] of Object.entries(attrs)) el.setAttribute(key,String(val));
        return el;
      };
      const graph = svg("svg",{viewBox:"0 0 600 150",preserveAspectRatio:"none","aria-hidden":true});
      const step = 600 / daily.length, width = Math.min(step * 0.72,58);
      values.forEach((n,i) => {
        const height = n * 142 / top;
        const rect = svg("rect",{x:step*(i+.5)-width/2,y:150-height,width,height,rx:Math.min(3,width/3),"data-index":i});
        graph.append(rect);
      });
      graph.addEventListener("click", event => {
        const box = graph.getBoundingClientRect();
        const index = Math.floor((event.clientX-box.left) * daily.length / box.width);
        inspect(Math.min(daily.length-1,Math.max(0,index)));
      });
      const axis = node("div", undefined, "ov-axis");
      axis.append(node("span",num(top)),node("span","0"));
      const labels = node("div", undefined, "ov-line");
      labels.append(node("span",daily[0].date));
      if (daily.length > 1) labels.append(node("span",daily[daily.length-1].date));
      chart.append(axis,graph,labels);
    }
    inspect(date.selectedIndex);
  };
  date.addEventListener("change",()=>inspect(date.selectedIndex));
  metric.addEventListener("change",plot);
  date.selectedIndex = daily.length - 1;
  plot();
  const table = node("details");
  table.open = !document.createElementNS;
  table.append(node("summary", t("逐日数据表","Daily data table")), opsReportTable(headings,
    daily.map(d => [d.date,...keys.map(key => num(d[key]))]), opsReportView.language));
  panel.append(chart,summary,readout,table);
  return panel;
}

function opsRanking(values) {
  const t = opsText;
  // Compare only mutually exclusive categories that share a denominator.
  const sets = [
    ["protocol_",t("交互协议","Protocols"),t("本期留存交互","Retained interactions")],
    ["risk_",t("风险等级","Risk levels"),t("本期可识别风险等级的交互","Risk-assessed interactions")],
    ["alerts_",t("告警状态","Alert status"),t("生成时全部留存告警","All retained alerts at generation")],
    ["queue_",t("案件状态","Case status"),t("生成时全部留存案件","All retained cases at generation")],
    ["delivery_",t("通知投递","Deliveries"),t("生成时全部留存投递任务","All retained deliveries at generation")]
  ];
  const panel = node("section", undefined, "panel ov-ranking");
  const header = node("div", undefined, "ov-line");
  const group = opsChartSelect(t("排行类别","Ranking category"),sets);
  header.append(node("h2",t("分类排行","Category ranking")),group);
  const scope = node("p",undefined,"muted");
  const list = node("div",undefined,"ov-bars");
  const detail = node("div",undefined,"ov-breakdown");
  detail.setAttribute("role","status");
  function show() {
    const rows = [...values.values()].filter(r => r.id.startsWith(group.value) && Number.isFinite(r.denominator))
      .sort((a,b) => b.count - a.count);
    const total = rows[0]?.denominator;
    scope.textContent = sets[group.selectedIndex][2] + " · " + (total === undefined ? "—" : num(total));
    list.replaceChildren();
    detail.replaceChildren();
    if (!total) {
      list.append(node("p", t("没有可用于排行的记录，占比未知。","No records to rank. Shares are unknown."),"empty"));
      return;
    }
    const select = (row,button) => {
      for (const b of list.children) b.setAttribute("aria-pressed",String(b === button));
      detail.replaceChildren(node("strong",row.label), node("p",t("数量 / 分母　","Count / base · ") + opsReportValue(row.count,row.denominator)));
      if (Number.isFinite(row.previous)) detail.append(node("p",t("对照期　","Previous · ") +
        opsReportValue(row.previous,row.previous_denominator) + t(" · 数量差 "," · Count change ") + opsReportDelta(row.count-row.previous)));
    };
    for (const row of rows.filter(r=>r.count > 0)) {
      const button = node("button");
      button.type = "button";
      const bar = node("progress");
      bar.max = total;
      bar.value = row.count;
      bar.setAttribute("aria-hidden","true");
      button.append(node("span",row.label),bar,node("strong",num(row.count)),node("span",(100*row.count/total).toFixed(1)+"%"));
      button.addEventListener("click",()=>select(row,button));
      list.append(button);
    }
    if (list.firstChild) select(rows[0],list.firstChild);
  }
  group.addEventListener("change",show);
  show();
  panel.append(header,scope,list,detail);
  return panel;
}

function renderOpsReport(root, report) {
  const t = opsText, w = report.window, calendar = w.calendar, diff = report.comparison;
  const when = value => value ? value.replace("T", " ").replace(/\.\d+/, "") : t("无", "None");
  const overview = node("section", undefined, "panel ops-report-overview");
  const title = node("div", undefined, "section-heading");
  title.append(node("h2", w.timezone + " · " + w.days + t(" 个日历日", " local days") +
    (w.partial_last_day ? t("（含今日）", " (includes today)") : "")));
  if (calendar) {
    const name = {day: t("完整日报", "Complete day"), week: t("完整周报", "Complete week"), month: t("完整月报", "Complete month")}[calendar.period];
    title.append(node("span", name + (calendar.week_start ? " · " + opsWeekday(calendar.week_start) + t("起", " start") : ""), "badge"));
  }
  overview.append(title);
  if (report.site_period_ref) overview.append(node("p", t("本期站点代号 ", "Site reference for this period ") + report.site_period_ref, "muted"));
  const intervals = node("div", undefined, "ops-intervals");
  for (const [label, start, end, seconds] of [
    [t("本期", "Period"), w.start, w.end_exclusive, diff?.duration_seconds],
    [t("对照期", "Previous"), w.previous_start, w.start, diff?.previous_duration_seconds]]) {
    const box = node("div");
    box.append(node("strong", label + (seconds ? " · " + Number((seconds / 3600).toFixed(2)) + t(" 小时", " hours") : "")),
      node("p", when(start) + t(" 至 ", " to ") + when(end)));
    intervals.append(box);
  }
  overview.append(intervals, node("p", t("两个窗口均不含终点。生成于 ", "Both end times are exclusive. Generated ") + when(report.generated_at), "muted"));
  const values = new Map(report.sections.flatMap(s => s.rows.map(r => [r.id, r])));
  const cards = node("div", undefined, "metrics ov-cards");
  for (const [key, hint] of [["events", t("留存交互", "Interactions")], ["sessions", t("涉及会话", "Sessions")],
    ["risk_high", t("高风险事件", "High risk")], ["alerts_new", t("本期创建告警", "Alerts created")]]) {
    const metric = values.get(key);
    const card = node("article");
    const delta = metric.count_delta ?? metric.count - metric.previous;
    const line = node("div",undefined,"ov-line");
    line.append(node("strong",num(metric.count)), node("span",opsReportDelta(delta),delta ? "ov-highlight" : "muted"));
    card.append(node("p",hint),line,node("small",t("对照期 ","Previous ") + num(metric.previous)));
    cards.append(card);
  }
  const coverage = node("section", undefined, "panel ops-report-coverage");
  coverage.append(node("h2", t("观察范围与限制", "Coverage and limitations")));
  const seen = report.days_with_events + " / " + w.days;
  if (diff) {
    const previous = diff.previous_days_with_events + " / " + calendar.previous_days;
    coverage.append(node("p", t("有交互记录的天数　 本期 ", "Days with interactions · Period ") + seen + t("　 对照期 ", " · Previous ") + previous));
    const caution = t("数量差为本期减去对照期。未见交互可能源于无访问、未部署、延迟上送或留存清理，无法据此判断在线时长。",
      "Count change is current minus previous. Dates with no interactions may reflect inactivity, deployment dates, delays or deletion. Uptime is unknown.");
    const unequal = diff.duration_seconds !== diff.previous_duration_seconds;
    const gap = !report.earliest_retained_event || Date.parse(report.earliest_retained_event) > Date.parse(w.previous_start);
    const warnings = [];
    if (unequal) warnings.push(t("两期时长不同。", "The two periods have different durations."));
    if (gap) warnings.push(t("留存交互未覆盖对照期起点。", "Retained interactions do not reach the start of the previous period."));
    warnings.push(caution);
    coverage.append(node("p", warnings.join(" "), unequal || gap ? "ops-comparison-note" : "muted"));
    if (calendar.skipped_dates?.length) {
      coverage.append(node("p", t("时区规则跳过的日期，已排除　", "Dates skipped by the timezone and excluded · ") + calendar.skipped_dates.join(", "), "muted"));
    }
    const gaps = node("details");
    gaps.id = "ops-report-missing";
    gaps.append(node("summary", t("未见交互的日期", "Dates with no visible interactions") + " · " +
      t("本期 ", "Period ") + diff.no_event_dates.length + t(" / 对照期 ", " / Previous ") + diff.previous_no_event_dates.length));
    for (const [name, dates] of [[t("本期", "Period"), diff.no_event_dates], [t("对照期", "Previous"), diff.previous_no_event_dates]]) {
      gaps.append(node("p", name + "　" + (dates.join(", ") || "—"), "muted"));
    }
    coverage.append(gaps);
  } else {
    coverage.append(node("p", t("有交互记录的天数 ", "Days with interactions ") + seen));
  }
  coverage.append(node("p", t("当前配置留存 ", "Configured retention ") + report.configured_retention_days + t(" 天。接纳拒绝次数未知。", " days. Admission refusals unknown.")),
    node("p", t("全库可见交互　", "All retained interactions · ") + (report.earliest_retained_event ?
      when(report.earliest_retained_event) + t(" 至 ", " to ") + when(report.latest_retained_event) : t("暂无留存记录", "None visible")), "muted"));
  const notes = node("details");
  notes.append(node("summary", t("查看统计口径和缺失说明", "How to interpret these figures")));
  for (const note of report.notes) notes.append(node("p", note, "muted"));
  coverage.append(notes);
  overview.append(cards,node("p",t("按中心入库时间统计。卡片数量差为本期减对照期，未按时长折算。","By control ingestion time. Card changes subtract the previous period, without adjusting for duration."),"muted"));
  if (!values.get("events").count) overview.append(node("p",t("本期未见留存交互。请核对日期、部署和留存范围，无记录不能证明没有访问。","No retained interactions in this period. Check dates, deployment and retention. Visits may still have occurred."),"ops-comparison-note"));
  else if (w.partial_last_day || !report.earliest_retained_event || Date.parse(report.earliest_retained_event) > Date.parse(w.previous_start) ||
    (diff && diff.duration_seconds !== diff.previous_duration_seconds)) {
    overview.append(node("p",t("两期时长或记录覆盖可能不同，比较前请核对观察范围。","Durations or coverage may differ. Check coverage before comparing."),"ops-comparison-note"));
  }
  const charts = node("div",undefined,"ov-charts");
  const headings = opsReportView.language === "en" ? ["Local date", "Interactions", "With evidence", "Risk assessed", "High risk"] :
    ["本地日期", "交互", "有密文", "有风险等级", "高风险"];
  charts.append(opsTrend(report.daily,headings),opsRanking(values));
  const tables = node("section",undefined,"panel ov-tables");
  tables.append(node("h2",t("指标明细","Metric details")));
  root.replaceChildren(overview,charts,coverage,tables);
  for (const section of report.sections) {
    const panel = node("details");
    const historical = section.scope === "window";
    const heading = node("summary", section.title);
    heading.append(node("span", historical ? t("按时间窗", "By period") : t("生成时快照", "At generation time"), "badge"));
    const headers = [t("指标", "Metric"), historical ? t("本期", "Period") : t("当前", "Current")];
    if (historical) headers.push(t("对照期", "Previous"));
    if (historical && diff) headers.push(t("数量差", "Count change"));
    panel.append(heading, opsReportTable(headers, section.rows.map(row => {
      const fields = [row.label, opsReportValue(row.count, row.denominator)];
      if (historical) fields.push(opsReportValue(row.previous, row.previous_denominator));
      if (historical && diff) fields.push(opsReportDelta(row.count_delta));
      return fields;
    }), opsReportView.language));
    tables.append(panel);
  }
}

async function downloadOpsReport(format) {
  const {token} = state, {generation, preview} = opsReportView;
  if (!preview || !opsReportActive(generation, token)) return;
  const params = new URLSearchParams(preview);
  params.set("format", format);
  const status = $("ops-report-download-status");
  opsReportDownloads(false);
  status.textContent = opsText("正在核对并准备下载…", "Preparing download…");
  try {
    const response = await api("/api/v1/reports/operations?" + params);
    const file = await response.blob();
    if (!opsReportActive(generation, token)) return;
    if (!file.type.startsWith(format === "json" ? "application/json" : "text/html") || !file.size) throw new Error();
    const url = URL.createObjectURL(file);
    const link = node("a");
    link.href = url;
    const date = params.get("period_start");
    link.download = "sahara-operations" + (date ? "-" + params.get("period") + "-" + date : "") + "." + format;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    status.textContent = opsText("已请求浏览器下载文件。", "Download requested.");
  } catch (error) {
    if (!opsReportActive(generation, token)) return;
    if (error.status === 401 || error.status === 403) {
      invalidateOpsReport();
      const denied = node("p", opsReportError(error), "ops-report-error");
      denied.setAttribute("role", "alert");
      $("ops-report-results").replaceChildren(denied);
    } else {
      status.textContent = opsReportError(error);
    }
  } finally {
    if (opsReportActive(generation, token)) opsReportDownloads(true);
  }
}

async function loadOpsReport() {
  $("ops-telemetry").hidden = !siteAdministrator();
  const token = state.token;
  if (state.tab !== "ops-report") return;
  if (!$("ops-report-zone")) opsReportView.language = document.documentElement.lang.startsWith("en") ? "en" : "zh";
  if (!opsReportActive(opsReportView.generation, token)) {
    clearOpsReport();
    const message = node("p", document.documentElement.lang.startsWith("en") ?
      "Sign in as an administrator or auditor to read operations reports." : "请以站点管理员或审计员身份登录后查看运营报告。", "ops-report-error");
    message.setAttribute("role","alert");
    $("ops-report-content").replaceChildren(message);
    return;
  }
  if (!$("ops-report-zone")) opsReportFilters();
  const generation = ++opsReportView.generation;
  opsReportView.preview = null;
  opsReportDownloads(false);
  $("ops-report-download-status").textContent = "";
  const output = $("ops-report-results");
  output.setAttribute("aria-busy", "true");
  output.replaceChildren(node("p", opsText("正在汇总留存记录…", "Reading retained records…"), "muted"));
  try {
    const params = opsReportParams();
    // Live panels share one observation time, independent of the report.
    const health = json("/api/v1/health");
    void loadListenerTraffic(health);
    void loadAgentQuarantine(health);
    void loadProtocolHealth(health);
    const report = await json("/api/v1/reports/operations?" + params);
    if (!opsReportActive(generation, token)) return;
    const calendar = report.window.calendar;
    if (params.has("period")) {
      if (!calendar || !report.comparison || calendar.period !== params.get("period") ||
        (calendar.week_start || "") !== (params.get("week_start") || "") || report.window.partial_last_day ||
        report.window.timezone !== params.get("timezone") || !calendar.start_date ||
        (params.has("period_start") && params.get("period_start") !== calendar.start_date)) throw new Error();
      // Pin subsequent audited downloads across a calendar boundary.
      params.set("period_start", calendar.start_date);
    }
    renderOpsReport(output, report);
    opsReportView.preview = params.toString();
    opsReportDownloads(true);
  } catch (error) {
    if (!opsReportActive(generation, token)) return;
    const message = node("p", opsReportError(error), "ops-report-error");
    message.setAttribute("role", "alert");
    output.replaceChildren(message);
  } finally {
    if (opsReportActive(generation, token)) output.setAttribute("aria-busy", "false");
  }
}
