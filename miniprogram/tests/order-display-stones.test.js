const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function readPage(page, extension) {
  return fs.readFileSync(path.join(__dirname, '../miniprogram/pages', page, `${page}.${extension}`), 'utf8');
}

function loadPage(name, respond, wxOverrides = {}) {
  let definition;
  vm.runInNewContext(readPage(name, 'js'), {
    Page(value) { definition = value; },
    exports: {}, require(request) {
      if (request.endsWith('/order-amount')) return require('../miniprogram/utils/order-amount');
      if (request.endsWith('/content-moderation-message')) return require('../miniprogram/utils/content-moderation-message');
      return {};
    }, console,
    wx: { stopPullDownRefresh() {}, request(options) { options.success({ statusCode: 200, data: { code: 0, data: respond(options.url) } }); }, ...wxOverrides },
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

test('order review moderation preserves the form and renders a safe explanation', async () => {
  for (const [statusCode, message] of [
    [422, '内容含违规信息，请修改后重试'],
    [503, '内容审核暂不可用，请稍后重试'],
    [0, '评价结果未确认，请先刷新核对'],
  ]) {
    const toasts = [];
    const reviewForm = { orderId: 15, orderTitle: '设计服务', rating: 5, content: '评价草稿' };
    const page = loadPage('ordermanagement', () => assert.fail('Unexpected request'), {
      request(options) {
        assert.equal(options.timeout, 30000);
        assert.equal(options.method, 'POST');
        assert.match(options.url, /orders\/15\/review$/);
        assert.equal(options.data.content, reviewForm.content);
        if (!statusCode) return options.fail({ errMsg: 'request:fail timeout' });
        options.success({ statusCode, data: { code: statusCode, msg: 'provider details' } });
      },
      showToast(options) { toasts.push(options.title); },
    });
    Object.assign(page.data, { showReviewModal: true, reviewForm });
    await page.submitReview();
    assert.deepEqual(toasts, [message]);
    assert.equal(page.data.reviewForm, reviewForm);
    assert.equal(page.data.showReviewModal, true);
    assert.equal(page.data.reviewSubmitting, false);
  }
});
