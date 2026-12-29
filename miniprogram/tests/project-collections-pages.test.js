'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

function pageRuntime(api, token = 'designer-session', resolveProtectedMediaURL = async url => 'wxfile://tmp/' + url.split('/').at(-1), downloadNativeThumbnail = async () => '') {
  let definition;
  const storage = { token, userInfo: { id: 9, nickname: '设计师', avatar: 'https://cdn.example/avatar.png', token } };
  const navigations = [];
  const redirects = [];
  const modals = [], actionSheets = [];
  const selectorQueries = [], pageScrolls = [];
  const wx = {
    getStorageSync: key => storage[key] || '',
    setStorageSync: (key, value) => { storage[key] = value; },
    hideShareMenu() {},
    showShareMenu() {},
    navigateTo: options => { navigations.push(options.url); if(options.success) options.success(); },
    redirectTo: options => { redirects.push(options.url); if(options.success) options.success(); },
    navigateBack() {},
    showToast() {},
    showActionSheet(options) { actionSheets.push(options); },
    showModal(options) { modals.push(options); options.success && options.success({ confirm: true }); },
    getWindowInfo: () => ({ windowHeight: 700 }),
    pageScrollTo: options => { pageScrolls.push(options); },
    createSelectorQuery: () => {
      let results = [[], null, null, { scrollTop: 0 }];
      const query = {
        in() { return query; },
        selectAll() { return { boundingClientRect() { return query; } }; },
        select() { return { boundingClientRect() { return query; } }; },
        selectViewport() { return { scrollOffset() { return query; } }; },
        setResults(value) { results = value; },
        exec(callback) { callback(results); },
      };
      selectorQueries.push(query);
      return query;
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.js'), 'utf8'), {
    Page: value => { definition = value; }, require: name => name.includes('collection-work-preview') ? require('../miniprogram/utils/collection-work-preview') : name.includes('collection-touch-drag') ? require('../miniprogram/utils/collection-touch-drag') : name.includes('protected-media') ? { resolveProtectedMediaURL, downloadNativeThumbnail, nativeListThumbnail: require('../miniprogram/utils/protected-media').nativeListThumbnail } : api, wx,
    Promise, Date, Math, Object, Array, Set, String, Number, Error, encodeURIComponent, setTimeout, clearTimeout,
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values, callback) {
      for (const [key, value] of Object.entries(values)) {
        const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
        let target = this.data;
        for (const part of parts.slice(0, -1)) target = target[part];
        target[parts.at(-1)] = value;
      }
      if (callback) callback();
    },
  });
  return { page, storage, navigations, redirects, modals, actionSheets, wx, selectorQueries, pageScrolls };
}

test('collection access loss clears private editing state before a later retry', async () => {
  let revoked = false;
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: async () => {
      if (revoked) throw Object.assign(new Error('forbidden'), { statusCode: 403 });
      return { items: [] };
    },
  });
  page.onShow(); await tick(); await tick();
  page.setData({ editing: true, current: { collection_id: 'private' }, selectedItems: [{ content_id: 'private' }], candidates: [{ content_id: 'private' }], preview: { preview_token: 'private' }, title: 'private', owners: ['owner-a'] });
  revoked = true;
  await page.loadHome(page.epoch);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.editing, false);
  assert.equal(page.data.current, null);
  assert.equal(page.data.preview, null);
  assert.equal(page.data.title, '');
  for (const key of ['selectedItems', 'candidates', 'owners', 'ownerChoices']) assert.equal(page.data[key].length, 0, key);
  revoked = false;
  await page.loadHome(page.epoch);
  assert.equal(page.data.denied, false);
  assert.equal(page.data.editing, false, '权限恢复后不能重新出现旧私有编辑内容');
});

test('collection editor multi-selects, reorders, saves, previews and publishes fixed items', async () => {
  const calls = [];
  const candidates = [
    { content_id: 'content-0001', content_version: 1, title: '案例甲' },
    { content_id: 'content-0002', content_version: 2, title: '案例乙' },
  ];
  const api = {
    mutationKey: prefix => prefix + '-key',
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a', display_name: '设计师昵称' }], enabled: true }),
    listCollections: async () => ({ items: [] }),
    listCandidates: async () => ({ items: candidates }),
    saveCollection: async (input, id) => {
      calls.push({ type: 'save', input, id });
      return { collection_id: id || 'collection-0001', revision: id ? 2 : 1, version: 0, status: 'draft', title: input.title, owner_id: input.owner_id, items: input.items.map(ref => candidates.find(item => item.content_id === ref.content_id)) };
    },
    previewCollection: async () => ({ preview_token: 'preview-1', collection: { items: candidates } }),
    publishCollection: async (...args) => { calls.push({ type: 'publish', args }); return { collection_id: 'collection-0001', revision: 2, version: 1, status: 'published', items: candidates }; },
    mediaURL: () => '',
  };
  const { page, navigations } = pageRuntime(api);
  page.onShow(); await tick(); await tick();
  page.startCreate(); await tick();
  page.setTitle({ detail: { value: '精选项目' } });
  page.toggleCandidate({ currentTarget: { dataset: { id: 'content-0001', version: 1 } } });
  page.toggleCandidate({ currentTarget: { dataset: { id: 'content-0002', version: 2 } } });
  page.moveItem({ currentTarget: { dataset: { index: 1, direction: -1 } } });
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.content_id), ['content-0002', 'content-0001']);
  await page.saveDraft();
  await page.previewCurrent();
  await page.publishCurrent();
  assert.deepEqual(Array.from(calls[0].input.items, item => item.content_id), ['content-0002', 'content-0001']);
  assert.equal(calls[1].args[2], 'preview-1');
  page.openReader({ currentTarget: { dataset: { id: 'collection-0001', version: 1 } } });
  assert.equal(navigations[0], '/pages/collectionreader/collectionreader?collection_id=collection-0001&collection_version=1');
});

test('collection page discards late data after account switch', async () => {
  const finishes = [];
  const api = {
    workbenchContext: async () => ({ owners: ['owner-a'], enabled: true }),
    listCollections: () => new Promise(resolve => { finishes.push(resolve); }),
    mediaURL: () => '',
  };
  const runtime = pageRuntime(api);
  runtime.page.onShow(); await tick();
  runtime.storage.token = 'other-session';
  runtime.page.onShow();
  await tick();
  finishes[0]({ items: [{ collection_id: 'old-account-collection' }] });
  await tick();
  assert.equal(runtime.page.data.collections.length, 0);
});

test('collection page keeps the rendered list during same-account foreground refresh', async () => {
  let finishRefresh;
  let calls = 0;
  const api = {
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: () => {
      calls += 1;
      if (calls === 1) return Promise.resolve({ items: [{ collection_id: 'collection-0001', title: '已显示合集', items: [], version: 1, status: 'published' }] });
      return new Promise(resolve => { finishRefresh = resolve; });
    },
    mediaURL: () => '',
  };
  const { page } = pageRuntime(api);
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.collections.length, 1);
  page.onHide(); page.onShow(); await tick();
  assert.equal(page.data.loading, false, '后台刷新不替换已显示主体');
  assert.equal(page.data.collections[0].title, '已显示合集');
  finishRefresh({ items: [{ collection_id: 'collection-0002', title: '刷新合集', items: [], version: 1, status: 'published' }] });
  await tick(); await tick();
  assert.equal(page.data.collections[0].title, '刷新合集');
});

test('mine signs only near-viewport covers, limits requests and falls back to a folder', async () => {
  const downloads = [], observers = [];
  const mediaPrefix = 'https://api.jiadilingguang.com/api/v1/miniprogram/workbench/media/';
  const rows = Array.from({ length: 8 }, (_, index) => ({
    collection_id: 'collection-' + index,
    title: '案例 ' + index,
    cover: { url: mediaPrefix + String(index).repeat(32) + '/cover' },
    created_at: '2026-12-03T09:30:00',
  }));
  const api = {
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: async () => ({ items: rows }),
    mediaURL: (url, rendition) => { assert.equal(rendition, 'private-cover'); return url; },
  };
  const { page, storage, wx } = pageRuntime(api, undefined, url => new Promise((resolve, reject) => {
    downloads.push({ url, resolve, reject });
  }));
  wx.createIntersectionObserver = () => {
    const observer = {
      relativeToViewport() { return this; },
      observe(selector, callback) { this.selector = selector; this.callback = callback; },
      disconnect() { this.disconnected = true; },
    };
    observers.push(observer);
    return observer;
  };
  await page.onShow();
  assert.equal(downloads.length, 0, 'private covers must not prefetch');
  assert.equal(observers[0].selector, '.tree-row');
  assert.ok(page.data.directoryRows.every(row => !row.cover_url));
  const observe = (index, ratio) => observers[0].callback({ dataset: { key: 'collection-' + index }, intersectionRatio: ratio });
  for (let index = 0; index < 6; index++) observe(index, 1);
  assert.equal(downloads.length, 4);
  observe(5, 0);
  downloads[0].resolve('wxfile://signed-preview');
  downloads[1].reject(new Error('封面不可用'));
  await tick();
  const image = id => page.data.directoryRows.find(row => row.collection_id === id);
  assert.equal(downloads.length, 5, 'offscreen queued work does not start');
  assert.equal(downloads[4].url, rows[4].cover.url);
  assert.equal(image('collection-0').cover_url, 'wxfile://signed-preview');
  assert.equal(image('collection-1').cover_url, '');
  downloads[3].resolve(rows[3].cover.url);
  await tick();
  assert.equal(image('collection-3').cover_url, '', 'a raw workbench URL must never reach an image component');
  page.onCollectionListCoverError({ currentTarget: { dataset: { list: 'mine', id: 'collection-0', src: 'wxfile://signed-preview' } } });
  assert.equal(image('collection-0').cover_url, '', 'image rendering failure uses fallback');
  storage.token = 'different-account';
  await page.onShow();
  downloads[2].resolve('wxfile://old-account');
  await tick();
  assert.equal(observers[0].disconnected, true);
  assert.ok(page.data.directoryRows.every(row => row.cover_url !== 'wxfile://old-account'));
});

test('collection owner picker shows labels but saves the authorized owner ID', async () => {
  const saved = [];
  const api = {
    mutationKey: () => 'collection-key',
    workbenchContext: async () => ({ owners: ['designer-40', 'team-a'], owner_choices: [{ owner_id: 'team-a', display_name: '设计团队' }, { owner_id: 'designer-40', display_name: '设计师昵称' }] }),
    listCollections: async () => ({ items: [] }),
    listCandidates: async () => ({ items: [{ content_id: 'content-0001', content_version: 1, title: '作品' }] }),
    saveCollection: async input => { saved.push(input); return { collection_id: 'collection-1', revision: 1, title: input.title, owner_id: input.owner_id, items: input.items }; },
    mediaURL: () => '',
  };
  const { page } = pageRuntime(api);
  page.onShow(); await tick(); await tick();
  await page.startCreate();
  page.setOwner({ detail: { value: 0 } });
  page.setTitle({ detail: { value: '精选' } });
  page.toggleCandidate({ currentTarget: { dataset: { id: 'content-0001', version: 1 } } });
  await page.saveDraft();
  assert.equal(page.data.ownerChoices[0].display_name, '设计团队');
  assert.equal(saved[0].owner_id, 'team-a');
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /range-key="display_name"/);
  assert.doesNotMatch(template, /{{owners\[ownerIndex\]}}/);
});

function readerRuntime(api, token = '', resolveProtectedMediaURL = async url => 'wxfile://tmp/' + url.split('/').at(-1), downloadNativeThumbnail = async () => '') {
  const events = [];
  const tracking = {splitPath:require('../miniprogram/utils/tracking/index').splitPath,resolvePageOptions(){}, captureEntryValidity:()=>()=>true, waitForCollectionEntry:async()=>false, collectionToken:()=>token,emit:(...args)=>events.push(args)};
  let definition;
  const navigations = [], toasts = [];
  const wx = {
    getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 9, nickname: '设计师', avatar: 'https://cdn.example/avatar.png', token } : '',
    hideShareMenu() {}, showShareMenu() {},
    navigateTo: options => { navigations.push(options.url); if(options.success) options.success(); },
    navigateBack() {}, switchTab() {}, showToast: options => toasts.push(options.title),
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/collectionreader/collectionreader.js'), 'utf8'), {
    Page: value => { definition = value; }, require: name => name.includes('tracking/index') ? tracking : name.includes('protected-media') ? { resolveProtectedMediaURL, downloadNativeThumbnail, nativeListThumbnail: require('../miniprogram/utils/protected-media').nativeListThumbnail } : api, wx,
    Promise, Object, Array, String, Number, Error, encodeURIComponent,
  });
  const page = Object.assign({}, definition, { data: JSON.parse(JSON.stringify(definition.data)), setData(values, callback) { for (const [key, value] of Object.entries(values)) { const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.'); let target = this.data; for (const part of parts.slice(0, -1)) target = target[part]; target[parts.at(-1)] = value; } if (callback) callback(); } });
  return { page, navigations, events, toasts, tracking };
}

test('a published copy supplies the fixed-version share destination only once the collection has loaded', async () => {
  const { page } = readerRuntime({
    readPublishedCollection: async () => ({ collection_id: 'collection-copy', version: 1, title: '副本', items: [] })
  }, 'account-b');
  page.onLoad({ collection_id: 'collection-copy', collection_version: '1' });
  page.onShow();
  assert.equal(page.getFriendSharePayload().path, undefined);
  await tick();
  assert.equal(page.getFriendSharePayload().title, '副本');
  assert.match(page.getFriendSharePayload().path, /collection_id=collection-copy&collection_version=1$/);
});

test('a removed public item leaves the directory and remaining items available', async () => {
  let directoryReads = 0;
  const { page, toasts } = readerRuntime({
    mediaURL: url => url,
    readPublishedCollection: async () => {
      directoryReads += 1;
      return { collection_id: 'collection-0001', version: 3, title: '案例集', cover: { media_id: 'cover-a', url: '/a' }, items: [
        { title: '案例甲', available: true, cover: { media_id: 'cover-a', url: '/a' } },
        { title: '案例乙', available: true },
      ] };
    },
    openPublishedItem: async () => {
      throw Object.assign(new Error('合集作品不可访问'), { statusCode: 404, data: { reason: 'project_collection_item_unavailable' } });
    },
  });
  page.onLoad({ collection_id: 'collection-0001', collection_version: '3' });
  await tick();
  await page.openItem({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(directoryReads, 1);
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.collection.cover, null);
  assert.equal(page.directoryItems[0].available, false);
  assert.equal(page.directoryItems[0].title, '');
  assert.equal(page.directoryItems[1].title, '案例乙');
  assert.equal(page.directoryItems[1].available, true);
  assert.match(toasts[0], /这条作品已失效/);
});

test('legacy item errors keep the directory on a temporary failure and close genuinely expired shares', async () => {
  let status = 503, reads = 0;
  const { page, toasts } = readerRuntime({
    readPublishedCollection: async () => {
      if (++reads > 1) throw Object.assign(new Error('request failed'), { statusCode: status });
      return { collection_id: 'collection-0001', version: 1, items: [{ title: '当前作品', available: true }] };
    },
    openPublishedItem: async () => { throw Object.assign(new Error('request failed'), { statusCode: 404 }); },
  });
  page.onLoad({ collection_id: 'collection-0001', collection_version: '1' });
  await tick();
  const item = { currentTarget: { dataset: { index: 0 } } };
  await page.openItem(item);
  assert.equal(page.data.contentReady, true);
  assert.equal(page.directoryItems[0].title, '当前作品');
  assert.match(toasts[0], /稍后重试/);
  status = 404;
  await page.openItem(item);
  assert.equal(page.data.contentReady, false);
  assert.equal(page.data.collection, null);
  assert.match(page.data.error, /合集分享已失效/);
});

test('collection reader opens only the server-validated fixed child target and creates no child share', async () => {
  const calls = [];
  const api = {
    readPublishedCollection: async () => ({ collection_id: 'collection-0001', version: 3, title: '对外案例', cover: { url: '/cover-main' }, items: [{ title: '案例甲', available: true, cover: { url: '/cover-item' } }] }),
    openPublishedItem: async (...args) => { calls.push(args); return { route_key: 'pages/contentreader/contentreader', path: '/pages/contentreader/contentreader?collection_id=collection-0001&collection_version=3&content_id=content-0001&content_version=2&item_position=0' }; },
    mediaURL: value => 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media' + value,
  };
  const { page, navigations, events } = readerRuntime(api, 'verified-token-b');
  page.onLoad({ collection_id: 'collection-0001', collection_version: '3' });
  await tick();
  await page.openItem({ currentTarget: { dataset: { index: 0 } } });
  assert.deepEqual(calls[0], ['collection-0001', 3, 0]);
  assert.equal(navigations[0], '/pages/contentreader/contentreader?collection_id=collection-0001&collection_version=3&content_id=content-0001&content_version=2&item_position=0&st=verified-token-b');
  assert.equal(page.data.contentReady,true);
  assert.equal(page.data.collection.cover.url,'wxfile://tmp/cover-main');
  assert.equal(page.directoryItems[0].cover_url,'wxfile://tmp/cover-item');
  assert.equal(events[0][1],'content_click');
  assert.equal(page.getFriendSharePayload().path, '/pages/collectionreader/collectionreader?collection_id=collection-0001&collection_version=3');

  const plain = readerRuntime(api, 'must-not-be-used');
  plain.page.onLoad({ collection_id: 'collection-0001', collection_version: '3', untracked_share: '1' });
  await tick();
  await plain.page.openItem({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(plain.navigations[0], '/pages/contentreader/contentreader?collection_id=collection-0001&collection_version=3&content_id=content-0001&content_version=2&item_position=0&untracked_share=1');
  assert.match(plain.page.getFriendSharePayload().path, /collection_id=collection-0001&collection_version=3$/);
  assert.equal(plain.page.getTimelineSharePayload().query, 'collection_id=collection-0001&collection_version=3');
});

test('collection reader filters and sorts the full manifest while opening its original source position', async () => {
  const items = Array.from({ length: 80 }, (_, index) => ({ title: '案例' + index, available: true, presentation: index % 2 ? 'video' : 'gallery', published_at: new Date(Date.UTC(2026, 0, 1 + index)).toISOString() }));
  const opened = [];
  const { page, navigations } = readerRuntime({
    readPublishedCollection: async () => ({ collection_id: 'collection-large', version: 2, items }),
    mediaURL: url => url,
    openPublishedItem: async (id, version, position) => { opened.push(position); return { route_key: 'pages/contentreader/contentreader', path: '/pages/contentreader/contentreader?collection_id=' + id + '&collection_version=' + version + '&content_id=content-original&content_version=4&item_position=' + position }; },
  });
  page.onLoad({ collection_id: 'collection-large', collection_version: '2' });
  await tick();
  assert.equal(page.data.columns.flat().length, 24);
  assert.deepEqual(Array.from(page.data.chapters), []);
  assert.equal(page.data.hasMore, true);
  page.setTypeFilter({ currentTarget: { dataset: { type: 'video' } } });
  page.setSort({ detail: { value: 1 } });
  assert.equal(page.data.matchingCount, 40, 'filtering includes items beyond the first rendered page');
  assert.equal(page.data.columns[0][0].index, 79);
  await page.openItem({ currentTarget: { dataset: { index: page.data.columns[0][0].index } } });
  assert.deepEqual(opened, [79]);
  assert.match(navigations[0], /item_position=79/);
  page.onReachBottom();
  assert.equal(page.data.columns.flat().length, 40);
  assert.equal(page.data.hasMore, false);
  page.setSort({ detail: { value: 2 } });
  assert.equal(page.data.columns[0][0].index, 1);
  assert.equal(page.data.columns.flat().length, 24);
  page.setTypeFilter({ currentTarget: { dataset: { type: 'document' } } });
  assert.equal(page.data.matchingCount, 0);
  assert.equal(page.data.columns.flat().length, 0);
  const template = fs.readFileSync(path.join(root, 'pages/collectionreader/collectionreader.wxml'), 'utf8');
  assert.match(template, /data-index="{{item.index}}"/);
});

test('collection chapters keep global item positions across filters, sort and returning to the reader', async () => {
  const first = { title: '山居廊下', available: true, presentation: 'video', published_at: '2026-01-01T00:00:00Z' };
  const second = { title: '夜景图', available: true, presentation: 'gallery', published_at: '2026-01-02T00:00:00Z' };
  const opened = [];
  const { page, navigations } = readerRuntime({
    readPublishedCollection: async () => ({
      collection_id: 'collection-book', version: 7, layout: 'chapters', title: '两套设计案例',
      chapters: [{ title: '建筑外观', start: 0, count: 1 }, { title: '庭院风格', start: 2, count: 2 }],
      items: [first, { available: false }, first, second],
    }),
    openPublishedItem: async (id, version, position) => {
      opened.push(position);
      return { route_key: 'pages/contentreader/contentreader', path: '/pages/contentreader/contentreader?collection_id=' + id + '&collection_version=' + version + '&content_id=content-shared&content_version=4&item_position=' + position };
    },
  }, 'verified-token-b');
  const positions = () => Array.from(page.data.columns.flat(), item => item.index);
  page.onLoad({ collection_id: 'collection-book', collection_version: '7' });
  page.onShow();
  await tick();
  assert.deepEqual(positions(), [0]);
  assert.equal(page.data.chapterStart, 0);
  page.selectChapter({ currentTarget: { dataset: { start: 2 } } });
  assert.equal(page.data.chapterStart, 2);
  assert.deepEqual(positions(), [2, 3]);
  page.setSort({ detail: { value: 1 } });
  assert.deepEqual(positions(), [3, 2]);
  page.setTypeFilter({ currentTarget: { dataset: { type: 'video' } } });
  assert.deepEqual(positions(), [2]);
  await page.openItem({ currentTarget: { dataset: { index: 0 } } });
  await page.openItem({ currentTarget: { dataset: { index: 2 } } });
  assert.deepEqual(opened, [2], 'another chapter and its duplicate never replace the visible card');
  assert.match(navigations[0], /collection_version=7&content_id=content-shared&content_version=4&item_position=2&st=verified-token-b$/);
  assert.match(page.getFriendSharePayload().path, /collection_id=collection-book&collection_version=7$/);
  page.onHide();
  page.onShow();
  await tick();
  assert.equal(page.data.chapterStart, 2);
  assert.deepEqual(positions(), [2]);
});

test('a withdrawn chapter is removed on item recheck and whole collection withdrawal clears the reader', async () => {
  const { page, toasts, navigations } = readerRuntime({
    readPublishedCollection: async () => {
      if (revocation) throw revocation;
      return {
        collection_id: 'collection-book', version: 2, layout: 'chapters',
        chapters: hidden ? [{ title: '仍可查看', start: 1, count: 1 }] : [{ title: '即将撤回', start: 0, count: 1 }, { title: '仍可查看', start: 1, count: 1 }],
        items: [{ title: '私密材料', available: !hidden }, { title: '公开资料', available: true }],
      };
    },
    openPublishedItem: async () => {
      hidden = true;
      throw Object.assign(new Error('合集作品不可访问'), { statusCode: 404, data: { reason: 'project_collection_item_unavailable' } });
    },
  });
  let hidden = false;
  let revocation;
  page.onLoad({ collection_id: 'collection-book', collection_version: '2' });
  await tick();
  assert.equal(page.data.chapterStart, 0);
  await page.openItem({ currentTarget: { dataset: { index: 0 } } });
  assert.deepEqual(Array.from(page.data.chapters, chapter => chapter.title), ['仍可查看']);
  assert.equal(page.data.chapterStart, 1);
  assert.equal(page.data.matchingCount, 1);
  assert.equal(page.directoryItems[0].title, '');
  assert.match(toasts[0], /作品已失效/);
  assert.equal(navigations.length, 0);

  for (const error of [
    Object.assign(new Error('request failed'), { statusCode: 404, data: { reason: 'project_collection_withdrawn' } }),
    Object.assign(new Error('合集已撤回'), { statusCode: 404 }),
  ]) {
    revocation = error;
    await page.loadCollection();
    assert.equal(page.data.contentReady, false);
    assert.equal(page.data.chapters.length, 0);
    assert.equal(page.data.collection, null);
    assert.match(page.data.error, /合集已撤回/);
  }
});

test('a book with no readable chapters keeps the cover and has no work or share action', async () => {
  const { page } = readerRuntime({
    readPublishedCollection: async () => ({
      collection_id: 'collection-book', version: 2, title: '案例册', layout: 'chapters',
      chapters: [], items: [{ title: '孤立项', available: true }],
    }),
  });
  page.onLoad({ collection_id: 'collection-book', collection_version: '2' });
  await tick();
  assert.equal(page.data.collection.title, '案例册');
  assert.equal(page.data.availableCount, 0);
  assert.equal(page.data.matchingCount, 0);
  assert.equal(page.data.chapters.length, 0);
  assert.equal(page.getFriendSharePayload().path, undefined);
});

test('native collection reader renders the selected chapter and an empty book state', t => {
  const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
  if (!fs.existsSync(compiler)) return t.skip('WXML compiler unavailable');
  const file = './pages/collectionreader/collectionreader.wxml';
  const { execFileSync } = require('node:child_process');
  const source = execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 });
  const context = { window: {}, console };
  vm.runInNewContext(source, context);
  const render = context.$gwx(file);
  const data = {
    __profileAccessMounted: true, collection: { layout: 'chapters', title: '案例册', curator_name: '整理人甲' },
    chapters: [{ start: 0, count: 1, title: '建筑外观', availableCount: 1 }, { start: 2, count: 1, title: '空间风格', availableCount: 1 }],
    chapterStart: 2, availableCount: 2, matchingCount: 1, sortLabels: ['合集顺序'],
    columns: [[{ index: 2, available: true, title: '外廊照片' }], []],
  };
  const tree = JSON.stringify(render(data));
  assert.match(tree, /章节目录/);
  assert.match(tree, /chapter-2.*chapter-tab active/);
  assert.match(tree, /建筑外观/);
  assert.match(tree, /空间风格/);
  assert.match(tree, /外廊照片/);
  assert.match(tree, /整理人甲/);
  assert.match(tree, /复制链接|retryTrackedSharing/);
  assert.doesNotMatch(tree, /"openType":"share"|普通分享|准备分享/);
  const readyTree = JSON.stringify(render({ ...data, trackedFriendReady: true }));
  assert.equal(readyTree.match(/"openType":"share"/g)?.length, 1);
  assert.doesNotMatch(readyTree, /普通分享|准备分享|retryTrackedSharing/);
  const emptyTree = JSON.stringify(render({ ...data, chapters: [], matchingCount: 0, availableCount: 0 }));
  assert.match(emptyTree, /此合集暂无可浏览的章节/);
  assert.doesNotMatch(emptyTree, /章节目录|外廊照片|普通分享/);
});

test('collection reader renders before optional covers, bounds downloads and isolates a failed image', async () => {
  const pending = [];
  const { page } = readerRuntime({
    readPublishedCollection: async () => ({ collection_id: 'collection-large', version: 1, cover: { url: '/hero' }, items: Array.from({ length: 500 }, (_, index) => ({ title: '作品' + index, available: true, presentation: 'gallery', cover: { url: '/cover-' + index, width: 400, height: 500 } })) }),
    mediaURL: url => url,
  }, '', url => new Promise((resolve, reject) => pending.push({ url, resolve, reject })));
  page.onLoad({ collection_id: 'collection-large', collection_version: '1' });
  await tick();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.loading, false);
  assert.equal(page.data.columns.flat().length, 24);
  assert.equal(pending.length, 5, 'four visible item covers plus the independent hero');
  pending.find(item => item.url === '/hero').reject(new Error('broken hero'));
  pending.find(item => item.url === '/cover-0').reject(new Error('broken cover'));
  pending.find(item => item.url === '/cover-1').resolve('wxfile://cover-1');
  await tick();
  assert.equal(page.data.contentReady, true);
  assert.equal(page.data.error, '');
  assert.equal(page.directoryItems[0].cover_url, '');
  assert.equal(page.directoryItems[1].cover_url, 'wxfile://cover-1');
  assert.equal(pending.length, 7, 'each settled cover advances one worker');
  page.onHide();
  pending.find(item => item.url === '/cover-2').resolve('wxfile://late-cover');
  await tick();
  assert.equal(page.directoryItems[2].cover_url, '', 'late image results cannot revive a hidden load');
});

test('collection editor renders a large selection before cover resolution and enforces the advertised limit', async () => {
  const pending = [];
  const items = Array.from({ length: 60 }, (_, index) => ({ content_id: 'source-' + index, content_version: 1, available: true, cover: { media_id: 'cover-' + index, url: '/cover-' + index } }));
  const { page } = pageRuntime({
    getCollection: async () => ({ collection_id: 'collection-large', revision: 1, title: '大合集', owner_id: 'owner-a', items }),
    listCandidates: async () => ({ items: [] }),
    mediaURL: url => url,
  }, 'designer-session', url => new Promise(resolve => pending.push({ url, resolve })));
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ maxItems: 60, ownerChoices: [{ owner_id: 'owner-a' }] });
  await page.openEditorByID('collection-large', 1);
  assert.equal(page.data.editing, true);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.selectedItems.length, 60);
  assert.equal(pending.length, 4);
  page.setData({ candidates: [{ content_id: 'one-too-many', content_version: 1, available: true }] });
  page.toggleCandidate({ currentTarget: { dataset: { id: 'one-too-many', version: 1 } } });
  assert.equal(page.data.selectedItems.length, 60);
  assert.match(page.data.error, /最多 60 个/);
  page.moveItem({ currentTarget: { dataset: { index: 0, direction: 1 } } });
  pending[0].resolve('wxfile://cover-zero');
  await tick();
  assert.equal(page.data.selectedItems[1].content_id, 'source-0');
  assert.equal(page.data.selectedItems[1].cover_url, 'wxfile://cover-zero', 'a delayed cover follows its source after a reorder');
});

test('returning to an open collection editor resumes unfinished covers without losing unsaved edits', async () => {
  const pending = [];
  const item = { content_id: 'source-one', content_version: 1, available: true, cover: { media_id: 'cover-one', url: '/cover-one' } };
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    listCollections: async () => ({ items: [] }),
    getCollection: async () => ({ collection_id: 'collection-resume', revision: 1, title: '原名称', owner_id: 'owner-a', items: [item] }),
    listCandidates: async () => ({ items: [] }),
    mediaURL: url => url,
  }, 'designer-session', url => new Promise(resolve => pending.push({ url, resolve })));
  page.onShow(); await tick();
  await page.openEditorByID('collection-resume', page.epoch);
  page.setTitle({ detail: { value: '未保存的新名称' } });
  assert.equal(pending.length, 1);
  page.onHide(); page.onShow();
  await tick(); await tick();
  assert.equal(pending.length, 2, 'the new foreground lifecycle resumes missing selected covers');
  pending[0].resolve('wxfile://obsolete');
  pending[1].resolve('wxfile://resumed');
  await tick();
  assert.equal(page.data.selectedItems[0].cover_url, 'wxfile://resumed');
  assert.equal(page.data.title, '未保存的新名称');
  assert.equal(page.data.dirty, true);
  assert.equal(page.data.editing, true);
});

test('closing a publication preview does not cancel the editor selection cover queue', async () => {
  const pending = [];
  const items = Array.from({ length: 8 }, (_, index) => ({ content_id: 'source-' + index, content_version: 1, available: true, cover: { media_id: 'cover-' + index, url: '/cover-' + index } }));
  const collection = { collection_id: 'collection-preview', revision: 1, title: '合集', owner_id: 'owner-a', items };
  const { page } = pageRuntime({
    getCollection: async () => collection,
    previewCollection: async () => ({ preview_token: 'preview-current', collection }),
    listCandidates: async () => ({ items: [] }),
    mediaURL: url => url,
  }, 'designer-session', url => new Promise(resolve => pending.push({ url, resolve })));
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  await page.openEditorByID(collection.collection_id, 1);
  assert.equal(pending.length, 4);
  await page.previewCurrent();
  assert.equal(pending.length, 8, 'selection and preview each have four bounded workers');
  page.closePreview();
  pending[0].resolve('wxfile://selection-resolved');
  pending[4].resolve('wxfile://obsolete-preview');
  await tick();
  assert.equal(page.data.selectedItems[0].cover_url, 'wxfile://selection-resolved');
  assert.equal(page.data.preview, null);
  assert.equal(pending.length, 9, 'only the live selection advances to its next cover');
  page.hydrateItems('selectedItems', page.data.selectedItems, () => true);
  assert.equal(pending.length, 9, 'restarting selection hydration reuses the same four workers');
});

test('collection pages stay clean and use the existing navigation and brand palette', () => {
  for (const name of ['projectcollections', 'collectionreader']) {
    const config = JSON.parse(fs.readFileSync(path.join(root, 'pages', name, name + '.json'), 'utf8'));
    assert.equal(config.usingComponents['navigation-bar'], '/components/navigation-bar/navigation-bar');
    const template = fs.readFileSync(path.join(root, 'pages', name, name + '.wxml'), 'utf8');
    const style = fs.readFileSync(path.join(root, 'pages', name, name + '.wxss'), 'utf8');
    assert.match(template, /<navigation-bar/);
    assert.doesNotMatch(template, /后端|接口|固定快照|能力开关|实现说明/);
    assert.doesNotMatch(style, /font-family\s*:/);
  }
});

test('collection editing and reading keep each work format visible', async () => {
  const api = {
    mutationKey: () => 'collection-format-key',
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: async () => ({ items: [] }),
    listCandidates: async () => ({ items: [
      { content_id: 'gallery-0001', content_version: 1, title: '图集', presentation: 'gallery' },
      { content_id: 'video-0001', content_version: 1, title: '视频', presentation: 'video' },
    ] }),
    mediaURL: () => '',
  };
  const { page } = pageRuntime(api);
  page.onShow(); await tick(); await page.startCreate();
  assert.deepEqual(Array.from(page.data.candidates, item => item.format_label), ['图集笔记', '视频笔记']);
  const editor = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  const reader = fs.readFileSync(path.join(root, 'pages/collectionreader/collectionreader.wxml'), 'utf8');
  assert.match(editor, /{{item\.format_label}}/);
  assert.match(reader, /item\.format_label/);
});

test('collection editor keeps a single hierarchy and offers only the draft save action', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  const style = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxss'), 'utf8');
  assert.doesNotMatch(template, /page-title">我的合集/);
  assert.match(template, /class="collection-tree"/);
  assert.doesNotMatch(template, /▱|folder-mark/);
  assert.match(template, /bindtap="toggleCollection"/);
  assert.match(template, /移出合集/);
  assert.match(template, /本级合集为空，添加作品后可移入子合集/);
  assert.match(template, /我的合集/);
  assert.match(template, /wx:if="{{selectedItems\.length}}" class="section selected-section"/);
  assert.match(template, /暂无已发布作品/);
  assert.doesNotMatch(template, /class="secondary" bindtap="closeEditor"/);
  assert.match(template, /bindtap="saveDraft"/);
  assert.doesNotMatch(template, /bindtap="previewCurrent"|共享发布|选章/);
  assert.match(style, /\.form-card input\{[^}]*height:88rpx;[^}]*line-height:88rpx;[^}]*padding:0 24rpx/);
});

test('collection save cannot overwrite edits made while its request is in flight',async()=>{
 let finish;
 const api={mutationKey:()=> 'key',workbenchContext:async()=>({owners:['owner-a'],owner_choices:[{owner_id:'owner-a',display_name:'设计师昵称'}]}),listCollections:async()=>({items:[]}),listCandidates:async()=>({items:[]}),saveCollection:()=>new Promise(r=>finish=r),mediaURL:()=>''};
 const {page}=pageRuntime(api);page.onShow();await tick();
 page.setData({editing:true,title:'原稿',owners:['owner-a'],ownerChoices:[{owner_id:'owner-a',display_name:'设计师昵称'}],selectedItems:[{content_id:'content-0001',content_version:1}]});
 const saving=page.saveDraft();page.setTitle({detail:{value:'继续编辑'}});
 finish({collection_id:'collection-0001',revision:1,title:'原稿',items:[{content_id:'content-0001',content_version:1}]});await saving;
 assert.equal(page.data.title,'继续编辑');assert.equal(page.data.dirty,true);assert.equal(page.data.current.revision,1);
});

test('collection cover download cannot overwrite edits made after save returns',async()=>{
 let finishMedia;
 const api={mutationKey:()=> 'key',workbenchContext:async()=>({owners:['owner-a'],owner_choices:[{owner_id:'owner-a',display_name:'设计师昵称'}]}),listCollections:async()=>({items:[]}),listCandidates:async()=>({items:[]}),saveCollection:async input=>({collection_id:'collection-0001',revision:1,title:input.title,owner_id:'owner-a',items:[{content_id:'content-0001',content_version:1,cover:{url:'/cover'}}]}),mediaURL:value=>'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media'+value};
 const {page}=pageRuntime(api,'designer-session',()=>new Promise(resolve=>{finishMedia=resolve;}));page.onShow();await tick();
 page.setData({editing:true,title:'原稿',owners:['owner-a'],ownerChoices:[{owner_id:'owner-a',display_name:'设计师昵称'}],selectedItems:[{content_id:'content-0001',content_version:1}]});
 const saving=page.saveDraft();await tick();page.setTitle({detail:{value:'继续编辑'}});finishMedia('wxfile://tmp/cover');await saving;
 assert.equal(page.data.title,'继续编辑');assert.equal(page.data.dirty,true);
});

test('collection editor asks before dropping changes and modal callbacks cannot clear another account',async()=>{
 const {page,modals,storage}=pageRuntime({});
 page.visible=true;page.account='designer-session';page.epoch=1;page.setData({editing:true,dirty:true,title:'未保存'});
 page.closeEditor();assert.equal(modals.length,1);
 page.setData({editing:true,title:'另一个账号'});storage.token='other';modals[0].success({confirm:true});
 assert.equal(page.data.editing,true);assert.equal(page.data.title,'另一个账号');
});

test('late collection responses cannot replace a newly opened collection',async()=>{
 const pending=[];const {page}=readerRuntime({readPublishedCollection:()=>new Promise(r=>pending.push(r)),mediaURL:()=>''});
 page.onLoad({collection_id:'collection-old',collection_version:'1'});
 page.onUnload();page.onLoad({collection_id:'collection-new',collection_version:'2'});
 pending[1]({collection_id:'collection-new',version:2,items:[]});await tick();
 pending[0]({collection_id:'collection-old',version:1,items:[]});await tick();
 assert.equal(page.data.collection.collection_id,'collection-new');
});

for (const method of ['removeItem', 'toggleCandidate']) {
  test(`collection ${method} keeps the selected cover attached to its source`, () => {
    const { page } = pageRuntime({});
    const items = ['a', 'b', 'c'].map(content_id => ({ content_id, content_version: 1 }));
    page.setData({ selectedItems: items, candidates: items, coverItemIndex: 1 });
    const remove = index => page[method]({ currentTarget: { dataset: { index, id: page.data.selectedItems[index].content_id, version: 1 } } });
    remove(0);
    assert.equal(page.data.coverItemIndex, 0);
    assert.equal(page.data.selectedItems[page.data.coverItemIndex].content_id, 'b');
    assert.equal(page.draftInput().cover_item_index, 0);
    remove(0);
    assert.equal(page.data.coverItemIndex, null);
    assert.equal(page.draftInput().cover_item_index, undefined);
  });
}

for (const method of ['moveItem', 'topItem']) {
  test(`collection ${method} sends the updated cover index to the rendered view`, () => {
    const { page } = pageRuntime({});
    const items = ['a', 'b', 'c'].map(content_id => ({ content_id, content_version: 1 }));
    page.setData({ selectedItems: items, candidates: items, coverItemIndex: 1 });
    const updates = [];
    const setData = page.setData.bind(page);
    page.setData = values => { updates.push(values); setData(values); };
    page[method]({ currentTarget: { dataset: { index: 1, direction: -1 } } });
    assert.equal(page.data.selectedItems[0].content_id, 'b');
    assert.equal(page.data.coverItemIndex, 0);
    assert.equal(updates.at(-1).coverItemIndex, 0);
  });
}

test('reopening a collection preserves its saved cover when editing its title', async () => {
  const items = ['a', 'b'].map(content_id => ({ content_id, content_version: 1, cover: { media_id: 'cover-' + content_id, url: '/cover-' + content_id } }));
  const savedInputs = [];
  const collection = { collection_id: 'collection-0001', owner_id: 'owner-a', title: '原名称', revision: 1, items, cover: items[1].cover };
  const { page } = pageRuntime({
    getCollection: async () => collection,
    listCandidates: async () => ({ items }),
    mediaURL: value => value,
    saveCollection: async input => { savedInputs.push(input); return { ...collection, title: input.title, revision: 2 }; },
  });
  page.visible = true;
  page.account = 'designer-session';
  page.epoch = 1;
  await page.openEditorByID(collection.collection_id, 1);
  assert.equal(page.data.coverItemIndex, 1);
  page.setTitle({ detail: { value: '新名称' } });
  await page.saveDraft();
  assert.equal(savedInputs[0].cover_item_index, 1);
});

test('collection preview resolves its hero and item covers while preserving the publish token', async () => {
  const downloads = [], published = [];
  const { page } = pageRuntime({
    previewCollection: async () => ({ preview_token: 'verified-token', collection: { title: '庭院合集', description: '设计案例', cover: { url: '/hero' }, items: [{ content_id: 'work-a', content_version: 2, title: '庭院', cover: { url: '/work' } }, { content_id: 'work-b', content_version: 1, title: '无图案例' }] } }),
    mediaURL: value => 'https://api.example' + value,
    mutationKey: () => 'publish-key',
    publishCollection: async (...args) => { published.push(args); return { version: 1 }; },
    listCollections: async () => ({ items: [] }),
  }, 'designer-session', async url => { downloads.push(url); return 'wxfile://' + url.split('/').at(-1); });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ current: { collection_id: 'collection-a', revision: 3 }, selectedItems: [{ content_id: 'work-a', content_version: 2 }], dirty: false });
  await page.previewCurrent();
  await tick();
  assert.equal(page.data.preview.preview_token, 'verified-token');
  assert.equal(page.data.preview.collection.cover_url, 'wxfile://hero');
  assert.equal(page.data.preview.collection.items[0].cover_url, 'wxfile://work');
  assert.equal(page.data.preview.collection.items[1].cover_url, '');
  assert.deepEqual(downloads.sort(), ['https://api.example/hero', 'https://api.example/work']);
  await page.publishCurrent();
  assert.equal(published[0][2], 'verified-token');
});

test('collection preview cover completion cannot restore a previous account preview', async () => {
  let finish;
  const { page, storage } = pageRuntime({
    previewCollection: async () => ({ preview_token: 'old-token', collection: { cover: { url: '/hero' }, items: [] } }),
    mediaURL: value => 'https://api.example' + value,
    workbenchContext: async () => ({ owners: [], owner_choices: [] }),
    listCollections: async () => ({ items: [] }),
  }, 'designer-session', () => new Promise(resolve => { finish = resolve; }));
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ current: { collection_id: 'collection-a', revision: 3 }, selectedItems: [{ content_id: 'work-a', content_version: 2 }], dirty: false });
  const pending = page.previewCurrent();
  await tick();
  storage.token = 'other-account';
  page.onShow();
  if (finish) finish('wxfile://old-cover');
  await pending;
  await tick();
  assert.equal(page.data.preview, null);
});

test('published collection opens its fixed reader only after the draft has been saved', () => {
  const { page, navigations } = pageRuntime({});
  page.setData({ current: { collection_id: 'collection-0001', version: 2, status: 'published' }, dirty: false });
  page.openPublished();
  assert.equal(navigations[0], '/pages/collectionreader/collectionreader?collection_id=collection-0001&collection_version=2');
  page.setData({ dirty: true });
  page.openPublished();
  assert.equal(navigations.length, 1, '新修改不能被误当成已发布版本');
  page.setData({ dirty: false, current: { collection_id: 'collection-0001', version: 0, status: 'draft' } });
  page.openPublished();
  assert.equal(navigations.length, 1);
});


test('collection more actions preserve confirmation and ignore a previous-account choice', () => {
  const { page, storage, modals, actionSheets } = pageRuntime({});
  page.visible = true; page.epoch = 1; page.account = storage.token;
  page.setData({ collections: [{ collection_id: 'collection-a', version: 0, revision: 1, status: 'draft' }] });
  const event = { currentTarget: { dataset: { id: 'collection-a' } } };
  page.openCollectionMore(event);
  assert.deepEqual(Array.from(actionSheets[0].itemList), ['重命名', '移动到', '解散合集', '新建子合集']);
  assert.equal(modals.length, 0);
  storage.token = 'other-account';
  actionSheets[0].success({ tapIndex: 0 });
  assert.equal(modals.length, 0, '旧账号选择不弹出新账号的删除确认');
});

test('collection management safely dissolves the current revision through the transactional endpoint', async () => {
  const calls = [];
  const { page, actionSheets } = pageRuntime({ dissolveCollection: async (...args) => calls.push(args), listCollections: async () => ({ items: [] }) });
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ collections: [{ collection_id: 'collection-a', version: 2, revision: 5, status: 'revoked' }] });
  page.openCollectionMore({ currentTarget: { dataset: { id: 'collection-a' } } });
  assert.deepEqual(Array.from(actionSheets[0].itemList), ['恢复为草稿', '解散合集']);
  actionSheets[0].success({ tapIndex: actionSheets[0].itemList.indexOf('解散合集') });
  await tick();
  assert.deepEqual(calls[0], ['collection-a', 5]);
  assert.equal(page.data.collections.length, 0);
});

test('collection move chooser presents every loaded root in one in-page target list', () => {
  const { page, actionSheets } = pageRuntime({});
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  const current = { collection_id: 'child-a', parent_id: 'root-0', owner_id: 'owner-a', revision: 1, status: 'draft', created_at: '2026-01-01' };
  const roots = Array.from({ length: 7 }, (_, index) => ({ collection_id: 'root-' + index, parent_id: '', owner_id: 'owner-a', revision: 1, status: 'draft', title: '根合集' + index, created_at: '2026-01-0' + (index + 1) }));
  page.setData({ collections: [current, ...roots] });
  page.moveCollection(current);
  assert.equal(actionSheets.length, 0, '目标选择不再链式打开原生 action sheet');
  assert.equal(page.data.movePickerOpen, true);
  assert.equal(page.data.movePickerTargets.length, 7, '根级入口与除当前父级外的 6 个根合集一次显示');
  assert.ok(page.data.movePickerTargets.some(target => target.title === '根合集1'));
});

test('editing during a pending collection preview rejects its stale token', async () => {
  let finish, publications = 0;
  const { page } = pageRuntime({
    previewCollection: () => new Promise(resolve => { finish = resolve; }), mediaURL: () => '',
    publishCollection: async () => { publications += 1; return {}; }, mutationKey: () => 'publish-key',
    listCollections: async () => ({ items: [] }),
  });
  Object.assign(page, { visible: true, account: 'designer-session', epoch: 1 });
  page.setData({ current: { collection_id: 'collection-0001', revision: 1, owner_id: 'owner-a' }, title: '原题', selectedItems: [{ content_id: 'content-0001', content_version: 1 }], dirty: false });
  const pending = page.previewCurrent();
  page.setTitle({ detail: { value: '刚修改的标题' } });
  finish({ preview_token: 'stale-preview', collection: { title: '原题', items: [] } });
  await pending;
  assert.equal(page.data.preview, null);
  assert.equal(page.data.busy, false);
  await page.publishCurrent();
  assert.equal(publications, 0);
});

test('collection candidates follow the target owner and ignore a previous-owner response', async () => {
  const queries = [], finishes = [];
  const { page } = pageRuntime({ listCandidates: query => { queries.push(query); return new Promise(resolve => finishes.push(resolve)); }, mediaURL: () => '' });
  Object.assign(page, { visible: true, account: 'designer-session', epoch: 1 });
  page.setData({ ownerChoices: [{ owner_id: 'owner-a' }, { owner_id: 'owner-b' }], ownerIndex: 0, editing: true });
  const first = page.loadCandidates(false);
  page.setOwner({ detail: { value: 1 } });
  assert.equal(queries[0].owner, 'owner-a');
  assert.equal(queries[1].owner, 'owner-b');
  finishes[1]({ items: [{ content_id: 'company-one', content_version: 1 }] }); await tick();
  finishes[0]({ items: [{ content_id: 'personal-old', content_version: 1 }] }); await first;
  assert.equal(page.data.candidates[0].content_id, 'company-one');
});

test('document collection entry preselects a private item in an owned collection', async () => {
  const item = { content_id: 'document-0001', type: 'document', owner_id: 'owner-a', status: 'draft', title: '私有文档' };
  const collection = { collection_id: 'collection-0001', owner_id: 'owner-a', title: '现有合集', revision: 4, items: [] };
  const calls = [];
  const { page, navigations } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    getContent: async id => { assert.equal(id, item.content_id); return item; },
    listCollections: async () => ({ items: [collection] }),
    getCollection: async () => collection,
    listCandidates: async () => ({ items: [] }),
    saveCollection: async (input, id) => {
      calls.push([input, id]);
      return { ...collection, revision: 5, items: [{ ...input.items[0], type: 'document', available: true }] };
    },
    mediaURL: () => '',
  });
  page.onLoad({ add_document_id: item.content_id });
  page.onShow(); await tick();
  assert.equal(page.data.pendingItem.title, item.title);
  assert.equal(page.data.pendingItem.source_key, 'document-0001:0');
  await page.openEditor({ currentTarget: { dataset: { id: collection.collection_id } } });
  assert.equal(page.data.dirty, true);
  await page.saveDraft();
  assert.equal(calls[0][1], collection.collection_id);
  assert.equal(calls[0][0].expected_revision, 4);
  assert.equal(calls[0][0].items[0].content_id, item.content_id);
  assert.equal(calls[0][0].items[0].content_version, 0);
  await page.previewCurrent();
  assert.equal(page.data.preview, null, 'only private documents cannot be published');
  page.openDocument({ currentTarget: { dataset: { id: item.content_id } } });
  assert.deepEqual(navigations, ['/pages/documentpreview/documentpreview?id=document-0001']);
});

test('sharing a document by card keeps its collection entry private', async () => {
  const document = { content_id: 'doc-shared', type: 'document', owner_id: 'owner-a', status: 'published', version: 1 };
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    listCollections: async () => ({ items: [] }),
    getContent: async () => document,
  });
  page.onLoad({ add_document_id: document.content_id });
  await page.onShow();
  assert.equal(page.data.pendingItem?.source_key, 'doc-shared:0');
});

test('private selected documents hydrate page one without exposing it in publication preview', async () => {
  const document = { content_id: 'document-private', type: 'document', owner_id: 'owner-a', status: 'draft', title: '私有 PDF' };
  const work = { content_id: 'work-public', content_version: 2, title: '公开作品' };
  const collection = { collection_id: 'collection-private-doc', owner_id: 'owner-a', title: '现有合集', revision: 1, items: [work] };
  const pending = [];
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    getContent: async () => document,
    listCollections: async () => ({ items: [collection] }),
    getCollection: async () => collection,
    listCandidates: async () => ({ items: [] }),
    downloadDocumentPreviewPage: (id, number) => new Promise(resolve => pending.push({ id, number, resolve })),
    saveCollection: async input => ({
      ...collection, revision: 2, items: input.items.map(item => item.content_version ? work : { ...document, available: true }),
    }),
    previewCollection: async () => ({ preview_token: 'public-preview', collection: { ...collection, items: [work] } }),
    mediaURL: () => '',
  });
  page.onLoad({ add_document_id: document.content_id });
  page.onShow(); await tick();
  await page.openEditor({ currentTarget: { dataset: { id: collection.collection_id } } });
  page.topItem({ currentTarget: { dataset: { index: 1 } } });
  assert.deepEqual(pending.map(({ id, number }) => [id, number]), [['document-private', 1]]);
  pending[0].resolve('wxfile://private-page-one');
  await tick();
  assert.equal(page.data.selectedItems[0].cover_url, 'wxfile://private-page-one');
  await page.saveDraft();
  assert.equal(page.data.selectedItems[0].cover_url, 'wxfile://private-page-one');
  await page.previewCurrent();
  assert.equal(page.data.preview.collection.items.length, 1);
  assert.equal(page.data.preview.collection.items[0].content_id, 'work-public');
  assert.doesNotMatch(JSON.stringify(page.data.preview), /private-page-one/);
  assert.equal(pending.length, 1);
});

test('new collection downloads the selected document cover and discards it on account change', async () => {
  const document = { content_id: 'document-first', type: 'document', owner_id: 'owner-a', status: 'draft', title: '私有 PDF' };
  const pending = [];
  const { page, storage } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    getContent: async () => document,
    listCollections: async () => ({ items: [] }),
    listCandidates: async () => ({ items: [] }),
    downloadDocumentPreviewPage: (id, number) => new Promise(resolve => pending.push({ id, number, resolve })),
    mediaURL: () => '',
    mutationKey: () => 'create-key',
  });
  page.onLoad({ add_document_id: document.content_id });
  page.onShow(); await tick();
  await page.startCreate();
  assert.deepEqual(pending.map(({ id, number }) => [id, number]), [['document-first', 1]]);
  storage.token = '';
  page.onShow();
  pending[0].resolve('wxfile://previous-account-private-page');
  await tick();
  assert.equal(page.data.loginRequired, true);
  assert.equal(page.data.selectedItems.length, 0);
  assert.doesNotMatch(JSON.stringify(page.data), /previous-account-private-page/);
});

test('saving a selected work updates the directory without fetching its folder cover', async () => {
  const cover = { media_id: 'cover-work', url: '/stored-cover' };
  const work = { content_id: 'work-one', content_version: 1, cover, available: true };
  const pending = [];
  const { page } = activeEditor({ saveCollection: async () => ({ collection_id: 'collection-late-cover', revision: 8, cover, items: [work] }) },
    [work], url => new Promise(resolve => pending.push(resolve)));
  await page.saveDraft();
  assert.equal(page.data.directoryRows[0].collection_id, 'collection-late-cover');
  assert.equal(page.data.directoryRows[0].cover_url, '');
  page.closeEditor();
  pending.forEach(resolve => resolve('wxfile://tmp/stored-cover'));
  await tick();
  assert.equal(page.data.directoryRows[0].cover_url, '');
});

test('saving references repairs zero legacy counts and counts different versions of one note once in the overview', async () => {
  const items = [{ content_id: 'one', content_version: 1 }, { content_id: 'one', content_version: 2 }, { content_id: 'two', content_version: 1 }];
  const { page } = activeEditor({ saveCollection: async () => ({ collection_id: 'collection-a', items, direct_count: 0, total_count: 0 }) }, items);
  await page.saveDraft();
  assert.equal(page.data.directoryRows[0].direct_count, 3);
  assert.equal(page.data.directoryRows[0].total_count, 2);
});

function sourceUnavailable(items) {
  return Object.assign(new Error('请移除失效作品后重试'), {
    statusCode: 404,
    data: { reason: 'project_collection_sources_unavailable', unavailable_items: items },
  });
}

function activeEditor(api = {}, items = [{ content_id: 'source-a', content_version: 1, title: '案例甲' }], resolveProtectedMediaURL) {
  const runtime = pageRuntime({ mediaURL: value => value, ...api }, undefined, resolveProtectedMediaURL);
  Object.assign(runtime.page, { visible: true, epoch: 1, account: runtime.storage.token });
  runtime.page.setData({
    editing: true, title: '精选案例', description: '原简介', selectedItems: items, candidates: items,
    current: { collection_id: 'collection-a', revision: 7, owner_id: 'owner-a', status: 'draft', items },
  });
  return runtime;
}

test('a withdrawn collection offers restoration, retains its notes and never publishes on restore', async () => {
  const old = { collection_id: 'collection-a', owner_id: 'owner-a', status: 'revoked', revision: 7, version: 3, title: '原合集', items: [{ content_id: 'original', content_version: 2 }] };
  const restored = { ...old, status: 'draft', revision: 8 };
  const calls = [];
  const { page, actionSheets } = activeEditor({
    mutationKey: () => 'restore-key',
    restoreCollection: async (...args) => { calls.push(args); return restored; },
    getCollection: async () => restored, listCollections: async () => ({ items: [restored] }), listCandidates: async () => ({ items: [] }),
  });
  page.setData({ editing: false, managing: true, managementCollection: old, collections: [old] });
  page.openCollectionMore({ currentTarget: { dataset: { id: old.collection_id } } });
  assert.ok(actionSheets[0].itemList.includes('恢复为草稿'));
  await page.restoreCollection({ currentTarget: { dataset: { id: old.collection_id } } });
  assert.deepEqual(JSON.parse(JSON.stringify(calls)), [[old.collection_id, 7, 'restore-key']]);
  assert.equal(page.data.current.status, 'draft');
  assert.equal(page.data.selectedItems[0].content_id, 'original');
  assert.equal(page.data.preview, null);
});

test('filing a direct work uses one atomic exact-version request and leaves other memberships alone', async () => {
  const work = { type: 'article', content_id: 'work-0001', content_version: 2, title: '原稿', available: true };
  const parent = { collection_id: 'root-folder', owner_id: 'owner-a', title: '我的', revision: 3, items: [work] };
  const target = { collection_id: 'sub-folder', parent_id: parent.collection_id, owner_id: parent.owner_id, title: '法式', revision: 5, items: [] };
  const other = { ...target, collection_id: 'other-folder', items: [work] };
  const requests = [];
  const { page } = activeEditor({ getCollection: async id => id === parent.collection_id ? parent : target,
    moveCollectionItem: async (id, payload) => { requests.push({ id, payload }); return { collections: [] }; },
    listCollections: async () => ({ items: [parent, target, other] }) });
  page.setData({ editing: false, managing: true, managementCollection: parent, managementChildren: [target, other], collections: [parent, target, other] });
  await page.fileWork(work, target.collection_id, parent);
  assert.equal(requests.length, 1);
  assert.deepEqual(JSON.parse(JSON.stringify(requests[0])), { id: 'root-folder', payload: {
    expected_revision: 3, target_id: 'sub-folder', target_revision: 5, content_id: 'work-0001', content_version: 2,
  } });
});

test('legacy gallery and video entries request real thumbnails in management and editing', async () => {
  const refs = [{ type: 'article', presentation: 'gallery', content_id: 'old-gallery', content_version: 3, available: true },
    { type: 'article', presentation: 'video', content_id: 'old-video', content_version: 2, available: true }];
  const downloads = [];
  const api = { downloadItemPreview: async item => { downloads.push(item.content_id); return 'wxfile://tmp/' + item.content_id; } };
  const { page } = activeEditor(api, []);
  page.setData({ selectedItems: page.deferredItems(refs, true) });
  page.hydrateSelection();
  await tick(); await tick();
  assert.deepEqual(Array.from(page.data.selectedItems, row => row.cover_url), refs.map(item => 'wxfile://tmp/' + item.content_id));
  page.setData({ editing: false, managing: true, managementItems: page.deferredItems(refs, true), managementSourceItems: [] });
  page.hydrateItems('managementItems', page.data.managementItems, () => true);
  await tick(); await tick();
  assert.deepEqual(Array.from(page.data.managementItems, row => row.cover_url), refs.map(item => 'wxfile://tmp/' + item.content_id));
});

test('cleaning unavailable works keeps private documents in the draft and out of the public preview', async () => {
  const document = { content_id: 'document-a', content_version: 0, type: 'document', available: true };
  const work = { content_id: 'source-a', content_version: 2, type: 'article', available: true };
  const stale = { content_id: 'source-a', content_version: 1, type: 'article', available: false };
  const saved = [];
  const { page } = activeEditor({
    saveCollection: async input => {
      saved.push(input);
      return { ...page.data.current, revision: 8, items: [document, work] };
    },
    previewCollection: async () => ({ preview_token: 'public-preview', collection: { items: [work] } }),
  }, [document, stale, work]);

  await page.previewCurrent();

  assert.match(page.data.notice, /已自动移除 1 个失效作品/);
  assert.deepEqual(Array.from(saved[0].items, item => [item.content_id, item.content_version]), [['document-a', 0], ['source-a', 2]]);
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.source_key), ['document-a:0', 'source-a:2']);
  assert.deepEqual(Array.from(page.data.preview.collection.items, item => item.source_key), ['source-a:2']);
});

test('collection editor opens unavailable sources and failed optional covers without losing fixed versions', async () => {
  const downloads = [];
  const items = [
    { content_id: 'source-a', content_version: 1, title: '失效旧版', available: false, cover: { media_id: 'old-cover', url: '/old-cover' } },
    { content_id: 'source-a', content_version: 2, title: '可用新版', available: true, cover: { media_id: 'new-cover', url: '/new-cover' } },
  ];
  const collection = { collection_id: 'collection-a', revision: 4, owner_id: 'owner-a', title: '合集', items, cover: items[0].cover };
  const { page } = pageRuntime({
    getCollection: async () => collection,
    listCandidates: async () => ({ items: [], next_cursor: 'more-sources' }),
    mediaURL: value => value,
  }, 'designer-session', async url => { downloads.push(url); throw new Error('cover download unavailable'); });
  Object.assign(page, { visible: true, epoch: 1, account: 'designer-session' });
  await page.openEditorByID('collection-a', 1);
  assert.equal(page.data.editing, true);
  assert.equal(page.data.error, '');
  assert.equal(page.data.current.revision, 4);
  assert.equal(page.data.unavailableCount, 1);
  assert.equal(page.data.selectedItems[0].title, '失效旧版');
  assert.equal(page.data.selectedItems[1].available, true, 'a missing candidate page or failed cover does not invalidate a source');
  assert.deepEqual(downloads, ['/new-cover']);
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.cover_url), ['', '']);
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.source_key), ['source-a:1', 'source-a:2']);
  assert.equal(page.data.coverItemIndex, null);
  assert.equal(page.data.dirty, false, 'read-time availability does not save or dirty the draft');
});

test('collection cleanup changes only the draft selection and preserves surviving order and cover', async () => {
  const saved = [];
  const items = [
    { content_id: 'source-a', content_version: 1, available: false },
    { content_id: 'source-a', content_version: 2, available: true },
    { content_id: 'source-b', content_version: 3, available: true },
  ];
  const { page } = activeEditor({
    saveCollection: async input => { saved.push(input); return { ...page.data.current, revision: 8, title: input.title, items: input.items }; },
  }, items);
  page.setData({ coverItemIndex: 2, preview: { preview_token: 'old-token' }, unavailableCount: 1 });
  page.removeUnavailableItems();
  assert.equal(saved.length, 0, 'cleanup remains local until Save');
  assert.equal(page.data.current.items.length, 3, 'stored snapshot is not mutated in place');
  assert.deepEqual(Array.from(page.data.selectedItems, item => [item.content_id, item.content_version]), [['source-a', 2], ['source-b', 3]]);
  assert.equal(page.data.coverItemIndex, 1);
  assert.equal(page.data.unavailableCount, 0);
  assert.equal(page.data.preview, null);
  assert.equal(page.data.dirty, true);
  assert.equal(page.data.title, '精选案例');
  assert.equal(page.data.description, '原简介');
  await page.saveDraft();
  assert.deepEqual(JSON.parse(JSON.stringify(saved[0].items)), [{ content_id: 'source-a', content_version: 2 }, { content_id: 'source-b', content_version: 3 }]);
  assert.equal(saved[0].expected_revision, 7);
  assert.equal(saved[0].cover_item_index, 1);
});

test('collection cleanup can save an empty draft and later add a replacement without publishing empty content', async () => {
  let saves = 0;
  const { page } = activeEditor({
    saveCollection: async input => { saves += 1; return { ...page.data.current, revision: 8, title: input.title, items: input.items }; },
  }, [{ content_id: 'source-a', content_version: 1, available: false }]);
  page.setData({ coverItemIndex: 0, unavailableCount: 1 });
  page.removeUnavailableItems();
  assert.equal(page.data.editing, true);
  assert.equal(page.data.selectedItems.length, 0);
  assert.equal(page.data.coverItemIndex, null);
  await page.saveDraft();
  assert.equal(saves, 1);
  assert.equal(page.data.current.items.length, 0);
  assert.equal(page.data.collections[0].item_count, 0);
  await page.previewCurrent();
  assert.match(page.data.error, /本级合集添加至少一个可公开作品/);
  page.setData({ candidates: [{ content_id: 'replacement', content_version: 4, available: true }] });
  page.toggleCandidate({ currentTarget: { dataset: { id: 'replacement', version: 4 } } });
  await page.saveDraft();
  assert.equal(saves, 2);
  assert.equal(page.data.current.items[0].content_id, 'replacement');
});

test('preview saves an empty draft after cleaning its last unavailable work', async () => {
  let saved, previews = 0;
  const { page } = activeEditor({
    saveCollection: async input => {
      saved = input;
      return { ...page.data.current, revision: 8, items: input.items };
    },
    previewCollection: async () => { previews += 1; },
  }, [{ content_id: 'source-a', content_version: 1, available: false }]);
  await page.previewCurrent();
  assert.equal(saved.items.length, 0);
  assert.equal(previews, 0);
  assert.equal(page.data.current.revision, 8);
  assert.equal(page.data.preview, null);
  assert.match(page.data.error, /本级合集添加至少一个可公开作品/);
  assert.match(page.data.notice, /已自动移除 1 个失效作品/);
});

test('saving cleans a newly unavailable exact version and retries only once', async () => {
  const stale = { content_id: 'source-a', content_version: 1 };
  const nextVersion = { content_id: 'source-a', content_version: 2 };
  const disappearedDuringRetry = { content_id: 'source-b', content_version: 3 };
  const attempts = [];
  const { page } = activeEditor({
    saveCollection: async input => {
      attempts.push(input);
      throw sourceUnavailable([attempts.length === 1 ? stale : disappearedDuringRetry]);
    },
  }, [stale, nextVersion, disappearedDuringRetry]);
  page.setData({ coverItemIndex: 1 });
  await page.saveDraft();
  assert.equal(attempts.length, 2);
  assert.deepEqual(Array.from(attempts[1].items, item => item.content_version), [2, 3]);
  assert.equal(attempts[1].cover_item_index, 0);
  assert.equal(attempts[1].expected_revision, 7);
  assert.equal(page.data.selectedItems[0].available, undefined);
  assert.equal(page.data.selectedItems[1].available, false);
  assert.equal(page.data.busy, false);
});

test('moving retains private documents, the chosen cover and collaborators after removing unavailable works', async () => {
  const knownStale = { content_id: 'source-a', content_version: 1, available: false };
  const newlyStale = { content_id: 'source-a', content_version: 2 };
  const document = { content_id: 'document-a', content_version: 0, type: 'document', available: true };
  const live = { content_id: 'source-b', content_version: 1, available: true };
  const collection = { collection_id: 'collection-a', revision: 7, owner_id: 'owner-a',
    title: '原合集', description: '原简介', items: [knownStale, newlyStale, document, live], cover_item_index: 3, collaborators: [18] };
  const attempts = [];
  const { page, storage } = pageRuntime({
    getCollection: async () => collection,
    listCollections: async () => ({ items: [] }),
    saveCollection: async (input, id) => {
      attempts.push(input);
      assert.equal(id, 'collection-a');
      if (attempts.length === 1) throw sourceUnavailable([newlyStale]);
    },
  });
  Object.assign(page, { visible: true, epoch: 1, account: storage.token });
  await page.changeCollection(collection, { parent_id: 'destination-a' }, '已移动为子合集');
  assert.equal(attempts.length, 2);
  assert.equal(attempts[0].cover_item_index, 2);
  assert.deepEqual(Array.from(attempts[1].items, item => item.content_id), ['document-a', 'source-b']);
  assert.equal(attempts[1].cover_item_index, 1);
  assert.equal(attempts[1].parent_id, 'destination-a');
  assert.equal(attempts[1].expected_revision, 7);
  assert.deepEqual(attempts[1].collaborators, [18]);
  assert.match(page.data.notice, /已移动为子合集.*已自动移除 2 个失效作品/);
  assert.deepEqual(Array.from(page.data.expandedCollectionIDs), ['destination-a']);
});

test('a concurrent move is not overwritten when confirming an older location', async () => {
  const summary = { collection_id: 'collection-a', parent_id: '' };
  const latest = { ...summary, revision: 8, parent_id: 'other-root' };
  let saves = 0;
  const { page, storage } = pageRuntime({
    getCollection: async () => latest,
    listCollections: async () => ({ items: [latest] }),
    saveCollection: async () => { saves += 1; },
  });
  Object.assign(page, { visible: true, epoch: 1, account: storage.token });
  await page.changeCollection(summary, { parent_id: 'destination-a' }, '已移动为子合集');
  assert.equal(saves, 0);
  assert.match(page.data.error, /位置已变更/);
  assert.equal(page.data.collections[0].parent_id, 'other-root');
});

test('collection source errors mark the exact requested version without overwriting newer edits', async () => {
  let rejectSave;
  const items = [
    { content_id: 'source-a', content_version: 1, cover_url: '/old-cover' },
    { content_id: 'source-a', content_version: 2, cover_url: '/new-cover' },
    { content_id: 'source-b', content_version: 1 },
  ];
  const { page } = activeEditor({ saveCollection: () => new Promise((_, reject) => { rejectSave = reject; }) }, items);
  const pending = page.saveDraft();
  page.setTitle({ detail: { value: '正在修改的标题' } });
  page.setDescription({ detail: { value: '正在修改的简介' } });
  const newItem = { content_id: 'new-source', content_version: 9 };
  page.setData({ selectedItems: [items[2], items[1], items[0], newItem], coverItemIndex: 2 });
  rejectSave(sourceUnavailable([items[0], newItem]));
  await pending;
  assert.equal(page.data.title, '正在修改的标题');
  assert.equal(page.data.description, '正在修改的简介');
  assert.equal(page.data.current.revision, 7);
  assert.equal(page.data.dirty, true);
  assert.deepEqual(Array.from(page.data.selectedItems, item => [item.content_id, item.content_version]), [['source-b', 1], ['source-a', 2], ['source-a', 1], ['new-source', 9]]);
  assert.equal(page.data.selectedItems[2].available, false);
  assert.equal(page.data.selectedItems[2].cover_url, '');
  assert.equal(page.data.selectedItems[1].available, undefined, 'another fixed version is preserved');
  assert.equal(page.data.selectedItems[3].available, undefined, 'an item not in the failed request cannot be marked');
  assert.equal(page.data.unavailableCount, 1);
  assert.equal(page.data.coverItemIndex, null);
  assert.equal(page.data.busy, false);
  assert.match(page.data.error, /下次操作时自动移除/);
});

for (const method of ['previewCurrent', 'publishCurrent']) {
  test(`collection ${method} recovers from an unavailable source with an updated preview`, async () => {
    const stale = { content_id: 'source-a', content_version: 1 };
    const valid = { content_id: 'source-b', content_version: 2 };
    let previews = 0, publications = 0;
    const { page } = activeEditor({
      mutationKey: () => 'publish-key',
      saveCollection: async input => {
        assert.deepEqual(Array.from(input.items, item => item.content_id), ['source-b']);
        return { ...page.data.current, revision: 8, items: input.items };
      },
      previewCollection: async (_id, revision) => {
        previews += 1;
        if (revision === 7) throw sourceUnavailable([stale]);
        assert.equal(revision, 8);
        return { preview_token: 'new-preview', collection: { items: [valid] } };
      },
      publishCollection: async (_id, revision, token) => {
        publications += 1;
        if (revision === 7) throw sourceUnavailable([stale]);
        assert.equal(token, 'new-preview');
        return { version: 1 };
      },
      listCollections: async () => ({ items: [] }),
    }, [stale, valid]);
    if (method === 'publishCurrent') {
      page.setData({ preview: { preview_token: 'old-preview' }, dirty: false });
      page._previewSignature = JSON.stringify(page.draftInput());
    }
    await page[method]();
    assert.equal(page.data.unavailableCount, 0);
    assert.equal(page.data.preview.preview_token, 'new-preview');
    assert.equal(page.publishKey, '');
    assert.equal(page.data.current.revision, 8);
    assert.equal(page.data.busy, false);
    assert.match(page.data.notice, /已自动移除 1 个失效作品/);
    assert.equal(previews, method === 'publishCurrent' ? 1 : 2);
    assert.equal(publications, method === 'publishCurrent' ? 1 : 0);
    await page.publishCurrent();
    assert.equal(publications, method === 'publishCurrent' ? 2 : 1);
    assert.equal(page.data.preview, null);
  });
}

test('collection unrelated request failures do not mark sources unavailable', async () => {
  const { page } = activeEditor({ saveCollection: async () => { throw Object.assign(new Error('合集已删除'), { statusCode: 404 }); } });
  await page.saveDraft();
  assert.equal(page.data.unavailableCount, 0);
  assert.equal(page.data.selectedItems[0].available, undefined);
  assert.equal(page.data.error, '合集已删除');
});

for (const transition of ['account', 'hide', 'editor']) {
  test(`collection source errors arriving after ${transition} cannot change the next editing state`, async () => {
    let rejectSave;
    const { page, storage } = activeEditor({ saveCollection: () => new Promise((_, reject) => { rejectSave = reject; }) });
    const pending = page.saveDraft();
    const next = [{ content_id: 'source-a', content_version: 1, title: '另一个草稿' }];
    if (transition === 'account') storage.token = 'another-session';
    if (transition === 'hide') page.onHide();
    if (transition === 'editor') page._editorGeneration = (page._editorGeneration || 0) + 1;
    page.setData({ selectedItems: next, title: '新的输入', busy: false, error: '', unavailableCount: 0 });
    rejectSave(sourceUnavailable(next));
    await pending;
    assert.equal(page.data.title, '新的输入');
    assert.equal(page.data.selectedItems[0].available, undefined);
    assert.equal(page.data.error, '');
    assert.equal(page.data.unavailableCount, 0);
  });
}

test('late candidate and home reads cannot unlock selection controls during a save', async () => {
  let finishCandidates, finishHome, finishSave;
  const { page } = activeEditor({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    listCollections: () => new Promise(resolve => { finishHome = resolve; }),
    listCandidates: () => new Promise(resolve => { finishCandidates = resolve; }),
    saveCollection: () => new Promise(resolve => { finishSave = resolve; }),
  });
  page.loaded = true;
  const home = page.loadHome(page.epoch);
  const candidates = page.loadCandidates(false);
  const saving = page.saveDraft();
  await tick(); // The home read verifies the current owner scope before requesting the list.
  finishCandidates({ items: [] });
  finishHome({ items: [] });
  await Promise.all([home, candidates]);
  assert.equal(page.data.busy, true);
  page.setData({ selectedItems: [{ content_id: 'source-a', content_version: 1, available: false }], unavailableCount: 1 });
  page.removeUnavailableItems();
  page.removeItem({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(page.data.selectedItems.length, 1, 'selection remains locked until the save settles');
  finishSave({ collection_id: 'collection-a', revision: 8, title: '精选案例', items: [{ content_id: 'source-a', content_version: 1 }] });
  await saving;
  assert.equal(page.data.busy, false);
});

test('collection titles and candidates are available while cover downloads are pending', async () => {
  const cover = { media_id: 'cover-1', url: '/cover-1' };
  const finish = [];
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    listCollections: async () => ({ items: [{ collection_id: 'col-1', owner_id: 'owner-a', title: '合集名称', cover }] }),
    listCandidates: async () => ({ items: [{ content_id: 'content-1', content_version: 3, title: '作品名称', cover }] }),
    mutationKey: name => name,
    mediaURL: url => url,
  }, 'designer-session', url => new Promise(resolve => finish.push(() => resolve('wxfile://ready' + url))));
  page.onShow();
  await tick();
  assert.equal(page.data.loading, false);
  assert.equal(page.data.collections[0].title, '合集名称');
  assert.equal(page.data.collections[0].cover_url, undefined);
  await page.startCreate();
  assert.equal(page.data.candidates[0].title, '作品名称');
  assert.equal(page.data.candidates[0].cover_url, '');
  finish.forEach(resolve => resolve());
  await tick();
  assert.equal(page.data.collections[0].cover_url, undefined);
  assert.equal(page.data.candidates[0].cover_url, 'wxfile://ready/cover-1');
});

test('published work collection entry adds its fixed version to the draft', async () => {
  const work = { content_id: 'work-1', version: 3, type: 'article', presentation: 'gallery', owner_id: 'owner-a', status: 'published', title: '图文笔记' };
  const collection = { collection_id: 'col-1', revision: 4, owner_id: 'owner-a', title: '客户案例', items: [] };
  let submitted;
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a' }] }),
    listCollections: async () => ({ items: [collection] }),
    getManagedContentVersion: async (id, version) => { assert.equal(id, 'work-1'); assert.equal(version, 3); return work; },
    getCollection: async () => collection,
    listCandidates: async () => ({ items: [] }),
    saveCollection: async input => { submitted = input; return { ...collection, revision: 5, items: input.items }; },
    mediaURL: url => url,
  });
  page.onLoad({ add_content_id: 'work-1', add_content_version: '3' });
  page.onShow();
  await tick();
  await page.openEditorByID('col-1');
  await page.saveDraft();
  assert.equal(submitted.expected_revision, 4);
  assert.equal(submitted.items[0].content_version, 3);
  assert.equal(submitted.items[0].content_id, 'work-1');
});

test('search pages stay within the current owner and batch selection preserves other choices', async () => {
  const queryCalls = [];
  const make = (id, version, available = true) => ({content_id: id, content_version: version, title: id, available});
  const staged = make('already-selected', 1);
  const { page } = activeEditor({
    listCandidates: async query => {
      queryCalls.push(query);
      if (query.cursor) return { items: [make('new-second-page', 3)] };
      return { items: [make('roof', 2), make('expired', 2, false)], next_cursor: 'page-2' };
    },
  });
  page.setData({ selectedItems: [staged], maxItems: 3 });
  page.setCandidateSearchInput({ detail: { value: '  屋顶  ' } });
  await page.submitCandidateSearch();
  await page.loadMoreCandidates();
  assert.deepEqual(queryCalls.map(q => [q.owner, q.q, q.cursor]), [['owner-a', '屋顶', ''], ['owner-a', '屋顶', 'page-2']]);
  page.selectLoadedCandidates();
  assert.deepEqual(Array.from(page.data.selectedItems, item => [item.content_id, item.content_version]), [['already-selected', 1], ['roof', 2], ['new-second-page', 3]]);
  page.deselectLoadedCandidates();
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.content_id), ['already-selected']);
  page.setData({ maxItems: 2 });
  page.selectLoadedCandidates();
  assert.match(page.data.error, /最多 2/);
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.content_id), ['already-selected']);
});

test('a late candidate search cannot replace the next query or its pagination cursor', async () => {
  let finish;
  let secondReady;
  const { page } = activeEditor({
    listCandidates: query => query.q === '旧' ? new Promise(resolve => { finish = resolve; }) : new Promise(resolve => { secondReady = resolve; }),
  });
  page.setCandidateSearchInput({ detail: { value: '旧' } });
  const first = page.submitCandidateSearch();
  page.setCandidateSearchInput({ detail: { value: '新' } });
  const next = page.submitCandidateSearch();
  secondReady({ items: [{ content_id: 'new-version', content_version: 2 }], next_cursor: 'new-cursor' });
  await next;
  finish({ items: [{ content_id: 'old-version', content_version: 1 }], next_cursor: 'old-cursor' });
  await first;
  assert.equal(page.data.candidates[0].content_id, 'new-version');
  assert.equal(page.data.candidateCursor, 'new-cursor');
});

test('a rejected stale drag refreshes revisions for the next gesture without replaying it', async () => {
  const row = { collection_id: 'source', owner_id: 'owner', revision: 1 };
  const revisions = [];
  const { page } = pageRuntime({
    reorderCollection: async (_id, revision) => {
      revisions.push(revision);
      if (revision === 1) throw Object.assign(new Error('合集已更新'), { statusCode: 409 });
    },
    listCollections: async () => ({ items: [{ ...row, revision: 2 }] }),
  });
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ collections: [row] });
  await page.reorderCollection(row, -1, 'target');
  assert.deepEqual(revisions, [1]);
  assert.equal(page.data.collections[0].revision, 2);
  await page.reorderCollection(page.data.collections[0], -1, 'target');
  assert.deepEqual(revisions, [1, 2]);
});

test('a collection drag tracks only its ghost and releases onto one new order', async () => {
  const rows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3, title: '源合集' },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4, title: '目标合集' },
  ];
  let reorder;
  const { page } = pageRuntime({
    reorderCollection: async (id, revision, direction, targetID) => {
      reorder = { id, revision, direction, targetID };
      return true;
    },
    listCollections: async () => ({ items: [rows[1], rows[0]] }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: rows });
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });

  assert.equal(page.data.dragID, 'source');
  assert.equal(page.data.dragTarget, 'target');
  assert.equal(page.data.dragMode, 'before');
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target'], 'other rows do not reorder while dragging');

  await page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });
  assert.deepEqual(reorder, { id: 'source', revision: 3, direction: -1, targetID: 'target' });
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.equal(page.data.notice, '合集顺序已调整');
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.busy, false);
});

test('cancelling a collection drag keeps the loaded order and sends no request', async () => {
  let requests = 0;
  const rows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4 },
  ];
  const { page } = pageRuntime({
    reorderCollection: async () => { requests += 1; return true; },
    listCollections: async () => ({ items: [] }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: rows });
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  page.cancelCollectionDrag();

  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target']);
  assert.equal(requests, 0);
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.notice, '');
});

test('releasing a dragged collection inside a folder moves it after the drag ends', async () => {
  const collection = {
    collection_id: 'source', owner_id: 'owner-a', revision: 3, parent_id: '',
    title: '源合集', items: [], collaborators: [],
  };
  let saved, reorderedParent;
  const { page } = pageRuntime({
    getCollection: async () => collection,
    saveCollection: async input => {
      saved = input;
      return { ...collection, revision: 4, parent_id: input.parent_id };
    },
    listCollections: async () => ({ items: [{ ...collection, revision: 4, parent_id: 'target' }] }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: [collection, { collection_id: 'target', owner_id: 'owner-a', revision: 2 }] });
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 130 }] });
  assert.equal(page.data.dragMode, 'inside');

  await page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 130 }] });
  reorderedParent = saved?.parent_id;
  assert.equal(reorderedParent, 'target');
  assert.equal(page.data.notice, '已移动为子合集');
  assert.equal(page.data.dragID, '');
});

test('a slow sort keeps drag visuals until the sort-order refresh lands', async () => {
  const initialRows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3, sort_order: 20 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4, sort_order: 10 },
  ];
  let finishReorder, finishRefresh, reorderCalls = 0, refreshCalls = 0;
  const { page } = pageRuntime({
    reorderCollection: () => new Promise(resolve => {
      reorderCalls += 1;
      finishReorder = resolve;
    }),
    listCollections: () => new Promise(resolve => {
      refreshCalls += 1;
      finishRefresh = resolve;
    }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: initialRows });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const release = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });

  await tick();
  assert.equal(reorderCalls, 1);
  assert.equal(page.data.dragID, 'source');
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['source', 'target']);

  finishReorder(true);
  await tick(); await tick();
  assert.equal(refreshCalls, 1);
  assert.equal(page.data.dragID, 'source');
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['source', 'target']);

  finishRefresh({ items: [{ ...initialRows[1], sort_order: 20 }, { ...initialRows[0], sort_order: 10 }] });
  await release;
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['target', 'source']);
  assert.equal(page.data.notice, '合集顺序已调整');
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.busy, false);
});

test('a failed release clears drag visuals and restores the loaded order', async () => {
  const rows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4 },
  ];
  let refreshCalls = 0;
  const { page } = pageRuntime({
    reorderCollection: async () => { throw new Error('合集排序失败'); },
    listCollections: async () => { refreshCalls += 1; return { items: rows }; },
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: rows });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  await page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });

  assert.equal(refreshCalls, 0);
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.error, '合集排序失败');
  assert.equal(page.data.notice, '');
  assert.equal(page.data.busy, false);
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['source', 'target']);
});

test('a drag write wait ignores cancellation and later row touches until one settle patch', async () => {
  const initialRows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3, sort_order: 20 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4, sort_order: 10 },
  ];
  let finishReorder, rejectReorder, finishRefresh;
  const { page } = pageRuntime({
    reorderCollection: () => new Promise(resolve => { finishReorder = resolve; }),
    listCollections: () => new Promise(resolve => { finishRefresh = resolve; }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: initialRows });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const release = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });

  await tick();
  assert.equal(page.data.dragWrite, true);
  assert.equal(page.data.busy, true);
  page.cancelCollectionDrag();
  page.moveCollectionDrag({ touches: [{ clientX: 40, clientY: 260 }] });
  page.endCollectionDrag({ changedTouches: [{ clientX: 40, clientY: 260 }] });
  assert.equal(page.data.dragID, 'source');
  assert.equal(page.data.dragTarget, 'target');
  assert.equal(page.data.dragMode, 'before');
  assert.equal(page.data.dragY, 105);
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['source', 'target']);

  const updates = [];
  const applySetData = page.setData.bind(page);
  page.setData = values => { updates.push(values); applySetData(values); };
  finishReorder(true);
  await tick(); await tick();
  finishRefresh({ items: [{ ...initialRows[1], sort_order: 20 }, { ...initialRows[0], sort_order: 10 }] });
  await release;

  const settlePatch = updates.find(values => values.directoryRows && values.dragID === '');
  assert.ok(settlePatch, 'release settles in one visible patch');
  assert.equal(settlePatch.busy, false);
  assert.equal(settlePatch.dragWrite, false);
  assert.deepEqual(Array.from(settlePatch.directoryRows, row => row.collection_id), ['target', 'source']);
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.equal(page.data.notice, '合集顺序已调整');
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.busy, false);
});

test('a conflict after one successful sort clears old copy and settles in one patch', async () => {
  const initialRows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3, sort_order: 20 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4, sort_order: 10 },
  ];
  let finishReorder, rejectReorder, finishRefresh;
  let reorderCalls = 0, refreshCalls = 0;
  const { page } = pageRuntime({
    reorderCollection: () => new Promise(resolve => {
      reorderCalls += 1;
      finishReorder = resolve;
      rejectReorder = reject => { resolve(Promise.reject(reject)); };
    }),
    listCollections: () => new Promise(resolve => {
      refreshCalls += 1;
      finishRefresh = resolve;
    }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: initialRows });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const firstRelease = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });
  finishReorder(true);
  await tick(); await tick();
  finishRefresh({ items: [initialRows[1], initialRows[0]] });
  await firstRelease;
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.equal(page.data.notice, '合集顺序已调整');

  const updates = [];
  const applySetData = page.setData.bind(page);
  page.setData = values => { updates.push(values); applySetData(values); };
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const conflictRelease = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });
  await tick();
  assert.equal(reorderCalls, 2);
  assert.equal(page.data.notice, '', 'a new sort clears the previous success copy');

  rejectReorder(Object.assign(new Error('合集已更新'), { statusCode: 409 }));
  await tick(); await tick();
  assert.equal(refreshCalls, 2);
  assert.equal(page.data.dragID, 'source');
  assert.equal(page.data.busy, true);

  finishRefresh({ items: [initialRows[0], initialRows[1]] });
  await conflictRelease;
  const settlePatch = updates.find(values => values.directoryRows && values.dragID === '');
  assert.ok(settlePatch, 'conflict settles list, tree, copy and drag in one patch');
  assert.equal(updates.filter(values => values.directoryRows && values.dragID === '').length, 1);
  assert.equal(settlePatch.busy, false);
  assert.equal(settlePatch.notice, '');
  assert.equal(settlePatch.error, '合集已更新');
  assert.deepEqual(Array.from(settlePatch.directoryRows, row => row.collection_id), ['source', 'target']);
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target']);
  assert.equal(page.data.notice, '');
  assert.equal(page.data.error, '合集已更新');
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.busy, false);
});

test('a parent changed before a drag move refreshes and clears in one patch', async () => {
  const child = {
    collection_id: 'source', owner_id: 'owner-a', revision: 3, parent_id: 'target',
    title: '子合集', items: [], collaborators: [],
  };
  const root = { collection_id: 'target', owner_id: 'owner-a', revision: 2, parent_id: '' };
  let finishRefresh;
  const { page } = pageRuntime({
    getCollection: async () => ({ ...child, parent_id: '' }),
    listCollections: () => new Promise(resolve => { finishRefresh = resolve; }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: [child, root], notice: '合集顺序已调整' });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.root = { top: 630, bottom: 670, left: 0, right: 375 };
  page.drag.tray = { top: 680 };
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 650 }] });
  const release = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 650 }] });
  await tick();
  assert.equal(page.data.notice, '');
  assert.equal(page.data.dragID, 'source');

  const updates = [];
  const applySetData = page.setData.bind(page);
  page.setData = values => { updates.push(values); applySetData(values); };
  finishRefresh({ items: [{ ...root, sort_order: 20 }, { ...child, revision: 4, parent_id: '', sort_order: 10 }] });
  await release;
  const settlePatch = updates.find(values => values.directoryRows && values.dragID === '');
  assert.ok(settlePatch, 'parent conflict settles list, tree, error and drag in one patch');
  assert.equal(updates.filter(values => values.directoryRows && values.dragID === '').length, 1);
  assert.equal(settlePatch.busy, false);
  assert.equal(settlePatch.notice, '');
  assert.equal(settlePatch.error, '合集位置已变更，请重新选择移动位置');
  assert.deepEqual(Array.from(settlePatch.directoryRows, row => row.collection_id), ['target', 'source']);
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.busy, false);
});

test('a child moved back to root submits an empty parent and settles after refresh', async () => {
  const child = {
    collection_id: 'source', owner_id: 'owner-a', revision: 3, parent_id: 'target',
    title: '子合集', items: [], collaborators: [],
  };
  const root = { collection_id: 'target', owner_id: 'owner-a', revision: 2, parent_id: '' };
  let saved, finishSave, finishRefresh;
  const { page } = pageRuntime({
    getCollection: async () => child,
    saveCollection: async input => {
      saved = input;
      return new Promise(resolve => { finishSave = () => resolve({ ...child, revision: 4, parent_id: '' }); });
    },
    listCollections: () => new Promise(resolve => { finishRefresh = resolve; }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: [child, root] });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.root = { top: 630, bottom: 670, left: 0, right: 375 };
  page.drag.tray = { top: 680 };
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 650 }] });
  assert.equal(page.data.dragMode, 'root');
  const release = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 650 }] });

  await tick();
  assert.equal(saved.parent_id, '');
  finishSave();
  await tick(); await tick();
  assert.equal(page.data.dragID, 'source');
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['target']);

  finishRefresh({ items: [{ ...root, sort_order: 20 }, { ...child, revision: 4, parent_id: '', sort_order: 10 }] });
  await release;
  assert.equal(page.data.notice, '已移动到根级');
  assert.equal(page.data.dragID, '');
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['target', 'source']);
});

test('a release response from another account clears the ghost without refreshing or success copy', async () => {
  const rows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4 },
  ];
  let finishReorder, refreshCalls = 0;
  const runtime = pageRuntime({
    reorderCollection: () => new Promise(resolve => { finishReorder = resolve; }),
    listCollections: async () => { refreshCalls += 1; return { items: rows }; },
  });
  const { page, storage } = runtime;
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  storage.token = 'designer-session';
  page.setData({ collections: rows });
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const release = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });

  await tick();
  storage.token = 'other-session';
  page.account = 'other-session';
  page.epoch = 2;
  finishReorder(true);
  await release;

  assert.equal(refreshCalls, 0);
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.notice, '');
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['source', 'target']);
});

test('a hidden account switch releases the old drag write and admits a new gesture', async () => {
  const oldRows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3, sort_order: 20 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4, sort_order: 10 },
  ];
  const newRows = [
    { collection_id: 'next-source', owner_id: 'owner-b', revision: 5, sort_order: 20 },
    { collection_id: 'next-target', owner_id: 'owner-b', revision: 6, sort_order: 10 },
  ];
  let finishReorderOne, finishReorderTwo, finishHome;
  let reorderCalls = 0, listCalls = 0;
  const runtime = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a', 'owner-b'], owner_choices: [] }),
    reorderCollection: () => new Promise(resolve => {
      reorderCalls += 1;
      if (reorderCalls === 1) finishReorderOne = resolve;
      else finishReorderTwo = resolve;
    }),
    listCollections: () => {
      listCalls += 1;
      return listCalls === 1
        ? new Promise(resolve => { finishHome = resolve; })
        : Promise.resolve({ items: [newRows[1], newRows[0]] });
    },
  });
  const { page, storage, redirects } = runtime;
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: oldRows });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });
  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const oldRelease = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });
  await tick();
  assert.equal(page.data.dragWrite, true);

  storage.token = 'other-session';
  page.onHide();
  page.onShow();
  await tick();
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.dragWrite, false);
  assert.equal(page.dragWrite, null);

  page.goContentWorkbench();
  page.goAssetLibrary();
  page.openTagManager();
  page.closeTagManager();
  assert.deepEqual(redirects, [
    '/pages/contentworkbench/contentworkbench',
    '/pages/nativereferences/nativereferences',
  ]);

  finishHome({ items: [newRows[1], newRows[0]] });
  await tick(); await tick();
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['next-target', 'next-source']);

  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'next-source' } } });
  page.drag.rects = [{ dataset: { id: 'next-target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const newRelease = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });
  await tick();
  assert.equal(reorderCalls, 2);
  assert.equal(page.data.dragWrite, true);

  finishReorderOne(true);
  await oldRelease;
  assert.equal(page.data.dragID, 'next-source');
  assert.equal(page.data.dragWrite, true);

  finishReorderTwo(true);
  await newRelease;
  assert.equal(page.data.dragID, '');
  assert.equal(page.data.dragWrite, false);
  assert.equal(page.data.notice, '合集顺序已调整');
});

test('dragging blocks unrelated collection controls while keeping their placeholders', async () => {
  const rows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4 },
  ];
  const { page, actionSheets } = pageRuntime({});
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: rows, expandedCollectionIDs: ['target'] });
  page.rebuildCollectionTree();
  const expandedBefore = Array.from(page.data.expandedCollectionIDs);
  const treeBefore = JSON.parse(JSON.stringify(page.data.directoryRows));
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });

  page.toggleCollection({ currentTarget: { dataset: { id: 'target' } } });
  page.openCollectionMore({ currentTarget: { dataset: { id: 'target' } } });
  page.setCollectionSearch({ detail: { value: '目标' } });
  page.clearCollectionSearch();
  page.switchCollectionTab({ currentTarget: { dataset: { tab: 'others' } } });
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'target' } } });
  page.changeCollectionSort({ detail: { value: 1 } });

  assert.deepEqual(Array.from(page.data.expandedCollectionIDs), expandedBefore);
  assert.equal(page.data.collectionSortIndex, 0);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), Array.from(treeBefore, row => row.collection_id));
  assert.equal(page.data.directoryRows[1].expanded, true);
  assert.equal(page.data.collectionSearch, '');
  assert.equal(page.data.collectionTab, 'mine');
  assert.equal(page.data.quickCreateOpen, false);
  assert.equal(actionSheets.length, 0);
});

test('drag and write wait isolate workspace and tag entries', async () => {
  const rows = [
    { collection_id: 'source', owner_id: 'owner-a', revision: 3, sort_order: 20 },
    { collection_id: 'target', owner_id: 'owner-a', revision: 4, sort_order: 10 },
  ];
  let finishReorder, finishRefresh;
  const { page, redirects } = pageRuntime({
    reorderCollection: () => new Promise(resolve => { finishReorder = resolve; }),
    listCollections: () => new Promise(resolve => { finishRefresh = resolve; }),
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  page.setData({ collections: rows });
  page.rebuildCollectionTree();
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });

  page.goContentWorkbench();
  page.goAssetLibrary();
  page.openTagManager();
  assert.deepEqual(redirects, []);
  assert.equal(page.data.tagManagerOpen, false);

  page.drag.rects = [{ dataset: { id: 'target' }, top: 100, bottom: 160, left: 0, right: 320 }];
  page.moveCollectionDrag({ touches: [{ clientX: 150, clientY: 105 }] });
  const release = page.endCollectionDrag({ changedTouches: [{ clientX: 150, clientY: 105 }] });
  await tick();

  page.goContentWorkbench();
  page.goAssetLibrary();
  page.openTagManager();
  page.openCollectionMore({ currentTarget: { dataset: { id: 'target' } } });
  assert.equal(page.data.dragWrite, true);
  assert.deepEqual(redirects, []);
  assert.equal(page.data.tagManagerOpen, false);
  assert.equal(page.data.dragID, 'source');

  finishReorder(true);
  await tick(); await tick();
  finishRefresh({ items: [rows[1], rows[0]] });
  await release;
  assert.equal(page.data.dragWrite, false);
});

test('drag visuals keep the original list geometry until the refresh lands', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  const styles = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxss'), 'utf8');
  assert.doesNotMatch(template, /bindlongpress="startCollectionDrag"[^>]+drag-icons/);
  assert.doesNotMatch(styles, /\.dragging\s+\.tree-row\s*\{[^}]*min-height/);
  assert.doesNotMatch(styles, /\.dragging\s+\.tree-row\s+\.meta[^{]*\{[^}]*display:\s*none/);
  assert.match(styles, /\.drag-source\s*\{[^}]*visibility:\s*hidden/);
  assert.match(styles, /\.drop-hint\s*\{[^}]*position:\s*absolute/);
  assert.match(styles, /\.drag-instruction\s*\{[^}]*position:\s*fixed/);
  assert.match(styles, /\.drag-instruction\s*\{[^}]*pointer-events:\s*none/);
  assert.doesNotMatch(styles, /\.collection-tree\s*\{[^}]*position:\s*relative/);
  // 生产线的目录行带封面：拖动与写入期间保持显示，避免写入完成时封面闪一下。
  assert.doesNotMatch(template, /cover_url && !dragID/);
  assert.match(template, /placeholder="搜索合集"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="switchCollectionTab"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="toggleCollection"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="goContentWorkbench"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="goAssetLibrary"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="openTagManager"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="cancelCollectionDrag"[^>]+disabled="\{\{!!dragWrite\}\}"/);
});

test('the shared collection retries a broken native image once with its thumbnail URL', async () => {
  const downloaded = [];
  const url = 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/' + 'b'.repeat(32) + '/cover';
  const { page } = readerRuntime({
    readPublishedCollection: async () => ({
      collection_id: 'collection-thumb', version: 1,
      items: [{ title: '作品', available: true, cover: { url } }],
    }),
    mediaURL: value => value,
  }, '', async value => value, async value => {
    downloaded.push(value);
    return 'wxfile://recovered-cover';
  });
  page.onLoad({ collection_id: 'collection-thumb', collection_version: '1' });
  await tick();
  assert.equal(page.directoryItems[0].cover_url, url);
  const fail = src => page.coverFailed({ currentTarget: { dataset: { index: 0, src } } });
  fail(url);
  fail(url);
  await tick();
  assert.deepEqual(downloaded, [url]);
  assert.equal(page.data.columns.flat()[0].cover_url, 'wxfile://recovered-cover');
  fail(url);
  assert.equal(page.directoryItems[0].cover_url, 'wxfile://recovered-cover');
  fail('wxfile://recovered-cover');
  await tick();
  assert.equal(page.directoryItems[0].cover_url, '');
  assert.deepEqual(downloaded, [url]);
});

test('a broken thumbnail in collection management follows its note after a reorder', async () => {
  const url = 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/' + 'c'.repeat(32) + '/cover';
  let finishRecovery;
  const { page } = pageRuntime({}, 'designer-session', async value => value, value => {
    assert.equal(value, url);
    return new Promise(resolve => { finishRecovery = resolve; });
  });
  page.visible = true;
  page.epoch = 1;
  page.account = 'designer-session';
  const item = { source_key: 'a:1', cover_url: url, available: true };
  const other = { source_key: 'b:1', cover_url: '/other' };
  page.setData({ managementItems: [item, other] });
  const recovery = page.collectionCoverFailed({ currentTarget: { dataset: { field: 'managementItems', key: 'a:1', src: url } } });
  page.setData({ managementItems: [other, item] });
  finishRecovery('wxfile://safe-thumb');
  await recovery;
  assert.equal(page.data.managementItems[0].cover_url, '/other');
  assert.equal(page.data.managementItems[1].cover_url, 'wxfile://safe-thumb');
});


test('dropping a draft on a visible child moves only that source, and cancelled or stale gestures never move it', async () => {
  const work = { content_id: 'draft-001', content_version: 0, available: true, title: '未发布作品' };
  const folder = { collection_id: 'modern', revision: 4, owner_id: 'owner-a', items: [work] };
  const child = { collection_id: 'italian', parent_id: 'modern', owner_id: 'owner-a', revision: 3 };
  const { page, wx } = activeEditor({}, [work]);
  page.setData({ current: folder, collections: [folder, child], workTargets: [child] });
  const box = { dataset: { id: 'italian' }, top: 20, bottom: 70, left: 10, right: 160 };
  wx.createSelectorQuery = () => ({ in() { return this; }, selectAll() { return this; },
    boundingClientRect(callback) { this.rectangles = callback; return this; }, exec() { this.rectangles([box]); } });
  const moved = [];
  page.fileWork = (...args) => moved.push(args);
  const longPress = { currentTarget: { dataset: { key: 'draft-001:0' } } };
  const finger = { clientX: 100, clientY: 40 };
  page.startWorkDrag(longPress);
  assert.equal(page.data.workDragKey, 'draft-001:0');
  page.moveWorkDrag({ touches: [finger] });
  assert.equal(page.data.workTargetID, 'italian');
  page.endWorkDrag({ changedTouches: [finger] });
  assert.deepEqual(moved.map(([item, id, source]) => [item.content_version, id, source.collection_id]), [[0, 'italian', 'modern']]);
  page.startWorkDrag(longPress);
  page.endWorkDrag({ changedTouches: [finger] });
  assert.equal(moved.length, 1, 'long press with no movement cannot change an item');
  page.startWorkDrag(longPress);
  page.cancelWorkDrag();
  page.endWorkDrag({ changedTouches: [finger] });
  page.startWorkDrag(longPress);
  page.onHide();
  page.endWorkDrag({ changedTouches: [finger] });
  assert.equal(moved.length, 1);
});

test('a lost restore reply is retried with the original key and an account switch discards its result', async () => {
  let finish;
  const source = { collection_id: 'withdrawn', owner_id: 'owner-a', revision: 4, status: 'revoked' };
  const calls = [];
  const { page, storage } = activeEditor({ mutationKey: () => 'attempt-' + calls.length,
    restoreCollection: async (...args) => { calls.push(args); if (calls.length === 1) throw new Error('网络中断'); return new Promise(resolve => { finish = resolve; }); } });
  page.setData({ editing: false, collections: [source], managing: true, managementCollection: source });
  const event = { currentTarget: { dataset: { id: source.collection_id } } };
  await page.restoreCollection(event);
  assert.match(page.data.error, /网络中断/);
  const retry = page.restoreCollection(event);
  assert.equal(calls[0][2], calls[1][2]);
  storage.token = 'new-account';
  finish({ ...source, status: 'draft', revision: 5 });
  await retry;
  assert.equal(page.data.editing, false);
});

test('withdrawn folders can be located by status even when nested below active parents', () => {
  const { page } = activeEditor();
  const folder = { title: '一级', collection_id: 'root', owner_id: 'a', status: 'published' };
  page.setData({ collections: [folder,
    { ...folder, title: '二级', collection_id: 'child', parent_id: 'root' },
    { ...folder, title: '装修01', status: 'revoked', collection_id: 'grand', parent_id: 'child' },
    { ...folder, title: '其他', collection_id: 'unrelated' } ] });
  page.rebuildCollectionTree();
  page.toggleWithdrawnFolders();
  assert.equal(page.data.revokedCount, 1);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['root', 'child', 'grand']);
});


test('missing legacy frames use one shared slot, retry a busy server, and stop when the page closes', async () => {
  const items = Array.from({ length: 12 }, (_, i) => ({ content_id: 'old-video-' + i, content_version: 1, available: true, type: 'video' }));
  const calls = [], pending = [];
  let active = 0, peak = 0, aborts = 0;
  const { page, wx } = activeEditor({ downloadItemPreview: async (item, task) => {
    calls.push(item.content_id);
    if (calls.length === 1) throw Object.assign(new Error('busy'), { statusCode: 429, retryAfterMs: 1 });
    active++; peak = Math.max(peak, active);
    return new Promise(resolve => {
      const done = url => { active--; resolve(url); };
      task({ abort() { aborts++; done(''); } });
      pending.push(done);
    });
  } }, []);
  wx.createIntersectionObserver = () => ({ relativeToViewport() { return this; }, observe() {}, disconnect() {} });
  page.setData({ selectedItems: page.deferredItems(items, true) });
  page.hydrateSelection();
  await new Promise(resolve => setTimeout(resolve, 20));
  assert.deepEqual(calls, ['old-video-0', 'old-video-0']);
  pending[0]('wxfile://first-frame');
  await tick();
  assert.equal(page.data.selectedItems[0].cover_url, 'wxfile://first-frame');
  assert.equal(calls.length, 3);
  page.onHide();
  await tick(); await tick();
  assert.equal(peak, 1);
  assert.equal(aborts, 1);
  assert.equal(calls.length, 3);
});

test('the editor locks draft inputs until the exact membership move and its fresh read both finish', async () => {
  const work = { content_id: 'file-work', content_version: 2, available: true };
  const source = { collection_id: 'source-a', title: '已保存的合集', description: '已保存的介绍', owner_id: 'owner-a', revision: 3, items: [work] };
  const target = { collection_id: 'target-c', parent_id: source.collection_id, title: '法式', owner_id: 'owner-a', revision: 4, items: [] };
  const after = { ...source, revision: 4, items: [] };
  let moved, reread;
  const { page } = activeEditor({ moveCollectionItem: () => new Promise(resolve => { moved = resolve; }),
    listCollections: async () => ({ items: [after, target] }),
    getCollection: () => new Promise(resolve => { reread = resolve; }), listCandidates: async () => ({ items: [] }) }, [work]);
  page.setData({ current: source, title: source.title, description: source.description, dirty: false, workTargets: [target], collections: [source, target] });
  const moving = page.fileWork(work, target.collection_id, source, target);
  const change = () => {
    page.setTitle({ detail: { value: '传输中输入' } });
    page.setDescription({ detail: { value: '传输中简介' } });
    page.removeItem({ currentTarget: { dataset: { index: 0 } } });
    assert.equal(page.data.title, source.title);
    assert.equal(page.data.description, source.description);
    assert.equal(page.data.selectedItems.length, 1);
    assert.equal(page.data.dirty, false);
  };
  change();
  moved({ collections: [after, target] });
  await tick();
  change();
  reread(after);
  await moving;
  assert.equal(page.data.selectedItems.length, 0);
  page.setTitle({ detail: { value: '已可编辑' } });
  assert.equal(page.data.title, '已可编辑');
});

test('returning from a note resumes missing cover downloads in the same filtered collection detail', async () => {
  const work = { content_id: 'missed', content_version: 1, title: '图片', available: true };
  const source = { collection_id: 'source-z', title: '目录', owner_id: 'owner-a', items: [work] };
  let probes = 0;
  const { page } = pageRuntime({ workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }), listCollections: async () => ({ items: [source] }),
    getCollection: async () => source, downloadItemPreview: async () => ++probes === 1 ? '' : 'wxfile://resumed' });
  await page.onShow();
  await page.openManagement({ currentTarget: { dataset: { id: source.collection_id } } });
  await tick();
  page.onHide();
  await page.onShow();
  await tick();
  assert.equal(page.data.managing, true);
  assert.equal(page.data.managementItems[0].cover_url, 'wxfile://resumed');
});

test('a work with an initially valid native cover can manually retry after both automatic renditions fail', async () => {
  const url = 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/' + 'a'.repeat(32) + '/cover';
  const item = { content_id: 'image-broke', content_version: 2, available: true, cover: { url } };
  let frames = 0;
  const { page } = activeEditor({ downloadItemPreview: async () => ++frames === 1 ? '' : 'wxfile://retried-frame' }, [item]);
  page.setData({ selectedItems: page.deferredItems([item], true) });
  page.hydrateSelection();
  assert.equal(page.data.selectedItems[0].cover_url, url);
  await page.collectionCoverFailed({ currentTarget: { dataset: { field: 'selectedItems', key: 'image-broke:2', src: url } } });
  assert.equal(page.data.selectedItems[0].preview_failed, true);
  await page.retryWorkPreview({ currentTarget: { dataset: { field: 'selectedItems', key: 'image-broke:2' } } });
  assert.equal(page.data.selectedItems[0].cover_url, 'wxfile://retried-frame');
  assert.equal(page.data.selectedItems[0].preview_failed, false);
});

test('foregrounding the open detail refreshes its notes and counts, and a late reply cannot replace a newer folder', async () => {
  const root = { collection_id: 'root-a', title: '母合集', owner_id: 'owner-a', revision: 1, parent_id: '', items: [] };
  const child = { collection_id: 'child-a', title: '子合集', owner_id: 'owner-a', revision: 1, parent_id: 'root-a', items: [] };
  const replies = [];
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listAllCollections: async () => ({ items: [root, child] }),
    getCollection: id => new Promise(resolve => replies.push({ id, resolve })),
    mediaURL: () => '',
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [root, child], managing: true, managementCollection: root, managementPublishTarget: { id: 'root-a', title: '母合集' } });
  const refresh = page.loadHome(1);
  await tick();
  assert.deepEqual(replies.map(reply => reply.id), ['root-a'], '前台恢复静默重读当前详情');
  const opening = page.openManagement({ currentTarget: { dataset: { id: 'child-a' } } });
  await tick();
  assert.equal(replies.length, 2);
  replies[1].resolve({ ...child, items: [{ content_id: 'note-one', content_version: 1, title: '子合集笔记' }], total_count: 0 });
  await opening;
  replies[0].resolve({ ...root, items: [] });
  await refresh;
  await tick();
  assert.equal(page.data.managementCollection.collection_id, 'child-a');
  assert.equal(page.data.managementCollection.total_count, 1, '零的旧计数由当前作品修复');
  assert.deepEqual(Array.from(page.data.managementItems, item => item.content_id), ['note-one']);
});

test('the collection list keeps the first folder close to one compact bar with folded search and filters', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  const bar = template.indexOf('class="collection-bar"');
  const tabs = template.indexOf('class="collection-switch"');
  const tree = template.indexOf('class="collection-tree"');
  assert.ok(bar > 0 && bar < tabs && tabs < tree, '合并顺序：一行工具条 → 页签 → 目录');
  assert.doesNotMatch(template, /collection-heading|class="toolbar"|collection-tabs/, '删除重复标题与旧工具行');
  const head = template.slice(bar, tree);
  assert.match(head, /wx:if="\{\{collectionSearchOpen && !pendingItem\}\}"/);
  assert.match(head, /wx:if="\{\{collectionFiltersOpen && !pendingItem\}\}"/);
  assert.doesNotMatch(head.slice(0, head.indexOf('collectionSearchOpen')), /class="empty"|class="state"/);
  for (const text of ['>我的<', '>同事合集<', '>搜索<', '>筛选<', '>＋ 新建<']) assert.ok(template.includes(text), text);
  for (const aria of ['aria-label="我的合集"', 'aria-label="同事合集"', 'aria-label="搜索合集"', 'aria-label="筛选与排序"', 'aria-label="新建合集"']) assert.ok(template.includes(aria), aria);
});

for (const statusCode of [401, 403]) {
  for (const action of ['open', 'preview']) {
    test(`collection ${action} cover ${statusCode} returns to authorization instead of optional-cover fallback`, async () => {
      const item = { content_id: 'source-a', content_version: 1, title: '私有作品', cover: { media_id: 'cover-a', url: 'https://api.example/private-cover' } };
      const collection = { collection_id: 'collection-a', revision: 1, owner_id: 'owner-a', title: '私有合集', items: [item] };
      const { page } = pageRuntime({
        getCollection: async () => collection,
        listCandidates: async () => ({ items: [] }),
        previewCollection: async () => ({ preview_token: 'private-preview', collection }),
        mediaURL: value => value,
      }, 'designer-session', async () => { throw Object.assign(new Error('授权已失效'), { statusCode }); });
      Object.assign(page, { visible: true, epoch: 1, account: 'designer-session' });
      if (action === 'open') await page.openEditorByID('collection-a');
      else {
        page.setData({ editing: true, current: collection, title: collection.title, selectedItems: [item], dirty: false });
        await page.previewCurrent();
      }
      await tick(); // Large selections hydrate covers after the editor/preview is rendered.
      assert.equal(page.data.loginRequired, statusCode === 401);
      assert.equal(page.data.denied, statusCode === 403);
      assert.equal(page.data.preview, null);
      assert.equal(page.data.current, null);
      assert.equal(page.data.selectedItems.length, 0);
      assert.equal(page.data.busy, false);
      assert.equal(page.authorizationRecheck, true);
    });
  }
}


for (const target of ['selection', 'preview']) {
  test(`collection ${target} cover revocation stops its bounded queue and ignores late images`, async () => {
    const pending = [];
    const items = Array.from({ length: 12 }, (_, index) => ({ content_id: 'source-' + index, content_version: 1, available: true, cover: { media_id: 'cover-' + index, url: '/cover-' + index } }));
    const collection = { collection_id: 'collection-queue', revision: 1, owner_id: 'owner-a', title: '私有合集', items };
    const { page } = pageRuntime({
      getCollection: async () => collection,
      listCandidates: async () => ({ items: [] }),
      previewCollection: async () => ({ preview_token: 'private-preview', collection }),
      mediaURL: url => url,
    }, 'designer-session', url => new Promise((resolve, reject) => pending.push({ url, resolve, reject })));
    Object.assign(page, { visible: true, epoch: 1, account: 'designer-session' });
    if (target === 'selection') {
      await page.openEditorByID(collection.collection_id);
      page.setTitle({ detail: { value: '未保存名称' } });
    } else {
      page.setData({ editing: true, current: collection, title: collection.title, selectedItems: items.map(({ content_id, content_version }) => ({ content_id, content_version })), dirty: false });
      await page.previewCurrent();
    }
    assert.equal(pending.length, 4);
    pending[0].reject(Object.assign(new Error('授权已失效'), { statusCode: 403 }));
    await tick();
    assert.equal(page.data.denied, true);
    assert.equal(page.authorizationRecheck, true);
    assert.equal(page.data.preview, null);
    for (const request of pending.slice(1)) request.resolve('wxfile://late-private-cover');
    await tick();
    assert.equal(pending.length, 4, 'revocation prevents starting the remaining private downloads');
    assert.equal(page.data.selectedItems.some(item => item.cover_url), false, 'late siblings cannot restore a revoked image');
    if (target === 'selection') {
      assert.equal(page.data.title, '未保存名称');
      assert.equal(page.data.dirty, true);
    } else {
      assert.equal(page.data.current, null);
      assert.equal(page.data.selectedItems.length, 0);
    }
  });
}

test('collection delayed cover denial from another account cannot gate the new account', async () => {
  const pending = [];
  const { page, storage } = pageRuntime({
    getCollection: async () => ({ collection_id: 'collection-old', owner_id: 'owner-old', title: '旧合集', items: [{ content_id: 'source-old', content_version: 1, cover: { media_id: 'cover-old', url: '/old-cover' } }] }),
    workbenchContext: async () => ({ owners: ['owner-new'], owner_choices: [{ owner_id: 'owner-new' }] }),
    listCollections: async () => ({ items: [{ collection_id: 'collection-new', title: '新账号合集', items: [] }] }),
    listCandidates: async () => ({ items: [] }),
    mediaURL: url => url,
  }, 'designer-session', url => new Promise((resolve, reject) => pending.push({ url, resolve, reject })));
  Object.assign(page, { visible: true, epoch: 1, account: 'designer-session' });
  await page.openEditorByID('collection-old');
  assert.equal(pending.length, 1);
  storage.token = 'new-account';
  page.onShow(); await tick();
  pending[0].reject(Object.assign(new Error('旧账号授权失效'), { statusCode: 401 }));
  await tick();
  assert.equal(page.data.loginRequired, false);
  assert.equal(page.data.denied, false);
  assert.equal(page.data.current, null);
  assert.equal(page.data.selectedItems.length, 0);
  assert.equal(page.data.collections[0].collection_id, 'collection-new');
});


for (const saved of [false, true]) {
  test(`collection foreground scope loss keeps a ${saved ? 'saved' : 'new'} draft in its original owner and gates before a failed list read`, async () => {
    let owners = ['owner-old', 'owner-new'], listCalls = 0, saves = 0;
    const oldCollection = { collection_id: 'collection-old', owner_id: 'owner-old', revision: 1, title: '原稿', items: [{ content_id: 'source-old', content_version: 1 }] };
    const { page } = pageRuntime({
      workbenchContext: async () => ({ owners, owner_choices: owners.map(owner_id => ({ owner_id })) }),
      listCollections: async () => {
        listCalls += 1;
        if (listCalls > 1) throw new Error('目录暂时无法加载');
        return { items: [] };
      },
      mutationKey: () => 'draft-intent',
      getCollection: async () => oldCollection,
      listCandidates: async () => ({ items: [] }),
      saveCollection: async () => { saves += 1; return oldCollection; },
      mediaURL: url => url,
    });
    page.onShow(); await tick();
    if (saved) await page.openEditorByID(oldCollection.collection_id);
    else await page.startCreate();
    page.setTitle({ detail: { value: '尚未保存的新名称' } });
    page.setData({ selectedItems: oldCollection.items });
    assert.equal(page.draftInput().owner_id, 'owner-old');
    owners = ['owner-new'];
    page.onHide(); page.onShow(); await tick();
    assert.equal(page.data.denied, true);
    assert.equal(page.authorizationRecheck, true);
    assert.equal(page.data.title, '尚未保存的新名称');
    assert.equal(page.data.dirty, true);
    assert.equal(page.draftInput().owner_id, 'owner-old', 'scope loss cannot move unsaved content to another owner');
    assert.equal(page.data.collections.length + page.data.candidates.length, 0);
    assert.equal(listCalls, 1, 'original draft ownership is verified before a catalog request can fail');
    await page.saveDraft();
    assert.equal(saves, 0);
  });
}

test('collection foreground scope loss discards old owner cards even when the replacement catalog fails', async () => {
  let owners = ['owner-old', 'owner-new'], calls = 0;
  const { page } = pageRuntime({
    workbenchContext: async () => ({ owners, owner_choices: owners.map(owner_id => ({ owner_id })) }),
    listCollections: async () => {
      calls += 1;
      if (calls > 1) throw new Error('目录暂时无法加载');
      // 这条线的合集列表一次读完整目录；第一轮要能读完，第二轮才模拟目录加载失败。
      return { items: [{ collection_id: 'collection-old', owner_id: 'owner-old', items: [] }], next_cursor: '' };
    },
    mediaURL: url => url,
  });
  page.onShow(); await tick();
  assert.equal(page.data.collections.length, 1);
  owners = ['owner-new'];
  page.onHide(); page.onShow(); await tick();
  assert.equal(page.data.denied, false);
  assert.equal(page.data.collections.length, 0);
  assert.equal(page.data.nextCursor, '');
  assert.equal(page.data.ownerChoices[page.data.ownerIndex].owner_id, 'owner-new');
  assert.match(page.data.error, /目录暂时无法加载/);
});

for (const statusCode of [401, 403]) {
  test('a rejected tag manager at ' + statusCode + ' hands the denial back to the collections gate', () => {
    const { page } = pageRuntime({});
    page.setData({ authorization: { allowed: true }, authorizationLoading: false, tagManagerOpen: true,
      collections: [{ collection_id: 'root-1', title: '案例', owner_id: 'owner-a', items: [] }] });
    assert.equal(page.organizationRejected({ detail: { statusCode, message: '机构授权已到期' } }), undefined);
    assert.equal(page.data.tagManagerOpen, false, '面板收起');
    // 本页门控按 denied/loginRequired 走（与页面上其它请求点一致），authorization 不清空。
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page.data.collections.length, 0, '已缓存合集清掉');
  });
}


test('swipe hint appears with the directory until dismissed once, and stays retired afterwards', async () => {
  const row = { collection_id: 'root-a', title: '主合集', parent_id: '', owner_id: 'owner-a', revision: 1, status: 'draft' };
  const api = {
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: async () => ({ items: [row] }),
  };
  const { page, storage } = pageRuntime(api);
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.gestureHint, true, '首次进入有合集的列表时提示右滑手势');

  page.dismissGestureHint();
  assert.equal(page.data.gestureHint, false);
  assert.equal(storage.collection_gesture_hint, 'dismissed');

  await page.loadHome(page.epoch);
  assert.equal(page.data.gestureHint, false, '已手动关闭后不再出现');

  delete storage.collection_gesture_hint;
  await page.loadHome(page.epoch);
  assert.equal(page.data.gestureHint, true, '清掉标记后（新设备/新会话）恢复提示');
});

test('a successful right swipe opens the row menu and retires the hint for good', () => {
  const row = { collection_id: 'root-a', title: '主合集', parent_id: '', owner_id: 'owner-a', revision: 1, status: 'draft' };
  const { page, storage, actionSheets } = pageRuntime({
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: async () => ({ items: [row] }),
  });
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ gestureHint: true, collections: [row] });

  page.startCollectionSwipe({ touches: [{ identifier: 1, clientX: 10, clientY: 100 }], currentTarget: { dataset: { id: 'root-a' } } });
  page.endCollectionSwipe({ changedTouches: [{ identifier: 1, clientX: 90, clientY: 102 }], currentTarget: { dataset: { id: 'root-a' } } });
  assert.equal(actionSheets.length, 1, '右滑打开行管理菜单');
  assert.equal(page.data.gestureHint, false, '用过一次手势提示即退役');
  assert.equal(storage.collection_gesture_hint, 'dismissed');

  page.startCollectionSwipe({ touches: [{ identifier: 2, clientX: 90, clientY: 100 }], currentTarget: { dataset: { id: 'root-a' } } });
  page.endCollectionSwipe({ changedTouches: [{ identifier: 2, clientX: 10, clientY: 102 }], currentTarget: { dataset: { id: 'root-a' } } });
  assert.equal(actionSheets.length, 1, '左滑不打开菜单');
});

test('collection list image failures preserve every other valid cover including one sharing the same source', () => {
  const { page } = pageRuntime({});
  Object.assign(page, { visible: true, epoch: 1, account: 'designer-session' });
  for (const [list, field, src] of [
    ['mine', 'directoryRows', 'wxfile://signed-cover'],
    ['others', 'discoverItems', 'https://api.jiadilingguang.com/shared-cover'],
  ]) {
    const rows = [
      { collection_id: 'peer', cover_url: src },
      { collection_id: 'broken', cover_url: src },
      { collection_id: 'different', cover_url: src + '-other' },
    ];
    page.setData({ collectionTab: list, [field]: rows });
    const fail = value => page.onCollectionListCoverError({ currentTarget: { dataset: { list, id: 'broken', src: value } } });
    fail(src + '-stale');
    assert.equal(page.data[field][1].cover_url, src);
    fail(src);
    assert.deepEqual(page.data[field], [
      { collection_id: 'peer', cover_url: src },
      { collection_id: 'broken', cover_url: '', cover_failed: true },
      { collection_id: 'different', cover_url: src + '-other' },
    ]);
  }
});

test('same public version keeps the visible waterfall during return and clears it on withdrawal', async () => {
  const pending = [];
  const { page } = readerRuntime({ readPublishedCollection: () => new Promise((resolve, reject) => pending.push({resolve, reject})) });
  const source = { collection_id: 'public-collection', version: 1,
    items: Array.from({ length: 30 }, (_, i) => ({ title: String(i), available: true, type: 'image' })) };
  page.onLoad({collection_id: source.collection_id, collection_version: '1'});
  page.onShow();
  pending.shift().resolve(source);
  await tick();
  page.loadMoreItems();
  const columns = page.data.columns;
  page.onHide(); page.onShow();
  assert.equal(page.data.columns.flat().length, 30);
  assert.equal(page.data.loading, false);
  pending.shift().resolve(JSON.parse(JSON.stringify(source)));
  await tick();
  assert.equal(page.data.columns, columns);
  page.onHide(); page.onShow();
  pending.shift().reject(Object.assign(new Error('withdrawn'), {statusCode:410}));
  await tick();
  assert.equal(page.data.collection, null);
  assert.equal(page.data.columns.flat().length, 0);
});

test('a slow child never blanks the folder or wins over a later choice', async () => {
  let finish;
  const { page } = pageRuntime({getCollection: () => new Promise(resolve => {finish = resolve;})});
  const parent = {collection_id:'parent',title:'父',items:[{content_id:'root',available:true,title:'上级'}]};
  const child = {collection_id:'child',title:'子',parent_id:'parent',items:[{content_id:'other',available:true,title:'子级'}]};
  Object.assign(page, {visible:true, epoch:1, account:'designer-session'});
  page.setData({managing:true, managementCollection:parent, collections:[parent,child], managementScopes:[{id:'all'},{id:'child'}],
    managementFilter:'all', managementItems:parent.items});
  const change = id => page.selectManagementFilter({currentTarget:{dataset:{id}}});
  const pending = change('child');
  assert.equal(page.data.managementItems[0]?.content_id, 'root');
  assert.equal(page.data.managementFilter,'all');
  await change('all');
  finish(child); await pending;
  assert.equal(page.data.managementItems[0].content_id, 'root');
  assert.equal(page.data.managementFilter,'all');
  assert.equal(page.data.busy,false);
});

test('a 500-item public collection transfers only visible cards and resolves only their cover URLs', async () => {
  const patches = [], urls = [];
  const source = { collection_id: 'collection-fast', version: 1, items: Array.from({length:500}, (_, i) => ({
    available: true, presentation: i % 2 ? 'video' : 'gallery', title: '作品-' + i, cover: {url: 'https://static.jiadilingguang.com/' + i + '.jpg'}
  })) };
  const { page } = readerRuntime({ readPublishedCollection: async () => source, mediaURL: url => { urls.push(url); return url; } });
  const send = page.setData.bind(page);
  page.setData = (patch, done) => { patches.push(JSON.parse(JSON.stringify(patch))); send(patch, done); };
  page.onLoad({collection_id:source.collection_id,collection_version:'1'}); page.onShow();
  await tick();
  assert.equal(page.data.matchingCount, 500);
  assert.equal(urls.length, 24);
  assert.equal(page.data.columns.flat().length, 24);
  assert.equal(page.data.columns.flat().filter(card => card.eagerCover).length, 4);
  assert.ok(patches.every(p => !p.items?.length), 'the private index stays out of the native bridge');
  assert.doesNotMatch(JSON.stringify(patches), /作品-499/);
  page.loadMoreItems();
  assert.equal(page.data.columns.flat().length, 48);
  assert.equal(urls.length, 48);
  page.setTypeFilter({currentTarget:{dataset:{type:'video'}}});
  assert.equal(page.data.matchingCount, 250);
  assert.ok(page.data.columns.flat().every(c => c.index % 2 === 1 && c.cover_url.endsWith('/' + c.index + '.jpg')));
  page.onHide(); page.onShow(); await tick();
  assert.equal(urls.length, 48, 'unchanged return does not restart cover preparation');
});

test('reader revalidates before matching a directory and never sends a previous account tag', async () => {
  const pending = [], tag = 'a'.repeat(64);
  let session = 'first';
  const account = { toString: () => session };
  const { page } = readerRuntime({readPublishedCollection: (id, version, options) => new Promise((resolve, reject) => pending.push({options,resolve,reject}))}, account);
  const source = {collection_id:'collection-recheck', version:1, reader_tag:tag, items:[{available:true,title:'仅一篇'}]};
  page.onLoad({collection_id:source.collection_id,collection_version:1}); page.onShow();
  assert.equal(pending[0].options.reader, true);
  assert.ok(!pending[0].options.tag);
  pending.shift().resolve(source); await tick();
  const columns = page.data.columns;
  assert.ok(!page.data.collection.reader_tag);
  page.onHide(); page.onShow();
  assert.equal(pending[0].options.tag, tag);
  pending.shift().resolve({collection_id:source.collection_id,version:1,reader_unchanged:true,reader_tag:tag}); await tick();
  assert.equal(page.data.columns, columns);
  page.onHide(); session = 'second'; page.onShow();
  assert.ok(!pending[0].options.tag);
  assert.equal(page.data.collection, null);
  pending.shift().resolve({collection_id:source.collection_id,version:1,reader_unchanged:true,reader_tag:tag}); await tick();
  assert.equal(page.data.collection, null);
  assert.equal(page.data.contentReady, false);
});

test('reader sends each card once while scrolling, then replaces columns when filtering and sorting', async () => {
  const source = {collection_id:'collection-browse',version:1,items:Array.from({length:500},(_,i)=>({
    title:'作品'+i,available:i!==8,presentation:i%2?'video':'gallery',published_at:new Date(1700000000000+i*1000).toISOString()
  }))};
  const { page } = readerRuntime({readPublishedCollection:async()=>source});
  page.onLoad({collection_id:source.collection_id,collection_version:1}); page.onShow(); await tick();
  const send = page.setData.bind(page), patches = [];
  page.setData = (patch, cb) => {patches.push(patch); send(patch, cb)};
  while (page.data.hasMore) page.loadMoreItems();
  assert.equal(page.data.columns.flat().length,499);
  assert.equal(new Set(page.data.columns.flat().map(c => c.index)).size,499);
  assert.equal(patches.filter(p => p.columns).length,0);
  assert.equal(patches.flatMap(Object.keys).filter(k => k.startsWith('columns[')).length,475);
  page.setTypeFilter({currentTarget:{dataset:{type:'video'}}});
  page.setSort({detail:{value:'1'}});
  assert.equal(page.data.matchingCount,250);
  assert.equal(page.data.columns[0][0].index,499);
  page.loadMoreItems();
  assert.equal(page.data.columns.flat().length,48);
  assert.ok(page.data.columns.flat().every(c => c.index%2===1));
});
