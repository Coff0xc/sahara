"use strict";

// Render only relationships from the case snapshot. Vertical position and
// adjacent rows never imply an edge. Manual links are case-to-event, not
// event-to-event, even when the case has a retained anchor.
function renderCaseGraph(root, data) {
  const zh = timeline.language === "zh";
  const word = (cn, en) => zh ? cn : en;
  const names = {
    all:word("全部关系", "All rows"), verified:caseText("verified"), fact:caseText("facts"),
    manual:caseText("related"), gap:caseText("gaps")
  };
  const factLabel = fact => [fact.protocol.toUpperCase(), "#" + fact.sequence, fact.action, fact.event_id,
    word("会话", "Session") + " " + fact.session_id].join(" · ");
  const short = id => id.slice(0, 8);
  const factBox = fact => ({
    title: fact.protocol.toUpperCase() + " #" + fact.sequence, code:short(fact.event_id), text:factLabel(fact),
    fact, anchor:fact.event_id === data.case.anchor_event_id
  });
  const caseBox = {title:word("案件", "Case"), code:short(data.case.case_id), text:data.case.case_id};
  const facts = new Map(data.facts.map(fact => [fact.event_id, fact]));
  const verified = [];
  const connected = new Set();
  for (const edge of data.verified_handoffs) {
    const origin = facts.get(edge.origin_event_id), destination = facts.get(edge.destination_event_id);
    if (!origin || !destination) continue;
    verified.push({kind:"verified", left:factBox(origin), right:factBox(destination)});
    connected.add(origin.event_id);
    connected.add(destination.event_id);
  }
  const retained = data.facts.map(fact => ({kind:"fact",left:factBox(fact)}));
  const manual = data.reviewed_related_facts.map(fact => ({kind:"manual",left:caseBox,right:factBox(fact)}));
  const gaps = data.gaps.map((gap, i) => {
    const reference = gap.event_id || gap.session_id;
    const left = facts.has(gap.event_id) ? factBox(facts.get(gap.event_id)) :
      reference ? {title:gap.event_id ? word("事件引用","Event ref") : word("会话引用","Session ref"),code:short(reference),text:reference} : caseBox;
    return {kind:"gap", gap, left, right:{title:word("缺口 ","Gap ") + (i + 1),code:"!",text:caseText(gap.code)}};
  });
  const all = [...verified, ...manual, ...gaps, ...retained.filter((_, i) => !connected.has(data.facts[i].event_id))];
  const groups = {all, verified, fact:retained, manual, gap:gaps};
  const section = node("section");
  section.id = "case-graph";
  const title = node("h4",word("案件关系图","Case relationships"));
  section.append(title, node("p",word(
    "方框为留存事实或明确引用，★ 为锚点。实线箭头表示已验证交接，虚线表示人工关联，点线标记证据缺口。每行独立，不能凭图判断行为人身份。",
    "Boxes show retained facts or labeled references. ★ marks the anchor. Arrows show verified handoffs, dashed lines show manual links and dots mark gaps. Each row is independent. No actor identity is inferred."
  ),"capability-note"));
  const legend = node("div", undefined, "workflow-badges");
  for (const [kind, style] of [["fact","unknown"],["verified","low"],["manual","medium"],["gap","high"]]) {
    legend.append(node("span", names[kind] + " " + groups[kind].length, "workflow-badge workflow-risk-" + style));
  }
  const select = node("select");
  select.setAttribute("aria-label", word("选择关系类型","Choose relationship type"));
  for (const [code, group] of Object.entries(groups)) {
    if (code === "all" || group.length) select.append(new Option(names[code],code));
  }
  const figure = node("div", undefined, "table-scroll");
  figure.setAttribute("role","region");
  figure.setAttribute("aria-label", word("关系图，可横向滚动","Relationship diagram, horizontally scrollable"));
  figure.tabIndex = 0;
  const alternative = node("details", undefined, "workflow-provenance");
  const text = node("ol");
  alternative.append(node("summary",word("本页文字说明与完整编号","Text view and full references for this page")),text);
  const pages = node("div", undefined, "pagination operations-actions");
  const search=node("input"), detail=node("div",undefined,"workflow-provenance");
  search.type="search";
  search.placeholder=word("筛选对象、会话、事件","Filter object, session or event");
  search.setAttribute("aria-label",search.placeholder);
  detail.setAttribute("role","status");
  section.append(legend, select, search, figure, detail, alternative, pages);
  function inspect(row) {
    detail.replaceChildren(node("strong",names[row.kind]+" · r"+data.case.revision));
    const endpoints=[row.left.fact,row.right?.fact].filter(Boolean);
    for(const fact of endpoints){
      detail.append(caseFactRow(fact));
      if(fact.business)detail.append(actionButton(word("查看同一对象","Filter by object"),()=>{search.value=fact.business.asset;draw(0);}));
      detail.append(actionButton(word("查看会话时间线","View session timeline"),()=>openWorkflowTimeline(fact.session_id)));
    }
    if(row.gap)detail.append(node("p",typeof evidenceRemedy==="function"?evidenceRemedy(row.gap.code,word):caseText(row.gap.code)));
    if(row.kind==="manual")detail.append(node("p",word("撤回会从当前案卷移除此引用。影子规则只采用核实事实，原始案件与历史导出保留。","Withdrawal removes this reference from the case. Shadow rules use verified facts only. Original cases and historical exports remain intact.")));
    const counters=new Set();
    for(const rule of data.shadow_findings){
      if(endpoints.some(f=>rule.supporting_events.includes(f.event_id)))for(const id of rule.counterexample_events)counters.add(id);
    }
    if(counters.size){
      const list=node("details");list.append(node("summary",word("反例","Counterexamples")+" · "+counters.size));
      for(const id of counters)if(facts.has(id))list.append(caseFactRow(facts.get(id)));
      detail.append(list);
    }
  }
  root.append(section);
  function draw(offset) {
    detail.replaceChildren();
    const q=search.value.trim().toLowerCase();
    const group=groups[select.value].filter(row=>!q||[row.left,row.right].some(x=>x&&(x.text+" "+(x.fact?.business?.asset||"")).toLowerCase().includes(q)));
    const rows=group.slice(offset,offset+6);
    figure.replaceChildren();
    text.replaceChildren();
    const ns = "http://www.w3.org/2000/svg";
    function append(parent, tag, attributes, value) {
      const element = document.createElementNS(ns,tag);
      for (const [name, attr] of Object.entries(attributes)) element.setAttribute(name, String(attr));
      if (value !== undefined) element.textContent = value;
      parent.append(element);
      return element;
    }
    const width = Math.max(292,Math.min(740,figure.clientWidth || 580)), gap = width < 480 ? 50 : 114;
    const boxWidth = (width-gap-8)/2, rightX = width-boxWidth-4;
    const svg = append(figure,"svg",{width,height:rows.length * 59 + 4,role:"group","aria-label":names[select.value]});
    function box(x, y, item, color, size) {
      const row=rows[(y-5)/59];
      const g=append(svg,"g",{role:"button",tabindex:0,"aria-label":names[row.kind]+" · "+item.text});
      g.addEventListener("click",()=>inspect(row));
      g.addEventListener("keydown",e=>{if(e.key==="Enter"||e.key===" "){e.preventDefault();inspect(row);}});
      append(g,"title",{},item.text);
      append(g,"rect",{x,y,width:size,height:48,rx:6,fill:"#f8fafc",stroke:color,"stroke-width":1.5});
      const style = {x:x+size/2,"text-anchor":"middle",fill:"#182e44","font-size":12};
      append(g,"text",{...style,y:y+19,"font-weight":650},(item.anchor ? "★ " : "") + item.title);
      append(g,"text",{...style,y:y+36,fill:color,"font-family":"monospace"},item.code);
    }
    for (const [index,row] of rows.entries()) {
      const y = index*59+5;
      const color = {verified:"#167459",manual:"#905208",gap:"#a33744",fact:"#2c6489"}[row.kind];
      box(4,y,row.left,row.left===caseBox?"#905208":"#2c6489",row.right ? boxWidth : width-8);
      if (row.right) {
        const x = 4+boxWidth, mid = y+24;
        const dash = {verified:"none",manual:"8 5",gap:"2 4"}[row.kind];
        append(svg,"line",{x1:x,y1:mid,x2:rightX-1,y2:mid,stroke:color,"stroke-width":2,"stroke-dasharray":dash});
        if (row.kind === "verified") append(svg,"path",{d:"M"+(rightX-10)+" "+(mid-6)+" l9 6 -9 6z",fill:color});
        if (gap > 60) append(svg,"text",{x:width/2,y:mid-6,"text-anchor":"middle",fill:color,"font-size":11},
          {verified:word("交接","Handoff"),manual:word("人工","Manual"),gap:word("缺口","Gap")}[row.kind]);
        box(rightX,y,row.right,row.kind==="gap" ? color : "#2c6489",boxWidth);
      }
      text.append(node("li",names[row.kind]+" · "+row.left.text+(row.right ? (row.kind==="verified" ? " → " : " · ")+row.right.text : "")));
    }
    const prev = actionButton(word("上一页","Previous"), () => draw(offset-6));
    const next = actionButton(word("下一页","Next"), () => draw(offset+6));
    prev.disabled = !offset;
    next.disabled = offset + rows.length >= group.length;
    const count = node("span", (group.length ? offset+1 : 0) + "–" + (offset+rows.length) + " / " + group.length);
    count.setAttribute("role","status");
    pages.replaceChildren(prev,count,next);
  }
  search.addEventListener("input",()=>draw(0));
  select.addEventListener("change", () => draw(0));
  draw(0);
}
