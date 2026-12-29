"use strict";

const externalObservations = (() => {
  const base = "/api/v1/external-observations";
  const importer = $("external-import");
  const lookup = $("external-reference-form");
  let generation = 0, sourceRequest = 0, recordRequest = 0, referenceRequest = 0;
  let sourceNext = "", recordNext = 0, selected = "";
  const active = (seq, token) => generation === seq && state.token === token && token && state.tab === "external-observations";

  function linkedTable(headings,rows) {
    const table=opsReportTable(headings,rows.map(row=>row.map(v=>v instanceof Node?"":v)));
    const rendered=table.querySelectorAll("tbody tr");
    rows.forEach((row,i)=>row.forEach((v,j)=>{
      if(v instanceof Node) rendered[i].children[j].append(v);
    }));
    return table;
  }

  function clear() {
    intelDesk.clear();$("receiver-reconcile").replaceChildren();
    generation++;
    sourceNext = ""; recordNext = 0; selected = "";
    for (const id of ["external-sources", "external-records", "external-reference", "external-import-status", "external-retention"]) $(id).replaceChildren();
    importer.reset(); lookup.reset(); showMapping();
    $("external-record-source").textContent = "请选择来源。";
    for (const id of ["external-source-next", "external-record-first", "external-record-next"]) $(id).disabled = true;
    $("external-import-panel").hidden = true;
  }

  async function load(after = "") {
    const seq=generation, token=state.token, request=++sourceRequest;
    $("external-import-panel").hidden = !siteAdministrator();
    if(!after){intelDesk.open();if(siteAdministrator())window.mountReceiverReconcile();}
    $("external-source-next").disabled = true;
    try {
      const q = new URLSearchParams({limit: "25"});
      if (after) q.set("after",after);
      const data = await json(base + "/sources?" + q);
      if (!active(seq,token) || request!==sourceRequest) return;
      sourceNext=data.next || "";
      $("external-source-next").disabled = !sourceNext;
      $("external-prune").disabled = data.retention_archive_required;
      $("external-retention").textContent = "契约 v" + data.schema_version + " · 接纳后留存 " + num(data.retention_days) +
        " 天" + (data.retention_archive_required ? " · 归档要求开启，清理暂停" : " · 过期批次自动清理");
      const rows=data.items.map(s => [actionButton(s.source_id,()=>loadRecords(s.source_id,0)),
        s.authorization_id,num(s.through_sequence),num(s.accepted),num(s.retained),num(s.pruned),num(s.unavailable_sequences)]);
      $("external-sources").replaceChildren(rows.length ? linkedTable(["来源 UUID","授权 UUID","末序号","接纳","留存","已清理","不可用"],rows) : node("p","暂无授权观测来源。","muted"));
    } catch(error) {
      if (active(seq,token) && request===sourceRequest) $("external-sources").textContent=error.message;
    }
  }

  async function loadRecords(source, after) {
    const seq=generation, token=state.token, request=++recordRequest;
    selected=source;
    $("external-records").replaceChildren();
    $("external-reference").replaceChildren();
    referenceRequest++;
    lookup.elements.event.value="";
    $("external-record-source").textContent=source;
    $("external-record-first").disabled=false;
    $("external-record-next").disabled=true;
    lookup.elements.source.value=source;
    try {
      const data=await json(base + "/" + encodeURIComponent(source) + "/records?limit=25&after=" + after);
      if (!active(seq,token) || request!==recordRequest) return;
      recordNext=data.next || 0;
      $("external-record-next").disabled=!recordNext;
      const rows=data.items.map(e=>[num(e.sequence),actionButton(e.event_id,()=>{
        lookup.elements.source.value=source;
        lookup.elements.event.value=e.event_id;
        reference();
      }),e.observed_at,e.protocol,e.outcome]);
      $("external-records").replaceChildren(rows.length ? linkedTable(["序号","事件 UUID","观测时间","协议","结果"],rows) : node("p","当前页没有留存记录。","muted"));
    } catch(error) {
      if(active(seq,token) && request===recordRequest) $("external-records").textContent=error.message;
    }
  }

  async function reference() {
    const seq=generation, token=state.token, request=++referenceRequest;
    const source=lookup.elements.source.value.trim(), event=lookup.elements.event.value.trim();
    const root=$("external-reference");
    root.textContent="正在核对…";
    try {
      const data=await json(base + "/" + encodeURIComponent(source) + "/records/" + encodeURIComponent(event));
      if(!active(seq,token) || request!==referenceRequest) return;
      const ref=node("input");
      ref.readOnly=true;
      ref.setAttribute("aria-label","可复制的外部观测引用 JSON");
      ref.value=JSON.stringify({source_id:data.source_id,event_id:data.event_id,sequence:data.sequence,batch_sha256:data.receipt.batch_sha256});
      ref.addEventListener("click",()=>ref.select());
      const e=data.observation;
      root.replaceChildren(node("p", data.state==="retained"?"留存记录 · 批次摘要核对通过":"留存已清理 · 仅剩引用及接纳回执"),
        node("p",data.source_id+" / "+data.event_id+" · 序号 "+num(data.sequence)),
        node("p","批次 "+num(data.receipt.first_sequence)+" – "+num(data.receipt.through_sequence)+" · "+data.receipt.batch_sha256),
        node("label","引用 JSON"));
      root.lastElementChild.append(ref);
      if(data.receipt.supplements_batch_sha256)root.append(node("p",pt("补传对应原批次 ","Original batch ")+data.receipt.supplements_batch_sha256,"mono"));
      if(e) root.append(node("p",e.observed_at+" · "+e.protocol+" · "+e.outcome));
      if(e)intelDesk.attach(root,data);
      if(data.retired_at) root.append(node("p","清理时间 "+data.retired_at,"muted"));
    } catch(error) {
      if(active(seq,token) && request===referenceRequest) root.textContent=error.status===404?"未查到该精确引用。":error.message;
    }
  }

  const preview=$("projection-check"),mapping=$("projection-result");
  const pt=(zh,en)=>document.documentElement.lang.startsWith("en")?en:zh;
  const fill=node("input"),fillLabel=node("label"),fillCaption=node("span");
  fill.type="checkbox";fill.name="supplement";
  fillLabel.append(fill,fillCaption);
  importer.querySelector("button[type=submit]").before(fillLabel);
  function showMapping(){
    fillCaption.textContent=pt("补传同一原批次内的连续空缺序号","Fill a contiguous gap in one previous batch");
    preview.textContent=pt("校验并预览映射","Validate and preview mapping");
    const names={"cowrie-v1":"timestamp · protocol · eventid","hfish-v1":"attack_time (s) · service_type · —","tpot-v1":"@timestamp · network.protocol · event.outcome"};
    mapping.textContent="event_id · sequence · "+(names[importer.elements.format.value]||"observed_at · protocol · outcome")+" → "+pt("事件 · 序号 · 时间 · 协议 · 结果","Event · Sequence · Time · Protocol · Outcome");
    const spec={"cowrie-v1":{timestamp:"2026-01-01T00:00:00Z",protocol:"ssh",eventid:"cowrie.session.connect"},"tpot-v1":{"@timestamp":"2026-01-01T00:00:00Z","network.protocol":"http","event.outcome":"unknown"},"hfish-v1":{attack_time:1767225600,service_type:"http"}}[importer.elements.format.value];
    if(spec){
      const sample=node("details");
      sample.append(node("summary",pt("查看 v1 脱敏行示例（仅说明格式）","Example v1 redacted row, format only")),node("pre",JSON.stringify({event_id:"<UUID>",sequence:1,...spec},null,2)));
      mapping.append(sample);
    }
  }
  importer.addEventListener("change",showMapping);
  window.addEventListener("sahara:language",showMapping);
  showMapping();
  preview.onclick=async()=>{
    if(!siteAdministrator()||!importer.reportValidity())return;
    const seq=generation,token=state.token,file=importer.elements.file.files[0];
    const {source,authorization,format}=importer.elements;
    if(file.size>4*1024*1024){mapping.textContent=pt("文件超过 4 MiB","File exceeds 4 MiB");return;}
    const q=new URLSearchParams({source:source.value.trim(),authorization:authorization.value.trim(),approved:"true",preview:"true"});
    if(format.value)q.set("format",format.value);
    if(fill.checked)q.set("supplement","true");
    preview.disabled=true;
    try{
      const raw=await file.text();
      if(!active(seq,token))return;
      const x=await json(base+"/import?"+q,{method:"POST",body:raw});
      if(!active(seq,token)||file!==importer.elements.file.files[0])return;
      if(!x.valid){mapping.textContent=pt("格式不匹配，请核对字段和值","Check mapped fields and values")+" · "+(x.mapping.invalid_row?"events["+(x.mapping.invalid_row-1)+"]":pt("批次头","Envelope"))+" · "+(x.mapping.invalid_field||(x.mapping.fields||[]).join(" / "));return;}
      mapping.replaceChildren(node("p",pt("未写入 · 记录 ","Preview only · Rows ")+x.records+pt(" · 断档 "," · Gaps ")+x.gaps+pt(" · 结果未知 "," · Unknown outcomes ")+x.unknown));
      if(x.supplements_batch_sha256)mapping.append(node("p",pt("补传对应原批次 ","Original batch ")+x.supplements_batch_sha256,"mono"));
      for(const e of x.preview)mapping.append(node("p","#"+e.sequence+" · "+e.event_id+" · "+e.observed_at+" · "+e.protocol+" · "+e.outcome,"mono"));
    }catch(e){if(active(seq,token))mapping.textContent=pt("请核对授权编号、批次范围、序号和脱敏字段。","Check authorization, range, sequence and redacted fields.");}
    finally{preview.disabled=false;}
  };
  onTask(importer, "submit", async event=>{
    event.preventDefault();
    const seq=generation, token=state.token;
    if(!siteAdministrator()) return;
    const status=$("external-import-status"), file=importer.elements.file.files[0];
    if(!file||file.size>4*1024*1024||!importer.elements.approved.checked) { status.textContent="请选择不超过 4 MiB 的已核实脱敏 JSON。";return; }
    const before=new FormData(importer);
    const button=importer.querySelector("button[type=submit]");
    button.disabled=true;
    try {
      const raw=await file.text();
      if(!active(seq,token)||file!==importer.elements.file.files[0]||!importer.elements.approved.checked||["source","authorization","format","supplement"].some(k=>before.get(k)!==new FormData(importer).get(k)))return;
      const q=new URLSearchParams({source:importer.elements.source.value.trim(),authorization:importer.elements.authorization.value.trim(),approved:"true"});
      if (importer.elements.format.value) q.set("format",importer.elements.format.value);
      if(fill.checked)q.set("supplement","true");
      const receipt=await json(base+"/import?"+q,{method:"POST",body:raw});
      if(!active(seq,token)) return;
      importer.reset(); showMapping();
      status.textContent=(receipt.replay?"重复批次，沿用原回执":"批次接纳成功")+" · "+num(receipt.accepted)+" 条 · 不可用 "+num(receipt.unavailable_sequences)+" · "+receipt.batch_sha256;
      if(receipt.supplements_batch_sha256)status.textContent+=pt(" · 补传对应原批次 "," · Original batch ")+receipt.supplements_batch_sha256;
      await load();
      if(active(seq,token)&&selected===receipt.source_id)await loadRecords(selected,0);
    } catch(error) {
      if(active(seq,token)) status.textContent=error.status===409?"来源或批次冲突。":error.status===422?"授权或脱敏契约校验失败。":error.message;
    } finally { button.disabled=false; }
  });

  $("external-prune").addEventListener("click",async()=>{
    const seq=generation, token=state.token, status=$("external-import-status");
    if(!siteAdministrator() || !confirm("应用站点留存策略，清理已过期批次详情并保留引用及回执？")) return;
    try {
      const result=await json(base+"/prune?confirmed=true",{method:"POST"});
      if(!active(seq,token)) return;
      status.textContent="已清理 "+num(result.records_pruned)+" 条，保留原引用。";
      $("external-reference").replaceChildren();
      await load();
      if(selected) await loadRecords(selected,0);
    } catch(error) { if(active(seq,token)) status.textContent=error.message; }
  });
  $("external-source-first").addEventListener("click",()=>load());
  onTask($("external-refresh"), "click", () => load());
  $("external-source-next").addEventListener("click",()=>load(sourceNext));
  $("external-record-first").addEventListener("click",()=>loadRecords(selected,0));
  $("external-record-next").addEventListener("click",()=>loadRecords(selected,recordNext));
  lookup.addEventListener("submit",event=>{event.preventDefault();reference();});
  return {clear,load};
})();
