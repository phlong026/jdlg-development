'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram/utils/tracking');
const settle = () => new Promise(resolve => setImmediate(resolve));

for (const route of ['pages/agentdetail/agentdetail', 'pages/agentdetail/plan-review', 'pages/agentdetail/deliverables', 'pages/agentdetail/page-book', 'pages/agenthistory/agenthistory', 'pages/generatedetails/generatedetails', 'pages/generatehistory/generatehistory', 'pages/generateprogress/generateprogress']) {
  test(route + ' can render account content without collecting private generation visits', async () => {
    const requests = [];
    const storage = { token: 'account-token', userInfo: { id: 42 } };
    const wx = {
      getPerformance: () => ({ now: () => 1000 }),
      getStorageSync: key => storage[key],
      setStorageSync: (key, value) => { storage[key] = value; },
      removeStorageSync: key => { delete storage[key]; },
      hideShareMenu() {}, showShareMenu() {},
    };
    const sandbox = {
      module: { exports: {} }, wx, Date, Math, Promise, Uint8Array,
      setTimeout, clearTimeout, setInterval: () => 1,
      getCurrentPages: () => [],
      require: name => name === './api' ? {
        request(endpoint) {
          requests.push(endpoint);
          if (endpoint === '/config') return Promise.resolve({ enabled: true, consent_version: 'v1', privacy_notice: 'optional visits' });
          return Promise.reject(new Error('private generation page must not send tracking data'));
        },
      } : require(path.join(root, name)),
    };
    vm.runInNewContext(fs.readFileSync(path.join(root, 'index.js'), 'utf8'), sandbox);
    const tracking = sandbox.module.exports;
    await tracking.refreshConfig();
    const sdk = tracking.getSDK();
    sdk.appShow();
    let rendered = false;
    const wrapped = tracking.wrapPage({ onLoad() { this.setData({ contentReady: true }); }, onShow() { rendered = true; } });
    const page = { ...wrapped, route, data: {}, setData(values, done) { Object.assign(this.data, values); done?.(); } };
    page.onLoad({ task_no: 'private-task' });
    page.onShow();
    page.onReady();
    sdk.tick();
    await settle();
    assert.equal(rendered, true);
    assert.equal(page.data.contentReady, true);
    assert.equal(sdk.get(page), undefined);
    assert.deepEqual(requests, ['/config']);
    page.onHide();
    page.onUnload();
  });
}

test('public homepage visits never include the private Agent composer or pending request', async () => {
  const calls = [];
  const events = [];
  let clock = 0;
  const storage = {
    token: 'fixture-account', userInfo: { id: 42 },
    share_tracking_instance_v1: 'fixture-installation-instance',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'optional visits' },
  };
  const secrets = ['private-home-prompt', 'private-home-file.pdf', 'wxfile://private-home-local', 'private-home-request-id'];
  const sandbox = {
    module: { exports: {} }, Date, Math, Promise, Uint8Array,
    setTimeout, clearTimeout, setInterval: () => 1,
    wx: {
      getPerformance: () => ({ now: () => clock }),
      getStorageSync: key => storage[key],
      setStorageSync: (key, value) => { storage[key] = value; },
      removeStorageSync: key => { delete storage[key]; },
      hideShareMenu() {}, showShareMenu() {},
    },
    getCurrentPages: () => [],
    require: name => name === './api' ? {
      async request(endpoint, method, body) {
        calls.push({ endpoint, method, body });
        if (endpoint === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'optional visits' };
        if (endpoint === '/entry') return { entry_token: 'fixture-entry-token', session_id: 'fixture-session-id', content_accessible: true, account: 42 };
        if (endpoint === '/events/batch') {
          events.push(...body.events);
          return { results: body.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) };
        }
        throw new Error('unexpected tracking endpoint');
      },
    } : require(path.join(root, name)),
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'index.js'), 'utf8'), sandbox);
  const tracking = sandbox.module.exports;
  await tracking.refreshConfig();
  const sdk = tracking.getSDK();
  sdk.appShow();
  const wrapped = tracking.wrapPage({ onLoad() { this.setData({ contentReady: true }); } });
  const page = {
    ...wrapped, route: 'pages/index/index',
    data: { assistantPrompt: secrets[0], assistantAttachments: [{ name: secrets[1], path: secrets[2] }] },
    _pending: { body: { prompt: secrets[0], client_request_id: secrets[3] } },
    setData(values, done) { Object.assign(this.data, values); done?.(); },
  };
  page.onLoad({}); page.onShow(); page.onReady();
  await settle();
  page.setData({ assistantPrompt: secrets[0] + '-edited', assistantPending: true });
  clock = 1000;
  sdk.tick();
  await sdk.flush();
  assert.ok(calls.some(call => call.endpoint === '/entry'), 'public homepage collection remains enabled');
  assert.ok(events.some(event => event.event_type === 'page_view'), 'assert against a real public visit');
  const serialized = JSON.stringify({ calls, events });
  for (const secret of secrets) assert.equal(serialized.includes(secret), false, secret);
  page.onHide(); page.onUnload();
});
