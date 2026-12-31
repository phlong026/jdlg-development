'use strict';
const {test} = require('node:test');
const assert = require('node:assert/strict');
const path = require('node:path'), vm = require('node:vm'), fs = require('node:fs');
const root = path.join(__dirname,'../miniprogram');
const file = name => path.join(root,'pages/designercrm',name,name);
const pending = () => {let resolve; const promise = new Promise(done => resolve = done); return {promise,resolve};};
const flush = () => new Promise(resolve => setImmediate(resolve));
const event = data => ({currentTarget:{dataset:data}});
const customer = {id:'manual-1', version:0, name:'林女士', stage:'new', lifecycle:'protected', intent:'high', addedTimeSource:'manual', phone:'123', nextFollowupAt:'2026-02-01T09:00:00Z'};
function mount(name,api,params={}){
 let token='A',page; const urls=[];
 const wx={getStorageSync:()=>token,hideShareMenu(){},stopPullDownRefresh(){},showToast(){},showModal(){},navigateBack(){},navigateTo:opt=>urls.push(opt.url)};
 const script=name==='visitdetail'?path.join(root,'pages/visitdetail/visitdetail.js'):file(name)+'.js';
 vm.runInNewContext(fs.readFileSync(script,'utf8'),{wx,Page:p=>page=p,require:k=>k.endsWith('/api')||k.endsWith('/phase3-api')?api:require(path.resolve(path.dirname(script),k)),console,Date,Promise});
 page.data=structuredClone(page.data);page.setData=patch=>Object.assign(page.data,patch);
 page.onLoad?.(params);return {page,urls,switchAccount:()=>token='B'};
}
test('工作台客户页面为独立原生分包，内容受资料守卫保护',()=>{
 const pkg=require('../miniprogram/app.json').subPackages.find(p=>p.root==='pages/designercrm');
 for(const name of ['customers','detail','report']){
  assert.ok(pkg.pages.includes(name+'/'+name));
  const view=fs.readFileSync(file(name)+'.wxml','utf8');
  assert.match(view,/__profileAccessMounted/);assert.match(view,/profileAccessGuard/);assert.doesNotMatch(view,/web-view/);
 }
});
test('名单按服务端分页，保留筛选，不能跳转未返回的客户',async()=>{
 const queries=[];const {page,urls}=mount('customers',{list:async q=>{queries.push(q);return {list:[{...customer,id:'c'+q.page}],total:2}}});
 await page.onShow();await page.onReachBottom();
 assert.deepEqual(Array.from(page.data.items,x=>x.id),['c1','c2']);
 page.open(event({id:'other'}));page.open(event({id:'c2'}));
 assert.deepEqual(urls,['/pages/designercrm/detail/detail?id=c2']);
 await page.filterQueue(event({queue:'today'}));
 assert.equal(queries.at(-1).queue,'today');assert.equal(queries.at(-1).page,1);
 page.onHide();assert.equal(page.data.items.length,0);
});
test('切换筛选时旧请求不得覆盖，切换账号后不复用检索条件',async()=>{
 const first=pending();const queries=[];
 const {page,switchAccount}=mount('customers',{list:async q=>{queries.push(q);return queries.length===1?first.promise:{list:[],total:0}}});
 const start=page.onShow();await page.filterQueue(event({queue:'overdue'}));first.resolve({list:[customer],total:1});await start;
 assert.equal(page.data.items.length,0);
 page.setData({keyword:'林'});switchAccount();await page.onShow();
 assert.equal(page.data.keyword,'');assert.equal(queries.at(-1).queue,'all');
});
test('客户管理不可用时无新增或失效详情操作',async()=>{
 const {page,urls}=mount('customers',{list:async()=>{throw Object.assign(new Error('账号未关联'),{statusCode:403})}});
 await page.onShow();page.create();assert.equal(urls.length,0);assert.match(page.data.error,/账号未关联/);
});
test('客户详情拒绝错号和迟到回包，不保留敏感资料',async()=>{
 const wait=pending();const {page,switchAccount}=mount('detail',{detail:()=>wait.promise},{id:'manual-1'});
 const loading=page.onShow();switchAccount();wait.resolve({customer});await loading;assert.equal(page.data.customer,null);
 const {page:wrong}=mount('detail',{detail:async()=>({customer:{...customer,id:'other'}})},{id:'manual-1'});
 await wrong.onShow();assert.equal(wrong.data.customer,null);assert.ok(wrong.data.error);
});
test('手工客户可修改，跟进携带当前版本、防连点，成功后重新读回',async()=>{
 let writes=0,loads=0;const wait=pending();
 const {page,urls}=mount('detail',{detail:async()=>({customer:{...customer,version:loads++},followups:[],sources:[]}),follow:async(id,body)=>{writes++;assert.equal(body.version,0);assert.equal(body.content,'已联系');assert.equal(body.stage,'following');assert.equal(body.nextFollowupAt,'2099-01-01T01:00:00.000Z');return wait.promise}},{id:customer.id});
 await page.onShow();page.edit();assert.match(urls[0],/report.*manual-1/);
 page.startFollow();page.setData({content:' 已联系 ',date:'2099-01-01',time:'09:00'});
 const a=page.submit(),b=page.submit();wait.resolve({id:customer.id,version:1});await Promise.all([a,b]);
 assert.equal(writes,1);assert.equal(loads,2);assert.equal(page.data.customer.version,1);
 page.onHide();assert.equal(page.data.customer,null);assert.equal(page.data.content,'');
});
test('超时不重发，409版本冲突要求刷新；非手工档案不进入资料编辑',async()=>{
 for(const statusCode of [0,409,502]){
  let writes=0;
  const {page,urls}=mount('detail',{detail:async()=>({customer:{...customer,addedTimeSource:'miniprogram'}}),follow:async()=>{writes++;throw Object.assign(new Error('待核对'),{statusCode})}},{id:customer.id});
  await page.onShow();page.edit();assert.equal(urls.length,0);page.startFollow();
  page.setData({content:'已联系',date:'2099-01-01',time:'09:00'});await page.submit();await page.submit();
  assert.equal(writes,1);assert.equal(page.data.needsRefresh,true);
 }
});
test('已转线索还要核验真实来源和归属，才显示客户档案',async()=>{
 const api={listMyVisitorEntries:async()=>({visitor:{visitor_key:'u:77',identity_state:'identified',nickname:'客户'},items:[],customer_handoff:{converted:true}}),designerCRMTarget:async ref=>{assert.equal(ref,'u:77');return {id:'crm-42',stage:'following'}}};
 const {page,urls}=mount('visitdetail',api,{visitor:'u:77'});page.onShow();await flush();await page.openCRM();assert.deepEqual(urls,['/pages/designercrm/detail/detail?id=crm-42']);
 api.designerCRMTarget=async()=>{throw Object.assign(new Error('不可见'),{statusCode:404})};page.onShow();await flush();await page.openCRM();assert.equal(urls.length,1);assert.ok(page.data.leadConverted);
});

test('真实客户端路径与小程序签名、微信请求方法保持一致', async()=>{
 const sent=[]; const context={module:{exports:{}},require:()=>({generateRequestParams:(token,body,path)=>({path}),paramsToHeaders:params=>params}),
  wx:{getStorageSync:()=> 'user',request:req=>{sent.push(req);req.success({statusCode:200,data:{code:0,data:{id:'c'}}});}}};
 vm.runInNewContext(fs.readFileSync(path.join(root,'utils/phase3-api.js'),'utf8'),context);
 const shared=context.module.exports;
 const client={module:{exports:{}},require:()=>shared};
 vm.runInNewContext(fs.readFileSync(path.join(root,'pages/designercrm/api.js'),'utf8'),client);
 const api=client.module.exports;
 await shared.designerCRMTarget('u:77');await api.list({queue:'today',page:1,page_size:20});await api.editReport('manual-x',0,{name:'客户'});await api.follow('manual-x',{version:0});
 for(const r of sent){
  const u=new URL(r.url);assert.equal(r.header.path,decodeURIComponent(u.pathname)+u.search);
  assert.ok(['GET','POST'].includes(r.method));assert.ok(r.timeout>0);
 }
 assert.match(sent[0].url,/visitors\/77$/);
 assert.match(sent[1].url,/page_size=20/);
 assert.equal(sent[2].method,'POST');assert.equal(sent[2].data.version,0);
});
test('微信编译后的客户管理页面仅在登录核验通过后呈现客户资料', {skip:!process.env.WXML_COMPILER},()=>{
 const files=['customers','detail','report'].map(name=>'miniprogram/pages/designercrm/'+name+'/'+name+'.wxml');
 const compiled=require('node:child_process').execFileSync(process.env.WXML_COMPILER,files,{cwd:path.dirname(root),encoding:'utf8',maxBuffer:8*1024*1024});
 const ctx={window:{},console};vm.createContext(ctx);vm.runInContext(compiled,ctx);
 for (const filename of files) {
  const render=ctx.$gwx(filename);
  const state={customer,items:[customer],history:[],form:{...customer},ready:true,state:'ready',loading:false};
  const gated=render({...state,__profileAccessMounted:false});assert.equal(gated.children.length,1);assert.equal(gated.children[0].attr.id,'profileAccessGuard');
  const active=render({...state,__profileAccessMounted:true});assert.match(JSON.stringify(active),/林女士/);
 }
});

test('GV022/GV023 个人意向在跳转时复核当前归属，不复用已经转交的档案',async()=>{
 const api={listMyVisitorEntries:async()=>({visitor:{visitor_key:'u:77',identity_state:'identified',nickname:'客户'},items:[],customer_handoff:{converted:true}}),
  designerCRMTarget:async()=>({id:'c-first',stage:'following'})};
 const {page,urls}=mount('visitdetail',api,{visitor:'u:77'});
 page.onShow();await flush();
 assert.equal(page.data.crmID,'c-first');
 api.designerCRMTarget=async()=>{throw Object.assign(new Error('不可见'),{statusCode:404})};
 await page.openCRM();
 assert.deepEqual(urls,[]);assert.equal(page.data.crmID,'');assert.match(page.data.handoffText,/不可访问/);
 for(const [state,label] of [['waiting_customer','待主动咨询'],['syncing','待同步'],['review','待核实']]){
   api.designerCRMTarget=async()=>({state});page.onShow();await flush();
   assert.equal(page.data.crmID,'');assert.match(page.data.handoffText,new RegExp(label));
 }
});

test('GV022 访客分包可独立冷启动，显示规则须与客户意向一致',()=>{
 const module='visitor-presentation.js';
 const local=fs.readFileSync(path.join(root,'pages/visitdetail',module),'utf8');
 assert.equal(local,fs.readFileSync(path.join(root,'pages/sharevisits',module),'utf8'));
 const page=fs.readFileSync(path.join(root,'pages/visitdetail/visitdetail.js'),'utf8');
 assert.ok(page.includes("require('./visitor-presentation')"));
});
