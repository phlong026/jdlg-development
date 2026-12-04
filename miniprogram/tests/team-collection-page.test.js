'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const pagePath = path.join(root, 'pages/teamcollection/teamcollection.js');
const tick = () => new Promise(resolve => setImmediate(resolve));
const flush = async (rounds = 4) => { for (let i = 0; i < rounds; i += 1) await tick(); };

function deferredDownload() {
  const calls = [], tasks = [];
  const pending = [];
  const fn = (...args) => {
    calls.push(args);
    const promise = new Promise((resolve, reject) => pending.push({ resolve, reject }));
    const task = { aborted: false, abort() { this.aborted = true; } };
    tasks.push(task);
    if (typeof args[6] === 'function') args[6](task);
    return promise;
  };
  return { fn, calls, tasks, pending };
}

function immediateDownload(handler = () => 'wxfile://preview') {
  const calls = [], tasks = [];
  const fn = (...args) => {
    calls.push(args);
    const task = { aborted: false, abort() { this.aborted = true; } };
    tasks.push(task);
    if (typeof args[6] === 'function') args[6](task);
    return Promise.resolve(handler(...args));
  };
  return { fn, calls, tasks };
}

function galleryHarness() {
  const opens = [];
  let closes = 0, session = null;
  return {
    opens,
    get closes() { return closes; },
    get session() { return session; },
    open(options) {
      opens.push(options);
      session = options;
      return Promise.resolve(true);
    },
    close() {
      closes += 1;
      const current = session;
      session = null;
      if (current && typeof current.onClose === 'function') current.onClose();
    },
  };
}

function pageRuntime(api, options = {}) {
  let definition = null;
  const storage = { token: options.token || 'session-a', device_fingerprint: 'device-a' };
  const previews = [], toasts = [], unlinks = [], shares = [], observers = [], played = [], paused = [], scrolls = [];
  const gallery = galleryHarness();
  const wx = {
    getStorageSync: key => storage[key] || '',
    hideShareMenu: value => shares.push(value),
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 667 }),
    pageScrollTo: value => scrolls.push(value),
    previewImage: value => previews.push(value),
    showToast: value => toasts.push(value),
    getFileSystemManager: () => ({ unlink: value => unlinks.push(value.filePath) }),
    createVideoContext: id => ({ play: () => played.push(id), pause: () => paused.push(id) }),
  };
  if (options.observe !== false) {
    wx.createIntersectionObserver = function createIntersectionObserver(component, config) {
      const observer = {
        config: config || {}, callbacks: [], disconnected: false, margins: null,
        disconnect() { this.disconnected = true; },
        relativeToViewport(margins) { this.margins = margins; return this; },
        observe(selector, callback) { this.callbacks.push({ selector, callback }); },
      };
      observers.push(observer);
      return observer;
    };
  }
  if (options.mediaRects) {
    // 每次测量都重新取一次矩形，模拟滚动后各图片相对视口的远近变化。
    wx.createSelectorQuery = () => ({
      in() { return this; },
      selectAll() {
        return {
          boundingClientRect(callback) {
            const rects = typeof options.mediaRects === 'function' ? options.mediaRects() : options.mediaRects;
            callback(rects.map(rect => ({ dataset: { mediaId: rect.mediaId }, top: rect.top, bottom: rect.bottom })));
            return this;
          },
          exec() {},
        };
      },
    });
  }
  vm.runInNewContext(fs.readFileSync(pagePath, 'utf8'), {
    Page: value => { definition = value; },
    require: name => name.includes('project-collections-api') ? api : name.includes('article-document') ? require('../miniprogram/utils/article-document') : require('../miniprogram/utils/content-presentation'),
    wx, Promise, Date, Math, Object, Array, Set, Map, String, Number, Error, encodeURIComponent, JSON,
  });
  const page = Object.assign({}, definition, {
    data: JSON.parse(JSON.stringify(definition.data)),
    selectComponent: selector => selector === '#noteImageGallery' ? gallery : null,
    setData(values, callback) {
      this.__setDataCalls = (this.__setDataCalls || 0) + 1;
      for (const [key, value] of Object.entries(values)) {
        const parts = key.replace(/\[(\d+)\]/g, '.$1').split('.');
        let target = this.data;
        for (const part of parts.slice(0, -1)) target = target[part];
        target[parts.at(-1)] = value;
      }
      if (callback) callback();
    },
  });
  return { page, gallery, storage, previews, toasts, unlinks, shares, observers, played, paused, scrolls };
}

const rootFolder = {
  collection_id: 'collection-root', parent_id: '', title: '住宅案例', items: [],
};
const childFolder = {
  collection_id: 'collection-child', parent_id: 'collection-root', title: '现代风格',
  items: [
    { content_id: 'content-child-1', content_version: 2, title: '客厅', type: 'gallery', available: true },
    { content_id: 'content-child-2', content_version: 1, title: '餐厅', type: 'article', available: true },
  ],
};
const grandFolder = {
  collection_id: 'collection-grand', parent_id: 'collection-child', title: '法式',
  items: [
    { content_id: 'content-grand-1', content_version: 1, title: '主卧', type: 'gallery', available: true },
    { content_id: 'content-grand-2', content_version: 1, title: '次卧', type: 'video', available: true },
    { content_id: 'content-grand-3', content_version: 1, title: '书房', type: 'article', available: true },
  ],
};
const emptyFolder = { collection_id: 'collection-empty', parent_id: 'collection-grand', title: '空目录', items: [] };
const teamTree = { collection_id: 'collection-root', title: '住宅案例', item_count: 5, folders: [rootFolder, childFolder, grandFolder, emptyFolder] };

test('team page mounts the shared profile gate and keeps the private-workbench policy', () => {
  const template = fs.readFileSync(path.join(root, 'pages/teamcollection/teamcollection.wxml'), 'utf8');
  const config = JSON.parse(fs.readFileSync(path.join(root, 'pages/teamcollection/teamcollection.json'), 'utf8'));
  assert.match(template, /^(?:<import src="[^"\n]+"\s*\/>\s*)*<block wx:if="\{\{__profileAccessMounted\}\}">/);
  assert.match(template, /<login-guard id="profileAccessGuard" bind:authenticated="onProfileAccessGranted" bind:gated="onProfileAccessBlocked"\s*\/>\s*$/);
  assert.equal(config.usingComponents['login-guard'], '/components/login-guard/login-guard');
  assert.equal(config.usingComponents['note-image-gallery'], '/components/note-image-gallery/note-image-gallery');
  assert.match(template, /<note-image-gallery id="noteImageGallery"\s*\/>/);
  assert.ok(template.indexOf('<note-image-gallery') > template.indexOf('<block wx:elif="{{note}}">'), '相册只在真实 note 分支内挂载');
  assert.ok(template.indexOf('<note-image-gallery') < template.indexOf('<login-guard'), '相册仍在权限守卫内');
  assert.equal(require('../miniprogram/utils/tracking/routes').policy('pages/teamcollection/teamcollection').exclusionReason, 'private-workbench');
  assert.equal(require('../miniprogram/utils/tracking/routes').policy('/pages/teamcollection/teamcollection').collect, false);
});

test('directory counts are recursively deduplicated so a parent without direct items never shows zero', async () => {
  const api = { readTeamCollection: async () => teamTree };
  const { page, shares } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  assert.deepEqual(JSON.parse(JSON.stringify(shares)), [{ menus: ['shareAppMessage', 'shareTimeline'] }]);
  const rootRow = page.data.rows.find(row => row.collection_id === 'collection-root');
  const childRow = page.data.rows.find(row => row.collection_id === 'collection-child');
  assert.equal(rootRow.item_count, 5, '根目录没有直属文章时仍按整棵子树去重汇总');
  assert.equal(childRow.item_count, 5, '子目录包含孙目录的三篇');
  assert.equal(page.data.itemCount, 5);
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-child' } } });
  const grandRow = page.data.rows.find(row => row.collection_id === 'collection-grand');
  assert.equal(grandRow.item_count, 3);
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-grand' } } });
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-empty' } } });
  const emptyRow = page.data.rows.find(row => row.collection_id === 'collection-empty');
  assert.equal(emptyRow.expanded, true);
  assert.equal(emptyRow.empty, true);
});

test('the team album keeps a body image also chosen as its cover', async () => {
  const media = ['image-front', 'image-back'].map(media_id => ({ media_id, kind: 'image' }));
  const content = {
    content_id: 'content-child-1', title: '正文首图兼作封面', version: 2, presentation: 'gallery',
    body_format: 'article_v2', cover: media[0], media,
    body: JSON.stringify({ schema: 1, presentation: 'gallery', blocks: media.map(({ media_id }) => ({ kind: 'image', media_id })) }),
  };
  const { page, gallery } = pageRuntime({
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async (...args) => 'wxfile://' + args[4],
  });
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', content.content_id, content.version);
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-front' } } });
  assert.deepEqual(Array.from(page.displayImageIDs), ['image-front', 'image-back']);
  assert.equal(gallery.session.currentID, 'image-front');
});

test('gallery shows text first, eagerly loads its first image, then observes the rest', async () => {
  const downloads = immediateDownload((...args) => 'wxfile://' + args[5] + '-' + args[4]);
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery',
    body_format: 'plain', body: '先看正文', published_at: '2026-12-03T09:00:00Z',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery, observers, previews, scrolls } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(page.data.view, 'note');
  assert.equal(page.data.kind, 'gallery');
  assert.equal(page.data.bodyText, '先看正文');
  assert.equal(page.data.mediaFrames.length, 2);
  assert.equal(downloads.calls.length, 1, '首图必须随正文先读');
  assert.equal(downloads.calls[0][4], 'image-one');
  assert.equal(downloads.calls[0][5], 'preview');
  assert.equal(page.data.mediaFrames[0].local_path, 'wxfile://preview-image-one');
  assert.equal(observers.length, 0, '未滚动前不得注册首屏观察器');
  assert.ok(scrolls.some(value => value.scrollTop === 0), '打开笔记时清理滚动位置');
  assert.doesNotMatch(JSON.stringify(page.data), /api\.jiadilingguang\.com/);

  page.onPageScroll({ scrollTop: 0 });
  assert.equal(observers.length, 0, '初始 scrollTop=0 不能触发懒加载');
  page.onPageScroll({ scrollTop: 20 });
  assert.equal(observers.length, 1);
  assert.equal(observers[0].callbacks[0].selector, '#team-media-image-two');
  assert.equal(observers[0].config.observeAll, undefined, '真实 API 没有 observer.observeAll，使用每节点 observe');
  observers[0].callbacks[0].callback({ intersectionRatio: 1 });
  await flush(2);
  assert.equal(downloads.calls.length, 2);
  assert.equal(page.data.mediaFrames[1].local_path, 'wxfile://preview-image-two');

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 1, '轻点首图立即打开整册相册');
  const firstSession = gallery.opens[0];
  assert.deepEqual(Array.from(firstSession.images, image => image.id), ['image-one', 'image-two'], '按正文显示顺序带上全部图片');
  assert.equal(firstSession.currentID, 'image-one');
  assert.equal(firstSession.startOriginal, false);
  assert.equal(firstSession.images[0].preview, 'wxfile://preview-image-one');
  assert.equal(firstSession.images[1].preview, 'wxfile://preview-image-two');
  assert.equal(previews.length, 0, '相册接管后不再调用 wx.previewImage');
  gallery.close();

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-two' } } });
  assert.equal(gallery.opens.length, 2);
  const secondSession = gallery.opens[1];
  assert.equal(secondSession.currentID, 'image-two', '从点击的第二张开始');
  assert.equal(secondSession.startOriginal, false);
  assert.deepEqual(Array.from(secondSession.images, image => image.id), ['image-one', 'image-two']);
  assert.equal(secondSession.images[0].preview, 'wxfile://preview-image-one');
  assert.equal(secondSession.images[1].preview, 'wxfile://preview-image-two');
  assert.equal(previews.length, 0);
  gallery.close();

  await page.viewOriginal({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 3, '长按同样进入整册相册');
  const originalSession = gallery.opens[2];
  assert.equal(originalSession.currentID, 'image-one');
  assert.equal(originalSession.startOriginal, true, '只升级长按的那一张');
  assert.deepEqual(Array.from(originalSession.images, image => image.id), ['image-one', 'image-two']);
  assert.equal(originalSession.images[0].preview, 'wxfile://preview-image-one');
  assert.equal(originalSession.images[0].original, undefined, '长按不得先下载原图');
  assert.equal(downloads.calls.filter(args => args[5] === 'original').length, 0);
  const original = await originalSession.load('image-one', 'original');
  assert.equal(original, 'wxfile://original-image-one');
  assert.equal(downloads.calls.at(-1)[4], 'image-one');
  assert.equal(downloads.calls.at(-1)[5], 'original');
  assert.equal(downloads.calls.filter(args => args[5] === 'original').length, 1, '相册只为所点图片请求原图');
  assert.equal(page.mediaState('image-one').original_path, 'wxfile://original-image-one');
  gallery.close();

  page.backToDirectory();
  await flush(2);
  const beforeReopen = downloads.calls.length;
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(downloads.calls.length, beforeReopen + 1, '重复打开仍只取首图');
  assert.equal(observers.filter(observer => !observer.disconnected).length, 0);
});

test('a deleted note only retires that entry, refreshes the remaining directory and keeps other notes readable', async () => {
  const api = {
    // 即使服务端目录短暂保留刚失效的旧引用，本地也必须按 4+1 篇中的有效项显示。
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async (rootID, folder, content) => {
      if (content === 'content-child-1') throw Object.assign(new Error('团队笔记不可访问'), { statusCode: 404 });
      return { content_id: content, title: '餐厅', version: 1, body: '正文', body_format: 'plain', media: [] };
    },
  };
  const { page } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  page.toggleFolder({ currentTarget: { dataset: { id: 'collection-child' } } });
  assert.equal(page.data.rows.some(row => row.content_id === 'content-child-1'), true);
  page.openItem({ currentTarget: { dataset: { folder: 'collection-child', content: 'content-child-1', version: 2 } } });
  await flush(5);
  assert.equal(page.data.view, 'directory');
  assert.equal(page.data.denied, false, '单篇失效不能把仍有 4 篇的母合集报为失权');
  assert.match(page.data.notice, /已不可访问|目录已更新/);
  assert.equal(page.data.itemCount, 4);
  assert.equal(page.data.rows.some(row => row.content_id === 'content-child-1'), false);
  page.openItem({ currentTarget: { dataset: { folder: 'collection-child', content: 'content-child-2', version: 1 } } });
  await flush(3);
  assert.equal(page.data.view, 'note');
  assert.equal(page.data.note.title, '餐厅');
});

test('only a root-level access loss after an item 404 clears the team content', async () => {
  let reads = 0;
  const api = {
    readTeamCollection: async () => {
      if (++reads === 1) return teamTree;
      throw Object.assign(new Error('团队合集暂不可访问'), { statusCode: 404 });
    },
    readTeamCollectionContent: async () => { throw Object.assign(new Error('团队笔记不可访问'), { statusCode: 404 }); },
  };
  const { page } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  page.openItem({ currentTarget: { dataset: { folder: 'collection-child', content: 'content-child-1', version: 2 } } });
  await flush(5);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.view, 'directory');
  assert.equal(page.data.itemCount, 0);
  assert.deepEqual(Array.from(page.data.rows), []);
  assert.equal(page.data.note, null);
});

test('a missing image keeps the note, marks that asset and re-reads the root without clearing the directory', async () => {
  let reads = 0;
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = {
    readTeamCollection: async () => { reads += 1; return teamTree; },
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async () => { throw Object.assign(new Error('团队素材不可访问'), { statusCode: 410, accessLost: true }); },
  };
  const { page } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(page.data.view, 'note');
  assert.equal(page.data.denied, false);
  assert.equal(page.data.note.title, '客厅');
  assert.equal(page.data.mediaFrames[0].error, '图片已不可用');
  assert.equal(reads, 2, '素材失效后重读根目录确认权限');
});

test('a root denial during the media recheck still closes the team content immediately', async () => {
  let reads = 0;
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = {
    readTeamCollection: async () => {
      if (++reads === 1) return teamTree;
      throw Object.assign(new Error('团队合集不可访问'), { statusCode: 403 });
    },
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async () => { throw Object.assign(new Error('团队素材不可访问'), { statusCode: 404 }); },
  };
  const { page } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(4);
  assert.equal(page.data.denied, true);
  assert.equal(page.data.note, null);
  assert.deepEqual(Array.from(page.data.rows), []);
});

test('leaving the note closes the album, aborts its downloads and unlinks late temporary files', async () => {
  const downloads = deferredDownload();
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(2);
  assert.equal(downloads.tasks.length, 1);
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 1);
  void gallery.opens[0].load('image-two', 'preview');
  assert.equal(downloads.tasks.length, 2);
  page.backToDirectory();
  assert.equal(gallery.closes, 1, '离开笔记必须关闭相册');
  assert.equal(downloads.tasks[0].aborted, true, '切页必须 abort 未完成的下载');
  assert.equal(downloads.tasks[1].aborted, true);
  downloads.pending[0].resolve('wxfile://late-preview');
  downloads.pending[1].resolve('wxfile://late-second-preview');
  await flush(3);
  assert.ok(unlinks.includes('wxfile://late-preview'), '迟到的临时文件必须及时清理');
  assert.ok(unlinks.includes('wxfile://late-second-preview'), '相册晚到结果同样清理');
  assert.equal(page.data.view, 'directory');
});

test('account switches discard late media and unlink files obtained before the switch', async () => {
  let reads = 0;
  const downloads = deferredDownload();
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = {
    readTeamCollection: async () => (++reads === 1 ? teamTree : { ...teamTree, title: '第二个账号' }),
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: downloads.fn,
  };
  const { page, gallery, storage, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(2);
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 1);
  storage.token = 'session-b';
  page.onShow();
  assert.equal(gallery.closes, 1, '切账号必须关闭旧账号的相册');
  downloads.pending[0].resolve('wxfile://stale-account');
  await flush(3);
  assert.equal(page.data.title, '第二个账号');
  assert.equal(page.data.note, null);
  assert.ok(unlinks.includes('wxfile://stale-account'));
});

test('a nine-image layout keeps text/image order and only loads later images after real scrolling', async () => {
  const media = Array.from({ length: 9 }, (_, index) => ({
    media_id: 'layout-image-' + index, kind: 'image', width: 900, height: 1200,
    url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/layout-image-' + index,
  }));
  const layout = media.map((asset, index) => '<p>段落' + index + '</p><img data-media-id="' + asset.media_id + '" alt="图' + index + '">').join('') + '<p>结尾</p>';
  const content = {
    content_id: 'content-child-2', title: '长图排版', version: 1, type: 'article', presentation: 'article', body_format: 'article_v2',
    body: JSON.stringify({ schema: 1, presentation: 'article', layout_html: layout, blocks: [{ kind: 'paragraph', text: '正文' }] }),
    media,
  };
  const downloads = immediateDownload((...args) => 'wxfile://' + args[5] + '-' + args[4]);
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery, previews, observers } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-2', 1);
  await flush(3);
  assert.equal(page.data.kind, 'article');
  assert.equal(page.data.articleParts.length, 19, '9 段文字 + 9 张图 + 结尾');
  assert.match(page.data.articleParts[0].html, /段落0/);
  assert.equal(page.data.articleParts[1].kind, 'image');
  assert.equal(page.data.articleParts[1].media_id, 'layout-image-0');
  assert.match(page.data.articleParts[2].html, /段落1/);
  assert.equal(page.data.articleParts[3].media_id, 'layout-image-1');
  assert.equal(page.data.articleParts.filter(part => part.kind === 'image').length, 9, '图片不能丢失或重复');
  assert.equal(page.data.articleParts.filter(part => part.kind === 'layout').every(part => !/<img|team-image-/.test(part.html)), true, '文字块不能夹带未授权图片');
  assert.equal(JSON.stringify(page.data.articleParts).includes('api.jiadilingguang.com'), false);
  assert.equal(downloads.calls.length, 1, '打开时只取第一张');
  assert.equal(downloads.calls[0][4], 'layout-image-0');
  assert.equal(observers.length, 0, '首屏不得注册观察器');
  const wxml = fs.readFileSync(path.join(root, 'pages/teamcollection/teamcollection.wxml'), 'utf8');
  assert.doesNotMatch(wxml, /layout-images/);

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'layout-image-0' } } });
  assert.equal(gallery.opens.length, 1, '轻点首图立即打开九图相册');
  const fromFirst = gallery.opens[0];
  assert.equal(fromFirst.images.length, 9);
  assert.deepEqual(Array.from(fromFirst.images, image => image.id), media.map(asset => asset.media_id));
  assert.equal(fromFirst.currentID, 'layout-image-0', '从点击的首图开始');
  assert.equal(fromFirst.startOriginal, false);
  assert.equal(fromFirst.images[0].preview, 'wxfile://preview-layout-image-0');
  assert.equal(fromFirst.images.slice(1).every(image => image.preview === undefined), true, '未显示的八张不能携带临时路径');
  gallery.close();

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'layout-image-4' } } });
  assert.equal(gallery.opens.length, 2);
  const fromMiddle = gallery.opens[1];
  assert.equal(fromMiddle.images.length, 9, '点中间张仍带齐九张');
  assert.deepEqual(Array.from(fromMiddle.images, image => image.id), media.map(asset => asset.media_id));
  assert.equal(fromMiddle.currentID, 'layout-image-4', '从点击的中间张开始');
  assert.equal(fromMiddle.startOriginal, false);
  assert.equal(fromMiddle.images[0].preview, 'wxfile://preview-layout-image-0');
  assert.equal(fromMiddle.images[4].preview, undefined, '未滚动到的中间张尚未下载');
  assert.equal(previews.length, 0);
  gallery.close();

  page.onPageScroll({ scrollTop: 30 });
  assert.equal(observers.length, 8);
  for (let index = 1; index < media.length; index += 1) {
    const observer = observers.find(item => !item.disconnected && item.callbacks[0] && item.callbacks[0].selector === '#team-media-layout-image-' + index);
    assert.ok(observer, '按文章顺序为第 ' + index + ' 张注册观察器');
    observer.callbacks[0].callback({ intersectionRatio: 1 });
    await flush(2);
  }
  assert.equal(downloads.calls.filter(args => args[5] === 'preview').length, 9);
  assert.equal(page.data.articleParts.filter(part => part.kind === 'image').every(part => part.preview_path), true);
  page.viewOriginal({ currentTarget: { dataset: { mediaId: 'layout-image-4' } } });
  assert.equal(gallery.opens.length, 3, '长按原图进入同一整册相册');
  const originalSession = gallery.opens[2];
  assert.equal(originalSession.images.length, 9);
  assert.equal(originalSession.currentID, 'layout-image-4');
  assert.equal(originalSession.startOriginal, true, '只有长按的中间张升级原图');
  assert.equal(originalSession.images[4].preview, 'wxfile://preview-layout-image-4');
  assert.equal(downloads.calls.filter(args => args[5] === 'original').length, 0, '进入相册时不得预下载原图');
  const original = await originalSession.load('layout-image-4', 'original');
  assert.equal(original, 'wxfile://original-layout-image-4');
  assert.equal(downloads.calls.at(-1)[4], 'layout-image-4');
  assert.equal(downloads.calls.at(-1)[5], 'original');
  assert.equal(downloads.calls.filter(args => args[5] === 'original').length, 1, '只请求长按的这张原图');
  assert.equal(page.mediaState('layout-image-4').original_path, 'wxfile://original-layout-image-4');
  assert.equal(previews.length, 0);
});

test('a failed image can be retried from its clickable placeholder', async () => {
  let calls = 0;
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = {
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async () => {
      calls += 1;
      if (calls === 1) throw Object.assign(new Error('网络不可用'), { networkError: true });
      return 'wxfile://retried-image-one';
    },
  };
  const { page, gallery } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(page.data.mediaFrames[0].error, '图片加载失败');
  assert.equal(page.data.mediaFrames[0].local_path, '');
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 1, '占位图也可以立即打开相册');
  const session = gallery.opens[0];
  assert.equal(session.currentID, 'image-one');
  assert.equal(session.images[0].preview, undefined);
  const retried = await session.load('image-one', 'preview');
  await flush(2);
  assert.equal(calls, 2, '相册内重试占位图');
  assert.equal(retried, 'wxfile://retried-image-one');
  assert.equal(page.data.mediaFrames[0].local_path, 'wxfile://retried-image-one');
});

test('a mixed image and video note opens only the body images in display order', async () => {
  const downloads = immediateDownload((...args) => 'wxfile://' + args[5] + '-' + args[4]);
  const content = {
    content_id: 'content-child-1', title: '混排笔记', version: 2, type: 'article', presentation: 'article', body_format: 'plain', body: '正文',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'video-one', kind: 'video', width: 1280, height: 720, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/video-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery, previews } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(page.data.kind, 'article');
  assert.equal(page.data.blocks.some(block => block.kind === 'video'), true, '视频仍在正文中单独渲染');
  assert.deepEqual(Array.from(page.data.blocks.filter(block => block.kind === 'image'), block => block.media_id), ['image-one', 'image-two']);
  assert.equal(downloads.calls.length, 1, '首屏仍只取首图');

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-two' } } });
  assert.equal(gallery.opens.length, 1);
  const session = gallery.opens[0];
  assert.deepEqual(Array.from(session.images, image => image.id), ['image-one', 'image-two'], '视频不进入图片相册');
  assert.equal(session.currentID, 'image-two');
  assert.equal(session.startOriginal, false);
  assert.equal(session.images[0].preview, 'wxfile://preview-image-one');
  assert.equal(session.images[1].preview, undefined);

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  assert.equal(gallery.opens.length, 1, '视频不通过图片相册打开');
  const path = await session.load('image-two', 'preview');
  assert.equal(path, 'wxfile://preview-image-two');
  assert.deepEqual(Array.from(downloads.calls, args => args[4]), ['image-one', 'image-two'], '相册只补取当前图片');
  assert.equal(page.mediaState('video-one').video_path, '', '打开图片相册不得下载视频');
  assert.equal(previews.length, 0);
});

test('the first image and the gallery share one in-flight preview download', async () => {
  const downloads = deferredDownload();
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(2);
  assert.equal(downloads.tasks.length, 1, '首图下载仍在进行');

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  const session = gallery.opens[0];
  const first = session.load('image-one', 'preview');
  const second = session.load('image-one', 'preview');
  assert.equal(downloads.tasks.length, 1, '首图与相册并发只发一次预览请求');
  downloads.pending[0].resolve('wxfile://preview-image-one');
  const results = await Promise.all([first, second]);
  assert.deepEqual(Array.from(results), ['wxfile://preview-image-one', 'wxfile://preview-image-one']);
  assert.equal(page.mediaState('image-one').preview_path, 'wxfile://preview-image-one');
});

test('gallery failures keep the note open and can be retried inside the album', async () => {
  let reads = 0, previewAttempts = 0, originalAttempts = 0;
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = {
    readTeamCollection: async () => { reads += 1; return teamTree; },
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async (...args) => {
      const mediaID = args[4], variant = args[5];
      if (mediaID === 'image-two' && variant === 'preview') {
        previewAttempts += 1;
        if (previewAttempts === 1) throw Object.assign(new Error('团队素材不可访问'), { statusCode: 404, accessLost: true });
        return 'wxfile://preview-image-two';
      }
      if (variant === 'original') {
        originalAttempts += 1;
        if (originalAttempts === 1) throw Object.assign(new Error('网络不可用'), { networkError: true });
        return 'wxfile://original-image-one';
      }
      return 'wxfile://preview-' + mediaID;
    },
  };
  const { page, gallery } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);

  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-two' } } });
  const session = gallery.opens[0];
  const failed = await session.load('image-two', 'preview');
  await flush(2);
  assert.equal(failed, '');
  assert.equal(page.data.note.title, '客厅', '单图 404 不关闭笔记');
  assert.equal(page.data.denied, false);
  assert.equal(page.mediaState('image-two').error, '图片已不可用');
  assert.equal(reads, 2, '单图 404 只重读根目录确认权限');
  assert.equal(gallery.closes, 0, '单图 404 不关闭相册');

  const retried = await session.load('image-two', 'preview');
  assert.equal(previewAttempts, 2, '相册内可对同一张重试');
  assert.equal(retried, 'wxfile://preview-image-two');
  assert.equal(page.mediaState('image-two').preview_path, 'wxfile://preview-image-two');
  assert.equal(page.mediaState('image-two').error, '');

  page.viewOriginal({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 2);
  const originalSession = gallery.opens[1];
  assert.equal(originalSession.startOriginal, true);
  const originalFailed = await originalSession.load('image-one', 'original');
  assert.equal(originalFailed, '');
  assert.equal(originalAttempts, 1);
  assert.equal(page.data.note.title, '客厅', '原图网络失败不关闭笔记');
  const originalRetried = await originalSession.load('image-one', 'original');
  assert.equal(originalAttempts, 2, '相册内可重试原图');
  assert.equal(originalRetried, 'wxfile://original-image-one');
  assert.equal(page.mediaState('image-one').original_path, 'wxfile://original-image-one');
});

test('an auth loss while the gallery loads closes the album and clears team content', async () => {
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = {
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async (...args) => {
      if (args[4] === 'image-two') throw Object.assign(new Error('请先登录'), { statusCode: 401 });
      return 'wxfile://preview-' + args[4];
    },
  };
  const { page, gallery, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-two' } } });
  const session = gallery.opens[0];
  const result = await session.load('image-two', 'preview');
  await flush(2);
  assert.equal(result, '');
  assert.equal(gallery.closes, 1, '401 必须关闭相册');
  assert.equal(page.data.denied, true);
  assert.equal(page.data.note, null);
  assert.equal(page.data.view, 'directory');
  assert.ok(unlinks.includes('wxfile://preview-image-one'), '失权后清掉已缓存的临时文件');
});

test('opening a new note closes the previous shared album', async () => {
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = {
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async (rootID, folder, contentID) => contentID === 'content-child-1'
      ? content
      : { content_id: contentID, title: '餐厅', version: 1, body: '正文', body_format: 'plain', media: [] },
    downloadTeamCollectionMedia: async (...args) => 'wxfile://preview-' + args[4],
  };
  const { page, gallery } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(gallery.opens.length, 1);
  await page.openNote('collection-child', 'content-child-2', 1);
  await flush(3);
  assert.equal(gallery.closes, 1, '切到新笔记前关闭旧相册');
  assert.equal(gallery.session, null);
  assert.equal(page.data.note.title, '餐厅');
});

test('unloading the page closes the album and discards its pending media', async () => {
  const downloads = deferredDownload();
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [
      { media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' },
      { media_id: 'image-two', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-two' },
    ],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(2);
  page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  void gallery.opens[0].load('image-two', 'preview');
  assert.equal(downloads.tasks.length, 2);
  page.onUnload();
  assert.equal(gallery.closes, 1, '退出页面必须关闭相册');
  assert.equal(downloads.tasks.every(task => task.aborted), true);
  downloads.pending[0].resolve('wxfile://late-preview');
  downloads.pending[1].resolve('wxfile://late-second-preview');
  await flush(3);
  assert.ok(unlinks.includes('wxfile://late-preview'));
  assert.ok(unlinks.includes('wxfile://late-second-preview'));
});

test('without IntersectionObserver the page only downloads images that actually intersect the viewport', async () => {
  // 素材 ID 需满足页面的 8 位以上校验，因此用 01..09 而不是 1..9。
  const media = Array.from({ length: 9 }, (_, index) => {
    const mediaID = 'image-0' + (index + 1);
    return { media_id: mediaID, kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/' + mediaID };
  });
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文', media,
  };
  const downloads = immediateDownload((...args) => 'wxfile://' + args[4]);
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  // 视口高 667、预取边距 120；首图之后八张分别在 3000px 到 24000px 外，由真实滚动逐张带入视口。
  const layoutAt = scrollTop => media.map((asset, index) => {
    const top = (index === 0 ? 0 : index * 3000) - scrollTop;
    return { mediaId: asset.media_id, top, bottom: top + 300 };
  });
  let rects = layoutAt(0);
  const { page } = pageRuntime(api, { observe: false, mediaRects: () => rects });
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(downloads.calls.length, 1, '首屏仍只取首图');
  assert.equal(downloads.calls[0][4], 'image-01');

  rects = layoutAt(24);
  page.onPageScroll({ scrollTop: 24 });
  await flush(12);
  assert.deepEqual(Array.from(downloads.calls, args => args[4]), ['image-01'], '小幅滚动时其余八张仍在 3000px 以外，不能下载');

  rects = layoutAt(2700);
  page.onPageScroll({ scrollTop: 2700 });
  await flush(12);
  assert.deepEqual(Array.from(downloads.calls, args => args[4]), ['image-01', 'image-02'], '滚到第二张时只取第二张，第三张仍远');
  assert.equal(page.data.mediaFrames[1].local_path, 'wxfile://image-02');
  assert.equal(page.data.mediaFrames[2].local_path, '');

  rects = layoutAt(5800);
  page.onPageScroll({ scrollTop: 5800 });
  await flush(12);
  assert.deepEqual(Array.from(downloads.calls, args => args[4]), ['image-01', 'image-02', 'image-03'], '按滚动顺序逐张补取，不重复请求');
  assert.equal(page.data.mediaFrames.slice(3).every(frame => !frame.local_path), true, '仍在远处的图片不能被提前下载');
});

test('video still downloads only after the tap and plays from the signed local copy', async () => {
  const downloads = immediateDownload(() => 'wxfile://video-one.mp4');
  const content = {
    content_id: 'content-grand-2', title: '视频笔记', version: 1, type: 'video', presentation: 'video', body_format: 'plain', body: '视频正文',
    media: [{ media_id: 'video-one', kind: 'video', width: 1280, height: 720, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-grand/items/content-grand-2/versions/1/media/video-one' }],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, played } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-grand', 'content-grand-2', 1);
  await flush(2);
  assert.equal(downloads.calls.length, 0);
  await page.playVideo({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  assert.equal(downloads.calls.length, 1);
  assert.equal(downloads.calls[0][5], 'original');
  assert.equal(page.data.mediaFrames[0].video_path, 'wxfile://video-one.mp4');
  assert.deepEqual(Array.from(played), ['team-video-video-one']);
  page.onUnload();
  assert.equal(downloads.tasks[0].aborted, false);
});

test('video progress registers only on tap, updates on byte changes and cannot revive a left page', async () => {
  const content = {
    content_id: 'content-grand-2', title: '视频笔记', version: 1, type: 'video', presentation: 'video', body_format: 'plain', body: '视频正文',
    media: [{ media_id: 'video-one', kind: 'video', width: 1280, height: 720, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-grand/items/content-grand-2/versions/1/media/video-one' }],
  };
  let task = null, pending = null, calls = 0;
  const api = {
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: (...args) => {
      calls += 1;
      task = { aborted: false, progressCallbacks: [], onProgressUpdate(callback) { this.progressCallbacks.push(callback); }, abort() { this.aborted = true; } };
      if (typeof args[6] === 'function') args[6](task);
      return new Promise((resolve, reject) => { pending = { resolve, reject }; });
    },
  };
  const { page, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-grand', 'content-grand-2', 1);
  await flush(3);
  assert.equal(calls, 0, '打开笔记不得下载视频');
  assert.equal(task, null);

  const playing = page.playVideo({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  await flush(1);
  assert.equal(calls, 1, '点击后才发起视频下载');
  assert.equal(task.progressCallbacks.length, 1, '点击后才注册 DownloadTask 进度');
  assert.equal(page.data.mediaFrames[0].video_loading, true);
  task.progressCallbacks[0]({ progress: 25, totalBytesWritten: 2 * 1024 * 1024, totalBytesExpectedToWrite: 8 * 1024 * 1024 });
  assert.equal(page.data.mediaFrames[0].video_progress_label, '25% · 2.0MB/8.0MB');
  const before = page.__setDataCalls;
  task.progressCallbacks[0]({ progress: 25, totalBytesWritten: 2 * 1024 * 1024, totalBytesExpectedToWrite: 8 * 1024 * 1024 });
  assert.equal(page.__setDataCalls, before, '相同进度不重复 setData');

  page.backToDirectory();
  assert.equal(page.data.view, 'directory');
  task.progressCallbacks[0]({ progress: 50, totalBytesWritten: 4 * 1024 * 1024, totalBytesExpectedToWrite: 8 * 1024 * 1024 });
  assert.equal(page.data.mediaFrames.length, 0, '晚到进度不能恢复旧页面');
  pending.resolve('wxfile://late-video');
  await playing;
  await flush(2);
  assert.ok(unlinks.includes('wxfile://late-video'), '晚到视频文件必须清理');
  assert.equal(page.data.view, 'directory');
});

test('a failed video download shows a retryable placeholder and succeeds on the next tap', async () => {
  let calls = 0;
  const content = {
    content_id: 'content-grand-2', title: '视频笔记', version: 1, type: 'video', presentation: 'video', body_format: 'plain', body: '视频正文',
    media: [{ media_id: 'video-one', kind: 'video', width: 1280, height: 720, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-grand/items/content-grand-2/versions/1/media/video-one' }],
  };
  const api = {
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async () => {
      calls += 1;
      if (calls === 1) throw Object.assign(new Error('网络不可用'), { networkError: true });
      return 'wxfile://video-retry.mp4';
    },
  };
  const { page, played } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-grand', 'content-grand-2', 1);
  await flush(2);
  await page.playVideo({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  assert.equal(page.data.mediaFrames[0].video_loading, false);
  assert.equal(page.data.mediaFrames[0].video_path, '');
  assert.equal(page.data.mediaFrames[0].error, '视频加载失败，请重试');
  await page.playVideo({ currentTarget: { dataset: { mediaId: 'video-one' } } });
  assert.equal(calls, 2, '占位块可再次点击重试');
  assert.equal(page.data.mediaFrames[0].video_path, 'wxfile://video-retry.mp4');
  assert.deepEqual(Array.from(played), ['team-video-video-one']);
});

test('background foreground images join the team album in body order and open from the native layout slot', async () => {
  const layout = '<p>图前</p><img data-media-id="image-second" style="width:50%;max-width:110px"><section data-background-media-id="image-background" style="background-size:146.503%;background-position:40% 20%;background-repeat:no-repeat"><p>叠字前</p><img data-media-id="image-inside" style="width:64px"><p>叠字后</p></section><jd-video data-media-id="video-inline"></jd-video><img data-media-id="image-first" style="max-width:130px"><img data-media-id="image-second">';
  const content = {
    content_id: 'content-child-2', title: '原排版夹图', version: 1, type: 'article', presentation: 'article', body_format: 'article_v2',
    cover: { media_id: 'image-cover-only' },
    body: JSON.stringify({ schema: 1, layout_html: layout, blocks: [{ kind: 'paragraph', text: '兼容正文' }] }),
    media: [
      { media_id: 'image-cover-only', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/image-cover-only' },
      { media_id: 'image-first', kind: 'image', width: 900, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/image-first' },
      { media_id: 'video-inline', kind: 'video', width: 1280, height: 720, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/video-inline' },
      { media_id: 'image-inside', kind: 'image', width: 600, height: 800, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/image-inside' },
      { media_id: 'image-background', kind: 'image', width: 800, height: 450, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/image-background' },
      { media_id: 'image-second', kind: 'image', width: 900, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-2/versions/1/media/image-second' },
    ],
  };
  const downloads = immediateDownload((...args) => 'wxfile://' + args[5] + '-' + args[4]);
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, gallery, observers } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-2', 1);
  await flush(3);
  assert.equal(page.data.kind, 'article');
  assert.equal(page.data.articleParts.length, 0, '复杂背景排版交给共享渲染器');
  assert.deepEqual(Array.from(page.displayImageIDs), ['image-second', 'image-inside', 'image-first'], '按正文顺序去重，排除背景、视频和封面');
  assert.equal(downloads.calls.length, 1, '首屏仍只取第一张');
  assert.equal(downloads.calls[0][4], 'image-second');
  const backgroundBlock = page.data.blocks.find(block => block.kind === 'layout' && block.regions);
  assert.ok(backgroundBlock, '背景区域仍由原生布局块渲染');
  const region = backgroundBlock.regions.find(item => item.kind === 'background');
  assert.deepEqual(region.foreground.map(item => item.kind), ['layout', 'image', 'layout']);
  assert.equal(region.foreground[1].media_id, 'image-inside');
  assert.equal(region.foreground[1].url, '', '冷启动不把未授权来源交给原生节点');
  assert.match(region.foreground[1].style, /^width:64px/);
  assert.equal(region.foreground[0].html, '<p>叠字前</p>');
  assert.equal(region.foreground[2].html, '<p>叠字后</p>');
  assert.deepEqual(Array.from(backgroundBlock.galleryImages, item => item.media_id), ['image-inside']);

  const wxml = fs.readFileSync(path.join(root, 'pages/teamcollection/teamcollection.wxml'), 'utf8');
  assert.match(wxml, /<article-layout-part[^>]*bindopenimage="previewMedia"[^>]*bindoriginalimage="viewOriginal"/);
  const articleImage = wxml.match(/<image wx:if="{{item\.local_path}}"[^>]*>/)[0];
  assert.match(articleImage, /style="[^"]*item\.inlineLayout[^"]*item\.width/, '原生图片应保留排版计算的展示宽度');
  assert.match(wxml, /bindtap="previewMedia"[^>]*bindlongpress="viewOriginal"/);

  page.onPageScroll({ scrollTop: 20 });
  const blockObserver = observers.find(observer => observer.callbacks.some(callback => callback.selector === '#team-block-' + backgroundBlock.key));
  assert.ok(blockObserver, '复杂背景块进入视口时再补其中前景');
  assert.equal(observers.some(observer => observer.callbacks.some(callback => callback.selector === '#team-media-image-inside')), false, '不尝试观察组件内部节点');
  blockObserver.callbacks.find(callback => callback.selector === '#team-block-' + backgroundBlock.key).callback({ intersectionRatio: 1 });
  await flush(3);
  assert.deepEqual(Array.from(downloads.calls, args => args[4]), ['image-second', 'image-background', 'image-inside'], '块进入视口时先补背景外壳再补前景');
  assert.equal(page.mediaState('image-inside').preview_path, 'wxfile://preview-image-inside');
  const refreshedBlock = page.data.blocks.find(block => block.kind === 'layout' && block.regions);
  const refreshedRegion = refreshedBlock.regions.find(item => item.kind === 'background');
  assert.equal(refreshedRegion.url, 'wxfile://preview-image-background');
  assert.equal(refreshedRegion.foreground[1].url, 'wxfile://preview-image-inside');

  page.previewMedia({ detail: { mediaId: 'image-inside' }, currentTarget: { dataset: {} } });
  assert.equal(gallery.opens.length, 1, '背景内前景图也能从原生节点打开整册相册');
  const session = gallery.opens[0];
  assert.deepEqual(Array.from(session.images, image => image.id), ['image-second', 'image-inside', 'image-first']);
  assert.equal(session.currentID, 'image-inside');
  assert.equal(Number.isInteger(session.images.findIndex(image => image.id === 'image-inside')), true);
  assert.equal(session.images.findIndex(image => image.id === 'image-inside'), 1);
  assert.equal(session.startOriginal, false);
  assert.equal(session.images[1].preview, 'wxfile://preview-image-inside');

  page.viewOriginal({ detail: { mediaId: 'image-inside' }, currentTarget: { dataset: {} } });
  assert.equal(gallery.opens.length, 2);
  const originalSession = gallery.opens[1];
  assert.equal(originalSession.startOriginal, true);
  assert.equal(originalSession.currentID, 'image-inside');
  const original = await originalSession.load('image-inside', 'original');
  assert.equal(original, 'wxfile://original-image-inside');
  assert.deepEqual(Array.from(downloads.calls.at(-1).slice(4, 6)), ['image-inside', 'original']);
});

test('gallery reuses an existing local path and only invalidates the failed session path once', async () => {
  let previews = 0, originals = 0;
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = {
    readTeamCollection: async () => teamTree,
    readTeamCollectionContent: async () => content,
    downloadTeamCollectionMedia: async (...args) => {
      if (args[5] === 'original') { originals += 1; return 'wxfile://original-' + originals; }
      previews += 1;
      return 'wxfile://preview-' + previews;
    },
  };
  const { page, gallery, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(previews, 1);
  assert.equal(page.mediaState('image-one').preview_path, 'wxfile://preview-1');

  page.previewMedia({ detail: { mediaId: 'image-one' }, currentTarget: { dataset: {} } });
  const session = gallery.opens[0];
  assert.equal(await page.loadGalleryMedia('image-one', 'preview', page.sequence), 'wxfile://preview-1', '已缓存预览直接返回本地路径');
  assert.equal(previews, 1, '缓存命中不得重新签名取图');

  page.mediaState('image-one').original_path = 'wxfile://preview-1';
  session.invalidate('image-one', 'original', 'wxfile://preview-1');
  assert.equal(page.mediaState('image-one').preview_path, '', '同一路径失效时预览一起清空');
  assert.equal(page.mediaState('image-one').original_path, '');
  assert.equal(unlinks.filter(path => path === 'wxfile://preview-1').length, 1, '共享临时文件只清理一次');
  assert.equal(page.tempFiles.has('wxfile://preview-1'), false);

  const retried = await session.load('image-one', 'preview');
  assert.equal(retried, 'wxfile://preview-2', '失效后重试触发第二次签名取图');
  assert.equal(previews, 2);
  assert.equal(page.mediaState('image-one').preview_path, 'wxfile://preview-2');

  page.mediaState('image-one').original_path = 'wxfile://broken-original';
  page.trackTemp('wxfile://broken-original');
  session.invalidate('image-one', 'original', 'wxfile://broken-original');
  assert.equal(page.mediaState('image-one').original_path, '', '原图失效只清原图');
  assert.equal(page.mediaState('image-one').preview_path, 'wxfile://preview-2', '预览仍可继续显示');
  const originalRetried = await session.load('image-one', 'original');
  assert.equal(originalRetried, 'wxfile://original-1');
  assert.equal(originals, 1);

  page.previewMedia({ detail: { mediaId: 'image-one' }, currentTarget: { dataset: {} } });
  const reopened = gallery.opens[1];
  assert.notEqual(reopened, session);
  const livePath = page.mediaState('image-one').preview_path;
  session.invalidate('image-one', 'preview', livePath);
  assert.equal(page.mediaState('image-one').preview_path, livePath, '旧会话不能改动同一页新会话的图片');
  reopened.invalidate('image-one', 'preview', livePath);
  assert.equal(page.mediaState('image-one').preview_path, '', '当前会话仍可失效自己的缓存');
});

test('an incomplete team entry never calls the API', async () => {
  let reads = 0;
  const { page } = pageRuntime({ readTeamCollection: async () => { reads += 1; return teamTree; } });
  page.onLoad({ collection_id: 'short' });
  await tick();
  assert.equal(reads, 0);
  assert.equal(page.data.loading, false);
  assert.match(page.data.error, /入口不完整/);
});
