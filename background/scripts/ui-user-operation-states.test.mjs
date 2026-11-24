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
const sourcePath = process.argv[2] || path.join(appRoot, 'src/pages/users.tsx');
const source = fs.readFileSync(sourcePath, 'utf8');
const sourceJs = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020, esModuleInterop: true } }).outputText;
const checks = [];
const flush = () => new Promise(resolve => setImmediate(resolve));
let activeRuntime = null;
let api = {};
let calls = [];
let alerts = [];
let pageErrors = [];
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
  useCallback(callback) { return callback; },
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
    if (name === '../component/MobileFold') return { __esModule: true, default: ({ children }) => children };
    if (name === 'react') return fakeReact;
    if (name === 'react-router-dom') return { useNavigate: () => () => {}, useSearchParams: () => [new URLSearchParams(), () => {}] };
    if (name.includes('useIsMobile')) return {useIsMobile:()=>false};
  if (name.endsWith('.scss')) return {};
    if (name === '../utils/pageLoadError') return { reportPageLoadError: (...args) => pageErrors.push(args), reportPageLoadRecovered: () => {} };
    if (name === 'react-icons/fi') return new Proxy({}, { get: (_, icon) => icon });
    if (name === '../component/managementSearchPanel') return { __esModule: true, default: 'ManagementSearchPanel' };
    if (name === '../api/users') return new Proxy({}, { get: (_, method) => (...args) => api[method](...args) });
    if (name === '../api/workbenchOrganizations') return { getWorkbenchOrganizations: async () => ({ list: [], total: 0, page: 1, page_size: 100 }) };
    if (name === '../component/WorkbenchAuthorization') return { WorkbenchAuthorizationStatus: 'WorkbenchAuthorizationStatus' };
    if (requireDisplayUtil(name)) return requireDisplayUtil(name);
    throw new Error(`Unexpected import: ${name}`);
  },
  console: { ...console, error() {} }, URLSearchParams,
  alert: message => alerts.push(message), window: { confirm: () => true, location: { search: '' } },
});
vm.runInContext(sourceJs, context, { filename: sourcePath });
const { default: Users } = moduleRef.exports;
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
function click(runtime, label) { const node = button(runtime, label); assert.notEqual(node.props.disabled, true, label + ' must be enabled'); const result = node.props.onClick(); runtime.render(); return result; }
function check(name) { checks.push(name); console.log(`PASS ${name}`); }
const userRows = [1, 2, 3].map(id => ({ id, username: `User ${id}`, nickname: `User ${id}`, stones: 10, status: id === 3 ? 'banned' : 'active', created_at: '2026-10-01T00:00:00Z' }));
function setup(overrides = {}) {
  calls = []; pageErrors = [];
  api = {
    getUserList: async () => ({ list: userRows, total: 3 }),
    getUserStats: async () => null,
    banUser: async (id, reason) => { calls.push({ action: 'ban', id, reason }); },
    unbanUser: async (id, reason) => { calls.push({ action: 'unban', id, reason }); },
    getUserMergePrecheck: async (from, to) => { calls.push({ action: 'precheck', from, to }); throw new Error('fixture merge failure'); },
    ...overrides,
  };
}
async function boot() {
  const page = mount(Users, {});
  page.effects(); await flush(); page.render();
  return page;
}
function openBan(page, id) {
  const row = nodes(page.tree, node => node.type === 'tr' && node.key === String(id))[0];
  const button = nodes(row, node => node.type === 'button' && textOf(node) === (id === 3 ? '解封' : '封禁'))[0];
  assert.ok(button); button.props.onClick(); page.render();
}
function reason(page, value) {
  const area = nodes(page.tree, node => node.type === 'textarea')[0];
  area.props.onChange({ target: { value } }); page.render();
}
function input(page, placeholder, value) {
  const field = nodes(page.tree, node => node.type === 'input' && node.props.placeholder === placeholder)[0];
  if (value === undefined) return field;
  field.props.onChange({ target: { value } }); page.render();
}
function modal(page, name) { return nodes(page.tree, node => node.props?.className === `modal-content ${name}-modal`)[0]; }
function mergeResult(from, to) {
  const account = id => ({ user_id: Number(id), username: `User ${id}`, stones: 10, orders: 0, stone_records: 0, ai_tasks: 0, ai_video_tasks: 0, templates: 0, memberships: 0, certifications: 0, status: 'active' });
  return { from: account(from), to: account(to), conflicts: [], execution_note: 'Fixture: manual controlled execution only.' };
}
test('User operation failures stay local, preserve retry inputs and cannot leak into a later dialog', async () => {
  setup({ banUser: async (id, reason) => { calls.push({ action: 'ban', id, reason }); throw new Error('fixture ban failure'); } });
  let page = await boot(); openBan(page, 1);
  assert.equal(button(page, '确认封禁').props.disabled, true);
  await button(page, '确认封禁').props.onClick();
  assert.equal(calls.length, 0);
  reason(page, '  必填原因  '); await click(page, '确认封禁'); page.render();
  assert.match(textOf(modal(page, 'ban')), /封禁失败：fixture ban failure/);
  assert.match(textOf(modal(page, 'ban')), /User 1（ID 1）/);
  assert.equal(nodes(modal(page, 'ban'), node => node.type === 'textarea')[0].props.value, '  必填原因  ');
  assert.equal(button(page, '确认封禁').props.disabled, false);
  assert.deepEqual(calls, [{ action: 'ban', id: '1', reason: '必填原因' }]);
  assert.equal(pageErrors.length, 0);
  api.banUser = async (id, reason) => { calls.push({ action: 'ban', id, reason }); };
  const retry = click(page, '确认封禁');
  assert.doesNotMatch(textOf(modal(page, 'ban')), /封禁失败/);
  await retry; page.render(); assert.equal(modal(page, 'ban'), undefined);
  check('ban failure is visible inside the modal, keeps target/reason and retries without a page-load error');

  let rejectBan;
  setup({ banUser: (id, reason) => {
    calls.push({ action: 'ban', id, reason });
    return new Promise((_, reject) => { rejectBan = reject; });
  } });
  page = await boot(); openBan(page, 1); reason(page, 'A reason');
  const pendingBan = click(page, '确认封禁');
  assert.equal(button(page, '取消').props.disabled, true);
  button(page, '取消').props.onClick();
  nodes(page.tree, node => node.props?.className === 'modal-overlay')[0].props.onClick();
  const closeButton = nodes(modal(page, 'ban'), node => node.props?.className === 'modal-close')[0];
  assert.equal(closeButton.props.disabled, true);
  closeButton.props.onClick();
  openBan(page, 1); openBan(page, 2); page.render();
  assert.match(textOf(modal(page, 'ban')), /User 1（ID 1）/);
  await button(page, '提交中...').props.onClick();
  assert.equal(calls.length, 1);
  rejectBan(new Error('late A failure')); await pendingBan; page.render();
  assert.match(textOf(modal(page, 'ban')), /User 1（ID 1）/);
  assert.match(textOf(modal(page, 'ban')), /封禁失败：late A failure/);
  assert.equal(nodes(modal(page, 'ban'), node => node.type === 'textarea')[0].props.value, 'A reason');
  click(page, '取消'); openBan(page, 2);
  assert.doesNotMatch(textOf(modal(page, 'ban')), /late A failure/);
  assert.equal(nodes(modal(page, 'ban'), node => node.type === 'textarea')[0].props.value, '');
  assert.equal(pageErrors.length, 0);
  check('pending ban stays locked through cancel, backdrop, close and reopen; failure retains its target and reason');

  let resolveUnban;
  setup({ unbanUser: (id, reason) => {
    calls.push({ action: 'unban', id, reason });
    return new Promise(resolve => { resolveUnban = resolve; });
  } });
  page = await boot(); openBan(page, 3);
  const staleCancel = button(page, '取消').props.onClick;
  const unbanHandler = button(page, '确认解封').props.onClick;
  const pendingUnban = unbanHandler();
  staleCancel(); openBan(page, 3); openBan(page, 1);
  await unbanHandler(); page.render();
  assert.equal(calls.length, 1);
  assert.match(textOf(modal(page, 'ban')), /User 3（ID 3）/);
  assert.equal(button(page, '取消').props.disabled, true);
  resolveUnban(); await pendingUnban; page.render();
  assert.equal(modal(page, 'ban'), undefined);
  openBan(page, 1);
  assert.match(textOf(modal(page, 'ban')), /User 1（ID 1）/);
  check('same-frame stale close and reopening cannot unlock pending unban; success releases the lock');

  setup(); page = await boot(); openBan(page, 3);
  assert.equal(button(page, '确认解封').props.disabled, false);
  await click(page, '确认解封'); page.render();
  assert.deepEqual(calls, [{ action: 'unban', id: '3', reason: '' }]);
  check('unban remains allowed with an optional explanation and uses the original API payload');

  setup(); page = await boot(); click(page, '账号合并预检');
  input(page, '例如 25', ' 1 '); input(page, '例如 13', ' 2 ');
  await click(page, '开始预检'); page.render();
  assert.match(textOf(modal(page, 'merge')), /合并预检失败：fixture merge failure/);
  assert.equal(input(page, '例如 25').props.value, ' 1 ');
  assert.equal(input(page, '例如 13').props.value, ' 2 ');
  assert.equal(button(page, '开始预检').props.disabled, false);
  assert.equal(pageErrors.length, 0);
  assert.deepEqual(calls, [{ action: 'precheck', from: '1', to: '2' }]);
  api.getUserMergePrecheck = async (from, to) => mergeResult(from, to);
  const retryMerge = click(page, '开始预检');
  assert.doesNotMatch(textOf(modal(page, 'merge')), /合并预检失败/);
  await retryMerge; page.render();
  assert.match(textOf(modal(page, 'merge')), /源账号 #1（User 1）/);
  input(page, '例如 25', '3');
  assert.equal(nodes(page.tree, node => node.props?.className === 'merge-result').length, 0);
  check('merge precheck errors preserve both IDs, retry locally and remove old comparison when IDs change');

  let resolveMerge;
  setup({ getUserMergePrecheck: () => new Promise(resolve => { resolveMerge = resolve; }) });
  page = await boot(); click(page, '账号合并预检');
  input(page, '例如 25', '1'); input(page, '例如 13', '2');
  const pendingMerge = click(page, '开始预检'); click(page, '关闭');
  click(page, '账号合并预检'); input(page, '例如 25', '3'); input(page, '例如 13', '2');
  resolveMerge(mergeResult('1', '2')); await pendingMerge; page.render();
  assert.equal(nodes(page.tree, node => node.props?.className === 'merge-result').length, 0);
  assert.equal(input(page, '例如 25').props.value, '3');
  assert.equal(button(page, '开始预检').props.disabled, false);
  assert.equal(pageErrors.length, 0);
  check('a cancelled precheck cannot populate a reopened dialog with another pair of accounts');

  setup(); page = await boot(); openBan(page, 1); reason(page, 'once');
  const banHandler = button(page, '确认封禁').props.onClick;
  const firstBan = banHandler(); const duplicateBan = banHandler();
  assert.equal(calls.length, 1); await Promise.all([firstBan, duplicateBan]);
  setup(); page = await boot(); click(page, '账号合并预检');
  input(page, '例如 25', '1'); input(page, '例如 13', '2');
  const mergeHandler = button(page, '开始预检').props.onClick;
  const firstMerge = mergeHandler(); const duplicateMerge = mergeHandler();
  assert.equal(calls.length, 1); await Promise.all([firstMerge, duplicateMerge]);
  check('same-frame duplicate ban and merge-precheck handlers each issue exactly one request');

});

test('用户列表显示名：昵称 → 脱敏手机号 → 微信用户 #ID，列表不展示 wx_ 登录名', async () => {
  setup({ getUserList: async () => ({ list: [
    { id: 291, username: 'wx_o_gjx6abc', nickname: '', phone: '', stones: 0, status: 'active', created_at: '2026-10-01T00:00:00Z' },
    { id: 292, username: 'wx_o_kkk', nickname: '', phone: '138****1234', stones: 0, status: 'active', created_at: '2026-10-01T00:00:00Z' },
    { id: 293, username: 'wx_o_zzz', nickname: '灿坤', phone: '', stones: 0, status: 'active', created_at: '2026-10-01T00:00:00Z' },
    { id: 294, username: 'zhangsan', nickname: '', phone: '', stones: 0, status: 'active', created_at: '2026-10-01T00:00:00Z' },
  ], total: 4 }) });
  const page = await boot();
  const row = id => textOf(nodes(page.tree, node => node.type === 'tr' && node.key === String(id))[0]);
  assert.match(row(291), /微信用户 #291/);
  assert.match(row(292), /138\*\*\*\*1234/);
  assert.match(row(293), /灿坤/);
  assert.match(row(294), /zhangsan/, '人工设置的登录名仍可显示');
  for (const id of [291, 292, 293]) assert.doesNotMatch(row(id), /wx_/);
  assert.doesNotMatch(row(291), /用户291/);
});
