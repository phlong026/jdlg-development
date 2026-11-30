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

test('综合设计各页签一直显示跟随原图，缺少主图时提示并保留手选比例', () => {
  const { page, calls, chooseRatio, selectTab } = loadPage();
  page.onDeleteStyleOriginal();
  for (const tab of ['style', 'poster', 'cultural', 'parentWorkshop']) {
    selectTab(tab);
    chooseRatio('9:16');
    chooseRatio('source');
    assert.equal(calls.toasts.at(-1), '请先上传主图');
    assert.equal(page.data.activeCanvas, '9:16');
    assert.equal(page.data.activeMainImage, '');
  }
  const markup = fs.readFileSync(path.join(miniRoot, 'pages/allrounddesign/allrounddesign.wxml'), 'utf8');
  assert.match(markup, /aria-disabled="\{\{!activeMainImage\}\}"/);
  assert.match(markup, /请先上传主图/);
  assert.doesNotMatch(markup, /wx:if="\{\{activeTab === 'style'\}\}"[^>]*data-value="source"/);
});

test('海报、文创、亲子首次上传自动按有序首图取宽高，分离各页签手动状态', async () => {
  const { page, calls, chooseRatio, selectTab } = loadPage({
    'first.jpg': { width: 931, height: 1377, orientation: 'right' },
  });
  page.setData({ posterTheme: '海报', productType: '杯子', parentTheme: '贴纸' });
  const fields = { poster: 'posterReferenceImages', cultural: 'culturalReferenceImages', parentWorkshop: 'parentReferenceImages' };
  for (const [tab, field] of Object.entries(fields)) {
    selectTab(tab);
    chooseRatio('16:9');
    page.chooseImages = async () => ['first.jpg', 'second.png'];
    await page.appendReferenceImages(field);
    assert.equal(page.data.activeCanvas, 'source');
    assert.equal(page.data.activeMainImage, 'first.jpg');
    await page.onGenerateDesign();
    const { data, url } = calls.requests.at(-1);
    assert.match(url, tab === 'parentWorkshop' ? /\/ai\/parent-child-design$/ : /\/ai\/allround-design$/);
    assert.equal(data.canvas, 'source');
    assert.equal(data.original_image, 'https://cdn.example/first.jpg');
    assert.deepEqual(data.original_image_urls, ['https://cdn.example/first.jpg']);
    assert.deepEqual(data.reference_images, ['https://cdn.example/first.jpg', 'https://cdn.example/second.png']);
    assert.deepEqual(data.ordered_image_urls, data.reference_images);
    assert.equal(data.source_width, 1377);
    assert.equal(data.source_height, 931);
    chooseRatio('9:16');
    page.deleteReferenceImage(field, 0);
    assert.equal(page.data.activeCanvas, '9:16');
    assert.equal(page.data.activeMainImage, 'second.png');
    await page.onGenerateDesign();
    assert.equal(calls.requests.at(-1).data.canvas, '9:16');
    assert.equal(Object.hasOwn(calls.requests.at(-1).data, 'source_width'), false);
  }
  assert.deepEqual(calls.reads, ['first.jpg', 'first.jpg', 'first.jpg']);
});

test('风格变换首次上传自动选中，有主图的换图保留手选比例', async () => {
  const { page, chooseRatio, selectTab } = loadPage();
  chooseRatio('9:16');
  page.chooseImages = async () => ['replace.png'];
  await page.onUploadStyleOriginal();
  assert.equal(page.data.activeCanvas, '9:16');

  page.onDeleteStyleOriginal();
  assert.equal(page.data.activeMainImage, '');
  await page.onUploadStyleOriginal();
  assert.equal(page.data.activeCanvas, 'source');
  assert.equal(page.data.activeMainImage, 'replace.png');

  selectTab('poster');
  await page.appendReferenceImages('posterReferenceImages');
  chooseRatio('1:1');
  selectTab('style');
  assert.equal(page.data.activeCanvas, 'source');
});

test('文创删完参考图后按原文生图手动比例提交', async () => {
  const { page, calls, chooseRatio, selectTab } = loadPage();
  selectTab('cultural');
  page.setData({ productType: '杯子' });
  chooseRatio('16:9');
  page.chooseImages = async () => ['main.png'];
  await page.appendReferenceImages('culturalReferenceImages');
  chooseRatio('9:16');
  page.deleteReferenceImage('culturalReferenceImages', 0);
  assert.equal(page.data.activeMainImage, '');
  assert.equal(page.data.activeCanvas, '16:9');

  await page.onGenerateDesign();
  const { data } = calls.requests[0];
  assert.equal(data.canvas, '16:9');
  assert.equal(Object.hasOwn(data, 'original_image'), false);
  assert.equal(Object.hasOwn(data, 'source_width'), false);
  assert.deepEqual(data.reference_images, []);
  assert.deepEqual(calls.reads, []);
  assert.deepEqual(calls.uploads, []);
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
