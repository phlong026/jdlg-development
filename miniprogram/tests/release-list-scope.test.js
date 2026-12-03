'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function releasePage() {
  let definition;
  let token = 'designer';
  const calls = [];
  const wx = { getStorageSync: () => token, request: options => calls.push(options),
    stopPullDownRefresh() {}, showToast() {} };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/pages/release/release.js'), 'utf8'), {
    Page: value => { definition = value; }, exports: {}, wx, console,
    require: () => ({ resolveAssetPath: value => value, generateRequestParams: () => ({}), paramsToHeaders: () => ({}) }),
  });
  const page = { ...definition, data: { ...definition.data, token }, setData(patch) { Object.assign(this.data, patch); } };
  const ok = (i, rows) => calls[i].success({ statusCode: 200, data: { code: 0, data: { list: rows, total: rows.length } } });
  return { page, calls, ok, switchAccount() { token = 'another-designer'; } };
}
const daysAgo = n => new Date(Date.now() - n * 86400000).toISOString();

test('late works never replace income or clear another request after an account change', async () => {
  const { page, calls, ok, switchAccount } = releasePage();
  const works = page.loadList(true);
  page.setData({ currentTab: 'income' });
  const income = page.loadList(true);
  ok(1, [{ id: 9, amount: 12, created_at: daysAgo(1) }]);
  await income;
  ok(0, [{ id: 3, name: '展厅立面', created_at: daysAgo(1) }]);
  await works;
  assert.equal(page.data.incomeRecords[0].amount, '12');
  const stale = page.loadList(true);
  switchAccount();
  calls[2].fail(new Error('旧会话'));
  await stale;
  assert.equal(page.data.listError, '');
});

test('rolling dates work against the deployed paginated API and failure can retry the same list', async () => {
  const { page, calls, ok } = releasePage();
  const rows = [{ id: 1, title: '近期', created_at: daysAgo(3) }, { id: 2, title: '上月', created_at: daysAgo(15) }];
  const week = page.loadList(true);
  ok(0, rows);
  await week;
  assert.deepEqual(Array.from(page.data.works, row => row.id), [1]);
  page.setData({ currentRange: '30d' });
  const month = page.loadList(true);
  calls[1].fail(new Error('offline'));
  await month;
  assert.ok(page.data.listError);
  const retry = page.retryList();
  assert.notEqual(calls[0].data.since, calls[2].data.since);
  ok(2, rows);
  await retry;
  assert.equal(page.data.listError, '');
  assert.deepEqual(Array.from(page.data.works, row => row.id), [1, 2]);
});
