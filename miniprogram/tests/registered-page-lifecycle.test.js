'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');

const tick = () => new Promise(resolve => setImmediate(resolve));
async function deliver(request, data) {
  request.success({ statusCode: 200, data: { code: 0, data } });
  request.complete?.();
  await tick();
}

function harness(name) {
  let page, next = 0;
  const requests = [], uploads = [], writes = [], toasts = [], timers = new Map(), intervals = new Map();
  const storage = { token: 'A' }, callbacks = {}, listeners = new Set();
  const wx = {
    getStorageSync: key => storage[key],
    showToast: o => toasts.push(o.title),
    getNetworkType(o) { callbacks.network = o.success; },
    onNetworkStatusChange(f) { listeners.add(f); },
    offNetworkStatusChange(f) { listeners.delete(f); },
    chooseMessageFile(o) { callbacks.choose = o.success; },
    uploadFile(o) { uploads.push(o); },
    request(o) {
      const request = { ...o, aborted: false, abort() { this.aborted = true; o.fail?.({ errMsg: 'abort' }); }, onChunkReceived(fn) { this.chunk = fn; } };
      requests.push(request);
      return request;
    },
  };
  vm.runInNewContext(fs.readFileSync(path.join(__dirname, '../miniprogram/pages', name, name + '.js'), 'utf8'), {
    wx, exports: {}, console: { error() {}, warn() {} },
    require() { return { resolveAssetPath: p => p, generateRequestParams: () => ({}), paramsToHeaders: () => ({}), getCachedDeviceFingerprint: () => 'device' }; },
    setTimeout(fn) { timers.set(++next, fn); return next; }, clearTimeout(id) { timers.delete(id); },
    setInterval(fn) { intervals.set(++next, fn); return next; }, clearInterval(id) { intervals.delete(id); },
    Page(def) {
      page = { ...def, setData(patch) {
        writes.push(patch);
        for (const [key, value] of Object.entries(patch)) {
          const field = /^messages\[(\d+)\]\.(\w+)$/.exec(key);
          if (field) this.data.messages[Number(field[1])][field[2]] = value;
          else this.data[key] = value;
        }
      } };
    },
  });
  return { page, requests, uploads, writes, toasts, timers, intervals, callbacks, storage, listeners,
    async enter() { const loaded = page.onLoad({}); await page.onShow?.(); await loaded; await tick(); } };
}

test('late status cannot reopen a completed check-in or hide its reward', async () => {
  const h = harness('checkin'); await h.enter();
  assert.equal(h.requests.length, 1);
  const submitted = h.page.onCheckin(); h.page.onCheckin();
  assert.equal(h.requests.length, 2);
  await deliver(h.requests[1], { reward: 10, consecutive_days: 2 }); await submitted;
  await deliver(h.requests[0], { checked_today: false, consecutive_days: 1 });
  assert.equal(h.page.data.checkedToday, true);
  assert.equal(h.page.data.canCheckin, false);
  assert.equal(h.page.data.checkinResultVisible, true);
  assert.equal(h.page.data.currentConsecutiveDays, 2);
  await h.page.onCheckin();
  assert.equal(h.requests.filter(r => r.method === 'POST').length, 1);
});

test('check-in in flight across a return is verified once and never posted twice', async () => {
  const h = harness('checkin'); await h.enter();
  await deliver(h.requests[0], { checked_today: false });
  const submitted = h.page.onCheckin();
  h.page.onHide?.(); h.page.onShow(); h.page.onCheckin();
  assert.equal(h.requests.length, 2);
  await deliver(h.requests[1], { reward: 5, consecutive_days: 1 }); await submitted;
  assert.equal(h.requests.length, 3);
  assert.equal(h.requests[2].method, 'GET');
  await deliver(h.requests[2], { checked_today: true, consecutive_days: 1 });
  assert.equal(h.page.data.canCheckin, false);
  assert.deepEqual(h.toasts, []);
});

test('check-in failure or a stale response does not reset previously verified progress', async () => {
  const h = harness('checkin'); await h.enter();
  await deliver(h.requests[0], { checked_today: true, consecutive_days: 6 });
  const old = h.page.data.progressPercent;
  h.page.onHide?.(); h.page.onShow();
  h.requests.at(-1).fail({ errMsg: 'offline' }); await tick();
  assert.equal(h.page.data.progressPercent, old);
  h.page.onHide?.(); h.page.onShow();
  h.storage.token = 'B';
  await deliver(h.requests.at(-1), { checked_today: false });
  assert.equal(h.page.data.checkedToday, true);
});

test('document list reads once on entry and ignores pending imports reported after hide', async () => {
  const h = harness('buildingcodedocs'); await h.enter();
  assert.equal(h.requests.length, 1);
  h.page.onHide(); const writes = h.writes.length;
  await deliver(h.requests[0], { list: [{ id:1, index_status:'indexing' }] });
  assert.equal(h.intervals.size, 0);
  assert.equal(h.writes.length, writes);
  await h.page.onShow(); await tick();
  assert.equal(h.requests.length, 2);
  await deliver(h.requests[1], { list: [{ id:1, index_status:'indexing' }] });
  assert.equal(h.intervals.size, 1);
  const poll = [...h.intervals.values()][0];
  poll(); poll(); assert.equal(h.requests.length, 3);
  await deliver(h.requests[2], { list: [{ id:1, index_status:'ready' }] });
  assert.equal(h.intervals.size, 0);
  assert.equal(h.page.data.docs[0].index_status, 'ready');
});

test('returning from native file selection uploads once and a hidden upload does not restart the list', async () => {
  const h = harness('buildingcodedocs'); await h.enter();
  await deliver(h.requests[0], { list: [] });
  h.page.onChooseFile(); h.page.onHide();
  h.callbacks.choose({ tempFiles: [{ name: 'file.pdf', path: '/temp.pdf' }] });
  await h.page.onShow(); await tick();
  assert.equal(h.uploads.length, 1);
  h.page.onHide();
  const writes = h.writes.length, reads = h.requests.length;
  h.uploads[0].success({ statusCode: 200, data: '{"code":0}' }); h.uploads[0].complete();
  assert.equal(h.writes.length, writes);
  assert.equal(h.requests.length, reads);
  await h.page.onShow(); await tick();
  assert.equal(h.page.data.uploading, false);
  assert.equal(h.uploads.length, 1);
  assert.equal(h.requests.length, reads+1);
});

test('a changed account cannot submit a previous file picker selection', async () => {
  const h = harness('buildingcodedocs'); await h.enter();
  h.page.onChooseFile(); h.page.onHide(); h.storage.token = 'B';
  h.callbacks.choose({ tempFiles: [{ name:'old.pdf', path:'/old.pdf' }] });
  await h.page.onShow(); await tick();
  assert.equal(h.uploads.length, 0);
});

function chunk(request, content) {
  const bytes = new TextEncoder().encode('data: ' + JSON.stringify({type:'content', content}) + '\n\n');
  request.chunk({ data: bytes.buffer });
}
function ask(h, text) { h.page.setData({inputText:text}); h.page.onSend(); }

test('advisor invalidates the stream, delayed flush and network listener before unloading', async () => {
  const h = harness('specadvisor'); await h.enter();
  ask(h, '第一问'); const r = h.requests[0];
  chunk(r, '旧内容'); chunk(r, '延迟内容');
  const flush = [...h.timers.values()][0];
  h.page.onUnload();
  assert.equal(r.aborted, true);
  assert.equal(h.listeners.size, 0); assert.equal(h.timers.size, 0);
  const old = h.writes.length;
  r.success({}); chunk(r, '旧答复'); flush?.(); h.callbacks.network?.({networkType:'none'});
  assert.equal(h.writes.length, old);
});

test('a new advisor chat is not unlocked or overwritten by the previous response', async () => {
  const h = harness('specadvisor'); await h.enter();
  ask(h, '第一问'); const first = h.requests[0]; chunk(first, '旧内容');
  h.page.onNewChat(); ask(h, '第二问');
  assert.equal(h.page.data.loading, true);
  first.success({}); first.fail({}); chunk(first, '错答');
  assert.equal(h.page.data.loading, true);
  assert.equal(h.page.currentRequestTask, h.requests[1]);
  chunk(h.requests[1], '新回答'); h.requests[1].success({});
  assert.equal(h.page.data.messages.at(-1).content, '新回答');
  assert.equal(h.page.data.loading, false);
});

test('advisor background interruption can be retried without automatically issuing another question', async () => {
  const h = harness('specadvisor'); await h.enter(); ask(h, '一条问题');
  h.page.onHide?.(); const marker = h.writes.length;
  h.requests[0].success({}); assert.equal(h.writes.length, marker);
  await h.page.onShow?.(); await tick();
  assert.equal(h.requests.length, 1);
  assert.equal(h.page.data.loading, false);
  const last = h.page.data.messages.at(-1);
  assert.equal(last.isError, true);
  h.page.onRetry({ currentTarget:{dataset:{id:last.id}} });
  assert.equal(h.requests.length, 2);
  assert.equal(h.listeners.size, 1);
});


test('check-in acknowledged in background blocks another claim until the server status returns', async () => {
  const h = harness('checkin'); await h.enter();
  await deliver(h.requests[0], { checked_today: false });
  const post = h.page.onCheckin();
  h.page.onHide(); const before = h.writes.length;
  await deliver(h.requests[1], { reward: 5, consecutive_days: 1 }); await post;
  assert.equal(h.writes.length, before);
  h.page.onShow(); h.page.onCheckin();
  assert.equal(h.requests.filter(r => r.method === 'POST').length, 1);
  await deliver(h.requests[2], { checked_today: true, consecutive_days: 1 });
  assert.equal(h.page.data.canCheckin, false);
});

test('document upload completion supersedes an older read, and stale indexing data cannot restart polling', async () => {
  const h = harness('buildingcodedocs'); await h.enter();
  h.page.onChooseFile();
  h.callbacks.choose({ tempFiles: [{ name: 'file.pdf', path: '/temp.pdf' }] });
  h.uploads[0].success({ statusCode:200, data:'{"code":0}' }); h.uploads[0].complete();
  assert.equal(h.requests.length, 2);
  await deliver(h.requests[1], { list:[{id:9,index_status:'ready'}] });
  await deliver(h.requests[0], { list:[{id:1,index_status:'indexing'}] });
  assert.equal(h.intervals.size, 0);
  assert.deepEqual(Array.from(h.page.data.docs, d=>d.id), [9]);
});

test('advisor stream errors remain retryable when the HTTP success callback arrives later', async () => {
  const h = harness('specadvisor'); await h.enter(); ask(h, '第一问');
  const bytes = new TextEncoder().encode('data: {"type":"error","error":"失败"}\n\n');
  h.requests[0].chunk({ data: bytes.buffer });
  h.requests[0].success({});
  assert.equal(h.page.data.messages.at(-1).isError, true);
  assert.equal(h.page.data.messages.at(-1).content, '失败');
  assert.equal(h.page.data.loading, false);
});
