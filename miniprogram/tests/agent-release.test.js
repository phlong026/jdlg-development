'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');

const root = path.resolve(__dirname, '../miniprogram');
const home = 'pages/index/index', detail = 'pages/agentdetail/agentdetail';
const review = 'pages/agentdetail/plan-review', bundle = 'pages/agentdetail/deliverables', pageBook = 'pages/agentdetail/page-book';
const app = JSON.parse(fs.readFileSync(path.join(root, 'app.json'), 'utf8'));
const routes = app.pages.concat((app.subPackages || app.subpackages || [])
  .flatMap(group => group.pages.map(page => path.posix.join(group.root, page))));

function pageAt(route) {
  let page;
  const mocks = {
    '../../utils/asset': { resolveAssetPath: name => name },
    '../../utils/costRegions': { cityOptionsMap: { 福建: [] } },
    '../../utils/agent-home': { initialAgentHomeData: () => ({}) },
  };
  const wx = { getStorageSync: key => key === 'userInfo' ? { id: 1 } : 'fixture' };
  vm.runInNewContext(fs.readFileSync(path.join(root, route + '.js'), 'utf8'), {
    exports: {}, wx, Page: p => { page = p; },
    require(name) {
      if (name === '../../utils/agent-references' || name === '../../utils/agent-material-version-panel') {
        return require(path.join(root, 'utils', path.basename(name)));
      }
      return mocks[name] || {};
    },
  }, { filename: route + '.js', timeout: 3000 });
  page.setData = patch => Object.assign(page.data, patch);
  return page;
}

const actions = {
  [home]: ['onAssistantSubmit', 'onAssistantHistoryTap', 'onAssistantLeaveProject', 'onAssistantAttach'],
  [detail]: ['openDesignList', 'openSpatialReview', 'confirmSpatialReview', 'openVersions', 'openDocument'],
  [review]: ['selectFloor', 'savePlan'],
  [bundle]: ['selectFloor', 'preparePackage', 'sharePackage'],
  [pageBook]: ['selectPage', 'startBook', 'pauseBook', 'resumeBook', 'retryPage', 'toggleLock', 'finishBook', 'openPDF'],
};
for (const [route, handlers] of Object.entries(actions)) {
  test('助手入口、注册及事件实现 ' + route, () => {
    assert.equal(routes.filter(value => value === route).length, 1, route + ' 需在 app.json 中注册一次');
    for (const ext of ['.wxml', '.js', '.json']) assert.ok(fs.statSync(path.join(root, route + ext)).size, route + ext);
    const page = pageAt(route);
    const missing = handlers.filter(name => typeof page[name] !== 'function');
    assert.equal(missing.length, 0, route + ' 缺少 ' + missing.join('、'));
  });
}

// Native rendering is optional on CI. A configured but broken compiler must fail.
const compiler = process.env.WXML_COMPILER || (process.env.PATH || '').split(path.delimiter)
  .map(dir => path.join(dir, process.platform === 'win32' ? 'wcc.exe' : 'wcc')).concat('/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc').find(file => fs.existsSync(file));
const optional = { skip: compiler ? false : '未找到 WCC，本次未验证原生可见绑定。可设置 WXML_COMPILER 或将 wcc 放入 PATH' };
function screen(route, page) {
  const file = './' + route + '.wxml';
  const ctx = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), ctx);
  const render = ctx.$gwx(file);
  function controls(node) {
    if (!node?.tag || node.attr?.hidden) return [];
    const { disabled, ariaDisabled, bindtap, url } = node.attr || {};
    const target = node.tag === 'wx-navigator' && url;
    const active = !disabled && !ariaDisabled && (bindtap || target);
    return (active ? [{ bindtap, target }] : []).concat((node.children || []).flatMap(controls));
  }
  return patch => controls(render({ ...page.data, __profileAccessMounted: true, ...patch }));
}

test('首页可见操作实际调用助手控制器，联网入口与常规附件入口分别存在', optional, () => {
  const page = pageAt(home), render = screen(home, page), hits = [];
  const expected = ['submit', 'history', 'leaveProject', 'chooseAttachments'];
  page._agentHome = Object.fromEntries(expected.map(name => [name, () => hits.push(name)]));
  const state = { assistantVoiceStage: 'idle', assistantProjectName: '住宅', assistantWebQuery: '建筑材料' };
  page.setData(state);
  const visible = render();
  for (const name of actions[home]) {
    const button = visible.find(item => item.bindtap === name);
    assert.ok(button, '首页缺少可用按钮 ' + name);
    page[button.bindtap]();
  }
  assert.deepEqual(hits, expected);
  const count = nodes => nodes.filter(item => item.bindtap === 'onAssistantAttach').length;
  assert.equal(count(visible), count(render({ ...state, assistantWebQuery: '' })) + 1);
});

test('详情按任务进入图纸核对、成果包，空间复核与版本按钮可打开实际面板', optional, () => {
  const page = pageAt(detail), render = screen(detail, page), taskNo = 'run_' + '1'.repeat(32);
  page._visible = true;
  page._identity = { token: 'fixture', userID: 1 };
  page.setData({ taskNo, hasSnapshot: true, loading: false, designView: { total: 2, completed: 1, canReviewPlan: true } });
  const base = 'https://example.invalid/' + detail;
  const navigates = (target, param = 'task') => render().some(item => item.target
    && new URL(item.target, base).href === new URL('/' + target + '?' + param + '=' + taskNo, base).href);
  assert.ok(navigates(review), '核对图纸未携带当前任务');
  page.toggleMore();
  assert.ok(render().some(item => item.target && new URL(item.target, base).searchParams.get('tab') === 'style'), '可直接打开风格页签');
  page.closeMore();
  assert.ok(!navigates(bundle), '未完成不可打包');
  assert.ok(!navigates(pageBook, 'task_no'), '没有大纲时不可逐页生成');
  page.setData({ designView: { total: 2, completed: 2 }, canExportDesign: true,
    spatialReview: { canStart: true, limits: [0, 1] }, documents: [{ document_no: 'doc_' + '1'.repeat(32) }] });
  assert.ok(!navigates(bundle), '默认收起成果工具');
  page.toggleMore();
  assert.ok(navigates(bundle), '成果打包未携带当前任务');
  page.setData({ pageBookStatus: 'outline' });
  assert.ok(navigates(pageBook, 'task_no'), '逐页方案册未携带当前任务');
  for (const blocked of ['pendingSubmission','pendingBlocked']) {
    const restricted = render({ [blocked]: true });
    for (const action of ['toggleMore', 'openVersions', 'openSpatialReview']) assert.ok(restricted.some(item => item.bindtap === action), blocked + ' 可查已有成果 ' + action);
    assert.ok(restricted.every(item => !['chooseFile','openMaterials','openReferences'].includes(item.bindtap)));
  }
  assert.equal(typeof page.openMaterialVersions, 'function', '保留受控的素材历史版本组件');
  assert.equal(page.data.versionEnabled, false);
  assert.ok(!render().some(item => item.bindtap === 'openMaterialVersions'), '常规版本不应展示试验阶段的素材历史');
  assert.ok(render({ versionEnabled: true }).some(item => item.bindtap === 'openMaterialVersions'));
  for (const [open, flag, action, close] of [
    ['openSpatialReview', 'spatialOpen', 'confirmSpatialReview', 'closeSpatialReview'],
    ['openVersions', 'versionsOpen', 'openDocument', 'closeVersions'],
  ]) {
    if (!page.data.moreOpen) page.toggleMore();
    const button = render().find(item => item.bindtap === open);
    assert.ok(button, '详情缺少可用按钮 ' + open);
    page[button.bindtap]();
    assert.equal(page.data[flag], true);
    assert.ok(render().some(item => item.bindtap === action), '面板缺少可用按钮 ' + action);
    page[close]();
  }
});

test('图纸清单保存和整套 ZIP 下载均有可用的原生按钮', optional, () => {
  const plan = screen(review, pageAt(review))({ loading: false, form: { floors: [{ rooms: [] }], style: {} } });
  assert.ok(plan.some(item => item.bindtap === 'savePlan'));
  const files = screen(bundle, pageAt(bundle))({ loading: false, floors: [{ page: 'D1P1' }] });
  assert.ok(files.some(item => item.bindtap === 'preparePackage'));
  assert.ok(!files.some(item => item.bindtap === 'sharePackage'));
});

const route = pageBook;
test('逐页方案册仅注册一次，发布包内页面、组件和事件均可用', () => {
  assert.equal(routes.filter(item => item === route).length, 1);
  for (const ext of ['.wxml', '.wxss', '.js', '.json']) {
    assert.ok(fs.statSync(path.join(root, route + ext)).size, route + ext);
  }
  const config = JSON.parse(fs.readFileSync(path.join(root, route + '.json'), 'utf8'));
  for (const component of ['login-guard', 'navigation-bar', 'mini-icon']) {
    assert.ok(fs.statSync(path.join(root, config.usingComponents[component] + '.js')).size, component);
  }
  let page;
  vm.runInNewContext(fs.readFileSync(path.join(root, route + '.js'), 'utf8'), {
    exports: {}, Page: value => { page = value; }, require: () => ({}),
  }, { filename: route + '.js', timeout: 3000 });
  page = require('../miniprogram/utils/profile-access').wrapProfileAccess(page);
  const handlers = ['selectPage', 'startBook', 'pauseBook', 'resumeBook', 'retryPage', 'toggleLock', 'finishBook', 'openPDF'];
  const markup = fs.readFileSync(path.join(root, route + '.wxml'), 'utf8');
  for (const action of handlers) assert.ok(markup.includes('bindtap="' + action + '"'), action);
  for (const binding of markup.matchAll(/\b(?:bind|catch):?\w+="(\w+)"/g)) {
    assert.equal(typeof page[binding[1]], 'function', binding[1]);
  }
});

test('原生逐页方案册按授权和进度启用操作，归档不能改稿', {
  skip: !process.env.WXML_COMPILER && !fs.existsSync(compiler),
}, () => {
  const file = './' + route + '.wxml';
  const ctx = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), ctx);
  const render = ctx.$gwx(file);
  function active(node) {
    if (!node?.tag || node.attr?.hidden) return [];
    const { bindtap, disabled, ariaDisabled } = node.attr || {};
    return (bindtap && !disabled && !ariaDisabled ? [bindtap] : []).concat((node.children || []).flatMap(active));
  }
  const selected = { number: 1, status: 'passed', sections: [{ index: 0 }] };
  const controls = patch => active(render({ __profileAccessMounted: true, loading: false, book: {},
    selected, pages: [selected], selectedNumber: 1, total: 1, done: 1, ...patch }));
  for (const [status, action] of Object.entries({
    outline: 'startBook', running: 'pauseBook', paused: 'resumeBook', failed: 'finishBook', ready: 'finishBook', completed: 'openPDF',
  })) {
    assert.ok(controls({ status }).includes(action), status);
    assert.ok(!controls({ status, busy: true }).includes(action), status + ' busy');
    assert.ok(!controls({ status, __profileAccessMounted: false }).includes(action), status + ' guarded');
  }
  const editable = controls({ status: 'paused' });
  const archived = controls({ status: 'completed', archived: true });
  assert.ok(archived.includes('openPDF'));
  for (const action of ['toggleLock', 'retryPage', 'openEditor']) {
    assert.ok(editable.includes(action), action);
    assert.ok(!archived.includes(action), action + ' archived');
  }
});

test('首页只保留我的任务入口，任何最近任务数据都不改变首页，待确认请求仍可处理', optional, () => {
  const page = pageAt(home);
  const file = './' + home + '.wxml';
  const ctx = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), ctx);
  const render = ctx.$gwx(file);
  const state = { ...page.data, __profileAccessMounted: true, assistantPendingState: 'none', assistantVoiceStage: 'idle' };
  const show = patch => JSON.stringify(render({ ...state, ...patch }));
  const baseline = show({});
  assert.match(baseline, /onAssistantHistoryTap.*我的任务/);
  assert.doesNotMatch(baseline, /assistant-recent|onAssistantResumeTask/);
  for (const task_state of ['working', 'waiting', 'partial', 'completed', 'failed', 'cancelled', 'unknown']) {
    const assistantRecentTask = { task_state, title: '最近任务', status_label: '私有任务', progress: '3/12 张', action: '查看进度' };
    assert.ok(show({ assistantRecentTask }) === baseline, task_state + ' 仍影响首页');
    assert.ok(show({ assistantRecentTask: {...assistantRecentTask, stale:true} }) === baseline, task_state + ' 过期任务仍影响首页');
  }
  for (const [assistantPendingState, assistantSubmitLabel] of [['unknown', '确认原请求'], ['created', '查看任务']]) {
    const pending = render({ ...state, assistantPendingState, assistantSubmitLabel });
    const find = node => node?.attr?.class === 'assistant-pending-action' ? node : node?.children?.map(find).find(Boolean);
    const action = find(pending);
    assert.equal(action.attr.bindtap, 'onAssistantSubmit');
    assert.equal(action.children[0], assistantSubmitLabel);
    assert.doesNotMatch(JSON.stringify(pending), /assistant-recent|onAssistantResumeTask/);
  }
});

test('对话发送键与首页使用同一箭头，输入、等待和停止仍按原状态响应', optional, () => {
  const page = pageAt(detail);
  const file = './' + detail + '.wxml';
  const ctx = vm.createContext({ window: {}, console });
  vm.runInContext(execFileSync(compiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), ctx);
  const render = ctx.$gwx(file);
  const state = { ...page.data, __profileAccessMounted: true, hasSnapshot: true, loading: false,
    canContinue: true, models: [{}], draft: '继续', voiceStage: 'idle', status: 'completed' };
  const find = node => node?.attr?.class === 'send-button' ? node : node?.children?.map(find).find(Boolean);
  for (const [patch, disabled, symbol, action = 'submit'] of [
    [{draft: ''}, true, 'assistant-send-arrow'],
    [{}, false, 'assistant-send-arrow'],
    [{uploading: true}, true, 'assistant-send-arrow'],
    [{voiceStage: 'recording'}, true, 'assistant-send-arrow'],
    [{submitting: true}, true, '···'],
    [{pendingSubmission: true, draft: ''}, false, 'refresh'],
    [{canContinue: false, canCancel: true, status: 'running'}, false, 'stop-square', 'cancelRun'],
  ]) {
    const button = find(render({ ...state, ...patch }));
    assert.equal(button.attr.bindtap, action);
    assert.equal(!!button.attr.disabled, disabled, JSON.stringify(patch));
    const body = JSON.stringify(button.children);
    assert.ok(body.includes('assistant-send-icon'), body);
    assert.ok(body.includes(symbol), body);
    assert.equal(body.includes('assistant-send-arrow'), symbol === 'assistant-send-arrow');
  }
});
