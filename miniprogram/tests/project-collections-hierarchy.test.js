'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

function runtime(api) {
  let definition;
  const storage = { token: 'designer-session' };
  const modals = [], navigations = [], redirects = [], toasts = [];
  const wx = {
    getStorageSync: key => storage[key] || '', hideShareMenu() {}, navigateBack() {},
    navigateTo(options) { navigations.push(options.url); }, redirectTo(options) { redirects.push(options.url); },
    showToast(options) { toasts.push(options.title); },
    showModal(options) { modals.push(options); options.success && options.success({ confirm: true }); },
    showActionSheet() {},
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.js'), 'utf8'), {
    Page: value => { definition = value; },
    require: name => name.includes('protected-media') ? { resolveProtectedMediaURL: async value => value, nativeListThumbnail: require('../miniprogram/utils/protected-media').nativeListThumbnail } : api,
    wx, Promise, Date, Math, Object, Array, Set, String, Number, Error, JSON, encodeURIComponent,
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
  return { page, modals, navigations, redirects, toasts };
}

const context = { owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a', display_name: '设计师' }] };
const collections = [
  { collection_id: 'root-a', title: '自建房案例', owner_id: 'owner-a', revision: 1, parent_id: '', direct_count: 2, total_count: 5, child_count: 2, items: [] },
  { collection_id: 'child-a', title: '两层别墅', owner_id: 'owner-a', revision: 1, parent_id: 'root-a', direct_count: 2, total_count: 2, child_count: 0, items: [] },
  { collection_id: 'child-b', title: '庭院改造', owner_id: 'owner-a', revision: 1, parent_id: 'root-a', direct_count: 1, total_count: 1, child_count: 0, items: [] },
  { collection_id: 'root-b', title: '施工工艺', owner_id: 'owner-a', revision: 1, parent_id: '', direct_count: 3, total_count: 3, child_count: 0, items: [] },
];

test('collection list builds a complete two-level tree and search keeps a matching child with its parent', async () => {
  const calls = [];
  const { page } = runtime({
    workbenchContext: async () => context,
    listCollections: async query => { calls.push(query); return query.cursor ? { items: collections.slice(2), next_cursor: '' } : { items: collections.slice(0, 2), next_cursor: 'page-2', max_items: 500 }; },
    mediaURL: () => '',
  });
  page.onShow(); await tick(); await tick(); await tick();
  assert.equal(calls.length, 2, 'hierarchy loads every page before claiming a complete tree');
  assert.equal(page.data.collectionTree.length, 2);
  assert.equal(page.data.collectionTree[0].children.length, 2);
  page.toggleCollection({ currentTarget: { dataset: { id: 'root-a' } } });
  assert.deepEqual(Array.from(page.data.expandedCollectionIDs), ['root-a']);
  page.setCollectionSearch({ detail: { value: '庭院' } });
  assert.equal(page.data.collectionTree.length, 1);
  assert.equal(page.data.collectionTree[0].title, '自建房案例');
  assert.equal(page.data.collectionTree[0].children.length, 1);
  assert.equal(page.data.collectionTree[0].children[0].title, '庭院改造');
});

test('quick child creation sends only a name, owner and parent then expands the parent', async () => {
  const saved = [];
  const { page } = runtime({
    mutationKey: () => 'quick-create-key', mediaURL: () => '',
    saveCollection: async input => { saved.push(input); return { collection_id: 'child-new', revision: 1, title: input.title, owner_id: input.owner_id, parent_id: input.parent_id, items: [] }; },
    listCollections: async () => ({ items: collections, next_cursor: '' }),
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections, ownerChoices: context.owner_choices });
  page.rebuildCollectionTree();
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'root-a' } } });
  page.setQuickTitle({ detail: { value: '现代两层' } });
  await page.submitQuickCreate();
  assert.deepEqual(JSON.parse(JSON.stringify(saved[0])), {
    title: '现代两层', owner_id: 'owner-a', parent_id: 'root-a', items: [], idempotency_key: 'quick-create-key',
  });
  assert.equal(page.data.quickCreateOpen, false);
  assert.ok(page.data.expandedCollectionIDs.includes('root-a'));
});

test('management detail uses aggregate items but editing and publication still use direct items', async () => {
  const detail = {
    ...collections[0],
    items: [{ content_id: 'direct', content_version: 1, title: '本级作品' }],
    aggregate_items: [
      { content_id: 'direct', content_version: 1, title: '本级作品' },
      { content_id: 'child-work', content_version: 1, title: '子合集作品' },
    ],
  };
  const { page } = runtime({ getCollection: async id => id === 'root-a' ? detail : { ...collections[1], items: [{ content_id: 'child-work', content_version: 1, title: '子合集作品' }] }, mediaURL: () => '' });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections, ownerChoices: context.owner_choices });
  page.rebuildCollectionTree();
  await page.openManagement({ currentTarget: { dataset: { id: 'root-a' } } });
  assert.equal(page.data.managing, true);
  assert.deepEqual(Array.from(page.data.managementItems, item => item.content_id), ['direct', 'child-work']);
  page.selectManagementFilter({ currentTarget: { dataset: { id: 'direct' } } });
  assert.deepEqual(Array.from(page.data.managementItems, item => item.content_id), ['direct']);
  await page.selectManagementFilter({ currentTarget: { dataset: { id: 'child-a' } } });
  assert.deepEqual(Array.from(page.data.managementItems, item => item.content_id), ['child-work']);
  await page.editManagedCollection();
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.content_id), ['direct'], 'editor keeps the direct membership only');
  assert.equal(page.draftInput().parent_id, '');
});

test('a root with children is blocked from local deletion and publication copy says it publishes the current level', () => {
  let deletes = 0;
  const { page } = runtime({ deleteCollection: async () => { deletes += 1; } });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections });
  page.performDelete(collections[0]);
  assert.equal(deletes, 0);
  assert.match(page.data.error, /先处理子合集/);
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /共享发布/);
  assert.match(template, /标签管理/);
  assert.match(template, /新建子合集/);
});

test('management detail searches titles and opens each note through its correct private or fixed-version route', async () => {
  const items = [
    { content_id: 'published', content_version: 3, title: '山地住宅', type: 'note', available: true },
    { content_id: 'draft', content_version: 0, title: '庭院草稿', type: 'note', available: true },
    { content_id: 'document', content_version: 0, title: '施工文件', type: 'document', available: true },
    { content_id: 'lost', content_version: 2, title: '失效案例', type: 'note', available: false },
  ];
  const { page, navigations, toasts } = runtime({ getCollection: async () => ({ ...collections[0], items, aggregate_items: items }), mediaURL: () => '' });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections, ownerChoices: context.owner_choices });
  await page.openManagement({ currentTarget: { dataset: { id: 'root-a' } } });
  page.setManagementSearch({ detail: { value: '庭院' } });
  assert.deepEqual(Array.from(page.data.managementItems, item => item.content_id), ['draft']);
  page.setManagementSearch({ detail: { value: '' } });
  for (const key of ['published:3', 'draft:0', 'document:0', 'lost:2']) page.openManagementItem({ currentTarget: { dataset: { key } } });
  assert.deepEqual(navigations, [
    '/pages/contentreader/contentreader?workbench_preview=1&content_id=published&content_version=3',
    '/pages/contentedit/contentedit?id=draft',
    '/pages/documentpreview/documentpreview?id=document',
  ]);
  assert.deepEqual(toasts, ['该笔记已不可用']);
});

test('collection workspace tabs navigate to fixed sibling pages and draft labels never say version zero', () => {
  const { page, redirects } = runtime({});
  page.goContentWorkbench(); page.goAssetLibrary();
  assert.deepEqual(redirects, ['/pages/contentworkbench/contentworkbench', '/pages/nativereferences/nativereferences']);
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /私有草稿 · 未发布/);
  assert.doesNotMatch(template, /scopeOwner=/);
  assert.match(fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxml'), 'utf8'), /scope-owner="{{content\.owner_id}}"/);
});

test('collection pagination rejects a repeated cursor instead of silently truncating the tree', async () => {
  const { page } = runtime({ listCollections: async () => ({ items: [], next_cursor: 'same-page' }) });
  await assert.rejects(page.listAllCollections(), /分页异常/);
});

test('quick creation can retry after hide with the same idempotency key', async () => {
  const calls = [], finishes = [];
  let keySequence = 0;
  const { page } = runtime({
    mutationKey: () => 'quick-key-' + (++keySequence), mediaURL: () => '',
    saveCollection: input => { calls.push(input); return new Promise(resolve => finishes.push(resolve)); },
    listCollections: async () => ({ items: collections, next_cursor: '' }),
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections, ownerChoices: context.owner_choices });
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'root-a' } } });
  page.setQuickTitle({ detail: { value: '网络重试合集' } });
  const first = page.submitQuickCreate(); await tick();
  page.onHide();
  assert.equal(page.data.quickBusy, false);
  page.visible = true;
  const second = page.submitQuickCreate(); await tick();
  assert.equal(calls.length, 2);
  assert.equal(calls[0].idempotency_key, calls[1].idempotency_key);
  finishes[0]({ collection_id: 'late-first' }); await first;
  assert.equal(page.data.quickCreateOpen, true, 'the stale response cannot close the retried sheet');
  finishes[1]({ collection_id: 'child-new' }); await second;
  assert.equal(page.data.quickCreateOpen, false);
});

test('a revoked root keeps active children browsable but cannot create another child', async () => {
  let saves = 0;
  const revoked = { ...collections[0], collection_id: 'root-revoked', status: 'revoked' };
  const activeChild = { ...collections[1], collection_id: 'child-active', parent_id: 'root-revoked', status: 'draft' };
  const { page } = runtime({ mutationKey: () => 'must-not-create', saveCollection: async () => { saves += 1; } });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [revoked, activeChild], ownerChoices: context.owner_choices });
  page.rebuildCollectionTree();
  page.toggleCollection({ currentTarget: { dataset: { id: 'root-revoked' } } });
  assert.equal(page.data.collectionTree[0].children[0].collection_id, 'child-active');
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'root-revoked' } } });
  assert.equal(page.data.quickCreateOpen, false);
  page.setData({ quickCreateOpen: true, quickParentID: 'root-revoked', quickTitle: '不能创建', ownerIndex: 0 });
  await page.submitQuickCreate();
  assert.equal(saves, 0);
  assert.match(page.data.error, /主合集已不可用/);
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /root\.status !== 'revoked'/);
  const pageSource = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.js'), 'utf8');
  assert.match(pageSource, /this.data.managing && !childCreationBlocked\(collection\)/);
});

test('旧合集的两个固定版本分开编辑和原样保存，全部视图只汇总一篇笔记', async () => {
  const historical = {
    collection_id: 'legacy-a',
    title: '旧合集',
    owner_id: 'owner-a',
    revision: 4,
    cover_item_index: 1,
    cover: { media_id: 'same-image', url: '/cover.png' },
    items: [
      { content_id: 'shared-note', content_version: 1, title: '原稿', available: true, cover: { media_id: 'same-image', url: '/cover.png' } },
      { content_id: 'shared-note', content_version: 2, title: '新版', available: true, cover: { media_id: 'same-image', url: '/cover.png' } },
    ],
  };
  const writes = [];
  const { page } = runtime({
    getCollection: async () => historical,
    listCandidates: async () => ({ items: [] }),
    saveCollection: async (input, id) => {
      writes.push({ input, id });
      return { ...historical, title: input.title, revision: 5 };
    },
    mediaURL: () => '',
  });
  page.visible = true;
  page.account = 'designer-session';
  page.epoch = 1;
  page.setData({ collections: [], ownerChoices: context.owner_choices });

  await page.openManagement({ currentTarget: { dataset: { id: historical.collection_id } } });
  assert.deepEqual(Array.from(page.data.managementItems, item => item.source_key), ['shared-note:1']);
  assert.equal(page.data.managementCollection.total_count, 1);
  await page.selectManagementFilter({ currentTarget: { dataset: { id: 'direct' } } });
  assert.deepEqual(Array.from(page.data.managementItems, item => item.source_key), ['shared-note:1', 'shared-note:2']);
  await page.selectManagementFilter({ currentTarget: { dataset: { id: 'all' } } });
  assert.deepEqual(Array.from(page.data.managementItems, item => item.source_key), ['shared-note:1']);

  await page.editManagedCollection();
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.source_key), ['shared-note:1', 'shared-note:2']);
  page.setTitle({ detail: { value: '旧合集改名' } });
  assert.ok(await page.saveDraft());
  assert.equal(writes[0].id, historical.collection_id);
  assert.equal(writes[0].input.expected_revision, 4);
  assert.equal(writes[0].input.cover_item_index, 1);
  assert.deepEqual(Array.from(writes[0].input.items, item => [item.content_id, item.content_version]), [
    ['shared-note', 1],
    ['shared-note', 2],
  ]);
});

test('publishing a filtered child uses its own fixed contents even when the parent is empty', async () => {
  const direct = { content_id: 'roof-demo', content_version: 2, title: '屋面防水', available: true };
  const root = { ...collections[0], items: [], aggregate_items: [direct] };
  const child = { ...collections[1], items: [direct] };
  const calls = [];
  const { page } = runtime({
    workbenchContext: async () => context,
    listCollections: async () => ({ items: [root, child] }),
    getCollection: async id => id === child.collection_id ? child : root,
    listCandidates: async () => ({ items: [] }),
    mediaURL: () => '',
    previewCollection: async id => {
      calls.push(id);
      return { collection: child, preview_token: 'child-only' };
    },
    mutationKey: () => 'key',
    publishCollection: async (id, revision, token) => {
      calls.push(id, token);
      return { ...child, status: 'published', version: 1 };
    },
  });
  page.onShow();
  await tick();
  await tick();
  await page.openManagement({ currentTarget: { dataset: { id: root.collection_id } } });
  await page.pickManagementScope({ detail: { value: 2 } });
  await page.previewManagedCollection();
  assert.deepEqual(calls, [child.collection_id]);
  assert.equal(page.data.preview.collection.items[0].title, '屋面防水');
  await page.publishCurrent();
  assert.deepEqual(calls, [child.collection_id, child.collection_id, 'child-only']);
});
