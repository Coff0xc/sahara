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
  document.querySelectorAll("section button").forEach(button => { button.disabled = busy; });
  approval.disabled = busy || !preview;
  byID("install").disabled = approval.disabled || !approval.checked;
}

// Only translate the installer’s fixed error messages. Keep filesystem paths
// and verification digests verbatim in both languages.
const failures = new Map([
  ["请单独使用 wizard --install-dir NEW_ABS_DIR --program-sha256 HEX，不能同时指定站点。请从独立可信来源取得当前程序的 SHA-256。", "Run wizard --install-dir NEW_ABS_DIR --program-sha256 HEX without a site argument. Obtain the hash independently."],
  ["请在自己管理的本机目录下指定全新子目录的绝对路径。避开程序、站点、数据、系统目录及链接。", "Use an absolute path to a new subfolder in a local folder you manage. Avoid links and program, site, data or system folders."],
  ["上级目录不存在、权限不足或已变化。请使用已有的个人目录，检查权限并避开链接、共享卷和受管数据。", "The parent folder is missing, inaccessible or changed. Check permissions on an existing personal folder. Avoid links, shared drives and managed data."],
  ["安装目标已存在或不可确认。请保留原内容，另选一个尚不存在的目录。", "The destination already exists or could not be verified. Keep its contents intact and choose a new folder."],
  ["当前程序无法核验或与独立批准的 SHA-256 不符。请先核实来源、平台和程序文件摘要。", "Program verification failed. Confirm the source, platform and independently approved SHA-256 hash."],
  ["无法确认系统允许复制此程序或在目标卷运行。请按设备策略核实来源标记和本地卷权限。", "The installer could not confirm permission to copy or run this program. Check file origin and local drive permissions against device policy."],
  ["无法确认磁盘空间足够。请至少预留程序大小加 1 MiB。", "Free space could not be confirmed. Allow room for the program plus at least 1 MiB."],
  ["已取消安装，本次未创建目录。", "Installation canceled. No folder was created."],
  ["安装未完成。已保留本次新目录，可能包含临时文件或未完成复核的程序。请勿运行其中的文件，检查权限及磁盘空间后另选新目录重试。", "Installation is incomplete. The new folder may contain temporary or unverified files. Do not run them. Check permissions and free space, then retry in another new folder."]
]);

function finish(title, message, success = false) {
  signingKey = null;
  wizardText("title", ...title);
  wizardText("message", ...message);
  if (success) {
    const program = preview.platform.startsWith("windows/") ? ".\\sahara.exe" : "./sahara";
    byID("installed").textContent = preview.target;
    wizardText("command", program + " wizard --site '站点完整路径'", program + " wizard --site 'full path to the site'");
    byID("next").hidden = false;
  }
  preview = undefined;
  show(2);
}

async function request(action) {
  if (pending || !signingKey || (action === "install" && (!preview || !approval.checked))) return;
  pending = true;
  notice.setAttribute("aria-busy", "true");
  controls();
  wizardText(notice, ...{
    check: ["正在核对程序和安装目录…", "Checking the program and destination…"],
    install: ["正在复制并重新校验，请保持窗口打开…", "Copying and verifying the program. Keep this window open…"],
    cancel: ["正在取消…", "Canceling…"]
  }[action]);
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
      finish(["链接不可用", "Link unavailable"],
        ["请先查看终端结果，必要时重新打开安装向导。", "Check the terminal and reopen the installer if needed."]);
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
      finish(["程序已安装并核验", "Program installed and verified"],
        ["尚未创建站点或启动任何服务。请保管好这份程序。", "No site has been created and no services started. Keep the program secure."], true);
    } else if (result.status === "cancelled") {
      finish(["安装已取消", "Installation canceled"],
        ["本次没有创建目录。", "No folder was created."]);
    } else if (result.status === "failed") {
      finish(["未能完成安装", "Installation failed"],
        [result.message, failures.get(result.message) || "Check the terminal for details before retrying."]);
    } else if (result.status === "recheck") {
      approval.checked = false;
      preview = undefined;
      show(0);
      wizardText(notice, "另一个页面已重新检查。请只保留一个页面并重新核对。",
        "Another tab ran a check. Keep only this tab open and check again.");
      return;
    } else {
      throw new Error();
    }
  } catch {
    finish(["未收到结果", "No result received"],
        ["请查看终端并检查目标目录。结果不明时请勿运行文件，保留已有内容并另选新目录重试。", "Check the terminal and the destination. Do not run unverified files. Keep existing files intact and retry in a new folder."]);
  } finally {
    notice.removeAttribute("aria-busy");
    if (preview || !signingKey) wizardText(notice, "", "");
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
  wizardText(notice, "请使用支持 Web Crypto 的现代浏览器，打开终端里包含 # 的完整链接。",
    "Use a browser that supports Web Crypto. Open the full terminal link, including the part after #.");
});
