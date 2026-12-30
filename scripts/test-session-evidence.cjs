"use strict";

// Run with plain Node. No browser, persistence or network access.
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

class Element {
  constructor(tag, value = "") {
    this.tag = tag;
    this.textContent = value;
    this.children = [];
  }
  setAttribute(key, value) { this[key] = value; }
  append(...nodes) {
    for (const n of nodes) n.parent = this;
    this.children.push(...nodes);
  }
  replaceChildren() { this.children = []; }
  before(...nodes) {
    this.parent.children.splice(this.parent.children.indexOf(this), 0, ...nodes);
  }
  remove() { this.isConnected = false; }
  all() { return [this, ...this.children.flatMap(child => child.all())]; }
  text() { return this.all().map(item => item.textContent).join(" "); }
  focus() {}
}

const state = {tab:"sessions", selected:"fixture", token:"fixture", evidenceGeneration:1};
const window = {addEventListener(type, fn) { this[type] = fn; }}, document = {hidden:false};
let panel, response, english = false;
const calls = [];
const anchor = {after(el) { panel = el; el.isConnected = true; }};
const buttons = () => panel.all().filter(el => el.tag === "button");
vm.runInNewContext(fs.readFileSync(path.resolve(__dirname, "../internal/control/web/session-evidence.js"), "utf8"), {
  window, document, state, $:id => id === "session-path" && anchor,
  consoleText:(zh, en) => english ? en : zh,
  node:(tag, value) => new Element(tag, value),
  json:(url, options) => {
    calls.push([url, JSON.stringify(options)]);
    return response();
  }
});
const view = window.sessionProvenance;
const signal = (group, kind, value) => ({group, kind, label:kind, value, basis:"synthetic basis", reliability:"low"});
const report = {
  status:"available", checked_at:1800000000,
  observations:[signal("site","protocol","HTTP"), signal("site","cadence","local timing")],
  claims:[signal("http","http_ua","claimed"), signal("http","http_header","claimed")],
  conflicts:[signal("http","http_consistency","inconsistent")],
  missing:[signal("gateway","vpn","not available"),
    {...signal("feed","tor","expired"), published_at:1600000000, expires_at:1700000000, expired:true, version:"v1"}]
};
const advisory = {status:"listed", manual_review:true, source:"CISA KEV", catalog_version:"1.0",
  date_released:"2025-01-02", items:[{cve_id:"CVE-2099-0000", date_added:"2025-01-01", product:"Fixture", vendor:"Example"}]};
const data = {session_id:"fixture", sources:report, public_advisories:advisory};
const extra = {...report, observations:[signal("evidence","egress","additional record")], unrelated:"never render"};

(async () => {
  for (const role of ["administrator","analyst",null]) {
    state.operator = role && {role};
    state.requireEvidenceApproval = true;
    view.render(data);
    assert.equal(buttons().length, 0);
  }
  state.operator = {role:"evidence"};
  view.render(data);
  assert.equal(calls.length, 0);
  assert.equal(panel.id, "session-evidence");
  const summary = panel.all().filter(n => n.tag === "summary").map(n => n.text()).join(" ");
  assert.match(summary, /声明 2 · 冲突 1/);
  assert.match(summary, /已过期/);
  assert.match(summary, /本站异常待复核/);
  for (const fragment of ["独立证据组 4 · 有观测 1 · 仅声明 1 · 待补 2", "synthetic basis", "依据强度 · 弱",
    "DNS", "原始值不上传", "2023-11-14", "版本 v1", "CVE-2099-0000", "CISA KEV"]) {
    assert.ok(panel.text().includes(fragment), fragment);
  }
  const opted = [signal("self","self_language","自报一致"), signal("self","self_time","自报未知")];
  assert.doesNotMatch(panel.text(), /自愿分享/);
  view.render({...data, sources:{...report, claims:[...report.claims, opted[0]]}});
  assert.doesNotMatch(panel.text(), /自报一致/);
  view.render({...data, sources:{...report, claims:[...report.claims, ...opted]}});
  assert.match(panel.text(), /自报一致.*自报未知/);
  assert.match(panel.text(), /独立证据组 4 · 有观测 1 · 仅声明 1 · 待补 2/);
  view.render(data);

  const [read, hide] = buttons();
  response = () => extra;
  await read.onclick();
  assert.deepEqual(calls, [["/api/v1/sessions/fixture/source-identity?context=signals", '{"method":"POST"}']]);
  assert.match(panel.text(), /additional record/);
  assert.doesNotMatch(panel.text(), /never render|local timing/);
  hide.onclick();
  assert.match(panel.text(), /local timing/);
  assert.doesNotMatch(panel.text(), /additional record/);

  response = () => ({...report, observations:[signal("evidence","egress","verified")], missing:[],
    claims:[{...signal("gateway","vpn","out of date"), expires_at:report.checked_at}],
    conflicts:[signal("feed","indicator","check manually")]});
  await read.onclick();
  assert.match(panel.text(), /独立证据组 3 · 有观测 1 · 仅声明 0 · 待补 2/);
  assert.match(panel.text(), /已过期/);
  response = () => { throw {status:403}; };
  await read.onclick();
  assert.match(panel.text(), /审批状态/);
  assert.doesNotMatch(panel.text(), /out of date|check manually/);
  assert.equal(read.disabled, false);
  let finish;
  response = () => new Promise(resolve => { finish = resolve; });
  const pending = read.onclick();
  await read.onclick();
  assert.equal(calls.length, 4);
  state.evidenceGeneration++;
  view.hide();
  finish(extra);
  await pending;
  assert.doesNotMatch(panel.text(), /additional record/);

  const previous = panel;
  const late = read.onclick();
  state.selected = "next";
  view.render({session_id:"next", public_advisories:{status:"unavailable", manual_review:true}});
  view.render(data);
  finish(extra);
  await late;
  assert.equal(previous.isConnected, false);
  assert.doesNotMatch(panel.text(), /additional record|CVE-2099/);
  assert.match(panel.text(), /无法计算证据覆盖/);
  assert.match(panel.text(), /本站异常待复核/);

  english = true;
  window["sahara:language"]();
  assert.match(panel.text(), /Source evidence and advisories/);
  state.operator = null;
  state.requireEvidenceApproval = false;
  for (const [status, caption] of [["not_listed","Not in this edition"], ["no_references","No explicit references"]]) {
    view.render({session_id:"next", public_advisories:{status, manual_review:true}});
    assert.ok(panel.text().includes(caption));
    assert.match(panel.text(), /Local anomaly under review/);
    assert.equal(buttons().length, 2);
  }
  view.clear();
  assert.equal(panel.isConnected, false);
  console.log("Session evidence fixtures passed");
})().catch(err => { console.error(err); process.exitCode = 1; });
