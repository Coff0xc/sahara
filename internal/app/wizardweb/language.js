"use strict";

// Bind only UI labels. A locale change keeps input values, verification state,
// the current step and the one-use setup link in the same document.
const wizardText = (() => {
  const entries = new Map();
  const toggle = document.getElementById("language");
  const preference = "sahara.language";
  const english = () => document.documentElement.lang === "en";
  function set(el, zh, en) {
    if (typeof el === "string") el = document.getElementById(el);
    entries.set(el, {zh, en});
    el.textContent = english() ? en : zh;
  }
  for (const el of document.querySelectorAll("[data-en]")) {
    const zh = el.textContent;
    entries.set(el, {zh, en: zh.replace(zh.trim(), el.dataset.en)});
  }
  function apply(lang) {
    document.documentElement.lang = lang === "en" ? "en" : "zh-CN";
    toggle.lang = english() ? "zh-CN" : "en";
    toggle.querySelector("span").textContent = english() ? "中文" : "English";
    document.querySelector("ol").setAttribute("aria-label", english() ? "Setup progress" : "安装进度");
    for (const [el, labels] of entries) el.textContent = english() ? labels.en : labels.zh;
  }
  let initial;
  try { initial = localStorage.getItem(preference); } catch {}
  apply(initial);
  toggle.hidden = false;
  toggle.addEventListener("click", () => {
    apply(toggle.lang);
    try { localStorage.setItem(preference, document.documentElement.lang); } catch {}
  });
  window.addEventListener("storage", event => {
    if (event.key === preference) apply(event.newValue);
  });
  return set;
})();
