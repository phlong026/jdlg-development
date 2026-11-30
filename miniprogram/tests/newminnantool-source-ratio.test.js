'use strict';

const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const root = path.resolve(__dirname, '../miniprogram');
const pagePath = 'pages/newminnantool/newminnantool';
const compiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';

function loadPage(images = {}) {
  const calls = { imageReads: [], requests: [], toasts: [] };
  let definition;
  let picker;
  const wx = {
    showLoading() {},
    hideLoading() {},
    showModal() {},
    showToast({ title }) { calls.toasts.push(title); },
    getStorageSync: () => 'token',
    chooseMedia(options) { picker = options; },
    getImageInfo({ src, success, fail }) {
      calls.imageReads.push(src);
      if (images[src]) success(images[src]);
      else fail();
    },
    uploadFile({ filePath, success }) {
      success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: 'https://cdn.example/' + filePath } }) });
    },
    request(options) {
      calls.requests.push(JSON.parse(JSON.stringify(options.data)));
      options.success({ statusCode: 200, data: { code: 0, data: { task_no: 'draw-1' } } });
    },
    navigateTo() {},
  };
  const imageDimensions = { exports: {}, wx };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/aiImageDimensions.js'), 'utf8'), imageDimensions);
  vm.runInNewContext(fs.readFileSync(path.join(root, pagePath + '.js'), 'utf8'), {
    exports: {},
    Page(value) { definition = value; },
    require(name) {
      if (name.endsWith('parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (name.endsWith('deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      if (name.endsWith('aiError')) return { sanitizeAIGenerationErrorMessage: value => value };
      if (name.endsWith('promptReview')) return { blockUnsafeText: () => false };
      if (name.endsWith('aiImageDimensions')) return imageDimensions.exports;
      throw new Error('unexpected module ' + name);
    },
    wx,
  });
  const page = {
    ...definition,
    data: {
      ...definition.data,
      __profileAccessMounted: true,
      pricingLoaded: true,
      unitCost: 5,
      currentCost: 5,
      promptText: '建筑外立面',
    },
    setData(value, done) { Object.assign(this.data, value); done?.(); },
    requestStoneBalance: async () => 100,
    loadAIPricing() {},
    loadStoneBalance() {},
  };
  const event = args => ({ currentTarget: { dataset: args } });
  const chooseMode = mode => page.onSelectMode(event({ mode }));
  const chooseRatio = key => page.onSelectCanvas(event({ key }));
  const remove = target => page.onRemoveUploadImage(event({ target }));
  const setDimension = (field, value) => page.onCustomDimensionInput({ ...event({ field }), detail: { value } });
  async function upload(target, source) {
    page.onUploadImage(event({ target }));
    await picker.success({ tempFiles: [{ tempFilePath: source }] });
  }
  return { calls, page, chooseMode, chooseRatio, remove, setDimension, upload };
}

test('新闽派文生图提示先上传主图，手动尺寸保留既有接口', async () => {
  const { calls, chooseRatio, page, setDimension } = loadPage();
  chooseRatio('source');
  assert.equal(calls.toasts.at(-1), '请先上传主图');
  chooseRatio('custom');
  setDimension('width', '1232');
  setDimension('height', '832');
  await page.onStartCreate();

  const [{ scene, payload }] = calls.requests;
  assert.equal(scene, 'new_minnan_tool_text_to_image');
  assert.equal(payload.width, 1232);
  assert.equal(payload.height, 832);
  assert.equal(Object.hasOwn(payload, 'canvas'), false);
});

test('原图首次上传默认跟随，并在换图后保留手动选择及文生图画幅', async () => {
  const { calls, page, chooseMode, chooseRatio, remove, upload } = loadPage({
    'first.png': { width: 1300, height: 850, orientation: 'up' },
    'second.jpg': { width: 1200, height: 900, orientation: 'right' },
  });
  chooseRatio('landscape');
  chooseMode('image_to_image');
  chooseRatio('portrait');
  await upload('reference', 'style.jpg');
  chooseRatio('source');
  assert.equal(calls.toasts.at(-1), '请先上传主图');

  await upload('original', 'first.png');
  await page.onStartCreate();
  const automatic = calls.requests[0];
  assert.equal(automatic.scene, 'new_minnan_tool_image_to_image');
  assert.equal(automatic.payload.canvas, 'source');
  assert.deepEqual([automatic.payload.source_width, automatic.payload.source_height], [1300, 850]);
  assert.deepEqual(automatic.payload.images, ['https://cdn.example/first.png', 'https://cdn.example/style.jpg']);

  chooseRatio('portrait');
  await upload('original', 'second.jpg');
  await page.onStartCreate();
  const manual = calls.requests[1].payload;
  assert.equal(manual.canvas, 'manual');
  assert.deepEqual([manual.width, manual.height], [848, 1280]);
  assert.equal(Object.hasOwn(manual, 'source_width'), false);

  chooseMode('text_to_image');
  await page.onStartCreate();
  assert.deepEqual([calls.requests[2].payload.width, calls.requests[2].payload.height], [1280, 848]);

  chooseMode('image_to_image');
  remove('original');
  await upload('original', 'second.jpg');
  await page.onStartCreate();
  const rotated = calls.requests[3].payload;
  assert.equal(rotated.canvas, 'source');
  assert.deepEqual([rotated.source_width, rotated.source_height], [900, 1200]);
  assert.deepEqual(calls.imageReads, ['first.png', 'second.jpg', 'second.jpg']);
});

test('读取尺寸失败可以切换手动，自定义画幅要求宽高有效', async () => {
  const { calls, page, chooseMode, chooseRatio, setDimension, upload } = loadPage();
  chooseMode('image_to_image');
  await upload('original', 'unknown.jpg');
  await upload('reference', 'style.jpg');
  await page.onStartCreate();
  assert.match(calls.toasts.at(-1), /读取原图尺寸.*手动/);
  chooseRatio('custom');
  setDimension('width', '1200');
  await page.onStartCreate();
  assert.equal(calls.requests.length, 0);

  setDimension('height', '800');
  await page.onStartCreate();
  const { payload } = calls.requests[0];
  assert.equal(payload.canvas, 'manual');
  assert.deepEqual([payload.width, payload.height], [1200, 800]);
});

test('余额检查结束后不提交等待期间已更改的画幅或被删主图', async () => {
  const { calls, page, chooseMode, chooseRatio, remove, upload } = loadPage({
    'main.png': { width: 1300, height: 850 },
  });
  chooseMode('image_to_image');
  await upload('original', 'main.png');
  await upload('reference', 'style.jpg');
  for (const update of [() => chooseRatio('landscape'), () => remove('original')]) {
    let finish;
    page.requestStoneBalance = () => new Promise(resolve => { finish = resolve; });
    const draw = page.onStartCreate();
    update();
    finish(100);
    await draw;
    assert.equal(calls.requests.length, 0);
    assert.equal(page.data.generating, false);
  }
});

test('原生 WXML 两种模式都在画面方向首位显示跟随原图，并正确置灰或选中', { skip: !fs.existsSync(compiler) }, async () => {
  const context = { window: {}, console };
  vm.createContext(context);
  const code = execFileSync(compiler, ['./' + pagePath + '.wxml'], { cwd: root, encoding: 'utf8', timeout: 10000 });
  vm.runInContext(code, context);
  const render = context.$gwx('./' + pagePath + '.wxml');
  function all(node) { return [node, ...(node?.children || []).flatMap(all)]; }

  const { page, chooseMode, upload } = loadPage({ 'main.png': { width: 1300, height: 850 } });
  const firstCanvas = () => {
    const nodes = all(render(page.data));
    assert.ok(nodes.includes('画面方向'));
    return nodes.find(node => node?.attr?.class?.includes('canvas-option'));
  };
  const disabled = () => {
    const node = firstCanvas();
    assert.ok(all(node).includes('跟随原图'));
    assert.ok(all(node).includes('请先上传主图'));
    assert.match(node.attr.class, /disabled/);
    assert.equal(node.attr.ariaDisabled, true);
  };
  disabled();
  chooseMode('image_to_image');
  disabled();
  await upload('original', 'main.png');
  assert.ok(all(firstCanvas()).includes('跟随原图'));
  assert.match(firstCanvas().attr.class, /active/);
  assert.equal(firstCanvas().attr.ariaDisabled, false);
});
