'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');
const plain = value => JSON.parse(JSON.stringify(value));
const id = (prefix, n) => prefix + '_' + n.toString(16).padStart(32, '0');
const run = n => id('run', n), conv = id('conv', 1), att = n => id('att', n), art = n => id('art', n);
const tick = () => new Promise(resolve => setImmediate(resolve));
function deferred() { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; }
let requestSequence = 0;
function snapshot(n = 1, patch = {}) {
  return Object.assign({ task_no: run(n), conversation_id: conv, title: '别墅设计方案', status: 'completed', model_code: 'model_a', created_at: '2026-11-26T10:00:00Z', last_event_id: '9007199254740993',
    user_message: { role: 'user', content_text: '根据PDF生成方案' }, assistant_message: { role: 'assistant', content_text: '方案已生成。' },
    attachments: [1, 2].map(i => ({ attachment_id: att(i), file_name: '参考' + i + '.png', file_kind: 'image', preview_url: 'https://example.invalid/input' + i, file_size: 100 })),
    steps: [{ step_code: 'read_files', step_name: '读取资料', status: 'completed', progress: 100 }],
    artifacts: [{ artifact_id: art(n), task_no: run(n), child_task_no: 'agt_' + String(n).repeat(28), download_image_index: 1, image_index: 2, version_no: 1, title: '方案图', preview_url: 'https://example.invalid/preview-old', thumbnail_url: 'https://example.invalid/thumb' }],
    source_artifact: null, usage: { input_tokens: 10, output_tokens: 20, unknown: false }, retryable: false, cancel_requested: false }, patch);
}
function harness(kind, extension, overrides = {}, store) {
  const storage = store || new Map([['token', 'token-1'], ['userInfo', { id: 1, token: 'token-1' }]]);
  const calls = { create: [], cancel: [], getRun: [], list: [], conversation: [], projectContext: [], preferences: [], savePreference: [], deletePreference: [], redirects: [], navigation: [], toasts: [], clipboard: [], previews: [], actionSheets: [], patches: [], watchers: [], downloads: [], documents: [] };
  let definition, failWrites = false;
  const wx = {
    getStorageSync(key) { const value = storage.get(key); return value && typeof value === 'object' ? plain(value) : value; },
    setStorageSync(key, value) { if (failWrites) throw new Error('disk full'); storage.set(key, plain(value)); },
    removeStorageSync(key) { storage.delete(key); },
    redirectTo: value => calls.redirects.push(value), navigateTo: value => calls.navigation.push(value), switchTab: value => calls.navigation.push(value),
    showToast: value => calls.toasts.push(value), setClipboardData: value => calls.clipboard.push(value.data),
    showModal({success}) { success({confirm:true}); },
    previewImage(value) { calls.previews.push(value); if (value.success) value.success({}); }, showActionSheet(value) { calls.actionSheets.push(value); }, stopPullDownRefresh() {}, pageScrollTo() {},
  };
  const api = {
    listModels: () => overrides.listModels ? overrides.listModels() : Promise.resolve({ models: [{ model_code: 'model_a', display_name: '模型A' }, { model_code: 'model_b', display_name: '模型B' }], default_model_code: 'model_a' }),
    getRun(no) { calls.getRun.push(no); return overrides.getRun ? overrides.getRun(no) : Promise.resolve(snapshot(Number(no.slice(-1)))); },
    getConversation(no, query) { calls.conversation.push({ no, query: plain(query) }); return overrides.getConversation ? overrides.getConversation(no, query) : Promise.resolve({ runs: [], messages: [], next_cursor: '', has_more: false }); },
    listConversations(query) { calls.list.push(plain(query)); return overrides.listConversations ? overrides.listConversations(query) : Promise.resolve({ items: [], next_cursor: '', has_more: false }); },
    createRun(body) { calls.create.push(plain(body)); return overrides.createRun ? overrides.createRun(body) : Promise.resolve({ task_no: run(9), conversation_id: conv }); },
    searchTemplates: overrides.searchTemplates, listPreferences: overrides.listPreferences,
    savePersonalPreference: overrides.savePersonalPreference, deletePersonalPreference: overrides.deletePersonalPreference,
    getNotificationSettings: overrides.getNotificationSettings,
    subscribeRun: overrides.subscribeRun,
    previewMaterials: (...args) => overrides.previewMaterials(...args),
    listMaterialVersions: (...args) => overrides.listMaterialVersions(...args),
    saveMaterialVersion: (...args) => overrides.saveMaterialVersion(...args),
    checkMaterials(cid, slots) { return overrides.checkMaterials(cid, slots); },
    confirmImages(no, quote) { return overrides.confirmImages(no, quote); },
    cancelRun(no) { calls.cancel.push(no); return overrides.cancelRun ? overrides.cancelRun(no) : Promise.resolve({ status: 'cancel_requested' }); },
    deleteAttachment(id) { calls.removed = id; return Promise.resolve({}); },
    getProjectContext(no) { calls.projectContext.push(no); return overrides.getProjectContext ? overrides.getProjectContext(no) : Promise.reject(Object.assign(new Error('not bound'), { statusCode: 404 })); },
    listProjectPreferences(projectId) { calls.preferences.push(projectId); return overrides.listProjectPreferences ? overrides.listProjectPreferences(projectId) : Promise.resolve({ items: [] }); },
    saveProjectPreference(projectId, key, value) { calls.savePreference.push({ projectId, key, value: plain(value) }); return overrides.saveProjectPreference ? overrides.saveProjectPreference(projectId, key, value) : Promise.resolve({ key, value }); },
    deleteProjectPreference(projectId, key) { calls.deletePreference.push({ projectId, key }); return overrides.deleteProjectPreference ? overrides.deleteProjectPreference(projectId, key) : Promise.resolve({ deleted: true }); },
    newClientRequestID: () => 'agent_test_request_' + (++requestSequence),
    isUncertainCreateError: error => !error || error.outcome !== 'rejected',
  };
  const stream = { watchRun(options) { const watcher = { options, stops: 0, refreshes: 0, stop() { this.stops++; }, refresh() { this.refreshes++; } }; calls.watchers.push(watcher); return watcher; } };
  let source = fs.readFileSync(path.join(root, 'pages', kind, kind + '.' + extension), 'utf8');
  if (extension === 'ts') source = source.replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
  if (overrides.countBytes) source = "const original = String.prototype.codePointAt; String.prototype.codePointAt = function(i) { countBytes(); return original.call(this, i); };\n" + source;
  vm.runInNewContext(source, { countBytes: overrides.countBytes, wx, console, setTimeout, clearTimeout, Page: value => { definition = value; },
    getCurrentPages: () => overrides.pages || [],
    require(name) {
      if (name.endsWith('/agent-references')) return require(path.join(root, 'utils/agent-references.js'));
      if (name.endsWith('/agent-api')) return api;
      if (name.endsWith('/agent-material-version-panel')) {
        const panel = { exports: {} };
        const code = fs.readFileSync(path.join(root, 'utils/agent-material-version-panel.' + extension), 'utf8').replace(/export \{\};/g, '');
        vm.runInNewContext(code, { module: panel });
        if (!overrides.stageVersions) return panel.exports;
        return {...panel.exports, materialVersionPanel: (...args) => panel.exports.materialVersionPanel(...args, true)};
      }
      if (name.endsWith('/agent-preview-files')) {
        const mod = {exports:{}};
        const code = fs.readFileSync(path.join(root, 'utils/agent-preview-files.' + extension), 'utf8')
          .replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
        vm.runInNewContext(code, { wx, module:mod, setTimeout, clearTimeout });
        return mod.exports;
      }
      if (name.endsWith('/agent-task-state')) return require(path.join(root, 'utils/agent-task-state.js'));
      if (name.endsWith('/agent-stream')) return stream;
      if (name.endsWith('/agent-download')) return { createAgentDownload: options => ({ close() {}, save(item) { calls.downloads.push(plain(item)); }, authorizePhone() {} }) };
      if (name.endsWith('/agent-document')) return { createAgentDocumentViewer: options => ({ close() {}, open(item) { calls.documents.push(plain(item)); }, authorizePhone() {} }) };
      if (name.endsWith('/note-time')) return { formatNoteTime: value => String(value || '') };
      if (name.endsWith('/agent-markdown')) {
        const md = require(path.join(root, 'utils/agent-markdown.js'));
        return { ...md, markdownToPlain(value, ...args) { overrides.onPlain?.(value); return md.markdownToPlain(value, ...args); }, renderMarkdown(value) { overrides.onMarkdown?.(value); return md.renderMarkdown(value); } };
      }
      if (name.endsWith('/agent-detail-input')) return { createDetailInput(options) { calls.input = options; return { choose(kind) { calls.upload = kind; }, voice() { calls.voice = true; }, destroy() { calls.destroyed = true; } }; } };
      if (name === './design-view' || name === './reply-reader') return require(path.join(root, 'pages/agentdetail', name));
      throw new Error('unexpected dependency ' + name);
    },
  }, { filename: kind + '.' + extension });
  const page = Object.assign({}, definition, { data: plain(definition.data), setData(patch) { calls.patches.push(plain(patch)); Object.assign(this.data, patch); } });
  return { page, calls, storage, wx, overrides, failWrites: value => { failWrites = value; },
    deliver(value) { calls.watchers.at(-1).options.onSnapshot(plain(value)); },
  };
}
async function ready(h, value = snapshot()) { h.page.onLoad({ task_no: value.task_no, conversation_id: value.conversation_id }); h.deliver(value); await tick(); }
function row(n) { return { conversation_id: id('conv', n), last_run_task_no: run(n), title: '会话' + n, last_run_status: 'completed', last_message_at: '2026-11-26T10:00:00Z', cover_artifact: null }; }

test('detail markup keeps intent as plain text and allows clarification in the existing composer', () => {
  const source = fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxml'), 'utf8');
  assert.match(source, /<text wx:if="\{\{intentSummary\}\}" class="hint">\{\{intentSummary\}\}<\/text>/);
  assert.match(source, /placeholder="继续提问"/);
  assert.match(source, /slot="center"[^>]*bindtap="openRunHistory">甲第 AI 助手/);
  assert.equal(JSON.parse(fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.json'))).navigationBarTitleText, '甲第AI助手');
  assert.doesNotMatch(source, /甲地AI|日常模式|建筑模式/);
  assert.match(source, /打开 PDF 文件/);
  assert.doesNotMatch(source, /打开方案文档|打开方案 PDF/);
  assert.doesNotMatch(source, /intent\.(message|plan|target|constraints)/);
  assert.doesNotMatch(source, /projectMemory \|\| projectMemoryLoading \|\| projectMemoryError/);
  for (const image of source.match(/<image [^>]*data-kind="(?:artifact|document)"[^>]*>/g)) {
    assert.match(image, /bindload="previewLoaded"/);
    assert.match(image, /binderror="previewFailed"/);
  }
});

function intent(plan = {}, decision = 'execute') {
  return { version: 1, decision, message: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL',
    plan: Object.assign({ action: 'generate', workflow: 'image', scope: 'single', target: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL',
      attachment_ids: [att(1)], source_artifact_id: '', analysis_only: false, preserve_structure: false, reuse_style: false,
      style: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL', constraints: ['INTERNAL_METADATA_MUST_NOT_BE_A_LABEL'], expected_output: 'image',
      expected_count: 1, missing_inputs: [], question: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL' }, plan) };
}

function wholeDesign() {
  const output = i => ({ ...snapshot(i).artifacts[0], preview_url: 'https://example.invalid/full-' + i });
  const items = [1, 2, 3, 4].map(i => ({ id: 'D1P' + i, kind: 'color_plan', floor: i + '层', label: i + '层彩平', status: 'completed', artifact: output(i) }));
  for (let i = 1; i <= 23; i++) {
    const room = i === 1 ? '接待区' : i === 2 ? '餐厅' : '房间' + i;
    items.push({ id: 'D1P1R' + i, kind: 'room_render', label: '1层·' + room, floor: '1层', room, plan_id: 'D1P1',
      box: { x: .1, y: .25, width: .2, height: .3 }, status: i === 1 ? 'completed' : i === 2 ? 'running' : 'pending',
      ...(i === 1 ? { artifact: output(5) } : {}) });
  }
  return snapshot(5, { status: 'waiting_child_task', intent: intent({ domain: 'architecture', workflow: 'design_document', expected_output: 'pdf' }),
    user_message: { content_text: '四层都做新宋式设计，每个房间出效果图，最后做成方案册。' }, assistant_message: { content_text: '' },
    attachments: [{ attachment_id: att(1), file_name: '私宅平面图.pdf', file_kind: 'pdf', file_size: 512 }],
    artifacts: [output(5)], design_progress: { items, completed: 5, total: 27 } });
}

test('detail navigation keeps back and supports holding it to return home', () => {
  const markup = fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxml'), 'utf8');
  const start = markup.indexOf('<view class="agent-page">');
  const nav = markup.slice(start, markup.indexOf('</navigation-bar>', start));
  assert.match(nav, /aria-label="返回上一页" bindtap="goBack"[^>]*><mini-icon name="chevron-left"/);
  assert.match(nav, /bindlongpress="goHome"/);
  assert.match(nav, /aria-label="会话记录" bindtap="openRunHistory"/);
  assert.doesNotMatch(nav, /new-chat|newConversation|回首页新建对话/);
});

for (const extension of ['ts', 'js']) {
  test(`${extension}: detail navigation pops one page or switches home without cancelling the running task`, async () => {
    const pages = [{ route: 'pages/agenthistory/agenthistory' }, { route: 'pages/agentdetail/agentdetail' }];
    const h = harness('agentdetail', extension, { pages });
    const events = [];
    h.wx.navigateBack = options => events.push(['back', options.delta]);
    h.wx.switchTab = options => events.push(['home', options.url]);
    await ready(h, wholeDesign());
    h.page.goBack();
    h.page.goHome();
    pages.shift();
    h.page.goBack();
    assert.deepEqual(events, [['back', 1], ['home', '/pages/index/index'], ['home', '/pages/index/index']]);
    assert.deepEqual(h.calls.create, []);
    assert.deepEqual(h.calls.cancel, []);
  });

  test(`${extension}: detail navigation stays available without a task and handles a failed back action`, () => {
    const h = harness('agentdetail', extension, { pages: [{}, {}] });
    h.wx.navigateBack = options => options.fail();
    h.page.goBack();
    assert.equal(h.calls.navigation[0].url, '/pages/index/index');
    h.calls.navigation[0].fail();
    assert.match(h.calls.toasts[0].title, /首页/);
  });

  test(`${extension}: an image revision highlights the source while keeping the original available`, async () => {
    const h = harness('agentdetail', extension), source = wholeDesign();
    const item = source.design_progress.items[1];
    source.intent = intent({ workflow: 'image', action: 'revise', domain: 'architecture', source_artifact_id: art(2) });
    source.source_artifact = item.artifact;
    source.artifacts = [];
    source.design_progress.items = source.design_progress.items.slice(0, 4);
    source.design_progress.total = source.design_progress.completed = 4;
    await ready(h, source);
    assert.equal(h.page.data.designView.feature.id, item.id);
    assert.equal(h.page.data.designRows[1].state, '修改中');
    assert.match(h.page.data.designView.summary, /正在修改2层彩平/);
    assert.equal(h.page.data.designView.completed, 4);
    h.deliver({ ...source, status: 'cancelled' });
    assert.doesNotMatch(h.page.data.designView.summary, /正在修改/);
    assert.equal(h.page.data.designRows[1].state, '已出图');
  });

  test(`${extension}: an archived thumbnail and full plan of another batch renew from their original task`, async () => {
    let count = 0;
    const h = harness('agentdetail', extension, { getRun: () => {
      const first = snapshot(1);
      first.artifacts[0].preview_url = 'https://example.invalid/full-new-' + (++count);
      first.artifacts[0].thumbnail_url = 'https://example.invalid/thumb-new-' + count;
      return Promise.resolve(first);
    } });
    await ready(h); h.page.archiveTurn(); h.page.startRun(run(5)); h.deliver(wholeDesign());
    const data = { task: run(1), kind: 'artifact', id: art(1) };
    await h.page.previewFailed({ currentTarget: { dataset: { ...data, archived: true, url: 'https://example.invalid/thumb' } } });
    assert.equal(h.page.data.turns[0].artifacts[0].thumbnail_url, 'https://example.invalid/thumb-new-1');
    assert.equal(h.page.data.designView.feature.planURL, 'https://example.invalid/full-new-1');
    await h.page.planFailed({ currentTarget: { dataset: { ...data, design: true, url: 'https://example.invalid/full-new-1' } } });
    assert.equal(h.page.data.designView.feature.planURL, 'https://example.invalid/full-new-2');
    assert.deepEqual(h.calls.getRun, [run(1), run(1)]);
    assert.equal(h.calls.create.length, 0);
  });
  test(`${extension}: removing a newly uploaded file releases it, deselecting a prior file only drops the reference`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { intent: intent({}, 'clarify') }));
    h.page.toggleAttachment({ currentTarget: { dataset: { id: att(1) } } });
    assert.equal(h.calls.removed, undefined);
    h.page.chooseFile({ currentTarget: { dataset: { kind: 'file' } } });
    h.calls.input.onAttachment({ attachment_id: att(3), file_name: '额外资料.txt', file_kind: 'text', file_size: 100 });
    await h.page.toggleAttachment({ currentTarget: { dataset: { id: att(3) } } });
    assert.equal(h.calls.removed, att(3));
    assert.deepEqual(plain(h.page.data.selectedAttachmentIDs), [att(2)]);
  });
  test(`${extension}: a queued plan must not silently attach its PDF to a later everyday question`, async () => {
    const h = harness('agentdetail', extension), building = wholeDesign();
    await ready(h, { ...building, status: 'queued', intent: undefined, artifacts: [], design_progress: undefined });
    assert.deepEqual(plain(h.page.data.selectedAttachmentIDs), []);
    h.deliver({ ...building, status: 'completed' });
    h.page.onDraftInput({ detail: { value: '帮我写个周末邀请' } });
    await h.page.submit();
    assert.deepEqual(h.calls.create[0].attachment_ids, []);
    h.deliver(snapshot(9, { attachments: [], artifacts: [], intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer') }));
    assert.equal(h.page.data.designView, null);
    assert.equal(h.page.data.isArchitecture, false);
    assert.equal(h.page.data.compactReply, true);
  });

  test(`${extension}: explicit files survive refresh, loading always ends and copied replies keep their links`, async () => {
    const h = harness('agentdetail', extension), building = wholeDesign();
    await ready(h, { ...building, status: 'queued', intent: undefined, artifacts: [], design_progress: undefined });
    h.page.toggleAttachment({ currentTarget: { dataset: { id: att(1) } } });
    h.page.refreshChat();
    assert.equal(h.page.data.refreshing, true);
    h.deliver({ ...building, status: 'completed', assistant_message: { content_text: '参考[材料表](https://example.org/file)' } });
    assert.equal(h.page.data.refreshing, false);
    assert.deepEqual(plain(h.page.data.selectedAttachmentIDs), [att(1)]);
    h.page.copyAnswer();
    assert.ok(h.calls.clipboard.at(-1).includes('https://example.org/file'));
    h.page.refreshChat();
    h.calls.watchers.at(-1).options.onError({ recoverable: true, message: '网络异常' });
    assert.equal(h.page.data.refreshing, false);
    h.page.onDraftInput({ detail: { value: '参考这个文件' } }); await h.page.submit();
    h.deliver(snapshot(9));
    h.page.copyAnswer({ currentTarget: { dataset: { task: run(5) } } });
    assert.ok(h.calls.clipboard.at(-1).includes('https://example.org/file'));
  });
  test(`${extension}: cross-batch progress, selection and same-page plan are anchored to the current intent`, async () => {
    const h = harness('agentdetail', extension);
    const design = wholeDesign();
    await ready(h, design);
    const { designView: view } = h.page.data;
    assert.equal(view.total, 27);
    assert.equal(view.completed, 5);
    assert.deepEqual(plain(view.stages.map(row => row.value)), ['4 层，23 个空间', '已生成 4 张', '已生成 1 张']);
    assert.match(view.summary, /餐厅/);
    assert.equal(view.feature.label, '1层 · 接待区');
    assert.equal(view.feature.planURL, 'https://example.invalid/full-1');
    assert.equal(view.feature.boxStyle, 'left:10%;top:25%;width:20%;height:30%');
    h.page.openLocator();
    assert.equal(h.page.data.locatorOpen, true);
    h.page.openDesignList();
    assert.equal(h.page.data.locatorOpen, false);
    assert.equal(h.page.data.designRows.length, 27);
    h.page.chooseDesignItem({ currentTarget: { dataset: { id: 'D1P2' } } });
    assert.equal(h.page.data.designView.feature.label, '2层彩平');
    h.deliver(design);
    assert.equal(h.page.data.designView.feature.label, '2层彩平', 'refresh must preserve an explicit choice');
    h.page.openArtifact({ currentTarget: { dataset: { id: art(2) } } });
    h.calls.actionSheets.at(-1).success({ tapIndex: 0 });
    assert.equal(h.calls.previews.at(-1).current, 'https://example.invalid/full-2');
    h.deliver({ ...design, intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer'), artifacts: [], status: 'completed' });
    assert.equal(h.page.data.designView, null);
    assert.equal(h.page.data.designRows.length, 0);
    assert.equal(h.page.data.compactReply, true);
  });

  test(`${extension}: malformed locations, missing previews, stale plan and conflicting totals never invent a drawing`, async () => {
    const h = harness('agentdetail', extension);
    const design = wholeDesign(), items = design.design_progress.items;
    items[4].box.width = 2;
    await ready(h, design);
    assert.equal(h.page.data.designView.feature.boxStyle, '');
    items[4].plan_id = 'D1P2';
    h.deliver(design);
    assert.equal(h.page.data.designView.feature.planURL, '');
    items[4].plan_id = 'D1P1';
    items[0].artifact.preview_url = '';
    items[0].artifact.thumbnail_url = '';
    design.design_progress.plans = { D1P1: 'https://example.invalid/plan' };
    h.deliver(design);
    assert.equal(h.page.data.designView.feature.planURL, design.design_progress.plans.D1P1);
    design.design_progress.completed = 27;
    h.deliver(design);
    assert.equal(h.page.data.designView, null);
    assert.equal(h.page.data.artifacts.length, 1);
  });

  test(`${extension}: the composer appends dictated text, uploads on this conversation and never sends while busy`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, { ...wholeDesign(), status: 'completed' });
    assert.deepEqual(plain(h.page.data.selectedAttachmentIDs), [], 'do not re-upload the previous design by default');
    h.page.onDraftInput({ detail: { value: '请写' } });
    h.page.toggleVoice();
    assert.ok(h.calls.voice);
    const input = h.calls.input;
    assert.equal(input.conversationId, conv);
    input.onState({ voiceStage: 'recording' });
    await h.page.submit();
    assert.equal(h.calls.create.length, 0);
    input.onVoice('一句邀请');
    input.onState({ voiceStage: 'idle' });
    assert.equal(h.page.data.draft, '请写一句邀请');
    h.page.chooseFile({ currentTarget: { dataset: { kind: 'file' } } });
    assert.equal(h.calls.upload, 'file');
    input.onState({ uploading: true });
    await h.page.submit();
    assert.equal(h.calls.create.length, 0);
    input.onAttachment({ attachment_id: att(3), file_name: '读书会.txt', file_kind: 'text', file_size: 12 });
    input.onState({ uploading: false });
    h.deliver({ ...wholeDesign(), status: 'completed' });
    await h.page.submit();
    assert.deepEqual(h.calls.create[0].attachment_ids, [att(3)]);
    assert.equal(h.calls.create[0].source_artifact_id, '');
    assert.equal(h.calls.create[0].prompt, '请写一句邀请');
    assert.ok(h.calls.destroyed);
    assert.equal(input.isCurrent(), false);
    assert.equal(h.page.data.intentAttachments.length, 0);
  });

  test(`${extension}: reply tools operate on their own turn, account changes clear the old conversation`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { assistant_message: { content_text: '旧回复' } }));
    h.page.onDraftInput({ detail: { value: '聊点别的' } }); await h.page.submit();
    h.deliver(snapshot(9, { assistant_message: { content_text: '新回复' } }));
    const older = { currentTarget: { dataset: { task: run(1), value: 'up' } } };
    h.page.copyAnswer(older);
    assert.equal(h.calls.clipboard.at(-1), '旧回复');
    h.page.rateAnswer(older);
    assert.equal(h.page.data.turns[0].rating, 'up');
    assert.equal(h.page.data.rating, '');
    h.storage.set('token', 'token-2'); h.storage.set('userInfo', { id: 2, token: 'token-2' }); h.page.onShow();
    assert.equal(h.page.data.turns.length, 0);
    assert.equal(h.page.data.answerHtml, '');
    assert.equal(h.page.data.designView, null);
    h.page.copyAnswer(older);
    assert.equal(h.calls.clipboard.length, 1);
  });

  test(`${extension}: daily replies remain conversational, while architectural advice keeps its domain`, async () => {
    const h = harness('agentdetail', extension);
    const textRun = (action, domain) => snapshot(1, {
      user_message: { role: 'user', content_text: '帮我写一条别墅推广文案' },
      assistant_message: { role: 'assistant', content_text: '让生活回到庭院。' },
      attachments: [], artifacts: [],
      intent: intent({ action, domain, workflow: 'general', expected_output: 'text', scope: 'unspecified', analysis_only: action === 'analyze' }, 'answer'),
    });
    await ready(h, textRun('generate', 'general'));
    for (const action of ['analyze', 'generate', 'revise']) {
      h.deliver(textRun(action, 'general'));
      assert.equal(h.page.data.intentSummary, '');
      assert.equal(h.page.data.compactReply, true);
      assert.equal(h.page.data.statusLabel, '已回复');
      assert.equal(h.page.data.answerPlain, '让生活回到庭院。');
    }
    h.page.archiveTurn();
    assert.equal(h.page.data.turns[0].compactReply, true);
    h.deliver(textRun('analyze', 'architecture'));
    assert.match(h.page.data.intentSummary, /建筑设计/);
    assert.match(h.page.data.intentSummary, /仅分析/);
    h.deliver(textRun('analyze', undefined));
    assert.equal(h.page.data.intentSummary, '', 'legacy general replies cannot infer a design task from the prompt');
    const withTool = textRun('analyze', 'general');
    withTool.steps.push({ step_code: 'search_templates_1', step_name: '检索模板', status: 'completed', tool_name: 'search_templates' });
    h.deliver(withTool);
    assert.equal(h.page.data.compactReply, false, 'a real tool step stays inspectable');
  });

  test(`${extension}: only architectural images use design labels and generic tool statuses stay neutral`, async () => {
    const h = harness('agentdetail', extension);
    const steps = [{ step_code: 'generate_image_1', step_name: '生成效果图', status: 'running', tool_name: 'generate_image' }];
    await ready(h, snapshot(1, { status: 'executing_tool', steps, intent: intent({ domain: 'general' }) }));
    assert.equal(h.page.data.currentStepLabel, '生成图片');
    assert.doesNotMatch(h.page.data.intentSummary, /设计|效果图/);
    for (const status of ['waiting_tool', 'executing_tool', 'waiting_child_task']) {
      h.page.applyEvent({ event: 'run.status', data: { task_no: run(1), status } });
      assert.doesNotMatch(h.page.data.statusLabel, /绘图|效果图/);
    }
    const poster = { ...snapshot().artifacts[0], title: '设计效果图' };
    h.deliver(snapshot(1, { artifacts: [poster], intent: intent({ domain: 'general' }) }));
    h.page.selectSource({ currentTarget: { dataset: { id: poster.artifact_id } } });
    assert.equal(h.page.data.selectedSource.title, '生成图片');
    h.deliver(snapshot(1, { artifacts: [{ ...poster, title: '读书会海报' }], intent: intent({ domain: 'general' }) }));
    assert.equal(h.page.data.selectedSource.title, '读书会海报');
    h.deliver(snapshot(1, { status: 'executing_tool', steps, intent: intent({ domain: 'architecture' }) }));
    assert.match(h.page.data.intentSummary, /效果图/);
    assert.equal(h.page.data.currentStepLabel, '生成效果图');
    h.deliver(snapshot(1, { intent: intent({ workflow: 'room_render' }) }));
    assert.equal(h.page.data.isArchitecture, true, 'legacy architectural workflows still show the design disclaimer');
    const history = harness('agenthistory', extension, { listConversations: () => Promise.resolve({
      items: [{ ...row(1), last_run_status: 'executing_tool' }], next_cursor: '', has_more: false }) });
    history.page.onLoad(); await tick();
    assert.doesNotMatch(history.page.data.items[0].status_label, /绘图|效果图/);
  });

  test(`${extension}: intent view preserves all-page scope and shows only known display labels`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { status: 'failed', intent: intent({ workflow: 'floorplan_color', scope: 'all', preserve_structure: true, reuse_style: true }, 'unsupported') }));
    assert.match(h.page.data.intentSummary, /全部平面图/);
    assert.match(h.page.data.intentSummary, /保留结构/);
    assert.match(h.page.data.intentSummary, /沿用风格/);
    assert.equal(h.page.data.statusLabel, '暂不支持');
    assert.match(h.page.data.intentNotice, /助手回复/);
    assert.doesNotMatch(h.page.data.intentSummary + h.page.data.intentNotice, /INTERNAL_METADATA|floorplan_color|unsupported|att_/);
    assert.equal(h.calls.create.length, 0);
    h.deliver(snapshot(1, { status: 'failed', intent: intent({ workflow: 'design_document', scope: 'all', expected_output: 'pdf' }, 'unsupported') }));
    assert.match(h.page.data.intentSummary, /全部内容/);
    assert.match(h.page.data.intentSummary, /PDF文档/);
  });

  test(`${extension}: new intent outcomes label terminal replies without changing legacy or running states`, async () => {
    const h = harness('agentdetail', extension); await ready(h);
    for (const [decision, label] of [['answer', '已回复'], ['clarify', '待补充'], ['unsupported', '暂不支持'], ['execute', '已完成']]) {
      h.deliver(snapshot(1, { intent: intent({ action: decision === 'answer' ? 'analyze' : decision === 'clarify' ? 'clarify' : 'generate', analysis_only: decision === 'answer' }, decision) }));
      assert.equal(h.page.data.statusLabel, label);
      if (decision === 'answer') assert.match(h.page.data.intentSummary, /仅分析/);
      if (decision === 'clarify') assert.match(h.page.data.intentNotice, /需要补充信息/);
    }
    h.deliver(snapshot(1, { status: 'understanding', intent: intent({}, 'clarify') }));
    assert.equal(h.page.data.statusLabel, '正在理解需求');
    h.deliver(snapshot(1, { status: 'failed', intent: intent({}, 'unsupported') }));
    assert.equal(h.page.data.statusLabel, '暂不支持');
    h.deliver(snapshot());
    assert.equal(h.page.data.statusLabel, '已完成');
    assert.equal(h.page.data.intentSummary, '');
    assert.equal(h.page.data.intentNotice, '');
  });

  test(`${extension}: failed unsupported is explicit while execution failures and cancellations retain their states`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { status: 'failed', artifacts: [], retryable: false,
      error_code: 'workflow_unavailable', error_message: '当前工作流尚未开放',
      assistant_message: { role: 'assistant', content_text: '该工作流暂不支持，请调整需求后继续。' },
      intent: intent({ workflow: 'floorplan_color', scope: 'all' }, 'unsupported') }));
    assert.equal(h.page.data.status, 'failed');
    assert.equal(h.page.data.statusLabel, '暂不支持');
    assert.match(h.page.data.intentNotice, /当前暂不支持/);
    assert.equal(h.page.data.taskError, '当前工作流尚未开放');
    assert.equal(h.page.data.canContinue, true);
    assert.equal(h.page.data.canRetry, false);
    assert.equal(h.page.data.canCancel, false);
    assert.equal(h.page.data.hasAnswer, true);
    for (const decision of ['answer', 'clarify', 'execute']) {
      h.deliver(snapshot(1, { status: 'failed', intent: intent({}, decision) }));
      assert.equal(h.page.data.statusLabel, '任务未完成');
    }
    h.deliver(snapshot(1, { status: 'cancelled', intent: intent({}, 'unsupported') }));
    assert.equal(h.page.data.statusLabel, '已取消');
    h.deliver(snapshot(1, { status: 'understanding', intent: intent({}, 'unsupported') }));
    assert.equal(h.page.data.statusLabel, '正在理解需求');
    h.deliver(snapshot(1, { status: 'failed' }));
    assert.equal(h.page.data.statusLabel, '任务未完成');
    assert.equal(h.page.data.intentNotice, '');
  });

  test(`${extension}: missing, future or malformed optional intent never breaks readable legacy snapshots`, async () => {
    const h = harness('agentdetail', extension); await ready(h, snapshot(1, { intent: intent({}, 'clarify') }));
    const malformed = [null, [], 'generate', { version: 2, decision: 'answer', plan: {} },
      { version: 1, decision: 'execute', plan: null }, intent({ action: '__proto__' }), intent({ scope: 'private_internal_scope' }),
      intent({ workflow: { internal: 'value' } }), Object.assign(intent(), { decision: 'constructor' })];
    for (const value of malformed) {
      h.deliver(snapshot(1, { intent: value }));
      assert.equal(h.page.data.hasSnapshot, true);
      assert.equal(h.page.data.error, '');
      assert.equal(h.page.data.intentSummary, '');
      assert.equal(h.page.data.intentNotice, '');
      assert.equal(h.page.data.statusLabel, '已完成');
    }
  });

  test(`${extension}: the conversation drawer uses each returned run's intent instead of inferring it from partial history`, async () => {
    const h = harness('agentdetail', extension, { getConversation: () => Promise.resolve({
      runs: [snapshot(3, { intent: intent({}, 'clarify') }), snapshot(2, { status: 'failed', intent: intent({}, 'unsupported') }), snapshot(1, { intent: intent({}, 'answer') })],
      messages: [], artifacts: [snapshot().artifacts[0]], has_more: true, next_cursor: 'older-runs' }) });
    await ready(h);
    h.page.openRunHistory(); await tick();
    assert.deepEqual(plain(h.page.data.historyRuns.map(item => item.status_label)), ['待补充', '暂不支持', '已回复']);
    assert.equal(h.page.data.selectedSource, null, 'a single artifact in one history page cannot select a source');
  });

  test(`${extension}: displayed intent does not infer a revision source or change the six-field submission`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { intent: intent({ action: 'revise', source_artifact_id: art(1) }) }));
    assert.equal(h.page.data.selectedSource, null, 'one visible artifact is not an authorization to choose it');
    const next = snapshot(1, { intent: intent({ action: 'revise', source_artifact_id: art(1) }) });
    next.artifacts.push(Object.assign({}, next.artifacts[0], { artifact_id: art(2), title: '另一张方案' }));
    h.deliver(next);
    h.page.selectSource({ currentTarget: { dataset: { id: art(2) } } });
    h.deliver(next);
    assert.equal(h.page.data.selectedSource.artifact_id, art(2), 'server display metadata must not replace explicit user selection');
    h.page.onDraftInput({ detail: { value: '只把选中图的颜色改浅，不改户型' } });
    await h.page.submit();
    assert.equal(h.calls.create.length, 1);
    assert.equal(h.calls.create[0].source_artifact_id, art(2));
    assert.equal(h.calls.create[0].prompt, '只把选中图的颜色改浅，不改户型');
    assert.deepEqual(Object.keys(h.calls.create[0]).sort(), ['attachment_ids', 'client_request_id', 'conversation_id', 'model_code', 'prompt', 'source_artifact_id']);
  });

  test(`${extension}: changing the viewed run clears intent display and stale callbacks cannot restore it`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { intent: intent({ workflow: 'floorplan_color', scope: 'all' }, 'unsupported') }));
    const oldWatch = h.calls.watchers[0];
    h.page.startRun(run(2));
    assert.equal(h.page.data.intentSummary, '');
    assert.equal(h.page.data.intentNotice, '');
    oldWatch.options.onSnapshot(snapshot(1, { intent: intent({}, 'clarify') }));
    assert.equal(h.page.data.intentSummary, '');
    h.deliver(snapshot(2));
    assert.equal(h.page.data.intentSummary, '');
    assert.equal(h.page.data.statusLabel, '已完成');
  });
  test(`${extension}: streamed Markdown reuses closed blocks but matches a full rendering on every frame`, async () => {
    const h = harness('agentdetail', extension);
    const md = require(path.join(root, 'utils/agent-markdown.js'));
    let rendered = 0;
    h.overrides.onMarkdown = value => { rendered += value.length; };
    let text = '';
    const replace = value => {
      text = value;
      h.deliver(snapshot(1, { status: 'understanding', assistant_message: { content_text: text } }));
    };
    await ready(h, snapshot(1, { status: 'understanding', assistant_message: { content_text: '' } }));
    const append = delta => {
      assert.equal(h.page.applyEvent({ event: 'message.delta', data: { task_no: run(1), delta } }), true);
      text += delta;
      const visible = text.startsWith('我先核对楼层和房间，再列出出图清单和费用。')
        ? text.slice('我先核对楼层和房间，再列出出图清单和费用。'.length).trimStart() : text;
      assert.equal(h.page.data.answerHtml, md.renderMarkdown(visible));
      assert.equal(h.page.data.answerPlain, md.markdownToPlain(visible));
      assert.equal(h.page.data.answerHasMore, Array.from(visible).length > 420);
    };
    for (const delta of ['我先核对楼层和', '房间，再列出出图清单和费用。', '\r', '\n\n## 方案\n', '\n| 一 | 二 |\n', '|---|---|\n', '| < | & |\n\n', '1. 一\n2.', ' 二\n\n> 引', '用\n> 内容\n\n', '前**跨\n\n', '段** [跨\n\n', '行](https://example.org)\n\n', '`', '``js\n代码\n\n', '<内容>\n```\n', '\n💡']) append(delta);
    replace('新的快照\n\n');
    append('不应遗留上一次的文字。\n\n');
    replace('');
    rendered = 0;
    let converted = 0;
    h.overrides.onPlain = value => { converted += value.length; };
    for (let i = 0; i < 40; i++) append('## 材料\n\n- ' + i + ' 号样品 **木材** 💡\n\n');
    assert.ok(rendered > 0 && rendered <= text.length * 2, 'closed Markdown blocks must not be parsed again on every delta');
    assert.ok(converted > 0 && converted <= text.length * 2, 'closed copy text should only be converted once');
    for (const chunks of [
      ['   开始  \n\n', '\r\n\n1. \n\n  结尾  ', '\n\n', '    续页'],
      ['材料 **跨\n\n', '段** 后续\n\n', '  清单'],
      ['**粗体**\n\n', ' **\n\n', '另段**\n\n', '换页'],
      ['* 列表\n\n', '[跨\n\n', '段](https://example.org)\n\n', '\n\n下一段'],
      ['前文\n\n', '`跨\n\n', '段`\n\n', '~~删除\n\n', '线~~\n\n'],
      ['\n\n', '\n\n\n', '**   **\r\n\n', '\r\n\n真实文字𠮷'],
    ]) {
      replace('');
      for (const delta of chunks) append(delta);
    }
    replace('');
    append('  ```text\r\n未闭合\n\n- 保留格式\r');
    append('  ```\n\n');
    rendered = 0;
    for (let i = 0; i < 24; i++) append('1. 追加段落 ' + i + '\n\n');
    assert.ok(rendered <= text.length * 2, 'a closed code fence must not pin the rest of the reply');
    const chunks = ['\n\n', '\r', '\n', '𠮷', '|', '## 标题', ' ', '`', '```', '> ', '1. ', '*', '- ', '**', '|:--|', '[]', '[link](', ')', '<&>', '二层'];
    let seed = 512;
    for (let i = 0; i < 180; i++) {
      seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
      append(chunks[seed % chunks.length]);
    }
  });

  test(`${extension}: byte validation is bounded per append and still checks changed snapshots`, async () => {
    let visited = 0;
    const h = harness('agentdetail', extension, { countBytes: () => visited++ });
    await ready(h, snapshot(1, { status: 'understanding', assistant_message: { content_text: '' } }));
    const append = delta => h.page.applyEvent({ event: 'message.delta', data: { task_no: run(1), delta } });
    visited = 0;
    for (let i = 0; i < 32; i++) assert.equal(append('𠮷aé中'), true);
    assert.ok(visited <= 32 * 4, 'recounted an already validated UTF-8 prefix');
    h.deliver(snapshot(1, { status: 'understanding', assistant_message: { content_text: '𠮷'.repeat(65535) } }));
    assert.equal(append('中aa'), false);
    assert.equal(append('中a'), true);
    assert.equal(append('!'), false);
  });

  test(`${extension}: streamed UTF-8 replies reject invalid and oversized deltas without corrupting the last valid answer`, async () => {
    const h = harness('agentdetail', extension);
    const prefix = '𠮷'.repeat(65533);
    const suffix = 'Aé中💡!!';
    assert.equal(Buffer.byteLength(prefix + suffix), 256 * 1024);
    await ready(h, snapshot(1, { status: 'understanding', assistant_message: { content_text: prefix } }));
    const append = delta => h.page.applyEvent({ event: 'message.delta', data: { task_no: run(1), delta } });
    for (const malformed of ['\ud800', '\udc00', '\ud800X', 'X\udfff', '\ud800\ud800']) {
      assert.equal(append(malformed), false);
    }
    assert.equal(append(suffix), true);
    assert.equal(append('!'), false);
    assert.equal(h.page._snapshot.assistant_message.content_text, prefix + suffix);
    assert.equal(h.page.data.answerPlain, prefix + suffix);

    // A fresh snapshot may replace the whole stream, even at the same event ID.
    h.deliver(snapshot(1, { status: 'understanding', assistant_message: { content_text: '💡'.repeat(420) } }));
    assert.equal(h.page.data.answerHasMore, false);
    assert.equal(append('中'), true);
    assert.equal(h.page.data.answerHasMore, true);
    assert.equal(h.page.data.answerPlain, '💡'.repeat(420) + '中');
    assert.ok(h.calls.patches.every(patch => Buffer.byteLength(JSON.stringify(patch)) < 1024 * 1024));
  });

  test(`${extension}: long reply archive evicts only oldest turns by serialized UTF-8 size`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { assistant_message: { content_text: '书房💡'.repeat(12000) } }));
    h.page.archiveTurn();
    const latest = plain(h.page.data.turns[0]);
    const previous = [2, 3, 4].map(n => ({ ...latest, taskNo: run(n) }));
    const expected = previous.concat(latest);
    assert.ok(Buffer.byteLength(JSON.stringify(expected)) > 760 * 1024);
    expected.shift();
    assert.ok(Buffer.byteLength(JSON.stringify(expected)) <= 760 * 1024);
    h.page.data.turns = previous;
    h.page.archiveTurn();
    assert.deepEqual(plain(h.page.data.turns.map(turn => turn.taskNo)), expected.map(turn => turn.taskNo));
    assert.deepEqual(plain(h.page.data.turns), expected);
  });

  test(`${extension}: archive checks exact escaped UTF-8 boundary without re-reading earlier turns`, async () => {
    const h = harness('agentdetail', extension);
    await ready(h, snapshot(1, { assistant_message: { content_text: '中文💡"\\\n'.repeat(100) } }));
    h.page.archiveTurn();
    const latest = plain(h.page.data.turns[0]);
    for (const extra of [0, 1]) {
      const earlier = { taskNo: run(3), raw: '💡"\\\n' };
      const retained = { taskNo: run(2), raw: '' };
      retained.raw = 'a'.repeat(760 * 1024 - Buffer.byteLength(JSON.stringify([retained, latest])) + extra);
      let visits = 0;
      const setData = h.page.setData;
      h.page.setData = function(patch) {
        assert.equal(visits, 1, 'same long body serialized repeatedly before delivery');
        return setData.call(this, patch);
      };
      const observed = { taskNo: retained.taskNo, get raw() { visits++; return retained.raw; } };
      h.page.data.turns = [earlier, observed];
      h.page.archiveTurn();
      h.page.setData = setData;
      assert.deepEqual(plain(h.page.data.turns), extra ? [latest] : [retained, latest]);
    }
  });

  test(`${extension}: detail replaces same-head snapshots and preserves complete large replies without duplicate page bodies`, async () => {
    const h = harness('agentdetail', extension);
    const text = '𠮷'.repeat(65536);
    await ready(h, snapshot(1, { assistant_message: { content_text: text } }));
    assert.equal(h.page.data.answerHasMore, true);
    assert.ok(h.page.data.answerHtml.length > 0, 'reply renders to rich-text html');
    h.page.expandAnswer();
    assert.equal(h.page.data.answerHasMore, false);
    assert.ok(h.page.data.answerHtml.includes(text), 'expanded rich text includes the entire reply');
    h.page.copyAnswer(); assert.equal(h.calls.clipboard[0], text);
    assert.equal(h.page.data.snapshot, undefined);
    assert.ok(h.calls.patches.every(patch => Buffer.byteLength(JSON.stringify(patch)) < 1024 * 1024));
    const updated = snapshot(1, { assistant_message: { content_text: text }, usage: { unknown: true } });
    updated.artifacts[0].preview_url = 'https://example.invalid/fresh-signature';
    h.deliver(updated);
    assert.equal(h.page.data.artifacts[0].preview_url, updated.artifacts[0].preview_url);
    assert.match(h.page.data.usageText, /待确认/);
  });

  test(`${extension}: same-run hide/show retains draft, source, attachment selection and model; stale callbacks and hide never cancel`, async () => {
    const h = harness('agentdetail', extension); await ready(h);
    h.page.onDraftInput({ detail: { value: '保留庭院，改成暖色灯光' } });
    h.page.toggleAttachment({ currentTarget: { dataset: { id: att(2) } } });
    h.page.selectSource({ currentTarget: { dataset: { id: art(1) } } });
    h.page.onModelChange({ detail: { value: 1 } });
    const oldWatch = h.calls.watchers[0];
    h.page.onHide(); h.page.onShow(); h.deliver(snapshot()); await tick();
    assert.equal(h.page.data.draft, '保留庭院，改成暖色灯光');
    assert.deepEqual(plain(h.page.data.selectedAttachmentIDs), [att(1)]);
    assert.equal(h.page.data.selectedSource.artifact_id, art(1)); assert.equal(h.page.data.modelLabel, '模型B');
    oldWatch.options.onSnapshot(snapshot(1, { title: '迟到旧内容' }));
    assert.notEqual(h.page.data.title, '迟到旧内容');
    assert.equal(oldWatch.options.onEvent({ event: 'message.delta', data: { task_no: run(1), delta: '旧流' } }), false);
    assert.deepEqual(h.calls.cancel, []);
    h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    assert.equal(h.page.data.draft, ''); assert.equal(h.page.data.selectedSource, null); assert.equal(h.page.data.modelLabel, '模型A');
    h.storage.set('token', 'token-2'); h.storage.set('userInfo', { id: 2, token: 'token-2' });
    h.page.onShow(); assert.equal(h.page.data.draft, ''); assert.deepEqual(plain(h.page.data.artifacts), []);
  });

  test(`${extension}: unknown submission freezes body/key through re-entry and stopped model; double taps do not create a second request`, async () => {
    const pending = deferred(), h = harness('agentdetail', extension, { createRun: () => pending.promise }); await ready(h);
    h.page.onDraftInput({ detail: { value: '优化屋顶' } }); h.page.onModelChange({ detail: { value: 1 } });
    h.page.selectSource({ currentTarget: { dataset: { id: art(1) } } });
    h.page.toggleAttachment({ currentTarget: { dataset: { id: att(2) } } });
    const work = h.page.submit(); h.page.submit();
    assert.equal(h.calls.create.length, 1);
    h.page.onDraftInput({ detail: { value: '不应覆盖已提交内容' } }); assert.equal(h.page.data.draft, '优化屋顶');
    pending.reject(Object.assign(new Error('timeout'), { outcome: 'unknown' })); await work;
    const frozen = h.calls.create[0];
    h.page.onUnload();
    const resumed = harness('agentdetail', extension, { listModels: () => Promise.resolve({ models: [{ model_code: 'model_a', display_name: '模型A' }], default_model_code: 'model_a' }) }, h.storage);
    await ready(resumed);
    assert.equal(resumed.page.data.modelLabel, 'model_b'); assert.equal(resumed.page.data.pendingSubmission, true);
    await resumed.page.submit(); assert.deepEqual(resumed.calls.create[0], frozen);
    // Continuing with a receipt swaps the watched run in place; it must never
    // post again, and the new run replaces the active task number.
    assert.equal(resumed.page._taskNo, run(9), 'receipt continues into the submitted run');
    assert.equal(resumed.calls.redirects.length, 0, 'no page rebuild');
    await resumed.page.submit();
    assert.equal(resumed.calls.create.length, 1, 'receipt retry must not POST');
  });

  test(`${extension}: definite rejection releases intent, explicit retry uses new ID; storage failure prevents POST`, async () => {
    const h = harness('agentdetail', extension, { createRun: () => Promise.reject(Object.assign(new Error('额度不足'), { outcome: 'rejected' })) }); await ready(h);
    h.page.onDraftInput({ detail: { value: '再次生成方案' } }); await h.page.submit();
    assert.equal(h.page.data.pendingSubmission, false);
    h.overrides.createRun = () => Promise.resolve({ task_no: run(9), conversation_id: conv });
    await h.page.submit(); assert.notEqual(h.calls.create[0].client_request_id, h.calls.create[1].client_request_id);
    const blocked = harness('agentdetail', extension); await ready(blocked);
    blocked.page.onDraftInput({ detail: { value: '新的修改' } }); blocked.failWrites(true); await blocked.page.submit();
    assert.equal(blocked.calls.create.length, 0); assert.match(blocked.page.data.submitError, /保存提交信息/);
  });

  test(`${extension}: reading the submitted Run itself clears its receipt without redirecting to itself`, async () => {
    const h = harness('agentdetail', extension); await ready(h);
    h.page.onDraftInput({ detail: { value: '生成新方案' } }); await h.page.submit();
    const key = 'jdlg_agent_pending_run_v1:1:' + conv;
    // The receipt is consumed as soon as the run is opened in place.
    assert.equal(h.page._taskNo, run(9));
    assert.equal(h.storage.has(key), false);
    assert.equal(h.page.data.pendingReceipt, false);
    assert.equal(h.page.data.pendingSubmission, false);
    h.page.onHide();
    const target = harness('agentdetail', extension, {}, h.storage); await ready(target, snapshot(9));
    assert.equal(target.storage.has(key), false); assert.equal(target.page.data.pendingReceipt, false);
    assert.equal(target.calls.redirects.length, 0); assert.equal(target.calls.create.length, 0);
  });

  for (const newerIntent of [false, true]) {
    test(`${extension}: hidden old receipt cannot ${newerIntent ? 'overwrite newer unknown intent' : 'recreate cleared intent'}`, async () => {
      const oldReply = deferred(), a = harness('agentdetail', extension, { createRun: () => oldReply.promise }); await ready(a);
      a.page.onDraftInput({ detail: { value: '第一次修改' } }); const oldWork = a.page.submit(); const oldID = a.calls.create[0].client_request_id;
      const key = 'jdlg_agent_pending_run_v1:1:' + conv; a.page.onHide();
      const b = harness('agentdetail', extension, {}, a.storage); await ready(b); await b.page.submit();
      b.page.onUnload(); assert.equal(a.storage.has(key), false);
      let c, secondWork, nextReply;
      if (newerIntent) {
        nextReply = deferred(); c = harness('agentdetail', extension, { createRun: () => nextReply.promise }, a.storage); await ready(c, snapshot(9));
        c.page.onDraftInput({ detail: { value: '第二次修改' } }); secondWork = c.page.submit();
        assert.notEqual(c.calls.create[0].client_request_id, oldID);
      }
      oldReply.resolve({ task_no: run(9), conversation_id: conv }); await oldWork;
      if (!newerIntent) assert.equal(a.storage.has(key), false);
      else {
        assert.deepEqual(a.storage.get(key).body, c.calls.create[0]);
        nextReply.reject(Object.assign(new Error('timeout'), { outcome: 'unknown' })); await secondWork;
        const d = harness('agentdetail', extension, {}, a.storage); await ready(d, snapshot(9)); await d.page.submit();
        assert.deepEqual(d.calls.create[0], c.calls.create[0]);
      }
    });
  }

  test(`${extension}: old watcher failure is epoch-bound; malformed snapshot and first-load network errors have working retry`, async () => {
    const h = harness('agentdetail', extension); await ready(h); h.page.onDraftInput({ detail: { value: '修改外立面' } }); await h.page.submit();
    const priorRun = h.calls.watchers.at(-1);
    h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    priorRun.options.onError({ recoverable: true, message: '旧任务连接失败' });
    assert.equal(h.page.data.error, '');
    assert.equal(h.page.data.submitError, '');
    h.deliver({ task_no: run(2), conversation_id: conv, status: 'completed' });
    assert.equal(h.page._watch, null); const count = h.calls.watchers.length; h.page.refreshTask(); assert.equal(h.calls.watchers.length, count + 1);
    h.calls.watchers.at(-1).options.onError({ recoverable: true, message: '网络暂不可用' });
    assert.match(h.page.data.error, /网络/); assert.equal(h.page.data.loading, false);
    h.deliver(snapshot(2)); assert.equal(h.page.data.error, '');
  });

  test(`${extension}: cancellation follows server state, terminal events refresh, and history stores excerpts rather than full bodies`, async () => {
    const h = harness('agentdetail', extension, { getConversation: () => Promise.resolve({ runs: [snapshot(2), snapshot(1)], messages: [{ task_no: run(2), role: 'user', content_text: '大'.repeat(8192) }, { task_no: run(2), role: 'assistant', content_text: '长'.repeat(87000) }], has_more: true, next_cursor: 'opaque-history' }) });
    await ready(h, snapshot(1, { status: 'understanding' })); await h.page.cancelRun();
    assert.equal(h.page.data.status, 'understanding'); assert.equal(h.calls.cancel.length, 1); assert.ok(h.calls.watchers[0].refreshes > 0);
    h.calls.watchers[0].options.onEvent({ event: 'run.status', data: { task_no: run(1), status: 'cancel_requested' } });
    assert.equal(h.page.data.statusLabel, '正在取消'); assert.equal(h.page.data.canCancel, false);
    assert.equal(h.calls.watchers[0].options.onEvent({ event: 'run.completed', data: { task_no: run(1) } }), false);
    h.page.openRunHistory(); await tick();
    assert.equal(h.page.data.historyRuns[0].prompt.length, 120);
    assert.equal(h.page.data.messages, undefined); assert.ok(Buffer.byteLength(JSON.stringify(h.page.data.historyRuns)) < 3000);
    h.page.onUnload(); assert.equal(h.calls.cancel.length, 1);
  });

  test(`${extension}: history uses opaque keyset cursors, blocks load-more during refresh, and drops stale pages`, async () => {
    const replies = [], h = harness('agenthistory', extension, { listConversations: () => { const item = deferred(); replies.push(item); return item.promise; } });
    h.page.onLoad(); replies[0].resolve({ items: [row(1)], next_cursor: 'first-anchor', has_more: true }); await tick();
    const refreshing = h.page.refresh(); h.page.onReachBottom(); await tick();
    assert.equal(h.calls.list.length, 2); assert.equal(h.calls.list[1].cursor, ''); assert.equal(h.page.data.refreshing, true);
    replies[1].resolve({ items: [row(2)], next_cursor: 'new-anchor', has_more: true }); await refreshing;
    const more = h.page.more(); assert.equal(h.calls.list[2].cursor, 'new-anchor');
    const fresh = h.page.refresh(); replies[2].resolve({ items: [row(3)], next_cursor: '', has_more: false }); await more;
    assert.deepEqual(plain(h.page.data.items.map(item => item.conversation_id)), [id('conv', 2)]);
    replies[3].resolve({ items: [row(4)], next_cursor: '', has_more: false }); await fresh;
    assert.deepEqual(plain(h.page.data.items.map(item => item.conversation_id)), [id('conv', 4)]);
    h.page.openConversation({ currentTarget: { dataset: { id: id('conv', 4) } } }); assert.match(h.calls.navigation[0].url, new RegExp(run(4)));
  });

  test(`${extension}: same-page warm reload has monotonic epochs and account switches cannot display earlier history`, async () => {
    const replies = [], h = harness('agenthistory', extension, { listConversations: () => { const item = deferred(); replies.push(item); return item.promise; } });
    h.page.onLoad(); h.page.onUnload(); h.page.onLoad();
    replies[0].resolve({ items: [row(1)], next_cursor: '', has_more: false }); await tick(); assert.equal(h.page.data.items.length, 0);
    replies[1].resolve({ items: [row(2)], next_cursor: '', has_more: false }); await tick(); assert.equal(h.page.data.items[0].conversation_id, id('conv', 2));
    const late = h.page.refresh(); h.storage.set('token', 'token-2'); h.storage.set('userInfo', { id: 2, token: 'token-2' }); h.page.onShow();
    replies[2].resolve({ items: [row(3)], next_cursor: '', has_more: false }); await late; assert.equal(h.page.data.items.length, 0);
    replies[3].resolve({ items: [row(4)], next_cursor: '', has_more: false }); await tick(); assert.equal(h.page.data.items[0].conversation_id, id('conv', 4));
  });

  test(`${extension}: project preferences are explicitly viewable, editable and removable without accepting a late account response`, async () => {
    const delayed = deferred();
    const h = harness('agentdetail', extension, {
      getProjectContext: () => delayed.promise,
      listProjectPreferences: () => Promise.resolve({ items: [{ key: 'style', value: { text: '保留挑空' }, updated_at: '2026-12-12T10:00:00Z' }] }),
    });
    await ready(h);
    h.storage.set('token', 'token-2'); h.storage.set('userInfo', { id: 2, token: 'token-2' }); h.page.onShow();
    delayed.resolve({ conversation_id: conv, project_id: 'project_0123456789abcdef', project: { name: '张宅' } }); await tick();
    assert.equal(h.page.data.projectMemory, null, 'late project context from a previous account must be ignored');

    const active = harness('agentdetail', extension, {
      getProjectContext: () => Promise.resolve({ conversation_id: conv, project_id: 'project_0123456789abcdef', project: { name: '张宅' } }),
      listProjectPreferences: () => Promise.resolve({ items: [{ key: 'style', value: { text: '保留挑空' }, updated_at: '2026-12-12T10:00:00Z' }] }),
    });
    await ready(active); await tick(); await tick();
    assert.equal(active.page.data.projectMemory.project_name, '张宅');
    assert.equal(active.page.data.projectPreferences[0].text, '保留挑空');
    active.page.editPreference({ currentTarget: { dataset: { key: 'style', value: '改为浅木色' } } });
    await active.page.saveProjectPreference();
    assert.deepEqual(plain(active.calls.savePreference[0]), { projectId: 'project_0123456789abcdef', key: 'style', value: { text: '改为浅木色' } });
    await active.page.deleteProjectPreference({ currentTarget: { dataset: { key: 'style' } } });
    assert.deepEqual(plain(active.calls.deletePreference[0]), { projectId: 'project_0123456789abcdef', key: 'style' });
  });

  test(`${extension}: project memory probes once per visible cycle and ignores an earlier cycle response`, async () => {
    const first = deferred(), second = deferred(), preferences = deferred();
    let projectReads = 0;
    const h = harness('agentdetail', extension, {
      getProjectContext: () => (++projectReads === 1 ? first.promise : second.promise),
      listProjectPreferences: () => preferences.promise,
    });
    await ready(h);
    h.deliver(snapshot()); h.deliver(snapshot());
    assert.equal(h.calls.projectContext.length, 1, 'SSE/poll snapshots must share the probe');
    assert.equal(h.page.data.projectMemory, null);
    assert.equal(h.page.data.projectMemoryLoading, false, 'an unbound probe must not flash a project card');

    h.page.onHide(); h.page.onShow(); h.deliver(snapshot());
    assert.equal(h.calls.projectContext.length, 2, 'returning to foreground must recheck ACL');
    first.resolve({ conversation_id: conv, project_id: 'project_0123456789abcdef', project: { name: '旧项目' } }); await tick();
    assert.equal(h.calls.preferences.length, 0, 'a hidden cycle cannot start preference reads');
    assert.equal(h.page.data.projectMemory, null);
    second.resolve({ conversation_id: conv, project_id: 'project_abcdef0123456789', project: { name: '新项目' } }); await tick();
    assert.deepEqual(plain(h.calls.preferences), ['project_abcdef0123456789']);
    preferences.resolve({ items: [{ key: 'style', value: { text: '浅木色' }, updated_at: '2026-12-12T10:00:00Z' }] }); await tick();
    assert.equal(h.page.data.projectMemory.project_name, '新项目');
    assert.equal(h.page.data.projectPreferences[0].text, '浅木色');
  });

  test(`${extension}: late project preference writes cannot mutate a replacement conversation`, async () => {
    const saved = deferred(), removed = deferred();
    const context = { conversation_id: conv, project_id: 'project_0123456789abcdef', project: { name: '张宅' } };
    const h = harness('agentdetail', extension, {
      getProjectContext: () => Promise.resolve(context), listProjectPreferences: () => Promise.resolve({ items: [{ key: 'style', value: { text: '保留挑空' }, updated_at: '2026-12-12T10:00:00Z' }] }),
      saveProjectPreference: () => saved.promise, deleteProjectPreference: () => removed.promise,
    });
    await ready(h); await tick(); await tick();
    h.page.onPreferenceInput({ detail: { value: '旧会话保存' } });
    const saving = h.page.saveProjectPreference();
    h.page.onLoad({ task_no: run(2), conversation_id: id('conv', 2) });
    h.page.setData({ projectMemory: { project_id: 'project_new_0123456789', project_name: '新项目' }, preferenceDraft: '新会话草稿', preferenceEditingKey: 'style', preferenceSaving: false });
    saved.resolve({}); await saving;
    assert.equal(h.page.data.preferenceDraft, '新会话草稿');
    assert.equal(h.page.data.preferenceEditingKey, 'style');

    const deleting = h.page.deleteProjectPreference({ currentTarget: { dataset: { key: 'style' } } });
    h.page.onLoad({ task_no: run(3), conversation_id: id('conv', 3) });
    h.page.setData({ projectMemory: { project_id: 'project_newer_012345678', project_name: '更新项目' }, preferenceDraft: '更新会话草稿', preferenceEditingKey: 'style', preferenceSaving: false });
    removed.resolve({}); await deleting;
    assert.equal(h.page.data.preferenceDraft, '更新会话草稿');
    assert.equal(h.page.data.preferenceEditingKey, 'style');
  });
}

test('project launch freezes its id into the creation request and never uses post-create binding', () => {
  for (const extension of ['ts', 'js']) {
    const source = fs.readFileSync(path.join(root, 'utils', 'agent-home.' + extension), 'utf8');
    assert.match(source, /body\.project_id = projectID/);
    assert.match(source, /const projectID = frozen\.body\.project_id \|\| ''/);
    assert.match(source, /generation !== navigationGeneration \|\| !sameSession\(owner\) \|\| !current\(\)/);
    assert.doesNotMatch(source, /api\.bindProject\(/);
	assert.match(source, /clearProjectLaunch\(owner, projectID\); requestedProjectID = '';/);
	assert.match(source, /本次不会改成普通聊天重发/);
  }
});

for (const extension of ['ts', 'js']) {
  test(`${extension}: live step updates keep title and completed count synchronized`, async () => {
    const h = harness('agentdetail', extension); await ready(h, snapshot(1, {
      status: 'executing_tool', steps: [
        { step_code: 'one', step_name: '读取资料', status: 'completed', progress: 100 },
        { step_code: 'two', step_name: '生成效果图', status: 'running', progress: 20 },
      ],
    }));
    assert.equal(h.page.data.stepsDone, 1);
    h.page.applyEvent({ event: 'step.updated', data: { task_no: run(1), step: 'two', status: 'completed', progress: 100 } });
    assert.equal(h.page.data.stepsDone, 2);
    assert.equal(h.page.data.progressPercent, 100);
    assert.equal(h.page.data.currentStepLabel, '');
  });

  test(`${extension}: archived failed turns stay visibly unfinished and old PDFs open from their own turn`, async () => {
    const h = harness('agentdetail', extension); await ready(h, snapshot(1, { status: 'failed', retryable: false, documents: [{ document_no: 'doc_' + 'a'.repeat(32), version_no: 1, title: '旧方案', cover_url: 'https://example.invalid/cover.png' }] }));
    h.page.archiveTurn();
    assert.equal(h.page.data.turns[0].status, 'failed');
    assert.equal(h.page.data.turns[0].documents[0].task_no, run(1));
    h.page.data.turns[0].documents[0].document_no = 'doc_' + 'b'.repeat(32);
    h.page.data.documents = [];
    h.page.openTurnDocument({ currentTarget: { dataset: { task: run(1), id: 'doc_' + 'b'.repeat(32) } } });
    assert.equal(h.calls.documents.length, 1);
    assert.equal(h.calls.documents[0].document_no, 'doc_' + 'b'.repeat(32));
  });

  test(`${extension}: document artifacts render as cards and openDocument uses the viewer`, async () => {
    const h = harness('agentdetail', extension);
    const docNo = 'doc_' + 'a'.repeat(32);
    const value = snapshot();
    value.documents = [{ document_no: docNo, version_no: 2, title: '黄总私宅方案', cover_url: 'https://example.invalid/cover.png', cover_unavailable: false }];
    await ready(h, value);
    assert.equal(h.page.data.documents.length, 1);
    assert.equal(h.page.data.documents[0].document_no, docNo);
    h.page.openDocument({ currentTarget: { dataset: { id: docNo } } });
    assert.equal(h.calls.documents.length, 1);
    assert.equal(h.calls.documents[0].document_no, docNo);
  });

  test(`${extension}: a general PDF shows real progress, opens the original and stays on its own turn`, async () => {
    const h = harness('agentdetail', extension);
    const report = intent({ domain: 'general', workflow: 'general_document', expected_output: 'pdf' });
    const doc = { document_no: id('doc', 2), title: '十二月工作周报', version_no: 1, cover_url: 'https://example.invalid/flat-placeholder.png' };
    const step = { step_code: 'build_report_1', step_name: '生成 PDF 报告', status: 'running', tool_name: 'build_report' };
    const current = patch => snapshot(1, { intent: report, artifacts: [], attachments: [], design_progress: wholeDesign().design_progress,
      user_message: { content_text: '请把这周的工作内容整理成 PDF 周报' }, assistant_message: { content_text: '' }, ...patch });
    await ready(h, current({ status: 'executing_tool', steps: [step] }));
    assert.equal(h.page.data.intentSummary, '生成 PDF 报告');
    assert.equal(h.page.data.isArchitecture, false);
    assert.equal(h.page.data.designView, null);
    assert.equal(h.page.data.compactReply, false);
    assert.equal(h.page.data.currentStepLabel, step.step_name);
    assert.equal(h.page.data.steps[0].isTool, true);
    assert.equal(h.page.data.documents.length, 0);
    h.deliver(current({ steps: [{ ...step, status: 'completed', tool_result_summary: '已生成周报' }], documents: [doc] }));
    assert.equal(h.page.data.statusLabel, '已完成');
    assert.equal(h.page.data.steps[0].detail, '已生成周报');
    assert.equal(h.page.data.documents[0].title, doc.title);
    assert.equal(h.page.data.documents[0].cover_url, '');
    h.page.openDocument({ currentTarget: { dataset: { id: doc.document_no } } });
    h.page.archiveTurn();
    h.page.startRun(run(2));
    h.deliver(snapshot(2, { intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer'), documents: [doc], artifacts: [] }));
    assert.equal(h.page.data.documents.length, 0);
    h.page.openTurnDocument({ currentTarget: { dataset: { task: run(1), id: doc.document_no } } });
    assert.deepEqual(h.calls.documents.map(item => item.document_no), [doc.document_no, doc.document_no]);
    assert.equal(h.calls.documents[1].task_no, run(1));
  });

  test(`${extension}: general PDF failures and clarification do not display a stale booklet or claim success`, async () => {
    const h = harness('agentdetail', extension);
    const plan = { domain: 'general', workflow: 'general_document', expected_output: 'pdf' };
    const doc = { document_no: id('doc', 3), title: '旧方案' };
    const current = patch => snapshot(1, { artifacts: [], attachments: [], assistant_message: { content_text: '' }, intent: intent(plan), ...patch });
    await ready(h, current({ status: 'failed', retryable: true }));
    assert.match(h.page.data.taskError, /PDF/);
    assert.equal(h.page.data.canRetry, true);
    assert.equal(h.page.data.statusLabel, '任务未完成');
    h.deliver(current({ status: 'failed', error_message: '报告超出篇幅，请缩小范围' }));
    assert.equal(h.page.data.taskError, '报告超出篇幅，请缩小范围');
    for (const documents of [[], [doc, { ...doc, document_no: id('doc', 4) }]]) {
      h.deliver(current({ documents }));
      assert.equal(h.page.data.documents.length, 0);
      assert.match(h.page.data.taskError, /刷新/);
      assert.notEqual(h.page.data.workMark, '✓');
      assert.notEqual(h.page.data.statusLabel, '已完成');
    }
    h.deliver(current({ documents: [{ ...doc, title: '  ' }] }));
    assert.equal(h.page.data.documents[0].title, 'PDF 报告');
    assert.equal(h.page.data.taskError, '');
    h.deliver(current({ status: 'completed', error_message: '报告文件正在恢复，请稍后刷新' }));
    assert.equal(h.page.data.taskError, '报告文件正在恢复，请稍后刷新');
    for (const next of [intent(plan, 'clarify'), intent(plan, 'unsupported'), intent({ ...plan, domain: 'architecture' }), intent({ ...plan, expected_output: 'text' })]) {
      h.deliver(current({ intent: next, documents: [doc] }));
      assert.equal(h.page.data.documents.length, 0);
      assert.doesNotMatch(h.page.data.intentSummary + h.page.data.intentNotice, /平面图|方案册|INTERNAL_METADATA/);
    }
  });

  test(`${extension}: recent conversation PDFs do not become results of new text, image or analysis turns`, async () => {
    const h = harness('agentdetail', extension);
    const documents = Array.from({ length: 6 }, (_, i) => ({ document_no: id('doc', i + 1), run_id: 50 + i, title: '旧方案' + i }));
    const next = patch => snapshot(2, { documents, artifacts: [], ...patch });
    await ready(h, snapshot(1, { documents, intent: intent({ domain: 'architecture', workflow: 'design_document', expected_output: 'pdf' }) }));
    h.page.archiveTurn();
    h.page.startRun(run(2));
    for (const patch of [
      { status: 'understanding' },
      { intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer') },
      { intent: intent({ domain: 'architecture', workflow: 'general', action: 'analyze', expected_output: 'text' }, 'answer') },
    ]) {
      h.deliver(next(patch));
      assert.equal(h.page.data.documents.length, 0);
      assert.equal(h.page.data.compactReply, true);
    }
    for (const workflow of ['image', 'floorplan_color', 'room_render']) {
      h.deliver(next({ intent: intent({ workflow, domain: workflow === 'image' ? 'general' : 'architecture' }) }));
      assert.equal(h.page.data.documents.length, 0);
    }
    h.page.openDocument({ currentTarget: { dataset: { id: documents[0].document_no } } });
    assert.equal(h.calls.documents.length, 0);
    h.page.openTurnDocument({ currentTarget: { dataset: { task: run(1), id: documents[0].document_no } } });
    assert.equal(h.calls.documents[0].document_no, documents[0].document_no);
    h.page.archiveTurn();
    assert.equal(h.page.data.turns[1].documents.length, 0);
  });

  test(`${extension}: finishing a design turn never claims the whole job is complete in detail or history`, async () => {
    const runs = ['floorplan_color', 'room_render', 'design_document'].map((workflow, index) =>
      snapshot(index + 1, { intent: intent({ workflow, expected_output: workflow === 'design_document' ? 'pdf' : 'image' }) }));
    const h = harness('agentdetail', extension, { getConversation: () => Promise.resolve({ runs, messages: [] }) });
    await ready(h, runs[0]);
    assert.equal(h.page.data.statusLabel, '本轮结束');
    h.page.archiveTurn();
    assert.equal(h.page.data.turns[0].statusLabel, '本轮结束');
    h.page.openRunHistory(); await tick();
    assert.deepEqual(plain(h.page.data.historyRuns.map(item => item.status_label)), ['本轮结束', '本轮结束', '本轮结束']);
    const history = harness('agenthistory', extension, { listConversations: () => Promise.resolve({ items: [row(1)], next_cursor: '' }) });
    history.page.onLoad(); await tick();
    assert.equal(history.page.data.items[0].status_label, '本轮结束');
  });

  test(`${extension}: expired current previews and PDF covers renew each stale URL once without creating work`, async () => {
    const docNo = 'doc_' + 'a'.repeat(32);
    let renewal = 1;
    const h = harness('agentdetail', extension, { getRun: no => {
      const value = snapshot(1);
      value.artifacts[0].preview_url = `https://example.invalid/preview-${++renewal}`;
      value.documents = [{ document_no: docNo, version_no: 1, title: '方案', cover_url: `https://example.invalid/cover-${renewal}` }];
      return Promise.resolve(value);
    } });
    const value = snapshot(1);
    value.artifacts[0].preview_url = 'https://example.invalid/preview-1';
    value.documents = [{ document_no: docNo, version_no: 1, title: '方案', cover_url: 'https://example.invalid/cover-1' }];
    await ready(h, value);
    const imageFailure = { currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: 'https://example.invalid/preview-1' } } };
    await h.page.previewFailed(imageFailure);
    assert.equal(h.page.data.artifacts[0].preview_url, 'https://example.invalid/preview-2');
    await h.page.previewFailed(imageFailure);
    assert.equal(h.calls.getRun.length, 1, 'the same broken URL is renewed once');
    await h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: 'https://example.invalid/preview-2' } } });
    assert.equal(h.page.data.artifacts[0].preview_url, 'https://example.invalid/preview-3');
    await h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'document', id: docNo, url: h.page.data.documents[0].cover_url } } });
    assert.equal(h.page.data.documents[0].cover_url, 'https://example.invalid/cover-4');
    assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: archived image renewal updates its own turn and retries a failed large preview once`, async () => {
    const h = harness('agentdetail', extension, { getRun: no => Promise.resolve(snapshot(1, {
      artifacts: [{ ...snapshot(1).artifacts[0], preview_url: 'https://example.invalid/renewed', thumbnail_url: 'https://example.invalid/renewed-thumb' }],
    })) });
    await ready(h);
    h.page.archiveTurn();
    h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    h.wx.previewImage = value => { h.calls.previews.push(value); if (h.calls.previews.length === 1) value.fail({ errMsg: 'expired' }); else value.success({}); };
    await h.page.previewTurnArtifact({ currentTarget: { dataset: { task: run(1), id: art(1), url: 'https://example.invalid/preview-old' } } });
    assert.deepEqual(h.calls.getRun, [run(1)]);
    assert.equal(h.page.data.turns[0].artifacts[0].preview_url, 'https://example.invalid/renewed');
    assert.equal(h.calls.previews.length, 2);
    assert.equal(h.calls.previews[1].current, 'https://example.invalid/renewed');
    assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: missing previews can recover while late renewal responses cannot cross runs or accounts`, async () => {
    const pending = deferred();
    const h = harness('agentdetail', extension, { getRun: () => pending.promise });
    const value = snapshot(1); value.artifacts[0].preview_url = ''; value.artifacts[0].thumbnail_url = '';
    await ready(h, value);
    const renewal = h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: '' } } });
    h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    pending.resolve(snapshot(1, { artifacts: [{ ...snapshot(1).artifacts[0], preview_url: 'https://example.invalid/late' }] }));
    await renewal;
    assert.equal(h.page._taskNo, run(2));
    assert.equal(h.page.data.artifacts[0].artifact_id, art(2));
    assert.notEqual(h.page.data.artifacts[0].preview_url, 'https://example.invalid/late');
    assert.equal(h.calls.create.length, 0);

    const accountPending = deferred();
    const switched = harness('agentdetail', extension, { getRun: () => accountPending.promise });
    await ready(switched, value);
    const accountRenewal = switched.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: '' } } });
    switched.storage.set('token', 'token-2'); switched.storage.set('userInfo', { id: 2, token: 'token-2' }); switched.page.onShow();
    accountPending.resolve(snapshot(1, { artifacts: [{ ...snapshot(1).artifacts[0], preview_url: 'https://example.invalid/other-account' }] }));
    await accountRenewal;
    assert.equal(switched.page.data.artifacts.length, 0);
    assert.equal(switched.calls.create.length, 0);
  });

  test(`${extension}: a result with no preview URL renews before opening and keeps the original generation`, async () => {
    const fresh = snapshot(1); fresh.artifacts[0].preview_url = 'https://example.invalid/recovered';
    const h = harness('agentdetail', extension, { getRun: () => Promise.resolve(fresh) });
    const value = snapshot(1); value.artifacts[0].preview_url = ''; value.artifacts[0].thumbnail_url = '';
    await ready(h, value);
    h.wx.showActionSheet = options => { h.calls.actionSheets.push(options); options.success({ tapIndex: 0 }); };
    h.page.openArtifact({ currentTarget: { dataset: { id: art(1) } } });
    await tick(); await tick();
    assert.deepEqual(h.calls.getRun, [run(1)]);
    assert.equal(h.calls.previews[0].current, 'https://example.invalid/recovered');
    assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: cancelled and stale preview actions do not renew or reopen another run`, async () => {
    const h = harness('agentdetail', extension); await ready(h);
    h.page.openArtifact({ currentTarget: { dataset: { id: art(1) } } });
    const oldSheet = h.calls.actionSheets[0];
    assert.equal(h.calls.getRun.length, 0, 'closing the action sheet has no side effect');
    h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    oldSheet.success({ tapIndex: 0 }); await tick();
    assert.equal(h.calls.previews.length, 0);
    assert.equal(h.calls.getRun.length, 0);
    assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: a temporarily unavailable renewed URL can be requested again later`, async () => {
    let available = false;
    const h = harness('agentdetail', extension, { getRun: () => {
      const value = snapshot(1); value.artifacts[0].preview_url = available ? 'https://example.invalid/back' : ''; value.artifacts[0].thumbnail_url = '';
      available = true; return Promise.resolve(value);
    } });
    await ready(h);
    const failure = { currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: 'https://example.invalid/preview-old' } } };
    await h.page.previewFailed(failure);
    assert.equal(h.page.data.artifacts[0].preview_url, '');
    assert.equal(h.calls.toasts.length, 0);
    await h.page.previewFailed(failure);
    assert.equal(h.calls.getRun.length, 2);
    assert.equal(h.page.data.artifacts[0].preview_url, 'https://example.invalid/back');
  });

  test(`${extension}: automatic preview recovery is bounded until an image actually loads`, async () => {
    let renewal = 0;
    const h = harness('agentdetail', extension, { getRun: () => {
      const value = snapshot(1); value.artifacts[0].preview_url = `https://example.invalid/auto-${++renewal}`; return Promise.resolve(value);
    } });
    await ready(h);
    const fail = url => h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url } } });
    await fail('https://example.invalid/preview-old');
    await fail('https://example.invalid/auto-1');
    await fail('https://example.invalid/auto-2');
    assert.equal(h.calls.getRun.length, 2);
    assert.equal(h.page.data.artifacts[0].preview_url, '', 'the broken image becomes a retryable placeholder');
    assert.equal(h.calls.toasts.length, 0, 'background image errors never spam notices');

    const loaded = snapshot(1); loaded.artifacts[0].preview_url = 'https://example.invalid/later-expired';
    h.deliver(loaded); await tick();
    h.page.previewLoaded({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: loaded.artifacts[0].preview_url } } });
    await fail('https://example.invalid/later-expired');
    assert.equal(h.calls.getRun.length, 3, 'a confirmed image load starts a new recovery cycle');
  });

  test(`${extension}: a manual preview joins automatic renewal and may retry after its automatic budget`, async () => {
    const pending = deferred();
    const h = harness('agentdetail', extension, { getRun: () => pending.promise }); await ready(h);
    const stale = 'https://example.invalid/preview-old';
    const automatic = h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: stale } } });
    const manual = h.page.renewPreview(run(1), 'artifact', art(1), stale, false);
    const fresh = snapshot(1); fresh.artifacts[0].preview_url = 'https://example.invalid/joined'; pending.resolve(fresh);
    assert.equal(await automatic, 'https://example.invalid/joined');
    assert.equal(await manual, 'https://example.invalid/joined');
    assert.equal(h.calls.getRun.length, 1);

    h.page._previewFailures.set(`${run(1)}:artifact:${art(1)}`, 2);
    h.page.markPreviewUnavailable(run(1), 'artifact', art(1));
    h.overrides.getRun = () => Promise.resolve(snapshot(1, { artifacts: [{ ...snapshot(1).artifacts[0], preview_url: 'https://example.invalid/manual' }] }));
    await h.page.previewArtifactURL(run(1), art(1), '');
    assert.equal(h.calls.previews.at(-1).current, 'https://example.invalid/manual');
    assert.equal(h.calls.getRun.length, 2, 'manual retry is still available after automatic recovery stops');
  });

  test(`${extension}: a late preview failure never clears a newer snapshot of the same task`, async () => {
    const pending = deferred();
    const h = harness('agentdetail', extension, { getRun: () => pending.promise });
    await ready(h);
    const old = h.page.data.artifacts[0].preview_url;
    const renew = h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: old } } });
    const value = snapshot(1);
    value.artifacts[0].preview_url = 'https://example.invalid/latest';
    h.deliver(value); await tick();
    pending.reject(new Error('offline'));
    await renew;
    assert.equal(h.page.data.artifacts[0].preview_url, 'https://example.invalid/latest');
    assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: an obsolete image event arriving after replacement cannot clear new data or retry state`, async () => {
    const h = harness('agentdetail', extension, { getRun: () => Promise.reject(new Error('offline')) });
    await ready(h);
    const old = h.page.data.artifacts[0].preview_url;
    const value = snapshot(1); value.artifacts[0].preview_url = 'https://example.invalid/new';
    h.deliver(value); await tick();
    const key = `${run(1)}:artifact:${art(1)}`;
    const stale = { currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: old } } };
    h.page._previewFailures.set(key, 1);
    await h.page.previewFailed(stale);
    assert.equal(h.calls.getRun.length, 0);
    assert.equal(h.page.data.artifacts[0].preview_url, 'https://example.invalid/new');
    h.page.previewLoaded(stale);
    assert.equal(h.page._previewFailures.get(key), 1);
  });

  test(`${extension}: archived thumbnails renew even when the larger preview has a different URL`, async () => {
    const fresh = snapshot(1); fresh.artifacts[0].thumbnail_url = 'https://example.invalid/new-thumb';
    const h = harness('agentdetail', extension, { getRun: () => Promise.resolve(fresh) });
    await ready(h); h.page.archiveTurn(); h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    const stale = { currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: 'https://example.invalid/thumb' } } };
    await h.page.previewFailed(stale);
    assert.equal(h.page.data.turns[0].artifacts[0].thumbnail_url, fresh.artifacts[0].thumbnail_url);
    assert.deepEqual(h.calls.getRun, [run(1)]);
  });

  test(`${extension}: preview cancellation stays silent while real manual failures report once`, async () => {
    const cancelled = harness('agentdetail', extension); await ready(cancelled);
    cancelled.wx.previewImage = value => { cancelled.calls.previews.push(value); value.fail({ errMsg: 'previewImage:fail cancel' }); };
    await cancelled.page.previewArtifactURL(run(1), art(1), 'https://example.invalid/preview-old');
    assert.equal(cancelled.calls.getRun.length, 0);
    assert.equal(cancelled.calls.toasts.length, 0);

    const unavailable = harness('agentdetail', extension, { getRun: () => Promise.reject(new Error('offline')) }); await ready(unavailable);
    await unavailable.page.previewArtifactURL(run(1), art(1), '');
    assert.equal(unavailable.calls.toasts.length, 1);
    assert.equal(unavailable.calls.toasts[0].title, '预览暂不可用，请稍后再试');

    const renewed = harness('agentdetail', extension, { getRun: () => Promise.resolve(snapshot(1, {
      artifacts: [{ ...snapshot(1).artifacts[0], preview_url: 'https://example.invalid/still-broken' }],
    })) }); await ready(renewed);
    renewed.wx.previewImage = value => { renewed.calls.previews.push(value); value.fail({ errMsg: 'previewImage:fail load' }); };
    await renewed.page.previewArtifactURL(run(1), art(1), 'https://example.invalid/preview-old');
    assert.equal(renewed.calls.getRun.length, 1);
    assert.equal(renewed.calls.previews.length, 2, 'a renewed link is opened only once');
    assert.equal(renewed.calls.toasts.length, 1);
  });

  test(`${extension}: an old renewal failure cannot clear the new run epoch recovery state`, async () => {
    const oldRequest = deferred(), newRequest = deferred(); let request = 0;
    const h = harness('agentdetail', extension, { getRun: () => (++request === 1 ? oldRequest.promise : newRequest.promise) }); await ready(h);
    const failure = { currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(1), url: 'https://example.invalid/preview-old' } } };
    const oldRenewal = h.page.previewFailed(failure);
    h.page.startRun(run(1)); h.deliver(snapshot(1)); await tick();
    const newRenewal = h.page.previewFailed(failure);
    oldRequest.reject(new Error('old offline')); await oldRenewal;
    const failedKey = `${run(1)}:artifact:${art(1)}:https://example.invalid/preview-old`;
    assert.equal(h.page._previewRefreshes.has(failedKey), true);
    newRequest.resolve(snapshot(1, { artifacts: [{ ...snapshot(1).artifacts[0], preview_url: 'https://example.invalid/current' }] }));
    await newRenewal;
    assert.equal(h.page.data.artifacts[0].preview_url, 'https://example.invalid/current');
  });
}

const wcc = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
const visualCheck = () => ({
  grade: 'A', score: 94, coverage: 83, facing: 'b', framing: 'different', dimensions: 'unverified', joint: 'review',
  notes: ['入口被右侧立柱遮挡'],
});

test('compiled assistant keeps content behind the profile gate and switches from live design to everyday replies', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  const h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  const checkedDesign = wholeDesign();
  checkedDesign.design_progress.items[4].room_check = 'review';
  checkedDesign.design_progress.items[4].room_notes = ['尺寸链未标清', '入口未入镜'];
  await ready(h, checkedDesign);
  const guarded = render({ ...h.page.data, __profileAccessMounted: false });
  assert.equal(guarded.children.length, 1);
  assert.equal(guarded.children[0].attr.id, 'profileAccessGuard');
  for (const label of ['甲第 AI 助手', '出图清单', '全部 5 张', '平面定位', '取消任务', '正在生成1层餐厅', '继续提问']) assert.ok(screen().includes(label), label);
  h.page.toggleSteps();
  assert.match(screen(), /生成效果图.*已生成 1 张/);
  h.page.openLocator(); assert.match(screen(), /rs-marker.*框内是该空间/);
  h.page.closeLocator();
  h.page.openDesignList();
  assert.match(screen(), /出图清单/);
  assert.match(screen(), /空间待核实/);
  assert.match(screen(), /尺寸链未标清 · 入口未入镜/);
  checkedDesign.design_progress.items[4].room_visual = visualCheck();
  h.deliver(checkedDesign);
  for (const label of ['A · 视觉通过', '一致性 94 分', '证据覆盖 83%', '面向图右', '镜头与规划不同', '原图尺寸链未核实', '联合待核', '入口被右侧立柱遮挡']) {
    assert.ok(screen().includes(label), label);
  }
  assert.doesNotMatch(screen(), /空间已核对/);
  h.page.startRun(run(9));
  h.deliver(snapshot(9, { user_message: { content_text: '周六的活动改成三点' }, attachments: [], artifacts: [],
    intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer') }));
  assert.doesNotMatch(screen(), /整套出图|平面定位|出图清单|生成空间效果图|取消任务|工作流/);
  for (const label of ['复制回复', '朗读回复', '有帮助', '没帮助', '语音输入']) assert.ok(screen().includes(label), label);
  h.deliver(snapshot(9, { attachments: [], artifacts: [], user_message: { content_text: '导出工作周报' },
    assistant_message: { content_text: '已整理好本周进展。' }, intent: intent({ domain: 'general', workflow: 'general_document', expected_output: 'pdf' }),
    documents: [{ document_no: id('doc', 9), title: '运营周报' }] }));
  assert.match(screen(), /运营周报/);
  assert.match(screen(), /openDocument/);
  assert.doesNotMatch(screen(), /方案册|平面图|生成空间效果图|整套出图|项目偏好/);
  h.page.setData({ documentAuthOpen: true });
  assert.match(screen(), /需要通过微信手机号验证身份/);
});

test('compiled detail shows text without a ledger and keeps recovery actions outside collapsed steps', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  const h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  const reply = { attachments: [], artifacts: [], intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer'),
    assistant_message: { role: 'assistant', content_text: '周末读书会，欢迎参加！' } };
  await ready(h, snapshot(1, { status: 'understanding', artifacts: [], attachments: [], assistant_message: { role: 'assistant', content_text: '' } }));
  assert.doesNotMatch(screen(), /work-block/, 'before an intent arrives, do not flash a ledger for every short question');
  assert.match(screen(), /正在理解需求/);
  assert.match(screen(), /取消任务/);
  h.deliver(snapshot(1, reply));
  h.page.archiveTurn();
  assert.match(screen(), /周末读书会/);
  assert.doesNotMatch(screen(), /work-block|设计需求|生成效果图/);
  h.deliver(snapshot(1, { ...reply, status: 'understanding' }));
  assert.match(screen(), /取消任务/);
  h.page.toggleSteps();
  h.deliver(snapshot(1, { status: 'executing_tool', intent: intent({ domain: 'general' }) }));
  assert.match(screen(), /取消任务/);
  assert.doesNotMatch(screen(), /效果图|设计沟通/);
  for (const steps of [[], snapshot().steps]) {
    h.deliver(snapshot(1, { ...reply, status: 'failed', retryable: true, error_message: '资料读取失败', steps }));
    assert.match(screen(), /资料读取失败/);
    assert.match(screen(), /重试原任务/);
    assert.doesNotMatch(screen(), /0\/0 步/);
  }
  h.deliver(snapshot(1, { status: 'cancelled', steps: [] }));
  h.page.archiveTurn();
  h.deliver(snapshot(1, reply));
  assert.match(screen(), /已取消/);
  assert.doesNotMatch(screen(), /已完成/);
});

function editableDesign() {
  const design = wholeDesign();
  design.status = 'failed';
  design.retryable = true;
  const progress = design.design_progress;
  progress.items[5].status = progress.items[7].status = 'failed';
  progress.items[6].status = 'unknown';
  progress.batch_token = 'a'.repeat(32);
  progress.unit_stones = 8;
  return design;
}
function quotedDesign() {
  const design = wholeDesign();
  design.status = 'completed';
  design.design_progress.items[5].status = 'pending';
  Object.assign(design.design_progress, {
    batch_token: 'a'.repeat(32), unit_stones: 8,
    full_batch_token: 'f'.repeat(32), full_batch_count: 22, full_batch_max_stones: 176,
  });
  return design;
}

for (const extension of ['ts', 'js']) {
  test(`${extension}: each camera has a separate quote and held rooms ask for evidence outside the order`, async () => {
    const design = quotedDesign(), { items } = design.design_progress;
    const h = harness('agentdetail', extension), modals = [];
    h.wx.showModal = options => modals.push(options);
    for (const i of [1, 2]) {
      const room = '主卫（镜头 ' + i + '/2）';
      Object.assign(items[i + 4], { id: 'D1P1R2V' + i, room, label: '1层·' + room, view_index: i, view_count: 2 });
    }
    const question = '请补充本层生活阳台的围护类型和设备支承做法。';
    Object.assign(items[7], { status: 'unavailable', question });
    await ready(h, design);
    const p = h.page;
    p.openDesignList();
    assert.ok(p.data.designBatch);
    assert.equal(p.data.designBatch.full, null);
    const blocked = p.data.designRows[7];
    assert.equal(blocked.state, '待补资料');
    const view = p.data.designView;
    assert.equal(view.total, items.length);
    assert.equal(view.imageTotal, items.length - 1);
    assert.equal(p.data.designPercent, Math.floor(view.completed * 100 / view.imageTotal));
    assert.equal(view.imageCount, view.completed + '/' + view.imageTotal + ' 张');
    assert.ok(view.summary.includes('还剩 ' + (items.length - 1 - view.completed) + ' 张'));
    assert.ok(view.summary.includes('另有 1 间待补资料'));
    // 一间主卫有两个机位，另一间待补资料。计费仍按图片。
    assert.equal(view.stages[0].value, '4 层，21 个空间');
    assert.equal(blocked.question, question);
    assert.equal(blocked.selectable, false);
    assert.ok(fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxml'), 'utf8').includes('{{item.question}}'));
    p.chooseDesignItem(tapRow(blocked.id));
    p.chooseDesignItem(tapRow('D1P1R2V2'));
    assert.equal(p.data.designBatch.cost, 8);
    p.chooseDesignItem(tapRow('D1P1R2V1'));
    assert.equal(p.data.designBatch.cost, 16);
    p.chooseDesignItem(tapRow('D1P1R2V1'));
    p.confirmDesignBatch();
    assert.ok(modals[0].content.includes('镜头 2/2'));
    assert.ok(!modals[0].content.includes('镜头 1/2'));
    modals[0].success({ confirm: true });
    await tick();
    assert.equal(h.calls.create.length, 1);
    assert.equal(h.calls.create[0].prompt, '按计划出图 ' + design.design_progress.batch_token + ' D1P1R2V2');
  });

  test(`${extension}: a checklist of held rooms has no image denominator or export`, async () => {
    const h = harness('agentdetail', extension), design = quotedDesign();
    const room = design.design_progress.items[5];
    Object.assign(room, { status: 'unavailable', question: '请补充本层设备支承做法。' });
    Object.assign(design.design_progress, { items: [room], completed: 0, total: 1 });
    await ready(h, design);
    const { designView, designPercent, canExportDesign } = h.page.data;
    assert.equal(designView.imageCount, '待补资料');
    assert.equal(designPercent, 0);
    assert.equal(canExportDesign, false);
  });

  test(`${extension}: camera suffixes cannot name another view, a floor, or an unquoted extra image`, async () => {
    const h = harness('agentdetail', extension), design = quotedDesign();
    const item = design.design_progress.items[5];
    Object.assign(item, { id: 'D1P1R2V3', view_index: 3, view_count: 3 });
    await ready(h, design);
    assert.ok(h.page.data.designBatch);
    for (const id of ['D1P1V3', 'D1P1R2V1', 'D1P1R2V03', 'D1P1R2V3V3', 'D1P1R2']) {
      item.id = id;
      h.deliver(design);
      assert.ok(!h.page.data.designBatch, id);
    }
    Object.assign(item, { id: 'D1P1R2V3', view_count: 2 });
    h.deliver(design);
    assert.ok(!h.page.data.designBatch);
    Object.assign(item, { id: 'D1P1R2V4', view_index: 4, view_count: 4 });
    h.deliver(design);
    assert.ok(!h.page.data.designBatch);
  });

  test(`${extension}: completed room rows distinguish spatial checks from drawing completion`, async () => {
    const h = harness('agentdetail', extension), design = wholeDesign();
    const room = design.design_progress.items[4];
    room.room_check = 'review';
    room.room_notes = ['尺寸链未标清', '入口未入镜'];
    await ready(h, design);
    h.page.openDesignList();
    const checked = h.page.data.designRows.find(item => item.id === room.id);
    assert.equal(checked.state, '已出图');
    assert.equal(checked.roomCheck, 'review');
    assert.equal(checked.roomCheckText, '空间待核实');
    assert.equal(checked.roomNotesText, '尺寸链未标清 · 入口未入镜');
    const markup = fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxml'), 'utf8');
    assert.match(markup, /\{\{item\.roomCheckText\}\}/);
    assert.match(markup, /\{\{item\.roomNotesText\}\}/);

    room.room_check = 'pass';
    room.room_notes = [];
    h.deliver(design);
    assert.equal(h.page.data.designRows[4].roomCheckText, '空间已核对');
  });

  test(`${extension}: visual evidence remains separate from delivery, framing and joint consistency`, async () => {
    const h = harness('agentdetail', extension), design = wholeDesign();
    const room = design.design_progress.items[4];
    Object.assign(room, { room_check: 'review', room_visual: visualCheck() });
    await ready(h, design);
    const row = () => h.page.data.designRows[4];
    assert.equal(row().state, '已出图');
    assert.equal(row().roomCheck, 'review');
    assert.equal(row().visual.grade, 'A · 视觉通过');
    assert.equal(row().visual.metrics, '一致性 94 分 · 证据覆盖 83%');
    assert.equal(row().visual.camera, '面向图右 · 镜头与规划不同');
    assert.equal(row().visual.checks, '原图尺寸链未核实 · 联合待核');
    assert.equal(row().roomNotesText, '入口被右侧立柱遮挡');
    assert.equal(h.page.data.designView.feature.visual.metrics, row().visual.metrics);
    room.room_check = 'pass';
    Object.assign(room.room_visual, { framing: 'match', dimensions: 'checked', joint: 'pass', notes: [] });
    h.deliver(design);
    assert.equal(row().roomCheck, 'pass');
    assert.equal(row().visual.checks, '原图尺寸链已核对 · 联合通过');
    room.room_visual.joint = 'conflict';
    h.deliver(design);
    assert.equal(row().roomCheck, 'review');
    assert.ok(row().visual.checks.includes('联合冲突'));
    for (const [grade, label] of [['B', '基本符合，需复核'], ['C', '视觉待核'], ['D', '结构冲突']]) {
      room.room_visual = { ...visualCheck(), grade, score: 0, coverage: 0, facing: 'unknown', framing: 'uncertain', dimensions: 'conflict', joint: undefined };
      h.deliver(design);
      assert.equal(row().roomCheck, 'review');
      assert.equal(row().visual.grade, grade + ' · ' + label);
      assert.equal(row().visual.metrics, '一致性 0 分 · 证据覆盖 0%');
      assert.equal(row().visual.camera, '朝向待核 · 镜头待核');
      assert.equal(row().visual.checks, '原图尺寸链冲突');
    }
    assert.equal(h.calls.create.length, 0);
  });

  test(`${extension}: malformed or stale visual ratings cannot promote a row or leak untrusted labels`, async () => {
    const h = harness('agentdetail', extension), design = wholeDesign();
    const [floor, , , , room, next] = design.design_progress.items;
    for (const item of [floor, room, next]) Object.assign(item, { room_check: 'pass', room_visual: { ...visualCheck(), notes: ['PRIVATE_MARK'] } });
    room.room_visual.grade = 'constructor';
    await ready(h, design);
    for (const bad of [{ score: -1 }, { grade: 'constructor' }, { facing: ['a'] }, { coverage: 101 }, { framing: 'internal' }, { joint: 'other' }, { dimensions: false }, { score: 1.1 }]) {
      room.room_visual = { ...visualCheck(), ...bad, notes: ['PRIVATE_MARK'] };
      h.deliver(design);
      for (const i of [0, 4, 5]) assert.ok(!h.page.data.designRows[i].visual);
      assert.notEqual(h.page.data.designRows[4].roomCheck, 'pass');
      assert.ok(!JSON.stringify(h.page.data.designRows).includes('PRIVATE_MARK'));
    }
    room.room_visual = { ...visualCheck(), notes: ['说明', 9, 'x'.repeat(100), '说明'] };
    room.room_notes = ['说明', '缺镜头'];
    h.deliver(design);
    assert.equal(h.page.data.designRows[4].roomNotesText, '说明 · 缺镜头');
    delete room.room_visual;
    h.deliver(design);
    assert.ok(!h.page.data.designView.feature.visual);
    assert.equal(h.page.data.designRows[4].roomCheck, 'pass');
  });

  test(`${extension}: old, unfinished and malformed room checks keep the legacy row`, async () => {
    const h = harness('agentdetail', extension), design = wholeDesign();
    design.design_progress.items[4].room_check = 'internal_unknown';
    design.design_progress.items[4].room_notes = ['PRIVATE_MARK', 12, 'x'.repeat(200)];
    design.design_progress.items[5].room_check = 'repair';
    design.design_progress.items[5].room_notes = ['布局冲突'];
    await ready(h, design);
    assert.equal(h.page.data.designRows[4].roomCheck, '');
    assert.equal(h.page.data.designRows[5].roomCheck, '');
  });
}

const chooseFull = page => page.selectBatchMode({ currentTarget: { dataset: { mode: 'whole' } } });

for (const extension of ['ts', 'js']) {
  test(`${extension}: whole authorization requires an accurate server quote, second confirmation and a single frozen request`, async () => {
    const h = harness('agentdetail', extension), modals = [], q = quotedDesign();
    h.wx.showModal = modal => modals.push(modal);
    await ready(h, q);
    const p = h.page;
    p.openDesignList();
    assert.equal(p.data.designBatch.whole, false);
    p.tryOneDesign();
    chooseFull(p);
    assert.equal(p.data.designBatch.whole, true);
    assert.equal(p.data.designBatch.full.cost, 176);
    assert.ok(!JSON.stringify(p.data).includes('f'.repeat(32)));
    p.confirmDesignBatch(); p.confirmDesignBatch();
    assert.equal(modals.length, 1);
    assert.match(modals[0].content, /22 张.*8 灵石.*176 灵石/);
    assert.match(modals[0].content, /自动分批/);
    assert.match(modals[0].content, /模型用量另计.*重绘需另行确认/);
    assert.equal(h.calls.create.length, 0);
    modals[0].success({ confirm: false });
    assert.equal(h.calls.create.length, 0);
    p.confirmDesignBatch();
    q.design_progress.full_batch_token = 'b'.repeat(32);
    h.deliver(q);
    modals[1].success({ confirm: true });
    assert.equal(h.calls.create.length, 0);
    chooseFull(p); p.confirmDesignBatch(); modals[2].success({ confirm: true }); modals[2].success({ confirm: true });
    await tick();
    assert.equal(h.calls.create.length, 1);
    assert.equal(h.calls.create[0].prompt, '整套出图 ' + 'b'.repeat(32) + ' 22 176');
    assert.deepEqual(h.calls.create[0].attachment_ids, []);
    assert.equal(h.calls.create[0].source_artifact_id, '');
  });

  test(`${extension}: whole authorization fails closed on incomplete offers and hides private commands`, async () => {
    const h = harness('agentdetail', extension), q = quotedDesign();
    await ready(h, q);
    for (const change of [{ full_batch_token: '' }, { full_batch_count: 21 }, { full_batch_max_stones: 175 }, { unit_stones: Number.MAX_SAFE_INTEGER }]) {
      h.deliver({ ...q, design_progress: { ...q.design_progress, ...change } });
      assert.ok(!h.page.data.designBatch?.full);
    }
    h.deliver({ ...q, usage: { unknown: true } });
    assert.ok(!h.page.data.designBatch?.full);
    q.design_progress.items[6].status = 'unknown'; h.deliver(q);
    assert.ok(!h.page.data.designBatch?.full);
    const secret = '整套出图 ' + 'f'.repeat(32) + ' 22 176';
    h.page.onDraftInput({ detail: { value: secret } }); await h.page.submit();
    assert.equal(h.calls.create.length, 0);
    h.deliver({ ...q, title: secret, user_message: { content_text: secret } });
    assert.doesNotMatch(h.page.data.userPrompt + h.page.data.title, /ffffffff/);
    const summary = require(path.join(root, 'utils/agent-task-state.js')).taskSummary({ ...row(3), title: secret.slice(0, 23) });
    assert.doesNotMatch(summary.title, /ffffffff/);
  });

  test(`${extension}: whole batch keeps in-flight approval and cancellation scoped to the same chain`, async () => {
    const prompts = [], posted = [], template = 'template_Foobar_123456789';
    let reject;
    const h = harness('agentdetail', extension, {
      getNotificationSettings: async () => ({ enabled: true, template_id: template, subscribed: false }),
      subscribeRun: async task => { posted.push(task); return { task_no: task, subscribed: true }; },
      cancelRun: () => new Promise((_, fail) => { reject = fail; }),
    });
    h.wx.requestSubscribeMessage = options => prompts.push(options);
    const q = wholeDesign(), p = h.page;
    await ready(h, q);
    p.setData({ documentBusy: true, documentAuthOpen: true, documentError: '过期操作' });
    p.subscribeReminder();
    h.deliver({ ...q, status: 'completed', next_batch_task_no: run(6) });
    h.deliver({ ...q, task_no: run(6) }); await tick();
    assert.equal(p.data.documentAuthOpen, false);
    assert.equal(p.data.documentBusy, false);
    assert.equal(p.data.documentError, '');
    p.subscribeReminder();
    assert.equal(prompts.length, 1);
    prompts[0].success({ [template]: 'accept' }); await tick();
    assert.deepEqual(posted, [q.task_no]);
    assert.equal(p.data.reminderSubscribed, true);
    const cancelling = p.cancelRun();
    h.deliver({ ...q, status: 'completed', task_no: run(6), next_batch_task_no: run(7) });
    h.deliver({ ...q, task_no: run(7) }); await tick();
    assert.equal(p.data.cancelling, true);
    reject(new Error('network')); await cancelling;
    assert.equal(p.data.cancelling, false);
    assert.equal(h.calls.watchers.at(-1).refreshes, 1);
    assert.match(h.calls.toasts.at(-1).title, /取消未确认/);
    assert.deepEqual(h.calls.cancel, [run(6)]);
    p.startRun(run(8)); h.deliver({ ...q, task_no: run(8) }); await tick();
    p.subscribeReminder();
    p.startRun(run(9)); h.deliver({ ...q, task_no: run(9) }); await tick();
    prompts[1].success({ [template]: 'accept' }); await tick();
    assert.deepEqual(posted, [q.task_no]);
  });

  test(`${extension}: whole batch follows the server-owned next run without a new POST or loss of progress`, async () => {
    const h = harness('agentdetail', extension), first = wholeDesign();
    await ready(h, first);
    h.page.onDraftInput({ detail: { value: '保留草稿' } });
    const old = h.calls.watchers[0];
    h.deliver({ ...first, status: 'completed', next_batch_task_no: run(6) });
    assert.equal(old.stops, 1);
    assert.equal(h.calls.watchers.at(-1).options.taskNo, run(6));
    assert.equal(h.page.data.designView.completed, 5);
    assert.equal(h.page.data.canContinue, false);
    const successor = h.calls.watchers.at(-1).options;
    successor.onError({ recoverable: true, message: '暂时无法读取任务，正在自动重试' });
    assert.match(h.page.data.connectionText, /进度同步较慢/);
    assert.equal(h.page.data.canCancel, true);
    const next = { ...first, task_no: run(6), design_progress: { ...first.design_progress, full_batch_active: true } };
    h.deliver(next);
    assert.equal(h.page.data.connectionText, '');
    assert.equal(h.page.data.draft, '保留草稿');
    assert.equal(h.page.data.designView.automatic, true);
    old.options.onSnapshot(first);
    assert.equal(h.page.data.taskNo, run(6));
    h.deliver({ ...next, status: 'completed', next_batch_task_no: run(5) });
    assert.equal(h.calls.watchers.length, 2);
    assert.equal(h.calls.create.length, 0);
  });
}

test('whole approval and reminder controls stay in context, PDF completion needs a current file', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file), h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  await ready(h, wholeDesign());
  h.page.toggleMore();
  assert.doesNotMatch(screen(), /subscribeReminder/);
  h.page.setData({ showRunReminder: true });
  assert.match(screen(), /subscribeReminder/);
  assert.match(screen(), /在「我的任务」查看进度/);
  h.page.closeMore();
  assert.doesNotMatch(screen(), /subscribeReminder/);
  h.calls.watchers.at(-1).options.onConnection('reconnecting');
  assert.equal((screen().match(/进度同步较慢/g) || []).length, 1);
  assert.doesNotMatch(screen(), /在「我的任务」查看进度/);
  h.calls.watchers.at(-1).options.onConnection('live');
  const q = quotedDesign();
  h.deliver({ ...q, design_progress: { ...q.design_progress, full_batch_paused: true } });
  assert.match(screen(), /自动出图已暂停/);
  assert.match(screen(), /安排出图/);
  h.deliver(q); h.page.openDesignList(); chooseFull(h.page);
  assert.doesNotMatch(screen(), /分批确认/);
  h.page.toggleBatchEditor();
  const sheet = screen();
  for (const label of ['分批确认', '整套授权', '176 灵石', '按清单顺序自动生成', '授权生成剩余 22 张', 'confirmDesignBatch']) assert.ok(sheet.includes(label), label);
  assert.doesNotMatch(sheet, /ffffff|仅执行本批/);
  h.page.closeDesignList();
  q.design_progress.items = q.design_progress.items.slice(0,5);
  q.design_progress.total = 5;
  q.design_progress.pdf_state = 'pending';
  h.deliver({ ...q, status: 'executing_tool' });
  assert.match(screen(), /正在整理 PDF/);
  assert.doesNotMatch(screen(), /PDF 待生成/);
  h.deliver(q);
  assert.match(screen(), /PDF 待生成/);
  h.deliver({ ...q, documents:[{document_no:id('doc',1), title:'旧文件',version_no:1}] });
  assert.match(screen(), /PDF 待生成/);
  h.deliver({ ...q, documents:[{document_no:id('doc',2), title:'本次方案', version_no:2, current_run:true}] });
  assert.doesNotMatch(screen(), /PDF 待生成/);
  for (const pdf_state of ['generated', undefined]) {
    h.deliver({ ...q, design_progress: { ...q.design_progress, pdf_state }, documents: [] });
    assert.doesNotMatch(screen(), /PDF 待生成|发送“继续”/);
    assert.match(screen(), /核对 PDF/);
  }
});

const tapRow = id => ({ currentTarget: { dataset: { id } } });
for (const extension of ['ts', 'js']) {
  test(`${extension}: confirm only the selected ordered targets, at most three, with no duplicate requests`, async () => {
    const h = harness('agentdetail', extension), confirmations = [], design = editableDesign();
    h.wx.showModal = options => confirmations.push(options);
    await ready(h, design);
    const p = h.page;
    assert.equal(p.data.canRetry, false, 'never replay the entire paid workflow');
    assert.equal(p.data.designBatch.failedCount, 2);
    p.openDesignList();
    p.chooseDesignItem(tapRow('D1P1R3'));
    assert.equal(p.data.designBatch.picks.length, 0, 'unsettled items cannot be selected');
    for (const n of [5, 2, 4, 6]) p.chooseDesignItem(tapRow('D1P1R' + n));
    assert.equal(p.data.designBatch.picks.length, 3);
    p.moveDesignUp(tapRow('D1P1R2'));
    assert.deepEqual(plain(p.data.designBatch.picks.map(r => r.id)), ['D1P1R2', 'D1P1R5', 'D1P1R4']);
    assert.equal(p.data.designBatch.cost, 24);
    h.deliver(design);
    assert.equal(p.data.designBatch.cost, 24);
    p.confirmDesignBatch(); p.confirmDesignBatch();
    assert.equal(confirmations.length, 1);
    assert.match(confirmations[0].content, /餐厅.*房间5.*房间4/s);
    assert.match(confirmations[0].content, /24 灵石/);
    assert.match(confirmations[0].content, /模型用量另计.*重绘需另行确认/);
    confirmations[0].success({ confirm: false });
    assert.equal(h.calls.create.length, 0);
    p.selectDesignFailures();
    assert.deepEqual(plain(p.data.designBatch.picks.map(r => r.id)), ['D1P1R2', 'D1P1R4']);
    p.tryOneDesign();
    assert.equal(p.data.designBatch.cost, 8);
    p.confirmDesignBatch();
    confirmations[1].success({ confirm: true }); confirmations[1].success({ confirm: true });
    await tick();
    assert.equal(h.calls.create.length, 1);
    const request = h.calls.create[0];
    assert.equal(request.prompt, '按计划出图 ' + design.design_progress.batch_token + ' D1P1R2');
    assert.deepEqual(request.attachment_ids, []);
    assert.equal(request.source_artifact_id, '');
    assert.equal(p.data.taskNo, run(9));
    h.deliver(snapshot(9, { user_message: { content_text: request.prompt }, status: 'failed', retryable: true }));
    assert.doesNotMatch(p.data.userPrompt, /aaaaaa/);
    assert.equal(p.data.canRetry, false);
  });

  test(`${extension}: a plan never reuses a changed quote, in-flight run, unverified target, stale page, or a user's unrelated draft`, async () => {
    const h = harness('agentdetail', extension), p = h.page, design = editableDesign(), modals = [];
    h.wx.showModal = opts => modals.push(opts);
    await ready(h, design);
    p.openDesignList(); p.tryOneDesign(); p.confirmDesignBatch();
    design.design_progress.batch_token = 'd'.repeat(32);
    h.deliver(design);
    modals[0].success({ confirm: true });
    assert.equal(h.calls.create.length, 0);
    assert.equal(p.data.designBatch.picks.length, 0);
    p.openDesignList(); p.tryOneDesign(); p.setData({ draft: '要留着的草稿' }); p.confirmDesignBatch();
    assert.equal(modals.length, 1);
    assert.equal(p.data.draft, '要留着的草稿');
    p.setData({ draft: '' });
    p.openDesignList(); p.tryOneDesign(); p.confirmDesignBatch(); p.onHide();
    modals[1].success({ confirm: true });
    assert.equal(h.calls.create.length, 0);
    const other = harness('agentdetail', extension);
    await ready(other, { ...design, status: 'executing_tool' });
    assert.equal(other.page.data.designBatch, null);
    for (const patch of [{ batch_token: undefined }, { unit_stones: -1 }, { unit_stones: Number.MAX_SAFE_INTEGER }, { batch_token: 'x'.repeat(32) }]) {
      other.deliver({ ...design, design_progress: { ...design.design_progress, ...patch } });
      assert.equal(other.page.data.designBatch, null);
    }
    other.deliver(design);
    other.page.onDraftInput({ detail: { value: '按计划出图 ' + design.design_progress.batch_token + ' D1P1R5' } });
    await other.page.submit();
    assert.equal(other.calls.create.length, 0);
    assert.match(other.page.data.submitError, /清单/);
  });

  test(`${extension}: after an ambiguous batch submission only the original request can be checked`, async () => {
    const h = harness('agentdetail', extension, { createRun: () => Promise.reject(new Error('network')) });
    h.wx.showModal = opts => opts.success({ confirm: true });
    await ready(h, editableDesign());
    h.page.openDesignList(); h.page.selectDesignFailures(); h.page.confirmDesignBatch(); await tick();
    assert.equal(h.page.data.pendingSubmission, true);
    assert.equal(h.calls.create.length, 1);
    assert.ok(h.calls.create[0].prompt.endsWith(' D1P1R2 D1P1R4'));
    const restored = harness('agentdetail', extension, {}, h.storage);
    await ready(restored, editableDesign());
    assert.doesNotMatch(restored.page.data.draft, /aaaaaa/);
    restored.page.openDesignList(); restored.page.tryOneDesign(); restored.page.confirmDesignBatch();
    assert.equal(restored.calls.create.length, 0);
    await restored.page.submit();
    assert.deepEqual(restored.calls.create[0], h.calls.create[0]);
  });

  test(`${extension}: opt-in task notifications need direct user acceptance and stay bound to one active run`, async () => {
    const template = 'template_Foobar_123456789', posted = [], settings = [], prompts = [];
    const h = harness('agentdetail', extension, {
      getNotificationSettings: async task => { settings.push(task); return { enabled: true, template_id: template, subscribed: false }; },
      subscribeRun: async (task, id) => { posted.push([task, id]); return { task_no: task, subscribed: true }; },
    });
    h.wx.requestSubscribeMessage = options => prompts.push(options);
    await ready(h, wholeDesign());
    h.deliver(wholeDesign());
    assert.deepEqual(settings, [run(5)]);
    assert.equal(h.page.data.showRunReminder, true);
    assert.equal(prompts.length, 0);
    h.page.subscribeReminder(); h.page.subscribeReminder();
    assert.equal(prompts.length, 1);
    assert.deepEqual(plain(prompts[0].tmplIds), [template]);
    prompts[0].success({ [template]: 'reject' }); await tick();
    assert.equal(posted.length, 0);
    assert.equal(h.page.data.reminderSubscribed, false);
    assert.match(h.page.data.reminderHint, /在「我的任务」查看进度/);
    h.page.subscribeReminder(); prompts[1].success({ [template]: 'accept' }); await tick();
    assert.deepEqual(posted, [[run(5), template]]);
    assert.equal(h.page.data.reminderSubscribed, true);
    h.page.subscribeReminder(); assert.equal(prompts.length, 2);
    h.deliver(editableDesign());
    assert.equal(h.page.data.showRunReminder, false);
    h.page.startRun(run(6)); h.deliver(snapshot(6, { status: 'waiting_child_task' })); await tick();
    h.page.subscribeReminder(); h.page.onHide(); prompts[2].success({ [template]: 'accept' }); await tick();
    assert.equal(posted.length, 1);
  });

  test(`${extension}: absent reminder configuration, disabled capabilities and saved opt-ins never cause a permission popup`, async () => {
    for (const value of [{ enabled: false }, { enabled: true, template_id: '' }, { enabled: true, template_id: 'template_Foobar_123456789', subscribed: true }]) {
      const h = harness('agentdetail', extension, { getNotificationSettings: async () => value });
      h.wx.requestSubscribeMessage = () => assert.fail('no new approval');
      await ready(h, wholeDesign());
      assert.equal(h.page.data.showRunReminder, !!value.subscribed);
      h.page.subscribeReminder();
    }
  });
}

test('compiled drawing checklist shows chosen order and fee without the batch code', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file), h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  await ready(h, editableDesign());
  assert.match(screen(), /安排出图/);
  h.page.openDesignList(); h.page.selectDesignFailures();
  for (const visible of ['只补失败', '试一张', '待核实', '上移', '生成这 2 张 · 16 灵石', 'confirmDesignBatch', '下一批']) assert.ok(screen().includes(visible), visible);
  assert.doesNotMatch(screen(), /aaaaaa|重试原任务/);
});

test('lost subscription receipt is reconciled before asking for another permission', async () => {
  let checks = 0, prompts = 0;
  const template = 'approved_template_001';
  const h = harness('agentdetail', 'js', {
    getNotificationSettings: async () => ({ enabled: true, template_id: template, subscribed: ++checks > 1 }),
    subscribeRun: async () => { throw new Error('network'); },
  });
  h.wx.requestSubscribeMessage = opts => { prompts++; opts.success({ [template]: 'accept' }); };
  await ready(h, wholeDesign());
  h.page.subscribeReminder(); await tick(); h.page.subscribeReminder();
  assert.equal(h.page.data.reminderSubscribed, true);
  assert.equal(prompts, 1);
  assert.equal(h.page.data.reminderHint, '');
});

test('unknown billing and restored rejections never offer a blind full retry', async () => {
  const h = harness('agentdetail', 'js', { createRun: () => Promise.reject(new Error('timeout')) });
  await ready(h, snapshot(5, { status: 'failed', attachments: [], retryable: true, error_code: 'provider_outcome_unknown' }));
  assert.equal(h.page.data.canRetry, false);
  h.deliver(editableDesign());
  h.wx.showModal = opts => opts.success({ confirm: true });
  h.page.openDesignList(); h.page.selectDesignFailures(); h.page.confirmDesignBatch(); await tick();
  assert.equal(h.calls.create.length, 1);
  const restored = harness('agentdetail', 'js', {
    createRun: () => Promise.reject(Object.assign(new Error('已过期'), { outcome: 'rejected' })),
  }, h.storage);
  await ready(restored, editableDesign());
  await restored.page.submit();
  assert.equal(restored.page.data.draft, '');
  assert.equal(restored.page.data.pendingSubmission, false);
  await restored.page.submit();
  assert.equal(restored.calls.create.length, 1, 'no fallback to a generic prompt after a rejected replay');
});

test('409 drops the stale quote and opens the newest task without replaying the command', async () => {
  const design = editableDesign();
  const h = harness('agentdetail', 'js', {
    createRun: async () => { throw Object.assign(new Error('已过期'), { statusCode: 409, outcome: 'rejected' }); },
    getConversation: async () => ({ conversation: { conversation_id: conv, last_run_task_no: run(8) } }),
  });
  h.wx.showModal = opts => opts.success({ confirm: true });
  await ready(h, design);
  h.page.openDesignList(); h.page.selectDesignFailures(); h.page.confirmDesignBatch(); await tick();
  assert.equal(h.calls.create.length, 1);
  assert.deepEqual(h.calls.conversation, [{ no: conv, query: { limit: 1 } }]);
  assert.equal(h.page.data.taskNo, run(8));
  assert.equal(h.page.data.pendingSubmission, false);
  assert.match(h.calls.toasts.at(-1).title, /计划已更新/);
  h.deliver({ ...design, task_no: run(8) });
  assert.equal(h.page.data.designBatch, null, 'an identical, rejected quote cannot be reconfirmed');
  design.design_progress.batch_token = 'e'.repeat(32);
  h.deliver({ ...design, task_no: run(8) });
  assert.equal(h.page.data.designBatch.picks.length, 0);
  assert.equal(h.calls.create.length, 1);
});

test('a failed refresh after a quote conflict leaves the original plan read-only with clear guidance', async () => {
  const h = harness('agentdetail', 'js', {
    createRun: async () => { throw Object.assign(new Error('冲突'), { statusCode: 409, outcome: 'rejected' }); },
    getConversation: async () => { throw new Error('offline'); },
  });
  h.wx.showModal = opts => opts.success({ confirm: true });
  await ready(h, editableDesign());
  h.page.openDesignList(); h.page.tryOneDesign(); h.page.confirmDesignBatch(); await tick();
  h.deliver(editableDesign());
  assert.equal(h.page.data.designBatch, null);
  assert.match(h.page.data.submitError, /会话记录/);
  assert.equal(h.calls.create.length, 1);
  h.deliver(snapshot(5, { status: 'failed', error_code: 'design_plan_changed', retryable: true }));
  assert.equal(h.page.data.canRetry, false);
  assert.match(h.page.data.taskError, /计划/);
});

test('a text-only model cannot confirm a paid plan or lose the chosen rooms', async () => {
  const h = harness('agentdetail', 'js', { listModels: () => Promise.resolve({
    models: [{ model_code: 'model_a', display_name: '文字助手', capabilities: ['text'] }], default_model_code: 'model_a',
  }) });
  let prompted = false;
  h.wx.showModal = () => { prompted = true; };
  await ready(h, editableDesign());
  h.page.openDesignList(); h.page.tryOneDesign(); h.page.confirmDesignBatch();
  assert.equal(prompted, false);
  assert.equal(h.page.data.designBatch.picks.length, 1);
  assert.equal(h.calls.create.length, 0);
  assert.match(h.page.data.submitError, /支持出图/);
});

function failedAnalysis() {
  const started_at = '2026-12-14T02:32:00+08:00';
  return snapshot(1, {
    intent: intent({ domain: 'architecture', workflow: 'floorplan_color', scope: 'all', expected_output: 'pdf' }),
    status: 'failed', retryable: true, error_code: 'provider_error', error_message: '任务处理暂不可用，请稍后查看',
    user_message: { content_text: '按参考图风格渲染平面图。'.repeat(9) + '每层附原图和对应的彩平。' },
    assistant_message: { content_text: '我先核对楼层和房间，再列出出图清单和费用。\n' },
    usage: { unknown: true }, artifacts: [], documents: [],
    steps: [
      { step_code: 'read_files', step_name: '读取资料', status: 'completed' },
      { step_code: 'understand_requirements', step_name: '理解需求', status: 'completed' },
      { step_code: 'read', tool_name: 'read_document', step_name: '拆分文档', status: 'completed' },
      { step_code: 'analyze', tool_name: 'analyze_plan', step_name: '识别平面图', status: 'failed', error_code: 'provider_error' },
      { step_code: 'finalize_result', step_name: '整理最终结果', status: 'running', started_at },
    ],
  });
}
for (const extension of ['ts', 'js']) {
  test(extension + ': mobile PDF failure stops stale timers, removes progress copy and only rechecks status', async () => {
    const h = harness('agentdetail', extension), failed = failedAnalysis();
    await ready(h, failed);
    const page = h.page;
    assert.equal(page.data.steps.at(-1).status, 'stopped');
    assert.equal(page.data.steps.at(-1).durationText, '');
    assert.equal(page.data.stepsDone, 3);
    assert.equal(page.data.hasAnswer, false);
    assert.equal(page.data.canRetry, false);
    assert.match(page.data.issue.title, /平面图识别/);
    assert.match(page.data.issue.detail, /拆分/);
    assert.match(page.data.issue.detail, /PDF/);
    assert.match(page.data.usageText, /待核实/);
    page.refreshChat(); page.refreshChat(); page.retryRun();
    assert.equal(h.calls.watchers.at(-1).refreshes, 1);
    assert.equal(h.calls.create.length, 0);
    h.deliver({ ...failed, error_code: 'plan_request_rejected' });
    assert.match(page.data.issue.detail, /未接受|拒绝/);
    page.archiveTurn();
    assert.equal(page.data.turns[0].answerText, '');
    assert.equal(page.data.turns[0].answerHtml, '');
    assert.match(page.data.turns[0].issue.title, /平面图识别/);
    h.deliver({ ...failed, status: 'cancelled', usage: {}, error_message: '', assistant_message: { content_text: '保留已完成内容' } });
    assert.equal(page.data.steps.at(-1).status, 'stopped');
    assert.equal(page.data.answerPlain, '保留已完成内容');
  });

  test(extension + ': mobile PDF workflow labels match deliverables and long instructions remain accessible', async () => {
    const h = harness('agentdetail', extension), s = failedAnalysis(), page = h.page;
    const doc = { document_no: id('doc', 17), title: '平面对比册', version_no: 2 };
    await ready(h, s);
    assert.equal(page.data.promptLong, true);
    assert.equal(page.data.promptExpanded, false);
    page.togglePrompt({ currentTarget: { dataset: { task: run(1) } } });
    h.deliver(s);
    assert.equal(page.data.promptExpanded, true);
    assert.equal(page.data.userPrompt, s.user_message.content_text);
    assert.match(page.data.delivery.title, /对比/);
    assert.match(page.data.delivery.plan, /原图.*彩平/);
    assert.doesNotMatch(page.data.delivery.plan, /房间/);
    h.deliver(snapshot(1, { intent: s.intent, documents: [doc], assistant_message: { content_text: s.assistant_message.content_text + '已交付对比文件。' } }));
    assert.equal(page.data.documents.length, 1);
    assert.equal(page.data.answerPlain, '已交付对比文件。');
    page.openDocument({ currentTarget: { dataset: { id: doc.document_no } } });
    assert.equal(h.calls.documents[0].document_no, doc.document_no);
    page.startRun(run(5)); h.deliver(wholeDesign());
    assert.equal(page.data.promptExpanded, false);
    assert.match(page.data.delivery.title, /方案册/);
    assert.match(page.data.delivery.plan, /房间/);
    assert.equal(page.data.designView.completed, 5);
    h.deliver(snapshot(5, { intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer'), artifacts: [] }));
    assert.equal(page.data.delivery, null);
    assert.equal(page.data.issue, null);
    assert.equal(page.data.compactReply, true);
  });

  test(extension + ': page-book entry appears only after the server publishes a valid page-book state', async () => {
    const h=harness('agentdetail',extension), value=wholeDesign();
    await ready(h,value);assert.equal(h.page.data.pageBookStatus,'');
    value.design_progress.page_book_status='outline';h.deliver(value);assert.equal(h.page.data.pageBookStatus,'outline');
    value.design_progress.page_book_status='running';h.deliver(value);assert.equal(h.page.data.pageBookStatus,'running');
    value.design_progress.page_book_status='internal_unknown';h.deliver(value);assert.equal(h.page.data.pageBookStatus,'');
    const markup=fs.readFileSync(path.join(root,'pages/agentdetail/agentdetail.wxml'),'utf8');
    assert.match(markup,/wx:if="\{\{pageBookStatus\}\}"[^>]*page-book\?task_no=\{\{taskNo\}\}/);
    assert.match(markup,/查看逐页版 PDF/);assert.match(markup,/继续查看逐页进度/);
  });
}

test('mobile PDF failure renders a single actionable explanation without a rating or hidden retry', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  const h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  await ready(h, failedAnalysis());
  assert.match(screen(), /核对状态/);
  assert.match(screen(), /refreshChat/);
  assert.match(screen(), /展开需求/);
  assert.doesNotMatch(screen(), /我先核对|有帮助|朗读回复|复制回复|重试原任务|任务处理暂不可用|INTERNAL_METADATA|work-step--running/);
  h.page.toggleSteps();
  assert.doesNotMatch(screen(), /work-step--running/);
  h.page.togglePrompt({ currentTarget: { dataset: { task: run(1) } } });
  assert.match(screen(), /收起需求/);
});

test('mobile PDF detail explicitly overrides the native 184px button defaults', () => {
  const style = fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxss'), 'utf8');
  assert.match(style, /button:not\(\[size=['"]mini['"]\]\)\s*\{[^}]*width:\s*auto;[^}]*margin-left:\s*0;/);
  const controls = fs.readFileSync(path.join(root, 'styles/agent-controls.wxss'), 'utf8');
  assert.ok(style.includes('styles/agent-controls.wxss'));
  assert.ok(controls.includes('.composer button.add-button { flex: 0 0 78rpx;'));
  const shared = fs.readFileSync(path.join(root, 'styles/agent-send.wxss'), 'utf8');
  assert.ok(shared.split('.composer button.send-button {')[1].split('}')[0].includes('flex: 0 0 70rpx;'));
  assert.ok(controls.split('.nav-tools button.nav-action {')[1].split('}')[0].includes('width: 100%;'));
  assert.match(style, /\.input-pill \.composer-input\s*\{[^}]*width:\s*0;/);
});

test('long instructions clamp the inner text so bubble padding never exposes a fourth line', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxml'), 'utf8');
  assert.equal((wxml.match(/class="msg-text">\s*<text class="[^"]*msg-text--folded/g) || []).length, 2, 'current and archived prompts');
});
test('waiting between tool calls does not promise a final PDF or restart a stale timer', async () => {
  const h = harness('agentdetail', 'js');
  const failed = failedAnalysis();
  await ready(h, { ...failed, status: 'waiting_tool', current_stage: 'plan_next_step', error_code: '', error_message: '', usage: {},
    steps: failed.steps.slice(0, 3) });
  assert.equal(h.page.data.statusLabel, '正在安排下一步');
  assert.equal(h.page.data.issue, null);
  h.deliver(failed);
  assert.equal(h.page.applyEvent({ event: 'step.updated', data: { task_no: run(1), step: 'finalize_result', status: 'running' } }), false);
  assert.equal(h.page.data.steps.at(-1).status, 'stopped');
});

test('approved mobile conversation keeps natural schedule rows with icons, skips prose and preserves the original copy', async () => {
  const h = harness('agentdetail', 'js');
  const daily = text => snapshot(1, { attachments: [], artifacts: [], intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer'),
    assistant_message: { content_text: text } });
  const invitation = '# 四月聚会\n\n欢迎来参加。\n\n周五晚上 7 点\n东湖艺术馆\n\n请带上笔记本。';
  await ready(h, daily(invitation));
  assert.equal(h.page.data.meeting.time, '周五晚上 7 点');
  assert.equal(h.page.data.meeting.place, '东湖艺术馆');
  assert.match(h.page.data.meeting.before, /四月聚会/);
  assert.match(h.page.data.meeting.after, /带上笔记本/);
  h.page.copyAnswer(); assert.equal(h.calls.clipboard[0], invitation);
  h.page.archiveTurn();
  assert.equal(h.page.data.turns[0].meeting.place, '东湖艺术馆');
  h.deliver(daily('时间：2027年4月18日 15:30\n地点：海棠路 105 号'));
  assert.equal(h.page.data.meeting.time, '2027年4月18日 15:30');
  assert.equal(h.page.data.meeting.place, '海棠路 105 号');
  for (const value of ['昨天 8 点，我们一起去了商店。', '时间：尽快\n地点：还不确定', '周五早上 8 点\n带上一本书。', '~~~\n周五下午 4 点\n东湖艺术馆\n~~~', '周五下午 4 点\n[店](https://example.invalid)']) {
    h.deliver(daily(value)); assert.equal(h.page.data.meeting, null, value);
  }
});

test('approved mobile design prioritizes the feature image and keeps reminder access under more', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  const h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  await ready(h, wholeDesign());
  h.page.setData({ showRunReminder: true });
  assert.doesNotMatch(screen(), /建筑设计方案册 PDF|本轮结束提醒我/);
  for (const label of ['"name":"mic"', 'stop-square', '出图清单', '全部 5 张']) assert.ok(screen().includes(label), label);
  h.page.toggleMore();
  assert.match(screen(), /本轮结束提醒我/);
  h.page.closeMore();
  h.deliver(snapshot(5, { intent: intent({ domain: 'general', workflow: 'general', expected_output: 'text' }, 'answer'),
    attachments: [], artifacts: [], assistant_message: { content_text: '周日下午 2 点\n新城咖啡馆' } }));
  for (const label of ['meeting-clock', 'meeting-pin', '"name":"mic"', '新城咖啡馆']) assert.ok(screen().includes(label), label);
  assert.doesNotMatch(screen(), /建筑设计方案册|工作流|整套出图|stop-square/);
});

async function checkArchitecturalDelivery(check) {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  for (const workflow of ['floorplan_color', 'design_document']) {
    const h = harness('agentdetail', 'js');
    const s = wholeDesign();
    s.status = 'completed';
    s.intent = intent({domain: 'architecture', workflow, expected_output: 'pdf'});
    const items = s.design_progress.items.filter(i => i.status === 'completed' && (workflow === 'design_document' || i.kind === 'color_plan'));
    s.design_progress = { items, total: items.length, completed: items.length };
    s.documents = [{ document_no: id('doc', 5), title: '本次交付文件', current_run: true },
      { document_no: id('doc', 1), title: '过往版本' }];
    const visible = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
    await ready(h, s);
    await check({ h, s, items, visible });
  }
}

test('completed architectural PDFs follow the latest drawing, previous files open in history', { skip: !fs.existsSync(wcc) }, async () => {
  await checkArchitecturalDelivery(({ h, s, items, visible }) => {
    const text = visible();
    assert.ok(text.includes('本次交付文件'));
    assert.doesNotMatch(text, /文档记录|打包下载成果/);
    h.page.toggleMore();
    assert.match(visible(), /文档记录/);
    assert.doesNotMatch(text, /过往版本/);
    assert.match(text, /design-hero.*本次交付文件/);
    h.page.openVersions();
    assert.match(visible(), /过往版本/);
    h.page.closeVersions();
    h.page.openDesignList();
    h.page.chooseDesignItem({currentTarget:{dataset:{id:items[0].id}}});
    assert.match(visible(), /design-hero.*本次交付文件/);
    h.deliver({ ...s, documents: s.documents.slice(1) });
    assert.ok(visible().indexOf('过往版本') > visible().indexOf('design-hero'));
  });
});

test('completed architectural PDFs follow selected drawings and older versions stay in history', { skip: !fs.existsSync(wcc) }, async () => {
  await checkArchitecturalDelivery(({ h, items, visible }) => {
    h.page.openDesignList();
    h.page.chooseDesignItem({ currentTarget: { dataset: { id: items[0].id } } });
    const selected = visible();
    assert.ok(selected.includes('本次交付文件') && selected.includes('design-hero'));
    assert.ok(selected.indexOf('本次交付文件') > selected.indexOf('design-hero'));
    assert.doesNotMatch(selected, /过往版本/);

    h.page.openVersions();
    const history = visible();
    assert.ok(history.includes('本次交付文件') && history.includes('design-hero'));
    assert.ok(history.indexOf('本次交付文件') > history.indexOf('design-hero'));
    assert.ok(history.indexOf('过往版本') > history.indexOf('design-hero'));
    h.page.closeVersions();
    assert.equal(visible(), selected);
  });
});

for (const extension of ['ts', 'js']) {
  test(`${extension}: progress refreshes distinguish signed changes from invalid frames and preserve the active task`, async () => {
    const h = harness('agentdetail', extension); await ready(h, wholeDesign());
    const { onEvent, onConnection, onError } = h.calls.watchers.at(-1).options;
    const current = run(5);
    for (const [event, data] of [
      ['step.updated', { step: 'read_document_1', status: 'pending' }],
      ['tool.started', { tool: 'read_document', status: 'running' }],
      ['tool.completed', { tool: 'analyze_plan', status: 'completed' }],
      ['attachment.processed', { attachment_id: att(2) }],
      ['artifact.created', { artifact_id: art(1) }],
      ['document.created', { document_no: id('doc', 1), version_no: 1, title: '方案册' }],
      ['run.status', { task_no: current, status: 'failed' }],
      ['run.completed', { task_no: current, status: 'completed' }],
    ]) assert.equal(onEvent({ event, data }), 'snapshot', event);
    assert.equal(h.page.data.status, 'waiting_child_task');
    assert.equal(onEvent({ event: 'step.updated', data: { step: 'new', status: 'invalid' } }), false);
    assert.equal(onEvent({ event: 'run.failed', data: { task_no: run(1), status: 'failed' } }), false);
    assert.equal(onEvent({ event: 'unrecognized', data: {} }), false);
    for (const state of ['syncing', 'live', 'polling']) {
      onConnection(state); assert.equal(h.page.data.connectionText, '');
    }
    h.page.refreshChat(); onConnection('reconnecting');
    assert.equal(h.page.data.refreshing, false);
    assert.match(h.page.data.connectionText, /同步/);
    onError({ recoverable: true, message: '网络异常' });
    assert.equal(h.page.data.error, ''); assert.equal(h.page.data.hasSnapshot, true);
    assert.equal(h.page.data.designView.completed, 5);
    onConnection('live'); assert.equal(h.page.data.connectionText, '');
    assert.deepEqual(h.calls.create, []); assert.deepEqual(h.calls.cancel, []);
  });
}


for (const ext of ['ts', 'js']) {
  test('history distinguishes a pending quote from a retry without exposing the quote ' + ext, async () => {
    const list = harness('agenthistory', ext, { listConversations: async () => ({ items: [
      { ...row(1), last_run_status: 'retry_waiting', image_confirmation_pending: true },
      { ...row(2), last_run_status: 'retry_waiting' }, { ...row(3), image_confirmation_pending: true },
    ], next_cursor: '' }) });
    list.page.onLoad(); await tick();
    assert.deepEqual(plain(list.page.data.items.map(x => x.status_label)), ['待确认绘图', '稍后继续', '本轮结束']);
    assert.equal(list.page.data.items[0].filter, 'waiting');
    const pending = snapshot(1, { status: 'retry_waiting', error_code: 'image_confirmation_required',
      intent: { ...intent(), image_quote: { quote_id: 'a'.repeat(64), count: 1, unit_stones: 2 } } });
    const h = harness('agentdetail', ext, { getConversation: async () => ({ runs: [pending] }) });
    await ready(h, pending); h.page.openRunHistory(); await tick();
    assert.equal(h.page.data.historyRuns[0].status_label, '待确认绘图');
    assert.equal(JSON.stringify(h.page.data.historyRuns).includes('quote_id'), false);
  });

  test('image confirmation is explicit and bound to the pending task ' + ext, async () => {
    const quote = { quote_id: 'a'.repeat(64), count: 2, unit_stones: 7 };
    const pending = snapshot(1, { status: 'retry_waiting', error_code: 'image_confirmation_required',
      artifacts: [], intent: { ...intent({ expected_count: 2 }), image_quote: quote } });
    const reply = deferred(), approved = [];
    const h = harness('agentdetail', ext, { confirmImages(no, q) { approved.push([no, plain(q)]); return reply.promise; } });
    await ready(h, snapshot(1, { status: 'understanding' }));
    // A valid quote transition fetches the authoritative price without treating
    // the event as a broken stream or allowing approval from the event alone.
    assert.equal(h.page.applyEvent({ event: 'run.status', data: { status: 'retry_waiting', task_no: run(1) } }), 'snapshot');
    assert.equal(h.page.data.status, 'understanding');
    assert.equal(h.page.data.imageQuote, null);
    h.deliver(pending);
    assert.equal(h.page.data.statusLabel, '待确认绘图');
    assert.equal(h.page.data.currentStepLabel, '');
    assert.equal(h.page.data.imageQuote.total, 14);
    assert.equal(h.page.applyEvent({ event: 'run.status', data: { status: 'executing_tool', task_no: run(1) } }), 'snapshot');
    assert.equal(h.page.data.status, 'retry_waiting');
    const tap = id => h.page.confirmImages({ currentTarget: { dataset: { quote: id } } });
    await tap('b'.repeat(64));
    assert.equal(approved.length, 0);
    const first = tap(quote.quote_id);
    await h.page.cancelRun();
    assert.equal(h.calls.cancel.length, 0);
    await tap(quote.quote_id);
    assert.deepEqual(approved, [[run(1), { ...quote, total: 14 }]]);
    reply.resolve({}); await first;
    await tap(quote.quote_id);
    assert.equal(approved.length, 1);
    assert.equal(h.calls.create.length, 0);
    for (const patch of [{ status: 'completed' }, { status: 'cancelled' }, { cancel_requested: true }, { error_code: 'rate_limited' },
      { intent: { ...intent({ expected_count: 3 }), image_quote: quote } }]) {
      h.deliver({ ...pending, ...patch });
      assert.equal(h.page.data.imageQuote, null);
    }
  });
}

for (const extension of ['ts', 'js']) {
  test(extension + ': a fourth historical image keeps its own preview and child download slot without creating work', async () => {
    const h = harness('agentdetail', extension);
    const artifacts = Array.from({ length: 10 }, (_, i) => ({
      ...snapshot().artifacts[0], artifact_id: art(i + 1), child_task_no: 'agt_' + String(Math.floor(i / 3) + 1).repeat(28),
      image_index: i % 3, download_image_index: i % 3, preview_url: 'https://example.invalid/result' + (i + 1),
    }));
    let preview;
    h.wx.previewImage = item => { preview = item.current; item.success(); };
    await ready(h, snapshot(1, { artifacts: artifacts.slice(0, 4) }));
    assert.equal(h.page.data.artifacts.length, 4);
    const button = { currentTarget: { dataset: { id: art(4) } } };
    await h.page.previewArtifact(button); h.page.saveOriginal(button);
    assert.equal(preview, artifacts[3].preview_url);
    assert.equal(h.calls.downloads[0].child_task_no, artifacts[3].child_task_no);
    assert.equal(h.calls.downloads[0].download_image_index, 0);
    h.overrides.getRun = async () => snapshot(1, { artifacts: artifacts.slice(0,4).map((item, i) => i === 3 ? { ...item, preview_url: 'https://example.invalid/renewed4' } : item) });
    await h.page.previewFailed({ currentTarget: { dataset: { task: run(1), kind: 'artifact', id: art(4), url: artifacts[3].preview_url } } });
    assert.equal(h.page.data.artifacts[3].preview_url, 'https://example.invalid/renewed4');
    h.deliver(snapshot(1, { artifacts: artifacts.slice(0, 9) }));
    assert.equal(h.page.data.artifacts.length, 9);
    assert.equal(h.page.data.artifactsTruncated, false);
    h.deliver(snapshot(1, { artifacts: artifacts.slice(0, 9), artifacts_truncated: true }));
    assert.equal(h.page.data.artifactsTruncated, true);
    h.deliver(snapshot(1, { artifacts }));
    assert.equal(h.page.data.artifacts.length, 9);
    assert.equal(h.page.data.artifactsTruncated, true);
    assert.equal(h.calls.create.length, 0);
    h.deliver(snapshot());
    assert.equal(h.page.data.artifactsTruncated, false);
  });
}

test('the compiled quote stays behind the profile gate and outside the whole-design batch controls', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  const h = harness('agentdetail', 'js');
  const quote = { quote_id: 'a'.repeat(64), count: 2, unit_stones: 7 };
  await ready(h, snapshot(1, { status: 'retry_waiting', error_code: 'image_confirmation_required',
    artifacts: [], intent: { ...intent({ expected_count: 2 }), image_quote: quote } }));
  const screen = mounted => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: mounted }));
  assert.doesNotMatch(screen(false), /确认费用并绘图|confirmImages/);
  assert.match(screen(true), /最多生成 2 张，最多扣 14 灵石/);
  assert.match(screen(true), /confirmImages/);
  h.page.startRun(run(5));
  h.deliver(wholeDesign());
  assert.match(screen(true), /出图清单/);
  assert.doesNotMatch(screen(true), /确认费用并绘图|confirmImages/);
});

for (const extension of ['ts', 'js']) {
  test(extension + ': a late image confirmation does not replace a newer completed snapshot', async () => {
    const reply = deferred(), quote = { quote_id: 'a'.repeat(64), count: 1, unit_stones: 7 };
    const h = harness('agentdetail', extension, { confirmImages: () => reply.promise });
    await ready(h, snapshot(1, { status: 'retry_waiting', error_code: 'image_confirmation_required',
      artifacts: [], intent: { ...intent(), image_quote: quote } }));
    const confirming = h.page.confirmImages({ currentTarget: { dataset: { quote: quote.quote_id } } });
    await h.page.cancelRun();
    assert.equal(h.calls.cancel.length, 0);
    h.deliver(snapshot(1, { status: 'completed', intent: intent() }));
    reply.resolve({});
    await confirming;
    assert.equal(h.page.data.statusLabel, '已完成');
    assert.equal(h.page.data.imageQuote, null);
    assert.equal(h.page.data.approving, false);
  });
}
for (const ext of ['ts','js']) {
  test(ext+': manual material check is scoped, URL free and does not create a run', async () => {
    const requests = [], gate = deferred();
    const h = harness('agentdetail', ext, {
      checkMaterials: (cid, slots) => { requests.push([cid, plain(slots)]); return gate.promise; },
      getConversation: async () => ({ conversation: { conversation_id: conv }, runs: [{ task_no: run(3), conversation_id: conv }],
        artifacts: [{ task_no: run(3), artifact_id: art(2), title: '卧室', version_no: 2, preview_url:'https://example.invalid/SECRET' }], has_more: false }),
    });
    await ready(h);
    const p = h.page;
    assert.equal(typeof p.openMaterials, 'function', 'checklist must open on the detail itself');
    p.openMaterials(); await p.moreMaterials();
    const event = (id, value) => ({ currentTarget: { dataset: { id } }, detail: { value } });
    const first = p.data.materialSlots[0].id;
    p.materialLabel(event(first, '一楼')); p.materialSelect(event(first, '1'));
    p.addRoomMaterial();
    const second = p.data.materialSlots[1].id;
    p.materialLabel(event(second, '二楼主卧')); p.materialSelect(event(second, String(p.data.materialNames.length-1)));
    assert.doesNotMatch(JSON.stringify([p.data.materialNames,p.data.materialSlots,p._materialSources]), /https:|SECRET/);
    const now = p.checkMaterials(); p.checkMaterials();
    assert.equal(requests.length, 1);
    assert.deepEqual(requests[0], [conv,[{ slot_id:first, type:'floor_plan', attachment_id:att(1) },{slot_id:second, type:'room',artifact_id:art(2)}]]);
    assert.equal(h.calls.create.length,0);
    assert.equal(h.storage.size,2);
    gate.resolve({ complete:false, slots:[{ slot_id:first,status:'ready' },{slot_id:second,status:'unverified'}] });
    await now; assert.match(p.data.materialSummary,/1.*2/);
    p.materialSelect(event(first,'0'));
    assert.equal(p.data.materialSummary,'');
    assert.ok(p.data.materialSlots.every(s=>!s.result));
    p.closeMaterials(); assert.equal(p.data.materialSlots.length,0);
  });
  test(ext+': stale material results on close, navigation and account change are discarded', async () => {
    for (const where of ['close','hide','account']) {
      const gate = deferred(), history = deferred();
      const h = harness('agentdetail', ext, {checkMaterials:()=>gate.promise,getConversation:()=>history.promise});
      await ready(h,snapshot(1,{attachments:[{file_kind:'pdf',attachment_id:att(1),file_name:'平面.pdf'}]}));
      const p = h.page; p.openMaterials(); assert.equal(p.data.materialNames.length,2);
      const slot = p.data.materialSlots[0], ev = value=>({currentTarget:{dataset:{id:slot.id}},detail:{value}});
      p.materialLabel(ev('二层')); p.materialSelect(ev('1'));
      const load = p.moreMaterials(), result = p.checkMaterials();
      if(where==='hide')p.onHide(); else if(where==='close')p.closeMaterials(); else h.storage.set('token','another');
      const n=h.calls.patches.length;
      gate.resolve({complete:true,slots:[{slot_id:slot.id,status:'ready'}]});
      history.resolve({ conversation: { conversation_id:conv }, artifacts:[{artifact_id:art(3),title:'过期'}],runs:[] });
      await Promise.all([load,result]);
      assert.equal(h.calls.patches.length,n);
      assert.equal(h.calls.create.length,0);
    }
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': preview requires an explicit selection, discards stale results and cleans local files', async () => {
    for (const action of ['open', 'hide', 'edit', 'account', 'stale-file', 'error', 'native-hide', 'native-account', 'native-unload']) {
      const gate = deferred(), previews = [], files = [], removed = [], opened = [];
      const h = harness('agentdetail', ext, {
        checkMaterials: async (_, slots) => ({
          complete: true, preview_ticket: 'private-ticket',
          slots: slots.map(row => ({slot_id:row.slot_id, status:'ready'})),
        }),
        previewMaterials: (...args) => { previews.push(plain(args)); return gate.promise; },
      });
      await ready(h);
      const p = h.page;
      h.wx.env = {USER_DATA_PATH:'/app'};
      const local = new Map();
      h.wx.getFileSystemManager = () => ({
        mkdir(o) { o.success(); },
        stat(o) { o.success({stats:{isFile:()=>true,size:local.get(o.path).byteLength}}); },
        readFile(o) { o.success({data:local.get(o.filePath).slice(0,o.length)}); },
        writeFile(options) {
          local.set(options.filePath, options.data);
          files.push(options.filePath);
          if (action === 'stale-file') p.closeMaterials();
          options.success();
        },
        unlink({filePath,success,fail}) {
          if(!local.delete(filePath))return fail({errMsg:'unlink:fail no such file or directory'});
          removed.push(filePath);success();
        },
      });
      h.wx.openDocument = options => {
        assert.equal(options.showMenu, false);
        assert.equal(options.fileType, 'pdf');
        opened.push(options.filePath);
        if(action === 'native-hide')p.onHide();
        if(action === 'native-account')h.storage.set('token','new-account');
        if(action === 'native-unload')p.onUnload();
        if (action === 'error') options.fail({}); else options.success();
      };
      p.openMaterials();
      const slot = p.data.materialSlots[0], ev = value => ({currentTarget:{dataset:{id:slot.id}}, detail:{value}});
      p.materialLabel(ev('一层平面')); p.materialSelect(ev('1'));
      await p.checkMaterials();
      assert.equal(previews.length, 0);
      assert.equal(p.data.materialCanPreview, true);
      assert.doesNotMatch(JSON.stringify(h.calls.patches), /private-ticket/);
      if (action === 'edit') {
        p.materialSelect(ev('2'));
        await p.previewMaterials();
        assert.equal(previews.length, 0);
        assert.equal(p.data.materialCanPreview, false);
        continue;
      }
      const pending = p.previewMaterials(); p.previewMaterials();
      assert.deepEqual(previews, [[conv, [{slot_id:slot.id,type:'floor_plan',attachment_id:att(1)}], ['一层平面'], 'private-ticket', {}]]);
      if (action === 'hide') p.onHide();
      if (action === 'account') h.storage.set('token', 'changed');
      gate.resolve(Uint8Array.from(Buffer.from('%PDF-1.4')).buffer);
      await pending;
      if (action === 'open' || action === 'native-hide') {
        assert.equal(local.size,1,'native success is not close');
        if(action === 'open')p.closeMaterials();
        else p.onShow();
      }
      await tick();
      assert.deepEqual(removed, files);
      assert.equal(files.length, ['hide','account'].includes(action) ? 0 : 1);
      assert.equal(opened.length, ['open','error','native-hide','native-account','native-unload'].includes(action) ? 1 : 0);
      assert.equal(h.calls.create.length + h.calls.downloads.length, 0);
      assert.equal(h.storage.size, 2);
    }
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': only a checked original user input is forwarded, never hidden artifact instructions', async () => {
    const previews = [];
    const h = harness('agentdetail', ext, {
      checkMaterials: async (_, slots) => ({
        complete: true, preview_ticket: 'ticket',
        slots: slots.map(row => ({slot_id: row.slot_id, status: 'ready'})),
      }),
      previewMaterials: async (...args) => { previews.push(plain(args)); throw new Error('network unavailable'); },
    });
    const snap = snapshot();
    snap.artifacts[0].description = 'INTERNAL_TOOL_PROMPT';
    await ready(h, snap);
    const p = h.page;
    p.openMaterials();
    const slot = p.data.materialSlots[0], ev = value => ({currentTarget:{dataset:{id:slot.id}}, detail:{value}});
    p.materialSelect(ev('3'));
    await p.checkMaterials();
    assert.equal(p.data.materialSlots[0].note, snap.user_message.content_text);
    await p.previewMaterials();
    assert.deepEqual(previews[0][4], {});
    p.changeMaterialNotes(ev(true));
    await p.previewMaterials();
    assert.deepEqual(previews[1][4], {[slot.id]: snap.user_message.content_text});
    assert.doesNotMatch(JSON.stringify(previews), /INTERNAL_TOOL_PROMPT/);
    p.materialSelect(ev('1'));
    assert.equal(p.data.materialSlots[0].includeNote, false);
    assert.equal(p.data.materialSlots[0].note, '');
  });
}


for (const ext of ['ts', 'js']) {
  test(ext + ': material picker distinguishes same-title tasks and reports the nine-image window independently of task pagination', async () => {
    const picture = (task, i) => ({ ...snapshot(task).artifacts[0], artifact_id: art(task * 100 + i), title: '客厅效果图', image_index: i, version_no: 1 });
    const runRow = (n, cut) => ({ task_no:run(n), conversation_id:conv, created_at:'2026-11-26T10:00:00Z', artifacts_truncated:cut });
    const h = harness('agentdetail', ext, { getConversation: async () => ({
      conversation:{conversation_id:conv}, runs:[runRow(2,true),runRow(3,false)], has_more:false, next_cursor:'',
      artifacts:[...Array.from({length:9},(_,i)=>picture(2,i)),picture(3,0)], messages:[],
    }) });
    await ready(h, snapshot(1, { attachments:[], artifacts:[] }));
    const p = h.page;
    p.openMaterials(); await p.moreMaterials();
    assert.equal(p.data.materialWindowed, true);
    assert.equal(p.data.materialHasMore, false);
    const choices = p.data.materialNames.slice(1).map(label => label.replace(/^\d+\.\s*/, ''));
    assert.equal(new Set(choices).size, 10);
    assert.ok(choices.every(label=>label.includes('客厅效果图') && label.includes('V1')));
    assert.match(choices[0], /任务\d+.*图1/);
    assert.doesNotMatch(JSON.stringify(choices), /art_|run_|https:/);
    p.closeMaterials();
    assert.equal(p.data.materialWindowed, false);
    h.deliver(snapshot(1, { attachments:[], artifacts:Array.from({length:9},(_,i)=>picture(1,i)), artifacts_truncated:true }));
    p.openMaterials();
    assert.equal(p.data.materialWindowed, true);
    assert.equal(p.data.materialNames.length, 10);
    const template = fs.readFileSync(path.join(root,'pages/agentdetail/agentdetail.wxml'), 'utf8');
    assert.match(template, /materialWindowed[^>]*>[^<]*9 张[^<]*任务/);
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': material notes never expose or forward whole-design batch authorization', async () => {
    const token = 'c'.repeat(32);
    const prompt = '整套出图 ' + token + ' 22 176';
    const h = harness('agentdetail', ext, {
      getConversation: async () => ({
        conversation: { conversation_id: conv }, runs: [snapshot(2)],
        messages: [{ task_no: run(2), role: 'user', content_text: '按计划出图 ' + token + ' D1P1' }],
        artifacts: snapshot(2).artifacts, has_more: false,
      }),
      checkMaterials: async (_, slots) => ({ complete: true, preview_ticket: 'test-ticket',
        slots: slots.map(row => ({ slot_id: row.slot_id, status: 'ready' })) }),
    });
    await ready(h, snapshot(1, { attachments: [], user_message: { role: 'user', content_text: prompt } }));
    const p = h.page;
    p.openMaterials();
    await p.moreMaterials();
    assert.equal(p.data.materialNames.length, 3);
    for (const value of ['1', '2']) {
      const slot = p.data.materialSlots[0];
      p.materialSelect({ currentTarget: { dataset: { id: slot.id } }, detail: { value } });
      await p.checkMaterials();
      assert.equal(p.data.materialSlots[0].note, '');
    }
    assert.equal(JSON.stringify([p._materialSources, h.calls.patches]).includes(token), false);
  });
}

test('compiled material review preserves the profile gate, chat composer and existing design sheet', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml';
  const context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file);
  const h = harness('agentdetail', 'js', { checkMaterials: async (_, slots) => ({ complete: true, preview_ticket: 'private-ticket',
    slots: slots.map(row => ({ slot_id: row.slot_id, status: 'ready' })) }) });
  const screen = mounted => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: mounted }));
  await ready(h, wholeDesign());
  h.page.toggleMore();
  assert.doesNotMatch(screen(true), /openMaterials/);
  h.page.closeMore();
  h.deliver({ ...wholeDesign(), status: 'completed' });
  h.page.toggleMore();
  assert.match(screen(true), /openMaterials/);
  h.page.openMaterials();
  assert.doesNotMatch(screen(false), /核对已选成果|materialSelect|previewMaterials/);
  assert.match(screen(true), /materialSelect/);
  assert.doesNotMatch(screen(true), /previewMaterials/);
  const slot = h.page.data.materialSlots[0];
  h.page.materialSelect({ currentTarget: { dataset: { id: slot.id } }, detail: { value: '1' } });
  await h.page.checkMaterials();
  assert.match(screen(true), /previewMaterials/);
  assert.doesNotMatch(screen(true), /private-ticket/);
  assert.doesNotMatch(screen(true), /openMaterialVersions|saveReviewedMaterialVersion/);
  const staged = harness('agentdetail', 'js', {
    stageVersions: true,
    listMaterialVersions: async () => ({ can_save: true, versions: [] }),
    checkMaterials: h.overrides.checkMaterials,
  });
  await ready(staged);
  const panel = mounted => JSON.stringify(render({ ...staged.page.data, __profileAccessMounted: mounted }));
  assert.match(panel(true), /openMaterialVersions/);
  staged.page.openMaterials();
  const stagedSlot = staged.page.data.materialSlots[0];
  staged.page.materialSelect({ currentTarget: { dataset: { id: stagedSlot.id } }, detail: { value: '1' } });
  await staged.page.checkMaterials();
  assert.match(panel(true), /saveReviewedMaterialVersion/);
  assert.doesNotMatch(panel(false), /openMaterialVersions|saveReviewedMaterialVersion/);
  staged.page.closeMaterials();
  staged.page.openMaterialVersions();
  assert.match(panel(true), /个人方案版本.*仅本人可见/);
  assert.doesNotMatch(panel(false), /个人方案版本|仅本人可见/);
  h.page.closeMaterials();
  h.page.openDesignList();
  assert.match(screen(true), /出图清单/);
  assert.match(screen(true), /继续提问/);
  assert.doesNotMatch(screen(true), /materialSelect|previewMaterials/);
});

for (const ext of ['ts','js']) {
  test(ext+': staged version pending survives only same-page background; a committed prior request is not duplicated', async () => {
    const seen = [], committed = new Map(), first = deferred();
    const stamp='2026-12-17T17:00:00Z';
    const h=harness('agentdetail',ext,{
      stageVersions:true,
      listMaterialVersions: async cid=>{
        assert.equal(cid,conv);
        return {can_save:true,versions:[...committed.values()].map(v=>({version:v.version,created_at:stamp}))};
      },
      saveMaterialVersion: async (cid,cmd)=>{
        assert.equal(cid,conv);seen.push(plain(cmd));
        if (committed.has(cmd.request_id)) return committed.get(cmd.request_id);
        committed.set(cmd.request_id,{version:1,created_at:stamp,slots:cmd.slots});
        return first.promise;
      },
    });
    await ready(h);
    const p=h.page;
    p.openMaterials();
    p._materialReview={slots:[{slot_id:'f1',type:'floor_plan',attachment_id:att(1)}],names:['一层']};
    const saving=p.saveReviewedMaterialVersion();await tick();
    assert.equal(seen.length,1);assert.equal(committed.size,1);
    p.onHide();
    first.reject(Error('response interrupted'));
    await saving;
    p.onShow();h.deliver(snapshot());await tick();
    assert.equal(seen.length,1);assert.equal(p.data.versionRows[0].version,1);
    p.openMaterialVersions();
    assert.equal(p.data.versionPending,true);assert.match(p.data.versionNotice,/手动确认/);
    await p.retryMaterialVersionSave();
    assert.equal(committed.size,1);assert.deepEqual(seen[0],seen[1]);assert.equal(p.data.versionPending,false);
    assert.equal([...h.storage.keys()].some(k=>/archive|material.version/i.test(k)),false);
  });
  test(ext+': staged version never reuses the pending request after changing accounts or leaving the page', async () => {
    let sent=0;
    const h=harness('agentdetail',ext,{
      stageVersions:true,listMaterialVersions:async()=>({can_save:true,versions:[]}),
      saveMaterialVersion:async()=>{sent++;throw Error('unknown');},
    });
    await ready(h);const p=h.page;
    const prepare=()=>{p.openMaterials();p._materialReview={slots:[{slot_id:'f1',type:'floor_plan',attachment_id:att(1)}],names:['一层']};};
    prepare();await p.saveReviewedMaterialVersion();assert.equal(sent,1);
    p.onHide();h.storage.set('token','token-other');h.storage.set('userInfo',{id:9,token:'token-other'});
    p.onShow();h.deliver(snapshot());await tick();p.openMaterialVersions();
    assert.equal(p.data.versionPending,false);await p.retryMaterialVersionSave();assert.equal(sent,1);
    p.closeMaterialVersions();prepare();await p.saveReviewedMaterialVersion();assert.equal(sent,2);
    p.onUnload();assert.equal(p._versionPending,null);
    await p.retryMaterialVersionSave();assert.equal(sent,2);
  });
}

for (const ext of ['ts','js']) {
  test(ext+': glyph feedback allows an explicit correction without changing checked images or auto previewing', async () => {
    const previews=[];
    let checks=0;
    const h=harness('agentdetail',ext,{
      checkMaterials: async (_,slots)=> {checks++;return {complete:true,preview_ticket:'proof-ticket',slots:slots.map(row=>({slot_id:row.slot_id,status:'ready'}))};},
      previewMaterials: async (...args)=>{
        previews.push(plain(args));
        const field=previews.length===1?'title':previews.length===2?'note':'';
        throw field ? Object.assign(new Error(),{statusCode:422,previewText:{field,slot:2}}) : new Error();
      },
    });
    await ready(h,snapshot(1,{user_message:{role:'user',content_text:'原任务尺寸16㎡，注意📐'}}));
    const p=h.page;
    p.openMaterials();p.addRoomMaterial();
    const [a,b]=p.data.materialSlots, ev=(id,value)=>({currentTarget:{dataset:{id}},detail:{value}});
    p.materialSelect(ev(a.id,'1'));p.materialSelect(ev(b.id,'3'));p.materialLabel(ev(b.id,'主卧📐'));
    await p.checkMaterials();p.changeMaterialNotes(ev(b.id,true));
    await p.previewMaterials();
    assert.match(p.data.materialNotice,/第 2 项名称.*修改名称/);
    p.materialLabel(ev(b.id,'主卧① 16㎡'));
    assert.equal(p.data.materialCanPreview,true);
    assert.equal(previews.length,1,'editing must never render');
    await p.previewMaterials();
    assert.match(p.data.materialNotice,/第 2 项原文.*取消/);
    assert.deepEqual(previews[0][1],previews[1][1]);
    assert.equal(previews[0][3],previews[1][3]);
    assert.equal(previews[1][2][1],'主卧① 16㎡');
    assert.deepEqual(previews[0][4],previews[1][4]);
    p.changeMaterialNotes(ev(b.id,false));
    assert.equal(previews.length,2,'omitting words must never render');
    await p.previewMaterials();
    assert.deepEqual(previews[2][4],{});
    assert.deepEqual(previews[0][1],previews[2][1]);
    assert.equal(checks,1);
    assert.equal(h.calls.create.length,0);
  });
}

function reviewedBook(patch = {}) {
  const q = wholeDesign();
  q.status = 'completed';
  q.documents = [{ document_no: id('doc', 1), version_no: 1, title: '住宅方案', current_run: true }];
  const p = q.design_progress;
  p.items = p.items.slice(0, 6);
  p.items[5] = { ...p.items[5], status: 'completed', artifact: snapshot(6).artifacts[0] };
  p.completed = p.total = 6;
  p.pdf_state = 'generated';
  p.spatial_review = { status: 'ready', total: 2, checked: 0, attempts: 0, repaired: 0, issues: [],
    review_token: 'e'.repeat(32), repair_count: 2, unit_stones: 20, max_stones: 40, ...patch };
  return q;
}
const chooseLimit = (page, count) => page.selectRepairLimit({ currentTarget: { dataset: { count } } });

const spaceResult = (status, patch = {}) => ({ status, required: 4, covered: 4, views: 1, verified: 1, ...patch });
for (const ext of ['js', 'ts']) {
  test(ext + ': a two-view room counts as two images in the spatial review', async () => {
    const h = harness('agentdetail', ext), q = reviewedBook({ status: 'needs_review', checked: 2 });
    for (const n of [1, 2]) Object.assign(q.design_progress.items[3+n], {
      id: 'D1P1R1V' + n, view_index: n, view_count: 2, room: '书房', label: '一层·书房',
    });
    await ready(h, q);
    assert.match(h.page.data.designIntro, /已核对 2 \/ 2 张效果图/);
    q.design_progress.spatial_review.checked = 0;
    h.deliver(q);
    assert.match(h.page.data.designIntro, /当前版本需要重新核对/);
    assert.equal(h.calls.create.length, 0);
  });

  test(ext + ': automatic room acceptance stays separate from image delivery and legacy visual ratings', async () => {
    const h = harness('agentdetail', ext), q = reviewedBook(), progress = q.design_progress;
    const [floor, , , , first, second] = progress.items;
    progress.room_workflow = 'controlled';
    floor.room_acceptance = spaceResult('pass', { notes: ['PRIVATE_MARK'] });
    first.room_check = 'pass';
    first.room_acceptance = spaceResult('review', { covered: 3, notes: ['入口被遮挡', '入口被遮挡', 9, 'x'.repeat(300)] });
    second.room_acceptance = spaceResult('conflict', { notes: ['门洞位置冲突'] });
    await ready(h, q);
    const data = h.page.data;
    assert.equal(data.designRows[4].state, '已出图');
    assert.equal(data.designRows[4].roomCheckText, '证据不足，需补充');
    assert.equal(data.designRows[4].roomNotesText, '入口被遮挡');
    assert.equal(data.designRows[4].roomEvidence, '构件覆盖 3/4 · 镜头通过 1/1');
    assert.equal(data.designRows[5].roomCheckText, '空间冲突');
    assert.equal(data.designRows[0].roomCheckText, '');
    assert.ok(!JSON.stringify(data).includes('PRIVATE_MARK'));
    assert.equal(data.designView.referenceOnly, true);
    h.page.openDesignList();
    assert.equal(data.galleryRows[5].roomCheckText, '空间冲突');
    h.page.chooseDesignItem(refEvent('id', second.id));
    assert.equal(data.designView.feature.roomCheckText, '空间冲突');
    assert.equal(data.designView.feature.roomEvidence, '构件覆盖 4/4 · 镜头通过 1/1');
    first.room_acceptance = second.room_acceptance = spaceResult('pass');
    h.deliver(q);
    assert.equal(data.designView.referenceOnly, false);
    assert.equal(data.designRows[4].roomCheckText, '空间验收通过');
    assert.equal(h.calls.create.length, 0);
  });

  test(ext + ': automatic room acceptance cannot be inferred from incomplete, stale or malformed data', async () => {
    const h = harness('agentdetail', ext), q = reviewedBook(), progress = q.design_progress;
    progress.room_workflow = 'controlled';
    const first = progress.items[4], second = progress.items[5];
    first.room_check = 'pass';
    second.room_acceptance = spaceResult('pass');
    await ready(h, q);
    for (const patch of [null, { status: 'constructor' }, { covered: 3 }, { covered: 5 }, { views: 2 }, { verified: -1 }, { required: 0, covered: 0 },
      { views: 0, verified: 0 }, { required: 4.1 }, { required: '4' }]) {
      first.room_acceptance = patch && spaceResult('pass', { notes: ['PRIVATE_MARK'], ...patch });
      h.deliver(q);
      assert.equal(h.page.data.designView.referenceOnly, true);
      assert.notEqual(h.page.data.designRows[4].roomCheck, 'pass');
      assert.ok(!JSON.stringify(h.page.data.designRows).includes('PRIVATE_MARK'));
    }
    first.room_acceptance = spaceResult('pass');
    first.room_visual = visualCheck();
    h.deliver(q);
    assert.equal(h.page.data.designView.referenceOnly, true);
    first.room_visual = { ...visualCheck(), joint: 'conflict' };
    h.deliver(q);
    assert.equal(h.page.data.designView.referenceOnly, true);
    const pending = wholeDesign();
    pending.design_progress.items[5].room_acceptance = spaceResult('pass', { notes: ['PRIVATE_MARK'] });
    h.deliver(pending);
    assert.equal(h.page.data.designRows[5].roomCheck, '');
    assert.ok(!JSON.stringify(h.page.data.designRows).includes('PRIVATE_MARK'));
    assert.equal(h.calls.create.length, 0);
  });

  test(ext + ': automatic room acceptance groups camera evidence without changing an authorized partial quote', async () => {
    const h = harness('agentdetail', ext), q = quotedDesign(), p = q.design_progress;
    p.room_workflow = 'awaiting_evidence';
    p.room_workflow_note = '请补充阳台栏板结构。';
    const [first, next, held] = p.items.slice(4, 7);
    Object.assign(first, { id: 'D1P1R1V1', view_index: 1, view_count: 2, room_acceptance: spaceResult('review', { views: 2 }) });
    Object.assign(next, { id: 'D1P1R1V2', view_index: 2, view_count: 2, requires_structure_review: true });
    Object.assign(held, { status: 'unavailable', question: p.room_workflow_note });
    await ready(h, q);
    const page = h.page;
    page.openDesignList();
    assert.equal(page.data.designRows[4].roomEvidence, '构件覆盖 4/4 · 镜头通过 1/2');
    assert.equal(page.data.designRows[6].selectable, false);
    page.chooseDesignItem(tapRow(held.id));
    page.chooseDesignItem(tapRow(next.id));
    assert.deepEqual(plain(page.data.designBatch.picks.map(item => item.id)), [next.id]);
    assert.equal(page.data.designBatch.cost, 8);
    assert.equal(page.data.designBatch.full, null);
    delete p.batch_token;
    h.deliver(q);
    assert.equal(page.data.designBatch, null);
    assert.ok(!page.data.designRows[5].selectable);
    assert.equal(h.calls.create.length, 0);
  });
}

test('compiled automatic room acceptance shows missing evidence, checks, and conflicts even on a complete reference book', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml', context = vm.createContext({ window: {}, console });
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], { cwd: root, encoding: 'utf8', timeout: 10000 }), context);
  const render = context.$gwx(file), h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({ ...h.page.data, __profileAccessMounted: true }));
  const q = wholeDesign();
  Object.assign(q.design_progress, { room_workflow: 'awaiting_evidence', room_workflow_note: '请补充有门窗标注的原始平面图。' });
  await ready(h, q);
  assert.match(screen(), /待补资料/);
  assert.match(screen(), /请补充有门窗标注的原始平面图/);
  Object.assign(q.design_progress, { room_workflow: 'controlled', room_workflow_note: '已完成客厅的机位预检。' });
  h.deliver(q);
  assert.match(screen(), /已完成客厅的机位预检/);
  assert.doesNotMatch(screen(), /请补充有门窗标注的原始平面图/);
  const quote = quotedDesign();
  quote.design_progress.room_workflow = 'controlled';
  quote.design_progress.items[5].requires_structure_review = true;
  h.deliver(quote);
  h.page.openDesignList();
  chooseFull(h.page);
  assert.match(screen(), /按镜头自动复核结构/);
  assert.doesNotMatch(screen(), /如需逐间识图/);
  h.page.closeDesignList();
  const book = reviewedBook(), p = book.design_progress;
  p.room_workflow = 'controlled';
  p.items[4].room_acceptance = spaceResult('conflict', { notes: ['门窗错位'] });
  p.items[5].room_acceptance = spaceResult('review', { covered: 2 });
  h.deliver(book);
  assert.match(screen(), /参考册/);
  assert.match(screen(), /空间冲突/);
  assert.doesNotMatch(screen(), /已签收|空间验收通过/);
  h.page.openDesignList();
  assert.match(screen(), /证据不足，需补充/);
  h.page.chooseDesignItem(refEvent('id', p.items[4].id));
  assert.match(screen(), /门窗错位/);
  assert.match(screen(), /构件覆盖 4\/4/);
  p.items[4].room_acceptance = p.items[5].room_acceptance = spaceResult('pass');
  h.deliver(book);
  assert.match(screen(), /空间验收通过/);
  assert.doesNotMatch(screen(), /已签收|空间冲突|证据不足，需补充/);
});

for (const extension of ['ts', 'js']) {
  test(extension + ': space review bounds automatic redraw, reconfirms the live offer and never displays its token', async () => {
    const h = harness('agentdetail', extension), modals = [], p = h.page;
    h.wx.showModal = modal => modals.push(modal);
    await ready(h, reviewedBook());
    assert.equal(p.data.spatialReview.canStart, true);
    assert.equal(p.data.repairLimit, 0);
    assert.ok(!JSON.stringify(p.data).includes('e'.repeat(32)));
    p.openSpatialReview();
    chooseLimit(p, 3); assert.equal(p.data.repairLimit, 0);
    chooseLimit(p, 1); p.confirmSpatialReview(); p.confirmSpatialReview();
    assert.equal(modals.length, 1);
    assert.match(modals[0].content, /1 张.*20 灵石/);
    assert.match(modals[0].content, /模型用量另计/);
    assert.equal(h.calls.create.length, 0);
    h.deliver(reviewedBook({ review_token: 'c'.repeat(32) }));
    modals[0].success({ confirm: true });
    assert.equal(h.calls.create.length, 0);
    assert.equal(p.data.repairLimit, 0);
    p.openSpatialReview(); chooseLimit(p, 2); p.confirmSpatialReview();
    modals[1].success({ confirm: true }); modals[1].success({ confirm: true }); await tick();
    assert.equal(h.calls.create.length, 1);
    assert.equal(h.calls.create[0].prompt, '空间核验 ' + 'c'.repeat(32) + ' 2 40');
    assert.deepEqual(h.calls.create[0].attachment_ids, []);
    const cmd = h.calls.create[0].prompt;
    h.deliver({ ...reviewedBook({ status: 'checking', checked: 1 }), task_no: run(9), status: 'executing_tool',
      title: cmd.slice(0, 21), user_message: { content_text: cmd } });
    assert.doesNotMatch(p.data.title + p.data.userPrompt, /ccccccc/);
    const summary = require(path.join(root, 'utils/agent-task-state.js')).taskSummary({ ...row(3), title: cmd.slice(0, 20) });
    assert.doesNotMatch(summary.title, /ccccccc/);
  });

  test(extension + ': resuming spatial checks can publish existing revisions without authorizing another drawing', async () => {
    const h = harness('agentdetail', extension), p = h.page, modals = [];
    h.wx.showModal = modal => modals.push(modal);
    await ready(h, reviewedBook());
    for (const status of ['ready', 'needs_review']) {
      h.deliver(reviewedBook({ status }));
      p.openSpatialReview(); p.confirmSpatialReview();
      const check = modals.pop();
      assert.equal(check.confirmText, '仅检查');
      assert.match(check.content, /不重绘，不更改现有方案册/);
      check.success({ confirm: false });
    }
    const stopped = reviewedBook({ status: 'stopped', checked: 2, repaired: 1, repair_count: 0, unit_stones: 0, max_stones: 0 });
    stopped.status = 'failed';
    h.deliver(reviewedBook({ repair_count: 0, unit_stones: 0, max_stones: 0 }));
    p.openSpatialReview(); p.confirmSpatialReview();
    const stale = modals.pop();
    h.deliver(stopped);
    stale.success({ confirm: true }); await tick();
    assert.equal(h.calls.create.length, 0, 'a check-only confirmation cannot be reused to resume publication');
    p.openSpatialReview(); p.confirmSpatialReview();
    const resume = modals.pop();
    assert.match(resume.title, /恢复复核/);
    assert.equal(resume.confirmText, '恢复复核');
    assert.match(resume.content, /不重绘.*可能.*通过.*修订.*新版.*旧版.*模型用量另计/);
    assert.doesNotMatch(resume.content, /仅检查|不更改现有方案册/);
    assert.equal(h.calls.create.length, 0);
    resume.success({ confirm: true }); await tick();
    assert.equal(h.calls.create[0].prompt, '空间核验 ' + 'e'.repeat(32) + ' 0 0');
  });

  test(extension + ': check only never grants drawing, preserves the original request when the receipt is lost', async () => {
    const h = harness('agentdetail', extension, { createRun: () => Promise.reject({ outcome: 'unknown' }) }), p = h.page;
    h.wx.showModal = modal => { assert.match(modal.content, /不重绘/); modal.success({ confirm: true }); };
    await ready(h, reviewedBook());
    p.openSpatialReview(); p.confirmSpatialReview(); await tick();
    assert.equal(h.calls.create[0].prompt, '空间核验 ' + 'e'.repeat(32) + ' 0 0');
    const next = harness('agentdetail', extension, {}, h.storage);
    await ready(next, reviewedBook());
    assert.equal(next.page.data.pendingSubmission, true);
    assert.doesNotMatch(next.page.data.draft, /eeeeee/);
    await next.page.submit();
    assert.deepEqual(next.calls.create[0], h.calls.create[0]);
  });

  test(extension + ': malformed or stale review offers, unknown charges and typed authorization never start repairs', async () => {
    const h = harness('agentdetail', extension), p = h.page;
    h.wx.showModal = () => assert.fail('ineligible review must not ask for approval');
    await ready(h, reviewedBook());
    for (const item of [reviewedBook({ max_stones: 39 }), reviewedBook({ review_token: 'bad' }),
      reviewedBook({ repair_count: 4, max_stones: 80 }), reviewedBook({ unit_stones: -1, max_stones: -2 }),
      { ...reviewedBook(), documents: [] }, { ...reviewedBook(), usage: { unknown: true } }, wholeDesign(), snapshot()]) {
      h.deliver(item);
      assert.ok(!p.data.spatialReview?.canStart);
      p.openSpatialReview(); p.confirmSpatialReview();
    }
    p.onDraftInput({ detail: { value: '空间核验 ' + 'e'.repeat(32) + ' 2 40' } }); await p.submit();
    assert.equal(h.calls.create.length, 0);
  });

  test(extension + ': issue review uses the matching drawing, preserves history and avoids PDF prompts during checks', async () => {
    const h = harness('agentdetail', extension), q = reviewedBook({ status: 'needs_review', checked: 2,
      issues: [{ target_id: 'D1P1R1', reason: '全层俯视，缺少房间视角', label: '内部标签', status: 'repair' },
        { target_id: 'D1P99R3', reason: '其他项目', status: 'uncertain' }] });
    q.documents[0].current_run = false;
    await ready(h, q);
    const p = h.page;
    assert.equal(p.data.pdfNeedsCheck, false);
    assert.equal(p.data.documents[0].featured, false);
    assert.equal(p.data.spatialReview.issues.length, 1);
    assert.equal(p.data.spatialReview.issues[0].label, '1层 · 接待区');
    assert.equal(p.data.spatialReview.issues[0].imageIndex,0);
    p.openSpatialReview(); p.chooseDesignItem({ currentTarget: { dataset: { id: 'D1P1R1' } } });
    assert.equal(p.data.spatialOpen, false);
    assert.equal(p.data.designView.feature.artifact.artifact_id, art(5));
    h.deliver({ ...q, status: 'executing_tool', design_progress: { ...q.design_progress,
      spatial_review: { ...q.design_progress.spatial_review, status: 'rechecking' } } });
    assert.equal(p.data.spatialReview.canStart, false);
    assert.equal(p.applyEvent({event: 'step.updated', data: { step: 'review_space_2', status: 'running' }}), 'snapshot');
    h.deliver(snapshot(5, {intent:intent({domain:'general', workflow:'general', expected_output:'text'}, 'answer')}));
    assert.equal(p.data.spatialReview, null);
  });
}

test('native space review has distinct limits, checks, historical and republished files', { skip: !fs.existsSync(wcc) }, async () => {
  const file = './pages/agentdetail/agentdetail.wxml', context = vm.createContext({window:{}, console});
  vm.runInContext(require('node:child_process').execFileSync(wcc,[file],{cwd:root, encoding:'utf8', timeout:10000}), context);
  const render=context.$gwx(file), h=harness('agentdetail','js');
  const screen=()=>JSON.stringify(render({...h.page.data,__profileAccessMounted:true}));
  await ready(h, reviewedBook());
  h.page.toggleMore();
  assert.match(screen(), /空间一致性/);
  h.page.openSpatialReview(); assert.match(screen(),/仅检查/);
  chooseLimit(h.page,2); assert.match(screen(),/40 灵石/);
  const stopped = reviewedBook({status:'stopped',checked:2,repair_count:0,unit_stones:0,max_stones:0});
  stopped.status = 'failed';
  h.deliver(stopped); h.page.openSpatialReview();
  assert.match(screen(),/恢复复核/);
  assert.match(screen(),/不重绘.*可能.*通过.*修订.*新版.*旧版/);
  assert.doesNotMatch(screen(),/仅检查|不更改现有方案册/);
  const q=reviewedBook({status:'rechecking',repaired:1,attempts:1,checked:2});
  q.status='executing_tool';q.documents[0].current_run=false;h.deliver(q);
  assert.match(screen(),/复核/);assert.doesNotMatch(screen(),/编排 PDF/);
  q.status='completed';q.design_progress.spatial_review.status='completed';
  q.documents.unshift({document_no:id('doc',2),version_no:2,current_run:true,title:'新版住宅方案'});
  h.deliver(q);
  assert.match(screen(),/新版住宅方案/);assert.match(screen(),/历史版本/);
});

const refEvent = (key, value) => ({currentTarget:{dataset:{[key]:value}}});
const refInput = value => ({detail:{value}});
for (const ext of ['ts','js']) {
  test(ext + ': selected notes and templates cap at eight, web query is separate, pending replay retains exact body and one-shot selections expire', async () => {
    const options = {
      getProjectContext:async()=>({project_id:'project_42',project:{name:'北苑'}, notes:[{note_id:'note_1234',title:'材料标准'},{note_id:'../x',title:'脏数据'}]}),
      searchTemplates:async keyword=>{assert.equal(keyword,'新中式');return {list:Array.from({length:8},(_,i)=>({id:i+1,name:'模板'+i}))};},
      createRun:async()=>{throw {outcome:'unknown'};},
    };
    const h = harness('agentdetail',ext,options), p = h.page;
    await ready(h, reviewedBook());
    p.openReferences();
    assert.equal(p.data.projectNotes.length,1);
    p.toggleReference(refEvent('key','project_note:note_1234'));
    p.onTemplateInput(refInput('新中式')); await p.searchTemplates();
    for (let i=1;i<=8;i++) p.toggleReference(refEvent('key','template:'+i));
    assert.equal(p.data.referenceItems.length,8);assert.match(p.data.referenceHint,/8/);
    h.wx.showModal = params=>{assert.doesNotMatch(JSON.stringify(params), /北苑|材料标准|私宅|pdf/i);params.success({confirm:true,content:'  施工工艺  '});};
    p.editWebQuery(); p.closeReferences();
    p.openSpatialReview();p.confirmSpatialReview();assert.equal(h.calls.create.length,0);
    p.onDraftInput(refInput('给我一份用材建议')); await p.submit();
    const body = h.calls.create[0];
    assert.deepEqual(body.template_ids,[1,2,3,4,5,6,7]);assert.deepEqual(body.project_note_ids,['note_1234']);
    assert.equal(body.web_query,'施工工艺');assert.equal(body.prompt,'给我一份用材建议');
    const next=harness('agentdetail',ext,{},h.storage);await ready(next, reviewedBook());
    assert.equal(next.page.data.pendingSubmission,true);await next.page.submit();
    assert.deepEqual(next.calls.create[0],body);
    assert.equal(next.page.data.referenceItems.length,0);assert.equal(next.page.data.webQuery,'');
  });

  test(ext + ': a source card opens only the bound project, exact public template, current attachment or a copyable web reference', async () => {
    const h=harness('agentdetail',ext,{getProjectContext:async()=>({project_id:'project_42',notes:[{note_id:'note_1234',title:'材料标准'}]})}), p=h.page;
    const notes='/pages/projectnotes/projectnotes?project_id=project_42&note_id=note_1234', template='/pages/templatesquaredetails/templatesquaredetails?id=3';
    const sources=[
      {kind:'project_note',id:'note_1234',title:'材料标准',mini_program_path:notes}, {kind:'template',id:'3',title:'模板',mini_program_path:template},
      {kind:'attachment',id:att(1),title:'我的附件'}, {kind:'web',title:'材料指南',url:'https://www.public.example/doc',checked_at:'2026-12-19T03:04:05Z'},
      {kind:'web',title:'无效',url:'javascript:open()'},{kind:'template',id:'3',title:'意外跳转',mini_program_path:'/pages/index/index'},
      {kind:'project_note',id:'note_1234',title:'越权',mini_program_path:notes.replace('42','43')},
    ];
    await ready(h,snapshot(1,{sources,web_status:'ok'}));
    for(let i=0;i<sources.length;i++) p.openReferenceSource(refEvent('index',i));
    assert.deepEqual(h.calls.navigation.map(v=>v.url),[notes,template]);assert.equal(h.calls.previews.length,1);
    assert.deepEqual(h.calls.clipboard,['https://www.public.example/doc']);
    assert.ok(p.data.referenceSources.some(v=>/2026-12-19/.test(v.detail)));
    h.deliver(snapshot(1,{web_status:'unavailable'}));assert.match(p.data.webNotice,/暂不可用/);
    h.deliver(snapshot(1,{web_status:'empty'}));assert.match(p.data.webNotice,/没有|未找到/);
    h.deliver(snapshot());assert.equal(p.data.referenceSources.length,0);assert.equal(p.data.webNotice,'');
  });

  test(ext + ': private preference is loaded only on demand, can be corrected or removed, and late replies cannot cross session boundaries', async () => {
    let saved='回复简洁', reads=0;
    const h=harness('agentdetail',ext,{
      listPreferences:async()=>{reads++;return{items:[{key:'personal_preference',value:{text:saved}}]};},
      savePersonalPreference:async text=>{saved=text;return{key:'personal_preference',value:{text}};},
      deletePersonalPreference:async()=>{saved='';return{deleted:true};},
    }), p=h.page;
    await ready(h);assert.equal(reads,0);
    await p.openPersonalPreference();assert.equal(p.data.personalDraft,saved);
    p.onPersonalInput(refInput('用中文，先写结论'));await p.savePersonalPreference();
    assert.equal(saved,'用中文，先写结论');assert.equal(h.calls.savePreference.length,0);
    h.wx.showModal = options => options.success({confirm:true});
    await p.deletePersonalPreference();await tick();assert.equal(saved,'');assert.equal(p.data.personalDraft,'');
    const slow=deferred();
    const old=harness('agentdetail',ext,{listPreferences:()=>slow.promise});await ready(old);const reading=old.page.openPersonalPreference();
    old.page.onHide();slow.resolve({items:[{key:'personal_preference',value:{text:'不应残留'}}]});await reading;
    assert.equal(old.page.data.personalDraft,'');assert.equal(old.page.data.personalOpen,false);
  });
}

test('P1 controls are reachable in native markup and isolated from the default daily composer', () => {
  const wxml = fs.readFileSync(path.join(root,'pages/agentdetail/agentdetail.wxml'),'utf8');
  for(const name of ['openReferences','toggleReference','editWebQuery','toggleSources','openReferenceSource',
    'openPersonalPreference','deletePersonalPreference','savePersonalPreference','leaveProject']) assert.ok(wxml.includes('tap="'+name+'"'),name);
  assert.match(wxml,/wx:if="{{referenceSources.length}}"/);
  const home = fs.readFileSync(path.join(root,'pages/index/index.wxml'),'utf8');
  assert.match(home,/wx:if="{{assistantProjectName}}"/);
});

for(const ext of ['ts','js']) {
  test(ext + ': revoked source is explained, leaving a bound project starts a separate conversation only after confirmation', async () => {
    const h=harness('agentdetail',ext,{getProjectContext:async()=>({project_id:'project_42',project:{name:'北苑'}})});
    const q=snapshot(1,{source_unavailable_count:2,web_status:'empty'});
    await ready(h,q);assert.match(h.page.data.webNotice,/2 条资料/);
    h.wx.showModal=o=>o.success({confirm:false});h.page.leaveProject();assert.equal(h.calls.navigation.length,0);
    h.wx.showModal=o=>o.success({confirm:true});h.page.leaveProject();
    assert.equal(h.calls.navigation[0].url,'/pages/index/index');assert.equal(h.calls.create.length,0);
  });
}

for(const ext of ['js','ts']) {
  test(ext + ': renewed repair authorization preserves earlier approvals, never showing an unapproved render as a delivered picture', async () => {
    const q=reviewedBook({status:'rechecking',checked:2,repaired:1,attempts:0,review_token:'',
      issues:[{target_id:'D1P1R1',status:'repaired',reason:'已复核'},{target_id:'D1P1R2',status:'repairing',reason:'复核中'}]});
    q.status='executing_tool';q.documents[0].current_run=false;
    const candidate=snapshot(87).artifacts[0];q.artifacts=[candidate];
    const h=harness('agentdetail',ext);await ready(h,q);
    assert.equal(h.page.data.spatialReview?.repaired,1);
    assert.equal(h.page.data.spatialReview.canStart,false);
    assert.deepEqual(plain(h.page.data.extraArtifacts),[]);
    assert.equal(h.page.findArtifact(candidate.artifact_id),undefined);
    h.page.archiveTurn();assert.equal(h.page.data.turns[0].artifacts.length,0);
  });
  test(ext + ': retry of a failed sourced task restores a draft for reselecting references instead of submitting with missing evidence', async () => {
    const h=harness('agentdetail',ext);
    await ready(h,snapshot(1,{status:'failed',retryable:true,web_status:'unavailable',user_message:{content_text:'查证后整理建议'}}));
    assert.equal(h.page.data.canRetry,true);
    h.page.retryRun();await tick();
    assert.equal(h.calls.create.length,0);assert.equal(h.page.data.draft,'查证后整理建议');
    assert.match(h.page.data.submitError,/重新选择/);
  });
}

for (const ext of ['ts', 'js']) {
  test(ext + ': published drawings are browsable by floor, selecting a room uses its exact plan and preserves the draft on return', async () => {
    const h = harness('agentdetail', ext), p = h.page, q = reviewedBook();
    await ready(h, q);
    p.onDraftInput(refInput('保留这行修改要求'));
    p.openDesignList();
    assert.equal(p.data.galleryRows.length, 6);
    p.chooseFloor(refEvent('floor', '1层'));
    assert.deepEqual(plain(p.data.galleryRows.map(row => row.id)), ['D1P1','D1P1R1','D1P1R2']);
    p.chooseFloor(refEvent('floor', '不存在'));
    assert.equal(p.data.designFloor, '1层');
    p.chooseDesignItem(refEvent('id', 'D1P1R2'));
    assert.equal(p.data.designView.feature.planID, art(1));
    assert.equal(p.data.designListOpen, false);
    assert.equal(p.data.galleryRows.length, 0);
    p.onHide(); p.onShow();
    assert.equal(h.calls.watchers.length, 2);
    h.deliver(q);
    assert.equal(p.data.draft, '保留这行修改要求');
    assert.equal(h.calls.create.length, 0);
  });

  test(ext + ': revision comparison requires an actual parent, selection is explicit and stale pairs cannot be used', async () => {
    const h = harness('agentdetail', ext), p = h.page;
    const source = snapshot(1).artifacts[0];
    const next = { ...snapshot(2).artifacts[0], parent_artifact_id: source.artifact_id, version_no: 2 };
    const q = snapshot(2, { intent: intent({ domain: 'architecture', action: 'revise' }), source_artifact: source, artifacts: [next] });
    await ready(h, q);
    p.openRevision(refEvent('id', art(2)));
    assert.deepEqual(plain(p.data.revisionPair.map(item => item.artifact_id)), [art(1), art(2)]);
    assert.equal(p.data.selectedSource, null);
    p.useRevision(refEvent('id', art(1)));
    assert.equal(p.data.selectedSource.artifact_id, art(1));
    p.clearSource();
    h.deliver({ ...q, artifacts: [{ ...next, parent_artifact_id: art(3) }] });
    p.openRevision(refEvent('id', art(2)));
    p.useRevision(refEvent('id', art(1)));
    assert.equal(p.data.revisionPair.length, 0);
    assert.equal(p.data.selectedSource, null);
    assert.equal(h.calls.create.length, 0);
  });

  test(ext + ': unchanged personal preferences cannot be saved again and a cancelled delete changes nothing', async () => {
    let writes = 0, deletes = 0;
    const h = harness('agentdetail', ext, {
      listPreferences: async () => ({items:[{key:'personal_preference',value:{text:'先说结论'}}]}),
      savePersonalPreference: async text => { writes++; return {value:{text}}; },
      deletePersonalPreference: async () => { deletes++; },
    }), p = h.page;
    await ready(h);
    await p.openPersonalPreference();
    p.onPersonalInput(refInput('  先说结论 ')); await p.savePersonalPreference();
    assert.equal(writes, 0);
    h.wx.showModal = options => options.success({confirm:false});
    await p.deletePersonalPreference();
    assert.equal(deletes, 0);
    assert.equal(p.data.personalDraft, '  先说结论 ');
  });
}

test('native assistant detail keeps plain answers quiet and publishes the current PDF with verified history', {skip: !fs.existsSync(wcc)}, async () => {
  const file = './pages/agentdetail/agentdetail.wxml', context = vm.createContext({window:{}, console});
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], {cwd:root, encoding:'utf8', timeout:10000}), context);
  const render = context.$gwx(file), h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({...h.page.data, __profileAccessMounted:true}));
  await ready(h, snapshot(5, { attachments:[], artifacts:[], intent:intent({domain:'general',workflow:'general',expected_output:'text'}, 'answer') }));
  assert.doesNotMatch(screen(), /核对已选成果|打包下载成果|文档记录/);
  assert.equal((screen().match(/toggleVoice/g) || []).length, 1);
  const q = reviewedBook();
  q.documents[0].current_run = false;
  q.documents.unshift({document_no:id('doc',2), parent_document_no:id('doc',1), title:'修订方案', version_no:2, current_run:true});
  h.deliver(q);
  assert.doesNotMatch(screen(), /文档记录|打包下载成果/);
  h.page.toggleMore();
  for (const label of ['修订方案','打开 PDF','全部图纸','文档记录','打包下载成果']) assert.ok(screen().includes(label), label);
  h.page.openVersions();
  assert.match(screen(), /对比封面|对比版本/);
  h.page.compareDocument(refEvent('id', id('doc', 2)));
  assert.match(screen(), /第 1 版/);
  assert.match(screen(), /第 2 版/);
  h.page.openDocument(refEvent('id', id('doc', 1)));
  assert.equal(h.calls.documents[0].document_no, id('doc',1));
  assert.equal(h.page.data.authDocument.document_no,id('doc',1));
  h.page.updatePreview(q.task_no,'document',id('doc',1),'https://example.invalid/new-cover');
  assert.equal(h.page.data.authDocument.cover_url,'https://example.invalid/new-cover');
  h.page.updatePreview(q.task_no,'document',id('doc',2),'https://example.invalid/other');
  assert.equal(h.page.data.authDocument.cover_url,'https://example.invalid/new-cover');
  h.page.closeDocumentAuth();
  assert.equal(h.page.data.authDocument,null);
  h.deliver({...q, documents:[q.documents[0]]});
  assert.doesNotMatch(screen(), /对比封面|对比版本|第 1 版/);
});

test('native detail keeps sample and plan review reachable from the quote, shows the live estimate and paginates drawings', {skip: !fs.existsSync(wcc)}, async () => {
  const file = './pages/agentdetail/agentdetail.wxml', context = vm.createContext({window:{}, console});
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], {cwd:root, encoding:'utf8', timeout:10000}), context);
  const render = context.$gwx(file), h = harness('agentdetail', 'js'), p = h.page;
  const screen = () => JSON.stringify(render({...p.data, __profileAccessMounted:true}));
  const q = quotedDesign(), progress = q.design_progress;
  progress.can_review_plan = true;
  progress.estimate = {balance:120, daily_remaining:4, seconds_per_image:90};
  await ready(h, q);
  assert.match(screen(), /核对图纸、房间与风格/);
  assert.ok(screen().includes('./plan-review?task=' + q.task_no));
  p.openDesignList(); chooseFull(p);
  assert.match(screen(), /余额不足/);
  assert.match(screen(), /约 33 分钟/);
  p.closeDesignList();
  for (const row of progress.items.slice(1)) {row.status='pending';delete row.artifact;}
  progress.completed = 1;
  h.deliver(q);
  assert.doesNotMatch(screen(), /确认样图与风格/);
  progress.sample_pending = true;
  h.deliver(q);
  assert.match(screen(), /确认样图与风格/);
  assert.ok(!p.data.designBatch);
  progress.sample_pending = false;
  progress.plan_confirmed = true;
  h.deliver(q);
  assert.match(screen(), /已核对 · 查看清单与风格/);
  p.openDesignList();
  p.chooseFloor(refEvent('floor','3层')); p.tryOneDesign();
  assert.deepEqual(plain(p.data.designBatch.picks.map(item => item.id)), ['D1P3']);
  p.closeDesignList();
  for (const [index,row] of progress.items.entries()) {row.status='completed';row.artifact=snapshot(index + 1).artifacts[0];}
  progress.completed = progress.total;
  h.deliver(q);
  p.openDesignList();
  assert.equal(p.data.galleryRows.length, 8);
  assert.equal(p.data.galleryPages, 4);
  p.pageGallery(refEvent('page', 3));
  assert.equal(p.data.galleryRows.length, 3);
  assert.equal(p.data.galleryRows[2].id, 'D1P1R23');
  assert.doesNotMatch(screen(), /确认样图与风格/);
  assert.equal(h.calls.create.length, 0);
});

test('native detail does not fill a missing PDF cover with an empty page or show a duplicate completed banner on a sourced answer', {skip: !fs.existsSync(wcc)}, async () => {
  const file = './pages/agentdetail/agentdetail.wxml', context = vm.createContext({window:{}, console});
  vm.runInContext(require('node:child_process').execFileSync(wcc, [file], {cwd:root, encoding:'utf8', timeout:10000}), context);
  const render = context.$gwx(file), h = harness('agentdetail', 'js');
  const screen = () => JSON.stringify(render({...h.page.data, __profileAccessMounted:true}));
  await ready(h, reviewedBook());
  assert.match(screen(), /打开 PDF/);
  assert.doesNotMatch(screen(), /book-cover/);
  h.deliver(snapshot(5, {attachments:[],artifacts:[],steps:[],intent:undefined,assistant_message:{content_text:'先选地板。'},sources:[{kind:'web',title:'公开材料'}]}));
  assert.doesNotMatch(screen(), /已完成|核对已选成果/);
  h.deliver(snapshot(5, {attachments:[],artifacts:[],intent:intent({domain:'general',workflow:'general',expected_output:'text'},'answer'),
    assistant_message:{content_text:'先选地板。'},steps:[{step_code:'search',step_name:'检索材料',status:'completed',tool_name:'web_search'}],
    sources:[{kind:'web',title:'公开材料',url:'https://www.public.example/doc',checked_at:'2026-12-19T03:04:05Z'}]}));
  assert.match(screen(), /1 条参考/);
  assert.doesNotMatch(screen(), /work-block|核对已选成果/);
  h.page.toggleSources();
  assert.doesNotMatch(screen(), /检索材料|work-block/);
  h.page.toggleMore(); h.page.toggleCallDetails();
  assert.match(screen(), /检索材料/);
  assert.match(screen(), /公开材料/);

});

for (const ext of ['ts','js']) {
  test(ext + ': a controlled frame must have image input at confirmation', async () => {
    const design = quotedDesign(), item = design.design_progress.items[5];
    item.requires_structure_review = true;
    const h = harness('agentdetail',ext), modals = [];
    h.wx.showModal = options => modals.push(options);
    await ready(h,design);
    const p=h.page;
    p.openDesignList();
    p.chooseDesignItem(tapRow(item.id));
    p.data.models[p.data.modelIndex].capabilities = ['text','function_call'];
    p.confirmDesignBatch();
    assert.equal(modals.length,0);
    assert.ok(p.data.submitError.includes('读图'));
    assert.equal(h.calls.create.length,0);
  });
}

test('对话式运行详情先呈现结果，展开后只显示关键出图阶段，查图不触发提交', {skip: !fs.existsSync(wcc)}, async () => {
  const file = './pages/agentdetail/agentdetail.wxml', context = vm.createContext({window:{}, console});
  vm.runInContext(require('node:child_process').execFileSync(wcc,[file],{cwd:root, encoding:'utf8',timeout:10000}), context);
  const render = context.$gwx(file), h = harness('agentdetail','js'), p = h.page;
  const visible = () => JSON.stringify(render({...p.data, __profileAccessMounted:true}));
  const q = wholeDesign();
  q.steps.push({step_name:'内部编排记录', step_code:'internal',status:'completed'});
  q.design_progress.items[4].artifact.description = '不应作为空间说明的绘图提示词';
  await ready(h,q);
  assert.match(visible(), /正在生成1层餐厅/);
  assert.match(visible(), /全部 5 张/);
  assert.match(visible(), /design-caption.*openLocator.*openDesignGallery/);
  assert.doesNotMatch(visible(), /openDesignList/);
  assert.match(visible(), /接待区/);
  assert.doesNotMatch(visible(), /stage-list|1\/23|内部编排记录|绘图提示词|progress-track/);
  p.toggleSteps();
  assert.match(visible(), /识别户型.*23 个空间.*绘制彩平.*生成效果图.*已生成 1 张/);
  assert.doesNotMatch(visible(), /内部编排记录|调用详情/);
  p.toggleMore();
  assert.match(visible(), /调用详情/);
  p.toggleCallDetails();
  assert.match(visible(),/内部编排记录/);
  p.closeMore();
  p.toggleMore();
  assert.doesNotMatch(visible(),/内部编排记录/);
  p.closeMore();
  assert.doesNotMatch(visible(),/内部编排记录/);
  p.openDesignGallery();
  assert.equal(p.data.galleryRows.length,5);
  assert.ok(p.data.galleryOpen);
  assert.match(visible(), /toggleGallery.*全部图片/);
  p.toggleGallery();
  assert.ok(p.data.designListOpen && !p.data.galleryOpen);
  p.closeDesignList();
  h.deliver({...q,status:'cancel_requested',cancel_requested:true});
  assert.match(visible(),/正在停止/);
  assert.doesNotMatch(visible(), /正在生成1层餐厅/);
  assert.deepEqual(h.calls.create,[]);
});

test('图册直达、页面隐藏和账号切换时只允许复用同一任务的可用缩略图', async () => {
  const h = harness('agentdetail','ts'), p = h.page, q = wholeDesign();
  await ready(h,q);
  assert.equal(p.getBookPresentation(q.task_no),null);
  p.setData({__profileAccessMounted:true});
  p.onHide();
  assert.equal(p.getBookPresentation(run(2)),null);
  const view = p.getBookPresentation(q.task_no);
  assert.equal(view.rows.length,5);
  assert.equal(view.rows[4].room,'接待区');
  assert.equal(view.rows[4].thumbnail,q.design_progress.items[4].artifact.thumbnail_url);
  assert.doesNotMatch(JSON.stringify(view),/preview_url|full-5|child_task_no/);
  h.storage.set('token','another-account');
  assert.equal(p.getBookPresentation(q.task_no),null);
});

for (const ext of ['ts','js']) {
  test(ext + ': 样图返回后等同任务快照再选图，只处理一次，并保留原草稿', async () => {
    const h=harness('agentdetail',ext), p=h.page, q=wholeDesign();
    q.status='completed';
    await ready(h,q);
    p.setData({__profileAccessMounted:true, draft:'木色浅一点'});
    p.onHide();
    p.queueSampleEdit(q.task_no,art(5));
    assert.equal(p.data.selectedSource,null);
    p.onShow();
    assert.equal(p.data.selectedSource,null);
    h.deliver(q);
    assert.equal(p.data.selectedSource.artifact_id,art(5));
    assert.equal(p.data.draft,'木色浅一点');
    p.clearSource();
    h.deliver(q);
    assert.equal(p.data.selectedSource,null);
    assert.deepEqual(h.calls.create,[]);
  });
  test(ext + ': 样图来源变更、已有引用、取消返回或换号都不能误选图', async () => {
    for (const mode of ['removed','selected','cancel','account','task','blocked','busy']) {
      const h=harness('agentdetail',ext),p=h.page,q=wholeDesign();
      q.status='completed';
      await ready(h,q);
      p.setData({__profileAccessMounted:true});
      if (mode==='selected') p.selectSource(refEvent('id',art(1)));
      p.onHide();
      if (mode==='blocked') p.setData({pendingBlocked:true});
      const cancel=p.queueSampleEdit(mode==='task'?run(3):q.task_no,art(5));
      if (mode==='cancel') cancel();
      if (mode==='account') {h.storage.set('token','changed'); h.storage.set('userInfo',{token:'changed',id:2});}
      p.onShow();
      if (mode==='removed') {q.design_progress.items.splice(4,1); q.design_progress.total--;q.design_progress.completed--;}
      if (mode==='busy') p.setData({uploading:true});
      h.deliver(q);
      assert.equal(p.data.selectedSource?.artifact_id,mode==='selected'?art(1):undefined,mode);
      assert.deepEqual(h.calls.create,[]);
    }
  });
}

test('清理文档授权卡，单层方案按交付类型显示准确的标题和操作',async()=>{
  for (const workflow of ['design_document','floorplan_color']) {
    const h=harness('agentdetail','js'), q=wholeDesign(), p=h.page;
    q.status='completed'; q.intent=intent({domain:'architecture',workflow,expected_output:'pdf'});
    q.design_progress={items:q.design_progress.items.slice(0,1),total:1,completed:1};
    q.documents=[{document_no:id('doc',5),title:'本次交付文件',current_run:true}];
    await ready(h,q);
    assert.match(p.data.designIntro,workflow==='design_document'?/设计方案册/:/对照册/);
    assert.doesNotMatch(p.data.designIntro,/切换楼层/);
    p.setData({authDocument:p.data.documents[0]});
    p.onHide();
    assert.equal(p.data.authDocument,null);
    assert.equal(p.data.designIntro,'');
  }
});

test('核对已选成果只引用当前快照中仍匹配的图片，换图或列表换序不串图', {skip:!fs.existsSync(wcc)},async()=>{
  const file='./pages/agentdetail/agentdetail.wxml', context=vm.createContext({window:{}, console});
  vm.runInContext(require('node:child_process').execFileSync(wcc,[file],{cwd:root,encoding:'utf8',timeout:10000}),context);
  const render=context.$gwx(file), h=harness('agentdetail','js'), p=h.page;
  const covers = () => {
    const descend=n=>[n,...(n.children||[]).flatMap(descend)];
    const nodes=descend(render({...p.data,__profileAccessMounted:true}));
    return descend(nodes.find(n=>n.attr?.catchtap==='closeMaterials')).filter(n=>n.tag==='wx-image').map(n=>n.attr.src);
  };
  await ready(h);p.openMaterials();
  const choose=value=>p.materialSelect({currentTarget:{dataset:{id:p.data.materialSlots[0].id}},detail:{value}});
  choose(1);
  assert.deepEqual(covers(),['https://example.invalid/input1']);
  choose(3);
  assert.deepEqual(covers(),['https://example.invalid/thumb']);
  assert.doesNotMatch(JSON.stringify(p.data.materialSlots),/https:/);
  h.deliver(snapshot(1,{artifacts:[snapshot(2).artifacts[0]]}));
  assert.deepEqual(covers(),[]);
  choose(0);
  assert.deepEqual(covers(),[]);
});

for (const ext of ['js','ts']) {
  test(ext + ' 方案册返回对话时只在同账号同任务可继续时执行一次输入意图', async () => {
    for (const mode of ['focus', 'voice', 'attach', 'cancel', 'changed', 'working', 'wrong']) {
      const h = harness('agentdetail', ext), p = h.page, q = wholeDesign();
      q.status = 'completed';
      await ready(h, q);
      p.setData({__profileAccessMounted:true, draft:'保留原内容'});
      const resumed = [];
      p.resumeComposer = action => resumed.push(action);
      p.onHide();
      const cancel = p.queueBookComposer(mode === 'wrong' ? run(3) : q.task_no, ['attach','voice'].includes(mode) ? mode : 'focus');
      if (mode === 'cancel') cancel();
      if (mode === 'changed') h.storage.set('token','different');
      p.onShow();
      assert.deepEqual(resumed, []);
      if (mode === 'working') q.status = 'executing_tool';
      h.deliver(q);
      h.deliver(q);
      assert.deepEqual(resumed, ['focus','voice','attach'].includes(mode) ? [mode] : [], mode);
      if (mode !== 'changed') assert.equal(p.data.draft, '保留原内容');
      assert.equal(h.calls.create.length, 0);
    }
  });
}

test('停止气泡只对应本机已成功提交的停止指令，换任务后清除', async () => {
  const h = harness('agentdetail','js'), q = wholeDesign();
  await ready(h,q);
  const stopping = {...q, status:'cancel_requested', cancel_requested:true};
  h.deliver(stopping);
  assert.ok(!h.page.data.stoppedHere);
  h.deliver(q);
  await h.page.cancelRun();
  h.deliver(stopping);
  assert.equal(h.page.data.stoppedHere, true);
  h.page.startRun(run(8));
  assert.equal(h.page.data.stoppedHere, false);
});

test('连续对话保留上轮参考的标题和出处，展开摘要不携带之前的网页链接', async () => {
  const h = harness('agentdetail','js');
  await ready(h,snapshot(5, {attachments:[],artifacts:[],intent:intent({domain:'general',workflow:'general',expected_output:'text'},'answer'),
    assistant_message:{content_text:'先定地面。'},steps:[{step_code:'search',step_name:'检索材料',status:'completed',tool_name:'web_search'}],
    sources:[{kind:'web',title:'选材记录',url:'https://www.public.example/doc',checked_at:'2026-12-19T03:04:05Z'}]}));
  h.page.archiveTurn();
  const turn = h.page.data.turns[0];
  assert.equal(turn.references[0].title, '选材记录');
  assert.ok(turn.references[0].detail.includes('公开网页'));
  assert.doesNotMatch(JSON.stringify(turn.references), /https:|复制链接/);
  h.page.toggleTurnWork({currentTarget:{dataset:{turn:0}}});
  assert.equal(h.page.data.turnWorkOpen[0], true);
});
