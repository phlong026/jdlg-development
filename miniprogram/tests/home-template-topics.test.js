'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const { compileReader } = require('../scripts/compile-content-reader');
const applyPageData = require('./apply-page-data');

const square = path.join(__dirname, '../miniprogram/pages/template/template');
const tick = () => new Promise(resolve => setImmediate(resolve));
const config = {
  // 刻意调整顺序。线上 villa_exterior 已是展板设计，不能凭旧编号跳到乡墅。
  main_tabs: [{ value: 'scene', label: '场景' }, { value: 'style', label: '乡墅' }],
  sub_tabs: [
    { parent: 'style', value: 'modern', label: '现代风格' },
    { parent: 'scene', value: 'garden', label: '花园庭院' },
    { parent: 'scene', value: 'creative', label: '文创产品' },
    { parent: 'scene', value: 'renovation', label: '改造翻新' },
    { parent: 'scene', value: 'design_assist', label: '设计辅助' },
    { parent: 'scene', value: 'villa_exterior', label: '展板设计' },
  ],
  third_tabs: [{ parent: 'modern', value: 'minimal', label: '极简' }],
};
const rows = [
  ['style', 'modern', 2], ['scene', 'garden', 1], ['scene', 'renovation', 13],
  ['scene', 'design_assist', 6], ['scene', 'creative', 5], ['scene', 'villa_exterior', 4],
].flatMap(([main_tab, sub_tab, count], group) => Array.from({ length: count }, (_, i) => ({
  id: group * 100 + i + 1, name: sub_tab + i, main_tab, sub_tab, thumbnail: 'https://example.org/card.png',
})));

function harness(topic, tabs = config) {
  const globalData = {};
  if (topic) globalData.homeTemplateEntry = { topic };
  const pending = [], notices = [], visits = [], scrolls = [];
  let page;
  vm.runInNewContext(fs.readFileSync(square + '.js', 'utf8'), {
    exports: {}, console, getApp: () => ({ globalData }), Page: p => { page = p; },
    require: () => ({ normalizeCosUrl: x => x, resolveAssetPath: x => x, prefetchImages: () => {} }),
    wx: {
      getWindowInfo: () => ({}), getImageInfo() {}, request: req => pending.push(req),
      showToast: opts => notices.push(opts.title), navigateTo: opts => visits.push(opts.url),
      pageScrollTo: opts => scrolls.push(opts.scrollTop),
    },
  });
  page.setData = (values, callback) => { applyPageData(page.data, values); callback?.(); };
  function respond(req) {
    let data = tabs;
    if (!req.url.endsWith('/tab-config')) {
      const { main_tab, sub_tab, page: number, page_size } = req.data;
      const matches = rows.filter(t => (!main_tab || t.main_tab === main_tab) && (!sub_tab || t.sub_tab === sub_tab));
      data = { total: matches.length, list: matches.slice((number - 1) * page_size, number * page_size) };
    }
    req.success({ statusCode: 200, data: { code: 0, data } });
  }
  async function flush() {
    while (pending.length) {
      pending.splice(0).forEach(respond);
      await tick();
    }
  }
  page.onLoad();
  page.onShow();
  return {
    page, globalData, pending, notices, visits, scrolls, respond, flush,
    ids: () => Array.from(page.data.displayCards, item => item.id),
    open(next) { globalData.homeTemplateEntry = { topic: next }; page.onShow(); },
  };
}

test('模板页源码、运行文件同步，二级分类横向可见', () => {
  assert.equal(compileReader(fs.readFileSync(square + '.ts', 'utf8'), square + '.ts'), fs.readFileSync(square + '.js', 'utf8'));
  const markup = fs.readFileSync(square + '.wxml', 'utf8');
  assert.match(markup, /scroll-into-view="[^"]*currentSubTabIndex/);
});

test('乡村别墅跳到乡墅全部，返回时保留用户后来选择的子类和滚动位置', async () => {
  const h = harness('villa');
  await h.flush();
  assert.equal(h.page.getCurrentMainTab().label, '乡墅');
  assert.equal(h.page.getCurrentSubTab().label, '全部');
  assert.deepEqual(h.ids(), [1, 2]);
  assert.equal(h.globalData.homeTemplateEntry, undefined);
  await h.page.onSubTabTap({ currentTarget: { dataset: { index: 1 } } });
  await h.flush();
  const scrollCount = h.scrolls.length;
  h.page.onShow();
  assert.equal(h.page.getCurrentSubTab().value, 'modern');
  assert.equal(h.pending.length, 0);
  assert.equal(h.scrolls.length, scrollCount);
});

test('城市更新覆盖缓存页的搜索、三级标签和在途旧请求，分页后能重新从第一屏打开', async () => {
  const h = harness();
  h.respond(h.pending.shift());
  await tick();
  const old = h.pending.shift();
  Object.assign(h.page.data, { searchInputValue: '旧', searchKeyword: '旧', currentThirdTabIndex: 1,
    thirdTabs: [{ value: 'a' }, { value: 'b' }], page: 8, listRetryMode: 'more' });
  h.open('renovation');
  await h.flush();
  h.respond(old);
  await tick();
  assert.equal(h.page.getCurrentSubTab().label, '改造翻新');
  assert.equal(h.page.data.searchKeyword + h.page.data.searchInputValue, '');
  assert.equal(h.page.data.currentThirdTabIndex, -1);
  assert.equal(h.page.data.listRetryMode, '');
  assert.equal(h.ids().length, 12);
  assert.ok(h.ids().every(id => id > 200 && id <= 213));
  const more = h.page.onReachBottom();
  await h.flush();
  await more;
  assert.equal(h.ids().length, 13);
  h.open('renovation');
  await h.flush();
  assert.equal(h.ids().length, 12);
  assert.equal(h.scrolls.at(-1), 0);
});

test('综合设计首屏混排三类，翻页无重漏，搜索和详情仍限制在该专题', async () => {
  const h = harness('design');
  await h.flush();
  assert.equal(h.page.getCurrentMainTab().value, 'scene');
  assert.equal(h.page.getCurrentSubTab().label, '综合设计');
  assert.deepEqual([...new Set(h.ids().map(id => Math.floor(id / 100)))].sort(), [3, 4, 5]);
  const more = h.page.onReachBottom();
  await h.flush();
  await more;
  assert.deepEqual(h.ids().sort((a, b) => a - b), rows.filter(row => row.id > 300).map(row => row.id));
  assert.equal(h.page.data.hasMore, false);
  h.page.onSearchInput({ detail: { value: '设计' } });
  h.page.onSearchConfirm();
  assert.match(h.pending[0].url, /templates\/search$/);
  await h.flush();
  assert.equal(h.ids().length, 12);
  assert.ok(h.ids().every(id => id > 300));
  const id = h.ids()[0];
  h.page.onCardTap({ currentTarget: { dataset: { id, targetType: 'template' } } });
  assert.equal(h.visits[0], '/pages/templatesquaredetails/templatesquaredetails?id=' + id);
  h.open('villa');
  await h.flush();
  assert.deepEqual(h.ids(), [1, 2]);
});

test('综合设计根据后台分类含义聚合，不能把旧的乡墅外观混入展板', async () => {
  const h = harness('design', { ...config, sub_tabs: config.sub_tabs.map(t =>
    t.value === 'villa_exterior' ? { ...t, label: '乡墅外观' } : t) });
  await h.flush();
  assert.ok(h.ids().length > 0);
  assert.ok(h.ids().every(id => id > 300 && id <= 405));
});

test('分类未配置时给出提示，不静默打开展板设计或上次筛选', async () => {
  const h = harness('villa', { ...config, main_tabs: [{ value: 'scene', label: '场景' }] });
  await h.flush();
  assert.equal(h.globalData.homeTemplateEntry, undefined);
  assert.ok(h.notices.length || h.page.data.listRetryMode);
  assert.notEqual(h.page.getCurrentSubTab()?.label, '展板设计');
});

test('底栏先遇到配置故障，首页再进入能重取分类，失败重试仍停留在目标专题', async () => {
  const h = harness();
  h.pending.shift().fail();
  await tick();
  await h.flush();
  h.open('renovation');
  const retryConfig = h.pending.shift();
  assert.match(retryConfig?.url || '', /tab-config$/);
  retryConfig.success({ statusCode: 200, data: { code: 0, data: { main_tabs: config.main_tabs } } });
  await tick();
  assert.equal(h.page.data.listRetryMode, 'config');
  assert.deepEqual(h.ids(), []);
  const retry = h.page.retryTemplateList();
  await h.flush();
  await retry;
  assert.equal(h.page.getCurrentSubTab().value, 'renovation');
  assert.equal(h.ids().length, 12);
});

test('改造翻新重编号后使用实际二级标签，跳过未分类空页且下一次加载不重复', async () => {
  const h = harness('renovation', { ...config, sub_tabs: config.sub_tabs.map(t =>
    t.label === '改造翻新' ? { ...t, value: 'old_city' } : t) });
  h.respond(h.pending.shift());
  await tick();
  const first = h.pending.shift();
  assert.equal(first.data.sub_tab, 'old_city');
  first.success({ statusCode: 200, data: { code: 0, data: { total: 28, list: Array.from({ length: 12 },
    (_, id) => ({ id, main_tab: 'scene', sub_tab: '' })) } } });
  await tick();
  assert.equal(h.pending[0]?.data.page, 2);
  h.pending.shift().success({ statusCode: 200, data: { code: 0, data: { total: 28, list: [
    { id: 503, name: '城市更新', main_tab: 'scene', sub_tab: 'old_city' },
  ] } } });
  await tick();
  assert.deepEqual(h.ids(), [503]);
  assert.equal(h.page.data.page, 3);
  h.open('renovation');
  assert.equal(h.page.data.page, 3);
});

test('专题缺一个分组时整页可重试，不混入半页内容', async () => {
  const h = harness('design');
  h.respond(h.pending.shift());
  await tick();
  h.pending.shift().fail();
  await h.flush();
  assert.deepEqual(h.ids(), []);
  assert.equal(h.page.data.listRetryMode, 'first');
  const retry = h.page.retryTemplateList();
  await h.flush();
  await retry;
  assert.equal(h.ids().length, 12);
  assert.equal(h.page.getCurrentSubTab().label, '综合设计');
});

test('设计师入口也能打断上个首页专题，迟到的三组数据不会覆盖它', async () => {
  const h = harness('design');
  h.respond(h.pending.shift());
  await tick();
  const old = h.pending.splice(0);
  h.globalData.designerTemplateEntry = 'scene';
  h.page.onShow();
  await h.flush();
  old.forEach(h.respond);
  await tick();
  assert.equal(h.globalData.designerTemplateEntry, undefined);
  assert.equal(h.page.getCurrentSubTab().label, '全部');
  assert.ok(h.ids().includes(101));
});
