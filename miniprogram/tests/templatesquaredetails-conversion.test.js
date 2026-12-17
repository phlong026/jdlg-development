const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { test } = require('node:test');
const vm = require('node:vm');

const root = path.resolve(__dirname, '..');
const wxml = fs.readFileSync(path.join(root, 'miniprogram/pages/templatesquaredetails/templatesquaredetails.wxml'), 'utf8');

// 契约测试：详情页最强的两个转化动作（收藏、手机号授权）必须接入可确认的链路。
for (const extension of ['ts', 'js']) {
  const source = fs.readFileSync(path.join(root, `miniprogram/pages/templatesquaredetails/templatesquaredetails.${extension}`), 'utf8');
  const onLike = source.slice(source.indexOf('onLike()'), source.indexOf('onDesignerTap()'));

  test(`${extension}: 收藏走 /favorites（会产生服务端收藏回执），不再调用 /like`, () => {
    assert.ok(onLike.length > 0, '找到 onLike');
    assert.match(onLike, /toggleFavorite\)?\(\s*['"]template['"]/);
    assert.doesNotMatch(onLike, /\/like/);
  });

  test(`${extension}: 手机号授权按钮绑定的方法在页面中有定义`, () => {
    const bound = /bindgetphonenumber="(\w+)"/.exec(wxml);
    assert.ok(bound, 'wxml 里有手机号授权按钮');
    assert.match(source, new RegExp(`\\b${bound[1]}\\s*\\(`));
    assert.match(source, /verifyEnterpriseWechatPhoneCode\s*\(/);
    assert.match(source, /\/user\/ai\/wecom\/verify-phone/);
  });
}

function mountTemplate(importTemplate, requestViews) {
  const writes = [], reads = [], toasts = [], navigations = [], modals = [];
  const storage = { token: "session-a", userInfo: { id: 15 } };
  const favoriteApi = {
    toggleFavorite(...args) {
      return new Promise((resolve, reject) => writes.push({ args, resolve, reject }));
    },
    fetchFavoriteStatus(...args) {
      return new Promise((resolve, reject) => reads.push({ args, resolve, reject }));
    },
  };
  const modules = {
    '../../utils/content-moderation-message': require('../miniprogram/utils/content-moderation-message'),
    '../../utils/asset': { resolveAssetPath: value => value },
    '../../utils/deviceFingerprint': { getCachedDeviceFingerprint: () => 'test-device' },
    '../../utils/parameter': { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) },
    '../../utils/favoriteApi': favoriteApi,
    '../../utils/phase3-api': { request: importTemplate },
  };
  let page;
  const source = fs.readFileSync(path.join(root, 'miniprogram/pages/templatesquaredetails/templatesquaredetails.js'), 'utf8');
  vm.runInNewContext(source, {
    exports: {},
    require: name => modules[name] || {},
    Page: options => { page = options; },
    wx: { getStorageSync: key => storage[key], showToast: opts => toasts.push(opts.title), showModal: opts => modals.push(opts), navigateTo: opts => navigations.push(opts.url), request: requestViews },
  });
  Object.assign(page.data, { templateId: 15, token: 'session-a', likeCount: 2, template: { like_count: 2 } });
  page.setData = patch => Object.assign(page.data, patch);
  return { page, writes, reads, toasts, navigations, modals, storage };
}

test('template favorite flips immediately, suppresses repeated taps and restores state on an unsuccessful write', async () => {
  const { page, writes, reads, toasts } = mountTemplate();
  const pending = page.onLike();
  assert.equal(page.data.isLiked, true);
  assert.equal(page.data.likeCount, 3);
  assert.equal(page.data.favoriteLoading, true);
  await page.onLike();
  assert.equal(writes.length, 1);
  writes[0].reject(new Error('写入超时'));
  await new Promise(setImmediate);
  assert.equal(page.data.isLiked, false);
  reads[0].resolve({ favorited: false });
  await pending;
  assert.equal(page.data.likeCount, 2);
  assert.equal(page.data.favoriteLoading, false);
  assert.deepEqual(toasts, ['写入超时']);
});

test('stale template favorite status cannot replace the latest write', async () => {
  const { page, writes, reads } = mountTemplate();
  const reading = page.loadLikedState();
  assert.deepEqual(reads[0].args, ['template', 15]);
  const writing = page.onLike();
  writes[0].resolve({ favorited: true });
  await writing;
  reads[0].resolve({ favorited: false });
  await reading;
  assert.equal(page.data.isLiked, true);
  assert.equal(page.data.likeCount, 3);
});


test('template note action stays visible to guests and account changes', () => {
  const button = wxml.match(/<button[^>]*bindtap="saveTemplateNote"[^>]*>/)?.[0];
  assert.ok(button);
  assert.doesNotMatch(button, /wx:if|hidden=/);
});

test('guests can log in from the visible template note action', async () => {
  const { page, storage, modals, navigations } = mountTemplate(() => assert.fail('guest cannot import'));
  page.data.contentReady = true;
  delete storage.token;
  await page.saveTemplateNote();
  assert.match(modals[0].title, /登录/);
  assert.match(modals[0].content, /模板广场/);
  assert.doesNotMatch(modals[0].content, /自己发布/);
  modals[0].success({ confirm: true });
  assert.deepEqual(navigations, ['/pages/login/login']);
});

test('the template note action explains unavailable sources and workspace access without opening a draft', async () => {
  for (const [statusCode, message] of [[404, '该模板不可存为图文笔记'], [403, '没有保存个人图文笔记的权限']]) {
    let calls = 0;
    const { page, modals, navigations } = mountTemplate(async () => {
      calls++;
      throw Object.assign(new Error(message), { statusCode });
    });
    Object.assign(page.data, { contentReady: true, template: { creator_user_id: 77 } });
    await page.saveTemplateNote();
    assert.equal(calls, 1);
    assert.match(modals[0].content, statusCode === 404 ? /下架|不可用/ : /权限/);
    assert.deepEqual(navigations, []);
    assert.equal(page.data.savingTemplateNote, false);
  }
});

test('another author’s public template opens one editable note and ignores a late account response', async () => {
  let finish, requests = [];
  const { page, navigations, storage } = mountTemplate((...args) => {
    requests.push(args);
    return new Promise(resolve => { finish = resolve; });
  });
  delete storage.userInfo; // The authenticated account may have no local profile cache.
  Object.assign(page.data, { contentReady: true, template: { creator_user_id: 77 } });
  const save = page.saveTemplateNote();
  await page.saveTemplateNote();
  assert.equal(requests.length, 1);
  assert.equal(requests[0][0], '/api/v1/miniprogram/workbench/contents/from-template');
  assert.equal(requests[0][2].template_id, 15);
  finish({ content_id: 'draft-one' });
  await save;
  assert.equal(navigations[0], '/pages/contentedit/contentedit?id=draft-one');
  const pending = page.saveTemplateNote();
  storage.token = 'session-b';
  finish({ content_id: 'previous-account-draft' });
  await pending;
  assert.equal(navigations.length, 1);
});

test('explicit like updates only the independent count and retains a known zero', async () => {
  const { page, writes } = mountTemplate(async (path, method, body) => {
    assert.match(path, /\/templates\/15\/explicit-like$/);
    assert.equal(method, 'POST');
    assert.equal(body.liked, false);
    return { explicit_liked: false, explicit_like_count: 0 };
  });
  Object.assign(page.data, { contentReady: true, explicitLiked: true, explicitLikeCount: 1, isLiked: true, favoriteCount: 3 });
  await page.toggleTemplateExplicitLike();
  assert.equal(page.data.explicitLiked, false);
  assert.equal(page.data.explicitLikeCount, 0);
  assert.equal(page.data.isLiked, true);
  assert.equal(page.data.favoriteCount, 3);
  assert.equal(writes.length, 0);
  assert.match(wxml, /近30天浏览/);
});


test('template browse count loads separately and distinguishes real zero, failure and a late old template', () => {
  const requests = [];
  const { page } = mountTemplate(undefined, opts => requests.push(opts));
  page.loadTemplateRecentViews(15);
  assert.match(requests[0].url, /\/templates\/15\/views$/);
  requests[0].success({ statusCode: 200, data: { code: 0, data: { view_count_30d: 0 } } });
  assert.equal(page.data.recentViewCount, 0);
  page.loadTemplateRecentViews(15);
  requests[1].fail();
  assert.equal(page.data.recentViewCount, null);
  page.loadTemplateRecentViews(15);
  page.data.templateId = 16;
  page.loadTemplateRecentViews(16);
  requests[2].success({ statusCode: 200, data: { code: 0, data: { view_count_30d: 199 } } });
  requests[3].success({ statusCode: 200, data: { code: 0, data: { view_count_30d: 2 } } });
  assert.equal(page.data.recentViewCount, 2);
});

test('template comment rejection shows a safe prompt and keeps the draft', async () => {
  for (const [statusCode, message] of [
    [422, '内容含违规信息，请修改后重试'],
    [503, '内容审核暂不可用，请稍后重试'],
    [0, '评论结果未确认，请先刷新核对'],
  ]) {
    const draft = '评论草稿';
    const { page, toasts } = mountTemplate(undefined, request => {
      assert.equal(request.timeout, 30000);
      assert.equal(request.method, 'POST');
      assert.match(request.url, /templates\/15\/comments$/);
      assert.equal(request.data.content, draft);
      if (!statusCode) return request.fail({ errMsg: 'request:fail timeout' });
      request.success({ statusCode, data: { code: statusCode, msg: 'provider details' } });
    });
    Object.assign(page.data, { commentDraft: draft, commentHasText: true });
    await page.submitComment();
    assert.deepEqual(toasts, [message]);
    assert.equal(page.data.commentDraft, draft);
    assert.equal(page.data.commentSubmitting, false);
  }
});
