const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const { test } = require('node:test');

const root = path.resolve(__dirname, '..');

function loadCustomerServicePage(timers = {}) {
  let definition;
  let chunkReceived;
  let streamOptions;
  const modals = [];
  const dependencies = {
    '../../utils/templateBudget': require('../miniprogram/utils/templateBudget'),
    '../../utils/buildingEstimate': require('../miniprogram/utils/buildingEstimate'),
    '../../utils/asset': { resolveAssetPath: value => value },
    '../../utils/parameter': {
      generateRequestParams: () => ({}),
      paramsToHeaders: () => ({}),
    },
    '../../utils/deviceFingerprint': { getCachedDeviceFingerprint: () => '' },
    '../../utils/promptReview': { blockUnsafeText: () => false },
    '../../utils/enterpriseWechat': {
      DEFAULT_CUSTOMER_SERVICE_CORP_ID: '',
      DEFAULT_CUSTOMER_SERVICE_URL: '',
      openEnterpriseCustomerServiceChat: async () => ({ opened: false }),
    },
    '../../utils/tracking/consultation': { optionalConsultationHeaders: (_path, headers) => headers },
    '../../utils/ai-stream': { startAIStream(options) { streamOptions = options; return { abort() {} }; } },
    '../../utils/crypto-js/src/sha256.js': require('../miniprogram/utils/crypto-js/src/sha256.js'),
    '../../utils/customer-service-requests': { BASE: '/api/v1/miniprogram/customer-service/requests', consultationKey: prefix => prefix + '_test' },
  };
  const wx = {
    getStorageSync(key) {
      return key === 'token' ? 'test-token' : '';
    },
    showModal(options) { modals.push(options); },
  };

  vm.runInNewContext(
    fs.readFileSync(path.join(root, 'miniprogram/pages/customerservice/customerservice.js'), 'utf8'),
    {
      exports: {},
      require(request) {
        const dependency = dependencies[request];
        if (!dependency) throw new Error(`Unexpected dependency: ${request}`);
        return dependency;
      },
      Page(value) {
        definition = value;
      },
      wx,
      console: { log() {}, warn() {}, error() {} },
      Promise,
      Date,
      Math,
      Uint8Array,
      setTimeout,
      clearTimeout,
      ...timers,
    },
  );

  return {
    definition, wx,
    modals,
    getStreamOptions: () => streamOptions,
  };
}

function createPage(definition) {
  const collectorSteps = [];
  const recordedEvents = [];
  const page = {
    ...definition,
    data: JSON.parse(JSON.stringify(definition.data)),
    setData(values) {
      Object.assign(this.data, values);
    },
    scrollToBottom() {},
    recordEvent(name, payload) {
      recordedEvents.push({ name, payload });
    },
    showDemandCollector(step) {
      collectorSteps.push(step);
    },
  };
  return { page, collectorSteps, recordedEvents };
}

test('小程序消费线上知识库 SSE 回复并执行引导动作', async () => {
  const harness = loadCustomerServicePage();
  const { page, collectorSteps, recordedEvents } = createPage(harness.definition);

  page.data.sessionNo = 'cs_test_session';
  await page.sendIntentStream('几个房间');

  const stream = harness.getStreamOptions();
  assert.equal(stream.path, '/api/v1/miniprogram/ai/intent/stream');
  assert.equal(stream.requestBody.text, '几个房间');
  assert.equal(stream.requestBody.session_no, 'cs_test_session');

  stream.onEvent({ type: 'intent', intent_type: 'knowledge_hit', intent_level: 'medium', guide_action: 'collect' });
  stream.onEvent({ type: 'content', content: '一般三层可以规划 5-8 个房间。' });
  stream.onDone();

  assert.equal(page.data.messages.at(-1).content, '一般三层可以规划 5-8 个房间。');
  assert.equal(page.data.aiStreaming, false);
  assert.equal(page.data.waitingFirstChunk, false);
  assert.deepEqual(collectorSteps, [1]);
  assert.equal(recordedEvents.length, 1);
  assert.equal(recordedEvents[0].name, 'intent_classified');
  assert.equal(recordedEvents[0].payload.intent_type, 'knowledge_hit');
  assert.equal(recordedEvents[0].payload.guide_action, 'collect');
});


test('客服 AI 使用免费专用接口并携带会话，人工接手后停止自动回答', async () => {
  const harness = loadCustomerServicePage();
  const { page } = createPage(harness.definition);
  page.data.sessionNo = 'cs_active_handoff';
  await page.sendAIChatMessage('还想继续了解施工做法');
  const stream = harness.getStreamOptions();
  assert.equal(stream.path, '/api/v1/miniprogram/ai/customer-service/chat/stream');
  assert.equal(stream.sessionNo, 'cs_active_handoff');
  const stop = stream.onEvent({ type: 'handoff_active', consultation_id: 42, content: '请前往我的咨询查看回复。' });
  assert.equal(stop, false);
  assert.equal(page.data.aiStreaming, false);
  assert.match(page.data.messages.at(-1).content, /我的咨询/);
  assert.equal(harness.modals.length, 1);
  assert.match(harness.modals[0].content, /自动回答已停止/);
});

function advisor(options = {}) {
  const timers = new Map(), paths = [];
  const h = loadCustomerServicePage({
    setTimeout(fn, delay) { timers.set(delay, fn); return delay; },
    clearTimeout(id) { timers.delete(id); },
  });
  h.wx.switchTab = h.wx.navigateTo = ({url}) => paths.push(url);
  const p = createPage(h.definition);
  p.page.onLoad(options);
  return {...h,...p,paths,timers};
}

test('V078/V079 仅普通首屏显示 A01，三项按原意图顺序，触发静默不改入口', () => {
  for (const source of [undefined,'home','home_mascot','my_service']) {
    const {page,timers,recordedEvents} = advisor({source});
    assert.equal(page.data.advisorWelcome,true);
    assert.deepEqual(Array.from(page.data.quickActions, a=>a.key), ['build','browse','fuzzy']);
    assert.equal(page.data.messages.length,0);
    const delayed = timers.get(60000);
    timers.get(30000)(); delayed();
    assert.equal(page.data.messages.length,0);
    assert.equal(page.data.advisorWelcome,true);
    assert.deepEqual(recordedEvents.map(x=>x.name),['welcome_shown','silence_remind_30','silence_remind_60']);
    page.onHide();
    assert.equal(timers.size,0);
    page.resetSilenceTimers();
    assert.equal(timers.size,0,'已提醒过的会话不重复提醒');
  }
});

test('V080 三入口单次执行，迟到的点击和静默回调不能覆盖聊天态', () => {
  for (const key of ['build','browse','fuzzy']) {
    const {page,timers,paths,collectorSteps,recordedEvents} = advisor();
    const delayed = timers.get(60000);
    const event = {currentTarget:{dataset:{key, welcome:true}}};
    page.onQuickAction(event);
    page.onQuickAction(event);
    delayed();
    assert.equal(page.data.advisorWelcome,false);
    assert.equal(page.data.messages.filter(m=>m.role==='user').length,1);
    assert.deepEqual(Array.from(page.data.quickActions,a=>a.key),['cost','human']);
    assert.deepEqual(paths,key==='browse'?['/pages/template/template']:[]);
    assert.deepEqual(collectorSteps,key==='build'?[1]:[]);
    assert.deepEqual(recordedEvents.slice(1).map(x=>x.payload.intent_type),[key]);
    if(key==='fuzzy')assert.match(page.data.messages.at(-1).content,/几口人|几个人/);
  }
});

test('V081 各类来源、方案与售后均保留当前操作，不启动通用静默引导', () => {
  for(const opts of [{kind:'support',source:'home_contact'},{source:'generated_details',task_no:'job01'},
    {source:'aicost'},{source:'renovation_budget'},{source:'content_reader',content_id:'content123',content_version:'3'},
    {source:'designer_home',designer_user_id:'81'},{prompt:'方案一'},{source:'my_service',report_id:'rep-9'},
    {action:'consult'},{source:'home_mascot',image_url:'abc'},{designer_user_id:'15'}]) {
    const {page,timers} = advisor(opts);
    assert.equal(page.data.advisorWelcome,false,JSON.stringify(opts));
    assert.equal(timers.size,0);
    assert.equal(page.data.messages.length,1);
    if(opts.kind==='support'){
      page.onInput({detail:{value:'账号问题'}});
      page.onSend();
      assert.deepEqual(Array.from(page.data.quickActions,a=>a.key),['human','consultations']);
    }
  }
});

test('V082/V083 流式回复期间离开 A01，换号中止请求并清空旧状态，迟到回复不回显', () => {
  const {page,wx,getStreamOptions,timers}=advisor();
  const delayed=timers.get(60000);
  page.onInput({detail:{value:'要几间卧室'}});
  page.onSend();
  assert.equal(page.data.advisorWelcome,false);
  assert.equal(page.data.aiStreaming,true);
  const stream=getStreamOptions();
  let aborted=0;
  page._aiRequestTask={abort(){aborted++;}};
  page.setData({handoffBusy:true,handoffSubmitting:true,attachmentBusy:true,keyboardHeight:250});
  wx.getStorageSync=k=>k==='token'?'second':'';
  wx.redirectTo=()=>{};
  page.onShow();
  delayed();
  stream.onEvent({type:'content',content:'旧账号'});
  stream.onDone();
  assert.equal(aborted,1);
  for(const key of ['aiStreaming','waitingFirstChunk','handoffBusy','handoffSubmitting','attachmentBusy','advisorWelcome']) {
    assert.equal(page.data[key],false,key);
  }
  assert.equal(page.data.messages.length,0);
  assert.equal(page.data.keyboardHeight,0);
  assert.equal(page.data.aiStreamingMessageId,'');
});

test('V083 资料门禁复用已卸载实例时只重开干净页，丢弃旧账号的来源参数', () => {
  const {page,definition,wx,paths}=advisor({source:'designer_home',designer_user_id:'81'});
  page.onUnload();
  page.data=JSON.parse(JSON.stringify(definition.data));
  wx.getStorageSync=k=>k==='token'?'second':'';
  wx.redirectTo=({url})=>paths.push(url);
  page.onLoad({source:'designer_home',designer_user_id:'81'});
  page.onShow();
  assert.equal(page.ownsConsultation(),false);
  assert.equal(page.data.consultationAccountChanged,true);
  assert.equal(page.data.designerUserID,0);
  assert.deepEqual(paths,['/pages/customerservice/customerservice']);
});

test('V081 售后不显示建房提示，意图流不能把售后带去案例或建房采集', () => {
  for (const intent_type of ['guide_generate','guide_template','knowledge_hit','handoff_human']) {
    const {page,getStreamOptions,collectorSteps,paths}=advisor({source:'home_contact',kind:'support'});
    const handoffs=[];
    page.handoffHuman=()=>handoffs.push(page.data.consultationKind);
    page.onInput({detail:{value:'帮我看看'}});
    assert.equal(page.data.liveIntentHint,'');
    page.onSend();
    const stream=getStreamOptions();
    stream.onEvent({type:'intent',intent_type,guide_action:'collect'});
    stream.onDone();
    assert.deepEqual(collectorSteps,[]);
    assert.deepEqual(paths,[]);
    assert.deepEqual(handoffs,intent_type==='handoff_human'?['support']:[]);
    assert.doesNotMatch(page.data.messages.at(-1).content,/设计老师|模板广场/);
    assert.deepEqual(Array.from(page.data.quickActions,a=>a.key),['human','consultations']);
  }
});

test('V081 仅普通入口遵循服务端售后判定，不更改方案和意向设计师来源', () => {
  for (const opts of [{source:'home_mascot'},{source:'my_service'},{source:'designer_home',designer_user_id:'81'},{source:'home_mascot',task_no:'local-plan'}]) {
    const {page,getStreamOptions}=advisor(opts);
    const kind=page.data.advisorWelcome?'support':'design_consultation';
    const handoffs=[];
    page.handoffHuman=()=>handoffs.push(page.data.consultationKind);
    page.onInput({detail:{value:'充值没到账'}});
    page.onSend();
    getStreamOptions().onEvent({type:'intent',intent_type:'handoff_human',service_kind:'support'});
    assert.deepEqual(handoffs,[kind]);
    assert.equal(page.data.source,opts.source);
    if(kind==='support')assert.deepEqual(Array.from(page.data.quickActions,a=>a.key),['human','consultations']);
  }
});

test('V082 点击回执卡片传入的事件不能覆盖原单号', () => {
  const {page,paths}=advisor();
  page.setData({lastConsultation:{id:42,consultation_no:'CS42'}});
  page.openConsultation({type:'tap',currentTarget:{dataset:{}}});
  page.openConsultation(45);
  assert.deepEqual(paths,['/pages/customerservice/requests/requests?id=42','/pages/customerservice/requests/requests?id=45']);
});
