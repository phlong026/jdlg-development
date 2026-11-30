// @ts-nocheck
'use strict';

const api = require('./agent-api');
const { createParser } = require('./vendor/eventsource-parser/index');
const { arrayBufferToString } = require('./ai-stream');
const { generateRequestParams, paramsToHeaders } = require('./parameter');
const ORIGIN = 'https://api.jiadilingguang.com';
const PREFIX = '/api/v1/miniprogram/agent';
const MAX_SEQUENCE = '18446744073709551615';
const TERMINAL = new Set(['completed', 'failed', 'cancelled']);
const EVENTS = new Set(['run.status', 'step.updated', 'message.delta', 'attachment.processed', 'artifact.created', 'tool.started', 'tool.completed', 'run.completed', 'run.failed', 'run.cancelled']);
const STATUSES = new Set(['queued', 'validating', 'preparing_files', 'understanding', 'waiting_tool', 'executing_tool', 'waiting_child_task', 'finalizing', 'retry_waiting', 'completed', 'failed', 'cancel_requested', 'cancelled']);
const MAX_STREAM_BYTES = 8 << 20;
const MAX_PENDING_BYTES = 256 << 10;
const MAX_EVENT_BYTES = 32 << 10;

function streamError(code, message, extra) { return Object.assign(new Error(message), { code }, extra || {}); }
function tokenNow() { return String(wx.getStorageSync('token') || ''); }
function sequence(value) { return typeof value === 'string' && /^(0|[1-9]\d{0,19})$/.test(value) && (value.length < MAX_SEQUENCE.length || value <= MAX_SEQUENCE); }
function compareSequence(left, right) { return left.length === right.length ? left === right ? 0 : left < right ? -1 : 1 : left.length < right.length ? -1 : 1; }
function nextSequence(value) {
  if (value === MAX_SEQUENCE) return '';
  const digits = value.split('');
  for (let i = digits.length - 1; i >= 0; i--) {
    if (digits[i] !== '9') { digits[i] = String(Number(digits[i]) + 1); return digits.join(''); }
    digits[i] = '0';
  }
  return '1' + digits.join('');
}
function utf8Size(value) {
  let size = 0;
  for (const character of value) { const point = character.codePointAt(0); size += point <= 0x7f ? 1 : point <= 0x7ff ? 2 : point <= 0xffff ? 3 : 4; }
  return size;
}
function plainObject(value) { return !!value && typeof value === 'object' && !Array.isArray(value); }

// Retain at most three bytes of an unfinished UTF-8 character. The existing
// decoder is only called with whole code points, independently of SSE lines.
function byteDecoder() {
  let pending = new Uint8Array(0);
  return {
    feed(bytes) {
      const combined = new Uint8Array(pending.length + bytes.length);
      combined.set(pending); combined.set(bytes, pending.length);
      let end = combined.length;
      let lead = end - 1;
      while (lead >= Math.max(0, end - 4) && combined[lead] >= 0x80 && combined[lead] <= 0xbf) lead--;
      if (lead >= 0) {
        const first = combined[lead];
        const expected = first >= 0xc2 && first <= 0xdf ? 2 : first >= 0xe0 && first <= 0xef ? 3 : first >= 0xf0 && first <= 0xf4 ? 4 : 0;
        if (expected && end - lead < expected) end = lead;
      }
      pending = combined.slice(end);
      return arrayBufferToString(combined.slice(0, end).buffer);
    },
    reset() { pending = new Uint8Array(0); },
  };
}

/** Pure byte-to-event boundary. Cursor changes only after synchronous apply. */
function createAgentEventParser(options) {
  let cursor = options.after;
  let closed = false;
  let received = 0;
  const decoder = byteDecoder();
  let parser;
  const resetRequired = () => {
    if (closed) return;
    closed = true;
    decoder.reset();
    if (parser) parser.reset();
    if (typeof options.onReset === 'function') options.onReset(streamError('AGENT_STREAM_RESET', '任务记录需要重新同步'));
  };
  if (!sequence(cursor) || !/^run_[0-9a-f]{32}$/.test(options.taskNo || '')) throw streamError('AGENT_INVALID_INPUT', '任务编号或事件位置无效', { statusCode: 400 });
  parser = createParser({
    maxBufferSize: 64 << 10,
    onError: resetRequired,
    onComment() { if (!closed && typeof options.onComment === 'function') options.onComment(); },
    onEvent(frame) {
      if (closed) return;
      if (!sequence(frame.id) || frame.id === '0' || !EVENTS.has(frame.event) || utf8Size(frame.data) > MAX_EVENT_BYTES) { resetRequired(); return; }
      if (compareSequence(frame.id, cursor) <= 0) return;
      if (frame.id !== nextSequence(cursor)) { resetRequired(); return; }
      let data;
      try { data = JSON.parse(frame.data); } catch (_) { resetRequired(); return; }
      if (!plainObject(data) || data.task_no !== undefined && data.task_no !== options.taskNo) { resetRequired(); return; }
      if (frame.event === 'message.delta' && (typeof data.delta !== 'string' || !data.delta || utf8Size(data.delta) > 16 << 10)) { resetRequired(); return; }
      if (frame.event === 'run.status' && !STATUSES.has(data.status)) { resetRequired(); return; }
      if (TERMINAL.has(frame.event.slice(4)) && (frame.event !== 'run.' + data.status || !TERMINAL.has(data.status))) { resetRequired(); return; }
      try {
        const applied = typeof options.onEvent === 'function' ? options.onEvent({ id: frame.id, event: frame.event, data }) : false;
        if (applied === false || applied && typeof applied.then === 'function') { resetRequired(); return; }
      } catch (_) { resetRequired(); return; }
      if (!closed) cursor = frame.id;
    },
  });
  return {
    feed(buffer) {
      if (closed) return;
      try {
        const bytes = buffer instanceof Uint8Array ? buffer : new Uint8Array(buffer);
        received += bytes.byteLength;
        if (received > MAX_STREAM_BYTES) { resetRequired(); return; }
        parser.feed(decoder.feed(bytes));
      } catch (_) { resetRequired(); }
    },
    close() { closed = true; decoder.reset(); parser.reset(); },
    cursor() { return cursor; },
  };
}

function contentType(headers) {
  const key = Object.keys(headers || {}).find(name => name.toLowerCase() === 'content-type');
  return key ? String(headers[key]).toLowerCase() : '';
}

function httpError(status, response) {
  const messages = { 400: '任务查询参数无效', 401: '请先登录', 403: '当前账号无权查看此任务', 404: '任务不存在', 409: '任务记录需要重新同步', 429: '订阅较多，正在稍后重试' };
  const headers = response && response.header || {};
  const retryKey = Object.keys(headers).find(name => name.toLowerCase() === 'retry-after');
  const retry = retryKey && /^\d{1,4}$/.test(String(headers[retryKey])) ? Number(headers[retryKey]) * 1000 : 0;
  return streamError('AGENT_STREAM_HTTP', messages[status] || '任务连接暂不可用', { statusCode: status, retryAfterMs: Math.min(30000, retry) });
}

/**
 * One page/session-scoped subscription. Every recovery aborts the previous
 * stream and reloads a complete snapshot; EOF never completes a business Run.
 * onEvent is synchronous. Page rendering may be batched after its state update.
 */
function watchRun(options) {
  const taskNo = options && options.taskNo;
  const token = tokenNow();
  let stopped = false;
  let idle = false;
  let epoch = 0;
  let task = null;
  let timer = null;
  let eventParser = null;
  let connection = '';
  let cursor = '0';
  let polling = false;
  let streamFailures = 0;
  let snapshotFailures = 0;
  let offline = false;
  let networkHandler = null;

  const scopeCurrent = () => {
    if (stopped || tokenNow() !== token) return false;
    try { return typeof options.isCurrent !== 'function' || options.isCurrent() !== false; } catch (_) { return false; }
  };
  const notify = (name, value) => {
    if (!scopeCurrent()) return;
    try { if (typeof options[name] === 'function') options[name](value); } catch (_) {}
  };
  const state = value => {
    if (connection === value) return;
    connection = value;
    notify('onConnection', value);
  };
  const invalidate = () => {
    epoch++;
    if (timer !== null) { clearTimeout(timer); timer = null; }
    const previous = task; task = null;
    const previousParser = eventParser; eventParser = null;
    if (previousParser) previousParser.close();
    if (previous && typeof previous.abort === 'function') { try { previous.abort(); } catch (_) {} }
  };
  const stop = () => {
    if (stopped) return;
    const shouldNotify = scopeCurrent();
    invalidate();
    if (shouldNotify) state('stopped');
    stopped = true;
    if (networkHandler && typeof wx.offNetworkStatusChange === 'function') wx.offNetworkStatusChange(networkHandler);
    networkHandler = null;
  };
  const stopAutomatic = () => {
    if (!scopeCurrent()) { stop(); return; }
    invalidate();
    idle = true;
    state('stopped');
  };
  const active = expected => {
    if (!scopeCurrent()) { stop(); return false; }
    return expected === epoch;
  };
  const schedule = (fn, delay) => {
    if (!scopeCurrent()) { stop(); return; }
    if (offline) return;
    const expected = epoch;
    if (timer !== null) clearTimeout(timer);
    timer = setTimeout(() => { timer = null; if (active(expected)) fn(); }, Math.max(0, delay));
  };
  const report = (error, recoverable) => notify('onError', Object.assign(error || streamError('AGENT_STREAM_ERROR', '任务连接暂不可用'), { recoverable }));
  const fatal = error => !!error && (error.sessionChanged || [400, 401, 403, 404, 428].includes(error.statusCode));

  const reload = (reason, delay = 0) => {
    if (!scopeCurrent()) { stop(); return; }
    invalidate();
    state(polling ? 'polling' : reason === 'initial' ? 'loading' : 'reconnecting');
    schedule(loadSnapshot, delay);
  };
  const recover = (error, normalEOF = false) => {
    if (!scopeCurrent()) { stop(); return; }
    if (fatal(error)) { report(error, false); stopAutomatic(); return; }
    if (!normalEOF) streamFailures++;
    if (streamFailures >= 3) polling = true;
    if (error && error.statusCode !== 409) report(error, true);
    const delay = Math.max(error && error.retryAfterMs || 0, normalEOF ? 1000 : Math.min(10000, 1000 * Math.pow(2, Math.min(streamFailures - 1, 4))));
    reload('recovery', polling ? Math.max(2500, delay) : delay);
  };

  function openStream(expected) {
    if (!active(expected) || offline) return;
    const path = PREFIX + '/runs/' + taskNo + '/events';
    const device = String(wx.getStorageSync('device_fingerprint') || '');
    let headers;
    try { headers = paramsToHeaders(generateRequestParams(token, {}, path, device)); }
    catch (_) { recover(streamError('AGENT_STREAM_AUTH', '任务连接暂不可用')); return; }
    headers.Accept = 'text/event-stream';
    headers['Last-Event-ID'] = cursor;
    let headersAccepted = false;
    let rejectedStatus = 0;
    let receivedBytes = 0;
    let bufferedBytes = 0;
    let buffered = [];
    const began = Date.now();
    let requestEnded = false;
    const parser = createAgentEventParser({
      taskNo, after: cursor,
      onReset(error) { if (active(expected) && !requestEnded) recover(error); },
      onEvent(event) {
        if (!active(expected) || requestEnded) return false;
        let applied;
        try { applied = typeof options.onEvent === 'function' ? options.onEvent(event) : false; }
        catch (_) { return false; }
        if (!active(expected)) return false;
        if (applied === false || applied && typeof applied.then === 'function') return false;
        cursor = event.id;
        streamFailures = 0;
        if (event.event === 'artifact.created' || TERMINAL.has(event.data.status) && event.event.startsWith('run.')) reload('event');
        return true;
      },
    });
    eventParser = parser;
    let nativeTask;
    try {
      nativeTask = wx.request({
        url: ORIGIN + path, method: 'GET', data: {}, header: headers,
        enableChunked: true, responseType: 'arraybuffer', dataType: 'text', timeout: 60000,
        success(response) {
          if (!active(expected) || requestEnded) return;
          requestEnded = true;
          const status = Number(response && response.statusCode || 0);
          if (status !== 200) { recover(httpError(status, response)); return; }
          // An unsupported chunk implementation or JSON response can never be
          // interpreted as successful task completion. A fresh snapshot wins.
          if (!headersAccepted) { polling = true; recover(streamError('AGENT_STREAM_UNSUPPORTED', '正在通过任务快照同步进度')); return; }
          const normalEOF = Date.now() - began >= 5000;
          recover(null, normalEOF);
        },
        fail(error) {
          if (!active(expected) || requestEnded) return;
          requestEnded = true;
          if (error && error.sessionChanged) { stop(); return; }
          recover(streamError('AGENT_NETWORK_ERROR', '网络连接中断，正在重新同步任务', { networkError: true }));
        },
      });
    } catch (_) { parser.close(); recover(streamError('AGENT_NETWORK_ERROR', '任务连接暂不可用', { networkError: true })); return; }
    if (!active(expected)) { if (nativeTask && nativeTask.abort) nativeTask.abort(); return; }
    task = nativeTask;
    if (!task || typeof task.onChunkReceived !== 'function' || typeof task.onHeadersReceived !== 'function') {
      polling = true;
      reload('unsupported', 2500);
      return;
    }
    try {
      task.onHeadersReceived(response => {
        if (!active(expected) || requestEnded) return;
        const status = Number(response && response.statusCode || 0);
        if (status && status !== 200) {
          // Let the guarded HTTP completion handle login/profile responses;
          // do not abort before its current-session authentication callback.
          rejectedStatus = status;
          buffered = []; bufferedBytes = 0;
          return;
        }
        if (!/^text\/event-stream(?:\s*;|\s*$)/.test(contentType(response && response.header))) {
          // Wait for the HTTP completion status/body instead of parsing JSON
          // error chunks as SSE. The bounded queue is discarded immediately.
          buffered = []; bufferedBytes = 0;
          return;
        }
        headersAccepted = true;
        state('live');
        const chunks = buffered; buffered = []; bufferedBytes = 0;
        for (const bytes of chunks) { if (!active(expected)) break; parser.feed(bytes); }
      });
      task.onChunkReceived(response => {
        if (!active(expected) || requestEnded) return;
        let bytes;
        try { bytes = new Uint8Array(response.data); } catch (_) { recover(streamError('AGENT_STREAM_RESET', '任务记录需要重新同步')); return; }
        receivedBytes += bytes.byteLength;
        if (receivedBytes > MAX_STREAM_BYTES) { recover(streamError('AGENT_STREAM_LIMIT', '任务记录需要重新同步')); return; }
        if (rejectedStatus) return;
        if (!headersAccepted) {
          bufferedBytes += bytes.byteLength;
          if (bufferedBytes > MAX_PENDING_BYTES) { recover(streamError('AGENT_STREAM_LIMIT', '任务记录需要重新同步')); return; }
          buffered.push(bytes);
          return;
        }
        parser.feed(bytes);
      });
    } catch (_) {
      polling = true;
      reload('unsupported', 2500);
    }
  }

  function loadSnapshot() {
    const expected = epoch;
    if (!active(expected) || offline) return;
    Promise.resolve().then(() => {
      if (!active(expected)) return null;
      return api.getRun(taskNo);
    }).then(snapshot => {
      if (!snapshot || !active(expected)) return;
      if (snapshot.task_no !== taskNo || !sequence(snapshot.last_event_id) || !STATUSES.has(snapshot.status)) throw streamError('AGENT_INVALID_RESPONSE', '任务记录暂不可读取');
      // Equal cursors are still fresh snapshots: usage and signed preview URLs
      // can change without a newly persisted event.
      if (typeof options.onSnapshot === 'function') options.onSnapshot(snapshot);
      if (!active(expected)) return;
      cursor = snapshot.last_event_id;
      snapshotFailures = 0;
      if (TERMINAL.has(snapshot.status)) { stopAutomatic(); return; }
      if (polling) { state('polling'); schedule(() => reload('poll'), 2500); }
      else openStream(expected);
    }).catch(error => {
      if (!active(expected)) return;
      if (fatal(error)) { report(error, false); stopAutomatic(); return; }
      snapshotFailures++;
      report(error, true);
      reload('snapshot-error', Math.max(error && error.retryAfterMs || 0, Math.min(30000, 2500 * Math.pow(2, Math.min(snapshotFailures - 1, 4)))));
    });
  }

  const refresh = () => {
    if (!scopeCurrent()) { stop(); return; }
    idle = false;
    reload('refresh');
  };
  if (!token || !/^run_[0-9a-f]{32}$/.test(taskNo || '')) {
    Promise.resolve().then(() => { if (scopeCurrent()) report(streamError('AGENT_INVALID_INPUT', token ? '任务编号无效' : '请先登录', { statusCode: token ? 400 : 401 }), false); stop(); });
    return { stop, refresh };
  }
  if (typeof wx.onNetworkStatusChange === 'function') {
    networkHandler = event => {
      if (!scopeCurrent()) { stop(); return; }
      offline = !!event && event.isConnected === false;
      if (idle) return;
      if (offline) { invalidate(); state('reconnecting'); }
      else reload('network-restored');
    };
    wx.onNetworkStatusChange(networkHandler);
  }
  reload('initial');
  return { stop, refresh };
}

module.exports = { watchRun, createAgentEventParser };
export {};
