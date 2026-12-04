'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');
const { createTracker } = require('../miniprogram/utils/tracking/core');
const { splitPath } = require('../miniprogram/utils/tracking/index');

const directory = 'pages/collectionreader/collectionreader';
const child = 'pages/contentreader/contentreader';
const id = 'collection-B';
const version = 2;
const itemPath = '/' + child + '?collection_id=' + id + '&collection_version=2&content_id=source-AA&content_version=1&item_position=0';
const settle = () => new Promise(resolve => setImmediate(resolve));

function fixture({ token = 'B-share', choices = [], requiresLogin = false } = {}) {
  let page, resolveEntry, rejectEntry, account = 'customer-C';
  const navigations = [], prompts = [], requests = [];
  const sdk = createTracker({
    account: () => account, mono: () => 100, wall: Date.now, random: Math.random,
    id: () => 'fixture-event', load: () => [], save() {},
    entry(body) {
      requests.push(body);
      return new Promise((resolve, reject) => { resolveEntry = resolve; rejectEntry = reject; });
    },
    send: async ({ events }) => ({ results: events.map(event => ({ event_id: event.event_id, status: 'accepted' })) }),
  });
  const tracking = { splitPath, captureEntryValidity() { const before = account; return () => account === before; }, collectionToken: (...args) => sdk.collectionToken(...args),
    waitForCollectionEntry: (...args) => sdk.waitForCollectionEntry(...args), emit() {} };
  const api = { openPublishedItem: async () => ({ route_key: child, path: itemPath, requires_login: requiresLogin }) };
  const wx = { navigateTo({ url }) { navigations.push(url); },
    showModal(options) {
      prompts.push(options);
      if (choices.length) choices.shift()(options);
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/pages/collectionreader/collectionreader.js'), 'utf8'), {
    wx, Page: value => { page = value; }, require: name => name.includes('tracking/index') ? tracking : api,
  });
  Object.assign(page, { route: directory, options: {}, data: { opening: -1, collection: { collection_id: id, version }, items: [{ available: true }] },
    visible: true, loadSequence: 1, setData(values) { Object.assign(this.data, values); } });
  sdk.appShow(); sdk.configure(true, 'v1');
  sdk.register(page, directory, { id, version }, token);
  sdk.show(page); sdk.ready(page, true);
  return { sdk, page, navigations, prompts, requests, open: () => page.openItem({ currentTarget: { dataset: { index: 0 } } }),
    accept: (status = 'share') => resolveEntry({ entry_token: 'entry-1', session_id: 'session-1',
      attribution_status: status, share_id: status === 'share' ? 'share-B' : undefined, content_accessible: true }),
    fail: () => rejectEntry(Object.assign(new Error('temporarily offline'), { statusCode: 503 })),
    switchAccount: () => { account = 'customer-D'; },
  };
}

test('快速阅读副本中的原作者作品，先等目录入站核验再携带已验证凭证打开', async () => {
  const t = fixture();
  const opening = t.open(); await settle();
  assert.deepEqual(t.navigations, []);
  t.accept(); await opening;
  assert.deepEqual(t.navigations, [itemPath + '&st=B-share']);
  assert.deepEqual(t.prompts, []);
});

test('未带分享凭证的直接阅读立即进入作品', async () => {
  const t = fixture({ token: '' });
  await t.open();
  assert.deepEqual(t.navigations, [itemPath]);
  assert.deepEqual(t.prompts, []);
});

test('工作台子项不等待可选统计确认并保留原分享和交接凭证进入登录门禁', async () => {
  const handoff = 'h'.repeat(43);
  const t = fixture({ token: 'original-share', requiresLogin: true });
  t.page.options = { st: 'original-share', ht: handoff, untracked_share: '1' };
  await t.open();
  assert.deepEqual(t.prompts, []);
  assert.deepEqual(t.navigations, [itemPath + '&st=original-share&ht=' + handoff]);
});

for (const boundary of ['切换账号', '撤回同意', '分享失效', '页面隐藏']) {
  test('目录请求在' + boundary + '后返回，不向作品传递旧凭证', async () => {
    const t = fixture();
    const opening = t.open(); await settle();
    if (boundary === '撤回同意') t.sdk.configure(false, '');
    if (boundary === '切换账号') t.switchAccount();
    if (boundary === '页面隐藏') { t.sdk.hide(t.page, false); t.page.onHide(); }
    t.accept(boundary === '分享失效' ? 'revoked_share' : 'share');
    await opening;
    assert.deepEqual(t.navigations, boundary === '页面隐藏' ? [] : [itemPath]);
    assert.deepEqual(t.prompts, []);
  });
}

test('持续等待入站核验时让客户选择仅浏览，显式关闭子页记录', async () => {
  const t = fixture({ choices: [options => options.success({ cancel: true })] });
  await t.open();
  assert.equal(t.prompts.length, 1);
  assert.deepEqual(t.navigations, [itemPath + '&untracked_share=1']);
});

test('暂时的网络失败后选择重试，新的核验成功后正常归因', async () => {
  const t = fixture({ choices: [options => options.success({ confirm: true })] });
  const opening = t.open(); await settle(); t.fail(); await settle();
  assert.equal(t.prompts.length, 1);
  assert.equal(t.requests.length, 2);
  t.accept(); await opening;
  assert.deepEqual(t.navigations, [itemPath + '&st=B-share']);
});

test('已验证的凭证只向本合集同一版本提供', async () => {
  const t = fixture(); t.accept(); await settle();
  assert.equal(t.sdk.collectionToken(t.page, id, version), 'B-share');
  assert.equal(t.sdk.collectionToken(t.page, 'collection-A', version), '');
  assert.equal(t.sdk.collectionToken(t.page, id, version + 1), '');
});

for (const mode of ['已同意', '首次使用', '已关闭', '选择读取失败', '没有入站凭证', '服务端关闭']) test('冷启动的配置和页面就绪依次延迟，' + mode, async () => {
  const storage = { share_tracking_consent_choice_v1: { explicit: true, accepted: mode !== '已关闭', version: 'v1', notice: 'test notice' }, share_tracking_instance_v1: 'test-instance' };
  if (mode === '首次使用') delete storage.share_tracking_consent_choice_v1;
  function getStorageSync(key) {
    if (mode === '选择读取失败' && key === 'share_tracking_consent_choice_v1') throw new Error('storage unavailable');
    return storage[key];
  }
  const trackerDir = path.join(__dirname, '../miniprogram/utils/tracking');
  let resolveConfig, resolveEntry;
  const api = { request(endpoint) {
    if (endpoint === '/config') return new Promise(resolve => { resolveConfig = resolve; });
    if (endpoint === '/entry') return new Promise(resolve => { resolveEntry = resolve; });
    if (endpoint === '/events/batch') return Promise.resolve({ results: [] });
    throw new Error(endpoint);
  } };
  const sandbox = { module: { exports: {} }, require: key => key === './api' ? api : require(path.join(trackerDir, key)),
    wx: { getPerformance: () => ({ now: () => 100 }), getStorageSync, setStorageSync: (key, value) => { storage[key] = value; } },
    setTimeout, clearTimeout, console };
  vm.runInNewContext(fs.readFileSync(path.join(trackerDir, 'index.js'), 'utf8'), sandbox);
  const adapter = sandbox.module.exports;
  const refresh = adapter.refreshConfig();
  const sdk = adapter.getSDK(), page = {};
  sdk.appShow(); sdk.register(page, directory, { id, version }, mode === '没有入站凭证' ? '' : 'B-share'); sdk.show(page);
  if (mode === '首次使用' || mode === '选择读取失败') sdk.ready(page, true);
  let finished = false;
  const waiting = Promise.resolve(adapter.waitForCollectionEntry(page, id, version)).then(pending => { finished = true; return pending; });
  const direct = mode === '已关闭' || mode === '选择读取失败' || mode === '没有入站凭证';
  await settle(); assert.equal(finished, direct);
  assert.equal(resolveEntry, undefined, '配置校验前不发访问请求');
  if (mode === '首次使用') assert.equal(storage.share_tracking_consent_choice_v1, undefined, '等待本身不写同意记录');
  resolveConfig({ enabled: mode !== '服务端关闭', consent_version: 'v1', privacy_notice: 'test notice' });
  await refresh; await settle();
  if (direct || mode === '服务端关闭') {
    assert.equal(await waiting, false);
    assert.equal(resolveEntry, undefined);
    assert.equal(adapter.collectionToken(page, id, version), '');
    return;
  }
  assert.equal(finished, false);
  sdk.ready(page, true);
  await settle(); assert.equal(finished, false);
  resolveEntry({ entry_token: 'entry', session_id: 'session', share_id: 'B-link', attribution_status: 'share' });
  assert.equal(await waiting, false);
  assert.equal(adapter.collectionToken(page, id, version), 'B-share');
});
