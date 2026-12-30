"use strict";
(() => {
  const id = key => document.getElementById(key);
  const labels = {title:"应用标题",toolbar:"工具条",navigation:"导航",filters:"筛选",summary:"摘要与流程",history:"历史与变更",board:"业务记录",group:"分组",sidebar:"侧栏"};
  const hints = {heading:"标题",nav:"导航",toolbar:"工具条",buttons:"按钮组",filter:"筛选",summary:"摘要",metrics:"指标组",
    history:"历史",aside:"侧栏",table:"表格",cards:"卡片",list:"列表",records:"记录区",marked:"显式映射",added:"自动补齐","empty-nav":"导航"};
  const signals=JSON.parse(document.body.dataset.signals)||{};
  const initial = () => JSON.parse(document.body.dataset.layout);
  const samples = new Map(Array.from(id("preview").children, el=>[el.dataset.area,el]));
  const leaves = blocks => blocks.flatMap(b=>b.children?leaves(b.children):[b]);
  const min = slot => ({board:6,filters:4}[slot]||3);
  const create = (cls,text) => {
    const el=document.createElement("div");
    el.className=cls;
    if(text)el.textContent=text;
    return el;
  };
  let layout = initial();
  const filename = layout.resource+".page.json";
  id("filename").textContent = filename;
  const added=Object.values(signals).filter(x=>x==="added").length;
  id("status").textContent = Object.keys(signals).length ?
    "已识别 "+(Object.keys(signals).length-added)+" 个区块 · 补齐 "+added+" 个" : "从已校验的标准文件载入";
  for (let a=3;a<=6;a++) for (let b=3;b<=9-a;b++){
    const ratio=[a,b,12-a-b];
    id("columns").add(new Option(ratio.join(" / "),ratio.join(" ")));
  }
  function draw(parent,blocks,original){
    for(const b of blocks){
      const area=b.slot;
      const el=create("ap-w"+b.span);
      if(b.children){
        el.classList.add("ap-nest","ap-"+area);
        draw(el,b.children,original);
      }else{
        el.classList.add("ap-block");
        if(original){
          const signal=signals[area];
          if(signal==="added")el.classList.add("extra");
          el.textContent=labels[area]+" · "+b.span+" 列";
          const caption=document.createElement("small");
          caption.textContent=hints[signal]||"标准文件";
          el.append(caption);
        }else{
          const content=samples.get(area).cloneNode(true);
          el.dataset.area=area;
          el.append(...content.childNodes);
          if(area==="filters" && !leaves(layout.blocks).some(x=>x.slot==="navigation"))
            el.prepend(samples.get("navigation").cloneNode(true));
          if(area==="board" && layout.view==="table"){
            const board=el.querySelector("#board");
            board.replaceChildren();
            for(const [i,row] of [["业务记录","状态与数量","办理"],["SIM-01","已登记 · 40 件","详情　质检"],["SIM-02","待复核 · 24 件","详情　复核"],["SIM-03","已完成 · 32 件","详情"]].entries()){
              const line=create(i?"ap-record":"ap-head");
              row.forEach((value,index)=>line.append(create("ap-w"+layout.columns[index],value)));
              board.append(line);
            }
          }
        }
      }
      parent.append(el);
    }
  }
  function preview(){
    const p=id("preview");
    p.className="ap-grid ap-"+layout.palette+" ap-"+layout.view+" ap-gap"+layout.gap;
    p.replaceChildren();
    draw(p,layout.blocks,false);
    id("note").textContent="";
  }
  function controls(parent,blocks,all){
    blocks.forEach((block,i)=>{
      const row=create("line");
      const name=labels[block.slot];
      if(block.children){
        row.classList.add("group");
        const label=document.createElement("strong");
        label.textContent=name;
        row.append(label);
      }else{
        const slot=document.createElement("select");
        slot.className="mapping";
        slot.setAttribute("aria-label",name+"映射");
        for(const b of all)slot.add(new Option(labels[b.slot],b.slot));
        slot.value=block.slot;
        slot.onchange=()=>{
          const other=all.find(b=>b.slot===slot.value);
          [block.slot,other.slot]=[other.slot,block.slot];
          for(const b of [block,other])b.span=Math.max(min(b.slot),b.span);
          render();
        };
        row.append(slot);
        const mark=on=>id("preview").querySelector('[data-area="'+block.slot+'"]')?.classList.toggle("ap-highlight",on);
        row.onmouseenter=row.onfocusin=()=>mark(true);
        row.onmouseleave=row.onfocusout=()=>mark(false);
      }
      const width=document.createElement("select");
      width.setAttribute("aria-label",name+"列宽");
      for(let n=min(block.slot);n<=12;n++)width.add(new Option(n+" 列",n));
      width.value=block.span;
      width.onchange=()=>{block.span=Number(width.value);preview();};
      row.append(width);
      for(const step of [-1,1]){
        const move=document.createElement("button");
        move.textContent=step<0?"↑":"↓";
        move.setAttribute("aria-label",(step<0?"上移":"下移")+name);
        const next=i+step;
        move.disabled=!blocks[next];
        move.onclick=()=>{
          blocks.splice(i,1);
          blocks.splice(next,0,block);
          render();
          id("rows").querySelector('[aria-label="'+name+'列宽"]')?.focus();
        };
        row.append(move);
      }
      parent.append(row);
      if(block.children){
        const nested=create("branches");
        controls(nested,block.children,all);
        parent.append(nested);
      }
    });
  }
  function render(){
    for(const key of ["palette","gap","view"]){
      id(key).value=layout[key];
      id(key).onchange=()=>{
        layout[key]=key==="gap"?Number(id(key).value):id(key).value;
        if(layout.view==="table")layout.version=2;
        render();
      };
    }
    id("table-setting").hidden=layout.view!=="table";
    if(layout.view==="table"){
      layout.columns??=[5,3,4];
      id("columns").value=layout.columns.join(" ");
    }else delete layout.columns;
    id("rows").replaceChildren();
    controls(id("rows"),layout.blocks,leaves(layout.blocks));
    preview();
  }
  id("columns").onchange=()=>{layout.columns=id("columns").value.split(" ").map(Number);preview();};
  id("original").className="ap-grid ap-"+layout.palette+" ap-gap8";
  draw(id("original"),layout.blocks,true);
  for(const key of ["mobile","compare"])id(key).onclick=()=>{
    const active=id(key).getAttribute("aria-pressed")!=="true";
    id(key).setAttribute("aria-pressed",String(active));
    if(key==="mobile")id("surface").classList.toggle("narrow",active);
    else id("comparison").hidden=!active;
  };
  id("reset").onclick = () => {layout=initial();render();};
  id("save").onclick = () => {
    const url = URL.createObjectURL(new Blob([JSON.stringify(layout,null,2)+"\n"],{type:"application/json"}));
    const link = document.createElement("a");
    link.href=url;
    link.download=filename;
    link.click();
    setTimeout(()=>URL.revokeObjectURL(url),10000);
    id("note").textContent = "请核对下载文件，用 sahara-layout check 校验后安装。";
  };
  render();
})();
