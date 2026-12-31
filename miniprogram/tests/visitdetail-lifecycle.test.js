'use strict';
const test=require('node:test'),assert=require('node:assert/strict'),fs=require('node:fs'),vm=require('node:vm'),path=require('node:path');
const root=path.join(__dirname,'../miniprogram/pages/visitdetail');
const source=()=>fs.readFileSync(path.join(root,'visitdetail.js'),'utf8');

test('客户详情只按本次本人账号的联系条件显示，不能用转化或旧昵称反推',async()=>{
 const details=[
  {visitor_key:'u:77',identity_state:'identified',nickname:'',customer_handoff:{contact_ready:true},can_convert_lead:false},
  {visitor_key:'u:77',identity_state:'identified',customer_handoff:{converted:true,status:'contacted',contact_ready:false}},
  {visitor_key:'u:77',identity_state:'identified',can_convert_lead:true},
  {visitor_key:'a:'+'ab'.repeat(24),identity_state:'anonymous',nickname:'历史昵称',customer_handoff:{contact_ready:true}},
  {visitor_key:'u:9',identity_state:'deleted',nickname:'旧昵称',customer_handoff:{contact_ready:true}}
 ];
 const expected=['已授权使用账号手机号联系','尚不能用账号手机号联系','联系资格未核实','',''];
 for (const [i,detail] of details.entries()){
  const page=loadPage({visitor:detail.visitor_key,name:'路由中的旧称呼'},{listMyVisitorEntries:async()=>({...detail,items:[]})});
  page.onShow();await new Promise(resolve=>setImmediate(resolve));
  assert.equal(page.data.contactLabel,expected[i]);
  assert.equal(page.data.contactReady,i===0);
  assert.equal(page.data.canLinkProject,i < 3);
  assert.doesNotMatch(page.data.visitor_name,/旧称呼|历史昵称|旧昵称/);
  if (i===0) assert.equal(page.data.visitor_name,'用户 #77 · 未设置昵称');
 }
 assert.match(fs.readFileSync(path.join(root,'visitdetail.wxml'),'utf8'),/\{\{contactLabel\}\}/);
});

test('详情重新核实及网络失败后不会沿用先前的联系许可',async()=>{
 let rejectRead;
 const page=loadPage({visitor:'u:77'},{listMyVisitorEntries:async()=>({visitor_key:'u:77',identity_state:'identified',customer_handoff:{contact_ready:true},items:[]})});
 page.onShow();await new Promise(resolve=>setImmediate(resolve));
 assert.equal(page.data.contactLabel,'已授权使用账号手机号联系');
 page.onHide();page.onShow();assert.equal(page.data.contactLabel,'');
 assert.equal(page.data.contactReady,false);
 await new Promise(resolve=>setImmediate(resolve));
 const failed=loadPage({visitor:'u:77'},{listMyVisitorEntries:()=>new Promise((_resolve,reject)=>{rejectRead=reject})});
 failed.setData({contactLabel:'已授权使用账号手机号联系'});failed.onShow();
 rejectRead(new Error('暂无访问权限'));await new Promise(resolve=>setImmediate(resolve));
 assert.equal(failed.data.contactLabel,'');
});

test('客户项目动态区分资料包、方案、主动阅读回执和正式确认',async()=>{
 const page=loadPage({visitor:'u:88'},{listMyVisitorEntries:async()=>({
  visitor_key:'u:88',identity_state:'identified',nickname:'王女士',page_views:0,visible_ms:0,items:[],
  project_activities:[
   {activity_id:'directory',project_id:'p1',project_name:'王宅',title:'王宅 · 分享资料',kind:'note_view',occurred_at:'2026-12-04T01:55:00Z'},
   {activity_id:'view',project_id:'p1',project_name:'王宅',title:'一层平面方案',version_id:'version-2',revision:2,kind:'note_view',occurred_at:'2026-12-04T02:00:00Z'},
   {activity_id:'legacy-view',project_id:'p1',project_name:'王宅',title:'旧版方案',revision:1,kind:'note_view',occurred_at:'2026-12-04T02:01:00Z'},
   {activity_id:'open',project_id:'p1',project_name:'王宅',title:'一层平面方案',revision:2,kind:'note_open',occurred_at:'2026-12-04T02:05:00Z'},
   {activity_id:'confirm',project_id:'p1',project_name:'王宅',title:'一层平面方案',revision:2,kind:'note_confirm',occurred_at:'2026-12-04T02:10:00Z'},
  ],
 })});
 page.onShow();await new Promise(resolve=>setImmediate(resolve));
 assert.deepEqual(Array.from(page.data.projectActivities,item=>item.kindText),['打开资料包','打开方案','打开方案','发送阅读回执','确认方案']);
 assert.equal(page.data.projectActivities[1].contentText,'一层平面方案 · V2');
 assert.equal(page.data.customerMetricsText,'5条项目动态');
 const wxml=fs.readFileSync(path.join(root,'visitdetail.wxml'),'utf8');
 assert.match(wxml,/\{\{item\.contentText\}\}/);
 assert.match(wxml,/\{\{customerMetricsText\}\}/);
});


// codex P1-4 回归：onLoad 曾引用未定义变量 visitor，两种入口都在初始化时抛 ReferenceError。
function loadPage(options,apiStub){
 let definition;
 const api=Object.assign({listMyShareVisits:async()=>({items:[]}),listMyVisitorEntries:async()=>({items:[]})},apiStub);
 vm.runInNewContext(source(),{Page:o=>definition=o,wx:{getStorageSync:()=>'login-token',hideShareMenu(){},navigateTo(){},showToast(){},stopPullDownRefresh(){}},require:name=>name.endsWith('/visitor-presentation')?require(path.join(root,'../sharevisits/visitor-presentation')):name.endsWith('/protected-media')?{resolveProtectedMediaURL:async url=>url}:api,Promise,Date,Number,String,encodeURIComponent,console,setTimeout,clearTimeout});
 const page={...definition,data:structuredClone(definition.data),setData(value){Object.assign(this.data,value)}};
 page.onLoad(options);
 return page;
}

test('客户入口初始化不抛错且进入 customer 模式',()=>{
 const page=loadPage({visitor:'u:77',name:'陈丽芬',intent:'high'});
 assert.equal(page.data.mode,'customer');
 assert.equal(page.data.visitor,'u:77');
 assert.equal(page.data.intent_level,'high');
 assert.equal(page.data.visitor_name,'陈丽芬');
});

test('分享入口初始化不抛错且进入 share 模式',()=>{
 const page=loadPage({id:'share-0001',title:'庭院方案'});
 assert.equal(page.data.mode,'share');
 assert.equal(page.data.visitor,'');
 assert.equal(page.data.id,'share-0001');
});

test('分享入口缺 id 时给出错误而非白屏',()=>{
 const page=loadPage({});
 assert.equal(page.data.error,'缺少分享记录标识');
 assert.equal(page.data.loading,false);
});

test('客户详情仅为仍发布的工作台素材开放预览，并显示模板公开封面',async()=>{
 const route='pages/contentreader/contentreader', cover='https://cdn.example/template.jpg';
 const page=loadPage({visitor:'u:77'},{
  listMyVisitorEntries:async()=>({items:[
   {view_id:'revoked',route_key:route,content_id:'private-entry',content_version:2,status:'revoked',title:'素材已撤回'},
   {view_id:'published',route_key:route,content_id:'live-entry',content_version:2,status:'published'},
   {view_id:'template',route_key:'pages/templatesquaredetails/templatesquaredetails',content_id:'legacy:abc:1',content_version:3,status:'published',cover:{kind:'image',url:cover}},
  ]}),
 });
 page._entryCoverContext={cover:'wxfile://stale',route_key:route,content_id:'private-entry',content_version:2};
 page.onShow();
 await new Promise(resolve=>setImmediate(resolve));
 assert.equal(page.data.entries[0].can_manage_preview,false);
 assert.equal(page.data.entries[0].cover,'');
 assert.equal(page.data.entries[1].can_manage_preview,true);
 assert.equal(page.data.entries[2].cover,cover);
});

test('传播明细区分已发起、只核实打开、匿名访客和本期首次，保持本人浏览不变', async () => {
 const summary = {
  initiated:1,identified_count:2,anonymous_count:1,view_count:5,first_accounts:1,card_count:2,
  recent:[
   {title:'一层庭院',version:3,channel:'timeline',visitor_count:3,view_count:5,last_view:'2026-12-12T08:00:00Z'},
   {title:'二层庭院',version:2,channel:'app_message',initiated_at:'2026-12-12T06:00:00Z',visitor_count:0,view_count:0},
  ],
 };
 let response={visitor_key:'u:77',identity_state:'identified',page_views:2,visible_ms:7000,content_count:1,items:[],forwarding:summary};
 const page=loadPage({visitor:'u:77',focus:'forwarding'},{listMyVisitorEntries:async()=>response});
 const show=async()=>{page.onShow();await new Promise(resolve=>setImmediate(resolve))};
 await show();
 assert.equal(page.data.customerViews,2);
 assert.equal(page.data.customerContents,1);
 assert.equal(page.data.customerDuration,'7秒');
 assert.equal(page.data.forwardingExpanded,true);
 const report=page.data.forwarding;
 assert.equal(report.initiated,1);
 assert.equal(report.visitors,3);
 assert.equal(report.first,1);
 assert.equal(report.views,5);
 assert.equal(report.breakdown,'账号 2 · 匿名 1');
 assert.equal(report.recent[0].title,'一层庭院 · V3');
 assert.match(report.recent[0].source,/朋友圈.*仅核实到打开记录/);
 assert.match(report.recent[1].source,/微信好友或群聊.*发起/);
 assert.match(report.recent[1].result,/暂未记录/);
 page.toggleForwarding();
 assert.equal(page.data.forwardingExpanded,false);
 page.onHide();
 assert.equal(page.data.forwarding,null);
 response={...response,forwarding:{...summary,partial:true}};
 await show();
 assert.equal(page.data.forwarding.partial,true);
 assert.equal(page.data.forwarding.first,0);
 response={...response,forwarding:undefined};
 await show();
 assert.equal(page.data.forwarding,null);
 response={...response,identity_state:'deleted',forwarding:summary};
 await show();
 assert.equal(page.data.forwarding,null);
 const template=fs.readFileSync(path.join(root,'visitdetail.wxml'),'utf8');
 assert.match(template,/客户传播情况/);
 assert.match(template,/微信原卡转发无法识别中间人/);
});

test('详情继承项目筛选并在意向依据不全时清掉旧判断，翻页只发一次',async()=>{
 let finish;const requests=[];
 const page=loadPage({visitor:'u:77',channel:'project',intent:'high'}, {listMyVisitorEntries:async(_,q)=>{
  requests.push(q);
  if(q.cursor)return new Promise(resolve=>{finish=resolve});
  return {visitor_key:'u:77',identity_state:'identified',intent_truncated:true,intent_window_days:14,project_activities_truncated:true,next_cursor:'more',as_of:'2026-12-12T00:00:00Z',items:[]};
 }});
 page.onShow();await new Promise(r=>setImmediate(r));
 assert.equal(requests[0].channel,'project');
 assert.equal(page.data.intent_level,'');
 assert.equal(page.data.intentTruncated,true);
 assert.equal(page.data.intentWindowDays,14);
 assert.equal(page.data.projectActivitiesTruncated,true);
 const more=page.load(false,page._epoch);page.load(false,page._epoch);
 assert.equal(requests.length,2);
 finish({visitor_key:'u:77',items:[]});await more;
});

test('客户详情区分工作台无权限、范围内无可见记录与普通查询失败', async () => {
 for(const status of [403,404,500]){
  const page=loadPage({visitor:'u:77'},{listMyVisitorEntries:async()=>{throw Object.assign(new Error('请求失败'),{statusCode:status})}});
  page.onShow(); await new Promise(resolve=>setImmediate(resolve));
  assert.equal(page.data.denied,status===403);
  if(status===404) assert.match(page.data.error,/尚无可核实的打开记录/);
  if(status===500) assert.equal(page.data.error,'请求失败');
 }
});

test('客户访问详情区分没有时长记录、短停留和真实零值，说明统计被截断',async()=>{
 const page=loadPage({visitor:'u:77'},{listMyVisitorEntries:async()=>({visitor_key:'u:77',identity_state:'identified',page_views:3,events_truncated:true,items:[{view_id:'a'},{view_id:'b',visible_ms:1},{view_id:'c',visible_ms:0,visible_ms_available:true}]})});
 page.onShow(); await new Promise(resolve=>setImmediate(resolve));
 assert.equal(page.data.customerDuration,'未采集');
 assert.equal(page.data.entries[0].visible_text,'未采集');
 assert.equal(page.data.entries[1].visible_text,'不足1秒');
 assert.equal(page.data.entries[2].visible_text,'0秒');
 assert.equal(page.data.eventsTruncated,true);
 assert.match(fs.readFileSync(path.join(root,'visitdetail.wxml'),'utf8'),/eventsTruncated[\s\S]*阅读明细不完整/);
});

test('转线索复用客户详情已显示的时间范围和发布版本，不传旧分享或翻页游标',async()=>{
 const received=[];
 const options={visitor:'u:77',channel:'timeline',share_cursor:'older-signed-window',content_id:'content001',content_version:'2',route_key:'pages/contentreader/contentreader',start:'2026-11-01T00:00:00Z',end:'2026-11-30T00:00:00Z',as_of:'2026-12-01T00:00:00Z'};
 const page=loadPage(options,{
  listMyVisitorEntries:async()=>({visitor_key:options.visitor,identity_state:'identified',as_of:options.as_of,can_convert_lead:true,next_cursor:'detail-only',items:[]}),
  convertMyVisitorToLead:async(visitor,filters)=>{received.push({visitor,...filters});return{converted:true}},
 });
 page.onShow(); await new Promise(resolve=>setImmediate(resolve));
 await page.convertLead();
 const {share_cursor, ...expected}=options;
 assert.deepEqual(received,[{...expected,content_version:2}]);
});

test('新客户详情后续页使用本次访问游标，保留来源和范围，丢弃旧分享游标',async()=>{
 const calls=[];
 const asOf='2026-12-01T00:00:00Z';
 const page=loadPage({visitor:'u:77',share_cursor:'legacy-window',channel:'app_message',content_id:'content001',content_version:'2',route_key:'pages/contentreader/contentreader'},{
  listMyVisitorEntries:async(visitor,query)=>{
   calls.push({visitor,...query});
   return {visitor_key:visitor,identity_state:'identified',as_of:asOf,next_cursor:query.cursor?'':'entry-only',items:[]};
  },
 });
 page.onShow();await new Promise(resolve=>setImmediate(resolve));
 await page.loadCustomerEntries(false);
 assert.equal(calls.length,2);
 assert.deepEqual(calls[1],{visitor:'u:77',limit:50,channel:'app_message',content_id:'content001',content_version:2,route_key:'pages/contentreader/contentreader',as_of:asOf,cursor:'entry-only'});
});
