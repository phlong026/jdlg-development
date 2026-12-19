'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { createRequire } = require('node:module');

const root = path.join(__dirname, '../miniprogram');
const reader = path.join(root, 'pages/projectnoteview/projectnoteview');

function loadReader(api, wxOverrides = {}) {
  let definition;
  const requirePage = createRequire(reader + '.js');
  const wx = {
    getStorageSync: key => key === 'token' ? 'test-session' : '',
    getWindowInfo: () => ({ windowWidth: 390, windowHeight: 844 }),
    hideShareMenu() {},
    ...wxOverrides,
  };
  vm.runInNewContext(fs.readFileSync(reader + '.js', 'utf8'), {
    wx, setTimeout, clearTimeout,
    Page(options) { definition = options; },
    require(id) { return id === '../../utils/phase3-api' ? api : id === '../../utils/project-member-api' && api.member ? api.member : requirePage(id); },
  });
  return Object.assign(definition, { setData(values, done) { Object.assign(this.data, values); if (done) done(); } });
}

const version = {
  version_id: 'version-one',
  title: '设计方案',
  revision: 3,
  body_format: 'article_v2',
  body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [
    { kind: 'image', media_id: 'a', caption: '庭院整体' },
    { kind: 'image', media_id: 'b', caption: '入户动线' },
    { kind: 'paragraph', text: '方案正文' },
  ] }),
  media: [{ media_id: 'a', kind: 'image' }, { media_id: 'b', kind: 'image' }],
};
const view = { project: { name: '林宅改造' }, share: { share_id: 'share-one' }, version };

test('touch swiping loads the next image when WeChat returns no viewport geometry', async () => {
  const downloads = [];
  let probes = [{ top: 140, bottom: 350, dataset: { gallery: 'note-gallery-0' } }];
  const page = loadReader({
    getSharedProjectNote: async () => view,
    downloadSharedProjectNoteMedia: async (_, id, _identity, requestedVersion, variant) => {
      downloads.push([id, requestedVersion, variant]);
      return '/tmp/' + id + '.jpg';
    },
  }, {
    createSelectorQuery() {
      return { selectAll() { return this; }, fields(_options, done) { this.done = done; return this; }, exec() { this.done(probes); } };
    },
  });
  page.onLoad({ pns: 'private-link-one' });
  await page.loadShared();
  assert.deepEqual(downloads, [['a', 'version-one', 'preview']]);

  probes = [];
  await page.onNoteGalleryChange({ currentTarget: { dataset: { key: 'note-gallery-0' } }, detail: { current: 1, source: 'touch' } });
  assert.equal(page.data.galleryPositions['note-gallery-0'], 1);
  assert.deepEqual(downloads, [['a', 'version-one', 'preview'], ['b', 'version-one', 'preview']]);
  assert.equal(page.data.articleBlocks[0].items[1].local_path, '/tmp/b.jpg');
  assert.equal(page.data.articleBlocks[0].items[1].caption, '入户动线', '源图注仍可用于发送预览');
});

test('owner full-screen opens the selected gallery slide and loads other images only when shown', async () => {
  const downloads = [];
  let galleryOptions;
  let closes = 0;
  const page = loadReader({
    getSharedProjectNote: async () => view,
    downloadSharedProjectNoteMedia: async (token, id, identity, versionID, variant) => {
      downloads.push([token, id, identity?.actor_id, versionID, variant]);
      return '/tmp/' + id + '-' + (variant || 'original') + '.jpg';
    },
  }, { getStorageSync: key => key === 'token' ? 'test-session' : key === 'userInfo' ? { id: 101 } : '' });
  page.selectComponent = selector => selector === '#projectNoteImageGallery' && {
    open: async options => {
      galleryOptions = options;
      await options.load(options.currentID, 'original');
    },
    close: () => { closes++; },
  };
  page.onLoad({ pns: 'private-link-one' });
  await page.loadShared();
  downloads.length = 0;
  const group = page.data.articleBlocks[0], selected = group.items[1];
  await page.openImage({ currentTarget: { dataset: { id: selected.media_id, gallery: group.key, galleryItem: selected.galleryItemKey } } });
  assert.ok(galleryOptions, 'the gallery tap must open the full-screen carousel');
  assert.equal(galleryOptions.currentID, selected.galleryItemKey);
  assert.equal(galleryOptions.startOriginal, true);
  assert.equal(galleryOptions.images.map(image => image.id).join(','), group.items.map(image => image.galleryItemKey).join(','));
  assert.equal(galleryOptions.images[0].preview, '/tmp/a-preview.jpg');
  assert.deepEqual(downloads, [['private-link-one', 'b', 101, 'version-one', undefined]]);
  await galleryOptions.load(group.items[0].galleryItemKey, 'preview');
  assert.deepEqual(downloads[1], ['private-link-one', 'a', 101, 'version-one', 'preview']);

  const before = closes;
  page.onHide();
  assert.equal(closes, before + 1);
  assert.equal(galleryOptions.isCurrent(), false);
  await assert.rejects(galleryOptions.load(group.items[0].galleryItemKey, 'preview'), /已过期/);
  assert.equal(downloads.length, 2);
});

test('owner activity expands on demand and stays pinned to the displayed version', async () => {
  const history = [];
  const page = loadReader({
    getSharedProjectNote: async () => ({ ...view, version: { ...version, body_format: 'plain', body: '正文', media: [] } }),
    getSharedProjectNoteHistory: async (token, type, request) => { history.push([token, type, request.version_id]); return { items: [] }; },
  });
  page.onLoad({ pns: 'private-link-one' });
  await page.loadShared();
  assert.equal(page.data.readerPanel, '');
  assert.deepEqual(history, []);
  await page.toggleReaderActivity();
  assert.equal(page.data.readerPanel, 'activity');
  assert.deepEqual(history, [['private-link-one', 'feedbacks', 'version-one']]);
  await page.toggleReaderActivity();
  assert.equal(page.data.readerPanel, '');
  page.setData({ canReturnToEditor: true });
  await page.toggleReaderActivity();
  assert.equal(page.data.readerPanel, '');
});

test('the owner viewer keeps native image swiping, hides captions, and puts resources after the document', () => {
  const template = fs.readFileSync(reader + '.wxml', 'utf8');
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  const gallery = document.slice(document.indexOf('<template name="note-gallery">'), document.indexOf('<template name="note-document">'));
  assert.match(template, /ownerGallery: !canReturnToEditor/);
  assert.match(gallery, /<swiper[^>]+bindchange="onNoteGalleryChange"/);
  assert.match(gallery, /note-gallery-count/);
  assert.match(gallery, /wx:if="{{!ownerGallery && gallery.hasCaptions}}"/);
  assert.match(document, /wx:if="{{item.caption && \(!ownerGallery \|\| item.kind !== 'image'\)}}"/);
  assert.ok(template.indexOf('class="reader-document"') < template.indexOf('class="reader-resources"'));
  assert.match(template, /readerPanel === 'activity'[\s\S]*bindtap="loadActivityHistory"/);
});

test('项目目录不记阅读，成员正文展示只登记一次，换号与撤权不补报', async () => {
  const calls = [];
  const member = {
    directory: async () => ({ versions: [version] }),
    version: async () => ({ project: { project_id: 'project-one', designer_id: 11 }, version: { ...version, body_format: 'plain', body: '正文', media: [] } }),
    view: async (...args) => calls.push(args),
  };
  let token = 'session-101';
  const page = loadReader({ member }, { getStorageSync: k => k === 'token' ? token : { id: 101, token } });
  page.onLoad({ project_id: 'project-one' });
  await page.onShow();
  assert.equal(calls.length,0);
  const open = () => page.openMemberVersion({currentTarget:{dataset:{id:version.version_id}}});
  await open(); await new Promise(setImmediate);
  assert.deepEqual(calls[0].slice(0,2),['project-one',version.version_id]);
  assert.equal(calls[0][3],101);
  assert.ok(Number.isFinite(Date.parse(calls[0][4])));
  await page.reportNamedView(page._epoch,page.data.view);
  assert.equal(calls.length,1);
  await page.backToMemberDirectory(); await open(); await new Promise(setImmediate);
  assert.equal(calls.length,2);assert.notEqual(calls[0][2],calls[1][2]);
  token='different';
  assert.equal(page.namedViewAttempt(page.data.view,page._epoch),null);
  token='session-101';page._accessVerified=false;
  assert.equal(page.namedViewAttempt(page.data.view,page._epoch),null);
});

for (const source of ['member', 'share']) {
  test(source + ' 已显示后卸载页面，仅在原账号时限内补报，拒绝后停止', async t => {
    t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1000 });
    for (const change of ['none', 'account', 'session', 'expired']) {
      const views = [];
      let token = 's1', actor = 101, rejectView;
      const send = (...args) => {
        views.push(args);
        if (views.length === 1) return new Promise((_, reject) => { rejectView = reject; });
        return Promise.reject(Object.assign(new Error('revoked'), { statusCode: 403 }));
      };
      const body = async () => ({
        project: { project_id: 'project-one', designer_id: 11 }, share: { share_id: 'share-one', sharer_id: 11 },
        version: { ...version, body_format: 'plain', body: '正文', media: [] },
      });
      const page = loadReader({
        member: { directory: async () => ({ versions: [version] }), version: body, view: send },
        getSharedProjectNote: body, viewSharedProjectNote: send,
      }, { getStorageSync: k => k === 'token' ? token : { id: actor } });
      page.onLoad(source === 'member' ? { project_id: 'project-one' } : { pns: 'private-link-one' });
      page.__privateNoteIdentity = { shareToken: 'private-link-one', token, userID: actor };
      await page.onShow();
      if (source === 'member') await page.openMemberVersion({ currentTarget: { dataset: { id: version.version_id } } });
      await new Promise(setImmediate);
      assert.equal(views.length, 1);
      page.onHide();
      page.onUnload();
      assert.equal(page.data.view, null);
      rejectView(new Error('offline'));
      await new Promise(setImmediate);
      if (change === 'account') actor = 102;
      if (change === 'session') token = 's2';
      if (change === 'expired') t.mock.timers.setTime(Date.now() + 90000);
      t.mock.timers.tick(1000);
      await new Promise(setImmediate);
      t.mock.timers.tick(5000);
      await new Promise(setImmediate);
      assert.equal(views.length, change === 'none' ? 2 : 1, change);
      if (change === 'none') assert.deepEqual(views[1], views[0]);
    }
  });
}
