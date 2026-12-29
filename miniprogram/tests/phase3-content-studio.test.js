'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const source = path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.js');
const tick = () => new Promise(resolve => setImmediate(resolve));

test('content pages explicitly register their custom navigation component', () => {
  for (const name of ['contentworkbench', 'contentedit', 'contentwriting', 'contentreader', 'documentpreview', 'nativereferences', 'sharevisits', 'visitdetail']) {
    const config = JSON.parse(fs.readFileSync(path.join(__dirname, '../miniprogram/pages', name, name + '.json'), 'utf8'));
    assert.equal(config.usingComponents && config.usingComponents['navigation-bar'], '/components/navigation-bar/navigation-bar');
  }
});

function runtime(overrides = {}, wxOverrides = {}, timerOverrides = {}) {
  let definition;
  const queries = [], navigations = [];
  let actionSheet;
  const storage = new Map([['token', 'account-a']]);
  const api = Object.assign({
    mySharesContext: async () => ({ can_view: true, owners: ['owner-a'] }),
    workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }),
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
    listContents: async query => { queries.push(query); return { items: [{ content_id: 'article-a', title: '庭院图文', type: 'article', status: 'draft', media: [] }, { content_id: 'video-a', title: '庭院视频', type: 'article', status: 'published', media: [{ kind: 'video', media_id: 'video-asset' }] }, { content_id: 'document-a', title: '庭院方案.pdf', type: 'document', status: 'draft', media: [{ kind: 'document', media_id: 'document-asset' }] }], next_cursor: 'page-2', as_of: '2026-10-27T00:00:00Z', metric_version: 'v1' }; },
    importCapabilities: async () => ({ enabled: true, platforms: [{ platform: 'wechat_article', available: true }] }),
    listImports: async () => ({ items: [] }),
  }, overrides);
  const wx = { getStorageSync: key => storage.get(key), setStorageSync: (key, value) => storage.set(key, value), removeStorageSync: key => storage.delete(key), hideShareMenu() {}, stopPullDownRefresh() {}, navigateTo: value => { navigations.push(value.url); value.success?.(); }, showToast() {}, ...wxOverrides, showActionSheet(options) { actionSheet = options; }, getClipboardData: options => options.success({ data: 'https://mp.weixin.qq.com/s/original' }) };
  vm.runInNewContext(fs.readFileSync(source, 'utf8'), {
    Page: value => { definition = value; }, require: name => {
      if (name === '../../utils/workbench-organization') return require('./workbench-organization-runtime')(wx);
      if (name === '../../utils/tracking/routes') return require('../miniprogram/utils/tracking/routes');
      if (name === '../../utils/asset') return require('../miniprogram/utils/asset');
      if (name === '../../utils/document-customer-share') return require('../miniprogram/utils/document-customer-share');
      return api;
    },
    wx,
    setTimeout, clearTimeout, console, ...timerOverrides,
  });
  const page = Object.assign({}, definition, { data: JSON.parse(JSON.stringify(definition.data)), setData(values, callback) { for (const [key, value] of Object.entries(JSON.parse(JSON.stringify(values)))) { const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.'); let object = this.data; for (const part of parts.slice(0, -1)) object = object[part]; object[parts.at(-1)] = value; } if (callback) callback(); } });
  page.data.authorization = { allowed: true, status: 'active' }; page.data.authorizationLoading = false; page._token = 'account-a';
  return { page, queries, navigations, actionSheet: () => actionSheet };
}

test('content studio searches the authorized catalog and resets cursor snapshots', async () => {
  const { page, queries } = runtime();
  page.onShow(); await tick(); await tick();
  page.setKeyword({ detail: { value: '庭院' } });
  await page.searchContents();
  const query = queries.at(-1);
  assert.equal(query.content_q, '庭院');
  assert.equal(query.cursor, undefined);
  assert.equal(query.as_of, undefined);
  assert.equal(page.data.items.length, 3);
  assert.equal(page.data.searchTerm, '庭院');
});

test('refreshing the note catalog cancels stale batch selections before replacing the list', async () => {
  const { page } = runtime();
  page._visible = true; page._token = 'account-a'; page._epoch = 1;
  page.setData({ organizing: true, selectedNoteIDs: ['removed-note'], selectedNoteCount: 1, context: { enabled: true, can_manage: true, owners: ['owner-a'] } });
  await page.load(true);
  assert.equal(page.data.organizing, false);
  assert.equal(page.data.selectedNoteIDs.length, 0);
  assert.equal(page.data.selectedNoteCount, 0);
});

test('sort requests keep the active filters and discard a late response from the previous order', async () => {
  const calls = [];
  let finishPreviousPage;
  const { page } = runtime({
    listContents: async query => {
      calls.push({ ...query });
      if (query.cursor === 'newest-page-2') return new Promise(resolve => { finishPreviousPage = resolve; });
      if (query.sort === 'page_views') {
        return { items: [{ content_id: 'most-viewed', type: 'video', page_views: 51 }, { content_id: 'less-viewed', type: 'video', page_views: 10 }] };
      }
      return { items: [{ content_id: 'latest', type: 'video' }], next_cursor: 'newest-page-2', as_of: '2026-11-18T02:00:00Z', metric_version: 'v1' };
    },
  });
  page.setData({ category: 'video', searchTerm: '庭院', ownerFilter: 'owner-a' });
  await page.load(true);
  assert.equal(calls[0].sort, 'created_at');
  const previousPage = page.load(false, page._epoch);
  await tick();
  await page.selectSort({ currentTarget: { dataset: { key: 'page_views' } } });
  assert.deepEqual(calls.at(-1), { limit: 20, cards: 1, sort: 'page_views', type: 'video', content_q: '庭院', owner: 'owner-a' });
  finishPreviousPage({ items: [{ content_id: 'stale', type: 'video' }] });
  await previousPage;
  assert.deepEqual(page.data.visibleItems.map(item => [item.content_id, item.view_count]), [['most-viewed', 51], ['less-viewed', 10]]);
  assert.equal(page.data.next_cursor, '');
});

test('filter icon menu closes on selection or dismissal and only changed sort reloads', async () => {
  const { page, queries } = runtime();
  await page.load(true);
  const choose = key => page.selectSort({ currentTarget: { dataset: { key } } });

  page.toggleMoreFilters();
  await choose('created_at');
  assert.equal(page.data.moreFiltersOpen, false);
  assert.equal(queries.length, 1);

  page.toggleMoreFilters();
  await choose('page_views');
  assert.equal(page.data.moreFiltersOpen, false);
  assert.equal(queries.length, 2);
  assert.equal(queries.at(-1).sort, 'page_views');

  page.toggleMoreFilters();
  page.closeMoreFilters();
  assert.equal(page.data.moreFiltersOpen, false);
  assert.equal(page.data.sort, 'page_views');
  assert.equal(queries.length, 2);
});

test('collection grouping shows one heading per collection spanning pages, then ungrouped content', async () => {
  const at = '2026-11-18T02:00:00Z';
  const calls = [];
  const { page } = runtime({ listContents: async query => {
    calls.push({ ...query });
    if (query.cursor) {
      return { items: [
        { content_id: 'a-2', collection_id: 'a', collection_title: '庭院精选' },
        { content_id: 'b-1', collection_id: 'b', collection_title: '庭院精选' },
        { content_id: 'plain' },
      ] };
    }
    return {
      items: [{ content_id: 'a-1', collection_id: 'a', collection_title: '庭院精选' }],
      next_cursor: 'collections-2', as_of: at, metric_version: 'v1',
    };
  }});
  await page.selectSort({ currentTarget: { dataset: { key: 'collection' } } });
  await page.load(false, page._epoch);
  assert.deepEqual(calls.at(-1), { limit: 20, cards: 1, sort: 'collection', cursor: 'collections-2', as_of: at, metric_version: 'v1' });
  assert.deepEqual(page.data.visibleItems.map(item => [item.content_id, item.collection_heading]), [
    ['a-1', '庭院精选'], ['a-2', ''], ['b-1', '庭院精选'], ['plain', '未归入合集'],
  ]);
});

test('expired collection pagination refreshes the current ordering from its first page', async () => {
  const calls = [];
  const { page } = runtime({ listContents: async query => {
    calls.push({ ...query });
    if (query.cursor) throw Object.assign(new Error('合集已更新'), { statusCode: 409 });
    return calls.length === 1
      ? { items: [{ content_id: 'old' }], next_cursor: 'old-cursor' }
      : { items: [{ content_id: 'fresh' }] };
  }});
  await page.selectSort({ currentTarget: { dataset: { key: 'collection' } } });
  await page.load(false, page._epoch);
  assert.deepEqual(calls.map(query => [query.sort, query.cursor]), [
    ['collection', undefined], ['collection', 'old-cursor'], ['collection', undefined],
  ]);
  assert.deepEqual(page.data.visibleItems.map(item => item.content_id), ['fresh']);
  assert.equal(page.data.error, '');
});

test('studio keeps sorting in the search-row filter menu and renders the waterfall cards', () => {
  const template = fs.readFileSync(path.join(path.dirname(source), 'contentworkbench.wxml'), 'utf8');
  const card = fs.readFileSync(path.join(path.dirname(source), 'content-card.wxml'), 'utf8');
  assert.match(template, /bindtap="toggleMoreFilters" aria-label="筛选与排序"[^>]*aria-expanded/);
  assert.match(template, /wx:if="\{\{moreFiltersOpen\}\}"[\s\S]*class="filter-menu"[\s\S]*class="filter-sort-options"[\s\S]*bindtap="selectSort"[^>]*aria-pressed/);
  assert.doesNotMatch(template, /class="sort-row"/);
  assert.match(template, /^<import src="\.\/content-card\.wxml"\s*\/>/);
  assert.match(template, /class="content-waterfall"[\s\S]*<template is="content-card" data="\{\{item: visibleItems\[cardIndex\], sort: sort[^}]*\}\}"/);
  assert.match(template, /wx:if="\{\{item.collection_heading\}\}"/);
  assert.match(card, /style="height: \{\{item.cover_height_rpx\}\}rpx;"/);
  assert.match(card, /src="\{\{item.cover_path\}\}" mode="aspectFill"/);
});

test('workbench thumbnails use the square rendition ratio even when source sizes differ', async () => {
  const { page } = runtime({
    listContents: async () => ({ items: [
      { content_id: 'portrait', presentation: 'video', cover: { media_id: 'a', kind: 'image', width: 720, height: 1280 } },
      { content_id: 'landscape', presentation: 'video', cover: { media_id: 'b', kind: 'image', width: 1280, height: 720 } },
      { content_id: 'legacy', presentation: 'gallery', cover: { media_id: 'c', kind: 'image' } },
      { content_id: 'missing', presentation: 'video' },
    ] }),
  });
  await page.load(true);
  assert.deepEqual(Array.from(page.data.visibleItems, row => row.cover_height_rpx), [337, 337, 337, 337]);
});

test('confirmed workbench access loss clears all private state and invalidates pending requests', async () => {
  let revoked = false;
  const { page } = runtime({ workbenchContext: async () => {
    if (revoked) throw Object.assign(new Error('forbidden'), { statusCode: 403 });
    return { enabled: true, can_manage: true, owners: ['owner-a'] };
  } });
  page.onShow(); await tick(); await tick();
  page.setData({ imports: [{ import_id: 'private-import' }], importURL: 'private-link' });
  revoked = true;
  page.onHide(); page.onShow();
  const epoch = page._epoch;
  await tick(); await tick();
  assert.equal(page.data.denied, true);
  assert.equal(page._loaded, false);
  assert.equal(page.data.context, null);
  for (const key of ['items', 'visibleItems', 'imports']) assert.equal(page.data[key].length, 0, key);
  assert.equal(page.data.importURL, '');
  assert.equal(page.data.hasShareVisitAccess, false);
  assert.ok(page._epoch > epoch, '失权后在途回调立即作废');
});

test('category changes query the full catalog and reset pagination while keeping search and owner', async () => {
  const calls = [];
  const { page } = runtime({ listContents: async query => {
    calls.push({ ...query });
    return { items: query.type ? [{ content_id: query.type + '-remote', type: query.type, media: [] }] : [], next_cursor: 'more', as_of: '2026-11-04T00:00:00Z', metric_version: 'v1' };
  }});
  page.onShow(); await tick(); await tick();
  page.setData({ ownerFilter: 'owner-a', searchTerm: '庭院' });
  await page.selectCategory({ currentTarget: { dataset: { key: 'video' } } });
  assert.equal(calls.at(-1).type, 'video');
  assert.equal(calls.at(-1).owner, 'owner-a');
  assert.equal(calls.at(-1).content_q, '庭院');
  assert.equal(calls.at(-1).cursor, undefined);
  assert.equal(calls.at(-1).as_of, undefined);
  assert.equal(page.data.visibleItems[0].content_id, 'video-remote');
  await page.load(false, page._epoch);
  assert.equal(calls.at(-1).type, 'video');
  assert.equal(calls.at(-1).cursor, 'more');
  assert.equal(calls.at(-1).as_of, '2026-11-04T00:00:00Z');
  await page.selectCategory({ currentTarget: { dataset: { key: 'all' } } });
  assert.equal(calls.at(-1).type, undefined);
  assert.equal(calls.at(-1).cursor, undefined);
});

test('a late category response cannot replace the newly selected catalog', async () => {
  const pending = [];
  const { page } = runtime({ listContents: query => query.type ? new Promise(resolve => pending.push({ type: query.type, resolve })) : Promise.resolve({ items: [] }) });
  page.onShow(); await tick(); await tick();
  const video = page.selectCategory({ currentTarget: { dataset: { key: 'video' } } });
  await tick();
  const note = page.selectCategory({ currentTarget: { dataset: { key: 'note' } } });
  await tick();
  assert.equal(pending.length, 2);
  pending[1].resolve({ items: [{ content_id: 'note-current', type: 'note' }] }); await note;
  pending[0].resolve({ items: [{ content_id: 'video-old', type: 'video' }] }); await video;
  assert.equal(page.data.visibleItems[0].content_id, 'note-current');
});

test('content studio never fetches unrelated project tasks', async () => {
  let projectCalls = 0;
  const { page } = runtime({ listProjectNoteProjects: async () => { projectCalls += 1; return { items: [] }; }});
  page.onShow(); await tick(); await tick();
  page.onHide(); page.onShow(); await tick(); await tick();
  assert.equal(projectCalls, 0);
});

test('disabling the import service keeps content usable without requesting import tasks', async () => {
  let importListCalls = 0;
  const { page } = runtime({
    importCapabilities: async () => ({ enabled: false, reason: '链接导入暂未开通', platforms: [] }),
    listImports: async () => { importListCalls += 1; throw Object.assign(new Error('内容导入服务暂不可用'), { statusCode: 503 }); },
  });
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.importEnabled, false);
  assert.equal(page.data.items[0].content_id, 'article-a');
  assert.equal(page.data.imports.length, 0);
  assert.equal(importListCalls, 0);
});

test('pagination reuses a pending cover download and late covers cannot cross accounts', async () => {
  const calls = [];
  let finishCover;
  const { page } = runtime({
    listContents: async query => ({ items: [{ content_id: query.cursor ? 'article-b' : 'article-a', type: 'article', media: [], cover: { kind: 'image', media_id: query.cursor ? 'cover-b' : 'cover-a' } }], next_cursor: query.cursor ? '' : 'page-2' }),
    downloadWorkbenchCover: id => { calls.push(id); if (id === 'cover-a') return new Promise(resolve => { finishCover = resolve; }); return Promise.resolve('/tmp/b'); },
  });
  page.onShow(); await tick(); await tick();
  await page.load(false, page._epoch); await tick();
  assert.equal(calls.filter(id => id === 'cover-a').length, 1);
  page.onHide();
  finishCover('/tmp/old-account-cover'); await tick();
  assert.equal(page.data.items[0].cover_path, '');
});

test('link import is an explicit view and paste reuses the existing submission form', async () => {
  const { page, navigations } = runtime();
  page.onLoad({ view: 'import' });
  assert.equal(page.data.view, 'import');
  page.onShow(); await tick(); await tick();
  page.pasteImportLink();
  assert.equal(page.data.importURL, 'https://mp.weixin.qq.com/s/original');
  page.openImportView();
  assert.equal(navigations[0], '/pages/contentworkbench/contentworkbench?view=import');
});

test('import view keeps a neutral loading state until capability is known and skips the content catalog', async () => {
  let finishCapability;
  let listCalls = 0;
  const { page } = runtime({
    listContents: async () => { listCalls += 1; return { items: [] }; },
    importCapabilities: () => new Promise(resolve => { finishCapability = resolve; }),
  });
  page.onLoad({ view: 'import' });
  page.onShow();
  await tick(); await tick();
  assert.equal(listCalls, 0, '导入页不应为不可见的内容列表等待');
  assert.equal(page.data.loading, false, '工作台权限确认后应展示稳定的导入页壳');
  assert.equal(page.data.importCapabilityLoading, true);
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(template, /wx:if="\{\{importCapabilityLoading\}\}"[^>]*class="import-gate/);
  finishCapability({ enabled: true, platforms: [{ platform: 'wechat_article', available: true }] });
  await tick(); await tick();
  assert.equal(page.data.importCapabilityLoading, false);
  assert.equal(page.data.importEnabled, true);
});

test('quiet refresh preserves matching cover and share entry while fresh checks run', async () => {
  let contentCalls = 0, coverCalls = 0;
  const { page } = runtime({
    listContents: async () => {
      contentCalls += 1;
      return { items: [{ content_id: 'article-a', version: contentCalls < 3 ? 1 : 2, type: 'article', status: 'draft', media: [], cover: { kind: 'image', media_id: 'cover-a' } }] };
    },
    downloadWorkbenchCover: async id => { coverCalls += 1; return '/tmp/' + id; },
  });
  page.onShow(); await tick(); await tick(); await tick();
  assert.equal(page.data.items[0].cover_path, '/tmp/cover-a');
  assert.equal(page.data.hasShareVisitAccess, true);
  page.onHide();
  assert.equal(page.data.hasShareVisitAccess, true, '隐藏页面不等于失去权限');
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.items[0].cover_path, '/tmp/cover-a', '相同媒体刷新时保留已解码封面');
  assert.equal(coverCalls, 1, '相同媒体不重复下载');
  page.onHide(); page.onShow(); await tick(); await tick(); await tick();
  assert.equal(coverCalls, 2, '内容版本变化后重新解析封面');
});

for (const statusCode of [undefined, 503, 401, 403]) {
  test(`quiet refresh ${statusCode || 'network'} preserves transient UI but clears real lost access`, async () => {
    let failed = false;
    const failure = () => Object.assign(new Error('refresh failed'), { statusCode });
    const { page } = runtime({
      mySharesContext: async () => {
        if (failed) throw failure();
        return { can_view: true, owners: ['owner-a'] };
      },
      listProjectNoteProjects: async () => {
        if (failed) throw failure();
        return { items: [{ project_id: 'project-a', name: '已显示的项目' }] };
      },
    });
    page.onShow(); await tick(); await tick();
    assert.equal(page.data.hasShareVisitAccess, true);
    failed = true;
    page.onHide(); page.onShow(); await tick(); await tick();
    const revoked = statusCode === 401 || statusCode === 403;
    assert.equal(page.data.hasShareVisitAccess, !revoked);
  });
}

test('studio offers real destinations for existing assets and visits', async () => {
  const { page, navigations } = runtime();
  page.onShow(); await tick();
  page.openExistingAssets(); page.openShareVisits();
  assert.deepEqual(navigations, ['/pages/nativereferences/nativereferences', '/pages/sharevisits/sharevisits?tab=shares']);
});

test('studio puts image and video first, keeps import secondary, and moves article and file into more', () => {
  const harness = runtime();
  harness.page.openCreateMenu();
  assert.equal(harness.page.data.createMenuOpen, true);
  assert.equal(harness.page.data.createMoreOpen, false);
  harness.page.chooseCreate({ currentTarget: { dataset: { route: '/pages/contentedit/contentedit?kind=gallery' } } });
  harness.page.openCreateMenu(); harness.page.chooseCreate({ currentTarget: { dataset: { route: '/pages/contentedit/contentedit?kind=video' } } });
  harness.page.openCreateMenu(); harness.page.chooseCreate({ currentTarget: { dataset: { route: '/pages/contentworkbench/contentworkbench?view=import' } } });
  harness.page.openCreateMenu(); harness.page.openMoreCreateMenu();
  assert.equal(harness.page.data.createMoreOpen, true);
  harness.page.chooseCreate({ currentTarget: { dataset: { route: '/pages/contentedit/contentedit?kind=article' } } });
  harness.page.openCreateMenu(); harness.page.openMoreCreateMenu(); harness.page.chooseCreate({ currentTarget: { dataset: { route: '/pages/contentedit/contentedit?action=document' } } });
  assert.deepEqual(harness.navigations, [
    '/pages/contentedit/contentedit?kind=gallery',
    '/pages/contentedit/contentedit?kind=video',
    '/pages/contentworkbench/contentworkbench?view=import',
    '/pages/contentedit/contentedit?kind=article',
    '/pages/contentedit/contentedit?action=document',
  ]);
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  const style = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxss'), 'utf8');
  assert.match(template, /class="create-primary"[\s\S]*图文笔记[\s\S]*视频笔记/);
  assert.match(template, /class="create-row"[^>]*view=import/);
  assert.match(template, /class="create-handle"/);
  assert.match(template, /mini-icon name="image"/);
  assert.match(template, /mini-icon name="video"/);
  assert.match(template, /mini-icon name="link"[\s\S]*导入链接/);
  assert.match(template, /更多类型[\s\S]*文章、文件/);
  assert.match(style, /\.create-primary\s*>\s*button\.create-choice\s*\{[^}]*width:\s*100%[^}]*min-width:\s*0[^}]*box-sizing:\s*border-box/);
});

test('studio fidelity keeps four primary filters and moves article and project notes to the secondary filter', async () => {
  const harness = runtime();
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  const style = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxss'), 'utf8');
  assert.match(template, /variant="workbench"/);
  assert.match(template, />我的内容</);
  assert.match(template, /class="category-tabs primary-categories"[\s\S]*data-key="all"[\s\S]*data-key="gallery"[\s\S]*data-key="video"[\s\S]*data-key="document"/);
  assert.match(template, /class="filter-menu"[\s\S]*class="secondary-categories"[\s\S]*data-key="article"[\s\S]*data-key="note"/);
  assert.doesNotMatch(template, /class="content-labels"|class="content-metrics"/);
  assert.match(style, /\.content-waterfall\s*\{[^}]*display:\s*flex[^}]*align-items:\s*flex-start/);
  assert.match(style, /\.content-cover\s*\{[^}]*width:\s*100%/);
  harness.page.toggleMoreFilters();
  assert.equal(harness.page.data.moreFiltersOpen, true);
  await harness.page.selectCategory({ currentTarget: { dataset: { key: 'note' } } });
  assert.equal(harness.page.data.moreFiltersOpen, false);
});

test('studio trusts presentation and never turns a mixed article into a video row', async () => {
  const seen = [];
  const { page } = runtime({
    listContents: async query => { seen.push(query); return { items: [
      { content_id: 'mixed-article', title: '图文混排', type: 'article', presentation: 'article', media: [{ kind: 'video' }] },
      { content_id: 'gallery-note', title: '图集', type: 'article', presentation: 'gallery', status: 'published', version: 1, media: [] },
    ] }; },
  });
  page.onShow(); await tick(); await tick();
  assert.deepEqual(page.data.items.map(item => item.kind), ['article', 'gallery']);
  assert.equal(page.data.items[1].action_label, '预览');
  assert.equal(page.data.items[1].can_share, true);
  assert.deepEqual(page.data.categories.map(item => item.key), ['all', 'gallery', 'video', 'article', 'note', 'document']);
  await page.selectCategory({ currentTarget: { dataset: { key: 'gallery' } } });
  assert.equal(seen.at(-1).type, 'gallery');
});

test('failed imports can go straight to a truthful manual editor path', () => {
  const harness = runtime();
  harness.page._visible = true; harness.page._token = 'account-a'; harness.page._epoch = 1;
  harness.page.setData({ imports: [{ import_id: 'failed-xhs', platform: 'xiaohongshu', status: 'failed' }] });
  harness.page.manualImport({ currentTarget: { dataset: { id: 'failed-xhs' } } });
  assert.equal(harness.navigations.length, 0);
  assert.deepEqual(Array.from(harness.actionSheet().itemList), ['图文笔记', '视频笔记']);
  harness.actionSheet().success({ tapIndex: 1 });
  assert.deepEqual(harness.navigations, ['/pages/contentedit/contentedit?kind=video&import_id=failed-xhs']);
  harness.page.setData({ imports: [{ import_id: 'known-video', platform: 'xiaohongshu', status: 'blocked', error_code: 'provider_not_configured' }] });
  harness.page.manualImport({ currentTarget: { dataset: { id: 'known-video' } } });
  assert.equal(harness.navigations.at(-1), '/pages/contentedit/contentedit?kind=video&import_id=known-video');
});

test('published rows open their immutable reader while drafts continue in the editor', () => {
  const harness = runtime();
  harness.page.openContent({ currentTarget: { dataset: { id: 'video-a', status: 'published', version: 3 } } });
  harness.page.openContent({ currentTarget: { dataset: { id: 'article-a', status: 'draft', version: 0 } } });
  assert.deepEqual(harness.navigations, [
    '/pages/contentreader/contentreader?content_id=video-a&content_version=3',
    '/pages/contentedit/contentedit?id=article-a',
  ]);
});

test('published articles, galleries and videos preview like the public reader while drafts and links keep their routes', async () => {
  const { page, navigations, actionSheet } = runtime({
    listContents: async () => ({ items: [
      { content_id: 'video-a', presentation: 'video', status: 'published', version: 3 },
      { content_id: 'video-b', presentation: 'video', status: 'draft' },
      { content_id: 'video-c', presentation: 'video', status: 'published', version: 2, read_only: true },
      { content_id: 'gallery-a', presentation: 'gallery', status: 'published', version: 4 },
      { content_id: 'article-a', type: 'article', status: 'published', version: 5 },
    ] }),
  });
  page.onShow(); await tick();
  const [published, draft, readOnly, gallery, article] = page.data.items;
  assert.equal(published.can_preview, true);
  assert.equal(draft.can_preview, false);
  assert.equal(readOnly.can_preview, false);
  assert.equal(gallery.can_preview, true);
  assert.equal(article.can_preview, true);
  const template = fs.readFileSync(path.join(path.dirname(source), 'content-card.wxml'), 'utf8');
  assert.match(template, /catchtap="openPublishedShare"[^>]*>分享<\/button>/);
  const event = id => ({ currentTarget: { dataset: { id } } });
  page.openPublishedShare(event('video-b'));
  page.openPublishedShare(event('video-c'));
  page.openContent({ currentTarget: { dataset: { id: 'video-a', status: 'published', version: 3 } } });
  page.openContent({ currentTarget: { dataset: { id: 'gallery-a', status: 'published', version: 4 } } });
  page.openContent({ currentTarget: { dataset: { id: 'article-a', status: 'published', version: 5 } } });
  page.openContent({ currentTarget: { dataset: { id: 'video-b', status: 'draft', version: 0 } } });
  page.openContent({ currentTarget: { dataset: { id: 'video-a', status: 'published', version: 4 } } });
  page.openContent({ currentTarget: { dataset: { id: 'video-c', status: 'published', version: 2 } } });
  assert.deepEqual(navigations, [
    '/pages/contentreader/contentreader?workbench_preview=1&content_id=video-a&content_version=3',
    '/pages/contentreader/contentreader?workbench_preview=1&content_id=gallery-a&content_version=4',
    '/pages/contentreader/contentreader?workbench_preview=1&content_id=article-a&content_version=5',
    '/pages/contentedit/contentedit?id=video-b',
    '/pages/contentreader/contentreader?content_id=video-a&content_version=4',
    '/pages/contentreader/contentreader?content_id=video-c&content_version=2',
  ]);
  page.openPublishedShare(event('gallery-a'));
  assert.equal(navigations.at(-1), '/pages/contentreader/contentreader?content_id=gallery-a&content_version=4');
  page.openContentMore(event('video-a'));
  const share = actionSheet();
  share.success({ tapIndex: share.itemList.indexOf('分享') });
  assert.equal(navigations.at(-1), '/pages/contentreader/contentreader?content_id=video-a&content_version=3');
  page.setData({ 'context.can_manage': false });
  page.openContent({ currentTarget: { dataset: { id: 'video-a', status: 'published', version: 3 } } });
  assert.equal(navigations.at(-1), '/pages/contentreader/contentreader?content_id=video-a&content_version=3');
});

test('document rows open the private inline preview and label the action truthfully', async () => {
  const harness = runtime();
  harness.page.onShow(); await tick(); await tick();
  const document = harness.page.data.items.find(item => item.content_id === 'document-a');
  assert.equal(document.action_label, '预览文档');
  harness.page.openContent({ currentTarget: { dataset: { id: 'document-a', kind: 'document', status: 'draft', version: 0 } } });
  assert.equal(harness.navigations.at(-1), '/pages/documentpreview/documentpreview?id=document-a');
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(template, /data-kind="\{\{item\.kind\}\}"/);
});

test('opening a document starts its protected first-page prefetch before navigation', () => {
  const calls = [];
  const harness = runtime({
    getDocumentFirstPage: async () => ({ localPath: '/tmp/document-first-page.jpg' }),
    start: (id, loader) => calls.push([id, typeof loader]),
  });
  harness.page.openContent({ currentTarget: { dataset: { id: 'document-a', kind: 'document' } } });
  assert.deepEqual(calls, [['document-a', 'function']]);
  assert.equal(harness.navigations.at(-1), '/pages/documentpreview/documentpreview?id=document-a');
});

test('published content keeps its more-menu edit action and scopes the direct action to video', () => {
  const harness = runtime();
  harness.page._visible = true; harness.page._token = 'account-a'; harness.page._epoch = 1;
  harness.page.setData({ items: [{ content_id: 'published-a', status: 'published', revision: 4 }] });
  harness.page.openContentMore({ currentTarget: { dataset: { id: 'published-a' } } });
  assert.deepEqual(Array.from(harness.actionSheet().itemList), ['编辑内容', '删除内容']);
  harness.actionSheet().success({ tapIndex: 0 });
  assert.deepEqual(harness.navigations, ['/pages/contentedit/contentedit?id=published-a']);
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/content-card.wxml'), 'utf8');
  assert.match(template, /catchtap="openContentMore"/);
  assert.match(template, /wx:if="\{\{item\.can_edit_published_video\}\}"[^>]*catchtap="editPublishedVideo"[^>]*>编辑<\/button>/);
});

test('legacy snapshots open the allowed source page and never send snapshot IDs into the editor', async () => {
  const snapshots = [
    ['legacy:ca57ffbb:2', 'pages/aitooldetail/aitooldetail', 'id=2'],
    ['legacy:d7394f5b:2', 'pages/aitoolworkbench/aitoolworkbench', 'id=2'],
    ['legacy:82777fbb:425', 'pages/templatesquaredetails/templatesquaredetails', 'id=425'],
  ];
  const notices = [];
  const { page, navigations } = runtime({ listContents: async () => ({ items: snapshots.map(([id, route]) => ({
    content_id: id, route_key: route, status: 'published', version: 1, read_only: true,
  })) }) }, { showToast: value => notices.push(value.title) });
  await page.load(true);
  for (const [id, route] of snapshots) {
    page.openContent({ currentTarget: { dataset: { id, readOnly: true, route, status: 'published', version: 1 } } });
  }
  page.openContent({ currentTarget: { dataset: { id: snapshots[0][0], readOnly: true, route: snapshots[2][1] } } });
  page.openContent({ currentTarget: { dataset: { id: 'legacy:abcdef:1', readOnly: true, route: 'pages/login/login' } } });
  assert.deepEqual(navigations, snapshots.map(([, route, query]) => '/' + route + '?' + query));
  assert.deepEqual(notices, ['原内容已不可用', '原内容已不可用']);
  assert.equal(page.data.items[0].action_label, '查看原内容');
});

test('native video and gallery covers with stored media URLs still load through authorized thumbnails', async () => {
  const image = media_id => ({ kind: 'image', media_id, url: '/api/v1/miniprogram/tracking/media/' + media_id });
  const downloads = [];
  const pending = new Map();
  const { page } = runtime({
    listContents: async () => ({ items: [
      { content_id: 'video', presentation: 'video', cover: image('poster') },
      { content_id: 'gallery', presentation: 'gallery', media: [image('first-photo')] },
    ] }),
    downloadWorkbenchCover: id => {
      downloads.push(id);
      return new Promise(resolve => pending.set(id, resolve));
    },
  });
  await page.load(true);
  await tick();
  assert.deepEqual(downloads, ['poster', 'first-photo']);
  assert.deepEqual(Array.from(page.data.items, row => row.cover_path), ['', '']);
  pending.get('poster')('/tmp/video-thumbnail.jpg');
  pending.get('first-photo')('/tmp/gallery-thumbnail.jpg');
  await tick();
  assert.deepEqual(Array.from(page.data.visibleItems, row => row.cover_path), [
    '/tmp/video-thumbnail.jpg', '/tmp/gallery-thumbnail.jpg',
  ]);
});

test('legacy covers and PDF first pages use only bounded list renditions', async () => {
  const calls = [];
  const cover = url => ({ kind: 'image', media_id: 'legacy:ca57ffbb:2:cover', url });
  const { page } = runtime({
    listContents: async () => ({ items: [
      { content_id: 'legacy:ca57ffbb:2', title: '户型填色', read_only: true, type: 'ai_tool', cover: cover('https://static.jiadilingguang.com/tool.jpg') },
      { content_id: 'legacy:ca57ffbb:3', title: '另一工具', read_only: true, type: 'ai_tool', cover: cover('//untrusted.invalid/file') },
      { content_id: 'private-doc', title: 'jiadi_A5_print', type: 'document', media: [{ kind: 'document', media_id: 'original-pdf', mime: 'application/pdf' }] },
      { content_id: 'no-image', title: '旧视频', presentation: 'video' },
    ] }),
    downloadDocumentPreviewPage: async (id, page, rendition) => { calls.push(['document', id, page, rendition]); return '/tmp/pdf-first-page'; },
    downloadWorkbenchCover: id => { calls.push(['cover', id]); return '/tmp/image'; },
  });
  await page.load(true);
  await tick();
  const [legacy, invalid, document, video] = page.data.items;
  assert.deepEqual(calls, [['document', 'private-doc', 1, 'thumb']]);
  assert.equal(legacy.cover_path, 'https://static.jiadilingguang.com/tool.jpg?imageView2/2/w/480/format/jpg/q/74');
  assert.equal(invalid.cover_path, '');
  assert.equal(document.cover_path, '/tmp/pdf-first-page');
  assert.equal(document.preview_label, 'PDF');
  assert.equal(video.preview_label, '视频笔记');
  page.onCoverError({ currentTarget: { dataset: { id: document.content_id, path: document.cover_path } } });
  assert.equal(page.data.items[2].cover_path, '');
  const template = fs.readFileSync(path.join(path.dirname(source), 'content-card.wxml'), 'utf8');
  assert.match(template, /cover-preview-title[^>]*>\{\{item.title/);
  assert.doesNotMatch(template, /封面暂不可用/);
});

test('studio template removes duplicate create and unavailable note controls', () => {
  const template = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.equal((template.match(/bindtap="openCreateMenu"/g) || []).length, 1);
  assert.doesNotMatch(template, /上传资料|项目笔记协作尚未开通|已有生成记录、模板与作品可直接选用/);
  assert.match(template, /bindtap="openExistingAssets"/);
  assert.doesNotMatch(template, /class="active-projects"|仅筛选已加载内容/);
});

test('content pages use one clear title and hide unavailable writing actions', () => {
  const writing = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentwriting/contentwriting.wxml'), 'utf8');
  const writingStyle = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentwriting/contentwriting.wxss'), 'utf8');
  const references = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/nativereferences/nativereferences.wxml'), 'utf8');
  const referenceSource = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/nativereferences/nativereferences.js'), 'utf8');
  const workbench = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  const editor = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentedit/contentedit.wxml'), 'utf8');
  const workbenchConfig = JSON.parse(fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.json'), 'utf8'));
  assert.match(writing, /<navigation-bar title="AI辅助"/);
  assert.doesNotMatch(writing, />[^<]*(?:文案辅助|AI文案)[^<]*</);
  assert.doesNotMatch(writing, /AI内容策划|title="甲第灵光"/);
  assert.match(writing, /wx:if="{{result}}" class="writing-panel refine-panel"/);
  assert.match(writing, /<block wx:elif="{{result}}">[\s\S]*?<button class="primary" bindtap="saveToDraft"/);
  assert.match(writing, /bindtap="quickGenerate"/);
  assert.match(writing, /bindtap="generateWriting"[^>]*/); // 深聊入口保留
  assert.match(writingStyle, /\.writing-footer\s*\{[^}]*position:\s*sticky/s);
  assert.match(references, /<navigation-bar title="{{navigationTitle}}"/);
  assert.match(references, /bindtap="selectLibraryTab"/);
  assert.match(references, /class="media-thumb/);
  assert.match(references, /{{item\.meta_label}}/);
  assert.match(referenceSource, /downloadWorkbenchCover/);
  assert.doesNotMatch(references, /保存已发布的固定版本|仅展示当前授权范围/);
  assert.match(workbench, /wx:if="{{context\.owner_choices\.length > 1}}"/);
  assert.match(workbench, /class="workspace-tabs"/);
  assert.match(workbench, /bindtap="openCollections"/);
  assert.match(workbench, /bindtap="openExistingAssets"/);
  assert.match(workbench, /bindtap="openCreateMenu"/);
  assert.match(workbench, /range-key="display_name"/);
  assert.doesNotMatch(workbench, />{{importOwner \|\| '请选择'}}/);
  assert.match(editor, /range="{{context\.owner_choices}}" range-key="display_name"/);
  assert.doesNotMatch(editor, /{{owner_id \|\| '请选择'}}/);
  assert.equal(workbenchConfig.navigationBarTitleText, '内容创作');
});

test('switching owner reloads the selected catalog from its first page', async () => {
  const { page, queries } = runtime({ workbenchContext: async () => ({ enabled: true, can_manage: true, owner_choices: [{ owner_id: 'owner-a' }, { owner_id: 'owner-b' }] }) });
  page.onShow(); await tick(); await tick();
  await page.selectOwnerTab({ currentTarget: { dataset: { owner: 'owner-b' } } });
  await tick();
  assert.equal(queries.at(-1).owner, 'owner-b');
  assert.equal(queries.at(-1).cursor, undefined);
  assert.equal(page.data.items.length, 3);
});

test('an imported cover preserves the complete native list and searchable rows', async () => {
  const { page } = runtime({ downloadWorkbenchCover: async () => '/tmp/imported-cover' });
  page._token = 'account-a';
  page._visible = true;
  page._epoch = 1;
  const rows = [
    { content_id: 'plain', title: '普通内容', version: 0 },
    { content_id: 'imported', title: '导入视频', version: 0, cover: { kind: 'image', media_id: 'cover' } },
  ];
  page.setData({ items: rows, visibleItems: rows, category: 'all', keyword: '' });
  const setData = page.setData.bind(page);
  page.setData = (patch, callback) => {
    // Native wx.setData reserves brackets for array indices. The old fixture
    // accepted dotted numbers, masking the real simulator's array replacement.
    for (const key of Object.keys(patch)) {
      if (/^(items|visibleItems)\.\d+\./.test(key)) throw Error('unsupported native array data path');
    }
    return setData(patch, callback);
  };
  await page.loadCovers(1, rows);
  assert.equal(Array.isArray(page.data.items), true);
  assert.equal(page.data.items.length, 2);
  assert.equal(page.data.visibleItems.length, 2);
  assert.equal(page.data.items[1].cover_path, '/tmp/imported-cover');
  assert.equal(page.data.items[0].content_id, 'plain');
});

test('historical galleries request a thumbnail of their first displayed image and documents stay placeholders', async () => {
  const downloads = [];
  const images = [{ kind: 'image', media_id: 'second-image' }, { kind: 'image', media_id: 'first-image' }];
  const { page } = runtime({
    listContents: async () => ({ items: [
      { content_id: 'legacy', presentation: 'gallery', media: images,
        body: JSON.stringify({ blocks: [{ kind: 'image', media_id: 'first-image' }] }) },
      { content_id: 'explicit', presentation: 'video', cover: images[0], media: [{ kind: 'video', media_id: 'video' }] },
      { content_id: 'private-doc', type: 'document', media: images },
    ] }),
    downloadWorkbenchCover: async id => { downloads.push(id); return '/tmp/' + id; },
    downloadWorkbenchMedia: () => { throw Error('列表不应下载原图'); },
  });
  page.onShow(); await tick(); await tick();
  assert.deepEqual(downloads, ['first-image', 'second-image']);
  assert.equal(page.data.items[0].cover_path, '/tmp/first-image');
  assert.equal(page.data.items[2].cover_path, '');
});

test('a failed custom cover uses the first picture in the article instead of the title preview', async () => {
  const inline = ['second', 'first'].map(media_id => ({ kind: 'image', media_id }));
  const calls = [];
  const { page } = runtime({
    listContents: async () => ({ items: [{
      content_id: 'article', type: 'article', body_format: 'article_v2', media: inline,
      cover: { kind: 'image', media_id: 'custom' },
      body: JSON.stringify({ blocks: [{ kind: 'image', media_id: 'first' }] }),
    }] }),
    downloadWorkbenchCover: async id => {
      calls.push(id);
      if (id === 'custom') throw new Error('unavailable');
      return '/tmp/' + id;
    },
  });
  await page.load(true);
  await tick();
  assert.deepEqual(calls, ['custom', 'first']);
  assert.equal(page.data.items[0].cover_path, '/tmp/first');
});

test('reusing an existing document opens authorized documents instead of uploading a duplicate', async () => {
  const harness = runtime();
  harness.page.onShow(); await tick(); await tick();
  harness.page.setData({ category: 'video', keyword: '别墅', searchTerm: '别墅', createMenuOpen: true, ownerFilter: 'owner-a' });
  await harness.page.selectExistingDocument();
  assert.equal(harness.queries.at(-1).type, 'document');
  assert.equal(harness.queries.at(-1).owner, 'owner-a');
  assert.ok(!harness.queries.at(-1).content_q);
  assert.equal(harness.page.data.createMenuOpen, false);
});

test('native viewport observation prioritizes visible covers and disconnects when hidden', async () => {
  const calls = [];
  let observed, disconnected = false;
  const template = fs.readFileSync(path.join(path.dirname(source), 'content-card.wxml'), 'utf8');
  const card = template.match(/<view class="([^"]+)"[^>]*bindtap="openContent"/);
  assert.ok(card);
  const observer = {
    relativeToViewport() { return observer; },
    observe(selector, callback) {
      if (card[1].split(' ').includes(selector.slice(1))) observed = callback;
    },
    disconnect() { disconnected = true; },
  };
  const { page } = runtime({
    listContents: async () => ({ items: [1, 2, 3].map(id => ({
      content_id: 'c' + id, type: 'article', cover: { media_id: 'photo' + id, kind: 'image' },
    })) }),
    downloadWorkbenchCover: async id => { calls.push(id); return '/tmp/' + id; },
  }, { createIntersectionObserver: () => observer });
  page.onShow(); await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3'], '首屏实际封面立即进入两工作线队列');
  assert.equal(typeof observed, 'function');
  observed({ dataset: { id: 'c3' }, intersectionRatio: 0.3 });
  observed({ dataset: { id: 'c2' }, intersectionRatio: 0 });
  await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3']);
  page.onHide();
  observed({ dataset: { id: 'c1' }, intersectionRatio: 1 });
  await tick();
  assert.equal(disconnected, true);
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3']);
});

test('covers in the first four visible cards queue immediately and later covers remain viewport-lazy', async () => {
  const calls = [];
  let observed, fallback;
  const observer = {
    relativeToViewport() { return observer; },
    observe(selector, callback) { observed = callback; },
    disconnect() {},
  };
  const { page } = runtime({
    listContents: async () => ({ items: [1, 2, 3, 4, 5, 6].map(id => ({
      content_id: 'c' + id, presentation: 'video', cover: { media_id: 'photo' + id, kind: 'image' },
    })) }),
    downloadWorkbenchCover: async id => { calls.push(id); return '/tmp/' + id; },
  }, { createIntersectionObserver: () => observer }, {
    setTimeout(callback) { fallback = callback; return 1; },
    clearTimeout() { fallback = undefined; },
  });
  page.onShow(); await tick(); await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3', 'photo4']);
  assert.equal(fallback, undefined);
  observed({ dataset: { id: 'c1' }, intersectionRatio: 0 });
  observed({ dataset: { id: 'c2' }, intersectionRatio: 1 });
  await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3', 'photo4']);
  observed({ dataset: { id: 'c1' }, intersectionRatio: 1 });
  observed({ dataset: { id: 'c6' }, intersectionRatio: 1 });
  await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3', 'photo4', 'photo6']);
});

test('an older observer without dataset falls back once through the same two-worker cover queue', async () => {
  const calls = [];
  let observed, disconnected = 0;
  const observer = { relativeToViewport() { return observer; }, observe(_selector, callback) { observed = callback; }, disconnect() { disconnected += 1; } };
  const { page } = runtime({
    listContents: async () => ({ items: [1, 2, 3, 4, 5].map(id => ({ content_id: 'c' + id, type: 'article', cover: { media_id: 'photo' + id, kind: 'image' } })) }),
    downloadWorkbenchCover: async id => { calls.push(id); return '/tmp/' + id; },
  }, { createIntersectionObserver: () => observer });
  page.onShow(); await tick(); await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3', 'photo4']);
  observed({ intersectionRatio: 1 });
  await tick(); await tick();
  assert.deepEqual(calls, ['photo1', 'photo2', 'photo3', 'photo4', 'photo5']);
  assert.equal(disconnected, 1);
});

test('legacy video preview cover retries pending generation without occupying ordinary cover workers', async () => {
  const ordinary = [], preview = [], timers = [];
  const cancelled = [];
  const { page } = runtime({
    listContents: async query => query.cursor ? { items: [] } : ({ next_cursor: 'page-2', items: [
      { content_id: 'legacy-video', presentation: 'video', version: 2, media: [{ kind: 'video', media_id: 'video-one' }] },
      ...[1, 2, 3, 4].map(id => ({ content_id: 'image-' + id, type: 'article', cover: { kind: 'image', media_id: 'photo-' + id } })),
    ] }),
    downloadWorkbenchCover: async id => { ordinary.push(id); return '/tmp/' + id; },
    downloadWorkbenchContentPreviewCover: async (id, version, defer) => {
      preview.push([id, version, defer]);
      return preview.length < 3 ? { state: 'pending', retryAfterMs: 1000 } : { state: 'ready', path: '/tmp/legacy.jpg' };
    },
  }, { createIntersectionObserver: () => ({ relativeToViewport() { return this; }, observe() {}, disconnect() {} }) }, {
    setTimeout(callback, delay) { timers.push({ callback, delay }); return timers.length; },
    clearTimeout(timer) { cancelled.push(timer); },
  });
  page.onShow(); await tick(); await tick();
  assert.deepEqual(ordinary, ['photo-1', 'photo-2', 'photo-3'], '旧视频等待生成时普通封面继续下载');
  assert.deepEqual(preview, [['legacy-video', 2, true]]);
  assert.equal(timers[0].delay, 1000);
  await page.load(false);
  assert.deepEqual(cancelled, [], '重建列表观察器时保留同一批次的封面重试');
  timers.shift().callback(); await tick();
  assert.equal(timers[0].delay, 2000);
  timers.shift().callback(); await tick();
  assert.equal(page.data.items[0].cover_path, '/tmp/legacy.jpg');
});

test('quick actions open a published share or create one isolated copy from the authorized version', async () => {
  const original = {
    content_id: 'published-a', status: 'published', revision: 4, version: 2, kind: 'gallery',
    owner_id: 'owner-a', title: '庭院改造', body_format: 'article_v2', rights: 'own',
    body: '{"schema":1,"presentation":"gallery","blocks":[{"kind":"image","media_id":"image-a"}]}',
    cover: { media_id: 'cover-a' }, media: [{ media_id: 'image-a' }], tags: ['庭院'], page_views: 50, pinned: true,
  };
  const saves = [], versionReads = [];
  let finish;
  const { page, navigations, actionSheet } = runtime({
    getContent: async () => original,
    getManagedContentVersion: async (id, version) => { versionReads.push([id, version]); return original; },
    mutationKey: prefix => prefix + '-operation',
    saveContent: input => { saves.push(input); return new Promise(resolve => { finish = resolve; }); },
  });
  page._visible = true; page._token = 'account-a'; page._epoch = 1;
  page.setData({ context: { can_manage: true }, items: [original] });
  const event = { currentTarget: { dataset: { id: original.content_id } } };
  page.openContentMore(event);
  const options = actionSheet();
  const labels = Array.from(options.itemList);
  assert.deepEqual(labels, ['编辑内容', '分享', '创建副本', '加入合集', '删除内容']);
  options.success({ tapIndex: 1 });
  assert.equal(navigations.at(-1), '/pages/contentreader/contentreader?content_id=published-a&content_version=2');
  options.success({ tapIndex: 3 });
  assert.equal(page.data.organizationVisible, true);
  assert.equal(page.data.organizationMode, 'membership');
  assert.deepEqual(Array.from(page.data.organizationItems, item => [item.content_id, item.content_version]), [['published-a', 2]]);
  options.success({ tapIndex: 2 });
  options.success({ tapIndex: 2 });
  await tick();
  assert.equal(saves.length, 1);
  assert.deepEqual(versionReads, [['published-a', 2]]);
  assert.equal(saves[0].title, '庭院改造（副本）');
  assert.equal(saves[0].owner_id, 'owner-a');
  assert.deepEqual(Array.from(saves[0].media_ids), ['image-a']);
  assert.equal(saves[0].cover_media_id, 'cover-a');
  assert.equal(saves[0].idempotency_key, 'duplicate-content-operation');
  assert.equal(saves[0].page_views, undefined);
  assert.equal(saves[0].pinned, undefined);
  finish({ content_id: 'copied-a' });
  await tick();
  assert.equal(navigations.at(-1), '/pages/contentedit/contentedit?id=copied-a');
  assert.equal(original.page_views, 50);
});

test('copy respects access and reuses the operation after an uncertain create response', async () => {
  const original = {
    content_id: 'draft-a', status: 'draft', revision: 1, version: 0, kind: 'video',
    owner_id: 'owner-a', rights: 'authorized', title: '本地视频', body_format: 'article_v2',
    body: '{"schema":1,"presentation":"video","blocks":[{"kind":"video","media_id":"video-a"}]}',
    media: [{ media_id: 'video-a' }],
  };
  let sourceOwner = 'someone-else', operations = 0;
  const keys = [];
  const { page } = runtime({
    mutationKey: () => 'copy-operation-' + ++operations,
    getContent: async () => ({ ...original, owner_id: sourceOwner }),
    saveContent: async input => {
      keys.push(input.idempotency_key);
      if (keys.length === 1) throw new Error('network timeout');
      return { content_id: 'video-copy' };
    },
  });
  page._visible = true; page._token = 'account-a'; page._epoch = 1;
  page.setData({ context: { can_manage: true }, items: [original] });
  await page.duplicateContent(original, 1);
  assert.equal(keys.length, 0);
  sourceOwner = 'owner-a';
  await page.duplicateContent(original, 1);
  await page.duplicateContent(original, 1);
  assert.equal(keys.length, 2);
  assert.equal(keys[0], keys[1]);
});

test('uncertain copy keys survive another source and reopening the workbench', async () => {
  const item = id => ({
    content_id: id, status: 'draft', revision: 1, version: 0, kind: 'gallery', owner_id: 'owner-a',
    rights: 'own', title: id, body_format: 'article_v2',
    body: '{"schema":1,"presentation":"gallery","blocks":[{"kind":"paragraph","text":"正文"}]}',
  });
  const operationKeys = [];
  let sequence = 0;
  const storage = new Map([['token', 'account-a'], ['userInfo', { id: 7 }]]);
  const open = () => {
    const { page } = runtime({
      getContent: async id => item(id),
      mutationKey: prefix => prefix + '-' + ++sequence,
      saveContent: async draft => {
        operationKeys.push(draft.idempotency_key);
        if (operationKeys.length === 1) throw new Error('响应丢失');
        return { content_id: 'copy-' + draft.title };
      },
    }, {
      getStorageSync: key => storage.get(key),
      setStorageSync: (key, value) => storage.set(key, value),
      removeStorageSync: key => storage.delete(key),
    });
    page._visible = true; page._token = 'account-a'; page._epoch = 1;
    page.setData({ context: { can_manage: true } });
    return page;
  };
  const page = open();
  await page.duplicateContent(item('A'), 1);
  await page.duplicateContent(item('B'), 1);
  await open().duplicateContent(item('A'), 1);
  assert.equal(operationKeys.length, 3);
  assert.equal(operationKeys[0], operationKeys[2]);
  assert.notEqual(operationKeys[0], operationKeys[1]);
  assert.equal(storage.size, 2);
});

test('copy survives a page refresh in flight or a failed editor navigation', async () => {
  const item = {
    content_id: 'source-a', status: 'draft', revision: 1, version: 0, kind: 'gallery', owner_id: 'owner-a',
    rights: 'own', title: '庭院改造', body_format: 'article_v2', body: '{"schema":1,"presentation":"gallery","blocks":[]}',
  };
  const keys = [];
  let finish, sequence = 0, failNavigation = true;
  const { page } = runtime({
    getContent: async () => item,
    mutationKey: () => 'key-' + ++sequence,
    saveContent: async draft => {
      keys.push(draft.idempotency_key);
      if (keys.length === 1) return new Promise(resolve => { finish = resolve; });
      return { content_id: 'copy-a' };
    },
  }, { navigateTo: options => failNavigation ? options.fail() : options.success() });
  page._visible = true; page._token = 'account-a'; page._epoch = 1;
  page.setData({ context: { can_manage: true } });
  const pending = page.duplicateContent(item, 1);
  await tick();
  page._epoch = 2;
  finish({ content_id: 'copy-a' });
  await pending;
  await page.duplicateContent(item, 2);
  failNavigation = false;
  await page.duplicateContent(item, 2);
  await page.duplicateContent(item, 2);
  assert.deepEqual(keys, ['key-1', 'key-1', 'key-1', 'key-2']);
});

test('private documents preview from the card and share via a customer card only', async () => {
  const document = { content_id: 'document-a', title: '庭院方案', owner_id: 'owner-a', type: 'document', status: 'draft', revision: 4, version: 0, body: '{"schema":1,"media_id":"document-asset"}', body_format: 'document_v1', rights: 'own', media: [{ kind: 'document', media_id: 'document-asset', title: '原始方案.pdf', mime: 'application/pdf' }] };
  const calls = [];
  const harness = runtime({
    listContents: async () => ({ items: [document] }),
    getContent: async () => document,
    saveContent: async (draft, id) => { calls.push(['save', id, draft]); return { ...document, title: draft.title, revision: 5 }; },
  }, {
    showModal(options) { assert.equal(options.title, '重命名文档'); assert.equal(options.editable, true); assert.equal(options.content, document.title); options.success({ confirm: true, content: '  庭院方案修订  ' }); },
  });
  await harness.page.load(true);
  const event = { currentTarget: { dataset: { id: document.content_id } } };
  harness.page.openContentMore(event);
  assert.deepEqual(Array.from(harness.actionSheet().itemList), ['重命名', '分享给客户', '加入合集', '删除内容']);
  const choose = label => {
    const sheet = harness.actionSheet();
    const tapIndex = sheet.itemList.indexOf(label);
    assert.ok(tapIndex >= 0, `Missing document menu action: ${label}`);
    sheet.success({ tapIndex });
  };
  choose('重命名');
  await tick();
  assert.equal(calls[0][0], 'save');
  assert.equal(calls[0][1], 'document-a');
  assert.equal(calls[0][2].title, '庭院方案修订');
  assert.equal(calls[0][2].expected_revision, 4);
  assert.equal(calls[0][2].body, document.body);
  assert.deepEqual(Array.from(calls[0][2].media_ids), ['document-asset']);
  assert.equal(harness.page.data.items[0].title, '庭院方案修订');
  document.title = '庭院方案修订'; document.revision = 5;
  harness.page.openContent({ currentTarget: { dataset: { id: document.content_id, kind: 'document' } } });
  assert.equal(harness.navigations.at(-1), '/pages/documentpreview/documentpreview?id=document-a');
  assert.equal(calls.length, 1, 'opening the preview must not download or forward the original');
  harness.page.openContentMore(event);
  choose('加入合集');
  assert.equal(harness.page.data.organizationVisible, true);
  assert.deepEqual(Array.from(harness.page.data.organizationItems, item => [item.content_id, item.content_version]), [['document-a', 0]]);

  harness.page.openContentMore(event);
  harness.page.setData({ 'items[0].read_only': true, organizationVisible: false });
  choose('加入合集');
  assert.equal(harness.page.data.organizationVisible, false);
});

test('document customer sharing requires explicit publication, then reuses the published reader card and can be revoked', async () => {
  let current = { content_id: 'document-a', title: '预算书', owner_id: 'owner-a', type: 'document', body_format: 'document_v1',
    body: '{"schema":1,"media_id":"document-asset"}', rights: 'own', status: 'draft', revision: 4, version: 0,
    media: [{ kind: 'document', media_id: 'document-asset' }] };
  const calls = [], dialogs = [];
  const harness = runtime({
    listContents: async () => ({ items: [current] }),
    getContent: async () => { calls.push('get'); return current; },
    previewContent: async (_id, revision) => { calls.push(['preview', revision]); return { preview_token: 'preview-document' }; },
    mutationKey: prefix => prefix + '-key',
    publishContent: async (_id, revision, token) => {
      calls.push(['publish', revision, token]);
      current = { ...current, status: 'published', revision: 5, version: 1 };
      return { content: current };
    },
    revokeContent: async (_id, revision, reason) => {
      calls.push(['revoke', revision, reason]);
      current = { ...current, status: 'revoked', revision: 6 };
      return current;
    },
  }, {
    showModal(options) { dialogs.push(options); },
  });
  harness.page._visible = true; harness.page._token = 'account-a'; harness.page._epoch = 1;
  harness.page.setData({ context: { can_manage: true } });
  await harness.page.load(true, 1);
  const draft = harness.page.data.items[0];
  const pending = harness.page.shareDocumentWithCustomer(draft, 1);
  assert.match(dialogs[0].content, /小程序卡片.*分页阅读/);
  assert.deepEqual(calls, [], '取消或确认之前不得公开文档');
  dialogs[0].success({ confirm: true });
  await pending;
  assert.deepEqual(calls, ['get', ['preview', 4], ['publish', 4, 'preview-document']]);
  assert.equal(harness.navigations.at(-1), '/pages/contentreader/contentreader?content_id=document-a&content_version=1');
  assert.equal(harness.page.data.items[0].status, 'published');
  harness.page.openContentMore({ currentTarget: { dataset: { id: 'document-a' } } });
  assert.deepEqual(Array.from(harness.actionSheet().itemList), ['重命名', '分享给客户', '加入合集', '撤回客户访问', '删除内容']);

  await harness.page.shareDocumentWithCustomer(harness.page.data.items[0], 1);
  assert.deepEqual(calls.slice(3), ['get']);
  assert.equal(dialogs.length, 1, '已发布文档直接复用稳定版本');

  harness.page.confirmDocumentRevoke(harness.page.data.items[0], 1);
  assert.match(dialogs[1].content, /已经发出的文档卡片/);
  dialogs[1].success({ confirm: true, content: '资料更新' });
  await tick();
  assert.deepEqual(calls.at(-1), ['revoke', 5, '资料更新']);
  assert.equal(harness.page.data.items[0].status, 'revoked');
  assert.equal(harness.page.data.items[0].can_share, false);
});

test('renaming a published document returns it to a confirmed draft while preserving old-card revocation', async () => {
  let current = { content_id: 'document-a', title: '预算书', owner_id: 'owner-a', type: 'document', body_format: 'document_v1',
    body: '{"schema":1,"media_id":"document-asset"}', rights: 'own', status: 'published', revision: 4, version: 2,
    media: [{ kind: 'document', media_id: 'document-asset' }] };
  const dialogs = [];
  const h = runtime({
    listContents: async () => ({ items: [current] }),
    getContent: async () => current,
    saveContent: async input => {
      current = { ...current, title: input.title, status: 'draft', revision: 5 };
      return current;
    },
  }, { showModal(options) { dialogs.push(options); } });
  h.page._visible = true; h.page._token = 'account-a'; h.page._epoch = 1;
  h.page.setData({ context: { can_manage: true } });
  await h.page.load(true, 1);
  const event = { currentTarget: { dataset: { id: 'document-a' } } };
  h.page.openContentMore(event);
  h.actionSheet().success({ tapIndex: 0 });
  dialogs[0].success({ confirm: true, content: '预算书修订' });
  await tick();
  assert.equal(h.page.data.items[0].status, 'draft');
  assert.equal(h.page.data.items[0].version, 2);
  assert.equal(h.page.data.items[0].can_share, false);
  h.page.openContentMore(event);
  assert.deepEqual(Array.from(h.actionSheet().itemList), ['重命名', '分享给客户', '加入合集', '撤回客户访问', '删除内容']);
  h.actionSheet().success({ tapIndex: 1 });
  assert.match(dialogs[1].content, /发布后.*小程序卡片/);
});

test('new-content sheet groups both document choices and explains supported formats below them', () => {
  const wxml = fs.readFileSync(path.join(__dirname, '../miniprogram/pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(wxml, /class="create-document-options"[\s\S]*>上传新文件<[\s\S]*>查看已有文档<[\s\S]*class="muted create-document-hint"/);
});


test('live content delete revocation clears the catalog and closes all creator menus', async () => {
  const { page } = runtime({ deleteCreatedContent: async () => { throw Object.assign(new Error('授权到期'), { statusCode: 403 }); } });
  page.onShow(); await tick(); await tick();
  page.setData({ items: [{ content_id: 'draft-one', revision: 1 }], createMenuOpen: true, moreFiltersOpen: true });
  await page.performContentDelete('draft-one', 1, page._epoch);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.authorization, null);
  assert.equal(page.data.items.length, 0);
  assert.equal(page.data.createMenuOpen, false);
  assert.equal(page.data.moreFiltersOpen, false);
});

for (const statusCode of [401, 403]) {
  test('a rejected organization panel at ' + statusCode + ' hands the denial back to the workbench gate', () => {
    const { page } = runtime();
    page._visible = true; page._token = 'account-a'; page._epoch = 1;
    page.setData({ authorization: { allowed: true, status: 'active' }, authorizationLoading: false,
      organizationVisible: true, organizationItems: [{ content_id: 'article-a', owner_id: 'owner-a' }],
      items: [{ content_id: 'article-a', title: '庭院图文' }] });
    const handled = page.organizationRejected({ detail: { statusCode, message: '机构授权已到期' } });
    assert.equal(page.data.organizationVisible, false, '面板收起');
    assert.equal(page.data.organizationItems.length, 0);
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.denied, statusCode === 403);
    assert.equal(page.data.loginRequired, statusCode === 401);
    assert.equal(page.data.items.length, 0, '已缓存内容被清掉');
    assert.equal(handled, undefined);
  });
}

test('read-only HTTPS snapshot covers reject foreign hosts without requesting original files', async () => {
  const downloads = [];
  const snapshot = (id, url) => ({
    content_id: id, read_only: true, cover: { kind: 'image', media_id: 'legacy:' + id, url },
  });
  const { page } = runtime({
    listContents: async () => ({ items: [
      snapshot('trusted', 'https://static.jiadilingguang.com/tool.jpg'),
      snapshot('unknown', 'https://untrusted.invalid/full.jpg'),
      snapshot('lookalike', 'https://static.jiadilingguang.com.invalid/full.jpg'),
      { content_id: 'doc', type: 'document', media: [{ kind: 'document', media_id: 'file', mime: 'application/pdf' }] },
    ] }),
    downloadWorkbenchCover: async id => { downloads.push(['cover', id]); },
    downloadWorkbenchMedia: async id => { downloads.push(['original', id]); },
    downloadDocumentPreviewPage: async (...args) => { downloads.push(args); return '/tmp/first-page'; },
  });
  await page.load(true);
  await tick();
  assert.deepEqual(downloads, [['doc', 1, 'thumb']]);
  assert.deepEqual(Array.from(page.data.items, item => item.cover_path), [
    'https://static.jiadilingguang.com/tool.jpg?imageView2/2/w/480/format/jpg/q/74', '', '', '/tmp/first-page',
  ]);
});
