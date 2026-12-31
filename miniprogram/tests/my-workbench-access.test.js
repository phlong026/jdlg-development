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
  authorization = async () => ({ allowed: true, status: 'active', organization_name: '示例机构', expires_text: '2027.11.23' }),
  context = async () => ({ can_manage: true, owners: ['designer-7'] }),
  crmAccess = async () => ({ allowed: false }),
  teamAccess = async () => ({ allowed: false }),
  organizationAccess,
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
      if (id.endsWith('/avatar-review')) return require('../miniprogram/utils/avatar-review');
      if (id.endsWith('/phase3-api')) return {
        workbenchAuthorization: authorization,
        workbenchContext: context,
        mySharesContext: shareContext,
        getDesignerCRMAccess: crmAccess,
        getTeamCRMAccess: teamAccess,
        getOrganizationControlAccess: organizationAccess,
      };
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
  assert.equal(explicitlyGranted.page.data.workbenchSectionTitle, '设计师工作台');
  assert.equal(explicitlyGranted.page.data.workbenchMenuItems.some(item => item.action === 'designerHome'), false);
});

test('工作台授权不会授予 AI 视频资格，认证完成后使用独立入口', async () => {
  const harness = loadPage();
  await harness.page.loadWorkbenchAccess();

  assert.deepEqual(Array.from(harness.page.data.workbenchMenuItems, item => item.action), [
    'myProjects', 'contentWorkbench', 'customers',
  ]);
  const pendingAI = harness.page.data.workbenchMenuItems.find(item => item.action === 'aiVideoStudio');
  assert.equal(pendingAI, undefined);
  assert.equal(harness.page.data.isApprovedDesigner, false);
  harness.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'aiVideoStudio' } } });
  assert.deepEqual(harness.navigations, []);
  assert.equal(harness.toasts.at(-1), '仅已认证设计师可用');

  harness.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  harness.page.refreshWorkbenchMenuItems();
  const approvedAI = harness.page.data.workbenchMenuItems.find(item => item.action === 'aiVideoStudio');
  assert.equal(approvedAI, undefined);
  assert.equal(harness.page.data.isApprovedDesigner, true);
  harness.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'aiVideoStudio' } } });
  assert.deepEqual(harness.navigations, ['/pages/aivideostudio/index']);
});

test('账号切换后旧请求不能把前一个账号的工作台重新显示', async () => {
  const first = deferred();
  let callCount = 0;
  const harness = loadPage({
    authorization: () => {
      callCount += 1;
      if (callCount === 1) return first.promise;
      throw Object.assign(new Error('forbidden'), { statusCode: 403 });
    },
  });
  const pending = harness.page.loadWorkbenchAccess();
  harness.setToken('account-b');
  const second = harness.page.loadWorkbenchAccess();
  first.resolve({ allowed: true, status: 'active' });
  await pending;
  assert.equal(harness.page.data.showWorkbenchSection, false);
  await second;
  assert.equal(harness.page.data.showWorkbenchSection, false);
});

test('同账号授权复核开始立即收起入口，复核拒绝后保持关闭', async () => {
  const next = deferred();
  const harness = loadPage({ context: () => next.promise });
  harness.page.setData({ hasContentWorkbenchAccess: true, showWorkbenchSection: true });
  const pending = harness.page.loadWorkbenchAccess();
  assert.equal(harness.page.data.showWorkbenchSection, false, '复核等待期间不可继续使用旧授权');
  next.resolve({ can_manage: false, owners: [] });
  await pending;
  assert.equal(harness.page.data.showWorkbenchSection, false, '服务端明确拒绝后及时收起');
});

test('同账号授权复核网络失败时不可继续使用上次权限', async () => {
  const harness = loadPage({ context: async () => { throw new Error('offline'); } });
  harness.page.setData({ hasContentWorkbenchAccess: true, showWorkbenchSection: true });
  await harness.page.loadWorkbenchAccess();
  assert.equal(harness.page.data.showWorkbenchSection, false);
  assert.equal(harness.page.data.hasContentWorkbenchAccess, false);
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
  assert.equal(viewer.page.data.commonMenuItems.some(item => item.action === 'shareVisits'), false);
  viewer.page.onProjectMenuTap({ currentTarget: { dataset: { action: 'shareVisits' } } });
  assert.deepEqual(viewer.navigations, []);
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

test('工作台区块按权限隐藏，普通功能保留在其他分区', () => {
  const wxml = fs.readFileSync(path.join(pageRoot, 'my.wxml'), 'utf8');
  const source = fs.readFileSync(path.join(pageRoot, 'my.ts'), 'utf8');
  assert.match(wxml, /wx:if="\{\{showWorkbenchSection\}\}"/);
  assert.match(wxml, /\{\{workbenchSectionTitle\}\}/);
  assert.match(wxml, /bindtap="onWorkbenchMenuTap"/);
  assert.match(source, /action: 'customers'/);
  assert.doesNotMatch(wxml, /class="share-visit-entry"/);
  assert.match(source, /buildCommonMenuItems[\s\S]+action: 'project'/);
  assert.doesNotMatch(source.split('function buildWorkbenchMenuItems')[0], /customerManagement/);
  assert.doesNotMatch(source, /action: 'contentWorkbench'[^\n]+available: hasLoginToken/);
});


test('未获客户管理权限时工作台仍是三项一行，普通视频笔记仍可从内容页到达', async () => {
  const designer = loadPage();
  designer.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  await designer.page.loadWorkbenchAccess();
  assert.deepEqual(Array.from(designer.page.data.workbenchMenuItems, item => item.action), [
    'myProjects', 'contentWorkbench', 'customers',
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
  // 客户意向同时要求工作台授权与分享访问权限：先给出已授权的工作台，再看分享权限的重试。
  await page.loadWorkbenchAccess();
  const tap = { currentTarget: { dataset: { action: 'customers' } } };

  await page.onWorkbenchMenuTap(tap);
  assert.equal(toasts.at(-1), '分享访问权限核对失败，正在重试');
  assert.equal(calls, 2);
  assert.deepEqual(navigations, []);

  page.onWorkbenchMenuTap(tap);
  assert.deepEqual(navigations, ['/pages/sharevisits/sharevisits']);
});

test('管理员登录在账号与服务网格底部并打开原登录入口', () => {
  const { page, navigations } = loadPage();
  assert.deepEqual(Array.from(page.data.serviceMenuItems.slice(-2), item => item.action), ['settings', 'adminLogin']);
  page.onAccountMenuTap({ currentTarget: { dataset: { action: 'adminLogin' } } });
  assert.match(navigations[0], /\/pages\/adminlogin\//);
  assert.doesNotMatch(fs.readFileSync(path.join(pageRoot, 'my.wxml'), 'utf8'), /class="admin-entry"/);
});

test('failed cold workbench access can be retried and a session without the workbench service shows no private entry', async () => {
  let result = 'timeout';
  const { page } = loadPage({ context: async () => {
    if (result === 'timeout') throw new Error('timeout');
    return { can_manage: result === 'allowed', owners: ['demo'] };
  } });
  await page.loadWorkbenchAccess();
  // 核对没完成时不沿用任何旧权限：入口收起，授权卡片上说明原因并可重新检查。
  assert.equal(page.data.hasContentWorkbenchAccess, false);
  assert.equal(page.data.showWorkbenchSection, false);
  assert.equal(page.data.workbenchAuthorizationError, 'timeout');
  result = 'allowed';
  await page.loadWorkbenchAccess();
  assert.equal(page.data.showWorkbenchSection, true);
  assert.equal(page.data.workbenchAuthorizationError, '');
  result = 'denied';
  await page.loadWorkbenchAccess();
  assert.equal(page.data.hasContentWorkbenchAccess, false);
  assert.equal(page.data.showWorkbenchSection, false);
  assert.match(page.data.workbenchAuthorizationError, /暂未开通/);
});


test('旧认证用户未重新授权时无工作台入口，AI 视频仍按自己的资格独立进入', async () => {
  const harness = loadPage({ authorization: async () => ({ allowed: false, status: 'unauthorized', title: '设计师工作台未授权' }) });
  harness.page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
  await harness.page.loadWorkbenchAccess();
  assert.equal(harness.page.data.isApprovedDesigner, true);
  assert.equal(harness.page.data.hasContentWorkbenchAccess, false);
  assert.equal(harness.page.data.workbenchMenuItems.length, 0);
  harness.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'aiVideoStudio' } } });
  // 这条线的 AI 视频独立入口直接进生成页。
  assert.deepEqual(harness.navigations, ['/pages/aivideostudio/index']);
});

test('有效机构授权允许未认证用户进入工作台，认证标签和 AI 视频不会被提升', async () => {
  const harness = loadPage();
  await harness.page.loadWorkbenchAccess();
  assert.equal(harness.page.data.hasContentWorkbenchAccess, true);
  assert.equal(harness.page.data.isApprovedDesigner, false);
  assert.equal(harness.page.data.certStatus, '');
  harness.page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'aiVideoStudio' } } });
  assert.deepEqual(harness.navigations, []);
});

for (const status of ['unauthorized', 'not_started', 'expired', 'organization_disabled', 'member_disabled', 'account_banned']) {
  test('授权状态 ' + status + ' 不请求工作台数据且清除旧入口', async () => {
    let contextCalls = 0;
    const harness = loadPage({ authorization: async () => ({ allowed: false, status }), context: async () => { contextCalls++; return { can_manage: true, owners: ['designer-7'] }; } });
    harness.page.setData({ hasContentWorkbenchAccess: true, showWorkbenchSection: true });
    await harness.page.loadWorkbenchAccess();
    assert.equal(contextCalls, 0);
    assert.equal(harness.page.data.hasContentWorkbenchAccess, false);
    assert.equal(harness.page.data.workbenchAuthorization.status, status);
  });
}

test('首次显示与同一前台期间合并授权查询，离开后旧授权不能触发工作台及素材请求', async () => {
  const authorization = [], shares = [];
  let contexts = 0;
  const { page, switchStoredAccount } = loadPage({
    authorization: () => { const d = deferred(); authorization.push(d); return d.promise; },
    context: async () => { contexts++; return { can_manage: true, owners: ['owner'] }; },
    shareContext: () => { const d = deferred(); shares.push(d); return d.promise; },
  });
  for (const key of ['hideShareMaterials', 'loadStones', 'loadTaskHistory', 'loadUserProfile', 'loadCertificationStatus']) page[key] = () => {};
  page.onLoad();
  page.onShow();
  page.onShow();
  assert.deepEqual([authorization.length, shares.length], [1, 1]);
  page.onHide();
  authorization[0].resolve({ allowed: true });
  shares[0].resolve({ can_view: true, owners: ['owner'] });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(contexts, 0);
  assert.equal(page.data.hasShareVisitAccess, false);
  page.onShow();
  switchStoredAccount('account-b');
  page.onShow();
  assert.deepEqual([authorization.length, shares.length], [3, 3]);
  authorization[1].resolve({ allowed: true });
  authorization[2].resolve({ allowed: false });
  shares[2].resolve({ can_view: false });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(contexts, 0);
  assert.equal(page.data.showWorkbenchSection, false);
});

const crmTap = { currentTarget: { dataset: { action: 'customerManagement' } } };
const hasCRM = page => page.data.workbenchMenuItems.some(item => item.action === 'customerManagement');

test('有效工作台和服务端设计师授权共同开放原生客户管理，原客户意向仍可用', async () => {
  let calls = 0;
  const { page, navigations } = loadPage({
    crmAccess: async () => { calls++; return { allowed: true }; },
    shareContext: async () => ({ can_view: true, owners: ['designer-7'] }),
  });
  await Promise.all([page.loadWorkbenchAccess(), page.loadShareVisitAccess()]);
  assert.equal(calls, 1);
  assert.deepEqual(Array.from(page.data.workbenchMenuItems, item => item.label), [
    '我的项目', '内容创作', '客户意向', '客户管理',
  ]);
  assert.equal(page.data.serviceMenuItems.some(item => item.action === 'customerManagement'), false);
  page.onAccountMenuTap(crmTap);
  assert.deepEqual(navigations, []);
  page.onWorkbenchMenuTap(crmTap);
  page.onWorkbenchMenuTap({ currentTarget: { dataset: { action: 'customers' } } });
  assert.deepEqual(navigations, ['/pages/designercrm/customers/customers', '/pages/sharevisits/sharevisits']);
});

test('仅本地认证、服务端拒绝、无效授权和核验失败都不能打开客户管理，其他工作台功能保持可用', async () => {
  for (const crmAccess of [
    null, async () => ({ allowed: false }), async () => ({ allowed: 'true' }),
    async () => { throw Object.assign(new Error('offline'), { statusCode: 503 }); },
  ]) {
    const { page, navigations } = loadPage({ crmAccess });
    page.setData({ certStatus: 'approved', certType: 'designer', certIdentityType: '设计师' });
    await page.loadWorkbenchAccess();
    assert.equal(page.data.hasContentWorkbenchAccess, true);
    assert.equal(hasCRM(page), false);
    page.onWorkbenchMenuTap(crmTap);
    assert.deepEqual(navigations, []);
  }
});

test('换号和同账号复核期间收起客户管理，旧授权响应不能跨账号显示', async () => {
  const delayed = deferred();
  let calls = 0;
  const harness = loadPage({ crmAccess: async () => {
    if (++calls === 1) return { allowed: true };
    if (calls === 2) return delayed.promise;
    return { allowed: false };
  } });
  const { page, navigations } = harness;
  await page.loadWorkbenchAccess();
  assert.ok(hasCRM(page));
  harness.switchStoredAccount('account-b');
  page.onWorkbenchMenuTap(crmTap);
  assert.deepEqual(navigations, []);
  harness.setToken('account-a');
  const refreshing = page.loadWorkbenchAccess();
  assert.equal(hasCRM(page), false);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(calls, 2);
  harness.setToken('account-b');
  await page.loadWorkbenchAccess();
  delayed.resolve({ allowed: true });
  await refreshing;
  page.refreshWorkbenchMenuItems();
  assert.equal(hasCRM(page), false);
  page.onWorkbenchMenuTap(crmTap);
  assert.deepEqual(navigations, []);
});

test('工作台未授权或已退出不发起设计师客户权限核验', async () => {
  let calls = 0;
  const harness = loadPage({
    authorization: async () => ({ allowed: false, status: 'expired' }),
    crmAccess: async () => { calls++; return { allowed: true }; },
  });
  await harness.page.loadWorkbenchAccess();
  harness.page.onWorkbenchMenuTap(crmTap);
  harness.setToken('');
  await harness.page.loadWorkbenchAccess();
  assert.equal(calls, 0);
  assert.equal(hasCRM(harness.page), false);
  assert.deepEqual(harness.navigations, []);
});

test('返回我的页时复核客户授权，撤销权限或退出后不再显示旧客户入口', async () => {
  let allowed = true;
  const harness = loadPage({ crmAccess: async () => ({ allowed }) });
  const { page } = harness;
  for (const method of ['loadTaskHistory', 'loadUserProfile', 'loadCertificationStatus', 'loadStones']) {
    page[method] = () => {};
  }
  page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(hasCRM(page));
  allowed = false;
  page.onShow();
  assert.equal(hasCRM(page), false);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(hasCRM(page), false);
  assert.equal(page.data.hasContentWorkbenchAccess, true);
  allowed = true;
  page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(hasCRM(page));
  harness.switchStoredAccount('');
  page.onShow();
  assert.equal(page.data.hasDesignerCRMAccess, false);
  assert.equal(hasCRM(page), false);
  assert.equal(page.data.serviceMenuItems.some(item => item.action === 'customerManagement'), false);
});

const teamGrant = { allowed: true, organizationId: 8, organizationName: '南湖设计院', role: 'boss', version: 1, permissions: ['view'] };
test('YJ005/013 机构负责人独立获权，不依赖顾问、认证与内容创作，四个入口直达管理视图', async () => {
  const { page, navigations } = loadPage({ authorization: async () => ({ allowed: false }), teamAccess: async () => teamGrant });
  await page.loadWorkbenchAccess();
  assert.equal(page.data.showWorkbenchSection, true);
  assert.equal(page.data.hasContentWorkbenchAccess, false);
  assert.equal(page.data.workbenchSectionTitle, '机构工作台');
  assert.deepEqual(Array.from(page.data.workbenchMenuItems, i => i.label), ['客户意向','客户管理','待分配','经营概览']);
  for (const item of page.data.workbenchMenuItems) page.onWorkbenchMenuTap({ currentTarget: {dataset: item} });
  assert.deepEqual(navigations.map(u => u.split('?')[1]), ['view=intents','view=customers','view=customers&queue=unassigned','view=overview']);
  assert.ok(navigations.every(u => u.startsWith('/pages/designercrm/team/team?')));
  page.onWorkbenchMenuTap({ currentTarget: {dataset: {action:'contentWorkbench'}} });
  assert.equal(navigations.length,4);
});
test('YJ006/014 主管兼设计师保持原工作台，换号、撤权和旧请求均不能重开管理入口', async () => {
  const pending = deferred(); let n=0;
  const {page,navigations,setToken} = loadPage({crmAccess:async()=>({allowed:true}), teamAccess:async()=>++n===1?{...teamGrant,role:'supervisor',groupId:'1'}:n===2?pending.promise:{allowed:false}});
  await page.loadWorkbenchAccess();
  assert.equal(page.data.teamRole,'supervisor');
  assert.deepEqual(Array.from(page.data.workbenchMenuItems, x=>x.label),['我的项目','内容创作','客户意向','客户管理','机构客户意向','机构客户管理','待分配','经营概览']);
  page.onWorkbenchMenuTap(crmTap); assert.match(navigations[0],/customers\/customers/);
  const res = page.loadWorkbenchAccess();
  assert.equal(page.data.teamRole,'');
  setToken('B'); await page.loadWorkbenchAccess(); pending.resolve(teamGrant);await res;
  assert.equal(page.data.teamRole,'');
  page.onWorkbenchMenuTap({currentTarget:{dataset:{action:'overview'}}});
  assert.equal(navigations.length,1);
});

test('统一机构能力接口一次决定组织、团队、工作台和个人 CRM 四类入口', async () => {
  let legacyTeamCalls = 0;
  let legacyCRMCalls = 0;
  const { page, navigations } = loadPage({
    organizationAccess: async () => ({
      allowed: true,
      capabilities: {
        organization: {
          allowed: true,
          organization_id: 8,
          organization_name: '南湖设计院',
          role: 'supervisor',
          group_id: 3,
          permissions: ['view', 'assign'],
        },
        team: true,
        workbench: true,
        designer_crm: true,
      },
    }),
    teamAccess: async () => { legacyTeamCalls += 1; return { allowed: false }; },
    crmAccess: async () => { legacyCRMCalls += 1; return { allowed: false }; },
  });

  await page.loadWorkbenchAccess();

  assert.equal(legacyTeamCalls, 0);
  assert.equal(legacyCRMCalls, 0);
  assert.equal(page.data.teamRole, 'supervisor');
  assert.equal(page.data.teamOrg, '南湖设计院');
  assert.equal(page.data.hasContentWorkbenchAccess, true);
  assert.equal(page.data.hasDesignerCRMAccess, true);
  assert.deepEqual(Array.from(page.data.workbenchMenuItems, item => item.label), [
    '我的项目', '内容创作', '客户意向', '客户管理',
    '机构客户意向', '机构客户管理', '待分配', '经营概览',
  ]);
  page.onWorkbenchMenuTap(crmTap);
  assert.deepEqual(navigations, ['/pages/designercrm/customers/customers']);
});

test('个人 CRM 独立获权时即使没有内容工作台和团队任命也显示客户管理', async () => {
  const { page, navigations } = loadPage({
    organizationAccess: async () => ({
      allowed: false,
      capabilities: {
        organization: { allowed: false, organization_name: '南湖设计院', role: '', permissions: [] },
        team: false,
        workbench: false,
        designer_crm: true,
      },
    }),
  });

  await page.loadWorkbenchAccess();

  assert.equal(page.data.hasContentWorkbenchAccess, false);
  assert.equal(page.data.teamRole, '');
  assert.equal(page.data.hasDesignerCRMAccess, true);
  assert.equal(page.data.showWorkbenchSection, true);
  assert.deepEqual(Array.from(page.data.workbenchMenuItems, item => item.action), ['customerManagement']);
  page.onWorkbenchMenuTap(crmTap);
  assert.deepEqual(navigations, ['/pages/designercrm/customers/customers']);
});

test('统一机构能力加载失败时清空四类缓存入口并允许重新检查', async () => {
  const harness = loadPage({
    organizationAccess: async () => { throw Object.assign(new Error('offline'), { statusCode: 503 }); },
  });
  harness.page.setData({
    teamRole: 'boss',
    teamOrg: '旧机构',
    hasContentWorkbenchAccess: true,
    hasDesignerCRMAccess: true,
    showWorkbenchSection: true,
  });
  harness.page.refreshWorkbenchMenuItems();
  assert.ok(harness.page.data.workbenchMenuItems.some(item => item.action === 'customerManagement'));

  await harness.page.loadWorkbenchAccess();

  assert.equal(harness.page.data.teamRole, '');
  assert.equal(harness.page.data.hasContentWorkbenchAccess, false);
  assert.equal(harness.page.data.hasDesignerCRMAccess, false);
  assert.equal(harness.page.data.showWorkbenchSection, false);
  assert.equal(harness.page.data.workbenchMenuItems.length, 0);
  assert.equal(harness.page.data.workbenchAccessLoading, false);
  assert.match(harness.page.data.workbenchAuthorizationError, /offline/);
});

test('统一机构能力旧账号迟到响应不能恢复已切换账号的入口', async () => {
  const first = deferred();
  const second = deferred();
  let calls = 0;
  const harness = loadPage({ organizationAccess: () => (++calls === 1 ? first.promise : second.promise) });

  const oldRequest = harness.page.loadWorkbenchAccess();
  harness.setToken('account-b');
  const newRequest = harness.page.loadWorkbenchAccess();
  first.resolve({
    allowed: true,
    capabilities: {
      organization: { allowed: true, organization_name: '旧机构', role: 'boss', permissions: ['view'] },
      team: true,
      workbench: true,
      designer_crm: true,
    },
  });
  await oldRequest;
  second.resolve({
    allowed: false,
    capabilities: { organization: {}, team: false, workbench: false, designer_crm: false },
  });
  await newRequest;

  assert.equal(harness.page.data.teamRole, '');
  assert.equal(harness.page.data.hasContentWorkbenchAccess, false);
  assert.equal(harness.page.data.hasDesignerCRMAccess, false);
  assert.equal(harness.page.data.showWorkbenchSection, false);
});

test('机构管理称谓使用机构负责人和本组主管，内部 boss 编码保持不变', () => {
  const wxml = fs.readFileSync(path.join(pageRoot, 'my.wxml'), 'utf8');
  assert.match(wxml, /teamRole === 'boss' \? '机构负责人' : '本组主管'/);
  assert.doesNotMatch(wxml, /设计主管/);
  assert.match(wxml, /teamRole === 'boss' \? '全机构' : teamRole \? '本组'/);
});

test('V041 纯管理及兼任从更多进入机构管理，作品发布仍独立验证', async () => {
  for (const dual of [false,true]) {
    const h = loadPage({organizationAccess:async()=>({capabilities:{
      organization:{allowed:true,organization_management:true,role:'boss',organization_id:7,permissions:['view','organization_manage']},
      team:true,workbench:dual,designer_crm:dual,
    }})});
    if(dual) h.page.setData({certStatus:'approved',certType:'designer',certIdentityType:'设计师'});
    await h.page.loadWorkbenchAccess();
    assert.equal(h.page.data.canManageOrganization,true);
    h.page.onWorkbenchMore();
    assert.equal(h.page.data.orgMoreOpen,true);
    assert.equal(h.page.data.hasContentWorkbenchAccess,dual);
    await h.page.onOrganizationManage();
    assert.deepEqual(h.navigations,['/pages/organization/manage?view=home']);
    assert.equal(h.page.data.orgMoreOpen,false);
  }
});

test('V042 主管、普通设计师、业主和已离任人员无法用旧菜单进入组织管理',async()=>{
  for(const [role,allowed,manager] of [['supervisor',true,true],['member',false,false],['',false,false],['boss',false,true],['boss',true,false]]) {
    const h=loadPage({organizationAccess:async()=>({capabilities:{team:allowed,organization:{allowed,role,organization_id:1,group_id:1,organization_management:manager,permissions:['view']}}})});
    await h.page.loadWorkbenchAccess();
    assert.equal(h.page.data.canManageOrganization,false);
    h.page.onWorkbenchMore();
    await h.page.onOrganizationManage();
    assert.equal(h.page.data.orgMoreOpen,false);
    assert.equal(h.navigations.length,0);
  }
});

test('V061 点击机构入口重新核权，回包前换号不得跳转',async()=>{
  const wait=deferred();let count=0;
  const grant={capabilities:{team:true,organization:{allowed:true,role:'boss',organization_id:1,organization_management:true,permissions:['view']}}};
  const h=loadPage({organizationAccess:async()=>++count===1?grant:wait.promise});
  await h.page.loadWorkbenchAccess();
  h.page.onWorkbenchMore();
  const pending=h.page.onOrganizationManage();
  h.switchStoredAccount('other');
  wait.resolve(grant);
  await pending;
  assert.equal(h.navigations.length,0);
});

test('V041 团队 CRM 不可用时纯管理者保留四格布局，仅允许办理机构事务，底部取消键避开原导航',async()=>{
  const h=loadPage({organizationAccess:async()=>({capabilities:{
    organization:{allowed:true,organization_management:true,role:'boss',organization_id:7,permissions:['view','organization_manage']},
    team:false,workbench:false,designer_crm:false,
  }})});
  await h.page.loadWorkbenchAccess();
  assert.equal(h.page.data.teamRole,'');
  assert.equal(h.page.data.workbenchSectionTitle,'机构工作台');
  assert.deepEqual(Array.from(h.page.data.workbenchMenuItems,x=>x.label),['客户意向','客户管理','待分配','经营概览']);
  for (const item of h.page.data.workbenchMenuItems) {
    assert.equal(item.available,false);
    h.page.onWorkbenchMenuTap({currentTarget:{dataset:item}});
  }
  assert.equal(h.navigations.length,0);
  h.page.onWorkbenchMore();await h.page.onOrganizationManage();
  assert.deepEqual(h.navigations,['/pages/organization/manage?view=home']);
  const scss=fs.readFileSync(path.join(pageRoot,'my.scss'),'utf8');
  assert.match(scss,/\.org-more-panel\s*\{[^}]*bottom:\s*calc\(106rpx \+ env\(safe-area-inset-bottom\)\)/);
});
