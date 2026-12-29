'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

function pageAt(file, api = {}, bridge = {}) {
  const source = path.join(__dirname, '../miniprogram/pages', file + '.js');
  const storage = { token: 'account-A' };
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
    ...bridge,
  };
  let page;
  vm.runInNewContext(fs.readFileSync(source, 'utf8'), {
    Page: definition => { page = definition; }, wx, exports: {}, console, setTimeout, clearTimeout,
    require(id) {
      if (id === '../../utils/phase3-api') return api;
      return require(path.resolve(path.dirname(source), id));
    },
  }, { filename: source });
  page.setData = (patch, done) => { Object.assign(page.data, patch); done?.(); };
  page._token = storage.token;
  page._visible = true;
  page._epoch = 1;
  return page;
}

// d69e6f96: compare both representations so a fallback cannot leak through
// the JSON passed for signing or the object handed to wx.request.
test('template submission keeps default tool text out of both request bodies', async () => {
  const requests = [], signatures = [];
  const page = pageAt('generatedetails/generatedetails', {}, {
    showLoading() {}, hideLoading() {}, showToast() {}, request: opts => requests.push(opts),
  });
  page.getAuthHeaders = async (body, endpoint) => { signatures.push([body, endpoint]); return {}; };
  page.setData({
    publishForm: { name: '庭院方案', mainTab: 'villa', subTab: 'front', isFree: false, price: 20 },
    subTabs: [{ value: 'front' }], thirdTabs: [],
  });
  for (const [user_prompt, expected] of [[undefined, ''], ['', ''], ['  北向庭院  ', '北向庭院']]) {
    page.setData({ taskData: { id: 71, prompt: '工具专用默认词', user_prompt, imageUrl: 'https://example.invalid/work.jpg' } });
    await page.submitPublish();
    const { data, method, url } = requests.at(-1);
    const [body, endpoint] = signatures.at(-1);
    assert.equal(method, 'POST');
    assert.equal(endpoint, '/api/v1/miniprogram/templates');
    assert.equal(new URL(url).pathname, endpoint);
    assert.equal(data.prompt, expected);
    assert.equal(data.original_task_id, 71);
    assert.equal(data.price, 20);
    assert.equal(data.category, 'front');
    assert.equal(JSON.stringify(data), body);
    assert.ok(!body.includes('工具专用默认词'));
  }
  assert.equal(requests.length, 3);
  assert.equal(signatures.length, 3);
});

// b65c0865: exercise the list response, not the display map in isolation.
test('import history distinguishes failed storage, partial pages and incomplete galleries', async () => {
  const failures = [
    ['private_storage_required', '私有访问', '联系管理员'],
    ['invalid_xhs_response', '完整图文', '手动上传'],
    ['xhs_gallery_incomplete', '图集', '手动上传'],
    ['xhs_page_fetch_failed', '页面', '重试'],
    ['xhs_unknown_source', '类型', '不支持'],
  ];
  const items = failures.map(([error_code], i) => ({
    import_id: 'job-' + i, status: 'failed', platform: 'xiaohongshu', error_code,
  }));
  const page = pageAt('contentworkbench/contentworkbench', { listImports: async () => ({ items }) });
  page.setData({ importEnabled: true, importServiceEnabled: true });
  await page.refreshImports(page._epoch);
  assert.equal(page.data.imports.length, failures.length);
  for (const [i, [code, reason, next]] of failures.entries()) {
    const row = page.data.imports[i];
    assert.equal(row.error_code, code);
    assert.equal(row.status, 'failed');
    assert.ok(row.error_text.includes(reason) && row.error_text.includes(next), code + ' → ' + row.error_text);
  }
});

const projectFile = 'projectnotes/projectnotes-core';
const project = { project_id: 'project-a', name: '庭院项目' };
const fixed = { version_id: 'version-a', note_id: 'note-a', revision: 3 };

// 36a15cd4 and 128c0685: the missing local token only blocks preview.
test('a missing private share token does not put the project detail into an error state', () => {
  const page = pageAt(projectFile);
  const detail = { project, versions: [fixed], shares: [{ version_id: fixed.version_id, share_id: 'share-a' }] };
  page.applyProjectDetail(detail, '', null, null, 'detail');
  assert.equal(page.data.activeShare.share_id, 'share-a');
  assert.equal(page.data.error, '');
});

test('a fixed version with no local share token has one recovery message', () => {
  const page = pageAt(projectFile, { listProjectJoinRequests: async () => ({ items: [] }), listProjectInvitations: async () => ({ items: [] }) });
  page._targetVersionID = fixed.version_id;
  page.applyProjectDetail({ project, shares: [{ share_id: 'share-a', version_id: fixed.version_id }] }, '', fixed, null, 'version');
  assert.ok(page.data.error.includes('重新生成分享'));
  assert.equal(page.data.historyNotice, '');
});

test('invitation retry copies exactly one encoded link and keeps one active row', async () => {
  const copies = [], keys = [];
  const page = pageAt(projectFile, {
    mutationKey: () => 'invite-' + keys.length,
    async createProjectInvitation(projectID, expires_at, key) {
      keys.push([projectID, key, expires_at]);
      if (keys.length === 1) throw new Error('lost response');
      return { invitation_id: 'inv-a', invitation_token: 'A /+&?', expires_at };
    },
  }, { setClipboardData: ({ data }) => copies.push(data) });
  page.setData({ selectedProject: project, memberInvitations: [{ invitation_id: 'inv-a' }] });
  await page.createProjectInvitation();
  assert.equal(copies.length, 0);
  await page.createProjectInvitation();
  assert.equal(keys.length, 2);
  assert.deepEqual(keys[0], keys[1]);
  assert.equal(page.data.memberInvitations.length, 1);
  assert.deepEqual(copies, ['/pages/projectinvite/projectinvite?pni=A%20%2F%2B%26%3F']);
  assert.equal(page.data.memberInvitationPath, copies[0]);
});

test('a version share opens its own preview exactly once and never opens a missing token', async () => {
  const opened = [], calls = [];
  const page = pageAt(projectFile, {
    mutationKey: () => 'share-attempt',
    async createProjectNoteShare(version, expires, key, mode) {
      calls.push({ version, mode });
      return { share_id: 'share-a', share_token: calls.length === 1 ? '' : 'A /+&?' };
    },
  }, { navigateTo: ({ url }) => opened.push(url) });
  page.setData({ frozenVersion: fixed });
  await page.createProjectNoteShare();
  assert.equal(opened.length, 0);
  assert.ok(page.data.error);
  await page.createProjectNoteShare();
  assert.deepEqual(opened, ['/pages/projectnoteview/projectnoteview?pns=A%20%2F%2B%26%3F']);
  assert.deepEqual(calls, [1, 2].map(() => ({ version: fixed.version_id, mode: 'fixed' })));
});

// e457c75d: recreate the page, carrying only the device storage across opens.
test('private preview recovers only the matching share and forgets a revoked link', async () => {
  const storage = { token: 'account-A' };
  const bridge = {
    getStorageSync: key => storage[key],
    setStorageSync: (key, value) => { storage[key] = value; },
  };
  const revoked = [];
  const api = {
    mutationKey: () => 'share-recovery',
    createProjectNoteShare: async () => ({ share_id: 'share-a', share_token: 'local-recovery' }),
    revokeProjectNoteShare: async id => { revoked.push(id); },
  };
  const creator = pageAt(projectFile, api, bridge);
  creator.setData({ frozenVersion: fixed });
  await creator.createProjectNoteShare();
  const reopen = id => {
    const page = pageAt(projectFile, api, bridge);
    page.applyProjectDetail({ project, versions: [fixed], shares: [{ version_id: fixed.version_id, share_id: id }] }, '', null, null, 'detail');
    return page;
  };
  assert.equal(reopen('share-b').data.activeShare.share_token, undefined);
  const restored = reopen('share-a');
  assert.equal(restored.data.activeShare.share_token, 'local-recovery');
  await restored.revokeProjectNoteShare();
  assert.deepEqual(revoked, ['share-a']);
  assert.equal(reopen('share-a').data.activeShare.share_token, undefined);
});

// aefb0d98 and 549142bf: an approved member enters the reader, not the
// designer's editor. Losing visibility or changing accounts cancels the jump.
test('invitation auto-opens only the approved project for the same visible account', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const opened = [];
  for (const scenario of ['pending', 'hidden', 'switched', 'approved']) {
    let token = 'account-A';
    const page = pageAt('projectinvite/projectinvite', {
      mutationKey: () => 'request-invite',
      applyProjectInvitation: async () => ({ status: scenario === 'pending' ? 'pending' : 'approved', project_id: 'A /+&?' }),
    }, { getStorageSync: () => token, navigateTo: ({ url }) => opened.push(url) });
    page._invitationToken = 'invitation-a';
    page._accountToken = token;
    await page.applyInvitation();
    assert.equal(page.data.requestStatus, scenario === 'pending' ? 'pending' : 'approved');
    if (scenario === 'hidden') page.onHide();
    if (scenario === 'switched') token = 'account-B';
    t.mock.timers.tick(1000);
    if (scenario !== 'approved') assert.deepEqual(opened, []);
  }
  assert.deepEqual(opened, ['/pages/projectnoteview/projectnoteview?project_id=A%20%2F%2B%26%3F']);
});
