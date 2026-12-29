"use strict";

// Only pre-defined text is localized here. The form, its fields and the
// server-provided CSRF value remain untouched when the language changes.
(() => {
  const english = new Map([
    ["访问验证", "Sign in"],
    ["已登录", "Signed in"],
    ["可以继续访问，或结束本次登录。", "Continue or end this session."],
    ["继续访问", "Continue"],
    ["退出外层登录", "Sign out of the access gateway"],
    ["输入账号和密码以继续。", "Enter your username and password to continue."],
    ["账号", "Username"],
    ["密码", "Password"],
    ["登录", "Sign in"],
    ["会话最长保留 8 小时，连续 30 分钟未访问将自动退出。", "Sessions last up to 8 hours. You’ll be signed out after 30 minutes of inactivity."],
    ["尝试次数过多，请一分钟后重试。", "Too many attempts. Try again in one minute."],
    ["登录验证繁忙，请稍后重试。", "Sign-in is busy. Please try again shortly."],
    ["账号或密码不正确。", "Incorrect username or password."],
    ["登录会话已满，请退出其他会话后重试。", "Session limit reached. Sign out of another session and try again."]
  ]);
  const toggle = document.getElementById("language");
  const labels = new Map();
  for (const el of document.querySelectorAll("title, h1, p, .session-actions a, label, button[type=submit], footer")) {
    if (english.has(el.textContent)) labels.set(el, el.textContent);
  }
  function apply(lang) {
    const en = lang === "en";
    document.documentElement.lang = en ? "en" : "zh-CN";
    toggle.lang = en ? "zh-CN" : "en";
    toggle.querySelector("span").textContent = en ? "中文" : "English";
    for (const [el, zh] of labels) el.textContent = en ? english.get(zh) : zh;
  }
  let initial;
  try { initial = localStorage.getItem("ui.language"); } catch {}
  apply(initial);
  toggle.hidden = false;
  toggle.addEventListener("click", () => {
    apply(toggle.lang);
    try { localStorage.setItem("ui.language", document.documentElement.lang); } catch {}
  });
  window.addEventListener("storage", event => {
    if (event.key === "ui.language") apply(event.newValue);
  });
})();
