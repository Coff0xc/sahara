// Keep handlers and state on the original nodes, including retry and consent.
// Resolve the entire mapping before moving anything.
;(() => {
  const template = document.getElementById("atomic-page");
  if (!template) return;
  const main = document.querySelector("main.page-wrapper");
  const grid = template.content.firstElementChild;
  if (!main || !grid) return;
  const slots = {
    title:["title"], toolbar:["create","refresh"], filters:["filters","search"],
    summary:["summary","flow"], history:["history","changes"], board:["board"]
  };
  if (grid.querySelector('[data-area="navigation"]')) {
    slots.navigation = ["filters"];
    slots.filters = ["search"];
  }
  const moves = [];
  for (const [slot,ids] of Object.entries(slots)) {
    const target = grid.querySelector('[data-area="'+slot+'"]');
    const controls = ids.map(id => document.getElementById(id));
    if (!target || controls.some(el => !el || !main.contains(el))) return;
    moves.push([target,controls]);
  }
  const anchor = main.querySelector("#environment");
  if (!anchor || anchor.parentNode !== main) return;
  for (const [target,controls] of moves) target.append(...controls);
  main.insertBefore(grid,anchor);
  main.classList.add("ap-mounted");
  if (!grid.classList.contains("ap-table")) return;

  // Prepare the two inert templates once. The board's row cache still owns
  // the row element, focus, buttons and workflow updates after each refresh.
  const column = document.getElementById("column")?.content;
  const task = document.getElementById("task")?.content;
  const list = column?.querySelector(".row-cards");
  const row = task?.firstElementChild;
  const body = row?.querySelector(".card-body");
  if (!list || !body) return;
  const widths = (grid.dataset.widths || "5 3 4").split(" ");
  const labels = ["业务记录","状态与数量","办理"];
  const part = (role,cls) => {
    const el = document.createElement("div");
    el.setAttribute("role",role);
    el.className=cls;
    return el;
  };
  const head = part("row","ap-head");
  const table = list.parentElement;
  table.setAttribute("role","table");
  table.setAttribute("aria-label","业务办理");
  list.setAttribute("role","rowgroup");
  list.before(head);
  const cells = labels.map((label,i)=>{
    const cls="ap-w"+widths[i];
    const h=part("columnheader",cls);
    h.textContent=label;
    head.append(h);
    return part("cell",cls);
  });
  for (const child of Array.from(body.children)) {
    const index = child.matches(".actions,.module") ? 2 : child.querySelector(".state") || child.matches(".handoff") ? 1 : 0;
    cells[index].append(child);
  }
  row.setAttribute("role","row");
  row.classList.add("ap-record");
  row.replaceChildren(...cells);
})();
