'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { createRequire } = require('node:module');
const load = require('./load-page-mixin');
const root = path.join(__dirname, '../miniprogram');
const route = name => 'pages/' + (name.includes('/') ? name : name + '/' + name);
const read = (name, ext) => fs.readFileSync(path.join(root, route(name) + '.' + ext), 'utf8');
const settle = () => new Promise(resolve => setImmediate(resolve));
const both = ['shareAppMessage', 'shareTimeline'];
const privatePages = {
  nativereferences: {},
  projectcollections: {},
  projectpackageview: { pps: 'private-package' },
  teamcollection: { collection_id: 'team-root' },
};
const names = [...Object.keys(privatePages), 'aicost/reference', 'projectnotes', 'projectnoteview',
  'projectpackage', 'contentreader', 'collectionreader'];

for (const name of names) {
  test(name + ' 不依赖微信无法识别的页面分享配置', () => {
    const config = JSON.parse(read(name, 'json'));
    for (const key of ['enableShareAppMessage', 'enableShareTimeline']) {
      assert.equal(Object.hasOwn(config, key), false, key);
    }
  });
}

// 运行实际页面和全局分享包装器。只替代微信桥接和远端回执，避免把页面单独
// 调用 hideShareMenu 当作最终结果，漏掉授权后异步生成分享卡并重开菜单的情况。
async function runtime(t, name, overrides = {}) {
  const visible = new Set(both), shown = [], shares = [], entries = [], requests = [];
  const storage = {
    token: 'session', share_tracking_instance_v1: 'installation',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: '访问分析' },
  };
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    getPerformance: () => ({ now: () => 1000 }),
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }),
    // 对未指明菜单的调用只计好友，朋友圈必须有显式隐藏证据。
    hideShareMenu(options) { for (const menu of options?.menus || ['shareAppMessage']) visible.delete(menu); },
    showShareMenu(options) {
      shown.push(Array.from(options.menus));
      for (const menu of options.menus) visible.add(menu);
    },
    request: options => { requests.push(options); return { abort() {} }; },
  };
  const api = {
    resolveReaderOptions: async value => value,
    async request(endpoint, method, body) {
      if (endpoint === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: '访问分析' };
      if (endpoint === '/entry') {
        entries.push(body);
        return { entry_token: 'entry', session_id: 'session', account: 42, content_accessible: true,
          content_id: body.content_id, content_version: body.content_version, route_key: body.route_key };
      }
      if (endpoint === '/events/batch') return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) };
      if (endpoint === '/shares') {
        shares.push(body);
        return { share_id: 'card', share_token: 'token-' + body.channel, expires_at: new Date(Date.now() + 60000).toISOString() };
      }
      if (endpoint.startsWith('/contents/')) return { owner_id: 'owner', title: '作品', body: '正文', media: [] };
      throw Error(endpoint);
    },
  };
  const common = { wx, console, setTimeout, clearTimeout };
  const trackingFile = path.join(root, 'utils/tracking/index.js');
  const trackingRequire = createRequire(trackingFile);
  const tracking = load(trackingFile, {
    ...common, require: key => key === './api' ? api : trackingRequire(key),
  });
  await tracking.refreshConfig();
  tracking.getSDK().appShow({});
  const file = path.join(root, route(name) + '.js');
  const local = createRequire(file);
  let definition;
  const sandbox = {
    ...common, Page: value => { definition = value; },
    require(key) {
      if (key === './projectnotes-core') return load(local.resolve(key), sandbox);
      if (key.endsWith('/tracking/index')) return tracking;
      if (key.endsWith('/tracking/api')) return api;
      if (['phase3-api', 'project-collections-api', 'project-packages-api', 'project-member-api'].includes(path.basename(key))) return overrides;
      return local(key);
    },
  };
  load(file, sandbox);
  const page = {
    ...tracking.wrapPage(definition), route: route(name), data: structuredClone(definition.data),
    setData(patch, callback) { Object.assign(this.data, patch); callback?.call(this); },
  };
  t.after(() => page.onUnload());
  return { page, visible, shown, entries, shares, requests, tracking };
}

function assertNoSharing(h) {
  assert.equal(h.visible.size, 0);
  assert.deepEqual(h.shown, []);
  assert.deepEqual(structuredClone(h.page.onShareAppMessage({ from: 'menu' })), {});
  assert.deepEqual(structuredClone(h.page.onShareTimeline()), {});
  assert.deepEqual(h.shares, []);
}

async function assertBlocked(h, payload, channel = 'app_message') {
  const before = h.shares.length;
  const card = await h.tracking.prepareShare(h.page, payload, channel);
  assert.deepEqual(structuredClone(card), {});
  assert.equal(h.shares.length, before, '禁分享页面不能作为发起方或目标申请凭据');
}

test('参考价取价成功、返回页面后仍记录访问，始终不签发分享凭据或重新展示菜单', async t => {
  const h = await runtime(t, 'aicost/reference');
  const { page } = h;
  page.onLoad({ id: '987' });
  page.onShow();
  page.onReady();
  assertNoSharing(h);
  const master = { id: 'J02', name: '三层参考', footprintArea: 142, buildingArea: 380, floorCount: 3,
    foundationType: '桩基础', structureType: '框架结构', basementType: '全地下室',
    roofType: '坡屋顶', facadeStyle: '真石漆', windowStandard: '标准型' };
  h.requests[0].success({ statusCode: 200, data: { code: 0, data: {
    id: 987, name: '三层新中式', preview_url: 'first.jpg', budget_reference: { version: 6, master, rates: {} },
  } } });
  await settle();
  assert.equal(page.data.contentReady, true);
  assert.ok(h.entries.some(entry => entry.route_key === page.route));
  await assertBlocked(h, { path: '/pages/index/index' });
  await assertBlocked(h, { query: 'id=987' }, 'timeline');
  await page.retryTrackedSharing();
  assertNoSharing(h);
  page.onHide();
  page.onShow();
  await page.retryTrackedSharing();
  await settle();
  assertNoSharing(h);
  h.tracking.setConsent(false);
  await assertBlocked(h, { path: '/pages/index/index' });
  assertNoSharing(h);
});

for (const [name, options] of Object.entries(privatePages)) {
  test(name + ' 获准查看及返回页面后都不能分享', async t => {
    const empty = async () => ({ items: [] });
    const h = await runtime(t, name, {
      listNativeReferences: empty, listNativeReferenceCandidates: empty,
      workbenchContext: async () => ({ owners: ['owner'] }), listCollections: empty,
      getSharedProjectPackage: async () => ({ delivery: { delivery_id: 'package' } }),
      readTeamCollection: async id => ({ collection_id: id, title: '团队合集', folders: [] }),
    });
    assert.doesNotMatch(read(name, 'wxml'), /open-type\s*=\s*["']share["']/);
    h.page.onLoad(options);
    h.page.onShow();
    h.page.onReady();
    await settle();
    assert.equal(h.page.data.loading, false);
    assert.equal(h.page.data.error, '');
    assertNoSharing(h);
    h.page.onHide();
    h.page.onShow();
    await settle();
    assert.equal(h.page.data.error, '');
    assertNoSharing(h);
  });
}

test('项目笔记列表隐藏普通菜单，只有对应按钮能发送有效邀请和匹配当前草稿的固定版本', async t => {
  const h = await runtime(t, 'projectnotes', {
    workbenchAuthorization: async () => ({ allowed: true }),
    workbenchContext: async () => ({ owners: ['owner'] }),
    listProjectNoteProjects: async () => ({ items: [] }),
    mutationKey: () => 'key',
    createProjectInvitation: async () => ({ invitation_id: 'invite', invitation_token: 'member-token' }),
  });
  const { page } = h;
  page.onLoad({});
  await page.onShow();
  page.onReady();
  assert.equal(page.data.error, '');
  assert.equal(page.data.authorization.allowed, true);
  assertNoSharing(h);
  const button = kind => page.onShareAppMessage({ from: 'button', target: { dataset: { kind } } });
  const wxml = read('projectnotes', 'wxml');
  for (const kind of ['note-send', 'project-invitation']) {
    assert.match(wxml, new RegExp('<button[^>]*open-type="share"[^>]*data-kind="' + kind + '"'));
    assert.equal(button(kind).path, undefined);
  }
  const selectedProject = { project_id: 'project', name: '项目' };
  const note = { note_id: 'note', title: '方案', body: '正文', revision: 1 };
  page.setData({ selectedProject, note, noteSendReady: true,
    frozenVersion: { ...note, version_id: 'fixed', project_snapshot: selectedProject },
    activeShare: { version_id: 'fixed', share_token: 'note-token' } });
  await page.createProjectInvitation();
  assert.equal(button('project-invitation').path, '/pages/projectinvite/projectinvite?pni=member-token');
  assert.equal(button('note-send').path, '/pages/projectnoteview/projectnoteview?pns=note-token');
  assertNoSharing(h);
  page.setData({ note: { ...note, revision: 2 }, memberInvitationPath: '' });
  assert.equal(button('note-send').path, undefined);
  assert.equal(button('project-invitation').path, undefined);
});

test('私有笔记只有通过访问校验的分享链接可再次发给好友，重验被拒立即隐藏', async t => {
  let revoked = false;
  const h = await runtime(t, 'projectnoteview', {
    async getSharedProjectNote() {
      if (revoked) throw Object.assign(new Error('已撤回'), { statusCode: 403 });
      return { share: { share_id: 'share' }, version: { version_id: 'version', title: '方案', body: '正文', media: [] } };
    },
  });
  const { page } = h;
  page.onLoad({ pns: 'shared-note' });
  assertNoSharing(h);
  await page.onShow();
  page.onReady();
  assert.equal(page.data.error, '');
  assert.deepEqual(h.shown, [['shareAppMessage']]);
  assert.equal(page.onShareAppMessage().path, '/pages/projectnoteview/projectnoteview?pns=shared-note');
  assert.deepEqual(structuredClone(page.onShareTimeline()), {});
  page.onHide();
  revoked = true;
  await page.onShow();
  assert.ok(page.data.error);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.deepEqual(h.shown, [['shareAppMessage']]);
  assert.equal(h.visible.size, 0);
  assert.deepEqual(h.shares, []);
});

test('项目成员在目录查看固定版本不拥有转发权限', async t => {
  const h = await runtime(t, 'projectnoteview', {
    directory: async () => ({ versions: [{ version_id: 'version' }] }),
    version: async (project_id, version_id) => ({ project: { project_id }, version: { version_id, title: '方案', body: '正文', media: [] } }),
  });
  const { page } = h;
  page.onLoad({ project_id: 'project' });
  await page.onShow();
  page.onReady();
  assertNoSharing(h);
  await page.openMemberVersion({ currentTarget: { dataset: { id: 'version' } } });
  assert.equal(page.data.view.version.version_id, 'version');
  assertNoSharing(h);
});

test('资料包只在发布成功后向好友开放，离开后原凭据失效', async t => {
  const h = await runtime(t, 'projectpackage', {
    getProjectPackageProject: async () => ({ project: { name: '项目' } }),
    getProjectPackageHistory: async () => ({ deliveries: [] }),
    mutationKey: () => 'key',
    publishProjectPackage: async () => ({ delivery_id: 'delivery', package_token: 'package-token' }),
  });
  const { page } = h;
  page.onLoad({ project_id: 'project' });
  await page.onShow();
  page.onReady();
  assert.equal(page.data.error, '');
  assertNoSharing(h);
  page.setData({ step: 'preview', draft: { package_id: 'package', revision: 1 }, preview: { preview_signature: 'signature' } });
  await page.publishPackage();
  assert.deepEqual(h.shown, [['shareAppMessage']]);
  assert.equal(page.onShareAppMessage().path, '/pages/projectpackageview/projectpackageview?pps=package-token');
  assert.deepEqual(structuredClone(page.onShareTimeline()), {});
  page.onHide();
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(h.visible.size, 0);
  assert.deepEqual(h.shares, []);
});

for (const [name, options] of Object.entries({
  contentreader: { content_id: 'customer_work', content_version: '7' },
  collectionreader: { collection_id: 'copy-0001', collection_version: '2' },
})) {
  test(name + ' 两种转发均须等待内容与凭据就绪，关闭授权后菜单与分享卡一同失效', async t => {
    const h = await runtime(t, name, {
      readPublishedCollection: async (id, version) => ({ collection_id: id, version, title: '合集', items: [] }),
    });
    const { page } = h;
    page.onLoad(options);
    page.onShow();
    page.onReady();
    assertNoSharing(h);
    await settle();
    assert.equal(page.data.error, '');
    assert.equal(page.data.contentReady, true);
    assert.deepEqual(h.shown.at(-1), both);
    assert.deepEqual(h.shares.map(item => item.channel).sort(), ['app_message', 'timeline']);
    const expected = new URLSearchParams(options).toString();
    assert.equal(page.onShareAppMessage().path, '/' + page.route + '?' + expected + '&st=token-app_message');
    assert.equal(page.onShareTimeline().query, expected + '&st=token-timeline');
    await assertBlocked(h, { path: '/pages/aicost/reference?id=987' });
    h.tracking.setConsent(false);
    await settle();
    assert.equal(h.visible.size, 0);
    await assertBlocked(h, { path: '/pages/aicost/reference?id=987' });
    assert.equal(page.onShareAppMessage().path, undefined);
    assert.equal(page.onShareTimeline().query, undefined);
    assert.equal(h.shares.length, 2);
  });
}
