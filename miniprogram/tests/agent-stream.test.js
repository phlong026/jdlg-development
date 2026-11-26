'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram/utils');
const streamSource = fs.readFileSync(path.join(root, 'agent-stream.js'), 'utf8');
const legacySource = fs.readFileSync(path.join(root, 'ai-stream.js'), 'utf8');
const guardSource = fs.readFileSync(path.join(root, 'profile-request-guard.js'), 'utf8');
const RUN = 'run_' + '1'.repeat(32);
const CONV = 'conv_' + '2'.repeat(32);
const clone = value => JSON.parse(JSON.stringify(value));
async function drain() { for (let i = 0; i < 20; i++) await Promise.resolve(); }

function clock() {
  let time = 1000, sequence = 0;
  const timers = new Map();
  return {
    now: () => time,
    setTimeout(fn, delay) { const id = ++sequence; timers.set(id, { fn, due: time + delay }); return id; },
    clearTimeout(id) { timers.delete(id); },
    count: () => timers.size,
    async tick(milliseconds) {
      const end = time + milliseconds;
      let count = 0;
      while (true) {
        const next = [...timers.entries()].filter(([, timer]) => timer.due <= end).sort((a, b) => a[1].due - b[1].due)[0];
        if (!next) break;
        if (++count > 100) throw new Error('busy polling loop');
        time = next[1].due; timers.delete(next[0]); next[1].fn(); await drain();
      }
      time = end; await drain();
    },
  };
}

function harness(options = {}) {
  const time = clock();
  let token = 'account-a', visible = true, signing = 0, networkHandler;
  let currentSnapshot = { task_no: RUN, conversation_id: CONV, status: 'understanding', last_event_id: '0', assistant_message: { content_text: '' }, artifacts: [], usage: { input_tokens: 0 } };
  const requests = [], snapshots = [], events = [], states = [], errors = [], pendingSnapshots = [];
  let snapshotCalls = 0, gateCalls = 0;
  let snapshotFailure = null;
  const wx = {
    getStorageSync(key) { return key === 'token' ? token : key === 'device_fingerprint' ? 'test-device' : ''; },
    removeStorageSync(key) { if (key === 'token') token = ''; },
    onNetworkStatusChange(handler) { networkHandler = handler; },
    offNetworkStatusChange(handler) { if (networkHandler === handler) networkHandler = null; },
    request(requestOptions) {
      const request = { options: requestOptions, aborted: 0, onChunk: null, onHeaders: null };
      requests.push(request);
      const task = {
        abort() { request.aborted++; requestOptions.fail({ errMsg: 'request:fail abort' }); },
        onHeadersReceived(handler) { request.onHeaders = handler; },
      };
      if (!options.unsupported) task.onChunkReceived = handler => { request.onChunk = handler; };
      request.headers = (status = 200, type = 'text/event-stream; charset=utf-8') => request.onHeaders({ statusCode: status, header: { 'Content-Type': type } });
      request.push = value => {
        const bytes = typeof value === 'string' ? Uint8Array.from(Buffer.from(value)) : Uint8Array.from(value);
        request.onChunk({ data: bytes.buffer });
      };
      request.complete = (statusCode = 200) => requestOptions.success({ statusCode, data: new ArrayBuffer(0) });
      request.fail = () => requestOptions.fail({ errMsg: 'SECRET_NATIVE_URL' });
      return task;
    },
  };
  const signer = {
    generateRequestParams(value, body, signedPath) { return { token: value, 'token-signature': 'test-ts', sin: 'test-sin', 'md5-signature': 'test-md5', pass: 'test-pass', tm: String(++signing), signedPath, signedBody: JSON.stringify(body) }; },
    paramsToHeaders(value) { return { ...value }; },
  };
  if (options.globalGuard) {
    const guardMod = { exports: {} };
    const page = { route: 'pages/agentdetail/agentdetail', onProfileAccessBlocked() {}, selectComponent() { return { check() { gateCalls++; return Promise.resolve(); } }; } };
    vm.runInNewContext(guardSource, {
      module: guardMod, exports: guardMod.exports, wx,
      getCurrentPages: () => [page],
      require(id) {
        if (id === './profile-access') return { isPublicBrowseRoute: () => false, isAccountOnlyRoute: () => true };
        if (id === './parameter') return signer;
        throw new Error(id);
      },
    });
    guardMod.exports.install();
  }
  const legacyMod = { exports: {} };
  vm.runInNewContext(legacySource, { module: legacyMod, exports: legacyMod.exports, wx, Uint8Array,
    require(id) { if (id === './parameter') return signer; return { getCachedDeviceFingerprint: () => 'test-device' }; } });
  const mod = { exports: {} };
  class FakeDate extends Date { static now() { return time.now(); } }
  vm.runInNewContext(streamSource, {
    module: mod, exports: mod.exports, wx, Uint8Array, ArrayBuffer, Promise, Date: FakeDate,
    setTimeout: time.setTimeout, clearTimeout: time.clearTimeout,
    require(id) {
      if (id === './parameter') return signer;
      if (id === './vendor/eventsource-parser/index') return require(path.join(root, 'vendor/eventsource-parser/index.js'));
      if (id === './ai-stream') return legacyMod.exports;
      if (id === './agent-api') return { getRun(no) {
        assert.equal(no, RUN); snapshotCalls++;
        if (options.deferredSnapshots) return new Promise((resolve, reject) => pendingSnapshots.push({ resolve, reject }));
        if (snapshotFailure) return Promise.reject(snapshotFailure);
        return Promise.resolve(clone(currentSnapshot));
      } };
      throw new Error(id);
    },
  });
  let watch;
  const start = () => {
    watch = mod.exports.watchRun({ taskNo: RUN, isCurrent: () => visible,
      onSnapshot(value) { snapshots.push(clone(value)); },
      onEvent(value) { events.push(clone(value)); return options.apply ? options.apply(value, watch) : undefined; },
      onConnection(value) { states.push(value); }, onError(value) { errors.push(value); },
    });
    return watch;
  };
  return { module: mod.exports, start, time, requests, snapshots, events, states, errors, pendingSnapshots,
    setSnapshot(value) { currentSnapshot = { ...currentSnapshot, ...value }; },
    failSnapshots(error) { snapshotFailure = error; },
    getSnapshot: () => clone(currentSnapshot), calls: () => snapshotCalls,
    changeToken(value) { token = value; }, hide() { visible = false; },
    network(isConnected) { if (networkHandler) networkHandler({ isConnected }); },
    gateCalls: () => gateCalls, token: () => token, networkAttached: () => !!networkHandler,
  };
}

function frame(id, event = 'message.delta', data = { delta: '中文🌳' }) { return `id: ${id}\nevent: ${event}\ndata: ${JSON.stringify(data)}\n\n`; }

test('Agent parser handles every UTF-8 byte boundary, CRLF, BOM and multi-line data', () => {
  const h = harness();
  const events = [], errors = [];
  const parser = h.module.createAgentEventParser({ taskNo: RUN, after: '9007199254740993', onEvent: value => events.push(value), onReset: error => errors.push(error) });
  const text = '\uFEFF: connected\r\n\r\nid: 9007199254740994\r\nevent: message.delta\r\ndata: {"delta":\r\ndata: "庭院🌳𠮷"}\r\n\r\n';
  for (const byte of Buffer.from(text)) parser.feed(Uint8Array.of(byte));
  assert.equal(events.length, 1); assert.equal(events[0].data.delta, '庭院🌳𠮷');
  assert.equal(parser.cursor(), '9007199254740994'); assert.equal(errors.length, 0);
});

test('Agent parser commits only applied complete frames and ignores duplicate IDs', () => {
  const h = harness();
  const events = [];
  const parser = h.module.createAgentEventParser({ taskNo: RUN, after: '0', onEvent: value => events.push(value), onReset() { throw new Error('unexpected reset'); } });
  parser.feed(Buffer.from('id: 99\n\n'));
  assert.equal(parser.cursor(), '0', 'onId is not an application checkpoint');
  parser.feed(Buffer.from(frame('1') + frame('1') + frame('2', 'message.delta', { delta: '第二段' })));
  assert.deepEqual(events.map(item => item.id), ['1', '2']);
  parser.feed(Buffer.from('id: 3\nevent: message.delta\ndata: {"delta":"未完整提交"}'));
  parser.close();
  assert.equal(parser.cursor(), '2'); assert.equal(events.length, 2);
});

test('Agent parser resets on gaps, bad JSON, unknown types, oversized complete frames and refused application', () => {
  for (const kind of ['gap', 'json', 'event', 'foreign', 'oversize', 'callback_false', 'callback_throw', 'async_callback', 'cursor_precision']) {
    const h = harness(); let resets = 0;
    const parser = h.module.createAgentEventParser({ taskNo: RUN, after: '0',
      onReset() { resets++; }, onEvent() { if (kind === 'callback_false') return false; if (kind === 'callback_throw') throw new Error('render'); if (kind === 'async_callback') return Promise.resolve(); },
    });
    const content = kind === 'gap' ? frame('2') : kind === 'json' ? 'id: 1\nevent: message.delta\ndata: {bad}\n\n'
      : kind === 'event' ? frame('1', 'raw.reasoning') : kind === 'foreign' ? frame('1', 'message.delta', { delta: 'x', task_no: 'run_' + '9'.repeat(32) })
      : kind === 'oversize' ? frame('1', 'message.delta', { delta: 'x'.repeat(40 << 10) })
      : kind === 'cursor_precision' ? frame('9007199254740993') : frame('1');
    parser.feed(Buffer.from(content));
    assert.equal(resets, 1, kind); assert.equal(parser.cursor(), '0', kind);
  }
});

test('Agent parser bounds an incomplete line and total connection bytes', () => {
  for (const content of ['data: ' + 'x'.repeat(70 << 10), ': ' + 'x'.repeat((8 << 20) + 1)]) {
    const h = harness(); let resets = 0;
    const parser = h.module.createAgentEventParser({ taskNo: RUN, after: '0', onEvent() {}, onReset() { resets++; } });
    parser.feed(Buffer.from(content));
    assert.equal(resets, 1);
  }
});

test('Agent watch loads a snapshot, signs a fresh 60-second GET and never completes from EOF', async () => {
  const h = harness(); h.setSnapshot({ last_event_id: '9007199254740993' });
  const watch = h.start(); await h.time.tick(0);
  assert.equal(h.snapshots.length, 1); assert.equal(h.requests.length, 1);
  const first = h.requests[0];
  assert.equal(first.options.timeout, 60000); assert.equal(first.options.enableChunked, true);
  assert.equal(first.options.header['Last-Event-ID'], '9007199254740993');
  assert.equal(first.options.header.signedPath, '/api/v1/miniprogram/agent/runs/' + RUN + '/events');
  assert.equal(first.options.header.signedBody, '{}');
  first.headers(); await h.time.tick(6000);
  h.setSnapshot({ usage: { input_tokens: 8 }, artifacts: [{ preview_url: 'https://new-signed-preview' }] });
  first.complete(); await h.time.tick(1000);
  assert.equal(h.snapshots.length, 2); assert.equal(h.snapshots[1].usage.input_tokens, 8);
  assert.equal(h.snapshots[1].last_event_id, h.snapshots[0].last_event_id, 'same head still updates URLs and usage');
  assert.equal(h.requests.length, 2); assert.notEqual(h.requests[1].options.header.tm, first.options.header.tm);
  assert.ok(!h.states.includes('stopped')); watch.stop();
});

test('Agent watch only releases pre-header chunks after validating the SSE content type', async () => {
  const h = harness(); const watch = h.start(); await h.time.tick(0);
  h.requests[0].push(frame('1')); assert.equal(h.events.length, 0);
  h.requests[0].headers(); assert.equal(h.events.length, 1);
  watch.stop();
});

test('Agent watch invalidates late headers, chunks, HTTP callbacks and snapshot promises', async () => {
  const h = harness({ deferredSnapshots: true }); const watch = h.start(); await h.time.tick(0);
  watch.refresh(); await h.time.tick(0);
  h.pendingSnapshots[0].resolve({ ...h.getSnapshot(), assistant_message: { content_text: 'STALE' } }); await drain();
  assert.equal(h.snapshots.length, 0);
  h.pendingSnapshots[1].resolve(h.getSnapshot()); await drain();
  const first = h.requests[0]; first.headers();
  watch.refresh(); await h.time.tick(0);
  first.headers(); first.push(frame('1')); first.complete(); first.fail();
  assert.equal(h.events.length, 0); assert.equal(h.pendingSnapshots.length, 3);
  watch.stop();
});

test('Agent watch account change blocks old stream delivery and further recovery work', async () => {
  const h = harness(); h.start(); await h.time.tick(0);
  const first = h.requests[0]; h.changeToken('account-b');
  first.headers(); first.push(frame('1')); first.fail();
  await h.time.tick(60000);
  assert.equal(h.events.length, 0); assert.equal(h.calls(), 1); assert.equal(h.networkAttached(), false);
});

test('Agent watch refreshes artifact and terminal events then stops only on an authoritative terminal snapshot', async () => {
  const h = harness(); const watch = h.start(); await h.time.tick(0);
  h.requests[0].headers(); h.setSnapshot({ last_event_id: '1', artifacts: [{ artifact_id: 'art_' + '4'.repeat(32), preview_url: 'https://preview' }] });
  h.requests[0].push(frame('1', 'artifact.created', { artifact_id: 'art_' + '4'.repeat(32) }));
  await h.time.tick(0);
  assert.equal(h.snapshots[1].artifacts.length, 1); assert.equal(h.requests[0].aborted, 1);
  h.requests[1].headers(); h.setSnapshot({ last_event_id: '2', status: 'cancel_requested' });
  h.requests[1].push(frame('2', 'run.cancelled', { status: 'cancelled' }));
  await h.time.tick(0);
  assert.equal(h.snapshots[2].status, 'cancel_requested'); assert.ok(!h.states.includes('stopped'));
  h.setSnapshot({ status: 'cancelled', last_event_id: '3' });
  h.requests[2].headers(); h.requests[2].push(frame('3', 'run.cancelled', { status: 'cancelled' }));
  await h.time.tick(0);
  assert.equal(h.states.at(-1), 'stopped'); const count = h.calls(); await h.time.tick(60000); assert.equal(h.calls(), count);
  watch.stop();
});

test('Agent watch terminal and fatal auto-stop still allow explicit refresh, while dispose cannot revive', async () => {
  const h = harness(); h.setSnapshot({ status: 'completed', last_event_id: '7', artifacts: [{ preview_url: 'https://old' }] });
  const watch = h.start(); await h.time.tick(0);
  h.setSnapshot({ artifacts: [{ preview_url: 'https://fresh' }] }); watch.refresh(); await h.time.tick(0);
  assert.equal(h.snapshots.length, 2); assert.equal(h.snapshots[1].artifacts[0].preview_url, 'https://fresh');
  h.failSnapshots(Object.assign(new Error('not found'), { statusCode: 404 })); watch.refresh(); await h.time.tick(0);
  assert.equal(h.errors.at(-1).recoverable, false);
  h.failSnapshots(null); watch.refresh(); await h.time.tick(0); assert.equal(h.snapshots.length, 3);
  watch.stop(); const count = h.calls(); watch.refresh(); await h.time.tick(60000); assert.equal(h.calls(), count);
});

test('Agent watch preserves the real global login guard when SSE headers report 401', async () => {
  const h = harness({ globalGuard: true }); h.start(); await h.time.tick(0);
  const stream = h.requests[0]; stream.headers(401, 'application/json');
  assert.equal(stream.aborted, 0, 'native guarded success must still receive the authentication response');
  stream.push('{"code":401,"msg":"expired"}'); assert.equal(h.events.length, 0);
  stream.complete(401); await drain();
  assert.equal(h.gateCalls(), 1); assert.equal(h.token(), '');
  await h.time.tick(60000); assert.equal(h.calls(), 1);
});

test('Agent watch falls back to bounded polling and pauses for offline/hidden pages', async () => {
  const h = harness({ unsupported: true }); const watch = h.start(); await h.time.tick(0);
  assert.equal(h.states.at(-1), 'polling'); assert.equal(h.requests[0].aborted, 1);
  await h.time.tick(2500); assert.equal(h.calls(), 2); assert.equal(h.requests.length, 1);
  h.network(false); const offlineCalls = h.calls(); await h.time.tick(60000); assert.equal(h.calls(), offlineCalls);
  h.network(true); await h.time.tick(0); assert.equal(h.calls(), offlineCalls + 1);
  h.hide(); await h.time.tick(3000); const hiddenCalls = h.calls(); await h.time.tick(60000);
  assert.equal(h.calls(), hiddenCalls); assert.equal(h.networkAttached(), false); watch.stop();
});

test('Agent watch backs off failed streams and snapshots without busy looping', async () => {
  const h = harness(); const watch = h.start(); await h.time.tick(0);
  h.requests[0].fail(); await h.time.tick(1000);
  h.requests[1].fail(); await h.time.tick(2000);
  h.requests[2].fail(); await h.time.tick(4000);
  assert.equal(h.requests.length, 3); assert.equal(h.states.at(-1), 'polling');
  h.failSnapshots(Object.assign(new Error('unavailable'), { statusCode: 503 }));
  const before = h.calls(); await h.time.tick(2500); assert.equal(h.calls(), before + 1);
  await h.time.tick(2499); assert.equal(h.calls(), before + 1);
  await h.time.tick(1); assert.equal(h.calls(), before + 2);
  assert.ok(h.time.count() <= 1); watch.stop();
});

test('Agent watch resets after application rejects a frame and bounds bytes before headers', async () => {
  for (const mode of ['apply', 'buffer']) {
    const h = harness({ apply: () => false }); const watch = h.start(); await h.time.tick(0);
    if (mode === 'apply') { h.requests[0].headers(); h.requests[0].push(frame('1')); }
    else h.requests[0].push(Buffer.alloc((256 << 10) + 1, 65));
    assert.equal(h.requests[0].aborted, 1); await h.time.tick(1000);
    assert.equal(h.calls(), 2); assert.equal(h.requests[1].options.header['Last-Event-ID'], '0'); watch.stop();
  }
});

test('Agent parser generated runtime is deterministic and has no browser/Node transport imports', () => {
  for (const name of ['index.js', 'parse.js', 'errors.js']) {
    const content = fs.readFileSync(path.join(root, 'vendor/eventsource-parser', name), 'utf8');
    assert.doesNotMatch(content, /require\(["'](?:node:|http|https|stream|\.\/stream)/);
  }
  const api = fs.readFileSync(path.join(root, 'agent-api.ts'), 'utf8').replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
  assert.equal(api, fs.readFileSync(path.join(root, 'agent-api.js'), 'utf8'));
  const stream = fs.readFileSync(path.join(root, 'agent-stream.ts'), 'utf8').replace(/^\/\/ @ts-nocheck\n/, '').replace(/\nexport \{\};\n?$/, '\n');
  assert.equal(stream, streamSource);
});
