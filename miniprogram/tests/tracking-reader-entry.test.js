'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

// Exercise the real reader, SDK adapter, core, routes, and option resolver
// together. Core-only tests cannot detect a reader rehydrating a cleared st.
const root = path.join(__dirname, '../miniprogram');
const route = 'pages/contentreader/contentreader';
const notice = '可选访问分析；可随时撤回，不影响阅读。';
const sceneA = 'a'.repeat(32);
const settle = () => new Promise(resolve => setImmediate(resolve));
const untilReady = async (page, tries = 20) => { for (let i = 0; i < tries && !page.data.contentReady; i++) await settle(); };
const direct = { content_id: 'content_one', content_version: '1', st: 'original_share' };

function runtime({ failEntryOnce = false, omitReceiptOnce = false, failShares = false, failRequiredEventOnce = false, failRequiredEntryStatus = 0, failConfigUntilRecovery = false, initialToken = '', accepted = false, declined = false, deferScene = false, deferConfig = false, deferAccountEntry = false, deferReaderRender = false, profileGate = false, requiresLogin = false, presentation = 'article', customerActions = false, manager = false, alreadyFavorite = false, team = false, contentStatus = () => 200, readerConfirmation = null, deferReaderRead = false } = {}) {
  let pageDefinition, appDefinition, currentPage, networkListener, configRecovered = !failConfigUntilRecovery, mono = 1000, randomByte = 7;
  let disconnected = false, clockStart;
  const storage = accepted ? { share_tracking_consent_v1: { version: 'v1' } } : {};
  if(initialToken){storage.token=initialToken;storage.userInfo={id:42,token:initialToken,nickname:'客户',avatar:'https://cdn.example/avatar.png'};}
  const reads = [], directReads = [], pendingReaderReads = [];
  let profileReads = 0;
  const navigations = [], navigationRequests = [], favorites = [];
  const entries = [], events = [], eventRequests = [], shares = [], pendingScenes = [], pendingConfigs = [], pendingAccountEntries = [], pendingReaderRenders = [], modals = [], shownMenus = [];
  const configuration = { enabled: true, consent_version: 'v1', privacy_notice: notice };
  if(accepted) storage.share_tracking_consent_choice_v1={accepted:true,explicit:true,version:'v1',notice};
  if(declined) storage.share_tracking_consent_choice_v1={accepted:false,explicit:true,version:'v1',notice};
  const ok = (request, data) => request.success({ statusCode: 200, data: { code: 0, data } });
  const sceneResult = { route_key: route, content_id: 'content_one', content_version: 1, share_token: 'original_share' };
  const wx = {
    getPerformance: () => ({ now: () => mono }),
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    getRandomValues: ({ success }) => success({ randomValues: new Uint8Array(24).fill(randomByte++).buffer }),
    getWindowInfo: () => ({ windowWidth: 400, windowHeight: 800 }),
    showModal: options => modals.push(options),
    navigateTo: options => { navigations.push(options.url); navigationRequests.push(options); },
    navigateBack() {},
    showToast() {},
    ...(customerActions ? { nextTick: callback => queueMicrotask(callback) } : {}),
    showShareMenu: options => shownMenus.push(options),
    hideShareMenu() {},
    onNetworkStatusChange(listener) { networkListener = listener; },
    ...(presentation === 'video' ? { downloadFile(request) {
      assert.match(request.url, /\/contents\/content_one\/versions\/1\/share-cover\?format=(chat-cover|timeline-cover)&defer=1$/);
      const format = request.url.split('format=')[1].split('&')[0];
      request.success({ statusCode: 200, tempFilePath: 'wxfile://' + format + '.jpg' });
    } } : {}),
    request(request) {
      if (request.url.endsWith('/api/v1/miniprogram/profile')) {
        profileReads++;
        return request.success({ statusCode: 200, data: { code: 0, data: { id: 42, nickname: '客户', avatar: 'https://cdn.example/avatar.png' } } });
      }
      const suffix = request.url.split('/api/v1/miniprogram/tracking')[1];
      if (suffix === '/config') {
        if (!configRecovered) return request.success({ statusCode: 503, data: { code: 503 } });
        if (deferConfig) pendingConfigs.push(request);
        else ok(request, configuration);
        return;
      }
      if (suffix === '/share-entry') {
        if (deferScene) pendingScenes.push(request);
        else ok(request, sceneResult);
        return;
      }
      if (suffix === '/entry') {
        entries.push({ ...request.data, request_account: request.header.token || '' });
        if (disconnected || failEntryOnce && entries.length === 1) return request.fail({ errMsg: 'offline' });
        if (failRequiredEntryStatus && request.data.consent_version === 'workbench_view_v1') return request.success({ statusCode: failRequiredEntryStatus, data: { code: failRequiredEntryStatus } });
        const receipt = {
          entry_token: 'credential_' + entries.length, session_id: 'session_' + entries.length,
          route_key: request.data.route_key, content_id: request.data.content_id,
          collection_id: request.data.collection_id, collection_version: request.data.collection_version,
          content_accessible: true, content_version: request.data.content_version || 1, account: request.header.token ? 42 : 0,
          share_id: request.data.share_token ? 'share:' + request.data.share_token : undefined
        };
        if (deferAccountEntry && request.header.token) { pendingAccountEntries.push(overrides => ok(request, {...receipt, ...overrides})); return; }
        return ok(request, receipt);
      }
      if (suffix === '/shares') {
        shares.push({ ...request.data });
        if (typeof failShares === 'function' ? failShares() : failShares) return request.success({statusCode: 503, data: {code: 503}});
        return ok(request, { share_id: 'new-share', share_token: 'outgoing_token' });
      }
      if (suffix === '/events/batch') {
        eventRequests.push(JSON.parse(JSON.stringify(request.data)));
        if (omitReceiptOnce && eventRequests.length === 1) return ok(request, { results: [] });
        if (failRequiredEventOnce && eventRequests.length === 1) return request.fail({ errMsg: 'offline' });
        events.push(...request.data.events);
        return ok(request, { results: request.data.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) });
      }
      if (suffix.startsWith('/project-collections/')) {
        reads.push(suffix);
        if (requiresLogin && !request.header.token) return request.success({ statusCode: 401, data: { code: 401, data: { requires_login: true } } });
        return ok(request, { content_id: 'content_one', version: 1, title: '合集作品', body: '合集正文', media: [], requires_login: requiresLogin });
      }
      if (suffix.endsWith('/interactions/favorite')) {
        favorites.push({suffix, account: request.header.token, active: request.data.active});
        return ok(request, {active: request.data.active, count: 1});
      }
      if (suffix.includes('/interactions?')) return ok(request, {favorited: !!request.header.token && alreadyFavorite, favorite_count: alreadyFavorite ? 1 : 0, comments: []});
      if (suffix.startsWith('/contents/')) {
        const [, contentID, version] = /^\/contents\/([^/]+)\/versions\/(\d+)$/.exec(suffix) || [];
        if (contentID) directReads.push({ contentID, version: Number(version), token: request.header.token || '' });
        if (requiresLogin && !request.header.token) return request.success({ statusCode: 401, data: { code: 401, data: { requires_login: true } }, header: { 'X-Content-Requires-Login': '1' } });
        const status=contentStatus();
        const kind = presentation === 'gallery' ? 'image' : 'video';
        const media = presentation === 'article' ? [] : [{ kind, media_id: 'source_asset', url: 'https://media.example.test/work.' + (kind === 'image' ? 'jpg' : 'mp4') }];
        const reply = () => status!==200 ? request.success({statusCode:status,data:{code:status}}) : ok(request, { owner_id: 'owner-fixture', title: request.data.title || '可读内容', body: '可读正文', presentation, media, requires_login: requiresLogin,
          ...(readerConfirmation && contentID ? { content_id: contentID, version: Number(version), ...readerConfirmation } : {}) });
        if (deferReaderRead && contentID) { pendingReaderReads.push(reply); return; }
        return reply();
      }
      throw new Error('Unexpected request ' + suffix);
    }
  };
  const apiSandbox = { module: { exports: {} }, wx, Promise,
    require: () => ({ generateRequestParams: token => ({ token }), paramsToHeaders: params => params }) };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/tracking/api.js'), 'utf8'), apiSandbox);
  const api = apiSandbox.module.exports;
  const teamAPI={
    async readTeamCollectionContent(_root,_folder,id,version) {
      return {content_id:id,version,requires_login:true,title:'私有笔记标题',body:'只给同事阅读',type:'article'};
    },
    teamItemPath: (root,folder,id,version) => '/workbench/project-collections/'+root+'/team/folders/'+folder+'/items/'+id+'/versions/'+version,
    async request(path,method) {
      assert.match(path,/\/workbench\/project-collections\/.+\/team\/folders\/.+\/versions\/0\/interactions/);
      assert.equal(method,'GET');
      return {like_count:4,favorite_count:2,comment_count:1,comments:[]};
    },
  };
  const interactions = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/note-interactions.js'), 'utf8'), {
    module: interactions, wx, require: name => name==='./project-collections-api' ? teamAPI : api,
  });
  const sandbox = {
    module: { exports: {} }, wx, Math, Promise, Uint8Array, setTimeout, clearTimeout, setInterval: () => 1,
    Date: class extends Date { static now() { return clockStart == null ? Date.now() : clockStart + mono - 1000; } },
    require: name => name === './api' ? api : require(path.join(root, 'utils/tracking', name.slice(2))),
    Page: definition => { pageDefinition = definition; },
    App: definition => { appDefinition = definition; },
    getCurrentPages: () => currentPage ? [currentPage] : []
  };
  if (profileGate) {
    const profileSandbox = { ...sandbox, module: { exports: {} }, exports: {},
      require: name => name.endsWith('profile-validation')
        ? require(path.join(root, 'components/nickname-guard/profile-validation.js'))
        : ({ generateRequestParams: () => ({}), paramsToHeaders: () => ({}) }) };
    vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/profile-access.js'), 'utf8'), profileSandbox);
    profileSandbox.module.exports.install();
    sandbox.Page = profileSandbox.Page;
    sandbox.App = profileSandbox.App;
  }
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/tracking/index.js'), 'utf8'), sandbox);
  const adapter = sandbox.module.exports;
  adapter.install(); sandbox.App({}); appDefinition.onShow({});
  vm.runInNewContext(fs.readFileSync(path.join(root, route + '.js'), 'utf8'), {
    Page: sandbox.Page, exports: {}, wx, Date, Math, Promise, setTimeout, clearTimeout,
    require: name => name.endsWith('/tracking/index') ? adapter
      : name.endsWith('/tracking/api') ? api
      : name.endsWith('/note-interactions') ? interactions.exports
      : name.endsWith('/project-collections-api') && team ? teamAPI
      : name.endsWith('/phase3-api') ? {
        WORKBENCH: '/api/v1/miniprogram/workbench',
        workbenchContext: async () => ({enabled: manager, can_manage: manager, owners: manager ? ['owner-fixture'] : []}),
        request: async requestPath => {
          reads.push(requestPath);
          const kind = presentation === 'gallery' ? 'image' : 'video';
          return { title: '管理固定版', body: '只读正文', presentation,
            media: presentation === 'article' ? [] : [{ kind, media_id: 'source_asset', url: 'https://media.example.test/work.' + (kind === 'image' ? 'jpg' : 'mp4') }] };
        }
      }
      : name.endsWith('/shareImage') ? require(path.join(root, 'utils/shareImage'))
      : name.endsWith('/content-presentation') ? require(path.join(root, 'utils/content-presentation'))
      : require(path.join(root, 'utils/tracking/video'))
  });
  const page = {
    ...pageDefinition, route, data: JSON.parse(JSON.stringify(pageDefinition.data)),
    setData(value, callback) {
      Object.assign(this.data, value);
      if (!callback) return;
      if (deferReaderRender && value.contentReady === true) pendingReaderRenders.push(() => callback.call(this));
      else callback.call(this);
    }
  };
  currentPage = page;
  return {
    adapter, page, entries, events, eventRequests, shares, reads, storage, modals, pendingScenes, pendingConfigs, shownMenus, navigations, navigationRequests, favorites, directReads,
    profileReads: () => profileReads,
    releaseReaderRead() { assert.ok(pendingReaderReads.length, 'a reader GET is in flight'); pendingReaderReads.shift()(); },
    advance(ms) { mono += ms; },
    startClock(timestamp, offline) { clockStart = timestamp; disconnected = offline; },
    async launch() { appDefinition.onLaunch({}); await settle(); },
    releaseAccountEntry(overrides) { assert.ok(pendingAccountEntries.length, 'the original signed /entry is in flight'); pendingAccountEntries.shift()(overrides); },
    finishReaderRender() { assert.ok(pendingReaderRenders.length, 'the reader render callback is pending'); pendingReaderRenders.shift()(); },
    // 阅读器就绪流程会重发 /config，解析全部待定请求
    resolveConfig() { while (pendingConfigs.length) ok(pendingConfigs.shift(), configuration); },
    async mount(options = direct) { page.onLoad({ ...options }); page.onShow(); page.onReady(); await settle(); },
    resolveScene(index = 0, value = sceneResult) { ok(pendingScenes[index], value); },
    grant() { assert.equal(adapter.setConsent(true), true); },
    withdraw() { adapter.setConsent(false); },
    hide() { page.onHide(); },
    async show() { page.onShow(); await settle(); },
    async switchAccount() { storage.token = 'different-account'; adapter.getSDK().tick(); await settle(); },
    async restoreNetwork() { configRecovered = true; disconnected = false; if (networkListener) networkListener({ isConnected: true }); else page.__retryRequiredBasicView?.(); await settle(); },
    background() { appDefinition.onHide(); page.onHide(); },
    async foregroundAfter(ms) { mono += ms; appDefinition.onShow({}); page.onShow(); await settle(); },
    async external(options) { appDefinition.onShow({ path: route, scene: 1007, query: { ...options } }); page.onShow(); await settle(); },
    views() {
      const observed = [...events, ...adapter.getSDK().queueForTest().map(row => row.event)];
      return [...new Map(observed.map(event => [event.event_id, event])).values()].filter(event => event.event_type === 'page_view');
    }
  };
}

for (const options of [direct, { scene: sceneA }]) {
  test('real reader holds the first unused ' + (options.scene ? 'scene' : 'st') + ' until config and default-on consent arrive', async () => {
    const t = runtime({ deferConfig: true }); await t.mount(options);
    assert.equal(t.entries.length, 0, 'nothing collects before the config arrives');
    t.resolveConfig(); await settle();
    // T7.1：config 就绪后对从未选择者默认开启，无需再等主动同意。
    assert.ok(t.entries.length >= 1, 'the held entry starts after default-on consent');
    assert.equal(t.page.data.contentReady, true);
    assert.equal(t.entries.at(-1).share_token, 'original_share');
    assert.equal(t.views().at(-1).share_id, 'share:original_share');
  });
}

test('reader does not create an anonymous entry before its first verified render', async () => {
  const t = runtime({ accepted: true, deferReaderRender: true });
  await t.mount(direct);
  assert.equal(t.entries.length, 0);
  t.finishReaderRender();
  await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].share_token, 'original_share');
});

test('marked reader preserves attribution but creates only the confirmed account entry after login', async () => {
  const t = runtime({ accepted: true, profileGate: true, requiresLogin: true });
  await t.mount({ ...direct, ht: 'handoff-one', untracked_share: '1' });
  await settle();
  assert.equal(t.entries.length, 0);
  assert.equal(t.page.data.contentReady, false);
  const login = t.navigationRequests.at(-1);
  assert.equal(login.url, '/pages/login/login?from=share-view');
  t.page.onHide();
  t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow();
  await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].share_token, 'original_share');
  assert.equal(t.entries[0].handoff_token, 'handoff-one');
  assert.equal(t.entries[0].request_account, 'reader-account');
  assert.equal(t.entries[0].consent_version, 'v1');
  assert.equal(t.entries[0].client_instance.length, 48, 'normal SDK keeps its existing installation id');
  assert.equal(t.entries.filter(entry => entry.consent_version === 'workbench_view_v1').length, 0);
  assert.equal(t.views().length, 1);
});

for (const incoming of [
  { name: 'direct', options: { ...direct, ht: 'existing-handoff' } },
  { name: 'collection child', options: { ...direct, ht: 'existing-handoff', collection_id: 'collection_one', collection_version: '2', item_position: '3' } },
]) test(`already signed-in marked ${incoming.name} opens directly and retains its original attribution`, async () => {
  const t = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true });
  await t.mount(incoming.options);
  assert.equal(t.navigationRequests.length, 0, 'a signed account with a complete profile should never be redirected');
  await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].share_token, 'original_share');
  assert.equal(t.entries[0].handoff_token, 'existing-handoff');
  assert.equal(t.entries[0].collection_id, incoming.name === 'direct' ? undefined : 'collection_one');
  assert.equal(t.views().length, 1);
});

const confirmedRead = { protected_reader_access_confirmed: true, protected_reader_account_id: 42 };

for (const declined of [false, true]) test('one confirmed reader GET preserves original attribution with optional analytics ' + (declined ? 'off' : 'on'), async () => {
  const t = runtime({ accepted: !declined, declined, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: confirmedRead });
  const incoming = { ...direct, ht: 'original-handoff' };
  // Fast asynchronous response may arrive before native onReady.
  t.page.onLoad(incoming); t.page.onShow();
  await untilReady(t.page); await settle();
  t.page.onReady(); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.profileReads(), 0, 'do not recheck an identity the current content response already confirmed');
  assert.deepEqual(t.directReads, [{ contentID: 'content_one', version: 1, token: 'reader-account' }]);
  assert.equal(t.page.data.content.protected_reader_account_id, undefined, 'viewer proof is not presentation data');
  assert.equal(t.navigationRequests.length, 0);
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].share_token, 'original_share');
  assert.equal(t.entries[0].handoff_token, 'original-handoff');
  assert.equal(t.entries[0].request_account, 'reader-account');
  assert.equal(t.views().length, 1);
});

test('confirmed reader preserves resume checks and clears revoked content', async () => {
  let status = 200;
  const t = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: confirmedRead, contentStatus: () => status });
  await t.mount(direct); await untilReady(t.page); await settle();
  assert.equal(t.profileReads(), 0);
  t.hide(); status = 404;
  await t.show(); await settle();
  assert.equal(t.profileReads(), 1, 'resume still uses the protected profile gate');
  assert.equal(t.directReads.length, 2, 'resume revalidates the fixed version');
  assert.equal(t.page.data.contentReady, false);
  assert.equal(t.page.data.content, null);
  assert.equal(t.views().length, 1);
});

test('a confirmed reader response falls back to the server profile when its local identity has no account ID', async () => {
  const t = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: confirmedRead });
  delete t.storage.userInfo.id;
  await t.mount(direct); await untilReady(t.page); await settle();
  assert.equal(t.profileReads(), 1);
  assert.equal(t.directReads.length, 2);
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.entries[0].share_token, 'original_share');
  assert.equal(t.views().length, 1);
});

test('a reader never displays or attributes a proof for another version or account', async t => {
  for (const proof of [{ ...confirmedRead, version: 2 }, { ...confirmedRead, protected_reader_account_id: 9 }]) await t.test(JSON.stringify(proof), async () => {
    const state = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: proof });
    await state.mount(direct); await settle(); await settle();
    assert.equal(state.page.data.contentReady, false);
    assert.equal(state.page.data.content, null);
    assert.equal(state.entries.length, 0);
    assert.equal(state.views().length, 0);
  });
});

test('a late confirmed read cannot reopen content after switch or hide', async t => {
  for (const stop of ['switch', 'hide']) await t.test(stop, async () => {
    const state = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: confirmedRead, deferReaderRead: true });
    await state.mount(direct);
    if (stop === 'switch') state.storage.token = 'new-account'; else state.hide();
    state.releaseReaderRead(); await settle();
    assert.equal(state.page.data.contentReady, false);
    assert.equal(state.entries.length, 0);
    assert.equal(state.profileReads(), 0);
  });
});

test('a protected note is cleared if the account changes before its render callback', async () => {
  const t = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: confirmedRead, deferReaderRender: true, presentation: 'gallery' });
  await t.mount(direct);
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.page.data.media.length, 1);
  t.storage.token = 'new-account';
  t.storage.userInfo = { id: 9, token: 'new-account', nickname: '另一位客户', avatar: 'https://cdn.example/avatar.png' };
  t.finishReaderRender(); await settle();
  assert.equal(t.page.data.contentReady, false);
  assert.equal(t.page.data.content, null);
  assert.equal(t.page.data.presentationView, null);
  assert.equal(t.page.data.articleBlocks.length, 0);
  assert.equal(t.page.data.media.length, 0);
  assert.match(t.page.data.error, /账号已切换/);
  assert.equal(t.profileReads(), 0);
  assert.equal(t.entries.length, 0);
  assert.equal(t.views().length, 0);
});

for (const staleStatus of [200, 401, 503]) test(`an old account's delayed refresh (${staleStatus}) clears its note without resetting the new account's gate`, async () => {
  let status = 200;
  const t = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, readerConfirmation: confirmedRead, deferReaderRead: true, contentStatus: () => status });
  await t.mount(direct);
  t.releaseReaderRead(); await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.views().length, 1);
  const ordinaryProfileReads = t.profileReads();
  status = staleStatus;
  const refresh = t.page.loadContent(); await settle();
  assert.equal(t.page.data.contentReady, true, 'same-account refresh should retain the readable note');
  t.storage.token = 'new-account';
  t.storage.userInfo = { id: 9, token: 'new-account', nickname: '另一位客户', avatar: 'https://cdn.example/avatar.png' };
  t.releaseReaderRead(); await refresh; await settle();
  assert.equal(t.page.data.contentReady, false);
  assert.equal(t.page.data.content, null);
  assert.equal(t.page.data.presentationView, null);
  assert.match(t.page.data.error, /账号已切换/);
  assert.equal(t.profileReads(), ordinaryProfileReads);
  assert.equal(t.navigationRequests.length, 0);
  assert.equal(t.views().length, 1);
});

test('the first profile completion carries over to the next marked card and each actual open is attributed once', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true });
  await t.mount({ ...direct, ht: 'handoff-one' });
  const firstLogin = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  firstLogin.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle(); await settle();
  t.page.queueProfileEntry({ ...direct, st: 'another_share', ht: 'handoff-two' });
  await settle(); await untilReady(t.page); await settle(); await settle();
  assert.equal(t.navigationRequests.length, 1);
  assert.deepEqual(t.entries.map(entry => [entry.request_account, entry.share_token, entry.handoff_token]), [
    ['reader-account', 'original_share', 'handoff-one'], ['reader-account', 'another_share', 'handoff-two'],
  ]);
  assert.equal(t.views().length, 2);
  assert.notEqual(t.entries[0].client_instance, t.entries[1].client_instance);
});

test('a protected content denial after successful account verification stops automatic retries and records nothing', async () => {
  let attempts = 0, restored = false;
  const t = runtime({ accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true, contentStatus: () => restored ? 200 : ++attempts <= 3 ? 401 : 403 });
  await t.mount(direct); await settle(); await settle();
  assert.ok(attempts <= 2, 'the client should stop after the signed content retry is denied');
  assert.equal(t.navigations.length, 0);
  assert.equal(t.page.data.contentReady, false);
  assert.match(t.page.data.privateNoteAccessError, /重试/);
  assert.equal(t.entries.length, 0);
  restored = true; t.page.retryPrivateNoteAccess();
  await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].share_token, 'original_share');
});

test('marked legacy plain reader without a share token records a direct named view without inventing a sharer', async () => {
  const t = runtime({ accepted: true, profileGate: true, requiresLogin: true });
  await t.mount({ content_id: 'content_one', content_version: '1', untracked_share: '1' });
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].share_token, undefined);
  assert.equal(t.entries[0].handoff_token, undefined);
  assert.equal(t.entries[0].request_account, 'reader-account');
});

test('marked reader records only its explicitly confirmed basic view when optional analytics is off', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true });
  await t.mount({ ...direct, ht: 'handoff-one', collection_id: 'collection_one', collection_version: '2', item_position: '3' });
  const login = t.navigationRequests.at(-1);
  assert.equal(login.url, '/pages/login/login?from=share-view');
  t.page.onHide();
  t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow();
  await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].consent_version, 'workbench_view_v1');
  assert.equal(t.entries[0].page_view_id, undefined);
  assert.equal(t.entries[0].share_token, 'original_share');
  assert.equal(t.entries[0].handoff_token, 'handoff-one');
  assert.equal(t.entries[0].collection_id, 'collection_one');
  assert.equal(t.entries[0].collection_version, 2);
  assert.equal(t.entries[0].item_position, undefined, 'item_position remains local because EntryInput rejects unknown fields');
  assert.equal(t.entries[0].request_account, 'reader-account');
  const view = t.events.filter(event => event.event_type === 'page_view');
  assert.equal(view.length, 1);
  assert.equal(t.entries[0].client_instance, view[0].event_id);
  assert.equal(view[0].page_view_id, view[0].event_id);
  assert.equal(t.views().length, 1, 'no visible segments, video progress or page-end analytics are enabled');
});

test('different inbound shares of the same opted-out content receive different basic-view identifiers', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true });
  await t.mount(direct);
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle(); await settle();
  const first = t.entries[0].client_instance;
  t.page.queueProfileEntry({ ...direct, st: 'second_share' });
  await settle(); await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 2);
  assert.notEqual(t.entries[1].client_instance, first);
  assert.equal(t.entries[1].share_token, 'second_share');
});

test('refreshing or returning to a confirmed note keeps its one named view and original share', async () => {
  const t = runtime({ declined: true, initialToken: 'saved-account', profileGate: true, requiresLogin: true });
  await t.mount({ ...direct, ht: 'original-handoff' });
  await untilReady(t.page); await settle();
  await t.page.loadContent(); await settle();
  t.page.onHide(); t.page.onShow(); await settle(); await untilReady(t.page); await settle();
  assert.deepEqual(t.entries.map(entry => [entry.share_token, entry.handoff_token]), [['original_share', 'original-handoff']]);
  assert.equal(t.views().length, 1);
});

for (const optionalAnalytics of [false, true]) test('only the visible card completing its native render counts, optional analytics=' + optionalAnalytics, async () => {
  const t = runtime({ accepted: optionalAnalytics, declined: !optionalAnalytics, initialToken: 'saved-account', profileGate: true, requiresLogin: true, deferReaderRender: true });
  await t.mount(direct); await untilReady(t.page); await settle();
  t.page.setData({ noteMenuOpen: true }); await settle();
  assert.equal(t.entries.length, 0, 'unrelated UI updates do not confirm the body rendered');
  t.page.queueProfileEntry({ ...direct, st: 'newest_share', ht: 'newest-handoff' });
  await settle(); await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 0);
  t.finishReaderRender(); await settle(); await settle();
  assert.equal(t.entries.length, 0, 'the previous card finished rendering too late');
  t.finishReaderRender(); await settle(); await settle();
  assert.deepEqual(t.entries.map(entry => [entry.share_token, entry.handoff_token]), [['newest_share', 'newest-handoff']]);
  assert.equal(t.views().length, 1);
});

test('a delayed native render from a previous account cannot count under the next account', async () => {
  const t = runtime({ declined: true, initialToken: 'saved-account', profileGate: true, requiresLogin: true, deferReaderRender: true });
  await t.mount(direct); await untilReady(t.page); await settle();
  t.storage.token = 'other-account';
  t.storage.userInfo = { id: 76, token: 'other-account' };
  t.finishReaderRender(); await settle(); await settle();
  assert.equal(t.entries.length, 0);
});

test('acknowledging a new card preserves an older pending named view on this device', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true, failRequiredEventOnce: true });
  const key = 'workbench_required_view_pending_v1';
  const older = { identifier: 'older-pending-view-0001', occurred_at: new Date().toISOString(), owner_id: 42, content_key: 'another-card' };
  t.storage[key] = older;
  await t.mount(direct);
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle(); await settle();
  assert.deepEqual(Array.from(t.storage[key], item => item.identifier), [older.identifier, t.entries[0].client_instance]);
  await t.restoreNetwork(); await settle(); await settle();
  assert.equal(t.events.length, 1);
  assert.deepEqual(Array.from(t.storage[key], item => item.identifier), [older.identifier]);
});

test('required basic view retries the same single identifier after network recovery', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true, failRequiredEventOnce: true });
  await t.mount(direct);
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle(); await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.eventRequests.length, 1);
  await t.restoreNetwork(); await settle(); await settle();
  assert.equal(t.entries.length, 1, 'the accepted entry credential is reused');
  assert.equal(t.eventRequests.length, 2);
  assert.equal(JSON.stringify(t.eventRequests[1]), JSON.stringify(t.eventRequests[0]));
  assert.equal(t.events.length, 1);
});

test('required basic view does not retry a terminal entry contract rejection', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true, failRequiredEntryStatus: 400 });
  await t.mount(direct);
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle(); await settle();
  assert.equal(t.entries.length, 1);
  await t.restoreNetwork(); await settle(); await settle();
  assert.equal(t.entries.length, 1, 'a bad payload is not polled forever');
  assert.equal(t.storage.workbench_required_view_pending_v1, undefined);
});

test('marked reader recovers its named view when tracking config returns after the body rendered', async () => {
  const t = runtime({ failConfigUntilRecovery: true, profileGate: true, requiresLogin: true });
  await t.mount(direct);
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.entries.length, 0, 'a failed config never guesses the active policy');
  await t.restoreNetwork(); await settle(); await settle(); await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.entries[0].request_account, 'reader-account');
  assert.equal(t.entries[0].consent_version, 'v1', 'config recovery resumes the normal named SDK path');
  assert.equal(t.views().length, 1);
});

test('required basic view drops a late response after the confirmed account changes', async () => {
  const t = runtime({ declined: true, profileGate: true, requiresLogin: true, deferAccountEntry: true });
  await t.mount(direct);
  const login = t.navigationRequests.at(-1);
  t.page.onHide(); t.storage.token = 'reader-account';
  login.events.privateNoteProfileConfirmed({ token: 'reader-account', userID: 42 });
  t.page.onShow(); await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 1);
  await t.switchAccount();
  t.releaseAccountEntry(); await settle(); await settle();
  assert.equal(t.events.length, 0, 'the old account credential cannot create a view after switching accounts');
});

for (const presentation of ['article', 'video']) {
  test('public ' + presentation + ' reader reports once immediately after its first body render', async () => {
    const t = runtime({ accepted: true, presentation, deferReaderRender: true });
    await t.mount(direct);
    await untilReady(t.page);
    assert.equal(t.page.data.contentReady, true);
    assert.equal(t.entries.length, 0, 'data assignment alone is not proof that the body rendered');
    assert.equal(t.views().length, 0);

    t.finishReaderRender();
    await settle();
    assert.equal(t.entries.length, 1);
    assert.equal(t.entries[0].share_token, 'original_share');
    assert.equal(t.views().length, 1);
    assert.equal(t.views()[0].share_id, 'share:original_share');
    assert.equal(t.events.filter(event => event.event_type === 'page_view').length, 1, 'the first view reaches the existing batch endpoint immediately');
    assert.equal(t.adapter.getSDK().queueForTest().filter(row => row.event.event_type === 'page_view').length, 0);

    t.page.setData({ notice: 'unrelated rerender' });
    await settle();
    assert.equal(t.entries.length, 1);
    assert.equal(t.views().length, 1, 'rerendering the same visible body is idempotent');
  });
}

test('a private pns token never enters the public reader tracking SDK', async () => {
  const t = runtime({ accepted: true });
  await t.mount({ pns: 'private-project-note-token' });
  await settle();
  assert.equal(t.page.data.contentReady, false);
  assert.equal(t.entries.length, 0);
  assert.equal(t.views().length, 0);
  assert.equal(JSON.stringify(t.events).includes('private-project-note-token'), false);
});

test('an existing ordinary link opens without recording a visit and can renew sharing explicitly', async () => {
  const t=runtime({accepted:true});
  await t.mount({content_id:'content_one',content_version:'1',untracked_share:'1'});
  await untilReady(t.page);await settle();
  assert.equal(t.page.data.contentReady,true);
  assert.equal(t.entries.length,0);
  assert.equal(t.views().length,0);
  assert.equal(t.page.onShareAppMessage().path,undefined);
  assert.equal(t.page.onShareTimeline().query,undefined);
  await t.page.retryTrackedSharing();
  assert.match(t.page.onShareAppMessage().path,/[?&]st=outgoing_token$/);
  assert.doesNotMatch(t.page.onShareTimeline().query,/untracked_share/);
  assert.equal(t.views().length,0);
});

test('a guest favorite returns to its published version and preserves the original visit through login', async () => {
  const t = runtime({ accepted: true, customerActions: true, profileGate: true });
  await t.mount(direct); await untilReady(t.page); await settle();
  assert.deepEqual(t.navigations, []);
  assert.equal(t.entries[0].share_token, 'original_share');
  await t.page.toggleNoteFavorite();
  assert.match(t.navigations[0], /^\/pages\/login\/login(?:\?|$)/);
  assert.deepEqual(t.favorites, []);
  t.hide(); t.storage.token = 'reader-account'; await t.show(); await settle();
  assert.deepEqual(t.favorites, [{suffix:'/contents/content_one/versions/1/interactions/favorite',account:'reader-account',active:true}]);
  assert.equal(t.entries.at(-1).previous_entry_token, 'credential_1');
  assert.equal(t.navigations.length, 1, 'the login destination returns via the existing reader on the stack');
});

test('cancelled login, an already saved favorite and a new inbound work never toggle the wrong favorite', async () => {
  for (const outcome of ['cancelled','already-saved','other-work']) {
    const t = runtime({accepted:true,customerActions:true,profileGate:true,alreadyFavorite:outcome==='already-saved'});
    await t.mount(direct); await untilReady(t.page); await settle();
    await t.page.toggleNoteFavorite(); t.hide();
    if (outcome === 'other-work') {
      t.storage.token = 'reader-account';
      await t.external({content_id:'content_two',content_version:'2',st:'next-share'});
    } else {
      if (outcome === 'already-saved') t.storage.token = 'reader-account';
      await t.show();
      if (outcome === 'cancelled') { t.hide(); t.storage.token = 'later-account'; await t.show(); }
    }
    await settle();
    assert.deepEqual(t.favorites, [], outcome);
  }
});

test('only a confirmed consultation enters the platform adviser for the original work after login', async () => {
  const t = runtime({accepted:true,customerActions:true,profileGate:true});
  await t.mount(direct); await untilReady(t.page); await settle();
  t.page.requestReaderConsultation();
  const first = t.modals.at(-1); assert.match(first.content, /平台/);
  first.success({cancel:true}); assert.deepEqual(t.navigations, []);
  t.page.requestReaderConsultation(); t.modals.at(-1).success({confirm:true});
  assert.match(t.navigations[0], /^\/pages\/login\/login(?:\?|$)/);
  t.hide(); t.storage.token = 'reader-account'; await t.show(); await settle();
  assert.equal(t.navigations[1], '/pages/customerservice/customerservice?source=content_reader&content_id=content_one&content_version=1');
  assert.equal(t.entries.at(-1).previous_entry_token, 'credential_1');
  assert.deepEqual(t.favorites, []);
  const authenticated=t.adapter.getSDK().get(t.page).context;
  t.hide();
  let received;
  t.navigationRequests[1].success({eventChannel:{emit:(_name,payload)=>{received=payload;}}});
  assert.equal(received.entryToken,authenticated.entry_token,'the form receives the visitor upgrade, never the guest credential');
  await t.show(); assert.equal(t.navigations.length, 2, 'returning from the form does not reopen it');
});

test('a withdrawn work cancels the pending action before a later manual content refresh', async () => {
  let status=200;
  const t=runtime({accepted:true,customerActions:true,contentStatus:()=>status});
  await t.mount(direct);await untilReady(t.page);await settle();
  t.page.requestReaderConsultation();t.modals.at(-1).success({confirm:true});
  t.hide();t.storage.token='reader-account';status=404;await t.show();await settle();
  assert.equal(t.page.data.contentReady,false);
  status=200;await t.page.loadContent();await settle();
  assert.equal(t.page.data.contentReady,true);
  assert.equal(t.navigations.length,1,'restoring the work cannot automatically open the old consultation');
});

// Use the actual consultation form and header bridge all the way to the signed
// business POST. Only the platform transport and native channel are simulated.
function openConsultationForm(t, navigation) {
  const sent = [], requests = [], listeners = new Map(), module = {exports:{}};
  const channel = {
    on(name, fn) {
      if (!listeners.has(name)) listeners.set(name,new Set());
      listeners.get(name).add(fn);
    },
    off(name, fn) { listeners.get(name)?.delete(fn); },
    emit(name, payload) {
      if (name === 'readerConsultationEntry') sent.push({...payload});
      for (const fn of listeners.get(name) || []) fn(payload);
    }
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/tracking/consultation.js'), 'utf8'), {module, require:() => t.adapter});
  const headers = module.exports;
  let definition;
  const consultationRequests = {
    BASE:'/api/v1/miniprogram/customer-service/requests',
    consultationKey:prefix => prefix + '_test',
  };
  const dependencies = {
    '../../utils/buildingEstimate': {estimateTotalCost:() => ({}),formatYuan:value => String(value)},
    '../../utils/templateBudget': {
      TemplateConsultation:function(){},isTemplateBudgetContext:() => false,receiveTemplateConsultation(){},referenceInput:() => ({}),
    },
    '../../utils/asset': {resolveAssetPath:value => value},
    '../../utils/parameter': {generateRequestParams:() => ({}),paramsToHeaders:() => ({signed:'fixture'})},
    '../../utils/deviceFingerprint': {getCachedDeviceFingerprint:() => ''},
    '../../utils/promptReview': {blockUnsafeText:() => false},
    '../../utils/ai-stream': {startAIStream:() => ({abort(){}})},
    '../../utils/crypto-js/src/sha256.js': require('../miniprogram/utils/crypto-js/src/sha256.js'),
    '../../utils/customer-service-requests': consultationRequests,
  };
  const wx = {
    getStorageSync: key => t.storage[key], request(request) {
      requests.push(request); request.success({statusCode:200,data:{code:0,data:{id:7,consultation_no:'CS-READER-0007'}}});
    }
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/customerservice/customerservice.js'), 'utf8'), {
    Page: value => {definition = value;}, exports:{}, wx, Date, Math, Set, Promise, setTimeout, clearTimeout,
    require: name => name === '../../utils/tracking/consultation' ? headers
      : dependencies[name] || (() => { throw new Error('Unexpected consultation dependency: ' + name); })
  });
  const form = {...definition, data:{...definition.data}, recordEvent() {}, resetSilenceTimers() {},
    getOpenerEventChannel:() => channel, setData(value) { Object.assign(this.data,value); }};
  const query = Object.fromEntries(new URLSearchParams(navigation.url.split('?')[1]));
  form.onLoad(query);
  navigation.success({eventChannel:channel});
  return {sent, form, requests, header: (token,apiPath = headers.UNIFIED_REQUEST_PATH) => headers.optionalConsultationHeaders(apiPath,{},token)['X-Tracking-Token'],
    async submit() {
      await form.createLead('handoff_human',{silent:true,contactMethod:'online'});
      const request = requests.at(-1);
      assert.equal(request.method, 'POST');
      assert.ok(request.url.endsWith('/customer-service/requests'));
      return request;
    }};
}

async function openBeforeAccountEntry({beforeHide = false} = {}) {
  const t = runtime({accepted:true,customerActions:true,profileGate:true,deferAccountEntry:true});
  await t.mount(direct); await untilReady(t.page); await settle();
  t.page.requestReaderConsultation(); t.modals.at(-1).success({confirm:true});
  t.hide(); t.storage.token = 'reader-account'; await t.show(); await settle();
  assert.equal(t.navigationRequests.length, 2, 'the form opens before the original /entry returns');
  const sdk = t.adapter.getSDK();
  assert.equal(sdk.get(t.page).entering, true);
  assert.equal(t.entries.length, 2);
  if (beforeHide) { t.releaseAccountEntry(); await settle(); }
  t.hide();
  const consultation = openConsultationForm(t, t.navigationRequests[1]);
  const expected = beforeHide ? {contentId:'content_one',version:1,entryToken:'credential_2'} : {contentId:'content_one',version:1};
  assert.deepEqual(consultation.sent,[expected]);
  return {t, sdk, consultation};
}

test('delayed signed reader receipt reaches the same consultation POST once without reviving a hidden view', async () => {
  const {t,sdk,consultation} = await openBeforeAccountEntry();
  const context = sdk.context(), views = t.views().length;
  assert.equal(consultation.header('credential_1'),undefined,'the earlier anonymous entry cannot authorize this form');
  t.advance(50); t.releaseAccountEntry(); await settle();
  assert.deepEqual(consultation.sent,[{contentId:'content_one',version:1},{contentId:'content_one',version:1,entryToken:'credential_2'}]);
  assert.equal(sdk.context(),context);
  assert.equal(sdk.get(t.page).entryReady,false);
  assert.equal(t.views().length,views);
  assert.equal(t.entries.length,2,'the handoff observes the original request without producing another entry');
  t.advance(5000);
  const posted = await consultation.submit();
  assert.equal(posted.header['X-Tracking-Token'],'credential_2');
  assert.equal(consultation.header('credential_2','/api/v1/miniprogram/customer-service/consultation-requests'),undefined);
  assert.equal(JSON.stringify(posted.data).includes('credential_'),false);
  consultation.form.onUnload();
  assert.equal(consultation.header('credential_2'),undefined,'a closed form cannot reuse its token');
});

for(const boundary of ['new-account','new-work','new-version','another-reader','work-unavailable','withdrawn','form-closed','reader-unloaded','expired']) {
  test('delayed signed reader receipt is discarded on '+boundary,async()=>{
    const {t,sdk,consultation} = await openBeforeAccountEntry();
    if(boundary==='new-account') await t.switchAccount();
    if(boundary==='new-work'||boundary==='new-version') t.page.acceptExternalEntry({...direct,
      content_id:boundary==='new-work'?'content_two':'content_one',content_version:boundary==='new-version'?'2':'1'});
    if(boundary==='another-reader') { const other={}; sdk.register(other,route,{id:'content_two',version:1}); sdk.show(other); }
    if(boundary==='work-unavailable') { sdk.ready(t.page,false); sdk.ready(t.page,true); }
    if(boundary==='withdrawn') { t.withdraw(); t.grant(); }
    if(boundary==='form-closed') consultation.form.onUnload();
    if(boundary==='reader-unloaded') t.page.onUnload();
    if(boundary==='expired') t.advance(1801);
    t.releaseAccountEntry(); await settle();
    assert.equal(consultation.sent.some(value=>value.entryToken),false);
    assert.equal(consultation.header('credential_2'),undefined);
  });
}

test('signed receipt completed before navigation success survives its own new server session and is sent once',async()=>{
  const {consultation} = await openBeforeAccountEntry({beforeHide:true});
  assert.equal((await consultation.submit()).header['X-Tracking-Token'],'credential_2');
  assert.equal(consultation.sent.length,1);
});

test('submitting a consultation before a slow receipt sends one business request immediately',async()=>{
  const {t,consultation}=await openBeforeAccountEntry();
  const posted=await consultation.submit();
  assert.equal(posted.header['X-Tracking-Token'],undefined);
  t.advance(50);t.releaseAccountEntry();await settle();
  assert.equal(consultation.requests.length,1);
  assert.equal(posted.header['X-Tracking-Token'],undefined);
});

for(const [label,overrides] of Object.entries({
  'work':{content_id:'content_two'}, 'version':{content_version:2}, 'route':{route_key:'pages/collectionreader/collectionreader'},
  'collection':{collection_id:'other_collection',collection_version:2}, 'anonymous account':{account:0}, 'unavailable content':{content_accessible:false},
  'preview flag':{is_preview:true}, 'self-visit flag':{is_self_visit:true}
})) {
  test('the signed consultation receipt must match the returned '+label,async()=>{
    const {t,consultation} = await openBeforeAccountEntry();
    t.releaseAccountEntry(overrides);await settle();
    assert.equal(consultation.sent.some(value=>value.entryToken),false);
    assert.equal(consultation.header('credential_2'),undefined);
  });
}

for(const change of ['other-account','withdrawn-and-regranted','new-reading','expired']) {
  test('an already delivered consultation token cannot be attached after '+change,async()=>{
    const {t,sdk,consultation} = await openBeforeAccountEntry();
    t.releaseAccountEntry();await settle();
    assert.equal(consultation.header('credential_2'),'credential_2');
    if(change==='other-account') await t.switchAccount();
    if(change==='withdrawn-and-regranted') { t.withdraw();t.grant(); }
    if(change==='new-reading') {const other={};sdk.register(other,route,{id:'content_two',version:2});sdk.show(other);sdk.hide(other,true);}
    if(change==='expired') t.advance(30*60*1000+1);
    assert.equal(consultation.header('credential_2'),undefined);
  });
}

test('declining visit analytics still submits the consultation and stable work without a tracking header',async()=>{
  const t = runtime({accepted:true,customerActions:true});
  t.storage.token='reader-account';await t.mount(direct);await untilReady(t.page);await settle();t.withdraw();
  t.page.requestReaderConsultation();t.modals.at(-1).success({confirm:true});t.hide();
  const consultation=openConsultationForm(t,t.navigationRequests.at(-1)),posted=await consultation.submit();
  assert.deepEqual(consultation.sent,[{contentId:'content_one',version:1}]);
  assert.equal(posted.header['X-Tracking-Token'],undefined);
  assert.deepEqual({...posted.data.context},{content_id:'content_one',content_version:1});
});

test('the same sender retries a failed card and sends the original cover with a tracking token', async () => {
  let failing=true;
  const t=runtime({accepted:true,manager:true,presentation:'video',failShares:()=>failing});
  t.storage.token='sender-account';
  await t.mount(direct);await untilReady(t.page);await settle();
  assert.equal(t.page.data.posterAvailable,true);
  assert.equal(t.page.data.trackedFriendReady,false);
  assert.equal(t.page.onShareAppMessage().path,undefined);
  failing=false;
  await t.page.retryTrackedSharing();
  assert.equal(t.page.data.trackedFriendReady,true);
  const card=t.page.onShareAppMessage();
  assert.match(card.path,/[?&]st=outgoing_token$/);
  assert.equal(card.imageUrl,'wxfile://chat-cover.jpg');
});

test('a consultation receives only the visible matching reader credential on its private page channel', async () => {
  for (const state of ['tracked','plain-after-tracked','withdrawn','different-version','new-account','broken-at-open','broken-after-navigation']) {
    const t = runtime({accepted:true,customerActions:true});
    t.storage.token = 'customer-account';
    await t.mount(direct); await untilReady(t.page); await settle();
    const original = t.adapter.getSDK().context();
    assert.ok(original.entry_token);
    if (state === 'plain-after-tracked') await t.external({content_id:'content_two',content_version:'2',untracked_share:'1'});
    if (state === 'different-version') t.page.options = {...t.page.options, content_version:'2'};
    if (state === 'broken-at-open') t.adapter.getSDK().observation=()=>{throw Error('analytics fixture unavailable');};
    t.page.requestReaderConsultation(); t.modals.at(-1).success({confirm:true});
    const nav = t.navigationRequests.at(-1);
    assert.doesNotMatch(nav.url,/credential|share_token|visitor_key|st=/);
    t.hide();
    if (state === 'withdrawn') t.withdraw();
    if (state === 'new-account') t.storage.token = 'other-account';
    if (state === 'broken-after-navigation') t.adapter.getSDK().diagnostics=()=>{throw Error('analytics fixture unavailable');};
    const sent=[];
    nav.success({eventChannel:{emit:(name,payload)=>sent.push([name,{...payload}])}});
    const contentId = state === 'plain-after-tracked' ? 'content_two' : 'content_one';
    const version = state === 'plain-after-tracked' || state === 'different-version' ? 2 : 1;
    const payload = state === 'tracked' ? {contentId,version,entryToken:original.entry_token} : {contentId,version};
    assert.deepEqual(sent,[['readerConsultationEntry',payload]],state);
  }
});

test('switching accounts invalidates the prepared card before sharing', async () => {
  const t=runtime({accepted:true,manager:true});
  t.storage.token='verified-sender';
  await t.mount(direct);await untilReady(t.page);await settle();
  assert.equal(t.page.data.trackedFriendReady,true);
  t.storage.token='other-account';
  const before=t.shares.length;
  assert.equal(t.page.onShareAppMessage().path,undefined);
  assert.equal(t.shares.length,before);
});

test('the reader does not expose a share fallback when the analytics SDK throws',async()=>{
  const t=runtime({accepted:true,manager:true,presentation:'video'});
  t.storage.token='sender';
  await t.mount(direct);await untilReady(t.page);await settle();
  assert.equal(t.page.data.trackedFriendReady,true);
  t.adapter.getSDK().diagnostics=()=>{throw Error('analytics fixture unavailable');};
  assert.equal(t.page.onShareAppMessage().path,undefined);
});

test('real adapter still tracks an ordinary direct reader entry without a share token', async () => {
  const t = runtime({ accepted: true });
  await t.mount({ content_id: 'content_one', content_version: '1' });
  await untilReady(t.page); await settle();
  assert.ok(t.entries.length >= 1, 'ordinary no-st entry must not be disabled by the plain-share exception');
  assert.equal(t.entries.at(-1).share_token, undefined);
  assert.ok(t.views().length >= 1);
});

test('real wrapper keeps authenticated management preview outside tracking and native sharing', async () => {
  const t = runtime({ accepted: true });
  await t.adapter.refreshConfig();
  await t.mount({ management_preview:'1', content_id:'content_one', content_version:'1' });
  await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady,true);
  assert.equal(t.entries.length,0);
  assert.equal(t.events.length,0);
  assert.equal(t.views().length,0);
  assert.equal(t.adapter.getSDK().get(t.page),undefined);
  assert.equal(t.shownMenus.length,0);
});

test('profile then tracking wrappers keep management preview isolated across background return', async () => {
  const t = runtime({ accepted: true, profileGate: true });
  await t.adapter.refreshConfig();
  await t.mount({ management_preview:'1', content_id:'content_one', content_version:'1' });
  await untilReady(t.page); t.background(); await t.foregroundAfter(5000); await settle();
  assert.equal(t.page.data.contentReady,true);
  assert.equal(t.entries.length,0);
  assert.equal(t.events.length,0);
  assert.equal(t.views().length,0);
  assert.equal(t.adapter.getSDK().get(t.page),undefined);
  assert.equal(t.shownMenus.length,0);
});

test('explicit consent while the scene is still resolving preserves the legitimate initial share', async () => {
  const t = runtime({ deferScene: true }); await t.mount({ scene: sceneA });
  await t.adapter.refreshConfig();t.grant();
  t.resolveScene(); await settle();
  assert.equal(t.entries.at(-1).content_id, 'content_one');
  assert.equal(t.entries.at(-1).share_token, 'original_share');
  assert.equal(t.views().at(-1).share_id, 'share:original_share');
});

test('same-page content retry before consent keeps its unconsumed valid share', async () => {
  const t = runtime({ deferConfig: true }); await t.mount();
  t.page.retryMedia(); await settle();
  assert.equal(t.entries.length, 0, 'nothing collects before the config arrives');
  t.resolveConfig(); await settle();t.grant();await settle(); await untilReady(t.page); await settle();
  assert.equal(t.entries.at(-1).share_token, 'original_share');
  assert.equal(t.views().at(-1).share_id, 'share:original_share');
});

test('real reader return cannot restore a share cleared by withdrawal and hidden re-consent', async () => {
  const t = runtime(); await t.mount(); t.grant(); await settle();
  assert.equal(t.entries.at(-1).share_token, 'original_share');
  t.hide(); t.withdraw(); t.grant(); await settle();
  const before = t.entries.length;
  await t.show();
  assert.ok(t.entries.length > before);
  assert.equal(t.entries.at(-1).share_token, undefined);
  assert.equal(t.views().at(-1).share_id, undefined);
});

test('real reader hide before consent permanently discards that pending share', async () => {
  const t = runtime({ deferConfig: true }); await t.mount(); t.hide(); t.resolveConfig(); await settle();t.grant();await t.show();
  for(let i=0;i<3;i++){t.resolveConfig();await settle();}
  await settle(); await untilReady(t.page); await settle();
  assert.equal(t.entries.at(-1).share_token, undefined, 'hidden-before-consent re-entry is unattributed');
  assert.ok(t.views().every(v => v.share_id === undefined), 'the discarded share never reappears on any view');
});

test('real reader return after account switch cannot restore a previous-account share', async () => {
  const t = runtime({ accepted: true }); await t.mount(); t.hide(); await t.switchAccount(); await t.show();
  assert.equal(t.entries.at(-1).share_token, undefined);
  assert.equal(t.views().at(-1).share_id, undefined);
});

test('real reader long-background reload cannot restore the expired visit share', async () => {
  const t = runtime({ accepted: true }); await t.mount(); const old = t.views().at(-1);
  t.background(); await t.foregroundAfter(31 * 60 * 1000);
  assert.notEqual(t.views().at(-1).session_id, old.session_id);
  assert.equal(t.entries.at(-1).share_token, undefined);
  assert.equal(t.views().at(-1).share_id, undefined);
});

for (const boundary of ['withdrawal', 'account switch', 'hide']) {
  test('late scene resolution cannot restore attribution after ' + boundary, async () => {
    const t = runtime({ deferScene: true }); await t.mount({ scene: sceneA });
    assert.equal(t.pendingScenes.length, 1);
    if (boundary === 'withdrawal') t.withdraw();
    if (boundary === 'account switch') await t.switchAccount();
    if (boundary === 'hide') t.hide();
    t.resolveScene(); await settle();
    t.grant();
    if (boundary === 'hide') await t.show();
    await settle();
    assert.ok(t.entries.length > 0);
    assert.equal(t.entries.at(-1).share_token, undefined);
    assert.equal(t.views().at(-1).share_id, undefined);
  });
}

test('a genuine later external entry can still apply its new share', async () => {
  const t = runtime({ accepted: true }); await t.mount();
  await t.external({ content_id: 'content_two', content_version: '2', st: 'new_share' });
  assert.equal(t.entries.at(-1).content_id, 'content_two');
  assert.equal(t.entries.at(-1).share_token, 'new_share');
  assert.equal(t.views().at(-1).content_id, 'content_two');
  assert.equal(t.views().at(-1).share_id, 'share:new_share');
});

test('obsolete scene completion cannot replace newer reader options or its share path', async () => {
  const t = runtime({ deferScene: true }); await t.mount({ scene: sceneA });
  await t.external({ content_id: 'content_two', content_version: '2', st: 'new_share' });
  assert.equal(t.page.options.content_id, 'content_two');
  t.resolveScene(); await settle();
  assert.equal(t.page.options.content_id, 'content_two');
  assert.equal(String(t.page.options.content_version), '2');
  assert.match(t.page.onShareAppMessage().path, /content_id=content_two&content_version=2/);
  t.grant(); await settle();
  assert.equal(t.entries.at(-1).content_id, 'content_two');
  assert.equal(t.entries.at(-1).share_token, 'new_share');
});

test('collection child reads only through revocation-aware collection endpoint',async()=>{
 const t=runtime({accepted:true});await t.mount({...direct,collection_id:'collection-a',collection_version:'2',item_position:'0'});await untilReady(t.page);
 assert.equal(t.reads[0],'/project-collections/collection-a/versions/2/items/0/content');
 assert.equal(t.entries.at(-1).collection_id,'collection-a');
 assert.equal(t.entries.at(-1).share_token,'original_share');
});
test('malformed collection context never falls back to ordinary public content',async()=>{
 const t=runtime({accepted:true});await t.mount({...direct,collection_id:'collection-a',collection_version:'2'});await settle();
 assert.equal(t.page.data.contentReady,false);assert.ok(t.page.data.error);assert.equal(t.entries.length,0);
});

for (const presentation of ['article','gallery','video']) test(`workbench ${presentation} preview issues final cards without creating a page view`,async()=>{
  const t=runtime({accepted:true,presentation});
  await t.adapter.refreshConfig();
  await t.mount({...direct,workbench_preview:'1'});
  await untilReady(t.page);await settle();
  assert.equal(t.page.data.presentationView.kind,presentation);
  assert.equal(t.adapter.getSDK().get(t.page),undefined);
  assert.equal(t.views().length,0);
  assert.equal(await t.adapter.showConsentChoices(t.page),false);
  assert.equal(t.modals.length,0);
  assert.ok(t.shownMenus.some(menu=>menu.menus.includes('shareAppMessage')));
  assert.equal(t.entries.length,2);
  assert.ok(t.entries.every(entry=>!entry.share_token));
  assert.equal(t.shares.length,2);assert.ok(t.shares.every(share=>share.prepared));
  const timeline=t.page.onShareTimeline();
  assert.match(timeline.query,/[?&]st=outgoing_token$/);
  assert.doesNotMatch(timeline.query,/workbench_preview|untracked_share/);
  if(presentation==='video')assert.equal(timeline.imageUrl,'wxfile://timeline-cover.jpg');
  const card=t.page.onShareAppMessage();
  assert.match(card.path,/[?&]st=outgoing_token$/);
  assert.doesNotMatch(card.path,/workbench_preview|untracked_share/);
  if(presentation==='video')assert.equal(card.imageUrl,'wxfile://chat-cover.jpg');
  assert.equal(t.views().length,0);
});

test('a failed share never creates a customer card',async()=>{
  const sender=runtime({accepted:true,failShares:true});
  await sender.mount(direct);await untilReady(sender.page);await settle();
  assert.equal(sender.page.onShareAppMessage().path,undefined);
  assert.equal(sender.page.onShareTimeline().query,undefined);
  assert.equal(sender.shownMenus.length,0);
});

test('external public share on a previously previewed page starts a real attributed view', async () => {
  const t = runtime({ accepted: true });
  await t.adapter.refreshConfig();
  await t.mount({ ...direct, workbench_preview: '1' });
  assert.equal(t.views().length, 0);
  await t.external({ content_id: 'content_two', content_version: '2', st: 'real_recipient_share' });
  await untilReady(t.page);
  await settle();

  assert.equal(t.entries.at(-1).share_token, 'real_recipient_share');
  assert.equal(t.views().at(-1).content_id, 'content_two');
  assert.equal(t.views().at(-1).share_id, 'share:real_recipient_share');
});

test('switching into a workbench preview while the consent dialog config is loading suppresses the dialog', async () => {
  const t = runtime({ accepted: true, deferConfig: true });
  await t.mount(direct);
  t.resolveConfig();
  await untilReady(t.page);
  const before = t.views().length;
  assert.ok(before > 0);

  const dialog = t.adapter.showConsentChoices(t.page);
  await t.external({ content_id: 'content_two', content_version: '2', workbench_preview: '1' });
  t.resolveConfig();
  await settle();
  assert.equal(t.modals.length, 0);
  assert.equal(await dialog, false);
  assert.equal(t.adapter.getSDK().get(t.page), undefined);
  assert.equal(t.views().length, before);
});


test('team reader shares the native card without publishing private media or invoking customer tracking', async()=>{
 const t=runtime({initialToken:'team-account',team:true,accepted:true});
 const options={team_root_id:'team-root',team_folder_id:'team-folder',content_id:'content_one',content_version:'0',st:'never-forward'};
 await t.mount(options);await untilReady(t.page);
 assert.equal(t.page.data.contentReady,true);
 const query='team_root_id=team-root&team_folder_id=team-folder&content_id=content_one&content_version=0';
 const friend=t.page.onShareAppMessage(),timeline=t.page.onShareTimeline();
 assert.equal(friend.path,'/'+route+'?'+query);
 assert.equal(timeline.query,query);
 assert.equal(friend.imageUrl,'/pages/contentreader/assets/team-share/note-chat.jpg');
 assert.equal(timeline.imageUrl,'/pages/contentreader/assets/team-share/note-timeline.jpg');
 assert.doesNotMatch(JSON.stringify({friend,timeline}),/私有笔记标题|只给同事阅读|never-forward/);
 assert.equal(t.page.data.trackedFriendReady,true);
 assert.equal(t.page.data.likeCount,4);
 assert.equal(t.entries.length,0);assert.equal(t.shares.length,0);
 t.storage.token='different-account';
 assert.equal(t.page.onShareAppMessage().path,'/pages/index/index');
 assert.equal(t.page.onShareAppMessage().imageUrl,'/pages/contentreader/assets/team-share/note-chat.jpg');
 t.hide();
 assert.equal(t.page.onShareTimeline().query,'');
 assert.equal(t.page.onShareTimeline().imageUrl,'/pages/contentreader/assets/team-share/note-timeline.jpg');
});

test('an unsigned team card stays behind the private login guard', async()=>{
 const t=runtime({profileGate:true,team:true});
 await t.mount({team_root_id:'team-root',team_folder_id:'team-folder',content_id:'content_one',content_version:'0'});
 assert.equal(t.page.data.__profileAccessMounted,false);
 assert.equal(t.page.data.contentReady,false);
 assert.equal(t.page.onShareAppMessage().path,'/pages/index/index');
 assert.equal(t.page.onShareAppMessage().imageUrl,'/pages/contentreader/assets/team-share/note-chat.jpg');
 assert.equal(t.entries.length,0);
});

for (const action of ['hide', 'unload', 'switch', 'expired']) test('only a confirmed rendered basic view may finish after ' + action, async () => {
  const t = runtime({ declined: true, initialToken: 'saved-account', profileGate: true, requiresLogin: true, deferAccountEntry: true });
  await t.mount(direct); await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 1);
  t.advance(1600);
  t.hide();
  if (action === 'unload') t.page.onUnload();
  if (action === 'switch') await t.switchAccount();
  if (action === 'expired') t.advance(90001);
  t.releaseAccountEntry(); await settle(); await settle();
  const count = ['switch', 'expired'].includes(action) ? 0 : 1;
  assert.equal(t.events.length, count);
  if (count) {
    assert.equal(t.events[0].event_type, 'page_view');
    assert.equal(t.events[0].event_id, t.entries[0].client_instance);
    assert.equal(t.events[0].share_id, 'share:original_share');
    assert.equal(t.storage.workbench_required_view_pending_v1, undefined);
  }
  if (action === 'hide') {
    await t.show(); await settle();
    assert.equal(t.events.length, 1);
  }
});

const signedReader = { accepted: true, initialToken: 'reader-account', profileGate: true, requiresLogin: true };
test('a different account must render its own signed reader before a heartbeat may enter it', async () => {
  const t = runtime({ ...signedReader, deferAccountEntry: true });
  await t.mount(); await untilReady(t.page); await settle();
  t.advance(1600); await t.switchAccount(); t.releaseAccountEntry(); await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.views().length, 0);
});

test('a failed detached single view can never resume after switching accounts and back', async () => {
  const t = runtime({ ...signedReader, accepted: false, declined: true, failEntryOnce: true });
  await t.launch(); await t.mount(); await untilReady(t.page); await settle();
  t.advance(1600); t.hide(); t.page.onUnload();
  await t.switchAccount();
  t.storage.token = signedReader.initialToken;
  t.adapter.getSDK().tick();
  await t.restoreNetwork(); await settle();
  assert.equal(t.entries.length, 1);
  assert.equal(t.events.length, 0);
});

for (const optional of [true, false]) {
  test('a timed out hidden reader cannot turn into a fresh unattributed visit, optional analytics=' + optional, async () => {
    const t = runtime({ ...signedReader, accepted: optional, declined: !optional, deferAccountEntry: true });
    await t.launch(); await t.mount(); await untilReady(t.page); await settle();
    t.advance(1600); t.background(); t.advance(90000); t.releaseAccountEntry(); await settle();
    await t.foregroundAfter(10); await settle(); await t.restoreNetwork(); await settle();
    assert.equal(t.entries.length, 1);
    assert.equal(t.events.length, 0);
  });
  test('reconnect finishes a closed signed reader inside its original window, optional analytics=' + optional, async () => {
    const t = runtime({ ...signedReader, accepted: optional, declined: !optional, failEntryOnce: true });
    await t.launch(); await t.mount(); await untilReady(t.page); await settle();
    t.advance(1600); t.hide(); t.page.onUnload();
    t.advance(1500); await t.restoreNetwork(); await settle();
    assert.equal(t.entries.length, 2);
    assert.deepEqual(t.entries[1], t.entries[0]);
    assert.equal(t.events.length, 1);
    assert.equal(t.events[0].event_type, 'page_view');
    assert.equal(t.events[0].share_id, 'share:original_share');
  });
  test('missing batch acknowledgement retries only the same view after unload, optional analytics=' + optional, async () => {
    const t = runtime({ ...signedReader, accepted: optional, declined: !optional, omitReceiptOnce: true });
    await t.launch(); await t.mount(); await untilReady(t.page); await settle();
    assert.equal(t.eventRequests.length, 1);
    t.advance(1600); t.hide(); t.page.onUnload();
    await t.restoreNetwork(); await settle();
    assert.equal(t.eventRequests.length, 2);
    const retried = t.eventRequests[1].events.filter(e => e.event_type === 'page_view');
    assert.deepEqual(retried, t.eventRequests[0].events);
    if (!optional) assert.deepEqual(t.events.map(e => e.event_type), ['page_view']);
  });
}

test('100 independent signed opens keep one original view, version and card through five lifecycle sequences', async () => {
  // Exercise both App/Page hide orders with simulated clocks and transport.
  const identifiers = new Set();
  for (const appFirst of [true, false]) {
    for (const scenario of ['normal', 'slow', 'leave-before-response', 'offline', 'return-before-response']) {
      for (let i = 0; i < 10; i++) {
        const deferred = !['normal', 'offline'].includes(scenario);
        const t = runtime({ ...signedReader, deferAccountEntry: deferred });
        const displayed = 1700000000000 + identifiers.size * 60000;
        t.startClock(displayed, scenario === 'offline');
        const card = 'original_' + identifiers.size;
        await t.launch(); await t.mount({ ...direct, content_version: '3', st: card }); await untilReady(t.page); await settle();
        const sdk = t.adapter.getSDK(), state = sdk.get(t.page);
        const view = state.pendingEntry?.opening.view || state.view;
        t.advance(1600);
        if (scenario === 'slow') { t.advance(3400); t.releaseAccountEntry(); await settle(); }
        if (appFirst) t.background();
        else { t.hide(); sdk.appHide(); }
        t.advance(600);
        if (scenario === 'leave-before-response') { t.releaseAccountEntry(); await settle(); }
        await t.foregroundAfter(0);
        if (scenario === 'return-before-response') t.releaseAccountEntry();
        if (scenario === 'offline') await t.restoreNetwork();
        await settle(); await sdk.flush();
        const visits = t.events.filter(e => e.event_type === 'page_view');
        assert.equal(visits.length, 1, scenario);
        assert.deepEqual([visits[0].page_view_id, visits[0].content_version, visits[0].share_id, visits[0].occurred_at],
          [view, 3, 'share:' + card, new Date(displayed).toISOString()], scenario);
        assert.ok(t.entries.every(e => e.request_account === signedReader.initialToken && e.share_token === card));
        identifiers.add(visits[0].page_view_id);
      }
    }
  }
  assert.equal(identifiers.size, 100);
});

test('20 negative reader cases create no visit or share gesture', async () => {
  for (let i = 0; i < 4; i++) {
    for (const scenario of ['cover', 'cancel-login', 'failed', 'self', 'preheated']) {
      const t = runtime({ ...signedReader, initialToken: scenario === 'cancel-login' ? '' : 'reader-account',
        deferReaderRender: scenario === 'cover', contentStatus: () => scenario === 'failed' ? 404 : 200,
        deferAccountEntry: scenario === 'self' });
      await t.launch();
      await t.mount(scenario === 'preheated' ? { ...direct, workbench_preview: '1' } : direct);
      await settle();
      if (scenario === 'self') { t.releaseAccountEntry({ is_self_visit: true }); await settle(); }
      if (scenario === 'cancel-login') { assert.equal(t.navigations.length, 1); t.hide(); await t.show(); }
      if (scenario === 'preheated') assert.ok(t.shares.length > 0 && t.shares.every(s => s.prepared));
      t.advance(1600); t.hide(); t.page.onUnload();
      if (scenario === 'cover') t.finishReaderRender();
      await settle(); await t.adapter.getSDK().flush();
      assert.equal(t.views().length, 0, scenario);
      assert.ok(!t.events.some(e => e.event_type === 'share_intent'));
    }
  }
});

test('two independent opens of one card cannot share a still-pending required view id', async () => {
  const t = runtime({ ...signedReader, accepted:false, declined:true, deferAccountEntry:true });
  await t.launch(); await t.mount(); await untilReady(t.page); await settle();
  t.advance(1600); t.hide(); t.page.onUnload();
  await t.mount(); await untilReady(t.page); await settle();
  assert.equal(t.entries.length, 2);
  assert.notEqual(t.entries[0].client_instance, t.entries[1].client_instance);
  t.releaseAccountEntry(); t.releaseAccountEntry(); await settle();
  assert.equal(new Set(t.events.map(e=>e.page_view_id)).size, 2);
  assert.ok(t.events.every(e=>e.share_id==='share:original_share' && e.event_type==='page_view'));
  t.hide(); await t.show(); await settle();
  assert.equal(t.events.length, 2);
});

test('confirmed foreground render and unload in one clock tick retain the original opening without duration', async () => {
  const t = runtime({ ...signedReader, deferAccountEntry: true });
  await t.launch(); await t.mount(); await untilReady(t.page); await settle();
  const opening = t.adapter.getSDK().get(t.page).pendingEntry.opening;
  t.hide(); t.page.onUnload();
  t.advance(2000); t.releaseAccountEntry(); await settle(); await t.adapter.getSDK().flush();
  assert.deepEqual(t.events.map(e => e.event_type), ['page_view']);
  assert.equal(t.events[0].page_view_id, opening.view);
  assert.equal(t.events[0].occurred_at, opening.wall);
});

test('YJ039 CRM 公开原版 V3 只读固定发布版本，登录用户也不产生客户访问或分享归因', async () => {
  const t=runtime({accepted:true,profileGate:true,initialToken:'manager-fixture'});
  await t.mount({content_id:'article-123',content_version:'3',untracked_share:'1'});
  await untilReady(t.page);await settle();
  assert.ok(t.page.data.contentReady);
  assert.ok(t.directReads.length>0 && t.directReads.every(r=>r.contentID==='article-123' && r.version===3));
  assert.equal(t.entries.length,0);assert.equal(t.views().length,0);
  assert.equal(t.shares.length,0);
});

test('YJ039 CRM 实名 V3 原版仍校验本人并保留本人回执，无客户、分享人或转交参数',async()=>{
  let status=200;
  const t=runtime({accepted:true,profileGate:true,requiresLogin:true,initialToken:'manager-fixture',
    readerConfirmation:confirmedRead,contentStatus:()=>status});
  await t.mount({content_id:'article-123',content_version:'3'});
  await untilReady(t.page);await settle();
  assert.ok(t.page.data.contentReady);
  assert.equal(t.entries.length,1);assert.equal(t.views().length,1);
  assert.equal(t.entries[0].request_account,'manager-fixture');
  assert.equal(t.entries[0].content_id,'article-123');assert.equal(t.entries[0].content_version,3);
  assert.equal(t.entries[0].share_token,undefined);assert.equal(t.entries[0].handoff_token,undefined);
  assert.equal(t.entries[0].customer_id,undefined);
  status=403;t.hide();await t.show();await settle();
  assert.equal(t.page.data.contentReady,false);assert.equal(t.page.data.content,null);
});
