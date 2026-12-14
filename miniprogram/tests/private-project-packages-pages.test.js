'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function pageHarness(name, api = {}, wxOverrides = {}) {
  let definition;
  const source = fs.readFileSync(path.join(root, `pages/${name}/${name}.ts`), 'utf8');
  let token = 'session-token';
  const wx = Object.assign({
    getStorageSync: key => key === 'token' ? token : '',
    getWindowInfo: () => ({ windowWidth: 375 }), hideShareMenu() {}, showShareMenu() {}, navigateTo() {}, navigateBack() {}, setClipboardData() {}, showToast() {}, previewImage() {}, saveImageToPhotosAlbum() {},
  }, wxOverrides);
  const context = { Page(value) { definition = value; }, wx, require(id) {
    if (id === '../../utils/project-packages-api') return api;
    if (id === '../../utils/article-document') return require(path.join(root, 'utils/article-document.js'));
    if (id === '../../utils/content-presentation') return require(path.join(root, 'utils/content-presentation.js'));
    if (id === '../../utils/private-share-view') return require(path.join(root, 'utils/private-share-view.js'));
    if (id === '../../utils/project-note-media') return require(path.join(root, 'utils/project-note-media.js'));
    throw new Error(`unexpected require ${id}`);
  }, Promise, JSON, Error, Object, String, Number, Date, Map, Set, encodeURIComponent, decodeURIComponent, console };
  vm.runInNewContext(source, context);
  return Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values, done) { Object.assign(this.data, values); if (done) done(); }, setToken(value) { token = value; } }, definition);
}

test('package composer opens members for the current project without changing selections', () => {
  let target;
  const page = pageHarness('projectpackage', {}, { navigateTo(options) { target = options; } });
  page._projectID = 'project one';
  page.data.selectedNoteIDs = ['note-one'];
  page.openProjectMembers();
  assert.equal(target.url, '/pages/projectnotes/projectnotes?project_id=project%20one&view=members&return_to=package');
  assert.deepEqual(page.data.selectedNoteIDs, ['note-one']);
  target.fail();
  assert.equal(page.data.notice, '暂时无法打开项目成员，请重试。');
});

test('package composer preselects only the designated confirmer and never every member', () => {
  const page = pageHarness('projectpackage');
  page.applyProject({
    project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 },
    members: [{ actor_id: 101 }, { actor_id: 102 }, { actor_id: 103 }],
    versions: [{ version_id: 'version-one', title: '确认版' }],
  });
  assert.equal(page.data.selectedRecipientIDs.join(','), '102');
  assert.equal(page.data.selectedVersionIDs.length, 0);
  assert.equal(page.data.projectName, '张宅');
});

test('package composer keeps frozen-version selection explicit and produces independent share path', async () => {
  let published;
  const page = pageHarness('projectpackage', {
    mutationKey: prefix => prefix + '-key',
    saveProjectPackageDraft: async (_project, body) => ({ package_id: 'package-one', revision: 1, ...body }),
    previewProjectPackage: async () => ({ package_id: 'package-one', revision: 1, preview_signature: 'preview-one', project: { name: '张宅' }, items: [{ version_id: 'version-one', title: '确认版' }], recipients: [{ actor_id: 102 }] }),
    publishProjectPackage: async (_id, body) => { published = body; return { delivery_id: 'delivery-one', package_token: 'package-token' }; },
  });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._projectID = 'project-one';
  page.applyProject({ project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 }, members: [{ actor_id: 102 }], versions: [{ version_id: 'version-one', title: '确认版' }] });
  page.toggleVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  await page.previewPackage();
  assert.equal(page.data.step, 'preview');
  await page.publishPackage();
  assert.equal(page.data.step, 'shared');
  assert.equal(page.data.sharePath, '/pages/projectpackageview/projectpackageview?pps=package-token');
  assert.equal(page.data.historyDeliveries[0].delivery_id, 'delivery-one');
  assert.equal(published.preview_signature, 'preview-one');
});

test('package preview presents recipient profile without replacing the real actor id', async () => {
  const page = pageHarness('projectpackage', {
    mutationKey: prefix => prefix + '-key',
    saveProjectPackageDraft: async (_project, body) => ({ package_id: 'package-one', revision: 1, ...body }),
    previewProjectPackage: async () => ({
      package_id: 'package-one', revision: 1, preview_signature: 'preview-one',
      project: { name: '张宅' }, items: [{ version_id: 'version-one', title: '确认版' }], recipients: [{ actor_id: 102 }],
    }),
  });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._projectID = 'project-one';
  page.applyProject({
    project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 },
    members: [{ actor_id: 102, display_name: '张女士', avatar: 'https://public.example/avatar.png' }],
    versions: [{ version_id: 'version-one', title: '确认版' }],
  });
  page.toggleVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  await page.previewPackage();
  assert.equal(page.data.preview.recipients[0].actor_id, 102);
  assert.equal(page.data.preview.recipients[0].display_name, '张女士');
  assert.equal(page.data.preview.recipients[0].avatar, 'https://public.example/avatar.png');
});

test('package composer can preview saved notes without requiring a manual freeze first', async () => {
  let saved;
  const page = pageHarness('projectpackage', {
    mutationKey: prefix => prefix + '-key',
    saveProjectPackageDraft: async (_project, body) => { saved = body; return { package_id: 'package-note', revision: 1, ...body }; },
    previewProjectPackage: async () => ({ package_id: 'package-note', revision: 1, preview_signature: 'preview-note', project: { name: '张宅' }, items: [{ note_id: 'note-one', revision: 3, title: '平面方案', pending_freeze: true }], recipients: [{ actor_id: 102 }] }),
  });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._projectID = 'project-one';
  page.applyProject({ project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 }, members: [{ actor_id: 102 }], notes: [{ note_id: 'note-one', revision: 3, title: '平面方案' }], versions: [] });
  page.toggleNote({ currentTarget: { dataset: { id: 'note-one' } } });
  await page.previewPackage();
  assert.equal(saved.note_selections.length, 1);
  assert.equal(saved.note_selections[0].note_id, 'note-one');
  assert.equal(saved.note_selections[0].revision, 3);
  assert.equal(page.data.preview.items[0].pending_freeze, true);
});

test('package composer keeps one mutation key and expiry across a retry', async () => {
  const drafts = [], publishes = [];
  const page = pageHarness('projectpackage', {
    mutationKey: prefix => prefix + '-stable',
    saveProjectPackageDraft: async (_project, body) => { drafts.push(body); if (drafts.length === 1) throw new Error('response lost'); return { package_id: 'package-one', revision: 1 }; },
    previewProjectPackage: async () => ({ package_id: 'package-one', revision: 1, preview_signature: 'preview-one', project: {}, items: [], recipients: [] }),
    publishProjectPackage: async (_id, body) => { publishes.push(body); if (publishes.length === 1) throw new Error('response lost'); return { delivery_id: 'delivery-one', package_token: 'package-token' }; },
  });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._projectID = 'project-one';
  page.applyProject({ project: { project_id: 'project-one', name: '张宅', confirmer_id: 101 }, members: [{ actor_id: 101 }], versions: [{ version_id: 'version-one' }] });
  page.toggleVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  await page.previewPackage();
  await page.previewPackage();
  assert.equal(drafts[0].idempotency_key, drafts[1].idempotency_key);
  await page.publishPackage();
  await page.publishPackage();
  assert.equal(publishes[0].idempotency_key, publishes[1].idempotency_key);
  assert.equal(publishes[0].expires_at, publishes[1].expires_at);
});

test('invited package opens exact version and returns to directory in-page', async () => {
  const calls = [];
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackage: async token => { calls.push(['directory', token]); return { project: { name: '张宅' }, items: [{ version_id: 'version-one', title: '确认版' }] }; },
    getSharedProjectPackageVersion: async (token, version) => { calls.push(['version', token, version]); return { version: { version_id: version, body_format: 'plain', body: '固定正文', media: [] }, feedbacks: [], can_confirm: false }; },
  });
  page.onLoad({ pps: 'package-token' });
  await page.onShow();
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  assert.equal(page.data.pageView, 'version');
  assert.deepEqual(calls[1], ['version', 'package-token', 'version-one']);
  page.handleBack();
  assert.equal(page.data.pageView, 'directory');
});

test('opening a visible directory records only the directory, opening a version records that version', async () => {
  const views = [], rendered = [];
  const directory = { delivery: { delivery_id: 'delivery-1', sharer_id: 201 }, project: { name: '住宅项目' }, items: [{ version_id: 'v1' }, { version_id: 'v2' }] };
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackage: async () => directory,
    getSharedProjectPackageVersion: async (_token, id) => ({ package: directory, version: { version_id: id, body: '本次方案', media: [] } }),
    viewSharedProjectPackage: async (...args) => { views.push(args); },
    acknowledgeSharedProjectPackage() { assert.fail('opening a package must not sign a receipt'); },
    confirmSharedProjectPackageVersion() { assert.fail('opening a package must not confirm a version'); },
  }, { getStorageSync: key => key === 'userInfo' ? { id: 102 } : 'session-token' });
  page.onLoad({ pps: 'package-token' });
  page.setData = function(values, done) { Object.assign(this.data, values); if (done) rendered.push(done); };
  page.__privateNoteIdentity = { shareToken: 'package-token', token: 'session-token', userID: 102 };
  await page.onShow();
  assert.equal(views.length, 0);
  rendered.splice(0).forEach(done => done());
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(views.map(row => row.slice(0, 2)), [['package-token', '']]);
  await page.openVersion({ currentTarget: { dataset: { id: 'v2' } } });
  assert.equal(views.length, 1);
  rendered.splice(0).forEach(done => done());
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(views.map(row => row.slice(0, 2)), [['package-token', ''], ['package-token', 'v2']]);
  assert.notEqual(views[0][2], views[1][2]);
  assert.deepEqual(views.map(row => row[3]), [102, 102]);
  assert.ok(views.every(row => Number.isFinite(Date.parse(row[4]))));
  page.handleBack();
  await page.openVersion({ currentTarget: { dataset: { id: 'v1' } } });
  page.onHide();
  rendered.splice(0).forEach(done => done());
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(views.length, 2, 'a callback delivered while hidden cannot report an unseen version');
});

test('invited package streams videos and only downloads non-video media', async () => {
  const downloads = [], playbacks = [];
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackageVersion: async (_token, version) => ({
      version: { version_id: version, body_format: 'plain', body: '', cover: { media_id: 'cover-one', kind: 'image' }, media: [{ media_id: 'video-one', kind: 'video' }] },
      feedbacks: [], can_confirm: false,
    }),
    downloadSharedProjectPackageMedia: async (_token, _version, id) => { downloads.push(id); return '/tmp/' + id; },
    getSharedProjectPackageMediaPlayback: async (token, version, id) => { playbacks.push([token, version, id]); return { url: 'https://stream.example/' + id, expires_at: '2026-11-11T09:00:00Z' }; },
  });
  page.onLoad({ pps: 'package-token' });
  page._accountToken = 'session-token'; page._epoch = 1;
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  assert.deepEqual(downloads, ['cover-one']);
  assert.deepEqual(playbacks, [['package-token', 'version-one', 'video-one']]);
  assert.equal(page.data.media.find(item => item.kind === 'video').local_path, 'https://stream.example/video-one');
});

test('invited package shows the chosen cover of a video note', async () => {
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackageVersion: async (_token, version) => ({
      version: { version_id: version, body_format: 'article_v2', body: '{"schema":1,"presentation":"video","blocks":[{"kind":"video","media_id":"video-one"},{"kind":"paragraph","text":"跟随镜头看二层"}]}', cover: { media_id: 'cover-one', kind: 'image' }, media: [{ media_id: 'video-one', kind: 'video' }] },
      feedbacks: [], can_confirm: false,
    }),
    downloadSharedProjectPackageMedia: async (_token, _version, id) => '/tmp/' + id,
    getSharedProjectPackageMediaPlayback: async (_token, _version, id) => ({ url: 'https://stream.example/' + id, expires_at: '2026-11-11T09:00:00Z' }),
  });
  page.onLoad({ pps: 'package-token' });
  page._accountToken = 'session-token'; page._epoch = 1;
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  assert.equal(page.data.articleBlocks[0].kind, 'video');
  assert.equal(page.data.articleBlocks[0].poster, '/tmp/cover-one');
});

test('package video response from an old account generation is discarded', async () => {
  let finishPlayback;
  const pendingPlayback = new Promise(resolve => { finishPlayback = resolve; });
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackageVersion: async (_token, version) => ({ version: { version_id: version, body_format: 'plain', body: '', media: [{ media_id: 'video-one', kind: 'video' }] }, feedbacks: [], can_confirm: false }),
    getSharedProjectPackageMediaPlayback: async () => pendingPlayback,
  });
  page.onLoad({ pps: 'package-token' });
  page._accountToken = 'session-token'; page._epoch = 1;
  const opening = page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  await Promise.resolve();
  page.setToken('another-account');
  finishPlayback({ url: 'https://stream.example/stale-video' });
  await opening;
  assert.equal(page.data.media.length, 0);
  assert.equal(page.data.versionView, null);
});

test('package playback error is retryable with a newly issued video ticket', async () => {
  let ticket = 0;
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackageVersion: async (_token, version) => ({ version: { version_id: version, body_format: 'plain', body: '', media: [{ media_id: 'video-one', kind: 'video' }] }, feedbacks: [], can_confirm: false }),
    getSharedProjectPackageMediaPlayback: async () => ({ url: 'https://stream.example/ticket-' + (++ticket), expires_at: '2026-11-11T09:00:00Z' }),
  });
  page.onLoad({ pps: 'package-token' });
  page._accountToken = 'session-token'; page._epoch = 1;
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  page.onSharedNoteVideoError({ currentTarget: { dataset: { id: 'video-one' } } });
  assert.equal(page.data.media[0].local_path, '');
  assert.equal(page.data.mediaFailuresCount, 1);
  await page.retryMediaDownloads();
  assert.equal(page.data.media[0].local_path, 'https://stream.example/ticket-2');
  assert.equal(page.data.mediaFailuresCount, 0);
  const invited = fs.readFileSync(path.join(root, 'pages/projectpackageview/projectpackageview.wxml'), 'utf8');
  assert.match(invited, /handleVideoErrors: true/);
  assert.match(invited, /retryMediaDownloads/);
});

test('project package playback helper uses the version-bound POST route', async () => {
  const source = fs.readFileSync(path.join(root, 'utils/project-packages-api.js'), 'utf8');
  const calls = [], module = { exports: {} };
  vm.runInNewContext(source, { module, exports: module.exports, wx: {}, require(id) {
    if (id === './phase3-api') return { request: async (...args) => { calls.push(args); return { url: '/api/v1/shared-video/ticket?sig=short' }; }, mutationKey() {}, ORIGIN: 'https://api.jiadilingguang.com', authHeaders() {} };
    throw new Error(`unexpected require ${id}`);
  }, Promise, Object, String, Error, encodeURIComponent });
  const playback = await module.exports.getSharedProjectPackageMediaPlayback('package-token', 'version-one', 'video-one');
  assert.equal(calls[0][0], '/api/v1/miniprogram/project-packages/shared/package-token/versions/version-one/media/video-one/playback');
  assert.equal(calls[0][1], 'POST');
  assert.equal(Object.keys(calls[0][2]).length, 0);
  assert.equal(playback.url, 'https://api.jiadilingguang.com/api/v1/shared-video/ticket?sig=short');
});

test('new package templates keep the workflow compact and avoid fake file-package claims', () => {
  const composer = fs.readFileSync(path.join(root, 'pages/projectpackage/projectpackage.wxml'), 'utf8');
  const invited = fs.readFileSync(path.join(root, 'pages/projectpackageview/projectpackageview.wxml'), 'utf8');
  assert.match(composer, /分享内容/);
  assert.match(composer, /预览分享/);
  assert.match(invited, /pageView === 'directory'/);
  assert.match(invited, /pageView === 'version'/);
  assert.doesNotMatch(composer + invited, /一键生成所有文件|自动选择全部成员|Word资料包/);
});

test('invited package clears visible input on hide and restores it only for the same authorized version', async () => {
  let reads = 0;
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackage: async () => { reads += 1; return { delivery: { delivery_id: 'delivery-one' }, project: { name: '张宅' }, items: [{ version_id: 'version-one' }] }; },
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] } }),
  });
  page.onLoad({ pps: 'package-token' });
  await page.onShow();
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  page.setFeedbackText({ detail: { value: '尚未提交的修改意见' } });
  page.setSatisfaction({ detail: { value: 'needs_adjustment' } });
  page.setData({ busy: true });
  page.onHide();
  assert.equal(page.data.directory, null);
  assert.equal(page.data.versionView, null);
  assert.equal(page.data.feedbackText, '');
  assert.equal(page.data.satisfaction, '');
  assert.equal(page.data.busy, false);
  await page.onShow();
  assert.equal(reads, 2);
  assert.equal(page.data.feedbackText, '');
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  assert.equal(page.data.feedbackText, '尚未提交的修改意见');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
});

test('package feedback retries one key and does not erase text typed while saving', async () => {
  const keys = [];
  let finish;
  const pending = new Promise(resolve => { finish = resolve; });
  const page = pageHarness('projectpackageview', {
    mutationKey: prefix => prefix + '-' + (keys.length + 1),
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: [] }),
    addSharedProjectPackageFeedback: async (_token, _version, text, _rating, key) => {
      keys.push(key);
      if (keys.length === 1) throw new Error('response lost');
      await pending;
      return { feedback_id: 'feedback-one', text };
    },
  });
  page.onLoad({ pps: 'package-token' });
  page._epoch = 1; page._accountToken = 'session-token';
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  page.setFeedbackText({ detail: { value: '原意见' } });
  page.setSatisfaction({ detail: { value: 'needs_adjustment' } });
  await page.submitFeedback();
  const saving = page.submitFeedback();
  page.setFeedbackText({ detail: { value: '请求期间新输入' } });
  finish();
  await saving;
  assert.equal(keys[0], keys[1]);
  assert.equal(page.data.feedbackText, '请求期间新输入');
});

test('package confirmation retry keeps one key', async () => {
  const confirmationKeys = [];
  const page = pageHarness('projectpackageview', {
    mutationKey: prefix => prefix + '-' + (confirmationKeys.length + 1),
    getSharedProjectPackageVersion: async (_token, version) => ({ version: { version_id: version, body_format: 'plain', body: '', media: [] }, feedbacks: [], can_confirm: true }),
    confirmSharedProjectPackageVersion: async (_token, _version, key) => { confirmationKeys.push(key); if (confirmationKeys.length === 1) throw new Error('response lost'); return { confirmation_id: 'confirmation-one' }; },
  });
  page.onLoad({ pps: 'package-token' });
  page._epoch = 1; page._accountToken = 'session-token';
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  await page.confirmVersion();
  await page.confirmVersion();
  assert.equal(confirmationKeys[0], confirmationKeys[1]);
});

test('package manager revalidates on foreground, preserves valid selection, drops old share, and exposes revoke history', async () => {
  let projectReads = 0, historyReads = 0, revoked = '';
  const detail = { project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 }, members: [{ actor_id: 102 }], versions: [{ version_id: 'version-one' }] };
  const page = pageHarness('projectpackage', {
    getProjectPackageProject: async () => { projectReads += 1; return detail; },
    getProjectPackageHistory: async () => { historyReads += 1; return { deliveries: [{ delivery_id: 'delivery-one', revoked: false, recipient_ids: [102], items: [{ version_id: 'version-one' }] }], receipts: [] }; },
    revokeProjectPackageDelivery: async id => { revoked = id; },
  });
  page.onLoad({ project_id: 'project-one' });
  await page.onShow();
  page.toggleVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  page.setData({ step: 'shared', delivery: { delivery_id: 'old-delivery' }, sharePath: '/pages/projectpackageview/projectpackageview?pps=old-token' });
  page.onHide();
  assert.equal(page.data.sharePath, '');
  await page.onShow();
  assert.equal(projectReads, 2);
  assert.equal(historyReads, 2);
  assert.equal(page.data.selectedVersionIDs.join(','), 'version-one');
  assert.equal(page.data.step, 'select');
  await page.revokeDelivery({ currentTarget: { dataset: { id: 'delivery-one' } } });
  assert.equal(revoked, 'delivery-one');
  assert.equal(page.data.historyDeliveries[0].revoked, true);
  const template = fs.readFileSync(path.join(root, 'pages/projectpackage/projectpackage.wxml'), 'utf8');
  assert.match(template, /historyDeliveries/);
  assert.match(template, /revokeDelivery/);
});

test('foreground authorization failure removes cached invited and manager data', async () => {
  let invitedReads = 0;
  const invited = pageHarness('projectpackageview', {
    getSharedProjectPackage: async () => {
      invitedReads += 1;
      if (invitedReads > 1) throw Object.assign(new Error('access revoked'), { statusCode: 403 });
      return { project: { name: '张宅' }, items: [{ version_id: 'version-one' }] };
    },
  });
  invited.onLoad({ pps: 'package-token' });
  await invited.onShow();
  invited.onHide();
  await invited.onShow();
  assert.equal(invited.data.directory, null);
  assert.equal(invited.data.error, '该分享资料暂不可访问。');

  let managerReads = 0;
  const manager = pageHarness('projectpackage', {
    getProjectPackageProject: async () => {
      managerReads += 1;
      if (managerReads > 1) throw new Error('designer access revoked');
      return { project: { project_id: 'project-one', name: '张宅' }, members: [], versions: [{ version_id: 'version-one' }] };
    },
    getProjectPackageHistory: async () => ({ deliveries: [], receipts: [] }),
  });
  manager.onLoad({ project_id: 'project-one' });
  await manager.onShow();
  manager.toggleVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  manager.onHide();
  await manager.onShow();
  assert.equal(manager.data.project, null);
  assert.equal(manager.data.selectedVersionIDs.length, 0);
  assert.equal(manager.data.error, 'designer access revoked');
});

test('history outage does not block an otherwise authorized package manager', async () => {
  const manager = pageHarness('projectpackage', {
    getProjectPackageProject: async () => ({ project: { project_id: 'project-one', name: '张宅' }, members: [], versions: [{ version_id: 'version-one' }] }),
    getProjectPackageHistory: async () => { throw new Error('history unavailable'); },
  });
  manager.onLoad({ project_id: 'project-one' });
  await manager.onShow();
  assert.equal(manager.data.project.project_id, 'project-one');
  assert.equal(manager.data.loading, false);
  assert.match(manager.data.notice, /分享记录/);
});

test('package media failure keeps valid text, feedback replies and permits per-asset retry', async () => {
  let failing = true;
  const version = { version_id: 'version-one', body_format: 'plain', body: '可阅读正文', media: [{ media_id: 'image-one', kind: 'image' }] };
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackageVersion: async () => ({ version, feedbacks: [{ feedback_id: 'feedback-one', text: '请修改', resolved: true }], resolutions: [{ feedback_id: 'feedback-one', reply: '已调整门厅' }] }),
    downloadSharedProjectPackageMedia: async () => { if (failing) throw Object.assign(new Error('临时图片失败'), { statusCode: 404 }); return '/tmp/recovered.jpg'; },
  });
  page.onLoad({ pps: 'package-token' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._packageToken = 'package-token';
  await page.openVersion({ currentTarget: { dataset: { id: 'version-one' } } });
  assert.equal(page.data.pageView, 'version');
  assert.equal(page.data.versionView.version.body, '可阅读正文');
  assert.equal(page.data.versionView.feedbacks[0].resolution_reply, '已调整门厅');
  assert.equal(page.data.mediaFailuresCount, 1);
  failing = false; await page.retryMediaDownloads();
  assert.equal(page.data.mediaFailuresCount, 0); assert.equal(page.data.media[0].local_path, '/tmp/recovered.jpg');
});

test('leaving package version before its request returns does not reopen the private version', async () => {
  let release;
  const page = pageHarness('projectpackageview', { getSharedProjectPackageVersion: () => new Promise(resolve => { release = resolve; }) });
  page.onLoad({ pps: 'package-token' }); page._accountToken = 'session-token'; page._epoch = 1;
  const pending = page.openVersion({ currentTarget: { dataset: { id: 'v1' } } });
  page.handleBack(); release({ version: { version_id: 'v1', body: '旧正文', body_format: 'plain', media: [] } }); await pending;
  assert.equal(page.data.versionView, null); assert.equal(page.data.pageView, 'directory');
});


async function feedbackReader(overrides = {}) {
  let sequence = 0;
  const page = pageHarness('projectpackageview', Object.assign({
    mutationKey: () => 'feedback-request-' + (++sequence),
    getSharedProjectPackage: async () => ({ delivery: { delivery_id: 'delivery-one' }, project: { name: '项目' }, items: [{ version_id: 'version-a' }, { version_id: 'version-b' }] }),
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: [] }),
    addSharedProjectPackageFeedback: async (_token, _version, text) => ({ feedback_id: 'feedback-one', text }),
  }, overrides));
  page.onLoad({ pps: 'package-token' });
  await page.onShow();
  await page.openVersion({ currentTarget: { dataset: { id: 'version-a' } } });
  return page;
}

const openFeedbackVersion = (page, id) => page.openVersion({ currentTarget: { dataset: { id } } });

test('package feedback drafts and ratings never cross versions after backgrounding', async () => {
  const submitted = [];
  const page = await feedbackReader({ addSharedProjectPackageFeedback: async (_token, version, text, satisfaction) => { submitted.push({ version, text, satisfaction }); return { feedback_id: 'feedback-b', text }; } });
  page.setFeedbackText({ detail: { value: '请修改方案 A 的入户门' } });
  page.setSatisfaction({ detail: { value: 'needs_adjustment' } });
  page.onHide(); await page.onShow();
  await openFeedbackVersion(page, 'version-b');
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
  await page.submitFeedback(); assert.equal(submitted.length, 0);
  page.setFeedbackText({ detail: { value: '方案 B 的客厅很满意' } });
  page.setSatisfaction({ detail: { value: 'very_satisfied' } });
  page.handleBack(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, '请修改方案 A 的入户门'); assert.equal(page.data.satisfaction, 'needs_adjustment');
  page.handleBack(); await openFeedbackVersion(page, 'version-b');
  assert.equal(page.data.feedbackText, '方案 B 的客厅很满意'); assert.equal(page.data.satisfaction, 'very_satisfied');
  await page.submitFeedback();
  assert.deepEqual(submitted, [{ version: 'version-b', text: '方案 B 的客厅很满意', satisfaction: 'very_satisfied' }]);
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
});

test('package feedback drafts and retry keys are discarded on account changes', async () => {
  const submissions = [];
  const page = await feedbackReader({ addSharedProjectPackageFeedback: async (_token, version, text, satisfaction, key) => { submissions.push({ version, text, satisfaction, key }); throw new Error('response lost'); } });
  page.setFeedbackText({ detail: { value: '相同意见' } }); page.setSatisfaction({ detail: { value: 'unsatisfied' } });
  await page.submitFeedback();
  page.onHide(); page.setToken('another-account'); await page.onShow(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
  page.setFeedbackText({ detail: { value: '相同意见' } }); page.setSatisfaction({ detail: { value: 'unsatisfied' } });
  await page.submitFeedback();
  assert.notEqual(submissions[0].key, submissions[1].key);
  page.onHide(); page.setToken('session-token'); await page.onShow(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
});

test('package feedback retry keys remain independent when alternating versions', async () => {
  const submissions = [];
  const page = await feedbackReader({ addSharedProjectPackageFeedback: async (_token, version, text, _satisfaction, key) => { submissions.push({ version, text, key }); throw new Error('response lost'); } });
  page.setFeedbackText({ detail: { value: '方案 A 意见' } }); await page.submitFeedback();
  page.handleBack(); await openFeedbackVersion(page, 'version-b');
  page.setFeedbackText({ detail: { value: '方案 B 意见' } }); await page.submitFeedback();
  page.handleBack(); await openFeedbackVersion(page, 'version-a'); await page.submitFeedback();
  assert.equal(submissions[0].key, submissions[2].key);
  assert.notEqual(submissions[0].key, submissions[1].key);
  assert.equal(submissions[2].text, '方案 A 意见');
});

test('late feedback response cannot append to a different version or erase its draft', async () => {
  let finish;
  const page = await feedbackReader({ addSharedProjectPackageFeedback: () => new Promise(resolve => { finish = resolve; }) });
  page.setFeedbackText({ detail: { value: '方案 A 意见' } });
  const pending = page.submitFeedback();
  page.handleBack(); await openFeedbackVersion(page, 'version-b');
  page.setFeedbackText({ detail: { value: '方案 B 意见' } }); page.setSatisfaction({ detail: { value: 'very_satisfied' } });
  finish({ feedback_id: 'feedback-a', text: '方案 A 意见' }); await pending;
  assert.equal(page.data.versionView.version.version_id, 'version-b');
  assert.equal(page.data.versionView.feedbacks.length, 0);
  assert.equal(page.data.feedbackText, '方案 B 意见'); assert.equal(page.data.satisfaction, 'very_satisfied');
});

test('package feedback refuses a draft whose bound version differs from the displayed version', async () => {
  let calls = 0;
  const page = await feedbackReader({ addSharedProjectPackageFeedback: async () => { calls += 1; return { feedback_id: 'wrong-version' }; } });
  page.setFeedbackText({ detail: { value: '方案 A 意见' } });
  page.setData({ versionView: { package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: 'version-b' }, feedbacks: [] } });
  await page.submitFeedback();
  assert.equal(calls, 0);
});

test('package access revocation clears retained feedback before a later reauthorization', async () => {
  let revoked = false;
  const page = await feedbackReader({ getSharedProjectPackage: async () => {
    if (revoked) throw Object.assign(new Error('revoked'), { statusCode: 403 });
    return { delivery: { delivery_id: 'delivery-one' }, project: { name: '项目' }, items: [{ version_id: 'version-a' }] };
  } });
  page.setFeedbackText({ detail: { value: '撤权前意见' } }); page.setSatisfaction({ detail: { value: 'unsatisfied' } });
  page.onHide(); revoked = true; await page.onShow();
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
  revoked = false; await page.onShow(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
});

test('package feedback ratings render the restored version-specific selection', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectpackageview/projectpackageview.wxml'), 'utf8');
  for (const rating of ['very_satisfied', 'needs_adjustment', 'unsatisfied']) {
    assert.ok(template.includes(`checked="{{satisfaction === '${rating}'}}"`));
  }
});


test('package feedback drafts remain bound to their delivery even when the version is identical', async () => {
  let delivery = 'delivery-one';
  const page = await feedbackReader({
    getSharedProjectPackage: async () => ({ delivery: { delivery_id: delivery }, project: { name: '项目' }, items: [{ version_id: 'version-a' }] }),
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: delivery } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: [] }),
  });
  page.setFeedbackText({ detail: { value: '第一次交付意见' } }); page.setSatisfaction({ detail: { value: 'needs_adjustment' } });
  page.onHide(); delivery = 'delivery-two'; await page.onShow(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
});

test('revoked feedback submission clears drafts before reauthorization', async () => {
  const page = await feedbackReader({ addSharedProjectPackageFeedback: async () => { throw Object.assign(new Error('revoked'), { statusCode: 403 }); } });
  page.setFeedbackText({ detail: { value: '未提交意见' } }); page.setSatisfaction({ detail: { value: 'unsatisfied' } });
  await page.submitFeedback();
  assert.equal(page.data.versionView, null); assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
  await page.onShow(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.satisfaction, '');
});

test('a late confirmation cannot mark another package version', async () => {
  let finish;
  const page = await feedbackReader({
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: [], can_confirm: true }),
    confirmSharedProjectPackageVersion: () => new Promise(resolve => { finish = resolve; }),
  });
  const pending = page.confirmVersion();
  page.handleBack(); await openFeedbackVersion(page, 'version-b');
  finish({ confirmation_id: 'confirmation-a' }); await pending;
  assert.equal(page.data.versionView.version.version_id, 'version-b');
  assert.equal(page.data.confirmed, false);
  assert.equal(page.data.versionView.confirmation, undefined);
});


test('late failed package version load cannot clear a newer version or its feedback', async () => {
  let rejectOld, deferred = false;
  const page = await feedbackReader({ getSharedProjectPackageVersion: async (_token, version) => {
    if (version === 'version-a' && deferred) return new Promise((_resolve, reject) => { rejectOld = reject; });
    return { package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: [] };
  } });
  deferred = true;
  const stale = openFeedbackVersion(page, 'version-a');
  page.handleBack(); await openFeedbackVersion(page, 'version-b');
  page.setFeedbackText({ detail: { value: '方案 B 意见' } });
  rejectOld(Object.assign(new Error('old version revoked'), { statusCode: 403 })); await stale;
  assert.equal(page.data.versionView.version.version_id, 'version-b');
  assert.equal(page.data.feedbackText, '方案 B 意见'); assert.equal(page.data.error, '');
});

test('feedback completed while hidden retries the same key without duplicating the returned history', async () => {
  const submittedKeys = [];
  const feedback = { feedback_id: 'feedback-a', text: '方案 A 意见' };
  let finish, saved = false;
  const page = await feedbackReader({
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: saved ? [feedback] : [] }),
    addSharedProjectPackageFeedback: async (_token, _version, _text, _satisfaction, key) => {
      submittedKeys.push(key);
      if (!saved) await new Promise(resolve => { finish = resolve; });
      return feedback;
    },
  });
  page.setFeedbackText({ detail: { value: '方案 A 意见' } });
  const pending = page.submitFeedback(); page.onHide(); saved = true; finish(); await pending;
  await page.onShow(); await openFeedbackVersion(page, 'version-a');
  assert.equal(page.data.feedbackText, '方案 A 意见');
  await page.submitFeedback();
  assert.equal(submittedKeys[0], submittedKeys[1]);
  assert.equal(page.data.versionView.feedbacks.length, 1);
  assert.equal(page.data.feedbackText, '');
});


test('media authorization loss invalidates an already-pending package confirmation', async () => {
  let finish;
  const page = await feedbackReader({
    getSharedProjectPackageVersion: async (_token, version) => ({ package: { delivery: { delivery_id: 'delivery-one' } }, version: { version_id: version, body_format: 'plain', media: [] }, feedbacks: [], can_confirm: true }),
    confirmSharedProjectPackageVersion: () => new Promise(resolve => { finish = resolve; }),
    downloadSharedProjectPackageMedia: async () => { throw Object.assign(new Error('access revoked'), { statusCode: 403 }); },
  });
  page.setFeedbackText({ detail: { value: '受保护的意见' } });
  page.setData({ media: [{ media_id: 'failed-image', kind: 'image', local_path: '', preview_error: 'failed' }] });
  const pending = page.confirmVersion();
  await page.retryMediaDownloads();
  finish({ confirmation_id: 'stale-confirmation' }); await pending;
  assert.equal(page.data.versionView, null); assert.equal(page.data.confirmed, false);
  assert.equal(page.data.feedbackText, ''); assert.equal(page.data.error, 'access revoked');
});


function tapProjectRetry(page) {
  const template = fs.readFileSync(path.join(root, 'pages/projectpackage/projectpackage.wxml'), 'utf8');
  const handler = template.match(/wx:elif="\{\{error\}\}"[^\n]*bindtap="([^"]+)"/)[1];
  return page[handler]({ type: 'tap', timeStamp: 123, target: { id: '', dataset: {} }, currentTarget: { id: '', dataset: {} }, detail: { x: 20, y: 40 } });
}

test('package error retry handles a real tap event after the project service recovers', async () => {
  let failing = true;
  const page = pageHarness('projectpackage', {
    getProjectPackageProject: async () => {
      if (failing) throw Object.assign(new Error('暂时无法连接'), { networkError: true });
      return { project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 }, members: [{ actor_id: 102 }], versions: [{ version_id: 'version-one' }] };
    },
    getProjectPackageHistory: async () => ({ deliveries: [], receipts: [] }),
  });
  page.onLoad({ project_id: 'project-one' }); await page.onShow();
  assert.equal(page.data.error, '暂时无法连接');
  failing = false; await tapProjectRetry(page);
  assert.equal(page.data.error, ''); assert.equal(page.data.loading, false);
  assert.equal(page.data.project.project_id, 'project-one');
});

test('package retry preserves prior selections through a transient outage and removes unavailable choices', async () => {
  let failing = false, removed = false;
  const page = pageHarness('projectpackage', {
    getProjectPackageProject: async () => {
      if (failing) throw Object.assign(new Error('service unavailable'), { statusCode: 503 });
      return {
        project: { project_id: 'project-one', name: '张宅', confirmer_id: 102 },
        notes: [{ note_id: 'note-one', revision: 1 }, ...(!removed ? [{ note_id: 'note-removed', revision: 1 }] : [])],
        versions: [{ version_id: 'version-one' }, ...(!removed ? [{ version_id: 'version-removed' }] : [])],
        members: [{ actor_id: 101 }, { actor_id: 102 }, ...(!removed ? [{ actor_id: 103 }] : [])],
      };
    },
    getProjectPackageHistory: async () => ({ deliveries: [], receipts: [] }),
  });
  page.onLoad({ project_id: 'project-one' }); await page.onShow();
  page.setData({ selectedNoteIDs: ['note-one', 'note-removed'], selectedVersionIDs: ['version-one', 'version-removed'], selectedRecipientIDs: [101, 103] });
  page.onHide(); failing = true; await page.onShow();
  assert.equal(page.data.project, null); assert.equal(page.data.error, 'service unavailable');
  assert.deepEqual(Array.from(page.data.selectedNoteIDs), ['note-one', 'note-removed']);
  failing = false; removed = true; await tapProjectRetry(page);
  assert.equal(page.data.error, '');
  assert.deepEqual(Array.from(page.data.selectedNoteIDs), ['note-one']);
  assert.deepEqual(Array.from(page.data.selectedVersionIDs), ['version-one']);
  assert.deepEqual(Array.from(page.data.selectedRecipientIDs), [101]);
  assert.equal(page.data.notes[0].selected, true); assert.equal(page.data.versions[0].selected, true);
  assert.equal(page.data.members[0].selected, true); assert.equal(page.data.members[1].selected, false);
});

test('project loading defensively ignores malformed selection arguments', async () => {
  const page = pageHarness('projectpackage', {
    getProjectPackageProject: async () => ({ project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', revision: 1 }], versions: [{ version_id: 'version-one' }], members: [{ actor_id: 101 }] }),
    getProjectPackageHistory: async () => ({ deliveries: [], receipts: [] }),
  });
  page.onLoad({ project_id: 'project-one' }); await page.onShow();
  for (const malformed of [{ type: 'tap', currentTarget: { dataset: {} } }, { noteIDs: 'note-one', versionIDs: [], recipientIDs: [] }, { noteIDs: [], versionIDs: null, recipientIDs: [101] }]) {
    page.setData({ selectedNoteIDs: ['note-one'], selectedVersionIDs: ['version-one'], selectedRecipientIDs: [101] });
    await page.loadProject(malformed, false);
    assert.equal(page.data.error, '');
    assert.deepEqual(Array.from(page.data.selectedNoteIDs), ['note-one']);
    assert.deepEqual(Array.from(page.data.selectedVersionIDs), ['version-one']);
    assert.deepEqual(Array.from(page.data.selectedRecipientIDs), [101]);
  }
});

test('project authorization failure clears selections instead of retaining them for retry', async () => {
  for (const statusCode of [401, 403, 404]) {
    let forbidden = false;
    const page = pageHarness('projectpackage', {
      getProjectPackageProject: async () => {
        if (forbidden) throw Object.assign(new Error('项目暂不可访问'), { statusCode });
        return { project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', revision: 1 }], versions: [{ version_id: 'version-one' }], members: [{ actor_id: 101 }] };
      },
      getProjectPackageHistory: async () => ({ deliveries: [], receipts: [] }),
    });
    page.onLoad({ project_id: 'project-one' }); await page.onShow();
    page.setData({ selectedNoteIDs: ['note-one'], selectedVersionIDs: ['version-one'], selectedRecipientIDs: [101] });
    page.onHide(); forbidden = true; await page.onShow();
    assert.equal(page.data.project, null);
    assert.equal(page.data.selectedNoteIDs.length, 0); assert.equal(page.data.selectedVersionIDs.length, 0); assert.equal(page.data.selectedRecipientIDs.length, 0);
  }
});

test('project retry rechecks a changed account before loading its selections', async () => {
  const page = pageHarness('projectpackage', {
    getProjectPackageProject: async () => ({ project: { project_id: 'project-one', confirmer_id: 102 }, notes: [{ note_id: 'note-one', revision: 1 }], versions: [{ version_id: 'version-one' }], members: [{ actor_id: 101 }, { actor_id: 102 }] }),
    getProjectPackageHistory: async () => ({ deliveries: [], receipts: [] }),
  });
  page.onLoad({ project_id: 'project-one' }); await page.onShow();
  page.setData({ selectedNoteIDs: ['note-one'], selectedVersionIDs: ['version-one'], selectedRecipientIDs: [101], error: '暂时无法连接' });
  page.setToken('new-account'); await tapProjectRetry(page);
  assert.equal(page.data.error, ''); assert.equal(page.data.loading, false);
  assert.equal(page.data.selectedNoteIDs.length, 0); assert.equal(page.data.selectedVersionIDs.length, 0);
  assert.deepEqual(Array.from(page.data.selectedRecipientIDs), [102]);
});

test('目录重新验证后补报断网前显示的资料包版本，保留原时间与编号', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1000 });
  const views = [], directory = { delivery: { delivery_id: 'delivery-3', sharer_id: 201 }, items: [{ version_id: 'v3' }] };
  const page = pageHarness('projectpackageview', {
    getSharedProjectPackage: async () => directory,
    getSharedProjectPackageVersion: async (_token, id) => ({ package: directory, version: { version_id: id, body: '第三版', media: [] } }),
    viewSharedProjectPackage: async (...args) => {
      views.push(args);
      if (views.length === 2) throw new Error('offline');
    },
  }, { getStorageSync: key => key === 'userInfo' ? { id: 102 } : 'session-token' });
  page.onLoad({ pps: 'package-token' });
  page.__privateNoteIdentity = { shareToken: 'package-token', token: 'session-token', userID: 102 };
  await page.onShow();
  await page.openVersion({ currentTarget: { dataset: { id: 'v3' } } });
  await new Promise(setImmediate);
  page.onHide();
  assert.equal(page.data.versionView, null);
  await page.onShow();
  assert.equal(page.data.pageView, 'directory');
  t.mock.timers.tick(1000);
  await new Promise(setImmediate);
  assert.deepEqual(views.map(row => row[1]), ['', 'v3', 'v3']);
  assert.deepEqual(views[2], views[1]);
});
