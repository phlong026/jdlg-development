'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { sendRenderedShareView, cancelRenderedShareView } = require('../miniprogram/utils/private-share-view');
const fs = require('node:fs');
const path = require('node:path');

test('customers can view the shared note or package without a manual receipt action', () => {
  for (const page of ['projectnoteview', 'projectpackageview']) {
    const wxml = fs.readFileSync(path.join(__dirname, '../miniprogram/pages', page, page + '.wxml'), 'utf8');
    assert.doesNotMatch(wxml, /bindtap="acknowledgeRead"|告知设计师我已查看/);
    assert.match(wxml, /bindtap="confirmVersion"/);
  }
});

test('a transient failure while reading retries the original event without a second tap', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const ids = [], attempt = { eventID: 'view-event' };
  const send = async id => { ids.push(id); if (ids.length === 1) throw new Error('offline'); };
  await sendRenderedShareView(attempt, () => true, send);
  assert.deepEqual(ids, ['view-event']);
  t.mock.timers.tick(2000);
  await new Promise(resolve => setImmediate(resolve));
  await sendRenderedShareView(attempt, () => true, send);
  assert.deepEqual(ids, ['view-event', 'view-event']);
});

test('a visible reader recovers the same id after 5s and 30s outages', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const ids = [], attempt = { eventID: 'stable-view-event' };
  const send = async id => {
    ids.push(id);
    if (ids.length < 4) throw new Error('offline');
  };
  await sendRenderedShareView(attempt, () => true, send);
  t.mock.timers.tick(1000);
  await new Promise(resolve => setImmediate(resolve));
  t.mock.timers.tick(4000);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(ids, ['stable-view-event', 'stable-view-event', 'stable-view-event']);
  t.mock.timers.tick(30000);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(ids, ['stable-view-event', 'stable-view-event', 'stable-view-event', 'stable-view-event']);
  assert.equal(attempt.sent, true);
});

test('leaving or switching account cancels a scheduled retry without changing its id', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let currentAccount = 'account-a';
  const calls = [], attempt = { eventID: 'account-a-view' };
  await sendRenderedShareView(attempt, () => currentAccount === 'account-a', async id => {
    calls.push(id);
    throw Object.assign(new Error('offline'), { statusCode: 503 });
  });
  currentAccount = 'account-b';
  cancelRenderedShareView(attempt);
  t.mock.timers.tick(60000);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, ['account-a-view']);
  assert.equal(attempt.eventID, 'account-a-view');
  assert.equal(attempt.timer, null);
});

test('private view retries stop after a denial or after the viewing account leaves', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  let active = true;
  const calls = [];
  for (const statusCode of [403, 503]) {
    await sendRenderedShareView({ eventID: String(statusCode) }, () => active, async id => {
      calls.push(id); throw Object.assign(new Error('unavailable'), { statusCode });
    });
  }
  active = false;
  t.mock.timers.tick(6000);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(calls, ['403', '503']);
});

test('a failed in-flight view uses the revalidated foreground session after resuming', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const attempt = { eventID: 'foreground-view' }, ids = [];
  let rejectPending, epoch = 1;
  const first = sendRenderedShareView(attempt, () => epoch === 1, id => {
    ids.push(id);
    return new Promise((_resolve, reject) => { rejectPending = reject; });
  });
  await new Promise(resolve => setImmediate(resolve));
  cancelRenderedShareView(attempt);
  epoch++;
  const resumed = sendRenderedShareView(attempt, () => epoch === 2, async id => ids.push(id));
  assert.equal(ids.length, 1);
  rejectPending(new Error('lost first response'));
  await Promise.all([first, resumed]);
  t.mock.timers.tick(1000);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(ids, ['foreground-view', 'foreground-view']);
  assert.equal(attempt.sent, true);
});

test('a revoked or deleted visit stays rejected on the next foreground recheck', async () => {
  for (const statusCode of [403, 404, 409, 410]) {
    const attempt = { eventID: 'denied-' + statusCode }, ids = [];
    const send = async id => {
      ids.push(id);
      throw Object.assign(new Error('denied'), { statusCode });
    };
    await sendRenderedShareView(attempt, () => true, send);
    await sendRenderedShareView(attempt, () => true, send);
    assert.deepEqual(ids, [attempt.eventID]);
  }
});

test('the private view retry window closes 90 seconds after the first display', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: 1000 });
  const ids = [], attempt = { eventID: 'expired-view' };
  const send = async id => { ids.push(id); throw new Error('offline'); };
  await sendRenderedShareView(attempt, () => true, send);
  cancelRenderedShareView(attempt);
  t.mock.timers.tick(90000);
  await sendRenderedShareView(attempt, () => true, send);
  assert.deepEqual(ids, ['expired-view']);
  assert.equal(attempt.timedOut, true);
});

test('a visible render dispatches before an immediate hide, a hidden render never dispatches', async () => {
  const ids = [];
  let foreground = true;
  const send = async id => ids.push(id);
  const first = sendRenderedShareView({ eventID: 'shown' }, () => foreground, send);
  foreground = false;
  await first;
  await sendRenderedShareView({ eventID: 'hidden' }, () => foreground, send);
  assert.deepEqual(ids, ['shown']);
});

test('receipt retries keep the first rendered timestamp across weak network delays', async t => {
  t.mock.timers.enable({ apis: ['setTimeout', 'Date'], now: Date.parse('2026-12-11T16:00:00.000Z') });
  const sent = [];
  await sendRenderedShareView({ eventID: 'same-view' }, () => true, async (id, at) => {
    sent.push([id, at]);
    if (sent.length === 1) throw new Error('offline');
  });
  t.mock.timers.tick(1000);
  await new Promise(resolve => setImmediate(resolve));
  assert.deepEqual(sent, Array(2).fill(['same-view', '2026-12-11T16:00:00.000Z']));
});
