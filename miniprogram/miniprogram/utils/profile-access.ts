// @ts-nocheck
'use strict';
const { hasCompleteProfile } = require('../components/nickname-guard/profile-validation');
let installed = false;
const ACCESS_FREE_ROUTES = new Set([
  'pages/login/login',
  'pages/privacy/privacy',
  'pages/passwordrecovery/passwordrecovery',
]);
// 公开发现页与 AI 输入页允许先浏览；真正的 AI 账号动作在按钮层再登录。
// 这些页面仍被包装（wxml 的 guard 结构不变），匿名浏览继续由 tracking 记录，
// 登录后的真实核验会把页面与归因切换到账号身份。
const PUBLIC_BROWSE_ROUTES = new Set([
  'pages/index/index',
  'pages/template/template',
  'pages/distribution/distribution',
  'pages/templatesquaredetails/templatesquaredetails',
  'pages/contentreader/contentreader',
  'pages/collectionreader/collectionreader',
  'pages/designerhome/designerhome',
  'pages/inspirationdetail/inspirationdetail',
  'pages/aigenerate/aigenerate',
  'pages/aivideo/aivideo',
  'pages/aitools/aitools',
  'pages/aitooldetail/aitooldetail',
  'pages/aitoolworkbench/aitoolworkbench',
  'pages/aicost/aicost',
  'pages/aicost/reference',
  'pages/renovationbudget/index',
  'pages/newminnantool/newminnantool',
  'pages/allrounddesign/allrounddesign',
]);

// AI 任务的个人结果与历史不允许匿名，但也不依赖对外展示用的头像昵称。
const ACCOUNT_ONLY_ROUTES = new Set([
  'pages/agentdetail/agentdetail',
  'pages/agentdetail/plan-review',
  'pages/agentdetail/deliverables',
  'pages/agentdetail/page-book',
  'pages/agenthistory/agenthistory',
  'pages/generatedetails/generatedetails',
  'pages/generatehistory/generatehistory',
  'pages/generateprogress/generateprogress',
  'pages/aicostresult/aicostresult',
  'pages/renovationbudget/result',
]);

function privateNoteShare(page) {
  const options = page.__accessOptions;
  const route = String(page.route || '').replace(/^\//, '');
  if (route === 'pages/projectpackageview/projectpackageview') return String(options?.pps || '').trim();
  if (route === 'pages/projectnoteview/projectnoteview' && !options?.project_id) return String(options?.pns || '').trim();
  return '';
}

function contentReaderShare(page) {
  const route = String(page.route || '').replace(/^\//, '');
  return route === 'pages/contentreader/contentreader' ? String(page.__contentReaderGateKey || '') : '';
}

function openShareProfileLogin(page) {
  if (!page.__accessVisible || page.__accessDestroyed || page.__shareProfileLogin) return;
  const shareToken = privateNoteShare(page), contentKey = contentReaderShare(page);
  const attempt = { shareToken, contentKey, hidden: false, confirmed: null };
  page.__shareProfileLogin = attempt;
  page.__privateNoteIdentity = null;
  page.__contentReaderIdentity = null;
  page.setData({ privateNoteAccessError: '' });
  wx.navigateTo({
    url: '/pages/login/login?from=share-view',
    events: { privateNoteProfileConfirmed(identity) {
      if (page.__accessDestroyed || page.__shareProfileLogin !== attempt || privateNoteShare(page) !== shareToken || contentReaderShare(page) !== contentKey ||
          !identity?.token || identity.token !== wx.getStorageSync('token') || !Number.isSafeInteger(identity.userID) || identity.userID <= 0) return;
      attempt.confirmed = { token: identity.token, userID: identity.userID };
    } },
    fail() {
      if (page.__accessDestroyed || page.__shareProfileLogin !== attempt) return;
      page.__shareProfileLogin = null;
      page.setData({ privateNoteAccessError: '登录页未能打开，请重试' });
    },
  });
}

// Run outside the analytics wrapper: content access must not depend on analytics
// availability or consent, and an unverified page must not create a visit.
function wrapProfileAccess(definition) {
  const signature = options => JSON.stringify(Object.keys(options || {}).sort().map(key => [key, options[key]]));
  const invoke = (name, page, args = []) => typeof definition[name] === 'function'
    ? definition[name].apply(page, args) : undefined;
  const protectedPage = page => !ACCESS_FREE_ROUTES.has(String(page.route || '').replace(/^\//, ''));
  const publicBrowse = page => isPublicBrowseRoute(page.route,page.__accessOptions);
  const accountOnly = page => ACCOUNT_ONLY_ROUTES.has(String(page.route || '').replace(/^\//, ''));
  const lock = page => {
    page.__accessRevision = (page.__accessRevision || 0) + 1;
    if (page.__accessActive) invoke('onHide', page);
    page.__accessActive = false;
    page.setData({ __profileAccessReady: false, __profileAccessMounted: false });
    if (typeof wx.hideShareMenu === 'function') wx.hideShareMenu({ menus: ['shareAppMessage', 'shareTimeline'] });
  };
  const redirectToLogin = page => {
    if (privateNoteShare(page) || contentReaderShare(page)) {
      if (page.data.__profileAccessMounted) lock(page);
      return openShareProfileLogin(page);
    }
    if (page.__accessRedirecting || page.__accessDestroyed || !page.__accessVisible) return;
    page.__accessRedirecting = true;
    wx.navigateTo({
      url: '/pages/login/login?from=' + (accountOnly(page) ? 'ai-action' : 'profile-gate'),
      fail() {
        page.__accessRedirecting = false;
        wx.showToast({ title: '请先登录并补充头像、昵称', icon: 'none' });
      },
    });
  };
  const verifyWithoutComponent = (page, contentReadDenied = false) => {
    const token = String(wx.getStorageSync('token') || '');
    if (!token) { redirectToLogin(page); return; }
    const revision = page.__accessRevision;
    const shareToken = privateNoteShare(page), contentKey = contentReaderShare(page);
    const isCurrent = () => revision === page.__accessRevision && token === wx.getStorageSync('token') && page.__accessVisible && !page.__accessDestroyed && !page.__shareProfileLogin &&
      shareToken === privateNoteShare(page) && contentKey === contentReaderShare(page);
    const showError = message => {
      if (shareToken || contentKey) page.setData({ privateNoteAccessError: message });
      else wx.showToast({ title: message, icon: 'none' });
    };
    const path = '/api/v1/miniprogram/profile';
    const auth = require('./parameter');
    const device = String(wx.getStorageSync('device_fingerprint') || '');
    const header = auth.paramsToHeaders(auth.generateRequestParams(token, {}, path, device));
    wx.request({ url: 'https://api.jiadilingguang.com' + path, method: 'GET', header, timeout: 15000, __profileAccessResponseHandled: true,
      success(response) {
        if (!isCurrent()) return;
        const data = response.data || {};
        if (response.statusCode === 401 || data.code === 401) {
          wx.removeStorageSync('token'); wx.removeStorageSync('userInfo');
          redirectToLogin(page); return;
        }
        const profile = data.data || {};
        const id = Number(profile.id || 0);
        if (response.statusCode !== 200 || data.code !== 0) {
          showError(data.msg || '资料读取失败，请重试'); return;
        }
        if (!Number.isSafeInteger(id) || id <= 0) {
          wx.removeStorageSync('token'); wx.removeStorageSync('userInfo');
          redirectToLogin(page); return;
        }
        const cachedProfile = wx.getStorageSync('userInfo') || {};
        const sameAccount = Number(cachedProfile.id || 0) === id;
        wx.setStorageSync('userInfo', { ...(sameAccount ? cachedProfile : {}), ...profile, id, token });
        const confirmation = page.__shareProfileConfirmation;
        page.__shareProfileConfirmation = null;
        if ((!accountOnly(page) && !hasCompleteProfile(profile)) ||
            (confirmation?.token === token && confirmation.userID !== id)) { redirectToLogin(page); return; }
        if (contentReadDenied) {
          page.__contentReaderIdentity = null;
          showError('暂时无法打开这篇笔记，请重试');
          return;
        }
        // The signed profile is reusable across cards. The resulting read receipt
        // remains scoped to this account and the currently opened share.
        if (shareToken) page.__privateNoteIdentity = { shareToken, token, userID: id };
        if (contentKey) page.__contentReaderIdentity = { contentKey, token, userID: id };
        page.onProfileAccessGranted({ detail: { token, profile } });
      },
      fail() {
        if (isCurrent()) {
          showError('资料读取失败，请重试');
        }
      },
    });
  };
  const verify = (page, silent) => {
    if (!page.__accessMounted || !page.__accessVisible || page.__accessDestroyed) return;
    if (privateNoteShare(page) || contentReaderShare(page)) return verifyWithoutComponent(page);
    const guard = typeof page.selectComponent === 'function' && page.selectComponent('#profileAccessGuard');
    if (!guard || typeof guard.check !== 'function') {
      verifyWithoutComponent(page); return;
    }
    const options = { ...(silent ? { silent: true } : {}), ...(accountOnly(page) ? { accountOnly: true } : {}) };
    Promise.resolve(guard.check(Object.keys(options).length ? options : undefined))
      .catch(error => console.error('个人资料核验失败', page.route, error));
  };
  // 公开浏览页乐观放行：复用 granted 解锁路径但不做服务端资料核验，页面
  // 内容与分享能力对未登录用户直接开放（微信审核：先体验，登录由用户
  // 自行触发；匿名浏览经 tracking 匿名池记录，登录后归并到账号）。
  const optimisticGrant = page => {
    if (page.__accessActive || page.__accessDestroyed || !page.__accessVisible) return;
    const token = String(wx.getStorageSync('token') || '');
    // 匿名浏览用哨兵 id=-1：非 falsy 且不等于任何真实账号，后续登录核验
    // （id>=1）到达时触发 reload 分支，把页面数据与 tracking 观察切到登录
    // 账号（转发归因、实名 entry 都依赖这次重载）。已登录用户保持 id=0
    // （falsy）：同账号后台核验通过时不 reload，内容保持挂载不重复采集。
    page.onProfileAccessGranted({ detail: { token, profile: { id: token ? 0 : -1 }, optimistic: true } });
  };
  const result = { ...definition, data: { ...definition.data, __profileAccessReady: false, __profileAccessMounted: false } };
  result.requestPrivateNoteLogin = function() {
    const shareToken = privateNoteShare(this);
    if (!shareToken) return false;
    if (this.__accessVisible && !this.__accessDestroyed) {
      lock(this);
      verify(this);
    }
    return true;
  };
  result.requestContentReaderLogin = function(contentKey) {
    if (String(this.route || '').replace(/^\//, '') !== 'pages/contentreader/contentreader' || !String(contentKey || '')) return false;
    this.__contentReaderGateKey = String(contentKey);
    if (this.__accessVisible && !this.__accessDestroyed) {
      const contentReadDenied = this.hasConfirmedContentReaderAccess(contentKey);
      lock(this);
      if (contentReadDenied) verifyWithoutComponent(this, true);
      else verify(this);
    }
    return true;
  };
  result.confirmContentReaderAccessFromRead = function(contentKey, token, userID) {
    // Only the current authenticated reader may consume a confirmation issued
    // by the reader endpoint. Cached profile data binds it to this local
    // account; it does not grant access on its own.
    if (String(this.route || '').replace(/^\//, '') !== 'pages/contentreader/contentreader' || !String(contentKey || '') ||
        !this.__accessVisible || !this.__accessActive || this.__accessDestroyed || this.__shareProfileLogin ||
        !token || token !== this.__accessActiveToken || token !== String(wx.getStorageSync('token') || '') ||
        !Number.isSafeInteger(userID) || userID <= 0 || (this.__accessUserID && this.__accessUserID !== userID)) return false;
    const existingKey = contentReaderShare(this);
    if (existingKey && existingKey !== contentKey) return false;
    const profile = wx.getStorageSync('userInfo');
    if (profile?.token !== token || Number(profile.id) !== userID || !hasCompleteProfile(profile)) return false;
    this.__contentReaderGateKey = contentKey;
    this.__contentReaderIdentity = { contentKey, token, userID };
    this.__accessUserID = userID;
    this.__accessOptimistic = false;
    return true;
  };
  result.hasConfirmedContentReaderAccess = function(contentKey) {
    const identity = this.__contentReaderIdentity;
    return contentReaderShare(this) === String(contentKey || '') && identity?.contentKey === String(contentKey || '') &&
      identity.token === String(wx.getStorageSync('token') || '') && Number.isSafeInteger(identity.userID) && identity.userID > 0;
  };
  result.retryPrivateNoteAccess = function() {
    if (!privateNoteShare(this) && !contentReaderShare(this)) return;
    this.setData({ privateNoteAccessError: '' });
    if (contentReaderShare(this) && !this.data.contentReady) this.__accessReload = this.__accessLoaded;
    verify(this);
  };
  result.onLoad = function(options) {
    if (!protectedPage(this)) return invoke('onLoad', this, arguments);
    this.__accessOptions = options || {};
    this.__accessEntrySignature = signature(options);
    this.__accessDestroyed = false;
    this.__accessLoaded = false;
    this.__accessRendered = false;
    this.__accessActive = false;
  };
  result.onShow = function() {
    if (!protectedPage(this)) return invoke('onShow', this, arguments);
    if (this.__accessDestroyed) return;
    this.__accessVisible = true;
    this.__accessRedirecting = false;
    const token = String(wx.getStorageSync('token') || '');
    const attempt = this.__shareProfileLogin;
    if (attempt?.hidden) {
      this.__shareProfileLogin = null;
      if (attempt.shareToken === privateNoteShare(this) && attempt.contentKey === contentReaderShare(this)) {
        if (!attempt.confirmed || attempt.confirmed.token !== token) {
          wx.navigateBack({ delta: 1, fail: () => wx.switchTab({ url: '/pages/index/index' }) });
          return;
        }
        this.__shareProfileConfirmation = attempt.confirmed;
      }
    }
    // 同一账号被覆盖后返回：内容保持挂载、后台静默核验，核验通过后由放行回调
    // 恢复页面生命周期。整页上锁只保留给首次进入、换号和外部入口变化。
    // 公开浏览页恢复时不重核验（乐观放行），直接走下方公开页分支。
    if (this.__accessSuspended && this.__accessActiveToken === token && (!publicBrowse(this) || contentReaderShare(this)) && !privateNoteShare(this)) {
      this.__accessSuspended = false;
      verify(this, true);
      return;
    }
    // 公开浏览页乐观放行：无论登录与否先解锁内容，不锁页、不跳登录、
    // 不在此触发资料核验弹窗（资料登记由其它受保护业务页承担）。
    if (publicBrowse(this) && !contentReaderShare(this)) {
      this.__accessSuspended = false;
      const previousToken = String(this.__accessActiveToken || '');
      if (previousToken && previousToken !== token) this.__accessReload = this.__accessLoaded === true;
      if (!this.__accessActive) optimisticGrant(this);
      return;
    }
    lock(this);
    verify(this);
  };
  result.onReady = function() {
    if (!protectedPage(this)) return invoke('onReady', this, arguments);
    this.__accessMounted = true;
    // 公开浏览页不核验：核验会对未登录用户弹登录面板/对资料不全用户弹
    // 强制补全，把"先浏览"又变成"先授权"。身份页行为不变。
    const readerKey = contentReaderShare(this);
    // The authorized GET can finish before the native onReady event. This is
    // initial mount only; protected foreground/resume still revalidates.
    if (readerKey && this.hasConfirmedContentReaderAccess(readerKey)) return;
    if (!publicBrowse(this) || readerKey) verify(this);
  };
  result.onProfileAccessBlocked = function(event) {
    if (!protectedPage(this)) return;
    if (event?.detail?.soft === true) return;
    // 公开浏览页即使收到 gated 也不锁内容（乐观放行语义）。
    if (!publicBrowse(this) || contentReaderShare(this)) lock(this);
  };
  result.onProfileAccessAppHide = function() {
    if (!protectedPage(this)) return;
    this.__accessVisible = false;
    if (!publicBrowse(this) || contentReaderShare(this)) lock(this);
  };
  result.onProfileAccessGranted = function(event) {
    const token = wx.getStorageSync('token');
    const shareToken = privateNoteShare(this);
    if (shareToken && (this.__privateNoteIdentity?.shareToken !== shareToken || this.__privateNoteIdentity.token !== token ||
      this.__privateNoteIdentity.userID !== Number(event?.detail?.profile?.id) || !hasCompleteProfile(event?.detail?.profile))) return;
    const contentKey = contentReaderShare(this);
    if (contentKey && (this.__contentReaderIdentity?.contentKey !== contentKey || this.__contentReaderIdentity.token !== token ||
      this.__contentReaderIdentity.userID !== Number(event?.detail?.profile?.id) || !hasCompleteProfile(event?.detail?.profile))) return;
    // optimistic=公开浏览页乐观放行：detail.token 即构造时的当前 token
    // （含未登录的空串），不要求服务端核验结果，其余守卫不变。
    // 边界：optimistic 只服务于三类公开浏览页；其余页面收到该事件一律忽略。
    if (event?.detail?.optimistic === true && (!publicBrowse(this) || contentKey)) return;
    const optimistic = event?.detail?.optimistic === true && publicBrowse(this) && !contentKey && event?.detail?.token === String(token || '');
    // upgrade=真实核验升级乐观放行：页面已被乐观放行（__accessOptimistic）
    // 时，服务端 authenticated 事件仍需进入以触发换号 reload（-1→真实id），
    // 让数据与 tracking 观察切到登录账号，否则登录后的转发丢失归因。
    const upgrade = !optimistic && this.__accessOptimistic === true;
    if (!protectedPage(this) || this.__accessDestroyed || !this.__accessVisible
      || (!optimistic && !upgrade && this.__accessActive)
      || (!optimistic && (!token || event?.detail?.token !== token))) return;
    this.__accessOptimistic = optimistic;
    const revision = this.__accessRevision = (this.__accessRevision || 0) + 1;
    const userID = Number(event?.detail?.profile?.id || 0);
    // A signed-in public reader starts optimistically with user id 0. When a
    // marked card is confirmed, reload its original options even though 0 is
    // falsy; otherwise the lock-induced onHide clears st/ht before the body is
    // allowed and the named view loses its designer attribution.
    if (contentKey && upgrade && this.__accessLoaded) this.__accessReload = true;
    if (this.__accessUserID && userID && this.__accessUserID !== userID && !this.__accessReload) {
      this.__accessReload = true;
      this.__accessOptions = { ...this.__accessOptions };
      if (!contentKey) {
        delete this.__accessOptions.st;
        delete this.__accessOptions.scene;
      }
    }
    this.__accessUserID = userID;
    this.__accessActive = true;
    this.__accessActiveToken = token;
    if (this.__accessReload && this.__accessLoaded) {
      invoke('onUnload', this);
      // Keep request generations monotonic so a late response for the previous
      // item cannot become valid again after this warm navigation.
      this.setData({ ...JSON.parse(JSON.stringify(definition.data || {})), __profileAccessReady: false });
      this.__accessLoaded = false;
      this.__accessRendered = false;
    }
    this.__accessReload = false;
    if (!this.__accessLoaded) {
      this.__accessLoaded = true;
      invoke('onLoad', this, [this.__accessOptions]);
    }
    this.setData({ __profileAccessReady: true, __profileAccessMounted: true }, () => {
      if (revision !== this.__accessRevision || !this.__accessActive || !this.__accessVisible || this.__accessDestroyed) return;
      if (token !== wx.getStorageSync('token')) {
        // 公开浏览页 token 变化（如前台登录）不锁内容：下次 onShow 会以
        // 新 token 乐观恢复；身份页维持原安全行为（上锁并重新核验）。
        if (!publicBrowse(this) || contentReaderShare(this)) { lock(this); verify(this); }
        return;
      }
      invoke('onShow', this);
      if (!this.__accessRendered) { this.__accessRendered = true; invoke('onReady', this); }
    });
  };
  result.queueProfileEntry = function(options) {
    if (!protectedPage(this) || this.__accessDestroyed) return;
    const nextSignature = signature(options);
    if (nextSignature === this.__accessEntrySignature) return;
    this.__accessEntrySignature = nextSignature;
    this.__accessOptions = { ...(options || {}) };
    this.__contentReaderGateKey = '';
    this.__contentReaderIdentity = null;
    this.__privateNoteIdentity = null;
    this.__shareProfileLogin = null;
    this.__shareProfileConfirmation = null;
    this.__accessReload = this.__accessLoaded === true;
    if (publicBrowse(this)) {
      // 公开浏览页收到新分享入口：乐观重载生命周期（granted 的 reload
      // 分支会重跑 onLoad），不锁页、不触发核验弹窗。
      this.__accessActive = false;
      optimisticGrant(this);
      return;
    }
    lock(this);
    verify(this);
  };
  if (typeof definition.acceptExternalEntry === 'function') {
    result.acceptExternalEntry = function(options) { this.queueProfileEntry(options); };
  }
  result.onHide = function() {
    if (!protectedPage(this)) return invoke('onHide', this, arguments);
    this.__accessVisible = false;
    if (this.__shareProfileLogin) this.__shareProfileLogin.hidden = true;
    // 被其他页面覆盖时不再整页卸载：已放行内容留在层栈里，返回时走静默核验，
    // 避免每次子页面往返都出现白屏闪烁。安全上锁仍由门禁失败与 App 隐藏负责。
    if (this.__accessActive) {
      this.__accessActive = false;
      this.__accessSuspended = true;
      invoke('onHide', this, arguments);
    }
  };
  result.onUnload = function() {
    if (!protectedPage(this)) return invoke('onUnload', this, arguments);
    this.__accessDestroyed = true;
    this.__accessVisible = false;
    this.__accessActive = false;
    if (this.__accessLoaded) return invoke('onUnload', this, arguments);
  };
  for (const name of ['onShareAppMessage', 'onShareTimeline', 'onPullDownRefresh', 'onReachBottom', 'onPageScroll']) {
    if (typeof definition[name] !== 'function') continue;
    result[name] = function() {
      if (protectedPage(this) && !this.__accessActive) {
        if (!name.startsWith('onShare')) return;
        if (this.__accessOptions?.team_root_id !== undefined && typeof definition.getTeamSharePayload === 'function') {
          return definition.getTeamSharePayload.call(this, name === 'onShareTimeline', true);
        }
        return {};
      }
      return invoke(name, this, arguments);
    };
  }
  return result;
}

function install() {
  if (installed) return;
  installed = true;
  const NativePage = Page;
  Page = definition => NativePage(wrapProfileAccess(definition));
  const NativeApp = App;
  App = definition => NativeApp({ ...definition, onHide() {
    // Stop visible tracking before App.onShow can resume a cached credential.
    const pages = typeof getCurrentPages === 'function' ? getCurrentPages() : [];
    for (const page of pages) if (typeof page.onProfileAccessAppHide === 'function') page.onProfileAccessAppHide();
    return typeof definition.onHide === 'function' ? definition.onHide.apply(this, arguments) : undefined;
  } });
}
// login-guard 等组件用它判断宿主页是否公开浏览页（决定"暂不登录"的
// 行为：公开页仅关浮层继续浏览，身份页返回上一页）。纯函数，无副作用。
const isPublicBrowseRoute = (route, options) => {
  const page = String(route || '').replace(/^\//, '');
  return PUBLIC_BROWSE_ROUTES.has(page)
    && !(page === 'pages/contentreader/contentreader' && options?.team_root_id !== undefined);
};
const isAccountOnlyRoute = route => ACCOUNT_ONLY_ROUTES.has(String(route || '').replace(/^\//, ''));
module.exports = { install, wrapProfileAccess, isPublicBrowseRoute, isAccountOnlyRoute };
