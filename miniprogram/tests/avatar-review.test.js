const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');

const pending = { statusCode: 202, data: { code: 202 } };
const approved = { statusCode: 200, data: { code: 0 } };

const needsIdentity = { statusCode: 428, data: { code: 428 } };
const avatar = 'https://cdn.example/avatar.png';

function loadReview(login = () => assert.fail('wx.login should not be used')) {
  let time = 0;
  const exports = {};
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/utils/avatar-review.js'), 'utf8');
  vm.runInNewContext(source, {
    exports,
    wx: { login },
    Date: { now: () => time },
    setTimeout(callback, delay) { time += delay; callback(); },
  });
  return exports.waitForAvatarReview;
}

test('the initial update is followed only by read-only checks for pending avatars', async () => {
  const review = loadReview();
  const calls = [];
  const results = [pending, pending, approved];
  await review(avatar, (body, timeout) => {
    calls.push({ checkOnly: Boolean(body.check_only), timeout });
    return Promise.resolve(results.shift());
  }, () => {});
  assert.deepEqual(calls.map(call => call.checkOnly), [false, true, true]);
  assert.ok(calls[0].timeout > calls[1].timeout);
  assert.ok(calls[1].timeout > calls[2].timeout);
});

test('a subsequent check resumes an existing review without submitting another update', async () => {
  const review = loadReview();
  await review(avatar, body => {
    assert.equal(body.check_only, true);
    return Promise.resolve(approved);
  }, () => {}, true);
});

test('pending, rejected and superseded avatars are never confirmed', async () => {
  const review = loadReview();
  let checks = 0;
  await assert.rejects(review(avatar, () => { checks++; return Promise.resolve(pending); }, () => {}), error =>
    error.name === 'AvatarReviewPending' && /稍后查看/.test(error.message));
  assert.ok(checks > 1 && checks < 10);
  await assert.rejects(review(avatar, () => Promise.resolve({ statusCode: 422, data: { code: 422, msg: 'provider details' } }), () => {}),
    /头像图片含违规信息，请更换后重试/);
  await assert.rejects(review(avatar, () => Promise.resolve({ statusCode: 409, data: { code: 409, msg: '头像已变更' } }), () => {}),
    /头像已变更/);
});

test('an account switch discards a late approval and prevents another status check', async () => {
  const review = loadReview();
  let current = true;
  const assertCurrent = () => { if (!current) throw new Error('账号已变化'); };
  let requests = 0;
  await assert.rejects(review(avatar, () => {
    requests++;
    current = false;
    return Promise.resolve(approved);
  }, assertCurrent), /账号已变化/);
  assert.equal(requests, 1);
});

test('missing WeChat identity obtains one code for the same avatar and never includes it in polling', async () => {
  let loginCalls = 0;
  const review = loadReview(options => {
    loginCalls++;
    options.success({ code: 'wx-one-use' });
  });
  const results = [needsIdentity, pending, approved];
  const bodies = [];
  await review(avatar, body => {
    bodies.push({ ...body });
    return Promise.resolve(results.shift());
  }, () => {});
  assert.equal(loginCalls, 1);
  assert.deepEqual(bodies, [
    { avatar },
    { avatar, wechat_code: 'wx-one-use' },
    { avatar, check_only: true },
  ]);
});

test('a missing login code or platform failure stops without retrying profile write', async () => {
  for (const login of [
    options => options.success({ code: '' }),
    options => options.fail({ errMsg: 'provider details' }),
  ]) {
    const bodies = [];
    await assert.rejects(loadReview(login)(avatar, body => {
      bodies.push({ ...body });
      return Promise.resolve(needsIdentity);
    }, () => {}), /暂时无法核验微信身份，请稍后重试/);
    assert.deepEqual(bodies, [{ avatar }]);
  }
});

test('an account change during wx.login cancels the pending code and does not resubmit', async () => {
  let current = true;
  let requests = 0;
  const review = loadReview(options => {
    current = false;
    options.success({ code: 'belongs-to-old-account' });
  });
  await assert.rejects(review(avatar, () => {
    requests++;
    return Promise.resolve(needsIdentity);
  }, () => {
    if (!current) throw new Error('账号已变化');
  }), /账号已变化/);
  assert.equal(requests, 1);
});

test('a repeated challenge does not request more codes and check-only never starts login', async () => {
  let loginCalls = 0;
  const review = loadReview(options => {
    loginCalls++;
    options.success({ code: 'wx-once' });
  });
  await assert.rejects(review(avatar, () => Promise.resolve(needsIdentity), () => {}), /暂时无法核验微信身份/);
  assert.equal(loginCalls, 1);
  await assert.rejects(review(avatar, () => Promise.resolve(needsIdentity), () => {}, true), /头像保存失败/);
  assert.equal(loginCalls, 1);
});
