'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
const root=path.join(__dirname,'../miniprogram/pages/sharevisits');
const source=()=>fs.readFileSync(path.join(root,'sharevisits.ts'),'utf8').replace(/^\/\/ @ts-nocheck\n/,'').replace(/\nexport {};\n?$/,'\n');
function runtime(items,stubs){
 stubs=stubs||{};
 let definition;const navigation=[], dialogs=[], toasts=[];
 const apiStub=Object.assign({workbenchAuthorization:async()=>({allowed:true,status:'active'}),listMyShares:async()=>({items}),listMyVisitors:async(query)=>({items:(stubs.__visitors||[]).filter(v=>!query.q||(v.nickname||'').includes(query.q))}),listMyContentStats:async()=>({items:[]}),listMyVisitorEntries:async()=>({items:[]})},stubs);
 vm.runInNewContext(source(),{Page:o=>definition=o,wx:{getStorageSync:()=> 'login-token',hideShareMenu(){},navigateTo:o=>navigation.push(o.url),showModal:o=>dialogs.push(o),showToast:o=>toasts.push(o)},require:id=>id.endsWith('/visitor-presentation')?require(path.join(root,'visitor-presentation')):apiStub,Promise,Date,Number,String,encodeURIComponent,setTimeout,clearTimeout,console});
 const page={...definition,data:structuredClone(definition.data),setData(value){Object.assign(this.data,value)}};
 return {page,navigation,dialogs,toasts};
}
function myVisitor(key,nick,level,views){return{visitor_key:key,nickname:nick,intent:{level},page_views:views,last_visit:'2026-10-27T02:00:00Z',visible_ms:65000};}

test('share rows translate status and channel without exposing raw values',async()=>{
 const {page}=runtime([
  {share_id:'friend',status:'published',channel:'app_message',visitor_count:2,page_views:3,created_at:'2026-10-27T01:00:00Z',last_visit:'2026-10-27T02:00:00Z'},
  {share_id:'timeline',status:'published',channel:'timeline',visitor_count:0,page_views:0,created_at:'2026-10-27T01:00:00Z'},
  {share_id:'revoked',revoked:true,status:'published',channel:'server_internal',visitor_count:0,page_views:0},
  {share_id:'invalid-version',status:'expired',expires_at:'2099-10-27T01:00:00Z',visitor_count:0,page_views:0},
  {share_id:'expired-share',status:'published',expires_at:'2000-10-27T01:00:00Z',visitor_count:0,page_views:0},
 ]);
 page._token='login-token';page._epochShares=1;await page.loadShares(true,1);
assert.deepEqual(page.data.items.map(item=>[item.status_text,item.channel_text,item.has_visits]),[
  ['分享中','微信好友',true],['分享中','朋友圈',false],['已撤回','分享方式未记录',false],
  ['内容版本已失效','分享方式未记录',false],['分享已过期','分享方式未记录',false],
 ]);
});

test('客户Tab聚合榜映射意向标签与时长，且他人不出现',async()=>{
 const visitors=[myVisitor('u:77','陈丽芬','high',2),myVisitor('a:anon','','unknown',0)];
 const {page}=runtime([],{__visitors:visitors,listMyVisitors:async(query)=>{console.log('STUB q=', JSON.stringify(query && query.q)); return {items:(function(){const f=visitors.filter(v=>!query.q||(v.nickname||'').includes(query.q)); console.log('STUB RETURN', f.length); return f})()}}});
 page._token='login-token';page._epochCustomers=1;await page.loadCustomers(true,1);
 const items=page.data.customers;
 assert.equal(items.length,2);
 assert.equal(items[0].intent_level,'high');
 assert.equal(items[0].duration_text,'1分5秒');
 assert.equal(items[0].last_visit_text,'2026-10-27 10:00');
 assert.equal(items[1].intent_level,'unknown');
 // q 搜索过滤
 page.setData({customerQuery:'陈'});
 await page.reloadCustomers();
	assert.equal(page.data.customers.length,1);
 assert.equal(page.data.customers[0].nickname,'陈丽芬');
});

test('只有私密项目动态的客户显示动态数，不误报累计0次浏览',async()=>{
 const {page}=runtime([],{__visitors:[{
  visitor_key:'u:88',nickname:'王女士',identity_state:'identified',page_views:0,visible_ms:0,
  project_activity_count:3,last_visit:'2026-12-04T02:00:00Z',
 }]});
 page._token='login-token';page._epochCustomers=1;await page.loadCustomers(true,1);
 assert.equal(page.data.customers[0].activity_summary_text,'3条项目动态');
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml, /\{\{item\.activity_summary_text\}\}/);
});

test('默认客户查看清单显示具名资料目录和方案查看，不伪造公开统计',async()=>{
 const visits=[
  {view_id:'private-directory',kind:'note_view',project_id:'p-1',project_name:'张宅方案',title:'张宅方案 · 分享资料',occurred_at:'2026-12-04T02:00:00Z',visitor:{visitor_key:'u:88',nickname:'王女士'}},
  {view_id:'private-version',kind:'note_view',project_id:'p-1',project_name:'张宅方案',version_id:'v-2',revision:2,title:'门厅方案',occurred_at:'2026-12-04T01:00:00Z',visitor:{visitor_key:'u:88',nickname:'王女士'}},
  {view_id:'public-view',title:'公开笔记',route_key:'pages/contentreader/contentreader',content_id:'c-1',content_version:1,status:'published',source:{kind:'share',channel:'app_message'},visible_ms:1000,content_page_views:3,occurred_at:'2026-12-04T00:00:00Z',visitor:{visitor_key:'u:99',nickname:'李女士'}},
 ];
 const {page}=runtime([],{listMyVisits:async()=>({items:visits})});
 page._token='login-token';page._epochCustomers=1;await page.loadCustomerVisits(true,1);
 assert.equal(page.data.customerVisits.length,3);
 const directory=page.data.customerVisits[0],version=page.data.customerVisits[1],publicView=page.data.customerVisits[2];
 assert.equal(directory.is_private_project_view,true);
 assert.equal(directory.private_view_text,'查看资料目录');
 assert.equal(directory.project_context_text,'张宅方案 · 专属项目');
 assert.equal(directory.duration_short_text,'');
 assert.equal(directory.views_short_text,'');
 assert.equal(directory.can_manage_preview,false);
 assert.equal(version.private_view_text,'查看方案 · V2');
 assert.equal(publicView.is_private_project_view,false);
 assert.equal(publicView.views_short_text,'累计3次');
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml,/item\.is_private_project_view/);
 assert.match(wxml,/item\.private_view_text/);
});

test('素材Tab热度榜带去重人数与转发数',async()=>{
 // stub 字段对齐后端 MyContentStat JSON：page_views / forward_count
 const {page}=runtime([],{listMyContentStats:async()=>({items:[{route_key:'pages/contentreader/contentreader',content_id:'c-1',visitor_count:2,page_views:3,forward_count:1,title:'王宅方案'},{route_key:'x',content_id:'c-2',visitor_count:1,page_views:1,forward_count:0,title:'其他'}]})});
 page._token='login-token';page._epochMaterials=1;await page.loadMaterials(true,1);
 assert.equal(page.data.materials.length,2);
 assert.equal(page.data.materials[0].visitor_count,2);
 assert.equal(page.data.materials[0].forwards,1);
});

test('合集访问深链按版本筛选并保留目录和作品的独立计数', async () => {
 const requests = [];
 const { page, navigation } = runtime([], { listMyContentStats: async query => {
  requests.push(query);
  return { items: [{ route_key: 'pages/collectionreader/collectionreader', title: '乡墅方案', content_id: 'collection-key',
   content_version: query.content_version, visitor_count: 1, page_views: 3, directory_views: 1, content_views: 2,
   status: query.content_version === 2 ? '已撤回' : '已发布', last_visit: '2026-12-03T01:00:00Z' }], collection_versions: [4, 2] };
 } });
 page.onLoad({ tab: 'materials', collection_id: 'collection-key', collection_version: '4', title: encodeURIComponent('乡墅方案') });
 page._token = 'login-token';
 await page.loadMaterials(true);
 assert.equal(requests[0].material_kind, 'collection');
 assert.equal(requests[0].content_id, 'collection-key');
 assert.equal(requests[0].content_version, 4);
 assert.deepEqual(Array.from(page.data.collectionVersionLabels), ['全部版本', 'V4', 'V2']);
 assert.equal(page.data.materials[0].directory_views, 1);
 assert.equal(page.data.materials[0].content_views, 2);
 await page.selectCollectionVersion({ detail: { value: '2' } });
 assert.equal(requests.at(-1).content_version, 2);
 assert.equal(page.data.materials[0].status_text, '已撤回');
 page.openMaterial({ currentTarget: { dataset: { index: 0 } } });
 assert.match(navigation.at(-1), /content_id=collection-key&content_version=2&route_key=pages%2Fcollectionreader/);
});

test('从素材切到合集时忽略仍在途的素材结果', async () => {
 let resolveMaterials;
 const requests = [];
 const old = new Promise(resolve => { resolveMaterials = resolve; });
 const { page, navigation } = runtime([], { listMyContentStats: async query => {
  requests.push(query);
  if (requests.length === 1) return old;
  return { items: [{ route_key: 'pages/collectionreader/collectionreader', title: '乡墅方案', content_id: 'collection-key',
   content_version: 2, visitor_count: 1, page_views: 1, directory_views: 1 }] };
 } });
 page.onLoad({ tab: 'materials' });
 page._token = 'login-token';
 const pending = page.loadMaterials(true);
 await page.switchMaterialKind({ currentTarget: { dataset: { kind: 'collection' } } });
 resolveMaterials({ items: [{ content_id: 'stale-content' }] });
 await pending;
 assert.equal(requests[0].material_kind, 'content');
 assert.equal(requests[1].material_kind, 'collection');
 assert.deepEqual(Array.from(page.data.materials, item => item.content_id), ['collection-key']);
 page.openMaterial({ currentTarget: { dataset: { index: 0 } } });
 assert.match(navigation.at(-1), /tab=materials&collection_id=collection-key&collection_version=2/);
});

test('从指定素材的分享记录打开素材跟踪时用独立的统计范围', () => {
 const requests = [];
 const { page } = runtime([], { listMyContentStats: async query => { requests.push(query); return { items: [] }; } });
 page.onLoad({ tab: 'shares', content_id: 'shared-work', content_version: '2',
  route_key: 'pages/contentreader/contentreader', share_cursor: 'material-scoped-cursor' });
 page._token = 'login-token';
 // 切换 Tab 只在授权通过后生效（正常由 onShow 核对后写入），这里直接给出已授权状态。
 page.setData({ authorization: { allowed: true }, authorizationLoading: false });
 page.switchTab({ currentTarget: { dataset: { tab: 'materials' } } });
 assert.equal(requests[0].material_kind, 'content');
 assert.equal(requests[0].content_id, undefined);
 assert.equal(requests[0].content_version, undefined);
 assert.equal(requests[0].route_key, undefined);
 assert.equal(requests[0].share_cursor, undefined);
 assert.equal(page.data.contentFilter, 'shared-work');
});

test('素材榜快速翻页不会作废上一页延迟封面',async()=>{
 let releaseFirst,calls=0;
 const firstCover=new Promise(resolve=>{releaseFirst=resolve});
 const listMyContentStats=async()=>calls++===0?{items:[{route_key:'r',content_id:'c1',cover:{kind:'image',media_id:'m1'}}],next_cursor:'next'}:{items:[{route_key:'r',content_id:'c2',cover:{kind:'image',media_id:'m2'}}]};
 const {page}=runtime([],{listMyContentStats,downloadWorkbenchMedia:id=>id==='m1'?firstCover:Promise.resolve('wxfile://m2')});
 page._token='login-token';page._epochMaterials=1;
 await page.loadMaterials(true,1);await page.loadMaterials(false);
 releaseFirst('wxfile://m1');await new Promise(resolve=>setImmediate(resolve));
 assert.equal(page.data.materials.find(item=>item.content_id==='c1').cover,'wxfile://m1');
});

test('三Tab结构与键集齐备（wxml 契约）',()=>{
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml,/activeTab === 'customers'/);
 assert.match(wxml,/activeTab === 'materials'/);
 assert.match(wxml,/activeTab === 'shares'/);
 assert.match(wxml,/range="{{intentOptions}}"/);
 assert.match(wxml,/查看人数/);
 assert.match(wxml,/去重/);
 assert.match(wxml,/item\.status_text/); // 分享Tab 保留原卡片字段
});

test('栏目预取失败会回退到正常请求，不把空结果当成授权错误', async () => {
 let calls = 0;
 const { page } = runtime([], { listMyShares: async () => {
  calls++;
  if (calls === 1) throw new Error('prefetch failed');
  return { items: [{ share_id: 'share-after-retry', status: 'published', visitor_count: 1, page_views: 1 }] };
 } });
 page._token = 'login-token'; page._visible = true; page._epochShares = 1; page._loadedTabs = {};
 page.setData({ authorization: { allowed: true }, authorizationLoading: false, activeTab: 'customers' });
 await page.startDashboardPrefetch('shares');
 assert.equal(page._dashboardPrefetch.size, 1);
 await page.switchTab({ currentTarget: { dataset: { tab: 'shares' } } });
 assert.equal(calls, 2, JSON.stringify(page.data));
 assert.equal(page.data.items[0].share_id, 'share-after-retry');
 assert.equal(page.data.error, '');
});

test('客户查看模式切换可接管按人预取结果', async () => {
 let calls = 0;
 const { page } = runtime([], { listMyVisitors: async () => {
  calls++;
  return { items: [{ visitor_key: 'u:77', nickname: '陈女士', page_views: 2, last_visit: '2026-12-19T01:00:00Z' }] };
 } });
 page._token = 'login-token'; page._visible = true; page._epochCustomers = 1;
 page.setData({ activeTab: 'customers', customerViewMode: 'visits', authorization: { allowed: true }, authorizationLoading: false });
 await page.startDashboardPrefetch('customers-people');
 const prefetched = page.takeDashboardPrefetch('customers-people');
 page.resetDashboardSelection('customers', 'people');
 page.setData({ activeTab: 'customers', customerViewMode: 'people' });
 await page.reloadCustomerView(undefined, prefetched);
 assert.equal(calls, 1);
 assert.equal(page.data.customers[0].visitor_key, 'u:77');
});

test('从其他栏目触摸客户Tab时预取当前查看模式', async () => {
 let calls = 0;
 const { page } = runtime([], { listMyVisits: async query => { calls++; return { items: [{ view_id: 'prefetched-visit', title: '预取记录', occurred_at: '2026-12-19T01:00:00Z' }], query }; } });
 page._token = 'login-token'; page._visible = true;
 page.setData({ activeTab: 'shares', customerViewMode: 'visits', authorization: { allowed: true }, authorizationLoading: false });
 page.prefetchDashboardTab({ currentTarget: { dataset: { tab: 'customers' } } });
 await new Promise(resolve => setImmediate(resolve));
 assert.equal(calls, 1);
 await page.switchTab({ currentTarget: { dataset: { tab: 'customers' } } });
 assert.equal(calls, 1);
 assert.equal(page.data.customerVisits[0].visit_key, 'prefetched-visit');
});


// 可重入 deferred：每次 API 调用挂起，按序手动释放（复现慢响应竞态）
function deferredQueue(count) {
 const queue=[];const calls=[];
 for(let i=0;i<count;i++){calls.push(new Promise(resolve=>{queue.push(resolve)}));}
 return {calls,release:(index,payload)=>queue[index](payload)};
}

test('codex P1-3回归：Tab间不作废对方请求，分页锁不卡死',async()=>{
 const first=deferredQueue(1);
 const {page}=runtime([],{
  listMyShares:async()=>{
   if(firstDone){return secondCall()}
   firstDone=true;return first.calls[0];
  },
  listMyVisitors:async()=>({items:[]}),
 });
 let firstDone=false;const second={calls:[null]};let secondResolver;
 function secondCall(){return new Promise(resolve=>{secondResolver=resolve});}
 page._token='login-token';
 // 首屏（reset）拿到 cursor
 first.release(0,{items:[{share_id:'p1',status:'published',channel:'app_message'}],next_cursor:'c1'});
 await page.loadShares(true,page.bumpEpoch('shares'));
 assert.equal(page.data.next_cursor,'c1');
 // 分页请求挂起（锁置位）
 const pendingMore=page.loadShares(false,page.bumpEpoch('shares'));
 assert.ok(page._shareMorePending,'分页锁应置为持有者epoch');
 // 客户Tab并发刷新：不得作废分享请求，也不得卡死其锁
 await page.loadCustomers(true,page.bumpEpoch('customers'));
 assert.ok(page._shareMorePending,'客户Tab刷新不得释放分享分页锁');
 // 释放分享分页：数据写入、锁释放
 secondResolver({items:[{share_id:'p2',status:'published',channel:'timeline'}],next_cursor:''});
 await pendingMore;
 assert.deepEqual(page.data.items.map(i=>i.share_id),['p1','p2']);
 assert.equal(page._shareMorePending,false);
});

test('codex P1-2回归：retry 分配新 epoch，旧慢响应不得覆盖新结果',async()=>{
 const dq=deferredQueue(2);let taken=0;
 const {page}=runtime([],{listMyShares:async()=>{const p=dq.calls[taken];taken++;return p}});
 page._token='login-token';
 const oldRequest=page.loadShares(true);
 const newRequest=page.retry();
 // 新响应先返回并断言生效（retry 复用旧 epoch 或丢守卫则此处即失败）
 dq.release(1,{items:[{share_id:'fresh',status:'published',channel:'app_message'}],next_cursor:''});
 await newRequest;
 assert.deepEqual(page.data.items.map(i=>i.share_id),['fresh']);
 // 旧响应随后才到：不得覆盖已生效的新结果（删除成功分支 tokenAlive 守卫则此处失败）
 dq.release(0,{items:[{share_id:'old',status:'published',channel:'timeline'}],next_cursor:''});
 await oldRequest;
 assert.deepEqual(page.data.items.map(i=>i.share_id),['fresh']);
});

test('codex终审回归：旧分页挂起时reset成功后新分页可用，旧finally不释放新锁',async()=>{
 const pending=[];
 let taken=0;
 const {page}=runtime([],{listMyShares:async()=>{
  const index=taken++;
  if(index===0)return {items:[{share_id:'p1',status:'published',channel:'app_message'}],next_cursor:'c1'}; // 首屏
  if(index===1)return new Promise(resolve=>pending.push({resolve})); // 旧分页挂起
  if(index===2)return {items:[{share_id:'fresh',status:'published',channel:'app_message'}],next_cursor:'c2'}; // reset 立即返回
  return new Promise(resolve=>pending.push({resolve})); // 新分页挂起
 }});
 page._token='login-token';
 await page.loadShares(true);
 assert.equal(page.data.next_cursor,'c1');
 // 旧分页挂起（持有锁）
 const staleMore=page.loadShares(false);
 assert.ok(page._shareMorePending,'旧分页应持锁');
 // reset 成功返回（推进 epoch，废弃已被作废的旧锁）
 await page.loadShares(true);
 assert.equal(page.data.next_cursor,'c2');
 assert.equal(page._shareMorePending,false,'reset应废弃已被作废的旧分页锁');
 // 新分页立即放行并持新锁
 const newMore=page.loadShares(false);
 assert.ok(page._shareMorePending,'新分页应持新锁');
 // 旧分页响应迟到：不得写入数据，也不得释放新分页的锁
 pending[0].resolve({items:[{share_id:'stale',status:'published',channel:'timeline'}],next_cursor:'stale-c'});
 await staleMore;
 assert.deepEqual(page.data.items.map(i=>i.share_id),['fresh']); // reset B 已清掉 p1，旧分页不得追加
 assert.ok(page._shareMorePending,'旧分页finally不得释放新分页锁');
 // 新分页完成：正常写入并释放
 pending[1].resolve({items:[{share_id:'p3',status:'published',channel:'app_message'}],next_cursor:''});
 await newMore;
 assert.deepEqual(page.data.items.map(i=>i.share_id),['fresh','p3']);
 assert.equal(page._shareMorePending,false);
});

test('分享记录将公开封面和受管封面解析为图片地址',async()=>{
 const calls=[];
 const {page}=runtime([
  {share_id:'template',cover:{kind:'image',media_id:'legacy:template:cover',url:'https://cdn.example/template.jpg'}},
  {share_id:'article',cover:{kind:'image',media_id:'cover-1',url:'/api/v1/miniprogram/tracking/media/cover-1'}},
 ],{
  ORIGIN:'https://api.jiadilingguang.com',
  resolveProtectedMediaURL:async url=>{calls.push(url);return url.includes('/media/')?'wxfile://article.jpg':url;},
 });
 page._token='login-token';
 await page.reloadShares();
 await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(calls, ['https://cdn.example/template.jpg','https://api.jiadilingguang.com/api/v1/miniprogram/tracking/media/cover-1']);
 assert.deepEqual(Array.from(page.data.items,item=>item.cover), ['https://cdn.example/template.jpg','wxfile://article.jpg']);
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml,/class="share-cover"[\s\S]+binderror="shareCoverLoadError"/);
});

test('分享记录横向左滑露出删除，按住可确认删除本人单条记录',async()=>{
 let items=[{share_id:'share-a'},{share_id:'share-b'}];
 const removed=[];
 const {page,navigation,dialogs}=runtime([],{
  listMyShares:async()=>({items}),
  deleteMyShare:async id=>{removed.push(id);items=items.filter(item=>item.share_id!==id);},
 });
 page._token='login-token';
 page.setData({activeTab:'shares'});
 await page.reloadShares();
 const row=(id,x,y)=>({currentTarget:{dataset:{id,index:0}},changedTouches:[{clientX:x,clientY:y}]});
 page.startShareSwipe(row('share-a',100,80));
 page.endShareSwipe(row('share-a',30,150));
 assert.equal(page.data.shareSwipeID,'');
 page.startShareSwipe(row('share-a',100,80));
 page.endShareSwipe(row('share-a',30,81));
 assert.equal(page.data.shareSwipeID,'share-a');
 page.openVisits(row('share-a'));
 assert.equal(navigation.length,0);
 page.confirmShareDelete(row('share-a'));
 assert.equal(dialogs.length,1);
 assert.match(dialogs[0].content,/原分享链接/);
 await dialogs.shift().success({confirm:false});
 assert.deepEqual(removed,[]);
 page.confirmShareDelete(row('share-a'));
 await dialogs.shift().success({confirm:true});
 assert.deepEqual(removed,['share-a']);
 assert.deepEqual(Array.from(page.data.items,item=>item.share_id),['share-b']);
});

test('删除请求失败时保留分享项并显示原因',async()=>{
 const {page,dialogs,toasts}=runtime([{share_id:'share-a'}],{
  deleteMyShare:async()=>{throw new Error('网络异常');},
 });
 page._token='login-token';
 page.setData({activeTab:'shares'});
 await page.reloadShares();
 page.confirmShareDelete({currentTarget:{dataset:{id:'share-a'}}});
 await dialogs[0].success({confirm:true});
 assert.equal(page.data.items[0].share_id,'share-a');
 assert.equal(page.data.deletingShareID,'');
 assert.equal(toasts[0].title,'网络异常');
});

test('分享记录删除确认离页后失效，服务端拒绝时清理当前列表',async()=>{
 const requests=[];
 const {page,dialogs}=runtime([{share_id:'share-a'}],{
  deleteMyShare:async id=>{requests.push(id);throw Object.assign(new Error('权限不足'),{statusCode:403});},
 });
 const tap={currentTarget:{dataset:{id:'share-a'}}};
 page._token='login-token';
 page.setData({activeTab:'shares'});
 await page.reloadShares();
 page.confirmShareDelete(tap);
 assert.equal(dialogs.length,1);
 page.onHide();
 await dialogs.shift().success({confirm:true});
 assert.deepEqual(requests,[]);

 page.onShow();
 await new Promise(resolve=>setImmediate(resolve));
 page.confirmShareDelete(tap);
 await dialogs.shift().success({confirm:true});
 assert.deepEqual(requests,['share-a']);
 assert.equal(page.data.denied,true);
 assert.equal(page.data.items.length,0);
 page.confirmShareDelete(tap);
 assert.equal(dialogs.length,0);
});

test('访客和浏览记录：未采集不算 0 秒，超限明确标记且完整窗口清空提示',async()=>{
 const rows=[{visitor_key:'u:1',page_views:1},{visitor_key:'u:2',page_views:1,visible_ms:0},{visitor_key:'u:3',page_views:1,visible_ms:120}];
 const {page}=runtime([],{listMyVisitors:async()=>({items:rows,events_truncated:true}),listMyVisits:async()=>({items:rows.map((row,i)=>({...row,view_id:String(i),visitor:row}))})});
 page._token='login-token';page._epochCustomers=1;
 await page.loadCustomers(true,1);
 assert.equal(page.data.eventsTruncated,true);
 assert.equal(page.data.customers[0].duration_text,'未采集');
 assert.equal(page.data.customers[1].duration_text,'未采集');
 assert.equal(page.data.customers[2].duration_text,'不足1秒');
 await page.loadCustomerVisits(true,1);
 assert.equal(page.data.eventsTruncated,false);
 assert.match(page.data.customerVisits[0].duration_short_text,/未采集/);
 assert.match(page.data.customerVisits[2].duration_short_text,/不足1秒/);
 assert.match(fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8'),/eventsTruncated[\s\S]*阅读明细不完整/);
});

test('体验版本明确说明不计入正式统计，不在正式版本虚报',()=>{
 const {visitEnvironmentNote}=require(path.join(root,'visitor-presentation.js'));
 const env=envVersion=>({getAccountInfoSync:()=>({miniProgram:{envVersion}})});
 assert.match(visitEnvironmentNote(env('trial')),/体验版.*不计入/);
 assert.match(visitEnvironmentNote(env('develop')),/开发版.*不计入/);
 assert.equal(visitEnvironmentNote(env('release')),'');
 assert.equal(visitEnvironmentNote({}),'');
});
