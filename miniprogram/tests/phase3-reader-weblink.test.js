'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
function runtime(prepare,clipboard,name='contentreader',options={}){let definition;const copied=[],requests=[],confirmations=[],toasts=[],navigations=[],storage={token:options.token===undefined?'account-b':options.token};
 const tracking={consented:()=>options.consented!==false,prepareShare:prepare,confirmPreparedShare:(...args)=>confirmations.push(args),splitPath:p=>({query:p.includes('st=')?{st:'opaque-share-b'}:{}})};
 const wx={getStorageSync:k=>storage[k],setClipboardData:o=>{copied.push(o.data);if(clipboard)clipboard(o);else if(o.success)o.success();},showToast({title}){toasts.push(title);},navigateTo({url}){navigations.push(url);}};
 vm.runInNewContext(fs.readFileSync(path.join(__dirname,'../miniprogram/pages/'+name+'/'+name+'.js'),'utf8'),{Page:d=>definition=d,wx,require:id=>id.includes('phase3-api')?{request:async(...args)=>{requests.push(args);if(options.requestError)throw options.requestError;return {web_url:args[0].includes('public-share-links')?'https://wxaurl.cn/public-no-tracking':'https://www.jiadilingguang.com/share/s/opaque-share-b'};}}:id.includes('tracking/index')?tracking:id.includes('article-document')?{renderArticleDocument(){}}:{},Promise,encodeURIComponent});
 const page={...definition,data:{...definition.data,contentReady:true,content:{title:'我的作品'},collection:{collection_id:'collection-one',version:2,title:'我的合集'}},options:{content_id:'content-one',content_version:'2',...options.query},entryGeneration:1,setData(o){Object.assign(this.data,o)}};return {page,storage,copied,requests,confirmations,toasts,navigations};
}
test('reader exchanges the SDK prepared actual-sharer token for own-domain URL',async()=>{const r=runtime(async()=>({path:'/reader?st=opaque-share-b'}));await r.page.copyWebLink();assert.equal(r.requests[0][2].share_token,'opaque-share-b');assert.equal(r.copied[0],'https://www.jiadilingguang.com/share/s/opaque-share-b');assert.equal(r.confirmations.length,1);});
test('reader never fabricates a URL when tracking preparation falls back',async()=>{const r=runtime(async()=>({path:'/reader'}));r.page.copyWebLink && (r.page.data.webLinkBusy=false);await r.page.copyWebLink();assert.equal(r.requests.length,0);assert.equal(r.copied.length,0);});
test('reader discards prepared link after account change',async()=>{let resolve;const r=runtime(()=>new Promise(done=>resolve=done));const pending=r.page.copyWebLink();r.storage.token='account-c';resolve({path:'/reader?st=opaque-share-b'});await pending;assert.equal(r.copied.length,0);assert.equal(r.requests.length,0);});

const tick=()=>new Promise(resolve=>setImmediate(resolve));
test('reader keeps copy busy until native clipboard confirms the same Share',async()=>{
 let clipboard,prepares=0;const r=runtime(async()=>{prepares++;return {path:'/reader?st=opaque-share-b'};},o=>clipboard=o);
 const first=r.page.copyWebLink();await tick();assert.equal(r.page.data.webLinkBusy,true);
 await r.page.copyWebLink();assert.equal(prepares,1);assert.equal(r.confirmations.length,0);
 clipboard.success();await first;assert.equal(r.confirmations.length,1);assert.equal(r.page.data.webLinkBusy,false);
});
test('clipboard failure never confirms a prepared Share',async()=>{
 const r=runtime(async()=>({path:'/reader?st=opaque-share-b'}),o=>o.fail({errMsg:'cancelled'}));
 await r.page.copyWebLink();assert.equal(r.confirmations.length,0);assert.equal(r.page.data.webLinkBusy,false);
});

test('collection shares a native-verified B token and never copies a late account link',async()=>{
 const t=runtime(async()=>({path:'/pages/collectionreader/collectionreader?st=opaque-share-b'}),null,'collectionreader');await t.page.copyWebLink();
 assert.equal(t.requests[0][2].share_token,'opaque-share-b');assert.equal(t.confirmations.length,1);
 let finish;const late=runtime(()=>new Promise(r=>finish=r),null,'collectionreader');const pending=late.page.copyWebLink();late.storage.token='other';finish({path:'/reader?st=opaque-share-b'});await pending;assert.equal(late.copied.length,0);
});
for (const name of ['contentreader', 'collectionreader']) {
 test(name+' reports unavailable sharing with analytics disabled, without copying a plain link',async()=>{
  let prepares=0;const r=runtime(async()=>{prepares++;return {path:'/reader?st=should-not-exist'};},null,name,{consented:false,token:''});
  await r.page.copyWebLink();
  assert.equal(prepares,0);assert.deepEqual(r.requests,[]);assert.deepEqual(r.copied,[]);
  assert.deepEqual(r.navigations,[]);assert.match(r.toasts[0],/访问分析/);
 });
 test(name+' asks the sharer to sign in to create a link',async()=>{
  const r=runtime(async()=>assert.fail('guest did not sign in'),null,name,{token:''});
  await r.page.copyWebLink();
  assert.deepEqual(r.requests,[]);assert.deepEqual(r.copied,[]);
  assert.deepEqual(r.navigations,['/pages/login/login']);
 });
 test(name+' signs a new link when opened from an old ordinary link',async()=>{
  let input;
  const r=runtime(async(_page,payload)=>{input=payload.path;return {path:input+'&st=opaque-share-b'};},null,name,{query:{untracked_share:'1'}});
  await r.page.copyWebLink();
  assert.doesNotMatch(input,/untracked_share/);
  assert.equal(r.requests[0][0],'/api/v1/miniprogram/tracking/share-entries');
  assert.equal(r.confirmations.length,1);
 });
}
