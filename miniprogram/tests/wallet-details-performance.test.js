'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function fixture() {
  const pending = [];
  let page;
  const wx = {
    getStorageSync: key => key === 'token' ? 'wallet-token' : '',
    showToast() {},
    stopPullDownRefresh() {},
    request(options) { pending.push(options); },
  };
  const prefetch = {
    takeStoneDetailsPrefetch: () => null,
  };
  const helpers = {
    generateRequestParams: (token, body) => ({ token, body }),
    paramsToHeaders: value => value,
    getCachedDeviceFingerprint: () => '',
    generateDeviceFingerprint: () => Promise.resolve('fixture-device'),
    cacheDeviceFingerprint() {},
  };
  vm.runInNewContext(
    fs.readFileSync(path.resolve(__dirname, '../miniprogram/pages/lingshidetails/lingshidetails.js'), 'utf8'),
    {
      wx,
      Page: definition => { page = definition; },
      require: request => String(request).includes('wallet-details-prefetch') ? prefetch : helpers,
      exports: {},
      module: { exports: {} },
      console: { error() {} },
    },
  );
  page.setData = values => Object.assign(page.data, values);
  const respond = (request, data, statusCode = 200) => request.success({ statusCode, data: { code: 0, data } });
  return { page, pending, respond };
}

test('wallet detail rows start before device fingerprint and use bounded pagination', async () => {
  const { page, pending, respond } = fixture();
  page.onLoad();
  assert.equal(pending.length, 2, 'records and summary should start without fingerprint');
  const recordsRequest = pending.find(request => request.url.includes('/details'));
  assert.ok(recordsRequest, 'records request should start before fingerprint generation');
  assert.equal(recordsRequest.data.fast, true);
  respond(recordsRequest, { list: [{ id: 3, type: 'recharge', amount: 2 }], has_more: true });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.records.length, 1);
  assert.equal(page.data.hasMore, true);
});

test('wallet detail keeps compatibility with exact-total responses', async () => {
  const { page, pending, respond } = fixture();
  page.initToken();
  const loading = page.loadRecords(true);
  assert.equal(pending.length, 1);
  respond(pending[0], { list: [{ id: 4, type: 'consume', amount: 3 }], total: 21 });
  await loading;
  assert.equal(page.data.records.length, 1);
  assert.equal(page.data.hasMore, true);
});

test('wallet detail trusts has_more when provided and does not derive a stale total', async () => {
  const { page, pending, respond } = fixture();
  page.initToken();
  const loading = page.loadRecords(true);
  respond(pending[0], { list: [{ id: 5, type: 'consume', amount: 3 }], total: 21, has_more: false });
  await loading;
  assert.equal(page.data.hasMore, false);
});

test('wallet navigation hands off only the same-token detail request', async () => {
  const modulePath = path.resolve(__dirname, '../miniprogram/utils/wallet-details-prefetch.js');
  delete require.cache[modulePath];
  const requests = [];
  global.wx = { request: options => requests.push(options) };
  const handoff = require(modulePath);
  const first = handoff.prefetchStoneDetails('wallet-token');
  assert.equal(requests.length, 1);
  assert.equal(requests[0].data.fast, true);
  assert.strictEqual(handoff.takeStoneDetailsPrefetch('other-token'), null);
  // A mismatched take clears the single-use entry. A later request starts
  // independently instead of exposing the previous account's response.
  const second = handoff.prefetchStoneDetails('wallet-token');
  assert.notStrictEqual(second, first);
  requests[1].success({ statusCode: 200, data: { code: 0, data: { list: [], has_more: false } } });
  assert.deepEqual(await second, { list: [], has_more: false });
  handoff.clearStoneDetailsPrefetch();
  delete global.wx;
});

function gatedWallet() {
  const requests = [], notices = [];
  const storage = { token: 'A', userInfo: { id: 7 } };
  const wx = {
    getStorageSync: key => storage[key],
    request: options => requests.push(options),
    showToast: options => notices.push(options),
    stopPullDownRefresh() {},
  };
  const helpers = {
    generateRequestParams: (token, body) => ({ token, body }),
    paramsToHeaders: params => params,
    getCachedDeviceFingerprint: () => 'wallet-device',
  };
  let definition;
  const load = name => {
    const module = { exports: {} };
    const filename = path.resolve(__dirname, '../miniprogram', name);
    vm.runInNewContext(fs.readFileSync(filename, 'utf8'), {
      wx, module, exports: module.exports, setTimeout, clearTimeout,
      Page: page => { definition = page; },
      require: id => id.endsWith('wallet-details-prefetch') ? prefetch : helpers,
      console: { error() {} },
    });
    return module.exports;
  };
  const prefetch = load('utils/wallet-details-prefetch.js');
  const profile = load('utils/profile-access.js');
  load('pages/lingshidetails/lingshidetails.js');
  const wrapped = profile.wrapProfileAccess(definition);
  const page = {
    ...wrapped, route: 'pages/lingshidetails/lingshidetails',
    data: JSON.parse(JSON.stringify(wrapped.data)),
    selectComponent: () => ({ check() {}, setData() {} }),
    setData(values, callback) { Object.assign(this.data, values); callback?.call(this); },
  };
  const grant = () => page.onProfileAccessGranted({ detail: { token: storage.token, profile: storage.userInfo } });
  const open = (handoff = true) => {
    if (handoff) prefetch.prefetchStoneDetails(storage.token);
    page.onLoad({}); page.onShow(); page.onReady(); grant();
  };
  const change = (token, id) => {
    page.onHide();
    storage.token = token;
    storage.userInfo = { id };
    page.onShow(); grant();
  };
  const find = (token, suffix, n = 0) => {
    const hit = requests.filter(r => r.header.token === token && r.url.endsWith('/' + suffix))[n];
    assert.ok(hit, 'missing ' + token + ' ' + suffix + ' #' + n);
    return hit;
  };
  function respond(request, id, more = false) {
    const data = request.url.endsWith('/summary') ? { balance: id, recent_gain: id } :
      { list: [{ id, type: 'recharge', amount: id }], has_more: more };
    request.success({ statusCode: 200, data: { code: 0, data } });
  }
  return { page, open, change, find, respond, notices, requests };
}

const nextTick = () => new Promise(resolve => setImmediate(resolve));

for (const handoff of [true, false]) {
  test('wallet ignores previous account details and balance after reauthorization, prefetch=' + handoff, async () => {
    const { page, open, change, find, respond, requests } = gatedWallet();
    open(handoff);
    assert.equal(requests.length, 2);
    change('B', 8);
    respond(find('B', 'details'), 22);
    respond(find('B', 'summary'), 22);
    await nextTick();
    respond(find('A', 'details'), 11);
    respond(find('A', 'summary'), 11);
    await nextTick();
    assert.equal(page.data.token, 'B');
    assert.equal(page.data.records[0].id, 22);
    assert.equal(page.data.balance, 22);
    assert.equal(requests.length, 4);
  });
}

test('old handoff failures cannot send a second request using a new wallet token', async () => {
  const { open, change, find, requests, page, notices } = gatedWallet();
  open();
  change('B', 8);
  find('A', 'details').fail(new Error('old'));
  await nextTick();
  assert.equal(requests.length, 4);
  assert.equal(notices.length, 0);
  assert.equal(page.data.loading, true);
});

test('same-account renewal reloads details with the new credential and rejects stale responses', async () => {
  const { page, open, change, find, respond } = gatedWallet();
  open();
  change('renewed', 7);
  respond(find('A', 'details'), 11);
  await nextTick();
  assert.equal(page.data.records.length, 0);
  respond(find('renewed', 'details'), 33);
  respond(find('renewed', 'summary'), 33);
  await nextTick();
  assert.equal(page.data.records[0].id, 33);
  assert.equal(page.data.balance, 33);
});

test('late page and same-filter refresh cannot overwrite a newer wallet result or finish its spinner', async () => {
  const { page, open, find, respond } = gatedWallet();
  open();
  respond(find('A', 'details'), 1, true);
  await nextTick();
  page.onReachBottom();
  page.onFilterTap({ currentTarget: { dataset: { type: 'recharge' } } });
  page.onPullDownRefresh();
  const newest = find('A', 'details', 3);
  assert.equal(newest.data.type, 'recharge');
  respond(find('A', 'details', 1), 2);
  await nextTick();
  assert.equal(page.data.loading, true);
  assert.equal(page.data.records.length, 0);
  respond(newest, 4);
  respond(find('A', 'summary', 1), 4);
  await nextTick();
  respond(find('A', 'details', 2), 3);
  respond(find('A', 'summary'), 1);
  await nextTick();
  assert.equal(page.data.records.length, 1);
  assert.equal(page.data.records[0].id, 4);
  assert.equal(page.data.balance, 4);
  assert.equal(page.data.loading, false);
});

test('unloading a wallet invalidates errors, fallback and state updates', async () => {
  const { page, open, find, respond, requests, notices } = gatedWallet();
  open();
  page.onUnload();
  const state = JSON.stringify(page.data);
  find('A', 'details').fail(new Error('unloaded'));
  respond(find('A', 'summary'), 8);
  await nextTick();
  assert.equal(requests.length, 2);
  assert.equal(JSON.stringify(page.data), state);
  assert.equal(notices.length, 0);
});

test('current handoff failure still uses exactly one signed fallback', async () => {
  const { open, find, respond, requests, page } = gatedWallet();
  open();
  find('A', 'details').fail(new Error('network'));
  await nextTick();
  const fallback = find('A', 'details', 1);
  assert.equal(fallback.header.body.fast, true);
  respond(fallback, 5);
  await nextTick();
  assert.equal(requests.length, 3);
  assert.equal(page.data.records[0].id, 5);
});

test('refund reversals are debits in both wallet views while returned stones remain credits', async () => {
  const { page, pending, respond } = fixture();
  const data = { list: [
    { id: 1, type: 'refund_deduct', amount: 50, scene_desc: '虚拟支付退款扣回' },
    { id: 2, type: 'task', amount: 20, scene_desc: '出图失败退款' },
  ], total: 2 };
  let wallet;
  vm.runInNewContext(fs.readFileSync(path.resolve(__dirname, '../miniprogram/pages/wallet/wallet.js'), 'utf8'), {
    Page: definition => { wallet = definition; }, exports: {}, module: { exports: {} },
  });
  page.initToken();
  const reading = page.loadRecords(true);
  respond(pending[0], data);
  await reading;
  for (const records of [wallet.recordsData(data).records, page.data.records]) {
    assert.equal(records[0].amountText, '-50');
    assert.equal(records[0].amountClass, 'minus');
    assert.equal(records[0].title, '退款扣回');
    assert.equal(records[1].amountText, '+20');
    assert.equal(records[1].amountClass, 'plus');
  }
});
