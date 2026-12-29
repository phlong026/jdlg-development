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
const sourcePath = process.argv[2] || path.join(appRoot, 'src/pages/userWorkbench.tsx');
const source = fs.readFileSync(sourcePath, 'utf8');
const sourceJs = ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.React, target: ts.ScriptTarget.ES2020, esModuleInterop: true } }).outputText;
const checks = [];
let storedRecentUsers = null;
const flush = () => new Promise(resolve => setImmediate(resolve));
let activeRuntime = null;
let api = {};
let calls = [];
let alerts = [];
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
    if (name === '../component/MobileFold') return { __esModule: true, default: ({ children }) => children };
    if (name === 'react') return fakeReact;
    if (name === 'react-router-dom') return { useNavigate: () => () => {}, useSearchParams: () => [new URLSearchParams(), () => {}] };
    if (name.includes('useIsMobile')) return {useIsMobile:()=>false};
  if (name.endsWith('.scss')) return {};
    if (name === '../utils/pageLoadError') return { reportPageLoadError: () => {}, reportPageLoadRecovered: () => {} };
    if (name === 'react-icons/fi') return new Proxy({}, { get: (_, icon) => icon });
    if (name === '../component/managementSearchPanel') return { __esModule: true, default: 'ManagementSearchPanel' };
    if (name === '../api/users' || name === '../api/certification') return new Proxy({}, { get: (_, method) => (...args) => api[method](...args) });
    if (name === '../component/WorkbenchAuthorization') return { UserWorkbenchAuthorizationCard: 'UserWorkbenchAuthorizationCard' };
    if (requireDisplayUtil(name)) return requireDisplayUtil(name);
    throw new Error(`Unexpected import: ${name}`);
  },
  console: { ...console, error() {} }, URLSearchParams,
  localStorage: { getItem: () => storedRecentUsers, setItem: () => {} },
  alert: message => alerts.push(message), window: { confirm: () => true, location: { search: '?userId=1', pathname: '/admin/user-workbench' } },
});
vm.runInContext(sourceJs, context, { filename: sourcePath });
const { default: UserWorkbench } = moduleRef.exports;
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
const user = id => ({ id: Number(id), username: `User ${id}`, nickname: `User ${id}`, stones: 37, created_at: '2026-10-01T00:00:00Z' });
const summary = () => ({ membership: null, stone_summary: { current_stones: 37, recent_gain: 5, recent_consume: 2, checkin_total: 3 }, stone_records: [], recent_orders: [], recent_tasks: [], device_risk: { risk_level: 'low', risk_tags: [], has_password: false, same_device_account_count: 1, same_device_other_users: [] } });
const cert = id => ({ id: Number(id) * 10, user_id: Number(id), type: 'designer', status: 'approved', created_at: '2026-10-01T00:00:00Z' });
let primaryRequests;
function setup(overrides = {}) {
  primaryRequests = []; calls = []; alerts = [];
  api = {
    getUserDetail: id => new Promise((resolve, reject) => primaryRequests.push({ id, resolve, reject })),
    getUserEnterpriseWechatVerification: async id => ({ user_id: Number(id), enterprise_wechat_verified: true, enterprise_wechat_contact: `phone-${id}` }),
    getCertificationList: async () => ({ list: [cert(1), cert(2)], total: 2 }),
    getUserWorkbenchSummary: async () => summary(),
    getCertificationDetail: async id => ({ application: cert(Number(id) / 10) }),
    adjustUserStones: async (id, payload) => { calls.push({ action: 'adjust', id, payload }); },
    setUserStones: async (id, payload) => { calls.push({ action: 'set', id, payload }); },
    ...overrides,
  };
}
function boot() { const page = mount(UserWorkbench, {}); page.effects(); return page; }
async function settle(page) { await flush(); await flush(); page.render(); }
function select(page, id) {
  const field = nodes(page.tree, node => node.props?.className === 'workbench-search-input')[0];
  field.props.onChange({ target: { value: String(id) } }); page.render();
  button(page, '搜索').props.onClick(); page.render();
}
function heading(page, name) { return nodes(page.tree, node => node.type === 'h2' && textOf(node) === name); }
function assertUser(page, id) { assert.equal(heading(page, `User ${id}`).length, 1); }
function inputWithPlaceholder(page, value, nextValue) {
  const input = nodes(page.tree, node => node.type === 'input' && node.props.placeholder === value)[0];
  assert.ok(input, value); input.props.onChange({ target: { value: nextValue } }); page.render();
}
test('User detail isolates selections and distinguishes failed modules from true empty or zero data', async () => {
  setup();
  let page = boot();
  select(page, 2);
  primaryRequests[1].resolve(user(2)); await settle(page); assertUser(page, 2);
  primaryRequests[0].resolve(user(1)); await settle(page); assertUser(page, 2);
  assert.equal(heading(page, 'User 1').length, 0);
  check('slow A / fast B: late primary A cannot replace the selected B account');

  setup(); page = boot(); primaryRequests[0].resolve(user(1)); await settle(page); assertUser(page, 1);
  const oldAdjust = button(page, '调整灵石');
  select(page, 2);
  assert.equal(heading(page, 'User 1').length, 0);
  oldAdjust.props.onClick(); page.render();
  assert.equal(nodes(page.tree, node => node.props?.className === 'stones-form').length, 0);
  primaryRequests[1].reject(new Error('B failure')); await settle(page);
  assert.match(textOf(page.tree), /用户 2 的资料未加载，请重试/);
  assert.equal(nodes(page.tree, node => node.type === 'button' && textOf(node) === '调整灵石').length, 0);
  click(page, '重新加载用户'); primaryRequests[2].resolve(user(2)); await settle(page); assertUser(page, 2);
  check('A success / B failure clears A immediately, blocks stale A actions and retries the intended B');

  setup({ getUserWorkbenchSummary: async () => { throw new Error('summary unavailable'); } });
  page = boot(); primaryRequests[0].resolve(user(1)); await settle(page); assertUser(page, 1);
  assert.match(textOf(page.tree), /会员、订单、任务、灵石流水与风险信息未加载/);
  assert.match(textOf(page.tree), /灵石 37/);
  assert.match(textOf(page.tree), /已通过/);
  assert.doesNotMatch(textOf(page.tree), /当前用户暂无订单记录|近30天获得 0 灵石|当前用户还没有会员记录|当前没有明显风险标签/);
  click(page, '灵石流水');
  assert.equal(nodes(page.tree, node => node.props?.className === 'stone-overview-grid').length, 0);
  assert.match(textOf(page.tree), /无法查看金额、灵石流水、会员权益或风险状态/);
  api.getUserWorkbenchSummary = async () => summary();
  click(page, '重新加载详情资料'); await settle(page);
  assert.equal(nodes(page.tree, node => node.props?.className === 'stone-overview-grid').length, 1);
  assert.match(textOf(page.tree), /近30天获得5/);
  check('summary failure never becomes zero finance or empty membership; successful profile/certification survive and summary retry recovers');

  setup({ getCertificationList: async () => { throw new Error('certification unavailable'); } });
  page = boot(); primaryRequests[0].resolve(user(1)); await settle(page);
  assert.match(textOf(page.tree), /认证资料未加载/);
  assert.doesNotMatch(textOf(page.tree), /暂无认证/);
  assert.match(textOf(page.tree), /当前用户暂无订单记录/);
  api.getCertificationList = async () => ({ list: [], total: 0 });
  click(page, '重新加载认证资料'); await settle(page);
  assert.match(textOf(page.tree), /暂无认证/);
  check('certification failure is unknown until a successful empty retry establishes no certification');

  setup({ getUserEnterpriseWechatVerification: async () => { throw new Error('permission unavailable'); } });
  page = boot(); primaryRequests[0].resolve(user(1)); await settle(page);
  assert.match(textOf(page.tree), /下载权限未加载/);
  assert.doesNotMatch(textOf(page.tree), /当前用户还未完成手机号授权验证|用户状态整体正常/);
  click(page, '修正下载权限'); await settle(page);
  assert.match(textOf(page.tree), /授权资料未加载，请重试后再修改/);
  assert.equal(button(page, '保存权限状态').props.disabled, true);
  check('permission failure is not treated as unverified and cannot be saved from an uninitialized form');

  let resolveASummary, rejectACert;
  let certCalls = 0;
  setup({
    getUserWorkbenchSummary: id => id === '1' ? new Promise(resolve => { resolveASummary = resolve; }) : Promise.resolve(summary()),
    getCertificationList: () => ++certCalls === 1 ? new Promise((_, reject) => { rejectACert = reject; }) : Promise.resolve({ list: [cert(2)], total: 1 }),
  });
  page = boot(); primaryRequests[0].resolve(user(1)); await settle(page);
  select(page, 2); primaryRequests[1].resolve(user(2)); await settle(page); assertUser(page, 2);
  resolveASummary({ ...summary(), membership: { plan_title: 'A private membership', status: 'active', is_lifetime: true } });
  rejectACert(new Error('late A certification failure')); await settle(page);
  assertUser(page, 2); assert.doesNotMatch(textOf(page.tree), /A private membership|认证资料未加载/);
  assert.match(textOf(page.tree), /已通过/);
  check('late A module success and failure cannot alter B data or B module error states');

  setup({ getUserWorkbenchSummary: async () => null });
  page = boot(); primaryRequests[0].resolve(user(1)); await settle(page);
  assert.match(textOf(page.tree), /灵石流水与风险信息未加载/);
  assert.doesNotMatch(textOf(page.tree), /当前用户暂无订单记录/);
  check('a missing summary payload is explicitly unavailable rather than a successful empty result');

  let finishAdjustment;
  setup({ adjustUserStones: (id, payload) => {
    calls.push({ action: 'adjust', id, payload });
    return new Promise(resolve => { finishAdjustment = resolve; });
  } });
  page = boot(); primaryRequests[0].resolve(user(1)); await settle(page);
  click(page, '调整灵石'); click(page, '+100');
  const adjustmentHandler = button(page, '确认修改').props.onClick;
  const firstAdjustment = adjustmentHandler(); const duplicateAdjustment = adjustmentHandler();
  assert.equal(calls.length, 1);
  select(page, 2); primaryRequests[1].resolve(user(2)); await settle(page); assertUser(page, 2);
  finishAdjustment(); await Promise.all([firstAdjustment, duplicateAdjustment]); await settle(page);
  assertUser(page, 2); assert.equal(primaryRequests.length, 2);
  assert.equal(calls[0].id, '1'); assert.equal(calls[0].payload.amount, 100);
  check('duplicate same-frame stone handler is locked; completing A write after selecting B never reloads A');

});

test('用户详情：最近访问、同设备账号、头部标签不外露 wx_ 登录名，任务场景与用户类型显示中文', async () => {
  storedRecentUsers = JSON.stringify([{ id: '5', username: 'wx_o_old' }, { id: '6', username: '张工' }]);
  try {
    setup({ getUserWorkbenchSummary: async () => ({ ...summary(),
      recent_tasks: [{ id: 1, task_type: 'image', task_no: '9d0fed07a1b2c3d4e5f60718293a4b5c', scene: 'ai_draw_single', status: 'failed', stones_used: 10, created_at: '2026-10-01T00:00:00Z' }],
      device_risk: { ...summary().device_risk, same_device_account_count: 2, same_device_other_users: [{ user_id: 9, username: 'wx_o_peer', display_name: 'wx_o_peer' }] } }) });
    const page = boot();
    await settle(page);
    // 旧版本地记录只有 username，同样按显示名口径兜底
    const recent = nodes(page.tree, node => node.props?.className === 'recent-user-chip').map(textOf);
    assert.deepEqual(recent, ['微信用户 #5', '张工 · 6']);
    primaryRequests[0].resolve({ ...user(1), username: 'wx_o_self', nickname: '', user_type: 'miniprogram' });
    await settle(page);
    assert.equal(heading(page, '微信用户 #1').length, 1);
    assert.match(nodes(page.tree, node => node.props?.className === 'recent-user-chip').map(textOf).join('|'), /微信用户 #1/);
    const main = textOf(nodes(page.tree, node => node.props?.className === 'section-card user-main-card')[0]);
    assert.match(main, /小程序用户/);
    assert.doesNotMatch(main, /wx_o_self|miniprogram/);
    const all = textOf(page.tree);
    assert.match(all, /AI 绘画-单图/);
    nodes(page.tree, node => node.type === 'button' && textOf(node) === '最近任务')[0].props.onClick(); page.render();
    assert.match(textOf(page.tree), /任务 …3a4b5c/);
    assert.doesNotMatch(textOf(page.tree), /9d0fed07a1b2/);
    assert.doesNotMatch(all, /ai_draw_single|wx_o_peer|wx_o_old|9d0fed07a1b2/);
  } finally {
    storedRecentUsers = null;
  }
});

test('认证分页按用户加载，第 101 条有效资格不被近期退款的原审批结果覆盖', async () => {
  const queries = [];
  const refunded = { ...cert(1), id: 901, type: 'enterprise', aliyun_passed: true, refund_review: true, admin_remark: '原审记录' };
  const approved = { ...cert(1), id: 12, aliyun_passed: true, refund_review: false };
  const old = Array.from({ length: 99 }, (_, i) => ({ ...cert(1), id: 800-i, status: 'rejected' }));
  const detailIds = [];
  setup({
    getCertificationList: async params => {
      queries.push(params);
      return { list: params.offset === 0 ? [refunded, ...old] : [approved], total: 101 };
    },
    getCertificationDetail: async id => {
      detailIds.push(String(id));
      return { application: String(id) === '901' ? refunded : approved };
    },
  });
  const page = boot();
  primaryRequests[0].resolve(user(1)); await settle(page);
  assert.deepEqual(queries.map(q => [String(q.user_id), q.limit, q.offset]), [['1',100,0], ['1',100,100]]);
  assert.match(textOf(page.tree), /已通过/);
  assert.match(textOf(page.tree), /退款待复核/);
  click(page, '查看认证'); await settle(page);
  assert.deepEqual(detailIds, ['12']);
  click(page, '关闭');
  click(page, '查看退款资料'); await settle(page);
  assert.deepEqual(detailIds, ['12', '901']);
  assert.match(textOf(page.tree), /资格已冻结/);
  assert.match(textOf(page.tree), /原审记录/);
  assert.doesNotMatch(textOf(page.tree), /通过认证|拒绝认证/);
});

test('用户详情不会把冻结中的待审核工单当作可审核资格', async () => {
  const held = { ...cert(1), status: 'pending_review', aliyun_passed: true, refund_review: true };
  setup({
    getCertificationList: async () => ({ list: [held], total: 1 }),
    getCertificationDetail: async () => ({ application: held }),
  });
  const page = boot();
  primaryRequests[0].resolve(user(1)); await settle(page);
  assert.match(textOf(page.tree), /退款待复核/);
  assert.doesNotMatch(textOf(page.tree), /去审核|暂无认证/);
  click(page, '查看认证'); await settle(page);
  assert.match(textOf(page.tree), /待审核/);
  assert.match(textOf(page.tree), /资格已冻结/);
  assert.doesNotMatch(textOf(page.tree), /通过认证|拒绝认证/);
});

test('用户详情按最新核验结果限制通过，拒绝必须填写原因，旧按钮不能在退款后再次审核', async () => {
  const app = { ...cert(1), status: 'pending_review', aliyun_passed: false, refund_review: false };
  setup({
    getCertificationList: async () => ({ list: [app], total: 1 }),
    getCertificationDetail: async () => ({ application: { ...app } }),
    reviewCertification: async (...args) => {
      calls.push(args);
      app.refund_review = true;
      throw Object.assign(new Error('认证订单已退款'), { status: 400 });
    },
  });
  const page = boot();
  primaryRequests[0].resolve(user(1)); await settle(page);
  click(page, '查看认证'); await settle(page);
  const approve = button(page, '通过认证');
  assert.equal(approve.props.disabled, true);
  approve.props.onClick(); page.render();
  assert.equal(nodes(page.tree, node=>node.type === 'textarea').length,0);
  click(page, '拒绝认证');
  const remark = nodes(page.tree, node => node.type === 'textarea')[0];
  remark.props.onChange({ target: { value: '   ' } }); page.render();
  const reject = button(page, '拒绝');
  assert.equal(reject.props.disabled, true);
  await reject.props.onClick();
  assert.equal(calls.length,0);
  remark.props.onChange({ target: { value: ' 核验未通过 ' } }); page.render();
  const action = button(page, '拒绝').props.onClick;
  await action(); await settle(page);
  assert.match(textOf(page.tree), /资格已冻结/);
  assert.doesNotMatch(textOf(page.tree), /通过认证|拒绝认证/);
  await action();
  assert.deepEqual(calls, [['10','reject','核验未通过']]);
});

test('用户资质分页中断时明确标记未知，不能用残缺页断定无资格', async () => {
  setup({ getCertificationList: async () => ({ list: [], total: 1 }) });
  const page = boot();
  primaryRequests[0].resolve(user(1)); await settle(page);
  assert.match(textOf(page.tree), /认证资料未加载/);
  assert.doesNotMatch(textOf(page.tree), /暂无认证/);
});

test('认证资料接口向服务器传递精确用户和页码，普通队列不限定用户', async () => {
  const file = path.join(appRoot,'src/api/certification.ts');
  const code = ts.transpileModule(fs.readFileSync(file,'utf8'),{
    compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2020},
  }).outputText;
  const api = {}, queries = [];
  vm.runInNewContext(code, {
    exports:api,
    require(name) {
      if(name==='../config/api')return {API_ENDPOINTS:{CERTIFICATION:{LIST:'/certification-applications'}}};
      if(name==='../utils/request')return {get:async(url,q)=>{queries.push([url,{...q}]);return {data:[],total:0}}};
      throw new Error(name);
    },
  });
  await api.getCertificationList({user_id:'37',offset:100,limit:100});
  await api.getCertificationList({status:'refund_review'});
  assert.deepEqual(queries, [
    ['/certification-applications',{user_id:'37',offset:'100',limit:'100'}],
    ['/certification-applications',{status:'refund_review'}],
  ]);
});

test('退款已结案的原审批在用户详情只读，不计待办，不覆盖其他有效资格',async()=>{
  const closed={...cert(1),id:51,aliyun_passed:true,refund_review:true,refund_resolved:true,refund_resolution_note:'凭据已核对'};
  const approved={...cert(1),id:10,aliyun_passed:true,refund_review:false,refund_resolved:false};
  for(const list of [[closed],[closed,approved]]){
    const requested=[];
    setup({getCertificationList:async()=>({list,total:list.length}),getCertificationDetail:async id=>{
      requested.push(id);return {application:list.find(item=>String(item.id)===id)};
    }});
    const page=boot();
    primaryRequests[0].resolve(user(1));await settle(page);
    assert.doesNotMatch(textOf(page.tree),/退款待复核|查看退款资料|去审核/);
    if(list.length===1)assert.match(textOf(page.tree),/退款已结案/);
    else assert.match(textOf(page.tree),/已通过/);
    click(page,'查看认证');await settle(page);
    assert.deepEqual(requested,[list.length===1?'51':'10']);
    if(list.length===1){
      assert.match(textOf(page.tree),/资格仍冻结/);
      assert.match(textOf(page.tree),/凭据已核对/);
    }
    assert.doesNotMatch(textOf(page.tree),/确认结案|通过认证|拒绝认证/);
  }
});

test('退款结案只提交目标申请和去除首尾空白的处理意见',async()=>{
  const file=path.join(appRoot,'src/api/certification.ts');
  const code=ts.transpileModule(fs.readFileSync(file,'utf8'),{
    compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2020},
  }).outputText;
  const api={},writes=[];
  vm.runInNewContext(code,{
    exports:api,
    require(name){
      if(name==='../config/api')return {API_ENDPOINTS:{CERTIFICATION:{DETAIL:id=>'/certification-applications/'+id}}};
      if(name==='../utils/request')return {post:async(url,body)=>{writes.push([url,{...body}]);return {code:0}}};
      throw new Error(name);
    },
  });
  await assert.rejects(api.resolveCertificationRefund('37','  '));
  await api.resolveCertificationRefund('37',' 人工复核完成 ');
  assert.deepEqual(writes,[['/certification-applications/37/resolve-refund',{resolution_note:'人工复核完成'}]]);
});
