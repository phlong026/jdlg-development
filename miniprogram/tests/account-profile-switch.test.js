'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

function loadPage(name, useRequestGuard = false) {
  const requests = [];
  const redirects = [];
  const callbacks = [];
  const profiles = [];
  const storage = { token: 'wx-a', userInfo: { id: 11, nickname: '账号 A' } };
  let definition;
  const wx = {
    request(options) { requests.push(options); },
    getStorageSync(key) { return storage[key]; },
    setStorageSync(key, value) { storage[key] = value; },
    removeStorageSync(key) { delete storage[key]; },
    showToast() {},
    navigateTo(options) { redirects.push(options.url); },
    reLaunch(options) { redirects.push(options.url); },
  };
  const parameter = {
    generateRequestParams: token => ({ token }),
    paramsToHeaders: value => value,
  };
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/pages', name, name + '.js'), 'utf8');
  vm.runInNewContext(source, {
    exports: {},
    Page(value) { definition = value; },
    require(id) {
      if (id.endsWith('/asset')) return { resolveAssetPath: value => value };
      if (id.endsWith('/parameter')) return parameter;
      if (id.endsWith('/deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      if (id.endsWith('/tracking/materials')) return { data: {}, methods: {} };
      return {};
    },
    wx,
    setTimeout(callback) { callbacks.push(callback); },
    console: { error() {} },
  });
  const page = {
    ...definition,
    data: structuredClone(definition.data),
    setData(patch) { Object.assign(this.data, patch); },
    maybePromptNickname(profile) { profiles.push(profile); },
  };
  page.data.token = storage.token;
  page.route = 'pages/' + name + '/' + name;
  if (useRequestGuard) {
    const source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/profile-request-guard.js'), 'utf8');
    const module = { exports: {} };
    vm.runInNewContext(source, {
      module, wx, getCurrentPages: () => [page],
      require: name => name === './profile-access' ? require('../miniprogram/utils/profile-access') : parameter,
    });
    module.exports.install();
  }
  return { page, storage, requests, redirects, callbacks, profiles };
}

function profile(request, id, nickname) {
  request.success({ statusCode: 200, data: { code: 0, data: { id, nickname } } });
}

function displayedAccount(page) {
  return page.data.personalInfoItems.find(item => item.label === '账号 ID').value;
}

test('设置账号 ID 以当前服务器资料为准且不混入旧账号显示字段', async () => {
  const { page, requests } = loadPage('settings');
  const pending = page.loadPersonalInfo();
  assert.equal(requests[0].header.token, 'wx-a');
  profile(requests[0], 22, '当前用户');
  await pending;
  assert.equal(displayedAccount(page), '22');
  assert.equal(page.data.personalInfoItems.find(item => item.label === '昵称').value, '当前用户');
});

test('设置拒绝换号后的迟到资料，并在新资料未验证时保留空状态', async () => {
  const { page, storage, requests } = loadPage('settings');
  const pendingA = page.loadPersonalInfo();
  storage.token = 'wx-b';
  storage.userInfo = { id: 22, nickname: '账号 B' };
  const pendingB = page.loadPersonalInfo();
  profile(requests[0], 11, '账号 A');
  await pendingA;
  assert.equal(displayedAccount(page), '--');
  requests[1].success({ statusCode: 401, data: { code: 401 } });
  await pendingB;
  assert.equal(displayedAccount(page), '--');
});

test('我的页面在账号发生变化后丢弃已经返回但未处理的旧资料', async () => {
  const { page, storage, requests, profiles } = loadPage('my');
  const pending = page.loadUserProfile();
  profile(requests[0], 11, '账号 A');
  storage.token = 'wx-b';
  storage.userInfo = { id: 22, nickname: '账号 B' };
  page.data.token = 'wx-b';
  page.data.userInfo = storage.userInfo;
  await pending;
  assert.equal(storage.userInfo.id, 22);
  assert.equal(page.data.userInfo.id, 22);
  assert.deepEqual(profiles, []);
});

test('我的页面迟到的失效响应不清理新账号的会话', async () => {
  const { page, storage, requests, callbacks } = loadPage('my');
  const pending = page.loadUserProfile();
  storage.token = 'wx-b';
  storage.userInfo = { id: 22, nickname: '账号 B' };
  requests[0].success({ statusCode: 401, data: { code: 401 } });
  await pending;
  assert.equal(storage.token, 'wx-b');
  assert.equal(storage.userInfo.id, 22);
  assert.equal(callbacks.length, 0);
});

test('当前账号失效可清理会话，延迟跳转在重新登录后取消', async () => {
  const { page, storage, requests, callbacks, redirects } = loadPage('my');
  const pending = page.loadUserProfile();
  requests[0].success({ statusCode: 404, data: {} });
  await pending;
  assert.equal(storage.token, undefined);
  assert.equal(callbacks.length, 1);
  storage.token = 'wx-b';
  callbacks[0]();
  assert.deepEqual(redirects, []);
});


test('我的资料请求的 428 继续触发全局资料门禁并保留会话', async () => {
  const { page, storage, requests, redirects } = loadPage('my', true);
  const pending = page.loadUserProfile();
  requests[0].success({ statusCode: 428, data: { code: 428 } });
  await pending;
  assert.equal(storage.token, 'wx-a');
  assert.deepEqual(redirects, ['/pages/login/login?from=profile-gate']);
});

test('我的资料请求的当前 401 交由全局登录门禁处理', async () => {
  const { page, storage, requests, redirects, callbacks } = loadPage('my', true);
  const pending = page.loadUserProfile();
  requests[0].success({ statusCode: 401, data: { code: 401 } });
  await pending;
  assert.equal(storage.token, undefined);
  assert.deepEqual(redirects, ['/pages/login/login?from=profile-gate']);
  assert.deepEqual(callbacks, []);
});

test('账号变更且新资料尚未保存时，我的页面不展示旧 token 的缓存', () => {
  const { page, storage } = loadPage('my');
  for (const method of ['resetShareMaterials', 'loadWorkbenchAccess', 'loadShareVisitAccess', 'loadStones', 'loadTaskHistory', 'loadUserProfile', 'loadCertificationStatus']) {
    page[method] = () => {};
  }
  storage.userInfo = { id: 11, token: 'wx-a', nickname: '账号 A' };
  page.loadUserData();
  assert.equal(page.data.userInfo.id, 11);
  storage.token = 'wx-b';
  page.loadUserData();
  assert.equal(page.data.userInfo, null);
  assert.equal(page.data.userProfile.nickname, '');
});

function walletPage() {
  const harness = loadPage('my');
  const { page, storage } = harness;
  storage.userInfo.token = storage.token;
  for (const name of ['initDeviceId', 'resetShareMaterials', 'hideShareMaterials', 'loadWorkbenchAccess',
    'loadShareVisitAccess', 'loadTaskHistory', 'loadUserProfile', 'loadCertificationStatus']) {
    page[name] = () => {};
  }
  return harness;
}

function balanceResponse(request, stones) {
  assert.ok(request.url.endsWith('/user/stones'));
  request.success({ statusCode: 200, data: { code: 0, data: { stones } } });
}

test('我的：首次显示只读一次；一分钟内从充值返回仍刷新余额，真实 0 可见', async () => {
  const { page, requests } = walletPage();
  page.onLoad();
  page.onShow();
  assert.equal(requests.length, 1);
  balanceResponse(requests[0], 0);
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, '0');
  page.onHide();
  page.onShow();
  assert.equal(requests.length, 2);
  balanceResponse(requests[1], 90);
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, '90');
});

test('我的：网络异常或余额字段不可用不能渲染为 0 或上次金额', async () => {
  const { page, requests } = walletPage();
  page.onShow();
  balanceResponse(requests.at(-1), 100);
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, '100');
  page.onShow();
  requests.at(-1).fail({ errMsg: 'timeout' });
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, '未载入');
  for (const invalid of [undefined, null, '', true, 1.1, Number.MAX_SAFE_INTEGER + 1]) {
    page.onShow();
    balanceResponse(requests.at(-1), invalid);
    await Promise.resolve();
    assert.equal(page.data.stonesDisplay, '未载入');
  }
  assert.doesNotMatch(fs.readFileSync(path.join(__dirname, '../miniprogram/pages/my/my.wxml'), 'utf8'), /stonesDisplay\s*\|\|\s*0/);
});

test('我的：同账号乱序、切换账号以及卸载后的迟到应答不改可见余额', async () => {
  const { page, requests, storage } = walletPage();
  page.onShow();
  page.onShow();
  balanceResponse(requests[1], 123);
  await Promise.resolve();
  requests[0].fail({ errMsg: 'timeout' });
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, '123');
  page.onShow();
  storage.token = 'wx-b';
  storage.userInfo = { token: 'wx-b', id: 22 };
  page.onShow();
  assert.notEqual(page.data.stonesDisplay, '123');
  assert.equal(page.data.stones, null);
  assert.equal(requests.at(-1).header.token, 'wx-b');
  balanceResponse(requests.at(-1), 21);
  balanceResponse(requests.at(-2), 45);
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, '21');
  page.onShow();
  page.onUnload();
  const before = page.data.stonesDisplay;
  balanceResponse(requests.at(-1), 66);
  await Promise.resolve();
  assert.equal(page.data.stonesDisplay, before);
});

test('我的：切换账号后旧任务数不覆盖当前统计', async () => {
  const { page, requests, storage } = loadPage('my');
  page.data.token = storage.token;
  const stale = page.loadTaskHistory();
  page.data.token = storage.token = 'wx-b';
  const fresh = page.loadTaskHistory();
  requests[1].success({ statusCode: 200, data: { code: 0, data: { total: 2 } } });
  requests[0].success({ statusCode: 200, data: { code: 0, data: { total: 15 } } });
  await Promise.all([stale, fresh]);
  assert.equal(page.data.taskCount, 2);
});
