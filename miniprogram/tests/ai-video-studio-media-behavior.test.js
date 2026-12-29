'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');

const rules = require('../miniprogram/utils/ai-video-studio');
const { wrapProfileAccess } = require('../miniprogram/utils/profile-access');

function tick() { return new Promise(resolve => setImmediate(resolve)); }
function deferred() { let resolve, reject; const promise = new Promise((yes, no) => { resolve = yes; reject = no; }); return { promise, resolve, reject }; }

function loadPage(relativePath, api, wx) {
  const pagePath = require.resolve('../miniprogram/pages/aivideostudio/' + relativePath);
  const apiPath = require.resolve('../miniprogram/utils/ai-video-studio-api');
  const previousPage = global.Page;
  const previousWx = global.wx;
  const previousApi = require.cache[apiPath];
  let definition;
  require.cache[apiPath] = { id: apiPath, filename: apiPath, loaded: true, exports: api };
  delete require.cache[pagePath];
  global.Page = value => { definition = value; };
  global.wx = wx;
  require(pagePath);
  global.Page = previousPage;
  global.wx = previousWx;
  if (previousApi) require.cache[apiPath] = previousApi; else delete require.cache[apiPath];
  delete require.cache[pagePath];
  return definition;
}

function mount(definition, data, wx) {
  const page = Object.assign({}, definition);
  page.data = JSON.parse(JSON.stringify(Object.assign({}, definition.data, data || {})));
  page.setData = patch => Object.assign(page.data, patch);
  page._token = 'token';
  page._unloaded = false;
  page.current = page.current || (() => true);
  global.wx = wx;
  return page;
}

function audioContext() {
  const handlers = {};
  return {
    src: '', played: 0, paused: 0, destroyed: 0,
    play() { this.played += 1; }, pause() { this.paused += 1; }, destroy() { this.destroyed += 1; },
    onPlay(handler) { handlers.play = handler; }, onPause(handler) { handlers.pause = handler; },
    onEnded(handler) { handlers.ended = handler; }, onError(handler) { handlers.error = handler; },
    emit(name, value) { if (handlers[name]) handlers[name](value); },
  };
}

test.afterEach(() => { delete global.wx; });

test('reference input rejects an overlong purpose and the provider-visible merged prompt', () => {
  const base = {
    mode: 'reference', reference_prompt: '庭院镜头', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1,
    references: [{ media_id: 'image-1', media_type: 'image', duration: 0, purpose: '建筑材质', position: 1 }],
  };
  assert.equal(rules.validateCreation({ ...base, references: [{ ...base.references[0], purpose: '用'.repeat(121) }] }).code, 'reference_purpose_length');
  assert.equal(rules.validateCreation({ ...base, reference_prompt: '景'.repeat(6990) }).code, 'reference_prompt_total_length');
});

test('frame selection opens the device picker and uploads without opening my materials', async () => {
  const uploads = [], toasts = [];
  const api = {
    uploadMedia: (path, _progress, options) => {
      uploads.push({ path, options });
      return { promise: Promise.resolve({ media_id: 'image-1', media_type: 'image', url: 'https://example.com/image.jpg' }), cancel() {} };
    },
  };
  const wx = {
    getStorageSync: () => 'token', showToast: value => toasts.push(value),
    showActionSheet() { throw new Error('图片不应打开来源菜单'); },
    chooseMedia: options => {
      assert.deepEqual(options.sourceType, ['album']);
      options.success({ tempFiles: [{ tempFilePath: '/album.jpg', size: 1024 }] });
    },
    chooseMessageFile() { throw new Error('不应读取微信文件'); },
  };
  const definition = loadPage('generate', api, wx);
  const page = mount(definition, { first_frame_media_id: '', last_frame_media_id: '', firstFrame: {}, lastFrame: {} }, wx);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  await tick();
  assert.deepEqual(uploads, [{ path: '/album.jpg', options: { type: 'image', name: undefined } }]);
  assert.equal(page.data.first_frame_media_id, 'image-1');
  page.applyMaterial('first_frame', { media_id: 'video-1', media_type: 'video', url: 'https://example.com/video.mp4' });
  assert.equal(page.data.first_frame_media_id, 'image-1');
  assert.match(toasts.at(-1).title, /图片/);
});

test('reference image uploads from the album while video and audio pickers remain available', async () => {
  const picked = [], uploaded = [];
  const api = {
    uploadMedia: (path, _progress, options) => {
      uploaded.push({ path, type: options.type });
      return { promise: Promise.resolve({ media_id: options.type + '-1', media_type: options.type, duration_seconds: options.type === 'image' ? 0 : 5 }), cancel() {} };
    },
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet: options => options.success({ tapIndex: 1 }),
    chooseMedia: options => {
      picked.push(options.mediaType[0] + '-' + options.sourceType.join(','));
      options.success({ tempFiles: [{ tempFilePath: '/' + options.mediaType[0], size: 1024 }] });
    },
    chooseMessageFile: options => { picked.push('wechat-' + options.extension[0]); options.success({ tempFiles: [{ path: '/wechat.jpg', name: 'wechat.jpg', size: 1024 }] }); },
  };
  const page = mount(loadPage('generate', api, wx), { activeTab: 'reference', mode: 'reference', references: [] }, wx);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'reference', type: 'image' } } });
  await tick();
  assert.equal(page.data.references[0].media_id, 'image-1');
  page.chooseMaterial({ currentTarget: { dataset: { target: 'reference', type: 'video' } } });
  await tick();
  page.chooseMaterial({ currentTarget: { dataset: { target: 'reference', type: 'audio' } } });
  await tick();
  assert.deepEqual(picked, ['image-album', 'wechat-mp4', 'wechat-mp3']);
  assert.deepEqual(uploaded.map(item => item.type), ['image', 'video', 'audio']);
});

test('the reference material menu lists only service-enabled types with remaining quota', () => {
  const menus = [], routed = [];
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet(options) { menus.push(options); },
  };
  const page = mount(loadPage('generate', {}, wx), {
    activeTab: 'reference', capabilities: { image_upload_enabled: true, media_upload_enabled: true },
    referenceRemaining: { image: 0, video: 2, audio: 0 },
  }, wx);
  page.chooseMaterial = event => routed.push(event.currentTarget.dataset);
  page.chooseReferenceMaterial();
  assert.deepEqual(menus[0].itemList, ['视频']);
  menus[0].success({ tapIndex: 0 });
  assert.deepEqual(routed, [{ target: 'reference', type: 'video' }]);
});

test('the reference material menu keeps image video and audio order when all are available', () => {
  let menu;
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet(options) { menu = options; },
  };
  const page = mount(loadPage('generate', {}, wx), {
    activeTab: 'reference', capabilities: { image_upload_enabled: true, media_upload_enabled: true },
    referenceRemaining: { image: 1, video: 1, audio: 1 },
  }, wx);
  page.chooseReferenceMaterial();
  assert.deepEqual(menu.itemList, ['图片', '视频', '音频']);
});

test('the reference material menu explains when service capability or quota leaves no type', () => {
  const toasts = [];
  const wx = {
    getStorageSync: () => 'token', showToast(options) { toasts.push(options); },
    showActionSheet() { assert.fail('empty reference menu must not open'); },
  };
  const page = mount(loadPage('generate', {}, wx), {
    activeTab: 'reference', capabilities: { image_upload_enabled: false, media_upload_enabled: true },
    referenceRemaining: { image: 3, video: 0, audio: 0 },
  }, wx);
  page.chooseReferenceMaterial();
  assert.match(toasts[0].title, /上限|暂不可用/);
});

test('a late reference material menu choice cannot cross tabs or accounts', () => {
  let token = 'token', menu, pickerCalls = 0;
  const wx = {
    getStorageSync: () => token, showToast() {},
    showActionSheet(options) { menu = options; },
    chooseMedia() { pickerCalls += 1; }, chooseMessageFile() { pickerCalls += 1; },
  };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    activeTab: 'reference', capabilities: { image_upload_enabled: true, media_upload_enabled: true },
    referenceRemaining: { image: 1, video: 1, audio: 1 },
  }, wx);
  page.chooseReferenceMaterial();
  page.data.activeTab = 'creation';
  menu.success({ tapIndex: 0 });
  assert.equal(pickerCalls, 0);

  page.data.activeTab = 'reference';
  page.chooseReferenceMaterial();
  token = 'another-account';
  menu.success({ tapIndex: 0 });
  assert.equal(pickerCalls, 0);
});

test('the open reference type menu invalidates the old quote and continues into the real image picker', async () => {
  let menu, imagePicker, batches = 0;
  const api = {
    uploadMedia: () => ({ promise: Promise.resolve({ media_id: 'reference-image', media_type: 'image' }), cancel() {} }),
    createBatch: async () => { batches += 1; return { batch_id: 'should-not-submit' }; },
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet(options) { menu = options; },
    chooseMedia(options) { imagePicker = options; }, chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), {
    activeTab: 'reference', mode: 'reference', reference_prompt: '参考庭院镜头',
    capabilities: { enabled: true, image_upload_enabled: true, media_upload_enabled: true },
    selectedModeEnabled: true, referenceRemaining: { image: 1, video: 0, audio: 0 },
    quote: { quote_id: 'old-quote' }, quoteReady: true,
  }, wx);
  page.chooseReferenceMaterial();
  assert.equal(page.data.choosingMedia, true);
  assert.equal(page.data.quote, null);
  assert.equal(page.data.quoteReady, false);
  await page.generateVideo();
  assert.equal(batches, 0);
  menu.success({ tapIndex: 0 });
  assert.ok(imagePicker, '类型选择成功后应衔接真实图片选择器');
  imagePicker.success({ tempFiles: [{ tempFilePath: '/reference.jpg', size: 1024 }] });
  await tick();
  assert.equal(page.data.references[0].media_id, 'reference-image');
});

test('a late reference type menu success cannot survive same-tab draft switch or page re-entry', async () => {
  let menu, pickerCalls = 0;
  const api = { capabilities: () => new Promise(() => {}), pendingSubmission: () => null };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet(options) { menu = options; },
    chooseMedia() { pickerCalls += 1; }, chooseMessageFile() { pickerCalls += 1; },
  };
  const page = mount(loadPage('generate', api, wx), {
    activeTab: 'reference', capabilities: { image_upload_enabled: true, media_upload_enabled: true },
    referenceRemaining: { image: 1, video: 1, audio: 1 }, libraryTab: 'drafts',
    libraryItems: [{ id: 'draft-new', name: '新草稿' }], draft_id: 'draft-old',
  }, wx);
  page._sessionEpoch = 1;
  page._editVersion = 0;
  page._savedEditVersion = 0;
  page.restoreDraft = async () => {};
  page.chooseReferenceMaterial();
  const draftMenu = menu;
  await page.selectLibraryItem({ currentTarget: { dataset: { index: 0 } } });
  draftMenu.success({ tapIndex: 0 });
  assert.equal(pickerCalls, 0);

  page.setData({ activeTab: 'reference', referenceRemaining: { image: 1, video: 1, audio: 1 } });
  page.chooseReferenceMaterial();
  const oldPageMenu = menu;
  page.onUnload();
  page.onLoad({ kind: 'reference' });
  page.setData({ activeTab: 'reference', capabilities: { image_upload_enabled: true, media_upload_enabled: true }, referenceRemaining: { image: 1, video: 1, audio: 1 } });
  oldPageMenu.success({ tapIndex: 0 });
  assert.equal(pickerCalls, 0);
});

test('cancelling the reference type menu releases its picker lock and permits reopening', () => {
  const menus = [];
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet(options) { menus.push(options); },
  };
  const page = mount(loadPage('generate', {}, wx), {
    activeTab: 'reference', capabilities: { image_upload_enabled: true, media_upload_enabled: true },
    referenceRemaining: { image: 1, video: 0, audio: 0 },
  }, wx);
  page.chooseReferenceMaterial();
  assert.equal(page.data.choosingMedia, true);
  assert.equal(menus.length, 1);
  page.chooseReferenceMaterial();
  assert.equal(menus.length, 1);
  menus[0].fail({ errMsg: 'showActionSheet:fail cancel' });
  assert.equal(page.data.choosingMedia, false);
  assert.equal(page._mediaPicker, null);
  page.chooseReferenceMaterial();
  assert.equal(menus.length, 2);
  assert.equal(page.data.choosingMedia, true);
});

test('reference type menu keeps an in-flight new draft receipt while discarding its stale quote', async () => {
  const save = deferred();
  let menu, creates = 0, quotes = 0;
  const api = {
    createDraft: () => { creates += 1; return save.promise; },
    quote: async () => { quotes += 1; return { quote_id: 'stale-reference-quote' }; },
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet(options) { menu = options; },
  };
  const page = mount(loadPage('generate', api, wx), {
    activeTab: 'reference', mode: 'reference', reference_prompt: '已有参考描述',
    capabilities: {
      enabled: true, image_upload_enabled: true, media_upload_enabled: true,
      resolutions: ['768p'], durations_by_resolution: { '768p': [5] },
    },
    selectedModeEnabled: true, referenceRemaining: { image: 1, video: 0, audio: 0 },
  }, wx);
  page.generationReady = () => true;
  const quoting = page.refreshQuote();
  assert.equal(page.data.quoting, true);
  page.chooseReferenceMaterial();
  assert.equal(page.data.quoting, true);
  save.resolve({ draft_id: 'persisted-reference-draft', revision: 1 });
  await quoting;
  assert.equal(creates, 1);
  assert.equal(quotes, 0);
  assert.equal(page.data.draft_id, 'persisted-reference-draft');
  assert.equal(page.data.revision, 1);
  assert.equal(page.data.quoting, false);
  assert.equal(page.data.quoteReady, false);
  assert.equal(page.data.choosingMedia, true);
  menu.fail({ errMsg: 'showActionSheet:fail cancel' });
  assert.equal(page.data.choosingMedia, false);
  assert.ok(page._quoteTimer, 'cancelling should schedule a fresh quote');
  // Leave the page before afterEach removes wx. Otherwise the unref'd
  // auto-quote callback can run inside a later test on a slow machine.
  page.onHide();
  assert.equal(page._quoteTimer, null);
  page.onUnload();
  assert.equal(quotes, 0);
});

test('unloading the editor cancels an active media upload and ignores its late result', async () => {
  const call = deferred();
  let cancelled = 0;
  const api = { uploadMedia: () => ({ promise: call.promise, cancel() { cancelled += 1; } }) };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet: options => options.success({ tapIndex: 0 }),
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/late.jpg', size: 1024 }] }),
    chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), { first_frame_media_id: '', firstFrame: {} }, wx);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  await tick();
  page.onUnload();
  assert.equal(cancelled, 1);
  call.resolve({ media_id: 'late-image', media_type: 'image' });
  await tick();
  assert.equal(page.data.first_frame_media_id, '');
  assert.equal(page.data.uploadingMedia, false);
});

test('native album hide and show keeps the pending picker valid', async () => {
  let picker;
  const api = {
    uploadMedia: () => ({ promise: Promise.resolve({ media_id: 'returned-image', media_type: 'image' }), cancel() {} }),
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet: options => options.success({ tapIndex: 0 }),
    chooseMedia: options => { picker = options; }, chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), { first_frame_media_id: '', firstFrame: {}, quote: {} }, wx);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  page.onHide();
  page.onShow();
  picker.success({ tempFiles: [{ tempFilePath: '/returned.jpg', size: 1024 }] });
  await tick();
  await tick();
  assert.equal(page.data.first_frame_media_id, 'returned-image');
});

test('an in-flight material upload invalidates the old quote and blocks save quote and generation', async () => {
  const upload = deferred();
  let saves = 0, quotes = 0, batches = 0;
  const api = {
    uploadMedia: () => ({ promise: upload.promise, cancel() {} }),
    createDraft: async () => { saves += 1; return { draft_id: 'draft', revision: 1 }; },
    quote: async () => { quotes += 1; return {}; },
    createBatch: async () => { batches += 1; return {}; },
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet: options => options.success({ tapIndex: 0 }),
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/pending.jpg', size: 1024 }] }),
    chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), {
    prompt: '已有文生描述', quote: { quote_id: 'old' }, quoteReady: true,
    capabilities: { enabled: true }, selectedModeEnabled: true,
  }, wx);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  await tick();
  assert.equal(page.data.uploadingMedia, true);
  assert.equal(page.data.quote, null);
  assert.equal(page.data.quoteReady, false);
  await page.saveDraft();
  await page.refreshQuote();
  await page.generateVideo();
  await page.submit();
  assert.deepEqual({ saves, quotes, batches }, { saves: 0, quotes: 0, batches: 0 });
  assert.match(page.data.error, /报价已变化|素材上传/);
  page.cancelMediaUpload(true);
});

test('switching to another draft in the same page cancels the old upload and rejects its late result', async () => {
  const upload = deferred();
  let cancelled = 0, restored = '';
  const api = { uploadMedia: () => ({ promise: upload.promise, cancel() { cancelled += 1; } }) };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet: options => options.success({ tapIndex: 0 }),
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/old-draft.jpg', size: 1024 }] }),
    chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), {
    draft_id: 'draft-old', first_frame_media_id: '', firstFrame: {}, libraryTab: 'drafts',
    libraryItems: [{ id: 'draft-new', name: '新草稿' }],
  }, wx);
  page._editVersion = 0;
  page._savedEditVersion = 0;
  page.restoreDraft = async id => { restored = id; };
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  await tick();
  await page.selectLibraryItem({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(cancelled, 1);
  assert.equal(restored, 'draft-new');
  upload.resolve({ media_id: 'late-old-frame', media_type: 'image' });
  await tick();
  assert.equal(page.data.first_frame_media_id, '');
});

test('material picking is blocked while restoring a draft or submitting a batch, but not by automatic quoting', () => {
  let pickers = 0;
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet() {}, chooseMedia() { pickers += 1; }, chooseMessageFile() {},
  };
  const definition = loadPage('generate', {}, wx);
  for (const state of [{ draftLoading: true }, { submitting: true }, { inlineBatchId: 'batch-1' }]) {
    const blocked = mount(definition, state, wx);
    blocked.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
    assert.equal(blocked.data.choosingMedia, false);
  }
  const page = mount(definition, { quoting: true }, wx);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  assert.equal(pickers, 1);
  assert.equal(page.data.choosingMedia, true);
});

test('a new draft persisted before image picking keeps its server identity without requesting a stale quote', async () => {
  const save = deferred();
  let creates = 0, quotes = 0;
  const api = {
    createDraft: () => { creates += 1; return save.promise; },
    quote: async () => { quotes += 1; return { quote_id: 'stale' }; },
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet() {}, chooseMedia() {}, chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), {
    prompt: '已有描述', capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] } }, selectedModeEnabled: true,
  }, wx);
  const quoting = page.refreshQuote();
  assert.equal(page.data.quoting, true);
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  assert.equal(page.data.quoting, true);
  save.resolve({ draft_id: 'old-draft', revision: 1 });
  await quoting;
  assert.equal(creates, 1);
  assert.equal(quotes, 0);
  assert.equal(page.data.draft_id, 'old-draft');
  assert.equal(page.data.revision, 1);
  assert.equal(page.data.quoting, false);
  assert.equal(page.data.quoteReady, false);
});

test('an existing draft persisted before image picking keeps the advanced revision without a stale quote', async () => {
  const save = deferred();
  let updateInput, quotes = 0;
  const api = {
    updateDraft: (id, input) => { updateInput = { id, ...input }; return save.promise; },
    quote: async () => { quotes += 1; return { quote_id: 'stale' }; },
  };
  const wx = {
    getStorageSync: () => 'token', showToast() {},
    showActionSheet() {}, chooseMedia() {}, chooseMessageFile() {},
  };
  const page = mount(loadPage('generate', api, wx), {
    draft_id: 'draft-existing', revision: 5, prompt: '已有描述',
    capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] } }, selectedModeEnabled: true,
  }, wx);
  const quoting = page.refreshQuote();
  page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
  assert.equal(page.data.quoting, true);
  save.resolve({ draft_id: 'draft-existing', revision: 6 });
  await quoting;
  assert.equal(updateInput.id, 'draft-existing');
  assert.equal(updateInput.expected_revision, 5);
  assert.equal(quotes, 0);
  assert.equal(page.data.draft_id, 'draft-existing');
  assert.equal(page.data.revision, 6);
  assert.equal(page.data.quoting, false);
});

for (const outcome of ['succeeded', 'failed']) {
  test(`starting a picker ignores a stale quote (${outcome})`, async () => {
    const quote = deferred();
    const api = { quote: () => quote.promise };
    const wx = {
      getStorageSync: () => 'token', showToast() {},
      showActionSheet() {}, chooseMedia() {}, chooseMessageFile() {},
    };
    const page = mount(loadPage('generate', api, wx), {
      prompt: '已有描述', capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] } }, selectedModeEnabled: true,
    }, wx);
    page.persistDraft = async () => ({ draft_id: 'old-draft', revision: 1 });
    const quoting = page.refreshQuote();
    await tick();
    page.chooseMaterial({ currentTarget: { dataset: { target: 'first_frame', type: 'image' } } });
    assert.equal(page.data.quoting, true);
    if (outcome === 'failed') quote.reject(new Error('旧报价失败'));
    else quote.resolve({ quote_id: 'stale', total_stones: 99, expires_at: '2999-01-01T00:00:00Z' });
    await quoting;
    assert.equal(page.data.quoting, false);
    assert.equal(page.data.quote, null);
    assert.equal(page.data.quoteReady, false);
    assert.notEqual(page.data.quoteStatus, 'error');
  });
}

test('materials picker locks its filter and selection to the allowed type', async () => {
  const calls = [], toasts = [];
  const api = {
    ORIGIN: 'https://api.example.com', capabilities: async () => ({}),
    listMedia: async query => { calls.push(query); return { items: [{ media_id: 'video-1', media_type: 'video' }], total: 1 }; },
  };
  const wx = { getStorageSync: () => 'token', showToast: value => toasts.push(value), navigateBack() {} };
  const definition = loadPage('materials', api, wx);
  const page = mount(definition, {}, wx);
  page.onLoad({ select: '1', allowed_type: 'image' });
  await tick();
  assert.equal(page.data.mediaType, 'image');
  assert.deepEqual(page.data.types, [{ value: 'image', label: '图片' }]);
  assert.equal(calls.at(-1).media_type, 'image');
  page.data.items = [{ media_id: 'video-1', media_type: 'video' }];
  page.choose({ currentTarget: { dataset: { index: 0 } } });
  assert.match(toasts.at(-1).title, /图片/);
});

test('generation page previews frames and references and owns one disposable audio player', () => {
  const previews = [], mediaPreviews = [], player = audioContext();
  const wx = {
    getStorageSync: () => 'token',
    previewImage: options => previews.push(options),
    previewMedia: options => mediaPreviews.push(options),
    createInnerAudioContext: () => player,
  };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    firstFrame: { media_id: 'image-1', preview_url: 'https://example.com/first.jpg' },
    lastFrame: {}, playingAudioID: '', audioPreviewError: '',
    references: [
      { media_id: 'image-2', media_type: 'image', preview_url: 'https://example.com/reference.jpg' },
      { media_id: 'video-1', media_type: 'video', media_url: 'https://example.com/reference.mp4' },
      { media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' },
    ],
  }, wx);
  page.previewFrame({ currentTarget: { dataset: { target: 'first_frame' } } });
  page.previewReference({ currentTarget: { dataset: { id: 'image-2' } } });
  page.previewReference({ currentTarget: { dataset: { id: 'video-1' } } });
  assert.equal(previews.length, 2);
  assert.equal(mediaPreviews[0].sources[0].type, 'video');
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.equal(player.src, 'https://example.com/reference.mp3');
  assert.equal(player.played, 1);
  assert.equal(page.data.loadingAudioID, 'audio-1');
  assert.equal(page.data.playingAudioID, '');
  player.emit('play');
  assert.equal(page.data.playingAudioID, 'audio-1');
  assert.equal(page.data.loadingAudioID, '');
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.equal(player.paused, 1);
  page.onHide();
  assert.equal(player.destroyed, 1);
  assert.equal(page.data.playingAudioID, '');
});

test('audio preview is destroyed when the active account changes', () => {
  let token = 'token';
  const player = audioContext();
  const wx = { getStorageSync: () => token, createInnerAudioContext: () => player };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    playingAudioID: '', audioPreviewError: '',
    references: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' }],
  }, wx);
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  token = 'different-account';
  page.onShow();
  assert.equal(player.destroyed, 1);
  player.emit('play');
  assert.equal(page.data.playingAudioID, '');
});

test('audio preview failure is visible and releases the native player', () => {
  const player = audioContext();
  const wx = { getStorageSync: () => 'token', createInnerAudioContext: () => player };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    playingAudioID: '', audioPreviewError: '',
    references: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' }],
  }, wx);
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  player.emit('error', { errMsg: 'decode failed' });
  assert.match(page.data.audioPreviewError, /失败/);
  assert.equal(player.destroyed, 1);
  assert.equal(page.data.playingAudioID, '');
});

test('audio loading timeout never leaves a false playing state', () => {
  const player = audioContext();
  const wx = { getStorageSync: () => 'token', createInnerAudioContext: () => player };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    playingAudioID: '', loadingAudioID: '', audioPreviewError: '',
    references: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' }],
  }, wx);
  page._sessionEpoch = 1;
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  const timer = page._audioLoadTimer;
  assert.equal(page.data.playingAudioID, '');
  assert.equal(page.data.loadingAudioID, 'audio-1');
  timer._onTimeout();
  assert.equal(page.data.loadingAudioID, '');
  assert.match(page.data.audioPreviewError, /超时/);
  assert.equal(player.destroyed, 1);
});

test('rapid audio taps cancel the loading player without starting a second session', () => {
  const players = [];
  const wx = { getStorageSync: () => 'token', createInnerAudioContext: () => { const player = audioContext(); players.push(player); return player; } };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    playingAudioID: '', audioPreviewError: '',
    references: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' }],
  }, wx);
  const event = { currentTarget: { dataset: { id: 'audio-1' } } };
  page.toggleReferenceAudio(event);
  page.toggleReferenceAudio(event);
  assert.equal(players.length, 1);
  assert.equal(players[0].destroyed, 1);
  players[0].emit('play');
  assert.equal(page.data.playingAudioID, '');
});

test('removing an audio reference while it is loading destroys the pending player', () => {
  const player = audioContext();
  const wx = { getStorageSync: () => 'token', createInnerAudioContext: () => player };
  const page = mount(loadPage('generate', {}, wx), {
    playingAudioID: '', loadingAudioID: '', audioPreviewError: '', reference_prompt: '',
    references: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' }],
  }, wx);
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.equal(page.data.loadingAudioID, 'audio-1');
  page.removeReference({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.equal(player.destroyed, 1);
  assert.equal(page.data.loadingAudioID, '');
  player.emit('play');
  assert.equal(page.data.playingAudioID, '');
});

test('reference audio and inline video are mutually exclusive', () => {
  const player = audioContext(), pausedVideos = [];
  const wx = {
    getStorageSync: () => 'token', createInnerAudioContext: () => player,
    createVideoContext: id => ({ pause: () => pausedVideos.push(id) }),
  };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    playingAudioID: '', audioPreviewError: '',
    references: [
      { media_id: 'video-1', media_type: 'video', media_url: 'https://example.com/reference.mp4', video_dom_id: 'ai-reference-video-video-1' },
      { media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' },
    ],
  }, wx);
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.deepEqual(pausedVideos, ['ai-reference-video-video-1']);
  page.onReferenceVideoPlay();
  assert.equal(player.destroyed, 1);
});

test('starting reference audio closes the mounted result player first', () => {
  const player = audioContext();
  const steps = [];
  const wx = {
    getStorageSync: () => 'token',
    createInnerAudioContext() { steps.push('start-audio'); return player; },
  };
  const page = mount(loadPage('generate', {}, wx), {
    inlinePreviewVisible: true,
    references: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/reference.mp3' }],
  }, wx);
  page.selectComponent = id => {
    assert.equal(id, '#studio-inline-result');
    return { closeVideoPreview() { steps.push('close-video'); page.onInlinePreviewChange({ detail: { visible: false } }); } };
  };
  page.toggleReferenceAudio({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.deepEqual(steps, ['close-video', 'start-audio']);
  assert.equal(page.data.inlinePreviewVisible, false);
  page.stopAudioPreview(true);
});

test('late preview errors cannot update an unloaded or switched-account page', () => {
  let token = 'token', imageOptions, mediaOptions;
  const wx = {
    getStorageSync: () => token,
    previewImage: options => { imageOptions = options; },
    previewMedia: options => { mediaOptions = options; },
  };
  const definition = loadPage('generate', {}, wx);
  const page = mount(definition, {
    firstFrame: { media_id: 'image-1', preview_url: 'https://example.com/first.jpg' },
    references: [{ media_id: 'video-1', media_type: 'video', media_url: 'https://example.com/reference.mp4' }],
    error: '',
  }, wx);
  page.previewFrame({ currentTarget: { dataset: { target: 'first_frame' } } });
  page.previewReference({ currentTarget: { dataset: { id: 'video-1' } } });
  token = 'different-account';
  imageOptions.fail();
  mediaOptions.fail();
  assert.equal(page.data.error, '');
});

test('materials page previews image video and audio without selecting them', () => {
  const images = [], videos = [], player = audioContext();
  const wx = {
    getStorageSync: () => 'token', previewImage: value => images.push(value), previewMedia: value => videos.push(value),
    createInnerAudioContext: () => player,
  };
  const definition = loadPage('materials', {}, wx);
  const page = mount(definition, { items: [
    { media_id: 'image-1', media_type: 'image', preview_url: 'https://example.com/a.jpg' },
    { media_id: 'video-1', media_type: 'video', media_url: 'https://example.com/a.mp4' },
    { media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/a.mp3' },
  ] }, wx);
  page.preview({ currentTarget: { dataset: { index: 0 } } });
  page.preview({ currentTarget: { dataset: { index: 1 } } });
  page.preview({ currentTarget: { dataset: { index: 2 } } });
  assert.equal(images.length, 1);
  assert.equal(videos.length, 1);
  assert.equal(player.played, 1);
  page.onUnload();
  assert.equal(player.destroyed, 1);
});

test('materials preview rejects late account errors and rapid audio replay', () => {
  let token = 'token', imageOptions;
  const players = [];
  const wx = {
    getStorageSync: () => token,
    previewImage: options => { imageOptions = options; },
    createInnerAudioContext: () => { const player = audioContext(); players.push(player); return player; },
  };
  const definition = loadPage('materials', {}, wx);
  const page = mount(definition, { previewError: '', items: [
    { media_id: 'image-1', media_type: 'image', preview_url: 'https://example.com/a.jpg' },
    { media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/a.mp3' },
  ] }, wx);
  page.preview({ currentTarget: { dataset: { index: 0 } } });
  token = 'different-account';
  imageOptions.fail();
  assert.equal(page.data.previewError, '');
  token = 'token';
  const audioEvent = { currentTarget: { dataset: { index: 1 } } };
  page.preview(audioEvent);
  page.preview(audioEvent);
  assert.equal(players.length, 1);
  assert.equal(players[0].destroyed, 1);
});

test('materials replacing its list stops orphan audio without touching the next player', async () => {
  const players = [];
  const api = { listMedia: async () => ({ items: [{ media_id: 'audio-1', media_type: 'audio', url: 'https://example.com/a.mp3' }], total: 1 }) };
  const wx = { getStorageSync: () => 'token', createInnerAudioContext: () => { const player = audioContext(); players.push(player); return player; } };
  const page = mount(loadPage('materials', api, wx), { items: [{ media_id: 'audio-1', media_type: 'audio', media_url: 'https://example.com/a.mp3' }] }, wx);
  page.preview({ currentTarget: { dataset: { index: 0 } } });
  await page.load();
  assert.equal(players[0].destroyed, 1);
  page.preview({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(players.length, 2);
  players[0].emit('ended');
  assert.equal(players[1].destroyed, 0);
  assert.equal(page._audioPlayer, players[1]);
});

test('studio home loads once for initial show and refreshes after returning', async () => {
  let loads = 0;
  const api = {
    capabilities: async () => { loads += 1; return { enabled: true }; },
    listDrafts: async () => ({ items: [] }), listBatches: async () => ({ items: [] }),
  };
  const wx = { getStorageSync: () => 'token' };
  const page = mount(loadPage('index', api, wx), {}, wx);
  page.onLoad();
  page.onShow();
  await tick();
  assert.equal(loads, 1);
  page.onShow();
  await tick();
  assert.equal(loads, 2);
});

test('prompt library paginates and accepts the editor 7000 character limit', async () => {
  const calls = [];
  const api = { listPrompts: async query => { calls.push(query); return { items: [{ prompt_id: `p${query.page}` }], total: 51 }; } };
  const wx = { getStorageSync: () => 'token' };
  const page = mount(loadPage('prompts', api, wx), {}, wx);
  page.onLoad({});
  await tick();
  assert.equal(page.data.hasMore, true);
  await page.loadMore();
  assert.deepEqual(calls.map(call => call.page), [1, 2]);
  assert.equal(page.data.items.length, 2);
  page.inputPrompt({ detail: { value: '字'.repeat(7000) } });
  assert.equal(page.data.prompt.length, 7000);
});

test('list retries never treat tap events as append and append pages deduplicate stable ids', async () => {
  const wx = { getStorageSync: () => 'token', previewImage() {} };
  const materialCalls = [];
  const materials = mount(loadPage('materials', {
    ORIGIN: '', listMedia: async query => { materialCalls.push(query); return { items: [{ media_id: 'm1', media_type: 'image', url: '/m1.jpg' }, { media_id: 'm2', media_type: 'image', url: '/m2.jpg' }], total: 2 }; },
  }, wx), { page: 1, items: [{ media_id: 'm1', media_type: 'image' }], previewError: '旧错误' }, wx);
  await materials.load({ currentTarget: {} });
  assert.equal(materialCalls.at(-1).page, 1);
  assert.equal(materials.data.items.length, 2);
  materials.data.items = [{ media_id: 'm1', media_type: 'image' }];
  await materials.load(true);
  assert.deepEqual(materials.data.items.map(item => item.media_id), ['m1', 'm2']);
  materials.preview({ currentTarget: { dataset: { index: 0 } } });
  assert.equal(materials.data.previewError, '');

  const promptCalls = [];
  const prompts = mount(loadPage('prompts', {
    listPrompts: async query => { promptCalls.push(query); return { items: [{ prompt_id: 'p1' }, { prompt_id: 'p2' }], total: 2 }; },
  }, wx), { page: 1, items: [{ prompt_id: 'p1' }] }, wx);
  await prompts.load({ currentTarget: {} });
  assert.equal(promptCalls.at(-1).page, 1);
  prompts.data.items = [{ prompt_id: 'p1' }];
  await prompts.load(true);
  assert.deepEqual(prompts.data.items.map(item => item.prompt_id), ['p1', 'p2']);

  const recordCalls = [];
  const records = mount(loadPage('records', {
    listBatches: async query => { recordCalls.push(query); return { items: [{ batch_id: 'b1' }, { batch_id: 'b2' }], total: 2 }; },
  }, wx), { tab: 'batches', page: 1, items: [{ id: 'b1' }] }, wx);
  await records.load({ currentTarget: {} });
  assert.equal(recordCalls.at(-1).page, 1);
  records.data.items = [{ id: 'b1' }];
  await records.load(true);
  assert.deepEqual(records.data.items.map(item => item.id), ['b1', 'b2']);
});

test('profile-access warm account reload revives the page and rejects the old account response', async () => {
  let token = 'account-a';
  const pending = [];
  const wx = {
    getStorageSync: key => key === 'token' ? token : '', hideShareMenu() {}, navigateTo() {}, showToast() {},
  };
  const api = {
    ORIGIN: '', capabilities: async () => ({}),
    listMedia: () => new Promise(resolve => pending.push({ token, resolve })),
  };
  const wrapped = wrapProfileAccess(loadPage('materials', api, wx));
  const page = mount(wrapped, {}, wx);
  page.route = 'pages/aivideostudio/materials';
  page.setData = (patch, done) => { Object.assign(page.data, patch); if (done) done.call(page); };
  page.selectComponent = () => ({ check: async () => false });
  page.onLoad({}); page.onShow(); page.onReady();
  page.onProfileAccessGranted({ detail: { token, profile: { id: 1, nickname: 'A', avatar: 'a' } } });
  assert.equal(page._unloaded, false);
  page.onProfileAccessBlocked({ detail: {} });
  token = 'account-b';
  page.onProfileAccessGranted({ detail: { token, profile: { id: 2, nickname: 'B', avatar: 'b' } } });
  assert.equal(page._unloaded, false);
  assert.equal(pending.length, 2);
  pending[1].resolve({ items: [{ media_id: 'b-media', media_type: 'image', url: '/b.jpg' }], total: 1 });
  await tick();
  pending[0].resolve({ items: [{ media_id: 'a-media', media_type: 'image', url: '/a.jpg' }], total: 1 });
  await tick();
  assert.deepEqual(page.data.items.map(item => item.media_id), ['b-media']);
});

test('all six studio pages reset their unloaded lifecycle on a warm onLoad', () => {
  const never = () => new Promise(() => {});
  const api = {
    pendingSubmission: () => null, capabilities: never, listMedia: never, listPrompts: never,
    listDrafts: never, listBatches: never, getBatch: never,
  };
  const wx = { getStorageSync: () => 'token' };
  const cases = [
    ['index', {}], ['generate', {}], ['materials', {}], ['prompts', {}],
    ['records', {}], ['detail', { batch_id: 'batch-1' }],
  ];
  for (const [name, options] of cases) {
    const page = mount(loadPage(name, api, wx), {}, wx);
    page._unloaded = true;
    page.onLoad(options);
    assert.equal(page._unloaded, false, name);
  }
});

test('studio home keeps successful sections and exposes independent retry errors', async () => {
  const api = {
    capabilities: async () => ({ enabled: true }),
    listDrafts: async () => { throw new Error('草稿暂不可用'); },
    listBatches: async () => ({ items: [{ batch_id: 'batch-1', mode: 'text' }] }),
  };
  const wx = { getStorageSync: () => 'token' };
  const page = mount(loadPage('index', api, wx), {}, wx);
  page.onLoad();
  await tick();
  assert.equal(page.data.batches.length, 1);
  assert.match(page.data.draftsError, /草稿/);
  assert.equal(page.data.batchesError, '');
});

test('materials capability failure is visible without hiding loaded media', async () => {
  const api = {
    ORIGIN: '', capabilities: async () => { throw new Error('配置读取失败'); },
    listMedia: async () => ({ items: [{ media_id: 'm1', media_type: 'image', url: '/m1.jpg' }], total: 1 }),
  };
  const wx = { getStorageSync: () => 'token' };
  const page = mount(loadPage('materials', api, wx), {}, wx);
  page.onLoad({});
  await tick();
  assert.equal(page.data.items.length, 1);
  assert.match(page.data.capabilitiesError, /配置读取失败/);
  assert.equal(page.data.error, '');
});

test('old prompt save cannot clear the new account saving state', async () => {
  let token = 'account-a';
  const creates = [];
  const api = { listPrompts: async () => ({ items: [], total: 0 }), createPrompt: () => { const call = deferred(); creates.push(call); return call.promise; } };
  const wx = { getStorageSync: () => token };
  const page = mount(loadPage('prompts', api, wx), {}, wx);
  page.onLoad({});
  page.setData({ name: 'A', prompt: 'A提示词' });
  const saveA = page.save();
  page.onUnload(); token = 'account-b'; page.onLoad({});
  page.setData({ name: 'B', prompt: 'B提示词' });
  const saveB = page.save();
  creates[0].reject(new Error('A失败'));
  await saveA;
  assert.equal(page.data.saving, true);
  creates[1].resolve({ prompt_id: 'p-b' });
  await saveB;
  assert.equal(page.data.saving, false);
});

test('old upload progress and failure cannot release the new account upload', async () => {
  let token = 'account-a';
  const uploads = [];
  const api = {
    ORIGIN: '', capabilities: async () => ({}), listMedia: async () => ({ items: [], total: 0 }),
    uploadMedia: (_path, progress) => { const call = deferred(); const operation = { promise: call.promise, cancel() {}, progress, call }; uploads.push(operation); return operation; },
  };
  const wx = { getStorageSync: () => token, showToast() {} };
  const page = mount(loadPage('materials', api, wx), {}, wx);
  page.onLoad({});
  const uploadA = page.upload({ tempFilePath: '/a.jpg' }, 'image');
  page.onUnload(); token = 'account-b'; page.onLoad({});
  const uploadB = page.upload({ tempFilePath: '/b.jpg' }, 'image');
  uploads[0].progress({ progress: 88 });
  uploads[0].call.reject(new Error('A失败'));
  await uploadA;
  assert.equal(page.data.uploading, true);
  assert.equal(page._uploadOperation, uploads[1]);
  uploads[1].call.resolve({ media_id: 'm-b', media_type: 'image' });
  await uploadB;
  assert.equal(page.data.uploading, false);
});

test('old draft save cannot clear the new account save lock', async () => {
  let token = 'account-a';
  const saves = [];
  const api = { pendingSubmission: () => null, capabilities: () => new Promise(() => {}) };
  const wx = { getStorageSync: () => token };
  const page = mount(loadPage('generate', api, wx), { capabilities: { enabled: false } }, wx);
  page.persistDraft = () => { const call = deferred(); saves.push(call); return call.promise; };
  page.onLoad({});
  const saveA = page.saveDraft();
  page.onUnload(); token = 'account-b'; page.onLoad({});
  const saveB = page.saveDraft();
  saves[0].reject(new Error('A失败'));
  await saveA;
  assert.equal(page.data.saving, true);
  saves[1].resolve({ draft_id: 'draft-b', revision: 1 });
  await saveB;
  assert.equal(page.data.saving, false);
});

test('old detail cancellation cannot clear the new account cancellation lock', async () => {
  let token = 'account-a';
  const cancels = [];
  const api = {
    getBatch: () => new Promise(() => {}),
    cancelBatch: () => { const call = deferred(); cancels.push(call); return call.promise; },
  };
  const wx = { getStorageSync: () => token };
  const page = mount(loadPage('detail', api, wx), { batch: { can_cancel: true } }, wx);
  page.onLoad({ batch_id: 'batch-a' }); page.data.batch = { can_cancel: true };
  const cancelA = page.cancelQueued();
  page.onUnload(); token = 'account-b'; page.onLoad({ batch_id: 'batch-b' }); page.data.batch = { can_cancel: true };
  const cancelB = page.cancelQueued();
  cancels[0].reject(new Error('A失败'));
  await cancelA;
  assert.equal(page.data.cancelling, true);
  cancels[1].reject(new Error('B失败'));
  await cancelB;
  assert.equal(page.data.cancelling, false);
});

test('old prompt modal cannot choose into a reloaded account', () => {
  let token = 'account-a', modal, emits = 0, backs = 0;
  const api = { listPrompts: async () => ({ items: [], total: 0 }) };
  const wx = { getStorageSync: () => token, showModal: options => { modal = options; }, navigateBack: () => { backs += 1; } };
  const page = mount(loadPage('prompts', api, wx), { items: [{ prompt_id: 'p-a', prompt: 'A提示词' }] }, wx);
  page.getOpenerEventChannel = () => ({ emit: () => { emits += 1; } });
  page.onLoad({}); page.data.items = [{ prompt_id: 'p-a', prompt: 'A提示词' }];
  page.choose({ currentTarget: { dataset: { index: 0 } } });
  page.onUnload(); token = 'account-b'; page.onLoad({});
  modal.success({ confirm: true });
  assert.equal(emits, 0);
  assert.equal(backs, 0);
});

test('old quote failure cannot clear the new account quote lock', async () => {
  let token = 'account-a';
  const saves = [], quotes = [];
  const api = {
    pendingSubmission: () => null, capabilities: () => new Promise(() => {}),
    quote: () => { const call = deferred(); quotes.push(call); return call.promise; },
  };
  const wx = { getStorageSync: () => token };
  const page = mount(loadPage('generate', api, wx), { capabilities: { enabled: true } }, wx);
  page.generationReady = () => true;
  page.draftInput = () => ({ mode: 'text', prompt: '镜头', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1 });
  page.persistDraft = () => { const call = deferred(); saves.push(call); return call.promise; };
  page.onLoad({});
  const quoteA = page.refreshQuote();
  page.onUnload(); token = 'account-b'; page.onLoad({});
  const quoteB = page.refreshQuote();
  saves[0].reject(new Error('A失败'));
  await quoteA;
  assert.equal(page.data.quoting, true);
  saves[1].resolve({ draft_id: 'draft-b', revision: 1 });
  await tick();
  quotes[0].resolve({ quote_id: 'quote-b', total_stones: 3, expires_at: '2099-01-01T00:00:00Z' });
  await quoteB;
  assert.equal(page.data.quoting, false);
  assert.equal(page.data.quote.quote_id, 'quote-b');
});

test('old playback response cannot replace the new account result', async () => {
  let token = 'account-a';
  const plays = [];
  const api = {
    ORIGIN: 'https://api.example.com', getBatch: () => new Promise(() => {}),
    playback: () => { const call = deferred(); plays.push(call); return call.promise; },
  };
  const wx = { getStorageSync: () => token };
  const page = mount(loadPage('detail', api, wx), { results: [] }, wx);
  page.onLoad({ batch_id: 'batch-a' }); page.data.results = [{ result_id: 'result-a', status: 'completed', playback_url: '' }];
  const playA = page.play({ currentTarget: { dataset: { index: 0 } } });
  page.onUnload(); token = 'account-b'; page.onLoad({ batch_id: 'batch-b' }); page.data.results = [{ result_id: 'result-b', status: 'completed', playback_url: '' }];
  const playB = page.play({ currentTarget: { dataset: { index: 0 } } });
  plays[0].resolve({ url: '/a.mp4' });
  await playA;
  assert.equal(page.data.results[0].playback_url, '');
  plays[1].resolve({ url: '/b.mp4' });
  await playB;
  assert.equal(page.data.results[0].playback_url, 'https://api.example.com/b.mp4');
});

test('video task preview opens only the latest requested result and closes without losing the download', async () => {
  const first = deferred(), second = deferred();
  const wx = { getStorageSync: () => 'token' };
  const api = {
    ORIGIN: 'https://api.example.com',
    playback: id => id === 'result-a' ? first.promise : second.promise,
  };
  const page = mount(loadPage('detail', api, wx), {
    results: [{ result_id: 'result-a', status: 'completed' }, { result_id: 'result-b', status: 'completed' }],
  }, wx);
  const playFirst = page.play({ currentTarget: { dataset: { index: 0 } } });
  const playSecond = page.play({ currentTarget: { dataset: { index: 1 } } });
  second.resolve({ url: '/b.mp4' });
  await playSecond;
  first.resolve({ url: '/a.mp4' });
  await playFirst;
  assert.equal(page.data.players[0].resultID, 'result-b');
  assert.equal(page.data.players[0].src, 'https://api.example.com/b.mp4');
  page.closeVideoPreview();
  assert.deepEqual(page.data.players, []);
  assert.equal(page.data.results[1].playback_url, 'https://api.example.com/b.mp4');
});

test('video playback requests cannot reopen a hidden task detail', async () => {
  const pending = deferred();
  const wx = { getStorageSync: () => 'token' };
  const page = mount(loadPage('detail', { playback: () => pending.promise }, wx), {
    results: [{ result_id: 'result-a', status: 'completed', playback_url: '' }],
  }, wx);
  const playing = page.play({ currentTarget: { dataset: { index: 0 } } });
  page.onHide();
  pending.resolve({ url: 'https://api.example.com/a.mp4' });
  await playing;
  assert.deepEqual(page.data.players, []);
  assert.equal(page.data.results[0].playback_url, '');
});

test('a previous native video error cannot close a newer player; the active video can be retried', async () => {
  let calls = 0;
  const paused = [];
  const wx = {
    getStorageSync: () => 'token',
    createVideoContext: id => ({ pause: () => paused.push(id) }),
  };
  const api = { playback: async id => ({ url: 'https://api.example.com/' + id + '-' + ++calls + '.mp4' }) };
  const page = mount(loadPage('detail', api, wx), {
    results: [{ result_id: 'result-a', status: 'completed' }, { result_id: 'result-b', status: 'completed' }],
  }, wx);
  const tap = index => ({ currentTarget: { dataset: { index } } });
  const error = player => ({ currentTarget: { dataset: { playerKey: String(player.key) } } });
  await page.play(tap(0));
  const first = page.data.players[0];
  await page.play(tap(1));
  const second = page.data.players[0];
  page.onVideoPreviewError(error(first));
  assert.equal(page.data.players[0], second);
  assert.deepEqual(paused, ['studio-detail-video-' + first.key]);
  page.onVideoPreviewError(error(second));
  assert.deepEqual(page.data.players, []);
  assert.equal(page.data.previewError.resultID, 'result-b');
  await page.play(tap(1));
  assert.equal(page.data.players[0].src, 'https://api.example.com/result-b-3.mp4');
  const retry = page.data.players[0];
  assert.notEqual(retry.key, second.key);
  page.onHide();
  assert.deepEqual(page.data.players, []);
  assert.deepEqual(paused, [first, second, retry].map(player => 'studio-detail-video-' + player.key));
});

test('a completed result shares the downloaded MP4 to a chat or saves it for Moments', async () => {
  const calls = [];
  let choose;
  let response;
  const wx = {
    getStorageSync: () => 'token',
    showActionSheet: options => { choose = options.success; },
    showLoading() {},
    hideLoading() {},
    downloadFile(options) { calls.push(['download', options.url]); response = options.success; return {}; },
    shareFileMessage(options) { calls.push(['file', options.filePath, options.fileName]); options.success(); },
    saveVideoToPhotosAlbum(options) { calls.push(['album', options.filePath]); options.success(); },
    showModal(options) { calls.push(['guide', options.content]); },
  };
  const api = { ORIGIN: 'https://api.example.com', playback: async id => {
    calls.push(['playback', id]);
    return { url: '/fresh.mp4' };
  } };
  const page = mount(loadPage('detail', api, wx), {
    results: [{ result_id: 'result-a', status: 'completed' }, { result_id: 'result-b', status: 'completed' }],
  }, wx);
  const press = index => page.openVideoShare({ currentTarget: { dataset: { index } } });

  press(0);
  page.data.results.reverse(); // Polling may reorder rows while the native sheet is open.
  choose({ tapIndex: 0 });
  await tick();
  response({ statusCode: 200, tempFilePath: 'wxfile://original' });
  await tick();
  assert.deepEqual(calls, [
    ['playback', 'result-a'],
    ['download', 'https://api.example.com/fresh.mp4'],
    ['file', 'wxfile://original', 'AI 视频.mp4'],
  ]);

  press(0);
  choose({ tapIndex: 1 });
  await tick();
  response({ statusCode: 200, tempFilePath: 'wxfile://other' });
  await tick();
  assert.deepEqual(calls.slice(3, 6), [
    ['playback', 'result-b'],
    ['download', 'https://api.example.com/fresh.mp4'],
    ['album', 'wxfile://other'],
  ]);
  assert.match(calls[6][1], /朋友圈/);
});

test('changing accounts during a private video download cannot open the file share sheet', async () => {
  let account = 'token';
  let choose;
  let downloaded;
  let shares = 0;
  const wx = {
    getStorageSync: () => account,
    showActionSheet: options => { choose = options.success; },
    showLoading() {},
    hideLoading() {},
    downloadFile(options) { downloaded = options.success; return { abort() {} }; },
    shareFileMessage() { shares += 1; },
  };
  const api = { playback: async () => ({ url: 'https://example.test/video.mp4' }) };
  const page = mount(loadPage('detail', api, wx), {
    results: [{ result_id: 'result-a', status: 'completed' }],
  }, wx);
  page.openVideoShare({ currentTarget: { dataset: { index: 0 } } });
  choose({ tapIndex: 0 });
  await tick();
  account = 'another-account';
  downloaded({ statusCode: 200, tempFilePath: 'wxfile://old-account' });
  await tick();
  assert.equal(shares, 0);
});

test('a dismissed video share sheet cannot start a download after the page returns', async () => {
  let choose;
  let playbacks = 0;
  const wx = {
    getStorageSync: () => 'token',
    showActionSheet: options => { choose = options.success; },
    showLoading() {},
    hideLoading() {},
    shareFileMessage() {},
  };
  const page = mount(loadPage('detail', { playback: async () => { playbacks += 1; return {}; } }, wx), {
    results: [{ result_id: 'result-a', status: 'completed' }],
  }, wx);
  page.load = () => {};
  page.openVideoShare({ currentTarget: { dataset: { index: 0 } } });
  page.onHide();
  page.onShow();
  choose({ tapIndex: 0 });
  await tick();
  assert.equal(playbacks, 0);
});

test('studio library retries only the failed page for drafts, batches and prompts', async () => {
  for (const [tab, method] of [['drafts', 'listDrafts'], ['batches', 'listBatches'], ['prompts', 'listPrompts']]) {
    const calls = [];
    const wx = { getStorageSync: () => 'token' };
    const page = mount(loadPage('generate', { [method]: async query => {
      calls.push(query.page);
      if (calls.length === 3) throw new Error('offline');
      return { items: [{ draft_id: 'item-' + query.page }], has_more: query.page < 3 };
    } }, wx), { libraryTab: tab }, wx);
    await page.loadLibrary(false);
    await page.loadLibrary(true);
    await page.loadLibrary(true);
    await page.retryLibrary();
    assert.deepEqual(calls, [1, 2, 3, 3]);
    assert.equal(page.data.libraryItems.length, 3);
  }
});
