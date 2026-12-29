'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const tick = () => new Promise(resolve => setImmediate(resolve));
function fixture(name, overrides = {}) {
  const pending = [], dialogs = [], toasts = [];
  let token = 'account-A', page;
  const tools = { generateRequestParams:()=>({}), paramsToHeaders:()=>({}), getCachedDeviceFingerprint:()=>'fixture',
    formatOrderStones:String,resolveAssetPath:x=>x,normalizeCosUrl:x=>x, ...overrides };
  const wx = {getStorageSync:()=>token, hideShareMenu(){}, stopPullDownRefresh(){}, showLoading(){}, hideLoading(){},
    showToast: value => toasts.push(value.title), showModal: options => dialogs.push(options), request:options=>pending.push(options)};
  vm.runInNewContext(fs.readFileSync(path.resolve(__dirname,'../miniprogram/pages',name,name+'.js'),'utf8'),{
    wx, Page:d=>{page=d;}, require:()=>tools, exports:{}, console:{error(){},warn(){}},
  });
  page.setData = values => Object.assign(page.data,values);
  const give = (request,data) => request.success({statusCode:200,data:{code:0,data}});
  return { page,pending,give,dialogs,toasts,change:()=>{token='account-B';},logout:()=>{token='';} };
}

for(const [name,field,method] of [['ordermanagement','orders','loadOrders'],['myplan','groupedPlans','loadPlans']]){
  test(name+' renders the list before a slow summary and retries only the failed section',async()=>{
    const {page,pending,give} = fixture(name);
    const started=page.onLoad();page.onShow();await tick();
    assert.equal(pending.length,2);
    const summary=pending.find(r=>r.url.endsWith('/summary'));
    give(pending.find(r=>r!==summary),{list:[{id:1,name:'样本',title:'样本'}],total:1});
    await tick();
    assert.equal(page.data[field].length,1);
    summary.fail(new Error('timeout'));await started;
    assert.ok(page.data.summaryError);
    const retry=page.loadSummary();
    assert.equal(pending.length,3);
    give(pending[2],{total_plans:1,total_orders:1});
    await retry;
    assert.equal(page.data.summaryError,'');
    assert.equal(page.data[field].length,1);
  });
  test(name+' drops old filter responses and does not reveal the old account after a switch',async()=>{
    const {page,pending,give,change}=fixture(name);
    page.initToken();
    const first=page[method](true);
    const second=page[method](true);
    give(pending[1],{list:[{id:2,title:'保留',name:'保留'}],total:1});
    give(pending[0],{list:[],total:0});
    await Promise.all([first,second]);
    assert.equal(page.data[field].length,1);
    const refresh=page[method](true);
    assert.equal(page.data[field].length,1);
    change();give(pending[2],{list:[{id:3,title:'旧用户',name:'旧用户'}]});await refresh;
    assert.doesNotMatch(JSON.stringify(page.data[field]),/旧用户/);
  });
}
test('钱包旧服务先返回余额，缺少的统计和明细并行补读且换号后丢弃旧回包',async()=>{
  const {page,pending,give,change}=fixture('wallet');
  const loading=page.onLoad();page.onShow();await tick();
  assert.equal(pending.length,1);
  assert.equal(pending[0].data.view,'wallet');
  give(pending.find(r=>r.url.endsWith('/stones')),{stones:130});
  await tick();assert.equal(page.data.stones,130);
  assert.equal(pending.length,3);
  change();
  give(pending.find(r=>r.url.endsWith('/summary')),{recent_gain:999});
  give(pending.find(r=>r.url.endsWith('/details')),{list:[{id:2,amount:1234}]});
  await loading;
  assert.notEqual(page.data.recentGain,999);
  assert.equal(page.data.records.length,0);
});

for (const [name, field, method] of [
  ['ordermanagement', 'orders', 'loadOrders'], ['myplan', 'groupedPlans', 'loadPlans'],
]) {
  test(name + ' 缺失汇总不能当成零，兼容老服务仅返回已知项', async () => {
    const { page, pending, give } = fixture(name);
    page.initToken();
    let read = page.loadSummary();
    give(pending.at(-1), {});
    await read;
    assert.equal(page.data.summaryReady, false);
    assert.ok(page.data.summaryError);
    read = page.loadSummary();
    give(pending.at(-1), name === 'myplan'
      ? { total_plans: 0, total_views: null }
      : { total_stones: 1098, month_amount: 0 });
    await read;
    assert.equal(page.data.summaryReady, true);
    assert.equal(page.data.summaryError, '');
    if (name === 'myplan') {
      assert.equal(page.data.totalPlans, 0);
      assert.equal(page.data.totalViews, null);
    } else {
      assert.equal(page.data.totalOrders, null);
      assert.equal(page.data.monthOrders, null);
      assert.equal(page.data.totalAmount, '1098');
      assert.equal(page.data.monthAmount, '0');
    }
  });

  test(name + ' 仅把 Go 的空切片加总数零视作空列表，异常回包保留卡片，明确撤权清空', async () => {
    const { page, pending, give } = fixture(name);
    page.initToken();
    const fetch = async value => {
      const read = page[method](true);
      give(pending.at(-1), value);
      await read;
    };
    await fetch({ list: null, total: 0 });
    assert.equal(page.data.listError, '');
    await fetch({ list: [{ id: 7, title: '原始', name: '原始' }], total: 1 });
    for (const invalid of [{}, { list: null, total: 2 }, { list: [], total: 5 }]) {
      await fetch(invalid);
      assert.ok(page.data.listError);
      assert.equal(page.data[field].length, 1);
    }
    const denied = page[method](true);
    pending.at(-1).success({ statusCode: 403, data: { code: 403 } });
    await denied;
    assert.equal(page.data[field].length, 0);
    assert.ok(page.data.listError);
  });

  test(name + ' 同帐号返回时不能让旧分页覆盖新筛选或将翻页复位到首屏', async () => {
    const { page, pending, give } = fixture(name);
    page.initToken();
    const first = page[method](true);
    give(pending[0], { list: [{ id: 1, name: '第一条', title: '第一条' }], total: 40 });
    await first;
    const more = page[method](false);
    page.onHide();
    page.onShow();
    const resumed = pending.at(-1);
    assert.equal(resumed.data.page, 2);
    give(resumed, { list: [{ id: 2, name: '新页', title: '新页' }], total: 40 });
    give(pending[1], { list: [{ id: 3, name: '旧页', title: '旧页' }], total: 40 });
    await more;
    await tick();
    assert.match(JSON.stringify(page.data[field]), /新页/);
    assert.doesNotMatch(JSON.stringify(page.data[field]), /旧页/);
    assert.equal(page.data.page, 2);
  });
}

test('钱包仅显示可信余额及统计，兼容真实零和空切片', async () => {
  const { page, pending, give } = fixture('wallet');
  page.initToken();
  async function send(method, data) {
    const read = page[method]();
    give(pending.at(-1), data);
    await read;
  }
  for (const stones of [null, undefined, '', false, 1.5, Number.MAX_SAFE_INTEGER + 1]) {
    await send('loadStones', { stones });
    assert.equal(page.data.balanceReady, false);
    assert.equal(page.data.balanceError, true);
  }
  await send('loadStones', { stones: 0 });
  assert.equal(page.data.stones, 0);
  assert.equal(page.data.balanceReady, true);
  await send('loadSummary', {});
  assert.equal(page.data.summaryError, true);
  await send('loadSummary', { recent_gain: 0 });
  assert.equal(page.data.recentGain, 0);
  assert.equal(page.data.recentConsume, null);
  await send('loadRecentRecords', {});
  assert.equal(page.data.recordsError, true);
  await send('loadRecentRecords', { list: null, total: 0 });
  assert.equal(page.data.recordsReady, true);
  assert.equal(page.data.recordsError, false);
});

for (const [method, first, second, field, expected] of [
  ['loadStones', { stones: 3 }, { stones: 9 }, 'stones', 9],
  ['loadSummary', { recent_gain: 3, recent_consume: 1 }, { recent_gain: 9, recent_consume: 2 }, 'recentGain', 9],
  ['loadRecentRecords', { list: [{ id: 3, amount: 1 }] }, { list: [{ id: 9, amount: 1 }] }, 'records', 9],
]) {
  test('钱包重复重试仅采用当前分区最新结果 ' + method, async () => {
    const { page, pending, give } = fixture('wallet');
    page.initToken();
    const older = page[method](), newer = page[method]();
    give(pending[1], second);
    give(pending[0], first);
    await Promise.all([older, newer]);
    assert.equal(field === 'records' ? page.data.records[0].id : page.data[field], expected);
  });
}

test('钱包明细中金额缺失不按零展示，撤权不保留旧交易', async () => {
  const { page, pending, give } = fixture('wallet');
  page.initToken();
  let read = page.loadRecentRecords();
  give(pending.at(-1), { list: [{ id: 1, type: 'recharge', amount: 199 }] });
  await read;
  read = page.loadRecentRecords();
  give(pending.at(-1), { list: [{ id: 2, type: 'recharge', amount: null }] });
  await read;
  assert.equal(page.data.recordsError, true);
  assert.equal(page.data.records[0].id, 1);
  read = page.loadRecentRecords();
  pending.at(-1).success({ statusCode: 403, data: { code: 403 } });
  await read;
  assert.equal(page.data.records.length, 0);
  assert.equal(page.data.recordsReady, false);
});

test('订单缺失金额时仍显示可用订单，明示金额未知并保留有效零', async () => {
  const { page, pending, give } = fixture('ordermanagement');
  page.initToken();
  const read = page.loadOrders(true);
  give(pending.at(-1), { list: [{ id: 1, title: '无金额' }, { id: 2, amount: 0 }], total: 2 });
  await read;
  assert.equal(page.data.orders[0].amountText, '—');
  assert.equal(page.data.orders[1].amountText, '0');
});

test('钱包明细较早一次重试的拒绝不能清除较新已核验的列表', async () => {
  const { page, pending, give } = fixture('wallet');
  page.initToken();
  const older = page.loadRecentRecords();
  const newer = page.loadRecentRecords();
  give(pending[1], { list: [{ id: 9, type: 'recharge', amount: 9 }] });
  await newer;
  pending[0].success({ statusCode: 403, data: { code: 403 } });
  await older;
  assert.equal(page.data.recordsError, false);
  assert.equal(page.data.records[0].id, 9);
});

const wcc = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
test('原生 WXML 各分区区分未知、已知金额和真实零', { skip: !fs.existsSync(wcc) }, () => {
  function render(name, data, classes) {
    const file = 'miniprogram/pages/' + name + '/' + name + '.wxml';
    const context = { window: {}, console };
    const code = require('node:child_process').execFileSync(wcc, [file], { cwd: path.join(__dirname, '..'), encoding: 'utf8' });
    vm.runInNewContext(code, context);
    const tree = context.$gwx(file)({ __profileAccessMounted: true, summaryReady: true, ...data });
    const rendered = [];
    function walk(node) {
      if (classes.includes(node?.attr?.class)) rendered.push(node.children.join(''));
      node?.children?.forEach(walk);
    }
    walk(tree);
    return rendered;
  }
  assert.deepEqual(render('ordermanagement', {
    totalOrders: null, totalAmount: '1,098', monthOrders: 0, monthAmount: null, orders: [],
  }, ['summary-value', 'summary-value highlight']), ['—', '1,098', '0', '—']);
  assert.deepEqual(render('myplan', { totalPlans: 0, totalViews: null, groupedPlans: [] }, ['summary-value']), ['0', '—']);
  assert.deepEqual(render('wallet', {
    balanceReady: false, recentGain: 0, recentConsume: null, records: [],
  }, ['balance-value', 'rmb-value', 'footer-value plus', 'footer-value minus']), ['—', '—', '+0', '—']);
});

const oldOrder = { id: 9, title: '旧订单', amount: 23, status: 'success', review_status: 'pending_review',
  designer_user_id: 8, can_continue_pay: true, can_cancel: true, can_delete: true };
async function orderFixture() {
  const h = fixture('ordermanagement');
  h.page.initToken();
  const load = h.page.loadOrders(true);
  h.give(h.pending.shift(), { list: [oldOrder], total: 40 });
  await load;
  return h;
}

test('删单成功不会被更早的筛选结果恢复，保留当前目标筛选并可重试', async () => {
  const { page, pending, give } = await orderFixture();
  const old = page.loadOrders(true, 'recharge');
  const stale = pending.shift();
  const deletion = page.deleteOrderRecord(9);
  assert.equal(pending[0].method, 'DELETE');
  give(pending.shift(), {});
  await tick();
  give(stale, { list: [oldOrder], total: 1 });
  await old;
  assert.equal(page.data.orders.length, 0);
  assert.equal(pending.find(r => r.method === 'POST').data.type, 'recharge');
  for (const request of pending) request.fail({ errMsg: 'timeout' });
  await deletion;
  await tick();
  assert.equal(page._listPending, false);
  assert.equal(page.data.orders.length, 0);
  assert.equal(page._retryFilter, 'recharge');
});

test('评价提交成功时只续读被打断的下一页，过期回包不能重开评价', async () => {
  const { page, pending, give } = await orderFixture();
  const old = page.loadOrders(false);
  const stale = pending.shift();
  page.data.reviewForm = { orderId: 9, orderTitle: '旧订单', rating: 5, content: '满意' };
  const review = page.submitReview();
  give(pending.shift(), { review_status: 'reviewed' });
  await review;
  give(stale, { list: [oldOrder], total: 40 });
  await old;
  assert.equal(page.data.orders.length, 1);
  assert.equal(page.data.orders[0].canReview, false);
  assert.equal(pending[0].data.page, 2);
  give(pending.shift(), { list: [{ id: 10, amount: 0 }], total: 40 });
  await tick();
  assert.equal(page.data.page, 2);
  assert.equal(page.data.loadingMore, false);
  assert.equal(page.data.orders[0].reviewStatus, 'reviewed');
});

test('取消订单成功后不再提供支付和取消，旧列表不得覆盖当前状态', async () => {
  const { page, pending, give, dialogs } = await orderFixture();
  const old = page.loadOrders(true);
  const stale = pending.shift();
  page.onCancelOrder({ currentTarget: { dataset: { id: 9 } } });
  const cancelled = dialogs[0].success({ confirm: true });
  give(pending.shift(), {});
  await cancelled;
  assert.equal(page.data.orders[0].canContinuePay, false);
  give(stale, { list: [oldOrder], total: 1 });
  await old;
  assert.equal(page.data.orders[0].status, 'cancelled');
  assert.equal(page.data.orders[0].canCancel, false);
  assert.equal(page.data.orders[0].canDelete, true);
});

test('方案删除立即从所有分组移除，即使筛选回包迟到且新查询失败也不能再分享', async () => {
  const { page, pending, give } = fixture('myplan');
  page.initToken();
  const initial = page.loadPlans(true);
  const before = { list: [{ id: 9, name: '已删方案', status: 'published' }, { id: 10, name: '保留方案' }], total: 2 };
  give(pending.shift(), before);
  await initial;
  const old = page.loadPlans(true, 'garden');
  const stale = pending.shift();
  const deletion = page.deletePlan(9);
  give(pending.shift(), {});
  await deletion;
  give(stale, before);
  await old;
  assert.equal(pending.find(r => r.method === 'POST').data.category, 'garden');
  pending.forEach(request => request.fail({ errMsg: 'timeout' }));
  await tick();
  assert.equal(page.findPlanById(9), null);
  assert.equal(page.findPlanById(10).name, '保留方案');
  assert.equal(page._listPending, false);
});

test('换账号后旧评价不修改新账号同编号订单、表单和提交锁', async () => {
  const { page, pending, give, change, toasts } = await orderFixture();
  page.data.reviewForm = { orderId: 9, orderTitle: '旧订单', rating: 5, content: '满意' };
  const old = page.submitReview();
  const stale = pending.shift();
  page.onHide();
  change();
  page.onShow();
  assert.equal(page.data.reviewSubmitting, false);
  give(pending.find(r => r.method === 'POST'), { list: [oldOrder], total: 1 });
  await tick();
  page.data.reviewForm = { orderId: 9, orderTitle: '新订单', rating: 4, content: '新草稿' };
  page.data.reviewSubmitting = true;
  give(stale, { review_status: 'reviewed' });
  await old;
  assert.equal(page.data.orders[0].canReview, true);
  assert.equal(page.data.reviewForm.content, '新草稿');
  assert.equal(page.data.reviewSubmitting, true);
  assert.equal(toasts.length, 0);
});

test('旧账号确认框和卸载后的方案删除回包都不能影响当前页面', async () => {
  const h = await orderFixture();
  h.page.onCancelOrder({ currentTarget: { dataset: { id: 9 } } });
  h.change();
  const click = h.dialogs[0].success({ confirm: true });
  assert.equal(h.pending.length, 0);
  await click;
  const { page, pending, give, toasts } = fixture('myplan');
  page.initToken();
  const deletion = page.deletePlan(9);
  page.onUnload();
  give(pending.shift(), {});
  await deletion;
  assert.equal(pending.length, 0);
  assert.equal(toasts.length, 0);
});

for (const [name, listMethod, deleteMethod, field] of [
  ['ordermanagement', 'loadOrders', 'deleteOrderRecord', 'orders'],
  ['myplan', 'loadPlans', 'deletePlan', 'groupedPlans'],
]) {
  test(name + ' 离页时删除成功，回来重新核对分页，旧分页不恢复删除项', async () => {
    const { page, pending, give, toasts } = fixture(name);
    page.initToken();
    const before = { list: [{ ...oldOrder, name: '旧方案' }], total: 40 };
    const first = page[listMethod](true);
    give(pending.shift(), before);
    await first;
    const more = page[listMethod](false);
    const stale = pending.shift();
    const deletion = page[deleteMethod](9);
    page.onHide();
    give(pending.shift(), {});
    await deletion;
    assert.equal(pending.length, 0);
    assert.equal(toasts.length, 0);
    page.onShow();
    give(stale, before);
    await more;
    assert.equal(page.data[field].length, 0);
    const resumed = pending.find(request => request.method === 'POST');
    assert.equal(resumed.data.page, 1);
    give(resumed, { list: null, total: 0 });
    await tick();
    assert.equal(page.data.loadingMore, false);
    assert.equal(page._listPending, false);
  });
}

const walletView = { stones: 15, recent_gain: 50, recent_consume: 35,
  list: [{ id: 7, amount: 35, type: 'manual_deduct', scene_desc: '扣减' }] };

test('钱包首屏一次鉴权读取三项，返回后必须重取实时数据', async () => {
  const { page, pending, give } = fixture('wallet');
  const first = page.onLoad();
  page.onShow();
  await tick();
  assert.equal(pending.length, 1);
  assert.equal(pending[0].method, 'GET');
  assert.equal(pending[0].header.token, 'account-A');
  assert.equal(pending[0].data.view, 'wallet');
  give(pending[0], walletView);
  await first;
  assert.equal(page.data.stones, 15);
  assert.equal(page.data.recentGain, 50);
  assert.equal(page.data.recentConsume, 35);
  assert.equal(page.data.records[0].amountText, '-35');
  assert.equal(page.data.records[0].desc, '扣减');
  page.onHide();
  page.onShow();
  assert.equal(pending.length, 2);
  give(pending[1], { stones: 0, recent_gain: 0, recent_consume: 0, list: [] });
  await tick();
  assert.equal(page.data.stones, 0);
  assert.equal(page.data.balanceReady, true);
  assert.equal(page.data.recentGain, 0);
  assert.equal(page.data.records.length, 0);
  assert.equal(page.data.recordsReady, true);
});

test('钱包首屏仅补读不完整的分区，失败可再次独立重试', async () => {
  const { page, pending, give } = fixture('wallet');
  page.initToken();
  const first = page.loadWalletData();
  assert.equal(pending.length, 1);
  give(pending[0], { ...walletView, recent_gain: null });
  await tick();
  assert.equal(page.data.stones, 15);
  assert.equal(page.data.records[0].id, 7);
  assert.equal(pending.length, 2);
  assert.ok(pending[1].url.endsWith('/summary'));
  pending[1].fail(new Error('timeout'));
  await first;
  assert.equal(page.data.summaryError, true);
  assert.equal(page.data.balanceError, false);
  const retry = page.loadSummary();
  assert.ok(pending[2].url.endsWith('/summary'));
  give(pending[2], { recent_gain: 12, recent_consume: 5 });
  await retry;
  assert.equal(page.data.recentGain, 12);
  assert.equal(pending.length, 3);
});

test('钱包聚合接口传输失败后按旧接口独立处理，不伪造金额', async () => {
  const { page, pending, give } = fixture('wallet');
  page.initToken();
  const first = page.loadWalletData();
  assert.equal(pending.length, 1);
  pending[0].fail(new Error('timeout'));
  await tick();
  assert.equal(pending.length, 4);
  const plain = pending.slice(1);
  const balance = plain.find(r => r.url.endsWith('/stones'));
  assert.equal(balance.data?.view, undefined);
  balance.fail(new Error('timeout'));
  give(plain.find(r => r.url.endsWith('/details')), { list: [], total: 0 });
  give(plain.find(r => r.url.endsWith('/summary')), { recent_gain: 13, recent_consume: 3 });
  await first;
  assert.equal(page.data.balanceReady, false);
  assert.equal(page.data.balanceError, true);
  assert.equal(page.data.recentGain, 13);
  assert.equal(page.data.recordsReady, true);
});

test('钱包聚合请求拒绝访问时清空三项，禁止发起降级读取', async () => {
  for (const code of [401, 403, 428]) {
    const { page, pending, give } = fixture('wallet');
    page.initToken();
    const first = page.loadWalletData();
    assert.equal(pending.length, 1);
    give(pending[0], walletView);
    await first;
    const second = page.loadWalletData();
    pending[1].success({ statusCode: code === 428 ? 200 : code, data: { code } });
    await second;
    assert.equal(pending.length, 2);
    assert.equal(page.data.balanceReady, false);
    assert.equal(page.data.summaryReady, false);
    assert.equal(page.data.records.length, 0);
    assert.equal(page.data.recordsReady, false);
    assert.equal(page.data.loading, false);
  }
});

test('钱包首屏应答不能覆盖新检索、换号、卸载或后来单独重取的金额', async () => {
  const { page, pending, give, change } = fixture('wallet');
  page.initToken();
  const stale = page.loadWalletData();
  const current = page.loadWalletData();
  const retry = page.loadStones();
  assert.equal(pending.length, 3);
  give(pending[2], { stones: 99 });
  await retry;
  give(pending[1], walletView);
  give(pending[0], { stones: 40 });
  await Promise.all([stale, current]);
  assert.equal(page.data.stones, 99);
  assert.equal(page.data.recentGain, 50);
  assert.equal(pending.length, 3);
  const switched = page.loadWalletData();
  page.onHide();
  change();
  page.onShow();
  give(pending[3], walletView);
  await switched;
  assert.equal(page.data.balanceReady, false);
  assert.equal(page.data.records.length, 0);
  assert.equal(pending[4].header.token, 'account-B');
  page.onUnload();
  give(pending[4], walletView);
  await tick();
  assert.equal(page.data.records.length, 0);
  assert.equal(pending.length, 5);
});

test('钱包统计首屏直接使用 token 鉴权，不再等待设备指纹', async () => {
  let generated = 0;
  const { page, pending, give } = fixture('wallet', {
    getCachedDeviceFingerprint: () => '',
    generateDeviceFingerprint: () => { generated++; return Promise.resolve('unused-device'); },
    cacheDeviceFingerprint() {},
  });
  const first = page.onLoad();
  assert.equal(generated, 0);
  assert.equal(pending.length, 1);
  assert.ok(pending[0].timeout > 0 && pending[0].timeout <= 3000);
  give(pending[0], { stones: 10, recent_gain: 4, recent_consume: 2, list: [] });
  await first;
  assert.equal(generated, 0);
  assert.equal(page.data.stones, 10);
  const summary = page.loadSummary();
  assert.equal(pending.length, 2);
  assert.equal(pending[1].header.token, 'account-A');
  give(pending[1], { recent_gain: 6, recent_consume: 3 });
  await summary;
  assert.equal(page.data.recentGain, 6);
  page.onHide();
  page.onShow();
  assert.equal(pending.length, 3);
  give(pending[2], walletView);
  await tick();
  assert.equal(pending.length, 3);
  assert.equal(page.data.stones, 15);
  assert.equal(page.data.recentGain, 50);
  assert.equal(page.data.loading, false);
});

test('钱包旧接口拒绝访问后，其他分区的迟到应答不可恢复旧账户信息', async () => {
  const { page, pending, give } = fixture('wallet');
  const first = page.onLoad();
  await tick();
  give(pending[0], { stones: 10 });
  await tick();
  pending.find(r => r.url.endsWith('/summary')).success({ statusCode: 401, data: { code: 401 } });
  await tick();
  give(pending.find(r => r.url.endsWith('/details')), { list: [{ id: 1, amount: 30 }] });
  await first;
  assert.equal(page.data.balanceReady, false);
  assert.equal(page.data.summaryReady, false);
  assert.equal(page.data.records.length, 0);
  assert.equal(page.data.loading, false);
});

test('钱包离页和退出登录后不启动新的补读，迟到回包不恢复余额', async () => {
  const { page, pending, give, logout } = fixture('wallet');
  const first = page.onLoad();
  page.onHide();
  void page.loadWalletData();
  assert.equal(pending.length, 1);
  logout();
  page.onShow();
  give(pending[0], walletView);
  await first;
  assert.equal(page.data.loading, false);
  assert.equal(page.data.balanceReady, false);
  assert.equal(page.data.recentGain, null);
  assert.equal(page.data.records.length, 0);
  assert.equal(pending.length, 1);
});
