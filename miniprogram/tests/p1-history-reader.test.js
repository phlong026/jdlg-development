'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');
const root = path.join(__dirname, '../miniprogram');
const { buildContentPresentation } = require(path.join(root, 'utils/content-presentation'));
const settle = () => new Promise(resolve => setImmediate(resolve));

function load(relative, overrides, globals) {
  const file = path.join(root, relative);
  const local = createRequire(file), module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(file, 'utf8'), {
    module, exports: module.exports, console, setTimeout, clearTimeout,
    require: name => Object.hasOwn(overrides, name) ? overrides[name] : local(name),
    ...globals,
  }, { filename: file });
  return module.exports;
}

// ee656579 → 8319fd8c. Current readers may degrade absent media, but must
// still validate the entire layout, including content after a missing asset.
function article(layout, prefix) {
  const body = JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] });
  const asset = { media_id: 'asset-0001', kind: 'image', url: 'https://example.test/image', width: 640, height: 480 };
  return buildContentPresentation({ title: '图文', body, presentation: 'article', body_format: 'article_v2' },
    [asset], { windowWidth: 375, windowHeight: 800 }, { prefix });
}

const mixed = '<p>前言</p><img data-media-id="asset-0001"><img data-media-id="asset-missing">' +
  '<jd-video data-media-id="video-missing"></jd-video><p>结尾</p>';

test('P1 history mixed layout retains surrounding text, valid media and two independent retry placeholders', () => {
  for (const prefix of ['reader', 'private-note']) {
    const view = article(mixed, prefix);
    assert.equal(view.kind, 'article');
    const rendered = view.blocks.map(block => block.kind === 'image' ? block.url : block.html).join('');
    assert.match(rendered, /前言.*https:\/\/example\.test\/image.*素材加载失败.*视频加载失败.*结尾/);
    assert.equal(rendered.match(/article-media-missing/g)?.length, 2);
    assert.doesNotMatch(rendered, /兼容正文|asset-missing|video-missing/);
    if (prefix === 'reader') assert.deepEqual(view.blocks.filter(block => block.kind === 'image').map(block => block.media_id), ['asset-0001']);
  }
});

test('P1 history a missing asset never turns unsafe surrounding markup into a permitted layout', () => {
  for (const prefix of ['reader', 'private-note']) {
    for (const tag of ['<script>alert(1)</script>', '<img src="https://evil.test/x">']) {
      for (const layout of [tag + mixed, mixed + tag]) assert.throws(() => article(layout, prefix), /排版|媒体/);
    }
  }
});

async function openOrganizer(wx, items, api, triggerEvent) {
  let definition;
  load('components/note-organization/note-organization.js', { '../../utils/project-collections-api': api },
    { wx, Component: value => { definition = value; } });
  const picker = { ...definition.methods, data: structuredClone(definition.data),
    properties: { visible: true, mode: 'membership', items },
    setData(patch) { Object.assign(this.data, patch); }, triggerEvent };
  await picker.open();
  return picker;
}

// da0235f9. The current reader sends one membership delta. The complementary
// tracking regression applies this exact change to the 80-reference draft.
test('P1 history reader and organizer add one fixed version without replacing the 80 existing references', async () => {
  const messages = [], calls = [];
  const wx = { getStorageSync: () => 'reader', showToast: e => messages.push(e.title) };
  const actions = load('utils/note-reader-actions.js', {}, { wx });
  const setData = function(patch) { Object.assign(this.data, patch); };
  const page = { ...actions.methods, data: { ...actions.data, contentReady: true, content: { owner_id: 'owner-one' } },
    options: { content_id: 'note-one', content_version: '2' }, loadSequence: 1, pageVisible: true,
    posterAccessCurrent: () => true, setData };
  page.openNoteMore();
  page.selectNoteMenu({ currentTarget: { dataset: { key: 'collection' } } });
  assert.equal(page.data.noteOrganizationOpen, true);
  const folder = { collection_id: 'collection-one', title: '大合集', owner_id: 'owner-one', revision: 9,
    items: Array.from({ length: 80 }, (_, index) => ({
      content_id: 'existing-' + index, content_version: 1, available: true, cover: { media_id: 'cover-' + index },
    })), cover_item_index: 72, collaborators: [11, 22] };
  const before = structuredClone(folder);
  const api = {
    listAllCollections: async () => ({ items: [folder] }),
    organizeCollections: async input => { calls.push(structuredClone(input)); return { affected_count: 1 }; },
  };
  const picker = await openOrganizer(wx, page.data.noteOrganizationItems, api, name => {
    assert.equal(name, 'complete');
    page.completeNoteOrganization();
  });
  picker.toggleCollection({ currentTarget: { dataset: { id: 'collection-one' } } });
  await picker.apply();
  assert.equal(picker.data.error, '');
  assert.deepEqual(calls, [{ items: [{ content_id: 'note-one', content_version: 2 }],
    changes: [{ collection_id: 'collection-one', expected_revision: 9, operation: 'add' }] }]);
  assert.deepEqual(folder, before);
  assert.deepEqual(messages, ['合集已更新']);
  assert.equal(page.data.noteOrganizationOpen, false);
});

test('P1 history a full organizer rejects item 501 and leaves an existing fixed member untouched', async () => {
  const folder = { collection_id: 'collection-one', owner_id: 'owner-one', revision: 3, title: '已满',
    items: Array.from({ length: 500 }, (_, index) => ({ content_id: 'existing-' + index, content_version: 1, available: true })) };
  const wx = { getStorageSync: () => 'reader' }, events = [];
  let writes = 0;
  const api = { listAllCollections: async () => ({ items: [folder] }), organizeCollections: async () => { writes++; } };
  const select = id => openOrganizer(wx, [{ content_id: id, content_version: 1, owner_id: 'owner-one' }], api,
    name => events.push(name));
  const adding = await select('note-one');
  adding.toggleCollection({ currentTarget: { dataset: { id: 'collection-one' } } });
  await adding.apply();
  assert.match(adding.data.error, /500/);
  assert.deepEqual(events, []);
  const existing = await select('existing-499');
  assert.deepEqual(Array.from(existing.data.selectedIDs), ['collection-one']);
  await existing.apply();
  assert.equal(existing.data.error, '');
  assert.deepEqual(events, ['close']);
  assert.equal(writes, 0);
});

const route = 'pages/contentreader/contentreader';
const entry = (id, version = 1) => ({ content_id: id, content_version: String(version) });

// 4daf1c3d. Exercise the actual tracking adapter, reader and explicit local
// decode retry. Only platform I/O, frame extraction and fixture replies are controlled.
async function captureReader(t) {
  const downloads = [], captures = [], menus = [], shares = [];
  const storage = { token: 'reader', share_tracking_instance_v1: 'fixture-instance',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'fixture notice' } };
  const wx = {
    getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; }, getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }),
    getPerformance: () => ({ now: () => 1000 }), showToast() {}, hideShareMenu() {}, createVideoContext: () => ({ pause() {} }),
    createVideoDecoder() {}, createOffscreenCanvas() {},
    showShareMenu: options => menus.push(Array.from(options.menus)), downloadFile: options => downloads.push(options),
  };
  const api = {
    ORIGIN: 'https://example.test', ROOT: '/tracking', resolveReaderOptions: async value => value, mediaURL: value => value,
    async request(endpoint, method, body) {
      if (endpoint === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'fixture notice' };
      if (endpoint === '/entry') return { entry_token: 'entry', session_id: 'session', account: 42, route_key: route,
        content_id: body.content_id, content_version: body.content_version, content_accessible: true,
        expires_at: new Date(Date.now() + 3600000).toISOString() };
      if (endpoint === '/shares') {
        shares.push([body.content_id, body.content_version, body.channel]);
        return { share_id: 'share-' + body.channel, share_token: 'token-' + body.channel,
          expires_at: new Date(Date.now() + 60000).toISOString() };
      }
      if (endpoint === '/events/batch') return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) };
      if (endpoint.startsWith('/contents/')) {
        const [, , id, , version] = endpoint.split('/');
        return { content_id: id, version: Number(version), title: id, presentation: 'video',
          media: [{ kind: 'video', media_id: 'same-media', url: 'https://example.test/' + id + '-' + version + '.mp4' }] };
      }
      throw Error('unexpected request ' + method + ' ' + endpoint);
    },
  };
  let definition;
  const globals = { wx, setInterval: () => 1, Page: value => { definition = value; } };
  const adapter = load('utils/tracking/index.js', { './api': api }, globals);
  load(route + '.js', {
    '../../utils/tracking/index': adapter, '../../utils/tracking/api': api,
    '../../utils/protected-media': { resolveProtectedMediaURL: async url => url },
    '../../utils/phase3-api': {}, '../../utils/note-reader-actions': {}, '../../utils/note-interactions': {},
    '../../utils/shareImage': {
      contentShareFallbackImage: () => 'wxfile://fallback.jpg',
      prepareContentShareImage: async ([file], timeline) => file + (timeline ? '-timeline.jpg' : '-chat.jpg'),
    },
    '../../utils/video-share-frame': { captureVideoFirstFrame: (video, current) =>
      new Promise(resolve => captures.push({ video, current, resolve })) },
  }, globals);
  const page = { ...adapter.wrapPage(definition), route, data: structuredClone(definition.data),
    setData(patch, done) { Object.assign(this.data, patch); done?.call(this); } };
  await adapter.refreshConfig();
  adapter.getSDK().appShow({});
  t.after(() => page.onUnload());
  async function startCapture(options) {
    const marker = downloads.length, count = captures.length;
    if (!marker) {
      page.onLoad(options);
      page.onShow();
      page.onReady();
    } else page.acceptExternalEntry(options);
    await settle();
    assert.equal(downloads.length, marker + 1, page.data.error);
    assert.ok(downloads[marker].url.includes('/' + options.content_id + '/versions/' + options.content_version + '/share-cover'));
    downloads[marker].fail();
    await settle();
    assert.equal(page.data.videoShareUnavailable, true);
    assert.equal(captures.length, count, 'opening a video must not initiate local decoding');
    return retryCapture();
  }
  async function retryCapture() {
    const marker = downloads.length, count = captures.length;
    const pending = page.retryVideoShareCover();
    await settle();
    assert.equal(downloads.length, marker + 1);
    downloads[marker].fail();
    await settle();
    assert.equal(captures.length, count + 1);
    return { ...captures[count], pending };
  }
  return { page, startCapture, retryCapture, menus, shares };
}

// 145969e6 treated a failed capture as shareable. The current rule is to
// keep both menus disabled until a deliberate retry has produced a new cover.
test('P1 history a stale frame followed by failed current decoding stays blocked until retry succeeds', async t => {
  const { page, startCapture, retryCapture, menus, shares } = await captureReader(t);
  const old = await startCapture(entry('video_older'));
  const fresh = await startCapture(entry('video_newer'));
  old.resolve('wxfile://obsolete-frame');
  await old.pending;
  assert.equal(page.data.videoSharePreparing, true);
  assert.ok(!page.noteShareImages);
  fresh.resolve('');
  await fresh.pending;
  await settle();
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.data.videoShareUnavailable, true);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareTimeline().query, undefined);
  assert.deepEqual(menus, []);
  assert.deepEqual(shares, []);
  const retry = await retryCapture();
  assert.equal(page.data.videoSharePreparing, true);
  assert.equal(retry.video.url, 'https://example.test/video_newer-1.mp4');
  retry.resolve('wxfile://retried');
  await retry.pending;
  await settle();
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.data.videoShareUnavailable, false);
  assert.deepEqual(menus.at(-1), ['shareAppMessage', 'shareTimeline']);
  assert.equal(page.onShareAppMessage().imageUrl, 'wxfile://retried-chat.jpg');
  assert.equal(page.onShareTimeline().imageUrl, 'wxfile://retried-timeline.jpg');
});

for (const next of [entry('video_newer'), entry('video_older', 2)]) {
  test('P1 history late local capture leaves both share menus closed while waiting for ' + next.content_id + ' v' + next.content_version, async t => {
    const { page, startCapture, menus, shares } = await captureReader(t);
    const old = await startCapture(entry('video_older'));
    const current = await startCapture(next);
    assert.equal(old.current(), false);
    assert.equal(current.current(), true);
    old.resolve('wxfile://old');
    await old.pending;
    await settle();
    assert.equal(page.data.videoSharePreparing, true);
    assert.deepEqual(menus, []);
    assert.equal(page.onShareAppMessage().path, undefined);
    assert.equal(page.onShareTimeline().query, undefined);
    assert.deepEqual(shares, []);
    current.resolve('wxfile://current');
    await current.pending;
    await settle();
    assert.equal(page.data.videoSharePreparing, false);
    assert.deepEqual(menus.at(-1), ['shareAppMessage', 'shareTimeline']);
    const chat = page.onShareAppMessage(), timeline = page.onShareTimeline();
    assert.ok(chat.path.includes(next.content_id) && chat.path.includes('content_version=' + next.content_version));
    assert.equal(chat.imageUrl, 'wxfile://current-chat.jpg');
    assert.equal(timeline.imageUrl, 'wxfile://current-timeline.jpg');
    assert.ok(timeline.query.includes(next.content_id) && timeline.query.includes('content_version=' + next.content_version));
    assert.ok(shares.length > 0 && shares.every(([id, version]) => id === next.content_id && version === Number(next.content_version)));
  });
}
