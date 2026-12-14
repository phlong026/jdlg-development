// Runs the production component with controlled hook state and deferred API results.
// No browser or backend calls; display assertions are React element-tree assertions.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import vm from 'node:vm';
import test from 'node:test';
import React from 'react';
import ts from 'typescript';
import { requireDisplayUtil } from './helpers/display-utils.mjs';
const source = fs.readFileSync(new URL('../src/pages/aiOverview.tsx', import.meta.url), 'utf8');
const js = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, esModuleInterop: true, target: ts.ScriptTarget.ES2020 } }).outputText;
const flush = () => new Promise(resolve => setImmediate(resolve));
function textOf(node) {
  if (node == null || typeof node === 'boolean') return '';
  if (Array.isArray(node)) return node.map(textOf).join('');
  return typeof node === 'object' ? textOf(node.props?.children) : String(node);
}
function nodes(node, predicate) {
  if (Array.isArray(node)) return node.flatMap(item => nodes(item, predicate));
  if (!node || typeof node !== 'object') return [];
  return [...(predicate(node) ? [node] : []), ...nodes(node.props?.children, predicate)];
}
function mount() {
  let cursor = 0, dirty = false, tree;
  const slots = [], effects = [], requests = [], reports = [], recoveries = [];
  const hooks = {
    ...React,
    useState(initial) {
      const index = cursor++;
      if (!(index in slots)) slots[index] = typeof initial === 'function' ? initial() : initial;
      return [slots[index], value => { const next = typeof value === 'function' ? value(slots[index]) : value; if (!Object.is(next, slots[index])) { slots[index] = next; dirty = true; } }];
    },
    useMemo(fn) { cursor++; return fn(); },
    useEffect(fn, deps) {
      const index = cursor++, previous = slots[index];
      if (!previous || deps.some((value, n) => !Object.is(value, previous.deps[n]))) {
        slots[index] = { deps, cleanup: previous?.cleanup };
        effects.push(() => { slots[index].cleanup?.(); slots[index].cleanup = fn(); });
      }
    },
  };
  const module = { exports: {} };
  vm.runInNewContext(js, { module, exports: module.exports, console: { error() {} }, require(name) {
    if (name === 'react') return hooks;
    if (name === 'react-router-dom') return { useNavigate: () => () => {} };
    if (name === '../api/aiOverview') return { getAIOverview: () => new Promise((resolve, reject) => requests.push({ resolve, reject })) };
    if (name === '../utils/pageLoadError') return { reportPageLoadError: (...args) => reports.push(args), reportPageLoadRecovered: (...args) => recoveries.push(args) };
    if (name.includes('useIsMobile')) return {useIsMobile:()=>false};
  if (name.endsWith('.scss')) return {};
    if (requireDisplayUtil(name)) return requireDisplayUtil(name);
    throw new Error(name);
  } });
  const page = {
    requests, reports, recoveries,
    get tree() { return tree; },
    render() {
      let cycles = 0;
      do { assert.ok(cycles++ < 20); cursor = 0; dirty = false; tree = module.exports.default(); effects.splice(0).forEach(fn => fn()); } while (dirty);
    },
    click(label) {
      const button = nodes(tree, node => node.type === 'button' && textOf(node) === label)[0];
      assert.ok(button, `Missing button ${label}`); assert.ok(!button.props.disabled); button.props.onClick(); page.render();
    },
    unmount() { slots.forEach(slot => slot?.cleanup?.()); },
  };
  page.render(); return page;
}
const fixture = {
  kpi: { today: { total: 0, success_rate: 0, stones_revenue: 0, cost_yuan: 0, margin_rate: null }, yesterday: { total: 0, success_rate: 0 }, cost_note: 'fixture cost basis', cost_landed_ratio: 0 },
  queues: { image: { failed: 0, timeout: 0 } }, trend: [], scenes: [], suppliers: [], chain: [], fail_reasons: [], tools_top: [], alerts: [],
};

test('AI overview never presents failed/loading data as zero revenue or no failures', async () => {
  const page = mount();
  assert.match(textOf(page.tree), /正在加载 AI 运营数据/);
  assert.doesNotMatch(textOf(page.tree), /近 7 日无失败任务|今日灵石收入/);
  page.requests[0].reject(new Error('fixture unavailable')); await flush(); page.render();
  assert.match(textOf(page.tree), /无法判断调用量、收入或异常数量/);
  assert.doesNotMatch(textOf(page.tree), /近 7 日无失败任务|今日灵石收入/);
  assert.equal(page.reports.length, 1);
  page.click('重新加载');
  assert.equal(page.requests.length, 2);
  page.requests[1].resolve(fixture); await flush(); page.render();
  assert.match(textOf(page.tree), /今日灵石收入/);
  assert.match(textOf(page.tree), /近 7 日无失败任务/);
  assert.equal(page.recoveries.length, 1);
});

test('AI overview refresh hides the previous report until current data is known', async () => {
  const page = mount(); page.requests[0].resolve(fixture); await flush(); page.render();
  page.click('刷新');
  assert.match(textOf(page.tree), /正在加载 AI 运营数据/);
  assert.doesNotMatch(textOf(page.tree), /近 7 日无失败任务/);
  page.unmount(); page.requests[1].reject(new Error('late failure')); await flush();
  assert.equal(page.reports.length, 0, 'a departed page cannot surface a late error');
});

test('AI overview separates 2K, 4K and agent routes and marks unsettled spend as pending reconciliation', async () => {
  const page = mount();
  page.requests[0].resolve({
    ...fixture,
    image_routes: [
      { quality: '2K', primary: 'gpt-image-2.6-web', secondary: 'gemini-nano-banana-3', manual: 'seedream-5-5-261028', agent: false, rollout_percent: 10, legacy_model: 'gpt-image-2.6-sunburst' },
      { quality: '4K', primary: 'gemini-nano-banana-3', secondary: 'gemini-nano-banana-2.1', manual: 'gpt-image-2.6-sunburst', agent: false },
      { quality: '2K', primary: 'gpt-image-2.6-web', secondary: 'gemini-nano-banana-3', manual: '人工复核后补图', agent: true },
      { quality: '4K', primary: 'gemini-nano-banana-2.1', secondary: '', manual: '', agent: true },
    ],
    image_spend_7d: { attempts: 4, delivered: 2, pending: 1, reconciled: 3, refunded_stones: 20, estimated_usd: 0.12, actual_usd: null },
  });
  await flush(); page.render();
  const copy = textOf(page.tree);
  const routeCards = nodes(page.tree, node => node.type?.name === 'ImageRouteCard');
  assert.equal(routeCards.length, 4);
  assert.deepEqual(routeCards.map(node => node.props.route.quality), ['2K', '4K', '2K', '4K']);
  assert.deepEqual(routeCards.map(node => node.props.route.agent), [false, false, true, true]);
  assert.equal(routeCards[0].props.route.rollout_percent, 10);
  const ordinary4K = textOf(routeCards[1].type(routeCards[1].props));
  assert.match(ordinary4K, /主模型.*gemini-nano-banana-3.*次模型.*gemini-nano-banana-2\.1.*手工备选.*gpt-image-2\.6-sunburst/);
  const spend = nodes(page.tree, node => node.type?.name === 'ImageSpendSummary')[0];
  assert.equal(spend.props.spend.pending, 1);
  assert.equal(spend.props.spend.actual_usd, null);
  assert.match(copy, /不自动重复提交/);
  assert.doesNotMatch(copy, /主力服务失败时，系统按此顺序尝试备用服务/);
});

test('全量分辨率分流只展示普通与智能体实际使用的模型，不提示切换或补图', async () => {
  const page = mount();
  const image_routes = [false, true].flatMap(agent => [
    { agent, quality: '2K', primary: 'gpt-image-2.5-web', rollout_percent: 100 },
    { agent, quality: '4K', primary: 'gemini-nano-banana-3', rollout_percent: 100 },
  ]);
  page.requests[0].resolve({ ...fixture, image_routes });
  await flush(); page.render();
  const cards = nodes(page.tree, n => n.type?.name === 'ImageRouteCard').map(n => textOf(n.type(n.props)));
  assert.equal(cards.length, 4);
  for (const [index, card] of cards.entries()) {
    assert.ok(card.includes(image_routes[index].primary));
    assert.doesNotMatch(card, /手工备选|人工对账后补图|灰度比例|次模型/);
  }
  assert.doesNotMatch(textOf(page.tree), /切换次模型|备用服务/);
  assert.match(textOf(page.tree), /不自动重复提交/);
});
