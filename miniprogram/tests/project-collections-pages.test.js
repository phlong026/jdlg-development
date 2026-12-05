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
    Page: value => { definition = value; }, require: name => name.includes('protected-media') ? { resolveProtectedMediaURL, downloadNativeThumbnail, nativeListThumbnail: require('../miniprogram/utils/protected-media').nativeListThumbnail } : name.includes('collection-touch-drag') ? require('../miniprogram/utils/collection-touch-drag') : api, wx,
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

test('collection workbench renders protected covers from authenticated temporary files', async () => {
  const api = {
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [] }),
    listCollections: async () => ({ items: [{ collection_id: 'collection-0001', version: 1, cover: { url: '/cover-workbench' } }] }),
    mediaURL: value => 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media' + value,
  };
  const { page } = pageRuntime(api);
  page.onShow();
  await tick(); await tick();
  assert.equal(page.data.collections[0].cover_url, 'wxfile://tmp/cover-workbench');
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
  const tracking = {splitPath:require('../miniprogram/utils/tracking/index').splitPath,resolvePageOptions(){}, collectionToken:()=>token, preheatTimelineShare(){},emit:(...args)=>events.push(args)};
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
  return { page, navigations, events, toasts };
}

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
  assert.equal(page.data.items[0].available, false);
  assert.equal(page.data.items[0].title, '');
  assert.equal(page.data.items[1].title, '案例乙');
  assert.equal(page.data.items[1].available, true);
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
  assert.equal(page.data.items[0].title, '当前作品');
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
  assert.equal(page.data.items[0].cover_url,'wxfile://tmp/cover-item');
  assert.equal(events[0][1],'content_click');
  assert.equal(page.onShareAppMessage().path, '/pages/collectionreader/collectionreader?collection_id=collection-0001&collection_version=3');

  const plain = readerRuntime(api, 'must-not-be-used');
  plain.page.onLoad({ collection_id: 'collection-0001', collection_version: '3', untracked_share: '1' });
  await tick();
  await plain.page.openItem({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(plain.navigations[0], '/pages/contentreader/contentreader?collection_id=collection-0001&collection_version=3&content_id=content-0001&content_version=2&item_position=0&untracked_share=1');
  assert.match(plain.page.onShareAppMessage().path, /[?&]untracked_share=1(?:&|$)/);
  assert.match(plain.page.onShareTimeline().query, /[?&]untracked_share=1(?:&|$)/);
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
  assert.equal(page.data.items[0].cover_url, '');
  assert.equal(page.data.items[1].cover_url, 'wxfile://cover-1');
  assert.equal(pending.length, 7, 'each settled cover advances one worker');
  page.onHide();
  pending.find(item => item.url === '/cover-2').resolve('wxfile://late-cover');
  await tick();
  assert.equal(page.data.items[2].cover_url, '', 'late image results cannot revive a hidden load');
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

test('collection editor keeps a single hierarchy and disables preview without works', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  const style = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxss'), 'utf8');
  assert.doesNotMatch(template, /page-title\">我的合集/);
  assert.match(template, /class="collection-tree"/);
  assert.doesNotMatch(template, /▱|folder-mark/);
  assert.match(template, /bindtap="toggleCollection"/);
  assert.match(template, /移出合集/);
  assert.match(template, /本级合集为空，添加可公开作品后再发布/);
  assert.match(template, /我的合集/);
  assert.match(template, /wx:if="{{selectedItems\.length}}" class="section selected-section"/);
  assert.match(template, /暂无已发布作品/);
  assert.doesNotMatch(template, /class="secondary" bindtap="closeEditor"/);
  assert.match(template, /bindtap="previewCurrent" disabled="{{busy \|\| !selectedItems\.length}}"/);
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
  assert.deepEqual(Array.from(actionSheets[0].itemList), ['重命名', '移动到', '解散合集']);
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
  assert.deepEqual(Array.from(actionSheets[0].itemList), ['解散合集']);
  actionSheets[0].success({ tapIndex: 0 });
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

test('when a collection cover finishes after saving, the list gets the resolved file', async () => {
  const cover = { media_id: 'cover-work', url: '/stored-cover' };
  const work = { content_id: 'work-one', content_version: 1, cover, available: true };
  const pending = [];
  const { page } = activeEditor({
    saveCollection: async () => ({ collection_id: 'collection-late-cover', revision: 8, cover, items: [work] }),
  }, [work], url => new Promise(resolve => pending.push({ url, resolve })));
  await page.saveDraft();
  assert.equal(page.data.collections[0].cover_url, '');
  page.closeEditor();
  pending.forEach(item => item.resolve('wxfile://tmp/stored-cover'));
  await tick();
  assert.equal(page.data.collections[0].cover_url, 'wxfile://tmp/stored-cover');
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
  assert.equal(page.data.collections[0].cover_url, '');
  await page.startCreate();
  assert.equal(page.data.candidates[0].title, '作品名称');
  assert.equal(page.data.candidates[0].cover_url, '');
  finish.forEach(resolve => resolve());
  await tick();
  assert.equal(page.data.collections[0].cover_url, 'wxfile://ready/cover-1');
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
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['source', 'target']);

  finishReorder(true);
  await tick(); await tick();
  assert.equal(refreshCalls, 1);
  assert.equal(page.data.dragID, 'source');
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['source', 'target']);

  finishRefresh({ items: [{ ...initialRows[1], sort_order: 20 }, { ...initialRows[0], sort_order: 10 }] });
  await release;
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['target', 'source']);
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
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['source', 'target']);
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
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['source', 'target']);

  const updates = [];
  const applySetData = page.setData.bind(page);
  page.setData = values => { updates.push(values); applySetData(values); };
  finishReorder(true);
  await tick(); await tick();
  finishRefresh({ items: [{ ...initialRows[1], sort_order: 20 }, { ...initialRows[0], sort_order: 10 }] });
  await release;

  const settlePatch = updates.find(values => values.collectionTree && values.dragID === '');
  assert.ok(settlePatch, 'release settles in one visible patch');
  assert.equal(settlePatch.busy, false);
  assert.equal(settlePatch.dragWrite, false);
  assert.deepEqual(Array.from(settlePatch.collectionTree, row => row.collection_id), ['target', 'source']);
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
  const settlePatch = updates.find(values => values.collectionTree && values.dragID === '');
  assert.ok(settlePatch, 'conflict settles list, tree, copy and drag in one patch');
  assert.equal(updates.filter(values => values.collectionTree && values.dragID === '').length, 1);
  assert.equal(settlePatch.busy, false);
  assert.equal(settlePatch.notice, '');
  assert.equal(settlePatch.error, '合集已更新');
  assert.deepEqual(Array.from(settlePatch.collectionTree, row => row.collection_id), ['source', 'target']);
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
  const settlePatch = updates.find(values => values.collectionTree && values.dragID === '');
  assert.ok(settlePatch, 'parent conflict settles list, tree, error and drag in one patch');
  assert.equal(updates.filter(values => values.collectionTree && values.dragID === '').length, 1);
  assert.equal(settlePatch.busy, false);
  assert.equal(settlePatch.notice, '');
  assert.equal(settlePatch.error, '合集位置已变更，请重新选择移动位置');
  assert.deepEqual(Array.from(settlePatch.collectionTree, row => row.collection_id), ['target', 'source']);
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
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['target']);

  finishRefresh({ items: [{ ...root, sort_order: 20 }, { ...child, revision: 4, parent_id: '', sort_order: 10 }] });
  await release;
  assert.equal(page.data.notice, '已移动到根级');
  assert.equal(page.data.dragID, '');
  assert.deepEqual(Array.from(page.data.collections, row => row.collection_id), ['target', 'source']);
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), ['target', 'source']);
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
  const treeBefore = JSON.parse(JSON.stringify(page.data.collectionTree));
  page.startCollectionDrag({ touches: [{ clientX: 150, clientY: 200 }], currentTarget: { dataset: { id: 'source' } } });

  page.toggleCollection({ currentTarget: { dataset: { id: 'target' } } });
  page.openCollectionMore({ currentTarget: { dataset: { id: 'target' } } });
  page.setCollectionSearch({ detail: { value: '目标' } });
  page.clearCollectionSearch();
  page.switchCollectionTab({ currentTarget: { dataset: { tab: 'others' } } });
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'target' } } });

  assert.deepEqual(Array.from(page.data.expandedCollectionIDs), expandedBefore);
  assert.deepEqual(Array.from(page.data.collectionTree, row => row.collection_id), Array.from(treeBefore, row => row.collection_id));
  assert.equal(page.data.collectionTree[1].expanded, true);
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
  assert.match(template, /placeholder="搜索合集"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="switchCollectionTab"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="toggleCollection"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="openCollectionMore"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="goContentWorkbench"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="goAssetLibrary"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="openTagManager"[^>]+disabled="\{\{!!dragID\}\}"/);
  assert.match(template, /bindtap="cancelCollectionDrag"[^>]+disabled="\{\{!!dragWrite\}\}"/);
});

test('a revoked manager cannot retry a dragged collection with cached permissions', async () => {
  const row = { collection_id: 'source', owner_id: 'owner', revision: 1 };
  let requests = 0;
  const { page } = pageRuntime({
    reorderCollection: async () => { requests++; throw Object.assign(new Error('管理授权已失效'), { statusCode: 403 }); },
  });
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ collections: [row] });
  await page.reorderCollection(row, 1, 'target');
  assert.equal(page.data.denied, true);
  assert.equal(page.data.collections.length, 0);
  await page.reorderCollection(row, 1, 'target');
  assert.equal(requests, 1);
});

test('a document with a stored image uses its authorized small cover only in the private collection', async () => {
  const document = { content_id: 'doc', content_version: 0, available: true, type: 'document', cover: { kind: 'image', media_id: 'image', url: '/private-cover' } };
  const requests = [];
  const { page } = pageRuntime({
    mediaURL: (url, rendition) => { assert.equal(rendition, 'private-cover'); return 'https://api.jiadilingguang.com' + url; },
    downloadDocumentPreviewPage() { assert.fail('已有缩略封面时不请求分页渲染'); },
  }, 'designer-session', async url => { requests.push(url); return '/tmp/document-small'; });
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ editing: true, selectedItems: page.deferredItems([document], true) });
  page.hydrateSelection(); await tick(); await tick();
  assert.deepEqual(requests, ['https://api.jiadilingguang.com/private-cover']);
  assert.equal(page.data.selectedItems[0].cover_url, '/tmp/document-small');
  assert.equal(page.deferredItems([document])[0].cover_url, '');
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
  assert.equal(page.data.items[0].cover_url, url);
  const fail = src => page.coverFailed({ currentTarget: { dataset: { index: 0, src } } });
  fail(url);
  fail(url);
  await tick();
  assert.deepEqual(downloaded, [url]);
  assert.equal(page.data.columns.flat()[0].cover_url, 'wxfile://recovered-cover');
  fail(url);
  assert.equal(page.data.items[0].cover_url, 'wxfile://recovered-cover');
  fail('wxfile://recovered-cover');
  await tick();
  assert.equal(page.data.items[0].cover_url, '');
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
