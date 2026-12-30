"use strict";

// Use the server's assignment delta. Keep the last published rollback separate
// from the operator's current (possibly rejected) proposal.
const swarmDiff = (() => {
  const t = consoleText;
  const conflicts = {
    receipt_missing:["缺少当前版本成功回执，请核对节点部署。","Check the node's acknowledgement for this revision."],
    scope_unconfirmed:["同域证据缺失或过期，请核对双方账本回执。","Check both ledger receipts. Shared scope is unconfirmed or expired."],
    ambiguous_source:["上游来源不唯一，请在画布核对重复分配。","Multiple upstream sources. Check duplicate assignments on the canvas."],
    insufficient_capacity:["槽位或新增上限不足，请微调上限或释放容量。","Check the new instance limit and available slots."],
    preflight_failed:["预检冲突，请核对节点、业务绑定和修订。","Check nodes, workflow bindings and revision."]
  };
  function index(cards) {
    return new Map((cards||[]).map(c=>[c.node,new Set(c.services)]));
  }

  // A successful expansion can add services without adding a single node.
  // Check that the reviewed delta accounts for the entire proposed plan.
  function valid(p,current) {
    if (!p.diff) return p.added>0 && p.added_services>0;
    const additions = p.diff.additions;
    if (!Array.isArray(additions) || !additions.length || additions.length!==p.changed_nodes) return false;
    const expected = index(current), seen = new Set();
    let added = 0, count = 0;
    for (const item of additions) {
      if (seen.has(item.node) || !!item.existing!==expected.has(item.node) || !item.services?.length) return false;
      seen.add(item.node);
      if (!item.existing) {
        added++;
        expected.set(item.node,new Set());
      }
      const ids = expected.get(item.node);
      for (const id of item.services) {
        if (ids.has(id)) return false;
        ids.add(id);
        count++;
      }
    }
    if (added!==p.added || count!==p.added_services || expected.size!==p.cards.length) return false;
    for (const card of p.cards) {
      const ids = expected.get(card.node);
      if (ids?.size!==card.services.length || !card.services.every(id=>ids.delete(id))) return false;
      expected.delete(card.node);
    }
    return expected.size===0;
  }

  function render(v,plan,states) {
    const {diff} = plan, fragment = document.createDocumentFragment();
    if (!diff) return fragment;
    const site = v.ctx.data, current = index(site.plan.cards);
    const names = new Map(site.catalog.map(s=>[s.id,t(s.zh,s.en)]));
    const name = id => names.get(id)||id;
    const section = (title,open) => {
      const detail = node("details",undefined,"sap-diff");
      detail.open = open;
      detail.append(node("summary",title));
      fragment.append(detail);
      return detail;
    };
    function changes(rows,rollback) {
      const count = rows.reduce((n,r)=>n+r.services.length,0);
      const title = rollback ? t("回退将撤销","Rollback removes") :
        diff.mode==="expand" ? t("补齐已有业务链","Extend existing chains") : t("本次新增","Proposed additions");
      const detail = section(title+" · "+rows.length+t(" 个节点 / "," nodes / ")+count+t(" 个实例"," instances"),
        rollback?v.confirm:diff.mode==="expand");
      const list = node("div",undefined,"sap-changes");
      for (const r of rows) {
        const line = node("div"), before = current.get(r.node)?.size || 0;
        const after = before + (rollback?-1:1)*r.services.length;
        const kind = rollback ? (r.existing?t("保留原分配","Keep prior services"):t("取消分配","Unassign")) :
          (r.existing?t("原节点追加","Expand"):t("新增分配","Assign"));
        line.append(node("strong",r.node),node("small",kind+" · "+before+" → "+after),
          node("span",(rollback?"− ":"+ ")+r.services.map(name).join(" · "),rollback?"sap-error":"sap-result"));
        list.append(line);
      }
      detail.append(list);
    }
    if (diff.rollback?.length && plan.rollback_available) changes(diff.rollback,true);
    if (v.confirm) return fragment;
    if (diff.conflicts?.length) {
      const detail = section(t("预检问题","Preflight issues")+" · "+diff.conflicts.length,!plan.ok);
      const list = node("div",undefined,"sap-changes");
      for (const issue of diff.conflicts) {
        const line = node("div");
        const reason = Object.hasOwn(conflicts,issue.reason)?conflicts[issue.reason]:
          Object.hasOwn(states,issue.reason)?states[issue.reason]:conflicts.preflight_failed;
        line.append(node("strong",issue.node||t("全站","Site")),node("small",name(issue.service)||"—"),node("span",t(...reason)));
        list.append(line);
      }
      detail.append(list);
    }
    if (plan.ok && diff.additions?.length) changes(diff.additions,false);
    if (diff.chains?.length) {
      const detail = section(t("关联业务链","Linked chains")+" · "+diff.chains.length,false);
      for (const chain of diff.chains) detail.append(node("p",chain.map(name).join(" → ")));
    }
    return fragment;
  }
  return {valid,render};
})();
