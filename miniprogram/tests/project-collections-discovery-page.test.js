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
function deferred() { let resolve; const promise = new Promise(done => { resolve = done; }); return { promise, resolve }; }
const discoveryPage = (items = [published], extra = {}) => ({ scope: 'organization', organization_id: '1', items, ...extra });
const membersPage = (items = [{ member_id: '43', display_name: '好先森' }], extra = {}) => ({ organization_id: '1', items, next_cursor: '', ...extra });

function runtime(overrides = {}) {
  let definition, token = 'account-a', key = 0;
  const navigations = [];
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
  return { page, navigations, switchAccount() { token = 'account-b'; } };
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
  assert.match(tree, /查看公开合集/);
  assert.match(tree, /复制到我的合集/);
  assert.match(tree, /cover\/public-source/);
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
    collections: [{ collection_id: 'root-with-cover' }],
    directoryRows: [
      { collection_id: 'root-with-cover', depth: 1, title: '建筑', total_count: 2, child_count: 1, cover_url: 'wxfile://root-cover', statusLabel: '已发布', updatedLabel: '2026-12-03 09:00' },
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
