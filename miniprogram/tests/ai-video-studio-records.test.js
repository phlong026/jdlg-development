'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const recordsPath = path.join(__dirname, '../miniprogram/pages/aivideostudio/records.js');
const recordsSource = fs.readFileSync(recordsPath, 'utf8');
const today = new Date(2026, 11, 9, 12);

function mount(api = {}, wx = {}) {
  class FixedDate extends Date {
    constructor(value) {
      if (arguments.length) super(value);
      else super(today.getTime());
    }
  }
  let page;
  vm.runInNewContext(recordsSource, {
    Date: FixedDate,
    Page(value) { page = value; },
    require() { return api; },
    wx: { getStorageSync: () => 'token', ...wx },
  });
  page._token = 'token';
  page.setData = (patch, done) => {
    Object.assign(page.data, patch);
    if (done) done();
  };
  return page;
}

const event = dataset => ({ currentTarget: { dataset } });
const localTime = (day, hour, minute) => new Date(2026, 11, day, hour, minute).toISOString();

test('records group adjacent pages by local day and keep real status, poster and old timestamps', async () => {
  const page = mount({
    ORIGIN: 'https://example.com',
    listBatches: async ({ page }) => page === 1
      ? { has_more: true, items: [
        { batch_id: 'first', status: 'completed', created_at: localTime(9, 0, 12), poster_url: '/media/poster.jpg' },
        { batch_id: 'second', status: 'running', updated_at: localTime(8, 23, 58) },
      ] }
      : { has_more: false, items: [
        { batch_id: 'second', updated_at: localTime(8, 23, 58) },
        { batch_id: 'third', status: 'failed', updated_at: 'invalid', created_at: localTime(8, 22, 7) },
        { batch_id: 'legacy', status: 'cancelled' },
      ] },
  });

  await page.load();
  await page.loadMore();

  assert.deepEqual(Array.from(page.data.groups, group => group.label), ['今天', '昨天', '日期未知']);
  assert.deepEqual(Array.from(page.data.groups[1].items, item => item.id), ['second', 'third']);
  assert.deepEqual(Array.from(page.data.items, item => item.status_label), ['已完成', '生成中', '失败', '已取消']);
  assert.equal(page.data.items[0].time_label, '00:12');
  assert.equal(page.data.items[0].poster_url, 'https://example.com/media/poster.jpg');
  assert.equal(page.data.items[1].poster_url, '');
  assert.equal(page.data.items[2].time_label, '22:07');
  assert.equal(page.data.hasMore, false);
});

test('records keep rendered groups on append failure and retry the same page', async () => {
  const calls = [];
  let fail = true;
  const page = mount({ listBatches: async ({ page }) => {
    calls.push(page);
    if (page === 2 && fail) throw new Error('请求超时');
    return { has_more: page === 1, items: [{ batch_id: 'batch-' + page }] };
  } });

  await page.load();
  await page.loadMore();
  assert.equal(page.data.groups[0].items.length, 1);
  assert.equal(page.data.moreError, '请求超时');
  assert.equal(page.data.loadingMore, false);

  fail = false;
  await page.loadMore();
  assert.deepEqual(calls, [1, 2, 2]);
  assert.equal(page.data.groups[0].items.length, 2);
  assert.equal(page.data.moreError, '');
});

test('records preserve a reopened draft and encode other task and draft links', async () => {
  const opened = [];
  const page = mount({
    listDrafts: async () => ({ items: [{ draft_id: 17 }, { draft_id: 'draft / 2' }] }),
    listBatches: async () => ({ items: [{ batch_id: 'batch / 3' }] }),
  }, { navigateBack: () => opened.push('back'), navigateTo: e => opened.push(e.url) });

  page.onLoad({ tab: 'drafts', return_draft_id: '17' });
  await page.load();
  page.open(event({ id: '17' }));
  page.open(event({ id: 'draft / 2' }));
  page.open(event({ id: 'absent' }));
  page.switchTab(event({ tab: 'batches' }));
  await page.load();
  page.open(event({ id: 'batch / 3' }));

  assert.deepEqual(opened, [
    'back',
    '/pages/aivideostudio/generate?draft_id=draft%20%2F%202',
    '/pages/aivideostudio/detail?batch_id=batch%20%2F%203',
  ]);
});
