'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const applyPageData = require('./apply-page-data');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const typescript = require('./report-runtime')('typescript');

const root = path.join(__dirname, '../miniprogram');
const articleEditor = require(path.join(root, 'utils/article-editor.js'));
const noteLayout = require(path.join(root, 'utils/project-note-layout.js'));
const utf8ByteLength = value => Buffer.byteLength(String(value), 'utf8');

function loadAPI(wxOverrides = {}, extension = 'js') {
  const calls = [];
  const source = fs.readFileSync(path.join(root, `utils/phase3-api.${extension}`), 'utf8');
  const module = { exports: {} };
  const wx = Object.assign({
    getStorageSync: key => key === 'token' ? 'session-token' : key === 'device_fingerprint' ? 'device-one' : '',
    request(options) { calls.push({ kind: 'request', options }); options.success({ statusCode: 200, data: { code: 0, data: {} } }); },
    downloadFile(options) { calls.push({ kind: 'download', options }); options.success({ statusCode: 200, tempFilePath: '/tmp/private-note-media' }); },
    uploadFile(options) { calls.push({ kind: 'upload', options }); options.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { media_id: 'private-media-1' } }) }); },
  }, wxOverrides);
  vm.runInNewContext(source, { module, exports: module.exports, wx, require(id) {
    if (id === './parameter') return {
      generateRequestParams(token, body, apiPath, device) { return { token, body, apiPath, device }; },
      paramsToHeaders(params) { return { signedPath: params.apiPath, token: params.token }; },
    };
    throw new Error(`unexpected require ${id}`);
  }, Promise, JSON, Error, Object, String, Number, Date, encodeURIComponent });
  return { api: module.exports, calls };
}

function pageHarness(name, api, wxOverrides = {}, extension = 'js') {
  api = Object.assign({ workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }) }, api);
  let definition;
  const sourceFile = path.join(root, `pages/${name}/${name}.${extension}`);
  const source = extension === 'ts'
    ? typescript.transpileModule(fs.readFileSync(sourceFile, 'utf8'), {
      compilerOptions: { module: typescript.ModuleKind.CommonJS, target: typescript.ScriptTarget.ES2020 },
    }).outputText
    : fs.readFileSync(sourceFile, 'utf8');
  const wx = Object.assign({
    getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: 101 } : '',
    getWindowInfo: () => ({ windowWidth: 375 }),
    hideShareMenu() {}, showShareMenu() {}, navigateTo() {}, navigateBack() {}, showToast() {}, hideToast() {}, showModal() {}, setClipboardData() {},
    showActionSheet: options => options.success({ tapIndex: 0 }),
    previewImage() {}, openDocument() {}, saveImageToPhotosAlbum() {}, createVideoContext: () => ({ pause() {} }),
  }, wxOverrides);
  const context = { Page(value) { definition = value; }, wx, require(id) {
    if (id === '../../utils/phase3-api' || id === '../../utils/project-member-api' || id === '../../utils/customer-link-api') return api;
    if (id === '../../utils/article-document') return require(path.join(root, 'utils/article-document.js'));
    if (id === '../../utils/article-editor') return require(path.join(root, 'utils/article-editor.js'));
    if (id === '../../utils/content-presentation') return require(path.join(root, 'utils/content-presentation.js'));
    if (id === '../../utils/private-share-view') return require(path.join(root, 'utils/private-share-view.js'));
    if (id === '../../utils/project-note-media') return require(path.join(root, 'utils/project-note-media.js'));
    if (id === '../../utils/project-note-actions') return require(path.join(root, 'utils/project-note-actions.js'));
    if (id === '../../utils/project-note-upload-picker') return require(path.join(root, 'utils/project-note-upload-picker.js'));
    if (id === '../../utils/project-note-layout') return require(path.join(root, 'utils/project-note-layout.js'));
    // 图片条混入依赖全局 wx 和定时器，要和页面在同一个沙箱环境里加载。
    if (id === '../../utils/gallery-strip') return require('./load-page-mixin')(path.join(root, 'utils/gallery-strip.js'), { wx, setInterval, clearInterval });
    if (id === '../../utils/shareImage') return require(path.join(root, 'utils/shareImage.js'));
    if (id === '../../utils/ai-stream') return wxOverrides.aiStream || { startAIStream: () => ({ abort() {} }) };
    if (id === '../../utils/writing-policy') return require(path.join(root, 'utils/writing-policy.js'));
    if (id === './projectnotes-core') {
      const core = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8');
      vm.runInNewContext(core, context);
      return {};
    }
    throw new Error(`unexpected require ${id}`);
  }, console, Promise, JSON, Error, Object, String, Number, Date, Map, Set, encodeURIComponent, decodeURIComponent, setTimeout, clearTimeout, setInterval, clearInterval };
  vm.runInNewContext(source, context);
  const page = Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values, done) { applyPageData(this.data, values); if (done) done(); } }, definition);
  return page;
}

// 新建笔记先开类型面板，这里替用例选「图文笔记」进入编辑器。
const startGalleryNote = page => page.createNoteWithKind({ currentTarget: { dataset: { kind: 'gallery' } } });

function memberManagementPage(api = {}, wxOverrides = {}) {
  const page = pageHarness('projectnotes', Object.assign({
    listProjectJoinRequests: async () => ({ items: [] }),
    listProjectInvitations: async () => ({ items: [] }),
    listProjectNoteMembers: async () => ({ items: [] }),
  }, api), Object.assign({ showModal: options => options.success({ confirm: true }) }, wxOverrides));
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page._selectedProjectID = 'project-one';
  page.setData({ loading: false, pageView: 'detail', selectedProject: { project_id: 'project-one', name: '张宅' }, activeMembers: [] });
  return page;
}

test('member pagination API signs the same project search contract in JS and TS', async () => {
  for (const extension of ['js', 'ts']) {
    const { api, calls } = loadAPI({}, extension);
    await api.listProjectNoteMembers('project/one', { limit: 30, cursor: 'cursor+one', q: '张女士' });
    const request = calls[0].options;
    const parsed = new URL(request.url);
    assert.equal(parsed.pathname, '/api/v1/miniprogram/project-notes/projects/project%2Fone/members');
    assert.equal(parsed.searchParams.get('limit'), '30');
    assert.equal(parsed.searchParams.get('cursor'), 'cursor+one');
    assert.equal(parsed.searchParams.get('q'), '张女士');
    assert.equal(request.method, 'GET');
    assert.equal(request.header.signedPath, parsed.pathname + parsed.search);
  }
});

test('named private-note view API uses its own endpoint and confirmed-profile payload in JS and TS', async () => {
  for (const extension of ['js', 'ts']) {
    const { api, calls } = loadAPI({}, extension);
    await api.viewSharedProjectNote('share/one', 'view-event-one');
    const request = calls[0].options;
    assert.equal(new URL(request.url).pathname, '/api/v1/miniprogram/project-notes/shared/share%2Fone/views');
    assert.equal(request.method, 'POST');
    assert.deepEqual(JSON.parse(JSON.stringify(request.data)), { event_id: 'view-event-one', profile_confirmed: true });
    assert.match(request.header.signedPath, /\/shared\/share%2Fone\/views$/);
    const at = '2026-12-11T16:00:00.000Z';
    await api.viewSharedProjectNote('share/one', 'view-event-two', 'version-one', 101, at);
    assert.equal(calls[1].options.data.displayed_at, at);
  }
});

test('member pagination loads all members independently of the truncated project detail', async () => {
  const calls = [];
  const page = memberManagementPage({ listProjectNoteMembers: async (project, query) => {
    calls.push([project, Object.assign({}, query)]);
    return query.cursor ? { items: [{ member_id: 'old', actor_id: 101, active: true, display_name: '早期成员' }] }
      : { items: Array.from({ length: 30 }, (_, index) => ({ member_id: `new-${index}`, actor_id: index + 201, active: true })), next_cursor: 'older-members' };
  } });
  await page.openMembers();
  assert.equal(page.data.memberRows.length, 30);
  await page.loadMoreMembers();
  assert.equal(page.data.memberRows.length, 31);
  assert.equal(page.data.memberRows[30].actor_id, 101);
  assert.equal(page.data.memberCursor, '');
  assert.equal(calls[1][1].cursor, 'older-members');
  assert.equal(page.data.activeMembers.length, 0);
});

test('member search resets paging and ignores an older search response', async () => {
  let finishOld;
  const calls = [];
  const page = memberManagementPage({ listProjectNoteMembers: async (project, query) => {
    calls.push(Object.assign({}, query));
    if (query.q === '张') return new Promise(resolve => { finishOld = resolve; });
    return { items: [{ member_id: 'li', actor_id: 102, active: true, display_name: '李女士' }] };
  } });
  page.setData({ pageView: 'members', memberCursor: 'previous-page' });
  page.setMemberKeyword({ detail: { value: '张' } });
  const old = page.searchMembers();
  page.setMemberKeyword({ detail: { value: '李' } });
  await page.searchMembers();
  finishOld({ items: [{ member_id: 'zhang', actor_id: 101, active: true }], next_cursor: 'obsolete' });
  await old;
  assert.equal(calls[0].cursor, '');
  assert.equal(calls[1].q, '李');
  assert.equal(page.data.memberRows[0].actor_id, 102);
  assert.equal(page.data.memberCursor, '');
  assert.equal(page.data.memberLoading, false);
});

test('clearing a member search invalidates its late failure', async () => {
  let failSearch;
  const page = memberManagementPage({ listProjectNoteMembers: async (project, query) => {
    if (query.q) return new Promise((resolve, reject) => { failSearch = reject; });
    return { items: [{ member_id: 'all', actor_id: 202, active: true }] };
  } });
  page.setData({ pageView: 'members' });
  page.setMemberKeyword({ detail: { value: '张' } });
  const old = page.searchMembers();
  await page.clearMemberSearch();
  failSearch(new Error('旧搜索失败')); await old;
  assert.equal(page.data.memberKeyword, '');
  assert.equal(page.data.memberRows[0].actor_id, 202);
  assert.equal(page.data.memberError, '');
});

test('member rows outside the detail window can become confirmer and be removed', async () => {
  let memberActive = true, confirmer = 0;
  const mutations = [];
  const page = memberManagementPage({
    listProjectNoteMembers: async () => ({ items: memberActive ? [{ member_id: 'old', actor_id: 101, active: true, display_name: '张女士' }] : [] }),
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one', confirmer_id: confirmer }, members: [] }),
    setProjectNoteConfirmer: async (project, account) => { mutations.push(['confirm', project, account]); confirmer = account; },
    revokeProjectNoteMember: async (project, account) => { mutations.push(['remove', project, account]); memberActive = false; },
  });
  await page.openMembers();
  const event = { currentTarget: { dataset: { account: 101 } } };
  await page.setProjectNoteConfirmer(event);
  assert.equal(page.data.selectedProject.confirmer_id, 101);
  assert.match(page.data.notice, /确认人/);
  assert.equal(page.data.activeMembers.length, 0);
  await page.revokeProjectNoteMember(event);
  assert.deepEqual(mutations, [['confirm', 'project-one', 101], ['remove', 'project-one', 101]]);
  assert.equal(page.data.memberRows.length, 0);
});

test('member page does not apply results after account change or protected clearing', async () => {
  for (const mode of ['account', 'clear']) {
    let finish, account = 101;
    const page = memberManagementPage({ listProjectNoteMembers: () => new Promise(resolve => { finish = resolve; }) }, {
      getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: account } : '',
    });
    const pending = page.openMembers();
    if (mode === 'account') account = 102; else page.clearProtected();
    finish({ items: [{ member_id: 'secret', actor_id: 999, active: true }] }); await pending;
    assert.equal(page.data.memberRows.length, 0, mode);
  }
});

test('member pagination keeps prior rows on retryable errors and clears them on revoked authority', async () => {
  let status = 500;
  const page = memberManagementPage({ listProjectNoteMembers: async () => { throw Object.assign(new Error('加载失败'), { statusCode: status }); } });
  page.setData({ pageView: 'members', memberRows: [{ member_id: 'old', actor_id: 101, active: true }], memberCursor: 'more', memberLoaded: true });
  await page.loadMoreMembers();
  assert.equal(page.data.memberRows.length, 1);
  assert.equal(page.data.memberCursor, 'more');
  assert.equal(page.data.memberLoading, false);
  assert.match(page.data.memberError, /加载失败/);
  status = 403;
  await page.loadMoreMembers();
  assert.equal(page.data.memberRows.length, 0);
  assertCreatorGate(page, 403);
  assert.equal(page.data.selectedProject.project_id, 'project-one', 'retain only the scope anchor behind the gate');
});

test('member background refresh ignores the old request without releasing the new loading state', async () => {
  let first, second, reads = 0;
  const page = memberManagementPage({
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' } }),
    listProjectNoteMembers: () => new Promise(resolve => { if (++reads === 1) first = resolve; else second = resolve; }),
  });
  const old = page.openMembers();
  page.onHide();
  assert.equal(page.data.memberLoading, false);
  const resumed = page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(reads, 2);
  first({ items: [{ member_id: 'stale', actor_id: 101, active: true }] }); await old;
  assert.equal(page.data.memberLoading, true);
  assert.equal(page.data.memberRows.length, 0);
  second({ items: [{ member_id: 'fresh', actor_id: 202, active: true }] }); await resumed;
  assert.equal(page.data.memberRows[0].actor_id, 202);
  assert.equal(page.data.memberLoading, false);
});

test('member page ignores another project response and resets its search', async () => {
  let first, second;
  const calls = [];
  const page = memberManagementPage({
    getProjectNoteProject: async projectID => ({ project: { project_id: projectID } }),
    listProjectNoteMembers: (projectID, query) => new Promise(resolve => {
      calls.push([projectID, query.q]);
      if (projectID === 'project-one') first = resolve; else second = resolve;
    }),
  });
  page.setData({ memberKeyword: '张' });
  const old = page.openMembers();
  const switched = page.openProject('project-two', page._epoch);
  await Promise.resolve(); await Promise.resolve();
  first({ items: [{ member_id: 'old', actor_id: 101, active: true }] }); await old;
  assert.equal(page.data.memberLoading, true);
  assert.equal(page.data.memberRows.length, 0);
  second({ items: [{ member_id: 'new', actor_id: 202, active: true }] }); await switched;
  assert.deepEqual(calls, [['project-one', '张'], ['project-two', '']]);
  assert.equal(page.data.memberRows[0].actor_id, 202);
});

test('member row WXML actions use their own actor and preserve the current search after changes', async () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const memberView = template.split("pageView === 'members' && selectedProject")[1].split("pageView === 'history'")[0];
  const confirmButton = memberView.match(/<button[^>]*data-account="\{\{item.actor_id\}\}"[^>]*bindtap="(setProjectNoteConfirmer)"[^>]*>/);
  assert.ok(confirmButton);
  assert.match(memberView, /bindinput="setMemberKeyword" bindconfirm="searchMembers"/);
  assert.match(memberView, /bindtap="loadMoreMembers"/);
  assert.doesNotMatch(memberView, /confirmerChoices/);
  const mutations = [], queries = [];
  const page = memberManagementPage({
    listProjectNoteMembers: async (project, query) => { queries.push(query.q); return { items: [{ member_id: 'found', actor_id: 909, active: true, display_name: '早期成员' }] }; },
    setProjectNoteConfirmer: async (project, actor) => { mutations.push([project, actor]); },
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one', confirmer_id: 909 }, members: [] }),
  });
  page.setData({ memberKeyword: '早期' });
  await page.openMembers();
  await page[confirmButton[1]]({ type: 'tap', target: { dataset: {} }, currentTarget: { dataset: { account: 909 } } });
  assert.deepEqual(mutations, [['project-one', 909]]);
  assert.deepEqual(queries, ['早期', '早期']);
  assert.equal(page.data.memberKeyword, '早期');
});

test('member mutation cancelled by a project switch cannot apply the old row to the new project', async () => {
  let modal, mutations = 0;
  const page = memberManagementPage({ setProjectNoteConfirmer: async () => { mutations += 1; } }, { showModal: options => { modal = options; } });
  page.rememberLoadedForms();
  page.setData({ noteBody: '未保存', memberRows: [{ member_id: 'old', actor_id: 101, active: true }] });
  const pending = page.setProjectNoteConfirmer({ currentTarget: { dataset: { account: 101 } } });
  page.setData({ selectedProject: { project_id: 'project-two' }, memberRows: [{ member_id: 'new', actor_id: 202, active: true }] });
  modal.success({ confirm: true }); await pending;
  assert.equal(mutations, 0);
  assert.equal(page.data.selectedProject.project_id, 'project-two');
});

test('member mutation ignores confirmation after same-project reload or leaving the member page', async () => {
  for (const change of [page => { page._projectRequest = (page._projectRequest || 0) + 1; }, page => page.setData({ pageView: 'history' })]) {
    let modal, mutations = 0;
    const page = memberManagementPage({ setProjectNoteConfirmer: async () => { mutations += 1; } }, { showModal: options => { modal = options; } });
    page.setData({ pageView: 'members' });
    page.rememberLoadedForms();
    page.setData({ noteBody: '未保存', memberRows: [{ member_id: 'old', actor_id: 101, active: true }] });
    const pending = page.setProjectNoteConfirmer({ currentTarget: { dataset: { account: 101 } } });
    change(page);
    modal.success({ confirm: true }); await pending;
    assert.equal(mutations, 0);
    assert.equal(page.data.busy, false);
  }
});

const managedShare = (id, versionID = 'old-version', status = 'active') => ({
  share_id: id, project_id: 'project-one', version_id: versionID, status, revoked: status === 'revoked',
  created_at: '2026-11-20T08:00:00Z', expires_at: '2099-11-20T08:00:00Z',
});

function shareManagementPage(api = {}, wxOverrides = {}) {
  return memberManagementPage(Object.assign({
    getProjectNoteHistory: async () => ({ items: [{ version_id: 'old-version', title: '旧固定版本', revision: 1 }] }),
    listProjectNoteVersionShares: async () => ({ items: [] }),
  }, api), wxOverrides);
}

test('member removal explicitly confirms independent shares and only removes membership', async () => {
  const calls = [], prompts = [];
  const page = memberManagementPage({
    revokeProjectNoteMember: async (project, account) => { calls.push(['member', project, account]); },
    revokeProjectNoteShare: async shareID => { calls.push(['share', shareID]); },
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' } }),
  }, { showModal: options => { prompts.push(options); options.success({ confirm: true }); } });
  page.setData({ pageView: 'members', memberRows: [{ actor_id: 101, active: true, display_name: '张女士' }] });
  await page.revokeProjectNoteMember({ type: 'tap', currentTarget: { dataset: { account: 101 } } });
  assert.equal(prompts.length, 1);
  assert.match(prompts[0].content, /独立分享链接/);
  assert.match(prompts[0].content, /对应固定版本撤销/);
  assert.deepEqual(calls, [['member', 'project-one', 101]]);
  assert.match(page.data.notice, /项目成员资格已移除/);
  assert.match(page.data.notice, /独立分享链接仍需在对应固定版本撤销/);
  assert.doesNotMatch(page.data.notice, /访问权限已移除/);
});

test('cancelling member removal preserves membership and unsaved input', async () => {
  let calls = 0, prompt;
  const page = memberManagementPage({ revokeProjectNoteMember: async () => { calls += 1; } }, { showModal: options => { prompt = options; options.success({ confirm: false }); } });
  page.rememberLoadedForms();
  page.setData({ pageView: 'members', noteBody: '尚未保存', memberRows: [{ actor_id: 101, active: true }] });
  await page.revokeProjectNoteMember({ currentTarget: { dataset: { account: 101 } } });
  assert.match(prompt.content, /未保存/);
  assert.match(prompt.content, /独立分享链接/);
  assert.equal(calls, 0);
  assert.equal(page.data.memberRows.length, 1);
  assert.equal(page.data.noteBody, '尚未保存');
});

test('share management API keeps JS and TS on the project and exact version pagination contract', async () => {
  for (const extension of ['js', 'ts']) {
    const { api, calls } = loadAPI({}, extension);
    await api.listProjectNoteVersionShares('project/one', 'version/old', { limit: 30, cursor: 'more+links' });
    const options = calls[0].options, parsed = new URL(options.url);
    assert.equal(parsed.pathname, '/api/v1/miniprogram/project-notes/projects/project%2Fone/versions/version%2Fold/shares');
    assert.equal(parsed.searchParams.get('cursor'), 'more+links');
    assert.equal(options.header.signedPath, parsed.pathname + parsed.search);
    assert.equal(options.method, 'GET');
  }
});

test('member share-management entry reaches an older paginated version without relying on detail shares', async () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const members = template.split("pageView === 'members' && selectedProject")[1].split("pageView === 'history'")[0];
  const entry = members.match(/bindtap="(openProjectShareManagement)"[^>]*>管理已发分享</);
  assert.ok(entry);
  const calls = [];
  const page = shareManagementPage({
    getProjectNoteHistory: async (project, type, query) => query.cursor
      ? { items: [{ version_id: 'old-version', title: '早期固定版本', revision: 1 }] }
      : { items: [{ version_id: 'new-version', title: '最近版本', revision: 55 }], next_cursor: 'older-versions' },
    listProjectNoteVersionShares: async (project, version, query) => { calls.push([project, version, query.cursor]); return { items: [managedShare('old-link')] }; },
    getProjectNoteVersion: async () => { throw new Error('share management does not need version body'); },
  });
  await page[entry[1]]();
  assert.equal(page.data.pageView, 'history');
  assert.equal(page.data.shareManagementMode, true);
  await page.loadHistory({ currentTarget: { dataset: { direction: 'next' } } });
  await page.openHistoryItem({ currentTarget: { dataset: { index: 0 } } });
  assert.deepEqual(calls, [['project-one', 'old-version', '']]);
  assert.equal(page.data.pageView, 'shares');
  assert.equal(page.data.selectedShareVersion.version_id, 'old-version');
  assert.equal(page.data.versionShareRows[0].share_id, 'old-link');
  await page.handleBack();
  assert.equal(page.data.pageView, 'history');
  assert.equal(page.data.historyPage, 1);
});

test('version share management loads more than fifty links and distinguishes every status without tokens', async () => {
  const page = shareManagementPage({ listProjectNoteVersionShares: async (project, version, query) => query.cursor
    ? { items: Array.from({ length: 25 }, (_, i) => managedShare(`old-${i}`, version, i === 0 ? 'expired' : 'active')) }
    : { items: Array.from({ length: 30 }, (_, i) => Object.assign(managedShare(`new-${i}`, version, i === 0 ? 'revoked' : 'active'), { share_token: 'must-not-display', token_hash: 'private-hash' })), next_cursor: 'older-links' } });
  await page.openVersionShares({ version_id: 'old-version', title: '历史方案' });
  await page.loadMoreVersionShares();
  assert.equal(page.data.versionShareRows.length, 55);
  assert.equal(page.data.versionShareRows[0].statusLabel, '已撤销');
  assert.equal(page.data.versionShareRows[30].statusLabel, '已过期');
  assert.equal(page.data.versionShareRows[31].statusLabel, '有效');
  assert.doesNotMatch(JSON.stringify(page.data.versionShareRows), /must-not-display|private-hash|share_token|token_hash/);
  assert.equal(page.data.versionSharesCursor, '');
});

test('revoking one managed share uses its real id and leaves independent links untouched', async () => {
  const revoked = [];
  const page = shareManagementPage({
    listProjectNoteVersionShares: async () => ({ items: [managedShare('first-link'), managedShare('second-link'), managedShare('expired-link', 'old-version', 'expired')] }),
    revokeProjectNoteShare: async shareID => { revoked.push(shareID); },
  });
  page._issuedShare = { share_id: 'second-link', share_token: 'retained-token' };
  await page.openVersionShares({ version_id: 'old-version' });
  for (const id of ['unknown-link', 'expired-link']) await page.revokeManagedShare({ currentTarget: { dataset: { id } } });
  await page.revokeManagedShare({ type: 'tap', currentTarget: { dataset: { id: 'first-link' } } });
  assert.deepEqual(revoked, ['first-link']);
  assert.equal(page.data.versionShareRows[0].status, 'revoked');
  assert.equal(page.data.versionShareRows[1].status, 'active');
  assert.equal(page._issuedShare.share_token, 'retained-token');
  assert.match(page.data.notice, /其他分享链接不受影响/);
});

test('version share management clears its rows and gates its scope when authority is revoked', async () => {
  const page = shareManagementPage({ listProjectNoteVersionShares: async () => { throw Object.assign(new Error('权限已撤销'), { statusCode: 403 }); } });
  page.setData({ versionShareRows: [managedShare('private-link')] });
  await page.openVersionShares({ version_id: 'old-version', title: '私密标题' });
  assertCreatorGate(page, 403);
  assert.equal(page.data.selectedProject.project_id, 'project-one');
  assert.equal(page.data.selectedShareVersion.version_id, 'old-version');
  assert.equal(page.data.versionShareRows.length, 0);
  assert.equal(page.data.versionSharesLoaded, false);
});

for (const view of ['members', 'shares']) {
  test(`institution renewal reloads the ${view} page only after the original project scope passes`, async () => {
    let reads = 0, finishScope;
    const read = async () => {
      if (++reads === 1) throw Object.assign(new Error('机构授权已暂停'), { statusCode: 403 });
      return { items: view === 'members' ? [{ actor_id: 202, active: true, display_name: '新成员' }] : [managedShare('fresh-link')] };
    };
    const page = shareManagementPage({
      getProjectNoteProject: id => { assert.equal(id, 'project-one'); return new Promise(resolve => { finishScope = resolve; }); },
      listProjectNoteMembers: read,
      listProjectNoteVersionShares: async (project, version) => { assert.equal(project, 'project-one'); assert.equal(version, 'old-version'); return read(); },
    });
    page.setData({ pageView: view, noteBody: '未保存的正文', selectedShareVersion: { version_id: 'old-version' },
      memberRows: [{ actor_id: 101, active: true }], versionShareRows: [managedShare('old-link')], authorization: { allowed: true, status: 'active' } });
    await (view === 'members' ? page.loadMembers() : page.loadVersionShares());
    assertCreatorGate(page, 403);
    assert.equal(page.data.memberRows.length, 0);
    assert.equal(page.data.versionShareRows.length, 0);
    const retry = page.retryProjectAccess(); await new Promise(resolve => setImmediate(resolve));
    assert.equal(page.data.authorizationLoading, true);
    await page.loadMembers(); await page.loadVersionShares();
    assert.equal(reads, 1);
    finishScope({ project: { project_id: 'project-one' } }); await retry;
    assert.equal(page.data.authorizationLoading, false);
    assert.equal(page.data.authorization.allowed, true);
    assert.equal(reads, 2);
    assert.equal(page.data.noteBody, '未保存的正文');
    if (view === 'members') assert.equal(page.data.memberRows[0].actor_id, 202);
    else assert.equal(page.data.versionShareRows[0].share_id, 'fresh-link');
  });
}

test('switching share versions rejects a late list response and keeps the new request locked', async () => {
  let first, second;
  const page = shareManagementPage({ listProjectNoteVersionShares: (project, version) => new Promise(resolve => {
    if (version === 'version-a') first = resolve; else second = resolve;
  }) });
  const old = page.openVersionShares({ version_id: 'version-a' });
  const current = page.openVersionShares({ version_id: 'version-b' });
  first({ items: [managedShare('link-a', 'version-a')] }); await old;
  assert.equal(page.data.versionShareRows.length, 0);
  assert.equal(page.data.versionSharesLoading, true);
  second({ items: [managedShare('link-b', 'version-b')] }); await current;
  assert.equal(page.data.versionShareRows[0].share_id, 'link-b');
});

test('late managed-share revoke response cannot clear another version or its busy state', async () => {
  let finish;
  const page = shareManagementPage({
    listProjectNoteVersionShares: async () => ({ items: [managedShare('link-a', 'version-a')] }),
    revokeProjectNoteShare: () => new Promise(resolve => { finish = resolve; }),
  });
  await page.openVersionShares({ version_id: 'version-a' });
  const pending = page.revokeManagedShare({ currentTarget: { dataset: { id: 'link-a' } } });
  await new Promise(resolve => setImmediate(resolve));
  page.setData({ selectedShareVersion: { version_id: 'version-b' }, versionShareRows: [managedShare('link-b', 'version-b')], busy: true, notice: '' });
  finish({}); await pending;
  assert.equal(page.data.versionShareRows[0].share_id, 'link-b');
  assert.equal(page.data.busy, true);
  assert.equal(page.data.notice, '');
});

test('opening managed shares during version pagination leaves the history page retryable on return', async () => {
  let finishNext, nextReads = 0;
  const page = shareManagementPage({ getProjectNoteHistory: async (project, type, query) => {
    if (!query.cursor) return { items: [{ version_id: 'old-version', title: '原页版本' }], next_cursor: 'next-versions' };
    if (++nextReads === 1) return new Promise(resolve => { finishNext = resolve; });
    return { items: [{ version_id: 'older-version', title: '下一页版本' }] };
  } });
  await page.openProjectShareManagement();
  const next = page.loadHistory({ type: 'tap', currentTarget: { dataset: { direction: 'next' } } });
  assert.equal(page.data.historyLoading, true);
  await page.openHistoryItem({ type: 'tap', currentTarget: { dataset: { index: 0 } } });
  finishNext({ items: [{ version_id: 'stale-page-version' }] }); await next;
  await page.handleBack();
  assert.equal(page.data.pageView, 'history');
  assert.equal(page.data.historyLoading, false);
  assert.equal(page.data.historyItems[0].version_id, 'old-version');
  await page.loadHistory({ type: 'tap', currentTarget: { dataset: { direction: 'next' } } });
  assert.equal(page.data.historyPage, 1);
  assert.equal(page.data.historyItems[0].version_id, 'older-version');
});

test('leaving ordinary history releases its loading lock without letting old responses finish a new request', async () => {
  const pendingReads = [];
  const page = memberManagementPage({ getProjectNoteHistory: () => new Promise(resolve => pendingReads.push(resolve)) });
  const first = page.openHistory();
  assert.equal(page.data.historyLoading, true);
  await page.handleBack();
  assert.equal(page.data.pageView, 'detail');
  assert.equal(page.data.historyLoading, false);
  const second = page.openHistory();
  assert.equal(pendingReads.length, 2);
  pendingReads[0]({ items: [{ version_id: 'stale-version' }] }); await first;
  assert.equal(page.data.historyLoading, true);
  assert.equal(page.data.historyItems.length, 0);
  pendingReads[1]({ items: [{ version_id: 'current-version' }] }); await second;
  assert.equal(page.data.historyLoading, false);
  assert.equal(page.data.historyItems[0].version_id, 'current-version');
});

test('ordinary history resumes after foreground access recheck and ignores a hidden request failure', async () => {
  let failFirst, finishSecond, finishAccess, reads = 0;
  const page = memberManagementPage({
    getProjectNoteHistory: () => ++reads === 1
      ? new Promise((resolve, reject) => { failFirst = reject; })
      : new Promise(resolve => { finishSecond = resolve; }),
    getProjectNoteProject: () => new Promise(resolve => { finishAccess = resolve; }),
  });
  const first = page.openHistory();
  page.onHide();
  assert.equal(page.data.historyLoading, false);
  const showing = page.onShow();
  assert.equal(reads, 1, 'history must wait for the foreground access recheck');
  await new Promise(resolve => setImmediate(resolve));
  finishAccess({ project: { project_id: 'project-one' } });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(reads, 2);
  failFirst(new Error('hidden request failed')); await first;
  assert.equal(page.data.historyLoading, true);
  assert.equal(page.data.error, '');
  finishSecond({ items: [{ version_id: 'foreground-version' }] }); await showing;
  assert.equal(page.data.historyLoading, false);
  assert.equal(page.data.historyItems[0].version_id, 'foreground-version');
});

function authorizedSharedReader(api, wxOverrides = {}) {
  const page = pageHarness('projectnoteview', api, wxOverrides);
  page._visible = true; page._accountToken = 'session-token'; page._epoch = 1;
  page._shareToken = 'valid-share-token'; page._accessVerified = true;
  page.setData({ loading: false, shareReady: true, feedbackText: '保留未提交意见',
    view: { share: { share_id: 'share-one' }, project: { project_id: 'project-one' }, version: { version_id: 'version-one', revision: 1, body_format: 'plain', body: '私密方案正文' } },
    media: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/private-image' }],
    activityItems: [{ text: '私密历史' }], activityLoaded: true,
  });
  return page;
}

async function savingNotePage(api, wxOverrides = {}, savedNote) {
  const page = pageHarness('projectnotes', api, wxOverrides);
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'save-project', name: '项目', revision: 1 }, notes: savedNote ? [savedNote] : [], versions: [] }, '', null, null, savedNote ? 'editor' : 'detail');
  if (!savedNote) await startGalleryNote(page);
  page.setNoteTitle({ detail: { value: '提交标题' } });
  page.setNoteBody({ detail: { value: '提交正文' } });
  return page;
}

function assertCreatorGate(page, status) {
  assert.equal(page.data.authorization, null);
  assert.equal(page.data.authorizationLoading, false);
  assert.equal(page.data.authorizationDenied, status === 403);
  assert.equal(page.data.loginRequired, status === 401);
}

test('an institution pause masks an in-flight create and renewal verifies its receipt without duplicating the note', async () => {
  let allowed = true, finish, saved, creates = 0, verified = 0;
  const project = { project_id: 'save-project', name: '项目', revision: 1 };
  const page = await savingNotePage({
    workbenchAuthorization: async () => ({ allowed, status: allowed ? 'active' : 'organization_disabled', message: allowed ? '' : '机构授权已暂停' }),
    createProjectNote: (_id, input) => {
      creates++; saved = { ...input, project_id: project.project_id, note_id: 'saved-note', revision: 1 };
      return new Promise(resolve => { finish = () => resolve(saved); });
    },
    getProjectNoteProject: async id => { assert.equal(id, project.project_id); return { project, notes: [], versions: [] }; },
    getProjectNote: async (id, noteID) => { verified++; assert.equal(id, project.project_id); assert.equal(noteID, 'saved-note'); return saved; },
  });
  const pending = page.createProjectNote();
  page.onHide(); allowed = false; await page.onShow();
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.authorization.allowed, false);
  assert.equal(page.data.noteBody, '提交正文');
  finish(); await pending;
  assert.equal(page.data.note, null, 'the hidden success must not restore creator controls');
  allowed = true; await page.retryProjectAccess();
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(verified, 1);
  assert.equal(creates, 1);
  assert.equal(page._saveAttempt, null);
});

test('a denied project creation releases the creation lock while preserving its inputs behind the gate', async () => {
  const page = pageHarness('projectnotes', {
    createProjectNoteProject: async () => { throw Object.assign(new Error('机构授权已暂停'), { statusCode: 403 }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.setData({ loading: false, owners: ['owner-one'], ownerID: 'owner-one' });
  page.openProjectCreation(); await startGalleryNote(page); page.setProjectName({ detail: { value: '未保存项目' } });
  await page.createProjectNoteProject();
  assertCreatorGate(page, 403);
  assert.equal(page.data.projectName, '未保存项目');
  assert.equal(page.data.projectCreatePending, false);
  assert.equal(page._saveAttempt, null);
});

test('a media 403 masks an in-flight create and renewal adopts its verified receipt exactly once', async () => {
  let finish, saved, creates = 0, verified = 0;
  const page = await savingNotePage({
    createProjectNote: (_id, input) => {
      creates++; saved = { ...input, project_id: 'save-project', note_id: 'saved-note', revision: 1 };
      return new Promise(resolve => { finish = () => resolve(saved); });
    },
    downloadProjectNoteMedia: async () => { throw Object.assign(new Error('机构授权已暂停'), { statusCode: 403 }); },
    getProjectNoteProject: async id => { assert.equal(id, 'save-project'); return { project: { project_id: id }, notes: [], versions: [] }; },
    getProjectNote: async (id, noteID) => { verified++; assert.equal(id, 'save-project'); assert.equal(noteID, 'saved-note'); return saved; },
  });
  page.setData({ noteMedia: [{ media_id: 'cover-one', kind: 'image' }] });
  const pending = page.createProjectNote();
  await page.hydrateNoteMedia(page._epoch, 'save-project');
  assertCreatorGate(page, 403);
  assert.equal(page.data.noteBody, '提交正文');
  assert.equal(page.data.noteMedia[0].media_id, 'cover-one');
  finish(); await pending;
  assertCreatorGate(page, 403);
  assert.equal(page.data.note, null);
  await page.retryProjectAccess();
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(page.data.noteBody, '提交正文');
  assert.equal(creates, 1);
  assert.equal(verified, 1);
  assert.equal(page._saveAttempt, null);
});

test('resource removal or a changed account clears a media-denied draft and cannot restore its create receipt', async () => {
  for (const boundary of ['resource', 'account']) {
    let finish, token = 'session-token';
    const page = await savingNotePage({
      createProjectNote: (_id, input) => new Promise(resolve => { finish = () => resolve({ ...input, project_id: 'save-project', note_id: 'old-note', revision: 1 }); }),
      listProjectNoteProjects: async () => ({ items: [] }),
      workbenchContext: async () => ({ owners: ['new-owner'] }),
    }, { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: token === 'session-token' ? 101 : 102 } : '' });
    const pending = page.createProjectNote();
    page.handleNoteMediaAccessFailure(403);
    assertCreatorGate(page, 403);
    if (boundary === 'resource') page.handleNoteMediaAccessFailure(404);
    else { token = 'session-two'; await page.onShow(); }
    finish(); await pending;
    assert.equal(page._saveAttempt, null, boundary);
    assert.equal(page.data.selectedProject, null, boundary);
    assert.equal(page.data.noteBody, '', boundary);
    assert.equal(page.data.note, null, boundary);
  }
});

test('M01 hidden create restores its receipt after access recheck without creating a duplicate', async () => {
  let finish, saved, creates = 0;
  const project = { project_id: 'save-project', name: '项目', revision: 1 };
  const page = await savingNotePage({
    createProjectNote: (_id, draft) => { creates++; saved = { ...draft, project_id: project.project_id, note_id: 'saved-note', revision: 1 }; return new Promise(resolve => { finish = () => resolve(saved); }); },
    getProjectNoteProject: async () => ({ project, notes: [], versions: [] }),
    getProjectNote: async () => saved,
  });
  const pending = page.createProjectNote();
  page.onHide(); finish(); await pending;
  assert.equal(page.data.note, null, 'hidden results must not update protected UI');
  await page.onShow();
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(page.data.note.revision, 1);
  assert.equal(page.data.busy, false);
  assert.equal(page.hasUnsavedChanges(), false);
  assert.equal(creates, 1);
});

test('M01 foreground recheck keeps an in-flight save locked and preserves newer input', async () => {
  let finish, saved;
  const page = await savingNotePage({
    createProjectNote: (_id, draft) => new Promise(resolve => { saved = { ...draft, project_id: 'save-project', note_id: 'saved-note', revision: 1 }; finish = () => resolve(saved); }),
    getProjectNoteProject: async () => ({ project: { project_id: 'save-project' }, notes: [], versions: [] }),
    getProjectNote: async () => saved,
  });
  const pending = page.createProjectNote();
  page.setNoteBody({ detail: { value: '保存期间继续输入' } });
  page.onHide(); const showing = page.onShow();
  await Promise.resolve();
  assert.equal(page.data.busy, true);
  finish(); await pending; await showing;
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(page.data.noteBody, '保存期间继续输入');
  assert.equal(page.hasUnsavedChanges(), true);
  assert.equal(page._loadedFormState.noteBody, '提交正文');
});

test('M01 uncertain create retries its original operation and payload before saving newer edits', async () => {
  const calls = []; let saved;
  const page = await savingNotePage({
    createProjectNote: async (_id, draft) => {
      calls.push(JSON.parse(JSON.stringify(draft)));
      saved = saved || { ...draft, project_id: 'save-project', note_id: 'saved-note', revision: 1 };
      if (calls.length === 1) throw new Error('响应丢失');
      return saved;
    },
    saveProjectNote: async (_id, draft) => ({ ...draft, project_id: 'save-project', note_id: 'saved-note', revision: 2 }),
    getProjectNote: async () => saved,
  });
  await page.createProjectNote();
  page.setNoteBody({ detail: { value: '重试前继续输入' } });
  await page.createProjectNote();
  assert.ok(calls[0].operation_id);
  assert.deepEqual(calls[1], calls[0]);
  assert.equal(page.data.noteBody, '重试前继续输入');
  assert.equal(page.hasUnsavedChanges(), true);
  await page.saveProjectNote();
  assert.equal(page.data.note.revision, 2);
  assert.equal(page.hasUnsavedChanges(), false);
});

test('M01 lost update response reconciles the committed revision without overwriting current text', async () => {
  const initial = { project_id: 'save-project', note_id: 'saved-note', revision: 3, title: '旧标题', body: '旧正文', body_format: 'plain', media_ids: [] };
  let saved = initial;
  const page = await savingNotePage({
    saveProjectNote: async (_id, draft) => { saved = { ...draft, project_id: 'save-project', note_id: 'saved-note', revision: 4 }; throw new Error('响应丢失'); },
    getProjectNoteProject: async () => ({ project: { project_id: 'save-project', revision: 1 }, notes: [saved], versions: [] }),
    getProjectNote: async () => saved,
  }, {}, initial);
  await page.saveProjectNote();
  page.setNoteBody({ detail: { value: '随后继续输入' } });
  page.onHide(); await page.onShow();
  assert.equal(page.data.note.revision, 4);
  assert.equal(page.data.noteBody, '随后继续输入');
  assert.equal(page.hasUnsavedChanges(), true);
});

// 纯文字笔记现在打开就是图文布局。块编辑（原编辑器）的回执对账，用一篇没有呈现方式的排版笔记来验证，它仍落在原编辑器。
const legacyArticle = (revision, extra = {}) => ({ project_id: 'save-project', note_id: 'saved-note', revision, title: '旧标题', body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '旧正文' }] }), body_format: 'article_v2', media_ids: [], ...extra });

test('M01 normalized structured receipt rebuilds the saved editor baseline', async () => {
  const localBody = JSON.stringify({ blocks: [{ kind: 'paragraph', text: '提交正文' }, { kind: 'image', media_id: 'cover-one', caption: '' }] });
  const savedBody = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '提交正文' }, { kind: 'image', media_id: 'cover-one', caption: '' }] });
  const initial = legacyArticle(3);
  const saved = { ...initial, revision: 4, title: '提交标题', body: savedBody, body_format: 'article_v2', cover_media_id: 'cover-one', media_ids: ['cover-one', 'document-one'] };
  const page = await savingNotePage({
    saveProjectNote: async (_id, draft) => {
      assert.equal(draft.body, localBody);
      throw new Error('响应丢失');
    },
    getProjectNote: async () => saved,
  }, {}, initial);
  page.setData({
    noteTitle: '提交标题',
    noteBody: localBody,
    noteBlocks: [{ kind: 'paragraph', text: '提交正文' }],
    noteStructuredEdited: true,
    noteMedia: [{ media_id: 'cover-one', kind: 'image', local_path: '/tmp/cover.png' }, { media_id: 'document-one', kind: 'document' }],
  });
  page._noteNewCoverID = 'cover-one';
  page.rememberLoadedForms();
  await page.saveProjectNote();
  assert.equal(page.data.note.revision, 4);
  assert.equal(page.data.noteBody, savedBody);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [
    { kind: 'paragraph', text: '提交正文' },
    { kind: 'image', media_id: 'cover-one', caption: '', asset: { media_id: 'cover-one', kind: 'image', local_path: '/tmp/cover.png' } },
  ]);
  assert.equal(page.hasUnsavedChanges(), false);
  assert.equal(page.data.noteDirty, false);
  assert.equal(page._loadedFormState.noteBody, savedBody);
  assert.deepEqual(Array.from(page._loadedFormState.noteMedia, item => item.media_id), ['cover-one', 'document-one']);
  assert.equal(page._loadedFormState.noteCoverRemoved, false);
  assert.equal(page._loadedFormState.noteNewCoverID, 'cover-one');
});

test('M01 save-wait structured edits keep the normalized receipt as the discard baseline', async () => {
  const savedBody = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '提交正文' }] });
  const initial = legacyArticle(3);
  const saved = { ...initial, revision: 4, title: '提交标题', body: savedBody, body_format: 'article_v2', media_ids: [] };
  const page = await savingNotePage({
    saveProjectNote: async () => new Promise((_, reject) => setTimeout(() => reject(new Error('响应丢失')), 0)),
    getProjectNote: async () => saved,
  }, {}, initial);
  page.setData({ noteBody: savedBody, noteBlocks: [{ kind: 'paragraph', text: '提交正文' }], noteStructuredEdited: true });
  page.rememberLoadedForms();
  const saving = page.saveProjectNote();
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '等待期修改' } });
  await saving;
  assert.equal(page.data.note.revision, 4);
  assert.equal(page.data.noteBody, JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '等待期修改' }] }));
  assert.equal(page.data.noteBlocks[0].text, '等待期修改');
  assert.equal(page.data.noteDirty, true);
  assert.equal(page.hasUnsavedChanges(), true);
  assert.equal(page._loadedFormState.noteBody, savedBody);
  assert.equal(page._loadedFormState.noteBlocks[0].text, '提交正文');
  page.restoreLoadedForms();
  assert.equal(page.data.noteBody, savedBody);
  assert.equal(page.data.noteBlocks[0].text, '提交正文');
  assert.equal(page.hasUnsavedChanges(), false);
  assert.equal(page.data.noteDirty, false);
});

test('M01 a lost PATCH retries once through 409 and adopts the committed canonical receipt', async () => {
  const savedBody = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '提交正文' }] });
  const initial = legacyArticle(3);
  const saved = { ...initial, revision: 4, title: '提交标题', body: savedBody, body_format: 'article_v2', media_ids: [] };
  let saves = 0, reads = 0;
  const page = await savingNotePage({
    saveProjectNote: async () => {
      saves++;
      if (saves === 1) throw new Error('响应丢失');
      throw Object.assign(new Error('项目笔记已更新，请重新读取'), { statusCode: 409 });
    },
    getProjectNote: async () => {
      reads++;
      if (reads === 1) throw new Error('回执读取失败');
      return saved;
    },
  }, {}, initial);
  page.setData({ noteBody: savedBody, noteBlocks: [{ kind: 'paragraph', text: '提交正文' }], noteStructuredEdited: true });
  await page.saveProjectNote();
  await page.saveProjectNote();
  assert.equal(saves, 2);
  assert.equal(reads, 2);
  assert.equal(page.data.note.revision, 4);
  assert.equal(page.data.noteBody, savedBody);
  assert.equal(page.hasUnsavedChanges(), false);
});

test('canonical note equivalence rejects real content differences but accepts Go receipt defaults', async () => {
  const submitted = {
    title: ' 提交标题 ', body: JSON.stringify({ presentation: 'article', blocks: [{ kind: 'paragraph', text: '正文', style: { align: 'left' } }] }),
    body_format: 'article_v2', cover_media_id: '', media_ids: ['image-one'],
  };
  const received = {
    title: '提交标题',
    body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '正文', style: {} }] }),
    body_format: 'article_v2', cover_media_id: '', media_ids: ['image-one'],
  };
  assert.equal(articleEditor.canonicalNotesEqual(submitted, received), true);
  assert.equal(articleEditor.canonicalNotesEqual(received, {
    ...received, body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '正文', style: { align: 'center' } }] }),
  }), false);
  assert.equal(articleEditor.canonicalNotesEqual(received, {
    ...received, media_ids: ['image-one', 'document-one'],
  }), false);
  assert.equal(articleEditor.canonicalNotesEqual(received, {
    ...received, body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '另一版正文', style: {} }] }),
  }), false);
});

test('legacy article defaults survive a title-only save and preparation to send', async () => {
  const savedBody = JSON.stringify({
    schema: 1, presentation: 'article',
    blocks: [{ kind: 'paragraph', text: '旧正文', style: { align: 'left' } }],
  });
  const initial = { project_id: 'save-project', note_id: 'legacy-note', revision: 1, title: '旧标题', body: savedBody, body_format: 'article_v2', media_ids: [] };
  const page = pageHarness('projectnotes', {
    saveProjectNote: async (_id, draft) => {
      assert.equal(draft.title, '新标题');
      assert.equal(draft.body, savedBody);
      return { ...draft, project_id: 'save-project', note_id: 'legacy-note', revision: 2 };
    },
    freezeProjectNoteVersion: async (noteID, revision) => {
      assert.equal(noteID, 'legacy-note');
      assert.equal(revision, 2);
      return { project_id: 'save-project', note_id: 'legacy-note', version_id: 'version-one', revision, title: '新标题', body: savedBody, body_format: 'article_v2', cover: null, media: [], project_snapshot: { name: '项目', location: '', building_area: 0, floors: 0, style: '' } };
    },
    createProjectNoteShare: async versionID => ({ share_id: 'share-one', version_id: versionID, share_token: 'share-token' }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'save-project', name: '项目' }, notes: [initial], versions: [] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, false);
  assert.equal(page.hasUnsavedChanges(), false);
  page.setNoteTitle({ detail: { value: '新标题' } });
  assert.equal(page.data.noteDirty, true);
  assert.equal(page.hasUnsavedChanges(), true);
  await page.saveProjectNote();
  assert.equal(page.data.note.revision, 2);
  assert.equal(page.hasUnsavedChanges(), false);
  const share = await page.prepareProjectNoteSend();
  assert.equal(share.share_token, 'share-token');
  assert.equal(page.data.noteSendReady, true);
  assert.equal(page.versionMatchesDraft(page.data.frozenVersion, page.data.note), true);
});

test('non-default article style changes stay dirty across canonical comparison', async () => {
  const leftBody = JSON.stringify({ schema: 1, presentation: 'article', blocks: [{ kind: 'paragraph', text: '正文', style: { align: 'left' } }] });
  const centerBody = JSON.stringify({ schema: 1, presentation: 'article', blocks: [{ kind: 'paragraph', text: '正文', style: { align: 'center' } }] });
  const note = { project_id: 'project-one', note_id: 'style-note', revision: 1, title: '标题', body: leftBody, body_format: 'article_v2', media_ids: [] };
  const page = pageHarness('projectnotes', {});
  await page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, false);
  assert.equal(page.hasUnsavedChanges(), false);
  page.setData({ noteBody: centerBody, noteBlocks: [{ kind: 'paragraph', text: '正文', style: { align: 'center' } }], noteStructuredEdited: true });
  page.setNoteTitle({ detail: { value: '标题' } });
  assert.equal(page.data.noteDirty, true);
  assert.equal(page.hasUnsavedChanges(), true);
});

test('M01 lost PATCH waits for a real read, then adopts a Go default receipt after the retry conflict', async () => {
  const submittedBody = JSON.stringify({ blocks: [
    { kind: 'paragraph', text: '提交正文' },
    { kind: 'image', media_id: 'image-one', caption: '' },
  ] });
  const receivedBody = JSON.stringify({ schema: 1, blocks: [
    { kind: 'paragraph', text: '提交正文', style: {} },
    { kind: 'image', media_id: 'image-one', caption: '' },
  ] });
  const initial = legacyArticle(2);
  const saved = { ...initial, revision: 3, title: '提交标题', body: receivedBody, body_format: 'article_v2', media_ids: ['image-one'] };
  let saves = 0, reads = 0;
  const page = await savingNotePage({
    saveProjectNote: async (_id, draft) => {
      saves++;
      if (saves === 1) throw new Error('响应丢失');
      throw Object.assign(new Error('项目笔记已更新，请重新读取'), { statusCode: 409 });
    },
    getProjectNote: async () => {
      reads++;
      if (reads === 1) throw new Error('回执读取失败');
      return saved;
    },
  }, {}, initial);
  page.setData({
    noteTitle: '提交标题', noteBody: submittedBody,
    noteBlocks: [{ kind: 'paragraph', text: '提交正文' }, { kind: 'image', media_id: 'image-one', caption: '' }],
    noteStructuredEdited: true,
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }],
  });
  await page.saveProjectNote();
  await page.saveProjectNote();
  assert.deepEqual([saves, reads], [2, 2]);
  assert.equal(page.data.note.revision, 3);
  assert.equal(page.data.noteBody, receivedBody);
  assert.equal(page.data.noteDirty, false);
  assert.equal(page.hasUnsavedChanges(), false);
});

test('background media adoption rebuilds the current structured editor blocks once', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'project-one' },
    note: { project_id: 'project-one', note_id: 'note-one', revision: 1, title: '方案', body: '方案说明', body_format: 'article_v2', media_ids: [] },
    noteTitle: '方案', noteBody: '方案说明', noteBlocks: [{ kind: 'paragraph', text: '方案说明' }], noteStructuredEdited: true,
  });
  page.rememberLoadedForms();
  page.stashPendingMedia(page.mediaFailureOwnerKey(), [{ file: { tempFilePath: '/tmp/late.png' }, asset: { media_id: 'late-image', kind: 'image' } }]);
  page.acceptPendingMedia();
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [
    { kind: 'paragraph', text: '方案说明' },
    { kind: 'image', media_id: 'late-image', caption: '', asset: { media_id: 'late-image', kind: 'image', local_path: '/tmp/late.png' } },
  ]);
  assert.deepEqual(JSON.parse(page.noteDraft().body).blocks, [
    { kind: 'paragraph', text: '方案说明' },
    { kind: 'image', media_id: 'late-image', caption: '' },
  ]);
  assert.equal(page.hasUnsavedChanges(), true);
  page.acceptPendingMedia();
  assert.equal(page.data.noteMedia.length, 1);
});

test('M01 revoked access discards a hidden successful create receipt', async () => {
  let finish;
  const page = await savingNotePage({
    createProjectNote: (_id, draft) => new Promise(resolve => { finish = () => resolve({ ...draft, project_id: 'save-project', note_id: 'saved-note', revision: 1 }); }),
    getProjectNoteProject: async () => { throw Object.assign(new Error('权限失效'), { statusCode: 403 }); },
  });
  const pending = page.createProjectNote(); page.onHide(); finish(); await pending;
  await page.onShow();
  assert.equal(page.data.selectedProject, null);
  assert.equal(page.data.note, null);
  assert.equal(page._saveAttempt, null);
});

test('M01 hidden project creation is recovered once and creation inputs stay bound during an uncertain retry', async () => {
  let finish, calls = 0;
  const payloads = [];
  const saved = { project_id: 'created-project', name: '新项目', owner_id: 'owner-one', revision: 1 };
  const page = pageHarness('projectnotes', {
    createProjectNoteProject: input => { calls++; payloads.push(JSON.parse(JSON.stringify(input))); return new Promise(resolve => { finish = () => resolve(saved); }); },
    getProjectNoteProject: async id => { assert.equal(id, saved.project_id); return { project: saved, notes: [], versions: [] }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.setData({ loading: false, owners: ['owner-one'], ownerID: 'owner-one' });
  page.openProjectCreation(); await startGalleryNote(page); page.setProjectName({ detail: { value: '新项目' } });
  const pending = page.createProjectNoteProject(); await new Promise(resolve => setImmediate(resolve));
  page.setProjectName({ detail: { value: '不能覆盖在途创建' } });
  assert.equal(page.data.projectName, '新项目');
  page.onHide(); finish(); await pending;
  assert.equal(page.data.selectedProject.project_id, '');
  await page.onShow();
  assert.equal(page.data.pageView, 'editor');
  assert.equal(page.data.selectedProject.project_id, saved.project_id);
  assert.ok(payloads[0].operation_id);
  assert.equal(page.data.projectCreatePending, false);
  assert.equal(calls, 1);
});

test('M01 hidden metadata save restores its revision while preserving later fields', async () => {
  let finish, saved;
  const project = { project_id: 'p', name: '原名', revision: 1 };
  const page = pageHarness('projectnotes', {
    updateProjectNoteProject: (_id, input) => new Promise(resolve => { saved = { ...project, ...input, revision: 2 }; finish = () => resolve(saved); }),
    getProjectNoteProject: async () => ({ project: saved || project, notes: [], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({ project, notes: [], versions: [] });
  page.setProjectField({ currentTarget: { dataset: { field: 'name' } }, detail: { value: '提交名称' } });
  const pending = page.saveProjectDetails();
  page.setProjectField({ currentTarget: { dataset: { field: 'name' } }, detail: { value: '后续名称' } });
  page.onHide(); finish(); await pending; await page.onShow();
  assert.equal(page.data.selectedProject.revision, 2);
  assert.equal(page.data.projectEdit.name, '后续名称');
  assert.equal(page._loadedFormState.projectEdit.name, '提交名称');
  assert.equal(page.hasUnsavedChanges(), true);
});

test('M01 switched account or draft cannot receive a late save result', async () => {
  for (const change of ['account', 'draft']) {
    let finish;
    const storage = { token: 'session-token', userInfo: { id: 101 } };
    const page = await savingNotePage({
      createProjectNote: (_id, draft) => new Promise(resolve => { finish = () => resolve({ ...draft, project_id: 'save-project', note_id: 'old-result', revision: 1 }); }),
    }, { getStorageSync: key => storage[key] || '' });
    const pending = page.createProjectNote();
    if (change === 'account') { storage.token = 'new-account'; storage.userInfo = { id: 202 }; page.clearProtected(); }
    else { page.resetDraftInstance(); page.ensureDraftInstance(true); page.setData({ noteTitle: '另一个草稿', noteBody: '新草稿正文' }); }
    finish(); await pending;
    assert.equal(page.data.note, null);
    if (change === 'draft') assert.equal(page.data.noteBody, '新草稿正文');
  }
});

test('M01 an unrelated remote update is not adopted as a successful local save', async () => {
  const original = { project_id: 'save-project', note_id: 'saved-note', revision: 3, title: '旧标题', body: '旧正文', body_format: 'plain', media_ids: [] };
  const remote = { ...original, revision: 4, body: '另一台设备的正文' };
  const page = await savingNotePage({
    saveProjectNote: async () => { throw Object.assign(new Error('版本冲突，请重新读取'), { statusCode: 409 }); },
    getProjectNote: async () => remote,
  }, {}, original);
  await page.saveProjectNote();
  assert.equal(page.data.note.revision, 3);
  assert.equal(page.data.noteBody, '提交正文');
  assert.equal(page.hasUnsavedChanges(), true);
  assert.match(page.data.error, /版本冲突/);
});

test('M01 cached save receipt cannot restore a note deleted before returning', async () => {
  let finish;
  const page = await savingNotePage({
    createProjectNote: (_id, input) => new Promise(resolve => { finish = () => resolve({ ...input, project_id: 'save-project', note_id: 'deleted-note', revision: 1 }); }),
    getProjectNoteProject: async () => ({ project: { project_id: 'save-project' }, notes: [], versions: [] }),
    getProjectNote: async () => { throw Object.assign(new Error('笔记已删除'), { statusCode: 404 }); },
  });
  const pending = page.createProjectNote(); page.onHide(); finish(); await pending; await page.onShow();
  assert.equal(page.data.note, null);
  assert.equal(page.data.selectedProject, null);
  assert.equal(page._saveAttempt, null);
});

test('M01 recovered creation keeps its ID but blocks overwriting a later remote revision', async () => {
  let finish, saved, updates = 0;
  const page = await savingNotePage({
    createProjectNote: (_id, input) => new Promise(resolve => { saved = { ...input, project_id: 'save-project', note_id: 'saved-note', revision: 1 }; finish = () => resolve(saved); }),
    getProjectNoteProject: async () => ({ project: { project_id: 'save-project' }, notes: [], versions: [] }),
    getProjectNote: async () => ({ ...saved, revision: 2, body: '其他设备修改' }),
    saveProjectNote: async () => { updates++; return {}; },
  });
  const pending = page.createProjectNote(); page.setNoteBody({ detail: { value: '本机继续输入' } });
  page.onHide(); finish(); await pending; await page.onShow();
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(page.data.noteBody, '本机继续输入');
  assert.equal(page.hasUnsavedChanges(), true);
  assert.match(page.data.error, /其他设备更新/);
  await page.saveProjectNote();
  assert.equal(updates, 0);
  page.applyProjectDetail({ project: { project_id: 'save-project' }, notes: [{ ...saved, revision: 2, body: '其他设备修改' }], versions: [] }, '', null, null, 'editor');
  assert.equal(page._saveConflict, false, 'fresh authorized reload clears the conflict lock');
  page.setNoteBody({ detail: { value: '核对远端后再次修改' } });
  await page.saveProjectNote();
  assert.equal(updates, 1);
});

test('M01 retry cannot bypass a failed receipt target validation', async () => {
  let finish, saved, reads = 0;
  const page = await savingNotePage({
    createProjectNote: (_id, input) => new Promise(resolve => { saved = { ...input, project_id: 'save-project', note_id: 'saved-note', revision: 1 }; finish = () => resolve(saved); }),
    getProjectNoteProject: async () => ({ project: { project_id: 'save-project' }, notes: [], versions: [] }),
    getProjectNote: async () => { reads++; throw new Error('读取暂时失败'); },
  });
  const pending = page.createProjectNote(); page.onHide(); finish(); await pending; await page.onShow();
  assert.equal(page.data.note, null);
  assert.equal(page.data.accessRecheckRequired, true);
  await page.createProjectNote();
  assert.equal(reads, 2);
  assert.equal(page.data.note, null);
});

test('M01 send stops when retrying an uncertain create discovers a remote edit', async () => {
  let saved, creates = 0, freezes = 0;
  const page = await savingNotePage({
    createProjectNote: async (_id, input) => {
      creates++; saved = saved || { ...input, project_id: 'save-project', note_id: 'saved-note', revision: 1 };
      if (creates === 1) throw new Error('创建回执丢失');
      return saved;
    },
    getProjectNote: async () => ({ ...saved, revision: 2, body: '远端的新正文' }),
    freezeProjectNoteVersion: async () => { freezes++; return {}; },
  });
  // 图文笔记至少有一张图才进入发送。
  page.setData({ noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }] });
  await page.createProjectNote(); await page.prepareProjectNoteSend();
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(freezes, 0);
  assert.match(page.data.error, /其他设备更新/);
});

test('expired shared history clears protected data after checking the share again', async () => {
  let reads = 0, hidden = 0;
  const expired = Object.assign(new Error('分享不存在或已失效'), { statusCode: 404 });
  const page = authorizedSharedReader({
    getSharedProjectNoteHistory: async () => { throw expired; },
    getSharedProjectNote: async () => { reads++; throw expired; },
  }, { hideShareMenu() { hidden++; } });
  await page.loadActivityHistory();
  assert.equal(reads, 1);
  assert.equal(page.data.view, null);
  assert.equal(page.data.media.length, 0);
  assert.equal(page.data.activityItems.length, 0);
  assert.equal(page.data.shareReady, false);
  assert.equal(page.data.loading, false);
  assert.match(page.data.error, /失效/);
  assert.ok(hidden > 0);
});

test('shared note attachments open with the document type named by their MIME', async () => {
  const opened = [];
  const page = authorizedSharedReader({}, { openDocument(options) { opened.push(options); }, showToast() {} });
  page.setData({ media: [{ media_id: 'doc-one', kind: 'document', mime: 'application/pdf', local_path: '/tmp/wxfile-without-extension' }] });
  await page.openAttachment({ currentTarget: { dataset: { id: 'doc-one' } } });
  assert.equal(opened.length, 1);
  assert.equal(opened[0].filePath, '/tmp/wxfile-without-extension');
  assert.equal(opened[0].fileType, 'pdf');
  page.setData({ media: [
    { media_id: 'doc-two', kind: 'document', mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', local_path: '/tmp/a' },
    { media_id: 'doc-three', kind: 'document', mime: 'application/vnd.openxmlformats-officedocument.presentationml.presentation', local_path: '/tmp/b' },
    { media_id: 'doc-four', kind: 'document', mime: 'application/octet-stream', local_path: '/tmp/report.docx' },
  ] });
  for (const id of ['doc-two', 'doc-three', 'doc-four']) await page.openAttachment({ currentTarget: { dataset: { id } } });
  assert.deepEqual(opened.slice(1).map(options => options.fileType || ''), ['docx', 'pptx', '']);
  assert.equal('fileType' in opened[3], false, 'MIME 未知时不指定类型，交给微信按文件名判断');
});

test('session failure invalidates a concurrent private history response', async () => {
  let finish, hidden = 0;
  const page = authorizedSharedReader({ getSharedProjectNoteHistory: () => new Promise(resolve => { finish = resolve; }) }, { hideShareMenu() { hidden++; } });
  const pending = page.loadActivityHistory();
  await page.readerFailure(Object.assign(new Error('请先登录'), { statusCode: 401 }), '操作失败');
  finish({ items: [{ text: '迟到的私密意见' }] }); await pending;
  assert.equal(page.data.view, null);
  assert.equal(page.data.activityItems.length, 0);
  assert.equal(page.data.loginRequired, true);
  assert.ok(page._epoch > 1);
  assert.ok(hidden > 0);
});

test('shared history requests the displayed version and discards a version-changing response', async () => {
  let calls = [], finish;
  const page = pageHarness('projectnoteview', { getSharedProjectNoteHistory: (token, type, query) => new Promise(resolve => { calls.push({ token, type, query }); finish = resolve; }) });
  page._visible = true; page._accountToken = 'session-token'; page._epoch = 1; page._shareToken = 'opaque-token';
  page.setData({ view: { version: { version_id: 'version-one' } } });
  const pending = page.loadActivityHistory();
  page.setData({ view: { version: { version_id: 'version-two' } } });
  finish({ items: [{ text: '旧版本协作记录' }] }); await pending;
  assert.deepEqual(calls[0].query.version_id, 'version-one');
  assert.equal(page.data.activityItems.length, 0);
});

test('a missing original image keeps a still-readable fixed version and unsent feedback', async () => {
  let reads = 0, saves = 0;
  const page = authorizedSharedReader({
    downloadSharedProjectNoteMedia: async () => { throw Object.assign(new Error('图片暂不可用'), { statusCode: 404 }); },
    getSharedProjectNote: async () => { reads++; return page.data.view; },
  }, { saveImageToPhotosAlbum() { saves++; } });
  await page.saveOriginalImage({ currentTarget: { dataset: { id: 'image-one' } } });
  assert.equal(reads, 1);
  assert.equal(page.data.view.version.body, '私密方案正文');
  assert.equal(page.data.feedbackText, '保留未提交意见');
  assert.equal(page._accessVerified, true);
  assert.equal(page.data.loading, false);
  assert.match(page.data.notice, /图片暂不可用/);
  assert.equal(saves, 0);
});

test('confirmation-only denial rechecks access without discarding a readable scheme', async () => {
  const page = authorizedSharedReader({
    mutationKey: () => 'confirm-key',
    confirmSharedProjectNote: async () => { throw Object.assign(new Error('仅指定业主可以确认'), { statusCode: 403 }); },
    getSharedProjectNote: async () => Object.assign({}, page.data.view, { can_confirm: false }),
  });
  page.setData({ canConfirm: true });
  await page.confirmVersion();
  assert.equal(page._epoch, 2);
  assert.equal(page.data.view.version.version_id, 'version-one');
  assert.equal(page.data.feedbackText, '保留未提交意见');
  assert.equal(page.data.canConfirm, false);
  assert.match(page.data.notice, /仅指定业主/);
});

for (const extension of ['js', 'ts']) {
  test(`${extension}: confirmation 403 releases ownership and feedback stays available`, async () => {
    const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], resolutions: [] };
    let feedbacks = 0;
    const page = pageHarness('projectnoteview', {
      getSharedProjectNote: async () => Object.assign({}, base, { can_confirm: false }),
      mutationKey: () => 'mutation-key',
      confirmSharedProjectNote: async () => { throw Object.assign(new Error('确认人已改为受邀账号 B'), { statusCode: 403 }); },
      addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, versionID, identity) => Promise.resolve({
        feedback_id: `feedback-after-confirm-${++feedbacks}`,
        version_id: versionID,
        text,
        identity,
      }),
    }, {}, extension);
    page.onLoad({ pns: 'live-share-token' });
    page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
    page.setData({ view: Object.assign({}, base, { can_confirm: true }), canConfirm: true, shareReady: true, feedbackText: '确认权转移后的意见' });
    await page.confirmVersion();
    assert.equal(page._busyOwner, null);
    assert.equal(page._confirmBusyAttempt, null);
    assert.equal(page.data.busy, false);
    assert.equal(page.data.canConfirm, false);
    assert.equal(page.data.view.version.body, '正文');
    assert.equal(page.data.feedbackText, '确认权转移后的意见');
    assert.match(page.data.notice, /确认人已改为受邀账号 B/);
    await page.submitFeedback();
    assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-after-confirm-1');
    assert.equal(page.data.busy, false);
    assert.equal(page._busyOwner, null);
  });

  test(`${extension}: feedback 403 releases ownership and a still-readable retry succeeds`, async () => {
    const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], resolutions: [], can_confirm: true };
    let submissions = 0;
    const keys = [];
    const usedKeys = [];
    const page = pageHarness('projectnoteview', {
      getSharedProjectNote: async () => view,
      mutationKey: (scope) => {
        keys.push(scope);
        return `feedback-key-${keys.length}`;
      },
      addSharedProjectNoteFeedback: (_token, text, key, satisfaction, versionID, identity) => {
        submissions += 1;
        usedKeys.push(key);
        if (submissions === 1) return Promise.reject(Object.assign(new Error('旧授权已失效，请重新核验'), { statusCode: 403 }));
        return Promise.resolve({ feedback_id: 'feedback-retry', version_id: versionID, text, satisfaction, identity, idempotency_key: key });
      },
    }, {}, extension);
    page.onLoad({ pns: 'live-share-token' });
    page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
    page.setData({ view, canConfirm: true, shareReady: true, feedbackText: '权限恢复后的意见', satisfaction: 'needs_adjustment' });
    await page.submitFeedback();
    assert.equal(submissions, 1);
    assert.equal(page._busyOwner, null);
    assert.equal(page._feedbackBusyAttempt, null);
    assert.equal(page.data.busy, false);
    assert.equal(page.data.canConfirm, true);
    assert.equal(page.data.view.version.body, '正文');
    assert.equal(page.data.feedbackText, '权限恢复后的意见');
    assert.equal(page.data.satisfaction, 'needs_adjustment');
    assert.match(page.data.notice, /旧授权已失效，请重新核验/);
    await page.submitFeedback();
    assert.equal(submissions, 2);
    assert.equal(keys.length, 1);
    assert.equal(usedKeys[0], usedKeys[1]);
    assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-retry');
    assert.equal(page.data.busy, false);
    assert.equal(page._busyOwner, null);
    assert.match(page.data.notice, /评论已发送/);
  });
}

test('a failed access recheck hides cached content and keeps a retryable input', async () => {
  const page = authorizedSharedReader({ getSharedProjectNote: async () => { throw Object.assign(new Error('网关暂不可用'), { statusCode: 503 }); } });
  await page.readerFailure(Object.assign(new Error('图片不存在'), { statusCode: 404 }), '下载失败');
  assert.equal(page._accessVerified, false);
  assert.equal(page.data.shareReady, false);
  assert.ok(page.data.error);
  assert.equal(page.data.feedbackText, '保留未提交意见');
});

test('a stale access recheck never restores an old operation message over a new view', async () => {
  let finish;
  const page = authorizedSharedReader({ getSharedProjectNote: () => new Promise(resolve => { finish = resolve; }) });
  const oldView = page.data.view;
  const pending = page.readerFailure(Object.assign(new Error('旧操作错误'), { statusCode: 403 }), '失败');
  assert.equal(page.data.loading, true);
  page._epoch++; page.setData({ view: { version: { version_id: 'new-version' } }, loading: false, notice: '新页面提示' });
  finish(oldView); await pending;
  assert.equal(page.data.notice, '新页面提示');
  assert.equal(page.data.view.version.version_id, 'new-version');
});

test('temporary operation failures preserve input without extra access requests', async () => {
  let reads = 0;
  const page = authorizedSharedReader({ getSharedProjectNote: async () => { reads++; return page.data.view; } });
  await page.readerFailure(Object.assign(new Error('暂时无法导出'), { statusCode: 503 }), '导出失败');
  assert.equal(reads, 0);
  assert.equal(page._accessVerified, true);
  assert.equal(page.data.feedbackText, '保留未提交意见');
  assert.match(page.data.notice, /暂时无法导出/);
});

test('temporary feedback and confirmation failures stay retryable without silent unlock', async () => {
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], can_confirm: true };
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    mutationKey: () => 'mutation-key',
    addSharedProjectNoteFeedback: async () => { throw Object.assign(new Error('反馈暂时失败'), { statusCode: 503 }); },
    confirmSharedProjectNote: async () => { throw Object.assign(new Error('确认暂时失败'), { statusCode: 503 }); },
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, feedbackText: '等待重试的意见', satisfaction: 'needs_adjustment', canConfirm: true, shareReady: true });
  await page.submitFeedback();
  assert.equal(page.data.busy, false);
  assert.equal(page.data.feedbackText, '等待重试的意见');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  assert.match(page.data.notice, /反馈暂时失败[\s\S]*可重试/);
  assert.equal(page.data.view.feedbacks.length, 0);

  await page.confirmVersion();
  assert.equal(page.data.busy, false);
  assert.equal(page.data.confirmed, false);
  assert.match(page.data.notice, /确认暂时失败[\s\S]*可重试/);
});
test('media retry session failure blocks a previously started Word download', async () => {
  let finishWord, opened = 0;
  const page = authorizedSharedReader({
    downloadSharedProjectNoteWord: () => new Promise(resolve => { finishWord = resolve; }),
    downloadSharedProjectNoteMedia: async () => { throw Object.assign(new Error('请先登录'), { statusCode: 401 }); },
  }, { openDocument(options) { opened++; options.success(); } });
  const pending = page.exportSharedProjectNoteWord();
  page.setData({ media: [{ media_id: 'failed-image', kind: 'image', preview_error: '重试' }] });
  await page.retryMediaDownloads();
  finishWord('/tmp/old-private-word.docx'); await pending;
  assert.equal(page.data.view, null);
  assert.equal(page.data.loginRequired, true);
  assert.equal(opened, 0);
});

test('one unauthorized media retry invalidates downloads before another slow media request finishes', async () => {
  let finishWord, finishImage, opened = 0;
  const page = authorizedSharedReader({
    downloadSharedProjectNoteWord: () => new Promise(resolve => { finishWord = resolve; }),
    downloadSharedProjectNoteMedia: async (_share, id) => {
      if (id === 'unauthorized') throw Object.assign(new Error('请先登录'), { statusCode: 401 });
      return new Promise(resolve => { finishImage = resolve; });
    },
  }, { openDocument(options) { opened++; options.success(); } });
  const pendingWord = page.exportSharedProjectNoteWord();
  page.setData({ media: [{ media_id: 'unauthorized', kind: 'image' }, { media_id: 'slow', kind: 'image' }] });
  const pendingMedia = page.retryMediaDownloads();
  await new Promise(resolve => setImmediate(resolve));
  finishWord('/tmp/late-word.docx'); await pendingWord;
  const loginRequiredBeforeSlowMedia = page.data.loginRequired;
  finishImage('/tmp/late-image'); await pendingMedia;
  assert.equal(loginRequiredBeforeSlowMedia, true);
  assert.equal(opened, 0);
  assert.equal(page.data.media.length, 0);
});

test('private local previews and media retries stay blocked until access is verified again', async () => {
  let opened = 0, downloads = 0;
  const page = authorizedSharedReader({ downloadSharedProjectNoteMedia: async () => { downloads++; return '/tmp/file'; } }, {
    previewImage() { opened++; }, openDocument() { opened++; },
  });
  page._accessVerified = false;
  page.setData({ media: [
    { media_id: 'image-one', kind: 'image', local_path: '/tmp/image' },
    { media_id: 'document-one', kind: 'document', local_path: '/tmp/document' },
    { media_id: 'missing-one', kind: 'image', preview_error: '需重试' },
  ] });
  page.openImage({ currentTarget: { dataset: { id: 'image-one' } } });
  page.openAttachment({ currentTarget: { dataset: { id: 'document-one' } } });
  await page.retryMediaDownloads();
  assert.equal(opened, 0);
  assert.equal(downloads, 0);
});

test('draft preview reads unsaved text and project media without saving, freezing or sharing', async () => {
  const downloads = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (project, id) => { downloads.push([project, id]); return '/tmp/' + id; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '庭院方案', noteBody: '入口保留大树。\n\n客厅面向庭院。', noteMedia: [{ media_id: 'image-one', kind: 'image' }] });
  page._noteFormBaseline = page.noteFormSignature();
  await page.previewNote();
  assert.equal(page.data.editorMode, 'preview');
  assert.equal(page.data.previewBody, '入口保留大树。\n\n客厅面向庭院。');
  assert.equal(page.data.previewBodyFormat, 'plain');
  assert.equal(page.data.previewMedia[0].local_path, '/tmp/image-one');
  assert.deepEqual(downloads, [['project-one', 'image-one']]);
  assert.equal(page.data.note, null);
  assert.equal(page.hasUnsavedChanges(), false);
  page.editNote();
  assert.equal(page.data.editorMode, 'edit');
  assert.equal(page.data.noteBody, '入口保留大树。\n\n客厅面向庭院。');
  assert.equal(page.data.noteMedia[0].media_id, 'image-one');
});

test('shared project note preview rebuilds unknown image and video ratios once without mutating fixed media', async () => {
  for (const [kind, width, height] of [['image', 1920, 1080], ['video', 1080, 1920]]) {
    const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async () => `/tmp/${kind}` });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: `${kind}预览`, noteBody: '保持展示比例', noteMedia: [{ media_id: `${kind}-one`, kind }] });
    await page.previewNote();
    const immutablePreviewMedia = JSON.stringify(page.data.previewMedia);
    const fallback = page.data.previewPresentation.media[0];
    assert.notEqual(fallback.intrinsicWidth / fallback.intrinsicHeight, width / height);

    let writes = 0;
    const setData = page.setData.bind(page);
    page.setData = (values, done) => { writes += 1; setData(values, done); };
    const event = { currentTarget: { dataset: { mediaId: `${kind}-one` } }, detail: { width, height } };
    page.onContentVideoMetadata(event);
    assert.equal(page.data.previewPresentation.media[0].intrinsicWidth, width);
    assert.equal(page.data.previewPresentation.media[0].intrinsicHeight, height);
    assert.equal(JSON.stringify(page.data.previewMedia), immutablePreviewMedia, '固定版本展示媒体不应被元数据事件回写');
    assert.equal(writes, 1);
    page.onContentVideoMetadata(event);
    assert.equal(writes, 1, '相同尺寸不应再次setData');
  }
});

test('project note preview expands and collapses the full video description', async () => {
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async () => '/tmp/video-one.mp4' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = '庭院方案说明。'.repeat(30) + '【正文末尾】';
  page.setData({
    pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '视频方案',
    noteBody: body, noteMedia: [{ media_id: 'video-one', kind: 'video' }],
  });
  await page.previewNote();
  assert.equal(page.data.previewPresentation.bodyExpandable, true);
  assert.equal(page.data.previewPresentation.descriptionExpanded, false);

  page.toggleContentDescription();
  assert.equal(page.data.previewPresentation.descriptionExpanded, true);
  assert.equal(page.data.previewPresentation.bodyText, body);
  page.onContentVideoMetadata({ currentTarget: { dataset: { mediaId: 'video-one' } }, detail: { width: 1080, height: 1920 } });
  assert.equal(page.data.previewPresentation.descriptionExpanded, true);

  page.toggleContentDescription();
  assert.equal(page.data.previewPresentation.descriptionExpanded, false);
  page.editNote();
  page.toggleContentDescription();
  assert.equal(page.data.previewPresentation.descriptionExpanded, false);
  assert.equal(page.data.noteBody, body);
});

test('project note gallery swipe keeps the original frame height', async () => {
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (_, id) => `/tmp/${id}.jpg` });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '混合图集', noteBody: '滑动后跟随当前图片',
    noteMedia: [{ media_id: 'wide', kind: 'image', width: 1920, height: 1080 }, { media_id: 'tall', kind: 'image', width: 900, height: 1600 }],
  });
  await page.previewNote();
  const firstHeight = page.data.previewPresentation.galleryHeight;
  const media = page.data.previewPresentation.media;
  page.onContentGalleryChange({ detail: { current: 1 } });
  page.onContentGalleryChange({ detail: { current: 0, source: '' } });
  assert.equal(page.data.previewPresentation.media, media);
  assert.equal(page.data.previewPresentation.galleryIndex, 1);
  assert.equal(page.data.previewPresentation.galleryHeight, firstHeight);
});

test('structured draft preview preserves original block order, headings and captions', async () => {
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'heading', level: 2, text: '空间布局' }, { kind: 'image', media_id: 'image-one', caption: '一层平面' }, { kind: 'paragraph', text: '老人房靠近入口。' }] });
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async () => '/tmp/plan.png' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', body, body_format: 'article_v2', media_ids: ['image-one'] }, noteTitle: '方案说明', noteBody: body, bodyReadOnly: true, noteMedia: [{ media_id: 'image-one', kind: 'image', width: 1000, height: 1500 }] });
  await page.previewNote();
  assert.equal(page.data.previewBody, body);
  assert.deepEqual(Array.from(page.data.previewBlocks, item => item.kind), ['heading', 'image', 'paragraph']);
  assert.equal(page.data.previewBlocks[1].caption, '一层平面');
  assert.equal(page.data.previewBlocks[1].local_path, '/tmp/plan.png');
});

test('preview download failure keeps the draft intact and permits a complete retry', async () => {
  let fail = true;
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async () => { if (fail) throw new Error('图片暂时无法读取'); return '/tmp/retry.png'; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '待保存方案', noteBody: '保留这段修改', noteMedia: [{ media_id: 'image-one', kind: 'image' }] });
  await page.previewNote();
  assert.equal(page.data.previewLoading, false);
  assert.match(page.data.previewError, /图片暂时无法读取/);
  assert.equal(page.data.previewMedia.length, 0);
  assert.equal(page.data.noteBody, '保留这段修改');
  fail = false;
  await page.previewNote();
  assert.equal(page.data.previewError, '');
  assert.equal(page.data.previewMedia[0].local_path, '/tmp/retry.png');
});

test('returning to edit ignores a late preview response and retains later input', async () => {
  let finish;
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '庭院', noteBody: '初稿', noteMedia: [{ media_id: 'image-one', kind: 'image' }] });
  const pending = page.previewNote();
  page.editNote();
  page.setNoteBody({ detail: { value: '继续修改后的正文' } });
  finish('/tmp/stale.png');
  await pending;
  assert.equal(page.data.editorMode, 'edit');
  assert.equal(page.data.previewMedia.length, 0);
  assert.equal(page.data.previewLoading, false);
  assert.equal(page.data.noteBody, '继续修改后的正文');
});

test('keyboard height and preview state reset when the project editor leaves the foreground', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ noteTitle: '未保存', noteBody: '继续保留', editorMode: 'preview', previewMedia: [{ media_id: 'private-image', local_path: '/tmp/private.png' }] });
  page.onNoteKeyboardHeight({ detail: { height: 320 } });
  assert.equal(page.data.keyboardHeight, 320);
  page.onHide();
  assert.equal(page.data.keyboardHeight, 0);
  assert.equal(page.data.editorMode, 'edit');
  assert.equal(page.data.previewMedia.length, 0);
  assert.equal(page.data.noteBody, '继续保留');
});

test('preview UI and downloaded paths never enter the saved note payload or dirty state', async () => {
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async () => '/tmp/private-preview.png' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '现场方案', noteBody: '未保存修改', noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/picked.png' }] });
  page._noteFormBaseline = page.noteFormSignature();
  const before = JSON.stringify(page.noteDraft());
  await page.previewNote();
  assert.equal(JSON.stringify(page.noteDraft()), before);
  assert.equal(page.hasUnsavedChanges(), false);
  page.editNote();
  page.setNoteBody({ detail: { value: '真正的新修改' } });
  assert.equal(page.hasUnsavedChanges(), true);
});

test('preview response from a previous account cannot restore private media', async () => {
  let token = 'session-token', finish;
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }) }, { getStorageSync: key => key === 'token' ? token : '' });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '私密方案', noteBody: '私密正文', noteMedia: [{ media_id: 'image-one', kind: 'image' }] });
  const pending = page.previewNote();
  token = 'new-account';
  page.clearProtected();
  finish('/tmp/old-account.png');
  await pending;
  assert.equal(page.data.previewMedia.length, 0);
  assert.equal(page.data.previewBody, '');
  assert.equal(page.data.noteBody, '');
});

test('gallery swipe keeps its own position and opening an uploaded image uses the original file', () => {
  let opened;
  const page = pageHarness('projectnotes', {}, { previewImage: options => { opened = options; } });
  page.setData({ pageView: 'editor', editorMode: 'edit', noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/original-one.png' }, { media_id: 'image-two', kind: 'image', local_path: '/tmp/original-two.png' }] });
  page.onNoteGalleryChange({ currentTarget: { dataset: { key: 'note-gallery-0' } }, detail: { current: 1 } });
  assert.equal(page.data.galleryPositions['note-gallery-0'], 1);
  page.openImage({ currentTarget: { dataset: { id: 'image-two' } } });
  assert.equal(opened.current, '/tmp/original-two.png');
  assert.deepEqual(Array.from(opened.urls), ['/tmp/original-one.png', '/tmp/original-two.png']);
});

test('private project-note API helpers use signed member-checked endpoints and private media download', async () => {
  const { api, calls } = loadAPI();
  await api.listProjectNoteProjects();
  await api.createProjectNoteProject({ name: '张宅方案', owner_id: 'owner-a' });
  await api.getSharedProjectNote('opaque-private-token');
  await api.openSharedProjectNote('opaque-private-token', 'stable-open-event', 'displayed-version');
  await api.downloadSharedProjectNoteMedia('opaque-private-token', 'asset-0001');
  await api.downloadSharedProjectNoteMedia('opaque-private-token', 'asset-0002', { actor_id: 101, operation_id: 'media-attempt-one' }, 'displayed-version');
  await api.uploadProjectNoteMedia('project-one', '/tmp/photo.jpg');
  await api.uploadProjectNoteMedia('project-one', '/tmp/wxfile', '聊天记录里的方案.pdf');
  assert.deepEqual(calls.map(call => call.options.header.signedPath), [
    '/api/v1/miniprogram/project-notes/projects',
    '/api/v1/miniprogram/project-notes/projects',
    '/api/v1/miniprogram/project-notes/shared/opaque-private-token',
    '/api/v1/miniprogram/project-notes/shared/opaque-private-token/open',
    '/api/v1/miniprogram/project-notes/shared/opaque-private-token/media/asset-0001',
    '/api/v1/miniprogram/project-notes/shared/opaque-private-token/media/asset-0002?actor_id=101&operation_id=media-attempt-one&version_id=displayed-version',
    '/api/v1/miniprogram/project-notes/projects/project-one/media',
    '/api/v1/miniprogram/project-notes/projects/project-one/media',
  ]);
  assert.equal(calls[3].options.data.event_id, 'stable-open-event');
  assert.equal(calls[3].options.data.version_id, 'displayed-version');
  assert.equal(calls[4].kind, 'download');
  assert.equal(calls[5].kind, 'download');
  assert.equal(calls[6].kind, 'upload');
  assert.equal(calls[5].options.formData, undefined);
  assert.equal(Object.keys(calls[6].options.formData || {}).length, 0);
  assert.equal(calls[7].options.formData.original_name, '聊天记录里的方案.pdf');
  assert.doesNotMatch(calls[4].options.url, /[?&](?:token|authorization)=/i);
});

test('shared video playback helper requests a signed streaming URL without downloading the file', async () => {
  const { api, calls } = loadAPI({ request(options) { calls.push({ kind: 'request', options }); options.success({ statusCode: 200, data: { code: 0, data: { url: '/api/v1/shared-video/ticket?sig=short', expires_at: '2026-11-11T09:00:00Z' } } }); } });
  const playback = await api.getSharedProjectNoteMediaPlayback('opaque-private-token', 'video-0001');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].kind, 'request');
  assert.equal(calls[0].options.method, 'POST');
  assert.equal(calls[0].options.header.signedPath, '/api/v1/miniprogram/project-notes/shared/opaque-private-token/media/video-0001/playback');
  assert.equal(playback.url, 'https://api.jiadilingguang.com/api/v1/shared-video/ticket?sig=short');
});

test('fixed-version and Word downloads sign their exact private routes without query credentials', async () => {
  const { api, calls } = loadAPI();
  await api.getProjectNoteVersion('project-one', 'version-one');
  await api.downloadProjectNoteMedia('project-one', 'asset-one');
  await api.downloadProjectNoteWord('project-one', 'version-one');
  await api.downloadSharedProjectNoteWord('private-share-one');
  assert.deepEqual(calls.map(call => call.options.header.signedPath), [
    '/api/v1/miniprogram/project-notes/projects/project-one/versions/version-one',
    '/api/v1/miniprogram/project-notes/projects/project-one/media/asset-one',
    '/api/v1/miniprogram/project-notes/projects/project-one/versions/version-one/export.docx',
    '/api/v1/miniprogram/project-notes/shared/private-share-one/export.docx',
  ]);
  for (const call of calls) assert.doesNotMatch(call.options.url, /[?&](?:token|authorization)=/i);
  assert.equal(calls[2].options.timeout, 30000);
  assert.equal(calls[3].options.timeout, 30000);
});

test('full note media downloads wait longer than thumbnails and preview variants', async () => {
  const { api, calls } = loadAPI();
  await api.downloadProjectNoteMedia('project-one', 'document-one');
  await api.downloadProjectNoteMedia('project-one', 'image-one', 'thumb');
  await api.downloadProjectNoteMedia('project-one', 'image-one', 'preview');
  await api.downloadSharedProjectNoteMedia('private-share-one', 'document-one', null, '', undefined);
  await api.downloadSharedProjectNoteMedia('private-share-one', 'image-one', null, '', 'preview');
  await api.downloadProjectNoteMedia('project-one', 'image-one', undefined, 60000);
  assert.deepEqual(calls.map(call => call.options.timeout), [120000, 15000, 15000, 120000, 15000, 60000], '调用方可以指定更短的超时');
});

test('download failures say whether they timed out so callers can tell weak networks from real errors', async () => {
  const { api } = loadAPI({ downloadFile(options) { options.fail({ errMsg: 'downloadFile:fail timeout' }); } });
  await assert.rejects(api.downloadProjectNoteMedia('project-one', 'image-one', 'preview'), error => error.message === '固定版本素材加载失败' && error.timedOut === true);
  await assert.rejects(api.downloadSharedProjectNoteMedia('private-share-one', 'image-one', null, '', 'preview'), error => error.message === '私有附件加载失败' && error.timedOut === true);
  const other = loadAPI({ downloadFile(options) { options.fail({ errMsg: 'downloadFile:fail interrupted' }); } });
  await assert.rejects(other.api.downloadProjectNoteMedia('project-one', 'image-one', 'preview'), error => error.timedOut === false && error.networkError === true);
});

test('project member media downloads wait longer for full files than for previews', async () => {
  const calls = [], module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/project-member-api.js'), 'utf8'), {
    module, exports: module.exports, Promise, Error, Object, String,
    require(id) { assert.equal(id, './phase3-api'); return { ORIGIN: 'https://api.example.test', authHeaders: () => ({}) }; },
    wx: { downloadFile(options) { calls.push(options); options.success({ statusCode: 200, tempFilePath: '/tmp/member-media' }); } },
  });
  await module.exports.download('project-one', 'version-one', 'document-one');
  await module.exports.download('project-one', 'version-one', 'image-one', 'preview');
  assert.deepEqual(calls.map(call => call.timeout), [120000, 15000]);
});

test('private pages are registered and explicitly excluded from public tracking', () => {
  const app = JSON.parse(fs.readFileSync(path.join(root, 'app.json'), 'utf8'));
  const routes = require(path.join(root, 'utils/tracking/routes.js'));
  for (const name of ['projectnotes', 'projectnoteview']) {
    assert.ok(app.subPackages.some(pack => pack.root === `pages/${name}` && pack.pages.includes(name)));
    assert.equal(routes.policy(`pages/${name}/${name}`).collect, false);
    assert.equal(routes.policy(`pages/${name}/${name}`).exclusionReason, 'private-project-notes');
  }
});

test('shared note clears protected content when account changes before response returns', async () => {
  let token = 'account-one';
  let resolveRead;
  const read = new Promise(resolve => { resolveRead = resolve; });
  const page = pageHarness('projectnoteview', { getSharedProjectNote: () => read }, { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '' });
  page.onLoad({ pns: 'opaque-private-token' });
  const pending = page.loadShared();
  token = 'account-two';
  resolveRead({ project: { project_id: 'project-one', name: '张宅' }, share: { share_id: 'share-one' }, version: { version_id: 'version-one', title: '私密标题', body_format: 'article_v2', body: '{"schema":1,"blocks":[{"kind":"paragraph","text":"私密正文"}]}', media: [] } });
  await pending;
  assert.equal(page.data.view, null);
  assert.equal(page.data.articleBlocks.length, 0);
});

test('designer account guard clears every protected form and ownership field', () => {
  const page = pageHarness('projectnotes', {});
  Object.assign(page.data, { projects: [{ project_id: 'private-project' }], owners: ['owner-a'], ownerChoices: [{ owner_id: 'owner-a', display_name: '设计师' }], ownerID: 'owner-a', projectName: '张宅', crmID: 'crm-secret', noteTitle: '私密标题', noteBody: '私密草稿', joinRequests: [{ request_id: 'request-one' }], memberInvitations: [{ invitation_id: 'invitation-one' }], memberInvitation: { invitation_id: 'invitation-one' }, memberInvitationPath: '/private', memberRows: [{ actor_id: 101 }], memberKeyword: '张女士', memberCursor: 'private-cursor', feedbackID: 'feedback-secret', feedbackReply: '已处理', noteMedia: [{ media_id: 'private-media' }] });
  page.clearProtected();
  assert.equal(page.data.projects.length, 0);
  assert.equal(page.data.owners.length, 0);
  assert.equal(page.data.ownerChoices.length, 0);
  assert.equal(page.data.ownerID, '');
  assert.equal(page.data.projectName, '');
  assert.equal(page.data.crmID, '');
  assert.equal(page.data.noteTitle, '');
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.joinRequests.length, 0);
  assert.equal(page.data.memberInvitations.length, 0);
  assert.equal(page.data.memberInvitation, null);
  assert.equal(page.data.memberInvitationPath, '');
  assert.equal(page.data.memberRows.length, 0);
  assert.equal(page.data.memberKeyword, '');
  assert.equal(page.data.memberCursor, '');
  assert.equal(page.data.feedbackReply, '');
  assert.equal(page.data.feedbackID, '');
  assert.equal(page.data.noteMedia.length, 0);
});

test('member view reloads active invitations and can revoke one after page refresh', async () => {
  const revoked = [];
  const page = pageHarness('projectnotes', {
    listProjectJoinRequests: async () => ({ items: [] }),
    listProjectInvitations: async () => ({ items: [{ invitation_id: 'invitation-one', status: 'active', expires_at: '2026-11-01T08:00:00Z' }] }),
    revokeProjectInvitation: async (_project, invitation) => { revoked.push(invitation); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'members' });
  await page.loadJoinRequests();
  assert.equal(page.data.memberInvitations.length, 1);
  assert.match(page.data.memberInvitations[0].expiryLabel, /^\u6709\u6548\u81f3 /);
  assert.equal(page.data.memberInvitation, null);
  await page.revokeProjectInvitation({ currentTarget: { dataset: { id: 'invitation-one' } } });
  assert.deepEqual(revoked, ['invitation-one']);
  assert.equal(page.data.memberInvitations.length, 0);
});

test('project workspace uses in-page navigation and keeps native back for the project list', async () => {
  let nativeBacks = 0;
  const page = pageHarness('projectnotes', {}, { navigateBack: () => { nativeBacks++; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅' }, notes: [], versions: [], feedbacks: [] });
  assert.equal(page.data.pageView, 'detail');

  await startGalleryNote(page);
  assert.equal(page.data.pageView, 'editor');
  await page.handleBack();
  assert.equal(page.data.pageView, 'detail');
  await page.handleBack();
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.selectedProject, null);
  await page.handleBack();
  assert.equal(nativeBacks, 1);
});

test('new notes pick a type first: the sheet stays on the project detail until a type is chosen', async () => {
  let modals = 0;
  const page = pageHarness('projectnotes', {}, { showModal: () => { modals += 1; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅' }, notes: [], versions: [], feedbacks: [] });
  await page.startNewNote();
  assert.equal(page.data.noteCreateSheetOpen, true);
  assert.equal(page.data.pageView, 'detail', '打开面板时还在项目详情');
  assert.equal(modals, 0, '只打开面板，不问是否放弃修改');
  page.closeCreateNoteSheet();
  assert.equal(page.data.noteCreateSheetOpen, false);
  assert.equal(page.data.pageView, 'detail', '取消后留在项目详情');
  await page.startNewNote();
  await page.createNoteWithKind({ currentTarget: { dataset: { kind: 'gallery' } } });
  assert.equal(page.data.noteCreateSheetOpen, false);
  assert.equal(page.data.pageView, 'editor');
  assert.equal(page.data.noteLayout, 'gallery');
  assert.equal(page.data.navigationTitle, '图文笔记');
  page.onHide();
  await page.startNewNote();
  page.onHide();
  assert.equal(page.data.noteCreateSheetOpen, false, '切后台时收起面板');
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /wx:if="\{\{noteCreateSheetOpen\}\}"/);
  assert.match(template, /data-kind="gallery" bindtap="createNoteWithKind"/);
  assert.match(template, /bindtap="closeCreateNoteSheet"/);
});

// 图文笔记编辑器：图片条、文件区、标题说明。上传按先后返回 upload-1、upload-2……
function galleryNotePage(api = {}, wxOverrides = {}) {
  let uploads = 0;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (_project, _path, name) => /\.pdf$/i.test(String(name || ''))
      ? { media_id: 'upload-' + ++uploads, kind: 'document', title: name, mime: 'application/pdf' }
      : { media_id: 'upload-' + ++uploads, kind: 'image' },
    ...api,
  }, wxOverrides);
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, notes: [], versions: [] });
  return startGalleryNote(page).then(() => page);
}
const galleryTouch = (clientX, clientY = 130) => ({ identifier: 7, clientX, clientY });
const plain = value => JSON.parse(JSON.stringify(value));
const uploadedImages = count => Array.from({ length: count }, (_, index) => ({ tempFilePath: `/tmp/${index + 1}.jpg`, fileType: 'image' }));
const uploadedFile = { path: '/tmp/清单.pdf', name: '清单.pdf', size: 1024 };

test('gallery notes list uploaded images in the strip and keep files out of it', async () => {
  const page = await galleryNotePage();
  await page.uploadNoteMedia([...uploadedImages(2), uploadedFile]);
  assert.deepEqual(plain(noteLayout.galleryImages(page.data.noteMedia).map(item => item.media_id)), ['upload-1', 'upload-2']);
  assert.deepEqual(plain(noteLayout.layoutFiles(page.data.noteMedia).map(item => item.media_id)), ['upload-3']);
  assert.deepEqual(plain(page.data.noteBlocks), [], '新布局不走块编辑');
  assert.equal(page.data.noteStructuredEdited, false);
  assert.equal(page.data.noteBody, '', '上传不改说明文字');
});

test('dragging a thumbnail reorders the strip and the saved media order follows', async () => {
  const page = await galleryNotePage({}, { createSelectorQuery: () => {
    const chain = () => { const self = {}; self.fields = () => self; self.boundingClientRect = () => self; return self; };
    return { select: chain, selectAll: chain, exec: callback => callback([
      { left: 10, right: 365, top: 100, bottom: 180, width: 355, scrollLeft: 0 }, { width: 300 },
      [{ left: 10, width: 79 }, { left: 94, width: 79 }, { left: 178, width: 79 }],
    ]) };
  } });
  await page.uploadNoteMedia([...uploadedImages(3), uploadedFile]);
  page.startGalleryTouch();
  page.beginGalleryDrag({ currentTarget: { dataset: { mediaId: 'upload-1' } }, touches: [galleryTouch(30)], changedTouches: [galleryTouch(30)] });
  page.moveGalleryDrag({ touches: [galleryTouch(198)] });
  page.finishGalleryDrag({ changedTouches: [galleryTouch(198)] });
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['upload-2', 'upload-3', 'upload-1', 'upload-4'], '图片之间换位，文件留在原位');
  const draft = page.noteDraft();
  assert.deepEqual(Array.from(draft.media_ids), ['upload-2', 'upload-3', 'upload-1', 'upload-4']);
  assert.equal(draft.cover_media_id, 'upload-2', '封面是第一张图');
  assert.equal(page.data.noteDirty, true);
});

test('an image caption goes into the saved image block and removing an image follows the strip', async () => {
  let sheet;
  const page = await galleryNotePage({}, { showActionSheet: options => { sheet = options; } });
  await page.uploadNoteMedia(uploadedImages(2));
  page.openNoteImageActions({ currentTarget: { dataset: { mediaId: 'upload-2' } } });
  assert.deepEqual(plain(sheet.itemList), ['写图片说明', '删除这张图']);
  sheet.success({ tapIndex: 0 });
  assert.equal(page.data.noteImageCaptionID, 'upload-2');
  page.setNoteImageCaption({ currentTarget: { dataset: { id: 'upload-2' } }, detail: { value: '南立面' } });
  page.closeNoteImageCaption();
  assert.equal(page.data.noteImageCaptionID, '');
  page.setNoteTitle({ detail: { value: '标题' } });
  page.setNoteBody({ detail: { value: '说明' } });
  assert.equal(JSON.parse(page.noteDraft().body).blocks[1].caption, '南立面');

  page.openNoteImageActions({ currentTarget: { dataset: { mediaId: 'upload-2' } } });
  sheet.success({ tapIndex: 1 });
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['upload-1'], '删除的是点「⋯」的那一张');

  page.openNoteImageActions({ currentTarget: { dataset: { mediaId: 'upload-1' } } });
  sheet.success({ tapIndex: 0 });
  assert.equal(page.data.noteImageCaptionID, 'upload-1', '正在写说明的图片');
  page.openNoteImageActions({ currentTarget: { dataset: { mediaId: 'upload-1' } } });
  sheet.success({ tapIndex: 1 });
  assert.equal(page.data.noteImageCaptionID, '', '这张图被删后收起输入行');
  assert.equal(page.data.noteDirty, true);
});

test('a gallery note saves as the content editor document: images first with captions, description last', async () => {
  const page = await galleryNotePage();
  await page.uploadNoteMedia([...uploadedImages(2), uploadedFile]);
  page.setNoteTitle({ detail: { value: '一层平面方案说明' } });
  page.setNoteBody({ detail: { value: ' 一层说明 ' } });
  page.setNoteImageCaption({ currentTarget: { dataset: { id: 'upload-2' } }, detail: { value: '南立面' } });
  const draft = page.noteDraft();
  assert.equal(draft.title, '一层平面方案说明');
  assert.equal(draft.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(draft.body), { schema: 1, presentation: 'gallery', blocks: [
    { kind: 'image', media_id: 'upload-1', caption: '' },
    { kind: 'image', media_id: 'upload-2', caption: '南立面' },
    { kind: 'paragraph', text: '一层说明' },
  ] }, '文件不进正文，说明去掉首尾空白');
  assert.equal(draft.cover_media_id, 'upload-1');
  assert.deepEqual(Array.from(draft.media_ids), ['upload-1', 'upload-2', 'upload-3']);
});

test('saving a gallery note keeps the description as editable text instead of the JSON body', async () => {
  let payload;
  const page = await galleryNotePage({
    createProjectNote: async (_project, input) => { payload = input; return { ...input, project_id: 'project-one', note_id: 'saved-note', revision: 1 }; },
    getProjectNote: async () => ({ ...payload, project_id: 'project-one', note_id: 'saved-note', revision: 1 }),
  });
  await page.uploadNoteMedia(uploadedImages(2));
  page.setNoteTitle({ detail: { value: '标题' } });
  page.setNoteBody({ detail: { value: '一层说明' } });
  await page.createProjectNote();
  assert.equal(payload.body_format, 'article_v2');
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(page.data.noteLayout, 'gallery');
  assert.equal(page.data.navigationTitle, '图文笔记');
  assert.equal(page.data.noteBody, '一层说明');
  assert.equal(page.data.noteStructuredEdited, false);
  assert.deepEqual(plain(page.data.noteBlocks), []);
  assert.equal(page.data.noteDirty, false);
  assert.equal(page.data.noteSendBlocked, '');
});

test('a gallery note saves as plain text until it has a picture, and reopens in the gallery layout', async () => {
  let payload;
  const page = await galleryNotePage({
    createProjectNote: async (_project, input) => { payload = input; return { ...input, project_id: 'project-one', note_id: 'saved-note', revision: 1 }; },
    getProjectNote: async () => ({ ...payload, project_id: 'project-one', note_id: 'saved-note', revision: 1 }),
  });
  await page.uploadNoteMedia([uploadedFile]);
  page.setNoteTitle({ detail: { value: '标题' } });
  page.setNoteBody({ detail: { value: '一层说明' } });
  await page.createProjectNote();
  // 服务端不接受没有图片的「图文」排版正文，所以这时存纯文字。
  assert.equal(payload.body_format, 'plain');
  assert.equal(payload.body, '一层说明');
  assert.equal(payload.cover_media_id, '');
  assert.deepEqual(Array.from(payload.media_ids), ['upload-1'], '文件照常是附件');
  assert.equal(page.data.note.note_id, 'saved-note');
  assert.equal(page.data.noteLayout, 'gallery', '保存后仍在图文布局里');
  assert.equal(page.data.noteBody, '一层说明');
  assert.equal(page.data.noteDirty, false);
  assert.equal(page.data.noteSendBlocked, '至少加 1 张图才能发送');

  // 重新打开这篇纯文字笔记：仍是图文布局；加了第一张图再保存就转成排版正文。
  const reopened = pageHarness('projectnotes', {});
  reopened._visible = true; reopened._token = 'session-token'; reopened._epoch = 1;
  reopened.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'saved-note', title: '标题', body: '一层说明', body_format: 'plain', revision: 1, media_ids: ['file-1'], media: [{ media_id: 'file-1', kind: 'document', title: '清单.pdf' }] },
  ] }, '', null, null, 'editor');
  assert.equal(reopened.data.noteLayout, 'gallery');
  assert.equal(reopened.data.noteBody, '一层说明');
  assert.equal(reopened.data.noteSendBlocked, '至少加 1 张图才能发送', '一打开就说明还缺什么，不用点发送才知道');
  // 加了第一张图再保存，就转成排版正文。
  reopened.setData({ noteMedia: [...reopened.data.noteMedia, { media_id: 'pic-1', kind: 'image' }] });
  const saved = reopened.noteDraft();
  assert.equal(saved.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(saved.body).blocks.map(block => block.kind), ['image', 'paragraph']);
  assert.equal(reopened.noteLayoutPatch(reopened.data.noteMedia).noteSendBlocked, '', '有标题、说明和一张图就能发送');
});

test('a video note without its video saves as an unfinished draft and reopens in the video layout', async () => {
  let payload;
  const page = await videoNotePage({
    createProjectNote: async (_project, input) => { payload = input; return { ...input, project_id: 'project-one', note_id: 'saved-note', revision: 1 }; },
    getProjectNote: async () => ({ ...payload, project_id: 'project-one', note_id: 'saved-note', revision: 1 }),
  });
  page.setNoteTitle({ detail: { value: '二层空间漫游' } });
  page.setNoteBody({ detail: { value: '跟随镜头从二层过道进入主卧' } });
  await page.createProjectNote();
  // 没有视频时服务端只接受「未完成草稿」这一种视频正文。
  assert.equal(payload.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(payload.body), { schema: 1, presentation: 'video', blocks: [{ kind: 'paragraph', text: '跟随镜头从二层过道进入主卧' }], draft_only: true });
  assert.equal(page.data.noteLayout, 'video', '保存后仍在视频布局里');
  assert.equal(page.data.noteSendBlocked, '加 1 个视频才能发送');

  const reopened = pageHarness('projectnotes', {});
  reopened._visible = true; reopened._token = 'session-token'; reopened._epoch = 1;
  reopened.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'saved-note', title: '二层空间漫游', body: payload.body, body_format: 'article_v2', revision: 1, media_ids: [] },
  ] }, '', null, null, 'editor');
  assert.equal(reopened.data.noteLayout, 'video', '重新打开还是视频布局，可以接着补视频');
  assert.equal(reopened.data.navigationTitle, '视频笔记');
  assert.equal(reopened.data.noteBody, '跟随镜头从二层过道进入主卧');
  assert.equal(reopened.data.noteSendBlocked, '加 1 个视频才能发送');
});

test('a plain note with pictures opens in the gallery layout with its text as the description', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'plain-note', title: '旧笔记', body: '旧说明', body_format: 'plain', revision: 1, cover_media_id: 'old-image', media_ids: ['old-image'], media: [{ media_id: 'old-image', kind: 'image', local_path: '/tmp/old.jpg' }] },
  ] }, '', null, null, 'editor');
  assert.equal(page.data.noteLayout, 'gallery');
  assert.equal(page.data.navigationTitle, '图文笔记');
  assert.equal(page.data.noteBody, '旧说明');
  assert.equal(page.data.bodyReadOnly, false);
  assert.equal(page.hasUnsavedChanges(), false, '只打开不产生修改');
  const draft = page.noteDraft();
  assert.equal(draft.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(draft.body).blocks, [{ kind: 'image', media_id: 'old-image', caption: '' }, { kind: 'paragraph', text: '旧说明' }]);
});

test('a note saved in the new format reopens with its captions and paragraph text restored', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [
    { kind: 'image', media_id: 'b', caption: '南立面' }, { kind: 'image', media_id: 'a', caption: '' }, { kind: 'paragraph', text: '说明' },
  ] });
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'saved-note', title: '图文', body, body_format: 'article_v2', revision: 1, cover_media_id: 'b', media_ids: ['b', 'a', 'd'], media: [{ media_id: 'a', kind: 'image' }, { media_id: 'b', kind: 'image' }, { media_id: 'd', kind: 'document', title: '清单.pdf' }] },
  ] }, '', null, null, 'editor');
  assert.equal(page.data.noteLayout, 'gallery');
  assert.equal(page.data.noteBody, '说明');
  assert.deepEqual(plain(page.data.noteMedia.map(item => [item.media_id, item.caption || ''])), [['b', '南立面'], ['a', ''], ['d', '']]);
  assert.deepEqual(JSON.parse(page.noteDraft().body), JSON.parse(body), '不改动的保存请求与已存正文一致');
  assert.equal(page.hasUnsavedChanges(), false);
});

test('notes laid out as an article stay on the original editor', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = JSON.stringify({ schema: 1, presentation: 'article', blocks: [{ kind: 'heading', level: 2, text: '小标题' }, { kind: 'paragraph', text: '正文' }] });
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'article-note', title: '文章', body, body_format: 'article_v2', revision: 1, media_ids: [] },
  ] }, '', null, null, 'editor');
  assert.equal(page.data.noteLayout, 'legacy');
  assert.equal(page.data.navigationTitle, '项目笔记');
  assert.equal(page.data.noteBody, body);
  assert.equal(page.data.bodyReadOnly, false);
  assert.equal(page.data.noteBlocks[0].kind, 'heading');
});

test('gallery notes say what is missing before they can be sent and never prepare a send meanwhile', async () => {
  let sends = 0;
  const page = await galleryNotePage({ createProjectNote: async () => { sends += 1; }, freezeProjectNoteVersion: async () => { sends += 1; } });
  assert.equal(page.data.noteSendBlocked, '写个标题才能发送');
  page.setNoteTitle({ detail: { value: '标题' } });
  assert.equal(page.data.noteSendBlocked, '写点说明才能发送');
  page.setNoteBody({ detail: { value: '说明' } });
  assert.equal(page.data.noteSendBlocked, '至少加 1 张图才能发送');
  await page.uploadNoteMedia([uploadedFile]);
  assert.equal(page.data.noteSendBlocked, '至少加 1 张图才能发送', '文件不算图');
  await page.prepareProjectNoteSend();
  assert.equal(sends, 0);
  await page.uploadNoteMedia(uploadedImages(1));
  assert.equal(page.data.noteSendBlocked, '');
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'upload-2' } } });
  assert.equal(page.data.noteSendBlocked, '至少加 1 张图才能发送', '删掉唯一的图后重新拦截');
});

test('gallery notes refuse videos before any upload request', async () => {
  const uploads = [];
  const page = await galleryNotePage({ uploadProjectNoteMedia: async (...args) => { uploads.push(args); return { media_id: 'v', kind: 'video' }; } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.mp4', fileType: 'video' }]);
  assert.deepEqual(uploads, []);
  assert.match(page.data.error, /图文笔记只收图片/);
  assert.deepEqual(plain(page.data.noteMedia), []);
});

test('the strip add button offers only image sources and limits the album to pictures', async () => {
  const choices = [], albumTypes = [];
  const page = await galleryNotePage({}, {
    showActionSheet: options => { choices.push(options.itemList); options.success({ tapIndex: 0 }); },
    chooseMedia: options => { albumTypes.push(options.mediaType); options.success({ tempFiles: [{ tempFilePath: '/tmp/picked.jpg', fileType: 'image', size: 10 }] }); },
  });
  page.chooseNoteImages();
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(plain(choices), [['拍摄或相册', '微信聊天图片']]);
  assert.deepEqual(plain(albumTypes), [['image']]);
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['upload-1']);
});

test('AI help stays available for notes saved in the new format', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [{ kind: 'image', media_id: 'm' }, { kind: 'paragraph', text: '说明' }] });
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'n', title: '图文', body, body_format: 'article_v2', cover_media_id: 'm', media_ids: ['m'], media: [{ media_id: 'm', kind: 'image' }], revision: 1 },
  ] }, '', null, null, 'editor');
  page.openNoteAIWriting();
  assert.equal(page.data.aiPanelOpen, true);
  assert.equal(page.noteAIPanelValid(), true);
});

test('AI help in the gallery layout writes the description, and discarding edits brings the missing-piece hint back', async () => {
  const page = await galleryNotePage({}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page.setNoteTitle({ detail: { value: '标题' } });
  page.rememberLoadedForms();
  assert.equal(page.data.noteSendBlocked, '写点说明才能发送');
  page.setNoteBody({ detail: { value: '手写说明' } });
  assert.equal(page.data.noteSendBlocked, '至少加 1 张图才能发送');
  page.restoreLoadedForms();
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.noteSendBlocked, '写点说明才能发送', '放弃修改后缺项提示跟着回来');

  page.openNoteAIWriting();
  page.setData({ aiPanelText: 'AI 写的说明' });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, 'AI 写的说明');
  assert.equal(page.data.noteSendBlocked, '至少加 1 张图才能发送', '有了说明之后只剩缺图');
  assert.deepEqual(plain(page.data.noteBlocks), [], 'AI 结果只进说明，不进块编辑');
  // 还没有图片：保存时是纯文字，说明原样进去。
  assert.equal(page.noteDraft().body_format, 'plain');
  assert.equal(page.noteDraft().body, 'AI 写的说明');
});

test('the reader page shows a gallery note as a swipeable gallery with captions, then the description and the files', async () => {
  const body = JSON.stringify({ schema: 1, presentation: 'gallery', blocks: [
    { kind: 'image', media_id: 'b', caption: '南立面' }, { kind: 'image', media_id: 'a', caption: '' }, { kind: 'paragraph', text: '一层说明' },
  ] });
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => ({
      project: { project_id: 'project-one', name: '张宅', confirmer_id: 101 }, share: { share_id: 'share-one' }, can_confirm: false,
      version: { version_id: 'version-one', title: '图文方案', body_format: 'article_v2', body, cover: { media_id: 'b', kind: 'image' },
        media: [{ media_id: 'b', kind: 'image' }, { media_id: 'a', kind: 'image' }, { media_id: 'd', kind: 'document', title: '清单.pdf' }] },
    }),
    downloadSharedProjectNoteMedia: async (_token, mediaID) => '/tmp/' + mediaID + '.jpg',
    openSharedProjectNote: async () => ({}),
  });
  page.onLoad({ pns: 'opaque-private-token' });
  await page.loadShared();
  const blocks = page.data.articleBlocks;
  assert.equal(blocks[0].kind, 'gallery');
  assert.deepEqual(plain(blocks[0].items.map(item => [item.media_id, item.caption])), [['b', '南立面'], ['a', '']], '图片说明跟着图进图集');
  assert.equal(blocks[0].hasCaptions, true);
  assert.equal(blocks[0].items[0].local_path, '/tmp/b.jpg');
  assert.equal(blocks[1].kind, 'paragraph');
  assert.equal(blocks[1].text, '一层说明');
  assert.deepEqual(plain(page.data.attachments.map(item => item.media_id)), ['d'], '文件是附件，不进图集');
});

// 视频笔记编辑器。上传按先后返回 video-N、cover-N，按文件是不是 MP4 区分视频和图片。
function videoNotePage(api = {}, wxOverrides = {}) {
  let videos = 0, covers = 0;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (_project, path) => (/\.mp4$/i.test(String(path || ''))
      ? { media_id: 'video-' + ++videos, kind: 'video' }
      : { media_id: 'cover-' + ++covers, kind: 'image' }),
    ...api,
  }, wxOverrides);
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, notes: [], versions: [] });
  return page.createNoteWithKind({ currentTarget: { dataset: { kind: 'video' } } }).then(() => page);
}
const videoFile = name => ({ tempFilePath: '/tmp/' + name + '.mp4', fileType: 'video' });
const settle = () => new Promise(resolve => setTimeout(resolve, 0));

test('a new video note opens the video layout and the type sheet offers it', async () => {
  const page = await videoNotePage();
  assert.equal(page.data.noteLayout, 'video');
  assert.equal(page.data.navigationTitle, '视频笔记');
  assert.equal(page.data.noteSendBlocked, '写个标题才能发送');
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /data-kind="video" bindtap="createNoteWithKind"/);
  assert.match(template, /bindtap="chooseNoteVideo"/);
  assert.match(template, /catchtap="chooseNoteVideoCover"/, '封面按钮不把点击传给视频卡');
});

test('the video card holds one video, and a second video asks before replacing it', async () => {
  let modal, uploads = 0;
  const page = await videoNotePage({ uploadProjectNoteMedia: async () => { uploads++; return { media_id: 'video-' + uploads, kind: 'video' }; } }, { showModal: options => { modal = options; } });
  await page.uploadNoteMedia([videoFile('a')]);
  assert.equal(noteLayout.layoutVideo(page.data.noteMedia).media_id, 'video-1');
  assert.equal(page.data.noteSendBlocked, '写个标题才能发送');
  page.setNoteTitle({ detail: { value: '二层空间漫游' } });
  assert.equal(page.data.noteSendBlocked, '写点说明才能发送');
  page.setNoteBody({ detail: { value: '跟随镜头从二层过道进入主卧' } });
  assert.equal(page.data.noteSendBlocked, '', '有视频、有标题、有说明才能发送');
  const pending = page.uploadNoteMedia([videoFile('b')]);
  await settle();
  assert.equal(modal.title, '替换当前视频？');
  assert.equal(uploads, 1, '确认之前不上传');
  modal.success({ confirm: false });
  await pending;
  assert.equal(noteLayout.layoutVideo(page.data.noteMedia).media_id, 'video-1', '取消替换保留原视频');
  assert.equal(page.data.busy, false);
  const replacing = page.uploadNoteMedia([videoFile('c')]);
  await settle();
  modal.success({ confirm: true });
  await replacing;
  assert.equal(noteLayout.layoutVideo(page.data.noteMedia).media_id, 'video-2');
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-2'], '被替换的视频不留在素材里');
});

test('replacing a video keeps the old video and its cover when the new upload fails', async () => {
  let modal, uploads = 0;
  const page = await videoNotePage({
    uploadProjectNoteMedia: async (_project, path) => {
      if (/broken/.test(String(path))) throw Object.assign(new Error('网络中断'), { networkError: true });
      uploads += 1;
      return /\.mp4$/i.test(String(path)) ? { media_id: 'video-' + uploads, kind: 'video' } : { media_id: 'cover-' + uploads, kind: 'image' };
    },
  }, {
    showModal: options => { modal = options; },
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/cover.jpg', fileType: 'image', size: 10 }] }),
  });
  await page.uploadNoteMedia([videoFile('a')]);
  page.chooseNoteVideoCover();
  await settle();
  const replacing = page.uploadNoteMedia([{ tempFilePath: '/tmp/broken.mp4', fileType: 'video', size: 10 }]);
  await settle();
  modal.success({ confirm: true });
  await replacing;
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-1', 'cover-2'], '新视频没传上来时，原视频和封面都还在');
  assert.equal(page.data.busy, false);
  assert.match(page.data.mediaFailureSummary, /broken/);
  const retry = page.uploadNoteMedia([videoFile('c')]);
  await settle();
  modal.success({ confirm: true });
  await retry;
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-3'], '新视频传成功后才换掉旧视频和封面');
});

test('a video replacement confirmed after the account changed is not uploaded', async () => {
  let modal, token = 'session-token', uploads = 0;
  const page = await videoNotePage({ uploadProjectNoteMedia: async () => { uploads += 1; return { media_id: 'video-' + uploads, kind: 'video' }; } }, {
    showModal: options => { modal = options; },
    getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '',
  });
  await page.uploadNoteMedia([videoFile('a')]);
  const replacing = page.uploadNoteMedia([videoFile('b')]);
  await settle();
  token = 'another-account';
  modal.success({ confirm: true });
  await replacing;
  assert.equal(uploads, 1, '换了账号就不再上传');
  assert.equal(page.data.busy, false);
});

test('replacing the video is not counted against the media limit', async () => {
  const files = Array.from({ length: 49 }, (_, index) => ({ media_id: 'file-' + index, kind: 'document' }));
  const page = await videoNotePage({}, { showModal: options => options.success({ confirm: true }) });
  page.setData({ noteMedia: [{ media_id: 'old-video', kind: 'video' }, ...files] });
  await page.uploadNoteMedia([videoFile('b')]);
  assert.equal(noteLayout.layoutVideo(page.data.noteMedia).media_id, 'video-1');
  assert.equal(page.data.noteMedia.length, 50, '换掉旧视频后仍是 50 项，没有超限');
  assert.equal(page.data.error, '');
});

test('the cover picker takes one picture and refuses an oversized one before uploading', async () => {
  const picks = [], uploads = [];
  const page = await videoNotePage({ uploadProjectNoteMedia: async (...args) => { uploads.push(args); return { media_id: 'cover-1', kind: 'image' }; } }, {
    chooseMedia: options => { picks.push(options); options.success({ tempFiles: [{ tempFilePath: '/tmp/big.jpg', fileType: 'image', size: 21 * 1024 * 1024 }] }); },
  });
  page.chooseNoteVideoCover();
  await settle();
  assert.deepEqual(uploads, [], '超过 20MB 的封面不发上传请求');
  assert.match(page.data.error, /图片不能超过 20(\.0)? MB/);
  assert.equal(picks[0].count, 1, '封面只选一张');
  assert.equal(page.data.busy, false);
});

test('the video cannot be removed while its cover is uploading', async () => {
  let finish;
  const page = await videoNotePage({ uploadProjectNoteMedia: (_project, path) => (/\.mp4$/.test(path) ? Promise.resolve({ media_id: 'video-1', kind: 'video' }) : new Promise(resolve => { finish = resolve; })) }, {
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/cover.jpg', fileType: 'image', size: 10 }] }),
  });
  await page.uploadNoteMedia([videoFile('a')]);
  page.chooseNoteVideoCover();
  await settle();
  assert.equal(page.data.busy, true);
  page.removeNoteVideo();
  assert.equal(noteLayout.layoutVideo(page.data.noteMedia).media_id, 'video-1', '封面上传途中不移除视频，避免留下有封面没视频的状态');
  finish({ media_id: 'cover-1', kind: 'image' });
  await settle();
  page.removeNoteVideo();
  assert.deepEqual(plain(page.data.noteMedia), []);
});

test('a video uploaded in the background does not add a second video to the note', async () => {
  const page = await videoNotePage();
  await page.uploadNoteMedia([videoFile('a')]);
  page._noteMediaPending = { [page.mediaFailureOwnerKey()]: [{ media_id: 'video-9', kind: 'video' }, { media_id: 'video-8', kind: 'video' }] };
  page.acceptPendingMedia();
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-1'], '视频笔记只放 1 个视频');
});

test('a video cover becomes the note cover, stays out of the content, and leaves together with the video', async () => {
  const page = await videoNotePage({}, {
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/cover.jpg', fileType: 'image', size: 10 }] }),
  });
  await page.uploadNoteMedia([videoFile('a')]);
  page.chooseNoteVideoCover();
  await settle();
  assert.deepEqual(plain(page.data.noteMedia.map(item => [item.media_id, item.note_role || ''])), [['video-1', ''], ['cover-1', 'cover']]);
  page.setNoteTitle({ detail: { value: '标题' } });
  page.setNoteBody({ detail: { value: '说明' } });
  const draft = page.noteDraft();
  assert.equal(draft.cover_media_id, 'cover-1');
  assert.deepEqual(Array.from(draft.media_ids), ['video-1', 'cover-1'], '封面排在最后');
  assert.deepEqual(JSON.parse(draft.body), { schema: 1, presentation: 'video', blocks: [{ kind: 'video', media_id: 'video-1', caption: '' }, { kind: 'paragraph', text: '说明' }] }, '封面不进正文');
  assert.equal(page.data.noteDirty, true);

  page.chooseNoteVideoCover();
  await settle();
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-1', 'cover-2'], '换封面只保留一张');
  page.removeNoteVideo();
  assert.deepEqual(plain(page.data.noteMedia), []);
  assert.equal(page.data.noteSendBlocked, '加 1 个视频才能发送');
});

test('a failed cover upload reports the reason and releases the editor', async () => {
  const page = await videoNotePage({ uploadProjectNoteMedia: async () => { throw Object.assign(new Error('素材过大'), { statusCode: 413 }); } }, {
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/cover.jpg', fileType: 'image', size: 10 }] }),
  });
  page.chooseNoteVideoCover();
  await settle();
  assert.equal(page.data.busy, false);
  assert.match(page.data.error, /封面上传失败：素材过大/);
  assert.deepEqual(plain(page.data.noteMedia), []);
});

test('a cover upload that finishes after an account change is dropped', async () => {
  let token = 'session-token', finish;
  const page = await videoNotePage({ uploadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }) }, {
    getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '',
    chooseMedia: options => options.success({ tempFiles: [{ tempFilePath: '/tmp/cover.jpg', fileType: 'image', size: 10 }] }),
  });
  page.chooseNoteVideoCover();
  await settle();
  assert.equal(page.data.busy, true);
  token = 'another-account';
  finish({ media_id: 'cover-1', kind: 'image' });
  await settle();
  assert.deepEqual(plain(page.data.noteMedia), [], '换账号后迟到的封面不写进笔记');
  assert.equal(page.data.busy, false);
});

test('video notes refuse pictures and files, and the add buttons limit what can be picked', async () => {
  const uploads = [], albumTypes = [], choices = [];
  const page = await videoNotePage({ uploadProjectNoteMedia: async (...args) => { uploads.push(args); return { media_id: 'x', kind: 'video' }; } }, {
    showActionSheet: options => { choices.push(options.itemList); options.success({ tapIndex: 0 }); },
    chooseMedia: options => { albumTypes.push(options.mediaType); options.success({ tempFiles: [{ tempFilePath: '/tmp/picked.mp4', fileType: 'video', size: 10 }] }); },
  });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  assert.match(page.data.error, /视频笔记只放视频/);
  await page.uploadNoteMedia([{ path: '/tmp/清单.pdf', name: '清单.pdf', size: 10 }]);
  assert.match(page.data.error, /视频笔记只放视频/);
  assert.deepEqual(uploads, []);
  page.chooseNoteVideo();
  await settle();
  assert.deepEqual(plain(choices), [['拍摄或相册', '微信聊天视频（MP4）']]);
  assert.deepEqual(plain(albumTypes), [['video']]);
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['x']);
});

test('a plain note holding exactly one video opens in the video layout', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'n', title: '漫游', body: '说明', body_format: 'plain', revision: 1, media: [{ media_id: 'v', kind: 'video' }] },
  ] }, '', null, null, 'editor');
  assert.equal(page.data.noteLayout, 'video');
  assert.equal(page.data.navigationTitle, '视频笔记');
  assert.equal(page.data.noteBody, '说明');
  assert.deepEqual(JSON.parse(page.noteDraft().body).blocks, [{ kind: 'video', media_id: 'v', caption: '' }, { kind: 'paragraph', text: '说明' }]);
});

test('a saved video note gets its cover back as the cover, outside the content', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = JSON.stringify({ schema: 1, presentation: 'video', blocks: [{ kind: 'video', media_id: 'v', caption: '' }, { kind: 'paragraph', text: '说明' }] });
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'n', title: '漫游', body, body_format: 'article_v2', revision: 1, cover_media_id: 'c', media_ids: ['v', 'c'], media: [{ media_id: 'c', kind: 'image' }, { media_id: 'v', kind: 'video' }] },
  ] }, '', null, null, 'editor');
  assert.equal(page.data.noteLayout, 'video');
  assert.deepEqual(plain(page.data.noteMedia.map(item => [item.media_id, item.note_role || ''])), [['v', ''], ['c', 'cover']], '内容里的在前，封面在后');
  assert.equal(page.noteDraft().cover_media_id, 'c');
  assert.deepEqual(JSON.parse(page.noteDraft().body), JSON.parse(body), '不改动的保存请求与已存正文一致');
  assert.equal(page.hasUnsavedChanges(), false);
});

test('the reader page shows a video note with its cover as the video picture', async () => {
  const body = JSON.stringify({ schema: 1, presentation: 'video', blocks: [{ kind: 'video', media_id: 'v', caption: '' }, { kind: 'paragraph', text: '漫游说明' }] });
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => ({
      project: { project_id: 'project-one', name: '张宅', confirmer_id: 101 }, share: { share_id: 'share-one' }, can_confirm: false,
      version: { version_id: 'version-one', title: '视频方案', body_format: 'article_v2', body, cover: { media_id: 'c', kind: 'image' }, media: [{ media_id: 'v', kind: 'video' }] },
    }),
    getSharedProjectNoteMediaPlayback: async () => ({ url: 'https://cdn.example.com/v.mp4', expires_at: '' }),
    downloadSharedProjectNoteMedia: async (_token, mediaID) => '/tmp/' + mediaID + '.jpg',
    openSharedProjectNote: async () => ({}),
  });
  page.onLoad({ pns: 'opaque-private-token' });
  await page.loadShared();
  assert.equal(page.data.articleBlocks[0].kind, 'video');
  assert.equal(page.data.articleBlocks[0].local_path, 'https://cdn.example.com/v.mp4');
  assert.equal(page.data.articleBlocks[0].poster, '/tmp/c.jpg');
  assert.equal(page.data.articleBlocks[1].text, '漫游说明');
});

test('the gallery editor template keeps the add button outside the scrolling strip and hides the old header', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const start = template.indexOf('<block wx:if="{{editorMode === \'edit\' && noteLayout !== \'legacy\'}}">');
  const gallery = template.slice(start, template.indexOf('<block wx:elif="{{editorMode === \'edit\'}}">', start));
  assert.ok(start > 0 && gallery.length > 0, '编辑区按布局分支');
  const strip = gallery.slice(gallery.indexOf('class="gallery-strip"'), gallery.indexOf('</scroll-view>'));
  assert.match(strip, /class="gallery-thumbs"[\s\S]*bindscroll="galleryDragScroll"[\s\S]*bindtouchmove="moveGalleryDrag"[\s\S]*bindtouchend="finishGalleryDrag"[\s\S]*bindtouchcancel="cancelGalleryDrag"/);
  assert.match(strip, /wx:for="\{\{layout\.images\(noteMedia\)\}\}"/);
  assert.doesNotMatch(strip, /gallery-add-tile/, '「+」不在滚动区里');
  assert.match(gallery.slice(gallery.indexOf('</scroll-view>')), /class="gallery-add-tile" bindtap="chooseNoteImages"/);
  assert.match(gallery, /class="gallery-caption-editor"[\s\S]*bindinput="setNoteImageCaption"[\s\S]*bindtap="closeNoteImageCaption"/);
  assert.match(gallery, /bindtap="chooseNoteDocument"/);
  assert.match(gallery, /bindtap="openNoteAIWriting"/);
  const dock = template.slice(template.indexOf('class="editor-dock layout-dock"'));
  assert.match(dock, />更多</);
  assert.match(dock, /'预览笔记' : '编辑'/, '预览和返回编辑是同一个按钮');
  assert.match(dock, />保存笔记</);
  assert.match(dock, />发给客户</);
  assert.match(dock, /bindtap="prepareProjectNoteSend"[\s\S]*\{\{noteSendBlocked\}\}/);
  assert.match(template, /wx:if="\{\{noteLayout === 'legacy'\}\}" class="editor-context"/);
  assert.match(template, /pageView !== 'editor' \|\| noteLayout === 'legacy'/, '新布局不显示授权有效期行');
  // 视频布局：没有图片条和文件区，视频卡带封面按钮和「+」。
  assert.match(gallery, /wx:if="\{\{noteLayout === 'video'\}\}"[\s\S]*class="video-card"[\s\S]*bindtap="openNoteVideo"[\s\S]*catchtap="chooseNoteVideoCover"[\s\S]*bindtap="chooseNoteVideo"/);
  assert.match(gallery, /wx:if="\{\{noteLayout === 'gallery'\}\}" class="layout-files"/, '文件区只在图文布局里');
});

test('the template helper that filters media agrees with the layout module', () => {
  const module = { exports: {} };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxs'), 'utf8'), { module });
  const media = [{ media_id: 'a', kind: 'image' }, { media_id: 'd', kind: 'document' }, { media_id: 'c', kind: 'image', note_role: 'cover', local_path: '/tmp/c.jpg' }, { media_id: 'v', kind: 'video', thumb_path: '/tmp/v.jpg' }, null];
  assert.deepEqual(Array.from(module.exports.images(media), item => item.media_id), noteLayout.galleryImages(media).map(item => item.media_id));
  assert.deepEqual(Array.from(module.exports.files(media), item => item.media_id), noteLayout.layoutFiles(media).map(item => item.media_id));
  assert.equal(module.exports.videoId(media), (noteLayout.layoutVideo(media) || {}).media_id || '');
  assert.equal(module.exports.videoPoster(media), '/tmp/c.jpg', '封面图优先于缩略图');
  assert.equal(module.exports.videoPoster([{ media_id: 'v', kind: 'video', thumb_path: '/tmp/v.jpg' }]), '/tmp/v.jpg');
  assert.equal(module.exports.videoPoster([]), '');
  assert.equal(module.exports.videoId([]), '');
});

for (const kind of ['gallery', 'video']) {
  test('new project saves the first ' + kind + ' note and its selected media from one editor', async () => {
    const calls = [];
    const page = pageHarness('projectnotes', {
      createProjectNoteProject: async input => { calls.push(['project', input]); return { project_id: 'created-project', revision: 1, ...input }; },
      uploadProjectNoteMedia: async (id, file) => { calls.push(['upload', id, file]); return { media_id: 'uploaded-media', kind: kind === 'video' ? 'video' : 'image' }; },
      createProjectNote: async (id, draft) => { calls.push(['note', id, draft]); return { ...draft, project_id: id, note_id: 'created-note', revision: 1 }; },
    });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.setData({ loading: false, owners: ['designer-one'], ownerID: 'designer-one' });
    page.openProjectCreation();
    assert.equal(page.data.pageView, 'list');
    assert.equal(page.data.noteCreateSheetOpen, true);
    await page.createNoteWithKind({ currentTarget: { dataset: { kind } } });
    assert.equal(page.data.pageView, 'editor');
    assert.equal(page.data.navigationTitle, kind === 'video' ? '新建视频笔记' : '新建图文笔记');
    const file = kind === 'video' ? '/tmp/room.mp4' : '/tmp/yard.jpg';
    await page.uploadNoteMedia([{ tempFilePath: file, fileType: kind === 'video' ? 'video' : 'image' }]);
    page.setProjectName({ detail: { value: '林宅改造' } });
    page.setNoteBody({ detail: { value: '保留原有庭院尺度。' } });
    assert.equal(page.data.noteMedia[0].local_path, file);
    assert.equal(calls.length, 0, 'typing and picking media only affect the local draft');
    await page.createProjectNote();
    assert.deepEqual(calls.map(item => item[0]), ['project', 'upload', 'note']);
    assert.equal(calls[0][1].name, '林宅改造');
    assert.equal(calls[1][1], 'created-project');
    assert.equal(calls[2][1], 'created-project');
    assert.equal(calls[2][2].title, '林宅改造');
    assert.deepEqual(Array.from(calls[2][2].media_ids), ['uploaded-media']);
    assert.equal(page.data.note.note_id, 'created-note');
    assert.equal(page.data.noteDirty, false);
  });
}

test('first note retries only the unlinked local file after a partial upload error', async () => {
  const uploaded = [], notes = [];
  let projectCreates = 0, fail = true;
  const page = pageHarness('projectnotes', {
    createProjectNoteProject: async input => { projectCreates++; return { project_id: 'p', revision: 1, ...input }; },
    uploadProjectNoteMedia: async (_id, file) => {
      uploaded.push(file);
      if (file === '/tmp/second.jpg' && fail) throw Object.assign(new Error('稍后重试'), { statusCode: 503 });
      return { media_id: file === '/tmp/first.jpg' ? 'first' : 'second', kind: 'image' };
    },
    createProjectNote: async (id, draft) => { notes.push(draft); return { ...draft, project_id: id, note_id: 'n', revision: 1 }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ loading: false, owners: ['designer-one'], ownerID: 'designer-one' });
  page.openProjectCreation(); await startGalleryNote(page);
  page.setProjectName({ detail: { value: '林宅改造' } });
  page.setNoteBody({ detail: { value: '庭院说明' } });
  await page.uploadNoteMedia(['/tmp/first.jpg', '/tmp/second.jpg'].map(tempFilePath => ({ tempFilePath, fileType: 'image' })));
  page.setNoteImageCaption({ currentTarget: { dataset: { id: page.data.noteMedia[1].media_id } }, detail: { value: '保留的说明' } });
  await page.createProjectNote();
  assert.equal(page.data.pageView, 'editor');
  assert.match(page.data.error, /上传失败/);
  assert.equal(notes.length, 0);
  fail = false;
  await page.createProjectNote();
  assert.equal(projectCreates, 1);
  assert.deepEqual(uploaded, ['/tmp/first.jpg', '/tmp/second.jpg', '/tmp/second.jpg']);
  assert.deepEqual(Array.from(notes[0].media_ids), ['first', 'second']);
  assert.equal(JSON.parse(notes[0].body).blocks[1].caption, '保留的说明');
});

test('first note handles project access loss during deferred media upload', async () => {
  let creates = 0, uploads = 0, notes = 0;
  const page = pageHarness('projectnotes', {
    createProjectNoteProject: async input => { creates++; return { project_id: 'p', revision: 1, ...input }; },
    uploadProjectNoteMedia: async () => { uploads++; throw Object.assign(new Error('项目已不可用'), { statusCode: 404 }); },
    createProjectNote: async () => { notes++; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ loading: false, owners: ['designer-one'], ownerID: 'designer-one' });
  page.openProjectCreation(); await startGalleryNote(page);
  page.setProjectName({ detail: { value: '林宅改造' } });
  page.setNoteBody({ detail: { value: '庭院说明' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/yard.jpg', fileType: 'image' }]);
  await page.createProjectNote();
  assert.equal(page.data.projectLoadFailed, true);
  assert.match(page.data.error, /项目访问权限已变更/);
  assert.equal(page.data.selectedProject, null);
  await page.createProjectNote();
  assert.deepEqual({ creates, uploads, notes }, { creates: 1, uploads: 1, notes: 0 });
});

test('closing the new project type chooser has no write or draft side effects', async () => {
  let writes = 0;
  const page = pageHarness('projectnotes', { createProjectNoteProject: async () => { writes++; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ loading: false, owners: ['designer-one'], ownerID: 'designer-one' });
  page.openProjectCreation();
  assert.equal(page.data.noteCreateSheetOpen, true);
  await page.handleBack();
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.noteCreateSheetOpen, false);
  assert.equal(page.data.selectedProject, null);
  assert.equal(writes, 0);
});

test('member view opened from a project package returns directly to that package', async () => {
  let nativeBacks = 0;
  const page = pageHarness('projectnotes', {}, { navigateBack: () => { nativeBacks += 1; } });
  page.onLoad({ project_id: 'project-one', view: 'members', return_to: 'package' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'members', selectedProject: { project_id: 'project-one' } });
  await page.handleBack();
  assert.equal(nativeBacks, 1);
  assert.equal(page.data.pageView, 'members');
});

test('the first note editor keeps readable owner labels and confirms leaving without saving', async () => {
  let modal;
  const page = pageHarness('projectnotes', {}, { showModal: options => { modal = options; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    loading: false, owners: ['designer-40', 'company-2'],
    ownerChoices: [
      { owner_id: 'designer-40', display_name: '裴设计师' },
      { owner_id: 'company-2', display_name: '华匠邦' },
    ],
    ownerID: 'designer-40',
  });

  page.openProjectCreation(); await startGalleryNote(page);
  assert.equal(page.data.pageView, 'editor');
  assert.equal(page.data.navigationTitle, '新建图文笔记');
  page.setOwnerID({ detail: { value: 1 } });
  assert.equal(page.data.ownerID, 'company-2');
  assert.equal(page.data.ownerIndex, 1);

  page.setProjectName({ detail: { value: '未保存项目' } });
  const pending = page.handleBack();
  assert.equal(page.data.pageView, 'editor');
  modal.success({ confirm: true });
  await pending;
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.projectName, '');
  assert.equal(page.data.ownerID, 'designer-40');
});

test('project list and detail keep one title and one empty-note action', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.doesNotMatch(template, /pageView === 'create'/);
  assert.match(template, /range="\{\{ownerChoices\}\}" range-key="display_name"/);
  assert.match(template, /class="detail-summary-row"/);
  assert.doesNotMatch(template, /class="page-title">我的项目/);
  assert.doesNotMatch(template, />开始记录</);
  assert.doesNotMatch(template, /\{\{ownerID \|\| '选择项目归属'\}\}/);
  assert.doesNotMatch(template, /组合方案并指定接收人|版本、意见与确认/);
  assert.match(template, /wx:if="\{\{activeMemberCount !== null\}\}" class="sheet-meta">\{\{activeMemberCount\}\} 人/);
  assert.match(template, /activeMemberCount === null \? '项目成员' : activeMemberCount \+ ' 位成员'/);
  assert.match(template, /wx:for="\{\{memberRows\}\}"/);
  assert.doesNotMatch(template, /range="\{\{confirmerChoices\}\}"/);
  const projectList = template.slice(template.indexOf("<block wx:if=\"{{pageView === 'list'}}\">"), template.indexOf("<block wx:elif=\"{{pageView === 'detail'"));
  assert.match(projectList, /class="list-dock"/);
  assert.equal((projectList.match(/bindtap="openProjectCreation"/g) || []).length, 1, 'empty and populated lists share one bottom create action');
  const styles = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxss'), 'utf8');
  assert.match(styles, /\.page \.project-row[^}]*width:100%!important/);
  assert.match(styles, /\.page \.project-list\{overflow:hidden\}/);
  assert.match(styles, /\.page \.menu-card\{overflow:hidden\}/);
  assert.match(styles, /\.page \.menu-row\{min-height:96rpx/);
  assert.match(styles, /\.page \.empty-action\{width:240rpx!important\}/);
});

test('project deep link opens the exact version view and returns to project detail first', async () => {
  const detail = { project: { project_id: 'project-one', name: '张宅' }, notes: [], versions: [], feedbacks: [], shares: [] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => detail,
    getProjectNoteVersion: async () => ({ project_id: 'project-one', version_id: 'version-one', note_id: 'note-one', revision: 2, title: '确认版', body: '固定正文', body_format: 'plain', media: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._targetVersionID = 'version-one';
  await page.openProject('project-one', 1);
  assert.equal(page.data.pageView, 'version');
  assert.equal(page.data.versionView.version_id, 'version-one');
  await page.handleBack();
  assert.equal(page.data.pageView, 'detail');
  assert.equal(page.data.selectedProject.project_id, 'project-one');
});

test('project back cannot reopen protected detail after an account change during the discard prompt', async () => {
  let token = 'session-token', modal;
  const page = pageHarness('projectnotes', {}, { getStorageSync: () => token, showModal: options => { modal = options; } });
  page._visible = true; page._token = token; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅' }, notes: [], versions: [] });
  await startGalleryNote(page);
  page.setNoteBody({ detail: { value: '修改中的内容' } });
  const pending = page.handleBack();
  token = 'different-account'; page.clearProtected();
  modal.success({ confirm: true });
  await pending;
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.selectedProject, null);
});

test('project back waits for a pending save instead of leaving an active editor', async () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅' }, notes: [], versions: [] });
  await startGalleryNote(page); page.data.busy = true;
  await page.handleBack();
  assert.equal(page.data.pageView, 'editor');
});

test('fixed proposal shows only confirmations belonging to its exact version', () => {
  const page = pageHarness('projectnotes', {});
  page._selectedVersionID = 'version-one';
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅' }, confirmations: [
    { confirmation_id: 'confirm-one', version_id: 'version-one', confirmed_at: '2026-10-31T08:00:00Z' },
    { confirmation_id: 'confirm-two', version_id: 'version-two', confirmed_at: '2026-10-31T09:00:00Z' },
  ] }, '', { version_id: 'version-one', revision: 1 }, null, 'version');
  assert.equal(page.data.confirmations.length, 1);
  assert.equal(page.data.confirmations[0].confirmation_id, 'confirm-one');
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /wx:for="\{\{confirmations\}\}"/);
});

test('project detail opens share materials and keeps profile labels bound to real actor ids', () => {
  let navigated = '';
  const page = pageHarness('projectnotes', {}, { navigateTo: options => { navigated = options.url; } });
  page.applyProjectDetail({
    project: { project_id: 'project-one', name: '张宅', confirmer_id: 101 },
    notes: [], versions: [], feedbacks: [],
    members: [{ member_id: 'member-one', actor_id: 101, active: true, display_name: '张女士', avatar: 'https://public.example/avatar.png' }],
  }, '', null, null, 'detail');
  assert.equal(page.data.activeMembers[0].actor_id, 101);
  assert.equal(page.data.activeMembers[0].display_name, '张女士');
  page.openProjectPackage();
  assert.equal(navigated, '/pages/projectpackage/projectpackage?project_id=project-one');
});

test('project member view renders presentation profile while retaining actor id only as behavior data', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /bindtap="openProjectPackage"/);
  assert.match(template, /item\.display_name/);
  assert.match(template, /item\.avatar/);
  assert.match(template, /data-account="\{\{item\.actor_id\}\}"/);
  assert.doesNotMatch(template, /账号 #/);
});

test('project template separates core views and delegates custom navigation back to the page', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /custom-back="\{\{true\}\}"/);
  assert.match(template, /bind:back="handleBack"/);
  for (const view of ['list', 'detail', 'editor', 'version', 'members', 'history']) {
    assert.match(template, new RegExp(`pageView === '${view}'`));
  }
  assert.doesNotMatch(template, /CRM 项目关联接入中|转发不会增加权限|完整项目记录/);
});

test('designer ignores account A project response after switching to account B', async () => {
  let token = 'account-a', resolveProjects;
  const projects = new Promise(resolve => { resolveProjects = resolve; });
  const page = pageHarness('projectnotes', { listProjectNoteProjects: () => projects, workbenchContext: async () => ({ owners: ['owner-a'] }) }, { getStorageSync: key => key === 'token' ? token : '' });
  page._visible = true; page._token = token; page._epoch = 1;
  const pending = page.loadProjects(1);
  token = 'account-b'; page._token = token; page._epoch += 1; page.clearProtected();
  resolveProjects({ items: [{ project_id: 'secret-a', name: 'A账号项目' }] });
  await pending;
  assert.equal(page.data.projects.length, 0);
  assert.equal(page.data.ownerID, '');
});

test('project metadata update sends the selected revision and preserves confirmed as a server-owned state', async () => {
  const calls = [];
  const page = pageHarness('projectnotes', { updateProjectNoteProject: async (id, patch) => { calls.push({ id, patch }); return { project_id: id, ...patch, revision: 8, status: 'confirmed' }; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one', revision: 7, status: 'confirmed' }, projectEdit: { name: '张宅', location: '苏州', building_area: '168.5', floors: '2', style: '现代' } });
  await page.saveProjectDetails();
  assert.equal(calls[0].id, 'project-one');
  assert.equal(calls[0].patch.expected_revision, 7);
  assert.equal(calls[0].patch.building_area, 168.5);
  assert.equal(calls[0].patch.floors, 2);
  assert.equal(calls[0].patch.status, undefined);
  assert.equal(page.data.selectedProject.revision, 8);
  assert.equal(page.data.selectedProject.status, 'confirmed');
});

test('project save keeps newer field edits dirty while adopting the saved revision and discard baseline', async () => {
  let finish;
  const calls = [];
  const page = pageHarness('projectnotes', {
    updateProjectNoteProject: (id, patch) => {
      calls.push({ id, patch });
      return new Promise(resolve => { finish = () => resolve({ project_id: id, ...patch, revision: calls.length + 1, status: 'initial' }); });
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'p1', name: '原名', revision: 1 }, notes: [], versions: [] });
  const edit = (field, text) => page.setProjectField({ currentTarget: { dataset: { field } }, detail: { value: text } });
  edit('name', '提交名称');
  const pending = page.saveProjectDetails();
  for (const [field, text] of Object.entries({ name: '后续名称', location: '后续地址', building_area: '240', floors: '3', style: '现代' })) edit(field, text);
  finish(); await pending;
  assert.equal(page.data.projectEdit.name, '后续名称');
  assert.equal(page.data.projectEdit.location, '后续地址');
  assert.equal(page.data.projectEdit.building_area, '240');
  assert.equal(page.data.projectEdit.floors, '3');
  assert.equal(page.data.projectEdit.style, '现代');
  assert.equal(page.data.selectedProject.revision, 2);
  assert.equal(page.hasUnsavedChanges(), true);
  assert.equal(page._loadedFormState.projectEdit.name, '提交名称');
  assert.match(page.data.notice, /尚未保存/);
  const next = page.saveProjectDetails();
  assert.equal(calls[1].patch.expected_revision, 2);
  finish(); await next;
  assert.equal(page.hasUnsavedChanges(), false);
  assert.equal(page._loadedFormState.projectEdit.name, '后续名称');
});

test('selecting a draft picks its own versions and returning from a fixed version restores that draft', async () => {
  const detail = { project: { project_id: 'project-one' }, notes: [
    { note_id: 'note-b', title: 'B草稿', body: 'B正文', body_format: 'plain', revision: 2 },
    { note_id: 'note-a', title: 'A草稿', body: 'A正文', body_format: 'plain', revision: 3 },
  ], versions: [{ version_id: 'version-b', note_id: 'note-b', revision: 2 }, { version_id: 'version-a', note_id: 'note-a', revision: 1 }], feedbacks: [], shares: [] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => detail,
    getProjectNote: async (projectID, id) => ({ ...detail.notes.find(item => item.note_id === id), project_id: projectID }),
    getProjectNoteVersion: async (_, id) => ({ project_id: 'project-one', version_id: id, note_id: 'note-a', revision: 1, title: 'A旧版', body: 'A旧正文', body_format: 'plain', media: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail(detail);
  await page.selectNote({ detail: { value: 1 } });
  assert.equal(page.data.note.note_id, 'note-a');
  assert.equal(page.data.frozenVersion.version_id, 'version-a');
  assert.equal(page.data.versionChoices.length, 1);
  await page.selectVersion({ currentTarget: { dataset: { id: 'version-a' } } });
  assert.equal(page.data.versionView.body, 'A旧正文');
  assert.equal(page.data.note, null);
  await page.returnToDraft();
  assert.equal(page.data.note.note_id, 'note-a');
  assert.equal(page.data.noteBody, 'A正文');
});

test('a new note form stays separate from existing drafts after a refresh', async () => {
  const detail = { project: { project_id: 'p' }, notes: [{ note_id: 'a', title: '已有', body: '正文', body_format: 'plain' }], versions: [], feedbacks: [] };
  const page = pageHarness('projectnotes', { getProjectNoteProject: async () => detail });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail(detail);
  await startGalleryNote(page);
  await page.refreshProject();
  assert.equal(page.data.note, null);
  assert.equal(page.data.noteTitle, '');
  assert.equal(page.data.frozenVersion, null);
});

test('a new note clears the loaded share until the project detail refreshes', async () => {
  const detail = {
    project: { project_id: 'p', name: '张宅' },
    notes: [{ note_id: 'n', title: '方案', body: '正文', body_format: 'plain', revision: 1 }],
    versions: [{ version_id: 'v', note_id: 'n', title: '方案', revision: 1 }],
    shares: [{ share_id: 's', version_id: 'v', revoked: false }],
    feedbacks: [], confirmations: [],
  };
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail(detail);
  await startGalleryNote(page);
  assert.equal(page.data.activeShare, null);
  assert.equal(page.data.frozenVersion, null);
});

test('cancelling a new note keeps the loaded version and share context on project detail', async () => {
  const detail = {
    project: { project_id: 'p', name: '张宅' },
    notes: [{ note_id: 'n', title: '方案', body: '正文', body_format: 'plain', revision: 1 }],
    versions: [{ version_id: 'v', note_id: 'n', title: '方案', revision: 1 }],
    shares: [{ share_id: 's', version_id: 'v', revoked: false }],
    feedbacks: [], confirmations: [],
  };
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail(detail);
  const versionCount = page.data.versionChoices.length;
  const shareID = page.data.activeShare.share_id;
  // 新建笔记先选类型，选定后才进编辑器；这里直接走选定「图文」之后的那一步。
  await startGalleryNote(page);
  assert.equal(page.data.activeShare, null, '新建笔记的编辑器不带上一条笔记的分享');
  await page.handleBack();
  assert.equal(page.data.pageView, 'detail');
  assert.equal(page.data.versionChoices.length, versionCount);
  assert.equal(page.data.activeShare.share_id, shareID);
});

test('a saved new note does not bring the previous note share back to project detail', async () => {
  const project = { project_id: 'p', name: '张宅' };
  const detail = {
    project,
    notes: [{ note_id: 'n', title: '方案', body: '正文', body_format: 'plain', revision: 1 }],
    versions: [{ version_id: 'v', note_id: 'n', title: '方案', revision: 1 }],
    shares: [{ share_id: 's', version_id: 'v', revoked: false }],
    feedbacks: [], confirmations: [],
  };
  let saved;
  const page = pageHarness('projectnotes', {
    createProjectNote: async (_id, draft) => { saved = { ...draft, project_id: 'p', note_id: 'new-note', revision: 1 }; return saved; },
    getProjectNoteProject: async () => detail,
    getProjectNote: async () => saved,
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail(detail);
  await startGalleryNote(page);
  page.setNoteTitle({ detail: { value: '新方案' } });
  page.setNoteBody({ detail: { value: '新正文' } });
  await page.createProjectNote();
  assert.equal(page.data.note.note_id, 'new-note');
  assert.equal(page.hasUnsavedChanges(), false);
  await page.handleBack();
  assert.equal(page.data.pageView, 'detail');
  assert.equal(page.data.activeShare, null);
  assert.equal(page.data.frozenVersion, null);
});

test('feedback can be selected directly and reply retries preserve a semantic idempotency key', async () => {
  const calls = []; let count = 0, keys = 0;
  const page = pageHarness('projectnotes', {
    mutationKey: () => 'key-' + ++keys,
    resolveProjectNoteFeedback: async (...args) => { calls.push(args); if (++count === 1) throw new Error('网络中断'); return {}; },
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, feedbacks: [], notes: [], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, feedbacks: [{ feedback_id: 'f', text: '调整厨房', version_id: 'v' }] });
  page.selectFeedback({ currentTarget: { dataset: { id: 'f' } } });
  assert.equal(page.data.selectedFeedback.text, '调整厨房');
  page.setFeedbackReply({ detail: { value: '已调整厨房布局' } });
  await page.resolveProjectNoteFeedback(); await page.resolveProjectNoteFeedback();
  assert.equal(calls.length, 2);
  assert.equal(calls[0][0], 'f'); assert.equal(calls[0][2], calls[1][2]);
});

test('changing satisfaction creates a different feedback retry while preserving its exact version', async () => {
  const calls = []; let key = 0;
  const page = pageHarness('projectnoteview', { mutationKey: () => 'key-' + ++key, addSharedProjectNoteFeedback: async (...args) => { calls.push(args); throw new Error('网络中断'); } });
  page.onLoad({ pns: 'opaque-private-token' }); page._accountToken = 'session-token'; page._epoch = 1;
  page.setData({ view: { share: { share_id: 's' }, version: { version_id: 'v' } }, feedbackText: '请调整厨房' });
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'needs_adjustment' } } });
  await page.submitFeedback(); await page.submitFeedback();
  assert.equal(calls[0][3], 'needs_adjustment'); assert.equal(calls[0][2], calls[1][2]);
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'unsatisfied' } } });
  await page.submitFeedback();
  assert.equal(calls[2][3], 'unsatisfied'); assert.notEqual(calls[0][2], calls[2][2]);
});

test('project AI carries only known facts and inserts into the same note without losing media', async () => {
  const sent = [];
  const page = pageHarness('projectnotes', {}, {
    navigateTo: () => { throw new Error('AI 辅助不得跳页'); },
    aiStream: { startAIStream: options => { sent.push(options); return { abort() {} }; } },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅', location: '苏州', floors: 2, crm_id: 'private-crm', revision: 1 }, note: { note_id: 'n', revision: 3 }, noteTitle: '方案说明', noteBody: '已知事实', noteMedia: [{ media_id: 'private-media' }], feedbacks: [{ text: '私人反馈' }] });
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  assert.equal(page.data.aiPanelOpen, true);
  assert.equal(page.data.aiPanelStreaming, false);
  page.startNoteAI();
  assert.equal(sent.length, 1, '就地发起流式生成');
  const prompt = sent[0].messages[0].content;
  assert.match(prompt, /苏州/);
  assert.doesNotMatch(prompt, /private-|私人反馈|建筑面积/);
  sent[0].onChunk('新的');
  sent[0].onDone('新的方案说明');
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, '已知事实\n\n新的方案说明');
  page.onHide();
  await page.onShow();
  assert.equal(page.data.noteMedia[0].media_id, 'private-media');
  assert.equal(page.data.note.note_id, 'n');
});

test('project AI rejects generation and insertion after the identity changes', async () => {
  const calls = [];
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: options => { calls.push(options); return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page._token = 'session-two';
  page.startNoteAI();
  assert.equal(calls.length, 0, '身份变化后不得发起生成');
  page.setData({ aiPanelText: '不能采用' });
  await page.insertNoteAI();
  assert.doesNotMatch(page.data.noteBody, /不能采用/);
});

test('freezing requires the current form to be saved and never silently shares an older draft', async () => {
  let calls = 0;
  const page = pageHarness('projectnotes', { freezeProjectNoteVersion: async () => { calls++; return {}; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 2, title: '原题', body: '已保存', body_format: 'plain', media_ids: [] }, noteTitle: '新标题', noteBody: '已保存' });
  await page.freezeProjectNoteVersion();
  assert.equal(calls, 0);
  assert.match(page.data.error, /先保存/);
});

test('project metadata PATCH and feedback satisfaction use the signed private contract', async () => {
  const { api, calls } = loadAPI();
  await api.updateProjectNoteProject('p', { expected_revision: 2, location: '苏州' });
  await api.addSharedProjectNoteFeedback('opaque-token', '调整厨房', 'stable-key', 'needs_adjustment', 'displayed-version');
  assert.equal(calls[0].options.method, 'PATCH');
  assert.equal(calls[0].options.header.signedPath, '/api/v1/miniprogram/project-notes/projects/p');
  assert.equal(calls[0].options.data.expected_revision, 2);
  assert.equal(calls[1].options.data.satisfaction, 'needs_adjustment');
  assert.equal(calls[1].options.data.version_id, 'displayed-version');
});

test('shared project note like sends the toggle for the displayed version in both api artifacts', async () => {
  for (const extension of ['ts', 'js']) {
    const { api, calls } = loadAPI({}, extension);
    await api.setSharedProjectNoteLike('opaque-token', true, 'like-key', 'displayed-version', { actor_id: 7, operation_id: 'attempt-one' });
    await api.setSharedProjectNoteLike('opaque-token', false, 'unlike-key', 'displayed-version');
    assert.equal(calls[0].options.method, 'POST', extension);
    assert.equal(calls[0].options.header.signedPath, '/api/v1/miniprogram/project-notes/shared/opaque-token/like', extension);
    assert.deepEqual(plain(calls[0].options.data), { active: true, idempotency_key: 'like-key', version_id: 'displayed-version', actor_id: 7, operation_id: 'attempt-one' }, extension);
    assert.deepEqual(plain(calls[1].options.data), { active: false, idempotency_key: 'unlike-key', version_id: 'displayed-version' }, extension);
  }
});

// ---------- 客户阅读页的评论区和赞 ----------
const sharedNoteView = (extra = {}) => Object.assign({ project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '一层平面方案说明', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], resolutions: [], like_count: 0, liked: false }, extra);
const sharedNoteReader = (api = {}, wxOverrides = {}, extension = 'js', options = { pns: 'live-share-token' }) => {
  const page = pageHarness('projectnoteview', Object.assign({ mutationKey: () => 'mutation-key' }, api), wxOverrides, extension);
  page.onLoad(options);
  return page;
};
const localMinute = value => { const at = new Date(value), pad = number => String(number).padStart(2, '0'); return `${pad(at.getMonth() + 1)}-${pad(at.getDate())} ${pad(at.getHours())}:${pad(at.getMinutes())}`; };

test('comment rows carry the author, the time, the satisfaction and the designer reply', async () => {
  for (const extension of ['js', 'ts']) {
    const page = sharedNoteReader({ getSharedProjectNote: async () => sharedNoteView({
      // 服务端按时间倒序给评论。
      feedbacks: [
        { feedback_id: 'f3', text: '楼梯扶手想换成木色的', created_at: '2026-12-06T12:52:00Z', actor_id: 101 },
        { feedback_id: 'f2', text: '整体很喜欢', satisfaction: 'very_satisfied', created_at: '2026-12-06T12:45:00Z', actor_id: 102, author: { nickname: ' 王先生 ' } },
        { feedback_id: 'f1', text: '二层希望加一个衣帽间', satisfaction: 'needs_adjustment', created_at: '2026-12-06T12:41:00Z', actor_id: 102, author: { nickname: '王先生', avatar: 'https://public.example/wang.png' } },
      ],
      resolutions: [{ resolution_id: 'r1', feedback_id: 'f1', reply: '已按衣帽间调整，见第 4 张图。' }],
    }) }, {}, extension);
    await page.onShow();
    const rows = plain(page.data.feedbackRows);
    assert.deepEqual(rows.map(row => [row.author_name, row.author_avatar, row.author_initial]), [['王先生', 'https://public.example/wang.png', '王'], ['王先生', '', '王'], ['微信用户', '', '微']], extension);
    // 评论区照效果图按时间正序：早的在上。
    assert.deepEqual(rows.map(row => row.feedback_id), ['f1', 'f2', 'f3'], extension);
    assert.deepEqual(rows.map(row => row.comment_time), ['2026-12-06T12:41:00Z', '2026-12-06T12:45:00Z', '2026-12-06T12:52:00Z'].map(localMinute), extension);
    assert.deepEqual(rows.map(row => [row.satisfaction_label, row.resolution_reply]), [['基本满意，需要调整', '已按衣帽间调整，见第 4 张图。'], ['非常满意', ''], ['', '']], extension);
  }
});

test('the comment composer opens from the bottom bar and sends a comment without a satisfaction', async () => {
  for (const extension of ['js', 'ts']) {
    const calls = [];
    const page = sharedNoteReader({
      getSharedProjectNote: async () => sharedNoteView(),
      addSharedProjectNoteFeedback: async (...args) => { calls.push(args); return { feedback_id: 'comment-new', version_id: args[4], text: args[1], author: { nickname: '张女士' } }; },
    }, {}, extension);
    await page.onShow();
    assert.equal(page.data.commentComposerOpen, false, extension);
    page.openCommentComposer();
    assert.equal(page.data.commentComposerOpen, true, extension);
    page.setFeedbackText({ detail: { value: '主卧往北缩一点，留出衣帽间的位置可以吗？' } });
    page.setData({ composerKeyboardHeight: 300 });
    await page.submitFeedback();
    assert.equal(calls.length, 1, extension);
    assert.equal(calls[0][0], 'live-share-token', extension);
    assert.equal(calls[0][3], '', extension);
    assert.equal(calls[0][4], 'version-one', extension);
    assert.equal(plain(calls[0][5]).actor_id, 101, extension);
    assert.equal(typeof calls[0][5].operation_id, 'string', extension);
    assert.equal(page.data.commentComposerOpen, false, extension);
    assert.equal(page.data.composerKeyboardHeight, 0, extension);
    assert.equal(page.data.feedbackText, '', extension);
    assert.match(page.data.notice, /评论已发送/, extension);
    assert.equal(page.data.view.feedbacks.length, 1, extension);
    assert.equal(page.data.feedbackRows[0].author_name, '张女士', extension);
    page.openCommentComposer();
    page.closeCommentComposer();
    assert.equal(page.data.commentComposerOpen, false, extension);
  }
});

test('satisfaction pills are optional and tapping the chosen one again clears it', () => {
  const page = sharedNoteReader();
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'needs_adjustment' } } });
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'made-up' } } });
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'needs_adjustment' } } });
  assert.equal(page.data.satisfaction, '');
  assert.deepEqual(plain(page.data.satisfactionOptions).map(option => option.label), ['非常满意', '需要调整', '不太满意']);
});

test('the like button follows the state returned by the server', async () => {
  for (const extension of ['js', 'ts']) {
    const calls = [];
    let count = 2, sequence = 0;
    const page = sharedNoteReader({ getSharedProjectNote: async () => sharedNoteView({ like_count: 2 }), mutationKey: scope => scope + '-' + ++sequence, setSharedProjectNoteLike: async (...args) => { calls.push(args); count += args[1] ? 1 : -1; return { active: args[1], count }; } }, {}, extension);
    await page.onShow();
    await page.toggleLike();
    assert.equal(page.data.view.liked, true, extension);
    assert.equal(page.data.view.like_count, 3, extension);
    assert.equal(page.data.likeBusy, false, extension);
    await page.toggleLike();
    assert.equal(page.data.view.liked, false, extension);
    assert.equal(page.data.view.like_count, 2, extension);
    assert.deepEqual(calls.map(call => [call[0], call[1], call[3]]), [['live-share-token', true, 'version-one'], ['live-share-token', false, 'version-one']], extension);
    assert.equal(plain(calls[0][4]).actor_id, 101, extension);
    assert.deepEqual(calls.map(call => call[2]), ['project-note-like-1', 'project-note-like-2'], extension);
  }
});

test('a failed like keeps the shown state and only shows a light toast', async () => {
  const toasts = [];
  const page = sharedNoteReader({ getSharedProjectNote: async () => sharedNoteView({ like_count: 2 }), setSharedProjectNoteLike: async () => { throw Object.assign(new Error('网络中断'), { statusCode: 503 }); } }, { showToast: options => toasts.push(options.title) });
  await page.onShow();
  await page.toggleLike();
  assert.equal(page.data.view.liked, false);
  assert.equal(page.data.view.like_count, 2);
  assert.equal(page.data.likeBusy, false);
  assert.equal(page.data.notice, '');
  assert.deepEqual(toasts, ['网络异常，请重试']);
});

test('a like rejected by a newer version reloads the shown state instead of toasting', async () => {
  const toasts = [];
  let server = { like_count: 2, liked: false };
  const page = sharedNoteReader({
    getSharedProjectNote: async () => sharedNoteView(server),
    setSharedProjectNoteLike: async () => { server = { like_count: 5, liked: true }; throw Object.assign(new Error('方案版本已更新，请重新打开后再点赞'), { statusCode: 409 }); },
  }, { showToast: options => toasts.push(options.title) });
  await page.onShow();
  await page.toggleLike();
  assert.equal(page.data.view.liked, true);
  assert.equal(page.data.view.like_count, 5);
  assert.equal(page.data.likeBusy, false);
  assert.deepEqual(toasts, []);
});

test('a like that finishes after returning to the foreground still lands', async () => {
  let finish, server = { like_count: 2, liked: false };
  const page = sharedNoteReader({ getSharedProjectNote: async () => sharedNoteView(server), setSharedProjectNoteLike: () => new Promise(resolve => { finish = resolve; }) });
  await page.onShow();
  const pending = page.toggleLike();
  assert.equal(page.data.likeBusy, true);
  page.onHide();
  assert.equal(page.data.likeBusy, false);
  server = { like_count: 3, liked: true };
  await page.onShow();
  finish({ active: true, count: 3 });
  await pending;
  assert.equal(page.data.view.liked, true);
  assert.equal(page.data.view.like_count, 3);
  assert.equal(page.data.likeBusy, false);
});

test('project members and the sender preview get no comment bar', async () => {
  const calls = [];
  for (const options of [{ project_id: 'project-one', version_id: 'version-one' }, { pns: 'own-share-token' }]) {
    // 成员视图没有分享链接，也不显示评论栏；发送预览里当前账号就是分享人。
    const page = sharedNoteReader({ setSharedProjectNoteLike: async (...args) => { calls.push(args); return { active: true, count: 1 }; } }, { getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: 7 } : '' }, 'js', options);
    page._accountToken = 'session-token'; page._accessVerified = true;
    page.setData({ view: sharedNoteView({ like_count: 4 }), memberMode: 'project_id' in options, canReturnToEditor: 'pns' in options, shareReady: 'pns' in options });
    page.openCommentComposer();
    await page.toggleLike();
    assert.equal(page.data.commentComposerOpen, false);
    assert.equal(page.data.view.like_count, 4);
  }
  assert.equal(calls.length, 0);
});

test('comments render oldest first and a sent comment lands last', async () => {
  for (const extension of ['js', 'ts']) {
    const server = [
      { feedback_id: 'f3', text: '楼梯扶手想换成木色的', created_at: '2026-12-06T12:52:00Z' },
      { feedback_id: 'f2', text: '整体很喜欢', created_at: '2026-12-06T12:45:00Z' },
      { feedback_id: 'f1', text: '二层希望加一个衣帽间', created_at: '2026-12-06T12:41:00Z' },
    ];
    const page = sharedNoteReader({
      getSharedProjectNote: async () => sharedNoteView({ feedbacks: server }),
      addSharedProjectNoteFeedback: async (...args) => ({ feedback_id: 'f4', version_id: args[4], text: args[1], created_at: '2026-12-06T13:02:00Z' }),
    }, {}, extension);
    await page.onShow();
    assert.deepEqual(Array.from(page.data.feedbackRows, row => row.text), ['二层希望加一个衣帽间', '整体很喜欢', '楼梯扶手想换成木色的'], extension);
    page.openCommentComposer();
    page.setFeedbackText({ detail: { value: '新发的评论' } });
    await page.submitFeedback();
    assert.deepEqual(Array.from(page.data.feedbackRows, row => row.text), ['二层希望加一个衣帽间', '整体很喜欢', '楼梯扶手想换成木色的', '新发的评论'], extension);
  }
});

test('a reader whose share could not be revalidated gets no comment bar actions', async () => {
  const calls = [];
  let reads = 0;
  const page = sharedNoteReader({
    getSharedProjectNote: async () => { reads++; if (reads > 1) throw Object.assign(new Error('网关暂不可用'), { statusCode: 503 }); return sharedNoteView(); },
    setSharedProjectNoteLike: async (...args) => { calls.push(args); return { active: true, count: 1 }; },
  });
  await page.onShow();
  assert.equal(page.data.shareReady, true);
  await page.revalidateShared();
  // 网络类失败：正文留着，但分享是否仍有效已不可信。
  assert.ok(page.data.view);
  assert.equal(page.data.shareReady, false);
  page.openCommentComposer();
  await page.toggleLike();
  assert.equal(page.data.commentComposerOpen, false);
  assert.equal(calls.length, 0);
});

test('a like that hits a newer version keeps the unsent comment draft', async () => {
  let server = sharedNoteView({ like_count: 2 });
  const page = sharedNoteReader({
    getSharedProjectNote: async () => server,
    setSharedProjectNoteLike: async () => {
      server = sharedNoteView({ version: { version_id: 'version-two', revision: 2, title: '二版', body_format: 'plain', body: '新正文', media: [] }, like_count: 0 });
      throw Object.assign(new Error('方案版本已更新，请重新打开后再点赞'), { statusCode: 409 });
    },
  });
  await page.onShow();
  page.setFeedbackText({ detail: { value: '还没发出的评论' } });
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'needs_adjustment' } } });
  await page.toggleLike();
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.feedbackText, '还没发出的评论');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
});

test('the reading page shows comments, the comment bar and the composer only for link recipients', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.wxml'), 'utf8');
  assert.match(template, /wx:if="\{\{!memberMode && !canReturnToEditor\}\}" class="comments-card">\s*<view class="reader-tool-row">\s*<text class="reader-tool-title">评论 \{\{feedbackRows\.length\}\}<\/text>/);
  assert.doesNotMatch(template, /反馈给设计师|radio-group|setSatisfaction|提交反馈/);
  assert.match(template, /wx:elif="\{\{shareReady && view && !memberMode && !canReturnToEditor\}\}" class="comment-dock"/);
  const dock = template.slice(template.indexOf('class="comment-dock"'), template.indexOf('composer-mask'));
  assert.match(dock, /bindtap="openCommentComposer"/);
  assert.match(dock, /bindtap="toggleLike"/);
  assert.match(dock, /赞 \{\{view\.like_count\}\}/);
  assert.match(template, /<textarea[^>]*bindinput="setFeedbackText"[^>]*maxlength="500"/);
  assert.match(template, /data-value="\{\{item\.value\}\}" bindtap="pickSatisfaction">\{\{item\.label\}\}/);
  assert.match(template, /bindtap="submitFeedback"[^>]*disabled="\{\{busy \|\| !feedbackText\}\}">发送评论/);
  assert.match(template, /bindtap="closeCommentComposer">关闭/);
  assert.match(template, /wx:if="\{\{shareReady && canReturnToEditor\}\}" class="share-dock share-dock-split"><button class="secondary" bindtap="returnToEditor">返回编辑<\/button><button class="primary" open-type="share">发给客户<\/button>/);
});

test('copy selects the new draft while delete clears only the selected draft after confirmation', async () => {
  const calls = [], project = { project_id: 'p' };
  let notes = [{ note_id: 'n', revision: 3, title: '原方案', body: '正文', body_format: 'plain' }];
  const page = pageHarness('projectnotes', {
    copyProjectNote: async (id, revision) => { calls.push(['copy', id, revision]); const copy = { ...notes[0], note_id: 'copy', revision: 1 }; notes.push(copy); return copy; },
    deleteProjectNote: async (id, revision) => { calls.push(['delete', id, revision]); notes = notes.filter(note => note.note_id !== id); return {}; },
    getProjectNoteProject: async () => ({ project, notes, versions: [], feedbacks: [], shares: [] }),
  }, { showModal: options => options.success({ confirm: true }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes, versions: [] });
  await page.copyProjectNote();
  assert.equal(page.data.note.note_id, 'copy');
  await page.deleteProjectNote();
  assert.deepEqual(calls, [['copy', 'n', 3], ['delete', 'copy', 1]]);
  assert.equal(page.data.note, null);
  assert.equal(page.data.notes.length, 1);
});

test('long-press deleting the selected note clears its editor baseline so returning to projects needs no discard confirmation', async () => {
  let modalCount = 0;
  const project = { project_id: 'p', name: '验收项目' };
  const note = { note_id: 'n', revision: 1, title: '验收笔记', body: '已保存正文', body_format: 'plain' };
  const page = pageHarness('projectnotes', {
    deleteProjectNote: async () => ({}),
  }, {
    showActionSheet: options => options.success({ tapIndex: 0 }),
    showModal: options => { modalCount++; options.success({ confirm: true }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes: [note], versions: [] });

  await page.openNoteDeleteMenu({ currentTarget: { dataset: { id: 'n' } } });
  assert.equal(page.data.note, null);
  assert.equal(page.data.noteTitle, '');
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.noteMedia.length, 0);
  assert.equal(page._selectedNoteID, '');
  assert.equal(page.hasUnsavedChanges(), false);

  await page.handleBack();
  assert.equal(modalCount, 1);
  assert.equal(page.data.pageView, 'list');
});

test('long-press deleting another note does not mark the selected note edits as saved', async () => {
  let modalCount = 0;
  const project = { project_id: 'p', name: '验收项目' };
  const selected = { note_id: 'selected', revision: 2, title: '当前笔记', body: '已保存正文', body_format: 'plain' };
  const other = { note_id: 'other', revision: 1, title: '其它笔记', body: '其它正文', body_format: 'plain' };
  const page = pageHarness('projectnotes', {
    deleteProjectNote: async () => ({}),
  }, {
    showActionSheet: options => options.success({ tapIndex: 0 }),
    showModal: options => { modalCount++; options.success({ confirm: modalCount === 1 }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._selectedNoteID = 'selected';
  page.applyProjectDetail({ project, notes: [selected, other], versions: [] });
  const baseline = page._noteFormBaseline;
  const loadedBody = page._loadedFormState.noteBody;
  page.setNoteBody({ detail: { value: '尚未保存的正文' } });

  await page.openNoteDeleteMenu({ currentTarget: { dataset: { id: 'other' } } });
  assert.equal(page.data.note.note_id, 'selected');
  assert.equal(page.data.noteBody, '尚未保存的正文');
  assert.equal(page._noteFormBaseline, baseline);
  assert.equal(page._loadedFormState.noteBody, loadedBody);
  assert.equal(page.hasUnsavedChanges(), true);

  await page.handleBack();
  assert.equal(modalCount, 2);
  assert.equal(page.data.pageView, 'detail');
});

test('designer history paginates with bounded replacement and can return to the previous page', async () => {
  const calls = [];
  const page = pageHarness('projectnotes', { getProjectNoteHistory: async (project, type, query) => {
    calls.push({ project, type, ...query });
    return query.cursor ? { items: [{ version_id: 'v-old', title: '旧方案', revision: 1, created_at: '2026-11-02T16:59:42.883Z' }], next_cursor: '' } : { items: [{ version_id: 'v-new', title: '新方案', revision: 2, created_at: '2026-11-03T08:09:10Z' }], next_cursor: 'next' };
  } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.setData({ selectedProject: { project_id: 'p' } });
  await page.loadHistory();
  await page.loadHistory({ currentTarget: { dataset: { direction: 'next' } } });
  assert.equal(page.data.historyItems.length, 1); assert.equal(page.data.historyItems[0].version_id, 'v-old');
  await page.loadHistory({ currentTarget: { dataset: { direction: 'previous' } } });
  assert.equal(page.data.historyItems[0].version_id, 'v-new');
  assert.deepEqual(calls.map(item => item.cursor), ['', 'next', '']);
  assert.ok(calls.every(item => item.project === 'p' && item.type === 'versions' && item.limit <= 50));
  assert.match(page.data.historyItems[0].displayTime, /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}$/);
});

test('project workspace scrolls new in-page views to top and keeps only text copy under more for an account that cannot manage', async () => {
  const scrolls = [];
  let sheet;
  const page = pageHarness('projectnotes', {}, {
    pageScrollTo: options => scrolls.push(options),
    showActionSheet: options => { sheet = options; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 1 }, pageView: 'detail' });
  await startGalleryNote(page);
  assert.equal(scrolls.at(-1).scrollTop, 0);
  assert.equal(scrolls.at(-1).duration, 0);
  page.setData({ note: { note_id: 'n', revision: 1 }, noteBody: '正文', historyMode: false });
  page.openNoteMore();
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteMenu.map(item => item.key))), [
    'text',
  ]);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteMenu.map(item => item.label))), [
    '复制文案',
  ]);
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /bindtap="openNoteMore"/);
  assert.doesNotMatch(template, /class="inline-actions"[\s\S]*?bindtap="copyProjectNote"/);
});

test('opening a project keeps the manage actions under more for its owner', async () => {
  const project = { project_id: 'project-one', name: '张宅', owner_id: 'owner-one' };
  const note = { project_id: 'project-one', note_id: 'note-one', revision: 1, title: '方案', body: '正文', body_format: 'plain' };
  const page = pageHarness('projectnotes', {
    listProjectNoteProjects: async () => ({ items: [project], next_cursor: '' }),
    workbenchContext: async () => ({ enabled: true, can_manage: true, owners: ['owner-one'] }),
    getProjectNoteProject: async () => ({ project, notes: [note], versions: [], shares: [], feedbacks: [], confirmations: [] }),
    getProjectNote: async () => note,
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  await page.loadProjects(1);
  assert.equal(page.data.workbenchCanManage, true);
  await page.openProject('project-one', 1);
  assert.equal(page.data.pageView, 'detail');
  await page.openExistingProjectNote('note-one');
  page.openNoteMore();
  const menu = () => JSON.parse(JSON.stringify(page.data.noteMenu.map(item => item.key)));
  assert.deepEqual(menu(), ['edit', 'copy', 'text', 'delete']);
  await page.handleBack();
  await page.handleBack();
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.workbenchCanManage, true, '回到列表后再次进入项目仍然可管理');
});

test('note menu visibility follows actual project management state and supported capabilities', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  for (const key of ['加入合集', '生成海报', '笔记设置', '项目笔记暂不支持']) assert.doesNotMatch(template, new RegExp(key));
  const note = { note_id: 'note-one', revision: 1 };
  const base = { selectedProject: { project_id: 'project-one', owner_id: 'owner-a' }, owners: ['owner-a'], note, noteBody: '正文' };
  const manager = pageHarness('projectnotes', {}, { showModal: options => options.success({ confirm: false }) });
  manager.setData({ ...base, workbenchCanManage: true, noteMedia: [{ media_id: 'image', kind: 'image', local_path: '/tmp/image' }], frozenVersion: { version_id: 'v1' }, activeShare: { share_token: 'token' } });
  manager.openNoteMore();
  assert.deepEqual(JSON.parse(JSON.stringify(manager.data.noteMenu.map(item => item.key))), [
    'share', 'edit', 'copy', 'text', 'images', 'word', 'link', 'delete',
  ]);

  const member = pageHarness('projectnotes', {});
  member.setData({ ...base, workbenchCanManage: true, selectedProject: { project_id: 'project-one', owner_id: 'owner-b' } });
  member.openNoteMore();
  assert.deepEqual(JSON.parse(JSON.stringify(member.data.noteMenu.map(item => item.key))), ['text']);
});

test('saved documents reopen, retry download and open from validated MIME metadata', async () => {
  const downloads = [];
  let opened;
  const note = { note_id: 'note-doc', revision: 1, title: '施工说明', body: '附件说明', body_format: 'plain',
    media: [{ media_id: 'document-one', kind: 'document', mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document', title: '已存档文件' }] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [note], versions: [] }),
    downloadProjectNoteMedia: async (projectID, id) => { downloads.push([projectID, id]); return '/tmp/reopened-without-extension'; },
  }, { openDocument: options => { opened = options; options.success(); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'note-doc';
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(downloads, [['project-one', 'document-one']]);
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/reopened-without-extension');
  assert.equal(page.hasUnsavedChanges(), false);

  page.setData({ noteMedia: page.data.noteMedia.map(item => ({ ...item, local_path: '', preview_error: '素材暂时无法显示' })) });
  await page.retryNoteMediaPreview({ currentTarget: { dataset: { id: 'document-one' } } });
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/reopened-without-extension');
  assert.equal(downloads.length, 2);

  await page.openNoteDocument({ currentTarget: { dataset: { id: 'document-one' } } });
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(opened.fileType, 'docx');
  assert.equal(opened.filePath, '/tmp/reopened-without-extension');
  assert.equal(page.data.busy, false);
});

test('old notification loads its exact feedback and old selected draft outside the initial window', async () => {
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [], versions: [], feedbacks: [] }),
    getProjectNoteVersion: async () => ({ project_id: 'p', version_id: 'old-v', note_id: 'old-n', title: '旧版', body: '旧文', body_format: 'plain' }),
    getProjectNoteFeedback: async () => ({ project_id: 'p', version_id: 'old-v', feedback_id: 'old-f', text: '旧意见', reply: '旧回复', resolved: true }),
    getProjectNote: async () => ({ project_id: 'p', note_id: 'old-n', title: '当前旧笔记草稿', body: '可编辑', body_format: 'plain', revision: 3 }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._targetVersionID = 'old-v'; page._targetFeedbackID = 'old-f';
  await page.openProject('p', 1);
  assert.equal(page.data.selectedFeedback.text, '旧意见');
  assert.equal(page.data.selectedFeedback.resolution_reply, '旧回复');
  await page.returnToDraft();
  assert.equal(page.data.note.note_id, 'old-n'); assert.equal(page.data.note.revision, 3);
});

test('shared history never appends old-account results to the current protected view', async () => {
  let token = 'a', finish;
  const page = pageHarness('projectnoteview', { getSharedProjectNoteHistory: () => new Promise(resolve => { finish = resolve; }) }, { getStorageSync: key => key === 'token' ? token : '' });
  page._visible = true; page._accountToken = token; page._epoch = 1; page._shareToken = 'opaque-token'; page.setData({ view: { version: { version_id: 'v' } } });
  const pending = page.loadActivityHistory();
  token = 'b'; page.clearProtected(); finish({ items: [{ text: '旧账号私密意见' }] }); await pending;
  assert.equal(page.data.activityItems.length, 0);
});

test('feedback lost-response retry reuses one semantic idempotency key and resets after success or text change', async () => {
  const keys = [];
  let sequence = 0, calls = 0;
  const api = {
    mutationKey: () => `feedback-key-${++sequence}`,
    addSharedProjectNoteFeedback: async (_token, _text, key) => { keys.push(key); calls += 1; if (calls === 1) throw new Error('响应丢失'); return { feedback_id: `feedback-${calls}`, text: _text }; },
  };
  const page = pageHarness('projectnoteview', api);
  page.onLoad({ pns: 'opaque-private-token' });
  page._accountToken = 'session-token'; page._epoch = 1;
  page.setData({ view: { share: { share_id: 'share-one' }, version: { version_id: 'version-one' }, feedbacks: [] }, feedbackText: '请调整厨房' });
  await page.submitFeedback();
  await page.submitFeedback();
  assert.deepEqual(keys, ['feedback-key-1', 'feedback-key-1']);
  assert.equal(page._feedbackAttempt, null);

  page.setData({ feedbackText: '第一条' });
  calls = 0;
  await page.submitFeedback();
  page.setFeedbackText({ detail: { value: '第二条' } });
  calls = 1;
  await page.submitFeedback();
  assert.equal(keys.at(-2), 'feedback-key-2');
  assert.equal(keys.at(-1), 'feedback-key-3');
});

test('feedback version conflict reopens latest content and waits for resubmission', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '旧版', body_format: 'plain', body: '旧正文', media: [] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '新版', body_format: 'plain', body: '新正文', media: [] } },
  ];
  const calls = [];
  let reads = 1;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)],
    mutationKey: prefix => `${prefix}-${calls.length + 1}`,
    addSharedProjectNoteFeedback: async (...args) => {
      calls.push(args);
      if (calls.length === 1) throw Object.assign(new Error('方案版本已更新'), { statusCode: 409 });
      return { feedback_id: 'feedback-one', version_id: 'version-two', text: '请调整厨房' };
    },
  });
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = 'session-token';
  page._accessVerified = true;
  page.setData({ view: views[0], feedbackText: '请调整厨房' });
  await page.submitFeedback();
  await page.submitFeedback();
  assert.deepEqual(calls[0].slice(0, 5), ['live-share-token', '请调整厨房', 'project-note-feedback-1', '', 'version-one']);
  assert.equal(calls[0][5].actor_id, 101);
  assert.match(calls[0][5].operation_id, /^project-note-feedback-/);
  assert.deepEqual(calls[1].slice(0, 5), ['live-share-token', '请调整厨房', 'project-note-feedback-2', '', 'version-two']);
  assert.notEqual(calls[1][5].operation_id, calls[0][5].operation_id);
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.feedbackText, '');
});

test('same-account feedback 409 keeps input typed while waiting and waits for resubmission', async () => {
  let finishFeedback;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: () => new Promise(resolve => { finishFeedback = resolve; }),
  });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, body_format: 'plain', body: '正文', media: [] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = 'session-token'; page._epoch = 1; page._accessVerified = true;
  page.setData({ view, feedbackText: '第一版意见', satisfaction: 'needs_adjustment' });
  const pending = page.submitFeedback();
  page.setFeedbackText({ detail: { value: '等待时修改的意见' } });
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'unsatisfied' } } });
  finishFeedback({ feedback_id: 'late-feedback', version_id: 'version-one' }); await pending;
  assert.equal(page.data.feedbackText, '等待时修改的意见');
  assert.equal(page.data.satisfaction, 'unsatisfied');
  assert.equal(page.data.busy, false);
  // 等待期间已经送达的那条反馈要进列表并提示，客户才知道它发出去了；正在输入的新内容留着由客户决定是否再提交。
  assert.deepEqual(Array.from(page.data.view.feedbacks, item => item.feedback_id), ['late-feedback']);
  assert.match(page.data.notice, /评论已发送/);
  assert.equal(page._feedbackAttempt, null);
});

test('account switch discards late feedback completion and keeps the new account input', async () => {
  let token = 'account-a', finishFeedback;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: () => new Promise(resolve => { finishFeedback = resolve; }),
  }, { getStorageSync: key => key === 'token' ? token : '' });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, body_format: 'plain', body: '正文', media: [] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = token; page._epoch = 1; page._accessVerified = true;
  page.setData({ view, feedbackText: 'A账号意见' });
  const pending = page.submitFeedback();
  token = 'account-b'; page.onShow(); await new Promise(resolve => setTimeout(resolve, 0));
  page.setData({ feedbackText: 'B账号意见' });
  finishFeedback({ feedback_id: 'late-feedback' }); await pending;
  assert.equal(page.data.feedbackText, 'B账号意见');
  assert.equal(page._feedbackAttempt, null);
  assert.equal(page.data.view, null);
});

test('a live reload for the same share keeps the feedback being typed', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let reads = 0, token = 'account-a';
  const page = pageHarness('projectnoteview', { getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)] },
    { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '' });
  page.onLoad({ pns: 'live-share-token' });
  page._visible = true;
  await page.loadShared();
  assert.equal(page.data.view.version.version_id, 'version-one');
  page.setFeedbackText({ detail: { value: '厨房想再调整' } });
  page.pickSatisfaction({ currentTarget: { dataset: { value: 'needs_adjustment' } } });
  // 切出页面期间设计师发了新版本：回来时重验发现版本变了，整页重载。
  page.onHide();
  await page.onShow();
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.feedbackText, '厨房想再调整', '设计师发了新版本，客户正在写的反馈不应消失');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  // 素材返回版本已更新时同样会整页重载。
  await page.loadShared();
  assert.equal(page.data.feedbackText, '厨房想再调整');
  token = 'account-b';
  page.onHide();
  await page.onShow();
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.feedbackText, '', '换了账号仍然清空');
  assert.equal(page.data.satisfaction, '');
});

test('feedback idempotency conflict stays on the page without reopening or resending', async () => {
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [] };
  let reads = 0, submissions = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => { reads++; return view; },
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: async () => { submissions++; throw Object.assign(new Error('反馈幂等标识已用于其他内容'), { statusCode: 409 }); },
  });
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, feedbackText: '请调整厨房' });
  await page.submitFeedback();
  assert.equal(reads, 0);
  assert.equal(submissions, 1);
  assert.equal(page.data.view.version.version_id, 'version-one');
  assert.equal(page.data.feedbackText, '请调整厨房');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /反馈幂等标识已用于其他内容/);
});

test('designer preserves a freshly issued private token after returning from preview', async () => {
  const detail = {
    project: { project_id: 'project-one', name: '张宅' }, notes: [], versions: [{ version_id: 'version-one', note_id: 'note-one', revision: 1 }],
    shares: [{ share_id: 'share-one', version_id: 'version-one', revoked: false }], feedbacks: [], members: [], truncated: {},
  };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => detail,
    createProjectNoteShare: async () => ({ share_id: 'share-one', version_id: 'version-one', share_token: 'token-from-first-response' }),
    mutationKey: () => 'stable-share-key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: detail.project, frozenVersion: detail.versions[0] });
  await page.createProjectNoteShare();
  await page.openProject('project-one', 1);
  assert.equal(page.data.activeShare.share_token, 'token-from-first-response');
});

test('share retry keeps one idempotency key and expiry, and an empty replay token is not success', async () => {
  const attempts = [];
  let call = 0;
  const page = pageHarness('projectnotes', {
    createProjectNoteShare: async (_id, expires, key, mode) => { attempts.push({ expires, key, mode }); call += 1; if (call === 1) throw Object.assign(new Error('网络中断'), { networkError: true }); return { share_id: 'share-one', version_id: 'version-one' }; },
    mutationKey: () => 'stable-share-key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.setData({ frozenVersion: { version_id: 'version-one' } });
  await page.createProjectNoteShare();
  await page.createProjectNoteShare();
  assert.deepEqual(attempts[0], attempts[1]);
  assert.equal(attempts[0].mode, 'fixed', '版本页创建的是固定在所选版本的链接');
  assert.equal(page.data.activeShare.share_token, undefined);
  assert.match(page.data.error, /凭证|撤回/);
  assert.doesNotMatch(page.data.notice, /入口已生成/);
});

test('a fixed share is requested without a mode so the link stays on the chosen version', async () => {
  const { api, calls } = loadAPI();
  await api.createProjectNoteShare('version-one', '2026-12-14T00:00:00.000Z', 'key-fixed-one', 'fixed');
  await api.createProjectNoteShare('version-one', '2026-12-14T00:00:00.000Z', 'key-live-one', 'live');
  await api.createProjectNoteShare('version-one', '2026-12-14T00:00:00.000Z', 'key-default-one');
  assert.deepEqual(calls.map(call => call.options.data.mode), [undefined, 'live', 'live'], '服务端不带 mode 即固定在所选版本，其余仍是实时');
});

test('the version page says its share link is pinned and points live links to the editor', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /这里生成的链接固定在此版本/);
  assert.match(template, /请到笔记里用「准备发送」/);
});

test('structured note title edit preserves complete body and private media ids', () => {
  const page = pageHarness('projectnotes', {});
  const body = JSON.stringify({ schema: 1, layout_html: '<h2>标题</h2><ul><li>条目</li></ul>', blocks: [{ kind: 'image', media_id: 'private-image' }, { kind: 'video', media_id: 'private-video' }] });
  page.setData({ note: { note_id: 'note-one', revision: 3, title: '旧标题', body, body_format: 'article_v2', cover_media_id: 'private-image', media_ids: ['private-image', 'private-video'] }, noteTitle: '新标题', noteBody: '不得覆盖', bodyReadOnly: true, noteMedia: [{ media_id: 'private-image' }, { media_id: 'private-video' }] });
  const draft = page.noteDraft();
  assert.equal(draft.body, body);
  assert.equal(draft.body_format, 'article_v2');
  assert.equal(draft.cover_media_id, 'private-image');
  assert.deepEqual(Array.from(draft.media_ids), ['private-image', 'private-video']);
});

test('ordinary editable note uses the backend-supported plain body format', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({ noteTitle: '现场记录', noteBody: '保留现场尺寸', noteMedia: [{ media_id: 'private-image', kind: 'image' }] });
  const draft = page.noteDraft();
  assert.equal(draft.body_format, 'plain');
  assert.equal(draft.body, '保留现场尺寸');
  assert.equal(draft.cover_media_id, 'private-image');
});

test('editing an ordinary note upgrades only on first structured change', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({
    note: { note_id: 'note-one', revision: 1, title: '现场记录', body: '保留现场尺寸', body_format: 'plain', media_ids: ['old-image', 'old-video'] },
    noteTitle: '现场记录', noteBody: '保留现场尺寸',
    noteBlocks: [{ kind: 'paragraph', text: '保留现场尺寸' }],
    noteMedia: [
      { media_id: 'old-image', kind: 'image' },
      { media_id: 'old-video', kind: 'video' },
    ],
  });
  assert.equal(page.noteDraft().body_format, 'plain');
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '补充机电点位说明' } });
  const draft = page.noteDraft();
  assert.equal(draft.body_format, 'article_v2');
  const document = JSON.parse(draft.body);
  assert.deepEqual(document.blocks, [
    { kind: 'paragraph', text: '补充机电点位说明' },
    { kind: 'image', media_id: 'old-image', caption: '' },
    { kind: 'video', media_id: 'old-video', caption: '' },
  ]);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks.slice(1).map(block => block.kind))), ['image', 'video']);
});

test('ordinary structured notes reopen editable while layout notes stay preserved', () => {
  const editable = { project_id: 'project-one', note_id: 'editable', revision: 1, title: '结构化', body_format: 'article_v2',
    body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '方案说明' }] }), media_ids: [] };
  const layout = { project_id: 'project-one', note_id: 'layout', revision: 1, title: '原排版', body_format: 'article_v2',
    body: JSON.stringify({ schema: 1, layout_html: '<p>原排版</p>', blocks: [{ kind: 'paragraph', text: '方案说明' }] }), media_ids: [] };
  const editablePage = pageHarness('projectnotes', {});
  editablePage.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [editable], versions: [] }, '', null, null, 'editor');
  assert.equal(editablePage.data.bodyReadOnly, false);
  assert.equal(editablePage.data.noteBlocks[0].text, '方案说明');
  const layoutPage = pageHarness('projectnotes', {});
  layoutPage.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [layout], versions: [] }, '', null, null, 'editor');
  assert.equal(layoutPage.data.bodyReadOnly, true);
});

test('legacy rich text stays read-only even after editing its title', () => {
  const note = { project_id: 'project-one', note_id: 'rich-note', revision: 1, title: '旧排版', body: '<p>保留富文本</p>', body_format: 'rich_text', media_ids: [] };
  const page = pageHarness('projectnotes', {});
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, true);
  page.setNoteTitle({ detail: { value: '只改标题' } });
  const draft = page.noteDraft();
  assert.equal(draft.body, note.body);
  assert.equal(draft.body_format, 'rich_text');
});

test('reopened structured notes remove media from both attachments and blocks', () => {
  const body = JSON.stringify({ schema: 1, blocks: [
    { kind: 'paragraph', text: '方案说明' }, { kind: 'image', media_id: 'image-one', caption: '' },
  ] });
  const note = { project_id: 'project-one', note_id: 'structured', revision: 2, title: '结构化', body, body_format: 'article_v2', media_ids: ['image-one'] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async () => '/tmp/image-one.png',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'structured';
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'image-one' } } });
  assert.equal(page.data.noteMedia.length, 0);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [{ kind: 'paragraph', text: '方案说明' }]);
  const draft = page.noteDraft();
  assert.deepEqual(JSON.parse(draft.body).blocks, [{ kind: 'paragraph', text: '方案说明' }]);
  assert.deepEqual(Array.from(draft.media_ids), []);
  assert.equal(page.hasUnsavedChanges(), true);
});

test('removing an image block also removes its explicit attachment', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'project-one' },
    note: { project_id: 'project-one', note_id: 'note-one', revision: 2, title: '方案', body_format: 'plain', media_ids: ['image-one'], cover_media_id: 'image-one' },
    noteTitle: '方案', noteBody: '方案说明',
    noteBlocks: [{ kind: 'paragraph', text: '方案说明' }, { kind: 'image', media_id: 'image-one', caption: '' }],
    noteStructuredEdited: true,
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }],
  });
  page.removeNoteBlock({ currentTarget: { dataset: { index: 1 } } });
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [{ kind: 'paragraph', text: '方案说明' }]);
  assert.equal(page.data.noteMedia.length, 0);
  const document = JSON.parse(page.noteDraft().body);
  assert.deepEqual(document.blocks, [{ kind: 'paragraph', text: '方案说明' }]);
  assert.deepEqual(Array.from(document.media_ids || []), []);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), []);
});

test('removing the only structured media keeps an editable paragraph', () => {
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'image', media_id: 'image-one', caption: '' }] });
  const note = { project_id: 'project-one', note_id: 'structured', revision: 2, title: '仅媒体', body, body_format: 'article_v2', media_ids: ['image-one'] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async () => '/tmp/image-one.png',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'structured';
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'image-one' } } });
  assert.equal(page.data.bodyReadOnly, false);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [{ kind: 'paragraph', text: '' }]);
  assert.equal(page.data.noteMedia.length, 0);
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '改用文字说明' } });
  const draft = page.noteDraft();
  assert.equal(draft.body_format, 'article_v2');
  assert.equal(page.data.noteBody, JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '改用文字说明' }] }));
});

test('frozen matching accounts for a separate cover asset', () => {
  const page = pageHarness('projectnotes', {});
  const note = { note_id: 'n', revision: 1, title: '方案', body: '正文', body_format: 'article_v2', media_ids: ['image-one'], cover_media_id: 'cover-one' };
  const project = { project_id: 'p', name: '项目', location: '', building_area: 0, floors: 0, style: '' };
  const version = common => ({ project_id: 'p', note_id: 'n', version_id: 'v', revision: 1, title: note.title, body: note.body, body_format: note.body_format, project_snapshot: { name: '项目', location: '', building_area: 0, floors: 0, style: '' }, cover: { media_id: 'cover-one' }, media: common });
  page.setData({ selectedProject: project, note });
  assert.equal(page.versionMatchesDraft(version([
    { media_id: 'image-one' },
    { media_id: 'cover-one' },
  ]), note), true);
  assert.equal(page.versionMatchesDraft(version([
    { media_id: 'cover-one' },
    { media_id: 'image-one' },
  ]), note), false);
  assert.equal(page.versionMatchesDraft(version([{ media_id: 'image-one' }]), note), false);
});

test('media hydration refreshes downloaded assets inside visible blocks', async () => {
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async () => '/tmp/block-image.png',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'project-one' },
    note: { project_id: 'project-one', note_id: 'note-one', revision: 2, body_format: 'article_v2', media_ids: ['image-one'] },
    noteStructuredEdited: true,
    noteBlocks: [{ kind: 'paragraph', text: '方案说明' }, { kind: 'image', media_id: 'image-one', caption: '', asset: null }],
    noteMedia: [{ media_id: 'image-one', kind: 'image' }],
  });
  await page.hydrateNoteMedia(1, 'project-one');
  assert.equal(page.data.noteBlocks[1].asset.local_path, '/tmp/block-image.png');
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/block-image.png');
});

test('structured upgrades retain explicit attachments and saved restored block state', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({
    noteTitle: '现场记录', noteBody: '保留现场尺寸',
    noteBlocks: [{ kind: 'paragraph', text: '保留现场尺寸' }],
    noteMedia: [{ media_id: 'document-one', kind: 'document', title: '施工清单.docx' }],
  });
  page.rememberLoadedForms();
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '补充机电点位说明' } });
  const draft = page.noteDraft();
  assert.equal(draft.body_format, 'article_v2');
  assert.deepEqual(Array.from(draft.media_ids), ['document-one']);

  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '误改内容' } });
  page.restoreLoadedForms();
  assert.equal(page.data.noteBlocks[0].text, '保留现场尺寸');
  assert.equal(page.data.noteStructuredEdited, false);
  assert.equal(page.noteDraft().body, '保留现场尺寸');
});

test('uploads stay visible after an ordinary note enters structured editing', async () => {
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => ({ asset: { media_id: 'added-image', kind: 'image' } }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, noteTitle: '现场记录', noteBody: '保留现场尺寸' });
  page.setNoteBlocks([{ kind: 'paragraph', text: '保留现场尺寸' }]);
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/added.png', fileType: 'image' }]);
  assert.equal(page.data.noteBlocks[1].media_id, 'added-image');
  const document = JSON.parse(page.noteDraft().body);
  assert.deepEqual(document.blocks, [
    { kind: 'paragraph', text: '保留现场尺寸' },
    { kind: 'image', media_id: 'added-image', caption: '' },
  ]);
});

test('reopened editable structured notes turn uploads into visible body blocks', async () => {
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '原设计说明' }] });
  const note = { project_id: 'project-one', note_id: 'structured', revision: 2, title: '旧结构化', body, body_format: 'article_v2', media_ids: [] };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => ({ asset: { media_id: 'added-image', kind: 'image' } }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/added.png', fileType: 'image' }]);
  assert.equal(page.data.bodyReadOnly, false);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [
    { kind: 'paragraph', text: '原设计说明' },
    { kind: 'image', media_id: 'added-image', caption: '', asset: { media_id: 'added-image', kind: 'image', local_path: '/tmp/added.png' } },
  ]);
  const draft = page.noteDraft();
  assert.equal(draft.body_format, 'article_v2');
  assert.deepEqual(JSON.parse(draft.body).blocks, [
    { kind: 'paragraph', text: '原设计说明' },
    { kind: 'image', media_id: 'added-image', caption: '' },
  ]);
  assert.deepEqual(Array.from(draft.media_ids), ['added-image']);
});

test('duplicate media block references remove one reference before the attachment', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'project-one' },
    note: { project_id: 'project-one', note_id: 'note-one', revision: 1, title: '方案', body_format: 'plain', media_ids: ['image-one'] },
    noteTitle: '方案', noteBlocks: [
      { kind: 'paragraph', text: '说明' },
      { kind: 'image', media_id: 'image-one', caption: '第一次' },
      { kind: 'image', media_id: 'image-one', caption: '第二次' },
    ],
    noteStructuredEdited: true,
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }],
  });
  page.removeNoteBlock({ currentTarget: { dataset: { index: 1 } } });
  assert.equal(page.data.noteMedia.length, 1);
  assert.deepEqual(JSON.parse(page.noteDraft().body).blocks, [
    { kind: 'paragraph', text: '说明' },
    { kind: 'image', media_id: 'image-one', caption: '第二次' },
  ]);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['image-one']);
  page.removeNoteBlock({ currentTarget: { dataset: { index: 1 } } });
  assert.equal(page.data.noteMedia.length, 0);
  assert.deepEqual(JSON.parse(page.noteDraft().body).blocks, [{ kind: 'paragraph', text: '说明' }]);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), []);
});

test('plain PDF previews expose one open action without duplicating documents', async () => {
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (_, id) => `/tmp/${id}.pdf` });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    pageView: 'editor', selectedProject: { project_id: 'project-one' }, noteTitle: '方案', noteBody: '设计说明见附件',
    noteMedia: [{ media_id: 'document-one', kind: 'document', title: '施工清单.pdf', kind_label: 'PDF' }],
  });
  await page.previewNote();
  assert.equal(page.data.previewPresentation, null);
  assert.equal(page.data.previewDocuments.length, 1);
  assert.equal(page.data.previewDocuments[0].media_id, 'document-one');
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const preview = template.split('class="paper note-preview-paper"')[1].split('</view>')[0];
  assert.match(preview, /suppressUnavailableAttachments/);
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  assert.match(document, /suppressUnavailableAttachments/);
});

test('rich text preview uses the customer rich renderer while edits stay protected', async () => {
  const note = { project_id: 'project-one', note_id: 'rich-note', revision: 1, title: '旧排版', body: '<p>保留富文本</p>', body_format: 'rich_text', media_ids: [] };
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, true);
  await page.previewNote();
  assert.equal(page.data.previewBodyFormat, 'rich_text');
  assert.equal(page.data.previewBody, note.body);
  assert.equal(page.data.previewPresentation, null);
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const preview = template.split('class="paper note-preview-paper"')[1].split('</view>')[0];
  assert.match(preview, /is="note-document"/);
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  assert.match(document, /format === 'rich_text'/);
  assert.match(document, /nodes="\{\{body\}\}"/);
});

test('legacy rich-text image, video and mixed media all reuse the rich renderer', async () => {
  for (const [name, media] of [
    ['image', [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }]],
    ['video', [{ media_id: 'video-one', kind: 'video', local_path: '/tmp/video-one.mp4' }]],
    ['mixed', [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }, { media_id: 'video-one', kind: 'video', local_path: '/tmp/video-one.mp4' }]],
  ]) {
    const page = pageHarness('projectnotes', {});
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    const note = { project_id: 'project-one', note_id: 'rich-media', revision: 1, title: '旧排版带素材', body: '<p>保留富文本</p>', body_format: 'rich_text', media_ids: Array.from(media, item => item.media_id) };
    page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [{ ...note, media }], versions: [] }, '', null, null, 'editor');
    await Promise.resolve();
    await page.previewNote();
    assert.equal(page.data.previewPresentation, null, name);
    assert.equal(page.data.previewBodyFormat, 'rich_text', name);
    assert.equal(page.data.previewBody, '<p>保留富文本</p>', name);
    assert.deepEqual(Array.from(page.data.previewMedia, item => item.media_id), Array.from(media, item => item.media_id), name);
    assert.deepEqual(Array.from(page.data.previewMediaGroups, item => item.media_id), Array.from(media, item => item.media_id), name);
    assert.deepEqual(Array.from(page.data.previewMedia, item => item.local_path), Array.from(media, item => item.local_path), name);
  }
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const preview = template.split('class="paper note-preview-paper"')[1].split('</view>')[0];
  assert.match(preview, /previewPresentation[\s\S]*is="content-presentation"/);
  assert.match(preview, /template wx:else is="note-document"/);
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  assert.match(document, /format === 'rich_text'/);
  assert.match(document, /nodes="\{\{body\}\}"/);
  assert.doesNotMatch(document, /format !== 'article_v2' && format !== 'rich_text'/);
  assert.match(document, /item\.kind !== 'image' && item\.kind !== 'video' && allowAttachments/);
  assert.doesNotMatch(document, /allowAttachments \|\| format === 'rich_text'/);
});

test('AI responses cannot overwrite a structured draft', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '结构化原文' }] });
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 1, body_format: 'plain' }, noteTitle: '方案', noteBody: body, noteBlocks: [{ kind: 'paragraph', text: '结构化原文' }], noteStructuredEdited: true });
  assert.equal(page.openNoteAIWriting(), undefined);
  assert.equal(page.data.aiPanelOpen, false);
  const launch = { token: 'session-token', projectID: 'p', noteID: 'n', revision: 1, instanceID: page.currentDraftInstanceID(), signature: page.noteWritingSignature(), state: '', message: '', channel: null };
  const ack = page.receiveNoteWriting({ source: 'project_note', project_id: 'p', note_id: 'n', note_revision: 1, title: '新标题', text: 'AI 补充' }, launch);
  assert.equal(ack.state, 'invalid');
  assert.equal(page.data.noteBody, body);
  assert.deepEqual(page.data.noteBlocks, [{ kind: 'paragraph', text: '结构化原文' }]);
});

test('an inherited structured note rejects late AI responses without changing blocks', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'heading', text: '布局' }, { kind: 'list', ordered: true, items: ['客厅'] }] });
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 2, body_format: 'article_v2' }, noteTitle: '方案', noteBody: body, noteBlocks: [{ kind: 'heading', text: '布局' }, { kind: 'list', ordered: true, items: ['客厅'] }] });
  const launch = { token: 'session-token', projectID: 'p', noteID: 'n', revision: 2, instanceID: page.currentDraftInstanceID(), signature: page.noteWritingSignature(), state: '', message: '', channel: null };
  const ack = page.receiveNoteWriting({ source: 'project_note', project_id: 'p', note_id: 'n', note_revision: 2, title: 'AI 标题', text: 'AI 补充' }, launch);
  assert.equal(ack.state, 'invalid');
  assert.equal(page.data.noteTitle, '方案');
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [{ kind: 'heading', text: '布局' }, { kind: 'list', ordered: true, items: ['客厅'] }]);
});

test('saving preserves newer input and restores the submitted structured baseline', async () => {
  let finish, input;
  const saved = { project_id: 'p', note_id: 'n', revision: 2, title: '提交标题', body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '提交正文' }, { kind: 'image', media_id: 'image-one', caption: '' }] }), body_format: 'article_v2', media_ids: ['image-one'] };
  const page = pageHarness('projectnotes', {
    saveProjectNote: async (_id, payload) => { input = payload; return new Promise(resolve => { finish = () => resolve(saved); }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 1, title: '提交标题', body: '提交正文', body_format: 'plain', media_ids: ['image-one'] },
    noteTitle: '提交标题', noteBody: saved.body, noteBlocks: [{ kind: 'paragraph', text: '提交正文' }], noteStructuredEdited: true,
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }],
  });
  page.rememberLoadedForms();
  const pending = page.saveProjectNote();
  await Promise.resolve();
  page.setNoteTitle({ detail: { value: '等待期新标题' } });
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '等待期新正文' } });
  finish(); await pending;
  assert.deepEqual(JSON.parse(JSON.stringify(input)), {
    title: '提交标题', body: saved.body, body_format: 'article_v2', cover_media_id: '', media_ids: ['image-one'], expected_revision: 1,
  });
  assert.equal(page.data.noteTitle, '等待期新标题');
  assert.equal(page.data.noteBlocks[0].text, '等待期新正文');
  assert.equal(page.data.noteDirty, true);
  assert.equal(page._loadedFormState.noteTitle, '提交标题');
  assert.equal(page._loadedFormState.noteBody, saved.body);
  assert.equal(page._loadedFormState.noteStructuredEdited, true);
  page.restoreLoadedForms();
  assert.equal(page.data.noteDirty, false);
  assert.equal(page.data.noteTitle, '提交标题');
  assert.equal(page.data.noteBody, saved.body);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [
    { kind: 'paragraph', text: '提交正文' },
    { kind: 'image', media_id: 'image-one', caption: '', asset: { media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' } },
  ]);
});

test('new list items accept their first input and new drafts do not reuse an old share', () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, pageView: 'detail', noteBlocks: [{ kind: 'list', ordered: false, items: [''] }], activeShare: { share_id: 'old', share_token: 'old-token' } });
  page.setNoteListItem({ currentTarget: { dataset: { index: 0, itemIndex: 0 } }, detail: { value: '管线编号' } });
  assert.equal(page.data.noteBlocks[0].items[0], '管线编号');

  return startGalleryNote(page).then(() => {
    assert.equal(page.data.activeShare, null);
    assert.equal(page.data.frozenVersion, null);
    assert.equal(page._sendAttempt, null);
  });
});

test('AI insertion keeps the visible plain block model synchronized', async () => {
  let stream;
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: options => { stream = options; return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteTitle: '方案', noteBody: '原文', noteBlocks: [{ kind: 'paragraph', text: '原文' }] });
  page.openNoteAIWriting();
  page.startNoteAI();
  page.setNoteAIText({ detail: { value: 'AI 补充' } });
  stream.onDone('AI 补充');
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, '原文\n\nAI 补充');
  assert.equal(page.data.noteBlocks[0].text, '原文\n\nAI 补充');
});

test('AI insertion invalidates a prepared send and marks the draft dirty', async () => {
  let stream;
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: options => { stream = options; return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'p' }, noteTitle: '方案', noteBody: '原文',
    noteBlocks: [{ kind: 'paragraph', text: '原文' }], noteSendReady: true,
    frozenVersion: { note_id: 'n', version_id: 'v' }, activeShare: { version_id: 'v', share_token: 'old' },
    note: { project_id: 'p', note_id: 'n', revision: 1, body: '原文', body_format: 'plain', media_ids: [] },
  });
  page.rememberLoadedForms();
  page.openNoteAIWriting();
  page.startNoteAI();
  stream.onDone('AI 补充');
  await page.insertNoteAI();
  assert.equal(page.data.noteSendReady, false);
  assert.equal(page.data.noteDirty, true);
  assert.deepEqual(Object.keys(page.onShareAppMessage({ target: { dataset: { kind: 'note-send' } } })), []);
});

test('block editor blur preserves the AI insertion cursor', async () => {
  let stream;
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: options => { stream = options; return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteTitle: '方案', noteBody: '123456', noteBlocks: [{ kind: 'paragraph', text: '123456' }] });
  page.onNoteBodyBlur({ detail: { cursor: 3 } });
  page.openNoteAIWriting();
  page.startNoteAI();
  stream.onDone('AI 补充');
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, '123AI 补充456');
  assert.equal(page.data.noteBlocks[0].text, '123AI 补充456');
});

test('a normalized saved response still freezes and shares once', async () => {
  const calls = [];
  const localBody = JSON.stringify({ blocks: [{ kind: 'paragraph', text: '正文' }], schema: 1 });
  const normalizedBody = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '正文' }] });
  const saved = { project_id: 'p', note_id: 'n', revision: 1, title: '提交标题', body: normalizedBody, body_format: 'article_v2', media_ids: [] };
  const page = pageHarness('projectnotes', {
    createProjectNote: async (_project, draft) => { calls.push('save'); assert.equal(draft.body, localBody); return { ...draft, ...saved }; },
    freezeProjectNoteVersion: async () => { calls.push('freeze'); return { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 1, title: saved.title, body: normalizedBody, body_format: 'article_v2', cover: null, media: [], project_snapshot: { name: '项目', location: '', building_area: 0, floors: 0, style: '' } }; },
    createProjectNoteShare: async versionID => { calls.push('share:' + versionID); return { share_id: 's', version_id: versionID, share_token: 'token' }; },
    mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._newNote = true; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '项目' }, noteTitle: '提交标题', noteBlocks: [{ kind: 'paragraph', text: '正文' }], noteBody: localBody, noteMedia: [] });
  await page.prepareProjectNoteSend();
  assert.deepEqual(calls, ['save', 'freeze', 'share:v1']);
  assert.equal(page.data.frozenVersion.version_id, 'v1');
  assert.equal(page.data.noteSendReady, true);
  assert.notEqual(page.onShareAppMessage({ target: { dataset: { kind: 'note-send' } } }).path, undefined);
});

test('discarding after a save-wait edit restores the submitted cover inputs and snapshot', async () => {
  let finish;
  const submitted = { title: '提交标题', body: '提交正文', body_format: 'plain', cover_media_id: 'cover-one', media_ids: ['cover-one', 'document-one'] };
  const page = pageHarness('projectnotes', {
    saveProjectNote: async () => new Promise(resolve => { finish = () => resolve({ project_id: 'p', note_id: 'n', revision: 3, ...submitted, media: [] }); }),
  }, { showModal: options => options.success({ confirm: true }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._noteCoverRemoved = true; page._noteNewCoverID = 'cover-one';
  page.setData({
    pageView: 'editor', selectedProject: { project_id: 'p' },
    note: { project_id: 'p', note_id: 'n', revision: 2, title: '旧题', body: '旧文', body_format: 'plain', media_ids: submitted.media_ids },
    noteTitle: submitted.title, noteBody: submitted.body,
    noteBlocks: [{ kind: 'paragraph', text: submitted.body }],
    noteMedia: [{ media_id: 'cover-one', kind: 'image' }, { media_id: 'document-one', kind: 'document' }],
  });
  page.rememberLoadedForms();
  const saving = page.saveProjectNote();
  page.setNoteTitle({ detail: { value: '等待期标题' } });
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '等待期正文' } });
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'document-one' } } });
  page._noteCoverRemoved = false; page._noteNewCoverID = '';
  finish(); await saving;
  await page.handleBack();
  assert.equal(page.data.noteTitle, submitted.title);
  assert.equal(page.data.noteBody, submitted.body);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteBlocks)), [{ kind: 'paragraph', text: submitted.body }]);
  assert.equal(page.data.noteStructuredEdited, false);
  assert.deepEqual(Array.from(page.data.noteMedia, item => item.media_id), submitted.media_ids);
  assert.equal(page._noteCoverRemoved, true);
  assert.equal(page._noteNewCoverID, 'cover-one');
});

test('structured preview exposes project documents without duplicating media', async () => {
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({
    selectedProject: { project_id: 'p' }, pageView: 'editor', editorMode: 'edit',
    note: { project_id: 'p', note_id: 'n', revision: 1, title: '方案', body: JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '正文' }] }), body_format: 'article_v2', media_ids: ['document-one'] },
    noteTitle: '方案', noteBlocks: [{ kind: 'paragraph', text: '正文' }], noteStructuredEdited: true,
    noteMedia: [{ media_id: 'document-one', kind: 'document', title: '方案.pdf', local_path: '/tmp/plan.pdf' }],
  });
  await page.previewNote();
  assert.equal(page.data.previewBodyFormat, 'article_v2');
  assert.equal(page.data.previewDocuments.length, 1);
  assert.equal(page.data.previewDocuments[0].media_id, 'document-one');
});

test('structured submissions omit empty placeholders and keep the editing model intact', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({
    selectedProject: { project_id: 'p' }, note: { project_id: 'p', note_id: 'n', revision: 1, body_format: 'plain' },
    noteTitle: '方案', noteBody: '',
  });
  page.setNoteBlocks([
    { kind: 'paragraph', text: '' },
    { kind: 'heading', text: '施工要点' },
    { kind: 'paragraph', text: '' },
    { kind: 'list', ordered: false, items: ['  ', '第二项'] },
    { kind: 'paragraph', text: '保留设计说明' },
  ]);
  assert.equal(page.data.noteBlocks.length, 5);
  const document = JSON.parse(page.data.noteBody);
  assert.deepEqual(document.blocks, [
    { kind: 'heading', level: 2, text: '施工要点' },
    { kind: 'list', ordered: false, items: ['第二项'] },
    { kind: 'paragraph', text: '保留设计说明' },
  ]);
  assert.equal(page.data.noteSendReady, false);

  page.setNoteBlocks([{ kind: 'paragraph', text: '' }]);
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.noteSendReady, false);
});

test('styled structured notes reopen read-only and preserve their document', () => {
  const body = JSON.stringify({ schema: 1, blocks: [
    { kind: 'paragraph', text: '保留样式', style: { align: 'center', font_size: 'large', border: 'box', spacing_before: 12, spacing_after: 8 } },
  ] });
  const note = { project_id: 'project-one', note_id: 'styled', revision: 3, title: '旧排版', body, body_format: 'article_v2', media_ids: [] };
  const page = pageHarness('projectnotes', {});
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, true);
  assert.equal(page.data.noteBlocks.length, 0);
  page.setNoteTitle({ detail: { value: '只改标题' } });
  const draft = page.noteDraft();
  assert.equal(draft.body, body);
  assert.equal(draft.body_format, 'article_v2');
});

test('block text obeys server byte limits with an actionable truncation message', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({
    selectedProject: { project_id: 'p' }, note: { project_id: 'p', note_id: 'n', revision: 1, body_format: 'plain' },
    noteTitle: '方案', noteBody: '',
  });
  page.setNoteBlocks([
    { kind: 'paragraph', text: '' },
    { kind: 'heading', text: '' },
    { kind: 'quote', text: '' },
    { kind: 'list', ordered: false, items: [''] },
  ]);
  page.setNoteBlockText({ currentTarget: { dataset: { index: 0 } }, detail: { value: '段' } });
  assert.equal(page.data.noteBlocks[0].text, '段');
  assert.equal(page.data.error, '');

  const longHeading = '题'.repeat(167);
  page.setNoteBlockText({ currentTarget: { dataset: { index: 1 } }, detail: { value: longHeading } });
  assert.equal(page.data.noteBlocks[1].text, '题'.repeat(166));
  assert.match(page.data.error, /小标题最多 500 字节/);

  const longQuote = '引'.repeat(3335);
  page.setNoteBlockText({ currentTarget: { dataset: { index: 2 } }, detail: { value: longQuote } });
  assert.equal(page.data.noteBlocks[2].text, '引'.repeat(3333));
  assert.match(page.data.error, /引用内容最多 10000 字节/);

  const longListItem = '项'.repeat(668);
  page.setNoteListItem({ currentTarget: { dataset: { index: 3, itemIndex: 0 } }, detail: { value: longListItem } });
  assert.equal(page.data.noteBlocks[3].items[0], '项'.repeat(666));
  assert.match(page.data.error, /列表条目最多 2000 字节/);

  page.setNoteBlockText({ currentTarget: { dataset: { index: 1 } }, detail: { value: '短标题' } });
  assert.equal(page.data.error, '');
});

test('block conversion applies destination UTF-8 byte limits with mixed characters', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({
    selectedProject: { project_id: 'p' }, note: { project_id: 'p', note_id: 'n', revision: 1, body_format: 'plain' },
    noteTitle: '方案', noteBody: '',
  });
  const heading501 = 'a'.repeat(250) + '题'.repeat(83) + 'bb';
  page.setNoteBlocks([{ kind: 'paragraph', text: heading501 }]);
  page.convertNoteBlock({ currentTarget: { dataset: { index: 0, to: 'heading' } } });
  assert.equal(utf8ByteLength(page.data.noteBlocks[0].text), 500);
  assert.equal(utf8ByteLength(heading501), 501);
  assert.match(page.data.error, /小标题最多 500 字节/);

  const quote10002 = '中'.repeat(3333) + 'xxx';
  page.setNoteBlocks([{ kind: 'paragraph', text: quote10002 }]);
  page.convertNoteBlock({ currentTarget: { dataset: { index: 0, to: 'quote' } } });
  assert.equal(utf8ByteLength(page.data.noteBlocks[0].text), 10000);
  assert.equal(utf8ByteLength(quote10002), 10002);
  assert.match(page.data.error, /引用内容最多 10000 字节/);
});

test('project documents pass local checks and preserve explicit titles', async () => {
  const uploads = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (projectID, path) => {
      uploads.push([projectID, path]);
      return { asset: { media_id: 'document-one', kind: 'document', title: '施工清单.docx', mime: 'application/vnd.openxmlformats-officedocument.wordprocessingml.document' } };
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' } });
  await page.uploadNoteMedia([{ path: '/tmp/施工清单.docx', name: '施工清单.docx', size: 20 * 1024 * 1024 }]);
  assert.deepEqual(uploads, [['project-one', '/tmp/施工清单.docx']]);
  assert.equal(page.data.noteMedia[0].kind, 'document');
  assert.equal(page.data.noteMedia[0].title, '施工清单.docx');

  await page.uploadNoteMedia([{ path: '/tmp/旧文档.doc', name: '旧文档.doc', size: 1024 }]);
  await page.uploadNoteMedia([{ path: '/tmp/超大.pdf', name: '超大.pdf', size: 21 * 1024 * 1024 }]);
  assert.equal(uploads.length, 1);
  assert.match(page.data.error, /PDF、无宏 DOCX 或无宏 PPTX|不能超过 20\.0 MB/);
});

test('send creates a share in the editor without opening the send preview page', async () => {
  let navigated = 0;
  let saved;
  const page = await savingNotePage({
    createProjectNote: async (_id, input) => (saved = { ...input, project_id: 'project-one', note_id: 'note-one', revision: 1 }),
    getProjectNote: async () => saved,
    // 固定版本回显已保存的笔记和它的素材，页面才认为版本与当前草稿相符。
    freezeProjectNoteVersion: async () => ({ version_id: 'version-one', note_id: saved.note_id, revision: 1, title: saved.title, body: saved.body, body_format: saved.body_format, cover: { media_id: saved.cover_media_id }, media: saved.media_ids.map(id => ({ media_id: id, kind: 'image' })), project_snapshot: { name: '项目', location: '', building_area: 0, floors: 0, style: '' } }),
    createProjectNoteShare: async () => ({ share_id: 'share-one', share_token: 'share-token', version_id: 'version-one' }),
  }, { navigateTo: () => { navigated++; } });
  page.setData({ noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/image-one.png' }] });
  const share = await page.prepareProjectNoteSend();
  assert.equal(share.share_token, 'share-token');
  assert.equal(page.data.activeShare.share_id, 'share-one');
  assert.equal(page.data.pageView, 'editor');
  assert.equal(navigated, 0);
  assert.equal(page.data.noteSendReady, true);
  assert.equal(page.onShareAppMessage({ target: { dataset: { kind: 'note-send' } } }).path, '/pages/projectnoteview/projectnoteview?pns=share-token');

  page.setNoteTitle({ detail: { value: '修改后的标题' } });
  assert.equal(page.data.noteSendReady, false);
  assert.deepEqual(JSON.parse(JSON.stringify(page.onShareAppMessage({ target: { dataset: { kind: 'note-send' } } }))), {});
});

test('send controls require the prepared and current note state', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /noteSendReady && activeShare/);
  assert.match(template, /!noteStructuredEdited/);
  assert.doesNotMatch(template, /_noteStructuredEdited/);
});

test('private media upload unwraps the project-only asset response', async () => {
  const page = pageHarness('projectnotes', { uploadProjectNoteMedia: async () => ({ project_id: 'project-one', owner_id: 'owner-one', asset: { media_id: 'private-image', kind: 'image', title: '现场.jpg' } }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.setData({ selectedProject: { project_id: 'project-one' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/photo.jpg', fileType: 'image' }]);
  assert.equal(page.data.noteMedia[0].media_id, 'private-image');
  assert.equal(page.data.noteMedia[0].title, '现场.jpg');
});

test('project list keeps its cursor and opens a deep-linked version beyond the initial page', async () => {
  const projects = Array.from({ length: 31 }, (_, index) => ({ project_id: `project-${index + 1}`, name: `项目${index + 1}` }));
  const listCalls = [];
  const page = pageHarness('projectnotes', {
    listProjectNoteProjects: async query => { listCalls.push(query || {}); return listCalls.length === 1 ? { items: projects.slice(0, 30), next_cursor: 'page-2' } : { items: projects.slice(30) }; },
    workbenchContext: async () => ({ owners: ['owner-one'] }),
    getProjectNoteProject: async () => ({ project: projects[30], notes: [{ note_id: 'note-first', title: '错误草稿', body: 'wrong', body_format: 'plain_text' }], versions: Array.from({ length: 50 }, (_, index) => ({ version_id: `old-${index}`, note_id: 'note-first' })), shares: [], feedbacks: [{ feedback_id: 'wrong', version_id: 'old-0' }], confirmations: [{ confirmation_id: 'wrong', version_id: 'old-0' }], truncated: { versions: true } }),
    getProjectNoteVersion: async (project, version) => { assert.equal(project, 'project-31'); assert.equal(version, 'wanted-51'); return { project_id: project, version_id: version, note_id: 'note-first', revision: 1, title: '真正历史版本', body_format: 'plain', body: '固定正文', media: [] }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._targetProjectID = 'project-31'; page._targetVersionID = 'wanted-51';
  await page.loadProjects(1);
  assert.equal(page.data.projects.length, 30);
  assert.equal(listCalls.length, 1);
  assert.equal(page.data.projectCursor, 'page-2');
  assert.equal(page.data.frozenVersion.version_id, 'wanted-51');
  assert.equal(page.data.note, null);
  assert.equal(page.data.feedbacks.length, 0);
  assert.equal(page.data.historyMode, true);
  assert.equal(page.data.versionView.body, '固定正文');
});

test('a V1 notification never renders or edits the latest V2 draft', async () => {
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', revision: 2, title: '新标题', body: '这是V2正文', body_format: 'plain' }], versions: [{ version_id: 'version-one', note_id: 'note-one', revision: 1 }], shares: [], feedbacks: [] }),
    getProjectNoteVersion: async () => ({ project_id: 'project-one', version_id: 'version-one', note_id: 'note-one', revision: 1, title: '旧标题', body: '这是V1正文', body_format: 'plain', media: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._targetVersionID = 'version-one';
  await page.openProject('project-one', 1);
  assert.equal(page.data.versionView.body, '这是V1正文');
  assert.equal(page.data.note, null);
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.historyMode, true);
});

test('failed exact version does not replace the requested historical view with a latest draft', async () => {
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', body: 'V2' }], versions: [{ version_id: 'version-two', note_id: 'note-one' }] }),
    getProjectNoteVersion: async () => { throw new Error('版本不可访问'); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._targetVersionID = 'version-one';
  await page.openProject('project-one', 1);
  assert.equal(page.data.versionView, null); assert.equal(page.data.note, null);
  assert.match(page.data.error, /不可访问/);
});

test('late fixed-version result after account change cannot restore private content', async () => {
  let token = 'account-a', finish;
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [], versions: [] }),
    getProjectNoteVersion: () => new Promise(resolve => { finish = resolve; }),
  }, { getStorageSync: key => key === 'token' ? token : '' });
  page._visible = true; page._token = token; page._epoch = 1; page._targetVersionID = 'version-one';
  const pending = page.openProject('project-one', 1); await new Promise(resolve => setTimeout(resolve, 0));
  token = 'account-b'; page._token = token; page._epoch += 1; page.clearProtected();
  finish({ project_id: 'project-one', version_id: 'version-one', body_format: 'plain', body: 'A的正文', media: [] });
  await pending;
  assert.equal(page.data.versionView, null); assert.equal(page.data.frozenVersion, null);
});

test('an unauthorized fixed-version media load hides the snapshot and stops queued downloads', async () => {
  const downloads = []; let finishSecond;
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [], versions: [] }),
    getProjectNoteVersion: async () => ({ project_id: 'project-one', version_id: 'version-one', body_format: 'plain', body: '固定正文', media: [{ media_id: 'image-one', kind: 'image' }, { media_id: 'image-two', kind: 'image' }, { media_id: 'image-three', kind: 'image' }] }),
    downloadProjectNoteMedia: async (_project, id) => { downloads.push(id); if (id === 'image-one') throw Object.assign(new Error('访问失效'), { statusCode: 403 }); return new Promise(resolve => { finishSecond = resolve; }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._targetVersionID = 'version-one';
  await page.openProject('project-one', 1);
  finishSecond('/tmp/image-two.png'); await new Promise(resolve => setTimeout(resolve, 0));
  assert.deepEqual(downloads, ['image-one', 'image-two']);
  assertCreatorGate(page, 403);
  assert.equal(page.data.versionView.body, '固定正文');
  assert.equal(page.data.versionMedia.some(item => !!item.local_path), false, 'late media must not fill the gated snapshot');
  assert.match(page.data.error, /访问权限.*已变更/);
});

test('Word opens the selected fixed version and late download cannot open across accounts', async () => {
  let token = 'account-a', finish; const opened = [], requested = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteWord: async (project, version) => { requested.push([project, version]); return new Promise(resolve => { finish = resolve; }); },
  }, { getStorageSync: key => key === 'token' ? token : '', openDocument: options => { opened.push(options); options.success(); } });
  page._visible = true; page._token = token; page._epoch = 1; page.setData({ selectedProject: { project_id: 'project-one' }, frozenVersion: { version_id: 'version-one' } });
  const pending = page.exportProjectNoteWord();
  token = 'account-b'; page._token = token; page._epoch += 1; page.clearProtected();
  finish('/tmp/v1.docx'); await pending;
  assert.deepEqual(requested, [['project-one', 'version-one']]); assert.equal(opened.length, 0);
});

test('designer Word preview disables the native forwarding menu', async () => {
  const opened = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteWord: async () => '/tmp/designer-v1.docx',
  }, { openDocument: options => { opened.push(options); options.success(); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, frozenVersion: { version_id: 'version-one' } });
  await page.exportProjectNoteWord();
  assert.equal(opened[0].showMenu, false);
});

test('shared Word download opens only after success and image saving reauthorizes original bytes', async () => {
  const opened = [], saved = [], downloads = [];
  const page = pageHarness('projectnoteview', {
    downloadSharedProjectNoteWord: async token => { downloads.push(['word', token]); return '/tmp/shared-v1.docx'; },
    downloadSharedProjectNoteMedia: async (token, id) => { downloads.push(['image', token, id]); return '/tmp/rechecked-original.png'; },
  }, { openDocument: options => { opened.push(options); options.success(); }, saveImageToPhotosAlbum: options => { saved.push(options.filePath); options.success(); } });
  page.onLoad({ pns: 'private-share-one' }); page._accountToken = 'session-token'; page._epoch = 1;
  page.setData({ view: { version: { version_id: 'version-one' } }, media: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/old-cache.png' }, { media_id: 'video-one', kind: 'video' }] });
  await page.exportSharedProjectNoteWord();
  assert.equal(opened[0].filePath, '/tmp/shared-v1.docx'); assert.equal(opened[0].fileType, 'docx'); assert.equal(opened[0].showMenu, false);
  await page.saveOriginalImage({ currentTarget: { dataset: { id: 'image-one' } } });
  await page.saveOriginalImage({ currentTarget: { dataset: { id: 'video-one' } } });
  assert.deepEqual(saved, ['/tmp/rechecked-original.png']);
  assert.deepEqual(downloads, [['word', 'private-share-one'], ['image', 'private-share-one', 'image-one']]);
});

test('private reader reports a named view only after the confirmed body is rendered', async () => {
  const reported = [];
  let acknowledged = 0;
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', sharer_id: 202 }, version: { version_id: 'version-one', body_format: 'plain', body: '客户正文', media: [] } };
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => view,
    viewSharedProjectNote: async (...args) => { reported.push(args); },
    openSharedProjectNote: async () => { acknowledged += 1; },
  });
  page.onLoad({ pns: 'private-share-one' });
  page._accountToken = 'session-token';
  page.__privateNoteIdentity = { shareToken: 'private-share-one', token: 'session-token', userID: 101 };
  let renderDone;
  page.setData = function setData(values, done) { Object.assign(this.data, values); if (done) renderDone = done; };
  const loading = page.loadShared();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.view.version.body, '客户正文');
  assert.equal(reported.length, 0);
  renderDone();
  await loading;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(reported.length, 1);
  assert.equal(reported[0][0], 'private-share-one');
  assert.match(reported[0][1], /^project-note-view-/);
  assert.ok(Number.isFinite(Date.parse(reported[0][4])));
  assert.equal(acknowledged, 0);
});

test('named view requires the exact confirmed account and excludes designer and member reading', async () => {
  const scenarios = [
    { identity: { shareToken: 'other-share', token: 'session-token', userID: 101 }, sharer: 202 },
    { identity: { shareToken: 'private-share-one', token: 'other-account', userID: 101 }, sharer: 202 },
    { identity: { shareToken: 'private-share-one', token: 'session-token', userID: 999 }, sharer: 202 },
    { identity: { shareToken: 'private-share-one', token: 'session-token', userID: 101 }, sharer: 101 },
  ];
  for (const scenario of scenarios) {
    let reports = 0;
    const page = pageHarness('projectnoteview', {
      getSharedProjectNote: async () => ({ share: { share_id: 'share-one', sharer_id: scenario.sharer }, version: { version_id: 'version-one', body_format: 'plain', body: '正文', media: [] } }),
      viewSharedProjectNote: async () => { reports += 1; },
    });
    page.onLoad({ pns: 'private-share-one' });
    page._accountToken = 'session-token';
    page.__privateNoteIdentity = scenario.identity;
    await page.loadShared();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(reports, 0);
  }

  let memberReports = 0;
  const member = pageHarness('projectnoteview', {
    version: async () => ({ project: { project_id: 'project-one' }, version: { version_id: 'version-one', body_format: 'plain', body: '成员正文', media: [] } }),
    viewSharedProjectNote: async () => { memberReports += 1; },
  });
  member.onLoad({ project_id: 'project-one' });
  member._memberVersionID = 'version-one';
  member.__privateNoteIdentity = { shareToken: 'private-share-one', token: 'session-token', userID: 101 };
  await member.loadShared();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(memberReports, 0);
});

test('failed named view retries with the same idempotency id after same-account revalidation', async () => {
  const eventIDs = [];
  const view = { share: { share_id: 'share-one', sharer_id: 202 }, version: { version_id: 'version-one', revision: 1, body_format: 'plain', body: '正文', media: [] } };
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => view,
    viewSharedProjectNote: async (_token, eventID) => {
      eventIDs.push(eventID);
      if (eventIDs.length === 1) throw new Error('network interrupted');
    },
  });
  page.onLoad({ pns: 'private-share-one' });
  page._accountToken = 'session-token';
  page.__privateNoteIdentity = { shareToken: 'private-share-one', token: 'session-token', userID: 101 };
  await page.loadShared();
  await new Promise(resolve => setImmediate(resolve));
  await page.revalidateShared();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(eventIDs.length, 2);
  assert.equal(eventIDs[0], eventIDs[1]);
});

test('account switch invalidates an in-flight named view before the new identity reports', async () => {
  let token = 'account-a', finishFirst;
  const eventIDs = [];
  const view = { share: { share_id: 'share-one', sharer_id: 202 }, version: { version_id: 'version-one', revision: 1, body_format: 'plain', body: '正文', media: [] } };
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => view,
    viewSharedProjectNote: async (_share, eventID) => {
      eventIDs.push(eventID);
      if (eventIDs.length === 1) return new Promise(resolve => { finishFirst = resolve; });
    },
  }, { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '' });
  page.onLoad({ pns: 'private-share-one' });
  page._accountToken = token;
  page.__privateNoteIdentity = { shareToken: 'private-share-one', token, userID: 101 };
  await page.loadShared();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(eventIDs.length, 1);

  page._feedbackAttempt = { key: 'old-account-key' };
  token = 'account-b';
  await page.onShow();
  assert.equal(page._feedbackAttempt, null);
  finishFirst();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(eventIDs.length, 1);

  page.__privateNoteIdentity = { shareToken: 'private-share-one', token, userID: 101 };
  await page.revalidateShared();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(eventIDs.length, 2);
  assert.notEqual(eventIDs[0], eventIDs[1]);
});

test('private share login delegates to the profile gate before generic navigation', () => {
  const navigations = [];
  const page = pageHarness('projectnoteview', {}, { navigateTo: options => navigations.push(options.url) });
  page.onLoad({ pns: 'private-share-one' });
  let requested = 0;
  page.requestPrivateNoteLogin = () => { requested += 1; return true; };
  page.goLogin();
  assert.equal(requested, 1);
  assert.deepEqual(navigations, []);
  page.requestPrivateNoteLogin = () => false;
  page.goLogin();
  assert.deepEqual(navigations, ['/pages/login/login?from=share-view']);
});

test('failed shared export or revoked original image never opens or saves a cached file', async () => {
  const opened = [], saved = [];
  const page = pageHarness('projectnoteview', {
    downloadSharedProjectNoteWord: async () => { throw new Error('分享已撤回'); },
    downloadSharedProjectNoteMedia: async () => { throw new Error('分享已撤回'); },
  }, { openDocument: options => opened.push(options), saveImageToPhotosAlbum: options => saved.push(options) });
  page.onLoad({ pns: 'private-share-one' }); page._accountToken = 'session-token'; page._epoch = 1;
  page.setData({ view: { version: { version_id: 'version-one' } }, media: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/old-cache.png' }] });
  await page.exportSharedProjectNoteWord();
  await page.saveOriginalImage({ currentTarget: { dataset: { id: 'image-one' } } });
  assert.equal(opened.length, 0); assert.equal(saved.length, 0); assert.match(page.data.notice, /撤回/);
});

test('an in-flight Word download cannot open after switching the selected project version', async () => {
  let finish; const opened = [];
  const page = pageHarness('projectnotes', { downloadProjectNoteWord: () => new Promise(resolve => { finish = resolve; }) }, { openDocument: options => { opened.push(options); options.success(); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'project-one' }, frozenVersion: { version_id: 'version-one' } });
  const pending = page.exportProjectNoteWord();
  page.setData({ selectedProject: { project_id: 'project-two' }, frozenVersion: { version_id: 'version-two' }, busy: false });
  finish('/tmp/old-version.docx'); await pending;
  assert.equal(opened.length, 0);
});

test('approved join request refreshes the member page and confirmer is selected from its rows', async () => {
  let reads = 1;
  const detail = () => ({ project: { project_id: 'project-one', name: '张宅', confirmer_id: reads > 1 ? 202 : 0 }, notes: [], versions: [], shares: [], feedbacks: [], confirmations: [], truncated: {}, members: [{ actor_id: 202, active: true }] });
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => { reads += 1; return detail(); }, approveProjectJoinRequest: async () => ({}), listProjectJoinRequests: async () => ({ items: [] }), listProjectInvitations: async () => ({ items: [] }), listProjectNoteMembers: async () => ({ items: [{ actor_id: 202, active: true }] }), setProjectNoteConfirmer: async () => ({}), mutationKey: () => 'approval-key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.setData({ selectedProject: { project_id: 'project-one' } });
  await page.approveProjectJoinRequest({ currentTarget: { dataset: { id: 'request-one' } } });
  assert.equal(page.data.memberRows[0].actor_id, 202);
  await page.setProjectNoteConfirmer({ currentTarget: { dataset: { account: 202 } } });
  assert.equal(page.data.selectedProject.confirmer_id, 202);
});

test('private share card uses pns only and never enters public tracking or a fabricated H5 URL', () => {
  const source = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.ts'), 'utf8');
  assert.match(source, /pages\/projectnoteview\/projectnoteview\?pns=/);
  assert.doesNotMatch(source, /(?:\?|&)st=|utils\/tracking|https:\/\//);
  assert.match(source, /shareReady/);
});

test('private reader template uses native branches for view, rich text, truncation and completed confirmation', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.wxml'), 'utf8');
  const document = fs.readFileSync(path.join(root, 'components/project-note-document/note-document.wxml'), 'utf8');
  assert.doesNotMatch(template, /wx:else-if=/);
  assert.match(template, /<block\s+wx:elif="\{\{view\}\}">/);
  assert.match(template, /<template[^>]+is="note-document"/);
  assert.match(document, /format === 'rich_text'/);
  assert.match(document, /nodes="\{\{body\}\}"/);
  assert.match(document, />\{\{body\}\}<\/text>/);
  assert.match(template, /wx:if="\{\{view\.activity_truncated\}\}"[^>]*>[^<]*最近 50 条评论/);
  assert.match(template, /wx:if="\{\{!memberMode && !canReturnToEditor && \(canConfirm \|\| confirmed\)\}\}"\s+class="card confirm"/);
  assert.match(template, /disabled="\{\{busy \|\| confirmed\}\}"/);
});

test('live project share refreshes to the latest version and shows its update time', async () => {
  const views = [
    {
      project: { project_id: 'project-one', name: '张宅' },
      share: { share_id: 'share-one', is_live: true },
      version: { version_id: 'version-one', revision: 1, title: '首版', body_format: 'plain', body: '旧正文', media: [], frozen_at: '2026-12-05T10:30:00Z' },
      feedbacks: [], resolutions: [],
    },
    {
      project: { project_id: 'project-one', name: '张宅' },
      share: { share_id: 'share-one', is_live: true },
      version: { version_id: 'version-two', revision: 2, title: '最新版', body_format: 'plain', body: '新正文', media: [], frozen_at: '2026-12-05T11:30:00Z' },
      feedbacks: [], resolutions: [],
    },
  ];
  let reads = 0;
  const page = pageHarness('projectnoteview', { getSharedProjectNote: async () => views[reads++] || views[1] });
  page.onLoad({ pns: 'live-share-token' });
  await page.loadShared();
  assert.equal(page.data.view.version.version_id, 'version-one');
  assert.match(page.data.updatedAtLabel, /2026/);
  await page.revalidateShared();
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.view.version.body, '新正文');
  assert.equal(page.data.error, '');

  const template = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.wxml'), 'utf8');
  assert.match(template, /最近更新/);
  assert.match(template, /\{\{updatedAtLabel\}\}/);
  assert.match(template, /实时同步/);
});

test('legacy project share still rejects a changed version on foreground recheck', async () => {
  const first = {
    project: { project_id: 'project-one', name: '张宅' },
    share: { share_id: 'share-one', is_live: false },
    version: { version_id: 'version-one', revision: 1, title: '固定版', body_format: 'plain', body: '固定正文', media: [] },
    feedbacks: [], resolutions: [],
  };
  const changed = {
    ...first,
    share: { share_id: 'share-one', is_live: false },
    version: { version_id: 'version-two', revision: 2, title: '新版', body_format: 'plain', body: '新版正文', media: [] },
  };
  let reads = 0;
  const page = pageHarness('projectnoteview', { getSharedProjectNote: async () => (reads++ ? changed : first) });
  page.onLoad({ pns: 'legacy-share-token' });
  await page.loadShared();
  await page.revalidateShared();
  assert.equal(page.data.view, null);
  assert.equal(page.data.error, '分享内容已更新，请重新打开。');
});

test('owner confirmation conflict reopens latest content and waits for reconfirmation', async () => {
  const base = {
    project: { project_id: 'project-one' },
    share: { share_id: 'share-one', is_live: true },
  };
  const views = [
    { ...base, version: { version_id: 'version-two', revision: 2, title: '旧页版', body_format: 'plain', body: '旧正文', media: [] }, feedbacks: [], resolutions: [], can_confirm: true },
    { ...base, version: { version_id: 'version-three', revision: 3, title: '最新版', body_format: 'plain', body: '新正文', media: [] }, feedbacks: [], resolutions: [], can_confirm: true },
  ];
  const calls = [];
  let reads = 1;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)],
    mutationKey: prefix => `${prefix}-${calls.length + 1}`,
    confirmSharedProjectNote: async (...args) => {
      calls.push(args);
      if (calls.length === 1) throw Object.assign(new Error('方案版本已更新'), { statusCode: 409 });
      return { confirmation_id: 'confirmation-one', version_id: views[1].version.version_id };
    },
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1;
  page._accountToken = 'session-token';
  page._accessVerified = true;
  page.setData({ view: views[0], canConfirm: true, shareReady: true });
  await page.confirmVersion();
  assert.deepEqual(calls[0].slice(0, 3), ['live-share-token', 'project-note-confirm-1', 'version-two']);
  assert.equal(calls[0][3].actor_id, 101);
  assert.match(calls[0][3].operation_id, /^project-note-confirm-/);
  await page.confirmVersion();
  assert.deepEqual(calls[1].slice(0, 3), ['live-share-token', 'project-note-confirm-2', 'version-three']);
  assert.notEqual(calls[1][3].operation_id, calls[0][3].operation_id);
  assert.equal(calls[1][2], 'version-three');
  assert.equal(page.data.confirmed, true);
  assert.equal(page.data.view.confirmation.version_id, 'version-three');
});

test('feedback 409 revalidation keeps newer input only for the owning account attempt', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let reads = 0, rejectFeedback, finishRead;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => {
      reads += 1;
      return reads === 3 ? new Promise(resolve => { finishRead = resolve; }) : views[Math.min(reads - 1, views.length - 1)];
    },
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: () => new Promise((resolve, reject) => { rejectFeedback = reject; }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = 'session-token'; page._epoch = 1; page._accessVerified = true;
  page.setData({ view: views[0], feedbackText: '提交时意见', satisfaction: 'needs_adjustment' });
  await page.readSharedView();
  const pending = page.submitFeedback();
  page.setFeedbackText({ detail: { value: '等待中意见' } });
  rejectFeedback(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await new Promise(resolve => setImmediate(resolve));
  page.setFeedbackText({ detail: { value: '重验期间最新意见' } });
  finishRead(views[1]); await pending;
  assert.equal(page._feedbackAttempt, null);
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.feedbackText, '重验期间最新意见');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /方案已更新/);
});

test('old feedback 409 revalidation cannot overwrite a newer same-account attempt', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let finishRead, rejectOld;
  const feedbacks = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, _version, identity) => new Promise((resolve, reject) => {
      feedbacks.push({ text, identity, resolve, reject });
    }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: views[0], feedbackText: '旧尝试意见', satisfaction: 'needs_adjustment' });
  const oldPending = page.submitFeedback();
  page.setFeedbackText({ detail: { value: '旧等待期编辑' } });
  feedbacks[0].reject(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await new Promise(resolve => setImmediate(resolve));

  page.setData({ busy: false });
  page._feedbackBusyAttempt = null;
  page._accessVerified = true;
  page.setFeedbackText({ detail: { value: '新尝试意见' } });
  const newPending = page.submitFeedback();
  finishRead(views[0]);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.feedbackText, '新尝试意见');
  assert.equal(page.data.notice, '');
  feedbacks[1].resolve({ feedback_id: 'feedback-new', version_id: 'version-two', text: '新尝试意见' });
  await Promise.all([oldPending, newPending]);
  assert.equal(page.data.view.version.version_id, 'version-one');
  assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-new');
  assert.equal(page.data.feedbackText, '');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /评论已发送/);
});

test('cross-account feedback 409 discards revalidation without writing old input', async () => {
  let token = 'account-a', rejectFeedback;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => { throw new Error('must not revalidate after account switch'); },
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: () => new Promise((resolve, reject) => { rejectFeedback = reject; }),
  }, { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: token === 'account-a' ? 101 : 102 } : '' });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '正文', media: [] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = token; page._epoch = 1; page._accessVerified = true;
  page.setData({ view, feedbackText: 'A账号意见' });
  const pending = page.submitFeedback();
  token = 'account-b'; page.onShow(); await new Promise(resolve => setTimeout(resolve, 0));
  rejectFeedback(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await pending;
  assert.equal(page.data.view, null);
  assert.equal(page.data.feedbackText, '');
  assert.equal(page.data.busy, false);
});

test('a late confirmation success cannot finish a newer confirmation attempt', async () => {
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], can_confirm: true };
  const pendingConfirmations = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => view,
    mutationKey: () => 'confirm-key',
    confirmSharedProjectNote: () => new Promise(resolve => { pendingConfirmations.push(resolve); }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, canConfirm: true, shareReady: true });
  const oldAttempt = page.confirmVersion();
  page.setData({ busy: false });
  const newAttempt = page.confirmVersion();
  assert.notEqual(page._confirmAttempt, null);
  pendingConfirmations[0]({ confirmation_id: 'old-confirmation', version_id: 'version-one' }); await oldAttempt;
  assert.equal(page.data.confirmed, false);
  assert.equal(page.data.view.confirmation, undefined);
  assert.equal(page.data.busy, true);
  pendingConfirmations[1]({ confirmation_id: 'new-confirmation', version_id: 'version-one' }); await newAttempt;
  assert.equal(page.data.confirmed, true);
  assert.equal(page.data.view.confirmation.confirmation_id, 'new-confirmation');
  assert.equal(page.data.busy, false);
});

test('old confirmation 409 revalidation cannot finish a newer same-account attempt', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let finishRead, rejectOld;
  const confirmations = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
    mutationKey: () => 'confirm-key',
    confirmSharedProjectNote: (_token, _key, versionID, identity) => new Promise((resolve, reject) => {
      confirmations.push({ versionID, identity, resolve, reject });
    }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: views[0], canConfirm: true, shareReady: true });
  const oldPending = page.confirmVersion();
  confirmations[0].reject(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await new Promise(resolve => setImmediate(resolve));
  page.setData({ busy: false });
  page._confirmBusyAttempt = null;
  page._accessVerified = true;
  const newPending = page.confirmVersion();
  finishRead(views[0]);
  await new Promise(resolve => setImmediate(resolve));
  confirmations[1].resolve({ confirmation_id: 'confirmation-new', version_id: 'version-one' });
  await Promise.all([oldPending, newPending]);
  assert.equal(page.data.confirmed, true);
  assert.equal(page.data.view.version.version_id, 'version-one');
  assert.equal(page.data.view.confirmation.confirmation_id, 'confirmation-new');
  assert.equal(page.data.busy, false);
});

test('old feedback 409 cannot unlock a newer confirmation attempt', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [], resolutions: [], can_confirm: true };
  const view = { ...base, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] } };
  let finishRead, rejectFeedback;
  const confirmations = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
    mutationKey: () => 'mutation-key',
    addSharedProjectNoteFeedback: () => new Promise((resolve, reject) => { rejectFeedback = reject; }),
    confirmSharedProjectNote: (_token, _key, versionID, identity) => new Promise(resolve => {
      confirmations.push({ versionID, identity, resolve });
    }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, feedbackText: '旧反馈', canConfirm: true, shareReady: true });
  const oldFeedback = page.submitFeedback();
  rejectFeedback(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await new Promise(resolve => setImmediate(resolve));

  page.setData({ busy: false });
  page._feedbackAttempt = null;
  page._feedbackBusyAttempt = null;
  page._accessVerified = true;
  page.setData({ feedbackText: '' });
  const newConfirm = page.confirmVersion();
  finishRead(view);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.busy, true);
  assert.equal(page._busyOwner.kind, 'confirm');
  assert.equal(page._confirmBusyAttempt !== null, true);
  assert.equal(page.data.confirmed, false);
  confirmations[0].resolve({ confirmation_id: 'confirmation-new', version_id: 'version-one' });
  await Promise.all([oldFeedback, newConfirm]);
  assert.equal(page._busyOwner, null);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.confirmed, true);
});

test('old confirmation 409 cannot unlock a newer feedback attempt', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [], resolutions: [], can_confirm: true };
  const view = { ...base, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] } };
  let finishRead, rejectConfirm;
  const feedbacks = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
    mutationKey: () => 'mutation-key',
    confirmSharedProjectNote: () => new Promise((resolve, reject) => { rejectConfirm = reject; }),
    addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, _version, identity) => new Promise(resolve => {
      feedbacks.push({ text, identity, resolve });
    }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, feedbackText: '新反馈', canConfirm: true, shareReady: true });
  const oldConfirm = page.confirmVersion();
  rejectConfirm(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await new Promise(resolve => setImmediate(resolve));

  page.setData({ busy: false });
  page._confirmAttempt = null;
  page._confirmBusyAttempt = null;
  page._accessVerified = true;
  const newFeedback = page.submitFeedback();
  finishRead(view);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.busy, true);
  assert.equal(page._busyOwner.kind, 'feedback');
  assert.equal(page._feedbackBusyAttempt !== null, true);
  feedbacks[0].resolve({ feedback_id: 'feedback-new', version_id: 'version-one', text: '新反馈' });
  await Promise.all([oldConfirm, newFeedback]);
  assert.equal(page._busyOwner, null);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-new');
});

test('late video refresh cannot erase a feedback that succeeds while its ticket is pending', async () => {
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [{ media_id: 'video-one', kind: 'video' }] }, feedbacks: [], resolutions: [] };
  let finishRead, finishVideo;
  let feedback;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
    getSharedProjectNoteMediaPlayback: () => new Promise(resolve => { finishVideo = resolve; }),
    mutationKey: () => 'feedback-key',
    addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, versionID, identity) => new Promise(resolve => {
      feedback = { text, versionID, identity, resolve };
    }),
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, feedbackText: '交错提交的意见', media: [{ media_id: 'video-one', kind: 'video', local_path: '/tmp/old-ticket' }] });
  const pendingFeedback = page.submitFeedback();
  const pendingRefresh = page.revalidateShared();
  finishRead(view);
  await new Promise(resolve => setImmediate(resolve));
  feedback.resolve({ feedback_id: 'feedback-live', version_id: 'version-one', text: '交错提交的意见' });
  await pendingFeedback;
  assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-live');
  assert.equal(page.data.feedbackRows[0].feedback_id, 'feedback-live');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /评论已发送/);

  finishVideo({ url: '/tmp/new-ticket', expires_at: '2026-12-06T08:00:00Z' });
  await pendingRefresh;
  assert.equal(page.data.view.version.version_id, 'version-one');
  assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-live');
  assert.equal(page.data.feedbackRows[0].feedback_id, 'feedback-live');
  assert.equal(page.data.media[0].local_path, '/tmp/new-ticket');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /评论已发送/);
});

for (const extension of ['js', 'ts']) {
  test(`${extension}: late video refresh cannot erase feedback or confirmation`, async () => {
    const scenario = async (kind) => {
      const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [{ media_id: 'video-one', kind: 'video' }] }, feedbacks: [], resolutions: [], can_confirm: true };
      let finishRead, finishVideo;
      let finishInteraction;
      const page = pageHarness('projectnoteview', {
        getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
        getSharedProjectNoteMediaPlayback: () => new Promise(resolve => { finishVideo = resolve; }),
        mutationKey: () => `${kind}-key`,
        addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, versionID, identity) => new Promise(resolve => {
          finishInteraction = () => resolve({ feedback_id: 'feedback-live', version_id: versionID, text, identity });
        }),
        confirmSharedProjectNote: (_token, _key, versionID, identity) => new Promise(resolve => {
          finishInteraction = () => resolve({ confirmation_id: 'confirmation-live', version_id: versionID, identity });
        }),
      }, {}, extension);
      page.onLoad({ pns: 'live-share-token' });
      page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
      page.setData({ view, canConfirm: true, shareReady: true, feedbackText: '交错提交的意见', media: [{ media_id: 'video-one', kind: 'video', local_path: '/tmp/old-ticket' }] });
      const pendingInteraction = kind === 'feedback' ? page.submitFeedback() : page.confirmVersion();
      const pendingRefresh = page.revalidateShared();
      finishRead(view);
      await new Promise(resolve => setImmediate(resolve));
      finishInteraction();
      await pendingInteraction;
      assert.equal(page.data.busy, false);
      assert.equal(kind === 'feedback' ? page.data.view.feedbacks[0].feedback_id : page.data.view.confirmation.confirmation_id, kind === 'feedback' ? 'feedback-live' : 'confirmation-live');
      finishVideo({ url: '/tmp/new-ticket', expires_at: '2026-12-06T08:00:00Z' });
      await pendingRefresh;
      assert.equal(page.data.view.version.version_id, 'version-one');
      assert.equal(page.data.media[0].local_path, '/tmp/new-ticket');
      assert.equal(page.data.busy, false);
      assert.equal(kind === 'feedback' ? page.data.view.feedbacks[0].feedback_id : page.data.view.confirmation.confirmation_id, kind === 'feedback' ? 'feedback-live' : 'confirmation-live');
      assert.equal(kind === 'feedback' ? page.data.view.confirmation : page.data.view.feedbacks.length, kind === 'feedback' ? undefined : 0);
      assert.equal(page.data.confirmed, kind === 'confirmation');
      assert.match(page.data.notice, kind === 'feedback' ? /评论已发送/ : /已确认当前固定版本/);
    };
    await scenario('feedback');
    await scenario('confirmation');
  });

  test(`${extension}: completed 409 releases ownership across real background and foreground`, async () => {
    const scenario = async (oldKind) => {
      const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], resolutions: [], can_confirm: true };
      const reads = [];
      let rejectOld;
      const interactions = [];
      const page = pageHarness('projectnoteview', {
        getSharedProjectNote: () => new Promise(resolve => { reads.push(resolve); }),
        mutationKey: () => 'mutation-key',
        addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, versionID, identity) => new Promise((resolve, reject) => {
          interactions.push({ kind: 'feedback', text, versionID, identity, resolve, reject });
        }),
        confirmSharedProjectNote: (_token, _key, versionID, identity) => new Promise((resolve, reject) => {
          interactions.push({ kind: 'confirmation', versionID, identity, resolve, reject });
        }),
      }, {}, extension);
      page.onLoad({ pns: 'live-share-token' });
      page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
      page.setData({ view, canConfirm: true, shareReady: true, feedbackText: '当前账号的意见' });
      const oldOperation = oldKind === 'feedback' ? page.submitFeedback() : page.confirmVersion();
      const oldInteraction = interactions[0];
      oldInteraction.reject(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
      await new Promise(resolve => setImmediate(resolve));
      page.onHide();
      const onShowResult = page.onShow();
      reads.forEach(resolve => resolve(view));
      await onShowResult;
      await new Promise(resolve => setImmediate(resolve));
      assert.equal(page._busyOwner, null);
      assert.equal(page._feedbackBusyAttempt, null);
      assert.equal(page._confirmBusyAttempt, null);
      assert.equal(page.data.busy, false);
      const newOperation = oldKind === 'feedback' ? page.confirmVersion() : page.submitFeedback();
      const newInteraction = interactions[1];
      assert.equal(newInteraction.kind, oldKind === 'feedback' ? 'confirmation' : 'feedback');
      assert.equal(page.data.busy, true);
      newInteraction.resolve(oldKind === 'feedback'
        ? { confirmation_id: 'confirmation-new', version_id: 'version-one', identity: newInteraction.identity }
        : { feedback_id: 'feedback-new', version_id: 'version-one', text: newInteraction.text, identity: newInteraction.identity });
      await Promise.all([oldOperation, newOperation]);
      assert.equal(page._busyOwner, null);
      assert.equal(page.data.busy, false);
      assert.equal(oldKind === 'feedback' ? page.data.confirmed : page.data.view.feedbacks[0].feedback_id, oldKind === 'feedback' ? true : 'feedback-new');
    };
    await scenario('feedback');
    await scenario('confirmation');
  });

  test(`${extension}: old success packets cannot unlock the opposite pending operation`, async () => {
    const scenario = async (oldKind) => {
      const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], resolutions: [], can_confirm: true };
      const reads = [];
      const interactions = [];
      const page = pageHarness('projectnoteview', {
        getSharedProjectNote: () => new Promise(resolve => { reads.push(resolve); }),
        mutationKey: () => 'mutation-key',
        addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, versionID, identity) => new Promise(resolve => {
          interactions.push({ kind: 'feedback', text, versionID, identity, resolve });
        }),
        confirmSharedProjectNote: (_token, _key, versionID, identity) => new Promise(resolve => {
          interactions.push({ kind: 'confirmation', versionID, identity, resolve });
        }),
      }, {}, extension);
      page.onLoad({ pns: 'live-share-token' });
      page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
      page.setData({ view, canConfirm: true, shareReady: true, feedbackText: '当前账号的意见' });
      const oldOperation = oldKind === 'feedback' ? page.submitFeedback() : page.confirmVersion();
      const oldInteraction = interactions[0];
      page.onHide();
      const onShowResult = page.onShow();
      reads.forEach(resolve => resolve(view));
      await onShowResult;
      await new Promise(resolve => setImmediate(resolve));
      const newOperation = oldKind === 'feedback' ? page.confirmVersion() : page.submitFeedback();
      const newInteraction = interactions[1];
      assert.equal(newInteraction.kind, oldKind === 'feedback' ? 'confirmation' : 'feedback');
      assert.equal(page.data.busy, true);
      oldInteraction.resolve(oldKind === 'feedback'
        ? { feedback_id: 'feedback-old', version_id: 'version-one', text: oldInteraction.text, identity: oldInteraction.identity }
        : { confirmation_id: 'confirmation-old', version_id: 'version-one', identity: oldInteraction.identity });
      await oldOperation;
      assert.equal(page.data.busy, true);
      assert.doesNotMatch(page.data.notice, oldKind === 'feedback' ? /评论已发送/ : /已确认当前固定版本/);
      newInteraction.resolve(oldKind === 'feedback'
        ? { confirmation_id: 'confirmation-new', version_id: 'version-one', identity: newInteraction.identity }
        : { feedback_id: 'feedback-new', version_id: 'version-one', text: newInteraction.text, identity: newInteraction.identity });
      await newOperation;
      assert.equal(page.data.busy, false);
      assert.equal(oldKind === 'feedback'
        ? page.data.view.confirmation.confirmation_id
        : page.data.view.feedbacks[0].feedback_id,
      oldKind === 'feedback' ? 'confirmation-new' : 'feedback-new');
      assert.match(page.data.notice, oldKind === 'feedback' ? /已确认当前固定版本/ : /评论已发送/);
    };
    await scenario('feedback');
    await scenario('confirmation');
  });

  test(`${extension}: late video refresh preserves both successful feedback and confirmation`, async () => {
    const scenario = async (firstKind) => {
      const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [{ media_id: 'video-one', kind: 'video' }] }, feedbacks: [], resolutions: [], can_confirm: true };
      let finishRead, finishVideo, finishFeedback, finishConfirmation;
      const page = pageHarness('projectnoteview', {
        getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
        getSharedProjectNoteMediaPlayback: () => new Promise(resolve => { finishVideo = resolve; }),
        mutationKey: () => 'mutation-key',
        addSharedProjectNoteFeedback: (_token, text, _key, _satisfaction, versionID, identity) => new Promise(resolve => {
          finishFeedback = () => resolve({ feedback_id: 'feedback-live', version_id: versionID, text, identity });
        }),
        confirmSharedProjectNote: (_token, _key, versionID, identity) => new Promise(resolve => {
          finishConfirmation = () => resolve({ confirmation_id: 'confirmation-live', version_id: versionID, identity });
        }),
      }, {}, extension);
      page.onLoad({ pns: 'live-share-token' });
      page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
      page.setData({ view, canConfirm: true, shareReady: true, feedbackText: '同版成功意见', media: [{ media_id: 'video-one', kind: 'video', local_path: '/tmp/old-ticket' }] });
      const firstOperation = firstKind === 'feedback' ? page.submitFeedback() : page.confirmVersion();
      page.setData({ busy: false });
      const secondOperation = firstKind === 'feedback' ? page.confirmVersion() : page.submitFeedback();
      const pendingRefresh = page.revalidateShared();
      finishRead(view);
      await new Promise(resolve => setImmediate(resolve));
      (firstKind === 'feedback' ? finishFeedback : finishConfirmation)();
      await firstOperation;
      (firstKind === 'feedback' ? finishConfirmation : finishFeedback)();
      await secondOperation;
      finishVideo({ url: '/tmp/new-ticket', expires_at: '2026-12-06T08:00:00Z' });
      await pendingRefresh;
      assert.equal(page.data.view.feedbacks[0].feedback_id, 'feedback-live');
      assert.equal(page.data.feedbackRows[0].feedback_id, 'feedback-live');
      assert.equal(page.data.view.confirmation.confirmation_id, 'confirmation-live');
      assert.equal(page.data.confirmed, true);
      assert.equal(page.data.media[0].local_path, '/tmp/new-ticket');
      assert.equal(page.data.busy, false);
      assert.match(page.data.notice, firstKind === 'feedback' ? /已确认当前固定版本/ : /评论已发送/);
    };
    await scenario('feedback');
    await scenario('confirmation');
  });

  test(`${extension}: idempotency conflict releases ownership before failed media revalidation`, async () => {
    const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [{ media_id: 'video-one', kind: 'video' }] }, feedbacks: [], resolutions: [], can_confirm: true };
    let finishRead, finishVideo;
    const page = pageHarness('projectnoteview', {
      getSharedProjectNote: () => new Promise(resolve => { finishRead = resolve; }),
      getSharedProjectNoteMediaPlayback: () => new Promise((_resolve, reject) => { finishVideo = reject; }),
      mutationKey: () => 'mutation-key',
      addSharedProjectNoteFeedback: async () => { throw Object.assign(new Error('反馈幂等标识已用于其他内容'), { statusCode: 409 }); },
    }, {}, extension);
    page.onLoad({ pns: 'live-share-token' });
    page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
    page.setData({ view, canConfirm: true, shareReady: true, feedbackText: '请调整厨房', media: [{ media_id: 'video-one', kind: 'video', local_path: '/tmp/old-ticket' }] });
    await page.submitFeedback();
    assert.equal(page.data.busy, false);
    assert.equal(page._busyOwner, null);
    const pendingRefresh = page.revalidateShared();
    finishRead(view);
    await new Promise(resolve => setImmediate(resolve));
    finishVideo(Object.assign(new Error('视频签名失败'), { statusCode: 500 }));
    await pendingRefresh;
    assert.equal(page._busyOwner, null);
    assert.equal(page.data.busy, false);
    assert.equal(page.data.media[0].preview_error, '素材加载失败');
  });
}

test('first live media load binds the frozen version before view rendering', async () => {
  const seen = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNoteMediaPlayback: async (token, id, identity, versionID) => {
      seen.push({ token, id, identity, versionID });
      return { url: '/api/v1/shared-video/ticket?sig=one' };
    },
  });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', title: '首屏', body_format: 'plain', body: '正文', media: [{ media_id: 'video-one', kind: 'video' }] } };
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = 'session-token'; page._epoch = 1; page._accessVerified = true; page._loadedView = view;
  const media = await page.loadSharedAsset(view.version.media[0], 'media-attempt-one');
  assert.equal(seen.length, 1);
  assert.equal(seen[0].token, 'live-share-token');
  assert.equal(seen[0].id, 'video-one');
  assert.equal(seen[0].identity.actor_id, 101);
  assert.equal(seen[0].identity.operation_id, 'media-attempt-one');
  assert.equal(seen[0].versionID, 'version-one');
  assert.equal(media.local_path, '/api/v1/shared-video/ticket?sig=one');
});

test('live save original reauthorizes the displayed version and invited account', async () => {
  const downloads = [];
  const saved = [];
  const page = pageHarness('projectnoteview', {
    downloadSharedProjectNoteMedia: (token, id, identity, versionID) => {
      downloads.push({ token, id, identity, versionID });
      return Promise.resolve('/tmp/live-original.png');
    },
  }, { saveImageToPhotosAlbum: options => { saved.push(options.filePath); options.success(); } });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [{ media_id: 'image-one', kind: 'image' }] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, media: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/stale-cache.png' }] });
  await page.saveOriginalImage({ currentTarget: { dataset: { id: 'image-one' } } });
  assert.equal(downloads.length, 1);
  assert.equal(downloads[0].token, 'live-share-token');
  assert.equal(downloads[0].id, 'image-one');
  assert.equal(downloads[0].identity.actor_id, 101);
  assert.match(downloads[0].identity.operation_id, /^project-note-save-original-/);
  assert.equal(downloads[0].versionID, 'version-one');
  assert.deepEqual(saved, ['/tmp/live-original.png']);
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /原图已保存/);
});

test('same page and version media retry clicks join the active attempt', async () => {
  let finishDownload;
  let downloads = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: () => new Promise(resolve => {
      downloads += 1;
      finishDownload = resolve;
    }),
  });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '当前', body_format: 'plain', body: '正文', media: [{ media_id: 'media-one', kind: 'image' }] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_error: '加载失败' }], mediaFailuresCount: 1 });
  const first = page.retryMediaDownloads();
  const second = page.retryMediaDownloads();
  assert.equal(downloads, 1);
  finishDownload('/tmp/retried.png');
  await Promise.all([first, second]);
  assert.equal(page.data.media[0].local_path, '/tmp/retried.png');
  assert.equal(page._readerMedia.active.size, 0);
});

test('a superseded media retry cannot block the new account attempt', async () => {
  const pendingDownloads = [];
  let token = 'account-a';
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: (share, id, identity) => new Promise(resolve => { pendingDownloads.push({ id, identity, resolve }); }),
  }, { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: token === 'account-a' ? 101 : 102 } : '' });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '正文', media: [{ media_id: 'media-one', kind: 'image' }] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = token; page._epoch = 1; page._accessVerified = true;
  page.setData({ view, media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_error: '加载失败' }], mediaFailuresCount: 1 });
  const oldRetry = page.retryMediaDownloads();
  token = 'account-b'; const onShowPromise = page.onShow(); await onShowPromise;
  const accountBView = { ...view, version: { ...view.version, version_id: 'version-two', title: '第二版' } };
  page.setData({ view: accountBView, media: [{ media_id: 'media-two', kind: 'image', local_path: '', preview_error: '加载失败' }], mediaFailuresCount: 1 });
  page._accessVerified = true;
  const newRetry = page.retryMediaDownloads();
  assert.ok(page._readerMedia);
  pendingDownloads[1].resolve('/tmp/account-b.png'); await newRetry;
  assert.equal(page.data.media[0].local_path, '/tmp/account-b.png');
  assert.equal(page._readerMedia.active.size, 0);
  pendingDownloads[0].resolve('/tmp/account-a.png'); await oldRetry;
  assert.equal(page.data.media[0].local_path, '/tmp/account-b.png');
});

test('owner confirmation idempotency conflict stays on the page without reopening or resending', async () => {
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-two', revision: 2, title: '当前', body_format: 'plain', body: '正文', media: [] }, feedbacks: [], resolutions: [], can_confirm: true };
  let reads = 0, confirmations = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => { reads++; return view; },
    mutationKey: () => 'confirm-key',
    confirmSharedProjectNote: async () => { confirmations++; throw Object.assign(new Error('确认幂等标识已用于其他请求'), { statusCode: 409 }); },
  });
  page.onLoad({ pns: 'live-share-token' });
  page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, canConfirm: true, shareReady: true });
  await page.confirmVersion();
  assert.equal(reads, 0);
  assert.equal(confirmations, 1);
  assert.equal(page.data.confirmed, false);
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /确认幂等标识已用于其他请求/);
});

test('live media race reloads body and media instead of retaining the stale view', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true } };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '旧版', body_format: 'plain', body: '旧正文', media: [{ media_id: 'removed-media', kind: 'image' }] }, feedbacks: [] },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '新版', body_format: 'plain', body: '新正文', media: [] }, feedbacks: [] },
  ];
  let reads = 0, downloads = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)],
    downloadSharedProjectNoteMedia: async () => { downloads++; throw Object.assign(new Error('媒体不可访问'), { statusCode: 404 }); },
  });
  page.onLoad({ pns: 'live-share-token' });
  await page.loadShared();
  assert.equal(reads, 3);
  assert.equal(downloads, 1);
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.view.version.body, '新正文');
  assert.equal(page.data.media.length, 0);
  assert.equal(page.data.loading, false);
});

test('failed media retry reloads a live pointer that advances during the second read', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [{ media_id: 'media-one', kind: 'image' }] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let reads = 0, downloads = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)],
    downloadSharedProjectNoteMedia: async () => { downloads++; throw Object.assign(new Error('媒体不可访问'), { statusCode: 404 }); },
  });
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: views[0], media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_error: '素材加载失败' }], mediaFailuresCount: 1 });
  await page.retryMediaDownloads();
  assert.equal(downloads, 1);
  assert.equal(reads, 1);
  await page.retryMediaDownloads();
  assert.equal(downloads, 2);
  assert.equal(reads, 3);
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.view.version.body, '第二版正文');
  assert.equal(page.data.media.length, 0);
  assert.equal(page.data.mediaFailuresCount, 0);
});

test('media version conflict reloads body and media without retaining stale assets', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [{ media_id: 'media-one', kind: 'image' }] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let reads = 0, downloads = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)],
    downloadSharedProjectNoteMedia: async (_token, id, identity, versionID) => {
      downloads += 1;
      assert.equal(versionID, 'version-one');
      assert.equal(identity.actor_id, 101);
      throw Object.assign(new Error('方案版本已更新'), { statusCode: 409 });
    },
  }, { getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: 101 } : '' });
  page.onLoad({ pns: 'live-share-token' });
  await page.readSharedView();
  page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: views[0], media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_error: '素材加载失败' }], mediaFailuresCount: 1 });
  await page.retryMediaDownloads();
  assert.equal(downloads, 1);
  assert.equal(reads, 2);
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.equal(page.data.view.version.body, '第二版正文');
  assert.equal(page.data.media.length, 0);
  assert.equal(page.data.mediaFailuresCount, 0);
});

test('scrolling while a live reload is pending does not start more stale media requests', async () => {
  const base = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, feedbacks: [] };
  const views = [
    { ...base, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [{ media_id: 'media-one', kind: 'image' }, { media_id: 'media-two', kind: 'image' }, { media_id: 'media-three', kind: 'image' }] } },
    { ...base, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '第二版正文', media: [] } },
  ];
  let reads = 0, downloads = 0, finish;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, views.length - 1)],
    downloadSharedProjectNoteMedia: async (_token, id) => {
      downloads += 1;
      if (id !== 'media-two') throw Object.assign(new Error('方案版本已更新'), { statusCode: 409 });
      return new Promise(resolve => { finish = resolve; });
    },
  }, { getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: 101 } : '' });
  page.onLoad({ pns: 'live-share-token' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: views[0], media: views[0].version.media.map(asset => ({ ...asset, local_path: '', preview_pending: true })) });
  const slow = page.queueReaderMedia(['media-two']);
  const conflict = page.queueReaderMedia(['media-one']);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(downloads, 2);
  assert.equal(page._readerMedia.reload, true, '素材遇到版本冲突后先等在途请求收尾');
  void page.queueReaderMedia(['media-three']);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(downloads, 2, '等待重载期间再滚动，不再对旧版本的素材发请求');
  finish('/tmp/media-two.jpg');
  await slow; await conflict;
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.view.version.version_id, 'version-two');
});

test('a timed-out download slows the reader queue to one at a time until a download succeeds', async () => {
  const pendings = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: (_token, id) => new Promise((resolve, reject) => { pendings.push({ id, resolve, reject }); }),
  }, { getNetworkType: options => options.success({ networkType: 'wifi' }) });
  page.onLoad({ pns: 'live-share-token' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  const assets = ['one', 'two', 'three', 'four', 'five', 'six', 'seven', 'eight'].map(id => ({ media_id: id, kind: 'image' }));
  page.setData({ view: { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: false }, version: { version_id: 'version-one', revision: 1, title: '方案', body_format: 'plain', body: '正文', media: assets }, feedbacks: [] },
    media: assets.map(asset => ({ ...asset, local_path: '', preview_pending: true })) });
  const tick = () => new Promise(resolve => setImmediate(resolve));
  const all = page.queueReaderMedia(assets.map(asset => asset.media_id));
  assert.equal(pendings.length, 4, '网络正常时四个并发');
  // 弱网：四个并发互相抢带宽，全部超时。
  for (const pending of pendings.splice(0)) pending.reject(Object.assign(new Error('私有附件加载失败'), { timedOut: true }));
  for (let i = 0; i < 6; i++) await tick();
  assert.deepEqual(pendings.map(item => item.id), ['five'], '出现超时后改为逐个下载，不再一起超时');
  assert.equal(page.data.media.filter(item => item.preview_error === '素材加载失败').length, 4);
  assert.equal(page.data.notice, '部分素材加载失败，可重试（分享本身有效）。');
  pendings.shift().resolve('/tmp/five.jpg');
  for (let i = 0; i < 6; i++) await tick();
  assert.deepEqual(pendings.map(item => item.id), ['six', 'seven', 'eight'], '成功一次后恢复四个并发');
  for (const pending of pendings.splice(0)) pending.resolve('/tmp/' + pending.id + '.jpg');
  await all;
  assert.equal(page.data.media.filter(item => item.local_path).length, 4, '超时失败的四张保留失败状态，可单独重试');
  assert.equal(page.data.media.filter(item => item.preview_error === '素材加载失败').length, 4);
});

test('a download that fails while offline says so and is retried when the network returns', async () => {
  const listeners = []; let network = 'none', downloads = 0;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: async () => { downloads++; throw new Error('私有附件加载失败'); },
  }, { getNetworkType: options => options.success({ networkType: network }), onNetworkStatusChange: listener => listeners.push(listener), offNetworkStatusChange() {} });
  page.onLoad({ pns: 'live-share-token' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: false }, version: { version_id: 'version-one', revision: 1, title: '方案', body_format: 'plain', body: '正文', media: [{ media_id: 'media-one', kind: 'image' }] }, feedbacks: [] },
    media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_pending: true }] });
  await page.queueReaderMedia(['media-one']);
  assert.equal(page.data.media[0].preview_error, '无网络，恢复后自动重试');
  assert.equal(page.data.notice, '当前无网络，部分素材未加载；网络恢复后会自动重试。');
  listeners[0]({ isConnected: false, networkType: 'none' });
  assert.equal(downloads, 1, '断网期间不重复尝试');
  network = 'wifi'; downloads = 0;
  listeners[0]({ isConnected: true, networkType: 'wifi' });
  for (let i = 0; i < 6; i++) await new Promise(resolve => setImmediate(resolve));
  assert.equal(downloads, 1, '网络恢复后自动补一次，不用客户再点重试');
  assert.equal(page.data.media[0].preview_error, '素材加载失败');
  page.onUnload();
  assert.equal(listeners.length, 1, '页面卸载后不再保留网络监听');
});

test('an attachment download cut off by leaving the page resumes and opens on return', async () => {
  const pendings = [], opened = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: (_token, id) => new Promise((resolve, reject) => { pendings.push({ id, resolve, reject }); }),
  }, { getStorageSync: key => key === 'token' ? 'session-token' : '', openDocument: options => opened.push(options.filePath) });
  page.onLoad({ pns: 'share-token-one' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: false }, version: { version_id: 'version-one', revision: 1, title: '方案', body_format: 'plain', body: '正文', media: [{ media_id: 'doc-one', kind: 'document', mime: 'application/pdf' }] }, feedbacks: [] },
    media: [{ media_id: 'doc-one', kind: 'document', mime: 'application/pdf', local_path: '', preview_pending: true }] });
  const tick = () => new Promise(resolve => setImmediate(resolve));
  const opening = page.openAttachment({ currentTarget: { dataset: { id: 'doc-one' } } });
  assert.equal(pendings.length, 1);
  // 切后台超过 5 秒，微信会中断进行中的下载。
  page.onHide();
  pendings[0].reject(new Error('downloadFile:fail interrupted'));
  await opening;
  assert.deepEqual(opened, []);
  await page.onShow();
  for (let i = 0; i < 6; i++) await tick();
  assert.deepEqual(pendings.map(item => item.id), ['doc-one', 'doc-one'], '回到前台后自动重新下载这份附件');
  pendings[1].resolve('/tmp/doc-one.pdf');
  for (let i = 0; i < 6; i++) await tick();
  assert.deepEqual(opened, ['/tmp/doc-one.pdf'], '下载完成后直接打开，不用再点一次');
  assert.equal(page._attachmentWanted, '');
});

test('an attachment download that settles after the page is back opens right away, not on a later return', async () => {
  const pendings = [], opened = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: (_token, id) => new Promise((resolve, reject) => { pendings.push({ id, resolve, reject }); }),
  }, { getStorageSync: key => key === 'token' ? 'session-token' : '', openDocument: options => opened.push(options.filePath) });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: false }, version: { version_id: 'version-one', revision: 1, title: '方案', body_format: 'plain', body: '正文', media: [{ media_id: 'doc-one', kind: 'document', mime: 'application/pdf' }] }, feedbacks: [] };
  page.onLoad({ pns: 'share-token-one' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view, media: [{ media_id: 'doc-one', kind: 'document', mime: 'application/pdf', local_path: '', preview_pending: true }] });
  const tick = () => new Promise(resolve => setImmediate(resolve));
  const opening = page.openAttachment({ currentTarget: { dataset: { id: 'doc-one' } } });
  page.onHide();
  await page.onShow();
  assert.equal(pendings.length, 1, '回前台的重验已完成，被打断的下载这时才结束');
  pendings[0].reject(new Error('downloadFile:fail interrupted'));
  await opening;
  for (let i = 0; i < 6; i++) await tick();
  assert.equal(pendings.length, 2, '页面已经回到前台：记下这次点击后立刻接着下载，不等下一次回前台');
  pendings[1].resolve('/tmp/doc-one.pdf');
  for (let i = 0; i < 6; i++) await tick();
  assert.deepEqual(opened, ['/tmp/doc-one.pdf']);
  assert.equal(page._attachmentWanted, '');
});

test('a full reload started by another asset keeps the attachment that was interrupted', async () => {
  const pendings = [], views = [
    { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '正文', media: [{ media_id: 'image-one', kind: 'image' }, { media_id: 'doc-one', kind: 'document', mime: 'application/pdf' }] }, feedbacks: [] },
    { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-two', revision: 2, title: '第二版', body_format: 'plain', body: '正文', media: [{ media_id: 'doc-one', kind: 'document', mime: 'application/pdf' }] }, feedbacks: [] },
  ];
  let reads = 1;
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => views[Math.min(reads++, 1)],
    downloadSharedProjectNoteMedia: (_token, id) => new Promise((resolve, reject) => { pendings.push({ id, resolve, reject }); }),
  }, { getStorageSync: key => key === 'token' ? 'session-token' : '' });
  page.onLoad({ pns: 'live-share-token' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: views[0], media: [
    { media_id: 'image-one', kind: 'image', local_path: '', preview_pending: true },
    { media_id: 'doc-one', kind: 'document', mime: 'application/pdf', local_path: '', preview_pending: true }] });
  const tick = () => new Promise(resolve => setImmediate(resolve));
  const opening = page.openAttachment({ currentTarget: { dataset: { id: 'doc-one' } } });
  const stale = page.queueReaderMedia(['image-one']);
  pendings[1].reject(Object.assign(new Error('方案版本已更新'), { statusCode: 409 }));
  await stale;
  // 附件的下载在页面隐藏期间被微信中断；回前台时版本已更新，转入整页重载。
  page.onHide();
  pendings[0].reject(new Error('downloadFile:fail interrupted'));
  await opening;
  await page.onShow();
  for (let i = 0; i < 8; i++) await tick();
  assert.equal(page.data.view.version.version_id, 'version-two');
  assert.deepEqual(pendings.filter(item => item.id === 'doc-one').length, 2, '整页重载没有冲掉这次点击，重载完成后接着下载新版本里的附件');
});

test('offline assets are retried when the page comes back after the network returned', async () => {
  let network = 'none', downloads = 0;
  const listeners = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => page.data.view,
    downloadSharedProjectNoteMedia: async () => { downloads++; if (network === 'none') throw new Error('私有附件加载失败'); return '/tmp/media-one.jpg'; },
  }, { getNetworkType: options => options.success({ networkType: network }), onNetworkStatusChange: listener => listeners.push(listener), offNetworkStatusChange() {} });
  page.onLoad({ pns: 'share-token-one' });
  page._visible = true; page._epoch = 1; page._accountToken = 'session-token'; page._accessVerified = true;
  page.setData({ view: { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: false }, version: { version_id: 'version-one', revision: 1, title: '方案', body_format: 'plain', body: '正文', media: [{ media_id: 'media-one', kind: 'image' }] }, feedbacks: [] },
    media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_pending: true }] });
  await page.queueReaderMedia(['media-one']).catch(() => {});
  assert.equal(page.data.media[0].preview_error, '无网络，恢复后自动重试');
  // 客户切到系统设置里打开网络：恢复事件到达时页面在后台。
  network = 'wifi';
  listeners[0]({ isConnected: true, networkType: 'wifi' });
  page.onHide();
  await page.onShow();
  for (let i = 0; i < 6; i++) await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.media[0].local_path, '/tmp/media-one.jpg', '回到前台后自动补上，并提示加载成功');
  assert.equal(page.data.notice, '素材已重新加载。');
});

test('account switch blocks late media validation and stale-pointer reload', async () => {
  let token = 'account-a';
  const reads = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: () => new Promise(resolve => { reads.push(resolve); }),
    downloadSharedProjectNoteMedia: async () => { throw Object.assign(new Error('媒体不可访问'), { statusCode: 404 }); },
  }, { getStorageSync: key => key === 'token' ? token : '' });
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one', is_live: true }, version: { version_id: 'version-one', revision: 1, title: '第一版', body_format: 'plain', body: '第一版正文', media: [{ media_id: 'media-one', kind: 'image' }] }, feedbacks: [] };
  page.onLoad({ pns: 'live-share-token' });
  page._epoch = 1; page._accountToken = token; page._accessVerified = true;
  page.setData({ view, media: [{ media_id: 'media-one', kind: 'image', local_path: '', preview_error: '素材加载失败' }], mediaFailuresCount: 1 });
  const pending = page.retryMediaDownloads();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(reads.length, 1);
  // 切换账号：旧账号的素材校验读取还挂着，新账号的页面已经开始重新加载。
  token = 'account-b'; const shown = page.onShow();
  assert.equal(reads.length, 2);
  const fresh = { ...view, version: { ...view.version, version_id: 'version-two', title: '第二版', media: [] } };
  reads[1](fresh); await shown;
  assert.equal(page.data.view.version.title, '第二版');
  assert.equal(page.data.media.length, 0);
  // 旧账号的校验这时才回来：既不能再触发一次重载，也不能改动新账号的页面。
  reads[0](fresh); await pending;
  assert.equal(reads.length, 2);
  assert.equal(page.data.view.version.title, '第二版');
  assert.equal(page.data.media.length, 0);
});

test('private reader joins designer resolution replies onto feedback without rendering technical ids', async () => {
  const view = {
    project: { project_id: 'project-one', name: '张宅' }, share: { share_id: 'share-one' },
    version: { version_id: 'version-one', title: '固定版本', body_format: 'plain', body: '正文', media: [] },
    feedbacks: [{ feedback_id: 'feedback-one', text: '厨房动线需要调整', resolved: true }, { feedback_id: 'feedback-two', text: '卧室尺寸确认', resolved: false }],
    resolutions: [{ resolution_id: 'resolution-secret', feedback_id: 'feedback-one', reply: '已将冰箱移到入口侧，并扩大过道。' }],
    can_confirm: false,
  };
  const page = pageHarness('projectnoteview', { getSharedProjectNote: async () => view, openSharedProjectNote: async () => ({}) });
  page.onLoad({ pns: 'opaque-private-token' });
  await page.loadShared();
  assert.equal(page.data.feedbackRows[0].resolution_reply, '已将冰箱移到入口侧，并扩大过道。');
  assert.equal(page.data.feedbackRows[1].resolution_reply, '');

  const template = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.wxml'), 'utf8');
  assert.match(template, /wx:for="\{\{feedbackRows\}\}"/);
  assert.match(template, /设计师回复：<\/text><text>\{\{item\.resolution_reply\}\}/);
  assert.doesNotMatch(template, /\{\{item\.(?:feedback_id|resolution_id)\}\}/);
});

test('designer management page exposes fixed-version workflow actions and workbench navigates to it', () => {
  const source = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8');
  for (const action of ['createProjectNoteProject', 'createProjectInvitation', 'approveProjectJoinRequest', 'setProjectNoteConfirmer', 'createProjectNote', 'saveProjectNote', 'freezeProjectNoteVersion', 'createProjectNoteShare', 'revokeProjectNoteShare', 'resolveProjectNoteFeedback']) {
    assert.match(source, new RegExp(action));
  }
  const workbench = fs.readFileSync(path.join(root, 'pages/contentworkbench/contentworkbench.ts'), 'utf8');
  assert.match(workbench, /openNotes\(\).*\/pages\/projectnotes\/projectnotes/);
});

test('an unversioned draft has no feedback confirmation or share and ignores a deleted latest note', () => {
  const page = pageHarness('projectnotes', {});
  page._newNote = true;
  page.applyProjectDetail({
    project: { project_id: 'project-one' },
    notes: [{ note_id: 'active-note', title: '活动草稿', body: '正文', body_format: 'plain' }],
    latest_version: { version_id: 'deleted-version', note_id: 'deleted-note', revision: 3 },
    versions: [{ version_id: 'deleted-version', note_id: 'deleted-note', revision: 3 }],
    active_share: { share_id: 'old-share', version_id: 'deleted-version' },
    shares: [{ share_id: 'old-share', version_id: 'deleted-version', revoked: false }],
    feedbacks: [{ feedback_id: 'old-feedback', version_id: 'deleted-version', text: '旧意见' }],
    confirmations: [{ confirmation_id: 'old-confirmation', version_id: 'deleted-version' }],
  });
  assert.equal(page.data.note, null);
  assert.equal(page.data.frozenVersion, null);
  assert.equal(page.data.activeShare, null);
  assert.deepEqual(Array.from(page.data.feedbacks), []);
  assert.deepEqual(Array.from(page.data.confirmations), []);

  page._newNote = false;
  page._selectedNoteID = '';
  page.applyProjectDetail({
    project: { project_id: 'project-one' },
    notes: [{ note_id: 'active-note', title: '活动草稿', body: '正文', body_format: 'plain' }],
    latest_version: { version_id: 'deleted-version', note_id: 'deleted-note', revision: 3 },
    versions: [{ version_id: 'deleted-version', note_id: 'deleted-note', revision: 3 }],
  });
  assert.equal(page.data.note.note_id, 'active-note');
  assert.equal(page.data.frozenVersion, null);
});

test('every draft-replacing action asks before discarding unsaved note input', async () => {
  const detail = {
    project: { project_id: 'project-one' },
    notes: [
      { note_id: 'note-one', revision: 2, title: '草稿一', body: '已保存', body_format: 'plain' },
      { note_id: 'note-two', revision: 1, title: '草稿二', body: '另一篇', body_format: 'plain' },
    ],
    versions: [{ version_id: 'version-one', note_id: 'note-one', revision: 1 }],
    shares: [], feedbacks: [], confirmations: [],
  };
  const actions = [
    page => page.selectProject({ currentTarget: { dataset: { id: 'project-two' } } }),
    page => page.selectNote({ detail: { value: 1 } }),
    page => page.selectVersion({ currentTarget: { dataset: { id: 'version-one' } } }),
    page => startGalleryNote(page),
    page => { page.setData({ historyType: 'versions', historyItems: [{ version_id: 'version-one' }] }); return page.openHistoryItem({ currentTarget: { dataset: { index: 0 } } }); },
    page => page.returnToDraft(),
    page => page.copyProjectNote(),
  ];
  for (const action of actions) {
    let modalCount = 0, readCount = 0, copyCount = 0;
    const page = pageHarness('projectnotes', {
      getProjectNoteProject: async () => { readCount += 1; return detail; },
      copyProjectNote: async () => { copyCount += 1; return detail.notes[1]; },
    }, { showModal: options => { modalCount += 1; options.success({ confirm: false }); } });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.applyProjectDetail(detail);
    page.setData({ noteBody: '尚未保存的新内容' });
    await action(page);
    assert.equal(modalCount, 1);
    assert.equal(readCount, 0);
    assert.equal(copyCount, 0);
    assert.equal(page.data.note.note_id, 'note-one');
    assert.equal(page.data.noteBody, '尚未保存的新内容');
  }
});

test('same-account project resume revalidates access without replacing a dirty form', async () => {
  let mode = 'ok', reads = 0;
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => {
      reads += 1;
      if (mode === 'denied') throw Object.assign(new Error('已撤权'), { statusCode: 403 });
      if (mode === 'network') throw Object.assign(new Error('网络中断'), { networkError: true });
      return { project: { project_id: 'project-one' } };
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', revision: 1, title: '标题', body: '已保存', body_format: 'plain' }], versions: [] });
  page.setData({ noteBody: '待保存输入' });
  await page.onShow();
  assert.equal(reads, 1);
  assert.equal(page.data.noteBody, '待保存输入');

  mode = 'network';
  await page.onShow();
  assert.equal(page.data.noteBody, '待保存输入');
  assert.equal(page.data.accessRecheckRequired, true);
  assert.match(page.data.notice, /重试/);

  mode = 'ok';
  await page.retryProjectAccess();
  assert.equal(page.data.accessRecheckRequired, false);
  assert.equal(page.data.noteBody, '待保存输入');

  mode = 'denied';
  await page.onShow();
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.selectedProject, null);
  assert.match(page.data.error, /权限|访问/);
});

test('same-account shared resume preserves feedback input and does not redownload media', async () => {
  let mode = 'ok', reads = 0, downloads = 0, submissions = 0;
  const view = { project: { project_id: 'project-one' }, share: { share_id: 'share-one' }, version: { version_id: 'version-one', title: '方案', body_format: 'plain', body: '正文', media: [{ media_id: 'image-one', kind: 'image' }] }, feedbacks: [], can_confirm: true };
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => {
      reads += 1;
      if (mode === 'denied') throw Object.assign(new Error('已撤权'), { statusCode: 403 });
      if (mode === 'network') throw Object.assign(new Error('网络中断'), { networkError: true });
      return view;
    },
    downloadSharedProjectNoteMedia: async () => { downloads += 1; return '/tmp/image-one.png'; },
    addSharedProjectNoteFeedback: async () => { submissions += 1; return {}; },
    mutationKey: () => 'feedback-key',
  });
  page.onLoad({ pns: 'opaque-private-token' });
  page._accountToken = 'session-token'; page._epoch = 1; page._accessVerified = true;
  page.setData({ view, media: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/cached.png' }], feedbackText: '待提交意见', satisfaction: 'needs_adjustment', shareReady: true, canConfirm: true });
  await page.onShow();
  assert.equal(reads, 1);
  assert.equal(downloads, 0);
  assert.equal(page.data.feedbackText, '待提交意见');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  assert.equal(page.data.media[0].local_path, '/tmp/cached.png');

  mode = 'network';
  await page.onShow();
  assert.equal(page.data.feedbackText, '待提交意见');
  assert.equal(page.data.satisfaction, 'needs_adjustment');
  assert.match(page.data.error, /重试/);
  await page.submitFeedback();
  assert.equal(submissions, 0);

  mode = 'denied';
  await page.retry();
  assert.equal(page.data.view, null);
  assert.equal(page.data.feedbackText, '');
  assert.equal(page.data.satisfaction, '');
});

test('an absent form baseline is clean and never opens a discard dialog', async () => {
  let modalCount = 0;
  const page = pageHarness('projectnotes', {}, { showModal: () => { modalCount += 1; } });
  page.setData({ selectedProject: { project_id: 'project-one' }, note: { note_id: 'note-one', revision: 1 }, noteTitle: '临时标题', noteBody: '临时正文' });
  assert.equal(page.hasUnsavedChanges(), false);
  assert.equal(await page.confirmDiscardChanges(), true);
  assert.equal(modalCount, 0);
});

test('cancelled collaboration mutations keep unsaved draft input', async () => {
  const detail = {
    project: { project_id: 'project-one', revision: 2, status: 'initial' },
    notes: [{ note_id: 'note-one', revision: 2, title: '标题', body: '已保存', body_format: 'plain', media_ids: [] }],
    versions: [], shares: [], feedbacks: [{ feedback_id: 'feedback-one', text: '请调整' }], confirmations: [], members: [{ actor_id: 202, active: true }],
  };
  const actions = [
    page => page.revokeProjectNoteMember({ currentTarget: { dataset: { account: 202 } } }),
    page => page.setProjectNoteConfirmer({ currentTarget: { dataset: { account: 202 } } }),
    page => { page.setData({ feedbackID: 'feedback-one', feedbackReply: '已处理' }); return page.resolveProjectNoteFeedback(); },
  ];
  for (const action of actions) {
    let mutationCount = 0, modalCount = 0;
    const mutation = async () => { mutationCount += 1; return {}; };
    const page = pageHarness('projectnotes', {
      createProjectNoteProject: mutation, revokeProjectNoteMember: mutation,
      setProjectNoteConfirmer: mutation, resolveProjectNoteFeedback: mutation, updateProjectNoteProject: mutation,
      freezeProjectNoteVersion: mutation, mutationKey: () => 'stable-key',
    }, { showModal: options => { modalCount += 1; options.success({ confirm: false }); } });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.applyProjectDetail(detail);
    page.setData({ noteBody: '尚未保存的新内容', memberRows: [{ actor_id: 202, active: true }] });
    await action(page);
    assert.equal(modalCount, 1);
    assert.equal(mutationCount, 0);
    assert.equal(page.data.noteBody, '尚未保存的新内容');
  }
});

test('marking a project revising asks only when unsaved project fields would be replaced', async () => {
  let modalCount = 0, mutations = 0;
  const page = pageHarness('projectnotes', { updateProjectNoteProject: async () => { mutations += 1; return {}; } }, { showModal: options => { modalCount += 1; options.success({ confirm: false }); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', revision: 2, name: '原项目', status: 'initial' }, notes: [{ note_id: 'note-one', revision: 1, title: '标题', body: '已保存', body_format: 'plain' }], versions: [] });
  page.setData({ noteBody: '未保存笔记' });
  await page.markProjectRevising();
  assert.equal(modalCount, 0);
  assert.equal(mutations, 1);
  page.applyProjectDetail({ project: { project_id: 'project-one', revision: 2, name: '原项目', status: 'initial' }, notes: [{ note_id: 'note-one', revision: 1, title: '标题', body: '已保存', body_format: 'plain' }], versions: [] });
  page.setData({ projectEdit: { ...page.data.projectEdit, name: '未保存项目名' } });
  await page.markProjectRevising();
  assert.equal(modalCount, 1);
  assert.equal(mutations, 1);
  assert.equal(page.data.projectEdit.name, '未保存项目名');
});

for (const discard of ['settings', 'status', 'back']) {
  test(`M01 discarded metadata save is never replayed by a status action (${discard})`, async () => {
    const project = { project_id: 'discard-project', name: '原项目', revision: 1, status: 'initial' };
    const calls = [];
    const page = pageHarness('projectnotes', {
      updateProjectNoteProject: async (_id, input) => {
        calls.push(JSON.parse(JSON.stringify(input)));
        if (calls.length === 1) throw new Error('未提交的网络故障');
        return { ...project, ...input, revision: 2 };
      },
      getProjectNoteProject: async () => ({ project, notes: [], versions: [] }),
    }, { showModal: options => options.success({ confirm: true }) });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.applyProjectDetail({ project, notes: [], versions: [] }, '', null, null, 'editor');
    page.openProjectSettings();
    page.setProjectField({ currentTarget: { dataset: { field: 'name' } }, detail: { value: '已放弃名称' } });
    await page.saveProjectDetails();
    const discarded = page._saveAttempt;
    assert.ok(discarded);
    if (discard === 'settings') await page.closeProjectSettings();
    if (discard === 'back') await page.handleBack();
    await page.markProjectRevising();
    assert.deepEqual(calls[1], { status: 'revising', expected_revision: 1 });
    assert.equal(page.data.selectedProject.name, '原项目');
    assert.equal(page.data.selectedProject.status, 'revising');
    assert.equal(page.data.projectEdit.name, '原项目');
    assert.equal(page.saveAttemptMatches(discarded), false);
  });
}

test('M01 a metadata save cannot reuse an uncertain status mutation', async () => {
  const project = { project_id: 'action-project', name: '原项目', revision: 1, status: 'initial' };
  const calls = [];
  const page = pageHarness('projectnotes', {
    updateProjectNoteProject: async (_id, input) => {
      calls.push(JSON.parse(JSON.stringify(input)));
      if (calls.length === 1) throw new Error('状态请求未提交');
      return { ...project, ...input, revision: 2 };
    },
    getProjectNoteProject: async () => ({ project, notes: [], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes: [], versions: [] });
  await page.markProjectRevising();
  page.setProjectField({ currentTarget: { dataset: { field: 'name' } }, detail: { value: '新资料名称' } });
  await page.saveProjectDetails();
  assert.equal(calls[1].name, '新资料名称');
  assert.equal(Object.hasOwn(calls[1], 'status'), false);
  assert.equal(page.data.selectedProject.name, '新资料名称');
});

test('M01 cancelled discard preserves its retry and delayed status confirmation cannot mutate another project', async () => {
  let modal, mutations = 0;
  const project = { project_id: 'old-project', name: '原项目', revision: 1, status: 'initial' };
  const page = pageHarness('projectnotes', {
    updateProjectNoteProject: async () => { mutations++; throw new Error('未提交'); },
    getProjectNoteProject: async () => ({ project, notes: [], versions: [] }),
  }, { showModal: options => { modal = options; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes: [], versions: [] });
  page.setProjectField({ currentTarget: { dataset: { field: 'name' } }, detail: { value: '保留的修改' } });
  await page.saveProjectDetails();
  const attempt = page._saveAttempt;
  const closing = page.closeProjectSettings(); modal.success({ confirm: false }); await closing;
  assert.equal(page._saveAttempt, attempt);
  assert.equal(page.data.projectEdit.name, '保留的修改');
  const marking = page.markProjectRevising();
  page.applyProjectDetail({ project: { ...project, project_id: 'new-project' }, notes: [], versions: [] });
  modal.success({ confirm: true }); await marking;
  assert.equal(mutations, 1);
  assert.equal(page.data.selectedProject.project_id, 'new-project');
});

test('AI panel result is cleared with the draft after permission revocation', async () => {
  let options, checks = 0;
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => { checks += 1; throw Object.assign(new Error('已撤权'), { statusCode: 403 }); },
  }, { aiStream: { startAIStream: value => { options = value; return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', revision: 1, title: '标题', body: '已保存', body_format: 'plain' }], versions: [] });
  page.openNoteAIWriting();
  page.startNoteAI();
  options.onDone('AI 补充');
  await page.insertNoteAI();
  assert.match(page.data.noteBody, /AI 补充/);
  page.onHide();
  await page.onShow();
  assert.equal(checks, 1);
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.selectedProject, null);
  assert.match(page.data.error, /权限|访问/);
});

for (const statusCode of [403, 500]) {
  test(`failed project load (${statusCode}) keeps creation closed and retries the projects API`, async () => {
    let failing = true, calls = 0, creates = 0;
    const page = pageHarness('projectnotes', {
      listProjectNoteProjects: async () => { calls++; if (failing) throw Object.assign(new Error('私人项目笔记暂未开通'), { statusCode }); return { items: [] }; },
      workbenchContext: async () => ({ owners: ['designer-40'] }),
      createProjectNoteProject: async () => { creates++; },
    });
    await page.onShow();
    assert.equal(page.data.projectLoadFailed, true);
    const error = page.data.error;
    page.openProjectCreation();
    assert.equal(page.data.pageView, 'list');
    assert.equal(page.data.error, error);
    await page.createProjectNoteProject();
    assert.equal(creates, 0);
    failing = false;
    await page.retryProjectAccess();
    assert.equal(calls, 2);
    assert.equal(page.data.projectLoadFailed, false);
    page.openProjectCreation();
    assert.equal(page.data.pageView, 'list');
    assert.equal(page.data.noteCreateSheetOpen, true);
    assert.equal(page.data.ownerID, 'designer-40');
  });
}

test('project load failure renders a retry state before project creation controls', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /wx:elif="{{projectLoadFailed}}"[\s\S]*?bindtap="retryProjectAccess"/);
});

for (const unsavedNote of [false, true]) {
  test(`saved project settings keep their restored values and preserve unsaved note protection (${unsavedNote})`, async () => {
    let modalCount = 0;
    const original = { project_id: 'project-one', name: '原项目名称', revision: 1, status: 'initial' };
    const page = pageHarness('projectnotes', {
      updateProjectNoteProject: async (id, patch) => ({ ...original, ...patch, project_id: id, revision: 2 }),
    }, { showModal: options => { modalCount++; options.success({ confirm: false }); } });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.applyProjectDetail({ project: original, notes: [{ note_id: 'note-one', title: '已存笔记', body: '已存正文', body_format: 'plain', revision: 1 }], versions: [] });
    const noteBaseline = page._noteFormBaseline;
    const savedNoteSnapshot = page._loadedFormState.noteBody;
    if (unsavedNote) page.setNoteBody({ detail: { value: '尚未保存的正文' } });
    page.openProjectSettings();
    page.setProjectField({ currentTarget: { dataset: { field: 'name' } }, detail: { value: '新项目名称' } });
    await page.saveProjectDetails();
    assert.equal(page.data.selectedProject.name, '新项目名称');
    assert.equal(page._noteFormBaseline, noteBaseline);
    assert.equal(page._loadedFormState.noteBody, savedNoteSnapshot);
    await page.closeProjectSettings();
    assert.equal(page.data.projectSettingsOpen, false);
    assert.equal(page.data.projectEdit.name, '新项目名称');
    assert.equal(modalCount, 0);
    if (unsavedNote) assert.equal(page.data.noteBody, '尚未保存的正文');
    await startGalleryNote(page);
    assert.equal(modalCount, unsavedNote ? 1 : 0);
    if (unsavedNote) {
      assert.equal(page.data.note.note_id, 'note-one');
      assert.equal(page.data.noteBody, '尚未保存的正文');
    } else {
      assert.equal(page.data.pageView, 'editor');
      assert.equal(page.data.note, null);
    }
  });
}

for (const update of [false, true]) {
  test(`project note ${update ? 'update retains revision' : 'creation omits update-only revision'} for the strict request schema`, async () => {
    const allowed = ['title', 'body', 'body_format', 'cover_media_id', 'media_ids'];
    if (update) allowed.push('expected_revision');
    else allowed.push('operation_id');
    let accepted = null;
    const strictSave = async (id, input) => {
      if (Object.keys(input).some(key => !allowed.includes(key))) throw Object.assign(new Error('请求字段或体积无效'), { statusCode: 400 });
      accepted = { id, input };
      return { note_id: 'note-one', revision: update ? 8 : 1, ...input };
    };
    const page = pageHarness('projectnotes', { createProjectNote: strictSave, saveProjectNote: strictSave });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.refreshProject = async () => {};
    page.setData({ selectedProject: { project_id: 'project-one' }, note: update ? { note_id: 'note-one', revision: 7, cover_media_id: 'image-one' } : null, noteTitle: '方案说明', noteBody: '保留庭院入口', noteMedia: [{ media_id: 'image-one', kind: 'image' }] });
    await (update ? page.saveProjectNote() : page.createProjectNote());
    assert.equal(page.data.error, '');
    assert.ok(accepted);
    assert.deepEqual(Object.keys(accepted.input).sort(), allowed.sort());
    assert.equal(accepted.id, update ? 'note-one' : 'project-one');
    assert.equal(accepted.input.expected_revision, update ? 7 : undefined);
    assert.equal(accepted.input.cover_media_id, 'image-one');
    assert.deepEqual(Array.from(accepted.input.media_ids), ['image-one']);
    assert.equal(page.data.note.note_id, 'note-one');
  });
}

test('project long press requires menu and confirmation, suppresses opening, and keeps stale rows', async () => {
  const calls = [];
  let sheet, modal;
  const project = { project_id: 'project-one', revision: 3, name: '张宅' };
  const page = pageHarness('projectnotes', {
    deleteProjectNoteProject: async (id, revision) => { calls.push([id, revision]); throw Object.assign(new Error('项目资料已更新'), { statusCode: 409 }); },
  }, {
    showActionSheet: options => { sheet = options; },
    showModal: options => { modal = options; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ projects: [project], loading: false });

  const pending = page.openProjectDeleteMenu({ currentTarget: { dataset: { id: project.project_id } } });
  assert.deepEqual(Array.from(sheet.itemList), ['删除项目']);
  sheet.success({ tapIndex: 0 });
  modal.success({ confirm: true });
  await pending;
  assert.deepEqual(calls, [['project-one', 3]]);
  assert.equal(page.data.projects.length, 1);
  assert.match(page.data.error, /已更新/);

  let opened = 0;
  page.openProject = async () => { opened += 1; };
  await page.selectProject({ currentTarget: { dataset: { id: project.project_id } } });
  assert.equal(opened, 0);
});

test('project and note long-press confirmations reject account or revision changes', async () => {
  let token = 'session-token', projectDeletes = 0, noteDeletes = 0;
  let sheet, modal;
  const project = { project_id: 'project-one', revision: 3 };
  const note = { note_id: 'note-one', revision: 2, title: '草稿' };
  const page = pageHarness('projectnotes', {
    deleteProjectNoteProject: async () => { projectDeletes += 1; },
    deleteProjectNote: async () => { noteDeletes += 1; },
  }, {
    getStorageSync: key => key === 'token' ? token : '',
    showActionSheet: options => { sheet = options; },
    showModal: options => { modal = options; },
  });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ projects: [project], selectedProject: project, notes: [note] });

  let pending = page.openProjectDeleteMenu({ currentTarget: { dataset: { id: project.project_id } } });
  sheet.success({ tapIndex: 0 });
  token = 'other-account';
  modal.success({ confirm: true });
  await pending;
  assert.equal(projectDeletes, 0);

  token = 'session-token'; page._token = token;
  pending = page.openNoteDeleteMenu({ currentTarget: { dataset: { id: note.note_id } } });
  sheet.success({ tapIndex: 0 });
  page.setData({ notes: [{ ...note, revision: 3 }] });
  modal.success({ confirm: true });
  await pending;
  assert.equal(noteDeletes, 0);
});

test('cancelled long-press deletion makes no mutation', async () => {
  let mutations = 0, sheet, modal;
  const project = { project_id: 'project-one', revision: 1 };
  const page = pageHarness('projectnotes', { deleteProjectNoteProject: async () => { mutations += 1; } }, {
    showActionSheet: options => { sheet = options; }, showModal: options => { modal = options; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.setData({ projects: [project] });
  const pending = page.openProjectDeleteMenu({ currentTarget: { dataset: { id: project.project_id } } });
  sheet.success({ tapIndex: 0 });
  modal.success({ confirm: false });
  await pending;
  assert.equal(mutations, 0);
  assert.equal(page.data.projects.length, 1);
});

test('same-account resume releases an old pending project deletion lock without releasing a new lock', async () => {
  let finishDelete, sheet, modal;
  const project = { project_id: 'project-one', revision: 2, name: '张宅' };
  const page = pageHarness('projectnotes', {
    deleteProjectNoteProject: () => new Promise(resolve => { finishDelete = resolve; }),
    getProjectNoteProject: async () => ({ project, notes: [], versions: [] }),
  }, {
    showActionSheet: options => { sheet = options; }, showModal: options => { modal = options; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ projects: [project] });
  page.applyProjectDetail({ project, notes: [], versions: [] });

  const pending = page.openProjectDeleteMenu({ currentTarget: { dataset: { id: project.project_id } } });
  sheet.success({ tapIndex: 0 });
  modal.success({ confirm: true });
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(page.data.busy, true);

  page.onHide();
  await page.onShow();
  assert.equal(page.data.busy, false);

  page.setData({ busy: true });
  finishDelete({});
  await pending;
  assert.equal(page.data.busy, true);
  assert.equal(page.data.projects.length, 1);
});

// F1 / T1.1：项目笔记 AI 回填双向确认——成功只追加一次、忙时保留可重试、目标失效永久拒绝。
test('project note AI return acknowledges once, replays applied, and separates busy from an invalid target', () => {
  let token = 'session-token';
  let navigation = null;
  const sent = [];
  const page = pageHarness('projectnotes', {}, {
    getStorageSync: key => key === 'token' ? token : '',
    navigateTo: options => { navigation = options; options.success({ eventChannel: { emit: (...args) => sent.push(args) } }); },
  });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 3 }, noteTitle: '标题', noteBody: '原文' });
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  const acks = () => sent.filter(args => args[0] === 'writingAck').map(args => args[1]);
  const payload = { source: 'project_note', project_id: 'p', note_id: 'n', note_revision: 3, title: '标题', text: '新文案' };

  page.setData({ busy: true });
  page.receiveNoteWriting(payload, page._writingLaunch);
  assert.equal(acks()[0].state, 'retryable', '忙时属于暂时拒绝');
  assert.equal(page.data.noteBody, '原文', '暂时拒绝不得改动正文');

  page.setData({ busy: false });
  page.receiveNoteWriting(payload, page._writingLaunch);
  assert.equal(acks()[1].state, 'applied');
  assert.equal(page.data.noteBody, '原文\n\n新文案');

  page.receiveNoteWriting(payload, page._writingLaunch);
  assert.equal(acks()[2].state, 'applied', '已应用后重试只重放成功确认');
  assert.equal(acks()[2].replayed, true);
  assert.equal(page.data.noteBody, '原文\n\n新文案', '不得重复追加');

  token = 'session-two';
  page._token = 'session-token';
  page.setData({ noteBody: '原文', busy: false });
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  page.receiveNoteWriting(payload, page._writingLaunch);
  const last = acks().length - 1;
  assert.equal(acks()[last].state, 'invalid', '换账号必须永久拒绝');
  assert.equal(page.data.noteBody, '原文', '目标失效不得写入正文');
  assert.match(page.data.notice, /账号/);
});

test('project note AI return rejects a changed revision even when the payload identity is copied', () => {
  let navigation = null;
  const sent = [];
  const page = pageHarness('projectnotes', {}, { navigateTo: options => { navigation = options; options.success({ eventChannel: { emit: (...args) => sent.push(args) } }); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 3 }, noteTitle: '标题', noteBody: '原文' });
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  page.setData({ note: { note_id: 'n', revision: 4 } });
  page.receiveNoteWriting({ source: 'project_note', project_id: 'p', note_id: 'n', note_revision: 3, text: '不能采用' }, page._writingLaunch);
  const ack = sent.filter(args => args[0] === 'writingAck').map(args => args[1])[0];
  assert.equal(ack.state, 'invalid');
  assert.equal(page.data.noteBody, '原文');
  assert.match(page.data.notice, /未采用/);
});

// F1 / T1.1：已应用后的重放必须重新核对目标；载荷变化或目标失效时不得确认成功。
test('an applied project note AI return never replays success after the target or payload changes', () => {
  const build = () => {
    let token = 'session-token';
    let navigation = null;
    const sent = [];
    const page = pageHarness('projectnotes', {}, {
      getStorageSync: key => key === 'token' ? token : '',
      navigateTo: options => { navigation = options; options.success({ eventChannel: { emit: (...args) => sent.push(args) } }); },
    });
    page._visible = true; page._token = token; page._epoch = 1;
    page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 3 }, noteTitle: '标题', noteBody: '原文' });
    page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
    const acks = () => sent.filter(args => args[0] === 'writingAck').map(args => args[1]);
    const payload = { source: 'project_note', project_id: 'p', note_id: 'n', note_revision: 3, title: '标题', text: '新文案', request: 7, operation: 'op-1' };
    return { page, navigation, acks, payload, setToken(value) { token = value; } };
  };

  const replay = build();
  replay.page.receiveNoteWriting(replay.payload, replay.page._writingLaunch);
  assert.equal(replay.acks()[0].state, 'applied');
  assert.equal(replay.acks()[0].request, 7, '回执必须回显请求 ID');
  assert.equal(replay.acks()[0].operation, 'op-1');
  replay.page.receiveNoteWriting(replay.payload, replay.page._writingLaunch);
  assert.equal(replay.acks()[1].state, 'applied', '同载荷重放只确认成功');
  assert.equal(replay.acks()[1].replayed, true);
  assert.equal(replay.page.data.noteBody, '原文\n\n新文案');

  const changedPayload = build();
  changedPayload.page.receiveNoteWriting(changedPayload.payload, changedPayload.page._writingLaunch);
  changedPayload.page.receiveNoteWriting(Object.assign({}, changedPayload.payload, { text: '改过的文案' }), changedPayload.page._writingLaunch);
  assert.equal(changedPayload.acks()[1].state, 'invalid', '载荷变化不得重放旧成功');
  assert.equal(changedPayload.page.data.noteBody, '原文\n\n新文案', '改过的文案不得写入');

  const switchedAccount = build();
  switchedAccount.page.receiveNoteWriting(switchedAccount.payload, switchedAccount.page._writingLaunch);
  switchedAccount.setToken('session-two');
  switchedAccount.page._token = 'session-token';
  switchedAccount.page.receiveNoteWriting(switchedAccount.payload, switchedAccount.page._writingLaunch);
  assert.equal(switchedAccount.acks()[1].state, 'invalid', '换账号后不得重放旧成功');
});

// F2 / T1.2：草稿实例 ID 在实例创建时生成、跨 AI 重进稳定，新建/切换/保存/丢弃/换账号时转换。
test('a draft instance id stays stable across AI re-entry and rotates on new, switch, save, discard and account change', async () => {
  const sent = [];
  const detail = {
    project: { project_id: 'p', name: '张宅' },
    notes: [
      { note_id: 'n1', revision: 2, title: '方案 A', body: '正文 A', body_format: 'plain' },
      { note_id: 'n2', revision: 1, title: '方案 B', body: '正文 B', body_format: 'plain' },
    ],
    versions: [], feedbacks: [], confirmations: [],
  };
  const page = pageHarness('projectnotes', {}, {
    navigateTo: options => { options.success({ eventChannel: { emit: (...args) => sent.push(args) } }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;

  page.applyProjectDetail(detail, '', null, null, 'detail');
  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  const firstInstance = page._draftInstance && page._draftInstance.id;
  assert.ok(firstInstance, '进入编辑器必须生成草稿实例 ID');
  assert.equal(page.draftInstanceAccount(), '101', '实例身份绑定当前账号');

  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  assert.equal(page._aiPanelLaunch.instanceID, firstInstance, 'AI 面板必须带草稿实例 ID');
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  assert.equal(page._draftInstance.id, firstInstance, '同一草稿多次发起 AI 不产生新实例 ID');

  page._selectedNoteID = 'n2';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  const secondInstance = page._draftInstance.id;
  assert.notEqual(secondInstance, firstInstance, '切换到另一篇草稿必须换实例');

  await startGalleryNote(page);
  const thirdInstance = page._draftInstance.id;
  assert.notEqual(thirdInstance, secondInstance, '新建草稿必须换实例');
  await startGalleryNote(page);
  const beforeSaveInstance = page._draftInstance.id;
  assert.notEqual(beforeSaveInstance, thirdInstance, '同项目连续新建两个空 ID 草稿实例不同');

  const saved = { project: { project_id: 'p' }, notes: [{ note_id: 'n3', revision: 1, title: '新方案', body: '新正文', body_format: 'plain' }], versions: [] };
  page._newNote = false; page._selectedNoteID = 'n3';
  page.applyProjectDetail(saved, '', null, null, 'editor');
  const savedInstance = page._draftInstance.id;
  assert.notEqual(savedInstance, beforeSaveInstance, '保存后身份从新草稿转为已保存笔记');

  const revised = { project: { project_id: 'p' }, notes: [{ note_id: 'n3', revision: 2, title: '新方案', body: '新正文', body_format: 'plain' }], versions: [] };
  page.applyProjectDetail(revised, '', null, null, 'editor');
  assert.notEqual(page._draftInstance.id, savedInstance, '修订变化必须换实例');

  await page.handleBack();
  assert.equal(page.data.pageView, 'detail');
  assert.equal(page._draftInstance, null, '丢弃/离开编辑器必须清空实例');
});

test('changing the account clears the draft instance so an old AI result cannot be adopted', async () => {
  let token = 'session-token';
  let navigation = null;
  const sent = [];
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [], versions: [] }),
    listProjectNoteProjects: async () => ({ items: [], next_cursor: '' }),
    workbenchContext: async () => ({ owners: [] }),
  }, {
    getStorageSync: key => key === 'token' ? token : '',
    navigateTo: options => { navigation = options; options.success({ eventChannel: { emit: (...args) => sent.push(args) } }); },
  });
  page._visible = true; page._token = token; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [], versions: [] }, '', null, null, 'editor');
  const instance = page._draftInstance.id;
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  const launch = page._writingLaunch;
  token = 'session-two';
  page._token = 'session-token';
  await page.onShow();
  assert.equal(page._draftInstance, null, '换账号必须清空草稿实例');
  page.receiveNoteWriting({ source: 'project_note', project_id: 'p', note_id: '', note_revision: 0, draft_instance_id: instance, text: '旧账号文案' }, launch);
  const ack = sent.filter(args => args[0] === 'writingAck').map(args => args[1]).pop();
  assert.equal(ack.state, 'invalid', '换账号后旧实例回填必须拒绝');
});

// F2 / T1.2：丢弃当前编辑实例（含历史版本往返）后，即使回到同一笔记也要换新实例。
test('discarding edits through the version view rotates the draft instance on return to the same note', async () => {
  const detail = { project: { project_id: 'p' }, notes: [{ note_id: 'n1', revision: 2, title: '方案', body: '正文', body_format: 'plain' }], versions: [{ version_id: 'v1', note_id: 'n1', revision: 2, label: 'V2' }] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => detail,
    getProjectNote: async (projectID, noteID) => ({ ...detail.notes.find(item => item.note_id === noteID), project_id: projectID }),
    getProjectNoteVersion: async (projectID, versionID) => ({ project_id: projectID, version_id: versionID, note_id: 'n1', revision: 2, title: '方案', body: '正文', body_format: 'plain', media: [] }),
  }, {
    showModal: options => options.success({ confirm: true }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  const editing = page._draftInstance.id;

  page.setData({ busy: false });
  await page.selectVersion({ currentTarget: { dataset: { id: 'v1' } } });
  assert.equal(page._draftInstance, null, '进入历史版本即放弃当前编辑实例');

  page.setData({ busy: false });
  await page.returnToDraft();
  assert.ok(page._draftInstance && page._draftInstance.id, '返回草稿必须重新绑定实例');
  assert.notEqual(page._draftInstance.id, editing, '同一笔记同一修订也不得复用已丢弃实例');
});

// F1+F2 / T1.2：回执丢失后重进再采纳，只重放成功确认，不重复追加。
test('re-adopting the same AI result after a lost ack replays success instead of appending twice', () => {
  const sent = [];
  let navigation = null;
  const page = pageHarness('projectnotes', {}, { navigateTo: options => { navigation = options; options.success({ eventChannel: { emit: (...args) => sent.push(args) } }); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 3 }, noteTitle: '标题', noteBody: '原文' });
  const acks = () => sent.filter(args => args[0] === 'writingAck').map(args => args[1]);
  const payload = { source: 'project_note', project_id: 'p', note_id: 'n', note_revision: 3, title: 'AI 改过的标题', text: 'AI 文案', request: 1, operation: 'ai-result-d1-r1' };
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  page.receiveNoteWriting(payload, page._writingLaunch);
  assert.equal(acks()[0].state, 'applied');
  assert.equal(page.data.noteBody, '原文\n\nAI 文案');
  // 回执丢失 → AI 页重进 → 原页发起新的 launch，同一 operation 再次采纳
  page.openNoteAIWriting();
  page._writingLaunch.channel = { emit: (...args) => sent.push(args) };
  page.receiveNoteWriting({ ...payload, request: 2 }, page._writingLaunch);
  assert.equal(acks()[1].state, 'applied');
  assert.equal(acks()[1].replayed, true, '跨 launch 只重放成功确认');
  assert.equal(page.data.noteBody, '原文\n\nAI 文案', '不得重复追加');
});

// F3 / T1.3：上传批次逐条保留、继续尝试剩余文件、失败项可重试且只重试失败项。
test('a failed media upload keeps earlier successes, continues the batch and only retries failures', async () => {
  const calls = [];
  const names = [];
  let failuresLeft = 1;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (projectID, path, name) => {
      calls.push(path);
      names.push(name);
      if (path === '/tmp/3.jpg' && failuresLeft > 0) { failuresLeft -= 1; throw Object.assign(new Error('文件超出大小限制'), { statusCode: 413 }); }
      return { asset: { media_id: 'm' + path.split('/').pop() } };
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const files = Array.from({ length: 9 }, (_, index) => ({
    tempFilePath: `/tmp/${index + 1}.jpg`,
    fileType: 'image',
    name: index === 2 ? '微信文件.pdf' : undefined,
  }));
  await page.uploadNoteMedia(files);

  assert.equal(calls.length, 9, '第 3 张失败后仍继续尝试第 4~9 张');
  assert.equal(page.data.noteMedia.length, 8, '已成功的 8 张全部保留');
  assert.deepEqual(Array.from(page.data.noteMedia.slice(0, 2), item => item.media_id), ['m1.jpg', 'm2.jpg'], '前 2 张仍可见');
  assert.equal(page.noteDraft().media_ids.length, 8, '已成功的素材可保存');
  assert.equal(page.data.mediaUploadFailures.length, 1);
  assert.equal(page.data.mediaUploadFailures[0].name, '微信文件.pdf');
  assert.equal(page.data.mediaUploadFailures[0].message, '文件超出大小限制');
  assert.match(page.data.notice, /已上传 8 个，1 个失败，可重试/);
  assert.match(page.data.mediaFailureSummary, /微信文件\.pdf/);

  calls.length = 0;
  await page.retryNoteMediaFailures();
  assert.deepEqual(names, [undefined, undefined, '微信文件.pdf', undefined, undefined, undefined, undefined, undefined, undefined,
    '微信文件.pdf'], '重试只上传失败项且保留原始文件名');
  assert.equal(page.data.noteMedia.length, 9);
  assert.equal(page.data.mediaUploadFailures.length, 0);
  assert.equal(page.data.mediaFailureSummary, '');
});

test('media upload errors keep the server message and flag network failures separately', async () => {
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (projectID, path) => {
      if (path === '/tmp/a.jpg') throw Object.assign(new Error('单张图片不能超过 10 MiB'), { statusCode: 413 });
      throw new Error('私有素材上传失败');
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }, { tempFilePath: '/tmp/b.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures[0].message, '单张图片不能超过 10 MiB', 'HTTP 错误保留 data.msg');
  assert.equal(page.data.mediaUploadFailures[1].message, '网络异常，请检查网络后重试', '网络错误给出可区分提示');
  assert.equal(page.data.noteMedia.length, 0);
  assert.equal(page.data.error, '单张图片不能超过 10 MiB');
});

// F3 / T1.3：失败队列跨保存保留、跨草稿隔离，并有可见的失败原因。
test('unretried upload failures survive saving the same note and stay out of a new draft', async () => {
  const saved = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', media_ids: [] };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { throw Object.assign(new Error('网络异常'), { statusCode: 502 }); },
    createProjectNote: async () => saved,
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [saved], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [], versions: [] }, '', null, null, 'editor');
  const draftInstance = page._draftInstance.id;
  page.setData({ noteTitle: '标题', noteBody: '正文' });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1);
  assert.equal(page.data.mediaUploadFailures[0].name, 'a.jpg');

  // 保存当前（新）草稿：失败队列属于同一个笔记，必须保留
  await page.persistNote(false);
  const store = page._noteMediaFailures || {};
  const noteKey = Object.keys(store).find(key => key.endsWith('|note:n1'));
  assert.ok(noteKey, '保存后队列跟随新笔记身份');
  assert.equal(store[noteKey].length, 1);
  assert.equal(page.data.mediaUploadFailures.length, 1, '保存同一条草稿不得清空失败队列');

  // 新建草稿：不得继承上一条草稿的失败队列
  page._selectedNoteID = ''; page._newNote = false; page._draftInstance = null;
  await startGalleryNote(page);
  assert.notEqual(page._draftInstance.id, draftInstance);
  assert.equal(page.data.mediaUploadFailures.length, 0, '新草稿不得出现旧草稿的失败队列');
});

test('a failed batch is merged with new failures without duplicating entries', async () => {
  let fail = true;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { if (fail) throw new Error('私有素材上传失败'); return { asset: { media_id: 'm' + Math.random() } }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1);
  // 追加新批次：旧失败项保留、新的失败项合并，同一文件不重复
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }, { tempFilePath: '/tmp/b.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 2);
  assert.match(page.data.notice, /已上传 0 个，2 个失败，可重试/);
  fail = false;
  await page.retryNoteMediaFailures();
  assert.equal(page.data.mediaUploadFailures.length, 0, '重试成功后清空对应失败项');
});

test('the media retry surface exposes each failure reason, not only file names', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(wxml, /wx:for="\{\{mediaUploadFailures\}\}"/);
  assert.match(wxml, /\{\{item\.name\}\}：\{\{item\.message\}\}/, '失败项必须同时展示文件名与原因');
  assert.match(wxml, /bindtap="retryNoteMediaFailures"/);
  assert.match(wxml, /\{\{mediaRetryLabel\}\}/, '按钮文案必须与实际单轮处理数量一致');
});

test('an unparsable upload response keeps its http status code for error classification', () => {
  const { api } = loadAPI({
    uploadFile(options) { options.success({ statusCode: 502, data: '<html>bad gateway</html>' }); },
  });
  return api.uploadProjectNoteMedia('project-one', '/tmp/a.jpg').then(
    () => { throw new Error('应当失败'); },
    error => assert.equal(error.statusCode, 502),
  );
});

// F3 / T1.3：后台完成的上传不得被失效回调丢弃，返回后要接纳；队列按笔记隔离且可恢复。
test('uploads that finish while backgrounded are accepted on return instead of being lost', async () => {
  let resolveUpload;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [], versions: [] }, '', null, null, 'editor');
  const pendingUpload = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  page.onHide();
  resolveUpload({ asset: { media_id: 'm-a' } });
  await pendingUpload;
  assert.equal(page.data.noteMedia.length, 1, '同草稿后台完成的上传必须保留');
  assert.equal(page.data.noteMedia[0].media_id, 'm-a');
  assert.equal(page.data.busy, false, '完成后必须释放自己的锁');

  await page.onShow();
  assert.equal(page.data.noteMedia.length, 1, '返回后不得重复接纳');
  assert.equal(page.data.noteMedia[0].media_id, 'm-a');
});

test('an access recheck keeps the in-flight upload lock so no save starts underneath it', async () => {
  let resolveUpload, saves = 0;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
    createProjectNote: async () => { saves += 1; return { note_id: 'n1', revision: 1 }; },
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [], versions: [] }, '', null, null, 'editor');
  page.setData({ noteTitle: '标题', noteBody: '正文' });
  const pendingUpload = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  page.onHide();
  await page.onShow();
  assert.equal(page.data.busy, true, '同账号重验不得释放在途上传的锁');
  await page.createProjectNote();
  assert.equal(saves, 0, '上传未结束不得开始保存');

  resolveUpload({ asset: { media_id: 'm-a' } });
  await pendingUpload;
  assert.equal(page.data.busy, false);
});

test('failure queues are kept per note so switching away and back restores them', async () => {
  const detail = {
    project: { project_id: 'p' },
    notes: [
      { note_id: 'n1', revision: 1, title: '方案一', body: '正文一', body_format: 'plain' },
      { note_id: 'n2', revision: 1, title: '方案二', body: '正文二', body_format: 'plain' },
    ],
    versions: [],
  };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { throw new Error('私有素材上传失败'); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1, 'n1 的失败队列可见');

  page._selectedNoteID = 'n2';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  assert.equal(page.data.mediaUploadFailures.length, 0, 'n2 不得继承 n1 的失败队列');
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/b.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1);
  assert.equal(page.data.mediaUploadFailures[0].name, 'b.jpg');

  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  assert.equal(page.data.mediaUploadFailures.length, 1, '切回 n1 恢复自己的失败队列');
  assert.equal(page.data.mediaUploadFailures[0].name, 'a.jpg');
});

// F3 / T1.3：批次身份校验——换账号立即停批、后台素材进保存载荷、接纳素材保持未保存、队列不被淘汰。
test('an account change stops the rest of an in-flight upload batch', async () => {
  let token = 'session-token';
  let resolveFirst;
  const calls = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: (projectID, path) => { calls.push(path); if (path === '/tmp/1.jpg') return new Promise(resolve => { resolveFirst = resolve; }); return Promise.resolve({ asset: { media_id: 'm2' } }); },
    listProjectNoteProjects: async () => ({ items: [], next_cursor: '' }),
    workbenchContext: async () => ({ owners: [] }),
  }, { getStorageSync: key => key === 'token' ? token : (key === 'userInfo' ? { id: 101 } : '') });
  page._visible = true; page._token = token; page._epoch = 1; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'p' } });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/1.jpg' }, { tempFilePath: '/tmp/2.jpg' }, { tempFilePath: '/tmp/3.jpg' }]);
  token = 'session-two';
  await page.onShow();
  resolveFirst({ asset: { media_id: 'm1' } });
  await pending;
  assert.deepEqual(calls, ['/tmp/1.jpg'], '换账号后不得再用新账号凭证发旧账号的文件');
  assert.equal(page.data.noteMedia.length, 0, '旧账号上传不得写入');
  assert.equal(page.data.busy, false);
  assert.equal(page._noteMediaFailures, null, '旧回调不得重建已清空的存储');
});

test('media uploaded while backgrounded is included in the next save payload', async () => {
  let resolveUpload, savedPayload = null;
  const saved = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', media_ids: ['m-a'] };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
    createProjectNote: async (projectID, draft) => { savedPayload = draft; return saved; },
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [saved], versions: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [], versions: [] }, '', null, null, 'editor');
  page.setData({ noteTitle: '标题', noteBody: '正文' });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  page.onHide();
  resolveUpload({ asset: { media_id: 'm-a' } });
  await pending;
  await page.onShow();
  assert.equal(page.data.noteMedia.length, 1);
  await page.persistNote(false);
  assert.deepEqual(Array.from(savedPayload.media_ids), ['m-a'], '后台完成的素材必须进入保存载荷');
});

test('media accepted after a refresh stays unsaved so leaving asks before dropping it', () => {
  const note = { note_id: 'n1', revision: 1, title: '方案', body: '正文', body_format: 'plain', media_ids: [] };
  const detail = { project: { project_id: 'p' }, notes: [note], versions: [] };
  const page = pageHarness('projectnotes', {});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  assert.equal(page.hasUnsavedChanges(), false);
  page.stashPendingMedia(page.mediaFailureOwnerKey(), [{ file: { tempFilePath: '/tmp/a.jpg' }, asset: { media_id: 'm-a' } }]);
  page.applyProjectDetail(detail, '', null, null, 'editor');
  assert.equal(page.data.noteMedia.length, 1);
  assert.equal(page.data.noteMedia[0].media_id, 'm-a');
  assert.equal(page.hasUnsavedChanges(), true, '接纳的素材必须保持未保存状态');
});

test('the current note failure queue is never evicted by many other owners', async () => {
  const notes = Array.from({ length: 12 }, (_, index) => ({ note_id: 'n' + (index + 1), revision: 1, title: '方案' + index, body: '正文', body_format: 'plain' }));
  const detail = { project: { project_id: 'p' }, notes, versions: [] };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { throw new Error('私有素材上传失败'); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const store = {};
  for (let index = 1; index <= 11; index += 1) store['101|p|note:n' + index] = [{ tempFilePath: '/tmp/old' + index + '.jpg', name: 'old' + index + '.jpg', message: '网络异常' }];
  page._noteMediaFailures = store;
  page._selectedNoteID = 'n12';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1, '当前笔记的失败项不得被淘汰');
  assert.equal(page.data.mediaUploadFailures[0].name, 'a.jpg');
  assert.ok(Object.keys(page._noteMediaFailures).length <= 10, '归属数量保持有界');
});

test('a new batch reports its own counts while older failures stay pending separately', async () => {
  let fail = true;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { if (fail) throw new Error('私有素材上传失败'); return { asset: { media_id: 'm' + Math.random() } }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const batch = Array.from({ length: 9 }, (_, index) => ({ tempFilePath: `/tmp/${index + 1}.jpg`, fileType: 'image' }));
  await page.uploadNoteMedia(batch);
  assert.match(page.data.notice, /已上传 0 个，9 个失败，可重试/);
  fail = false;
  await page.uploadNoteMedia(Array.from({ length: 9 }, (_, index) => ({ tempFilePath: `/tmp/ok${index + 1}.jpg`, fileType: 'image' })));
  assert.equal(page.data.mediaUploadFailures.length, 9, '历史失败仍在队列可重试');
  assert.match(page.data.notice, /已上传 9 个，0 个失败/, '全成功也要显示本批 N/M 数量');
  assert.doesNotMatch(page.data.notice, /9 个失败，可重试/);
  assert.match(page.data.notice, /另有 9 个历史失败待重试/);
});

// F3 / T1.3：卸载/撤权后旧上传不得重建已清空的状态；回访旧 owner 不得丢失当前失败队列。
test('an upload finishing after unload never rebuilds the cleared state', async () => {
  let resolveUpload;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  page.onUnload();
  assert.equal(page._noteMediaFailures, null);
  assert.equal(page._noteMediaPending, null);
  resolveUpload({ asset: { media_id: 'm-a' } });
  await pending;
  assert.equal(page._noteMediaFailures, null, '卸载后旧回调不得重建失败队列');
  assert.equal(page._noteMediaPending, null, '卸载后旧回调不得写挂起素材');
  assert.equal(page.data.noteMedia.length, 0, '卸载后不得再写页面');
});

test('a revoked access invalidates an in-flight upload without rebuilding state', async () => {
  let resolveUpload;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
    getProjectNoteProject: async () => { throw Object.assign(new Error('无权访问'), { statusCode: 403 }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'old' }] });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  await page.revalidateProjectAccess();
  assert.equal(page.data.noteMedia.length, 0, '撤权清空受保护内容');
  assert.equal(page._noteMediaFailures, null);
  resolveUpload({ asset: { media_id: 'm-a' } });
  await pending;
  assert.equal(page._noteMediaFailures, null, '撤权后旧回调不得重建失败队列');
  assert.equal(page.data.noteMedia.length, 0);
});

test('returning to the oldest failure owner keeps its queue visible and bounded', async () => {
  const notes = Array.from({ length: 12 }, (_, index) => ({ note_id: 'n' + (index + 1), revision: 1, title: '方案' + index, body: '正文', body_format: 'plain' }));
  const detail = { project: { project_id: 'p' }, notes, versions: [] };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { throw new Error('私有素材上传失败'); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const store = {};
  for (let index = 1; index <= 11; index += 1) store['101|p|note:n' + index] = [{ tempFilePath: '/tmp/old' + index + '.jpg', name: 'old' + index + '.jpg', message: '网络异常' }];
  page._noteMediaFailures = store;
  for (let index = 0; index < 12; index += 1) {
    page._selectedNoteID = 'n' + (index + 1);
    page.applyProjectDetail(detail, '', null, null, 'editor');
  }
  assert.equal(Object.keys(page._noteMediaFailures).length, 11, '浏览笔记不得凭空创建空归属');

  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/new.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 2, '回访最老 owner 时其失败队列必须可见');
  const keys = Object.keys(page._noteMediaFailures);
  assert.ok(keys.length <= 10, '归属数量保持有界');
  assert.ok(keys.some(key => key.endsWith('|note:n1')), '当前 owner 不得被自己的写入淘汰');
});

// F3 / T1.3：成功批次不占用失败队列容量；历史失败超过 9 项时分轮重试。
test('successful batches never store empty owners or evict a real failure queue', async () => {
  const notes = Array.from({ length: 11 }, (_, index) => ({ note_id: 'n' + (index + 1), revision: 1, title: '方案' + index, body: '正文', body_format: 'plain' }));
  const detail = { project: { project_id: 'p' }, notes, versions: [] };
  let fail = true;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { if (fail) throw new Error('私有素材上传失败'); return { asset: { media_id: 'm' + Math.random() } }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1);

  fail = false;
  for (let index = 2; index <= 11; index += 1) {
    page._selectedNoteID = 'n' + index;
    page.applyProjectDetail(detail, '', null, null, 'editor');
    await page.uploadNoteMedia([{ tempFilePath: '/tmp/ok' + index + '.jpg', fileType: 'image' }]);
  }
  const store = page._noteMediaFailures || {};
  assert.equal(Object.keys(store).length, 1, '成功的批次不得留下空 owner');
  assert.ok(Object.keys(store).some(key => key.endsWith('|note:n1')), '真实失败队列不得被挤掉');

  page._selectedNoteID = 'n1';
  page.applyProjectDetail(detail, '', null, null, 'editor');
  assert.equal(page.data.mediaUploadFailures.length, 1, '切回后失败项仍可重试');
});

test('retrying more than nine failures splits into batches of nine', async () => {
  const calls = [];
  let fail = true;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (projectID, path) => { calls.push(path); if (fail) throw new Error('私有素材上传失败'); return { asset: { media_id: 'm' + path.split('/').pop() } }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const firstBatch = Array.from({ length: 9 }, (_, index) => ({ tempFilePath: `/tmp/a${index + 1}.jpg`, fileType: 'image' }));
  const secondBatch = Array.from({ length: 9 }, (_, index) => ({ tempFilePath: `/tmp/b${index + 1}.jpg`, fileType: 'image' }));
  await page.uploadNoteMedia(firstBatch);
  await page.uploadNoteMedia(secondBatch);
  assert.equal(page.data.mediaUploadFailures.length, 18);

  calls.length = 0;
  await page.retryNoteMediaFailures();
  assert.equal(calls.length, 9, '单轮重试不得超过 9 项');
  assert.match(page.data.notice, /已上传 0 个，9 个失败，可重试/);
  assert.equal(page.data.mediaUploadFailures.length, 18, '未重试的 9 项继续保留');

  assert.match(page.data.mediaRetryLabel, /重试下一批 9 个（共 18 个待处理）/, '按钮文案与实际处理数量一致');
  calls.length = 0;
  fail = false;
  await page.retryNoteMediaFailures();
  assert.equal(calls.length, 9, '第二轮仍只重试 9 项');
  assert.ok(calls.every(path => path.startsWith('/tmp/b')), '队首持续失败项必须让位给未尝试项');
  assert.equal(page.data.mediaUploadFailures.length, 9, '成功后只剩持续失败的第一批 9 项');
  assert.ok(page.data.mediaUploadFailures.every(item => item.tempFilePath.startsWith('/tmp/a')));
  assert.match(page.data.mediaRetryLabel, /重试失败的 9 个素材/);
});

// F3 / T1.3：旧重试收尾不得影响新重试的轮转集合（集合绑定单次上传操作）。
test('an old retry cannot disturb the rotation of a newer retry', async () => {
  const pending = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise((resolve, reject) => pending.push({ resolve, reject })),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  // 先建立旧失败队列，并必须通过 retryNoteMediaFailures() 入口启动旧重试（旧缺陷就在它的 finally）。
  const oldItems = Array.from({ length: 9 }, (_, index) => ({ tempFilePath: `/tmp/o${index + 1}.jpg`, name: `o${index + 1}.jpg`, message: '网络异常' }));
  page.setMediaFailures(page.mediaFailureOwnerKey(), oldItems);
  page.publishMediaFailures();
  const oldRetry = page.retryNoteMediaFailures();
  assert.equal(pending.length, 1, '旧重试发起首个请求');

  // 旧重试期间撤权/清空，再重建队列并启动新重试
  page.clearProtected();
  page.setData({ selectedProject: { project_id: 'p' } });
  const seeded = [];
  for (let index = 1; index <= 9; index += 1) seeded.push({ tempFilePath: `/tmp/b${index}.jpg`, name: `b${index}.jpg`, message: '网络异常' });
  for (let index = 1; index <= 9; index += 1) seeded.push({ tempFilePath: `/tmp/a${index}.jpg`, name: `a${index}.jpg`, message: '网络异常' });
  page.setMediaFailures(page.mediaFailureOwnerKey(), seeded);
  page.publishMediaFailures();
  const newRetry = page.retryNoteMediaFailures();
  assert.equal(pending.length, 2, '新重试串行发起首个请求');

  pending[0].reject(new Error('旧批次已失效'));
  await oldRetry;
  for (let index = 1; index <= 9; index += 1) {
    pending[index].reject(new Error('仍然失败'));
    await new Promise(resolve => setTimeout(resolve, 0));
  }
  await newRetry;

  const order = Array.from(page.data.mediaUploadFailures, item => item.tempFilePath);
  assert.equal(order.length, 18, '失败项一个都不丢');
  assert.ok(order.slice(0, 9).every(path => path.startsWith('/tmp/a')), '未尝试项排在本轮失败项之前（轮转生效）');
  assert.ok(order.slice(9).every(path => path.startsWith('/tmp/b')));
});

// F3 / T1.4：上传操作身份——进入历史/只读状态后，后续请求立即停止且不写回。
test('an in-flight upload stops before the next request when the draft becomes read-only', async () => {
  let resolveFirst;
  const calls = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: (projectID, path) => {
      calls.push(path);
      if (path === '/tmp/1.jpg') return new Promise(resolve => { resolveFirst = resolve; });
      return Promise.resolve({ asset: { media_id: 'm2' } });
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/1.jpg' }, { tempFilePath: '/tmp/2.jpg' }, { tempFilePath: '/tmp/3.jpg' }]);
  page.setData({ historyMode: true });
  resolveFirst({ asset: { media_id: 'm1' } });
  await pending;
  assert.deepEqual(calls, ['/tmp/1.jpg'], '身份失效后不得再发后续请求');
  assert.equal(page.data.noteMedia.length, 0, '失效批次不得写回页面');
});

test('the notes page marks itself unloaded so late uploads never write back', async () => {
  let resolveUpload;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image' }]);
  page.onUnload();
  assert.equal(page._unloaded, true, 'onUnload 必须设置卸载标记');
  resolveUpload({ asset: { media_id: 'm-a' } });
  await pending;
  assert.equal(page.data.noteMedia.length, 0);
});

// F3 / 批次 1：上传接口权限终态、并发重入、token 变化未 onShow 的锁释放。
test('an upload permission failure hides the draft and never enters the retry queue', async () => {
  const calls = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (projectID, path) => { calls.push(path); throw Object.assign(new Error('无权访问'), { statusCode: 403 }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'old' }], noteBody: '私密正文' });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/1.jpg' }, { tempFilePath: '/tmp/2.jpg' }, { tempFilePath: '/tmp/3.jpg' }]);
  assert.deepEqual(calls, ['/tmp/1.jpg'], '权限终态后立即停止余下请求');
  assertCreatorGate(page, 403);
  assert.equal(page.data.noteMedia.length, 1, '保留同账号草稿素材，失败上传不能加入');
  assert.equal(page.data.noteBody, '私密正文', '正文仅在门禁后保留');
  assert.equal(page.data.mediaUploadFailures.length, 0, '权限错误不得进入重试队列');
  assert.equal(page.data.busy, false);
});

test('concurrent upload batches are rejected and cannot unlock each other', async () => {
  const pending = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => pending.push(resolve)),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const first = page.uploadNoteMedia([{ tempFilePath: '/tmp/1.jpg' }]);
  assert.equal(pending.length, 1);
  const second = page.uploadNoteMedia([{ tempFilePath: '/tmp/2.jpg' }]);
  assert.equal(pending.length, 1, '并发批次必须被拒绝');
  await second;
  pending[0]({ asset: { media_id: 'm1' } });
  await first;
  assert.equal(page.data.busy, false);
  assert.equal(page.data.noteMedia.length, 1);
  assert.equal(page.data.noteMedia[0].media_id, 'm1');
});

test('a token change without onShow still releases the upload lock without writing data', async () => {
  let resolveUpload;
  let token = 'session-token';
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { resolveUpload = resolve; }),
  }, { getStorageSync: key => key === 'token' ? token : '' });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg' }]);
  token = 'session-two';
  resolveUpload({ asset: { media_id: 'm-a' } });
  await pending;
  assert.equal(page.data.busy, false, 'token 变化后必须释放自己的锁');
  assert.equal(page.data.noteMedia.length, 0, '不得写入旧账号素材');
});

// F3 / 批次 1：迟到权限错误不得清理新账号状态；选择器迟到回调不得跨账号上传。
test('a late permission error from an old upload cannot clear the new account state', async () => {
  const pending = [];
  let token = 'session-token';
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise((resolve, reject) => pending.push({ resolve, reject })),
  }, { getStorageSync: key => key === 'token' ? token : (key === 'userInfo' ? { id: 101 } : '') });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteBody: 'A 正文' });
  const oldUpload = page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg' }]);
  assert.equal(pending.length, 1);

  // 换账号并载入 B 的状态
  token = 'session-two'; page._token = 'session-two';
  page.clearProtected();
  page._loaded = true;
  page.setData({ selectedProject: { project_id: 'p' }, noteBody: 'B 正文', noteMedia: [{ media_id: 'b1' }] });
  const newUpload = page.uploadNoteMedia([{ tempFilePath: '/tmp/b.jpg' }]);
  assert.equal(pending.length, 2);

  pending[0].reject(Object.assign(new Error('无权访问'), { statusCode: 403 }));
  await oldUpload;
  assert.equal(page.data.noteBody, 'B 正文', '旧账号迟到 403 不得清空新账号正文');
  assert.equal(page.data.selectedProject && page.data.selectedProject.project_id, 'p');
  assert.equal(page.data.noteMedia.length, 1, '既有素材保留');
  assert.ok(page._noteMediaUpload, '新上传的锁不得被旧响应解除');

  pending[1].resolve({ asset: { media_id: 'b2' } });
  await newUpload;
  assert.equal(page.data.noteMedia.length, 2);
  assert.equal(page.data.busy, false);
});

test('a late media picker success cannot upload into another account', async () => {
  const uploads = [];
  const pickers = [];
  let token = 'session-token';
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async (projectID, path) => { uploads.push([token, projectID, path]); return { asset: { media_id: 'm1' } }; },
  }, {
    getStorageSync: key => key === 'token' ? token : (key === 'userInfo' ? { id: 101 } : ''),
    chooseMedia: options => pickers.push(options),
  });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  page.chooseNoteMedia();
  page.chooseNoteMedia();
  assert.equal(pickers.length, 1, '连续点击不得打开两个选择器');

  token = 'session-two'; page._token = 'session-two';
  page.clearProtected();
  page.setData({ selectedProject: { project_id: 'p2' } });
  pickers[0].success({ tempFiles: [{ tempFilePath: '/tmp/a.jpg' }] });
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(uploads.length, 0, '旧账号的迟到选择结果不得上传');
});

// 批次 2 / T2.4：客户端预检先于请求（20 MiB / 500 MiB / 50 项）。
test('client precheck rejects oversized or over-count media before any request', async () => {
  const calls = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { calls.push('upload'); return { asset: { media_id: 'm' } }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/big.jpg', fileType: 'image', size: 21 * 1024 * 1024 }]);
  assert.equal(calls.length, 0, '超限不得发起上传');
  assert.match(page.data.error, /图片不能超过 20\.0 MB/);

  page.setData({ noteMedia: Array.from({ length: 50 }, (_, index) => ({ media_id: 'm' + index })), error: '' });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image', size: 1024 }]);
  assert.equal(calls.length, 0, '累计超 50 项不得上传');
  assert.match(page.data.error, /最多 50 项/);

  page.setData({ noteMedia: [], error: '' });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/v.mp4', fileType: 'video', size: 501 * 1024 * 1024 }]);
  assert.equal(calls.length, 0, '超大视频不得上传');
  assert.match(page.data.error, /视频不能超过 500\.0 MB/);

  page.setData({ error: '' });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/ok.jpg', fileType: 'image', size: 19 * 1024 * 1024 }]);
  assert.equal(calls.length, 1, '合法大图照常上传');
});

// 批次 2 / T2.1：选择器取消与权限拒绝给出可行动提示且不改变内容。
test('cancelled or permission-denied pickers report actionable messages', () => {
  const pickers = [];
  const page = pageHarness('projectnotes', {}, { chooseMedia: options => pickers.push(options) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteBody: '保留内容' });
  page.chooseNoteMedia();
  pickers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.match(page.data.notice, /已取消/);
  assert.equal(page.data.noteBody, '保留内容');

  page.chooseNoteMedia();
  pickers[1].fail({ errMsg: 'chooseMedia:fail auth deny' });
  assert.match(page.data.error, /权限/);
  assert.equal(page.data.noteBody, '保留内容');
});

// 批次 2 / T2.2：重开草稿补缩略图、失败单项重试、补下载路径不进保存载荷。
test('reopened drafts hydrate thumbnails without dirtying the form', async () => {
  let fail = true;
  const downloads = [];
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', media: [{ media_id: 'img1', kind: 'image' }, { media_id: 'vid1', kind: 'video' }] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [note], versions: [] }),
    downloadProjectNoteMedia: async (projectID, id) => { downloads.push(id); if (fail) throw new Error('下载失败'); return '/tmp/' + id; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  const tick = () => new Promise(resolve => setTimeout(resolve, 10));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.noteMedia.length, 2);
  assert.match(page.data.noteMedia[0].preview_error, /素材暂时无法显示/);
  assert.equal(page.hasUnsavedChanges(), false, '补缩略图不得弄脏表单');

  fail = false;
  page.retryNoteMediaPreview({ currentTarget: { dataset: { id: 'img1' } } });
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/img1');
  assert.equal(page.data.noteMedia[0].preview_error || '', '');
  assert.equal(page.hasUnsavedChanges(), false, '补下载路径不进 dirty state');
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['img1', 'vid1'], '保存载荷仍是 media_id');
});

test('note video preview has an explicit return action and keeps the unsaved editor intact', async () => {
  let paused = 0;
  const page = pageHarness('projectnotes', {}, { createVideoContext: () => ({ pause() { paused++; } }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '未保存标题', noteBody: '未保存正文', noteMedia: [{ media_id: 'v1', kind: 'video', local_path: '/tmp/v.mp4' }] });
  page.ensureDraftInstance();
  page._noteFormBaseline = page.noteFormSignature();
  page.setData({ noteBody: '未保存正文（已修改）', noteDirty: true });
  const signature = page.noteFormSignature();
  const media = JSON.stringify(page.data.noteMedia);
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  assert.equal(page.data.noteVideoPreview.src, '/tmp/v.mp4');
  await page.handleBack();
  assert.equal(page.data.noteVideoPreview, null);
  assert.equal(page.data.pageView, 'editor');
  assert.equal(page.data.noteTitle, '未保存标题');
  assert.equal(page.data.noteBody, '未保存正文（已修改）');
  assert.equal(JSON.stringify(page.data.noteMedia), media);
  assert.equal(page.data.noteDirty, true);
  assert.equal(page.noteFormSignature(), signature);
  assert.equal(page.hasUnsavedChanges(), true);
  assert.equal(paused, 1);
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /bindtap="closeNoteVideoPreview"[^>]*>[^<]*返回编辑/);
  assert.match(template, /show-fullscreen-btn="\{\{false\}\}"/);
});

test('protected clearing and unload invalidate private video playback and late errors', () => {
  let actor = 101, paused = 0;
  const page = pageHarness('projectnotes', {}, {
    getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: actor } : '',
    createVideoContext: () => ({ pause() { paused++; } }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '草稿', noteBody: '正文', noteDirty: true, noteMedia: [{ media_id: 'v1', kind: 'video', local_path: '/tmp/v.mp4' }] });
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  const beforeClear = page.data.noteVideoPreview;
  page.clearProtected();
  assert.equal(page.data.noteVideoPreview, null);
  assert.equal(page._noteVideoPreviewLaunch, null);
  assert.equal(paused, 1);

  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '新草稿', noteBody: '新正文', noteDirty: true, noteMedia: [{ media_id: 'v1', kind: 'video', local_path: '/tmp/v.mp4' }] });
  page.ensureDraftInstance(true);
  page.noteVideoPreviewError({ currentTarget: { dataset: { id: 'v1', src: beforeClear.src, generation: beforeClear.generation } } });
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/v.mp4', '保护性清空前的错误不得清除重载草稿');

  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  const beforeActorChange = page.data.noteVideoPreview;
  actor = 202;
  page.ensureDraftInstance(true);
  page.noteVideoPreviewError({ currentTarget: { dataset: { id: 'v1', src: beforeActorChange.src, generation: beforeActorChange.generation } } });
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/v.mp4', '同 token 换 actor 后旧错误不得改写新账号草稿');

  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  page.onUnload();
  assert.equal(page.data.noteVideoPreview, null);
  assert.equal(page._noteVideoPreviewLaunch, null);
  assert.equal(paused, 2, '卸载前必须暂停当前私密视频');
});

test('a video error from a replaced draft instance cannot clear the reloaded draft', () => {
  const page = pageHarness('projectnotes');
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note: { note_id: 'n1', revision: 1 }, noteMedia: [{ media_id: 'v1', kind: 'video', local_path: '/tmp/v.mp4' }] });
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  const old = page.data.noteVideoPreview;
  page.ensureDraftInstance(true);
  page.noteVideoPreviewError({ currentTarget: { dataset: { id: 'v1', src: old.src, generation: old.generation } } });
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/v.mp4');
  assert.equal(page.data.noteVideoPreview.generation, old.generation, '草稿实例替换后旧事件不得关闭当前播放层');
});

test('late video errors and backgrounding cannot affect a new private preview or erase the draft', () => {
  const page = pageHarness('projectnotes');
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '未保存', noteBody: '保留草稿', noteMedia: [{ media_id: 'v1', kind: 'video', local_path: '/tmp/v.mp4' }] });
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  const old = page.data.noteVideoPreview;
  page.closeNoteVideoPreview();
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  const fresh = page.data.noteVideoPreview;
  page.noteVideoPreviewError({ currentTarget: { dataset: { id: 'v1', src: old.src, generation: old.generation } } });
  assert.equal(page.data.noteVideoPreview.generation, fresh.generation);
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/v.mp4');
  page.onHide();
  assert.equal(page.data.noteVideoPreview, null);
  assert.equal(page.data.noteTitle, '未保存');
  assert.equal(page.data.noteBody, '保留草稿');
});

test('note AI assistance places copy inside the result and only two actions below it', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const panel = template.slice(template.indexOf('class="ai-panel"'));
  assert.doesNotMatch(panel, /只使用当前项目|生成结果会在这里出现|复制全文<\/button>/);
  assert.match(panel, /class="ai-result-copy"[^>]*bindtap="copyNoteAI"/);
  assert.match(panel, /mini-icon name="copy"/);
  const actions = panel.match(/<view class="ai-panel-actions">([\s\S]*?)<\/view>/)[1];
  assert.equal((actions.match(/<button/g) || []).length, 2);
  assert.ok(panel.indexOf('ai-result-box') < panel.indexOf('ai-panel-actions'));
});

// 批次 2 / T2.3：视频保留选择器缩略图并可进入原生播放。
test('videos keep their picker thumbnail and can be previewed in the editor', async () => {
  const previews = [];
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => ({ asset: { media_id: 'v1', kind: 'video' } }),
  }, { previewMedia: options => previews.push(options) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/v.mp4', fileType: 'video', size: 1024, thumbTempFilePath: '/tmp/v.jpg' }]);
  assert.equal(page.data.noteMedia[0].thumb_path, '/tmp/v.jpg', '视频缩略图作为封面');
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  assert.equal(previews.length, 0, '不再进入缺少返回入口的系统预览');
  assert.equal(page.data.noteVideoPreview.src, '/tmp/v.mp4');
});

test('the media list exposes fallbacks, retries and video playback wiring', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(wxml, /binderror="noteMediaLoadError"/);
  assert.match(wxml, /'retryNoteMediaPreview'/);
  assert.match(wxml, /bindtap="openNoteVideo"/);
  assert.match(wxml, /poster="\{\{item\.thumb_path \|\| ''\}\}"/);
  assert.match(wxml, /class="attachment-placeholder"/);
});

// 批次 2 复评回归：跨后台恢复、提示保留、身份守卫、单项重试、结构化草稿、视频闭环。
test('thumbnail hydration interrupted by background resumes on return', async () => {
  const downloads = [];
  let resolveDownload;
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', media: [{ media_id: 'img1', kind: 'image' }] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [note], versions: [] }),
    downloadProjectNoteMedia: (projectID, id) => { downloads.push(id); if (downloads.length === 1) return new Promise(resolve => { resolveDownload = resolve; }); return Promise.resolve('/tmp/' + id); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1'; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  page.onHide();
  resolveDownload('/tmp/img1');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteMedia[0].preview_loading, false, '中断后不得永久加载中');
  await page.onShow();
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(downloads, ['img1', 'img1'], '回前台后重新补下载');
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/img1');
});

test('picker cancellation feedback survives the access recheck', async () => {
  const pickers = [];
  const page = pageHarness('projectnotes', { getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [], versions: [] }) }, { chooseMedia: options => pickers.push(options) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'p' } });
  page.chooseNoteMedia();
  pickers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.match(page.data.notice, /已取消/);
  await page.onShow();
  assert.match(page.data.notice, /已取消/, '重验不得清掉取消提示');
});

test('a late picker failure from an old account cannot rewrite the current message', () => {
  const pickers = [];
  let token = 'session-token';
  const page = pageHarness('projectnotes', {}, {
    getStorageSync: key => key === 'token' ? token : '',
    chooseMedia: options => pickers.push(options),
  });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, error: '新账号错误', notice: '' });
  page.chooseNoteMedia();
  token = 'session-two';
  pickers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.equal(page.data.error, '新账号错误', '旧回调不得改写新账号错误');
  assert.doesNotMatch(page.data.notice || '', /已取消/);
});

test('single-item retry only downloads the requested media', async () => {
  const downloads = [];
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (projectID, id) => { downloads.push(id); return '/tmp/' + id; } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'a', kind: 'image' }, { media_id: 'b', kind: 'image' }] });
  page.retryNoteMediaPreview({ currentTarget: { dataset: { id: 'a' } } });
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(downloads, ['a'], '只重试目标素材');
});

test('structured drafts hydrate their media thumbnails too', async () => {
  const downloads = [];
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'article_v2', media: [{ media_id: 'img1', kind: 'image' }] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (projectID, id) => { downloads.push(id); return '/tmp/' + id; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(downloads, ['img1'], '结构化草稿也要补缩略图');
  assert.equal(page.data.bodyReadOnly, true);
});

test('a failed video preview falls back to a retryable placeholder', () => {
  const page = pageHarness('projectnotes', {}, { previewMedia: options => options.fail() });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'v1', kind: 'video', local_path: '/tmp/v.mp4' }] });
  page.openNoteVideo({ currentTarget: { dataset: { id: 'v1' } } });
  page.noteVideoPreviewError({ currentTarget: { dataset: { id: 'v1', src: '/tmp/v.mp4', generation: page.data.noteVideoPreview.generation } } });
  assert.equal(page.data.noteMedia[0].local_path, '', '失败后回到占位');
  assert.match(page.data.noteMedia[0].preview_error, /视频加载失败/);
});

test('a retried video upload keeps its picker thumbnail', async () => {
  let attempt = 0;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => { attempt += 1; if (attempt === 1) throw new Error('私有素材上传失败'); return { asset: { media_id: 'v1', kind: 'video' } }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/v.mp4', fileType: 'video', size: 1024, thumbTempFilePath: '/tmp/v.jpg' }]);
  assert.equal(page.data.mediaUploadFailures.length, 1);
  assert.equal(page.data.mediaUploadFailures[0].thumbTempFilePath, '/tmp/v.jpg', '失败队列保留封面元数据');
  await page.retryNoteMediaFailures();
  assert.equal(page.data.noteMedia.length, 1);
  assert.equal(page.data.noteMedia[0].thumb_path, '/tmp/v.jpg', '重试成功仍带封面');
});

// 批次 2 复评回归：ID-only 类型恢复、反馈身份、恢复调度、批量/单项交叠。
test('id-only draft media infer their kind from the downloaded file', async () => {
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (projectID, id) => id === 'img2' ? '/tmp/img2.jpg' : '/tmp/vid1.mp4' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'img2', kind: 'private' }, { media_id: 'vid1', kind: 'private' }] });
  await page.hydrateNoteMedia(1, 'p');
  assert.equal(page.data.noteMedia[0].kind, 'image');
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/img2.jpg');
  assert.equal(page.data.noteMedia[1].kind, 'video');
  assert.equal(page.data.noteMedia[1].local_path, '/tmp/vid1.mp4');
});

test('deferred picker feedback is discarded once the account changes', () => {
  const pickers = [];
  let token = 'session-token';
  const page = pageHarness('projectnotes', {}, { getStorageSync: key => key === 'token' ? token : '', chooseMedia: options => pickers.push(options) });
  page._visible = true; page._token = token; page._epoch = 1; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'p' } });
  page.chooseNoteMedia();
  pickers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  assert.match(page.data.notice, /已取消/);
  token = 'session-two'; page._token = 'session-two';
  page.setData({ notice: '', error: '新账号错误' });
  page.flushPickerFeedback();
  assert.equal(page.data.notice, '', '旧账号反馈不得回填');
  assert.equal(page.data.error, '新账号错误');
});

test('a recheck while a download is still in flight schedules a later resume', async () => {
  const downloads = [];
  const resolvers = [];
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', media: [{ media_id: 'img1', kind: 'image' }] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [note], versions: [] }),
    downloadProjectNoteMedia: (projectID, id) => { downloads.push(id); return new Promise(resolve => resolvers.push(resolve)); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1'; page._loaded = true;
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  page.onHide();
  await page.onShow();
  assert.equal(downloads.length, 1, '旧下载在途时不得并发发起新下载');
  resolvers[0]('/tmp/img1');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(downloads.length, 2, '旧下载收尾后自动恢复一次');
  resolvers[1]('/tmp/img1');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/img1');
});

test('a retry during a batch hydration never downloads the same item twice', async () => {
  const downloads = [];
  const resolvers = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: (projectID, id) => { downloads.push(id); return new Promise(resolve => resolvers.push({ id, resolve })); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'a', kind: 'image' }, { media_id: 'b', kind: 'image' }] });
  const batch = page.hydrateNoteMedia(1, 'p');
  assert.deepEqual(downloads, ['a'], '批量串行，先下载第一项');
  page.retryNoteMediaPreview({ currentTarget: { dataset: { id: 'b' } } });
  assert.deepEqual(downloads, ['a', 'b'], '等待期间单项重试可先下载第二项');
  resolvers[0].resolve('/tmp/a');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(downloads, ['a', 'b'], '批量循环不得重复下载已占用的项');
  resolvers[1].resolve('/tmp/b');
  await batch;
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(downloads, ['a', 'b']);
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/a');
  assert.equal(page.data.noteMedia[1].local_path, '/tmp/b');
});

// 批次 2 三评回归：封面保持、媒体鉴权终态、草稿实例绑定。
test('hydration never rewrites the loaded cover or dirties the form', async () => {
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: 'cover', media_ids: ['other', 'cover'] };
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (projectID, id) => '/tmp/' + id + '.jpg' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteMedia[0].kind, 'image', 'private 项恢复为图片');
  assert.equal(page.noteDraft().cover_media_id, 'cover', '原封面不得被第一张图片替换');
  assert.equal(page.hasUnsavedChanges(), false, '补图不得污染 dirty state');
});

test('a media auth failure during hydration hides the draft and stops', async () => {
  const calls = [];
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '私密正文', body_format: 'plain', cover_media_id: 'cover', media_ids: ['cover', 'other'] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (projectID, id) => { calls.push(id); throw Object.assign(new Error('仅受邀账号可访问'), { statusCode: 403 }); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.deepEqual(calls, ['cover'], '鉴权终态后停止后续下载');
  assertCreatorGate(page, 403);
  assert.equal(page.data.noteBody, '私密正文', '正文仅在门禁后保留');
});

test('a stale media auth failure cannot clear the new identity state', async () => {
  let rejectDownload;
  const note = { note_id: 'n1', revision: 1, title: '标题', body: 'A 正文', body_format: 'plain', cover_media_id: 'cover', media_ids: ['cover'] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: () => new Promise((resolve, reject) => { rejectDownload = reject; }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  page.onHide();
  page._token = 'session-two';
  page.setData({ noteBody: 'B 正文', projectLoadFailed: false });
  rejectDownload(Object.assign(new Error('仅受邀账号可访问'), { statusCode: 403 }));
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteBody, 'B 正文', '旧身份迟到 403 不得清空新状态');
  assert.equal(page.data.projectLoadFailed, false);
});

test('hydration write-back is bound to the draft instance that started it', async () => {
  const resolvers = [];
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: 'cover', media_ids: ['cover'] };
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: () => new Promise(resolve => resolvers.push(resolve)) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  const oldInstance = page.currentDraftInstanceID();
  page._newNote = true;
  page.ensureDraftInstance(true);
  assert.notEqual(page.currentDraftInstanceID(), oldInstance);
  resolvers[0]('/tmp/cover.jpg');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteMedia[0].local_path || '', '', '旧草稿实例的下载不得写入新草稿');
});

// 批次 2 四评：已保存但无封面的草稿，补缩略图不得推导出封面或弄脏表单。
test('a saved draft without a cover keeps the empty cover after hydration', async () => {
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: '', media_ids: ['img20001'] };
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (projectID, id) => '/tmp/' + id + '.jpg' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.equal(page.data.noteMedia[0].kind, 'image', '类型恢复仍生效');
  assert.equal(page.noteDraft().cover_media_id, '', '无封面草稿不得因补图产生封面');
  assert.equal(page.hasUnsavedChanges(), false, '补图不得弄脏表单');
});

// 已保存无封面草稿：用户新增图片后才默认取封面。
test('adding a new image to a coverless draft sets a default cover', async () => {
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: '', media_ids: [] };
  const page = pageHarness('projectnotes', { uploadProjectNoteMedia: async () => ({ asset: { media_id: 'newimg01', kind: 'image' } }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ note, selectedProject: { project_id: 'p' }, noteMedia: [] });
  page.rememberLoadedForms();
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image', size: 1024 }]);
  assert.equal(page.noteDraft().cover_media_id, 'newimg01', '用户新增图片成为默认封面');
  assert.equal(page.hasUnsavedChanges(), true);
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'newimg01' } } });
  assert.equal(page.noteDraft().cover_media_id, '', '删除新增图片后封面回到空');
});

// 批次 2 五评：删除非封面素材不得改变封面意图。
test('removing a non-cover item keeps the coverless draft coverless', async () => {
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: '', media_ids: ['oldimg01', 'vid20001'] };
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async (projectID, id) => '/tmp/' + id + '.jpg' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [note], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'vid20001' } } });
  assert.equal(page.noteDraft().cover_media_id, '', '删除视频不得让旧图片变成封面');
});

test('removing a non-cover item keeps the user chosen default cover', async () => {
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: '', media_ids: ['oldimg01', 'vid20001'] };
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: async () => ({ asset: { media_id: 'newimg01', kind: 'image' } }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ note, selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'oldimg01', kind: 'image' }, { media_id: 'vid20001', kind: 'video' }] });
  page.rememberLoadedForms();
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/new.jpg', fileType: 'image', size: 1024 }]);
  assert.equal(page.noteDraft().cover_media_id, 'newimg01');
  page.removeNoteMedia({ currentTarget: { dataset: { id: 'vid20001' } } });
  assert.equal(page.noteDraft().cover_media_id, 'newimg01', '删除无关视频不得覆盖新增封面');
});

// 批次 4 / T4.1+T4.2：就地面板、光标插入、8000 字截断、busy 排队、身份隔离。
test('the AI panel inserts at the tracked cursor without navigating', async () => {
  const page = pageHarness('projectnotes', {}, {
    navigateTo: () => { throw new Error('不得跳页'); },
    aiStream: { startAIStream: () => ({ abort() {} }) },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: 'abcdef' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: 'XY' });
  page._noteCursor = 3;
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, 'abcXYdef', '按光标插入而不是只追加');
});

test('AI insertion truncates at 8000 characters and keeps the original text', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  const existing = 'a'.repeat(7990);
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: existing });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: 'b'.repeat(50) });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody.length, 8000);
  assert.ok(page.data.noteBody.startsWith(existing), '原文不得被破坏');
  assert.match(page.data.aiPanelNotice, /剩余 42 字/, '剩余内容可复制');
});

test('AI insertion waits for the page to become idle instead of dropping the result', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '排队结果', busy: true });
  const pending = page.insertNoteAI();
  page.setData({ busy: false });
  await pending;
  assert.equal(page.data.noteBody, '原文\n\n排队结果', '保存结束后必须插入，不得丢弃');
});

test('AI insertion after an identity change is refused', async () => {
  let token = 'session-token';
  const page = pageHarness('projectnotes', {}, {
    getStorageSync: key => key === 'token' ? token : '',
    aiStream: { startAIStream: () => ({ abort() {} }) },
  });
  page._visible = true; page._token = token; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '旧账号结果' });
  token = 'session-two'; page._token = 'session-two';
  await page.insertNoteAI();
  assert.doesNotMatch(page.data.noteBody, /旧账号结果/);
});

// Phase B P2 回归：去设置动作、private 单项重试、失败诊断字段、提示优先级。
test('a permission denial offers the settings action and clears it after success', async () => {
  const pickers = [];
  const page = pageHarness('projectnotes', {}, { chooseMedia: options => pickers.push(options), openSetting: () => {} });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  page.chooseNoteMedia();
  pickers[0].fail({ errMsg: 'chooseMedia:fail auth deny' });
  assert.equal(page.data.mediaPermissionDenied, true);
  page.chooseNoteMedia();
  pickers[1].success({ tempFiles: [] });
  assert.equal(page.data.mediaPermissionDenied, false);
});

test('failed uploads keep structured diagnostics for troubleshooting', async () => {
  const page = pageHarness('projectnotes', { uploadProjectNoteMedia: async () => { throw Object.assign(new Error('网络异常：timeout'), { networkError: true, errMsg: 'uploadFile:fail timeout' }); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' } });
  await page.uploadNoteMedia([{ tempFilePath: '/tmp/a.jpg', fileType: 'image', size: 1024 }]);
  const failure = page.data.mediaUploadFailures[0];
  assert.equal(failure.networkError, true);
  assert.equal(failure.errMsg, 'uploadFile:fail timeout');
  assert.match(failure.message, /网络异常/);
});

test('a recheck network error outranks a deferred cancel notice', async () => {
  const pickers = [];
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => { throw new Error('网络异常'); },
  }, { chooseMedia: options => pickers.push(options) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'p' } });
  page.chooseNoteMedia();
  pickers[0].fail({ errMsg: 'chooseMedia:fail cancel' });
  await page.onShow();
  assert.match(page.data.notice, /重验失败/, '重验失败的提示优先，不被取消提示覆盖');
  assert.doesNotMatch(page.data.notice, /已取消/);
});

// 批次 3-4 复评 P1：面板隐私、旧流回调、可编辑结果、结构签名。
test('clearing protected state closes the AI panel and its result', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '私密结果' });
  page.clearProtected();
  assert.equal(page.data.aiPanelOpen, false);
  assert.equal(page.data.aiPanelText, '');
});

test('a stream from a closed panel cannot write into a new draft', async () => {
  let options;
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: value => { options = value; return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.startNoteAI();
  page.closeNoteAI();
  page.setData({ noteBody: '新草稿正文' });
  options.onDone('旧账号结果');
  assert.doesNotMatch(page.data.noteBody, /旧账号结果/, '关闭面板后旧回调必须失效');
});

test('the AI result is editable before insertion', async () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(wxml, /value="\{\{aiPanelText\}\}" bindinput="setNoteAIText"/, '结果区必须可编辑');
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '生成内容' });
  page.setNoteAIText({ detail: { value: '手工改写后的内容' } });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, '原文\n\n手工改写后的内容');
});

test('revision or media changes invalidate the AI panel adoption', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '结果' });
  page.setData({ note: { note_id: 'n', revision: 4 } });
  await page.insertNoteAI();
  assert.doesNotMatch(page.data.noteBody, /结果/);
});

test('inserting the same AI result twice does not duplicate text', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '结果' });
  await page.insertNoteAI();
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, '原文\n\n结果');
});

// 批次 3-4 复评 P2：光标离焦位置、申请加载归属释放。
test('blur captures the cursor position used by the next insertion', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: 'abcdef' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: 'XY' });
  page.onNoteBodyBlur({ detail: { cursor: 3 } });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, 'abcXYdef', '离焦光标位置必须生效');
});

test('a background join-request load releases its loading lock', async () => {
  let resolveList;
  const page = pageHarness('projectnotes', {
    listProjectJoinRequests: () => new Promise(resolve => { resolveList = resolve; }),
    listProjectInvitations: async () => ({ items: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, requestsLoading: false });
  const pending = page.loadJoinRequests();
  page.onHide();
  resolveList({ items: [] });
  await pending;
  assert.equal(page.data.requestsLoading, false, '后台返回后必须释放 requestsLoading');
});

// T3.1：本地文件可读时复用，失效时单项重下。
test('a still-readable local file is reused while a stale one is re-downloaded', async () => {
  const downloads = [];
  const note = { note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain', cover_media_id: '', media_ids: ['okfile01', 'stale001'] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (projectID, id) => { downloads.push(id); return '/tmp/' + id; },
  }, {
    getFileSystemManager: () => ({ accessSync(path) { if (String(path).includes('stale')) throw new Error('not found'); } }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._selectedNoteID = 'n1';
  page.setData({ selectedProject: { project_id: 'p' }, noteMedia: [{ media_id: 'okfile01', kind: 'image', local_path: '/tmp/okfile01.jpg' }, { media_id: 'stale001', kind: 'image', local_path: '/tmp/stale001.jpg' }] });
  await page.hydrateNoteMedia(1, 'p');
  assert.deepEqual(downloads, ['stale001'], '仅重下失效文件');
  assert.equal(page.data.noteMedia[1].local_path, '/tmp/stale001');
});

// 批次 3-4 复评：守卫锁定清面板、排队去重、连续插入光标推进。
test('the profile guard lock clears the AI panel and blocks copying', () => {
  const clipboard = [];
  const page = pageHarness('projectnotes', {}, { setClipboardData: options => clipboard.push(options.data), aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '私密结果' });
  page.onHide();
  assert.equal(page.data.aiPanelOpen, false, '守卫锁定/后台返回必须关闭面板');
  assert.equal(page.data.aiPanelText, '', '私密结果必须清空');
  page.copyNoteAI();
  assert.equal(clipboard.length, 0, '失效后不得复制旧结果');
});

test('queued insertion dedups and uses the edited result', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '旧编辑', busy: true });
  const first = page.insertNoteAI();
  const second = page.insertNoteAI();
  page.setData({ aiPanelText: '新编辑', busy: false });
  await Promise.all([first, second]);
  assert.equal(page.data.noteBody, '原文\n\n新编辑', '队列去重且采用等待后的最新结果');
});

test('sequential appends account for the separator when advancing the cursor', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: 'AB' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '1234' });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, 'AB\n\n1234');
  page.setData({ aiPanelText: 'XY' });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, 'AB\n\n1234\n\nXY', '第二次追加必须接在末尾而不是插进上次结果');
});

// 批次 3-4 三评：流式期间禁插、关闭后守卫锁定清空内存结果。
test('a streaming result cannot be inserted as a partial', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '半截', aiPanelStreaming: true });
  await page.insertNoteAI();
  assert.equal(page.data.noteBody, '原文', '流式中的半截结果不得插入');
});

test('a manually closed panel is still wiped when the guard locks later', () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '私密结果' });
  page.closeNoteAI();
  page.onHide();
  assert.equal(page.data.aiPanelText, '', '守卫锁定时必须清空内存中的私密结果');
});

// D21/D22：同 media_id 跨草稿实例不互相阻塞；迟到鉴权错误收尾加载态。
test('the same media id downloads independently for a new draft instance', async () => {
  const downloads = [];
  const resolvers = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: (projectID, id) => { downloads.push(id); return new Promise(resolve => resolvers.push(resolve)); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 1 }, noteMedia: [{ media_id: 'shared01', kind: 'image' }] });
  page.ensureDraftInstance();
  const first = page.hydrateNoteMedia(1, 'p');
  assert.equal(downloads.length, 1);
  page.ensureDraftInstance(true);
  const second = page.hydrateNoteMedia(1, 'p');
  assert.equal(downloads.length, 2, '新草稿实例必须发起自己的下载');
  resolvers[0]('/tmp/shared01');
  resolvers[1]('/tmp/shared01');
  await Promise.all([first, second]);
});

test('a late media auth error still clears the loading state', async () => {
  let rejectDownload;
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: () => new Promise((resolve, reject) => { rejectDownload = reject; }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n', revision: 1 }, noteMedia: [{ media_id: 'img40001', kind: 'image' }] });
  page.ensureDraftInstance();
  const pending = page.hydrateNoteMedia(1, 'p');
  page.onHide();
  rejectDownload(Object.assign(new Error('仅受邀账号可访问'), { statusCode: 403 }));
  await pending;
  assert.equal(page.data.noteMedia[0].preview_loading, false, '迟到鉴权错误也必须收尾加载态');
});

// D49/D53：面板 Prompt 复用统一构建函数；结构字段变化全部拒绝；后台旧请求失败不写错误。
test('the AI panel prompt reuses the shared builder with the note title', async () => {
  const { ANTI_FABRICATION_CLAUSE } = require(path.join(root, 'utils/writing-policy.js'));
  let captured;
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: options => { captured = options; return { abort() {} }; } } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteTitle: '主题A', noteBody: '已知事实' });
  page.openNoteAIWriting();
  page.startNoteAI();
  const prompt = captured.messages[0].content;
  assert.match(prompt, /主题：主题A/, '必须保留标题主题');
  assert.ok(prompt.includes(ANTI_FABRICATION_CLAUSE), '必须复用共享防臆造条款');
});

test('every forbidden structure change blocks AI adoption', async () => {
  for (const change of ['note_id', 'revision', 'format', 'cover', 'media']) {
    const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
    page._visible = true; page._token = 'session-token'; page._epoch = 1;
    page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3, body_format: 'plain', cover_media_id: 'c1' }, noteBody: '原文', noteMedia: [{ media_id: 'c1', kind: 'image' }, { media_id: 'c2', kind: 'image' }] });
    page.openNoteAIWriting();
    page.setData({ aiPanelText: 'AI 结果' });
    if (change === 'note_id') page.setData({ note: { note_id: 'n2', revision: 3, body_format: 'plain', cover_media_id: 'c1' } });
    if (change === 'revision') page.setData({ note: { note_id: 'n', revision: 4, body_format: 'plain', cover_media_id: 'c1' } });
    if (change === 'format') page.setData({ note: { note_id: 'n', revision: 3, body_format: 'article_v2', cover_media_id: 'c1' } });
    if (change === 'cover') page.setData({ note: { note_id: 'n', revision: 3, body_format: 'plain', cover_media_id: 'c2' } });
    if (change === 'media') page.setData({ noteMedia: [{ media_id: 'c1', kind: 'image' }, { media_id: 'm2', kind: 'image' }] });
    await page.insertNoteAI();
    assert.doesNotMatch(page.data.noteBody, /AI 结果/, `${change} 变化必须拒绝采纳`);
  }
});

test('a backgrounded join-request failure never writes a stale error', async () => {
  let rejectList;
  const page = pageHarness('projectnotes', {
    listProjectJoinRequests: () => new Promise((resolve, reject) => { rejectList = reject; }),
    listProjectInvitations: async () => ({ items: [] }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p' }, requestsLoading: false, error: '' });
  const pending = page.loadJoinRequests();
  page.onHide();
  rejectList(new Error('后台失败'));
  await pending;
  assert.equal(page.data.error, '', '后台旧请求失败不得写入错误');
  assert.equal(page.data.requestsLoading, false);
});

// D1：后台完成的上传素材持久化，重启（新页面实例）后仍能补回。
test('pending media survives a restart for the same owner', async () => {
  const storage = { token: 'session-token' };
  const wxStubs = {
    getStorageSync: key => key === 'token' ? 'session-token' : storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; },
  };
  const first = pageHarness('projectnotes', {}, wxStubs);
  first._visible = true; first._token = 'session-token'; first._epoch = 1;
  first.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n1', revision: 1 } });
  const owner = first.mediaFailureOwnerKey();
  first.stashPendingMedia(owner, [{ file: { tempFilePath: '/tmp/a.jpg' }, asset: { media_id: 'm9001', kind: 'image' } }]);
  assert.ok(storage.project_note_pending_media_v1, '挂起素材必须持久化');

  const second = pageHarness('projectnotes', {}, wxStubs);
  second._visible = true; second._token = 'session-token'; second._epoch = 1;
  second._selectedNoteID = 'n1';
  second.applyProjectDetail({ project: { project_id: 'p' }, notes: [{ note_id: 'n1', revision: 1, title: '标题', body: '正文', body_format: 'plain' }], versions: [] }, '', null, null, 'editor');
  await new Promise(resolve => setTimeout(resolve, 10));
  assert.ok(second.data.noteMedia.some(item => item.media_id === 'm9001'), '重启后补回挂起素材');
});

// D44/D53：真实守卫包装器锁定清面板；排队等待有超时。
test('the real profile-access wrapper lock clears the AI panel', () => {
  global.wx = { getStorageSync: () => '', hideShareMenu() {} };
  const wrapper = require(path.join(root, 'utils/profile-access.js'));
  const base = {
    route: 'pages/projectnotes/projectnotes',
    data: { aiPanelOpen: true, aiPanelText: '私密结果', aiPanelPrompt: 'p', aiPanelStreaming: false, aiPanelError: '', aiPanelNotice: '' },
    setData(values, done) { Object.assign(this.data, values); if (done) done.call(this); },
    onHide() { this.data.aiPanelOpen = false; this.data.aiPanelText = ''; },
    onShow() {},
    onLoad() {},
    onReady() {},
  };
  base.__accessActive = true;
  const wrapped = wrapper.wrapProfileAccess(base);
  wrapped.onProfileAccessBlocked();
  assert.equal(wrapped.data.aiPanelOpen, false, '真实守卫锁定必须关闭面板');
  assert.equal(wrapped.data.aiPanelText, '', '真实守卫锁定必须清空私密结果');
  delete global.wx;
});

test('the AI insertion queue times out instead of waiting forever', async () => {
  const page = pageHarness('projectnotes', {}, { aiStream: { startAIStream: () => ({ abort() {} }) } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ selectedProject: { project_id: 'p', name: '张宅' }, note: { note_id: 'n', revision: 3 }, noteBody: '原文' });
  page.openNoteAIWriting();
  page.setData({ aiPanelText: '排队结果', busy: true });
  page._aiIdleTimeoutMs = 200;
  const started = Date.now();
  await page.insertNoteAI();
  assert.ok(Date.now() - started >= 180, '必须等待到超时');
  assert.equal(page.data.noteBody, '原文', '超时后不得插入');
});

test('pending media survives normal unload and a fresh onLoad onShow for the same account', async () => {
  const storage = { token: 'session-token', userInfo: { id: 101 } };
  const wxStubs = { getStorageSync: key => storage[key], setStorageSync: (key, value) => { storage[key] = value; }, removeStorageSync: key => { delete storage[key]; } };
  const first = pageHarness('projectnotes', {}, wxStubs);
  first._token = 'session-token'; first._visible = true; first._epoch = 1;
  first.setData({ selectedProject: { project_id: 'p' }, note: { note_id: 'n1', revision: 1 } });
  first.stashPendingMedia(first.mediaFailureOwnerKey(), [{ file: { tempFilePath: '/tmp/p.jpg' }, asset: { media_id: 'pending-image', kind: 'image' } }]);
  first.onUnload();
  assert.ok(storage.project_note_pending_media_v1, 'unload must retain account-scoped recovery records');
  const second = pageHarness('projectnotes', { listProjectNoteProjects: async () => ({ items: [] }), workbenchContext: async () => ({ owners: ['designer-101'] }) }, wxStubs);
  second.onLoad({}); await second.onShow();
  second._selectedNoteID = 'n1';
  second.applyProjectDetail({ project: { project_id: 'p' }, notes: [{ note_id: 'n1', revision: 1, title: '方案', body: '保留正文', body_format: 'plain' }], versions: [] }, '', null, null, 'editor');
  assert.ok(second.data.noteMedia.some(item => item.media_id === 'pending-image'));
  storage.userInfo = { id: 102 };
  const third = pageHarness('projectnotes', {}, wxStubs);
  third._selectedNoteID = 'n1';
  third.applyProjectDetail({ project: { project_id: 'p' }, notes: [{ note_id: 'n1', revision: 1, title: '方案', body: '正文', body_format: 'plain' }], versions: [] }, '', null, null, 'editor');
  assert.equal(third.data.noteMedia.some(item => item.media_id === 'pending-image'), false);
});


test('invited member opens a frozen directory without designer management and cannot share it', async () => {
  let managementCalls = 0;
  const page = pageHarness('projectnoteview', {
    directory: async () => ({ project: { project_id: 'p', name: '成员项目' }, versions: [{ version_id: 'v', title: '固定方案' }] }),
    version: async () => ({ project: { project_id: 'p' }, version: { version_id: 'v', body: '固定正文', body_format: 'plain', media: [] } }),
    getProjectNoteProject: async () => { managementCalls++; throw new Error('must not request management'); },
  });
  page.onLoad({ project_id: 'p' }); await page.onShow();
  assert.equal(page.data.memberDirectory.versions[0].version_id, 'v');
  await page.openMemberVersion({ currentTarget: { dataset: { id: 'v' } } });
  assert.equal(page.data.view.version.body, '固定正文');
  assert.equal(page.data.shareReady, false); assert.equal(managementCalls, 0);
  await page.backToMemberDirectory(); assert.equal(page.data.view, null);
  assert.equal(page.data.memberDirectory.project.name, '成员项目');
});

test('project creation selects only a returned customer and retains paging and older-share scope', async () => {
  const queries = [], created = [];
  const page = pageHarness('projectnotes', {
    projectCustomers: async query => { queries.push(query); return { items: [{ customer_ref: 'u:202', nickname: '张女士' }], next_cursor: 'customer-next', as_of: '2026-11-13T12:00:00Z', share_window: { truncated: true, next_cursor: 'older-shares' } }; },
    createProjectNoteProject: async input => { created.push(input); return { project_id: 'p1', ...input }; },
  });
  page._token = 'session-token'; page._visible = true; page._epoch = 1;
  page.setData({ ownerID: 'designer-101', owners: ['designer-101'], loading: false });
  page.openProjectCreation(); await startGalleryNote(page);
  page.setProjectName({ detail: { value: '张宅' } });
  await page.openProjectCustomers(); await page.loadMoreProjectCustomers();
  assert.equal(queries[1].cursor, 'customer-next'); assert.equal(queries[1].as_of, '2026-11-13T12:00:00Z');
  await page.loadOlderProjectCustomers(); assert.equal(queries[2].share_cursor, 'older-shares'); assert.equal(queries[2].cursor, '');
  page.selectProjectCustomer({ currentTarget: { dataset: { ref: 'u:999' } } }); assert.equal(page.data.customerRef, '');
  page.selectProjectCustomer({ currentTarget: { dataset: { ref: 'u:202' } } });
  await page.createProjectNoteProject(); page.onUnload();
  assert.equal(created[0].customer_ref, 'u:202'); assert.equal(created[0].owner_id, 'designer-101');
});

test('project detail can bind, replace and unbind an authorized customer after creation', async () => {
  const patches = [];
  const page = pageHarness('projectnotes', {
    updateProjectNoteProject: async (_id, patch) => { patches.push(patch); return { project_id: 'p1', name: '张宅', revision: patch.expected_revision + 1, customer_ref: patch.customer_ref }; },
  });
  page._token = 'session-token'; page._visible = true; page._epoch = 1;
  page.setData({ pageView: 'detail', selectedProject: { project_id: 'p1', name: '张宅', revision: 3, customer_ref: '' }, projectCustomers: [{ customer_ref: 'u:202', nickname: '张女士' }], customerPickerOpen: true });
  await page.selectProjectCustomer({ currentTarget: { dataset: { ref: 'u:202' } } });
  assert.equal(JSON.stringify(patches[0]), JSON.stringify({ customer_ref: 'u:202', expected_revision: 3 }));
  assert.equal(page.data.selectedProject.customer_ref, 'u:202');
  assert.equal(page.data.customerName, '张女士');
  await page.clearProjectCustomer();
  assert.equal(JSON.stringify(patches[1]), JSON.stringify({ customer_ref: '', expected_revision: 4 }));
  assert.equal(page.data.selectedProject.customer_ref, '');
});

test('project note template keeps project creation minimal and editor actions to save or send', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const editorView = template.slice(template.indexOf("<block wx:elif=\"{{pageView === 'editor'"), template.indexOf("<block wx:elif=\"{{pageView === 'version'"));
  const firstNoteName = editorView.slice(editorView.indexOf('class="first-note-name"'), editorView.indexOf('class="layout-title-row"'));
  assert.match(firstNoteName, /项目名称/);
  assert.doesNotMatch(firstNoteName, /选择本人客户|搜索客户昵称|项目地点|建筑面积/);
  // 原编辑器和图文/视频布局各有一套底部栏，每套里新建和已保存状态各只有一个保存动作。
  const legacyDock = editorView.slice(editorView.indexOf('class="editor-dock">'), editorView.indexOf('class="editor-dock layout-dock"'));
  assert.equal((legacyDock.match(/>保存笔记</g) || []).length, 2, '原编辑器新建和已保存状态各保留一个保存动作');
  assert.equal((legacyDock.match(/>发给客户</g) || []).length, 1);
  const layoutDock = editorView.slice(editorView.indexOf('class="editor-dock layout-dock"'));
  assert.equal((layoutDock.match(/>保存笔记</g) || []).length, 2, '图文/视频布局新建和已保存状态各保留一个保存动作');
  assert.equal((layoutDock.match(/>发给客户</g) || []).length, 1);
  assert.doesNotMatch(editorView, /生成方案版本|历史版本|下一步/);
});

test('project note editor follows the approved document canvas and compact attachment strip', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const editorView = template.slice(template.indexOf("<block wx:elif=\"{{pageView === 'editor'"), template.indexOf("<block wx:elif=\"{{pageView === 'version'"));
  assert.match(template, /<navigation-bar[^>]+variant="workbench"/);
  assert.match(editorView, /class="editor-sheet"/);
  assert.doesNotMatch(editorView, /class="card editor-card"/);
  assert.match(editorView, /class="attachment-strip"/);
  assert.match(editorView, /class="attachment-tile/);
  assert.match(editorView, /class="attachment-add"[^>]+bindtap="chooseNoteMedia"/);
  assert.match(editorView, /class="editor-tools"/);
  assert.match(editorView, /<mini-icon name="image"[^>]*\/>\s*<text>\+ 图片\/MP4视频\/文件<\/text>/);
  assert.doesNotMatch(editorView, /MOV|支持.*视频格式/);
  assert.match(editorView, /<mini-icon name="edit"[^>]*\/>\s*<text>AI辅助<\/text>/);
  assert.doesNotMatch(editorView, />笔记标题<|>方案内容<|>方案素材</);
});

test('project note editor keeps reference text density and one native video play control', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const styles = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxss'), 'utf8');
  assert.match(template, /bindfocus="focusNoteBody"[^>]+bindblur="onNoteBodyBlur"/);
  assert.match(template, /wx:if="\{\{noteBodyFocused\}\}" class="field-hint">\{\{noteBody\.length \|\| 0\}\} \/ 8000/);
  assert.match(styles, /\.note-body-input\{[^}]*font-size:32rpx!important/);
  assert.match(styles, /\.attachment-video::after\{display:none\}/);
  assert.match(template, /show-center-play-btn="\{\{true\}\}"/);
});

test('project detail keeps one safe-area new-note action and folds management tools by default', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const detailView = template.slice(template.indexOf("<block wx:elif=\"{{pageView === 'detail'"), template.indexOf("<block wx:elif=\"{{pageView === 'editor'"));
  assert.equal((detailView.match(/bindtap="startNewNote"/g) || []).length, 1);
  assert.match(detailView, /class="detail-dock"/);
  assert.match(detailView, />新建笔记</);
  assert.match(detailView, /bindtap="toggleProjectManagement"/);
  assert.match(detailView, /wx:if="{{projectManagementOpen}}"/);
  assert.match(detailView, /历史版本/);
  assert.match(detailView, /分享资料/);
  assert.match(detailView, /项目成员/);
  assert.match(detailView, /项目记录/);

  const page = pageHarness('projectnotes', {});
  assert.equal(page.data.projectManagementOpen, false);
  page.toggleProjectManagement(); assert.equal(page.data.projectManagementOpen, true);
  page.toggleProjectManagement(); assert.equal(page.data.projectManagementOpen, false);
});

test('project list, detail, create and more sheet follow the approved compact hierarchy', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const listView = template.slice(template.indexOf("<block wx:if=\"{{pageView === 'list'}}\">"), template.indexOf("<block wx:elif=\"{{pageView === 'detail'"));
  const detailView = template.slice(template.indexOf("<block wx:elif=\"{{pageView === 'detail'"), template.indexOf("<block wx:elif=\"{{pageView === 'editor'"));
  assert.match(listView, /class="project-search"/);
  assert.match(listView, /placeholder="搜索名称、地点或风格"/);
  assert.match(listView, /bindtap="openProjectCreation"/);
  assert.doesNotMatch(template, /class="create-dock"/);
  assert.match(detailView, /class="detail-summary-row"/);
  assert.match(detailView, />项目资料</);
  assert.match(detailView, /class="detail-summary-actions"/);
  assert.match(detailView, /已关联客户/);
  assert.match(detailView, /未关联客户/);
  assert.equal((detailView.match(/bindtap="openProjectSettings"/g) || []).length, 2);
  assert.doesNotMatch(detailView, /class="detail-customer-row"/);
  const styles = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxss'), 'utf8');
  assert.match(styles, /\.detail-summary-actions\{[^}]*display:flex[^}]*justify-content:flex-end[^}]*gap:22rpx[^}]*margin-left:auto/);
  assert.match(styles, /\.page \.detail-summary-actions \.detail-link\{[^}]*width:auto!important[^}]*min-width:0[^}]*flex:none[^}]*white-space:nowrap[^}]*margin:0!important/);
  assert.match(detailView, />分享资料</);
  assert.match(detailView, />客户反馈</);
  assert.match(detailView, /class="management-sheet-mask"/);
  assert.match(detailView, />历史版本</);
  assert.match(detailView, />导出方案</);
});

test('project list downloads only six fixed-version covers with two workers', async () => {
  let active = 0, maxActive = 0;
  const downloads = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (projectID, mediaID) => {
      downloads.push([projectID, mediaID]); active += 1; maxActive = Math.max(maxActive, active);
      await new Promise(resolve => setTimeout(resolve, 4));
      active -= 1; return '/tmp/' + mediaID + '.jpg';
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 3;
  page.setData({ pageView: 'list', projects: Array.from({ length: 8 }, (_, index) => ({
    project_id: 'project-' + index, name: '项目 ' + index, search_visible: true,
    preview_media: { media_id: 'cover-' + index, kind: 'image', width: 800, height: 600 },
    preview_media_id: 'cover-' + index, preview_path: '', preview_loading: false, preview_error: '',
  })) });
  await page.hydrateProjectListPreviews(1, 3);
  assert.deepEqual(downloads, Array.from({ length: 6 }, (_, index) => ['project-' + index, 'cover-' + index]));
  assert.equal(maxActive, 2);
  assert.equal(page.data.projects[0].preview_path, '/tmp/cover-0.jpg');
  assert.equal(page.data.projects[5].preview_path, '/tmp/cover-5.jpg');
  assert.equal(page.data.projects[6].preview_path, '');
});

for (const status of [401, 403]) {
  test(`project list cover ${status} gates private state before a slow peer can return`, async () => {
    const downloads = [];
    let deny, finish;
    const page = pageHarness('projectnotes', {
      downloadProjectNoteMedia: (_projectID, mediaID) => {
        downloads.push(mediaID);
        if (mediaID === 'denied') return new Promise((_, reject) => { deny = reject; });
        if (mediaID === 'slow') return new Promise(resolve => { finish = resolve; });
        return Promise.resolve('/tmp/not-requested.jpg');
      },
    });
    page._visible = true; page._loaded = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 1;
    page.setData({ pageView: 'list', projects: ['denied', 'slow', 'queued'].map(id => ({
      project_id: 'project-' + id, name: '私密项目', preview_media_id: id, preview_path: '',
    })) });
    const pending = page.hydrateProjectListPreviews(1, 1);
    deny(Object.assign(new Error('项目访问权限已失效'), { statusCode: status }));
    await new Promise(resolve => setTimeout(resolve, 0));
    assertCreatorGate(page, status);
    assert.equal(page.data.projects.some(item => !!item.preview_path), false);
    finish('/tmp/late-private-cover.jpg');
    await pending;
    assertCreatorGate(page, status);
    assert.equal(page._loaded, true, 'retained state requires a fresh authorization check before resuming');
    assert.equal(page.data.projects.some(item => !!item.preview_path), false, '迟到封面不得恢复私密图片');
    assert.deepEqual(downloads, ['denied', 'slow'], '权限失败后不再下载排队封面');
  });

  test(`project list cover ${status} invalidates an already requested private project detail`, async () => {
    let deny, finish;
    const page = pageHarness('projectnotes', {
      downloadProjectNoteMedia: () => new Promise((_, reject) => { deny = reject; }),
      getProjectNoteProject: () => new Promise(resolve => { finish = resolve; }),
    });
    page._visible = true; page._loaded = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 1;
    page.setData({ pageView: 'list', projects: [{ project_id: 'project-one', name: '私密项目', preview_media_id: 'cover-one' }] });
    const cover = page.hydrateProjectListPreviews(1, 1);
    const detail = page.openProject('project-one', 1);
    deny(Object.assign(new Error('项目访问权限已失效'), { statusCode: status }));
    await cover;
    assertCreatorGate(page, status);
    assert.equal(page.data.selectedProject, null);
    finish({
      project: { project_id: 'project-one', name: '迟到的私密项目', owner_id: 'owner-a' },
      notes: [{ note_id: 'note-one', revision: 1, title: '迟到的笔记', body: '不应恢复的私密正文', body_format: 'plain' }],
    });
    await detail;
    assertCreatorGate(page, status);
    assert.equal(page.data.selectedProject, null, '权限终态后在途详情不得重新打开项目');
    assert.equal(page.data.notes.length, 0);
    assert.equal(page.data.noteBody, '', '权限终态后在途详情不得恢复私密正文');
    assert.equal(page.data.pageView, 'list');
    assert.equal(page._loaded, true, 'retained state cannot resume before fresh authorization');
  });
}

test('a missing project cover does not revoke an otherwise accessible project list', async () => {
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_projectID, mediaID) => {
      if (mediaID === 'missing') throw Object.assign(new Error('私人项目媒体不存在'), { statusCode: 404 });
      return '/tmp/valid-cover.jpg';
    },
  });
  page._visible = true; page._loaded = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 1;
  page.setData({ pageView: 'list', projects: ['missing', 'valid'].map(id => ({ project_id: 'project-' + id, preview_media_id: id, preview_path: '' })) });
  await page.hydrateProjectListPreviews(1, 1);
  assert.equal(page._loaded, true);
  assert.equal(page.data.projects.length, 2);
  assert.equal(page.data.loginRequired, false);
  assert.match(page.data.projects[0].preview_error, /暂时无法显示/);
  assert.equal(page.data.projects[1].preview_path, '/tmp/valid-cover.jpg');
});

test('first onShow hydrates six project covers once with at most two actual downloads', async () => {
  const downloads = [];
  let active = 0, maxActive = 0;
  const page = pageHarness('projectnotes', {
    listProjectNoteProjects: async () => ({ items: Array.from({ length: 6 }, (_, index) => ({
      project_id: 'project-' + index, name: '项目', owner_id: 'owner-a', preview_media: { kind: 'image', media_id: 'cover-' + index },
    })) }),
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a', display_name: '本人' }] }),
    downloadProjectNoteMedia: async (_projectID, mediaID) => {
      downloads.push(mediaID); active++; maxActive = Math.max(maxActive, active);
      await new Promise(resolve => setTimeout(resolve, 4));
      active--; return '/tmp/' + mediaID + '.jpg';
    },
  });
  await page.onShow();
  await page._projectListPreviewPromise;
  assert.equal(maxActive, 2, '首屏加载与恢复流程不能各启动一组下载');
  assert.deepEqual(downloads, Array.from({ length: 6 }, (_, index) => 'cover-' + index));
  assert.equal(page.data.projects.every(item => item.preview_path && !item.preview_loading), true);
});

test('project covers load when the native observer skips a callback or omits its dataset', async () => {
  const downloads = [];
  let report, disconnected = 0;
  const observer = {
    relativeToViewport() { return this; },
    observe(_selector, callback) { report = callback; },
    disconnect() { disconnected++; },
  };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_projectID, id) => { downloads.push(id); return '/tmp/' + id + '.jpg'; },
  }, { createIntersectionObserver: () => observer, createSelectorQuery: () => ({
    selectAll() { return this; },
    fields(_options, callback) {
      callback([{ dataset: { id: 'project-7' }, top: 0, bottom: 100 }]);
      return this;
    },
    exec() {},
  }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 1;
  page.setData({ pageView: 'list', projects: Array.from({ length: 8 }, (_, i) => ({
    project_id: 'project-' + i, preview_media_id: 'cover-' + i,
  })) });
  page.observeProjectListPreviews();
  await new Promise(resolve => setTimeout(resolve, 400));
  await page._projectListPreviewPromise;
  assert.deepEqual(downloads, Array.from({ length: 6 }, (_, i) => 'cover-' + i));
  report({ intersectionRatio: 1 });
  await page._projectListPreviewPromise;
  assert.equal(disconnected, 1);
  assert.equal(downloads.at(-1), 'cover-7');
  assert.equal(downloads.includes('cover-6'), false);
});

test('project list load maps the optional backend preview DTO and starts protected hydration', async () => {
  const downloads = [];
  const page = pageHarness('projectnotes', {
    listProjectNoteProjects: async () => ({ items: [{ project_id: 'project-one', name: '林宅', owner_id: 'owner-a', preview_media: { media_id: 'cover-one', kind: 'image', width: 1200, height: 800 } }] }),
    workbenchContext: async () => ({ owners: ['owner-a'], owner_choices: [{ owner_id: 'owner-a', display_name: '当前账号' }] }),
    downloadProjectNoteMedia: async (projectID, mediaID) => { downloads.push([projectID, mediaID]); return '/tmp/cover-one.jpg'; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  await page.loadProjects(1);
  await page._projectListPreviewPromise;
  assert.deepEqual(downloads, [['project-one', 'cover-one']]);
  assert.equal(page.data.projects[0].preview_media_id, 'cover-one');
  assert.equal(page.data.projects[0].preview_path, '/tmp/cover-one.jpg');
});

test('project list cover callbacks cannot cross actor, list generation or page boundaries', async () => {
  for (const boundary of ['actor', 'generation', 'page']) {
    let actor = 101, finish;
    const page = pageHarness('projectnotes', {
      downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }),
    }, { getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: actor } : '' });
    page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 1;
    page.setData({ pageView: 'list', projects: [{ project_id: 'old-project', preview_media_id: 'old-cover', preview_path: '', preview_loading: false, preview_error: '' }] });
    const pending = page.hydrateProjectListPreviews(1, 1);
    if (boundary === 'actor') actor = 202;
    if (boundary === 'generation') {
      page._projectListGeneration = 2;
      page.setData({ projects: [{ project_id: 'new-project', preview_media_id: 'new-cover', preview_path: '', preview_loading: false, preview_error: '' }] });
    }
    if (boundary === 'page') page.setData({ pageView: 'detail', selectedProject: { project_id: 'other-project' } });
    finish('/tmp/stale.jpg'); await pending;
    assert.equal(page.data.projects[0].preview_path, '', boundary + ' boundary accepted stale cover');
  }
});

test('project list keeps a failed real cover as a single-row placeholder', async () => {
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: async () => { throw new Error('下载失败'); } });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectListGeneration = 1;
  page.setData({ pageView: 'list', projects: [{ project_id: 'project-one', preview_media_id: 'cover-one', preview_path: '', preview_loading: false, preview_error: '' }] });
  await page.hydrateProjectListPreviews(1, 1);
  assert.equal(page.data.projects[0].preview_path, '');
  assert.match(page.data.projects[0].preview_error, /暂时无法显示/);
});

test('project list cover markup renders only downloaded protected images', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const listView = template.slice(template.indexOf("<block wx:if=\"{{pageView === 'list'}}\">"), template.indexOf("<block wx:elif=\"{{pageView === 'detail'"));
  assert.match(listView, /<image wx:if="\{\{item\.preview_path\}\}"[^>]+mode="aspectFill"[^>]+binderror="projectListPreviewLoadError"/);
  assert.match(listView, /data-project-id="\{\{item\.project_id\}\}"/);
  assert.match(listView, /data-media-id="\{\{item\.preview_media_id\}\}"/);
  assert.match(listView, /<mini-icon wx:else name="file"/);
});

test('project detail downloads only six real image thumbnails with two workers', async () => {
  let active = 0, maxActive = 0;
  const downloads = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_projectID, mediaID) => {
      downloads.push(mediaID); active += 1; maxActive = Math.max(maxActive, active);
      await new Promise(resolve => setTimeout(resolve, 4));
      active -= 1; return '/tmp/' + mediaID + '.jpg';
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectRequest = 3;
  const notes = Array.from({ length: 8 }, (_, index) => ({
    note_id: 'note-' + index, revision: 1, title: '笔记 ' + index, body: '正文', body_format: 'plain',
    cover_media_id: index === 0 ? 'cover-0' : '',
    media: index === 7
      ? [{ media_id: 'video-7', kind: 'video' }]
      : [{ media_id: 'image-' + index, kind: 'image' }, ...(index === 0 ? [{ media_id: 'cover-0', kind: 'image' }] : [])],
  }));
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '林宅' }, notes, versions: [] }, '', null, null, 'detail');
  await page._noteRowPreviewPromise;
  assert.deepEqual(downloads, ['cover-0', 'image-1', 'image-2', 'image-3', 'image-4', 'image-5']);
  assert.equal(maxActive, 2);
  assert.equal(page.data.notes[0].preview_path, '/tmp/cover-0.jpg');
  assert.equal(page.data.notes[6].preview_path, '');
  assert.equal(page.data.notes[7].preview_media_id, '', 'video must not be fabricated as an image thumbnail');
});

test('project detail thumbnail response cannot cross an actor change with the same token', async () => {
  let actor = 101, finish;
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }),
  }, { getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: actor } : '' });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectRequest = 1;
  page.setData({ pageView: 'detail', selectedProject: { project_id: 'project-one' }, notes: [{ note_id: 'old', preview_media_id: 'old-image', preview_path: '', preview_loading: false }] });
  const pending = page.hydrateNoteRowPreviews(1, 1, 'project-one');
  actor = 202;
  finish('/tmp/old-image.jpg'); await pending;
  assert.equal(page.data.notes[0].note_id, 'old');
  assert.equal(page.data.notes[0].preview_path, '');
});

test('project detail thumbnail response cannot cross a project request boundary', async () => {
  let finish;
  const page = pageHarness('projectnotes', { downloadProjectNoteMedia: () => new Promise(resolve => { finish = resolve; }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectRequest = 1;
  page.setData({ pageView: 'detail', selectedProject: { project_id: 'project-one' }, notes: [{ note_id: 'old', preview_media_id: 'old-image', preview_path: '', preview_loading: false }] });
  const pending = page.hydrateNoteRowPreviews(1, 1, 'project-one');
  page._projectRequest = 2;
  page.setData({ selectedProject: { project_id: 'project-two' }, notes: [{ note_id: 'new', preview_media_id: 'new-image', preview_path: '', preview_loading: false }] });
  finish('/tmp/old-image.jpg'); await pending;
  assert.equal(page.data.notes[0].note_id, 'new');
  assert.equal(page.data.notes[0].preview_path, '');
});

test('project detail thumbnail keeps missing media local but closes current authorization failures', async () => {
  for (const statusCode of [404, 403, 401]) {
    const page = pageHarness('projectnotes', {
      downloadProjectNoteMedia: async () => { throw Object.assign(new Error('download failed'), { statusCode }); },
    });
    page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectRequest = 1;
    page.setData({ pageView: 'detail', selectedProject: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', preview_media_id: 'image-one', preview_path: '', preview_loading: false }] });
    await page.hydrateNoteRowPreviews(1, 1, 'project-one');
    if (statusCode === 401 || statusCode === 403) {
      assertCreatorGate(page, statusCode);
      assert.equal(page.data.selectedProject.project_id, 'project-one');
      assert.equal(page.data.notes[0].preview_path, '');
    } else {
      assert.equal(page.data.selectedProject.project_id, 'project-one');
      assert.match(page.data.notes[0].preview_error, /暂时无法显示/);
    }
  }
});

test('project detail thumbnail markup only renders downloaded real images', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /<image wx:if="\{\{item\.preview_path\}\}"[^>]+mode="aspectFill"[^>]+binderror="noteRowPreviewLoadError"/);
  assert.match(template, /data-media-id="\{\{item\.preview_media_id\}\}"/);
  assert.match(template, /data-path="\{\{item\.preview_path\}\}"/);
  assert.match(template, /<mini-icon wx:else name="file"/);
  assert.doesNotMatch(template, /preview_media_id[^\n]+<video/);
});

test('project detail resumes an interrupted thumbnail and replaces an invalid temp file', async () => {
  const downloads = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_projectID, mediaID) => { downloads.push(mediaID); return '/tmp/fresh.jpg'; },
  }, { getFileSystemManager: () => ({ accessSync(file) { if (file === '/tmp/stale.jpg') throw new Error('gone'); } }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 4; page._projectRequest = 2;
  page.setData({ pageView: 'detail', selectedProject: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', preview_media_id: 'image-one', preview_path: '/tmp/stale.jpg', preview_loading: true, preview_error: '' }] });
  await page.resumeNoteRowPreviews();
  assert.deepEqual(downloads, ['image-one']);
  assert.equal(page.data.notes[0].preview_path, '/tmp/fresh.jpg');
  assert.equal(page.data.notes[0].preview_loading, false);
});

test('project detail thumbnail interrupted by background resumes through onShow', async () => {
  const downloads = [];
  let finishFirst;
  const project = { project_id: 'project-one', name: '林宅' };
  const note = { note_id: 'note-one', title: '方案', body: '正文', body_format: 'plain', media: [{ media_id: 'image-one', kind: 'image' }] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project, notes: [note], versions: [] }),
    downloadProjectNoteMedia: async (_projectID, mediaID) => {
      downloads.push(mediaID);
      if (downloads.length === 1) return new Promise(resolve => { finishFirst = resolve; });
      return '/tmp/fresh-row.jpg';
    },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._projectRequest = 1; page._loaded = true;
  page.applyProjectDetail({ project, notes: [note], versions: [] }, '', null, null, 'detail');
  page.onHide();
  finishFirst('/tmp/stale-row.jpg');
  await new Promise(resolve => setTimeout(resolve, 0));
  assert.equal(page.data.notes[0].preview_path, '');
  await page.onShow();
  await page._noteRowPreviewPromise;
  assert.deepEqual(downloads, ['image-one', 'image-one']);
  assert.equal(page.data.notes[0].preview_path, '/tmp/fresh-row.jpg');
  assert.equal(page.data.notes[0].preview_loading, false);
});

test('a late image error cannot clear a newer project row thumbnail', () => {
  let actor = 101;
  const page = pageHarness('projectnotes', {}, { getStorageSync: key => key === 'token' ? 'session-token' : key === 'userInfo' ? { id: actor } : '' });
  page._visible = true; page._token = 'session-token'; page._epoch = 3; page._projectRequest = 2;
  page._noteRowPreviewRequest = 4;
  page._noteRowPreviewContext = { request: 4, account: '101', projectID: 'project-one', generation: page._protectedGeneration || 0 };
  page.setData({
    pageView: 'detail', selectedProject: { project_id: 'project-one' },
    notes: [{ note_id: 'note-one', preview_media_id: 'image-one', preview_path: '/tmp/fresh.jpg', preview_loading: false, preview_error: '' }],
  });
  page.noteRowPreviewLoadError({ currentTarget: { dataset: { id: 'note-one', mediaId: 'image-one', path: '/tmp/stale.jpg' } } });
  assert.equal(page.data.notes[0].preview_path, '/tmp/fresh.jpg');
  assert.equal(page.data.notes[0].preview_error, '');

  actor = 202;
  page.noteRowPreviewLoadError({ currentTarget: { dataset: { id: 'note-one', mediaId: 'image-one', path: '/tmp/fresh.jpg' } } });
  assert.equal(page.data.notes[0].preview_path, '/tmp/fresh.jpg');

  actor = 101;
  page.setData({ selectedProject: { project_id: 'project-two' } });
  page.noteRowPreviewLoadError({ currentTarget: { dataset: { id: 'note-one', mediaId: 'image-one', path: '/tmp/fresh.jpg' } } });
  assert.equal(page.data.notes[0].preview_path, '/tmp/fresh.jpg');

  page.setData({ selectedProject: { project_id: 'project-one' } });
  page.noteRowPreviewLoadError({ currentTarget: { dataset: { id: 'note-one', mediaId: 'image-one', path: '/tmp/fresh.jpg' } } });
  assert.equal(page.data.notes[0].preview_path, '');
  assert.match(page.data.notes[0].preview_error, /暂时无法显示/);
});

test('project row thumbnail state never enters the editable note payload', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({
    selectedProject: { project_id: 'project-one' }, noteTitle: '方案', noteBody: '正文',
    noteMedia: [{ media_id: 'draft-image', kind: 'image' }],
    notes: [{ note_id: 'note-one', preview_media_id: 'row-image', preview_path: '/tmp/row.jpg', preview_loading: false }],
  });
  const payload = page.noteDraft();
  assert.deepEqual(Array.from(payload.media_ids), ['draft-image']);
  assert.equal(Object.prototype.hasOwnProperty.call(payload, 'preview_media_id'), false);
  assert.equal(JSON.stringify(payload).includes('/tmp/row.jpg'), false);
});

test('project search filters authorized local rows immediately before its server query', () => {
  const page = pageHarness('projectnotes', {});
  page.setData({ projects: [
    { project_id: 'p1', name: '林宅改造', location: '杭州' },
    { project_id: 'p2', name: '陈宅新建', style: '现代' },
  ] });
  page.setProjectKeyword({ detail: { value: '林宅' } });
  assert.equal(page.data.projectVisibleCount, 1);
  assert.deepEqual(page.data.projects.map(item => item.search_visible), [true, false]);
  page.setProjectKeyword({ detail: { value: '' } });
  assert.equal(page.data.projectVisibleCount, 2);
  assert.deepEqual(page.data.projects.map(item => item.search_visible), [true, true]);
});

test('the first note editor explains when the project is created', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(template, /保存笔记时一并创建项目/);
  assert.doesNotMatch(template, /创建并写笔记/);
});

test('private preview uses the approved send-preview shell without changing collaboration actions', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.wxml'), 'utf8');
  const config = JSON.parse(fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.json'), 'utf8'));
  assert.equal(config.navigationStyle, 'custom');
  assert.equal(config.usingComponents['navigation-bar'], '/components/navigation-bar/navigation-bar');
  assert.match(template, /<navigation-bar[^>]+title="\{\{canReturnToEditor \? '发送预览' : '方案详情'\}\}"[^>]+variant="workbench"/);
  assert.match(template, /class="reader-document"/);
  assert.match(template, /再次编辑不会改变已发送内容/);
  assert.match(template, /bindtap="returnToEditor"/);
  assert.match(template, /open-type="share"[^>]*>发给客户</);
  assert.match(template, /class="comments-card"/);
  assert.match(template, /class="card confirm"/);
});

test('private preview shows return-to-edit only to the real sharer', async () => {
  const view = { project: { project_id: 'p', name: '林宅' }, share: { share_id: 's', sharer_id: 7 }, version: { version_id: 'v', revision: 1, title: '方案', body: '正文', body_format: 'plain', media: [] }, feedbacks: [], resolutions: [] };
  const api = { getSharedProjectNote: async () => view };
  const sharer = pageHarness('projectnoteview', api, { getStorageSync: key => key === 'token' ? 'token' : key === 'userInfo' ? { id: 7 } : '' });
  sharer.onLoad({ pns: 'private-token' }); await sharer.onShow();
  assert.equal(sharer.data.canReturnToEditor, true);
  const recipient = pageHarness('projectnoteview', api, { getStorageSync: key => key === 'token' ? 'token' : key === 'userInfo' ? { id: 8 } : '' });
  recipient.onLoad({ pns: 'private-token' }); await recipient.onShow();
  assert.equal(recipient.data.canReturnToEditor, false);
});

test('sender preview hides recipient collaboration panels while recipients keep them', () => {
  const template = fs.readFileSync(path.join(root, 'pages/projectnoteview/projectnoteview.wxml'), 'utf8');
  assert.match(template, /title="\{\{canReturnToEditor \? '发送预览' : '方案详情'\}\}"/);
  for (const panel of ['reader-resources', 'comments-card']) {
    assert.ok(template.includes('<view wx:if="{{!memberMode && !canReturnToEditor}}" class="' + panel + '">'));
  }
  assert.match(template, /wx:if="\{\{!memberMode && !canReturnToEditor && readerPanel === 'activity'\}\}" id="reader-activity"/);
  assert.match(template, /wx:if="\{\{!memberMode && !canReturnToEditor && \(canConfirm \|\| confirmed\)\}\}" class="card confirm"/);
  assert.match(template, /<text wx:if="\{\{memberMode\}\}" class="footer">/);
  assert.match(template, /wx:if="\{\{shareReady && canReturnToEditor\}\}" class="share-dock share-dock-split"><button class="secondary" bindtap="returnToEditor">返回编辑/);
  assert.match(template, /open-type="share">发给客户/);
});

test('saving a project note completes the internal task and preserves edits typed during the request', async () => {
  let resolveSave;
  const page = pageHarness('projectnotes', {
    saveProjectNote: async (_id, draft) => new Promise(resolve => { resolveSave = () => resolve({ project_id: 'p', note_id: 'n', revision: 3, ...draft }); }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note: { project_id: 'p', note_id: 'n', revision: 2, title: '原题', body: '原文', body_format: 'plain', media_ids: [] }, noteTitle: '已修改', noteBody: '保存这一版', noteMedia: [] });
  const saving = page.saveProjectNote();
  page.setData({ noteBody: '请求中继续输入' });
  resolveSave();
  await saving;
  assert.equal(page.data.noteBody, '请求中继续输入');
  assert.equal(page.data.note.revision, 3, '已成功保存的修订号可继续用于下一次保存');
  assert.match(page.data.notice, /已保存/);
  assert.doesNotMatch(page.data.notice, /下一步|生成方案版本|创建分享/);
});

test('send stops when media changes while its prerequisite save is in flight', async () => {
  let finishSave, freezes = 0;
  const page = pageHarness('projectnotes', {
    saveProjectNote: async (_id, draft) => new Promise(resolve => { finishSave = () => resolve({ project_id: 'p', note_id: 'n', revision: 3, ...draft }); }),
    freezeProjectNoteVersion: async () => { freezes++; return {}; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note: { project_id: 'p', note_id: 'n', revision: 2, title: '方案', body: '正文', body_format: 'plain', media_ids: [] }, noteTitle: '方案', noteBody: '修改正文', noteMedia: [] });
  const sending = page.prepareProjectNoteSend();
  page.setData({ noteMedia: [{ media_id: 'new-image', kind: 'image' }] });
  finishSave(); await sending;
  assert.equal(freezes, 0);
  assert.equal(page.data.noteMedia[0].media_id, 'new-image');
});

test('send to customer saves, freezes and creates one private preview without claiming delivery', async () => {
  const calls = [], navigations = [];
  const page = pageHarness('projectnotes', {
    createProjectNote: async (_projectID, draft) => { calls.push('save'); return { project_id: 'p', note_id: 'n', revision: 1, ...draft }; },
    freezeProjectNoteVersion: async (_noteID, revision) => { calls.push('freeze:' + revision); return { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 1, title: '首版', body: '方案正文', body_format: 'plain', media: [], project_snapshot: { name: '', location: '', building_area: 0, floors: 0, style: '' } }; },
    createProjectNoteShare: async (_versionID, _expires, key, mode) => { calls.push('share:' + key + ':' + mode); return { share_id: 's1', version_id: 'v1', share_token: 'private-token', is_live: true }; },
    mutationKey: () => 'send-key',
  }, { navigateTo: options => navigations.push(options.url) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._newNote = true; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '首版', noteBody: '方案正文', noteMedia: [] });
  await page.prepareProjectNoteSend();
  assert.deepEqual(calls, ['save', 'freeze:1', 'share:send-key:live'], '编辑页发送出去的仍是实时链接');
  assert.doesNotMatch(page.data.notice, /不会随后续编辑变化/, '实时链接会跟进后续发送的版本，提示不能说反');
  assert.deepEqual(navigations, []);
  assert.equal(page.data.activeShare.share_id, 's1');
  assert.doesNotMatch(page.data.notice, /已收到|已送达/);
});

test('send recovery reads back an exact frozen snapshot after a lost response without freezing twice', async () => {
  let freezeCalls = 0;
  const fixed = { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', cover: null, media: [], project_snapshot: { name: '', location: '', building_area: 0, floors: 0, style: '' } };
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => { freezeCalls++; throw Object.assign(new Error('网络中断'), { networkError: true }); },
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, versions: [{ version_id: 'v1', note_id: 'n', revision: 2 }] }),
    getProjectNoteVersion: async () => fixed,
    createProjectNoteShare: async () => ({ share_id: 's1', version_id: 'v1', share_token: 'private-token' }),
    mutationKey: () => 'recovery-key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [] });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  assert.equal(freezeCalls, 1);
  assert.equal(page.data.frozenVersion.version_id, 'v1');
  assert.equal(page.data.activeShare.share_token, 'private-token');
});

test('an unresolved freeze checkpoint is read back again and never blindly frozen twice', async () => {
  let freezes = 0, reads = 0;
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => { freezes++; throw Object.assign(new Error('网络中断'), { networkError: true }); },
    getProjectNoteProject: async () => { reads++; return { project: { project_id: 'p' }, versions: [] }; },
    mutationKey: () => 'uncertain-key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [] });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend(); await page.prepareProjectNoteSend();
  assert.equal(freezes, 1);
  assert.equal(reads, 2);
  assert.match(page.data.error, /结果暂不明确/);
});

test('send rejects a mismatched freeze response before creating a share', async () => {
  let shares = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => ({ project_id: 'p', note_id: 'n', version_id: 'wrong', revision: 2, title: '已保存', body: '另一份正文', body_format: 'plain', media: [] }),
    createProjectNoteShare: async () => { shares++; return { share_id: 'new', version_id: 'v1', share_token: 'new-token' }; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [], activeShare: { share_id: 'old', version_id: 'wrong', share_token: 'old-token', expires_at: '2020-01-01T00:00:00Z' } });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  assert.equal(shares, 0);
  assert.match(page.data.error, /固定版本与当前笔记不一致/);
});

test('send ignores an expired cached share for the exact version', async () => {
  let shares = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const fixed = { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: '', location: '', building_area: 0, floors: 0, style: '' } };
  const page = pageHarness('projectnotes', {
    createProjectNoteShare: async () => { shares++; return { share_id: 'new', version_id: 'v1', share_token: 'new-token' }; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [], frozenVersion: fixed, activeShare: { share_id: 'old', version_id: 'v1', share_token: 'old-token', expires_at: '2020-01-01T00:00:00Z' } });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  assert.equal(shares, 1);
  assert.equal(page.data.activeShare.share_token, 'new-token');
});

test('send never turns a historical active snapshot link into the new live entry', async () => {
  let shares = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const fixed = { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: '张宅', location: '', building_area: 0, floors: 0, style: '' } };
  const page = pageHarness('projectnotes', {
    createProjectNoteShare: async () => { shares++; return { share_id: 'new', version_id: 'v1', share_token: 'new-token', is_live: true }; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '张宅' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [], frozenVersion: fixed, activeShare: { share_id: 'historical', version_id: 'v1', share_token: 'historical-token', revoked: false, expires_at: '2099-01-01T00:00:00Z' } });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  assert.equal(shares, 1);
  assert.equal(page.data.activeShare.share_id, 'new');
  assert.equal(page.data.activeShare.share_token, 'new-token');
  assert.equal(page.data.activeShare.is_live, true);
});

test('send never reuses a fixed version whose project snapshot is stale', async () => {
  let freezes = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const oldVersion = { project_id: 'p', note_id: 'n', version_id: 'old', revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: '旧项目名', location: '旧址', building_area: 100, floors: 2, style: '旧风格', revision: 3 } };
  const newVersion = { ...oldVersion, version_id: 'new', project_snapshot: { name: '新项目名', location: '新址', building_area: 128, floors: 3, style: '新风格', revision: 8 } };
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => { freezes++; return newVersion; },
    createProjectNoteShare: async () => ({ share_id: 's', version_id: 'new', share_token: 'token' }), mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '新项目名', location: '新址', building_area: 128, floors: 3, style: '新风格', revision: 9 }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [], frozenVersion: oldVersion });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  assert.equal(freezes, 1);
  assert.equal(page.data.frozenVersion.version_id, 'new');
});

test('send creates a new live entry even when a historical active share lost its token', async () => {
  let shares = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const fixed = { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: '张宅', location: '', building_area: 0, floors: 0, style: '' } };
  const page = pageHarness('projectnotes', {
    createProjectNoteShare: async () => { shares++; return { share_id: 'new', version_id: 'v1', share_token: 'new-token' }; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '张宅' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [], frozenVersion: fixed, activeShare: { share_id: 'existing', version_id: 'v1', revoked: false, expires_at: '2099-01-01T00:00:00Z' } });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  assert.equal(shares, 1);
  assert.equal(page.data.activeShare.share_id, 'new');
  assert.equal(page.data.activeShare.share_token, 'new-token');
  assert.equal(page.data.error, '');
});

test('send retry does not create another share after a tokenless replay', async () => {
  let shares = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const fixed = { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: '张宅', location: '', building_area: 0, floors: 0, style: '' } };
  const page = pageHarness('projectnotes', {
    createProjectNoteShare: async () => { shares++; return { share_id: 'existing', version_id: 'v1', expires_at: '2099-01-01T00:00:00Z' }; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '张宅' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [], frozenVersion: fixed });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend(); await page.prepareProjectNoteSend();
  assert.equal(shares, 1);
  assert.match(page.data.error, /凭证|恢复/);
});

test('changing project metadata after share failure freezes and shares a new snapshot', async () => {
  const frozen = [], shareVersions = [], keys = [];
  let shareCall = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => {
      const project = page.data.selectedProject;
      const version = { project_id: 'p', note_id: 'n', version_id: 'v' + (frozen.length + 1), revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: project.name, location: project.location || '', building_area: project.building_area || 0, floors: project.floors || 0, style: project.style || '' } };
      frozen.push(version); return version;
    },
    createProjectNoteShare: async (versionID, _expires, key) => { shareVersions.push(versionID); keys.push(key); shareCall++; if (shareCall === 1) throw Object.assign(new Error('网络中断'), { networkError: true }); return { share_id: 's2', version_id: versionID, share_token: 'token-2' }; },
    mutationKey: prefix => prefix + '-' + (keys.length + 1),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '旧项目名', location: '旧址', revision: 3 }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [] });
  page._noteFormBaseline = page.noteFormSignature();
  await page.prepareProjectNoteSend();
  page.setData({ selectedProject: { ...page.data.selectedProject, name: '新项目名', location: '新址', revision: 5 } });
  await page.prepareProjectNoteSend();
  assert.deepEqual(frozen.map(item => item.version_id), ['v1', 'v2']);
  assert.deepEqual(shareVersions, ['v1', 'v2']);
  assert.notEqual(keys[0], keys[1]);
  assert.equal(page.data.activeShare.version_id, 'v2');
});

test('changing project metadata while freeze is pending stops the old send', async () => {
  let finishFreeze, shares = 0;
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => new Promise(resolve => { finishFreeze = () => resolve({ project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: note.title, body: note.body, body_format: 'plain', cover: null, media: [], project_snapshot: { name: '旧项目名', location: '', building_area: 0, floors: 0, style: '' } }); }),
    createProjectNoteShare: async () => { shares++; return {}; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '旧项目名', revision: 3 }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [] });
  page._noteFormBaseline = page.noteFormSignature();
  const sending = page.prepareProjectNoteSend(); await Promise.resolve();
  page.setData({ selectedProject: { ...page.data.selectedProject, name: '新项目名', revision: 4 } });
  finishFreeze(); await sending;
  assert.equal(shares, 0);
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /停止|尚未发送/);
});

test('first send continues after save even when the setData render callback is asynchronous', async () => {
  let freezes = 0, shares = 0;
  const callbacks = [];
  const page = pageHarness('projectnotes', {
    createProjectNote: async (_project, draft) => ({ project_id: 'p', note_id: 'n', revision: 1, ...draft }),
    freezeProjectNoteVersion: async (_note, revision) => { freezes++; return { project_id: 'p', note_id: 'n', version_id: 'v1', revision, title: '首版', body: '正文', body_format: 'plain', cover: null, media: [], project_snapshot: { name: '张宅', location: '', building_area: 0, floors: 0, style: '' } }; },
    createProjectNoteShare: async () => { shares++; return { share_id: 's1', version_id: 'v1', share_token: 'token' }; }, mutationKey: () => 'key',
  });
  page.setData = function(values, done) { Object.assign(this.data, values); if (done) callbacks.push(done); };
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._newNote = true; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p', name: '张宅' }, noteTitle: '首版', noteBody: '正文', noteMedia: [] });
  await page.prepareProjectNoteSend();
  assert.equal(freezes, 1);
  assert.equal(shares, 1);
  callbacks.forEach(callback => callback());
});

test('send stops when the same note revision changes while freeze is pending', async () => {
  let finishFreeze, shares = 0;
  const fixed = { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media: [] };
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => new Promise(resolve => { finishFreeze = () => resolve(fixed); }),
    createProjectNoteShare: async () => { shares++; return {}; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [] });
  page._noteFormBaseline = page.noteFormSignature();
  const sending = page.prepareProjectNoteSend(); await Promise.resolve();
  page.setData({ note: { ...note, revision: 3 } });
  finishFreeze(); await sending;
  assert.equal(shares, 0);
});

test('send preparation stops after an account change and never freezes the old account draft', async () => {
  let finishSave, freezes = 0;
  const storage = { token: 'account-a', userInfo: { id: 101 } };
  const page = pageHarness('projectnotes', {
    createProjectNote: async (_project, draft) => new Promise(resolve => { finishSave = () => resolve({ project_id: 'p', note_id: 'n', revision: 1, ...draft }); }),
    freezeProjectNoteVersion: async () => { freezes++; return {}; }, mutationKey: () => 'key',
  }, { getStorageSync: key => storage[key] || '' });
  page._visible = true; page._token = 'account-a'; page._epoch = 1; page._newNote = true; page.ensureDraftInstance(true);
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '首版', noteBody: '正文', noteMedia: [] });
  const sending = page.prepareProjectNoteSend();
  storage.token = 'account-b'; storage.userInfo = { id: 202 }; page._token = 'account-b';
  finishSave(); await sending;
  assert.equal(freezes, 0);
});

test('editing during version freeze stops send and keeps the newer text editable', async () => {
  let finishFreeze, shares = 0;
  const page = pageHarness('projectnotes', {
    freezeProjectNoteVersion: async () => new Promise(resolve => { finishFreeze = () => resolve({ project_id: 'p', note_id: 'n', version_id: 'v1', revision: 2 }); }),
    createProjectNoteShare: async () => { shares++; return {}; }, mutationKey: () => 'key',
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page.ensureDraftInstance(true);
  const note = { project_id: 'p', note_id: 'n', revision: 2, title: '已保存', body: '固定正文', body_format: 'plain', media_ids: [] };
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: note.body, noteMedia: [] });
  page._noteFormBaseline = page.noteFormSignature();
  const sending = page.prepareProjectNoteSend();
  await Promise.resolve();
  page.setData({ noteBody: '冻结期间继续修改' });
  finishFreeze(); await sending;
  assert.equal(shares, 0);
  assert.equal(page.data.noteBody, '冻结期间继续修改');
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /停止|尚未发送/);
});

test('returning to an adopted article note preserves structured body media and cover when saving its title', async () => {
  const body = JSON.stringify({ schema: 1, blocks: [{ kind: 'paragraph', text: '原正文' }, { kind: 'video', media_id: 'adopted-video' }] });
  let note = { project_id: 'p', note_id: 'n', revision: 2, title: '原题', body, body_format: 'article_v2', media_ids: ['adopted-video'], cover_media_id: 'original-cover' }, saved;
  const page = pageHarness('projectnotes', {
    listProjectNoteProjects: async () => ({ items: [{ project_id: 'p' }] }), workbenchContext: async () => ({ owners: ['designer-101'] }),
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [note], versions: [] }),
    saveProjectNote: async (_id, input) => { saved = input; note = { ...note, ...input, revision: 3 }; return note; },
    downloadProjectNoteMedia: async () => '/tmp/adopted.mp4',
  });
  page.onLoad({ project_id: 'p', note_id: 'n', view: 'editor' }); await page.onShow();
  assert.equal(page.data.pageView, 'editor'); assert.equal(page.data.bodyReadOnly, false);
  page.setNoteTitle({ detail: { value: '修改标题' } }); await page.persistNote(true);
  assert.equal(saved.body, body); assert.equal(saved.body_format, 'article_v2'); assert.equal(saved.cover_media_id, 'original-cover');
  assert.deepEqual(Array.from(saved.media_ids), ['adopted-video']); page.onUnload();
});

test('customer deep link preselects only a freshly authorized exact customer', async () => {
  for (const allowed of [true, false]) {
    let query;
    const page = pageHarness('projectnotes', {
      listProjectNoteProjects: async () => ({ items: [] }), workbenchContext: async () => ({ owners: ['designer-101'] }),
      projectCustomers: async value => { query = value; return { items: allowed ? [{ customer_ref: 'u:202', nickname: '张女士' }] : [] }; },
    });
    page.onLoad({ customer_ref: 'u:202' }); await page.onShow();
    assert.equal(query.visitor, 'u:202');
    assert.equal(page.data.noteCreateSheetOpen, true);
    await startGalleryNote(page);
    assert.equal(page.data.pageView, 'editor');
    assert.equal(page.data.customerRef, allowed ? 'u:202' : '');
    if (!allowed) assert.match(page.data.error, /无法关联/);
    page.onUnload();
  }
});

test('member media 404 revalidates fixed project and version while true revocation clears the view', async () => {
  let denied = false, reads = 0;
  const page = pageHarness('projectnoteview', {
    version: async () => { reads++; if (denied) throw Object.assign(new Error('成员已撤销'), { statusCode: 403 }); return { project: { project_id: 'p' }, version: { version_id: 'v', body_format: 'plain', body: '合法成员正文', media: [{ media_id: 'missing-image', kind: 'image' }] } }; },
    download: async () => { throw Object.assign(new Error('图片暂不可用'), { statusCode: 404 }); },
  });
  page.onLoad({ project_id: 'p' }); page._memberVersionID = 'v'; await page.onShow();
  assert.equal(reads, 2); assert.equal(page.data.view.version.body, '合法成员正文'); assert.equal(page.data.mediaFailuresCount, 1);
  denied = true; await page.revalidateShared(); assert.equal(page.data.view, null); assert.match(page.data.error, /访问权限/);
});

test('adopted structured note previews original image and both videos in document order without changing saved draft', async () => {
  const body = JSON.stringify({ schema: 1, blocks: [
    { kind: 'paragraph', text: '保留原正文' }, { kind: 'image', media_id: 'original-image' },
    { kind: 'video', media_id: 'original-video' }, { kind: 'video', media_id: 'adopted-video' },
  ] });
  let savedPayload;
  let note = { project_id: 'p', note_id: 'n', revision: 2, title: '采用后方案', body, body_format: 'article_v2', cover_media_id: 'original-image', media_ids: ['original-image', 'original-video', 'adopted-video'] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_project, id) => '/tmp/' + id,
    saveProjectNote: async (_id, input) => { savedPayload = input; note = { ...note, ...input, revision: 3 }; return note; },
    getProjectNoteProject: async () => ({ project: { project_id: 'p' }, notes: [note], versions: [] }),
  });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, note, noteTitle: note.title, noteBody: body, bodyReadOnly: true,
    noteMedia: [
      { media_id: 'original-image', kind: 'image', local_path: '/tmp/image.jpg', width: 800, height: 600 },
      { media_id: 'original-video', kind: 'video', local_path: '/tmp/original.mp4', width: 1280, height: 720 },
      { media_id: 'adopted-video', kind: 'video', local_path: '/tmp/adopted.mp4', width: 1280, height: 720 },
    ],
  });
  const draftBefore = JSON.stringify(page.noteDraft());
  await page.previewNote();
  assert.equal(page.data.previewPresentation.kind, 'article');
  assert.deepEqual(Array.from(page.data.previewPresentation.blocks, item => [item.kind, item.media_id || item.text]), [
    ['paragraph', '保留原正文'], ['image', 'original-image'], ['video', 'original-video'], ['video', 'adopted-video'],
  ]);
  assert.deepEqual(Array.from(page.data.previewPresentation.media, item => item.media_id), ['original-image', 'original-video', 'adopted-video']);
  assert.equal(JSON.stringify(page.noteDraft()), draftBefore);
  await page.persistNote(true);
  assert.equal(savedPayload.body, body); assert.equal(savedPayload.body_format, 'article_v2'); assert.equal(savedPayload.cover_media_id, 'original-image');
  assert.deepEqual(Array.from(savedPayload.media_ids), ['original-image', 'original-video', 'adopted-video']);
  page.onUnload();
});


test('private project media fills the document width and external cards use branded images', () => {
  const { fitNoteMedia } = require(path.join(root, 'utils/project-note-media.js'));
  const assets = [
    { kind: 'video', media_id: 'portrait', width: 1080, height: 1920 },
    { kind: 'video', media_id: 'wide', width: 1920, height: 1080 },
  ];
  const [portrait, wide] = fitNoteMedia(assets, { windowWidth: 390, windowHeight: 600 });
  assert.equal(portrait.frameWidth, Math.floor(390 * 636 / 750));
  assert.equal(portrait.frameFit, 'cover');
  assert.equal(wide.frameWidth, portrait.frameWidth);
  assert.equal(wide.frameFit, 'contain');

  const page = pageHarness('projectnoteview', {});
  page._shareToken = 'approved-share';
  page.setData({ shareReady: true, view: { version: { title: '客户方案' } }, media: [{ kind: 'image', local_path: '/tmp/private-photo.jpg' }] });
  const share = page.onShareAppMessage();
  assert.match(share.imageUrl, /home-chat\.jpg$/);
  assert.match(share.path, /pns=approved-share$/);
  page._accessVerified = false;
  assert.equal(page.onShareAppMessage().imageUrl, undefined);
});

test('live project note save revocation closes the workbench while preserving unsaved text until recheck', async () => {
  let verified = 0;
  const page = pageHarness('projectnotes', {
    saveProjectNote: async () => { throw Object.assign(new Error('机构授权已暂停'), { statusCode: 403 }); },
    getProjectNoteProject: async () => { verified++; return { project: { project_id: 'project-one' } }; },
  });
  page._visible = true; page._loaded = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [{ note_id: 'note-one', revision: 1, title: '标题', body: '已保存', body_format: 'plain' }], versions: [] });
  page.setData({ authorization: { allowed: true, status: 'active' }, noteBody: '未保存的修改' });
  await page.saveProjectNote();
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.authorization, null);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.noteBody, '未保存的修改');
  await page.retryProjectAccess();
  assert.equal(verified, 1);
  assert.equal(page.data.authorizationDenied, false);
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.noteBody, '未保存的修改');
});

for (const revoked of [false, true]) {
  test('project recheck keeps the editor gated until its exact project scope resolves: revoked=' + revoked, async () => {
    let finish, reject;
    const page = pageHarness('projectnotes', {
      getProjectNoteProject: () => new Promise((resolve, fail) => { finish = resolve; reject = fail; }),
    });
    page._visible = true; page._loaded = true; page._token = 'session-token'; page._epoch = 1;
    page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [], versions: [] });
    page.setData({ noteBody: '尚未核准的旧草稿' });
    const checking = page.revalidateProjectAccess();
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(typeof finish, 'function');
    assert.equal(page.data.authorizationLoading, true, '机构授权通过后仍须等原项目范围确认');
    if (revoked) reject(Object.assign(new Error('项目已不可访问'), { statusCode: 403 }));
    else finish({ project: { project_id: 'project-one' } });
    await checking;
    if (revoked) {
      assert.equal(page.data.authorization?.allowed === true, false);
      assert.equal(page.data.projectLoadFailed, true);
    } else {
      assert.equal(page.data.authorizationLoading, false);
      assert.equal(page.data.authorization.allowed, true);
      assert.equal(page.data.noteBody, '尚未核准的旧草稿');
    }
  });
}

function mediaSettingsEditor(wxOverrides = {}, apiOverrides = {}) {
  const page = pageHarness('projectnotes', Object.assign({
    getProjectNoteProject: async () => ({ project: { project_id: 'settings-project' }, notes: [], versions: [] }),
  }, apiOverrides), wxOverrides);
  page._visible = true; page._token = 'session-token'; page._epoch = 1; page._loaded = true;
  page.setData({ loading: false, pageView: 'editor', selectedProject: { project_id: 'settings-project' }, note: { note_id: 'settings-note', revision: 1, body_format: 'plain' }, noteTitle: '已保存标题', noteBody: '已保存正文', noteMedia: [{ media_id: 'kept-image', kind: 'image', local_path: '/tmp/kept.jpg' }] });
  page.ensureDraftInstance(true); page.rememberLoadedForms();
  page.setData({ noteTitle: '未保存标题', noteBody: '未保存正文', mediaPermissionDenied: true, error: '未获得相机权限' });
  return page;
}

function tapMediaSettings(page) {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const handler = template.match(/mediaPermissionDenied[^\n]*bindtap="([^"]+)"/)[1];
  return page[handler]({ type: 'tap', currentTarget: { dataset: {} }, detail: {} });
}

test('media settings opens once and preserves unsaved input when native success precedes onShow', async () => {
  const settings = []; let pickers = 0, modals = 0;
  const page = mediaSettingsEditor({ openSetting: options => settings.push(options), chooseMedia: () => { pickers += 1; }, showModal: () => { modals += 1; } });
  tapMediaSettings(page); tapMediaSettings(page); page.chooseNoteMedia();
  assert.equal(settings.length, 1); assert.equal(pickers, 0);
  page.onHide(); settings[0].success({ authSetting: { 'scope.camera': true, 'scope.record': true } });
  await page.onShow();
  assert.equal(page.data.noteTitle, '未保存标题'); assert.equal(page.data.noteBody, '未保存正文'); assert.equal(page.data.noteMedia[0].media_id, 'kept-image');
  assert.equal(page.hasUnsavedChanges(), true); assert.equal(page.data.mediaPermissionDenied, false); assert.equal(page.data.error, '');
  assert.match(page.data.notice, /重新选择/);
  assert.equal(settings.length, 1); assert.equal(pickers, 0); assert.equal(modals, 0);
});

test('media settings feedback survives onShow before the native callback and pending access check', async () => {
  const settings = []; let resolveAccess;
  const page = mediaSettingsEditor({ openSetting: options => settings.push(options) }, { getProjectNoteProject: () => new Promise(resolve => { resolveAccess = resolve; }) });
  tapMediaSettings(page); page.onHide(); const showing = page.onShow();
  settings[0].success({ authSetting: { 'scope.camera': true } });
  await new Promise(resolve => setImmediate(resolve));
  resolveAccess({ project: { project_id: 'settings-project' } }); await showing;
  assert.equal(page.data.mediaPermissionDenied, false); assert.match(page.data.notice, /重新选择/);
  assert.equal(page.data.noteBody, '未保存正文'); assert.equal(page.hasUnsavedChanges(), true);
});

test('late media settings responses cannot rewrite another account project draft or unloaded page', () => {
  for (const changed of ['account', 'project', 'draft', 'unload']) {
    const settings = []; let token = 'session-token';
    const page = mediaSettingsEditor({ openSetting: options => settings.push(options), getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '' });
    tapMediaSettings(page);
    if (changed === 'account') token = 'another-account';
    if (changed === 'project') { page.setData({ selectedProject: { project_id: 'other-project' } }); page.ensureDraftInstance(true); }
    if (changed === 'draft') { page.setData({ note: { note_id: 'other-note', revision: 1 } }); page.ensureDraftInstance(true); }
    if (changed === 'unload') page.onUnload();
    page.setData({ notice: '当前页面提示', error: '', mediaPermissionDenied: true });
    settings[0].success({ authSetting: { 'scope.camera': true } });
    assert.equal(page.data.notice, '当前页面提示', changed); assert.equal(page.data.mediaPermissionDenied, true, changed);
  }
});

test('clearing protected state releases settings ownership and rejects its old callback', () => {
  const settings = [];
  const page = mediaSettingsEditor({ openSetting: options => settings.push(options) });
  tapMediaSettings(page); page.clearProtected();
  page.setData({ pageView: 'editor', selectedProject: { project_id: 'settings-project' }, noteBody: '新草稿正文', mediaPermissionDenied: true, notice: '新草稿提示' }); page.ensureDraftInstance(true);
  tapMediaSettings(page); assert.equal(settings.length, 2);
  settings[0].fail({ errMsg: 'openSetting:fail old error' });
  assert.equal(page.data.notice, '新草稿提示');
  tapMediaSettings(page); assert.equal(settings.length, 2, '旧回调不得释放新设置操作的锁');
  settings[1].success({ authSetting: { 'scope.camera': true } });
  assert.equal(page.data.noteBody, '新草稿正文'); assert.equal(page.data.mediaPermissionDenied, false);
});

test('settings denied cancelled and failed outcomes retain the draft without reopening the picker', () => {
  const settings = []; let pickers = 0;
  const page = mediaSettingsEditor({ openSetting: options => settings.push(options), chooseMedia: () => { pickers += 1; } });
  tapMediaSettings(page); settings[0].success({ authSetting: { 'scope.camera': false } });
  assert.equal(page.data.mediaPermissionDenied, true); assert.match(page.data.notice, /未开启/);
  tapMediaSettings(page); settings[1].fail({ errMsg: 'openSetting:fail cancel' });
  assert.equal(page.data.mediaPermissionDenied, true); assert.match(page.data.notice, /取消/);
  tapMediaSettings(page); settings[2].fail({ errMsg: 'openSetting:fail unavailable' });
  assert.equal(page.data.mediaPermissionDenied, true); assert.match(page.data.notice, /暂时无法|暂时不能/);
  assert.equal(page.data.noteBody, '未保存正文'); assert.equal(pickers, 0);
});

test('media settings does not claim permission was granted from an empty result', () => {
  const settings = [];
  const page = mediaSettingsEditor({ openSetting: options => settings.push(options) });
  tapMediaSettings(page); settings[0].success({ authSetting: {} });
  assert.match(page.data.notice, /重新选择/); assert.doesNotMatch(page.data.notice, /已授权|已开启/);
});

test('media picker differentiates cancellation denial and ordinary system or privacy failures', () => {
  const cases = [
    ['chooseMedia:fail cancel', false, /取消/, 'notice'],
    ['chooseMedia:fail auth deny', true, /权限/, 'error'],
    ['chooseMedia:fail auth denied', true, /权限/, 'error'],
    ['chooseMedia:fail permission denied', true, /权限/, 'error'],
    ['chooseMedia:fail file unavailable', false, /选择失败/, 'error'],
    ['chooseMedia:fail system permission denied', false, /系统/, 'error'],
    ['chooseMedia:fail privacy permission is not authorized', false, /隐私/, 'error'],
  ];
  for (const [errMsg, denied, message, field] of cases) {
    const pickers = [];
    const page = mediaSettingsEditor({ chooseMedia: options => pickers.push(options) });
    page.chooseNoteMedia(); pickers[0].fail({ errMsg });
    assert.equal(page.data.mediaPermissionDenied, denied, errMsg); assert.match(page.data[field], message);
    assert.equal(page.data.noteBody, '未保存正文'); assert.equal(page.data.noteMedia[0].media_id, 'kept-image');
  }
});

test('stale picker success cannot clear the new accounts permission feedback', () => {
  const pickers = []; let token = 'session-token';
  const page = mediaSettingsEditor({ chooseMedia: options => pickers.push(options), getStorageSync: key => key === 'token' ? token : '' });
  page.chooseNoteMedia(); token = 'other-account';
  page.setData({ mediaPermissionDenied: true, error: '新账号权限提示' });
  pickers[0].success({ tempFiles: [] });
  assert.equal(page.data.mediaPermissionDenied, true); assert.equal(page.data.error, '新账号权限提示');
});

test('a successful media selection does not replay an earlier permission error on foreground', async () => {
  const pickers = [];
  const page = mediaSettingsEditor({ chooseMedia: options => pickers.push(options) });
  page.chooseNoteMedia(); pickers[0].fail({ errMsg: 'chooseMedia:fail auth deny' });
  page.chooseNoteMedia(); pickers[1].success({ tempFiles: [] });
  await page.onShow();
  assert.equal(page.data.mediaPermissionDenied, false); assert.equal(page.data.error, '');
});

test('access recheck failure outranks media settings feedback regardless of callback order', async () => {
  for (const order of ['before-recheck', 'after-recheck']) {
    const settings = [];
    const page = mediaSettingsEditor({ openSetting: options => settings.push(options) }, { getProjectNoteProject: async () => { throw new Error('network unavailable'); } });
    tapMediaSettings(page); page.onHide();
    if (order === 'before-recheck') settings[0].success({ authSetting: { 'scope.camera': false } });
    await page.onShow();
    if (order === 'after-recheck') settings[0].success({ authSetting: { 'scope.camera': false } });
    assert.equal(page.data.accessRecheckRequired, true); assert.match(page.data.notice, /重验失败/);
    assert.equal(page.data.noteBody, '未保存正文');
  }
});


test('unavailable or synchronously failed settings calls preserve input and allow a later tap', () => {
  const unsupported = mediaSettingsEditor();
  assert.doesNotThrow(() => tapMediaSettings(unsupported));
  assert.match(unsupported.data.notice, /暂时无法/); assert.equal(unsupported.data.noteBody, '未保存正文');
  let attempts = 0;
  const page = mediaSettingsEditor({ openSetting: () => { attempts += 1; throw new Error('native unavailable'); } });
  tapMediaSettings(page); tapMediaSettings(page);
  assert.equal(attempts, 2); assert.match(page.data.notice, /暂时无法/);
  assert.equal(page.data.noteBody, '未保存正文'); assert.equal(page.data.mediaPermissionDenied, true);
});

test('project note shows selected image before upload completes without serializing a local path', async () => {
  let complete;
  const page = pageHarness('projectnotes', {
    uploadProjectNoteMedia: () => new Promise(resolve => { complete = resolve; }),
  });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', noteTitle: '方案', noteBody: '正文' });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/selected.jpg', fileType: 'image', size: 1024 }]);
  assert.equal(page.data.noteMediaUploading[0].path, '/tmp/selected.jpg');
  assert.deepEqual(Array.from(page.noteDraft().media_ids), []);
  page.setNoteBody({ detail: { value: '上传时写下的内容' } });
  complete({ asset: { media_id: 'image-0001', kind: 'image' } });
  await pending;
  assert.equal(page.data.noteMediaUploading.length, 0);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['image-0001']);
  assert.equal(page.data.noteBody, '上传时写下的内容');
});

const selectedImages = (...names) => names.map(name => ({ tempFilePath: `/tmp/${name}.jpg`, fileType: 'image' }));

function noteUploadHarness() {
  const requests = [];
  let active = 0, peak = 0;
  const page = pageHarness('projectnotes', {
    // 前三个参数与 main 相同（第三个是原文件名），上传任务回调在最后。
    uploadProjectNoteMedia: (_project, filePath, originalName, onTask) => new Promise((resolve, reject) => {
      active += 1;
      peak = Math.max(peak, active);
      const request = {
        filePath, originalName, aborted: false,
        complete(id) { active -= 1; resolve({ asset: { media_id: id, kind: 'image' } }); },
        fail(error) { active -= 1; reject(error); },
      };
      onTask?.({ abort() { request.aborted = true; } });
      requests.push(request);
    }),
  });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'p' }, pageView: 'editor', noteBody: '保留正文' });
  return { page, requests, paths: () => requests.map(request => request.filePath), peak: () => peak };
}

test('a photo batch keeps two transfers in flight and saves by selection order', async () => {
  const { page, requests, paths, peak } = noteUploadHarness();
  const pending = page.uploadNoteMedia(selectedImages('a', 'b', 'c', 'd'));
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/b.jpg']);
  requests[1].complete('image-b');
  await new Promise(setImmediate);
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/b.jpg', '/tmp/c.jpg']);
  assert.deepEqual(Array.from(page.data.noteMediaUploading, item => item.status), ['上传中', '已上传', '上传中', '等待上传']);
  requests[2].complete('image-c');
  await new Promise(setImmediate);
  requests[3].complete('image-d');
  assert.equal(page.data.busy, true);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), []);
  requests[0].complete('image-a');
  await pending;
  assert.equal(peak(), 2);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['image-a', 'image-b', 'image-c', 'image-d']);
  assert.equal(page.noteDraft().cover_media_id, 'image-a');
});

test('single retries only upload the tapped failed photo and restore its selected position', async () => {
  const { page, requests, paths } = noteUploadHarness();
  page.setData({ note: { note_id: 'n1', revision: 1 }, noteMedia: [{ media_id: 'existing', kind: 'private' }] });
  const pending = page.uploadNoteMedia(selectedImages('a', 'b', 'c'));
  requests[1].fail(new Error('offline'));
  await new Promise(setImmediate);
  requests[2].complete('image-c');
  requests[0].fail(new Error('offline'));
  await pending;
  assert.deepEqual(Array.from(page.data.mediaUploadFailures, item => item.name), ['a.jpg', 'b.jpg']);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['existing', 'image-c']);

  const retry = path => page.retryNoteMediaFailure({ currentTarget: { dataset: { path } } });
  const retryB = retry('/tmp/b.jpg');
  assert.equal(requests[3].filePath, '/tmp/b.jpg');
  requests[3].complete('image-b');
  await retryB;
  assert.deepEqual(Array.from(page.data.mediaUploadFailures, item => item.name), ['a.jpg']);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['existing', 'image-b', 'image-c']);

  const retryA = retry('/tmp/a.jpg');
  assert.equal(requests[4].filePath, '/tmp/a.jpg');
  requests[4].complete('image-a');
  await retryA;
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/b.jpg', '/tmp/c.jpg', '/tmp/b.jpg', '/tmp/a.jpg']);
  assert.equal(page.data.mediaUploadFailures.length, 0);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['existing', 'image-a', 'image-b', 'image-c']);
  assert.equal(page.noteDraft().cover_media_id, 'image-a');
});

test('a revoked parallel batch stops waiting photos and ignores its other transfer', async () => {
  const { page, requests, paths } = noteUploadHarness();
  const pending = page.uploadNoteMedia(selectedImages('a', 'b', 'c'));
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/b.jpg']);
  requests[0].fail(Object.assign(new Error('无权访问'), { statusCode: 403 }));
  await new Promise(setImmediate);
  assert.equal(requests[1].aborted, true);
  // 授权类失败：编辑器回到工作台授权门控，未保存正文留在内存里，重新核对通过后接着编辑。
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.noteBody, '保留正文');
  requests[1].complete('image-b');
  await pending;
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/b.jpg']);
  assert.equal(page.data.noteMedia.length, 0);
  assert.equal(page.data.mediaUploadFailures.length, 0);
  assert.ok(!page._noteMediaPending, '没有留下挂起的素材');
});

test('a delayed project permission rejection cannot clear a different project', async () => {
  const { page, requests, paths } = noteUploadHarness();
  const pending = page.uploadNoteMedia(selectedImages('a', 'b', 'c'));
  page.setData({ selectedProject: { project_id: 'different-project' }, noteBody: '另一项目的正文' });
  requests[0].fail(Object.assign(new Error('无权访问'), { statusCode: 403 }));
  await new Promise(setImmediate);
  assert.equal(requests[1].aborted, true);
  requests[1].complete('old-image');
  await pending;
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/b.jpg']);
  assert.equal(page.data.selectedProject.project_id, 'different-project');
  assert.equal(page.data.noteBody, '另一项目的正文');
  assert.equal(page.data.noteMedia.length, 0);
  assert.equal(page.data.mediaUploadFailures.length, 0);
});

test('mixed project note uploads keep video and photos serial', async () => {
  const { page, requests, paths, peak } = noteUploadHarness();
  const pending = page.uploadNoteMedia([
    ...selectedImages('a'),
    { tempFilePath: '/tmp/clip.mp4', fileType: 'video' },
    ...selectedImages('b'),
  ]);
  assert.deepEqual(paths(), ['/tmp/a.jpg']);
  requests[0].complete('image-a');
  await new Promise(setImmediate);
  assert.deepEqual(paths(), ['/tmp/a.jpg', '/tmp/clip.mp4']);
  requests[1].complete('clip');
  await new Promise(setImmediate);
  requests[2].complete('image-b');
  await pending;
  assert.equal(peak(), 1);
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['image-a', 'clip', 'image-b']);
});

test('a chat document uploads with its original name, shows a document placeholder and keeps the name for retry', async () => {
  const { page, requests } = noteUploadHarness();
  page.setData({ note: { note_id: 'n1', revision: 1 }, noteMedia: [{ media_id: 'existing', kind: 'private' }] });
  const pending = page.uploadNoteMedia([{ tempFilePath: '/tmp/wxfile.pdf', fileType: 'file', entry: 'file', name: '聊天记录里的方案.pdf', size: 1024 }]);
  assert.equal(requests[0].originalName, '聊天记录里的方案.pdf');
  assert.equal(page.data.noteMediaUploading[0].document, true);
  requests[0].fail(new Error('offline'));
  await pending;
  const retry = page.retryNoteMediaFailure({ currentTarget: { dataset: { path: '/tmp/wxfile.pdf' } } });
  assert.equal(requests[1].originalName, '聊天记录里的方案.pdf');
  requests[1].complete('document-a');
  await retry;
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['existing', 'document-a']);
  assert.equal(page.data.mediaUploadFailures.length, 0);
});

test('saving note images saves originals instead of the displayed thumbnails', async () => {
  const saved = [], downloads = [], toasts = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (...args) => { downloads.push(args); return '/tmp/original-one.png'; },
  }, { saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.success(); }, showToast(options) { toasts.push(options.title); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', noteMedia: [
    { media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' },
    { media_id: 'image-two', kind: 'image', local_path: '/tmp/fresh-two.png' },
  ] });
  await page.saveProjectNoteImages();
  assert.deepEqual(JSON.parse(JSON.stringify(downloads)), [['project-one', 'image-one', null, 60000]], '取原图单独给一分钟，不沿用整文件的两分钟');
  assert.deepEqual(saved, ['/tmp/original-one.png', '/tmp/fresh-two.png']);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.noteActionBusy, false);
  assert.equal(page.data.notice, '已保存 2 张图片到相册。');
  assert.deepEqual(toasts, [], '进度和结果都显示在页面内，不用会顶掉确认框的全局提示');
});

test('a rejected original download while saving note images ends the action with an error', async () => {
  const saved = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async () => { throw Object.assign(new Error('固定版本素材加载失败'), { statusCode: 500 }); },
  }, { saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.success(); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor',
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' }] });
  await page.saveProjectNoteImages();
  assert.deepEqual(saved, []);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.noteActionBusy, false);
  assert.equal(page.data.error, '1 张未能保存，请重试。');
});

test('saving note images keeps the page usable and shows progress', async () => {
  const toasts = [], finish = new Map();
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: (_project, id) => new Promise(resolve => { finish.set(id, resolve); }),
  }, { saveImageToPhotosAlbum(options) { options.success(); }, showToast(options) { toasts.push(options.title); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', noteMedia: [
    { media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' },
    { media_id: 'image-two', kind: 'image', local_path: '/tmp/thumb-two.png', preview_variant: 'thumb' },
  ] });
  const pending = page.saveProjectNoteImages();
  assert.equal(page.data.busy, false, '只锁保存图片这一项，不整页上锁');
  assert.equal(page.data.noteActionBusy, true);
  assert.equal(page.data.notice, '正在保存图片 1/2…', '进度显示在页面内');
  await page.saveProjectNoteImages();
  assert.equal(finish.size, 1, '保存期间重复点击不会再次发起');
  await page.handleBack();
  assert.equal(page.data.pageView, 'detail', '保存期间可以返回');
  finish.get('image-one')('/tmp/original-one.png');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.notice, '正在保存图片 2/2…');
  finish.get('image-two')('/tmp/original-two.png');
  await pending;
  assert.equal(page.data.noteActionBusy, false);
  assert.equal(page.data.notice, '已保存 2 张图片到相册。');
  assert.deepEqual(toasts, [], '全程不弹全局提示，保存期间弹出的确认框不会被顶掉');
});

test('a failed image does not stop the others and a retry saves only the failed ones', async () => {
  const saved = [], downloads = [], toasts = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_project, id) => { downloads.push(id); if (id === 'image-two' && downloads.length === 2) throw new Error('固定版本素材加载失败'); return '/tmp/original-' + id + '.png'; },
  }, { saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.success(); }, showToast(options) { toasts.push(options.title); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor',
    noteMedia: ['image-one', 'image-two', 'image-three'].map(id => ({ media_id: id, kind: 'image', local_path: '/tmp/' + id + '.png', preview_variant: 'thumb' })) });
  await page.saveProjectNoteImages();
  assert.deepEqual(downloads, ['image-one', 'image-two', 'image-three']);
  assert.deepEqual(saved, ['/tmp/original-image-one.png', '/tmp/original-image-three.png']);
  assert.equal(page.data.error, '已保存 2 张，1 张未能保存，请重试。');
  assert.deepEqual(toasts, []);
  assert.equal(page.data.noteActionBusy, false);
  downloads.length = 0;
  await page.saveProjectNoteImages();
  assert.deepEqual(downloads, ['image-two'], '重试只补失败的那一张');
  assert.equal(page.data.error, '');
  assert.equal(page.data.notice, '图片已保存到相册。');
  downloads.length = 0;
  await page.saveProjectNoteImages();
  assert.deepEqual(downloads, ['image-one', 'image-two', 'image-three'], '全部存完后再次点击，按用户的操作重新保存全部图片');
});

test('images added after a failed save are saved together with the failed one on retry', async () => {
  const saved = [], downloads = []; let firstSave = true;
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_project, id) => { downloads.push(id); if (id === 'image-one' && firstSave) throw new Error('固定版本素材加载失败'); return '/tmp/original-' + id + '.png'; },
  }, { saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.success(); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor',
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' }] });
  await page.saveProjectNoteImages();
  assert.equal(page.data.error, '1 张未能保存，请重试。');
  firstSave = false;
  page.setData({ noteMedia: page.data.noteMedia.concat([{ media_id: 'image-two', kind: 'image', local_path: '/tmp/thumb-two.png', preview_variant: 'thumb' }]) });
  downloads.length = 0;
  await page.saveProjectNoteImages();
  assert.deepEqual(downloads, ['image-one', 'image-two'], '失败的那张和之后新加的图片都保存');
  assert.deepEqual(saved, ['/tmp/original-image-one.png', '/tmp/original-image-two.png']);
  assert.equal(page.data.error, '');
  assert.equal(page.data.notice, '已保存 2 张图片到相册。');
});

test('a save cut short by leaving the page retries only the images not yet saved', async () => {
  const saved = [], downloads = [], pending = new Map();
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: (_project, id) => { downloads.push(id); return new Promise((resolve, reject) => { pending.set(id, { resolve, reject }); }); },
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [], versions: [] }),
  }, { saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.success(); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', note: { note_id: 'note-one', revision: 1 }, noteBody: '正文',
    noteMedia: ['image-one', 'image-two', 'image-three'].map(id => ({ media_id: id, kind: 'image', local_path: '/tmp/' + id + '.png', preview_variant: 'thumb' })) });
  const saving = page.saveProjectNoteImages();
  pending.get('image-one').resolve('/tmp/original-image-one.png');
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(downloads, ['image-one', 'image-two']);
  // 切后台超过 5 秒，微信会中断进行中的下载（fail interrupted）。
  page.onHide();
  pending.get('image-two').reject(new Error('downloadFile:fail interrupted'));
  await saving;
  assert.deepEqual(saved, ['/tmp/original-image-one.png'], '离开页面后不再继续写相册');
  await page.onShow();
  assert.equal(page.data.noteActionBusy, false);
  downloads.length = 0;
  const again = page.saveProjectNoteImages();
  assert.deepEqual(downloads, ['image-two'], '保存是逐张进行的');
  pending.get('image-two').resolve('/tmp/original-image-two.png');
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(downloads, ['image-two', 'image-three'], '重试只补没存进去的，已成功的不再重复保存');
  pending.get('image-three').resolve('/tmp/original-image-three.png');
  await again;
  assert.deepEqual(saved, ['/tmp/original-image-one.png', '/tmp/original-image-two.png', '/tmp/original-image-three.png']);
  assert.equal(page.data.notice, '已保存 2 张图片到相册。');
});

test('denied album permission stops saving note images and points to settings', async () => {
  const saved = [], modals = []; let opened = 0;
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async () => '/tmp/original.png',
  }, {
    saveImageToPhotosAlbum(options) { saved.push(options.filePath); options.fail({ errMsg: 'saveImageToPhotosAlbum:fail auth deny' }); },
    showModal(options) { modals.push(options); options.success({ confirm: true }); },
    openSetting() { opened++; },
  });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', noteMedia: [
    { media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' },
    { media_id: 'image-two', kind: 'image', local_path: '/tmp/thumb-two.png', preview_variant: 'thumb' },
  ] });
  await page.saveProjectNoteImages();
  assert.equal(saved.length, 1, '没有权限时不再逐张尝试');
  assert.equal(modals.length, 1);
  assert.equal(modals[0].confirmText, '去设置');
  assert.equal(opened, 1);
  assert.equal(page.data.noteActionBusy, false);
  assert.match(page.data.error, /相册权限/);
});

test('a retry whose images are no longer in the note saves every current image', async () => {
  const downloads = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (_project, id) => { downloads.push(id); return '/tmp/original-' + id + '.png'; },
  }, { saveImageToPhotosAlbum(options) { options.success(); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true;
  // 上次失败的那张已经被移出笔记，剩下的是上次存过的。
  page._noteImageSaveRest = { all: ['image-one', 'failed-one'], rest: new Set(['failed-one']) };
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor',
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' }] });
  await page.saveProjectNoteImages();
  assert.deepEqual(downloads, ['image-one'], '没有可补的图片时退回按全部保存，而不是静默不动');
  assert.equal(page.data.notice, '图片已保存到相册。');
});

test('saving images again after the last write finished while off-page saves every image', async () => {
  const saved = []; let finishAlbum;
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async () => '/tmp/original-one.png',
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [], versions: [] }),
  }, { saveImageToPhotosAlbum(options) { finishAlbum = () => { saved.push(options.filePath); options.success(); }; } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', note: { note_id: 'note-one', revision: 1 }, noteBody: '正文',
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' }] });
  let saving = page.saveProjectNoteImages();
  await new Promise(resolve => setImmediate(resolve));
  page.onHide();
  finishAlbum();
  await saving;
  assert.deepEqual(saved, ['/tmp/original-one.png'], '相册写入在页面隐藏后才返回，这一张已经存进去');
  await page.onShow();
  saving = page.saveProjectNoteImages();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(typeof finishAlbum, 'function', '最后一张已在别处写完相册，再次点击按用户的操作重新保存');
  finishAlbum();
  await saving;
  assert.deepEqual(saved, ['/tmp/original-one.png', '/tmp/original-one.png']);
  assert.equal(page.data.notice, '图片已保存到相册。');
});

test('note media hydration downloads thumbnails first and videos last', async () => {
  const order = [];
  const note = { project_id: 'project-one', note_id: 'note-one', revision: 1, title: '方案', body: '正文', body_format: 'plain',
    media_ids: ['video-one', 'document-one', 'image-one'],
    media: [{ media_id: 'video-one', kind: 'video' }, { media_id: 'document-one', kind: 'document', mime: 'application/pdf' }, { media_id: 'image-one', kind: 'image' }] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: (_project, id, variant) => new Promise(resolve => { order.push([id, variant || '']); setImmediate(() => resolve('/tmp/' + id)); }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  for (let i = 0; i < 30 && page.data.noteMedia.some(item => !item.local_path); i++) await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(order, [['image-one', 'thumb'], ['document-one', ''], ['video-one', '']]);
  assert.deepEqual(Array.from(page.data.noteMedia, item => item.media_id), ['video-one', 'document-one', 'image-one'], '显示顺序仍按附件顺序');
  assert.equal(page.data.noteMedia.every(item => item.local_path), true);
});

test('hiding the page while saving note images releases the action lock on return', async () => {
  let finishDownload;
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: () => new Promise(resolve => { finishDownload = resolve; }),
    getProjectNoteProject: async () => ({ project: { project_id: 'project-one' }, notes: [], versions: [] }),
  }, { saveImageToPhotosAlbum() { assert.fail('页面已隐藏，不应再写相册'); } });
  page._token = 'session-token'; page._epoch = 1; page._visible = true; page._loaded = true;
  page.setData({ selectedProject: { project_id: 'project-one' }, pageView: 'editor', note: { note_id: 'note-one', revision: 1 }, noteBody: '正文',
    noteMedia: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/thumb-one.png', preview_variant: 'thumb' }] });
  const pending = page.saveProjectNoteImages();
  assert.equal(page.data.noteActionBusy, true);
  page.onHide();
  finishDownload('/tmp/original-one.png');
  await pending;
  await page.onShow();
  assert.equal(page.data.busy, false);
  assert.equal(page.data.noteActionBusy, false, '回到前台后操作菜单不应一直灰着');
  page.openNoteMore();
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.noteMenu.map(item => [item.key, !!item.disabled]))), [['text', false], ['images', false]]);
  page.closeNoteMore();
  assert.equal(page.data.noteMenuOpen, false, '点遮罩应能收起菜单');
});

test('a thumbnail loaded during a save stays after the save finishes', async () => {
  let finishDownload, finishSave;
  const note = { project_id: 'project-one', note_id: 'note-one', revision: 1, title: '方案', body: '正文', body_format: 'plain', media_ids: ['image-one'], media: [{ media_id: 'image-one', kind: 'image' }] };
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: () => new Promise(resolve => { finishDownload = resolve; }),
    saveProjectNote: (_id, draft) => new Promise(resolve => { finishSave = () => resolve({ ...draft, project_id: 'project-one', note_id: 'note-one', revision: 2 }); }),
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one' }, notes: [note], versions: [] }, '', null, null, 'editor');
  page.setNoteTitle({ detail: { value: '新标题' } });
  const saving = page.saveProjectNote();
  finishDownload('/tmp/thumb-one.png');
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/thumb-one.png');
  finishSave();
  await saving;
  assert.equal(page.data.note.revision, 2);
  assert.equal(page.data.noteMedia[0].local_path, '/tmp/thumb-one.png', '保存完成后缩略图不应退回占位');
  assert.equal(page.data.noteMedia[0].preview_loading, false);
  assert.equal(page.hasUnsavedChanges(), false);
});

test('a failed photo restores its position after the note is saved and reopened', async () => {
  const { page, requests } = noteUploadHarness();
  const pending = page.uploadNoteMedia(selectedImages('a', 'b'));
  requests[0].fail(new Error('offline'));
  requests[1].complete('image-b');
  await pending;
  page.adoptMediaFailureQueue('note-1');
  page._selectedNoteID = 'note-1';
  page.applyProjectDetail({ project: { project_id: 'p' }, notes: [
    { note_id: 'note-1', revision: 1, title: '方案', body: '正文', body_format: 'plain', media_ids: ['image-b'], cover_media_id: 'image-b' },
  ], versions: [] }, '', null, null, 'editor');
  const retry = page.retryNoteMediaFailure({ currentTarget: { dataset: { path: '/tmp/a.jpg' } } });
  requests[2].complete('image-a');
  await retry;
  assert.deepEqual(Array.from(page.noteDraft().media_ids), ['image-a', 'image-b']);
  // 只有图片的纯文字笔记重新打开后是图文布局：封面跟着第一张图走（见 utils/project-note-layout.js），补回的那张排在了最前。
  assert.equal(page.data.noteLayout, 'gallery');
  assert.equal(page.noteDraft().cover_media_id, 'image-a');
  assert.equal(page.data.mediaUploadFailures.length, 0);
});

test('both project media API builds make the native task available for cancellation', async () => {
  for (const extension of ['js', 'ts']) {
    let aborted = false;
    const { api } = loadAPI({
      uploadFile(options) {
        return { abort() { aborted = true; options.fail({ errMsg: 'uploadFile:fail abort' }); } };
      },
    }, extension);
    const pending = api.uploadProjectNoteMedia('project-one', '/tmp/a.jpg', '', task => task.abort());
    await assert.rejects(pending, { networkError: true, errMsg: 'uploadFile:fail abort' });
    assert.equal(aborted, true);
  }
});

test('authorized project note body is available before a slow image and uses a preview variant', async () => {
  let finish;
  const requested = [];
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => ({
      share: { share_id: 'share-one' },
      version: { version_id: 'version-one', title: '图文', body_format: 'plain', body: '优先显示正文', media: [{ media_id: 'image-one', kind: 'image' }] },
    }),
    downloadSharedProjectNoteMedia: (_share, id, _identity, _versionID, variant) => { requested.push([id, variant]); return new Promise(resolve => { finish = resolve; }); },
  });
  page.onLoad({ pns: 'private-share-one' });
  const pending = page.loadShared();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(page.data.loading, false);
  assert.equal(page.data.view.version.body, '优先显示正文');
  assert.deepEqual(requested, [['image-one', 'preview']]);
  finish('/tmp/preview.png');
  await pending;
  assert.equal(page.data.media[0].local_path, '/tmp/preview.png');
});

test('private media variants sign the full URL while original media remains compatible', async () => {
  const { api, calls } = loadAPI();
  await api.downloadProjectNoteMedia('project-one', 'image-one', 'thumb');
  await api.downloadSharedProjectNoteMedia('share-one', 'image-one', null, '', 'preview');
  await api.downloadSharedProjectNoteMedia('share-one', 'image-one');
  assert.match(calls[0].options.header.signedPath, /\/image-one\?variant=thumb$/);
  assert.match(calls[1].options.header.signedPath, /\/image-one\?variant=preview$/);
  assert.match(calls[2].options.header.signedPath, /\/image-one$/);
});

test('scrolling the project detail loads thumbnails for visible notes beyond the first six', async () => {
  const downloads = [];
  const page = pageHarness('projectnotes', {
    downloadProjectNoteMedia: async (project, id, variant) => { downloads.push([project, id, variant]); return '/tmp/' + id; },
  }, {
    createSelectorQuery() { return { selectAll() { return this; }, fields(_fields, callback) { this.callback = callback; return this; }, exec() { this.callback([{ top: 30, bottom: 100, dataset: { id: 'note-7' } }]); } }; },
  });
  page._token = 'session-token'; page._epoch = 1; page._visible = true; page._projectRequest = 1;
  page.setData({ pageView: 'detail', selectedProject: { project_id: 'project-one' }, notes: Array.from({ length: 7 }, (_, index) => ({ note_id: 'note-' + (index + 1), preview_media_id: 'image-' + (index + 1) })) });
  page.onPageScroll({ scrollTop: 1400 });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(downloads, [['project-one', 'image-7', 'thumb']]);
  assert.equal(page.data.notes[6].preview_path, '/tmp/image-7');
});

test('clicking the shared preview requests the original with authorization', async () => {
  const downloads = [], opened = [];
  const page = pageHarness('projectnoteview', {
    downloadSharedProjectNoteMedia: async (token, id, identity, versionID, variant) => { downloads.push({ token, id, identity, versionID, variant }); return '/tmp/original.jpg'; },
  }, { previewImage: options => opened.push(options.current) });
  page.onLoad({ pns: 'private-share-one' }); page._accountToken = 'session-token'; page._epoch = 1; page._accessVerified = true;
  page.setData({ view: { version: { version_id: 'version-one' } }, media: [{ media_id: 'image-one', kind: 'image', local_path: '/tmp/preview.jpg' }] });
  await page.openImage({ currentTarget: { dataset: { id: 'image-one' } } });
  assert.equal(downloads.length, 1);
  assert.equal(downloads[0].token, 'private-share-one');
  assert.equal(downloads[0].id, 'image-one');
  // 点开的是原图：不带预览变体，但要带当前账号、操作号与展示版本。
  assert.equal(downloads[0].variant, undefined);
  assert.equal(downloads[0].identity.actor_id, 101);
  assert.match(downloads[0].identity.operation_id, /^project-note-open-image-/);
  assert.equal(downloads[0].versionID, 'version-one');
  assert.deepEqual(opened, ['/tmp/original.jpg']);
});

test('shared reader loads only the visible gallery slide and fetches its next slide on swipe', async () => {
  const downloads = [];
  let rows = [{ top: 100, bottom: 500, dataset: { gallery: 'note-gallery-0' } }];
  const media = ['image-a', 'image-b', 'image-c'].map(media_id => ({ media_id, kind: 'image' }));
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => ({ share: { share_id: 'share-one' }, version: { version_id: 'version-one', body_format: 'plain', body: '正文', media } }),
    downloadSharedProjectNoteMedia: async (_share, id) => { downloads.push(id); return '/tmp/' + id; },
  }, {
    createSelectorQuery() {
      return { selectAll() { return this; }, fields(_fields, callback) { this.callback = callback; return this; }, exec() { this.callback(rows); } };
    },
  });
  page.onLoad({ pns: 'private-share-one' });
  await page.loadShared();
  assert.deepEqual(downloads, ['image-a']);
  await page.onNoteGalleryChange({ currentTarget: { dataset: { key: 'note-gallery-0' } }, detail: { current: 1 } });
  assert.deepEqual(downloads, ['image-a', 'image-b']);
  assert.equal(page.data.media[1].local_path, '/tmp/image-b');
  rows = [{ top: 2000, bottom: 2400, dataset: { gallery: 'note-gallery-0' } }];
  await page.onNoteGalleryChange({ currentTarget: { dataset: { key: 'note-gallery-0' } }, detail: { current: 2 } });
  assert.deepEqual(downloads, ['image-a', 'image-b']);
});

test('an existing draft prefers the exact single-note request and ignores a slower previous tap', async () => {
  const pending = new Map(), calls = [];
  const project = { project_id: 'project-one', name: '项目' };
  const notes = ['one', 'two'].map(note_id => ({ project_id: project.project_id, note_id, title: note_id, body: '旧正文', body_format: 'plain' }));
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => { calls.push('detail'); return { project, notes, versions: [] }; },
    getProjectNote: (projectID, noteID) => { calls.push([projectID, noteID]); return new Promise(resolve => pending.set(noteID, resolve)); },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes, versions: [] });
  const first = page.selectNote({ detail: { value: 0 } });
  const second = page.selectNote({ detail: { value: 1 } });
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, [['project-one', 'one'], ['project-one', 'two']]);
  pending.get('two')({ ...notes[1], body: '第二篇新正文' });
  await second;
  pending.get('one')({ ...notes[0], body: '慢速第一篇' });
  await first;
  assert.equal(page.data.pageView, 'editor');
  assert.equal(page.data.note.note_id, 'two');
  assert.equal(page.data.noteBody, '第二篇新正文');
});

test('reader first-screen fallback is bounded and scroll brings an offscreen image into the queue', async () => {
  let rows = [];
  const ids = ['image-a', 'image-b', 'image-c', 'image-d'];
  const downloads = [];
  const body = JSON.stringify({ schema: 1, blocks: ids.flatMap(media_id => [{ kind: 'paragraph', text: media_id }, { kind: 'image', media_id }]) });
  const makeQuery = () => ({ selectAll() { return this; }, fields(_fields, callback) { this.callback = callback; return this; }, exec() { this.callback(rows); } });
  const page = pageHarness('projectnoteview', {
    getSharedProjectNote: async () => ({ share: { share_id: 'share-one' }, version: { version_id: 'v', body_format: 'article_v2', body, media: ids.map(media_id => ({ media_id, kind: 'image' })) } }),
    downloadSharedProjectNoteMedia: async (_share, id) => { downloads.push(id); return '/tmp/' + id; },
  }, { createSelectorQuery: makeQuery });
  page.onLoad({ pns: 'private-share-one' });
  await page.loadShared();
  assert.deepEqual(downloads, ids.slice(0, 2));
  rows = [{ top: 80, bottom: 250, dataset: { id: 'image-d' } }, { top: 2400, bottom: 2550, dataset: { id: 'image-c' } }];
  page.onPageScroll();
  await new Promise(resolve => setTimeout(resolve, 110));
  assert.deepEqual(downloads, ['image-a', 'image-b', 'image-d']);
  await page.loadReaderMediaItem({ currentTarget: { dataset: { id: 'image-c' } } });
  assert.deepEqual(downloads, ['image-a', 'image-b', 'image-d', 'image-c']);
});

test('a stale or mismatched single-note result cannot reopen an editor after leaving the project', async () => {
  let finish;
  const project = { project_id: 'project-one', name: '项目' };
  const note = { project_id: project.project_id, note_id: 'one', title: '一', body: '正文', body_format: 'plain' };
  const page = pageHarness('projectnotes', { getProjectNote: () => new Promise(resolve => { finish = resolve; }) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes: [note] });
  let pending = page.selectNote({ detail: { value: 0 } });
  await new Promise(resolve => setImmediate(resolve));
  finish({ ...note, project_id: 'other', body: '不同项目的正文' });
  await pending;
  assert.equal(page.data.pageView, 'detail');
  assert.match(page.data.error, /信息不匹配/);

  pending = page.selectNote({ detail: { value: 0 } });
  await new Promise(resolve => setImmediate(resolve));
  await page.handleBack();
  finish({ ...note, body: '迟到正文' });
  await pending;
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.noteBody, '');
  assert.equal(page.data.noteOpenID, '');
});

test('single-note 404 rechecks project access without opening another draft', async () => {
  const project = { project_id: 'project-one', name: '项目' };
  const note = { project_id: project.project_id, note_id: 'one', title: '一', body: '正文', body_format: 'plain' };
  let detailCalls = 0;
  const page = pageHarness('projectnotes', {
    getProjectNote: async () => { throw Object.assign(new Error('笔记已删除'), { statusCode: 404 }); },
    getProjectNoteProject: async () => { detailCalls++; return { project, notes: [] }; },
  });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project, notes: [note] });
  await page.selectNote({ detail: { value: 0 } });
  assert.equal(detailCalls, 1);
  assert.equal(page.data.pageView, 'detail');
  assert.match(page.data.error, /笔记已删除/);
  assert.equal(page.data.noteOpenID, '');
});

test('styled adopted video note can change a paragraph piecewise, discard changes or save and reopen without altering the original version', async () => {
  const video = { kind: 'video', media_id: 'adopted-video' };
  // 块级样式让分块编辑器不接管这篇笔记，正文只能逐段修改并原样保留排版。
  const paragraph = { kind: 'paragraph', text: '旧灯位', style: { align: 'center' } };
  const body = JSON.stringify({ schema: 1, blocks: [video, paragraph] });
  const fixed = { project_id: 'project-one', note_id: 'n', title: '庭院', body, body_format: 'article_v2',
    media_ids: ['adopted-video'], cover_media_id: 'cover', revision: 3 };
  let note = { ...fixed };
  const project = { project_id: fixed.project_id };
  const page = memberManagementPage({
    getProjectNoteProject: async () => ({ project, notes: [note] }),
    saveProjectNote: async (_, input) => {
      assert.equal(input.expected_revision, note.revision);
      note = { ...note, ...input, revision: note.revision + 1 };
      return note;
    },
  });
  page._selectedNoteID = note.note_id;
  page.applyProjectDetail({ project, notes: [note] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, true);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.editableNoteTexts)), [{ index: 1, text: '旧灯位' }]);
  const edit = () => page.editStructuredText({ currentTarget: { dataset: { index: 1 } }, detail: { value: '灯位移到西墙' } });
  edit();
  assert.equal(page.hasUnsavedChanges(), true);
  page.restoreLoadedForms();
  assert.equal(page.noteDraft().body, body);
  assert.deepEqual(JSON.parse(JSON.stringify(page.data.editableNoteTexts)), [{ index: 1, text: '旧灯位' }]);
  edit();
  await page.persistNote(true);
  assert.equal(page.data.noteBody, body.replace('旧灯位', '灯位移到西墙'));
  page._nextPageView = 'editor';
  await page.openProject(project.project_id, 1);
  const draft = page.noteDraft();
  assert.deepEqual(JSON.parse(draft.body).blocks, [video, { ...paragraph, text: '灯位移到西墙' }]);
  assert.deepEqual(Array.from(draft.media_ids), ['adopted-video']);
  assert.equal(draft.cover_media_id, 'cover');
  assert.equal(draft.expected_revision, 4);
  assert.equal(fixed.body, body);
});

test('unstyled adopted video note edits through the block editor and keeps its video and cover', async () => {
  const video = { kind: 'video', media_id: 'adopted-video' };
  const body = JSON.stringify({ schema: 1, blocks: [video, { kind: 'paragraph', text: '旧灯位' }] });
  const fixed = { project_id: 'project-one', note_id: 'n', title: '庭院', body, body_format: 'article_v2',
    media_ids: ['adopted-video'], cover_media_id: 'cover', revision: 3 };
  let note = { ...fixed };
  const project = { project_id: fixed.project_id };
  const page = memberManagementPage({
    getProjectNoteProject: async () => ({ project, notes: [note] }),
    saveProjectNote: async (_, input) => {
      note = { ...note, ...input, revision: note.revision + 1 };
      return note;
    },
  });
  page._selectedNoteID = note.note_id;
  page.applyProjectDetail({ project, notes: [note] }, '', null, null, 'editor');
  assert.equal(page.data.bodyReadOnly, false);
  assert.deepEqual(Array.from(page.data.editableNoteTexts), []);
  const edit = () => page.setNoteBlockText({ currentTarget: { dataset: { index: 1 } }, detail: { value: '灯位移到西墙' } });
  edit();
  assert.equal(page.hasUnsavedChanges(), true);
  page.restoreLoadedForms();
  assert.equal(page.noteDraft().body, body);
  edit();
  await page.persistNote(true);
  page._nextPageView = 'editor';
  await page.openProject(project.project_id, 1);
  const draft = page.noteDraft();
  assert.deepEqual(JSON.parse(draft.body).blocks, [{ ...video, caption: '' }, { kind: 'paragraph', text: '灯位移到西墙' }]);
  assert.deepEqual(Array.from(draft.media_ids), ['adopted-video']);
  assert.equal(draft.cover_media_id, 'cover');
  assert.equal(draft.expected_revision, 4);
  assert.equal(fixed.body, body);
});

test('a historical project version reads its own collaboration facts outside the project summary', async () => {
  const project = { project_id: 'project-one' };
  const fixed = { ...project, version_id: 'v1', note_id: 'n', body_format: 'plain', body: 'V1' };
  const types = [];
  const page = memberManagementPage({
    getProjectNoteProject: async () => ({ project, feedbacks: [], confirmations: [],
      truncated: { feedbacks: true, resolutions: true, confirmations: true } }),
    getProjectNoteVersion: async () => fixed,
    getProjectNoteHistory: async (_, type, query) => {
      assert.equal(query.version_id, 'v1');
      types.push(type);
      const row = { ...fixed, feedback_id: 'f', confirmation_id: 'c', text: '灯位', reply: '已调整' };
      return { items: [row] };
    },
  });
  page._selectedVersionID = fixed.version_id;
  await page.openProject(project.project_id, 1);
  assert.deepEqual(types.sort(), ['confirmations', 'feedbacks', 'resolutions']);
  assert.equal(page.data.confirmations[0].confirmation_id, 'c');
  assert.equal(page.data.feedbacks[0].resolution_reply, '已调整');
});

test('a failed version history lookup offers retry without reporting an empty result', async () => {
  let fail = true;
  const project = { project_id: 'project-one' };
  const fixed = { ...project, version_id: 'v1', note_id: 'n', body_format: 'plain', body: 'V1' };
  const page = memberManagementPage({
    getProjectNoteProject: async () => ({ project, truncated: { confirmations: true } }),
    getProjectNoteVersion: async () => fixed,
    getProjectNoteHistory: async () => {
      if (fail) throw new Error('断网');
      return { items: [{ version_id: 'v1', confirmation_id: 'c' }] };
    },
  });
  page._selectedVersionID = fixed.version_id;
  await page.openProject(project.project_id, 1);
  assert.equal(page.data.versionView.version_id, 'v1');
  assert.ok(page.data.versionActivityError);
  fail = false;
  await page.retryVersionActivity();
  assert.equal(page.data.versionActivityError, '');
  assert.equal(page.data.confirmations[0].confirmation_id, 'c');
});

test('fixed-version history keeps pagination and record identities within the same version', async () => {
  const project = { project_id: 'project-one' };
  const version = { project_id: project.project_id, note_id: 'n', version_id: 'v1', body_format: 'plain', body: 'V1' };
  const calls = [];
  const page = memberManagementPage({
    getProjectNoteProject: async () => ({ project, truncated: { feedbacks: true } }),
    getProjectNoteVersion: async () => version,
    getProjectNoteHistory: async (_, type, query) => {
      calls.push([type, query.version_id, query.cursor || '']);
      const firstPage = !query.cursor;
      const ids = firstPage ? ['one', 'two'] : ['three'];
      const items = ids.map(id => ({ version_id: 'v1', [type === 'confirmations' ? 'confirmation_id' : 'feedback_id']: id }));
      return { items, next_cursor: firstPage ? 'more' : '' };
    },
  });
  page._selectedVersionID = 'v1';
  await page.openProject(project.project_id, 1);
  assert.equal(page.data.versionActivityMore, true);
  await page.openVersionActivityHistory();
  assert.deepEqual(Array.from(page.data.historyItems, item => item.key), ['one', 'two']);
  await page.loadHistory({ currentTarget: { dataset: { direction: 'next' } } });
  assert.deepEqual(calls.at(-1), ['feedbacks', 'v1', 'more']);
  await page.setHistoryType({ detail: { value: 2 } });
  assert.deepEqual(calls.at(-1), ['confirmations', 'v1', '']);
  await page.handleBack();
  assert.equal(page.data.pageView, 'version');
  assert.equal(page.data.versionView.version_id, 'v1');
});

test('the video add button picks one video and extra picks never reach the upload', async () => {
  const uploads = [], picks = [], toasts = [];
  const page = await videoNotePage({
    uploadProjectNoteMedia: async (_project, path) => { uploads.push(path); return { media_id: 'video-' + uploads.length, kind: 'video' }; },
  }, {
    chooseMedia: options => { picks.push(options); options.success({ tempFiles: [
      { tempFilePath: '/tmp/first.mp4', fileType: 'video', size: 10 },
      { tempFilePath: '/tmp/second.mp4', fileType: 'video', size: 10 },
    ] }); },
    showModal: options => options.success({ confirm: true }),
    showToast: options => toasts.push(options.title),
  });
  page.chooseNoteVideo();
  await settle();
  assert.deepEqual(plain(picks.map(options => options.count)), [1], '相册一次只能选一个视频');
  // 选择器不听 count 时（桩一次返回两个），兜底裁剪只上传第一个并提示。
  assert.deepEqual(plain(uploads), ['/tmp/first.mp4']);
  assert.deepEqual(plain(toasts), ['视频笔记只放 1 个视频']);
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-1']);
  // 已经有视频时再带来两个：确认替换后同样只上传第一个。
  await page.uploadNoteVideo([videoFile('extra-a'), videoFile('extra-b')]);
  assert.deepEqual(plain(uploads), ['/tmp/first.mp4', '/tmp/extra-a.mp4']);
  assert.deepEqual(plain(page.data.noteMedia.map(item => item.media_id)), ['video-2']);
});

test('a tap right after a gallery long press does not open the image viewer', async () => {
  const previews = [];
  const page = pageHarness('projectnotes', {}, { previewImage: options => previews.push(options) });
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({ project: { project_id: 'project-one', name: '张宅', revision: 1 }, versions: [], notes: [
    { note_id: 'n', title: '漫游', body: '说明', body_format: 'plain', revision: 1, media: [{ media_id: 'img', kind: 'image', local_path: '/tmp/img.jpg' }] },
  ] }, '', null, null, 'editor');
  assert.equal(page.data.noteLayout, 'gallery');
  // 长按拖动留下的标记：随后那次点击不当成看大图；再点一次才打开。
  page._galleryLongPressed = true;
  await page.openImage({ currentTarget: { dataset: { id: 'img' } } });
  assert.deepEqual(previews, []);
  await page.openImage({ currentTarget: { dataset: { id: 'img' } } });
  assert.equal(previews.length, 1);
  assert.equal(previews[0].current, '/tmp/img.jpg');
});

test('live share switch off keeps editing and retry checkpoint, actual access failures still lock', async () => {
  for (const [statusCode, message] of [[403, '实时分享未开放'], [403, '机构授权过期'], [401, '请登录']]) {
    let shares = 0, freezes = 0;
    const page = pageHarness('projectnotes', {
      createProjectNote: async (_id, draft) => ({ project_id: 'p', note_id: 'n', revision: 1, ...draft }),
      freezeProjectNoteVersion: async () => {
        freezes++;
        return { project_id: 'p', note_id: 'n', version_id: 'v1', revision: 1, title: '首版', body: '方案正文', body_format: 'plain', media: [], project_snapshot: { name: '', location: '', building_area: 0, floors: 0, style: '' } };
      },
      createProjectNoteShare: async (_id, _expires, _key, mode) => {
        assert.equal(mode, 'live');
        if (!shares++) throw Object.assign(new Error(message), { statusCode, code: statusCode });
        return { share_id: 's1', version_id: 'v1', share_token: 'private-token', is_live: true };
      },
      mutationKey: () => 'send-key',
    });
    page._visible = true; page._token = 'session-token'; page._epoch = 1; page._newNote = true; page.ensureDraftInstance(true);
    page.setData({ pageView: 'editor', selectedProject: { project_id: 'p' }, noteTitle: '首版', noteBody: '方案正文', noteMedia: [] });
    await page.prepareProjectNoteSend();
    assert.equal(page.data.busy, false);
    assert.equal(shares, 1);
    if (message === '实时分享未开放') {
      assert.equal(!!page.data.authorizationDenied, false);
      assert.equal(page.data.noteBody, '方案正文');
      assert.match(page.data.error, /实时分享未开放.*固定版本/);
      assert.ok(!page.data.noteSendReady);
      await page.prepareProjectNoteSend();
      assert.equal(page.data.activeShare.share_id, 's1');
      assert.equal(freezes, 1);
    } else {
      assert.ok(statusCode === 401 ? page.data.loginRequired : page.data.authorizationDenied);
    }
  }
});

test('the designer cannot reset an owner-confirmed project, including a stale status tap', async () => {
  let requests = 0;
  const page = pageHarness('projectnotes', {updateProjectNoteProject: async () => { requests++; return {}; }});
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.applyProjectDetail({project: {project_id:'project-one',revision:4,name:'原项目',status:'confirmed'},notes:[],versions:[]});
  await page.markProjectRevising();
  assert.equal(requests, 0);
  assert.equal(page.data.selectedProject.status, 'confirmed');
});


test('fixed share retry survives a hidden response without releasing a newer request or opening a stale preview', async () => {
  const requests = [], previews = [];
  const project = { project_id: 'project-one' };
  const version = { version_id: 'version-one', note_id: 'note-one', media: [] };
  const page = pageHarness('projectnotes', {
    getProjectNoteProject: async () => ({ project, notes: [], versions: [version] }),
    listProjectJoinRequests: async () => ({ items: [] }),
    mutationKey: () => 'share-' + requests.length,
    createProjectNoteShare: (...args) => new Promise(resolve => requests.push({ args, resolve })),
  }, { navigateTo: ({ url }) => previews.push(url) });
  Object.assign(page, { _visible: true, _loaded: true, _epoch: 1, _token: 'session-token' });
  page.setData({ pageView: 'version', selectedProject: project, frozenVersion: version, loading: false });
  const first = page.createProjectNoteShare();
  assert.equal(requests.length, 1);
  page.onHide();
  await page.onShow();
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.busy, false);
  const retry = page.createProjectNoteShare();
  assert.equal(requests.length, 2);
  assert.deepEqual(requests[1].args, requests[0].args);
  assert.equal(requests[1].args[0], version.version_id);
  assert.equal(requests[1].args[3], 'fixed');
  requests[0].resolve({ share_id: 'obsolete', version_id: version.version_id, share_token: '' });
  await first;
  assert.equal(page.data.busy, true);
  assert.equal(page.data.activeShare, null);
  assert.equal(page.data.error, '');
  assert.deepEqual(previews, []);
  requests[1].resolve({ share_id: 'fresh', version_id: version.version_id, share_token: 'fresh-link' });
  await retry;
  assert.equal(page.data.busy, false);
  assert.equal(page.data.activeShare.share_id, 'fresh');
  assert.equal(page.data.activeShare.share_token, 'fresh-link');
  assert.deepEqual(previews, ['/pages/projectnoteview/projectnoteview?pns=fresh-link']);
});
