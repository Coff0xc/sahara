"use strict";

// Compare two saved plans in the server's simulator. Neither the browser nor
// the assistant infers an individual sample from a percentage or from traffic.
const sceneImpact = (() => {
  const t = consoleText;
  const lanes = [["原规则","Original rules"],["常规","Routine"],["时效优先","Time-sensitive"],["异常或复杂","Exceptions or complex"]];
  function policy(item) {
    if (!item) return "—";
    const lane = item.variant || 0;
    if (!lane && !item.review_percent) return t(...lanes[0]);
    if (!lanes[lane] || !Number.isInteger(item.review_percent)) return "—";
    return t(...lanes[lane])+" · "+item.review_percent+"%";
  }
  function evidence({body,data,entry,group,table,bands}) {
    const rows = entry.scene.industries.map(item=>{
      const key = item.group, sample = entry.review_hour?.[key];
      const now = bands(data.review_hour?.[key]), saved = bands(sample);
      const floor = saved!=="—" && sample[1]>sample[2];
      return [group(key),policy(item),now,saved,floor?
        node("strong",t("隔离档较高 · 下限 25%","Higher hold band · 25% floor"),"scene-warn"):
        saved==="—"?t("无复核依据","No review data"):t("未触发下限","Floor inactive")];
    });
    body.append(node("h3",t("复核依据 · 近一小时","Review evidence · Last hour")),
      node("p",t("计划比例按每百个时间片抽取合成进件。复核回执按通过 / 隔离 / 纠正后重提分档，已计入后续变更。— 表示缺少证据，无法判断是否恢复。","The plan samples synthetic arrivals per 100 ticks. Receipt bands show passed / held / corrected, already included in updates. — means missing evidence, with recovery unknown.")),
      table([t("行业","Industry"),t("计划偏好与抽检比例","Planned lane / rate"),t("当前复核回执","Receipts now"),
        t("生成时复核回执","At generation"),t("生成时约束","Generation rule")],rows));
  }
  function result(response,unit,table,version) {
    const a = response.base, b = response.candidate;
    const initial = x => x.quantity>0 ? x.state : "—";
    const review = x => !x.quantity ? "—" : x.review?t("先复核数量","Verify quantity first"):t("常规受理","Normal intake");
    const qty = x => x.quantity>0 ? x.quantity+" "+unit : "—";
    const rows = [
      [t("计划偏好与抽检比例","Planned lane / rate"),policy(a),policy(b)],
      [t("本片合成数量","Synthetic quantity"),qty(a),qty(b)],
      [t("办理入口","First step"),review(a),review(b)],
      [t("初始状态","Initial state"),initial(a),initial(b)]
    ];
    const fields = x => new Map((x.preferences||[]).map(f=>[f.label,f.value]));
    const before = fields(a), after = fields(b);
    for (const key of new Set([...before.keys(),...after.keys()])) rows.push([key,before.get(key)??"—",after.get(key)??"—"]);
    for (const cells of rows) {
      if (cells[1]!==cells[2]) cells[2] = node("strong",cells[2],"scene-change");
    }
    return table([t("进件条件","Intake"),t("对照 ","Reference ")+version(a.version),t("所选 ","Selected ")+version(b.version)],rows);
  }
  function panel({body,data,site,entry,group,table,version,memory,current}) {
    const selected = entry.scene.version;
    const profiles = site?.business_profiles || {};
    const resources = (site?.catalog||[]).filter(item=>profiles[item.id]?.capacity>0 && item.scene_group);
    if (!resources.length) {
      body.append(node("p",t("未取得可试算的动态业务目录。请刷新并核对服务端版本。","No dynamic catalog available. Refresh and check the controller version."),"scene-warn"));
      return;
    }
    const published = new Set((site.plan.cards||[]).flatMap(c=>c.services));
    const preferred = resources.find(x=>x.id===memory.id) || resources.find(x=>published.has(x.id)) || resources[0];
    const form = node("form",undefined,"scene-probe"), output = node("div",undefined,"scene-output");
    const base = node("select"), category = node("select"), resource = node("select"), tick = node("input");
    const run = node("button",t("同条件试算","Simulate both"));
    const active = data.active?.version || 0;
    const refs = new Set([0,...data.history.map(h=>h.scene.version),active]);
    if (memory.version!==selected) {
      memory.version = selected;
      memory.base = selected===active ? entry.based_on_version||0 : active;
    }
    for (const v of refs) {
      if (v!==selected) base.add(new Option(version(v)+(v && v===active?t(" · 已激活"," · Active"):""),v));
    }
    if (!refs.has(memory.base)) base.add(new Option(version(memory.base)+t(" · 已过期"," · Expired"),memory.base));
    base.value = String(memory.base);
    for (const key of new Set(resources.map(x=>x.scene_group))) category.add(new Option(group(key),key));
    category.value = preferred.scene_group;
    function list() {
      resource.replaceChildren();
      for (const item of resources.filter(x=>x.scene_group===category.value)) {
        resource.add(new Option((published.has(item.id)?t("已发布 · ","Published · "):"")+t(item.zh,item.en)+" · "+item.id,item.id));
      }
    }
    list();
    resource.value = preferred.id;
    tick.type = "number";
    tick.min = 0;
    tick.max = 10000000;
    tick.required = true;
    tick.value = memory.tick??data.current_tick??0;
    for (const [label,input] of [[t("对照版本","Reference"),base],[t("行业","Industry"),category],
      [t("业务入口","Resource"),resource],[t("时间片","Tick"),tick]]) {
      const field = node("label",label);
      input.setAttribute("aria-label",label);
      field.append(input);
      form.append(field);
    }
    output.setAttribute("aria-live","polite");
    form.append(run);
    body.append(form,output,node("p",t("按同一入口和时间片分别运行两个版本的进件规则，不写入账本。抽检由版本种子、资源和时间片决定。需要复核时先核量，隔离后必须纠正并再次核量。","Both plans use the same resource and tick without writing to the ledger. Sampling depends on seed, resource and tick. Held arrivals require correction and another quantity check.")));
    let sequence = 0;
    function reset() {
      sequence++;
      run.disabled = false;
      output.replaceChildren();
    }
    async function simulate() {
      reset();
      if (!form.reportValidity()) return;
      Object.assign(memory,{base:Number(base.value),id:resource.value,tick:tick.valueAsNumber});
      const query = {view:"impact",version:selected,base:memory.base,tick:memory.tick,resource:memory.id};
      if (!refs.has(query.base)) {
        output.append(node("p",t("对照版本已不在保留记录中，请另选。","Reference expired. Select another version."),"scene-warn"));
        return;
      }
      const request = sequence;
      const valid = ()=>current() && output.isConnected && request===sequence;
      run.disabled = true;
      output.append(node("p",t("正在核对进件…","Comparing arrivals…")));
      try {
        const r = await json("/api/v1/scenes?"+new URLSearchParams(query));
        if (!valid()) return;
        if (r.resource!==query.resource || r.tick!==query.tick || r.group!==category.value ||
            r.base?.version!==query.base || r.candidate?.version!==selected) throw new Error();
        const profile = profiles[query.resource];
        output.replaceChildren(node("strong",profile.object+" · "+r.resource+" · "+t("时间片 ","Tick ")+r.tick+
          (published.has(r.resource)?t(" · 已发布入口"," · Published"):t(" · 未发布入口"," · Unpublished"))),
          result(r,profile.unit,table,version));
        if (!query.base) output.append(node("small",t("对照列采用停用 AI 时的默认合成进件规则。","The reference uses default synthetic intake with AI off.")));
        if (!r.candidate.quantity || !r.base.quantity)
          output.append(node("small",t("缺少进件的一侧无法判断实际办理结果。可改时间片重试。","Missing arrival. Try another tick to compare outcomes.")));
      } catch (e) {
        if (!valid()) return;
        const text = e.status===404?t("版本已过期或服务端不支持试算，请刷新。","Version expired or simulation unavailable. Refresh."):
          e.status===422?t("该入口无法试算，请另选动态资源。","Choose a supported dynamic resource."):
          t("未取得匹配的试算结果，请刷新后重试。","No matching simulation. Refresh and retry.");
        output.replaceChildren(node("p",text,"scene-warn"));
      } finally { if (valid()) run.disabled = false; }
    }
    form.onsubmit = event=>{event.preventDefault();simulate();};
    category.onchange = ()=>{list();simulate();};
    resource.onchange = base.onchange = simulate;
    tick.oninput = reset;
    simulate();
  }
  return {policy,evidence,panel};
})();
