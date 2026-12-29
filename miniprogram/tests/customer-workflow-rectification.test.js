'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const { spawnSync } = require('node:child_process');

const wxmlCompiler = process.env.WXML_COMPILER || '/Applications/wechatwebdevtools.app/Contents/Resources/app.asar.unpacked/node_modules/wcc-exec/wcc';
function compiledWXML(page, data) {
  const root = path.resolve(__dirname, '../miniprogram');
  const file = `./pages/${page}/${page}.wxml`;
  const result = spawnSync(wxmlCompiler, [file], { cwd: root, encoding: 'utf8', timeout: 10000 });
  assert.equal(result.status, 0, result.stderr || result.stdout);
  const context = { window: {}, console };
  vm.createContext(context); vm.runInContext(result.stdout, context);
  // 页面正文只在授权通过后渲染；这些用例验证的是正文，默认给出已登录、已授权的状态。
  return JSON.stringify(context.$gwx(file)({ loginRequired: false, authorizationLoading: false, authorization: { allowed: true }, ...data }));
}

test('合集统计原生页面显示版本选项、撤回状态和分组计数', { skip: !fs.existsSync(wxmlCompiler) }, () => {
  const stats = {
    __profileAccessMounted: true, activeTab: 'materials', materialKind: 'collection', collectionTitle: '乡墅案例',
    collectionVersionIndex: 1, collectionVersionLabels: ['全部版本', 'V3', 'V2'],
    materials: [{ title: '乡墅案例', content_version: 3, status_text: '已撤回', visitor_count: 1, directory_views: 1, content_views: 2,
      last_visit_text: '2026-12-03 10:45' }],
  };
  const scoped = compiledWXML('sharevisits', { ...stats, collectionID: 'collection-key' });
  assert.match(scoped, /selectCollectionVersion/);
  assert.match(scoped, /"children":\["V3"\]/);
  assert.match(scoped, /已撤回/);
  assert.match(scoped, /去重访客 1 人.*目录 1 次.*作品 2 次/);
  assert.match(scoped, /最近访问 2026-12-03 10:45/);
  assert.doesNotMatch(scoped, /switchMaterialKind/);
  const unscoped = compiledWXML('sharevisits', { ...stats, collectionID: '' });
  assert.match(unscoped, /switchMaterialKind/);
  assert.match(unscoped, /搜索合集标题/);
});

function runtime(name, api) {
  api = Object.assign({ workbenchAuthorization: async () => ({ allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }) }, api);
  let definition;
  const storage = { token: 'account-one' }, navigation = [], toasts = [];
  const source = fs.readFileSync(path.join(__dirname, '../miniprogram/pages', name, name + '.ts'), 'utf8').replace(/\nexport \{\};?\s*$/, '');
  vm.runInNewContext(source, { Page: value => definition = value, require: id => id.endsWith('/visitor-presentation') ? require('../miniprogram/pages/sharevisits/visitor-presentation') : api,
    wx: { getStorageSync: key => storage[key], hideShareMenu() {}, stopPullDownRefresh() {}, navigateTo: value => navigation.push(value.url), showToast: value => toasts.push(value.title), showModal() {} },
    Date, Promise, Number, String, Set, encodeURIComponent, setTimeout, clearTimeout, console });
  const page = { ...definition, data: structuredClone(definition.data), setData(value) { Object.assign(this.data, value); } };
  page.data.authorization = { allowed: true, status: 'active', organization_name: '测试机构', expires_text: '2027.11.23' }; page.data.authorizationLoading = false;
  return { page, storage, navigation, toasts };
}

test('客户详情读取真实后端的顶层摘要，不把时长当匿名人数', async () => {
  const calls = [];
  const { page } = runtime('visitdetail', { listMyVisitorEntries: async (key, query) => {
    calls.push([key, query]);
    return { visitor_key: key, nickname: '陈先生', page_views: 4, content_count: 2, visible_ms: 200000,
      intent: { level: 'high' }, as_of: '2026-11-04T12:00:00Z',
      items: [{ view_id: 'v1', title: '庭院改造', visible_ms: 42000, video_watch_ms: 0, occurred_at: '2026-11-04T10:00:00Z' }] };
  } });
  page.onLoad({ visitor: 'u:77', as_of: '2026-11-04T12:00:00Z', start: '2026-11-01T00:00:00Z' });
  page._token = 'account-one'; page._epoch = 1;
  await page.loadCustomerEntries(true, 1);
  assert.equal(page.data.customerViews, 4);
  assert.equal(page.data.customerContents, 2);
  assert.equal(page.data.customerDuration, '3分20秒');
  assert.equal(page.data.visitor_name, '陈先生');
  assert.equal(calls[0][1].as_of, '2026-11-04T12:00:00Z');
  assert.equal(calls[0][1].start, '2026-11-01T00:00:00Z');
});

test('K04 素材钻取保持时间范围、统计快照与父分享窗口', () => {
  const h = runtime('sharevisits', {});
  h.page.setData({ rangeIndex: 1, filterStart: '2026-11-10T00:00:00Z', filterEnd: '2026-11-13T00:00:00Z', materials_as_of: '2026-11-13T00:00:00Z', shareWindowCursor:'parent-window', shareWindowIndex:2, materials: [{ content_id: 'content-one', content_version: 2, route_key:'pages/contentreader/contentreader', title: '庭院' }] });
  h.page.openMaterial({ currentTarget: { dataset: { index: 0 } } });
  const options = Object.fromEntries(new URL('https://example.invalid' + h.navigation[0]).searchParams);
  const target = runtime('sharevisits', {}).page; target.onLoad(options);
  assert.equal(target.data.rangeIndex, 1);
  assert.equal(target.filterQuery().start, '2026-11-10T00:00:00Z');
  assert.equal(target.filterQuery().end, '2026-11-13T00:00:00Z');
  assert.equal(target._drillAsOf, '2026-11-13T00:00:00Z');
  assert.equal(target.filterQuery().as_of, undefined);
  assert.equal(target.filterQuery().share_cursor, 'parent-window');
  assert.equal(target._windowAsOf, '2026-11-13T00:00:00Z');
  assert.equal(target.data.shareWindowIndex, 0);
  assert.deepEqual(Array.from(target._shareWindows), ['parent-window']);
});

test('素材访客窗口从本地0起步，进入更早段后可返回钻取初始段', async () => {
  const queries=[];const h=runtime('sharevisits',{listMyVisitors:async query=>{queries.push({...query});return {items:[],as_of:'2026-11-13T00:00:00Z',share_window:{current_cursor:query.share_cursor==='older-material'?'older-material-bound':'material-window'}};}});h.page.onLoad({tab:'customers',view_mode:'people',content_id:'content-one',content_version:'2',route_key:'pages/contentreader/contentreader',share_cursor:'parent-window',share_window_index:'2'});
  assert.equal(h.page.data.shareWindowIndex,0);assert.equal(h.page.previousShareWindow(),undefined);assert.equal(queries.length,0);
  h.page.acceptShareWindow({as_of:'2026-11-13T00:00:00Z',share_window:{current_cursor:'material-window',next_cursor:'older-material'}});
  h.page.setData({customers:[{visitor_key:'u:77',nickname:'陈先生'}],customers_as_of:'2026-11-13T00:00:00Z'});h.page.openCustomer({currentTarget:{dataset:{index:0}}});
  const query=new URL('https://example.invalid'+h.navigation[0]).searchParams;
  assert.equal(h.page.data.shareWindowCursor,'material-window');assert.equal(query.get('share_cursor'),'material-window');
  h.page._token='account-one';await h.page.nextShareWindow();assert.equal(queries[0].share_cursor,'older-material');assert.equal(h.page.data.shareWindowIndex,1);
  await h.page.previousShareWindow();assert.equal(queries[1].share_cursor,'material-window');assert.equal(h.page.data.shareWindowIndex,0);
  h.page.setData({shareWindowNext:'older-material'});await h.page.nextShareWindow();await h.page.resetShareWindow();assert.equal(queries.at(-1).share_cursor,'material-window');assert.equal(h.page.data.shareWindowIndex,0);
});

test('清除素材筛选同时丢弃素材绑定的分享窗口', async () => {
  const queries = [];
  const h = runtime('sharevisits', { listMyVisitors: async query => {
    queries.push({ ...query });
    return { items: [], as_of: '2026-11-13T00:00:00Z', share_window: { limit: 400 } };
  } });
  h.page._token = 'account-one';
  h.page.setData({ activeTab: 'customers', customerViewMode: 'people', contentFilter: 'content-one', contentVersion: 2, contentRoute: 'pages/contentreader/contentreader', shareWindowCursor: 'material-window', shareWindowIndex: 2 });
  await h.page.clearContentFilter();
  assert.equal(h.page.data.shareWindowCursor, '');
  assert.equal(h.page.data.shareWindowIndex, 0);
  assert.equal(queries[0].share_cursor, undefined);
});

test('客户详情仅对普通内容固定版本显示管理预览入口',()=>{
 const h=runtime('visitdetail',{});h.page.setData({entries:[{route_key:'pages/collectionreader/collectionreader',content_id:'collection-one',content_version:1,can_manage_preview:false},{route_key:'pages/contentreader/contentreader',content_id:'content-one',content_version:0,can_manage_preview:false}]});
 h.page.openEntryContent({currentTarget:{dataset:{index:0}}});h.page.openEntryContent({currentTarget:{dataset:{index:1}}});assert.equal(h.navigation.length,0);
 const wxml=fs.readFileSync(path.join(__dirname,'../miniprogram/pages/visitdetail/visitdetail.wxml'),'utf8');assert.match(wxml,/bindtap="{{item\.can_manage_preview \? 'openEntryContent' : ''}}"/);
});

test('原生编译树只给合法固定版本绑定管理预览点击', { skip: !fs.existsSync(wxmlCompiler) }, () => {
  const shareBase = { __profileAccessMounted: true, authorization: { allowed: true }, authorizationLoading: false, activeTab: 'customers', customerViewMode: 'visits', loading: false, rangeOptions: [], intentOptions: [], sourceOptions: [] };
  const invalidShare = compiledWXML('sharevisits', { ...shareBase, customerVisits: [{ visit_key: 'collection', title: '合集作品', can_manage_preview: false }] });
  const validShare = compiledWXML('sharevisits', { ...shareBase, customerVisits: [{ visit_key: 'content', title: '普通内容', can_manage_preview: true }] });
  assert.doesNotMatch(invalidShare, /openVisitContent|合集作品 ›/);
  assert.match(validShare, /openVisitContent|普通内容 ›/);

  const detailBase = { __profileAccessMounted: true, mode: 'customer', loading: false, loginRequired: false, denied: false, error: '', visitor_name: '陈先生', projectActivities: [], visibleProjectActivities: [] };
  const invalidDetail = compiledWXML('visitdetail', { ...detailBase, visibleEntries: [{ view_id: 'collection', title: '合集作品', can_manage_preview: false }] });
  const validDetail = compiledWXML('visitdetail', { ...detailBase, visibleEntries: [{ view_id: 'content', title: '普通内容', can_manage_preview: true }] });
  assert.doesNotMatch(invalidDetail, /openEntryContent|合集作品 ›/);
  assert.match(validDetail, /openEntryContent|普通内容 ›/);
});

test('K05 设置保存期间返回，释放旧操作UI锁且不允许旧响应覆盖新状态', async (t) => {
  let release;
  const h = runtime('messagecenter', { request: async (url, method) => {
    if (url.endsWith('/preferences') && method === 'PUT') return new Promise(resolve => release = resolve);
    if (url.endsWith('/unread-count')) return { unread_count: 0 };
    return { items: [] };
  } });
  t.after(() => h.page.onUnload());
  h.page._token = 'account-one'; h.page._epoch = 1;
  const pending = h.page.savePrefs(false, false);
  h.page.onShow(); release({}); await pending;
  assert.equal(h.page.data.prefsBusy, false);
  assert.equal(h.page.data.browseDelivery, true);
  h.page.data.bindingBusy = true; h.page.onShow();
  assert.equal(h.page.data.bindingBusy, false);
});

test('K06 初次明细保留列表快照，显式刷新才请求新快照', async () => {
  const calls = [];
  const h = runtime('visitdetail', { listMyVisitorEntries: async (_, query) => {
    calls.push({ ...query }); return { items: [], as_of: '2026-11-13T00:00:00Z' };
  } });
  h.page.onLoad({ visitor: 'u:77', as_of: '2026-11-12T00:00:00Z', start: '2026-11-10T00:00:00Z' });
  h.page._token = 'account-one'; h.page._epoch = 1;
  await h.page.loadCustomerEntries(true, 1);
  await h.page.onPullDownRefresh();
  assert.equal(calls[0].as_of, '2026-11-12T00:00:00Z');
  assert.equal(calls[1].as_of, undefined);
  assert.equal(calls[1].start, '2026-11-10T00:00:00Z');
});

test('客户详情在账号切换后拒绝旧响应', async () => {
  let resolve;
  const { page, storage } = runtime('visitdetail', { listMyVisitorEntries: () => new Promise(r => resolve = r) });
  page.onLoad({ visitor: 'u:77' }); page._token = 'account-one'; page._epoch = 1;
  const pending = page.loadCustomerEntries(true, 1); storage.token = 'account-two';
  resolve({ nickname: '旧账号客户', page_views: 3, items: [] }); await pending;
  assert.notEqual(page.data.visitor_name, '旧账号客户');
});

test('分享旧入口和素材筛选能直达分享Tab，不重置成客户', () => {
  const { page } = runtime('sharevisits', {});
  page.onLoad({ tab: 'shares', content_id: 'content-one', content_version: '2' });
  assert.equal(page.data.activeTab, 'shares');
  assert.equal(page.data.contentFilter, 'content-one');
  assert.equal(page.data.contentVersion, 2);
});

test('客户列表进入明细携带同一快照与筛选窗口', () => {
  const { page, navigation } = runtime('sharevisits', {});
  page.setData({ customers: [{ visitor_key: 'u:77', nickname: '陈先生', intent_level: 'high' }],
    customers_as_of: '2026-11-04T12:00:00Z', filterStart: '2026-11-01T00:00:00Z', filterEnd: '2026-11-04T12:00:00Z' });
  page.openCustomer({ currentTarget: { dataset: { index: 0 } } });
  const query = new URL('https://example.invalid' + navigation[0]).searchParams;
  assert.equal(query.get('as_of'), '2026-11-04T12:00:00Z');
  assert.equal(query.get('start'), '2026-11-01T00:00:00Z');
});

test('消息中心首屏不要求关联或加载外发设置，显式展开后才读取', async (t) => {
  const calls = [];
  const { page } = runtime('messagecenter', { request: async url => {
    calls.push(url);
    if (url.endsWith('/unread-count')) return { unread_count: 0 };
    if (url.endsWith('/preferences')) return { browse_delivery: true, project_delivery: true };
    return { items: [] };
  } });
  t.after(() => page.onUnload());
  page.onShow(); await new Promise(resolve => setImmediate(resolve));
  assert.equal(calls.some(url => url.includes('official-account') || url.endsWith('/preferences')), false);
  await page.toggleSettings();
  assert.equal(calls.some(url => url.endsWith('/preferences')), true);
});

test('素材封面按受保护媒体契约读取，Asset对象不会直接作为图片地址', async () => {
  let downloads = 0;
  const { page } = runtime('sharevisits', {
    listMyContentStats: async () => ({ items: [{ content_id: 'c1', content_version: 2, title: '庭院', cover: {kind:'image',media_id:'m1',url:''} }] }),
    downloadWorkbenchMedia: async id => { downloads++; assert.equal(id,'m1'); return 'wxfile://cover'; },
  });
  page._token='account-one'; await page.loadMaterials(true);
  await new Promise(resolve=>setImmediate(resolve));
  assert.equal(page.data.materials[0].cover, 'wxfile://cover');
  assert.equal(downloads,1);
});

test('原生跳转传入编码参数时只解码一次，访客和快照不会再次转义', async () => {
  let captured;
  const {page}=runtime('visitdetail',{listMyVisitorEntries:async(visitor,query)=>{captured={visitor,query};return {items:[],page_views:1}}});
  page.onLoad({visitor:'u%3A4',name:'%E9%99%88%E5%85%88%E7%94%9F',as_of:'2026-11-04T20%3A26%3A41.717493839Z'});
  assert.equal(page.data.visitor_name,'陈先生');
  page._token='account-one';page._epoch=1;await page.loadCustomerEntries(true,1);
  assert.equal(captured.visitor,'u:4');assert.equal(captured.query.as_of,'2026-11-04T20:26:41.717493839Z');
  assert.equal(page.data.visitor_name,'用户 #4 · 未设置昵称');
  const {page:shares}=runtime('sharevisits',{});shares.onLoad({tab:'shares',title:'%E5%BA%AD%E9%99%A2',content_id:'c1'});assert.equal(shares.data.contentTitle,'庭院');
});

test('K03 更早分享分段可返回上一段或最新段，明细继承来源段', async () => {
 const queries=[];
 const h=runtime('sharevisits',{listMyVisitors:async q=>{queries.push({...q});return {items:[],as_of:'2026-11-13T00:00:00Z',share_window:{limit:400,truncated:true,next_cursor:'older-segment'}};}});
 h.page.setData({customerViewMode:'people'});
 h.page._token='account-one'; await h.page.loadCustomers(true);
 await h.page.nextShareWindow();
 assert.equal(queries[1].share_cursor,'older-segment');
 assert.equal(queries[1].as_of,'2026-11-13T00:00:00Z');
 h.page.setData({customers:[{visitor_key:'u:77',nickname:'陈先生'}]});h.page.openCustomer({currentTarget:{dataset:{index:0}}});
 assert.equal(new URL('https://example.invalid'+h.navigation[0]).searchParams.get('share_cursor'),'older-segment');
 await h.page.previousShareWindow();assert.equal(queries[2].share_cursor,undefined);
 await h.page.nextShareWindow();await h.page.resetShareWindow();assert.equal(h.page.data.shareWindowCursor,'');assert.equal(h.page.data.shareWindowIndex,0);
});

test('K02 已有线索不暴露ID也保持完成状态，重读呈现本人承接摘要', async () => {
 const h=runtime('visitdetail',{convertMyVisitorToLead:async()=>({converted:true,existed:true,lead_id:0}),listMyVisitorEntries:async()=>({items:[],customer_handoff:{converted:true,status:'contacted',assigned:true},can_convert_lead:false})});
 h.page.onLoad({visitor:'u:77'});h.page._token='account-one';h.page._epoch=1;h.page.setData({canConvertLead:true});
 await h.page.convertLead();assert.equal(h.page.data.leadConverted,true);assert.equal(h.page.data.canConvertLead,false);
 await h.page.loadCustomerEntries(true);assert.equal(h.page.data.leadConverted,true);assert.match(h.page.data.handoffText,/跟进/);
});

test('K07 联系授权不足时显示原因和客户引导而不是允许必败转化', async () => {
 const h=runtime('visitdetail',{listMyVisitorEntries:async()=>({items:[],can_convert_lead:false,conversion_reason:'客户尚未授权业务联系',customer_handoff:{converted:false,contact_ready:false}})});
 h.page.onLoad({visitor:'u:77'});h.page._token='account-one';h.page._epoch=1;
 await h.page.loadCustomerEntries(true,1);assert.equal(h.page.data.canConvertLead,false);assert.match(h.page.data.conversionReason,/授权/);
});

test('K01 客户明细只展示项目活动摘要且可打开本人项目，保留公开访问统计口径', async()=>{
 const h=runtime('visitdetail',{listMyVisitorEntries:async()=>({items:[],page_views:0,project_activities:[{activity_id:'fact1',project_id:'project-one',project_name:'张宅',kind:'note_feedback',occurred_at:'2026-11-13T00:00:00Z'}]})});
 h.page.onLoad({visitor:'u:101'});h.page._token='account-one';h.page._epoch=1;await h.page.loadCustomerEntries(true,1);
 assert.equal(h.page.data.customerViews,0);assert.equal(h.page.data.projectActivities.length,1);assert.match(h.page.data.projectActivities[0].kindText,/反馈/);
 h.page.openCustomerProject({currentTarget:{dataset:{id:'project-one'}}});assert.match(h.navigation[0],/project_id=project-one/);
});

test('分享记录原生编译后显示实图和真实访客指标，左滑项提供删除按钮', { skip: !fs.existsSync(wxmlCompiler) }, () => {
 const tree=compiledWXML('sharevisits',{
  __profileAccessMounted:true,activeTab:'shares',shareSwipeID:'share',
  items:[
   {share_id:'share',cover:'wxfile://actual.jpg',title:'测试方案',visitor_count:2,page_views:3,has_visits:true,last_visit_text:'2026-11-26 14:10',self_visits_text:'本人访问 1 次'},
   {share_id:'empty',visitor_count:0,page_views:0,has_visits:false},
  ],
 });
 assert.match(tree,/wxfile:\/\/actual.jpg/);
 assert.match(tree,/2 位访客/);
 assert.match(tree,/3 次浏览/);
 assert.match(tree,/最近客户访问 2026-11-26 14:10/);
 assert.match(tree,/暂无客户访问/);
 assert.doesNotMatch(tree,/本人访问/);
 assert.match(tree,/share-card-swiped/);
 assert.match(tree,/confirmShareDelete/);
});

test('客户传播原生页面仅在授权下显示，原卡共用与新卡传播分栏展示', { skip: !fs.existsSync(wxmlCompiler) }, () => {
  const list = {
    __profileAccessMounted: true, activeTab: 'customers', customerViewMode: 'visits',
    forwardingCustomers: 2, customerVisits: [], forwardingToday: [
      { visitor_key: 'u:77', nickname: '王先生', time: '16:20', result: '带来 1 个账号，查看 3 次' },
      { visitor_key: 'u:88', nickname: '刘女士', time: '12:30', result: '带来 1 个匿名访客，查看 1 次' },
    ],
  };
  const collapsed = compiledWXML('sharevisits', list);
  assert.match(collapsed, /今日传播动态.*王先生.*带来 1 个账号，查看 3 次/);
  assert.doesNotMatch(collapsed, /刘女士/);
  assert.match(compiledWXML('sharevisits', { ...list, forwardingExpanded: true }), /刘女士/);
  assert.doesNotMatch(compiledWXML('sharevisits', { ...list, authorization: { allowed: false } }), /王先生|今日传播/);
  const detail = {
    __profileAccessMounted: true, mode: 'customer', forwardingExpanded: true,
    customerHasPublicViews: true, customerViews: 1, customerDuration: '8秒', customerContents: 1, entries: [],
    relatedProjects: [], projectActivities: [], forwarding: {
      initiated: 1, visitors: 1, views: 3, first: 1, sameCardOthers: 2, cardCount: 1, breakdown: '账号 1 · 匿名 0',
      recent: [{ index: 0, title: '庭院方案 · V2', source: '朋友圈 · 今天发起', result: '1 个访客 · 查看 3 次' }],
    },
  };
  const tree = compiledWXML('visitdetail', detail);
  assert.match(tree, /客户传播情况.*发起分享.*带来访客.*带来查看/);
  assert.match(tree, /另有 2 个访客打开过相同原卡/);
  assert.match(tree, /庭院方案 · V2.*朋友圈.*1 个访客 · 查看 3 次/);
  assert.doesNotMatch(compiledWXML('visitdetail', { ...detail, forwardingExpanded: false }), /庭院方案/);
  assert.doesNotMatch(compiledWXML('visitdetail', { ...detail, denied: true }), /客户传播情况|庭院方案/);
});

test('素材局部结果下钻不展示完整总数，三项截断和计算中分开提示', { skip: !fs.existsSync(wxmlCompiler) }, () => {
 const data={__profileAccessMounted:true,activeTab:'customers',customerViewMode:'visits',customerVisits:[],contentFilter:'work',materialSummary:{countsCurrent:true,partial:true,visitor_count:99,views:111}};
 const partial=compiledWXML('sharevisits',{...data,eventsTruncated:true,projectActivitiesTruncated:true,intentTruncated:true,intentWindowDays:14});
 assert.doesNotMatch(partial,/查看 99人|浏览 111次/);
 assert.match(partial,/阅读明细不完整/);
 assert.match(partial,/最近 100 条/);
 assert.match(partial,/14 天意向依据不全/);
 const pending=compiledWXML('sharevisits',{...data,summaryPending:true});
 assert.match(pending,/汇总与意向计算中/);
 assert.doesNotMatch(pending,/尚无可核实的打开记录/);
});

test('仅有本次核查编号的可见记录提供依据与反馈入口', { skip: !fs.existsSync(wxmlCompiler) }, () => {
 const data={__profileAccessMounted:true,activeTab:'customers',customerViewMode:'visits',customerVisits:[{visit_key:'visit-id',check_code:'V-0123456789abcdef'}]};
 assert.match(compiledWXML('sharevisits',data),/explainVisit.*依据与反馈/);
 assert.doesNotMatch(compiledWXML('sharevisits',{...data,authorization:{allowed:false}}),/explainVisit|依据与反馈/);
 assert.doesNotMatch(compiledWXML('sharevisits',{...data,customerVisits:[{visit_key:'old'}]}),/explainVisit|依据与反馈/);
});

test('明细分页期间可以继续查看，汇总异常、空白中间页和末页区分显示', { skip: !fs.existsSync(wxmlCompiler) }, () => {
 const data={__profileAccessMounted:true,activeTab:'customers',customerViewMode:'visits',customerVisits:[],readPage:true,customerVisitsCursor:'older'};
 const empty=compiledWXML('sharevisits',{...data,summaryError:'汇总超时'});
 assert.match(empty,/retryVisitSummary/);
 assert.match(empty,/loadMoreCustomerVisits/);
 assert.doesNotMatch(empty,/尚无可核实的打开记录/);
 const partial=compiledWXML('sharevisits',{...data,eventsTruncated:true,projectActivitiesTruncated:true,customerVisitMoreError:'明细超时',customerVisits:[{visit_key:'test-row',title:'庭院方案'}]});
 assert.match(partial,/庭院方案/);
 assert.match(partial,/明细超时/);
 assert.match(partial,/loadMoreCustomerVisits/);
 assert.doesNotMatch(partial,/100 条/);
 assert.match(partial,/项目汇总不完整/);
 const waiting=compiledWXML('sharevisits',{...data,summaryPending:true,customerVisits:[{visit_key:'row',title:'庭院方案',duration_short_text:'观看8秒'}]});
 assert.match(waiting,/观看8秒/);
 assert.match(waiting,/loadMoreCustomerVisits/);
 const end=compiledWXML('sharevisits',{...data,customerVisitsCursor:''});
 assert.match(end,/尚无可核实的打开记录/);
 assert.doesNotMatch(end,/loadMoreCustomerVisits/);
});

test('旧服务的详情游标只跟随本次绑定的分享窗口，切账号前清空快照和旧窗口', async () => {
  const requests = [];
  const { page, storage } = runtime('visitdetail', { listMyVisitorEntries: async (visitor, query) => {
    requests.push({ ...query });
    return { visitor_key: visitor, as_of: '2026-11-04T12:00:00Z', items: [], next_cursor: 'entry-next', share_window: { current_cursor: 'bound-window' } };
  } });
  page.onLoad({ visitor: 'u:77', channel: 'timeline', as_of: '2026-11-04T12:00:00Z', share_cursor: 'parent-window' });
  page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  await page.loadCustomerEntries(false);
  assert.equal(requests[0].share_cursor, 'parent-window');
  assert.equal(requests[1].share_cursor, 'bound-window');
  assert.equal(requests[1].cursor, 'entry-next');
  page.onHide();
  storage.token = 'account-two';
  page.onShow();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(requests[2].share_cursor, undefined);
  assert.equal(requests[2].cursor, undefined);
  assert.equal(requests[2].as_of, undefined);
  assert.equal(requests[2].channel, 'timeline');
});
