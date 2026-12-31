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
  const requests = [], redirects = [];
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
    uploadFile: request => options.upload ? options.upload(request) : request.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: mainURL } }) }),
    navigateTo() {},
    redirectTo({url}) { redirects.push(url); },
    showLoading() {},
    hideLoading() {},
    showModal(o) { if(options.modal) options.modal(o); },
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
      if (name === '../../utils/consultation-navigation') {
        const exports = {};
        vm.runInNewContext(fs.readFileSync(path.resolve(path.dirname(pagePath),name+'.js'),'utf8'),
          { wx, exports, setTimeout, clearTimeout });
        return exports;
      }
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
  page.getOpenerEventChannel = () => ({on() {}});
  return { page, requests, imageReads, toasts, storage, signed, redirects };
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

function consultationPage(options={}) {
  const modals=[];
  const h=harness({...options, modal(o){modals.push(o.title);o.success?.({confirm:!options.cancel});}});
  h.page.consultationAccount={current:()=>true};
  h.page.setData({promptText:'隔离咨询原图',selectedGenerateCount:2,currentCost:40});
  return {...h,modals};
}

test('A01 · 超时后重开先按同号只查账，低余额也能恢复，不发第二笔',async()=>{
  const first=consultationPage({draw:r=>r.fail({errMsg:'timeout'})});
  await first.page.onGenerate();
  const body=first.requests[0];
  assert.equal(body.consultation_draw,true);
  assert.equal(body.expected_price,40);
  assert.ok(body.idempotency_key?.length>=24);
  assert.deepEqual(first.signed[0],body);
  assert.doesNotMatch(JSON.stringify(Object.entries(first.storage).filter(([k])=>k.includes('draw_intent'))),/隔离咨询原图|session/);
  for (const balance of [0,500]) {
    const retry=consultationPage({storage:first.storage,balance});
    await retry.page.onGenerate();
    assert.deepEqual(retry.modals,['核对上次生成']);
    assert.deepEqual(retry.requests,[{...body,replay_only:true}]);
    assert.deepEqual(retry.signed,retry.requests);
    assert.equal(Object.keys(retry.storage).filter(k=>k.includes('draw_intent')).length,0);
  }
  const other=consultationPage({storage:{...first.storage,userInfo:{id:77}}});
  await other.page.onGenerate();
  assert.notEqual(other.requests[0].idempotency_key,body.idempotency_key);
});
test('A01 · 无回执必须再次确认，同号重试，取消不产生意图，存储失败不发单',async()=>{
  for (const options of [{cancel:true},{noStorage:true}]) {
    const h=consultationPage(options); await h.page.onGenerate();
    assert.equal(h.requests.length,0);
    assert.equal(Object.keys(h.storage).filter(k=>k.includes('draw_intent')).length,0);
    assert.equal(h.page.data.generating,false);
  }
  const h=consultationPage({draw:r=>r.fail({errMsg:'timeout'})});
  await h.page.onGenerate();
  const lookup=consultationPage({storage:h.storage,draw:r=>r.success({statusCode:409,data:{data:{reason:'receipt_not_found'}}})});
  await lookup.page.onGenerate();
  assert.deepEqual(lookup.requests,[{...h.requests[0],replay_only:true}]);
  const again=consultationPage({storage:lookup.storage});
  await again.page.onGenerate();
  assert.deepEqual(again.modals,['确认生成']);assert.deepEqual(again.requests,h.requests);
});
test('A01 · 服务端价格变化须重读和确认新价，不自动重试',async()=>{
  const h=consultationPage({prices:{ai_draw_single:25,ai_draw_multi:30},draw:r=>r.success({statusCode:409,data:{data:{reason:'price_changed'}}})});
  await h.page.onGenerate();await new Promise(r=>setImmediate(r));
  assert.equal(h.requests.length,1);assert.equal(h.page.data.currentCost,50);
  assert.ok(h.toasts.some(t=>t.includes('价格已更新')));
  await h.page.onGenerate();
  assert.deepEqual(h.modals,['确认生成','确认生成']);
  assert.equal(h.requests[1].expected_price,50);
  assert.equal(h.requests[1].idempotency_key,h.requests[0].idempotency_key);
});

const customerSource='customer_style_reference';
const customerDraft='jdlg_ai_generate_local_draft_v1:7';
const advisorStorage={token:'session',userInfo:{id:7,token:'session'}};
async function loadAdvisor(route,options={}){
  const modals=[];
  const h=harness({prices:{ai_draw_single:20,ai_draw_multi:30},...options,
    storage:{...advisorStorage,...options.storage},
    modal(o){modals.push(o.title);o.success?.({confirm:!options.cancel});}});
  if(route.from_consultation){
    let receive;
    h.page.getOpenerEventChannel=()=>({
      once(name,callback){assert.equal(name,'prefillGenerateData');receive=callback;},
      emit(name){assert.equal(name,'requestConsultationPrefill');receive(options.prefill||{prompt:'原始需求'});},
    });
  }
  await h.page.onLoad(route);
  h.page.onShow();
  await new Promise(resolve=>setImmediate(resolve));
  return {...h,modals};
}

for(const kind of ['文字','首尾空格','风格图及原图']){
  test('A01 · 生成记录实际恢复草稿后只能同键查原单 · '+kind,async()=>{
    const withImages=kind==='风格图及原图';
    const first=await loadAdvisor({source:customerSource,from_consultation:'1',showSceneTabs:'1'},{
      prefill:{prompt:'庭院',...(withImages?{reference_image_url:styleURL,style_reference_mode:true}:{})},
      draw:r=>r.fail({errMsg:'timeout'}),
    });
    first.page.onPromptInput({detail:{value:kind==='首尾空格'?'  私有庭院  ':'私有庭院'}});
    first.page.onSelectGenerateCount({currentTarget:{dataset:{count:2}}});
    if(withImages){
      first.page.onUploadImage();
      await new Promise(resolve=>setImmediate(resolve));
    }
    await first.page.onGenerate();
    const body=first.requests[0];
    assert.equal(body.consultation_draw,true);
    assert.ok(body.idempotency_key);
    assert.equal(body.expected_price,withImages?60:40);
    if(withImages)assert.deepEqual(body.payload.images,[mainURL,styleURL]);
    assert.equal(first.storage[customerDraft].source,customerSource);
    first.page.onUnload();
    for(const balance of [500,0]){
      const retry=await loadAdvisor({draft:'1'},{storage:{...first.storage,token:'renewed',userInfo:{id:7,token:'renewed'}},balance});
      assert.equal(retry.page.data.promptText,'私有庭院');
      assert.deepEqual(retry.requests,[]);
      await retry.page.onGenerate();
      assert.deepEqual(retry.modals,['核对上次生成']);
      assert.deepEqual(retry.requests,[{...body,replay_only:true}]);
      assert.deepEqual(retry.signed,retry.requests);
    }
  });
}

test('A01 · 草稿按账号隔离，切号后页面清空，迟到的上传结果不再写回',async()=>{
  const sample={source:customerSource,promptText:'私有庭院',referenceImages:[styleURL],uploadedImages:[styleURL]};
  const other=await loadAdvisor({draft:'1'},{storage:{[customerDraft]:sample,token:'other',userInfo:{id:8,token:'other'}}});
  assert.equal(other.page.data.promptText,'');
  assert.equal(other.page.data.uploadedImages.length,0);
  let upload;
  const restored=await loadAdvisor({draft:'1'},{storage:{[customerDraft]:sample},upload:r=>{upload=r;}});
  assert.equal(restored.page.data.promptText,'私有庭院');
  restored.page.onUploadImage();
  assert.ok(upload);
  restored.storage.token='other';
  restored.storage.userInfo={id:8,token:'other'};
  restored.page.onShow();
  upload.success({statusCode:200,data:JSON.stringify({code:0,data:{url:mainURL}})});
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(restored.page.data.promptText,'');
  assert.equal(restored.page.data.uploadedImages.length,0);
  assert.equal(restored.storage['jdlg_ai_generate_local_draft_v1:8'],undefined);
  assert.deepEqual(restored.redirects,['/pages/customerservice/customerservice']);
  await restored.page.onGenerate();
  assert.deepEqual(restored.requests,[]);
});

test('A01 · 生成详情带原顾问来源返回时仍须确认，取消后不发单',async()=>{
  const h=await loadAdvisor({source:customerSource,prompt:'庭院',reference_image_url:styleURL},{cancel:true});
  await h.page.onGenerate();
  assert.deepEqual(h.modals,['确认生成']);
  assert.deepEqual(h.requests,[]);
  assert.equal(h.page.data.generating,false);
});

test('A01 · 资料没有令牌时也不得把旧草稿写入另一用户',async()=>{
  const h=await loadAdvisor({draft:'1'},{storage:{userInfo:{id:7},[customerDraft]:{source:customerSource,promptText:'上次需求'}}});
  h.storage.userInfo={id:8};
  h.page.onShow();
  h.page.onPromptInput({detail:{value:'过期输入'}});
  await h.page.onGenerate();
  assert.deepEqual(h.redirects,['/pages/customerservice/customerservice']);
  assert.equal(h.storage['jdlg_ai_generate_local_draft_v1:8'],undefined);
  assert.deepEqual(h.requests,[]);
});

test('A01 · 草稿异常混入模板号时禁止绕过顾问确认发单',async()=>{
  const h=await loadAdvisor({draft:'1'},{storage:{[customerDraft]:{source:customerSource,promptText:'上次需求',templateId:7}}});
  await h.page.onGenerate();
  assert.deepEqual(h.requests,[]);
  assert.equal(h.page.data.generating,false);
});

test('A01 · 六张参考图按序完整提交，草稿恢复后查同一原单',async()=>{
  const images=Array.from({length:6},(_,i)=>'https://example.com/reference-'+i+'.png');
  const h=await loadAdvisor({source:customerSource,from_consultation:'1'},{
    prefill:{prompt:'六图',reference_image_urls:images},draw:r=>r.fail({errMsg:'timeout'}),
  });
  assert.deepEqual([...h.page.data.uploadedImages],images);
  await h.page.onGenerate();
  assert.deepEqual(h.requests[0].payload.ordered_image_urls,images);
  assert.deepEqual(h.requests[0].payload.reference_image_urls,images);
  assert.deepEqual([...h.storage[customerDraft].referenceImages],images);
  const retry=await loadAdvisor({draft:'1'},{storage:h.storage});
  await retry.page.onGenerate();
  assert.deepEqual(retry.requests,[{...h.requests[0],replay_only:true}]);
});
