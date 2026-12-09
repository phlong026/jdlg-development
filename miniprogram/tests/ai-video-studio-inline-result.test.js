'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const script = path.join(__dirname, '../miniprogram/pages/aivideostudio/components/inline-result/inline-result.js');

function deferred() {
  let resolve;
  const promise = new Promise(done => { resolve = done; });
  return { promise, resolve };
}

function runtime(api) {
  let component, token = 'account-a';
  const timers = new Map(), events = [], navigations = [];
  vm.runInNewContext(fs.readFileSync(script, 'utf8'), {
    Component: definition => { component = definition; },
    require: () => ({ ORIGIN: 'https://example.test', ...api }),
    wx: { getStorageSync: () => token, navigateTo: options => navigations.push(options.url) },
    setTimeout(fn, delay) { const id = Symbol(); timers.set(id, { fn, delay }); return id; },
    clearTimeout(id) { timers.delete(id); },
  });
  const instance = {
    ...component.methods,
    data: { ...component.data, batchId: 'batch-first' },
    setData(patch) { Object.assign(this.data, patch); },
    triggerEvent(name, detail) { events.push({ name, detail }); },
  };
  return {
    instance, timers, events, navigations,
    attach: () => component.lifetimes.attached.call(instance),
    detach: () => component.lifetimes.detached.call(instance),
    hide: () => component.pageLifetimes.hide.call(instance),
    show: () => component.pageLifetimes.show.call(instance),
    swap(id) { instance.data.batchId = id; return component.properties.batchId.observer.call(instance); },
    switchAccount() { token = 'account-b'; },
    poll() {
      const [id, next] = timers.entries().next().value;
      timers.delete(id);
      return next.fn();
    },
  };
}

test('loads and polls one batch in place, stopping on terminal status', async () => {
  const calls = [];
  const app = runtime({ getBatch: async id => {
    calls.push(id);
    return { status: calls.length > 1 ? 'completed' : 'uncertain', results: [] };
  } });
  await app.attach();
  await app.show();
  assert.equal(app.instance.data.statusLabel, '待核对');
  assert.equal(app.timers.size, 1);
  await app.poll();
  assert.equal(app.instance.data.statusLabel, '已完成');
  assert.equal(app.timers.size, 0);
  assert.deepEqual(calls, ['batch-first', 'batch-first']);
});

test('a hidden or superseded request cannot replace the current batch', async () => {
  const old = deferred(), later = deferred();
  let call = 0;
  const app = runtime({ getBatch: async () => {
    call++;
    if (call === 1) return old.promise;
    if (call === 2) return later.promise;
    return { status: 'completed', results: [{ result_id: 'current', status: 'completed' }] };
  } });
  const initial = app.attach();
  app.hide();
  const resumed = app.show();
  await app.swap('batch-new');
  old.resolve({ status: 'failed' });
  later.resolve({ status: 'running' });
  await Promise.all([initial, resumed]);
  assert.equal(app.instance.data.statusLabel, '已完成');
  assert.equal(app.instance.data.results[0].result_id, 'current');
  assert.equal(app.timers.size, 0);
});

test('manual retry refreshes the same batch after a network error', async () => {
  const calls = [];
  const app = runtime({ getBatch: async id => {
    calls.push(id);
    if (calls.length === 1) throw new Error('网络不可用');
    return { status: 'running', results: [] };
  } });
  await app.attach();
  assert.match(app.instance.data.loadError, /网络不可用/);
  assert.equal(app.timers.values().next().value.delay, 6000);
  await app.instance.retry();
  assert.equal(app.instance.data.loadError, '');
  assert.deepEqual(calls, ['batch-first', 'batch-first']);
  app.detach();
  assert.equal(app.timers.size, 0);
});

test('opens full-screen playback and drops late playback after an account change', async () => {
  const late = deferred(), played = [];
  const app = runtime({
    getBatch: async () => ({ status: 'completed', results: [{ result_id: 'result-current', status: 'succeeded', result_url: 'https://supplier.test/direct' }] }),
    playback: id => { played.push(id); return played.length === 1 ? Promise.resolve({ url: '/signed-playback' }) : late.promise; },
  });
  await app.attach();
  const event = { currentTarget: { dataset: { id: 'result-current' } } };
  await app.instance.play(event);
  assert.equal(app.instance.data.previewURL, 'https://example.test/signed-playback');
  assert.equal(app.instance.data.results[0].playback_url, undefined);
  await app.instance.play(event);
  assert.equal(played.length, 1);
  app.instance.closeVideoPreview();
  assert.equal(app.instance.data.previewURL, '');
  assert.deepEqual(app.events.map(event => [event.name, event.detail.visible]), [['previewchange', true], ['previewchange', false]]);
  const request = app.instance.play(event);
  app.hide();
  app.switchAccount();
  late.resolve({ url: '/previous-account' });
  await request;
  assert.equal(app.instance.data.previewURL, '');
  assert.deepEqual(played, ['result-current', 'result-current']);
});

test('closes preview on player failure and acquires a fresh URL on next play', async () => {
  let played = 0;
  const app = runtime({
    getBatch: async () => ({ status: 'completed', results: [{ result_id: 'result-current', status: 'completed' }] }),
    playback: async () => ({ url: 'https://example.test/signed-' + ++played }),
  });
  await app.attach();
  const event = { currentTarget: { dataset: { id: 'result-current' } } };
  await app.instance.play(event);
  app.instance.onVideoPreviewError();
  assert.equal(app.instance.data.previewURL, '');
  assert.match(app.instance.data.actionError, /重新获取/);
  await app.instance.play(event);
  assert.equal(app.instance.data.previewURL, 'https://example.test/signed-2');
  app.hide();
  assert.equal(app.instance.data.previewURL, '');
});

test('authorization failure stops polling and clears the former task data', async () => {
  let calls = 0;
  const app = runtime({ getBatch: async () => {
    calls++;
    if (calls > 1) throw Object.assign(new Error('成片不可访问'), { statusCode: 403 });
    return { status: 'running', results: [{ result_id: 'private', status: 'queued' }] };
  } });
  await app.attach();
  await app.poll();
  assert.equal(app.instance.data.results.length, 0);
  assert.equal(app.instance.data.batch, null);
  assert.equal(app.timers.size, 0);
  assert.match(app.instance.data.loadError, /不可访问/);
});

test('cancel affects one eligible batch once and closing only closes the card', async () => {
  const cancelled = [], done = deferred();
  const app = runtime({
    getBatch: async () => ({ status: cancelled.length ? 'cancelled' : 'queued', can_cancel: !cancelled.length }),
    cancelBatch: id => { cancelled.push(id); return done.promise; },
  });
  await app.attach();
  const cancellation = app.instance.cancelQueued();
  await app.instance.cancelQueued();
  done.resolve();
  await cancellation;
  assert.deepEqual(cancelled, ['batch-first']);
  assert.equal(app.instance.data.statusLabel, '已取消');
  app.instance.close();
  assert.equal(app.events[0].name, 'close');
  assert.deepEqual(cancelled, ['batch-first']);
});

test('use a completed video opens its exact batch and result', async () => {
  const app = runtime({getBatch: async () => ({status: 'completed', results: [
    { result_id: 'first', status: 'completed' }, { result_id: 'second', status: 'completed' },
  ]})});
  await app.attach();
  app.instance.useResult({currentTarget: {dataset: {id: 'second'}}});
  assert.deepEqual(app.navigations, ['/pages/aivideostudio/detail?batch_id=batch-first&result_id=second']);
  app.switchAccount();
  app.instance.useResult({currentTarget: {dataset: {id: 'first'}}});
  assert.equal(app.navigations.length, 1);
});

test('in-progress task opens batch details without selecting an output', async () => {
  const app = runtime({ getBatch: async () => ({ status: 'running', results: [] }) });
  await app.attach();
  app.instance.openTaskDetail();
  assert.deepEqual(app.navigations, ['/pages/aivideostudio/detail?batch_id=batch-first']);
  app.switchAccount();
  app.instance.openTaskDetail();
  assert.equal(app.navigations.length, 1);
});
