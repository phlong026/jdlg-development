'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { readFileSync } = require('node:fs');
const { createRequire } = require('node:module');
const path = require('node:path');
const vm = require('node:vm');

// Use the actual reader and receipt scheduler. Only the device storage and
// network boundary are fixtures. Method arguments are captured before I/O.
function reader(name, api) {
  const file = path.join(__dirname, '../miniprogram/pages', name, name + '.js');
  const local = createRequire(file);
  const storage = { token: 'session-a', userInfo: { id: 7 } };
  let page;
  vm.runInNewContext(readFileSync(file, 'utf8'), {
    Page(definition) { page = definition; },
    wx: { getStorageSync: key => storage[key] },
    require: key => key === '../../utils/phase3-api' || key === '../../utils/project-packages-api' ? api : local(key),
  }, { filename: file });
  Object.assign(page, {
    _epoch: 1, _visible: true, _accountToken: storage.token, _shareToken: 'link', _packageToken: 'link',
    __privateNoteIdentity: { token: storage.token, shareToken: 'link', userID: 7 },
  });
  return { page, storage };
}

const note = version_id => ({ share: { share_id: 'share', sharer_id: 8 }, version: { version_id } });
const settle = () => new Promise(resolve => setImmediate(resolve));

test('P2 history a denied automatic view stops for 401 and 409 while a different version records independently', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const statusCode of [401, 409]) {
    const calls = [];
    const { page, storage } = reader('projectnoteview', {
      async viewSharedProjectNote(...args) {
        calls.push(args);
        if (args[2] === 'v1') throw Object.assign(new Error('denied'), { statusCode });
      },
    });
    const first = page.data.view = note('v1');
    await page.reportNamedView(1, first);
    t.mock.timers.tick(35000);
    await settle();
    await page.reportNamedView(1, first);
    assert.equal(calls.length, 1);
    assert.equal(page._namedViewAttempt.rejected, statusCode);
    assert.equal(page.data.confirmed, false);
    // Simulate the next authorized render. Expired credentials are replaced
    // before that callback, while a version conflict keeps the same session.
    if (statusCode === 401) {
      storage.token = page._accountToken = page.__privateNoteIdentity.token = 'renewed-session';
    }
    const next = page.data.view = note('v2');
    page._epoch++;
    await page.reportNamedView(1, first);
    await page.reportNamedView(page._epoch, next);
    assert.deepEqual(calls.map(x => [x[0], x[2], x[3]]), [['link', 'v1', 7], ['link', 'v2', 7]]);
    assert.notEqual(calls[0][1], calls[1][1]);
    assert.equal(page.data.confirmed, false);
  }
});

test('P2 history an old render callback cannot attribute a note to a replaced version or account', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const calls = [];
  const { page, storage } = reader('projectnoteview', {
    async viewSharedProjectNote(...args) {
      calls.push(args);
      throw Object.assign(new Error('offline'), { statusCode: 503 });
    },
  });
  page.data.view = note('v2');
  await page.reportNamedView(1, note('v1'));
  assert.deepEqual(calls, []);
  await page.reportNamedView(1, page.data.view);
  assert.equal(calls.length, 1);
  assert.equal(calls[0][2], 'v2');
  assert.equal(calls[0][3], 7);
  // A storage refresh can publish userInfo before replacing the token.
  storage.userInfo = { id: 9 };
  t.mock.timers.tick(1000);
  await settle();
  await page.reportNamedView(1, page.data.view);
  assert.equal(calls.length, 1);
});

test('P2 history a package records only the displayed delivery and version even when the old reply arrives last', async () => {
  let finish;
  const calls = [];
  const { page } = reader('projectpackageview', {
    viewSharedProjectPackage(...args) {
      calls.push(args);
      if (args[2] === 'first') return new Promise(resolve => { finish = resolve; });
    },
  });
  const directory = { delivery: { delivery_id: 'delivery', sharer_id: 8 } };
  Object.assign(page.data, { directory, pageView: 'version', versionView: note('v1') });
  const pending = page.reportPackageView(directory, 'v1', { eventID: 'first' }, 1);
  assert.equal(typeof finish, 'function');
  page.data.versionView = note('v2');
  await page.reportPackageView(directory, 'v1', { eventID: 'stale' }, 1);
  await page.reportPackageView({ delivery: { delivery_id: 'other', sharer_id: 8 } }, 'v2', { eventID: 'other' }, 1);
  await page.reportPackageView(directory, 'v2', { eventID: 'second' }, 1);
  finish();
  await pending;
  assert.deepEqual(calls.map(x => x.slice(0, 4)), [['link', 'v1', 'first', 7], ['link', 'v2', 'second', 7]]);
  assert.equal(page.data.versionView.version.version_id, 'v2');
  assert.equal(page.data.confirmed, false);
});
