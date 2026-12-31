'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { execFileSync } = require('node:child_process');
const root = path.resolve(__dirname, '../miniprogram');
const publicRoutes = Object.entries(require('../miniprogram/utils/tracking/routes').ROUTES)
  .filter(([, policy]) => policy.collect).map(([route]) => route);
const app = require('../miniprogram/app.json');
const openRoutes = new Set(['pages/login/login', 'pages/privacy/privacy', 'pages/passwordrecovery/passwordrecovery']);
const businessRoutes = [
  ...(app.pages || []),
  ...(app.subPackages || []).flatMap(group => group.pages.map(page => `${group.root}/${page}`)),
].filter(route => !openRoutes.has(route));
const anonymousBusinessRoutes = new Set([
  'pages/index/index',
  'pages/template/template',
  'pages/distribution/distribution',
  'pages/templatesquaredetails/templatesquaredetails',
  'pages/contentreader/contentreader',
  'pages/collectionreader/collectionreader',
  'pages/designerhome/designerhome',
  'pages/inspirationdetail/inspirationdetail',
  'pages/aigenerate/aigenerate',
  'pages/aivideo/aivideo',
  'pages/aitools/aitools',
  'pages/aitooldetail/aitooldetail',
  'pages/aitoolworkbench/aitoolworkbench',
  'pages/aicost/aicost',
  'pages/aicost/reference',
  'pages/renovationbudget/index',
  'pages/newminnantool/newminnantool',
  'pages/allrounddesign/allrounddesign',
]);

test('every business route hides its content behind the shared profile guard', () => {
  assert.equal(businessRoutes.length, 87);
  const agentPages = new Set([
    'pages/agentdetail/agentdetail', 'pages/agentdetail/plan-review', 'pages/agentdetail/deliverables',
    'pages/agentdetail/page-book', 'pages/agenthistory/agenthistory',
  ]);
  for (const route of businessRoutes) {
    const template = fs.readFileSync(path.join(root, route + '.wxml'), 'utf8');
    const config = JSON.parse(fs.readFileSync(path.join(root, route + '.json'), 'utf8'));
    assert.equal(config.usingComponents && config.usingComponents['login-guard'], '/components/login-guard/login-guard', route);
    assert.match(template, /^(?:<import src="[^"\n]+"\s*\/>\s*)*<block wx:if="\{\{__profileAccessMounted\}\}">/, route);
    const theme = agentPages.has(route) ? ' agent-theme="{{true}}"' : '';
    assert.ok(template.trimEnd().endsWith(`<login-guard id="profileAccessGuard" bind:authenticated="onProfileAccessGranted" bind:gated="onProfileAccessBlocked"${theme} />`), route);
  }
});

test('every public route mounts the profile guard outside its protected content', () => {
  assert.equal(publicRoutes.length, 25);
  for (const route of publicRoutes) {
    const template = fs.readFileSync(path.join(root, route + '.wxml'), 'utf8');
    const config = JSON.parse(fs.readFileSync(path.join(root, route + '.json'), 'utf8'));
    assert.ok(config.usingComponents['login-guard'], route);
    assert.match(template, /^(?:<import src="[^"\n]+"\s*\/>\s*)*<block wx:if="\{\{__profileAccessMounted\}\}">/, route);
    const betweenGateAndGuard = template.slice(template.lastIndexOf('</block>') + '</block>'.length, template.lastIndexOf('<login-guard')).trim();
    if (route === 'pages/contentreader/contentreader') {
      assert.match(betweenGateAndGuard, /^<view wx:elif="\{\{privateNoteAccessError\}\}" class="state">[\s\S]*bindtap="retryPrivateNoteAccess"[\s\S]*<\/view>$/, route);
    } else assert.equal(betweenGateAndGuard, '', route);
  }
});

const compiler = process.env.WXML_COMPILER;
test('native WXML compiler renders only the login gate before profile approval on all public pages', {
  skip: !compiler || !fs.existsSync(compiler) ? 'Set WXML_COMPILER to the installed WeChat compiler' : false,
}, () => {
  const files = publicRoutes.map(route => 'miniprogram/' + route + '.wxml');
  const source = execFileSync(compiler, files, { cwd: path.dirname(root), encoding: 'utf8', maxBuffer: 16 * 1024 * 1024 });
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(source, context);
  for (const file of files) {
    const tree = context.$gwx(file)({ __profileAccessMounted: false });
    assert.equal(tree.children.length, 1, file);
    assert.equal(tree.children[0].attr.id, 'profileAccessGuard', file);
  }
});

// 默认用身份功能页测门禁行为；公开浏览页的乐观放行在下方独立用例覆盖。
function harness(route = 'pages/wallet/wallet') {
  const calls = [], storage = { token: '' }, navigations = [], requests = [], toasts = [];
  let checks = 0;
  const module = { exports: {} };
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    hideShareMenu() {},
    navigateTo: options => navigations.push(options),
    navigateBack: options => navigations.push({ action: 'back', ...options }),
    switchTab: options => navigations.push({ action: 'tab', ...options }),
    showToast: options => toasts.push(options.title),
    request: options => requests.push(options),
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/profile-access.js'), 'utf8'), {
    module, exports: module.exports, wx, console, Promise,
    require: name => name === './parameter'
      ? { generateRequestParams: token => ({ token }), paramsToHeaders: value => value }
      : require(path.join(root, 'utils', name)),
  });
  const definition = module.exports.wrapProfileAccess({
    data: { value: 'initial', view: null, media: [] },
    onLoad(options) { calls.push(['load', options]); },
    onShow() { calls.push(['show']); if (!storage.token) this.setData({ view: null, media: [] }); },
    onReady() { calls.push(['ready']); },
    onHide() { calls.push(['hide']); },
    onUnload() { calls.push(['unload']); },
    onShareAppMessage() { return { path: '/original' }; },
    onPullDownRefresh() { calls.push(['refresh']); },
  });
  const guard = { visible: false, options: null, setData(value) { Object.assign(this, value); }, check: async options => { checks++; guard.options = options || null; return false; } };
  const page = { ...definition, route, data: { ...definition.data }, _pendingCallbacks: [], deferCallbacks: false,
    setData(value, done) {
      Object.assign(this.data, value);
      if (!done) return;
      if (this.deferCallbacks) this._pendingCallbacks.push(done.bind(this)); else done.call(this);
    },
    selectComponent: () => guard,
  };
  return { page, calls, storage, navigations, requests, toasts, guard, checks: () => checks,
    flush() { while (page._pendingCallbacks.length) page._pendingCallbacks.shift()(); },
    mount(options = { st: 'original-share' }) { page.onLoad(options); page.onShow(); page.onReady(); },
    grant(token = 'verified-account') {
      storage.token = token;
      page.onProfileAccessGranted({ detail: { token, profile: { id: 9, nickname: '客户', avatar: 'https://example.com/avatar.png' } } });
    },
  };
}

// 公开浏览页（微信审核整改）：匿名/资料不全用户先浏览，不锁页、不弹核验、
// 不跳登录；登录与补全由身份功能页触发。匿名浏览由 tracking 匿名池记录。
for (const route of anonymousBusinessRoutes) {
  test(`${route}: anonymous users browse immediately without login gate (审核整改)`, () => {
    const h = harness(route); h.mount({ id: '17', report_id: 'report', st: 'shared' });
    assert.equal(h.checks(), 0, '公开页不触发资料核验');
    assert.equal(h.navigations.length, 0, '公开页不跳登录页');
    assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready'], '生命周期立即执行');
    assert.equal(h.calls[0][1].st, 'shared');
    assert.equal(h.page.data.__profileAccessReady, true);
    assert.equal(h.page.data.__profileAccessMounted, true);
    assert.equal(h.page.onShareAppMessage().path, '/original', '分享能力保留');
    h.page.onPullDownRefresh();
    assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready', 'refresh']);
  });
  test(`${route}: already-logged-in users with incomplete profiles also browse first`, () => {
    const h = harness(route); h.storage.token = 'logged-in-incomplete'; h.mount();
    assert.equal(h.checks(), 0, '已登录资料不全也不强制补全');
    assert.equal(h.navigations.length, 0);
    assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready']);
  });
}
test('only the approved browse and AI input pages run content lifecycle before profile approval', () => {
  assert.equal(anonymousBusinessRoutes.size, 18);
  for (const route of businessRoutes) {
    const h = harness(route); h.mount({ route });
    if (anonymousBusinessRoutes.has(route)) {
      assert.equal(h.checks(), 0, route);
      assert.deepEqual(h.calls.map(call => call[0]), ['load', 'show', 'ready'], route);
      continue;
    }
    assert.equal(h.checks(), 1, route);
    assert.deepEqual(h.calls, [], route + ' must not run onLoad/onShow/content callbacks before grant');
    assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0, route + ' must not expose sharing before grant');
    h.page.onPullDownRefresh();
    assert.deepEqual(h.calls, [], route + ' must not run content actions before grant');
    h.grant();
    assert.deepEqual(h.calls.map(call => call[0]), ['load', 'show', 'ready'], route);
  }
});
// 报告问卷等业务页继续要求登录+资料完整。
for (const route of ['pages/report/questionnaire']) {
  test(`${route}: no content/business/visit lifecycle before server profile approval`, () => {
    const h = harness(route); h.mount({ id: '17', report_id: 'report', st: 'shared' });
    assert.equal(h.checks(), 1);
    assert.deepEqual(h.calls, []);
    assert.equal(h.page.data.__profileAccessReady, false);
    assert.equal(Object.keys(h.page.onShareAppMessage()).length, 0);
    h.page.onPullDownRefresh(); assert.deepEqual(h.calls, []);
    h.grant();
    assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready']);
    assert.equal(h.calls[0][1].st, 'shared');
    assert.equal(h.page.data.__profileAccessReady, true);
    assert.equal(h.page.onShareAppMessage().path, '/original');
  });
}
test('ordinary business pages are protected even when analytics collection is disabled', () => {
  const h = harness('pages/wallet/wallet'); h.mount({ from: 'tab' });
  assert.equal(h.checks(), 1);
  assert.deepEqual(h.calls, []);
  h.grant();
  assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready']);
});
for (const route of ['pages/agentdetail/agentdetail', 'pages/agentdetail/plan-review', 'pages/agentdetail/deliverables', 'pages/agentdetail/page-book', 'pages/agenthistory/agenthistory', 'pages/generatedetails/generatedetails', 'pages/generatehistory/generatehistory', 'pages/generateprogress/generateprogress', 'pages/aicostresult/aicostresult', 'pages/renovationbudget/result']) {
  test(`${route}: private AI account pages request account verification without requiring public profile`, () => {
    const h = harness(route); h.mount({ task_no: 'private-task' });
    assert.equal(h.checks(), 1);
    assert.equal(h.guard.options.accountOnly, true);
    assert.deepEqual(h.calls, []);
  });
}
for (const route of ['pages/agentdetail/agentdetail', 'pages/agentdetail/plan-review', 'pages/agentdetail/deliverables', 'pages/agentdetail/page-book', 'pages/agenthistory/agenthistory']) {
  test(`${route}: a server-verified account can open its records without avatar or nickname`, () => {
    const h = harness(route);
    h.storage.token = 'verified-agent-account';
    h.page.selectComponent = () => null;
    h.mount({ task_no: 'run_fixture' });
    assert.equal(h.requests.length, 1);
    assert.equal(h.page.data.__profileAccessMounted, false);
    h.requests[0].success({ statusCode: 200, data: { code: 0, data: { id: 42, nickname: '', avatar: '' } } });
    assert.equal(h.page.data.__profileAccessReady, true);
    assert.deepEqual(h.calls.map(call => call[0]), ['load', 'show', 'ready']);
    assert.equal(h.navigations.length, 0);
  });
}
test('AI input survives anonymous login return but is cleared when switching between logged-in accounts', () => {
  const anonymous = harness('pages/aigenerate/aigenerate');
  anonymous.mount(); anonymous.page.data.value = 'user prompt';
  anonymous.page.onHide(); anonymous.storage.token = 'account-a'; anonymous.page.onShow();
  assert.equal(anonymous.page.data.value, 'user prompt', 'anonymous draft stays on the same page after login');
  assert.equal(anonymous.calls.filter(call => call[0] === 'unload').length, 0);

  const switched = harness('pages/aigenerate/aigenerate');
  switched.storage.token = 'account-a'; switched.mount(); switched.page.data.value = 'account A prompt';
  switched.page.onHide(); switched.storage.token = 'account-b'; switched.page.onShow();
  assert.equal(switched.page.data.value, 'initial', 'another account cannot inherit the previous account form');
  assert.equal(switched.calls.filter(call => call[0] === 'unload').length, 1);
});
test('cached token is not profile approval; stale approval cannot unlock another account', () => {
  const h = harness(); h.storage.token = 'cached'; h.mount();
  assert.deepEqual(h.calls, []);
  h.storage.token = 'different';
  h.page.onProfileAccessGranted({ detail: { token: 'cached' } });
  assert.deepEqual(h.calls, []);
});
test('returning to an approved page keeps content mounted and verifies silently in the background', () => {
  const h = harness(); h.mount(); h.grant(); h.page.data.value = 'retained';
  h.page.onHide(); h.page.onShow();
  assert.equal(h.page.data.__profileAccessMounted, true, 'same-account return keeps previously approved content mounted');
  assert.equal(h.checks(), 2, 'a silent background verification still runs');
  assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready', 'hide'], 'lifecycle stays suspended until the background verify resolves');
  h.grant();
  assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready', 'hide', 'show']);
  assert.equal(h.page.data.value, 'retained');
});
test('a different account on return goes through the full gate again', () => {
  const h = harness(); h.mount(); h.grant('account-a');
  h.page.onHide();
  h.storage.token = 'account-b';
  h.page.onShow();
  assert.equal(h.page.data.__profileAccessMounted, false, 'account change relocks immediately');
  assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready', 'hide']);
  h.grant('account-b');
  assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready', 'hide', 'show']);
});
test('hidden/unloaded pages ignore late verification and never fetch content', () => {
  const h = harness(); h.mount(); h.page.onHide(); h.grant();
  assert.deepEqual(h.calls, []);
  h.page.onUnload(); h.page.onShow(); h.grant();
  assert.deepEqual(h.calls, []);
});
test('missing component without a login redirects to the reusable login flow', () => {
  const h = harness(); h.page.selectComponent = () => null; h.mount();
  assert.deepEqual(h.calls, []); assert.equal(h.page.data.__profileAccessReady, false);
  assert.equal(h.navigations.length, 1);
  assert.equal(h.navigations[0].url, '/pages/login/login?from=profile-gate');
});
test('missing component verifies a complete profile before running ordinary page code', () => {
  const h = harness('pages/wallet/wallet'); h.page.selectComponent = () => null;
  h.storage.token = 'verified'; h.storage.userInfo = { id: 99 };
  h.mount({ from: 'tab' });
  assert.deepEqual(h.calls, []); assert.equal(h.requests.length, 1);
  h.requests[0].success({ statusCode: 200, data: { code: 0, data: { id: 9, nickname: '客户', avatar: 'https://cdn.example/avatar.png' } } });
  assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready']);
  assert.equal(h.page.data.__profileAccessReady, true);
  assert.equal(h.storage.userInfo.id, 9, 'authority replaces a stale cache id for the current token');
});
test('missing component clears an unverifiable current account and returns to login', () => {
  const h = harness('pages/wallet/wallet'); h.page.selectComponent = () => null;
  h.storage.token = 'unverifiable'; h.storage.userInfo = { id: 99 }; h.mount();
  h.requests[0].success({ statusCode: 200, data: { code: 0, data: { id: 0, nickname: '客户', avatar: 'https://cdn.example/avatar.png' } } });
  assert.equal(h.storage.token, undefined); assert.equal(h.storage.userInfo, undefined);
  assert.equal(h.navigations.length, 1); assert.deepEqual(h.calls, []);
});
test('missing component stores an authoritative incomplete profile before opening completion', () => {
  const h = harness('pages/wallet/wallet'); h.page.selectComponent = () => null;
  h.storage.token = 'verified'; h.storage.userInfo = { id: 99, staleBusinessField: 'old-account' }; h.mount();
  h.requests[0].success({ statusCode: 200, data: { code: 0, data: { id: 9, nickname: '客户', avatar: '' } } });
  assert.equal(h.storage.userInfo.id, 9); assert.equal(h.storage.userInfo.nickname, '客户');
  assert.equal(h.storage.userInfo.staleBusinessField, undefined);
  assert.equal(h.navigations.length, 1); assert.deepEqual(h.calls, []);
});
test('warm entry waits for profile and uses latest original options', () => {
  const h = harness(); h.mount({ id: 'old', st: 'old-share' }); h.grant();
  h.page.onHide(); h.page.queueProfileEntry({ id: 'new', st: 'new-share' }); h.page.onShow();
  assert.equal(h.calls.filter(x => x[0] === 'load').length, 1);
  h.grant();
  assert.equal(h.calls.filter(x => x[0] === 'load').length, 2);
  assert.equal(h.calls.filter(x => x[0] === 'load')[1][1].st, 'new-share');
  assert.equal(h.calls.filter(x => x[0] === 'load')[1][1].id, 'new');
});
test('public browse pages reload a new share entry immediately without waiting for login (审核整改)', () => {
  const h = harness('pages/template/template'); h.mount({ id: 'old', st: 'old-share' });
  h.page.onHide(); h.page.queueProfileEntry({ id: 'new', st: 'new-share' }); h.page.onShow();
  assert.equal(h.navigations.length, 0, '不跳登录');
  assert.equal(h.calls.filter(x => x[0] === 'load').length, 2, '新入口立即乐观重载');
  assert.equal(h.calls.filter(x => x[0] === 'load')[1][1].st, 'new-share');
  assert.equal(h.calls.filter(x => x[0] === 'load')[1][1].id, 'new');
});
test('repeated foreground query never replays the same share as a fresh entry', () => {
  const h = harness(); h.mount({ st: 'same-share', id: '17' }); h.grant();
  h.page.onHide(); h.page.queueProfileEntry({ id: '17', st: 'same-share' }); h.page.onShow(); h.grant();
  assert.equal(h.calls.filter(x => x[0] === 'load').length, 1);
  assert.equal(h.calls.filter(x => x[0] === 'unload').length, 0);
});
test('app background suspends approval even before native page hide arrives', () => {
  const h = harness(); h.mount(); h.page.onProfileAccessAppHide(); h.grant();
  assert.deepEqual(h.calls, []);
  assert.equal(h.page.data.__profileAccessReady, false);
});
test('late render callbacks cannot replay lifecycle for a replaced warm entry', () => {
  const h = harness(); h.mount();
  const callbacks = [];
  h.page.setData = function(value, done) { Object.assign(this.data, value); if (done) callbacks.push(done); };
  h.grant(); h.page.queueProfileEntry({ st: 'new' }); h.grant();
  callbacks[0]();
  assert.equal(h.calls.filter(x => x[0] === 'show').length, 0);
  callbacks[1]();
  assert.equal(h.calls.filter(x => x[0] === 'show').length, 1);
});
test('token change during rendering relocks content and starts server revalidation', () => {
  const h = harness(); h.mount(); let done;
  h.page.setData = function(value, callback) { Object.assign(this.data, value); if (callback) done = callback; };
  h.grant(); h.storage.token = 'another-account'; done();
  assert.equal(h.page.data.__profileAccessReady, false);
  assert.equal(h.page.__accessActive, false);
  assert.equal(h.checks(), 2);
  assert.equal(h.calls.filter(x => x[0] === 'show').length, 0);
});
test('privacy/login pages remain accessible without recursively requiring login', () => {
  for (const route of ['pages/privacy/privacy', 'pages/login/login', 'pages/passwordrecovery/passwordrecovery']) {
    const h = harness(route); h.mount();
    assert.deepEqual(h.calls.map(x => x[0]), ['load', 'show', 'ready']);
    assert.equal(h.checks(), 0);
  }
});

const privateRoute = 'pages/projectnoteview/projectnoteview';
const completeReader = { id: 9, nickname: '客户', avatar: 'https://cdn.example/avatar.png' };

function returnFromPrivateLogin(h, token = 'session-account', profile = completeReader) {
  const navigation = h.navigations.at(-1);
  h.page.onHide();
  h.storage.token = token;
  navigation.events.privateNoteProfileConfirmed({ token, userID: profile.id });
  h.page.onShow();
  const request = h.requests.at(-1);
  assert.ok(request, 'the returning account is checked on the server');
  request.success({ statusCode: 200, data: { code: 0, data: profile } });
}

test('a private package requires the same confirmation before its directory is loaded', () => {
  const h = harness('pages/projectpackageview/projectpackageview');
  h.mount({ pps: 'invited-package' });
  assert.equal(h.navigations.length, 1);
  assert.equal(h.navigations[0].url, '/pages/login/login?from=share-view');
  assert.deepEqual(h.calls, []);
  returnFromPrivateLogin(h);
  assert.equal(h.calls[0][1].pps, 'invited-package');
});

test('a marked public reader upgrades its optimistic mount through the share-view profile confirmation', () => {
  const h = harness('pages/contentreader/contentreader');
  h.mount({ content_id: 'content-one', content_version: '3', st: 'share-one', ht: 'handoff-one' });
  assert.deepEqual(h.calls.map(call => call[0]), ['load', 'show', 'ready']);
  assert.equal(h.page.requestContentReaderLogin('["content-one",3,"",0,-1]'), true);
  assert.equal(h.navigations.at(-1).url, '/pages/login/login?from=share-view');
  h.page.onHide();
  h.storage.token = 'reader-account';
  h.navigations.at(-1).events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 9 });
  h.page.onShow();
  const request = h.requests.at(-1);
  assert.ok(request, 'returning reader profile is verified by the server');
  request.success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.equal(JSON.stringify(h.calls.filter(call => call[0] === 'load').at(-1)[1]), JSON.stringify({
    content_id: 'content-one', content_version: '3', st: 'share-one', ht: 'handoff-one',
  }));
  assert.equal(h.page.hasConfirmedContentReaderAccess('["content-one",3,"",0,-1]'), true);
});

test('opening a private card goes directly to login and only mounts the original note after profile confirmation', () => {
  const h = harness(privateRoute); h.mount({ pns: 'opaque-share-token' });
  assert.equal(h.navigations.length, 1);
  assert.equal(h.navigations[0].url, '/pages/login/login?from=share-view');
  assert.equal(h.checks(), 0, 'no reader-side introduction or inline login');
  assert.deepEqual(h.calls, []);
  assert.deepEqual(Object.keys(h.page.onShareAppMessage()), []);
  h.grant('session-account');
  assert.equal(h.page.data.__profileAccessMounted, false, 'a login token alone is not a confirmed profile for this card');
  returnFromPrivateLogin(h);
  assert.deepEqual(h.calls.map(call => call[0]), ['load', 'show', 'ready']);
  assert.equal(h.calls[0][1].pns, 'opaque-share-token');
  h.page.onHide(); h.page.onShow();
  assert.equal(h.navigations.length, 1, 'returning to the same card reuses the confirmation');
});

for (const [route, field] of [[privateRoute, 'pns'], ['pages/projectpackageview/projectpackageview', 'pps']]) {
  test(`${route}: an account with a saved profile opens consecutive share cards without another login`, () => {
    const h = harness(route);
    h.storage.token = 'saved-account';
    h.mount({ [field]: 'first-card' });
    assert.equal(h.navigations.length, 0);
    assert.deepEqual(h.calls, [], 'a local token is not server verification');
    h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
    assert.equal(h.page.__privateNoteIdentity.shareToken, 'first-card');
    h.page.queueProfileEntry({ [field]: 'second-card' });
    assert.equal(h.page.data.__profileAccessMounted, false);
    h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
    assert.deepEqual(h.calls.filter(call => call[0] === 'load').map(call => call[1][field]), ['first-card', 'second-card']);
    assert.equal(h.navigations.length, 0);
    assert.equal(h.page.__privateNoteIdentity.shareToken, 'second-card');
    assert.equal(h.page.__privateNoteIdentity.userID, completeReader.id);
  });
}

test('private sharing uses the current signed account even if local storage contains an older complete profile', () => {
  const h = harness(privateRoute);
  h.storage.token = 'old-session'; h.storage.userInfo = { ...completeReader, token: 'old-session' };
  h.mount({ pns: 'shared-plan' });
  const oldRequest = h.requests.at(-1);
  h.page.onHide(); h.storage.token = 'other-session'; h.page.onShow();
  const newRequest = h.requests.at(-1);
  oldRequest.success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.deepEqual(h.calls, []);
  newRequest.success({ statusCode: 200, data: { code: 0, data: { id: 15, nickname: '', avatar: '' } } });
  assert.deepEqual(h.calls, []);
  assert.equal(h.navigations.at(-1).url, '/pages/login/login?from=share-view');
  assert.equal(h.storage.userInfo.id, 15);
});

test('a marked reader can retry a failed signed profile check without going through login or losing the original share', () => {
  const h = harness('pages/contentreader/contentreader');
  h.storage.token = 'current-account';
  h.mount({ content_id: 'protected-note', content_version: '2', st: 'my-share' });
  h.page.requestContentReaderLogin('protected-note-v2');
  h.requests.at(-1).fail({ errMsg: 'request:fail' });
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.match(h.page.data.privateNoteAccessError, /重试/);
  const template = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxml'), 'utf8');
  assert.match(template, /bindtap="retryPrivateNoteAccess"/);
  h.page.retryPrivateNoteAccess();
  h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.equal(h.navigations.length, 0);
  assert.equal(h.page.data.__profileAccessMounted, true);
  assert.equal(h.calls.filter(call => call[0] === 'load').at(-1)[1].st, 'my-share');
});

test('a marked reader hides the previously displayed body before redirecting an expired account', () => {
  const h = harness('pages/contentreader/contentreader');
  h.storage.token = 'previously-active';
  h.mount({ content_id: 'protected-note', content_version: '2' });
  h.page.requestContentReaderLogin('protected-note-v2');
  h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.equal(h.page.data.__profileAccessMounted, true);
  h.page.onHide(); h.page.onShow();
  h.requests.at(-1).success({ statusCode: 401, data: { code: 401 } });
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.equal(h.navigations.at(-1).url, '/pages/login/login?from=share-view');
});

test('backing out of private login leaves the locked reader without opening login a second time', () => {
  const h = harness(privateRoute);
  h.storage.token = 'expired-session';
  h.mount({ pns: 'opaque-share-token' });
  h.requests.at(-1).success({ statusCode: 401, data: { code: 401 } });
  h.page.onHide(); h.page.onShow();
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.deepEqual(h.calls, []);
  assert.deepEqual(h.navigations.map(item => item.action || 'login'), ['login', 'back']);
  h.navigations[1].fail();
  assert.equal(h.navigations[2].url, '/pages/index/index');
});

test('a late confirmation for a replaced private card cannot unlock the next card before its own signed profile lookup', () => {
  const h = harness(privateRoute); h.mount({ pns: 'first-card' }); h.page.onHide();
  h.page.queueProfileEntry({ pns: 'next-card' });
  h.storage.token = 'same-account';
  h.navigations[0].events.privateNoteProfileConfirmed({ token: 'same-account', userID: 9 });
  h.page.onShow();
  assert.deepEqual(h.calls, []);
  assert.equal(h.navigations.length, 1);
  h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.equal(h.calls[0][1].pns, 'next-card');
  assert.equal(h.page.__privateNoteIdentity.shareToken, 'next-card');
});

test('a private card can retry if opening login fails', () => {
  const h = harness(privateRoute); h.mount({ pns: 'this-card' });
  h.navigations[0].fail();
  assert.ok(h.page.data.privateNoteAccessError);
  h.page.retryPrivateNoteAccess();
  assert.equal(h.navigations.length, 2);
  assert.equal(h.page.data.__profileAccessMounted, false);
});

test('the login guard writes its overlay state before emitting gated', () => {
  for (const file of ['login-guard.js', 'login-guard.ts']) {
    const code = fs.readFileSync(path.join(root, 'components/login-guard', file), 'utf8');
    for (const marker of ['登录已过期，请重新登录', '账号资料无法确认，请重新登录']) {
      const visibleAt = code.indexOf("visible: true, checking: false, needsLogin: true, error: '" + marker + "'");
      assert.ok(visibleAt > 0, file + ' 缺少浮层写入: ' + marker);
      const gatedAt = code.indexOf('emitGated()', visibleAt);
      assert.ok(gatedAt > visibleAt, file + ' 必须先写浮层状态再抛 gated: ' + marker);
    }
  }
});

test('losing the token during the private render relocks content and returns to login', () => {
  const h = harness(privateRoute); h.mount({ pns: 'opaque-share-token' });
  h.page.deferCallbacks = true;
  returnFromPrivateLogin(h);
  delete h.storage.token; h.flush();
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.equal(h.navigations.length, 2);
});

test('missing server avatar or nickname keeps the private card locked after login', () => {
  for (const field of ['avatar', 'nickname']) {
    const h = harness(privateRoute); h.mount({ pns: 'opaque-share-token' });
    returnFromPrivateLogin(h, 'account', { ...completeReader, [field]: '' });
    assert.deepEqual(h.calls, []); assert.equal(h.page.data.__profileAccessMounted, false);
    assert.equal(h.navigations.at(-1).url, '/pages/login/login?from=share-view');
  }
});

test('unrelated protected pages keep their own login scene', () => {
  const business = harness('pages/report/questionnaire');
  business.page.selectComponent = () => null;
  business.storage.token = 'session-account';
  business.page.onShow(); business.page.onReady();
  assert.equal(business.requests.length, 1);
  business.requests[0].success({ statusCode: 200, data: { code: 0, data: { id: 9, nickname: '', avatar: '' } } });
  assert.match(business.navigations[0].url, /from=profile-gate/);
});

test('history regression a hidden private card ignores a late 401 and rechecks the account on return', () => {
  const h = harness(privateRoute);
  h.storage.token = 'session-account';
  h.mount({ pns: 'private-card' });
  h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.equal(h.page.data.__profileAccessMounted, true);
  h.page.onHide();
  h.page.onShow();
  const recheck = h.requests.at(-1);
  h.page.onHide();
  const before = h.calls.length;
  recheck.success({ statusCode: 401, data: { code: 401 } });
  assert.equal(h.calls.length, before);
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.equal(h.storage.token, 'session-account');
  assert.deepEqual(h.navigations, []);
  h.page.onShow();
  const current = h.requests.at(-1);
  assert.notEqual(current, recheck);
  current.success({ statusCode: 401, data: { code: 401 } });
  assert.equal(h.storage.token, undefined);
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.equal(h.calls.length, before);
  assert.deepEqual(h.navigations.map(item => item.url), ['/pages/login/login?from=share-view']);
});

test('history regression an optimistic profile event cannot unlock a private note while its signed check is pending', () => {
  const h = harness(privateRoute);
  h.storage.token = 'session-account';
  h.mount({ pns: 'private-card' });
  h.page.onProfileAccessGranted({ detail: { token: h.storage.token, profile: completeReader, optimistic: true } });
  assert.equal(h.page.data.__profileAccessReady, false);
  assert.equal(h.page.data.__profileAccessMounted, false);
  assert.deepEqual(h.calls, []);
  h.requests.at(-1).success({ statusCode: 200, data: { code: 0, data: completeReader } });
  assert.equal(h.page.data.__profileAccessReady, true);
  assert.deepEqual(h.calls.map(call => call[0]), ['load', 'show', 'ready']);
  assert.equal(h.calls[0][1].pns, 'private-card');
});

test('history regression only an explicit anonymous guard check hides the login overlay without a token', async () => {
  let definition;
  const events = [];
  vm.runInNewContext(fs.readFileSync(path.join(root, 'components/login-guard/login-guard.js'), 'utf8'), {
    exports: {}, require: () => ({}), wx: { getStorageSync: () => '' },
    Component(value) { definition = value; },
  });
  const guard = {
    ...definition.methods, data: { ...definition.data },
    selectComponent() { return null; },
    setData(patch) { Object.assign(this.data, patch); },
    triggerEvent(name) { events.push(name); },
  };
  assert.equal(await guard.check({}), false);
  assert.equal(guard.data.visible, true);
  assert.deepEqual(events, ['gated']);
  assert.equal(await guard.check({ anonymous: true }), false);
  assert.equal(guard.data.visible, false);
  assert.equal(guard.data.checking, false);
  assert.deepEqual(events, ['gated']);
  assert.equal(await guard.check({ anonymous: false }), false);
  assert.equal(guard.data.visible, true);
  assert.deepEqual(events, ['gated', 'gated']);
});
