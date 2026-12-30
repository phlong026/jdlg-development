'use strict';

const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { compileReader } = require('../scripts/compile-content-reader');
const { HOME_ASSETS } = require('../miniprogram/utils/homeAssets');

const read = ext => fs.readFileSync(path.join(__dirname, '../miniprogram/app.' + ext), 'utf8');
const images = ['default', 'home', 'template', 'designer', 'my'].map(name => HOME_ASSETS[name + 'Tabbar']);

function launch(ext, overrides = {}) {
  let app, sweeps = 0, reviews = 0;
  const ticks = [], requests = [], warnings = [];
  const storage = { logs: [103, 102, 101] };
  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync(key, value) { storage[key] = value; },
    nextTick(callback) { ticks.push(callback); },
    getImageInfo({ src }) { requests.push(src); },
    ...overrides,
  };
  const invites = require('./pending-invite-runtime')(wx, message => warnings.push(message));
  const source = ext === 'ts' ? compileReader(read('ts'), 'app.ts') : read('js');
  vm.runInNewContext(source, {
    App(config) { app = config; }, wx, exports: {},
    console: { warn: msg => warnings.push(msg) },
    require(id) {
      if (id === './utils/pending-invite') return invites;
      if (id.endsWith('/homeAssets')) return { HOME_ASSETS };
      if (id.endsWith('/agent-preview-files')) return { sweep() { sweeps++; } };
      if (id.endsWith('/promptReview')) return { initPromptReview() { reviews++; } };
      assert.ok(['./utils/profile-request-guard', './utils/profile-access', './utils/tracking/index'].includes(id));
      return { install() {} };
    },
  });
  return { app, invites, storage, ticks, requests, warnings, counts: () => [sweeps, reviews] };
}

for (const ext of ['ts', 'js']) {
  test(ext + ' 预热每轮仅取一张底栏图，首屏不等下载，热启动不重复取图或覆盖新邀请', () => {
    const h = launch(ext);
    h.app.onLaunch({ query: { scene: 'abc123' } });
    assert.equal(h.storage.pending_invite_code, 'ABC123');
    assert.deepEqual(h.storage.logs.slice(1), [103, 102, 101]);
    assert.deepEqual(h.counts(), [1, 1]);
    assert.deepEqual(h.requests, []);
    h.app.onShow({ path: 'pages/contentreader/contentreader', query: { scene: 'bad123' } });
    assert.equal(h.storage.pending_invite_code, 'ABC123');
    h.app.onShow({ query: { invite_code: 'xyz789' } });
    for (const [i, expected] of images.entries()) {
      assert.equal(h.ticks.length, 1);
      h.ticks.shift()();
      assert.equal(h.requests.length, i + 1);
      assert.equal(h.requests[i], expected);
    }
    assert.equal(h.ticks.length, 0);
    assert.equal(h.storage.pending_invite_code, 'XYZ789');
    assert.deepEqual(h.counts(), [1, 1]);
    assert.deepEqual(h.warnings, []);
  });

  test(ext + ' 本地启动记录损坏或写入超额不会中断邀请码、审核与预热', () => {
    for (const broken of ['format', 'quota']) {
      const pending = [];
      const h = launch(ext, {
        getStorageSync(key) { if (key === 'logs') return broken === 'format' ? { alien: 1 } : [100]; },
        setStorageSync(key, data) {
          if (key === 'logs') {
            pending.push('logs');
            throw new Error('quota');
          }
          pending.push([key, data]);
        },
      });
      h.app.onLaunch({ query: { scene: 'aa123b' } });
      assert.deepEqual(pending, [...(broken === 'quota' ? ['logs'] : []), ['pending_invite_code', 'AA123B']]);
      assert.equal(h.warnings.length, 1);
      assert.deepEqual(h.counts(), [1, 1]);
      for (let i = 0; i < images.length; i++) h.ticks.shift()();
      assert.deepEqual(h.requests, images);
    }
  });

  test(ext + ' 原生下一帧调度抛错且迟到回调仍会执行时，五张图各取一次', () => {
    const late = [];
    const h = launch(ext, { nextTick(callback) { late.push(callback); throw new Error('bridge busy'); } });
    h.app.onLaunch({});
    assert.deepEqual(h.counts(), [1, 1]);
    assert.deepEqual(h.requests, images);
    for (const run of late.slice().reverse()) run();
    assert.deepEqual(h.requests, images);
    assert.ok(h.warnings.length > 0);
  });

  test(ext + ' 存储满时冷启动与热启动仍处理有效邀请，排除阅读页，恢复后可持久化', () => {
    const disk = { pending_invite_code: 'OLD123' };
    let full = true;
    const h = launch(ext, {
      getStorageSync(key) { return disk[key]; },
      setStorageSync(key, value) { if (full) throw new Error('quota'); disk[key] = value; },
      removeStorageSync(key) { delete disk[key]; },
    });
    h.app.onLaunch({ query: { invite_code: 'nb1234' } });
    assert.deepEqual(h.counts(), [1, 1]);
    for (let i = 0; i < images.length; i++) h.ticks.shift()();
    assert.deepEqual(h.requests, images);
    assert.equal(disk.pending_invite_code, undefined);
    assert.equal(h.invites.read(), 'NB1234');
    h.app.onShow({ query: { scene: 'cd3456' } });
    h.app.onShow({ path: 'pages/contentreader/contentreader', query: { scene: 'BAD456' } });
    h.app.onShow({ query: { scene: 'wrong' } });
    assert.equal(h.invites.read(), 'CD3456');
    assert.ok(h.warnings.length > 0);
    assert.doesNotMatch(h.warnings.join(' '), /OLD123|NB1234|CD3456|BAD456/i);
    full = false;
    h.app.onShow({ query: { scene: 'ab9876' } });
    assert.equal(h.invites.read(), 'AB9876');
    assert.equal(disk.pending_invite_code, 'AB9876');
  });

  test(ext + ' 单张底栏图调度异常、失败或无回调不影响其他四张或启动校验', () => {
    const attempts = [];
    const h = launch(ext, {
      getImageInfo({ src, fail }) {
        attempts.push(src);
        if (attempts.length === 1) throw new Error('image bridge unavailable');
        if (attempts.length === 2) fail({ errMsg: 'offline' });
      },
    });
    h.app.onLaunch({ path: 'pages/contentreader/contentreader', query: { scene: 'abc123' } });
    for (let i = 0; i < images.length; i++) h.ticks.shift()();
    assert.deepEqual(attempts, images);
    assert.equal(h.ticks.length, 0);
    assert.equal(h.storage.pending_invite_code, undefined);
    assert.deepEqual(h.counts(), [1, 1]);
    assert.ok(h.warnings.length);
  });
}

test('发布的 app.js 与启动源文件逐字节一致', () => {
  assert.equal(read('js'), compileReader(read('ts'), 'app.ts'));
});

test('邀请消费时缓存暂不可读不会中断登录或擦掉后来写入的邀请', () => {
  let current = 'OLD123', broken = false, removals = 0;
  const warnings = [];
  const invites = require('./pending-invite-runtime')({
    getStorageSync() { if (broken) throw new Error('bridge'); return current; },
    setStorageSync(_key, code) { current = code; },
    removeStorageSync() { removals++; current = ''; },
  }, message => warnings.push(message));
  invites.remember('NEW789');
  broken = true;
  invites.consume('OLD123');
  broken = false;
  assert.equal(invites.read(), 'NEW789');
  assert.equal(removals, 0);
  assert.ok(warnings.length > 0);
  invites.consume('NEW789');
  assert.equal(removals, 1);
  assert.equal(invites.read(), '');
});

test('邀请清理失败时只屏蔽本次已消费的记录，后续新邀请仍可使用', () => {
  let latest = 'OLD123';
  const invites = require('./pending-invite-runtime')({
    getStorageSync() { return latest; },
    setStorageSync(_key, code) { latest = code; },
    removeStorageSync() { throw new Error('busy'); },
  });
  invites.consume('OLD123');
  assert.equal(invites.read(), '');
  invites.remember('NEW789');
  assert.equal(invites.read(), 'NEW789');
});
