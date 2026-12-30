// The management refund endpoint tells "retry the original refund" and "apply
// for a fresh refund after WeChat rejected the last one" apart by field name.
// These tests pin the request bodies the production API module sends.
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import ts from 'typescript';
import { createRequire } from 'node:module';
const require = createRequire(import.meta.url);
const root = new URL('../', import.meta.url);
const REFUND_PATH = '/fixture/orders/7/virtual-pay-refund';

function loadOrdersApi(override = {}) {
  const posts = [];
  const module = { exports: {} };
  const code = ts.transpileModule(fs.readFileSync(new URL('src/api/orders.ts', root), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
  }).outputText;
  const endpoints = { ORDERS: { VIRTUAL_PAY_REFUND: () => REFUND_PATH } };
  vm.runInNewContext(code, {
    module, exports: module.exports,
    require: name => name === '../utils/request' ? {
      post: async (...args) => {
        posts.push(args);
        const body = args[1];
        return { data: {
          order_no: 'fixture-7', out_refund_no: body.expected_refund_id || 'RF-request-7',
          status: 'refunding', request_status: 'accepted',
          refund_fee_fen: body.expected_refund_fee_fen ?? 500,
          refund_amount: 3, old_stones: 5, new_stones: 2, ...override,
        } };
      },
      get: async () => ({ data: {} }),
    } : name === '../config/api' ? { API_ENDPOINTS: endpoints } : require(name),
  });
  return { api: module.exports, posts };
}

// Bodies are built inside the module realm; copying them keeps strict equality comparable.
const bodies = posts => posts.map(call => ({ ...call[1] }));

test('a fresh refund after a released attempt names the previous refund under the re-apply field', async () => {
  const { api, posts } = loadOrdersApi();
  await api.refundVirtualPayOrder('7', '重新申请', 500, 'RF-released-7');
  assert.equal(posts[0][0], REFUND_PATH);
  assert.deepEqual(bodies(posts), [{
    reason: '重新申请', expected_refund_fee_fen: 500, previous_refund_id: 'RF-released-7',
  }]);
});

test('a first refund sends no refund identity, and retrying the original attempt keeps its own field', async () => {
  const { api, posts } = loadOrdersApi();
  await api.refundVirtualPayOrder('7', '首次申请', 500);
  await api.refundVirtualPayOrder('7', undefined, 300);
  await api.retryVirtualPayRefund('7', 'RF-original-7');
  assert.deepEqual(bodies(posts), [
    { reason: '首次申请', expected_refund_fee_fen: 500 },
    { reason: '', expected_refund_fee_fen: 300 },
    { retry_original: true, expected_refund_id: 'RF-original-7' },
  ]);
});

test('退款回执必须与确认价和原退款单绑定，全部中间态与终态均核对预扣流水', async () => {
  for (const [request_status, status] of [
    ['reserved', 'refunding'], ['retryable', 'refunding'], ['accepted', 'refunding'],
    ['confirmed', 'refunding'], ['completed', 'refunded'], ['released', 'success'],
  ]) {
    const { api } = loadOrdersApi({ request_status, status });
    const submit = await api.refundVirtualPayOrder('7', '已核对', 500);
    assert.equal(submit.request_status, request_status);
    const retry = await api.retryVirtualPayRefund('7', 'RF-original-7');
    assert.equal(retry.out_refund_no, 'RF-original-7');
    const malformed = loadOrdersApi({ request_status, status, new_stones: 3 }).api;
    await assert.rejects(malformed.refundVirtualPayOrder('7', '', 500), { refundOutcomeUnknown: true });
    await assert.rejects(malformed.retryVirtualPayRefund('7', 'RF-original-7'), { refundOutcomeUnknown: true });
  }
  const mismatch = loadOrdersApi({ out_refund_no: 'RF-other-7' }).api;
  await assert.rejects(mismatch.retryVirtualPayRefund('7', 'RF-original-7'), { refundOutcomeUnknown: true });
  const invalid = loadOrdersApi();
  for (const fee of [0, -1, 1.1, '500', Infinity, Number.MAX_SAFE_INTEGER + 1, undefined]) {
    await assert.rejects(invalid.api.refundVirtualPayOrder('7', '', fee));
  }
  await assert.rejects(invalid.api.retryVirtualPayRefund('7', '  '));
  assert.deepEqual(invalid.posts, []);
});
