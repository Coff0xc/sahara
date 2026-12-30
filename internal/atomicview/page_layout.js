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
})();
