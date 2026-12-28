"use strict";

const byID = id => document.getElementById(id);
const hex = bytes => Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");
const approval = byID("approve");
const notice = byID("notice");
let signingKey;
let preview;
let pending = false;

function show(step) {
  const screens = ["intro", "review", "result"];
  screens.forEach((id, i) => { byID(id).hidden = i !== step; });
  document.querySelectorAll("ol li").forEach((item, i) => {
    if (i === step) item.setAttribute("aria-current", "step");
    else item.removeAttribute("aria-current");
    item.classList.toggle("complete", i < step);
    item.querySelector("b").textContent = i < step ? "✓" : String(i + 1);
  });
  byID(screens[step]).querySelector("h1").focus();
}

function controls() {
  const busy = pending || !signingKey;
  document.querySelectorAll("button").forEach(button => { button.disabled = busy; });
  approval.disabled = busy || !preview;
  byID("install").disabled = approval.disabled || !approval.checked;
}

function finish(title, message, success = false) {
  signingKey = null;
  byID("title").textContent = title;
  byID("message").textContent = message;
  if (success) {
    const program = preview.platform.startsWith("windows/") ? ".\\sahara.exe" : "./sahara";
    byID("installed").textContent = preview.target;
    byID("command").textContent = program + " wizard --site '站点完整路径'";
    byID("next").hidden = false;
  }
  preview = undefined;
  show(2);
}

async function request(action) {
  if (pending || !signingKey || (action === "install" && (!preview || !approval.checked))) return;
  pending = true;
  controls();
  notice.textContent = {check: "正在核对程序和安装目录…", install: "正在复制并重新校验，请保持窗口打开…", cancel: "正在取消…"}[action];
  try {
    const nonce = hex(crypto.getRandomValues(new Uint8Array(16)));
    const request = {action, nonce};
    if (action === "install") Object.assign(request, {checked_nonce: preview.nonce, approved: true});
    const body = JSON.stringify(request);
    const signature = await crypto.subtle.sign("HMAC", signingKey, new TextEncoder().encode(body));
    const response = await fetch("/api/install", {
      method: "POST", body, credentials: "omit", mode: "same-origin", redirect: "error",
      headers: {"Content-Type": "application/json", "X-Sahara-Proof": hex(new Uint8Array(signature))}
    });
    if (response.status === 403 || response.status === 410) {
      finish("链接不可用", "请先查看终端结果，必要时重新打开安装向导。");
      return;
    }
    const result = await response.json();
    if (action === "check" && response.ok && result.status === "checked") {
      preview = {...result, nonce};
      approval.checked = false;
      byID("version").textContent = "Sahara " + result.version;
      byID("platform").textContent = result.platform;
      byID("target").textContent = result.target;
      byID("digest").textContent = result.sha256;
      show(1);
    } else if (action === "install" && response.ok && result.status === "installed") {
      finish("程序已安装并核验", "尚未创建站点或启动任何服务。请保管好这份程序。", true);
    } else if (result.status === "cancelled") {
      finish("安装已取消", "本次没有创建目录。");
    } else if (result.status === "failed") {
      finish("未能完成安装", result.message);
    } else if (result.status === "recheck") {
      approval.checked = false;
      preview = undefined;
      show(0);
      notice.textContent = "另一个页面已重新检查。请只保留一个页面并重新核对。";
      return;
    } else {
      throw new Error();
    }
  } catch {
    finish("未收到结果", "请查看终端并检查目标目录。结果不明时请勿运行文件，保留已有内容并另选新目录重试。");
  } finally {
    if (preview || !signingKey) notice.textContent = "";
    pending = false;
    controls();
  }
}

byID("check").addEventListener("click", () => request("check"));
byID("install").addEventListener("click", () => request("install"));
document.querySelectorAll(".cancel").forEach(button => button.addEventListener("click", () => request("cancel")));
approval.addEventListener("change", controls);

async function start() {
  const fragment = location.hash.slice(1);
  history.replaceState(null, "", "/");
  if (!/^[0-9a-f]{64}$/.test(fragment)) throw new Error();
  const raw = Uint8Array.from(fragment.match(/../g), pair => parseInt(pair, 16));
  try {
    signingKey = await crypto.subtle.importKey("raw", raw, {name: "HMAC", hash: "SHA-256"}, false, ["sign"]);
    controls();
  } finally {
    raw.fill(0);
  }
}

start().catch(() => {
  notice.classList.add("error");
  notice.textContent = "请使用支持 Web Crypto 的现代浏览器，打开终端里包含 # 的完整链接。";
});
