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
let sdk, config = { enabled: false }, installed = false, instance = '', timer;
let consentPage = null, consentRequest = null, consentChoice = null, consentRevision = 0, entryInvalidation = 0;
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
    queueAccount: session => safely(() => {
      const profile = wx.getStorageSync('userInfo') || {};
      return profile.token === session ? String(profile.id || '') : '';
    }, ''),
    loadDiagnostics:()=>wx.getStorageSync(STORAGE+'_diagnostics'),saveDiagnostics:value=>wx.setStorageSync(STORAGE+'_diagnostics',value),
    load: () => wx.getStorageSync(STORAGE), save: queue => wx.setStorageSync(STORAGE, queue),
    async entry(body, session, isCurrent) {
      if (!instance) instance = await anonymousInstance();
      if (session !== sessionToken() || !isCurrent()) return null;
      return api.request('/entry', 'POST', { ...body, client_instance: instance, anonymous_id: instance }, undefined, true);
    },
    send: (body, credential) => api.request('/events/batch','POST',body,credential,true)
  });
  return sdk;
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
let configSequence=0, appliedConfigSequence=0;
function refreshConfig() {
  // 请求序号：迟到的旧响应不得覆盖较新的配置，否则旧 enabled=true 会把已停用重新打开。
  const sequence=(configSequence+=1);
  return api.request('/config').then(value => {
    if(sequence<appliedConfigSequence)return config;
    appliedConfigSequence=sequence;
    config = value || {enabled:false}; if(config.enabled!==true)entryInvalidation++;
    const s=getSDK(); if (s) s.configure(config.enabled===true, enabledConsent(), {awaitConsent:true});
    // D6：上次关闭写失败的重放必须先于默认开启，否则会先被默认开启覆盖。
    if (config.enabled === true) replayPendingClose();
    // 访问分析默认开启（T7.1）：只在「从未明确选择」时静默记录；不做每次启动强制开启。
    if (config.enabled === true) ensureDefaultConsent();
    return config;
  }).catch(() => {
    if(sequence<appliedConfigSequence)return config;
    appliedConfigSequence=sequence;
    config={enabled:false,configError:true}; if (sdk) sdk.suspend(); return config;
  });
}
function setConsent(accepted, source) {
  accepted=accepted===true;
  if (accepted && (config.enabled!==true || !config.consent_version || !config.privacy_notice)) return false;
  consentRevision++; if(accepted!==true)entryInvalidation++;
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
        ? (choiceState.accepted ? '\n\n当前状态：已开启。关闭后不再记录浏览数据，不影响阅读、分享或其他功能。' : '\n\n当前状态：已关闭（你已选择关闭）。开启后将恢复记录，可随时关闭，不影响任何功能。')
        : '\n\n当前状态：未设置（默认开启尚未生效）。可在此手动开启或保持关闭，不影响阅读、分享或其他功能。';
      try { wx.showModal({title:'访问分析说明',
        content:notice+'\n\n登录后，已获访问权限的管理人员可见账号昵称、头像及访问记录；不公开手机号或输入正文。我们默认记录访问与分享数据用于改进服务，可在设置中随时关闭，关闭后不再记录。'+statusCopy,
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
  return cleaned+(cleaned.includes('?')?'&':'?')+(token ? 'st='+encodeURIComponent(token) : 'untracked_share=1');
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
    accountAtStart===safely(()=>String(wx.getStorageSync('token')||''),'') && s.diagnostics().enabled && validPage();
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
    if(cacheKey) { cacheState.shareIds=cacheState.shareIds||{}; cacheState.shareIds[cacheKey]={id:share.share_id,context,route:intentRoute,content:intentContent,expires:share.expires_at ? Date.parse(share.expires_at):Date.now()+300000,account:accountAtStart,validity:validityAtStart,view:state&&state.view}; }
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
// Both native menus need a fully prepared card at the time of the gesture.
const COLLECTION_READER_ROUTE = 'pages/collectionreader/collectionreader';
function timelineCacheKey(original) { return JSON.stringify(original); }
function collectionFriendKey(original) { return 'collection-friend:' + original.path; }
function cachedShare(state, key) {
  const value=state&&state.shareCache&&state.shareCache[key],meta=state&&state.shareIds&&state.shareIds[key];
  return value&&meta&&meta.expires>Date.now()&&meta.context===state.context&&meta.view===state.view&&
    meta.account===safely(()=>String(wx.getStorageSync('token')||''),'')&&meta.validity===entryInvalidation ? value:null;
}
function matchesCollection(page, state, original) {
  if (!state || state.route !== COLLECTION_READER_ROUTE || page.__trackingPlainShare || !original?.path) return false;
  const {route, query} = splitPath(original.path, '');
  return route === state.route && !plainShareMode(route, query) && !!state.content.id && state.content.version > 0 &&
    query.collection_id === state.content.id && Number(query.collection_version) === state.content.version;
}
function collectionFriendShareReady(page, original) {
  const s = getSDK(), observation = s && s.observation(page), state = s && s.get(page);
  if (!observation?.active || !matchesCollection(page, state, original)) return false;
  const key = collectionFriendKey(original);
  return !!cachedShare(state, key) && state.shareIds[key].shareRevision === state.shareRevision;
}
function preheatCollectionFriendShare(page, original) {
  return preheatNativeShare(page, original, 'app_message');
}
function preheatTimelineShare(page, original) {
  return preheatNativeShare(page, original, 'timeline');
}
function preheatNativeShare(page, original, channel) {
  const s=getSDK();
  // Resolve any account change before we inspect the current page's cache.
  if(s)s.observation(page);
  const state=s&&s.get(page);
  if(!s||!s.diagnostics().enabled||!state||trackingPreview(page)||page.__trackingConsentVisible===false||!original||typeof original!=='object'||!Object.keys(original).length)return Promise.resolve(null);
  const account=safely(()=>String(wx.getStorageSync('token')||''),''),validity=entryInvalidation;
  const friend = channel === 'app_message';
  if (friend && (!account || !matchesCollection(page, state, original))) return Promise.resolve(null);
  const key = friend ? collectionFriendKey(original) : timelineCacheKey(original);
  const keySlot = friend ? 'collectionFriendKey' : 'timelineKey';
  const binding=JSON.stringify(state.content),revision=state.shareRevision;
  state[keySlot]=key;
  const cached = cachedShare(state, key);
  if(cached && (!friend || collectionFriendShareReady(page, original)))return Promise.resolve(cached);
  state.sharePending=state.sharePending||{};
  const pending=state.sharePending[key];
  if(pending&&pending.account===account&&pending.validity===validity&&pending.binding===binding&&(!friend||pending.revision===revision))return pending.promise;
  const work={account,validity,binding,revision,promise:null};
  if(!friend)state.timelineStatus='pending';
  let resolveWork;
  work.promise=new Promise(resolve=>{resolveWork=resolve;});
  // observe() calls its listener immediately. Set the pending work before subscribing.
  state.sharePending[key]=work;
  let finished=false,started=false,stop=()=>{};
  const finish=(value,reason)=>{
    if(finished)return;
    finished=true;clearTimeout(timeout);stop();
    const current=state.sharePending[key]===work;
    if(current)delete state.sharePending[key];
    if(!friend&&current&&s.get(page)===state&&state[keySlot]===key){
      state.timelineStatus=value?'ready':'fallback';
      if(value)state.shareFailure=null;
      else if(reason)state.shareFailure={stage:'timeline_prepare',statusCode:0,code:reason};
    }
    resolveWork(value);
  };
  work.cancel=()=>finish(null,'context_changed');
  // Friend preparation starts before the menu opens, so it can wait for a slow network.
  const timeout=setTimeout(()=>finish(null,'prepare_timeout'),friend ? 6000 : 1800);
  const current=()=>!finished && state.sharePending[key]===work && s.get(page)===state && state[keySlot]===key &&
    validity===entryInvalidation && account===safely(()=>String(wx.getStorageSync('token')||''),'') &&
    binding===JSON.stringify(state.content) && (!friend || (state.shareRevision===revision && !page.__trackingPlainShare)) &&
    page.__trackingConsentVisible!==false;
  const run=()=>{
    if(!current()){finish(null,'context_changed');return;}
    if(started||!state.entryReady||!state.context||!state.ready||!state.view||state.start==null)return;
    started=true;stop();
    const context=state.context,view=state.view;
    const sameView=()=>current() && state.context===context && state.view===view;
    if(state.shareIds)delete state.shareIds[key];
    prepareShare(page,original,channel,key,false,sameView).then(value=>{
      if(!sameView()){finish(null,'context_changed');return;}
      state.shareCache[key]=value;
      if(cachedShare(state,key)){
        if(friend)state.shareIds[key].shareRevision=revision;
        finish(value);return;
      }
      delete state.shareCache[key];finish(null,state.shareFailure?null:'context_changed');
    },()=>finish(null,'unavailable'));
  };
  stop=s.observe(page,run);
  if(started||finished)stop();
  return work.promise;
}
function collectionFriendCard(page, original) {
  if (collectionFriendShareReady(page, original)) {
    const state = sdk.get(page), key = collectionFriendKey(original), meta = state.shareIds[key];
    sdk.shareIntent(meta.context, meta.route, meta.content, meta.id, 'app_message');
    return {...original, path: state.shareCache[key].path};
  }
  if (plainShareMode(COLLECTION_READER_ROUTE, splitPath(original.path, '').query)) return original;
  const path = sharePath(original.path);
  safely(()=>wx.showToast({title:'本次为普通分享，未开启客户追踪',icon:'none'}));
  return {...original, path};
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
function workbenchPreviewMode(route,options) {
  return String(route||'').replace(/^\//,'')==='pages/contentreader/contentreader'&&String(options&&options.workbench_preview||'')==='1';
}
function trackingPreview(page) {
  return page?.__trackingManagementPreview===true||page?.__trackingWorkbenchPreview===true;
}
function updateTrackingMode(page,route,options) {
  page.__trackingPlainShare=plainShareMode(route,options);
  page.__trackingManagementPreview=managementPreviewMode(route,options);
  page.__trackingWorkbenchPreview=workbenchPreviewMode(route,options);
}
function showTimelineShareMenu(page, hasCustomTimelineShare) {
  if(page.__trackingManagementPreview===true || page.data?.videoSharePreparing===true || page.data?.videoShareUnavailable===true){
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
  const timelineBlocked=(route==='pages/contentreader/contentreader'&&page.data?.isDocument===true)||page.data?.timelineShareReady===false
    || Boolean(sdk&&sdk.diagnostics().enabled&&state&&state.timelineStatus==='pending');
  const friendBlocked = route === COLLECTION_READER_ROUTE && page.data?.friendShareState !== undefined &&
    (page.data.friendShareState !== 'ready' || !collectionFriendShareReady(page, page.shareValue?.()));
  const menus=['shareAppMessage','shareTimeline'].filter(menu=>menu==='shareAppMessage' ? !friendBlocked : !timelineBlocked);
  if(menus.length && typeof wx.showShareMenu==='function')wx.showShareMenu({menus,fail(error){console.warn('分享菜单开启失败',page.route,error);}});
  const hidden=['shareAppMessage','shareTimeline'].filter(menu=>!menus.includes(menu));
  if(hidden.length&&typeof wx.hideShareMenu==='function')wx.hideShareMenu({menus:hidden});
}
const READER_FRIEND_SHARE_WAIT_MS=2600;
const READER_FRIEND_PREPARED_KEY='reader-friend';
function readerCardWithPath(original, path) {
  const { promise, ...fields } = original;
  const card = { ...fields, path };
  if (!promise) return card;
  return { ...card, promise: Promise.resolve(promise).then(cover => ({ ...card, ...cover, path }), () => card) };
}
function ordinaryReaderCard(original) {
  return readerCardWithPath(original,sharePath(original.path));
}
function cancelReaderFriendPreparation(page) {
  const draft=page.__trackingReaderFriend;
  if(!draft)return;
  page.__trackingReaderFriend=null;
  draft.cancel();
  const cache=draft.state||page.__trackingShareState;
  if(cache?.shareIds)delete cache.shareIds[READER_FRIEND_PREPARED_KEY];
  if(cache?.shareCache)delete cache.shareCache[READER_FRIEND_PREPARED_KEY];
}
function preheatReaderFriendShare(page, path, permitted) {
  cancelReaderFriendPreparation(page);
  const s=getSDK();
  if(!s||!permitted()||!s.diagnostics().enabled)return Promise.resolve(0);
  s.observation(page);
  const state=s.get(page),options=page.__trackingOptions;
  const target=splitPath(path,''),binding=routes.binding(target.route,target.query);
  const source=state?.content||routes.binding(page.route,options);
  if(target.route!=='pages/contentreader/contentreader'||!binding.id||!binding.version||
     binding.id!==source.id||binding.version!==source.version||(!state&&!page.__trackingWorkbenchPreview))return Promise.resolve(0);
  const revision=state?.shareRevision,validAtStart=captureEntryValidity();
  const draft={state,path,current:()=>page.__trackingReaderFriend===draft&&permitted()&&validAtStart()&&
    s.diagnostics().enabled&&page.__trackingPageVisible===true&&!page.__trackingManagementPreview&&!page.__trackingPlainShare&&
    s.get(page)===state&&page.__trackingOptions===options&&(!state||(state.content===source&&state.shareRevision===revision))};
  page.__trackingReaderFriend=draft;
  return new Promise(resolve=>{
    let started=false,finished=false,stop=()=>{};
    const finish=expires=>{
      if(finished)return;
      finished=true;clearTimeout(timeout);stop();resolve(expires);
    };
    const timeout=setTimeout(()=>finish(0),6000);
    draft.cancel=()=>finish(0);
    const start=observation=>{
      if(!draft.current()){finish(0);return;}
      // An inbound card can be forwarded only after its own entry is verified.
      // The workbench has no reading observation, so prepareShare uses a distinct public credential.
      if(started||(state&&(!observation?.active||!state.entryReady||!state.context||!state.view)))return;
      const context=state?.context,view=state?.view;
      started=true;stop();
      const current=()=>!finished&&draft.current()&&(!state||(state.context===context&&state.view===view));
      prepareShare(page,{path},'app_message',READER_FRIEND_PREPARED_KEY,false,current).then(card=>{
        const cache=state||page.__trackingShareState,meta=cache?.shareIds?.[READER_FRIEND_PREPARED_KEY];
        const expires=meta?.context.expires_at?Math.min(meta.expires,Date.parse(meta.context.expires_at)):meta?.expires;
        if(!current()||!meta?.id||!(expires>Date.now())||meta.context.content_accessible===false||
           (meta.context.route_key&&meta.context.route_key!==target.route)||(meta.context.content_id&&meta.context.content_id!==binding.id)||
           (meta.context.content_version&&Number(meta.context.content_version)!==binding.version)||!splitPath(card.path,'').query.st){finish(0);return;}
        cache.shareCache[READER_FRIEND_PREPARED_KEY]=card;
        draft.meta=meta;draft.expires=expires;
        finish(expires);
      },()=>finish(0));
    };
    if(state){stop=s.observe(page,start);if(started||finished)stop();}
    else start();
  });
}
function preparedReaderFriendCard(page, original) {
  const draft=page.__trackingReaderFriend;
  if(!draft?.meta||draft.path!==original.path||!draft.current())return null;
  const observation=sdk.observation(page),state=draft.state,cache=state||page.__trackingShareState;
  const meta=cache?.shareIds?.[READER_FRIEND_PREPARED_KEY],card=cache?.shareCache?.[READER_FRIEND_PREPARED_KEY];
  if(!draft.current()||!card||meta!==draft.meta||!(draft.expires>Date.now())||
     (state&&(!observation.active||meta.context!==state.context||meta.view!==state.view)))return null;
  sdk.shareIntent(meta.context,meta.route,meta.content,meta.id,'app_message');
  return readerCardWithPath(original,card.path);
}
function trackReaderFriendShare(page, original, report) {
  sdk.observation(page);
  const state=sdk.get(page),content=state?.content,shareRevision=state?.shareRevision;
  const previewOptions=page.__trackingWorkbenchPreview?page.__trackingOptions:null;
  const validAtTap=captureEntryValidity();
  let finished=false,cover=original,trackedPath=original.path;
  const current=()=>safely(()=>!finished&&validAtTap()&&sdk.diagnostics().enabled&&
    sdk.get(page)===state&&state?.content===content&&state?.shareRevision===shareRevision&&
    (!previewOptions||page.__trackingOptions===previewOptions),false);
  const promise=new Promise(resolve=>{
    const finish=()=>{
      if(finished)return;
      clearTimeout(timeout);
      const valid = current();
      const attributed = valid && trackedPath !== original.path;
      const path = attributed ? trackedPath : sharePath(original.path);
      const unavailable = valid && !attributed;
      finished=true;
      if(unavailable)safely(()=>wx.showToast({title:'已使用普通分享，下次分享可重试访问记录',icon:'none'}));
      safely(()=>report?.(attributed?'tracked':unavailable?'failed':'plain'));
      resolve({...cover,path});
    };
    // WeChat's share callback uses one Promise. Run the independently
    // prepared cover and tracking path within the same deadline.
    const timeout=setTimeout(finish,READER_FRIEND_SHARE_WAIT_MS);
    const image=Promise.resolve(original.promise).then(value=>{cover={...original,...value};},()=>{});
    const attribution=prepareShare(page,original,'app_message',undefined,true,current)
      .then(value=>{trackedPath=value.path;},()=>{});
    Promise.all([image,attribution]).then(finish);
  });
  return {...original,path:sharePath(original.path),promise};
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
      if(!value||!cachedShare(state,key)||!meta)return;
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
      updateTrackingMode(this,route,options);
      if (routes.policy(route).collect&&!this.__trackingPlainShare&&!trackingPreview(this)) {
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
          if(this.__trackingConsentVisible===true && ('contentReady' in data || 'timelineShareReady' in data || 'friendShareState' in data)) {
            showTimelineShareMenu(this,hasCustomTimelineShare);
          }
        }); if(callback)callback.call(this); });
      };
    });
    return invoke('onLoad',this,arguments);
  };
  result.onReady=function() { const output=invoke('onReady',this,arguments); safely(()=>{this.__trackingRendered=true; updateReady(this);warmTimeline(this);if(this.__trackingConsentVisible===true)showTimelineShareMenu(this,hasCustomTimelineShare);}); return output; };
  result.onShow=function() { this.__trackingPageVisible=true; const output=invoke('onShow',this,arguments); safely(()=>{consentPageVisible(this,!trackingPreview(this));const s=getSDK();if(s&&!trackingPreview(this))s.show(this);updateReady(this);warmTimeline(this);showTimelineShareMenu(this,hasCustomTimelineShare);}); return output; };
  result.onHide=function() { this.__trackingPageVisible=false; safely(()=>{consentPageVisible(this,false);cancelTimeline(this);if(sdk)sdk.hide(this,false);}); return invoke('onHide',this,arguments); };
  result.onUnload=function() { this.__trackingPageVisible=false; safely(()=>{consentPageVisible(this,false);cancelTimeline(this);if(this.__trackingTimelineStop)this.__trackingTimelineStop();if(sdk)sdk.hide(this,true);}); return invoke('onUnload',this,arguments); };
  result.onShareAppMessage=function() {
    const route=String(this.route||'').replace(/^\//,'');
    const query=publicShareQuery(this);
    const original=hasCustomAppShare?invoke('onShareAppMessage',this,arguments):{
      title:DEFAULT_SHARE_TITLE,path:routes.policy(route).collect?'/'+route+(query?'?'+query:''):'/pages/index/index'
    };
    if (route===COLLECTION_READER_ROUTE && original?.path) return collectionFriendCard(this,original);
    if (!original || typeof original!=='object' || this.__trackingManagementPreview) return original;
    // A workbench preview has no page observation. The explicit friend
    // gesture can still create a cold entry for the public destination.
    if(route==='pages/contentreader/contentreader'){
      if(!original.path)return original;
      const report=safely(()=>this.beginReaderShareFeedback?.());
      try{
        const mode=arguments[0]?.target?.dataset?.shareMode;
        if(mode==='prepared'||mode==='tracked'||!mode&&this.__trackingReaderFriend){
          const card=preparedReaderFriendCard(this,original);
          safely(()=>this.cancelReaderFriendPreparation?.());
          safely(()=>report?.(card?'tracked':'failed'));
          return card||ordinaryReaderCard(original);
        }
        if(this.__trackingPlainShare||plainShareMode(route,splitPath(original.path,route).query)||!sdk||!sdk.diagnostics().enabled){
          safely(()=>this.cancelReaderFriendPreparation?.());
          safely(()=>report?.('plain'));
          return ordinaryReaderCard(original);
        }
        return trackReaderFriendShare(this,original,report);
      }catch(_){
        console.warn('[tracking] 作品分享归因准备失败');
        safely(()=>this.cancelReaderFriendPreparation?.());
        safely(()=>report?.('failed'));
        return ordinaryReaderCard(original);
      }
    }
    if(this.__trackingPlainShare||!sdk||!sdk.diagnostics().enabled)return original;
    // Original callback executes once. Preserve original synchronous fallback, title/image and original promise semantics.
    return {...original,promise:Promise.resolve(original.promise || {}).then(value=>new Promise(resolve=>{
      const fallback={...original,...value}; const timeout=setTimeout(()=>resolve(fallback),1800);
      prepareShare(this,fallback,'app_message').then(result=>{clearTimeout(timeout);resolve(result);},()=>{clearTimeout(timeout);resolve(fallback);});
    })).catch(()=>original)};
  };
  result.onShareTimeline=function() {
    const original=hasCustomTimelineShare?timelineShareValue(invoke('onShareTimeline',this,arguments)):defaultTimeline(this);
    if (!original) return original;
    const reader = String(this.route || '').replace(/^\//, '') === 'pages/contentreader/contentreader';
    const ordinary = reader && original.query ? { ...original, query: sharePath('?' + original.query).slice(1) } : original;
    if(trackingPreview(this)||this.__trackingPlainShare||!sdk||!sdk.diagnostics().enabled)return ordinary;
    const state=sdk.get(this),key=timelineCacheKey(original),cached=cachedShare(state,key);
    if(cached){const meta=state.shareIds[key];sdk.shareIntent(meta.context,meta.route,meta.content,meta.id,'timeline');return cached;}
    // Normally the native menu opens after preheating. Programmatic calls,
    // expirations and service failures retain the original safe share payload.
    preheatTimelineShare(this,original);
    return ordinary;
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
function install() {
  if (installed) return; installed=true;
  const NativePage=Page; Page=function(definition){return NativePage(wrapPage(definition));};
  const NativeApp=App; App=function(definition){
    const wrapped={...definition};
    ['onLaunch','onShow','onHide'].forEach(name=>{wrapped[name]=function(options){
      safely(()=>{
        const s=getSDK();
        if(name==='onLaunch') { refreshConfig(); if (!timer) {timer=setInterval(()=>safely(()=>sdk && sdk.tick()),HEARTBEAT);} if(wx.onNetworkStatusChange)wx.onNetworkStatusChange(status=>{if(status.isConnected&&sdk)sdk.flush();}); }
        if(name==='onShow'){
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
        }
        if(name==='onHide'&&s)s.appHide();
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
module.exports={ensureDefaultConsent,waitForCollectionEntry,collectionToken:(page,id,version)=>safely(()=>getSDK().collectionToken(page,id,version),''),observation:page=>safely(()=>getSDK().observation(page),null),observe:(page,listener)=>safely(()=>getSDK().observe(page,listener),()=>{}),captureEntryValidity,install,wrapPage,resolvePageOptions,getSDK,refreshConfig,setConsent,showConsentChoices:(page)=>showConsentChoices(page,true),prepareShare,confirmPreparedShare,preheatTimelineShare,preheatCollectionFriendShare,collectionFriendShareReady,shareDiagnostics:page=>safely(()=>shareDiagnostics(page),null),appendToken:sharePath,splitPath,config:()=>config,consentChoice:consentChoiceState,consented:()=>!!enabledConsent(),emit:(page,type,extra)=>safely(()=>sdk&&sdk.emit(page,type,extra)),block:(page,blocked)=>safely(()=>sdk&&sdk.block(page,blocked))};
module.exports.preheatReaderFriendShare=preheatReaderFriendShare;
module.exports.cancelReaderFriendPreparation=cancelReaderFriendPreparation;
export {};
