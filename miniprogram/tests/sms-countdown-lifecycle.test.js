'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');
const vm = require('node:vm');
const root = path.join(__dirname, '../miniprogram');

// The real pages run only against a virtual clock. Network calls are counted, never dispatched.
function harness(name) {
  let page, now = 1_000_000, next = 0, requested = 0;
  const jobs = new Map(), writes = [];
  const timers = {
    Date: class extends Date { static now() { return now; } },
    setTimeout(fn, delay) { jobs.set(++next, { fn, delay }); return next; },
    setInterval(fn, delay) { jobs.set(++next, { fn, delay, interval: true }); return next; },
    clearInterval(id) { jobs.delete(id); }, clearTimeout(id) { jobs.delete(id); },
  };
  const wx = {
    getStorageSync() { return ''; }, showToast() {},
    request() { requested++; throw new Error('No network in countdown tests'); },
  };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages', name, name + '.js'), 'utf8'), {
    ...timers, wx, exports: {},
    require(id) {
      if (id.endsWith('/pending-invite')) return require('./pending-invite-runtime')(wx);
      if (id.endsWith('/sms-countdown')) {
        const exports = {};
        vm.runInNewContext(fs.readFileSync(path.join(root, 'utils/sms-countdown.js'), 'utf8'), { ...timers, exports });
        return exports;
      }
      return { resolveAssetPath: v => v };
    },
    Page(def) {
      page = { ...def, setData(patch) {
        if ('smsCountdown' in patch) writes.push(patch.smsCountdown);
        Object.assign(this.data, patch);
      } };
    },
  });
  page.initNavLayout = () => {};
  page.onLoad({}); page.onShow?.();
  return {
    page, jobs, writes, requested: () => requested,
    start: () => name === 'login' ? page.startSmsCountdown() : page.startCountdown(),
    advance(ms) { now += ms; },
    fire() {
      const [id, job] = [...jobs.entries()][0];
      if (!job.interval) jobs.delete(id);
      job.fn();
    },
  };
}

for (const name of ['login', 'phonebind']) {
  test(name + ' hides its countdown without shortening the 60-second limit or writing from stale ticks', async () => {
    const h = harness(name); h.start();
    assert.deepEqual(h.writes, [60]);
    const oldTick = [...h.jobs.values()][0].fn;
    h.advance(1250); h.fire();
    h.page.onHide?.();
    assert.equal(h.jobs.size, 0);
    h.advance(10_000); oldTick();
    assert.deepEqual(h.writes, [60, 59]);
    h.page.onShow?.(); h.page.onShow?.(); oldTick();
    assert.equal(h.page.data.smsCountdown, 49);
    assert.equal(h.jobs.size, 1);
    assert.deepEqual(h.writes, [60, 59, 49]);
    h.advance(48_749); h.fire();
    assert.equal(h.page.data.smsCountdown, 1);
    h.page.data.phone = '13800000000';
    await h.page.sendSmsCode();
    assert.equal(h.requested(), 0);
    h.advance(1); h.fire();
    assert.equal(h.page.data.smsCountdown, 0);
    assert.equal(h.jobs.size, 0);
  });

  test(name + ' resumes an expired countdown at zero and ignores queued work after unload', () => {
    const h = harness(name); h.start(); const tick = [...h.jobs.values()][0].fn;
    h.page.onHide?.(); h.advance(75_000); h.page.onShow?.();
    assert.deepEqual(h.writes, [60, 0]);
    h.page.onUnload(); tick(); h.start();
    assert.equal(h.jobs.size, 0);
    assert.deepEqual(h.writes, [60, 0]);
  });

  test(name + ' defers a late countdown start until visible and keeps its original deadline', () => {
    const h = harness(name); h.page.onHide?.();
    h.start(); h.advance(13_100);
    assert.equal(h.jobs.size, 0);
    assert.deepEqual(h.writes, []);
    h.page.onShow?.();
    assert.deepEqual(h.writes, [47]);
    h.page.onHide?.(); h.advance(46_900); h.page.onShow?.();
    assert.deepEqual(h.writes, [47, 0]);
    assert.equal(h.requested(), 0);
  });
}
