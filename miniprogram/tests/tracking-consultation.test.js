'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');
const unifiedPath = '/api/v1/miniprogram/customer-service/requests';

function loadHeaders({ consent = true, enabled = true, context = { entry_token: 'opaque' }, broken = false } = {}) {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/tracking/consultation.js'), 'utf8'), {
    module, exports: module.exports,
    require() {
      if (broken) throw Error('analytics');
      return { consented: () => consent, getSDK: () => ({ diagnostics: () => ({ enabled }), context: () => context, validReaderConsultationToken: token => !!token && token === context?.entry_token }) };
    },
  });
  return module.exports;
}

function callbackChoice() {
  const china = new Date(Date.now() + 8 * 60 * 60 * 1000 + 24 * 60 * 60 * 1000);
  const pad = value => String(value).padStart(2, '0');
  return {
    date: `${china.getUTCFullYear()}-${pad(china.getUTCMonth() + 1)}-${pad(china.getUTCDate())}`,
    time: `${pad(china.getUTCHours())}:${pad(china.getUTCMinutes())}`,
  };
}

function pageHarness(options = {}) {
  let definition;
  const requests = [], toasts = [], modals = [], navigations = [], redirects = [];
  const helper = loadHeaders();
  const storage = options.storage || new Map();
  const dependencies = {
    '../../utils/buildingEstimate': { estimateTotalCost: () => ({}), formatYuan: value => String(value) },
    '../../utils/templateBudget': {
      TemplateConsultation: {}, isTemplateBudgetContext: () => false, receiveTemplateConsultation() {}, referenceInput: () => ({}),
    },
    '../../utils/asset': { resolveAssetPath: value => value },
    '../../utils/parameter': { generateRequestParams: () => ({ sign: 'ok' }), paramsToHeaders: value => value },
    '../../utils/deviceFingerprint': { getCachedDeviceFingerprint: () => '' },
    '../../utils/promptReview': { blockUnsafeText: () => false },
    '../../utils/ai-stream': { startAIStream: () => ({ abort() {} }) },
    '../../utils/crypto-js/src/sha256.js': require('../miniprogram/utils/crypto-js/src/sha256.js'),
    '../../utils/customer-service-requests': { BASE: unifiedPath,
      consultationKey: options.consultationKey || (prefix => prefix + '_idempotency_key') },
    '../../utils/tracking/consultation': helper,
  };
  const wx = {
    getStorageSync(key) {
      if (storage.has(key)) return storage.get(key);
      return key === 'token' ? 'signed-account' : {};
    },
    setStorageSync(key, value) { storage.set(key, value); },
    removeStorageSync(key) { storage.delete(key); },
    request(options) {
      requests.push(options);
      options.success({ statusCode: 200, data: { code: 0, data: { id: 73, consultation_no: 'CS-20261230-0073', designer_user_id: 71 } } });
    },
    showToast: options => toasts.push(options.title),
    showModal(options) { modals.push(options); options.success?.({ confirm: true, cancel: false }); },
    navigateTo(options) { navigations.push(options.url); options.success?.({ eventChannel: {} }); },
    redirectTo(options) { redirects.push(options.url); },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/customerservice/customerservice.js'), 'utf8'), {
    exports: {}, require: name => {
      if (dependencies[name]) return dependencies[name];
      throw new Error('Unexpected dependency ' + name);
    }, Page: value => { definition = value; }, wx,
    console, Date, Math, Set, Promise, setTimeout: () => 1, clearTimeout() {},
  });
  const page = {
    ...definition,
    data: { ...definition.data, demandForm: {}, consultationPlan: {} },
    buildCompleteDemandText: () => 'test',
    setData(value) { Object.assign(this.data, value); },
  };
  return { page, requests, toasts, modals, navigations, redirects, wx, storage };
}

test('咨询统计头只随明确的人工咨询单命令发送', () => {
  const helper = loadHeaders();
  const original = { Authorization: 'signed' };
  for (const url of [helper.REQUEST_PATH, helper.UNIFIED_REQUEST_PATH]) {
    const out = helper.optionalConsultationHeaders(url, original);
    assert.equal(out['X-Tracking-Token'], 'opaque');
    assert.equal(out.Authorization, 'signed');
  }
  assert.deepEqual(original, { Authorization: 'signed' });
  for (const url of ['/api/v1/miniprogram/customer-service/leads', '/api/v1/miniprogram/customer-service/events', '/api/v1/miniprogram/customer-service/events/anonymous']) {
    assert.equal(helper.optionalConsultationHeaders(url, original), original);
  }
});

test('阅读作品咨询只携带稳定版本引用，不携带分享或页面私密内容', async () => {
  let readerDefinition;
  const navigated = [];
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/contentreader/contentreader.js'), 'utf8'), {
    Page: value => { readerDefinition = value; },
    require: name => name.includes('tracking/index') ? { emit() {} } : {},
    wx: { navigateTo: options => navigated.push(options.url) },
    encodeURIComponent,
  });
  readerDefinition.openGuide.call({
    options: { content_id: 'content-0001', content_version: '7', st: 'share-secret', visitor_key: 'visitor-secret' },
    data: { contentReady: true, content: { title: 'public title', body: 'private body' } },
  });
  assert.equal(navigated[0], '/pages/customerservice/customerservice?source=content_reader&content_id=content-0001&content_version=7');
  assert.doesNotMatch(navigated[0], /share|visitor|private|title|body|st=/);

  const h = pageHarness();
  h.page.recordEvent = () => {};
  h.page.resetSilenceTimers = () => {};
  h.page.onLoad({ source: 'content_reader', content_id: 'content-0001', content_version: '7', st: 'share-secret', visitor_key: 'visitor-secret' });
  assert.deepEqual({ ...h.page.data.consultationPlan.contentRef }, { contentId: 'content-0001', version: 7 });
  await h.page.createLead('handoff_human', { silent: true, contactMethod: 'online' });
  const request = h.requests.find(item => item.url.endsWith(unifiedPath));
  assert.deepEqual(JSON.parse(JSON.stringify(request.data.context)), { content_id: 'content-0001', content_version: 7 });
  assert.equal(JSON.stringify(request.data).includes('share-secret'), false);
  assert.equal(JSON.stringify(request.data).includes('visitor-secret'), false);
});

test('需求整理和点击生成只记行为，只有人工提交创建咨询单', async () => {
  const h = pageHarness();
  await h.page.createLead('structured_requirement', { silent: true });
  await h.page.createLead('generate_click', { silent: true });
  assert.equal(h.requests.length, 0);
  await h.page.createLead('handoff_human', { silent: true, contactMethod: 'online' });
  assert.equal(h.requests.length, 1);
  assert.ok(h.requests[0].url.endsWith(unifiedPath));
  assert.equal(h.requests[0].data.source, 'home_mascot');
  assert.equal(h.requests[0].data.contact_method, 'online');
  assert.match(h.requests[0].data.idempotency_key, /^request_/);
});

test('提交失败不显示成功，取消联系方式不产生请求', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  h.wx.showActionSheet = options => options.fail({ errMsg: 'cancel' });
  await h.page.handoffHuman();
  assert.equal(h.requests.length, 0);
  assert.deepEqual(h.toasts, []);
  assert.equal(h.page.handoffPending, false);

  h.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  h.wx.request = options => {
    h.requests.push(options);
    options.success({ statusCode: 404, data: { code: 404, msg: '接口未部署' } });
  };
  await h.page.handoffHuman();
  assert.equal(h.requests.length, 1, 'second handoff should issue unified request');
  assert.match(h.modals.at(-1).title, /未提交/);
  assert.doesNotMatch(h.toasts.join(' '), /已提交|编号/);
});

test('在线咨询内容明确，失败重试复用同一幂等键，成功后新动作使用新键', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  h.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  h.wx.request = options => {
    h.requests.push(options);
    options.success({ statusCode: 503, data: { code: 503, msg: '结果待核对' } });
  };
  await h.page.handoffHuman();
  const first = h.requests.find(item => item.url.endsWith(unifiedPath));
  h.wx.request = options => {
    h.requests.push(options);
    options.success({ statusCode: 200, data: { code: 0, data: { id: 73, consultation_no: 'CS-20261230-0073' } } });
  };
  await h.page.handoffHuman();
  const retry = h.requests.filter(item => item.url.endsWith(unifiedPath))[1];
  assert.equal(retry.data.idempotency_key, first.data.idempotency_key);
  assert.equal(h.page.data.lastConsultation.consultation_no, 'CS-20261230-0073');
  assert.equal(h.modals.some(item => /咨询已提交/.test(item.title)), true);
});

test('未确认咨询跨页面按账号和内容恢复幂等键，成功后清除', async () => {
  let sequence = 0;
  const storage = new Map([['token', 'account-a']]);
  const options = { storage, consultationKey: () => `request_${++sequence}` };
  const first = pageHarness(options);
  first.page.touchFlow = first.page.recordEvent = () => {};
  first.page.setData({ inputText: '同一份未确认咨询' });
  first.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  first.wx.request = options => {
    first.requests.push(options);
    options.success({ statusCode: 503, data: { code: 503, msg: '提交后回包中断' } });
  };
  await first.page.handoffHuman();
  const originalKey = first.requests.find(item => item.url.endsWith(unifiedPath)).data.idempotency_key;
  assert.equal(originalKey, 'request_1');

  const reopened = pageHarness(options);
  reopened.page.touchFlow = reopened.page.recordEvent = () => {};
  reopened.page.onLoad({source:'my_service'});
  assert.equal(reopened.page.data.advisorWelcome,false);
  assert.equal(reopened.page.data.receiptUncertain,true);
  assert.ok(reopened.page.data.quickActions.some(a=>a.key==='human'));
  reopened.page.setData({ inputText: '同一份未确认咨询' });
  reopened.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  reopened.wx.request = options => {
    reopened.requests.push(options);
    options.success({ statusCode: 200, data: { code: 0, data: { id: 73, consultation_no: 'CS-20261230-0073' } } });
  };
  await reopened.page.handoffHuman();
  const retry = reopened.requests.find(item => item.url.endsWith(unifiedPath));
  assert.equal(retry.data.idempotency_key, originalKey);
  assert.equal(reopened.page.data.lastConsultation.id, 73);
  assert.equal(reopened.page.data.receiptUncertain,false);
  assert.equal([...storage.keys()].some(key => key.startsWith('consultationHandoff:')), false);

  reopened.wx.request = options => {
    reopened.requests.push(options);
    options.success({ statusCode: 200, data: { code: 0, data: { id: 74, consultation_no: 'CS-20261230-0074' } } });
  };
  await reopened.page.handoffHuman();
  const next = reopened.requests.filter(item => item.url.endsWith(unifiedPath))[1];
  assert.equal(next.data.idempotency_key, 'request_2');
});

test('未确认咨询不能被另一账号复用，咨询内容变化也生成新键', async () => {
  let sequence = 0;
  const storage = new Map([['token', 'account-a']]);
  const options = { storage, consultationKey: () => `request_${++sequence}` };
  const first = pageHarness(options);
  first.page.touchFlow = first.page.recordEvent = () => {};
  first.page.setData({ inputText: '账号甲的咨询' });
  first.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  first.wx.request = options => {
    first.requests.push(options);
    options.fail({ errMsg: 'request:fail timeout' });
  };
  await first.page.handoffHuman();
  const firstKey = first.requests.find(item => item.url.endsWith(unifiedPath)).data.idempotency_key;

  storage.set('token', 'account-b');
  const other = pageHarness(options);
  other.page.touchFlow = other.page.recordEvent = () => {};
  other.page.setData({ inputText: '账号甲的咨询' });
  other.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  other.wx.request = options => {
    other.requests.push(options);
    options.fail({ errMsg: 'request:fail timeout' });
  };
  await other.page.handoffHuman();
  const otherKey = other.requests.find(item => item.url.endsWith(unifiedPath)).data.idempotency_key;
  assert.notEqual(otherKey, firstKey);

  storage.set('token', 'account-a');
  const changed = pageHarness(options);
  changed.page.touchFlow = changed.page.recordEvent = () => {};
  changed.page.buildCompleteDemandText = () => '账号甲修改后的另一份咨询';
  changed.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  changed.wx.request = options => {
    changed.requests.push(options);
    options.fail({ errMsg: 'request:fail timeout' });
  };
  await changed.page.handoffHuman();
  const changedKey = changed.requests.find(item => item.url.endsWith(unifiedPath)).data.idempotency_key;
  assert.notEqual(changed.requests.find(item => item.url.endsWith(unifiedPath)).data.question,
    first.requests.find(item => item.url.endsWith(unifiedPath)).data.question);
  assert.equal(sequence, 3);
  assert.notEqual(changedKey, firstKey);
});

test('账号手机号每次申请都重新确认，并必须选择回电时间', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  h.page.data.contactPhoneConsent = true;
  h.wx.showActionSheet = options => options.success({ tapIndex: 1 });
  const pending = h.page.handoffHuman();
  await new Promise(resolve => setImmediate(resolve));
  assert.match(h.modals[0].title, /确认本次使用账号手机号/);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.callbackEditorVisible, true);
  const choice = callbackChoice();
  h.page.setData({ callbackDate: choice.date, callbackTime: choice.time });
  h.page.confirmCallbackTime();
  await pending;
  const request = h.requests.find(item => item.url.endsWith(unifiedPath));
  assert.equal(request.data.contact_method, 'account_phone');
  assert.equal(request.data.phone, undefined);
  assert.equal(request.data.contact_consent, true);
  assert.match(request.data.callback_due_at, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:00\+08:00$/);
});

test('本次回电号码不会混入账号电话，取消回电时间不提交', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  h.wx.showActionSheet = options => options.success({ tapIndex: 2 });
  h.wx.showModal = options => {
    h.modals.push(options);
    options.success({ confirm: true, content: '13800138000' });
  };
  const pending = h.page.handoffHuman();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.callbackEditorVisible, true);
  h.page.cancelCallbackTime();
  await pending;
  assert.equal(h.requests.length, 0);
});

test('切换账号后不提交旧咨询，返回页面时清理旧草稿', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  let token = 'first-account';
  h.wx.getStorageSync = key => key === 'token' ? token : {};
  h.wx.showActionSheet = options => { token = 'second-account'; options.success({ tapIndex: 0 }); };
  await h.page.handoffHuman();
  assert.equal(h.requests.length, 0);

  const changed = pageHarness();
  changed.page.recordEvent = changed.page.resetSilenceTimers = () => {};
  let currentToken = 'account-a';
  changed.wx.getStorageSync = key => key === 'token' ? currentToken : {};
  changed.page.onLoad({ source: 'content_reader', content_id: 'content-0001', content_version: '7' });
  changed.page.setData({ inputText: 'private draft', contactPhoneConsent: true });
  changed.page.onHide();
  changed.page.onShow();
  assert.equal(changed.page.data.inputText, 'private draft');
  currentToken = 'account-b';
  changed.page.onShow();
  assert.deepEqual(changed.redirects, ['/pages/customerservice/customerservice']);
  assert.equal(changed.page.data.inputText, '');
});

test('阅读作品证明只接受本页传来的当前版本入口', async () => {
  for (const [version, token, expected] of [[7, 'opaque', 'opaque'], [6, 'opaque', undefined], [7, 'old-entry', undefined]]) {
    const h = pageHarness();
    h.page.getOpenerEventChannel = () => ({
      on(name, receive) { assert.equal(name, 'readerConsultationEntry'); receive({ contentId: 'content-0001', version, entryToken: token }); },
    });
    h.page.recordEvent = h.page.resetSilenceTimers = () => {};
    h.page.onLoad({ source: 'content_reader', content_id: 'content-0001', content_version: '7' });
    await h.page.createLead('handoff_human', { silent: true, contactMethod: 'online' });
    assert.equal(h.requests.find(item => item.url.endsWith(unifiedPath)).header['X-Tracking-Token'], expected);
  }
});

test('提交结果不确定时引导先核对，不自动转在线咨询或企业微信', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  h.wx.showActionSheet = options => options.success({ tapIndex: 0 });
  h.wx.request = options => options.fail({ errMsg: 'request:fail timeout' });
  await h.page.handoffHuman();
  assert.match(h.modals.at(-1).title, /待核对/);
  assert.equal(h.modals.at(-1).confirmText, '核对原单');
  assert.equal(h.modals.at(-1).cancelText, '稍后核对');
  assert.deepEqual(h.navigations, ['/pages/customerservice/requests/requests']);
  assert.equal(h.page.data.receiptUncertain, true);
  assert.doesNotMatch(h.modals.at(-1).content, /企业微信|在线沟通/);
});

test('页面退出或前台换号后，旧任务与草稿不能进入新页面', () => {
  for (const action of ['onPlanCardTap', 'goGenerate']) {
    const h = pageHarness();
    let token = 'account-a';
    h.wx.getStorageSync = key => key === 'token' ? token : {};
    h.page.recordEvent = h.page.resetSilenceTimers = () => {};
    h.page.onLoad({ task_no: 'previous-private-task', prompt: 'previous-private-draft' });
    token = 'account-b';
    h.page[action]();
    assert.deepEqual(h.redirects, ['/pages/customerservice/customerservice']);
  }
});

test('作品阅读监听在页面退出后关闭，迟到证明不再生效', async () => {
  const h = pageHarness();
  const emitted = [];
  let listener;
  h.page.getOpenerEventChannel = () => ({
    on: (name, handler) => { listener = handler; },
    off: (name, handler) => assert.equal(handler, listener),
    emit: name => emitted.push(name),
  });
  h.page.recordEvent = h.page.resetSilenceTimers = () => {};
  h.page.onLoad({ source: 'content_reader', content_id: 'content-0001', content_version: '7' });
  listener({ contentId: 'content-0001', version: 7, entryToken: 'opaque' });
  assert.equal(h.page.readerEntryToken, 'opaque');
  h.page.onUnload();
  listener({ contentId: 'content-0001', version: 7, entryToken: 'another' });
  assert.equal(h.page.readerEntryToken, '');
  assert.deepEqual(emitted, ['readerConsultationClosed']);
});

test('V082 明确拒绝的首次提交不遗留待核对卡，同键重放被拒也不能清掉之前的未知结果', async () => {
  for(const previousFailure of [false,true]){
    const storage=new Map([['token','account-a']]);
    const {page,wx}=pageHarness({storage});
    page.touchFlow=page.recordEvent=()=>{};
    page.onLoad({source:'home_mascot'});
    page.setData({inputText:'仅本页暂存的输入'});
    wx.showActionSheet=options=>options.success({tapIndex:0});
    const reject=statusCode=>opts=>opts.success({statusCode,data:{code:statusCode}});
    if(previousFailure){
      wx.request=reject(503);
      await page.handoffHuman();
    }
    wx.request=reject(403);
    await page.handoffHuman();
    assert.equal(page.data.inputText,'仅本页暂存的输入');
    const next=pageHarness({storage}).page;
    next.recordEvent=()=>{};
    next.onLoad({source:'my_service'});
    assert.equal(next.data.receiptUncertain,previousFailure);
    assert.equal(next.data.advisorWelcome,!previousFailure);
  }
});

test('GV001 账号回电取消选时不写本单或长期授权', async () => {
  const h = pageHarness();
  h.page.touchFlow = h.page.recordEvent = () => {};
  h.wx.showActionSheet = options => options.success({ tapIndex: 1 });
  const pending = h.page.handoffHuman();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.callbackEditorVisible, true);
  h.page.cancelCallbackTime();
  await pending;
  assert.equal(h.requests.length, 0);
  assert.equal(h.page.data.contactPhoneConsent, false);
});

test('GV002 账号回电在长期授权开关两种状态均需重确认，响应丢失同号重放', async () => {
  for (const accepted of [true,false]) {
    const h = pageHarness();
    h.page.touchFlow = h.page.recordEvent = () => {};
    h.page.data.contactPhoneConsent = accepted;
    h.wx.showActionSheet = options => options.success({ tapIndex: 1 });
    const orig = h.wx.request;
    h.wx.request = opts => { if (h.requests.length) return orig(opts); h.requests.push(opts); opts.fail({errMsg:'request:fail timeout'}); };
    const choice = callbackChoice();
    for (let i = 0; i < 2; i++) {
      const pending = h.page.handoffHuman();
      await new Promise(resolve => setImmediate(resolve));
      h.page.setData({ callbackDate: choice.date, callbackTime: choice.time });
      h.page.confirmCallbackTime();
      await pending;
      assert.equal(h.page.data.contactPhoneConsent, accepted);
    }
    assert.equal(h.modals.filter(x=>x.title.includes('确认本次使用')).length,2);
    assert.equal(h.requests.filter(x=>x.url.endsWith('/contact-consent')).length,0);
    const writes = h.requests.filter(x=>x.url.endsWith(unifiedPath));
    assert.equal(writes.length,2);
    assert.equal(writes[0].data.idempotency_key, writes[1].data.idempotency_key);
  }
});
