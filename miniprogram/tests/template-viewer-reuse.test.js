'use strict';
const assert = require('node:assert/strict');
const test = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.resolve(__dirname, '../miniprogram');
const cdn = 'https://static.jiadilingguang.com/';
const gallery = ['cover_detail_preview.jpg', 'first.jpg', 'second.jpg', 'third.jpg'].map(name => cdn + name);
const local = 'wxfile://tmp_2.jpg';
function harness({ urls = gallery, detail = {}, token = '' } = {}) {
  const requests = [], previews = [], writes = [];
  let page, clock = 1000;
  const wx = {
    getStorageSync: key => key === 'token' ? token : '',
    previewImage: opts => previews.push(opts),
    getImageInfo: opts => requests.push(opts),
    createOffscreenCanvas: () => ({
      getContext: () => ({ fillRect() {}, drawImage() {} }),
      createImage: () => ({ set src(value) { this.onload(); } }),
      toDataURL: () => 'data:image/jpeg;base64,YQ==',
    }),
    getFileSystemManager: () => ({
      mkdir: opts => opts.success(),
      writeFile: opts => { writes.push(opts.filePath); opts.success(); },
    }),
    base64ToArrayBuffer: value => value,
    env: { USER_DATA_PATH: 'wxfile://usr' },
  };
  const sandbox = { wx, setTimeout, clearTimeout, Date: { now: () => clock }, console: { warn() {}, error() {} } };
  const share = {};
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/shareImage.js'), 'utf8'), {
    ...sandbox, exports: share, require: () => require('../miniprogram/utils/asset'),
  });
  const file = path.join(root, 'pages/templatesquaredetails/templatesquaredetails.js');
  vm.runInNewContext(fs.readFileSync(file, 'utf8'), {
    ...sandbox, exports: {}, Page: def => { page = def; },
    require(name) {
      if (name.endsWith('/shareImage')) return share;
      if (name.endsWith('/parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (name.endsWith('/deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      return require(path.resolve(path.dirname(file), name));
    },
  });
  page.setData = data => Object.assign(page.data, data);
  const model = { id: 74, status: 'published', publish_scope: 'square', is_free: true, images: urls, ...detail };
  Object.assign(page.data, { imageList: urls.slice(), publicShareImages: urls.slice(), currentImageIndex: 2,
    templateId: 74, template: { ...model }, contentReady: true, isFree: model.is_free, token });
  page.publicTemplate = model;
  const tap = (index = page.data.currentImageIndex, src = page.data.imageList[index]) =>
    page.onPreviewImage({ currentTarget: { dataset: { index, src } } });
  const resolve = (name = local) => requests.splice(0).forEach(r => r.success({ path: name, width: 2400, height: 1600 }));
  const warm = async name => { const task = page.prepareCurrentShareImages(); resolve(name); await task; };
  return { page, wx, requests, previews, writes, tap, resolve, warm, switchAccount() { token = 'next'; }, expire() { clock += 60000; } };
}

test('两种分享封面共用一次读图，原生全屏只替换当前项，分享和页面保持原地址', async () => {
  const h = harness();
  const ready = h.page.prepareCurrentShareImages();
  assert.deepEqual(h.requests.map(r => r.src), [gallery[2]]);
  h.tap();
  assert.equal(h.previews[0].current, gallery[2], '弱网不等待预取');
  h.resolve();
  await ready;
  h.tap();
  const preview = h.previews[1];
  assert.equal(preview.current, local);
  assert.deepEqual(Array.from(preview.urls), [gallery[0], gallery[1], local, gallery[3]]);
  assert.equal(preview.showmenu, false);
  assert.equal(h.writes.length, 2);
  assert.ok(h.writes.includes(h.page.data.timelineShareImageUrl));
  assert.ok(h.writes.includes(h.page.data.shareImageUrl));
  assert.equal(h.page.data.shareImageSourceUrl, gallery[2]);
  assert.deepEqual(h.page.data.imageList, gallery);
  assert.ok(!JSON.stringify(h.page.data).includes(local));
  await h.page.prepareCurrentShareImages();
  assert.equal(h.requests.length, 0, '已缓存的封面不触发额外取图');
  h.tap();
  assert.equal(h.previews.at(-1).current, local);
});

test('原生本地文件失败只重试一次，失效路径不再命中', async () => {
  const h = harness();
  await h.warm('http://tmp/file.jpg');
  h.tap();
  assert.equal(h.previews[0].current, 'http://tmp/file.jpg');
  h.previews[0].fail();
  h.previews[0].fail();
  assert.equal(h.previews.length, 2);
  assert.deepEqual(Array.from(h.previews[1].urls), gallery);
  assert.equal(h.previews[1].current, gallery[2]);
  assert.equal(h.previews[1].showmenu, false);
  h.tap();
  assert.equal(h.previews.at(-1).current, gallery[2]);
});

test('隐藏、销毁、换号、权益变化或滑到别图后，原生失败回调不重开旧图', async () => {
  for (const change of [h => h.page.onHide(), h => h.page.onUnload(), h => h.switchAccount(),
    h => h.page.setData({ isFree: false }), h => h.page.setData({ currentImageIndex: 1 }),
    h => h.page.setData({ imageList: [gallery[0], gallery[1], gallery[2]] })]) {
    const h = harness({ token: 'first' });
    await h.warm();
    h.tap();
    assert.equal(h.previews[0].current, local);
    change(h);
    h.previews[0].fail();
    assert.equal(h.previews.length, 1);
  }
});

test('换号后即使没有 onShow 也不打开上一账号的授权图；详情切换时丢弃旧事件', async () => {
  const h = harness({ token: 'first' });
  await h.warm();
  h.tap(2, gallery[1]);
  h.switchAccount();
  h.tap();
  assert.equal(h.previews.length, 0);
});

test('签名、外站、非广场、非公开、付费及缩略图不复用本地文件，不改变预览 URL', async () => {
  for (const detail of [{ status: 'draft' }, { publish_scope: 'homepage_only' }, { is_free: false }]) {
    const h = harness({ detail });
    await h.warm(); h.tap();
    assert.equal(h.previews[0].current, gallery[2]);
  }
  for (const url of [gallery[2] + '?signature=test', gallery[2] + '#id', 'https://example.org/pic.jpg',
    cdn + 'x_list_thumb.jpg', cdn + 'x_detail_preview.jpg']) {
    const h = harness({ urls: [gallery[0], gallery[1], url] });
    await h.warm(); h.tap();
    assert.equal(h.previews[0].current, url);
  }
  const h = harness();
  h.page.data.imageList[2] = cdn + 'unlocked.jpg';
  const preparing = h.page.prepareCurrentShareImages();
  assert.ok(h.requests.every(r => r.src === gallery[0]));
  h.resolve(); await preparing; h.tap();
  assert.equal(h.previews[0].current, cdn + 'unlocked.jpg');
});

test('旧图晚回、过期、非临时路径、预取失败均走远程，隐藏期间不重建复用', async () => {
  for (const operation of ['expire', 'late', 'hide', 'invalid', 'fail', 'reload']) {
    const h = harness();
    const ready = h.page.prepareCurrentShareImages();
    if (operation === 'late') h.page.setData({ currentImageIndex: 1 });
    if (operation === 'hide') h.page.onHide();
    if (operation === 'reload') h.page.detailRequestID++;
    if (operation === 'fail') h.requests.splice(0).forEach(r => r.fail(new Error('network')));
    h.resolve(operation === 'invalid' ? 'https://example.org/other.jpg' : local);
    await ready;
    if (operation === 'hide') h.page.onShow();
    if (operation === 'expire') h.expire();
    h.tap();
    assert.equal(h.previews.at(-1).current, gallery[h.page.data.currentImageIndex], operation);
  }
});

test('账号接口明确拒绝或下架时撤销预览，旧的本地回调不回退到已失权的地址', async () => {
  for (const code of [403, 404, 410]) {
    const h = harness({ token: 'first' });
    await h.warm();
    h.tap();
    assert.equal(h.previews[0].current, local);
    h.wx.request = opts => opts.success({ statusCode: code === 410 ? 200 : code, data: { code } });
    await h.page.loadTemplateAccountEnhancement('first');
    h.previews[0].fail();
    h.tap();
    assert.equal(h.previews.length, 1);
    h.wx.request = opts => opts.success({ statusCode: 200, data: { code: 0, data: h.page.publicTemplate } });
    await h.page.loadTemplateAccountEnhancement('first');
    h.tap();
    assert.equal(h.previews.at(-1).current, gallery[2]);
  }
});

test('账号失效后不再打开含解锁原图的图集，匿名公开浏览仍可用', async () => {
  for (const authorized of [true, false]) {
    const h = harness({ token: 'first' });
    h.wx.request = opts => opts.success({ statusCode: 401, data: { code: 401 } });
    if (authorized) h.page.data.imageList[1] = cdn + 'unlocked.jpg';
    await h.page.loadTemplateAccountEnhancement('first');
    h.tap();
    assert.equal(h.previews.length, authorized ? 0 : 1);
  }
});

test('首次原图获取失败后，下一轮两种分享封面可以重新共用一次有效取图', async () => {
  const h = harness();
  const initial = h.page.prepareCurrentShareImages();
  assert.equal(h.requests.length, 1);
  h.requests.shift().fail({errMsg:'offline'});
  await initial;
  h.tap();
  assert.equal(h.previews.at(-1).current, gallery[2]);
  const retry = h.page.prepareCurrentShareImages();
  assert.equal(h.requests.length, 1);
  h.resolve();
  await retry;
  assert.equal(h.writes.length, 2);
  h.tap();
  assert.equal(h.previews.at(-1).current, local);
});

test('同一次分享复用输入重试时不复用失败结果', async () => {
  const h = harness();
  const src = gallery[2];
  const source = h.page.shareImageSource(src);
  const pair = () => Promise.all([false, true].map(t => h.page.preparePublicShareImage(src, t, source)));
  const task = pair();
  assert.equal(h.requests.length, 1);
  h.requests.shift().fail({errMsg:'offline'});
  await task;
  const retry = pair();
  assert.equal(h.requests.length, 1);
  h.resolve();
  assert.ok((await retry).every(Boolean));
});

test('选中派生预览时不猜测原图次序，切到原图后只复用当前原件', async () => {
  const preview = cdn + 'derived_images/templates/74/cover_detail_preview.jpg';
  const originals = [gallery[3], gallery[1], gallery[2]];
  const urls = [preview, ...originals];
  const h = harness({ urls, detail: { preview_url: preview, images: originals } });
  h.page.data.currentImageIndex = 0;
  await h.warm('wxfile://tmp/preview.jpg');
  h.tap();
  assert.equal(h.previews[0].current, preview);
  assert.deepEqual(Array.from(h.previews[0].urls), urls);
  h.page.data.currentImageIndex = 3;
  await h.warm();
  h.tap();
  assert.equal(h.previews[1].current, local);
  assert.deepEqual(Array.from(h.previews[1].urls), [preview, ...originals.slice(0, 2), local]);
});

test('首滑立即共用原图，临时路径一到就能全屏，停稳后才绘制两种封面', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();
  const next = 'wxfile://tmp_3.jpg';
  h.page.onSwiperChange({ detail: { current: 3 } });
  assert.deepEqual(h.requests.map(r => r.src), [gallery[3]]);
  h.tap();
  assert.equal(h.previews[0].current, gallery[3], '弱网不等待原图或封面');
  h.resolve(next);
  h.tap();
  assert.equal(h.previews[1].current, next, '原生回调拿到路径即可复用');
  t.mock.timers.tick(40);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.writes.length, 0);
  t.mock.timers.tick(60);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.requests.length, 0, '绘制不能再下载同一张图');
  assert.equal(h.writes.length, 2);
  assert.equal(h.page.data.shareImageSourceUrl, gallery[3]);
  assert.equal(h.page.data.timelineShareImageSourceUrl, gallery[3]);
  assert.equal(h.page.data.imageList[3], gallery[3]);
});

test('滑动后直接分享和两种封面共用在途取图，已缓存双封面不另发请求', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();
  await h.warm();
  h.page.onSwiperChange({ detail: { current: 3 } });
  const share = h.page.onShareAppMessage();
  assert.ok(share.promise);
  assert.equal(h.requests.length, 1);
  t.mock.timers.tick(100);
  assert.equal(h.requests.length, 1);
  h.resolve('wxfile://tmp_3.jpg');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal((await share.promise).imageUrl, h.page.data.shareImageUrl);
  assert.equal(h.writes.length, 4);
  h.page.onSwiperChange({ detail: { current: 2 } });
  t.mock.timers.tick(100);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.requests.length, 0);
  assert.equal(h.writes.length, 4);
});

test('连续滑动只取首尾原图，仅为最后停留图片绘制封面，迟到的首图不会覆盖', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();
  for (const current of [3, 0, 1, 2, 1]) {
    h.page.onSwiperChange({ detail: { current } });
    t.mock.timers.tick(40);
  }
  assert.deepEqual(h.requests.map(r => r.src), [gallery[3]]);
  const stale = h.requests.shift();
  assert.equal(h.writes.length, 0);
  t.mock.timers.tick(60);
  assert.deepEqual(h.requests.map(r => r.src), [gallery[1]]);
  h.resolve('wxfile://tmp_1.jpg');
  stale.success({ path: 'wxfile://tmp_3.jpg', width: 2400, height: 1600 });
  await new Promise(resolve => setImmediate(resolve));
  h.tap();
  assert.equal(h.previews[0].current, 'wxfile://tmp_1.jpg');
  assert.equal(h.writes.length, 2);
  assert.equal(h.page.data.shareImageSourceUrl, gallery[1]);
});

test('首滑取图失败不污染双封面重试，切后台和卸载取消未绘制的封面', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const action of ['onHide', 'onUnload', 'retry']) {
    const h = harness();
    h.page.onSwiperChange({ detail: { current: 3 } });
    assert.equal(h.requests.length, 1);
    if (action === 'retry') {
      h.requests.shift().fail({ errMsg: 'offline' });
    } else {
      h.page[action]();
      h.resolve('wxfile://tmp_3.jpg');
    }
    await new Promise(resolve => setImmediate(resolve));
    t.mock.timers.tick(100);
    if (action === 'retry') {
      assert.equal(h.requests.length, 1);
      h.resolve('wxfile://tmp_retry.jpg');
      await new Promise(resolve => setImmediate(resolve));
      h.tap();
      assert.equal(h.previews[0].current, 'wxfile://tmp_retry.jpg');
      assert.equal(h.writes.length, 2);
    } else {
      assert.equal(h.requests.length, 0);
      assert.equal(h.writes.length, 0);
      h.tap();
      assert.equal(h.previews.length, 0);
    }
  }
});

test('无画布、非公开原图、签名、付费、换号或撤权场景不启动首滑取图', t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const alter of [h => { delete h.wx.createOffscreenCanvas; },
    h => { h.page.data.imageList[3] = cdn + 'unlocked.jpg'; },
    h => { h.page.data.publicShareImages[3] = h.page.data.imageList[3] += '?signature=mock'; },
    h => { h.page.data.isFree = false; }, h => h.switchAccount(),
    h => { h.page.viewerBlocked = true; }]) {
    const h = harness({ token: 'first' });
    alter(h);
    h.page.onSwiperChange({ detail: { current: 3 } });
    assert.equal(h.requests.length, 0);
    h.page.onHide();
  }
});

test('零字节冷开只同步调用一次原生预览，无画布时不额外取图', async () => {
  const h = harness();
  delete h.wx.createOffscreenCanvas;
  const prepare = h.page.prepareCurrentShareImages();
  h.tap();
  assert.equal(h.previews.length, 1);
  assert.equal(h.previews[0].current, gallery[2]);
  assert.deepEqual(Array.from(h.previews[0].urls), gallery);
  await prepare;
  assert.equal(h.requests.length, 0);
  assert.equal(h.writes.length, 0);
});

async function openOriginal(h) {
  require('../miniprogram/utils/perf').clearPageCaches();
  const { page } = h;
  Object.assign(page, {
    requestPublicTemplateDetail: async () => page.publicTemplate,
    loadTemplateRecentViews() {}, loadLikedState() {}, loadComments() {},
  });
  page.requestedShareImageRef = page.buildShareImageRef(page.data.imageList[2]);
  const prepare = page.prepareCurrentShareImages;
  page.prepareCurrentShareImages = function () { return h.coverReady = prepare.call(this); };
  await page.loadTemplateDetail();
  assert.equal(page.data.currentImageIndex, 2);
  assert.ok(h.coverReady);
  h.heroLoaded = () => page.onHeroImageLoad({ currentTarget: { dataset: { index: 2, src: page.data.imageList[2] } } });
}

test('详情直达立即全屏，同步打开远程原图，返回前封面与相邻图均让路', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();
  await openOriginal(h);
  h.tap();
  assert.equal(h.previews.length, 1);
  assert.equal(h.previews[0].current, gallery[2]);
  assert.equal(h.requests.length, 0);
  h.page.onHide();
  h.heroLoaded();
  t.mock.timers.tick(1000);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.heroNeighborsReady, false);
  assert.equal(h.requests.length, 0);
  h.page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.heroNeighborsReady, true);
  assert.deepEqual(h.requests.map(r => r.src), [gallery[2]]);
  h.resolve();
  await h.coverReady;
  assert.equal(h.writes.length, 2);
  h.tap();
  assert.equal(h.previews[1].current, local);
});

test('原生预览失败立刻恢复，未触发隐藏或没有主图加载回调均可按时恢复', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const reason of ['fail', 'visible', 'no-load', 'loaded']) {
    const h = harness();
    await openOriginal(h);
    assert.equal(h.requests.length, 0);
    if (reason === 'fail' || reason === 'visible') {
      h.tap();
      h.heroLoaded();
      t.mock.timers.tick(160);
      await new Promise(resolve => setImmediate(resolve));
      assert.equal(h.requests.length, 0);
      if (reason === 'fail') h.previews[0].fail();
      else t.mock.timers.tick(400);
    } else if (reason === 'loaded') h.heroLoaded();
    else t.mock.timers.tick(120);
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(h.requests.map(r => r.src), [gallery[2]], reason);
    h.resolve();
    await h.coverReady;
    t.mock.timers.tick(1000);
    assert.equal(h.writes.length, 2);
    assert.equal(h.requests.length, 0);
  }
});

test('直达尚未起图时立即分享可以跳过低优先级等待，两种封面仍共用一次请求', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();
  await openOriginal(h);
  assert.equal(h.requests.length, 0);
  assert.equal(h.page.onShareTimeline().imageUrl, gallery[2]);
  const message = h.page.onShareAppMessage();
  assert.equal(h.requests.length, 1);
  h.resolve();
  await h.coverReady;
  assert.equal((await message.promise).imageUrl, h.page.data.shareImageUrl);
  assert.equal(h.writes.length, 2);
  assert.equal(h.requests.length, 0);
});

test('直达切图、卸载、撤权或换号后，旧预览失败不得唤醒已取消的封面', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const reason of ['swipe', 'unload', 'denied', 'switch']) {
    const h = harness();
    await openOriginal(h);
    h.tap();
    assert.equal(h.requests.length, 0);
    const initial = h.coverReady;
    if (reason === 'swipe') h.page.onSwiperChange({ detail: { current: 3 } });
    if (reason === 'unload') h.page.onUnload();
    if (reason === 'denied') h.page.viewerBlocked = true;
    if (reason === 'switch') h.switchAccount();
    h.previews[0].fail();
    t.mock.timers.tick(1000);
    await initial;
    assert.deepEqual(h.requests.map(r => r.src), reason === 'swipe' ? [gallery[3]] : [], reason);
    if (reason === 'swipe') {
      h.resolve('wxfile://tmp_3.jpg');
      await h.coverReady;
      assert.equal(h.page.data.shareImageSourceUrl, gallery[3]);
    }
  }
});

test('无画布、非公开免费原图、派生预览、带签名的详情均沿用原调用时机', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const reason of ['no-canvas', 'paid', 'preview', 'signed']) {
    const urls = [...gallery];
    if (reason === 'preview') urls[2] = cdn + 'page_detail_preview.jpg';
    if (reason === 'signed') urls[2] += '?signature=mock';
    const h = harness({ urls, detail: { is_free: reason !== 'paid' } });
    if (reason === 'no-canvas') delete h.wx.createOffscreenCanvas;
    await openOriginal(h);
    assert.equal(h.requests.length, reason === 'no-canvas' ? 0 : 1);
    h.resolve();
    await h.coverReady;
    h.tap();
    assert.equal(h.previews[0].current, urls[2]);
  }
});

test('原图读取成功但临时文件在画布打开前已失效，重试时重新取图', async () => {
  const h = harness();
  const createCanvas = h.wx.createOffscreenCanvas;
  h.wx.createOffscreenCanvas = () => ({
    ...createCanvas(),
    createImage: () => ({ set src(value) { this.onerror(new Error('temporary file removed')); } }),
  });
  await h.warm();
  assert.equal(h.writes.length, 0);
  h.tap();
  assert.equal(h.previews[0].current, gallery[2]);
  h.wx.createOffscreenCanvas = createCanvas;
  const retry = h.page.prepareCurrentShareImages();
  assert.deepEqual(h.requests.map(r => r.src), [gallery[2]]);
  h.resolve('wxfile://tmp_recovered.jpg');
  await retry;
  assert.equal(h.writes.length, 2);
  h.tap();
  assert.equal(h.previews[1].current, 'wxfile://tmp_recovered.jpg');
});

test('原图预读没有回调时释放双封面缓存，重试成功后忽略旧回调', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const h = harness();
  h.page.onSwiperChange({ detail: { current: 3 } });
  t.mock.timers.tick(120);
  const stale = h.requests.shift();
  assert.equal(stale.src, gallery[3]);
  t.mock.timers.tick(10000);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.writes.length, 0);
  const retry = h.page.prepareCurrentShareImages();
  assert.deepEqual(h.requests.map(req => req.src), [gallery[3]], '同一张图超时后应重新读取');
  h.resolve('wxfile://tmp_retry.jpg');
  await retry;
  stale.success({ path: 'wxfile://tmp_stale.jpg', width: 2400, height: 1600 });
  stale.fail(new Error('late failure'));
  h.tap();
  assert.equal(h.previews[0].current, 'wxfile://tmp_retry.jpg');
  assert.equal(h.writes.length, 2);
  h.page.onUnload();
});
