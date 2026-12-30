'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');

function harness(name, { confirmWriting = true } = {}) {
  let definition;
  const calls = [], listeners = {}, channel = { on(name, fn) { listeners[name] = fn; }, off() {}, emit(name, value) { calls.push({ event: name, value }); } };
  let token = 'session-one', stream, chunk;
  const apiStub = { workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }), writingPrompts: async () => { throw new Error('offline'); } };
  const aiStreamStub = { startAIStream: () => ({ abort() {} }) };
  const wx = {
    hideShareMenu() {}, getStorageSync: () => token, pageScrollTo() {}, showToast(value) { calls.push({ toast: value }); },
    showModal(value) { calls.push({ modal: value }); if (confirmWriting) value.success({ confirm: true }); },
    navigateTo(value) { calls.push({ navigate: value }); }, navigateBack(value) { calls.push({ back: value }); },
    request(options) {
      if (options.url.includes('/ai/pricing')) { calls.push({ pricing: options }); options.success({ statusCode: 200, data: { code: 0, data: { prices: { ai_chat_single: 12 } } } }); return {}; }
      if (options.url.endsWith('/workbench/writing/quote')) {
        calls.push({ quote: options });
        options.success({ statusCode: 200, data: { code: 0, data: { stones: 12, included: false } } });
        return { abort() {} };
      }
      stream = options; calls.push({ request: options });
      return { onChunkReceived(fn) { chunk = fn; }, abort() { calls.push({ aborted: true }); } };
    },
  };
  const streamDependencies = {
    './parameter': { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) },
    './deviceFingerprint': { getCachedDeviceFingerprint: () => '' },
  };
  const streamModule = { exports: {} };
  if (name === 'chat') vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/ai-stream.js'), 'utf8'), {
    module: streamModule, wx, Uint8Array, require: id => streamDependencies[id],
  });
  vm.runInNewContext(fs.readFileSync(path.join(root, `pages/${name}/${name}.js`), 'utf8'), {
    Page(value) { definition = value; }, wx, exports: {}, module: { exports: {} }, console,
    require(id) {
      if (id.endsWith('/wechat-voice')) return require(path.join(root, 'utils/wechat-voice.js'));
      if (id.endsWith('/ai-stream')) return name === 'chat' ? streamModule.exports : { startAIStream: options => aiStreamStub.startAIStream(options) };
      // 两个接口都在调用时才取桩，使用例可以随时替换；聊天页加载时就会取出授权核对函数，直接给对象会被它固定住。
      if (id.endsWith('/phase3-api')) return {
        workbenchAuthorization: (...args) => apiStub.workbenchAuthorization(...args),
        writingPrompts: (...args) => apiStub.writingPrompts(...args),
      };
      if (id.endsWith('/parameter')) return { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) };
      if (id.endsWith('/deviceFingerprint')) return { getCachedDeviceFingerprint: () => '' };
      if (id.endsWith('/aiError')) return { sanitizeAIGenerationErrorMessage: value => value };
      if (id.endsWith('/promptReview')) return { blockUnsafeText: () => false };
      if (String(id).includes('writing-policy')) return { ANTI_FABRICATION_CLAUSE: require(path.join(__dirname, '../miniprogram/utils/writing-policy.js')).ANTI_FABRICATION_CLAUSE };
      throw new Error(`unexpected require ${id}`);
    },
    setTimeout() {}, clearTimeout() {}, Promise, JSON, Object, String, Number, Date, Map, Set, Error, Uint8Array, ArrayBuffer,
    encodeURIComponent, decodeURIComponent, escape,
  });
  const page = Object.assign({}, definition, { data: JSON.parse(JSON.stringify(definition.data)), setData(values) { Object.assign(this.data, values); }, getOpenerEventChannel: () => channel });
  page.data.authorization = { allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }; page.data.authorizationLoading = false;
  return {
    page, calls, listeners, channel, apiStub, aiStreamStub, token(value) { token = value; },
    chunk(text) { const bytes = Uint8Array.from(Buffer.from(text)); chunk({ data: bytes.buffer }); },
    bytes(value) { const bytes = Uint8Array.from(value); chunk({ data: bytes.buffer }); },
    success(statusCode = 200, data = '') { stream.success({ statusCode, data }); },
    fail() { stream.fail({ errMsg: 'network failure' }); },
  };
}
const tick = () => new Promise(resolve => setImmediate(resolve));

test('voice input degrades gracefully without the plugin and appends speech into facts', async () => {
  const h = harness('contentwriting'); h.page.onLoad({}); await h.page.onShow();
  // VM 环境无 requirePlugin：必须降级提示而不是抛错阻塞创作
  h.page.startVoiceInput();
  assert.match(h.page.data.error, /不可用/);
  // 注入伪识别器并绑定回调，走完整识别链路
  const fake = { start(options) { this.started = options; }, stop() {} };
  h.page._voiceManager = fake;
  h.page.setData({ error: '', facts: '占地120平' });
  h.page.startVoiceInput();
  assert.equal(fake.started.duration, 60000);
  assert.equal(fake.started.lang, 'zh_CN');
  fake.onStart();
  assert.equal(h.page.data.voiceActive, true);
  fake.onRecognize({ result: '三层框架' });
  assert.equal(h.page.data.voicePartial, '三层框架');
  fake.onStop({ result: '三层框架结构，带阁楼层。' });
  assert.equal(h.page.data.voiceActive, false);
  assert.equal(h.page.data.facts, '占地120平\n三层框架结构，带阁楼层。');
  // 追加超出输入框上限时截断到 6000
  h.page.setData({ facts: 'a'.repeat(5995) });
  h.page.startVoiceInput();
  fake.onStop({ result: 'bcd'.repeat(10) });
  assert.equal(h.page.data.facts.length, 6000);
  // 麦克风未授权与普通失败给出可行动文案
  h.page.startVoiceInput();
  fake.onError({ msg: 'operateWXData:fail permission denied' });
  assert.match(h.page.data.error, /麦克风/);
  h.page.startVoiceInput();
  fake.onError({ msg: 'network error' });
  assert.match(h.page.data.error, /语音识别失败/);
});

test('workbench voice never replaces callbacks or starts while another page owns the shared recorder', () => {
  const h = harness('contentwriting');
  const sharedVoice = require(path.join(root, 'utils/wechat-voice.js'));
  const retained = () => {};
  const recorder = { onStop: retained, start() { this.starts = (this.starts || 0) + 1; }, stop() {} };
  h.page._voiceManager = recorder;
  const otherPage = {};
  assert.equal(sharedVoice.holdSpeechRecorder(recorder, otherPage), true);
  h.page.startVoiceInput();
  assert.equal(recorder.onStop, retained);
  assert.equal(recorder.starts || 0, 0);
  assert.match(h.page.data.error, /正在使用/);

  sharedVoice.releaseSpeechRecorder(recorder, otherPage);
  h.page.startVoiceInput();
  assert.equal(recorder.starts, 1);
  assert.equal(sharedVoice.holdSpeechRecorder(recorder, otherPage), false);
  recorder.onStart();
  recorder.onStop({ result: '工作台的识别结果' });
  assert.match(h.page.data.facts, /工作台的识别结果/);
  assert.equal(sharedVoice.holdSpeechRecorder(recorder, otherPage), true);
  sharedVoice.releaseSpeechRecorder(recorder, otherPage);
});

test('app.json declares the WechatSI speech plugin and wxml wires the voice button', async () => {
  const appJson = fs.readFileSync(path.join(root, 'app.json'), 'utf8');
  assert.match(appJson, /"WechatSI"/);
  assert.match(appJson, /wx069ba97219f66d99/);
  assert.deepEqual(JSON.parse(appJson).plugins.WechatSI, {
    provider: 'wx069ba97219f66d99', version: '0.3.10',
  });
  const writingWxml = fs.readFileSync(path.join(root, 'pages/contentwriting/contentwriting.wxml'), 'utf8');
  assert.match(writingWxml, /bindtouchstart="startVoiceInput"/);
  assert.match(writingWxml, /bindtouchend="stopVoiceInput"/);
});

test('tab examples arrive from the server registry and never feed fabricated facts into inputs', async () => {
  // 兜底不携带业务示例：默认示例卡隐藏
  const offline = harness('contentwriting'); offline.page.onLoad({}); offline.page.onShow();
  assert.equal(offline.page.data.example, '', '本地兜底不得内置业务示例文案');
  assert.ok(offline.page.data.instruction.indexOf('方案设计说明') >= 0, '兜底仍带中性指令保证可用');

  // 服务端注册表下发示例与指令，随 Tab 联动
  const h = harness('contentwriting');
  h.apiStub.writingPrompts = async () => ({ prompts: [
    { key: 'design', label: '设计说明', heading: '方案设计说明', example: '服务端示例：三层框架结构与闽派立面。', instruction: '请撰写方案设计说明。面向专业读者。' },
    { key: 'promotion', label: '推广文案', heading: '作品推广文案', example: '服务端示例：老宅翻新故事。', instruction: '请撰写推广文案。短句为主。' },
  ] });
  h.page.onLoad({}); await h.page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.ok(h.page.data.example.indexOf('服务端示例') === 0, '示例来自服务端注册表');
  h.page.selectType({ currentTarget: { dataset: { type: 'promotion' } } });
  assert.equal(h.page.data.exampleLabel, '推广文案');
  assert.ok(h.page.data.instruction.indexOf('短句为主') >= 0);
  assert.equal(h.page.data.facts, '', '示例是虚构事实，绝不能自动进入已知资料');

});

test('first authorized show loads prompts once and subsequent shows reuse them', async () => {
  const h = harness('contentwriting');
  let calls = 0;
  let finish;
  h.apiStub.writingPrompts = () => { calls += 1; return new Promise(resolve => { finish = resolve; }); };
  h.page.onLoad({});
  await h.page.onShow();
  assert.equal(calls, 1);
  finish({ prompts: [] });
  await tick();
  await h.page.onShow();
  assert.equal(calls, 1);
});

test('account switch clears personal intro presets before loading the new account', async () => {
  const h = harness('contentwriting');
  h.apiStub.writingPrompts = async () => ({ prompts: [], intro_presets: [{ id: 1, name: '旧账号名片', content: '旧账号私有介绍' }] });
  h.page.onLoad({}); await h.page.onShow(); await tick();
  h.page.selectIntroPreset({ detail: { value: 0 } });
  let finish;
  h.apiStub.writingPrompts = () => new Promise(resolve => { finish = resolve; });
  h.token('session-two'); await h.page.onShow();
  assert.equal(h.page.data.introPresets.length, 0);
  assert.equal(h.page.data.introPresetIndex, -1);
  h.page.setData({ facts: '新账号资料' });
  assert.doesNotMatch(h.page.buildPrompt(), /旧账号私有介绍/);
  assert.equal(typeof finish, 'function', '新账号应重新加载自己的预设');
  finish({ prompts: [], intro_presets: [] }); await tick();
});

test('late prompt response cannot cross accounts or release the new account request', async () => {
  const h = harness('contentwriting');
  const requests = [];
  h.apiStub.writingPrompts = () => new Promise(resolve => requests.push(resolve));
  h.page.onLoad({}); await h.page.onShow();
  h.token('session-two'); await h.page.onShow();
  assert.equal(requests.length, 2);
  const currentRequest = h.page._typesRequest;
  requests[0]({ prompts: [], intro_presets: [{ name: '旧账号', content: '旧资料' }] }); await tick();
  assert.equal(h.page.data.introPresets.length, 0);
  assert.equal(h.page._typesRequest, currentRequest);
  assert.equal(h.page._typesLoadedOnce, false);
  requests[1]({ prompts: [], intro_presets: [{ name: '新账号', content: '新资料' }] }); await tick();
  assert.equal(h.page.data.introPresets[0].content, '新资料');
  assert.equal(h.page._typesLoadedOnce, true);
});

test('prompt response checks current storage even before account-change onShow', async () => {
  const h = harness('contentwriting');
  let finish;
  h.apiStub.writingPrompts = () => new Promise(resolve => { finish = resolve; });
  h.page.onLoad({}); await h.page.onShow(); h.token('session-two');
  finish({ prompts: [], intro_presets: [{ name: '旧账号', content: '旧资料' }] }); await tick();
  assert.equal(h.page.data.introPresets.length, 0);
  assert.notEqual(h.page._typesLoadedOnce, true);
});

test('prompt registry drives generation while the anti-fabrication clause stays client-side', async () => {
  const h = harness('contentwriting');
  h.apiStub.writingPrompts = async () => ({ prompts: [
    { key: 'design', label: '设计说明', heading: '服务端设计标题', example: '示例', instruction: '服务端定制指令。' },
  ] });
  h.page.onLoad({}); await h.page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(h.page.data.heading, '方案设计说明');
  h.page.setData({ title: '庭院方案', facts: '保留现有大树，入口朝南。' });
  h.page.generateWriting();
  const navigation = h.calls.find(call => call.navigate).navigate;
  navigation.success({ eventChannel: h.channel });
  const task = h.calls.find(call => call.event === 'contentWritingTask');
  assert.match(task.value.text, /服务端定制指令/, '生成提示词首句来自服务端注册表');
  assert.match(task.value.text, /不得编造面积/, '防臆造条款必须由客户端常量注入且不可被配置移除');

  // 注册表不可用时静默回退本地中性指令，不报错不打扰
  const offline = harness('contentwriting'); offline.page.onLoad({}); offline.page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(offline.page.data.error, '');
  assert.match(offline.page.data.instruction, /请撰写/);

  // 包内不得残留可运营的完整业务提示词（seed 措辞只存在于服务端默认值与迁移里）
  const pageSource = fs.readFileSync(path.join(root, 'pages/contentwriting/contentwriting.js'), 'utf8');
  for (const seed of ['面向专业读者', '面向业主', '适合朋友圈与社群转发', '新闽派风格，坡屋顶配合浅色真石漆']) {
    assert.ok(pageSource.indexOf(seed) < 0, `业务提示词措辞不得硬编码在小程序包内：${seed}`);
  }
});

test('writing page requires known facts and never triggers model requests or stores private content', async () => {
  const h = harness('contentwriting'); h.page.onLoad({}); await h.page.onShow();
  h.page.generateWriting();
  assert.equal(h.calls.some(call => call.navigate || call.request), false);
  assert.ok(h.page.data.error);
  h.page.setData({ title: '庭院方案', facts: '保留现有大树，入口朝南。' });
  h.page.generateWriting();
  const navigation = h.calls.find(call => call.navigate).navigate;
  assert.match(navigation.url, /chat\?mode=chat&source=content-writing/);
  navigation.success({ eventChannel: h.channel });
  const task = h.calls.find(call => call.event === 'contentWritingTask');
  assert.match(task.value.text, /保留现有大树/);
  assert.match(task.value.text, /不得编造/);
  assert.equal(h.calls.some(call => call.request), false);
});

test('accepted writing is editable and prefills an unpublished content editor through its event channel', async () => {
  const h = harness('contentwriting'); h.page.onLoad({}); await h.page.onShow();
  h.page.setData({ title: '庭院方案', facts: '南向入口' }); h.page.generateWriting();
  const chat = h.calls.find(call => call.navigate).navigate;
  chat.events.contentWritingResult({ text: '原生成文案' });
  assert.equal(h.page.data.result, '原生成文案');
  h.page.editResult({ detail: { value: '用户修改后的说明' } });
  h.page.saveToDraft();
  const navigation = h.calls.filter(call => call.navigate).at(-1).navigate;
  assert.equal(navigation.url, '/pages/contentedit/contentedit');
  navigation.success({ eventChannel: h.channel });
  const prefill = h.calls.find(call => call.event === 'prefillContent');
  assert.equal(prefill.value.text, '用户修改后的说明');
  assert.equal(prefill.value.title, '庭院方案');
});

test('writing result from a previous account is rejected', async () => {
  const h = harness('contentwriting'); h.page.onLoad({}); await h.page.onShow();
  h.page.setData({ facts: '南向入口' }); h.page.generateWriting();
  const chat = h.calls.find(call => call.navigate).navigate;
  h.token('session-two'); chat.events.contentWritingResult({ text: '上一账号的文案' });
  assert.equal(h.page.data.result, '');
  assert.ok(h.page.data.error);
});

test('only exact writing source receives a task; it only prefills user input without spending', async () => {
  const ordinary = harness('chat'); ordinary.page.onLoad({ mode: 'chat', source: 'other' });
  assert.equal(ordinary.listeners.contentWritingTask, undefined);
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow(); await tick();
  h.listeners.contentWritingTask({ text: '请根据真实事实生成设计说明' });
  assert.equal(h.page.data.inputText, '请根据真实事实生成设计说明');
  assert.equal(h.page.data.chatCost, 0);
  assert.equal(h.calls.some(call => call.pricing), false);
  assert.equal(h.calls.some(call => call.request), false);
  h.page.adoptWriting();
  assert.equal(h.calls.some(call => call.event === 'contentWritingResult'), false);
});

test('workbench conversation uses the included stream for the first send and continued dialogue', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  for (const text of ['按已知资料写说明', '保留事实并精简上一轮']) {
    await h.page.sendChatMessage(text);
    assert.match(h.calls.filter(call => call.request).at(-1).request.url, /\/workbench\/writing\/stream$/);
    assert.equal('free' in h.calls.filter(call => call.request).at(-1).request.data, false);
    h.chunk('data: {"type":"content","content":"真实文案"}\n\ndata: {"type":"done"}\n\n'); h.success();
  }
  assert.equal(h.calls.filter(call => call.request).length, 2);
  assert.equal(h.calls.some(call => call.pricing), false);
});

test('direct workbench conversation links remain closed until current authorization succeeds', async () => {
  for (const status of ['unauthorized', 'expired', 'member_disabled']) {
    const h = harness('chat');
    h.apiStub.workbenchAuthorization = async () => ({ allowed: false, status, message: '请联系管理员重新授权' });
    h.page.onLoad({ source: 'content-writing' });
    h.page.setData({ inputText: '未授权不能发送' }); h.page.onSendMessage();
    assert.equal(h.calls.some(call => call.request), false);
    await h.page.onShow();
    assert.equal(h.page.data.mode, 'chat');
    assert.equal(h.page.writingAccessReady(), false);
    h.page.onSendMessage(); await h.page.sendChatMessage('直接调用也不发送'); h.page.adoptWriting();
    assert.equal(h.calls.some(call => call.request || call.event === 'contentWritingResult'), false);
    assert.equal(h.page.data.writingAuthorizationMessage, '请联系管理员重新授权');
  }
});

test('live workbench conversation revocation closes sending and adoption until a new grant check', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  await h.page.sendChatMessage('请生成');
  h.success(403, { code: 403, msg: '机构授权已暂停' });
  assert.equal(h.page.writingAccessReady(), false);
  assert.equal(h.page.data.writingAuthorizationMessage, '机构授权已暂停');
  assert.equal(h.page.data.writingBusy, false);
  assert.equal(h.page.data.writingResultID, '');
  h.chunk('data: {"type":"content","content":"迟到的内容"}\n\ndata: {"type":"done"}\n\n'); h.success();
  h.page.setData({ inputText: '不能重试' }); h.page.onSendMessage(); await h.page.sendChatMessage('不能续写'); h.page.adoptWriting();
  assert.equal(h.calls.filter(call => call.request).length, 1);
  assert.equal(h.calls.some(call => call.event === 'contentWritingResult'), false);
  assert.equal(h.page.data.messages.some(message => message.content === '迟到的内容'), false);
  await h.page.checkWritingAuthorization();
  assert.equal(h.page.writingAccessReady(), true);
});

test('a failed or late workbench conversation authorization never restores a previous grant', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  h.apiStub.workbenchAuthorization = async () => { throw new Error('网络不可用'); };
  await h.page.onShow();
  assert.equal(h.page.writingAccessReady(), false);
  let finish;
  h.apiStub.workbenchAuthorization = () => new Promise(resolve => { finish = resolve; });
  const checking = h.page.checkWritingAuthorization();
  h.token('session-two'); finish({ allowed: true, status: 'active' }); await checking;
  assert.equal(h.page.writingAccessReady(), false);
  await h.page.onShow();
  assert.equal(h.page.data.messages.length, 0);
  assert.match(h.page.data.writingAuthorizationMessage, /账号已变化/);
});

test('hiding a workbench conversation aborts its stream and stale chunks stay hidden', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  await h.page.sendChatMessage('请生成'); h.page.onHide();
  assert.equal(h.page.writingAccessReady(), false);
  assert.equal(h.calls.filter(call => call.aborted).length, 1);
  h.chunk('data: {"type":"content","content":"迟到的内容"}\n\ndata: {"type":"done"}\n\n'); h.success();
  assert.equal(h.page.data.writingResultID, '');
  assert.equal(h.page.data.messages.some(message => message.content === '迟到的内容'), false);
});

test('ordinary chat keeps its original priced endpoint and balance response', async () => {
  const h = harness('chat'); let checks = 0;
  h.apiStub.workbenchAuthorization = async () => { checks++; throw new Error('must not be needed'); };
  h.page.onLoad({ mode: 'chat' }); h.page.onShow(); await tick();
  assert.equal(checks, 0);
  assert.equal(h.page.data.chatCost, 12);
  assert.equal(h.calls.filter(call => call.pricing).length, 1);
  await h.page.sendChatMessage('普通设计咨询');
  assert.match(h.calls.find(call => call.request).request.url, /\/ai\/chat\/stream$/);
  h.success(402, { data: { required: 12, current: 3 } });
  assert.match(h.page.data.messages.at(-1).content, /12 灵石.*3 灵石.*充值/);
});

test('only a successful completed nonempty AI stream can be adopted, even with split SSE chunks', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  h.listeners.contentWritingTask({ text: '为南向庭院写说明' });
  await h.page.sendChatMessage('为南向庭院写说明');
  h.chunk('data: {"type":"content","content":"南向'); h.chunk('入口。"}\n\ndata: {"type":"done"}\n\n');
  h.page.adoptWriting();
  assert.equal(h.calls.some(call => call.event === 'contentWritingResult'), false);
  h.success(); h.page.adoptWriting();
  const result = h.calls.find(call => call.event === 'contentWritingResult');
  assert.equal(result.value.text, '南向入口。');
  assert.ok(h.calls.some(call => call.back));
});

test('continuing a paid writing chat waits for confirmation and keeps the unsent input when cancelled', async () => {
  const h = harness('chat', { confirmWriting: false });
  h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  h.listeners.contentWritingTask({ text: '为南向庭院写说明' });
  const count = h.page.data.messages.length;
  h.page.onSendMessage();
  h.page.onSendMessage();
  assert.equal(h.calls.filter(call => call.quote).length, 1);
  const { modal } = h.calls.find(call => call.modal);
  assert.match(modal.content, /12 灵石/);
  assert.equal(h.calls.some(call => call.request), false);
  modal.success({ confirm: false });
  assert.equal(h.page.data.inputText, '为南向庭院写说明');
  assert.equal(h.page.data.messages.length, count);
  assert.equal(h.page.data.writingBusy, false);
  h.page.onSendMessage();
  h.calls.filter(call => call.modal).at(-1).modal.success({ confirm: true });
  const { request } = h.calls.find(call => call.request);
  assert.match(request.url, /\/workbench\/writing\/stream$/);
  assert.equal(request.data.expected_stones, 12);
  assert.equal(h.page.data.inputText, '');
});

test('partial stream, network failure, balance failure and SSE error cannot be adopted', async () => {
  for (const failure of ['partial', 'network', 'balance', 'sse']) {
    const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
    await h.page.sendChatMessage('请生成'); h.chunk('data: {"type":"content","content":"不完整文案"}\n\n');
    if (failure === 'network') h.fail();
    else if (failure === 'balance') h.success(402, { data: { required: 12, current: 0 } });
    else if (failure === 'sse') { h.chunk('data: {"type":"error","error":"生成中断"}\n\ndata: {"type":"done"}\n\n'); h.success(); }
    else h.success();
    h.page.adoptWriting();
    assert.equal(h.calls.some(call => call.event === 'contentWritingResult'), false, failure);
  }
});

test('ordinary chat and a changed writing account cannot export generated content', async () => {
  for (const source of ['other', 'content-writing']) {
    const h = harness('chat'); h.page.onLoad({ mode: 'chat', source }); await h.page.onShow();
    await h.page.sendChatMessage('请生成'); h.chunk('data: {"type":"content","content":"真实生成"}\n\ndata: {"type":"done"}\n\n'); h.success();
    if (source === 'content-writing') h.token('session-two');
    h.page.adoptWriting();
    assert.equal(h.calls.some(call => call.event === 'contentWritingResult'), false);
  }
});

test('a multibyte character crossing network chunks is preserved; empty completion cannot be adopted', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  await h.page.sendChatMessage('请生成');
  const payload = Buffer.from('data: {"type":"content","content":"庭院"}\n\ndata: {"type":"done"}\n\n');
  const offset = payload.indexOf(Buffer.from('庭')) + 1;
  h.bytes(payload.subarray(0, offset)); h.bytes(payload.subarray(offset)); h.success(); h.page.adoptWriting();
  assert.equal(h.calls.find(call => call.event === 'contentWritingResult').value.text, '庭院');
  const empty = harness('chat'); empty.page.onLoad({ mode: 'chat', source: 'content-writing' }); await empty.page.onShow();
  await empty.page.sendChatMessage('请生成'); empty.chunk('data: {"type":"done"}\n\n'); empty.success(); empty.page.adoptWriting();
  assert.equal(empty.calls.some(call => call.event === 'contentWritingResult'), false);
});

test('navigation failure and returning from chat preserve user-entered facts and result', async () => {
  const h = harness('contentwriting'); h.page.onLoad({}); await h.page.onShow();
  h.page.setData({ facts: '实际已知资料', result: '手动编辑的文案' }); h.page.generateWriting();
  const chat = h.calls.find(call => call.navigate).navigate; chat.fail();
  assert.equal(h.page.data.navigating, false);
  await h.page.onShow();
  assert.equal(h.page.data.facts, '实际已知资料');
  assert.equal(h.page.data.result, '手动编辑的文案');
});

test('writing opened by the editor returns to that same editor only after the opener acknowledges', async () => {
  const h = harness('contentwriting'); h.page.onLoad({ source: 'editor' }); await h.page.onShow();
  h.page.setData({ title: '庭院方案', result: '用户核对后的设计说明' });
  h.page.saveToDraft();
  assert.equal(h.calls.some(call => call.navigate), false);
  const prefill = h.calls.find(call => call.event === 'prefillContent');
  assert.equal(prefill.value.title, '庭院方案');
  assert.equal(prefill.value.text, '用户核对后的设计说明');
  assert.equal(h.calls.some(call => call.back), false, '原页面确认前不得返回');
  h.listeners.writingAck({ state: 'applied', message: '已采纳', request: prefill.value.request, operation: prefill.value.operation });
  await tick();
  assert.ok(h.calls.some(call => call.back), '确认成功后才返回同一编辑器');
});

test('the actual send button includes the current user message once and preserves a genuine repeated historical question', async () => {
  const h = harness('chat'); h.page.onLoad({ mode: 'chat', source: 'content-writing' }); await h.page.onShow();
  h.page.setData({ messages: [
    { id: 'history-user', role: 'user', content: '请写庭院说明', time: '09:01' },
    { id: 'history-ai', role: 'ai', content: '上一轮说明', time: '09:02' },
  ], inputText: '请写庭院说明' });
  h.page.onSendMessage(); await tick();
  const requests = h.calls.filter(call => call.request);
  assert.equal(requests.length, 1);
  const messages = requests[0].request.data.messages;
  assert.equal(messages.length, 3);
  assert.equal(messages.filter(item => item.role === 'user' && item.content === '请写庭院说明').length, 2);
  assert.equal(messages[1].content, '上一轮说明');
  assert.equal(messages[2].content, '请写庭院说明');
});

for (const boundary of ['stop', 'unload', 'account-change', 'storage-change']) {
  test(`quick generation ignores late callbacks after ${boundary}`, async () => {
    const h = harness('contentwriting'); let callbacks, aborted = 0;
    h.aiStreamStub.startAIStream = options => { callbacks = options; return { abort() { aborted++; options.onError('abort callback'); } }; };
    h.page.onLoad({}); await h.page.onShow(); h.page.setData({ facts: '真实资料' }); h.page.quickGenerate();
    if (boundary === 'stop') h.page.stopStream();
    if (boundary === 'unload') h.page.onUnload();
    if (boundary === 'account-change' || boundary === 'storage-change') h.token('session-two');
    if (boundary === 'account-change') await h.page.onShow();
    const before = JSON.stringify(h.page.data);
    callbacks.onChunk('旧片段'); callbacks.onDone('旧账号文案'); callbacks.onError('旧错误');
    assert.equal(JSON.stringify(h.page.data), before);
    if (boundary !== 'storage-change') assert.equal(aborted, 1);
    if (boundary === 'account-change') assert.equal(h.page.data.streaming, false);
  });
}

test('stopped stream cannot overwrite or stop its replacement', async () => {
  const h = harness('contentwriting'); const requests = [];
  h.aiStreamStub.startAIStream = options => { requests.push(options); return { abort() { options.onError('aborted'); } }; };
  h.page.onLoad({}); await h.page.onShow(); h.page.setData({ facts: '资料' }); h.page.quickGenerate(); h.page.stopStream(); h.page.quickGenerate();
  requests[1].onChunk('新片段'); requests[0].onDone('旧结果'); requests[0].onError('旧错误');
  assert.equal(h.page.data.streaming, true); assert.equal(h.page.data.streamPartial, '新片段'); assert.equal(h.page.data.error, '');
  requests[1].onDone('新结果'); requests[1].onChunk('完成后的片段'); requests[1].onError('完成后的错误');
  assert.equal(h.page.data.result, '新结果'); assert.equal(h.page.data.streaming, false); assert.equal(h.page.data.streamPartial, ''); assert.equal(h.page.data.error, '');
});

test('synchronously completed stream leaves no active task and startup errors recover', async () => {
  const h = harness('contentwriting'); let aborted = 0;
  h.aiStreamStub.startAIStream = options => { options.onDone('同步结果'); return { abort() { aborted++; } }; };
  h.page.onLoad({}); await h.page.onShow(); h.page.setData({ facts: '资料' }); h.page.quickGenerate();
  assert.equal(h.page.data.result, '同步结果'); assert.equal(h.page.data.streaming, false); assert.ok(!h.page._streamTask);
  h.aiStreamStub.startAIStream = () => { throw new Error('request unavailable'); };
  h.page.quickGenerate(); assert.equal(h.page.data.streaming, false); assert.ok(h.page.data.error); assert.equal(aborted, 0);
});

test('quick writing uses the workbench quote and cancellation preserves the manually edited result', async () => {
  const h = harness('contentwriting');
  let request;
  h.aiStreamStub.startAIStream = options => { request = options; return { abort() {} }; };
  h.page.onLoad({}); await h.page.onShow();
  h.page.setData({ facts: '庭院保留老树', result: '手动编辑结果' });
  h.page.quickGenerate();
  assert.equal(request.workbenchWriting, true);
  assert.match(h.page.data.notice, /报价/);
  request.onCancel();
  assert.equal(h.page.data.streaming, false);
  assert.equal(h.page.data.error, '');
  assert.equal(h.page.data.result, '手动编辑结果');
});

test('known writing types keep product names while retaining server instructions and custom types', async () => {
  const h = harness('contentwriting');
  h.apiStub.writingPrompts = async () => ({ prompts: [
    ...['design', 'project', 'promotion'].map(key => ({ key, label: 'è®¾', heading: '服务端标题', instruction: key + ' 服务端专用指令' })),
    { key: 'custom', label: '招募文案', heading: '自定义标题', instruction: '自定义指令' },
  ] });
  h.page.onLoad({}); await h.page.onShow(); await tick();
  assert.deepEqual(Array.from(h.page.data.writingTypes, item => item.label), ['设计说明', '项目介绍', '推广文案', '招募文案']);
  h.page.setData({ facts: '真实资料' });
  for (const key of ['design', 'project', 'promotion', 'custom']) {
    h.page.selectType({ currentTarget: { dataset: { type: key } } });
    assert.match(h.page.buildPrompt(), new RegExp(key === 'custom' ? '自定义指令' : key + ' 服务端专用指令'));
  }
  assert.equal(h.page.data.heading, '自定义标题');
});

const nativeCompiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
// Native WXML assertions need WeChat DevTools; Linux CI still runs all runtime tests.
// An explicitly supplied compiler path must work, rather than being skipped.
test('native error rendering places complete feedback above footer actions and reserves its height', {
  skip: !process.env.WXML_COMPILER && !fs.existsSync(nativeCompiler) ? 'WeChat native WXML compiler not installed' : false,
}, async () => {
  const compiler = nativeCompiler;
  const file = './pages/contentwriting/contentwriting.wxml';
  const source = require('node:child_process').execFileSync(compiler, [file], { cwd: root, encoding: 'utf8' });
  const context = { window: {}, console: { log: error => { throw error; } } };
  vm.createContext(context); vm.runInContext(source, context);
  const error = '请先填写已知资料和要求，AI 将以这些事实为依据。\n补充项目地点与设计重点后重试。';
  const nodes = tree => typeof tree === 'object' && tree ? [tree, ...(tree.children || []).flatMap(nodes)] : [];
  const text = tree => typeof tree === 'string' ? tree : (tree?.children || []).map(text).join('');
  const tree = context.$gwx(file)({ __profileAccessMounted: true, authorization: { allowed: true }, authorizationLoading: false, loginRequired: false, error, result: '', writingTypes: [], introPresets: [] });
  const all = nodes(tree);
  const footer = all.find(node => node.attr?.class === 'writing-footer');
  const alert = nodes(footer).find(node => node.attr?.role === 'alert');
  assert.ok(alert, 'error must be visible in the fixed footer');
  assert.equal(text(alert), error);
  const row = nodes(footer).find(node => node.attr?.class === 'writing-footer-actions');
  assert.ok(nodes(row).some(node => node.attr?.bindtap === 'quickGenerate'));
  const reserve = all.find(node => String(node.attr?.class || '').includes('writing-error-reserve'));
  assert.equal(text(reserve), error, 'reserve the actual wrapped message height without truncating');
});

test('manual writing clears stale generation errors without changing the entered result', async () => {
  const h = harness('contentwriting');
  h.page.setData({ error: '请先填写创作要求' });
  h.page.editResult({ detail: { value: '手动填写的文案' } });
  assert.equal(h.page.data.result, '手动填写的文案');
  assert.equal(h.page.data.error, '');
});

test('video writing generates a validated bundle and adopts only selected fields', async () => {
 const h = harness('contentwriting'); h.page.onLoad({source:'editor'}); await h.page.onShow();
 h.listeners.writingContext({source:'editor',target:'video_bundle',content_id:'video-content',revision:4,title:'人工标题',facts:'庭院改造',share_copy:'人工转发文案'});
 assert.equal(h.page.data.videoBundle,true);
 assert.match(h.page.buildPrompt(), /share_copy/); assert.match(h.page.buildPrompt(), /不得编造/);
 let callbacks;h.aiStreamStub.startAIStream=options=>{callbacks=options;return {abort(){}}};
 h.page.quickGenerate();callbacks.onDone(JSON.stringify({title:'生成标题',share_copy:'生成转发',moments_copy:'生成朋友圈'}));
 assert.equal(h.page.data.videoCopy.moments_copy,'生成朋友圈');
 h.page.saveToDraft();const emitted=h.calls.find(call=>call.event==='prefillContent').value;
 assert.equal(emitted.content_id,'video-content');assert.equal(emitted.revision,4);
 assert.equal(emitted.video_copy.moments_copy,'生成朋友圈');assert.equal(emitted.video_copy.title,undefined);assert.equal(emitted.video_copy.share_copy,undefined);
});

test('video writing rejects malformed structured output and preserves previous results', async () => {
 const h=harness('contentwriting');h.page.onLoad({source:'editor'});await h.page.onShow();h.listeners.writingContext({source:'editor',target:'video_bundle',title:'已知主题',facts:''});
 let callbacks;h.aiStreamStub.startAIStream=options=>{callbacks=options;return {abort(){}}};
 h.page.quickGenerate();assert.equal(h.page.data.streaming,true,'video theme alone can supply known facts');callbacks.onDone('没有结构化字段的普通正文');
 assert.equal(h.page.data.streaming,false);assert.match(h.page.data.error,/格式|结构/);assert.equal(h.page.data.videoCopy,null);
 h.page.saveToDraft();assert.equal(h.calls.some(call=>call.event==='prefillContent'),false);
});
