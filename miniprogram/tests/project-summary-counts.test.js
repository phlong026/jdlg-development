'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const root = path.join(__dirname, '../miniprogram');

function projectPage(api = {}) {
  api = Object.assign({ workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构' }) }, api);
  let definition;
  const storage = { token: 'session-token', userInfo: { id: 7 } };
  const wx = {
    getStorageSync: key => storage[key] || '', setStorageSync: (key, value) => { storage[key] = value; }, removeStorageSync: key => { delete storage[key]; },
    hideShareMenu() {}, getWindowInfo: () => ({ windowWidth: 375 }),
  };
  const context = { Page(value) { definition = value; }, wx, require(id) {
    if (id === '../../utils/phase3-api') return api;
    if (id === '../../utils/ai-stream') return { startAIStream: () => ({ abort() {} }) };
    return require(path.resolve(root, 'pages/projectnotes', id + '.js'));
  }, Promise, JSON, Object, String, Number, Date, Map, Set, Error, console, setTimeout, clearTimeout };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes-core.js'), 'utf8'), context);
  const page = Object.assign({ data: JSON.parse(JSON.stringify(definition.data)), setData(values, done) { Object.assign(this.data, values); if (done) done(); } }, definition);
  page._visible = true; page._token = 'session-token'; page._epoch = 1;
  page.hydrateNoteRowPreviews = async () => {};
  return page;
}

function detail(counts = {}) {
  return Object.assign({ project: { project_id: 'project-a', name: '项目' },
    members: [{ actor_id: 101, active: true }, { actor_id: 102, active: false }],
    notes: [{ note_id: 'note-a', title: '方案', body_format: 'plain' }],
    versions: [{ version_id: 'version-a', note_id: 'note-a', revision: 1 }],
    shares: [{ share_id: 'single-share-a', version_id: 'version-a' }, { share_id: 'single-share-b', revoked: true }],
    feedbacks: [{ feedback_id: 'feedback-a', version_id: 'version-a', resolved: false }],
    truncated: { feedbacks: true, members: true, shares: true },
  }, counts);
}

test('project badges use full server totals even when selected-version arrays are truncated', () => {
  const page = projectPage();
  page.applyProjectDetail(detail({ package_delivery_count: 71, unresolved_feedback_count: 82, active_member_count: 93 }));
  assert.equal(page.data.packageDeliveryCount, 71);
  assert.equal(page.data.pendingFeedbackCount, 82);
  assert.equal(page.data.activeMemberCount, 93);
  assert.equal(page.data.activeMembers.length, 1, 'the loaded member page remains independent');
  assert.equal(page.data.feedbacks.length, 1, 'selected-version content remains independent');
});

test('a package-only project shows deliveries without any single-note shares', () => {
  const page = projectPage();
  page.applyProjectDetail({ project: { project_id: 'project-a' }, shares: [], package_delivery_count: 3, unresolved_feedback_count: 0, active_member_count: 2 });
  assert.equal(page.data.packageDeliveryCount, 3);
  assert.equal(page.data.pendingFeedbackCount, 0);
  assert.equal(page.data.activeMemberCount, 2);
});

test('explicit zero totals stay zero despite historical or inactive array entries', () => {
  const page = projectPage();
  page.applyProjectDetail(detail({ package_delivery_count: 0, unresolved_feedback_count: 0, active_member_count: 0 }));
  assert.equal(page.data.packageDeliveryCount, 0, 'single-note shares must not be counted as package deliveries');
  assert.equal(page.data.pendingFeedbackCount, 0);
  assert.equal(page.data.activeMemberCount, 0);
});

for (const missing of [undefined, null, -1, 1.5, '61', Number.NaN, Number.MAX_SAFE_INTEGER + 1]) {
  test(`missing or invalid aggregate fields remain unknown: ${String(missing)}`, () => {
    const page = projectPage();
    page.applyProjectDetail(detail({ package_delivery_count: 4, unresolved_feedback_count: 5, active_member_count: 6 }));
    page.applyProjectDetail(detail({ package_delivery_count: missing, unresolved_feedback_count: missing, active_member_count: missing }));
    assert.equal(page.data.packageDeliveryCount, null);
    assert.equal(page.data.pendingFeedbackCount, null);
    assert.equal(page.data.activeMemberCount, null);
  });
}

test('protected state clearing removes all project totals', () => {
  const page = projectPage();
  page.applyProjectDetail(detail({ package_delivery_count: 4, unresolved_feedback_count: 5, active_member_count: 6 }));
  page.clearProtected();
  assert.equal(page.data.packageDeliveryCount, null);
  assert.equal(page.data.pendingFeedbackCount, null);
  assert.equal(page.data.activeMemberCount, null);
});

test('foreground access recheck refreshes counts after delivery without overwriting unsaved input', async () => {
  const page = projectPage({ getProjectNoteProject: async () => detail({ package_delivery_count: 4, unresolved_feedback_count: 5, active_member_count: 6 }) });
  page.applyProjectDetail(detail({ package_delivery_count: 0, unresolved_feedback_count: 0, active_member_count: 1 }));
  page.setData({ noteTitle: '未保存标题', noteBody: '未保存正文', projectEdit: { name: '未保存项目名' } });
  await page.revalidateProjectAccess();
  assert.equal(page.data.packageDeliveryCount, 4);
  assert.equal(page.data.pendingFeedbackCount, 5);
  assert.equal(page.data.activeMemberCount, 6);
  assert.equal(page.data.noteTitle, '未保存标题');
  assert.equal(page.data.noteBody, '未保存正文');
  assert.equal(page.data.projectEdit.name, '未保存项目名');
});

for (const nextProjectID of ['project-b', 'project-a']) test(`a late access-recheck cannot replace a newer project load: ${nextProjectID}`, async () => {
  let resolve;
  const page = projectPage({ getProjectNoteProject: () => new Promise(done => { resolve = done; }) });
  page.applyProjectDetail(detail({ package_delivery_count: 4, unresolved_feedback_count: 5, active_member_count: 6 }));
  const checking = page.revalidateProjectAccess();
  await new Promise(done => setImmediate(done));
  // openProject increments this request identity for both a project switch and
  // a same-project refresh after a membership or feedback mutation.
  page._projectRequest = (page._projectRequest || 0) + 1;
  page.applyProjectDetail({ project: { project_id: nextProjectID }, package_delivery_count: 11, unresolved_feedback_count: 12, active_member_count: 13 });
  resolve(detail({ package_delivery_count: 99, unresolved_feedback_count: 99, active_member_count: 99 }));
  await checking;
  assert.equal(page.data.packageDeliveryCount, 11);
  assert.equal(page.data.pendingFeedbackCount, 12);
  assert.equal(page.data.activeMemberCount, 13);
});

test('summary bindings label delivery occurrences and do not claim exact totals from missing fields', () => {
  const wxml = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.match(wxml, /packageDeliveryCount === null \? '' : packageDeliveryCount \+ ' 次交付'/);
  assert.match(wxml, /pendingFeedbackCount === null \? ''/);
  assert.match(wxml, /activeMemberCount === null \? '项目成员'/);
  assert.doesNotMatch(wxml, /shareCountLabel|>\{\{activeMembers\.length\}\}/);
});

test('project feedback uses the server role at submission and keeps historical roles unknown', async () => {
  const rows = [
    { feedback_id: 'visitor', actor_role: 'link_visitor', needs_review: true, satisfaction: 'needs_adjustment' },
    { feedback_id: 'member', actor_role: 'member', needs_review: true, resolved: true },
    { feedback_id: 'owner', actor_role: 'confirmer' },
    { feedback_id: 'old', actor_id: 101 },
  ].map(row => ({ version_id: 'version-a', ...row }));
  const page = projectPage({ getProjectNoteHistory: async () => ({ items: rows }) });
  page.applyProjectDetail(detail({ feedbacks: rows }));
  assert.deepEqual(Array.from(page.data.feedbacks, item => item.feedback_label), [
    '持链接访客 · 待核实', '项目成员 · 已处理', '指定确认人 · 待处理', '身份待核实',
  ]);
  page.setData({ pageView: 'history', historyType: 'feedbacks' });
  await page.loadHistory();
  assert.match(page.data.historyItems[0].displayTitle, /持链接访客 · 待核实/);
  assert.match(page.data.historyItems[3].displayTitle, /身份待核实/);
  const wxml = fs.readFileSync(path.join(root, 'pages/projectnotes/projectnotes.wxml'), 'utf8');
  assert.doesNotMatch(wxml, />业主反馈</);
  assert.match(wxml, /{{item.feedback_label}}/);
});
