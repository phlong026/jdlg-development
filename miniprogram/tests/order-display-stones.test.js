const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function readPage(page, extension) {
  return fs.readFileSync(path.join(__dirname, '../miniprogram/pages', page, `${page}.${extension}`), 'utf8');
}

function loadPage(name, respond) {
  let definition;
  vm.runInNewContext(readPage(name, 'js'), {
    Page(value) { definition = value; },
    exports: {}, require(request) { return request.endsWith('/order-amount') ? require('../miniprogram/utils/order-amount') : {}; }, console,
    wx: { stopPullDownRefresh() {}, request(options) { options.success({ statusCode: 200, data: { code: 0, data: respond(options.url) } }); } },
  });
  return { ...definition, data: { ...definition.data, token: 'fixture' }, getAuthHeaders() { return {}; },
    setData(values) { Object.assign(this.data, values); } };
}

test('summary, cards and order detail use normalized stones and keep the sign of debits', async () => {
  const list = loadPage('ordermanagement', url => url.endsWith('/summary')
    ? { total_amount: 108, total_stones: 1_098, month_amount: 0, month_stones: 199.9 }
    : { total: 2, list: [{ id: 1, amount: -20, amount_stones: -20 }, { id: 2, amount: 0, amount_stones: 199.9 }] });
  await list.loadSummary();
  await list.loadOrders(true);
  assert.equal(list.data.totalAmount, '1,098');
  assert.equal(list.data.monthAmount, '199.9');
  assert.equal(list.data.orders[0].amountText, '-20');
  assert.equal(list.data.orders[1].amount, 199.9);

  const detail = loadPage('orderdetail', () => ({}));
  assert.equal(detail.normalizeOrderDetail({ amount: 109, amount_stones: 1090 }).amountText, '1,090');
  assert.equal(detail.normalizeOrderDetail({ amount: -20 }).amountText, '-20');
  for (const name of ['ordermanagement', 'orderdetail']) {
    const markup = readPage(name, 'wxml');
    assert.match(markup, /灵石/);
    assert.doesNotMatch(markup, /[¥￥]|金额（元）/);
  }
});
