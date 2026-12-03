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
 await new Promise(resolve=>setImmediate(resolve));
 const failed=loadPage({visitor:'u:77'},{listMyVisitorEntries:()=>new Promise((_resolve,reject)=>{rejectRead=reject})});
 failed.setData({contactLabel:'已授权使用账号手机号联系'});failed.onShow();
 rejectRead(new Error('暂无访问权限'));await new Promise(resolve=>setImmediate(resolve));
 assert.equal(failed.data.contactLabel,'');
});


// codex P1-4 回归：onLoad 曾引用未定义变量 visitor，两种入口都在初始化时抛 ReferenceError。
function loadPage(options,apiStub){
 let definition;
 const api=Object.assign({listMyShareVisits:async()=>({items:[]}),listMyVisitorEntries:async()=>({items:[]})},apiStub);
 vm.runInNewContext(source(),{Page:o=>definition=o,wx:{getStorageSync:()=>'login-token',hideShareMenu(){},navigateTo(){},stopPullDownRefresh(){}},require:name=>name.endsWith('/visitor-presentation')?require(path.join(root,'../sharevisits/visitor-presentation')):name.endsWith('/protected-media')?{resolveProtectedMediaURL:async url=>url}:api,Promise,Date,Number,String,encodeURIComponent,console,setTimeout,clearTimeout});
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
