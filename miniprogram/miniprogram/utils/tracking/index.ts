// @ts-nocheck
'use strict';
const { createTracker, HEARTBEAT } = require('./core');
const api = require('./api');
const routes = require('./routes');
const STORAGE = 'share_tracking_queue_v1';
const CONSENT = 'share_tracking_consent_v1';
const CONSENT_CHOICE = 'share_tracking_consent_choice_v1';
// D6：关闭记录写入失败时记下意图，下次启动重放，避免重启后恢复采集。
const CONSENT_CLOSE_PENDING = 'share_tracking_consent_close_pending_v1';
// 服务端签发的静默身份句柄：绑定本安装标识，到期后由下次冷启动重新换取。
const WECHAT_IDENTITY = 'share_tracking_wechat_identity_v1';
// 冷启动首个入口最多等待换取多久：落地页那次访问也要归到微信身份上。
const WECHAT_IDENTITY_WAIT = 1500;
// wx.login 或换取接口可能永不回调，等待必须有上限。
const WECHAT_IDENTITY_LIMIT = 5000;
let sdk, config = { enabled: false }, installed = false, instance = '', timer;
// 静默身份：用户自己发起的登录用 businessLoginPending 标记在途，静默 wx.login 必须让开。
// 冷启动的入口共享一个等待截止时刻：窗口内的入口等剩余时间，窗口外才回落设备标识，
// 既不阻塞每个页面，也不会让一次访问先按设备键落成另一个会话。
let businessLoginPending = 0, silentLogin = null, identityWaitDeadline = 0;
// 静默身份的生效代次与登录态快照：任何使身份失效的事件都推进 revision，
// 让在途的换取流程在落盘前察觉变化并放弃。
let identityRevision = 0, identitySession, identityCacheAllowed = true;
let consentPage = null, consentRequest = null, consentChoice = null, consentRevision = 0, entryInvalidation = 0, identityRequest = null;
const safely = (fn, fallback) => { try { return fn(); } catch (_) { return fallback; } };
const sessionToken = () => safely(() => String(wx.getStorageSync('token') || ''), '');
// 开发者工具与体验版（envVersion 非 release）不向线上发事件流水：开发/验收的模拟器会长期挂着
// 页面每 5 秒一批，曾把线上事件表灌到上百万行并污染真实客户统计。取不到环境时按正式版放行。
function nonReleaseEnv() {
  return safely(() => {
    const info = wx.getAccountInfoSync && wx.getAccountInfoSync();
    return String(info && info.miniProgram && info.miniProgram.envVersion || 'release');
  }, 'release') !== 'release';
}
function id() { return 'e_' + Date.now().toString(36) + '_' + Math.random().toString(36).slice(2) + Math.random().toString(36).slice(2); }
function mono() { const performance = wx.getPerformance && wx.getPerformance(); return performance && typeof performance.now === 'function' ? performance.now() : null; }
function anonymousInstance() {
  // Stored random installation handle only; never device identifiers, fingerprint, location or account-derived ID.
  let value = safely(() => wx.getStorageSync('share_tracking_instance_v1'), '');
  if (value) return Promise.resolve(value);
  if (!wx.getRandomValues) return Promise.reject(new Error('随机标识能力不可用'));
  return new Promise((resolve, reject) => wx.getRandomValues({ length: 24, success(result) {
    value = Array.from(new Uint8Array(result.randomValues)).map(x => x.toString(16).padStart(2, '0')).join('');
    safely(() => wx.setStorageSync('share_tracking_instance_v1', value)); resolve(value);
  }, fail: reject }));
}
function getSDK() {
  if (sdk) return sdk;
  if (mono() == null) return null; // Never substitute user-adjustable wall time for duration.
  sdk = createTracker({ wall: Date.now, mono, id, random: Math.random,
    account: sessionToken,
    onBoundary(reason) {
      if (reason !== 'identity_change') return;
      for (const state of detachedRequiredViews) state.complete = true;
      detachedRequiredViews.clear();
    },
    queueAccount: session => safely(() => {
      const profile = wx.getStorageSync('userInfo') || {};
      return profile.token === session ? String(profile.id || '') : '';
    }, ''),
    loadDiagnostics:()=>wx.getStorageSync(STORAGE+'_diagnostics'),saveDiagnostics:value=>wx.setStorageSync(STORAGE+'_diagnostics',value),
    load: () => wx.getStorageSync(STORAGE), save: queue => wx.setStorageSync(STORAGE, queue),
    async entry(body, session, isCurrent) {
      if (!instance) instance = await anonymousInstance();
      // 设备标识照常上报；未登录时附带服务端签发的微信身份句柄，由服务端决定是否以它代替设备标识。
      if (!session && identityAllowed()) {
        if (!wechatIdentity() && identityRequest) {
          if (!identityWaitDeadline) identityWaitDeadline = Date.now() + WECHAT_IDENTITY_WAIT;
          const remaining = identityWaitDeadline - Date.now();
          if (remaining > 0) await waitAtMost(identityRequest, remaining);
        }
      }
      if (session !== sessionToken() || !isCurrent()) return null;
      // 等待可能跨越切号、同意变化或账号状态变化，入口发出前按当前状态重新判定。
      const identity = wechatIdentity();
      return api.request('/entry', 'POST', { ...body, client_instance: instance, anonymous_id: instance,
        ...(identity ? { wechat_identity: identity } : {}) }, undefined, true);
    },
    send: (body, credential) => nonReleaseEnv()
      ? Promise.resolve({ results: body.events.map(event => ({ event_id: event.event_id, status: 'accepted' })) })
      : api.request('/events/batch','POST',body,credential,true)
  });
  return sdk;
}
const WECHAT_IDENTITY_HANDLE = /^wi1\.[A-Za-z0-9_.-]{20,400}$/;
// 落盘与读取共用同一校验：存下来的句柄必须读得回来。
function validIdentityHandle(value) {
  return typeof value === 'string' && WECHAT_IDENTITY_HANDLE.test(value);
}
// 使已存的静默身份立即失效：切号、同意变化、采集关停、业务登录开始都会调用。
function invalidateWechatIdentity() {
  identityRevision++;
  identityCacheAllowed = false;
  safely(() => wx.removeStorageSync(WECHAT_IDENTITY));
}
// 跟踪登录态变化：token 一变就作废旧句柄，防止上一个账号的身份贴到下一个账号。
function observeIdentitySession() {
  const token = safely(() => String(wx.getStorageSync('token') || ''), null);
  if (token !== identitySession && (token !== '' || identitySession !== undefined)) invalidateWechatIdentity();
  identitySession = token;
  return token;
}
// 静默身份只在「未登录、无业务登录在途、配置同步、采集与微信身份开启、同意有效、非朋友圈单页」时可用。
function identityAllowed() {
  const token = observeIdentitySession();
  return token === '' && !businessLoginPending && configSequence === appliedConfigSequence &&
    config.enabled === true && config.wechat_identity === true && !!enabledConsent() &&
    safely(() => wx.getLaunchOptionsSync?.()?.scene, -1) !== 1154;
}
function wechatIdentity() {
  if (!identityAllowed() || !identityCacheAllowed) return '';
  const saved = safely(() => wx.getStorageSync(WECHAT_IDENTITY), null);
  return saved && saved.client === instance && validIdentityHandle(saved.identity) &&
    saved.consent === enabledConsent() && saved.notice === config.privacy_notice &&
    saved.choiceAt === currentConsentChoice()?.at &&
    Number(saved.expires) > Date.now() ? String(saved.identity) : '';
}
// 有上限地等一个 promise，先完成时清掉超时定时器。
function waitAtMost(promise, ms) {
  return new Promise(resolve => {
    const timer = setTimeout(() => resolve(''), ms);
    promise.then(value => { clearTimeout(timer); resolve(value); },
      () => { clearTimeout(timer); resolve(''); });
  });
}
// 每次冷启动只静默 wx.login 一次：仅限未登录、未关闭访问分析、且服务端开放该能力的访客。
// 换取 code 会刷新微信登录态，所以已登录、朋友圈单页模式、以及用户在此期间自己登录时都不进行。
function acquireWechatIdentity() {
  if (!identityAllowed() || !silentLogin) return Promise.resolve('');
  if (identityRequest) return identityRequest;
  const revision = identityRevision, choiceRevision = consentRevision;
  const current = () => identityAllowed() && revision === identityRevision && choiceRevision === consentRevision;
  const request = (async () => {
    if (!instance) instance = await anonymousInstance().catch(() => '');
    if (!instance || !current()) return '';
    // 句柄绑定安装标识，所以先取到标识再判断已存的句柄是否仍然可用。
    const stored = wechatIdentity();
    if (stored) return stored;
    const code = await silentLogin();
    // 用户自己的登录随时可能开始（businessLoginPending 使 identityAllowed 为假）：
    // 再调一次 wx.login 会刷新登录态，可能让他随后依赖 session_key 的动作失败。
    if (!code || !current()) return '';
    let value = null;
    try { value = await api.request('/identity', 'POST', { code, client_instance: instance, consent_version: enabledConsent() }, undefined, true); }
    catch (_) { return ''; }
    if (!validIdentityHandle(value?.identity) || !current()) return '';
    try {
      wx.setStorageSync(WECHAT_IDENTITY, { identity: value.identity, client: instance,
        consent: enabledConsent(), notice: config.privacy_notice, choiceAt: currentConsentChoice()?.at,
        expires: Date.now() + Math.max(60, Number(value.expires_in) || 60) * 1000 - 60000 });
      identityCacheAllowed = true;
    } catch (_) { return ''; }
    return wechatIdentity();
  })();
  identityRequest = request;
  // 单飞必须随请求结束清理；直接在 finish 里置空会被外层赋值写回一个已完成的 promise。
  const clear = () => { if (identityRequest === request) identityRequest = null; };
  request.then(clear, clear);
  return request;
}
function currentConsentChoice() {
  if(config.enabled!==true || !config.consent_version || !config.privacy_notice) return null;
  const choice=consentChoice || safely(()=>wx.getStorageSync(CONSENT_CHOICE),null);
  if(!choice||choice.explicit!==true) return null;
  // 存量迁移规则（P7：CONSENT_VERSION 不升级）：明确关闭是撤回语义，version/notice 变化
  // 都不能把它变回「未选择」，否则默认开启会静默覆盖用户已关闭的选择。
  if(choice.accepted!==true) return choice;
  // 明确开启仍须匹配当前版本与完整告知，才算当前同意。
  return choice.version===config.consent_version&&choice.notice===config.privacy_notice ? choice : null;
}
// 读取存量选择：把「读取异常」与「确实没有记录」分开，异常时必须失败关闭，
// 不能把读不到当成未选择而默认开启（可能覆盖已明确关闭）。
function readStoredChoice() {
  try { return { ok: true, value: wx.getStorageSync(CONSENT_CHOICE) || null }; }
  catch (_) { return { ok: false, value: null }; }
}
// 访问分析默认开启：仅当 config 就绪、且用户从未明确选择时才静默 setConsent(true)。
// 已明确关闭（resolved+accepted=false）不得被覆盖；config.enabled=false 时不得启用。
function ensureDefaultConsent() {
  if (config.enabled !== true || !config.consent_version || !config.privacy_notice) return false;
  if (consentChoiceState().resolved === true) return false;
  // 用一次可靠读取快照做判断：读取失败立即退出；读到明确关闭必须保留，不能被覆盖。
  let stored = consentChoice;
  if (!stored) {
    const read = readStoredChoice();
    if (!read.ok) return false;
    stored = read.value;
  }
  if (stored && stored.explicit === true && stored.accepted !== true) return false;
  return setConsent(true, 'default');
}
// D6：补写上次失败的关闭记录；用户后来主动开启过则丢弃旧意图。
function replayPendingClose() {
  const pending = safely(() => wx.getStorageSync(CONSENT_CLOSE_PENDING), null);
  if (!pending) return;
  const current = currentConsentChoice();
  // 仅当用户后来主动开启过（source=user）才放弃关闭意图；旧的 default 记录不算。
  if (current && current.explicit === true && current.accepted === true && current.source === 'user') { safely(() => wx.removeStorageSync(CONSENT_CLOSE_PENDING)); return; }
  invalidateWechatIdentity();
  const record = { version: String(pending.version || config.consent_version || ''), notice: String(pending.notice || config.privacy_notice || ''), accepted: false, explicit: true, source: 'user', at: new Date().toISOString() };
  try {
    wx.setStorageSync(CONSENT_CHOICE, record);
    consentChoice = record;
    try { wx.removeStorageSync(CONSENT); } catch (_) { /* 次要标记失败不阻断 */ }
    safely(() => wx.removeStorageSync(CONSENT_CLOSE_PENDING));
    const s = getSDK(); if (s) s.configure(config.enabled === true, '');
  } catch (_) { /* 仍写失败则保留意图，下次再试 */ }
}
function enabledConsent() {
  const choice=currentConsentChoice();
  return choice&&choice.accepted===true ? config.consent_version : '';
}
function consentChoiceState() {
  const choice=currentConsentChoice();
  return {resolved:!!choice,accepted:!!(choice&&choice.accepted===true)};
}
let configSequence=0, appliedConfigSequence=0, configApplied=false;
function refreshConfig() {
  // 请求序号：迟到的旧响应不得覆盖较新的配置，否则旧 enabled=true 会把已停用重新打开。
  const sequence=(configSequence+=1);
  return api.request('/config').then(value => {
    if(sequence<appliedConfigSequence)return config;
    appliedConfigSequence=sequence;
    // 服务端关停采集/微信身份，或条款轮换时，旧句柄立即作废，不得再随入口发送。
    if (value?.enabled !== true || value?.wechat_identity !== true ||
        (config.wechat_identity === true && (config.consent_version !== value.consent_version || config.privacy_notice !== value.privacy_notice))) invalidateWechatIdentity();
    config = value || {enabled:false}; if(config.enabled!==true)entryInvalidation++;
    configApplied = true;
    const s=getSDK(); if (s) s.configure(config.enabled===true, enabledConsent(), {awaitConsent:true});
    // D6：上次关闭写失败的重放必须先于默认开启，否则会先被默认开启覆盖。
    if (config.enabled === true) replayPendingClose();
    // 访问分析默认开启（T7.1）：只在「从未明确选择」时静默记录；不做每次启动强制开启。
    if (config.enabled === true) ensureDefaultConsent();
    if (config.wechat_identity === true && !enabledConsent()) invalidateWechatIdentity();
    return config;
  }).catch(() => {
    if(sequence<appliedConfigSequence)return config;
    appliedConfigSequence=sequence;
    invalidateWechatIdentity();
    // 回前台重拉失败（切回小程序的瞬间网络常未就绪）时沿用上一次已生效的配置：
    // 挂起采集会一直停到下次切回前台，这段时间的浏览全部丢失。只有从没拿到过配置才按关闭处理。
    if (configApplied) return config;
    config={enabled:false,configError:true}; if (sdk) sdk.suspend(); return config;
  });
}
function setConsent(accepted, source) {
  accepted=accepted===true;
  if (accepted && (config.enabled!==true || !config.consent_version || !config.privacy_notice)) return false;
  consentRevision++; if(accepted!==true)entryInvalidation++;
  if (!accepted) invalidateWechatIdentity();
  const previous=consentChoice || safely(()=>wx.getStorageSync(CONSENT_CHOICE),null) || safely(()=>wx.getStorageSync(CONSENT),null) || {};
  // source 区分「用户主动选择」与「默认开启迁移」，便于后台核查来源；关闭永远视为用户主动。
  const origin=accepted===true ? (source==='default' ? 'default' : 'user') : 'user';
  const record={version:config.consent_version||previous.version||'',notice:config.privacy_notice||previous.notice||'',accepted:accepted===true,explicit:true,source:origin,at:new Date().toISOString()};
  // 主选择记录写成功后才更新内存并开启 SDK；写入失败保持未决，避免「没落盘却已采集」。
  try { wx.setStorageSync(CONSENT_CHOICE,record); }
  catch (_) {
    if (accepted !== true) {
      // 关闭写失败：先停止运行时采集并保留本会话的关闭意图，调用方仍会收到 false 以便提示未保存。
      // 同时记录待重放意图，下次启动（refreshConfig 成功）优先补写关闭记录。
      safely(() => wx.setStorageSync(CONSENT_CLOSE_PENDING, { version: record.version, notice: record.notice, at: record.at }));
      consentChoice=record;
      const s=getSDK(); if (s) s.configure(false, '');
      if (sdk) sdk.suspend();
      if (typeof wx.showToast === 'function') wx.showToast({ title: '关闭暂未保存成功，本次会话已停止记录', icon: 'none' });
    }
    return false;
  }
  consentChoice=record;
  try { accepted ? wx.setStorageSync(CONSENT,{version:config.consent_version,at:new Date().toISOString()}) : wx.removeStorageSync(CONSENT); }
  catch (_) { /* 主记录已成功，次要标记失败不阻断 */ }
  const s=getSDK(); if (s) s.configure(config.enabled===true,accepted ? config.consent_version : ''); return true;
}
// A versioned, optional choice on every collectable public route. Reading
// stays available without initiating access analytics.
function consentPublicPage(page) {
  const policy=routes.policy(page&&page.route);
  return !trackingPreview(page)&&policy.collect&&!(policy.excludeSelf&&page.data&&page.data.isSelfHomepage);
}
// 统一同步页面上的同意状态：所有弹窗出口（确认/取消/异常/失败）都走这里，
// 避免存储恢复或告知刷新后页面仍停留在旧的 consented / pending / notice。
function syncConsentPageState(target) {
  if (!target || !target.data) return;
  const available = config.enabled === true && !!config.consent_version && !!config.privacy_notice;
  const unavailable = !available && (config.configError === true || config.enabled === true);
  const actual = consentChoiceState();
  safely(() => {
    const update = {};
    if (Object.prototype.hasOwnProperty.call(target.data, 'consented')) update.consented = actual.accepted;
    if (Object.prototype.hasOwnProperty.call(target.data, 'consentAvailable')) update.consentAvailable = available;
    if (Object.prototype.hasOwnProperty.call(target.data, 'consentChoicePending')) update.consentChoicePending = available && !actual.resolved;
    if (Object.prototype.hasOwnProperty.call(target.data, 'consentUnavailable')) update.consentUnavailable = unavailable;
    if (Object.prototype.hasOwnProperty.call(target.data, 'consentNotice')) update.consentNotice = String(config.privacy_notice || '');
    if (Object.keys(update).length) target.setData(update);
  });
}
function showConsentChoices(page, manual=false) {
  if(trackingPreview(page))return Promise.resolve(false);
  if(!manual && !consentPublicPage(page)) return Promise.resolve(false);
  if(consentRequest) return consentRequest;
  const request=refreshConfig().then(value=>{
    const target=manual?page:consentPage;
    // manual 由"我的"页主动触发，页面本身不是采集页，跳过采集页可见性校验。
    if(!target || trackingPreview(target) || (!manual&&(target.__trackingConsentVisible!==true||!consentPublicPage(target))))return false;
    // 配置失效（停用/缺字段/请求失败）也要把页面同步到最新状态，避免保留旧的询问块。
    syncConsentPageState(target);
    if(value.enabled!==true || !value.consent_version || !value.privacy_notice || typeof wx.showModal!=='function')return false;
    if(!manual && consentChoiceState().resolved)return false;
    const version=value.consent_version, notice=value.privacy_notice, revision=consentRevision;
    // 并发刷新可能已应用更新配置：配置快照不一致时不再打开过期弹窗。
    if(config.enabled!==true||config.consent_version!==version||config.privacy_notice!==notice){syncConsentPageState(target);return false;}
    return new Promise(resolve=>{
      // Pass the complete configured notice, without truncation or implicit consent.
      const active = enabledConsent() === version;
      const choiceState = consentChoiceState();
      // 三态：已开启 / 用户明确关闭 / 未决（默认开启尚未写入成功）。不能把未决说成用户关闭。
      const statusCopy = choiceState.resolved
        ? (choiceState.accepted ? '\n\n当前状态：已开启。关闭后停止记录可选访问分析，仍可阅读。' : '\n\n当前状态：已关闭。你可以继续阅读，也可以随时重新开启。')
        : '\n\n当前状态：未设置。你可以继续阅读，也可以在此设置访问分析。';
      // 只在服务端确实开放静默身份时说明，不宣告并未发生的处理。
      const identityCopy = config.wechat_identity === true ? '\n\n未登录时，我们用微信登录凭据派生一个匿名标识，把你在不同设备上的访问归为同一访客；你登录后，这些访问归入你的账号。' : '';
      try { wx.showModal({title:'访问分析说明',
        content:notice+identityCopy+'\n\n登录后，已获访问权限的管理人员可见账号昵称、头像及访问记录；不公开手机号或输入正文。我们默认记录访问与分享数据用于改进服务，可在设置中随时关闭，关闭后不再记录这些可选行为。打开设计师分享的笔记或方案时，仍会登记你的账号和查看时间。'+statusCopy,
        showCancel:true,confirmText:active?'保持开启':'开启分析',cancelText:active?'关闭分析':'保持关闭',
        success(result){
          if(result.confirm!==true && result.cancel!==true){syncConsentPageState(target);resolve(false);return;}
          const accepted=result.confirm===true;
          // 明确关闭永远优先：即使弹窗期间告知/版本已变化，也不能让「关闭」被过期 guard 吞掉。
          if(!accepted){
            const closed=setConsent(false);
            syncConsentPageState(target);
            resolve(closed);
            return;
          }
          if(trackingPreview(target) || (!manual&&(target.__trackingConsentVisible!==true||!consentPublicPage(target))) || revision!==consentRevision || version!==config.consent_version || notice!==config.privacy_notice || config.enabled!==true){syncConsentPageState(target);resolve(false);return;}
          const ok=setConsent(accepted);
          if(!ok&&accepted===true&&typeof wx.showToast==='function')wx.showToast({title:'开启暂未保存成功，请稍后重试',icon:'none'});
          // 页面状态从真实选择派生：写入失败时不得显示成功（关闭失败已在本会话停止采集）；
          // 存储恢复后保存成功也要同步清掉「未决提示」，否则仍显示询问块。
          syncConsentPageState(target);
          resolve(ok);
        },fail(){syncConsentPageState(target);resolve(false);}
      }); } catch (_) {resolve(false);}
    });
  }).catch(()=>false);
  consentRequest=request;
  request.then(()=>{if(consentRequest===request)consentRequest=null;});
  return request;
}
function consentPageVisible(page,visible) {
  page.__trackingConsentVisible=visible;
  // Reading stays available without choosing. Explicit choices live in Settings.
  if(visible){consentPage=page;}
  else if(consentPage===page)consentPage=null;
}
function splitPath(path, fallback) {
  const parts=String(path || ('/'+fallback)).split('?'); const query={};
  (parts[1]||'').split('&').filter(Boolean).forEach(pair => { const index=pair.indexOf('='); try {query[decodeURIComponent(index<0?pair:pair.slice(0,index))]=decodeURIComponent(index<0?'':pair.slice(index+1));}catch(_){} });
  return {route:parts[0].replace(/^\//,''),query};
}
function sharePath(value, token) {
  // Preserve business query byte-for-byte. Only replace this SDK's own tracking parameter.
  const original=String(value||''),question=original.indexOf('?');
  const path=question<0?original:original.slice(0,question);
  const query=question<0?'':original.slice(question+1).split('&').filter(part=>{
    if(!part)return false;
    try {const key=decodeURIComponent(part.split('=')[0]);return key!=='st'&&key!=='ht'&&key!=='untracked_share';}catch(_){return true;}
  }).join('&');
  const cleaned=path+(query?'?'+query:'');
  return token ? cleaned+(cleaned.includes('?')?'&':'?')+'st='+encodeURIComponent(token) : cleaned;
}
async function prepareShare(page, original, channel, cacheKey, emitIntent = true, isCurrent = () => true) {
  const s=getSDK();
  if(s)s.observation(page);
  const state=s && s.get(page);
  const accountAtStart=safely(()=>String(wx.getStorageSync('token')||''),'');
  const validityAtStart=entryInvalidation;
  const sourceRoute=state ? state.route : String(page.route||'').replace(/^\//,'');
  const target=splitPath(channel==='timeline'?'/'+sourceRoute+'?'+(original?.query||''):original?.path,sourceRoute);
  // 页面可记录访问，并不代表允许转发。按来源和目标校验，避免未授权时退回原始链接。
  const targetPolicy=routes.policy(target.route);
  if (routes.policy(sourceRoute).shareable===false || targetPolicy.shareable===false) return {};
  if (!enabledConsent() || !s?.diagnostics().enabled || !targetPolicy.collect) return original;
  const content=routes.binding(target.route,target.query);
  const pageContext=state && state.context;
  const bindingAtStart=state && state.content;
  const requestAtStart=state && state.request;
  const shareRevisionAtStart=state && state.shareRevision;
  // A cold direct entry can obtain a separate credential for the share target.
  // A pending inbound share needs its own verified parent before it can be forwarded.
  const validPage=()=>!state || (s.get(page)===state && (pageContext ? state.context===pageContext :
    emitIntent && !cacheKey && state.visible && state.ready && state.content===bindingAtStart &&
    state.request===requestAtStart && state.shareRevision===shareRevisionAtStart && !state.share &&
    !state.pendingEntry?.previous?.share_id && !state.context?.share_id));
  const validShare=()=>isCurrent() && validityAtStart===entryInvalidation &&
    accountAtStart===safely(()=>String(wx.getStorageSync('token')||''),'') && enabledConsent() && s.diagnostics().enabled && validPage();
  if(!validShare())return original;
  let context=pageContext;
  try {
    if(!context){
      if(!validShare())return original;
      context=await s.requestEntry({route_key:target.route,content_id:content.id,content_version:content.version,consent_version:enabledConsent()},validShare);
    }
    if(!context?.entry_token || !validShare())return original;
    let version=content.version || (!pageContext || (state.route===target.route && state.content.id===content.id) ? context.content_version : 0);
    if(content.id && !version){const targetEntry=await s.requestEntry({route_key:target.route,content_id:content.id,consent_version:enabledConsent()},validShare);if(!targetEntry)return original;version=targetEntry.content_version;}
    if(!validShare())return original;
    const share=await api.request('/shares','POST',{route_key:target.route,content_id:content.id,content_version:version,
      parent_share_id:context.share_id || undefined,channel,prepared:emitIntent===false,idempotency_key:id()},context.entry_token,true);
    if(!share.share_token || !validShare())return original;
    const cacheState=state || (page.__trackingShareState=page.__trackingShareState||{shareCache:{}});
    const intentRoute=pageContext?state.route:target.route, intentContent=pageContext?bindingAtStart:content;
    if(cacheKey) { cacheState.shareIds=cacheState.shareIds||{}; cacheState.shareIds[cacheKey]={id:share.share_id,context,route:intentRoute,content:intentContent,options:page.__trackingOptions,shareRevision:state?.shareRevision,expires:share.expires_at ? Date.parse(share.expires_at):Date.now()+300000,account:accountAtStart,validity:validityAtStart,view:state&&state.view}; }
    if(emitIntent)s.shareIntent(context,intentRoute,intentContent,share.share_id,channel);
    return channel==='timeline' ? { ...original,query:sharePath('?'+(original.query||''),share.share_token).replace(/^\?/,'') } : {...original,path:sharePath(original.path||'/'+state.route,share.share_token)};
  } catch (error) {
    if(state)state.shareFailure={stage:'share_prepare',statusCode:Number(error&&error.statusCode)||0,code:error&&error.code||'unavailable',networkError:!!(error&&error.networkError)};
    return original;
  }
}
// Confirm an actual copy gesture using its prepared Share; never mint a second
// Share merely to record the action. Account/context changes invalidate it.
function confirmPreparedShare(page, key, channel) {
  return safely(() => {
    const s = getSDK();
    if (!enabledConsent() || !s?.diagnostics().enabled) return false;
    s.observation(page);
    const state = s.get(page), cache = state || page.__trackingShareState;
    const meta = cache?.shareIds?.[key];
    if (!meta || meta.expires <= Date.now() || meta.options !== page.__trackingOptions ||
        meta.account !== sessionToken() || meta.validity !== entryInvalidation ||
        (state && (meta.context !== state.context || meta.view !== state.view || meta.shareRevision !== state.shareRevision))) return false;
    if (!meta.intentConfirmed) {
      s.shareIntent(meta.context, meta.route, meta.content, meta.id, channel);
      meta.intentConfirmed = true;
    }
    return true;
  }, false);
}
function namedViewRendered(page) {
  const open=page.namedViewOpen;
  return !!open&&open.account===sessionToken()&&open.renderedSequence===page.loadSequence;
}
function updateReady(page) {
  const s=getSDK(); if (!s || !s.get(page)) return;
  const markedReader=page.route==='pages/contentreader/contentreader'&&page.data?.content?.requires_login===true;
  const ready=(!markedReader||namedViewRendered(page))&&routes.ready(page.route,page.data||{},page.__trackingRendered);
  s.ready(page,ready,routes.binding(page.route,page.__trackingOptions||{}),markedReader ? page.namedViewOpen?.account : undefined);
}
const DEFAULT_SHARE_TITLE='甲第灵光 · AI建房助手';
function publicShareQuery(page) {
  const policy=routes.policy(String(page.route||'').replace(/^\//,''));
  if(!policy.collect||!policy.idKey)return '';
  const options=page.__trackingOptions||{};
  const value=options[policy.idKey]??options[policy.idAlias];
  return value==null||value===''?'':policy.idKey+'='+encodeURIComponent(String(value));
}
function timelineShareValue(value) {
  if(!value||typeof value!=='object'||!Object.keys(value).length||Object.prototype.hasOwnProperty.call(value,'query'))return value;
  // An omitted query inherits the current page query in WeChat. Business pages
  // must opt in to each safe parameter instead of exposing all launch options.
  return {...value,query:''};
}
const PLAIN_SHARE_ROUTES=new Set(['pages/contentreader/contentreader','pages/collectionreader/collectionreader']);
function plainShareMode(route,options) {
  return PLAIN_SHARE_ROUTES.has(String(route||'').replace(/^\//,''))&&String(options&&options.untracked_share||'')==='1';
}
function managementPreviewMode(route,options) {
  return String(route||'').replace(/^\//,'')==='pages/contentreader/contentreader'&&(options?.team_root_id!==undefined||String(options&&options.management_preview||'')==='1');
}
function workbenchPreviewMode(route,options) {
  return String(route||'').replace(/^\//,'')==='pages/contentreader/contentreader'&&String(options&&options.workbench_preview||'')==='1';
}
function trackingPreview(page) {
  return page?.__trackingManagementPreview===true||page?.__trackingWorkbenchPreview===true;
}
function updateTrackingMode(page,route,options) {
  page.__trackingPlainShare=plainShareMode(route,options);
  page.__trackingManagementPreview=managementPreviewMode(route,options);
  page.__trackingTeamReader=String(route||'').replace(/^\//,'')==='pages/contentreader/contentreader'&&options?.team_root_id!==undefined;
  page.__trackingWorkbenchPreview=workbenchPreviewMode(route,options);
}
const FRIEND='app_message', TIMELINE='timeline';
const NATIVE_SHARE_MENUS={ [FRIEND]:'shareAppMessage', [TIMELINE]:'shareTimeline' };
const SHARE_PREHEAT_TIMEOUT=6000;

function cacheForShare(page, state) {
  return state || (page.__trackingShareState ||= {});
}

function shareSlotMatches(page, slot, payload, channel) {
  const s=sdk, state=s&&s.get(page);
  return !!slot && slot.key===nativeShareKey(payload,channel) &&
    page.__trackingOptions===slot.options && slot.currentAccount() &&
    enabledConsent() && !!s?.diagnostics().enabled && state===slot.state &&
    (!state || state.ready && state.context===slot.context && state.view===slot.view && state.shareRevision===slot.revision);
}
function nativeShareKey(payload, channel) {
  return channel===FRIEND ? payload?.path : payload?.query;
}
function clearShareSlot(page, channel) {
  const slot=page.__trackingNativeShares?.[channel];
  if (!slot) return;
  delete page.__trackingNativeShares[channel];
  clearTimeout(slot.renewal);
  slot.finish(null);
}
function visibleNativeCard(page, payload, channel) {
  const slot=page.__trackingNativeShares?.[channel];
  return page.__trackingPageVisible && shareSlotMatches(page,slot,payload,channel) &&
    slot.card && slot.expires>Date.now() ? slot : null;
}
function preheatNativeCard(page, payload, channel) {
  const s=getSDK(), state=s&&s.get(page), slots=(page.__trackingNativeShares ||= {});
  const old=slots[channel];
  if (shareSlotMatches(page,old,payload,channel) && (!old.expires || old.expires>Date.now())) return old;
  clearShareSlot(page,channel);
  if (!payload || !enabledConsent() || !s?.diagnostics().enabled || state && (!state.ready || !state.entryReady || !state.context || !state.view)) return null;

  const slot={
    key:nativeShareKey(payload,channel), options:page.__trackingOptions,
    state, context:state?.context, view:state?.view, revision:state?.shareRevision,
    currentAccount:captureEntryValidity(), pending:true,
  };
  slots[channel]=slot;
  const key='native:'+channel;
  const samePage=()=>page.__trackingPageVisible && slots[channel]===slot && shareSlotMatches(page,slot,payload,channel);
  let resolve;
  slot.promise=new Promise(done=>{resolve=done;});
  slot.finish=card=>{
    if (!slot.pending) return;
    slot.pending=false;
    clearTimeout(timeout);
    resolve(card);
  };
  const timeout=setTimeout(()=>{
    if (state && samePage()) state.shareFailure={stage:'share_prepare',statusCode:0,code:'prepare_timeout'};
    slot.finish(null);
    if (samePage()) page.__syncTrackedShareMenus();
  },SHARE_PREHEAT_TIMEOUT);
  prepareShare(page,payload,channel,key,false,()=>slot.pending&&samePage()).then(card=>{
    if (!slot.pending) return;
    if (samePage()) {
      const value=nativeShareKey(card,channel);
      const meta=cacheForShare(page,state).shareIds?.[key];
      if (meta && value && value!==slot.key && splitPath(channel===FRIEND?value:'?'+value,'').query.st) {
        slot.card=card;
        slot.meta=meta;
        slot.expires=meta.expires;
        if (state) state.shareFailure=null;
      }
      slot.finish(slot.card || null);
      page.__syncTrackedShareMenus();
    } else slot.finish(null);
  },()=>{
    slot.finish(null);
    if (samePage()) page.__syncTrackedShareMenus();
  });
  return slot;
}
function renewShareSlot(page, slot, channel) {
  if (!slot || slot.renewal) return;
  const remaining=slot.expires-Date.now();
  const delay=remaining-Math.min(1000,remaining/10);
  slot.renewal=setTimeout(()=>{
    slot.renewal=null;
    if (page.__trackingNativeShares?.[channel]!==slot || !page.__trackingPageVisible) return;
    if (delay<=86400000) clearShareSlot(page,channel);
    page.__syncTrackedShareMenus();
  },Math.max(1,Math.min(86400000,delay)));
  if (slot.renewal?.unref) slot.renewal.unref();
}
function showTrackedMenus(page, friend, timeline, pending) {
  const status={trackedFriendReady:!!friend,trackedTimelineReady:!!timeline,trackedFriendPending:!!pending};
  if (page.data && Object.keys(status).some(key=>page.data[key]!==status[key])) page.setData?.(status);
  const menus=[...(friend?[NATIVE_SHARE_MENUS[FRIEND]]:[]), ...(timeline?[NATIVE_SHARE_MENUS[TIMELINE]]:[])];
  const signature=menus.join(',');
  if (signature===page.__trackingMenuState) return;
  page.__trackingMenuState=signature;
  const hidden=Object.values(NATIVE_SHARE_MENUS).filter(menu=>!menus.includes(menu));
  if (hidden.length) wx.hideShareMenu?.({menus:hidden});
  if (menus.length && wx.getLaunchOptionsSync?.()?.scene!==1154) {
    wx.showShareMenu?.({menus,fail:()=>console.warn('分享菜单开启失败',page.route)});
  }
}

function wrapPage(definition) {
  const result={...definition};
  const hasCustomAppShare=typeof definition.onShareAppMessage==='function';
  const hasCustomTimelineShare=typeof definition.onShareTimeline==='function';
  const hasFriendGetter=typeof definition.getFriendSharePayload==='function';
  const invoke=(name,page,args)=>typeof definition[name]==='function'?definition[name].apply(page,args):undefined;
  const routeFor=page=>String(page.route||'').replace(/^\//,'');
  const trackedPage=page=>routes.policy(routeFor(page)).collect || hasFriendGetter;
  const friendValue=(page,args=[])=>hasFriendGetter?invoke('getFriendSharePayload',page,[]):
    hasCustomAppShare?invoke('onShareAppMessage',page,args):{
      title:DEFAULT_SHARE_TITLE,path:routes.policy(routeFor(page)).collect?'/'+routeFor(page)+(publicShareQuery(page)?'?'+publicShareQuery(page):''):'/pages/index/index'
    };
  const timelineValue=page=>timelineShareValue(typeof definition.getTimelineSharePayload==='function'
    ? invoke('getTimelineSharePayload',page,[])
    : !hasCustomTimelineShare && routes.policy(routeFor(page)).collect?{title:DEFAULT_SHARE_TITLE,query:publicShareQuery(page)}:{});
  const teamNativeShare=(page,channel)=>{
    const timeline=channel===TIMELINE;
    const payload=page.__trackingPageVisible?safely(()=>timeline?timelineValue(page):friendValue(page)):null;
    return nativeShareKey(payload,channel)?payload:invoke('getTeamSharePayload',page,[timeline,true]);
  };
  const payloadFor=(page,channel)=>{
    const data=page.data||{}, policy=routes.policy(routeFor(page));
    if (policy.shareable===false || !trackedPage(page) || !page.__trackingRendered || page.__trackingManagementPreview ||
        data.contentReady===false || data.videoSharePreparing || data.videoShareUnavailable ||
        (policy.excludeSelf&&data.isSelfHomepage)) return null;
    if (page.__trackingPlainShare && page.__trackingLegacyShareOptions!==page.__trackingOptions) return null;
    if (channel===FRIEND) {
      if (policy.kind==='collection' && !sessionToken()) return null;
      const payload=friendValue(page);
      if (typeof payload?.path!=='string') return null;
      const target=routes.policy(splitPath(payload.path,'').route);
      return target.collect && target.shareable!==false ? payload : null;
    }
    if (!policy.collect || data.isDocument || data.timelineShareReady===false) return null;
    const payload=timelineValue(page);
    return typeof payload?.query==='string' ? payload : null;
  };
  const syncShareMenus=page=>{
    if (!trackedPage(page) || !page.__trackingPageVisible || page.__syncingTrackedShares) return;
    page.__syncingTrackedShares=true;
    try {
      if(page.__trackingTeamReader){
        const ready=page.__trackingRendered&&page.data?.contentReady!==false;
        showTrackedMenus(page,ready&&!!friendValue(page)?.path,ready&&!!timelineValue(page)?.query,false);
        return;
      }
      sdk?.observation(page);
      const state=sdk?.get(page);
      if (page.__trackingObservedState!==state) {
        page.__trackingObserveStop?.();
        page.__trackingObservedState=state;
        page.__trackingObserveStop=state ? sdk.observe(page,()=>safely(()=>syncShareMenus(page))) : null;
      }
      const friend=safely(()=>payloadFor(page,FRIEND)), timeline=safely(()=>payloadFor(page,TIMELINE));
      const pending=preheatNativeCard(page,friend,FRIEND);
      preheatNativeCard(page,timeline,TIMELINE);
      const readyFriend=visibleNativeCard(page,friend,FRIEND),readyTimeline=visibleNativeCard(page,timeline,TIMELINE);
      renewShareSlot(page,readyFriend,FRIEND);
      renewShareSlot(page,readyTimeline,TIMELINE);
      showTrackedMenus(page,readyFriend,readyTimeline,pending?.pending);
    } finally {page.__syncingTrackedShares=false;}
  };
  const shareTracked=(page,payload,channel)=>{
    sdk?.observation(page);
    const slot=visibleNativeCard(page,payload,channel);
    if (!slot) {safely(()=>syncShareMenus(page));return {};}
    const {promise,...card}=payload;
    const field=channel===FRIEND?'path':'query';
    const meta=slot.meta;
    sdk.shareIntent(meta.context,meta.route,meta.content,meta.id,channel);
    return {...card,[field]:slot.card[field]};
  };
  const resetFailedShares=page=>{
    for (const channel of Object.keys(NATIVE_SHARE_MENUS)) {
      const slot=page.__trackingNativeShares?.[channel];
      if (slot && !slot.pending && !slot.card) clearShareSlot(page,channel);
    }
  };
  result.retryTrackedSharing=async function(){
    if (!trackedPage(this) || routes.policy(routeFor(this)).shareable===false) return;
    if(this.__trackingTeamReader){safely(()=>syncShareMenus(this));return;}
    if (!config.enabled) await refreshConfig();
    if (routes.policy(routeFor(this)).kind==='collection' && !sessionToken()) {
      wx.navigateTo?.({url:'/pages/login/login'});
      return;
    }
    if (!enabledConsent()) {
      wx.showToast?.({title:config.enabled?'请先在设置中开启访问分析':'分享暂不可用，请稍后重试',icon:'none'});
      return;
    }
    if (this.__trackingPlainShare) this.__trackingLegacyShareOptions=this.__trackingOptions;
    resetFailedShares(this);
    safely(()=>syncShareMenus(this));
    const slot=this.__trackingNativeShares?.[FRIEND];
    if ((!slot || !await slot.promise) && this.__trackingPageVisible) wx.showToast?.({title:'分享暂不可用，请重试',icon:'none'});
  };
  result.onLoad=function(options) {
    safely(()=>{
      this.__trackingOptions=options||{};
      const route=routeFor(this);
      updateTrackingMode(this,route,options);
      if (routes.policy(route).collect&&!this.__trackingPlainShare&&!trackingPreview(this)) {
        getSDK()?.register(this,route,routes.binding(route,options||{}),(options||{}).st,(options||{}).ht);
      }
      this.__syncTrackedShareMenus=()=>safely(()=>syncShareMenus(this));
      this.__retryFailedShares=()=>safely(()=>{resetFailedShares(this);syncShareMenus(this);});
      this.__retryRequiredBasicView=()=>{
        const configState=this.__requiredViewConfig;if(configState)void recoverRequiredViewConfig(this,configState);
        const state=this.__requiredBasicView;if(state)void sendRequiredView(this,state);
      };
      if (!trackedPage(this)) {
        const hidden=[...(!hasCustomAppShare?[NATIVE_SHARE_MENUS[FRIEND]]:[]), ...(!hasCustomTimelineShare?[NATIVE_SHARE_MENUS[TIMELINE]]:[])];
        if (hidden.length) wx.hideShareMenu?.({menus:hidden});
        return;
      }
      showTrackedMenus(this,false,false,false);
      const original=this.setData;
      if (typeof original==='function') this.setData=function(data,callback){
        return original.call(this,data,()=>{
          safely(()=>{updateReady(this);syncShareMenus(this);});
          if (callback) callback.call(this);
        });
      };
    });
    return invoke('onLoad',this,arguments);
  };
  result.onReady=function() {
    const output=invoke('onReady',this,arguments);
    this.__trackingRendered=true;
    safely(()=>{updateReady(this);syncShareMenus(this);});
    return output;
  };
  result.onShow=function() {
    this.__trackingPageVisible=true;
    this.__trackingMenuState=undefined;
    resetFailedShares(this);
    const output=invoke('onShow',this,arguments);
    safely(()=>{consentPageVisible(this,!trackingPreview(this));if(!trackingPreview(this))getSDK()?.show(this);updateReady(this);syncShareMenus(this);});
    this.__retryRequiredBasicView?.();
    return output;
  };
  const hide=(page,unload)=>{
    // Only finish an already initiated, profile-confirmed single open. A
    // pending config or unrendered page is not evidence of a reading.
    const state=page.__requiredBasicView;
    if(state && !state.complete && requiredViewCurrent(page,state)) {
      state.left=true;
      if(detachedRequiredViews.size>=MAX_PENDING_REQUIRED_VIEWS)detachedRequiredViews.delete(detachedRequiredViews.values().next().value);
      detachedRequiredViews.add(state);
    }
    page.__trackingPageVisible=false;
    if(page.__requiredBasicView?.timer){clearTimeout(page.__requiredBasicView.timer);page.__requiredBasicView.timer=null;}
    if(page.__requiredViewConfig?.timer){clearTimeout(page.__requiredViewConfig.timer);page.__requiredViewConfig.timer=null;}
    if(unload){page.__requiredBasicView=null;page.__requiredViewConfig=null;}
    consentPageVisible(page,false);
    for (const channel of Object.keys(NATIVE_SHARE_MENUS)) {
      const slot=page.__trackingNativeShares?.[channel];
      if (unload || slot?.pending) clearShareSlot(page,channel);
      else if (slot) {clearTimeout(slot.renewal);slot.renewal=null;}
    }
    if (unload) page.__trackingObserveStop?.();
    sdk?.hide(page,unload);
  };
  result.onHide=function() {safely(()=>hide(this,false));return invoke('onHide',this,arguments);};
  result.onUnload=function() {safely(()=>hide(this,true));return invoke('onUnload',this,arguments);};
  result.onShareAppMessage=function() {
    if(this.__trackingTeamReader)return teamNativeShare(this,FRIEND);
    if (trackedPage(this)) return safely(()=>shareTracked(this,payloadFor(this,FRIEND),FRIEND),{});
    return hasCustomAppShare?friendValue(this,arguments):{};
  };
  result.onShareTimeline=function() {
    if(this.__trackingTeamReader)return teamNativeShare(this,TIMELINE);
    if (trackedPage(this)) return safely(()=>shareTracked(this,payloadFor(this,TIMELINE),TIMELINE),{});
    return hasCustomTimelineShare?timelineShareValue(invoke('onShareTimeline',this,arguments)):{};
  };
  // Preserve each business callback's receiver, arguments, return value and
  // exceptions. Analytics failures must never block an existing action.
  const actions=new Set([].concat(...Object.keys(routes.OBSERVED_ACTIONS).map(route=>routes.OBSERVED_ACTIONS[route])));
  actions.forEach(name=>{
    if(typeof definition[name]!=='function')return;
    result[name]=function(){
      safely(()=>{
        if(!sdk || !sdk.diagnostics().enabled)return;
        const action=routes.observedAction(this.route,name,this,arguments[0]);
        if(action)sdk.emit(this,action.type,action.extra);
      });
      return invoke(name,this,arguments);
    };
  });
  return result;
}
// 业务微信登录的保护凭据：从登录开始到服务端 token 回包为止，静默换码一律让路；
// release 后按当前登录态复核，旧账号的静默身份立即作废。
function beginBusinessWechatLogin() {
  businessLoginPending++;
  invalidateWechatIdentity();
  let released = false;
  return {
    ready: identityRequest?.catch(() => ''),
    release() {
      if (released) return;
      released = true;
      businessLoginPending--;
      observeIdentitySession();
    },
  };
}
function install() {
  if (installed) return; installed=true;
  // 静默身份用捕获的原生 wx.login，不改标记；业务代码的 wx.login 在回调前算作「登录在途」。
  if (typeof wx.login === 'function') {
    const nativeLogin = wx.login.bind(wx);
    silentLogin = () => new Promise(resolve => {
      let done = false;
      const complete = value => { if (!done) { done = true; clearTimeout(limit); resolve(value); } };
      const limit = setTimeout(() => complete(''), WECHAT_IDENTITY_LIMIT);
      safely(() => nativeLogin({ timeout: WECHAT_IDENTITY_LIMIT, success: result => complete(String(result?.code || '')), fail: () => complete('') }), () => complete(''));
    });
    wx.login = function(options) {
      const pending = beginBusinessWechatLogin();
      const start = () => {
        try {
          return nativeLogin({ ...(options || {}),
            success: result => { pending.release(); options?.success?.(result); },
            fail: error => { pending.release(); options?.fail?.(error); },
            complete: result => { pending.release(); options?.complete?.(result); },
          });
        } catch (error) {
          pending.release();
          throw error;
        }
      };
      // 已有的静默换码先结束，再取业务登录 code，避免两次 wx.login 并发刷新登录态。
      if (!pending.ready) return start();
      void pending.ready.then(start, start).catch(error => options?.fail?.(error));
    };
  }
  const NativePage=Page; Page=function(definition){return NativePage(wrapPage(definition));};
  const NativeApp=App; App=function(definition){
    const wrapped={...definition};
    ['onLaunch','onShow','onHide'].forEach(name=>{wrapped[name]=function(options){
      safely(()=>{
        const s=getSDK();
        if(name==='onLaunch') {
          refreshConfig().then(() => safely(() => acquireWechatIdentity()));
          if (!timer) timer=setInterval(()=>safely(()=>{sdk?.tick();retryDetachedRequiredViews();}),HEARTBEAT);
          wx.onNetworkStatusChange?.(status=>{
            if (!status.isConnected) return;
            sdk?.networkRestored();
            retryDetachedRequiredViews();
            if (typeof getCurrentPages==='function') {
              const pages=getCurrentPages();
              pages[pages.length-1]?.__retryFailedShares?.();
              pages[pages.length-1]?.__retryRequiredBasicView?.();
            }
          });
        }
        if(name==='onShow'){
          inBackground=false;
          observeIdentitySession();
          // 切后台期间服务端可能关停采集或轮换条款；回前台时重新对齐配置。
          if (this.__trackingResuming) {
            this.__trackingResuming = false;
            void refreshConfig();
          }
          if(options&&options.path&&options.query&&typeof getCurrentPages==='function'){
            const pages=getCurrentPages(),page=pages[pages.length-1];
            if(page&&page.route===options.path){
              if(plainShareMode(options.path,options.query)||managementPreviewMode(options.path,options.query)||workbenchPreviewMode(options.path,options.query)){
                resolvePageOptions(page,options.query,false);
              }
              if(typeof page.queueProfileEntry==='function')page.queueProfileEntry(options.query);
              else if(typeof page.acceptExternalEntry==='function')page.acceptExternalEntry(options.query);
            }
          }
          if(s)s.appShow(options);
          retryDetachedRequiredViews();
        }
        if(name==='onHide') {
          inBackground=true;
          this.__trackingResuming = true;
          if (s) s.appHide();
        }
      });
      return typeof definition[name]==='function'?definition[name].apply(this,arguments):undefined;
    };}); return NativeApp(wrapped);
  };
}
function resolvePageOptions(page, options, applyAttribution = true) {
 page.__trackingOptions=options;
 const route=String(page&&page.route||'').replace(/^\//,'');
 const wasPreview=trackingPreview(page),s=getSDK();
 updateTrackingMode(page,route,options);
 const preview=trackingPreview(page);
 if(preview||wasPreview)consentPageVisible(page,!preview&&page.__trackingPageVisible===true);
 let p=s&&s.get(page);
 if(preview||page.__trackingPlainShare){
  if(p)s.hide(page,true);
  p=null;
 }else if(s&&routes.policy(route).collect&&!p){
  p=s.register(page,route,routes.binding(route,options||{}),(options||{}).st,(options||{}).ht);
  if(page.__trackingConsentVisible===true)s.show(page);
 }
 if(p&&applyAttribution){p.share=options.st||'';p.handoff=p.share?options.ht||'':'';p.shareRevision=(p.shareRevision||0)+1;}
 updateReady(page);
 page.__syncTrackedShareMenus?.();
}
function shareDiagnostics(page){
  const state=sdk&&sdk.get(page);if(!state)return null;
  const status=state.context&&state.context.attribution_status;
  return ['share','unattributed','invalid_share','expired_share','revoked_share','mismatched_share'].includes(status)
    ? {...(state.shareFailure||{}),attribution_status:status} : state.shareFailure||null;
}
function waitForCollectionEntry(page, id, version) {
  const s = getSDK();
  if (!s || !s.get(page)?.share) return false;
  // A first-time visitor can wait for the normal config and choice flow.
  // Waiting neither writes a choice nor starts a tracking entry.
  const awaitingConfig = () => {
    if (appliedConfigSequence && !config.configError) return false;
    const stored = readStoredChoice();
    if (!stored.ok || safely(() => wx.getStorageSync(CONSENT_CLOSE_PENDING), true)) return false;
    const choice = consentChoice || stored.value;
    return !choice || (choice.explicit === true && choice.accepted === true);
  };
  if (appliedConfigSequence === configSequence && awaitingConfig()) refreshConfig();
  return s.waitForCollectionEntry(page, id, version, awaitingConfig);
}
function captureEntryValidity(){const revision=entryInvalidation,account=safely(()=>String(wx.getStorageSync('token')||''),'');return()=>revision===entryInvalidation&&account===safely(()=>String(wx.getStorageSync('token')||''),'');}
const REQUIRED_VIEW_CONSENT='workbench_view_v1';
const REQUIRED_VIEW_PENDING='workbench_required_view_pending_v1';
const MAX_PENDING_REQUIRED_VIEWS=64;
// A closed reader has no page callback left to retry. Hold its verified
// single-open request in memory only, with the original account and deadline.
const detachedRequiredViews=new Set();
let inBackground=false;
function retryDetachedRequiredViews(){
 if(inBackground)return;
 for(const state of detachedRequiredViews){
  if(!canFinishRequiredView(null,state)){detachedRequiredViews.delete(state);continue;}
  void sendRequiredView(null,state);
 }
}
function requiredViewID(){
 return new Promise((resolve,reject)=>{
  if(typeof wx.getRandomValues!=='function'){reject(new Error('随机标识能力不可用'));return;}
  wx.getRandomValues({length:24,success(result){resolve(Array.from(new Uint8Array(result.randomValues)).map(value=>value.toString(16).padStart(2,'0')).join(''));},fail:reject});
 });
}
function requiredViewTokenDigest(value){
 let first=0x811c9dc5,second=0x9e3779b9;
 for(const char of String(value||'')){const code=char.charCodeAt(0);first=Math.imul(first^code,0x01000193);second=Math.imul(second^code,0x85ebca6b);}
 return (first>>>0).toString(16).padStart(8,'0')+(second>>>0).toString(16).padStart(8,'0');
}
function requiredViewCurrent(page,state){
 const choice=consentChoiceState();
 return page?.__requiredBasicView===state&&page.__trackingPageVisible===true&&page.data?.contentReady===true&&namedViewRendered(page)&&page.namedViewOpen.generation===state.generation&&
  state.account===sessionToken()&&!enabledConsent()&&choice.resolved===true&&choice.accepted===false;
}
function canFinishRequiredView(page,state){
 const now=mono();
 if(state.complete||state.consentRevision!==consentRevision||state.invalidation!==entryInvalidation||
    (state.started!=null&&(now==null||now<state.started||now-state.started>=90000)))return false;
 if(requiredViewCurrent(page,state))return true;
 if(!state.left||state.started==null||state.account!==sessionToken()||enabledConsent()||config.enabled!==true)return false;
 const choice=consentChoiceState(),profile=safely(()=>wx.getStorageSync('userInfo')||{},{});
 return choice.resolved===true&&choice.accepted===false&&profile.token===state.account&&Number(profile.id)===state.ownerID;
}
function scheduleRequiredViewRetry(page,state){
 if(!requiredViewCurrent(page,state)||state.complete||state.timer)return;
 state.attempts=(state.attempts||0)+1;
 const delay=Math.min(30000,1000*2**Math.min(state.attempts-1,5));
 state.timer=setTimeout(()=>{state.timer=null;void sendRequiredView(page,state);},delay);
 state.timer?.unref?.();
}
function readPendingRequiredViews(){
 const stored=safely(()=>wx.getStorageSync(REQUIRED_VIEW_PENDING),null);
 // Earlier clients persisted one pending view as a single object.
 const records=Array.isArray(stored)?stored:[stored];
 return records.slice(-MAX_PENDING_REQUIRED_VIEWS).filter(record=>record&&Number.isSafeInteger(record.owner_id)&&record.owner_id>0&&
  typeof record.content_key==='string'&&/^[A-Za-z0-9_-]{8,128}$/.test(String(record.identifier||''))&&Number.isFinite(Date.parse(record.occurred_at)));
}
function savePendingRequiredView(record){
 const others=readPendingRequiredViews().filter(item=>item.identifier!==record.identifier&&Date.now()-Date.parse(item.occurred_at)<90000);
 safely(()=>wx.setStorageSync(REQUIRED_VIEW_PENDING,[...others,record].slice(-MAX_PENDING_REQUIRED_VIEWS)));
}
function clearRequiredViewPending(identifier){
 const pending=readPendingRequiredViews();
 const remaining=pending.filter(record=>record.identifier!==identifier);
 if(remaining.length===pending.length)return;
 if(remaining.length)safely(()=>wx.setStorageSync(REQUIRED_VIEW_PENDING,remaining));
 else safely(()=>wx.removeStorageSync(REQUIRED_VIEW_PENDING));
}
function retryableRequiredViewError(error){
 const status=Number(error?.statusCode)||0;
 return error?.networkError===true||status===429||status>=500;
}
function requiredConfigCurrent(page,state){
 return page?.__requiredViewConfig===state&&page.__trackingPageVisible===true&&page.data?.contentReady===true&&namedViewRendered(page)&&page.namedViewOpen.generation===state.generation&&state.account===sessionToken();
}
function scheduleRequiredConfigRetry(page,state){
 if(!requiredConfigCurrent(page,state)||state.timer)return;
 state.attempts=(state.attempts||0)+1;
 const delay=Math.min(30000,1000*2**Math.min(state.attempts-1,5));
 state.timer=setTimeout(()=>{state.timer=null;void recoverRequiredViewConfig(page,state);},delay);
 state.timer?.unref?.();
}
async function recoverRequiredViewConfig(page,state){
 if(!requiredConfigCurrent(page,state)||state.busy)return false;
 state.busy=true;
 try{
  const value=await refreshConfig();
  if(!requiredConfigCurrent(page,state))return false;
  if(value?.configError===true){scheduleRequiredConfigRetry(page,state);return false;}
  page.__requiredViewConfig=null;
  if(value?.enabled!==true)return false;
  if(enabledConsent()){
   resolvePageOptions(page,state.options,true);
   getSDK()?.show(page);
   updateReady(page);
   return true;
  }
  return recordRequiredView(page,state.options,state.generation);
 }finally{state.busy=false;}
}
async function sendRequiredView(page,state){
 if(state.complete||state.busy||!canFinishRequiredView(page,state))return false;
 state.busy=true;
 let identifier='';
 try{
  identifier=await state.identifier;
  if(!canFinishRequiredView(page,state))return false;
  if(!state.entry)state.entry=await api.request('/entry','POST',{...state.binding,consent_version:REQUIRED_VIEW_CONSENT,client_instance:identifier},undefined,true);
  if(!canFinishRequiredView(page,state))return false;
  const entry=state.entry;
  if(!entry?.entry_token||!entry.session_id||entry.content_accessible===false||entry.is_preview||entry.is_self_visit||Number(entry.account)!==state.ownerID){
   state.complete=true;clearRequiredViewPending(identifier);return false;
  }
  const event={schema_version:1,sdk_version:'1.0.0',event_id:identifier,event_type:'page_view',occurred_at:state.occurredAt,
   session_id:entry.session_id,page_view_id:identifier,route_key:state.binding.route_key,share_id:entry.share_id||undefined,
   content_id:state.binding.content_id,content_version:state.binding.content_version,app_state:'foreground',page_state:'visible'};
  const result=nonReleaseEnv() ? {results:[{event_id:identifier,status:'accepted'}]}
   : await api.request('/events/batch','POST',{batch_id:identifier,events:[event]},entry.entry_token,true);
  if(!canFinishRequiredView(page,state))return false;
  const status=result?.results?.find(row=>row.event_id===identifier)?.status;
  if(status==='accepted'||status==='duplicate'){state.complete=true;state.attempts=0;clearRequiredViewPending(identifier);return true;}
  if(status==='rejected'){state.complete=true;clearRequiredViewPending(identifier);return false;}
  scheduleRequiredViewRetry(page,state);
  return false;
 }catch(error){
  if(retryableRequiredViewError(error))scheduleRequiredViewRetry(page,state);
  else{state.complete=true;if(identifier)clearRequiredViewPending(identifier);}
  return false;
 }
 finally{state.busy=false;if(state.complete)detachedRequiredViews.delete(state);}
}
function recordRequiredView(page,options={},generation=0){
 const account=sessionToken(),choice=consentChoiceState();
 if(!account||page?.__trackingPageVisible!==true||page.data?.contentReady!==true||!namedViewRendered(page))return false;
 if(enabledConsent()){updateReady(page);return false;}
 const route=String(page.route||'').replace(/^\//,''),content=routes.binding(route,options),profile=safely(()=>wx.getStorageSync('userInfo')||{},{});
 if(route!=='pages/contentreader/contentreader'||!content.id||!content.version)return false;
 const ownerID=profile.token===account?Number(profile.id):0;
 if(!Number.isSafeInteger(ownerID)||ownerID<=0)return false;
 const contentKey=JSON.stringify([route,content.id,content.version,content.collection_id||'',content.collection_version||0,options.item_position??-1,requiredViewTokenDigest(options.st),requiredViewTokenDigest(options.ht)]);
 if(choice.resolved!==true){
  if(config.configError!==true)return false;
  const key=JSON.stringify([account,generation,contentKey]);
  let pending=page.__requiredViewConfig;
  if(pending?.key!==key){
   if(pending?.timer)clearTimeout(pending.timer);
   pending=page.__requiredViewConfig={key,account,generation,options:{...options},busy:false,attempts:0,timer:null};
  }
  void recoverRequiredViewConfig(page,pending);
  return true;
 }
 if(choice.accepted!==false)return false;
 const key=JSON.stringify([account,generation,contentKey]);
 let state=page.__requiredBasicView;
 if(state?.key!==key){
  if(state?.timer)clearTimeout(state.timer);
  const binding={route_key:route,content_id:content.id,content_version:content.version,
   share_token:options.st||undefined,handoff_token:options.st&&options.ht||undefined,
   collection_id:content.collection_id||undefined,collection_version:content.collection_version||undefined};
  // The mounted page owns retries. A second render of the same card by
  // the same account can overlap the first request and is a distinct open.
  const occurredAt=new Date().toISOString();
  const identifier=requiredViewID();
  state=page.__requiredBasicView={key,account,ownerID,generation,binding,identifier,occurredAt,started:mono(),consentRevision,invalidation:entryInvalidation,entry:null,busy:false,complete:false,attempts:0,timer:null};
  identifier.then(value=>{if(requiredViewCurrent(page,state))savePendingRequiredView({identifier:value,occurred_at:occurredAt,owner_id:ownerID,content_key:contentKey});},()=>{});
 }
 void sendRequiredView(page,state);
 return true;
}
module.exports={beginBusinessWechatLogin,ensureDefaultConsent,waitForCollectionEntry,collectionToken:(page,id,version)=>safely(()=>getSDK().collectionToken(page,id,version),''),observation:page=>safely(()=>getSDK().observation(page),null),observe:(page,listener)=>safely(()=>getSDK().observe(page,listener),()=>{}),captureEntryValidity,install,wrapPage,resolvePageOptions,recordRequiredView,getSDK,refreshConfig,setConsent,showConsentChoices:(page)=>showConsentChoices(page,true),prepareShare,confirmPreparedShare,shareDiagnostics:page=>safely(()=>shareDiagnostics(page),null),appendToken:sharePath,splitPath,config:()=>config,consentChoice:consentChoiceState,consented:()=>!!enabledConsent(),emit:(page,type,extra)=>safely(()=>sdk&&sdk.emit(page,type,extra)),block:(page,blocked)=>safely(()=>sdk&&sdk.block(page,blocked))};
export {};
