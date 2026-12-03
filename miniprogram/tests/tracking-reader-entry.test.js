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

function runtime({ failShares = false, accepted = false, deferScene = false, deferConfig = false, profileGate = false, presentation = 'article' } = {}) {
  let pageDefinition, appDefinition, currentPage, mono = 1000;
  const storage = accepted ? { share_tracking_consent_v1: { version: 'v1' } } : {};
  const reads = [];
  const entries = [], events = [], shares = [], pendingScenes = [], pendingConfigs = [], modals = [], shownMenus = [];
  const configuration = { enabled: true, consent_version: 'v1', privacy_notice: notice };
  if(accepted) storage.share_tracking_consent_choice_v1={accepted:true,explicit:true,version:'v1',notice};
  const ok = (request, data) => request.success({ statusCode: 200, data: { code: 0, data } });
  const sceneResult = { route_key: route, content_id: 'content_one', content_version: 1, share_token: 'original_share' };
  const wx = {
    getPerformance: () => ({ now: () => mono }),
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    getRandomValues: ({ success }) => success({ randomValues: new Uint8Array(24).fill(7).buffer }),
    getWindowInfo: () => ({ windowWidth: 400, windowHeight: 800 }),
    showModal: options => modals.push(options),
    showShareMenu: options => shownMenus.push(options),
    hideShareMenu() {},
    ...(presentation === 'video' ? { downloadFile(request) {
      assert.match(request.url, /\/contents\/content_one\/versions\/1\/share-cover\?format=(chat-cover|timeline-cover)$/);
      const format = request.url.split('format=')[1];
      request.success({ statusCode: 200, tempFilePath: 'wxfile://' + format + '.jpg' });
    } } : {}),
    request(request) {
      const suffix = request.url.split('/api/v1/miniprogram/tracking')[1];
      if (suffix === '/config') {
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
        entries.push({ ...request.data });
        return ok(request, {
          entry_token: 'credential_' + entries.length, session_id: 'session_' + entries.length,
          content_accessible: true, content_version: request.data.content_version || 1, account: request.header.token ? 42 : 0,
          share_id: request.data.share_token ? 'share:' + request.data.share_token : undefined
        });
      }
      if (suffix === '/shares') {
        shares.push({ ...request.data });
        if (failShares) return request.success({statusCode: 503, data: {code: 503}});
        return ok(request, { share_id: 'new-share', share_token: 'outgoing_token' });
      }
      if (suffix === '/events/batch') {
        events.push(...request.data.events);
        return ok(request, { results: request.data.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) });
      }
      if (suffix.startsWith('/project-collections/')) { reads.push(suffix); return ok(request, { content_id: 'content_one', version: 1, title: '合集作品', body: '合集正文', media: [] }); }
      if (suffix.startsWith('/contents/')) {
        const kind = presentation === 'gallery' ? 'image' : 'video';
        const media = presentation === 'article' ? [] : [{ kind, media_id: 'source_asset', url: 'https://media.example.test/work.' + (kind === 'image' ? 'jpg' : 'mp4') }];
        return ok(request, { title: request.data.title || '可读内容', body: '可读正文', presentation, media });
      }
      throw new Error('Unexpected request ' + suffix);
    }
  };
  const apiSandbox = { module: { exports: {} }, wx, Promise,
    require: () => ({ generateRequestParams: token => ({ token }), paramsToHeaders: params => params }) };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/tracking/api.js'), 'utf8'), apiSandbox);
  const api = apiSandbox.module.exports;
  const sandbox = {
    module: { exports: {} }, wx, Date, Math, Promise, Uint8Array, setTimeout, clearTimeout, setInterval: () => 1,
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
    Page: sandbox.Page, exports: {}, wx, Date, Math, Promise,
    require: name => name.endsWith('/tracking/index') ? adapter
      : name.endsWith('/tracking/api') ? api
      : name.endsWith('/phase3-api') ? {
        WORKBENCH: '/api/v1/miniprogram/workbench',
        request: async requestPath => {
          reads.push(requestPath);
          return { title: '管理固定版', body: '只读正文', media: [] };
        }
      }
      : name.endsWith('/shareImage') ? require(path.join(root, 'utils/shareImage'))
      : name.endsWith('/content-presentation') ? require(path.join(root, 'utils/content-presentation'))
      : require(path.join(root, 'utils/tracking/video'))
  });
  const page = {
    ...pageDefinition, route, data: JSON.parse(JSON.stringify(pageDefinition.data)),
    setData(value, callback) { Object.assign(this.data, value); if (callback) callback.call(this); }
  };
  currentPage = page;
  return {
    adapter, page, entries, events, shares, reads, storage, modals, pendingScenes, pendingConfigs, shownMenus,
    // 阅读器就绪流程会重发 /config，解析全部待定请求
    resolveConfig() { while (pendingConfigs.length) ok(pendingConfigs.shift(), configuration); },
    async mount(options = direct) { page.onLoad({ ...options }); page.onShow(); page.onReady(); await settle(); },
    resolveScene(index = 0, value = sceneResult) { ok(pendingScenes[index], value); },
    grant() { assert.equal(adapter.setConsent(true), true); },
    withdraw() { adapter.setConsent(false); },
    hide() { page.onHide(); },
    async show() { page.onShow(); await settle(); },
    async switchAccount() { storage.token = 'different-account'; adapter.getSDK().tick(); await settle(); },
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

test('real adapter keeps an explicitly plain URL Link readable without entry or events', async () => {
  const t = runtime({ accepted: true });
  await t.mount({ content_id: 'content_one', content_version: '1', untracked_share: '1' });
  await untilReady(t.page); await settle();
  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.entries.length, 0, 'plain URL Link must not create an entry even when analytics is enabled');
  assert.equal(t.events.length, 0, 'plain URL Link must not submit events');
  assert.equal(t.adapter.getSDK().get(t.page), undefined, 'plain page must not remain registered in the adapter');
  assert.match(t.page.onShareAppMessage().path, /[?&]untracked_share=1(?:&|$)/);
  assert.match(t.page.onShareTimeline().query, /[?&]untracked_share=1(?:&|$)/);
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

for (const presentation of ['article', 'gallery', 'video']) test(`workbench ${presentation} preview browsing registers no visit but an explicit friend share can be attributed`, async () => {
  const t = runtime({ accepted: true, presentation });
  await t.adapter.refreshConfig();
  await t.mount({ ...direct, workbench_preview: '1' });
  await untilReady(t.page);
  await settle();

  assert.equal(t.page.data.contentReady, true);
  assert.equal(t.page.data.presentationView.kind, presentation);
  assert.equal(t.adapter.getSDK().get(t.page), undefined);
  assert.equal(t.entries.length, 0);
  assert.equal(t.shares.length, 0, 'viewing the preview does not preheat a share record');
  assert.equal(t.views().length, 0);
  assert.equal(await t.adapter.showConsentChoices(t.page), false);
  assert.equal(t.modals.length, 0);
  assert.ok(t.shownMenus.some(menu => menu.menus.includes('shareAppMessage')));
  const timeline = t.page.onShareTimeline();
  assert.doesNotMatch(timeline.query, /(?:^|&)workbench_preview=1(?:&|$)/);
  assert.match(timeline.query, /(?:^|&)untracked_share=1(?:&|$)/);
  if (presentation === 'video') assert.equal(timeline.imageUrl, 'wxfile://timeline-cover.jpg');
  assert.equal(t.shares.length, 0, 'Moments may use its normal public link without a prepared token');

  const original = t.page.onShareAppMessage();
  const result = await original.promise;
  assert.match(result.path, /[?&]st=outgoing_token$/);
  if (presentation === 'video') assert.equal(result.imageUrl, 'wxfile://chat-cover.jpg');
  assert.doesNotMatch(result.path, /[?&]workbench_preview=1(?:&|$)/);
  assert.equal(t.entries.length, 1, 'only the gesture creates an entry to bind the share');
  assert.equal(t.entries[0].share_token, undefined, 'preview launch parameters are never inherited by a new share');
  assert.equal(t.shares.length, 1);
  assert.equal(t.views().length, 0);
});

test('the recipient of a failed friend share reads the published work with zero visits', async () => {
  const sender = runtime({ accepted: true, failShares: true });
  await sender.mount(direct);
  await untilReady(sender.page);
  const share = await sender.page.onShareAppMessage().promise;
  const query = Object.fromEntries(new URL(share.path, 'https://example.test').searchParams);
  const recipient = runtime({ accepted: true });
  await recipient.mount(query);
  await untilReady(recipient.page);
  await settle();
  assert.equal(recipient.page.data.contentReady, true);
  assert.equal(recipient.entries.length, 0);
  assert.equal(recipient.views().length, 0);
});

test('external public share on a previously previewed page starts a real attributed view', async () => {
  const t = runtime({ accepted: true });
  await t.adapter.refreshConfig();
  await t.mount({ ...direct, workbench_preview: '1' });
  assert.equal(t.entries.length, 0);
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
