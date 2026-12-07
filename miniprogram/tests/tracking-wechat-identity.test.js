'use strict';
const test=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const vm=require('node:vm');
const root=path.join(__dirname,'../miniprogram');
// The SDK chain is config -> default consent -> silent identity -> first entry.
const settle=async(count=6)=>{for(let i=0;i<count;i++)await new Promise(resolve=>setImmediate(resolve));};
const notice='为分析分享内容的访问效果，记录公开页面访问。';
const HANDLE='wi1.wx0123456789abcdef0123456789abcdef.4102444800000.client.signature';
// The installation key the fake random source produces.
const INSTANCE='07'.repeat(24);
const CHOICE='share_tracking_consent_choice_v1';
const IDENTITY='share_tracking_wechat_identity_v1';

function runtime({storage={},configuration,identity,token='',scene=1001,fakeTimers=false,declined=false,failIdentityStorage=false,noRandom=false,fixedNow=0}={}) {
  let definition,appDefinition,clock=1000;
  const config=configuration===undefined?{enabled:true,consent_version:'notice-v1',privacy_notice:notice,wechat_identity:true}:configuration;
  storage[CHOICE]=declined?{accepted:false,explicit:true,version:'notice-v1',notice}:{accepted:true,explicit:true,version:'notice-v1',notice};
  if(token)storage.token=token;
  const logins=[],identities=[],entries=[],timers=[],modals=[];
  const api={async request(suffix,method,body){
    if(suffix==='/config')return typeof config==='function'?config():config;
    if(suffix==='/identity'){identities.push(body);return identity?identity(body):{identity:HANDLE,expires_in:604800};}
    if(suffix==='/entry'){entries.push(body);return{entry_token:'credential_'+entries.length,session_id:'session_'+entries.length,content_accessible:true};}
    if(suffix==='/events/batch')return{results:body.events.map(event=>({event_id:event.event_id,status:'accepted'}))};
    throw new Error('unexpected API '+suffix);
  }};
  const wx={getPerformance:()=>({now:()=>clock}),
    getStorageSync:key=>storage[key],setStorageSync:(key,value)=>{if(failIdentityStorage&&key===IDENTITY)throw new Error('storage write failed');storage[key]=value;},removeStorageSync:key=>{delete storage[key];},
    getRandomValues:noRandom?undefined:({success})=>success({randomValues:new Uint8Array(24).fill(7).buffer}),
    getLaunchOptionsSync:()=>({scene}),login:options=>logins.push(options),
    showModal:options=>modals.push(options),showToast(){},request(){},onNetworkStatusChange(){},setBackgroundColor(){}};
  const sandbox={module:{exports:{}},require:name=>name==='./api'?api:require(path.join(root,'utils/tracking',name.slice(2))),wx,
    Page:value=>{definition=value;},App:value=>{appDefinition=value;},setInterval:()=>1,
    setTimeout:fakeTimers?(fn,ms)=>{timers.push({fn,ms});return timers.length;}:setTimeout,clearTimeout:()=>{},
    Date:fixedNow?class extends Date{constructor(...args){super(...(args.length?args:[fixedNow]));}static now(){return fixedNow;}}:Date,
    Math,Promise,Uint8Array,console};
  vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/index.js'),'utf8'),sandbox);
  const adapter=sandbox.module.exports;
  adapter.install();sandbox.App({});appDefinition.onLaunch({});appDefinition.onShow({});
  function open(route='pages/index/index') {
    sandbox.Page({data:{}});
    const page={...definition,route,data:{...definition.data},setData(value,done){Object.assign(this.data,value);if(done)done.call(this);}};
    page.onLoad({});page.onShow();page.onReady();
    return page;
  }
  return{adapter,storage,logins,identities,entries,timers,modals,wx,open,app:appDefinition};
}

test('a signed-out visitor with analytics on exchanges one wx.login code and keys every entry by the handle',async()=>{
  const t=runtime();
  await settle();
  assert.equal(t.logins.length,1,'one silent wx.login per cold start');
  t.logins[0].success({code:'wx-code-1'});
  await settle();
  assert.equal(t.identities.length,1);
  assert.equal(t.identities[0].code,'wx-code-1');
  assert.equal(t.identities[0].client_instance,INSTANCE,'the handle is bound to the installation key');
  assert.equal(t.identities[0].consent_version,'notice-v1');
  assert.equal(t.storage[IDENTITY].identity,HANDLE);
  assert.equal(t.storage[IDENTITY].client,INSTANCE);
  t.open();await settle();
  assert.equal(t.entries.length,1);
  assert.equal(t.entries[0].wechat_identity,HANDLE);
  // The device key is still sent: the server keeps it as client_instance and decides.
  assert.equal(t.entries[0].client_instance,INSTANCE);
  assert.equal(t.entries[0].anonymous_id,INSTANCE);
  assert.equal(t.logins.length,1);
  // A stored handle is reused; the next cold start does not log in again while it lasts.
  const next=runtime({storage:t.storage});
  await settle();next.open();await settle();
  assert.equal(next.logins.length,0);
  assert.equal(next.entries[0].wechat_identity,HANDLE);
});

test('the first page of a cold start waits for a pending exchange so the landing visit is keyed too',async()=>{
  const t=runtime();
  await settle();
  const page=t.open();
  await settle();
  assert.equal(t.entries.length,0,'no entry is sent before the exchange settles');
  t.logins[0].success({code:'wx-code-1'});
  await settle();
  assert.equal(t.entries.length,1);
  assert.equal(t.entries[0].wechat_identity,HANDLE);
  assert.equal(t.adapter.observation(page)?.active,true,'the page still starts its visit normally');
});

test('a signed-in session never exchanges a code and keeps sending account entries',async()=>{
  const t=runtime({token:'account-token'});
  await settle();t.open();await settle();
  assert.equal(t.logins.length,0);
  assert.equal(t.identities.length,0);
  assert.equal(t.entries.length,1);
  assert.equal(t.entries[0].wechat_identity,undefined);
});

test('declined analytics, a server without the identity and Moments single-page mode never call wx.login',async()=>{
  for(const options of [
    {declined:true},
    {configuration:{enabled:true,consent_version:'notice-v1',privacy_notice:notice}},
    {configuration:{enabled:true,consent_version:'notice-v1',privacy_notice:notice,wechat_identity:false}},
    {scene:1154},
  ]){
    const t=runtime(options);
    await settle();t.open();await settle();
    assert.equal(t.logins.length,0,JSON.stringify(options));
    assert.equal(t.identities.length,0);
    assert.equal(t.entries[0]&&t.entries[0].wechat_identity,undefined,'the device key still works');
  }
});

test('an expired, foreign or malformed stored handle is not sent',async()=>{
  for(const saved of [
    {identity:HANDLE,client:INSTANCE,expires:Date.now()-1},
    {identity:HANDLE,client:'another-installation',expires:Date.now()+86400000},
    {identity:'not-a-handle',client:INSTANCE,expires:Date.now()+86400000},
  ]){
    const t=runtime({storage:{[IDENTITY]:saved},configuration:{enabled:true,consent_version:'notice-v1',privacy_notice:notice,wechat_identity:false}});
    await settle();t.open();await settle();
    assert.equal(t.entries[0].wechat_identity,undefined,JSON.stringify(saved));
  }
});

test('a failed exchange keeps the device key and the next cold start tries again',async()=>{
  let outage=true;
  const identity=()=>{if(outage)throw Object.assign(new Error('访问记录服务暂不可用'),{statusCode:503});return{identity:HANDLE,expires_in:604800};};
  const t=runtime({identity});
  await settle();t.logins[0].success({code:'wx-code-1'});t.open();await settle();
  assert.equal(t.entries.length,1,'the visit is still recorded');
  assert.equal(t.entries[0].wechat_identity,undefined);
  assert.equal(t.storage[IDENTITY],undefined);
  outage=false;
  const next=runtime({storage:t.storage,identity});
  await settle();
  assert.equal(next.logins.length,1);
  next.logins[0].success({code:'wx-code-2'});await settle();
  assert.equal(next.storage[IDENTITY].identity,HANDLE);
});

test('a login the user completes during the exchange wins: no handle is stored or sent',async()=>{
  let release;
  const t=runtime({identity:()=>new Promise(resolve=>{release=resolve;})});
  await settle();t.logins[0].success({code:'wx-code-1'});await settle();
  assert.equal(t.identities.length,1);
  t.storage.token='account-token';
  release({identity:HANDLE,expires_in:604800});
  await settle();
  assert.equal(t.storage[IDENTITY],undefined);
  t.open();await settle();
  assert.equal(t.entries[0].wechat_identity,undefined);
});

test('a login that fails to call back, or an exchange that never answers, never holds the first entry',async()=>{
  const t=runtime({fakeTimers:true,identity:()=>new Promise(()=>{})});
  await settle();t.open();await settle();
  assert.equal(t.entries.length,0,'the first entry waits for the exchange');
  const wait=t.timers.find(timer=>timer.ms===1500);
  assert.ok(wait,'the wait is bounded');
  wait.fn();await settle();
  assert.equal(t.entries.length,1);
  assert.equal(t.entries[0].wechat_identity,undefined);
  t.logins[0].fail({});await settle();
  assert.equal(t.storage[IDENTITY],undefined);
});

test('a wx.login that never calls back is given up and the next cold start can retry',async()=>{
  const t=runtime({fakeTimers:true});
  await settle();
  assert.equal(t.logins.length,1);
  const limit=t.timers.find(timer=>timer.ms===5000);
  assert.ok(limit,'wx.login itself is bounded');
  limit.fn();await settle();
  assert.equal(t.identities.length,0,'no code, no exchange');
  t.open();await settle();
  assert.equal(t.entries.length,1,'the entry is no longer waiting');
});

test('the consent dialog names the silent identity only when the server offers it',async()=>{
  const offered=runtime();
  await settle();
  void offered.adapter.showConsentChoices({route:'pages/index/index',data:{}});await settle();
  assert.ok(offered.modals[0].content.includes(notice));
  assert.ok(offered.modals[0].content.includes('微信登录凭据'),'the visitor is told what replaces the device key');
  const plain=runtime({configuration:{enabled:true,consent_version:'notice-v1',privacy_notice:notice}});
  await settle();
  void plain.adapter.showConsentChoices({route:'pages/index/index',data:{}});await settle();
  assert.ok(plain.modals[0].content.includes(notice));
  assert.ok(!plain.modals[0].content.includes('微信登录凭据'),'nothing is announced that the server does not do');
});

test('a user login already in flight suppresses the silent wx.login', async () => {
  const t=runtime();
  // The login page starts its own wx.login before /config resolves.
  t.wx.login({success(){}});
  await settle();
  assert.equal(t.logins.length,1,'only the business login was issued');
  assert.equal(t.identities.length,0,'no silent exchange while a login is in flight');
  t.logins[0].success({code:'user-code'});await settle();
  t.open();await settle();
  assert.equal(t.entries[0].wechat_identity,undefined,'the visitor falls back to the device key');
});

test('a handle that cannot be stored is never sent', async () => {
  const t=runtime({failIdentityStorage:true});
  await settle();t.logins[0].success({code:'wx-code-1'});t.open();await settle();
  assert.equal(t.identities.length,1);
  assert.equal(t.storage[IDENTITY],undefined);
  assert.equal(t.entries[0].wechat_identity,undefined);
});

test('without a random installation key no wx.login is issued and nothing throws', async () => {
  const t=runtime({noRandom:true});
  await settle();
  assert.equal(t.logins.length,0);
  assert.equal(t.identities.length,0);
});

test('a malformed handle from the server is not stored or sent', async () => {
  const t=runtime({identity:()=>({identity:'not-a-handle',expires_in:604800})});
  await settle();t.logins[0].success({code:'wx-code-1'});t.open();await settle();
  assert.equal(t.storage[IDENTITY],undefined);
  assert.equal(t.entries[0].wechat_identity,undefined);
});

test('a later entry inside the cold-start window still waits instead of splitting the visit', async () => {
  const t=runtime({fakeTimers:true,fixedNow:Date.parse('2026-12-05T10:00:00Z')});
  await settle();
  t.open();await settle();
  const waits=t.timers.filter(timer=>timer.ms>0&&timer.ms<=1500);
  assert.equal(waits.length,1,'the first entry waits for the exchange');
  assert.equal(t.entries.length,0);
  waits[0].fn();await settle();
  assert.equal(t.entries.length,1,'the first entry falls back when the wait ends');
  assert.equal(t.entries[0].wechat_identity,undefined);
  // The window has not elapsed yet, so a later entry keeps waiting for the same
  // exchange rather than landing on the device key.
  t.open();await settle();
  assert.equal(t.entries.length,1,'a later entry inside the window does not report early');
  const later=t.timers.filter(timer=>timer.ms>0&&timer.ms<=1500);
  assert.ok(later.length>=1,'it waits out the remaining window');
  for(const timer of later)timer.fn();
  await settle();
  assert.equal(t.entries.length,2,'it falls back together with the window');
  assert.equal(t.entries[1].wechat_identity,undefined);
});

test('an expired stored handle is not sent and leaves no pending request behind', async () => {
  const storage={[IDENTITY]:{identity:HANDLE,client:INSTANCE,consent:'notice-v1',notice,expires:Date.now()+86400000}};
  const t=runtime({storage,fakeTimers:true});
  await settle();t.open();await settle();
  assert.equal(t.entries[0].wechat_identity,HANDLE,'the stored handle is reused');
  assert.equal(t.logins.length,0);
  storage[IDENTITY]={identity:HANDLE,client:INSTANCE,consent:'notice-v1',notice,expires:Date.now()-1};
  t.open();await settle();
  assert.equal(t.entries[1].wechat_identity,undefined,'an expired handle is never sent');
  assert.equal(t.logins.length,0,'a stored handle did not leave a pending exchange behind');
  assert.equal(t.timers.filter(timer=>timer.ms>0&&timer.ms<=1500).length,0,'nothing waits without a pending exchange');
});

test('a cached identity cannot accompany an entry after the server rolls identity back', async () => {
  const config = { enabled: true, consent_version: 'notice-v1', privacy_notice: notice, wechat_identity: true };
  const t = runtime({ configuration: config });
  await settle(); t.logins[0].success({ code: 'wx-code-1' }); await settle();
  assert.equal(t.storage[IDENTITY].identity, HANDLE);
  delete config.wechat_identity;
  await t.adapter.refreshConfig();
  t.open(); await settle();
  assert.equal(t.entries[0].wechat_identity, undefined);
  assert.equal(t.storage[IDENTITY], undefined);
});

test('a weak-network exchange cannot survive withdrawal, a switch rollback or a completed login and logout', async () => {
  for (const change of ['withdraw', 'feature', 'global', 'account']) {
    const config = { enabled: true, consent_version: 'notice-v1', privacy_notice: notice, wechat_identity: true };
    let finish;
    const t = runtime({ configuration: () => ({ ...config }), identity: () => new Promise(resolve => { finish = resolve; }) });
    await settle(); t.logins[0].success({ code: 'wx-code-1' }); await settle();
    assert.equal(t.identities.length, 1);
    if (change === 'withdraw') { t.adapter.setConsent(false); t.adapter.setConsent(true); }
    if (change === 'feature' || change === 'global') {
      const key = change === 'feature' ? 'wechat_identity' : 'enabled';
      config[key] = false; await t.adapter.refreshConfig();
      config[key] = true; await t.adapter.refreshConfig();
    }
    if (change === 'account') {
      t.storage.token = 'account-b'; t.open(); await settle();
      delete t.storage.token;
    }
    finish({ identity: HANDLE, expires_in: 604800 }); await settle();
    assert.equal(t.storage[IDENTITY], undefined, change);
    t.open(); await settle();
    assert.equal(t.entries.at(-1).wechat_identity, undefined, change);
  }
});

test('closing global collection before the native code returns prevents the exchange', async () => {
  const config = { enabled: true, consent_version: 'notice-v1', privacy_notice: notice, wechat_identity: true };
  const t = runtime({ configuration: () => ({ ...config }) });
  await settle();
  config.enabled = false; await t.adapter.refreshConfig();
  t.logins[0].success({ code: 'late-code' }); await settle();
  assert.equal(t.identities.length, 0);
});

test('the actual login page reserves WeChat login until its server token request settles or is cancelled', async () => {
  for (const outcome of ['token', 'failed', 'cancelled', 'switched']) {
    let configuration, pageDefinition, tokenRequest;
    const t = runtime({ configuration: () => new Promise(resolve => { configuration = resolve; }), fakeTimers: true });
    t.wx.request = options => {
      tokenRequest = options;
      return { abort() { options.fail({ errMsg: 'request:fail abort' }); } };
    };
    vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/login/login.js'), 'utf8'), {
      exports: {}, wx: t.wx, Page(value) { pageDefinition = value; },
      require(name) {
        if (name.endsWith('tracking/index')) return t.adapter;
        return { resolveAssetPath: value => value, getCachedDeviceFingerprint: () => 'fixture-device' };
      },
      console: { error() {} }, clearTimeout() {}, clearInterval() {},
    });
    const page = { ...pageDefinition, data: { ...pageDefinition.data, agreedPrivacy: true },
      setData(values) { Object.assign(this.data, values); }, enterAppAfterLogin: async () => {} };
    const login = page.handleWechatLogin(); await settle();
    assert.equal(t.logins.length, 1);
    t.logins[0].success({ code: 'business-code' }); await settle();
    assert.equal(tokenRequest.data.code, 'business-code');
    configuration({ enabled: true, consent_version: 'notice-v1', privacy_notice: notice, wechat_identity: true }); await settle();
    assert.equal(t.logins.length, 1, 'business token is still pending');
    if (outcome === 'cancelled') page.onUnload();
    if (outcome === 'switched') t.storage.token = 'other-account';
    if (outcome === 'failed') tokenRequest.fail({ errMsg: 'request:fail timeout' });
    else tokenRequest.success({ statusCode: 200, data: { code: 0, data: { id: 101, token: 'business-token' } } });
    await login;
    assert.equal(t.storage.token, { token: 'business-token', switched: 'other-account' }[outcome]);
  }
});

test('business wx.login waits for an already-issued silent exchange and discards its result', async () => {
  let finish;
  const t = runtime({ identity: () => new Promise(resolve => { finish = resolve; }), fakeTimers: true });
  await settle();
  t.logins[0].success({ code: 'silent-code' }); await settle();
  assert.equal(t.identities.length, 1);
  t.wx.login({ success() {} }); await settle();
  assert.equal(t.logins.length, 1, 'the native business login waits while the old exchange is in flight');
  finish({ identity: HANDLE, expires_in: 604800 }); await settle();
  assert.equal(t.logins.length, 2);
  assert.equal(t.storage[IDENTITY], undefined);
  t.logins[1].success({ code: 'business-code' }); await settle();
  assert.equal(t.identities.length, 1, 'only the original silent code was sent to identity');
});

test('a config refresh that fails when the app returns to the foreground keeps collection running', async () => {
  // 切回小程序的瞬间网络常常还没就绪：这时重拉配置失败不能把采集挂起，
  // 否则要到下一次切回前台才恢复，这段时间的客户浏览全部丢失。身份句柄仍然作废。
  let online = true;
  const full = { enabled: true, consent_version: 'notice-v1', privacy_notice: notice, wechat_identity: true };
  const t = runtime({ configuration: () => { if (!online) throw new Error('network not ready'); return full; } });
  await settle(); t.logins[0].success({ code: 'wx-code-1' }); await settle();
  assert.equal(t.storage[IDENTITY].identity, HANDLE);
  const sdk = t.adapter.getSDK();
  const suspends = [];
  const suspend = sdk.suspend.bind(sdk);
  sdk.suspend = () => { suspends.push(1); return suspend(); };
  online = false;
  t.app.onHide(); t.app.onShow({}); await settle();
  assert.deepEqual(suspends, [], 'a failed refresh on resume must not suspend collection');
  assert.equal(t.adapter.config().enabled, true);
  assert.equal(t.adapter.config().configError, undefined);
  assert.equal(t.storage[IDENTITY], undefined, 'the silent identity handle is still dropped');
});
