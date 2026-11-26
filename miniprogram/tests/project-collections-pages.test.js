'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

function pageRuntime(api, token = 'designer-session', resolveProtectedMediaURL = async url => 'wxfile://tmp/' + url.split('/').at(-1)) {
  let definition;
  const storage = { token, userInfo: { id: 9, nickname: '设计师', avatar: 'https://cdn.example/avatar.png', token } };
  const navigations = [];
  const modals = [], actionSheets = [];
  const wx = {
    getStorageSync: key => storage[key] || '',
    hideShareMenu() {},
    showShareMenu() {},
    navigateTo: options => { navigations.push(options.url); if(options.success) options.success(); },
    navigateBack() {},
    showToast() {},
    showActionSheet(options) { actionSheets.push(options); },
    showModal(options) { modals.push(options); options.success && options.success({ confirm: true }); },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.js'), 'utf8'), {
    Page: value => { definition = value; }, require: name => name.includes('protected-media') ? { resolveProtectedMediaURL } : api, wx,
    Promise, Date, Math, Object, Array, Set, String, Number, Error, encodeURIComponent,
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
  return { page, storage, navigations, modals, actionSheets };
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

function readerRuntime(api, token = '', resolveProtectedMediaURL = async url => 'wxfile://tmp/' + url.split('/').at(-1)) {
  const events = [];
  const tracking = {splitPath:require('../miniprogram/utils/tracking/index').splitPath,resolvePageOptions(){}, collectionToken:()=>token, preheatTimelineShare(){},emit:(...args)=>events.push(args)};
  let definition;
  const navigations = [];
  const wx = {
    getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 9, nickname: '设计师', avatar: 'https://cdn.example/avatar.png', token } : '',
    hideShareMenu() {}, showShareMenu() {},
    navigateTo: options => { navigations.push(options.url); if(options.success) options.success(); },
    navigateBack() {}, switchTab() {},
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/collectionreader/collectionreader.js'), 'utf8'), {
    Page: value => { definition = value; }, require: name => name.includes('tracking/index') ? tracking : name.includes('protected-media') ? { resolveProtectedMediaURL } : api, wx,
    Promise, Object, Array, String, Number, Error, encodeURIComponent,
  });
  const page = Object.assign({}, definition, { data: JSON.parse(JSON.stringify(definition.data)), setData(values, callback) { for (const [key, value] of Object.entries(values)) { const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.'); let target = this.data; for (const part of parts.slice(0, -1)) target = target[part]; target[parts.at(-1)] = value; } if (callback) callback(); } });
  return { page, navigations, events };
}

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
  assert.match(template, /{{collections\.length}}个合集/);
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
  assert.deepEqual(Array.from(actionSheets[0].itemList), ['删除草稿']);
  assert.equal(modals.length, 0);
  storage.token = 'other-account';
  actionSheets[0].success({ tapIndex: 0 });
  assert.equal(modals.length, 0, '旧账号选择不弹出新账号的删除确认');
});

test('collection long press deletes the current revision through the general endpoint', async () => {
  const calls = [];
  const { page, actionSheets } = pageRuntime({ deleteCollection: async (...args) => calls.push(args) });
  page.visible = true; page.epoch = 1; page.account = 'designer-session';
  page.setData({ collections: [{ collection_id: 'collection-a', version: 2, revision: 5, status: 'revoked' }] });
  page.deleteCollectionMenu({ currentTarget: { dataset: { id: 'collection-a' } } });
  actionSheets[0].success({ tapIndex: 0 });
  await tick();
  assert.deepEqual(calls[0], ['collection-a', 5]);
  assert.equal(page.data.collections.length, 0);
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
  assert.equal(page.data.pendingDocument.title, item.title);
  assert.equal(page.data.pendingDocument.source_key, 'document-0001:0');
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

function sourceUnavailable(items) {
  return Object.assign(new Error('请移除失效作品后重试'), {
    statusCode: 404,
    data: { reason: 'project_collection_sources_unavailable', unavailable_items: items },
  });
}

function activeEditor(api = {}, items = [{ content_id: 'source-a', content_version: 1, title: '案例甲' }]) {
  const runtime = pageRuntime({ mediaURL: value => value, ...api });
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

  page.removeUnavailableItems();
  await page.previewCurrent();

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
  assert.match(page.data.error, /至少一个作品/);
  page.setData({ candidates: [{ content_id: 'replacement', content_version: 4, available: true }] });
  page.toggleCandidate({ currentTarget: { dataset: { id: 'replacement', version: 4 } } });
  await page.saveDraft();
  assert.equal(saves, 2);
  assert.equal(page.data.current.items[0].content_id, 'replacement');
});

test('collection known-unavailable sources block saving, preview and publishing before any request', async () => {
  let requests = 0;
  const { page } = activeEditor({
    saveCollection: async () => { requests += 1; },
    previewCollection: async () => { requests += 1; },
    publishCollection: async () => { requests += 1; },
  }, [{ content_id: 'source-a', content_version: 1, available: false }]);
  for (const method of ['saveDraft', 'previewCurrent', 'publishCurrent']) {
    page.setData({ preview: { preview_token: 'old-token' } });
    await page[method]();
    assert.equal(page.data.preview, null);
    assert.match(page.data.error, /移除或重新选择/);
  }
  assert.equal(requests, 0);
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
  assert.match(page.data.error, /移除或重新选择/);
});

for (const method of ['previewCurrent', 'publishCurrent']) {
  test(`collection ${method} reports a newly unavailable source and discards the obsolete preview`, async () => {
    const item = { content_id: 'source-a', content_version: 1 };
    const { page } = activeEditor({
      mutationKey: () => 'publish-key',
      previewCollection: async () => { throw sourceUnavailable([item]); },
      publishCollection: async () => { throw sourceUnavailable([item]); },
    }, [item]);
    page.setData({ preview: { preview_token: 'old-preview' }, dirty: false });
    page._previewSignature = JSON.stringify(page.draftInput());
    await page[method]();
    assert.equal(page.data.unavailableCount, 1);
    assert.equal(page.data.preview, null);
    assert.equal(page._previewSignature, '');
    assert.equal(page.publishKey, '');
    assert.equal(page.data.current.revision, 7);
    assert.equal(page.data.busy, false);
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
      return { items: [{ collection_id: 'collection-old', owner_id: 'owner-old', items: [] }], next_cursor: 'old-cursor' };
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
