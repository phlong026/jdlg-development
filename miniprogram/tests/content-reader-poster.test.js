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
      if (id === '../../utils/tracking/index') return { preheatTimelineShare() {} };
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
    setData(values) { Object.assign(this.data, values); },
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
  const shared = page.onShareAppMessage();
  assert.equal(shared.imageUrl, cover);
  assert.equal(typeof shared.promise?.then, 'function');
  assert.equal(page.timelineShareValue().imageUrl, cover);
  assert.deepEqual(Array.from(jobs[0].sources), [cover, photo.url]);
  assert.deepEqual(jobs.map(job => job.timeline), [false, true]);
  jobs[0].resolve('wxfile://friend-crop.jpg');
  const result = await shared.promise;
  assert.equal(result.imageUrl, 'wxfile://friend-crop.jpg');
  assert.equal(result.path, shared.path);
  assert.equal(page.onShareAppMessage().imageUrl, 'wxfile://friend-crop.jpg');
  assert.equal(page.timelineShareValue().imageUrl, cover);
  jobs[1].resolve('wxfile://timeline-crop.jpg');
  await work;
  assert.equal(page.onShareAppMessage().imageUrl, 'wxfile://friend-crop.jpg');
  assert.equal(page.timelineShareValue().imageUrl, 'wxfile://timeline-crop.jpg');
  assert.match(page.onShareAppMessage().path, /content_version=3/);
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
  const oldShare = page.onShareAppMessage();
  assert.equal(typeof oldShare.promise?.then, 'function');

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
  const oldResult = await oldShare.promise;
  assert.match(oldResult.path, /content_id=content-one&content_version=3$/);
  assert.equal(oldResult.imageUrl, 'wxfile://old-friend.jpg');
  assert.equal(page.onShareAppMessage().imageUrl, 'wxfile://next-friend.jpg');
  assert.equal(page.timelineShareValue().imageUrl, 'wxfile://next-moments.jpg');
});

test('friend share falls back after its cover deadline and preserves the original link', async () => {
  let expire;
  const { page } = posterReader({
    setTimeout(callback, delay) { assert.equal(delay, 800); expire = callback; return 1; },
    clearTimeout() {},
    shareImages: { prepareContentShareImage() { return new Promise(() => {}); } },
  });
  page.loadSequence = 1;
  void page.prepareNoteShareImages(page.data.content, [], 1);
  const share = page.onShareAppMessage();
  assert.equal(typeof expire, 'function');
  expire();
  const result = await share.promise;
  assert.equal(result.imageUrl, page.data.content.cover.url);
  assert.equal(result.path, share.path);
});

test('public note sharing preloads two images scoped to the exact published version', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage() { throw new Error('successful derivative must skip local crop'); } },
  });
  page.loadSequence = 1;
  page.options.untracked_share = '1';
  const work = page.prepareNoteShareImages(page.data.content, [], 1);
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, page.data.content.cover.url);
  assert.deepEqual(downloads.map(job => job.url), ['chat', 'timeline'].map(format =>
    'https://example.test/api/v1/miniprogram/tracking/contents/content-one/versions/3/share-cover?format=' + format));
  assert.ok(downloads.every(job => !job.header), 'a reusable public derivative sends no login headers');
  downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://share-chat.jpg' });
  downloads[1].success({ statusCode: 200, tempFilePath: 'wxfile://share-timeline.jpg' });
  await work;
  assert.equal((await share.promise).imageUrl, 'wxfile://share-chat.jpg');
  assert.match(share.path, /content_version=3&untracked_share=1$/);
  assert.equal(page.timelineShareValue().imageUrl, 'wxfile://share-timeline.jpg');
});

test('collection-only covers never call the standalone endpoint, and a failed crop keeps the work image', async () => {
  const { page, downloads } = posterReader({
    trackingApi: { ORIGIN: 'https://example.test', ROOT: '/api/v1/miniprogram/tracking' },
    shareImages: { prepareContentShareImage: async () => '' },
  });
  page.loadSequence = 1;
  page.options.collection_id = 'collection-abc';
  const source = page.data.content.cover.url;
  await page.prepareNoteShareImages(page.data.content, [], 1, true);
  assert.equal(downloads.length, 0);
  assert.equal(page.onShareAppMessage().imageUrl, source);
  assert.equal(page.timelineShareValue().imageUrl, source);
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
  const share = page.onShareAppMessage();
  assert.equal(share.imageUrl, undefined, 'the native capture is available if no image has loaded yet');
  assert.equal(downloads.length, 0);
  await work;
  assert.equal((await share.promise).imageUrl, 'wxfile://title-chat.jpg');
  assert.equal(page.timelineShareValue().imageUrl, 'wxfile://title-timeline.jpg');
});

test('note cover crops only detected opaque black bands before applying the native card ratio', async () => {
  const calls = [], sizes = [], pixels = new Uint8ClampedArray(80 * 80 * 4).fill(255);
  // A tall black band plus a charcoal toolbar with a few bright controls.
  for (let y = 0; y < 22; y++) {
    for (let x = 0; x < 80; x++) {
      if (y < 3 && x < 21) continue;
      const pixel = (y * 80 + x) * 4;
      pixels.fill(y < 3 ? 27 : 0, pixel, pixel + 3);
    }
  }
  const context = {
    clearRect() {},
    fillRect() {},
    getImageData() { return { data: pixels }; },
    drawImage(_image, ...args) { calls.push(args); },
  };
  const wx = {
    env: { USER_DATA_PATH: '/tmp' },
    getImageInfo({ src, success }) { success({ path: src, width: 1000, height: 800 }); },
    createOffscreenCanvas({ width, height }) {
      sizes.push([width, height]);
      return {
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
    wx, exports: module.exports, require() { return { normalizeCosUrl: src => src }; },
  });
  await module.exports.prepareContentShareImage(['wxfile://source.jpg']);
  assert.deepEqual(sizes, [[1000, 800]]);
  assert.deepEqual(calls[1].slice(0, 4), [0, 220, 1000, 580]);
  assert.equal(calls[1][7], 800);
});

test('crop fallback prefers a validated original and the title painter preserves each title', async () => {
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
  assert.equal(await module.exports.prepareContentShareImage(['https://example.test/broken.jpg', 'wxfile://real.jpg']), 'wxfile://real.jpg');
  assert.equal(await module.exports.prepareContentShareImage(['https://example.test/broken.jpg']), '');
  const chat = await module.exports.prepareShareTitleImage('第一篇设计文章');
  const timeline = await module.exports.prepareShareTitleImage('第二篇设计文章', true);
  assert.notEqual(chat, timeline);
  assert.deepEqual(sizes.slice(-2), [[1000, 800], [1000, 1000]]);
  assert.deepEqual(painted, ['第一篇设计文章', '第二篇设计文章']);
});
