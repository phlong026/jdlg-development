// Deterministic tests of the production component with controlled hooks and promises.
// No browser, network, real refunds, or backend writes. A source path can be passed
// to verify the same regressions against a saved baseline.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import test from 'node:test';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import { requireDisplayUtil } from './helpers/display-utils.mjs';

const require = createRequire(import.meta.url);
const React = require('react');
const ts = require('typescript');
const root = fileURLToPath(new URL('..', import.meta.url));
const sourcePath = process.argv[2] || path.join(root, 'src/pages/orderCenter.tsx');
const source = fs.readFileSync(sourcePath, 'utf8');
const javascript = ts.transpileModule(source, {
  compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
}).outputText;
const flush = () => new Promise(resolve => setImmediate(resolve));
const orders = [101, 202].map(id => ({
  id, user_id: id, username: `fixture-user-${id}`, order_no: `fixture-order-${id}`,
  type: 'recharge', order_category: 'recharge', status: 'success',
  pay_channel: 'virtualpay', pay_mode: 'short_series_coin',
  amount: 50, amount_fen: 500, settlement_version: 1, wechat_coin_mirror: 80,
}));
const preview = (id, sufficient = true) => ({
  order_id: id, order_no: `fixture-order-${id}`, user_id: id,
  stones_to_deduct: 50, current_stones: 80, amount_fen: 500, sufficient,
  membership: { plan_title: 'fixture membership', recover_detail: 'fixture recovery plan' },
});
const refundResponse = (id, overrides = {}) => ({
  order_no: `fixture-order-${id}`, out_refund_no: `RF-fixture-${id}`,
  refund_amount: 50, refund_fee_fen: 500, old_stones: 80, new_stones: 30,
  status: 'refunding', request_status: 'accepted', message: '微信已受理，等待退款结果回执',
  ...overrides,
});
const detail = id => ({
  order: orders.find(order => order.id === id),
  fund_view: { wechat_mirror: 80, local_stones: 60, consumed_net: 20 },
  wechat_evidence: { sett_state: 2, platform_fee_fen: 30, amount_match: 'match' },
});
function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}
function nodes(tree, predicate) {
  const found = [];
  const walk = node => {
    if (Array.isArray(node)) return node.forEach(walk);
    if (!node || typeof node !== 'object') return;
    if (predicate(node)) found.push(node);
    walk(node.props?.children);
  };
  walk(tree);
  return found;
}
function textOf(node) {
  if (node == null || typeof node === 'boolean') return '';
  if (Array.isArray(node)) return node.map(textOf).join('');
  return typeof node === 'object' ? textOf(node.props?.children) : String(node);
}
function byClass(tree, name) {
  return nodes(tree, node => String(node.props?.className || '').split(/\s+/).includes(name));
}
function button(tree, label) {
  const found = nodes(tree, node => node.type === 'button' && textOf(node) === label);
  assert.equal(found.length, 1, `Expected one ${label} button`);
  return found[0];
}
function modal(page) { return byClass(page.tree, 'refund-preview-modal')[0]; }
function row(page, id) { return nodes(page.tree, node => node.type === 'tr' && node.key === String(id))[0]; }
function click(page, node) {
  assert.ok(node, 'Click target exists');
  assert.notEqual(node.props.disabled, true, 'Click target is enabled');
  node.props.onClick();
  page.commit();
}
function open(page, id) { click(page, button(row(page, id), '退款')); }
function dismiss(page, method) {
  const dialog = modal(page);
  const target = method === 'backdrop' ? byClass(page.tree, 'modal-overlay')[0]
    : method === 'close' ? byClass(dialog, 'modal-close')[0]
      : button(dialog, '取消');
  click(page, target);
}
function mount({ deferDetails = false, list = orders, mobile = false, paymentMonitor = false, paymentAPI } = {}) {
  const queries = [];
  const page = { slots: [], cursor: 0, pending: [], tree: null, dirty: false, mounted: true, afterUnmountWrites: 0 };
  const requests = [];
  const detailRequests = [];
  const refunds = [];
  const retries = [];
  const verifications = [];
  const alerts = [];
  const prompts = [];
  const refundResult = deferred();
  const refundResults = [refundResult];
  const retryResults = [];
  const verifyResults = [];
  let promptResult = null;
  let confirmResult = false;
  let searchParams = new URLSearchParams();
  const stateChanged = () => {
    if (!page.mounted) page.afterUnmountWrites += 1;
    page.dirty = true;
  };
  const react = {
    ...React,
    useState(initial) {
      const index = page.cursor++;
      if (!(index in page.slots)) page.slots[index] = typeof initial === 'function' ? initial() : initial;
      return [page.slots[index], value => {
        const next = typeof value === 'function' ? value(page.slots[index]) : value;
        if (!Object.is(next, page.slots[index])) { page.slots[index] = next; stateChanged(); }
      }];
    },
    useRef(initial) {
      const index = page.cursor++;
      if (!(index in page.slots)) page.slots[index] = { current: initial };
      return page.slots[index];
    },
    useEffect(effect, deps) {
      const index = page.cursor++;
      const previous = page.slots[index];
      if (!previous || deps.some((value, i) => !Object.is(value, previous.deps[i]))) {
        page.slots[index] = { deps, cleanup: previous?.cleanup };
        page.pending.push(() => {
          page.slots[index].cleanup?.();
          page.slots[index].cleanup = effect();
        });
      }
    },
    useCallback(fn, deps) {
      // Preserve React's identity across renders so the log-loading effect
      // can distinguish a new detail view from a response for the same one.
      const index = page.cursor++;
      const previous = page.slots[index];
      if (!previous || !deps || previous.deps?.length !== deps.length || deps.some((value, i) => !Object.is(value, previous.deps[i]))) {
        page.slots[index] = { deps, fn };
      }
      return page.slots[index].fn;
    },
  };
  react.default = react;
  react.__esModule = true;
  const api = {
    getOrderList: async params => {
      queries.push(params);
      const visible = !params.status || params.status === 'all' ? list : list.filter(o => o.status === params.status);
      return { list: visible, summary: { total_count: visible.length }, total: visible.length, page: 1 };
    },
    getOrderFundStats: async () => ({ wechat_mirror_total: 160, local_stones_total: 120 }),
    getOrderDetail: id => {
      if (!deferDetails) return Promise.resolve(detail(Number(id)));
      const request = { id, ...deferred() };
      detailRequests.push(request);
      return request.promise;
    },
    getRefundPreview: id => {
      const request = { id, ...deferred() };
      requests.push(request);
      return request.promise;
    },
    refundVirtualPayOrder: (...args) => {
      const result = refundResults[refunds.length] || deferred();
      refundResults[refunds.length] = result;
      refunds.push(args);
      return result.promise;
    },
    retryVirtualPayRefund: (...args) => {
      const result = retryResults[retries.length] || deferred();
      retryResults[retries.length] = result;
      retries.push(args);
      return result.promise;
    },
    verifyRefundAgainstWechat: (...args) => {
      const result = verifyResults[verifications.length] || deferred();
      verifyResults[verifications.length] = result;
      verifications.push(args);
      return result.promise;
    },
  };
  const module = { exports: {} };
  const context = vm.createContext({
    module, exports: module.exports, URLSearchParams,
    console: { ...console, error() {} },
    alert: message => alerts.push(message),
    window: {
      location: { pathname: paymentMonitor ? '/virtual-pay' : '/recharge' },
      prompt: (...args) => { prompts.push(args); return typeof promptResult === 'function' ? promptResult() : promptResult; },
      confirm: () => confirmResult,
    },
    require(name) {
      if (name === 'react') return react;
      if (name === 'react-router-dom') return {
        useNavigate: () => () => {},
        useSearchParams: () => [searchParams, next => { searchParams = next; stateChanged(); }],
      };
      if (name === 'react-icons/fi') return new Proxy({}, { get: (_, key) => key });
      if (name === '../api/orders') return api;
      if (name === '../api/virtualPay') return paymentAPI ?? { getXPayLogs: async () => ({ list: [] }) };
      if (name === '../component/useIsMobile') return { useIsMobile: () => mobile };
      if (name === '../utils/pageLoadError') return { reportPageLoadError() {}, reportPageLoadRecovered() {} };
      if (name === '../config/api') return { API_BASE_URL: '/fixture-only' };
      if (name.endsWith('.scss')) return {};
      if (requireDisplayUtil(name)) return requireDisplayUtil(name);
      throw new Error(`Unexpected import: ${name}`);
    },
  });
  const file = paymentMonitor ? path.join(root, 'src/pages/virtualPay.tsx') : sourcePath;
  const code = paymentMonitor ? ts.transpileModule(fs.readFileSync(file, 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
  }).outputText : javascript;
  vm.runInContext(code, context, { filename: file });
  page.commit = () => {
    let cycles = 0;
    do {
      assert.ok(cycles++ < 20, 'Component settles without an effect loop');
      page.dirty = false;
      page.cursor = 0;
      page.tree = module.exports.default();
      page.pending.splice(0).forEach(effect => effect());
    } while (page.dirty);
  };
  page.unmount = () => {
    page.slots.forEach(slot => { if (typeof slot?.cleanup === 'function') slot.cleanup(); });
    page.mounted = false;
  };
  page.setSearchParams = value => { searchParams = new URLSearchParams(value); page.commit(); };
  page.setPrompt = value => { promptResult = value; };
  page.setConfirm = value => { confirmResult = value; };
  Object.assign(page, { queries, requests, detailRequests, refunds, retries, verifications, alerts, prompts, refundResult, refundResults, retryResults, verifyResults });
  page.commit();
  return page;
}
async function boot(options) {
  const page = mount(options);
  await flush(); page.commit();
  return page;
}
async function settle(page, request, value, reject = false) {
  request[reject ? 'reject' : 'resolve'](value);
  await flush(); page.commit();
}
function assertReady(page, id) {
  assert.ok(modal(page));
  assert.match(textOf(modal(page)), new RegExp(`退款确认 · fixture-order-${id}`));
  assert.match(textOf(modal(page)), /预扣灵石：50/);
  assert.equal(button(modal(page), '确认发起退款').props.disabled, false);
}

test('all preview dismissal controls close immediately and ignore late success or failure without a refund', async () => {
  for (const method of ['cancel', 'close', 'backdrop']) {
    for (const reject of [false, true]) {
      const page = await boot();
      open(page, 101);
      assert.match(textOf(modal(page)), /正在获取退款影响清单/);
      dismiss(page, method);
      assert.equal(modal(page), undefined, `${method} dismisses during loading`);
      await settle(page, page.requests[0], reject ? new Error('late failure') : preview(101), reject);
      assert.equal(modal(page), undefined, `${method} cannot be resurrected by a late response`);
      assert.equal(page.alerts.length, 0);
      assert.equal(page.refunds.length, 0);
    }
  }
});

test('loaded preview cancellation is read-only, and reopening starts a fresh preview', async () => {
  const page = await boot();
  open(page, 101);
  await settle(page, page.requests[0], preview(101));
  assertReady(page, 101);
  dismiss(page, 'cancel');
  assert.equal(modal(page), undefined);
  assert.equal(page.refunds.length, 0);
  open(page, 101);
  assert.equal(page.requests.length, 2);
  assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
  assert.doesNotMatch(textOf(modal(page)), /预扣灵石/);
  await settle(page, page.requests[1], preview(101));
  assertReady(page, 101);
});

test('latest A/B preview wins; stale finally cannot clear the newer loading state', async () => {
  for (const reject of [false, true]) {
    const page = await boot();
    open(page, 101); open(page, 202);
    await settle(page, page.requests[0], reject ? new Error('stale A') : preview(101), reject);
    assert.match(textOf(modal(page)), /正在获取退款影响清单/);
    assert.match(textOf(modal(page)), /退款确认 · fixture-order-202/);
    assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
    await settle(page, page.requests[1], preview(202));
    assertReady(page, 202);
    assert.equal(page.alerts.length, 0);
    assert.equal(page.refunds.length, 0);
  }
  for (const reject of [false, true]) {
    const page = await boot();
    open(page, 101); open(page, 202);
    await settle(page, page.requests[1], preview(202));
    assertReady(page, 202);
    await settle(page, page.requests[0], reject ? new Error('stale A') : preview(101), reject);
    assertReady(page, 202);
    assert.equal(page.alerts.length, 0);
  }
});

test('current preview failure is local, non-actionable, retryable for the same order, and dismissible', async () => {
  const page = await boot();
  open(page, 202);
  await settle(page, page.requests[0], new Error('fixture preview unavailable'), true);
  assert.match(textOf(modal(page)), /获取退款影响预览失败：fixture preview unavailable/);
  assert.equal(nodes(modal(page), node => node.props?.role === 'alert').length, 1);
  assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
  assert.equal(page.alerts.length, 0);
  click(page, button(modal(page), '重新加载'));
  assert.equal(page.requests[1].id, '202');
  assert.doesNotMatch(textOf(modal(page)), /fixture preview unavailable/);
  await settle(page, page.requests[1], preview(202));
  assertReady(page, 202);
  dismiss(page, 'close');
  assert.equal(modal(page), undefined);
  assert.equal(page.refunds.length, 0);
});

test('changing or closing order detail invalidates pending preview responses', async () => {
  for (const transition of ['open detail', 'close detail', 'URL detail']) {
    const page = await boot();
    if (transition === 'close detail') {
      click(page, byClass(row(page, 101), 'btn-view')[0]);
      await flush(); page.commit();
    }
    open(page, 101);
    if (transition === 'open detail') click(page, byClass(row(page, 202), 'btn-view')[0]);
    if (transition === 'close detail') click(page, byClass(page.tree, 'drawer-close')[0]);
    if (transition === 'URL detail') page.setSearchParams('orderId=202');
    assert.equal(modal(page), undefined, `${transition} dismisses old context immediately`);
    await settle(page, page.requests[0], preview(101));
    assert.equal(modal(page), undefined, `${transition} ignores the old response`);
    assert.equal(page.refunds.length, 0);
  }
});

test('unmount prevents pending preview success, failure, and finally from writing state', async () => {
  for (const reject of [false, true]) {
    const page = await boot();
    open(page, 101); page.unmount();
    page.requests[0][reject ? 'reject' : 'resolve'](reject ? new Error('after unmount') : preview(101));
    await flush();
    assert.equal(page.afterUnmountWrites, 0);
    assert.equal(page.alerts.length, 0);
    assert.equal(page.refunds.length, 0);
  }
});

test('existing balance eligibility, reason prompt, membership impact, and submission lock remain intact', async () => {
  const page = await boot();
  open(page, 101);
  await settle(page, page.requests[0], preview(101, false));
  assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
  assert.match(textOf(modal(page)), /余额不足，无法发起/);
  dismiss(page, 'cancel');
  open(page, 202);
  await settle(page, page.requests[1], preview(202));
  assert.match(textOf(modal(page)), /fixture membership（fixture recovery plan）/);
  assert.match(textOf(modal(page)), /先原子预扣灵石并保存退款单 → 微信受理后等待匹配的退款结果回执/);
  click(page, button(modal(page), '确认发起退款'));
  assert.equal(page.refunds.length, 0, 'Canceling the existing reason prompt sends nothing');
  assert.deepEqual(page.prompts[0], ['请填写退款原因（记入审计日志）', '运营后台退款']);
  page.setPrompt('fixture operator reason');
  click(page, button(modal(page), '确认发起退款'));
  assert.deepEqual(page.refunds, [['202', 'fixture operator reason', 500, undefined]]);
  assert.equal(button(modal(page), '退款提交中...').props.disabled, true);
  assert.equal(button(modal(page), '取消').props.disabled, true);
  assert.equal(byClass(modal(page), 'modal-close')[0].props.disabled, true);
  // Even direct invocation of backdrop/cancel handlers retains the existing lock.
  byClass(page.tree, 'modal-overlay')[0].props.onClick();
  button(modal(page), '取消').props.onClick(); page.commit();
  assert.ok(modal(page));
  await settle(page, page.refundResult, refundResponse(202));
  assert.match(page.alerts.at(-1), /微信已受理，等待退款结果回执/);
  assert.match(page.alerts.at(-1), /申请退款金额：¥5.00/);
  assert.equal(modal(page), undefined);
  assert.equal(page.refunds.length, 1);
});

test('financial explanations are native touch/keyboard disclosures with original formulas and fee context', async () => {
  const page = await boot();
  click(page, byClass(row(page, 101), 'btn-view')[0]);
  await flush(); page.commit();
  const explanations = [
    '全站用户的微信虚拟支付代币余额合计 = 累计成功充值 − 已退款（本地镜像口径）',
    '已本地消费 = 微信侧在账 − 本地可用，为净差额：含邀请/签到/手工调整等非虚拟支付来源灵石的净影响',
    '微信侧实际扣款金额（query_order 回读取证），与「支付金额」逐单对平',
    '该用户当前在微信虚拟支付账本中的代币余额（本地镜像 = 累计成功充值 − 已退款）',
    '尚未回读微信实付（旧通道订单或支付确认中）',
    '该用户微信侧代币余额（本地镜像）',
    '微信侧在账 = 本地镜像（累计成功充值 − 已退款）；本地可用 = 用户当前灵石余额；已消费 = 两账净差额，含邀请/签到/手工调整等非虚拟支付来源灵石的净影响',
  ];
  for (const explanation of explanations) {
    // 只约束 finance-help 口径说明（必须默认收起）；fund-kpi-wrap 是整段 KPI 的折叠壳，桌面端常开
    const matches = nodes(page.tree, node => node.type === 'details' && String(node.props?.className || '').includes('finance-help') && textOf(node).includes(explanation));
    assert.ok(matches.length > 0, explanation);
    if (explanation.includes('累计成功充值')) {
      for (const match of matches) {
        assert.ok(textOf(match).includes('整笔退款按原单净计 0，退款中暂不计入'), 'Each mirror disclosure must explain the two states');
      }
    }
    for (const disclosure of matches) {
      assert.equal(nodes(disclosure, node => node.type === 'summary').length, 1);
      assert.equal(disclosure.props.open, undefined, 'Native disclosure is initially collapsed');
    }
  }
  assert.match(textOf(page.tree), /技术服务费 ¥0.30/);
  assert.doesNotMatch(textOf(page.tree), /悬停看口径/);
});

test('a preview response for another order is rejected locally before it can become refundable', async () => {
  const page = await boot();
  open(page, 101);
  await settle(page, page.requests[0], preview(202));
  assert.match(textOf(modal(page)), /返回的退款预览与当前订单不一致/);
  assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
  // Invoke the production handler too: disabled markup alone is not a write guard.
  button(modal(page), '确认发起退款').props.onClick(); await flush();
  assert.equal(page.prompts.length, 0);
  assert.equal(page.refunds.length, 0);
  click(page, button(modal(page), '重新加载'));
  assert.equal(page.requests[1].id, '101');
  await settle(page, page.requests[1], preview(101));
  assertReady(page, 101);
});

test('the final production refund handler independently rejects a mismatched current preview', async () => {
  const page = await boot();
  const response = preview(101);
  open(page, 101); await settle(page, page.requests[0], response);
  const confirm = button(modal(page), '确认发起退款').props.onClick;
  // Deliberately corrupt already-loaded fixture state to exercise the final
  // handler's own identity check independently from response validation.
  response.order_id = 202;
  page.setPrompt('must never be submitted');
  confirm(); page.commit(); await flush();
  assert.equal(page.prompts.length, 0);
  assert.equal(page.refunds.length, 0);
  assert.match(textOf(modal(page)), /退款预览与当前订单不一致/);
  assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
});

test('saved refund handlers cannot submit after switching orders or reopening the same order', async () => {
  for (const nextId of [101, 202]) {
    const page = await boot();
    open(page, 101); await settle(page, page.requests[0], preview(101));
    const staleConfirm = button(modal(page), '确认发起退款').props.onClick;
    dismiss(page, 'cancel'); open(page, nextId);
    page.setPrompt('must never be submitted');
    staleConfirm(); page.commit(); await flush();
    assert.equal(page.prompts.length, 0);
    assert.equal(page.refunds.length, 0);
    assert.match(textOf(modal(page)), /正在获取退款影响清单/);
    await settle(page, page.requests[1], preview(nextId));
    assertReady(page, nextId);
    staleConfirm(); page.commit(); await flush();
    assert.equal(page.refunds.length, 0);
    assertReady(page, nextId);
  }
});

test('two calls to the same refund handler before any render submit exactly once and cannot dismiss it', async () => {
  const page = await boot();
  open(page, 101); await settle(page, page.requests[0], preview(101));
  page.setPrompt('fixture single-flight reason');
  const confirm = button(modal(page), '确认发起退款').props.onClick;
  const cancel = button(modal(page), '取消').props.onClick;
  const backdrop = byClass(page.tree, 'modal-overlay')[0].props.onClick;
  confirm(); confirm(); cancel(); backdrop();
  // Deliberately no commit between invocations: useState alone cannot guard this.
  assert.equal(page.refunds.length, 1);
  assert.equal(page.prompts.length, 1);
  assert.deepEqual(page.refunds[0], ['101', 'fixture single-flight reason', 500, undefined]);
  page.commit();
  assert.ok(modal(page));
  assert.equal(button(modal(page), '退款提交中...').props.disabled, true);
  await settle(page, page.refundResult, refundResponse(101));
  assert.equal(modal(page), undefined);
});

test('only audited settlement versions one and two expose the refund action', async () => {
  const original = orders[0].settlement_version;
  try {
    for (const [version, visible] of [[0, false], [1, true], [2, true], [3, false], ['1', false], [true, false], [undefined, false], [4, false], [5, false], [6, false]]) {
      orders[0].settlement_version = version;
      const page = await boot();
      const actions = nodes(row(page, 101), node => node.type === 'button' && textOf(node) === '退款');
      assert.equal(actions.length, visible ? 1 : 0, `settlement version ${version}`);
    }
  } finally {
    orders[0].settlement_version = original;
  }
});

test('only manual-review settlement version four is flagged for fund review and hides the advance action', async () => {
  const original = { version: orders[0].settlement_version, status: orders[0].status };
  const fundReviewBadges = page => nodes(row(page, 101), node => textOf(node) === '待资金核对').length;
  const advanceButtons = page => nodes(row(page, 101), node => node.type === 'button' && /立即推进/.test(textOf(node))).length;
  try {
    // Unpaid (5), timed-out (6) and unclassified legacy (0) orders never settled
    // anything. Flagging them buries the version 4 orders that need a person.
    for (const [version, status, flagged] of [[0, 'success', false], [3, 'failed', false], [4, 'success', true], [5, 'pending', false], [5, 'failed', false], [6, 'failed', false]]) {
      orders[0].settlement_version = version;
      orders[0].status = status;
      const page = await boot();
      assert.equal(fundReviewBadges(page), flagged ? 1 : 0, `settlement version ${version}, ${status}`);
    }
    for (const [version, advancable] of [[4, false], [5, true]]) {
      orders[0].settlement_version = version;
      orders[0].status = 'pending';
      const page = await boot();
      assert.equal(advanceButtons(page), advancable ? 1 : 0, `settlement version ${version} stuck order`);
    }
  } finally {
    orders[0].settlement_version = original.version;
    orders[0].status = original.status;
  }
});

function drawer(page) { return byClass(page.tree, 'order-drawer')[0]; }
function viewDetail(page, id, entry) {
  if (entry === 'URL') page.setSearchParams(`orderId=${id}`);
  else click(page, byClass(row(page, id), 'btn-view')[0]);
}
function assertDetail(page, id) {
  assert.ok(drawer(page));
  assert.match(textOf(drawer(page)), new RegExp(`fixture-order-${id}`));
  const other = id === 101 ? 202 : 101;
  assert.doesNotMatch(textOf(drawer(page)), new RegExp(`fixture-order-${other}`));
  assert.equal(nodes(drawer(page), node => node.type === 'button' && textOf(node) === '虚拟支付退款').length, 1);
}

test('list and URL detail loads share latest-request ownership across success, failure, and entry changes', async () => {
  for (const [firstEntry, secondEntry] of [['list', 'list'], ['URL', 'URL'], ['list', 'URL'], ['URL', 'list']]) {
    for (const staleReject of [false, true]) {
      for (const staleFirst of [false, true]) {
        const page = await boot({ deferDetails: true });
        viewDetail(page, 101, firstEntry); viewDetail(page, 202, secondEntry);
        assert.deepEqual(page.detailRequests.map(request => request.id), ['101', '202']);
        assert.match(textOf(drawer(page)), /正在加载订单详情/);
        assert.equal(nodes(drawer(page), node => node.type === 'button' && textOf(node) === '虚拟支付退款').length, 0);
        if (staleFirst) {
          await settle(page, page.detailRequests[0], staleReject ? new Error('stale detail A') : detail(101), staleReject);
          assert.match(textOf(drawer(page)), /正在加载订单详情/);
          assert.doesNotMatch(textOf(drawer(page)), /stale detail A|fixture-order-101/);
        }
        await settle(page, page.detailRequests[1], detail(202));
        assertDetail(page, 202);
        if (!staleFirst) await settle(page, page.detailRequests[0], staleReject ? new Error('stale detail A') : detail(101), staleReject);
        assertDetail(page, 202);
        assert.equal(page.refunds.length, 0);
      }
    }
  }
});

test('closing a loading detail through every control or URL removal prevents late response resurrection', async () => {
  for (const entry of ['list', 'URL']) {
    for (const method of ['close', 'footer', 'backdrop', 'URL removal']) {
      for (const reject of [false, true]) {
        const page = await boot({ deferDetails: true });
        viewDetail(page, 101, entry);
        if (method === 'close') click(page, byClass(drawer(page), 'drawer-close')[0]);
        if (method === 'footer') click(page, button(drawer(page), '关闭'));
        if (method === 'backdrop') click(page, byClass(page.tree, 'drawer-overlay')[0]);
        if (method === 'URL removal') page.setSearchParams('');
        assert.equal(drawer(page), undefined);
        await settle(page, page.detailRequests[0], reject ? new Error('late detail error') : detail(101), reject);
        assert.equal(drawer(page), undefined);
        assert.equal(page.alerts.length, 0);
        assert.equal(page.refunds.length, 0);
      }
    }
  }
});

test('a failed or wrong-ID detail clears old actions and retries only the currently requested order', async () => {
  for (const entry of ['list', 'URL']) {
    for (const mismatch of [false, true]) {
      const page = await boot({ deferDetails: true });
      viewDetail(page, 101, entry);
      await settle(page, page.detailRequests[0], detail(101)); assertDetail(page, 101);
      viewDetail(page, 202, entry);
      assert.doesNotMatch(textOf(drawer(page)), /fixture-order-101|虚拟支付退款/);
      await settle(page, page.detailRequests[1], mismatch ? detail(101) : new Error('fixture detail unavailable'), !mismatch);
      assert.match(textOf(drawer(page)), mismatch ? /返回的订单详情与当前订单不一致/ : /fixture detail unavailable/);
      assert.doesNotMatch(textOf(drawer(page)), /fixture-order-101|虚拟支付退款/);
      click(page, button(drawer(page), '重新加载'));
      assert.equal(page.detailRequests[2].id, '202');
      await settle(page, page.detailRequests[2], detail(202));
      assertDetail(page, 202);
    }
  }
});

test('unmount invalidates both list and URL detail requests without state writes', async () => {
  for (const entry of ['list', 'URL']) {
    for (const reject of [false, true]) {
      const page = await boot({ deferDetails: true });
      viewDetail(page, 101, entry); page.unmount();
      page.detailRequests[0][reject ? 'reject' : 'resolve'](reject ? new Error('unmounted detail') : detail(101));
      await flush();
      assert.equal(page.afterUnmountWrites, 0);
      assert.equal(page.alerts.length, 0);
    }
  }
});

test('finishing refund A cannot refresh A over a newly selected detail B', async () => {
  const page = await boot({ deferDetails: true });
  viewDetail(page, 101, 'list'); await settle(page, page.detailRequests[0], detail(101));
  click(page, button(drawer(page), '虚拟支付退款'));
  await settle(page, page.requests[0], preview(101));
  page.setPrompt('fixture refund reason'); click(page, button(modal(page), '确认发起退款'));
  viewDetail(page, 202, 'URL'); await settle(page, page.detailRequests[1], detail(202));
  assertDetail(page, 202);
  await settle(page, page.refundResult, refundResponse(101));
  assertDetail(page, 202);
  assert.deepEqual(page.detailRequests.map(request => request.id), ['101', '202']);
  assert.deepEqual(page.refunds, [['101', 'fixture refund reason', 500, undefined]]);
});

test('slow detail A cannot replace fast detail B after both production handlers have completed', async () => {
  const page = await boot({ deferDetails: true });
  // This end-state regression intentionally does not depend on the new loading UI.
  viewDetail(page, 101, 'list'); viewDetail(page, 202, 'list');
  await settle(page, page.detailRequests[1], detail(202));
  assertDetail(page, 202);
  await settle(page, page.detailRequests[0], detail(101));
  assertDetail(page, 202);
});

test('a failed refund releases the synchronous lock and permits one deliberate retry', async () => {
  const page = await boot();
  open(page, 101); await settle(page, page.requests[0], preview(101));
  page.setPrompt('fixture first reason');
  click(page, button(modal(page), '确认发起退款'));
  await settle(page, page.refundResults[0], Object.assign(new Error('fixture refund failed'), { status: 400 }), true);
  assertReady(page, 101);
  assert.deepEqual(page.alerts, ['fixture refund failed']);
  page.setPrompt('fixture retry reason');
  const retry = button(modal(page), '确认发起退款').props.onClick;
  retry(); retry(); page.commit();
  assert.deepEqual(page.refunds, [['101', 'fixture first reason', 500, undefined], ['101', 'fixture retry reason', 500, undefined]]);
  assert.equal(page.prompts.length, 2);
  await settle(page, page.refundResults[1], refundResponse(101));
  assert.equal(modal(page), undefined);
});


test('certification payment review is visible, filterable and never presented as a payable or refundable order', async () => {
  const page = await boot({ list: [...orders, {
    ...orders[0], id:303, order_no:'certification-review',type:'certification',order_category:'certification',
    amount:0,amount_fen:375,status:'payment_review',pay_mode:'short_series_goods',
  }] });
  const review = row(page,303);
  assert.match(textOf(review),/待人工核对/);
  assert.match(textOf(review),/3[.]75/);
  assert.doesNotMatch(textOf(review),/payment_review|退款|推进/);
  const tab=byClass(page.tree,'status-tab').find(tab=>textOf(tab).includes('待人工核对'));
  click(page,tab);
  await flush(); page.commit();
  assert.equal(page.queries.at(-1).status,'payment_review');
  assert.ok(row(page,303));
  assert.ok(!row(page,101));
});

test('历史充值在待资金核对期间，列表、卡片和新打开的详情都不能再次退款', async () => {
  const held = { ...orders[0], settlement_version: 4 };
  const page = await boot({ list: [held, orders[1]], deferDetails: true });
  const phone = await boot({ list: [held, orders[1]], mobile: true });
  const card = byClass(phone.tree, 'order-card').find(item => item.key === '101');
  for (const view of [row(page, 101), card]) {
    assert.ok(view);
    assert.match(textOf(view), /待资金核对/);
    assert.doesNotMatch(textOf(view), /退款|推进/);
  }
  assert.ok(button(row(page, 202), '退款'));
  viewDetail(page, 101, 'list');
  await settle(page, page.detailRequests[0], { ...detail(101), order: held });
  assert.match(textOf(drawer(page)), /待资金核对/);
  assert.doesNotMatch(textOf(drawer(page)), /虚拟支付退款/);
  assert.equal(page.requests.length, 0);
});

test('an unknown submit failure closes the stale preview and does not create a new refund intent', async () => {
  for (const failure of [
    new Error('fixture refund failed'),
    new TypeError('Failed to fetch'),
    Object.assign(new Error('确认中'), { status: 500 }),
    Object.assign(new Error('网关超时'), { status: 504 }),
    Object.assign(new Error('收到无效回执'), { refundOutcomeUnknown: true }),
  ]) {
    const page = await boot();
    open(page, 101); await settle(page, page.requests[0], preview(101));
    page.setPrompt('fixture first reason');
    const submit = button(modal(page), '确认发起退款').props.onClick;
    submit(); page.commit();
    await settle(page, page.refundResults[0], failure, true);
    assert.equal(modal(page), undefined);
    assert.deepEqual(page.alerts, [failure.message]);
    submit(); page.commit();
    assert.deepEqual(page.refunds, [['101', 'fixture first reason', 500, undefined]]);
    assert.equal(page.prompts.length, 1);
  }
});

test('refund adapter only treats an explicit rejection as retryable and requires a complete receipt', async () => {
  const source = fs.readFileSync(path.join(root, 'src/api/orders.ts'), 'utf8');
  const code = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 },
  }).outputText;
  const receipt = { order_no: 'order-1', out_refund_no: 'refund-1', status: 'refunding', request_status: 'accepted', refund_fee_fen: 500,
    refund_amount: 50, old_stones: 80, new_stones: 30 };
  let outcome = receipt;
  let calls = 0;
  const post = async (url, body) => {
    calls++;
    assert.equal(url, '/order/101');
    assert.equal(body.reason, 'approved');
    assert.equal(body.expected_refund_fee_fen, 500);
    if (outcome instanceof Error) throw outcome;
    return { data: outcome };
  };
  const api = {};
  vm.runInNewContext(code, {
    Error, exports: api,
    require: id => {
      if (id === '../utils/request') return { post };
      assert.equal(id, '../config/api');
      return { API_ENDPOINTS: { ORDERS: { VIRTUAL_PAY_REFUND: id => '/order/' + id } } };
    },
  });
  const submit = () => api.refundVirtualPayOrder('101', 'approved', 500);
  assert.equal(await submit(), receipt);
  outcome = Object.assign(new Error('rejected'), { status: 400 });
  await assert.rejects(submit, e => e === outcome && !e.refundOutcomeUnknown);
  const unknown = [
    Object.assign(new Error('timeout'), { name: 'AbortError' }),
    new TypeError('offline'), Object.assign(new Error('gateway'), { status: 504 }),
    null, {}, { ...receipt, order_no: '' }, { ...receipt, status: 'success' },
    { ...receipt, new_stones: 80 }, { ...receipt, out_refund_no: '' },
    { ...receipt, refund_amount: 0, new_stones: 80 },
    { ...receipt, refund_fee_fen: 0 }, { ...receipt, refund_fee_fen: 499 }, { ...receipt, refund_fee_fen: '500' },
    { ...receipt, request_status: 'unknown' }, { ...receipt, request_status: 'released' },
    { ...receipt, request_status: 'completed' }, { ...receipt, status: 'refunded' },
  ];
  for (outcome of unknown) await assert.rejects(submit, { refundOutcomeUnknown: true });
  assert.equal(calls, 2 + unknown.length);
});

test('a different order receipt cannot be announced as a successful refund', async () => {
  const page = await boot();
  open(page, 101); await settle(page, page.requests[0], preview(101));
  page.setPrompt('fixture first reason');
  click(page, button(modal(page), '确认发起退款'));
  await settle(page, page.refundResult, { order_no: 'fixture-order-202', refund_amount: 50, old_stones: 80, new_stones: 30 });
  assert.equal(modal(page), undefined);
  assert.deepEqual(page.alerts, ['退款回执与订单不一致，请刷新订单核对进度']);
  assert.equal(page.refunds.length, 1);
});

test('list, mobile card and detail reject an unbound refund preview before prompting or sending', async () => {
  for (const entry of ['list', 'mobile', 'detail']) {
    const page = await boot({ mobile: entry === 'mobile', deferDetails: true });
    if (entry === 'detail') {
      viewDetail(page, 101, 'URL');
      await settle(page, page.detailRequests[0], detail(101));
      click(page, button(drawer(page), '虚拟支付退款'));
    } else if (entry === 'mobile') {
      click(page, button(byClass(page.tree, 'order-card').find(item => item.key === '101'), '退款'));
    } else {
      open(page, 101);
    }
    page.setPrompt('must never send');
    for (const mismatch of [
      { order_no: 'fixture-order-202' }, { user_id: 202 }, { amount_fen: 501 },
      { stones_to_deduct: 5 }, { stones_to_deduct: -1 }, { stones_to_deduct: '50' },
      { current_stones: 49 }, { current_stones: -1, sufficient: false }, { current_stones: 80.5 },
      { current_stones: Number.MAX_SAFE_INTEGER + 1 }, { sufficient: 'false' }, { sufficient: false },
    ]) {
      const request = page.requests.at(-1);
      assert.equal(request.id, '101');
      await settle(page, request, { ...preview(101), ...mismatch });
      const confirm = button(modal(page), '确认发起退款');
      confirm.props.onClick(); page.commit(); await flush();
      assert.equal(page.refunds.length, 0, entry + JSON.stringify(mismatch));
      assert.equal(page.prompts.length, 0);
      assert.equal(confirm.props.disabled, true);
      assert.match(textOf(modal(page)), /退款预览与当前订单不一致/);
      assert.doesNotMatch(textOf(modal(page)), /fixture membership|余额充足/);
      click(page, button(modal(page), '重新加载'));
    }
    await settle(page, page.requests.at(-1), preview(101));
    assertReady(page, 101);
  }
});

test('matching malformed order and preview values still cannot authorize a debit', async () => {
  for (const [order, impact] of [
    [{ order_no: ' ' }, { order_no: ' ' }], [{ user_id: 0 }, { user_id: 0 }],
    [{ amount: 0 }, { stones_to_deduct: 0 }], [{ amount: -5 }, { stones_to_deduct: -5 }],
    [{ amount: 1.5 }, { stones_to_deduct: 1.5 }], [{ amount_fen: -5 }, { amount_fen: -5 }],
    [{ amount_fen: '500' }, { amount_fen: '500' }],
    [{ user_id: Number.MAX_SAFE_INTEGER + 1 }, { user_id: Number.MAX_SAFE_INTEGER + 1 }],
  ]) {
    const page = await boot({ list: [{ ...orders[0], ...order }] });
    open(page, 101);
    await settle(page, page.requests[0], { ...preview(101), ...impact });
    page.setPrompt('must never send');
    const confirm = button(modal(page), '确认发起退款');
    confirm.props.onClick(); page.commit(); await flush();
    assert.equal(confirm.props.disabled, true);
    assert.equal(page.prompts.length, 0);
    assert.equal(page.refunds.length, 0);
  }
});

test('a previously rendered refund handler rechecks the full impact and invalidates a corrupted preview', async () => {
  for (const change of [
    { order_no: 'fixture-order-202' }, { user_id: 202 }, { stones_to_deduct: 5 },
    { amount_fen: 50 }, { current_stones: 49 }, { sufficient: false },
  ]) {
    const page = await boot();
    const response = preview(101);
    open(page, 101);
    await settle(page, page.requests[0], response);
    const submit = button(modal(page), '确认发起退款').props.onClick;
    page.setPrompt('must never send');
    Object.assign(response, change);
    submit(); page.commit(); await flush();
    assert.equal(page.prompts.length, 0);
    assert.equal(page.refunds.length, 0);
    assert.match(textOf(modal(page)), /退款预览与当前订单不一致/);
    Object.assign(response, preview(101));
    submit(); page.commit(); await flush();
    assert.equal(page.prompts.length, 0);
    assert.equal(page.refunds.length, 0);
  }
});

test('insufficient balance blocks a direct handler while an exact balance still works and unverified legacy zero fen cannot be debited', async () => {
  const legacy = await boot({ list: [{ ...orders[0], user_id: 73, amount_fen: 0 }] });
  open(legacy, 101);
  await settle(legacy, legacy.requests[0], { ...preview(101), user_id: 73, amount_fen: 0, current_stones: 50 });
  assert.match(textOf(modal(legacy)), /未核价/);
  assert.equal(button(modal(legacy), '确认发起退款').props.disabled, true);
  button(modal(legacy), '确认发起退款').props.onClick(); legacy.commit(); await flush();
  assert.equal(legacy.prompts.length, 0);
  assert.equal(legacy.refunds.length, 0);
  const page = await boot({ list: [{ ...orders[0], user_id: 73 }] });
  const impact = { ...preview(101), user_id: 73 };
  open(page, 101);
  await settle(page, page.requests[0], { ...impact, current_stones: 49, sufficient: false });
  assert.match(textOf(modal(page)), /余额不足，无法发起/);
  page.setPrompt('approved');
  button(modal(page), '确认发起退款').props.onClick(); page.commit(); await flush();
  assert.equal(page.prompts.length, 0);
  assert.equal(page.refunds.length, 0);
  dismiss(page, 'cancel');
  open(page, 101);
  await settle(page, page.requests[1], { ...impact, current_stones: 50 });
  assertReady(page, 101);
  click(page, button(modal(page), '确认发起退款'));
  assert.deepEqual(page.refunds, [['101', 'approved', 500, undefined]]);
  // A different deposit can land after the preview and before the server locks the wallet.
  await settle(page, page.refundResult, { order_no: impact.order_no, out_refund_no: 'fixture-refund-101',
    status: 'refunding', request_status: 'accepted', refund_fee_fen: 500, refund_amount: 50, old_stones: 62, new_stones: 12 });
  assert.match(page.alerts[0], /退款已提交.*fixture-order-101/);
});

test('same-order receipt with a different debit is held for review and never announced as success', async () => {
  const page = await boot();
  open(page, 101);
  const impact = preview(101);
  await settle(page, page.requests[0], impact);
  page.setPrompt('approved');
  const submit = button(modal(page), '确认发起退款').props.onClick;
  submit(); page.commit();
  // The receipt is arithmetically valid. Match the debit confirmed at submit time.
  impact.stones_to_deduct = 5;
  await settle(page, page.refundResult, { order_no: 'fixture-order-101', out_refund_no: 'fixture-refund-101',
    status: 'refunding', request_status: 'accepted', refund_fee_fen: 500, refund_amount: 5, old_stones: 80, new_stones: 75 });
  assert.equal(modal(page), undefined);
  assert.deepEqual(page.alerts, ['退款回执与订单不一致，请刷新订单核对进度']);
  submit(); page.commit();
  assert.deepEqual(page.refunds, [['101', 'approved', 500, undefined]]);
  assert.equal(page.prompts.length, 1);
});

test('a changed or superseded refund preview cannot send when the reason prompt returns', async () => {
  for (const action of ['changed', 'superseded']) {
    const page = await boot();
    open(page, 101);
    const impact = preview(101);
    await settle(page, page.requests[0], impact);
    page.setPrompt(() => {
      if (action === 'changed') impact.user_id = 202;
      else open(page, 202);
      return 'obsolete';
    });
    click(page, button(modal(page), '确认发起退款'));
    assert.equal(page.prompts.length, 1);
    assert.equal(page.refunds.length, 0);
    if (action === 'changed') assert.match(textOf(modal(page)), /退款预览与当前订单不一致/);
    else {
      await settle(page, page.requests[1], preview(202));
      assertReady(page, 202);
    }
  }
});

test('a released attempt is identity-bound to the fresh preview and explains that the debit was restored', async () => {
  const page = await boot();
  open(page, 101);
  await settle(page, page.requests[0], { ...preview(101), previous_refund_id: 'RF-released-101' });
  page.setPrompt('fresh reviewed request');
  click(page, button(modal(page), '确认发起退款'));
  assert.deepEqual(page.refunds, [['101', 'fresh reviewed request', 500, 'RF-released-101']]);
  await settle(page, page.refundResult, refundResponse(101, {
    status: 'success', request_status: 'released', message: '',
  }));
  assert.match(page.alerts.at(-1), /微信已明确拒绝，本次预扣已返还/);
  assert.equal(modal(page), undefined);
});

test('a matched success receipt is shown as confirmed and never as completed or retryable', async () => {
  const page = await boot();
  open(page, 101);
  await settle(page, page.requests[0], preview(101));
  page.setPrompt('confirmed fixture');
  click(page, button(modal(page), '确认发起退款'));
  await settle(page, page.refundResult, refundResponse(101, {
    request_status: 'confirmed', message: '',
  }));
  assert.match(page.alerts.at(-1), /微信成功退款回执已匹配，本地订单与会员正在结算。请勿再次申请退款/);
  assert.doesNotMatch(page.alerts.at(-1), /已确认完成|可在核对后重试/);
  assert.equal(page.refunds.length, 1);
  assert.equal(page.retries.length, 0);
  assert.equal(modal(page), undefined);
});

test('verification retries only the same explicitly retryable refund after operator confirmation', async () => {
  orders[0].status = 'refunding';
  try {
    const page = await boot();
    page.setConfirm(true);
    click(page, button(row(page, 101), '核对微信侧'));
    assert.deepEqual(page.verifications, [['101']]);
    await settle(page, page.verifyResults[0], {
      order_no: 'fixture-order-101', wechat_state: 'PROCESSING', settled: false,
      message: '微信明确返回退款处理中', can_retry: true, out_refund_no: 'RF-fixture-101',
    });
    assert.deepEqual(page.retries, [['101', 'RF-fixture-101']]);
    await settle(page, page.retryResults[0], refundResponse(101, { request_status: 'retryable', message: '已用原退款单重试' }));
    assert.deepEqual(page.alerts, ['微信明确返回退款处理中', '已用原退款单重试']);
  } finally {
    orders[0].status = 'success';
  }
});

test('verification without retry authority remains read-only and never claims completion', async () => {
  orders[0].status = 'refunding';
  try {
    const page = await boot();
    page.setConfirm(true);
    click(page, button(row(page, 101), '核对微信侧'));
    await settle(page, page.verifyResults[0], {
      order_no: 'fixture-order-101', wechat_state: 'PAID', settled: false,
      message: '原支付单仍为已支付，退款结果待回执核对', can_retry: false,
    });
    assert.deepEqual(page.retries, []);
    assert.deepEqual(page.alerts, ['原支付单仍为已支付，退款结果待回执核对']);
  } finally {
    orders[0].status = 'success';
  }
});

test('原价、微信实付、优惠与前次退款身份完整绑定，点击后被替换的预览不能再次生效', async () => {
  const discounted = { ...preview(101), order_amount_fen: 500, amount_fen: 400, coupon_fee_fen: 100, previous_refund_id: 'RF-prev-101' };
  for (const change of [
    { order_amount_fen: 501 }, { order_amount_fen: undefined }, { coupon_fee_fen: undefined },
    { coupon_fee_fen: 99 }, { coupon_fee_fen: '100' }, { amount_fen: 0, coupon_fee_fen: 500 },
    { amount_fen: 550, coupon_fee_fen: -50 }, { amount_fen: 400.5, coupon_fee_fen: 99.5 },
    { previous_refund_id: 7 }, { previous_refund_id: '   ' },
  ]) {
    const page = await boot();
    open(page, 101);
    await settle(page, page.requests[0], { ...discounted, ...change });
    assert.equal(button(modal(page), '确认发起退款').props.disabled, true, JSON.stringify(change));
    assert.equal(page.refunds.length, 0);
  }
  for (const change of [{ previous_refund_id: 'RF-other-101' }, { amount_fen: 300, coupon_fee_fen: 200 }]) {
    const impact = { ...discounted };
    const page = await boot();
    open(page, 101);
    await settle(page, page.requests[0], impact);
    assertReady(page, 101);
    assert.match(textOf(modal(page)), /渠道实付可退.*4.00/);
    page.setPrompt(() => { Object.assign(impact, change); return 'changed'; });
    click(page, button(modal(page), '确认发起退款'));
    assert.equal(page.refunds.length, 0);
    assert.match(textOf(modal(page)), /退款预览与当前订单不一致/);
  }
  const page = await boot();
  open(page, 101);
  await settle(page, page.requests[0], discounted);
  page.setPrompt('approved');
  click(page, button(modal(page), '确认发起退款'));
  assert.deepEqual(page.refunds, [['101', 'approved', 400, 'RF-prev-101']]);
  await settle(page, page.refundResult, refundResponse(101, { refund_fee_fen: 500 }));
  assert.deepEqual(page.alerts, ['退款回执与订单不一致，请刷新订单核对进度']);
  assert.equal(modal(page), undefined);
});

test('核对结果错单、未明确授权或重复点击时不能发起第二笔退款', async () => {
  for (const change of [{ order_no: 'other' }, { can_retry: 'true' }, { settled: null }, { out_refund_no: '  ' }, {}]) {
    const page = await boot({ list: [{ ...orders[0], status: 'refunding' }] });
    page.setConfirm(true);
    const verify = button(row(page, 101), '核对微信侧').props.onClick;
    verify(); verify(); page.commit();
    assert.deepEqual(page.verifications, [['101']]);
    await settle(page, page.verifyResults[0], {
      order_no: 'fixture-order-101', settled: false, message: '处理中', can_retry: true, out_refund_no: 'RF-fixture-101', ...change,
    });
    if (Object.keys(change).length) {
      assert.deepEqual(page.retries, []);
    } else {
      assert.deepEqual(page.retries, [['101', 'RF-fixture-101']]);
      await settle(page, page.retryResults[0], refundResponse(101, { out_refund_no: 'RF-other-101' }));
      assert.match(page.alerts.at(-1), /退款回执与订单不一致/);
    }
  }
});

test('会员退款预览区分本单授予、精确回退、永久权益、后续有效资格和旧版空计划', async () => {
  for (const [plan, expected] of [
    ['revoke', /仅撤销本单授予的会员权益/],
    ['restored_prev', /按本单快照回退到授予前的权益/],
    ['unchanged', /原有永久会员未被本单覆盖/],
    ['skipped_superseded', /后续有效权益.*保留.*人工核对/],
    ['none', /本单无会员权益需要处理/],
  ]) {
    const member = plan === 'none' ? undefined : {
      plan_title: '权益示例', recover_plan: plan,
      source_order_no: ['revoke','restored_prev'].includes(plan) ? 'fixture-order-101' : 'other',
    };
    // 旧预览顶层固定为 none，实际计划只在子项上。
    for (const header of new Set([plan, 'none'])) {
      const page = await boot();
      open(page, 101);
      await settle(page, page.requests[0], { ...preview(101), membership_recover_plan: header, membership: member });
      assertReady(page, 101);
      const view = textOf(modal(page));
      assert.match(view, expected);
      assert.doesNotMatch(view, /并回收会员|将自动回收|自动恢复会员/);
      if (member) assert.match(view, /权益示例/);
      assert.deepEqual(page.refunds, []);
    }
  }
});

test('无会员子项仍提示退款后人工核对，核对原因不泄漏代码或承诺恢复资格', async () => {
  for (const [code, expected] of [
    ['membership_snapshot_missing', /缺少本单权益快照/],
    ['membership_snapshot_mismatch', /权益快照与原单不符/],
    ['membership_changed', /当前会员权益已变更/],
    ['membership_superseded', /后续有效权益/],
    ['membership_previous_unverified', /无法核实授予前的权益/],
    ['future_reason', /权益依据待核实/],
    [undefined, /权益依据待核实/],
  ]) {
    for (const nested of [true,false]) {
      const page = await boot();
      open(page, 101);
      await settle(page, page.requests[0], {
        ...preview(101), membership_recover_plan: 'manual_review',
        membership_review_reason: nested ? undefined : code,
        membership: nested ? { plan_title: '旧会员', recover_plan: 'manual_review',
          review_reason: code, recover_detail: '本单首次授予，退款后整段撤销' } : undefined,
      });
      assertReady(page, 101);
      const view = textOf(modal(page));
      assert.match(view, expected);
      assert.match(view, /人工核对/);
      assert.match(view, /保留现有权益/);
      assert.doesNotMatch(view, /会员，无需处理|整段撤销|并回收会员|自动恢复会员|future_reason|membership_/);
      assert.deepEqual(page.refunds, []);
    }
  }
});

test('会员计划冲突、错单或确认期间权益变化均阻止发起退款，不能沿用旧预览', async () => {
  const member = { plan_title: '月卡', source_order_no: 'fixture-order-101', recover_plan: 'revoke' };
  for (const change of [
    {membership_recover_plan:'unknown'},
    {membership_recover_plan:'manual_review',membership:member},
    {membership_review_reason:'membership_snapshot_missing',membership:member},
    {membership_recover_plan:'manual_review',membership_review_reason:'membership_snapshot_missing',
      membership:{recover_plan:'manual_review',review_reason:'membership_changed'}},
    {membership_recover_plan:'revoke',membership:{...member,source_order_no:'other'}},
    {membership:[]}, {membership:{...member,plan_title:{}}}, {membership:{recover_plan:false}},
  ]) {
    const page = await boot();
    open(page, 101);
    await settle(page, page.requests[0], { ...preview(101), ...change });
    assert.match(textOf(modal(page)), /会员.*核对/);
    assert.equal(button(modal(page), '确认发起退款').props.disabled, true);
    button(modal(page),'确认发起退款').props.onClick(); page.commit();
    assert.deepEqual(page.prompts, []);
    assert.deepEqual(page.refunds, []);
  }
  for (const change of [{recover_plan:'restored_prev'}, {source_order_no:'other'}, {plan_title:'不同的权益'}]) {
    const page = await boot();
    const quote = {...preview(101), membership:{...member}};
    open(page, 101);
    await settle(page, page.requests[0], quote);
    page.setPrompt(() => { Object.assign(quote.membership,change); return '旧计划'; });
    click(page,button(modal(page),'确认发起退款'));
    assert.match(textOf(modal(page)), /退款预览与当前订单不一致/);
    assert.deepEqual(page.refunds, []);
  }
});

test('会员需人工核对并不重复提交已核实的退款，也不提示会员已回收', async () => {
  const page = await boot();
  open(page,101);
  await settle(page,page.requests[0],{ ...preview(101), membership:undefined,
    membership_recover_plan:'manual_review', membership_review_reason:'membership_snapshot_missing' });
  page.setPrompt('核对订单');
  const submit=button(modal(page),'确认发起退款').props.onClick;
  submit(); submit(); page.commit();
  await settle(page,page.refundResult,refundResponse(101,{status:'refunded',request_status:'completed',message:'微信退款已完成'}));
  submit(); page.commit();
  assert.deepEqual(page.refunds,[['101','核对订单',500,undefined]]);
  assert.match(page.alerts.at(-1),/微信退款已完成.*会员.*核对/s);
  assert.doesNotMatch(page.alerts.at(-1),/会员已回收|自动恢复会员|重新申请退款/);
});

test('旧版会员预览保留可复核的续期前到期时间和后续授予订单，缺计划不能伪装成无会员',async()=>{
  for (const [member, expected] of [
    [{recover_plan:'restored_prev',recover_detail:'回滚到期时间 2026-11-01 18:35（本单续期前快照）',source_order_no:'fixture-order-101'}, /2026-11-01 18:35/],
    [{recover_plan:'skipped_superseded',source_order_no:'fixture-later-201'}, /fixture-later-201/],
  ]) {
    const page=await boot();
    open(page,101);
    await settle(page,page.requests[0],{...preview(101),membership_recover_plan:'none',membership:member});
    assertReady(page,101);
    assert.match(textOf(modal(page)),expected);
    assert.doesNotMatch(textOf(modal(page)),/并回收会员|本单无会员权益/);
  }
  const page=await boot();
  open(page,101);
  await settle(page,page.requests[0],{...preview(101),membership:{plan_title:'旧版权益'}});
  assert.doesNotMatch(textOf(modal(page)),/本单无会员权益/);
  assert.equal(button(modal(page),'确认发起退款').props.disabled,true);
  assert.deepEqual(page.refunds,[]);
});

test('微信成功回执与本次申请冲突时核查结果只提示人工核对，不重发或释放预扣',async()=>{
  orders[0].status='refunding';
  try {
    const page=await boot();
    page.setConfirm(true);
    click(page,button(row(page,101),'核对微信侧'));
    const message='退款号冲突，预扣已冻结待核，请核对两笔退款和流水';
    await settle(page,page.verifyResults[0],{order_no:'fixture-order-101',wechat_state:'REFUNDED',settled:false,can_retry:false,out_refund_no:'RF-old',message});
    assert.deepEqual(page.retries,[]);
    assert.deepEqual(page.alerts,[message]);
  }finally{
    orders[0].status='success';
  }
});

test('支付监控可独立筛选冲突回执，只允许重放正常的未处理通知', async () => {
  const logs = ['xpay_refund_conflict', 'xpay_refund_notify', 'xpay_goods_deliver_notify'].map((event, i) =>
    ({ id: i + 11, user_id: 101, event, out_trade_no: orders[0].order_no, processed: i === 2 }));
  const queries = [], replays = [];
  const page = await boot({ paymentMonitor: true, paymentAPI: {
    getVirtualPayHealth: async () => null,
    getCalibrationSummary: async () => null,
    getXPayLogs: async params => { queries.push(params); return { list: logs, total: logs.length, page: 1 }; },
    replayXPayLog: async id => { replays.push(id); },
  } });
  const rows = nodes(page.tree, node => node.type === 'tr' && ['11','12','13'].includes(node.key));
  assert.equal(rows.length, 3);
  assert.match(textOf(rows[0]), /退款号冲突/);
  assert.doesNotMatch(textOf(rows[0]), /重放处理|xpay_refund_conflict/);
  assert.doesNotMatch(textOf(rows[2]), /重放处理/);
  page.setConfirm(true);
  click(page, button(rows[1], '重放处理'));
  await flush(); page.commit();
  assert.deepEqual(replays, [12]);
  const filter = nodes(page.tree, node => node.type === 'select' && textOf(node).includes('退款号冲突'))[0];
  assert.ok(filter);
  filter.props.onChange({ target: { value: 'xpay_refund_conflict' } }); page.commit();
  click(page, button(page.tree, '查询'));
  await flush(); page.commit();
  assert.equal(queries.at(-1).event, 'xpay_refund_conflict');
  assert.deepEqual(replays, [12]);
});

test('订单推送明细拒绝相似单号，切换订单后旧响应或报错都不能污染本单', async () => {
  for (const lateFailure of [false, true]) {
    const requests = [];
    const page = await boot({ paymentAPI: { getXPayLogs: query => {
      const data = deferred(); requests.push({ query, data }); return data.promise;
    } } });
    for (const id of [101, 202]) {
      click(page, byClass(row(page, id), 'btn-view')[0]);
      await flush(); page.commit();
    }
    assert.equal(requests.length, 2);
    const current = { id: 99, event: 'xpay_refund_conflict', out_trade_no: orders[1].order_no, processed: false };
    await settle(page, requests[1].data, { list: [current, { ...current, id: 98, event: 'xpay_coin_pay_notify', out_trade_no: current.out_trade_no + '-other' }] });
    const events = () => byClass(page.tree, 'related-log-event').map(textOf);
    assert.deepEqual(events(), ['退款号冲突']);
    await settle(page, requests[0].data, lateFailure ? new Error('旧单失败') : {
      list: [{ ...current, id: 76, event: 'xpay_refund_notify', out_trade_no: orders[0].order_no }],
    }, lateFailure);
    assert.deepEqual(events(), ['退款号冲突']);
    assert.doesNotMatch(textOf(page.tree), /旧单失败/);
    assert.deepEqual(requests.map(r => r.query.order_no), orders.map(o => o.order_no));
  }
});
