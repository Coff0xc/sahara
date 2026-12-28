"use strict";

let topologyRequest = 0;
function clearNodeTopology() {
  topologyRequest++;
  $("node-topology-content").replaceChildren();
  $("node-topology-status").textContent = "";
}
async function loadNodeTopology() {
  const token = state.token, generation = ++topologyRequest;
  const current = () => state.tab === "nodes" && siteAdministrator() && token === state.token && generation === topologyRequest;
  const target = $("node-topology-content");
  target.replaceChildren();
  $("node-topology-status").textContent = "正在读取站点状态…";
  try {
    const result = await json("/api/v1/site-topology");
    if (!current()) return;
    const names = {ready:"自报告监听及策略就绪", reported:"已报告", degraded:"存在待核查服务", stale:"报告已过期", unknown:"等待当前登记凭据报告",
      revoked:"已撤销", disabled:"自报告未启用", empty:"尚无节点"};
    const reasons = {no_current_model_report:"缺少当前模型快照",awaiting_current_registration_heartbeat:"等待当前登记凭据上报", registration_revoked:"登记撤销", heartbeat_expired:"超过心跳时效", authenticated_heartbeat:"已认证的心跳", reported_listener_ready:"节点报告监听就绪", reported_listener_unavailable:"节点报告监听未就绪", reported_disabled:"节点报告未启用", reported_enabled:"节点报告已启用", no_current_protocol_report:"缺少当前协议快照"};
    const policyStates = {matched:"策略匹配", mismatched:"与期望策略不同", incomplete_or_mismatched:"设备回执未完全匹配",
      not_reported:"尚无设备策略回执", cached:"使用保守缓存", paused:"关闭策略执行", expired:"策略已过期", stale:"策略回执已过期"};
    const accountStates = {active:"有效", expired:"已过期", revoked:"已撤销", not_yet_valid:"尚未生效"};
    $("node-topology-status").textContent = `当前控制中心 · ${fmtTime(result.generated_at)} · 状态依据已认证的节点报告`;
    for (const site of result.sites) {
      const siteHeading = node("h3", `当前站点 · ${names[site.state] || site.state}`);
      target.append(siteHeading);
      for (const item of site.nodes) {
        const group = node("details", undefined, "panel");
        group.append(node("summary", `${item.label} (${item.id}) · ${names[item.state]} · 登记版本 ${item.registration_version}`));
        const policy = item.desired_policy;
        group.append(node("p", `中心期望策略 #${policy.version} · ${labels[policy.mode] || policy.mode} · ${policy.expires_at ? "有效期至 " + fmtTime(policy.expires_at) : "未设有效期"} · ${policyStates[item.policy_report] || item.policy_report}`));
        const serviceList = node("ul");
        for (const service of item.services) {
          const entry = node("li", `${service.name.toUpperCase()}：${(service.state === "ready" ? "自报告监听就绪" : names[service.state] || service.state)} · ${reasons[service.reason] || service.reason}${service.reported_at ? " · " + fmtTime(service.reported_at) : ""}`);
          if (service.policy_status) entry.append(node("small", policyStates[service.policy_status] || service.policy_status));
          if (service.policy_receipt) {
            const actual = service.policy_receipt.policy;
            entry.append(node("small", `实际策略 #${actual.version} · ${labels[actual.mode] || actual.mode} · ${actual.expires_at ? "有效期至 " + fmtTime(actual.expires_at) : "未设有效期"}`));
          }
          serviceList.append(entry);
        }
        group.append(serviceList);
        for (const scenario of item.scenarios) {
          group.append(node("p", `场景 ${scenario.scenario_id} · 期望版本 #${scenario.desired_revision} · 节点报告 ${scenario.reported_revision ? "#" + scenario.reported_revision : "尚无"} · ${scenarioLifecycleLabel(scenario)}`));
        }
        const status = {verified:"审计已核验",current_version_unconfirmed:"未确认当前版本",unknown:"缺少依据"};
        group.append(node("h3","设备生命周期 · " + (status[item.lifecycle_status] || "未知")));
        if (item.lifecycle?.length) group.append(opsReportTable(["时间","操作","执行人","版本","批次","归档摘要"],
          item.lifecycle.map(e=>[fmtTime(e.created),e.action,e.actor || "—",e.version ?? "—",e.batch_id || "—",e.archive_sha256 || "—"])));
        group.append(actionButton("查看该节点的审计记录", () => {
          $("audit-filter").reset();
          $("audit-node_id").value=item.id;
          return openTab("audit");
        }));
        target.append(group);
      }
    }
    target.append(node("h3", "设备登记回执"));
    if (result.fleet_enrollments_audit_verified) {
      const statusLabels = {awaiting_activation:"待激活核对", activated:"已有激活回执", expired:"登记批次已过期"};
      for (const receipt of result.fleet_enrollments) {
        target.append(node("p", `批次 ${receipt.batch_id} · ${statusLabels[receipt.state] || receipt.state} · ${receipt.node_ids.join("、")} · 首次安装截止 ${fmtTime(receipt.expires_at)}${receipt.installation_expired ? "（已过期）" : ""}${receipt.prepared_by ? " · 准备人 " + receipt.prepared_by : ""}${receipt.activated_at ? " · 激活回执 " + fmtTime(receipt.activated_at) : ""}${receipt.activated_by ? " · 激活人 " + receipt.activated_by : ""}`));
      }
      if (!result.fleet_enrollments.length) target.append(node("p", "尚无批次准备记录。"));
    } else {
      target.append(node("p", "未能验证批次审核记录的完整性。"));
    }
    target.append(node("h3", "访问治理"));
    target.append(node("p", `组织登录${result.operator_sso_required ? "必需" : "未强制"} · 服务账号 ${result.service_accounts.length} 个`));
    const accounts = node("ul");
    for (const account of result.service_accounts) {
      accounts.append(node("li", `${account.id} · ${account.role} · ${accountStates[account.status] || account.status} · 有效期至 ${fmtTime(account.expires_at)}`));
    }
    target.append(accounts, actionButton("管理审计记录", () => openTab("audit")));
  } catch (error) {
    if (current()) $("node-topology-status").textContent = `站点状态不可用：${error.message}`;
  }
}
