'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');

const root = path.join(__dirname, '../miniprogram');
const route = 'pages/contentreader/contentreader';
const entry = id => ({ content_id: id, content_version: '1' });
const settle = () => new Promise(resolve => setImmediate(resolve));

// Keep the actual reader and sharing adapter together. Page visibility belongs
// to the adapter, while cover downloads and refreshes belong to the reader.
async function videoReader(t) {
  const downloads = [], menus = [], reads = [], shares = [];
  let reply;
  const revalidation = new Promise(resolve => { reply = resolve; });
  const storage = {
    token: 'reader', share_tracking_instance_v1: 'fixture-instance',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'fixture notice' },
  };
  const wx = {
    getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; }, getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }),
    getPerformance: () => ({ now: () => 1000 }), showToast() {}, hideShareMenu() {},
    createVideoContext: () => ({ pause() {} }),
    showShareMenu: options => menus.push(Array.from(options.menus)), downloadFile: options => downloads.push(options),
  };
  const api = {
    ORIGIN: 'https://example.test', ROOT: '/tracking',
    resolveReaderOptions: async options => options, mediaURL: value => value,
    async request(endpoint, method, body) {
      if (endpoint === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'fixture notice' };
      if (endpoint === '/entry') return {
        entry_token: 'fixture-entry', session_id: 'fixture-session', account: 42, route_key: route,
        content_id: body.content_id, content_version: body.content_version, content_accessible: true,
        expires_at: new Date(Date.now() + 3600000).toISOString(),
      };
      if (endpoint === '/shares') {
        shares.push([body.content_id, body.content_version, body.channel]);
        return {
          share_id: 'share-' + body.channel, share_token: 'token-' + body.channel,
          expires_at: new Date(Date.now() + 60000).toISOString(),
        };
      }
      if (endpoint === '/events/batch') return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) };
      if (endpoint.startsWith('/contents/')) {
        const id = endpoint.split('/')[2];
        reads.push([method, endpoint, storage.token]);
        if (id === 'video_return' && reads.length === 2) throw Object.assign(new Error('offline'), { networkError: true });
        if (id === 'video_return' && reads.length === 3) {
          const failure = await revalidation;
          if (failure) throw failure;
        }
        return { content_id: id, version: 1, title: id, presentation: 'video',
          media: [{ kind: 'video', media_id: id, url: 'https://example.test/' + id + '.mp4' }] };
      }
      throw new Error('Unexpected fixture endpoint ' + endpoint);
    },
  };
  let definition;
  function load(relative, overrides) {
    const file = path.join(root, relative), local = createRequire(file);
    const module = { exports: {} };
    vm.runInNewContext(fs.readFileSync(file, 'utf8'), {
      module, exports: module.exports, wx, console, setTimeout, clearTimeout, setInterval: () => 1,
      Page(value) { definition = value; },
      require: name => Object.hasOwn(overrides, name) ? overrides[name] : local(name),
    }, { filename: file });
    return module.exports;
  }
  const adapter = load('utils/tracking/index.js', { './api': api });
  load(route + '.js', {
    '../../utils/tracking/index': adapter, '../../utils/tracking/api': api,
    '../../utils/protected-media': { resolveProtectedMediaURL: async value => value },
    '../../utils/note-reader-actions': {}, '../../utils/note-interactions': {}, '../../utils/phase3-api': {},
  });
  const page = { ...adapter.wrapPage(definition), route, data: structuredClone(definition.data),
    setData(patch, done) { Object.assign(this.data, patch); done?.call(this); } };
  await adapter.refreshConfig();
  adapter.getSDK().appShow({});
  t.after(() => page.onUnload());
  const finish = async (index, name) => {
    downloads[index].success({ statusCode: 200, tempFilePath: 'wxfile://' + name + '.jpg' });
    await settle();
  };
  return { page, downloads, menus, reads, finish, shares, storage, reply };
}

test('history regression a completed video cover cannot open native menus before the first onShow', async t => {
  const { page, downloads, menus, finish } = await videoReader(t);
  page.onLoad(entry('video_early'));
  await settle();
  assert.equal(page.data.videoSharePreparing, true, page.data.error);
  assert.equal(downloads.length, 1);
  await finish(0, 'chat');
  await finish(1, 'timeline');
  assert.equal(page.data.videoSharePreparing, false);
  assert.deepEqual(menus, []);
  page.onShow();
  page.onReady();
  await settle();
  assert.deepEqual(menus.at(-1), ['shareAppMessage', 'shareTimeline']);
  assert.equal(page.onShareAppMessage().imageUrl, 'wxfile://chat.jpg');
  assert.equal(page.onShareTimeline().imageUrl, 'wxfile://timeline.jpg');
});

async function retryAfterFailedRefresh(t) {
  const h = await videoReader(t);
  const { page, downloads, menus, reads, finish, shares } = h;
  page.onLoad(entry('video_return'));
  page.onShow();
  page.onReady();
  await settle();
  assert.equal(page.data.videoSharePreparing, true, page.data.error);
  page.onHide();
  page.onShow();
  await settle();
  const request = ['GET', '/contents/video_return/versions/1', 'reader'];
  assert.deepEqual(reads, [request, request]);
  assert.equal(page.data.contentReady, true);
  assert.match(page.data.error, /网络/);
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.data.videoShareUnavailable, true);
  await finish(0, 'obsolete');
  assert.deepEqual(menus, []);
  assert.equal(page.onShareAppMessage().path, undefined);
  const retry = page.retryVideoShareCover();
  await settle();
  assert.deepEqual(reads, [request, request, request]);
  assert.equal(downloads.length, 1, 'a cover must wait for the fixed-version GET');
  assert.deepEqual(shares, []);
  assert.equal(page.onShareAppMessage().path, undefined);
  return { ...h, retry };
}

test('history regression a failed foreground video refresh releases the interrupted cover and allows an explicit retry', async t => {
  const { page, downloads, finish, reply, retry, shares, reads } = await retryAfterFailedRefresh(t);
  reply();
  await settle();
  assert.equal(downloads.length, 2);
  await finish(1, 'retry');
  await retry;
  assert.equal(page.data.error, '');
  assert.equal(page.data.videoShareUnavailable, false);
  const card = page.onShareAppMessage();
  assert.equal(card.imageUrl, 'wxfile://retry.jpg');
  assert.match(card.path, /content_id=video_return&content_version=1&st=/);
  assert.ok(shares.some(([id, version, channel]) => id === 'video_return' && version === 1 && channel === 'app_message'));
  assert.equal(reads.length, 3);
});

test('history regression a late video cover cannot enable menus or replace the next note cover', async t => {
  const { page, downloads, menus, finish } = await videoReader(t);
  page.onLoad(entry('video_older'));
  page.onShow();
  page.onReady();
  await settle();
  page.acceptExternalEntry(entry('video_newer'));
  await settle();
  assert.equal(downloads.length, 2);
  await finish(0, 'obsolete');
  assert.equal(page.data.videoSharePreparing, true, page.data.error);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.deepEqual(menus, []);
  await finish(1, 'new-chat');
  await finish(2, 'new-timeline');
  assert.equal(page.data.videoSharePreparing, false);
  assert.deepEqual(menus.at(-1), ['shareAppMessage', 'shareTimeline']);
  const card = page.onShareAppMessage();
  assert.match(card.path, /video_newer/);
  assert.equal(card.imageUrl, 'wxfile://new-chat.jpg');
  assert.equal(page.onShareTimeline().imageUrl, 'wxfile://new-timeline.jpg');
});

test('history regression video revalidation cannot issue cards after another outage, revocation or account change', async t => {
  for (const outcome of ['offline', 'revoked', 'switched']) {
    const { page, downloads, shares, menus, storage, reply, retry, reads } = await retryAfterFailedRefresh(t);
    if (outcome === 'switched') storage.token = 'another-reader';
    reply(outcome === 'offline' ? Object.assign(new Error('offline'), { networkError: true })
      : outcome === 'revoked' ? Object.assign(new Error('revoked'), { statusCode: 403 }) : undefined);
    await retry;
    await settle();
    assert.equal(reads.length, 3, outcome);
    assert.equal(downloads.length, 1, outcome);
    assert.deepEqual(shares, [], outcome);
    assert.deepEqual(menus, [], outcome);
    assert.equal(page.onShareAppMessage().path, undefined, outcome);
    assert.equal(page.onShareTimeline().query, undefined, outcome);
    if (outcome === 'revoked') {
      assert.equal(page.data.contentReady, false);
      assert.equal(page.data.content, null);
    }
    if (outcome === 'switched') {
      assert.equal(page.data.videoSharePreparing, false, 'account change must release the retry state');
      assert.equal(page.data.videoShareUnavailable, true);
      assert.match(page.data.error, /账号/);
      await page.retryVideoShareCover();
      await settle();
      assert.deepEqual(reads.at(-1), ['GET', '/contents/video_return/versions/1', 'another-reader']);
      assert.equal(downloads.length, 2);
      assert.equal(shares.length, 0, 'a new account needs its own cover before signing');
    }
    if (outcome === 'offline') {
      assert.equal(page.data.contentReady, true);
      assert.match(page.data.error, /网络/);
      assert.equal(page.data.videoShareUnavailable, true);
    }
  }
});

test('an account change during the new cover download leaves the page retryable without sharing stale data', async t => {
  const { page, downloads, shares, menus, storage, reply, retry, finish, reads } = await retryAfterFailedRefresh(t);
  reply();
  await retry;
  await settle();
  assert.equal(downloads.length, 2);
  storage.token = 'another-reader';
  await finish(1, 'old-account');
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.data.videoShareUnavailable, true);
  assert.match(page.data.error, /账号/);
  assert.deepEqual(shares, []);
  assert.deepEqual(menus, []);
  assert.equal(page.onShareAppMessage().path, undefined);
  await page.retryVideoShareCover();
  await settle();
  assert.deepEqual(reads.at(-1), ['GET', '/contents/video_return/versions/1', 'another-reader']);
  assert.equal(downloads.length, 3);
  await finish(2, 'new-account');
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://new-account.jpg');
});
