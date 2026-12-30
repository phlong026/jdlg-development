'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram/utils');
const plain = value => JSON.parse(JSON.stringify(value));
const id = (prefix, n) => prefix + '_' + n.toString(16).padStart(32, '0');
const key = user => 'jdlg_agent_pending_home_v1:' + user;
const tick = () => new Promise(resolve => setImmediate(resolve));
const deferred = () => { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; };
const MODELS = { models: [
  { model_code: 'design', display_name: '设计助手', capabilities: ['text', 'image_input', 'pdf_input', 'function_call'] },
  { model_code: 'text', display_name: '文字助手', capabilities: ['text'] },
], default_model_code: 'design' };
function intent(n = 1, userID = 1) { return { version: 1, userID, body: { client_request_id: 'home_request_' + n, conversation_id: '', prompt: '生成现代中式别墅', attachment_ids: [], model_code: 'design', source_artifact_id: '' }, attachments: [] }; }
function receipt(n = 1) { return { task_no: id('run', n), conversation_id: id('conv', n), status: 'queued', title: '设计方案' }; }
function harness(extension, overrides = {}, shared) {
  const storage = shared || new Map([['token', 'account-a'], ['userInfo', { id: 1, token: 'account-a' }]]);
  const calls = { models: [], upload: [], remove: [], create: [], navigation: [], guard: [], reads: [], writes: [], patches: [], toasts: [] };
  const files = new Map(); let sequence = 0, failWrites = false, failReads = false, controller;
  const wx = {
    getStorageSync(name) { calls.reads.push(name); if (failReads && name.startsWith('jdlg_')) throw new Error('read unavailable'); const value = storage.get(name); return value && typeof value === 'object' ? plain(value) : value; },
    setStorageSync(name, value) { if (failWrites) throw new Error('disk unavailable'); calls.writes.push({ name, value: plain(value) }); storage.set(name, plain(value)); },
    removeStorageSync(name) { if (failWrites) throw new Error('disk unavailable'); storage.delete(name); },
    getFileSystemManager() { return { getFileInfo(options) { const value = files.get(options.filePath); if (value) options.success({ size: value.size }); else options.fail({ errMsg: 'file missing' }); } }; },
    getImageInfo(options) { const value = files.get(options.src); if (value) options.success({ type: value.type || 'png' }); else options.fail({ errMsg: 'image missing' }); },
    navigateTo(options) { calls.navigation.push(options); },
    showToast(options) { calls.toasts.push(options); },
  };
  const api = {
    listModels() { calls.models.push(true); return overrides.listModels ? overrides.listModels() : Promise.resolve(plain(MODELS)); },
    uploadAttachment(input) {
      const value = { input: plain(input), aborted: 0, handler: null, abort() { this.aborted++; }, onProgress(fn) { this.handler = fn; } };
      calls.upload.push(value);
      const file = files.get(input.filePath), extension = input.fileName.split('.').pop();
      const result = { attachment_id: id('att', calls.upload.length), file_name: input.fileName, file_kind: extension === 'pdf' ? 'pdf' : ['png', 'webp', 'jpg', 'jpeg'].includes(extension) ? 'image' : 'text', file_size: file.size, status: 'ready' };
      value.promise = overrides.uploadAttachment ? overrides.uploadAttachment(value, result) : Promise.resolve(result);
      return value;
    },
    deleteAttachment(attachmentID) { calls.remove.push(attachmentID); return overrides.deleteAttachment ? overrides.deleteAttachment(attachmentID) : Promise.resolve({ deleted: true }); },
    createRun(body) { calls.create.push(plain(body)); return overrides.createRun ? overrides.createRun(body) : Promise.resolve(receipt(calls.create.length)); },
    newClientRequestID: () => 'home_new_request_' + (++sequence),
    isUncertainCreateError: error => error && error.outcome === 'unknown',
  };
  const voiceRuntime = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'wechat-voice.js'), 'utf8'), {
    module: voiceRuntime, requirePlugin(name) { assert.equal(name, 'WechatSI'); return overrides.voicePlugin; },
  });
  const module = { exports: {} };
  let source = fs.readFileSync(path.join(root, 'agent-home.' + extension), 'utf8');
  if (extension === 'ts') source = source.replace(/\nexport \{\};\n?$/, '\n');
  vm.runInNewContext(source, { module, exports: module.exports, wx, console, Promise, Date, Map, Set, setTimeout, clearTimeout,
    require(name) { if (name === './agent-api') return api; if (name === './agent-task-state') return require(path.join(root, 'agent-task-state.js')); if (name === './wechat-voice') return voiceRuntime.exports; throw new Error('unexpected dependency ' + name); },
  }, { filename: 'agent-home.' + extension });
  const page = { data: module.exports.initialAgentHomeData(), __accessOptimistic: false, __accessActiveToken: 'account-a', __accessUserID: 1,
    setData(value) { calls.patches.push(plain(value)); Object.assign(this.data, plain(value)); },
    selectComponent() { return { async check(options) { calls.guard.push(plain(options)); if (overrides.guard) return overrides.guard(page, controller, storage); return false; } }; },
  };
  controller = module.exports.createAgentHomeController(page); page._agentHome = controller;
  return { page, controller, wx, storage, calls, files, voice: voiceRuntime.exports, limits: module.exports.AGENT_HOME_LIMITS,
    failWrites(value) { failWrites = value; }, failReads(value) { failReads = value; },
    async show() { controller.show(); await tick(); },
    file(name, size, type) { const filePath = '/fixture/' + name; files.set(filePath, { size, type }); return { name, path: filePath }; },
  };
}

function voiceFixture(extension, { permission, authorize, beforeShow } = {}) {
  const calls = { start: [], stop: 0, authorize: 0, settings: 0 };
  const original = () => assert.fail('another page must not receive a homepage recording');
  const manager = { onRecognize: original, onStop: original, start(options) { calls.start.push(plain(options)); }, stop() { calls.stop++; } };
  const h = harness(extension, { voicePlugin: { getRecordRecognitionManager: () => manager } });
  h.wx.getSetting = options => options.success({ authSetting: { 'scope.record': permission } });
  h.wx.authorize = options => { calls.authorize++; assert.equal(options.scope, 'scope.record'); if (authorize) authorize(options); else options.success(); };
  h.wx.openSetting = () => { calls.settings++; };
  if (beforeShow) beforeShow(h);
  return { ...h, manager, voiceCalls: calls, original };
}

for (const extension of ['ts', 'js']) {
  test(`${extension}: microphone records only on request and appends finalized Chinese text for editing and explicit send`, async () => {
    const h = voiceFixture(extension); await h.show();
    assert.equal(h.voiceCalls.authorize, 0);
    h.controller.input('保留原有文字');
    await h.controller.voice(); await h.controller.voice();
    assert.equal(h.voiceCalls.authorize, 1);
    assert.deepEqual(h.voiceCalls.start, [{ lang: 'zh_CN', duration: 60000 }]);
    h.manager.onStart(); h.manager.onRecognize({ result: '未完成' });
    await h.controller.submit(); assert.equal(h.calls.create.length, 0);
    h.controller.input('保留编辑后的文字');
    await h.controller.voice(); assert.equal(h.voiceCalls.stop, 1);
    h.manager.onStop({ result: '  添加南向露台。  ', tempFilePath: '/private-audio.mp3' });
    assert.equal(h.page.data.assistantPrompt, '保留编辑后的文字\n添加南向露台。');
    assert.equal(h.calls.create.length, 0);
    assert.equal(h.manager.onStop, h.original);
    assert.equal(h.manager.onRecognize, h.original);
    h.controller.input(h.page.data.assistantPrompt + ' 使用木材。'); await h.controller.submit();
    assert.equal(h.calls.create[0].prompt, '保留编辑后的文字\n添加南向露台。 使用木材。');
    assert.doesNotMatch(JSON.stringify([h.calls.create, h.calls.writes, h.calls.patches]), /private-audio/);
  });

  test(`${extension}: microphone permission refusal shows a settings entry and preserves keyboard input`, async () => {
    const h = voiceFixture(extension, { authorize: options => options.fail({ errMsg: 'auth deny' }) }); await h.show();
    await h.controller.voice();
    assert.equal(h.voiceCalls.start.length, 0);
    assert.equal(h.page.data.assistantVoiceNeedsSettings, true);
    assert.match(h.page.data.assistantError, /麦克风/);
    h.controller.openVoiceSettings(); assert.equal(h.voiceCalls.settings, 1);
    assert.equal(h.voiceCalls.start.length, 0);
    h.controller.input('键盘仍可编辑'); assert.equal(h.page.data.assistantPrompt, '键盘仍可编辑');
    const missing = harness(extension); await missing.show(); await missing.controller.voice();
    assert.match(missing.page.data.assistantError, /不可用/);
  });

  test(`${extension}: hiding while permission or recording is pending drops callbacks and waits for native stop before starting again`, async () => {
    let allow;
    const h = voiceFixture(extension, { authorize: options => { allow = options.success; } }); await h.show();
    const work = h.controller.voice(); await tick(); h.controller.hide(); await h.show();
    allow(); await work;
    assert.equal(h.voiceCalls.start.length, 0);
    h.wx.getSetting = options => options.success({ authSetting: { 'scope.record': true } });
    await h.controller.voice(); h.manager.onStart();
    const late = h.manager.onStop;
    h.controller.hide(); await h.show(); assert.equal(h.voiceCalls.stop, 1);
    await h.controller.voice(); assert.equal(h.voiceCalls.start.length, 1);
    late({ result: '隐藏页面的旧录音' });
    await h.controller.voice(); assert.equal(h.voiceCalls.start.length, 2);
    h.manager.onStart(); late({ result: '离开页面后的迟到重复回调' });
    assert.equal(h.page.data.assistantPrompt, '');
    h.manager.onStop({ result: '当前页面录音' });
    assert.equal(h.page.data.assistantPrompt, '当前页面录音');
  });

  test(`${extension}: a missing recording callback returns the homepage to editable text`, async context => {
    context.mock.timers.enable({ apis: ['setTimeout'] });
    const h = voiceFixture(extension, { permission: true }); await h.show();
    h.controller.input('原需求');
    await h.controller.voice();
    assert.equal(h.page.data.assistantVoiceStage, 'starting');
    context.mock.timers.tick(8000);
    assert.equal(h.page.data.assistantVoiceStage, 'idle');
    assert.match(h.page.data.assistantError, /键盘输入/);
    h.manager.onStart();
    assert.equal(h.voiceCalls.stop, 1);
    h.manager.onStop({ result: '迟到的语音' });
    assert.equal(h.page.data.assistantPrompt, '原需求');
    await h.controller.voice();
    h.manager.onStart();
    await h.controller.voice();
    context.mock.timers.tick(8000);
    assert.equal(h.page.data.assistantVoiceStage, 'idle');
    assert.match(h.page.data.assistantError, /键盘输入/);
    h.manager.onStop({ result: '迟到的转写' });
    assert.equal(h.page.data.assistantPrompt, '原需求');
  });

  test(`${extension}: homepage cannot take over an existing recording on the shared recorder`, async () => {
    const h = voiceFixture(extension, { permission: true }); await h.show();
    const otherPage = {};
    assert.equal(h.voice.holdSpeechRecorder(h.manager, otherPage), true);
    await h.controller.voice();
    assert.equal(h.voiceCalls.start.length, 0);
    assert.equal(h.manager.onStop, h.original);
    assert.match(h.page.data.assistantError, /正在使用/);
    h.voice.releaseSpeechRecorder(h.manager, otherPage);
    await h.controller.voice();
    assert.equal(h.voiceCalls.start.length, 1);
    h.manager.onStart(); h.manager.onStop({ result: '首页语音' });
    assert.equal(h.page.data.assistantPrompt, '首页语音');
  });

  test(`${extension}: account switches and frozen requests never receive voice results`, async () => {
    const h = voiceFixture(extension, { permission: true }); await h.show();
    h.controller.input('之前的需求'); await h.controller.voice(); h.manager.onStart();
    const late = h.manager.onStop;
    h.storage.set('token', 'account-b'); h.storage.set('userInfo', { id: 2, token: 'account-b' });
    h.page.__accessActiveToken = 'account-b'; h.page.__accessUserID = 2; h.storage.set(key(2), intent(2, 2));
    await h.show();
    late({ result: '另一账号的录音' }); await h.controller.voice();
    assert.equal(h.voiceCalls.start.length, 1);
    assert.equal(h.page.data.assistantPrompt, intent(2, 2).body.prompt);
    assert.deepEqual(h.storage.get(key(2)), intent(2, 2));
  });

  test(`${extension}: voice errors and cancellation return to editable draft without text`, async () => {
    const h = voiceFixture(extension, { permission: true }); await h.show();
    h.controller.input('可继续编辑'); await h.controller.voice(); h.manager.onStart();
    h.manager.onError({ retcode: -30004, msg: 'provider request details' });
    assert.match(h.page.data.assistantError, /语音识别/);
    assert.doesNotMatch(h.page.data.assistantError, /provider/);
    await h.controller.voice(); h.manager.onStart(); h.controller.cancelVoice();
    assert.equal(h.voiceCalls.stop, 1);
    h.manager.onStop({ result: '应丢弃的识别结果' });
    assert.equal(h.page.data.assistantPrompt, '可继续编辑');
  });

  test(`${extension}: voice respects the existing draft length limit without removing keyboard input`, async () => {
    const h = voiceFixture(extension, { permission: true }); await h.show();
    const draft = '甲'.repeat(1998);
    h.controller.input(draft); await h.controller.voice(); h.manager.onStart(); h.manager.onStop({ result: '乙丙丁' });
    assert.equal(h.page.data.assistantPrompt, draft + '\n乙');
    assert.match(h.page.data.assistantError, /2000字/);
  });

  test(`${extension}: public optimistic home never reads private pending from an unverified cached identity`, async () => {
    const h = harness(extension); h.storage.set(key(1), intent());
    h.page.__accessOptimistic = true; h.page.__accessUserID = 0;
    await h.show();
    assert.equal(h.page.data.assistantPrompt, ''); assert.equal(h.calls.models.length, 0);
    assert.equal(h.calls.reads.includes(key(1)), false); assert.deepEqual(h.calls.guard, []);
    h.page.__accessOptimistic = false; h.page.__accessUserID = 1; h.page.__accessActiveToken = 'old-token';
    await h.show(); assert.equal(h.calls.reads.includes(key(1)), false);
  });

  test(`${extension}: unknown requests retain the exact body and stopped model through restore, edits, retry and navigation failure`, async () => {
    const saved = intent(); saved.body.model_code = 'retired'; saved.body.attachment_ids = [id('att', 7)];
    saved.attachments = [{ attachment_id: id('att', 7), file_name: '原始需求.pdf', file_size: 100, file_kind: 'pdf' }];
    const h = harness(extension, { createRun: () => Promise.reject({ outcome: 'unknown' }) }); h.storage.set(key(1), saved); await h.show();
    assert.ok(!JSON.stringify(h.calls.patches).includes('retired')); assert.equal(h.page.data.assistantLocked, true);
    h.controller.input('新的内容'); await h.controller.removeAttachment(id('att', 7));
    assert.equal(h.page.data.assistantPrompt, saved.body.prompt); assert.deepEqual(h.calls.remove, []);
    await h.controller.submit(); await h.controller.submit();
    assert.deepEqual(h.calls.create, [saved.body, saved.body]); assert.deepEqual(h.storage.get(key(1)).body, saved.body);
    h.controller.destroy(); assert.deepEqual(h.storage.get(key(1)).body, saved.body);
  });

  test(`${extension}: receipt double taps and successful POST pending navigation never stack duplicate detail pages`, async () => {
    const h = harness(extension); const saved = intent(); saved.receipt = receipt(); h.storage.set(key(1), saved); await h.show();
    await Promise.all([h.controller.submit(), h.controller.submit(), h.controller.history()]);
    assert.equal(h.calls.navigation.length, 1); assert.equal(h.calls.create.length, 0);
    h.calls.navigation[0].fail(); assert.equal(h.page.data.assistantSubmitting, false);
    await h.controller.submit(); assert.equal(h.calls.navigation.length, 2);
    const other = harness(extension); await other.show(); other.controller.input('创建一份方案');
    await other.controller.submit(); await other.controller.submit();
    assert.equal(other.calls.create.length, 1); assert.equal(other.calls.navigation.length, 1);
    other.controller.hide(); other.calls.navigation[0].success();
    assert.equal(other.storage.has(key(1)), false);
    await other.show(); assert.equal(other.page.data.assistantPrompt, ''); assert.equal(other.page.data.assistantPendingState, 'none');
    await Promise.all([other.controller.history(), other.controller.history(), other.controller.submit()]);
    assert.equal(other.calls.navigation.length, 2); assert.match(other.calls.navigation[1].url, /agenthistory/); assert.equal(other.calls.create.length, 1);
  });

  test(`${extension}: late P1 receipt never overwrites another page's frozen P2 or recreates a cleared record`, async () => {
    const first = deferred(), h = harness(extension, { createRun: () => first.promise }); await h.show(); h.controller.input('第一份方案');
    const work = h.controller.submit(); await tick(); const original = h.storage.get(key(1)); h.controller.hide();
    const next = intent(2); next.body.prompt = '第二份结果未知的方案'; h.storage.set(key(1), next);
    first.resolve(receipt(1)); await work;
    assert.deepEqual(h.storage.get(key(1)), next); assert.notEqual(next.body.client_request_id, original.body.client_request_id);
    const late = deferred(), h2 = harness(extension, { createRun: () => late.promise }); await h2.show(); h2.controller.input('原方案');
    const pendingWork = h2.controller.submit(); await tick(); h2.storage.delete(key(1)); late.resolve(receipt(3)); await pendingWork;
    assert.equal(h2.storage.has(key(1)), false); assert.equal(h2.calls.navigation.length, 0);
  });

  test(`${extension}: account switch clears view and upload handles while retaining the former user's durable unknown request`, async () => {
    const h = harness(extension); h.storage.set(key(1), intent()); await h.show();
    h.controller.hide(); h.storage.set('token', 'account-b'); h.storage.set('userInfo', { id: 2, token: 'account-b' });
    h.page.__accessOptimistic = true; h.page.__accessActiveToken = 'account-b'; h.page.__accessUserID = 0;
    await h.show();
    assert.equal(h.page.data.assistantPrompt, ''); assert.equal(h.page.data.assistantAttachments.length, 0); assert.equal(h.page.data.assistantPendingState, 'none');
    assert.deepEqual(h.storage.get(key(1)), intent()); assert.equal(h.storage.has(key(2)), false);
    h.page.__accessOptimistic = false; h.page.__accessUserID = 2; await h.show();
    assert.equal(h.page.data.assistantPrompt, '');
  });

  test(`${extension}: storage read/write failure and malformed pending fail closed before a new POST`, async () => {
    const h = harness(extension); await h.show(); h.controller.input('正常需求'); h.failWrites(true);
    await h.controller.submit(); assert.equal(h.calls.create.length, 0); assert.match(h.page.data.assistantError, /保存/);
    const read = harness(extension); read.failReads(true); await read.show(); read.controller.input('不能绕过'); await read.controller.submit();
    assert.equal(read.calls.create.length, 0); assert.equal(read.page.data.assistantLocked, true);
    const malformed = harness(extension); malformed.storage.set(key(1), { version: 1, userID: 2, body: intent().body }); await malformed.show();
    await malformed.controller.submit(); assert.equal(malformed.calls.create.length, 0); assert.equal(malformed.page.data.assistantLocked, true);
  });

  test(`${extension}: confirmed rejection unlocks the same draft and next intentional submit gets a fresh request ID`, async () => {
    const h = harness(extension, { createRun: () => Promise.reject({ outcome: 'rejected', message: '当前任务数量已达上限' }) }); await h.show(); h.controller.input('需要保留的草稿');
    await h.controller.submit(); assert.equal(h.storage.has(key(1)), false); assert.equal(h.page.data.assistantLocked, false); assert.equal(h.page.data.assistantPrompt, '需要保留的草稿');
    await h.controller.submit(); assert.notEqual(h.calls.create[0].client_request_id, h.calls.create[1].client_request_id);
  });

  test(`${extension}: remove racing a completed upload deletes only its returned temporary object in the same account`, async () => {
    const uploaded = deferred(), h = harness(extension, { uploadAttachment: () => uploaded.promise }); await h.show();
    const file = h.file('photo.webp', 123, 'webp'), work = h.controller.appendFiles([file], 'image'); await tick();
    const localID = h.page.data.assistantAttachments[0].id;
    await h.controller.removeAttachment(localID); assert.equal(h.calls.upload[0].aborted, 1); assert.equal(h.page.data.assistantAttachments.length, 0);
    uploaded.resolve({ attachment_id: id('att', 9), file_size: 123, file_kind: 'image', file_name: file.name, status: 'ready' }); await work;
    assert.deepEqual(h.calls.remove, [id('att', 9)]);
    const stale = deferred(), other = harness(extension, { uploadAttachment: () => stale.promise }); await other.show();
    const staleWork = other.controller.appendFiles([other.file('other.png', 10)], 'image'); await tick();
    other.storage.set('token', 'account-b'); other.storage.set('userInfo', { id: 2, token: 'account-b' }); await other.show();
    stale.resolve({ attachment_id: id('att', 8), file_size: 10, file_kind: 'image', file_name: 'other.png', status: 'ready' }); await staleWork;
    assert.deepEqual(other.calls.remove, []); assert.equal(other.page.data.assistantAttachments.length, 0);
  });

  test(`${extension}: failed server removal is retryable, blocks submission, and never silently returns a deleting attachment to ready`, async () => {
    let attempts = 0;
    const h = harness(extension, { deleteAttachment: () => ++attempts === 1 ? Promise.reject({ message: '网络异常' }) : Promise.resolve({ deleted: true }) }); await h.show();
    await h.controller.appendFiles([h.file('brief.txt', 120)]); const localID = h.page.data.assistantAttachments[0].id;
    await h.controller.removeAttachment(localID); assert.equal(h.page.data.assistantAttachments[0].status, 'delete_error');
    h.controller.input('请生成方案'); await h.controller.submit(); assert.equal(h.calls.create.length, 0);
    await h.controller.retryAttachment(localID); assert.equal(h.page.data.assistantAttachments.length, 0); assert.equal(h.calls.remove.length, 2);
    await h.controller.submit(); assert.equal(h.calls.create.length, 1); assert.deepEqual(h.calls.create[0].attachment_ids, []);
  });

  test(`${extension}: uploaded inputs use returned public IDs and capability filtering preserves original order`, async () => {
    const h = harness(extension, { listModels: async () => ({ ...MODELS, default_model_code: 'text' }) }); await h.show();
    await h.controller.appendFiles([h.file('requirements.pdf', 120), h.file('note.md', 50)]);
    h.controller.input('按资料生成方案'); await h.controller.submit();
    assert.deepEqual(h.calls.create[0].attachment_ids, [id('att', 1), id('att', 2)]); assert.equal(h.calls.create[0].model_code, 'design');
    assert.equal(h.calls.create[0].conversation_id, ''); assert.equal(h.calls.create[0].source_artifact_id, '');
    const saved = h.storage.get(key(1)); assert.equal(JSON.stringify(saved).includes('/fixture/'), false); assert.equal(JSON.stringify(saved).includes('preview_url'), false);
  });

  test(`${extension}: removing a PDF restores the configured text default`, async () => {
    const h = harness(extension, { listModels: async () => ({ ...MODELS, default_model_code: 'text' }) });
    await h.show();
    await h.controller.appendFiles([h.file('plan.pdf', 120)]);
    await h.controller.removeAttachment(h.page.data.assistantAttachments[0].id);
    h.controller.input('写一段介绍'); await h.controller.submit();
    assert.equal(h.calls.create[0].model_code, 'text');
  });

  test(`${extension}: sending during startup gives feedback without an inactive retry link or a delayed submission`, async () => {
    const loading = deferred();
    const h = harness(extension, { listModels: () => loading.promise });
    await h.show(); h.controller.input('等我再次发送'); await h.controller.submit();
    assert.equal(h.page.data.assistantServiceError, '');
    assert.ok(h.calls.toasts[0].title.includes('准备'));
    loading.resolve(MODELS); await tick();
    assert.equal(h.calls.create.length, 0);
    await h.controller.submit();
    assert.equal(h.calls.create[0].prompt, '等我再次发送');
  });

  test(`${extension}: a service retry recovers an empty or failed catalog without submitting the draft`, async () => {
    const responses = [null, { models: [], default_model_code: '' }, MODELS];
    const h = harness(extension, { listModels: async () => {
      const value = responses.shift();
      if (!value) throw new Error('模型服务故障');
      return value;
    } });
    await h.show(); h.controller.input('保留需求');
    for (let i = 0; i < 2; i++) {
      await h.controller.submit();
      assert.ok(h.page.data.assistantServiceError);
      assert.ok(!JSON.stringify(h.calls.patches).includes('模型'));
      assert.equal(h.calls.create.length, 0);
      await h.controller.retryService();
    }
    assert.equal(h.page.data.assistantServiceError, '');
    assert.equal(h.page.data.assistantPrompt, '保留需求');
    assert.equal(h.calls.create.length, 0);
    await h.controller.submit();
    assert.equal(h.calls.create[0].model_code, 'design');
  });

  test(`${extension}: image names without a picker filename use the actual decoded image type`, async () => {
    const h = harness(extension); await h.show(); const selected = h.file('opaque-temp-file', 100, 'webp');
    await h.controller.appendFiles([{ tempFilePath: selected.path }], 'image');
    assert.match(h.calls.upload[0].input.fileName, /^参考图-local_\d+\.webp$/);
    assert.equal(h.page.data.assistantAttachments[0].status, 'ready');
    await h.controller.appendFiles([h.file('unsupported-image', 100, 'gif')], 'image');
    assert.equal(h.calls.upload.length, 1); assert.equal(h.page.data.assistantAttachments[1].status, 'upload_error');
  });

  test(`${extension}: preflight uses actual bytes, rejects unsupported and oversized files, and caps the prompt before POST`, async () => {
    const h = harness(extension); await h.show();
    await h.controller.appendFiles([h.file('too-big.pdf', (20 << 20) + 1), h.file('spreadsheet.xlsx', 1), h.file('empty.txt', 0)]);
    assert.equal(h.calls.upload.length, 0); assert.ok(h.page.data.assistantAttachments.every(item => item.status === 'upload_error'));
    for (const item of h.page.data.assistantAttachments.slice()) await h.controller.removeAttachment(item.id);
    h.controller.input('中'.repeat(2001)); await h.controller.submit(); assert.equal(h.calls.create.length, 0);
    h.controller.input('中'.repeat(2000)); await h.controller.submit(); assert.equal(h.calls.create.length, 1);
    assert.equal(h.limits.fileBytes, 40 * 1024 * 1024 - 16 * 1024);
  });

  test(`${extension}: metadata mismatch never becomes a submitted attachment and cleans its known temporary ID`, async () => {
    const h = harness(extension, { uploadAttachment: (_, result) => Promise.resolve({ ...result, file_size: result.file_size + 1 }) }); await h.show();
    await h.controller.appendFiles([h.file('input.txt', 33)]);
    assert.equal(h.page.data.assistantAttachments[0].status, 'upload_error'); assert.deepEqual(h.calls.remove, [id('att', 1)]);
    h.controller.input('分析资料'); await h.controller.submit(); assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: native exceptions never disclose local paths and cancelling a chooser is silent`, async () => {
    const h = harness(extension); await h.show();
    h.wx.getImageInfo = () => { throw new Error('EACCES /private/account-a/customer-secret.png'); };
    await h.controller.appendFiles([h.file('photo.png', 20)], 'image');
    const rendered = JSON.stringify(h.calls.patches);
    assert.equal(rendered.includes('/private/account-a'), false); assert.equal(rendered.includes('EACCES'), false);
    assert.match(h.page.data.assistantAttachments[0].error, /图片读取失败/);
    h.wx.showActionSheet = options => options.fail({ errMsg: 'showActionSheet:fail cancel /private/account-a' });
    const previous = h.page.data.assistantError; await h.controller.chooseAttachments();
    assert.equal(h.page.data.assistantError, previous);
  });

  test(`${extension}: hiding preserves draft and in-flight upload progress without a server cancel`, async () => {
    const uploaded = deferred(), h = harness(extension, { uploadAttachment: () => uploaded.promise }); await h.show(); h.controller.input('保留文本');
    const work = h.controller.appendFiles([h.file('plan.pdf', 20)]); await tick(); h.controller.hide();
    const patchCount = h.calls.patches.length; h.calls.upload[0].handler({ progress: 67 });
    uploaded.resolve({ attachment_id: id('att', 3), file_name: 'plan.pdf', file_size: 20, file_kind: 'pdf', status: 'ready' }); await work;
    assert.equal(h.calls.patches.length, patchCount); assert.equal(h.calls.upload[0].aborted, 0);
    await h.show(); assert.equal(h.page.data.assistantPrompt, '保留文本'); assert.equal(h.page.data.assistantAttachments[0].status, 'ready');
  });
}

for (const ext of ['ts','js']) {
  test(ext + ': home only sends independent public keywords after opt-in, keeps frozen keywords for retries and clears on navigation', async () => {
    const h = harness(ext, { createRun() { return h.calls.create.length === 1 ? Promise.reject({outcome:'unknown'}) : Promise.resolve(receipt()); } });
    await h.show();
    h.controller.input('帮我根据客户资料查一下行业动态');
    h.wx.showActionSheet = o => { assert.match(o.itemList[2], /联网/); o.success({tapIndex:2}); };
    h.wx.showModal = o => { assert.equal(o.editable, true); assert.doesNotMatch(JSON.stringify(o), /客户资料查/); o.success({confirm:true,content:'  乡村民宿动态  '}); };
    await h.controller.chooseAttachments();
    assert.equal(h.page.data.assistantWebQuery, '乡村民宿动态');
    await h.controller.submit();
    assert.equal(h.calls.create[0].web_query,'乡村民宿动态');
    const retry = harness(ext, {}, h.storage); await retry.show();
    assert.equal(retry.page.data.assistantWebQuery,'乡村民宿动态');
    await retry.controller.submit(); assert.deepEqual(retry.calls.create[0], h.calls.create[0]);
    retry.calls.navigation[0].success(); await tick();
    assert.equal(retry.page.data.assistantWebQuery,'');
  });
}

for(const ext of ['ts','js']) {
  test(ext + ': project launch is visible in composer, removable, and never carried to a different account', async () => {
    const h=harness(ext);const name='jdlg_agent_project_launch_v1';
    h.storage.set(name,{version:1,user_id:1,project_id:'project_123',project_name:'河畔项目'});
    await h.show();assert.equal(h.page.data.assistantProjectName,'河畔项目');
    h.controller.leaveProject();assert.equal(h.storage.has(name),false);
    h.controller.input('普通对话');await h.controller.submit();assert.equal(h.calls.create[0].project_id,undefined);
    const next=harness(ext);next.storage.set(name,{version:1,user_id:2,project_id:'project_123',project_name:'他人项目'});
    await next.show();assert.equal(next.page.data.assistantProjectName,'');
  });
}
