'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const ts=require('./report-runtime')('typescript');
const root=path.join(__dirname,'../miniprogram');
const settle=()=>new Promise(resolve=>setImmediate(resolve));
const notice='Optional public visit analytics, account nickname and avatar for authorized operators.';
function runtime({accepted=true,declined=false,enabled=true,account='',deferFirstEntry=false,deferShares=false,failShares=false,attributionStatus,shareLifetime=60000}={}) {
  let definition,app,clock=1000,wall=1700000000000,shareSequence=0,entrySequence=0;
  const storage={token:account,share_tracking_instance_v1:'random-installation-only'};
  if(declined)storage.share_tracking_consent_choice_v1={accepted:false,explicit:true,version:'v1',notice};
  else if(accepted)storage.share_tracking_consent_choice_v1={accepted:true,explicit:true,version:'v1',notice};
  const entries=[],shares=[],events=[],pending=[],menus=[],toasts=[],timers=new Map();
  let nextTimer=0,completeFirstEntry;
  const schedule=(callback,delay)=>{const timer=++nextTimer;timers.set(timer,{callback,at:wall+delay});return timer;};
  const cancel=timer=>timers.delete(timer);
  const config={enabled,consent_version:'v1',privacy_notice:notice};
  const api={async request(suffix,method,body){
    if(suffix==='/config')return config;
    if(suffix==='/entry'){
      entries.push(body);entrySequence++;
      const value={entry_token:'entry_'+entrySequence,session_id:'session_'+entrySequence,content_version:body.content_version||1,content_accessible:true,account:storage.token?42:0,attribution_status:attributionStatus,share_id:body.share_token?'incoming-share-id':undefined};
      if(deferFirstEntry&&entrySequence===1)return new Promise(resolve=>{completeFirstEntry=()=>resolve(value);});
      return value;
    }
    if(suffix==='/shares'){
      shares.push(body);const n=++shareSequence;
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
    showShareMenu:o=>menus.push({show:[...o.menus]}),hideShareMenu:o=>menus.push({hide:[...o.menus]}),getLaunchOptionsSync:()=>({scene:1001}),
    onNetworkStatusChange(){},showToast(options){toasts.push(options.title);},setBackgroundColor(){},getMenuButtonBoundingClientRect:()=>({top:24,height:32}),
    getSystemInfoSync:()=>({statusBarHeight:20,windowWidth:375}),request:o=>o.success({statusCode:200,data:{code:0,data:{list:[]}}}),env:{USER_DATA_PATH:'wxfile://usr'}};
  const sandbox={module:{exports:{}},require:n=>n==='./api'?api:require(path.join(root,'utils/tracking',n.slice(2))),wx,
    Page:d=>definition=d,App:d=>app=d,setInterval:()=>1,setTimeout:schedule,clearTimeout:cancel,Date:TestDate,Math,Promise,Uint8Array,console};
  vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/index.js'),'utf8'),sandbox);
  const adapter=sandbox.module.exports;adapter.install();sandbox.App({});app.onLaunch({});app.onShow({});
  const detail={id:21,name:'公开模板',description:'模板描述',preview_url:'https://static.example/first.jpg',images:['https://static.example/first.jpg','https://static.example/second.jpg'],is_free:true};
  function actual(name,ext='js'){
    const deps=new Proxy({}, {get:(_,key)=>{
      if(key==='resolveAssetPath'||key==='normalizeCosUrl')return x=>x;
      if(key==='prepareCloudImage')return async(_url,file)=>'wxfile://usr/'+file;
      if(key==='prepareShareCardImage')return async x=>'friend:'+x;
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
  function friendReader(coverPending=Promise.resolve()){
    const route='pages/contentreader/contentreader';
    const friendPayload=()=>({title:'作品',path:'/'+route+'?content_id=content_one&content_version=1'});
    sandbox.Page({data:{contentReady:true},
      onShareAppMessage(){const value=friendPayload();return {...value,promise:coverPending.then(()=>({...value,imageUrl:'friend:cover'}))};},
      onShareTimeline(){return{};}});
    return make(route,definition);
  }
  return{adapter,storage,entries,shares,events,pending,menus,toasts,actual,custom,friendReader,
    resolveFirstEntry(){assert.ok(completeFirstEntry);completeFirstEntry();},
    async mount(page,options={}){page.onLoad(options);page.onShow();page.onReady();for(let i=0;i<10;i++)await settle();},
    async ready(page){for(let i=0;i<10;i++){await settle();if(adapter.getSDK().get(page)?.timelineStatus==='ready')return;}},
    advance(ms){clock+=ms;wall+=ms;},advanceWall(ms){wall+=ms;},timerDelays:()=>[...timers.values()].map(t=>t.at-wall),async tick(){adapter.getSDK().tick();await settle();},
    async runTimers(){for(const [key,value]of [...timers])if(value.at<=wall){timers.delete(key);value.callback();}for(let i=0;i<10;i++)await settle();},
    flush:()=>adapter.getSDK().flush(),resolve(index=0){assert.ok(pending[index]);pending[index]();},
    close(page){page.onUnload();},config,
  };
}
for(const ext of ['ts','js'])for(const [name,options]of[
  ['index/index',{}],['aicost/aicost',{}],['templatesquaredetails/templatesquaredetails',{id:'21'}],['report/landing',{}]
])test(`${ext} actual ${name}: first native timeline callback synchronously returns prepared token`,async()=>{
  const t=runtime(),page=t.actual(name,ext);await t.mount(page,{...options,st:'incoming-token'});await t.ready(page);
  const state=t.adapter.getSDK().get(page);
  assert.equal(state.timelineStatus,'ready',JSON.stringify(t.adapter.shareDiagnostics(page)));
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,0,'preparation is not a gesture');
  const share=page.onShareTimeline();assert.equal(typeof share.then,'undefined');assert.match(share.query,/(?:^|&)st=token_\d+/);
  assert.ok(t.shares.every(s=>s.prepared===true));assert.equal(t.shares.at(-1).parent_share_id,'incoming-share-id');
  assert.equal(share.title,page.getTimelineSharePayload().title);assert.equal(share.imageUrl,page.getTimelineSharePayload().imageUrl);
  await t.flush();assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,1);
  const repeated=page.onShareTimeline();assert.equal(repeated.query,share.query);await t.flush();
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,2,'each actual callback is an intent, not delivery');
  t.close(page);
});
test('one pending request prepares the same payload; payload and metadata use the same key',async()=>{
  const t=runtime({deferShares:true}),page=t.custom();await t.mount(page);
  const payload=page.getTimelineSharePayload(),a=t.adapter.preheatTimelineShare(page,payload),b=t.adapter.preheatTimelineShare(page,payload);
  assert.equal(a,b);assert.equal(t.shares.length,1);assert.equal(page.gestures,undefined);
  assert.ok(t.menus.some(m=>m.hide?.includes('shareTimeline')),'native menu waits for synchronous payload');
  t.resolve();await a;await t.ready(page);
  const state=t.adapter.getSDK().get(page),key=JSON.stringify(payload);
  assert.ok(state.shareCache[key]);assert.ok(state.shareIds[key]);assert.match(page.onShareTimeline().query,/st=token_1/);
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
  t.adapter.setConsent(false);assert.doesNotMatch(page.onShareTimeline().query,/(?:^|&)st=/);
  t.adapter.setConsent(true);await t.ready(page);assert.notEqual(page.onShareTimeline().query,accountQuery);
  t.close(page);
});
test('late preparation after hide/reopen cannot replace the newer request metadata',async()=>{
  const t=runtime({deferShares:true}),page=t.custom();await t.mount(page);
  page.onHide();page.onShow();await settle();assert.equal(t.shares.length,2);
  t.resolve(1);await t.ready(page);const newest=page.onShareTimeline().query;
  t.resolve(0);await settle();assert.equal(page.onShareTimeline().query,newest);
  const state=t.adapter.getSDK().get(page),key=JSON.stringify(page.getTimelineSharePayload());assert.equal(state.shareIds[key].id,'share_2');
  t.close(page);
});
test('disabled or declined analytics keeps normal business sharing and makes no tracking calls',async()=>{
  for(const options of [{enabled:false},{declined:true}]){
    const t=runtime(options),page=t.custom();await t.mount(page);
    assert.equal(page.onShareTimeline().query,'from=share');assert.equal(t.entries.length,0);assert.equal(t.shares.length,0);
    assert.ok(t.menus.some(m=>m.show?.includes('shareTimeline')));t.close(page);
  }
});
test('share API failure restores ordinary sharing with a bounded diagnostic',async()=>{
  const t=runtime({failShares:true}),page=t.custom();await t.mount(page);
  assert.equal(page.onShareTimeline().query,'from=share');
  const failure=t.adapter.shareDiagnostics(page);assert.equal(failure.stage,'share_prepare');assert.equal(failure.statusCode,503);
  assert.doesNotMatch(JSON.stringify(failure),/entry_|token_|random-installation/);
  assert.ok(t.menus.some(m=>m.show?.includes('shareTimeline')));t.close(page);
});

test('open page refreshes an expiring token before the next native share gesture',async()=>{
  const t=runtime(),page=t.custom();await t.mount(page);const first=page.onShareTimeline().query;
  t.advance(59000);await t.runTimers();await t.ready(page);
  assert.equal(t.shares.length,2);assert.notEqual(page.onShareTimeline().query,first);
  t.close(page);t.advance(60000);await t.runTimers();assert.equal(t.shares.length,2,'unload cancels renewal');
});
test('slow preparation restores the native timeline menu and rejects a late token',async()=>{
  const t=runtime({deferShares:true}),page=t.custom();await t.mount(page);
  t.advance(1801);await t.runTimers();
  assert.equal(t.adapter.getSDK().get(page).timelineStatus,'fallback');
  assert.equal(t.adapter.shareDiagnostics(page).code,'prepare_timeout');
  assert.ok(t.menus.at(-1).show?.includes('shareTimeline'));
  t.resolve();await settle();assert.equal(t.adapter.getSDK().get(page).shareIds[JSON.stringify(page.getTimelineSharePayload())],undefined);
  t.close(page);
});
test('empty pure getter keeps unready content out of share preparation',async()=>{
  const t=runtime();
  const original=t.adapter.wrapPage({data:{contentReady:true},getTimelineSharePayload(){return{};},onShareTimeline(){return{};}});
  const empty={...original,route:'pages/index/index',data:{contentReady:true},setData(v,done){Object.assign(this.data,v);if(done)done.call(this);}};
  await t.mount(empty);assert.equal(t.shares.length,0);assert.deepEqual(Object.keys(empty.onShareTimeline()),[]);t.close(empty);
});

test('identity changes between heartbeats cannot prepare with the previous account credential',async()=>{
  const t=runtime(),page=t.custom();await t.mount(page);const initialShares=t.shares.length;
  t.storage.token='new-account';assert.equal(page.onShareTimeline().query,'from=share');
  assert.equal(t.shares.length,initialShares,'old context is invalidated before any share request');
  await t.tick();await t.ready(page);assert.equal(t.shares.length,initialShares+1);
  assert.match(page.onShareTimeline().query,/st=token_2/);t.close(page);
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
  assert.equal(t.shares.length,1);assert.ok(t.timerDelays().every(delay=>delay>0&&delay<=day));
  t.advanceWall(day);await t.runTimers();assert.equal(t.shares.length,1,'daily check reuses valid 30-day token');
  assert.ok(t.timerDelays().every(delay=>delay>0&&delay<=day));
  t.advanceWall(29*day-1000);await t.runTimers();await t.ready(page);assert.equal(t.shares.length,2,'renew once at expiry margin');
  assert.match(page.onShareTimeline().query,/st=token_2/);t.close(page);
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

test('作品首次打开后立即转发，阅读访问建联未返回也能生成带归因令牌的好友卡片',async()=>{
  const t=runtime({account:'designer-one',deferFirstEntry:true});
  const page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  assert.equal(t.entries.length,1);
  assert.equal(t.adapter.getSDK().get(page).entryReady,false);
  const shared=await page.onShareAppMessage().promise;
  assert.equal(t.entries.length,2);
  assert.equal(t.shares.length,1);
  assert.match(shared.path,/[?&]st=token_1$/);
  await t.flush();
  const intent=t.events.find(event=>event.event_type==='share_intent');
  assert.equal(intent?.session_id,'session_2','转发意向用实际建联的会话');
  assert.equal(intent?.content_id,'content_one');
  t.resolveFirstEntry();
  await settle();
  t.close(page);
});

test('好友卡片请求期间切换账号、切换作品或撤回采集，丢弃旧请求返回的归因令牌',async()=>{
  for(const action of [
    t=>{t.storage.token='customer-two';},
    t=>{t.adapter.setConsent(false);},
    (t,page)=>{
      page.__trackingOptions={content_id:'content_two',content_version:2};
      page.setData({contentReady:true});
    },
  ]){
    const t=runtime({account:'designer-one',deferFirstEntry:true,deferShares:true});
    const page=t.friendReader();
    await t.mount(page,{content_id:'content_one',content_version:1});
    const result=page.onShareAppMessage().promise;
    await settle();
    assert.equal(t.shares.length,1);
    action(t,page);
    t.resolve();
    assert.doesNotMatch((await result).path,/[?&]st=/);
    assert.equal(t.events.some(event=>event.event_type==='share_intent'),false);
    t.resolveFirstEntry();
    await settle();
    t.close(page);
  }
});

test('作品访问建联先于好友卡片完成时，仍可交付同一作品的归因令牌',async()=>{
  const t=runtime({account:'designer-one',deferFirstEntry:true,deferShares:true});
  const page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  const result=page.onShareAppMessage().promise;
  await settle();
  assert.equal(t.shares.length,1);
  t.resolveFirstEntry();
  await settle();
  assert.equal(t.adapter.getSDK().get(page).entryReady,true);
  t.resolve();
  assert.match((await result).path,/[?&]st=token_1$/);
  t.close(page);
});

test('原分享的访问建联尚未完成时，不另建失去父级归因的分享',async()=>{
  const t=runtime({account:'designer-one',deferFirstEntry:true});
  const page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1,st:'incoming-share'});
  const earlyShare=await page.onShareAppMessage().promise;
  assert.equal(t.entries.length,1);
  assert.equal(t.shares.length,0);
  assert.doesNotMatch(earlyShare.path,/[?&]st=/);
  t.resolveFirstEntry();
  await settle();
  const readyShare=await page.onShareAppMessage().promise;
  assert.equal(t.shares[0].parent_share_id,'incoming-share-id');
  assert.match(readyShare.path,/[?&]st=token_1$/);
  t.close(page);
});

test('作品好友分享点击后并行获取归因和封面，一次手势只创建一条分享',async()=>{
  let coverReady;
  const coverPending=new Promise(resolve=>{coverReady=resolve;});
  const t=runtime({account:'designer-one',deferShares:true}),page=t.friendReader(coverPending);
  await t.mount(page,{content_id:'content_one',content_version:1});
  assert.equal(t.shares.length,0,'浏览作品不创建分享');
  const shared=page.onShareAppMessage();
  await settle();
  assert.equal(t.shares.length,1,'归因发起无需等待封面');
  assert.equal(t.shares[0].prepared,false);
  t.resolve();
  coverReady();
  const withCover=await shared.promise;
  assert.match(withCover.path,/[?&]st=token_1$/);
  assert.equal(withCover.imageUrl,'friend:cover');
  assert.equal(t.shares.length,1);
  await t.flush();
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,1);
  t.close(page);
});

test('作品好友归因失败提示普通卡片，允许下次手势重试；明确关闭时只保留普通分享', async()=>{
  const t=runtime({account:'designer-one',failShares:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  const failed=await page.onShareAppMessage().promise;
  assert.match(failed.path, /[?&]untracked_share=1(?:&|$)/);
  assert.doesNotMatch(failed.path,/[?&]st=/);
  assert.match(t.toasts.at(-1),/普通分享.*重试/);
  await page.onShareAppMessage().promise;
  assert.equal(t.shares.length,2);
  t.adapter.setConsent(false);
  const plain=await page.onShareAppMessage().promise;
  assert.match(plain.path, /[?&]untracked_share=1(?:&|$)/);
  assert.doesNotMatch(plain.path,/[?&]st=/);
  assert.equal(t.shares.length,2);
  t.close(page);
});

test('作品好友归因超时后保留已经生成的封面，迟到结果不记录分享意向，下次正常重试',async()=>{
  const t=runtime({account:'designer-one',deferShares:true}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  const shared=page.onShareAppMessage();
  await settle();
  t.advance(2601);
  await t.runTimers();
  const ordinary=await shared.promise;
  assert.match(shared.path, /[?&]untracked_share=1(?:&|$)/);
  assert.match(ordinary.path, /[?&]untracked_share=1(?:&|$)/);
  assert.equal(ordinary.imageUrl,'friend:cover');
  assert.doesNotMatch(ordinary.path,/[?&]st=/);
  t.resolve();
  await settle();
  await t.flush();
  assert.equal(t.events.filter(e=>e.event_type==='share_intent').length,0);
  const retry=page.onShareAppMessage();
  await settle();
  t.resolve(1);
  assert.match((await retry.promise).path,/[?&]st=token_2$/);
  t.close(page);
});

test('a reader tracking failure still returns the original share cover',async()=>{
  const t=runtime({account:'designer-one'}),page=t.friendReader();
  await t.mount(page,{content_id:'content_one',content_version:1});
  const tracker=t.adapter.getSDK(),observe=tracker.observation;
  tracker.observation=()=>{throw Error('fixture tracking failure');};
  try{
    const card=await page.onShareAppMessage().promise;
    assert.equal(card.imageUrl,'friend:cover');
    assert.match(card.path,/content_id=content_one&content_version=1&untracked_share=1$/);
    assert.equal(t.shares.length,0);
  }finally{
    tracker.observation=observe;
    t.close(page);
  }
});
