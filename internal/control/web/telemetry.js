"use strict";

const telemetry = (() => {
  const panel = $("ops-telemetry"), form = $("telemetry-query"), output = $("telemetry-result");
  const comparison = $("telemetry-sites"), files = $("telemetry-files");
  const base = "/api/v1/telemetry";
  let version = 0, comparisonVersion = 0;
  const active = () => state.token && siteAdministrator() && state.tab === "ops-report" && panel.open;
  function clear() {
    version++;
    comparisonVersion++;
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
  $("telemetry-compare").addEventListener("click", async () => {
    const seq = ++comparisonVersion;
    const sources = [...files.files];
    if (sources.length < 2 || sources.length > 32 || sources.reduce((n,f) => n+f.size,0) > 512*1024) {
      comparison.textContent = "请选择 2 至 32 份摘要，总计不超过 512 KiB。";
      return;
    }
    comparison.textContent = "正在核对摘要…";
    try {
      const sites = await Promise.all(sources.map(async f => JSON.parse(await f.text())));
      if (seq !== comparisonVersion || !active()) return;
      const signed = sites.some(s => s?.signature || s?.summary);
      const body = signed ? {signed_sites:sites} : {sites};
      const data = await json(base + "/aggregate", {method:"POST",body:JSON.stringify(body)});
      if (seq !== comparisonVersion || !active()) return;
      comparison.replaceChildren(node("p", "同窗记录合计 " + num(data.totals.records) + (signed ? " · 已按登记公钥核验" : " · 来源由操作者提供")),
        distribution("站点流",data.by_site), distribution("协议",data.by_protocol));
      if (data.scope === "verified_pinned_streams") {
        const counts = entries => Object.entries(entries || {}).map(([k,v]) => k + " " + v).join(" · ") || "无记录";
        comparison.append(distribution("任务",data.by_task_family));
        for (const [id, op] of Object.entries(data.operations)) {
          const site = node("details");
          site.append(node("summary",id + " · " + op.generated_at + (data.stale_by_site[id] ? " · 快照已过期" : " · 快照在时限内")),
            node("p","来源摘要 " + data.sha256_by_site[id],"mono"),
            opsReportTable(["项目","签名时状态"],[
              ["节点",counts(op.nodes)],["策略",counts(op.policies)],["场景",counts(op.scenarios)],
              ["服务账号",counts(op.service_accounts)],["强制组织登录",op.operator_sso_required ? "是" : "否"],
              ...Object.entries(op.services).map(([name,states]) => [name,counts(states)])]));
          comparison.append(site);
        }
      }
    } catch (error) {
      if (seq !== comparisonVersion || !active()) return;
      comparison.textContent = error instanceof SyntaxError || error.status === 422 ? "请检查文件格式、站点授权、重复来源、签名、时间范围和计数。" : error.message;
    }
  });
  return {clear};
})();
