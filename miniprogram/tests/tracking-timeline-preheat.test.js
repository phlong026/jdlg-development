'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const ts=require('./report-runtime')('typescript');
const root=path.join(__dirname,'../miniprogram');
const settle=()=>new Promise(resolve=>setImmediate(resolve));
const channels=['app_message','timeline'];
const menuFor={app_message:'shareAppMessage',timeline:'shareTimeline'};
const readyFor={app_message:'trackedFriendReady',timeline:'trackedTimelineReady'};
const callbackFor={app_message:'onShareAppMessage',timeline:'onShareTimeline'};
const payloadFor={app_message:'path',timeline:'query'};
const notice='Optional public visit analytics, account nickname and avatar for authorized operators.';
function assertUnavailable(t,page,channel) {
  assert.deepEqual(Object.keys(page[callbackFor[channel]]()),[]);
  assert.equal(page.data[readyFor[channel]],false);
  assert.equal(t.availableMenus.has(menuFor[channel]),false);
}
function runtime({accepted=true,declined=false,enabled=true,account='',deferFirstEntry=false,deferShares=false,failShares=false,attributionStatus,shareLifetime=60000}={}) {
  let definition,app,clock=1000,wall=1700000000000,shareSequence=0,entrySequence=0;
  const storage={token:account,share_tracking_instance_v1:'random-installation-only'};
  if(declined)storage.share_tracking_consent_choice_v1={accepted:false,explicit:true,version:'v1',notice};
  else if(accepted)storage.share_tracking_consent_choice_v1={accepted:true,explicit:true,version:'v1',notice};
  const entries=[],shares=[],shareCredentials=[],events=[],pending=[],menus=[],toasts=[],timers=new Map();
  const availableMenus=new Set();
  let nextTimer=0,completeFirstEntry;
  const schedule=(callback,delay)=>{const timer=++nextTimer;timers.set(timer,{callback,at:wall+delay});return timer;};
  const cancel=timer=>timers.delete(timer);
  const config={enabled,consent_version:'v1',privacy_notice:notice};
  const api={async request(suffix,method,body,credential){
    if(suffix==='/config')return config;
    if(suffix==='/entry'){
      entries.push(body);entrySequence++;
      const value={entry_token:'entry_'+entrySequence,session_id:'session_'+entrySequence,content_version:body.content_version||1,content_accessible:true,account:storage.token?42:0,attribution_status:attributionStatus,share_id:body.share_token?'incoming-share-id':undefined};
      if(deferFirstEntry&&entrySequence===1)return new Promise(resolve=>{completeFirstEntry=()=>resolve(value);});
      return value;
    }
    if(suffix==='/shares'){
      shares.push(body);shareCredentials.push(credential);const n=++shareSequence;
      if(failShares)throw Object.assign(Error('fixture share failure'),{statusCode:503,code:503});
      const value={share_id:'share_'+n,share_token:'token_'+n,expires_at:new Date(wall+shareLifetime).toISOString()};
      if(deferShares)return new Promise(resolve=>pending.push(()=>resolve(value)));
      return value;
    }
    if(suffix==='/events/batch'){events.push(...body.events);return{results:body.events.map(e=>({event_id:e.event_id,status:'accepted'}))};}
    throw Error('unexpected tracking endpoint '+suffix);
  }};
  class TestDate extends Date{constructor(...args){super(...(args.length?args:[wall]));}static now(){return wall;}}
  const wx={getPerformance:()=>({now:()=>clock}),getStorageSync:k=>storage[k],setStorageSync:(k,v)=>storage[k]=v,removeStorageSync:k=>delete storage[k],
    showShareMenu(o){menus.push({show:[...o.menus]});for(const menu of o.menus)availableMenus.add(menu);},
    hideShareMenu(o){menus.push({hide:[...o.menus]});for(const menu of o.menus)availableMenus.delete(menu);},
    getLaunchOptionsSync:()=>({scene:1001}),
    onNetworkStatusChange(){},showToast(options){toasts.push(options.title);},setBackgroundColor(){},getMenuButtonBoundingClientRect:()=>({top:24,height:32}),
    getSystemInfoSync:()=>({statusBarHeight:20,windowWidth:375}),request:o=>o.success({statusCode:200,data:{code:0,data:{list:[]}}}),env:{USER_DATA_PATH:'wxfile://usr'}};
  const sandbox={module:{exports:{}},require:n=>n==='./api'?api:require(path.join(root,'utils/tracking',n.slice(2))),wx,
    Page:d=>definition=d,App:d=>app=d,setInterval:()=>1,setTimeout:schedule,clearTimeout:cancel,Date:TestDate,Math,Promise,Uint8Array,console};
  vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/index.js'),'utf8'),sandbox);
  const adapter=sandbox.module.exports;adapter.install();sandbox.App({});app.onLaunch({});app.onShow({});
  const detail={id:21,name:'公开模板',description:'模板描述',preview_url:'https://static.example/first.jpg',images:['https://static.example/first.jpg','https://static.example/second.jpg'],is_free:true};
  function actual(name,ext='js'){
    const deps=new Proxy({}, {get:(_,key)=>{
      if(key==='templateGallery'||key==='templateImageURL')return require('../miniprogram/utils/templateBudget')[key];
      if(key==='resolveAssetPath'||key==='normalizeCosUrl')return x=>x;
      if(key==='prepareCloudImage')return async(_url,file)=>'wxfile://usr/'+file;
      if(key==='prepareShareCardImage')return async x=>'friend:'+x;
      if(key==='prepareCostEstimateShareImage')return async()=> 'friend:estimate-cover';
      if(key==='prepareTimelineShareImage')return async x=>'timeline:'+x;
      if(key==='getPageCache')return()=>detail;
      if(key==='getCachedDeviceFingerprint')return()=>'';
      if(key==='reportRequest')return async suffix=>suffix==='/config'?{enabled:true,house_enabled:true}:null;
      return()=>{};
    }});
    let code=fs.readFileSync(path.join(root,'pages',name+'.'+ext),'utf8');
    if(ext==='ts')code=ts.transpileModule(code,{compilerOptions:{module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2020}}).outputText;
    vm.runInNewContext(code,{exports:{},Page:sandbox.Page,require:n=>n.endsWith('costRegions')?require(path.join(root,'utils/costRegions.js')):deps,wx,
      getApp:()=>({globalData:{}}),console:{log(){},warn(){},error(){}},setTimeout,clearTimeout,Promise,Date,Math,Set});
    return make('pages/'+name,definition);
  }
  function make(route,wrapped){return{...wrapped,route,data:JSON.parse(JSON.stringify(wrapped.data||{})),setData(v,done){Object.assign(this.data,v);if(done)done.call(this);},selectComponent:()=>({checkAndShow:async()=>false})};}
  function custom(route='pages/index/index'){
    sandbox.Page({data:{contentReady:true,title:'Public page',cover:'local:first',query:'from=share'},
      getTimelineSharePayload(){return{title:this.data.title,imageUrl:this.data.cover,query:this.data.query};},
      onShareTimeline(){this.gestures=(this.gestures||0)+1;return this.getTimelineSharePayload();}});
    return make(route,definition);
  }
  function friendReader(){
    const route='pages/contentreader/contentreader';
    sandbox.Page({data:{contentReady:true,cover:'friend:preview'},
      getFriendSharePayload(){
        const {content_id,content_version}=this.__trackingOptions;
        return{title:'作品',imageUrl:this.data.cover,path:'/'+route+'?content_id='+content_id+'&content_version='+content_version};
      },
      onShareTimeline(){return{};}});
    return make(route,definition);
  }
  const indexes=channel=>shares.flatMap((share,index)=>share.channel===channel?[index]:[]);
  const drain=async()=>{for(let i=0;i<10;i++)await settle();};
  return{adapter,storage,entries,shares,shareCredentials,events,availableMenus,menus,toasts,actual,custom,friendReader,drain,
    resolveFirstEntry(){assert.ok(completeFirstEntry);completeFirstEntry();},
    async mount(page,options={}){page.onLoad(options);page.onShow();page.onReady();await drain();},
    async ready(page,channel='timeline'){await drain();assert.equal(page.data[readyFor[channel]],true,JSON.stringify(adapter.shareDiagnostics(page)));},
    advance(ms){clock+=ms;wall+=ms;},advanceWall(ms){wall+=ms;},timerDelays:()=>[...timers.values()].map(t=>t.at-wall),async tick(){adapter.getSDK().tick();await settle();},
    async runTimers(){for(const [key,value]of [...timers])if(value.at<=wall){timers.delete(key);value.callback();}await drain();},
    flush:()=>adapter.getSDK().flush(),
    prepared(channel){return indexes(channel).map(index=>({...shares[index],token:'token_'+(index+1),credential:shareCredentials[index]}));},
    resolve(channel,request=0){const index=indexes(channel)[request];assert.ok(pending[index]);pending[index]();},
    close(page){page.onUnload();},config,
  };
}
for(const ext of ['ts','js'])for(const [name,options]of[
  ['index/index',{}],['aicost/aicost',{}],['templatesquaredetails/templatesquaredetails',{id:'21'}],['report/landing',{}]
])test(`${ext} actual ${name}: first native timeline callback synchronously returns prepared token`,async()=>{
  const t=runtime(),page=t.actual(name,ext);await t.mount(page,{...options,st:'incoming-token'});await t.ready(page);
  await t.flush();
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,0,'preparation is not a gesture');
  const share=page.onShareTimeline();assert.equal(typeof share.then,'undefined');assert.match(share.query,/(?:^|&)st=token_\d+/);
  assert.equal(t.prepared('timeline').length,1);
  const [prepared]=t.prepared('timeline');
  assert.equal(prepared.prepared,true);assert.equal(prepared.parent_share_id,'incoming-share-id');
  assert.ok(share.query.endsWith('st='+prepared.token));
  assert.ok(t.availableMenus.has(menuFor.timeline));
  assert.equal(share.title,page.getTimelineSharePayload().title);assert.equal(share.imageUrl,page.getTimelineSharePayload().imageUrl);
  await t.flush();assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,1);
  const repeated=page.onShareTimeline();assert.equal(repeated.query,share.query);await t.flush();
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,2,'each actual callback is an intent, not delivery');
  t.close(page);
});
test('each channel shares its own prepared token and coalesces repeated preparation',async()=>{
  const t=runtime({deferShares:true}),page=t.custom();await t.mount(page);
  page.setData({title:'Updated title'});
  await t.drain();
  assert.ok(page.data.trackedFriendPending);
  for(const channel of channels) {
    assertUnavailable(t,page,channel);
    assert.equal(t.prepared(channel).length,1);
  }
  t.resolve('timeline');await t.ready(page);
  assertUnavailable(t,page,'app_message');
  assert.equal(t.availableMenus.has(menuFor.timeline),true);
  const timeline=page.onShareTimeline();
  assert.ok(timeline.query.endsWith('st='+t.prepared('timeline')[0].token));
  assert.equal(timeline.title,'Updated title');
  t.resolve('app_message');await t.ready(page,'app_message');
  assert.equal(t.availableMenus.has(menuFor.app_message),true);
  assert.ok(page.onShareAppMessage().path.endsWith('st='+t.prepared('app_message')[0].token));
  assert.equal(page.gestures,undefined);
  await t.flush();
  assert.equal(t.events.filter(event=>event.event_type==='share_intent').length,2);
  t.close(page);
});
test('content, expiry, account and consent boundaries never return a stale token',async()=>{
  const t=runtime(),page=t.custom();await t.mount(page);
  const first=page.onShareTimeline().query;
  page.setData({cover:'local:second',query:'image_ref=second'});await t.ready(page);
  const second=page.onShareTimeline();assert.notEqual(second.query,first);assert.equal(second.imageUrl,'local:second');
  t.advance(60001);page.onHide();page.onShow();await t.ready(page);
  assert.notEqual(page.onShareTimeline().query,second.query,'expired token is replaced');
  t.storage.token='different-account';await t.tick();await t.ready(page);
  const accountQuery=page.onShareTimeline().query;assert.notEqual(accountQuery,second.query);
  t.adapter.setConsent(false);for(const channel of channels)assertUnavailable(t,page,channel);
  t.adapter.setConsent(true);await t.ready(page);assert.notEqual(page.onShareTimeline().query,accountQuery);
  t.close(page);
});
test('late preparation after hide/reopen cannot replace the newer request metadata',async()=>{
  const t=runtime({deferShares:true}),page=t.custom();await t.mount(page);
  page.onHide();
  for(const channel of channels)assertUnavailable(t,page,channel);
  page.onShow();await t.drain();
  for(const channel of channels) {
    assert.equal(t.prepared(channel).length,2);
    t.resolve(channel,1);await t.ready(page,channel);
    const first=page[callbackFor[channel]]()[payloadFor[channel]];
    assert.ok(first.endsWith('st='+t.prepared(channel)[1].token));
    t.resolve(channel);await t.drain();
    assert.equal(page[callbackFor[channel]]()[payloadFor[channel]],first);
  }
  await t.flush();
  const shareIds=t.events.filter(event=>event.event_type==='share_intent').map(event=>event.share_id);
  assert.equal(shareIds.length,4);
  assert.ok(shareIds.every(id=>id==='share_3'||id==='share_4'),JSON.stringify(shareIds));
  t.close(page);
});
test('disabled or declined analytics closes both native menus and makes no tracking calls',async()=>{
  for(const options of [{enabled:false},{declined:true}]){
    const t=runtime(options),page=t.custom();await t.mount(page);
    for(const channel of channels)assertUnavailable(t,page,channel);
    assert.equal(t.entries.length,0);assert.equal(t.shares.length,0);
    assert.ok(!t.menus.some(m=>m.show?.length));t.close(page);
  }
});
test('share API failure closes both menus with a bounded diagnostic',async()=>{
  const t=runtime({failShares:true}),page=t.custom();await t.mount(page);
  for(const channel of channels)assertUnavailable(t,page,channel);
  const failure=t.adapter.shareDiagnostics(page);assert.equal(failure.stage,'share_prepare');assert.equal(failure.statusCode,503);
  assert.doesNotMatch(JSON.stringify(failure),/entry_|token_|random-installation/);
  assert.ok(!t.menus.some(m=>m.show?.length));t.close(page);
});

test('final card requires a token before offering either native sharing menu',async()=>{
  const t=runtime({failShares:true}),page=t.custom();await t.mount(page);
  assert.equal(page.onShareAppMessage().path,undefined);
  assert.equal(page.onShareTimeline().query,undefined);
  assert.equal(page.data.trackedFriendReady,false);
  assert.equal(page.data.trackedTimelineReady,false);
  assert.ok(t.menus.some(m=>m.hide?.includes('shareAppMessage')&&m.hide?.includes('shareTimeline')));
  assert.ok(!t.menus.some(m=>m.show?.length));
  t.close(page);
});

test('open page refreshes an expiring token before the next native share gesture',async()=>{
  const t=runtime(),page=t.custom();await t.mount(page);
  const first=channels.map(channel=>page[callbackFor[channel]]()[payloadFor[channel]]);
  t.advance(59000);await t.runTimers();
  for(const [index,channel] of channels.entries()){
    await t.ready(page,channel);
    assert.equal(t.prepared(channel).length,2);
    assert.notEqual(page[callbackFor[channel]]()[payloadFor[channel]],first[index]);
  }
  t.close(page);t.advance(60000);await t.runTimers();assert.equal(t.shares.length,4,'unload cancels both renewals');
});
test('a timed-out timeline token stays unavailable until explicit retry',async()=>{
  const t=runtime({deferShares:true}),page=t.custom();await t.mount(page);
  t.resolve('app_message');await t.ready(page,'app_message');
  t.advance(5999);await t.runTimers();
  assertUnavailable(t,page,'timeline');
  assert.notEqual(t.adapter.shareDiagnostics(page)?.code,'prepare_timeout');
  t.advance(1);await t.runTimers();
  assertUnavailable(t,page,'timeline');
  assert.equal(t.adapter.shareDiagnostics(page).code,'prepare_timeout');
  t.resolve('timeline');await t.drain();
  assertUnavailable(t,page,'timeline');
  assert.equal(t.prepared('timeline').length,1);
  await page.retryTrackedSharing();await t.drain();
  assert.equal(t.prepared('timeline').length,2);
  assert.equal(t.prepared('app_message').length,1,'a healthy friend token survives timeline retry');
  t.resolve('timeline',1);await t.ready(page);
  assert.ok(page.onShareTimeline().query.endsWith('st='+t.prepared('timeline')[1].token));
  t.close(page);
});
test('empty pure getter keeps unready content out of share preparation',async()=>{
  const t=runtime();
  const original=t.adapter.wrapPage({data:{contentReady:true},getFriendSharePayload(){return{};},getTimelineSharePayload(){return{};}});
  const empty={...original,route:'pages/index/index',data:{contentReady:true},setData(v,done){Object.assign(this.data,v);if(done)done.call(this);}};
  await t.mount(empty);assert.equal(t.shares.length,0);
  for(const channel of channels)assertUnavailable(t,empty,channel);
  t.close(empty);
});

test('identity changes between heartbeats cannot prepare with the previous account credential',async()=>{
  const t=runtime(),page=t.custom();await t.mount(page);
  t.storage.token='new-account';
  for(const channel of channels)assertUnavailable(t,page,channel);
  assert.equal(t.shares.length,2,'old context is invalidated before any share request');
  await t.tick();
  for(const channel of channels){
    await t.ready(page,channel);
    const [before,after]=t.prepared(channel);
    assert.notEqual(after.credential,before.credential);
    assert.ok(page[callbackFor[channel]]()[payloadFor[channel]].endsWith('st='+after.token));
  }
  t.close(page);
});
test('first consent configuration waits for public content readiness before entry',async()=>{
  const t=runtime();
  const wrapped=t.adapter.wrapPage({data:{contentReady:false},getTimelineSharePayload(){return{};}});
  const page={...wrapped,route:'pages/aicostshare/aicostshare',data:{contentReady:false},setData(v,done){Object.assign(this.data,v);if(done)done.call(this);}};
  await t.mount(page,{report_id:'a'.repeat(32)});assert.equal(t.entries.length,0);assert.equal(t.shares.length,0);t.close(page);
});

test('content and version rebinding replaces payload and entry metadata together',async()=>{
  const t=runtime(),page=t.custom('pages/contentreader/contentreader');page.data.query='content_id=first&content_version=1';
  await t.mount(page,{content_id:'first',content_version:1});const first=page.onShareTimeline().query;
  page.data.query='content_id=second&content_version=2';t.adapter.resolvePageOptions(page,{content_id:'second',content_version:2},false);await t.ready(page);
  const current=page.onShareTimeline().query;assert.notEqual(current,first);assert.match(current,/content_id=second&content_version=2&st=/);
  assert.equal(t.shares.at(-1).content_id,'second');assert.equal(t.shares.at(-1).content_version,2);t.close(page);
});
test('unrecognized entry attribution remains safely diagnosable without exposing credentials',async()=>{
  const t=runtime({attributionStatus:'expired_share'}),page=t.custom();await t.mount(page,{st:'secret-expired-token'});
  const diagnostic=t.adapter.shareDiagnostics(page);assert.equal(diagnostic.attribution_status,'expired_share');
  assert.doesNotMatch(JSON.stringify(diagnostic),/secret|entry_|token_|random-installation/);t.close(page);
});

test('production 30-day token expiry uses bounded checks without minting on each check',async()=>{
  const day=24*60*60*1000,t=runtime({shareLifetime:30*day}),page=t.custom();await t.mount(page);
  assert.equal(t.shares.length,2);assert.ok(t.timerDelays().every(delay=>delay>0&&delay<=day));
  for(let elapsed=1;elapsed<30;elapsed++){
    t.advanceWall(day);await t.runTimers();
    assert.equal(t.shares.length,2,'daily check reuses valid 30-day tokens');
    assert.ok(t.timerDelays().every(delay=>delay>0&&delay<=day));
  }
  t.advanceWall(day-1000);await t.runTimers();
  for(const channel of channels){
    await t.ready(page,channel);assert.equal(t.prepared(channel).length,2,'renew once per channel at expiry margin');
    assert.ok(page[callbackFor[channel]]()[payloadFor[channel]].endsWith('st='+t.prepared(channel)[1].token));
  }
  t.close(page);
});

test('copied prepared link confirms one intent without creating another Share',async()=>{
 const t=runtime({account:'account-b'}),page=t.custom();await t.mount(page);await t.ready(page);
 const before=t.shares.length,key='web-copy';
 const prepared=await t.adapter.prepareShare(page,{path:'/pages/index/index'},'app_message',key,false);
 assert.match(prepared.path,/st=token_/);assert.equal(t.shares.length,before+1);
 assert.equal(t.adapter.confirmPreparedShare(page,key,'app_message'),true);
 assert.equal(t.adapter.confirmPreparedShare(page,key,'app_message'),true);
 await t.flush();const id=t.adapter.getSDK().get(page).shareIds[key].id;
 assert.equal(t.events.filter(e=>e.event_type==='share_intent'&&e.share_id===id).length,1);
 assert.equal(t.shares.length,before+1);
 t.close(page);
});

test('作品首次打开时等待本页建联，建联前好友分享不可用',async()=>{
  const t=runtime({account:'designer-one',deferFirstEntry:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  assert.equal(t.entries.length,1);
  assert.equal(t.shares.length,0);
  assertUnavailable(t,page,'app_message');
  t.resolveFirstEntry();
  await t.ready(page,'app_message');
  assert.equal(t.entries.length,1,'只使用当前阅读会话');
  assert.equal(t.prepared('app_message').length,1);
  const [prepared]=t.prepared('app_message');
  assert.equal(prepared.credential,'entry_1');
  await t.flush();
  assert.ok(!t.events.some(event=>event.event_type==='share_intent'));
  assert.match(page.onShareAppMessage().path,/[?&]st=token_1$/);
  await t.flush();
  const intent=t.events.find(event=>event.event_type==='share_intent');
  assert.equal(intent?.session_id,'session_1');
  assert.equal(intent?.content_id,'content_one');
  t.close(page);
});

test('好友卡片请求期间切换账号、切换作品或撤回采集，丢弃旧请求返回的归因令牌',async()=>{
  for(const action of [
    t=>{t.storage.token='customer-two';},
    t=>{t.adapter.setConsent(false);},
    (t,page)=>t.adapter.resolvePageOptions(page,{content_id:'content_two',content_version:2},false),
  ]){
    const t=runtime({account:'designer-one',deferShares:true}),page=t.friendReader();
    await t.mount(page,{content_id:'content_one',content_version:1});
    assert.equal(t.prepared('app_message').length,1);
    action(t,page);
    t.resolve('app_message');await t.drain();
    assertUnavailable(t,page,'app_message');
    await t.flush();
    assert.ok(!t.events.some(event=>event.event_type==='share_intent'));
    t.close(page);
  }
});

test('作品访问建联先于好友卡片完成时，仍可交付同一作品的归因令牌',async()=>{
  const t=runtime({account:'designer-one',deferFirstEntry:true,deferShares:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  assert.equal(t.shares.length,0);
  t.resolveFirstEntry();await t.drain();
  assert.equal(t.entries.length,1);
  assert.equal(t.prepared('app_message').length,1);
  assertUnavailable(t,page,'app_message');
  assert.equal(page.data.trackedFriendPending,true);
  t.resolve('app_message');await t.ready(page,'app_message');
  const card=page.onShareAppMessage();
  assert.match(card.path,/content_id=content_one&content_version=1&st=token_1$/);
  assert.equal(typeof card.then,'undefined');
  assert.equal(page.data.trackedFriendPending,false);
  t.close(page);
});

test('原分享的访问建联尚未完成时，不另建失去父级归因的分享',async()=>{
  const t=runtime({account:'designer-one',deferFirstEntry:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1,st:'incoming-share'});
  assert.equal(t.entries.length,1);
  assert.equal(t.entries[0].share_token,'incoming-share');
  assert.equal(t.shares.length,0);
  assertUnavailable(t,page,'app_message');
  t.resolveFirstEntry();await t.ready(page,'app_message');
  assert.equal(t.entries.length,1);
  const [prepared]=t.prepared('app_message');
  assert.equal(prepared.parent_share_id,'incoming-share-id');
  assert.equal(prepared.credential,'entry_1');
  assert.match(page.onShareAppMessage().path,/[?&]st=token_1$/);
  t.close(page);
});

test('好友卡片预签一次，发送时使用最新封面且仅在回调时记意向',async()=>{
  const t=runtime({account:'designer-one',deferShares:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  assert.equal(t.prepared('app_message').length,1);
  assert.equal(t.prepared('app_message')[0].prepared,true);
  assertUnavailable(t,page,'app_message');
  page.setData({cover:'friend:full-cover'});
  t.resolve('app_message');await t.ready(page,'app_message');
  await t.flush();
  assert.ok(!t.events.some(event=>event.event_type==='share_intent'));
  page.setData({cover:'friend:recent-cover'});
  const card=page.onShareAppMessage();
  assert.match(card.path,/[?&]st=token_1$/);
  assert.equal(card.imageUrl,'friend:recent-cover');
  assert.equal(t.prepared('app_message').length,1);
  await t.flush();
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,1);
  t.close(page);
});

test('作品好友归因失败保留重试操作，关闭采集后不再签发或开放分享',async()=>{
  const t=runtime({account:'designer-one',failShares:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  assertUnavailable(t,page,'app_message');
  assert.equal(t.prepared('app_message').length,1,'直接调用没有凭证的回调不重试');
  await page.retryTrackedSharing();
  assert.match(t.toasts.at(-1),/分享暂不可用.*重试/);
  assertUnavailable(t,page,'app_message');
  assert.equal(t.prepared('app_message').length,2);
  t.adapter.setConsent(false);
  assert.equal(t.prepared('app_message').length,2,'撤回采集时同步观察回调不会继续签发卡片');
  await page.retryTrackedSharing();
  assert.match(t.toasts.at(-1),/开启访问分析/);
  assertUnavailable(t,page,'app_message');
  assert.equal(t.prepared('app_message').length,2);
  t.close(page);
});

test('作品好友归因超时拒绝迟到结果，重试拿到凭证才开放分享',async()=>{
  const t=runtime({account:'designer-one',deferShares:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  assert.equal(page.data.trackedFriendPending,true);
  t.advance(6000);await t.runTimers();
  assert.equal(page.data.trackedFriendPending,false);
  assertUnavailable(t,page,'app_message');
  assert.equal(t.adapter.shareDiagnostics(page).code,'prepare_timeout');
  t.resolve('app_message');await t.drain();
  await t.flush();
  assertUnavailable(t,page,'app_message');
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,0);
  const retry=page.retryTrackedSharing();await t.drain();
  assert.equal(t.prepared('app_message').length,2);
  assertUnavailable(t,page,'app_message');
  t.resolve('app_message',1);
  await retry;await t.ready(page,'app_message');
  const card=page.onShareAppMessage();
  assert.match(card.path,/[?&]st=token_2$/);
  assert.equal(card.imageUrl,'friend:preview');
  t.close(page);
});

test('internal tracking errors never leak a fallback reader card',async()=>{
  const t=runtime({account:'designer-one'}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  await t.ready(page,'app_message');
  const tracker=t.adapter.getSDK(),observe=tracker.observation;
  tracker.observation=()=>{throw Error('fixture tracking failure');};
  try{
    assert.deepEqual(Object.keys(page.onShareAppMessage()),[]);
    await t.flush();
    assert.ok(!t.events.some(event=>event.event_type==='share_intent'));
    assert.equal(t.prepared('app_message').length,1);
  }finally{
    tracker.observation=observe;
    t.close(page);
  }
});
