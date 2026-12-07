'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');

function pageHarness(api) {
  let definition;
  const storage = { token: 'session-token', userInfo: { id: 7 } };
  const wx = { getStorageSync: key => storage[key] || '', setStorageSync: (key, value) => { storage[key] = value; },
    removeStorageSync: key => { delete storage[key]; }, hideShareMenu() {}, getWindowInfo: () => ({ windowWidth: 375 }) };
  const context = { Page(value) { definition = value; }, wx, require(id) {
    if (id === '../../utils/phase3-api') return api;
    if (id === '../../utils/ai-stream') return { startAIStream: () => ({ abort() {} }) };
    return require(path.resolve(root, 'pages/projectnotes', id + '.js'));
  }, Promise, JSON, Object, String, Number, Date, Map, Set, Error, console, setTimeout, clearTimeout };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8'), context);
  const page = Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values, done) { Object.assign(this.data, values); if (done) done(); } }, definition);
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.setData({ loading: false, pageView: 'members', selectedProject: { project_id: 'project-a' },
    memberInvitation: { invitation_id: 'local-invite', invitation_token: 'local-token' }, memberInvitationPath: '/pages/projectinvite/projectinvite?pni=local-token',
    memberInvitations: [{ invitation_id: 'local-invite' }], noteTitle: '未保存标题', noteBody: '未保存正文' });
  page._invitationAttempt = { projectID: 'project-a', key: 'unconfirmed-invitation-key' };
  return { page, storage };
}

function tapBulkAction(page) {
  const template = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  const action = template.match(/bindtap="(revokeAllProjectInvitations)"/);
  assert.ok(action, 'the member view must expose the bulk action');
  const index = action.index, rowStart = template.lastIndexOf('<view', index);
  assert.doesNotMatch(template.slice(rowStart, index), /wx:if/, 'bulk revoke must remain available when the loaded invitation list is empty');
  return page[action[1]]();
}

for (const loadedCount of [0, 1, 100]) test(`bulk action makes one project request regardless of loaded invite count: ${loadedCount}`, async () => {
  const calls = []; let complete;
  const { page } = pageHarness({
    revokeAllProjectInvitations: id => { calls.push(id); return new Promise(resolve => { complete = resolve; }); },
    revokeProjectInvitation: () => { throw new Error('must not issue per-item revocations'); },
  });
  page.setData({ memberInvitations: Array.from({ length: loadedCount }, (_, i) => ({ invitation_id: 'loaded-' + i })) });
  const pending = tapBulkAction(page);
  await tapBulkAction(page);
  assert.deepEqual(calls, ['project-a']);
  assert.equal(page.data.busy, true);
  complete({ revoked_count: 101 }); await pending;
  assert.equal(page.data.memberInvitations.length, 0);
  assert.equal(page.data.memberInvitation, null);
  assert.equal(page.data.memberInvitationPath, '');
  assert.equal(page._invitationAttempt, null);
  assert.equal(page.data.busy, false);
  assert.match(page.data.notice, /全部撤销/);
  assert.equal(page.data.noteTitle, '未保存标题');
  assert.equal(page.data.noteBody, '未保存正文');
});

for (const statusCode of [undefined, 500]) test(`a transient bulk failure preserves invitation state and supports an idempotent retry: ${statusCode}`, async () => {
  let calls = 0;
  const { page } = pageHarness({ revokeAllProjectInvitations: async () => { if (++calls === 1) throw Object.assign(new Error('network unavailable'), { statusCode }); return { revoked_count: 0 }; } });
  await tapBulkAction(page);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.memberInvitation.invitation_token, 'local-token');
  assert.equal(page.data.memberInvitations.length, 1);
  assert.match(page.data.error, /network unavailable/);
  assert.equal(page.data.notice, '');
  await tapBulkAction(page);
  assert.equal(calls, 2);
  assert.equal(page.data.memberInvitationPath, '');
  assert.equal(page.data.error, '');
});

for (const stale of ['account', 'actor', 'project', 'generation', 'reload', 'unload']) test(`late bulk response cannot clear newer invitation state after ${stale}`, async () => {
  let complete;
  const { page, storage } = pageHarness({ revokeAllProjectInvitations: () => new Promise(resolve => { complete = resolve; }) });
  const pending = tapBulkAction(page);
  if (stale === 'account') storage.token = 'new-token';
  if (stale === 'actor') storage.userInfo = { id: 8 };
  if (stale === 'project') page.setData({ selectedProject: { project_id: 'project-b' } });
  if (stale === 'generation') page.clearProtected();
  if (stale === 'reload') page._projectRequest = 2;
  if (stale === 'unload') page.onUnload();
  page.setData({ memberInvitation: { invitation_id: 'new-invite', invitation_token: 'new-token' }, memberInvitationPath: '/new-invitation', notice: '新的状态' });
  complete({ revoked_count: 101 }); await pending;
  assert.equal(page.data.memberInvitation.invitation_token, 'new-token');
  assert.equal(page.data.memberInvitationPath, '/new-invitation');
  assert.equal(page.data.notice, '新的状态');
});

for (const statusCode of [401, 403, 404]) test(`confirmed access loss clears protected invitation tokens: ${statusCode}`, async () => {
  const { page } = pageHarness({ revokeAllProjectInvitations: async () => { throw Object.assign(new Error('access denied'), { statusCode }); } });
  page._loaded = true;
  await tapBulkAction(page);
  assert.equal(page.data.memberInvitation, null);
  assert.equal(page.data.memberInvitationPath, '');
  assert.equal(page.data.memberInvitations.length, 0);
  assert.equal(page._invitationAttempt, null);
  assert.equal(page.data.busy, false);
  assert.equal(page.data.loginRequired, statusCode === 401);
  if (statusCode === 404) {
    assert.equal(page.data.selectedProject, null);
    assert.equal(page._loaded, false);
    assert.equal(page.data.projectLoadFailed, true);
    assert.equal(page.data.noteBody, '');
  } else {
    assert.equal(page.data.authorization, null);
    assert.equal(page.data.authorizationDenied, statusCode === 403);
    assert.equal(page.data.selectedProject.project_id, 'project-a', 'retain scope only behind the gate for a fresh recheck');
    assert.equal(page._loaded, true);
    assert.equal(page.data.noteBody, '未保存正文');
  }
});

test('a pre-revocation invitation list cannot restore revoked links after bulk completion', async () => {
  let listComplete;
  const { page } = pageHarness({
    listProjectJoinRequests: async () => ({ items: [] }),
    listProjectInvitations: () => new Promise(resolve => { listComplete = resolve; }),
    revokeAllProjectInvitations: async () => ({ revoked_count: 101 }),
  });
  const listing = page.loadJoinRequests();
  await tapBulkAction(page);
  listComplete({ items: [{ invitation_id: 'revoked-old-link', status: 'active' }] });
  await listing;
  assert.equal(page.data.memberInvitations.length, 0);
  assert.equal(page.data.memberInvitation, null);
  assert.equal(page.data.requestsLoading, false);
});

for (const extension of ['js', 'ts']) test(`bulk invitation client signs one encoded project action with an empty body: ${extension}`, async () => {
  const calls = [], module = { exports: {} };
  const wx = { getStorageSync: key => key === 'token' ? 'session-token' : 'device-one',
    request(options) { calls.push(options); options.success({ statusCode: 200, data: { code: 0, data: { revoked_count: 101 } } }); } };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/phase3-api.' + extension), 'utf8'), { module, exports: module.exports, wx, require(id) {
    assert.equal(id, './parameter');
    return { generateRequestParams: (token, body, apiPath) => ({ token, body, apiPath }), paramsToHeaders: input => ({ signedPath: input.apiPath, token: input.token }) };
  }, Promise, JSON, Error, Object, String, Number, Date, encodeURIComponent });
  const result = await module.exports.revokeAllProjectInvitations('project /甲');
  assert.equal(result.revoked_count, 101);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].method, 'POST');
  assert.ok(calls[0].url.endsWith('/projects/project%20%2F%E7%94%B2/member-invitations/revoke-all'));
  assert.ok(calls[0].url.endsWith(calls[0].header.signedPath));
  assert.equal(JSON.stringify(calls[0].data), '{}');
});
