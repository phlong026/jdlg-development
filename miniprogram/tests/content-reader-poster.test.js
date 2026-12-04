'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram/pages/contentreader');

test('reader requests a poster for the exact published content version', () => {
  for (const extension of ['ts', 'js']) {
    const source = fs.readFileSync(path.join(root, 'contentreader.' + extension), 'utf8');
    const start = source.indexOf('async generatePoster()');
    const block = source.slice(start, source.indexOf('\n }\n});', start));
    assert.ok(start >= 0 && block.length > 0, extension + ' poster block missing');
    assert.match(block, /contentID\s*=\s*String\(this\.options\.content_id/, extension + ' must capture the content before async work');
    assert.match(block, /version\s*=\s*String\(this\.options\.content_version/, extension + ' must capture the published version before async work');
    assert.match(block, /content_id:\s*contentID,\s*content_version:\s*version/, extension + ' must request the captured immutable content version');
    assert.doesNotMatch(block, /\bpage\s*:/, extension + ' must not choose an arbitrary QR page');
  }
});

function posterReader(options = {}) {
  let definition;
  const account = { token: 'account-one' };
  const downloads = [];
  let exports = 0;
  let saves = 0;
  const wx = {
    getStorageSync(key) { return key === 'token' ? account.token : null; },
    downloadFile(request) { downloads.push(request); },
    createVideoDecoder: options.captureVideoFirstFrame ? () => ({}) : undefined,
    createOffscreenCanvas: options.localCanvas || (options.captureVideoFirstFrame ? () => ({}) : undefined),
    showShareMenu: options.showShareMenu,
    createSelectorQuery() { return { in() { return this; }, select() { return this; }, fields(_fields, callback) { callback({ node: options.canvas }); return this; }, exec() {} }; },
    canvasToTempFilePath(request) { exports += 1; request.success({ tempFilePath: '/tmp/poster.png' }); },
    saveImageToPhotosAlbum(request) { saves += 1; request.success(); },
    showToast() {},
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'contentreader.js'), 'utf8'), {
    Page(value) { definition = value; }, wx, Promise, Object, Array, String, Number, Math, Error, Set, Date, encodeURIComponent,
    setTimeout: options.setTimeout || setTimeout, clearTimeout: options.clearTimeout || clearTimeout,
    require(id) {
      if (['../../utils/note-reader-actions', '../../utils/note-interactions'].includes(id)) return { data: {}, methods: {} };
      if (id === '../../utils/phase3-api') return { request: options.request || (async () => ({ poster_url: 'https://example.test/qr.png' })) };
      if (id === '../../utils/tracking/index') return { preheatTimelineShare: options.preheatTimelineShare || (() => {}) };
      if (id === '../../utils/video-share-frame') return { captureVideoFirstFrame: options.captureVideoFirstFrame };
      if (id === '../../utils/shareImage') return { contentShareFallbackImage(timeline) { return timeline ? '/assets/share/home-timeline-v2.jpg' : '/assets/share/home-chat.jpg'; }, prepareShareTitleImage: async () => '', ...options.shareImages };
      if (id === '../../utils/tracking/api') return options.trackingApi || {};
      if (id === '../../utils/tracking/video') return { createVideoTracker: () => ({}) };
      if (id === '../../utils/content-presentation') return { buildContentPresentation: () => ({}) };
      if (id === '../../utils/protected-media') return { resolveProtectedMediaURL: async value => value };
      throw new Error('unexpected require ' + id);
    },
  });
  const page = Object.assign({}, definition, {
    data: { ...definition.data, contentReady: true, content: { title: '测试海报', owner_id: 'owner-a', cover: { url: 'wxfile://cover.jpg' } }, posterAvailable: true },
    options: { content_id: 'content-one', content_version: '3' },
    posterCapabilitySequence: 1,
    posterCapability: { token: 'account-one', contentID: 'content-one', version: '3', owner: 'owner-a', sequence: 1 },
    setData(values, callback) { Object.assign(this.data, values); if (callback) callback.call(this); },
  });
  return { page, account, downloads, exports: () => exports, saves: () => saves };
}

test('poster generation uses a local cover directly and aborts before export when QR download fails', async () => {
  const { page, downloads, exports, saves } = posterReader();
  const pending = page.generatePoster();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(downloads.length, 1, '本地封面不应再调用 downloadFile');
  downloads[0].fail({ errMsg: 'downloadFile:fail timeout' });
  await pending;
  assert.equal(exports(), 0);
  assert.equal(saves(), 0);
  assert.equal(page.data.posterBusy, false);
});

test('an explicit image-note poster resolves its configured cover at generation time', async () => {
  const origin = 'https://example.test';
  const requests = [];
  const { page, downloads } = posterReader({
    trackingApi: {
      ORIGIN: origin,
      ROOT: '/api/v1/miniprogram/tracking',
      async signedMediaURL(id) {
        requests.push(id);
        return origin + '/api/v1/shared-image/poster-cover?exp=1&sig=ticket';
      },
    },
  });
  page.data.content.cover = { media_id: 'cover-one', url: '', signed_gallery_image: true };
  assert.deepEqual(requests, []);
  const pending = page.generatePoster();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(requests, ['cover-one']);
  assert.equal(downloads.length, 2);
  const cover = downloads.find(job => job.url.includes('/shared-image/'));
  assert.equal(cover.url, origin + '/api/v1/shared-image/poster-cover?exp=1&sig=ticket&variant=preview');
  downloads.forEach(job => job.fail());
  await pending;
});

test('account change invalidates an in-flight poster before canvas export or album save', async () => {
  const { page, account, downloads, exports, saves } = posterReader();
  const pending = page.generatePoster();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(downloads.length, 1);
  account.token = 'account-two';
  page.invalidatePosterAvailability();
  downloads[0].success({ statusCode: 200, tempFilePath: '/tmp/qr.png' });
  await pending;
  assert.equal(exports(), 0);
  assert.equal(saves(), 0);
  assert.equal(page.data.posterBusy, false, '账号切换负责解锁，旧任务不能再改写状态');
});

test('an obsolete poster request cannot unlock the next account request', async () => {
  const requests = [];
  const { page, account, downloads } = posterReader({ request: () => new Promise(resolve => requests.push(resolve)) });
  const oldTask = page.generatePoster();
  await new Promise(resolve => setImmediate(resolve));
  account.token = 'account-two';
  page.invalidatePosterAvailability();
  page.posterCapability = { token: 'account-two', contentID: 'content-one', version: '3', owner: 'owner-a', sequence: page.posterCapabilitySequence };
  page.data.posterAvailable = true;
  const newTask = page.generatePoster();
  await new Promise(resolve => setImmediate(resolve));
  requests[0]({ poster_url: 'https://example.test/old-qr.png' });
  await oldTask;
  assert.equal(page.data.posterBusy, true, '旧任务 finally 不得解锁新任务');
  requests[1]({ poster_url: 'https://example.test/new-qr.png' });
  await new Promise(resolve => setImmediate(resolve));
  downloads[0].fail({ errMsg: 'downloadFile:fail timeout' });
  await newTask;
  assert.equal(page.data.posterBusy, false);
});

test('the first share uses the first content image before cover preparation starts', () => {
  const { page } = posterReader();
  page.data.content = { title: '首图笔记' };
  page.data.media = [
    { kind: 'video', url: 'https://example.test/video.mp4' },
    { kind: 'image', url: 'https://example.test/first.jpg' },
  ];

  assert.equal(page.getFriendSharePayload().imageUrl, 'https://example.test/first.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'https://example.test/first.jpg');
});

test('legacy video shares the decoded frame and ignores an obsolete capture', async () => {
  const captures = [];
  const { page } = posterReader({
    captureVideoFirstFrame(video, current) {
      return new Promise(resolve => captures.push({ video, current, resolve }));
    },
    shareImages: {
      async prepareContentShareImage(sources, timeline) {
        assert.deepEqual(Array.from(sources), ['wxfile://current.jpg']);
        return timeline ? 'wxfile://current-timeline.jpg' : 'wxfile://current-chat.jpg';
      },
    },
  });
  const video = { kind: 'video', media_id: 'video-1', url: 'wxfile://video.mp4' };
  page.data.content = { title: '旧视频' };
  page.data.presentationView = { kind: 'video', media: [video] };
  page.data.videoSharePreparing = true;
  page.loadSequence = 1;
  const old = page.prepareVideoShareFrame('old', video, 1, false, true);
  page.loadSequence = 2;
  const current = page.prepareVideoShareFrame('current', video, 2, false, true);
  assert.equal(captures[0].current(), false);
  captures[0].resolve('wxfile://old.jpg');
  await old;
  assert.equal(page.data.videoSharePreparing, true);
  assert.equal(page.getFriendSharePayload().path, undefined);

  captures[1].resolve('wxfile://current.jpg');
  await current;
  assert.equal(page.data.videoSharePreparing, false);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://current-chat.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://current-timeline.jpg');
  await page.prepareVideoShareFrame('current', video, 2, false);
  assert.equal(captures.length, 2);
});

test('reader uses separate branded fallbacks when a note has no share image', () => {
  const { page } = posterReader();
  delete page.data.content.cover;
  assert.match(page.getFriendSharePayload().imageUrl, /home-chat\.jpg$/);
  assert.match(page.getTimelineSharePayload().imageUrl, /home-timeline-v2\.jpg$/);
});

test('a pending server video cover stops retrying when the reader is hidden', async () => {
  const timers = [];
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    setTimeout(callback, delay) { timers.push({ callback, delay }); },
  });
  const video = { kind: 'video', media_id: 'video-1', url: 'wxfile://video.mp4' };
  page.data.content = { title: '旧视频' };
  page.data.presentationView = { kind: 'video', media: [video] };
  page.data.videoSharePreparing = true;
  page.loadSequence = 1;
  page.pageVisible = true;
  const pending = page.prepareVideoShareFrame('video', video, 1, false);
  downloads[0].success({ statusCode: 202, header: { 'Retry-After': '1' } });
  assert.equal(timers[0].delay, 1000);
  page.pageVisible = false;
  timers[0].callback();
  assert.equal(downloads.length, 1);
  await pending;
  assert.equal(page.data.videoSharePreparing, true);
});

test('a document renders the first page as a centered filled friend cover', async () => {
  const { page } = posterReader({
    shareImages: {
      async prepareShareCardImage(source, fit) {
        assert.equal(source, 'wxfile://page-one.jpg');
        assert.equal(fit, 'cover');
        return 'wxfile://document-card.jpg';
      },
    },
  });
  page.loadSequence = 1;
  page.data.isDocument = true;
  page.data.documentPages = [{ page: 1, local_path: 'wxfile://page-one.jpg', error: '' }];
  await page.prepareNoteShareImages(page.data.content, [], 1);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://document-card.jpg');
});

test('reader reuses the in-flight friend cover without waiting for Moments', async () => {
  const jobs = [];
  const { page } = posterReader({
    shareImages: { prepareContentShareImage(sources, timeline) {
      return new Promise(resolve => jobs.push({ sources, timeline, resolve }));
    } },
  });
  const cover = page.data.content.cover.url;
  const photo = { kind: 'image', url: 'wxfile://next.jpg' };
  page.loadSequence = 1;
  const work = page.prepareNoteShareImages(page.data.content, [photo], 1);
  const shared = page.getFriendSharePayload();
  assert.equal(shared.imageUrl, cover);
  assert.equal(shared.promise, undefined);
  assert.equal(page.getTimelineSharePayload().imageUrl, cover);
  assert.deepEqual(Array.from(jobs[0].sources), [cover, photo.url]);
  assert.deepEqual(jobs.map(job => job.timeline), [false, true]);
  jobs[0].resolve('wxfile://friend-full.jpg');
  await new Promise(resolve => setImmediate(resolve));
  const result = page.getFriendSharePayload();
  assert.equal(result.imageUrl, 'wxfile://friend-full.jpg');
  assert.equal(result.path, shared.path);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://friend-full.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, cover);
  jobs[1].resolve('wxfile://timeline-full.jpg');
  await work;
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://friend-full.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://timeline-full.jpg');
  assert.match(page.getFriendSharePayload().path, /content_version=3/);
});

test('a published reader share keeps its own cover and version when the next entry loads', async () => {
  const jobs = [];
  const { page } = posterReader({
    shareImages: { prepareContentShareImage(sources, timeline) {
      return new Promise(resolve => jobs.push({ sources, timeline, resolve }));
    } },
  });
  page.loadSequence = 1;
  const first = page.prepareNoteShareImages(page.data.content, [], 1);
  const oldShare = page.getFriendSharePayload();
  assert.equal(oldShare.imageUrl, page.data.content.cover.url);

  page.loadSequence = 2;
  page.data.content = { title: '下一篇作品', cover: { url: 'wxfile://next.jpg' } };
  page.options = { content_id: 'content-two', content_version: '4' };
  const second = page.prepareNoteShareImages(page.data.content, [], 2);
  jobs[2].resolve('wxfile://next-friend.jpg');
  jobs[3].resolve('wxfile://next-moments.jpg');
  await second;

  jobs[0].resolve('wxfile://old-friend.jpg');
  jobs[1].resolve('wxfile://old-moments.jpg');
  await first;
  assert.match(oldShare.path, /content_id=content-one&content_version=3$/);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://next-friend.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://next-moments.jpg');
});

test('friend payload uses the content image immediately while the fitted cover is pending', () => {
  const { page } = posterReader({
    shareImages: { prepareContentShareImage() { return new Promise(() => {}); } },
  });
  page.loadSequence = 1;
  void page.prepareNoteShareImages(page.data.content, [], 1);
  const share = page.getFriendSharePayload();
  assert.equal(share.imageUrl, page.data.content.cover.url);
  assert.equal(share.promise, undefined);
});

test('public note sharing preloads two images scoped to the exact published version', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage() { throw new Error('successful derivative must skip local rendering'); } },
  });
  page.loadSequence = 1;
  page.options.untracked_share = '1';
  const work = page.prepareNoteShareImages(page.data.content, [], 1);
  const share = page.getFriendSharePayload();
  assert.equal(share.imageUrl, page.data.content.cover.url);
  assert.deepEqual(downloads.map(job => job.url), ['chat-cover', 'timeline-cover'].map(format =>
    'https://example.test/api/v1/miniprogram/tracking/contents/content-one/versions/3/share-cover?format=' + format));
  assert.ok(downloads.every(job => !job.header), 'a reusable public derivative sends no login headers');
  downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://share-chat.jpg' });
  downloads[1].success({ statusCode: 200, tempFilePath: 'wxfile://share-timeline.jpg' });
  await work;
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://share-chat.jpg');
  assert.match(share.path, /content_version=3$/);
  assert.doesNotMatch(page.getTimelineSharePayload().query, /untracked_share/);
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://share-timeline.jpg');
});

test('a slow cover download does not hold back a locally fitted first share', async () => {
  const callbacks = new Map();
  const { page, downloads } = posterReader({
    localCanvas() {},
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage: async (_, timeline) => timeline ? 'wxfile://square.jpg' : 'wxfile://wide.jpg' },
    setTimeout(callback, delay) {
      callbacks.set(delay, [...(callbacks.get(delay) || []), callback]);
      return delay;
    },
    clearTimeout() {},
  });
  page.loadSequence = 1;
  const work = page.prepareNoteShareImages(page.data.content, [], 1);
  for (const startLocalRender of callbacks.get(250) || []) startLocalRender();
  assert.equal(callbacks.get(250)?.length, 2);
  assert.equal(downloads.length, 2);
  await work;
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://wide.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://square.jpg');
});

test('an older backend rejecting full formats falls back to the locally fitted covers', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage: async (_, timeline) => timeline ? 'wxfile://square.jpg' : 'wxfile://wide.jpg' },
  });
  page.loadSequence = 1;
  const work = page.prepareNoteShareImages(page.data.content, [], 1);
  for (const download of downloads) download.success({ statusCode: 400, tempFilePath: 'wxfile://error.json' });
  await work;
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://wide.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://square.jpg');
});

test('collection-only covers never call the standalone endpoint and retain their resolved source', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage: async () => '' },
  });
  page.loadSequence = 1;
  page.options.collection_id = 'collection-abc';
  await page.prepareNoteShareImages(page.data.content, [], 1, true);
  assert.equal(downloads.length, 0);
  assert.equal(page.getFriendSharePayload().imageUrl, page.data.content.cover.url);
  assert.equal(page.getTimelineSharePayload().imageUrl, page.data.content.cover.url);
});

test('an imageless note prepares title covers immediately without calling the image endpoint', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage: async () => '', prepareShareTitleImage(title, timeline) {
      assert.equal(title, '无图片的设计文章');
      return Promise.resolve(timeline ? 'wxfile://title-timeline.jpg' : 'wxfile://title-chat.jpg');
    } },
  });
  page.data.content = { title: '无图片的设计文章' };
  page.loadSequence = 1;
  const work = page.prepareNoteShareImages(page.data.content, [], 1);
  const share = page.getFriendSharePayload();
  assert.equal(share.imageUrl, '/assets/share/home-chat.jpg');
  assert.equal(downloads.length, 0);
  await work;
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://title-chat.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://title-timeline.jpg');
});

test('note shares fill the 5:4 friend frame and square Moments frame with a single centered crop', async () => {
  const calls = [], sizes = [];
  let rejectSample = false;
  const wx = {
    env: { USER_DATA_PATH: '/tmp' },
    getImageInfo({ src, success }) {
      const [width, height] = src.includes('portrait') ? [900, 1600] : src.includes('exact') ? [1000, 800] : [1600, 900];
      success({ path: src, width, height });
    },
    createOffscreenCanvas({ width, height }) {
      sizes.push([width, height]);
      const context = {
        fillRect() { calls.push([width, 'fill', this.fillStyle]); },
        drawImage(image, ...args) {
          if (rejectSample && width === 1000 && image.width === 12) throw new Error('cross-canvas draw unsupported');
          calls.push([width, image.width || 'image', this.globalAlpha || 1, ...args]);
        },
      };
      return {
        width,
        getContext() { return context; },
        createImage() { return { set src(_value) { this.onload(); } }; },
        toDataURL() { return 'data:image/jpeg;base64,AA=='; },
      };
    },
    base64ToArrayBuffer() { return new ArrayBuffer(1); },
    getFileSystemManager() { return { mkdir({ success }) { success(); }, writeFile({ success }) { success(); } }; },
  };
  const file = path.join(root, '../../utils/shareImage.js');
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(file, 'utf8'), {
    wx, exports: module.exports, console: { warn() {} }, require() { return { normalizeCosUrl: src => src }; },
  });
  await module.exports.prepareContentShareImage(['wxfile://portrait.jpg']);
  await module.exports.prepareContentShareImage(['wxfile://panorama.jpg']);
  await module.exports.prepareContentShareImage(['wxfile://exact.jpg']);
  await module.exports.prepareContentShareImage(['wxfile://panorama.jpg'], true);
  await module.exports.prepareContentShareImage(['wxfile://portrait.jpg'], true);
  assert.deepEqual(sizes, [[1000, 800], [1000, 800], [1000, 800], [1000, 1000], [1000, 1000]]);
  assert.deepEqual(calls.filter(call => call[0] === 1000 && call[1] === 'image'), [
    [1000, 'image', 1, 0, -489, 1000, 1778],
    [1000, 'image', 1, -211, 0, 1422, 800],
    [1000, 'image', 1, 0, 0, 1000, 800],
    [1000, 'image', 1, -389, 0, 1778, 1000],
    [1000, 'image', 1, 0, -389, 1000, 1778],
  ]);

  rejectSample = true;
  assert.ok(await module.exports.prepareTimelineShareImage('wxfile://another-portrait.jpg', 'contain-soft'));
  assert.deepEqual(calls.filter(call => call[0] === 1000).slice(-2), [
    [1000, 'fill', '#b8afa2'], [1000, 'image', 1, 219, 0, 563, 1000],
  ]);
});

test('failed rendering never returns an unprepared image and the title painter preserves each title', async () => {
  const painted = [], sizes = [];
  const context = {
    fillRect() {},
    measureText(text) { return { width: Array.from(text).length * 54 }; },
    fillText(text) { painted.push(text); },
  };
  const wx = {
    env: { USER_DATA_PATH: '/tmp' },
    getImageInfo({ src, success, fail }) {
      if (src.endsWith('broken.jpg')) fail({ errMsg: 'network image invalid' });
      else success({ path: src, width: 1000, height: 800 });
    },
    createOffscreenCanvas({ width, height }) {
      sizes.push([width, height]);
      return {
        getContext() { return context; },
        createImage() { return { set src(_value) { this.onerror(); } }; },
        toDataURL() { return 'data:image/jpeg;base64,AA=='; },
      };
    },
    base64ToArrayBuffer() { return new ArrayBuffer(1); },
    getFileSystemManager() { return { mkdir({ success }) { success(); }, writeFile({ success }) { success(); } }; },
  };
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, '../../utils/shareImage.js'), 'utf8'), {
    wx, exports: module.exports, console: { warn() {} }, require() { return { normalizeCosUrl: src => src }; },
  });
  assert.equal(await module.exports.prepareContentShareImage(['https://example.test/broken.jpg', 'wxfile://real.jpg']), '');
  assert.equal(await module.exports.prepareContentShareImage(['https://example.test/broken.jpg']), '');
  const chat = await module.exports.prepareShareTitleImage('第一篇设计文章');
  const timeline = await module.exports.prepareShareTitleImage('第二篇设计文章', true);
  assert.notEqual(chat, timeline);
  assert.deepEqual(sizes.slice(-2), [[1000, 800], [1000, 1000]]);
  assert.deepEqual(painted, ['第一篇设计文章', '第二篇设计文章']);
});

test('the same published version keeps its generated covers on refresh', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
  });
  page.loadSequence = 1;
  const first = page.prepareNoteShareImages(page.data.content, [], 1);
  downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://first-chat.jpg' });
  downloads[1].success({ statusCode: 200, tempFilePath: 'wxfile://first-moments.jpg' });
  await first;

  page.loadSequence = 2;
  const refresh = page.prepareNoteShareImages({ ...page.data.content }, [], 2);
  assert.equal(downloads.length, 2, 'the same source and version should not be downloaded twice');
  await refresh;
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://first-chat.jpg');
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://first-moments.jpg');
});

test('refresh keeps a ready friend cover while the Moments cover is still pending', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
  });
  page.loadSequence = 1;
  const first = page.prepareNoteShareImages(page.data.content, [], 1);
  downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://first-chat.jpg' });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://first-chat.jpg');

  page.loadSequence = 2;
  const refresh = page.prepareNoteShareImages(page.data.content, [], 2);
  assert.equal(page.getFriendSharePayload().imageUrl, 'wxfile://first-chat.jpg');
  assert.equal(downloads.length, 3, 'only the missing Moments cover is prepared again');
  downloads[1].fail();
  downloads[2].success({ statusCode: 200, tempFilePath: 'wxfile://new-moments.jpg' });
  await Promise.all([first, refresh]);
  assert.equal(page.getTimelineSharePayload().imageUrl, 'wxfile://new-moments.jpg');
});
