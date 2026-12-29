'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

// Exercise the shipped page handlers. Only the WeChat bridge and image prefetch
// transport are replaced so the test can deliver replies in a chosen order.
function openPage(name) {
  const dir = path.join(__dirname, '../miniprogram/pages', name);
  const requests = [];
  let page;
  vm.runInNewContext(fs.readFileSync(path.join(dir, name + '.js'), 'utf8'), {
    exports: {}, Page: config => { page = config; },
    require: id => id.endsWith('/perf') ? { prefetchImages() {} } : require(path.resolve(dir, id)),
    wx: {
      request: item => requests.push(item),
      getStorageSync: () => '',
      getImageInfo({ success, complete }) {
        success({ width: 640, height: 480 });
        complete();
      },
      getSystemInfoSync: () => ({}),
      showToast() {},
    },
    console: { error() {} },
  });
  page.setData = patch => require('./apply-page-data')(page.data, patch);
  function reply(index, data, code = 200) {
    requests[index].success({ statusCode: code, data: { code: code === 200 ? 0 : code, data } });
  }
  return { page, requests, reply };
}

test('名录庭院筛选翻页失败后沿用最新排序和地区，保留本地作品排序并按设计师去重', async () => {
  const { page, requests, reply } = openPage('distribution');
  const row = id => ({
    designer_user_id: id, designer_name: '设计师' + id,
    work_previews: { popular: [{ id: id * 10 }], latest: [{ id: id * 10 + 1 }] },
  });
  Object.assign(page.data, { selectedTrait: '庭院', selectedRegionText: '福建省 厦门市' });
  const first = page.onDesignerSortChange({ detail: { value: '2' } });
  reply(0, { list: Array.from({ length: 10 }, (_, i) => row(i + 1)), total: 12, filters_applied: true });
  await first;
  page.onWorkSortTap({ currentTarget: { dataset: { userId: 10, sort: 'latest' } } });
  const next = page.onLoadMoreDesigners();
  assert.equal(await page.onLoadMoreDesigners(), false);
  assert.equal(requests.length, 2);
  const params = { keyword: '', main_tab: '', specialty: '庭院', region: '福建省 厦门市', sort: 'latest', page: 2, page_size: 10 };
  assert.deepEqual({ ...requests[0].data }, { ...params, page: 1 });
  assert.deepEqual({ ...requests[1].data }, params);
  // A server without filter support must not append unfiltered rows.
  reply(1, { list: [row(97)], total: 1 });
  assert.equal(await next, false);
  assert.equal(page.data.page, 2);
  assert.equal(page.data.hasMore, true);
  assert.equal(page.data.designerCountText, '12');
  const retry = page.onLoadMoreDesigners();
  assert.deepEqual({ ...requests[2].data }, params);
  reply(2, { list: [row(10), row(11), row(12)], total: 12, filters_applied: true });
  await retry;
  assert.deepEqual(Array.from(page.data.designerCards, c => c.designerUserId), Array.from({ length: 12 }, (_, i) => i + 1));
  assert.equal(page.data.designerCards[9].works[0].id, 101);
  assert.equal(page.data.designerCards[10].works[0].id, 110);
  assert.equal(page.data.hasMore, false);
  assert.equal(requests.length, 3);
});

const snapshot = '9007199254740997';
function batch(ids, more, bound = snapshot) {
  return {
    list: ids.map(id => ({ id, main_tab: 'scene', sub_tab: 'villa', third_tab: 'garden' })),
    total: 2, has_more: more, snapshot_id: bound,
  };
}

async function exactSquare(keyword) {
  const h = openPage('template');
  h.page.exactPaging = true;
  Object.assign(h.page.data, {
    searchKeyword: keyword,
    subTabs: [{ value: 'villa', label: '别墅' }], currentSubTabIndex: 0,
    thirdTabs: [{ value: 'garden', label: '庭院' }], currentThirdTabIndex: 0,
  });
  const first = h.page.loadTemplates(true);
  h.reply(0, batch([11], true));
  await first;
  assert.deepEqual(Array.from(h.page.data.displayCards, c => c.id), [11]);
  return h;
}

test('广场连续两页撤回后排名过期，清空旧卡及首屏缓存并重新取得快照', async () => {
  const { page, requests, reply } = await exactSquare('');
  const next = page.onReachBottom();
  for (const pageNo of [2, 3]) {
    assert.equal(requests.length, pageNo);
    const request = requests[pageNo - 1];
    assert.equal(request.data.page, pageNo);
    assert.equal(request.data.snapshot_id, snapshot);
    reply(pageNo - 1, batch([], true));
    await new Promise(resolve => setImmediate(resolve));
  }
  assert.equal(requests.length, 4);
  assert.equal(requests[3].data.page, 4);
  assert.equal(requests[3].data.snapshot_id, snapshot);
  reply(3, null, 409);
  await next;
  assert.equal(page.data.listRetryMode, 'first');
  assert.equal(page.data.displayCards.length, 0);
  const retry = page.retryTemplateList();
  assert.equal(requests.length, 5);
  assert.deepEqual({ ...requests[4].data }, { ...requests[0].data });
  assert.equal(requests[4].data.page, 1);
  assert.equal(requests[4].data.snapshot_id, undefined);
  reply(4, batch([41, 42], false, '9007199254741001'));
  await retry;
  assert.deepEqual(Array.from(page.data.displayCards, c => c.id), [41, 42]);
  assert.equal(page.data.hasMore, false);
  assert.equal(requests.length, 5);
});

test('广场检索拒绝错快照和错分类，连续重试保持原关键字与大整数边界', async () => {
  const { page, requests, reply } = await exactSquare('villa');
  const unrelated = batch([62], false);
  unrelated.list[0].third_tab = 'interior';
  const expected = { ...requests[0].data, page: 2, snapshot_id: snapshot };
  assert.equal(expected.keyword, 'villa');
  assert.equal(expected.third_tab, 'garden');
  for (const [index, invalid] of [batch([61], false, '9007199254740996'), unrelated].entries()) {
    const pending = index ? page.retryTemplateList() : page.onReachBottom();
    const req = requests[index + 1];
    assert.ok(req.url.endsWith('/templates/search'));
    assert.deepEqual({ ...req.data }, expected);
    reply(index + 1, invalid);
    await pending;
    assert.equal(page.data.listRetryMode, 'more');
    assert.deepEqual(Array.from(page.data.displayCards, c => c.id), [11]);
  }
  const retry = page.retryTemplateList();
  assert.deepEqual({ ...requests[3].data }, expected);
  reply(3, batch([65], false));
  await retry;
  assert.deepEqual(Array.from(page.data.displayCards, c => c.id), [11, 65]);
  assert.equal(page.data.hasMore, false);
  assert.equal(page.data.listRetryMode, '');
  assert.equal(requests.length, 4);
});
