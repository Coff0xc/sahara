"use strict";
(() => {
  const id = key => document.getElementById(key);
  const labels = {title:"应用标题",toolbar:"工具条",filters:"筛选",summary:"摘要与流程",history:"历史与变更",board:"业务记录"};
  const initial = () => JSON.parse(document.body.dataset.layout);
  let layout = initial();
  const filename = layout.resource+".page.json";
  id("filename").textContent = filename;
  function preview() {
    id("preview").className = "ap-grid ap-"+layout.palette+" ap-"+layout.view+" ap-gap"+layout.gap;
    for (const {slot,span} of layout.blocks) {
      const block = id("preview").querySelector('[data-area="'+slot+'"]');
      block.className = "ap-block ap-w"+span;
      id("preview").append(block);
    }
    id("note").textContent = "";
  }
  function render() {
    for (const key of ["palette","gap","view"]) {
      id(key).value = layout[key];
      id(key).onchange = () => {
        layout[key] = key==="gap" ? Number(id(key).value) : id(key).value;
        preview();
      };
    }
    id("rows").replaceChildren();
    layout.blocks.forEach((block,i)=>{
      const row = document.createElement("div");
      row.className = "line";
      const name = document.createElement("strong");
      name.textContent = labels[block.slot];
      const width = document.createElement("select");
      width.setAttribute("aria-label",name.textContent+"列宽");
      for (let n=({board:6,filters:4}[block.slot]||3);n<=12;n++) width.add(new Option(n+" 列",n));
      width.value = block.span;
      width.onchange = () => {block.span=Number(width.value);preview();};
      row.append(name,width);
      for (const step of [-1,1]) {
        const move = document.createElement("button");
        move.textContent = step<0 ? "↑" : "↓";
        move.setAttribute("aria-label",(step<0?"上移":"下移")+name.textContent);
        const next = i+step;
        move.disabled = !layout.blocks[next];
        move.onclick = () => {
          layout.blocks.splice(i,1);
          layout.blocks.splice(next,0,block);
          render();
          const line = id("rows").children[next];
          line.querySelector("select").focus();
        };
        row.append(move);
      }
      id("rows").append(row);
    });
    preview();
  }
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
