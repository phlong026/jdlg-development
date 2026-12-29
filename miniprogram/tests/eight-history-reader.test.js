'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { load, mount, settle } = require('./eight-history-runtime');
const { buildContentPresentation } = require('../miniprogram/utils/content-presentation');

function runtime() {
  const storage = { token: 'reader', userInfo: { id: 101 }, share_tracking_instance_v1: 'instance',
    share_tracking_consent_choice_v1: { accepted: true, explicit: true, version: 'v1', notice: 'notice' } };
  const requests = [], navigations = [];
  const wx = {
    getStorageSync: key => storage[key] || '', setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; }, request: request => requests.push(request),
    navigateTo: request => navigations.push(request.url), hideShareMenu() {}, showToast() {},
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }), createVideoContext: () => ({ pause() {} }),
  };
  return { storage, requests, navigations, wx };
}

const signer = {
  generateRequestParams: (token, body, path) => ({ token, path }),
  paramsToHeaders: params => params,
};
const profile = id => ({ id, nickname: '客户' + id, avatar: 'https://example.test/a.jpg' });
const reply = id => ({ statusCode: 200, data: { code: 0, data: profile(id) } });

test('旧版图文在缺图后补回媒体仍保留顺序、标题和独立视频占位', () => {
  const layout = '<p>图纸原稿</p><img data-media-id="asset-0001"><p>报价说明</p>' +
    '<jd-video data-media-id="video-0002"></jd-video><p>附注</p>';
  const note = { title: '图纸说明', presentation: 'article', body_format: 'article_v2',
    body: JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容内容' }] }) };
  const media = { media_id: 'asset-0001', kind: 'image', url: 'https://example.test/image', width: 640, height: 480 };
  const join = view => view.blocks.map(b => b.kind === 'image' ? b.url : b.html).join('');
  for (const prefix of ['reader', 'private-note']) {
    const show = assets => buildContentPresentation(note, assets, { windowWidth: 375, windowHeight: 800 }, { prefix });
    const missing = show([]);
    assert.match(join(missing), /图纸原稿.*素材加载失败.*报价说明.*视频加载失败.*附注/);
    const fixed = show([media]);
    assert.equal(fixed.title, note.title);
    assert.match(join(fixed), /图纸原稿.*https:\/\/example\.test\/image.*报价说明.*视频加载失败.*附注/);
    assert.doesNotMatch(join(fixed), /素材加载失败|兼容内容/);
    assert.equal(join(missing), join(show([])), 'reloading must not mutate or cache the prior view');
  }
});

test('私密卡后台旧会话返回未授权后，新账号仍需独立确认才能显示', () => {
  const { wx, storage, requests, navigations } = runtime();
  const { wrapProfileAccess } = load('utils/profile-access.js', { wx }, { './parameter': signer });
  const loads = [];
  const page = mount(wrapProfileAccess({
    data: { media: [] },
    onLoad(options) { loads.push([options.pns, storage.userInfo.id]); },
  }));
  page.route = 'pages/projectnoteview/projectnoteview';
  page.onLoad({ pns: 'fixed' });
  page.onShow();
  page.onReady();
  assert.equal(requests.length, 1);
  page.onHide();
  storage.token = 'next';
  page.onShow();
  assert.deepEqual(requests.map(req => req.header.token), ['reader', 'next']);
  requests[0].success({ statusCode: 401, data: { code: 401 } });
  page.onProfileAccessGranted({ detail: { token: 'next', profile: profile(101), optimistic: true } });
  assert.equal(page.data.__profileAccessMounted, false);
  assert.equal(storage.token, 'next');
  assert.deepEqual(navigations, []);
  assert.deepEqual(loads, []);
  requests[1].success(reply(202));
  assert.equal(page.data.__profileAccessMounted, true);
  assert.deepEqual(loads, [['fixed', 202]]);
  assert.equal(page.__privateNoteIdentity.userID, 202);
});

test('无令牌的匿名检查中止上一轮资料核验，迟到资料不能触发授权', async () => {
  const { wx, storage, requests } = runtime();
  const events = [];
  let guard;
  load('components/login-guard/login-guard.js', { wx, Component(definition) {
    guard = mount({ data: definition.data, ...definition.methods,
      selectComponent: () => null, triggerEvent: name => events.push(name) });
  } }, {
    '../../utils/parameter': signer, '../../utils/deviceFingerprint': { getCachedDeviceFingerprint: () => 'device' },
    '../../utils/tracking/index': {},
  });
  const pending = guard.check({});
  assert.equal(requests.length, 1);
  delete storage.token;
  assert.equal(await guard.check({ anonymous: true }), false);
  assert.equal(guard.data.visible, false);
  // Reusing the same token must not revive the earlier request.
  storage.token = 'reader';
  requests[0].success(reply(303));
  assert.equal(await pending, false);
  assert.equal(storage.userInfo.id, 101);
  assert.deepEqual(events, []);
  delete storage.token;
  assert.equal(await guard.check({ anonymous: false }), false);
  assert.deepEqual(events, ['gated']);
  assert.equal(guard.data.visible, true);
  storage.token = 'new';
  const current = guard.check({});
  requests[1].success(reply(202));
  assert.equal(await current, true);
  assert.deepEqual(events, ['gated', 'authenticated']);
  assert.equal(storage.userInfo.id, 202);
  assert.equal(guard.data.visible, false);
});

test('固定版本分享在前台重试成功后，隐藏前的有效回执不能替换新链接', async () => {
  const { wx, storage, navigations } = runtime();
  const project = { project_id: 'project-one' };
  const version = { version_id: 'version-one', note_id: 'note-one', media: [] };
  const calls = [];
  const api = {
    workbenchAuthorization: async () => ({ allowed: true, status: 'active' }),
    getProjectNoteProject: async () => ({ project, notes: [], versions: [version] }),
    listProjectJoinRequests: async () => ({ items: [] }),
    mutationKey: () => 'share-' + calls.length,
    createProjectNoteShare: (...args) => new Promise(resolve => calls.push({ args, resolve })),
  };
  let page;
  load('pages/projectnotes/projectnotes-core.js', { wx, Page: definition => { page = mount(definition); } }, {
    '../../utils/phase3-api': api, '../../utils/ai-stream': {},
    '../../utils/gallery-strip': load('utils/gallery-strip.js', { wx, setInterval, clearInterval }),
  });
  Object.assign(page, { _visible: true, _loaded: true, _epoch: 1, _token: storage.token });
  page.setData({ pageView: 'version', selectedProject: project, frozenVersion: version, loading: false });
  const old = page.createProjectNoteShare();
  page.onHide();
  await page.onShow();
  const current = page.createProjectNoteShare();
  assert.equal(calls.length, 2);
  assert.deepEqual(calls[1].args, calls[0].args);
  assert.equal(calls[1].args[0], version.version_id);
  assert.equal(calls[1].args[3], 'fixed');
  calls[1].resolve({ share_id: 'current', version_id: version.version_id, share_token: 'new-link' });
  await current;
  calls[0].resolve({ share_id: 'stale', version_id: version.version_id, share_token: 'prior-link' });
  await old;
  assert.equal(page.data.busy, false);
  assert.equal(page.data.activeShare.share_id, 'current');
  assert.deepEqual(navigations, ['/pages/projectnoteview/projectnoteview?pns=new-link']);
  const cache = storage.project_note_share_tokens_v1;
  assert.deepEqual(Object.keys(cache), ['current']);
  assert.equal(cache.current.token, 'new-link');
});

test('前台复核失败后切换同一视频新版本，旧封面和旧凭据均不能开放新菜单', async t => {
  const { wx } = runtime();
  const route = 'pages/contentreader/contentreader';
  const entry = version => ({ content_id: 'video_one', content_version: String(version) });
  const downloads = [], menus = [], shares = [], reads = [];
  wx.downloadFile = request => downloads.push(request);
  wx.showShareMenu = request => menus.push(Array.from(request.menus));
  wx.getPerformance = () => ({ now: () => 1000 });
  const api = {
    ORIGIN: 'https://example.test', ROOT: '/tracking',
    resolveReaderOptions: async options => options, mediaURL: url => url,
    async request(url, method, body) {
      if (url === '/config') return { enabled: true, consent_version: 'v1', privacy_notice: 'notice' };
      if (url === '/entry') return {
        entry_token: 'entry', session_id: 'session', account: 42, route_key: route,
        content_id: body.content_id, content_version: body.content_version, content_accessible: true,
        expires_at: new Date(Date.now() + 3600000).toISOString(),
      };
      if (url === '/shares') return new Promise(resolve => shares.push({ ...body, resolve }));
      if (url === '/events/batch') return { results: body.events.map(e => ({ event_id: e.event_id, status: 'accepted' })) };
      if (url.startsWith('/contents/video_one/versions/')) {
        const version = Number(url.split('/').at(-1));
        reads.push(version);
        if (reads.length === 2) throw Object.assign(new Error('离线'), { networkError: true });
        return { content_id: 'video_one', version, title: '视频' + version, presentation: 'video',
          media: [{ kind: 'video', media_id: 'video-source', url: 'https://example.test/one.mp4' }] };
      }
      throw new Error('Unexpected fixture request ' + url);
    },
  };
  const adapter = load('utils/tracking/index.js', { wx, setInterval: () => 1 }, { './api': api });
  let page;
  load(route + '.js', { wx, Page: definition => { page = mount(adapter.wrapPage(definition)); } }, {
    '../../utils/tracking/index': adapter, '../../utils/tracking/api': api,
    '../../utils/protected-media': { resolveProtectedMediaURL: async url => url },
    '../../utils/note-reader-actions': {}, '../../utils/note-interactions': {}, '../../utils/phase3-api': {},
  });
  page.route = route;
  await adapter.refreshConfig();
  adapter.getSDK().appShow({});
  t.after(() => page.onUnload());
  const finishCover = async (index, name) => {
    downloads[index].success({ statusCode: 200, tempFilePath: 'wxfile://' + name });
    await settle();
  };
  const issue = async version => {
    const selected = shares.filter(s => s.content_version === version);
    assert.deepEqual(selected.map(s => s.channel).sort(), ['app_message', 'timeline']);
    for (const s of selected) s.resolve({
      share_id: version + '-' + s.channel, share_token: 'proof-' + version + '-' + s.channel,
      expires_at: new Date(Date.now() + 60000).toISOString(),
    });
    await settle();
  };
  page.onLoad(entry(1));
  page.onShow();
  page.onReady();
  await settle();
  assert.equal(downloads.length, 1);
  page.onHide();
  page.onShow();
  await settle();
  assert.equal(page.data.videoShareUnavailable, true);
  assert.match(page.data.error, /网络/);
  await page.retryVideoShareCover();
  await settle();
  await finishCover(1, 'retry-chat');
  assert.equal(downloads.length, 3);
  assert.deepEqual(menus, []);
  page.acceptExternalEntry(entry(2));
  await settle();
  assert.deepEqual(reads, [1, 1, 1, 2]);
  assert.equal(downloads.length, 4);
  await finishCover(0, 'obsolete-chat');
  await finishCover(2, 'obsolete-timeline');
  await issue(1);
  assert.equal(page.data.videoSharePreparing, true);
  assert.equal(page.onShareAppMessage().path, undefined);
  assert.equal(page.onShareTimeline().query, undefined);
  assert.deepEqual(menus, []);
  await finishCover(3, 'new-chat');
  await finishCover(4, 'new-timeline');
  assert.deepEqual(menus, []);
  await issue(2);
  assert.deepEqual(menus.at(-1), ['shareAppMessage', 'shareTimeline']);
  const friend = page.onShareAppMessage(), timeline = page.onShareTimeline();
  assert.equal(friend.imageUrl, 'wxfile://new-chat');
  assert.equal(timeline.imageUrl, 'wxfile://new-timeline');
  assert.match(friend.path, /content_version=2&st=proof-2-app_message/);
  assert.match(timeline.query, /content_version=2&st=proof-2-timeline/);
});
