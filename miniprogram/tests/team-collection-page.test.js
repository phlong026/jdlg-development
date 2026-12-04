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

function pageRuntime(api, options = {}) {
  let definition = null;
  const storage = { token: options.token || 'session-a', device_fingerprint: 'device-a' };
  const previews = [], toasts = [], unlinks = [], shares = [], observers = [], played = [], paused = [], scrolls = [];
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
  return { page, storage, previews, toasts, unlinks, shares, observers, played, paused, scrolls };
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
  const { page, observers, previews, scrolls } = pageRuntime(api);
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
  assert.equal(previews[0].current, 'wxfile://preview-image-one');
  await page.viewOriginal({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  assert.equal(downloads.calls.at(-1)[5], 'original');
  assert.equal(previews.at(-1).current, 'wxfile://original-image-one');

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

test('leaving the note aborts its downloads and unlinks a late temporary file', async () => {
  const downloads = deferredDownload();
  const content = {
    content_id: 'content-child-1', title: '客厅', version: 2, type: 'gallery', presentation: 'gallery', body_format: 'plain', body: '正文',
    media: [{ media_id: 'image-one', kind: 'image', width: 800, height: 600, url: '/api/v1/miniprogram/workbench/project-collections/collection-root/team/folders/collection-child/items/content-child-1/versions/2/media/image-one' }],
  };
  const api = { readTeamCollection: async () => teamTree, readTeamCollectionContent: async () => content, downloadTeamCollectionMedia: downloads.fn };
  const { page, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(2);
  assert.equal(downloads.tasks.length, 1);
  page.backToDirectory();
  assert.equal(downloads.tasks[0].aborted, true, '切页必须 abort 未完成的下载');
  downloads.pending[0].resolve('wxfile://late-preview');
  await flush(2);
  assert.ok(unlinks.includes('wxfile://late-preview'), '迟到的临时文件必须及时清理');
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
  const { page, storage, unlinks } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(2);
  storage.token = 'session-b';
  page.onShow();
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
  const { page, previews, observers } = pageRuntime(api);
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
  await page.viewOriginal({ currentTarget: { dataset: { mediaId: 'layout-image-4' } } });
  assert.equal(downloads.calls.at(-1)[4], 'layout-image-4');
  assert.equal(downloads.calls.at(-1)[5], 'original');
  assert.equal(previews.at(-1).current, 'wxfile://original-layout-image-4');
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
  const { page } = pageRuntime(api);
  page.onLoad({ collection_id: 'collection-root' });
  await flush(2);
  await page.openNote('collection-child', 'content-child-1', 2);
  await flush(3);
  assert.equal(page.data.mediaFrames[0].error, '图片加载失败');
  assert.equal(page.data.mediaFrames[0].local_path, '');
  await page.previewMedia({ currentTarget: { dataset: { mediaId: 'image-one' } } });
  await flush(2);
  assert.equal(calls, 2, '点击占位图应重试');
  assert.equal(page.data.mediaFrames[0].local_path, 'wxfile://retried-image-one');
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

test('an incomplete team entry never calls the API', async () => {
  let reads = 0;
  const { page } = pageRuntime({ readTeamCollection: async () => { reads += 1; return teamTree; } });
  page.onLoad({ collection_id: 'short' });
  await tick();
  assert.equal(reads, 0);
  assert.equal(page.data.loading, false);
  assert.match(page.data.error, /入口不完整/);
});
