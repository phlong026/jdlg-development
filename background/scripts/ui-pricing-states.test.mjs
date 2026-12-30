// Deterministic component-state tests with controlled hooks; no browser or backend writes.
import test from 'node:test';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import { requireDisplayUtil } from './helpers/display-utils.mjs';
const require = createRequire(import.meta.url);
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const appRoot = fileURLToPath(new URL('..', import.meta.url));
const ts = require(path.join(appRoot, 'node_modules/typescript'));
const React = require(path.join(appRoot, 'node_modules/react'));
const sourcePath = process.argv[2] || path.join(appRoot, 'src/pages/aiPricing.tsx');
const source = fs.readFileSync(sourcePath, 'utf8') + '\nexport { AdjustPricingModal, PricingHistoryModal };\n';
const sourceJs = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020, esModuleInterop: true } }).outputText;
const baseItem = { scene: 'ai_draw_single', revision: '9007199254740993', label: '单张绘画', stones: 10, usage_7d: 20, success_7d: 20, failed_rate_7d: 0, stones_revenue_7d: 200, cost_yuan_est: 0.2, margin_rate: 0.8, updated_at: '2026-10-01T00:00:00Z' };
const version = { id: 1, scene: baseItem.scene, old_stones: 5, new_stones: 10, operator: '测试管理员', note: '测试调价', created_at: '2026-10-01T00:00:00Z' };
const checks = [];
const flush = () => new Promise(resolve => setImmediate(resolve));
let activeRuntime = null;
let api = {};
let calls = [];
let alerts = [];
let navigations = [];
let search = '';
let user = { id: 17, scope: 'platform_admin' };
const fakeReact = {
  ...React,
  useState(initial) {
    const runtime = activeRuntime;
    const index = runtime.cursor++;
    if (!(index in runtime.slots)) runtime.slots[index] = typeof initial === 'function' ? initial() : initial;
    return [runtime.slots[index], value => { runtime.slots[index] = typeof value === 'function' ? value(runtime.slots[index]) : value; }];
  },
  useEffect(effect, deps) {
    const runtime = activeRuntime;
    const index = runtime.cursor++;
    const previous = runtime.slots[index];
    if (!previous || deps.some((value, i) => !Object.is(value, previous.deps[i]))) {
      runtime.slots[index] = { deps, cleanup: previous?.cleanup };
      runtime.pending.push(() => {
        runtime.slots[index].cleanup?.();
        runtime.slots[index].cleanup = effect();
      });
    }
  },
  useMemo(factory) { return factory(); },
  useRef(initial) {
    const runtime = activeRuntime; const index = runtime.cursor++;
    if (!(index in runtime.slots)) runtime.slots[index] = { current: initial };
    return runtime.slots[index];
  },
};
fakeReact.default = fakeReact;
fakeReact.__esModule = true;
const moduleRef = { exports: {} };
const context = vm.createContext({
  module: moduleRef, exports: moduleRef.exports,
  require(name) {
    if (name === 'react') return fakeReact;
    if (name === '../component/ManagementSession') return { useManagementSession: () => ({ user, loading: false }) };
    if (name === 'react-router-dom') return { useNavigate: () => target => navigations.push(target), useSearchParams: () => [new URLSearchParams(search), () => {}] };
    if (name.includes('useIsMobile')) return {useIsMobile:()=>false};
  if (name.endsWith('.scss')) return {};
    if (name === '../utils/pageLoadError') return { reportPageLoadError: () => {} };
    if (name === '../api/aiOverview' || name === '../api/ai') return new Proxy({}, { get: (_, method) => (...args) => api[method](...args) });
    if (requireDisplayUtil(name)) return requireDisplayUtil(name);
    throw new Error(`Unexpected import: ${name}`);
  },
  console: { ...console, error() {} }, URLSearchParams, AbortController,
  alert: message => alerts.push(message), window: { confirm: () => true },
});
vm.runInContext(sourceJs, context, { filename: sourcePath });
const { default: Pricing, AdjustPricingModal: Adjust, PricingHistoryModal: History } = moduleRef.exports;
function resetApi(overrides = {}) {
  calls = []; alerts = []; navigations = [];
  api = {
    saveAIPricing: async payload => { calls.push(JSON.parse(JSON.stringify(payload))); },
    getAIPricingVersions: async () => [version],
    getAIPricingOpsList: async () => [baseItem],
    getAIOverview: async () => ({ suppliers: [], chain: [] }),
    getAgentModels: async () => [],
    ...overrides,
  };
}
function mount(Component, props) {
  const runtime = { slots: [], cursor: 0, pending: [], tree: null };
  runtime.render = () => {
    activeRuntime = runtime; runtime.cursor = 0;
    runtime.tree = Component(props); activeRuntime = null;
    return runtime.tree;
  };
  runtime.effects = () => { const pending = runtime.pending.splice(0); pending.forEach(effect => effect()); };
  runtime.unmount = () => { runtime.slots.forEach(slot => { if (slot && typeof slot.cleanup === 'function') slot.cleanup(); }); };
  runtime.render();
  return runtime;
}
function nodes(tree, predicate) {
  const found = [];
  function walk(node) {
    if (Array.isArray(node)) return node.forEach(walk);
    if (!node || typeof node !== 'object') return;
    if (predicate(node)) found.push(node);
    walk(node.props?.children);
  }
  walk(tree); return found;
}
function textOf(node) {
  if (node === null || node === undefined || typeof node === 'boolean') return '';
  if (Array.isArray(node)) return node.map(textOf).join('');
  if (typeof node !== 'object') return String(node);
  return textOf(node.props?.children);
}
function button(runtime, label) {
  const match = nodes(runtime.tree, node => node.type === 'button' && textOf(node) === label);
  assert.equal(match.length, 1, `Expected one button ${label}, found ${match.length}`);
  return match[0];
}
function byId(runtime, id) { const result = nodes(runtime.tree, node => node.props?.id === id); assert.equal(result.length, 1, id); return result[0]; }
function fill(runtime, id, value) { byId(runtime, id).props.onChange({ target: { value } }); runtime.render(); }
function click(runtime, label) { const node = button(runtime, label); assert.notEqual(node.props.disabled, true, label + ' must be enabled'); const result = node.props.onClick(); runtime.render(); return result; }
function check(name) { checks.push(name); console.log(`PASS ${name}`); }
test('AI pricing keeps confirmation, version and retry states consistent', async () => {
  resetApi();
  let closes = 0;
  let saved = '';
  let modal = mount(Adjust, { item: baseItem, onClose: () => closes++, onSaved: message => saved = message });
  assert.match(textOf(modal.tree), /定价未变化，无需保存/);
  assert.equal(nodes(modal.tree, node => node.type === 'button' && /下一步|二次确认|保存/.test(textOf(node))).length, 0);
  fill(modal, 'aip-price-note', '仅备注');
  click(modal, '关闭');
  assert.equal(closes, 1); assert.equal(calls.length, 0); assert.equal(saved, '');
  check('unchanged price / note-only change closes without request or a fake version');

  resetApi();
  modal = mount(Adjust, { item: baseItem, onClose: () => {}, onSaved: message => saved = message });
  for (const invalid of ['', '-1', '1.5', 'NaN', '9007199254740992']) {
    fill(modal, 'aip-new-stones', invalid);
    assert.equal(button(modal, '下一步（确认调价）').props.disabled, true);
    assert.equal(byId(modal, 'aip-new-stones').props['aria-invalid'], true);
    assert.match(textOf(modal.tree), /有效整数/);
  }
  assert.equal(calls.length, 0);
  check('empty, negative, fractional, non-finite and unsafe values cannot reach confirmation');

  fill(modal, 'aip-new-stones', '12');
  fill(modal, 'aip-price-note', '  成本调整  ');
  click(modal, '下一步（确认调价）');
  assert.equal(calls.length, 0);
  assert.equal(button(modal, '二次确认：改为 12 灵石').props.disabled, false);
  fill(modal, 'aip-new-stones', '15');
  assert.equal(nodes(modal.tree, node => node.type === 'button' && /二次确认/.test(textOf(node))).length, 0);
  click(modal, '下一步（确认调价）');
  fill(modal, 'aip-price-note', '  更新备注  ');
  assert.equal(nodes(modal.tree, node => node.type === 'button' && /二次确认/.test(textOf(node))).length, 0);
  click(modal, '下一步（确认调价）');
  click(modal, '二次确认：改为 15 灵石');
  await flush(); modal.render();
  assert.deepEqual(calls, [{ expected_revision: baseItem.revision, scene: baseItem.scene, stones: 15, note: '更新备注' }]);
  assert.match(saved, /10 → 15 灵石，并写入版本记录/);
  check('changed pricing retains two-step confirmation; later value or note edits reset it; payload stays unchanged');

  resetApi();
  modal = mount(Adjust, { item: baseItem, onClose: () => {}, onSaved: () => {} });
  fill(modal, 'aip-new-stones', '12'); click(modal, '下一步（确认调价）');
  fill(modal, 'aip-new-stones', '10');
  assert.equal(nodes(modal.tree, node => node.type === 'button' && /下一步|二次确认/.test(textOf(node))).length, 0);
  button(modal, '关闭'); assert.equal(calls.length, 0);
  fill(modal, 'aip-new-stones', '0'); click(modal, '下一步（确认调价）'); click(modal, '二次确认：改为 0 灵石'); await flush();
  assert.deepEqual(calls, [{ expected_revision: baseItem.revision, scene: baseItem.scene, stones: 0 }]);
  check('returning to original price removes confirmation; zero remains a valid new price');

  resetApi();
  const parent = mount(Pricing, {}); parent.effects(); await flush(); parent.render();
  click(parent, '历史');
  const historyChild = nodes(parent.tree, node => node.type === History)[0];
  historyChild.props.onRollback(5); parent.render();
  const adjustment = nodes(parent.tree, node => node.type === Adjust)[0];
  assert.equal(adjustment.props.item.stones, 10);
  assert.equal(adjustment.props.initialStones, 5);
  modal = mount(Adjust, adjustment.props);
  assert.match(textOf(modal.tree), /当前定价10 灵石/);
  assert.equal(byId(modal, 'aip-new-stones').props.value, '5');
  assert.equal(calls.length, 0);
  click(modal, '下一步（确认调价）'); assert.equal(calls.length, 0);
  click(modal, '二次确认：改为 5 灵石'); await flush(); parent.render();
  assert.deepEqual(calls, [{ expected_revision: baseItem.revision, scene: baseItem.scene, stones: 5 }]);
  assert.match(textOf(parent.tree), /10 → 5 灵石，并写入版本记录/);
  check('history rollback separates actual current price 10 from target 5 and submits only after second confirmation');

  resetApi({ getAIPricingVersions: async () => { throw new Error('fixture history unavailable'); } });
  let history = mount(History, { scene: baseItem.scene, label: baseItem.label, onClose() {}, onRollback() {} });
  history.effects(); await flush(); history.render();
  assert.match(textOf(history.tree), /调价历史加载失败/);
  assert.doesNotMatch(textOf(history.tree), /还没有调价记录/);
  button(history, '重新加载');
  api.getAIPricingVersions = async () => [version];
  click(history, '重新加载'); history.effects(); history.render();
  assert.match(textOf(history.tree), /加载中/); assert.doesNotMatch(textOf(history.tree), /加载失败/);
  await flush(); history.render();
  button(history, '回滚到 5');
  assert.doesNotMatch(textOf(history.tree), /加载失败|还没有调价记录/);
  check('history failure is explicit, not an empty list; retry transitions through loading to real records');

  resetApi({ getAIPricingVersions: async () => [] });
  history = mount(History, { scene: baseItem.scene, label: baseItem.label, onClose() {}, onRollback() {} });
  history.effects(); await flush(); history.render();
  assert.match(textOf(history.tree), /该场景还没有调价记录（初始定价不产生版本）/);
  assert.doesNotMatch(textOf(history.tree), /加载失败/);
  check('only successful empty history reports no records and preserves initial-version semantics');

  let resolveHistory;
  resetApi({ getAIPricingVersions: () => new Promise(resolve => { resolveHistory = resolve; }) });
  history = mount(History, { scene: baseItem.scene, label: baseItem.label, onClose() {}, onRollback() {} });
  history.effects(); history.unmount(); resolveHistory([version]); await flush(); history.render();
  assert.match(textOf(history.tree), /加载中/);
  assert.equal(nodes(history.tree, node => node.type === 'table').length, 0);
  check('closing history cancels result application, preventing stale response updates');

  let rejectSave;
  resetApi({ saveAIPricing: payload => { calls.push(JSON.parse(JSON.stringify(payload))); return new Promise((_, reject) => { rejectSave = reject; }); } });
  closes = 0;
  modal = mount(Adjust, { item: baseItem, onClose: () => closes++, onSaved() {} });
  fill(modal, 'aip-new-stones', '12'); click(modal, '下一步（确认调价）'); click(modal, '二次确认：改为 12 灵石');
  assert.equal(button(modal, '保存中…').props.disabled, true);
  assert.equal(byId(modal, 'aip-new-stones').props.disabled, true);
  nodes(modal.tree, node => node.props?.className === 'aip-modal-overlay')[0].props.onClick();
  assert.equal(closes, 0);
  rejectSave(new Error('fixture save failed')); await flush(); modal.render();
  assert.match(alerts[0], /保存失败: fixture save failed/);
  assert.equal(button(modal, '二次确认：改为 12 灵石').props.disabled, false);
  assert.equal(byId(modal, 'aip-new-stones').props.value, '12');
  check('saving disables submission and dismissal; failed save retains the intended value and is retryable');



  resetApi();
  const changingProps = { item: baseItem, onClose() {}, onSaved() {} };
  modal = mount(Adjust, changingProps); modal.effects(); modal.render();
  fill(modal, 'aip-new-stones', '12'); click(modal, '下一步（确认调价）');
  const staleConfirm = button(modal, '二次确认：改为 12 灵石');
  changingProps.item = { ...baseItem, scene: 'scene_b', label: '场景 B', stones: 20 };
  modal.render();
  assert.equal(nodes(modal.tree, node => node.type === 'button' && /二次确认/.test(textOf(node))).length, 0);
  staleConfirm.props.onClick(); await flush(); assert.equal(calls.length, 0);
  modal.effects(); modal.render();
  assert.equal(byId(modal, 'aip-new-stones').props.value, '20');
  button(modal, '关闭');
  fill(modal, 'aip-new-stones', '25'); click(modal, '下一步（确认调价）');
  click(modal, '二次确认：改为 25 灵石'); await flush();
  assert.deepEqual(calls, [{ expected_revision: baseItem.revision, scene: 'scene_b', stones: 25 }]);
  assert.ok(source.includes('key={`${adjusting.item.scene}:${adjusting.item.stones}:${adjusting.item.revision}:${adjusting.initialStones ?? adjusting.item.stones}`}'));
  check('A confirmation cannot submit B after props change; target-specific key/reset and fresh B confirmation are required');

  resetApi();
  const samePrice = { item: baseItem, onClose() {}, onSaved() {} };
  modal = mount(Adjust, samePrice); modal.effects(); modal.render();
  fill(modal, 'aip-new-stones', '15'); click(modal, '下一步（确认调价）');
  const beforeRollback = button(modal, '二次确认：改为 15 灵石');
  samePrice.item = { ...baseItem, revision: '9007199254740995' };
  modal.render();
  assert.equal(nodes(modal.tree, node => node.type === 'button' && /二次确认/.test(textOf(node))).length, 0);
  beforeRollback.props.onClick(); await flush();
  assert.equal(calls.length, 0);
  check('a later version at the same price invalidates the previous confirmation');

  resetApi();
  modal = mount(Adjust, { item: { ...baseItem, revision: undefined }, onClose() {}, onSaved() {} });
  fill(modal, 'aip-new-stones', '15');
  assert.equal(button(modal, '下一步（确认调价）').props.disabled, true);
  assert.match(textOf(modal.tree), /刷新/);
  assert.equal(calls.length, 0);
  check('a legacy response with no revision cannot be submitted as initial version zero');

  resetApi({ saveAIPricing: async payload => {
    calls.push(payload);
    throw Object.assign(new Error('定价已更新，请刷新后重新确认'), { status: 409 });
  } });
  modal = mount(Adjust, { item: baseItem, onClose() {}, onSaved() { assert.fail('stale price saved'); } });
  fill(modal, 'aip-new-stones', '15'); click(modal, '下一步（确认调价）');
  click(modal, '二次确认：改为 15 灵石'); await flush(); modal.render();
  assert.equal(calls.length, 1);
  assert.equal(button(modal, '下一步（确认调价）').props.disabled, true);
  assert.match(alerts[0], /刷新/);
  check('conflict never retries automatically or promotes the pending change to a new revision');

  let finishPrice;
  resetApi({ saveAIPricing: payload => { calls.push(JSON.parse(JSON.stringify(payload))); return new Promise(resolve => { finishPrice = resolve; }); } });
  modal = mount(Adjust, { item: baseItem, onClose() {}, onSaved() {} });
  fill(modal, 'aip-new-stones', '12'); click(modal, '下一步（确认调价）');
  const priceHandler = button(modal, '二次确认：改为 12 灵石').props.onClick;
  priceHandler(); priceHandler();
  assert.equal(calls.length, 1); finishPrice(); await flush();
  check('two direct confirmation-handler calls before rerender produce only one pricing request');

  let resolveOldSave;
  let oldSavedCalls = 0;
  let oldCloseCalls = 0;
  resetApi({ saveAIPricing: () => new Promise(resolve => { resolveOldSave = resolve; }) });
  const inflightProps = { item: baseItem, onClose: () => oldCloseCalls++, onSaved: () => oldSavedCalls++ };
  modal = mount(Adjust, inflightProps); modal.effects(); modal.render();
  fill(modal, 'aip-new-stones', '12'); click(modal, '下一步（确认调价）');
  const oldClose = button(modal, '取消').props.onClick;
  button(modal, '二次确认：改为 12 灵石').props.onClick();
  oldClose(); assert.equal(oldCloseCalls, 0);
  inflightProps.item = { ...baseItem, scene: 'scene_b', stones: 20 };
  modal.render(); modal.effects(); modal.render();
  resolveOldSave(); await flush(); modal.render();
  assert.equal(oldSavedCalls, 0);
  assert.equal(byId(modal, 'aip-new-stones').props.value, '20');
  check('same-frame stale close is locked; late save A completion cannot notify or close replacement B');

  resetApi({ saveAIPricing: () => new Promise(resolve => { resolveOldSave = resolve; }) });
  modal = mount(Adjust, { item: baseItem, onClose() {}, onSaved: () => oldSavedCalls++ });
  modal.effects(); modal.render();
  fill(modal, 'aip-new-stones', '12'); click(modal, '下一步（确认调价）');
  button(modal, '二次确认：改为 12 灵石').props.onClick(); modal.unmount();
  resolveOldSave(); await flush();
  assert.equal(oldSavedCalls, 0);
  check('unmounted old pricing modal cannot close the parent replacement through late onSaved');

});


test('pricing business details remain visible without scene identifiers and advanced settings have a direct entry', async () => {
  resetApi({ getAIPricingOpsList: async () => [{ ...baseItem, margin_rate: 0.2 }] });
  const page = mount(Pricing, {}); page.effects(); await flush(); page.render();
  // 场景代码不再以「场景标识」折叠块出现；成本列是近 7 日合计，不是单次
  assert.equal(nodes(page.tree, n => n.type === 'details').length, 0);
  assert.doesNotMatch(textOf(page.tree), /ai_draw_single|场景标识/);
  assert.match(textOf(nodes(page.tree, n => n.type === 'thead')[0]), /近 7 日成本/);
  const row = nodes(page.tree, n => n.type === 'tr' && n.key === baseItem.scene)[0];
  assert.ok(row);
  const visible = row.props.children.filter(n => n?.type === 'td').slice(1).map(textOf).join('|');
  assert.match(visible, /10 灵石/); assert.match(visible, /¥0.20/); assert.match(visible, /20.0%/);
  assert.match(visible, /调价历史/);
  assert.match(textOf(page.tree), /10 灵石 = ¥1/);
  assert.match(textOf(page.tree), /二次确认并自动留痕/);
  assert.match(textOf(page.tree), /失败原因及退款记录/);
  assert.doesNotMatch(textOf(page.tree), /extra_config|JSON|行业单条成本/);
  await click(page, '打开高级设置');
  assert.deepEqual(navigations, ['/ai-config']);
  assert.equal(calls.length, 0, 'opening advanced settings must not change a price');
});

test('高级计费配置仅提交改动的原文，大整数不经过浮点转换', () => {
  const filename = path.join(appRoot, 'src/pages/ai-config.tsx');
  const src = fs.readFileSync(filename, 'utf8') + '\nexport { PricingModal };';
  const js = ts.transpileModule(src, { compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020, esModuleInterop: true } }).outputText;
  const exports = {};
  vm.runInNewContext(js, { exports, require(name) {
    if (name === 'react') return fakeReact;
    if (name === 'react-icons/fi') return require(name);
    return {};
  }, alert: msg => { throw new Error(msg); } }, { filename });
  const initial = '{"reference":9007199254740993}';
  const writes = [];
  const m = mount(exports.PricingModal, { pricing: { ...baseItem, extra_config: initial }, onSave: data => writes.push(data) });
  const field = () => nodes(m.tree, n => n.type === 'textarea')[0];
  const submit = () => nodes(m.tree, n => n.type === 'form')[0].props.onSubmit({ preventDefault() {} });
  assert.equal(field().props.value, initial);
  submit();
  assert.equal(writes[0].extra_config, undefined);
  assert.equal(writes[0].extra_config_json, undefined);
  for (const value of ['{"reference":9007199254740993,"x":2}', '', '{}']) {
    field().props.onChange({ target: { value } });
    m.render(); submit();
    assert.equal(writes.at(-1).extra_config_json, value || undefined);
    assert.equal(writes.at(-1).extra_config, undefined);
    assert.equal(writes.at(-1).expected_revision, baseItem.revision);
  }
});

test('供应商管理按固定分辨率显示模型，旧配置入口不冒充 VIP 线路', async () => {
  resetApi({
    getAIOverview: async () => ({ suppliers: [], image_routes: [
      { quality: '2K', primary: 'gpt-image-2.5-web', agent: false, rollout_percent: 100 },
      { quality: '4K', primary: 'gemini-nano-banana-3', agent: true, rollout_percent: 100 },
    ] }),
    getAIAPIConfigList: async () => [{ id: 1, task_type: 'ai_draw', provider_code: 'gpt-image-2-vip', provider_name: 'GPT-Image-2 VIP', is_active: true }],
    getAIOpsSettings: async () => null,
  });
  search = 'tab=provider';
  try {
    const page = mount(Pricing, {}); page.effects(); await flush(); page.render();
    const copy = textOf(page.tree);
    assert.match(copy, /gpt-image-2\.5-web/);
    assert.match(copy, /gemini-nano-banana-3/);
    assert.doesNotMatch(copy, /手工备选|灰度比例|次模型|VIP/);
  } finally { search = ''; }
});

test('仅平台管理员在供应商页读取助手模型，目录失败时可单独重试且不影响生图路线', async () => {
  let requests = 0, overviewReads = 0;
  resetApi({
    getAIOverview: async () => {
      overviewReads++;
      return { suppliers: [], image_routes: [{ quality: '2K', primary: 'image-primary' }] };
    },
    getAIAPIConfigList: async () => [],
    getAIOpsSettings: async () => null,
    getAgentModels: async () => { requests++; throw new Error('private failure'); },
  });
  const page = mount(Pricing, {});
  const refresh = async () => { page.render(); page.effects(); await flush(); page.render(); };
  try {
    await refresh();
    assert.equal(requests, 0);
    search = 'tab=provider';
    user.scope = 'crm_only';
    await refresh();
    assert.equal(requests, 0);
    assert.doesNotMatch(textOf(page.tree), /甲第AI助手模型/);
    user.scope = 'platform_admin';
    await refresh();
    assert.equal(requests, 1);
    assert.match(textOf(page.tree), /助手模型加载失败/);
    assert.match(textOf(page.tree), /image-primary/);
    assert.doesNotMatch(textOf(page.tree), /private failure|暂无助手模型/);
    const readsBeforeRetry = overviewReads;
    api.getAgentModels = async () => [
      { id: 1, display_name: '设计助手', model_id: 'design-v2', is_enabled: true, is_default: true, capabilities: ['text', 'image_input', 'pdf_input', 'function_call'], api_key: 'private-field' },
      { id: 2, display_name: '旧版助手', model_id: 'legacy', is_enabled: false, is_default: false, capabilities: null },
    ];
    click(page, '重试'); await refresh();
    const section = nodes(page.tree, n => n.type === 'section' && textOf(n).includes('甲第AI助手模型'))[0];
    assert.match(textOf(section), /设计助手.*design-v2.*已启用.*默认.*文本.*图片.*PDF.*工具调用.*旧版助手.*已停用/);
    assert.doesNotMatch(textOf(section), /private-field|加载失败/);
    assert.equal(nodes(section, n => ['button', 'input', 'select'].includes(n.type)).length, 0);
    assert.equal(overviewReads, readsBeforeRetry);
    assert.deepEqual(calls, []);
    api.getAgentModels = async () => [];
    click(page, '刷新'); await refresh();
    assert.match(textOf(page.tree), /暂无助手模型/);
    assert.doesNotMatch(textOf(page.tree), /design-v2/);
  } finally { page.unmount(); user.scope = 'platform_admin'; search = ''; }
});

test('切换管理员时中止旧目录请求，迟到结果不能替换新账号的模型', async () => {
  let finish, oldSignal;
  resetApi({
    getAIAPIConfigList: async () => [],
    getAIOpsSettings: async () => null,
    getAgentModels: signal => new Promise(resolve => { finish = resolve; oldSignal = signal; }),
  });
  search = 'tab=provider';
  const page = mount(Pricing, {});
  try {
    page.effects(); await flush(); page.render();
    assert.match(textOf(page.tree), /正在加载助手模型/);
    api.getAgentModels = async () => [];
    user.id++;
    page.render(); page.effects(); await flush(); page.render();
    assert.equal(oldSignal.aborted, true);
    finish([{ id: 3, display_name: '旧账号模型' }]);
    await flush(); page.render();
    assert.doesNotMatch(textOf(page.tree), /旧账号模型/);
    assert.match(textOf(page.tree), /暂无助手模型/);
  } finally { page.unmount(); user.id = 17; search = ''; }
});
