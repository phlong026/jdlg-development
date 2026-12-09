'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const pagePath = require.resolve('../miniprogram/pages/aivideostudio/generate');
const apiPath = require.resolve('../miniprogram/utils/ai-video-studio-api');
const rulesPath = require.resolve('../miniprogram/utils/ai-video-studio');

function loadPage(apiOverrides = {}) {
  const originalApi = require.cache[apiPath];
  const originalRules = require.cache[rulesPath];
  const originalPage = global.Page;
  let definition;
  const api = Object.assign({
    capabilities: async () => ({}),
    getDraft: async () => ({}),
    getMedia: async mediaID => ({ media_id: mediaID }),
    createDraft: async input => Object.assign({ draft_id: 'draft-1', revision: 1 }, input),
    updateDraft: async (_id, input) => Object.assign({ draft_id: 'draft-1', revision: input.expected_revision + 1 }, input),
    quote: async () => ({ quote_id: 'quote-1', total_stones: 10, billable_units: 1, expires_at: '2999-01-01T00:00:00Z' }),
    createBatch: async () => ({ batch_id: 'batch-1' }),
    idempotencyKey: () => 'idem-1',
  }, apiOverrides);
  require.cache[apiPath] = { id: apiPath, filename: apiPath, loaded: true, exports: api };
  delete require.cache[pagePath];
  global.Page = value => { definition = value; };
  require(pagePath);
  global.Page = originalPage;
  if (originalApi) require.cache[apiPath] = originalApi; else delete require.cache[apiPath];
  if (originalRules) require.cache[rulesPath] = originalRules; else delete require.cache[rulesPath];
  delete require.cache[pagePath];
  return definition;
}

function instance(definition, patch = {}) {
  const page = Object.assign({}, definition, patch);
  page.data = JSON.parse(JSON.stringify(Object.assign({}, definition.data, patch.data || {})));
  page.setData = values => Object.assign(page.data, values);
  page.current = () => true;
  return page;
}

test('text and image editor derives mode from frame presence and never allows a last frame alone', () => {
  const page = instance(loadPage(), { data: { capabilities: { ratios: ['adaptive', '16:9'] }, resolution: '768P', firstFrame: {}, lastFrame: {} } });
  page.applyMaterial('first_frame', { media_id: 'first', media_type: 'image', name: '首帧', url: 'https://example.com/first.jpg' });
  assert.equal(page.data.mode, 'first_frame');
  page.applyMaterial('last_frame', { media_id: 'last', media_type: 'image', name: '尾帧', url: 'https://example.com/last.jpg' });
  assert.equal(page.data.mode, 'first_last_frame');
  page.removeFrame({ currentTarget: { dataset: { target: 'last_frame' } } });
  assert.equal(page.data.mode, 'first_frame');
  page.removeFrame({ currentTarget: { dataset: { target: 'first_frame' } } });
  assert.equal(page.data.mode, 'text');
  assert.equal(page.data.last_frame_media_id, '');
});

test('switching tabs preserves independent prompts and materials', () => {
  const page = instance(loadPage(), { data: { activeTab: 'creation', prompt: '文图描述', reference_prompt: '', references: [], firstFrame: { media_id: 'first' } } });
  page._tabStates = {};
  page.switchTab({ currentTarget: { dataset: { tab: 'reference' } } });
  page.inputField({ currentTarget: { dataset: { field: 'reference_prompt' } }, detail: { value: '参考描述' } });
  page.applyMaterial('reference', { media_id: 'ref-1', media_type: 'image', name: '参考图' });
  page.switchTab({ currentTarget: { dataset: { tab: 'creation' } } });
  assert.equal(page.data.prompt, '文图描述');
  assert.equal(page.data.firstFrame.media_id, 'first');
  page.switchTab({ currentTarget: { dataset: { tab: 'reference' } } });
  assert.equal(page.data.reference_prompt, '参考描述');
  assert.equal(page.data.references[0].media_id, 'ref-1');
});

test('reference media uses real duration fields and removal makes positions continuous with a review warning', () => {
  const page = instance(loadPage(), { data: { activeTab: 'reference', mode: 'reference', reference_prompt: '参考音频1和音频2', references: [], limits: { audio_max: 3, video_max: 3, image_max: 8, total_max: 12, media_duration_min: 2, media_duration_max: 15, video_total_duration_max: 15, audio_total_duration_max: 15 } } });
  page.applyMaterial('reference', { media_id: 'audio-1', media_type: 'audio', duration_seconds: 5 });
  page.applyMaterial('reference', { media_id: 'audio-2', media_type: 'audio', duration_seconds: 6 });
  assert.deepEqual(page.data.references.map(item => [item.media_id, item.duration, item.position]), [['audio-1', 5, 1], ['audio-2', 6, 2]]);
  page.removeReference({ currentTarget: { dataset: { id: 'audio-1' } } });
  assert.equal(page.data.references[0].position, 1);
  assert.match(page.data.notice, /重新核对/);
});

test('reference display indexes count each provider media type independently', () => {
  const page = instance(loadPage(), { data: { activeTab: 'reference', mode: 'reference', references: [], limits: { audio_max: 3, video_max: 3, image_max: 8, total_max: 12, media_duration_min: 2, media_duration_max: 15, video_total_duration_max: 15, audio_total_duration_max: 15 } } });
  page.applyMaterial('reference', { media_id: 'image-1', media_type: 'image' });
  page.applyMaterial('reference', { media_id: 'video-1', media_type: 'video', duration_seconds: 5, url: 'https://example.com/video.mp4' });
  page.applyMaterial('reference', { media_id: 'audio-1', media_type: 'audio', duration_seconds: 5 });
  assert.deepEqual(page.data.references.map(item => [item.media_type, item.position, item.display_index]), [
    ['image', 1, 1], ['video', 2, 1], ['audio', 3, 1],
  ]);
});

test('complete mixed reference input keeps durations for validation and automatic quote', async () => {
  let quoteCalls = 0;
  const page = instance(loadPage({ quote: async () => { quoteCalls += 1; return { quote_id: 'mixed', total_stones: 16, expires_at: '2999-01-01T00:00:00Z' }; } }), { data: {
    capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] }, reference_limits: { image_max: 8, video_max: 3, audio_max: 3, total_max: 12, media_duration_min: 2, media_duration_max: 15, video_total_duration_max: 15, audio_total_duration_max: 15 } },
    selectedModeEnabled: true, activeTab: 'reference', mode: 'reference', reference_prompt: '图片1控制风格，视频1控制镜头，音频1保留环境声',
    ratio: '16:9', resolution: '768p', duration: 5, quantity: 1,
    references: [
      { media_id: 'image-1', media_type: 'image', position: 1, duration: 0 },
      { media_id: 'video-1', media_type: 'video', position: 2, duration: 5 },
      { media_id: 'audio-1', media_type: 'audio', position: 3, duration: 5 },
    ],
  } });
  assert.equal(page.generationReady(), true);
  await page.refreshQuote();
  assert.equal(quoteCalls, 1);
  assert.equal(page.data.quoteReady, true);
});

test('restoring an id-only frame draft fetches owned media metadata for its preview', async () => {
  const page = instance(loadPage({
    getDraft: async () => ({ draft_id: 'draft-frame', revision: 1, mode: 'first_frame', prompt: '首帧生成', first_frame_media_id: 'frame-1', last_frame_media_id: '', references: [], ratio: 'adaptive', resolution: '768p', duration: 5, quantity: 1 }),
    getMedia: async mediaID => ({ media_id: mediaID, media_type: 'image', url: 'https://example.com/frame.jpg', name: '真实首帧' }),
  }), { data: { capabilities: { ratios: ['adaptive'], resolutions: ['768p'] }, modeOptions: [{ code: 'first_frame', enabled: true }] }, scheduleAutoQuote() {} });
  page._editVersion = 0;
  page._tabStates = {};
  await page.restoreDraft('draft-frame', 1);
  assert.equal(page.data.first_frame_media_id, 'frame-1');
  assert.equal(page.data.firstFrame.preview_url, 'https://example.com/frame.jpg');
});

test('late frame metadata cannot overwrite an edited draft', async () => {
  let resolveMedia;
  const page = instance(loadPage({
    getDraft: async () => ({ draft_id: 'draft-late', revision: 1, mode: 'first_frame', prompt: '旧内容', first_frame_media_id: 'old-frame', references: [], ratio: 'adaptive', resolution: '768p', duration: 5, quantity: 1 }),
    getMedia: () => new Promise(resolve => { resolveMedia = resolve; }),
  }), { data: { capabilities: { ratios: ['adaptive'], resolutions: ['768p'] }, modeOptions: [{ code: 'first_frame', enabled: true }] }, scheduleAutoQuote() {} });
  page._editVersion = 0;
  page._tabStates = {};
  const restoring = page.restoreDraft('draft-late', 1);
  await Promise.resolve();
  await Promise.resolve();
  page._editVersion = 1;
  resolveMedia({ media_id: 'old-frame', media_type: 'image', url: 'https://example.com/late.jpg' });
  await restoring;
  assert.notEqual(page.data.firstFrame.preview_url, 'https://example.com/late.jpg');
});

test('draft payload only contains the active branch and keeps server parameter values unchanged', () => {
  const page = instance(loadPage(), { data: {
    activeTab: 'reference', mode: 'reference', prompt: '不应提交', reference_prompt: '参考描述',
    first_frame_media_id: 'old-frame', last_frame_media_id: 'old-tail',
    references: [{ media_id: 'ref-1', media_type: 'image', purpose: '风格', position: 1 }],
    ratio: '16:9', resolution: '2k', duration: 8, quantity: 1,
  } });
  const reference = page.draftInput();
  assert.equal(reference.prompt, '');
  assert.equal(reference.first_frame_media_id, '');
  assert.equal(reference.last_frame_media_id, '');
  assert.equal(reference.resolution, '2k');
  page.data.mode = 'text';
  page.data.prompt = '文生描述';
  assert.deepEqual(page.draftInput().references, []);
  assert.equal(page.draftInput().reference_prompt, '');
});

test('saving a draft does not require generation-ready inputs', async () => {
  let savedInput;
  const page = instance(loadPage({ createDraft: async input => { savedInput = input; return { draft_id: 'draft-empty', revision: 1 }; } }), {
    data: { mode: 'text', prompt: '', name: '未完成草稿', ratio: '16:9', resolution: '768P', duration: 5, quantity: 1, references: [] },
  });
  await page.saveDraft();
  assert.equal(savedInput.prompt, '');
  assert.equal(page.data.draft_id, 'draft-empty');
});

test('an unpriced workspace still saves a valid new reference draft', async () => {
  let savedInput;
  const page = instance(loadPage({
    capabilities: async () => ({ enabled: false, resolutions: [], durations_by_resolution: {}, modes: [] }),
    createDraft: async input => { savedInput = input; return { draft_id: 'offline-new', revision: 1 }; },
  }), { options: { kind: 'reference' }, _tabStates: {} });
  await page.load();
  await page.saveDraft();
  assert.equal(savedInput.mode, 'reference');
  assert.equal(savedInput.resolution, '768p');
  assert.ok(savedInput.duration >= 4 && savedInput.duration <= 15);
  assert.equal(page.data.quoteReady, false);
});

test('ratio labels explain adaptive behavior without changing provider values', () => {
  const rules = require('../miniprogram/utils/ai-video-studio');
  assert.deepEqual(rules.ratioLabelsForMode('first_frame', ['adaptive']), ['跟随首帧']);
  assert.deepEqual(rules.ratioLabelsForMode('first_last_frame', ['adaptive']), ['跟随首帧']);
  assert.deepEqual(rules.ratioLabelsForMode('reference', ['16:9', 'adaptive']), ['16:9', '智能适配']);
  const page = instance(loadPage(), { data: { capabilities: { ratios: ['16:9', 'adaptive'] }, resolution: '768p' } });
  assert.deepEqual(page.parameterState(page.data.capabilities, 'reference', '768p', { ratio: 'adaptive', duration: 5, quantity: 1 }).ratioOptions, ['16:9', 'adaptive']);
  assert.deepEqual(page.parameterState(page.data.capabilities, 'reference', '768p', { ratio: 'adaptive', duration: 5, quantity: 1 }).ratioOptionLabels, ['16:9', '智能适配']);
});

test('reference display state counts the provider-visible prompt and remaining capacities', () => {
  const rules = require('../miniprogram/utils/ai-video-studio');
  const limits = { image_max: 3, video_max: 2, audio_max: 2, total_max: 6, video_total_duration_max: 15, audio_total_duration_max: 15 };
  const references = [
    { media_id: 'i1', media_type: 'image', purpose: '保留🌳风格', position: 1 },
    { media_id: 'v1', media_type: 'video', purpose: '参考运镜', duration: 5, position: 2 },
    { media_id: 'a1', media_type: 'audio', purpose: '', duration: 4, position: 3 },
  ];
  const visible = rules.providerVisibleReferencePrompt('庭院漫游', references);
  const state = rules.referenceDisplayState('庭院漫游', references, limits);
  assert.equal(state.referencePromptLength, Array.from(visible).length);
  assert.match(state.referenceAllowanceLabel, /图片2/);
  assert.match(state.referenceAllowanceLabel, /视频1\/10秒/);
  assert.match(state.referenceAllowanceLabel, /音频1\/11秒/);
  const over = rules.referenceDisplayState('界'.repeat(7000), [{ media_id: 'i1', media_type: 'image', purpose: '用途' }], limits);
  assert.ok(over.referencePromptLength > 7000);
  assert.equal(rules.validateCreation({ mode: 'reference', reference_prompt: '界'.repeat(7000), references: [{ media_id: 'i1', media_type: 'image', purpose: '用途' }], ratio: '16:9', resolution: '768p', duration: 5, quantity: 1 }, { reference_limits: limits }).code, 'reference_prompt_total_length');
  const noVideoTime = rules.referenceDisplayState('描述', [{ media_id: 'v1', media_type: 'video', duration: 14 }], Object.assign({}, limits, { media_duration_min: 2 }));
  assert.equal(noVideoTime.referenceRemaining.video, 0);
});

test('reference derived labels refresh through edits, mode switches, restore and capability changes', async () => {
  const draft = {
    draft_id: 'reference-draft', revision: 1, mode: 'reference', reference_prompt: '旧提示',
    references: [{ media_id: 'i1', media_type: 'image', purpose: '旧用途', position: 1 }],
    ratio: 'adaptive', resolution: '768p', duration: 5, quantity: 1,
  };
  const page = instance(loadPage({ getDraft: async () => draft }), { data: {
    capabilities: { ratios: ['adaptive'], resolutions: ['768p'] },
    limits: { image_max: 2, video_max: 1, audio_max: 1, total_max: 4, video_total_duration_max: 15, audio_total_duration_max: 15 },
    modeOptions: [{ code: 'reference', enabled: true }, { code: 'text', enabled: true }],
  }, scheduleAutoQuote() {} });
  page._editVersion = 0;
  page._tabStates = {};
  await page.restoreDraft('reference-draft', 1);
  assert.equal(page.data.ratioLabel, '智能适配');
  assert.match(page.data.referenceAllowanceLabel, /图片1/);
  const before = page.data.referencePromptLength;
  page.updateReferencePurpose({ currentTarget: { dataset: { id: 'i1' } }, detail: { value: '更长的🌳用途' } });
  assert.ok(page.data.referencePromptLength > before);
  page.applyCapabilities({ ratios: ['adaptive'], reference_limits: { image_max: 1, video_max: 0, audio_max: 0, total_max: 1, video_total_duration_max: 0, audio_total_duration_max: 0 } }, true);
  assert.match(page.data.referenceAllowanceLabel, /图片0/);
  page._tabStates.creation = page.defaultTab('creation');
  page.switchTab({ currentTarget: { dataset: { tab: 'creation' } } });
  page.applyMaterial('first_frame', { media_id: 'frame-1', media_type: 'image' });
  assert.equal(page.data.ratioLabel, '跟随首帧');
});

test('capability failure still restores the existing draft and retries without resetting edits', async () => {
  let capsReads = 0, savedInput, creates = 0, quotes = 0;
  const page = instance(loadPage({
    capabilities: async () => {
      if (++capsReads === 1) throw new Error('network');
      return { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] }, modes: [{ code: 'reference', enabled: true }] };
    },
    getDraft: async () => ({ draft_id: 'draft-2k', revision: 3, mode: 'reference', reference_prompt: '旧描述', resolution: '2k', duration: 8, ratio: '1:1', quantity: 1 }),
    createDraft: async () => { creates++; },
    updateDraft: async (id, input) => { savedInput = { id, ...input }; return { draft_id: id, revision: 4 }; },
    quote: async () => { quotes++; },
  }), { options: { draft_id: 'draft-2k' }, _tabStates: {} });
  await page.load();
  assert.match(page.data.loadError, /无法读取生成状态/);
  assert.equal(page.data.draft_id, 'draft-2k');
  assert.equal(page.data.resolution, '2k');
  assert.equal(page.data.duration, 8);
  assert.equal(page.data.ratio, '1:1');
  page.inputField({ currentTarget: { dataset: { field: 'reference_prompt' } }, detail: { value: '正在编辑的新描述' } });
  await page.retryCapabilities();
  assert.equal(page.data.loadError, '');
  assert.equal(page.data.reference_prompt, '正在编辑的新描述');
  assert.equal(page.data.quoteReady, false);
  await page.saveDraft();
  assert.equal(savedInput.id, 'draft-2k');
  assert.equal(savedInput.expected_revision, 3);
  assert.equal(savedInput.reference_prompt, '正在编辑的新描述');
  assert.equal(savedInput.resolution, '2k');
  assert.equal(savedInput.duration, 8);
  assert.equal(creates, 0);
  assert.equal(quotes, 0);
});

test('a missing existing draft cannot be accidentally saved as a new draft', async () => {
  let creates = 0;
  const page = instance(loadPage({
    capabilities: async () => ({ enabled: false }),
    getDraft: async () => { throw new Error('draft unavailable'); },
    createDraft: async () => { creates++; return { draft_id: 'unexpected' }; },
  }), { options: { draft_id: 'missing-draft' }, _tabStates: {} });
  await page.load();
  assert.equal(await page.saveDraft(), null);
  assert.equal(creates, 0);
  assert.equal(page.data.draftLoadError, '草稿暂时无法恢复');
});

test('manual save is serialized behind an automatic quote write', async () => {
  let creates = 0;
  const page = instance(loadPage({ createDraft: async () => { creates += 1; return { draft_id: 'unexpected', revision: 1 }; } }), {
    data: { quoting: true, mode: 'text', prompt: '', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1, references: [] },
  });
  assert.equal(await page.saveDraft(), null);
  assert.equal(creates, 0);
});

test('an automatic quote response is discarded when the editor changes while it is in flight', async () => {
  let resolveQuote;
  const quotePromise = new Promise(resolve => { resolveQuote = resolve; });
  const page = instance(loadPage({ quote: () => quotePromise }), {
    data: { capabilities: { enabled: true, modes: [{ code: 'text', enabled: true }] }, selectedModeEnabled: true, mode: 'text', prompt: '原描述', ratio: '16:9', resolution: '768P', duration: 5, quantity: 1, references: [] },
  });
  page._editVersion = 1;
  const pending = page.refreshQuote();
  await Promise.resolve();
  page.inputField({ currentTarget: { dataset: { field: 'prompt' } }, detail: { value: '新描述' } });
  resolveQuote({ quote_id: 'late', expires_at: '2999-01-01T00:00:00Z' });
  await pending;
  assert.equal(page.data.quote, null);
  assert.equal(page.data.quoting, false);
});

test('a disabled generation mode shows its reason and can still save a draft', async () => {
  const page = instance(loadPage(), { data: {
    capabilities: { enabled: true },
    mode: 'reference',
    modeOptions: [{ code: 'reference', enabled: false, disabled_reason: '参考素材暂不可用' }],
    selectedModeEnabled: false,
    reference_prompt: '原描述',
  } });
  const saved = await page.saveDraft();
  assert.equal(saved.draft_id, 'draft-1');
  assert.equal(page.data.reference_prompt, '原描述');
  assert.equal(page.data.quoteReady, false);
  assert.equal(page.data.quoteHint, '参考素材暂不可用');
});

test('generation-ready edits debounce automatic server quotes', async () => {
  let quoteCalls = 0;
  const page = instance(loadPage({ quote: async () => { quoteCalls += 1; return { quote_id: 'auto', total_stones: 12, expires_at: '2999-01-01T00:00:00Z' }; } }), {
    data: { capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] } }, modeOptions: [{ code: 'text', enabled: true }], selectedModeEnabled: true, mode: 'text', prompt: '可生成的画面', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1, references: [] },
  });
  const originalSetTimeout = global.setTimeout;
  const originalClearTimeout = global.clearTimeout;
  let scheduled;
  global.setTimeout = callback => { scheduled = callback; return 1; };
  global.clearTimeout = () => {};
  try {
    page.inputField({ currentTarget: { dataset: { field: 'prompt' } }, detail: { value: '修改后的画面' } });
    assert.equal(quoteCalls, 0);
    await scheduled();
    assert.equal(quoteCalls, 1);
    assert.equal(page.data.quote.total_stones, 12);
    assert.equal(page.data.quoteReady, true);
  } finally {
    global.setTimeout = originalSetTimeout;
    global.clearTimeout = originalClearTimeout;
  }
});

test('quote failure retains the saved draft identity so retry updates instead of creating again', async () => {
  let creates = 0;
  let updates = 0;
  let quotes = 0;
  const page = instance(loadPage({
    createDraft: async () => { creates += 1; return { draft_id: 'draft-retained', revision: 1 }; },
    updateDraft: async (_id, input) => { updates += 1; return { draft_id: 'draft-retained', revision: input.expected_revision + 1 }; },
    quote: async () => { quotes += 1; if (quotes === 1) throw new Error('临时失败'); return { quote_id: 'retry-ok', total_stones: 8, expires_at: '2999-01-01T00:00:00Z' }; },
  }), { data: { capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] } }, selectedModeEnabled: true, mode: 'text', prompt: '庭院镜头', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1, references: [] } });
  await page.refreshQuote();
  assert.equal(page.data.draft_id, 'draft-retained');
  assert.equal(page.data.revision, 1);
  await page.refreshQuote();
  assert.equal(creates, 1);
  assert.equal(updates, 1);
  assert.equal(page.data.quoteReady, true);
});

test('dragging the duration slider previews the priced 768P range through 30 seconds and commits the price change on release', () => {
  let quotesScheduled = 0;
  const page = instance(loadPage(), { scheduleAutoQuote() { quotesScheduled += 1; } });
  const capabilities = {
    resolutions: ['768p'],
    durations_by_resolution: { '768p': Array.from({ length: 27 }, (_, index) => index + 4) },
  };
  const parameters = page.parameterState(capabilities, 'text', '768p', { duration: 5 });
  Object.assign(page.data, parameters, { capabilities, quote: { quote_id: 'q' }, quoteReady: true });
  assert.deepEqual(page.data.durationOptions, Array.from({ length: 27 }, (_, index) => index + 4));
  page.previewDuration({ detail: { value: 26 } });
  assert.equal(page.data.durationPreviewLabel, '30秒');
  assert.equal(page.data.duration, 5);
  assert.equal(quotesScheduled, 0);
  page.finishDurationDrag();
  assert.equal(page.data.duration, 30);
  assert.equal(page.data.durationPreviewLabel, '');
  assert.equal(page.data.quote, null);
  assert.equal(quotesScheduled, 1);
  page.commitDuration({ detail: { value: 0 } });
  assert.equal(page.data.duration, 4);
  assert.equal(quotesScheduled, 2);
});

test('duration tiers are server-priced, resolution-capped, sorted and shared by all three creation modes', () => {
  const page = instance(loadPage());
  const capabilities = {
    resolutions: ['768p', '2k'],
    durations_by_resolution: {
      '768p': [30, 7, 4, 15, 31, 7, 3, '20'],
      '2k': [15, 10, 4, 16, 10],
    },
  };
  for (const mode of ['text', 'first_frame', 'reference']) {
    assert.deepEqual(page.parameterState(capabilities, mode, '768p', { duration: 5 }).durationOptions, [4, 7, 15, 30]);
    assert.deepEqual(page.parameterState(capabilities, mode, '2k', { duration: 5 }).durationOptions, [4, 10, 15]);
  }
});

test('switching a 30-second draft to 2K falls back to the highest priced compliant tier and invalidates its quote', () => {
  let quotesScheduled = 0;
  const capabilities = {
    resolutions: ['768p', '2k'],
    durations_by_resolution: { '768p': [4, 15, 30], '2k': [4, 8, 12] },
  };
  const page = instance(loadPage(), {
    data: Object.assign({ capabilities, mode: 'reference', quote: { quote_id: 'old' }, quoteReady: true },
      loadPage().parameterState(capabilities, 'reference', '768p', { duration: 30 })),
    scheduleAutoQuote() { quotesScheduled += 1; },
  });
  page.changeSetting({ currentTarget: { dataset: { field: 'resolution' } }, detail: { value: 1 } });
  assert.equal(page.data.resolution, '2k');
  assert.equal(page.data.duration, 12);
  assert.equal(page.data.quote, null);
  assert.equal(page.data.quoteReady, false);
  assert.equal(quotesScheduled, 1);
});

test('the duration slider uses only available tiers and preserves a legacy duration without allowing a stale quote', () => {
  const page = instance(loadPage());
  const capabilities = { resolutions: ['768p'], durations_by_resolution: { '768p': [15, 7, 4] } };
  const parameters = page.parameterState(capabilities, 'text', '768p', { duration: 20 }, true);
  assert.deepEqual(parameters.durationOptions, [4, 7, 15]);
  assert.equal(parameters.duration, 20);
  assert.equal(parameters.durationIndex, 2);
  assert.equal(parameters.durationLabel, '20秒');
  assert.equal(parameters.durationRetired, true);
  assert.equal(parameters.durationReplacementLabel, '15秒');
  Object.assign(page.data, parameters, { capabilities });
  assert.equal(page.pricedParametersAvailable(), false);
});

test('a retired duration with one priced tier has a direct replacement action', () => {
  let quotesScheduled = 0;
  const page = instance(loadPage(), { scheduleAutoQuote() { quotesScheduled += 1; } });
  const capabilities = { resolutions: ['768p'], durations_by_resolution: { '768p': [8] } };
  Object.assign(page.data, page.parameterState(capabilities, 'first_frame', '768p', { duration: 20 }, true), {
    capabilities, quote: { quote_id: 'old' }, quoteReady: true,
  });
  assert.equal(page.data.durationRetired, true);
  assert.equal(page.data.durationReplacementLabel, '8秒');
  page.selectPricedDuration();
  assert.equal(page.data.duration, 8);
  assert.equal(page.data.durationRetired, false);
  assert.equal(page.data.durationReplacementLabel, '');
  assert.equal(page.data.quote, null);
  assert.equal(page.data.quoteReady, false);
  assert.equal(quotesScheduled, 1);
});

test('missing or empty server duration tiers expose no priced option and cannot be quoted', () => {
  const page = instance(loadPage());
  for (const capabilities of [
    { resolutions: ['768p'] },
    { resolutions: ['768p'], durations_by_resolution: {} },
    { resolutions: ['768p'], durations_by_resolution: { '768p': [] } },
  ]) {
    for (const mode of ['text', 'first_frame', 'reference']) {
      const parameters = page.parameterState(capabilities, mode, '768p', { duration: 5 });
      assert.deepEqual(parameters.durationOptions, []);
      assert.equal(parameters.durationLabel, '待配置');
      assert.equal(parameters.durationRetired, false);
      Object.assign(page.data, parameters, { capabilities });
      assert.equal(page.pricedParametersAvailable(), false);
    }
  }
});

test('the editor does not expose saleable duration tiers before capabilities load', () => {
  assert.deepEqual(loadPage().data.durationOptions, []);
  assert.equal(loadPage().data.durationLabel, '待配置');
});

test('switching resolution replaces the quoted draft and submits its new duration in every mode', async () => {
  const capabilities = {
    enabled: true, resolutions: ['768p', '2k'],
    durations_by_resolution: { '768p': [5, 15, 30], '2k': [5, 15] },
  };
  for (const mode of ['text', 'first_frame', 'first_last_frame', 'reference']) {
    const drafts = [], submitted = [];
    const save = input => {
      drafts.push(input);
      return { draft_id: 'draft', revision: drafts.length };
    };
    const page = instance(loadPage({
      createDraft: save,
      updateDraft: (_id, input) => save(input),
      quote: async ({ expected_revision }) => ({
        quote_id: 'q' + expected_revision, total_stones: drafts[expected_revision - 1].duration * 2,
        expires_at: '2999-01-01T00:00:00Z',
      }),
      createBatch: async input => { submitted.push(input); return { batch_id: 'batch' }; },
    }), { data: {
      capabilities, mode, selectedModeEnabled: true, prompt: '镜头向庭院推进', reference_prompt: '参考庭院材质',
      first_frame_media_id: mode.includes('frame') ? 'first' : '', last_frame_media_id: mode === 'first_last_frame' ? 'last' : '',
      references: mode === 'reference' ? [{ media_id: 'ref', media_type: 'image', position: 1 }] : [],
    }, scheduleAutoQuote() {} });
    Object.assign(page.data, page.parameterState(capabilities, mode, '768p', { duration: 30 }));
    await page.refreshQuote();
    assert.equal(page.data.quote?.total_stones, 60, mode);
    page.changeSetting({ currentTarget: { dataset: { field: 'resolution' } }, detail: { value: 1 } });
    await page.generateVideo();
    assert.equal(submitted.length, 0, mode);
    await page.refreshQuote();
    assert.equal(page.data.quote?.total_stones, 30, mode);
    await page.generateVideo();
    assert.deepEqual(drafts.map(draft => [draft.mode, draft.resolution, draft.duration]),
      [[mode, '768p', 30], [mode, '2k', 15]]);
    assert.deepEqual(submitted.map(input => [input.quote_id, input.expected_revision]), [['q2', 2]]);
  }
});

test('one generate click shows the submitted batch in place without another quote request', async () => {
  let quoteCalls = 0;
  let batchCalls = 0;
  const page = instance(loadPage({
    quote: async () => { quoteCalls += 1; },
    createBatch: async () => { batchCalls += 1; return { batch_id: 'batch-direct' }; },
  }), { data: { capabilities: { enabled: true, resolutions: ['768p'], durations_by_resolution: { '768p': [5] } }, selectedModeEnabled: true, draft_id: 'draft-1', revision: 2, mode: 'text', prompt: '庭院慢推镜头', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1, references: [] } });
  const rules = require(rulesPath);
  page.data.quote = { quote_id: 'quote-current', client_fingerprint: rules.billableFingerprint(page.draftInput()), expires_at: '2999-01-01T00:00:00Z' };
  page.data.quoteReady = true;
  global.wx = { redirectTo() { assert.fail('submission should stay in the editor'); } };
  try { await page.generateVideo(); } finally { delete global.wx; }
  assert.equal(quoteCalls, 0);
  assert.equal(batchCalls, 1);
  assert.equal(page.data.inlineBatchId, 'batch-direct');
  assert.equal(page.data.quoteReady, false);
  assert.equal(page.data.submissionUncertain, false);
  await page.generateVideo();
  assert.equal(batchCalls, 1);
});

test('unknown submission state survives edits and tab switches and blocks another paid batch', async () => {
  let batchCalls = 0;
  const page = instance(loadPage({ createBatch: async () => { batchCalls += 1; return { id: 'duplicate' }; } }), { data: {
    capabilities: { enabled: true }, selectedModeEnabled: true, submissionUncertain: true,
    activeTab: 'creation', mode: 'text', prompt: '原描述', ratio: '16:9', resolution: '768p', duration: 5, quantity: 1, references: [],
  } });
  page._tabStates = {};
  page.inputField({ currentTarget: { dataset: { field: 'prompt' } }, detail: { value: '新描述' } });
  assert.equal(page.data.submissionUncertain, true);
  page.switchTab({ currentTarget: { dataset: { tab: 'reference' } } });
  assert.equal(page.data.submissionUncertain, true);
  await page.generateVideo();
  assert.equal(batchCalls, 0);
  assert.match(page.data.error, /创作记录/);
});

test('recovery uses the durable submission without another quote or a new key', async () => {
  const requests = [];
  const page = instance(loadPage({
    pendingSubmission: () => ({ quote_id: 'original-quote', idempotency_key: 'original-key' }),
    createBatch: async input => { requests.push(input); return { batch_id: 'recovered-batch' }; },
  }), { data: { submissionUncertain: true } });
  global.wx = { redirectTo() { assert.fail('submission should stay in the editor'); } };
  try { await page.recoverSubmission(); } finally { delete global.wx; }
  assert.deepEqual(requests, [{ quote_id: 'original-quote', idempotency_key: 'original-key' }]);
  assert.equal(page.data.inlineBatchId, 'recovered-batch');
  assert.equal(page.data.submissionUncertain, false);
});

test('recovering a different batch never detaches the draft currently being edited', async () => {
  const page = instance(loadPage({
    pendingSubmission: () => ({ quote_id: 'original-quote', idempotency_key: 'original-key' }),
    getSubmission: async () => ({ batch_id: 'batch-old', draft_id: 'draft-old' }),
  }), { data: { draft_id: 'draft-current', revision: 3, submissionUncertain: true }, scheduleAutoQuote() {} });
  page.options = { draft_id: 'draft-current' };
  await page.checkSubmission();
  assert.equal(page.data.inlineBatchId, 'batch-old');
  page.closeInlineResult();
  assert.equal(page.data.draft_id, 'draft-current');
  assert.equal(page.data.revision, 3);
  assert.equal(page.options.draft_id, 'draft-current');
});

test('opening another draft leaves unsaved edits in place when the designer cancels', async () => {
  let restored = false;
  const page = instance(loadPage(), {
    data: { libraryTab: 'drafts', libraryItems: [{ id: 'draft-new' }], draft_id: 'draft-current', prompt: '尚未保存' },
    restoreDraft() { restored = true; },
  });
  page._editVersion = 2;
  page._savedEditVersion = 1;
  global.wx = { showModal({ success }) { success({ confirm: false }); } };
  try {
    await page.selectLibraryItem({ currentTarget: { dataset: { index: 0 } } });
  } finally {
    delete global.wx;
  }
  assert.equal(restored, false);
  assert.equal(page.data.draft_id, 'draft-current');
  assert.equal(page.data.prompt, '尚未保存');
});

test('definite recovery rejection unlocks editing without discarding the prompt', async () => {
  let pending = { quote_id: 'expired', idempotency_key: 'original-key' };
  const page = instance(loadPage({
    pendingSubmission: () => pending,
    createBatch: async () => { pending = null; throw Object.assign(new Error('报价已过期'), { statusCode: 410 }); },
  }), { data: { submissionUncertain: true, prompt: '需要保留的画面描述' }, scheduleAutoQuote() {} });
  await page.recoverSubmission();
  assert.equal(page.data.submissionUncertain, false);
  assert.equal(page.data.prompt, '需要保留的画面描述');
  assert.match(page.data.error, /过期/);
});

test('opening an unresolved editor only queries and never creates a paid batch automatically', async () => {
  let submitted = 0;
  let queried = 0;
  const page = instance(loadPage({
    pendingSubmission: () => ({ quote_id: 'quote-A', idempotency_key: 'key-A' }),
    getSubmission: async () => { queried += 1; throw Object.assign(new Error('未找到任务'), { statusCode: 404 }); },
    createBatch: async () => { submitted += 1; },
  }), { data: { submissionUncertain: true } });
  await page.checkSubmission();
  assert.equal(queried, 1);
  assert.equal(submitted, 0);
  assert.equal(page.data.submissionUncertain, true);
  assert.match(page.data.notice, /原请求/);
});

test('opening creation records preserves this editor and supports returning to its draft', () => {
  const page = instance(loadPage(), { data: { draft_id: 'draft /1', prompt: '尚未保存', inlineBatchId: 'batch-current' } });
  let navigation;
  global.wx = { navigateTo(options) { navigation = options; } };
  try {
    page.openRecords();
  } finally {
    delete global.wx;
  }
  assert.equal(navigation.url, '/pages/aivideostudio/records?return_draft_id=draft%20%2F1');
  assert.equal(page.data.prompt, '尚未保存');
  assert.equal(page.data.inlineBatchId, 'batch-current');
});

test('record navigation safely falls back to the task sheet when the page stack is full', () => {
  const page = instance(loadPage(), { data: { prompt: '继续编辑' } });
  let fallbackTab;
  page.openLibrary = tab => { fallbackTab = tab; };
  global.wx = { navigateTo({ url, fail }) {
    assert.equal(url, '/pages/aivideostudio/records');
    fail({ errMsg: 'navigateTo:fail webview count limit' });
  } };
  try {
    page.openRecords();
  } finally {
    delete global.wx;
  }
  assert.equal(fallbackTab, 'batches');
  assert.equal(page.data.prompt, '继续编辑');
});

test('editor markup follows the confirmed two-tab workspace with the connected AI polish entry', () => {
  const root = path.resolve(__dirname, '../miniprogram/pages/aivideostudio');
  const markup = fs.readFileSync(path.join(root, 'generate.wxml'), 'utf8');
  const style = fs.readFileSync(path.join(root, 'generate.wxss'), 'utf8');
  const config = JSON.parse(fs.readFileSync(path.join(root, 'generate.json'), 'utf8'));
  assert.equal(config.navigationBarTitleText, 'AI 视频');
  assert.match(markup, />文生 \/ 图生</);
  assert.match(markup, />参考生视频</);
  assert.doesNotMatch(markup, /material-sheet|我的素材/);
  assert.match(markup, /data-type="image"[^>]+bindtap="chooseMaterial"/);
  assert.equal((markup.match(/bindtap="chooseReferenceMaterial"/g) || []).length, 1);
  assert.doesNotMatch(markup, /data-target="reference"[^>]+bindtap="chooseMaterial"/);
  assert.match(markup, /我的提示词/);
  assert.match(markup, /inline-result/);
  assert.ok(markup.indexOf('prompt-box') < markup.indexOf('画面素材'));
  assert.doesNotMatch(markup, /MiniMax|新建创作|<navigator/);
  assert.match(markup, /创作记录/);
  assert.match(markup, /AI 润色/);
  assert.match(markup, /bindtap="startPolish"/);
  assert.doesNotMatch(markup, /bindtap="polishUnavailable"/);
  assert.match(markup, />生成视频</);
  assert.match(markup, /class="draft-save"[^>]+disabled="[^"]*choosingMedia \|\| uploadingMedia/);
  assert.match(markup, /class="quote-button"[^>]+disabled="[^"]*choosingMedia \|\| uploadingMedia/);
  assert.doesNotMatch(markup, /查看报价|确认并生成/);
  assert.match(markup, /<video/);
  assert.match(markup, /display_index/);
  assert.match(markup, /mini-icon[^>]+chevron-left/);
  assert.match(markup, /<slider[^\n]+bindchanging="previewDuration"[^\n]+bindchange="commitDuration"/);
  assert.match(markup, /原时长已停用，请重新选择/);
  assert.match(markup, /bindtap="selectPricedDuration"/);
  assert.doesNotMatch(style, /linear-gradient|radial-gradient/);
  assert.match(style, /#f8f4eb/i);
  assert.match(style, /#965a32/i);
  assert.match(style, /\.frame-slot::before\s*\{[^}]*padding-top:\s*56\.25%/);
  assert.match(style, /\.reference-add\s*\{[^}]*min-height:\s*80rpx/);
  const referenceAdd = markup.indexOf('class="reference-add"');
  assert.ok(referenceAdd >= 0 && referenceAdd < markup.indexOf('class="reference-list"'));
  assert.equal((markup.match(/wx:for="{{references}}"/g) || []).length, 1, 'all material types render in their original order');
  assert.match(style, /\.reference-row\s*\{[^}]*display:\s*flex/);
  assert.match(markup, /range="{{ratioOptionLabels}}"/);
  assert.match(markup, /referencePromptLength/);
  assert.match(style, /\.frame-image,\.frame-empty\s*\{[^}]*position:\s*absolute[^}]*inset:\s*0/);
  const footer = markup.indexOf('class="bottom-bar"');
  assert.ok(footer > markup.indexOf('class="draft-row"'));
  assert.ok(footer < markup.indexOf('bindtap="openRecords"'));
  assert.ok(footer < markup.indexOf('bindtap="saveDraft"'));
  assert.match(markup, /class="frame-label">首帧图片/);
  assert.match(markup, /class="frame-label">尾帧图片/);
  assert.equal((markup.match(/catchtap="previewFrame"/g) || []).length, 2);
  assert.equal((markup.match(/catchtap="removeFrame"/g) || []).length, 2);
});
