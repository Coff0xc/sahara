"use strict";

// Search uses the same authorized entrance buttons as primary navigation.
const workspaceSearch = $("workspace-search-dialog");
const workspaceQuery = $("workspace-query");
const workspaceResults = $("workspace-results");

function syncWorkspaceNavigation() {
  document.querySelectorAll(".nav-region").forEach(region => {
    region.hidden = !Array.from(region.querySelectorAll(".nav-button")).some(button => !button.hidden);
  });
  const active = document.querySelector(".nav-button.active");
  const region = active?.closest(".nav-region");
  if (region) {
    const label = region.querySelector(".nav-region-heading").textContent;
    const title = workspaceTitles[state.tab];
    $("crumb").textContent = label === title ? title : label + " / " + title;
  }
}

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
