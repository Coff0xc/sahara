"use strict";

function evidenceRemedy(code, t) {
  const tips = {
    origin_unavailable:["上游归属未知。核对兑换记录与签发台账，补齐后重查任务。","Task origin unknown. Compare redemption with the issuance ledger and recheck after backfill."],
    retained_destination_missing:["未留存兑换端。请核对下游事件归档，暂不能确认交接。","Redemption is unavailable. Check the downstream archive before confirming continuity."],
    investigation_review_required:["已登记交接的调查依据需复核。核对签名修订与有效时间后再判断任务连续性。","Recorded handoff evidence needs review. Check the signed decision and effective time before confirming continuity."],
    issued_only:["仅见签发，等待目标协议回执，不能据此并案。","Issued only. Wait for the destination receipt before linking cases."],
    handoff_revoked:["交接已撤销。核对撤销时间，不再等待此引用的回执。","Reference revoked. Check revocation time. No receipt is expected."],
    handoff_inconsistent:["交接证据冲突，暂停并案。请独立复核两端记录及任务版本。","Conflicting handoffs block merging. Independently review both endpoints and task versions."],
    anchor_missing:["锚点已清理。仅可在受控归档中核对原调查范围。","Anchor not retained. Check an authorized archive for the original scope."],
    sequence_missing:["缺步影响顺序判断。对照留存策略、队列和归档后再复盘。","Order is uncertain. Compare retention, queues and archives before replay."],
    retained_session_missing:["会话未留存。须从经核验的备份复查，不得按来源推断。","Session not retained. Check a verified backup. Source overlap is insufficient."],
    sealed_excerpt_unavailable:["原始内容无法核实。核对采集设置与归档，保留已有结构化决定。","Raw content unavailable. Check capture settings and archives. Recorded decisions stand."],
    permission_decision_missing:["拒绝结果待核。请查控制中心的权限决定，客户端标记不足为据。","Denial unconfirmed. Check the control decision. A client marker is insufficient."],
    graph_limit:["超出任务图范围。请以分支事件另开案件复核。","Graph limit reached. Inspect a branch in a separate case."],
    event_limit:["超出案卷上限，请按会话核对完整时间线。","Case limit reached. Inspect each session timeline."],
    review_evidence_unavailable:["关联材料不可用，请核对修订及归档。","Linked evidence unavailable. Check the revision and archive."],
    withdrawn:["关联已撤回，相关证据不再用于本次摘要。请复核此前导出的报告。","Link withdrawn. Evidence excluded from this summary. Recheck previous exports."],
    revision_limit:["修订余额不足，无法同时保留撤销空间。","Insufficient revisions to reserve withdrawal capacity."],
    no_changes:["没有可新增或撤回的引用。","No references to add or withdraw."]
  };
  tips.handoff_origin_missing=tips.origin_unavailable;
  tips.handoff_destination_missing=tips.retained_destination_missing;
  return tips[code]?t(...tips[code]):code;
}

function renderReviewEvidence(box,r,t) {
  const skipped=r.retained-r.sample,missing=r.steps-r.retained;
  if(skipped>0)box.append(node("small",t("已留存但未抽入研判 ","Retained outside sample ")+skipped));
  if(missing>0)box.append(node("p",t("未留存 ","Not retained ")+missing+" · "+evidenceRemedy("sequence_missing",t),"auto-caution"));
  if(!r.continuity)return;
  const unknown=t("未知","Unknown");
  const sync={clear:t("无积压","No backlog"),pending:t("待同步 ","Pending ")+r.sensor_pending,stale:t("心跳过期","Stale heartbeat")};
  const trace={verified:t("已核实","Verified"),conflict:t("冲突待核","Conflict")};
  const risk={validated_write_denied:t("已拒绝写入，状态未变","Write denied, unchanged"),no_verified_denial:t("未见核实拒绝","No verified denial")};
  const labels={first_decision:t("首次决定","First decision"),revision:t("首次修订","First revision"),denied:t("拒绝","Denial"),last_retained:t("末条留存","Last retained")};
  box.append(node("small",t("探针队列（非本会话缺失数）","Sensor queue (all sessions)")+" · "+(sync[r.sync]||unknown)+(r.sync_at?" · "+fmtTime(r.sync_at):"")));
  const marks=Object.entries(r.landmarks||{}).map(([k,v])=>labels[k]+" #"+v);
  if(marks.length)box.append(node("small",marks.join(" · ")));
  box.append(node("p",[
    t("自动化 ","Automation ")+(r.automation==="indicator"?t("有标记","Indicator"):unknown),
    t("任务连续性 ","Continuity ")+(trace[r.continuity]||unknown),
    t("权限 ","Permission ")+(risk[r.permission]||unknown)
  ].join(" · ")));
  box.append(node("small",t("同源候选（最多 20） ","Same source (up to 20) ")+r.related+t(" · 锚点案件人工引用 "," · Manual case references ")+r.manual_links));
  box.append(node("small",t("标记可由人或脚本产生，交接材料可能被转交。操作者未知。","People or scripts can produce markers. References may be transferred. Actor unknown.")));
  for(const code of r.task_gaps||[])box.append(node("p",evidenceRemedy(code,t),"auto-caution"));
  if(r.task_id||r.task_gaps?.length||r.handoffs?.length){
    const refs=node("details",undefined,"auto-handoffs");
    refs.append(node("summary",t("交接依据","Handoff evidence")+" · "+(r.handoffs?.length||0)));
    for(const e of r.handoffs||[])refs.append(node("code",e.origin_event_id+" → "+e.destination_event_id));
    const delta=node("div");
    delta.setAttribute("role","status");
    refs.append(actionButton(t("比较补传与清理后的交接","Compare current handoffs"),async()=>{
      const token=state.token;
      delta.replaceChildren();
      const live=await json("/api/v1/sessions/"+encodeURIComponent(r.session)+"/analysis");
      if(token!==state.token||!refs.isConnected)return;
      const task=live.workflow_tasks?.find(x=>x.sessions.includes(r.session));
      const current=new Map((task?.events||[]).map(e=>[e.event_id,e]));
      const parents=new Map();
      for(const edge of task?.edges||[]){
        const id=edge.destination_session_id;
        if(id)parents.set(id,(parents.get(id)||0)+1);
      }
      const label=e=>e.origin_event_id+" → "+e.destination_event_id;
      const before=new Set((r.handoffs||[]).map(label));
      const after=new Set(),gaps=new Set();
      if(!task)gaps.add("origin_unavailable");
      for(const e of task?.edges||[]){
        if(e.association==="issued_only"){
          gaps.add(e.revoked_at!=null?"handoff_revoked":"issued_only");
          continue;
        }
        if(e.association!=="verified_reference")continue;
        const from=current.get(e.origin_event_id),to=current.get(e.destination_event_id);
        if(!from?.stages.includes("issuance")||!to?.stages.includes("redemption")||
          from.session_id!==e.origin_session_id||to.session_id!==e.destination_session_id||
          to.protocol!==e.destination_protocol||parents.get(to.session_id)!==1){
          gaps.add("handoff_inconsistent");
          continue;
        }
        after.add(label(e));
      }
      delta.replaceChildren(node("small",t("原任务 / 当前时间线入口 ","Original / current timeline root ")+(r.task_id||unknown)+" / "+(task?.task_id||unknown)));
      const added=[...after].filter(edge=>!before.has(edge));
      const removed=[...before].filter(edge=>!after.has(edge));
      for(const edge of added)delta.append(node("code",t("新增 ","Added ")+edge));
      for(const edge of removed)delta.append(node("code",t("已不可核实 ","No longer verified ")+edge));
      for(const gap of task?.gaps||[]){
        const code=gap.split(":")[0];
        gaps.add(code==="retention_gap"?"sequence_missing":code);
      }
      for(const code of gaps)delta.append(node("small",evidenceRemedy(code,t)));
      if(!gaps.size&&!added.length&&!removed.length)delta.append(node("small",t("已核实的交接无增减。","No change in verified handoffs.")));
    }),delta,actionButton(t("核对最新时间线","Check current timeline"),()=>openTab("workflow",{workflowSession:r.session})));
    box.append(refs);
  }
}

function renderCaseSummary(root,data) {
  const t=(cn,en)=>timeline.language==="zh"?cn:en;
  const labels={observation:t("观察","Observation"),alternative:t("反证与替代解释","Counterevidence"),impact:t("影响","Impact"),unknown:t("待核","Unresolved"),next:t("下一步","Next step")};
  const facts=new Map([...data.facts,...data.reviewed_related_facts].map(f=>[f.event_id,f]));
  const section=node("section",undefined,"case-summary");
  section.setAttribute("translate","no");
  section.append(node("h4",t("调查摘要","Investigation summary")+" · r"+data.case.revision));
  const lines=node("ol"),more=node("details");
  more.append(node("summary",t("查看其余依据","More evidence")));
  const rest=node("ol");rest.start=6;more.append(rest);
  const texts={
    anchor:t("由此事件立案。","This event anchors the case."),
    verified:t("留存的签发与兑换支持此次交接。","Retained issuance and redemption verify this handoff."),
    transferable:t("引用可转交，无法确认操作者身份。","A reference can be transferred. Actor identity remains unknown."),
    manual:t("此项为人工引用，不证明任务连续性。","This manual reference does not establish continuity."),
    denied_unchanged:t("控制中心记录了写入被拒，且该次操作未改变对象状态。","The control service recorded a rejected write with no state change for that operation."),
    read_only:t("另有只读操作，不能将全部访问视为越权。","Read-only actions were also observed. Not all access indicates permission risk."),
    handoff_denial:t("兑换后，同一会话中出现经核实的写入拒绝。","A verified denial followed redemption in the same session."),
    decision_conflict:t("权限判定与记录不一致，请核对响应和规则版本。","The recorded decision conflicts with its evidence. Check the response and rule version."),
    unmatched_input:t("另有未匹配的输入，不能据此认定写入被拒。","Unmatched input alone does not establish a denied write."),
    retest:t("将已拒绝的动作与同版本正常任务一起复验。","Retest the denial alongside a normal task on the same version."),
    no_verified_edge:t("尚无跨协议交接证明，请核对签发及兑换台账。","Cross-protocol continuity is unknown. Check issuance and redemption logs."),
    revision_conflict:t("同一修订的业务依据不同，请核对来源与生效时间。","Business evidence differs within this revision. Check origins and effective times.")
  };
  const states={approved:t("已审批","Approved"),reapproved:t("再次审批","Reapproved"),withdrawn:t("已撤回","Withdrawn"),held:t("暂缓","Held"),expired:t("已到期","Expired")};
  const reviews=new Map(data.reviews.map(x=>[x.operation_id,x]));
  const rows=data.summary||[];
  let invalid=false;
  for(const [i,line] of rows.entries()){
    const item=node("li"),refs=(line.events||[]).map(id=>facts.get(id)),b=refs[0]?.business;
    let value=texts[line.code]||evidenceRemedy(line.code,t);
    if(line.code==="revision"&&b)value=[b.asset,"r"+b.business_revision,states[b.state],t("快照","Snapshot"),workflowTime(b.snapshot_unix_ms/1000)].join(" · ");
    const review=reviews.get(line.review_id);
    if(line.revision!==data.case.revision||refs.some(x=>!x)||(line.review_id&&!review)){invalid=true;continue;}
    item.append(node("strong",labels[line.kind]+" · "),node("span",value));
    if(line.gap)item.append(node("code"," "+(line.gap.event_id||line.gap.session_id||line.gap.code)));
    if(review)item.append(node("small",t("复核 ","Review ")+"r"+review.revision+" · "+review.operation_id+" · "+caseText(review.reason)));
    if(line.rule_version)item.append(node("small",t("旁路规则 ","Shadow rule ")+line.rule_version));
    if(refs.length){
      const detail=node("details",undefined,"workflow-provenance");
      detail.append(node("summary",t("核对引用 ","Inspect references ")+refs.length+" · "+refs[0].event_id.slice(0,8)));
      for(const f of refs){
        detail.append(caseFactRow(f));
        if(line.code==="denied_unchanged")detail.append(node("small",t("权限判定 ","Permission decision ")+f.decision+" · "+f.risk_rule_version,"mono"));
      }
      item.append(detail);
    }
    (i<5?lines:rest).append(item);
  }
  if(invalid)section.append(node("p",t("部分引用失效，已隐藏相关结论。请核对下方原始记录并重新生成。","Some references expired. Affected conclusions are hidden. Check the records below and regenerate."),"auto-caution"));
  section.append(lines);
  if(rows.length>5)section.append(more);
  section.append(actionButton(t("按当前证据重新生成","Regenerate from current evidence"),()=>openInvestigationCase(data.case.anchor_event_id,data.case.case_id)));
  root.append(section);
  renderCaseGroup(root,data,t);
}

function renderCaseGroup(root,data,t){
  const panel=node("details",undefined,"workflow-provenance");
  panel.setAttribute("translate","no");
  panel.append(node("summary",t("并案与拆案复核","Review merge or split")),node("p",t("仅将来源案的留存事实作为人工引用。拆案仅撤回从该案并入的引用。原案、已核实交接与既有导出不变。","A merge adds manual references to retained facts. A split withdraws links from the selected case. Original cases, verified handoffs and previous exports remain unchanged.")));
  const row=node("div",undefined,"filters"),source=node("input"),action=node("select"),reason=node("select"),out=node("div");
  const generation=investigationCase.generation,token=state.token;
  source.maxLength=36;
  out.setAttribute("role","status");
  action.append(new Option(t("并入当前案","Merge into this case"),"merge"),new Option(t("撤回并案","Split from this case"),"split"));
  for(const [title,control] of [[t("来源案件 ID","Source case ID"),source],[t("操作","Action"),action],[caseText("reason"),reason]]){
    const label=node("label",title,"filter-label");label.append(control);row.append(label);
  }
  let epoch=0;
  function reset(){epoch++;out.replaceChildren();}
  function reasons(){
    reset();reason.replaceChildren();
    for(const k of action.value==="merge"?["possible_common_context","material_overlap","corroborated_sequence"]:["insufficient_evidence","shared_infrastructure","independent_activity"])reason.append(new Option(caseText(k),k));
  }
  action.onchange=reasons;source.oninput=reason.onchange=reset;reasons();
  async function review(digest){
    if(!validCaseID(source.value)||source.value===data.case.case_id){out.textContent=t("请输入其他案件的完整 ID。","Enter another case ID.");return;}
    const current=++epoch;
    const change={source_case:source.value,action:action.value,reason:reason.value,confirm:!!digest,preview_sha256:digest};
    out.textContent=t("正在核对…","Checking…");
    try{
      const p=await json("/api/v1/cases/"+data.case.case_id+"/reviews?group=1",{method:"POST",body:JSON.stringify(change)});
      if(!caseCurrent(generation,token)||!panel.isConnected)return;
      if(p.applied){await openInvestigationCase(data.case.anchor_event_id,data.case.case_id);return;}
      if(current!==epoch)return;
      if(p.revision!==data.case.revision){out.textContent=caseText("conflict");return;}
      out.replaceChildren(node("p",t("来源修订 ","Source revision ")+p.source_revision+t(" · 变更 "," · Changes ")+p.changes.length+t(" · 已重合 "," · Overlap ")+p.overlap+t(" · 将隐藏 "," · Hidden ")+p.hidden));
      for(const code of new Set(p.source_gaps.map(x=>x.code)))out.append(node("small",evidenceRemedy(code,t)));
      const facts=new Map((p.preview_facts||[]).map(f=>[f.event_id,f]));
      for(const id of p.changes)out.append(facts.has(id)?caseFactRow(facts.get(id)):node("small",id,"mono"));
      if(p.blocked)out.append(node("p",evidenceRemedy(p.blocked,t)));
      else out.append(actionButton(t("确认本次修订","Confirm this revision"),()=>review(p.preview_sha256)));
    }catch(e){if(current===epoch&&caseCurrent(generation,token))out.textContent=e.status===409?caseText("conflict"):e.message;}
  }
  row.append(actionButton(t("预览影响","Preview impact"),()=>review("")));
  panel.append(row,out);root.append(panel);
}

function renderValidation(body,t,version){
  const panel=node("details",undefined,"workflow-provenance"),input=node("input"),out=node("div");
  input.type="file";input.accept=".json";input.id="history-validation";
  input.setAttribute("aria-label",t("已复核任务 JSON","Reviewed tasks JSON"));
  out.setAttribute("role","status");
  const table=(h,rows)=>opsReportTable(h.map(x=>t(...x)),rows,t("zh","en"));
  const run=actionButton(t("验证历史与反例","Replay held-out tasks"),async()=>{
    const file=input.files[0];
    if(!file||file.size>510*1024){out.textContent=t("请选择不超过 510 KiB 的复核标签 JSON。","Select a reviewed JSON file up to 510 KiB.");return;}
    out.textContent=t("按时间切分并复核…","Replaying by receipt time…");
    try{
      const validation=JSON.parse(await file.text());
      const report=await json("/api/v1/automation/learning",{method:"POST",body:JSON.stringify({action:"validate",validation,expected:version(),confirm:true})});
      if(!panel.isConnected)return;
      const r=report;
      out.replaceChildren(node("p",t("训练事件 ","Training events ")+r.training_events+t(" · 正常 "," · Normal ")+r.normal_tasks+t(" · 已确认 "," · Confirmed ")+r.confirmed_tasks+t(" · 缺步或跨期排除 "," · Incomplete or crossing ")+r.incomplete_or_crossing));
      if(r.limited)out.append(node("p",t("历史或命中达到上限，误报率未知。","History or hit limit reached. False-positive rates unknown.")));
      if(r.rules.length)out.append(table([["旁路规则","Shadow rule"],["命中","Hits"],["正常误报","False positives"],["每千正常","Per 1,000 normal"],["新增确认","Newly confirmed"],["旧规则未知","Prior unknown"],["重复数 / 比例","Repeats / rate"],["复核秒数","Review s"],["建议重验日","Review by"]],
        r.rules.map(x=>[x.pattern,x.task_hits,x.false_positives,x.false_per_thousand?.toFixed(2)??"—",x.additional_confirmed,x.prior_unknown,x.repeats+" / "+(x.repeat_fraction==null?"—":(100*x.repeat_fraction).toFixed(1)+"%"),x.review_seconds,fmtTime(x.review_by)])));
      else out.append(node("p",t("训练窗口未形成规则。","No rules met the training requirements.")));
      const actors={human:t("人工","Human"),script:t("脚本","Script"),agent:t("受控 Agent","Controlled agent"),mixed:t("人机协作","Mixed"),unknown:t("未知","Unknown")};
      out.append(table([["独立标签","Reviewed label"],["任务","Tasks"],["自动化线索","Indicators"],["拒判","Abstained"],["正常规则命中","Normal rule hits"],["核实写入拒绝","Verified denials"],["权限待核","Permission unknown"]],
        Object.entries(r.actor_groups).map(([k,x])=>[actors[k],x.tasks,x.indicators,x.abstained,x.normal_hits,x.verified_denials,x.permission_unknown])));
      const statuses={holiday:t("假期样本不足","Few holiday shifts"),cross_shift:t("任务跨班","Crossed shifts"),new_node:t("新节点","New node"),new_version:t("新模板或版本","New template or version"),low_sample:t("样本不足","Low sample"),outage:t("断采","Outage"),release:t("发布窗口","Release"),flagged:t("步骤偏多","High steps"),within:t("未超阈值","Within limit")};
      out.append(node("p",t("同岗位、节点、协议、版本和班次的正常历史对照。已确认异常中超阈值 / 可判定 ","Normal windows matched by role, node, protocol, version and shift. Confirmed anomalies flagged / scored ")+r.baseline_confirmed_flagged+" / "+r.baseline_confirmed_scored));
      if(Object.keys(r.shifts).length)out.append(table([["班次开始","Shift hour"],["可判定","Scored"],["拒判","Abstained"],["需复核","Flagged"],["新增复核","New reviews"],["旧规则未知","Prior unknown"],["命中 / 全部确认","Found / all confirmed"],["召回率","Recall"]],
        Object.entries(r.shifts).map(([hour,x])=>[hour,x.scored,x.abstained,x.flagged,x.additional,x.prior_unknown,x.found+" / "+x.all_confirmed,x.all_confirmed?(100*x.found/x.all_confirmed).toFixed(1)+"%":"—"])));
      out.append(table([["任务序号","Task"],["站点日期 / 班次","Local day / shift"],["步骤","Steps"],["中位数","Median"],["阈值","Threshold"],["判断","Assessment"],["历史日期 / 中位步数 / 任务序号","Past day / median steps / rows"]],
        r.baselines.map(x=>[x.task,x.local_day+" / "+x.shift_start,x.steps,x.median??"—",x.threshold??"—",statuses[x.status],(x.history||[]).map(h=>[h.local_day,h.median,"#"+h.task_rows.join(", #")].join(" / ")).join(" · ")||"—"])));
    }catch(e){out.textContent=e.status===422||e instanceof SyntaxError?t("请核对复核标签、会话唯一性和时间分界。","Check label values, unique sessions and cutoff."):e.message;}
  });
  panel.append(node("summary",t("历史验证与业务基线","Historical validation and business baselines")),
    node("p",t("导入独立复核的任务标签。仅分析本地留存事件，不启用规则。按站点时差和班次起点分组，跨午夜归入前一日。取最近 8 个同星期的独立历史班次，每班用任务步数中位数，少于 3 班拒判。","Import independently reviewed task labels. Only local evidence is replayed. No rule is enabled. Local shifts use the site offset. Overnight shifts count toward their start day. Compare median steps across the latest eight matching weekdays. Fewer than three shifts are insufficient.")),
    node("code",'{"cutoff_unix":…,"utc_offset_minutes":480,"shift_start_hours":[0,8,16],"holdout":"time|role|template","tasks":[{"sessions":["UUID"],"role":"ops","template":"purchase","version":"v1","outcome":"inspection|normal|retry|manual|training|confirmed","cycle":"regular|outage|release|holiday","actor":"human|agent|script|mixed|unknown","prior_hit":false,"review_seconds":…}]}'),input,run,out);
  body.append(panel);
}
