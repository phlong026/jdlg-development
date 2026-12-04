'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const root = path.resolve(__dirname, '../miniprogram');
const route = 'pages/contentreader/contentreader';
const options = {content_id:'customer_work', content_version:'7', st:'inbound'};
const settle = () => new Promise(resolve => setImmediate(resolve));

function fixture({ preview=false, deferred=false, failing=false, delayedEntry=false, legacy=false }={}) {
  let now=1700000000000, sequence=0, nextTimer=0;
  const timers=new Map(), shares=[], entries=[], events=[], responses=[], entryReplies=[], previewRequests=[];
  const storage={token:'designer',share_tracking_instance_v1:'fixture-instance',share_tracking_consent_choice_v1:{accepted:true,explicit:true,version:'v1',notice:'fixture notice'}};
  class TestDate extends Date { static now(){return now;} }
  const timer=(fn,ms)=>{const id=++nextTimer; timers.set(id,{fn,at:now+ms}); return id;};
  const wx={getStorageSync:k=>storage[k],setStorageSync:(k,v)=>storage[k]=v,removeStorageSync:k=>delete storage[k],
    getPerformance:()=>({now:()=>1000}),getWindowInfo:()=>({windowWidth:375,windowHeight:800}),showToast(){},showShareMenu(){},hideShareMenu(){}};
  const api={resolveReaderOptions:async v=>v,async request(suffix,method,body){
    if(suffix==='/config')return {enabled:true,consent_version:'v1',privacy_notice:'fixture notice'};
    if(suffix==='/entry'){
      entries.push(body);
      const receipt={entry_token:'credential-'+entries.length,account:42,route_key:body.route_key,content_id:body.content_id,
        session_id:'session',content_version:body.content_version,content_accessible:true,expires_at:new Date(now+3600000).toISOString(),
        share_id:body.share_token?'verified-parent':undefined};
      if(delayedEntry)return new Promise(resolve=>entryReplies.push(()=>resolve(receipt)));
      return receipt;
    }
    if(suffix==='/shares'){
      if(body.channel!=='app_message')return{share_id:'moments',share_token:'moments',expires_at:new Date(now+60000).toISOString()};
      shares.push(body);const n=++sequence;
      const reply=()=>({share_id:'share-'+n,share_token:'token-'+n,expires_at:new Date(now+60000).toISOString()});
      if(failing)throw Error('fixture unavailable');
      if(deferred)return new Promise(resolve=>responses.push(()=>resolve(reply())));
      return reply();
    }
    if(suffix==='/events/batch'){events.push(...body.events);return{results:body.events.map(e=>({event_id:e.event_id,status:'accepted'}))};}
    if(suffix.startsWith('/contents/'))return{owner_id:'owner',title:'客户作品',body:'正文',media:[]};
    throw Error(suffix);
  }};
  const common={wx,Date:TestDate,Promise,console,Math,setTimeout:timer,clearTimeout:id=>timers.delete(id),setInterval:()=>1};
  const adapterModule={exports:{}};
  vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/index.js'),'utf8'),{...common,module:adapterModule,require:n=>n==='./api'?api:require(path.join(root,'utils/tracking',n))});
  const adapter=adapterModule.exports;
  const workbench={
    WORKBENCH:'/api/v1/miniprogram/workbench',
    workbenchContext:async()=>({enabled:true,can_manage:true,owners:['owner']}),
    async request(endpoint){
      previewRequests.push(endpoint);
      assert.equal(storage.token,'designer');
      assert.equal(endpoint,this.WORKBENCH+'/contents/customer_work/versions/7');
      return {owner_id:'owner',title:'客户作品',body:'正文',media:[]};
    },
  };
  let def;
  vm.runInNewContext(fs.readFileSync(path.join(root,route+'.js'),'utf8'),{...common,Page:d=>{def=d;},require:n=>
    n.endsWith('tracking/index')?adapter:n.endsWith('tracking/api')?api:n.endsWith('phase3-api')?workbench:
      n.endsWith('content-presentation')?require(path.join(root,'utils/content-presentation')):n.endsWith('shareImage')?require(path.join(root,'utils/shareImage')):{}});
  const shape=adapter.wrapPage(def),page={...shape,route,data:{...shape.data},setData(value,callback){Object.assign(this.data,value);if(callback)callback.call(this);}};
  return {page,adapter,entries,events,shares,responses,entryReplies,storage,previewRequests,
    recover(){failing=false;},
    async mount(){
      await adapter.refreshConfig();
      adapter.getSDK().appShow({});
      page.onLoad({...options,...(preview?{workbench_preview:'1'}:{}),...(legacy?{st:undefined,untracked_share:'1'}:{})});
      page.onShow();page.onReady();
      for(let i=0;i<4;i++)await settle();
    },
    async advance(ms){now+=ms;for(const [id,t] of [...timers])if(t.at<=now){timers.delete(id);t.fn();}await settle();},
    async eventTypes(){await adapter.getSDK().flush();return events.map(e=>e.event_type);},
  };
}

for(const preview of [false,true])test('reader automatically prepares one fixed-version tracked friend card, preview='+preview,async()=>{
  const t=fixture({preview,deferred:true});await t.mount();
  assert.equal(t.previewRequests.length,preview?1:0);
  assert.equal(t.page.data.trackedFriendReady,false);
  assert.equal(t.page.data.trackedFriendPending,true);
  assert.equal(t.page.onShareAppMessage().path,undefined);
  assert.equal(t.shares.length,1);
  assert.equal(t.shares[0].prepared,true);assert.equal(t.shares[0].content_version,7);
  assert.equal(t.shares[0].parent_share_id,preview?undefined:'verified-parent');
  assert.ok(!(await t.eventTypes()).includes('share_intent'));
  t.responses.shift()();await settle();
  assert.equal(t.page.data.trackedFriendReady,true);
  const card=t.page.onShareAppMessage();
  assert.match(card.path,/[?&]st=token-1$/);assert.equal(card.title,'客户作品');assert.ok(card.imageUrl);
  assert.doesNotMatch(card.path,/workbench_preview|untracked_share/);
  assert.equal(t.shares.length,1);
  if(preview){
    assert.equal(t.entries.filter(entry=>entry.route_key===route).length,2);
    assert.ok(!(await t.eventTypes()).includes('page_view'));
  }
  assert.equal((await t.eventTypes()).filter(e=>e==='share_intent').length,1);
  const intent=t.events.find(e=>e.event_type==='share_intent');
  assert.equal(intent.share_id,'share-1');assert.equal(intent.content_version,7);assert.equal(intent.source_channel,'app_message');
  t.page.onUnload();
});

test('timeout, withdrawal, account change, version change or hide discard a pending card',async()=>{
  for(const end of ['timeout','withdraw','account','different-version','hide']){
    const t=fixture({preview:true,deferred:true});await t.mount();
    assert.equal(t.shares.length,1);
    if(end==='timeout')await t.advance(6500);
    if(end==='withdraw')t.adapter.setConsent(false);
    if(end==='account')t.storage.token='different-account';
    if(end==='different-version')t.page.options={...t.page.options,content_version:'8'};
    if(end==='hide')t.page.onHide();
    t.responses[0]();await settle();
    assert.equal(t.page.onShareAppMessage().path,undefined,end);
    assert.ok(!(await t.eventTypes()).includes('share_intent'),end);
    t.page.onUnload();
  }
});

test('failed preparation can be retried, and an expired card never leaves the reader',async()=>{
  const t=fixture({preview:true,failing:true});await t.mount();
  assert.equal(t.page.data.trackedFriendReady,false);
  assert.equal(t.page.onShareAppMessage().path,undefined);
  t.recover();await t.page.retryTrackedSharing();
  assert.match(t.page.onShareAppMessage().path,/[?&]st=token-2$/);
  await t.advance(60001);await settle();
  assert.notEqual(t.page.onShareAppMessage().path,'/'+route+'?content_id=customer_work&content_version=7&st=token-2');
  t.page.onUnload();
});

test('an inbound card waits for its verified parent before preparing a new card',async()=>{
  const t=fixture({delayedEntry:true});await t.mount();
  assert.equal(t.shares.length,0);
  assert.equal(t.page.onShareAppMessage().path,undefined);
  t.entryReplies[0]();await settle();
  assert.equal(t.shares[0].parent_share_id,'verified-parent');
  assert.match(t.page.onShareAppMessage().path,/[?&]st=token-1$/);
  t.page.onUnload();
});

test('a historical ordinary link stays readable and can only be shared with a newly signed card',async()=>{
  const t=fixture({legacy:true});await t.mount();
  assert.equal(t.page.data.contentReady,true);
  assert.equal(t.adapter.getSDK().get(t.page),undefined,'opening the legacy link is never observed');
  assert.equal(t.entries.length,0);
  await t.page.retryTrackedSharing();
  assert.equal(t.shares[0].parent_share_id,undefined);
  const card=t.page.onShareAppMessage();
  assert.match(card.path,/[?&]st=token-1$/);assert.doesNotMatch(card.path,/untracked_share/);
  assert.ok(!(await t.eventTypes()).includes('page_view'));
  t.page.onUnload();
});
