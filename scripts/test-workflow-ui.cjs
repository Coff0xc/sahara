const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');
const {chromium} = require('playwright');

const root = path.join(__dirname, '../internal/control/web');
// Expose only flat assets declared by the embedded console, including deferred modules.
const staticTypes = {js: 'text/javascript', css: 'text/css', svg: 'image/svg+xml', jpg: 'image/jpeg'};
const assets = new Map([['/', ['index.html', 'text/html']]]);
const html = fs.readFileSync(path.join(root, 'index.html'), 'utf8');
for (const [, file, type] of html.matchAll(/(?:src|href)="\/assets\/([a-z0-9-]+\.(js|css|svg|jpg))"/g)) {
  assets.set('/assets/' + file, [file, staticTypes[type]]);
}
const now = 1780585200;
const token = 'a'.repeat(48);
const operatorKey = 'op1.' + 'synthetic-ui-test-'.repeat(3);
const operatorPassword = 'synthetic-ui-password';
const event = (event_id, session_id, protocol, stages, offset) => ({
  event_id, session_id, protocol, stages, received_at: now + offset, evidence_source: 'event',
  sensor_id: 'pilot-' + (protocol === 'mcp' ? 'http' : protocol), node_id: 'pilot',
  scenario_version: 'artifact-search@1', risk_rule_version: 'permission-risk-v1',
});
const httpEvent = event('http-origin', 'web', 'http', ['issuance'], 1);
const sshEvent = event('ssh-issuer', 'shell', 'ssh', ['issuance'], 2);
const mcpEvent = event('mcp-receipt', 'receipt', 'mcp', ['receipt', 'redemption'], 3);
const verified = (origin, destination) => ({
  origin_event_id: origin.event_id, origin_session_id: origin.session_id,
  destination_event_id: destination.event_id, destination_session_id: destination.session_id, association: 'verified_reference',
});
const scenarios = {
  receipt: {entry: 'http', events: [httpEvent, sshEvent, mcpEvent], edges: [verified(httpEvent, sshEvent), verified(sshEvent, mcpEvent)], gaps: []},
  direct: {entry: 'ssh', events: [sshEvent, mcpEvent], edges: [verified(sshEvent, mcpEvent)], gaps: []},
  missing: {entry: 'unknown', events: [mcpEvent], edges: [], gaps: ['origin_unavailable']},
};
const summary = (session_id, entry, scenario_version, risk_level, gap_count) =>
  ({session_id, entry, scenario_version, risk_level, gap_count, last_event_at: now});
const signedWire = '{"payload":{"events":[{"created":1780585200.0}],"page":{"has_more":false,"after":0,"next_seq":1}},"signature":"wire-fixture"}\n';
const overview = {
  counters: {sessions: 3, interactions: 9, planted: 0, alerts_open: 0}, policy: {mode: 'observe'},
  states: {}, sensors: [], timeline: [], server_time: now,
};

function fixture() {
  const hooks = {wait: null, deny: false, sourceReads: 0, overviewThrottle: 0, overviewRequests: 0};
  const server = http.createServer(async (request, response) => {
    const url = new URL(request.url, 'http://127.0.0.1');
    const file = assets.get(url.pathname);
    if (file) {
      response.writeHead(200, {'Content-Type': file[1]});
      response.end(fs.readFileSync(path.join(root, file[0])));
      return;
    }
    const send = (value, status = 200) => {
      response.writeHead(status, {'Content-Type': 'application/json', 'Cache-Control': 'no-store'});
      response.end(JSON.stringify(value));
    };
    if (url.pathname === '/api/v1/operator/session' && request.method === 'POST') {
      let raw = '';
      for await (const chunk of request) raw += chunk;
      if (request.headers.authorization !== `Bearer ${operatorKey}` ||
          JSON.parse(raw).password !== operatorPassword) {
        send({detail: {code: 'unauthorized'}}, 401);
      } else {
        send({token, idle_seconds: 3600, session: {
          account: {id: 'test-admin', role: 'administrator'},
          expires_at: new Date(Date.now() + 3600000).toISOString(),
        }});
      }
      return;
    }
    if (request.headers.authorization !== `Bearer ${token}` || hooks.deny) {
      send({detail: {code: 'unauthorized'}}, 401);
      return;
    }
    if (url.pathname === '/api/v1/operator/session' && request.method === 'DELETE') {
      // Simulate a temporarily unavailable logout endpoint. The browser must
      // immediately clear local state even when remote logout cannot finish.
      send({detail: {code: 'unavailable'}}, 503);
    } else if (url.pathname === '/api/v1/overview') {
      hooks.overviewRequests++;
      if (hooks.overviewThrottle > 0) {
        hooks.overviewThrottle--;
        send({detail: {code: 'rate_limited'}}, 429);
      } else send(overview);
    } else if (url.pathname === '/api/v1/scenario-deployments') {
      send({items: [{scenario_id: 'artifact-search', node_id: 'pilot', desired_revision: 2,
        desired_sha256: 'a'.repeat(64), state: 'cleanup_requested'}], verification_available: false});
    } else if (url.pathname === '/api/v1/workflow-timeline') {
      const versions = ['artifact-search@1', 'data-catalog@2'];
      const filters = url.searchParams;
      const items = [
        summary('receipt', 'http', versions[0], 'low', 0),
        summary('direct', 'ssh', versions[1], 'medium', 0),
        summary('missing', 'unknown', versions[0], 'unknown', 1),
      ].filter(row => (!filters.has('version') || row.scenario_version === filters.get('version')) &&
        (!filters.has('risk') || row.risk_level === filters.get('risk')) &&
        (!filters.has('gap') || row.session_id === 'missing') &&
        (!filters.has('stage') || row.session_id === 'receipt'));
      send({versions, items, has_more: false});
    } else if (url.pathname === '/api/v1/nodes' || url.pathname === '/api/v1/sessions') {
      send({items: [], limit: 30});
    } else {
      const session = url.pathname.match(/^\/api\/v1\/sessions\/([^/]+)(?:\/([^/]+))?$/);
      if (!session || !scenarios[session[1]]) {
        send({}, 404);
        return;
      }
      const [, id, action] = session;
      if (action === 'analysis') {
        if (hooks.wait) await hooks.wait;
        send({session_id: id, workflow_tasks: [{
          ...scenarios[id], scenario_version: 'artifact-search@1', definition_version: 'workflow-evidence-v2', risk_level: 'low',
        }], related_sessions: [{id: 'direct', sensor_id: 'pilot-ssh', transport: 'ssh'}], limitations: []});
      } else if (action === 'report') {
        if (hooks.wait) await hooks.wait;
        response.writeHead(200, {'Content-Type': 'application/json'});
        response.end(signedWire);
      } else if (action === 'source-identity') {
        hooks.sourceReads++;
        send({status: 'unavailable', items: []});
      } else if (action === 'source-rules') {
        send({items: []});
      } else {
        send({id, transport: 'http', classification: 'unknown', steps: 0, signals: [], events: [], next_seq: 0});
      }
    }
  });
  return {server, hooks};
}

const pageErrors = [];
const settings = [
  {name: 'desktop English', width: 1440, locale: 'en-GB', keyboard: false},
  {name: 'narrow Chinese', width: 390, locale: 'zh-CN', keyboard: false},
  {name: 'keyboard English', width: 1024, locale: 'en-US', keyboard: true},
];
const focusEvent = page => page.evaluate(() => document.activeElement.dataset.workflowEvent);
const waitFor = async (page, selector) => page.locator(selector).first().waitFor({state: 'visible'});
async function setup(browser, url, options, omitTimeline = false) {
  const page = await browser.newPage({viewport: {width: options.width, height: 900}, locale: options.locale, timezoneId: 'Pacific/Auckland'});
  page.on('pageerror', err => pageErrors.push(err.message));
  if (omitTimeline) await page.route('**/assets/workflow-timeline.js', route => route.fulfill({status: 429}));
  await page.goto(url);
  await page.locator('#token').fill(options.namedAdmin ? operatorKey : token);
  if (options.namedAdmin) await page.locator('#operator-password').fill(operatorPassword);
  await page.locator('#login-form button[type=submit]').click();
  await waitFor(page, '.nav-button[data-tab="workflow"]');
  assert.deepEqual(await page.locator('.nav-button').evaluateAll(buttons => buttons.map(button => button.dataset.tab)),
    ['enterprise', 'overview', 'model-access', 'assistant', 'automation', 'alerts', 'event-search', 'aidecoy',
      'external-observations', 'case-queue', 'sessions', 'workflow', 'evidence-access', 'swarm', 'scenarios', 'operations',
      'defense', 'ai-trials', 'nodes', 'agents', 'policy', 'sources', 'ops-report', 'queue-review',
      'audit', 'operators', 'approvals']);
  assert.deepEqual(await page.locator('.nav-button[hidden]').evaluateAll(buttons => buttons.map(button => button.dataset.tab)),
    ['enterprise', 'evidence-access', 'approvals']);
  return page;
}

async function assess(browser, url, options) {
  const page = await setup(browser, url, options);
  const start = performance.now();
  let checks = 0;
  const open = async locator => {
    checks++;
    if (options.keyboard) {
      await locator.focus();
      await page.keyboard.press('Enter');
    } else await locator.click();
  };
  try {
    await open(page.locator('.nav-button[data-tab=assistant]'));
    await waitFor(page, '#assistant-panel');
    assert.equal(new URL(page.url()).hash, '#work/assistant');
    assert.equal(await page.locator('dialog[open]').count(), 0);
    assert.equal(await page.locator('#ask-sahara').getAttribute('aria-controls'), 'assistant-panel');
    await open(page.locator('[data-tab=workflow]'));
    await waitFor(page, '#workflow-index article');
    const zh = options.locale.startsWith('zh');
    assert.equal(await page.locator('#workflow-panel').getAttribute('lang'), zh ? 'zh-CN' : 'en');
    assert.match(await page.locator('#footer-timezone').innerText(), /UTC/);
    assert.match(await page.locator('#workflow-index article').first().innerText(), /UTC/);
    const filters = page.locator('#workflow-filters');
    for (const [name, value] of [['stage', 'receipt'], ['risk', 'low'], ['version', 'artifact-search@1']]) {
      const expected = page.waitForResponse(response => new URL(response.url()).searchParams.get(name) === value);
      checks++;
      const element = filters.locator(`#workflow-${name}`);
      if (options.keyboard) {
        await element.focus();
        const position = await element.locator('option').evaluateAll((items, selected) => items.findIndex(option => option.value === selected), value);
        await page.keyboard.press('Home');
        for (let i = 0; i < position; i++) await page.keyboard.press('ArrowDown');
        await page.keyboard.press('Tab');
      } else await element.selectOption(value);
      await expected;
    }
    await open(page.locator('#workflow-index article').getByRole('button'));
    await waitFor(page, '[data-workflow-event=mcp-receipt]');
    assert.equal(await focusEvent(page), 'mcp-receipt', 'receipt investigation did not start at the receipt');
    const trace = page.locator('#workflow-trace');
    assert.match(await trace.innerText(), zh ? /已验证交接/ : /Verified handoff/);
    assert.match(await trace.innerText(), zh ? /弱关联/ : /Weak association/);
    await open(page.locator('[data-workflow-event=mcp-receipt] button'));
    assert.equal(await focusEvent(page), 'ssh-issuer');
    await open(page.locator('[data-workflow-event=ssh-issuer] button'));
    assert.equal(await focusEvent(page), 'http-origin');
    const elapsed = Math.round(performance.now() - start);
    const layout = await page.locator('#workflow-trace').evaluate(view => {
      const bounds = view.getBoundingClientRect();
      return bounds.left >= 0 && bounds.right <= innerWidth + 1 && view.scrollWidth <= view.clientWidth + 1;
    });
    assert.equal(layout, true, 'task pane overflows its viewport');
    const skip = page.locator('.skip-link');
    const clip = () => skip.evaluate(link => getComputedStyle(link).clipPath);
    assert.notEqual(await clip(), 'none', 'skip link covered unfocused narrow content');
    await skip.focus();
    assert.equal(await clip(), 'none', 'keyboard skip link did not become visible');
    return {mode: options.name, outcome: 'verified MCP → SSH → HTTP', checks, milliseconds: elapsed};
  } finally {
    await page.close();
  }
}

function gate() {
  let release;
  const promise = new Promise(resolve => { release = resolve; });
  return {promise, release};
}
async function privacy(browser, url, hooks) {
  const page = await setup(browser, url, settings[0]);
  try {
    await page.locator('[data-tab=workflow]').click();
    await waitFor(page, '#workflow-index article');
    await page.locator('#workflow-language').selectOption('zh');
    assert.equal(await page.locator('#workflow-heading').innerText(), '调查任务');
    await page.locator('#workflow-language').selectOption('en');
    await page.locator('#workflow-version').selectOption('data-catalog@2');
    await page.locator('#workflow-index article').getByRole('button').click();
    await waitFor(page, '[data-workflow-event=mcp-receipt]');
    assert.equal(await page.locator('[data-workflow-event=http-origin]').count(), 0);
    assert.equal(await page.getByRole('button', {name: 'Trace issuance · HTTP'}).count(), 0);
    await page.locator('#workflow-back').click();
    await waitFor(page, '#workflow-clear-filters');
    await waitFor(page, '#workflow-index article[data-workflow-session="direct"]');
    assert.equal(await page.evaluate(() => document.activeElement.closest('article')?.dataset.workflowSession), 'direct');
    await page.locator('#workflow-clear-filters').click();
    assert.equal(await page.locator('#workflow-version').inputValue(), '');
    await page.locator('#workflow-gap').selectOption('origin_unavailable');
    await page.locator('#workflow-index article').getByRole('button').click();
    await waitFor(page, '#workflow-trace .workflow-missing');
    assert.equal(await page.locator('#workflow-trace .workflow-verified').count(), 0);

    await page.locator('#workflow-back').click();
    await page.locator('#workflow-gap').selectOption('');
    const pending = gate();
    hooks.wait = pending.promise;
    const begin = page.waitForRequest('**/api/v1/sessions/receipt/analysis');
    await page.locator('#workflow-index article').first().getByRole('button').click();
    await begin;
    await page.evaluate(() => {
      Object.defineProperty(document, 'hidden', {value: true, configurable: true});
      document.dispatchEvent(new Event('visibilitychange'));
    });
    const late = page.waitForResponse('**/api/v1/sessions/receipt/analysis');
    pending.release();
    hooks.wait = null;
    await late;
    assert.equal(await page.locator('#workflow-trace').innerText(), '');
    assert.equal(await page.locator('#workflow-index').innerText(), '');
    await page.evaluate(() => { delete document.hidden; });

    await page.locator('#workflow-reload').click();
    await page.locator('#workflow-index article').first().getByRole('button').click();
    await waitFor(page, '[data-workflow-event=mcp-receipt]');
    await page.getByRole('button', {name: 'Open session for signed export'}).click();
    await waitFor(page, '#export-report');
    assert.equal(hooks.sourceReads, 0, 'navigating from timeline read encrypted source identity');
    const downloaded = page.waitForEvent('download');
    await page.locator('#export-report').click();
    const download = await downloaded;
    assert.equal(fs.readFileSync(await download.path(), 'utf8'), signedWire);

    const pendingReport = gate();
    hooks.wait = pendingReport.promise;
    const requested = page.waitForRequest('**/report?*');
    let unwanted = false;
    page.on('download', () => { unwanted = true; });
    await page.locator('#export-report').click();
    await requested;
    await page.evaluate(() => {
      Object.defineProperty(document, 'hidden', {value: true, configurable: true});
      document.dispatchEvent(new Event('visibilitychange'));
    });
    const responded = page.waitForResponse('**/report?*');
    pendingReport.release();
    hooks.wait = null;
    await responded;
    await page.locator('#export-report').evaluate(button => {
      if (!button.disabled) return;
      return new Promise(resolve => {
        const observer = new MutationObserver(() => { if (!button.disabled) { observer.disconnect(); resolve(); } });
        observer.observe(button, {attributes: true, attributeFilter: ['disabled']});
      });
    });
    assert.equal(unwanted, false, 'hidden page downloaded a late signed export');
    await page.evaluate(() => { delete document.hidden; });

    await page.locator('[data-tab=workflow]').click();
    await waitFor(page, '#workflow-index article');
    await page.locator('#workflow-index article').first().getByRole('button').click();
    await waitFor(page, '[data-workflow-event=mcp-receipt]');
    hooks.deny = true;
    await page.locator('#workflow-back').click();
    await page.getByText('Sign in again to view this task.').waitFor();
    assert.equal(await page.locator('#workflow-trace').innerText(), '');
    hooks.deny = false;
    await page.locator('#workflow-reload').click();
    await page.locator('#workflow-index article').first().getByRole('button').click();
    await waitFor(page, '[data-workflow-event=mcp-receipt]');
    await page.locator('#logout').click();
    assert.equal(await page.locator('#workflow-trace').innerText(), '');
    assert.equal(await page.locator('#workflow-index').innerText(), '');
    await waitFor(page, '#login');
  } finally {
    hooks.deny = false;
    await page.close();
  }
}

async function investigationCasePrivacy(browser, url, logoutStatus) {
  const page = await setup(browser, url, {...settings[1], namedAdmin: true});
  const anchor = '11111111-1111-4111-8111-111111111111';
  const caseID = '22222222-2222-4222-8222-222222222222';
  const pendingCase = gate(), pendingLogout = gate();
  try {
    await page.route('**/api/v1/sessions/receipt/analysis', route => route.fulfill({json: {
      session_id: 'receipt', related_sessions: [], workflow_tasks: [{
        ...scenarios.receipt, events: [{...mcpEvent, event_id: anchor}], edges: [],
        scenario_version: 'artifact-search@1', definition_version: 'workflow-evidence-v2', risk_level: 'low',
      }],
    }}));
    await page.route('**/api/v1/cases', route => {
      assert.deepEqual(route.request().postDataJSON(), {event_id: anchor});
      return route.fulfill({json: {case_id: caseID}});
    });
    await page.route(`**/api/v1/cases/${caseID}?findings=1`, async route => {
      await pendingCase.promise;
      return route.fulfill({json: {
        case: {case_id: caseID, anchor_event_id: anchor, revision: 1},
        facts: [{event_id: anchor, session_id: 'receipt', sequence: 1, action: 'receipt', protocol: 'mcp', stages: ['receipt']}], reviews: [],
        verified_handoffs: [], gaps: [{code: 'handoff_origin_missing', event_id: anchor}],
        reviewed_related_facts: [], shadow_findings: [{result: 'insufficient_evidence', version: 'case-shadow-v1'}],
      }});
    });
    await page.locator('[data-tab=workflow]').click();
    await page.locator('#workflow-index article').first().getByRole('button').click();
    await waitFor(page, `[data-workflow-event="${anchor}"]`);
    const toggle = page.locator(`[data-workflow-event="${anchor}"] summary`);
    await toggle.focus();
    await page.keyboard.press('Enter');
    const investigation = page.getByRole('button', {name: '打开调查案件'});
    await investigation.focus();
    await page.keyboard.press('Enter');
    const panel = page.locator('#case-panel');
    await waitFor(page, '#case-panel');
    assert.equal(await page.evaluate(() => document.activeElement.id), 'case-heading');
    const loaded = page.waitForResponse(`**/api/v1/cases/${caseID}?findings=1`);
    pendingCase.release();
    await loaded;
    await page.getByText('案件修订 1').waitFor();
    await panel.getByText('证据缺口 · 1').click();
    await panel.getByText(`交接起点不可用 · ${anchor}`, {exact: true}).waitFor();
    assert.equal(await panel.evaluate(element => element.scrollWidth <= element.clientWidth), true);
    await page.locator('#workflow-language').selectOption('en');
    await panel.getByRole('heading', {name: 'Investigation case'}).waitFor();
    await panel.getByRole('button', {name: 'Close case'}).click();
    assert.equal(await panel.isVisible(), false);
    assert.equal(await panel.locator('#case-content').textContent(), '');

    const pendingExport = gate();
    await page.route(`**/api/v1/cases/${caseID}/export`, async route => {
      await pendingExport.promise;
      return route.fulfill({json: {format: 'sahara-case-v1'}});
    });
    await page.locator(`[data-workflow-event="${anchor}"] summary`).click();
    await page.getByRole('button', {name: 'Open investigation case'}).click();
    await page.getByText('Case revision 1').waitFor();
    let downloaded = false;
    page.on('download', () => { downloaded = true; });
    const request = page.waitForRequest(`**/api/v1/cases/${caseID}/export`);
    await panel.getByRole('button', {name: 'Download signed case'}).click();
    await request;
    // A named session must discard late exports both after a failed logout
    // and while waiting for a successful logout that will reload the page.
    if (logoutStatus === 204) {
      await page.route('**/api/v1/operator/session', async route => {
        assert.equal(route.request().method(), 'DELETE');
        await pendingLogout.promise;
        await route.fulfill({status: 204});
      });
    }
    const deleting = page.waitForRequest(request =>
      new URL(request.url()).pathname === '/api/v1/operator/session' && request.method() === 'DELETE');
    await page.locator('#logout').click();
    const logout = await deleting;
    assert.equal(logout.headers().authorization, `Bearer ${token}`);
    if (logoutStatus === 503) assert.equal((await logout.response()).status(), 503);
    await waitFor(page, '#login-form');
    assert.equal(await panel.isVisible(), false);
    const responded = page.waitForResponse(`**/api/v1/cases/${caseID}/export`);
    pendingExport.release();
    const lateExport = await responded;
    assert.equal(lateExport.status(), 200);
    assert.equal(await lateExport.finished(), null);
    await page.waitForFunction(() => !document.getElementById('task-line').hasAttribute('aria-busy'));
    assert.equal(await panel.locator('#case-content').textContent(), '');
    assert.equal(downloaded, false, 'logged-out UI downloaded a late signed case');
    if (logoutStatus === 204) {
      const reloaded = page.waitForEvent('load');
      pendingLogout.release();
      assert.equal((await logout.response()).status(), 204);
      await reloaded;
      await waitFor(page, '#login');
      assert.equal(downloaded, false);
    }
  } finally {
    pendingCase.release();
    pendingLogout.release();
    await page.close();
  }
}

async function main() {
  const {server, hooks} = fixture();
  await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
  let browser;
  try {
    const executablePath = process.env.WORKFLOW_CHROMIUM || undefined;
    browser = await chromium.launch({executablePath});
    const url = `http://127.0.0.1:${server.address().port}`;
    const results = [];
    hooks.overviewThrottle = 1;
    const login = await setup(browser, url, settings[0]);
    try {
      assert.equal(hooks.overviewRequests, 2, 'a transient gateway limit should retry once');
      assert.equal(await login.locator('#login-error').innerText(), '');
      assert.equal(await login.locator('#token').inputValue(), '');
      await login.locator('[data-tab=scenarios]').click();
      await waitFor(login, '#scenario-rows tr');
      const assignment = await login.locator('#scenario-rows').innerText();
      assert.match(assignment, /等待节点清理报告/);
      assert.ok(!assignment.includes('a'.repeat(64)));
      await login.locator('[data-tab=workflow]').click();
      await waitFor(login, '#workflow-index article');
      await login.locator('#logout').click();
      assert.equal(await login.locator('#scenario-rows').textContent(), '');
      assert.equal(await login.locator('#workflow-index').textContent(), '');
    } finally {
      await login.close();
    }
    const incomplete = await setup(browser, url, settings[0], true);
    try {
      assert.equal(await incomplete.locator('[data-tab=workflow]').isEnabled(), false);
      await incomplete.locator('#logout').click();
      await waitFor(incomplete, '#login-form');
      assert.equal(await incomplete.locator('#workspace').isVisible(), false);
    } finally {
      await incomplete.close();
    }
    for (const setting of settings) results.push(await assess(browser, url, setting));
    await privacy(browser, url, hooks);
    for (const status of [503, 204]) await investigationCasePrivacy(browser, url, status);
    assert.deepEqual(pageErrors, [], 'unexpected page errors, including when the timeline module is missing');
    const output = {browser: browser.version(), scripted: true, results, privacy: 'passed', caseWorkflow: 'passed'};
    process.stdout.write(JSON.stringify(output, null, 2) + '\n');
    if (process.env.WORKFLOW_UI_RESULT) fs.writeFileSync(process.env.WORKFLOW_UI_RESULT, JSON.stringify(output, null, 2) + '\n');
  } finally {
    if (browser) await browser.close();
    server.close();
  }
}
main().catch(error => { console.error(error); process.exitCode = 1; });
