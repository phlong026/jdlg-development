'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { compileReader } = require('../scripts/compile-content-reader');

const root = path.resolve(__dirname, '../miniprogram');
const PREFIX = '/api/v1/miniprogram/agent';
const clone = value => value == null ? value : JSON.parse(JSON.stringify(value));
const identifier = (prefix, n) => prefix + '_' + n.toString(16).padStart(32, '0');
const MODELS = {
  models: [
    { model_code: 'a', display_name: '资料与设计', capabilities: ['text', 'image_input', 'pdf_input', 'function_call'] },
    { model_code: 'text_only', display_name: '文字助手', capabilities: ['text'] },
  ],
  default_model_code: 'a',
};
const tick = () => new Promise(resolve => setImmediate(resolve));
async function drain() { for (let i = 0; i < 4; i++) await tick(); }

// This harness executes the actual homepage, controller, request helpers,
// login component and both profile wrappers. Only the WeChat host, signing
// primitive (covered by auth-signer.test.js), unrelated home services and remote
// HTTP endpoints are replaced. No production credentials or network are used.
function harness({ extension = 'ts', token = '', storage: sharedStorage, models = MODELS, ledger, recorder } = {}) {
  const storage = sharedStorage || new Map();
  if (!sharedStorage && token) {
    storage.set('token', token);
    storage.set('userInfo', { id: token === 'account-b' ? 2 : 1, token, nickname: '', avatar: '' });
  }
  const calls = { requests: [], uploads: [], choosers: [], actions: [], navigation: [], toasts: [], logs: [], fs: [], gates: [], patches: [] };
  const files = new Map(), directories = new Set(), acceptedRuns = ledger || new Map();
  let definition, component, page, guard;
  let failWrites = false, autoProfile = true, autoModels = true, afterAuthentication = null;
  let nextAttachment = 0, nextRun = acceptedRuns.size;
  const signed = {
    generateRequestParams(value, body, signedPath, device) {
      return { token: value, 'token-signature': 'fixture-hmac', sin: 'fixture-sin', 'md5-signature': 'fixture-md5', pass: 'fixture-pass', tm: 'fixture-time', signature_path: signedPath, signature_body: JSON.stringify(body), device };
    },
    paramsToHeaders(value) { return { ...value }; },
  };
  function deliver(request, data, statusCode = 200, extra = {}) {
    request.settled = true;
    const response = { statusCode, data: { code: statusCode < 300 ? 0 : statusCode, data, ...extra } };
    request.options.success?.(response);
    request.options.complete?.(response);
  }
  const filesystem = {
    getFileInfo(options) {
      calls.fs.push({ method: 'getFileInfo', path: options.filePath });
      const file = files.get(options.filePath);
      if (!file) options.fail({ errMsg: 'fixture file not found' }); else options.success({ size: file.size });
    },
    mkdir(options) {
      calls.fs.push({ method: 'mkdir', path: options.dirPath });
      if (directories.has(options.dirPath)) { options.fail({ errMsg: 'exists' }); return; }
      directories.add(options.dirPath); options.success({});
    },
    copyFile(options) {
      calls.fs.push({ method: 'copyFile', path: options.destPath });
      const file = files.get(options.srcPath);
      if (!file) options.fail({ errMsg: 'fixture file missing' }); else { files.set(options.destPath, file); options.success({}); }
    },
    unlink(options) { calls.fs.push({ method: 'unlink', path: options.filePath }); files.delete(options.filePath); options.success({}); },
    rmdir(options) {
      calls.fs.push({ method: 'rmdir', path: options.dirPath }); directories.delete(options.dirPath);
      for (const key of files.keys()) if (key.startsWith(options.dirPath + '/')) files.delete(key);
      options.success({});
    },
  };
  const wx = {
    env: { USER_DATA_PATH: '/fixture-private-files' },
    getStorageSync(key) { return clone(storage.get(key)); },
    setStorageSync(key, value) { if (failWrites && key !== 'userInfo') throw new Error('fixture storage full'); storage.set(key, clone(value)); },
    removeStorageSync(key) { if (failWrites) throw new Error('fixture storage full'); storage.delete(key); },
    getFileSystemManager: () => filesystem,
    getSetting(options) { options.success({ authSetting: { 'scope.record': true } }); },
    authorize() { throw new Error('unexpected microphone prompt'); },
    getImageInfo(options) {
      const file = files.get(options.src);
      if (!file) options.fail({ errMsg: 'fixture image missing' }); else options.success({ type: file.type || 'png', width: 64, height: 64, path: options.src });
    },
    request(options) {
      const request = { options, path: options.url.replace('https://api.jiadilingguang.com', ''), settled: false, aborted: 0 };
      calls.requests.push(request);
      if (request.path === '/api/v1/miniprogram/profile' && autoProfile) queueMicrotask(() => {
        const requestToken = options.header && options.header.token;
        if (!requestToken) deliver(request, {}, 401);
        else deliver(request, { id: requestToken === 'account-b' ? 2 : 1, nickname: '', avatar: '', status: 1 });
      });
      else if (request.path === PREFIX + '/models' && autoModels) queueMicrotask(() => deliver(request, clone(models)));
      else if (request.path === '/api/v1/miniprogram/templates/featured') queueMicrotask(() => deliver(request, { groups: [] }));
      return { abort() { request.aborted++; options.fail?.({ errMsg: 'request:fail abort' }); } };
    },
    uploadFile(options) {
      const upload = { options, aborted: 0, progress: null };
      calls.uploads.push(upload);
      return { abort() { upload.aborted++; options.fail?.({ errMsg: 'upload:fail abort' }); }, onProgressUpdate(handler) { upload.progress = handler; } };
    },
    showActionSheet(options) { calls.actions.push(options); },
    chooseMedia(options) { calls.choosers.push({ kind: 'image', options }); },
    chooseMessageFile(options) { calls.choosers.push({ kind: 'file', options }); },
    navigateTo(options) { calls.navigation.push({ kind: 'navigateTo', options }); },
    redirectTo(options) { calls.navigation.push({ kind: 'redirectTo', options }); },
    navigateBack(options) { calls.navigation.push({ kind: 'navigateBack', options }); },
    switchTab(options) { calls.navigation.push({ kind: 'switchTab', options }); },
    showToast(options) { calls.toasts.push(clone(options)); },
    showModal(options) { calls.toasts.push({ title: options.title, content: options.content }); },
    hideShareMenu() {}, showShareMenu() {}, stopPullDownRefresh() {},
    getWindowInfo: () => ({ statusBarHeight: 20 }),
  };
  const mocks = {
    'utils/parameter': signed,
    'utils/asset': { resolveAssetPath: value => value, normalizeCosUrl: value => value },
    'utils/cloudImage': { prepareCloudImage: async value => value },
    'utils/homeAssets': { HOME_ASSETS: {} },
    'utils/costRegions': { cityOptionsMap: { 福建: ['福州'] } },
    'utils/reportNavigation': { discardReportLoginReturn() {}, resumeReportAfterLogin: () => false },
    'utils/perf': { getPageCache: () => null, prefetchImages: async () => {}, setPageCache() {} },
    'utils/enterpriseWechat': { DEFAULT_ENTERPRISE_SERVICE_PHONE: '', DEFAULT_ENTERPRISE_WECHAT_QRCODE: '', DEFAULT_CUSTOMER_SERVICE_CORP_ID: '', DEFAULT_CUSTOMER_SERVICE_URL: '' },
    'utils/phase3-api': { request: async () => ({ unread_count: 0 }) },
    'utils/deviceFingerprint': { getCachedDeviceFingerprint: () => 'fixture-device', generateDeviceFingerprint: async () => 'fixture-device', cacheDeviceFingerprint() {} },
  };
  const cache = new Map();
  const testConsole = Object.fromEntries(['log', 'info', 'warn', 'error', 'debug'].map(method => [method, (...values) => calls.logs.push({ method, values })]));
  function load(relative) {
    relative = relative.replace(/\\/g, '/').replace(/\.(js|ts)$/, '');
    if (Object.hasOwn(mocks, relative)) return mocks[relative];
    if (cache.has(relative)) return cache.get(relative).exports;
    const module = { exports: {} }; cache.set(relative, module);
    const business = relative === 'pages/index/index' || relative === 'utils/agent-home';
    const file = path.join(root, relative + (business ? '.' + extension : '.js'));
    let source = fs.readFileSync(file, 'utf8');
    if (business && extension === 'ts') source = compileReader(source, file);
    const context = {
      module, exports: module.exports, wx, console: testConsole, Promise, queueMicrotask, setTimeout, clearTimeout, Date, Map, Set, Uint8Array, ArrayBuffer,
      requirePlugin(name) { assert.equal(name, 'WechatSI'); return { getRecordRecognitionManager: () => recorder }; },
      getCurrentPages: () => page ? [page] : [],
      getApp: () => ({ globalData: {} }),
      Page(value) { definition = value; }, Component(value) { component = value; },
      require(name) {
        if (!name.startsWith('.')) throw new Error('unexpected nonlocal require: ' + name);
        return load(path.posix.normalize(path.posix.join(path.posix.dirname(relative), name)));
      },
    };
    vm.runInNewContext(source, context, { filename: file });
    return module.exports;
  }
  const profile = load('utils/profile-access');
  load('utils/profile-request-guard').install();
  load('components/login-guard/login-guard');
  load('pages/index/index');
  const wrapped = profile.wrapProfileAccess(definition);
  page = Object.assign({}, wrapped, {
    route: 'pages/index/index', data: clone(wrapped.data),
    setData(patch, done) { calls.patches.push(clone(patch)); Object.assign(this.data, clone(patch)); done?.call(this); },
    selectComponent: () => guard,
    getTabBar: () => ({ setCurrent() {} }),
  });
  guard = Object.assign({}, component.methods, {
    data: clone(component.data),
    setData(patch) { Object.assign(this.data, clone(patch)); },
    selectComponent: () => ({ data: { visible: false }, setData() {}, show() { throw new Error('Agent must not require avatar/nickname'); } }),
    triggerEvent(name, detail) {
      calls.gates.push({ name, detail: clone(detail) });
      if (name === 'authenticated') {
        page.onProfileAccessGranted({ detail });
        const callback = afterAuthentication; afterAuthentication = null; callback?.();
      }
      if (name === 'gated') page.onProfileAccessBlocked({ detail });
    },
  });
  const originalCheck = guard.check;
  guard.check = function(options) { calls.gates.push({ name: 'check', detail: clone(options) }); return originalCheck.call(this, options); };
  function allRequests(method, suffix) { return calls.requests.filter(call => String(call.options.method || 'GET') === method && call.path === PREFIX + suffix); }
  return {
    page, guard, wx, calls, storage, files, directories, acceptedRuns,
    limits: load('utils/agent-home').AGENT_HOME_LIMITS,
    async mount() { page.onLoad({}); page.onShow(); page.onReady(); await drain(); },
    async login(value = 'account-a') {
      storage.set('token', value); storage.set('userInfo', { id: value === 'account-b' ? 2 : 1, token: value, nickname: '', avatar: '' });
      await guard.repeatCheck(); await drain();
    },
    changeAccount(value) {
      if (!value) { storage.delete('token'); storage.delete('userInfo'); return; }
      storage.set('token', value); storage.set('userInfo', { id: value === 'account-b' ? 2 : 1, token: value, nickname: '', avatar: '' });
    },
    addFile(name, size = 1024, type) {
      const filePath = '/chosen/' + (files.size + 1) + '/' + name;
      files.set(filePath, { size, type });
      return { name, path: filePath, tempFilePath: filePath, size };
    },
    async pick(filesToSelect, kind = 'file', { hide = false } = {}) {
      void page.onAssistantAttach(); await drain();
      const action = calls.actions.at(-1); assert.ok(action, 'attachment action sheet opened');
      action.success({ tapIndex: kind === 'image' ? 0 : 1 }); await drain();
      const chooser = calls.choosers.at(-1); assert.ok(chooser, 'native chooser opened');
      if (hide) { page.onHide(); page.onShow(); }
      chooser.options.success({ tempFiles: filesToSelect }); chooser.options.complete?.({}); await drain();
    },
    uploadSuccess(upload = calls.uploads.at(-1), options = {}) {
      const file = files.get(upload.options.filePath) || { size: 1024 };
      const fileName = path.basename(upload.options.filePath), suffix = path.extname(fileName).toLowerCase();
      const fileKind = suffix === '.pdf' ? 'pdf' : /\.(txt|md)$/.test(suffix) ? 'text' : 'image';
      const data = { attachment_id: identifier('att', ++nextAttachment), file_name: fileName, file_size: file.size, status: 'ready', file_kind: fileKind,
        mime_type: fileKind === 'pdf' ? 'application/pdf' : fileKind === 'text' ? 'text/plain' : 'image/' + (suffix === '.jpg' ? 'jpeg' : suffix.slice(1)), preview_url: '', ...options };
      upload.responded = true;
      upload.options.success({ statusCode: 200, data: JSON.stringify({ code: 0, data }) });
      return data;
    },
    async finishUploads() {
      for (let round = 0; round < 6; round++) {
        const pending = calls.uploads.filter(upload => !upload.responded && !upload.aborted);
        if (!pending.length) break;
        for (const upload of pending) this.uploadSuccess(upload);
        await drain();
      }
    },
    requests: allRequests,
    createRequests: () => allRequests('POST', '/runs'),
    deleteRequests: () => calls.requests.filter(call => call.options.method === 'DELETE' && call.path.startsWith(PREFIX + '/attachments/')),
    reply: deliver,
    acceptCreate(request, { loseResponse = false } = {}) {
      const body = clone(request.options.data), key = request.options.header.token + ':' + body.client_request_id;
      let receipt = acceptedRuns.get(key);
      const reused = !!receipt;
      if (receipt) assert.deepEqual(receipt.body, body, 'idempotent request body must remain identical');
      else {
        receipt = { body, task_no: identifier('run', ++nextRun), conversation_id: identifier('conv', nextRun), status: 'queued', title: '已提交的方案' };
        acceptedRuns.set(key, receipt);
      }
      if (loseResponse) request.options.fail({ errMsg: 'fixture timeout PRIVATE_PROVIDER_PAYLOAD' });
      else deliver(request, { task_no: receipt.task_no, conversation_id: receipt.conversation_id, status: receipt.status, title: receipt.title, reused });
      return receipt;
    },
    failStorage(value = true) { failWrites = value; },
    holdProfile(value = true) { autoProfile = !value; },
    holdModels(value = true) { autoModels = !value; },
    afterAuthentication(callback) { afterAuthentication = callback; },
    async dispose() { page.onUnload(); await drain(); },
  };
}

function input(h, value) { h.page.onAssistantPromptInput({ detail: { value } }); }
function remove(h, id) { return h.page.onAssistantRemoveAttachment({ currentTarget: { dataset: { id } } }); }
function submit(h) { void h.page.onAssistantSubmit(); return drain(); }
function pendingEntries(h) { return [...h.storage].filter(([key]) => key.startsWith('jdlg_agent_') && key.includes('pending')); }

for (const extension of ['ts', 'js']) {
  test(`${extension}: card navigation waits for speech recognition and preserves the draft`, async () => {
    const recorder = { start() {}, stop() {} };
    const h = harness({ extension, recorder });
    await h.mount();
    try {
      const markup = fs.readFileSync(path.join(root, 'pages/index/index.wxml'), 'utf8');
      const links = [...markup.matchAll(/<view class="assistant-(?:entry-brand|shortcut)"[^>]*bindtap="(\w+)"[^>]*data-url="([^"]+)"/g)];
      assert.equal(links.length, 3);
      assert.deepEqual(links.map(link => link[2]), ['/pages/aigenerate/aigenerate?source=index', '/pages/aigenerate/aigenerate?source=index', '/pages/aitools/aitools']);
      const tap = ([, handler, url]) => h.page[handler]({ currentTarget: { dataset: { url } } });
      input(h, '两层别墅');
      await h.page.onAssistantVoiceTap();
      recorder.onStart();
      for (const stage of ['recording', 'transcribing']) {
        if (stage === 'transcribing') await h.page.onAssistantVoiceTap();
        assert.equal(h.page.data.assistantVoiceStage, stage);
        for (const link of links) tap(link);
        h.page.onAssistantHistoryTap();
        h.page.onAssistantResumeTask();
        await drain();
        assert.equal(h.calls.navigation.length, 0);
        assert.equal(h.calls.gates.length, 0);
        assert.match(h.calls.toasts.at(-1).title, /语音|转写/);
      }
      recorder.onStop({ result: '保留庭院' });
      assert.equal(h.page.data.assistantPrompt, '两层别墅\n保留庭院');
      tap(links[1]);
      assert.equal(h.calls.navigation[0].options.url, '/pages/aigenerate/aigenerate?source=index');
    } finally {
      await h.dispose();
    }
  });

  test(`${extension}: anonymous voice enters the real homepage input and login preserves the editable transcript`, async () => {
    const wxml = fs.readFileSync(path.join(root, 'pages/index/index.wxml'), 'utf8');
    assert.match(wxml, /<textarea[^>]*value="{{assistantPrompt}}"/);
    assert.match(wxml, /bindtap="onAssistantVoiceTap"/);
    const recorder = { started: 0, stopped: 0, start() { this.started++; }, stop() { this.stopped++; } };
    const h = harness({ extension, recorder }); await h.mount();
    assert.equal(recorder.started, 0);
    await h.page.onAssistantVoiceTap();
    assert.equal(recorder.started, 1);
    recorder.onStart(); await h.page.onAssistantVoiceTap();
    assert.equal(recorder.stopped, 1);
    recorder.onStop({ result: '语音：南侧增加半户外平台', tempFilePath: '/private-voice.mp3' });
    assert.equal(h.page.data.assistantPrompt, '语音：南侧增加半户外平台');
    assert.equal(h.createRequests().length, 0);
    await submit(h); await h.login();
    assert.equal(h.page.data.assistantPrompt, '语音：南侧增加半户外平台');
    assert.equal(h.createRequests().length, 0);
    assert.equal(h.calls.uploads.length, 0);
    assert.doesNotMatch(JSON.stringify(h.calls.patches), /private-voice/);
    input(h, h.page.data.assistantPrompt + '，保留木栏。');
    await submit(h);
    assert.equal(h.createRequests().length, 1);
    assert.equal(h.createRequests()[0].options.data.prompt, '语音：南侧增加半户外平台，保留木栏。');
    await h.dispose();
  });


  test(`${extension}: real homepage login upgrade preserves only the anonymous draft and never submits during login`, async () => {
    const h = harness({ extension }); await h.mount();
    input(h, '根据设计资料生成两层别墅效果图');
    assert.equal(h.calls.requests.filter(call => call.path.startsWith(PREFIX)).length, 0);
    await submit(h);
    assert.equal(h.guard.data.visible, true);
    const check = h.calls.gates.find(call => call.name === 'check');
    assert.equal(check.detail.accountOnly, true); assert.equal(check.detail.soft, true);
    h.guard.onDismiss(); await drain();
    assert.equal(h.page.data.assistantPrompt, '根据设计资料生成两层别墅效果图');
    assert.equal(h.createRequests().length, 0); assert.equal(h.calls.uploads.length, 0);
    const anonymousController = h.page._agentHome;
    await submit(h); await h.login();
    assert.notEqual(h.page._agentHome, anonymousController, 'real profile wrapper recreated the controller');
    assert.equal(h.page.data.assistantPrompt, '根据设计资料生成两层别墅效果图');
    assert.ok(!JSON.stringify(h.calls.patches).includes('资料与设计'));
    assert.equal(h.page.onAssistantModelChange, undefined);
    assert.equal(h.createRequests().length, 0, 'logging in does not automatically send a paid mutation');
    assert.equal(h.guard.data.completingProfile, false);
    await submit(h);
    assert.equal(h.createRequests().length, 1);
    const request = h.createRequests()[0];
    assert.equal(request.options.data.model_code, 'a');
    assert.equal(request.options.data.conversation_id, '');
    assert.equal(request.options.data.source_artifact_id, '');
    h.acceptCreate(request); await drain(); await h.dispose();
  });

  test(`${extension}: native image picker hide/show retains selection, infers a real suffix and submits ready IDs`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    const image = h.addFile('camera-without-extension', 2048, 'png');
    await h.pick([{ tempFilePath: image.tempFilePath, size: image.size, fileType: 'image' }], 'image', { hide: true });
    assert.equal(h.calls.uploads.length, 1);
    const upload = h.calls.uploads[0];
    assert.match(upload.options.filePath, /\.png$/i);
    assert.equal(upload.options.name, 'file');
    assert.deepEqual(clone(upload.options.formData), { purpose: 'user_input' });
    const receipt = h.uploadSuccess(upload); await drain();
    assert.equal(h.page.data.assistantAttachments.length, 1);
    assert.equal(h.page.data.assistantAttachments[0].attachmentId, receipt.attachment_id);
    assert.equal(h.page.data.assistantAttachments[0].status, 'ready');
    assert.equal(h.directories.size, 0, 'temporary upload directories are cleaned');
    input(h, '保留参考图的主体结构'); await submit(h);
    assert.equal(h.createRequests().length, 1);
    const body = clone(h.createRequests()[0].options.data);
    assert.deepEqual(body.attachment_ids, [receipt.attachment_id]);
    assert.equal(JSON.stringify(body).includes('/chosen/'), false);
    assert.equal(body.source_artifact_id, '');
    h.acceptCreate(h.createRequests()[0]); await drain(); await h.dispose();
  });

  test(`${extension}: removal aborts in-flight upload, ignores its late receipt and preserves a server-referenced attachment`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    await h.pick([h.addFile('设计需求.pdf')]);
    const upload = h.calls.uploads[0], localID = h.page.data.assistantAttachments[0].id;
    void remove(h, localID); await drain();
    assert.equal(upload.aborted, 1); assert.equal(h.page.data.assistantAttachments.length, 0);
    h.uploadSuccess(upload); await drain();
    assert.equal(h.page.data.assistantAttachments.length, 0);
    assert.equal(h.deleteRequests().length, 0, 'an unknown server orphan is not guessed or deleted under another identity');
    await h.pick([h.addFile('确认的需求.pdf')]);
    const ready = h.uploadSuccess(); await drain();
    const knownID = h.page.data.assistantAttachments[0].id;
    void remove(h, knownID); await drain();
    assert.equal(h.deleteRequests().length, 1);
    assert.equal(h.deleteRequests()[0].path, PREFIX + '/attachments/' + ready.attachment_id);
    h.reply(h.deleteRequests()[0], {}, 409, { msg: 'PRIVATE_DATABASE_ERROR' }); await drain();
    assert.equal(h.page.data.assistantAttachments.length, 1);
    assert.equal(h.page.data.assistantAttachments[0].status, 'delete_error');
    assert.equal(JSON.stringify(h.page.data).includes('PRIVATE_DATABASE_ERROR'), false);
    void remove(h, knownID); await drain();
    h.reply(h.deleteRequests()[1], { deleted: true }); await drain();
    assert.equal(h.page.data.assistantAttachments.length, 0);
    await h.dispose();
  });

  test(`${extension}: five slots include ongoing uploads and the safe total budget accepts its exact boundary`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    await h.pick(Array.from({ length: 5 }, (_, i) => h.addFile('资料' + i + '.txt')));
    assert.equal(h.page.data.assistantAttachments.length, 5);
    assert.ok(h.calls.uploads.length > 0 && h.calls.uploads.length <= 5);
    const chooserCount = h.calls.choosers.length, actionCount = h.calls.actions.length;
    void h.page.onAssistantAttach(); await drain();
    assert.equal(h.calls.choosers.length, chooserCount);
    assert.equal(h.calls.actions.length, actionCount);
    assert.equal(h.page.data.assistantAttachments.length, 5);
    await h.dispose();

    const edge = harness({ extension, token: 'account-a' }); await edge.mount();
    const max = 40 * 1024 * 1024 - 16 * 1024;
    await edge.pick([edge.addFile('第一份.pdf', 20 * 1024 * 1024), edge.addFile('第二份.pdf', max - 20 * 1024 * 1024)]);
    await edge.finishUploads();
    assert.equal(edge.calls.uploads.length, 2);
    await drain(); input(edge, '根据这两份资料生成方案'); await submit(edge);
    assert.equal(edge.createRequests().length, 1);
    assert.equal(edge.createRequests()[0].options.data.attachment_ids.length, 2);
    edge.acceptCreate(edge.createRequests()[0]); await drain(); await edge.dispose();

    const over = harness({ extension, token: 'account-a' }); await over.mount();
    await over.pick([over.addFile('第一份.pdf', 20 * 1024 * 1024), over.addFile('第二份.pdf', max - 20 * 1024 * 1024 + 1)]);
    assert.ok(over.calls.uploads.length < 2, 'a single byte over the local budget is rejected before a second upload');
    assert.equal(over.createRequests().length, 0);
    await over.dispose();
  });

  test(`${extension}: use the configured default automatically and match attachments without offering a picker`, async () => {
    const models = { ...MODELS, default_model_code: 'text_only' };
    const h = harness({ extension, token: 'account-a', models }); await h.mount();
    await h.pick([h.addFile('资料.pdf')]); h.uploadSuccess(); await drain();
    assert.ok(!JSON.stringify(h.calls.patches).includes('text_only'));
    input(h, '请概括需求'); await submit(h);
    assert.equal(h.createRequests().length, 1);
    assert.equal(h.createRequests()[0].options.data.model_code, 'a');
    h.acceptCreate(h.createRequests()[0]); await drain(); await h.dispose();

    const text = harness({ extension, token: 'account-a', models }); await text.mount();
    input(text, '总结一份建筑需求清单'); await submit(text);
    assert.equal(text.createRequests().length, 1);
    assert.equal(text.createRequests()[0].options.data.model_code, 'text_only');
    assert.deepEqual(clone(text.createRequests()[0].options.data.attachment_ids), []);
    text.acceptCreate(text.createRequests()[0]); await drain(); await text.dispose();

    const unsupported = harness({ extension, token: 'account-a', models: { models: [MODELS.models[1]], default_model_code: 'text_only' } });
    await unsupported.mount(); await unsupported.pick([unsupported.addFile('需要视觉的资料.pdf')]);
    unsupported.uploadSuccess(); await drain(); input(unsupported, '请分析PDF'); await submit(unsupported);
    assert.equal(unsupported.createRequests().length, 0);
    assert.ok(unsupported.page.data.assistantServiceError.includes('资料'));
    assert.ok(!JSON.stringify(unsupported.calls.patches).includes('模型'));
    assert.equal(unsupported.page.data.assistantAttachments.length, 1, 'changing catalog does not discard the uploaded input');
    await unsupported.dispose();
  });

  test(`${extension}: a rejected request never directs homepage users to choose a model`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    input(h, '请整理设计需求'); await submit(h);
    h.reply(h.createRequests()[0], {}, 400); await drain();
    assert.ok(h.page.data.assistantError.includes('资料'));
    assert.ok(!h.page.data.assistantError.includes('模型'));
    assert.equal(h.page.data.assistantPrompt, '请整理设计需求');
    await h.dispose();
  });

  test(`${extension}: unknown creation freezes one request through reload; a saved receipt retries navigation without another POST`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    await h.pick([h.addFile('原始需求.txt')]); h.uploadSuccess(); await drain();
    input(h, 'PRIVATE_DRAFT_只生成一个方案');
    void h.page.onAssistantSubmit(); void h.page.onAssistantSubmit(); await drain();
    assert.equal(h.createRequests().length, 1);
    const first = h.createRequests()[0], frozen = clone(first.options.data);
    const accepted = h.acceptCreate(first, { loseResponse: true }); await drain();
    assert.equal(h.page.data.assistantPendingState, 'unknown');
    assert.equal(h.page.data.assistantLocked, true);
    input(h, '不应替换已提交的需求');
    void remove(h, h.page.data.assistantAttachments[0].id); await drain();
    assert.equal(h.deleteRequests().length, 0);
    assert.equal(h.page.data.assistantPrompt, frozen.prompt);
    assert.equal(pendingEntries(h)[0][1].body.model_code, frozen.model_code);
    const saved = pendingEntries(h); assert.equal(saved.length, 1);
    assert.equal(JSON.stringify(saved).includes('account-a'), false, 'pending storage contains no session token');
    assert.equal(JSON.stringify(saved).includes('/chosen/'), false, 'pending storage contains no temporary file path');
    await h.dispose();

    const reopened = harness({ extension, storage: h.storage, ledger: h.acceptedRuns }); await reopened.mount();
    assert.equal(reopened.page.data.assistantPendingState, 'none', 'public homepage does not expose private pending data using an unverified cached identity');
    await submit(reopened);
    assert.equal(reopened.page.data.assistantPendingState, 'unknown');
    assert.equal(reopened.createRequests().length, 0, 'first server-verified action only restores the original request');
    await submit(reopened);
    assert.equal(reopened.createRequests().length, 1);
    assert.deepEqual(clone(reopened.createRequests()[0].options.data), frozen);
    const recovered = reopened.acceptCreate(reopened.createRequests()[0]); await drain();
    assert.equal(recovered.task_no, accepted.task_no);
    assert.equal(reopened.acceptedRuns.size, 1, 'the server ledger contains one paid task');
    const navigation = reopened.calls.navigation.at(-1);
    assert.ok(navigation.options.url.includes(accepted.task_no));
    assert.ok(navigation.options.url.includes(accepted.conversation_id));
    navigation.options.fail({ errMsg: 'fixture page stack full PRIVATE_NAV_ERROR' }); await drain();
    assert.equal(reopened.page.data.assistantPendingState, 'created');
    assert.equal(pendingEntries(reopened).length, 1);
    await submit(reopened);
    assert.equal(reopened.createRequests().length, 1, 'known receipt is never re-submitted');
    assert.equal(reopened.calls.navigation.length, 2);
    const retry = reopened.calls.navigation.at(-1);
    reopened.page.onHide(); retry.options.success({}); await drain();
    assert.equal(pendingEntries(reopened).length, 0, 'navigation success clears only the matching persisted intent');
    assert.equal(JSON.stringify(reopened.calls.logs).includes('PRIVATE_'), false);
    await reopened.dispose();
  });

  test(`${extension}: account A to logout to B cannot carry input or apply A's late creation receipt`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    input(h, 'PRIVATE_ACCOUNT_A_PROJECT'); await submit(h);
    const old = h.createRequests()[0]; assert.ok(old);
    h.page.onHide(); h.changeAccount(''); h.page.onShow(); await drain();
    assert.equal(h.page.data.assistantPrompt, '');
    h.page.onHide(); h.changeAccount('account-b'); h.page.onShow(); await drain();
    h.acceptCreate(old); await drain();
    assert.equal(h.page.data.assistantPrompt, '');
    assert.equal(h.page.data.assistantAttachments.length, 0);
    assert.equal(h.page.data.assistantPendingState, 'none');
    assert.equal(h.calls.navigation.length, 0);
    input(h, 'B账号的新项目'); await submit(h);
    assert.equal(h.createRequests().length, 2);
    assert.equal(h.createRequests()[1].options.header.token, 'account-b');
    assert.notEqual(h.createRequests()[1].options.data.client_request_id, old.options.data.client_request_id);
    assert.equal(JSON.stringify(h.calls.logs).includes('PRIVATE_ACCOUNT_A_PROJECT'), false);
    h.acceptCreate(h.createRequests()[1]); await drain(); await h.dispose();
  });

  test(`${extension}: late verified-profile and picker callbacks cannot authorize a previous account's selection`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    input(h, 'PRIVATE_ACCOUNT_A_SELECTION');
    h.holdProfile();
    void h.page.onAssistantAttach(); await drain();
    const profileRequest = h.calls.requests.filter(call => call.path === '/api/v1/miniprogram/profile' && !call.settled).at(-1);
    assert.ok(profileRequest, 'a real server profile check precedes the account action');
    h.page.onHide(); h.changeAccount('account-b'); h.page.onShow(); await drain();
    h.reply(profileRequest, { id: 1, nickname: '', avatar: '' }); await drain();
    assert.equal(h.page.data.assistantPrompt, '');
    assert.equal(h.calls.actions.length, 0);
    assert.equal(h.calls.choosers.length, 0);
    assert.equal(h.calls.uploads.length, 0);
    await h.dispose();

    const picker = harness({ extension, token: 'account-a' }); await picker.mount();
    const oldFile = picker.addFile('A的私有资料.pdf');
    void picker.page.onAssistantAttach(); await drain();
    picker.calls.actions.at(-1).success({ tapIndex: 1 }); await drain();
    const oldChooser = picker.calls.choosers.at(-1); assert.ok(oldChooser);
    picker.page.onHide(); picker.changeAccount('account-b'); picker.page.onShow(); await drain();
    oldChooser.options.success({ tempFiles: [oldFile] }); oldChooser.options.complete?.({}); await drain();
    assert.equal(picker.page.data.assistantAttachments.length, 0);
    assert.equal(picker.calls.uploads.length, 0);
    await picker.dispose();
  });

  test(`${extension}: old upload progress and success cannot overwrite a new account's attachment`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    await h.pick([h.addFile('A的私有资料.pdf')]);
    const oldUpload = h.calls.uploads[0];
    h.page.onHide(); h.changeAccount('account-b'); h.page.onShow(); await drain();
    await h.pick([h.addFile('B的资料.pdf')]);
    const newUpload = h.calls.uploads.at(-1);
    assert.notEqual(newUpload, oldUpload);
    oldUpload.progress?.({ progress: 100, totalBytesSent: 1024, totalBytesExpectedToSend: 1024 });
    h.uploadSuccess(oldUpload); await drain();
    assert.equal(h.page.data.assistantAttachments.length, 1);
    assert.equal(h.page.data.assistantAttachments[0].name, 'B的资料.pdf');
    assert.notEqual(h.page.data.assistantAttachments[0].status, 'ready');
    assert.equal(h.deleteRequests().length, 0, 'old-account data is never deleted with the new token');
    const newReceipt = h.uploadSuccess(newUpload); await drain();
    assert.equal(h.page.data.assistantAttachments[0].attachmentId, newReceipt.attachment_id);
    assert.equal(newUpload.options.header.token, 'account-b');
    await h.dispose();
  });

  test(`${extension}: account change after authenticated event but before guard continuation cannot submit the previous draft`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    input(h, 'PRIVATE_ACCOUNT_A_DRAFT_AT_AUTH_BOUNDARY');
    h.afterAuthentication(() => h.changeAccount('account-b'));
    await submit(h);
    assert.equal(h.createRequests().length, 0, 'the verified account and the action owner must remain the same across the await');
    assert.equal(h.calls.uploads.length, 0);
    h.page.onHide(); h.page.onShow(); await drain();
    assert.equal(h.page.data.assistantPrompt, '');
    assert.equal(JSON.stringify(h.calls.logs).includes('PRIVATE_ACCOUNT_A_DRAFT_AT_AUTH_BOUNDARY'), false);
    await h.dispose();
  });

  test(`${extension}: delayed account A catalog cannot resume its submit using account B's unsubmitted draft`, async () => {
    const h = harness({ extension, token: 'account-a' }); h.holdModels(); await h.mount();
    input(h, 'PRIVATE_ACCOUNT_A_BEFORE_SLOW_CATALOG');
    const oldSubmit = h.page.onAssistantSubmit(); await drain();
    const oldCatalog = h.requests('GET', '/models').filter(call => call.options.header.token === 'account-a');
    assert.ok(oldCatalog.length > 0, 'account A activation is waiting on the real model API');
    assert.equal(h.createRequests().length, 0);
    const controller = h.page._agentHome;
    h.page.onHide(); h.page.onShow(); await drain();
    assert.equal(h.page._agentHome, controller, 'native hide/show preserves the controller');
    h.changeAccount('account-b'); await h.guard.repeatCheck(); await drain();
    assert.equal(h.page._agentHome, controller, 'the optimistic-to-verified account upgrade occurs in the same controller');
    const newCatalog = h.requests('GET', '/models').filter(call => call.options.header.token === 'account-b');
    assert.ok(newCatalog.length > 0);
    for (const call of newCatalog) h.reply(call, clone(MODELS));
    await drain();
    input(h, 'PRIVATE_ACCOUNT_B_DRAFT_HAS_NOT_BEEN_SUBMITTED');
    for (const call of oldCatalog) h.reply(call, clone(MODELS));
    await drain();
    assert.equal(h.createRequests().length, 0, 'an old activation must not return the new global account after catalog loading');
    await oldSubmit;
    assert.equal(h.page.data.assistantPrompt, 'PRIVATE_ACCOUNT_B_DRAFT_HAS_NOT_BEEN_SUBMITTED');
    assert.equal(h.page.data.assistantPendingState, 'none');
    assert.equal(JSON.stringify(h.calls.logs).includes('PRIVATE_'), false);
    await h.dispose();
  });

  test(`${extension}: failed durable intent write prevents submission and provider failures never appear in UI or logs`, async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    input(h, 'PRIVATE_INPUT_请生成方案'); h.failStorage(); await submit(h);
    assert.equal(h.createRequests().length, 0);
    assert.equal(h.page.data.assistantPrompt, 'PRIVATE_INPUT_请生成方案');
    h.failStorage(false); await submit(h);
    assert.equal(h.createRequests().length, 1);
    h.reply(h.createRequests()[0], {}, 503, { msg: 'PRIVATE_PROVIDER_TRACE api_key=fixture-not-a-key', code: 503 }); await drain();
    assert.equal(h.page.data.assistantPendingState, 'unknown');
    assert.equal(JSON.stringify(h.page.data).includes('PRIVATE_PROVIDER_TRACE'), false);
    assert.equal(JSON.stringify(h.calls.toasts).includes('PRIVATE_PROVIDER_TRACE'), false);
    assert.equal(JSON.stringify(h.calls.logs).includes('PRIVATE_'), false);
    await h.dispose();
  });
}

for (const extension of ['ts', 'js']) {
  test(extension + ': signed recent-task lookup resumes its original run after verification without waiting for a model', async t => {
    const h = harness({ extension, token: 'account-a' });
    t.after(() => h.dispose());
    h.holdModels(); await h.mount();
    const [request] = h.requests('GET', '/conversations?limit=8');
    assert.equal(request.options.header.token, 'account-a');
    const item = { conversation_id: identifier('conv', 88), last_run_task_no: identifier('run', 89),
      title: 'PRIVATE_CUSTOMER_NAME', last_run_status: 'completed', task_state: 'waiting', design_completed: 5, design_total: 27 };
    h.reply(request, { items: [item], has_more: false, next_cursor: '' }); await drain();
    assert.equal(h.page.data.assistantRecentTask.status_label, '待确认');
    assert.doesNotMatch(JSON.stringify(h.page.data), /PRIVATE_CUSTOMER_NAME/);
    assert.equal(h.calls.gates.length, 0);
    void h.page.onAssistantResumeTask(); void h.page.onAssistantResumeTask(); await drain();
    assert.equal(h.calls.navigation.length, 1);
    assert.equal(h.calls.navigation[0].options.url, '/pages/agentdetail/agentdetail?conversation_id=' + item.conversation_id + '&task_no=' + item.last_run_task_no);
    assert.equal(h.createRequests().length, 0);
    assert.equal(h.requests('GET', '/conversations?limit=8').length, 1);
  });
}

for (const extension of ['ts', 'js']) {
  test(extension + ': 首页附件与联网原生选项统一棕色，取消不会提交', async t => {
    const h = harness({ extension, token: 'account-a' });
    t.after(() => h.dispose());
    await h.mount();
    let modal;
    h.wx.showModal = options => { modal = options; options.success({ confirm: false }); };
    const work = h.page.onAssistantAttach();
    await drain();
    const options = h.calls.actions.at(-1);
    options.success({ tapIndex: 2 });
    await work;
    assert.equal(options.itemColor, '#744125');
    assert.equal(modal.confirmColor, '#744125');
    assert.equal(modal.cancelColor, '#744125');
    assert.equal(h.page.data.assistantWebQuery, '');
    assert.equal(h.createRequests().length, 0);
  });
  test(extension + ': select PDF page 2 explicitly, then submit exactly one image and no PDF', async t => {
    const h = harness({ extension, token: 'account-a' });
    t.after(() => h.dispose());
    await h.mount();
    await h.pick([h.addFile('原始图纸.pdf')]); const original = h.uploadSuccess(); await drain();
    const event = { currentTarget: { dataset: { id: h.page.data.assistantAttachments[0].id } } };
    const action = () => h.page.onAssistantPDFPage(event);
    const requests = () => h.calls.requests.filter(r => r.options.method === 'POST' && r.path.startsWith(PREFIX + '/attachments/pdf-page'));
    assert.equal(requests().length, 0);
    let pdfOptions;
    h.wx.showModal = opts => { pdfOptions = opts; opts.success({ confirm: false }); }; await action();
    assert.equal(pdfOptions.confirmColor, '#744125');
    assert.equal(pdfOptions.cancelColor, '#744125');
    h.wx.showModal = opts => opts.success({ confirm: true, content: '0' }); await action();
    assert.equal(requests().length, 0);
    h.wx.showModal = opts => opts.success({ confirm: true, content: '2' }); const work = action(); await drain();
    assert.equal(requests().length, 1);
    const req = requests()[0];
    const signed = JSON.parse(req.options.header.signature_body);
    const selection = require('node:crypto').createHash('sha256').update(original.attachment_id + ':2:' + signed.client_request_id).digest('hex');
    assert.equal(req.options.header.signature_path, PREFIX + '/attachments/pdf-page?selection=' + selection);
    assert.equal(req.path, req.options.header.signature_path);
    assert.match(signed.client_request_id, /^agent_/);
    assert.deepEqual(signed, { attachment_id: original.attachment_id, page: 2, client_request_id: signed.client_request_id });
    const image = { attachment_id: identifier('att', 88), file_name: '图纸第2页.png', mime_type: 'image/png', file_kind: 'image', file_size: 100, status: 'ready', preview_url: 'https://media.example/test-preview' };
    h.reply(req, image); await work;
    assert.equal(h.page.data.assistantAttachments.length, 1);
    assert.equal(h.page.data.assistantAttachments[0].kind, 'image');
    let preview;
    h.wx.previewImage = options => { preview = options.current; };
    h.page.onAssistantPreviewPDFPage(event); assert.equal(preview, image.preview_url);
    assert.equal(h.createRequests().length, 0);
    input(h, '请用这张参考图生图'); await submit(h);
    assert.deepEqual(clone(h.createRequests()[0].options.data.attachment_ids), [image.attachment_id]);
    assert.doesNotMatch(JSON.stringify(pendingEntries(h)), /test-preview/);
    h.acceptCreate(h.createRequests()[0]); await drain();
  });

  test(extension + ': PDF selection remains reversible after errors, cancellation and late replies', async () => {
    const h = harness({ extension, token: 'account-a' }); await h.mount();
    await h.pick([h.addFile('备用图纸.pdf')]); const original = h.uploadSuccess(); await drain();
    const event = { currentTarget: { dataset: { id: h.page.data.assistantAttachments[0].id } } };
    const action = () => h.page.onAssistantPDFPage(event);
    const requests = () => h.calls.requests.filter(r => r.options.method === 'POST' && r.path.startsWith(PREFIX + '/attachments/pdf-page'));
    h.wx.showModal = opts => opts.success({ confirm: true, content: '2' });
    const failed = action(); await drain(); h.reply(requests()[0], {}, 503); await failed;
    assert.equal(h.page.data.assistantAttachments[0].attachmentId, original.attachment_id);
    const cancelled = action(); await drain();
    assert.equal(requests()[0].options.data.client_request_id, requests()[1].options.data.client_request_id);
    await action();
    const output = { attachment_id: identifier('att', 70), file_name: '图纸第2页.png', mime_type: 'image/png', file_kind: 'image', file_size: 100, status: 'ready' };
    h.reply(requests()[1], output); await cancelled;
    assert.equal(h.page.data.assistantAttachments[0].attachmentId, original.attachment_id);
    assert.equal(h.deleteRequests()[0].path, PREFIX + '/attachments/' + output.attachment_id);
    const selected = action(); await drain(); h.reply(requests()[2], { ...output, attachment_id: identifier('att', 71) }); await selected;
    await action();
    input(h, '只发送原 PDF'); await submit(h);
    assert.deepEqual(clone(h.createRequests()[0].options.data.attachment_ids), [original.attachment_id]);
    h.acceptCreate(h.createRequests()[0]); await drain(); await h.dispose();
  });
}

test('PDF picker and preview use the attachment slot and reserve the action label in both stylesheets', () => {
  const source = ext => fs.readFileSync(path.join(root, 'pages/index/index.' + ext), 'utf8');
  assert.match(source('wxml'), /item.pdfAction \? 'assistant-attachment-with-page'/);
  assert.match(source('wxml'), /catchtap="onAssistantPDFPage" data-id="{{item.id}}"/);
  assert.match(source('wxml'), /catchtap="onAssistantPreviewPDFPage" data-id="{{item.id}}"/);
  for (const ext of ['scss', 'wxss']) assert.match(source(ext), /\.assistant-attachment-with-page\s*\{\s*max-width: 460rpx;/);
});
