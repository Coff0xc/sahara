"use strict";

workspaceTitles.enterprise = "区域治理";
workspaceDescriptions.enterprise = "按授权查看站点摘要和管理证据保全。";
const enterprisePolicy = (() => {
  const endpoint = "/api/v1/enterprise/summary", form = $("enterprise-hold");
  const directory = $("enterprise-directory"), origin = directory.parentElement, anchor = directory.nextSibling;
  const feedback = text => { $("enterprise-feedback").textContent = text; };
  let epoch = 0, latest;
  // Reporting and release workflows share navigation only. A failed refresh
  // must remove the old tenant's metrics, not silently leave them on screen.
  const overview = (() => {
    const t = consoleText, part = id => $("regional-" + id);
    const unknown = () => t("未知","Unknown");
    const count = x => Number.isSafeInteger(x) && x >= 0;
    const show = x => count(x) ? String(x) : unknown();
    const time = value => typeof value === "string" && value.endsWith("Z") && Number.isFinite(Date.parse(value)) ?
      new Date(value).toISOString().replace(".000Z","Z") : unknown();
    let snapshot = null, sequence = 0, failed = false;
    function removeData() {
      snapshot = null;
      for (const key of ["window","totals","details","feedback"]) part(key).replaceChildren();
    }
    function reset() {
      ++sequence;
      removeData();
      failed = false;
      part("overview").hidden = true;
      part("refresh").disabled = false;
    }
    function fraction(n,d) {
      if (!count(n) || !count(d) || n>d) return unknown();
      const percent = d===0 ? unknown() : new Intl.NumberFormat("en",{style:"percent",maximumSignificantDigits:4}).format(n/d);
      return n + " / " + d + " · " + percent;
    }
    function rate(totals) {
      return totals?.current>0 ? fraction(totals.rejected,totals.requests) : unknown();
    }
    function coverage(totals) {
      const values = [totals?.current,totals?.missing,totals?.stale,totals?.conflict];
      if (!values.every(count)) return unknown();
      const total = values.reduce((a,b)=>a+b);
      return total ? values[0] + " / " + total : unknown();
    }
    function gaps(totals) {
      return [t("缺报 ","Missing ") + show(totals?.missing), t("过期 ","Stale ") + show(totals?.stale),
        t("冲突 ","Conflicts ") + show(totals?.conflict)].join(" · ");
    }
    function siteTable(sites) {
      const scroll = node("div","","table-scroll"), table = node("table"), head = table.createTHead().insertRow();
      for (const title of [t("站点","Site"),t("报告状态","Report status"),t("实际 / 目标修订","Actual / target revision"),
        t("最近心跳（UTC）","Last heartbeat (UTC)"),t("健康 / 在册","Healthy / registered"),t("队列年龄","Queue age"),t("拒收 / 请求","Rejected / requests")]) {
        const th = node("th",title);
        th.scope = "col";
        head.append(th);
      }
      const body = table.createTBody();
      for (const site of sites) {
        const row = body.insertRow();
        const status = {current:t("有效","Current"),missing:t("缺报","Missing"),stale:t("已过期","Stale"),conflict:t("冲突待复核","Conflict under review")};
        const live = site.status === "current" ? site : {};
        for (const text of [site.site_id || unknown(),Object.hasOwn(status,site.status) ? status[site.status] : unknown(),
          count(live.actual_revision) || count(live.target_revision) ? show(live.actual_revision) + " / " + show(live.target_revision) : unknown(),
          time(live.heartbeat),fraction(live.healthy,live.registered),
          count(live.queue_age_seconds) ? live.queue_age_seconds + t(" 秒"," s") : unknown(),fraction(live.rejected,live.requests)])
          row.insertCell().textContent = text;
      }
      scroll.append(table);
      return scroll;
    }
    function render() {
      if (failed) part("feedback").textContent = t("汇总暂不可用。请核对授权与报告时窗。","Totals unavailable. Check access and the reporting window.");
      if (!snapshot) return;
      const d = snapshot, totals = d.totals;
      const levels = {headquarters:t("总部","Headquarters"),region:t("区域","Region"),site:t("站点","Site")};
      part("window").textContent = [d.tenant_id,levels[d.level],time(d.from)+" – "+time(d.until)].join(" · ");
      const worst = d.regions.find(x => x.region_id===d.worst_region && x.totals?.current>0 &&
        x.totals.requests>0 && rate(x.totals)!==unknown());
      part("totals").replaceChildren(...[
        [t("有效报告 / 应报站点","Current reports / expected sites"),coverage(totals)],
        [t("拒收数 / 请求数 · 拒收率","Rejected / requests · rejection rate"),rate(totals)],
        [t("报告缺口","Reporting gaps"),gaps(totals)],
        [t("拒收率最高的地区","Highest rejection rate"),worst ? worst.region_id+" · "+rate(worst.totals) : unknown()]
      ].map(([title,value]) => {
        const item=node("div");
        item.append(node("small",title),node("p",value));
        return item;
      }));
      const expanded = new Set(Array.from(part("details").querySelectorAll("details[open]"),el=>el.dataset.region));
      part("details").replaceChildren(...d.regions.map(region=>{
        const details = node("details","","panel");
        details.dataset.region = region.region_id;
        details.open = expanded.has(region.region_id);
        details.append(node("summary",region.region_id+" · "+t("有效报告 ","Current reports ")+coverage(region.totals)+" · "+
          t("拒收 / 请求 ","Rejected / requests ")+rate(region.totals)),node("p",gaps(region.totals),"muted"));
        if (d.level==="headquarters") details.append(node("p",t("总部仅接收区域汇总。","Headquarters receives regional totals only."),"muted"));
        else if (region.sites?.length) details.append(siteTable(region.sites));
        else details.append(node("p",t("没有可查看的站点报告。","No site reports available."),"muted"));
        return details;
      }));
      part("feedback").textContent = d.regions.length ? "" : t("暂无可用地区报告。","No regional reports available.");
    }
    async function load() {
      const version = epoch, request = ++sequence;
      const live = () => active(version) && state.enterprise.overview && request === sequence;
      if (!live()) return;
      removeData();
      failed = false;
      part("overview").hidden = false;
      part("refresh").disabled = true;
      part("feedback").textContent = t("正在读取汇总…","Loading totals…");
      try {
        const data = await json("/api/v1/enterprise/overview");
        if (!live()) return;
        if (!data.tenant_id || !["headquarters","region","site"].includes(data.level) ||
            !Array.isArray(data.regions) || data.regions.some(r=>!r?.region_id)) throw new Error();
        // Keep no site payload whatsoever in a headquarters view.
        if (data.level==="headquarters") for (const region of data.regions) delete region.sites;
        snapshot = data;
        render();
      } catch {
        if (!live()) return;
        removeData();
        failed = true;
        render();
      } finally {
        if (live()) part("refresh").disabled = false;
      }
    }
    onTask(part("refresh"),"click",load);
    window.addEventListener("sahara:language",render);
    return {load,reset};
  })();
  const duty = (() => {
    const t = consoleText, part = id => $("duty-" + id);
    const path = "/api/v1/enterprise/duty", size = 20;
    const tasks = () => ({triage:t("初筛","Triage"),verify:t("核验","Verify"),handoff:t("交接","Handover")});
    const owner = item => item.owner || t("未分配","Unassigned");
    let page, offset = 0, pending, busy = false, notice;
    function clearPage() {
      page = pending = null;
      part("form").reset();
      part("form").hidden = true;
      for (const id of ["rows","case","assignee","page","message"]) part(id).replaceChildren();
    }
    function controls() {
      part("refresh").disabled = busy;
      part("prev").disabled = busy || offset === 0;
      part("next").disabled = busy || !page || offset + size >= page.total;
      for (const el of part("form").elements) el.disabled = busy;
    }
    function reset() {
      clearPage();
      offset = 0;
      notice = null;
      busy = false;
      controls();
      $("enterprise-duty").hidden = true;
    }
    function draw() {
      part("message").textContent = notice ? t(...notice) : "";
      if (!page) return;
      const {items,total,analysts} = page;
      part("page").textContent = items.length ? (offset+1)+"–"+(offset+items.length)+" / "+total : "0 / "+total;
      part("rows").replaceChildren(...items.map(item => {
        const row = node("tr"), due = item.due_at ? new Date(item.due_at * 1000) : null;
        const overdue = due && due <= new Date() ? t("已逾期 · ","Overdue · ") : "";
        row.append(...[item.case_id,t("未结","Open"),owner(item),String(item.version),tasks()[item.task] || "—",
          due ? overdue + due.toISOString().replace(".000Z","Z") : "—"].map(x=>node("td",x)));
        return row;
      }));
      for (const [id,values] of [["case",items.map(x=>x.case_id)],["assignee",analysts]]) {
        const select = part(id), selected = select.value;
        select.replaceChildren(new Option(t("请选择","Choose"),""),...values.map(x=>new Option(x,x)));
        select.value = selected;
      }
      part("form").hidden = !items.length || !analysts.length;
      if (!items.length) part("message").textContent = t("本页暂无未结案件。","No open cases on this page.");
      else if (!analysts.length) part("message").textContent = t("本站暂无获授权的接收人。","No eligible analyst at this site.");
    }
    function denied() {
      clear();
      feedback(t("当前授权无效，请重新登录。","Grant unavailable. Sign in again."));
    }
    async function load(start = 0, result = null) {
      const version = epoch;
      if (!active(version) || !state.enterprise.duty || busy) return;
      busy = true;
      clearPage();
      offset = start;
      notice = ["正在读取值班队列…","Loading duty queue…"];
      draw();
      controls();
      try {
        const data = await json(path + "?offset=" + start);
        if (!active(version)) return;
        if (!Array.isArray(data.items) || data.items.length > size || !Number.isSafeInteger(data.total) ||
            !Array.isArray(data.analysts) || data.items.some(x=>!x.case_id || x.status !== "open" ||
              !Number.isSafeInteger(x.version) || x.version < 0 || (x.task && !Object.hasOwn(tasks(),x.task)))) throw new Error();
        page = data;
        notice = result;
        draw();
      } catch (error) {
        if (!active(version)) return;
        if (error.status === 403) return denied();
        clearPage();
        notice = result ? [result[0]+" 队列读取失败，请刷新。",result[1]+" Queue unavailable. Refresh to check."]
          : ["值班队列读取失败，请刷新。","Duty queue unavailable. Try refreshing."];
        draw();
      } finally {
        if (active(version)) { busy=false; controls(); }
      }
    }
    onTask(part("form"),"submit",async event => {
      event.preventDefault();
      const version = epoch;
      if (!active(version) || !state.enterprise.duty || busy || !page) return;
      const item = page.items.find(x=>x.case_id === part("case").value);
      const assignee = part("assignee").value, task = part("task").value, due = new Date(part("until").value);
      if (!item || !page.analysts.includes(assignee) || !Object.hasOwn(tasks(),task)) return;
      if (!Number.isFinite(+due) || +due <= Date.now() || +due > Date.now()+365*86400000) {
        notice = ["请选择未来 365 天内的时间。","Choose a time within the next 365 days."];
        return draw();
      }
      if (!confirm([t("确认交接此案件？","Confirm case handover?"),item.case_id+" · v"+item.version,
        owner(item)+" → "+assignee,tasks()[task]+" · "+due.toISOString()].join("\n"))) return;
      const input = {case_id:item.case_id,expected_version:item.version,assignee,task,due_at:Math.floor(+due/1000)};
      // If a response is lost, an unchanged retry must refer to the original operation.
      const fingerprint = JSON.stringify(input);
      if (pending?.fingerprint !== fingerprint) pending = {fingerprint,id:crypto.randomUUID()};
      busy = true;
      controls();
      notice = ["正在提交交接…","Submitting handover…"];
      draw();
      let result;
      try {
        await api(path,{method:"POST",body:JSON.stringify({...input,operation_id:pending.id})});
        result = ["已记录交接。","Handover recorded."];
      } catch (error) {
        if (!active(version)) return;
        if (error.status === 403) return denied();
        if (error.status === 409) result = ["案件版本已变化，请重新核对。","Case version changed. Check the queue again."];
        else notice = error.status === 422 ? ["请核对接收人及截止时间。","Check the assignee and deadline."]
          : ["结果未确认。请刷新核对或用相同内容重试。","Outcome unknown. Refresh to check or retry without changes."];
      } finally {
        if (active(version)) { busy=false; controls(); }
      }
      if (!active(version)) return;
      if (result) await load(offset,result);
      else draw();
    });
    onTask(part("refresh"),"click",()=>load(offset));
    onTask(part("prev"),"click",()=>load(Math.max(0,offset-size)));
    onTask(part("next"),"click",()=>load(offset+size));
    window.addEventListener("sahara:language",draw);
    return {reset,open() { $("enterprise-duty").hidden = false; return load(); }};
  })();
  // Keep the file in memory only, bound to the current authenticated view.
  const release = (() => {
    const part = id => $("placement-" + id);
    const message = text => { part("message").textContent = text; };
    const t = consoleText;
    const actions = ["preview", "review", "trial", "promote", "rollback"];
    let role = "", current = null, receipt = null, busy = false, serial = 0;
    function reset() {
      serial++;
      current = receipt = null;
      busy = false;
      for (const id of ["file","id","digest"]) part(id).value = "";
      message("");
      drawRelease();
    }
    function enter(grant) {
      role = grant?.placement_review && state.operator?.role === "approver" ? "review"
        : grant?.placement_publish && state.operator?.role === "publisher" ? "publish" : "";
      reset();
    }
    function valid() {
      const id = part("id").value.trim(), digest = part("digest").value.trim();
      const approved = /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/.test(id) && /^[0-9a-f]{64}$/.test(digest);
      const preview = current?.data, ready = !!preview?.canary && !!preview.plan_sha256 && !preview.blockers.length;
      const match = approved && (!current || ready && digest === preview.plan_sha256);
      const terminal = receipt && ["rollback","promote"].includes(receipt.stage);
      const pending = !terminal && (!current || receipt?.stage === "trial");
      return {preview:!!part("file").files.length, review:role==="review" && ready && !receipt,
        trial:role==="publish" && ready && match && !receipt,
        promote:role==="publish" && match && pending, rollback:role==="publish" && match && pending};
    }
    function controls() {
      const allowed = valid();
      for (const name of actions) part(name).disabled = busy || !role || !allowed[name];
      for (const id of ["file","id","digest","clear"]) part(id).disabled = busy;
    }
    function label(action) {
      return {add:t("新增","Add"), move:t("迁移","Move"), keep:t("保留","Keep"), withdraw:t("撤下","Withdraw"),
        review:t("已批准","Approved"), trial:t("试用已提交","Trial submitted"),
        promote:t("已推广","Promoted"), rollback:t("已回滚","Rolled back")}[action] || action;
    }
    function drawRelease() {
      part("panel").hidden = !role;
      part("review").hidden = role !== "review";
      part("publisher").hidden = role !== "publish";
      part("details").hidden = !current;
      for (const id of ["scope","fingerprint","changes","receipt"]) part(id).replaceChildren();
      if (current) {
        const p = current.data, b = p.scope;
        part("scope").textContent = [b.tenant_id,b.region_id,b.site_id].join(" / ") + " · " +
          t("目录修订 ","Directory revision ") + p.directory_revision + " · " + t("基准修订 ","Base revision ") + p.plan_revision +
          " · " + t("试用节点 ","Trial node ") + (p.canary || "—");
        part("fingerprint").textContent = p.plan_sha256 ? t("计划摘要 ","Plan digest ") + p.plan_sha256 :
          [...p.blockers,...p.zones.flatMap(z => z.gaps.map(g => z.zone_id + " · " + g))].join(" · ");
        part("changes").replaceChildren(...p.changes.map(v=>{
          const row = node("tr");
          row.append(...[v.zone_id,v.service,label(v.action),v.from_instance_id || "—",v.to_instance_id || "—"].map(x=>node("td",x)));
          return row;
        }));
      }
      if (receipt) {
        const r = receipt;
        part("receipt").append(node("h3",label(r.stage) + " · " + t("修订 ","Revision ") + r.revision),
          node("p",t("试用节点 ","Trial node ") + r.canary + " · " + t("审批人 ","Reviewer ") + r.reviewer +
            " · " + t("审批截至 ","Approval expires ") + new Date(r.expires_at*1000).toISOString()),
          node("p",t("审批回执编号 ","Approval receipt ID ") + r.review_id,"mono"),
          node("p",t("计划摘要 ","Plan digest ") + r.plan_sha256,"mono"));
      }
      controls();
    }
    async function send(action) {
      const version = epoch, attempt = serial;
      const live = () => active(version) && attempt === serial && !!role;
      if (!live() || busy || !valid()[action]) return;
      const id = part("id").value.trim();
      const digest = role === "review" ? current?.data.plan_sha256 : part("digest").value.trim();
      const confirmText = {review:t("批准这份计划并签发限时回执？","Approve this plan and issue a time-limited receipt?"),
        trial:t("试用将更新所示节点的服务，确认继续？","Update the displayed trial node's services?"),
        promote:t("推广将更新所有获批节点，确认继续？","Apply the approved changes to all affected nodes?"),
        rollback:t("回滚将撤销本次试用并创建新修订，确认继续？","Reverse this trial in a new revision?")};
      if (action !== "preview" && !confirm([confirmText[action],current?.data.canary || receipt?.canary,id,digest].filter(Boolean).join("\n"))) return;
      busy = true;
      controls();
      message("");
      try {
        let raw = current?.raw;
        if (action === "preview") {
          current = receipt = null;
          drawRelease();
          const file = part("file").files[0];
          if (!file || !file.size || file.size > 65536) throw new Error(t("请选择 64 KiB 以内的请求文件。","Select a request file up to 64 KiB."));
          try { raw = new TextDecoder("utf-8",{fatal:true}).decode(await file.arrayBuffer()); }
          catch { throw new Error(t("无法读取 UTF-8 文件。","Cannot read this as UTF-8.")); }
          if (!live()) return;
          // Parse only to check that there is exactly one JSON object. Preserve
          // its original text so the server can detect duplicate members.
          const parsed = JSON.parse(raw);
          if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) throw new SyntaxError();
        }
        const fields = action === "preview" ? {action} : {action,confirm:true,plan_sha256:digest};
        if (action !== "preview" && action !== "review") fields.review_id = id;
        let body = JSON.stringify(fields);
        if (!["promote","rollback"].includes(action)) body = body.slice(0,-1) + ',"request":' + raw + "}";
        if (new TextEncoder().encode(body).length>65536) throw new Error(t("请求总长超过 64 KiB。","Request exceeds 64 KiB."));
        const data = await json("/api/v1/enterprise/releases" + (role === "review" ? "/review" : ""), {method:"POST",body});
        if (!live()) return;
        if (action === "preview") {
          current = {data,raw};
          if (!data.canary || !data.plan_sha256 || data.blockers.length) message(t("当前计划不可试用，请检查范围、容量和变更。","Cannot start a trial. Check scope, capacity and changes."));
        } else {
          receipt = data;
          if (action === "review") message(t("请将审批编号、计划摘要及同一请求文件交给独立发布人。","Give the receipt ID, digest and original request to an independent publisher."));
        }
        drawRelease();
      } catch (error) {
        if (!live()) return;
        if (error.status===403) { clear(); feedback(t("当前授权无效，请重新登录。","Grant unavailable. Sign in again.")); return; }
        message(error.status===409 ? t("请核对审批、目录版本和试用自检回执。未确认变更。","Check the approval, inventory version and trial checks. No change confirmed.")
          : error.status===422 || action==="preview" && error instanceof SyntaxError ? t("请求无效，请检查 JSON 字段及重复键。","Invalid request. Check JSON fields and duplicate keys.")
          : action!=="preview" && !error.status ? t("结果尚未确认。请先核对站点审计和回执，再决定是否重试。","Outcome unknown. Check the site audit and receipt before retrying.") : error.message);
      } finally {
        if (live()) { busy=false; controls(); }
      }
    }
    for (const action of actions) onTask(part(action),"click",()=>send(action));
    part("clear").addEventListener("click",reset);
    part("file").addEventListener("change",()=>{ serial++; busy=false; current=receipt=null; message(""); drawRelease(); });
    for (const id of ["id","digest"]) part(id).addEventListener("input",()=>{ receipt=null; message(""); drawRelease(); });
    window.addEventListener("sahara:language",drawRelease);
    return {enter};
  })();
  function clear() {
    ++epoch;
    overview.reset();
    duty.reset();
    release.enter(null);
    latest = null;
    form.reset();
    form.hidden = $("enterprise-summary").hidden = $("enterprise-export").hidden = true;
    $("enterprise-scope").replaceChildren();
    $("enterprise-counts").replaceChildren();
    feedback("");
    if (directory.parentElement !== origin) {
      siteDirectory.enable(false);
      origin.insertBefore(directory, anchor);
      for (const id of ["directory-preview", "directory-apply", "directory-approval"]) $(id).hidden = false;
    }
  }
  function draw() {
    if (!latest) return;
    const b = latest.binding, t = consoleText;
    $("enterprise-scope").textContent = [b.tenant_id, b.region_id, b.site_id].join(" / ") +
      " · " + t("数据驻留 ", "Residency ") + b.owner_region + " · v" + latest.revision;
    $("enterprise-counts").replaceChildren(...[
      [t("在册节点", "Registered nodes"), latest.registered_nodes],
      [t("未分配", "Unassigned"), latest.unassigned_nodes],
      [t("已撤销", "Revoked"), latest.revoked_nodes],
      [t("计划服务实例", "Planned service instances"), latest.desired_instances]
    ].map(([title,count]) => {
      const item = node("div");
      item.append(node("small", title), node("strong", String(count), "metric-value"));
      return item;
    }));
  }
  function active(version) {
    return version === epoch && state.tab === "enterprise" && !!state.token && !!state.enterprise;
  }
  function problem(version, error) {
    if (!active(version)) return;
    if (error.status === 403) clear();
    feedback(error.status === 409 ? consoleText("不能缩短已有保全期限。", "A hold may only be extended.")
      : error.status === 422 ? consoleText("请核对对象编号和保全期限。", "Check the object ID and the deadline.")
      : error.message);
  }
  async function open() {
    clear();
    const grant = state.enterprise, version = epoch;
    if (!grant) return;
    release.enter(grant);
    if (grant.overview) void overview.load();
    if (grant.duty) void duty.open();
    if (grant.inventory) {
      $("enterprise-panel").append(directory);
      siteDirectory.enable(true);
      for (const id of ["directory-preview", "directory-apply", "directory-approval"]) $(id).hidden = !grant.assign;
    }
    form.hidden = !grant.hold;
    $("enterprise-summary").hidden = !grant.read && !grant.export;
    $("enterprise-export").hidden = !grant.export;
    if (!grant.read) {
      if (!grant.inventory && !grant.hold && !grant.export && !grant.placement_review && !grant.placement_publish && !grant.overview && !grant.duty)
        feedback(Object.keys(grant).length ? consoleText("请选择已授权的页面。", "Open an authorized page.")
          : consoleText("暂无可用授权，请联系站点管理员。", "No active grant. Contact the site administrator."));
      return;
    }
    try {
      const totals = await json(endpoint);
      if (active(version)) { latest = totals; draw(); }
    } catch (error) { problem(version, error); }
  }
  onTask($("enterprise-export"), "click", async () => {
    const version = epoch;
    if (!active(version) || !state.enterprise.export) return;
    feedback(consoleText("正在生成摘要…", "Preparing the summary…"));
    try {
      const job = await json(endpoint + "/exports", {method:"POST"});
      for (let i = 0; i < 16; i++) {
        if (!active(version)) return;
        const res = await api(endpoint + "/exports/" + encodeURIComponent(job.id));
        if (res.status === 202) { await new Promise(resolve => setTimeout(resolve, 1000)); continue; }
        const data = await res.blob();
        if (!active(version)) return;
        const a = node("a");
        a.download = "site-summary.json";
        a.href = URL.createObjectURL(data);
        a.click();
        setTimeout(() => URL.revokeObjectURL(a.href), 1000);
        feedback(consoleText("摘要已生成。", "Summary ready."));
        return;
      }
      feedback(consoleText("生成超时，请重试。", "Export timed out. Try again."));
    } catch (error) { problem(version, error); }
  });
  onTask(form, "submit", async event => {
    event.preventDefault();
    const version = epoch;
    if (!active(version) || !state.enterprise.hold) return;
    const end = new Date($("enterprise-until").value);
    const payload = {resource:$("enterprise-resource").value, object_id:$("enterprise-object").value.trim(), expires_at:Math.floor(end.getTime()/1000)};
    if (!Number.isFinite(payload.expires_at) || end <= new Date() || end.getTime() - Date.now() > 365 * 86400000)
      return feedback(consoleText("请选择未来 365 天内的时间。", "Choose a time within the next 365 days."));
    if (!confirm(consoleText("确认保全至 ", "Confirm hold until ") + end.toISOString() + "\n" + payload.object_id)) return;
    try {
      await api("/api/v1/enterprise/evidence-holds", {method:"PUT",body:JSON.stringify(payload)});
      if (active(version)) {
        form.reset();
        feedback(consoleText("保全截止时间已记录 ", "Hold recorded through ") + end.toISOString());
      }
    } catch (error) { problem(version,error); }
  });
  $("logout").addEventListener("click", clear);
  window.addEventListener("pagehide", clear);
  window.addEventListener("sahara:language", draw);
  return { open, clear };
})();
