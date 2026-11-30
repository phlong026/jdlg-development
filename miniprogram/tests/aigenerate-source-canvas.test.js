'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const pagePath = path.resolve(__dirname, '../miniprogram/pages/aigenerate/aigenerate.js');
const source = fs.readFileSync(pagePath, 'utf8');
const dimensionsSource = fs.readFileSync(path.resolve(path.dirname(pagePath), '../../utils/aiImageDimensions.js'), 'utf8');
const mainURL = 'https://example.com/main.png';
const secondURL = 'https://example.com/second.png';
const styleURL = 'https://example.com/style.png';

function harness(options = {}) {
  let page;
  const requests = [];
  const imageReads = [];
  const toasts = [];
  const storage = { token: 'session', userInfo: { id: 7 }, ...options.storage };
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    request: request => {
      if (request.url.endsWith('/user/stones')) {
        request.success({ statusCode: 200, data: { code: 0, data: { stones: 500 } } });
      } else {
        requests.push(JSON.parse(JSON.stringify(request.data)));
        request.success({ statusCode: 200, data: { code: 0, data: { task_no: 'draw-1' } } });
      }
    },
    getImageInfo: callbacks => {
      imageReads.push(callbacks.src);
      if (options.readImage) return options.readImage(callbacks);
      callbacks.success({ width: 1200, height: 900, orientation: 'up' });
    },
    chooseMedia: callbacks => callbacks.success({ tempFiles: [{ tempFilePath: '/tmp/main.png' }] }),
    uploadFile: request => request.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: mainURL } }) }),
    navigateTo() {},
    showLoading() {},
    hideLoading() {},
    showModal() {},
    showToast({ title }) { toasts.push(title); },
  };
  const dimensions = {};
  vm.runInNewContext(dimensionsSource, { exports: dimensions, wx });
  vm.runInNewContext(source, {
    Page: definition => { page = definition; },
    exports: {},
    wx,
    console,
    require: name => {
      const mocks = {
        '../../utils/parameter': { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) },
        '../../utils/deviceFingerprint': { getCachedDeviceFingerprint: () => '' },
        '../../utils/asset': { resolveAssetPath: path => path },
        '../../utils/aiError': { sanitizeAIGenerationErrorMessage: value => value },
        '../../utils/promptReview': { blockUnsafeText: () => false },
        '../../utils/aiImageDimensions': dimensions,
      };
      if (!mocks[name]) throw new Error('unexpected module ' + name);
      return mocks[name];
    },
  });
  page.setData = (value, done) => { Object.assign(page.data, value); if (done) done.call(page); };
  page.setData({ pricingLoaded: true, drawSingleCost: 20, drawMultiCost: 30, currentUnitCost: 20, currentCost: 20 });
  return { page, requests, imageReads, toasts, storage };
}

const select = value => ({ currentTarget: { dataset: { value } } });

test('ordinary upload uses the actual local file and submits the main image width and height', async () => {
  const { page, requests, imageReads } = harness({
    readImage({ success }) { success({ width: 900, height: 1200, orientation: 'right' }); },
  });
  page.onUploadImage();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.mainImageUrl, mainURL);
  await page.onGenerate();
  assert.deepEqual(imageReads, ['/tmp/main.png']);
  const { payload } = requests[0];
  assert.equal(payload.canvas, 'source');
  assert.equal(payload.original_image_url, mainURL);
  assert.deepEqual([payload.source_width, payload.source_height], [1200, 900]);
});

test('template and style prefills are not primary images, and rendering without a primary stays 16:9', async () => {
  const { page, requests, imageReads } = harness();
  page.applyPrefillData({ reference_image_url: styleURL, style_reference_mode: true });
  assert.equal(page.data.mainImageUrl, '');
  await page.onGenerate();
  assert.equal(requests[0].payload.canvas, '16:9');
  assert.deepEqual(imageReads, []);
  page.onUploadImage();
  await new Promise(resolve => setImmediate(resolve));
  await page.onGenerate();
  assert.equal(requests[1].payload.canvas, 'source');
  assert.deepEqual(requests[1].payload.images, [mainURL, styleURL]);
});

test('tapping the disabled choice prompts the user without changing the manual ratio', () => {
  const { page, toasts } = harness();
  page.onSelectCanvas(select('9:16'));
  page.onSelectCanvas(select('source'));
  assert.equal(page.data.selectedCanvas, '9:16');
  assert.ok(toasts.includes('请先上传主图'));
});

test('first upload defaults to following the main image after a text-only manual pick', async () => {
  const { page, requests } = harness();
  page.onSelectCanvas(select('9:16'));
  await page.onGenerate();
  assert.equal(requests[0].payload.canvas, '9:16');
  page.onUploadImage();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.selectedCanvas, 'source');
  await page.onGenerate();
  assert.equal(requests[1].payload.canvas, 'source');
});

test('manual choice survives image changes and skips image information reads', async () => {
  const { page, requests, imageReads } = harness();
  page.applyImageCollectionState({ uploadedImages: [mainURL] });
  page.onSelectCanvas(select('9:16'));
  page.applyImageCollectionState({ uploadedImages: [secondURL] });
  await page.onGenerate();
  const { payload } = requests[0];
  assert.equal(payload.canvas, '9:16');
  assert.equal('source_width' in payload, false);
  assert.deepEqual(imageReads, []);
});

test('manual ratio still sends the uploaded main before a prefilled style image', async () => {
  const { page, requests, imageReads } = harness();
  page.applyPrefillData({ reference_image_url: styleURL, style_reference_mode: true });
  page.onUploadImage();
  await new Promise(resolve => setImmediate(resolve));
  page.onSelectCanvas(select('9:16'));
  await page.onGenerate();
  const { payload } = requests[0];
  assert.equal(payload.canvas, '9:16');
  assert.equal(payload.original_image_url, mainURL);
  assert.deepEqual(payload.images, [mainURL, styleURL]);
  assert.deepEqual(payload.reference_image_urls, [styleURL]);
  assert.equal('source_width' in payload, false);
  assert.deepEqual(imageReads, []);
});

test('fixed slots never treat original 2 or template reference as a replacement for original 1', async () => {
  const { page, requests, imageReads, toasts } = harness();
  page.applyImageCollectionState({ useFixedSlots: true, originalImages: ['', secondURL], referenceImages: [styleURL] });
  await page.onGenerate();
  assert.equal(page.data.mainImageUrl, '');
  assert.equal(page.data.originalImages[0], '');
  assert.equal(page.data.originalImages[1], secondURL);
  assert.equal(requests.length, 0);
  assert.ok(toasts.includes('请先上传原1'));
  page.applyImageCollectionState({ originalImages: [mainURL, secondURL] });
  await page.onGenerate();
  assert.deepEqual(imageReads, [mainURL]);
  assert.equal(requests[0].payload.original_image_url, mainURL);
  assert.deepEqual(requests[0].payload.images, [mainURL, secondURL, styleURL]);
});

test('draft restore preserves main-image provenance and reads the restored cloud URL', async () => {
  const { page, requests, imageReads } = harness({
    storage: { 'jdlg_ai_generate_local_draft_v1:7': { selectedCanvas: 'source', uploadedImages: [styleURL, mainURL], referenceOnlyImages: [styleURL] } },
    readImage({ success }) { success({ width: 1300, height: 850, orientation: 'up' }); },
  });
  assert.equal(page.restoreGenerateDraft(), true);
  await page.onGenerate();
  assert.deepEqual(imageReads, [mainURL]);
  assert.deepEqual([requests[0].payload.source_width, requests[0].payload.source_height], [1300, 850]);
});

test('draft restore keeps a manual ratio selected with a main image', async () => {
  const { page, requests, imageReads } = harness({
    storage: { 'jdlg_ai_generate_local_draft_v1:7': { selectedCanvas: '1:1', uploadedImages: [mainURL] } },
  });
  assert.equal(page.restoreGenerateDraft(), true);
  assert.equal(page.data.mainImageUrl, mainURL);
  await page.onGenerate();
  assert.equal(requests[0].payload.canvas, '1:1');
  assert.deepEqual(imageReads, []);
});

test('old task images restored for editing use the first user image when no explicit original was stored', async () => {
  const { page, requests, imageReads } = harness();
  page.applyPrefillData({ image_urls: [mainURL, secondURL] }, true);
  await page.onGenerate();
  assert.deepEqual(imageReads, [mainURL]);
  assert.equal(requests[0].payload.original_image_url, mainURL);
});

test('changing the main image during an asynchronous read stops the stale request', async () => {
  let pending;
  const { page, requests, toasts } = harness({ readImage(callbacks) { pending = callbacks; } });
  page.applyImageCollectionState({ uploadedImages: [mainURL, secondURL] });
  const generating = page.onGenerate();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(pending);
  page.applyImageCollectionState({ uploadedImages: [secondURL, mainURL] });
  pending.success({ width: 1200, height: 900, orientation: 'up' });
  await generating;
  assert.equal(requests.length, 0);
  assert.equal(page.data.generating, false);
  assert.ok(toasts.includes('图片或比例已变更，请重新生成'));
});

test('failed image information read allows retry with a manual ratio', async () => {
  const { page, requests, toasts } = harness({ readImage({ fail }) { fail(); } });
  page.applyImageCollectionState({ uploadedImages: [mainURL] });
  await page.onGenerate();
  assert.equal(requests.length, 0);
  assert.ok(toasts.includes('无法读取原图尺寸，请手动选择比例'));
  page.onSelectCanvas(select('1:1'));
  await page.onGenerate();
  assert.equal(requests[0].payload.canvas, '1:1');
});

test('home drawing page always renders the disabled original-ratio choice and hint without a main image', () => {
  const template = fs.readFileSync(pagePath.replace(/\.js$/, '.wxml'), 'utf8');
  const option = template.match(/<view([^>]*\bdata-value="source"[^>]*)>/)?.[1] || '';
  assert.doesNotMatch(option, /wx:if/);
  assert.match(option, /mainImageUrl[\s\S]*disabled/);
  assert.match(template, /data-value="source"[\s\S]+?跟随原图[\s\S]+?wx:if="{{!mainImageUrl}}"[^>]*>请先上传主图/);
});
