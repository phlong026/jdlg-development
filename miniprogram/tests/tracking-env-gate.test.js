'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');
const settle = () => new Promise(resolve => setImmediate(resolve));

// 驱动真实的 utils/tracking/index.js（envVersion 门控就在它的 io.send 里）。
function runtime(env) {
  let definition, appDefinition, clock = 1000;
  const storage = {}, batches = [], calls = [];
  const api = { async request(suffix, method, body) {
    calls.push(suffix);
    if (suffix === '/config') return { enabled: true, consent_version: 'notice-v1', privacy_notice: '说明' };
    if (suffix === '/entry') return { entry_token: 'credential_1', session_id: 'session_1', content_accessible: true };
    if (suffix === '/events/batch') { batches.push(body.events.map(e => e.event_type)); return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) }; }
    throw new Error('unexpected API ' + suffix);
  }};
  const wx = { getPerformance: () => ({ now: () => clock }),
    getAccountInfoSync: () => ({ miniProgram: { envVersion: env } }),
    getStorageSync: key => storage[key] || '', setStorageSync: (key, value) => { storage[key] = value; }, removeStorageSync: key => { delete storage[key]; },
    getRandomValues: ({ success }) => success({ randomValues: new Uint8Array(24).fill(7).buffer }),
    showModal() {}, showToast() {}, request() {}, onNetworkStatusChange() {}, setBackgroundColor() {} };
  const sandbox = { module: { exports: {} }, require: name => name === './api' ? api : require(path.join(root, 'utils/tracking', name.slice(2))), wx,
    Page: value => { definition = value; }, App: value => { appDefinition = value; }, setInterval: () => 1, setTimeout, clearTimeout, Date, Math, Promise, Uint8Array };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/tracking/index.js'), 'utf8'), sandbox);
  const adapter = sandbox.module.exports;
  adapter.install(); sandbox.App({}); appDefinition.onLaunch({}); appDefinition.onShow({});
  return { adapter, batches, calls,
    visit(key = 'pages/aicostshare/aicostshare', share = 'incoming-share') {
      const sdk = adapter.getSDK();
      sdk.configure(true, 'notice-v1');
      sdk.register(key, { title: '案例' }, {}, share);
      sdk.show(key); sdk.ready(key, true);
    },
    async flush() { const sdk = adapter.getSDK(); sdk.tick(); await settle(); await sdk.flush(); await settle(); },
  };
}

test('develop and trial builds never send tracking events', async () => {
  for (const env of ['develop', 'trial']) {
    const t = runtime(env);
    t.visit(); await t.flush(); await t.flush();
    assert.deepEqual(t.batches, [], env + ' 版本不向线上发事件流水');
    // 只关事件流水：配置与入口上报照常，验收流程还能走到登录/入口校验。
    assert.ok(t.calls.includes('/config'), '配置请求不受影响');
    assert.ok(t.calls.includes('/entry'), '入口上报不受影响');
  }
});

test('release builds keep sending tracking events', async () => {
  const t = runtime('release');
  t.visit(); await t.flush();
  assert.deepEqual(t.batches, [['page_view']]);
});
