'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const dir = path.join(__dirname, '../miniprogram/utils/tracking');
const route = 'pages/collectionreader/collectionreader';
const settle = () => new Promise(resolve => setImmediate(resolve));

function runtime({ delay = false, failure = false, actualPage = false } = {}) {
  const account = { token: 'B', share_tracking_instance_v1: 'installation' };
  const shares = [], events = [], pending = [], menus = [], timers = new Map();
  let now = Date.now(), nextTimer = 0;
  const api = { async request(endpoint, method, body) {
    if (endpoint === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: '公开访问信息' };
    if (endpoint === '/entry') return { entry_token: 'entry', session_id: 'session', account: account.token ? 42 : 0, share_id: body.share_token ? 'prior-share' : undefined };
    if (endpoint === '/events/batch') {
      events.push(...body.events);
      return { results: body.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) };
    }
    assert.equal(endpoint, '/shares');
    const index = shares.push(body);
    if (failure) throw new Error('temporarily unavailable');
    if (delay) await new Promise(resolve => pending.push(resolve));
    return { share_id: 'share-' + index, share_token: 'token-' + index, expires_at: new Date(now + 10000).toISOString() };
  } };
  const wx = { getStorageSync: key => account[key], setStorageSync: (key, value) => { account[key] = value; },
    getPerformance: () => ({ now: () => 1000 }), showToast() {}, showShareMenu: options => menus.push(['show', ...options.menus]),
    hideShareMenu: (options = { menus: ['shareAppMessage', 'shareTimeline'] }) => menus.push(['hide', ...options.menus]) };
  class Clock extends Date { static now() { return now; } }
  let definition, app;
  const env = { wx, App: def => { app = def; }, Page: def => { definition = def; }, setInterval: () => 1, Date: Clock, console, module: { exports: {} },
    require: key => key === './api' ? api : require(path.join(dir, key)),
    setTimeout: (callback, delay) => { timers.set(++nextTimer, { callback, at: now + delay }); return nextTimer; },
    clearTimeout: timer => timers.delete(timer) };
  vm.runInNewContext(fs.readFileSync(path.join(dir, 'index.js'), 'utf8'), env);
  const adapter = env.module.exports, sdk = adapter.getSDK();

  const options = { collection_id: 'copy-0001', collection_version: '2' };
  if (!actualPage) options.st = 'A-to-B';
  adapter.install();
  if (actualPage) {
    account.share_tracking_consent_choice_v1 = { accepted: true, explicit: true, version: 'v1', notice: '公开访问信息' };
    env.App({}); app.onLaunch({}); app.onShow({});
    vm.runInNewContext(fs.readFileSync(path.join(dir, '../../pages/collectionreader/collectionreader.js'), 'utf8'), {
      Page: env.Page, wx, require(key) {
        if (key.endsWith('tracking/index')) return adapter;
        if (key.endsWith('project-collections-api')) return {
          readPublishedCollection: async (id, version) => ({ collection_id: id, version, title: 'B 的副本', items: [] })
        };
        if (key.endsWith('protected-media')) return {};
        throw Error('unexpected page dependency ' + key);
      }
    });
  } else {
    sdk.configure(true, 'v1'); sdk.appShow({});
    env.Page({
      shareValue() { return { title: '副本', path: '/' + route + '?collection_id=' + options.collection_id + '&collection_version=' + options.collection_version }; },
      onShareAppMessage() { return this.shareValue(); }, onShareTimeline() { return {}; }
    });
  }
  let updates = 0;
  const page = Object.assign({}, definition, { route,
    data: actualPage ? structuredClone(definition.data) : { contentReady: true, friendShareState: 'pending' },
    setData(value, done) {
      assert.ok(++updates < 100, 'page lifecycle must settle');
      Object.assign(this.data, value);
      if (done) done();
    }
  });
  page.onLoad(options); page.onShow(); page.onReady();
  const advance = ms => { now += ms; for (const [id, job] of timers) if (job.at <= now) { timers.delete(id); job.callback(); } };
  return { adapter, sdk, page, account, options, shares, events, pending, menus, advance,
    warm: () => adapter.preheatCollectionFriendShare(page, page.shareValue()),
    ready: () => adapter.collectionFriendShareReady(page, page.shareValue()) };
}

test('copied collection immediately shares its prepared, actual-sharer card, with no intent before tapping', async () => {
  const t = runtime(); await settle();
  assert.equal(t.ready(), false);
  const card = await t.warm();
  assert.match(card.path, /collection_id=copy-0001&collection_version=2&st=token-1$/);
  assert.equal(t.shares.length, 1);
  assert.equal(t.shares[0].parent_share_id, 'prior-share');
  assert.equal(t.shares[0].channel, 'app_message');
  assert.equal(t.shares[0].prepared, true);
  await t.sdk.flush();
  assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 0);
  t.page.setData({ friendShareState: 'ready' });
  assert.ok(t.menus.at(-1).includes('shareAppMessage'));
  for (let i = 0; i < 2; i++) {
    const actual = t.page.onShareAppMessage();
    assert.equal(actual.path, card.path);
    assert.equal(actual.promise, undefined);
  }
  await t.sdk.flush();
  assert.equal(t.shares.length, 1);
  assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 2);
});

test('failed and timed out preparation keep the card explicitly plain and cannot record a late intent', async () => {
  for (const mode of ['failure', 'timeout']) {
    const t = runtime({ failure: mode === 'failure', delay: mode === 'timeout' }); await settle();
    const warm = t.warm();
    if (mode === 'timeout') {
      await settle(); assert.equal(t.pending.length, 1);
      t.advance(30000);
    }
    assert.equal(await warm, null);
    assert.match(t.page.onShareAppMessage().path, /untracked_share=1/);
    if (t.pending.length) t.pending[0]();
    await settle(); await t.sdk.flush();
    assert.equal(t.ready(), false);
    assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 0);
  }
});

test('version, account, withdrawal, expiry, explicit ordinary sharing and hidden pages cannot reuse a prepared card', async () => {
  for (const change of [
    t => { t.options.collection_version = '3'; },
    t => { t.account.token = 'another-account'; },
    t => { t.sdk.configure(true, ''); },
    t => { t.advance(10001); },
    t => { t.page.__trackingPlainShare = true; },
    t => { t.page.onHide(); },
  ]) {
    const t = runtime(); await settle(); await t.warm(); assert.equal(t.ready(), true);
    change(t);
    assert.equal(t.ready(), false);
    assert.match(t.page.onShareAppMessage().path, /untracked_share=1/);
    await t.sdk.flush();
    assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 0);
  }
});

test('retry after timeout ignores the old response, shares the new token and preserves the ordinary button', async () => {
  const t = runtime({ delay: true }); await settle();
  const first = t.warm();
  assert.equal(t.warm(), first);
  t.advance(6001);
  assert.equal(await first, null);
  const retry = t.warm();
  await settle();
  assert.equal(t.pending.length, 2);
  t.pending[1]();
  await retry;
  t.pending[0]();
  await settle();
  const originalGetter = t.page.shareValue;
  t.page.shareValue = function() {
    const original = originalGetter.call(this);
    return { ...original, path: original.path + '&untracked_share=1' };
  };
  assert.doesNotMatch(t.page.onShareAppMessage().path, /[?&]st=/);
  await t.sdk.flush();
  assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 0);
  t.page.shareValue = originalGetter;
  assert.match(t.page.onShareAppMessage().path, /st=token-2$/);
  await t.sdk.flush();
  assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 1);
});

test('menu opened while credentials are missing hides friend sharing and keeps timeline available', async () => {
  const t = runtime(); await settle();
  assert.ok(t.menus.some(([operation, ...menus]) => operation === 'hide' && menus.includes('shareAppMessage')));
  assert.ok(t.menus.some(([operation, ...menus]) => operation === 'show' && menus.includes('shareTimeline')));
  t.page.setData({ friendShareState: 'ready' });
  assert.deepEqual(t.menus.at(-1), ['hide', 'shareAppMessage']);
  t.page.setData({ friendShareState: 'pending' });
  await t.warm();
  t.page.setData({ friendShareState: 'ready' });
  assert.deepEqual(t.menus.at(-1), ['show', 'shareAppMessage', 'shareTimeline']);
  t.advance(10001);
  t.page.setData({ friendShareState: 'ready' });
  assert.deepEqual(t.menus.at(-1), ['hide', 'shareAppMessage']);
});


test('actual collection reader and tracking startup prepare a synchronous friend card, while its ordinary button stays plain', async () => {
  const t = runtime({ actualPage: true });
  await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.page.data.friendShareState, 'ready');
  assert.ok(t.menus.at(-1).includes('shareAppMessage'));
  const prepared = t.shares.filter(share => share.channel === 'app_message');
  assert.equal(prepared.length, 1);
  assert.equal(prepared[0].content_id, 'copy-0001');
  assert.equal(prepared[0].parent_share_id, undefined);
  await t.sdk.flush();
  assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 0);
  const plain = t.page.onShareAppMessage({ from: 'button', target: { dataset: { shareMode: 'plain' } } });
  assert.match(plain.path, /untracked_share=1$/);
  assert.doesNotMatch(plain.path, /[?&]st=/);
  const card = t.page.onShareAppMessage({ from: 'menu' });
  assert.match(card.path, /collection_id=copy-0001&collection_version=2&st=token-/);
  assert.equal(card.promise, undefined);
  await t.sdk.flush();
  assert.equal(t.events.filter(event => event.event_type === 'share_intent').length, 1);
  t.page.onUnload();
});

test('actual collection restores the timeline menu when its preheat finishes after the friend card', async () => {
  const t = runtime({ actualPage: true, delay: true });
  await settle();
  const friend = t.shares.findIndex(share => share.channel === 'app_message');
  const timeline = t.shares.findIndex(share => share.channel === 'timeline');
  assert.ok(friend >= 0 && timeline >= 0);
  t.pending[friend]();
  await settle();
  assert.equal(t.page.data.friendShareState, 'ready');
  assert.deepEqual(t.menus.at(-1), ['hide', 'shareTimeline']);
  t.pending[timeline]();
  await settle();
  assert.deepEqual(t.menus.at(-1), ['show', 'shareAppMessage', 'shareTimeline']);
  assert.match(t.page.onShareTimeline().query, /[?&]st=token-/);
  t.page.onUnload();
});
