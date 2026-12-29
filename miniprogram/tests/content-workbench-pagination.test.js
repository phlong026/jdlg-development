'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram/pages/contentworkbench');
const tick = () => new Promise(resolve => setImmediate(resolve));
const plain = value => JSON.parse(JSON.stringify(value));

function runtime(overrides = {}) {
  let definition;
  const calls = [], patches = [];
  const api = {
    workbenchAuthorization: async () => ({ allowed: true, status: 'active' }),
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a'] }),
    mySharesContext: async () => ({ can_view: true, owners: ['owner-a'] }),
    importCapabilities: async () => ({ enabled: false, platforms: [] }),
    ...overrides,
  };
  const listContents = api.listContents;
  api.listContents = query => { calls.push({ ...query }); return listContents(query); };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'contentworkbench.js'), 'utf8'), {
    Page: value => { definition = value; }, require: () => api, setTimeout, clearTimeout, console,
    wx: { getStorageSync: () => 'account-a', hideShareMenu() {}, showToast() {}, stopPullDownRefresh() {} },
  });
  const page = Object.assign({}, definition, {
    data: plain(definition.data),
    setData(values, callback) {
      // Model the serialized data bridge, including native bracket array paths.
      const patch = plain(values);
      patches.push(patch);
      for (const [key, value] of Object.entries(patch)) {
        const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
        let target = this.data;
        for (const part of parts.slice(0, -1)) target = target[part];
        target[parts.at(-1)] = value;
      }
      if (callback) callback();
    },
  });
  return { page, calls, patches };
}

test('large article bodies and media never enter the card data bridge, and later pages append bounded patches', async () => {
  const body = '正文内容'.repeat(30000);
  const { page, patches } = runtime({ listContents: async query => {
    const offset = query.cursor ? 20 : 0;
    return {
      items: Array.from({ length: 20 }, (_, i) => ({
        content_id: 'article-' + (offset + i), title: '完整长文标题', body,
        type: 'article', status: 'draft', revision: 2,
        media: Array.from({ length: 30 }, (_, j) => ({ media_id: 'asset-' + j, url: 'https://private.example/' + body.slice(0, 200) })),
      })),
      next_cursor: query.cursor ? '' : 'second', as_of: '2026-11-25T00:00:00Z', metric_version: 'v1',
    };
  } });
  await page.load(true);
  const firstPagePatchCount = patches.length;
  await page.loadMore();
  assert.equal(page.data.items.length, 40);
  assert.equal(page.data.visibleItems.length, 40);
  assert.ok(patches.every(patch => Buffer.byteLength(JSON.stringify(patch)) < 64 * 1024));
  assert.ok(page.data.items.every(item => !('body' in item) && !('media' in item)));
  assert.ok(patches.slice(firstPagePatchCount).some(patch => Object.hasOwn(patch, 'items[20]')));
  assert.ok(patches.slice(firstPagePatchCount).every(patch => !Object.hasOwn(patch, 'items') && !Object.hasOwn(patch, 'visibleItems')));
});

test('failed load more preserves cards and cursor, manual retry is single flight, and repeated items are merged', async () => {
  let finishMore, attempts = 0;
  const { page, calls } = runtime({ listContents: async query => {
    if (!query.cursor) return { items: [{ content_id: 'a', title: '旧标题' }], next_cursor: 'second', as_of: 'snapshot', metric_version: 'v1' };
    attempts += 1;
    if (attempts === 1) throw new Error('网络暂时中断');
    return new Promise(resolve => { finishMore = resolve; });
  } });
  await page.load(true);
  await page.onReachBottom();
  assert.deepEqual(page.data.items.map(item => item.content_id), ['a']);
  assert.equal(page.data.next_cursor, 'second');
  assert.equal(page.data.loadingMore, false);
  assert.equal(page.data.error, '网络暂时中断');
  await page.onReachBottom();
  assert.equal(calls.length, 2, 'automatic loading must stop after a failure');
  const retry = page.loadMore();
  await tick();
  await page.loadMore();
  assert.equal(calls.length, 3, 'a second tap must not dispatch the same cursor again');
  finishMore({ items: [{ content_id: 'a', title: '更新标题' }, { content_id: 'b' }, { content_id: 'b' }], next_cursor: '' });
  await retry;
  assert.deepEqual(page.data.items.map(item => item.content_id), ['a', 'b']);
  assert.equal(page.data.items[0].title, '更新标题');
  assert.equal(page.data.error, '');
  assert.equal(page.data.loadingMore, false);
});

test('returning from a content page refreshes all browsed pages and preserves their snapshot and active filters', async () => {
  let generation = 'old';
  const { page, calls } = runtime({ listContents: async query => {
    const second = !!query.cursor;
    return {
      items: [{ content_id: second ? 'b' : 'a', title: generation, type: 'video' }],
      next_cursor: second ? generation + '-third' : generation + '-second',
      as_of: generation + '-snapshot', metric_version: generation + '-metrics',
    };
  } });
  page.setData({ ownerFilter: 'owner-a', searchTerm: '庭院', category: 'video', sort: 'page_views' });
  await page.load(true);
  await page.loadMore();
  generation = 'fresh';
  page.onHide();
  page.onShow();
  assert.deepEqual(page.data.items.map(item => item.content_id), ['a', 'b'], 'existing cards remain visible during refresh');
  await tick(); await tick();
  assert.deepEqual(page.data.items.map(item => [item.content_id, item.title]), [['a', 'fresh'], ['b', 'fresh']]);
  assert.equal(page.data.next_cursor, 'fresh-third');
  assert.deepEqual(page.data.snapshot, { as_of: 'fresh-snapshot', metric_version: 'fresh-metrics' });
  assert.deepEqual(calls.slice(-2), [
    { limit: 20, sort: 'page_views', cards: 1, type: 'video', content_q: '庭院', owner: 'owner-a' },
    { limit: 20, sort: 'page_views', cards: 1, type: 'video', content_q: '庭院', owner: 'owner-a', cursor: 'fresh-second', as_of: 'fresh-snapshot', metric_version: 'fresh-metrics' },
  ]);
});

test('search pagination invalidation recovers with a fresh snapshot for every sort', async () => {
  for (const sort of ['created_at', 'page_views', 'collection']) {
    let firstPages = 0;
    const { page, calls } = runtime({ listContents: async query => {
      if (query.cursor) throw Object.assign(new Error('素材搜索范围已变化，请刷新'), { statusCode: 409 });
      firstPages += 1;
      return { items: [{ content_id: firstPages === 1 ? 'old' : 'fresh' }], next_cursor: firstPages === 1 ? 'expired' : '', as_of: 'snapshot-' + firstPages };
    } });
    page.setData({ searchTerm: '庭院', sort });
    await page.load(true);
    await page.loadMore();
    assert.deepEqual(calls.map(query => query.cursor), [undefined, 'expired', undefined]);
    assert.deepEqual(page.data.items.map(item => item.content_id), ['fresh']);
    assert.equal(page.data.error, '');
  }
});

test('a server cursor that does not advance cannot create an endless load-more loop', async () => {
  const { page, calls } = runtime({ listContents: async query => ({ items: [{ content_id: query.cursor ? 'b' : 'a' }], next_cursor: 'stuck' }) });
  await page.load(true);
  await page.onReachBottom();
  assert.deepEqual(page.data.items.map(item => item.content_id), ['a']);
  assert.match(page.data.error, /分页|加载/);
  assert.equal(page.data.loadingMore, false);
  await page.onReachBottom();
  assert.equal(calls.length, 2);
});

test('waterfall columns use bounded source proportions, keep prior placements on append, and separate collection groups', async () => {
  const { page } = runtime({ listContents: async query => ({
    items: query.cursor ? [
      { content_id: 'c', collection_id: 'one', collection_title: '合集一', cover: { kind: 'image', media_id: 'c', width: 1000, height: 1 } },
      { content_id: 'd', collection_id: 'two', collection_title: '合集二' },
    ] : [
      { content_id: 'a', collection_id: 'one', collection_title: '合集一', cover: { kind: 'image', media_id: 'a', width: 100, height: 200 } },
      { content_id: 'b', collection_id: 'one', collection_title: '合集一', cover: { kind: 'image', media_id: 'b', width: 200, height: 100 } },
    ], next_cursor: query.cursor ? '' : 'second',
  }) });
  page.setData({ sort: 'collection' });
  await page.load(true);
  const previous = plain(page.data.contentGroups[0].columns);
  await page.loadMore();
  assert.equal(page.data.contentGroups.length, 2);
  assert.deepEqual(page.data.contentGroups.map(group => group.collection_heading), ['合集一', '合集二']);
  assert.ok(page.data.items.every(item => item.cover_height_rpx >= 200 && item.cover_height_rpx <= 460));
  page.data.contentGroups[0].columns.forEach((column, index) => assert.deepEqual(column.indexes.slice(0, previous[index].indexes.length), previous[index].indexes));
  const indices = page.data.contentGroups.flatMap(group => group.columns.flatMap(column => column.indexes));
  assert.deepEqual(indices.sort((a, b) => a - b), [0, 1, 2, 3]);
  const markup = fs.readFileSync(path.join(root, 'contentworkbench.wxml'), 'utf8');
  const card = fs.readFileSync(path.join(root, 'content-card.wxml'), 'utf8');
  assert.match(markup, /class="content-waterfall"/);
  assert.match(markup, /class="content-column"/);
  assert.match(card, /lazy-load="\{\{true\}\}"/);
  assert.doesNotMatch(markup + card, /<video[\s>]/);
});

test('a late import capability check cannot clear an in-flight next-page lock', async () => {
  let finishCapabilities, finishPage;
  const { page, calls } = runtime({
    listContents: async query => query.cursor ? new Promise(resolve => { finishPage = resolve; }) : { items: [{ content_id: 'a' }], next_cursor: 'second' },
    importCapabilities: () => new Promise(resolve => { finishCapabilities = resolve; }),
  });
  const first = page.load(true);
  await tick();
  const more = page.loadMore();
  await tick();
  finishCapabilities({ enabled: false, platforms: [] });
  await first;
  assert.equal(page.data.loadingMore, true);
  await page.loadMore();
  assert.equal(calls.length, 2);
  finishPage({ items: [{ content_id: 'b' }] });
  await more;
  assert.equal(page.data.loadingMore, false);
});

for (const mode of ['load more', 'quiet refresh']) {
  test(`a ${mode} response cannot restore content deleted while it was in flight`, async () => {
    let finishPage, requests = 0;
    const removed = { content_id: 'removed', revision: 1, title: '将删除的作品' };
    const { page } = runtime({
      deleteCreatedContent: async () => ({}),
      listContents: async () => {
        requests += 1;
        if (requests === 1) return { items: [removed], next_cursor: 'second' };
        return new Promise(resolve => { finishPage = resolve; });
      },
    });
    await page.load(true);
    const pending = mode === 'load more' ? page.loadMore() : page.load(true, undefined, true);
    await tick();
    await page.performContentDelete('removed', 1, page._epoch);
    assert.equal(page.data.items.length, 0);
    finishPage({ items: mode === 'quiet refresh' ? [removed, { content_id: 'next' }] : [{ content_id: 'next' }] });
    await pending;
    assert.deepEqual(page.data.items.map(item => item.content_id), ['next']);
    assert.deepEqual(page.data.visibleItems.map(item => item.content_id), ['next']);
  });
}

test('unassigned uses its own server cursor, keeps matching cards when tag labels fail and resets on leaving the filter', async () => {
  let collectionReads = 0;
  const {page, calls} = runtime({ listContents: async q => {
    const filtered = q.unassigned_only === true;
    const id = filtered ? (q.cursor ? 'remaining-second' : 'remaining-first') : 'normal-first';
    return { items: [{ content_id:id, owner_id:'owner-a', status:'draft', type:'article', title:id }],
      unassigned_only: filtered, next_cursor: q.cursor ? '' : filtered ? 'filtered-cursor' : 'normal-cursor' };
  } });
  const mixin = require('./workbench-organization-runtime')({}, {
    listAllCollections: async () => { collectionReads++; return {items:[]}; },
    listContentTags: async () => { throw new Error('标签加载失败'); },
    contentTagAssignments: async () => ({items:[]}),
  });
  Object.assign(page, mixin.methods); Object.assign(page.data, plain(mixin.data));
  await page.load(true);
  await page.toggleUnassignedFilter();
  assert.equal(calls.at(-1).unassigned_only, true);
  assert.equal(calls.at(-1).cursor, undefined);
  await page.loadMore(); await tick();
  assert.equal(calls.at(-1).cursor, 'filtered-cursor');
  assert.deepEqual(plain(page.data.visibleItems.map(r => r.content_id)), ['remaining-first','remaining-second']);
  await page.toggleUnassignedFilter();
  assert.equal(calls.at(-1).unassigned_only, undefined);
  assert.equal(calls.at(-1).cursor, undefined);
  assert.equal(collectionReads, 0);
});

for (const statusCode of [401, 403]) {
  test(`a cover ${statusCode} clears waterfall cards and rejects a pending next page until authorization is rechecked`, async () => {
    let rejectCover, finishPage, requests = 0;
    const { page } = runtime({
      // 这条线的内容封面走 downloadWorkbenchCover，被拒的桩落在它实际调用的接口上。
      downloadWorkbenchCover: () => new Promise((_resolve, reject) => { rejectCover = reject; }),
      listContents: async query => {
        requests += 1;
        if (query.cursor) return new Promise(resolve => { finishPage = resolve; });
        if (requests > 1) return { items: [{ content_id: 'renewed', owner_id: 'owner-a' }] };
        return { items: [{ content_id: 'private', owner_id: 'owner-a', cover: { kind: 'image', media_id: 'private-cover' } }], next_cursor: 'second' };
      },
    });
    await page.load(true);
    const more = page.loadMore();
    await tick();
    rejectCover(Object.assign(new Error('工作台授权已失效'), { statusCode }));
    await tick();
    assert.equal(page.data.authorization, null);
    assert.equal(statusCode === 401 ? page.data.loginRequired : page.data.denied, true);
    assert.deepEqual(page.data.items, []);
    assert.deepEqual(page.data.visibleItems, []);
    assert.deepEqual(page.data.contentGroups, []);
    finishPage({ items: [{ content_id: 'late-private', owner_id: 'owner-a' }], next_cursor: 'third' });
    await more;
    assert.deepEqual(page.data.items, []);
    assert.equal(page.data.next_cursor, '');
    await page.retry();
    assert.equal(page.data.authorization.allowed, true);
    assert.deepEqual(page.data.items.map(item => item.content_id), ['renewed']);
  });
}

for (const failRefresh of [false, true]) {
  test(`a renewed owner scope clears old cards before its catalog ${failRefresh ? 'fails' : 'arrives'}`, async () => {
  let scope = ['owner-a', 'owner-b'], finishPage, rejectPage, requests = 0;
  const { page, calls } = runtime({
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: scope }),
    listContents: async () => {
      requests += 1;
      if (requests > 1) return new Promise((resolve, reject) => { finishPage = resolve; rejectPage = reject; });
      return { items: [{ content_id: 'old-owner', owner_id: 'owner-a' }] };
    },
  });
  page.setData({ ownerFilter: 'owner-a', searchTerm: '庭院', sort: 'page_views' });
  await page.load(true);
  scope = ['owner-b'];
  page.onHide(); page.onShow();
  await tick();
  assert.deepEqual(page.data.items, []);
  assert.deepEqual(page.data.visibleItems, []);
  assert.deepEqual(page.data.contentGroups, []);
  assert.deepEqual(page.data.context.owners, ['owner-b']);
  assert.equal(page.data.ownerFilter, '');
  assert.deepEqual(calls.at(-1), { limit: 20, sort: 'page_views', cards: 1, content_q: '庭院' });
  if (failRefresh) rejectPage(new Error('目录暂时无法加载'));
  else finishPage({ items: [{ content_id: 'new-owner', owner_id: 'owner-b' }] });
  await tick();
  assert.deepEqual(page.data.items.map(item => item.content_id), failRefresh ? [] : ['new-owner']);
  if (failRefresh) {
    assert.deepEqual(page.data.visibleItems, []);
    assert.deepEqual(page.data.contentGroups, []);
    assert.equal(page.data.error, '目录暂时无法加载');
    assert.equal(page.data.ownerFilter, '');
    assert.deepEqual(page.data.context.owners, ['owner-b']);
  }
  });
}

test('return to card 80 refreshes one bounded window and the next request uses a normal 20-card cursor', async () => {
  let fresh = false;
  const {page, calls} = runtime({listContents: async query => {
    const start = Number(query.cursor || 0);
    const count = (query.window_pages || 1) * query.limit;
    return {
      items: Array.from({length:count}, (_, i)=>({content_id:'id-'+(start+i), title: fresh ? '新标题' : '原始',type:'article'})),
      as_of: fresh ? 'new-snapshot' : 'previous', metric_version:'v1', next_cursor: String(start+count),
    };
  }});
  await page.load(true);
  for(let i=0;i<3;i++)await page.loadMore();
  fresh=true;
  await page.load(true,undefined,true);
  assert.equal(calls.length,5);
  assert.equal(calls.at(-1).window_pages,4);
  assert.equal(page.data.visibleItems[79].title,'新标题');
  await page.loadMore();
  assert.equal(calls.at(-1).cursor,'80');
  assert.equal(calls.at(-1).as_of,'new-snapshot');
  assert.equal(calls.at(-1).window_pages,undefined);
  assert.equal(page.data.items.length,100);
});

test('工作台卡片只要首段摘要和封面，旧服务正文仍可回退显示',async()=>{
  const {page,calls}=runtime({listContents: async()=>({items:[
    {content_id:'modern',type:'article',body_format:'article_v2',preview_summary:'首段摘要',cover:{kind:'image',media_id:'cover'},media:[{kind:'image',media_id:'first'}]},
    {content_id:'old',type:'article',body_format:'plain',body:'旧版正文'}
  ]})});
  await page.load(true);
  assert.equal(calls[0].cards,1);
  assert.equal(page.data.items[0].preview_summary,'首段摘要');
  assert.equal(page.data.items[0].cover.fallback_id,'first');
  assert.equal(page.data.items[1].preview_summary,'旧版正文');
});

test('an authorized context can include the first card window, including active filters and return depth', async () => {
  const queries = [];
  const items = Array.from({ length: 100 }, (_, i) => ({ content_id: 'card-' + i, type: 'video', title: String(i) }));
  const { page, calls, patches } = runtime({
    workbenchContext: async query => {
      queries.push(plain(query || {}));
      const size = (query?.window_pages || 1) * 20;
      return { enabled: true, can_manage: true, owners: ['owner-a'], first_cards: {
        items: items.slice(0, size), next_cursor: String(size), as_of: 'window-' + size, metric_version: 'v1',
      }};
    },
    listContents: async query => {
      assert.ok(query.cursor, 'the first page is already in the authenticated context');
      const offset = Number(query.cursor);
      return { items: items.slice(offset, offset + 20), next_cursor: String(offset + 20), as_of: query.as_of, metric_version: 'v1' };
    },
  });
  page.setData({ ownerFilter: 'owner-a', category: 'video', sort: 'page_views', searchTerm: '院落' });
  await page.load(true);
  assert.equal(page.data.visibleItems.length, 20);
  assert.equal(calls.length, 0);
  for (let i = 0; i < 3; i++) await page.loadMore();
  items[79].title = '刷新';
  await page.load(true, undefined, true);
  const query = { limit: 20, sort: 'page_views', cards: 1, type: 'video', content_q: '院落', owner: 'owner-a' };
  assert.deepEqual(queries, [query, { ...query, window_pages: 4 }]);
  assert.equal(page.data.visibleItems[79].title, '刷新');
  assert.deepEqual(calls.map(call => call.cursor), ['20', '40', '60']);
  assert.equal(page.data.snapshot.as_of, 'window-80');
  assert.equal(page.data.next_cursor, '80');
  assert.ok(patches.every(p => !p.context?.first_cards), 'nested result is not transferred twice');
});

test('the context never requests cards from import mode, and revoked ownership discards a previously requested window', async () => {
  let request;
  const { page, calls } = runtime({
    workbenchContext: async query => {
      request = query;
      return { enabled: true, can_manage: true, owners: ['owner-b'], first_cards: {items: [{content_id: 'old'}]} };
    },
    listContents: async () => ({ items: [{ content_id: 'new' }] }),
  });
  page.setData({ ownerFilter: 'owner-a', context: { owners: ['owner-a'] } });
  await page.load(true, undefined, true);
  assert.equal(request.owner, 'owner-a');
  assert.equal(calls[0].owner, undefined);
  assert.deepEqual(page.data.visibleItems.map(item => item.content_id), ['new']);
  page.setData({ view: 'import' });
  await page.load(true);
  assert.equal(request, undefined);
});

test('a failed first window keeps only still-authorized cards and never retries the same list silently', async () => {
  let owners = ['owner-a'], failure;
  const { page, calls } = runtime({
    workbenchContext: async () => ({
      enabled: true, can_manage: true, owners,
      ...(failure ? { first_cards_error: failure } : { first_cards: { items: [{ content_id: 'kept', title: '旧标题' }] } }),
    }),
    listContents: async () => ({ items: [] }),
  });
  await page.load(true);
  failure = { code: 503, msg: '暂不可用' };
  await page.load(true, undefined, true);
  assert.equal(page.data.error, '暂不可用');
  assert.equal(page.data.items[0].content_id, 'kept');
  assert.equal(page._refreshFailed, true);
  owners = ['owner-b'];
  await page.load(true, undefined, true);
  assert.equal(page.data.items.length, 0);
  assert.equal(calls.length, 0);
  failure = { code: 403, msg: '不可访问' };
  await page.load(true, undefined, true);
  assert.equal(page.data.denied, true);
});

test('video cover authorization failures revoke the same private cards as image failures', async () => {
  let rejectVideo;
  const { page } = runtime({
    listContents: async () => ({ items: [{ content_id: 'video', type: 'video', owner_id: 'owner-a' }] }),
    downloadWorkbenchContentPreviewCover: () => new Promise((_resolve, reject) => { rejectVideo = reject; }),
  });
  await page.load(true);
  rejectVideo(Object.assign(new Error('无权访问'), { statusCode: 403 }));
  await tick();
  assert.equal(page.data.denied, true);
  assert.equal(page.data.items.length, 0);
  assert.equal(page.data.visibleItems.length, 0);
});
