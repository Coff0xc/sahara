"use strict";

Object.assign(labels, {
  scenario_workflow_published: "登记工作流版本", scenario_desired_assigned: "设置场景期望版本",
  scenario_assignment_revoked: "撤销场景分配", scenario_cleanup_requested: "请求清理场景",
  scenario_cleanup_confirmed: "节点自报已移除"
});
const releasePath = "/api/v1/scenario-workflow-releases";
// Runtime observations and registered node reports have separate authorities.
// Never infer application readiness from a collector heartbeat or assignment.
const simulation={request:0};
const simText=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
function simLabel(key) {
  const names={
    disabled:["未接入","Not configured"],unknown:["未知","Unknown"],idle:["空闲","Idle"],offline:["失联","Offline"],
    degraded:["需检查","Needs attention"],running:["运行中","Running"],ready:["已就绪","Ready"],starting:["启动中","Starting"],
    stopped:["已停止","Stopped"],waiting_capacity:["等待容量","Waiting for capacity"],failed:["失败","Failed"],
    expired:["租约到期","Lease expired"],lease_expired:["租约到期","Lease expired"],unobserved:["未知","Unknown"],
    "controller-absent":["未检测到当前控制器锁","Controller locks missing"],
    "controller-changed":["上一代控制器的记录","Previous controller epoch"],
    "plan-changed":["等待新计划下的首次观测","Waiting for the new plan"],
    "future-observation":["观测时间超前，请核对时钟","Future observation, check clocks"],
    "stale-observation":["观测已超时，检查控制器与实例","Observation expired, check controller and instance"],
    "no-observation":["尚无实例上报","No instance report yet"],
    "selection-mismatch":["与调度选择不符","Slot selection mismatch"],
    "identity-mismatch":["实例标识不一致","Instance identity mismatch"],
    "authorization-expired":["需重新核对计划租约","Review the plan lease"],
    "slot-budget":["运行名额不足，请核对优先级","Check slot limit and priority"],
    "actual-verified":["本地业务状态已核验","Local state verified"],
    "plan-pin-invalid":["检查资源目录和程序版本","Check catalog and executable versions"],
    "start-unverified":["启动核验未通过","Startup verification failed"],
    "health-unverified":["健康检查未通过","Health check failed"],
    "world-proof-rollback":["历史状态回退或分叉，请核对修订记录","State regressed or diverged, review revisions"],
    "controller-exit":["控制器已退出","Controller exited"],"health-stop":["健康检查停止实例","Health stop"],
    "desired-stopped":["计划要求停止","Stopped by plan"],"desired-change":["调度变化","Selection changed"],
    "generation-replaced":["计划已替换","Plan replaced"],"start-authorized":["已获准启动","Start authorized"]
  };
  return Object.hasOwn(names,key)?simText(...names[key]):key;
}

function resetSimulation() {
  clearTimeout(simulation.timeout);
  Object.assign(simulation,{request:simulation.request+1,data:null,before:0,nodes:null,nodeAt:-Infinity,nodeLoading:false});
  $("simulation-view").hidden=true;
  $("simulation-history").open=$("simulation-nodes").open=false;
  for (const id of ["picker","detail","events","metrics","node-detail","node-label","state","note","history-label"]) $("simulation-"+id).replaceChildren();
}

function simRow(...values) {
  const row=node("div",undefined,"sim-row");
  for (const value of values) row.append(node("span",value));
  return row;
}

function renderSimulationNodes() {
  const t=simText, root=$("simulation-node-detail"),summary=$("simulation-node-label");
  const assignments=scenarioUI.assignments?.filter(a=>a.state==="active" && !a.registration_revoked);
  const nodes=simulation.nodes;
  root.replaceChildren();
  summary.textContent=t("节点同步与积压","Node sync and backlog");
  if (!nodes || !assignments) {
    root.append(node("small",t("节点或分配数据暂不可用。","Node or assignment data unavailable.")));
    return;
  }
  const versions=new Map(nodes.map(n=>[n.id,n.version]));
  const sync=assignments.filter(a=>versions.get(a.node_id)===a.registration_version && scenarioReportState(a)==="matched").length;
  const now=simulation.nodeTime+performance.now()-simulation.nodeAt;
  const rows=[];
  let pending=0, known=0, online=0, offline=0;
  const byNode=new Map();
  for(const a of assignments) {
    if(!byNode.has(a.node_id)) byNode.set(a.node_id,[]);
    byNode.get(a.node_id).push(a);
  }
  for(const item of nodes) {
    const lanes=["http","ssh"].map(protocol=>{
      const sample=item.sensors?.find(x=>x.id===item.id+"-"+protocol);
      const age=now-sample?.last_seen*1000;
      const state=!Number.isFinite(age)||age < -1000 || !(sample.last_seen>0)?"unknown":
        age>=90000 || sample.online===false?"offline":sample.online===true?"running":"unknown";
      const valid=state==="running" && Number.isSafeInteger(sample.pending) && sample.pending>=0;
      if(valid){ pending+=sample.pending; known++; }
      return {state,label:protocol.toUpperCase()+" · "+simLabel(state)+" · "+(valid?sample.pending:"—")+
        (sample?.last_seen>0?" · "+fmtTime(sample.last_seen):"")};
    });
    const state=lanes.every(l=>l.state==="running")?"running":lanes.some(l=>l.state==="offline")?"offline":"unknown";
    if(state==="running") online++;
    if(state==="offline") offline++;
    const entry=node("div",undefined,"sim-entry");
    entry.append(simRow(item.label+" · "+item.id+" · "+simLabel(state),...lanes.map(l=>l.label)));
    for(const a of byNode.get(item.id)||[]) {
      const status=item.version===a.registration_version?scenarioReportState(a):"unknown";
      const labels={matched:t("已匹配","Matched"),mismatched:t("不匹配","Mismatch"),waiting:t("等待上报","Awaiting report")};
      entry.append(node("small",a.scenario_id+" · "+t("期望 / 上报 ","Desired / reported ")+
        "#"+a.desired_revision+" / "+(a.reported_revision?"#"+a.reported_revision:"—")+" · "+(labels[status]||simLabel("unknown"))+
        (a.reported_at>0?" · "+fmtTime(a.reported_at):"")));
    }
    rows.push(entry);
  }
  summary.textContent+=" · "+t("在线 ","Online ")+online+"/"+nodes.length+" · "+t("失联 ","Offline ")+offline+
    " · "+t("匹配 ","Matched ")+sync+"/"+assignments.length+" · "+t("已知积压 ","Known pending ")+(known?pending:"—");
  root.append(node("small",t("节点按 HTTP 和 SSH 两路 90 秒内心跳判断。只累计新鲜队列，版本匹配来自最近自报。","Both HTTP and SSH need a heartbeat within 90s. Only fresh queues count. Versions are self-reported.")),
    node("small",t("队列覆盖 ","Queue coverage ")+known+"/"+(nodes.length*2)),...rows);
}

function renderSimulationDetail() {
  const t=simText, root=$("simulation-detail"),data=simulation.data;
  const row=data?.instances.find(x=>x.id===$("simulation-picker").value);
  root.replaceChildren();
  if (!row) return;
  const last=row.last;
  const revision=Number.isSafeInteger(row.watermark)?"#"+row.watermark:"—";
  const sync=!last?t("无记录","No sample"):last.generation!==data.generation || last.epoch!==data.epoch?
    t("代次未同步","Generation mismatch"):t("代次一致","Generation aligned");
  root.append(node("strong",simLabel(row.effective)+" · "+simLabel(row.reason)),
    simRow(row.resource+" / "+row.world,t("期望 ","Desired ")+simLabel(row.desired)+" · "+t("优先级 ","Priority ")+row.priority,
      t("最近核验修订 ","Last verified revision ")+revision),
    simRow(sync+(last?" · G"+last.generation+" / E"+last.epoch:""),
      last?t("上次状态 ","Last phase ")+simLabel(last.phase)+" · #"+last.sequence:"—",
      last?fmtTime(last.at_ms/1000):"—"));
}

function renderSimulation(data) {
  const t=simText;
  simulation.data=data;
  $("simulation-view").hidden=false;
  $("simulation-title").textContent=t("本机仿真引擎","Local simulation engine");
  const badge=$("simulation-state"),note=$("simulation-note");
  badge.className="badge"+(data.state==="running"?" good":["disabled","idle"].includes(data.state)?"":" warn");
  badge.textContent=simLabel(data.state);
  $("simulation-current").hidden=!data.instances;
  renderSimulationNodes();
  if (!data.instances) {
    note.textContent=data.state==="disabled"?t("在控制中心设置 TRAP_WORLD_RUNTIME_ROOT 指向本机运行目录后，可只读查看实例和变更记录。","Set TRAP_WORLD_RUNTIME_ROOT on the hub to inspect a local runtime directory in read-only mode."):
      t("未获得有效的运行时快照，请检查目录、权限与控制器状态。","No current snapshot. Check the directory, permissions and controller.");
    return;
  }
  const ready=data.instances.filter(x=>x.effective==="ready").length;
  const waiting=data.instances.filter(x=>x.effective==="waiting_capacity").length;
  const current=data.instances.filter(x=>x.last && x.last.generation===data.generation && x.last.epoch===data.epoch).length;
  note.textContent=(data.generation?"G"+data.generation+" · "+t("租约至 ","Lease until ")+fmtTime(data.expires_ms/1000):t("尚无计划","No plan"))+
    " · E"+data.epoch+" · "+(data.controller_held?t("控制器持锁","Controller locked"):t("控制器未持锁","Controller not held"))+
    " · "+t("采样 ","Sampled ")+fmtTime(data.as_of_ms/1000)+" · "+t("有效期 ","Freshness ")+data.freshness_ms/1000+" s";
  const metrics=$("simulation-metrics");
  metrics.replaceChildren();
  for(const [name,value] of [[t("就绪 / 容量","Ready / slots"),ready+" / "+data.capacity],[t("等待名额","Waiting"),waiting],
    [t("代次一致 / 实例","Aligned / instances"),current+" / "+data.instances.length],[t("状态变化","Transitions"),data.total]]) {
    const metric=node("div");
    metric.append(node("small",name),node("strong",value));
    metrics.append(metric);
  }
  const picker=$("simulation-picker");
  picker.parentElement.hidden=!data.instances.length;
  $("simulation-picker-label").textContent=t("实例诊断","Instance diagnostics");
  const options=data.instances.map(x=>[x.id,x.id+" · "+simLabel(x.effective)]);
  if(JSON.stringify(options)!==JSON.stringify([...picker.options].map(x=>[x.value,x.text]))) {
    const previous=picker.value;
    picker.replaceChildren(...options.map(([id,text])=>new Option(text,id)));
    if(options.some(([id])=>id===previous)) picker.value=previous;
  }
  renderSimulationDetail();
  $("simulation-history-label").textContent=t("状态变化记录","Transition history")+" · "+data.total;
  $("simulation-history").hidden=!data.total;
  $("simulation-events").replaceChildren(...data.transitions.map(o=>simRow(
    "#"+o.sequence+" · "+o.id+" · G"+o.generation+" / E"+o.epoch,
    simLabel(o.phase)+" · "+simLabel(o.reason)+(o.revision!=null?" · r"+o.revision:""),fmtTime(o.at_ms/1000))));
  $("simulation-older").textContent=t("更早记录","Older");
  $("simulation-older").disabled=!data.older_before;
  $("simulation-latest").textContent=t("返回最新","Latest");
  $("simulation-latest").disabled=!simulation.before;
}

async function loadSimulation(before=simulation.before) {
  const generation=scenarioUI.generation,request=++simulation.request,start=performance.now();
  const current=()=>scenarioCurrent(generation) && simulation.request===request;
  simulation.before=before;
  try {
    const data=await json("/api/v1/simulation-status"+(before?"?before="+before:""));
    if (!current()) return;
    clearTimeout(simulation.timeout);
    if (data.state!=="disabled") {
      if (!Array.isArray(data.instances)||!Array.isArray(data.transitions)||!(data.freshness_ms>0)) throw new Error();
      const fresh=data.instances.filter(x=>["ready","starting","waiting_capacity"].includes(x.effective));
      const ttl=Math.min(data.freshness_ms,...fresh.map(x=>x.last.at_ms+data.freshness_ms-data.as_of_ms),
        data.expires_ms>data.as_of_ms?data.expires_ms-data.as_of_ms:Infinity)-(performance.now()-start);
      if (!(ttl>0)) throw new Error();
      simulation.timeout=setTimeout(()=>{
        if (scenarioCurrent(generation) && simulation.data===data) renderSimulation({state:"unknown"});
      },ttl);
    }
    renderSimulation(data);
  } catch {
    if (!current()) return;
    simulation.before=0;
    renderSimulation({state:"unknown"});
  }
}

$("simulation-picker").addEventListener("change",renderSimulationDetail);
$("simulation-older").addEventListener("click",()=>loadSimulation(simulation.data?.older_before||0));
$("simulation-latest").addEventListener("click",()=>loadSimulation(0));

const scenarioUI = {generation: 0, assignments: null, templates: null, preview: null, pending: null, busy: false, catalogRequest: 0, nodeRequest: 0};
const validScenarioID = value => typeof value==="string" && /^[a-z0-9][a-z0-9-]{0,47}$/.test(value);
const validScenarioDigest = value => typeof value==="string" && /^[0-9a-f]{64}$/.test(value);
const knownScenarioState = item => ["active", "revoked", "cleanup_requested", "cleaned"].includes(item.state);
const scenarioCurrent = generation => state.token && state.tab === "scenarios" && generation === scenarioUI.generation;
const scenarioAssignment = (id, target) => scenarioUI.assignments?.find(a => a.scenario_id === id && a.node_id === target);

function scenarioMessage(text = "", error = false) {
  const output = $("scenario-operation");
  output.textContent = text;
  output.className = error ? "notice error workflow-provenance" : "workflow-provenance";
  if (error) output.focus();
}

function cancelScenarioReview() {
  scenarioUI.pending = null;
  $("scenario-assignment-impact").hidden=true;
  $("scenario-assignment-impact").replaceChildren();
  $("scenario-review").hidden = true;
  $("scenario-review-detail").replaceChildren();
  $("scenario-rollback").checked = false;
}

function resetScenarioPreview() {
  cancelScenarioReview();
  scenarioUI.preview = null;
  $("scenario-inventory").value = "";
  resetInventoryReview();
  $("scenario-preview").hidden = true;
  $("scenario-facts").replaceChildren();
  $("scenario-calendar").replaceChildren();
  $("scenario-calendar").hidden=true;
  $("scenario-publish-digest").value = "";
}

function clearScenarioManagement() {
  resetSimulation();
  ++scenarioUI.generation;
  ++scenarioUI.catalogRequest;
  ++scenarioUI.nodeRequest;
  scenarioUI.assignments = null;
  scenarioUI.templates = null;
  scenarioUI.busy = false;
  $("scenario-manager").inert = false;
  resetScenarioPreview();
  clearScenarioComparison();
  scenarioMessage();
  for (const id of ["scenario-template", "scenario-search", "scenario-assignment", "scenario-compare-form"]) $(id).reset();
  for (const id of ["scenario-rows", "scenario-node", "scenario-current", "scenario-releases"]) $(id).replaceChildren();
  for (const id of ["scenario-publish", "scenario-catalog", "scenario-assign", "scenario-comparison"]) $(id).open = false;
  $("scenario-start").value = scenarioBusinessDate();
  scenarioUI.manualStart=false;
  syncScenarioSource();
  impactLanguage();
}

function disableScenarioChanges() {
  resetSimulation();
  if (state.token && state.tab==="scenarios") loadSimulation();
  cancelScenarioReview();
  clearScenarioComparison();
  scenarioUI.assignments = null;
  $("scenario-rows").replaceChildren();
  $("scenario-review-assignment").disabled = true;
  $("scenario-current").textContent = "中心当前状态不可用，暂不能修改分配。";
}

function showScenarioCurrent() {
  const item = scenarioAssignment($("scenario-id").value.trim(), $("scenario-node").value);
  const l=impactLabel;
  $("scenario-current").textContent = !scenarioUI.assignments ? l("请先读取分配状态。","Refresh assignment state first.") :
    !$("scenario-node").value || !validScenarioID($("scenario-id").value.trim()) ? l("请选择节点并填写场景 ID。","Select a node and enter a scenario ID.") :
    item ? l("当前期望修订 ","Desired revision ")+item.desired_revision+l("，分配版本 "," · Assignment version ")+item.version+" · "+impactName(scenarioReportState(item)) :
      l("首次分配使用版本 0。确认时中心会检查版本冲突。","First assignments use version 0. The hub rechecks for conflicts on confirmation.");
}

function updateScenarioManagement(items) {
  if (!Array.isArray(items)) throw new Error("无法核对分配列表。");
  const first = !scenarioUI.assignments;
  if (scenarioUI.comparison && scenarioUI.assignments) {
    const selected=rows=>JSON.stringify(rows.filter(item=>item.scenario_id===scenarioUI.comparison.scenario_id).map(scenarioFootprintKey));
    if (selected(items)!==selected(scenarioUI.assignments)) {
      clearScenarioComparison();
      scenarioMessage(impactLabel("节点分配已变化，请重新对比。","Assignments changed. Compare again."));
    }
  }
  scenarioUI.assignments = items;
  $("scenario-review-assignment").disabled = false;
  const pending = scenarioUI.pending;
  if (pending?.target && !scenarioUI.busy && !scenarioMatches(pending)) {
    cancelScenarioReview();
    scenarioMessage(impactLabel("中心状态已变化，请重新核对分配。","Hub state changed. Review the assignment again."), true);
  }
  showScenarioCurrent();
  loadSimulation();
  if (first) {
    loadScenarioNodes();
    loadScenarioCatalog();
    loadScenarioTemplates();
  } else if (!simulation.nodeLoading && performance.now()-simulation.nodeAt>15000) loadScenarioNodes(true);
}

async function loadScenarioNodes(healthOnly=false) {
  const request = ++scenarioUI.nodeRequest, generation = scenarioUI.generation;
  simulation.nodeLoading=true;
  const select = $("scenario-node");
  const current = () => scenarioCurrent(generation) && request === scenarioUI.nodeRequest;
  try {
    const response = await api("/api/v1/nodes");
    const data = await response.json();
    if (!current()) return;
    const nodes = data.items.filter(item => !item.revoked);
    simulation.nodes=nodes;
    simulation.nodeAt=performance.now();
    simulation.nodeTime=Date.parse(response.headers.get("Date"));
    renderSimulationNodes();
    if (healthOnly) return;
    const previous = select.value;
    select.replaceChildren(new Option(nodes.length ? impactLabel("选择已登记节点","Select a registered node") : impactLabel("暂无可用节点","No available nodes"), ""));
    for (const item of nodes) select.append(new Option(item.label + " · " + item.id, item.id));
    if (nodes.some(item => item.id === previous)) select.value = previous;
    select.disabled = !nodes.length;
    showScenarioCurrent();
  } catch (error) {
    if (!current()) return;
    simulation.nodes=null;
    renderSimulationNodes();
    if (healthOnly) return;
    select.replaceChildren();
    select.disabled = true;
    scenarioMessage(error.message + " 重新展开分配表单可重试。", true);
  } finally {
    if (request===scenarioUI.nodeRequest) simulation.nodeLoading=false;
  }
}

function scenarioManagementCell(item) {
  const cell = node("td");
  if (item.registration_revoked===true) {
    cell.textContent=impactLabel("节点登记失效","Node registration inactive");
    return cell;
  }
  if (!knownScenarioState(item) || !Number.isSafeInteger(item.version) || item.version < 1 || !validScenarioID(item.scenario_id) ||
      !item.node_id || !validScenarioDigest(item.desired_sha256)) {
    cell.textContent = "分配信息不完整";
    return cell;
  }
  const actions = node("div", undefined, "operations-actions");
  actions.append(actionButton("管理", () => fillScenarioAssignment(item.scenario_id, item.desired_revision, item.desired_sha256, item.node_id)));
  if (item.state === "active" || item.state === "revoked") {
    const revoke = item.state === "active";
    actions.append(actionButton(revoke ? "撤销" : "请求清理", () => {
      if (scenarioUI.busy) return;
      const title = revoke ? "撤销中心分配" : "请求节点清理";
      const text = revoke ? "此操作只撤销中心分配，不会删除节点文件。" : "此操作只登记清理请求，等待节点自报告。";
      reviewScenario({id:item.scenario_id, target:item.node_id, revision:item.desired_revision,
        version:item.version, lifecycle:item.state, operation:revoke ? "revoke" : "cleanup",
        body:JSON.stringify({expected_version:item.version}), title, digest:item.desired_sha256, text});
    }));
  }
  cell.append(actions);
  return cell;
}

function fillScenarioAssignment(id, revision, digest, target = "") {
  if (scenarioUI.busy) return;
  cancelScenarioReview();
  $("scenario-assign").open = true;
  $("scenario-id").value = id;
  $("scenario-revision").value = revision;
  $("scenario-digest").value = digest;
  $("scenario-node").value = target;
  $("scenario-standalone").checked = false;
  showScenarioCurrent();
  $("scenario-id").focus();
}

async function loadScenarioCatalog(offset = 0) {
  const root = $("scenario-releases");
  const generation = scenarioUI.generation, request = ++scenarioUI.catalogRequest;
  const current = () => scenarioCurrent(generation) && request === scenarioUI.catalogRequest;
  root.replaceChildren(node("p", "正在读取版本…"));
  const query = new URLSearchParams({offset, limit: 8});
  const filter = $("scenario-filter").value.trim();
  if (filter) query.set("scenario_id", filter);
  try {
    const page = await json(releasePath + "?" + query);
    if (!current()) return;
    root.replaceChildren();
    if (!page.items.length) root.append(node("p", "暂无匹配的已发布版本。"));
    for (const release of page.items) {
      const row = node("article", undefined, "compact-item");
      const body = node("div", undefined, "workflow-provenance");
      body.append(node("strong", release.scenario_id + " · 修订 " + release.revision),
        node("small", "部署包 " + release.bundle_sha256.slice(0, 12) + "… · 工作流 " + release.workflow_sha256.slice(0, 12) + "…"));
      const actions=node("div",undefined,"operations-actions");
      actions.append(actionButton(impactLabel("选择此版本","Use for assignment"), () => fillScenarioAssignment(release.scenario_id, release.revision, release.bundle_sha256)),
        actionButton(impactLabel("设为基准","Set baseline"),()=>chooseComparison(release,"from")),
        actionButton(impactLabel("设为目标","Set target"),()=>chooseComparison(release,"to")));
      row.append(body,actions);
      root.append(row);
    }
    const pager = node("div", undefined, "pagination operations-actions");
    const prev = actionButton("上一页", () => loadScenarioCatalog(page.offset - page.limit));
    const next = actionButton("下一页", () => loadScenarioCatalog(page.offset + page.limit));
    prev.disabled = !page.offset;
    next.disabled = page.offset + page.limit >= page.total;
    pager.append(prev, node("span", "共 " + page.total + " 个已发布版本"), next);
    root.append(pager);
  } catch (error) {
    if (current()) root.replaceChildren(node("p", error.message), actionButton("重试", () => loadScenarioCatalog(offset)));
  }
}

async function loadScenarioTemplates() {
  const generation = scenarioUI.generation;
  try {
    const catalog = await json("/api/v1/scenario-templates");
    if (!scenarioCurrent(generation)) return;
    scenarioUI.templates = catalog.items;
    renderScenarioTemplates();
  } catch (error) {
    if (scenarioCurrent(generation)) $("scenario-template-contract").textContent = "目录读取失败：" + error.message;
  }
}

// Keep the static options as a fallback for older hubs. The catalog is
// authoritative once loaded, including when switching the console language.
function renderScenarioTemplates() {
  if (!scenarioUI.templates?.length) return;
  const source = $("scenario-source");
  const selected = source.value;
  source.replaceChildren(...scenarioUI.templates.map(item =>
    new Option(simText(item.label, item.label_en || item.label), item.name)),
    new Option(simText("粘贴合成规格", "Paste synthetic spec"), "spec"));
  if (Array.from(source.options).some(option => option.value === selected)) source.value = selected;
  syncScenarioSource();
}
window.addEventListener("sahara:language", renderScenarioTemplates);

function syncScenarioSource() {
  const custom = $("scenario-source").value === "spec";
  const item = scenarioUI.templates?.find(entry => entry.name === $("scenario-source").value);
  const tasks = item?.roles.map((role, i) =>
    role.protocol.toUpperCase() + " " + simText(role.task, item.tasks_en?.[i] || role.task));
  $("scenario-template-contract").textContent = item ? [
    simText("模板", "Template") + " v" + item.version, item.object_kind, tasks.join(" → "),
    simText("仅限合成数据，只读预览", "Synthetic data, read-only preview")
  ].join(" · ") : "";
  $("scenario-device-help").hidden = $("scenario-source").value !== "device-handoff";
  $("scenario-generator").hidden = $("scenario-template-help").hidden = custom;
  for (const field of $("scenario-generator").querySelectorAll("input,select")) field.disabled = custom;
  $("scenario-custom").hidden = $("scenario-spec").disabled = !custom;
  let graph=$("scenario-graph");
  if(!graph){
    graph=node("details");graph.id="scenario-graph";
    $("scenario-generator").after(graph);
  }
  graph.hidden=!item||item.name==="device-handoff";
  if(graph.hidden){graph.dataset.source="";graph.replaceChildren();return;}
  if(graph.dataset.source===item.name)return;
  graph.dataset.source=item.name;
  const field=node("textarea");field.id="scenario-steps";field.rows=9;field.maxLength=8192;field.spellcheck=false;
  field.value=JSON.stringify({purchase:item.purchase,steps:item.steps||[]},null,2);
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  field.setAttribute("aria-label",t("依赖与修订","Dependencies & revisions"));
  graph.replaceChildren(node("summary",t("只读流程与修订条件","Read-only steps and revision windows")),
    node("p",t("按上游顺序声明 id、role、operation。after 引用前置步骤，when 限定业务状态，from_revision 和 through_revision 限定可见修订。步骤只解释可见性，不授予业务权限。","Declare id, role and operation in dependency order. Use after for prerequisites, when for states and from_revision / through_revision for visibility. These steps grant no permissions."),"capability-note"),
    node("p",t("except_revisions 例外修订数组可排除特定版本。采购还可用 allowed_outcomes 限定 ready、on_hold、withdrawn 或 closed。","Use except_revisions to exclude individual versions. Purchase steps can restrict allowed_outcomes to ready, on_hold, withdrawn or closed."),"capability-note"),field);
}

// Derive the default from the business calendar, independent of the
// browser zone. Preserve an explicitly chosen date for repeat previews.
function scenarioBusinessDate(now=new Date()) {
  const parts=new Intl.DateTimeFormat("en-CA",{timeZone:$("scenario-zone").value,year:"numeric",month:"2-digit",day:"2-digit"}).formatToParts(now);
  const date=["year","month","day"].map(k=>parts.find(p=>p.type===k).value).join("-");
  const cursor=new Date(date+"T00:00:00Z");
  const workdays=new Set([...$("scenario-workdays").querySelectorAll("input:checked")].map(x=>x.value));
  for(let n=0;n<7;n++) {
    if(workdays.has(["sun","mon","tue","wed","thu","fri","sat"][cursor.getUTCDay()])) return cursor.toISOString().slice(0,10);
    cursor.setUTCDate(cursor.getUTCDate()+1);
  }
  return date;
}

function renderScenarioCalendar(days, input) {
  if (!Array.isArray(days) || days.length!==input.schedule_days || !days.length || days.length>14)
    throw new Error("未取得完整业务日历，请重新校验。");
  const labels = {shift_scheduled:"构建排班",catalog_shift_scheduled:"目录排班",build_succeeded:"构建完成",
    ingest_succeeded:"入库完成",approved:"已批准",withdrawn:"已撤回",reapproved:"再次批准",
    transfer_planned:simText("调拨排期","Transfer planned"),transfer_counted:simText("收货点数","Intake counted"),
    returns_planned:simText("退货排期","Returns planned"),returns_counted:simText("退货点数","Returns counted"),
    billing_planned:simText("账单排期","Billing planned"),invoice_matched:simText("收货对账完成","Intake matched"),
    sampling_planned:simText("抽检排期","Sampling planned"),sample_checked:simText("抽检完成","Sample checked"),
    evaluation_planned:simText("评测排期","Evaluation planned"),evaluation_scored:simText("评测计分","Evaluation scored"),
    capacity_planned:simText("容量核对排期","Capacity review planned"),capacity_measured:simText("容量统计完成","Capacity measured"),
    inspection_due:"待检修",inspection_ready:"检修报告就绪",inspection_missing:"缺少检修报告",
    handoff_open:"可交接复核",handoff_blocked:"交接暂缓",recheck_due:"等待复检",recheck_blocked:"复检未通过",
    handoff_ready:"复检后可复核",handoff_closed:"复核窗口已关闭",handoff_overdue:"交接逾期",
    expired:"当日到期",pending:"待发布",held:"暂缓",unavailable:"不可用"};
  const measures = {
    units:["发出件数","Dispatched"],received_units:["实收件数","Received"],in_transit:["在途件数","In transit"],
    returned_units:["退回件数","Returned"],opening_units:["源仓退回前库存","Origin opening stock"],on_hand:["源仓现存","Origin on hand"],
    unit_cents:["单价（分）","Unit price (cents)"],expected_cents:["应计金额（分）","Expected (cents)"],invoice_cents:["开账金额（分）","Invoice (cents)"],
    sample_units:["抽检数","Sampled"],passed_units:["合格数","Accepted"],rework_units:["返工数","Rework"],
    test_cases:["评测用例","Test cases"],passed_cases:["通过","Passed"],failed_cases:["失败","Failed"],
    replicas:["实例总数","Replicas"],busy_replicas:["忙碌实例","Busy"],idle_replicas:["空闲实例","Idle"]
  };
  const device=input.template==="device-handoff";
  const local=device && new Intl.DateTimeFormat("zh-CN",{timeZone:input.time_zone,hour:"2-digit",minute:"2-digit",hourCycle:"h23"});
  const region=$("scenario-calendar");
  const daySelect=node("select"), dayLabel=node("label","预览日期","filter-label");
  const eventSelect=node("select"), eventLabel=node("label","业务变更（当地时间）","filter-label");
  daySelect.id="scenario-calendar-date";
  eventSelect.id="scenario-calendar-event";
  const closedLabel=document.documentElement.lang.startsWith("en")?" · Closed":" · 停业日";
  days.forEach((day,i)=>daySelect.append(new Option(day.date+(day.closed?closedLabel:day.points.length?"":" · 休息日"),String(i))));
  dayLabel.append(daySelect);
  eventLabel.append(eventSelect);
  const controls=node("div",undefined,"workflow-badges");
  controls.append(dayLabel,eventLabel);
  const comparison=node("div");
  comparison.id="scenario-projections";
  comparison.setAttribute("aria-live","polite");
  const order=node("p",undefined,"workflow-provenance");
  order.id="scenario-device-order";
  const explanation=node("p",undefined,"capability-note");
  function showPoint(){
    const point=days[Number(daySelect.value)].points[Number(eventSelect.value)];
    comparison.replaceChildren();
    order.hidden=true;
    order.replaceChildren();
    if (!point) {
      explanation.textContent="本日没有安排新变更。上一工作日的状态仍可能可见。";
      return;
    }
    if (device && point.maintenance) {
      const m=point.maintenance;
      order.hidden=false;
      order.textContent="实时检修单 "+m.number+" · 设备 "+m.equipment+" · 当地 "+local.format(new Date(m.shift_start))+
        " 开班，"+local.format(new Date(m.review_deadline))+" 截止。"+
        (m.hold_reason==="inspection_report_missing"?"本单缺少检修报告，两个窗口均不开放。":
          m.preview_until?"本次复核至 "+local.format(new Date(m.preview_until))+"，到点失效。":"");
    }
    for(const key of ["http","ssh","mcp"]) {
      const view=point[key];
      const card=node("article");
      let status=labels[view.status] || "不可用";
      if (device && key==="ssh" && !view.preview_allowed && ["handoff_open","handoff_ready"].includes(view.status))
        status="当时"+status;
      card.append(node("h4",key.toUpperCase()+(key==="ssh"?" 快照":" 实时")),
        node("strong",status),node("small",view.revision?(device?"检修单 "+view.edition:"第 "+view.edition+" 版")+" · 修订 "+view.revision:"暂无修订"),
        node("small",view.snapshot.replace("T"," ").replace("Z"," UTC")));
      if (typeof view.preview_allowed === "boolean") card.append(node("small",view.preview_allowed?(key==="mcp"?"可凭有效引用读取回执":"可只读复核"):"此刻不可复核"));
      const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
      for (const {metric, value} of view.measures || []) {
        if (Object.hasOwn(measures, metric)) card.append(node("small", t(...measures[metric]) + " · " + num(value)));
      }
      if(view.purchase){
        const p=view.purchase;
        const reviews={ready:"可复核",withdrawn:"已撤回",closed:"已关闭",on_hold:"暂缓"};
        card.append(node("small",p.number+" · "+p.warehouse+" · "+t(labels[p.approval]||p.approval,p.approval)),
          node("small",t("预算预留 ","Budget reserved ")+p.reserved_cny+" / "+p.budget_cny+" CNY · "+t("分配 ","Allocated ")+p.allocated_units+" / "+p.units),
          node("small",t("预计回执 ","Expected review ")+t(reviews[p.review]||p.review,p.review)));
      }
      if(view.steps?.length){
        const details=node("details");
        details.append(node("summary",t("可见步骤 ","Visible steps ")+view.steps.filter(s=>s.reason==="visible").length+" / "+view.steps.length));
        const reasons={visible:"可见",outside_revision:"修订超出范围",excluded_revision:"已排除该修订",outcome:"复核结果不符",state:"业务状态不符",preview_denied:"预览条件不符",receipt_denied:"无回执权限"};
        for(const s of view.steps)details.append(node("small",s.id+" · "+t(reasons[s.reason]||s.reason.replace("dependency:","缺少前置 "),s.reason)));
        card.append(details);
      }
      if (view.inventory_access) {
        const access = view.inventory_access;
        card.append(node("small", `清单授权 · 元数据 ${access.read_metadata ? "允许" : "拒绝"} · 复核 ${access.preview_object ? "允许" : "拒绝"} · 回执 ${access.review_receipt ? "允许" : "拒绝"}`),
          node("small", `上游 ${access.upstream_ready ? "就绪" : "缺失"} · 快照 ${access.snapshot_available ? "可用" : "缺失"}`));
      }
      comparison.append(card);
    }
    const t=simText, lag=(Date.parse(point.utc)-Date.parse(point.ssh.snapshot))/1000;
    const same=(a,b)=>a.revision===b.revision && a.edition===b.edition && a.status===b.status;
    if(!same(point.http,point.mcp) || Date.parse(point.http.snapshot)!==Date.parse(point.utc) || Date.parse(point.mcp.snapshot)!==Date.parse(point.utc))
      explanation.textContent=t("实时视图不一致，请核对事件时间与业务修订。","Live views disagree. Check event time and revision.");
    else if(point.ssh.status==="unavailable" || point.ssh.inventory_access?.snapshot_available===false)
      explanation.textContent=t("SSH 快照不可用，无法比较三路修订。","SSH snapshot unavailable. Three-way comparison is incomplete.");
    else if(!(lag>=0 && lag<input.snapshot_minutes*60) || point.ssh.revision>point.http.revision || (!lag && !same(point.http,point.ssh)))
      explanation.textContent=t("快照时间或修订异常，请核对业务日历。","Unexpected snapshot time or revision. Check the business calendar.");
    else explanation.textContent=(same(point.http,point.ssh)?t("此刻三种协议的业务修订一致。","Business revisions agree across all three views. "):
      t("SSH 仍显示上次快照，HTTP 和 MCP 已同步。","SSH still shows the last snapshot. HTTP and MCP agree. "))+
      t("快照滞后 ","Snapshot age ")+lag+t(" 秒，刷新间隔 "," s, refresh interval ")+input.snapshot_minutes+t(" 分钟。"," min.")+
      (device?t("旧快照不会延长复核时限。"," Older snapshots do not extend review windows."):"");
  }
  function showDay(){
    const points=days[Number(daySelect.value)].points;
    eventSelect.replaceChildren(...points.map((p,i)=>new Option(p.local+" · "+(labels[p.kind]||"变更"),String(i))));
    eventLabel.hidden=!points.length;
    if(points.length)eventSelect.value=String(Math.max(0,points.findIndex(p=>p.kind===(device?"recheck_due":"withdrawn"))));
    showPoint();
  }
  daySelect.addEventListener("change",showDay);
  eventSelect.addEventListener("change",showPoint);
  region.replaceChildren(node("h3","业务日历 · "+input.time_zone),
    node("p","按合成计划预演各协议可见的版本。此处不读取节点或证明已部署。","capability-note"),
    controls,order,comparison,explanation,
    node("p","经管理员启用并确认部署后，可在 HTTP 测试节点查看 /status/reviews 和 /api/v2/reviews/status。","capability-note"));
  showDay();
  region.hidden=false;
}

async function scenarioTask(task) {
  if (scenarioUI.busy || !state.token || state.tab !== "scenarios") return;
  const generation = scenarioUI.generation;
  scenarioUI.busy = true;
  $("scenario-manager").inert = true;
  try {
    await task(generation);
  } catch (error) {
    if (scenarioCurrent(generation)) {
      $("scenario-manager").inert = false;
      scenarioMessage(error.message, true);
      const issue=error.message.match(/enterprise\.input\.steps\[(\d+)\]/);
      const field=$("scenario-steps");
      if(issue&&field){
        const steps=JSON.parse(field.value).steps,step=steps[+issue[1]];
        const graph=$("scenario-graph");
        if(step){
          graph.open=true;
          const template=error.scenarioTemplate;
          if(!template)return;
          // Reduce the failing step to the earlier declarations it needs.
          // Keep missing/forward references missing, and prior duplicates.
          const required=new Set([step.id]),subset=[];
          for(let i=+issue[1];i>=0;i--){
            const candidate=steps[i];
            if(required.has(candidate.id)){
              subset.unshift(candidate);
              for(const id of candidate.after||[])required.add(id);
            }
          }
          const minimal=JSON.stringify({template:{...template,steps:subset}},null,2);
          const example=node("details");example.id="scenario-conflict";
          const label=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
          const output=node("small");
          const retry=actionButton(label("复现此冲突","Reproduce conflict"),async()=>{
            retry.disabled=true;
            try{
              await json("/api/v1/scenario-workflow-preview",{method:"POST",body:minimal});
              output.textContent=label("缩减输入未复现冲突，请查看原始声明。","Reduced input did not reproduce the conflict. Check the original declarations.");
            }catch(err){output.textContent=err.message;}
            finally{retry.disabled=false;}
          });
          retry.id="scenario-reproduce";
          example.append(node("summary",label("冲突与必要依赖","Conflict and prerequisites")),node("pre",minimal),retry,output);
          $("scenario-conflict")?.remove();
          graph.append(example);
          field.focus();
          const token=JSON.stringify(step.id),at=field.value.indexOf(token);
          if(at>=0)field.setSelectionRange(at,at+token.length);
        }
      }
    }
  } finally {
    if (scenarioCurrent(generation)) {
      $("scenario-manager").inert = false;
      scenarioUI.busy = false;
      if (scenarioUI.pending) $("scenario-review-title").focus();
    }
  }
}

async function previewScenario(generation) {
  $("scenario-conflict")?.remove();
  resetScenarioPreview();
  const source = $("scenario-source").value;
  let spec = "", body;
  if (source === "spec") {
    spec = $("scenario-spec").value.trim();
    let parsed;
    try { parsed = JSON.parse(spec); } catch { throw new Error("请提供完整的合成规格 JSON。"); }
    if (!parsed?.workflow || parsed.credentials || parsed.artifacts || parsed.spec ||
        new TextEncoder().encode(spec).length > 65536 || /sk-sahara-|TRAP_[A-Z_]+=/i.test(spec)) {
      throw new Error("只接受含工作流的无密钥合成规格，最大 64 KiB。");
    }
    // Preserve integer precision for externally generated specifications.
    body = '{"spec":' + spec + '}';
  } else {
    const workdays=[...$("scenario-workdays").querySelectorAll("input:checked")].map(el=>el.value);
    const date=$("scenario-start").value;
    const day=["sun","mon","tue","wed","thu","fri","sat"][new Date(date+"T00:00:00Z").getUTCDay()];
    if (!workdays.includes(day)) throw new Error("起始日不在所选工作日中，请调整日期或星期。");
    const closed=$("scenario-closed-dates").value.trim().split(/[,，\s]+/).filter(Boolean);
    const end=new Date(date+"T00:00:00Z");
    end.setUTCDate(end.getUTCDate()+30);
    if (closed.length>64 || new Set(closed).size!==closed.length || closed.some(d=>{
      const instant=new Date(d+"T00:00:00Z");
      return !/^\d{4}-\d{2}-\d{2}$/.test(d) || !Number.isFinite(instant.getTime()) ||
        instant.toISOString().slice(0,10)!==d || d<=date || instant>=end;
    })) throw new Error(document.documentElement.lang.startsWith("en")
      ?"Enter unique local dates (YYYY-MM-DD) within the 30-day window, excluding the start date."
      :"停业日须为不重复的当地日期（YYYY-MM-DD），限起始日之后的 29 天内。");
    let graph={};
    if(!$("scenario-graph").hidden){
      try {
        const raw=$("scenario-steps").value;
        const parsed=JSON.parse(raw);
        if(!Array.isArray(parsed.steps)||Object.keys(parsed).some(k=>!["purchase","steps"].includes(k)))throw new Error();
        graph=parsed;
      }catch{
        throw new Error(document.documentElement.lang.startsWith("en")?"Expected a steps array and optional purchase object.":"请提供步骤数组 steps，可选填采购参数 purchase。");
      }
    }
    body = JSON.stringify({template:{...graph,name:source, site:$("scenario-site").value.trim(),
      revision:Number($("scenario-new-revision").value), start_date:date,
      calendar:{time_zone:$("scenario-zone").value,business_days:workdays,
        ...(closed.length?{closed_dates:closed}:{}),
        schedule_days:Number($("scenario-days").value),snapshot_minutes:Number($("scenario-interval").value)},
      language:$("scenario-language").value, seed:Number($("scenario-seed").value)}});
  }
  let data;
  try{data=await json("/api/v1/scenario-workflow-preview", {method:"POST",body});}
  catch(error){if(!spec)error.scenarioTemplate=JSON.parse(body).template;throw error;}
  if (!scenarioCurrent(generation)) return;
  if (data.placement_window_valid !== true) throw new Error("投放到期时间须在未来 365 天内，请调整模板起始日或合成规格中的到期时间。");
  if (!spec) spec = JSON.stringify(data.spec);
  if (!spec || !validScenarioDigest(data.workflow_sha256) || !validScenarioDigest(data.spec_sha256)) throw new Error("未能取得有效的场景预览。");
  if (data.business_calendar) renderScenarioCalendar(data.business_calendar,data.calendar_input);
  $("scenario-inventory-panel").hidden = !data.business_calendar;
  scenarioUI.preview = {data, spec};
  $("scenario-facts").textContent = data.scenario_id + " · 修订 " + data.revision + " · " + data.roles + " 个角色 · " +
    data.stages + " 个步骤 · " + data.links + " 条关联 · " + data.placements + " 处投放。工作流 SHA-256 为 " + data.workflow_sha256 + " · 规格 SHA-256 为 " + data.spec_sha256 + (data.inventory_sha256 ? ` · 清单修订 ${data.inventory_revision} · ${data.inventory_bound ? "已绑定" : "未绑定"} · ${data.inventory_sha256}` : "");
  $("scenario-download").hidden = false;
  $("scenario-preview").hidden = false;
  scenarioMessage("规格校验通过。尚未发布或分配。");
}


// Version and assignment impact. Both views use the same read-only snapshot.
// A catalog comparison never mutates a deployment or authorizes a rollback.
function impactLabel(zh, en) { return $("scenario-comparison-lang").value==="en" ? en : zh; }

function impactName(key) {
  const terms = {
    active:["活动","Active"], revoked:["中心已撤销","Revoked"], cleanup_requested:["待清理","Awaiting cleanup"],
    cleaned:["自报已移除","Removal reported"], unassigned:["首次分配","Unassigned"],
    matched:["自报匹配","Report matches"], waiting:["尚未报告","Awaiting report"], mismatched:["自报不匹配","Report mismatch"],
    inactive:["非活动分配","Inactive assignment"], unknown:["信息不完整","Incomplete data"],
    unregistered:["节点登记失效","Node registration inactive"],
    held:["暂缓","On hold"], pending:["待发布","Pending"], unavailable:["不可用","Unavailable"],
    catalog_shift_scheduled:["目录排班","Catalog scheduled"], shift_scheduled:["构建排班","Build scheduled"],
    build_succeeded:["构建完成","Built"], ingest_succeeded:["入库完成","Ingested"],
    bundle:["部署包","Bundle"],workflow:["工作流","Workflow"],object:["业务对象类型或名称","Object type or name"],
    receipt:["回执","Receipt"],roles:["角色与任务","Roles and tasks"],steps:["步骤与交接","Stages and handoffs"],
    history:["历史可用性","History availability"],identity:["对象、项目或设备标识","Object, project or device identity"],template:["模板","Template"],
    language:["语言","Language"], seed:["合成种子","Synthetic seed"], snapshot:["快照间隔","Snapshot cadence"],
    calendar:["时间窗或排班","Time window or workdays"],inventory:["清单快照","Inventory snapshot"],
    access:["授权或依赖","Access or dependencies"],events:["合成事件","Synthetic events"],
    asset_added:["新增资产","Assets added"],asset_removed:["移除资产","Assets removed"],
    role_added:["新增角色","Roles added"],role_revoked:["移除角色","Roles removed"],
    assignment_added:["新增角色分配","Role assignments added"],assignment_revoked:["撤销角色分配","Role assignments revoked"],
    permission_granted:["原有角色新增权限","Existing roles · grants"],permission_revoked:["原有角色撤销权限","Existing roles · revocations"],
    dependency_added:["新增依赖","Dependencies added"],dependency_removed:["移除依赖","Dependencies removed"],
    workflow_binding_changed:["变更绑定","Bindings changed"],asset_renamed:["资产更名","Assets renamed"],
    asset_kind_changed:["资产类别变化","Asset types changed"],role_renamed:["角色更名","Roles renamed"],
    artifact:["构建制品","Build artifact"],dataset:["数据目录","Data catalog"],maintenance_order:["设备检修单","Inspection order"],
    review:["复核对象","Review"],custom:["自定义对象","Custom object"],
    default:["内置","Built in"],unbound:["旧清单未绑定","Unbound inventory"],bound:["已绑定","Bound"],
    assign:["分配版本","Assign version"],upgrade:["更新版本","Upgrade"],rollback:["回滚版本","Rollback"]
  };
  if (Object.hasOwn(terms,key)) return impactLabel(...terms[key]);
  const template = scenarioUI.templates?.find(entry => entry.object_kind === key);
  return template ? impactLabel(template.label, template.label_en || template.label) : impactLabel("未知","Unknown");
}

function impactLanguage() {
  const labels={
    "scenario-comparison-heading":["版本对比与节点核对","Compare releases and check node reports"],
    "scenario-compare-id-label":["场景 ID","Scenario ID"],"scenario-assign-id-label":["场景 ID","Scenario ID"],
    "scenario-from-label":["基准修订","Baseline revision"],"scenario-to-label":["目标修订","Target revision"],
    "scenario-compare-help":["比较同一场景的两个已登记修订，或填写相同修订核对节点。此处只读。","Compare two registered revisions of one scenario. Use the same revision twice to check node reports. This view is read-only."],
    "scenario-compare-button":["对比并核对节点","Compare and check nodes"],"scenario-assign-heading":["分配、升级或回滚","Assign, upgrade or roll back"],
    "scenario-target-label":["目标节点","Target node"],"scenario-revision-label":["期望修订号","Desired revision"],
    "scenario-digest-label":["部署包 SHA-256","Bundle SHA-256"],"scenario-review-assignment":["核对分配信息","Review assignment"],
    "scenario-assignment-help":["工作流场景须先发布版本。仅在使用无工作流的独立场景包时手动填写未发布的修订号。","Register the workflow first. Only standalone bundles without a workflow can use an unregistered revision."],
    "scenario-standalone-label":["确认使用独立场景包","Use a standalone bundle"],
    "scenario-rollback-text":["已核对旧版部署包，确认回滚","I checked the earlier bundle and confirm the rollback"]
  };
  for (const [id,label] of Object.entries(labels)) $(id).textContent=impactLabel(...label);
  const lang=$("scenario-comparison-lang").value;
  for (const id of ["scenario-comparison","scenario-assign"]) $(id).lang=lang;
  const select=$("scenario-node");
  if (select.options.length) select.options[0].text=select.disabled?impactLabel("暂无可用节点","No available nodes"):impactLabel("选择已登记节点","Select a registered node");
  for (const row of $("scenario-releases").querySelectorAll("article")) {
    const labels=[["选择此版本","Use for assignment"],["设为基准","Set baseline"],["设为目标","Set target"]];
    row.querySelectorAll("button").forEach((button,i)=>button.textContent=impactLabel(...labels[i]));
  }
  showScenarioCurrent();
  if (scenarioUI.comparison) renderScenarioImpact($("scenario-compare-result"),scenarioUI.comparison);
  if (scenarioUI.pending?.impact) reviewScenario(scenarioUI.pending);
}

function scenarioReportState(item) {
  if (!item) return "unassigned";
  if (item.registration_revoked===true) return "unregistered";
  if (!knownScenarioState(item)) return "unknown";
  if (item.state!=="active") return "inactive";
  if (!Number.isSafeInteger(item.desired_revision) || item.desired_revision<1 || !validScenarioDigest(item.desired_sha256)) return "unknown";
  if (item.reported_revision===0 && item.reported_at===0 && item.reported_sha256==="" &&
      item.applied_revision===0 && item.applied_sha256==="" && item.applied_at===0 && item.applied===false) return "waiting";
  if (item.registration_version!==1) return "unknown";
  if (!Number.isSafeInteger(item.reported_revision) || item.reported_revision<1 || !validScenarioDigest(item.reported_sha256) ||
      !Number.isFinite(item.reported_at) || item.reported_at<=0) return "unknown";
  if (item.reported_revision!==item.desired_revision || item.reported_sha256!==item.desired_sha256) return "mismatched";
  if (item.applied===true && Number.isFinite(item.applied_at) && item.applied_at>0 && item.applied_sha256===item.desired_sha256 &&
      item.applied_revision===item.desired_revision) return "matched";
  return "unknown";
}

function scenarioFootprintKey(item) {
  return item ? JSON.stringify([item.node_id,item.registration_version,item.registration_revoked,item.version,item.state,item.desired_revision,item.desired_sha256,
    item.reported_revision,item.reported_sha256,item.applied_revision,item.applied_sha256,item.applied_at,scenarioReportState(item)]) : "";
}

function clearScenarioComparison() {
  scenarioUI.comparison=null;
  $("scenario-compare-result").replaceChildren();
  $("scenario-compare-result").hidden=true;
}

function chooseComparison(item, field) {
  if (scenarioUI.busy) return;
  cancelScenarioReview();
  clearScenarioComparison();
  if ($("scenario-compare-id").value!==item.scenario_id) {
    $("scenario-compare-from").value="";
    $("scenario-compare-to").value="";
  }
  $("scenario-compare-id").value=item.scenario_id;
  $("scenario-compare-"+field).value=item.revision;
  $("scenario-comparison").open=true;
  $("scenario-compare-"+(field==="from"?"to":"from")).focus();
}

async function requestScenarioImpact(comparison) {
  const l=impactLabel;
  let result;
  try {
    result=await json("/api/v1/scenario-workflow-preview",{method:"POST",body:JSON.stringify({comparison})});
  } catch (error) {
    if (error.status===404) throw new Error(l("未找到已登记的修订或可用节点。","A registered revision or active node was not found."));
    if (error.status===409) throw new Error(l("版本、摘要或节点状态不匹配。请刷新中心状态并重新核对，回滚需两版均已登记。","Revision, digest or node state mismatch. Refresh and review both registered releases before rollback."));
    if (error.status===422) throw new Error(l("请核对修订号、节点及当前中心是否支持版本对比。","Check both revisions, the node and hub support for comparisons."));
    throw error;
  }
  if (result?.scenario_id!==comparison.scenario_id || result.after?.revision!==comparison.to_revision ||
      !Array.isArray(result.changed) || result.verification_available!==false ||
      !Number.isFinite(Date.parse(result.observed_at))) throw new Error(l("核对数据不完整，请刷新。","Incomplete comparison. Refresh and try again."));
  return result;
}

async function compareScenarioVersions(generation,offset=0) {
  const l=impactLabel;
  clearScenarioComparison();
  cancelScenarioReview();
  const id=$("scenario-compare-id").value.trim(),from=Number($("scenario-compare-from").value),to=Number($("scenario-compare-to").value);
  if (!validScenarioID(id) || ![from,to].every(n=>Number.isSafeInteger(n) && n>0 && n<=1000000))
    throw new Error(l("请指定同一场景 ID 和有效修订号。","Select one scenario and two valid revision numbers."));
  const result=await requestScenarioImpact({scenario_id:id,from_revision:from,to_revision:to,offset,limit:8});
  if (!scenarioCurrent(generation)) return;
  const page=result.footprint;
  if (result.action!=="compare" || result.before?.revision!==from || result.before?.published!==true ||
      result.after.published!==true || ![result.before,result.after].every(p=>validScenarioDigest(p.bundle_sha256) && validScenarioDigest(p.workflow_sha256)) ||
      !Array.isArray(page?.items) || !["total","active","matched","waiting","mismatched","unknown","unregistered","from_desired","to_desired"].every(k=>Number.isSafeInteger(page[k]) && page[k]>=0) ||
      page.offset!==offset || page.limit!==8 || page.active+page.unregistered>page.total ||
      page.active!==page.matched+page.waiting+page.mismatched+page.unknown || page.items.length!==Math.max(0,Math.min(8,page.total-offset)))
    throw new Error(l("中心未返回完整版本对比。","Incomplete release comparison."));
  scenarioUI.comparison=result;
  renderScenarioImpact($("scenario-compare-result"),result);
  scenarioMessage();
}

function renderScenarioImpact(root, result) {
  const l=impactLabel, unknown=l("未提供","Not recorded");
  const flag=v=>v===true?l("是","Yes"):v===false?l("否","No"):unknown;
  const stamp=s=>typeof s==="string" && Number.isFinite(Date.parse(s)) ? s.replace("T"," ").replace(/(\.\d+)?Z$/," UTC") : unknown;
  const note=(text,warning=false)=>root.append(node("p",text,warning?"impact-caution":"capability-note"));
  root.replaceChildren();
  root.hidden=false;
  root.lang=$("scenario-comparison-lang").value;
  root.append(node("h4",result.scenario_id+" · "+(result.node?l("分配影响","Assignment impact"):l("登记版本对比","Registered releases"))));
  note(l("核对时点 ","Snapshot at ")+stamp(result.observed_at)+l("。节点数据来自自报告，缺少独立现场验证。",". Node reports have no independent on-site verification."));
  if (result.node) {
    const n=result.node;
    note(l("仅影响节点 ","Only this node changes · ")+n.node_id+" · "+impactName(n.state)+(n.state==="unassigned"?"":" · "+impactName(n.confirmation))+
      l(" · 当前登记代次 "," · Current registration ")+n.registration_version+
      l(" · 分配版本 "," · Assignment version ")+n.version+" → "+(n.version+1));
    if (n.reported_revision>0) note(l("上次报告修订 ","Last reported revision ")+n.reported_revision+" · "+fmtTime(n.reported_at));
    if (n.reported_revision>0 && n.registration_version!==1) note(l("留存报告没有登记代次，当前代次确认状态未知。","The retained report has no registration generation. Confirmation of the current generation is unknown."),true);
    note(l("确认后只登记期望版本，原工作流交接引用失效，旧报告与清理状态重置。节点须另行加载并再次报告。","Confirmation updates the desired revision, invalidates prior workflow handoffs and resets reports and cleanup state. Load the bundle separately and await a new report."),true);
  }
  if (result.before) note(result.changed.length?l("变化项 ","Changed fields · ")+result.changed.map(impactName).join(" · "):
    l("两版的已登记摘要一致。","The registered digests match."));
  if (["direct","reverse"].includes(result.inventory_relationship)) {
    const graph=Object.entries(result.inventory_changes || {}).map(([name,count])=>impactName(name)+" "+count);
    note(l("清单父版本已核对。按基准到目标方向统计，","Verified inventory parent. Changes from baseline to target · ")+
      (graph.length?graph.join(" · "):l("清单关系无变化。","No changes to the inventory graph.")));
    if (result.inventory_changes?.permission_granted || result.inventory_changes?.assignment_added || result.inventory_changes?.role_added)
      note(l("目标涉及新增合成授权或角色，请核对权限范围。","The target adds synthetic grants or roles. Check the access scope."),true);
  } else if (["unlinked","incomplete"].includes(result.inventory_relationship)) {
    note(l("清单不全或无法确认直接父版本，仅比较两个快照，无法逐项复算授权变化。","Inventory records are incomplete or not directly linked. Only snapshot totals are available."),true);
  }
  const grid=node("div",undefined,"impact-grid");
  const fields=p=>{
    const c=p.calendar,a=p.access;
    const labels=typeof timelineLabels==="undefined"?{}:timelineLabels[root.lang] || {};
    const status=(name,revision)=>name && Number.isSafeInteger(revision)?
      (Object.hasOwn(labels,name)?labels[name]:impactName(name))+" · #"+revision:unknown;
    const compact=d=>validScenarioDigest(d)?d.slice(0,12)+"…":unknown;
    const rows=[
      [l("登记","Registration"),p.published===true?l("已登记","Registered"):l("独立包","Standalone")],
      [l("部署包","Bundle"),compact(p.bundle_sha256)],
      [l("工作流","Workflow"),compact(p.workflow_sha256)],
      [l("业务对象","Object"),p.object_kind?impactName(p.object_kind):unknown],
      [l("范围","Scope"),p.permission==="preview_only"?l("仅预览","Preview only"):unknown],
      [l("交接","Handoffs"),p.published?"HTTP → SSH "+flag(p.http_to_ssh)+" · SSH → MCP "+flag(p.ssh_to_mcp):unknown],
      [l("模板","Template"),c?.template && c.language?c.template+" · "+c.language:unknown],
      [l("当地排班","Local calendar"),c?.start_date && c.time_zone && Array.isArray(c.business_days)?c.start_date+" · "+c.time_zone+" · "+c.business_days.join(" "):unknown],
      [l("停业日","Closed dates"),c?.closed_dates?.join(", ") || "—"],
      [l("推演","Projection"),c?.schedule_days && typeof c.rolling==="boolean"?c.schedule_days+l(" 天预生成"," days frozen")+" · "+(c.rolling?l("滚动","Rolling"):l("固定","Fixed")):unknown],
      [l("历史截止","History end"),stamp(c?.history_end)],
      [l("投放截止","Placement end"),stamp(c?.placement_until)],
      [l("SSH 快照","SSH snapshot"),c?.snapshot_minutes?c.snapshot_minutes+l(" 分钟"," min"):unknown],
      [l("HTTP / MCP 推演","HTTP / MCP projection"),status(c?.status,c?.business_revision)],
      [l("SSH 推演","SSH projection"),status(c?.ssh_status,c?.ssh_business_revision)],
      [l("清单","Inventory"),a?impactName(a.binding):unknown],
      [l("资产 / 角色","Assets / roles"),a?(a.assets??unknown)+" / "+(a.roles??unknown):unknown],
      [l("关系 / 分配","Links / grants"),a?(a.dependencies??unknown)+" / "+(a.assignments??unknown):unknown],
      [l("读取 / 预览","Read / preview"),a?flag(a.read_metadata)+" / "+flag(a.preview_object):unknown],
      [l("快照 / 上游","Snapshot / source"),a?flag(a.snapshot_available)+" / "+flag(a.upstream_ready):unknown],
      [l("复核回执","Receipt grant"),flag(a?.review_receipt)]
    ];
    if (result.before?.calendar?.template==="device-handoff" || result.after.calendar?.template==="device-handoff") {
      rows.push([l("检修授权","Inspection grants"),flag(a?.device_grant)],
        [l("当地复核时窗","Local review hours"),c?.template==="device-handoff"?"09:00–09:04 · 10:00–12:07":unknown],
        [l("此刻可复核","Eligible now"),c?.template==="device-handoff"?"HTTP / MCP "+flag(c.device_live_eligible)+" · SSH "+flag(c.device_ssh_eligible):unknown]);
    }
    return rows;
  };
  const profiles=result.before?[result.before,result.after]:[result.after],sets=profiles.map(fields);
  profiles.forEach((p,index)=>{
    const card=node("article");
    const dl=node("dl");
    const target=p===result.after;
    card.append(node("h4",(target?l("目标","Target"):l("基准","Baseline"))+" · #"+p.revision));
    sets[index].forEach(([key,value],i)=>{
      const changed=sets.length===2 && sets[0][i][1]!==sets[1][i][1];
      dl.append(node("dt",key),node("dd",value,changed?"impact-different":""));
    });
    card.append(dl);
    grid.append(card);
  });
  root.append(grid);
  if (result.after.calendar || result.before?.calendar)
    note(l("推演使用中心核对时点的合成日历。协议入口、节点策略与实际可用性仍需单独验证。","Projections use the synthetic calendar at review time. Check endpoint availability and node policy separately."));
  if (!result.after.calendar || (result.before && !result.before.calendar))
    note(l("旧工作流或独立包没有完整企业日历，无法推断其时间窗与授权。","Legacy workflows or standalone bundles lack a full calendar. Their schedule and grants are unknown."),true);
  if (result.after.calendar?.history_expired || Date.parse(result.after.calendar?.history_end)<=Date.parse(result.observed_at))
    note(l("目标历史已过期，分配或回滚不会延长期限。","The target history has expired. Assignment or rollback cannot extend it."),true);
  if (result.after.calendar?.placement_expired)
    note(l("目标已超过投放截止时间，请先核对可用性。","The placement period has expired. Check availability before proceeding."),true);
  if (["device_grant","read_metadata","preview_object","review_receipt","upstream_ready","snapshot_available"].some(key=>result.after.access?.[key]===false))
    note(l("目标缺少业务授权，切换后相关预览或回执将不可用。","The target lacks required grants. Preview or receipt access will be unavailable."),true);
  const page=result.footprint;
  if (!page) return;
  root.append(node("h4",l("当前节点分布","Current node assignments")));
  note(l("同场景分配 ","All assignments ")+page.total+" · "+l("登记失效 ","Registration inactive ")+page.unregistered+" · "+l("活动 ","Active ")+page.active+
    " · "+l("期望基准 ","Baseline desired ")+page.from_desired+" · "+l("期望目标 ","Target desired ")+page.to_desired);
  note(["matched","waiting","mismatched","unknown"].map(key=>impactName(key)+" "+page[key]).join(" · "));
  note(l("报告计数仅含登记有效的活动分配。匹配不代表在线，历史报告未标记登记代次。每个节点需单独核对，本次对比不修改任何节点。","Report counts cover active assignments with current registrations. A match does not prove liveness. Reports lack a registration version. Review each node separately. Comparison changes no nodes."));
  for (const item of page.items) {
    const row=node("div",undefined,"impact-node");
    row.append(node("strong",item.node_id),node("span",impactName(item.state)+" · "+l("期望","Desired")+" #"+item.desired_revision),
      node("span",impactName(item.confirmation)+(item.reported_revision?" · #"+item.reported_revision:"")+(item.reported_at>0?" · "+fmtTime(item.reported_at):"")));
    if (item.registration_revoked===false && item.state==="active" && item.desired_revision!==result.after.revision) {
      row.append(actionButton(l("为此节点填表","Select this node"),()=>fillScenarioAssignment(result.scenario_id,result.after.revision,result.after.bundle_sha256,item.node_id)));
    }
    root.append(row);
  }
  const pager=node("div",undefined,"operations-actions");
  const navigate=offset=>scenarioTask(g=>compareScenarioVersions(g,offset));
  const prev=actionButton(l("上一页","Previous"),()=>navigate(page.offset-page.limit));
  const next=actionButton(l("下一页","Next"),()=>navigate(page.offset+page.limit));
  prev.disabled=page.offset===0;
  next.disabled=page.offset+page.limit>=page.total;
  if (page.total>page.limit) pager.append(prev,next);
  pager.append(actionButton(l("用目标版本填写分配表单","Use target for assignment"),()=>fillScenarioAssignment(result.scenario_id,result.after.revision,result.after.bundle_sha256)));
  root.append(pager);
}

function reviewScenario(pending) {
  cancelScenarioReview();
  scenarioUI.pending = pending;
  scenarioMessage();
  const target = pending.target ? "，节点 " + pending.target + "，预期分配版本 " + pending.version : "";
  $("scenario-review-title").textContent = "核对操作 · " + pending.title;
  $("scenario-review-detail").textContent = pending.id + " · 修订 " + pending.revision + target +
    "。部署包 SHA-256 为 " + pending.digest + "。" + pending.text;
  $("scenario-cancel").textContent=impactLabel("取消","Cancel");
  if (pending.impact) {
    renderScenarioImpact($("scenario-assignment-impact"),pending.impact);
    pending.title=impactName(pending.impact.action);
    $("scenario-review-title").textContent=impactLabel("核对操作 · ","Review · ")+pending.title;
    $("scenario-review-detail").textContent=pending.id+" · #"+pending.revision+" · "+pending.target+" · "+impactLabel("部署包","Bundle")+" SHA-256 "+pending.digest;
  }
  $("scenario-rollback-label").hidden = !pending.rollback;
  $("scenario-confirm").disabled = Boolean(pending.rollback);
  $("scenario-confirm").textContent = pending.impact ? impactLabel("确认","Confirm · ")+pending.title : "确认" + pending.title;
  $("scenario-review").hidden = false;
  $("scenario-review-title").focus();
}

function scenarioMatches(pending) {
  const item = scenarioAssignment(pending.id, pending.target);
  return scenarioUI.assignments && (!pending.impact || pending.reportKey===scenarioFootprintKey(item)) &&
    (item ? item.version === pending.version && item.state === pending.lifecycle : pending.version === 0);
}

async function reviewAssignment(generation) {
  cancelScenarioReview();
  const l=impactLabel;
  const id = $("scenario-id").value.trim(), revision = Number($("scenario-revision").value);
  const digest = $("scenario-digest").value.trim(), target = $("scenario-node").value;
  if (!target || !validScenarioID(id) || !Number.isSafeInteger(revision) || revision < 1 || revision > 1000000 || !validScenarioDigest(digest)) {
    throw new Error(l("请选择可用节点，填写有效场景 ID、修订号和 64 位小写十六进制部署包摘要。","Select an active node and enter a valid scenario ID, revision and 64-character lowercase bundle digest."));
  }
  if (!scenarioUI.assignments) throw new Error(l("请刷新中心状态后再操作。","Refresh hub state first."));
  const item = scenarioAssignment(id, target);
  if (item && (!knownScenarioState(item) || !Number.isSafeInteger(item.version) || item.version < 1 || !validScenarioDigest(item.desired_sha256)))
    throw new Error(l("缺少有效分配状态或版本。","Incomplete assignment state or version."));
  if (item?.desired_revision === revision) throw new Error(l("此修订已登记，请升级到更高版本或回滚到较低的已发布版本。","The node already targets this revision. Choose another revision."));
  const rollback = Boolean(item && revision < item.desired_revision);
  const version = item?.version ?? 0;
  const standalone=$("scenario-standalone").checked;
  const impact=await requestScenarioImpact({scenario_id:id,node_id:target,to_revision:revision,bundle_sha256:digest,
    expected_version:version,standalone,rollback});
  if (!scenarioCurrent(generation)) return;
  const expected=rollback?"rollback":item?"upgrade":"assign";
  if (impact.action!==expected || !validScenarioDigest(impact.preview_sha256) ||
      impact.after.bundle_sha256!==digest || impact.after.published!==!standalone ||
      impact.node?.node_id!==target || impact.node.version!==version || impact.node.registration_revoked!==false ||
      !Number.isSafeInteger(impact.node.registration_version) || impact.node.registration_version<1 ||
      (!item && (impact.before || impact.node.state!=="unassigned" || impact.node.confirmation!=="unassigned")) ||
      (item && (impact.before?.revision!==item.desired_revision || impact.before?.bundle_sha256!==item.desired_sha256 ||
        item.registration_version!==impact.node.registration_version || item.reported_revision!==impact.node.reported_revision ||
        impact.node.state!==item.state || impact.node.confirmation!==scenarioReportState(item))))
    throw new Error(l("节点数据已变化或不完整，请刷新并重新核对。","Node state changed or is incomplete. Refresh and review again."));
  const pending = {id, target, revision, digest, rollback, version, lifecycle:item?.state, operation:"deployment",impact,
    reportKey:scenarioFootprintKey(item), title:impactName(expected),text:"",
    body:JSON.stringify({revision,sha256:digest,expected_version:version,rollback,standalone,preview_sha256:impact.preview_sha256})};
  if (!scenarioMatches(pending)) throw new Error(l("分配状态已变化，请重新核对。","Assignment changed. Review again."));
  reviewScenario(pending);
}

async function commitScenario(generation) {
  const pending = scenarioUI.pending;
  if (!pending || (pending.rollback && !$("scenario-rollback").checked)) return;
  if (pending.target && !scenarioMatches(pending)) {
    cancelScenarioReview();
    throw new Error("分配状态已变化，请重新核对。");
  }
  const publish = pending.operation === "publish";
  const path = publish ? releasePath : "/api/v1/scenarios/" + encodeURIComponent(pending.id) +
    "/nodes/" + encodeURIComponent(pending.target) + "/" + pending.operation;
  let receipt;
  try {
    receipt = await json(path, {method:pending.operation === "deployment" ? "PUT" : "POST",body:pending.body});
  } catch (error) {
    if (!scenarioCurrent(generation)) return;
    cancelScenarioReview();
    if (error.status === 409) throw new Error(impactLabel("中心版本、部署包摘要或工作流分配发生冲突。请刷新并核对当前状态后重试。","Release, bundle or assignment conflict. Refresh and review the current state."));
    if (error.status === 422) throw new Error("中心拒绝了规格或状态变化，请重新校验后再提交。");
    throw new Error(error.message + " 回执未确认，请先刷新中心状态，再决定是否重试。");
  }
  if (!scenarioCurrent(generation)) return;
  cancelScenarioReview();
  if (publish) {
    $("scenario-filter").value = receipt.scenario_id;
    await loadScenarioCatalog();
    if (!scenarioCurrent(generation)) return;
    $("scenario-catalog").open = true;
    $("scenario-assign").open = true;
    $("scenario-id").value = receipt.scenario_id;
    $("scenario-revision").value = receipt.revision;
    $("scenario-digest").value = receipt.bundle_sha256;
    $("scenario-standalone").checked = false;
    showScenarioCurrent();
    scenarioMessage("中心已确认工作流版本 " + receipt.scenario_id + " · 修订 " + receipt.revision +
      "。重复发布相同版本不会重复登记。请选择目标节点再分配。");
    return;
  }
  let refreshed = true;
  try { await loadScenarioAssignments(); } catch { refreshed = false; }
  if (!scenarioCurrent(generation)) return;
  if (pending.impact && $("scenario-comparison-lang").value==="en") {
    scenarioMessage("Hub recorded the desired state for "+receipt.node_id+" · Assignment version "+receipt.version+". Await a new node report."+(refreshed?"":" Refresh failed."),!refreshed);
    return;
  }
  scenarioMessage("中心已记录" + pending.title + "。节点 " + receipt.node_id + "，分配版本 " + receipt.version +
    "。可在审计中按场景和节点核对。尚未确认节点执行。" + (refreshed ? "" : " 刷新失败，请稍后重试。"), !refreshed);
}

$("scenario-source").addEventListener("change", syncScenarioSource);
$("scenario-start").addEventListener("input",()=>{scenarioUI.manualStart=true;});
for(const id of ["scenario-zone","scenario-workdays"]) $(id).addEventListener("change",()=>{
  if(!scenarioUI.manualStart) $("scenario-start").value=scenarioBusinessDate();
});
$("scenario-compare-form").addEventListener("submit",event=>{event.preventDefault();scenarioTask(g=>compareScenarioVersions(g));});
$("scenario-compare-form").addEventListener("input",event=>{
  if (event.target.id!=="scenario-comparison-lang") {clearScenarioComparison();cancelScenarioReview();}
});
$("scenario-comparison-lang").addEventListener("change",impactLanguage);
$("scenario-template").addEventListener("input", () => {
  if(scenarioUI.preview) scenarioMessage("输入已修改，请重新校验并预览。");
  resetScenarioPreview();
});
$("scenario-template").addEventListener("submit", event => { event.preventDefault(); scenarioTask(previewScenario); });
$("scenario-download").addEventListener("click", () => {
  if (!scenarioUI.preview?.spec) return;
  const link = node("a");
  link.download = "scenario.json";
  link.href = URL.createObjectURL(new Blob([scenarioUI.preview.spec], {type:"application/json"}));
  link.click();
  setTimeout(() => URL.revokeObjectURL(link.href), 1000);
});
function resetInventoryReview() {
  $("scenario-inventory-diff").hidden = true;
  $("scenario-inventory-diff").textContent = "";
  $("scenario-inventory-approval").value = "";
  $("scenario-inventory-import").disabled = true;
  $("scenario-publish-button").disabled = Boolean($("scenario-inventory").value.trim());
}

async function reviewInventory(generation, importing) {
  const current = scenarioUI.preview;
  const raw = $("scenario-inventory").value.trim();
  if (!current || !raw) throw new Error("请先校验当前企业规格并填写合成清单。");
  try { JSON.parse(raw); } catch { throw new Error("清单 JSON 格式错误。"); }
  let body = '{"inventory":{"base":' + current.spec + ',"input":' + raw;
  if (importing) {
    const digest = $("scenario-inventory-approval").value.trim();
    if (!validScenarioDigest(digest)) throw new Error("请人工录入已核准的清单摘要。");
    body += ',"approve_sha256":"' + digest + '"';
  }
  const result = await json("/api/v1/scenario-workflow-preview", {method:"POST",body:body+'}}'});
  if (!scenarioCurrent(generation) || scenarioUI.preview !== current) return;
  if (importing) {
    $("scenario-source").value = "spec";
    $("scenario-spec").value = result.spec;
    syncScenarioSource();
    await previewScenario(generation);
    return;
  }
  $("scenario-inventory-diff").textContent = JSON.stringify(result, null, 2);
  $("scenario-inventory-diff").hidden = false;
  $("scenario-inventory-import").disabled = false;
}
$("scenario-inventory").addEventListener("input", () => {
  resetInventoryReview();
  cancelScenarioReview();
  $("scenario-publish-digest").value = "";
});
$("scenario-inventory-review").addEventListener("click", () => scenarioTask(g => reviewInventory(g, false)));
$("scenario-inventory-import").addEventListener("click", () => scenarioTask(g => reviewInventory(g, true)));
$("scenario-publish-digest").addEventListener("input", cancelScenarioReview);
$("scenario-publish-button").addEventListener("click", () => {
  const digest = $("scenario-publish-digest").value.trim(), preview = scenarioUI.preview;
  if (!preview || !validScenarioDigest(digest)) {
    scenarioMessage("请先校验规格，再填写核验输出的 64 位小写十六进制部署包摘要。", true);
    return;
  }
  reviewScenario({id:preview.data.scenario_id,revision:preview.data.revision,digest,operation:"publish",title:"发布版本",
    text:"同一场景和修订号登记后不可覆盖。请核对规格和本地部署包一致。",
    body:'{"spec":' + preview.spec + ',"bundle_sha256":"' + digest + '","spec_sha256":"' + preview.data.spec_sha256 + '"}'});
});
$("scenario-search").addEventListener("submit", event => { event.preventDefault(); loadScenarioCatalog(); });
$("scenario-assign").addEventListener("toggle", () => { if ($("scenario-assign").open) loadScenarioNodes(); });
$("scenario-assignment").addEventListener("input", () => { cancelScenarioReview(); showScenarioCurrent(); });
$("scenario-assignment").addEventListener("submit", event => { event.preventDefault(); scenarioTask(reviewAssignment); });
$("scenario-cancel").addEventListener("click", cancelScenarioReview);
$("scenario-rollback").addEventListener("change", () => { $("scenario-confirm").disabled = !$("scenario-rollback").checked; });
$("scenario-confirm").addEventListener("click", () => scenarioTask(commitScenario));
document.addEventListener("sahara:clear-workflow", () => { if (!state.token) clearScenarioManagement(); });
clearScenarioManagement();
