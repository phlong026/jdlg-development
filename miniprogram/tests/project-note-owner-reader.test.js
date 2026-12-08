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
    require(id) { return id === '../../utils/phase3-api' ? api : requirePage(id); },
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

test('owner tools expand on demand and the activity request stays pinned to the displayed version', async () => {
  const history = [];
  const page = loadReader({
    getSharedProjectNote: async () => ({ ...view, version: { ...version, body_format: 'plain', body: '正文', media: [] } }),
    getSharedProjectNoteHistory: async (token, type, request) => { history.push([token, type, request.version_id]); return { items: [] }; },
  });
  page.onLoad({ pns: 'private-link-one' });
  await page.loadShared();
  const toggle = panel => page.toggleReaderPanel({ currentTarget: { dataset: { panel } } });
  assert.equal(page.data.readerPanel, '');
  assert.deepEqual(history, []);
  await toggle('downloads');
  assert.equal(page.data.readerPanel, 'downloads');
  await toggle('activity');
  assert.equal(page.data.readerPanel, 'activity');
  assert.deepEqual(history, [['private-link-one', 'feedbacks', 'version-one']]);
  await toggle('activity');
  assert.equal(page.data.readerPanel, '');
  page.setData({ canReturnToEditor: true });
  await toggle('downloads');
  assert.equal(page.data.readerPanel, '');
});

test('the owner viewer keeps native image swiping, hides captions, and puts collapsed tools after the document', () => {
  const template = fs.readFileSync(reader + '.wxml', 'utf8');
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  const gallery = document.slice(document.indexOf('<template name="note-gallery">'), document.indexOf('<template name="note-document">'));
  assert.match(template, /ownerGallery: !canReturnToEditor/);
  assert.match(gallery, /<swiper[^>]+bindchange="onNoteGalleryChange"/);
  assert.match(gallery, /note-gallery-count/);
  assert.match(gallery, /wx:if="{{!ownerGallery && gallery.hasCaptions}}"/);
  assert.match(document, /wx:if="{{item.caption && \(!ownerGallery \|\| item.kind !== 'image'\)}}"/);
  assert.ok(template.indexOf('class="reader-document"') < template.indexOf('data-panel="downloads"'));
  assert.match(template, /readerPanel === 'downloads'[\s\S]*bindtap="exportSharedProjectNoteWord"[\s\S]*bindtap="saveOriginalImage"/);
  assert.match(template, /readerPanel === 'activity'[\s\S]*bindtap="loadActivityHistory"/);
});
