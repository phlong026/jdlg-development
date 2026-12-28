'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));

function harness(api, options = {}) {
  let definition;
  const storage = options.storage || { token: 'account-a' };
  const timers = [];
  const navigations = [];
  const wx = {
    getStorageSync: key => storage[key] || '',
    hideShareMenu() {}, stopPullDownRefresh() {}, showToast() {},
    navigateTo: value => navigations.push(value.url),
    ...options.wx,
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.js'), 'utf8'), {
    Page: value => { definition = value; }, wx,
    require: id => id === '../../utils/phase3-api' ? api : id === '../../utils/workbench-organization' ? require('./workbench-organization-runtime')(wx) : (() => { throw new Error('unexpected require ' + id); })(),
    setTimeout(callback, delay) { const timer = { callback, delay, cleared: false }; timers.push(timer); return timer; },
    clearTimeout(timer) { if (timer) timer.cleared = true; },
    console, Promise, JSON, Error, Object, String, Number, Date, Map, Set, encodeURIComponent,
  });
  const page = Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values) { Object.assign(this.data, values); } }, definition);
  return { page, storage, timers, navigations, wx };
}

function baseAPI(overrides = {}) {
  let sequence = 0;
  return Object.assign({
    workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }),
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-a', 'owner-b'] }),
    mySharesContext: async () => ({ can_view: false, owners: [] }),
    listContents: async () => ({ items: [] }),
    importCapabilities: async () => ({ enabled: true, platforms: [{ platform: 'wechat_article', available: true, reason: '图文可导入' }] }),
    listImports: async () => ({ items: [] }),
    mutationKey: prefix => prefix + '-' + (++sequence),
  }, overrides);
}

test('import history uses persisted result titles after refresh and reopening the import page', async () => {
  const items = [
    { import_id: 'gallery-job', status: 'ready', platform: 'douyin', content_id: 'gallery-draft', result_title: '图文样本标题', source_url: 'https://v.douyin.com/fixture-gallery' },
    { import_id: 'video-job', status: 'ready', platform: 'douyin', content_id: 'video-draft', result_title: '视频样本标题', source_url: 'https://v.douyin.com/fixture-video' },
    { import_id: 'source-title-missing', status: 'ready', platform: 'douyin', content_id: 'untitled-draft', result_title_missing: true, source_url: 'https://v.douyin.com/fixture-untitled' },
    { import_id: 'old-with-title', status: 'ready', platform: 'douyin', content_id: 'legacy-draft', result_title: '旧草稿原有标题', source_url: 'https://v.douyin.com/fixture-legacy' },
    { import_id: 'old-without-title', status: 'ready', platform: 'douyin', source_url: 'https://v.douyin.com/fixture-missing' },
  ];
  let reads = 0;
  const api = baseAPI({ listImports: async () => { reads++; return { items }; } });
  const markup = fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  const recent = markup.slice(markup.indexOf('最近导入'));
  const titleBinding = recent.match(/class="content-title">{{([^}]+)}}/)[1];
  const titles = vm.runInNewContext('(rows) => rows.map(item => ' + titleBinding + ')');
  const verifyTitles = page => assert.deepEqual(
    Array.from(titles(page.data.imports)),
    ['图文样本标题', '视频样本标题', '原题待补', '旧草稿原有标题', 'https://v.douyin.com/fixture-missing'],
  );
  const start = async () => {
    const runtime = harness(api);
    runtime.page.onLoad({ view: 'import' });
    runtime.page.onShow();
    await tick(); await tick();
    return runtime;
  };
  const initial = await start();
  verifyTitles(initial.page);
  await initial.page.refreshImportList();
  verifyTitles(initial.page);
  initial.page.onUnload();
  const reopened = await start();
  verifyTitles(reopened.page);
  reopened.page.openImport({ currentTarget: { dataset: { id: 'video-job' } } });
  assert.deepEqual(reopened.navigations, ['/pages/contentedit/contentedit?id=video-draft']);
  assert.equal(reads, 3);
});

test('import API uses the authenticated workbench import routes', async () => {
  const calls = [];
  const source = fs.readFileSync(path.join(root, 'utils/phase3-api.js'), 'utf8');
  const module = { exports: {} };
  const wx = {
    getStorageSync: key => key === 'token' ? 'session-token' : 'device-one',
    request(options) { calls.push(options); options.success({ statusCode: 200, data: { code: 0, data: { items: [] } } }); },
  };
  vm.runInNewContext(source, { module, exports: module.exports, wx, require: () => ({ generateRequestParams: (_t, _b, apiPath) => ({ apiPath }), paramsToHeaders: value => ({ signedPath: value.apiPath }) }), Promise, JSON, Error, Object, String, Number, encodeURIComponent });
  await module.exports.importCapabilities();
  await module.exports.listImports();
  await module.exports.submitImport({ source_url: 'https://mp.weixin.qq.com/s/example', owner_id: 'owner-a', rights: 'own', idempotency_key: 'import-1' });
  await module.exports.getImport('job one');
  await module.exports.retryImport('job one');
  await module.exports.deleteImport('job one');
  await module.exports.reuseContent({ source_url: 'https://www.jiadilingguang.com/share/s/token-one', owner_id: 'owner-a', rights: 'own', idempotency_key: 'reuse-one' });
  assert.deepEqual(calls.map(call => call.method), ['GET', 'GET', 'POST', 'GET', 'POST', 'DELETE', 'POST']);
  assert.deepEqual(calls.map(call => call.header.signedPath), [
    '/api/v1/miniprogram/workbench/imports/capabilities', '/api/v1/miniprogram/workbench/imports',
    '/api/v1/miniprogram/workbench/imports', '/api/v1/miniprogram/workbench/imports/job%20one',
    '/api/v1/miniprogram/workbench/imports/job%20one/retry', '/api/v1/miniprogram/workbench/imports/job%20one',
    '/api/v1/miniprogram/workbench/reuse-content',
  ]);
});

test('new import sessions default to authorized and still allow own material', async () => {
  const { page, storage } = harness(baseAPI());
  page.onLoad({ view: 'import' });
  page.onShow();
  await tick();
  assert.equal(page.data.importRights, 'authorized');
  page.setImportRights({ detail: { value: 'own' } });
  assert.equal(page.data.importRights, 'own');
  await tick();
  page.onHide();
  page.onShow();
  assert.equal(page.data.importRights, 'own');
  storage.token = 'account-b';
  page.onShow();
  assert.equal(page.data.importRights, 'authorized');
});

test('left swipe exposes a delete button and long press confirms without opening the draft', async () => {
  const calls = [], modals = [];
  const { page, navigations } = harness(baseAPI({ deleteImport: async id => { calls.push(id); } }), {
    wx: { showModal: modal => modals.push(modal) },
  });
  page._token = 'account-a';
  page._epoch = 1;
  page.setData({ imports: [{ import_id: 'job-one', status: 'ready', content_id: 'draft-one' }, { import_id: 'job-two', status: 'uncertain' }] });
  const row = id => ({ currentTarget: { dataset: { id } } });
  const gesture = (id, x, y, start) => ({ ...row(id), [start ? 'touches' : 'changedTouches']: [{ identifier: 1, clientX: x, clientY: y }] });
  page.startImportSwipe(gesture('job-one', 100, 50, true));
  page.endImportSwipe(gesture('job-one', 86, 160, false));
  assert.equal(page.data.importSwipeID, '', 'vertical scroll must not reveal deletion');
  page.startImportSwipe(gesture('job-one', 100, 50, true));
  page.endImportSwipe(gesture('job-one', 20, 55, false));
  assert.equal(page.data.importSwipeID, 'job-one');
  page.openImport(row('job-one'));
  assert.deepEqual(navigations, []);
  page.confirmImportDelete(row('job-one'));
  assert.match(modals[0].content, /保留.*草稿|草稿.*保留/);
  modals[0].success({ cancel: true });
  assert.deepEqual(calls, []);
  page.confirmImportDelete(row('job-two'));
  modals[1].success({ confirm: true });
  await tick();
  assert.deepEqual(calls, ['job-two']);
  assert.equal(page.data.imports.length, 1);
  assert.equal(page.data.imports[0].import_id, 'job-one');
});

test('a list refreshed before deletion cannot restore the removed record', async () => {
  let finishList;
  const { page } = harness(baseAPI({
    listImports: () => new Promise(resolve => { finishList = resolve; }),
    deleteImport: async () => {},
  }), { wx: { showModal: modal => modal.success({ confirm: true }) } });
  page._token = 'account-a';
  page._epoch = 1;
  page.setData({ importServiceEnabled: true, imports: [{ import_id: 'job-old', status: 'ready' }] });
  const list = page.refreshImports(1);
  page.confirmImportDelete({ currentTarget: { dataset: { id: 'job-old' } } });
  await tick();
  finishList({ items: [{ import_id: 'job-old', status: 'ready' }] });
  await list;
  assert.equal(page.data.imports.length, 0);
  assert.equal(page.data.importPolling, false);
});

test('native mini-program links are recognized without starting an external import or reporting success', async () => {
  let submitted = 0;
  const { page, navigations } = harness(baseAPI({ submitImport: async () => { submitted += 1; }, reuseContent: async () => { submitted += 1; } }));
  page.onShow(); await tick(); await tick();
  page.setImportURL({ detail: { value: '#小程序://甲第灵光/upYS35rKSnsY3ct' } });
  assert.match(page.data.importHint, /微信中打开作品.*创建副本/);
  page.setImportRights({ detail: { value: 'own' } });
  await page.submitImport();
  assert.equal(submitted, 0);
  assert.equal(page.data.importBusy, false);
  assert.equal(page.data.importCreatedID, '');
  assert.deepEqual(navigations, []);
  page.setImportURL({ detail: { value: 'https://mp.weixin.qq.com/s/article-one' } });
  assert.equal(page.data.importHint, '');
});

test('late clipboard results cannot copy the previous session input into another account', async () => {
  const { page, storage, wx } = harness(baseAPI());
  let clipboard;
  wx.getClipboardData = options => { clipboard = options; };
  page.onShow(); await tick(); await tick();
  page.pasteImportLink();
  page.onHide(); storage.token = 'account-b'; page.onShow(); await tick(); await tick();
  clipboard.success({ data: '#小程序://甲第灵光/old-link' });
  assert.equal(page.data.importURL, '');
  assert.equal(page.data.importHint, '');
});

test('own share reuse works when external importing is disabled and reuses the key after a lost response', async () => {
  const inputs = [];
  let external = 0;
  const { page, navigations } = harness(baseAPI({
    workbenchContext: async () => ({ enabled: true, can_manage: true, content_reuse_enabled: true, owners: ['owner-a'] }),
    importCapabilities: async () => ({ enabled: false, reason: '外部平台导入暂未开通', platforms: [] }),
    submitImport: async () => { external += 1; },
    reuseContent: async input => { inputs.push(input); if (inputs.length === 1) throw new Error('响应丢失'); return { content_id: 'copied-content-one', status: 'draft' }; },
  }));
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.importEnabled, true);
  assert.equal(page.data.importServiceEnabled, false);
  page.setImportURL({ detail: { value: '分享作品 https://www.jiadilingguang.com/share/s/token-one' } });
  page.setImportRights({ detail: { value: 'authorized' } });
  await page.submitImport();
  await page.submitImport();
  assert.equal(inputs.length, 2);
  assert.equal(inputs[0].idempotency_key, inputs[1].idempotency_key);
  assert.equal(inputs[0].owner_id, 'owner-a');
  assert.equal(page.data.importCreatedID, 'copied-content-one');
  assert.equal(page.data.importBusy, false);
  assert.deepEqual(navigations, ['/pages/contentedit/contentedit?id=copied-content-one']);
  page.setImportURL({ detail: { value: 'https://mp.weixin.qq.com/s/article-one' } });
  await page.submitImport();
  assert.equal(external, 0);
  assert.match(page.data.importError, /外部平台导入暂未开通/);
});

test('own share reuse stays available when external capability lookup fails', async () => {
  const { page } = harness(baseAPI({
    workbenchContext: async () => ({ enabled: true, can_manage: true, content_reuse_enabled: true, owners: ['owner-a'] }),
    importCapabilities: async () => { throw new Error('external down'); },
  }));
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.importEnabled, true);
  assert.equal(page.data.contentReuseEnabled, true);
  assert.equal(page.data.importServiceEnabled, false);
  assert.match(page.data.importCapabilityReason, /可导入本站作品链接/);
});

test('own share result cannot navigate another account and a hidden same-account result remains recoverable', async () => {
  for (const changeAccount of [false, true]) {
    let finish;
    const { page, storage, navigations } = harness(baseAPI({
      workbenchContext: async () => ({ enabled: true, can_manage: true, content_reuse_enabled: true, owners: ['owner-a'] }),
      reuseContent: () => new Promise(resolve => { finish = resolve; }),
    }));
    page.onShow(); await tick(); await tick();
    page.setImportURL({ detail: { value: 'https://www.jiadilingguang.com/share/s/token-one' } });
    page.setImportRights({ detail: { value: 'own' } });
    const pending = page.submitImport();
    page.onHide();
    if (changeAccount) { storage.token = 'account-b'; page.onShow(); await tick(); await tick(); }
    finish({ content_id: 'copied-content-one', status: 'draft' });
    await pending;
    assert.deepEqual(navigations, []);
    assert.equal(page.data.importCreatedID, changeAccount ? '' : 'copied-content-one');
    if (!changeAccount) {
      page.onShow(); await tick(); await tick();
      page.openReusedContent();
      assert.deepEqual(navigations, ['/pages/contentedit/contentedit?id=copied-content-one']);
    }
  }
});

test('missing article body is explained without presenting a summary as an imported draft', async () => {
  const { page } = harness(baseAPI({
    listImports: async () => ({ items: [{ import_id: 'article-summary', status: 'failed', error_code: 'article_body_missing' }] }),
  }));
  page.onShow(); await tick(); await tick();
  assert.match(page.data.imports[0].error_text, /未取得文章正文/);
  assert.match(page.data.imports[0].error_text, /完整文章链接|手动补充/);
});

test('submission keeps one idempotency key after a lost response and changes it with semantic input', async () => {
  const keys = [];
  let calls = 0;
  const { page } = harness(baseAPI({
    submitImport: async input => { keys.push(input.idempotency_key); if (++calls === 1) throw new Error('响应丢失'); return { import_id: 'job-one', status: 'queued', owner_id: input.owner_id }; },
  }));
  page.onShow(); await tick(); await tick();
  page.setImportURL({ detail: { value: 'https://mp.weixin.qq.com/s/example' } });
  page.setImportRights({ detail: { value: 'own' } });
  await page.submitImport();
  await page.submitImport();
  page.setImportURL({ detail: { value: 'https://v.douyin.com/new' } });
  await page.submitImport();
  assert.deepEqual(keys, ['content-import-1', 'content-import-1', 'content-import-2']);
  assert.equal(page.data.imports[0].status, 'queued');
});

test('pending tasks poll only while visible and discard a late response after hide or account switch', async () => {
  let resolvePoll;
  let listCalls = 0;
  const runtime = harness(baseAPI({
    listImports: async () => {
      listCalls += 1;
      if (listCalls === 1) return { items: [{ import_id: 'job-pending', status: 'queued' }] };
      return new Promise(resolve => { resolvePoll = resolve; });
    },
  }));
  runtime.page.onShow(); await tick(); await tick();
  const timer = runtime.timers.find(value => !value.cleared);
  assert.ok(timer);
  timer.callback(); await tick();
  runtime.page.onHide();
  resolvePoll({ items: [{ import_id: 'job-stale', status: 'ready', content_id: 'content-stale' }] });
  await tick();
  assert.equal(runtime.page.data.imports[0].import_id, 'job-pending');

  runtime.storage.token = 'account-b';
  runtime.page.onShow(); await tick(); await tick();
  assert.equal(runtime.page._token, 'account-b');
});

test('a delayed previous-account list cannot block or clear the current-account refresh', async () => {
  let resolveA, resolveB;
  let calls = 0;
  const runtime = harness(baseAPI({
    listImports: async () => {
      calls += 1;
      return new Promise(resolve => { if (calls === 1) resolveA = resolve; else resolveB = resolve; });
    },
  }));
  runtime.page.onShow(); await tick(); await tick();
  assert.equal(calls, 1);
  runtime.page.onHide(); runtime.storage.token = 'account-b'; runtime.page.onShow(); await tick(); await tick();
  assert.equal(calls, 2);
  const currentEpoch = runtime.page._epoch;
  resolveA({ items: [{ import_id: 'job-a', status: 'ready' }] }); await tick();
  assert.equal(runtime.page._importPollEpoch, currentEpoch);
  assert.equal(runtime.page.data.importPolling, true);
  resolveB({ items: [{ import_id: 'job-b', status: 'ready' }] }); await tick();
  assert.equal(runtime.page._importPollEpoch, null);
  assert.equal(runtime.page.data.importPolling, false);
  assert.equal(runtime.page.data.imports[0].import_id, 'job-b');
});

test('account change while visible blocks submit, retry, and draft navigation before side effects', async () => {
  let submits = 0, retries = 0;
  const runtime = harness(baseAPI({
    submitImport: async () => { submits += 1; },
    retryImport: async () => { retries += 1; },
  }));
  runtime.page.onShow(); await tick(); await tick();
  runtime.page.setData({ importEnabled: true, importURL: 'https://mp.weixin.qq.com/s/example', importOwner: 'owner-a', importRights: 'own', imports: [
    { import_id: 'job-safe', status: 'failed', can_retry: true },
    { import_id: 'job-ready', status: 'ready', content_id: 'content-one' },
  ] });
  runtime.storage.token = 'account-b';
  await runtime.page.submitImport();
  await runtime.page.retryImport({ currentTarget: { dataset: { id: 'job-safe' } } });
  runtime.page.openImport({ currentTarget: { dataset: { id: 'job-ready' } } });
  assert.equal(submits, 0);
  assert.equal(retries, 0);
  assert.deepEqual(runtime.navigations, []);
});

test('uncertain tasks never retry while safe retry and ready draft actions remain explicit', async () => {
  const retried = [];
  const runtime = harness(baseAPI({ retryImport: async id => { retried.push(id); return { import_id: id, status: 'queued' }; } }));
  runtime.page._visible = true; runtime.page._token = 'account-a'; runtime.page._epoch = 1;
  runtime.page.setData({ imports: [
    { import_id: 'job-uncertain', status: 'uncertain', can_retry: true },
    { import_id: 'job-safe', status: 'failed', can_retry: true },
    { import_id: 'job-ready', status: 'ready', content_id: 'content-one' },
  ] });
  await runtime.page.retryImport({ currentTarget: { dataset: { id: 'job-uncertain' } } });
  runtime.page.openImport({ currentTarget: { dataset: { id: 'job-ready' } } });
  await runtime.page.retryImport({ currentTarget: { dataset: { id: 'job-safe' } } });
  assert.deepEqual(retried, ['job-safe']);
  assert.deepEqual(runtime.navigations, ['/pages/contentedit/contentedit?id=content-one']);
});

test('historical import review and both closure outcomes are distinct and never suggest replaying old failures', async () => {
  const items = [
    { import_id: 'held', status: 'review', error_code: 'legacy_receipt_review' },
    { import_id: 'closed', status: 'reconciled' },
    { import_id: 'deleted', status: 'removed', error_code: 'invalid_draft' },
  ];
  const hidden = [];
  const { page, timers } = harness(baseAPI({
    listImports: async () => ({ items }),
    deleteImport: async id => hidden.push(id),
  }));
  page.onShow(); await tick(); await tick();
  const [held, closed, deleted] = page.data.imports;
  assert.match(held.status_text, /待人工核对/);
  assert.match(held.error_text, /请勿重复提交/);
  assert.match(closed.status_text, /已有内容.*已核对/);
  assert.match(deleted.status_text, /原内容已删除.*已核对/);
  assert.equal(closed.error_text, '');
  assert.equal(deleted.error_text, '');
  assert.equal(timers.some(timer => !timer.cleared), false);
  await page.deleteImportRecord('closed');
  assert.deepEqual(hidden, ['closed']);
  assert.deepEqual(Array.from(page.data.imports, item => item.import_id), ['held', 'deleted']);
});

test('historical import outcomes reject stale retry, editor and reimport actions even with contradictory metadata', async () => {
  const retries = [];
  const { page, navigations } = harness(baseAPI({
    retryImport: async id => { retries.push(id); return { import_id: id, status: 'queued' }; },
  }));
  page.onShow(); await tick(); await tick();
  for (const status of ['review', 'reconciled', 'removed']) {
    const event = { currentTarget: { dataset: { id: 'old' } } };
    page.setData({ imports: [{ import_id: 'old', status, owner_id: 'owner-a', source_url: 'https://v.douyin.com/old',
      error_code: 'media_source_expired', can_retry: true, content_id: 'stale' }] });
    page.openImport(event);
    page.manualImport(event);
    page.prepareReimport(event);
    await page.retryImport(event);
    assert.equal(page.data.importURL, '');
  }
  assert.deepEqual(navigations, []);
  assert.deepEqual(retries, []);
});

test('refresh cancels the last download timer once an import enters review without stranding other pending tasks', async () => {
  let items = [{ import_id: 'a', status: 'downloading' }];
  const { page, timers } = harness(baseAPI({ listImports: async () => ({ items }) }));
  page.onShow(); await tick(); await tick();
  assert.ok(timers.some(timer => !timer.cleared));
  items = [{ import_id: 'a', status: 'review' }, { import_id: 'b', status: 'queued' }];
  await page.refreshImportList();
  assert.ok(timers.some(timer => !timer.cleared));
  items = [{ import_id: 'a', status: 'review' }, { import_id: 'b', status: 'reconciled' }];
  await page.refreshImportList();
  assert.equal(timers.some(timer => !timer.cleared), false);
});

test('a delayed manual editor choice cannot reopen an import that closed during selection', async () => {
  let choose;
  const { page, navigations } = harness(baseAPI(), { wx: { showActionSheet: options => { choose = options.success; } } });
  page.onShow(); await tick(); await tick();
  page.setData({ imports: [{ import_id: 'old', status: 'failed', platform: 'xiaohongshu' }] });
  page.manualImport({ currentTarget: { dataset: { id: 'old' } } });
  page.setData({ imports: [{ import_id: 'old', status: 'removed', platform: 'xiaohongshu' }] });
  choose({ tapIndex: 0 });
  assert.deepEqual(navigations, []);
});

test('disabled import capability leaves normal content workbench usable and explains the gate', async () => {
  let listCalls = 0;
  const runtime = harness(baseAPI({
    importCapabilities: async () => ({ enabled: false, reason: '链接导入暂未开通', platforms: [] }),
    listImports: async () => { listCalls += 1; throw Object.assign(new Error('内容导入服务暂不可用'), { statusCode: 503 }); },
  }));
  const { page } = runtime;
  page.onShow(); await tick(); await tick();
  assert.equal(page.data.disabled, false);
  assert.equal(page.data.importEnabled, false);
  assert.equal(page.data.importServiceEnabled, false);
  assert.equal(page.data.importCapabilityReason, '链接导入暂未开通');
  assert.equal(listCalls, 0);
  assert.equal(runtime.timers.some(timer => !timer.cleared), false);
  await page.refreshImportList();
  assert.equal(listCalls, 0);
  const template = fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(template, /wx:if="\{\{importServiceEnabled\}\}"[^>]*class="recent-imports"/);
  assert.match(template, /wx:elif="\{\{!importEnabled\}\}"[^>]*class="import-gate"/);
  assert.match(template, /wx:else[^>]*class="import-editor"/);
});

test('repeated platform reasons collapse into one short import gate', async () => {
  const runtime = harness(baseAPI({
    importCapabilities: async () => ({
      enabled: true,
      platforms: ['wechat_article', 'xiaohongshu', 'channels', 'douyin'].map(platform => ({ platform, available: false, reason: '该平台导入服务尚未开通' })),
    }),
  }));
  runtime.page.onShow(); await tick(); await tick();
  assert.equal(runtime.page.data.importCapabilityReason, '该平台导入服务尚未开通');
});

test('capability failure uses one short gate instead of a second inline error', async () => {
  const runtime = harness(baseAPI({
    importCapabilities: async () => { throw new Error('导入能力加载失败'); },
  }));
  runtime.page.onShow(); await tick(); await tick();
  assert.equal(runtime.page.data.importCapabilityReason, '链接导入能力暂不可用');
  assert.equal(runtime.page.data.importError, '');
});

test('temporary import list failure keeps the existing retry polling behavior', async () => {
  let listCalls = 0;
  const runtime = harness(baseAPI({
    listImports: async () => { listCalls += 1; throw Object.assign(new Error('导入服务暂时繁忙'), { statusCode: 503 }); },
  }));
  runtime.page.onShow(); await tick(); await tick();
  assert.equal(runtime.page.data.importServiceEnabled, true);
  assert.equal(listCalls, 1);
  assert.equal(runtime.page.data.importError, '导入服务暂时繁忙');
  assert.equal(runtime.timers.some(timer => !timer.cleared), true);
});

test('import form names the tracking owner as content ownership rather than a business project', () => {
  const template = fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(template, /内容归属/);
  assert.doesNotMatch(template, /归属项目/);
});

test('expired media retries the existing authorized job when the server allows fresh resolution', async () => {
  const calls = [];
  const runtime = harness(baseAPI({ retryImport: async id => { calls.push(id); return { import_id: id, status: 'queued', can_retry: false }; } }));
  runtime.page.onShow(); await tick(); await tick();
  runtime.page.setData({ imports: [{ import_id: 'expired-retry-job', status: 'blocked', error_code: 'media_source_expired', can_retry: true }] });
  await runtime.page.retryImport({ currentTarget: { dataset: { id: 'expired-retry-job' } } });
  assert.deepEqual(calls, ['expired-retry-job']);
  assert.equal(runtime.page.data.imports[0].status, 'queued');
});

test('expired media can refill the original source but requires rights and a new idempotency key', async () => {
  const keys = [];
  const sourceURL = 'https://mp.weixin.qq.com/s/expired-example';
  const runtime = harness(baseAPI({
    submitImport: async input => { keys.push(input.idempotency_key); return { import_id: 'job-new', owner_id: input.owner_id, source_url: input.source_url, status: 'queued' }; },
  }));
  runtime.page.onShow(); await tick(); await tick();
  runtime.page._importSignature = [sourceURL, 'owner-a', 'own'].join('\n');
  runtime.page._importKey = 'old-terminal-key';
  runtime.page.setData({ imports: [{ import_id: 'job-expired', owner_id: 'owner-a', source_url: sourceURL, status: 'blocked', error_code: 'media_source_expired' }] });
  runtime.page.prepareReimport({ currentTarget: { dataset: { id: 'job-expired' } } });
  assert.equal(runtime.page.data.importURL, sourceURL);
  assert.equal(runtime.page.data.importOwner, 'owner-a');
  assert.equal(runtime.page.data.importRights, '');
  assert.match(runtime.page.data.importError, /确认素材权属/);
  assert.equal(runtime.page._importKey, '');
  await runtime.page.submitImport();
  assert.equal(keys.length, 0, 'rights must be explicitly confirmed again');
  runtime.page.setImportRights({ detail: { value: 'own' } });
  await runtime.page.submitImport();
  assert.deepEqual(keys, ['content-import-1']);
  assert.notEqual(keys[0], 'old-terminal-key');
});

test('uncertain or unrelated failures cannot use the expired-media restart action', async () => {
  const runtime = harness(baseAPI());
  runtime.page.onShow(); await tick(); await tick();
  runtime.page.setData({ importURL: 'keep-me', importOwner: 'owner-b', importRights: 'authorized', imports: [
    { import_id: 'job-unknown', owner_id: 'owner-a', source_url: 'https://v.douyin.com/unknown', status: 'uncertain', error_code: 'media_source_expired' },
    { import_id: 'job-invalid', owner_id: 'owner-a', source_url: 'https://v.douyin.com/invalid', status: 'failed', error_code: 'invalid_media' },
  ] });
  runtime.page.prepareReimport({ currentTarget: { dataset: { id: 'job-unknown' } } });
  runtime.page.prepareReimport({ currentTarget: { dataset: { id: 'job-invalid' } } });
  assert.equal(runtime.page.data.importURL, 'keep-me');
  assert.equal(runtime.page.data.importOwner, 'owner-b');
  assert.equal(runtime.page.data.importRights, 'authorized');
  const template = fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.wxml'), 'utf8');
  assert.match(template, /item\.error_code === 'media_source_expired'/);
});

test('retry patches returned queued task and keeps polling during an older list request', async () => {
 let finishList;
 const runtime=harness(baseAPI({listImports:()=>new Promise(resolve=>{finishList=resolve;}),retryImport:async()=>({import_id:'job-retry',owner_id:'owner-a',status:'queued',can_retry:false})}));
 const page=runtime.page;page._visible=true;page._token='account-a';page._epoch=1;
 page.setData({importServiceEnabled:true,imports:[{import_id:'job-retry',status:'failed',can_retry:true}]});
 const inflight=page.refreshImports(1);await tick();
 await page.retryImport({currentTarget:{dataset:{id:'job-retry'}}});
 assert.equal(page.data.imports[0].status,'queued');
 assert.ok(runtime.timers.some(timer=>!timer.cleared),'requeued task has no scheduled refresh');
 finishList({items:[{import_id:'job-retry',status:'failed',can_retry:true}]});await inflight;
 assert.equal(page.data.imports[0].status,'queued','late list overwrote the requeued task');
 assert.ok(runtime.timers.some(timer=>!timer.cleared),'late response stopped polling');
});

test('submit result survives hiding and returning to the same account', async () => {
  let finishSubmit;
  const runtime = harness(baseAPI({
    submitImport: () => new Promise(resolve => { finishSubmit = resolve; }),
  }));
  const { page } = runtime;
  page.onShow(); await tick(); await tick();
  page.setData({ importEnabled: true, importURL: 'https://mp.weixin.qq.com/s/return', importOwner: 'owner-a', importRights: 'own' });
  const pending = page.submitImport();
  assert.equal(page.data.importBusy, true);

  page.onHide(); page.onShow(); await tick(); await tick();
  finishSubmit({ import_id: 'job-return', source_url: page.data.importURL, owner_id: 'owner-a', status: 'queued' });
  await pending;

  assert.equal(page.data.importBusy, false);
  assert.equal(page.data.imports[0].import_id, 'job-return');
});

test('retry result survives hiding and returning to the same account', async () => {
  let finishRetry;
  const runtime = harness(baseAPI({
    retryImport: () => new Promise(resolve => { finishRetry = resolve; }),
  }));
  const { page } = runtime;
  page.onShow(); await tick(); await tick();
  page.setData({ imports: [{ import_id: 'job-retry-return', status: 'failed', can_retry: true }] });
  const pending = page.retryImport({ currentTarget: { dataset: { id: 'job-retry-return' } } });
  assert.equal(page.data.importBusy, true);

  page.onHide(); page.onShow(); await tick(); await tick();
  finishRetry({ import_id: 'job-retry-return', owner_id: 'owner-a', status: 'queued', can_retry: false });
  await pending;

  assert.equal(page.data.importBusy, false);
  assert.equal(page.data.imports[0].status, 'queued');
});

test('submit failure after returning explains the error and unlocks the form', async () => {
  let failSubmit;
  const runtime = harness(baseAPI({
    submitImport: () => new Promise((_, reject) => { failSubmit = reject; }),
  }));
  const { page } = runtime;
  page.onShow(); await tick(); await tick();
  page.setData({ importEnabled: true, importURL: 'https://mp.weixin.qq.com/s/fail-return', importOwner: 'owner-a', importRights: 'own' });
  const pending = page.submitImport();

  page.onHide(); page.onShow(); await tick(); await tick();
  failSubmit(new Error('导入服务暂时繁忙'));
  await pending;

  assert.equal(page.data.importBusy, false);
  assert.equal(page.data.importError, '导入服务暂时繁忙');
});

test('a previous account import result cannot unlock or overwrite the current operation', async () => {
  const finishes = [];
  const runtime = harness(baseAPI({
    submitImport: () => new Promise(resolve => { finishes.push(resolve); }),
  }));
  const { page, storage } = runtime;
  page.onShow(); await tick(); await tick();
  page.setData({ importEnabled: true, importURL: 'https://mp.weixin.qq.com/s/account-a', importOwner: 'owner-a', importRights: 'own' });
  const accountA = page.submitImport();

  page.onHide(); storage.token = 'account-b'; page.onShow(); await tick(); await tick();
  page.setData({ importEnabled: true, importURL: 'https://mp.weixin.qq.com/s/account-b', importOwner: 'owner-b', importRights: 'own' });
  const accountB = page.submitImport();
  assert.equal(finishes.length, 2);

  finishes[0]({ import_id: 'job-account-a', owner_id: 'owner-a', status: 'queued' });
  await accountA;
  assert.equal(page.data.importBusy, true, '旧账号结果不得解锁新账号操作');
  assert.equal(page.data.imports.some(item => item.import_id === 'job-account-a'), false);

  finishes[1]({ import_id: 'job-account-b', owner_id: 'owner-b', status: 'queued' });
  await accountB;
  assert.equal(page.data.importBusy, false);
  assert.equal(page.data.imports[0].import_id, 'job-account-b');
});

for (const allowed of [true, false]) {
  test(`an imported draft waits for authorization recheck and ${allowed ? 'remains recoverable after renewal' : 'is cleared after denial'}`, async () => {
    let holdAuthorization = false, finishAuthorization, finishReuse;
    const { page, navigations } = harness(baseAPI({
      workbenchAuthorization: async () => holdAuthorization
        ? new Promise(resolve => { finishAuthorization = resolve; })
        : { allowed: true, status: 'active' },
      workbenchContext: async () => ({ enabled: true, can_manage: true, content_reuse_enabled: true, owners: ['owner-a'] }),
      reuseContent: () => new Promise(resolve => { finishReuse = resolve; }),
    }));
    page.onShow(); await tick(); await tick();
    page.setImportURL({ detail: { value: 'https://www.jiadilingguang.com/share/s/owned-token' } });
    page.setImportRights({ detail: { value: 'own' } });
    const submission = page.submitImport();
    holdAuthorization = true;
    page.onHide(); page.onShow();
    await tick();
    assert.equal(page.data.authorizationLoading, true);
    finishReuse({ content_id: 'created-draft', status: 'draft' });
    await submission;
    page.openReusedContent();
    assert.deepEqual(navigations, []);
    finishAuthorization({ allowed, status: allowed ? 'active' : 'expired', message: allowed ? '' : '授权已到期' });
    await tick(); await tick();
    page.openReusedContent();
    assert.deepEqual(navigations, allowed ? ['/pages/contentedit/contentedit?id=created-draft'] : []);
    assert.equal(page.data.importCreatedID, allowed ? 'created-draft' : '');
  });
}
