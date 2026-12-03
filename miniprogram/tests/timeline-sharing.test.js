'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const miniprogramRoot = path.join(__dirname, '../miniprogram');

function loadTracking(wx) {
  global.wx = wx;
  const modulePath = require.resolve('../miniprogram/utils/tracking/index');
  delete require.cache[modulePath];
  return require(modulePath);
}

const drain = async () => {
  for (let i = 0; i < 8; i++) await new Promise(resolve => setImmediate(resolve));
};

async function sharingRuntime({ enabled = true, declined = false, scene = 1001, deferShares = false, showShareMenu, request } = {}) {
  const pending = [];
  const shown = [];
  const menus = new Set();
  const notice = 'Public visit analytics';
  const storage = {
    share_tracking_instance_v1: 'test-installation',
    share_tracking_consent_choice_v1: { accepted: !declined, explicit: true, version: 'test', notice },
  };
  let nextShare = 0;
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync(key, value) { storage[key] = value; },
    removeStorageSync(key) { delete storage[key]; },
    getPerformance: () => ({ now: () => 1000 }),
    getLaunchOptionsSync: () => ({ scene }),
    showToast() {},
    showShareMenu(options) {
      shown.push(options.menus);
      options.menus.forEach(menu => menus.add(menu));
      showShareMenu?.(options);
    },
    hideShareMenu(options) {
      for (const menu of options?.menus || menus) menus.delete(menu);
    },
    request(options) {
      const pathname = new URL(options.url).pathname;
      const reply = data => queueMicrotask(() => options.success({ statusCode: 200, data: { code: 0, data } }));
      if (pathname.endsWith('/tracking/config')) return reply({ enabled, consent_version: 'test', privacy_notice: notice });
      if (pathname.endsWith('/tracking/entry')) {
        return reply({ entry_token: 'entry', session_id: 'session', content_accessible: true, content_version: 1 });
      }
      if (pathname.endsWith('/tracking/shares')) {
        const token = 'share_' + ++nextShare;
        const respond = () => reply({ share_id: token, share_token: token, expires_at: new Date(Date.now() + 60000).toISOString() });
        if (deferShares) pending.push(respond);
        else respond();
        return;
      }
      if (pathname.endsWith('/tracking/events/batch')) {
        return reply({ results: options.data.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) });
      }
      if (request) return request(options);
      throw new Error('Unexpected request ' + pathname);
    },
  };
  const adapter = loadTracking(wx);
  await adapter.refreshConfig();
  adapter.getSDK().appShow({});
  function mount(route, definition = {}, options = {}) {
    const page = {
      ...adapter.wrapPage(definition),
      route,
      data: { ...definition.data },
      setData(values, done) { Object.assign(this.data, values); done?.call(this); },
    };
    page.onLoad(options);
    const showResult = page.onShow();
    page.onReady();
    return { page, showResult };
  }
  return { wx, menus, shown, pending, mount };
}

function loadPage(name, wx = {}) {
  let definition;
  const dependency = new Proxy({}, {
    get: (_, key) => {
      if (key === 'resolveAssetPath' || key === 'normalizeCosUrl') return value => value;
      if (key === 'prepareShareCardImage' || key === 'prepareTimelineShareImage') return async value => value;
      if (key === 'prefetchShareCardImage') return () => {};
      return () => {};
    },
  });
  const sandbox = {
    exports: {},
    require: () => dependency,
    Page: value => { definition = value; },
    wx,
    console: { log() {}, warn() {}, error() {} },
    setTimeout,
    clearTimeout,
    Promise,
    Date,
    Math,
  };
  const source = fs.readFileSync(path.join(miniprogramRoot, `pages/${name}/${name}.js`), 'utf8');
  vm.runInNewContext(source, sandbox);
  return definition;
}

test.afterEach(() => {
  delete global.wx;
});

test('public menus open only after the corresponding cards are signed', async t => {
  const runtime = await sharingRuntime({ deferShares: true });
  const { page, showResult } = runtime.mount('pages/index/index', { onShow() { return 'shown'; } });
  t.after(() => page.onUnload());
  assert.equal(showResult, 'shown');
  await drain();
  assert.equal(runtime.pending.length, 2);
  assert.equal(runtime.menus.size, 0);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareTimeline().query, undefined);
  runtime.pending.splice(0).forEach(respond => respond());
  await drain();
  assert.deepEqual([...runtime.menus], ['shareAppMessage', 'shareTimeline']);
  assert.match(page.onShareAppMessage().path, /[?&]st=share_\d+$/);
  assert.match(page.onShareTimeline().query, /^st=share_\d+$/);
});

test('share menu stays closed for unread content and in Moments single-page mode', async t => {
  const unread = await sharingRuntime();
  const { page: article } = unread.mount('pages/contentreader/contentreader', { data: { contentReady: false } });
  await drain();
  assert.equal(unread.menus.size, 0);
  article.onUnload();
  const singlePage = await sharingRuntime({ scene: 1154 });
  const { page } = singlePage.mount('pages/index/index');
  t.after(() => page.onUnload());
  await drain();
  assert.equal(page.data.trackedTimelineReady, true);
  assert.equal(singlePage.menus.size, 0);
});

test('content readiness refreshes the menu only on the visible page', async t => {
  const runtime = await sharingRuntime();
  const { page } = runtime.mount('pages/index/index', { data: { contentReady: false } });
  t.after(() => page.onUnload());
  assert.equal(runtime.menus.size, 0);
  page.setData({ contentReady: true });
  await drain();
  assert.deepEqual([...runtime.menus], ['shareAppMessage', 'shareTimeline']);
  page.onHide();
  const showCount = runtime.shown.length;
  page.setData({ contentReady: false });
  page.setData({ contentReady: true });
  await drain();
  assert.equal(runtime.shown.length, showCount, '离开首页后异步完成不能改变其他页面菜单');
});

test('模板详情先打开好友菜单，等自己的方图就绪才打开朋友圈菜单', async t => {
  const runtime = await sharingRuntime();
  const route = 'pages/templatesquaredetails/templatesquaredetails';
  const { page } = runtime.mount(route, {
    data: { contentReady: false, timelineShareReady: false },
    getTimelineSharePayload() { return { title: '模板', query: 'id=21', imageUrl: '/tmp/moments-template.jpg' }; },
  }, { id: '21' });
  t.after(() => page.onUnload());
  assert.equal(runtime.menus.size, 0);
  page.setData({ contentReady: true, template: { id: 21 } });
  await drain();
  assert.deepEqual([...runtime.menus], ['shareAppMessage']);

  page.setData({ timelineShareReady: true });
  await drain();
  assert.deepEqual([...runtime.menus], ['shareAppMessage', 'shareTimeline']);
  assert.equal(page.onShareTimeline().imageUrl, '/tmp/moments-template.jpg');
  page.setData({ timelineShareReady: false });
  assert.deepEqual([...runtime.menus], ['shareAppMessage']);
});

test('灵感案例只有在详情可打开时显示转发，好友和朋友圈都保留原案例 ID', async t => {
  let request;
  const runtime = await sharingRuntime({ request: options => { request = options; } });
  const definition = loadPage('inspirationdetail', runtime.wx);
  const { page } = runtime.mount('pages/inspirationdetail/inspirationdetail', definition, { id: '17' });
  t.after(() => page.onUnload());
  assert.equal(request.url, 'https://api.jiadilingguang.com/api/v1/miniprogram/inspirations/17');
  assert.equal(runtime.menus.size, 0);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareTimeline().query, undefined);

  const image = 'https://static.example.com/inspiration.jpg';
  request.success({ statusCode: 200, data: { code: 0, data: { id: 17, title: '灵感案例', cover_image: image } } });
  await drain();
  assert.deepEqual([...runtime.menus], ['shareAppMessage', 'shareTimeline']);
  const friendShare = page.onShareAppMessage();
  assert.match(friendShare.path, /^\/pages\/inspirationdetail\/inspirationdetail\?id=17&st=share_\d+$/);
  assert.equal(friendShare.imageUrl, image);
  assert.match(page.onShareTimeline().query, /^id=17&st=share_\d+$/);
  assert.equal(page.onShareTimeline().imageUrl, image);

  await page.loadDetail(true);
  request.success({ statusCode: 404, data: { code: 404, msg: '灵感内容不存在' } });
  assert.equal(runtime.menus.size, 0);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareTimeline().query, undefined);
});

test('编辑和发布前的模板预览不提供好友或朋友圈转发，也不返回未发布的标题', () => {
  const menus = new Set(['shareAppMessage', 'shareTimeline']);
  const wx = {
    showShareMenu: options => options.menus.forEach(menu => menus.add(menu)),
    hideShareMenu: options => options.menus.forEach(menu => menus.delete(menu)),
  };
  const { wrapPage } = loadTracking(wx);
  const definition = loadPage('templatepreview', wx);
  const page = {
    ...wrapPage(definition),
    route: 'pages/templatepreview/templatepreview',
    data: { ...definition.data, title: '未发布模板' },
  };
  page.onShow();
  assert.equal(menus.size, 0);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareAppMessage().title, undefined);
  assert.equal(page.onShareTimeline().query, undefined);
});

test('share menu errors are logged and do not interrupt the page lifecycle', async t => {
  const warnings = [];
  const originalWarn = console.warn;
  console.warn = (...args) => warnings.push(args);
  try {
    const runtime = await sharingRuntime({
      showShareMenu(options) { options.fail({ errMsg: 'showShareMenu:fail' }); },
    });
    const { page, showResult } = runtime.mount('pages/index/index', { onShow() { return 'shown'; } });
    t.after(() => page.onUnload());
    assert.equal(showResult, 'shown');
    await drain();
    assert.ok(warnings.some(([message, route]) => message === '分享菜单开启失败' && route === 'pages/index/index'));
  } finally {
    console.warn = originalWarn;
  }
});

test('private pages without a business share callback do not expose a share path or menu', async () => {
  const runtime = await sharingRuntime();
  const privateRoutes = [
    'pages/ordermanagement/ordermanagement',
    'pages/wallet/wallet',
    'pages/real/real',
    'pages/report/questionnaire',
    'pages/report/preview',
    'pages/report/delivery',
    'pages/documentpreview/documentpreview',
    'pages/unknown/unknown',
  ];

  for (const route of privateRoutes) {
    const { page } = runtime.mount(route, {}, { id: 'private-id', order_no: 'private-order' });
    assert.equal(page.onShareAppMessage?.()?.path, undefined);
    assert.equal(page.onShareTimeline?.()?.query, undefined);
    page.onUnload();
  }

  assert.equal(runtime.menus.size, 0);
});

test('default public share excludes form state and custom Moments callbacks get an explicit empty query', async t => {
  const runtime = await sharingRuntime();
  const { page } = runtime.mount('pages/aicost/aicost', {}, { province: '浙江', city: '杭州', buildingArea: '320' });
  t.after(() => page.onUnload());
  await drain();
  const timeline = page.onShareTimeline();
  assert.equal(timeline.title, '甲第灵光 · AI建房助手');
  assert.match(timeline.query, /^st=share_\d+$/, '只带追踪令牌，避免微信沿用省市和建筑面积');
  assert.match(page.onShareAppMessage().path, /^\/pages\/aicost\/aicost\?st=share_\d+$/);

  const { page: invitation } = runtime.mount('pages/Invitefriends/Invitefriends', { onShareTimeline() { return { title: '邀请好友' }; } });
  assert.equal(invitation.onShareTimeline().query, '');
  invitation.onUnload();
});

test('public detail shares retain only the route inventory content identifier and the signed token', async () => {
  const runtime = await sharingRuntime();
  for (const [route, options, query] of [
    ['pages/aitooldetail/aitooldetail', { id: 'tool 1', order_no: 'private' }, 'id=tool%201'],
    ['pages/aitoolworkbench/aitoolworkbench', { id: '2', prompt: 'private' }, 'id=2'],
    ['pages/utilitytooldetail/utilitytooldetail', { id: '3', phone: 'private' }, 'id=3'],
    ['pages/designerhome/designerhome', { id: '4', phone: 'private' }, 'userId=4'],
  ]) {
    const { page } = runtime.mount(route, { data: { contentReady: true, loading: false, tool: { id: options.id } } }, options);
    await drain();
    const shareQuery = new URLSearchParams(page.onShareTimeline().query);
    const friend = new URL(page.onShareAppMessage().path, 'https://mini.example');
    assert.equal(friend.pathname, '/' + route);
    for (const parameters of [shareQuery, friend.searchParams]) {
      assert.match(parameters.get('st'), /^share_\d+$/);
      parameters.delete('st');
      assert.deepEqual([...parameters], [...new URLSearchParams(query)]);
    }
    page.onUnload();
  }
});

test('the generated image can share a public creation entry without exposing the private task number', () => {
  const definition = loadPage('generatedetails');
  const share = definition.getFriendSharePayload.call({
    data: { taskData: { taskKind: 'image', status: 'success', task_no: 'task 1', user_prompt: '一栋现代别墅' } },
    buildSharePath: definition.buildSharePath,
    buildShareTitle: definition.buildShareTitle,
    getCurrentShareSourceUrl: () => '/tmp/result.jpg',
  });

  const url = new URL(share.path, 'https://mini.example');
  assert.equal(url.pathname, '/pages/aigenerate/aigenerate');
  assert.deepEqual([...url.searchParams], [['prompt', '一栋现代别墅']]);
  assert.equal(share.imageUrl, '/tmp/result.jpg');
  assert.equal(definition.onShareTimeline, undefined);
});

test('invitation Moments share keeps the invite code', () => {
  const definition = loadPage('Invitefriends');
  const share = definition.onShareTimeline.call({
    data: {
      inviteCode: 'ABC123',
      userInfo: { nickname: '小甲' },
      shareImageUrl: '/tmp/invite.jpg',
      posterImageUrl: '',
    },
  });

  assert.equal(share.query, 'invite_code=ABC123');
  assert.equal(share.imageUrl, '/tmp/invite.jpg');
});

test('invitation poster gives an actionable Moments choice', () => {
  const calls = [];
  const definition = loadPage('Invitefriends', {
    showShareImageMenu: options => calls.push(options),
  });
  const page = {
    data: { posterImageUrl: '/tmp/invite.jpg', inviteCode: 'ABC123' },
    setData(values) { Object.assign(this.data, values); },
  };

  definition.onSharePoster.call(page);

  assert.equal(calls.length, 1);
  assert.equal(calls[0].path, '/tmp/invite.jpg');
  assert.equal(calls[0].entrancePath, '/pages/index/index?invite_code=ABC123');
  const template = fs.readFileSync(path.join(miniprogramRoot, 'pages/Invitefriends/Invitefriends.wxml'), 'utf8');
  assert.match(template, /发送给好友或分享到朋友圈/);
  assert.match(template, /选择好友或朋友圈/);
});

test('My Plans opens the public template when sharing a published plan', () => {
  const navigations = [];
  const definition = loadPage('myplan', { navigateTo: options => navigations.push(options.url) });
  const page = {
    onViewPlan: definition.onViewPlan,
    getAllPlans: () => [{ id: 1, status: 'draft' }, { id: 2, status: 'published', publicShareId: 2 }],
  };
  definition.onSharePlan.call(page, { currentTarget: { dataset: { id: '1' } } });
  definition.onSharePlan.call(page, { currentTarget: { dataset: { id: '2' } } });
  assert.deepEqual(navigations, ['/pages/templatesquaredetails/templatesquaredetails?id=2']);
  assert.equal(definition.onShareTimeline, undefined);
});

test('私人预算只打开发布后的公开快照，私有结果页没有分享菜单和路径', async () => {
  const navigations = [];
  const definition = loadPage('aicostresult', {
    navigateTo: options => navigations.push(options.url),
  });
  const page = {
    data: { shareReportId: 'public-snapshot', sharePreparing: false },
    reportSnapshot: { id: 'private-result' },
    setData(values) { Object.assign(this.data, values); },
  };
  await definition.onPrepareShareReport.call(page);
  assert.deepEqual(navigations, ['/pages/aicostshare/aicostshare?report_id=public-snapshot']);
  assert.equal(definition.onShareAppMessage.call(page).path, undefined);
  assert.equal(definition.onShareTimeline.call(page).query, undefined);
});

test('disabled or declined analytics keeps public content readable without either native share entry', async () => {
  for (const options of [{ enabled: false }, { declined: true }]) {
    const runtime = await sharingRuntime(options);
    const { page } = runtime.mount('pages/index/index', { data: { contentReady: true } });
    await drain();
    assert.equal(page.data.contentReady, true);
    assert.equal(runtime.menus.size, 0);
    assert.deepEqual(Object.keys(page.onShareAppMessage()), []);
    assert.deepEqual(Object.keys(page.onShareTimeline()), []);
    page.onUnload();
  }
});
