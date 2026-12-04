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
    require: name => name.includes('collection-work-preview') ? require('../miniprogram/utils/collection-work-preview') : name.includes('collection-touch-drag') ? require('../miniprogram/utils/collection-touch-drag') : name.includes('protected-media') ? { resolveProtectedMediaURL: async value => value, nativeListThumbnail: require('../miniprogram/utils/protected-media').nativeListThumbnail } : api,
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
  return { page, wx, modals, navigations, redirects, toasts };
}

const context = { owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a', display_name: '设计师' }] };
const collections = [
  { collection_id: 'root-a', title: '自建房案例', owner_id: 'owner-a', revision: 1, parent_id: '', direct_count: 2, total_count: 5, child_count: 2, items: [] },
  { collection_id: 'child-a', title: '两层别墅', owner_id: 'owner-a', revision: 1, parent_id: 'root-a', direct_count: 2, total_count: 2, child_count: 0, items: [] },
  { collection_id: 'child-b', title: '庭院改造', owner_id: 'owner-a', revision: 1, parent_id: 'root-a', direct_count: 1, total_count: 1, child_count: 0, items: [] },
  { collection_id: 'root-b', title: '施工工艺', owner_id: 'owner-a', revision: 1, parent_id: '', direct_count: 3, total_count: 3, child_count: 0, items: [] },
];

test('the directory exposes a third level, keeps its ancestors during search and refuses a fourth level', () => {
  const grand = { ...collections[2], collection_id: 'grand', title: '法式', parent_id: 'child-a' };
  const { page } = runtime({});
  page.setData({ collections: [...collections, grand], ownerChoices: context.owner_choices });
  page.setCollectionSearch({ detail: { value: '法式' } });
  assert.deepEqual(Array.from(page.data.directoryRows, row => [row.collection_id, row.depth]), [['root-a', 1], ['child-a', 2], ['grand', 3]]);
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'child-a' } } });
  assert.equal(page.data.quickCreateOpen, true);
  page.closeQuickCreate();
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'grand' } } });
  assert.equal(page.data.quickCreateOpen, false);
});

test('collection list builds a complete two-level tree and search keeps a matching child with its parent', async () => {
  const calls = [];
  const { page } = runtime({
    workbenchContext: async () => context,
    listCollections: async query => { calls.push(query); return query.cursor ? { items: collections.slice(2), next_cursor: '' } : { items: collections.slice(0, 2), next_cursor: 'page-2', max_items: 500 }; },
    mediaURL: () => '',
  });
  page.onShow(); await tick(); await tick(); await tick();
  assert.equal(calls.length, 2, 'hierarchy loads every page before claiming a complete tree');
  assert.equal(page.data.directoryRows.length, 2);
  assert.equal(page.data.directoryRows[0].child_count, 2);
  page.toggleCollection({ currentTarget: { dataset: { id: 'root-a' } } });
  assert.deepEqual(Array.from(page.data.expandedCollectionIDs), ['root-a']);
  page.setCollectionSearch({ detail: { value: '庭院' } });
  assert.equal(page.data.directoryRows.length, 2);
  assert.equal(page.data.directoryRows[0].title, '自建房案例');
  assert.equal(page.data.directoryRows[1].depth, 2);
  assert.equal(page.data.directoryRows[1].title, '庭院改造');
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
  assert.equal(page.data.managing, true);
  assert.equal(page.data.managementPublishTarget.id, 'child-new');
});

test('editing the selected directory opens its direct items and parent', async () => {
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
  assert.equal(page.data.current.collection_id, 'child-a');
  assert.deepEqual(Array.from(page.data.selectedItems, item => item.content_id), ['child-work']);
  assert.equal(page.draftInput().parent_id, 'root-a');
});

test('adding from a scoped third level appends fixed versions and returns to the same target', async () => {
  const base = { content_id: 'shared-case', content_version: 1, title: '已入合集作品', presentation: 'gallery' };
  const next = { ...base, content_version: 2, title: '同一作品的新版本' };
  const extra = { ...base, content_id: 'video-case', title: '第二个作品', presentation: 'video' };
  const root = { ...collections[0], items: [extra], aggregate_items: [extra] };
  const child = { ...collections[1], items: [] };
  let third = { ...child, collection_id: 'third-a', parent_id: child.collection_id, title: '意大利轻奢', items: [base] };
  const writes = [];
  const { page, toasts } = runtime({
    getCollection: async id => [root, child, third].find(folder => folder.collection_id === id),
    listCandidates: async query => {
      assert.equal(query.owner, third.owner_id);
      return { items: [base, next, extra] };
    },
    saveCollection: async (input, id) => {
      writes.push({ input, id });
      third = { ...third, revision: 2, items: input.items.map(ref => [base, next, extra].find(work =>
        work.content_id === ref.content_id && work.content_version === ref.content_version)) };
      return third;
    },
    mediaURL: () => '',
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: page.folderSummaries([root, child, third]), ownerChoices: context.owner_choices });
  const event = id => ({ currentTarget: { dataset: { id } } });
  await page.openManagement(event(root.collection_id));
  await page.selectManagementFilter(event(third.collection_id));
  assert.equal(page.data.managementPublishTarget.path, '自建房案例 / 两层别墅 / 意大利轻奢');
  await page.addManagedContent();
  assert.equal(page.data.current.collection_id, third.collection_id);
  page.toggleCandidate({ currentTarget: { dataset: { id: base.content_id, version: base.content_version } } });
  assert.deepEqual(toasts, ['该版本已在当前合集']);
  page.toggleUnaddedCandidates();
  page.pickCandidateType({ detail: { value: 1 } });
  assert.deepEqual(Array.from(page.data.candidates.filter(item => !item.hidden), item => item.source_key), ['shared-case:2']);
  page.selectLoadedCandidates();
  assert.equal(page.data.addedCount, 1);
  page.pickCandidateType({ detail: { value: 0 } });
  page.selectLoadedCandidates();
  assert.equal(page.data.addedCount, 2);
  await page.saveManagedAdditions();
  assert.equal(writes[0].id, third.collection_id);
  assert.equal(writes[0].input.parent_id, child.collection_id);
  assert.deepEqual(Array.from(writes[0].input.items, item => [item.content_id, item.content_version]), [
    [base.content_id, 1], [next.content_id, 2], [extra.content_id, 1],
  ]);
  assert.equal(page.data.managing, true);
  assert.equal(page.data.managementPublishTarget.id, third.collection_id);
  assert.equal(page.data.managementSourceItems.length, 3);
  assert.match(page.data.notice, /已添加 2 个作品/);
  await page.selectManagementFilter(event('all'));
  assert.deepEqual(Array.from(page.fileLocations(extra), folder => folder.collection_id).sort(), [root.collection_id, third.collection_id]);
});

test('the detail shares the selected fixed version even after draft edits and hides revoked versions', async () => {
  const root = { ...collections[0], status: 'published', version: 8, items: [] };
  const child = { ...collections[1], status: 'published', version: 4, items: [] };
  const third = { ...child, collection_id: 'third-a', parent_id: child.collection_id, version: 3, revision: 12 };
  const { page, navigations } = runtime({
    getCollection: async id => [root, child, third].find(folder => folder.collection_id === id),
    mediaURL: () => '',
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [root, child, third] });
  const event = id => ({ currentTarget: { dataset: { id } } });
  await page.openManagement(event(root.collection_id));
  await page.selectManagementFilter(event(third.collection_id));
  page.shareManagedPublished();
  third.status = 'draft';
  third.revoked_through_version = 3;
  await page.selectManagementFilter(event(third.collection_id));
  page.shareManagedPublished();
  assert.deepEqual(navigations, ['/pages/collectionreader/collectionreader?collection_id=third-a&collection_version=3']);
});

test('a root with children is blocked from local deletion and shares to the team through its own switch', () => {
  let deletes = 0;
  const { page } = runtime({ deleteCollection: async () => { deletes += 1; } });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections });
  page.performDelete(collections[0]);
  assert.equal(deletes, 0);
  assert.match(page.data.error, /先处理子合集/);
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  const switchButton = template.match(/<button class="team-share-switch[^>]*>/)[0];
  assert.match(switchButton, /bindtap="toggleTeamSharing"/);
  assert.match(switchButton, /aria-pressed="\{\{folder\.team_shared\}\}"/);
  assert.doesNotMatch(switchButton, /bindchange/);
  assert.ok(switchButton.includes('{{busy || !!teamShareBusyID || !!dragID}}'));
  assert.match(template, /wx:elif="\{\{!folder\.parent_id\}\}"/);
  assert.match(template, /标签管理/);
  assert.match(template, /新建子合集/);
  assert.doesNotMatch(template, /共享发布|bindtap="previewCurrent"|bindtap="choosePublishScope"/);
});

test('renaming the active collection updates the visible target and breadcrumb', async () => {
  const root = { ...collections[0], items: [] };
  const child = { ...collections[1], items: [] };
  let third = { ...child, collection_id: 'third-a', parent_id: child.collection_id, title: '旧名称' };
  const { page } = runtime({
    getCollection: async id => [root, child, third].find(folder => folder.collection_id === id),
    listCollections: async () => ({ items: [root, child, third] }),
    saveCollection: async input => { third = { ...third, title: input.title }; return third; },
    mediaURL: () => '',
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [root, child, third] });
  await page.openManagement({ currentTarget: { dataset: { id: third.collection_id } } });
  await page.changeCollection(third, { title: '新名称' }, '合集已重命名');
  assert.equal(page.data.managementPublishTarget.title, '新名称');
  assert.equal(page.data.managementPublishTarget.path, '自建房案例 / 两层别墅 / 新名称');
});

test('confirmation returns to the same third level when its final public item expires', async () => {
  const work = { content_id: 'old-example', content_version: 2, available: true };
  const root = { ...collections[0], items: [] };
  const child = { ...collections[1], items: [] };
  let third = { ...child, collection_id: 'third-a', parent_id: child.collection_id, title: '即将失效', items: [work] };
  const savedIDs = [];
  const { page } = runtime({
    getCollection: async id => [root, child, third].find(folder => folder.collection_id === id),
    listCollections: async () => ({ items: [root, child, third] }),
    previewCollection: async () => ({ collection: third, preview_token: 'pending' }),
    publishCollection: async () => {
      throw Object.assign(new Error('作品已失效'), { statusCode: 404, data: {
        reason: 'project_collection_sources_unavailable', unavailable_items: [work],
      } });
    },
    saveCollection: async (input, id) => { savedIDs.push(id); third = { ...third, revision: 2, items: input.items }; return third; },
    mutationKey: () => 'publish-key', mediaURL: () => '',
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [root, child, third], ownerChoices: context.owner_choices });
  const event = id => ({ currentTarget: { dataset: { id } } });
  await page.openManagement(event(root.collection_id));
  await page.selectManagementFilter(event(third.collection_id));
  await page.previewManagedCollection();
  assert.ok(page.data.preview);
  await page.publishCurrent();
  assert.deepEqual(savedIDs, [third.collection_id]);
  assert.equal(page.data.managing, true);
  assert.equal(page.data.preview, null);
  assert.equal(page.data.managementPublishTarget.id, third.collection_id);
  assert.equal(page.data.managementPublishTarget.count, 0);
  assert.match(page.data.error, /可公开作品/);
});

test('an empty root can preview and publish selected chapters while keeping its own draft empty', async () => {
  const work = { content_id: 'published-example', content_version: 2, available: true };
  let root = { ...collections[0], items: [], direct_count: 0, status: 'draft' };
  const section = { ...collections[1], sort_order: 300, items: [work] };
  const third = { ...section, collection_id: 'third-a', parent_id: section.collection_id, title: '客厅风格', items: [work] };
  const skipped = { ...collections[2], sort_order: 200, items: [work] };
  const pending = [], confirmed = [];
  const preview = {
    layout: 'chapters', preview_token: 'book-preview-token',
    chapters: [{ title: section.title, start: 0, count: 1 }, { title: third.title, start: 1, count: 1 }],
    collection: { ...root, items: [work, work] },
  };
  const folders = () => [root, section, third, skipped, collections[3]];
  const { page, navigations } = runtime({
    getCollection: async id => folders().find(folder => folder.collection_id === id),
    listCollections: async () => ({ items: folders() }),
    previewCollectionChapters: async (...args) => { pending.push(args); return preview; },
    publishCollectionChapters: async (id, revision, token, key) => {
      confirmed.push([id, revision, token, key]);
      root = { ...root, version: 1, revision: 2, status: 'published' };
      return { ...root, layout: 'chapters', chapters: preview.chapters, items: [work, work] };
    },
    mutationKey: () => 'book-publish-key', mediaURL: () => '',
  });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: folders(), ownerChoices: context.owner_choices });
  await page.openManagement({ currentTarget: { dataset: { id: root.collection_id } } });
  page.choosePublishScope();
  assert.equal(page.data.publishRangeOpen, true);
  assert.equal(page.data.managementPublishTarget.count, 0);
  page.selectPublishChapters({ detail: { value: [third.collection_id, section.collection_id, 'out-of-tree'] } });
  await page.previewSelectedChapters();
  assert.deepEqual(Array.from(pending[0][2]), [section.collection_id, third.collection_id]);
  assert.deepEqual(Array.from(page.data.preview.collection.items, row => row.chapterTitle), [section.title, third.title]);
  assert.equal(new Set(page.data.preview.collection.items.map(row => row.source_key)).size, 2);
  await page.publishCurrent();
  assert.deepEqual(confirmed, [[root.collection_id, 1, 'book-preview-token', 'book-publish-key']]);
  assert.equal(page.data.managing, true);
  assert.equal(page.data.managementCollection.items.length, 0);
  assert.equal(page.data.managementPublishTarget.publishedVersion, 1);
  page.openCollectionVisits();
  assert.match(navigations[0], /sharevisits\?tab=materials&collection_id=root-a&collection_version=1/);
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
  assert.equal(page.data.directoryRows[1].collection_id, 'child-active');
  page.openQuickCreate({ currentTarget: { dataset: { parent: 'root-revoked' } } });
  assert.equal(page.data.quickCreateOpen, false);
  page.setData({ quickCreateOpen: true, quickParentID: 'root-revoked', quickTitle: '不能创建', ownerIndex: 0 });
  await page.submitQuickCreate();
  assert.equal(saves, 0);
  assert.match(page.data.error, /主合集已不可用/);
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /folder.can_create/);
  const pageSource = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.js'), 'utf8');
  assert.match(pageSource, /canCreate\(collection\)/);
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


test('a grandchild in the scope picker is the publication target and its withdrawal disables publishing', async () => {
  const item = { content_id: 'case-001', content_version: 2, available: true };
  const root = { ...collections[0], items: [] };
  const child = { ...collections[1], items: [] };
  const grand = { ...child, collection_id: 'third-folder', parent_id: child.collection_id, title: '法式', items: [item] };
  const formats = [root, child, grand];
  const opened = [];
  const { page } = runtime({ listCollections: async () => ({ items: formats }), mediaURL: () => '',
    getCollection: async id => formats.find(row => row.collection_id === id),
    previewCollection: async id => { opened.push(id); return { preview_token: 'grand-version', collection: grand }; }, listCandidates: async () => ({ items: [] }) });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: formats, ownerChoices: context.owner_choices });
  const show = id => page.openManagement({ currentTarget: { dataset: { id } } });
  await show(root.collection_id);
  const selectGrand = () => page.pickManagementScope({ detail: { value: page.data.managementScopes.findIndex(scope => scope.id === grand.collection_id) } });
  await selectGrand();
  assert.equal(page.data.managementPublishTarget.id, grand.collection_id);
  await page.previewManagedCollection();
  assert.deepEqual(opened, [grand.collection_id]);
  grand.status = 'revoked';
  await show(root.collection_id);
  await selectGrand();
  assert.equal(page.data.managementPublishTarget.status, 'revoked');
  await page.previewManagedCollection();
  assert.deepEqual(opened, [grand.collection_id]);
});

function filingFixture(duplicate) {
  const work = { content_id: 'roof-case', content_version: 2, title: '屋面', available: true };
  const rootFolder = { ...collections[0], items: duplicate ? [work] : [], aggregate_items: [work] };
  const a = { ...collections[1], items: [work] };
  const b = { ...collections[2], items: duplicate ? [work] : [] };
  const c = { ...a, collection_id: 'third-c', parent_id: a.collection_id, title: '新中式', revision: 7, items: [] };
  const folders = [rootFolder, a, b, c];
  const calls = [];
  const view = runtime({ workbenchContext: async () => context, listCollections: async () => ({ items: folders }),
    getCollection: async id => folders.find(folder => folder.collection_id === id), mediaURL: () => '',
    moveCollectionItem: async (id, input) => { calls.push([id, input]); return { collections: [a, c] }; } });
  return { ...view, a, b, c, rootFolder, work, calls };
}

test('filtering A files its fixed work into C by picker and drag, never into sibling B', async () => {
  const { page, wx, a, b, c, rootFolder, calls } = filingFixture(false);
  await page.onShow();
  const choose = id => page.selectManagementFilter({ currentTarget: { dataset: { id } } });
  const workEvent = { currentTarget: { dataset: { key: 'roof-case:2' } } };
  const select = id => page.pickWorkLocation({ currentTarget: { dataset: { id } } });
  await page.openManagement({ currentTarget: { dataset: { id: rootFolder.collection_id } } });
  await choose(a.collection_id);
  assert.deepEqual(Array.from(page.data.workTargets, row => row.collection_id), [c.collection_id]);
  page.chooseWorkFolder(workEvent);
  assert.deepEqual(Array.from(page.data.workPicker.rows, row => row.collection_id), [c.collection_id]);
  await select(b.collection_id);
  assert.equal(calls.length, 0);
  await select(c.collection_id);
  assert.deepEqual(JSON.parse(JSON.stringify(calls[0])), [a.collection_id, { expected_revision: a.revision,
    target_id: c.collection_id, target_revision: c.revision, content_id: 'roof-case', content_version: 2 }]);

  await choose(a.collection_id);
  const rect = (id, left) => ({ dataset: { id }, top: 10, bottom: 70, left, right: left + 60 });
  wx.createSelectorQuery = () => ({ in() { return this; }, selectAll() { return this; },
    boundingClientRect(callback) { this.read = callback; return this; }, exec() { this.read([rect(b.collection_id, 0), rect(c.collection_id, 100)]); } });
  const touch = (x) => ({ clientX: x, clientY: 40 });
  const start = () => page.startWorkDrag({ ...workEvent, touches: [touch(0)] });
  start();
  page.moveWorkDrag({ touches: [touch(30)] });
  assert.equal(page.data.workTargetID, '');
  page.endWorkDrag({ changedTouches: [touch(30)] });
  assert.equal(calls.length, 1);
  start();
  page.moveWorkDrag({ touches: [touch(130)] });
  assert.equal(page.data.workTargetID, c.collection_id);
  await page.endWorkDrag({ changedTouches: [touch(130)] });
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[1], calls[0]);
});

test('the aggregate asks which membership to move, including when the work is also directly in the parent', async () => {
  const { page, a, b, c, rootFolder, calls } = filingFixture(true);
  await page.onShow();
  await page.openManagement({ currentTarget: { dataset: { id: rootFolder.collection_id } } });
  const workEvent = { currentTarget: { dataset: { key: 'roof-case:2' } } };
  page.startWorkDrag(workEvent);
  assert.equal(page.data.workDragKey, '');
  assert.equal(page.data.workPicker.stage, 'source');
  assert.deepEqual(Array.from(page.data.workPicker.rows, row => row.collection_id).sort(),
    [a.collection_id, b.collection_id, rootFolder.collection_id].sort());
  assert.equal(calls.length, 0);
  await page.pickWorkLocation({ currentTarget: { dataset: { id: a.collection_id } } });
  assert.equal(page.data.managementFilter, a.collection_id);
  assert.deepEqual(Array.from(page.data.workPicker.rows, row => row.collection_id), [c.collection_id]);
  await page.pickWorkLocation({ currentTarget: { dataset: { id: c.collection_id } } });
  assert.deepEqual(calls.map(([id, input]) => [id, input.target_id, input.content_version]), [[a.collection_id, c.collection_id, 2]]);
});

test('going back to all or direct shares only the parent’s available fixed works and an inherited-only parent stays private', async () => {
  const published = { content_id: 'public', content_version: 2, type: 'note', available: true };
  const inherited = { ...published, content_id: 'inherited' };
  const parent = { ...collections[0], items: [published, { ...published, content_id: 'missing', available: false },
    { ...published, content_id: 'draft', content_version: 0 }, { ...published, content_id: 'document', type: 'document' }], aggregate_items: [published, inherited] };
  const child = { ...collections[1], items: [inherited] };
  const { page } = runtime({ getCollection: async id => id === parent.collection_id ? parent : child, mediaURL: () => '' });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [parent, child] });
  const filter = id => page.selectManagementFilter({ currentTarget: { dataset: { id } } });
  const open = () => page.openManagement({ currentTarget: { dataset: { id: parent.collection_id } } });
  await open();
  await filter(child.collection_id);
  for (const scope of ['all', 'direct']) {
    await filter(scope);
    assert.equal(page.data.managementPublishTarget.id, parent.collection_id);
    assert.equal(page.data.managementPublishTarget.count, 1);
  }
  parent.items = [];
  await open();
  assert.equal(page.data.managementPublishTarget.count, 0);
  await page.previewManagedCollection();
  assert.equal(page.data.editing, false);
});

test('a failed or newly withdrawn child cannot publish a previously selected parent or stale preview', async () => {
  const work = { content_id: 'one', content_version: 1, available: true };
  const parent = { ...collections[0], items: [work] };
  const child = { ...collections[1], items: [work] };
  let fail = true;
  const previews = [];
  const { page } = runtime({ getCollection: async id => {
    if (id === parent.collection_id) return parent;
    if (fail) throw new Error('子合集读取失败');
    return child;
  }, previewCollection: async id => { previews.push(id); return { preview_token: 'token', collection: parent }; }, listCandidates: async () => ({ items: [] }), mediaURL: () => '' });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [parent, child] });
  await page.openManagement({ currentTarget: { dataset: { id: parent.collection_id } } });
  const filter = () => page.selectManagementFilter({ currentTarget: { dataset: { id: child.collection_id } } });
  await filter();
  await page.previewManagedCollection();
  assert.deepEqual(previews, []);
  assert.match(page.data.error, /子合集读取失败/);
  fail = false;
  await filter();
  child.status = 'revoked';
  await page.previewManagedCollection();
  assert.deepEqual(previews, []);
  assert.equal(page.data.managementPublishTarget.status, 'revoked');
});

test('dissolving a middle folder explains that its direct folders rise by exactly one level', () => {
  const { page, modals } = runtime({});
  const child = collections[1];
  const grand = { ...child, collection_id: 'third-folder', parent_id: child.collection_id };
  page.setData({ collections: [collections[0], child, grand] });
  page.performDissolve = () => {};
  page.confirmDissolve(child);
  assert.match(modals[0].content, /1 个直属子合集将提升一级/);
  assert.doesNotMatch(modals[0].content, /根级/);
});


test('the detail summary and its child folders show readable counts with archived context', async () => {
  const rootFolder = { ...collections[0], readable_count: 4, total_count: 5, items: [] };
  const child = { ...collections[1], readable_count: 0, total_count: 5, items: [] };
  const target = { collection_id: 'other-root', title: '另一个主合集', owner_id: 'owner-a', revision: 1, parent_id: '', readable_count: 3, total_count: 4, items: [] };
  const { page } = runtime({ getCollection: async id => id === rootFolder.collection_id ? rootFolder : child, mediaURL: () => '' });
  page.visible = true; page.account = 'designer-session'; page.epoch = 1;
  page.setData({ collections: [rootFolder, child, target], ownerChoices: context.owner_choices });
  await page.openManagement({ currentTarget: { dataset: { id: rootFolder.collection_id } } });
  assert.equal(page.data.managementPublishTarget.countLabel, '4篇可读 · 5项归档');
  assert.equal(page.data.managementPublishTarget.readableCount, 4);
  assert.equal(page.data.managementFolderRows[0].count_label, '0篇可读 · 5项归档');
  assert.equal(page.data.workTargets[0].count_label, '0篇可读 · 5项归档');
  page.moveCollection(rootFolder);
  assert.match(page.data.movePickerTargets.find(row => row.id === target.collection_id).description, /3篇可读 · 4项归档/);
  const template = fs.readFileSync(path.join(root, 'pages/projectcollections/projectcollections.wxml'), 'utf8');
  assert.match(template, /\{\{folder\.count_label\}\}/);
  assert.match(template, /\{\{item\.count_label\}\}/);
  assert.match(template, /\{\{managementPublishTarget\.countLabel\}\}/);
  assert.doesNotMatch(template, /total_count\}\}篇/);
});

test('returning to the open directory refreshes deleted notes before showing its earlier contents', async () => {
  const note = { content_id: 'one', content_version: 1, title: '已删除作品' };
  let items = [note];
  const current = () => ({ ...collections[0], items, aggregate_items: items, total_count: items.length });
  const { page } = runtime({ workbenchContext: async () => context, listAllCollections: async () => ({ items: [current()] }),
    getCollection: async () => current(), mediaURL: () => '' });
  await page.onShow();
  await page.openCollection({ currentTarget: { dataset: { id: 'root-a' } } });
  assert.equal(page.data.managementItems.length, 1);
  page.onHide();
  items = [];
  await page.onShow();
  assert.equal(page.data.managing, true);
  assert.equal(page.data.managementItems.length, 0);
  assert.equal(page.data.managementCollection.total_count, 0);
});
