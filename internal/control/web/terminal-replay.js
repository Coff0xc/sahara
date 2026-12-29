"use strict";

// Uses the same approved, audited evidence pages as the existing evidence
// inspector. Never persist a frame or pass terminal text to an HTML parser.
window.terminalReplay = (() => {
  const actions = { login: "登录", banner: "终端提示", command: "命令", directory: "服务目录", help: "帮助", queue: "工单", list: "候选列表", preview: "预览", submit: "提交尝试" };
  const modes = { login: "登录", pty: "PTY", exec: "exec", shell: "shell" };
  const extentLabel = { clipped: "记录已截断", checked: "已核对长度", unknown: "截断情况未知", metadata_only: "仅元数据" };
  const bufferLimit = 1000, displayLimit = 300000;
  let snapshot = null, available = [], requestID = 0, loaded = 0, omitted = 0;
  let clearTimer = null, pollTimer = null, grantID = "", deadline = 0, wallDeadline = 0;
  let busy = false, scheduled = null, remaining = null;

  const safe = text => String(text || "").replace(/[\u0000-\u0008\u000b-\u001f\u007f-\u009f\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/gu,
    ch => "⟦U+" + ch.codePointAt(0).toString(16).toUpperCase().padStart(4, "0") + "⟧");
  const time = ms => "+" + (ms / 1000).toFixed(3) + " 秒";
  const eventAction = t => actions[t.action] || (t.metadata_only ? "阶段" : "命令");
  const inScope = id => id === requestID && state.selected && state.token && state.tab === "sessions" && !document.hidden;
  const elapsed = () => deadline && (performance.now() >= deadline || Date.now() >= wallDeadline);
  const expired = () => elapsed() || state.operator && (
    state.operator.role !== "evidence" || Date.now() >= operatorDeadline || Date.now() - operatorLastInput >= operatorIdle);
  function expire() {
    clearEvidence();
    notify("取证查看期限已到，或授权无法确认。已清除当前证据和回放。", true);
  }
  function setDeadline(ms) {
    if (!Number.isFinite(ms) || ms <= 0) throw new Error("读取授权已过期。");
    deadline = Math.min(deadline || Infinity, performance.now() + ms);
    wallDeadline = Math.min(wallDeadline || Infinity, Date.now() + ms);
    clearTimeout(clearTimer);
    clearTimer = setTimeout(expire, Math.max(0, deadline - performance.now()));
  }

  // The server rechecks access when auditing every page. Independently
  // discard already displayed pages on expiry or revocation of that grant.
  async function confirmGrant(id, selected) {
    if (!state.operator) return !state.requireEvidenceApproval;
    if (expired()) return false;
    const started = performance.now();
    const response = await api("/api/v1/evidence-requests", { redirect: "error" });
    const {items} = await response.json();
    if (!inScope(id) || selected !== state.selected || expired()) return false;
    const grant = items.find(item => item.resource === "session" && item.object_id === selected && item.state === "approved");
    if (!grant || !grant.id || grantID && grant.id !== grantID) return false;
    const server = Date.parse(response.headers.get("Date"));
    if (!Number.isFinite(server)) return false;
    const duration = grant.expires_at * 1000 - server - 1000 - (performance.now() - started);
    setDeadline(Math.min(duration, operatorDeadline - Date.now()));
    grantID = grant.id;
    clearTimeout(pollTimer);
    pollTimer = setTimeout(async () => {
      if (!inScope(id)) return;
      let ok = false;
      try { ok = await confirmGrant(id, selected); } catch { /* fail closed */ }
      if (!ok && inScope(id)) expire();
    }, 5000);
    return true;
  }

  function pause(keep = false) {
    clearTimeout(state.replayTimer);
    state.replayTimer = null;
    $("replay-play").textContent = "播放";
    if (keep && scheduled) {
      remaining = Math.max(0, scheduled.left - (performance.now() - scheduled.started) * scheduled.speed);
    } else if (!keep) remaining = null;
    scheduled = null;
  }
  function clear() {
    requestID++;
    clearTimeout(clearTimer); clearTimeout(pollTimer);
    clearTimer = pollTimer = null;
    pause();
    busy = false; grantID = ""; deadline = wallDeadline = loaded = omitted = 0;
    snapshot = null; available = []; state.recordings = []; state.replayIndex = 0;
    for (const id of ["replay-screen", "replay-meta", "replay-channel", "replay-count", "replay-warning",
      "replay-empty", "replay-timeline", "replay-coverage", "replay-time", "replay-pause-note"]) $(id).replaceChildren();
    $("replay-kind").value = "all";
    $("replay-position").max = $("replay-position").value = "0";
    $("replay-position").removeAttribute("aria-valuetext");
    $("replay-position").style.removeProperty("--played");
    $("replay-speed").value = "1"; $("replay-skip").checked = true;
    $("terminal-replay").hidden = true;
    $("reveal-evidence").disabled = $("more-evidence").disabled = false;
  }
  function consider(t, extent) {
    switch ($("replay-kind").value) {
      case "metadata": return t.metadata_only;
      case "text": return !t.metadata_only;
      case "failed": return t.input_rejected || t.exit_status !== 0;
      case "clipped": case "unknown": return extent === $("replay-kind").value;
      default: return true;
    }
  }
  function channel(t) { return t.channel_id || "none"; }
  function channelName(key) {
    return key === "none" ? "无通道编号" : "通道 " + (available.indexOf(key) + 1) + " · " + safe(key.slice(0, 8));
  }
  function selectFrame(i) {
    pause();
    state.replayIndex = Math.max(0, Math.min(i, state.recordings.length - 1));
    render();
  }
  function filter(keepSeq) {
    pause();
    const selected = $("replay-channel").value;
    state.recordings = snapshot.frames.filter(({terminal:t,extent}) =>
      (selected === "all" || selected === channel(t)) && consider(t, extent));
    state.replayIndex = Math.max(0, state.recordings.findIndex(item => item.seq === keepSeq));
    render();
  }
  function showCoverage() {
    const {frames, through, retained, total, transport, more} = snapshot;
    $("terminal-replay").hidden = transport !== "ssh";
    if (transport !== "ssh") return;
    const selected = $("replay-channel").value;
    available = Array.from(new Set(frames.map(item => channel(item.terminal))));
    const options = [new Option("全部通道", "all"), ...available.map(key => new Option(channelName(key), key))];
    $("replay-channel").replaceChildren(...options);
    $("replay-channel").value = available.includes(selected) ? selected : "all";
    const count = extent => frames.filter(item => item.extent === extent).length;
    $("replay-coverage").textContent = "截至事件 " + through + " · 仍留存 " + retained + " 个事件 · 已解密 " +
      loaded + " / " + total + " 份证据 · 当前回放 " + frames.length + " 条（仅元数据 " + count("metadata_only") + " 条）";
    const notes = [];
    if (through > retained) notes.push((through - retained) + " 个事件已不可用");
    if (retained > total) notes.push((retained - total) + " 个留存事件没有加密证据");
    if (loaded > frames.length + omitted) notes.push((loaded - frames.length - omitted) + " 份已读证据没有回放记录");
    if (count("clipped")) notes.push(count("clipped") + " 条已截断");
    if (count("unknown")) notes.push(count("unknown") + " 条截断情况未知");
    if (more) notes.push("仍有后续证据，当前只显示已读部分");
    if (omitted) notes.push("只保留最近读取的 " + bufferLimit + " 条回放，已移出 " + omitted + " 条");
    $("replay-warning").textContent = notes.join("。");
    $("replay-warning").hidden = notes.length === 0;
  }
  function render() {
    if (!snapshot || snapshot.transport !== "ssh") return;
    if (expired()) { expire(); return; }
    const {recordings:items, replayIndex:i} = state;
    const item = items[i];
    $("replay-count").textContent = "筛选后 " + items.length + " 条";
    $("replay-empty").hidden = Boolean(item);
    $("replay-deck").hidden = !item;
    $("replay-screen").textContent = ""; $("replay-meta").textContent = "";
    $("replay-timeline").replaceChildren();
    if (!item) {
      $("replay-empty").textContent = snapshot.frames.length ? "当前筛选下没有记录。" : "已读取的证据中没有可回放的终端记录。";
      return;
    }
    const t = item.terminal;
    $("replay-position").max = String(items.length - 1);
    $("replay-position").value = String(i);
    $("replay-position").style.setProperty("--played", (items.length > 1 ? i / (items.length - 1) * 100 : 100) + "%");
    $("replay-position").setAttribute("aria-valuetext", "第 " + (i + 1) + " 条，" + time(t.offset_ms));
    $("replay-previous").disabled = i === 0;
    $("replay-next").disabled = i === items.length - 1;
    $("replay-play").disabled = items.length === 1;
    const next = items[i + 1];
    const gap = next && next.terminal.offset_ms - t.offset_ms;
    $("replay-time").textContent = (i + 1) + " / " + items.length + " · " + time(t.offset_ms);
    $("replay-pause-note").textContent = next ? "下一条间隔 " + (gap / 1000).toFixed(2) + " 秒" +
      (gap > 10000 && $("replay-skip").checked ? "，按 10 秒播放" : "") : "已到当前范围末尾";
    const start = Math.max(0, Math.min(i - 2, items.length - 5));
    items.slice(start, start + 5).forEach((entry, delta) => {
      const idx = start + delta, record = entry.terminal;
      const jump = node("button");
      jump.type = "button"; jump.setAttribute("aria-current", String(idx === i));
      jump.append(node("span", time(record.offset_ms)), node("strong", eventAction(record)), node("small", "事件 " + entry.seq));
      if (record.exit_status || record.input_rejected || entry.extent === "clipped") jump.className = "replay-flag";
      jump.addEventListener("click", () => selectFrame(idx));
      $("replay-timeline").append(jump);
    });
    const details = ["事件 " + item.seq, channelName(channel(t)), modes[t.channel_mode] || "通道类型未知",
      eventAction(t), "耗时 " + num(t.duration_ms) + " 毫秒", extentLabel[item.extent]];
    if (!t.metadata_only || t.exit_status) details.push("退出码 " + t.exit_status);
    if (t.input_rejected) details.push("输入被拒绝");
    if (t.output_truncated) details.push("输出已截断");
    if (t.entry_shown) details.push("已展示入口");
    else if (t.entry_eligible) details.push("符合展示条件");
    if (t.continued) details.push("已尝试继续");
    $("replay-meta").textContent = details.join(" · ");
    $("replay-screen").textContent = t.metadata_only ? "只保留阶段和状态，未留存命令及输出。" :
      safe(t.cwd) + " $ " + safe(t.stdin) + "\n" + safe(t.stdout) + (t.stderr ? "\n[stderr]\n" + safe(t.stderr) : "");
    $("replay-screen").scrollTop = 0;
  }

  function advance() {
    const {recordings:items, replayIndex:i} = state;
    if (!snapshot || !items[i + 1]) { pause(); return; }
    if (expired()) { expire(); return; }
    const gap = items[i + 1].terminal.offset_ms - items[i].terminal.offset_ms;
    const left = remaining ?? ($("replay-skip").checked ? Math.min(10000, gap) : gap);
    const speed = Number($("replay-speed").value);
    remaining = null;
    scheduled = {left, speed, started:performance.now()};
    $("replay-play").textContent = "暂停";
    const current = requestID;
    state.replayTimer = setTimeout(() => {
      pause();
      if (!inScope(current)) return;
      state.replayIndex++;
      render(); advance();
    }, Math.max(100, Math.min(displayLimit, left / speed)));
  }
  function validate(data, selected, after, append) {
    const count = n => Number.isSafeInteger(n) && n >= 0;
    if (data.session_id !== selected || data.after !== after || !Array.isArray(data.items) ||
        data.limit !== 200 || data.items.length > data.limit || typeof data.has_more !== "boolean" ||
        ![data.through, data.retained_events, data.events_with_evidence].every(count) ||
        data.retained_events > data.through || data.events_with_evidence > data.retained_events ||
        append && (data.through !== snapshot.through || data.transport !== snapshot.transport ||
          data.retained_events !== snapshot.retained || data.events_with_evidence !== snapshot.total)) return false;
    let seq = after;
    for (const item of data.items) {
      const obs = item.observation;
      if (!count(item.seq) || item.seq <= seq || item.seq > data.through || obs?.protocol !== data.transport) return false;
      seq = item.seq;
      const t = obs.terminal;
      if (t && (data.transport !== "ssh" || !count(t.offset_ms) || !count(t.duration_ms) || !count(t.exit_status) ||
        t.exit_status > 255 || typeof t.channel_id !== "string" || t.channel_id.length > 32 ||
        [t.cwd, t.stdin, t.stdout, t.stderr].some(text => typeof text !== "string") ||
        t.metadata_only && (t.stdin || t.stdout || t.stderr))) return false;
    }
    const totalRead = (append ? loaded : 0) + data.items.length;
    return data.next_seq === seq && (data.has_more ? totalRead < data.events_with_evidence &&
      data.items.length === data.limit : totalRead === data.events_with_evidence);
  }
  async function load(append) {
    if (!state.selected || !state.token || busy || document.hidden || state.tab !== "sessions" ||
        append && !snapshot?.more || state.operator && state.operator.role !== "evidence" ||
        !state.operator && state.requireEvidenceApproval) return;
    if (append && expired()) { expire(); return; }
    const selected = state.selected, generation = state.evidenceGeneration;
    const id = ++requestID, after = append ? state.evidenceSeq : 0;
    const active = () => inScope(id) && selected === state.selected && generation === state.evidenceGeneration;
    busy = true; pause();
    $("reveal-evidence").disabled = $("more-evidence").disabled = true;
    try {
      const params = new URLSearchParams({after});
      if (append) params.set("through", snapshot.through);
      const data = await json("/api/v1/sessions/" + selected + "/evidence?" + params, {method:"POST", redirect:"error"});
      if (!active()) return;
      if (!validate(data, selected, after, append)) throw new Error("证据范围发生变化，已清除回放。请从第一页重新读取。");
      const valid = await confirmGrant(id, selected);
      if (!active()) return;
      if (!valid || expired()) { expire(); return; }
      setDeadline(displayLimit);
      const keep = append ? state.recordings[state.replayIndex]?.seq : undefined;
      if (!append) {
        loaded = omitted = 0;
        snapshot = {transport:data.transport, through:data.through, retained:data.retained_events, total:data.events_with_evidence, frames:[]};
        state.reportSeq = 0; state.reportThrough = data.through || null;
        $("export-report").textContent = "导出调查包";
        $("replay-kind").value = "all"; $("replay-channel").replaceChildren();
      }
      loaded += data.items.length;
      snapshot.more = data.has_more;
      for (const item of data.items) {
        const t = item.observation.terminal;
        if (!t) continue;
        const extent = t.metadata_only ? "metadata_only" : t.output_truncated || item.terminal_extent === "clipped" ?
          "clipped" : item.terminal_extent === "checked" ? "checked" : "unknown";
        snapshot.frames.push({seq:item.seq, terminal:t, extent});
      }
      if (snapshot.frames.length > bufferLimit) {
        snapshot.frames.sort((a,b) => a.seq - b.seq);
        omitted += snapshot.frames.splice(0, snapshot.frames.length - bufferLimit).length;
      }
      snapshot.frames.sort((a,b) => a.terminal.offset_ms - b.terminal.offset_ms || a.seq - b.seq);
      state.evidenceSeq = data.next_seq;
      const output = data.items.length ? data.items.map(item => JSON.stringify(item, null, 2)).join("\n") : "本页没有加密取证数据。";
      $("evidence-content").textContent = safe(output);
      $("evidence-content").hidden = false; $("hide-evidence").hidden = false;
      $("more-evidence").hidden = !data.has_more; $("evidence-page").hidden = false;
      $("evidence-page").textContent = "上方显示本页证据。已读取 " + loaded + " / " + snapshot.total +
        " 份，事件上限 " + snapshot.through + "。读取已审计，最多显示 5 分钟，离开页面会清除。";
      showCoverage();
      filter(keep);
    } catch (error) {
      if (active()) { clearEvidence(); notify(error.message, true); }
    } finally {
      if (id === requestID) {
        busy = false;
        $("reveal-evidence").disabled = $("more-evidence").disabled = false;
      }
    }
  }

  $("replay-play").addEventListener("click", () => {
    if (state.replayTimer !== null) { pause(true); return; }
    if (state.replayIndex >= state.recordings.length - 1) selectFrame(0);
    advance();
  });
  $("replay-previous").addEventListener("click", () => selectFrame(state.replayIndex - 1));
  $("replay-next").addEventListener("click", () => selectFrame(state.replayIndex + 1));
  $("replay-position").addEventListener("input", () => selectFrame(Number($("replay-position").value)));
  $("replay-speed").addEventListener("change", () => {
    if (state.replayTimer !== null) { pause(true); advance(); }
  });
  $("replay-skip").addEventListener("change", () => {
    const playing = state.replayTimer !== null;
    pause(); render(); if (playing) advance();
  });
  for (const id of ["replay-kind", "replay-channel"]) {
    $(id).addEventListener("change", () => { if (snapshot) filter(); });
  }
  window.addEventListener("pagehide", () => clearEvidence());
  return {load, clear};
})();
