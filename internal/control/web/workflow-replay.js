"use strict";

// Keep experiments in this tab only. Every recomputation is bound to the
// retained projection loaded by the timeline, including after a refresh.
const workflowReplay = (() => {
  let detail, stop;
  const t = (zh, en) => timeline.language === "zh" ? zh : en;
  function button(id, text, run) {
    const el = node("button", text);
    el.type = "button";
    el.id = "wf-replay-" + id;
    el.addEventListener("click", run);
    return el;
  }
  function select(id, name) {
    const el = node("select");
    el.id = "wf-replay-" + id;
    el.setAttribute("aria-label", name);
    return el;
  }
  function stamp(at) {
    return new Date(at * 1000).toISOString().replace("T", " ").replace("Z", " UTC");
  }
  function label(code) {
    if (code.startsWith("finding:")) return t("线索 · ", "Signal · ") + label(code.slice(8));
    return ({
      connected: t("所有会话可追溯到同一入口", "All sessions trace to one entry"),
      receipt_path: t("可从回执追溯到入口", "Receipt traces to entry"),
      protocol_continuity: t("协议交接", "Protocol continuity"),
      automation: t("自动化线索", "Automation signal"),
      rule_adaptation: t("规则变化后调整", "Rule adaptation"),
      context_use: t("使用上下文", "Context use"),
      retained_origin_missing: t("签发事件缺失", "Issuance missing"),
    })[code] || workflowText(code);
  }
  function render(analysis) {
    const root = $("workflow-replay");
    if (!root) return;
    const previous = stop?.();
    const resume = analysis && detail === analysis ? previous : null;
    stop = null;
    detail = analysis;
    root.replaceChildren();
    root.hidden = !analysis?.workflow_tasks.some(task => task.events.length);
    $("workflow-trace").hidden = false;
    if (root.hidden) return;
    if (!analysis.workflow_snapshot) {
      root.append(node("small", t("缺少回放快照，可先核对下方事件。", "Replay snapshot unavailable. Check the events below.")));
      return;
    }
    const bar = node("div", undefined, "wf-replay-bar wf-replay-entry");
    const picker = select("task", t("选择任务", "Select task"));
    analysis.workflow_tasks.forEach((task, i) => {
      if (task.events.length) picker.add(new Option(
        "#" + (i + 1) + " · " + workflowProtocol(task.entry) + " · " + task.scenario_version, String(i)));
    });
    picker.hidden = picker.length < 2;
    if (resume) picker.value = String(resume.task);
    const open = button("open", workflowText("replay"), () => start(false));
    const inspect = button("inspect", t("排除证据看变化", "Test exclusions"), () => start(true));
    bar.append(picker, open, inspect);
    root.append(bar);
    function start(counterfactual, saved) {
      const index = Number(picker.value);
      const task = analysis.workflow_tasks[index];
      const ticks = [...new Set([...task.events.map(e => e.received_at),
        ...task.edges.map(e => e.revoked_at).filter(at => at != null && at >= task.events[0].received_at)])].sort((a,b) => a-b);
      if (!ticks.length) return;
      let pos = saved?.pos ?? (counterfactual ? ticks.length - 1 : 0);
      let running = false, timer, version = 0;
      const dropped = saved?.dropped || new Set();
      const numbers = new Map(task.events.map((e,i) => [e.event_id, i + 1]));
      const visible = () => task.events.filter(e => e.received_at <= ticks[pos]);
      const active = () => detail === analysis && timeline.detail === analysis && !!state.token &&
        state.tab === "workflow" && !document.hidden && panel.isConnected;
      const panel = node("section", undefined, "wf-replay-panel");
      panel.setAttribute("aria-label", t("调查时光机与证据反事实分析", "Replay and counterfactuals"));
      const top = node("div", undefined, "wf-replay-bar");
      const heading = node("h3", [workflowText("replay"), picker.selectedOptions[0].text].join(" · "));
      const close = button("close", t("返回时间线", "Back to timeline"), () => {
        stop();
        stop = null;
        render(analysis);
        $("wf-replay-task").value = String(index);
        $(counterfactual ? "wf-replay-inspect" : "wf-replay-open").focus();
      });
      top.append(heading, close);
      const note = node("p", t("按中心接收时间回看留存证据，同时到达的记录合并显示。结果按当前规则回算，无法还原已清理的记录或当时的人工判断。",
        "Retained evidence grouped by receipt time, recomputed with current rules. Deleted records and past human decisions cannot be restored."), "muted");
      const clock = node("strong");
      clock.id = "wf-replay-clock";
      const slider = node("input");
      slider.type = "range";
      slider.id = "wf-replay-slider";
      slider.min = "0";
      slider.max = String(ticks.length - 1);
      slider.setAttribute("aria-label", t("接收时间", "Receipt time"));
      slider.addEventListener("input", () => move(Number(slider.value), true));
      const controls = node("div", undefined, "wf-replay-bar");
      const before = button("prev", t("上一步", "Previous"), () => move(pos - 1));
      const next = button("next", t("下一步", "Next"), () => move(pos + 1));
      const speed = select("speed", t("播放速度", "Playback speed"));
      for (const n of [1,2,5]) speed.add(new Option(n + "×", n));
      const play = button("play", "", () => {
        if (running) return pause();
        running = true;
        move(pos === ticks.length - 1 ? 0 : pos + 1, false, true);
      });
      const end = button("end", t("跳到最新", "Latest"), () => move(ticks.length - 1));
      const jump = select("jump", workflowText("jump"));
      jump.add(new Option(t("跳至事件…", "Jump to event…"), ""));
      const positions = new Map(ticks.map((tick, i) => [tick, i]));
      for (const event of task.events) {
        const stages = event.stages.filter(stage => stage !== "attempt" || event.stages.length === 1);
        const title = [`#${numbers.get(event.event_id)}`, workflowProtocol(event.protocol), ...stages.map(label)];
        if (event.evidence_source === "behavior_marker") title.push(label("weakMarker"));
        jump.add(new Option(title.join(" · "), positions.get(event.received_at)));
      }
      jump.addEventListener("change", () => {
        if (jump.value !== "") move(Number(jump.value));
        jump.value = "";
      });
      controls.append(before, play, next, end, speed, jump);
      const verdict = node("div");
      verdict.id = "wf-replay-comparison";
      verdict.setAttribute("aria-live", "polite");
      const lab = node("h3", t("哪些证据影响结论？", "Which events support the conclusions?"));
      const help = node("p", t("勾选事件或选择整个会话，查看缺少这些证据时还能确认哪些结论。原始记录保持不变，切换时点后重置选择。",
        "Exclude events or a session to test the same cohort. The original stays intact. Moving in time clears exclusions."), "muted");
      const tools = node("div", undefined, "wf-replay-bar");
      const groups = select("group", t("批量排除", "Group exclusion"));
      const limit = node("small", "", "muted");
      const bulk = new Map();
      groups.addEventListener("change", () => {
        const set = bulk.get(groups.value);
        if (!set) return;
        pause();
        for (const id of set) dropped.add(id);
        groups.value = "";
        sync();
        request();
      });
      const reset = button("reset", "", () => { pause(); dropped.clear(); sync(); request(); });
      tools.append(groups, reset, limit);
      const evidence = node("div", undefined, "wf-replay-evidence");
      evidence.id = "wf-replay-events";
      const scanBar = node("div", undefined, "wf-replay-bar");
      const claim = select("claim", t("选择要检验的结论", "Claim to test"));
      const scan = button("scan", t("逐条排除，查找关键证据", "Find critical evidence"), () => { pause(); request(claim.value); });
      const scanNote = node("small", "", "muted");
      scanBar.append(claim, scan, scanNote);
      const report = node("div");
      report.id = "wf-replay-scan-result";
      report.setAttribute("role", "status");
      claim.addEventListener("change", () => report.replaceChildren());
      panel.append(top, note, clock, slider, controls, verdict, lab, help, tools, evidence, scanBar, report);
      root.replaceChildren(panel);
      $("workflow-trace").hidden = true;
      function pause() {
        running = false;
        clearTimeout(timer);
        play.textContent = t("播放", "Play");
      }
      stop = () => {
        pause();
        version++;
        return {task:index, pos, dropped};
      };
      function sync() {
        reset.textContent = t("撤销排除", "Reset exclusions") + " (" + dropped.size + ")";
        reset.disabled = !dropped.size;
        for (const box of evidence.querySelectorAll("input")) {
          box.checked = dropped.has(box.value);
          box.disabled = !box.checked && dropped.size >= 2048;
        }
        let capped = false;
        for (const option of groups.options) {
          const ids = bulk.get(option.value);
          if (!ids) continue;
          option.disabled = dropped.size + ids.filter(id => !dropped.has(id)).length > 2048;
          capped ||= option.disabled;
        }
        limit.textContent = capped ? t("单次最多排除 2,048 条事件。", "Exclude up to 2,048 events.") : "";
      }
      function move(target, debounce = false, auto = false, initial = false) {
        clearTimeout(timer);
        if (!auto || target >= ticks.length - 1) pause();
        if (running) play.textContent = t("暂停", "Pause");
        pos = Math.min(ticks.length - 1, Math.max(0, target));
        if (!initial) dropped.clear();
        before.disabled = pos === 0;
        next.disabled = end.disabled = pos === ticks.length - 1;
        play.disabled = ticks.length < 2;
        slider.value = String(pos);
        clock.textContent = (pos + 1) + " / " + ticks.length + "  ·  " + stamp(ticks[pos]);
        slider.setAttribute("aria-valuetext", clock.textContent);
        const events = visible();
        const revoked = new Set(task.edges.filter(edge => edge.revoked_at != null && edge.revoked_at <= ticks[pos]).map(edge => edge.origin_event_id));
        const sessions = new Map();
        groups.replaceChildren(new Option(t("按组排除证据…", "Exclude a group…"), ""));
        bulk.clear();
        function group(key, title, id) {
          if (!bulk.has(key)) {
            groups.add(new Option(title, key));
            bulk.set(key, []);
          }
          bulk.get(key).push(id);
        }
        for (const e of events) {
          const id = e.session_id;
          if (!sessions.has(id)) sessions.set(id, sessions.size + 1);
          group("session:" + id, t("会话 ", "Session ") + sessions.get(id) + " · " + id.slice(0,8), e.event_id);
        }
        for (const e of events) {
          if (e.sensor_id) group("sensor:" + e.sensor_id, t("探针 · ", "Sensor · ") + e.sensor_id, e.event_id);
          if (e.evidence_source === "behavior_marker") group("markers", t("全部行为标记", "All behavior markers"), e.event_id);
        }
        evidence.replaceChildren();
        for (const e of events) {
          const row = node("label");
          const box = node("input");
          box.type = "checkbox";
          box.value = e.event_id;
          box.addEventListener("change", () => {
            pause();
            if (box.checked && dropped.size < 2048) dropped.add(e.event_id);
            else dropped.delete(e.event_id);
            sync();
            request();
          });
          const info = node("span");
          const meta = ["#" + numbers.get(e.event_id), workflowProtocol(e.protocol), t("会话 ", "Session ") + sessions.get(e.session_id),
            ...e.stages.filter(s => s !== "attempt" || e.stages.length === 1).map(label)];
          if (e.evidence_source === "behavior_marker") meta.push(label("weakMarker"));
          if (e.failure) meta.push(label(e.failure));
          if (revoked.has(e.event_id)) meta.push(label("handoff_revoked"));
          info.append(node("strong", meta.join(" · ")), node("small", [stamp(e.received_at),e.sensor_id,e.event_id].filter(Boolean).join(" · "), "muted"));
          if (e.business) {
            const {revision, view} = e.business;
            const parts = [label("businessRevision") + " " + revision, label(view.status)];
            if (view.snapshot_at) parts.push(label("snapshotAt") + " " + view.snapshot_at);
            if (view.record?.purchase) {
              const p = view.record.purchase;
              parts.push(p.number, t("预留 ", "Reserved ") + p.reserved_cny + " CNY", t("分配 ", "Allocated ") + p.allocated_units);
            }
            info.append(node("small", parts.join(" · ")));
          }
          row.classList.toggle("arrival", e.received_at === ticks[pos]);
          row.append(box, info);
          evidence.append(row);
        }
        evidence.scrollTop = evidence.scrollHeight;
        sync();
        if (debounce) {
          version++;
          pending();
          timer = setTimeout(() => request(), 150);
        } else request();
      }
      function pending() {
        scan.disabled = claim.disabled = true;
        report.replaceChildren();
        verdict.replaceChildren(node("p", t("正在复算…", "Recomputing…"), "muted"));
      }
      function stepSummary(data) {
        const current = data.at, prior = data.previous;
        const changes = [];
        for (const e of task.events) {
          if (e.received_at === ticks[pos]) changes.push("#" + numbers.get(e.event_id) + " " + workflowProtocol(e.protocol));
        }
        for (const edge of task.edges) {
          if (edge.revoked_at === ticks[pos]) changes.push(label("handoff_revoked") + " #" + numbers.get(edge.origin_event_id));
        }
        if (prior) {
          for (const key of ["connected","receipt_path"]) {
            if (current[key] !== prior[key]) changes.push(label(key) + (current[key] ? t("（已确认）", " (supported)") : t("（待核）", " (unconfirmed)")));
          }
          if (prior.risk !== current.risk) changes.push(label("risk") + " " + label(prior.risk) + " → " + label(current.risk));
          if (prior.links !== current.links) changes.push(label("handoff") + " " + prior.links + " → " + current.links);
        }
        return node("div", t("此刻变化　", "At this step · ") + changes.join(" · "), "wf-replay-step");
      }
      function column(title, f, base) {
        const el = node("section");
        const yes = t("可确认", "Supported"), unknown = t("证据不足", "Unconfirmed");
        el.append(node("h4", title), node("small", [
          f.events + t(" 条事件", " events"), f.sessions + t(" 个会话", " sessions"),
          f.links + t(" 次交接", " handoffs"), f.fragments + t(" 段来源未知", " unrooted"),
          f.revocations + t(" 次撤销", " revoked")].join(" · ")));
        for (const key of ["connected","receipt_path"]) {
          const row = node("p", label(key) + " · " + (f[key] ? yes : unknown));
          if (base && f[key] !== base[key]) row.className = "wf-replay-change";
          el.append(row);
        }
        el.append(node("p", label("risk") + " · " + label(f.risk)),
          node("small", f.stages.map(label).join(" / ") || t("无可观察阶段", "No observed stages")));
        if (f.findings.length) el.append(node("small", t("行为线索 · ", "Signals · ") + f.findings.map(label).join(" / ")));
        if (f.gaps.length) el.append(node("small", f.gaps.map(label).join(" / "), "wf-replay-change"));
        if (base) {
          const diff = (a,b) => [...a.stages,...a.findings].filter(x => !b.stages.includes(x) && !b.findings.includes(x)).map(label);
          const lost = diff(base,f), gained = diff(f,base);
          if (lost.length) el.append(node("strong", t("不再观察到 · ", "No longer observed · ") + lost.join(" / "), "wf-replay-change"));
          if (gained.length) el.append(node("strong", t("新增 · ", "Added · ") + gained.join(" / ")));
        }
        return el;
      }
      async function request(target = "") {
        const run = ++version;
        const input = {task:index, through:ticks[pos], snapshot:analysis.workflow_snapshot, exclude:[...dropped], claim:target};
        pending();
        try {
          const data = await json("/api/v1/sessions/" + encodeURIComponent(analysis.session_id) + "/workflow-replay",
            {method:"POST", body:JSON.stringify(input)});
          if (run !== version || !active()) return;
          const grid = node("div", undefined, "wf-replay-grid");
          grid.append(column(t("所选时点", "Selected time"), data.at));
          if (pos < ticks.length - 1) grid.append(column(t("最新留存 · 对照", "Latest retained"), data.latest, data.at));
          if (dropped.size) grid.append(column(t("假设排除后", "After exclusion"), data.without, data.at));
          verdict.replaceChildren(stepSummary(data), grid);
          const choices = [...["connected","receipt_path"].filter(key => data.at[key]), ...data.at.stages,
            ...data.at.findings.map(code => "finding:" + code)];
          const preferred = target || claim.value;
          claim.replaceChildren(...choices.map(key => new Option(label(key),key)));
          if (choices.includes(preferred)) claim.value = preferred;
          scan.disabled = claim.disabled = !!dropped.size || data.at.events > 80 || !choices.length;
          scanNote.textContent = dropped.size ? t("撤销排除后可自动分析。", "Reset exclusions to scan.") :
            data.at.events > 80 ? t("自动分析限 80 条，可手动排除。", "Automatic scan limited to 80 events.") :
            t("仅检验当前可确认的结论。", "Tests supported claims only.");
          if (data.scan) {
            const ids = list => list.map(id => "#" + numbers.get(id)).join(", ") || t("无", "None");
            report.append(node("h4", label(data.scan.claim)),
              node("p", t("单独排除即失去支持 · ", "Individually necessary · ") + ids(data.scan.critical)),
              node("p", t("一组可独立支持的证据 · ", "One sufficient set · ") + ids(data.scan.support)),
              node("small", t("按事件顺序尝试精简，可能存在其他或更短的组合。只检验证据依赖，不证明行为因果或操作者身份。",
                "Greedy reduction in event order. Other or shorter sets may exist. Tests evidence dependence, not causality or identity.")));
          }
          if (running) timer = setTimeout(() => move(pos + 1, false, true), 1500 / Number(speed.value));
        } catch (err) {
          if (run !== version || !active()) return;
          pause();
          if ([401,403,409].includes(err.status)) {
            document.dispatchEvent(new Event("sahara:clear-case"));
            timeline.detail = null;
            timeline.status = err.status === 409 ? "replayChanged" : err.status === 403 ? "forbidden" : "unauthorized";
            renderWorkflowTimeline();
            $("workflow-reload").focus();
            return;
          }
          verdict.replaceChildren(node("p", t("复算失败，请重试或重新读取任务。", "Recomputation failed. Retry or reload."), "wf-replay-change"),
            button("retry", t("重试", "Retry"), () => request(target)),
            button("reload", workflowText("reload"), refreshWorkflowTimeline));
        }
      }
      move(pos, false, false, true);
      if (!saved) (counterfactual ? groups : slider).focus();
    }
    if (resume) start(false, resume);
  }
  return {render};
})();
