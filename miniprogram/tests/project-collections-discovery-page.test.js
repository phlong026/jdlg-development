'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const root = path.join(__dirname, '../miniprogram');
const pagePath = './pages/projectcollections/projectcollections';
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const published = { collection_id: 'public-source', version: 4, title: '作品精选', description: '公开简介', item_count: 5, author_id: '43', author_name: '好先森', published_at: '2026-11-28T08:00:00Z', cover: { url: '/api/v1/miniprogram/tracking/project-collections/public-source/versions/4/items/0/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/cover' } };
const copied = { collection_id: 'my-copy', owner_id: 'designer-12', parent_id: '', status: 'draft', version: 0, revision: 1, title: '作品精选', items: [] };
const rowEvent = (id, version) => ({ currentTarget: { dataset: { id, version } } });
const tabEvent = tab => ({ currentTarget: { dataset: { tab } } });
function allNodes(node, out = []) {
  if (!node) return out;
  if (Array.isArray(node)) { node.forEach(item => allNodes(item, out)); return out; }
  if (typeof node !== 'object') return out;
  if (node.tag || node.attr) out.push(node);
  (node.children || []).forEach(child => allNodes(child, out));
  return out;
}
function deferred() { let resolve; const promise = new Promise(done => { resolve = done; }); return { promise, resolve }; }
const discoveryPage = (items = [published], extra = {}) => ({ scope: 'organization', organization_id: '1', items, ...extra });
const membersPage = (items = [{ member_id: '43', display_name: '好先森' }], extra = {}) => ({ organization_id: '1', items, next_cursor: '', ...extra });

function runtime(overrides = {}) {
  let definition, token = 'account-a', key = 0;
  const navigations = [], sheets = [];
  const api = {
    workbenchContext: async () => ({ owners: ['team-1', 'designer-12'], owner_choices: [{ owner_id: 'team-1', display_name: '团队空间' }, { owner_id: 'designer-12', display_name: '个人空间' }] }),
    listAllCollections: async () => ({ items: [] }), discoverCollections: async () => discoveryPage(),
    discoverCollectionMembers: async () => membersPage(),
    listCandidates: async () => ({ items: [] }),
    mediaURL: value => /^https:\/\//.test(value) ? value : 'https://api.jiadilingguang.com' + value,
    mutationKey: () => 'attempt-' + ++key,
    getCollection: async () => copied,
    ...overrides,
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, pagePath + '.js'), 'utf8'), {
    Page: value => { definition = value; },
    require: name => name.includes('collection-work-preview') ? require('../miniprogram/utils/collection-work-preview') : name.includes('collection-touch-drag') ? require('../miniprogram/utils/collection-touch-drag') : name.includes('protected-media') ? require('../miniprogram/utils/protected-media') : api,
    wx: { getStorageSync: name => name === 'token' ? token : { id: 12 }, hideShareMenu() {},
      showActionSheet(options) { sheets.push(options); },
      navigateTo(options) { navigations.push(options.url); }, showToast() {},
    },
  });
  const page = {
    ...definition,
    data: { ...definition.data, __profileAccessMounted: true },
    setData(patch, callback) {
      for (const [key, value] of Object.entries(patch)) {
        const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
        const target = parts.slice(0, -1).reduce((row, part) => row[part], this.data);
        target[parts.at(-1)] = value;
      }
      callback?.();
    },
  };
  return { page, navigations, sheets, switchAccount() { token = 'account-b'; } };
}

test('mine sorts root folders and their children by original creation time', () => {
  const { page } = runtime();
  const row = (collection_id, ordinal, parent_id = '') => ({ collection_id, parent_id, created_at: `2026-11-0${ordinal}T00:00:00Z` });
  page.setData({ collections: [row('old-root', 1), row('old-child', 3, 'new-root'), row('new-root', 2), row('new-child', 4, 'new-root')] });
  page.rebuildCollectionTree();
  assert.deepEqual(Array.from(page.data.directoryRows, item => item.collection_id), ['new-root', 'old-root']);
  page.toggleCollection({ currentTarget: { dataset: { id: 'new-root' } } });
  assert.deepEqual(Array.from(page.data.directoryRows, item => item.collection_id), ['new-root', 'new-child', 'old-child', 'old-root']);
});

test('recent updates sort only siblings and manual order remains the default', () => {
  const { page } = runtime();
  const roots = [
    { collection_id: 'a', title: '已发主册', status: 'published', version: 3, sort_order: 20, updated_at: '2026-12-01T09:20:00' },
    { collection_id: 'b', title: '草稿主册', status: 'draft', sort_order: 10, updated_at: '2026-12-03T13:45:00' },
    { collection_id: 'c', title: '撤回子册', status: 'revoked', parent_id: 'a', sort_order: 30, updated_at: '2026-12-02T08:05:00' },
    { collection_id: 'd', title: '子册', status: 'draft', parent_id: 'a', sort_order: 10, updated_at: '2026-12-03T17:00:00' },
    { collection_id: 'e', title: '旧数据', parent_id: 'd', sort_order: 10, updated_at: 'bad-date' },
  ];
  page.setData({ collections: roots, expandedCollectionIDs: ['a', 'd'] });
  page.rebuildCollectionTree();
  const ids = () => Array.from(page.data.directoryRows, row => row.collection_id);
  assert.deepEqual(ids(), ['a', 'c', 'd', 'e', 'b']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.statusLabel), ['已发布', '已撤回', '草稿', '草稿', '草稿']);
  assert.equal(page.data.directoryRows[0].updatedLabel, '2026-12-01 09:20');
  assert.equal(page.data.directoryRows[3].updatedLabel, '');
  page.changeCollectionSort({ detail: { value: '1' } });
  assert.deepEqual(ids(), ['b', 'a', 'd', 'e', 'c']);
  assert.deepEqual(Array.from(page.data.directoryRows, row => row.depth), [1, 1, 2, 3, 2]);
  assert.deepEqual(Array.from(page.data.collections, row => row.sort_order), [20, 10, 30, 10, 10]);
  page.changeCollectionSort({ detail: { value: '0' } });
  assert.deepEqual(ids(), ['a', 'c', 'd', 'e', 'b']);
});

test('colleague covers accept native public paths and use a folder on image failure', async () => {
  const { page } = runtime({
    discoverCollections: async () => discoveryPage([published, {
      ...published,
      collection_id: 'should-not-display-private-cover',
      cover: { url: '/api/v1/miniprogram/workbench/media/' + 'a'.repeat(32) + '/cover' },
    }]),
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  const cover = page.data.discoverItems[0].cover_url;
  assert.match(cover, /tracking\/project-collections\/public-source/);
  assert.equal(page.data.discoverItems[1].cover_url, '');
  page.onCollectionListCoverError({ currentTarget: { dataset: { list: 'others', id: published.collection_id, src: 'old-image' } } });
  assert.equal(page.data.discoverItems[0].cover_url, cover);
  page.onCollectionListCoverError({ currentTarget: { dataset: { list: 'others', id: published.collection_id, src: cover } } });
  assert.equal(page.data.discoverItems[0].cover_url, '');
});

test('public pagination keeps server order and discards responses after tab or account changes', async () => {
  const stale = deferred(), crossAccount = deferred();
  let calls = 0;
  const { page, switchAccount } = runtime({ discoverCollections: async query => {
    calls++;
    if (calls === 1) return stale.promise;
    if (calls === 2) return discoveryPage([published], { next_cursor: 'more' });
    if (calls === 3) return discoveryPage([published, { ...published, collection_id: 'previous', published_at: '2026-11-27T00:00:00Z' }], { next_cursor: 'third' });
    return crossAccount.promise;
  } });
  await page.onShow();
  const first = page.switchCollectionTab(tabEvent('others'));
  page.switchCollectionTab(tabEvent('mine'));
  const second = page.switchCollectionTab(tabEvent('others'));
  await second;
  stale.resolve(discoveryPage([{ ...published, collection_id: 'stale' }]));
  await first;
  await page.loadDiscoverMore();
  assert.deepEqual(Array.from(page.data.discoverItems, item => item.collection_id), ['public-source', 'previous']);
  const previous = page.loadDiscoverMore();
  switchAccount();
  await page.onShow();
  crossAccount.resolve(discoveryPage());
  await previous;
  assert.equal(page.data.collectionTab, 'mine');
  assert.equal(page.data.discoverItems.length, 0);
});

test('organization discovery loads member pages on demand and filters by the selected publisher', async () => {
  const memberQueries = [], collectionQueries = [];
  const { page } = runtime({
    discoverCollectionMembers: async query => {
      memberQueries.push(query);
      return query.cursor
        ? membersPage([{ member_id: '91', display_name: 'MAMA 花园美学' }])
        : membersPage([{ member_id: '43', display_name: '好先森' }], { next_cursor: '43' });
    },
    discoverCollections: async query => {
      collectionQueries.push(query);
      const author = query.member_id || '43';
      const member = { member_id: author, display_name: author === '91' ? 'MAMA 花园美学' : '好先森' };
      return discoveryPage([{ ...published, author_id: author, author_name: member.display_name }], query.member_id ? { selected_member: member } : {});
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.deepEqual(memberQueries, []);
  await page.openDiscoverMemberPicker();
  assert.deepEqual(JSON.parse(JSON.stringify(memberQueries)), [{ cursor: '', limit: 50 }]);
  await page.loadMoreDiscoverMembers();
  assert.deepEqual(JSON.parse(JSON.stringify(memberQueries)), [{ cursor: '', limit: 50 }, { cursor: '43', limit: 50 }]);
  assert.deepEqual(Array.from(page.data.discoverMembers, item => item.member_id), ['43', '91']);
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '91' } } });
  assert.equal(page.data.discoverMemberID, '91');
  assert.equal(page.data.discoverItems[0].author_name, 'MAMA 花园美学');
  assert.deepEqual(JSON.parse(JSON.stringify(collectionQueries.at(-1))), { cursor: '', limit: 20, member_id: '91' });
  await page.openDiscoverMemberPicker();
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '' } } });
  assert.deepEqual(JSON.parse(JSON.stringify(collectionQueries.at(-1))), { cursor: '', limit: 20 });
});

test('colleague filters stay folded until asked, clear the publisher, and reset on tab or account changes', async () => {
  const queries = [];
  const { page, switchAccount } = runtime({
    discoverCollections: async query => {
      queries.push(query);
      return discoveryPage([published], query.member_id
        ? { selected_member: { member_id: query.member_id, display_name: '好先森' } } : {});
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.equal(page.data.discoverFiltersOpen, false);
  page.toggleDiscoverFilters();
  assert.equal(page.data.discoverFiltersOpen, true);
  await page.openDiscoverMemberPicker();
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '43' } } });
  assert.equal(page.data.discoverMemberID, '43');
  await page.clearDiscoverMemberFilter();
  assert.equal(page.data.discoverMemberID, '');
  assert.equal(page.data.discoverMemberName, '全部成员');
  assert.deepEqual(JSON.parse(JSON.stringify(queries.at(-1))), { cursor: '', limit: 20 });
  await page.switchCollectionTab(tabEvent('mine'));
  assert.equal(page.data.discoverFiltersOpen, false);
  await page.switchCollectionTab(tabEvent('others'));
  page.toggleDiscoverFilters();
  switchAccount();
  await page.onShow();
  assert.equal(page.data.discoverFiltersOpen, false);
  const template = fs.readFileSync(path.join(root, pagePath + '.wxml'), 'utf8');
  assert.match(template, /bindtap="toggleDiscoverFilters"[^>]*aria-expanded="\{\{discoverFiltersOpen\}\}"/);
  assert.match(template, /wx:if="\{\{discoverFiltersOpen\}\}" class="discover-bar"/);
});

test('publisher choices disambiguate duplicate member names without changing card bylines', async () => {
  const { page } = runtime({
    discoverCollectionMembers: async () => membersPage([
      { member_id: '13', display_name: '塔塔' }, { member_id: '109', display_name: '塔塔' },
    ]),
    discoverCollections: async query => discoveryPage([
      { ...published, author_id: query.member_id || '43', author_name: query.member_id ? '塔塔' : '好先森' },
    ], query.member_id ? { selected_member: { member_id: query.member_id, display_name: '塔塔' } } : {}),
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.openDiscoverMemberPicker();
  assert.deepEqual(Array.from(page.data.discoverMemberChoices.slice(1), item => item.selector_name), ['塔塔（成员 #13）', '塔塔（成员 #109）']);
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '13' } } });
  assert.equal(page.data.discoverMemberName, '塔塔（成员 #13）');
  assert.equal(page.data.discoverItems[0].author_name, '塔塔');
  assert.doesNotMatch(page.data.discoverItems[0].author_name, /成员 #/);
});

test('closing a pending or failed publisher sheet restores the active filtered collections', async () => {
  const pending = deferred();
  let memberAttempt = 0;
  const { page } = runtime({
    discoverCollectionMembers: async () => {
      memberAttempt += 1;
      if (memberAttempt === 1) return membersPage();
      if (memberAttempt === 2) return pending.promise;
      throw new Error('暂时断网');
    },
    discoverCollections: async query => discoveryPage([published], query.member_id
      ? { selected_member: { member_id: query.member_id, display_name: '好先森' } } : {}),
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.openDiscoverMemberPicker();
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '43' } } });
  const opening = page.openDiscoverMemberPicker();
  assert.equal(page.data.discoverItems.length, 0);
  await page.closeDiscoverMemberPicker();
  assert.equal(page.data.discoverMemberName, '好先森');
  assert.deepEqual(Array.from(page.data.discoverItems, item => item.collection_id), ['public-source']);
  pending.resolve(membersPage());
  await opening;

  await page.openDiscoverMemberPicker();
  assert.match(page.data.discoverMembersError, /暂时断网/);
  await page.closeDiscoverMemberPicker();
  assert.deepEqual(Array.from(page.data.discoverItems, item => item.collection_id), ['public-source']);
});

test('scope or authorization resets make collection and member retries start from page one', async () => {
  const collectionQueries = [], memberQueries = [];
  let denyCollectionMore = true, invalidateMemberMore = true;
  const denied = Object.assign(new Error('工作台授权已失效'), { statusCode: 403 });
  const { page } = runtime({
    discoverCollections: async query => {
      collectionQueries.push(query);
      if (query.cursor && denyCollectionMore) { denyCollectionMore = false; throw denied; }
      return discoveryPage([published], { next_cursor: 'more' });
    },
    discoverCollectionMembers: async query => {
      memberQueries.push(query);
      if (query.cursor && invalidateMemberMore) { invalidateMemberMore = false; return { items: [] }; }
      return membersPage([{ member_id: '43', display_name: '好先森' }], { next_cursor: 'member-more' });
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.loadDiscoverMore();
  await page.retryDiscover();
  assert.deepEqual(JSON.parse(JSON.stringify(collectionQueries.at(-1))), { cursor: '', limit: 20 });

  await page.openDiscoverMemberPicker();
  await page.loadMoreDiscoverMembers();
  await page.retryDiscoverMembers();
  assert.deepEqual(JSON.parse(JSON.stringify(memberQueries.at(-1))), { cursor: '', limit: 50 });
});

test('a transient filtered discovery failure preserves the member ID but hides unverified names and cards', async () => {
  const queries = [];
  let failFiltered = false;
  const { page } = runtime({
    discoverCollections: async query => {
      queries.push(query);
      if (query.member_id && failFiltered) { failFiltered = false; throw new Error('暂时断网'); }
      return discoveryPage([{ ...published, author_name: query.member_id ? '好先森新名' : '好先森' }], query.member_id
        ? { selected_member: { member_id: query.member_id, display_name: '好先森新名' } } : {});
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.openDiscoverMemberPicker();
  failFiltered = true;
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '43' } } });
  assert.equal(page.data.discoverMemberID, '43');
  assert.equal(page.data.discoverMemberName, '正在确认…');
  assert.equal(page.data.discoverItems.length, 0);
  assert.match(page.data.discoverError, /暂时断网/);

  await page.retryDiscover();
  assert.deepEqual(JSON.parse(JSON.stringify(queries.at(-1))), { cursor: '', limit: 20, member_id: '43' });
  assert.equal(page.data.discoverMemberName, '好先森新名');
  assert.equal(page.data.discoverItems[0].author_name, '好先森新名');
});

test('publisher sheet cannot open while a collection copy is running', async () => {
  const late = deferred();
  const { page } = runtime({ copyPublishedCollection: async () => late.promise });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  const copying = page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  assert.equal(page.openDiscoverMemberPicker(), undefined);
  assert.equal(page.data.discoverMemberPickerOpen, false);
  page.switchCollectionTab(tabEvent('mine'));
  late.resolve(copied);
  await copying;
  assert.equal(page.data.editing, false);
});

test('member refresh clears a publisher removed from the organization and reloads all publishers', async () => {
  let membership = [{ member_id: '43', display_name: '好先森' }];
  const queries = [];
  const { page } = runtime({
    discoverCollectionMembers: async () => membersPage(membership),
    discoverCollections: async query => {
      queries.push(query);
      return discoveryPage(query.member_id ? [published] : [{ ...published, author_id: '91', author_name: 'MAMA 花园美学' }],
        query.member_id && membership.some(item => item.member_id === query.member_id)
          ? { selected_member: { member_id: '43', display_name: '好先森' } } : {});
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.openDiscoverMemberPicker();
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '43' } } });
  membership = [{ member_id: '91', display_name: 'MAMA 花园美学' }];
  await page.openDiscoverMemberPicker();
  assert.equal(page.data.discoverMemberID, '');
  assert.equal(page.data.discoverMemberName, '全部成员');
  assert.equal(page.data.discoverItems[0].author_name, 'MAMA 花园美学');
  assert.deepEqual(JSON.parse(JSON.stringify(queries.at(-1))), { cursor: '', limit: 20 });
});

test('same token organization change hides old cards immediately and restarts unfiltered in the new organization', async () => {
  const changed = deferred();
  let organizationID = '1', holdRefresh = false;
  const { page } = runtime({ discoverCollections: async query => {
    if (holdRefresh) { holdRefresh = false; return changed.promise; }
    if (organizationID === '2') return discoveryPage([{ ...published, collection_id: 'new-org', author_id: '91', author_name: '新同事' }], { organization_id: '2' });
    return discoveryPage([published], query.member_id ? { selected_member: { member_id: '43', display_name: '旧姓名' } } : {});
  } });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.openDiscoverMemberPicker();
  await page.setDiscoverMember({ currentTarget: { dataset: { id: '43' } } });
  page.onHide();
  organizationID = '2'; holdRefresh = true;
  const refresh = page.onShow();
  assert.equal(page.data.discoverItems.length, 0);
  assert.equal(page.data.discoverMemberName, '正在确认…');
  changed.resolve(discoveryPage([], { organization_id: '2' }));
  await refresh;
  assert.equal(page.data.discoverOrganizationID, '2');
  assert.equal(page.data.discoverMemberID, '');
  assert.equal(page.data.discoverMemberName, '全部成员');
  assert.deepEqual(Array.from(page.data.discoverItems, item => item.collection_id), ['new-org']);
  assert.equal(page.data.discoverMembers.length, 0);
  assert.equal(page.data.discoverCursor, '');
});

test('collection pagination never appends a page from a changed organization', async () => {
  const queries = [];
  const { page } = runtime({ discoverCollections: async query => {
    queries.push(query);
    if (queries.length === 1) return discoveryPage([published], { next_cursor: 'old-cursor' });
    if (queries.length === 2) return discoveryPage([{ ...published, collection_id: 'wrong-page' }], { organization_id: '2' });
    return discoveryPage([{ ...published, collection_id: 'new-first', author_id: '91', author_name: '新同事' }], { organization_id: '2' });
  } });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.loadDiscoverMore();
  assert.deepEqual(Array.from(page.data.discoverItems, item => item.collection_id), ['new-first']);
  assert.deepEqual(JSON.parse(JSON.stringify(queries.at(-1))), { cursor: '', limit: 20 });
});

test('member pagination never mixes pages across organizations and restarts both lists', async () => {
  const memberQueries = [], collectionQueries = [];
  let organizationID = '1';
  const { page } = runtime({
    discoverCollectionMembers: async query => {
      memberQueries.push(query);
      if (memberQueries.length === 1) return membersPage([{ member_id: '43', display_name: '旧同事' }], { next_cursor: '43' });
      if (memberQueries.length === 2) { organizationID = '2'; return membersPage([{ member_id: '91', display_name: '错误分页' }], { organization_id: '2' }); }
      return membersPage([{ member_id: '108', display_name: '新同事' }], { organization_id: '2' });
    },
    discoverCollections: async query => {
      collectionQueries.push(query);
      return organizationID === '1' ? discoveryPage() : discoveryPage([], { organization_id: '2' });
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.openDiscoverMemberPicker();
  await page.loadMoreDiscoverMembers();
  assert.deepEqual(Array.from(page.data.discoverMembers, item => item.member_id), ['108']);
  assert.deepEqual(JSON.parse(JSON.stringify(memberQueries.at(-1))), { cursor: '', limit: 50 });
  assert.deepEqual(JSON.parse(JSON.stringify(collectionQueries.at(-1))), { cursor: '', limit: 20 });
  assert.equal(page.data.discoverOrganizationID, '2');
});

test('authorization loss during pagination clears previously rendered organization data', async () => {
  let calls = 0;
  const denied = Object.assign(new Error('工作台授权已失效'), { statusCode: 403 });
  const { page } = runtime({ discoverCollections: async () => ++calls === 1
    ? discoveryPage([published], { next_cursor: 'more' }) : Promise.reject(denied) });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.loadDiscoverMore();
  assert.equal(page.data.discoverItems.length, 0);
  assert.equal(page.data.discoverOrganizationID, '');
  assert.equal(page.data.discoverMemberID, '');
  assert.match(page.data.discoverError, /授权已失效/);
});

test('organization discovery rejects legacy global results and discards a stale member filter response', async () => {
  const late = deferred();
  let first = true;
  const { page } = runtime({
    discoverCollections: async query => {
      if (first) { first = false; return { items: [published] }; }
      if (query.member_id) return late.promise;
      return discoveryPage([{ ...published, author_id: '91', author_name: 'MAMA 花园美学' }]);
    },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.equal(page.data.discoverItems.length, 0);
  assert.match(page.data.discoverError, /组织范围/);
  await page.openDiscoverMemberPicker();
  const old = page.setDiscoverMember({ currentTarget: { dataset: { id: '43' } } });
  page.setData({ discoverMemberPickerOpen: true });
  const current = page.setDiscoverMember({ currentTarget: { dataset: { id: '' } } });
  await current;
  late.resolve(discoveryPage([published], { selected_member: { member_id: '43', display_name: '好先森' } }));
  await old;
  assert.equal(page.data.discoverMemberID, '');
  assert.equal(page.data.discoverItems[0].author_id, '91');
});

test('copy chooses a permitted destination, reuses the retry key, and edits the new draft ID', async () => {
  const requests = [], edited = [], publications = [];
  const work = { content_id: 'public-work', content_version: 3, title: '外部已公开作品', copied: true, available: true };
  const draft = { ...copied, items: [work] };
  const { page, navigations } = runtime({
    copyPublishedCollection: async (id, version, input) => {
      requests.push({ id, version, owner: input.owner_id, key: input.idempotency_key });
      if (requests.length === 1) throw new Error('暂时断网');
      return draft;
    },
    getCollection: async id => { edited.push(id); return draft; },
    previewCollection: async id => ({ preview_token: 'preview-own', collection: { ...draft, collection_id: id } }),
    publishCollection: async (id, revision, previewToken) => { publications.push([id, revision, previewToken]); return { collection_id: id, status: 'published', version: 1, revision: 2 }; },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.equal(page.data.ownerChoices[page.data.copyOwnerIndex].display_name, '个人空间');
  page.openReader(rowEvent(published.collection_id, published.version));
  assert.deepEqual(navigations, ['/pages/collectionreader/collectionreader?collection_id=public-source&collection_version=4']);
  await page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  assert.match(page.data.discoverCopyError, /暂时断网/);
  await page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  assert.deepEqual(requests, Array.from({ length: 2 }, () => ({ id: 'public-source', version: 4, owner: 'designer-12', key: 'attempt-1' })));
  assert.deepEqual(edited, ['my-copy']);
  assert.equal(page.data.collectionTab, 'mine');
  assert.equal(page.data.current.collection_id, 'my-copy');
  assert.equal(page.data.current.version, 0);
  assert.equal(page.data.editing, true);
  await page.previewCurrent();
  await page.publishCurrent();
  page.openPublished();
  assert.deepEqual(publications, [['my-copy', 1, 'preview-own']]);
  assert.equal(navigations.at(-1), '/pages/collectionreader/collectionreader?collection_id=my-copy&collection_version=1');
});

const copiedTree = { ...copied, child_count: 1, total_count: 2 };
const copiedFolders = [
  copiedTree,
  { ...copiedTree, collection_id: 'sub', parent_id: copiedTree.collection_id, title: '建筑外观' },
  { ...copied, collection_id: 'leaf', parent_id: 'sub', title: '庭院', total_count: 1 },
];
const copiedDetail = { ...copiedTree, aggregate_items: ['work-1', 'work-2'].map(content_id => ({
  content_id, content_version: 1, title: content_id, available: true, copied: true,
})) };

test('team and published copies with an empty root open the copied categories and all nested works', async () => {
  for (const team of [true, false]) {
    let lists = 0;
    const source = team ? { ...published, team_shared: true } : { ...published, entry_kind: 'published_snapshot' };
    const { page } = runtime({
      listTeamCollections: async () => discoveryPage([source]),
      listAllCollections: async () => ({ items: ++lists === 1 ? [] : copiedFolders }),
      [team ? 'copyTeamCollection' : 'copyPublishedCollection']: async () => copiedTree,
      getCollection: async id => { assert.equal(id, copiedTree.collection_id); return copiedDetail; },
    });
    await page.onShow();
    await page.switchCollectionTab(tabEvent('others'));
    await page.copyDiscoveredCollection(rowEvent(source.collection_id, source.version));
    assert.equal(lists, 2);
    assert.equal(page.data.collectionTab, 'mine');
    assert.equal(page.data.managing, true);
    assert.equal(page.data.editing, false);
    assert.equal(page.data.managementCollection.collection_id, copiedTree.collection_id);
    assert.deepEqual(Array.from(page.data.managementFolderRows, row => row.title), ['建筑外观']);
    assert.deepEqual(Array.from(page.data.managementScopes.slice(2), row => row.label), ['建筑外观', '建筑外观 / 庭院']);
    assert.deepEqual(Array.from(page.data.managementItems, row => row.content_id), ['work-1', 'work-2']);
    assert.match(page.data.notice, /已复制.*保留.*分类/);
    assert.doesNotMatch(page.data.notice, /空合集|没有可转存/);
    page.goBack();
    assert.deepEqual(Array.from(page.data.directoryRows, row => row.collection_id), ['my-copy', 'sub', 'leaf']);
  }
});

test('a team tree with no transferable works still opens its copied categories', async () => {
  const emptyFolders = copiedFolders.map(row => ({ ...row, total_count: 0 }));
  const { page } = runtime({
    listTeamCollections: async () => discoveryPage([{ ...published, team_shared: true }]),
    listAllCollections: async () => ({ items: emptyFolders }),
    copyTeamCollection: async () => emptyFolders[0],
    getCollection: async () => emptyFolders[0],
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  assert.equal(page.data.managing, true);
  assert.deepEqual(Array.from(page.data.managementFolderRows, row => row.title), ['建筑外观']);
  assert.equal(page.data.managementItems.length, 0);
  assert.match(page.data.notice, /已复制.*保留.*分类.*没有可转存的作品/);
  assert.doesNotMatch(page.data.notice, /复制失败|空合集草稿/);
});

test('copy success survives a failed directory or detail read and refreshing never posts a second copy', async () => {
  for (const failure of ['list', 'detail', 'missing-child']) {
    let lists = 0, copies = 0;
    const { page } = runtime({
      copyPublishedCollection: async () => { copies++; return copiedTree; },
      listAllCollections: async () => {
        if (++lists === 1) return { items: [] };
        if (lists === 2 && failure === 'list') throw new Error('断网');
        return { items: lists === 2 && failure === 'missing-child' ? [copiedTree] : copiedFolders };
      },
      getCollection: async () => { if (failure === 'detail') throw new Error('断网'); return copiedDetail; },
    });
    await page.onShow();
    await page.switchCollectionTab(tabEvent('others'));
    await page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
    assert.equal(page.data.collectionTab, 'mine');
    assert.equal(page.data.copyingCollectionID, '');
    assert.equal(page.data.loading, false);
    assert.equal(page.data.copyRefreshNeeded, true);
    assert.match(page.data.notice, /已复制.*刷新/);
    assert.equal(page.data.discoverCopyError, '');
    await page.retry();
    assert.equal(page.data.copyRefreshNeeded, false);
    assert.equal(page.data.collections.length, 3);
    assert.equal(copies, 1);
  }
});

test('a late copy directory refresh cannot leak folders into the next account', async () => {
  const pending = deferred();
  let lists = 0;
  const { page, switchAccount } = runtime({
    copyPublishedCollection: async () => copiedTree,
    listAllCollections: async () => ++lists === 2 ? pending.promise : { items: [] },
    getCollection: async () => copiedDetail,
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  const copying = page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(lists, 2);
  switchAccount();
  await page.onShow();
  pending.resolve({ items: copiedFolders });
  await copying;
  assert.equal(page.data.collections.length, 0);
  assert.equal(page.data.managing, false);
  assert.equal(page.data.notice, '');
});

test('a copied item reads its public fixed version and an ordinary item keeps workbench preview', () => {
  const { page, navigations } = runtime();
  page.setData({ managementSourceItems: [
    { content_id: 'copied-work', content_version: 4, source_key: 'copied-work:4', copied: true, available: true },
    { content_id: 'ordinary-work', content_version: 2, source_key: 'ordinary-work:2', available: true },
  ] });
  ['copied-work:4', 'ordinary-work:2'].forEach(key => page.openManagementItem({ currentTarget: { dataset: { key } } }));
  assert.deepEqual(navigations, [
    '/pages/contentreader/contentreader?content_id=copied-work&content_version=4',
    '/pages/contentreader/contentreader?workbench_preview=1&content_id=ordinary-work&content_version=2',
  ]);
});

test('a pending public copy never opens its draft after switching away', async () => {
  const late = deferred();
  const { page } = runtime({ copyPublishedCollection: async () => late.promise, getCollection: async () => assert.fail('stale editor open') });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  const copying = page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  assert.equal(page.data.copyingCollectionID, 'public-source');
  page.switchCollectionTab(tabEvent('mine'));
  late.resolve(copied);
  await copying;
  assert.equal(page.data.editing, false);
  assert.equal(page.data.collections.length, 0);
  assert.equal(page.data.copyingCollectionID, '');
});

test('native collection page keeps the two tabs and the public preview and copy actions', { skip: !fs.existsSync(compiler) }, () => {
  const wxml = pagePath + '.wxml';
  const result = spawnSync(compiler, [wxml], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const render = context.$gwx(wxml);
  const data = { __profileAccessMounted: true, collectionTab: 'others', discoverItems: [{ ...published, cover_url: 'https://api.jiadilingguang.com/cover/public-source' }], discoverMemberChoices: [{ member_id: '', display_name: '全部成员' }, { member_id: '43', display_name: '好先森' }], ownerChoices: [{}], collections: [], collectionTree: [] };
  const tree = JSON.stringify(render(data));
  assert.match(tree, /"children":\["我的"\]/);
  assert.match(tree, /"children":\["同事合集"\]/);
  assert.doesNotMatch(tree, /discover-filter|discover-owner/);
  assert.match(tree, /"children":\["筛选"\]/);
  assert.match(tree, /查看公开合集/);
  assert.match(tree, /复制到我的合集/);
  assert.match(tree, /保留.*分类.*仅复制可转存的作品/);
  const failedRead = JSON.stringify(render({ ...data, collectionTab: 'mine', copyRefreshNeeded: true, notice: '已复制为草稿，请刷新合集' }));
  assert.match(failedRead, /已复制为草稿，请刷新合集/);
  assert.match(failedRead, /"bindtap":"retry"/);
  assert.doesNotMatch(failedRead, /还没有合集|重新复制/);
  assert.match(tree, /cover\/public-source/);
  const expanded = JSON.stringify(render({ ...data, discoverFiltersOpen: true }));
  assert.match(expanded, /discover-filter/);
  assert.match(expanded, /discover-owner/);
  assert.match(expanded, /"children":\["发布人"\]/);
  assert.match(expanded, /"children":\["复制到"\]/);
  const fallback = JSON.stringify(render({ ...data, discoverItems: [{ ...published, cover_url: '' }] }));
  assert.match(fallback, /folder-icon/);
  assert.match(tree, /发布人：好先森/);
  assert.doesNotMatch(tree, /标签管理|新建合集/);
  assert.doesNotMatch(JSON.stringify(render({ ...data, collectionTab: 'mine', pendingItem: { title: '原有笔记' } })), /"children":\["同事合集"\]/);
});

test('native collection tree renders folders and retained withdrawn status across three levels', { skip: !fs.existsSync(compiler) }, () => {
  const wxml = pagePath + '.wxml';
  const result = spawnSync(compiler, [wxml], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const context = { window: {}, console };
  vm.createContext(context);
  vm.runInContext(result.stdout, context);
  const render = context.$gwx(wxml);
  const tree = JSON.stringify(render({
    __profileAccessMounted: true,
    collectionTab: 'mine',
    collectionSortLabels: ['手动顺序', '最近更新'],
    collectionSortIndex: 0,
    collectionFiltersOpen: true,
    collections: [{ collection_id: 'root-with-cover' }],
    directoryRows: [
      { collection_id: 'root-with-cover', depth: 1, title: '建筑', count_label: '2篇', child_count: 1, cover_url: 'wxfile://root-cover', statusLabel: '已发布', updatedLabel: '2026-12-03 09:00' },
      { collection_id: 'child', depth: 2, title: '风格目录', child_count: 1 },
      { collection_id: 'grand', depth: 3, title: '法式案例', status: 'revoked', statusLabel: '已撤回' },
    ],
  }));
  assert.match(tree, /wxfile:\/\/root-cover/);
  assert.match(tree, /2026-12-03 09:00/);
  assert.match(tree, /手动顺序/);
  assert.match(tree, /folder-icon/);
  assert.match(tree, /法式案例/);
  assert.match(tree, /已撤回/);
});


test('the root switch waits for the server, prevents duplicate taps, and never mutates a child', async () => {
  const late = deferred(), requests = [];
  const rootRow = { collection_id: 'root', revision: 3, owner_id: 'designer-12', status: 'draft', team_shared: false };
  const childRow = { ...rootRow, collection_id: 'child', parent_id: 'root' };
  const { page } = runtime({
    listAllCollections: async () => ({ items: [rootRow, childRow] }),
    setCollectionTeamSharing: async (...args) => { requests.push(args); return late.promise; },
  });
  await page.onShow();
  await page.toggleTeamSharing(rowEvent('child'));
  const save = page.toggleTeamSharing(rowEvent('root'));
  await page.toggleTeamSharing(rowEvent('root'));
  assert.deepEqual(requests, [['root', 3, true]]);
  assert.equal(page.data.directoryRows[0].team_shared, false);
  late.resolve({ ...rootRow, revision: 4, team_shared: true });
  await save;
  assert.equal(page.data.directoryRows[0].team_shared, true);
  assert.equal(page.data.directoryRows[0].revision, 4);
});

test('a stale sharing revision refreshes the root and leaves its current server choice visible', async () => {
  let reads = 0;
  const { page } = runtime({
    listAllCollections: async () => ({ items: [{ collection_id: 'root', revision: ++reads, team_shared: reads > 1, owner_id: 'designer-12' }] }),
    setCollectionTeamSharing: async () => { throw Object.assign(new Error('合集版本已变化'), { statusCode: 409 }); },
  });
  await page.onShow();
  await page.toggleTeamSharing(rowEvent('root'));
  assert.equal(reads, 2);
  assert.equal(page.data.directoryRows[0].team_shared, true);
  assert.match(page.data.error, /版本|更新/);
});

test('each folder keeps a management menu, with legacy sharing available on a published row', async () => {
  const rows = [{ collection_id: 'root', owner_id: 'designer-12', version: 2, status: 'published' },
    { collection_id: 'child', owner_id: 'designer-12', parent_id: 'root', status: 'draft' }];
  const { page, sheets, navigations } = runtime({ listAllCollections: async () => ({ items: rows }) });
  await page.onShow();
  page.openCollectionMore(rowEvent('root'));
  page.openCollectionMore(rowEvent('child'));
  assert.deepEqual(Array.from(sheets[0].itemList), ['重命名', '移动到', '解散合集', '新建子合集', '查看已发卡片']);
  assert.deepEqual(Array.from(sheets[1].itemList), ['重命名', '移动到', '解散合集', '新建子合集']);
  sheets[0].success({ tapIndex: sheets[0].itemList.indexOf('查看已发卡片') });
  assert.deepEqual(navigations, ['/pages/collectionreader/collectionreader?collection_id=root&collection_version=2']);
});

test('team collections open a live authenticated directory without a publication version', async () => {
  const item = { ...published, version: 0 };
  const { page, navigations } = runtime({ listTeamCollections: async () => discoveryPage([item]) });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  page.openTeamCollection(rowEvent(item.collection_id));
  assert.deepEqual(navigations, ['/pages/teamcollection/teamcollection?collection_id=public-source']);
});


test('the compact directory keeps one root switch and no more button, with filters and search folded away', { skip: !fs.existsSync(compiler) }, () => {
  const wxml = pagePath + '.wxml';
  const compiled = spawnSync(compiler, [wxml], { cwd: root, encoding: 'utf8' });
  assert.equal(compiled.status, 0, compiled.stderr);
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(compiled.stdout, context);
  const render = context.$gwx(wxml);
  const rows = [
    { collection_id: 'root', title: '住宅案例', depth: 1, team_shared: true, child_count: 1, count_label: '4篇可读 · 5项归档' },
    { collection_id: 'child', parent_id: 'root', title: '现代风格', depth: 2, count_label: '5篇', inherited_shared: true },
  ];
  const data = { __profileAccessMounted: true, collections: rows, directoryRows: rows, collectionTab: 'mine', collectionSortLabels: ['手动顺序', '最近更新'], collectionSortIndex: 0 };
  const tree = JSON.stringify(render(data));
  assert.doesNotMatch(tree, /more-button|•••/);
  assert.match(tree, /4篇可读 · 5项归档/, '目录行直接显示可读与归档的含义');
  assert.equal((tree.match(/team-share-switch/g) || []).length, 1);
  assert.ok(tree.indexOf('team-share-switch') > tree.indexOf('住宅案例'), '开关位于一级行右侧');
  assert.match(tree, /"children":\["共享"\]/, '开关常驻可读的“共享”文字');
  const inherited = allNodes(render(data)).find(node => node.children?.includes('继承共享'));
  assert.equal(inherited?.tag, 'wx-text', '子合集的共享状态只读');
  assert.equal(inherited.attr.bindtap, undefined);
  assert.match(tree, /"children":\["我的"\]/);
  assert.match(tree, /"children":\["同事合集"\]/);
  assert.match(tree, /"children":\["搜索"\]/);
  assert.match(tree, /"children":\["筛选"\]/);
  assert.doesNotMatch(tree, /手动顺序|标签管理|已撤回（/);
  assert.match(JSON.stringify(render({ ...data, collectionFiltersOpen: true })), /手动顺序/);
  assert.match(JSON.stringify(render({ ...data, collectionSearchOpen: true })), /collection-search/);
  const source = fs.readFileSync(path.join(root, wxml), 'utf8');
  assert.doesNotMatch(source, /more-button|•••/);
  assert.match(source.match(/<button class="tree-main"[^>]*>/)[0], /bindtouchstart="startCollectionSwipe"[^>]*bindtouchend="endCollectionSwipe"/);
  assert.doesNotMatch(source.match(/<button class="team-share-switch[^>]*>/)[0], /startCollectionSwipe/, '开关不参与右滑手势');
  assert.match(source.match(/<button[^>]*class="manage-button"[^>]*>/)[0], /bindtap="openCollectionMore"/, '详情管理与列表行使用同一份菜单');
});

test('root sharing and inherited status center their text in the same size column', () => {
  const styles = fs.readFileSync(path.join(root, pagePath + '.wxss'), 'utf8');
  function sharingStyles(name) {
    const declarations = {};
    for (const [, selectors, body] of styles.matchAll(/([^{}]+)\{([^{}]+)\}/g)) {
      if (!selectors.split(',').some(selector => ['.' + name, '.tree-row .' + name].includes(selector.trim()))) continue;
      for (const [, property, value] of body.matchAll(/([\w-]+)\s*:\s*([^;]+)(?:;|$)/g)) declarations[property] = value.trim();
    }
    return declarations;
  }
  const control = sharingStyles('team-share-switch');
  const status = sharingStyles('team-share-inherited');
  for (const box of [control, status]) {
    assert.match(box.display || '', /^(?:inline-)?flex$/);
    assert.equal(box['justify-content'], 'center');
    assert.equal(box['align-items'], 'center');
  }
  for (const dimension of ['width', 'height']) {
    assert.ok(control[dimension]);
    assert.equal(status[dimension], control[dimension], '两种共享状态使用相同的' + dimension);
  }
});

function swipeGesture(id, x, y, identifier = 1) {
  return {
    start: { currentTarget: { dataset: { id } }, touches: [{ identifier, clientX: x, clientY: y }] },
    end: (dx, dy) => ({ currentTarget: { dataset: { id } }, changedTouches: [{ identifier, clientX: x + dx, clientY: y + dy }] }),
  };
}

test('a right swipe reveals the row text actions on any level while other gestures and the trailing tap stay inert', async () => {
  const rows = [
    { collection_id: 'root', title: '住宅案例', owner_id: 'designer-12', revision: 3, status: 'draft', version: 0, created_at: '2026-12-01' },
    { collection_id: 'child', parent_id: 'root', title: '现代风格', owner_id: 'designer-12', revision: 1, status: 'draft', version: 0 },
    { collection_id: 'grand', parent_id: 'child', title: '两层', owner_id: 'designer-12', revision: 1, status: 'draft', version: 0 },
  ];
  const { page, sheets, navigations } = runtime({ listAllCollections: async () => ({ items: rows }) });
  await page.onShow();
  const gesture = swipeGesture('root', 40, 240);

  page.startCollectionSwipe(gesture.start); page.endCollectionSwipe(gesture.end(20, 6));
  page.startCollectionSwipe(gesture.start); page.endCollectionSwipe(gesture.end(34, 150));
  for (const [id, y] of [['root', 240], ['child', 320], ['grand', 420]]) {
    const leftward = swipeGesture(id, 240, y);
    page.startCollectionSwipe(leftward.start); page.endCollectionSwipe(leftward.end(-140, 8));
    assert.equal(sheets.length, 0, id + ' 从右向左滑动不会打开菜单');
  }
  page.startCollectionSwipe(gesture.start); page.endCollectionSwipe({ currentTarget: { dataset: { id: 'root' } } });
  assert.equal(sheets.length, 0, '轻点、竖滑、左滑与取消手势都不弹出菜单');

  page.setData({ dragID: 'root' });
  page.startCollectionSwipe(gesture.start); page.endCollectionSwipe(gesture.end(140, 6));
  page.setData({ dragID: '' });
  assert.equal(sheets.length, 0, '长按拖动优先于右滑');

  page.startCollectionSwipe(gesture.start);
  page.endCollectionSwipe(gesture.end(120, 8));
  assert.equal(sheets.length, 1);
  assert.deepEqual(Array.from(sheets[0].itemList), ['重命名', '移动到', '解散合集', '新建子合集']);

  page.openCollection({ currentTarget: { dataset: { id: 'root' } } });
  assert.equal(navigations.length, 0);
  assert.equal(page.data.managementCollection, null, '菜单后的尾随轻点不能再进入详情');
  assert.equal(page.data.busy, false);

  const second = swipeGesture('child', 40, 320);
  page.startCollectionSwipe(second.start);
  page.endCollectionSwipe(second.end(120, 8));
  assert.equal(sheets.length, 2, '子合集行同样可以右滑打开文字操作');
  assert.deepEqual(Array.from(sheets[1].itemList), ['重命名', '移动到', '解散合集', '新建子合集']);

  const third = swipeGesture('grand', 40, 420);
  page.startCollectionSwipe(third.start);
  page.endCollectionSwipe(third.end(120, 8));
  assert.equal(sheets.length, 3, '三级行同样可以右滑打开文字操作');
  assert.deepEqual(Array.from(sheets[2].itemList), ['重命名', '移动到', '解散合集'], '三级目录不能再建子合集');
});

test('published folders at every depth keep their card and management actions and omit withdrawal', () => {
  const { page, sheets } = runtime({});
  Object.assign(page, { visible: true, epoch: 1, account: 'account-a' });
  const root = { collection_id: 'root', owner_id: 'designer-12', revision: 1, status: 'published', version: 4, title: '已发' };
  const child = { ...root, collection_id: 'child', parent_id: 'root', title: '二级' };
  const grand = { ...child, collection_id: 'grand', parent_id: 'child', version: 4, title: '三级' };
  const revoked = { ...root, collection_id: 'revoked', status: 'revoked', version: 3, title: '撤回' };
  page.setData({ collections: [root, child, grand, revoked] });
  for (const row of [root, child, grand, revoked]) page.openCollectionMore(rowEvent(row.collection_id));
  assert.equal(sheets.length, 4);
  for (const sheet of sheets) assert.ok(sheet.itemList.length > 0 && sheet.itemList.length <= 6, sheet.itemList.join(','));
  assert.deepEqual(Array.from(sheets[0].itemList), ['重命名', '移动到', '解散合集', '新建子合集', '查看已发卡片']);
  assert.deepEqual(Array.from(sheets[1].itemList), Array.from(sheets[0].itemList));
  assert.deepEqual(Array.from(sheets[2].itemList), ['重命名', '移动到', '解散合集', '查看已发卡片'], '三级目录不能再建子合集');
  assert.deepEqual(Array.from(sheets[3].itemList), ['恢复为草稿', '解散合集']);
});

test('children show the inherited sharing state and the switch only changes its own root', async () => {
  const rows = [
    { collection_id: 'root', owner_id: 'designer-12', revision: 2, team_shared: true, items: [] },
    { collection_id: 'child', parent_id: 'root', owner_id: 'designer-12', revision: 1, team_shared: false, items: [] },
  ];
  const { page } = runtime({ listAllCollections: async () => ({ items: rows }) });
  await page.onShow();
  page.toggleCollection({ currentTarget: { dataset: { id: 'root' } } });
  const child = page.data.directoryRows.find(row => row.collection_id === 'child');
  assert.equal(page.data.directoryRows[0].team_shared, true);
  assert.equal(child.team_shared, false);
  assert.equal(child.inherited_shared, true);
});

test('folder counts use the server readable count, keep a real zero and never sum children', () => {
  const { page } = runtime({});
  const row = id => page.data.directoryRows.find(item => item.collection_id === id);
  page.setData({ collections: [
    { collection_id: 'root', title: '根', readable_count: 4, total_count: 5, child_count: 1, items: [] },
    { collection_id: 'child', parent_id: 'root', title: '子', readable_count: 2, total_count: 2, items: [] },
    { collection_id: 'empty', title: '全删', readable_count: 0, total_count: 5, items: [] },
    { collection_id: 'legacy', title: '旧服务', total_count: 5, items: [] },
  ] });
  page.rebuildCollectionTree();
  assert.equal(row('root').count_label, '4篇可读 · 5项归档');
  assert.equal(row('empty').count_label, '0篇可读 · 5项归档');
  assert.equal(row('legacy').count_label, '5篇', '旧服务缺字段才回退到原摘要');
  assert.equal(row('empty').readable_count, 0, '真正的 0 不能被回退成归档数');
  assert.equal(row('legacy').readable_count, 5);
  page.toggleCollection({ currentTarget: { dataset: { id: 'root' } } });
  assert.equal(row('child').count_label, '2篇');
  assert.equal(row('root').readable_count, 4, '母行直接采用服务端聚合值，不累加子行');

  const parent = { collection_id: 'p', title: '母', readable_count: 4, total_count: 4 };
  page.setData({ collections: [parent,
    { collection_id: 'c1', parent_id: 'p', title: '一', readable_count: 2, total_count: 2 },
    { collection_id: 'c2', parent_id: 'p', title: '二', readable_count: 2, total_count: 2 }] });
  page.rebuildCollectionTree();
  page.toggleCollection({ currentTarget: { dataset: { id: 'p' } } });
  assert.equal(row('p').readable_count, 4);
  assert.equal(row('p').count_label, '4篇');
});

test('returning to the list replaces the archived label with the fresh readable count, down to zero', async () => {
  const counts = [5, 4, 0];
  let reads = 0;
  const { page } = runtime({ listAllCollections: async () => ({ items: [{
    collection_id: 'root', owner_id: 'designer-12', title: '住宅',
    readable_count: counts[Math.min(reads++, counts.length - 1)], total_count: 5, items: [],
  }] }) });
  await page.onShow();
  assert.equal(page.data.directoryRows[0].count_label, '5篇');
  page.onHide();
  await page.onShow();
  assert.equal(page.data.directoryRows[0].count_label, '4篇可读 · 5项归档');
  page.onHide();
  await page.onShow();
  assert.equal(page.data.directoryRows[0].count_label, '0篇可读 · 5项归档', '全部删除后 0 不能回退成 5');
});

test('a failed sharing request rolls the switch back and reports permission or service errors', async () => {
  const rows = [{ collection_id: 'root', owner_id: 'designer-12', revision: 2, team_shared: false }];
  for (const [statusCode, message] of [[403, '没有共享权限'], [503, '服务暂不可用']]) {
    const { page } = runtime({
      listAllCollections: async () => ({ items: rows }),
      setCollectionTeamSharing: async () => { throw Object.assign(new Error(message), { statusCode }); },
    });
    await page.onShow();
    await page.toggleTeamSharing(rowEvent('root'));
    assert.equal(page.data.directoryRows[0].team_shared, false, '失败后回到服务器状态');
    assert.equal(page.data.teamShareBusyID, '');
    assert.match(page.data.error, statusCode === 403 ? /共享权限/ : /服务暂不可用/);
  }
});

test('a sharing reply after an account switch cannot open the next account list', async () => {
  const late = deferred();
  const { page, switchAccount } = runtime({
    listAllCollections: async () => ({ items: [{ collection_id: 'root', owner_id: 'designer-12', revision: 2, team_shared: false }] }),
    setCollectionTeamSharing: async () => late.promise,
  });
  await page.onShow();
  const saving = page.toggleTeamSharing(rowEvent('root'));
  switchAccount();
  await page.onShow();
  late.resolve({ collection_id: 'root', revision: 3, team_shared: true });
  await saving;
  assert.equal(page.data.teamShareBusyID, '');
  assert.ok(page.data.directoryRows.every(row => row.team_shared !== true), '旧账号回包不能改动新账号列表');
});

test('a rejected copy keeps the colleague list and explains permission or service errors', async () => {
  for (const [statusCode, message] of [[403, '没有复制权限'], [503, '服务暂不可用']]) {
    const { page } = runtime({
      listTeamCollections: async () => discoveryPage([{ ...published, version: 0 }]),
      copyTeamCollection: async () => { throw Object.assign(new Error(message), { statusCode }); },
    });
    await page.onShow();
    await page.switchCollectionTab(tabEvent('others'));
    await page.copyDiscoveredCollection(rowEvent(published.collection_id, 0));
    assert.equal(page.data.collectionTab, 'others');
    assert.equal(page.data.discoverItems.length, 1);
    assert.equal(page.data.copyingCollectionID, '');
    assert.match(page.data.discoverCopyError, statusCode === 403 ? /复制权限/ : /服务暂不可用/);
  }
});

test('a team collection without a published version opens live, copies without a version and reports an empty copy', async () => {
  const item = { ...published, collection_id: 'team-live', version: 0, title: '实时目录', team_shared: true };
  const copies = [];
  const draft = { collection_id: 'my-live-copy', owner_id: 'designer-12', version: 0, revision: 1, status: 'draft', title: '实时目录', items: [] };
  const { page, navigations } = runtime({
    listTeamCollections: async () => discoveryPage([item]),
    copyTeamCollection: async (id, input) => { copies.push([id, input]); return draft; },
    getCollection: async () => draft,
    listCandidates: async () => ({ items: [] }),
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.deepEqual(Array.from(page.data.discoverItems, row => [row.collection_id, row.version]), [['team-live', 0]]);
  page.openTeamCollection(rowEvent('team-live'));
  assert.deepEqual(navigations, ['/pages/teamcollection/teamcollection?collection_id=team-live']);
  await page.copyDiscoveredCollection(rowEvent('team-live', 0));
  assert.deepEqual(copies.map(([id, input]) => [id, input.owner_id, input.idempotency_key]), [['team-live', 'designer-12', 'attempt-1']]);
  assert.equal(page.data.current.collection_id, 'my-live-copy');
  assert.match(page.data.notice, /空合集草稿/);
});

test('a shared root keeps its old public version out of the live team entry and copy', async () => {
  const item = { ...published, collection_id: 'team-root', version: 1, item_count: 5, team_shared: true, title: '团队目录' };
  const teamCopies = [], publicCopies = [];
  const draft = { collection_id: 'my-team-copy', owner_id: 'designer-12', version: 0, revision: 1, status: 'draft', title: '团队目录', items: [] };
  const { page, navigations } = runtime({
    listTeamCollections: async () => discoveryPage([item]),
    copyTeamCollection: async (id, input) => { teamCopies.push([id, input.owner_id]); return draft; },
    copyPublishedCollection: async (id, version) => { publicCopies.push([id, version]); return draft; },
    getCollection: async () => draft,
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.equal(page.data.discoverItems[0].isTeamCollection, true, '团队目录来源必须打本地标记');
  page.openTeamCollection(rowEvent('team-root'));
  assert.deepEqual(navigations, ['/pages/teamcollection/teamcollection?collection_id=team-root']);
  await page.copyDiscoveredCollection(rowEvent('team-root', 1));
  assert.deepEqual(teamCopies, [['team-root', 'designer-12']], '正版本的团队根仍走团队复制');
  assert.deepEqual(publicCopies, [], '不能回落到历史公开版本的复制');
});

test('the colleague feed includes published snapshots and opens and copies their original version', async () => {
  const queries = [], copies = [];
  const live = { ...published, collection_id: 'live-root', team_shared: true, version: 4 };
  const snapshot = { ...published, collection_id: 'published-child', entry_kind: 'published_snapshot' };
  const draft = { collection_id: 'my-copy', owner_id: 'designer-12', version: 0, status: 'draft', revision: 1, items: [] };
  const { page, navigations } = runtime({
    listTeamCollections: async query => {
      queries.push({ ...query });
      return query.cursor ? discoveryPage([snapshot]) : discoveryPage([live], { next_cursor: 'page-2' });
    },
    copyTeamCollection: async () => { throw new Error('不应把历史已发版本作为实时目录复制'); },
    copyPublishedCollection: async (id, version) => { copies.push([id, version]); return draft; },
    getCollection: async () => draft,
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  await page.loadDiscoverMore();
  assert.deepEqual(queries.map(q => [q.cursor, q.include_published]), [['', 1], ['page-2', 1]]);
  assert.deepEqual(Array.from(page.data.discoverItems, row => [row.collection_id, row.isTeamCollection]), [
    ['live-root', true], ['published-child', false],
  ]);
  page.openTeamCollection(rowEvent('published-child', 4));
  assert.deepEqual(navigations, [], '固定版本不能由团队实时入口打开');
  page.openReader(rowEvent('published-child', 4));
  assert.deepEqual(navigations, ['/pages/collectionreader/collectionreader?collection_id=published-child&collection_version=4']);
  await page.copyDiscoveredCollection(rowEvent('published-child', 4));
  assert.deepEqual(copies, [['published-child', 4]]);
});

test('the legacy public list keeps its fixed version reader and published copy', async () => {
  const teamCopies = [], publicCopies = [];
  const { page, navigations } = runtime({
    discoverCollections: async () => discoveryPage([published]),
    copyTeamCollection: async () => { teamCopies.push('team'); return copied; },
    copyPublishedCollection: async (id, version, input) => { publicCopies.push([id, version, input.owner_id]); return { ...copied }; },
  });
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  assert.equal(page.data.discoverItems[0].isTeamCollection, false);
  page.openReader(rowEvent(published.collection_id, published.version));
  assert.deepEqual(navigations, ['/pages/collectionreader/collectionreader?collection_id=public-source&collection_version=4']);
  await page.copyDiscoveredCollection(rowEvent(published.collection_id, published.version));
  assert.deepEqual(publicCopies, [['public-source', 4, 'designer-12']], '历史公开行继续复制固定版本');
  assert.deepEqual(teamCopies, [], '历史公开行不能误用团队复制');
});

test('an invalid fixed version cannot open as a live team collection', async () => {
  for (const fields of [{ version: 0 }, { version: 1.5 }, { version: 4, team_shared: true }]) {
    const snapshot = { ...published, entry_kind: 'published_snapshot', ...fields };
    const { page, navigations } = runtime({ listTeamCollections: async () => discoveryPage([snapshot]) });
    await page.onShow();
    await page.switchCollectionTab(tabEvent('others'));
    assert.equal(page.data.discoverItems.length, 0);
    assert.ok(page.data.discoverError);
    page.openTeamCollection(rowEvent(snapshot.collection_id));
    assert.deepEqual(navigations, []);
  }
});

test('native colleague cards separate a team V1 card with five readable notes from a historical public V4 card', { skip: !fs.existsSync(compiler) }, () => {
  const wxml = pagePath + '.wxml';
  const result = spawnSync(compiler, [wxml], { cwd: root, encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(result.stdout, context);
  const render = context.$gwx(wxml);
  const teamRow = {
    collection_id: 'team-root', title: '团队目录', version: 1, item_count: 5,
    isTeamCollection: true, team_shared: true, author_name: '好先森', dateLabel: '2026-12-03', cover_url: '',
  };
  const publicRow = {
    collection_id: 'public-source', title: '作品精选', version: 4, item_count: 4,
    author_name: '好先森', dateLabel: '2026-11-28', cover_url: '', entry_kind: 'published_snapshot',
  };
  const { page, navigations } = runtime();
  Object.assign(page, { visible: true, epoch: 1, account: 'account-a' });
  page.setData({ collectionTab: 'others', discoverItems: [teamRow, publicRow], discoverLoaded: true });
  const tree = render({
    __profileAccessMounted: true, collectionTab: 'others', discoverLoaded: true,
    discoverItems: page.data.discoverItems, ownerChoices: [{}],
  });
  const nodes = allNodes(tree);
  const cards = nodes.filter(node => String(node.attr?.class || '').split(/\s+/).includes('discover-card'));
  assert.equal(cards.length, 2);
  const card = title => cards.find(row => JSON.stringify(row).includes(title));
  const teamText = JSON.stringify(card('团队目录')), publicText = JSON.stringify(card('作品精选'));
  assert.match(teamText, /共享人：好先森/);
  assert.match(teamText, /5篇可读/);
  assert.match(teamText, /2026-12-03 更新/);
  assert.match(teamText, /打开团队合集/);
  assert.doesNotMatch(teamText, /查看公开合集|发布/);
  assert.match(publicText, /发布人：好先森/);
  assert.match(publicText, /4 项/);
  assert.match(publicText, /2026-11-28 发布/);
  assert.match(publicText, /查看已发版本\s*V4/);

  const button = (cardNode, label) => allNodes(cardNode).find(node => node.tag === 'wx-button' && JSON.stringify(node).includes(label));
  const teamButton = button(card('团队目录'), '打开团队合集');
  assert.equal(teamButton.attr.bindtap, 'openTeamCollection');
  page[teamButton.attr.bindtap]({ currentTarget: { dataset: { id: teamButton.attr['data-id'] } } });
  assert.deepEqual(navigations, ['/pages/teamcollection/teamcollection?collection_id=team-root'], '真实绑定必须进入实时团队页');
  const publicButton = button(card('作品精选'), '查看已发版本');
  assert.equal(publicButton.attr.bindtap, 'openReader');
  page[publicButton.attr.bindtap]({ currentTarget: { dataset: { id: publicButton.attr['data-id'], version: publicButton.attr['data-version'] } } });
  assert.deepEqual(navigations.at(-1), '/pages/collectionreader/collectionreader?collection_id=public-source&collection_version=4');

  const sharedOnly = JSON.stringify(render({
    __profileAccessMounted: true, collectionTab: 'others', discoverItems: [{ ...teamRow, isTeamCollection: false }], ownerChoices: [{}],
  }));
  assert.match(sharedOnly, /打开团队合集/, '本地 render 遇到 team_shared 也不能按版本退回旧卡');
  assert.doesNotMatch(sharedOnly, /查看公开合集/);
  const versionZero = JSON.stringify(render({
    __profileAccessMounted: true, collectionTab: 'others', discoverItems: [{ ...teamRow, version: 0 }], ownerChoices: [{}],
  }));
  assert.match(versionZero, /打开团队合集/);
  assert.doesNotMatch(versionZero, /查看公开合集/);
});

test('published discovery keeps the exact version item and media path of the bounded cover', async () => {
  const { page } = runtime();
  await page.onShow();
  await page.switchCollectionTab(tabEvent('others'));
  const [item] = page.data.discoverItems;
  assert.equal(item.collection_id, 'public-source');
  assert.equal(item.version, 4);
  assert.equal(item.cover_url,
    'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/project-collections/public-source/versions/4/items/0/media/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/cover');
});

test('compiled root child and colleague cover errors dispatch the bound action and render a folder', { skip: !fs.existsSync(compiler) }, () => {
  const file = pagePath + '.wxml';
  const result = spawnSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 });
  assert.equal(result.status, 0, result.stderr);
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(result.stdout, context);
  const render = context.$gwx(file);
  const { page } = runtime();
  Object.assign(page, { visible: true, epoch: 1, account: 'account-a' });
  const rows = [
    { collection_id: 'root', title: '根目录', depth: 1, cover_url: 'wxfile://root-cover' },
    { collection_id: 'child', title: '子目录', depth: 2, cover_url: 'wxfile://child-cover' },
  ];
  const colleague = { ...published, cover_url: 'https://api.jiadilingguang.com' + published.cover.url };
  page.setData({ collections: rows, directoryRows: rows, discoverItems: [colleague], ownerChoices: [{}] });
  for (const [list, items] of [['mine', rows], ['others', [colleague]]]) {
    page.setData({ collectionTab: list });
    const nodes = () => allNodes(render(page.data));
    const folderCount = () => nodes().filter(node => node.attr?.class === 'folder-icon').length;
    assert.equal(folderCount(), 0);
    for (const [index, row] of items.entries()) {
      const image = nodes().find(node => node.tag === 'wx-image' && node.attr?.['data-id'] === row.collection_id);
      assert.ok(image, row.title);
      const attrs = image.attr;
      assert.equal(attrs.src, row.cover_url);
      assert.equal(attrs['data-src'], row.cover_url);
      assert.equal(attrs['data-list'], list);
      assert.equal(attrs.binderror, 'onCollectionListCoverError');
      page[attrs.binderror]({ currentTarget: { dataset: { list: attrs['data-list'], id: attrs['data-id'], src: attrs['data-src'] } } });
      assert.equal(folderCount(), index + 1);
      assert.ok(!nodes().some(node => node.tag === 'wx-image' && node.attr?.['data-id'] === row.collection_id));
    }
  }
});
