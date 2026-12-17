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
  const calls = { create: [], cancel: [], list: [], conversation: [], redirects: [], navigation: [], toasts: [], clipboard: [], patches: [], watchers: [], downloads: [] };
  let definition, failWrites = false;
  const wx = {
    getStorageSync(key) { const value = storage.get(key); return value && typeof value === 'object' ? plain(value) : value; },
    setStorageSync(key, value) { if (failWrites) throw new Error('disk full'); storage.set(key, plain(value)); },
    removeStorageSync(key) { storage.delete(key); },
    redirectTo: value => calls.redirects.push(value), navigateTo: value => calls.navigation.push(value), switchTab: value => calls.navigation.push(value),
    showToast: value => calls.toasts.push(value), setClipboardData: value => calls.clipboard.push(value.data), previewImage() {}, showModal({success}) { success({confirm:true}); }, stopPullDownRefresh() {}, pageScrollTo() {},
  };
  const api = {
    listModels: () => overrides.listModels ? overrides.listModels() : Promise.resolve({ models: [{ model_code: 'model_a', display_name: '模型A' }, { model_code: 'model_b', display_name: '模型B' }], default_model_code: 'model_a' }),
    getRun: no => Promise.resolve(snapshot(Number(no.slice(-1)))),
    getConversation(no, query) { calls.conversation.push({ no, query: plain(query) }); return overrides.getConversation ? overrides.getConversation(no, query) : Promise.resolve({ runs: [], messages: [], next_cursor: '', has_more: false }); },
    listConversations(query) { calls.list.push(plain(query)); return overrides.listConversations ? overrides.listConversations(query) : Promise.resolve({ items: [], next_cursor: '', has_more: false }); },
    createRun(body) { calls.create.push(plain(body)); return overrides.createRun ? overrides.createRun(body) : Promise.resolve({ task_no: run(9), conversation_id: conv }); },
    previewMaterials: (...args) => overrides.previewMaterials(...args),
    listMaterialVersions: (...args) => overrides.listMaterialVersions(...args),
    saveMaterialVersion: (...args) => overrides.saveMaterialVersion(...args),
    checkMaterials(cid, slots) { return overrides.checkMaterials(cid, slots); },
    confirmImages(no, quote) { return overrides.confirmImages(no, quote); },
    cancelRun(no) { calls.cancel.push(no); return Promise.resolve({ status: 'cancel_requested' }); },
    newClientRequestID: () => 'agent_test_request_' + (++requestSequence),
    isUncertainCreateError: error => !error || error.outcome !== 'rejected',
  };
  const stream = { watchRun(options) { const watcher = { options, stops: 0, refreshes: 0, stop() { this.stops++; }, refresh() { this.refreshes++; } }; calls.watchers.push(watcher); return watcher; } };
  let source = fs.readFileSync(path.join(root, 'pages', kind, kind + '.' + extension), 'utf8');
  if (extension === 'ts') source = source.replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
  vm.runInNewContext(source, { wx, console, Page: value => { definition = value; },
    require(name) {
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
      if (name.endsWith('/agent-stream')) return stream;
      if (name.endsWith('/agent-download')) return { createAgentDownload: options => ({ close() {}, save(item) { calls.downloads.push(plain(item)); }, authorizePhone() {} }) };
      if (name.endsWith('/note-time')) return { formatNoteTime: value => String(value || '') };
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

test('detail markup keeps intent as plain text and allows clarification in the existing composer', () => {
  const source = fs.readFileSync(path.join(root, 'pages/agentdetail/agentdetail.wxml'), 'utf8');
  assert.match(source, /<text wx:if="\{\{intentSummary\}\}" class="hint">\{\{intentSummary\}\}<\/text>/);
  assert.match(source, /placeholder="补充需求或继续修改…"/);
  assert.doesNotMatch(source, /intent\.(message|plan|target|constraints)/);
});

function intent(plan = {}, decision = 'execute') {
  return { version: 1, decision, message: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL',
    plan: Object.assign({ action: 'generate', workflow: 'image', scope: 'single', target: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL',
      attachment_ids: [att(1)], source_artifact_id: '', analysis_only: false, preserve_structure: false, reuse_style: false,
      style: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL', constraints: ['INTERNAL_METADATA_MUST_NOT_BE_A_LABEL'], expected_output: 'image',
      expected_count: 1, missing_inputs: [], question: 'INTERNAL_METADATA_MUST_NOT_BE_A_LABEL' }, plan) };
}

for (const extension of ['ts', 'js']) {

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
  test(`${extension}: detail replaces same-head snapshots and preserves complete large replies without duplicate page bodies`, async () => {
    const h = harness('agentdetail', extension);
    const text = '𠮷'.repeat(65536);
    await ready(h, snapshot(1, { assistant_message: { content_text: text } }));
    assert.equal(h.page.data.answerHasMore, true);
    assert.equal(h.page.data.answerChunks.length, 6);
    h.page.expandAnswer();
    assert.equal(h.page.data.answerChunks.map(item => item.text).join(''), text);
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
    assert.equal(resumed.calls.redirects.length, 1);
    resumed.calls.redirects[0].fail(); await resumed.page.submit();
    assert.equal(resumed.calls.create.length, 1, 'navigation retry must use receipt, not POST');
    assert.equal(resumed.calls.redirects.length, 2);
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
    assert.equal(h.storage.get(key).receipt.task_no, run(9));
    h.page.onHide();
    const target = harness('agentdetail', extension, {}, h.storage); await ready(target, snapshot(9));
    assert.equal(target.storage.has(key), false); assert.equal(target.page.data.pendingReceipt, false); assert.equal(target.page.data.pendingSubmission, false);
    assert.equal(target.calls.redirects.length, 0); assert.equal(target.calls.create.length, 0);
  });

  for (const newerIntent of [false, true]) {
    test(`${extension}: hidden old receipt cannot ${newerIntent ? 'overwrite newer unknown intent' : 'recreate cleared intent'}`, async () => {
      const oldReply = deferred(), a = harness('agentdetail', extension, { createRun: () => oldReply.promise }); await ready(a);
      a.page.onDraftInput({ detail: { value: '第一次修改' } }); const oldWork = a.page.submit(); const oldID = a.calls.create[0].client_request_id;
      const key = 'jdlg_agent_pending_run_v1:1:' + conv; a.page.onHide();
      const b = harness('agentdetail', extension, {}, a.storage); await ready(b); await b.page.submit();
      b.calls.redirects[0].success(); b.page.onUnload(); assert.equal(a.storage.has(key), false);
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

  test(`${extension}: old navigation failure is epoch-bound; malformed snapshot and first-load network errors have working retry`, async () => {
    const h = harness('agentdetail', extension); await ready(h); h.page.onDraftInput({ detail: { value: '修改外立面' } }); await h.page.submit();
    const navigation = h.calls.redirects[0]; h.page.startRun(run(2)); h.deliver(snapshot(2)); await tick();
    const message = h.page.data.submitError; navigation.fail(); assert.equal(h.page.data.submitError, message);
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
}

for (const extension of ['ts', 'js']) {
  test(extension + ': a fourth historical image keeps its own preview and child download slot without creating work', async () => {
    const h = harness('agentdetail', extension);
    const artifacts = Array.from({ length: 10 }, (_, i) => ({
      ...snapshot().artifacts[0], artifact_id: art(i + 1), child_task_no: 'agt_' + String(Math.floor(i / 3) + 1).repeat(28),
      image_index: i % 3, download_image_index: i % 3, preview_url: 'https://example.invalid/result' + (i + 1),
    }));
    let preview;
    h.wx.previewImage = item => { preview = item.current; };
    await ready(h, snapshot(1, { artifacts: artifacts.slice(0, 4) }));
    assert.equal(h.page.data.artifacts.length, 4);
    const button = { currentTarget: { dataset: { id: art(4) } } };
    h.page.previewArtifact(button); h.page.saveOriginal(button);
    assert.equal(preview, artifacts[3].preview_url);
    assert.equal(h.calls.downloads[0].child_task_no, artifacts[3].child_task_no);
    assert.equal(h.calls.downloads[0].download_image_index, 0);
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

for (const ext of ['ts', 'js']) {
  test('history distinguishes a pending quote from a retry without exposing the quote ' + ext, async () => {
    const list = harness('agenthistory', ext, { listConversations: async () => ({ items: [
      { ...row(1), last_run_status: 'retry_waiting', image_confirmation_pending: true },
      { ...row(2), last_run_status: 'retry_waiting' }, { ...row(3), image_confirmation_pending: true },
    ], next_cursor: '' }) });
    list.page.onLoad(); await tick();
    assert.deepEqual(plain(list.page.data.items.map(x => x.status_label)), ['待确认绘图', '稍后继续', '已完成']);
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
    assert.equal(h.page.applyEvent({ event: 'run.status', data: { status: 'retry_waiting', task_no: run(1) } }), false);
    h.deliver(pending);
    assert.equal(h.page.data.imageQuote.total, 14);
    const tap = id => h.page.confirmImages({ currentTarget: { dataset: { quote: id } } });
    await tap('b'.repeat(64));
    assert.equal(approved.length, 0);
    const first = tap(quote.quote_id);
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
