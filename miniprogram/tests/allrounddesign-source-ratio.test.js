'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const miniRoot = path.resolve(__dirname, '../miniprogram');

function loadPage(imageInfo = {}) {
  const calls = { reads: [], uploads: [], requests: [], toasts: [] };
  const wx = {
    showLoading() {},
    hideLoading() {},
    showToast({ title }) { calls.toasts.push(title); },
    getImageInfo({ src, success, fail }) {
      calls.reads.push(src);
      if (imageInfo[src]) success(imageInfo[src]);
      else fail();
    },
    request(options) {
      calls.requests.push({ url: options.url, data: JSON.parse(JSON.stringify(options.data)) });
      options.success({ statusCode: 200, data: { code: 0, data: { task_no: 'draw-1' } } });
    },
    navigateTo() {},
  };
  let definition;
  vm.runInNewContext(fs.readFileSync(path.join(miniRoot, 'pages/allrounddesign/allrounddesign.js'), 'utf8'), {
    exports: {},
    Page(value) { definition = value; },
    require(name) {
      if (name.endsWith('parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (name.endsWith('deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      if (name.endsWith('aiError')) return { sanitizeAIGenerationErrorMessage: value => value };
      if (name.endsWith('promptReview')) return { blockUnsafeText: () => false };
      if (name.endsWith('aiImageDimensions')) {
        const module = { exports: {}, wx };
        vm.runInNewContext(fs.readFileSync(path.join(miniRoot, 'utils/aiImageDimensions.js'), 'utf8'), module);
        return module.exports;
      }
      throw new Error('Unexpected dependency: ' + name);
    },
    wx,
  });
  const page = {
    ...definition,
    data: { ...definition.data, styleOriginalImage: 'main.png' },
    setData(value, done) { Object.assign(this.data, value); done?.(); },
    ensureAIAccount: () => 'test-token',
    requestStoneBalance: async () => 100,
    async uploadImageToOSS(localPath) {
      calls.uploads.push(localPath);
      return 'https://cdn.example/' + localPath;
    },
  };
  function chooseRatio(value) {
    page.onSelectCanvas({ currentTarget: { dataset: { value } } });
  }
  function selectTab(value) {
    page.onTabSwitch({ currentTarget: { dataset: { value } } });
  }
  return { page, calls, chooseRatio, selectTab };
}

test('综合设计的风格变换默认按上传主图读取并提交顶层宽高', async () => {
  const { page, calls } = loadPage({ 'main.png': { width: 1200, height: 900, orientation: 'up' } });
  await page.onGenerateDesign();
  assert.deepEqual(calls.reads, ['main.png']);
  assert.deepEqual(calls.uploads, ['main.png']);
  assert.match(calls.requests[0].url, /\/ai\/allround-design$/);
  assert.equal(calls.requests[0].data.design_type, 'style_transform');
  assert.equal(calls.requests[0].data.original_image, 'https://cdn.example/main.png');
  assert.equal(calls.requests[0].data.canvas, 'source');
  assert.equal(calls.requests[0].data.source_width, 1200);
  assert.equal(calls.requests[0].data.source_height, 900);
});

test('风格变换的手动选项不影响其他三个 tab 的共有比例', async () => {
  const { page, calls, chooseRatio, selectTab } = loadPage();
  chooseRatio('9:16');
  await page.onGenerateDesign();
  assert.equal(calls.requests[0].data.canvas, '9:16');
  assert.equal(Object.hasOwn(calls.requests[0].data, 'source_width'), false);
  assert.deepEqual(calls.reads, []);

  selectTab('poster');
  const poster = page.buildAllroundRequest('', []);
  assert.equal(poster.canvas, '1:1');
  chooseRatio('16:9');
  selectTab('cultural');
  const cultural = page.buildAllroundRequest('', []);
  assert.equal(cultural.canvas, '16:9');
  selectTab('parentWorkshop');
  const parent = page.buildParentRequest([]);
  assert.equal(parent.canvas, '16:9');
  selectTab('style');
  assert.equal(page.buildAllroundRequest('https://cdn.example/current.png', []).canvas, '9:16');
  for (const request of [poster, cultural, parent]) {
    assert.equal(Object.hasOwn(request, 'source_width'), false);
  }
});

test('尺寸读取失败和等待期间更换原图时自动模式不提交', async () => {
  const { page, calls } = loadPage();
  await page.onGenerateDesign();
  assert.equal(calls.requests.length, 0);
  assert.equal(calls.uploads.length, 0);
  assert.match(calls.toasts.at(-1), /读取原图尺寸.*手动/);

  let resolveBalance;
  page.requestStoneBalance = () => new Promise(resolve => { resolveBalance = resolve; });
  const submit = page.onGenerateDesign();
  page.onDeleteStyleOriginal();
  page.setData({ styleOriginalImage: 'replacement.png' });
  resolveBalance(100);
  await submit;
  assert.equal(calls.reads.length, 1);
  assert.equal(calls.requests.length, 0);
});
