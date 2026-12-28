"use strict";

// Search uses the same authorized entrance buttons as primary navigation.
const workspaceSearch = $("workspace-search-dialog");
const workspaceQuery = $("workspace-query");
const workspaceResults = $("workspace-results");

const groups = $("workspace-groups");
const deck = document.querySelector(".page-deck");
const regions = [...deck.querySelectorAll(".nav-region")];
const glyphs = [
  "M3 12a9 9 0 1 0 9-9v9l6-6M6 7l-1-1",
  "M2 12h5l3-8 4 16 3-8h5",
  "M4 5h6l2 3h8v11H4ZM8 12h8m-8 3h5",
  "M12 2 2 8l10 6 10-6ZM2 12l10 6 10-6M2 16l10 6 10-6",
  "M5 5l7-3 7 3v6q0 7-7 11-7-4-7-11ZM9 12l2 2 4-5",
  "M9 3h6m-5 0v6L4 19q-1 2 2 2h12q3 0 2-2L14 9V3M8 14h8",
  "M3 6h4m4 0h10M3 12h10m4 0h4M3 18h5m4 0h9M7 4h4v4H7zm6 6h4v4h-4zm-5 6h4v4H8z"
];
const slider = node("div",undefined,"selection-glass");
slider.setAttribute("aria-hidden","true");
groups.append(slider);
function alignGlass() {
  const active = groups.querySelector("button[aria-pressed=true]");
  slider.hidden = !active;
  if (!active) return;
  slider.style.transform = "translate3d("+active.offsetLeft+"px,"+active.offsetTop+"px,0)";
  slider.style.width = active.offsetWidth+"px";
  slider.style.height = active.offsetHeight+"px";
  slider.style.color = getComputedStyle(active.querySelector("svg")).color;
}
new ResizeObserver(alignGlass).observe(groups);
const shortcuts = regions.map((region,i) => {
  const button = node("button");
  const icon = vector(button,"svg",{viewBox:"0 0 24 24","aria-hidden":"true"});
  vector(icon,"path",{d:glyphs[i]});
  const title = region.querySelector("h2").textContent;
  button.append(node("span",title));
  button.setAttribute("aria-label",title);
  button.dataset.compact = ({"防御验证":"防御","AI 试验":"AI","运营管理":"运营"})[title] || title;
  button.setAttribute("aria-controls",region.id);
  button.onclick = () => {
    const target = region.querySelector(".active:not([hidden]):enabled") ||
      region.querySelector(".nav-button:not([hidden]):enabled");
    if (target) target.click();
  };
  groups.append(button);
  return button;
});

function syncWorkspaceNavigation() {
  regions.forEach((region,i) => {
    const pages = [...region.querySelectorAll(".nav-button")].filter(b => !b.hidden);
    const active = pages.find(b => b.classList.contains("active"));
    region.hidden = shortcuts[i].hidden = !pages.length;
    shortcuts[i].disabled = pages.every(b => b.disabled);
    shortcuts[i].setAttribute("aria-pressed", String(!!active));
    for (const page of pages) page.tabIndex = active && pages.length > 1 ? 0 : -1;
    if (!active) return;
    const name = region.querySelector("h2").textContent;
    const title = workspaceTitles[state.tab];
    $("crumb").textContent = name === title ? title : name + " / " + title;
    deck.classList.toggle("single-view",pages.length===1);
    shortcuts[i].scrollIntoView({block:"nearest",inline:"nearest"});
    deck.scrollLeft = 0;
    region.scrollLeft = active.offsetLeft - 10;
  });
  alignGlass();
}
new ResizeObserver(() => {
  const current = deck.querySelector(".active")?.closest(".nav-region");
  if (current) {
    deck.scrollLeft = 0;
    current.scrollLeft = current.querySelector(".active").offsetLeft - 10;
  }
}).observe(deck);
function renderWorkspaceSearch() {
  const query = workspaceQuery.value.trim().toLocaleLowerCase();
  const terms = query.split(/\s+/).filter(Boolean);
  workspaceResults.replaceChildren();
  const matches = [];
  for (const button of document.querySelectorAll(".nav-button")) {
    if (button.hidden || button.disabled || !operatorTabAllowed(button.dataset.tab)) continue;
    const tab = button.dataset.tab;
    const title = workspaceTitles[tab];
    const description = workspaceDescriptions[tab];
    const group = button.closest(".nav-region").querySelector(".nav-region-heading").textContent;
    const keywords = [title, description, group, tab].join(" ").toLocaleLowerCase();
    if (!terms.every(term => keywords.includes(term))) continue;
    const result = node("button", undefined, "workspace-result");
    result.type = "button";
    result.append(node("strong", title), node("span", group + " · " + description));
    result.addEventListener("click", () => {
      workspaceSearch.close();
      openTab(tab);
      $("page-title").focus();
    });
    const titleMatch = [title, tab].some(value => value.toLocaleLowerCase().includes(query));
    const score = title.toLocaleLowerCase() === query ? 2 : titleMatch ? 1 : 0;
    matches.push({result, score});
  }
  matches.sort((a, b) => b.score - a.score);
  workspaceResults.append(...matches.map(match => match.result));
  const count = workspaceResults.children.length;
  $("workspace-search-status").textContent = count ? `找到 ${count} 个入口` : "没有符合条件的入口";
}

function openWorkspaceSearch() {
  if ($("workspace").hidden || document.querySelector("dialog[open]")) return;
  workspaceQuery.value = "";
  renderWorkspaceSearch();
  workspaceSearch.showModal();
  workspaceQuery.focus();
}

$("workspace-search").addEventListener("click", openWorkspaceSearch);
$("workspace-search-close").addEventListener("click", () => workspaceSearch.close());
workspaceQuery.addEventListener("input", renderWorkspaceSearch);
workspaceSearch.addEventListener("close", () => {
  workspaceQuery.value = "";
  workspaceResults.replaceChildren();
});
workspaceSearch.addEventListener("keydown", event => {
  if (event.isComposing) return;
  if (event.key === "Escape") {
    event.preventDefault();
    workspaceSearch.close();
    return;
  }
  if (!["ArrowDown", "ArrowUp", "Enter"].includes(event.key)) return;
  const options = Array.from(workspaceResults.children);
  if (!options.length) return;
  if (event.key === "Enter" && event.target === workspaceQuery) {
    event.preventDefault();
    options[0].click();
    return;
  }
  if (event.key === "Enter") return;
  const index = options.indexOf(document.activeElement);
  const next = event.key === "ArrowDown" ? index + 1 : index < 0 ? options.length - 1 : index - 1;
  event.preventDefault();
  (options[next] || workspaceQuery).focus();
});

document.addEventListener("keydown", event => {
  if (event.key.toLowerCase() !== "k" || !(event.ctrlKey || event.metaKey) || event.altKey || $("workspace").hidden) return;
  if (document.querySelector("dialog[open]")) return;
  event.preventDefault();
  openWorkspaceSearch();
});
syncWorkspaceNavigation();

// Keep large local result sets out of the DOM. Server-cursor tables retain
// their own next/previous controls.
function pagedRows(label, size, render) {
  const root = node("div", undefined, "paged-rows");
  const body = node("div"), footer = node("div", undefined, "page-controls");
  const status = node("span");
  status.setAttribute("role","status");
  let page = 0, rows = [];
  const back = node("button","上一页"), next = node("button","下一页");
  back.type = next.type = "button";
  back.onclick = () => show(page - 1);
  next.onclick = () => show(page + 1);
  // The synchronous page change owns the buttons' disabled states.
  function show(index) {
    const pages = Math.max(1, Math.ceil(rows.length / size));
    page = Math.max(0,Math.min(index,pages-1));
    body.replaceChildren();
    if (rows.length) render(body,rows.slice(page*size,(page+1)*size));
    else body.append(node("p","没有符合条件的" + label + "。","muted"));
    status.textContent = label + " " + num(rows.length) + " 条 · " + (page+1) + " / " + pages;
    back.disabled = page === 0;
    next.disabled = page === pages - 1;
  }
  footer.append(status,back,next);
  root.append(body,footer);
  return {root, update(items) {rows=items; show(0);}};
}
