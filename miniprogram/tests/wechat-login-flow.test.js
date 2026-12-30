const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { test } = require('node:test');
const ts = require('./report-runtime')('typescript');

const root = path.resolve(__dirname, '..');

test('首次补充资料时说明此后打开设计师分享会自动登记', () => {
  const login = fs.readFileSync(path.join(root, 'miniprogram/pages/login/login.wxml'), 'utf8');
  const guard = fs.readFileSync(path.join(root, 'miniprogram/components/nickname-guard/nickname-guard.wxml'), 'utf8');
  assert.match(login, /今后打开笔记或方案时，分享给你的设计师可以看到你的头像、昵称和查看时间/);
  assert.match(login, /confirm-text="\{\{shareView \? '确认并查看'/);
  assert.match(guard, /\{\{usageText\}\}/);
  assert.match(guard, /confirmText \|\|/);
});

function loadLoginPage(extension, {
  loginResult = { id: 101, username: 'wx_login_user', token: 'login-token' },
  profileNickname = '山居用户',
  profileAvatar = 'https://cdn.example/saved-avatar.png',
  pageStack = [{ route: 'pages/login/login' }],
  loginError = '',
  deferLogin = false,
  deferProfile = false,
  deferIdentity = false,
  inviteQuotaExceeded = false,
} = {}) {
  let definition;
  const storage = {};
  const requests = [];
  const downloads = [];
  const hiddenMenus = [];
  const toasts = [];
  const modals = [];
  const navigation = [];
  const emitted = [];
  const guardOptions = [];
  const serverProfile = { id: loginResult.id, nickname: profileNickname, avatar: profileAvatar };

  const source = fs.readFileSync(path.join(root, `miniprogram/pages/login/login.${extension}`), 'utf8');
  const code = extension === 'ts'
    ? ts.transpileModule(source, { compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2020 } }).outputText
    : source;

  const wx = {
    getStorageSync: key => storage[key],
    setStorageSync(key, value) {
      if (key === 'pending_invite_code' && inviteQuotaExceeded) throw new Error('quota');
      storage[key] = value;
    },
    removeStorageSync: key => { delete storage[key]; },
    login: options => options.success({ code: 'wx-login-code' }),
    hideShareMenu({ menus }) { hiddenMenus.push(...menus); },
    downloadFile(options) { downloads.push(options); },
    request(options) {
      requests.push(options);
      if (options.url.endsWith("/share-preview")) return;
      if (['/login', '/login/phone', '/login/password'].some(suffix => options.url.endsWith(suffix))) {
        if (deferLogin) return;
        if (loginError) {
          options.success({ statusCode: 500, data: { code: 500, msg: loginError } });
        } else {
          options.success({ statusCode: 200, data: { code: 0, data: loginResult } });
        }
        return;
      }
      if (options.url.endsWith('/api/v1/miniprogram/profile/identity')) {
        if (!deferIdentity) options.success({ statusCode: 200, data: { code: 0 } });
        return;
      }
      if (options.url.endsWith('/api/v1/miniprogram/profile')) {
        if (deferProfile) return;
        options.success({ statusCode: 200, data: { code: 0, data: { ...serverProfile } } });
        return;
      }
      throw new Error(`unexpected request: ${options.url}`);
    },
    showToast: options => toasts.push(options.title),
    showModal: options => modals.push(options),
    switchTab: options => navigation.push({ method: 'switchTab', url: options.url }),
    reLaunch: options => navigation.push({ method: 'reLaunch', url: options.url }),
    navigateBack: options => navigation.push({ method: 'navigateBack', delta: options.delta }),
  };

  const invites = require('./pending-invite-runtime')(wx);
  vm.runInNewContext(code, {
    exports: {},
    require: name => name.endsWith('pending-invite') ? invites
      : name.endsWith('wechat-login-agreement')
      ? vm.runInNewContext(fs.readFileSync(path.join(root, 'miniprogram/utils/wechat-login-agreement.js'), 'utf8') + '\nexports;', { exports: {}, wx, Promise })
      : name.endsWith('profile-validation')
      ? require(path.join(root, 'miniprogram/components/nickname-guard/profile-validation.js'))
      : name.endsWith('tracking/index')
      ? { beginBusinessWechatLogin: () => ({ release() {} }) }
      : name.endsWith('deviceFingerprint')
      ? {
          getCachedDeviceFingerprint: () => 'device-fixture',
          generateDeviceFingerprint: async () => 'generated-device',
          cacheDeviceFingerprint() {},
        }
      : name.endsWith('parameter')
        ? { generateRequestParams: () => ({}), paramsToHeaders: () => ({ token: 'login-token' }) }
        : { resolveAssetPath: value => value },
    Page: value => { definition = value; },
    wx,
    getApp: () => ({}),
    getCurrentPages: () => pageStack,
    setTimeout: callback => { callback(); return 1; },
    clearTimeout() {},
    setInterval: callback => { callback(); return 1; },
    clearInterval() {},
    console: { error() {}, warn() {}, log() {} },
    Date,
    Promise,
  });

  const page = {
    ...definition,
    data: { ...definition.data, agreedPrivacy: true },
    setData(value) { Object.assign(this.data, value); },
    getOpenerEventChannel() {
      return { emit(name, detail) { emitted.push({ name, detail }); } };
    },
    selectComponent(selector) {
      assert.equal(selector, '#nicknameGuard');
      return { show(options) { guardOptions.push(options); } };
    },
  };

  return {
    page,
    invites,
    storage,
    requests, downloads, hiddenMenus,
    toasts, modals,
    navigation,
    emitted,
    guardShows: () => guardOptions.length,
    guardOptions,
    setServerProfile: profile => Object.assign(serverProfile, profile),
  };
}

for (const extension of ['ts', 'js']) {
  test(`${extension}: 微信登录确认协议后自动勾选并只登录一次`, async () => {
    const f = loadLoginPage(extension);
    f.page.setData({ agreedPrivacy: false });
    const start = f.page.handleWechatLogin();
    await f.page.handleWechatLogin();
    assert.equal(f.modals.length, 1);
    assert.equal(f.modals[0].confirmText, '同意登录');
    assert.match(f.modals[0].content, /用户协议.*隐私政策/);
    assert.equal(f.requests.length, 0);
    assert.equal(f.storage.login_privacy_agreement, undefined);
    f.modals[0].success({ confirm: true, cancel: false });
    await start;
    assert.equal(f.page.data.agreedPrivacy, true);
    assert.equal(f.storage.login_privacy_agreement, true);
    assert.equal(f.requests.filter(request => request.url.endsWith('/login')).length, 1);
  });

  test(`${extension}: 取消或离开微信登录页后不自动勾选或登录`, async () => {
    const f = loadLoginPage(extension);
    f.page.setData({ agreedPrivacy: false });
    const cancelled = f.page.handleWechatLogin();
    assert.equal(f.modals.length, 1);
    f.modals[0].success({ confirm: false, cancel: true });
    await cancelled;
    assert.equal(f.page.data.loading, false);
    const abandoned = f.page.handleWechatLogin();
    f.page.onUnload();
    f.modals[1].success({ confirm: true, cancel: false });
    await abandoned;
    assert.equal(f.page.data.agreedPrivacy, false);
    assert.equal(f.storage.login_privacy_agreement, undefined);
    assert.equal(f.requests.length, 0);
  });

  test(`${extension}: 微信 code 登录缓存账号，服务器昵称头像完整后进入首页`, async () => {
    const fixture = loadLoginPage(extension);
    assert.equal(fixture.page.data.username, '');
    assert.equal(fixture.page.data.password, '');

    await fixture.page.handleWechatLogin();

    const loginRequest = fixture.requests[0];
    assert.equal(loginRequest.method, 'POST');
    assert.ok(loginRequest.url.endsWith('/api/v1/miniprogram/login'));
    assert.equal(loginRequest.data.code, 'wx-login-code');
    assert.equal(loginRequest.data.device_id, 'device-fixture');
    assert.equal(Object.hasOwn(loginRequest.data, 'username'), false);
    assert.equal(Object.hasOwn(loginRequest.data, 'password'), false);
    assert.equal(fixture.storage.token, 'login-token');
    assert.equal(fixture.storage.userInfo.id, 101);
    assert.equal(fixture.storage.userInfo.username, 'wx_login_user');
    assert.equal(fixture.storage.userInfo.token, 'login-token');
    assert.equal(fixture.storage.userInfo.nickname, '山居用户');
    assert.equal(fixture.storage.userInfo.avatar, 'https://cdn.example/saved-avatar.png');
    assert.equal(fixture.requests[1].method, 'GET');
    assert.ok(fixture.requests[1].url.endsWith('/api/v1/miniprogram/profile'));
    assert.equal(fixture.guardShows(), 0);
    assert.deepEqual(fixture.navigation, [{ method: 'switchTab', url: '/pages/index/index' }]);
  });

  test(`${extension}: 老用户缺昵称时在原登录卡内确认资料并停止跳转`, async () => {
    const fixture = loadLoginPage(extension, { profileNickname: '   ' });
    await fixture.page.handleWechatLogin();

    assert.equal(fixture.storage.token, 'login-token');
    assert.equal(fixture.guardShows(), 1);
    assert.equal(fixture.navigation.length, 0);
    assert.equal(fixture.page.data.identityPopupVisible, false);
    assert.equal(fixture.page.data.completingProfile, true);
    assert.equal(fixture.page.data.loading, false);
  });

  test(`${extension}: 老用户已有昵称但缺头像时仍须完善资料，不能进入分享内容`, async () => {
    const fixture = loadLoginPage(extension, { profileAvatar: '' });
    await fixture.page.handleWechatLogin();
    assert.equal(fixture.guardShows(), 1);
    assert.equal(fixture.guardOptions[0].required, true);
    assert.equal(fixture.guardOptions[0].userID, 101);
    assert.equal(fixture.guardOptions[0].nickname, '山居用户');
    assert.equal(fixture.guardOptions[0].avatar, '');
    assert.equal(fixture.navigation.length, 0);
    // 组件完成通知本身不是服务器资料已保存的证据。
    await fixture.page.onNicknameCompleted({ detail: {
      token: 'login-token',
      profile: { id: 101, nickname: '山居用户', avatar: 'https://cdn.example/saved-avatar.png' },
    } });
    assert.equal(fixture.navigation.length, 0);
    assert.equal(fixture.requests.filter(r => r.method === 'GET').length, 2);
  });

  test(`${extension}: share-view 登录返回同样要求头像和昵称`, async () => {
    const fixture = loadLoginPage(extension, { profileAvatar: '' });
    fixture.page.onLoad({ from: 'share-view' });
    fixture.page.setData({ agreedPrivacy: true });
    await fixture.page.handleWechatLogin();
    assert.equal(fixture.guardShows(), 1);
    assert.equal(fixture.guardOptions[0].required, true);
    assert.equal(Object.hasOwn(fixture.guardOptions[0], 'nicknameOnly'), false);
    assert.equal(fixture.navigation.length, 0);
  });

  test(`${extension}: 已有头像昵称的客户重新登录后直接返回专属分享`, async () => {
    const fixture = loadLoginPage(extension, {
      pageStack: [{ route: 'pages/projectnoteview/projectnoteview' }, { route: 'pages/login/login' }],
    });
    fixture.page.onLoad({ from: 'share-view' });
    fixture.page.setData({ agreedPrivacy: true });

    await fixture.page.handleWechatLogin();

    assert.equal(fixture.guardShows(), 0);
    assert.deepEqual(fixture.navigation, [{ method: 'navigateBack', delta: 1 }]);
    assert.equal(fixture.emitted.length, 1);
    assert.equal(fixture.emitted[0].name, 'privateNoteProfileConfirmed');
    assert.equal(fixture.emitted[0].detail.token, 'login-token');
    assert.equal(fixture.emitted[0].detail.userID, 101);
    assert.equal(fixture.requests.filter(request => request.url.endsWith('/profile')).length, 1);
  });

  test(`${extension}: 专属分享确认后的资料回读失败不发送回执`, async () => {
    const fixture = loadLoginPage(extension, { profileAvatar: '' });
    fixture.page.onLoad({ from: 'share-view' });
    fixture.page.setData({ agreedPrivacy: true });
    await fixture.page.handleWechatLogin();

    await fixture.page.onNicknameCompleted({ detail: {
      token: 'login-token',
      profile: { id: 101, nickname: '山居用户', avatar: 'https://cdn.example/saved-avatar.png' },
    } });

    assert.deepEqual(fixture.emitted, []);
    assert.equal(fixture.navigation.length, 0);
  });

  test(`${extension}: 切号后忽略旧账号表单回调，并用新账号自己的服务端资料恢复`, async () => {
    const f = loadLoginPage(extension, { profileAvatar: '' });
    f.page.onLoad({ from: 'share-view' });
    f.page.setData({ agreedPrivacy: true });
    await f.page.handleWechatLogin();
    const profile = { id: 101, nickname: '山居用户', avatar: 'https://cdn.example/saved-avatar.png' };
    await f.page.onNicknameCompleted({ detail: { token: 'login-token', profile } });
    f.storage.token = 'other-session';
    f.storage.userInfo = { id: 202, token: 'other-session' };
    f.setServerProfile({ ...profile, id: 202 });
    await f.page.onNicknameCompleted({ detail: { token: 'login-token', profile } });
    assert.equal(f.emitted.length, 0);
    assert.equal(f.navigation.length, 0);
    await f.page.onRetryProfile();
    assert.equal(f.emitted.length, 1);
    assert.equal(f.emitted[0].detail.userID, 202);
    assert.equal(f.emitted[0].detail.token, 'other-session');
  });

  for (const route of ['pages/aigenerate/aigenerate', 'pages/aicost/aicost', 'pages/renovationbudget/index']) test(`${extension}: ${route} 微信登录成功后直接返回原表单`, async () => {
    const fixture = loadLoginPage(extension, {
      profileNickname: '',
      profileAvatar: '',
      pageStack: [{ route }, { route: 'pages/login/login' }],
    });
    fixture.page.onLoad({ from: 'ai-action' });
    fixture.page.setData({ agreedPrivacy: true });
    await fixture.page.handleWechatLogin();

    assert.equal(fixture.storage.token, 'login-token');
    assert.equal(fixture.guardShows(), 0);
    assert.equal(fixture.requests.filter(request => request.url.endsWith('/profile')).length, 0);
    assert.deepEqual(fixture.navigation, [{ method: 'navigateBack', delta: 1 }]);
  });

  test(`${extension}: 从分享内容登录后，资料回读完整才返回原页面`, async () => {
    const fixture = loadLoginPage(extension, {
      profileAvatar: '',
      pageStack: [{ route: 'pages/aicostshare/aicostshare', options: { snapshot: 'saved-report' } }, { route: 'pages/login/login' }],
    });
    await fixture.page.handleWechatLogin();
    assert.equal(fixture.navigation.length, 0);
    fixture.setServerProfile({ avatar: 'https://cdn.example/confirmed-avatar.png' });
    await fixture.page.onNicknameCompleted();
    assert.deepEqual(fixture.navigation, [{ method: 'navigateBack', delta: 1 }]);
    assert.equal(fixture.storage.userInfo.nickname, '山居用户');
    assert.equal(fixture.storage.userInfo.avatar, 'https://cdn.example/confirmed-avatar.png');
    assert.equal(fixture.page.data.completingProfile, false);
    assert.equal(fixture.requests.filter(r => r.method === 'GET').length, 2);
  });

  test(`${extension}: 新用户登录后停在现有身份选择弹窗`, async () => {
    const loginResult = { id: 202, username: 'wx_new_user', token: 'new-token', is_new_user: true };
    const fixture = loadLoginPage(extension, { loginResult, profileNickname: '' });
    await fixture.page.handleWechatLogin();

    assert.equal(fixture.storage.token, 'new-token');
    assert.equal(fixture.storage.userInfo.id, 202);
    assert.equal(fixture.page.data.identityPopupVisible, true);
    assert.equal(fixture.page.data.pendingLoginResult.id, 202);
    assert.equal(fixture.requests.length, 1, '身份选择前不应提前查询昵称');
    assert.equal(fixture.guardShows(), 0);
    assert.equal(fixture.navigation.length, 0);
  });

  test(`${extension}: 专属分享新用户登录后直接确认头像昵称`, async () => {
    const loginResult = { id: 202, username: 'wx_new_user', token: 'new-token', is_new_user: true };
    const fixture = loadLoginPage(extension, { loginResult, profileNickname: '', profileAvatar: '' });
    fixture.page.onLoad({ from: 'share-view' });
    fixture.page.setData({ agreedPrivacy: true });

    await fixture.page.handleWechatLogin();

    assert.equal(fixture.page.data.identityPopupVisible, false);
    assert.equal(fixture.page.data.pendingLoginResult, null);
    assert.equal(fixture.requests.some(request => request.url.endsWith('/profile/identity')), false);
    assert.equal(fixture.requests.filter(request => request.url.endsWith('/profile')).length, 1);
    assert.equal(fixture.guardShows(), 1);
    assert.equal(fixture.guardOptions[0].required, true);
    assert.equal(fixture.navigation.length, 0);
  });

  test(`${extension}: 后端拒绝微信登录时不缓存也不放行`, async () => {
    const fixture = loadLoginPage(extension, { loginError: '微信登录失败' });
    await fixture.page.handleWechatLogin();

    assert.equal(fixture.storage.token, undefined);
    assert.equal(fixture.storage.userInfo, undefined);
    assert.equal(fixture.requests.length, 1);
    assert.equal(fixture.guardShows(), 0);
    assert.equal(fixture.navigation.length, 0);
    assert.equal(fixture.page.data.identityPopupVisible, false);
    assert.equal(fixture.page.data.loading, false);
    assert.ok(fixture.toasts.includes('微信登录失败'));
  });
}

const flush = () => new Promise(setImmediate);
for (const extension of ['ts', 'js']) {
  for (const method of ['handleWechatLogin', 'handlePhoneLogin', 'handlePasswordLogin']) {
    test(`${extension}: ${method} 的旧响应在退出或换账号后不能覆盖会话`, async () => {
      for (const mode of ['unload', 'switch', 'unload-and-switch']) {
        const f = loadLoginPage(extension, { deferLogin: true });
        Object.assign(f.page.data, { phone: '13800000000', smsCode: 'fixture-code', username: 'fixture-user', password: 'fixture-password' });
        const pending = f.page[method](); await flush();
        assert.equal(f.requests.length, 1);
        if (mode.includes('unload')) f.page.onUnload();
        if (mode.includes('switch')) { f.storage.token = 'B-current'; f.storage.userInfo = { id: 202, nickname: 'B' }; }
        const before = JSON.stringify(f.storage);
        f.requests[0].success({ statusCode: 200, data: { code: 0, data: { token: 'A-stale', id: 101 } } });
        await pending;
        assert.equal(JSON.stringify(f.storage), before);
        assert.equal(f.requests.length, 1, '失效登录不能继续读取账号资料');
        assert.equal(f.navigation.length, 0); assert.equal(f.guardShows(), 0);
      }
    });
  }
  test(`${extension}: profile 回包在退出后不得缓存资料、清会话或跳转`, async () => {
    for (const statusCode of [200, 401]) {
      const f = loadLoginPage(extension, { deferProfile: true });
      f.storage.token = 'A-current'; f.storage.userInfo = { id: 101, nickname: 'before' };
      const pending = f.page.enterAppAfterLogin(); await flush();
      assert.equal(f.requests.length, 1); f.page.onUnload();
      const before = JSON.stringify(f.storage);
      f.requests[0].success({ statusCode, data: { code: statusCode === 200 ? 0 : 401, data: { id: 101, nickname: 'after', avatar: 'https://cdn.example/A.jpg' } } });
      await pending;
      assert.equal(JSON.stringify(f.storage), before); assert.equal(f.navigation.length, 0); assert.equal(f.guardShows(), 0);
    }
  });
  test(`${extension}: 当前页面收到401后回到可重新登录状态，不保留加载遮罩`, async () => {
    const f = loadLoginPage(extension, { deferProfile: true });
    f.storage.token = 'expired'; f.storage.userInfo = { id: 101 };
    const pending = f.page.enterAppAfterLogin(); await flush();
    f.requests[0].success({ statusCode: 401, data: { code: 401 } }); await pending;
    assert.equal(f.storage.token, undefined); assert.equal(f.page.data.loading, false);
    assert.match(f.page.data.profileError, /重新登录/); assert.equal(f.navigation.length, 0);
  });
  test(`${extension}: 身份选择旧响应不得把旧登录资料合并到新账号`, async () => {
    for (const mode of ['unload', 'switch']) {
      const f = loadLoginPage(extension, { deferIdentity: true });
      f.storage.token = 'A-current'; f.storage.userInfo = { id: 101 };
      f.page.data.pendingLoginResult = { token: 'A-current', id: 101 };
      const pending = f.page.onIdentitySelect({ currentTarget: { dataset: { identity: '乡墅业主' } } }); await flush();
      assert.equal(f.requests.length, 1);
      if (mode === 'unload') f.page.onUnload();
      else { f.storage.token = 'B-current'; f.storage.userInfo = { id: 202 }; }
      const before = JSON.stringify(f.storage);
      f.requests[0].success({ statusCode: 200, data: { code: 0 } }); await pending;
      assert.equal(JSON.stringify(f.storage), before); assert.equal(f.requests.length, 1); assert.equal(f.navigation.length, 0);
    }
  });
}

for (const extension of ['ts', 'js']) {
  for (const method of ['handleWechatLogin', 'handlePhoneLogin']) {
    test(`${extension}: ${method} 登录失败后保留邀请码，成功后再清理`, async () => {
      const failed = loadLoginPage(extension, { loginError: '邀请奖励发放暂不可用' });
      failed.storage.pending_invite_code = 'AB23CD';
      failed.page.onLoad({});
      failed.page.setData({ agreedPrivacy: true, phone: '13800000000', smsCode: '111111' });
      await failed.page[method]();
      assert.equal(failed.storage.pending_invite_code, 'AB23CD');
      const retry = loadLoginPage(extension);
      retry.storage.pending_invite_code = failed.storage.pending_invite_code;
      retry.page.onLoad({});
      retry.page.setData({ agreedPrivacy: true, phone: '13800000000', smsCode: '222222' });
      await retry.page[method]();
      assert.equal(retry.requests.find(r => r.url.includes('/login')).data.invite_code, 'AB23CD');
      assert.equal(retry.storage.pending_invite_code, undefined);
    });
  }
  test(`${extension}: 邀请码存储写满时保留本次归因，迟到登录成功不清后来的邀请`, async () => {
    const f = loadLoginPage(extension, { inviteQuotaExceeded: true });
    f.storage.pending_invite_code = 'OLD123';
    f.page.onLoad({ invite_code: 'NEW123' });
    assert.equal(f.page.data.inviteCode, 'NEW123');
    f.page.setData({ agreedPrivacy: true });
    f.invites.remember('ABC789');
    await f.page.handleWechatLogin();
    assert.equal(f.requests.find(r => r.url.includes('/login')).data.invite_code, 'NEW123');
    assert.equal(f.storage.token, 'login-token');
    assert.equal(f.invites.read(), 'ABC789');
    delete f.storage.token;
    f.page.onLoad({});
    assert.equal(f.page.data.inviteCode, 'ABC789');
    f.page.setData({ agreedPrivacy: true });
    await f.page.handleWechatLogin();
    assert.equal(f.invites.read(), '');
    assert.equal(f.storage.pending_invite_code, undefined);
  });
  test(`${extension}: 密码登录成功只清本次邀请，避免换号时误领`, async () => {
    for (const cachedCode of ['AB23CD', 'NEW123']) {
      const f = loadLoginPage(extension);
      f.page.onLoad({ type: 'password', invite_code: 'AB23CD' });
      f.storage.pending_invite_code = cachedCode;
      f.page.setData({ agreedPrivacy: true, username: 'registered-user', password: 'test-input' });
      await f.page.handlePasswordLogin();
      assert.equal(f.storage.token, 'login-token');
      assert.equal(f.storage.pending_invite_code, cachedCode === 'AB23CD' ? undefined : 'NEW123');
    }
  });
}

const noteStack = [
  { route: 'pages/contentreader/contentreader', options: { content_id: 'note_001', content_version: '3', st: 'card-test-token' } },
  { route: 'pages/login/login' },
];

for (const extension of ['ts', 'js']) {
  test(extension + ': 分享笔记登录只展示同版本公开封面和署名，关闭资料卡不产生查看回执', async () => {
    const f = loadLoginPage(extension, { pageStack: noteStack, profileNickname: '' });
    f.page.onLoad({ from: 'share-view', title: '伪造标题', avatar: 'https://fake.example/x' });
    assert.equal(f.page.data.noteMode, true);
    assert.equal(f.requests.length, 1);
    const preview = f.requests[0];
    assert.equal(preview.url, 'https://api.jiadilingguang.com/api/v1/miniprogram/tracking/contents/note_001/versions/3/share-preview');
    assert.ok(preview.timeout > 0);
    assert.deepEqual(f.hiddenMenus, ['shareAppMessage', 'shareTimeline']);
    assert.equal(preview.header['X-Share-Token'], 'card-test-token');
    assert.equal(f.page.data.noteTitle, '');
    assert.equal(f.downloads.length, 0);
    preview.success({ statusCode: 200, data: { code: 0, data: {
      content_id: 'note_001', version: 3, title: '庭院别墅', body: '不能泄露',
      author: { display_name: '陈设计师', avatar: 'https://cdn.example/author.jpg' }, summary: '庭院怎么设计？',
    } } });
    assert.match(f.downloads[0].url, /note_001\/versions\/3\/share-cover\?format=timeline-cover$/);
    f.downloads[0].success({ statusCode: 200, tempFilePath: 'wxfile://cover' });
    assert.equal(f.page.data.noteCover, 'wxfile://cover');
    assert.equal(f.page.data.noteTitle, '庭院别墅');
    assert.equal(f.page.data.noteAuthor, '陈设计师');
    assert.equal(f.page.data.noteSharedByAuthor, false);
    assert.equal(f.page.data.noteSummary, '庭院怎么设计？');
    assert.equal(f.page.data.noteAvatar, 'https://cdn.example/author.jpg');
    assert.doesNotMatch(JSON.stringify(f.page.data), /不能泄露|伪造标题|card-test-token/);
    f.page.setAgreement(true);
    await f.page.onNoteContinue();
    assert.equal(f.page.data.completingProfile, true);
    f.page.onCloseNoteProfile();
    assert.equal(f.page.data.completingProfile, false);
    assert.equal(f.page.data.noteCover, 'wxfile://cover');
    assert.equal(f.page.data.noteTitle, '庭院别墅');
    assert.equal(f.page.data.resumeNote, true);
    assert.deepEqual(f.emitted, []);
    assert.deepEqual(f.navigation, []);
    await f.page.onNoteContinue();
    assert.equal(f.guardShows(), 2);
    assert.equal(f.requests.filter(r => r.url.endsWith('/login')).length, 1);
    f.setServerProfile({ nickname: '业主' });
    await f.page.onNicknameCompleted({ detail: { profile: { id: 101 }, token: 'login-token' } });
    assert.equal(f.emitted.length, 1);
    assert.deepEqual(f.navigation, [{ method: 'navigateBack', delta: 1 }]);
  });
  test(extension + ': 非笔记、管理预览与私密卡不读取作品预览，不能从登录参数传入封面', () => {
    for (const prior of [{route:'pages/projectnoteview/projectnoteview'}, {route:'pages/projectpackageview/projectpackageview'},
      ...[{content_id:'../unsafe'}, {team_root_id:'team'}, {management_preview:'1'}, {content_version:'0'}].map(overrides =>
        ({ ...noteStack[0], options: {...noteStack[0].options, ...overrides} }))]) {
      const f = loadLoginPage(extension, { pageStack:[prior,noteStack[1]] });
      f.page.onLoad({ from:'share-view', content_id:'note_001', content_version:3, cover:'https://fake.example/cover' });
      assert.equal(f.page.data.noteMode,false);
      assert.deepEqual(f.hiddenMenus, []);
      assert.equal(f.requests.length,0);
    }
  });
  test(extension + ': 仅在服务端核实当前版本的分享人是作者时才标注分享给您', () => {
    const f = loadLoginPage(extension, { pageStack: [
      { ...noteStack[0], options: { content_id: 'note_001', content_version: 3 },
        __accessOptions: { st: 'original-card', shared_by_author: true } }, noteStack[1],
    ] });
    f.page.onLoad({ from: 'share-view' });
    assert.equal(f.page.data.noteSharedByAuthor, false);
    assert.equal(f.requests[0].header['X-Share-Token'], 'original-card');
    f.requests[0].success({ statusCode: 200, data: { code: 0, data: {
      content_id: 'note_001', version: 3, author: { display_name: '陈设计师' }, shared_by_author: true,
    } } });
    assert.equal(f.page.data.noteSharedByAuthor, true);
    assert.doesNotMatch(JSON.stringify(f.page.data), /original-card/);
  });
  test(extension + ': 错版、离开后的响应不能回填，封面加载失败仍可登录', () => {
    for (const stale of [false,true]) {
      const f=loadLoginPage(extension,{pageStack:noteStack});
      f.page.onLoad({ from:'share-view' });
      f.page.onNoteCoverError();
      assert.equal(f.page.data.noteCover,'');
      if(stale) f.page.onUnload();
      f.requests[0].success({statusCode:200,data:{code:0,data:{content_id:'note_001',version:stale?3:5,title:'旧内容'}}});
      assert.equal(f.page.data.noteTitle,'');
      assert.equal(f.downloads.length,0);
    }
  });
}
