'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const pageRoot = path.resolve(__dirname, '../miniprogram/pages/aitoolworkbench');

function loadPage(images = {}) {
  const calls = { reads: [], uploads: [], requests: [], toasts: [] };
  let definition;
  let picker;
  const wx = {
    showLoading() {},
    hideLoading() {},
    showToast({ title }) { calls.toasts.push(title); },
    chooseMedia(options) { picker = options; },
    getImageInfo({ src, success, fail }) {
      calls.reads.push(src);
      if (images[src]) success(images[src]);
      else fail();
    },
    uploadFile({ filePath, success }) {
      calls.uploads.push(filePath);
      success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: 'https://cdn.example/' + filePath } }) });
    },
    request(options) {
      calls.requests.push(JSON.parse(JSON.stringify(options.data)));
      options.success({ statusCode: 200, data: { code: 0, data: { task_no: 'draw-1' } } });
    },
    navigateTo() {},
  };
  vm.runInNewContext(fs.readFileSync(path.join(pageRoot, 'aitoolworkbench.js'), 'utf8'), {
    exports: {},
    Page(value) { definition = value; },
    require(name) {
      if (name.endsWith('parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (name.endsWith('deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      if (name.endsWith('aiError')) return { sanitizeAIGenerationErrorMessage: value => value };
      if (name.endsWith('promptReview')) return { blockUnsafeText: () => false };
      if (name.endsWith('aiImageDimensions')) {
        const module = { exports: {}, wx };
        vm.runInNewContext(fs.readFileSync(path.resolve(pageRoot, '../../utils/aiImageDimensions.js'), 'utf8'), module);
        return module.exports;
      }
      return {};
    },
    wx,
  });
  const page = {
    ...definition,
    data: {
      ...definition.data,
      tool: { id: '2', name: '风格转换' },
      pricingLoaded: true,
      currentUnitCost: 5,
      currentCost: 5,
      drawSingleCost: 5,
      drawMultiCost: 5,
    },
    setData(value, done) { Object.assign(this.data, value); done?.(); },
    ensureToken: () => 'test-token',
    requestStoneBalance: async () => 100,
    loadStoneBalance() {},
  };
  async function upload(localPath) {
    page.onUploadOriginal();
    await picker.success({ tempFiles: [{ tempFilePath: localPath }] });
  }
  function chooseRatio(value) {
    page.onSelectCanvas({ currentTarget: { dataset: { value } } });
  }
  return { page, upload, chooseRatio, calls };
}

test('图生图默认跟随实际上传的主图，风格参考图不参与比例计算', async () => {
  const { page, upload, calls } = loadPage({ 'main.png': { width: 1300, height: 850, orientation: 'up' } });
  assert.equal(page.data.selectedCanvas, 'source');
  assert.deepEqual(Array.from(page.data.canvasOptions, option => option.value), ['source', '16:9', '1:1', '9:16']);

  page.data.visualStyleOptions = [{
    key: 'style:4', name: '风格图', sourceType: 'style', sourceId: '4',
    referenceMode: 'preview_and_model', modelReferenceImageUrl: 'https://cdn.example/style.png',
  }];
  page.data.selectedStyleOptionKey = 'style:4';
  await upload('main.png');
  await page.onStartCreate();
  assert.deepEqual(calls.reads, ['main.png']);
  assert.deepEqual(calls.uploads, ['main.png']);
  const request = calls.requests[0];
  assert.equal(request.scene, 'ai_draw_multi');
  assert.equal(request.payload.canvas, 'source');
  assert.equal(request.payload.source_width, 1300);
  assert.equal(request.payload.source_height, 850);
  assert.deepEqual(request.payload.images, ['https://cdn.example/main.png', 'https://cdn.example/style.png']);
});

test('未上传主图的跟随原图须提示，首次上传选择自动比例', async () => {
  const { page, upload, chooseRatio, calls } = loadPage({ 'first.png': { width: 1200, height: 900 } });
  chooseRatio('16:9');
  chooseRatio('source');
  assert.equal(page.data.selectedCanvas, '16:9');
  assert.equal(calls.toasts.at(-1), '请先上传主图');

  await upload('first.png');
  assert.equal(page.data.selectedCanvas, 'source');
  chooseRatio('9:16');
  page.onDeleteOriginal();
  await upload('first.png');
  assert.equal(page.data.selectedCanvas, 'source');
  const markup = fs.readFileSync(path.join(pageRoot, 'aitoolworkbench.wxml'), 'utf8');
  assert.match(markup, /aria-disabled="\{\{item.value === 'source' && !uploadedOriginalImageUrl\}\}"/);
  assert.match(markup, /请先上传主图/);
});

test('换图、删除和手动选择保留各自的尺寸语义，旋转照片按显示方向计算', async () => {
  const { page, upload, chooseRatio, calls } = loadPage({
    'old.png': { width: 1300, height: 850, orientation: 'up' },
    'camera.jpg': { width: 1200, height: 900, orientation: 'right-mirrored' },
  });
  await upload('old.png');
  chooseRatio('16:9');
  await upload('camera.jpg');
  await page.onStartCreate();
  const manual = calls.requests[0].payload;
  assert.equal(manual.canvas, '16:9');
  assert.equal(Object.hasOwn(manual, 'source_width'), false);
  assert.equal(Object.hasOwn(manual, 'source_height'), false);

  chooseRatio('source');
  await page.onStartCreate();
  const automatic = calls.requests[1].payload;
  assert.equal(automatic.source_width, 900);
  assert.equal(automatic.source_height, 1200);
  page.onDeleteOriginal();
  await page.onStartCreate();
  assert.equal(calls.requests.length, 2);
});

test('无法读取图片宽高时仅限制跟随原图，手动比例可提交', async () => {
  const { page, upload, chooseRatio, calls } = loadPage();
  await upload('unknown.png');
  await page.onStartCreate();
  assert.equal(calls.requests.length, 0);
  assert.match(calls.toasts.at(-1), /读取原图尺寸.*手动/);
  chooseRatio('1:1');
  await page.onStartCreate();
  assert.equal(calls.requests[0].payload.canvas, '1:1');
  assert.equal(Object.hasOwn(calls.requests[0].payload, 'source_width'), false);
});

test('查询余额期间删除主图，不提交旧图片和已过期的比例', async () => {
  const { page, upload, calls } = loadPage({ 'main.png': { width: 1200, height: 900, orientation: 'up' } });
  await upload('main.png');
  let resolveBalance;
  page.requestStoneBalance = () => new Promise(resolve => { resolveBalance = resolve; });
  const create = page.onStartCreate();
  page.onDeleteOriginal();
  resolveBalance(100);
  await create;
  assert.equal(calls.requests.length, 0);
});
