// Synthetic browser only. No host language, local time zone, or network reads.
"use strict";
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const script = fs.readFileSync(path.join(__dirname, "../internal/sensor/industry_environment.js"), "utf8");

function element(tag) {
  return {
    tag, children: [], events: {},
    append(...items) { this.children.push(...items); },
    replaceChildren(...items) { this.children = items; },
    setAttribute() {},
    addEventListener(name, fn) { this.events[name] = fn; }
  };
}

function test({language, locale, zone, instant, offset, noIntl}, expectedLanguage, expectedTime) {
  const host = element("div");
  let reads = 0;
  const document = {
    createElement: element,
    getElementById(id) { assert.equal(id, "environment"); return host; }
  };
  class Clock extends Date {
    constructor() { super(instant); reads++; }
    getTimezoneOffset() { return offset; }
  }
  class Format {
    constructor(lang, options) {
      reads++;
      if (options) this.format = new Intl.DateTimeFormat(lang, options);
    }
    resolvedOptions() {
      return this.format?.resolvedOptions() ?? {locale, timeZone: zone};
    }
    formatToParts(date) { return this.format.formatToParts(date); }
  }
  let pagehide;
  const choice = vm.runInNewContext(script + "\nenvironmentChoice;", {
    window:{addEventListener(name, fn) { assert.equal(name, "pagehide"); pagehide = fn; }},
    document, Date: Clock,
    navigator: {get language() { reads++; return language; }},
    Intl: noIntl ? undefined : {DateTimeFormat: Format, Locale: Intl.Locale}
  });
  const [details] = host.children;
  const [summary, explanation, , button, result] = details.children;
  assert.match(summary.textContent, /可跳过/);
  assert.match(explanation.textContent, /原始值不上传/);
  assert.equal(choice(element("form")), null);
  details.open = true;
  details.events.toggle();
  button.events.click({isTrusted: false});
  assert.equal(reads, 0);
  assert.deepEqual(result.children, []);
  button.events.click({isTrusted: true});
  assert.equal(result.children[0].textContent, "界面语言与日期格式语言 · " + expectedLanguage);
  assert.equal(result.children[1].textContent, "当前时区与时间偏移 · " + expectedTime);
  const text = result.children.map(el => el.textContent).join("");
  for (const value of [language, locale, zone, instant]) {
    if (value) assert.equal(text.includes(value), false);
  }
  const cmd = Object.freeze({action:"create", request_id:"example"});
  function prepare(checked, trusted = true) {
    const form = element("form");
    const consent = choice(form);
    const box = form.children[0].children[0];
    assert.equal(box.checked, false);
    box.checked = checked;
    box.events.click({isTrusted:trusted, preventDefault() { box.checked = false; }});
    return consent;
  }
  assert.equal(prepare(false)(cmd), cmd);
  assert.equal(prepare(true, false)(cmd), cmd);
  const workspace = {action:"workspace_open", request_id:"example"};
  assert.equal(prepare(true)(workspace), workspace);
  const once = prepare(true);
  const payload = once(cmd);
  const codes = {"一致":"match","不一致":"mismatch","未知":"unknown"};
  assert.deepEqual({...payload}, {...cmd, self_language: codes[expectedLanguage], self_time: codes[expectedTime]});
  assert.equal(once(cmd), cmd);
  assert.equal(choice(element("form")), null);
  button.events.click({isTrusted:true});
  const stale = prepare(true);
  pagehide();
  assert.equal(stale(cmd), cmd);
  button.events.click({isTrusted:true});
  details.open = false;
  details.events.toggle();
  assert.deepEqual(result.children, []);
}

const summer = {
  language:"en-CA", locale:"en-US", zone:"America/New_York",
  instant:"2026-07-15T12:00:00Z", offset:240
};
test(summer, "一致", "一致");
test({...summer, instant:"2026-01-15T12:00:00Z", offset:300}, "一致", "一致");
test({...summer, language:"zh-Hans", offset:300}, "不一致", "不一致");
test({...summer, zone:"Asia/Kathmandu", offset:-345}, "一致", "一致");
test({...summer, zone:"UTC", offset:0, language:"und"}, "未知", "一致");
test({...summer, zone:"Invalid/Zone"}, "一致", "未知");
test({...summer, noIntl:true}, "未知", "未知");
console.log("Industry environment self-check passed (7 synthetic cases).");
