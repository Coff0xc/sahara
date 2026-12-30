"use strict";

// The fragment carries only an authorized page name. Never serialize session
// identifiers, evidence, tenant selectors, dynamic filters or operator tokens.
const workspaceEntry = (() => {
  const manifest = $("workspace-modules").content;
  const loaded = new Map();
  let identity, grant, home, active, requested, reading = new AbortController(), sequence = 0;
  const text = (zh,en) => document.documentElement.lang === "en" ? en : zh;
  const fragment = tab => "#work/" + tab;
  const route = () => /^#work\/([a-z][a-z-]*)$/.exec(location.hash)?.[1];
  const enabled = tab => Boolean(tab && Object.hasOwn(workspaceTitles, tab) && operatorTabAllowed(tab) &&
    [...document.querySelectorAll(".nav-button")].some(el => el.dataset.tab === tab && !el.hidden && !el.disabled) &&
    (tab !== "workflow" || typeof openWorkflowTimeline === "function"));

  function changeScope() {
    reading.abort();
    reading = new AbortController();
    ++sequence;
  }
  function read() {
    const token = state.token, scope = state.enterprise, signal = reading.signal;
    return {
      signal,
      current: () => !signal.aborted && state.token === token && state.enterprise === scope
    };
  }
  function cancelled() {
    const error = new Error("");
    error.name = "WorkspaceReadCancelled";
    return error;
  }

  // A failed download is retryable. Already executed declarations are never
  // injected twice. Only trusted inert tags in the shipped document are used.
  function script(tag) {
    const url = tag.getAttribute("src");
    if (loaded.has(url)) return loaded.get(url);
    const promise = new Promise((resolve,reject) => {
      const el = document.createElement("script");
      el.onload = resolve;
      el.onerror = () => { el.remove(); loaded.delete(url); reject(new Error(url)); };
      el.src = url;
      document.head.append(el);
    });
    loaded.set(url,promise);
    return promise;
  }
  function assets(tab) {
    return [...manifest.querySelectorAll("script[data-pages]")].filter(tag => tag.dataset.pages.split(" ").includes(tab));
  }
  function ready(tab) {
    switch (tab) {
      case "ai-trials": return typeof factReview !== "undefined" && typeof factBenchmark !== "undefined";
      case "external-observations": return typeof externalObservations !== "undefined" && typeof intelDesk !== "undefined";
      case "queue-review": case "operations": case "approvals": return typeof queueReview !== "undefined";
      default: return true;
    }
  }

  const choices = node("select");
  choices.id = "workspace-role-entry";
  choices.setAttribute("translate", "no");
  choices.hidden = true;
  $("pages").prepend(choices);
  function shortcuts() {
    choices.replaceChildren();
    const title = text("按职责进入","Open by task");
    choices.setAttribute("aria-label",title);
    choices.add(new Option(title,""));
    function entry(zh,en,...tabs) {
      const tab = tabs.find(enabled);
      if (tab) choices.add(new Option(text(zh,en),tab));
    }
    if (state.token && identity === state.token && grant === state.enterprise) {
      if (grant?.overview) entry("总部值班","HQ duty","enterprise");
      else if (!grant) entry("总部值班","HQ duty","overview","ops-report");
      entry("日常研判","Daily review","assistant","automation");
      entry("模型接入","Model setup","model-access");
      entry("区域调查","Regional investigation","event-search","case-queue","workflow");
      if (grant?.inventory || grant?.placement_review || grant?.placement_publish)
        entry("站点交付","Site delivery","enterprise");
      else if (!grant) entry("站点交付","Site delivery","scenarios","nodes");
      entry("实验维护","Lab maintenance","ai-trials","defense");
    }
    choices.hidden = choices.length < 2;
  }
  choices.addEventListener("change",() => {
    const tab = choices.value;
    choices.selectedIndex = 0;
    if (enabled(tab)) openTab(tab);
  });
  window.addEventListener("sahara:language",shortcuts);

  async function open(tab,options) {
    if (!state.token || !enabled(tab)) return;
    const login = identity !== state.token || grant !== state.enterprise;
    const fallback = tab;
    if (login) {
      identity = state.token;
      grant = state.enterprise;
      home = tab;
      active = undefined;
      shortcuts();
      const target = route();
      if (enabled(target) && target !== tab) { tab = target; options = undefined; }
    }
    if (tab !== requested || login) changeScope();
    const ticket = ++sequence;
    requested = tab;
    const current = () => sequence === ticket && identity === state.token && grant === state.enterprise && enabled(tab);
    const tags = assets(tab);
    // Start dependent downloads together only after authorization. Execute in
    // order so that a failed dependency cannot leave a half-installed handler.
    const hints = [];
    for (const tag of tags.slice(1)) {
      const url = tag.getAttribute("src");
      if (loaded.has(url)) continue;
      const link = document.createElement("link");
      link.rel = "preload";
      link.as = "script";
      link.href = url;
      document.head.append(link);
      hints.push(link);
    }
    try {
      for (const tag of tags) {
        await script(tag);
        if (!current()) return;
      }
      if (!ready(tab)) throw new Error("module");
    } catch {
      if (!current()) return;
      requested = active;
      if (!active && fallback !== tab) await open(fallback);
      if (active) history.replaceState(null, "",fragment(active));
      notify(text("页面资源加载失败，请重新选择此入口。","Page resources could not load. Select the page to retry."),true);
      return;
    } finally {
      for (const hint of hints) hint.remove();
    }
    if (!current()) return;
    const first = !active;
    active = tab;
    // The default landing URL stays clean after the SSO callback. A browser
    // back navigation to that same URL restores the authorized landing page.
    if (location.hash !== fragment(tab) && (location.hash || tab !== home))
      history[first ? "replaceState" : "pushState"](null, "",fragment(tab));
    return renderTab(tab,options);
  }
  function restore() {
    if (!state.token || !active || identity !== state.token || grant !== state.enterprise) return;
    const tab = location.hash ? route() : home;
    if (!enabled(tab)) {
      if (location.hash.startsWith("#work/")) history.replaceState(null,"",fragment(active));
      return;
    }
    if (tab !== requested) openTab(tab);
  }
  window.addEventListener("popstate",restore);
  window.addEventListener("hashchange",restore);
  document.addEventListener("sahara:clear-workflow",() => {
    if (state.token) return;
    changeScope();
    identity = grant = home = active = requested = undefined;
    shortcuts();
    // Logout revokes the server session, then reloads the login document.
    // Do not accept a new key in the outgoing form while revocation is pending.
    $("token").disabled = true;
    if (location.hash.startsWith("#work/")) history.replaceState(null,"",location.pathname + location.search);
  });
  return {open,read,cancelled};
})();
