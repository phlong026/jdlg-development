'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const corePath = path.join(__dirname, '../miniprogram/pages/projectnotes/projectnotes-core.js');
const plain = value => JSON.parse(JSON.stringify(value));
const tick = () => new Promise(resolve => setImmediate(resolve));

function harness(apiOverrides = {}, wxOverrides = {}) {
  let definition;
  const api = { workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构' }), workbenchContext: async () => ({ owners: ['designer-one'] }), ...apiOverrides };
  const wx = { getStorageSync: key => key === 'token' ? 'session' : key === 'userInfo' ? { id: 101 } : '', hideShareMenu() {},
    getWindowInfo: () => ({ windowWidth: 375, windowHeight: 800 }), createVideoContext: () => ({ pause() {} }), ...wxOverrides };
  vm.runInNewContext(fs.readFileSync(corePath, 'utf8'), {
    Page: value => { definition = value; }, wx, console, setTimeout, clearTimeout,
    require(id) {
      if (id === '../../utils/phase3-api' || id === '../../utils/project-member-api') return api;
      if (id === '../../utils/ai-stream') return { startAIStream: () => ({ abort() {} }) };
      return require(path.resolve(path.dirname(corePath), id));
    },
  });
  return Object.assign({ data: plain(definition.data), setData(values, done) { Object.assign(this.data, values); if (done) done(); } }, definition);
}

test('M06 first page is bounded and all 501 projects remain reachable with real totals', async () => {
  const calls = [], projects = Array.from({ length: 501 }, (_, i) => ({ project_id: 'p' + i, name: '项目' + i }));
  const page = harness({ listProjectNoteProjects: async query => {
    calls.push(plain(query)); const start = Number(query.cursor || 0), end = Math.min(start + query.limit, projects.length);
    return { items: projects.slice(start, end), next_cursor: end < projects.length ? String(end) : '', total_count: projects.length };
  } });
  await page.onShow();
  assert.equal(calls.length, 1); assert.equal(calls[0].limit, 30);
  assert.equal(page.data.projects.length, 30); assert.equal(page.data.projectTotal, 501);
  while (page.data.projectCursor) await page.onReachBottom();
  assert.equal(page.data.projects.length, 501); assert.equal(calls.length, 17);
  assert.equal(new Set(page.data.projects.map(row => row.project_id)).size, 501);
});

test('M06 institutional authorization blocks a project deep link before list and count requests', async () => {
  const calls = [];
  const page = harness({
    workbenchAuthorization: async () => ({ allowed: false, status: 'unauthorized', message: '请联系管理员授权' }),
    workbenchContext: async () => { calls.push('context'); return { owners: ['designer-one'] }; },
    listProjectNoteProjects: async () => { calls.push('list'); return { items: [] }; },
    getProjectNoteProject: async () => { calls.push('detail-and-counts'); return { project: { project_id: 'private-project' }, active_member_count: 2 }; },
  });
  page.onLoad({ project_id: 'private-project' });
  await page.onShow();
  assert.deepEqual(calls, []);
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.selectedProject, null);
  assert.equal(page.data.activeMemberCount, null);
});

test('M06 live list revocation stops paging and old observers until authorization and scope both recover', async () => {
  let listReads = 0, checks = 0, contexts = 0, authorize, verify, disconnected = 0;
  const callbacks = [], downloads = [];
  const page = harness({
    workbenchAuthorization: () => ++checks === 1
      ? Promise.resolve({ allowed: true, status: 'active', organization_name: '测试机构' })
      : new Promise(resolve => { authorize = resolve; }),
    workbenchContext: () => ++contexts === 1 ? Promise.resolve({ owners: ['designer-one'] }) : new Promise(resolve => { verify = resolve; }),
    listProjectNoteProjects: async query => {
      listReads++;
      if (query.cursor) throw Object.assign(new Error('机构授权已暂停'), { statusCode: 403 });
      return { items: [{ project_id: 'one', name: '一', preview_media: { kind: 'image', media_id: 'cover' } }], next_cursor: 'next' };
    },
    downloadProjectNoteMedia: async (_id, media) => { downloads.push(media); return '/tmp/' + media; },
  }, { createIntersectionObserver: () => ({ disconnect() { disconnected++; }, relativeToViewport() { return this; }, observe(_selector, callback) { callbacks.push(callback); } }) });
  await page.onShow();
  await page.loadMoreProjects();
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.authorization, null);
  assert.ok(disconnected > 0);
  callbacks[0]({ dataset: { id: 'one' }, intersectionRatio: 1 });
  await page.loadMoreProjects(); await page.searchProjects(); await page.retryProjectList();
  assert.equal(listReads, 2);
  assert.deepEqual(downloads, []);
  const retry = page.retryProjectAccess();
  await tick();
  authorize({ allowed: true, status: 'active', organization_name: '测试机构' }); await tick();
  assert.equal(page.data.authorizationLoading, true);
  await page.searchProjects();
  assert.equal(listReads, 2, 'the first successful gate must still wait for the original scope check');
  verify({ owners: ['designer-one'] }); await retry;
  assert.equal(page.data.authorizationLoading, false);
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(listReads, 3);
  assert.equal(page.data.projectListLoading, false);
});

test('M06 closing the institution gate cancels a debounced search without discarding its query', async () => {
  let reads = 0;
  const page = harness({ listProjectNoteProjects: async () => { reads++; return { items: [] }; } });
  await page.onShow();
  page.setProjectKeyword({ detail: { value: '尚未发送的搜索' } });
  assert.ok(page._projectSearchTimer);
  page.handleAuthorizationFailure(Object.assign(new Error('机构授权已暂停'), { statusCode: 403 }));
  assert.equal(page._projectSearchTimer, null);
  assert.equal(page.data.projectListLoading, false);
  assert.equal(page.data.projectKeyword, '尚未发送的搜索');
  await page.resumeProjectList();
  assert.equal(reads, 1);
});

test('M06 a revoked cover requires fresh owners and a new project page before old cards can reappear', async () => {
  let listReads = 0, contextReads = 0, downloads = 0, finishPage;
  const page = harness({
    workbenchContext: async () => ({ owners: [++contextReads === 1 ? 'original-owner' : 'new-owner'] }),
    listProjectNoteProjects: async () => {
      if (++listReads === 1) return { items: [{ project_id: 'revoked-project', name: '已失权项目', preview_media: { kind: 'image', media_id: 'old-cover' } }] };
      return new Promise(resolve => { finishPage = resolve; });
    },
    downloadProjectNoteMedia: async () => { downloads++; throw Object.assign(new Error('项目成员资格已取消'), { statusCode: 403 }); },
  });
  await page.onShow(); await page._projectListPreviewPromise;
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.projects.length, 0);
  assert.equal(page._projectListRefreshNeeded, true);
  const retry = page.retryProjectAccess(); await tick();
  assert.equal(listReads, 2);
  assert.equal(contextReads, 2);
  assert.equal(page.data.ownerID, 'new-owner');
  assert.deepEqual(Array.from(page.data.owners), ['new-owner']);
  assert.equal(page.data.projects.length, 0, 'old cards must remain absent while the replacement page is pending');
  assert.equal(page.data.projectListLoading, true);
  finishPage({ items: [{ project_id: 'allowed-project', name: '可用项目' }], total_count: 1 }); await retry;
  assert.equal(page.data.authorization.allowed, true);
  assert.deepEqual(Array.from(page.data.projects, row => row.project_id), ['allowed-project']);
  assert.equal(downloads, 1, 'the revoked cover must never be retried after its project disappears');
});

test('M06 navigation retains the organization line and a failed detail request returns to the gate', async () => {
  let denied = false, details = 0;
  const page = harness({
    listProjectNoteProjects: async () => ({ items: [{ project_id: 'one', name: '一' }] }),
    getProjectNoteProject: async () => {
      details++;
      if (denied) throw Object.assign(new Error('机构授权已暂停'), { statusCode: 403 });
      return { project: { project_id: 'one', name: '一' }, notes: [], versions: [] };
    },
  });
  await page.onShow();
  await page.openProject('one', page._epoch);
  assert.equal(page.data.authorization.allowed, true);
  assert.equal(page.data.authorization.organization_name, '测试机构');
  await page.handleBack();
  assert.equal(page.data.pageView, 'list');
  assert.equal(page.data.authorization.allowed, true);
  denied = true; await page.openProject('one', page._epoch);
  assert.equal(page.data.authorizationDenied, true);
  assert.equal(page.data.authorization, null);
  assert.equal(page.data.selectedProject, null);
  await page.openProject('one', page._epoch);
  assert.equal(details, 2, 'an old row event cannot reopen creator data before the recheck');
});

test('M06 server search and status find projects outside the loaded page', async () => {
  const calls = [];
  const page = harness({ listProjectNoteProjects: async query => {
    calls.push(plain(query));
    return query.q ? { items: [{ project_id: 'p501', name: '南山庭院', status: 'revising' }], total_count: 1 }
      : { items: [{ project_id: 'p1', name: '第一页' }], next_cursor: 'later', total_count: 501 };
  } });
  await page.onShow();
  page.setProjectKeyword({ detail: { value: '南山' } });
  await page.setProjectStatus({ detail: { value: 2 } });
  assert.deepEqual(calls[1], { limit: 30, cursor: '', q: '南山', status: 'revising' });
  assert.equal(page.data.projects[0].project_id, 'p501'); assert.equal(page.data.projectTotal, 1);
  assert.equal(page.data.projectCursor, '');
});

test('M06 changing the keyword invalidates an earlier request before debounce fires', async () => {
  let finish;
  const page = harness({ listProjectNoteProjects: async query => {
    if (query.q === '旧') return new Promise(resolve => { finish = resolve; });
    return { items: [{ project_id: 'new', name: query.q || '初始' }], total_count: 1 };
  } });
  await page.onShow(); page.setProjectKeyword({ detail: { value: '旧' } });
  const old = page.searchProjects();
  page.setProjectKeyword({ detail: { value: '新' } });
  finish({ items: [{ project_id: 'old', name: '旧结果' }], next_cursor: 'wrong', total_count: 999 }); await old;
  assert.equal(page.data.projectTotal, null); assert.equal(page.data.projectCursor, '');
  assert.equal(page.data.projects.some(row => row.project_id === 'old'), false);
  await page.searchProjects(); assert.equal(page.data.projectTotal, 1); assert.equal(page.data.projects[0].name, '新');
});

test('M06 page append failure retains its cursor and retry deduplicates rows', async () => {
  let fail = true;
  const page = harness({ listProjectNoteProjects: async query => {
    if (!query.cursor) return { items: [{ project_id: 'one', name: '一' }], next_cursor: 'next', total_count: 2 };
    if (fail) throw new Error('网络失败');
    return { items: [{ project_id: 'one', name: '重复' }, { project_id: 'two', name: '二' }], total_count: 2 };
  } });
  await page.onShow(); await page.loadMoreProjects();
  assert.equal(page.data.projects.length, 1); assert.equal(page.data.projectCursor, 'next');
  assert.match(page.data.projectListError, /网络/);
  fail = false; await page.retryProjectList();
  assert.deepEqual(Array.from(page.data.projects, row => row.project_id), ['one', 'two']);
  assert.equal(page.data.projectCursor, ''); assert.equal(page.data.projectListError, '');
});

test('M06 foreground resumes an interrupted search and rejects its hidden response', async () => {
  let finish, searches = 0;
  const page = harness({ listProjectNoteProjects: async query => {
    if (!query.q) return { items: [{ project_id: 'initial', name: '初始' }], total_count: 1 };
    if (++searches === 1) return new Promise(resolve => { finish = resolve; });
    return { items: [{ project_id: 'fresh', name: '搜索结果' }], total_count: 1 };
  } });
  await page.onShow(); page.setProjectKeyword({ detail: { value: '搜索' } }); const pending = page.searchProjects();
  page.onHide(); finish({ items: [{ project_id: 'hidden', name: '搜索旧结果' }], total_count: 88 }); await pending;
  assert.equal(page.data.projects.some(row => row.project_id === 'hidden'), false);
  await page.onShow(); await tick();
  assert.equal(page.data.projects[0].project_id, 'fresh'); assert.equal(page.data.projectTotal, 1);
});

for (const boundary of ['account', 'view']) {
  test(`M06 list responses cannot cross the ${boundary} boundary`, async () => {
    let finish, token = 'session';
    const page = harness({ listProjectNoteProjects: async query => query.cursor ? new Promise(resolve => { finish = resolve; }) : { items: [{ project_id: 'one', name: '一' }], next_cursor: 'next' } },
      { getStorageSync: key => key === 'token' ? token : key === 'userInfo' ? { id: 101 } : '' });
    await page.onShow(); const pending = page.loadMoreProjects();
    if (boundary === 'account') { token = 'other'; page.clearProtected(); }
    else page.setData({ pageView: 'detail' });
    finish({ items: [{ project_id: 'private-late', name: '私密内容' }], total_count: 2 }); await pending;
    assert.equal(page.data.projects.some(row => row.project_id === 'private-late'), false);
  });
}

test('M06 viewport covers after the sixth project load with at most two concurrent requests', async () => {
  let observer, active = 0, maxActive = 0;
  const calls = [], callbacks = [];
  const page = harness({ listProjectNoteProjects: async () => ({ items: Array.from({ length: 12 }, (_, i) => ({ project_id: 'p' + i, name: '项目', preview_media: { kind: 'image', media_id: 'm' + i } })), total_count: 12 }),
    downloadProjectNoteMedia: async (project, media) => { calls.push(project); active++; maxActive = Math.max(maxActive, active); await tick(); active--; return '/tmp/' + media; },
  }, { createIntersectionObserver: () => { observer = { disconnect() {}, relativeToViewport() { return this; }, observe(_selector, callback) { callbacks.push(callback); } }; return observer; } });
  await page.onShow(); assert.equal(calls.length, 0);
  for (const id of ['p7', 'p8', 'p9']) callbacks[0]({ dataset: { id }, intersectionRatio: 1 });
  await page._projectListPreviewPromise;
  assert.deepEqual(calls, ['p7', 'p8', 'p9']); assert.ok(maxActive > 0 && maxActive <= 2);
  assert.ok(page.data.projects[7].preview_path); assert.equal(page.data.projects[0].preview_path, '');
  page.onHide(); callbacks[0]({ dataset: { id: 'p10' }, intersectionRatio: 1 }); await tick();
  assert.equal(calls.includes('p10'), false);
});

test('M06 invalid cursor retry starts from the first page and old servers show an unknown total', async () => {
  const calls = [];
  const page = harness({ listProjectNoteProjects: async query => {
    calls.push(query.cursor);
    if (query.cursor) throw Object.assign(new Error('游标无效'), { statusCode: 400 });
    return { items: [{ project_id: 'one', name: '一' }], next_cursor: calls.length === 1 ? 'old' : '' };
  } });
  await page.onShow(); assert.equal(page.data.projectTotal, null);
  await page.loadMoreProjects(); await page.retryProjectList();
  assert.deepEqual(calls, ['', 'old', '']); assert.equal(page.data.projectListError, '');
});

test('M06 list template exposes server search, status, count and retry pagination', () => {
  const template = fs.readFileSync(corePath.replace('-core.js', '.wxml'), 'utf8');
  for (const action of ['searchProjects', 'setProjectStatus', 'loadMoreProjects', 'retryProjectList']) assert.ok(template.includes('="' + action + '"'));
  assert.match(template, /projectTotal !== null/); assert.match(template, /projectListLoading/);
});

for (const started of [false, true]) {
  test(`M06 returning from creation resumes an interrupted search (${started})`, async () => {
    let finish, searches = 0;
    const page = harness({ listProjectNoteProjects: async query => {
      if (!query.q) return { items: [{ project_id: 'initial', name: '初始' }], total_count: 1 };
      searches++;
      if (started && searches === 1) return new Promise(resolve => { finish = resolve; });
      return { items: [{ project_id: 'fresh', name: '查询匹配' }], total_count: 1 };
    } });
    await page.onShow(); page.setProjectKeyword({ detail: { value: '查询' } });
    const pending = started ? page.searchProjects() : null;
    page.openProjectCreation();
    assert.equal(page.data.pageView, 'list');
    assert.equal(page.data.noteCreateSheetOpen, true);
    await page.createNoteWithKind({ currentTarget: { dataset: { kind: 'gallery' } } });
    assert.equal(page.data.pageView, 'editor');
    if (started) { finish({ items: [{ project_id: 'old', name: '查询旧结果' }], total_count: 99 }); await pending; }
    await page.handleBack(); await tick();
    assert.equal(page.data.pageView, 'list'); assert.equal(page.data.projectListLoading, false);
    assert.equal(page.data.projects[0].project_id, 'fresh'); assert.equal(page._projectListRefreshNeeded, false);
    assert.equal(searches, started ? 2 : 1);
  });
}

test('M06 hide/show reuses in-flight covers and never starts a second download pool', async () => {
  let active = 0, maximum = 0;
  const finishes = [], calls = [];
  const page = harness({ listProjectNoteProjects: async () => ({ items: [0, 1].map(i => ({ project_id: 'p' + i, preview_media: { kind: 'image', media_id: 'm' + i } })), total_count: 2 }),
    downloadProjectNoteMedia: (project, media) => {
      active++; maximum = Math.max(maximum, active); calls.push(project);
      return new Promise(resolve => finishes.push(() => { active--; resolve('/tmp/' + media); }));
    },
  });
  await page.onShow(); const first = page._projectListPreviewPromise;
  page.onHide(); await page.onShow(); const second = page._projectListPreviewPromise;
  assert.deepEqual(calls, ['p0', 'p1']); assert.equal(maximum, 2);
  finishes.forEach(finish => finish()); await Promise.all([first, second]);
  assert.equal(page.data.projects.every(row => row.preview_path && !row.preview_loading), true);
  assert.equal(calls.length, 2);
});

test('M06 a new search waits for existing cover capacity and ignores old cover results', async () => {
  let active = 0, maximum = 0;
  const finishes = [], calls = [];
  const page = harness({ listProjectNoteProjects: async query => ({ items: [0, 1].map(i => ({ project_id: (query.q || 'old') + i, name: query.q || '旧', preview_media: { kind: 'image', media_id: (query.q || 'old') + i } })), total_count: 2 }),
    downloadProjectNoteMedia: (project, media) => {
      active++; maximum = Math.max(maximum, active); calls.push(project);
      return new Promise(resolve => finishes.push(() => { active--; resolve('/tmp/' + media); }));
    },
  });
  await page.onShow(); const first = page._projectListPreviewPromise;
  page.setProjectKeyword({ detail: { value: '新' } }); await page.searchProjects(); const second = page._projectListPreviewPromise;
  assert.deepEqual(calls, ['old0', 'old1']);
  finishes.slice(0, 2).forEach(finish => finish()); await tick();
  assert.deepEqual(calls, ['old0', 'old1', '新0', '新1']); assert.equal(maximum, 2);
  assert.equal(page.data.projects.every(row => !row.preview_path), true);
  finishes.slice(2).forEach(finish => finish()); await Promise.all([first, second]);
  assert.equal(page.data.projects.every(row => row.preview_path.startsWith('/tmp/新')), true);
});
