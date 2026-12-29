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
  const signed = [];
  const imageReads = [];
  const toasts = [];
  const storage = { token: 'session', userInfo: { id: 7 }, ...options.storage };
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { if(options.noStorage) throw new Error('storage full'); storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
    request: request => {
      if (request.url.includes('/ai/pricing?') && options.prices) {
        request.success({ statusCode: 200, data: { code: 0, data: { prices: options.prices } } });
      } else if (request.url.endsWith('/user/stones')) {
        if (options.onBalance) options.onBalance(page);
        request.success({ statusCode: 200, data: { code: 0, data: { stones: options.balance ?? 500 } } });
      } else {
        requests.push(JSON.parse(JSON.stringify(request.data)));
        if (options.draw) return options.draw(request, storage);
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
        '../../utils/agent-api': require('../miniprogram/utils/agent-api'),
        '../../utils/miniprogram-sm-crypto/index.js': require('../miniprogram/utils/miniprogram-sm-crypto/index.js'),
        '../../utils/parameter': { generateRequestParams: (_token,body) => { signed.push(JSON.parse(JSON.stringify(body))); return {}; }, paramsToHeaders: () => ({}) },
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
  return { page, requests, imageReads, toasts, storage, signed };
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

function templatePage(options) {
  const h = harness(options);
  h.page.setData({templateId: 17, promptText: '测试私有要求', selectedGenerateCount: 2, currentCost: 40});
  return h;
}

test('模板出图按总价签名，超时重开复用同一意图，成功后才允许同参数新购', async () => {
  const first = templatePage({draw: r => r.fail({errMsg:'timeout'})});
  await first.page.onGenerate();
  const body = first.requests[0];
  assert.equal(body.expected_price, 40);
  assert.equal(body.payload.generate_count, 2);
  assert.equal(body.payload.template_id, 17);
  assert.ok(body.idempotency_key.length >= 24);
  assert.deepEqual(first.signed[0], body);
  const state = Object.entries(first.storage).filter(([key]) => key.includes('draw_intent'));
  assert.equal(state.length, 1);
  assert.doesNotMatch(JSON.stringify(state), /测试私有要求|session/);
  const retry = templatePage({storage: first.storage});
  await retry.page.onGenerate();
  assert.deepEqual(retry.requests[0], body);
  await retry.page.onGenerate();
  assert.notEqual(retry.requests[1].idempotency_key, body.idempotency_key);
});

test('模板出图扣费回执丢失且余额不足时只查原单，普通新购仍受余额限制', async () => {
  const initial = templatePage({draw: r=>r.fail({errMsg:'timeout'})});
  await initial.page.onGenerate();
  const retry = templatePage({storage:initial.storage, balance:0});
  await retry.page.onGenerate();
  assert.deepEqual(retry.requests, [{...initial.requests[0], replay_only:true}]);
  const other = templatePage({storage:{...initial.storage,userInfo:{id:9}}, balance:0});
  await other.page.onGenerate();
  assert.deepEqual(other.requests, []);
  const changed = templatePage({storage:initial.storage, balance:0});
  changed.page.setData({promptText:'独立新购'});
  await changed.page.onGenerate();
  assert.deepEqual(changed.requests, []);
});

test('模板出图拒绝旧报价，改价不自动下单，确认后仍按展示价签名', async () => {
  let reloads = 0;
  const h = templatePage({draw: r=>r.success({statusCode:409,data:{code:409,data:{reason:'price_changed'}}})});
  h.page.loadAIPricing = async () => {reloads++; h.page.setData({currentCost:50});};
  await h.page.onGenerate();
  assert.equal(h.requests.length,1);
  assert.equal(reloads,1);
  assert.equal(h.page.data.generating,false);
  assert.match(h.toasts.at(-1),/价格/);
  await h.page.onGenerate();
  assert.equal(h.requests[1].expected_price,50);
});

test('模板出图查余额时换价、换模板或无法保存重试标识均不扣款', async () => {
  for (const options of [{onBalance:p=>p.setData({currentCost:60})}, {onBalance:p=>p.setData({templateId:18})}, {noStorage:true}]) {
    const h = templatePage(options);
    await h.page.onGenerate();
    assert.deepEqual(h.requests,[]);
    assert.equal(h.page.data.generating,false);
  }
});

test('模板出图在途换号保留原账号凭据，其他账号不复用该意图', async () => {
  const a = templatePage({draw:(r,s)=> {
    s.token='new-session'; s.userInfo={id:9};
    r.success({statusCode:200,data:{code:0,data:{task_no:'task-a'}}});
  }});
  await a.page.onGenerate();
  const b=templatePage({storage:a.storage});
  await b.page.onGenerate();
  assert.notEqual(b.requests[0].idempotency_key,a.requests[0].idempotency_key);
  const again=templatePage({storage:{...a.storage,token:'back',userInfo:{id:7}}});
  await again.page.onGenerate();
  assert.equal(again.requests[0].idempotency_key,a.requests[0].idempotency_key);
});

test('模板价格拒绝后重新确认仍使用原键，不能把迟到的请求变成第二笔', async () => {
  const h = templatePage({draw: r => r.success({statusCode: 409, data: {data: {reason: 'price_changed'}}})});
  h.page.loadAIPricing = async () => h.page.setData({currentCost: 50});
  await h.page.onGenerate();
  const retry = templatePage({storage: h.storage});
  retry.page.setData({currentCost: 50});
  await retry.page.onGenerate();
  assert.equal(retry.requests[0].idempotency_key, h.requests[0].idempotency_key);
  assert.equal(retry.requests[0].expected_price, 50);
  assert.equal(retry.requests[0].replay_only, undefined);
});

test('旧价请求结果不明且价格已变，先查原单，查无结果也不换键自动购买', async () => {
  const h = templatePage({draw: r => r.fail({errMsg: 'timeout'})});
  await h.page.onGenerate();
  const retry = templatePage({storage: h.storage, draw: r => r.success({statusCode: 409, data: {data: {reason: 'receipt_not_found'}}})});
  retry.page.setData({currentCost: 50});
  await retry.page.onGenerate();
  assert.deepEqual(retry.requests, [{...h.requests[0], replay_only: true}]);
  await retry.page.onGenerate();
  assert.deepEqual(retry.requests[1], {...h.requests[0], expected_price: 50});
});

test('模板异步查单返回后本机存储写满，仍结束等待并保留原单', async () => {
  const h = templatePage({draw: r => r.fail({errMsg: 'timeout'})});
  await h.page.onGenerate();
  let callback;
  const retry = templatePage({storage: h.storage, noStorage: true, draw: r => { callback = r.success; }});
  retry.page.setData({currentCost: 50});
  const done = retry.page.onGenerate();
  await new Promise(resolve => setImmediate(resolve));
  assert.doesNotThrow(() => callback({statusCode: 409, data: {data: {reason: 'receipt_not_found'}}}));
  await done;
  assert.equal(retry.page.data.generating, false);
  assert.deepEqual(retry.storage, h.storage);
});

test('明确零价的模板出图可以在零余额发起，丢回执后用原键核对', async () => {
  const prices = { ai_draw_single: 0, ai_draw_multi: 30 };
  const first = templatePage({ prices, balance: 0, draw: r => r.fail({ errMsg: 'timeout' }) });
  await first.page.loadAIPricing();
  assert.equal(first.page.data.currentCost, 0);
  await first.page.onGenerate();
  assert.equal(first.requests.length, 1);
  assert.equal(first.requests[0].expected_price, 0);
  assert.ok(first.requests[0].idempotency_key.length >= 24);
  const retry = templatePage({ prices, balance: 0, storage: first.storage });
  await retry.page.loadAIPricing();
  await retry.page.onGenerate();
  assert.deepEqual(retry.requests, first.requests);
});

test('多图零价不拦截单图正常付费，缺失和无效报价一律禁止提交', async () => {
  const paid = templatePage({ prices: { ai_draw_single: 12, ai_draw_multi: 0 } });
  await paid.page.loadAIPricing();
  await paid.page.onGenerate();
  assert.equal(paid.requests.length, 1);
  assert.equal(paid.requests[0].expected_price, 24);
  for (const price of [undefined, null, false, '', ' ', -1, 0.5, Number.MAX_SAFE_INTEGER + 1]) {
    const h = templatePage({ prices: { ai_draw_single: price, ai_draw_multi: 30 } });
    await h.page.loadAIPricing();
    await h.page.onGenerate();
    assert.equal(h.page.data.pricingLoaded, false);
    assert.deepEqual(h.requests, []);
  }
});
