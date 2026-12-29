'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { createRequire } = require('node:module');
const vm = require('node:vm');

test('P2 history out-of-order preheating pairs each sent card with its actual intent channel and share ID', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'setInterval'] });
  const file = require.resolve('../miniprogram/utils/tracking/index.js');
  const local = createRequire(file);
  const storage = {
    share_tracking_instance_v1: 'device-fixture',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'fixture' },
  };
  const requests = [], intents = [];
  const api = { async request(route, method, body) {
    if (route === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'fixture' };
    if (route === '/entry') return {
      entry_token: 'entry', session_id: 'session', account: 0, content_accessible: true,
      content_version: 1, share_id: body.share_token === 'incoming' ? 'parent' : undefined,
    };
    if (route === '/shares') return new Promise(resolve => requests.push({ body, resolve }));
    if (route === '/events/batch') {
      for (const event of body.events) {
        if (event.event_type === 'share_intent') intents.push([event.source_channel, event.share_id]);
      }
      return { results: body.events.map(item => ({ event_id: item.event_id, status: 'accepted' })) };
    }
    throw new Error('Unexpected route ' + route);
  } };
  let app, definition;
  const context = {
    module: { exports: {} }, require: name => name === './api' ? api : local(name),
    Page: value => { definition = value; }, App: value => { app = value; },
    wx: {
      getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; },
      removeStorageSync: key => { delete storage[key]; }, getLaunchOptionsSync: () => ({ scene: 1001 }),
      getPerformance: () => ({ now: () => 1000 }), showShareMenu() {}, hideShareMenu() {},
    },
    setTimeout, clearTimeout, setInterval, clearInterval, console,
  };
  vm.runInNewContext(readFileSync(file, 'utf8'), context, { filename: file });
  const adapter = context.module.exports;
  adapter.install();
  context.App({});
  app.onLaunch({});
  app.onShow({});
  context.Page({
    data: { contentReady: true },
    getTimelineSharePayload() { return { query: 'from=timeline', title: '公开内容' }; },
    onShareTimeline() { return this.getTimelineSharePayload(); },
  });
  const page = { ...definition, route: 'pages/index/index', setData(update, done) {
    Object.assign(this.data, update);
    done?.call(this);
  } };
  t.after(() => page.onUnload());
  const settle = () => new Promise(resolve => setImmediate(resolve));
  page.onLoad({ st: 'incoming' });
  page.onShow();
  page.onReady();
  await settle();
  assert.equal(requests.length, 2);
  assert.equal(new Set(requests.map(r => r.body.idempotency_key)).size, 2);
  // Complete the two pending requests in reverse and send in request order.
  for (const { body, resolve } of [...requests].reverse()) {
    assert.equal(body.parent_share_id, 'parent');
    assert.equal(body.prepared, true);
    resolve({ share_id: 'id-' + body.channel, share_token: 'token-' + body.channel,
      expires_at: new Date(Date.now() + 60000).toISOString() });
    await settle();
  }
  assert.deepEqual(intents, []);
  const friend = page.onShareAppMessage();
  const timeline = page.onShareTimeline();
  assert.ok(friend.path.endsWith('st=token-app_message'));
  assert.ok(timeline.query.endsWith('st=token-timeline'));
  await settle();
  await adapter.getSDK().flush();
  assert.deepEqual(intents, [['app_message', 'id-app_message'], ['timeline', 'id-timeline']]);
  assert.equal(requests.length, 2);
});
