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

function loadOrdersApi() {
  const posts = [];
  const module = { exports: {} };
  const code = ts.transpileModule(fs.readFileSync(new URL('src/api/orders.ts', root), 'utf8'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020, esModuleInterop: true },
  }).outputText;
  const endpoints = { ORDERS: { VIRTUAL_PAY_REFUND: () => REFUND_PATH } };
  vm.runInNewContext(code, {
    module, exports: module.exports,
    require: name => name === '../utils/request' ? {
      post: async (...args) => { posts.push(args); return { data: { stub: true } }; },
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
