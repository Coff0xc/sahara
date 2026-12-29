"use strict";

const byID = id => document.getElementById(id);
const screens = ["configure", "confirm", "finish"];
const ports = ["control", "http", "ssh"];
const labels = {control: "控制台", http: "采集端", ssh: "SSH 蜜罐"};
const portNames = {control: "console", http: "sensor", ssh: "SSH honeypot"};
const controlURL = settings => "http://127.0.0.1:" + settings.control_port;
const sensorURL = settings => (settings.sensor_https ? "https" : "http") + "://127.0.0.1:" + settings.http_port;
const fields = byID("inputs");
const notice = byID("notice");
const windows = document.documentElement.dataset.windows === "true";
const program = windows ? ".\\sahara.exe" : "./sahara";
const siteCommand = (action, path = "站点完整路径") => program + " " + action + " --site '" + path + "'";
function commandLabel(element, action) {
  wizardText(element, siteCommand(action), siteCommand(action, "full path to the site"));
}
let signingKey;
let preview;

const hex = bytes => Array.from(bytes, b => b.toString(16).padStart(2, "0")).join("");

function message(text = "", en = "", error = false) {
  notice.classList.toggle("error", error);
  wizardText(notice, text, en);
}

function show(index) {
  message();
  screens.forEach((id, i) => { byID(id).hidden = i !== index; });
  document.querySelectorAll("ol li").forEach((item, i) => {
    if (i === index) item.setAttribute("aria-current", "step");
    else item.removeAttribute("aria-current");
    item.classList.toggle("complete", i < index);
    item.querySelector("b").textContent = i < index ? "✓" : String(i + 1);
  });
  byID(screens[index]).querySelector("h1").focus();
}

function fail(text, en, field) {
  if (field) {
    show(0);
    const input = byID(field);
    input.setAttribute("aria-invalid", "true");
    input.focus();
  }
  message(text, en, true);
}

function readSettings() {
  const node = byID("node").value.trim();
  if (!/^[a-z0-9][a-z0-9-]{0,31}$/.test(node)) {
    fail("请检查节点名称，只能使用小写字母、数字和连字符。",
      "Check the node name. Use lowercase letters, digits or hyphens, starting with a letter or digit.", "node");
    return;
  }
  const settings = {
    node_id: node,
    sensor_https: byID("sensor-https").checked,
    enable_mcp: byID("enable-mcp").checked,
    require_evidence_approval: byID("require-approval").checked
  };
  const used = new Set();
  for (const id of ports) {
    const text = byID(id).value.trim();
    const value = Number(text);
    if (!/^[0-9]{1,5}$/.test(text) || value < 1 || value > 65535) {
      fail(labels[id] + "端口应为 1 至 65535 之间的整数。",
        "The " + portNames[id] + " port must be an integer from 1 to 65535.", id);
      return;
    }
    if (used.has(value)) {
      fail("每个服务都需要独立端口，请修改重复的端口。",
        "This port is already in use by another service in the form. Choose a different port.", id);
      return;
    }
    used.add(value);
    settings[id + "_port"] = value;
  }
  return settings;
}

function busy(value) {
  fields.disabled = value;
  byID("create").disabled = value;
  byID("back").disabled = value;
}

async function request(action, settings) {
  if (!signingKey) return;
  busy(true);
  notice.setAttribute("aria-busy", "true");
  if (action === "check") message("正在检查本机端口…", "Checking local ports…");
  else message("正在注册节点并运行站点预检…", "Registering the node and checking the site…");
  let status;
  try {
    const nonce = hex(crypto.getRandomValues(new Uint8Array(16)));
    const body = JSON.stringify({action, nonce, ...settings});
    const signature = await crypto.subtle.sign("HMAC", signingKey, new TextEncoder().encode(body));
    const response = await fetch("/api/site", {
      method: "POST", body, credentials: "omit", mode: "same-origin", redirect: "error",
      headers: {"Content-Type": "application/json", "X-Sahara-Proof": hex(new Uint8Array(signature))}
    });
    if (response.status === 403 || response.status === 410) {
      signingKey = null;
      fail("链接已失效。请退出向导，在终端重新运行命令并打开完整链接。",
        "This link has expired. Close the wizard, rerun the command in the terminal and open the new link in full.");
      return;
    }
    status = (await response.json()).status;
  } catch {
    if (action === "create") {
      fail("未收到创建结果。请先查看终端。若已创建且服务已停止，请在程序目录核对状态，替换示例路径后运行 " + siteCommand("doctor"),
        "No result received. Check the terminal first. If the site exists and is stopped, replace the example path and run this from the program folder to verify its status. " + siteCommand("doctor", "full path to the site"));
    } else {
      fail("无法连接本地向导。请确认终端仍在运行，链接过期后需重新打开向导。",
        "Cannot reach the local wizard. Check that the terminal is still running. Restart the wizard if the link expired.");
    }
    return;
  } finally {
    notice.removeAttribute("aria-busy");
    busy(!signingKey);
  }

  if (status === "checked" && action === "check") {
    preview = settings;
    byID("preview-node").textContent = settings.node_id;
    const protocol = settings.sensor_https ? "HTTPS" : "HTTP";
    if (settings.enable_mcp) {
      wizardText("preview-mcp", "已启用，沿用 " + protocol + " 端口 " + settings.http_port,
        "Enabled on " + protocol + " port " + settings.http_port);
    } else wizardText("preview-mcp", "关闭", "Off");
    if (settings.require_evidence_approval) wizardText("preview-approval", "需独立审批", "Independent approval required");
    else wizardText("preview-approval", "管理员可读取", "Admin access allowed");
    byID("preview-control").textContent = controlURL(settings);
    byID("preview-http").textContent = sensorURL(settings);
    byID("preview-ssh").textContent = "127.0.0.1:" + settings.ssh_port;
    byID("preview-https").hidden = !settings.sensor_https;
    show(1);
    return;
  }
  if ((status === "created" || status === "review") && action === "create") {
    signingKey = null;
    busy(true);
    if (status === "review") {
      wizardText("result-title", "站点已创建，需要复核",
        "Site created. Review required");
      wizardText("result-info", "预检未通过。先不要启动服务，请在程序目录运行终端中的检查命令。下方示例需要替换路径。",
        "Preflight failed. Leave services stopped. In the program folder, run the check shown in the terminal. Replace the path in the example below.");
      const cmd = document.createElement("code");
      commandLabel(cmd, "doctor");
      byID("commands").replaceChildren(cmd);
    } else {
      if (document.documentElement.dataset.personal === "true") {
        wizardText("result-title", "预检通过，正在启动",
          "Preflight passed. Starting services…");
        wizardText("result-info", "请保持终端打开。等终端提示“站点已启动”后，再访问控制台。按 Ctrl+C 可正常停止整站。",
          "Keep the terminal open. Wait for the terminal to confirm startup before opening the console. Press Ctrl+C to stop the site.");
        byID("commands").hidden = true;
      } else {
        commandLabel("start-command", "start");
        commandLabel("status-command", "status");
        if (windows) wizardText("result-info", "服务尚未启动。在程序目录打开 PowerShell，运行终端中给出的完整命令。下方示例需要替换路径。也可双击程序，选择 8 指定已有站点。",
          "Services are stopped. Open PowerShell in the program folder and run the full command from the terminal. Replace the example paths below. You can also double-click the program and select 8 to choose an existing site.");
      }
      let zh = "服务启动后，请在本机打开 " + controlURL(settings) + " 访问控制台。请在终端查看管理员令牌的保存位置。";
      let en = "After startup, open " + controlURL(settings) + " on this device. The terminal shows where to find the admin token.";
      byID("sensor-address").textContent = sensorURL(settings);
      byID("sensor-access").hidden = false;
      byID("https-trust").hidden = !settings.sensor_https;
      if (settings.enable_mcp) {
        const endpoint = sensorURL(settings) + "/mcp";
        byID("mcp-readonly").textContent = endpoint + "/readonly";
        byID("mcp-legacy").textContent = endpoint;
        byID("mcp-access").hidden = false;
      }
      if (settings.require_evidence_approval) {
        zh += "已开启原始证据审批。请参照人员管理手册，用 " + program + " operator create 分别创建 evidence 和 approver 账号。";
        en += " Raw evidence requires approval. Follow the account management guide and use " + program + " operator create to set up separate evidence and approver accounts.";
      }
      wizardText("address", zh, en);
    }
    show(2);
    return;
  }

  if (status === "directory") {
    signingKey = null;
    busy(true);
    fail("目标目录已存在或发生变化。请退出向导，另选一个新目录。",
      "The destination already exists or has changed. Close the wizard and choose a new folder.");
    return;
  }
  const field = {control: "control", sensor: "http", terminal: "ssh"}[status];
  if (field) {
    fail(labels[field] + "端口已被占用或不可用，请更换端口后重试。",
      "The " + portNames[field] + " port is unavailable. Choose another and try again.", field);
  } else if (status === "node") {
    fail("请检查节点名称。",
      "Check the node name.", "node");
  } else if (status === "ports") {
    show(0);
    fail("请检查端口。采集端和 SSH 端口也应避开保留的 9085 和 9090。",
      "Check the port numbers. Avoid reserved ports 9085 and 9090 for both the sensor and SSH.");
  } else {
    fail("无法创建站点，请检查终端所示目录的写入权限和可用空间后重试。",
      "Could not create the site. Check write permissions and free space in the folder shown in the terminal, then retry.");
  }
}

byID("settings").addEventListener("submit", event => {
  event.preventDefault();
  const settings = readSettings();
  if (settings) request("check", settings);
});
byID("settings").addEventListener("input", event => {
  preview = undefined;
  event.target.removeAttribute("aria-invalid");
  const protocol = byID("sensor-https").checked ? "HTTPS" : "HTTP";
  wizardText("sensor-label", protocol + " 蜜罐", protocol + " sensor");
  message();
});
byID("settings").addEventListener("reset", () => {
  preview = undefined;
  wizardText("sensor-label", "HTTP 蜜罐", "HTTP sensor");
  document.querySelectorAll("input").forEach(input => input.removeAttribute("aria-invalid"));
  message();
});
byID("back").addEventListener("click", () => {
  preview = undefined;
  show(0);
});
byID("create").addEventListener("click", () => {
  if (!preview) return show(0);
  request("create", preview);
});

async function start() {
  if (document.documentElement.dataset.personal === "true") {
    wizardText("confirm-info", "保存在终端所示的个人目录。预检通过后将立即启动控制中心、采集端和 SSH 三个服务，只有这台电脑可以访问。",
      "The site will be saved in the personal folder shown in the terminal. Once checks pass, the control center, sensor and SSH service will start immediately. Only this computer can reach them.");
    wizardText("create", "创建并启动",
      "Create and start");
  }
  const fragment = location.hash.slice(1);
  history.replaceState(null, "", "/");
  if (!/^[0-9a-f]{64}$/.test(fragment)) {
    fail("请使用终端中带有完整片段的本机链接。刷新后需重新打开原链接。",
      "Use the complete local link from the terminal, including the part after #. Reopen that link if you refresh this page.");
    return;
  }
  const raw = Uint8Array.from(fragment.match(/../g), pair => parseInt(pair, 16));
  try {
    signingKey = await crypto.subtle.importKey("raw", raw, {name: "HMAC", hash: "SHA-256"}, false, ["sign"]);
    fields.disabled = false;
  } finally {
    raw.fill(0);
  }
}

start().catch(() => fail("无法初始化本地校验。请使用支持 Web Crypto 的现代浏览器并打开终端提供的完整链接。",
  "Local verification could not start. Open the full link from the terminal in a browser that supports Web Crypto."));
