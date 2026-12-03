'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const pageRoot = path.join(__dirname, '../miniprogram/pages/my');

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
}

function loadPage({
  token = 'account-a',
  context = async () => ({ can_manage: true, owners: ['designer-7'] }),
  shareContext = async () => { throw Object.assign(new Error('forbidden'), { statusCode: 403 }); },
} = {}) {
  let definition;
  let storedToken = token;
  let storedUserInfo = { username: '测试用户' };
  const navigations = [];
  const toasts = [];
  let actionSheet;
  const source = fs.readFileSync(path.join(pageRoot, 'my.js'), 'utf8');
  vm.runInNewContext(source, {
    exports: {},
    Page(value) { definition = value; },
    require(id) {
      if (id.endsWith('/phase3-api')) return { workbenchContext: context, mySharesContext: shareContext };
      if (id.endsWith('/asset')) return { resolveAssetPath: value => value };
      if (id.endsWith('/parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (id.endsWith('/deviceFingerprint')) return { generateDeviceFingerprint: async () => '', getCachedDeviceFingerprint: () => '', cacheDeviceFingerprint() {} };
      if (id.endsWith('/tracking/materials')) return { data: {}, methods: { refreshShareMaterials() {}, resetShareMaterials() {} } };
      throw new Error(`unexpected require: ${id}`);
    },
    wx: {
      getStorageSync(key) { return key === 'token' ? storedToken : key === 'userInfo' ? storedUserInfo : ''; },
      navigateTo(options) { navigations.push(options.url); },
      showToast(options) { toasts.push(options.title); },
      showActionSheet(options) { actionSheet = options; },
    },
    console, Promise, Date, Object, String, Number, Boolean, Array, setTimeout,
  });
  const page = Object.assign({
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(patch) { Object.assign(this.data, patch); },
  }, definition);
  page.data.token = token;
  page.data.hasLoginToken = !!token;
  return {
    page, navigations, toasts, actionSheet: () => actionSheet,
    setToken(value) { storedToken = value; page.data.token = value; },
    switchStoredAccount(value, userInfo = { username: '新账号' }) { storedToken = value; storedUserInfo = userInfo; },
  };
}

test('只有后端工作台能力允许时才显示并打开内容创作入口', async () => {
  const allowed = loadPage();
  await allowed.page.loadWorkbenchAccess();
  assert.equal(allowed.page.data.hasContentWorkbenchAccess, true);
  assert.equal(allowed.page.data.showWorkbenchSection, true);
  allowed.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'contentWorkbench' } } });
  assert.deepEqual(allowed.navigations, ['/pages/contentworkbench/contentworkbench']);

  const owner = loadPage({ context: async () => { throw Object.assign(new Error('forbidden'), { statusCode: 403 }); } });
  await owner.page.loadWorkbenchAccess();
  assert.equal(owner.page.data.showWorkbenchSection, false);
  owner.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'contentWorkbench' } } });
  assert.deepEqual(owner.navigations, []);
  assert.equal(owner.toasts.at(-1), '当前账号无内容创作权限');

  const disabled = loadPage({ context: async () => ({ enabled: false, can_manage: true, owners: ['designer-7'] }) });
  await disabled.page.loadWorkbenchAccess();
  assert.equal(disabled.page.data.showWorkbenchSection, false);
});

test('收起的旧作品发布入口仍可从更多打开并复核权限', async () => {
  const harness = loadPage();
  harness.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  await harness.page.loadWorkbenchAccess();
  harness.page.onWorkbenchMore();
  assert.deepEqual(Array.from(harness.actionSheet().itemList), ['作品发布', '可分享素材']);
  harness.actionSheet().success({ tapIndex: 0 });
  assert.deepEqual(harness.navigations, ['/pages/release/release']);
  harness.switchStoredAccount('account-b');
  harness.actionSheet().success({ tapIndex: 0 });
  assert.equal(harness.navigations.length, 1);
});

test('认证资料只决定设计师标题和主页，不替代后端创作授权', async () => {
  const user = loadPage({ context: async () => ({ can_manage: false, owners: [] }) });
  user.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  user.page.refreshWorkbenchMenuItems();
  assert.equal(user.page.data.isApprovedDesigner, true);
  assert.equal(user.page.data.showWorkbenchSection, false);

  const explicitlyGranted = loadPage();
  explicitlyGranted.page.setData({ certStatus: 'approved', certType: 'enterprise', certIdentityType: '企业主' });
  await explicitlyGranted.page.loadWorkbenchAccess();
  assert.equal(explicitlyGranted.page.data.workbenchSectionTitle, '内容创作工作台');
  assert.equal(explicitlyGranted.page.data.workbenchMenuItems.some(item => item.action === 'designerHome'), false);
});

test('工作台授权先返回时仍保留 AI 视频第四格，认证完成后原位启用', async () => {
  const harness = loadPage();
  await harness.page.loadWorkbenchAccess();

  assert.deepEqual(Array.from(harness.page.data.workbenchMenuItems, item => item.action), [
    'myProjects', 'contentWorkbench', 'aiVideoStudio', 'customers',
  ]);
  const pendingAI = harness.page.data.workbenchMenuItems.find(item => item.action === 'aiVideoStudio');
  assert.equal(pendingAI.available, false);
  harness.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'aiVideoStudio' } } });
  assert.deepEqual(harness.navigations, []);
  assert.equal(harness.toasts.at(-1), '仅已认证设计师可用');

  harness.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  harness.page.refreshWorkbenchMenuItems();
  const approvedAI = harness.page.data.workbenchMenuItems.find(item => item.action === 'aiVideoStudio');
  assert.equal(approvedAI.available, true);
  harness.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'aiVideoStudio' } } });
  assert.deepEqual(harness.navigations, ['/pages/aivideostudio/generate']);
});

test('账号切换后旧请求不能把前一个账号的工作台重新显示', async () => {
  const first = deferred();
  let callCount = 0;
  const harness = loadPage({
    context: () => {
      callCount += 1;
      if (callCount === 1) return first.promise;
      throw Object.assign(new Error('forbidden'), { statusCode: 403 });
    },
  });
  const pending = harness.page.loadWorkbenchAccess();
  harness.setToken('account-b');
  const second = harness.page.loadWorkbenchAccess();
  first.resolve({ can_manage: true, owners: ['designer-old'] });
  await pending;
  assert.equal(harness.page.data.showWorkbenchSection, false);
  await second;
  assert.equal(harness.page.data.showWorkbenchSection, false);
});

test('同账号后台复核期间保留已授权工作台，复核拒绝后再收起', async () => {
  const next = deferred();
  const harness = loadPage({ context: () => next.promise });
  harness.page.setData({ hasContentWorkbenchAccess: true, showWorkbenchSection: true });
  const pending = harness.page.loadWorkbenchAccess();
  assert.equal(harness.page.data.showWorkbenchSection, true, '复核等待期间保留当前授权视图');
  next.resolve({ can_manage: false, owners: [] });
  await pending;
  assert.equal(harness.page.data.showWorkbenchSection, false, '服务端明确拒绝后及时收起');
});

test('同账号后台复核网络失败时保留上次已确认权限', async () => {
  const harness = loadPage({ context: async () => { throw new Error('offline'); } });
  harness.page.setData({ hasContentWorkbenchAccess: true, showWorkbenchSection: true });
  await harness.page.loadWorkbenchAccess();
  assert.equal(harness.page.data.showWorkbenchSection, true);
  assert.equal(harness.page.data.hasContentWorkbenchAccess, true);
  assert.equal(harness.page.data.workbenchAccessLoading, false);
});

test('退出登录后立即清理已显示的工作台和分享权限', async () => {
  const harness = loadPage();
  harness.page.setData({ hasContentWorkbenchAccess: true, showWorkbenchSection: true, hasShareVisitAccess: true });
  harness.switchStoredAccount('');
  await Promise.all([harness.page.loadWorkbenchAccess(), harness.page.loadShareVisitAccess()]);
  assert.equal(harness.page.data.showWorkbenchSection, false);
  assert.equal(harness.page.data.hasContentWorkbenchAccess, false);
  assert.equal(harness.page.data.hasShareVisitAccess, false);
});

test('分享访问使用独立 can_view，不能从内容管理权限推断', async () => {
  const creator = loadPage();
  await Promise.all([creator.page.loadWorkbenchAccess(), creator.page.loadShareVisitAccess()]);
  assert.equal(creator.page.data.showWorkbenchSection, true);
  assert.equal(creator.page.data.hasShareVisitAccess, false);
  creator.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'shareVisits' } } });
  assert.deepEqual(creator.navigations, []);
  assert.equal(creator.toasts.at(-1), '当前账号无分享访问权限');

  const viewer = loadPage({
    context: async () => { throw Object.assign(new Error('forbidden'), { statusCode: 403 }); },
    shareContext: async () => ({ can_view: true, owners: ['designer-8'] }),
  });
  await Promise.all([viewer.page.loadWorkbenchAccess(), viewer.page.loadShareVisitAccess()]);
  assert.equal(viewer.page.data.showWorkbenchSection, false);
  assert.equal(viewer.page.data.commonMenuItems.some(item => item.action === 'shareVisits'), true);
  viewer.page.onProjectMenuTap({ currentTarget: { dataset: { action: 'shareVisits' } } });
  assert.deepEqual(viewer.navigations, ['/pages/sharevisits/sharevisits']);
});

test('分享权限旧响应不能跨账号回显', async () => {
  const first = deferred();
  let callCount = 0;
  const harness = loadPage({
    shareContext: () => {
      callCount += 1;
      if (callCount === 1) return first.promise;
      throw Object.assign(new Error('forbidden'), { statusCode: 403 });
    },
  });
  const pending = harness.page.loadShareVisitAccess();
  harness.setToken('account-b');
  const second = harness.page.loadShareVisitAccess();
  first.resolve({ can_view: true, owners: ['designer-old'] });
  await Promise.all([pending, second]);
  assert.equal(harness.page.data.hasShareVisitAccess, false);
  assert.equal(harness.page.data.commonMenuItems.some(item => item.action === 'shareVisits'), false);
});

test('切换账号同步清空旧设计师认证，等待新账号认证结果', () => {
  const harness = loadPage();
  harness.page.setData({
    certStatus: 'approved', certType: 'designer', certIdentityType: '设计师',
    userProfile: { nickname: '旧账号', avatar: '', identityType: '设计师' },
    lastProfileRefreshToken: 'account-b', lastProfileRefreshTime: Date.now(),
  });
  harness.switchStoredAccount('account-b');
  harness.page.loadUserData();
  assert.equal(harness.page.data.certStatus, '');
  assert.equal(harness.page.data.certType, '');
  assert.equal(harness.page.data.certIdentityType, '');
  assert.equal(harness.page.data.userProfile.identityType, '');
  assert.equal(harness.page.data.isApprovedDesigner, false);
});

test('工作台区块按权限隐藏，普通生成记录与独立客户管理保留在其他分区', () => {
  const wxml = fs.readFileSync(path.join(pageRoot, 'my.wxml'), 'utf8');
  const source = fs.readFileSync(path.join(pageRoot, 'my.ts'), 'utf8');
  assert.match(wxml, /wx:if="\{\{showWorkbenchSection\}\}"/);
  assert.match(wxml, /\{\{workbenchSectionTitle\}\}/);
  assert.match(wxml, /bindtap="onWorkbenchMenuTap"/);
  assert.match(source, /action: 'customers'/);
  assert.doesNotMatch(wxml, /class="share-visit-entry"/);
  assert.match(source, /buildCommonMenuItems[\s\S]+action: 'project'/);
  assert.match(source, /buildServiceMenuItems[\s\S]+action: 'customerManagement'/);
  assert.doesNotMatch(source, /action: 'contentWorkbench'[^\n]+available: hasLoginToken/);
});


test('认证设计师工作台使用确认的2×2主项顺序，收起能力仍从内容页继续可达', async () => {
  const designer = loadPage();
  designer.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  await designer.page.loadWorkbenchAccess();
  assert.deepEqual(Array.from(designer.page.data.workbenchMenuItems, item => item.action), [
    'myProjects', 'contentWorkbench', 'aiVideoStudio', 'customers',
  ]);
  designer.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'contentWorkbench' } } });
  assert.deepEqual(designer.navigations, ['/pages/contentworkbench/contentworkbench']);
  const owner = loadPage({ context: async () => ({ can_manage: false, owners: [] }) });
  await owner.page.loadWorkbenchAccess();
  owner.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'contentWorkbench' } } });
  assert.deepEqual(owner.navigations, []);
  assert.equal(owner.toasts.length, 1);
});

test('客户意向在本人分享权限加载期间提示核对中，获准后同一入口可以进入', async () => {
  const permission = deferred();
  const { page, navigations, toasts } = loadPage({ shareContext: () => permission.promise });
  const loading = page.loadShareVisitAccess();
  await page.loadWorkbenchAccess();
  const tap = { currentTarget: { dataset: { action: 'customers' } } };

  assert.ok(page.data.workbenchMenuItems.some(item => item.action === 'customers'));
  page.onWorkbenchMenuTap(tap);
  assert.equal(toasts.at(-1), '正在核对分享访问权限');
  assert.deepEqual(navigations, []);

  permission.resolve({ can_view: true, owners: ['designer-7'] });
  await loading;
  page.onWorkbenchMenuTap(tap);
  assert.deepEqual(navigations, ['/pages/sharevisits/sharevisits']);
});

test('本人分享权限在响应明确拒绝后才提示无权限', async () => {
  const permission = deferred();
  const { page, navigations, toasts } = loadPage({ shareContext: () => permission.promise });
  const loading = page.loadShareVisitAccess();
  await page.loadWorkbenchAccess();
  const tap = { currentTarget: { dataset: { action: 'customers' } } };

  page.onWorkbenchMenuTap(tap);
  assert.equal(toasts.at(-1), '正在核对分享访问权限');
  permission.resolve({ can_view: false, owners: [] });
  await loading;

  page.onWorkbenchMenuTap(tap);
  assert.equal(toasts.at(-1), '当前账号无分享访问权限');
  assert.deepEqual(navigations, []);
});

test('首次权限核对超时可以重新核对，服务恢复后能打开客户意向', async () => {
  let calls = 0;
  const { page, navigations, toasts } = loadPage({
    shareContext: async () => {
      if (++calls === 1) throw Object.assign(new Error('unavailable'), { statusCode: 503 });
      return { can_view: true, owners: ['designer-4'] };
    },
  });
  await page.loadShareVisitAccess();
  const tap = { currentTarget: { dataset: { action: 'customers' } } };

  await page.onWorkbenchMenuTap(tap);
  assert.equal(toasts.at(-1), '分享访问权限核对失败，正在重试');
  assert.equal(calls, 2);
  assert.deepEqual(navigations, []);

  page.onWorkbenchMenuTap(tap);
  assert.deepEqual(navigations, ['/pages/sharevisits/sharevisits']);
});

test('管理员登录在账号与服务网格的设置右侧并打开原登录入口', () => {
  const { page, navigations } = loadPage();
  assert.deepEqual(Array.from(page.data.serviceMenuItems.slice(-2), item => item.action), ['settings', 'adminLogin']);
  page.onAccountMenuTap({ currentTarget: { dataset: { action: 'adminLogin' } } });
  assert.match(navigations[0], /\/pages\/adminlogin\//);
  assert.doesNotMatch(fs.readFileSync(path.join(pageRoot, 'my.wxml'), 'utf8'), /class="admin-entry"/);
});

test('failed cold workbench access can be retried and a denied session shows no error or private entry', async () => {
  let result = 'timeout';
  const { page } = loadPage({ context: async () => {
    if (result === 'timeout') throw new Error('timeout');
    return { can_manage: result === 'allowed', owners: ['demo'] };
  } });
  await page.loadWorkbenchAccess();
  assert.equal(page.data.workbenchAccessError, true);
  assert.equal(page.data.showWorkbenchSection, false);
  result = 'allowed';
  await page.loadWorkbenchAccess();
  assert.equal(page.data.showWorkbenchSection, true);
  result = 'denied';
  await page.loadWorkbenchAccess();
  assert.equal(page.data.workbenchAccessError, false);
  assert.equal(page.data.showWorkbenchSection, false);
});
