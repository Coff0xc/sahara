// Local regression tests for evidence lifetime; no server, credentials or network.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const test = require('node:test');

const web = name => fs.readFileSync(path.join(__dirname, '../internal/control/web', name), 'utf8');
const source = web('aidecoy.js');
const tasks = web('tasks.js');

test('the console loads task registration before both deferred consumers', () => {
  const tags = [...web('index.html').matchAll(/<script\b[^>]*>/g)].map(m => m[0]);
  const indices = ['tasks.js', 'app.js', 'aidecoy.js'].map(file => {
    const matches = tags.filter(tag => tag.includes('src="/assets/' + file + '"'));
    assert.equal(matches.length, 1, file);
    assert.match(matches[0], /\bdefer\b/);
    assert.doesNotMatch(matches[0], /\basync\b/);
    return tags.indexOf(matches[0]);
  });
  assert.ok(indices[0] < indices[1] && indices[1] < indices[2]);
});

function deferred() {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return {promise, resolve, reject};
}
function fixture() {
  class Element {
    constructor() { this.children = []; this.textContent = ''; this.hidden = false; this.listeners = new Map(); this.attributes = new Map(); this.dataset = {}; }
    append(...items) { this.children.push(...items); }
    replaceChildren(...items) { this.children = items; }
    setAttribute(name, value) { this.attributes.set(name, value); }
    getAttribute(name) { return this.attributes.get(name); }
    removeAttribute(name) { this.attributes.delete(name); }
    before() {}
    addEventListener(type, handler) { const list = this.listeners.get(type) || []; list.push(handler); this.listeners.set(type, list); }
    dispatch(type) { return Promise.all((this.listeners.get(type) || []).map(handler => handler({currentTarget: this}))); }
  }
  const nav = [new Element(), new Element()];
  nav[0].dataset.tab = 'aidecoy'; nav[1].dataset.tab = 'overview';
  const elements = {refresh: new Element(), logout: new Element(), 'task-line': new Element()};
  const document = new Element(); document.hidden = false;
  document.querySelector = selector => selector.includes('data-tab') ? nav[0] : new Element();
  document.querySelectorAll = () => nav;
  const context = vm.createContext({
    workspaceTitles: {}, workspaceDescriptions: {}, document, window: new Element(),
    state: {token: 'test-session', tab: 'aidecoy'},
    $: id => elements[id], num: value => String(value), notify() {},
    node: (_tag, text) => { const element = new Element(); if (text !== undefined) element.textContent = text; return element; },
    actionButton: (_text, callback) => { const button = new Element(); button.callback = callback; return button; },
    json: async () => { throw Error('unexpected request'); },
  });
  vm.runInContext(tasks, context);
  vm.runInContext(source, context);
  const evaluate = code => vm.runInContext(code, context);
  const overview = {configured: true, stats: {events: 1, capacity: 100, remaining: 99}, items: [{event_id: 'test-event', placement_id: 'test-placement', credential_id: 'test-credential', operation: 'inference_requested', outcome: 'accepted', occurred_at: '2026-01-01T00:00:00Z', message_count: 1, tool_count: 0, tool_call_count: 0}]};
  const load = async (data = overview) => { context.json = async () => data; await evaluate('loadAIDecoy()'); };
  const reveal = () => evaluate('aiRows.children[0].children[4].children[0].callback()');
  const clear = () => { assert.equal(evaluate('aiEvidence.textContent'), ''); assert.equal(evaluate('aiEvidence.hidden'), true); };
  return {context, document, elements, evaluate, load, reveal, clear};
}

test('operational warnings are visible and cleared when deployment is absent', async () => {
  const f = fixture();
  await f.load({configured: true, stats: {events: 80, capacity: 100, remaining: 20}, items: [],
    warnings: ['journal_capacity_high', 'placements_without_active_credentials', 'unknown-code'],
    credentials: {active: 0, expired: 1, revoked: 0, uncovered_placements: 1, placements: [{placement_id: 'test-placement', active: 0}]}});
  assert.equal(f.evaluate('aiWarnings.children.length'), 2);
  assert.match(f.evaluate('aiScenario.children[1].textContent'), /配置文件/);
  assert.match(f.evaluate('aiScenario.children[2].textContent'), /无可用凭据/);
  await f.load({configured: false});
  assert.equal(f.evaluate('aiWarnings.children.length'), 0);
  assert.equal(f.evaluate('aiScenario.children.length'), 0);
});

test('the request summary distinguishes declarations from execution and clears stale data', async () => {
  const f = fixture();
  await f.load({configured:true, stats:{events:1,capacity:8,remaining:7},
    items:[{operation:'inference_requested',tool_call_count:2,outcome:'accepted'}]});
  assert.match(f.evaluate('aiAdvice.children[1].textContent'), /含调用声明 1/);
  assert.match(f.evaluate('aiAdvice.children[2].textContent'), /无法证明工具已执行/);
  f.context.json = async () => { throw Error('offline'); };
  await assert.rejects(f.evaluate('loadAIDecoy()'));
  assert.equal(f.evaluate('aiAdvice.children.length + aiRows.children.length'), 0);
  assert.match(f.evaluate('aiStatus.textContent'), /状态未知/);
  assert.match(f.evaluate('internalAgentAdvice([],true)'), /第一页/);
  assert.match(f.evaluate('internalAgentAdvice([],false)'), /积压未知/);
  assert.match(f.evaluate('internalAgentAdvice([{reasons:["baseline_missing"]}],false)'), /缺少基线 1/);
});

test('owned scope accepts only the declared contract and rejects ambiguous fields locally', () => {
  const context = vm.createContext({});
  vm.runInContext(web('ai-trials.js').split('const aiTrials =')[0], context);
  const check = context.checkTrialScope;
  const scope = {site:'1'.repeat(32),protocol:'mcp',baseline:'a'.repeat(40),candidate:'b'.repeat(40),
    authorization_sha256:'c'.repeat(64),snapshot_sha256:'d'.repeat(64),permissions_sha256:'e'.repeat(64),toolset_sha256:'f'.repeat(64)};
  const raw = JSON.stringify(scope);
  assert.equal(JSON.stringify(check(raw).application), raw);
  for (const field of Object.keys(scope)) assert.equal(check({...scope,[field]:'INVALID'}).field,field);
  assert.equal(check({...scope,candidate:scope.baseline}).field,'candidate');
  for(const text of ['null','[]','{',raw.replace('{','{"s\\u0069te":"untrusted",'),
    JSON.stringify({...scope,unknown:'untrusted'})]) {
    assert.ok(check(text).error);
    assert.doesNotMatch(check(text).error,/untrusted/);
  }
  const trial={status:'open',accepted_events:0};
  assert.match(context.trialNextStep(trial),/尚无适配器/);
  trial.enrollment={};
  assert.match(context.trialNextStep(trial),/尚无回执/);
  trial.accepted_events=1;
  trial.arms={control:{events:1}};
  assert.match(context.trialNextStep(trial),/仅一组/);
  trial.arms.treatment={events:1};
  assert.match(context.trialNextStep(trial),/时序校验未通过/);
  trial.timeline_complete=true;
  assert.match(context.trialNextStep(trial),/可封存/);
  const pair={arms:[{outcome:'success'},{outcome:'failure'}]};
  assert.match(context.trialPairAdvice(pair),/仅对照组成功/);
  pair.arms[1].over_budget=true;
  assert.match(context.trialPairAdvice(pair),/仍未决/);
});

test('refresh immediately clears evidence even when the refresh fails', async () => {
  const f = fixture(); await f.load();
  f.context.json = async () => ({peer_ip: '192.0.2.1', excerpt: 'private-one'});
  await f.reveal();
  const pending = deferred(); f.context.json = () => pending.promise;
  const refresh = f.evaluate('loadAIDecoy()');
  try { f.clear(); } finally { pending.reject(Error('offline')); await assert.rejects(refresh); }
  f.clear();
});

test('toolbar refresh clears evidence while the shared task handler is busy', async () => {
  const f = fixture(); await f.load();
  f.context.json = async () => ({peer_ip: '192.0.2.1', excerpt: 'private-one'});
  await f.reveal();
  const pending = deferred(); f.context.json = () => pending.promise;
  const refresh = f.elements.refresh.dispatch('click');
  try {
    f.clear();
    assert.equal(f.elements.refresh.getAttribute('aria-busy'), 'true');
    assert.equal(f.elements['task-line'].getAttribute('aria-busy'), 'true');
  } finally {
    pending.reject(Error('offline'));
    await refresh;
  }
  f.clear();
  assert.equal(f.elements.refresh.getAttribute('aria-busy'), undefined);
  assert.equal(f.elements['task-line'].getAttribute('aria-busy'), undefined);
});

test('opening another event clears old evidence before failure', async () => {
  const f = fixture(); await f.load();
  f.context.json = async () => ({peer_ip: '192.0.2.1', excerpt: 'private-one'});
  await f.reveal();
  const pending = deferred(); f.context.json = () => pending.promise;
  const reveal = f.reveal();
  try { f.clear(); } finally { pending.reject(Error('offline')); await reveal; }
  f.clear();
});

test('hidden document clears evidence and invalidates a late response', async () => {
  const f = fixture(); await f.load();
  f.context.json = async () => ({peer_ip: '192.0.2.1', excerpt: 'private-one'});
  await f.reveal();
  f.document.hidden = true; f.document.dispatch('visibilitychange');
  f.clear();
  f.document.hidden = false;
  const pending = deferred(); f.context.json = () => pending.promise;
  const reveal = f.reveal();
  f.document.hidden = true; f.document.dispatch('visibilitychange');
  pending.resolve({peer_ip: '192.0.2.2', excerpt: 'late-private'});
  await reveal; f.clear();
});

test('pagehide and logout discard loaded evidence and pending reads', async () => {
  const f = fixture(); await f.load();
  f.context.json = async () => ({peer_ip: '192.0.2.1', excerpt: 'private-one'});
  await f.reveal();
  f.context.window.dispatch('pagehide'); f.clear();
  const pending = deferred(); f.context.json = () => pending.promise;
  const reveal = f.reveal();
  f.context.state.token = ''; f.elements.logout.dispatch('click');
  pending.resolve({peer_ip: '192.0.2.2', excerpt: 'late-private'});
  await reveal; f.clear();
  assert.equal(f.evaluate('aiRows.children.length'), 0);
});

test('overlapping actions keep busy status until the final failure settles', async () => {
  const {elements, evaluate, context} = fixture();
  const a = deferred(), b = deferred();
  context.work = [a.promise, b.promise];
  evaluate("onTask($('refresh'), 'check', () => work.shift())");
  const handler = elements.refresh.listeners.get('check')[0];
  const first = handler(), second = handler();
  a.resolve(); await first;
  for (const target of [elements.refresh, elements['task-line']]) assert.equal(target.getAttribute('aria-busy'), 'true');
  b.reject(Error('offline')); await assert.rejects(second, /offline/);
  for (const target of [elements.refresh, elements['task-line']]) assert.equal(target.getAttribute('aria-busy'), undefined);
});
