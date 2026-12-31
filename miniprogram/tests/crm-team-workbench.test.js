'use strict';
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const root = path.resolve(__dirname, '../miniprogram/pages/designercrm');
const granted = { allowed:true, role:'boss', organizationId:7, organizationName:'南湖设计院', version:3, permissions:['view'] };
const member = { username:'managed-33', name:'陈设计师', active:true, customers:48, today:6, overdue:2, added:12, won:4, high:16, groupId:'设计一组' };
const customer = { id:'c100', name:'王先生', ownerUsername:member.username, ownerName:member.name, stage:'following', source:'miniprogram', intent:'high', nextFollowupAt:'2026-12-31T07:00:00Z', phone:'private', remark:'private' };
const dashboard = {month:'2026-12', asOf:'2026-12-30T01:41:00Z', customers:286, assigned:283, unassigned:3, high:56, uncontacted:5, added:38, today:23, overdue:8, won:12, memberCount:8, members:[member], groups:['设计一组']};
const evt = (dataset,value) => ({currentTarget:{dataset},detail:{value}});
function mount(name, options={}, overrides={}) {
  let token='session1', page;
  const calls=[], nav=[], scroll=[];
  const api = {
    access:async()=>({allowed:false}), teamAccess:async()=>granted,
    overview:async q=>({...dashboard,month:q.month || dashboard.month}),
    members:async()=>({total:1,items:[member],page:1,size:20}),
    customers:async q=>({items:[customer],total:1,page:q.page,size:20}),
    intents:async()=>({visitors:426,high:72,converted:24,unconverted:48,rate:33.3,members:[{...member,visitors:100}],items:[]}),
    ...overrides,
  };
  for(const [k,fn] of Object.entries(api)) api[k]=(...args)=>{calls.push([k,...args]);return fn(...args);};
  const wx = {getStorageSync:()=>token,hideShareMenu(){},stopPullDownRefresh(){},showToast(){},
    setNavigationBarTitle(){},pageScrollTo:o=>scroll.push(o),navigateTo:o=>nav.push(o.url),
    showModal(o){o.success({confirm:true})}};
  const script = path.join(root,name,name+'.js');
  vm.runInNewContext(fs.readFileSync(script,'utf8'),{wx,Page:p=>page=p,require:k=>k==='../api'?api:require(path.resolve(path.dirname(script),k)),console,Date,Promise});
  page.data=structuredClone(page.data);
  page.setData=(patch,cb)=>{Object.assign(page.data,patch);if(cb)cb()};
  page.onLoad?.(options);
  return {page,nav,calls,scroll,api,wx,switchUser:()=>token='session2'};
}
test('YJ021/025/027 汇总采用服务器值，换月后按逾期、未联系、待分配分别下钻', async()=>{
  const {page,calls}=mount('team',{view:'overview'});
  await page.onShow();
  assert.equal(page.data.overview.customers,286);
  assert.equal(page.data.personal,false);
  await page.monthChanged(evt({},'2026-11'));
  for(const q of ['overdue','uncontacted','unassigned']) {
    await page.showQueue(evt({queue:q}));
    const [,query]=calls.filter(c=>c[0]==='customers').at(-1);
    assert.equal(query.queue,q);assert.equal(query.month,'2026-11');
    await page.changeTab(evt({view:'overview'}));
  }
  assert.equal(page.data.month,'2026-11');
});
test('YJ011/012/028 撤权、跨组和换号清空敏感页，不显示过期数据或假零', async()=>{
  const {page,calls,api,switchUser}=mount('team',{view:'customers'},{teamAccess:async()=>({...granted,role:'supervisor',groupId:'一组'})});
  await page.onShow();
  assert.equal(page.data.rows.length,1);
  assert.doesNotMatch(JSON.stringify(page.data),/private/);
  page.setData({keyword:'甲'});
  page.onHide();assert.equal(page.data.rows.length,0);
  api.teamAccess=async()=>({allowed:false});
  switchUser();await page.onShow();
  assert.equal(page.data.rows.length,0);assert.ok(page.data.error);assert.equal(page.data.keyword,'');
  assert.equal(calls.filter(x=>x[0]==='customers').length,1);
  api.teamAccess=async()=>granted;
  api.overview=async()=>{throw Error('offline')};
  await page.changeTab(evt({view:'overview'}));
  assert.equal(page.data.overview,null);assert.ok(page.data.error);
});
test('YJ029/030/031/032 负责人、阶段、来源按交集请求，重置恢复本机构，离岗仍列示', async()=>{
  const {page,calls}=mount('team',{view:'customers'},{members:async()=>({items:[{...member,active:false}],total:1})});
  await page.onShow();
  for (const key of ['owner','stage','source']) await page.choose(evt({key},1));
  const [,q]=calls.filter(x=>x[0]==='customers').at(-1);
  assert.equal(q.ownerUsername,member.username);assert.equal(q.stage,'new');assert.equal(q.source,'manual');
  assert.match(page.data.owners[1].label,/待交接/);
  await page.resetFilters();
  assert.equal(page.data.owner,0);assert.equal(page.data.stage,0);assert.equal(page.data.source,0);
  assert.equal(page.data.rows[0].ownerName,'陈设计师');
});
test('YJ033/034 双身份和纯管理者按新权限显示，切回个人不携带任何团队检索条件', async()=>{
  const {page,nav}=mount('team',{view:'customers'},{access:async()=>({allowed:true})});
  await page.onShow();
  assert.equal(page.data.personal,true);
  page.setData({keyword:'王'});
  page.changeTab(evt({view:'personal'}));
  assert.deepEqual(nav,['/pages/designercrm/customers/customers']);
  assert.equal(page.data.canApprove,false);
  page.openApprovals();assert.equal(nav.length,1);
});
test('YJ035/036 设计师三栏查询按负责人或原分享人，跟进按记录人核验', async()=>{
  const {page,calls}=mount('team',{view:'person',owner:member.username});
  await page.onShow();
  assert.equal(page.data.member.customers,48);
  assert.equal(calls.find(x=>x[0]==='customers')[1].ownerUsername,member.username);
  await page.changeSection(evt({section:'intents'}));
  assert.equal(calls.find(x=>x[0]==='intents')[1].ownerUsername,member.username);
  await page.changeSection(evt({section:'followups'}));
  assert.equal(calls.filter(x=>x[0]==='customers').at(-1)[1].queue,'followups');
});
test('YJ037/038/039/040 管理档案和时间线不用自由备注，方案仅核对原版，撤回后清空',async()=>{
  const {page,api}=mount('team',{view:'detail',id:'c100'},{
    teamDetail:async()=>({customer,timeline:[{id:5,kind:'followup',content:'private'}],plan:{available:true,contentId:'abc',version:3,title:'南湖小院',url:'private'}}),
    plan:async()=>({contentId:'abc',version:4,text:'private'}),
  });
  await page.onShow();assert.equal(page.data.customer.name,'王先生');
  await page.openPlan();assert.doesNotMatch(JSON.stringify(page.data),/private/);
  api.plan=async()=>({contentId:'abc',version:3,text:'第三版方案'});
  await page.openPlan();assert.equal(page.data.planText,'第三版方案');
  api.plan=async()=>{throw Object.assign(Error(),{statusCode:403})};
  await page.openPlan();assert.equal(page.data.planText,'');
});
test('YJ043/044 团队获客采用服务端去重口径，零分母显示暂无数据',async()=>{
  const {page,api}=mount('team',{view:'intents'});await page.onShow();
  assert.equal(page.data.intents.visitors,426);assert.equal(page.data.intents.rateText,'33.3%');
  api.intents=async()=>({visitors:2,high:0,converted:0,unconverted:0,rate:null,members:[]});
  await page.onShow();assert.equal(page.data.intents.rateText,'暂无数据');
});
test('YJ113 公海认领只提交列表内版本，冲突后不能直接重试',async()=>{
  const {page,calls}=mount('workflow',{view:'pool'},{
    access:async()=>({allowed:true}),pool:async()=>({content:[{id:'pool1',name:'林',version:4}],totalElements:1}),
    claim:async()=>{throw Object.assign(Error('已被认领'),{statusCode:409})},
  });await page.onShow();
  page.claim(evt({id:'other'}));page.claim(evt({id:'pool1'}));await new Promise(r=>setImmediate(r));page.claim(evt({id:'pool1'}));
  const submitted=calls.filter(x=>x[0]==='claim');
  assert.equal(submitted.length,1);assert.equal(submitted[0][1],'pool1');assert.equal(submitted[0][2],4);
});
test('YJ116/117/118 审批授权与查看权分离，审批版本必须来自真实列表',async()=>{
  const {page,calls,api}=mount('workflow',{view:'approvals'},{
    approvals:async()=>({content:[{id:'case1',kind:'deal',version:9,status:'pending',attachmentIds:['file1']}],totalElements:1}),
    decision:async()=>({id:'case1'}),
  });
  await page.onShow();assert.ok(page.data.error);assert.equal(calls.filter(x=>x[0]==='approvals').length,0);
  api.teamAccess=async()=>({...granted,permissions:['view','approve']});
  await page.onShow();page.selectCase(evt({id:'case1'}));page.setData({reason:'已核实凭证'});
  page.decide(evt({decision:'approve'}));await new Promise(r=>setImmediate(r));
  assert.equal(calls.find(x=>x[0]==='decision')[2].version,9);
});

test('YJ037 管理档案在同一次授权内拉取后续记录，按原事件去重',async()=>{
  const {page,calls}=mount('team',{view:'detail',id:'c100'},{
    teamDetail:async q=>({customer,timeline:q.page===2?[{id:20},{id:21}]:Array.from({length:20},(_,i)=>({id:i+1})),page:q.page,total:21,size:20}),
  });
  await page.onShow();await page.onReachBottom();
  assert.equal(page.data.timeline.length,21);
  assert.equal(calls.filter(x=>x[0]==='teamDetail')[1][2],granted.version);
  assert.equal(page.data.more,false);
});
test('YJ006/012/117 已选审批与不同团队的读取都携带同一授权版本',async()=>{
  const sent=[];
  const context={module:{exports:{}},require:()=>({generateRequestParams:(token,body,path)=>({path}),paramsToHeaders:p=>p}),
    wx:{getStorageSync:()=> 'session',request:r=>{sent.push(r);r.success({statusCode:200,data:{code:0,data:{id:'c'}}});}}};
  vm.runInNewContext(fs.readFileSync(path.join(root,'../../utils/phase3-api.js'),'utf8'),context);
  const api={module:{exports:{}},require:()=>context.module.exports};
  vm.runInNewContext(fs.readFileSync(path.join(root,'api.js'),'utf8'),api);
  const client=api.module.exports;
  await client.customers({ownerUsername:'managed-33',page:1,size:20},7);
  await client.plan({customerId:'c100'},7);
  await client.approvals({page:1,size:20},7);
  await client.decision('521',{approve:true,version:8,reason:'核对通过'},7);
  await client.proof('521','f1',7);
  for(const r of sent) {
    assert.equal(r.header['X-CRM-Grant-Version'],'7');
    const u=new URL(r.url);assert.equal(r.header.path,u.pathname+u.search);
  }
  assert.match(sent[3].url,/team\/approvals\/521\/decision$/);
  assert.equal(sent[3].data.version,8);
  await client.requestReview({name:'客户'},'共号');
  assert.equal(sent[5].header['X-CRM-Grant-Version'],undefined);
});
test('YJ015 五个本人队列按 20、20、8 分页并在返回时重新授权恢复滚动，换账号还原',async()=>{
  const {page,scroll,switchUser}=mount('customers',{},{
    list:async q=>({total:48,page_size:20,list:Array.from({length:q.page===3?8:20},(_,i)=>({...customer,id:'p'+q.page+'-'+i}))}),
  });
  await page.onShow();assert.equal(page.data.items.length,20);
  await page.onReachBottom();assert.equal(page.data.items.length,40);
  await page.onReachBottom();assert.equal(page.data.items.length,48);
  page.onPageScroll({scrollTop:560});page.onHide();await page.onShow();
  assert.equal(page.data.items.length,48);assert.equal(scroll.at(-1).scrollTop,560);
  for(const queue of ['pending','today','overdue','unplanned','all']){await page.filterQueue(evt({queue}));assert.equal(page.data.queue,queue);}
  switchUser();await page.onShow();assert.equal(page.data.items.length,20);assert.equal(scroll.at(-1).scrollTop,0);
});
test('YJ116 成交缺凭证不发送，补齐后仅提交对应档案及附件编号',async()=>{
  const {page,calls}=mount('workflow',{view:'deal',id:customer.id},{
    access:async()=>({allowed:true}),detail:async()=>({customer}),newRequest:async()=>({id:52})});
  await page.onShow();page.setData({reason:'已核成交'});
  await page.submit();assert.equal(calls.find(x=>x[0]==='newRequest'),undefined);
  page._proof={id:'attachment1'};
  await page.submit();
  const [,id,input]=calls.find(x=>x[0]==='newRequest');
  assert.equal(id,'c100');assert.equal(input.attachmentIds[0],'attachment1');assert.equal(input.kind,'deal');
  assert.match(page.data.status,/52/);
});
test('YJ027/033/035/038/043 微信原生模板渲染概览、人员、档案、意向及审批，门禁前只挂登录组件',{skip:!process.env.WXML_COMPILER},async()=>{
  const names=['team','workflow'];
  const files=names.map(n=>'miniprogram/pages/designercrm/'+n+'/'+n+'.wxml');
  const code=require('node:child_process').execFileSync(process.env.WXML_COMPILER,files,{cwd:path.join(root,'../../..'),encoding:'utf8',maxBuffer:8*1024*1024});
  const ctx={window:{},console};vm.createContext(ctx);vm.runInContext(code,ctx);
  for (const [view,text] of [['overview','286'],['customers','王先生'],['members','陈设计师'],['person','名下客户'],['intents','33.3%'],['detail','客户档案|负责人'],['approvals','成交申请'],['pool','待认领客户']]) {
    const wf=['approvals','pool'].includes(view);
    const {page}=mount(wf?'workflow':'team',{view,id:'c100',owner:'managed-33'},{teamAccess:async()=>({...granted,permissions:['view','approve']}),teamDetail:async()=>({customer,timeline:[]}),access:async()=>({allowed:true}),
      pool:async()=>({content:[{id:1,name:'待认领客户',version:1}],totalElements:1}),approvals:async()=>({content:[{id:1,kind:'deal',status:'pending'}],totalElements:1})});
    await page.onShow();
    const render=ctx.$gwx(files[+wf]);
    const blocked=render({...page.data,__profileAccessMounted:false});
    assert.equal(blocked.children.length,1);assert.equal(blocked.children[0].attr.id,'profileAccessGuard');
    const tree=JSON.stringify(render({...page.data,__profileAccessMounted:true}));
    assert.match(tree,new RegExp(text),view);
    assert.doesNotMatch(tree,/private|拨打电话|转交客户|催办|提醒跟进/);
  }
});

test('YJ021/022/029 人员排行按组和月份切换，人员总数不由前端相加，时间点独立',async()=>{
  const {page,calls}=mount('team',{view:'members',month:'2026-12'},{members:async q=>({items:[member],total:128,asOf:'2026-12-30T01:41:00Z'})});
  await page.onShow();await page.choose(evt({key:'group'},1));await page.choose(evt({key:'sort'},3));
  const [,request]=calls.filter(x=>x[0]==='members').at(-1);
  assert.equal(request.month,'2026-12');assert.equal(request.filterGroup,'设计一组');assert.equal(request.sort,'won');
  assert.equal(page.data.total,128);assert.equal(page.data.updated,'2026-12-30 09:41');
  assert.equal(calls.some(x=>x[0]==='customers'),false);
});
test('YJ031/032 128 人跨页选择负责人，叠加获准项目、阶段、来源、意向，交集翻页且清空重查',async()=>{
  const {page,calls}=mount('team',{view:'customers'},{
    members:async q=>({items:Array.from({length:q.page===1?100:28},(_,i)=>({...member,username:'managed-'+(100*(q.page-1)+i+1)})),total:128}),
    customers:async q=>({items:[{...customer,id:'p'+q.page}],total:q.q?48:286}),
  });
  await page.onShow();await page.choose(evt({key:'owner'},128));
  for (const key of ['stage','source','intent']) await page.choose(evt({key},1));
  page.searchInput(evt({},'南湖小院'));await page.search();await page.onReachBottom();
  const [,q]=calls.filter(x=>x[0]==='customers').at(-1);
  assert.equal(q.ownerUsername,'managed-128');assert.equal(q.stage,'new');assert.equal(q.source,'manual');
  assert.equal(q.q,'南湖小院');assert.equal(q.intent,'high');assert.equal(q.page,2);
  assert.equal(page.data.rows.length,2);assert.equal(page.data.total,48);
  await page.resetFilters();assert.equal(page.data.total,286);
});
test('YJ005/006/013/034/119 四种身份的可达路径与撤销后的退回，团队审批独立授权',async()=>{
  for(const [role,personal] of [['boss',false],['boss',true],['supervisor',true],['supervisor',false]]) {
    const {page,nav,api}=mount('team',{view:'overview'},{
      access:async()=>({allowed:personal}),
      teamAccess:async()=>({...granted,role,groupId:role==='supervisor'?'设计一组':'',permissions:['view','approve']}),
    });
    await page.onShow();assert.equal(page.data.personal,personal);
    page.allMembers();page.openMember(evt({owner:member.username}));page.openApprovals();page.changeTab(evt({view:'personal'}));
    assert.equal(nav.length,personal?4:3);assert.match(nav[0],/view=members/);assert.match(nav[1],/view=person&owner=managed-33/);
    assert.equal(nav[2],'/pages/designercrm/workflow/workflow?view=approvals');
    api.teamAccess=async()=>({allowed:false});
    await page.onShow();assert.equal(page.data.canApprove,false);assert.equal(page.data.overview,null);
  }
});
test('YJ013/015/113 设计师从个人客户列表进入本人申请、公海，兼任主管才可切团队',async()=>{
  let allowed=false;
  const {page,nav}=mount('customers',{},{
    teamAccess:async()=>({...granted,allowed,role:'supervisor',groupId:'设计一组'}),
    list:async()=>({list:[],total:0}),
  });
  await page.onShow();page.team(evt({view:'overview'}));assert.equal(nav.length,0);
  page.workflow(evt({view:'pool'}));page.workflow(evt({view:'requests'}));
  assert.deepEqual(nav,['/pages/designercrm/workflow/workflow?view=pool','/pages/designercrm/workflow/workflow?view=requests']);
  allowed=true;await page.onShow();page.team(evt({view:'customers'}));
  assert.equal(nav.at(-1),'/pages/designercrm/team/team?view=customers');
});
test('YJ017/018/026 未接、未回复、内部记录与实际联系分别传入，过去的计划不写入',async()=>{
  let version=0;
  const {page,calls}=mount('detail',{id:'c100'},{
    detail:async()=>({customer:{...customer,version}}),follow:async()=>({id:'c100',version:++version}),
  });
  await page.onShow();
  for(const outcome of [1,2,3,0]){
    page.startFollow();page.setData({date:'2099-12-31',time:'15:00',content:'定向测试',outcome});await page.submit();
  }
  page.startFollow();page.setData({date:'2020-12-31',time:'15:00',content:'过去计划'});await page.submit();
  const written=calls.filter(x=>x[0]==='follow').map(x=>x[2]);
  assert.deepEqual(written.map(x=>x.outcome),['no_answer','no_reply','internal','contacted']);
  assert.equal(written[0].nextFollowupAt,'2099-12-31T07:00:00.000Z');
  assert.match(page.data.feedback,/晚于现在/);
});
test('YJ035/038/040 业务管理只能对列表中真实客户下钻，权限变化清空档案，撤回后无源链接',async()=>{
  const {page,nav,api}=mount('team',{view:'customers'});
  await page.onShow();page.openDetail(evt({id:'unexpected'}));assert.equal(nav.length,0);
  page.openDetail(evt({id:'c100'}));assert.equal(nav[0],'/pages/designercrm/team/team?view=detail&id=c100');
  api.teamAccess=async()=>({...granted,version:4,organizationId:8});
  await page.onShow();assert.equal(page.data.view,'overview');assert.equal(page.data.rows.length,0);
});
test('YJ023/024 点击成交和月新增保留所选月份，当前存量由服务端取数',async()=>{
  const {page,calls}=mount('team',{view:'overview'});
  await page.onShow();
  for(const [month,queue] of [['2026-12','added'],['2027-01','won']]) {
    await page.monthChanged(evt({},month));await page.showQueue(evt({queue}));
    const [,q]=calls.filter(x=>x[0]==='customers').at(-1);
    assert.equal(q.month,month);assert.equal(q.queue,queue);
    await page.changeTab(evt({view:'overview'}));
  }
});
test('YJ116/117 归档和成交从本人档案进入，审批版本失效后阻止重复决定',async()=>{
  const {page,nav}=mount('detail',{id:'c100'},{detail:async()=>({customer:{...customer,version:3}})});
  await page.onShow();
  page.apply(evt({view:'deal'}));page.apply(evt({view:'archive'}));page.apply(evt({view:'admin'}));
  assert.deepEqual(nav,['/pages/designercrm/workflow/workflow?view=deal&id=c100','/pages/designercrm/workflow/workflow?view=archive&id=c100']);
  const approval=mount('workflow',{view:'approvals'},{teamAccess:async()=>({...granted,permissions:['view','approve']}),
    approvals:async()=>({content:[{id:78,kind:'archive',status:'pending',version:5}],totalElements:1}),
    decision:async()=>{throw Object.assign(Error('stale'),{statusCode:409})}});
  await approval.page.onShow();approval.page.selectCase(evt({id:78}));approval.page.setData({reason:'受理意见'});
  await approval.page.decide(evt({decision:'reject'}));await approval.page.decide(evt({decision:'reject'}));
  assert.equal(approval.calls.filter(x=>x[0]==='decision').length,1);
  assert.equal(approval.page.data.failed,true);
});
test('YJ114/118 只显示本人申请结果，凭证不在普通列表读取，不展示原文',async()=>{
  const {page,calls}=mount('workflow',{view:'requests'},{
    access:async()=>({allowed:true}),
    requests:async()=>({content:[{id:83,kind:'report',status:'rejected',content:'private'}],totalElements:1}),
  });
  await page.onShow();assert.equal(page.data.rows[0].statusText,'已驳回');
  assert.doesNotMatch(JSON.stringify(page.data),/private/);page.selectCase(evt({id:83}));await page.openProof(evt({id:'unknown'}));
  assert.equal(calls.some(c=>c[0]==='proof'),false);
});

test('YJ029/030 8 人实际列表复核，补入零客户设计师与停用者不能吞掉原名下客户',async()=>{
  const people=['陈','李','张','周','许','林','黄','赵'].map((n,i)=>({...member,name:n+'设计师',username:'managed-'+(i+1),
    customers:[48,42,36,35,34,32,30,26][i],today:[6,5,4,2,2,2,1,1][i],overdue:[2,1,3,0,1,0,1,0][i],won:[4,3,2,1,0,1,1,0][i]}));
  const {page}=mount('team',{view:'members'},{members:async()=>({items:people,total:people.length})});
  await page.onShow();
  assert.deepEqual(Array.from(page.data.rows,m=>m.customers),[48,42,36,35,34,32,30,26]);
  for(const [key,count] of Object.entries({customers:283,today:23,overdue:8,won:12})) {
    assert.equal(page.data.rows.reduce((sum,m)=>sum+m[key],0),count);
  }
  people[7].active=false;
  people.push({...member,name:'新设计师',username:'managed-9',customers:0,today:0,overdue:0,won:0});
  await page.onShow();assert.equal(page.data.rows.length,9);
  assert.match(page.data.rows[7].label,/待交接/);assert.equal(page.data.rows[7].customers,26);
  assert.equal(page.data.rows[8].customers,0);
});
test('YJ028/036 旧请求晚到不串客户，离开团队页再返回重新加载已授权客户和滚动位置',async()=>{
  let resolve;const slow=new Promise(r=>resolve=r);
  const {page,api,scroll}=mount('team',{view:'customers'});
  await page.onShow();page.onPageScroll({scrollTop:340});page.onHide();assert.equal(page.data.rows.length,0);
  await page.onShow();assert.equal(scroll.at(-1).scrollTop,340);
  api.customers=()=>slow;const first=page.load(true);
  await new Promise(r=>setImmediate(r));
  api.customers=async()=>({items:[],total:0});await page.resetFilters();
  resolve({items:[customer],total:1});await first;
  assert.equal(page.data.total,0);assert.equal(page.data.rows.length,0);
});
test('YJ110/115/118 无个人资格拒绝公海，不得按收藏链接直接审批或获取未知附件',async()=>{
  const denied=mount('workflow',{view:'pool'});
  await denied.page.onShow();assert.ok(denied.page.data.error);assert.equal(denied.calls.some(x=>x[0]==='pool'),false);
  const {page,calls}=mount('workflow',{view:'approvals'},{
    teamAccess:async()=>({...granted,permissions:['view','approve']}),
    approvals:async()=>({content:[{id:18,kind:'deal',status:'pending',version:3,attachmentIds:['legit']}],totalElements:1}),
    proof:async()=>{throw Object.assign(Error('revoked'),{statusCode:403})},
  });
  await page.onShow();page.selectCase(evt({id:18}));await page.openProof(evt({id:'forged'}));
  assert.equal(calls.some(x=>x[0]==='proof'),false);
  await page.openProof(evt({id:'legit'}));assert.equal(page.data.selected,null);assert.equal(page.data.rows.length,0);
  assert.equal(calls.filter(x=>x[0]==='proof').length,1);
});
test('YJ002/034 未登录门禁及暂未开放操作在 5 个原生子页面均有约束',()=>{
  const routes=require('../miniprogram/utils/tracking/routes').ROUTES;
  for(const name of ['customers','detail','report','team','workflow']) {
    const route='pages/designercrm/'+name+'/'+name;
    const wxml=fs.readFileSync(path.join(root,name,name+'.wxml'),'utf8');
    assert.equal(routes[route].collect,false);assert.equal(routes[route].exclusionReason,'private-workbench');
    assert.match(wxml,/^<block wx:if="\{\{__profileAccessMounted\}\}">/);
    assert.doesNotMatch(wxml,/web-view|bindtap="(?:assign|transfer|remind|export|call)"/);
    assert.doesNotMatch(fs.readFileSync(path.join(root,name,name+'.js'),'utf8'),/wx\.setStorage|wx\.makePhoneCall/);
  }
});

test('YJ118 只在批准范围预览已绑定凭证，原内容不进页面状态，离开即清理临时图片',async()=>{
  const {page,wx}=mount('workflow',{view:'approvals'},{
    teamAccess:async()=>({...granted,permissions:['view','approve']}),
    approvals:async()=>({content:[{id:18,kind:'deal',status:'pending',version:3,attachmentIds:['ok']}],totalElements:1}),
    proof:async()=>({mime:'image/png',data:'private'}),
  });
  const removed=[];
  wx.env={USER_DATA_PATH:'test-scope'};
  wx.getFileSystemManager=()=>({writeFile:o=>o.success(),unlink:o=>removed.push(o.filePath)});
  await page.onShow();page.selectCase(evt({id:18}));await page.openProof(evt({id:'ok'}));
  assert.match(page.data.preview,/^test-scope\/crm-proof-.*\.png$/);
  assert.doesNotMatch(JSON.stringify(page.data),/private/);
  const path=page.data.preview;page.onHide();assert.deepEqual(removed,[path]);assert.equal(page.data.preview,'');
});
test('YJ116 成交凭证按真实选择与上传事件流读取，不能在用户换号后沿用',async()=>{
  const {page,wx,calls,switchUser}=mount('workflow',{view:'deal',id:customer.id},{
    access:async()=>({allowed:true}),detail:async()=>({customer:{...customer,version:3}}),
    uploadProof:async()=>({id:'proof1'}),newRequest:async()=>({id:51})});
  wx.getFileSystemManager=()=>({readFile:o=>o.success({data:'encoded'})});
  wx.chooseMessageFile=o=>{o.success({tempFiles:[{size:31,name:'proof.pdf',path:'/tmp/proof'}]});o.complete()};
  await page.onShow();page.chooseProof();await new Promise(r=>setImmediate(r));
  assert.equal(page.data.proofName,'proof.pdf');assert.doesNotMatch(JSON.stringify(page.data),/encoded/);
  page.onHide();switchUser();await page.onShow();
  await page.submit();assert.equal(calls.some(x=>x[0]==='newRequest'),false);
});

async function proofReader(t) {
  const dir=fs.mkdtempSync(path.join(require('node:os').tmpdir(),'crm-proof-test-'));
  t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
  const opened=[],deletes=[];
  const {page,wx,api,switchUser}=mount('workflow',{view:'approvals'},{
    teamAccess:async()=>({...granted,permissions:['view','approve']}),
    approvals:async()=>({content:[18,19].map(id=>({id,kind:'deal',status:'pending',version:1,attachmentIds:['doc']})),totalElements:2}),
    proof:async()=>({mime:'application/pdf',data:Buffer.from('%PDF-1.4\n%%EOF').toString('base64')}),
  });
  const files={
    writeFile(o) {fs.writeFileSync(o.filePath,o.data,o.encoding);o.success();},
    unlink(o) {deletes.push(o.filePath);fs.unlinkSync(o.filePath);o.success?.();},
  };
  wx.env={USER_DATA_PATH:dir};
  wx.getFileSystemManager=()=>files;
  wx.openDocument=o=>{assert.equal(o.showMenu,false);opened.push(o);};
  await page.onShow();page.selectCase(evt({id:18}));
  return {page,wx,api,switchUser,files,opened,deletes,open:()=>page.openProof(evt({id:'doc'})),remaining:()=>fs.readdirSync(dir)};
}
test('YJ118 PDF 首次删除失败后可重试，阅读器打开时不抢先删除，返回及卸载不留副本',async t=>{
  const {page,files,opened,open,remaining}=await proofReader(t);
  const remove=files.unlink;let count=0;
  files.unlink=o=>++count===1?o.fail({errMsg:'file busy'}):remove(o);
  await open();page.onHide();
  assert.equal(opened.length,1);assert.equal(count,0);assert.equal(remaining().length,1);
  await page.onShow();page.onUnload();
  assert.deepEqual(remaining(),[]);assert.equal(count,2);
});
test('YJ118 PDF 无 onShow 时取消、切换申请或换号都清理上一个文件',async t=>{
  const {page,switchUser,open,remaining}=await proofReader(t);
  await open();page.cancelCase();
  assert.equal(page.data.selected,null);assert.deepEqual(remaining(),[]);
  page.selectCase(evt({id:18}));await open();page.selectCase(evt({id:19}));
  assert.equal(page.data.selected.id,'19');assert.deepEqual(remaining(),[]);
  await open();switchUser();await page.onShow();
  assert.deepEqual(remaining(),[]);
});
test('YJ118 PDF 再次查看被撤权时清理前次文件',async t=>{
  const {page,api,open,remaining}=await proofReader(t);
  await open();api.proof=async()=>{throw Object.assign(Error(),{statusCode:403})};
  await open();
  assert.equal(page.data.selected,null);assert.deepEqual(remaining(),[]);
});
test('YJ118 PDF 持续删除失败有次数限制，恢复后可在下次生命周期清理',async t=>{
  const {page,files,open,remaining}=await proofReader(t);
  const remove=files.unlink;let count=0;
  files.unlink=o=>{++count;o.fail({errMsg:'busy'});};
  await open();page.cancelCase();
  assert.ok(count>0 && count<=2);assert.equal(remaining().length,1);
  files.unlink=remove;page.onUnload();assert.deepEqual(remaining(),[]);
});
test('YJ118 PDF 旧删除与旧阅读器回调不可误删新申请的文件，同毫秒打开也分离',async t=>{
  t.mock.method(Date,'now',()=>1234567890);
  const {page,files,open,opened,remaining}=await proofReader(t);
  const remove=files.unlink;const pending=[];
  files.unlink=o=>pending.push(o);
  await open();page.cancelCase();page.selectCase(evt({id:19}));await open();
  assert.notEqual(opened[0].filePath,opened[1].filePath);
  assert.equal(pending.length,1);
  opened[0].fail();assert.equal(page.data.error,'');assert.equal(pending.length,1);
  files.unlink=remove;remove(pending[0]);
  assert.deepEqual(remaining(),[path.basename(opened[1].filePath)]);
  page.onUnload();assert.deepEqual(remaining(),[]);
});
test('YJ118 PDF 写入中返回列表，晚到的写入成功不打开文件，卸载后删除失败可重试',async t=>{
  const {page,files,open,opened,remaining}=await proofReader(t);
  let finish;
  const remove=files.unlink;
  files.writeFile=o=>{fs.writeFileSync(o.filePath,o.data,o.encoding);finish=o.success;};
  files.unlink=o=>{files.unlink=remove;o.fail({errMsg:'busy'});};
  const pending=open();await new Promise(r=>setImmediate(r));page.cancelCase();
  assert.equal(page.data.selected,null);
  page.onUnload();finish();await pending;
  assert.deepEqual(opened,[]);assert.deepEqual(remaining(),[]);
});
test('YJ118 PDF 部分写入失败即清理，无内部文件路径回显',async t=>{
  const {page,files,open,opened,remaining}=await proofReader(t);
  files.writeFile=o=>{fs.writeFileSync(o.filePath,o.data,o.encoding);o.fail(Error(o.filePath));};
  await open();assert.deepEqual(opened,[]);assert.deepEqual(remaining(),[]);
  assert.doesNotMatch(page.data.error,/crm-proof-/);
});
test('YJ118 PDF 卸载是最后一次事件，异步删除瞬时失败无需等待重进页面',async t=>{
  const {page,files,open,remaining}=await proofReader(t);
  const remove=files.unlink;let count=0;
  files.unlink=o=>{++count===1?setImmediate(()=>o.fail({errMsg:'busy'})):remove(o);};
  await open();page.onUnload();await new Promise(r=>setImmediate(r));
  assert.deepEqual(remaining(),[]);assert.equal(count,2);
});
test('YJ118 PDF 审批时权限变化，前次打开的文件不应遗留',async t=>{
  const {page,api,open,remaining}=await proofReader(t);
  await open();api.decision=async()=>{throw Object.assign(Error(),{statusCode:403})};
  page.setData({reason:'审核'});await page.decide(evt({decision:'approve'}));
  assert.equal(page.data.selected,null);assert.deepEqual(remaining(),[]);
});
test('YJ118 PDF 系统阅读器抛错时清理文件，不向界面暴露本地路径',async t=>{
  const {page,wx,open,remaining}=await proofReader(t);
  wx.openDocument=o=>{throw Error(o.filePath);};
  await open();assert.deepEqual(remaining(),[]);assert.doesNotMatch(page.data.error,/crm-proof-/);
});
test('YJ118 PDF 文件服务持续异常，不可无限创建新副本，恢复后可继续预览',async t=>{
  const {page,files,open,remaining}=await proofReader(t);
  const remove=files.unlink;
  let now=1234567890;t.mock.method(Date,'now',()=>++now);
  files.unlink=o=>o.fail({errMsg:'busy'});
  for(let i=0;i<10;i++) await open();
  files.unlink=()=>{throw Error('busy');};await open();
  assert.ok(remaining().length>0 && remaining().length<=3);assert.ok(page.data.error);
  files.unlink=remove;await open();assert.equal(remaining().length,1);
  page.onUnload();assert.deepEqual(remaining(),[]);
});

test('V003 小组改名展示新名称，筛选继续传稳定 CRM 范围',async()=>{
  const supervisor=mount('team',{view:'overview'},{teamAccess:async()=>({...granted,role:'supervisor',groupId:'原组',groupName:'设计一组'})});
  await supervisor.page.onShow();
  assert.equal(supervisor.page.data.scope,'南湖设计院 · 设计一组');
  const {page,calls}=mount('team',{view:'members'},{
    teamAccess:async()=>({...granted,groupLabels:[{key:'stable-7',name:'设计一组'}]}),
    overview:async()=>({...dashboard,groups:['stable-7']}),
  });
  await page.onShow();
  assert.equal(page.data.groups[1],'设计一组');
  await page.choose(evt({key:'group'},1));
  assert.equal(calls.filter(x=>x[0]==='members').at(-1)[1].filterGroup,'stable-7');
  page.onHide();
  assert.equal(page.data.groupKeys.length,0);
  assert.equal(page.data.groupLabels.length,0);
});
