'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTracker } = require('../miniprogram/utils/tracking/core');

const settle = () => new Promise(resolve => setImmediate(resolve));

function runtime(session = '', owner = '') {
  let now = 1000, sequence = 0, online = true, serverOwner = owner, holdEntry = false, finishEntry;
  const entries = [], batches = [], credentials = new Map();
  const sdk = createTracker({
    mono: () => now, wall: () => 1700000000000 + now,
    id: () => `event_${++sequence}`, random: () => .5,
    account: () => session, queueAccount: () => owner, load: () => [], save() {},
    async entry(body) {
      const entry_token = `entry_${entries.length + 1}`;
      const entryOwner = session ? serverOwner : '';
      entries.push({ session, owner: entryOwner, body });
      credentials.set(entry_token, entryOwner);
      const result = { entry_token, session_id: `visit_${entries.length}`, account: Number(entryOwner) };
      if (holdEntry) return new Promise(resolve => { finishEntry = () => resolve(result); });
      return result;
    },
    async send(body, credential) {
      if (!online) throw new Error('offline');
      batches.push({ credential, owner: session ? serverOwner : '', issuedTo: credentials.get(credential), events: body.events });
      return { results: body.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) };
    },
  });
  return {
    sdk, entries, batches,
    setAuth(nextSession, nextOwner, verifiedOwner = nextOwner) { session = nextSession; owner = nextOwner; serverOwner = verifiedOwner; },
    holdEntry() { holdEntry = true; },
    async releaseEntry() { holdEntry = false; finishEntry(); await settle(); },
    setOnline(value) { online = value; },
    advance(ms) { now += ms; },
    async show() {
      sdk.configure(true, 'notice-v1'); sdk.appShow();
      sdk.register('template', 'pages/template/template', {}); sdk.show('template'); sdk.ready('template', true);
      await settle();
    },
    async tick() { sdk.tick(); await settle(); },
  };
}

function assertBatchesMatch(t) {
  assert.ok(t.batches.length > 0);
  for (const batch of t.batches) assert.equal(batch.owner, batch.issuedTo, `each batch must use the owner of ${batch.credential}`);
}

test('login links the anonymous entry without uploading its closing events as the logged-in user', async () => {
  const t = runtime(); await t.show();
  t.advance(10000); t.setAuth('session-a', '42'); await t.tick();
  assert.equal(t.entries[1].body.previous_entry_token, 'entry_1');
  assert.ok(t.batches.some(batch => batch.owner === '42'));
  assertBatchesMatch(t);
});

for (const [transition, session, owner] of [['switch', 'session-b', '84'], ['logout', '', '42']]) {
  test(`${transition} never uploads events under the previous account's entry`, async () => {
    const t = runtime('session-a', '42'); await t.show();
    t.advance(10000); t.setAuth(session, owner); await t.tick();
    assert.equal(t.entries[1].body.previous_entry_token, undefined);
    assert.equal(t.batches.at(-1).owner, session ? owner : '');
    assertBatchesMatch(t);
  });
}

test('a login without its cached profile waits for the server entry owner before flushing', async () => {
  const t = runtime(); await t.show();
  t.setOnline(false); t.advance(10000); await t.tick();
  t.setOnline(true); t.advance(5000);
  t.holdEntry(); t.setAuth('session-a', '', '42'); await t.tick();
  assert.equal(t.entries.length, 2);
  assert.equal(t.entries[1].body.previous_entry_token, 'entry_1');
  assert.equal(t.batches.length, 1);
  await t.releaseEntry();
  assert.equal(t.batches.at(-1).owner, '42');
  assertBatchesMatch(t);
});

test('a same-account session refresh keeps the eligible offline queue', async () => {
  const t = runtime('session-a', '42'); t.setOnline(false); await t.show();
  const queuedEvent = t.sdk.queueForTest()[0].event.event_id;
  t.setOnline(true); t.advance(5000); t.setAuth('session-a-refreshed', '42'); await t.tick();
  assert.ok(t.batches.some(batch => batch.events.some(event => event.event_id === queuedEvent)));
  assertBatchesMatch(t);
});

test('an already mislabelled legacy batch is dropped once after a 403', async () => {
  const now = 1700000000000, sent = [];
  const legacy = { account: '42', credential: 'legacy-entry', queued_at: now, event: { event_id: 'legacy-event' } };
  const sdk = createTracker({
    mono: () => 0, wall: () => now, id: () => 'next-batch', random: () => .5,
    account: () => 'session-a', queueAccount: () => '42', load: () => [legacy], save() {},
    async send(_body, credential) {
      sent.push(credential);
      throw Object.assign(new Error('credential does not match'), { statusCode: 403 });
    },
  });
  sdk.configure(true, 'notice-v1'); await sdk.flush(); await sdk.flush();
  assert.deepEqual(sent, ['legacy-entry']);
  assert.equal(sdk.diagnostics().queued, 0);
  assert.equal(sdk.diagnostics().dropped.rejected, 1);
});
