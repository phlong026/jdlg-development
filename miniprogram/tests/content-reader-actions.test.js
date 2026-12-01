'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function reader(options = {}) {
  let definition;
  const navigation = [];
  const account = options.account || { token: '' };
  const wx = {
    navigateTo(request) { navigation.push(request.url); },
    showModal(request) { if (options.onModal) options.onModal(request); },
    getStorageSync(key) { return key === 'token' ? account.token : null; },
    setClipboardData(value) { value.success(); },
  };
  const actions = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/note-reader-actions.js'), 'utf8'), {
    module: actions, wx, require: () => ({ listCollections: async () => ({ items: [] }) }),
  });
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.js'), 'utf8'), {
    Page: value => { definition = value; },
    wx, Promise, Object, Array, String, Number, Math, Error, Set, encodeURIComponent,
    require: name => name.includes('tracking/index') ? { consentChoice: () => ({ resolved: true, accepted: false }), ...options.tracking }
      : name.includes('content-presentation') ? { buildContentPresentation: () => ({}) }
      : name.includes('protected-media') ? { resolveProtectedMediaURL: async value => value }
      : name.includes('tracking/video') ? { createVideoTracker: () => ({}) }
      : name.includes('note-reader-actions') ? actions.exports
      : name.includes('phase3-api') ? options.phase3API || {}
      : {},
  });
  const calls = [];
  const page = Object.assign({}, definition, {
    data: { ...definition.data, contentReady: true, consentAvailable: false, presentationView: { kind: 'video' } },
    setData(values, callback) { Object.assign(this.data, values); if (callback) callback.call(this); },
    copyWebLink: options.realCopy ? definition.copyWebLink : function () { calls.push('link'); },
    generatePoster() { calls.push('poster'); },
    openTrackingSettings() { calls.push('tracking'); },
  });
  return { page, calls, account, navigation };
}

test('video footer offers reactions and keeps copy and more in secondary actions', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.wxml'), 'utf8');
  assert.doesNotMatch(wxml, /video-copy-action|复制视频转发文案/);
  const start = wxml.indexOf('class="reader-actions video-reader-actions"');
  const end = wxml.indexOf('class="note-interaction-dock"', start);
  const footer = wxml.slice(start, end);
  assert.ok(start >= 0, 'video footer missing');
  for (const handler of ['toggleVideoAuthorFollow', 'toggleNoteLike', 'toggleNoteFavorite', 'scrollToNoteComments']) {
    assert.ok(footer.includes(handler), handler);
  }
  assert.match(footer, /open-type="share"/);
  assert.match(wxml, /class="video-secondary-actions"[^>]*>[\s\S]*bindtap="copyVideoCopy"[\s\S]*bindtap="openNoteMore"/);
  assert.match(wxml, /class="note-interaction-dock"/);
  assert.match(wxml, /bindtap="openNoteMore"/);
  assert.match(wxml, /class="note-menu-item" open-type="share"/);
  assert.doesNotMatch(wxml, /class="poster-action"/);

});

test('published article and video menus explain the native Moments action', () => {
  const prompts = [];
  const { page } = reader({ onModal: request => prompts.push(request) });
  page.options = { content_id: 'content-one', content_version: '1' };
  page.data.content = { title: '分享笔记' };
  page.noteShareImages = { timeline: 'wxfile://cover.jpg' };
  for (const kind of ['article', 'video']) {
    page.data.presentationView.kind = kind;
    page.openNoteMore();
    page.selectNoteMenu({ currentTarget: { dataset: { key: 'moments' } } });
    assert.equal(page.data.noteMenuOpen, false);
    assert.equal(page.onShareTimeline().query, 'content_id=content-one&content_version=1');
  }
  assert.equal(prompts.length, 2);
  for (const prompt of prompts) assert.match(prompt.content, /右上角.*分享到朋友圈/);
});

test('video uses the shared more menu and scopes edit and collections to current management permissions', async () => {
  const { page, calls, navigation, account } = reader({ account: { token: 'account-one' } });
  page.options = { content_id: 'content-one', content_version: '3' };
  page.data.content = { owner_id: 'owner-a' };

  const has = key => page.data.noteMenu.some(item => item.key === key);
  const select = key => page.selectNoteMenu({ currentTarget: { dataset: { key } } });
  page.openNoteMore();
  assert.equal(has('edit'), false);
  assert.equal(has('collection'), false);
  assert.equal(has('analytics'), false);
  select('link');
  assert.deepEqual(calls, ['link']);

  page.data.consentAvailable = true;
  page.posterCapabilitySequence = 1;
  page.posterCapability = { token: 'account-one', contentID: 'content-one', version: '3', owner: 'owner-a', sequence: 1 };
  page.data.posterAvailable = true;
  page.openNoteMore();
  assert.equal(has('edit'), true);
  assert.equal(has('collection'), true);
  assert.equal(has('analytics'), true);
  select('edit');
  assert.deepEqual(navigation, ['/pages/contentedit/contentedit?id=content-one']);

  page.openNoteMore();
  await select('collection');
  assert.equal(page.data.noteOrganizationOpen, true);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteOrganizationItems)), [{ content_id: 'content-one', content_version: 3, owner_id: 'owner-a' }]);
  page.closeNoteOrganization();
  page.openNoteMore();
  account.token = 'account-two';
  select('edit');
  assert.equal(navigation.length, 1);
});

test('more menu opens only in an available public reader', () => {
  const { page } = reader();
  page.data.contentReady = false;
  page.openNoteMore();
  assert.equal(page.data.noteMenuOpen, false);
  page.data.contentReady = true;
  page.data.managementPreview = true;
  page.openNoteMore();
  assert.equal(page.data.noteMenuOpen, false);
});

test('a delayed video more menu cannot act on another account, content, load or hidden page', () => {
  for (const change of ['account', 'content', 'version', 'load', 'hide']) {
    const { page, calls, account } = reader({ account: { token: 'account-one' } });
    page.options = { content_id: 'content-one', content_version: '3' };
    page.loadSequence = 1;
    page.openNoteMore();
    if (change === 'account') account.token = 'account-two';
    if (change === 'content') page.options.content_id = 'content-two';
    if (change === 'version') page.options.content_version = '4';
    if (change === 'load') page.loadSequence += 1;
    if (change === 'hide') page.pageVisible = false;
    page.selectNoteMenu({ currentTarget: { dataset: { key: 'link' } } });
    assert.deepEqual(calls, [], change);
  }
});

test('poster capability requires server can_manage and the current content owner', async () => {
  for (const [context, expected] of [
    [{ enabled: true, can_manage: true, owners: ['owner-a'] }, true],
    [{ enabled: true, can_manage: false, owners: ['owner-a'] }, false],
    [{ enabled: true, can_manage: true, owners: ['owner-b'] }, false],
  ]) {
    let requests = 0;
    const { page, account } = reader({ account: { token: 'account-one' }, phase3API: { workbenchContext: async () => { requests += 1; return context; } } });
    page.options = { content_id: 'content-one', content_version: '3' };
    page.data.content = { content_id: 'content-one', version: 3, owner_id: 'owner-a' };
    page.data.contentReady = true;
    page.loadSequence = 7;
    page.posterCapabilitySequence = 1;
    await page.refreshPosterAvailability(page.data.content, 7, 1);
    assert.equal(page.data.posterAvailable, expected, JSON.stringify(context));
    assert.equal(requests, 1);
    assert.equal(account.token, 'account-one');
  }
});

test('poster capability never requests without a token and ignores a delayed previous account', async () => {
  let resolveContext;
  let requests = 0;
  const phase3API = { workbenchContext: () => { requests += 1; return new Promise(resolve => { resolveContext = resolve; }); } };
  const { page, account } = reader({ account: { token: '' }, phase3API });
  page.options = { content_id: 'content-one', content_version: '3' };
  page.data.content = { content_id: 'content-one', version: 3, owner_id: 'owner-a' };
  page.data.contentReady = true;
  page.loadSequence = 7;
  page.posterCapabilitySequence = 1;
  await page.refreshPosterAvailability(page.data.content, 7, 1);
  assert.equal(requests, 0);
  assert.equal(page.data.posterAvailable, false);

  account.token = 'account-one';
  const pending = page.refreshPosterAvailability(page.data.content, 7, 2);
  account.token = 'account-two';
  resolveContext({ enabled: true, can_manage: true, owners: ['owner-a'] });
  await pending;
  assert.equal(page.data.posterAvailable, false, 'a previous account response cannot expose poster generation');
});

test('delayed capability cannot cross reader sequence, content or owner boundaries', async () => {
  for (const [label, change] of [
    ['sequence', page => { page.loadSequence = 8; }],
    ['content', page => { page.options.content_id = 'content-two'; }],
    ['owner', page => { page.data.content.owner_id = 'owner-b'; }],
  ]) {
    let resolveContext;
    const { page } = reader({ account: { token: 'account-one' }, phase3API: { workbenchContext: () => new Promise(resolve => { resolveContext = resolve; }) } });
    page.options = { content_id: 'content-one', content_version: '3' };
    page.data.content = { content_id: 'content-one', version: 3, owner_id: 'owner-a' };
    page.data.contentReady = true;
    page.loadSequence = 7;
    page.posterCapabilitySequence = 1;
    const pending = page.refreshPosterAvailability(page.data.content, 7, 1);
    change(page);
    resolveContext({ enabled: true, can_manage: true, owners: ['owner-a'] });
    await pending;
    assert.equal(page.data.posterAvailable, false, label + ' boundary accepted a stale capability');
  }
});

test('generatePoster is inert until a current server capability proof exists', async () => {
  let requests = 0;
  const { page } = reader({ phase3API: { request: async () => { requests += 1; return {}; } } });
  page.options = { content_id: 'content-one', content_version: '3' };
  page.data.content = { owner_id: 'owner-a' };
  page.data.contentReady = true;
  await page.generatePoster();
  assert.equal(requests, 0);
  assert.equal(page.data.posterAvailable, false);
});

test('copying a web link leaves an in-flight note interaction intact', async () => {
  const { page } = reader({ account: { token: 'account-one' }, realCopy: true,
    tracking: { consented: () => true, prepareShare: async () => ({ path: '/reader?st=proof' }), splitPath: () => ({ query: { st: 'proof' } }), confirmPreparedShare() {} },
    phase3API: { request: async () => ({ web_url: 'https://example.test/note' }) } });
  page.options = { content_id: 'content-one', content_version: '3' };
  page.data.content = { title: '笔记' };
  page.data.noteActionBusy = true;
  let invalidations = 0;
  page.invalidateNoteInteractions = () => { invalidations += 1; };
  await page.copyWebLink();
  assert.equal(page.data.webLinkBusy, false);
  assert.equal(page.data.noteActionBusy, true);
  assert.equal(invalidations, 0);
});

test('reader closes fixed-version collection organizer on background and revalidation', async () => {
  const { page } = reader();
  page.players = {};
  page.options = {};
  page.data.media = [];
  page.setData({ noteOrganizationOpen: true });
  page.onHide();
  assert.equal(page.data.noteOrganizationOpen, false);
  page.setData({ noteOrganizationOpen: true });
  const pending = page.loadContent();
  assert.equal(page.data.noteOrganizationOpen, false);
  await pending;
});
