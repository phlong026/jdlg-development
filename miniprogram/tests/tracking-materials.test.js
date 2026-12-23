'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const root=path.join(__dirname,'../miniprogram');
const route='pages/contentreader/contentreader';
const settle=()=>new Promise(resolve=>setImmediate(resolve));
const material={content_id:'material_one',content_version:2,title:'已发布文章',status:'published',route_key:route,cover:{url:'/api/v1/miniprogram/tracking/media/image_one'}};
function runtime(token='account-a',contentAccess=true,resolveCover=async url=>'wxfile://tmp/'+url.split('/').at(-1)){
 const storage={token,device_fingerprint:'cached-login-device',userInfo:{id:7,nickname:'设计师',avatar:'https://cdn.example/avatar.png',token}},requests=[],navigations=[],toasts=[],signatures=[],capabilityCalls=[];let definition;
 const wx={getStorageSync:key=>storage[key],setStorageSync:(key,value)=>storage[key]=value,removeStorageSync:key=>delete storage[key],
 request:r=>requests.push(r),navigateTo:r=>navigations.push(r),showToast:r=>toasts.push(r),setBackgroundColor(){},stopPullDownRefresh(){}};
 const signer={generateRequestParams:(token,body,p,device)=>{signatures.push({token,body,path:p,device});return{token};},paramsToHeaders:x=>({...x,pass:'signed'})};
 const sandbox={wx,module:{exports:{}},require:()=>signer,Promise};
 vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/api.js'),'utf8'),sandbox);const api=sandbox.module.exports;
 const protectedMedia={resolveProtectedMediaURL:resolveCover};
 const mixin={wx,module:{exports:{}},require:name=>name.endsWith('/protected-media')?protectedMedia:api,Promise};vm.runInNewContext(fs.readFileSync(path.join(root,'utils/tracking/materials.js'),'utf8'),mixin);
 const tracking={consented:()=>false,refreshConfig:()=>Promise.resolve({enabled:false})};
 const phase3={workbenchAuthorization:async()=>({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }),workbenchContext:async()=>{capabilityCalls.push(storage.token);if(!contentAccess)throw Object.assign(new Error('forbidden'),{statusCode:403});return{enabled:true,can_manage:true,owners:['designer-7']};},mySharesContext:async()=>{throw Object.assign(new Error('forbidden'),{statusCode:403});}};
 vm.runInNewContext(fs.readFileSync(path.join(root,'pages/my/my.js'),'utf8'),{wx,exports:{},Page:value=>definition=value,Promise,Date,console:{log(){},warn(){},error(){}},
 require:name=>name.endsWith('/tracking/materials')?mixin.module.exports:name.endsWith('/tracking/index')?tracking:name.endsWith('/phase3-api')?phase3:name.endsWith('/parameter')?signer:name.endsWith('/asset')?{resolveAssetPath:x=>x}:{getCachedDeviceFingerprint:()=>'',generateDeviceFingerprint:async()=>'',cacheDeviceFingerprint(){}}});
 const page={...definition,data:JSON.parse(JSON.stringify(definition.data)),setData:value=>Object.assign(page.data,value)};
 const matching=()=>requests.filter(r=>r.url.includes('/tracking/materials'));
 return{page,storage,requests,navigations,toasts,signatures,capabilityCalls,matching,show:async()=>{page.onShow();await settle();},ok:(index,data)=>matching()[index].success({statusCode:200,data:{code:0,data}}),fail:(index,status=503)=>matching()[index].success({statusCode:status,data:{code:status}})};
}
test('existing My page loads signed published cards and opens the server-verified fixed reader version',async()=>{
 const t=runtime();await t.show();assert.equal(t.page.data.shareMaterialsState,'loading');assert.equal(t.matching().length,1);
 const r=t.matching()[0];assert.equal(r.header.token,'account-a');assert.equal(r.header.pass,'signed');
 assert.ok(t.signatures.some(s=>s.path==='/api/v1/miniprogram/tracking/materials?limit=20'&&s.device==='cached-login-device'));
 t.ok(0,{items:[material]});await settle();assert.equal(t.page.data.shareMaterialsState,'ready');assert.equal(t.page.data.shareMaterials[0].title,material.title);assert.equal(t.page.data.shareMaterials[0].coverURL,'wxfile://tmp/image_one');
 const click={currentTarget:{dataset:{id:material.content_id}}};t.page.openShareMaterial(click);t.page.openShareMaterial(click);assert.equal(t.matching().length,2);assert.equal(t.navigations.length,0);
 t.ok(1,material);await settle();assert.equal(t.navigations.length,1);assert.equal(t.navigations[0].url,'/'+route+'?content_id=material_one&content_version=2');
});
test('one failed share material cover leaves both cards and permits clearing only the current image',async()=>{
 const t=runtime('account-a',true,async url=>{
  if(url.endsWith('image_one'))throw new Error('missing cover');
  return 'wxfile://tmp/image_two';
 });
 await t.show();t.ok(0,{items:[material,{...material,content_id:'material_two',cover:{url:'/api/v1/miniprogram/tracking/media/image_two'}}]});await settle();
 assert.equal(t.page.data.shareMaterialsState,'ready');
 assert.deepEqual(Array.from(t.page.data.shareMaterials,item=>item.coverURL),['','wxfile://tmp/image_two']);
 const error=path=>({currentTarget:{dataset:{id:'material_two',path}}});
 t.page.onShareMaterialCoverError(error('wxfile://tmp/stale'));
 assert.equal(t.page.data.shareMaterials[1].coverURL,'wxfile://tmp/image_two');
 t.page.onShareMaterialCoverError(error('wxfile://tmp/image_two'));
 assert.equal(t.page.data.shareMaterials[1].coverURL,'');
 assert.equal(t.page.data.shareMaterials.length,2);
});
test('anonymous My page never requests private materials',async()=>{const t=runtime('');await t.show();assert.equal(t.matching().length,0);assert.equal(t.page.data.shareMaterialsState,'hidden');});
test('content capability denial never requests private materials',async()=>{const t=runtime('account-a',false);await t.show();assert.equal(t.capabilityCalls.length,1);assert.equal(t.matching().length,0);assert.equal(t.page.data.shareMaterialsState,'hidden');});
for(const status of [401,403,404])test('denied materials hide and clear cards: '+status,async()=>{const t=runtime();await t.show();t.fail(0,status);await settle();assert.equal(t.page.data.shareMaterialsState,'hidden');assert.equal(t.page.data.shareMaterials.length,0);});
test('network failure has retry and authorized empty state is distinct',async()=>{const t=runtime();await t.show();t.fail(0);await settle();assert.equal(t.page.data.shareMaterialsState,'error');t.page.refreshShareMaterials();t.ok(1,{items:[]});await settle();assert.equal(t.page.data.shareMaterialsState,'empty');});
test('list pagination retains authorized cards, and refresh clears stale revoked entries',async()=>{const t=runtime();await t.show();t.ok(0,{items:[material],next_cursor:material.content_id});await settle();t.page.refreshShareMaterials({currentTarget:{dataset:{more:true}}});assert.match(t.matching()[1].url,/cursor=material_one/);t.ok(1,{items:[{...material,content_id:'material_two'}]});await settle();assert.equal(t.page.data.shareMaterials.length,2);t.page.refreshShareMaterials();assert.equal(t.page.data.shareMaterials.length,0);t.ok(2,{items:[]});await settle();assert.equal(t.page.data.shareMaterialsState,'empty');});
test('revocation between listing and opening never navigates and reloads current authorization',async()=>{const t=runtime();await t.show();t.ok(0,{items:[material]});await settle();t.page.openShareMaterial({currentTarget:{dataset:{id:material.content_id}}});t.fail(1,404);await settle();assert.equal(t.navigations.length,0);assert.equal(t.matching().length,3);t.fail(2,403);await settle();assert.equal(t.page.data.shareMaterialsState,'hidden');});
for(const boundary of ['switch','logout','hide'])test('late private list response is discarded after '+boundary,async()=>{const t=runtime();await t.show();if(boundary==='hide')t.page.onHide();else{t.storage.token=boundary==='switch'?'account-b':'';t.page.loadUserData();}t.ok(0,{items:[material]});await settle();assert.equal(t.page.data.shareMaterials.length,0);});
for(const boundary of ['switch','hide'])test('late open response cannot navigate after '+boundary,async()=>{const t=runtime();await t.show();t.ok(0,{items:[material]});await settle();t.page.openShareMaterial({currentTarget:{dataset:{id:material.content_id}}});if(boundary==='hide')t.page.onHide();else{t.storage.token='account-b';await t.show();}t.ok(1,material);await settle();assert.equal(t.navigations.length,0);assert.equal(t.page.data.shareMaterials.length,0);});
test('new account list wins over an older account response',async()=>{const t=runtime();await t.show();t.storage.token='account-b';await t.show();t.ok(1,{items:[{...material,content_id:'material_two',title:'账户B'}]});await settle();t.ok(0,{items:[material]});await settle();assert.equal(t.page.data.shareMaterials[0].title,'账户B');});
test('unexpected target cannot redirect outside the registered reader',async()=>{const t=runtime();await t.show();t.ok(0,{items:[material]});await settle();t.page.openShareMaterial({currentTarget:{dataset:{id:material.content_id}}});t.ok(1,{...material,route_key:'pages/my/my'});await settle();assert.equal(t.navigations.length,0);});
test('My template provides visible title cover status empty/error/retry without creating a page',()=>{const s=fs.readFileSync(path.join(root,'pages/my/my.wxml'),'utf8');for(const value of ['可分享素材','item.title','item.coverURL','已发布','refreshShareMaterials','openShareMaterial','shareMaterialsState'])assert.ok(s.includes(value));const app=JSON.parse(fs.readFileSync(path.join(root,'app.json')));const pages=app.pages.concat(...app.subPackages.map(p=>p.pages.map(page=>p.root+'/'+page)));assert.equal(pages.filter(p=>p===route).length,1);});

test('reader provides the published target and prepares the share cover after the gallery preview is visible',async()=>{
 let definition,resolveRead,rejectRead;
 const wx={getStorageSync:()=>'',createOffscreenCanvas(){},getWindowInfo:()=>({windowWidth:375})};
 const api={ORIGIN:'https://api.jiadilingguang.com',ROOT:'/api/v1/miniprogram/tracking',resolveReaderOptions:async x=>x,mediaURL:x=>'https://api.jiadilingguang.com'+x,request:()=>new Promise((resolve,reject)=>{resolveRead=resolve;rejectRead=reject;})};
 const protectedMedia={resolveProtectedMediaURL:async url=>'wxfile://tmp/'+url.split('/').at(-1)};
 const articleDocument=require('../miniprogram/utils/article-document');
 const contentPresentation=require('../miniprogram/utils/content-presentation');
 const tracking={captureEntryValidity:()=>()=>true,resolvePageOptions(){},refreshConfig:async()=>({enabled:false}),consented:()=>false,block(){}};
 vm.runInNewContext(fs.readFileSync(path.join(root,route+'.js'),'utf8'),{Page:x=>definition=x,wx,exports:{},require:name=>name.endsWith('/tracking/index')?tracking:name.endsWith('/tracking/api')?api:name.endsWith('/protected-media')?protectedMedia:name.endsWith('/shareImage')?{prepareContentShareImage:async (_,timeline)=>timeline?'wxfile://square.jpg':'wxfile://chat.jpg',contentShareFallbackImage:()=>'/assets/share/fit.jpg'}:name.endsWith('/content-presentation')?contentPresentation:name.endsWith('/article-document')?articleDocument:{},Promise,Date,setTimeout,clearTimeout});
 const page={...definition,data:JSON.parse(JSON.stringify(definition.data)),setData(v,callback){Object.assign(this.data,v);if(callback)callback();}};
 page.onLoad({content_id:material.content_id,content_version:2});page.onShow();await settle();assert.equal(Object.keys(page.getFriendSharePayload()).length,0);
 resolveRead({content_id:material.content_id,version:2,title:material.title,body_format:'article_v2',body:JSON.stringify({schema:1,blocks:[{kind:'image',media_id:'image_one'}]}),cover:material.cover,media:[{media_id:'image_one',kind:'image',url:material.cover.url}]});await settle();
 const originalURL=api.ORIGIN+material.cover.url,previewURL=originalURL+'?variant=preview';
 const share=page.getFriendSharePayload();assert.equal(share.title,material.title);assert.equal(share.path,'/'+route+'?content_id=material_one&content_version=2');assert.equal(share.imageUrl,previewURL);
 assert.equal(page.data.presentationView.media[0].reader_url,previewURL);
 assert.equal(page.data.presentationView.media[0].original_url,originalURL);
 page.onContentVideoMetadata({type:'load',currentTarget:{dataset:{mediaId:'image_one',tracking:false}},detail:{}});await settle();
 assert.equal(page.getFriendSharePayload().imageUrl,'wxfile://chat.jpg');
 assert.equal(page.onShareTimeline().query,'content_id=material_one&content_version=2');
 assert.equal(page.onShareTimeline().imageUrl,'wxfile://square.jpg');
 page.loadContent();await settle();rejectRead(Object.assign(new Error('revoked'),{statusCode:410}));await settle();assert.equal(page.data.contentReady,false);assert.equal(page.data.content,null);assert.equal(Object.keys(page.getFriendSharePayload()).length,0);assert.equal(Object.keys(page.onShareTimeline()).length,0);
});

test('reader share metadata stays inside native share boundaries and video copy has a separate clipboard action',()=>{
 const source=fs.readFileSync(path.join(root,route+'.js'),'utf8');
 const template=fs.readFileSync(path.join(root,route+'.wxml'),'utf8');
 assert.match(source,/copyVideoCopy\(\)/);
 assert.match(source,/view\s*&&\s*view\.shareCopy/);
 assert.match(source,/view\s*&&\s*view\.momentsCopy/);
 assert.match(template,/bindtap="copyVideoCopy"/);
 assert.ok(template.includes('(teamReader || !managementPreview) && !isDocument'));
 assert.ok(template.includes('class="note-interaction-dock"'));
 assert.ok(template.includes('class="video-comment-sheet"'));
});

test('reader privacy choice stays explicit after content and moves settings to the settings page',()=>{
 const template=fs.readFileSync(path.join(root,route+'.wxml'),'utf8');
 assert.match(template,/wx:if="\{\{consentAvailable && consentChoicePending\}\}" class="notice"/);
 assert.doesNotMatch(template,/class="consent-settings"/,'访问分析入口已移出阅读页，统一走设置页');
 assert.ok(template.indexOf('class="article-paper"') < template.indexOf('class="notice"'), 'first consent choice belongs after readable content');
});

test('reader WXML uses evaluated conditions for loading error consent media and sharing visibility',()=>{
 const s=fs.readFileSync(path.join(root,route+'.wxml'),'utf8');
 const conditions=[...s.matchAll(/wx:(?:if|elif)="([^"]*)"/g)].map(m=>m[1]);
 assert.ok(conditions.length>=8);
 conditions.forEach(value=>assert.match(value,/^\{\{.+\}\}$/,'unbound WXML condition would be a truthy literal: '+value));
 assert.ok(s.includes('wx:if="{{loading}}"'));assert.ok(s.includes('wx:elif="{{error && !contentReady}}"'));
});

test('a pending cover never blocks opening a different authorized material', async () => {
  let resolveCover;
  const t = runtime('account-a', true, () => new Promise(resolve => { resolveCover = resolve; }));
  await t.show();
  t.ok(0, { items: [material, { ...material, content_id: 'material_two', cover: null }] });
  await settle();
  assert.equal(t.page.data.shareMaterials.length, 2);
  const opening = t.page.openShareMaterial({ currentTarget: { dataset: { id: 'material_two' } } });
  t.ok(1, { ...material, content_id: 'material_two' });
  await opening;
  assert.equal(t.navigations.length, 1);
  t.page.hideShareMaterials();
  resolveCover('wxfile://late');
  await settle();
  assert.equal(t.page.data.shareMaterials.length, 0);
});

test('pagination failure retains authorized materials and retries the same cursor', async () => {
  const t = runtime();
  await t.show();
  t.ok(0, { items: [material], next_cursor: 'next-sample' });
  await settle();
  const more = { currentTarget: { dataset: { more: true } } };
  t.page.refreshShareMaterials(more);
  t.fail(1);
  await settle();
  assert.equal(t.page.data.shareMaterials.length, 1);
  assert.equal(t.page.data.shareMaterialsCursor, 'next-sample');
  t.page.refreshShareMaterials(more);
  assert.equal(t.matching()[1].url, t.matching()[2].url);
  t.fail(2, 403);
  await settle();
  assert.equal(t.page.data.shareMaterialsState, 'hidden');
  assert.equal(t.page.data.shareMaterials.length, 0);
});

test('publishable catalogue opens exactly the selected fixed version for sharing, never shares the catalogue', async () => {
  const pagePath = 'pages/release/publishablematerials';
  const wxml = fs.readFileSync(path.join(root, pagePath + '.wxml'), 'utf8');
  const button = wxml.match(/<button[^>]+class="share-button"[^>]*>去分享<\/button>/)[0];
  for (const attr of ['catchtap="openMaterial"', 'data-id="{{item.content_id}}"', 'data-version="{{item.content_version}}"']) assert.ok(button.includes(attr), attr);
  assert.ok(!button.includes('open-type="share"'), 'only the authorized reader prepares native share metadata');
  const b = { ...material, content_id: 'material_two', content_version: 7, title: '第二个作品' };
  const navigations = [], calls = [], menus = [];
  let definition, reply = b, account = 'a';
  const wx = { getStorageSync: () => account, navigateTo: ({ url }) => navigations.push(url), showToast() {}, hideShareMenu: x => menus.push(...x.menus) };
  const api = { request: async (...args) => { calls.push(args); return typeof reply === 'function' ? reply() : reply; } };
  vm.runInNewContext(fs.readFileSync(path.join(root, pagePath + '.js'), 'utf8'), {
    Page: x => { definition = x; }, wx, require: name => name.endsWith('/tracking/api') ? api : {},
  });
  const page = { ...definition, refresh() {}, listScope: { account }, data: { items: [material, { ...b, content_version: 6 }, b], opening: '' }, setData(patch) { Object.assign(this.data, patch); } };
  page.onLoad();
  assert.deepEqual(menus, ['shareAppMessage', 'shareTimeline']);
  const click = version => page.openMaterial({ currentTarget: { dataset: { id: b.content_id, version } } });
  await click(7);
  assert.equal(calls[0][0], '/materials/material_two/versions/7');
  assert.equal(calls[0][1], 'GET');
  assert.equal(calls[0][4], true, 'the detail check requires authentication');
  assert.deepEqual(navigations, ['/pages/contentreader/contentreader?content_id=material_two&content_version=7']);
  assert.deepEqual({ ...page.onShareAppMessage({ from: 'menu' }) }, { title: '甲第灵光', path: '/pages/index/index', imageUrl: '/assets/share/home-chat.jpg' });
  for (const response of [material, { ...b, content_version: 8 }, { ...b, status: 'withdrawn' }, { ...b, route_key: 'pages/my/my' }, () => Promise.reject(new Error('403'))]) {
    reply = response;
    await click(7);
  }
  const count = calls.length;
  await click(0); await click(7.5); await click(99);
  assert.equal(calls.length, count);
  for (const invalidate of [() => { account = 'b'; }, () => page.onHide(), () => page.onUnload()]) {
    page.listScope = { account }; page.data.items = [material, b];
    let finish;
    reply = () => new Promise(resolve => { finish = resolve; });
    const pending = click(7);
    invalidate(); finish(b); await pending;
  }
  assert.equal(navigations.length, 1, 'revocation, malformed versions and stale responses must never navigate');
});

test('publishable catalogue discards stale account lists, pagination and protected cover completions', async () => {
  const requests = [], covers = [];
  let definition, account = 'a';
  const api = { mediaURL: x => x, request: url => new Promise((ok, fail) => requests.push({ url, ok, fail })) };
  const media = { resolveProtectedMediaURL: () => new Promise(ok => covers.push(ok)) };
  vm.runInNewContext(fs.readFileSync(path.join(root, 'pages/release/publishablematerials.js'), 'utf8'), {
    Page: x => { definition = x; }, wx: { getStorageSync: () => account, hideShareMenu() {} },
    require: name => name.endsWith('/protected-media') ? media : api,
  });
  const page = { ...definition, data: JSON.parse(JSON.stringify(definition.data)), setData(v) { Object.assign(this.data, v); } };
  const result = title => ({ items: [{ ...material, title }], next_cursor: 'more' });
  page.onLoad(); page.onShow();
  assert.equal(requests.length, 1, 'first show coalesces the initial list request');
  page.onHide(); account = 'b'; page.onShow();
  requests[1].ok(result('B')); await settle();
  requests[0].ok(result('A')); await settle();
  assert.equal(page.data.visibleItems[0].title, 'B');
  assert.equal(covers.length, 1, 'no cover requested for a discarded list');
  page.loadMore(); assert.ok(page.data.loadingMore);
  page.onHide(); account = 'a'; page.onShow();
  requests[3].ok(result('A')); await settle();
  requests[2].fail({ statusCode: 403 }); await settle();
  assert.equal(page.data.visibleItems[0].title, 'A');
  covers[1]('wxfile://A'); covers[0]('wxfile://B'); await settle();
  assert.equal(page.data.visibleItems[0].coverURL, 'wxfile://A', 'same material id and version must not reuse another account’s cover');
  assert.equal(page.data.loadingMore, false);
  page.loadMore(); requests[4].fail({ statusCode: 403 }); await settle();
  assert.equal(page.data.items.length, 0, 'revocation clears previously loaded rows');
  page.onShow(); page.onUnload(); requests[5].ok(result('late')); await settle();
  assert.equal(page.data.visibleItems.length, 0);
});
