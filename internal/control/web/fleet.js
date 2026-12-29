"use strict";

Object.assign(labels, {fleet_prepared:"准备节点批次", fleet_status_read:"核对节点批次", fleet_activated:"激活节点批次", fleet_activation_rechecked:"确认已激活批次"});
const fleetLabels = {active:"已注册", prepared:"待激活", expired:"已超过激活期限", conflict:"注册情况已变化", revoked:"已撤销", changed:"身份已变更", unregistered:"尚未注册"};
let fleetGeneration = 0, fleetReview = null;

function fleetNotice(message, error = false) {
  $("fleet-progress").textContent = message;
  $("fleet-progress").dataset.error = String(error);
}
function invalidateFleet() {
  fleetGeneration++;
  fleetReview = null;
  $("fleet-devices").replaceChildren();
  $("fleet-result").hidden = $("fleet-activate").hidden = true;
  for (const id of ["fleet-state", "fleet-created", "fleet-digest"]) $(id).textContent = "";
  for (const id of ["fleet-review","fleet-activate","fleet-prepare"]) $(id).disabled = false;
  fleetNotice("");
}
function fleetCurrent(version) {
  return version === fleetGeneration && state.tab === "nodes" && state.token && siteAdministrator();
}
function clearFleetView() {
  invalidateFleet();
  $("fleet-saved").value = "";
  $("fleet-form").reset();
  $("fleet-inventory").replaceChildren();
  $("fleet-panel").open = false;
  addFleetDevice();
}
function addFleetDevice() {
  const list = $("fleet-inventory");
  if (list.childElementCount >= 20) return;
  const group = node("fieldset");
  group.append(node("legend"));
  for (const [name,title,limit,pattern] of [
    ["id","节点编号",32,"[a-z0-9][a-z0-9\\-]{0,31}"],
    ["label","设备名称",64,""],
    ["recipient","设备公钥",2048,"age1[a-z0-9]{58}|age1pq1[a-z0-9]{1,2041}"]
  ]) {
    const label = node("label", title), input = node("input");
    input.name = name;
    input.required = true;
    input.maxLength = limit;
    input.spellcheck = false;
    if (pattern) input.pattern = pattern;
    input.placeholder = {id:"edge-01", label:"一号设备", recipient:"age1pq1…"}[name];
    label.append(input);
    group.append(label);
  }
  group.append(actionButton("移除", () => { group.remove(); numberFleetDevices(); }));
  list.append(group);
  numberFleetDevices();
}
function numberFleetDevices() {
  const groups = $("fleet-inventory").children;
  [...groups].forEach((group,i) => {
    group.firstChild.textContent = "设备 " + (i + 1);
    group.lastChild.disabled = groups.length === 1;
  });
  $("fleet-add").disabled = groups.length >= 20;
}
function saveFleetFile(name, bytes) {
  const link = node("a");
  const url = URL.createObjectURL(new Blob([bytes], {type:"application/octet-stream"}));
  link.href = url;
  link.download = name;
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1500);
}
async function fleetHash(bytes) {
  const hash = await crypto.subtle.digest("SHA-256", bytes);
  return Array.from(new Uint8Array(hash), v => v.toString(16).padStart(2, "0")).join("");
}
function fleetBytes(encoded) {
  return Uint8Array.from(atob(encoded), c => c.charCodeAt(0));
}
async function readFleetArchive(data) {
  const b = JSON.parse(new TextDecoder("utf-8", {fatal:true}).decode(data));
  if (b?.format !== "sahara-fleet-batch-v1" || b.origin !== location.origin || !Array.isArray(b.nodes) ||
      b.nodes.length < 1 || b.nodes.length > 20 || !/^[0-9a-f]{32}$/.test(b.batch_id) ||
      typeof b.ticket !== "string" || b.ticket.length < 64 ||
      await fleetHash(fleetBytes(b.ca)) !== b.ca_sha256) throw new Error("批次格式、接入地址或证书摘要不符。");
  for (const item of b.nodes) {
    if (!/^[a-z0-9][a-z0-9-]{0,31}$/.test(item.id) || typeof item.bundle !== "string" ||
        !item.bundle.startsWith("YWdlLWVuY3J5cHRpb24ub3JnL3Yx") || await fleetHash(fleetBytes(item.bundle)) !== item.sha256) {
      throw new Error("设备文件不完整或摘要不符，请重新选择原批次。");
    }
  }
  return b;
}
function fleetError(e) {
  if (e.status === 422) return "无法核对该批次、证书或设备清单。请确认文件来自当前控制中心，公钥和节点编号各不重复。";
  if (e.status === 403) return "需要站点管理员直连独立 HTTPS 控制中心。";
  if (e.status === 409) return "设备编号冲突、可用名额不足或批次状态已变，请重新核对。";
  return e.name === "SyntaxError" || e.name === "InvalidCharacterError" || e.name === "TypeError" ?
    "无法读取文件或联系控制中心，请核对文件和连接后重试。" : e.message;
}
onTask($("fleet-form"), "submit", async event => {
  event.preventDefault();
  invalidateFleet();
  $("fleet-saved").value = "";
  const version = fleetGeneration;
  if (!fleetCurrent(version)) return;
  $("fleet-prepare").disabled = true;
  try {
    const file = $("fleet-root").files[0];
    if (!file || file.size > 32768) throw new Error("请选择不超过 32 KiB 的单张 PEM 根证书。");
    const raw = new Uint8Array(await file.arrayBuffer());
    const certificate = new TextDecoder().decode(raw).trim();
    if (!/^-----BEGIN CERTIFICATE-----\s+[A-Za-z0-9+/=\r\n]+\s+-----END CERTIFICATE-----$/.test(certificate)) {
      throw new Error("此处只接受一张根证书，请勿上传私钥或证书链。");
    }
    const inventory = [...$("fleet-inventory").children].map(group =>
      Object.fromEntries([...group.querySelectorAll("input")].map(input => [input.name,input.value.trim()])));
    if (!fleetCurrent(version)) return;
    const plan = {format:"sahara-fleet-plan-v1", ca:btoa(String.fromCharCode(...raw)),
      origin:location.origin, minutes:Number($("fleet-minutes").value), nodes:inventory};
    fleetNotice("正在生成加密文件…");
    const response = await api("/api/v1/fleet/prepare", {method:"POST", body:JSON.stringify(plan)});
    const data = new TextEncoder().encode((await response.text()).trimEnd());
    const batch = await readFleetArchive(data);
    const digest = await fleetHash(data);
    if (!fleetCurrent(version)) return;
    if (batch.nodes.length !== inventory.length || batch.ca_sha256 !== await fleetHash(raw) ||
        batch.nodes.some((item,i) => ["id","label","recipient"].some(k => item[k] !== inventory[i][k]))) {
      throw new Error("返回的批次与提交的设备清单不一致。");
    }
    if (!fleetCurrent(version)) return;
    saveFleetFile(batch.batch_id + ".fleet.json", data);
    fleetNotice("已生成 " + batch.nodes.length + " 份加密配置。请保存后重新选择文件核对，尚未激活。批次 SHA-256 为 " + digest);
  } catch (e) { if (fleetCurrent(version)) fleetNotice(fleetError(e), true); }
  finally { if (fleetCurrent(version)) $("fleet-prepare").disabled = false; }
});
function showFleetBatch(saved, status) {
  const {batch:b, digest, version} = saved;
  if (status.batch_id !== b.batch_id || status.digest !== digest || status.nodes.length !== b.nodes.length ||
      status.nodes.some((item,i) => item.id !== b.nodes[i].id)) throw new Error("控制中心核对结果与本地文件不一致。");
  const active = status.state === "active";
  const timely = Date.now() < b.expires * 1000;
  const canDeliver = timely && active;
  $("fleet-state").textContent = (fleetLabels[status.state] || "状态未知") + " · " + b.nodes.length + " 台";
  $("fleet-created").textContent = "批次 " + b.batch_id + " · 首次安装截止 " + fmtTime(b.expires);
  $("fleet-digest").textContent = "批次 SHA-256   " + digest;
  $("fleet-activate").hidden = status.state !== "prepared";
  $("fleet-devices").replaceChildren();
  b.nodes.forEach((item,i) => {
    const card = node("section");
    card.className = "fleet-device";
    card.append(node("h4", item.id + " · " + item.label + " · " + fleetLabels[status.nodes[i].state]),
      node("code", "设备公钥  " + item.recipient), node("code", "SHA-256  " + item.sha256));
    if (canDeliver) card.append(actionButton("下载 " + item.id + " 的配置", () => {
      if (!fleetCurrent(version) || fleetReview !== saved || Date.now() >= b.expires * 1000) {
        fleetNotice("请重新核对安装期限和注册状态。",true);
        return;
      }
      saveFleetFile("node-" + item.id + ".fleet.age", fleetBytes(item.bundle));
    }));
    $("fleet-devices").append(card);
  });
  fleetReview = saved;
  $("fleet-result").hidden = false;
  fleetNotice(active ? (timely ? "注册已完成。请交付各自的配置并在节点列表核对心跳。" : "首次安装期限已过。已注册的设备仍保留原身份。") :
    status.state === "prepared" ? "批次校验通过。请逐台核对编号和公钥后再激活。" : "该批次无法激活。请核对有效期、节点变更和剩余名额。");
}
onTask($("fleet-review"), "click", async () => {
  invalidateFleet();
  const version = fleetGeneration;
  $("fleet-review").disabled = true;
  try {
    const file = $("fleet-saved").files[0];
    if (!file || file.size > 2*1024*1024 || !file.name.endsWith(".fleet.json")) throw new Error("请选择不超过 2 MiB 的 .fleet.json 批次文件。");
    const data = new Uint8Array(await file.arrayBuffer());
    const batch = await readFleetArchive(data), digest = await fleetHash(data);
    const body = new TextDecoder().decode(data);
    if (!fleetCurrent(version)) return;
    const status = await json("/api/v1/fleet/status", {method:"POST", body});
    if (fleetCurrent(version)) showFleetBatch({batch,body,digest,version},status);
  } catch (e) { if (fleetCurrent(version)) fleetNotice(fleetError(e),true); }
  finally { if (fleetCurrent(version)) $("fleet-review").disabled = false; }
});
onTask($("fleet-activate"), "click", async () => {
  const saved = fleetReview;
  if (!saved || !fleetCurrent(saved.version) || !confirm("确认已保存原批次，且已逐台核对公钥？将一次注册这 " + saved.batch.nodes.length + " 台设备。")) return;
  $("fleet-activate").disabled = true;
  $("fleet-review").disabled = true;
  try {
    const status = await json("/api/v1/fleet/activate", {method:"POST", body:saved.body, headers:{"X-Sahara-Fleet-Confirm":saved.digest}});
    if (fleetCurrent(saved.version)) showFleetBatch(saved,status);
    if (fleetCurrent(saved.version) && status.state === "active") {
      await loadNodes().catch(() => { if (fleetCurrent(saved.version)) fleetNotice("注册已完成，节点状态刷新失败，请稍后刷新。", true); });
    }
  } catch (e) {
    if (fleetCurrent(saved.version)) {
      invalidateFleet();
      fleetNotice(fleetError(e) + " 无法确认激活结果，请用同一文件核对批次。",true);
    }
  } finally { if (fleetCurrent(saved.version)) $("fleet-review").disabled = false; }
});
$("fleet-add").addEventListener("click", addFleetDevice);
$("fleet-reset").addEventListener("click", () => {clearFleetView(); $("fleet-panel").open = true;});
$("fleet-saved").addEventListener("change", invalidateFleet);
$("logout").addEventListener("click", clearFleetView);
$("fleet-origin").textContent = location.origin;
$("fleet-console").hidden = location.protocol !== "https:" || !window.crypto?.subtle;
$("fleet-unavailable").hidden = !$("fleet-console").hidden;
addFleetDevice();
