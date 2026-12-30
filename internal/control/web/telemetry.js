"use strict";

const telemetry = (() => {
  const panel = $("ops-telemetry"), form = $("telemetry-query"), output = $("telemetry-result");
  const comparison = $("telemetry-sites"), files = $("telemetry-files");
  const base = "/api/v1/telemetry";
  const t=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  let version = 0, comparisonVersion = 0, displayedLevels = null;
  const active = () => state.token && siteAdministrator() && state.tab === "ops-report" && panel.open;
  function clear() {
    version++;
    comparisonVersion++;
    displayedLevels = null;
    panel.open = false;
    form.reset();
    files.value = "";
    output.replaceChildren();
    comparison.replaceChildren();
  }
  function distribution(name, groups) {
    return opsReportTable([name, "记录", "交互", "SSH 关闭", "证据有缺口", "缺少采集内容", "迟到"],
      Object.entries(groups).map(([key,g]) => [key, g.records, g.interactions, g.ssh_lifecycle, g.events_with_evidence_gaps, g.capture_unavailable, g.late]));
  }
  function serviceLevels(levels) {
    const section = node("details");
    section.id = "telemetry-service-levels";
    section.setAttribute("translate", "no");
    const unknown = t("未知", "Unknown");
    const ratio = value => value == null ? unknown : new Intl.NumberFormat(document.documentElement.lang, {style:"percent", maximumFractionDigits:4}).format(value);
    const states = {
      unconfigured:t("尚未配置目标", "Objective not configured"),
      insufficient_coverage:t("时间覆盖不足", "Incomplete time coverage"),
      no_eligible_attempts:t("无适用请求", "No eligible requests")
    };
    const row = (label, level) => {
      const budget = level.error_budget;
      return [label,level.successful_attempts_observed,level.eligible_attempts_observed,
        level.excluded_policy_or_validation_refusals_observed,ratio(level.observed_success_ratio),
        level.objective_basis_points ? ratio(level.objective_basis_points/10000) : unknown,
        budget ? t(budget.objective_met ? "达标" : "未达标", budget.objective_met ? "Met" : "Not met") : states[level.objective_state] || unknown,
        budget ? `${budget.consumed_failed_attempts} / ${budget.allowed_failed_attempts}` : unknown,
        budget ? budget.remaining_failed_attempts : unknown];
    };
    section.append(node("summary",t("事件接纳服务水平", "Event ingress service levels")),
      node("p",t("站点交互请求，按完成时间统计，包括合法重试、容量及副本失败。验证、策略和冲突拒绝不计入服务错误预算。", "Site interaction requests are counted by completion time, including legitimate retries, capacity and replica failures. Validation, policy and conflict refusals are excluded from service error budgets.")),
      node("p",t("比率仅反映实际观测请求；目标仅在完整时间窗口中评估。处理完成指接纳后未记录服务器处理错误，客户端收到响应的情况未知。", "Ratios describe observed requests. Objectives are evaluated only for complete windows. Handler completion means no recorded server-side handling error after admission; client receipt is unknown.")),
      opsReportTable([t("指标", "Indicator"),t("成功", "Successful"),t("适用请求", "Eligible attempts"),t("排除拒绝", "Excluded refusals"),t("观测成功率", "Observed success ratio"),t("目标", "Objective"),t("评估结果", "Evaluation"),t("错误消耗 / 预算", "Failures / budget"),t("剩余错误预算", "Remaining failures")],[
        row(t("事件接纳或幂等重试", "Admission or idempotent replay"),levels.event_admission),
        row(t("服务端接纳后处理完成", "Server handler completion after admission"),levels.handler_completion_after_admission)
      ],document.documentElement.lang.startsWith("en") ? "en" : "zh"));
    const invalid = levels.event_admission.invalid_receipts_observed;
    if (invalid > 0) section.append(node("p",t("无法分类的回执已排除，目标无法核对。无效回执数 ", "Unclassifiable receipts are excluded and the objective cannot be verified. Invalid receipts ")+invalid,"error"));
    return section;
  }
  window.addEventListener("sahara:language", () => {
    const previous = output.querySelector("#telemetry-service-levels");
    if (!active() || !displayedLevels || !previous) return;
    const translated = serviceLevels(displayedLevels);
    translated.open = previous.open;
    previous.replaceWith(translated);
  });
  function render(data, query) {
    const {ingress:m, queues:q} = data.stages;
    const scope = {partial:"仅覆盖部分时间", complete:"覆盖所选时间", unavailable:"此时段无计数样本"};
    const review = node("details");
    review.append(node("summary", "节点、任务与重复记录"), distribution("节点", data.by_node), distribution("任务", data.by_task_family));
    if (data.repeated_low_risk_groups?.length) {
      review.append(opsReportTable(["节点","协议","低风险动作","记录","首序号","末序号"],
        data.repeated_low_risk_groups.map(g => [g.node_id,g.protocol,g.action,g.records,g.first_sequence,g.last_sequence])),
        node("p", "汇总保留原记录。未展示分组 " + data.omitted_groups + " 个。"));
    }
    const trend = node("details");
    const peak = Math.max(1,...data.series.map(i => i.totals.records));
    trend.append(node("summary", "分时趋势 · " + data.timezone));
    const date = new Intl.DateTimeFormat("zh-CN", {timeZone:data.timezone, month:"2-digit", day:"2-digit", hour:"2-digit", minute:"2-digit", timeZoneName:"shortOffset"});
    for (const bin of data.series) {
      const line = node("p"), bar = node("progress");
      bar.max = peak;
      bar.value = bin.totals.records;
      bar.setAttribute("aria-label", "相对峰值记录数");
      line.append(date.format(new Date(bin.start)) + " ",bar, bin.state === "observed" ? " " + num(bar.value) + " 条" : " 未观测到留存记录");
      trend.append(line);
    }
    output.replaceChildren(node("h3","全站请求完成情况 · " + scope[m.coverage]),
      node("p", "接收记录从 " + m.tracked_since + " 开始，覆盖全站，不受节点和协议筛选影响。重试可能跨窗口。"));
    output.append(node("p", "已持久化回执 " + (m.persisted_receipts ?? "未知") + " · 覆盖缺口 " +
      (m.coverage_gaps ?? "未知") + " · 批次写入失败 " + (m.batch_write_failures ?? "未知")));
    if (m.coverage !== "unavailable") output.append(opsReportTable(["收到","新增接纳","重复","拒收","失败","确认","其中容量拒收","其中副本拒收"],
      [[m.received,m.accepted,m.duplicates,m.refused,m.failed,m.acknowledged,m.capacity_refusals,m.replica_refusals]]));
    displayedLevels = data.stages.ingress_service_levels || null;
    if (displayedLevels) output.append(serviceLevels(displayedLevels));
    output.append(node("p", "最新队列心跳 · 有效 " + q.fresh + " · 过期 " + q.stale + " · 未知 " + q.unknown + " · 已知待发 " + q.pending),
      node("h3", "窗口内可查记录 " + num(data.totals.records) + " 条"),
      node("p", "站点流 " + data.site_id + " · 当前流不可查序号 " + num(data.unavailable_sequences), "muted"),
      node("p", "现存审计记载清理交互 " + num(data.pruned_interactions) + " 条，其中带归档摘要 " + num(data.archive_backed_pruned_interactions) +
        " 条。审计可能包含迁移前的清理，无法逐项对应当前流的缺口。", "muted"),
      distribution("协议",data.by_protocol),trend,review,
      actionButton("下载本站摘要", () => download("summary")));
    async function download(view) {
      const seq = version;
      const blob = await (await api(base + "?" + query + "&view=" + view)).blob();
      if (version !== seq || !active()) return;
      const link = node("a");
      link.download = view === "signed" ? data.site_id + ".site.json" : "site-" + data.site_id + ".json";
      link.href = URL.createObjectURL(blob);
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(link.href),1500);
    }
    if (!query.has("node_id")) output.append(actionButton("下载签名摘要", () => download("signed")));
    else output.append(node("p","签名摘要需清空节点筛选后重新查询。","muted"));
  }
  async function load() {
    const seq = ++version;
    displayedLevels = null;
    const query = new URLSearchParams(new FormData(form));
    for (const field of ["node_id","protocol","task_family","evidence"]) if (!query.get(field)) query.delete(field);
    for (const field of ["from","until"]) query.set(field, new Date(query.get(field) + "Z").toISOString());
    output.textContent = "正在核对…";
    try {
      const data = await json(base + "?" + query);
      if (seq === version && active()) render(data, query);
    } catch (error) {
      if (seq === version && active()) output.textContent = error.status === 422 ? "请核对时区、协议、节点与时间范围。按小时最多 31 天，按天最多 91 天。" : error.message;
    }
  }
  panel.addEventListener("toggle", () => {
    if (!panel.open) return clear();
    if (!active()) return;
    const until = Math.floor(Date.now()/60000)*60000;
    form.elements.until.value = new Date(until).toISOString().slice(0,16);
    form.elements.from.value = new Date(until - 86400000).toISOString().slice(0,16);
    load();
  });
  form.addEventListener("submit", event => {event.preventDefault(); load();});
  onTask($("telemetry-compare"), "click", () => compareSites([...files.files]));
  files.addEventListener("change",()=>{comparisonVersion++;comparison.replaceChildren();});
  async function compareSites(sources) {
    const seq = ++comparisonVersion;
    if (sources.length < 2 || sources.length > 32 || sources.reduce((n,f) => n+f.size,0) > 512*1024) {
      comparison.textContent = t("请选择 2 至 32 份摘要，总计不超过 512 KiB。","Select 2–32 summaries up to 512 KiB in total.");
      return;
    }
    comparison.textContent = t("正在核对摘要…","Checking summaries…");
    try {
      const sites = await Promise.all(sources.map(async f => JSON.parse(await f.text())));
      if (seq !== comparisonVersion || !active()) return;
      const signed = sites.some(s => s?.signature || s?.summary);
      if(signed&&!sites.every(s=>s?.signature&&s?.summary)){
        comparison.textContent=t("不能混合签名与普通摘要。请选择同一种来源格式。","Choose either signed or unsigned summaries for this comparison.");
        return;
      }
      const body = signed ? {signed_sites:sites} : {sites};
      const data = await json(base + "/aggregate", {method:"POST",body:JSON.stringify(body)});
      if (seq !== comparisonVersion || !active()) return;
      comparison.replaceChildren(node("p", t("同窗记录合计 ","Records in shared window ")+num(data.totals.records)+(signed?t(" · 已按登记公钥核验"," · Verified against registered keys"):t(" · 来源由操作者提供"," · Operator supplied, unverified"))),
        distribution(t("站点流","Site stream"),data.by_site), distribution(t("协议","Protocol"),data.by_protocol));
      if (data.scope === "verified_pinned_streams") {
        const counts = entries => Object.entries(entries || {}).map(([k,v]) => k + " " + v).join(" · ") || t("无记录","None");
        const v=data.verification;
        if(v){
          const notice=node("p",[
            t("独立来源 ","Independent sources ")+v.independent_sites+" / "+files.files.length,
            t("运维快照过期 ","Stale operations ")+v.stale_operations,t("时钟略快 ","Clock ahead ")+v.ahead_operations,
            t("无窗口记录 ","No window records ")+v.sites_without_window_records,t("全流有缺口 ","Stream gaps ")+v.sites_with_stream_gaps
          ].join(" · "));
          notice.id="telemetry-trust-summary";
          comparison.prepend(notice,node("small",t("核对时间 ","Verified at ")+v.as_of+" · "+data.from+" → "+data.until+" · "+
            [data.timezone,data.bucket,data.protocol,data.task_family,data.evidence].filter(Boolean).join(" · ")),
            node("p",t("仅计入当前比对的独立来源。运维快照满 90 秒标为过期，历史窗口内记录仍计入。全流缺口无法定位到具体时段。","Only the compared independent sources contribute. Operations snapshots age out after 90 seconds, while historical window totals are retained. Stream gaps cannot be assigned to a specific window."),"muted"));
        }
        comparison.append(distribution(t("任务","Task family"),data.by_task_family));
        for (const [id, op] of Object.entries(data.operations)) {
          const site = node("details");
          site.append(node("summary",id + " · " + op.generated_at + (data.stale_by_site[id] ? t(" · 快照已过期"," · Stale snapshot") : t(" · 快照在时限内"," · Current snapshot"))),
            node("p",t("来源摘要 ","Source digest ") + data.sha256_by_site[id],"mono"),
            opsReportTable([t("项目","Metric"),t("签名时状态","State at signing")],[
              [t("节点","Nodes"),counts(op.nodes)],[t("策略","Policies"),counts(op.policies)],[t("场景","Scenarios"),counts(op.scenarios)],
              ...coverageRows(data.coverage_by_site[id]),
              [t("服务账号","Service accounts"),counts(op.service_accounts)],[t("强制组织登录","SSO required"),op.operator_sso_required ? t("是","Yes") : t("否","No")],
              ...Object.entries(op.services).map(([name,states]) => [name,counts(states)])]));
          comparison.append(site);
        }
      }
    } catch (error) {
      if (seq !== comparisonVersion || !active()) return;
      if(error.telemetry){explain(error.telemetry,sources);return;}
      comparison.textContent = error instanceof SyntaxError || error.status === 422 ? t("请检查文件格式、站点授权、重复来源、签名、时间范围和计数。","Check file format, authorization, duplicate sources, signatures, time ranges and counts.") : error.message;
    }
  }
  function explain(issue,sources){
    const reasons={
      source_count:["需 2 至 32 份摘要。","Use 2–32 summaries."],
      unverified_source:["来源、签名或摘要未通过整体核验。请在原站重新导出。","Source, signature or summary verification failed. Export again at the originating sites."],
      authorization_expired:["来源授权已到期。请先由站点管理员独立确认有效授权。","Source authorization expired. Have site administrators confirm current authorization."],
      clock_ahead:["生成时间超前超过 60 秒。请检查原站时钟。","Generated more than 60 seconds ahead. Check the source clock."],
      duplicate_snapshot:["重复导入同一快照。","The same snapshot was selected twice."],
      same_stream:["同一站点流有多份快照。","Multiple snapshots refer to the same stream."],
      shared_lineage:["来源属于同一恢复链，不能重复计数。","These sources share a recovery lineage and cannot be counted independently."],
      shared_signer:["来源使用相同签名身份，无法确认独立性。","The sources share a signing identity. Independence is unconfirmed."],
      incompatible_scope:["统计口径不同，请按相同窗口和筛选重新导出。","Use identical windows and filters for both exports."],
      incompatible_totals:["窗口或合计不符合汇总条件。","The window or totals cannot be aggregated."]
    };
    const fields={from:["开始","Start"],until:["结束","End"],timezone:["时区","Time zone"],bucket:["粒度","Bucket"],protocol:["协议","Protocol"],task_family:["任务","Task"],evidence:["证据","Evidence"]};
    const row=node("p",t("整批未计入。","No sources were counted. ")+t(...(reasons[issue.reason]||reasons.unverified_source)),"error");
    row.id="telemetry-rejection";row.setAttribute("role","alert");comparison.replaceChildren(row);
    const differences=(issue.fields||[]).filter(k=>fields[k]).map(k=>t(...fields[k]));
    if(differences.length)comparison.append(node("p",t("差异字段 ","Differing fields ")+differences.join(" · ")));
    for(const n of [issue.compared_with,issue.entry]){
      if(!Number.isInteger(n)||!sources[n-1])continue;
      const entry=node("p","#"+n+" · "+sources[n-1].name);
      if(sources.length>2)entry.append(actionButton(t("排除此份并重新核对","Exclude this file and recheck"),()=>compareSites(sources.filter((_,i)=>i!==n-1))));
      comparison.append(entry);
    }
  }
  function coverageRows(x){
    return [[t("统计窗口","Reporting window"),x.from+" → "+x.until],
      [t("签名年龄 / 授权到期","Signature age / pin expiry"),x.age_seconds+" s · "+x.trust_expires],
      [t("时钟超前 / 窗口结束至签名","Clock ahead / window end to signature"),x.clock_ahead_seconds+" s · "+x.window_end_to_signature_seconds+" s"],
      [t("窗口内记录","Records in window"),x.window_records],
      [t("SSH 关闭含观测时间 / 缺时间","Timed / untimed SSH closures"),x.timed_closures+" / "+x.untimed_closures],
      [t("独立来源 · 全流留存 / 水位","Distinct lineage · retained / stream watermark"),x.stream_retained+" / "+x.stream_high],
      [t("全流不可用序号","Unavailable stream offsets"),x.stream_missing]];
  }
  return {clear};
})();
