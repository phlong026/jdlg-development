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

function fixture({ preview=false, deferred=false, failing=false, delayedEntry=false, entryTTL=3600000 }={}) {
  let now=1700000000000, sequence=0, nextTimer=0;
  const timers=new Map(), shares=[], entries=[], events=[], responses=[], entryReplies=[];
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
        session_id:'session',content_version:body.content_version,content_accessible:true,expires_at:new Date(now+entryTTL).toISOString(),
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
  let def;
  vm.runInNewContext(fs.readFileSync(path.join(root,route+'.js'),'utf8'),{...common,Page:d=>{def=d;},require:n=>
    n.endsWith('tracking/index')?adapter:n.endsWith('tracking/api')?api:n.endsWith('phase3-api')?{workbenchContext:async()=>({enabled:true,can_manage:true,owners:['owner']})}:
      n.endsWith('content-presentation')?require(path.join(root,'utils/content-presentation')):n.endsWith('shareImage')?require(path.join(root,'utils/shareImage')):{}});
  const shape=adapter.wrapPage(def),page={...shape,route,data:{...shape.data},setData(value,callback){Object.assign(this.data,value);if(callback)callback.call(this);}};
  const share=mode=>page.onShareAppMessage({target:{dataset:{shareMode:mode}}});
  return{page,adapter,entries,events,shares,responses,entryReplies,storage,share,recover(){failing=false;},
    async mount(){await adapter.refreshConfig();adapter.getSDK().appShow({});page.onLoad({...options,...(preview?{workbench_preview:'1'}:{})});page.onShow();page.onReady();await settle();await settle();assert.equal(page.data.readerShareControls,true);},
    async advance(ms){now+=ms;for(const [id,t] of [...timers])if(t.at<=now){timers.delete(id);t.fn();}await settle();},
    async eventTypes(){await adapter.getSDK().flush();return events.map(e=>e.event_type);},
  };
}

test('reader offers a preparation action before its distinct native send button',()=>{
  const source=fs.readFileSync(path.join(root,route+'.wxml'),'utf8');
  const panel=source.slice(source.indexOf('class="sender-share"'),source.indexOf('class="document-reader"'));
  const buttons=panel.match(/<button\b[^>]*>/g)||[];
  const prepare=buttons.find(x=>x.includes('bindtap="prepareReaderFriendCard"'));
  assert.ok(prepare);assert.doesNotMatch(prepare,/open-type/);
  assert.ok(buttons.some(x=>x.includes('open-type="share"')&&x.includes('data-share-mode="prepared"')));
  assert.ok(buttons.some(x=>x.includes('open-type="share"')&&x.includes('data-share-mode="plain"')));
});
for(const preview of [false,true])test('preparing is silent and sending reuses the confirmed fixed-version card, workbench='+preview,async()=>{
  const t=fixture({preview,deferred:true});await t.mount();const before=t.entries.length;
  const prepared=t.page.prepareReaderFriendCard();t.page.prepareReaderFriendCard();await settle();
  assert.equal(t.page.data.readerShareStatus,'preparing');assert.equal(t.shares.length,1);
  assert.equal(t.shares[0].prepared,true);assert.equal(t.shares[0].content_version,7);
  assert.equal(t.shares[0].parent_share_id,preview?undefined:'verified-parent');
  assert.ok(!(await t.eventTypes()).includes('share_intent'));
  t.responses.shift()();await prepared;assert.equal(t.page.data.readerShareStatus,'ready');
  if(preview){assert.equal(before,0);assert.equal(t.entries.length,1);assert.ok(!(await t.eventTypes()).includes('page_view'));}
  const card=t.share('prepared');
  assert.match(card.path,/[?&]st=token-1$/);assert.equal(card.title,'客户作品');assert.ok(card.imageUrl);
  if(card.promise){const fitted=await card.promise;assert.equal(fitted.path,card.path);}
  assert.equal(t.shares.length,1);assert.equal((await t.eventTypes()).filter(e=>e==='share_intent').length,1);
  const intent=t.events.find(e=>e.event_type==='share_intent');
  assert.equal(intent.share_id,'share-1');assert.equal(intent.content_version,7);assert.equal(intent.source_channel,'app_message');
});
test('cancel, timeout and stale late responses leave no tracked card or share intent',async()=>{
  for(const end of ['cancel','timeout','withdraw','account','different-version','hide']){
    const t=fixture({preview:true,deferred:true});await t.mount();
    const pending=t.page.prepareReaderFriendCard();await settle();
    if(end==='cancel')t.page.cancelReaderFriendPreparation();
    if(end==='timeout')await t.advance(6500);
    if(end==='withdraw')t.adapter.setConsent(false);
    if(end==='account')t.storage.token='different-account';
    if(end==='different-version')t.page.options={...t.page.options,content_version:'8'};
    if(end==='hide')t.page.onHide();
    t.responses[0]();await pending;
    assert.notEqual(t.page.data.readerShareStatus,'ready',end);
    const card=t.share('plain');assert.match(card.path,/untracked_share=1/);
    assert.equal(t.shares.length,1,end);assert.ok(!(await t.eventTypes()).includes('share_intent'),end);
  }
});
test('a failed preparation can be retried and an expired send gesture cannot mint a replacement or report an intent',async()=>{
  const t=fixture({preview:true});await t.mount();await t.page.prepareReaderFriendCard();
  assert.equal(t.page.data.readerShareStatus,'ready');
  await t.advance(60001);assert.notEqual(t.page.data.readerShareStatus,'ready');
  assert.match(t.share('prepared').path,/untracked_share=1/);assert.equal(t.shares.length,1);
  assert.ok(!(await t.eventTypes()).includes('share_intent'));
  await t.page.prepareReaderFriendCard();assert.equal(t.page.data.readerShareStatus,'ready');
  assert.match(t.share('prepared').path,/st=token-2/);
  const failed=fixture({preview:true,failing:true});await failed.mount();await failed.page.prepareReaderFriendCard();
  assert.equal(failed.page.data.readerShareStatus,'failed');
  assert.match(failed.share('plain').path,/untracked_share=1/);assert.ok(!(await failed.eventTypes()).includes('share_intent'));
  failed.recover();await failed.page.prepareReaderFriendCard();
  assert.equal(failed.page.data.readerShareStatus,'ready');
  assert.match(failed.share('prepared').path,/st=token-2/);
});

test('a public inbound card waits for its own entry and uses the verified parent on preparation',async()=>{
  const t=fixture({delayedEntry:true});
  await t.mount();
  const pending=t.page.prepareReaderFriendCard();
  await settle();
  assert.equal(t.page.data.readerShareStatus,'preparing');
  assert.equal(t.entries.length,1);
  assert.equal(t.entries[0].share_token,'inbound');
  assert.equal(t.shares.length,0);
  t.entryReplies.shift()();
  await pending;
  assert.equal(t.page.data.readerShareStatus,'ready');
  assert.equal(t.entries.length,1);
  assert.equal(t.shares[0].parent_share_id,'verified-parent');
  assert.ok(!(await t.eventTypes()).includes('share_intent'));
});

test('the explicit ordinary card remains available while preparing and after success',async()=>{
  for(const ready of [false,true]){
    const t=fixture({preview:true,deferred:true});
    await t.mount();
    const pending=t.page.prepareReaderFriendCard();await settle();
    if(ready){t.responses.shift()();await pending;}
    assert.match(t.share('plain').path,/[?&]untracked_share=1$/);
    if(!ready){t.responses.shift()();await pending;}
    assert.equal(t.page.data.readerShareStatus,'plain');
    assert.match(t.share('prepared').path,/[?&]untracked_share=1$/);
    assert.equal(t.shares.length,1);
    assert.deepEqual(await t.eventTypes(),[]);
  }
});

test('a ready card cannot survive a revoked grant, another account, another work, a new entry or credential expiration',async()=>{
  for(const change of ['revoke-and-grant','account','work','new-entry','expire-credential','cancel']){
    const t=fixture({preview:true,entryTTL:15000});await t.mount();
    await t.page.prepareReaderFriendCard();assert.equal(t.page.data.readerShareStatus,'ready');
    if(change==='revoke-and-grant'){t.adapter.setConsent(false);t.adapter.setConsent(true);}
    if(change==='account')t.storage.token='another-designer';
    if(change==='work')t.page.options={...t.page.options,content_id:'another_work'};
    if(change==='new-entry')t.adapter.resolvePageOptions(t.page,{...t.page.options},true);
    if(change==='expire-credential'){await t.advance(15001);assert.equal(t.page.data.readerShareStatus,'expired');}
    if(change==='cancel')t.page.cancelReaderFriendPreparation();
    const ordinary=t.share('prepared');
    assert.match(ordinary.path,/[?&]untracked_share=1$/,change);
    assert.doesNotMatch(ordinary.path,/[?&]st=/,change);
    assert.equal(t.shares.length,1,change);
    assert.deepEqual(await t.eventTypes(),[],change);
  }
});
