'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { load, mount, settle } = require('./eight-history-runtime');
const { mediaURL } = require('../miniprogram/utils/project-collections-api');

const event = dataset => ({ currentTarget: { dataset } });

async function openCollectionPage(options, overrides) {
  let definition;
  const storage = { token: 'designer', userInfo: { id: 32 } };
  const wx = {
    getStorageSync: key => storage[key] || '', hideShareMenu() {},
    showToast() {}, getWindowInfo: () => ({ windowHeight: 800 }),
  };
  const api = {
    mediaURL, workbenchContext: async () => ({ owners: ['team'], owner_choices: [{ owner_id: 'team' }] }),
    listAllCollections: async () => ({ items: [], max_items: 500 }),
    listCandidates: async () => ({ items: [] }), ...overrides,
  };
  load('pages/projectcollections/projectcollections.js', { wx, Page: value => { definition = value; } }, {
    '../../utils/phase3-api': api, '../../utils/project-collections-api': api,
  });
  const page = mount(definition);
  page.onLoad(options);
  await page.onShow();
  assert.equal(page.data.error, '');
  return page;
}

test('八十条合集清理失效来源再追加指定版本，保留封面位置和协作者', async () => {
  const cover = { media_id: 'shared-photo' };
  const folder = {
    collection_id: 'collection-one', revision: 12, title: '客户方案', owner_id: 'team', parent_id: 'team-root',
    collaborators: [25, 39], cover, cover_item_index: 72,
    items: Array.from({ length: 80 }, (_, i) => ({
      content_id: 'work-' + i, content_version: 1, available: i !== 15,
      cover: i === 3 || i === 72 ? cover : undefined,
    })),
  };
  const before = structuredClone(folder), saves = [];
  const page = await openCollectionPage({ id: folder.collection_id, add_content_id: 'work-27', add_content_version: '2' }, {
    getManagedContentVersion: async (id, version) => ({
      content_id: id, version, type: 'article', status: 'published', owner_id: 'team',
    }),
    getCollection: async () => folder,
    async saveCollection(input, id) {
      saves.push({ id, ...structuredClone(input) });
      if (saves.length === 1) {
        // Only version 1 vanished between the initial read and the save.
        throw Object.assign(new Error('来源已撤回'), {
          statusCode: 404, data: { reason: 'project_collection_sources_unavailable', unavailable_items: [folder.items[27]] },
        });
      }
      return { ...input, collection_id: id, revision: 13 };
    },
  });
  assert.equal(page.data.selectedItems.length, 81);
  assert.equal(page.data.unavailableCount, 1);
  assert.equal(page.data.coverItemIndex, 72);
  assert.equal(saves.length, 0);
  const saved = await page.saveDraft();
  assert.equal(saved.revision, 13);
  assert.equal(saves.length, 2);
  for (const [i, input] of saves.entries()) {
    const expected = before.items.filter((_, index) => index !== 15 && (!i || index !== 27))
      .map(({ content_id, content_version }) => ({ content_id, content_version }));
    expected.push({ content_id: 'work-27', content_version: 2 });
    assert.deepEqual(input.items, expected);
    assert.equal(input.cover_item_index, 71 - i);
    assert.equal(input.items[input.cover_item_index].content_id, 'work-72');
    assert.deepEqual(input.collaborators, before.collaborators);
    assert.equal(input.id, folder.collection_id);
    assert.equal(input.expected_revision, 12);
    assert.equal(input.owner_id, 'team');
    assert.equal(input.parent_id, 'team-root');
  }
  assert.equal(page.data.pendingItem, null);
  assert.equal(page.data.dirty, false);
  assert.deepEqual(folder, before);
});

test('公开合集刷新到新版本后旧封面报错无效，当前失败仅替换对应行', async () => {
  const path = (id, version) => '/api/v1/miniprogram/tracking/project-collections/' + id +
    '/versions/' + version + '/items/12/media/' + 'a'.repeat(32);
  const cover = (id, version) => 'https://api.jiadilingguang.com' + path(id, version) + '/cover';
  const row = (id, version) => ({
    entry_kind: 'published_snapshot', author_id: '88', author_name: '同事', title: id,
    collection_id: id, version, item_count: 20, cover: { url: path(id, version) },
  });
  let version = 5;
  const page = await openCollectionPage({}, {
    listTeamCollections: async () => ({
      scope: 'organization', organization_id: '7',
      items: [row('public-source', version), row('public-other', 3)],
    }),
  });
  const fail = (list, src) => page.onCollectionListCoverError(event({ list, id: 'public-source', src }));
  await page.switchCollectionTab(event({ tab: 'others' }));
  const first = page.data.discoverItems[0].cover_url;
  assert.equal(first, cover('public-source', 5));
  version++;
  await page.loadDiscover();
  const fresh = cover('public-source', 6);
  fail('others', first);
  fail('mine', fresh);
  assert.deepEqual(Array.from(page.data.discoverItems, r => r.cover_url), [fresh, cover('public-other', 3)]);
  fail('others', fresh);
  const [broken, other] = page.data.discoverItems;
  assert.equal(broken.cover_url, '');
  assert.equal(broken.cover_failed, true);
  assert.equal(other.cover_url, cover('public-other', 3));
  assert.equal(broken.version, 6);
  await page.loadDiscover();
  assert.equal(page.data.discoverItems[0].cover_url, fresh);
  assert.ok(!page.data.discoverItems[0].cover_failed);
});

test('历史快照和文档缩略图跨刷新乱序返回，只显示当前列表且不下载原件', async () => {
  let page, revision = 1;
  const requests = [], originals = [];
  const wx = { getStorageSync: key => key === 'token' ? 'user' : '' };
  const snapshot = (id, host) => ({
    content_id: id, read_only: true, cover: { kind: 'image', media_id: 'legacy:' + id, url: 'https://' + host + '/thumb.jpg' },
  });
  const api = {
    workbenchAuthorization: async () => ({ allowed: true, status: 'active' }),
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['team'] }),
    listContents: async () => ({ items: [
      snapshot('known', 'static.jiadilingguang.com'), snapshot('removed', revision === 1 ? 'static.jiadilingguang.com' : 'unknown.invalid'),
      { content_id: 'document', revision, type: 'document', media: [{ kind: 'document', media_id: 'file-' + revision }] },
    ] }),
    downloadDocumentPreviewPage: (...args) => new Promise(resolve => requests.push({ args, resolve })),
    downloadWorkbenchMedia: id => originals.push(id), downloadWorkbenchCover: id => originals.push(id),
  };
  load('pages/contentworkbench/contentworkbench.js', { wx, Page: definition => { page = mount(definition); } }, {
    '../../utils/phase3-api': api,
    '../../utils/workbench-organization': require('./workbench-organization-runtime')(wx),
  });
  await page.load(true);
  await settle();
  const trusted = 'https://static.jiadilingguang.com/thumb.jpg?imageView2/2/w/480/format/jpg/q/74';
  assert.equal(page.data.items[1].cover_path, trusted);
  revision++;
  await page.load(true);
  await settle();
  assert.deepEqual(requests.map(r => r.args), [['document', 1, 'thumb'], ['document', 1, 'thumb']]);
  requests[1].resolve('wxfile://current.jpg');
  await settle();
  requests[0].resolve('wxfile://obsolete.jpg');
  await settle();
  assert.deepEqual(originals, []);
  for (const items of [page.data.items, page.data.visibleItems]) {
    assert.deepEqual(Array.from(items, item => item.cover_path), [trusted, '', 'wxfile://current.jpg']);
    assert.equal(items[2].revision, 2);
  }
});
