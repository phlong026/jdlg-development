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
const WECHAT_PERMIT = 'share_tracking_wechat_consent_v1';
const WECHAT_CLOSE_PENDING = 'share_tracking_wechat_close_pending_v1';
const WECHAT_JOURNAL = 'share_tracking_wechat_intents_v2';
// 冷启动首个入口最多等待换取多久：落地页那次访问也要归到微信身份上。
const WECHAT_IDENTITY_WAIT = 1500;
// wx.login 或换取接口可能永不回调，等待必须有上限。
const WECHAT_IDENTITY_LIMIT = 5000;
let sdk, config = { enabled: false }, installed = false, instance = '', timer;
// 静默身份：用户自己发起的登录用 businessLoginPending 标记在途，静默 wx.login 必须让开。
// 冷启动的入口共享一个等待截止时刻：窗口内的入口等剩余时间，窗口外才回落设备标识，
// 既不阻塞每个页面，也不会让一次访问先按设备键落成另一个会话。
let businessLoginPending = 0, silentLogin = null, identityWaitDeadline = 0;
let identityRevision = 0, identitySession, identityCacheAllowed = true, verifiedPermit = '';
let identityChoiceRevision = 0, rememberedAccount = null;
const pendingIdentityCloses = new Map(), withdrawalRequests = new Map(), unsavedWithdrawals = new Set(), remoteRevisions = new Map();
const enablingIdentities = new Map();
let fileJournal;
let consentPage = null, consentRequest = null, consentChoice = null, consentRevision = 0, entryInvalidation = 0, identityRequest = null;
const safely = (fn, fallback) => { try { return fn(); } catch (_) { return fallback; } };
const sessionToken = () => safely(() => String(wx.getStorageSync('token') || ''), '');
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
    queueAccount: () => safely(() => String((wx.getStorageSync('userInfo') || {}).id || ''), ''),
    loadDiagnostics:()=>wx.getStorageSync(STORAGE+'_diagnostics'),saveDiagnostics:value=>wx.setStorageSync(STORAGE+'_diagnostics',value),
    load: () => wx.getStorageSync(STORAGE), save: queue => wx.setStorageSync(STORAGE, queue),
    async entry(body, session, isCurrent = () => true) {
      if (!instance) instance = await anonymousInstance();
      // 设备标识照常上报；未登录时附带服务端签发的微信身份句柄，由服务端决定是否以它代替设备标识。
      if (identityAllowed()) {
        if (!wechatIdentity() && identityRequest) {
          if (!identityWaitDeadline) identityWaitDeadline = Date.now() + WECHAT_IDENTITY_WAIT;
          const remaining = identityWaitDeadline - Date.now();
          if (remaining > 0) await waitAtMost(identityRequest, remaining);
        }
      }
      if (session !== undefined && (session !== sessionToken() || !isCurrent())) return null;
      // Waiting can outlive a switch, consent change or account transition.
      const identity = wechatIdentity();
      return api.request('/entry', 'POST', { ...body, client_instance: instance, anonymous_id: instance,
        ...(identity ? { wechat_identity: identity } : {}) }, undefined, true);
    },
    send: (body, credential) => api.request('/events/batch','POST',body,credential,true)
  });
  return sdk;
}
const WECHAT_IDENTITY_HANDLE = /^wi2\.[A-Za-z0-9_.-]{20,400}$/;
// 落盘与读取共用同一校验：存下来的句柄必须读得回来。
function validIdentityHandle(value) {
  return typeof value === 'string' && WECHAT_IDENTITY_HANDLE.test(value);
}
function invalidateWechatIdentity() {
  identityRevision++;
  verifiedPermit = '';
  identityCacheAllowed = false;
  safely(() => wx.removeStorageSync(WECHAT_IDENTITY));
}
const identityOwner = () => safely(() => Number(wx.getStorageSync('userInfo')?.id || 0), 0);
const legacyWechatPermit = () => safely(() => wx.getStorageSync(WECHAT_PERMIT), null);
const legacyWechatClose = () => safely(() => wx.getStorageSync(WECHAT_CLOSE_PENDING), { storageUnavailable: true });
function identityJournalFile() {
  const folder = wx.env?.USER_DATA_PATH;
  const fs = folder && safely(() => wx.getFileSystemManager?.(), null);
  if (!fs?.accessSync || !fs.readFileSync || !fs.writeFileSync) return null;
  return { fs, path: folder + '/' + WECHAT_JOURNAL + '.json' };
}
function fileIdentityJournal() {
  if (fileJournal) return fileJournal;
  const file = identityJournalFile();
  if (!file) return {};
  try {
    file.fs.accessSync(file.path);
  } catch (err) {
    const missing = /ENOENT|no such file|not exist|doesn't exist|not found|不存在/i.test(String(err?.errMsg || err));
    return fileJournal = missing ? {} : { storageUnavailable: true };
  }
  const stored = safely(() => JSON.parse(file.fs.readFileSync(file.path, 'utf8')), null);
  fileJournal = stored?.records && Number.isSafeInteger(stored.sequence) ? stored : { storageUnavailable: true };
  return fileJournal;
}
function identityJournal() {
  const stored = safely(() => wx.getStorageSync(WECHAT_JOURNAL) || {}, { storageUnavailable: true });
  const backup = fileIdentityJournal();
  if (stored.storageUnavailable || backup.storageUnavailable) return { ...stored, ...backup, storageUnavailable: true };
  return (backup.sequence || 0) > (stored.sequence || 0) ? backup : stored;
}

function updateIdentityJournal(account, update, selectAccount = false) {
  const journal = identityJournal();
  if (journal.storageUnavailable) return false;
  const next = { sequence: (journal.sequence || 0) + 1, account: selectAccount ? account : journal.account,
    records: { ...journal.records, [account]: { ...journal.records?.[account], ...update } } };
  if (safely(() => { wx.setStorageSync(WECHAT_JOURNAL, next); return true; }, false)) return true;
  const file = identityJournalFile();
  if (!file) return false;
  return safely(() => {
    file.fs.writeFileSync(file.path, JSON.stringify(next), 'utf8');
    fileJournal = next;
    return true;
  }, false);
}
function identityAccount() {
  if (sessionToken()) return identityOwner();
  return rememberedAccount ?? identityJournal().account ?? legacyWechatPermit()?.account ??
    legacyWechatPermit()?.withdrawal?.account ?? legacyWechatClose()?.account ?? 0;
}
function observeIdentitySession() {
  const token = safely(() => String(wx.getStorageSync('token') || ''), null);
  const account = token ? identityOwner() : null;
  if ((token !== identitySession && (token !== '' || identitySession !== undefined)) || (account !== null && account !== rememberedAccount)) {
    invalidateWechatIdentity();
  }
  identitySession = token;
  if (account !== null && account !== rememberedAccount) {
    rememberedAccount = account;
    const journal = identityJournal();
    if ((journal.records || legacyWechatPermit()) && journal.account !== account) updateIdentityJournal(account, {}, true);
  }
  return token;
}
function storedWechatPermit(account = identityAccount()) {
  const record = identityJournal().records?.[account];
  if (record && Object.prototype.hasOwnProperty.call(record, 'grant')) return record.grant;
  const legacy = legacyWechatPermit();
  return legacy?.account === account ? legacy : null;
}
function sameWithdrawal(left, right) {
  return !!left?.id && left.id === right?.id && left.at === right.at &&
    left.permit === right.permit && left.operation === right.operation && left.revision === right.revision;
}
function identityClose(account = identityAccount()) {
  const journal = identityJournal(), primary = legacyWechatClose();
  const record = journal.records?.[account];
  const candidates = [pendingIdentityCloses.get(account), record?.pending, primary, legacyWechatPermit()?.withdrawal];
  let newest = null;
  for (const candidate of candidates) {
    if (candidate?.account !== account || !candidate.id || (record?.appliedAt || 0) >= (candidate.at || 1)) continue;
    if (!newest || (newest.at || 0) < (candidate.at || 0)) newest = candidate;
  }
  return newest || (journal.storageUnavailable || primary?.storageUnavailable ? { storageUnavailable: true } : null);
}
function persistIdentityWithdrawal(pending) {
  pendingIdentityCloses.set(pending.account, pending);
  // This per-account journal is independent of the legacy permit and queue.
  const saved = updateIdentityJournal(pending.account, { pending }) ||
    safely(() => {
      const existing = legacyWechatClose();
      if (existing?.id && existing.account !== pending.account) return false;
      wx.setStorageSync(WECHAT_CLOSE_PENDING, pending);
      return true;
    }, false) ||
    safely(() => {
      const existing = legacyWechatPermit();
      if ((existing?.account || existing?.withdrawal?.account || pending.account) !== pending.account) return false;
      wx.setStorageSync(WECHAT_PERMIT, { withdrawal: pending });
      return true;
    }, false);
  if (saved) unsavedWithdrawals.delete(pending.account);
  else unsavedWithdrawals.add(pending.account);
  return saved;
}
function sameIdentityTerms(left, right) {
  return !!left?.version && left.version === right?.version && left.purpose === right.purpose && left.scope === right.scope;
}
function identityPermit() {
  if (identityClose()) return null;
  // Legacy single-slot permits are retained only as withdrawal credentials.
  const saved = identityJournal().records?.[identityAccount()]?.grant;
  return saved?.permit && sameIdentityTerms(saved.terms, config.identity_terms) ? saved : null;
}
function finishIdentityWithdrawal(pending) {
  const account = pending.account;
  if (!sameWithdrawal(pending, identityClose(account))) return false;
  const saved = updateIdentityJournal(account, { pending: null, grant: null, appliedAt: pending.at || 1 });
  const record = identityJournal().records?.[account];
  if (!saved && (record?.pending || record?.grant)) return false;
  const remove = key => saved ? safely(() => wx.removeStorageSync(key)) : wx.removeStorageSync(key);
  const legacy = legacyWechatPermit();
  // Retire the permit before removing its legacy retry record.
  if (legacy?.account === account || legacy?.withdrawal?.account === account) remove(WECHAT_PERMIT);
  if (legacyWechatClose()?.account === account) remove(WECHAT_CLOSE_PENDING);
  pendingIdentityCloses.delete(account);
  unsavedWithdrawals.delete(account);
  return true;
}
function replayIdentityWithdrawal(account = identityAccount(), force = false) {
  const existing = withdrawalRequests.get(account);
  if (existing) return existing;
  const pending = identityClose(account);
  if (!pending) return Promise.resolve(true);
  if (!pending.id || (!force && pending.preparing && enablingIdentities.get(account)?.operation === pending.operation)) return Promise.resolve(false);
  if (unsavedWithdrawals.has(account)) persistIdentityWithdrawal(pending);
  const token = sessionToken();
  const sameAccount = () => !!token && token === sessionToken() && identityOwner() === account;
  if (!pending.permit && !sameAccount()) return Promise.resolve(false);
  const request = Promise.resolve().then(async () => {
    if (pending.permit) {
      const state = await api.request('/identity-consent/withdraw', 'POST', { permit: pending.permit, client_instance: pending.client });
      if (pending.operation && (state?.operation_id !== pending.operation || state.status !== 'withdrawn')) return false;
      const legacyFields = pending.permit.split('.');
      const revision = pending.revision ?? (legacyFields.length === 5 && legacyFields[0] === 'wg1' ? legacyFields[2] : undefined);
      if (revision !== undefined && (state?.revision !== revision || state.status !== 'withdrawn')) return false;
    } else {
      if (!sameAccount()) return false;
      const current = pending.revision === undefined ? await api.request('/identity-consent', 'GET', {}, undefined, true) : null;
      if (!sameAccount() || !sameWithdrawal(pending, identityClose(account))) return false;
      const revision = pending.revision ?? String(current?.revision || '');
      const state = await api.request('/identity-consent', 'POST', { enabled: false, close_revision: revision }, undefined, true);
      if (state?.target_revision !== revision) return false;
    }
    return finishIdentityWithdrawal(pending);
  }).catch(() => false);
  withdrawalRequests.set(account, request);
  void request.then(() => {
    withdrawalRequests.delete(account);
    const latest = identityClose(account);
    if (latest?.id && !sameWithdrawal(pending, latest)) void replayIdentityWithdrawal(account);
  });
  return request;
}
function replayIdentityWithdrawals() {
  const accounts = new Set([
    ...pendingIdentityCloses.keys(),
    ...Object.keys(identityJournal().records || {}).map(Number),
    legacyWechatClose()?.account, legacyWechatPermit()?.withdrawal?.account,
  ]);
  for (const account of accounts) if (account && identityClose(account)) void replayIdentityWithdrawal(account);
}
function withdrawWechatIdentity(inFlight = null) {
  identityChoiceRevision++;
  invalidateWechatIdentity();
  const account = inFlight?.account || identityAccount();
  if (!account) return Promise.resolve(false);
  const previous = identityClose(account);
  if (previous?.id && !previous.preparing) return replayIdentityWithdrawal(account, true);
  const grant = storedWechatPermit(account);
  if (!previous?.id && !grant?.permit && (!sessionToken() || identityOwner() !== account)) return Promise.resolve(false);
  const at = Math.max(Date.now(), (previous?.at || 0) + 1, (identityJournal().records?.[account]?.appliedAt || 0) + 1);
  const pending = previous?.id ? { ...previous, at, preparing: false } : { id: id(), at, account,
    permit: grant?.recovery || grant?.permit, client: grant?.client,
    operation: grant?.operation, revision: grant?.revision ?? (!grant?.permit ? remoteRevisions.get(account) : undefined) };
  persistIdentityWithdrawal(pending);
  return replayIdentityWithdrawal(account, true);
}
async function getWechatIdentityState() {
  const token = sessionToken(), owner = identityAccount();
  const canEnable = config.wechat_identity === true && !!enabledConsent() && !!token && !!owner;
  const blocked = () => ({ canEnable: false, active: false, local: false, pending: !!identityClose(owner), withdrawalSaved: !unsavedWithdrawals.has(owner) });
  if (identityClose(owner)) return blocked();
  const grant = identityPermit();
  try {
    const state = token
      ? await api.request('/identity-consent', 'GET', {}, undefined, true)
      : grant && await api.request('/identity-consent/check', 'POST', { permit: grant.permit, client_instance: grant.client });
    if (token !== sessionToken() || owner !== identityAccount() || identityClose(owner)) return blocked();
    if (token && typeof state?.revision === 'string') remoteRevisions.set(owner, state.revision);
    const active = state?.active === true;
    const canWithdraw = state?.granted === true || (!token && !!storedWechatPermit(owner)?.permit);
    return { canEnable, active: active || canWithdraw, local: active && !!grant, pending: false };
  } catch (_) {
    if (token !== sessionToken() || owner !== identityAccount() || identityClose(owner)) return blocked();
    return { canEnable, active: !!storedWechatPermit(owner)?.permit, local: false, pending: false };
  }
}
async function authorizeWechatIdentity() {
  const token = sessionToken(), account = identityOwner(), terms = config.identity_terms;
  if (!token || !account || !config.wechat_identity || !terms?.version || !enabledConsent() || identityClose(account) || enablingIdentities.has(account)) return false;
  const revision = ++identityChoiceRevision;
  const current = () => revision === identityChoiceRevision && token === sessionToken() && account === identityOwner() &&
    config.wechat_identity === true && !!enabledConsent() && sameIdentityTerms(terms, config.identity_terms);
  let issued;
  try {
    const state = await api.request('/identity-consent', 'GET', {}, undefined, true);
    if (!current() || identityClose(account)) return false;
    const confirmed = await new Promise(resolve => wx.showModal({
      title: '授权跨设备访问关联',
      content: '授权后，此安装可在你未登录时用微信凭据关联同一微信账号在已授权设备的公开内容访问。你成功微信登录后，这些访问可归入账号，用于访问分析。你可随时撤回。',
      confirmText: '同意授权', cancelText: '暂不开启', success: result => resolve(result.confirm === true), fail: () => resolve(false),
    }));
    if (!confirmed || !current() || identityClose(account)) return false;
    if (!instance) instance = await anonymousInstance();
    if (!current() || identityClose(account)) return false;
    const prepared = await api.request('/identity-consent/prepare', 'POST', { client_instance: instance }, undefined, true);
    if (!current() || identityClose(account) || !prepared?.recovery || !prepared.operation_id || prepared.revision !== state.revision) return false;
    issued = { id: id(), at: Math.max(Date.now(), (identityJournal().records?.[account]?.appliedAt || 0) + 1),
      account, client: instance, permit: prepared.recovery, operation: prepared.operation_id, preparing: true };
    // Record a compensatable operation before granting it on the server.
    if (!updateIdentityJournal(account, { pending: issued }, true)) return false;
    enablingIdentities.set(account, issued);
    const saved = await api.request('/identity-consent', 'POST', { enabled: true, terms,
      revision: prepared.revision, client_instance: instance, recovery: prepared.recovery }, undefined, true);
    if (!current() || !sameWithdrawal(issued, identityClose(account)) || !saved?.permit ||
        saved.operation_id !== issued.operation || !saved.revision || !sameIdentityTerms(saved.terms, terms)) return false;
    if (!updateIdentityJournal(account, { pending: null, appliedAt: issued.at,
      grant: { permit: saved.permit, recovery: prepared.recovery, operation: issued.operation, revision: saved.revision, terms, client: instance, account } }, true)) return false;
    return true;
  } catch (_) { return false; }
  finally {
    if (issued && enablingIdentities.get(account) === issued) {
      enablingIdentities.delete(account);
      if (identityClose(account)?.operation === issued.operation) void replayIdentityWithdrawal(account);
    }
  }
}
function completeBusinessWechatLogin(proof, token) {
  if (!proof || !token || token !== sessionToken() || !enabledConsent() || identityClose()) return;
  // Only run after the login response has arrived and its token was saved.
  void api.request('/identity-claim', 'POST', { proof }, undefined, true).catch(() => {});
}
function identityAllowed() {
  const token = observeIdentitySession();
  return token === '' && !businessLoginPending && configSequence === appliedConfigSequence &&
    config.enabled === true && config.wechat_identity === true && !!enabledConsent() && !!identityPermit() &&
    safely(() => wx.getLaunchOptionsSync?.()?.scene, -1) !== 1154;
}
function wechatIdentity() {
  if (!identityAllowed() || !identityCacheAllowed) return '';
  if (verifiedPermit !== identityPermit()?.permit) return '';
  const saved = safely(() => wx.getStorageSync(WECHAT_IDENTITY), null);
  return saved && saved.client === instance && validIdentityHandle(saved.identity) &&
    saved.consent === enabledConsent() && saved.notice === config.privacy_notice &&
    saved.choiceAt === currentConsentChoice()?.at && saved.permit === verifiedPermit &&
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
// 只在此安装已主动授权且服务端仍认可时静默换码。
// 换取 code 会刷新微信登录态，所以已登录、朋友圈单页模式、以及用户在此期间自己登录时都不进行。
function acquireWechatIdentity() {
  if (!identityAllowed() || !silentLogin) return Promise.resolve('');
  if (identityRequest) return identityRequest;
  const revision = identityRevision, choiceRevision = consentRevision, grant = identityPermit();
  const current = () => identityAllowed() && revision === identityRevision && choiceRevision === consentRevision && identityPermit()?.permit === grant.permit;
  const request = (async () => {
    if (!instance) instance = await anonymousInstance().catch(() => '');
    if (!instance || grant.client !== instance || !current()) return '';
    let status;
    try { status = await api.request('/identity-consent/check', 'POST', { permit: grant.permit, client_instance: instance }); }
    catch (_) { return ''; }
    if (!current() || status?.active !== true) return '';
    verifiedPermit = grant.permit;
    // 句柄绑定安装标识，所以先取到标识再判断已存的句柄是否仍然可用。
    const stored = wechatIdentity();
    if (stored) return stored;
    const code = await silentLogin();
    if (!code || !current()) return '';
    let value = null;
    try { value = await api.request('/identity', 'POST', { code, client_instance: instance, consent_version: enabledConsent(), permit: grant.permit }, undefined, true); }
    catch (_) { return ''; }
    if (!validIdentityHandle(value?.identity) || !current()) return '';
    try {
      wx.setStorageSync(WECHAT_IDENTITY, { identity: value.identity, client: instance,
        consent: enabledConsent(), notice: config.privacy_notice, choiceAt: currentConsentChoice()?.at, permit: grant.permit,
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
  const pendingAt = Date.parse(pending.at || '');
  if (current?.explicit === true && current.accepted === true && current.source === 'user' &&
      Number.isFinite(pendingAt) && Date.parse(current.at || '') > pendingAt) {
    safely(() => wx.removeStorageSync(CONSENT_CLOSE_PENDING)); return;
  }
  consentRevision++;
  entryInvalidation++;
  closeIdentityForAnalyticsOptOut();
  const closedAt = Math.max(Number.isFinite(pendingAt) ? pendingAt : Date.now(), current?.accepted === false ? Date.parse(current.at || '') || 0 : 0);
  const record = { version: String(pending.version || config.consent_version || ''), notice: String(pending.notice || config.privacy_notice || ''), accepted: false, explicit: true, source: 'user', at: new Date(closedAt).toISOString() };
  consentChoice = record;
  try {
    wx.setStorageSync(CONSENT_CHOICE, record);
    consentChoice = record;
    try { wx.removeStorageSync(CONSENT); } catch (_) { /* 次要标记失败不阻断 */ }
    safely(() => wx.removeStorageSync(CONSENT_CLOSE_PENDING));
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
let configSequence=0, appliedConfigSequence=0;
function refreshConfig() {
  // 请求序号：迟到的旧响应不得覆盖较新的配置，否则旧 enabled=true 会把已停用重新打开。
  const sequence=(configSequence+=1);
  return api.request('/config').then(value => {
    if(sequence<appliedConfigSequence)return config;
    appliedConfigSequence=sequence;
    if (value?.enabled !== true || value?.wechat_identity !== true ||
        (config.wechat_identity === true && (config.consent_version !== value.consent_version || config.privacy_notice !== value.privacy_notice))) invalidateWechatIdentity();
    config = value || {enabled:false}; if(config.enabled!==true)entryInvalidation++;
    // D6：上次关闭写失败的重放必须先于默认开启，否则会先被默认开启覆盖。
    if (config.enabled === true) replayPendingClose();
    const s=getSDK(); if (s) s.configure(config.enabled===true, enabledConsent(), {awaitConsent:true});
    // 访问分析默认开启（T7.1）：只在「从未明确选择」时静默记录；不做每次启动强制开启。
    if (config.enabled === true) ensureDefaultConsent();
    if (config.wechat_identity === true && !enabledConsent()) invalidateWechatIdentity();
    replayIdentityWithdrawals();
    return config;
  }).catch(() => {
    if(sequence<appliedConfigSequence)return config;
    appliedConfigSequence=sequence;
    invalidateWechatIdentity();
    config={enabled:false,configError:true}; if (sdk) sdk.suspend(); return config;
  });
}
function closeIdentityForAnalyticsOptOut() {
  identityChoiceRevision++;
  invalidateWechatIdentity();
  const account = identityAccount();
  const saved = storedWechatPermit(account);
  for (const attempt of enablingIdentities.values()) void withdrawWechatIdentity(attempt);
  if (!enablingIdentities.has(account) && (saved?.permit || identityClose(account)?.id)) void withdrawWechatIdentity();
}
function setConsent(accepted, source) {
  accepted=accepted===true;
  if (accepted && (config.enabled!==true || !config.consent_version || !config.privacy_notice)) return false;
  consentRevision++; if(accepted!==true)entryInvalidation++;
  if (!accepted) closeIdentityForAnalyticsOptOut();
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
// A versioned, optional choice on every collectable public route. Page business
// lifecycle callbacks never await this promise; declining leaves reading/sharing intact.
function consentPublicPage(page) {
  const policy=routes.policy(page&&page.route);
  return policy.collect && !(policy.excludeSelf&&page.data&&page.data.isSelfHomepage);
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
  if(!manual && !consentPublicPage(page)) return Promise.resolve(false);
  if(consentRequest) return consentRequest;
  const request=refreshConfig().then(value=>{
    const target=manual?page:consentPage;
    // manual 由"我的"页主动触发，页面本身不是采集页，跳过采集页可见性校验。
    if(!target || (!manual&&(target.__trackingConsentVisible!==true||!consentPublicPage(target))))return false;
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
        ? (choiceState.accepted ? '\n\n当前状态：已开启。关闭后不再记录浏览数据，不影响阅读、分享或其他功能。' : '\n\n当前状态：已关闭（你已选择关闭）。开启后将恢复记录，可随时关闭，不影响任何功能。')
        : '\n\n当前状态：未设置（默认开启尚未生效）。可在此手动开启或保持关闭，不影响阅读、分享或其他功能。';
      try { wx.showModal({title:'访问分析说明',
        content:notice+'\n\n登录后，已获访问权限的管理人员可见账号昵称、头像及访问记录；不公开手机号或输入正文。跨设备访问关联需要在隐私政策页另行授权。我们默认记录访问与分享数据用于改进服务，可随时关闭。打开设计师分享的笔记或方案时，仍会登记你的账号和查看时间。'+statusCopy,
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
          if((!manual&&(target.__trackingConsentVisible!==true||!consentPublicPage(target))) || revision!==consentRevision || version!==config.consent_version || notice!==config.privacy_notice || config.enabled!==true){syncConsentPageState(target);resolve(false);return;}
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
function appendToken(value, token) {
  // Preserve business query byte-for-byte. Only replace this SDK's own tracking parameter.
  const original=String(value||''),question=original.indexOf('?');
  const path=question<0?original:original.slice(0,question);
  const query=question<0?'':original.slice(question+1).split('&').filter(part=>{
    if(!part)return false;
    try {const key=decodeURIComponent(part.split('=')[0]);return key!=='st'&&key!=='ht';}catch(_){return true;}
  }).join('&');
  const cleaned=path+(query?'?'+query:'');
  return cleaned+(cleaned.includes('?')?'&':'?')+'st='+encodeURIComponent(token);
}
async function prepareShare(page, original, channel, cacheKey, emitIntent = true, isCurrent = () => true) {
  const s=getSDK();
  if(s)s.observation(page);
  const state=s && s.get(page);
  const accountAtStart=safely(()=>String(wx.getStorageSync('token')||''),'');
  const validityAtStart=entryInvalidation;
  if (!s || !s.diagnostics().enabled) return original;
  const sourceRoute=state ? state.route : String(page.route||'').replace(/^\//,'');
  const target=splitPath(channel==='timeline'?'/'+sourceRoute+'?'+(original.query||''):original.path,sourceRoute);
  if (!routes.policy(target.route).collect) return original;
  const content=routes.binding(target.route,target.query);
  let context=state && state.context;
  try {
    if(!context){if(!instance)instance=await anonymousInstance();context=await api.request('/entry','POST',{route_key:target.route,content_id:content.id,content_version:content.version,client_instance:instance,anonymous_id:instance,consent_version:enabledConsent()},undefined,true);}
    if(!context.entry_token)return original;
    let version=content.version || (state && state.route===target.route && state.content.id===content.id ? context.content_version : 0);
    if(content.id && !version){const targetEntry=await api.request('/entry','POST',{route_key:target.route,content_id:content.id,client_instance:instance,anonymous_id:instance,consent_version:enabledConsent()},undefined,true);version=targetEntry.content_version;}
    const share=await api.request('/shares','POST',{route_key:target.route,content_id:content.id,content_version:version,
      parent_share_id:context.share_id || undefined,channel,prepared:emitIntent===false,idempotency_key:id()},context.entry_token,true);
    if (!isCurrent() || !share.share_token || validityAtStart!==entryInvalidation || accountAtStart!==safely(()=>String(wx.getStorageSync('token')||''),'') || !s.diagnostics().enabled || (state && (s.get(page)!==state || state.context!==context))) return original;
    const cacheState=state || (page.__trackingShareState=page.__trackingShareState||{shareCache:{}});
    if(cacheKey) { cacheState.shareIds=cacheState.shareIds||{}; cacheState.shareIds[cacheKey]={id:share.share_id,context,route:state?state.route:target.route,content:state?state.content:content,expires:share.expires_at ? Date.parse(share.expires_at):Date.now()+300000,account:accountAtStart,validity:validityAtStart,view:state&&state.view}; }
    if(emitIntent)s.shareIntent(context,state?state.route:target.route,state?state.content:content,share.share_id,channel);
    return channel==='timeline' ? { ...original,query:appendToken('?'+(original.query||''),share.share_token).replace(/^\?/,'') } : {...original,path:appendToken(original.path||'/'+state.route,share.share_token)};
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
    if (!s || !s.diagnostics().enabled) return false;
    s.observation(page);
    const state = s.get(page), meta = state && state.shareIds && state.shareIds[key];
    if (!meta || meta.context !== state.context || meta.view !== state.view || meta.expires <= Date.now() ||
        meta.account !== String(wx.getStorageSync('token') || '') || meta.validity !== entryInvalidation) return false;
    if (!meta.intentConfirmed) {
      s.shareIntent(meta.context, meta.route, meta.content, meta.id, channel);
      meta.intentConfirmed = true;
    }
    return true;
  }, false);
}
// A timeline callback must return synchronously. Prepare at page readiness,
// never by pretending its return value can await a network request.
function timelineCacheKey(original) { return JSON.stringify(original); }
function cachedTimeline(state,key) {
  const value=state&&state.shareCache&&state.shareCache[key],meta=state&&state.shareIds&&state.shareIds[key];
  return value&&meta&&meta.expires>Date.now()&&meta.context===state.context&&meta.view===state.view&&
    meta.account===safely(()=>String(wx.getStorageSync('token')||''),'')&&meta.validity===entryInvalidation ? value:null;
}
function preheatTimelineShare(page, original) {
  const s=getSDK();
  // Observe current identity before reusing a credential, even if login changed
  // storage between SDK heartbeats. Core boundaries are safe under observers.
  if(s)s.observation(page);
  const state=s&&s.get(page);
  if(!s||!s.diagnostics().enabled||!state||page.__trackingConsentVisible===false||!original||typeof original!=='object'||!Object.keys(original).length)return Promise.resolve(null);
  const key=timelineCacheKey(original),account=safely(()=>String(wx.getStorageSync('token')||''),''),validity=entryInvalidation;
  const binding=JSON.stringify(state.content),cached=cachedTimeline(state,key);
  state.timelineKey=key;
  if(cached)return Promise.resolve(cached);
  state.sharePending=state.sharePending||{};
  const pending=state.sharePending[key];
  if(pending&&pending.account===account&&pending.validity===validity&&pending.binding===binding)return pending.promise;
  const work={account,validity,binding,promise:null};
  state.timelineStatus='pending';
  let resolveWork;
  work.promise=new Promise(resolve=>{resolveWork=resolve;});
  // observe() invokes its listener synchronously; publish the in-flight work
  // before subscribing so nested lifecycle observations reuse this request.
  state.sharePending[key]=work;
  {
    let finished=false,started=false,stop=()=>{};
    const finish=(value,reason)=>{
      if(finished)return;finished=true;clearTimeout(timeout);stop();
      const current=state.sharePending[key]===work;
      if(current)delete state.sharePending[key];
      if(current&&s.get(page)===state&&state.timelineKey===key){
        state.timelineStatus=value?'ready':'fallback';
        if(value)state.shareFailure=null;
        else if(reason)state.shareFailure={stage:'timeline_prepare',statusCode:0,code:reason};
      }
      resolveWork(value);
    };
    work.cancel=()=>finish(null,'context_changed');
    // A failed or slow analytics service must leave ordinary sharing available.
    const timeout=setTimeout(()=>finish(null,'prepare_timeout'),1800);
    const run=()=>{
      if(state.sharePending[key]!==work||s.get(page)!==state||state.timelineKey!==key||validity!==entryInvalidation||account!==safely(()=>String(wx.getStorageSync('token')||''),'')||binding!==JSON.stringify(state.content)||page.__trackingConsentVisible===false){finish(null,'context_changed');return;}
      if(started||!state.entryReady||!state.context||!state.ready||!state.view||state.start==null)return;
      started=true;stop();
      const context=state.context,view=state.view;
      if(state.shareIds)delete state.shareIds[key];
      prepareShare(page,original,'timeline',key,false,()=>state.sharePending[key]===work&&state.timelineKey===key&&state.context===context&&state.view===view).then(value=>{
        if(state.sharePending[key]===work&&s.get(page)===state&&state.timelineKey===key&&state.context===context&&state.view===view){
          state.shareCache[key]=value;
          if(cachedTimeline(state,key)){finish(value);return;}
          delete state.shareCache[key];finish(null,state.shareFailure?null:'context_changed');
        }else finish(null,state.shareFailure?null:'context_changed');
      },()=>finish(null,'unavailable'));
    };
    stop=s.observe(page,run);
    if(started||finished)stop();
  }
  return work.promise;
}
function updateReady(page) {
  const s=getSDK(); if (!s || !s.get(page)) return;
  s.ready(page,routes.ready(page.route,page.data||{},page.__trackingRendered),routes.binding(page.route,page.__trackingOptions||{}));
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
  return String(route||'').replace(/^\//,'')==='pages/contentreader/contentreader'&&String(options&&options.management_preview||'')==='1';
}
function showTimelineShareMenu(page, hasCustomTimelineShare) {
  if(page.__trackingManagementPreview===true || page.data?.videoSharePreparing===true){
    if(typeof wx.hideShareMenu==='function')wx.hideShareMenu({menus:['shareAppMessage','shareTimeline']});
    return;
  }
  const launch=safely(()=>typeof wx.getLaunchOptionsSync==='function'?wx.getLaunchOptionsSync():null,null);
  if(launch&&launch.scene===1154)return;
  const contentBlocked=page.data&&Object.prototype.hasOwnProperty.call(page.data,'contentReady')&&page.data.contentReady!==true;
  const route=String(page.route||'').replace(/^\//,'');
  if(contentBlocked||(!routes.policy(route).collect&&!hasCustomTimelineShare)){
    if(typeof wx.hideShareMenu==='function')wx.hideShareMenu({menus:contentBlocked?['shareAppMessage','shareTimeline']:['shareTimeline']});
    return;
  }
  const state=sdk&&sdk.get(page);
  const timelineBlocked=page.data?.timelineShareReady===false
    || Boolean(sdk&&sdk.diagnostics().enabled&&state&&state.timelineStatus==='pending');
  const menus=timelineBlocked?['shareAppMessage']:['shareAppMessage','shareTimeline'];
  if(typeof wx.showShareMenu==='function')wx.showShareMenu({menus,fail(error){console.warn('分享菜单开启失败',page.route,error);}});
  if(timelineBlocked&&typeof wx.hideShareMenu==='function')wx.hideShareMenu({menus:['shareTimeline']});
}
function wrapPage(definition) {
  const result={...definition};
  const hasCustomAppShare=typeof definition.onShareAppMessage==='function';
  const hasCustomTimelineShare=typeof definition.onShareTimeline==='function';
  const invoke=(name,page,args)=>typeof definition[name]==='function'?definition[name].apply(page,args):undefined;
  const defaultTimeline=page=>{
    const route=String(page.route||'').replace(/^\//,'');
    return routes.policy(route).collect?{title:DEFAULT_SHARE_TITLE,query:publicShareQuery(page)}:{};
  };
  const clearTimelineTimer=page=>{clearTimeout(page.__trackingTimelineTimer);page.__trackingTimelineTimer=null;};
  const cancelTimeline=page=>{
    clearTimelineTimer(page);
    const state=sdk&&sdk.get(page);
    if(state&&state.sharePending)Object.values(state.sharePending).forEach(work=>{if(work.cancel)work.cancel();});
  };
  const warmTimeline=page=>{
    const s=getSDK(),state=s&&s.get(page);
    clearTimelineTimer(page);
    if(!state||!state.ready||page.__trackingConsentVisible!==true||!s.diagnostics().enabled)return;
    // Existing custom callbacks may have side effects. Only pure payload
    // getters and the SDK's own default can run before the share gesture.
    const original=typeof definition.getTimelineSharePayload==='function'
      ? timelineShareValue(invoke('getTimelineSharePayload',page,[]))
      : !hasCustomTimelineShare?defaultTimeline(page):null;
    if(!original||!Object.keys(original).length)return;
    const key=timelineCacheKey(original);
    preheatTimelineShare(page,original).then(value=>{
      if(page.__trackingConsentVisible!==true||s.get(page)!==state||state.timelineKey!==key)return;
      showTimelineShareMenu(page,hasCustomTimelineShare);
      const meta=state.shareIds&&state.shareIds[key];
      if(!value||!cachedTimeline(state,key)||!meta)return;
      // Renew before expiry while the page stays open. A native timeline
      // callback cannot wait for a replacement token after it has expired.
      clearTimelineTimer(page);
      const remaining=meta.expires-Date.now(),renewalAt=meta.expires-Math.min(1000,remaining/10);
      // Share tokens can last 30 days, beyond common 32-bit native timer limits.
      // A bounded check reuses the token until renewal is actually due.
      page.__trackingTimelineTimer=setTimeout(()=>{
        if(page.__trackingConsentVisible!==true||s.get(page)!==state||state.timelineKey!==key)return;
        if(state.shareIds[key]===meta&&Date.now()>=renewalAt){delete state.shareCache[key];delete state.shareIds[key];}
        warmTimeline(page);
      },Math.max(1,Math.min(24*60*60*1000,renewalAt-Date.now())));
      // Node contract harnesses may omit native page destruction. WeChat uses
      // numeric timer handles; a host timer must not keep a finished run alive.
      if(page.__trackingTimelineTimer&&typeof page.__trackingTimelineTimer.unref==='function')page.__trackingTimelineTimer.unref();
    });
    showTimelineShareMenu(page,hasCustomTimelineShare);
  };
  result.onLoad=function(options) {
    safely(() => {
      this.__trackingOptions=options||{};
      const route=String(this.route||'').replace(/^\//,'');
      this.__trackingPlainShare=plainShareMode(route,options);
      this.__trackingManagementPreview=managementPreviewMode(route,options);
      if (routes.policy(route).collect&&!this.__trackingPlainShare&&!this.__trackingManagementPreview) {
        const s=getSDK(); if (s) {
          s.register(this,route,routes.binding(route,options||{}),(options||{}).st,(options||{}).ht);
          this.__trackingTimelineStop=s.observe(this,()=>{if(this.__trackingConsentVisible===true){safely(()=>warmTimeline(this));showTimelineShareMenu(this,hasCustomTimelineShare);}});
        }
      } else if (!hasCustomTimelineShare&&!this.__trackingManagementPreview) return;
      const original=this.setData;
      if(typeof original!=='function')return;
      this.setData=function(data,callback) {
        return original.call(this,data,()=>{ safely(()=>{
          // Sharing readiness must work even when analytics is unavailable.
          updateReady(this);
          warmTimeline(this);
          if(this.__trackingConsentVisible===true && ('contentReady' in data || 'timelineShareReady' in data)) {
            showTimelineShareMenu(this,hasCustomTimelineShare);
          }
        }); if(callback)callback.call(this); });
      };
    });
    return invoke('onLoad',this,arguments);
  };
  result.onReady=function() { const output=invoke('onReady',this,arguments); safely(()=>{this.__trackingRendered=true; updateReady(this);warmTimeline(this);if(this.__trackingConsentVisible===true)showTimelineShareMenu(this,hasCustomTimelineShare);}); return output; };
  result.onShow=function() { const output=invoke('onShow',this,arguments); safely(()=>{consentPageVisible(this,!this.__trackingManagementPreview);const s=getSDK();if(s&&this.__trackingManagementPreview!==true)s.show(this);updateReady(this);warmTimeline(this);showTimelineShareMenu(this,hasCustomTimelineShare);}); return output; };
  result.onHide=function() { safely(()=>{consentPageVisible(this,false);cancelTimeline(this);if(sdk)sdk.hide(this,false);}); return invoke('onHide',this,arguments); };
  result.onUnload=function() { safely(()=>{consentPageVisible(this,false);cancelTimeline(this);if(this.__trackingTimelineStop)this.__trackingTimelineStop();if(sdk)sdk.hide(this,true);}); return invoke('onUnload',this,arguments); };
  result.onShareAppMessage=function() {
    const route=String(this.route||'').replace(/^\//,'');
    const query=publicShareQuery(this);
    const original=hasCustomAppShare?invoke('onShareAppMessage',this,arguments):{
      title:DEFAULT_SHARE_TITLE,path:routes.policy(route).collect?'/'+route+(query?'?'+query:''):'/pages/index/index'
    };
    if (!original || typeof original!=='object' || this.__trackingPlainShare || !sdk || !sdk.diagnostics().enabled) return original;
    // Original callback executes once. Preserve original synchronous fallback, title/image and original promise semantics.
    return {...original,promise:Promise.resolve(original.promise || {}).then(value=>new Promise(resolve=>{
      const fallback={...original,...value}; const timeout=setTimeout(()=>resolve(fallback),1800);
      prepareShare(this,fallback,'app_message').then(result=>{clearTimeout(timeout);resolve(result);},()=>{clearTimeout(timeout);resolve(fallback);});
    })).catch(()=>original)};
  };
  result.onShareTimeline=function() {
    const original=hasCustomTimelineShare?timelineShareValue(invoke('onShareTimeline',this,arguments)):defaultTimeline(this);
    if(!original||this.__trackingPlainShare||!sdk||!sdk.diagnostics().enabled)return original;
    const state=sdk.get(this),key=timelineCacheKey(original),cached=cachedTimeline(state,key);
    if(cached){const meta=state.shareIds[key];sdk.shareIntent(meta.context,meta.route,meta.content,meta.id,'timeline');return cached;}
    // Normally the native menu opens after preheating. Programmatic calls,
    // expirations and service failures retain the original safe share payload.
    preheatTimelineShare(this,original);
    return original;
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
  // 原生微信调用结束后才释放其保护。业务登录页另持有保护，直到服务端 token 请求结束。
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
          if (!timer) {timer=setInterval(()=>safely(()=>sdk && sdk.tick()),HEARTBEAT);}
          if(wx.onNetworkStatusChange)wx.onNetworkStatusChange(status=>{
            if (!status.isConnected) return;
            if (sdk) sdk.flush();
            replayIdentityWithdrawals();
          });
        }
        if(name==='onShow'){
          observeIdentitySession();
          if (this.__trackingResuming) {
            this.__trackingResuming = false;
            verifiedPermit = '';
            void refreshConfig().then(() => acquireWechatIdentity());
          }
          if(options&&options.path&&options.query&&typeof getCurrentPages==='function'){
            const pages=getCurrentPages(),page=pages[pages.length-1];
            if(page&&page.route===options.path){
              if(plainShareMode(options.path,options.query)){
                const current=s&&s.get(page);if(current)s.hide(page,true);
                page.__trackingPlainShare=true;
              }
              if(typeof page.queueProfileEntry==='function')page.queueProfileEntry(options.query);
              else if(typeof page.acceptExternalEntry==='function')page.acceptExternalEntry(options.query);
            }
          }
          if(s)s.appShow(options);
        }
        if(name==='onHide') {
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
 const plain=plainShareMode(route,options),s=getSDK();
 let p=s&&s.get(page);
 if(plain){if(p)s.hide(page,true);page.__trackingPlainShare=true;p=null;}
 else {
  page.__trackingPlainShare=false;
  if(s&&routes.policy(route).collect&&!p){p=s.register(page,route,routes.binding(route,options||{}),(options||{}).st,(options||{}).ht);if(page.__trackingConsentVisible===true)s.show(page);}
 }
 if(p&&applyAttribution){p.share=options.st||'';p.handoff=p.share?options.ht||'':'';p.shareRevision=(p.shareRevision||0)+1;}
 updateReady(page);
}
function shareDiagnostics(page){
  const state=sdk&&sdk.get(page);if(!state)return null;
  const status=state.context&&state.context.attribution_status;
  return ['share','unattributed','invalid_share','expired_share','revoked_share','mismatched_share'].includes(status)
    ? {...(state.shareFailure||{}),attribution_status:status} : state.shareFailure||null;
}
function captureEntryValidity(){const revision=entryInvalidation,account=safely(()=>String(wx.getStorageSync('token')||''),'');return()=>revision===entryInvalidation&&account===safely(()=>String(wx.getStorageSync('token')||''),'');}
module.exports={beginBusinessWechatLogin,completeBusinessWechatLogin,authorizeWechatIdentity,withdrawWechatIdentity,getWechatIdentityState,ensureDefaultConsent,collectionToken:page=>safely(()=>getSDK().collectionToken(page),''),observation:page=>safely(()=>getSDK().observation(page),null),observe:(page,listener)=>safely(()=>getSDK().observe(page,listener),()=>{}),captureEntryValidity,install,wrapPage,resolvePageOptions,getSDK,refreshConfig,setConsent,showConsentChoices:(page)=>showConsentChoices(page,true),prepareShare,confirmPreparedShare,preheatTimelineShare,shareDiagnostics:page=>safely(()=>shareDiagnostics(page),null),appendToken,splitPath,config:()=>config,consentChoice:consentChoiceState,consented:()=>!!enabledConsent(),emit:(page,type,extra)=>safely(()=>sdk&&sdk.emit(page,type,extra)),block:(page,blocked)=>safely(()=>sdk&&sdk.block(page,blocked))};
module.exports.restoreTimelineShareMenu=showTimelineShareMenu;
export {};
