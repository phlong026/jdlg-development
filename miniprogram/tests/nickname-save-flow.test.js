const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');
const ts = require('./report-runtime')('typescript');

const root = path.resolve(__dirname, '..');

function loadGuard(extension, { saveFails = false, uploadFails = false, deferUpload = false, deferSave = false, readbackFails = false, required = false, avatar = '', readbackAvatar, readbackID = 101, deferAvatarSave = false, malformedAvatarSave = false, avatarResponse } = {}) {
  let definition;
  const storage = { token: 'test-token', userInfo: { id: 101, username: 'wx_test' } };
  const requests = [], events = [], toasts = [], uploads = [];
  const source = fs.readFileSync(path.join(root, `miniprogram/components/nickname-guard/nickname-guard.${extension}`), 'utf8');
  const code = extension === 'ts'
    ? ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 } }).outputText
    : source;
  const avatarReview = {};
  let time = 0;
  vm.runInNewContext(fs.readFileSync(path.join(root, 'miniprogram/utils/avatar-review.js'), 'utf8'), {
    exports: avatarReview,
    Date: { now: () => time },
    setTimeout(callback, delay) { time += delay; callback(); },
  });
  vm.runInNewContext(code, {
    exports: {},
    require: name => name.endsWith('avatar-review') ? avatarReview : name.endsWith('profile-validation') ? require(path.join(root, 'miniprogram/components/nickname-guard/profile-validation.js')) : name.endsWith('parameter')
      ? { generateRequestParams: () => ({}), paramsToHeaders: () => ({}) }
      : name.endsWith('deviceFingerprint')
        ? { getCachedDeviceFingerprint: () => 'test-device' }
        : { blockUnsafeText: () => false },
    Component: value => { definition = value; },
    wx: {
      getStorageSync: key => storage[key],
      setStorageSync: (key, value) => { storage[key] = value; },
      removeStorageSync: key => { delete storage[key]; },
      request(options) {
        requests.push(options);
        if (options.method === 'GET') {
          const nickname = requests.findLast(r => r.url.endsWith('/profile/nickname'))?.data.nickname || '';
          options.success({ statusCode: 200, data: { code: 0, data: { id: readbackID, nickname: readbackFails ? '' : nickname, avatar: readbackAvatar === undefined ? (requests.findLast(r => r.url.endsWith('/profile/avatar'))?.data.avatar || avatar) : readbackAvatar } } });
          return;
        }
        if (deferSave && options.url.endsWith('/profile/nickname')) return;
        if (deferAvatarSave && options.url.endsWith('/profile/avatar')) return;
        if (malformedAvatarSave && options.url.endsWith('/profile/avatar')) return options.success({ statusCode: 200 });
        if (avatarResponse && options.url.endsWith('/profile/avatar')) return options.success(avatarResponse());
        options.success({ statusCode: saveFails ? 500 : 200, data: saveFails ? { code: 500, msg: '保存失败' } : { code: 0 } });
      },
      uploadFile(options) {
        uploads.push(options);
        if (deferUpload) return;
        if (uploadFails) options.fail(new Error('upload offline'));
        else options.success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: 'https://cdn.example/avatar.png' } }) });
      },
      showToast: options => toasts.push(options.title),
    },
    console: { error() {} },
  });
  const instance = {
    ...definition.methods,
    data: { ...definition.data, visible: true, required, avatarUrl: avatar, promptUserID: 101 },
    setData(value) { Object.assign(this.data, value); },
    triggerEvent(name, detail) { events.push({ name, detail }); },
  };
  return { instance, storage, requests, events, toasts, uploads };
}

const formEvent = nickname => ({ detail: { value: { nickname } } });

for (const extension of ['ts', 'js']) {
  test(`${extension}: 微信点选昵称没有触发 input 时，提交表单仍保存昵称并完成登录引导`, async () => {
    const { instance, storage, requests, events } = loadGuard(extension);
    await instance.onConfirm(formEvent('  微信选中的昵称  '));
    assert.equal(requests.length, 2);
    assert.equal(requests[0].method, 'PUT');
    assert.ok(requests[0].url.endsWith('/profile/nickname'));
    assert.equal(requests[0].data.nickname, '微信选中的昵称');
    assert.equal(storage.userInfo.nickname, '微信选中的昵称');
    assert.equal(storage.userInfo.id, 101);
    assert.equal(instance.data.visible, false);
    assert.equal(events[0]?.name, 'completed');
    assert.equal(events[0]?.detail.nickname, '微信选中的昵称');
  });

  test(`${extension}: 保存后的真实回读不一致时不宣告完成`, async () => {
    const { instance, storage, events } = loadGuard(extension, { readbackFails: true });
    await instance.onConfirm(formEvent('待确认昵称'));
    assert.equal(events.length, 0);
    assert.equal(instance.data.visible, true);
    assert.equal(storage.userInfo.nickname, undefined);
  });

  test(`${extension}: 提交值覆盖旧 input 状态，微信清空昵称时不会保存旧值`, async () => {
    const changed = loadGuard(extension);
    changed.instance.data.nickname = '旧输入';
    await changed.instance.onConfirm(formEvent('新选择'));
    assert.equal(changed.requests[0]?.data.nickname, '新选择');

    const cleared = loadGuard(extension);
    cleared.instance.data.nickname = '未通过检测的旧输入';
    await cleared.instance.onConfirm(formEvent(''));
    assert.equal(cleared.requests.length, 0);
    assert.equal(cleared.instance.data.visible, true);
    assert.equal(cleared.storage.userInfo.nickname, undefined);
  });

  test(`${extension}: 头像上传并保存完成后，可以继续保存昵称`, async () => {
    const { instance, requests, storage } = loadGuard(extension);
    instance.data.avatarTemp = 'wxfile://chosen-avatar';
    instance.data.nickname = '头像用户';
    await instance.uploadAvatar('wxfile://chosen-avatar');
    assert.equal(instance.data.avatarUrl, 'https://cdn.example/avatar.png');
    assert.equal(instance.data.avatarTemp, '');
    assert.equal(instance.data.uploading, false);
    await instance.onConfirm(formEvent('头像用户'));
    assert.equal(requests.filter(request => request.url.endsWith('/profile/nickname')).length, 1);
    assert.equal(storage.userInfo.nickname, '头像用户');
  });

  test(`${extension}: 选填头像上传失败不会永久阻止昵称保存`, async () => {
    const { instance, storage } = loadGuard(extension, { uploadFails: true });
    instance.data.avatarTemp = 'wxfile://failed-avatar';
    instance.data.nickname = '只保存昵称';
    await instance.uploadAvatar('wxfile://failed-avatar');
    await instance.onConfirm(formEvent('只保存昵称'));
    assert.equal(storage.userInfo.nickname, '只保存昵称');
    assert.equal(instance.data.visible, false);
  });

  test(`${extension}: malformed avatar save response rejects and always releases uploading`, async () => {
    const { instance, storage, requests, toasts } = loadGuard(extension, { malformedAvatarSave: true });
    await instance.uploadAvatar('wxfile://avatar');
    assert.equal(instance.data.uploading, false);
    assert.equal(instance.data.avatarUrl, '');
    assert.equal(storage.userInfo.avatar, undefined);
    assert.equal(requests.filter(request => request.method === 'GET').length, 0);
    assert.ok(toasts.some(title => /头像保存失败/.test(title)));
  });

  test(`${extension}: 上传尚未完成时，不提前提交昵称`, async () => {
    const { instance, requests, events } = loadGuard(extension);
    instance.data.uploading = true;
    instance.data.nickname = '等待上传';
    await instance.onConfirm(formEvent('等待上传'));
    assert.equal(requests.length, 0);
    assert.equal(events.length, 0);
    assert.equal(instance.data.visible, true);
  });

  test(`${extension}: 头像上传期间重复选择不会启动并发上传或提前放行昵称`, async () => {
    const { instance, requests, uploads } = loadGuard(extension, { deferUpload: true });
    instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://first-avatar' } });
    instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://second-avatar' } });
    assert.equal(uploads.length, 1);
    assert.equal(instance.data.avatarTemp, 'wxfile://first-avatar');
    await instance.onConfirm(formEvent('等待头像'));
    assert.equal(requests.length, 0);
    uploads[0].success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: 'https://cdn.example/avatar.png' } }) });
    await new Promise(setImmediate);
    assert.equal(instance.data.uploading, false);
    await instance.onConfirm(formEvent('等待头像'));
    assert.equal(requests.filter(request => request.url.endsWith('/profile/nickname')).length, 1);
  });

  test(`${extension}: 保存接口失败不更新昵称缓存、不放行登录引导`, async () => {
    const { instance, storage, requests, events } = loadGuard(extension, { saveFails: true });
    instance.data.nickname = '待保存';
    await instance.onConfirm(formEvent('待保存'));
    assert.equal(requests.length, 1);
    assert.equal(storage.userInfo.nickname, undefined);
    assert.equal(instance.data.visible, true);
    assert.equal(instance.data.saving, false);
    assert.equal(events.length, 0);
  });

  test(`${extension}: 昵称保存期间选择头像不会启动上传或在离开页面后写资料`, async () => {
    const { instance, requests, uploads, events } = loadGuard(extension, { deferSave: true });
    const saving = instance.onConfirm(formEvent('保存中的昵称'));
    assert.equal(instance.data.saving, true);
    instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://late-avatar' } });
    assert.equal(uploads.length, 0);
    assert.equal(instance.data.avatarTemp, '');
    assert.equal(requests.length, 1);
    requests[0].success({ statusCode: 200, data: { code: 0 } });
    await saving;
    assert.equal(instance.data.visible, false);
    assert.equal(events.length, 1);
  });
}

for (const extension of ['ts', 'js']) {
  test(`${extension}: choosing a required avatar only previews it until the customer confirms`, async () => {
    const f = loadGuard(extension, { required: true });
    f.instance.show({ userID: 101, nickname: '已有昵称', required: true });
    f.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://draft-avatar' } });
    await new Promise(setImmediate);
    assert.equal(f.instance.data.avatarTemp, 'wxfile://draft-avatar');
    assert.equal(f.uploads.length, 0);
    assert.equal(f.requests.length, 0);
    assert.equal(f.storage.userInfo.avatar, undefined);
    assert.equal(f.events.length, 0);
    await f.instance.onConfirm(formEvent(''));
    assert.equal(f.uploads.length, 0, 'invalid form submission cannot persist an avatar');
    f.instance.show({ userID: 101, nickname: '已有昵称', required: true });
    assert.equal(f.instance.data.avatarTemp, '', 'a new card does not reuse a cancelled selection');
    f.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://confirmed-avatar' } });
    await f.instance.onConfirm(formEvent('已有昵称'));
    assert.equal(f.uploads.length, 1);
    assert.equal(f.uploads[0].filePath, 'wxfile://confirmed-avatar');
    assert.deepEqual(f.requests.map(request => [request.method, request.url.split('/').pop()]), [['PUT', 'nickname'], ['PUT', 'avatar'], ['GET', 'profile']]);
    assert.equal(f.events[0].name, 'completed');
  });

  test(`${extension}: a replacement avatar must save before the originally missing nickname completes registration`, async () => {
    const f = loadGuard(extension, { required: true, avatar: 'https://cdn.example/previous.png', malformedAvatarSave: true });
    f.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://replacement' } });
    await f.instance.onConfirm(formEvent('新昵称'));
    assert.equal(f.requests.filter(r => r.url.endsWith('/profile/avatar')).length, 1);
    assert.equal(f.requests.filter(r => r.url.endsWith('/profile/nickname')).length, 0);
    assert.equal(f.events.length, 0);
    assert.equal(f.instance.data.visible, true);
  });

  test(`${extension}: failed or interrupted first confirmation cannot complete another account's missing avatar`, async () => {
    const failed = loadGuard(extension, { required: true, saveFails: true });
    failed.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://A' } });
    await failed.instance.onConfirm(formEvent('已有昵称'));
    assert.equal(failed.requests.filter(r => r.url.endsWith('/profile/avatar')).length, 0);
    assert.equal(failed.events.length, 0);

    const switched = loadGuard(extension, { required: true, deferUpload: true });
    switched.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://A' } });
    const pending = switched.instance.onConfirm(formEvent('已有昵称'));
    switched.storage.token = 'B-token'; switched.storage.userInfo = { id: 202 };
    switched.uploads[0].success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: 'https://cdn.example/A.png' } }) });
    await pending;
    assert.equal(switched.requests.length, 0);
    assert.equal(switched.storage.userInfo.avatar, undefined);
    assert.equal(switched.events.length, 0);
  });

  test(`${extension}: required nickname save waits for a persisted avatar`, async () => {
    const f = loadGuard(extension, { required: true });
    await f.instance.onConfirm(formEvent('已填写昵称'));
    assert.equal(f.requests.length, 0); assert.equal(f.events.length, 0); assert.equal(f.instance.data.visible, true);
  });
  test(`${extension}: required completion verifies both fields and the same account`, async () => {
    const avatar = 'https://cdn.example/saved-avatar.png';
    for (const options of [{ readbackAvatar: '' }, { readbackAvatar: 'https://cdn.example/other.png' }, { readbackID: 202 }]) {
      const f = loadGuard(extension, { required: true, avatar, ...options });
      await f.instance.onConfirm(formEvent('已填写昵称'));
      assert.equal(f.events.length, 0); assert.equal(f.instance.data.visible, true); assert.equal(f.storage.userInfo.nickname, undefined);
    }
    const f = loadGuard(extension, { required: true, avatar });
    await f.instance.onConfirm(formEvent('完整资料'));
    assert.equal(f.events[0].name, 'completed'); assert.equal(f.storage.userInfo.avatar, avatar);
  });
  test(`${extension}: uploading for account A cannot save an avatar to account B`, async () => {
    const f = loadGuard(extension, { required: true, deferUpload: true });
    const uploading = f.instance.uploadAvatar('wxfile://A');
    f.storage.token = 'B-token'; f.storage.userInfo = { id: 202 };
    f.uploads[0].success({ statusCode: 200, data: JSON.stringify({ code: 0, data: { url: 'https://cdn.example/A.png' } }) });
    await uploading;
    assert.equal(f.requests.length, 0); assert.equal(f.storage.userInfo.avatar, undefined);
  });
  test(`${extension}: avatar PUT response after account switch cannot read back or modify the new account`, async () => {
    const f = loadGuard(extension, { required: true, deferAvatarSave: true });
    const pending = f.instance.uploadAvatar('wxfile://A'); await new Promise(setImmediate);
    assert.equal(f.requests.length, 1); f.storage.token = 'B-token'; f.storage.userInfo = { id: 202 };
    f.requests[0].success({ statusCode: 200, data: { code: 0 } }); await pending;
    assert.equal(f.requests.length, 1); assert.equal(f.storage.userInfo.avatar, undefined); assert.equal(f.events.length, 0);
  });
  test(`${extension}: uploaded avatar is not confirmed until matching server readback`, async () => {
    const f = loadGuard(extension, { required: true, readbackAvatar: '' });
    await f.instance.uploadAvatar('wxfile://A');
    assert.equal(f.instance.data.avatarUrl, ''); assert.equal(f.storage.userInfo.avatar, undefined);
    await f.instance.onConfirm(formEvent('资料未全')); assert.equal(f.events.length, 0);
  });
  test(`${extension}: account switch after nickname PUT cannot read or complete for the new account`, async () => {
    const f = loadGuard(extension, { required: true, avatar: 'https://cdn.example/A.png', deferSave: true });
    const saving = f.instance.onConfirm(formEvent('A昵称'));
    f.storage.token = 'B-token'; f.storage.userInfo = { id: 202 };
    f.requests[0].success({ statusCode: 200, data: { code: 0 } });
    await saving;
    assert.equal(f.requests.length, 1); assert.equal(f.events.length, 0); assert.equal(f.storage.userInfo.nickname, undefined);
  });
}

test('昵称通过命名表单字段提交，完成按钮触发表单而不是读取旧输入缓存', () => {
  const wxml = fs.readFileSync(path.join(root, 'miniprogram/components/nickname-guard/nickname-guard.wxml'), 'utf8');
  assert.match(wxml, /<form\b[^>]*bindsubmit="onConfirm"/);
  assert.match(wxml, /<input\b[^>]*name="nickname"[^>]*type="nickname"/);
  assert.match(wxml, /<button\b[^>]*form-type="submit"/);
  assert.match(wxml, /<button\b[^>]*open-type="chooseAvatar"[^>]*disabled="{{uploading \|\| saving}}"/);
});

test('required profile completion waits across pending avatar review without uploading again', async () => {
  let status = 202;
  const fixture = loadGuard('js', {
    required: true,
    avatarResponse: () => ({ statusCode: status, data: { code: status === 200 ? 0 : status } }),
  });
  fixture.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://chosen-avatar' } });
  await fixture.instance.onConfirm(formEvent('我的昵称'));
  const avatarRequests = () => fixture.requests.filter(request => request.url.endsWith('/profile/avatar'));
  const firstAttemptCount = avatarRequests().length;
  assert.ok(firstAttemptCount > 1);
  assert.equal(avatarRequests()[0].data.check_only, undefined);
  assert.ok(avatarRequests().slice(1).every(request => request.data.check_only === true));
  assert.equal(fixture.events.length, 0);
  assert.equal(fixture.storage.userInfo.avatar, undefined);
  assert.ok(fixture.toasts.some(title => /稍后查看/.test(title)));

  status = 200;
  await fixture.instance.onConfirm(formEvent('我的昵称'));
  assert.equal(fixture.uploads.length, 1);
  assert.equal(avatarRequests().length, firstAttemptCount + 1);
  assert.equal(avatarRequests().at(-1).data.check_only, true);
  assert.equal(fixture.events[0].name, 'completed');
  assert.equal(fixture.storage.userInfo.avatar, 'https://cdn.example/avatar.png');
});

test('a rejected required avatar is discarded and never becomes the visible saved avatar', async () => {
  const fixture = loadGuard('js', {
    required: true,
    avatarResponse: () => ({ statusCode: 422, data: { code: 422, msg: 'provider details' } }),
  });
  fixture.instance.onChooseAvatar({ detail: { avatarUrl: 'wxfile://rejected-avatar' } });
  await fixture.instance.onConfirm(formEvent('我的昵称'));
  assert.equal(fixture.instance.data.avatarTemp, '');
  assert.equal(fixture.instance.data.avatarUrl, '');
  assert.equal(fixture.storage.userInfo.avatar, undefined);
  assert.equal(fixture.events.length, 0);
  assert.equal(fixture.toasts.at(-1), '头像图片含违规信息，请更换后重试');
});
