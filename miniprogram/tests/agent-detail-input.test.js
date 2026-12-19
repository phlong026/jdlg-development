'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram/utils');
const conversationId = 'conv_' + '1'.repeat(32);
const tick = () => new Promise(resolve => setImmediate(resolve));
const plain = value => JSON.parse(JSON.stringify(value));

function harness() {
  const h = { current: true, state: {}, files: [], uploads: [], errors: [], speech: [], starts: 0, stops: 0, settings: 0 };
  h.recorder = { start() { h.starts++; this.onStart(); }, stop() { h.stops++; } };
  h.wx = {
    getStorageSync(key) {
      if (key === 'token') return 'session';
      if (key === 'userInfo') return { token: 'session', id: 1 };
      throw Error('detail input must not restore new-conversation state');
    },
    getSetting: opts => opts.success({ authSetting: { 'scope.record': true } }),
    authorize: opts => opts.success({}), openSetting: () => h.settings++,
    chooseMessageFile(opts) { h.pick = opts; opts.success({ tempFiles: [{ path: '/tmp/pdf', name: '私宅平面图.pdf', size: 128 }] }); },
    chooseMedia(opts) { h.pick = opts; opts.success({ tempFiles: [{ tempFilePath: '/tmp/photo', size: 128 }] }); },
    getImageInfo: opts => opts.success({ type: 'jpeg' }),
  };
  h.api = {
    uploadAttachment(input) {
      h.uploads.push(plain(input));
      const data = { attachment_id: 'att_' + '2'.repeat(32), file_name: input.fileName, status: 'ready', file_size: 128,
        file_kind: input.fileName.endsWith('.pdf') ? 'pdf' : 'image', preview_url: 'not-for-drafts' };
      if (h.upload) return h.upload(data);
      return { promise: Promise.resolve(data) };
    },
    createRun() { assert.fail('the composer must never send user content automatically'); },
    listModels() { assert.fail('the conversation page owns its model selection'); },
  };
  const modules = { './agent-api': h.api };
  function load(name) {
    const source = fs.readFileSync(path.join(root, name + '.js'), 'utf8');
    const module = { exports: {} };
    vm.runInNewContext(source, { module, wx: h.wx, setTimeout, clearTimeout, require: key => modules[key],
      requirePlugin: () => ({ getRecordRecognitionManager: () => h.recorder }) }, { filename: name + '.js' });
    modules['./' + name] = module.exports;
    return module.exports;
  }
  load('wechat-voice'); load('agent-home');
  const { createDetailInput } = load('agent-detail-input');
  h.make = () => createDetailInput({ isCurrent: () => h.current, conversationId, selectedFiles: () => h.files,
    onAttachment: file => h.files.push(plain(file)), onError: reason => h.errors.push(reason),
    onVoice: text => h.speech.push(text), onState: patch => Object.assign(h.state, plain(patch)) });
  h.input = h.make();
  return h;
}

test('detail uploads a PDF or a native camera photo to the same conversation without starting a run', async () => {
  const h = harness();
  h.files.push({ file_size: 100 });
  await h.input.choose('file');
  assert.equal(h.pick.count, 4);
  assert.deepEqual(h.uploads[0], { filePath: '/tmp/pdf', fileName: '私宅平面图.pdf', conversationId });
  assert.deepEqual(h.files[1], { attachment_id: 'att_' + '2'.repeat(32), file_name: '私宅平面图.pdf', file_size: 128, file_kind: 'pdf' });
  await h.input.choose('image');
  assert.equal(h.pick.count, 3);
  assert.deepEqual(plain(h.pick.sourceType), ['album', 'camera']);
  assert.match(h.uploads[1].fileName, /\.jpg$/);
  assert.equal(h.uploads[1].conversationId, conversationId);
  assert.equal(h.files[2].file_kind, 'image');
  assert.equal(h.state.uploading, false);
  assert.deepEqual(h.errors, []);
});

test('the attachment limit includes previous turns and prior uploads, unsupported photos never reach upload', async () => {
  const h = harness();
  h.files.push(...Array(5).fill({ file_size: 1 }));
  await h.input.choose('file');
  assert.equal(h.pick, undefined);
  assert.match(h.errors.pop(), /5/);
  h.files.splice(0, 5, { file_size: 40 * 1024 * 1024 - 64 });
  await h.input.choose('file');
  assert.match(h.errors.pop(), /40/);
  h.files.length = 0;
  h.wx.getImageInfo = opts => opts.success({ type: 'gif' });
  await h.input.choose('image');
  assert.match(h.errors.pop(), /JPG/);
  assert.equal(h.uploads.length, 0);
});

test('picker dismissal is silent, upload failures are recoverable, malformed responses are never attached', async () => {
  const h = harness();
  h.wx.showActionSheet = opts => opts.fail({ errMsg: 'showActionSheet:fail cancel' });
  await h.input.choose();
  assert.equal(h.errors.length, 0);
  h.upload = () => ({ promise: Promise.reject(new Error('网络繁忙')) });
  await h.input.choose('image');
  assert.equal(h.errors.pop(), '网络繁忙');
  h.upload = data => ({ promise: Promise.resolve({ ...data, file_kind: 'unknown' }) });
  await h.input.choose('image');
  assert.match(h.errors.pop(), /上传/);
  assert.equal(h.files.length, 0);
  assert.equal(h.state.uploading, false);
});

test('cancelling uploads or unloading ignores late results and prevents overlapping voice and file selection', async () => {
  const h = harness();
  let finish, aborts = 0;
  h.upload = data => ({ promise: new Promise(resolve => { finish = () => resolve(data); }), abort() { aborts++; } });
  const action = h.input.choose('file');
  await tick();
  assert.equal(h.state.uploading, true);
  await h.input.choose('file'); await h.input.voice();
  assert.equal(h.starts, 0); assert.equal(h.uploads.length, 1);
  h.input.cancel(); finish(); await action;
  assert.equal(aborts, 1); assert.equal(h.state.uploading, false);
  const next = h.input.choose('file');
  await tick();
  const state = { ...h.state };
  h.current = false; h.input.destroy(); finish(); await next;
  assert.equal(aborts, 2);
  assert.deepEqual(h.state, state);
  assert.deepEqual(h.files, []); assert.deepEqual(h.errors, []);
});

test('only a final voice result reaches the draft, each recording is independent, and a late result cannot overwrite a newer page', async () => {
  const h = harness();
  await h.input.voice();
  assert.equal(h.state.voiceStage, 'recording');
  await h.input.choose('file');
  assert.equal(h.uploads.length, 0);
  h.recorder.onRecognize({ result: '中间结果' });
  await h.input.voice();
  assert.equal(h.state.voiceStage, 'transcribing');
  assert.deepEqual(h.speech, []);
  h.recorder.onStop({ result: ' 帮我写封信 ' });
  assert.deepEqual(h.speech, ['帮我写封信']);
  await h.input.voice();
  h.recorder.onStop({ result: '换个语气' });
  assert.equal(h.state.voiceStage, 'idle');
  assert.deepEqual(h.speech, ['帮我写封信', '换个语气']);
  await h.input.voice();
  h.input.destroy();
  const replacement = h.make();
  await replacement.voice();
  assert.match(h.errors.pop(), /麦克风正在使用/);
  h.recorder.onStop({ result: '旧会话' });
  await replacement.voice();
  h.recorder.onStop({ result: '新会话' });
  assert.deepEqual(h.speech, ['帮我写封信', '换个语气', '新会话']);
});

test('microphone permission denial has a settings action, stale authorizations never start the microphone', async () => {
  const h = harness();
  h.wx.getSetting = opts => opts.success({ authSetting: { 'scope.record': false } });
  await h.input.voice();
  assert.equal(h.state.voiceNeedsSettings, true);
  assert.match(h.errors.pop(), /未授权/);
  h.input.openVoiceSettings(); assert.equal(h.settings, 1);
  let permission;
  h.wx.getSetting = opts => { permission = opts; };
  const recording = h.input.voice();
  h.input.destroy();
  permission.success({ authSetting: { 'scope.record': true } });
  await recording;
  assert.equal(h.starts, 0);
});

test('a reply for a different file size or content kind cannot be applied to the active draft', async () => {
  const h = harness();
  for (const mismatch of [{ file_size: 240 }, { file_kind: 'pdf' }]) {
    h.upload = data => ({ promise: Promise.resolve({ ...data, ...mismatch }) });
    await h.input.choose('image');
    assert.match(h.errors.pop() || '', /上传/);
  }
  assert.deepEqual(h.files, []);
});

test('a native picker result returning after a task change cannot start an upload', async () => {
  const h = harness();
  let pending;
  h.wx.chooseMedia = opts => { pending = opts; };
  const action = h.input.choose('image');
  h.current = false;
  pending.success({ tempFiles: [{ tempFilePath: '/tmp/stale.jpg', size: 128 }] });
  await action;
  assert.deepEqual(h.uploads, []);
  assert.deepEqual(h.errors, []);
});
