'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const pages = path.resolve(__dirname, '../miniprogram/pages');
const pageNames = ['buildingreplacement', 'ruralvilladesign', 'Parentchildcreativity'];
const event = value => ({ currentTarget: { dataset: { value } } });

function harness(name, { failingUpload = '' } = {}) {
  let page;
  let pendingChoices = [];
  const toasts = [];
  const reads = [];
  const requests = [];
  const sizes = { '/interior.png': [1200, 900], '/facade.png': [900, 1200], '/site.png': [1536, 1024], '/design.png': [640, 960] };
  const wx = {
    getStorageSync: key => key === 'token' ? 'session' : undefined,
    chooseMedia({ success }) { success({ tempFiles: pendingChoices.map(tempFilePath => ({ tempFilePath })) }); },
    showToast({ title }) { toasts.push(title); },
    showLoading() {},
    hideLoading() {},
    request(options) {
      requests.push(JSON.parse(JSON.stringify(options.data)));
      options.success({ statusCode: 200, data: { code: 0, data: { task_no: 'task' } } });
    },
  };
  const modules = {
    '../../utils/parameter': { generateRequestParams() { return {}; }, paramsToHeaders() { return {}; } },
    '../../utils/deviceFingerprint': { getCachedDeviceFingerprint() { return ''; } },
    '../../utils/aiError': require('../miniprogram/utils/aiError'),
    '../../utils/aiImageDimensions': {
      async readImageDimensions(src) {
        reads.push(src);
        if (!sizes[src]) return null;
        return { width: sizes[src][0], height: sizes[src][1] };
      },
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(pages, name, name + '.js'), 'utf8'), {
    Page(value) { page = value; },
    wx,
    console: { error() {} },
    require: specifier => {
      assert.ok(modules[specifier], specifier);
      return modules[specifier];
    },
    exports: {},
  });
  page.setData = (value, done) => { Object.assign(page.data, value); done?.(); };
  page.pollTaskStatus = () => page.setData({ generating: false });
  page.uploadImageToOSS = async localPath => localPath === failingUpload ? null : 'https://example.test' + localPath;
  function choose(action, ...files) {
    pendingChoices = files;
    page[action]();
  }
  return { page, choose, toasts, requests, reads };
}

test('legacy drawing screens always offer follow-original and three manual choices', () => {
  for (const name of pageNames) {
    const wxml = fs.readFileSync(path.join(pages, name, name + '.wxml'), 'utf8');
    const option = wxml.match(/<view([^>]*data-value="source"[^>]*)>/)?.[1] || '';
    assert.match(wxml, /画面方向/);
    assert.match(option, /disabled/);
    assert.doesNotMatch(option, /wx:if/);
    assert.match(wxml, /跟随原图[\s\S]*请先上传主图/);
    const { page, toasts } = harness(name);
    page.onSelectCanvas(event('9:16'));
    page.onSelectCanvas(event('source'));
    assert.equal(page.data.selectedCanvas, '9:16');
    assert.ok(toasts.includes('请先上传主图'));
    assert.deepEqual(Array.from(page.data.canvasOptions), ['16:9', '1:1', '9:16']);
  }
});

test('building replacement uses the facade when present and keeps a later manual override', async () => {
  const { page, choose, requests, reads } = harness('buildingreplacement');
  page.onSelectCanvas(event('1:1'));
  choose('onUploadInterior', '/interior.png');
  assert.equal(page.data.selectedCanvas, 'source');
  choose('onUploadFacade', '/facade.png');
  await page.onGenerate();
  assert.deepEqual(reads, ['/facade.png']);
  assert.equal(requests[0].facade_image, 'https://example.test/facade.png');
  assert.equal(requests[0].canvas, 'source');
  assert.deepEqual([requests[0].source_width, requests[0].source_height], [900, 1200]);

  page.onSelectCanvas(event('1:1'));
  choose('onUploadFacade', '/design.png');
  await page.onGenerate();
  assert.equal(requests[1].canvas, '1:1');
  assert.equal('source_width' in requests[1], false);
  assert.deepEqual(reads, ['/facade.png']);
});

test('rural villa follows first reference in preference to a site image', async () => {
  const { page, choose, requests, reads } = harness('ruralvilladesign');
  choose('onUploadSize', '/site.png');
  page.setData({ allStepsCompleted: true });
  await page.onGenerateDesign();
  assert.deepEqual(reads, ['/site.png']);
  assert.equal(requests[0].canvas, 'source');
  assert.deepEqual([requests[0].source_width, requests[0].source_height], [1536, 1024]);

  choose('onUploadReference', '/design.png', '/interior.png');
  page.setData({ allStepsCompleted: true });
  await page.onGenerateDesign();
  assert.deepEqual(reads, ['/site.png', '/design.png']);
  assert.deepEqual(requests[1].reference_images, ['https://example.test/design.png', 'https://example.test/interior.png']);
  assert.deepEqual([requests[1].source_width, requests[1].source_height], [640, 960]);
});

test('legacy creative modes use only the selected mode first reference and keep text-only 16:9', async () => {
  const { page, choose, requests, reads } = harness('Parentchildcreativity');
  page.setData({ dollTheme: '玩偶', posterTheme: '海报' });
  page.checkCanGenerate();
  await page.onGenerate();
  assert.equal(requests[0].canvas, '16:9');
  assert.equal('source_width' in requests[0], false);

  choose('onUploadDollReference', '/interior.png');
  page.onSelectType(event('poster'));
  assert.equal(page.data.hasMainImage, false);
  choose('onUploadPosterReference', '/design.png');
  await page.onGenerate();
  assert.deepEqual(reads, ['/design.png']);
  assert.equal(requests[1].design_type, 'poster');
  assert.deepEqual(requests[1].reference_images, ['https://example.test/design.png']);
  assert.deepEqual([requests[1].source_width, requests[1].source_height], [640, 960]);

  page.onSelectCanvas(event('1:1'));
  page.onSelectType(event('cultural'));
  assert.equal(page.data.hasMainImage, false);
  page.onSelectType(event('poster'));
  assert.equal(page.data.hasMainImage, true);
  assert.equal(page.data.selectedCanvas, '1:1');
});

test('auto mode stops if the measured main photo fails to upload even when a secondary photo succeeds', async () => {
  const { page, choose, requests, toasts } = harness('ruralvilladesign', { failingUpload: '/design.png' });
  choose('onUploadSize', '/site.png');
  choose('onUploadReference', '/design.png', '/interior.png');
  page.setData({ allStepsCompleted: true });
  await page.onGenerateDesign();
  assert.deepEqual(requests, []);
  assert.ok(toasts.includes('主图未上传成功，请重试'));
});
