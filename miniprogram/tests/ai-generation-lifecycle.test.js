'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const tick = () => new Promise(resolve => setImmediate(resolve));

function app(name='aivideo') {
  const modals = [], requests = [], timers = new Map(), paused = [], opened = [], alerts = [], patches = [], loading = [];
  const storage = { token: 'A', userInfo: { id: 1, token: 'A' } };
  let page, serial = 0;
  const wx = {
    getStorageSync: k => storage[k], setStorageSync: (k,v) => storage[k] = v,
    removeStorageSync: k => delete storage[k],
    request(o) { requests.push(o); }, navigateTo(o) { opened.push(o.url); },
    showToast(o) { alerts.push(o.title); }, showModal(o) { modals.push(o); alerts.push(o.title); },
    showLoading() { loading.push('show'); }, hideLoading() { loading.push('hide'); },
    createVideoContext(id, owner) { assert.equal(owner, page); return {pause() { paused.push(id); }}; },
  };
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/pages', name, name + '.js'), 'utf8');
  vm.runInNewContext(source, {
    exports: {}, wx, console,
    require(id) {
      if (id.endsWith('/agent-api')) return require('../miniprogram/utils/agent-api');
      if (id.endsWith('/miniprogram-sm-crypto/index.js')) return require('../miniprogram/utils/miniprogram-sm-crypto/index.js');
      if (id.endsWith('/asset')) return { resolveAssetPath: v => v };
      if (id.endsWith('/parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (id.endsWith('/deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      if (id.endsWith('/promptReview')) return { blockUnsafeText: () => false };
      if (id.endsWith('/aiError')) return { sanitizeAIGenerationErrorMessage: v => v };
      if (id.endsWith('/aiImageDimensions')) return {};
      throw new Error(id);
    },
    setTimeout(fn) { timers.set(++serial, fn); return serial; }, clearTimeout(id) { timers.delete(id); },
    Page(def) { page = { ...def, setData(patch, cb) { patches.push(patch); Object.assign(this.data, patch); cb?.call(this); } }; },
  });
  page.initNavLayout = () => {};
  page.loadVideoPricing = () => {};
  page.loadAIPricing = () => {};
  const start = (options={}) => {page.onLoad(options); page.onShow();};
  const respond = async (request, data) => { request.success({statusCode:200,data:{code:0,data}}); await tick(); };
  return { page, modals, requests, timers, paused, opened, alerts, patches, loading, storage, start, respond };
}

test('AI video direct entry queries once, resumes the same task and pauses the result on hide', async () => {
  const h=app(); h.start({taskId:'31'});
  assert.equal(h.requests.length,1);
  assert.match(h.requests[0].url,/\/query\/31$/);
  h.page.onHide(); h.page.onShow();
  assert.equal(h.requests.length,2);
  await h.respond(h.requests[0],{status:'completed',url:'old.mp4'});
  assert.equal(h.page.data.resultUrl,'');
  await h.respond(h.requests[1],{status:'completed',url:'new.mp4'});
  assert.equal(h.page.data.resultUrl,'new.mp4');
  h.page.onHide(); h.page.onShow();
  assert.deepEqual(h.paused,['aiVideoResult']);
  assert.equal(h.requests.length,2);
});

for(const action of ['hide','unload','switch','reset']) {
  test('AI video suppresses late poll after '+action, async () => {
    const h=app(); h.start();
    h.page.setData({taskId:31,generating:true}); h.page.doPoll(31);
    assert.equal(h.requests.length,1);
    if (action==='switch') h.storage.token='B';
    if (action==='hide') h.page.onHide();
    if (action==='unload') h.page.onUnload();
    if (action==='reset') h.page.onReset();
    const writes=h.patches.length;
    await h.respond(h.requests[0],{status:'processing'});
    assert.equal(h.timers.size,0);
    assert.equal(h.patches.length,writes);
    assert.deepEqual(h.alerts,[]);
  });
}

test('AI video ignores completed result when hidden between polling and the follow-up query', async () => {
  const h=app(); h.start();
  h.page.setData({taskId:31,generating:true}); h.page.doPoll(31);
  await h.respond(h.requests[0],{status:'completed'});
  assert.equal(h.requests.length,2);
  h.page.onHide();
  await h.respond(h.requests[1],{status:'completed',url:'old.mp4'});
  assert.equal(h.page.data.resultUrl,'');
  assert.equal(h.timers.size,0);
});

test('AI video retains an accepted task on return, without polling in background or creating a second task', async () => {
  const h=app(); h.start();
  h.page.setData({prompt:'描述',startFrameUrl:'first',endFrameUrl:'last'});
  const submitting=h.page.onSubmit();
  assert.equal(h.requests.length,1);
  h.page.onHide();
  const writes=h.patches.length;
  await h.respond(h.requests[0],{task_id:31}); await submitting;
  assert.equal(h.requests.length,1);
  assert.equal(h.patches.length,writes);
  h.page.onShow();
  assert.equal(h.requests.length,2);
  assert.match(h.requests[1].url,/\/(query|poll)\/31$/);
  assert.equal(h.page.data.taskId,31);
  await h.respond(h.requests[1],{status:'processing'});
  assert.ok(h.requests.length===3 || h.timers.size===1);
  assert.equal(h.requests.filter(o=>o.url.endsWith('/create')).length,1);
  assert.deepEqual(h.loading,['show','hide']);
});

test('AI video cannot persist a late creation under another account', async () => {
  const h=app(); h.start();
  h.page.setData({prompt:'描述',startFrameUrl:'first',endFrameUrl:'last'});
  const submitting=h.page.onSubmit(); h.page.onHide();
  h.storage.token='B'; h.storage.userInfo={id:2,token:'B'};
  await h.respond(h.requests[0],{task_id:31}); await submitting;
  h.page.onShow();
  assert.equal(h.storage['active_video_generation_task:2'],undefined);
  assert.equal(h.requests.length,1);
  assert.equal(h.page.data.taskId,0);
  assert.equal(h.page.data.generating,false);
});

function drawing() {
  const h=app('aigenerate');
  h.page.setData({pricingLoaded:true,drawSingleCost:20,drawMultiCost:30,currentUnitCost:20,currentCost:20});
  return h;
}

test('AI drawing does not submit a paid request if the balance check completes after leaving', async () => {
  const h=drawing(); const pending=h.page.onGenerate();
  assert.equal(h.requests.length,1); h.page.onHide?.();
  await h.respond(h.requests[0],{stones:500});
  assert.equal(h.requests.length,1);
  await pending; h.page.onShow();
  assert.equal(h.page.data.generating,false);
});

for(const exit of ['hide','unload','switch']) {
  test('AI drawing accepts a server task without a late redirect or clearing a different draft after '+exit, async () => {
    const h=drawing(); const pending=h.page.onGenerate();
    await h.respond(h.requests[0],{stones:500}); assert.equal(h.requests.length,2);
    if(exit==='unload') h.page.onUnload(); else h.page.onHide?.();
    h.storage['jdlg_ai_generate_local_draft_v1:2']={promptText:'新草稿'};
    if(exit==='switch') { h.storage.token='B'; h.storage.userInfo={id:2,token:'B'}; }
    await h.respond(h.requests[1],{task_no:'accepted'}); await pending;
    assert.deepEqual(h.opened,[]);
    assert.equal(h.storage['jdlg_ai_generate_local_draft_v1:2'].promptText,'新草稿');
    if(exit==='hide') {
      h.page.onShow(); assert.equal(h.page.data.generating,false);
      assert.equal(h.requests.length,2);
      assert.ok(h.alerts.some(s=>s.includes('生成记录')));
    }
  });
}

test('AI video drops a failed secondary query after leaving and does not retry in background', async () => {
  const h = app(); h.start(); h.page.setData({taskId:31,generating:true}); h.page.doPoll(31);
  h.requests[0].fail({errMsg:'offline'}); await tick();
  assert.equal(h.requests.length,2);
  h.page.onHide();
  h.requests[1].fail({errMsg:'offline'}); await tick();
  assert.equal(h.timers.size,0);
  assert.equal(h.requests.length,2);
  assert.deepEqual(h.alerts,[]);
});

test('AI drawing does not submit twice if the page returns while the server is creating the task', async () => {
  const h = drawing(); const pending = h.page.onGenerate();
  await h.respond(h.requests[0],{stones:500});
  h.page.onHide(); h.page.onShow();
  await h.page.onGenerate();
  assert.equal(h.requests.length,2);
  await h.respond(h.requests[1],{task_no:'accepted'}); await pending;
  assert.equal(h.page.data.generating,false);
  assert.deepEqual(h.opened,[]);
  assert.deepEqual(h.loading,['show','hide']);
  assert.ok(h.alerts.some(s=>s.includes('生成记录')));
});

for (const name of ['aigenerate','aivideo']) {
  test(name+' releases its loading indicator when the session expires while foregrounded', async () => {
    const h = name === 'aivideo' ? app() : drawing();
    let pending;
    if(name==='aivideo') {
      h.start(); h.page.setData({prompt:'描述',startFrameUrl:'first',endFrameUrl:'last'});
      pending = h.page.onSubmit();
    } else {
      pending = h.page.onGenerate(); await h.respond(h.requests[0],{stones:500});
    }
    const alertsBeforeExpiry = [...h.alerts];
    h.storage.token='';
    h.requests.at(-1).fail({sessionChanged:true});
    await pending;
    assert.deepEqual(h.loading,['show','hide']);
    assert.equal(h.page.data.generating,false);
    assert.deepEqual(h.opened,[]);
    assert.deepEqual(h.alerts,alertsBeforeExpiry);
  });
}

function advisorDraw(){
  const h = drawing();
  h.page.consultationAccount = {current: () => h.storage.userInfo.id === 1};
  h.page.setData({selectedGenerateCount:2,currentCost:40});
  return h;
}
for(const exit of ['cancel','dismiss','fail','hide','account','token','price','count','unpriced','prompt','upload','photo']) {
  test('A01 · 生成确认失效或放弃时不提交 · '+exit, async () => {
    const h=advisorDraw(), pending=h.page.onGenerate();
    await h.respond(h.requests[0],{stones:500});
    assert.equal(h.requests.length,1);
    const modal=h.modals[0];
    assert.equal(modal.title,'确认生成');
    assert.match(modal.content,/2 张.*40 灵石/);
    if(exit==='hide') {h.page.onHide();h.page.onShow();}
    if(exit==='account') h.storage.userInfo.id=2;
    if(exit==='token') h.storage.token='B';
    if(exit==='price') h.page.setData({currentCost:50});
    if(exit==='count') h.page.setData({selectedGenerateCount:3});
    if(exit==='unpriced') h.page.setData({pricingLoaded:false});
    if(exit==='prompt') h.page.setData({promptText:'改变要求'});
    if(exit==='upload') h.page.setData({uploadingRefs:true});
    if(exit==='photo') h.page.setData({uploadedImages:['https://example.com/new.jpg']});
    if(exit==='fail') modal.fail({});
    else modal.success({confirm:!['cancel','dismiss'].includes(exit),cancel:exit==='cancel'});
    await tick();
    assert.equal(h.requests.length,1);
    await pending;
    assert.equal(h.page.data.generating,false);
    assert.deepEqual(h.loading,[]);
  });
}
test('A01 · 确认前后连点只提交一次，超时引导核账且不自动重发',async()=>{
  const h=advisorDraw(),pending=h.page.onGenerate();
  await h.page.onGenerate();
  await h.respond(h.requests[0],{stones:500});
  assert.equal(h.requests.length,1);
  await h.page.onGenerate();
  h.modals[0].success({confirm:true}); h.modals[0].success({confirm:true});
  await tick(); await h.page.onGenerate();
  assert.equal(h.requests.length,2);
  assert.match(h.requests[1].url,/\/ai\/draw$/);
  assert.equal(h.requests[1].data.payload.generate_count,2);
  h.requests[1].fail({errMsg:'request:fail timeout'}); await pending;
  assert.ok(h.alerts.some(s=>s.includes('核对生成记录')));
  h.page.onHide(); h.page.onShow(); await tick();
  assert.equal(h.requests.length,2);
  assert.equal(h.opened.length,0);
});
