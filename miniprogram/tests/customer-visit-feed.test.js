'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
const root=path.join(__dirname,'../miniprogram/pages/sharevisits');
const source=()=>fs.readFileSync(path.join(root,'sharevisits.ts'),'utf8').replace(/^\/\/ @ts-nocheck\n/,'').replace(/\nexport \{\};\n?$/,'\n');

function runtime(feed,stubs={}){
 let definition;const navigation=[],clipboard=[],queries=[],warnings=[],actionSheets=[];
 let storageToken=stubs.storageToken||'login-token';
 const apiStub=Object.assign({
  workbenchAuthorization:async()=> ({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }),
  ORIGIN:'https://api.jiadilingguang.com',
  listMyVisits:async query=>{queries.push(query);return{items:feed,as_of:'2026-11-13T08:00:00Z',next_cursor:'next-feed',share_window:{next_cursor:'older'}}},
  listMyVisitors:async()=>({items:[]}),listMyContentStats:async()=>({items:[]}),listMyShares:async()=>({items:[]}),
  downloadWorkbenchMedia:async id=>'temp://'+id,
 },stubs);
 const wx={showModal:stubs.showModal,getStorageSync:()=>storageToken,hideShareMenu(){},stopPullDownRefresh(){},navigateTo:o=>navigation.push(o.url),setClipboardData:o=>{clipboard.push(o.data);o.success&&o.success()},showToast(){},showActionSheet(options){actionSheets.push(options.itemList);if(stubs.actionSheetTap!==undefined)options.success({tapIndex:stubs.actionSheetTap})}};
 const protectedMedia=stubs.protectedMedia||{resolveProtectedMediaURL:async url=>'resolved:'+url};
 vm.runInNewContext(source(),{Page:o=>definition=o,wx,require:id=>id.endsWith('/visitor-presentation')?require(path.join(root,'visitor-presentation')):id.includes('phase3-api')?apiStub:protectedMedia,Promise,Date:stubs.Date||Date,Number,String,Math,Set,encodeURIComponent,decodeURIComponent,setTimeout,clearTimeout,console:{log(){},warn(...args){warnings.push(args)},error(){}}});
 const page={...definition,data:structuredClone(definition.data),setData(value){
  // WeChat applies indexed setData paths synchronously to this.data.
  for (const [key,next] of Object.entries(value)) {
   if (!key.startsWith('customerVisits[')) { this.data[key]=next; continue; }
   const [index,field]=key.slice('customerVisits['.length).split(']');
   if(field) this.data.customerVisits[index][field.slice(1)]=next;
   else this.data.customerVisits[index]=next;
  }
 }};
 page.data.authorization={ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' };page.data.authorizationLoading=false;return{page,navigation,clipboard,queries,warnings,actionSheets,setToken(value){storageToken=value}};
}

const feed=[
 {view_id:'v1',occurred_at:'2026-11-13T06:26:00Z',title:'现代简约庭院别墅设计方案',type:'article',route_key:'pages/contentreader/contentreader',content_id:'content-0001',content_version:2,visible_ms:26000,video_watch_ms:24000,progress_available:true,progress_pct:80,content_page_views:3,cover:{media_id:'cover-1',kind:'image'},source:{kind:'share',channel:'app_message'},visitor:{visitor_key:'u:7',nickname:'张先生',avatar_url:'https://avatar.example/7',identity_state:'identified',intent:{level:'high'}}},
 {view_id:'v2',occurred_at:'2026-11-13T05:48:00Z',title:'原木奶油风客厅',type:'video',visible_ms:18000,video_watch_ms:0,progress_available:false,content_page_views:2,cover:{url:'/media/2',kind:'image'},source:{kind:'share',channel:'timeline'},visitor:{visitor_key:'a:anon',nickname:'',identity_state:'anonymous',intent:{level:'unknown'}}},
];

function rollingFeed() {
 const queries = [], visits = [];
 let now = '2026-11-26T06:00:00.000Z';
 class TestDate extends Date {
  constructor(...args) { super(...(args.length ? args : [now])); }
  static now() { return Date.parse(now); }
 }
 const {page} = runtime([], {
  Date: TestDate,
  listMyVisits: async query => {
   queries.push(query);
   const asOf = query.as_of || now;
   return {
    items: visits.filter(visit => visit.occurred_at <= asOf && (!query.end || visit.occurred_at < query.end)),
    as_of: asOf,
    share_window: query.share_cursor ? {current_cursor: query.share_cursor} : {next_cursor: 'older-shares'},
   };
  },
 });
 return {
  page, queries, setTime(value) { now = value; },
  record(id, at) { visits.unshift({...feed[0], view_id: id, occurred_at: at}); },
  visitKeys() { return Array.from(page.data.customerVisits, item => item.visit_key); },
 };
}

const switchTab = (page, tab) => page.switchTab({currentTarget: {dataset: {tab}}});
const settlePage = () => new Promise(resolve => setImmediate(resolve));

test('按次和按人用账号区分未设昵称，匿名编号仅取随机访问标识', async () => {
 const profiles = [
  {visitor_key:'u:47', identity_state:'identified', nickname:' '},
  {visitor_key:'a:' + 'ab'.repeat(24), identity_state:'anonymous', nickname:'访客资料中的名字', avatar_url:'https://example.test/private-avatar'},
  {visitor_key:'a:13000000000', identity_state:'anonymous', nickname:'13000000000'},
  {visitor_key:'u:8', identity_state:'deleted', nickname:'旧昵称', avatar_url:'https://example.test/private-avatar'},
  {visitor_key:'a:fixture', identity_state:'identified', nickname:'不匹配的资料', avatar_url:'https://example.test/private-avatar'}
 ];
 const {page} = runtime(profiles.map((visitor,i)=>({...feed[0], view_id:String(i), visitor})), {listMyVisitors:async()=>({items:profiles})});
 page._token='login-token';
 await page.loadCustomerVisits(true);
 await page.loadCustomers(true);
 for (const rows of [page.data.customerVisits, page.data.customers]) {
  assert.deepEqual(Array.from(rows,row=>row.nickname),['用户 #47 · 未设置昵称','匿名访客 · 访问编号 …ababab','匿名访客','已删除账号','匿名访客']);
  assert.equal(rows[1].avatar,'');
  assert.equal(rows[3].avatar,'');
  assert.equal(rows[4].avatar,'');
 }
 assert.equal(page.data.customerVisits[0].can_copy_name,false);
});

test('查看记录只显示已核实的分享人，直接和未确认访问不会套用微信渠道', async () => {
 const sharer = {visitor_key:'u:9', identity_state:'identified', nickname:'发起分享的设计师'};
 const forwarder = {visitor_key:'u:8',identity_state:'identified',nickname:'转发账号'};
 const sources = [
  {kind:'share',channel:'timeline',sharer,forwarder}, {kind:'direct',channel:'app_message',sharer},
  {kind:'unknown',reason:'invalid_share',channel:'timeline',sharer,forwarder}, undefined, {kind:'share',channel:'app_message',forwarder}
 ];
 const {page,queries}=runtime(sources.map((source,i)=>({...feed[0],view_id:String(i),shared_by_me:i===0?true:undefined,share_id:i===0?'owner-share':'',source})));
 page._token='login-token'; await page.loadCustomerVisits(true);
 const labels=Array.from(page.data.customerVisits, row=>row.source_text);
 assert.match(labels[0], /朋友圈/); assert.match(labels[0], /来自我的分享/);
 assert.equal(labels[1],'直接访问'); assert.match(labels[2],/来源未确认|分享链接无效/); assert.equal(labels[3],'来源未确认');
 assert.doesNotMatch([labels[1],labels[2],labels[4]].join(' '), /发起分享的设计师|转发账号|我的分享/);
 assert.match(labels[4],/分享人未确认/);
 assert.equal(queries.length,1);
});


test('客户查看返回前台及从分享记录切回时更新日期和快照，显示新访客', async () => {
 const {page, queries, setTime, record, visitKeys} = rollingFeed();
 page.onLoad({});
 record('first', '2026-11-26T05:59:00.000Z');
 page.onShow();
 await settlePage();
 assert.deepEqual(visitKeys(), ['first']);

 page.onHide();
 record('while-hidden', '2026-11-26T06:01:00.000Z');
 setTime('2026-11-26T06:02:00.000Z');
 page.onShow();
 await settlePage();
 assert.equal(queries.at(-1).as_of, undefined);
 assert.equal(queries.at(-1).end, '2026-11-26T16:00:00.000Z');
 assert.equal(queries.at(-1).start, '2026-10-27T16:00:00.000Z');
 assert.equal(page.data.customEndDate,'2026-11-26');
 assert.deepEqual(visitKeys(), ['while-hidden', 'first']);

 switchTab(page, 'shares');
 record('while-on-another-tab', '2026-11-26T06:03:00.000Z');
 setTime('2026-11-26T06:04:00.000Z');
 switchTab(page, 'customers');
 await settlePage();
 assert.equal(queries.length, 3);
 assert.equal(queries.at(-1).as_of, undefined);
 assert.equal(queries.at(-1).end, '2026-11-26T16:00:00.000Z');
 assert.deepEqual(visitKeys(), ['while-on-another-tab', 'while-hidden', 'first']);

 record('before-retap', '2026-11-26T06:05:00.000Z');
 setTime('2026-11-26T06:06:00.000Z');
 switchTab(page, 'customers');
 await settlePage();
 assert.equal(queries.at(-1).as_of, undefined);
 assert.equal(queries.at(-1).end, '2026-11-26T16:00:00.000Z');
 assert.deepEqual(visitKeys(), ['before-retap', 'while-on-another-tab', 'while-hidden', 'first']);
});

test('客户查看返回时保留已选历史段，回首段才更新查询时间', async () => {
 const {page, queries, setTime} = rollingFeed();
 page.onLoad({});
 page.onShow();
 await settlePage();
 await page.nextShareWindow();
 const older = queries.at(-1);
 assert.equal(older.share_cursor, 'older-shares');
 assert.equal(older.as_of, '2026-11-26T06:00:00.000Z');

 page.onHide();
 setTime('2026-11-26T06:02:00.000Z');
 page.onShow();
 await settlePage();
 assert.deepEqual(queries.at(-1), older);
 switchTab(page, 'shares');
 page.onHide();
 page.onShow();
 await settlePage();
 assert.deepEqual(queries.at(-1), older);
 switchTab(page, 'customers');
 await settlePage();
 assert.deepEqual(queries.at(-1), older);
 assert.equal(page.data.shareWindowIndex, 1);

 await page.previousShareWindow();
 assert.equal(page.data.shareWindowIndex, 0);
 assert.equal(queries.at(-1).share_cursor, undefined);
 assert.equal(queries.at(-1).as_of, undefined);
 assert.equal(queries.at(-1).end, '2026-11-26T16:00:00.000Z');
});

test('自动刷新保留路由截止、素材筛选及自定义日期', async () => {
 const cutoff = '2026-11-25T12:00:00.000Z';
 const start = '2026-11-20T12:00:00.000Z';
 for (const route of [{end: cutoff}, {as_of: cutoff}, {content_id: 'a-material', start, end: cutoff, as_of: cutoff}]) {
  const {page, queries, setTime} = rollingFeed();
  page.onLoad(route);
  page.onShow();
  await settlePage();
  const initial = queries.at(-1);
  assert.equal(initial.as_of, route.as_of);
  if (route.end) assert.equal(initial.end, route.end);
  if (route.start) assert.equal(initial.start, route.start);
  assert.equal(initial.content_id, route.content_id);
  page.onHide();
  setTime('2026-11-26T08:00:00.000Z');
  page.onShow();
  await settlePage();
  for (const key of ['start', 'end', 'content_id']) assert.equal(queries.at(-1)[key], initial[key]);
  assert.equal(queries.at(-1).as_of, route.as_of || '2026-11-26T06:00:00.000Z');
 }

 const {page, queries, setTime, record, visitKeys} = rollingFeed();
 page.onLoad({});
 page.onShow();
 await settlePage();
 page.setData({customStartDate: '2026-11-20', customEndDate: '2026-11-26'});
 await page.applyCustomRange();
 const custom = queries.at(-1);
 page.onHide();
 record('inside-custom-range', '2026-11-26T07:00:00.000Z');
 setTime('2026-11-26T08:00:00.000Z');
 page.onShow();
 await settlePage();
 assert.equal(queries.at(-1).start, custom.start);
 assert.equal(queries.at(-1).end, custom.end);
 assert.equal(queries.at(-1).as_of, undefined);
 assert.deepEqual(visitKeys(), ['inside-custom-range']);
});

test('客户查看默认按次加载近30天，并把卡片字段映射为可读文案',async()=>{
 const {page,queries}=runtime(feed);page.onLoad({});page._token='login-token';page._epochCustomers=1;
 assert.equal(page.data.navigationTitle,'客户意向');
 assert.equal(page.data.customerViewMode,'visits');
 assert.equal(page.data.rangeIndex,3);
 await page.loadCustomerVisits(true,1);
 assert.equal(queries.length,1);
 assert.ok(queries[0].start&&queries[0].end);
 assert.equal(page.data.customerVisits.length,2);
 const video=page.data.customerVisits[0],article=page.data.customerVisits[1];
 assert.equal(video.nickname,'张先生');
 assert.equal(video.occurred_text,'11-13 14:26');
 assert.equal(video.source_text,'微信分享 · 分享人未确认');
 assert.equal(video.duration_text,'本次观看24秒');
 assert.equal(video.progress_text,'进度80%');
 assert.equal(video.views_text,'累计浏览3次');
 assert.equal(article.nickname,'匿名访客');
 assert.equal(article.can_copy_name,false);
 assert.equal(article.source_text,'朋友圈 · 分享人未确认');
 assert.equal(article.duration_text,'本次停留18秒');
 assert.equal(article.progress_text,'');
 assert.equal(article.media_kind,'video');assert.equal(article.media_icon,'▶');
});

test('已撤回素材保留客户访问记录并进入客户详情', async () => {
 const published={...feed[0], status:'published'};
 const revoked={...feed[0], view_id:'revoked', status:'revoked', title:'素材已撤回', cover:null};
 const {page,navigation}=runtime([published,revoked]);page._token='login-token';page._epochCustomers=1;
 await page.loadCustomerVisits(true,1);
 const tap=index=>({currentTarget:{dataset:{index}}});
 assert.equal(page.data.customerVisits[0].can_manage_preview,true);
 assert.equal(page.data.customerVisits[1].can_manage_preview,false);
 assert.equal(page.data.customerVisits[1].title,'素材已撤回');
 page.openVisitContent(tap(1));
 assert.equal(navigation.length,0);
 page.openVisitCustomer(tap(1));
 assert.match(navigation[0],/visitdetail.*visitor=u%3A7/);
});

test('素材跟踪优先使用公开模板封面 URL 而非快照的 media_id', async () => {
 const cover='https://cdn.example/template.jpg';
 const {page}=runtime([]);page._token='login-token';page._epochMaterials=1;
 const row={content_key:'legacy:abc:1:1',coverAsset:{kind:'image',media_id:'legacy:abc:1:cover',url:cover}};
 page.setData({materials:[row]});
 await page.loadListCovers([row],1,'materials');
 assert.equal(page.data.materials[0].cover,'resolved:'+cover);
});

test('按次筛选在服务端分页前传递客户、意向、来源，自定义日期包含结束日',async()=>{
 const {page,queries}=runtime([]);page._token='login-token';page._epochCustomers=1;
 page.setData({customerQuery:'张',customerIntent:'high',customerChannel:'timeline',customStartDate:'2026-11-01',customEndDate:'2026-11-13'});
 await page.applyCustomRange();
 const query=queries.at(-1);
 assert.equal(query.q,'张');assert.equal(query.intent,'high');assert.equal(query.channel,'timeline');
 assert.equal(query.start,'2026-10-31T16:00:00.000Z');
 assert.equal(query.end,'2026-11-13T16:00:00.000Z');
});

test('搜索确认的事件对象不会被误当 epoch，非法自定义日期不发请求',async()=>{
 const {page,queries}=runtime(feed);page._token='login-token';
 await page.reloadCustomerView({type:'confirm'});
 assert.equal(page.data.customerVisits.length,2);
 const before=queries.length;
 page.setData({customStartDate:'2026-02-31',customEndDate:'2026-03-02'});
 await page.applyCustomRange();
 assert.equal(queries.length,before);
});

test('默认近30天在页面初始化时重算，分页按 view_id 去重',async()=>{
 let calls=0;
 const {page}=runtime([],{listMyVisits:async()=>calls++===0?{items:[feed[0]],as_of:'2026-11-13T08:00:00Z',next_cursor:'next'}:{items:[feed[0],feed[1]],as_of:'2026-11-13T08:00:00Z'}});
 page.setData({filterStart:'2000-01-01T00:00:00.000Z',filterEnd:'2000-02-01T00:00:00.000Z'});
 page.onLoad({});
 assert.notEqual(page.data.filterStart,'2000-01-01T00:00:00.000Z');
 page._token='login-token';page._epochCustomers=1;
 await page.loadCustomerVisits(true,1);await page.loadCustomerVisits(false);
 assert.deepEqual(page.data.customerVisits.map(item=>item.visit_key),['v1','v2']);
});

test('快速加载下一页不会作废上一页尚在解析的封面',async()=>{
 let releaseFirstCover,calls=0;
 const firstCover=new Promise(resolve=>{releaseFirstCover=resolve});
 const first={...feed[0],cover:{url:'https://cdn.example/first.jpg',kind:'image'}},second={...feed[1],view_id:'v3',cover:{url:'https://cdn.example/second.jpg',kind:'image'}};
 const protectedMedia={resolveProtectedMediaURL:url=>url.includes('first')?firstCover:Promise.resolve(url)};
 const listMyVisits=async()=>calls++===0?{items:[first],next_cursor:'next',as_of:'2026-11-13T08:00:00Z'}:{items:[second],as_of:'2026-11-13T08:00:00Z'};
 const {page}=runtime([],{protectedMedia,listMyVisits});page._token='login-token';page._epochCustomers=1;
 await page.loadCustomerVisits(true,1);await page.loadCustomerVisits(false);
 releaseFirstCover('https://cdn.example/first.jpg');await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(page.data.customerVisits.find(item=>item.visit_key==='v1').cover,'https://cdn.example/first.jpg');
});

test('客户查看顶部菜单可真实切换查看记录与按客户汇总',async()=>{
 const aggregate=[];
 const {page,actionSheets}=runtime([],{actionSheetTap:1,listMyVisitors:async query=>{aggregate.push(query);return{items:[]}}});
 page._token='login-token';page._epochCustomers=1;
 page.setData({activeTab:'materials'});
 page.chooseCustomerView();await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(JSON.stringify(actionSheets),JSON.stringify([['查看记录','按客户汇总']]));
 assert.equal(page.data.customerViewMode,'people');assert.equal(aggregate.length,1);
 assert.equal(page.data.activeTab,'customers');
});

test('从分享记录选择当前查看模式仍会回到客户查看并加载',async()=>{
 const {page,queries}=runtime(feed,{actionSheetTap:0});
 page._token='login-token';page.setData({activeTab:'shares',customerViewMode:'visits'});
 page.chooseCustomerView();await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(page.data.activeTab,'customers');
 assert.equal(queries.length,1);assert.equal(page.data.customerVisits.length,2);
});

test('访问卡头像进入既有客户详情并携带筛选快照，复制只复制已展示实名',async()=>{
 const {page,navigation,clipboard}=runtime(feed);page._token='login-token';page._epochCustomers=1;await page.loadCustomerVisits(true,1);
 page.openVisitCustomer({currentTarget:{dataset:{index:0}}});
 assert.match(navigation[0],/^\/pages\/visitdetail\/visitdetail\?visitor=u%3A7/);
 assert.match(navigation[0],/&as_of=2026-11-13T08%3A00%3A00Z/);
 page.copyVisitCustomerName({currentTarget:{dataset:{index:0}}});
 page.copyVisitCustomerName({currentTarget:{dataset:{index:1}}});
 assert.deepEqual(clipboard,['张先生']);
});

test('素材榜先进入受固定版本约束的客户列表，分享批次保留为次入口',async()=>{
 const {page,navigation}=runtime([]);page.onLoad({});page.setData({materials:[{content_id:'content-0001',content_version:2,route_key:'pages/contentreader/contentreader',title:'庭院方案'}],rangeIndex:2,filterStart:'2026-11-01T00:00:00Z',filterEnd:'2026-11-08T00:00:00Z',materials_as_of:'2026-11-08T00:00:00Z',shareWindowCursor:'parent-window',shareWindowIndex:2});
 page.openMaterial({currentTarget:{dataset:{index:0}}});page.openMaterialShares({currentTarget:{dataset:{index:0}}});
 assert.match(navigation[0],/tab=customers&view_mode=people/);assert.match(navigation[0],/route_key=pages%2Fcontentreader%2Fcontentreader/);assert.match(navigation[0],/content_version=2/);
 assert.match(navigation[0],/share_cursor=parent-window/);assert.doesNotMatch(navigation[0],/share_window_index=/);assert.match(navigation[0],/as_of=2026-11-08T00%3A00%3A00Z/);
 assert.match(navigation[1],/tab=shares/);
 page.onLoad({tab:'customers',view_mode:'people',share_cursor:'parent-window',share_window_index:'2'});
 page.acceptShareWindow({as_of:'2026-11-08T00:00:00Z',share_window:{current_cursor:'material-window'}});
 assert.equal(page.data.shareWindowCursor,'material-window');assert.equal(page._shareWindows[0],'material-window');
 page.setData({activeTab:'customers',customerViewMode:'people',contentFilter:'content-0001',contentVersion:2,contentRoute:'pages/contentreader/contentreader'});
 await page.clearContentFilter();assert.equal(page.data.shareWindowCursor,'');assert.deepEqual(Array.from(page._shareWindows),['']);
});

test('素材访客查询和客户详情持续携带route、content与version，标题进入管理预览',async()=>{
 const visitorQueries=[];const {page,navigation}=runtime(feed,{listMyVisitors:async query=>{visitorQueries.push(query);return{items:[{visitor_key:'u:7',nickname:'张先生'}],as_of:'2026-11-13T08:00:00Z'}}});
 page.onLoad({tab:'customers',view_mode:'people',route_key:'pages%2Fcontentreader%2Fcontentreader',content_id:'content-0001',content_version:'2',title:'庭院方案'});page._token='login-token';page._epochCustomers=1;
 await page.loadCustomers(true,1);assert.equal(visitorQueries[0].route_key,'pages/contentreader/contentreader');assert.equal(visitorQueries[0].content_id,'content-0001');assert.equal(visitorQueries[0].content_version,2);
 page.openCustomer({currentTarget:{dataset:{index:0}}});assert.match(navigation[0],/content_id=content-0001/);assert.match(navigation[0],/route_key=pages%2Fcontentreader%2Fcontentreader/);
 page.setData({customerVisits:[{...page.data.customerVisits[0],route_key:'pages/contentreader/contentreader',content_id:'content-0001',content_version:2,can_manage_preview:true}]});page.openVisitContent({currentTarget:{dataset:{index:0}}});assert.match(navigation[1],/management_preview=1/);assert.match(navigation[1],/content_version=2/);
});

test('首次挂载保留素材路由的as_of，实际切换账号才清理窗口与旧数据',async()=>{
 const visitorQueries=[];let calls=0;
 const routeAsOf='2026-11-15T02:15:47Z';
 const harness=runtime([],{listMyVisitors:async query=>{visitorQueries.push(query);calls+=1;return{items:[{visitor_key:calls===1?'u:7':'u:8',nickname:calls===1?'张先生':'李先生'}],share_window:query.share_cursor?{current_cursor:query.share_cursor}:undefined,as_of:query.as_of||'2026-11-15T02:15:52Z'}}});
 harness.page.onLoad({tab:'customers',view_mode:'people',content_id:'content-0001',content_version:'2',as_of:routeAsOf,share_cursor:'material-window'});
 harness.page.onShow();await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(visitorQueries[0].as_of,routeAsOf);
 assert.equal(harness.page.data.shareWindowCursor,'material-window');
 assert.equal(harness.page.data.customers.length,1);

 harness.setToken('account-two');
 harness.page.onShow();
 assert.equal(harness.page.data.customers.length,0,'切账号时先清除旧账号列表');
 await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(visitorQueries[1].as_of,undefined);
 assert.equal(harness.page.data.shareWindowCursor,'');
 assert.equal(harness.page._windowAsOf,'2026-11-15T02:15:52Z');
 assert.deepEqual(Array.from(harness.page.data.customers.map(item=>item.visitor_key)),['u:8'],'切账号后只能显示新请求结果');
});

test('分享Tab首次保留路由as_of，切账号后不得复用旧时间快照',async()=>{
 const shareQueries=[];
 const routeAsOf='2026-11-15T02:15:47Z';
 const harness=runtime([],{listMyShares:async query=>{shareQueries.push(query);return{items:[],as_of:query.as_of||'2026-11-15T02:15:52Z'}}});
 harness.page.onLoad({tab:'shares',as_of:routeAsOf});
 harness.page.onShow();await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(shareQueries[0].as_of,routeAsOf);

 harness.setToken('account-two');
 harness.page.onShow();await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(shareQueries[1].as_of,undefined);
 assert.equal(harness.page._drillAsOf,'');
});

test('合集和缺少固定版本的内容不绑定管理预览，内容区域回退客户卡入口',()=>{
 const {page,navigation}=runtime([]);page.setData({customerVisits:[
  {route_key:'pages/collectionreader/collectionreader',content_id:'collection-1',content_version:2,can_manage_preview:false},
  {route_key:'pages/contentreader/contentreader',content_id:'content-1',content_version:0,can_manage_preview:false},
 ]});
 page.openVisitContent({currentTarget:{dataset:{index:0}}});page.openVisitContent({currentTarget:{dataset:{index:1}}});
 assert.equal(navigation.length,0);
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml,/catchtap="{{item\.can_manage_preview \? 'openVisitContent' : 'openVisitCustomer'}}"/);
});

test('封面解析失败只降级单卡，不阻塞访问列表',async()=>{
 const {page,warnings}=runtime(feed,{downloadWorkbenchMedia:async()=>{throw Object.assign(new Error('private url must not log'),{statusCode:403})}});page._token='login-token';page._epochCustomers=1;await page.loadCustomerVisits(true,1);
 await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(page.data.customerVisits.length,2);
 assert.equal(page.data.customerVisits[0].cover_error,true);
 assert.equal(warnings[0][1].view_id,'v1');assert.equal(warnings[0][1].status,403);assert.doesNotMatch(JSON.stringify(warnings),/private url/);
});

test('a delayed image error cannot clear a refreshed card or another account', () => {
 const {page,setToken}=runtime([]);page._token='login-token';
 page.setData({customerVisits:[{visit_key:'key',cover:'wxfile://new',cover_error:false}]});
 const error=cover=>page.onVisitCoverError({currentTarget:{dataset:{key:'key',cover}}});
 error('wxfile://old');
 assert.equal(page.data.customerVisits[0].cover,'wxfile://new');
 setToken('other-account');
 error('wxfile://new');
 assert.equal(page.data.customerVisits[0].cover,'wxfile://new');
 setToken('login-token');
 error('wxfile://new');
 assert.equal(page.data.customerVisits[0].cover,'');
 assert.equal(page.data.customerVisits[0].cover_error,true);
});

test('封面同时有 url 和 media_id 时优先读取可发布URL，不要求素材管理权限',async()=>{
 let downloads=0,resolvedURL='';
 const relativeURL='/api/v1/miniprogram/tracking/media/1234567890abcdef1234567890abcdef';
 const withPublishedCover=[{...feed[0],cover:{media_id:'private-media',url:relativeURL,kind:'image'}}];
 const protectedMedia={resolveProtectedMediaURL:async url=>{resolvedURL=url;if(!url.startsWith('https://'))throw new Error('素材地址无效');return url}};
 const {page}=runtime(withPublishedCover,{protectedMedia,downloadWorkbenchMedia:async()=>{downloads++;throw new Error('403')}});page._token='login-token';page._epochCustomers=1;await page.loadCustomerVisits(true,1);
 await new Promise(resolve=>setTimeout(resolve,0));
 assert.equal(downloads,0);assert.equal(resolvedURL,'https://api.jiadilingguang.com'+relativeURL);assert.equal(page.data.customerVisits[0].cover,resolvedURL);
});

test('WXML保留三个业务视角并以逐次卡为主视图',()=>{
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml,/>客户查看</);assert.match(wxml,/>素材跟踪</);assert.match(wxml,/>分享记录</);
 assert.match(wxml,/item\.intent_text/);assert.match(wxml,/customerVisits/);assert.match(wxml,/item\.progress_text/);assert.match(wxml,/item\.source_text/);
 assert.match(wxml,/item\.media_icon/);
 assert.match(wxml,/binderror="onVisitCoverError"/);
 assert.match(wxml,/catchtap="chooseCustomerView"/);assert.doesNotMatch(wxml,/class="feed-toolbar"/);
 assert.match(wxml,/class="customer-filters"[\s\S]*sourceOptions[\s\S]*customerViewMode === 'people'[\s\S]*sortOptions/);
 assert.match(wxml,/wx:for="{{rangeOptions}}"/);assert.match(source(),/['"]自定义['"]/);assert.match(source(),/按客户汇总/);
});

test('经同事分享进来的访问标为同事分享，不会写成来自我的分享', async () => {
 const base={...feed[0]};
 const items=[
  {...base,view_id:'mine',share_id:'share-mine',source:{kind:'share',channel:'app_message'},shared_by_me:true},
  {...base,view_id:'other',shared_by_me:false,share_id:'share-customer',source:{kind:'share',channel:'app_message'}},
  {...base,view_id:'colleague',share_relation:'colleague',share_id:'share-colleague',source:{kind:'share',channel:'app_message'},shared_by_me:false},
  {...base,view_id:'direct',share_id:'',source:{kind:'direct'},shared_by_me:false},
  // 旧接口没有分享人关系时，分享编号本身不能证明发起人。
  {...base,view_id:'legacy',share_id:'share-legacy',source:{kind:'share',channel:'app_message'}},
  // 入场分享的记录已读不到：分不清是我的链接还是同事的链接，不能猜。
  {...base,view_id:'orphan',share_id:'share-gone',source:{kind:'share',reason:'share_unresolved'}},
 ];
 const {page}=runtime(items);page._token='login-token';await page.loadCustomerVisits(true);
 const labels=Object.fromEntries(Array.from(page.data.customerVisits,row=>[row.visit_key,row.source_text]));
 assert.equal(page.data.customerVisits.length,6);
 assert.equal(labels.other,'他人分享 · 微信分享');
 assert.match(labels.mine,/来自我的分享/);
 assert.equal(labels.colleague,'同事分享 · 微信分享');
 assert.equal(labels.direct,'直接访问');
 assert.match(labels.legacy,/分享人未确认/);
 assert.equal(labels.orphan,'分享人未确认');
});

test('按人和按次保留渠道、按整份快照显示人数并区分两类截断', async()=>{
 const queries=[];
 const query=async q=>{queries.push(q);return {items:[],view_count:32,identified_count:7,anonymous_count:3,events_truncated:true,project_activities_truncated:true}};
 const {page}=runtime([],{listMyVisits:query,listMyVisitors:query});
 page.onLoad({});page._token='login-token';
 await page.selectSource({detail:{value:1}});
 page.data.customerViewMode='people';
 await page.reloadCustomerView();
 assert.deepEqual(queries.map(q=>q.channel),['app_message','app_message']);
 assert.equal(page.data.customerSummary,'已统计 账号 7 · 匿名 3 · 查看 32 次');
 assert.ok(page.data.eventsTruncated && page.data.projectActivitiesTruncated);
 assert.match(page.customerContextQuery(),/channel=app_message/);
 page.acceptShareWindow({events_truncated:true},true);
 assert.ok(page.data.materialEventsTruncated);
 page.narrowDates();assert.equal(page.data.customRangeOpen,true);
 page.acceptShareWindow({identified_count:7,anonymous_count:3,view_count:32,project_only_count:2});
 assert.equal(page.data.customerBreakdown,'看过公开内容的账号 5 · 仅看项目 2');
 page.acceptShareWindow({identified_count:7,anonymous_count:3,view_count:32,project_only_count:2,events_truncated:true});
 assert.equal(page.data.customerBreakdown,'');
 page.clearAuthorizedData();assert.equal(page.data.customerSummary,'');
});

test('今日传播按客户合并，两种列表都带上时间快照和来源，换账号、无权及截断时不显示', async () => {
 const daily = [
  {visitor_key:'u:77',nickname:'王先生',identified_count:2,anonymous_count:1,view_count:5,last_view:'2026-12-12T08:10:00Z'},
  {visitor_key:'u:88',nickname:'郭女士',identified_count:1,view_count:2,last_view:'2026-12-12T06:00:00Z'},
 ];
 const response = {items:[],as_of:'2026-12-12T08:15:00Z',forwarding_today:daily,forwarding_customers:2};
 for(const mode of ['visits','people']){
  const {page,navigation,setToken}=runtime([],{listMyVisits:async()=>response,listMyVisitors:async()=>response});
  page.onLoad({view_mode:mode,content_id:'c-1',content_version:'3',route_key:'pages/contentreader/contentreader'});
  page._token='login-token';
  page.setData({customerChannel:'app_message'});
  if(mode==='people') await page.loadCustomers(true);
  else await page.loadCustomerVisits(true);
  assert.equal(page.data.forwardingCustomers,2);
  assert.equal(page.data.forwardingToday[0].time,'16:10');
  assert.equal(page.data.forwardingToday[0].result,'带来 2 个账号、1 个匿名访客，查看 5 次');
  assert.equal(page.data.forwardingExpanded,false);
  page.toggleForwardingToday();
  assert.equal(page.data.forwardingExpanded,true);
  const click={currentTarget:{dataset:{index:1}}};
  page.openForwarding(click);
  assert.equal(navigation.length,1);
  const params=new URLSearchParams(navigation[0].split('?')[1]);
  assert.equal(params.get('visitor'),'u:88');
  assert.equal(params.get('focus'),'forwarding');
  assert.equal(params.get('as_of'),response.as_of);
  assert.equal(params.get('channel'),'app_message');
  assert.equal(params.get('content_id'),'c-1');
  assert.equal(params.get('content_version'),'3');
  setToken('another');
  page.openForwarding(click);
  assert.equal(navigation.length,1);
  page.acceptShareWindow({...response,events_truncated:true});
  assert.equal(page.data.forwardingToday.length,0);
  page.acceptShareWindow(response);
  page.authorizationFailure({statusCode:403});
  assert.equal(page.data.forwardingToday.length,0);
  assert.equal(page.data.forwardingExpanded,false);
 }
 assert.match(fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8'),/今日传播动态/);
});

test('首屏先显示真实查看，补齐时沿用快照，意向和项目不完整分别说明', async()=>{
 const calls=[];let finish;
 const asOf='2026-12-12T09:00:00Z';
 const {page}=runtime([], {listMyVisits:async query=>{
  calls.push({...query});
  if(query.preview===1)return {items:feed,as_of:asOf,summary_pending:true};
  return new Promise(resolve=>{finish=resolve});
 }});
 page.onLoad({});page._token='login-token';
 const request=page.loadCustomerVisits(true);
 await settlePage();
 assert.equal(calls[0].preview,1);
 assert.equal(page.data.customerVisits.length,2);
 assert.equal(page.data.customerVisitLoading,false);
 assert.equal(page.data.summaryPending,true);
 assert.equal(page.data.customerVisitsCursor,'');
 assert.equal(calls[1].as_of,asOf);
 assert.equal(calls[1].preview,undefined);
 assert.equal(calls[1].read_summary,undefined);
 finish({items:feed,as_of:asOf,next_cursor:'next',intent_truncated:true,intent_window_days:14,view_count:2,identified_count:1,anonymous_count:1});
 await request;
 assert.equal(page.data.summaryPending,false);
 assert.equal(page.data.intentTruncated,true);
 assert.equal(page.data.eventsTruncated,false);
 assert.equal(page.data.intentWindowDays,14);
 assert.equal(page.data.customerVisits[0].intent_text,'');
 assert.equal(page.data.customerVisitsCursor,'next');
 assert.equal(page.data.customerVisits.length,2);
 page.acceptShareWindow({events_truncated:true,intent_window_days:14});
 assert.equal(page.data.eventsTruncated,true);
 assert.equal(page.data.intentTruncated,false);
 page.clearAuthorizedData();
 assert.equal(page.data.intentWindowDays,0);
});

test('首屏汇总迟到时换账号不会回填，意向、项目和关键词筛选直接查全量',async()=>{
 let finish;const calls=[];
 const {page,setToken}=runtime([],{listMyVisits:async q=>{
  calls.push({...q});
  if(q.preview===1 && calls.length===1)return {items:feed,as_of:'2026-12-12T00:00:00Z',summary_pending:true};
  if(calls.length===2)return new Promise(resolve=>{finish=resolve});
  return {items:[]};
 }});
 page.onLoad({});page._token='login-token';page._tokenInitialized=true;
 const job=page.loadCustomerVisits(true);await settlePage();
 assert.equal(calls.length,2);
 setToken('new');await page.onShow();await settlePage();
 finish({items:feed,view_count:30,identified_count:1});await job;
 assert.equal(page.data.customerVisits.length,0);
 assert.doesNotMatch(page.data.customerSummary,/30/);
 await page.selectSource({detail:{value:6}});
 assert.equal(calls.at(-1).channel,'project');
 assert.equal(calls.at(-1).preview,undefined);
 assert.match(page.customerContextQuery(),/channel=project/);
 page.setData({customerChannel:'',customerIntent:'high'});await page.loadCustomerVisits(true);
 assert.equal(calls.at(-1).preview,undefined);
 page.setData({customerIntent:'',customerQuery:'张'});await page.loadCustomerVisits(true);
 assert.equal(calls.at(-1).preview,undefined);
});

test('切换设备时区后查看卡片仍按北京时间显示跨日时刻',async()=>{
 const {page}=runtime([{...feed[0],occurred_at:'2026-11-12T16:01:00Z'}]);
 page._token='login-token'; await page.loadCustomerVisits(true);
 assert.equal(page.data.customerVisits[0].occurred_text,'11-13 00:01');
 assert.match(page.data.customerVisits[0].occurred_short_text,/00:01$/);
});

test('阅读截断后每张卡只显示已统计次数，按人不使用累计文案', async () => {
 const {page}=runtime([], {
  listMyVisits:async()=>({items:feed,events_truncated:true}),
  listMyVisitors:async()=>({items:[{...feed[0].visitor,page_views:3}],events_truncated:true}),
 });
 page._token='login-token';
 await page.loadCustomerVisits(true);
 assert.equal(page.data.customerVisits[0].views_short_text,'已统计3次');
 await page.loadCustomers(true);
 assert.match(page.data.customers[0].activity_summary_text,/^已统计3次/);
});

test('逐条查看依据只复制脱敏核查编号与北京日期，换号后旧弹窗失效',async()=>{
 let modal;
 const {page,clipboard,setToken}=runtime([{...feed[0],share_id:'secret-card',shared_by_me:true,check_code:'V-0123456789abcdef'}],{showModal:value=>{modal=value}});
 page._token='login-token';await page.loadCustomerVisits(true);
 page.explainVisit({currentTarget:{dataset:{index:0}}});
 assert.match(modal.content,/来自我的分享/);
 assert.match(modal.content,/无法确认最后转发人/);
 assert.doesNotMatch(modal.content,/secret-card|张先生|u:7|content-0001|现代简约/);
 modal.success({confirm:true});
 assert.deepEqual(clipboard,['2026-11-13 V-0123456789abcdef']);
 setToken('different'); modal.success({confirm:true});
 assert.equal(clipboard.length,1);
});

const snapshot='2026-12-12T06:00:00Z';
function readPage(items, cursor='') {
 return {items, next_cursor:cursor, as_of:snapshot, read_page:true, summary_pending:true};
}

test('明细独立翻页，迟到的截断汇总只补齐同来源同编号的行，不替换明细游标、封面和顺序',async()=>{
 const calls=[];let resolveSummary;
 const note={...feed[0],kind:'note_view',project_id:'project',title:'项目目录',visitor:feed[0].visitor,cover:null};
 const {page}=runtime([], {listMyVisits:async query=>{
  calls.push({...query});
  if(query.preview)return readPage([feed[0],note],'rows2');
  if(query.cursor==='rows2')return readPage([note,feed[1]],'rows3');
  return new Promise(resolve=>{resolveSummary=resolve});
 }});
 page.onLoad({});page._token='login-token';
 const load=page.loadCustomerVisits(true);await settlePage();
 assert.equal(calls[0].read_page,1);
 assert.equal(calls[1].read_page,undefined);
 assert.equal(calls[1].read_summary,1);
 assert.equal(calls[1].preview,undefined);
 assert.equal(calls[1].as_of,snapshot);
 assert.equal(page.data.customerVisitsCursor,'rows2');
 assert.equal(page.data.customerVisits.length,2);
 assert.equal(page.data.customerVisits[0].intent_text,'');
 assert.equal(page.data.customerVisits[0].views_short_text,'');
 assert.equal(page.data.customerVisits[0].progress_text,'进度80%');
 assert.equal(page.data.customerVisits[0].cover,'temp://cover-1');
 await page.loadMoreCustomerVisits();
 assert.equal(calls[2].read_page,1);
 assert.equal(calls[2].preview,undefined);
 assert.equal(calls[2].cursor,'rows2');
 assert.equal(calls[2].as_of,snapshot);
 assert.equal(page.data.summaryPending,true);
 resolveSummary({read_summary:true,items:[{view_id:'v1',visitor:{intent:{level:'high'}},content_page_views:3}, {...feed[0],view_id:'unseen'}],view_count:123,identified_count:1,events_truncated:true,next_cursor:'aggregate-next',as_of:snapshot});
 await load;
 assert.equal(page.data.customerVisitsCursor,'rows3');
 assert.deepEqual(Array.from(page.data.customerVisits,row=>row.title),[feed[0].title,note.title,feed[1].title]);
 assert.equal(page.data.customerVisits[0].views_short_text,'已统计3次');
 assert.equal(page.data.customerVisits[0].intent_text,'高意向');
 assert.equal(page.data.customerVisits[1].intent_text,'');
 assert.equal(page.data.customerVisits[2].views_short_text,'');
 assert.equal(page.data.customerVisits[0].cover,'temp://cover-1');
 assert.match(page.data.customerSummary,/已统计.*123/);
});

test('汇总和下一页网络失败可分别重试，空页继续使用原游标链、90天日期和截止时间',async()=>{
 const calls=[];let summaries=0, attempts=0;
 const {page}=runtime([], {listMyVisits:async q=>{
  calls.push({...q});
  if(q.preview)return readPage([],'rows2');
  if(q.cursor==='rows2' && ++attempts===1)throw new Error('页面网络超时');
  if(q.cursor==='rows2')return readPage([feed[0]],'rows3');
  if(q.cursor==='rows3')return readPage([{...feed[1],visible_ms:0}]);
  if(++summaries===1)throw new Error('汇总超时');
  return {read_summary:true,items:[feed[0]],as_of:snapshot,view_count:50,identified_count:2,next_cursor:'aggregate'};
 }});
 page.onLoad({});page._token='login-token';
 page.setData({customStartDate:'2026-09-14',customEndDate:'2026-12-12'});
 await page.applyCustomRange();
 assert.equal((Date.parse(calls[0].end)-Date.parse(calls[0].start))/86400000,90);
 assert.equal(page.data.customerVisitsCursor,'rows2');
 assert.equal(page.data.customerVisitError,'');
 assert.match(page.data.summaryError,/汇总/);
 await page.loadMoreCustomerVisits();
 assert.equal(page.data.customerVisitsCursor,'rows2');
 assert.match(page.data.customerVisitMoreError,/超时/);
 assert.equal(page.data.customerVisitError,'');
 await page.loadMoreCustomerVisits();
 assert.equal(page.data.customerVisitMoreError,'');
 assert.equal(page.data.customerVisits.length,1);
 assert.match(page.data.summaryError,/汇总/);
 await page.retryVisitSummary();
 assert.equal(page.data.summaryError,'');
 assert.match(page.data.customerSummary,/50/);
 assert.equal(page.data.customerVisitsCursor,'rows3');
 assert.equal(calls.at(-1).cursor,undefined);
 assert.equal(calls.at(-1).read_page,undefined);
 assert.equal(calls.at(-1).read_summary,1);
 await page.loadMoreCustomerVisits();
 assert.equal(page.data.customerVisits.length,2);
 assert.equal(page.data.customerVisits[1].duration_short_text,'停留未采集');
 assert.equal(page.data.customerVisitsCursor,'');
 assert.equal(page.data.summaryPending,false);
 assert.match(page.data.customerSummary,/50/);
 for(const q of calls.slice(1)){
  assert.equal(q.start,calls[0].start); assert.equal(q.end,calls[0].end); assert.equal(q.as_of,snapshot);
 }
});

test('明细游标失效或权限改变时清理旧列表，首屏汇总回执不能恢复旧数据',async()=>{
 for(const statusCode of [400,409,401,403]){
  let finish;
  const {page}=runtime([], {listMyVisits:async q=>{
   if(q.preview)return readPage([feed[0]],'rows2');
   if(q.cursor)throw Object.assign(new Error('游标失效'),{statusCode});
   return new Promise(resolve=>{finish=resolve});
  }});
  page.onLoad({});page._token='login-token';
  const first=page.loadCustomerVisits(true);await settlePage();
  await page.loadMoreCustomerVisits();
  finish({items:feed,as_of:snapshot,identified_count:99,view_count:123});await first;
  assert.equal(page.data.customerVisits.length,0);
  assert.equal(page.data.customerVisitsCursor,'');
  assert.equal(page.data.customerSummary,'');
  if(statusCode===401||statusCode===403)assert.equal(page.data.authorization,null);
  else assert.match(page.data.customerVisitError,/刷新/);
 }
});

test('切换账号后抛弃旧汇总和旧下一页，翻页期间不会重复发出同一请求',async()=>{
 let summary,more;const calls=[];
 const {page,setToken}=runtime([], {listMyVisits:async q=>{
  calls.push(q);
  if(calls.length===1)return readPage([feed[0]],'rows2');
  if(calls.length===2)return new Promise(r=>{summary=r});
  if(calls.length===3)return new Promise(r=>{more=r});
  return {items:[],as_of:'2026-12-13T06:00:00Z'};
 }});
 page.onLoad({});page._token='login-token';page._tokenInitialized=true;
 const first=page.loadCustomerVisits(true);await settlePage();
 const second=page.loadMoreCustomerVisits();await settlePage();
 assert.equal(calls.length,3);
 summary({read_summary:true,items:feed,as_of:snapshot,view_count:2});await first;
 assert.equal(page.data.customerVisitLoadingMore,true);
 await page.loadMoreCustomerVisits();assert.equal(calls.length,3);
 setToken('replacement');await page.onShow();await settlePage();
 more(readPage(feed,'old'));await second;
 assert.equal(page.data.customerVisits.length,0);
 assert.equal(page.data.customerSummary,'');
 assert.equal(page.data.customerVisitsCursor,'');
});

test('跨越千条明细时每次只传新增页，封面和晚到汇总使用逐行更新',async()=>{
 let finish;
 const {page}=runtime([], {listMyVisits:async q=>{
  if(!q.read_page)return q.preview ? {items:[]} : new Promise(r=>{finish=r});
  const index=Number(q.cursor||0);
  return readPage(Array.from({length:20},(_,n)=>({...feed[0],view_id:'row-'+(index*20+n),cover:n?null:feed[0].cover})), index<59 ? String(index+1) : '');
 }});
 page.onLoad({});page._token='login-token';
 let largest=0; const apply=page.setData.bind(page);
 page.setData=patch=>{largest=Math.max(largest,Buffer.byteLength(JSON.stringify(patch)));apply(patch)};
 const initial=page.loadCustomerVisits(true);await settlePage();
 for(let n=1;n<60;n++)await page.loadMoreCustomerVisits();
 assert.equal(page.data.customerVisits.length,1200);
 finish({read_summary:true,items:[{...feed[0],view_id:'row-0'}],as_of:snapshot,view_count:1200});await initial;await settlePage();
 assert.equal(page.data.customerVisits[0].intent_text,'高意向');
 assert.equal(page.data.customerVisits[1180].cover,'temp://cover-1');
 assert.ok(largest<100*1024, 'setData 更新过大 '+largest);
 assert.ok(Buffer.byteLength(JSON.stringify(page.data.customerVisits))>1024*1024);
});

test('从分享页隐藏再回到有指定时间范围的明细，重新绑定已验证的快照和游标',async()=>{
 const calls=[];
 const {page}=runtime([], {listMyVisits:async q=>{
  calls.push({...q});
  if(q.read_summary)return {as_of:snapshot,read_summary:true,items:[]};
  return readPage([feed[0]],'next-read');
 }});
 const start='2026-11-30T16:00:00.000Z',end='2026-12-12T16:00:00.000Z';
 page.onLoad({range_index:4,start,end,as_of:snapshot});
 await page.onShow();await settlePage();
 switchTab(page,'shares');page.onHide();await page.onShow();await settlePage();
 switchTab(page,'customers');await settlePage();
 assert.equal(calls.filter(q=>q.read_page).length,2);
 assert.equal(calls.at(-2).start,start);
 assert.equal(calls.at(-2).end,end);
 assert.equal(calls.at(-2).as_of,snapshot);
});

test('汇总先完成时，后续明细只能继承同账号、同来源和同一编号的指标',async()=>{
 const {page}=runtime([], {listMyVisits:async q=>{
  if(q.read_summary)return {as_of:snapshot,read_summary:true,items:[feed[0],feed[1]]};
  if(!q.cursor)return readPage([],'later');
  return readPage([feed[0],{...feed[1],visitor:{visitor_key:'u:77',nickname:'其他账号'}}]);
 }});
 page.onLoad({});page._token='login-token';
 await page.loadCustomerVisits(true);
 await page.loadMoreCustomerVisits();
 assert.equal(page.data.customerVisits[0].intent_text,'高意向');
 assert.equal(page.data.customerVisits[1].intent_text,'');
 assert.equal(page.data.customerVisits[1].views_short_text,'');
});

test('旧素材链接进入新版客户列表后，详情和下一页仅延续本次授权的筛选与快照',async()=>{
 const queries=[];
 const asOf='2026-11-13T08:00:00Z';
 const {page,navigation}=runtime([], {listMyVisitors:async query=>{
  queries.push({...query});
  return {items:[{visitor_key:'u:7',nickname:'张先生'}],as_of:asOf,next_cursor:'people-next'};
 }});
 page.onLoad({tab:'customers',view_mode:'people',channel:'timeline',content_id:'content-0001',content_version:'2',route_key:'pages/contentreader/contentreader',share_cursor:'stale-window',as_of:asOf});
 page._token='login-token';
 await page.loadCustomers(true);
 page.openCustomer({currentTarget:{dataset:{index:0}}});
 const params=new URL('https://example.invalid'+navigation[0]).searchParams;
 assert.equal(params.has('share_cursor'),false);
 assert.equal(params.get('channel'),'timeline');
 assert.equal(params.get('content_id'),'content-0001');
 assert.equal(params.get('content_version'),'2');
 assert.equal(params.get('as_of'),asOf);
 await page.loadCustomers(false);
 assert.equal(queries[1].share_cursor,undefined);
 assert.equal(queries[1].cursor,'people-next');
 assert.equal(queries[1].as_of,asOf);
 assert.equal(queries[1].channel,'timeline');
});


test('同账号同机构复核通过后，四个栏目在新列表到达前都保留原行和快照', async () => {
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 for(const [tab,mode,list,flag,asOf,method,row] of [
  ['customers','visits','customerVisits','customerVisitLoading','customerVisitsAsOf','listMyVisits',feed[0]],
  ['customers','people','customers','customerLoading','customers_as_of','listMyVisitors',feed[0].visitor],
  ['materials','','materials','materialLoading','materials_as_of','listMyContentStats',feed[0]],
  ['shares','','items','loading','as_of','listMyShares',{share_id:'old',status:'published'}],
 ]) {
  let finish, requests=0;
  const {page}=runtime([],{[method]:async()=>++requests===1?{items:[row],as_of:snapshot,next_cursor:'old'}:new Promise(resolve=>{finish=resolve})});
  page.onLoad({tab,view_mode:mode});await page.onShow();await settlePage();
  const rows=page.data[list];
  assert.equal(rows.length,1,list);
  page.onHide();
  const refresh=page.onShow();
  assert.equal(page.data.authorizationLoading,true);
  await refresh;
  assert.equal(page.data[flag],true);
  assert.equal(page.data[list],rows,list);
  assert.equal(page.data[asOf],snapshot,list);
  assert.ok(wxml.includes('{{'+flag+' && !'+list+'.length}}'),list);
  finish({items:[],as_of:'2026-12-13T06:00:00Z'});await settlePage();
  assert.equal(page.data[list].length,0,list);
  assert.equal(page.data[asOf],'2026-12-13T06:00:00Z',list);
 }
});

test('跟踪页更改查询、所属机构或失去权限时，旧行不能出现在新条件下', async () => {
 let org=1, finish, requests=0;
 const {page}=runtime([],{
  workbenchAuthorization:async()=>({allowed:true,status:'active',organization_id:org}),
  listMyVisits:async()=>++requests===1?{items:[feed[0]],as_of:snapshot}:new Promise((resolve,reject)=>{finish={resolve,reject}}),
 });
 page.onLoad({});await page.onShow();await settlePage();
 const changed=page.selectSource({detail:{value:1}});
 assert.equal(page.data.customerVisits.length,0);
 finish.resolve({items:[feed[1]],as_of:snapshot});await changed;
 assert.equal(page.data.customerVisits.length,1);
 page.onHide();org=2;
 const previous=page.setData.bind(page);
 page.setData=patch=>{
  previous(patch);
  if(page.data.authorization?.organization_id===2&&page.data.customerVisitLoading)
   assert.equal(page.data.customerVisits.length,0);
 };
 await page.onShow();assert.equal(page.data.customerVisits.length,0);
 finish.resolve({items:[feed[1]],as_of:snapshot});await settlePage();
 page.setData=previous;
 const retry=page.reloadCustomerVisits();
 finish.reject(Object.assign(new Error('授权已撤销'),{statusCode:403}));await retry;
 assert.equal(page.data.customerVisits.length,0);
 assert.equal(page.data.authorization,null);
});

test('四个跟踪首屏使用列表内的当前授权，查看汇总只接受相同截止时间',async()=>{
 const grant={allowed:true,status:'active',organization_id:7};
 for(const [tab,view,method] of [['customers','visits','listMyVisits'],['customers','people','listMyVisitors'],['materials','visits','listMyContentStats'],['shares','visits','listMyShares']]){
  const calls=[];
  const {page}=runtime([],{
   presentWorkbenchAuthorization:v=>v,
   workbenchAuthorization:async()=>{calls.push('authorization');return grant},
   [method]:async q=>{
    calls.push(q);
    const summary={read_summary:true,as_of:snapshot,items:[feed[0]],view_count:7};
    if(q.read_summary)return summary;
    return {...readPage(method==='listMyVisits'?[feed[0]]:[]),workbench_authorization:grant,initial_summary:summary}
   },
  });
  page.onLoad({tab,view_mode:view});
  await page.onShow();await settlePage();
  assert.equal(calls.length,1,method);
  assert.equal(calls[0].with_authorization,1);
  assert.equal(page.data.authorization.organization_id,7);
  assert.equal(page.data.authorizationLoading,false);
  if(method==='listMyVisits')assert.match(page.data.customerSummary,/查看 7 次/);
 }
});

test('旧服务回退到独立鉴权，错期汇总重新取数，晚到的授权不能恢复已撤销的客户行',async()=>{
 const grant={allowed:true,status:'active',organization_id:7};
 const calls=[];let late,deny=false;
 const {page}=runtime([],{
  presentWorkbenchAuthorization:v=>v,
  workbenchAuthorization:async()=>{calls.push('authorization');return grant},
  listMyVisits:async q=>{
   calls.push(q);
   if(deny)throw Object.assign(new Error('授权已撤销'),{statusCode:403});
   if(q.read_summary)return {read_summary:true,as_of:snapshot,items:[feed[0]],view_count:8};
   if(late===null)return new Promise(resolve=>{late=resolve});
   return {...readPage([feed[0]]),initial_summary:{read_summary:true,as_of:'other',view_count:100}}
  },
 });
 page.onLoad({});await page.onShow();await settlePage();
 assert.equal(calls[0].with_authorization,1);
 assert.equal(calls[1],'authorization');
 assert.equal(calls[2].read_page,1);
 assert.equal(calls[3].as_of,snapshot);
 assert.match(page.data.customerSummary,/查看 8 次/);
 late=null;const first=page.onShow();await settlePage();
 deny=true;await page.onShow();await settlePage();
 late({...readPage([feed[0]]),workbench_authorization:grant});await first;await settlePage();
 assert.equal(page.data.authorization,null);
 assert.equal(page.data.customerVisits.length,0);
 assert.equal(page.data.authorizationLoading,false);
});

test('可选客户接口关闭或暂时不可用仍能在核对授权后看分享，拒绝访问时禁止降级',async()=>{
 for(const statusCode of [404,503,401,403,428]){
  let verified=0,shares=0;
  const grant={status:'active',organization_id:7,allowed:true};
  const {page}=runtime([],{
   presentWorkbenchAuthorization:v=>v,
   workbenchAuthorization:async()=>{verified++;return grant},
   listMyVisits:async()=>{throw Object.assign(new Error('不可用'),{statusCode})},
   listMyShares:async()=>{shares++;return {items:[],workbench_authorization:grant}},
  });
  page.onLoad({});page.data.customerVisits=[feed[0]];
  await page.onShow();await settlePage();
  assert.equal(page.data.customerVisits.length,0);
  switchTab(page,'shares');await settlePage();
  const recover=statusCode===404||statusCode===503;
  assert.equal(verified,recover?1:0,'secondary verification '+statusCode);
  assert.equal(shares,recover?1:0,'shares '+statusCode);
  assert.equal(page.data.activeTab,recover?'shares':'customers');
  if(!recover)assert.equal(page.data.authorization,null);
 }
});

test('同一机构切回栏目仍获取最新授权，拒绝后不能回显已收回的数据',async()=>{
 const grant={allowed:true,status:'active',organization_id:7};
 let count=0;
 const {page}=runtime([],{
  presentWorkbenchAuthorization:v=>v,
  listMyVisits:async()=>{
   if(++count>1)throw Object.assign(new Error('已撤权'),{statusCode:403});
   return {items:[feed[0]],workbench_authorization:grant,as_of:snapshot}
  },
  listMyShares:async()=>({items:[{share_id:'first'}],workbench_authorization:grant,as_of:snapshot}),
 });
 page.onLoad({});await page.onShow();await settlePage();
 assert.equal(page.data.customerVisits.length,1);
 switchTab(page,'shares');await settlePage();
 assert.equal(page.data.items.length,1);
 switchTab(page,'customers');
 assert.equal(page.data.customerVisits.length,0);
 await settlePage();
 assert.equal(count,2);
 assert.equal(page.data.items.length,0);
 assert.equal(page.data.authorization,null);
});

test('换号期间旧请求迟到，不能显示其授权、人数或访问明细',async()=>{
 let finish;
 const {page,setToken}=runtime([],{
  presentWorkbenchAuthorization:v=>v,
  listMyVisits:async()=>new Promise(resolve=>{finish=resolve}),
 });
 page.onLoad({});const load=page.onShow();await settlePage();setToken('new-account');
 finish({...readPage([feed[0]]),workbench_authorization:{allowed:true,status:'active',organization_id:7}});
 await load;await settlePage();
 assert.equal(page.data.customerVisits.length,0);
 assert.equal(page.data.authorization,null);
 assert.equal(page.data.customerSummary,'');
});

test('素材带入首次统计和封面，同账号同机构权限收窄后空列表不显示旧汇总或迟到事件',async()=>{
 let send,visible=true;
 const grant={allowed:true,status:'active',organization_id:7};
 const {page}=runtime([],{
  presentWorkbenchAuthorization:v=>v,
  listMyVisitors:async()=>({items:visible?[feed[0].visitor]:[],workbench_authorization:grant,as_of:snapshot}),
 });
 page.getOpenerEventChannel=()=>({on(name,handler){send=handler}});
 page.onLoad({content_id:'content-one',content_version:1,route_key:'',title:'原方案',view_mode:'people',as_of:snapshot});
 const summary={content_id:'content-one',content_version:1,route_key:'',summary_as_of:snapshot,summary_start:page.data.filterStart,summary_end:page.data.filterEnd,visitor_count:12,views:35,cover:'wxfile://original'};
 send(summary);
 await page.onShow();await settlePage();
 assert.equal(page.data.materialSummary.visitor_count,12);
 assert.equal(page.data.materialSummary.views,35);
 assert.equal(page.data.materialSummary.cover,'wxfile://original');
 page.onHide();visible=false;
 await page.onShow();await settlePage();
 send(summary);
 assert.equal(page.data.customers.length,0);
 assert.equal(page.data.materialSummary,null);
 assert.equal(page.data.contentTitle,'');
});

test('栏目切换把新标题和加载状态同步提交，不让原栏目闪过空列表',async()=>{
 const grant={allowed:true,status:'active',organization_id:7};
 const {page}=runtime([],{
  presentWorkbenchAuthorization:v=>v,
  listMyVisits:async()=>({items:[feed[0]],workbench_authorization:grant,as_of:snapshot}),
  listMyShares:async()=>({items:[{share_id:'new'}],workbench_authorization:grant,as_of:snapshot}),
 });
 page.onLoad({});await page.onShow();await settlePage();
 const set=page.setData.bind(page),blank=[];
 page.setData=patch=>{
  set(patch);
  const d=page.data;
  if(d.activeTab==='customers'&&!d.customerVisits.length&&!d.customerVisitLoading)blank.push('customers');
  if(d.activeTab==='shares'&&!d.items.length&&!d.loading)blank.push('shares');
 };
 switchTab(page,'shares');await settlePage();
 assert.deepEqual(blank,[]);
});

test('按人汇总只突出已核实的意向，依据不全时不显示旧意向',async()=>{
 let truncated=false;
 const {page}=runtime([], {listMyVisitors:async()=>({items:[{...feed[0].visitor,intent:{level:'high'}}],intent_truncated:truncated})});
 page._token='login-token';
 await page.loadCustomers(true);
 assert.equal(page.data.customers[0].intent_text,'高意向');
 truncated=true;
 await page.loadCustomers(true);
 assert.equal(page.data.customers[0].intent_text,'');
 const wxml=fs.readFileSync(path.join(root,'sharevisits.wxml'),'utf8');
 assert.match(wxml,/class="customer-head"[\s\S]*?item.intent_text/);
 assert.match(wxml,/class="customer-view-menu"[\s\S]*?'按人' : '按次'/);
});
