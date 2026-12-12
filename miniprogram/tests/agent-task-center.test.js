'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');
const tick = () => new Promise(resolve => setImmediate(resolve));
const plain = v => JSON.parse(JSON.stringify(v));
const id = (kind, n) => kind + '_' + String(n).padStart(32, '0');
function row(n, data) {
  return { conversation_id: id('conv', n), last_run_task_no: id('run', n), last_run_status: 'completed',
    title: '私有项目' + n, last_message_at: new Date().toISOString(), ...data };
}
function fixture(extension, home = true) {
  const history = [], routes = [], timers = new Map(), storage = { token: 'a', userInfo: { id: 1, token: 'a' } };
  const wx = { getStorageSync: k => storage[k], navigateTo: options => routes.push(options), pageScrollTo() {} };
  const api = {
    listConversations(query) { return new Promise((resolve, reject) => history.push({ ...query, resolve, reject })); },
    listModels: async () => ({ models: [] }),
  };
  let page, timerID = 0;
  function load(file) {
    const source = fs.readFileSync(path.join(root, file + '.' + extension), 'utf8').replace(/\nexport \{\};\n?$/, '\n');
    const module = { exports: {} };
    vm.runInNewContext(source, {
      module, wx, Page: value => { page = value; },
      setTimeout(fn, ms) { timers.set(++timerID, { fn, ms }); return timerID; },
      clearTimeout(timer) { timers.delete(timer); },
      require(name) {
        if (name.endsWith('/agent-api')) return api;
        if (name.endsWith('/agent-task-state')) return load('utils/agent-task-state');
        if (name.endsWith('/note-time')) return { formatNoteTime: () => '刚刚' };
        if (name.endsWith('/wechat-voice')) return {};
        throw Error(name);
      },
    }, { filename: file });
    return module.exports;
  }
  let ctrl;
  if (home) {
    const source = load('utils/agent-home');
    page = { data: source.initialAgentHomeData(), __accessActiveToken: 'a', __accessOptimistic: false, __accessUserID: 1 };
    ctrl = source.createAgentHomeController(page);
  } else load('pages/agenthistory/agenthistory');
  page.setData = values => Object.assign(page.data, plain(values));
  return { page, ctrl, storage, history, timers, routes,
    deliver(rows, cursor = '', request = history.at(-1)) { request.resolve({ items: rows, has_more: !!cursor, next_cursor: cursor }); return tick(); },
    fire() { const [key, timer] = timers.entries().next().value; timers.delete(key); assert.ok(timer.ms >= 10000); timer.fn(); },
    change() { storage.token = 'b'; storage.userInfo = { id: 2, token: 'b' }; },
  };
}
for (const extension of ['ts','js']) {
  test(extension + ' home restores one actionable run, watches only while visible, and navigates without creating work', async () => {
    const h = fixture(extension);
    h.ctrl.show(); h.ctrl.show();
    assert.equal(h.history.length, 1);
    assert.ok(h.history[0].limit <= 10);
    await h.deliver([row(1, { task_state: 'completed' }), row(2, { last_run_status: 'waiting_child_task', task_state: 'working', design_completed: 5, design_total: 27 })]);
    assert.equal(h.page.data.assistantRecentTask.title, '私有项目2');
    assert.match(h.page.data.assistantRecentTask.progress, /5.*27/);
    assert.equal(h.timers.size, 1);
    h.fire();
    assert.equal(h.timers.size, 0);
    await h.deliver([row(2, { task_state: 'waiting', design_completed: 6, design_total: 27 })]);
    assert.equal(h.page.data.assistantRecentTask.status_label, '待确认');
    assert.equal(h.timers.size, 0);
    await h.ctrl.resumeTask();
    assert.equal(h.routes.length, 1);
    assert.match(h.routes[0].url, new RegExp(id('conv', 2)));
    assert.match(h.routes[0].url, new RegExp(id('run', 2)));
    h.ctrl.hide(); h.ctrl.show();
    await h.deliver([row(2, { task_state: 'completed', has_deliverable: true })]);
    assert.equal(h.page.data.assistantRecentTask.action, '查看成果');
    h.ctrl.hide(); h.ctrl.show();
    await h.deliver([row(1, { task_state: 'completed' }), row(2), row(3, { task_state: 'cancelled', last_run_status: 'cancelled' })]);
    assert.equal(h.page.data.assistantRecentTask, null);
  });
  test(extension + ' no private home title from stale account, optimistic cache, hidden page or signed-out visitor', async () => {
    const h = fixture(extension);
    h.page.__accessOptimistic = true;
    h.ctrl.show();
    await h.deliver([row(5, { task_state: 'unknown', last_run_status: 'failed' })]);
    assert.equal(h.page.data.assistantRecentTask.status_label, '结果待核实');
    assert.doesNotMatch(JSON.stringify(h.page.data), /私有项目|conv_|run_|重试|补做/);
    h.ctrl.hide(); h.ctrl.show(); h.change(); h.ctrl.hide(); h.ctrl.show();
    await h.deliver([row(6, { task_state: 'waiting' })], '', h.history[1]);
    assert.equal(h.page.data.assistantRecentTask, null);
    h.ctrl.hide();
    await h.deliver([row(7, { task_state: 'waiting' })]);
    assert.equal(h.page.data.assistantRecentTask, null);
    h.storage.token = '';
    h.ctrl.show();
    assert.equal(h.history.length, 3);
    assert.equal(h.routes.length, 0);
  });
  test(extension + ' failed progress refresh is recoverable, never leaks a raw failure and never schedules while hidden', async () => {
    const h = fixture(extension);
    h.ctrl.show();
    await h.deliver([row(1, { last_run_status: 'queued' })]);
    h.fire(); h.history.at(-1).reject(new Error('PRIVATE_PROVIDER_ERROR')); await tick();
    assert.ok(h.page.data.assistantRecentTask.stale);
    assert.doesNotMatch(JSON.stringify(h.page.data), /PRIVATE_PROVIDER_ERROR/);
    assert.equal(h.timers.size, 1);
    h.ctrl.hide(); assert.equal(h.timers.size, 0);
    h.ctrl.show(); h.history.at(-1).reject(Object.assign(new Error('failed'), { statusCode: 403 })); await tick();
    assert.equal(h.page.data.assistantRecentTask, null);
    assert.equal(h.timers.size, 0);
  });
  test(extension + ' task center filters loaded and later pages by action and opens only a visible conversation', async () => {
    const h = fixture(extension, false);
    h.page.onLoad();
    await h.deliver([row(1), row(2, { task_state: 'partial', design_completed: 5, design_total: 27, retry_count: 2 }),
      row(3, { task_state: 'unknown', last_run_status: 'failed', retry_count: 2 })], 'back+/=');
    assert.equal(h.page.data.items[0].status_label, '本轮结束');
    assert.match(h.page.data.items[1].progress, /5.*27/);
    assert.match(h.page.data.items[1].progress, /2.*补/);
    assert.doesNotMatch(h.page.data.items[2].progress + h.page.data.items[2].action, /重试|补做/);
    h.page.filterTasks({ currentTarget: { dataset: { key: 'waiting' } } });
    assert.equal(h.page.data.items.length, 0);
    assert.equal(h.page.data.hasMore, true);
    h.page.more();
    assert.equal(h.history.at(-1).cursor, 'back+/=');
    await h.deliver([row(4, { task_state: 'waiting' }), row(5, { task_state: 'completed' })]);
    assert.equal(h.page.data.items.length, 1);
    for (const n of [2, 4]) h.page.openConversation({ currentTarget: { dataset: { id: id('conv', n) } } });
    assert.equal(h.routes.length, 1);
    assert.match(h.routes[0].url, new RegExp(id('run', 4)));
    h.page.filterTasks({ currentTarget: { dataset: { key: 'all' } } });
    assert.equal(h.page.data.items.length, 5);
    h.page.refresh(); h.history.at(-1).reject(Object.assign(Error('deny'), { statusCode: 401 })); await tick();
    assert.doesNotMatch(JSON.stringify(h.page.data), /私有项目/);
    h.page.filterTasks({ currentTarget: { dataset: { key: 'waiting' } } });
    assert.equal(h.page.data.items.length, 0);
  });
}

test('runtime and editable sources keep recent tasks, main action and active filter connected', () => {
  const read = file => fs.readFileSync(path.join(root, file), 'utf8');
  assert.match(read('pages/index/index.wxml'), /bindtap="onAssistantResumeTask"/);
  assert.match(read('pages/agenthistory/agenthistory.wxml'), /bindtap="filterTasks"/);
  for (const ext of ['js', 'ts']) assert.match(read('pages/index/index.' + ext), /onAssistantResumeTask\(\).*resumeTask\(\)/);
  for (const file of ['utils/agent-task-state', 'utils/agent-home', 'pages/agenthistory/agenthistory']) {
    assert.equal(read(file + '.ts').replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n'), read(file + '.js'));
  }
});

test('task titles never surface a plan authorization, including a clipped conversation title', async () => {
  const h = fixture('js', false);
  h.page.onLoad();
  await h.deliver([row(1, { title: '按计划出图 ' + 'f'.repeat(32) + ' D1P2R2' }), row(2, { title: '按计划出图 ' + 'a'.repeat(16) })]);
  assert.doesNotMatch(JSON.stringify(h.page.data), /fffffff|aaaaaaa/);
  assert.equal(h.page.data.items[0].title, '按已确认的计划出图');
});

test('task center refreshes only visible latest work, preserves pagination and rejects invalid preview failure signals', async () => {
  const h = fixture('js', false);
  h.page.onLoad();
  const current = row(1, { task_state:'working', last_run_status:'executing_tool', cover_artifact:{ thumbnail_url:'https://example.invalid/new' } });
  await h.deliver([current], 'older');
  h.fire();
  assert.equal(h.history.length, 2);
  await h.deliver([current], 'older');
  h.page.coverFailed({ currentTarget: { dataset: { id: current.conversation_id, url: 'https://example.invalid/old' } } });
  assert.equal(h.page.data.items[0].cover_failed, false);
  h.page.coverFailed({ currentTarget: { dataset: { id: current.conversation_id, url: current.cover_artifact.thumbnail_url } } });
  assert.equal(h.page.data.items[0].cover_failed, true);
  h.page.more();
  assert.equal(h.timers.size, 0);
  await h.deliver([row(2)]);
  assert.equal(h.timers.size, 0);
  h.page.onHide();
  h.page.onShow();
  await h.deliver([current]);
  assert.equal(h.timers.size, 1);
  h.page.onUnload(); assert.equal(h.timers.size, 0);
});

test('a months-old completed file does not pin a permanent home reminder', async () => {
  const h = fixture('js');
  h.ctrl.show();
  await h.deliver([row(1, { has_deliverable:true, task_state:'completed', last_message_at:'2000-01-01T01:01:01Z' })]);
  assert.equal(h.page.data.assistantRecentTask, null);
});

test('a session replaced during a task-center refresh removes already rendered private rows before a new onShow', async () => {
  const h = fixture('js', false);
  h.page.onLoad();
  await h.deliver([row(1, { task_state: 'waiting' })]);
  h.page.refresh();
  h.change();
  await h.deliver([row(2)]);
  assert.doesNotMatch(JSON.stringify(h.page.data), /私有项目/);
  assert.equal(h.page.data.refreshing, false);
  h.page.onShow();
  await h.deliver([row(3)]);
  assert.equal(h.page.data.items[0].conversation_id, id('conv', 3));
});
