"use strict";

// Render the session path snapshot. Only the explicit, audited action below
// can replace its redacted signals with a fresh source report.
window.sessionProvenance = (() => {
  const text = (zh, en) => consoleText(zh, en);
  const list = items => Array.isArray(items) ? items : [];
  const time = seconds => Number.isFinite(seconds) && seconds > 0 && seconds < 8640000000000
    ? new Date(seconds * 1000).toISOString().slice(0, 19).replace("T", " ") + " UTC" : "";
  const note = value => node("p", value, "muted");
  let panel, reset, snapshot;

  function disclosure(title, caption, warning = false) {
    const box = node("details");
    const summary = node("summary", title);
    summary.append(node("span", caption, warning ? "se-warning" : "se-caption"));
    box.append(summary);
    return box;
  }

  function advisories(report) {
    const rows = list(report?.items);
    const status = new Map([
      ["no_references", text("无明确引用", "No explicit references")],
      ["unavailable", text("授权或离线资料不可用", "Access or offline data unavailable")],
      ["not_listed", text("本版未收录", "Not in this edition")],
      ["listed", text("本版已收录", "Listed") + " · " + rows.length]
    ]).get(report?.status) || text("无法核对", "Unavailable");
    const review = report?.manual_review === true;
    const box = disclosure(text("公开在野利用通报", "Public exploitation advisories"),
      [status, review && text("本站异常待复核", "Local anomaly under review")].filter(Boolean).join(" · "), review);
    box.append(note(text(
      "仅将本站审核明确引用的 CVE 与离线 CISA KEV 目录核对。收录不能证明本站遭利用，未收录也不能排除风险。",
      "Only explicit local review references are checked against offline CISA KEV. A listing does not prove local exploitation. Absence does not establish safety."
    )));
    if (review) box.append(node("p", text(
      "本会话有未关闭告警，请对照留存事件单独复核。缺少公开记录不能据此认定为零日事件。",
      "This session has an open alert. Review it separately against retained events. A missing public record does not establish a zero-day incident."
    ), "se-warning"));
    if (report?.catalog_version || report?.date_released) {
      box.append(note([report.source, report.catalog_version && text("版本 ", "Version ") + report.catalog_version,
        report.date_released && text("发布于 ", "Released ") + report.date_released].filter(Boolean).join(" · ")));
    }
    if (report?.status === "listed") {
      for (const item of rows) {
        const entry = node("div", undefined, "se-item");
        entry.append(node("strong", item.cve_id), note([item.vendor, item.product,
          item.date_added && text("收录于 ", "Added ") + item.date_added].filter(Boolean).join(" · ")));
        box.append(entry);
      }
    }
    if (report?.catalog_sha256) box.append(node("small", "SHA-256 · " + report.catalog_sha256, "mono"));
    return box;
  }

  function signalRow({signal, category, stale}) {
    const row = node("div", undefined, "se-item");
    const strength = new Map([
      ["high", text("强", "High")], ["moderate", text("中", "Moderate")], ["low", text("弱", "Low")]
    ]).get(signal.reliability) || text("未定", "Unknown");
    const label = node("div", undefined, "se-label");
    label.append(node("strong", signal.label), node("span", category),
      node("span", text("依据强度 · ", "Strength · ") + strength));
    if (stale) label.append(node("strong", text("已过期", "Expired"), "se-warning"));
    row.append(label, node("p", signal.value), note(signal.basis));
    const published = time(signal.published_at), expires = time(signal.expires_at);
    const metadata = [
      signal.version && text("版本 ", "Version ") + signal.version,
      published && text("发布于 ", "Published ") + published,
      expires && text("截止 ", "Expires ") + expires
    ].filter(Boolean);
    if (metadata.length) row.append(note(metadata.join(" · ")));
    return row;
  }

  function renderSignals(root, report) {
    root.replaceChildren();
    if (report?.status !== "available") {
      root.append(note(text("会话来源暂不可用，无法计算证据覆盖。", "Session signals unavailable. Coverage cannot be assessed.")));
      return;
    }
    const groups = new Map([
      ["evidence", text("网络出口", "Network egress")],
      ["gateway", text("授权 VPN 网关记录", "Authorized VPN gateway records")],
      ["site", text("本站会话与网页行为", "Local session and web activity")],
      ["workflow", text("服务端流程核验", "Server-verified workflow")],
      ["http", text("Agent 线索与请求声明", "Agent hints and request claims")],
      ["network", text("出口网络资料", "Network directory")],
      ["feed", text("离线来源情报", "Offline source intelligence")],
      ["self", text("自愿分享的本机自检", "Voluntary local checks")]
    ]);
    const sections = [
      ["observations", text("观测", "Observed")], ["claims", text("声明", "Claimed")],
      ["conflicts", text("冲突", "Conflict")], ["missing", text("缺失", "Missing")]
    ];
    const checked = time(report.checked_at);
    const entries = sections.flatMap(([key, category]) => list(report[key]).filter(signal => groups.has(signal?.group)).map(signal => ({
      key, category, signal, stale:signal.expired === true ||
        Boolean(checked && time(signal.expires_at) && signal.expires_at <= report.checked_at)
    })));

    // The server assigns a common group to correlated signals. Use the
    // groups actually reported, including gaps, without inventing weights.
    let observed = 0, claimed = 0, total = 0;
    const details = [];
    for (const [group, name] of groups) {
      const rows = entries.filter(row => row.signal.group === group);
      if (!rows.length) continue;
      // Opt-in self checks are statements, never another evidence source.
      if (group === "self") {
        if (rows.length !== 2 || !["self_language", "self_time"].every(kind =>
          rows.some(row => row.signal.kind === kind && ["claims", "conflicts"].includes(row.key)))) continue;
      } else {
        total++;
        if (rows.some(row => row.key === "observations" && !row.stale)) observed++;
        else if (rows.some(row => row.key === "claims" && !row.stale)) claimed++;
      }
      const flags = sections.map(([key, label]) => {
        const count = new Set(rows.filter(row => row.key === key && !row.stale).map(row => row.signal.kind)).size;
        return count && label + " " + count;
      }).filter(Boolean);
      if (rows.some(row => row.stale)) flags.push(text("已过期", "Expired"));
      const warning = rows.some(row => row.key === "conflicts" || row.stale);
      const box = disclosure(name, flags.join(" · "), warning);
      if (group === "self") box.append(note(text(
        "仅为单次勾选分享的语言和时间一致性声明。未知表示无法比较。服务端未验证，不计入证据覆盖、风险或 AI 研判。",
        "Each opt-in shares only language and time consistency. Unknown means comparison was unavailable. These unverified statements are excluded from coverage, risk and AI analysis."
      )));
      if (group === "http") box.append(note(text(
        "结合本站请求顺序、接收节奏和服务端记录复核。网络重试会影响节奏，客户端声明和多项弱线索都不能确认 Agent 或具体模型。",
        "Review local request order, timing and server records together. Retries affect timing. Client claims and weak hints cannot confirm an agent or model."
      )));
      if (group === "gateway") box.append(note(text(
        "网关记录仅供核对出口。多人可能共用出口，记录不能证明由谁发起请求。",
        "A gateway record describes an egress point. Multiple people may share it. It cannot identify a requester."
      )));
      for (const item of rows) box.append(signalRow(item));
      details.push(box);
    }
    const header = node("div", undefined, "se-label se-coverage");
    header.append(node("strong", total
      ? text("独立证据组 ", "Evidence groups ") + total + text(" · 有观测 ", " · Observed ") + observed +
        text(" · 仅声明 ", " · Claims only ") + claimed + text(" · 待补 ", " · Gaps ") + (total - observed - claimed)
      : text("暂无可核对的证据组", "No evidence groups available")));
    if (checked) header.append(node("span", text("核对时间 ", "Checked ") + checked));
    const bar = node("div", undefined, "se-bar");
    bar.setAttribute("aria-hidden", "true");
    for (let i = 0; i < total; i++) {
      bar.append(node("i", undefined, i < observed ? "se-observed" : i < observed + claimed ? "se-claimed" : ""));
    }
    root.append(header, bar, note(text(
      "仅统计本次返回的证据组，同源信号计一次。展开可查看依据和强度。过期记录不计入有效观测或声明，覆盖度不代表置信度。",
      "Only returned groups count, once each. Expand for evidence and strength. Expired records do not count as observations or claims. Coverage does not measure confidence."
    )), ...details);
    const limits = disclosure(text("采集边界与限制", "Scope and limitations"),
      text("浏览器原始设置、DNS 未采集", "Raw browser settings and DNS not collected"));
    limits.append(note(text(
      "语言与时间自检在本机完成，原始值不上传。本站不采集浏览器扩展或设备指纹，也不探测 DNS 解析路径。",
      "Language and time checks run locally. Raw values are not sent. Browser extensions and device fingerprints are not collected. DNS paths are not probed."
    )));
    for (const limitation of list(report.limitations)) limits.append(note(limitation));
    root.append(limits);
  }

  function clear() {
    panel?.remove();
    panel = reset = snapshot = undefined;
  }

  function canRead() {
    return !state.enterprise && (state.operator ? state.operator.role === "evidence" : !state.requireEvidenceApproval);
  }

  function render(data) {
    const path = $("session-path");
    const session = data?.session_id;
    if (!path || !session || state.selected !== session || !state.token || state.tab !== "sessions") return;
    clear();
    snapshot = data;
    const section = node("section");
    panel = section;
    section.id = "session-evidence";
    section.setAttribute("translate", "no");
    section.setAttribute("aria-labelledby", "se-title");
    const title = node("h3", text("来源证据与公开通报", "Source evidence and advisories"));
    title.id = "se-title";
    const signals = node("div");
    section.append(title, note(text(
      "网络出口可能由多人共享。线索不能确认个人身份，多项弱证据也不能认定 Agent。",
      "Network egress may be shared. Signals cannot identify a person or establish an agent by adding weak evidence."
    )), signals, advisories(data.public_advisories));
    renderSignals(signals, data.sources);
    path.after(section);
    if (!canRead()) {
      signals.before(note(text("当前权限仅可查看脱敏结果，未补查出口、VPN 或离线来源情报。",
        "Redacted view only. No extra egress, VPN or offline intelligence check was run.")));
      return;
    }
    const controls = node("div", undefined, "source-actions");
    const read = node("button", text("核对出口与离线情报", "Check egress and offline intelligence"));
    const hide = node("button", text("隐藏补查结果", "Hide additional results"), "text-button");
    read.type = hide.type = "button";
    hide.hidden = true;
    const status = note("");
    status.setAttribute("role", "status");
    controls.append(read, hide);
    signals.before(controls, note(text(
      "核对可能读取本站密封证据，读取会记录审计。仅在本地匹配，本面板不显示来源地址。",
      "Checks may read sealed evidence. Reads are audited. Matching stays local. This panel hides source addresses."
    )), status);
    let request = 0;
    reset = () => {
      request++;
      status.textContent = "";
      read.disabled = false;
      if (!hide.hidden) {
        hide.hidden = true;
        renderSignals(signals, data.sources);
      }
    };
    hide.onclick = () => { if (section === panel) { reset(); read.focus(); } };
    read.onclick = async () => {
      const generation = state.evidenceGeneration;
      const token = state.token;
      const current = () => section === panel && section.isConnected && session === state.selected &&
        state.tab === "sessions" && !document.hidden && token && token === state.token &&
        generation === state.evidenceGeneration && canRead();
      if (!current() || read.disabled) return;
      reset();
      const seq = request;
      read.disabled = true;
      status.textContent = text("正在核对本站证据…", "Checking local evidence…");
      try {
        const report = await json("/api/v1/sessions/" + encodeURIComponent(session) + "/source-identity?context=signals", {method:"POST"});
        if (seq !== request || !current()) return;
        if (report?.status !== "available") throw new Error();
        renderSignals(signals, report);
        hide.hidden = false;
        status.textContent = text("已更新来源证据。公开通报仍对应原会话快照。", "Source evidence updated. Advisories reflect the original session snapshot.");
      } catch (error) {
        if (seq !== request || !current()) return;
        status.textContent = error.status === 403
          ? text("请核对取证权限或审批状态。", "Check evidence permissions or approval.")
          : text("补查失败，仍显示原脱敏记录。", "Check failed. Original redacted records are shown.");
      } finally {
        if (seq === request && section === panel) read.disabled = false;
      }
    };
  }

  window.addEventListener("sahara:language", () => { if (snapshot) render(snapshot); });
  return {render, clear, hide:() => reset?.()};
})();
