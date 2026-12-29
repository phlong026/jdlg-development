'use strict';

const assert = require('node:assert/strict');
const { test } = require('node:test');
const { createRequire } = require('node:module');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.resolve(__dirname, '../miniprogram');
const settle = () => new Promise(resolve => setImmediate(resolve));

function load(file, globals, imports) {
  const filename = path.join(root, file + '.js');
  const local = createRequire(filename);
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(filename, 'utf8'), {
    ...globals, module, exports: module.exports, console, setTimeout, clearTimeout, setInterval: () => 1,
    require: id => Object.hasOwn(imports, id) ? imports[id] : local(id),
  }, { filename });
  return module.exports;
}

// Original: a completed video task does not open native menus before the first onShow
// 7747c5e2, review-behavior.test.js, row 82. The original case completed
// with a failed download. The current reader also requires a valid cover.
test('视频封面在首次展示前下载失败，重试成功并取得同版分享凭据后才开放好友和朋友圈', async t => {
  const route = 'pages/contentreader/contentreader';
  const id = 'video_pre_show';
  const downloads = [], menus = [], shares = [];
  const storage = {
    token: 'reader', share_tracking_instance_v1: 'test-instance',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'notice' },
  };
  const wx = {
    getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; }, getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }),
    getPerformance: () => ({ now: () => 1000 }), createVideoContext: () => ({ pause() {} }),
    downloadFile: request => downloads.push(request), hideShareMenu() {}, showToast() {},
    showShareMenu: request => menus.push(Array.from(request.menus)),
  };
  const api = {
    ORIGIN: 'https://example.test', ROOT: '/tracking',
    resolveReaderOptions: async options => options, mediaURL: value => value,
    async request(url, method, body) {
      if (url === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'notice' };
      if (url === '/entry') return {
        entry_token: 'test-entry', session_id: 'test-session', account: 42, route_key: route,
        content_id: body.content_id, content_version: body.content_version, content_accessible: true,
        expires_at: new Date(Date.now() + 3600000).toISOString(),
      };
      if (url === '/shares') return new Promise(resolve => shares.push({ ...body, resolve }));
      if (url === '/events/batch') return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) };
      if (url === '/contents/' + id + '/versions/1') return {
        content_id: id, version: 1, title: id, presentation: 'video',
        media: [{ kind: 'video', media_id: id, url: 'https://example.test/one.mp4' }],
      };
      throw new Error('Unhandled reader request ' + url);
    },
  };
  const tracking = load('utils/tracking/index', { wx }, { './api': api });
  let definition;
  load(route, { wx, Page: value => { definition = value; } }, {
    '../../utils/tracking/index': tracking, '../../utils/tracking/api': api,
    '../../utils/protected-media': { resolveProtectedMediaURL: async value => value },
    '../../utils/note-reader-actions': {}, '../../utils/note-interactions': {}, '../../utils/phase3-api': {},
  });
  const page = { ...tracking.wrapPage(definition), route, data: structuredClone(definition.data),
    setData(patch, done) { Object.assign(this.data, patch); done?.call(this); } };
  await tracking.refreshConfig();
  tracking.getSDK().appShow({});
  t.after(() => page.onUnload());
  page.onLoad({ content_id: id, content_version: 1 });
  await settle();
  assert.equal(page.data.videoSharePreparing, true);
  assert.equal(downloads.length, 1);
  downloads[0].fail({ errMsg: 'downloadFile:fail timeout' });
  await settle();
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.data.videoShareUnavailable, true);
  assert.deepEqual([menus, shares], [[], []]);
  page.onShow();
  page.onReady();
  await settle();
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareTimeline().query, undefined);
  assert.deepEqual([menus, shares], [[], []]);
  assert.ok(fs.readFileSync(path.join(root, route + '.wxml'), 'utf8').includes("videoShareUnavailable ? 'retryVideoShareCover'"));
  const retry = page.retryVideoShareCover();
  await settle();
  assert.equal(page.data.videoSharePreparing, true);
  assert.equal(downloads.length, 2);
  assert.equal(downloads[1].url, downloads[0].url);
  downloads[1].success({ statusCode: 200, tempFilePath: 'wxfile://recovered.jpg' });
  await retry;
  await settle();
  assert.equal(page.data.videoShareUnavailable, false);
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(downloads.length, 3);
  downloads[2].success({ statusCode: 200, tempFilePath: 'wxfile://moments.jpg' });
  await settle();
  assert.deepEqual(menus, []);
  assert.deepEqual(shares.map(s => [s.content_id, s.content_version, s.channel]).sort(),
    [[id, 1, 'app_message'], [id, 1, 'timeline']]);
  const issue = channel => shares.find(share => share.channel === channel).resolve({
    share_id: 's-' + channel, share_token: 'proof-' + channel,
    expires_at: new Date(Date.now() + 60000).toISOString() });
  issue('app_message');
  await settle();
  assert.deepEqual(menus, [['shareAppMessage']]);
  assert.equal(page.onShareTimeline().query, undefined);
  issue('timeline');
  await settle();
  assert.deepEqual(menus.at(-1), ['shareAppMessage', 'shareTimeline']);
  const friend = page.onShareAppMessage(), timeline = page.onShareTimeline();
  assert.equal(friend.imageUrl, 'wxfile://recovered.jpg');
  assert.match(friend.path, /content_id=video_pre_show&content_version=1&st=proof-app_message/);
  assert.equal(timeline.imageUrl, 'wxfile://moments.jpg');
  assert.match(timeline.query, /content_id=video_pre_show&content_version=1&st=proof-timeline/);
});

// Original: a failed first-page image display disables document sharing until re-download succeeds
// 7747c5e2, review-behavior.test.js, row 83. Private previews no longer
// register a native share callback. Only the verified customer page can share.
test('私有文档首图解码失败后重试同页，丢弃失效图片并重新验证已发布的客户阅读版本', async () => {
  const id = 'document_one';
  const requests = [], saves = [], opened = [], confirms = [];
  let page, access = true;
  const api = {
    getDocumentPreview: async () => ({ total_pages: 2, title: '样例' }),
    getContent: async key => {
      assert.equal(key, id);
      if (!access) throw Object.assign(new Error('已撤权'), { statusCode: 403 });
      return { content_id: id, type: 'document', body_format: 'document_v1', owner_id: 'sender',
        status: 'published', revision: 9, version: 4 };
    },
    downloadDocumentPreviewPage: (key, page) => new Promise((resolve, reject) => requests.push({ key, page, resolve, reject })),
  };
  const wx = {
    getStorageSync: key => key === 'token' ? 'sender' : '', hideShareMenu() {}, showToast() {},
    showModal: options => { confirms.push(options.title); options.success({ confirm: true }); },
    saveImageToPhotosAlbum: options => { saves.push(options.filePath); options.success(); },
    navigateTo: options => opened.push(options.url),
  };
  const route = 'pages/documentpreview/documentpreview';
  load(route, { wx, Page: value => { page = value; } }, { '../../utils/phase3-api': api });
  page.setData = patch => {
    for (const [key, value] of Object.entries(patch)) {
      if (key === 'pages[0].error') page.data.pages[0].error = value;
      else if (key === 'pages[0]') page.data.pages[0] = value;
      else page.data[key] = value;
    }
  };
  const event = { currentTarget: { dataset: { page: 1, src: 'wxfile://broken.jpg' } } };
  page.onLoad({ id });
  const loading = page.onShow();
  await settle();
  requests[0].resolve('wxfile://broken.jpg');
  await loading;
  assert.equal(page.data.pages[0].local_path, 'wxfile://broken.jpg');
  const template = fs.readFileSync(path.join(root, route + '.wxml'), 'utf8');
  for (const binding of ['binderror="pageImageError"', 'bindtap="retryPreviewPage"', 'bindtap="savePageForMoments"', 'bindtap="shareDocumentWithCustomer"'])
    assert.ok(template.includes(binding), binding);
  page.pageImageError(event);
  assert.ok(page.data.pages[0].error);
  assert.equal(page.onShareAppMessage, undefined);
  await page.savePageForMoments(event);
  assert.deepEqual([confirms, saves, opened], [[], [], []]);
  const failed = page.retryPreviewPage(event);
  requests[1].reject(new Error('中断'));
  await failed;
  assert.equal(page.data.pageError, '中断');
  assert.ok(page.data.pages[0].error);
  const retry = page.retryPreviewPage(event);
  await page.retryPreviewPage(event);
  assert.equal(requests.length, 3);
  requests[2].resolve('wxfile://recovered.jpg');
  await retry;
  assert.equal(page.data.pages.length, 1);
  assert.equal(page.data.pages[0].local_path, 'wxfile://recovered.jpg');
  assert.equal(page.data.pages[0].error, '');
  assert.equal(page.data.pageError, '');
  assert.equal(page.onShareAppMessage, undefined);
  const saving = page.savePageForMoments(event);
  await settle();
  assert.equal(confirms.length, 1);
  assert.deepEqual(saves, []);
  assert.deepEqual(requests.map(r => [r.key, r.page]), Array(4).fill([id, 1]));
  requests[3].resolve('wxfile://authorized.jpg');
  await saving;
  assert.deepEqual(saves, ['wxfile://authorized.jpg']);
  await page.shareDocumentWithCustomer();
  assert.deepEqual(opened, ['/pages/contentreader/contentreader?content_id=document_one&content_version=4']);
  access = false;
  await page.shareDocumentWithCustomer();
  assert.equal(opened.length, 1);
  assert.equal(page.data.originalError, '已撤权');
  assert.equal(page.onShareAppMessage, undefined);
});

// Original: full collections reject an extra item explicitly while an already present item is a no-op
// da0235f9, note-reader-actions.test.js, row 36. The current editor uses
// max_items from the service and checks both content ID and frozen version.
test('合集达到服务端上限时拒绝新增，末项已是同版作品则保留顺序且不提交修改', async () => {
  for (const limit of [60, 500]) {
    let page, saves = 0;
    const items = Array.from({ length: limit }, (_, i) => ({
      content_id: 'existing-' + i, content_version: 1, available: true,
    }));
    const collection = { collection_id: 'collection-one', owner_id: 'owner-a', title: '已满', revision: 3, items };
    const api = {
      workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
      listCollections: async () => ({ items: [collection], max_items: limit }),
      getManagedContentVersion: async (id, version) => ({
        content_id: id, version, type: 'article', presentation: 'gallery',
        owner_id: 'owner-a', status: 'published', title: '图文笔记',
      }),
      getCollection: async () => collection, listCandidates: async () => ({ items: [] }),
      saveCollection: async () => { saves++; },
    };
    const storage = { token: 'designer', userInfo: { id: 9, nickname: '设计师', token: 'designer' } };
    const wx = {
      getStorageSync: key => storage[key] || '', setStorageSync: (key, value) => { storage[key] = value; },
      getWindowInfo: () => ({ windowHeight: 700 }), hideShareMenu() {}, showToast() {},
    };
    load('pages/projectcollections/projectcollections', { wx, Page: value => { page = value; } }, {
      '../../utils/project-collections-api': api, '../../utils/phase3-api': api, '../../utils/protected-media': {},
    });
    page.setData = (patch, done) => { Object.assign(page.data, patch); done?.(); };
    page.onLoad({ add_content_id: 'note-one', add_content_version: '2' });
    page.onShow();
    await settle();
    assert.equal(page.data.maxItems, limit);
    const event = { currentTarget: { dataset: { id: collection.collection_id } } };
    await page.openEditor(event);
    assert.equal(page.data.editing, false);
    assert.match(page.data.error, /合集已满/);
    assert.equal(saves, 0);
    items[limit - 1] = { content_id: 'note-one', content_version: 1, available: true };
    await page.openEditor(event);
    assert.equal(page.data.editing, false);
    assert.match(page.data.error, /合集已满/);
    assert.equal(saves, 0);
    items[limit - 1].content_version = 2;
    const expected = items.map(item => [item.content_id, item.content_version]);
    await page.openEditor(event);
    assert.equal(page.data.editing, true);
    assert.equal(page.data.error, '');
    assert.equal(page.data.dirty, false);
    assert.equal(page.data.notice, '此内容已在合集中');
    assert.deepEqual(Array.from(page.data.selectedItems, item => [item.content_id, item.content_version]), expected);
    assert.equal(saves, 0);
    page.onUnload();
  }
});
