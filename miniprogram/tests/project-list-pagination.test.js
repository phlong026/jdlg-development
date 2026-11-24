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
  const api = { workbenchContext: async () => ({ owners: ['designer-one'] }), ...apiOverrides };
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
    page.openProjectCreation(); assert.equal(page.data.pageView, 'create');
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
